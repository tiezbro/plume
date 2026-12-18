package websearch

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type stubBrowserBackend struct {
	available  bool
	engineID   string
	engineName string
	calls      int
	res        SearchResult
	err        error
}

func (s *stubBrowserBackend) Available() bool    { return s.available }
func (s *stubBrowserBackend) EngineID() string   { return s.engineID }
func (s *stubBrowserBackend) EngineName() string { return s.engineName }
func (s *stubBrowserBackend) Search(_ context.Context, _ SearchRequest) (SearchResult, error) {
	s.calls++
	return s.res, s.err
}

type stubBrowserRenderer struct {
	available bool
	calls     int
	page      RenderedPage
	err       error
}

func (s *stubBrowserRenderer) Available() bool { return s.available }
func (s *stubBrowserRenderer) RenderPage(_ context.Context, _ string) (RenderedPage, error) {
	s.calls++
	return s.page, s.err
}

func TestUnwrapSearchRedirectURLAndBingNewsRSS(t *testing.T) {
	target := "https://arxiv.org/abs/2612.01234?lang=en"
	bingCK := "https://www.bing.com/ck/a?!&&p=abc&u=a1" + base64.RawURLEncoding.EncodeToString([]byte(target)) + "&ntb=1"
	if got := UnwrapSearchRedirectURL(bingCK); got != target {
		t.Fatalf("Unwrap Bing ck/a: got %q want %q", got, target)
	}
	bingNews := "http://www.bing.com/news/apiclick.aspx?ref=FexRss&url=https%3A%2F%2Fwww.bbc.com%2Fnews%2Fai-123"
	if got := UnwrapSearchRedirectURL(bingNews); got != "https://www.bbc.com/news/ai-123" {
		t.Fatalf("Unwrap Bing News apiclick: got %q", got)
	}
	googleRedir := "https://www.google.com/url?q=https%3A%2F%2Fgo.dev%2Fdoc&sa=U"
	if got := UnwrapSearchRedirectURL(googleRedir); got != "https://go.dev/doc" {
		t.Fatalf("Unwrap Google /url: got %q", got)
	}
	if got := UnwrapSearchRedirectURL("javascript:alert(1)"); got != "" {
		t.Fatalf("javascript URL must be rejected, got %q", got)
	}

	rss := []byte(`<?xml version="1.0" encoding="utf-8"?>
<rss version="2.0"><channel>
  <item>
    <title>AI &amp; Math Breakthrough</title>
    <link>http://www.bing.com/news/apiclick.aspx?ref=FexRss&amp;url=https%3A%2F%2Fexample.com%2Fnews-1</link>
    <description>&lt;b&gt;Important&lt;/b&gt; proof summary</description>
    <pubDate>Sat, 05 Dec 2026 16:01:00 GMT</pubDate>
  </item>
  <item>
    <title>Duplicate</title>
    <link>https://example.com/news-1</link>
    <description>dup</description>
  </item>
</channel></rss>`)
	sources, err := ParseBingNewsRSS(rss, 5)
	if err != nil || len(sources) != 1 {
		t.Fatalf("ParseBingNewsRSS: err=%v sources=%+v", err, sources)
	}
	if sources[0].URL != "https://example.com/news-1" || sources[0].Title != "AI & Math Breakthrough" || sources[0].Snippet != "Important proof summary" {
		t.Fatalf("unexpected RSS item: %+v", sources[0])
	}
}

func TestBrowserProviderPriorityAndKeyedRateLimitFallback(t *testing.T) {
	backend := &stubBrowserBackend{
		available:  true,
		engineName: "Bing",
		res: SearchResult{
			Content: "北京今日晴 -3°C",
			Sources: []SearchSource{
				{
					URL:     "https://www.bing.com/ck/a?!&&u=a1" + base64.RawURLEncoding.EncodeToString([]byte("https://weather.example/beijing")),
					Title:   "北京天气",
					Snippet: "今天 -3°C",
				},
			},
		},
	}

	// 1. 0 把 Key 且桌面浏览器可用时，自动选源优先选择 ProviderBrowser，并自动解码 ck/a 链接。
	eng := NewSearchEngine(SearchEngineConfig{
		ReadSettings:   func() (SearchSettings, error) { return SearchSettings{}, nil },
		BrowserBackend: backend,
	})
	out, err := eng.Search(context.Background(), "北京今天天气")
	if err != nil {
		t.Fatalf("browser default search: %v", err)
	}
	if out.ProviderID != ProviderBrowser || len(out.Result.Sources) != 1 || out.Result.Sources[0].URL != "https://weather.example/beijing" {
		t.Fatalf("unexpected browser search output: %+v", out)
	}
	if !strings.Contains(out.Formatted, "北京今日晴 -3°C") {
		t.Fatalf("expected direct answer card in formatted output: %s", out.Formatted)
	}

	// 2. 已配 Tavily Key 但遭遇 HTTP 429 限流时，自动降级至内置浏览器并附带透明降级提示。
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/tavily" {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	fbEng := NewSearchEngine(SearchEngineConfig{
		ReadSettings: func() (SearchSettings, error) {
			return SearchSettings{Keys: SearchKeys{KeyTavily: "tvly-rate-limited"}}, nil
		},
		Client:            srv.Client(),
		EndpointOverrides: map[string]string{ProviderTavily: srv.URL + "/tavily"},
		BrowserBackend:    backend,
	})
	fbOut, err := fbEng.Search(context.Background(), "北京今天天气")
	if err != nil {
		t.Fatalf("expected fallback to browser on 429, got err: %v", err)
	}
	if fbOut.ProviderID != ProviderBrowser || !strings.Contains(fbOut.Formatted, "自动切换至内置浏览器搜索") {
		t.Fatalf("unexpected fallback output: %+v", fbOut)
	}
}

