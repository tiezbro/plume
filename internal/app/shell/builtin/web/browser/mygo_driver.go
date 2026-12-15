// mygo_driver.go 实现基于 MyGo v1.0 WebView 的 BrowserDriver 适配：
// 独立持久化分区 mygo.NewSession("plume-browser")、强制 Untrusted:true、弹出窗跨窗 WebView 工厂切换、
// 真弹窗安全守卫、Cookie 同步接收器、站点数据清理以及无 WebView 优雅降级。
package browser

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"plume/internal/app/state"
	domain "plume/internal/plugin/builtin/web/browser"
)

// InspectCapture 表示元素检查模式捕获到的页面元素结构化信息。
type InspectCapture struct {
	URL       string            `json:"url"`
	Title     string            `json:"title"`
	Selector  string            `json:"selector"`
	Tag       string            `json:"tag"`
	Text      string            `json:"text"`
	OuterHTML string            `json:"outerHTML"`
	Styles    map[string]string `json:"styles"`
}

// FormatInspectPrompt 把元素检查捕获结果格式化为清晰紧凑的 Markdown 上下文块。
func FormatInspectPrompt(cap *InspectCapture) string {
	if cap == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("请参考我在内置浏览器中选中的页面元素：\n")
	if cap.URL != "" {
		fmt.Fprintf(&b, "- 页面地址：%s\n", cap.URL)
	}
	if cap.Selector != "" {
		fmt.Fprintf(&b, "- CSS 选择器：`%s`\n", cap.Selector)
	}
	if len(cap.Styles) > 0 {
		var pairs []string
		for _, k := range slices.Sorted(maps.Keys(cap.Styles)) {
			if v := strings.TrimSpace(cap.Styles[k]); v != "" {
				pairs = append(pairs, fmt.Sprintf("%s: %s", k, v))
			}
		}
		if len(pairs) > 0 {
			fmt.Fprintf(&b, "- 计算样式：`%s`\n", strings.Join(pairs, "; "))
		}
	}
	if html := strings.TrimSpace(cap.OuterHTML); html != "" {
		fmt.Fprintf(&b, "\n```html\n%s\n```\n", html)
	}
	return b.String()
}

const (
	pendingPopupTTL     = 10 * time.Second
	popupSettleTimeout  = 8 * time.Second
	popupSettleInterval = 80 * time.Millisecond
)

type pendingPopupEntry struct {
	createdAt  time.Time
	opener     popupOpenerAdapter
	initialURL string
}

type sessionWebViewFactory struct {
	popout     bool
	windowID   string
	factoryPtr uintptr
	create     func(mygo.WebViewOptions) (*mygo.WebView, error)
}

// MyGoDriver 把领域层 BrowserDriver 绑定到 Plume 的独立分区 WebView 会话。
type MyGoDriver struct {
	app              *state.App
	mainWindow       func() *mygo.Window
	session          atomic.Pointer[mygo.Session]
	sessionOnce      sync.Once
	sessionFactories sync.Map // string -> sessionWebViewFactory
	approvedCheck    atomic.Pointer[func(sessionID, rawURL string) bool]
	onBgOpen         func(sessionID, rawURL string)
	onPageNote       func()
	onPageMeta       func(sessionID, tabID string)
	onPopupLogin     func(sessionID, tabID string, res domain.PopupLoginResult)
	popupSettleFn    func(ctx context.Context, opener popupOpenerAdapter) (domain.PageSnapshot, error)
	pendingPopups    atomic.Pointer[[]pendingPopupEntry]
	nowFn            func() time.Time
	popupHookOff     atomic.Pointer[func()]
	closed           atomic.Bool
	closeCtx         context.Context
	closeCancel      context.CancelFunc
}

// NewMyGoDriver 构造 MyGo 原生 WebView 驱动。
func NewMyGoDriver(a *state.App, mainWindow func() *mygo.Window, onBgOpen func(sessionID, rawURL string), onPageNote func()) *MyGoDriver {
	closeCtx, closeCancel := context.WithCancel(context.Background())
	return &MyGoDriver{
		app:         a,
		mainWindow:  mainWindow,
		onBgOpen:    onBgOpen,
		onPageNote:  onPageNote,
		closeCtx:    closeCtx,
		closeCancel: closeCancel,
	}
}

