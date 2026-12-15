// protocol.go 注册 plume-local 自定义 WebView 安全协议（防软链 TOCTOU 与页面身份强校验），
// 并嵌入全帧 Preload JS 垫片、SERP/文章提取脚本与后台搜索槽 URL/导航安全辅助函数。
package browser

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"plume/internal/core/agent/runtime/websearch"
	domain "plume/internal/plugin/builtin/web/browser"
)

const maxLocalHTMLBytes = 16 * 1024 * 1024

type localTokenEntry struct {
	token      string
	filePath   string
	sessionID  string
	tabID      string
	boundPage  *mygo.Page
	policyOpts domain.PolicyOptions
}

var (
	localByToken sync.Map // string -> *localTokenEntry（零包级互斥锁）
	protoOnce    sync.Once
	// callerPageFn 默认使用 mygo.CallerPage，允许同包无头回归测试注入受控页面身份。
	callerPageFn = mygo.CallerPage
)

// RegisterProtocol 在主窗口创建前向 MyGo 注册 plume-local 自定义协议处理器。
func RegisterProtocol() {
	protoOnce.Do(func() {
		if mygo.Protocol.IsHandled(domain.LocalScheme) {
			return
		}
		_ = mygo.Protocol.Handle(domain.LocalScheme, LocalHTMLHandler())
	})
}

// RegisterLocalHTMLForPage 为已校验本机单 .html 规范路径签发强绑定 (page, sessionID, tabID) 的受控令牌与 URL。
// 若 page 为 nil 则拒绝注册（防止出现未绑定页面的无主令牌）。
func RegisterLocalHTMLForPage(
	canonicalPath, sessionID, tabID string,
	page *mygo.Page,
	opts domain.PolicyOptions,
) (token string, localURL string) {
	clean := filepath.Clean(strings.TrimSpace(canonicalPath))
	if clean == "" || page == nil {
		return "", ""
	}
	if realPath, err := filepath.EvalSymlinks(clean); err == nil {
		clean = filepath.Clean(realPath)
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", ""
	}
	tok := hex.EncodeToString(b[:])
	sid := strings.TrimSpace(sessionID)
	tid := strings.TrimSpace(tabID)
	optsCopy := opts
	if len(opts.ExtraRoots) > 0 {
		optsCopy.ExtraRoots = append([]string(nil), opts.ExtraRoots...)
	}
	entry := &localTokenEntry{
		token:      tok,
		filePath:   clean,
		sessionID:  sid,
		tabID:      tid,
		boundPage:  page,
		policyOpts: optsCopy,
	}
	localByToken.Store(tok, entry)
	return tok, domain.LocalScheme + "://" + tok + "/index.html"
}

// RevokeLocalHTMLToken 立即吊销单个 plume-local 令牌。
func RevokeLocalHTMLToken(token string) {
	tok := strings.TrimSpace(token)
	if tok == "" {
		return
	}
	localByToken.Delete(tok)
}

// RevokeLocalHTMLByTab 立即吊销指定会话标签页绑定的全部 plume-local 令牌。
func RevokeLocalHTMLByTab(sessionID, tabID string) {
	sid := strings.TrimSpace(sessionID)
	tid := strings.TrimSpace(tabID)
	localByToken.Range(func(k, v any) bool {
		if e, ok := v.(*localTokenEntry); ok && e.sessionID == sid && e.tabID == tid {
			localByToken.Delete(k)
		}
		return true
	})
}

// RevokeLocalHTMLBySession 立即吊销指定会话绑定的全部 plume-local 令牌。
func RevokeLocalHTMLBySession(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	localByToken.Range(func(k, v any) bool {
		if e, ok := v.(*localTokenEntry); ok && e.sessionID == sid {
			localByToken.Delete(k)
		}
		return true
	})
}

// MigrateLocalHTMLTokens 在草稿会话转正时将旧会话绑定的 plume-local 令牌原子改绑至新正式会话，
// 采用拷贝替换新 entry 避免原地修改已发布指针触发并发读写竞态。
func MigrateLocalHTMLTokens(fromSID, toSID string) {
	fromClean := strings.TrimSpace(fromSID)
	toClean := strings.TrimSpace(toSID)
	if toClean == "" || fromClean == toClean {
		return
	}
	localByToken.Range(func(k, v any) bool {
		e, ok := v.(*localTokenEntry)
		if !ok || e == nil {
			return true
		}
		match := e.sessionID == fromClean || (fromClean == "" && e.sessionID == "_default")
		if !match {
			return true
		}
		cp := *e
		cp.sessionID = toClean
		localByToken.Store(k, &cp)
		return true
	})
}

// RevokeAllLocalHTML 立即吊销进程内全部已签发的 plume-local 令牌（插件 Deactivate 时调用）。
func RevokeAllLocalHTML() {
	localByToken.Range(func(k, _ any) bool {
		localByToken.Delete(k)
		return true
	})
}

