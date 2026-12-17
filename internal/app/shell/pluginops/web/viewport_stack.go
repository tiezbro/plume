// viewport_stack.go 封装内置浏览器单一持久 WebView 栈（ZIndex 0/1/2 + Fit-to-Panel 等比缩放）、
// 局部快照采样与交互网页预览的受控视口、静帧海报及 RPC 响应副作用包装。
package web

import (
	"bytes"
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskweb "plume/internal/app/desktop/bridge/web"
	"plume/internal/app/state/extensions/browserdata"
	viewsbrowser "plume/internal/app/state/extensions/views/web/browser"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

const maxPersistentBrowserWebViews = 8

type persistentBrowserWebViewEntry struct {
	tabID string
	wv    *mygo.WebView
	mp    browserWebViewPage
}

type browserWebViewPage interface {
	WebView() *mygo.WebView
	SetMounted(bool)
	SetOffscreenMounted(bool)
	SyncViewportLayoutOnUI(vp deskweb.ViewportSpec, availW float32)
	SyncScrollChrome(r ui.Reader[theme.Palette])
}

// BuildWebViewport 为交互网页预览原生视图按当前有效 MountSeq 渲染受控原生 WebView 视口（须在 UI 主线程调用）。
func (h *Host) BuildWebViewport(mode string, v pluginsurface.View, resourceID string) {
	svc := h.Service()
	resID := strings.TrimSpace(resourceID)
	if svc == nil || resID == "" || mode != "preview" {
		return
	}
	if curSeq := svc.CurrentSurfaceMountSeq(h.WebLease(v.PluginID), v.SurfaceID); curSeq > 0 && v.MountSeq > 0 && curSeq != v.MountSeq {
		return
	}
	if live := svc.PreviewHost().LiveHandle(resID); live != nil && !live.IsDestroyed() {
		if wv := live.WebView(); wv != nil && !wv.IsDestroyed() {
			ui.WebView(wv).Key("web-vp-preview-"+v.SurfaceID+"-"+resID).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
		}
	}
}

// WebPreviewPosterBitmap 解码并返回指定预览快照缓存的静帧海报位图。
func (h *Host) WebPreviewPosterBitmap(snapshotID string) *ui.Bitmap {
	svc := h.Service()
	if svc == nil {
		return nil
	}
	raw := svc.PreviewHost().PosterPNG(snapshotID)
	if len(raw) == 0 {
		return nil
	}
	bmp, err := ui.DecodeBitmap(raw)
	if err != nil {
		return nil
	}
	return bmp
}

// WrapWebSurfaceView 包装原生视图的 RPC 调用回调，在 action/navigate/tweaks 成功后自动回流宿主副作用。
func (h *Host) WrapWebSurfaceView(v pluginsurface.View, mode string) pluginsurface.View {
	baseCall := v.Call
	if baseCall == nil || h == nil {
		return v
	}
	sid := cmp.Or(strings.TrimSpace(v.SessionID), strings.TrimSpace(v.OwnerSessionID))
	v.Call = func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		m := strings.TrimSpace(method)
		var actionID string
		if m == pluginapi.WebSurfaceRPCAction && len(bytes.TrimSpace(args)) > 0 {
			var req pluginapi.WebSurfaceActionRequest
			if json.Unmarshal(args, &req) == nil {
				actionID = strings.TrimSpace(req.ActionID)
			}
		}
		isEffect := m == pluginapi.WebSurfaceRPCAction || m == pluginapi.WebSurfaceRPCNavigate || m == pluginapi.WebSurfaceRPCTweaks
		baseCall(method, args, func(res json.RawMessage, err error) {
			if err == nil && isEffect && len(bytes.TrimSpace(res)) > 0 {
				var out pluginapi.WebSurfaceActionResponse
				if json.Unmarshal(res, &out) == nil {
					h.ApplyWebSurfaceActionEffects(sid, mode, actionID, out)
				}
			}
			if done != nil {
				done(res, err)
			}
		})
	}
	return v
}

