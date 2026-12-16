// browser_driver.go 实现内嵌全帧 Preload 垫片与 MyGo 原生 WebView 驱动 MyGoDriver：
// 严格区分预览零落盘临时会话与内置浏览器持久化分区 "plume-browser"，均强制 Untrusted:true，
// 并承载真弹窗安全守卫、登录回写、Cookie 同步接收器与无 WebView 降级占位页。
package web

import (
	"context"
	_ "embed"
	"log"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"plume/internal/app/state/extensions/browserdata"
)

//go:embed preload_overlay.js
var browserPreloadOverlayJS string

//go:embed preload.js
var browserPreloadJS string

//go:embed serp_extract.js
var browserSERPExtractJS string

// BrowserPreloadScript 返回内置浏览器主标签页的全帧 Preload 脚本文本。
func BrowserPreloadScript() string {
	return browserPreloadOverlayJS + "\n" + browserPreloadJS
}

// SearchPreloadScript 返回后台搜索与渲染兜底 WebView 专用的 Preload 脚本文本（含 SERP 与正文提取器）。
func SearchPreloadScript() string {
	return browserPreloadOverlayJS + "\n" + browserPreloadJS + "\n" + browserSERPExtractJS
}

type sessionWebViewFactory struct {
	popout     bool
	windowID   string
	factoryPtr uintptr
	create     WebViewFactory
}

type realWVHandle struct {
	wv               *mygo.WebView
	sessionKind      WebViewSessionKind
	untrusted        bool
	devTools         mygo.DevTools
	preloadAllFrames bool
	captureGate      CaptureGate
}

func (h *realWVHandle) WebView() *mygo.WebView          { return h.wv }
func (h *realWVHandle) Page() *mygo.Page                { return h.wv.Page() }
func (h *realWVHandle) SessionKind() WebViewSessionKind { return h.sessionKind }
func (h *realWVHandle) Untrusted() bool                 { return h.untrusted }
func (h *realWVHandle) DevToolsMode() mygo.DevTools     { return h.devTools }
func (h *realWVHandle) PreloadAllFrames() bool          { return h.preloadAllFrames }
func (h *realWVHandle) LoadURL(rawURL string) error {
	if pg := h.wv.Page(); pg != nil {
		return pg.LoadURL(rawURL)
	}
	return ErrDriverUnavailable
}
func (h *realWVHandle) EvalContext(ctx context.Context, code string) (any, error) {
	if pg := h.wv.Page(); pg != nil {
		return pg.EvalContext(ctx, code)
	}
	return nil, ErrDriverUnavailable
}
func (h *realWVHandle) CapturePage() ([]byte, error) { return h.wv.CapturePage() }
func (h *realWVHandle) CaptureGate() *CaptureGate    { return &h.captureGate }
func (h *realWVHandle) IsDestroyed() bool            { return h.wv == nil || h.wv.IsDestroyed() }
func (h *realWVHandle) Destroy() {
	if h.wv != nil && !h.wv.IsDestroyed() {
		if pg := h.wv.Page(); pg != nil {
			pg.SetAudioMuted(true)
			// 销毁前加载空白页切断后台音视频解码，失败时仍继续释放 WebView。
			_ = pg.LoadURL("about:blank")
		}
		h.wv.Destroy()
	}
}

// MyGoDriver 实现 PageDriver 与 SessionCookieSink，将预览与内置浏览器分别绑定到物理隔离的 MyGo Session。
type MyGoDriver struct {
	svc              *Service
	session          atomic.Pointer[mygo.Session]
	sessionOnce      sync.Once
	sessionFactories sync.Map // string -> sessionWebViewFactory
	approvedCheck    atomic.Pointer[func(sessionID, rawURL string) bool]
	pendingPopups    atomic.Pointer[[]pendingPopupEntry]
	popupHookOff     atomic.Pointer[func()]
	closed           atomic.Bool
	closeCtx         context.Context
	closeCancel      context.CancelFunc
}

// NewMyGoDriver 构造绑定到指定桌面 WebView 宿主服务的原生驱动。
func NewMyGoDriver(svc *Service) *MyGoDriver {
	baseCtx := context.Background()
	if svc != nil && svc.lifeCtx != nil {
		baseCtx = svc.lifeCtx
	}
	closeCtx, closeCancel := context.WithCancel(baseCtx)
	return &MyGoDriver{
		svc:         svc,
		closeCtx:    closeCtx,
		closeCancel: closeCancel,
	}
}