func TestWebFetchBrowserFallbackFor403AndSPAAndNeverOnSSRF(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/waf":
			w.WriteHeader(http.StatusForbidden)
		case "/spa":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><body><div id="root"></div><script src="/app.js"></script><noscript>Please enable JavaScript</noscript></body></html>`))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	renderer := &stubBrowserRenderer{
		available: true,
		page: RenderedPage{
			URL:    srv.URL + "/rendered",
			Title:  "Rendered Article",
			Text:   "<article><h1>Real Headline</h1><p>Rendered by WebView successfully.</p></article>",
			IsHTML: true,
		},
	}

	fetcher := NewFetcher(FetcherConfig{
		Client:          srv.Client(),
		BrowserRenderer: renderer,
	})

	// 1. HTTP 403 自动降级至内置浏览器渲染并转 Markdown。
	out403, err := fetcher.Fetch(context.Background(), FetchRequest{URL: srv.URL + "/waf"})
	if err != nil || !strings.Contains(out403.Formatted, "Real Headline") {
		t.Fatalf("expected 403 browser fallback to succeed, got (%+v, %v)", out403, err)
	}
	// 2. 空壳 SPA 自动降级至内置浏览器渲染。
	outSPA, err := fetcher.Fetch(context.Background(), FetchRequest{URL: srv.URL + "/spa"})
	if err != nil || !strings.Contains(outSPA.Formatted, "Rendered by WebView successfully") {
		t.Fatalf("expected SPA browser fallback to succeed, got (%+v, %v)", outSPA, err)
	}
	if renderer.calls != 2 {
		t.Fatalf("expected 2 fallback renders, got %d", renderer.calls)
	}

	// 3. 安全红线：SSRF 私网拦截绝不得降级到浏览器渲染！
	safeFetcher := NewFetcher(FetcherConfig{
		BlockPrivateNetworks: true,
		BrowserRenderer:      renderer,
	})
	if _, err := safeFetcher.Fetch(context.Background(), FetchRequest{URL: "http://127.0.0.1:9/secret"}); err == nil || !strings.Contains(err.Error(), "Refused") {
		t.Fatalf("expected SSRF refusal without fallback, got %v", err)
	}
	if renderer.calls != 2 {
		t.Fatalf("SSRF refusal must NEVER call browser renderer, calls=%d", renderer.calls)
	}
}

func TestBrowserProviderUsesEngineIDInsteadOfDisplayNameForBingNewsRSS(t *testing.T) {
	rssHits := 0
	rssSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rssHits++
		w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?>
<rss version="2.0"><channel>
  <item><title>N1</title><link>https://example.com/1</link><description>d1</description></item>
  <item><title>N2</title><link>https://example.com/2</link><description>d2</description></item>
  <item><title>N3</title><link>https://example.com/3</link><description>d3</description></item>
</channel></rss>`))
	}))
	defer rssSrv.Close()

	// 1. 具名自定义搜索引擎即使展示名被错误回落为 "Bing"，也绝不得将新闻查询发往 Bing News RSS。
	customBackend := &stubBrowserBackend{
		available:  true,
		engineID:   "eng-kagi-custom",
		engineName: "Bing",
		res: SearchResult{
			Sources: []SearchSource{{URL: "https://kagi.example/news", Title: "Kagi News", Snippet: "ok"}},
		},
	}
	pCustom := newBrowserSearchProvider(customBackend, rssSrv.Client(), rssSrv.URL)
	res, err := pCustom.Search(context.Background(), SearchRequest{Query: "latest AI news", Topic: TopicNews, MaxResults: 5})
	if err != nil {
		t.Fatalf("custom engine search failed: %v", err)
	}
	if rssHits != 0 || customBackend.calls != 1 {
		t.Fatalf("named custom engine must not hit Bing News RSS: rssHits=%d backendCalls=%d", rssHits, customBackend.calls)
	}
	if len(res.Sources) != 1 || res.Sources[0].URL != "https://kagi.example/news" {
		t.Fatalf("unexpected custom engine result: %+v", res)
	}

	// 2. 真实必应引擎 ID 在新闻查询时正常命中 Bing News RSS 极速通道。
	bingBackend := &stubBrowserBackend{
		available:  true,
		engineID:   "bing",
		engineName: "Bing",
	}
	pBing := newBrowserSearchProvider(bingBackend, rssSrv.Client(), rssSrv.URL)
	bingRes, err := pBing.Search(context.Background(), SearchRequest{Query: "latest AI news", Topic: TopicNews, MaxResults: 5})
	if err != nil {
		t.Fatalf("bing engine search failed: %v", err)
	}
	if rssHits != 1 || bingBackend.calls != 0 || len(bingRes.Sources) != 3 {
		t.Fatalf("bing engine should hit RSS fast path: rssHits=%d backendCalls=%d sources=%d", rssHits, bingBackend.calls, len(bingRes.Sources))
	}
}
