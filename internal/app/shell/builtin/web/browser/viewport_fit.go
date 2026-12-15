// viewport_fit.go 实现内置浏览器固定视口的窄面板等比完整展示（Fit-to-Panel）计算、
// 单一持久 WebView 栈（零拔插 Chrome 级瞬切与并发后台截图保活）以及 Plume Overlay 滚动条规格同步。
package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"runtime"
	"slices"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/platform"
	domain "plume/internal/plugin/builtin/web/browser"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/tokens/theme"
)

const (
	viewportZoomMin       = 0.25
	viewportZoomMax       = 3.0
	viewportZoomEps       = 0.005
	maxPersistentWebViews = 8
)

type viewportFitLayout struct {
	widthFill     bool
	renderW       float32
	boundedH      float32
	fitScale      float64
	effectiveZoom float64
	showFrame     bool
}

type persistentWebViewEntry struct {
	tabID string
	wv    *mygo.WebView
	mp    *mygoPage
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

func clampViewportZoom(z float64) float64 {
	if z <= 0 {
		return 1.0
	}
	if z < viewportZoomMin {
		return viewportZoomMin
	}
	if z > viewportZoomMax {
		return viewportZoomMax
	}
	return z
}

// computeViewportFit 根据目标视口规格与面板实际可用宽高计算 WebView 尺寸与等比缩放倍率：
//  1. 当固定视口目标宽大于可用面板宽（如 desktop 1280px 落入 420px 窄面板）时，WebView 满宽铺开、高度自适应允许纵向滚动，
//     并将 effectiveZoom = clamp(availW/targetW * vp.Zoom, 0.25, 3.0) 下发给 WebKit，使逻辑宽度 window.innerWidth 保持目标桌面宽且零左右裁切；
//  2. 当面板宽足够容纳目标宽时按目标宽居中渲染，高度不超过 availH 避免底部被外层 Overflow(Clip) 砍死无法滚动。
func computeViewportFit(vp domain.ViewportSpec, availW, availH float32) viewportFitLayout {
	norm := domain.NormalizeViewport(vp)
	if norm.Preset == domain.ViewportResponsive || norm.Width <= 0 {
		return viewportFitLayout{
			widthFill:     true,
			fitScale:      1.0,
			effectiveZoom: clampViewportZoom(norm.Zoom),
		}
	}
	targetW, targetH := float32(norm.Width), float32(norm.Height)
	if availW > 0 && targetW > availW {
		fitScale := float64(availW) / float64(targetW)
		return viewportFitLayout{
			widthFill:     true,
			fitScale:      fitScale,
			effectiveZoom: clampViewportZoom(fitScale * norm.Zoom),
		}
	}
	var boundedH float32
	if targetH > 0 && availH > 0 && targetH < availH {
		boundedH = targetH
	}
	return viewportFitLayout{
		widthFill:     false,
		renderW:       targetW,
		boundedH:      boundedH,
		fitScale:      1.0,
		effectiveZoom: clampViewportZoom(norm.Zoom),
		showFrame:     availW > targetW+2,
	}
}

// selectPersistentTabIDs 按「当前激活 > Agent 活跃 > 其余已加载」筛选最多 maxPersistentWebViews 个保活标签 ID，
// 并严格保持 st.tabs 原序返回，确保在保活集合内切标签时 ui.For 零 diff、零拔插、零重建原生 WebView。
func selectPersistentTabIDs(st *browserPanelSnap, hasLoaded func(tabID string) bool) []string {
	if st == nil || len(st.tabs) == 0 {
		return nil
	}
	activeID := ""
	if st.activeTab != nil {
		activeID = st.activeTab.ID
	}
	keep := make(map[string]struct{}, min(len(st.tabs), maxPersistentWebViews))
	addKeep := func(id string) {
		if id == "" || len(keep) >= maxPersistentWebViews {
			return
		}
		if hasLoaded(id) {
			keep[id] = struct{}{}
		}
	}
	addKeep(activeID)
	for _, tab := range st.tabs {
		if len(tab.ActiveAgents) > 0 {
			addKeep(tab.ID)
		}
	}
	for _, tab := range st.tabs {
		addKeep(tab.ID)
	}
	if len(keep) == 0 {
		return nil
	}
	out := make([]string, 0, len(keep))
	for _, tab := range st.tabs {
		if _, ok := keep[tab.ID]; ok {
			out = append(out, tab.ID)
		}
	}
	return out
}

// selectPersistentWebViews 选出应长期驻留在单一栈中的已加载标签（上限 8 个）。
func (p *Plugin) selectPersistentWebViews(sessionID string, st *browserPanelSnap) []persistentWebViewEntry {
	if p.mgr == nil || st == nil || len(st.tabs) == 0 {
		return nil
	}
	byID := make(map[string]persistentWebViewEntry, len(st.tabs))
	for _, tab := range st.tabs {
		_, h, _, ok := p.mgr.TryResolveHandle(sessionID, tab.ID)
		if !ok || h == nil {
			continue
		}
		mp, ok := h.(*mygoPage)
		if !ok || mp == nil || mp.wv == nil || mp.wv.IsDestroyed() {
			continue
		}
		byID[tab.ID] = persistentWebViewEntry{tabID: tab.ID, wv: mp.wv, mp: mp}
	}
	ids := selectPersistentTabIDs(st, func(tabID string) bool {
		_, ok := byID[tabID]
		return ok
	})
	if len(ids) == 0 {
		return nil
	}
	out := make([]persistentWebViewEntry, 0, len(ids))
	for _, id := range ids {
		out = append(out, byID[id])
	}
	return out
}

// buildPersistentWebViewStack 在单一持久 ui.For 栈中同时挂载当前会话的全部已加载标签（含激活页与后台页）：
//   - ZIndex(0) 后台槽位保持与面板完全一致的 Fit-to-Panel 宽与缩放（Opacity 0.004 + IgnoreInput），
//     随时支持并发后台非 0 字节截图，且切回前台时零拔插、零 100%→缩放闪跳；
//   - ZIndex(1) 实底挡板拦截所有落向底层后台槽的视觉透影与指针事件，同时不对 ZIndex(2) 激活页产生 covers 遮挡；
//   - ZIndex(2) 激活槽位瞬时翻至顶层并开放完整交互，实现 Chrome 级单帧零闪烁切换。
func (p *Plugin) buildPersistentWebViewStack(
	r ui.Reader[theme.Palette],
	panelKey string,
	sidMemo *ui.Memo[string],
	shown bool,
	stageSize ui.Reader[ui.Size],
	stateMemo *ui.Memo[*browserPanelSnap],
) {
	if !shown || p.mgr == nil {
		return
	}

	// ZIndex(1) 实底挡板：位于后台 WebView（ZIndex 0）之上、激活 WebView（ZIndex 2）之下；
	// 挂载无副作用 OnHover 使 MyGo takesPointer=true，从而将全部后台 WebView 纳入 covers 防止事件漏穿。
	ui.Box().Key("browser-wv-backdrop-"+panelKey).Style(
		s.Position(s.Absolute), s.Top(0), s.Left(0), s.Width(s.Fill), s.Height(s.Fill), s.ZIndex(1),
		s.Background(func() s.Color {
			cur := r.Get()
			st := stateMemo.Get()
			if st.activeTab != nil && !st.crashed && st.loadErr == "" {
				sz := stageSize.Get()
				if computeViewportFit(st.curVP, sz.Width, sz.Height).showFrame {
					return cur.Sidebar
				}
			}
			return cur.Shell
		}),
	).OnHover(func(bool) {})

	entriesMemo := ui.NewMemoFunc(func() []persistentWebViewEntry {
		return p.selectPersistentWebViews(sidMemo.Get(), stateMemo.Get())
	}, func(a, b []persistentWebViewEntry) bool { return slices.Equal(a, b) })

	ui.For(entriesMemo, func(e persistentWebViewEntry) string { return e.tabID }, func(e persistentWebViewEntry) {
		isActiveMemo := ui.NewMemo(func() bool {
			st := stateMemo.Get()
			return st.activeTab != nil && st.activeTab.ID == e.tabID &&
				!st.crashed && st.loadErr == "" && st.wv == e.wv
		})
		tabVPMemo := ui.NewMemo(func() domain.ViewportSpec {
			st := stateMemo.Get()
			for _, tab := range st.tabs {
				if tab.ID == e.tabID {
					return domain.NormalizeViewport(tab.Viewport)
				}
			}
			return domain.NormalizeViewport(domain.ViewportSpec{})
		})

		ui.Effect(func() {
			active := isActiveMemo.Get()
			e.mp.SetMounted(active)
			e.mp.SetOffscreenMounted(!active)
		})
		ui.OnCleanup(func() {
			e.mp.SetMounted(false)
			e.mp.SetOffscreenMounted(false)
		})

		// 因为 ui.Effect 运行在主 UI 线程，前后台槽位统一同步下发 Fit-to-Panel 缩放与 Overlay 滚动条参数，
		// 既彻底消除后台重置 1.0 引发的切页放大闪跳，又跳过无谓 RT.Dispatch 异步排队延迟。
		ui.Effect(func() {
			sz := stageSize.Get()
			vp := tabVPMemo.Get()
			availW := sz.Width
			if availW <= 0 && vp.Width > 0 {
				availW = float32(vp.Width)
			}
			if availW > 0 {
				e.mp.SyncViewportLayoutOnUI(vp, availW)
			}
		})
		ui.Effect(func() {
			_ = stageSize.Get()
			_ = tabVPMemo.Get()
			e.mp.SyncScrollChrome(r)
		})

		ui.Column().Key("browser-wv-stage-"+e.tabID).Style(
			s.Position(s.Absolute), s.Top(0), s.Left(0), s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center),
			s.Dynamic(func() s.Attr {
				if isActiveMemo.Get() {
					return s.Of(s.ZIndex(2), s.Opacity(1))
				}
				return s.Of(s.ZIndex(0), s.Opacity(0.004))
			}),
		).IgnoreInput(func() bool { return !isActiveMemo.Get() }).Children(func() {
			ui.WebView(e.wv).Key("browser-wv-" + e.tabID).Style(
				s.Dynamic(func() s.Attr {
					sz := stageSize.Get()
					fit := computeViewportFit(tabVPMemo.Get(), sz.Width, sz.Height)
					active := isActiveMemo.Get()
					var attrs []s.Attr
					if fit.widthFill {
						attrs = append(attrs, s.Width(s.Fill))
					} else {
						attrs = append(attrs, s.Width(fit.renderW))
					}
					if fit.boundedH > 0 {
						attrs = append(attrs, s.Height(fit.boundedH))
					} else {
						attrs = append(attrs, s.Grow(1), s.MinHeight(0))
					}
					if active && fit.showFrame {
						attrs = append(attrs, s.BorderWidth(0.5), s.BorderColor(r.Get().LineFloat.Alpha(0.75)))
					} else {
						attrs = append(attrs, s.BorderWidth(0))
					}
					return s.Of(attrs...)
				}),
			)
		})
	})
}