// SetApprovedOriginChecker 注入会话已获批站点校验函数（供 Agent 模式 OnWillNavigate 拦截跨源跳转）。
func (d *MyGoDriver) SetApprovedOriginChecker(fn func(sessionID, rawURL string) bool) {
	if d == nil {
		return
	}
	if fn == nil {
		d.approvedCheck.Store(nil)
		return
	}
	cp := fn
	d.approvedCheck.Store(&cp)
}

// BindSessionFactory 绑定或切换指定会话渲染窗口的 WebView 工厂；窗口实际切换时返回 true。
func (d *MyGoDriver) BindSessionFactory(
	sessionID string,
	popout bool,
	windowID string,
	reqFactory func(mygo.WebViewOptions) *mygo.WebView,
) bool {
	if d == nil {
		return false
	}
	sid := normalizeSessionID(sessionID)
	winID := strings.TrimSpace(windowID)
	var ptr uintptr
	var wrapped WebViewFactory
	if reqFactory != nil {
		ptr = reflect.ValueOf(reqFactory).Pointer()
		wrapped = func(opts mygo.WebViewOptions) (*mygo.WebView, error) {
			wv := reqFactory(opts)
			if wv == nil {
				return nil, ErrDriverUnavailable
			}
			return wv, nil
		}
	}
	next := sessionWebViewFactory{popout: popout, windowID: winID, factoryPtr: ptr, create: wrapped}
	prevAny, seen := d.sessionFactories.Swap(sid, next)
	if !seen {
		return false
	}
	prev, _ := prevAny.(sessionWebViewFactory)
	return isSessionFactoryChanged(prev, popout, winID, ptr)
}

func isSessionFactoryChanged(prev sessionWebViewFactory, popout bool, winID string, ptr uintptr) bool {
	if prev.popout != popout {
		return true
	}
	if prev.windowID != "" || winID != "" {
		return prev.windowID != winID
	}
	return prev.factoryPtr != ptr
}

// ClearSessionFactory 清理指定会话的弹出窗 WebView 工厂缓存。
func (d *MyGoDriver) ClearSessionFactory(sessionID string) {
	if d == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	d.sessionFactories.Delete(sid)
}

// Close 释放全局真弹窗守卫并清理工厂缓存与挂起弹窗记录。
func (d *MyGoDriver) Close() {
	if d == nil {
		return
	}
	d.closed.Store(true)
	if d.closeCancel != nil {
		d.closeCancel()
	}
	oldOff := d.popupHookOff.Swap(nil)
	d.pendingPopups.Store(nil)
	d.sessionFactories.Range(func(k, _ any) bool {
		d.sessionFactories.Delete(k)
		return true
	})
	if oldOff != nil && *oldOff != nil {
		(*oldOff)()
	}
}

func (d *MyGoDriver) resolveFactory(sessionID string) WebViewFactory {
	if d == nil {
		return nil
	}
	sid := normalizeSessionID(sessionID)
	if v, ok := d.sessionFactories.Load(sid); ok {
		if entry, ok := v.(sessionWebViewFactory); ok && entry.create != nil {
			return entry.create
		}
	}
	if d.svc != nil {
		return d.svc.opts.DefaultNewWebView
	}
	return nil
}

func (d *MyGoDriver) now() time.Time {
	if d != nil && d.svc != nil {
		return d.svc.now()
	}
	return time.Now()
}

func (d *MyGoDriver) isOriginApproved(sessionID, rawURL string) bool {
	fnPtr := d.approvedCheck.Load()
	if fnPtr == nil || *fnPtr == nil {
		return false
	}
	return (*fnPtr)(sessionID, rawURL)
}

// BrowserSession 返回或懒创建内置浏览器独立持久化分区 "plume-browser"（无 WebView 环境返回 nil 零 panic）。
func (d *MyGoDriver) BrowserSession() *mygo.Session {
	if d == nil {
		return nil
	}
	if sess := d.session.Load(); sess != nil {
		return sess
	}
	if !mygo.WebViewAvailable() {
		return nil
	}
	d.sessionOnce.Do(func() {
		d.session.Store(mygo.NewSession(string(SessionPersistentBrowser)))
	})
	return d.session.Load()
}