func sampleBrowserLocalSnapshot(
	mgr *deskweb.BrowserManager,
	bctrl *BrowserPanelController,
	poolSID string,
) *viewsbrowser.PanelLocalSnapshot {
	rawTabs := mgr.ListTabs(poolSID)
	aggLock := mgr.AgentLock(poolSID)
	activeAgents := mgr.ActiveAgentSessions(poolSID)
	if !aggLock.Locked && len(activeAgents) == 0 && bctrl != nil {
		bctrl.SetUserPinnedTab(poolSID, false)
	}
	tabs := make([]pluginapi.BrowserTabView, 0, len(rawTabs))
	activeID := ""
	userPinned := bctrl != nil && bctrl.IsUserPinnedTab(poolSID)
	if aggLock.Locked && aggLock.TabID != "" && !userPinned && len(activeAgents) <= 1 {
		for _, t := range rawTabs {
			if t.ID == aggLock.TabID {
				activeID = t.ID
				break
			}
		}
	}
	for _, info := range rawTabs {
		_, handle, _, _ := mgr.TryResolveHandle(poolSID, info.ID)
		tv := ToAPIBrowserTab(info, handle)
		tabs = append(tabs, tv)
		if activeID == "" && info.ActiveForUser {
			activeID = info.ID
		}
	}
	if activeID == "" && len(tabs) > 0 {
		activeID = tabs[0].ID
	}

	var aggView pluginapi.BrowserAgentLockView
	if v := ToAPIAgentLock(aggLock); v != nil {
		aggView = *v
	}
	snap := &viewsbrowser.PanelLocalSnapshot{
		SessionID:        poolSID,
		Tabs:             tabs,
		ActiveTabID:      activeID,
		AgentLock:        aggView,
		ActiveAgentCount: len(activeAgents),
	}
	if activeID != "" {
		if v := ToAPIAgentLock(mgr.TabLockState(poolSID, activeID)); v != nil {
			snap.ActiveTabLock = *v
		}
		if _, handle, _, ok := mgr.TryResolveHandle(poolSID, activeID); ok && handle != nil {
			if cp, ok := handle.(interface{ IsCrashed() bool }); ok && cp != nil {
				snap.Crashed = cp.IsCrashed()
			}
			if lp, ok := handle.(interface{ LoadErrorState() (string, string) }); ok && lp != nil {
				snap.LoadErr, snap.LoadErrURL = lp.LoadErrorState()
			}
			if rp, ok := handle.(interface{ RedirectLoopState() (bool, int) }); ok && rp != nil {
				snap.RedirectLoopBlocked, _ = rp.RedirectLoopState()
			}
			if wp, ok := handle.(interface{ WebView() *mygo.WebView }); ok && wp != nil {
				if wv := wp.WebView(); wv != nil && !wv.IsDestroyed() {
					snap.HasLiveWebView = true
				}
			}
		}
	} else if aggLock.Locked && aggLock.TabID == "" {
		snap.ActiveTabLock = snap.AgentLock
	}
	return snap
}

func browserTabErrorState(mgr *deskweb.BrowserManager, poolSID, tabID string) (string, string, bool) {
	if mgr == nil || tabID == "" {
		return "", "", false
	}
	_, handle, _, ok := mgr.TryResolveHandle(poolSID, tabID)
	if !ok || handle == nil {
		return "", "", false
	}
	var loadErr, loadErrURL string
	var loopBlocked bool
	if lp, ok := handle.(interface{ LoadErrorState() (string, string) }); ok && lp != nil {
		loadErr, loadErrURL = lp.LoadErrorState()
	}
	if rp, ok := handle.(interface{ RedirectLoopState() (bool, int) }); ok && rp != nil {
		loopBlocked, _ = rp.RedirectLoopState()
	}
	return loadErr, loadErrURL, loopBlocked
}

