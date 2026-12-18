// search_runner.go 实现零互斥锁 2 槽后台 WebView 搜索池 SearchRunner（同时实现 websearch.BrowserSearchBackend
// 与 websearch.BrowserPageRenderer），以及公网导航安全策略与云元数据/WHATWG IPv4 黑名单校验。
package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"plume/internal/core/agent/runtime/websearch"
)

const (
	maxSearchSlots        = 2
	searchSlotIdleTTL     = 3 * time.Minute
	searchPollInterval    = 150 * time.Millisecond
	searchExtractMaxWait  = 12 * time.Second
	articleExtractMaxWait = 12 * time.Second
)

type slotNavPolicy struct {
	allowAnyPublic bool
	engineID       string
	origin         string
}

type searchSlot struct {
	wv           *mygo.WebView
	finishCh     chan struct{}
	offs         []func()
	broken       atomic.Bool
	navPol       atomic.Pointer[slotNavPolicy]
	targetSeq    atomic.Uint64
	committedSeq atomic.Uint64
	lastUsed     time.Time
}

func (s *searchSlot) destroy() {
	if s == nil {
		return
	}
	for _, off := range s.offs {
		if off != nil {
			off()
		}
	}
	s.offs = nil
	if s.wv != nil && !s.wv.IsDestroyed() {
		s.wv.Destroy()
	}
	s.wv = nil
}

type serpEvalPayload struct {
	Stale       bool                     `json:"stale"`
	Ready       bool                     `json:"ready"`
	ReadyState  string                   `json:"readyState"`
	Engine      string                   `json:"engine"`
	URL         string                   `json:"url"`
	Title       string                   `json:"title"`
	Answer      string                   `json:"answer"`
	Sources     []websearch.SearchSource `json:"sources"`
	WallSignals WallSignals              `json:"wallSignals"`
}

type articleEvalPayload struct {
	Stale       bool        `json:"stale"`
	Ready       bool        `json:"ready"`
	ReadyState  string      `json:"readyState"`
	URL         string      `json:"url"`
	Title       string      `json:"title"`
	HTML        string      `json:"html"`
	Text        string      `json:"text"`
	WallSignals WallSignals `json:"wallSignals"`
}

// SearchRunner 管理最多 2 个后台隐藏 WebView 槽位，执行免配置真实浏览器搜索与动态页渲染降级。
type SearchRunner struct {
	svc        *Service
	sem        chan struct{}
	pool       chan *searchSlot
	enabled    atomic.Bool
	closed     atomic.Bool
	reapCancel atomic.Pointer[context.CancelFunc]
	reapOnce   sync.Once
}

var (
	_ websearch.BrowserSearchBackend = (*SearchRunner)(nil)
	_ websearch.BrowserPageRenderer  = (*SearchRunner)(nil)
)

// NewSearchRunner 创建绑定到指定桌面 WebView 宿主服务的后台搜索执行器。
func NewSearchRunner(svc *Service) *SearchRunner {
	r := &SearchRunner{
		svc:  svc,
		sem:  make(chan struct{}, maxSearchSlots),
		pool: make(chan *searchSlot, maxSearchSlots),
	}
	r.enabled.Store(true)
	return r
}

// SetEnabled 动态启停后台 WebView 搜索与渲染兜底能力。
func (r *SearchRunner) SetEnabled(v bool) {
	if r != nil {
		r.enabled.Store(v)
	}
}

// Available 报告原生 WebView 与主窗口工厂是否可用（无头单测环境自动返回 false）。
func (r *SearchRunner) Available() bool {
	if r == nil || r.svc == nil || r.svc.closed.Load() || r.closed.Load() || !r.enabled.Load() || !mygo.WebViewAvailable() {
		return false
	}
	return r.resolveFactory() != nil
}

// EngineID 返回当前内置浏览器配置生效的稳定搜索引擎标识（默认 "bing"）。
func (r *SearchRunner) EngineID() string {
	if r == nil || r.svc == nil || r.svc.browserSettings == nil {
		return defaultSearchEngineID
	}
	id := strings.TrimSpace(r.svc.browserSettings.Get().SearchEngine)
	if id == "" {
		return defaultSearchEngineID
	}
	return id
}

