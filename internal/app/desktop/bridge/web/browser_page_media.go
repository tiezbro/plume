// browser_page_media.go 实现内置浏览器单页句柄的硬静音停媒清场、非阻塞停止/刷新、
// 加载失败状态、自动重定向循环熔断、页面内零 SSRF Favicon 同步、Fit-to-Panel 缩放、Overlay 滚动条同步与内部辅助。
package web

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/extensions/browserdata"
	"plume/internal/infra/platform"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/tokens/theme"
)

// PauseAndMuteMedia 在面板隐藏、切走标签页或切换会话时立即硬件级静音，并异步暂停页面音视频解码。
func (p *browserPage) PauseAndMuteMedia() {
	if p == nil || p.closed.Load() {
		return
	}
	p.hiddenMuted.Store(true)
	if pg := p.activePage(); pg != nil {
		pg.SetAudioMuted(true)
		p.evalAsyncWithTimeout(browserdata.PausePageMediaJS, 250*time.Millisecond)
	}
}

// RestoreHiddenMute 在浏览器面板重新回到可见状态时恢复非用户手动静音的音频输出。
func (p *browserPage) RestoreHiddenMute() {
	if p == nil || p.closed.Load() || !p.hiddenMuted.Swap(false) || p.userMuted.Load() {
		return
	}
	if pg := p.activePage(); pg != nil {
		pg.SetAudioMuted(false)
	}
}

// SetUserMuted 设置用户主动切换的标签页静音状态（跨页面导航持久保持）。
func (p *browserPage) SetUserMuted(muted bool) {
	if p == nil || p.closed.Load() {
		return
	}
	p.userMuted.Store(muted)
	if pg := p.activePage(); pg != nil {
		pg.SetAudioMuted(muted || p.hiddenMuted.Load())
	}
	p.notifyUI()
}

// IsAudible 报告页面当前是否正在发声（来自原生 WebKit/WebView2 音频状态回调）。
func (p *browserPage) IsAudible() bool { return p != nil && !p.closed.Load() && p.audible.Load() }

// IsAudioMuted 报告页面当前是否处于用户静音态。
func (p *browserPage) IsAudioMuted() bool { return p != nil && !p.closed.Load() && p.userMuted.Load() }

// SetOffscreenMounted 标记当前页面是否正处于后台持久保活栈槽位中。
func (p *browserPage) SetOffscreenMounted(v bool) {
	if p != nil {
		p.offscreenMount.Store(v)
	}
}

// SetSessionID 在草稿会话转正过继时原子更新该页面归属会话 ID。
func (p *browserPage) SetSessionID(sessionID string) {
	if p == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	p.updateState(func(st *browserPageState) { st.sessionID = sid })
}

func (p *browserPage) silenceBeforeDestroy() {
	if p == nil || p.wv == nil || p.wv.IsDestroyed() {
		return
	}
	p.audible.Store(false)
	if pg := p.wv.Page(); pg != nil {
		pg.SetAudioMuted(true)
		_ = pg.LoadURL("about:blank")
	}
}

// ReloadNonBlocking 供 UI 工具栏主线程安全触发刷新（不调 pg.Eval 避免 await 重入），同时复位循环熔断与错误态。
func (p *browserPage) ReloadNonBlocking() {
	if pg := p.activePage(); pg != nil {
		p.updateState(func(st *browserPageState) {
			st.loading = true
			resetLoadState(st)
		})
		pg.Reload()
		p.notifyUI()
	}
}

// StopLoadingNonBlocking 供工具栏加载态「✕ 停止」按钮零阻塞中止当前加载与自动刷新。
func (p *browserPage) StopLoadingNonBlocking() {
	if p == nil {
		return
	}
	if pg := p.activePage(); pg != nil {
		pg.Stop()
	}
	p.updateState(func(st *browserPageState) { st.loading = false })
	p.notifyUI()
}

// evaluateWillNavigate 统一执行安全策略与自动重定向死循环熔断判定（纯状态操作，便于无头单测直测）。
func (p *browserPage) evaluateWillNavigate(targetURL string, userInitiated bool, now time.Time) (allow bool, loopTripped bool, blockedReason string) {
	if !userInitiated {
		var tripped bool
		p.updateState(func(st *browserPageState) {
			var next []time.Time
			next, tripped = browserdata.ShouldTripRedirectLoop(st.autoNavTimes, now)
			st.autoNavTimes = next
			if tripped {
				st.redirectLoopBlocked = true
				st.redirectLoopURL = targetURL
				st.loading = false
			}
		})
		if tripped {
			return false, true, ""
		}
	} else {
		p.updateState(resetLoadState)
	}
	allowed, reason := p.shouldAllowNavigation(targetURL)
	if !allowed {
		if reason != "" {
			p.updateState(func(st *browserPageState) { st.lastBlockedNav = reason })
		}
		return false, false, reason
	}
	p.updateState(func(st *browserPageState) {
		st.loading = true
		st.loadError = ""
		st.loadErrorURL = ""
	})
	return true, false, ""
}