// SetViewport 归一化并保存标签页视口配置，并按当前面板宽度应用 Fit-to-Panel 缩放。
func (p *mygoPage) SetViewport(_ context.Context, vp domain.ViewportSpec) error {
	norm := domain.NormalizeViewport(vp)
	p.updateState(func(s *mygoPageState) {
		s.viewport = norm
	})
	p.applyEffectiveZoom(false, true)
	return nil
}

// SyncViewportLayout 在非主线程或测试上下文中按 Fit-to-Panel 等比规则更新 WebKit 缩放（带 0.005 防抖）。
func (p *mygoPage) SyncViewportLayout(vp domain.ViewportSpec, availW float32) {
	p.syncViewportLayout(vp, availW, true)
}

// SyncViewportLayoutOnUI 须在 UI 主线程调用：直接同步更新 WebKit 视图缩放（零 Dispatch 延迟），消除切页与首帧闪跳。
func (p *mygoPage) SyncViewportLayoutOnUI(vp domain.ViewportSpec, availW float32) {
	p.syncViewportLayout(vp, availW, false)
}

func (p *mygoPage) syncViewportLayout(vp domain.ViewportSpec, availW float32, dispatchToUI bool) {
	norm := domain.NormalizeViewport(vp)
	p.updateState(func(s *mygoPageState) {
		s.viewport = norm
		if availW > 0 {
			s.containerW = availW
		}
	})
	p.applyEffectiveZoom(false, dispatchToUI)
}