// NewPreviewPage 在零落盘临时隔离会话与 Untrusted:true 下创建沙箱预览页（协议注册先于建页、绑定先于 LoadURL）。
func (d *MyGoDriver) NewPreviewPage(ctx context.Context, req PageCreateRequest) (PageHandle, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	RegisterProtocols()
	factory := req.Factory
	if factory == nil && d.svc != nil {
		factory = d.svc.opts.DefaultNewWebView
	}
	if factory == nil || !mygo.WebViewAvailable() {
		return nil, nil
	}
	// 初始 URL 留空，拿到 *mygo.Page 完成五元组绑定、同源导航守卫与加载监听后再 LoadURL，杜绝竞态。
	wv, err := factory(mygo.WebViewOptions{
		Page: mygo.PageOptions{
			Session:   mygo.NewEphemeralSession(),
			Untrusted: true,
			DevTools:  mygo.DevToolsDisabled,
		},
	})
	if err != nil || wv == nil {
		return nil, err
	}
	handle := &realWVHandle{
		wv:          wv,
		sessionKind: SessionEphemeral,
		untrusted:   true,
		devTools:    mygo.DevToolsDisabled,
	}
	if pg := wv.Page(); pg != nil {
		if req.OnBeforeLoad != nil {
			if bErr := req.OnBeforeLoad(pg); bErr != nil {
				handle.Destroy()
				return nil, bErr
			}
		}
		pg.SetPermissionHandler(func(mygo.PermissionRequest) bool { return false })
		pg.SetWindowOpenHandler(func(mygo.WindowOpenRequest) *mygo.WindowOptions { return nil })
		wantPrefix := PreviewScheme + "://" + strings.ToLower(strings.TrimSpace(req.Binding.ResourceID)) + "/"
		pg.OnWillNavigate(func(e *mygo.NavigateEvent) {
			if e != nil && !strings.HasPrefix(strings.ToLower(strings.TrimSpace(e.URL)), wantPrefix) {
				e.PreventDefault()
			}
		})
		if req.OnFinishLoad != nil {
			var off func()
			off = pg.OnDidFinishLoad(func() {
				select {
				case req.OnFinishLoad <- struct{}{}:
				default:
				}
				if off != nil {
					off()
				}
			})
		}
		targetURL := strings.TrimSpace(req.URL)
		if targetURL == "" {
			targetURL = SnapshotURL(req.Binding.ResourceID)
		}
		if lErr := pg.LoadURL(targetURL); lErr != nil {
			handle.Destroy()
			return nil, lErr
		}
	}
	return handle, nil
}

// buildBrowserPageOptions 构造内置浏览器主标签 WebView 的安全页面配置：持久化独立分区 + Untrusted:true + 全帧预载。
func buildBrowserPageOptions(sess *mygo.Session) mygo.PageOptions {
	return mygo.PageOptions{
		Session:          sess,
		Untrusted:        true,
		DevTools:         mygo.DevToolsEnabled,
		PreloadScript:    BrowserPreloadScript(),
		PreloadAllFrames: true,
		SwipeNavigation:  true,
	}
}

// NewBrowserPage 创建绑定到持久化分区 "plume-browser" 的浏览器页面句柄；无 WebView 环境降级为只读占位页。
func (d *MyGoDriver) NewBrowserPage(ctx context.Context, req BrowserPageCreateRequest) (BrowserPageHandle, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	RegisterProtocols()
	factory := req.Factory
	if factory == nil {
		factory = d.resolveFactory(req.Binding.SessionID)
	}
	if factory == nil || !mygo.WebViewAvailable() {
		return newFallbackPage(req.Target.URL, req.Target.DisplayLabel), nil
	}
	// 无论 http/https 还是本地 HTML，均先建 about:blank 并完成守卫挂接、初始 agentMode 与令牌绑定，再 LoadURL，杜绝首跳竞态。
	wv, err := factory(mygo.WebViewOptions{
		URL:  "about:blank",
		Page: buildBrowserPageOptions(d.BrowserSession()),
	})
	if err != nil || wv == nil {
		return newFallbackPage(req.Target.URL, req.Target.DisplayLabel), nil
	}
	bp := newBrowserPage(d, d.svc, req.Binding, wv, req.Target.URL, req.Target.DisplayLabel, req.PolicyOpts, req.FromAgent)
	if pg := wv.Page(); pg != nil {
		navURL := req.Target.URL
		if req.Target.Kind == TargetLocalHTML && req.Target.LocalPath != "" {
			tok, localURL := d.svc.RegisterLocalHTML(req.Binding, req.Target.LocalPath, pg, req.PolicyOpts)
			if tok == "" || localURL == "" {
				bp.Close()
				return nil, ErrInvalidLocalHTML
			}
			bp.updateState(func(s *browserPageState) { s.localToken = tok })
			navURL = localURL
		}
		// 因为初始建页是 about:blank，所以先置入加载态与令牌再挂接事件，确保迟到的空白页回调绝不覆写目标 URL。
		if strings.TrimSpace(navURL) != "" {
			bp.updateState(func(s *browserPageState) { s.loading = true })
		}
		bp.wireEvents()
		if strings.TrimSpace(navURL) != "" {
			if lErr := pg.LoadURL(navURL); lErr != nil {
				bp.Close()
				return nil, lErr
			}
		}
	}
	return bp, nil
}

