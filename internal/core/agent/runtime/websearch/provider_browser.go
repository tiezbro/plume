// provider_browser.go 实现免配置内置浏览器搜索提供方（ProviderBrowser，默认必应）、
// Bing News RSS 极速新闻通道、主流搜索引擎跳转壳还原与 web_fetch 动态页渲染降级接口。
package websearch

import (
	"context"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"plume/internal/infra/redact"
)

const (
	bingNewsRSSEndpoint = "https://www.bing.com/news/search"
	bingNewsRSSTimeout  = 6 * time.Second
)

// BrowserSearchBackend 由 L3 桌面壳层内置浏览器注入，使用原生 WebView 执行免配置真实搜索。
type BrowserSearchBackend interface {
	Available() bool
	EngineID() string
	EngineName() string
	Search(ctx context.Context, req SearchRequest) (SearchResult, error)
}

// RenderedPage 描述经内置浏览器渲染后提取出的单页文本或 HTML 内容（供 web_fetch 遇 403/SPA 时降级）。
type RenderedPage struct {
	URL         string
	Title       string
	Text        string
	IsHTML      bool
	ContentType string
}

// BrowserPageRenderer 由 L3 内置浏览器注入，当静态 HTTP 抓取遭遇 WAF/403/网络代理障碍或空壳 SPA 时提供真实渲染回落。
type BrowserPageRenderer interface {
	Available() bool
	RenderPage(ctx context.Context, targetURL string) (RenderedPage, error)
}

type browserSearchProvider struct {
	backend         BrowserSearchBackend
	client          *http.Client
	newsRSSEndpoint string
}

func newBrowserSearchProvider(backend BrowserSearchBackend, client *http.Client, newsEndpoint string) SearchProvider {
	if client == nil {
		client = &http.Client{Transport: newSafeTransport()}
	}
	if strings.TrimSpace(newsEndpoint) == "" {
		newsEndpoint = bingNewsRSSEndpoint
	}
	return &browserSearchProvider{
		backend:         backend,
		client:          client,
		newsRSSEndpoint: newsEndpoint,
	}
}

// ID 返回内置浏览器搜索提供方的稳定标识符。
func (p *browserSearchProvider) ID() string { return ProviderBrowser }

// Name 返回内置浏览器搜索提供方包含当前引擎名的展示名称。
func (p *browserSearchProvider) Name() string {
	if p.backend != nil {
		if eng := strings.TrimSpace(p.backend.EngineName()); eng != "" {
			return fmt.Sprintf("内置浏览器（%s · 免配置免费）", eng)
		}
	}
	return "内置浏览器（必应 · 免配置免费）"
}

// Available 报告当前运行环境下的内置浏览器搜索后端是否就绪可用。
func (p *browserSearchProvider) Available() bool {
	return p.backend != nil && p.backend.Available()
}

// Keyless 返回 KeylessDefault，标识内置浏览器搜索默认无需配置 API Key。
func (p *browserSearchProvider) Keyless() KeylessMode { return KeylessDefault }

// Search 通过内置浏览器引擎执行网页搜索并返回结构化结果列表。
func (p *browserSearchProvider) Search(ctx context.Context, req SearchRequest) (SearchResult, error) {
	if p.backend == nil || !p.backend.Available() {
		return SearchResult{}, &SearchError{
			Code:    ErrCodeProviderUnavailable,
			Message: "内置浏览器搜索在当前无头环境不可用",
		}
	}

	topic := NormalizeSearchTopic(req.Topic)
	wantNews := topic == TopicNews || LooksLikeNewsQuery(req.Query)
	// 因为具名自定义引擎的展示名称不可靠且可能与预置名冲突，所以仅凭稳定 EngineID 判定是否走 Bing News RSS。
	engineID := strings.TrimSpace(p.backend.EngineID())
	useBing := engineID == "" || strings.EqualFold(engineID, "bing")

	// 1. 新闻/近期热点类查询且默认使用必应时，先尝试极速 Bing News RSS（~0.8s，带精确发布时间）；
	// 命中足够条数即刻返回，无需启动或等待整页 DOM 渲染。
	if wantNews && useBing {
		if rssRes, rssErr := p.fetchBingNewsRSS(ctx, req.Query, effectiveMaxResults(req.MaxResults)); rssErr == nil && len(rssRes.Sources) >= 3 {
			return normalizeSearchResult(rssRes), nil
		}
	}

	// 2. 主力通道：真实内置 WebView 浏览器搜索（支持天气卡片、汇率、百科摘要、中英文常规网页与新闻）。
	res, err := p.backend.Search(ctx, SearchRequest{
		Query:      req.Query,
		MaxResults: effectiveMaxResults(req.MaxResults),
		Topic:      topic,
	})
	if err == nil {
		clean := normalizeSearchResult(res)
		if len(clean.Sources) > 0 || strings.TrimSpace(clean.Content) != "" {
			return clean, nil
		}
	}

	// 3. 若 WebView 结果为空或失败且尚未尝试新闻 RSS，尝试 Bing News RSS 兜底。
	if !wantNews && useBing && LooksLikeNewsQuery(req.Query) {
		if rssRes, rssErr := p.fetchBingNewsRSS(ctx, req.Query, effectiveMaxResults(req.MaxResults)); rssErr == nil && len(rssRes.Sources) > 0 {
			return normalizeSearchResult(rssRes), nil
		}
	}
	if err != nil {
		var se *SearchError
		if errors.As(err, &se) {
			return SearchResult{}, se
		}
		if errors.Is(err, context.Canceled) {
			return SearchResult{}, &SearchError{Code: ErrCodeAborted, Message: "搜索已取消", Cause: context.Canceled}
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return SearchResult{}, &SearchError{Code: ErrCodeTimeout, Message: "内置浏览器搜索超时", Cause: context.DeadlineExceeded}
		}
		return SearchResult{}, &SearchError{
			Code:    ErrCodeProviderError,
			Message: "内置浏览器搜索失败: " + redact.Text(err.Error()),
			Cause:   sanitizeSecretCause(err),
		}
	}
	return normalizeSearchResult(res), nil
}