// SetApprovedOriginChecker 注入当前会话已获批站点的校验函数（供 Agent 模式 OnWillNavigate 拦截跨源跳转）。
func (d *MyGoDriver) SetApprovedOriginChecker(fn func(sessionID, rawURL string) bool) {
	if fn == nil {
		d.approvedCheck.Store(nil)
		return
	}
	cp := fn
	d.approvedCheck.Store(&cp)
}

// BindSessionFactory 绑定或切换指定会话渲染窗口的 WebView 工厂；
// 优先以非空 windowID 判定窗口切换（避免不同窗口闭包共享同一代码指针碰撞），切换时返回 true。
func (d *MyGoDriver) BindSessionFactory(sessionID string, popout bool, windowID string, reqFactory func(mygo.WebViewOptions) *mygo.WebView) bool {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = "_default"
	}
	winID := strings.TrimSpace(windowID)
	var ptr uintptr
	var wrapped func(mygo.WebViewOptions) (*mygo.WebView, error)
	if reqFactory != nil {
		ptr = reflect.ValueOf(reqFactory).Pointer()
		wrapped = func(opts mygo.WebViewOptions) (*mygo.WebView, error) {
			wv := reqFactory(opts)
			if wv == nil {
				return nil, domain.ErrDriverUnavailable
			}
			return wv, nil
		}
	}
	next := sessionWebViewFactory{
		popout:     popout,
		windowID:   winID,
		factoryPtr: ptr,
		create:     wrapped,
	}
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
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	d.sessionFactories.Delete(sid)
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

// Close 释放驱动注册的全局真弹窗守卫回调并清理工厂缓存与挂起记录。
func (d *MyGoDriver) Close() {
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

func (d *MyGoDriver) resolveFactory(sessionID string) func(mygo.WebViewOptions) (*mygo.WebView, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = "_default"
	}
	if v, ok := d.sessionFactories.Load(sid); ok {
		if entry, ok := v.(sessionWebViewFactory); ok && entry.create != nil {
			return entry.create
		}
	}
	if d.app != nil && d.app.Host.NewWebView != nil {
		return d.app.Host.NewWebView
	}
	return nil
}

func (d *MyGoDriver) now() time.Time {
	if d.nowFn != nil {
		return d.nowFn()
	}
	return time.Now()
}

func prunePendingPopupsSlice(src []pendingPopupEntry, now time.Time) []pendingPopupEntry {
	if len(src) == 0 {
		return nil
	}
	cutoff := now.Add(-pendingPopupTTL)
	keep := make([]pendingPopupEntry, 0, len(src))
	for _, entry := range src {
		if !entry.createdAt.Before(cutoff) {
			keep = append(keep, entry)
		}
	}
	return keep
}

func (d *MyGoDriver) ensurePopupWindowGuard() {
	if d.popupHookOff.Load() != nil {
		return
	}
	off := mygo.App.OnWindowCreated(func(w *mygo.Window) {
		if w == nil || w.Page() == nil {
			return
		}
		entry, ok := d.consumePendingPopup()
		if !ok {
			return
		}
		d.attachPopupWindow(w.Page(), w.OnClosed, entry)
	})
	if !d.popupHookOff.CompareAndSwap(nil, &off) && off != nil {
		off()
	}
}

func (d *MyGoDriver) attachPopupWindow(pg popupPageAdapter, onClosed func(func()) func(), entry pendingPopupEntry) {
	var lastPopupURL atomic.Pointer[string]
	if initURL := strings.TrimSpace(entry.initialURL); initURL != "" {
		cp := initURL
		lastPopupURL.Store(&cp)
	}
	configurePopupPageWithTracker(pg, func(u string) {
		cp := u
		lastPopupURL.Store(&cp)
	})
	if onClosed == nil || entry.opener == nil {
		return
	}
	var once sync.Once
	onClosed(func() {
		once.Do(func() {
			popupURL := ""
			if ptr := lastPopupURL.Load(); ptr != nil {
				popupURL = *ptr
			}
			d.handlePopupClosed(entry, popupURL)
		})
	})
}