// SetCookie 实现 SessionCookieSink，向 plume-browser 独立分区写入同步 Cookie。
func (d *MyGoDriver) SetCookie(c SyncCookie) error {
	sess := d.BrowserSession()
	if sess == nil {
		return ErrDriverUnavailable
	}
	return normalizeSetCookieErr(sess.Cookies.Set(toMyGoCookie(c)))
}

// DeleteCookie 实现 SessionCookieSink，从 plume-browser 独立分区移除指定 Cookie。
func (d *MyGoDriver) DeleteCookie(c SyncCookie) error {
	sess := d.BrowserSession()
	if sess == nil {
		return ErrDriverUnavailable
	}
	return sess.Cookies.Delete(toMyGoCookie(c))
}

// ClearSiteData 清空 plume-browser 独立分区内的全部 Cookie、存储与缓存。
func (d *MyGoDriver) ClearSiteData() error {
	sess := d.BrowserSession()
	if sess == nil {
		return nil
	}
	return sess.ClearData(mygo.SiteDataAll)
}

func (d *MyGoDriver) openBackgroundTab(binding PageBinding, rawURL string) {
	if d == nil || d.svc == nil || d.svc.browserMgr == nil || d.closed.Load() {
		return
	}
	target, err := ResolveTarget(rawURL, PolicyOptions{})
	if err != nil || target.Kind != TargetHTTP {
		return
	}
	_, _, _ = d.svc.browserMgr.OpenTabWithLease(
		d.closeCtx, binding.Lease, binding.SessionID, binding.SurfaceID, target, true, false,
	)
}