// EngineName 返回当前内置浏览器配置生效的搜索引擎显示名称（优先匹配具名自定义引擎，默认 "Bing"）。
func (r *SearchRunner) EngineName() string {
	if r == nil || r.svc == nil || r.svc.browserSettings == nil {
		return "Bing"
	}
	st := r.svc.browserSettings.Get()
	for _, c := range st.CustomSearchEngines {
		if c.ID == st.SearchEngine {
			if name := strings.TrimSpace(c.Name); name != "" {
				return name
			}
			return "Custom URL"
		}
	}
	return SearchEngineLabel(st.SearchEngine)
}

// Close 停止空闲清理协程并销毁全部后台搜索 WebView 槽位。
func (r *SearchRunner) Close() {
	if r == nil {
		return
	}
	r.closed.Store(true)
	if ptr := r.reapCancel.Swap(nil); ptr != nil && *ptr != nil {
		(*ptr)()
	}
	for {
		select {
		case sl := <-r.pool:
			sl.destroy()
		default:
			return
		}
	}
}

// Search 通过后台原生 WebView 打开搜索引擎结果页并结构化提取即时卡片与自然结果。
func (r *SearchRunner) Search(ctx context.Context, req websearch.SearchRequest) (websearch.SearchResult, error) {
	if !r.Available() {
		return websearch.SearchResult{}, &websearch.SearchError{
			Code:    websearch.ErrCodeProviderUnavailable,
			Message: "内置浏览器搜索在当前环境不可用",
		}
	}
	query := strings.TrimSpace(req.Query)
	if query == "" {
		return websearch.SearchResult{}, &websearch.SearchError{
			Code:    websearch.ErrCodeProviderError,
			Message: "`query` is required.",
		}
	}

	st := r.svc.browserSettings.Get()
	engineID := st.SearchEngine
	searchURL := buildAgentSearchURL(st, query, req.Topic)

	slot, err := r.acquireAndLoad(ctx, searchURL, &slotNavPolicy{allowAnyPublic: false, engineID: engineID})
	if err != nil {
		return websearch.SearchResult{}, err
	}
	defer r.releaseSlot(slot)

	maxRes := req.MaxResults
	if maxRes <= 0 {
		maxRes = websearch.DefaultMaxResults
	}
	engJSON, _ := json.Marshal(engineID)
	evalCode := fmt.Sprintf("window.__plumeExtractSERP ? window.__plumeExtractSERP(%s, %d) : ''", string(engJSON), maxRes)

	var last serpEvalPayload
	emptyComplete := 0
	return pollSlotEval(ctx, slot, searchExtractMaxWait, evalCode, func(raw string, finishedOnce, loading bool) (websearch.SearchResult, bool, error) {
		var parsed serpEvalPayload
		if json.Unmarshal([]byte(raw), &parsed) != nil {
			return websearch.SearchResult{}, false, nil
		}
		last = parsed
		if parsed.Stale || isBlankOrUncommittedURL(parsed.URL) {
			return websearch.SearchResult{}, false, nil
		}
		if wall := DetectWall(parsed.WallSignals); wall.Wall != WallNone {
			r.handoffVerificationToPanel(firstNonEmptyString(parsed.URL, searchURL))
			return websearch.SearchResult{}, true, &websearch.SearchError{
				Code:    websearch.ErrCodeRateLimited,
				Message: fmt.Sprintf("搜索引擎触发了人机验证（%s），已在右侧内置浏览器为你打开验证页，请完成验证后重试。", firstNonEmptyString(wall.Provider, "Verification")),
			}
		}
		if len(parsed.Sources) > 0 || strings.TrimSpace(parsed.Answer) != "" {
			return websearch.SearchResult{Content: strings.TrimSpace(parsed.Answer), Sources: parsed.Sources}, true, nil
		}
		if finishedOnce && parsed.ReadyState == "complete" && !loading {
			emptyComplete++
			if emptyComplete >= 4 {
				return websearch.SearchResult{}, true, nil
			}
		}
		return websearch.SearchResult{}, false, nil
	}, func() (websearch.SearchResult, bool) {
		if !last.Stale && (len(last.Sources) > 0 || strings.TrimSpace(last.Answer) != "") {
			return websearch.SearchResult{Content: strings.TrimSpace(last.Answer), Sources: last.Sources}, true
		}
		return websearch.SearchResult{}, false
	})
}