func (d *MyGoDriver) handlePopupClosed(entry pendingPopupEntry, popupURL string) {
	if d.closed.Load() || entry.opener == nil || entry.opener.IsClosed() {
		return
	}
	entry.opener.ReloadForPopupWriteback()
	baseCtx := d.closeCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	go func() {
		ctx, cancel := context.WithTimeout(baseCtx, popupSettleTimeout)
		defer cancel()
		snap, err := d.settlePopupOpener(ctx, entry.opener)
		if err != nil || d.closed.Load() || entry.opener.IsClosed() || ctx.Err() != nil {
			return
		}
		wall := domain.DetectWall(snap.WallSignals)
		res := domain.PopupLoginResult{
			PopupURL:    popupURL,
			OpenerURL:   firstNonEmptyString(snap.URL, entry.opener.URL()),
			OpenerTitle: firstNonEmptyString(snap.Title, entry.opener.Title()),
			Wall:        wall.Wall,
			WallCleared: wall.Wall == domain.WallNone,
			CompletedAt: d.now(),
		}
		entry.opener.ApplyPopupWriteback(res)
		if d.onPopupLogin != nil {
			d.onPopupLogin(entry.opener.SessionID(), entry.opener.TabID(), res)
		}
	}()
}

func (d *MyGoDriver) settlePopupOpener(ctx context.Context, opener popupOpenerAdapter) (domain.PageSnapshot, error) {
	if d.popupSettleFn != nil {
		return d.popupSettleFn(ctx, opener)
	}
	ticker := time.NewTicker(popupSettleInterval)
	defer ticker.Stop()
	var lastSnap domain.PageSnapshot
	var lastSig string
	stableHits := 0
	sample := func() (domain.PageSnapshot, bool, error) {
		if opener.IsClosed() {
			return domain.PageSnapshot{}, false, context.Canceled
		}
		snap, err := opener.ReadSnapshot(ctx, domain.PageReadRequest{MaxChars: domain.DefaultReadChars})
		if err != nil {
			return lastSnap, false, err
		}
		lastSnap = snap
		sig := fmt.Sprintf("%s|%s|%d|%d", snap.URL, snap.Title, snap.TotalChars, len(snap.Elements))
		if !opener.IsLoading() && sig == lastSig && (snap.TotalChars > 0 || len(snap.Elements) > 0 || strings.TrimSpace(snap.Title) != "") {
			stableHits++
			if stableHits >= 2 {
				return lastSnap, true, nil
			}
		} else {
			lastSig = sig
			stableHits = 0
		}
		return lastSnap, false, nil
	}
	for {
		select {
		case <-ctx.Done():
			return lastSnap, nil
		case <-ticker.C:
			snap, done, err := sample()
			if err != nil {
				return lastSnap, err
			}
			if done {
				return snap, nil
			}
		}
	}
}

func (d *MyGoDriver) markPendingPopup(opener popupOpenerAdapter, initialURL string) {
	d.ensurePopupWindowGuard()
	now := d.now()
	entry := pendingPopupEntry{createdAt: now, opener: opener, initialURL: strings.TrimSpace(initialURL)}
	for {
		cur := d.pendingPopups.Load()
		var base []pendingPopupEntry
		if cur != nil {
			base = *cur
		}
		next := append(prunePendingPopupsSlice(base, now), entry)
		if d.pendingPopups.CompareAndSwap(cur, &next) {
			return
		}
	}
}

func (d *MyGoDriver) consumePendingPopup() (pendingPopupEntry, bool) {
	now := d.now()
	for {
		cur := d.pendingPopups.Load()
		var base []pendingPopupEntry
		if cur != nil {
			base = *cur
		}
		kept := prunePendingPopupsSlice(base, now)
		if len(kept) == 0 {
			if cur == nil || d.pendingPopups.CompareAndSwap(cur, nil) {
				return pendingPopupEntry{}, false
			}
			continue
		}
		first := kept[0]
		next := kept[1:]
		var nextPtr *[]pendingPopupEntry
		if len(next) > 0 {
			nextPtr = &next
		}
		if d.pendingPopups.CompareAndSwap(cur, nextPtr) {
			return first, true
		}
	}
}

func (d *MyGoDriver) isOriginApproved(sessionID, rawURL string) bool {
	fnPtr := d.approvedCheck.Load()
	if fnPtr == nil || *fnPtr == nil {
		return false
	}
	return (*fnPtr)(sessionID, rawURL)
}

// buildBrowserPageOptions 构造内置浏览器主标签 WebView 的安全页面配置：强制 Untrusted:true。
func buildBrowserPageOptions(sess *mygo.Session) mygo.PageOptions {
	return mygo.PageOptions{
		Session:          sess,
		Untrusted:        true,
		DevTools:         mygo.DevToolsEnabled,
		PreloadScript:    PreloadScript(),
		PreloadAllFrames: true,
		SwipeNavigation:  true,
	}
}