func (p *browserPage) recordLoadFailure(err *mygo.LoadError) bool {
	if p == nil || p.closed.Load() {
		return false
	}
	// 初始占位 about:blank / about:srcdoc 被真实目标 LoadURL 取消时，绝不提前将 loading 清为 false。
	if err != nil && isBlankOrUncommittedURL(err.URL) && hasCommittedTarget(p.loadState()) {
		return false
	}
	if err == nil || err.Code == -999 || strings.Contains(strings.ToLower(err.Description), "cancel") {
		p.updateState(func(st *browserPageState) { st.loading = false })
		return true
	}
	msg := strings.TrimSpace(err.Description)
	if msg == "" {
		msg = "ERR"
	}
	p.updateState(func(st *browserPageState) {
		st.loading = false
		st.loadError = msg
		st.loadErrorURL = strings.TrimSpace(err.URL)
	})
	return true
}

// LoadErrorState 返回页面最近一次非取消类加载失败的错误文案与失败 URL。
func (p *browserPage) LoadErrorState() (msg, failedURL string) {
	st := p.loadState()
	return st.loadError, st.loadErrorURL
}

// RedirectLoopState 报告页面是否因非用户高频自动重定向触发熔断。
func (p *browserPage) RedirectLoopState() (blocked bool, targetURL string) {
	st := p.loadState()
	return st.redirectLoopBlocked, st.redirectLoopURL
}

// Favicon 返回当前站点已解码缓存的原生图标位图。
func (p *browserPage) Favicon() *ui.Bitmap {
	if p == nil {
		return nil
	}
	return p.loadState().favicon
}

func pageOriginKey(rawURL string) string { return browserdata.PageOriginKey(rawURL, LocalScheme) }

func decodeFaviconDataURL(raw string) *ui.Bitmap {
	if img := browserdata.DecodeFaviconPNG(raw); img != nil {
		return ui.NewBitmap(img)
	}
	return nil
}

type pageMetaFaviconPayload struct {
	Title   string `json:"title"`
	Favicon string `json:"favicon"`
	Done    bool   `json:"done"`
}

func (p *browserPage) schedulePageMetaAndFaviconSync() {
	if p.activePage() == nil {
		return
	}
	curURL := strings.TrimSpace(p.URL())
	if isBlankOrUncommittedURL(curURL) || strings.HasPrefix(curURL, LocalScheme+"://") {
		return
	}
	origin := pageOriginKey(curURL)
	gen := p.metaSyncGen.Add(1)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		tryOnce := func() bool {
			if p.metaSyncGen.Load() != gen {
				return true
			}
			evalCtx, evalCancel := context.WithTimeout(ctx, 800*time.Millisecond)
			var out pageMetaFaviconPayload
			ok, err := p.evalJSON(evalCtx, browserdata.KickPageMetaAndFaviconJS, &out)
			evalCancel()
			if err != nil || !ok || p.closed.Load() || p.metaSyncGen.Load() != gen {
				return true
			}
			if title := strings.TrimSpace(out.Title); title != "" {
				p.applyTitleUpdate(title)
			}
			if out.Done {
				if bmp := decodeFaviconDataURL(out.Favicon); bmp != nil && origin != "" {
					p.applyFaviconUpdate(origin, bmp, gen)
				}
				return true
			}
			return false
		}

		if tryOnce() {
			return
		}
		ticker := time.NewTicker(220 * time.Millisecond)
		defer ticker.Stop()
		for range 10 {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if tryOnce() {
					return
				}
			}
		}
	}()
}

func (p *browserPage) applyFaviconUpdate(origin string, bmp *ui.Bitmap, gen uint64) bool {
	if p == nil || bmp == nil || origin == "" || p.closed.Load() {
		return false
	}
	if gen > 0 && p.metaSyncGen.Load() != gen {
		return false
	}
	applied := false
	p.updateState(func(st *browserPageState) {
		curOrigin := pageOriginKey(st.lastURL)
		if curOrigin != "" && curOrigin != origin {
			return
		}
		st.favicon = bmp
		st.faviconOrigin = origin
		applied = true
	})
	if applied {
		p.notifyMetaUI()
	}
	return applied
}

