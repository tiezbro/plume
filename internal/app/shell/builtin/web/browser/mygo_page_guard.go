// mygo_page_guard.go 实现内置浏览器的导航安全校验与带尺寸真弹窗守卫：
// 强制 Untrusted:true、仅放行 http/https、挂全拒权限与导航拦截，以及 Agent 模式跨源与私网跳转阻断。
package browser

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	domain "plume/internal/plugin/builtin/web/browser"
)

type mygoPageState struct {
	sessionID           string
	policyOpts          domain.PolicyOptions
	lastURL             string
	lastTitle           string
	favicon             *ui.Bitmap
	faviconOrigin       string
	localToken          string
	agentMode           bool
	agentModeSynced     bool
	lockState           domain.AgentLockState
	lastBlockedNav      string
	loadError           string
	loadErrorURL        string
	autoNavTimes        []time.Time
	redirectLoopBlocked bool
	redirectLoopURL     string
	crashed             bool
	lastCrashAt         time.Time
	inspectOn           bool
	loading             bool
	canGoBack           bool
	canGoForward        bool
	viewport            domain.ViewportSpec
	containerW          float32
	lastAppliedZoom     float64
	scrollChromeJSON    string
	scrollChromePushed  string
	lastPopupLogin      *domain.PopupLoginResult
}

func newMyGoPage(driver *MyGoDriver, sessionID, tabID string, wv *mygo.WebView, lastURL, lastTitle string, polOpts domain.PolicyOptions) *mygoPage {
	mp := &mygoPage{
		driver: driver,
		tabID:  tabID,
		wv:     wv,
	}
	mp.st.Store(&mygoPageState{
		sessionID:       strings.TrimSpace(sessionID),
		policyOpts:      polOpts,
		lastURL:         lastURL,
		lastTitle:       lastTitle,
		viewport:        domain.NormalizeViewport(domain.ViewportSpec{}),
		lastAppliedZoom: 1.0,
	})
	return mp
}

func (p *mygoPage) loadState() mygoPageState {
	if s := p.st.Load(); s != nil {
		return *s
	}
	return mygoPageState{}
}

func (p *mygoPage) updateState(fn func(*mygoPageState)) mygoPageState {
	for {
		cur := p.st.Load()
		var next mygoPageState
		if cur != nil {
			next = *cur
		}
		fn(&next)
		if p.st.CompareAndSwap(cur, &next) {
			return next
		}
	}
}

const (
	visibleScreenshotTimeout   = 8 * time.Second
	hiddenWinScreenshotTimeout = 2 * time.Second
)

// SetMounted 记录该页 WebView 当前是否挂载于可见原生视口，供 Windows 隐藏态截图快速超时判定。
func (p *mygoPage) SetMounted(v bool) {
	if p != nil {
		p.mounted.Store(v)
	}
}

// SetOffscreenMounted 记录该后台标签页是否挂载于底层不可见真实宿主（供并发截图识别，不解除后台静音）。
func (p *mygoPage) SetOffscreenMounted(v bool) {
	if p != nil {
		p.offscreenMount.Store(v)
	}
}

func (p *mygoPage) screenshotTimeout(goos string) (time.Duration, bool) {
	if goos == "windows" && !p.mounted.Load() && !p.offscreenMount.Load() {
		return hiddenWinScreenshotTimeout, true
	}
	return visibleScreenshotTimeout, false
}

// syncNavFlagsFromPage 在主线程事件回调或初始化阶段刷新导航标志位到无锁原子快照。
func (p *mygoPage) syncNavFlagsFromPage(pg *mygo.Page, loading *bool) {
	if pg == nil {
		return
	}
	back := pg.CanGoBack()
	fwd := pg.CanGoForward()
	p.updateState(func(s *mygoPageState) {
		s.canGoBack = back
		s.canGoForward = fwd
		if loading != nil {
			s.loading = *loading
		}
	})
}

// GoBackNonBlocking 供 UI 工具栏主线程安全触发后退（不调 pg.Eval 避免 await 重入）。
func (p *mygoPage) GoBackNonBlocking() {
	if pg := p.wv.Page(); pg != nil {
		p.updateState(func(s *mygoPageState) { s.loading = true })
		pg.GoBack()
	}
}