func (p *browserSearchProvider) fetchBingNewsRSS(ctx context.Context, query string, limit int) (SearchResult, error) {
	u, err := url.Parse(p.newsRSSEndpoint)
	if err != nil {
		return SearchResult{}, err
	}
	q := u.Query()
	q.Set("q", query)
	q.Set("format", "rss")
	u.RawQuery = q.Encode()

	callCtx, cancel := context.WithTimeout(ctx, bingNewsRSSTimeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(callCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		return SearchResult{}, err
	}
	httpReq.Header.Set("User-Agent", FetchUserAgent)
	httpReq.Header.Set("Accept", "application/rss+xml, application/xml, text/xml;q=0.9, */*;q=0.8")
	httpReq.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return SearchResult{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return SearchResult{}, fmt.Errorf("bing news rss HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return SearchResult{}, err
	}
	sources, err := ParseBingNewsRSS(body, limit)
	if err != nil {
		return SearchResult{}, err
	}
	return SearchResult{Sources: sources}, nil
}

// NormalizeSearchTopic 归一化搜索主题参数，非法或空值回落为 TopicGeneral。
func NormalizeSearchTopic(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case TopicNews:
		return TopicNews
	default:
		return TopicGeneral
	}
}

// LooksLikeNewsQuery 启发式判断查询是否明确聚焦近期新闻或动态，用于触发高速新闻通道。
func LooksLikeNewsQuery(query string) bool {
	low := strings.ToLower(strings.TrimSpace(query))
	if low == "" {
		return false
	}
	for _, kw := range []string{
		"新闻", "最新动态", "热点", "快讯", "今日头条", "近期进展", "最新消息",
		" news", "news ", "breaking", "headlines", "latest news", "recent news",
	} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return low == "news"
}

// ParseBingNewsRSS 解析 Bing News RSS 2.0 XML，自动还原 apiclick.aspx 跳转壳为真实文章 URL。
func ParseBingNewsRSS(raw []byte, limit int) ([]SearchSource, error) {
	var feed struct {
		Channel struct {
			Items []struct {
				Title       string `xml:"title"`
				Link        string `xml:"link"`
				Description string `xml:"description"`
				PubDate     string `xml:"pubDate"`
			} `xml:"item"`
		} `xml:"channel"`
	}
	if err := xml.Unmarshal(raw, &feed); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = DefaultMaxResults
	}
	out := make([]SearchSource, 0, min(limit, len(feed.Channel.Items)))
	seen := make(map[string]struct{}, limit)
	for _, it := range feed.Channel.Items {
		target := UnwrapSearchRedirectURL(it.Link)
		if target == "" {
			continue
		}
		if _, dup := seen[target]; dup {
			continue
		}
		seen[target] = struct{}{}
		title := stripInlineHTMLTags(it.Title)
		snippet := stripInlineHTMLTags(it.Description)
		out = append(out, SearchSource{
			URL:         target,
			Title:       title,
			Snippet:     snippet,
			PublishedAt: strings.TrimSpace(it.PubDate),
		})
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// UnwrapSearchRedirectURL 还原主流搜索引擎的跳转追踪壳，输出干净可访问的 http/https 真实 URL：
// 支持 Bing ck/a (u=a1<base64url>)、Bing News apiclick.aspx (url=...)、Google /url?q=... 与 DDG /l/?uddg=...。
func UnwrapSearchRedirectURL(raw string) string {
	s := strings.TrimSpace(strings.ReplaceAll(raw, "&amp;", "&"))
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "//") {
		s = "https:" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	path := strings.ToLower(u.Path)
	q := u.Query()

	// 1. Bing 网页搜索跳转壳：/ck/a?...&u=a1<base64url>
	if strings.HasSuffix(host, "bing.com") && strings.HasPrefix(path, "/ck/a") {
		if enc := strings.TrimSpace(q.Get("u")); strings.HasPrefix(enc, "a1") && len(enc) > 2 {
			if decoded := decodeBingBase64URL(enc[2:]); decoded != "" {
				return validateHTTPURL(decoded)
			}
		}
	}
	// 2. Bing News 跳转壳：/news/apiclick.aspx?...&url=<escaped>
	if strings.HasSuffix(host, "bing.com") && strings.Contains(path, "apiclick.aspx") {
		if target := strings.TrimSpace(q.Get("url")); target != "" {
			return validateHTTPURL(target)
		}
	}
	// 3. Google 跳转壳：/url?q=<escaped> 或 /url?url=<escaped>
	if strings.Contains(host, "google.") && path == "/url" {
		for _, k := range []string{"q", "url"} {
			if target := strings.TrimSpace(q.Get(k)); target != "" {
				return validateHTTPURL(target)
			}
		}
	}
	// 4. DuckDuckGo 跳转壳：/l/?uddg=<escaped>
	if strings.Contains(host, "duckduckgo.com") && strings.HasPrefix(path, "/l/") {
		if target := strings.TrimSpace(q.Get("uddg")); target != "" {
			return validateHTTPURL(target)
		}
	}
	return validateHTTPURL(s)
}

func decodeBingBase64URL(payload string) string {
	// Bing u=a1... 使用无填充 URL-safe Base64（兼容有填充与标准 Base64）。
	for _, enc := range []*base64.Encoding{
		base64.RawURLEncoding,
		base64.URLEncoding,
		base64.RawStdEncoding,
		base64.StdEncoding,
	} {
		if b, err := enc.DecodeString(payload); err == nil {
			cand := strings.TrimSpace(string(b))
			if strings.HasPrefix(cand, "http://") || strings.HasPrefix(cand, "https://") {
				return cand
			}
		}
	}
	return ""
}

func validateHTTPURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || strings.TrimSpace(u.Host) == "" {
		return ""
	}
	u.Scheme = scheme
	return u.String()
}

func normalizeSearchResult(in SearchResult) SearchResult {
	out := SearchResult{
		Content:   strings.TrimSpace(in.Content),
		Truncated: in.Truncated,
	}
	if len(in.Sources) == 0 {
		return out
	}
	seen := make(map[string]struct{}, len(in.Sources))
	out.Sources = make([]SearchSource, 0, len(in.Sources))
	for _, src := range in.Sources {
		cleanURL := UnwrapSearchRedirectURL(src.URL)
		if cleanURL == "" {
			continue
		}
		if _, dup := seen[cleanURL]; dup {
			continue
		}
		seen[cleanURL] = struct{}{}
		out.Sources = append(out.Sources, SearchSource{
			URL:         cleanURL,
			Title:       strings.TrimSpace(src.Title),
			Snippet:     strings.TrimSpace(src.Snippet),
			PublishedAt: strings.TrimSpace(src.PublishedAt),
		})
	}
	return out
}

func isSSRFRefusal(err error) bool {
	return err != nil && strings.Contains(err.Error(), "Refused:")
}

func isBrowserRecoverableStatus(code int) bool {
	return code == http.StatusForbidden || code == http.StatusTooManyRequests || code == http.StatusServiceUnavailable
}

func looksLikeEmptySPAShell(rawHTML, converted string) bool {
	if utf8.RuneCountInString(strings.TrimSpace(converted)) >= 180 {
		return false
	}
	low := strings.ToLower(rawHTML)
	return strings.Contains(low, "<script") && (strings.Contains(low, "enable javascript") ||
		strings.Contains(low, "javascript is required") ||
		strings.Contains(low, `id="root"`) ||
		strings.Contains(low, `id="app"`) ||
		strings.Contains(low, "__next_data__") ||
		strings.Contains(low, "cf-browser-verification"))
}