// pumpLockPush 以纯无锁 latest-wins 单通道泵向 WebView 推送锁态，防止多 Agent 高频更新堆积后台协程与 IPC 队列。
func (p *browserPage) pumpLockPush() {
	if !p.lockPushBusy.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer p.lockPushBusy.Store(false)
		for {
			if p.IsClosed() {
				p.lockPushPending.Store(nil)
				return
			}
			next := p.lockPushPending.Swap(nil)
			if next == nil {
				return
			}
			pg := p.wv.Page()
			if pg == nil {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
			_, _ = pg.EvalContext(ctx, *next)
			cancel()
			if p.lockPushPending.Load() == nil {
				return
			}
		}
	}()
}

// ProbeStable 实现 QuickProbePage，通过无回流轻探针判断页面稳定，大幅降低多 Agent 并发加载时的 CPU 与回流开销。
func (p *browserPage) ProbeStable(ctx context.Context) (QuickProbe, bool) {
	var out QuickProbe
	ok, err := p.evalJSON(ctx, "window.__plumeProbeStable ? window.__plumeProbeStable() : ''", &out)
	if err != nil || !ok {
		return QuickProbe{}, false
	}
	if strings.HasPrefix(out.URL, LocalScheme+"://") || isBlankOrUncommittedURL(out.URL) {
		out.URL = p.URL()
	} else {
		p.handleRouteUpdate(out.URL, out.Title, nil, nil)
	}
	return out, true
}

// SetViewport 归一化并保存标签页视口配置，并按当前面板宽度应用 Fit-to-Panel 缩放。
func (p *browserPage) SetViewport(_ context.Context, vp ViewportSpec) error {
	norm := NormalizeViewport(vp)
	p.updateState(func(st *browserPageState) { st.viewport = norm })
	p.applyEffectiveZoom(false, true)
	return nil
}

// SyncViewportLayout 在非主线程或测试上下文中按 Fit-to-Panel 等比规则更新 WebKit 缩放（带 0.005 防抖）。
func (p *browserPage) SyncViewportLayout(vp ViewportSpec, availW float32) {
	p.syncViewportLayout(vp, availW, true)
}

// SyncViewportLayoutOnUI 须在 UI 主线程调用：直接同步更新 WebKit 视图缩放（零 Dispatch 延迟），消除切页与首帧闪跳。
func (p *browserPage) SyncViewportLayoutOnUI(vp ViewportSpec, availW float32) {
	p.syncViewportLayout(vp, availW, false)
}

func (p *browserPage) syncViewportLayout(vp ViewportSpec, availW float32, dispatchToUI bool) {
	norm := NormalizeViewport(vp)
	cur := p.loadState()
	// 视口配置未变且容器宽浮动小于 1px 时跳过状态写与缩放重算，消除面板布局亚像素抖动诱发的冗余重排。
	if cur.viewport == norm && availW > 0 && cur.containerW > 0 && math.Abs(float64(availW-cur.containerW)) < 1.0 {
		return
	}
	p.updateState(func(st *browserPageState) {
		st.viewport = norm
		if availW > 0 {
			st.containerW = availW
		}
	})
	p.applyEffectiveZoom(false, dispatchToUI)
}

func (p *browserPage) applyEffectiveZoom(force, dispatchToUI bool) {
	st := p.loadState()
	norm := NormalizeViewport(st.viewport)
	fit := browserdata.ComputeViewportFit(string(norm.Preset), norm.Width, norm.Height, norm.Zoom, st.containerW, 0)
	isIdentity := math.Abs(fit.EffectiveZoom-1.0) <= browserdata.ViewportZoomEps
	// 默认 1.0 倍且从未激活非 1.0 视图缩放时，即使 OnDidFinishLoad(force=true) 也不触碰私有缩放 SPI。
	if isIdentity && !st.scaleApplied {
		return
	}
	if !force && math.Abs(fit.EffectiveZoom-st.lastAppliedZoom) <= browserdata.ViewportZoomEps {
		return
	}
	nextScale := fit.EffectiveZoom
	if isIdentity {
		nextScale = 1.0
	}
	p.updateState(func(cur *browserPageState) {
		cur.lastAppliedZoom = nextScale
		cur.scaleApplied = !isIdentity
	})
	if p.zoomApplyFn != nil {
		p.zoomApplyFn(nextScale)
		return
	}
	if p.activePage() == nil {
		return
	}
	apply := func() {
		curPG := p.activePage()
		if curPG == nil {
			return
		}
		if platform.SetWebViewScale(curPG.NativeHandle(), nextScale) {
			if math.Abs(curPG.ZoomFactor()-1.0) > browserdata.ViewportZoomEps {
				curPG.SetZoomFactor(1.0)
			}
			return
		}
		if math.Abs(curPG.ZoomFactor()-nextScale) > browserdata.ViewportZoomEps {
			curPG.SetZoomFactor(nextScale)
		}
	}
	if dispatchToUI && runtime.GOOS == "darwin" && p.svc != nil && p.svc.opts.PostUI != nil {
		p.svc.opts.PostUI(apply)
		return
	}
	apply()
}