// BuildBrowserPersistentWebViewStack 在单一持久 ui.For 栈中同时挂载当前会话池的全部已加载标签（上限 8 个）：
// ZIndex(0) 后台槽位保持 Fit-to-Panel 缩放与 Opacity(0.004)+IgnoreInput（支持并发后台截图且零拔插切页），
// ZIndex(1) 实底挡板拦截底层视觉透影与指针事件，ZIndex(2) 激活槽位瞬时翻至顶层开放完整交互。
func BuildBrowserPersistentWebViewStack(
	r ui.Reader[theme.Palette],
	svc *deskweb.Service,
	bctrl *BrowserPanelController,
	resolvePoolSID func() string,
	stageSize ui.Reader[ui.Size],
	activeTabID ui.Reader[string],
	suppressed ui.Reader[bool],
) {
	if svc == nil || svc.BrowserManager() == nil {
		return
	}
	mgr := svc.BrowserManager()
	revSig := ui.NewSignal[uint64](0)
	if bctrl != nil {
		if c := ui.Current(); c != nil {
			ui.OnCleanup(bctrl.notifier.Watch(c, func() {
				revSig.Set(revSig.Peek() + 1)
			}))
		}
	}

	// ZIndex(1) 实底挡板：位于后台 WebView（ZIndex 0）之上、激活 WebView（ZIndex 2）之下；
	// 挂载无副作用 OnHover 使 MyGo takesPointer=true，将后台槽位纳入 covers 防止事件漏穿。
	ui.Box().Key("browser-wv-backdrop").Style(
		s.Position(s.Absolute), s.Top(0), s.Left(0), s.Width(s.Fill), s.Height(s.Fill), s.ZIndex(1),
		s.Background(func() s.Color {
			cur := r.Get()
			_ = revSig.Get()
			if !suppressed.Get() {
				if tid := activeTabID.Get(); tid != "" {
					if info, ok := mgr.TabInfoByID(resolvePoolSID(), tid); ok {
						sz := stageSize.Get()
						vp := info.Viewport
						fit := browserdata.ComputeViewportFit(string(vp.Preset), vp.Width, vp.Height, vp.Zoom, sz.Width, sz.Height)
						if fit.ShowFrame {
							return cur.Sidebar
						}
					}
				}
			}
			return cur.Shell
		}),
	).OnHover(func(bool) {})

	entriesMemo := ui.NewMemoFunc(func() []persistentBrowserWebViewEntry {
		_ = revSig.Get()
		_ = activeTabID.Get()
		if suppressed.Get() {
			return nil
		}
		return selectPersistentBrowserWebViews(mgr, resolvePoolSID(), activeTabID.Get())
	}, func(a, b []persistentBrowserWebViewEntry) bool { return slices.Equal(a, b) })

	ui.For(entriesMemo, func(e persistentBrowserWebViewEntry) string { return e.tabID }, func(e persistentBrowserWebViewEntry) {
		isActiveMemo := ui.NewMemo(func() bool {
			_ = revSig.Get()
			return !suppressed.Get() && activeTabID.Get() == e.tabID && !e.wv.IsDestroyed()
		})
		tabVPMemo := ui.NewMemo(func() deskweb.ViewportSpec {
			_ = revSig.Get()
			if info, ok := mgr.TabInfoByID(resolvePoolSID(), e.tabID); ok {
				return deskweb.NormalizeViewport(info.Viewport)
			}
			return deskweb.NormalizeViewport(deskweb.ViewportSpec{})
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

		// 因为 ui.Effect 运行在主 UI 线程，前后台槽位统一同步下发 Fit-to-Panel 缩放与 Overlay 滚动条参数。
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
					vp := tabVPMemo.Get()
					fit := browserdata.ComputeViewportFit(string(vp.Preset), vp.Width, vp.Height, vp.Zoom, sz.Width, sz.Height)
					active := isActiveMemo.Get()
					var attrs []s.Attr
					if fit.WidthFill {
						attrs = append(attrs, s.Width(s.Fill))
					} else {
						attrs = append(attrs, s.Width(fit.RenderW))
					}
					if fit.BoundedH > 0 {
						attrs = append(attrs, s.Height(fit.BoundedH))
					} else {
						attrs = append(attrs, s.Grow(1), s.MinHeight(0))
					}
					if active && fit.ShowFrame {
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

func selectPersistentBrowserWebViews(mgr *deskweb.BrowserManager, poolSID, activeID string) []persistentBrowserWebViewEntry {
	tabs := mgr.ListTabs(poolSID)
	if len(tabs) == 0 {
		return nil
	}
	byID := make(map[string]persistentBrowserWebViewEntry, len(tabs))
	for _, tab := range tabs {
		_, handle, _, ok := mgr.TryResolveHandle(poolSID, tab.ID)
		if !ok || handle == nil {
			continue
		}
		mp, ok := handle.(browserWebViewPage)
		if !ok || mp == nil {
			continue
		}
		wv := mp.WebView()
		if wv == nil || wv.IsDestroyed() {
			continue
		}
		byID[tab.ID] = persistentBrowserWebViewEntry{tabID: tab.ID, wv: wv, mp: mp}
	}
	keep := make(map[string]struct{}, min(len(tabs), maxPersistentBrowserWebViews))
	addKeep := func(id string) {
		if id == "" || len(keep) >= maxPersistentBrowserWebViews {
			return
		}
		if _, ok := byID[id]; ok {
			keep[id] = struct{}{}
		}
	}
	addKeep(activeID)
	for _, tab := range tabs {
		if len(tab.ActiveAgents) > 0 {
			addKeep(tab.ID)
		}
	}
	for _, tab := range tabs {
		addKeep(tab.ID)
	}
	if len(keep) == 0 {
		return nil
	}
	out := make([]persistentBrowserWebViewEntry, 0, len(keep))
	for _, tab := range tabs {
		if _, ok := keep[tab.ID]; ok {
			out = append(out, byID[tab.ID])
		}
	}
	return out
}