// LocalHTMLHandler 返回供生产协议与无头 HTTP 测试共用的本机单 .html 处理器（每次请求现读盘并防软链 TOCTOU）。
func LocalHTMLHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		tok := strings.TrimSpace(r.URL.Host)
		reqPath := strings.TrimPrefix(r.URL.Path, "/")
		if tok == "" || (reqPath != "" && reqPath != "index.html") {
			http.NotFound(w, r)
			return
		}
		raw, ok := localByToken.Load(tok)
		var entry *localTokenEntry
		if ok {
			entry, _ = raw.(*localTokenEntry)
		}
		if !ok || entry == nil || entry.filePath == "" {
			http.NotFound(w, r)
			return
		}

		// 强校验请求来源 Page 必须严格等于令牌绑定的 Page，阻断任意跨页/无主读取。
		caller := callerPageFn(r.Context())
		if entry.boundPage == nil || caller == nil || caller != entry.boundPage {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}

		body, status := readVerifiedLocalHTML(entry.filePath, entry.policyOpts)
		if status != http.StatusOK {
			http.Error(w, http.StatusText(status), status)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store, max-age=0")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(body)
		}
	})
}

func readVerifiedLocalHTML(filePath string, opts domain.PolicyOptions) ([]byte, int) {
	// 1. os.Lstat 拒绝符号链接、目录与非常规文件。
	linfo, err := os.Lstat(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, http.StatusNotFound
		}
		return nil, http.StatusForbidden
	}
	if linfo.Mode()&os.ModeSymlink != 0 || linfo.IsDir() || !linfo.Mode().IsRegular() {
		return nil, http.StatusForbidden
	}

	// 2. 重新执行 EvalSymlinks，阻断父目录链在注册后被替换为符号链接指向敏感路径的 TOCTOU 攻击。
	realPath, err := filepath.EvalSymlinks(filePath)
	if err != nil {
		return nil, http.StatusForbidden
	}
	realPath = filepath.Clean(realPath)
	if realPath != filepath.Clean(filePath) {
		return nil, http.StatusForbidden
	}

	// 3. 重新执行 .html/.htm 后缀、敏感目录与工作区边界校验。
	if err := domain.ValidateLocalHTMLReopen(realPath, opts); err != nil {
		return nil, http.StatusForbidden
	}

	// 4. 打开句柄后复核 f.Stat() 为常规非软链文件且与 Lstat 指向同一文件，彻底堵死打开窗口 TOCTOU。
	f, err := os.Open(realPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, http.StatusNotFound
		}
		return nil, http.StatusForbidden
	}
	defer func() { _ = f.Close() }()

	finfo, err := f.Stat()
	if err != nil || finfo.Mode()&os.ModeSymlink != 0 || finfo.IsDir() || !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		return nil, http.StatusForbidden
	}

	body, err := io.ReadAll(io.LimitReader(f, maxLocalHTMLBytes+1))
	if err != nil {
		return nil, http.StatusInternalServerError
	}
	if len(body) > maxLocalHTMLBytes {
		return nil, http.StatusRequestEntityTooLarge
	}
	return body, http.StatusOK
}

//go:embed preload_overlay.js
var browserPreloadOverlayJS string

//go:embed preload.js
var browserPreloadJS string

//go:embed serp_extract.js
var browserSERPExtractJS string

// PreloadScript 返回注入 PageOptions.PreloadScript（配合 PreloadAllFrames: true）的脚本文本。
func PreloadScript() string {
	return browserPreloadOverlayJS + "\n" + browserPreloadJS
}

// SearchPreloadScript 返回后台搜索与渲染兜底 WebView 专用的 Preload 脚本文本（含 SERP 与正文提取器）。
func SearchPreloadScript() string {
	return browserPreloadOverlayJS + "\n" + browserPreloadJS + "\n" + browserSERPExtractJS
}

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

func isBlankOrUncommittedURL(raw string) bool {
	low := strings.ToLower(strings.TrimSpace(raw))
	return low == "" || low == "about:blank" || low == "about:srcdoc"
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
	WallSignals domain.WallSignals       `json:"wallSignals"`
}

type articleEvalPayload struct {
	Stale       bool               `json:"stale"`
	Ready       bool               `json:"ready"`
	ReadyState  string             `json:"readyState"`
	URL         string             `json:"url"`
	Title       string             `json:"title"`
	HTML        string             `json:"html"`
	Text        string             `json:"text"`
	WallSignals domain.WallSignals `json:"wallSignals"`
}

func buildAgentSearchURL(st domain.Settings, query, topic string) string {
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
	scheme, _, host, ok := domain.NormalizeOrigin(trimmed)
	if !ok || (scheme != "http" && scheme != "https") || domain.IsPrivateOrLoopbackHost(host) {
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
		_, _, cfgHost, ok := domain.NormalizeOrigin(configuredOrigin)
		return ok && strings.TrimPrefix(host, "www.") == strings.TrimPrefix(cfgHost, "www.")
	}
}

func buildRenderedPage(p articleEvalPayload, fallbackURL string) websearch.RenderedPage {
	finalURL := firstNonEmptyString(p.URL, fallbackURL)
	if strings.TrimSpace(p.HTML) != "" {
		return websearch.RenderedPage{
			URL:         finalURL,
			Title:       strings.TrimSpace(p.Title),
			Text:        p.HTML,
			IsHTML:      true,
			ContentType: "text/html; charset=utf-8",
		}
	}
	return websearch.RenderedPage{
		URL:         finalURL,
		Title:       strings.TrimSpace(p.Title),
		Text:        strings.TrimSpace(p.Text),
		IsHTML:      false,
		ContentType: "text/plain; charset=utf-8",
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
	ctx context.Context,
	slot *searchSlot,
	maxWait time.Duration,
	evalCode string,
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
		// 严格等待本次目标导航真正 commit（OnDidNavigate），物理杜绝复用槽读取上一页残留 DOM。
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
