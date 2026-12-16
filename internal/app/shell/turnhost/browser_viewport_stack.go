// browser_viewport_stack.go 封装内置浏览器单一持久 WebView 栈（ZIndex 0/1/2 + Fit-to-Panel 等比缩放）
// 及主壳面向 viewsbrowser.BuildPanel 的受控回调装配器 NewBrowserPanelDeps。
package turnhost

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskweb "plume/internal/app/desktop/bridge/web"
	panelframe "plume/internal/app/panel/frame"
	"plume/internal/app/state"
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

// BrowserPanelDepsOptions 汇聚主壳装配内置浏览器原生视图所需的宿主服务与回调。
type BrowserPanelDepsOptions struct {
	App        *state.App
	PanelCtrl  *panelframe.Controller
	Ctrl       *BrowserPanelController
	Service    *deskweb.Service
	PanelKind  string
	View       pluginsurface.View
	Focused    func() bool
	LifeCtx    func() context.Context
	Notify     func(text string, isErr bool)
	SyncMount  func(poolSID string)
	OnSettings func()
}

// NewBrowserPanelDeps 为内置浏览器主面板构建完整的纯视图回调集合（含单顶栏模式、持久 WebView 栈与起始页宿主）。
func NewBrowserPanelDeps(opts BrowserPanelDepsOptions) viewsbrowser.Deps {
	svc := opts.Service
	bctrl := opts.Ctrl
	v := opts.View
	resolvePoolSID := func() string {
		sid := ""
		if opts.PanelCtrl != nil && v.TabID > 0 {
			if ref, ok := opts.PanelCtrl.TabByID(v.TabID); ok {
				sid = strings.TrimSpace(ref.Owner.SessionID)
			}
		}
		if sid == "" {
			sid = cmp.Or(strings.TrimSpace(v.SessionID), strings.TrimSpace(v.OwnerSessionID))
		}
		if sid == "" && opts.App != nil {
			sid = strings.TrimSpace(opts.App.ActiveSessionID())
		}
		if svc != nil && svc.BrowserManager() != nil && sid != "" {
			poolSID, _ := svc.BrowserManager().ResolveActor(sid, "", "")
			return poolSID
		}
		return sid
	}
	initPoolSID := resolvePoolSID()
	if bctrl != nil && v.TabID > 0 {
		bctrl.BindPanelTabSession(v.TabID, initPoolSID)
	}
	if opts.SyncMount != nil {
		opts.SyncMount(initPoolSID)
	}

	return viewsbrowser.Deps{
		InlineHeaderTabs: true,
		WebViewAvailable: mygo.WebViewAvailable,
		Focused:          opts.Focused,
		BuildViewportStack: func(stageSize ui.Reader[ui.Size], activeTabID ui.Reader[string], suppressed ui.Reader[bool]) {
			BuildBrowserPersistentWebViewStack(theme.Reader(), svc, bctrl, resolvePoolSID, stageSize, activeTabID, suppressed)
		},
		Favicon: func(tabID string) *ui.Bitmap {
			if svc == nil {
				return nil
			}
			return browserTabFavicon(svc.BrowserManager(), resolvePoolSID(), tabID)
		},
		TabLockState: func(tabID string) pluginapi.BrowserAgentLockView {
			if svc == nil || svc.BrowserManager() == nil {
				return pluginapi.BrowserAgentLockView{}
			}
			if v := ToAPIAgentLock(svc.BrowserManager().TabLockState(resolvePoolSID(), tabID)); v != nil {
				return *v
			}
			return pluginapi.BrowserAgentLockView{}
		},
		TabErrorState: func(tabID string) (string, string, bool) {
			if svc == nil || svc.BrowserManager() == nil {
				return "", "", false
			}
			return browserTabErrorState(svc.BrowserManager(), resolvePoolSID(), tabID)
		},
		OnVisibilityChange: func(shown bool) {
			if svc == nil || svc.BrowserManager() == nil {
				return
			}
			poolSID := resolvePoolSID()
			mgr := svc.BrowserManager()
			if shown {
				mgr.RestoreSessionMediaMute(poolSID)
				return
			}
			if bctrl != nil && opts.PanelCtrl != nil && !opts.PanelCtrl.IsPanelOpen() && len(mgr.ActiveAgentSessions(poolSID)) > 0 {
				bctrl.MarkUserDismissed(poolSID)
			}
			activeSID := ""
			if opts.App != nil {
				activeSID = opts.App.ActiveSessionID()
			}
			if !HasOtherVisibleBrowserSurface(activeSID, opts.PanelCtrl, bctrl, opts.PanelKind, poolSID, v.TabID) {
				mgr.SilenceSessionMedia(poolSID)
			}
		},
		WatchLocal: func(c *ui.Context, fn func()) func() {
			if bctrl == nil {
				return func() {}
			}
			return bctrl.notifier.Watch(c, fn)
		},
		LocalSnapshot: func() *viewsbrowser.PanelLocalSnapshot {
			if svc == nil || svc.BrowserManager() == nil {
				return nil
			}
			return sampleBrowserLocalSnapshot(svc.BrowserManager(), bctrl, resolvePoolSID())
		},
		UserPinnedTab: func() bool {
			return bctrl != nil && bctrl.IsUserPinnedTab(resolvePoolSID())
		},
		SetUserPinnedTab: func(pinned bool) {
			if bctrl != nil {
				bctrl.SetUserPinnedTab(resolvePoolSID(), pinned)
			}
		},
		StartPage: NewBrowserStartPageDeps(svc, opts.LifeCtx, opts.Notify, opts.OnSettings),
	}
}