// RenderPage 通过后台原生 WebView 渲染单个公网页面并提取主文档 HTML，供 web_fetch 降级使用。
func (r *SearchRunner) RenderPage(ctx context.Context, targetURL string) (websearch.RenderedPage, error) {
	if !r.Available() {
		return websearch.RenderedPage{}, errors.New("browser renderer unavailable")
	}
	scheme, _, host, ok := NormalizeOrigin(targetURL)
	if !ok || (scheme != "http" && scheme != "https") || IsPrivateOrLoopbackHost(host) || IsCloudMetadataHost(host) {
		return websearch.RenderedPage{}, errors.New("Refused: browser renderer only allows public http/https URLs")
	}

	slot, err := r.acquireAndLoad(ctx, targetURL, &slotNavPolicy{allowAnyPublic: true})
	if err != nil {
		return websearch.RenderedPage{}, err
	}
	defer r.releaseSlot(slot)

	var last articleEvalPayload
	completeEmpty := 0
	return pollSlotEval(ctx, slot, articleExtractMaxWait, "window.__plumeExtractArticle ? window.__plumeExtractArticle(160000) : ''", func(raw string, finishedOnce, loading bool) (websearch.RenderedPage, bool, error) {
		var parsed articleEvalPayload
		if json.Unmarshal([]byte(raw), &parsed) != nil || parsed.Stale || isBlankOrUncommittedURL(parsed.URL) {
			return websearch.RenderedPage{}, false, nil
		}
		last = parsed
		if wall := DetectWall(parsed.WallSignals); wall.Wall != WallNone {
			return websearch.RenderedPage{}, true, fmt.Errorf("target page requires %s (%s)", wall.Wall, wall.Reason)
		}
		if parsed.Ready && len(strings.TrimSpace(parsed.Text)) >= 80 {
			return buildRenderedPage(parsed, targetURL), true, nil
		}
		if finishedOnce && parsed.ReadyState == "complete" && !loading {
			completeEmpty++
			if completeEmpty >= 5 {
				return buildRenderedPage(parsed, targetURL), true, nil
			}
		}
		return websearch.RenderedPage{}, false, nil
	}, func() (websearch.RenderedPage, bool) {
		if strings.TrimSpace(last.Text) != "" {
			return buildRenderedPage(last, targetURL), true
		}
		return websearch.RenderedPage{}, false
	})
}

func (r *SearchRunner) resolveFactory() WebViewFactory {
	if r == nil || r.svc == nil {
		return nil
	}
	if r.svc.ownedDriver != nil {
		if f := r.svc.ownedDriver.resolveFactory(""); f != nil {
			return f
		}
	}
	return r.svc.opts.DefaultNewWebView
}

func (r *SearchRunner) acquireAndLoad(ctx context.Context, targetURL string, pol *slotNavPolicy) (*searchSlot, error) {
	slot, err := r.acquireSlot(ctx)
	if err != nil {
		return nil, err
	}
	if pol != nil && pol.origin == "" {
		_, pol.origin, _, _ = NormalizeOrigin(targetURL)
	}
	slot.navPol.Store(pol)
	drainNotify(slot.finishCh)
	pg := slot.wv.Page()
	if pg == nil {
		slot.broken.Store(true)
		r.releaseSlot(slot)
		return nil, errors.New("browser search page unavailable")
	}
	slot.targetSeq.Add(1)
	if lerr := pg.LoadURL(targetURL); lerr != nil {
		slot.broken.Store(true)
		r.releaseSlot(slot)
		return nil, lerr
	}
	return slot, nil
}