func (p *mygoPage) applyEffectiveZoom(force, dispatchToUI bool) {
	st := p.loadState()
	fit := computeViewportFit(st.viewport, st.containerW, 0)
	if !force && math.Abs(fit.effectiveZoom-st.lastAppliedZoom) <= viewportZoomEps {
		return
	}
	p.updateState(func(s *mygoPageState) {
		s.lastAppliedZoom = fit.effectiveZoom
	})
	if p.zoomApplyFn != nil {
		p.zoomApplyFn(fit.effectiveZoom)
		return
	}
	if p.wv == nil || p.wv.IsDestroyed() {
		return
	}
	pg := p.wv.Page()
	if pg == nil {
		return
	}
	scale := fit.effectiveZoom
	apply := func() {
		if p.closed.Load() || p.wv == nil || p.wv.IsDestroyed() {
			return
		}
		curPG := p.wv.Page()
		if curPG == nil {
			return
		}
		// macOS WKWebView 优先走原生视图缩放（_setViewScale: + _setLayoutMode:2）并保持 pageZoom=1.0，
		// 彻底规避低倍率 pageZoom 触发 9pt 最小逻辑字号反噬导致窄面板文字撑爆重叠；非 macOS 自动回落 SetZoomFactor。
		if platform.SetWebViewScale(curPG.NativeHandle(), scale) {
			if math.Abs(curPG.ZoomFactor()-1.0) > viewportZoomEps {
				curPG.SetZoomFactor(1.0)
			}
			return
		}
		curPG.SetZoomFactor(scale)
	}
	if dispatchToUI && runtime.GOOS == "darwin" && p.driver != nil && p.driver.app != nil && p.driver.app.RT != nil && p.driver.app.RT.HasDispatch() {
		p.driver.app.RT.Dispatch(apply)
		return
	}
	apply()
}

