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

const pendingPopupTTL = 10 * time.Second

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
	pendingPopups    atomic.Pointer[[]time.Time]
	nowFn            func() time.Time
	popupHookOff     atomic.Pointer[func()]
}

// NewMyGoDriver 构造 MyGo 原生 WebView 驱动。
func NewMyGoDriver(a *state.App, mainWindow func() *mygo.Window, onBgOpen func(sessionID, rawURL string), onPageNote func()) *MyGoDriver {
	return &MyGoDriver{
		app:        a,
		mainWindow: mainWindow,
		onBgOpen:   onBgOpen,
		onPageNote: onPageNote,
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

// Close 释放驱动注册的全局真弹窗守卫回调并清理工厂缓存与挂起记录。
func (d *MyGoDriver) Close() {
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

func prunePendingPopupsSlice(src []time.Time, now time.Time) []time.Time {
	if len(src) == 0 {
		return nil
	}
	cutoff := now.Add(-pendingPopupTTL)
	keep := make([]time.Time, 0, len(src))
	for _, ts := range src {
		if !ts.Before(cutoff) {
			keep = append(keep, ts)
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
		if !d.consumePendingPopup() {
			return
		}
		configurePopupPage(w.Page())
	})
	if !d.popupHookOff.CompareAndSwap(nil, &off) && off != nil {
		off()
	}
}

func (d *MyGoDriver) markPendingPopup() {
	d.ensurePopupWindowGuard()
	now := d.now()
	for {
		cur := d.pendingPopups.Load()
		var base []time.Time
		if cur != nil {
			base = *cur
		}
		next := append(prunePendingPopupsSlice(base, now), now)
		if d.pendingPopups.CompareAndSwap(cur, &next) {
			return
		}
	}
}

func (d *MyGoDriver) consumePendingPopup() bool {
	now := d.now()
	for {
		cur := d.pendingPopups.Load()
		var base []time.Time
		if cur != nil {
			base = *cur
		}
		kept := prunePendingPopupsSlice(base, now)
		if len(kept) == 0 {
			if cur == nil || d.pendingPopups.CompareAndSwap(cur, nil) {
				return false
			}
			continue
		}
		next := kept[1:]
		var nextPtr *[]time.Time
		if len(next) > 0 {
			nextPtr = &next
		}
		if d.pendingPopups.CompareAndSwap(cur, nextPtr) {
			return true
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