func (r *SearchRunner) acquireSlot(ctx context.Context) (*searchSlot, error) {
	select {
	case r.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	r.ensureReaper()
	if r.closed.Load() {
		<-r.sem
		return nil, errors.New("browser search runner closed")
	}
	for {
		select {
		case cand := <-r.pool:
			if cand != nil && !cand.broken.Load() && cand.wv != nil && !cand.wv.IsDestroyed() {
				return cand, nil
			}
			cand.destroy()
		default:
			created, err := r.createSlot()
			if err != nil {
				<-r.sem
				return nil, err
			}
			return created, nil
		}
	}
}

func (r *SearchRunner) releaseSlot(slot *searchSlot) {
	defer func() { <-r.sem }()
	if slot == nil {
		return
	}
	slot.lastUsed = time.Now()
	if r.closed.Load() || slot.broken.Load() || slot.wv == nil || slot.wv.IsDestroyed() {
		slot.destroy()
		return
	}
	select {
	case r.pool <- slot:
		if r.closed.Load() {
			for {
				select {
				case sl := <-r.pool:
					sl.destroy()
				default:
					return
				}
			}
		}
	default:
		slot.destroy()
	}
}

func (r *SearchRunner) createSlot() (*searchSlot, error) {
	RegisterProtocols()
	factory := r.resolveFactory()
	if factory == nil {
		return nil, ErrDriverUnavailable
	}
	var sess *mygo.Session
	if r.svc != nil && r.svc.driver != nil {
		sess = r.svc.driver.BrowserSession()
	}
	wv, err := factory(mygo.WebViewOptions{
		URL: "about:blank",
		Page: mygo.PageOptions{
			Session:          sess,
			Untrusted:        true,
			DevTools:         mygo.DevToolsDisabled,
			PreloadScript:    SearchPreloadScript(),
			PreloadAllFrames: true,
		},
	})
	if err != nil || wv == nil {
		return nil, ErrDriverUnavailable
	}
	slot := &searchSlot{wv: wv, finishCh: make(chan struct{}, 1), lastUsed: time.Now()}
	if pg := wv.Page(); pg != nil {
		pg.SetPermissionHandler(func(mygo.PermissionRequest) bool { return false })
		pg.SetWindowOpenHandler(func(mygo.WindowOpenRequest) *mygo.WindowOptions { return nil })
		slot.offs = append(slot.offs,
			pg.OnWillNavigate(func(e *mygo.NavigateEvent) {
				if e != nil && !allowSearchSlotNavigation(slot.navPol.Load(), e.URL) {
					e.PreventDefault()
				}
			}),
			pg.OnDidNavigate(func(u string) {
				if !isBlankOrUncommittedURL(u) {
					slot.committedSeq.Store(slot.targetSeq.Load())
				}
			}),
			pg.OnDidFinishLoad(func() {
				if cur := pg.URL(); !isBlankOrUncommittedURL(cur) {
					slot.committedSeq.Store(slot.targetSeq.Load())
				}
				select {
				case slot.finishCh <- struct{}{}:
				default:
				}
			}),
			pg.OnRenderProcessGone(func(_ string) {
				slot.broken.Store(true)
			}),
		)
	}
	return slot, nil
}

func (r *SearchRunner) ensureReaper() {
	r.reapOnce.Do(func() {
		baseCtx := context.Background()
		if r.svc != nil && r.svc.lifeCtx != nil {
			baseCtx = r.svc.lifeCtx
		}
		ctx, cancel := context.WithCancel(baseCtx)
		if r.closed.Load() {
			cancel()
			return
		}
		r.reapCancel.Store(&cancel)
		if r.closed.Load() {
			if ptr := r.reapCancel.Swap(nil); ptr != nil && *ptr != nil {
				(*ptr)()
			}
			return
		}
		go func() {
			ticker := time.NewTicker(time.Minute)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case now := <-ticker.C:
					r.evictIdleSlots(now)
				}
			}
		}()
	})
}

func (r *SearchRunner) evictIdleSlots(now time.Time) {
	n := len(r.pool)
	for range n {
		select {
		case sl := <-r.pool:
			if sl == nil || r.closed.Load() || sl.broken.Load() || now.Sub(sl.lastUsed) >= searchSlotIdleTTL {
				sl.destroy()
				continue
			}
			select {
			case r.pool <- sl:
			default:
				sl.destroy()
			}
		default:
			return
		}
	}
}

func (r *SearchRunner) handoffVerificationToPanel(rawURL string) {
	if r.svc == nil || r.svc.opts.PostUI == nil || strings.TrimSpace(rawURL) == "" {
		return
	}
	r.svc.opts.PostUI(func() {
		sid := ""
		if r.svc.opts.ActiveSessionID != nil {
			sid = strings.TrimSpace(r.svc.opts.ActiveSessionID())
		}
		target, err := ResolveTarget(rawURL, r.svc.policyOptionsFor(sid, nil))
		if err != nil {
			return
		}
		if _, _, err := r.svc.browserMgr.OpenTab(r.svc.lifeCtx, sid, target, true, false); err == nil {
			if r.svc.opts.OnBrowserRevealPanel != nil {
				r.svc.opts.OnBrowserRevealPanel(sid)
			}
		}
	})
}

func isBlankOrUncommittedURL(raw string) bool {
	low := strings.ToLower(strings.TrimSpace(raw))
	return low == "" || low == "about:blank" || low == "about:srcdoc"
}