func sampleBrowserLocalSnapshot(mgr *deskweb.BrowserManager, bctrl *BrowserPanelController, poolSID string) *viewsbrowser.PanelLocalSnapshot {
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
		_, h, _, _ := mgr.TryResolveHandle(poolSID, info.ID)
		tv := ToAPIBrowserTab(info, h)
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
		if _, h, _, ok := mgr.TryResolveHandle(poolSID, activeID); ok && h != nil {
			if cp, ok := h.(interface{ IsCrashed() bool }); ok && cp != nil {
				snap.Crashed = cp.IsCrashed()
			}
			if lp, ok := h.(interface{ LoadErrorState() (string, string) }); ok && lp != nil {
				snap.LoadErr, snap.LoadErrURL = lp.LoadErrorState()
			}
			if rp, ok := h.(interface{ RedirectLoopState() (bool, int) }); ok && rp != nil {
				snap.RedirectLoopBlocked, _ = rp.RedirectLoopState()
			}
			if wp, ok := h.(interface{ WebView() *mygo.WebView }); ok && wp != nil {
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
	_, h, _, ok := mgr.TryResolveHandle(poolSID, tabID)
	if !ok || h == nil {
		return "", "", false
	}
	var loadErr, loadErrURL string
	var loopBlocked bool
	if lp, ok := h.(interface{ LoadErrorState() (string, string) }); ok && lp != nil {
		loadErr, loadErrURL = lp.LoadErrorState()
	}
	if rp, ok := h.(interface{ RedirectLoopState() (bool, int) }); ok && rp != nil {
		loopBlocked, _ = rp.RedirectLoopState()
	}
	return loadErr, loadErrURL, loopBlocked
}

func toAPIPopupLoginView(src *deskweb.PopupLoginResult) *pluginapi.BrowserPopupLoginView {
	if src == nil {
		return nil
	}
	var completedAt int64
	if !src.CompletedAt.IsZero() {
		completedAt = max(int64(0), src.CompletedAt.Unix())
	}
	return &pluginapi.BrowserPopupLoginView{
		PopupURL: src.PopupURL, OpenerURL: src.OpenerURL, OpenerTitle: src.OpenerTitle,
		Wall: string(src.Wall), WallCleared: src.WallCleared, CompletedAtUnix: completedAt,
	}
}

// ToAPIBrowserTab 将桌面引擎 TabInfo 与实时页面句柄转换为脱敏公共契约 BrowserTabView。
func ToAPIBrowserTab(info deskweb.TabInfo, h deskweb.BrowserPageHandle) pluginapi.BrowserTabView {
	tv := pluginapi.BrowserTabView{
		ID:             info.ID,
		SessionID:      info.SessionID,
		URL:            info.URL,
		Title:          info.Title,
		ActiveForUser:  info.ActiveForUser,
		ActiveForAgent: info.ActiveForBot,
		Loaded:         info.Loaded,
		Loading:        info.Loading,
		Creating:       info.Creating,
		Audible:        info.Audible,
		AudioMuted:     info.AudioMuted,
		Viewport: pluginapi.BrowserViewportSpec{
			Preset: string(info.Viewport.Preset),
			Width:  info.Viewport.Width,
			Height: info.Viewport.Height,
			Zoom:   info.Viewport.Zoom,
		},
		LastPopupLogin: toAPIPopupLoginView(info.LastPopupLogin),
	}
	if len(info.ActiveAgents) > 0 {
		tv.ActiveAgents = make([]pluginapi.BrowserAgentLeaseView, 0, len(info.ActiveAgents))
		for _, ag := range info.ActiveAgents {
			tv.ActiveAgents = append(tv.ActiveAgents, pluginapi.BrowserAgentLeaseView{
				AgentID:     ag.AgentID,
				AgentLabel:  ag.AgentLabel,
				ColorIndex:  ag.ColorIndex,
				Phase:       ag.Phase,
				ActionLabel: ag.ActionLabel,
				StepIndex:   ag.StepIndex,
				StepTotal:   ag.StepTotal,
			})
		}
	}
	if h != nil {
		tv.URL = cmp.Or(strings.TrimSpace(h.URL()), tv.URL)
		tv.Title = cmp.Or(strings.TrimSpace(h.Title()), tv.Title)
		tv.Loading = h.IsLoading()
		tv.CanGoBack = h.CanGoBack()
		tv.CanGoForward = h.CanGoForward()
		if cp, ok := h.(interface{ IsCrashed() bool }); ok && cp != nil {
			tv.IsCrashed = cp.IsCrashed()
		}
	}
	return tv
}

// ToAPIAgentLock 将桌面引擎 AgentLockState 转换为公共契约指针（未锁定时返回 nil）。
func ToAPIAgentLock(st deskweb.AgentLockState) *pluginapi.BrowserAgentLockView {
	if !st.Locked {
		return nil
	}
	return &pluginapi.BrowserAgentLockView{
		Locked:        true,
		Phase:         st.Phase,
		TabID:         st.TabID,
		AgentID:       st.AgentID,
		AgentLabel:    st.AgentLabel,
		ColorIndex:    st.ColorIndex,
		ActionLabel:   st.ActionLabel,
		StepIndex:     st.StepIndex,
		StepTotal:     st.StepTotal,
		ActiveCount:   st.ActiveCount,
		QueuedCount:   st.QueuedCount,
		Reason:        st.Reason,
		UpdatedAtUnix: max(int64(0), st.UpdatedAt.Unix()),
	}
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
						if browserdata.ComputeViewportFit(string(vp.Preset), vp.Width, vp.Height, vp.Zoom, sz.Width, sz.Height).ShowFrame {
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
		_, h, _, ok := mgr.TryResolveHandle(poolSID, tab.ID)
		if !ok || h == nil {
			continue
		}
		mp, ok := h.(browserWebViewPage)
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