// Session 返回或懒创建独立持久化分区 "plume-browser"（无 WebView 环境返回 nil 零 panic）。
func (d *MyGoDriver) Session() *mygo.Session {
	if sess := d.session.Load(); sess != nil {
		return sess
	}
	if !mygo.WebViewAvailable() {
		return nil
	}
	d.sessionOnce.Do(func() {
		d.session.Store(mygo.NewSession("plume-browser"))
	})
	return d.session.Load()
}

// SetCookie 实现 domain.SessionCookieSink，向独立分区写入同步 Cookie。
func (d *MyGoDriver) SetCookie(c domain.SyncCookie) error {
	sess := d.Session()
	if sess == nil {
		return domain.ErrDriverUnavailable
	}
	return sess.Cookies.Set(toMyGoCookie(c))
}

// DeleteCookie 实现 domain.SessionCookieSink，从独立分区移除指定 Cookie。
func (d *MyGoDriver) DeleteCookie(c domain.SyncCookie) error {
	sess := d.Session()
	if sess == nil {
		return domain.ErrDriverUnavailable
	}
	return sess.Cookies.Delete(toMyGoCookie(c))
}

// ClearSiteData 清空 plume-browser 独立分区内的全部 Cookie、存储与缓存。
func (d *MyGoDriver) ClearSiteData() error {
	sess := d.Session()
	if sess == nil {
		return nil
	}
	return sess.ClearData(mygo.SiteDataAll)
}

func (d *MyGoDriver) policyOptionsFor(sessionID string, extraRoots []string) domain.PolicyOptions {
	var opts domain.PolicyOptions
	if d.app != nil {
		if d.app.RT != nil && d.app.RT.Data != nil && d.app.RT.Data.DataDir != "" {
			opts.DataDir = d.app.RT.Data.DataDir
		} else {
			opts.DataDir = d.app.DataDir
		}
		if d.app.RT != nil && d.app.RT.Data != nil && d.app.RT.Data.Store != nil && strings.TrimSpace(sessionID) != "" {
			if sum, err := d.app.RT.Data.Store.Get(context.Background(), sessionID); err == nil {
				opts.CWD = sum.CWD
			}
		} else if d.app.RT == nil || !d.app.RT.HasDispatch() {
			opts.CWD = d.app.SessionCWD(sessionID)
		}
	}
	if len(extraRoots) > 0 {
		opts.ExtraRoots = append([]string(nil), extraRoots...)
	}
	return opts
}

// NewPage 创建一个绑定到当前窗口与独立分区的浏览器页面句柄；无 WebView 环境自动降级为只读占位句柄。
func (d *MyGoDriver) NewPage(ctx context.Context, sessionID, tabID string, target domain.ResolvedTarget) (domain.PageHandle, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	factory := d.resolveFactory(sessionID)
	if factory == nil || !mygo.WebViewAvailable() {
		return newFallbackPage(target.URL, target.DisplayLabel), nil
	}
	// 本地 HTML 先建 about:blank 拿到 *mygo.Page 后强绑定令牌，再 LoadURL，杜绝 CallerPage 未绑定竞态。
	initialURL := target.URL
	if target.Kind == domain.TargetLocalHTML {
		initialURL = "about:blank"
	}
	wv, err := factory(mygo.WebViewOptions{
		URL:  initialURL,
		Page: buildBrowserPageOptions(d.Session()),
	})
	if err != nil || wv == nil {
		return newFallbackPage(target.URL, target.DisplayLabel), nil
	}
	polOpts := d.policyOptionsFor(sessionID, target.AllowedRoots)
	mp := newMyGoPage(d, sessionID, tabID, wv, target.URL, target.DisplayLabel, polOpts)
	mp.wireEvents()
	if target.Kind == domain.TargetLocalHTML && target.LocalPath != "" {
		if pg := wv.Page(); pg != nil {
			tok, localURL := RegisterLocalHTMLForPage(target.LocalPath, sessionID, tabID, pg, polOpts)
			if tok == "" || localURL == "" {
				mp.Close()
				return nil, domain.ErrInvalidLocalHTML
			}
			mp.updateState(func(s *mygoPageState) {
				s.localToken = tok
			})
			if lErr := pg.LoadURL(localURL); lErr != nil {
				mp.Close()
				return nil, lErr
			}
		}
	}
	return mp, nil
}