func buildAgentSearchURL(st BrowserSettings, query, topic string) string {
	norm := st.Normalize()
	if norm.SearchEngine == "bing" && websearch.NormalizeSearchTopic(topic) == websearch.TopicNews {
		return "https://www.bing.com/news/search?q=" + url.QueryEscape(strings.TrimSpace(query))
	}
	return norm.SearchURL(query)
}

func allowSearchSlotNavigation(pol *slotNavPolicy, rawURL string) bool {
	trimmed := strings.TrimSpace(rawURL)
	lower := strings.ToLower(trimmed)
	if trimmed == "" || lower == "about:blank" || lower == "about:srcdoc" {
		return true
	}
	scheme, _, host, ok := NormalizeOrigin(trimmed)
	if !ok || (scheme != "http" && scheme != "https") || IsPrivateOrLoopbackHost(host) || IsCloudMetadataHost(host) {
		return false
	}
	if pol == nil || pol.allowAnyPublic {
		return true
	}
	return isAllowedEngineHost(pol.engineID, pol.origin, host)
}

func isAllowedEngineHost(engineID, configuredOrigin, host string) bool {
	switch strings.ToLower(strings.TrimSpace(engineID)) {
	case "bing":
		return host == "bing.com" || strings.HasSuffix(host, ".bing.com") || strings.HasSuffix(host, ".microsoft.com")
	case "google":
		return strings.Contains(host, ".google.") || strings.HasPrefix(host, "google.") || strings.HasSuffix(host, ".gstatic.com")
	case "duckduckgo":
		return host == "duckduckgo.com" || strings.HasSuffix(host, ".duckduckgo.com")
	case "baidu":
		return host == "baidu.com" || strings.HasSuffix(host, ".baidu.com")
	default:
		_, _, cfgHost, ok := NormalizeOrigin(configuredOrigin)
		return ok && strings.TrimPrefix(host, "www.") == strings.TrimPrefix(cfgHost, "www.")
	}
}

func buildRenderedPage(p articleEvalPayload, fallbackURL string) websearch.RenderedPage {
	finalURL := firstNonEmptyString(p.URL, fallbackURL)
	if strings.TrimSpace(p.HTML) != "" {
		return websearch.RenderedPage{
			URL: finalURL, Title: strings.TrimSpace(p.Title), Text: p.HTML,
			IsHTML: true, ContentType: "text/html; charset=utf-8",
		}
	}
	return websearch.RenderedPage{
		URL: finalURL, Title: strings.TrimSpace(p.Title), Text: strings.TrimSpace(p.Text),
		IsHTML: false, ContentType: "text/plain; charset=utf-8",
	}
}

func drainNotify(ch chan struct{}) {
	select {
	case <-ch:
	default:
	}
}

func firstNonEmptyString(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return strings.TrimSpace(b)
}

func pollSlotEval[T any](
	ctx context.Context, slot *searchSlot, maxWait time.Duration, evalCode string,
	inspect func(raw string, finishedOnce, loading bool) (T, bool, error),
	onTimeout func() (T, bool),
) (T, error) {
	var zero T
	waitCtx, cancel := context.WithTimeout(ctx, maxWait)
	defer cancel()
	ticker := time.NewTicker(searchPollInterval)
	defer ticker.Stop()

	finishedOnce := false
	sample := func() (T, bool, error) {
		if slot.committedSeq.Load() != slot.targetSeq.Load() {
			return zero, false, nil
		}
		pg := slot.wv.Page()
		if pg == nil {
			slot.broken.Store(true)
			return zero, true, errors.New("search webview closed")
		}
		val, err := pg.EvalContext(waitCtx, evalCode)
		if err != nil {
			return zero, false, nil
		}
		raw, _ := val.(string)
		if strings.TrimSpace(raw) == "" {
			return zero, false, nil
		}
		return inspect(raw, finishedOnce, pg.IsLoading())
	}
	for {
		select {
		case <-waitCtx.Done():
			if ctx.Err() != nil {
				return zero, ctx.Err()
			}
			if v, ok := onTimeout(); ok {
				return v, nil
			}
			return zero, context.DeadlineExceeded
		case <-slot.finishCh:
			finishedOnce = true
			if v, done, err := sample(); done {
				return v, err
			}
		case <-ticker.C:
			if v, done, err := sample(); done {
				return v, err
			}
		}
	}
}