type scrollChromePayload struct {
	Scale         float64 `json:"scale"`
	HoldMs        int     `json:"holdMs"`
	HitWidth      float32 `json:"hitW"`
	WakeWidth     float32 `json:"wakeW"`
	RestWidth     float32 `json:"restW"`
	HoverWidth    float32 `json:"hoverW"`
	MinThumb      float32 `json:"minThumb"`
	RightInset    float32 `json:"rightInset"`
	PageJumpRatio float32 `json:"pageJumpRatio"`
	RestAlpha     float32 `json:"restAlpha"`
	HoverAlpha    float32 `json:"hoverAlpha"`
	DragAlpha     float32 `json:"dragAlpha"`
	InkMutedRGB   string  `json:"inkMutedRGB"`
	InkRGB        string  `json:"inkRGB"`
	IsDark        bool    `json:"isDark"`
}

func encodeScrollChromeJSON(scale float64, darkMix float32, inkMuted, ink s.Color) string {
	dm := theme.QuantizedDarkMix(darkMix)
	m := layout.DefaultOverlayScrollbarMetrics(dm)
	qScale := math.Round(browserdata.ClampViewportZoom(scale)*1000) / 1000
	raw, err := json.Marshal(scrollChromePayload{
		Scale: qScale, HoldMs: m.HoldMs, HitWidth: m.HitWidth, WakeWidth: m.WakeWidth,
		RestWidth: m.RestWidth, HoverWidth: m.HoverWidth, MinThumb: m.MinThumb, RightInset: m.RightInset,
		PageJumpRatio: m.PageJumpRatio, RestAlpha: m.RestAlpha, HoverAlpha: m.HoverAlpha, DragAlpha: m.DragAlpha,
		InkMutedRGB: fmt.Sprintf("%d,%d,%d", inkMuted.R, inkMuted.G, inkMuted.B),
		InkRGB:      fmt.Sprintf("%d,%d,%d", ink.R, ink.G, ink.B),
		IsDark:      dm >= 0.5,
	})
	if err != nil {
		return ""
	}
	return string(raw)
}

// SyncScrollChrome 将 Plume 权威 Overlay 滚动条几何与主题色同步至页面（内容不变时零跨桥调用）。
func (p *browserPage) SyncScrollChrome(r ui.Reader[theme.Palette]) {
	if p == nil || p.closed.Load() || r == nil {
		return
	}
	pal := r.Get()
	st := p.loadState()
	raw := encodeScrollChromeJSON(st.lastAppliedZoom, pal.DarkMix, pal.InkMuted, pal.Ink)
	if raw == "" {
		return
	}
	changed := false
	p.updateState(func(cur *browserPageState) {
		if cur.scrollChromeJSON != raw {
			cur.scrollChromeJSON = raw
			changed = true
		}
	})
	if changed {
		p.pushScrollChromeAsync(false)
	}
}

func (p *browserPage) pushScrollChromeAsync(force bool) {
	if p == nil || p.closed.Load() {
		return
	}
	st := p.loadState()
	raw := st.scrollChromeJSON
	if raw == "" || (!force && st.scrollChromePushed == raw) {
		return
	}
	p.updateState(func(cur *browserPageState) { cur.scrollChromePushed = raw })
	p.evalAsyncWithTimeout("window.__plumeOverlay && window.__plumeOverlay.setScrollChrome && window.__plumeOverlay.setScrollChrome("+raw+")", 1500*time.Millisecond)
}

func (p *browserPage) screenshotTimeout(goos string) (time.Duration, bool) {
	if goos == "windows" && !p.mounted.Load() && !p.offscreenMount.Load() {
		return hiddenWinScreenshotTimeout, true
	}
	return visibleScreenshotTimeout, false
}

func (p *browserPage) evalAsyncWithTimeout(code string, timeout time.Duration) {
	pg := p.activePage()
	if pg == nil {
		return
	}
	go func() {
		if p.activePage() == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		_, _ = pg.EvalContext(ctx, code)
	}()
}