// encodeScrollChromeJSON 将当前有效缩放倍率与 Plume 权威 Overlay 滚动条规格编码为去重 JSON，
// 供页面 Shadow DOM 按 1/scale 反向补偿物理尺寸并同步当前皮肤深浅墨色。
func encodeScrollChromeJSON(scale float64, darkMix float32, inkMuted, ink s.Color) string {
	dm := theme.QuantizedDarkMix(darkMix)
	m := layout.DefaultOverlayScrollbarMetrics(dm)
	qScale := math.Round(clampViewportZoom(scale)*1000) / 1000
	payload := scrollChromePayload{
		Scale:         qScale,
		HoldMs:        m.HoldMs,
		HitWidth:      m.HitWidth,
		WakeWidth:     m.WakeWidth,
		RestWidth:     m.RestWidth,
		HoverWidth:    m.HoverWidth,
		MinThumb:      m.MinThumb,
		RightInset:    m.RightInset,
		PageJumpRatio: m.PageJumpRatio,
		RestAlpha:     m.RestAlpha,
		HoverAlpha:    m.HoverAlpha,
		DragAlpha:     m.DragAlpha,
		InkMutedRGB:   fmt.Sprintf("%d,%d,%d", inkMuted.R, inkMuted.G, inkMuted.B),
		InkRGB:        fmt.Sprintf("%d,%d,%d", ink.R, ink.G, ink.B),
		IsDark:        dm >= 0.5,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	return string(raw)
}

// SyncScrollChrome 将 Plume 权威 Overlay 滚动条几何与主题色同步至页面（内容不变时零跨桥调用）。
func (p *mygoPage) SyncScrollChrome(r ui.Reader[theme.Palette]) {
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
	p.updateState(func(s *mygoPageState) {
		if s.scrollChromeJSON != raw {
			s.scrollChromeJSON = raw
			changed = true
		}
	})
	if changed {
		p.pushScrollChromeAsync(false)
	}
}

func (p *mygoPage) pushScrollChromeAsync(force bool) {
	if p == nil || p.closed.Load() {
		return
	}
	st := p.loadState()
	raw := st.scrollChromeJSON
	if raw == "" {
		return
	}
	if !force && st.scrollChromePushed == raw {
		return
	}
	p.updateState(func(s *mygoPageState) {
		s.scrollChromePushed = raw
	})
	p.evalAsyncWithTimeout("window.__plumeOverlay && window.__plumeOverlay.setScrollChrome && window.__plumeOverlay.setScrollChrome("+raw+")", 1500*time.Millisecond)
}