func toMyGoCookie(c SyncCookie) mygo.Cookie {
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

type fallbackPageState struct {
	url      string
	title    string
	viewport ViewportSpec
}

// fallbackPage 在无原生 WebView 环境下提供零 panic、无锁只读占位句柄。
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

func (f *fallbackPage) Load(_ context.Context, target ResolvedTarget) error {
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

func (f *fallbackPage) SetViewport(_ context.Context, vp ViewportSpec) error {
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

func (f *fallbackPage) ReadSnapshot(_ context.Context, _ PageReadRequest) (PageSnapshot, error) {
	return PageSnapshot{URL: f.URL(), Title: f.Title(), Text: "[WebView unavailable in headless mode]"}, nil
}

func (f *fallbackPage) Act(_ context.Context, _ ActRequest) (ActOutcome, error) {
	return ActOutcome{OK: false, Message: "native WebView unavailable"}, nil
}

func (f *fallbackPage) Screenshot(_ context.Context) (ScreenshotResult, error) {
	return ScreenshotResult{}, ErrDriverUnavailable
}

// MigrateSessionFactory 在草稿会话转正时将旧会话（"" / "_default"）绑定的 WebView 工厂原子过继给新正式会话，
// 防止新会话首帧 BindSessionFactory 误判窗口切换而销毁已打开的原生 WebView。
func (d *MyGoDriver) MigrateSessionFactory(fromSID, toSID string) {
	if d == nil {
		return
	}
	fromKey := strings.TrimSpace(fromSID)
	if fromKey == "" {
		fromKey = "_default"
	}
	toKey := strings.TrimSpace(toSID)
	if toKey == "" || fromKey == toKey {
		return
	}
	if v, ok := d.sessionFactories.LoadAndDelete(fromKey); ok {
		d.sessionFactories.LoadOrStore(toKey, v)
	}
}

func (s *Service) initChromeCleanupIndex() {
	if s == nil || s.browserSettings == nil || s.browserSyncer == nil {
		return
	}
	settingsPath := s.browserSettings.Path()
	if settingsPath == "" {
		return
	}
	if err := s.browserSyncer.LoadCleanupIndex(filepath.Join(filepath.Dir(settingsPath), "chrome-cleanup.json")); err != nil {
		log.Printf("browser chrome cleanup index load error: %v", err)
		errCopy := err
		s.cleanupIndexErr.Store(&errCopy)
	}
}

// CleanupIndexError 返回启动加载 Chrome 清理索引时捕获的脱敏错误（无错为 nil）。
func (s *Service) CleanupIndexError() error {
	if s == nil {
		return nil
	}
	if ptr := s.cleanupIndexErr.Load(); ptr != nil {
		return *ptr
	}
	return nil
}

// ConsumeCleanupIndexError 原子读取并清除一次启动期清理索引异常，供宿主展示单次告警提示。
func (s *Service) ConsumeCleanupIndexError() error {
	if s == nil {
		return nil
	}
	if ptr := s.cleanupIndexErr.Swap(nil); ptr != nil {
		return *ptr
	}
	return nil
}

// LifeCtx 返回受桌面 WebView 宿主服务生命周期约束的根上下文。
func (s *Service) LifeCtx() context.Context {
	if s == nil || s.lifeCtx == nil {
		return context.Background()
	}
	return s.lifeCtx
}

// ReconcileChromeSyncOnStartup 按持久化设置与清理索引状态准备启动自恢复或残留项清理动作。
func (s *Service) ReconcileChromeSyncOnStartup() func(context.Context) error {
	if s == nil || s.closed.Load() || s.browserSettings == nil || s.browserSyncer == nil {
		return nil
	}
	cur := s.browserSettings.Get()
	st := s.browserSyncer.Status()
	switch {
	case cur.ChromeCookieSync && cur.ChromeSyncConfirmed && !st.Paused:
		if s.browserSyncer.IsPolling() && s.browserSyncer.DesiredRunning() {
			return nil
		}
		return s.browserSyncer.RequestConfiguration(true, cur.ChromeProfile)
	case !cur.ChromeCookieSync && st.SyncedCount > 0:
		return s.browserSyncer.RequestConfiguration(false, cur.ChromeProfile)
	default:
		return nil
	}
}

// UnloadSessionHandles 关闭并卸载指定会话的全部已加载标签页句柄（移窗或工厂切换时调用）。
func (m *BrowserManager) UnloadSessionHandles(sessionID string) int {
	sid := m.resolvePoolSID(sessionID)
	var toClose []BrowserPageHandle
	m.mutate(func(next *browserManagerState) bool {
		toClose = toClose[:0]
		pool := next.sessions[sid]
		if pool == nil {
			return false
		}
		for _, t := range pool.tabs {
			t.gen++
			t.lastPushedLock = browserdata.LockPushSig{}
			if t.handle != nil {
				toClose = append(toClose, t.handle)
				t.handle, t.loaded = nil, false
			}
		}
		return true
	})
	closeBrowserHandles(toClose)
	if len(toClose) > 0 {
		m.notifyChange()
	}
	return len(toClose)
}

// AgentLock 返回指定会话工作区当前的聚合 Agent 锁定状态快照。
func (m *BrowserManager) AgentLock(sessionID string) AgentLockState {
	return m.loadState().agentLocks[m.resolvePoolSID(sessionID)]
}

// SetAgentLock 兼容单 Agent 签名，把默认调用会话作为 Actor 写入 Per-Tab 锁态。
func (m *BrowserManager) SetAgentLock(sessionID, tabID, actionLabel string, stepIndex, stepTotal int) AgentLockState {
	return m.SetTabAgentLock(sessionID, tabID, AgentActor{}, actionLabel, stepIndex, stepTotal)
}

// SetAgentThinking 兼容单 Agent 签名，将默认调用会话对应的标签锁柔切为思考等待态。
func (m *BrowserManager) SetAgentThinking(sessionID, tabID string) AgentLockState {
	return m.SetTabAgentThinking(sessionID, tabID, AgentActor{})
}

// ReleaseAgentLock 幂等解除指定会话工作区中所有 Agent 的操作锁。
func (m *BrowserManager) ReleaseAgentLock(sessionID, reason string) bool {
	return m.ReleaseAgentLockForActor(sessionID, "", reason)
}