func (p *browserPage) evalJSON(ctx context.Context, code string, dst any) (bool, error) {
	if p == nil {
		return false, ErrDriverUnavailable
	}
	fn := p.evalFn
	if fn == nil {
		pg := p.activePage()
		if pg == nil {
			return false, ErrDriverUnavailable
		}
		fn = pg.EvalContext
	}
	val, err := fn(ctx, code)
	if err != nil {
		return false, err
	}
	raw, _ := val.(string)
	if strings.TrimSpace(raw) == "" {
		return false, nil
	}
	return true, json.Unmarshal([]byte(raw), dst)
}

func (p *browserPage) drainDialogs(ctx context.Context) []DialogRecord {
	var out []DialogRecord
	if ok, err := p.evalJSON(ctx, "window.__plumeDrainDialogs ? window.__plumeDrainDialogs() : ''", &out); err != nil || !ok {
		return nil
	}
	return out
}

func (p *browserPage) notifyUI() {
	if p.svc != nil && p.svc.opts.OnBrowserChange != nil {
		p.svc.opts.OnBrowserChange()
	}
}

func (p *browserPage) notifyMetaUI() {
	if p.svc != nil && p.svc.opts.OnBrowserPageMeta != nil {
		p.svc.opts.OnBrowserPageMeta(p.SessionID(), p.binding.ResourceID)
		return
	}
	p.notifyUI()
}

func (p *browserPage) applyTitleUpdate(rawTitle string) bool {
	return p.handleRouteUpdate("", rawTitle, nil, nil)
}

// syncPageRoute 从原生页面读取实时 URL 与前进/后退状态，并与可选标题一并同步；
// 在已有真实目标时忽略 about:blank/about:srcdoc 占位页状态，未变化时短路零通知。
func (p *browserPage) syncPageRoute(pg *mygo.Page, rawTitle string) {
	if p == nil || p.closed.Load() {
		return
	}
	if pg == nil {
		p.handleRouteUpdate("", rawTitle, nil, nil)
		return
	}
	liveURL := strings.TrimSpace(pg.URL())
	if isBlankOrUncommittedURL(liveURL) && hasCommittedTarget(p.loadState()) {
		return
	}
	title := strings.TrimSpace(rawTitle)
	if title == "" && (isBlankOrUncommittedURL(liveURL) || strings.HasPrefix(liveURL, LocalScheme+"://") || p.loadState().lastURL == liveURL) {
		return
	}
	back, fwd := pg.CanGoBack(), pg.CanGoForward()
	p.handleRouteUpdate(liveURL, title, &back, &fwd)
}

func (p *browserPage) handleRouteBridgePayload(raw string) bool {
	var msg struct {
		URL   string `json:"url"`
		Title string `json:"title"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(raw)), &msg) != nil {
		return false
	}
	u := strings.TrimSpace(msg.URL)
	if isBlankOrUncommittedURL(u) || strings.HasPrefix(u, LocalScheme+"://") {
		return false
	}
	return p.handleRouteUpdate(u, msg.Title, nil, nil)
}

// handleRouteUpdate 统一接收来自 SPA 路由消息、快照/探针或实时 WebView URL 的地址与标题变更，
// 过滤空白与 plume-local 地址并在状态真实变化时通知地址栏刷新。
func (p *browserPage) handleRouteUpdate(rawURL, rawTitle string, back, fwd *bool) bool {
	if p == nil || p.closed.Load() {
		return false
	}
	if u := strings.TrimSpace(rawURL); u != "" && isBlankOrUncommittedURL(u) {
		return false
	}
	title := strings.TrimSpace(rawTitle)
	changed := false
	p.updateState(func(s *browserPageState) {
		if applyPageURL(s, rawURL) {
			changed = true
		}
		if title != "" && s.lastTitle != title {
			s.lastTitle = title
			changed = true
		}
		if back != nil && s.canGoBack != *back {
			s.canGoBack = *back
			changed = true
		}
		if fwd != nil && s.canGoForward != *fwd {
			s.canGoForward = *fwd
			changed = true
		}
	})
	if changed {
		p.notifyMetaUI()
	}
	return changed
}

func (p *browserPage) startRouteSyncLoop(pg *mygo.Page) {
	if p == nil || pg == nil || p.stopCh == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(350 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-p.stopCh:
				return
			case <-ticker.C:
				if p.mounted.Load() && p.activePage() != nil {
					p.syncPageRoute(pg, "")
				}
			}
		}
	}()
}