// GoForwardNonBlocking 供 UI 工具栏主线程安全触发前进（不调 pg.Eval 避免 await 重入）。
func (p *mygoPage) GoForwardNonBlocking() {
	if pg := p.wv.Page(); pg != nil {
		p.updateState(func(s *mygoPageState) { s.loading = true })
		pg.GoForward()
	}
}

// evalAsyncWithTimeout 在后台协程带超时执行脚本，避免主线程触发 mygo.await 事件循环重入。
func (p *mygoPage) evalAsyncWithTimeout(code string, timeout time.Duration) {
	if p == nil || p.wv == nil || p.wv.IsDestroyed() {
		return
	}
	pg := p.wv.Page()
	if pg == nil {
		return
	}
	go func() {
		if p.wv == nil || p.wv.IsDestroyed() {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		_, _ = pg.EvalContext(ctx, code)
	}()
}

func (p *mygoPage) drainDialogs(ctx context.Context) []domain.DialogRecord {
	pg := p.wv.Page()
	if pg == nil {
		return nil
	}
	val, err := pg.EvalContext(ctx, "window.__plumeDrainDialogs ? window.__plumeDrainDialogs() : ''")
	if err != nil {
		return nil
	}
	raw, _ := val.(string)
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []domain.DialogRecord
	if json.Unmarshal([]byte(raw), &out) != nil {
		return nil
	}
	return out
}

func (p *mygoPage) notifyUI() {
	if p.driver != nil && p.driver.onPageNote != nil {
		p.driver.onPageNote()
	}
}

func (p *mygoPage) notifyMetaUI() {
	if p.driver != nil && p.driver.onPageMeta != nil {
		p.driver.onPageMeta(p.SessionID(), p.tabID)
		return
	}
	p.notifyUI()
}

// applyTitleUpdate 去重并应用网页标题变更，仅在非空标题实际变化时触发元数据刷新，
// 避免 SPA 高频重复上报同名标题导致无谓 UI 重绘。
func (p *mygoPage) applyTitleUpdate(rawTitle string) bool {
	trimmed := strings.TrimSpace(rawTitle)
	if trimmed == "" {
		return false
	}
	changed := false
	p.updateState(func(s *mygoPageState) {
		if s.lastTitle != trimmed {
			s.lastTitle = trimmed
			changed = true
		}
	})
	if !changed {
		return false
	}
	p.notifyMetaUI()
	return true
}

// popupPageAdapter 抽象 *mygo.Page 的安全守卫挂接面，便于无头回归测试验证真弹窗全拒权限与导航拦截。
type popupPageAdapter interface {
	SetPermissionHandler(fn func(req mygo.PermissionRequest) bool)
	SetWindowOpenHandler(fn func(req mygo.WindowOpenRequest) *mygo.WindowOptions)
	OnWillNavigate(fn func(e *mygo.NavigateEvent)) (off func())
}

// popupOpenerAdapter 抽象登录弹窗来源页的重载、快照读取与回写接口，便于无头回归测试。
type popupOpenerAdapter interface {
	SessionID() string
	TabID() string
	IsClosed() bool
	ReloadForPopupWriteback()
	ReadSnapshot(ctx context.Context, req domain.PageReadRequest) (domain.PageSnapshot, error)
	IsLoading() bool
	URL() string
	Title() string
	ApplyPopupWriteback(res domain.PopupLoginResult)
}

// buildPopupWindowOptions 构造带尺寸真弹窗的安全 WindowOptions（显式 Untrusted:true）。
// 仅在 URL 已通过 ResolveTarget 校验为 http/https 后允许创建，绝不放行 file://、javascript: 或 plume-preview://。
func buildPopupWindowOptions(req mygo.WindowOpenRequest, parent *mygo.Window, sess *mygo.Session) *mygo.WindowOptions {
	target, err := domain.ResolveTarget(req.URL, domain.PolicyOptions{})
	if err != nil || target.Kind != domain.TargetHTTP {
		return nil
	}
	w, h := max(req.Width, 360), max(req.Height, 260)
	return &mygo.WindowOptions{
		Title:  target.DisplayLabel,
		Width:  w,
		Height: h,
		Parent: parent,
		Page: mygo.PageOptions{
			Session:   sess,
			Untrusted: true,
			DevTools:  mygo.DevToolsEnabled,
		},
	}
}

// isAllowedPopupNavURL 判断真弹窗内允许导航的 URL：仅放行 http/https 与 about:blank。
func isAllowedPopupNavURL(rawURL string) bool {
	trimmed := strings.TrimSpace(rawURL)
	lower := strings.ToLower(trimmed)
	if lower == "about:blank" {
		return true
	}
	_, _, _, ok := domain.NormalizeOrigin(trimmed)
	return ok
}

// configurePopupPage 为真弹窗页面强制挂载全拒权限、禁止二次弹窗与仅放行 http/https 的 OnWillNavigate 守卫。
func configurePopupPage(pg popupPageAdapter) {
	configurePopupPageWithTracker(pg, nil)
}

func configurePopupPageWithTracker(pg popupPageAdapter, onAllowedURL func(string)) {
	if pg == nil {
		return
	}
	pg.SetPermissionHandler(func(mygo.PermissionRequest) bool { return false })
	pg.SetWindowOpenHandler(func(mygo.WindowOpenRequest) *mygo.WindowOptions { return nil })
	pg.OnWillNavigate(func(e *mygo.NavigateEvent) {
		if e == nil {
			return
		}
		if !isAllowedPopupNavURL(e.URL) {
			e.PreventDefault()
			return
		}
		if onAllowedURL != nil && strings.TrimSpace(e.URL) != "" {
			onAllowedURL(strings.TrimSpace(e.URL))
		}
	})
}

// handleWindowOpen 统一处理页面 window.open 分流：带尺寸真弹窗仅放行 http/https 且强制 Untrusted:true；
// 无尺寸或 target=_blank 走后台标签分流（禁止本地 HTML 且以 fromAgent:false 打开）。
func (p *mygoPage) handleWindowOpen(req mygo.WindowOpenRequest) *mygo.WindowOptions {
	if req.Width > 0 || req.Height > 0 {
		var parent *mygo.Window
		if p.driver != nil && p.driver.mainWindow != nil {
			parent = p.driver.mainWindow()
		}
		var sess *mygo.Session
		if p.driver != nil {
			sess = p.driver.Session()
		}
		opts := buildPopupWindowOptions(req, parent, sess)
		if opts == nil {
			return nil
		}
		if p.driver != nil {
			p.driver.markPendingPopup(p, req.URL)
		}
		return opts
	}
	rawURL := strings.TrimSpace(req.URL)
	if rawURL == "" {
		return nil
	}
	if p.loadState().agentMode {
		allowed, reason := p.shouldAllowNavigation(rawURL)
		if !allowed {
			if reason == "" {
				reason = "Agent 模式下已拦截未获批的 window.open 跳转，请先通过 browser_open 审批"
			}
			p.updateState(func(s *mygoPageState) {
				s.lastBlockedNav = reason
			})
			p.notifyUI()
			return nil
		}
	}
	if p.driver != nil && p.driver.onBgOpen != nil {
		go p.driver.onBgOpen(p.SessionID(), rawURL)
	}
	return nil
}

// shouldAllowNavigation 校验主标签页的 OnWillNavigate 目标地址：
//  1. 非 Agent 模式：仅放行 http/https、about:blank/srcdoc 与本页专属 plume-local 令牌（严禁跨令牌或 file:///plume-preview://）；
//  2. Agent 模式：额外经 domain.CheckAgentNavigation 拦截未获批跨源跳转及私网/回环跳转。
func (p *mygoPage) shouldAllowNavigation(rawURL string) (bool, string) {
	trimmed := strings.TrimSpace(rawURL)
	lower := strings.ToLower(trimmed)

	st := p.loadState()
	agentMode := st.agentMode
	curURL := st.lastURL
	localTok := st.localToken

	if lower == "about:blank" || lower == "about:srcdoc" {
		return true, ""
	}
	if strings.HasPrefix(lower, domain.LocalScheme+"://") {
		u, err := url.Parse(lower)
		if err == nil && localTok != "" && strings.EqualFold(u.Host, localTok) {
			return true, ""
		}
		return false, "跨页或未授权的 plume-local 跳转已被拦截"
	}
	if _, _, _, isHTTP := domain.NormalizeOrigin(trimmed); !isHTTP {
		return false, "已拦截非 http/https 协议跳转"
	}
	if !agentMode {
		return true, ""
	}
	if localTok != "" && curURL == "" {
		curURL = domain.LocalScheme + "://" + localTok + "/index.html"
	}
	return domain.CheckAgentNavigation(curURL, trimmed, func(origin string) bool {
		if p.driver == nil {
			return false
		}
		return p.driver.isOriginApproved(p.SessionID(), origin)
	})
}

type fallbackPageState struct {
	url      string
	title    string
	viewport domain.ViewportSpec
}

// fallbackPage 在无原生 WebView（headless 测试或未启用 WebView）环境下提供零 panic、无锁只读占位。
type fallbackPage struct {
	st atomic.Pointer[fallbackPageState]
}

func newFallbackPage(rawURL, title string) *fallbackPage {
	fp := &fallbackPage{}
	fp.st.Store(&fallbackPageState{url: rawURL, title: title})
	return fp
}

func (f *fallbackPage) loadState() fallbackPageState {
	if s := f.st.Load(); s != nil {
		return *s
	}
	return fallbackPageState{}
}

func (f *fallbackPage) Load(_ context.Context, target domain.ResolvedTarget) error {
	for {
		cur := f.st.Load()
		var next fallbackPageState
		if cur != nil {
			next = *cur
		}
		next.url = target.URL
		next.title = target.DisplayLabel
		if f.st.CompareAndSwap(cur, &next) {
			return nil
		}
	}
}
func (f *fallbackPage) URL() string        { return f.loadState().url }
func (f *fallbackPage) Title() string      { return f.loadState().title }
func (f *fallbackPage) IsLoading() bool    { return false }
func (f *fallbackPage) CanGoBack() bool    { return false }
func (f *fallbackPage) CanGoForward() bool { return false }
func (f *fallbackPage) SetAgentMode(bool)  {}
func (f *fallbackPage) Close()             {}
func (f *fallbackPage) SetViewport(_ context.Context, vp domain.ViewportSpec) error {
	for {
		cur := f.st.Load()
		var next fallbackPageState
		if cur != nil {
			next = *cur
		}
		next.viewport = vp
		if f.st.CompareAndSwap(cur, &next) {
			return nil
		}
	}
}
func (f *fallbackPage) ReadSnapshot(_ context.Context, _ domain.PageReadRequest) (domain.PageSnapshot, error) {
	return domain.PageSnapshot{URL: f.URL(), Title: f.Title(), Text: "[WebView unavailable in headless mode]"}, nil
}
func (f *fallbackPage) Act(_ context.Context, _ domain.ActRequest) (domain.ActOutcome, error) {
	return domain.ActOutcome{OK: false, Message: "native WebView unavailable"}, nil
}
func (f *fallbackPage) Screenshot(_ context.Context) (domain.ScreenshotResult, error) {
	return domain.ScreenshotResult{}, domain.ErrDriverUnavailable
}

func toMyGoCookie(c domain.SyncCookie) mygo.Cookie {
	ss := mygo.CookieSameSiteLax
	switch strings.ToLower(c.SameSite) {
	case "none":
		ss = mygo.CookieSameSiteNone
	case "strict":
		ss = mygo.CookieSameSiteStrict
	}
	return mygo.Cookie{
		Name:     c.Name,
		Value:    c.Value,
		Domain:   c.Domain,
		Path:     c.Path,
		Expires:  c.Expires,
		Secure:   c.Secure,
		HTTPOnly: c.HTTPOnly,
		SameSite: ss,
	}
}
