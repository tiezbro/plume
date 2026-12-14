// panel_state.go 管理内置浏览器主面板单挂载实例状态、web_surface.state/sync_mount 状态同步、
// 地址栏草稿与保焦策略、访问历史记录及 LRU 休眠标签去重唤醒逻辑（纯 UI 线程零锁）。
package browser

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

type browserPanelSnap struct {
	tabs      []pluginapi.BrowserTabView
	activeTab *pluginapi.BrowserTabView
	curURL    string
	curTitle  string
	curVP     pluginapi.BrowserViewportSpec
	agentLock pluginapi.BrowserAgentLockView
	approvals []pluginapi.WebSurfaceApprovalView
	wall      *pluginapi.BrowserWallInfo
	canBack   bool
	canFwd    bool
	loading   bool
	loaded    bool
	creating  bool
	crashed   bool
	notice    string
	lastErr   string
	mountSeq  uint64
}

type browserPanelState struct {
	view      pluginsurface.View
	deps      Deps
	ctx       *ui.Context
	r         ui.Reader[theme.Palette]
	kp        string
	sessionID string
	cwd       string
	disposed  bool

	// 细粒度响应式信号：拆分面板/书签/检视/弹层/聚焦更新域，防止书签或网页加载重建地址栏。
	panelRev    *ui.Signal[uint64]
	bookmarkRev *ui.Signal[uint64]
	inspectRev  *ui.Signal[uint64]
	overlayRev  *ui.Signal[uint64]
	focusRev    *ui.Signal[uint64]

	addrDraftSig *ui.Signal[string]
	vpCustomWSig *ui.Signal[string]
	vpCustomHSig *ui.Signal[string]

	addrEl         *ui.Element
	emptyAddrEl    *ui.Element
	viewportAnchor ui.Element
	moreAnchor     ui.Element

	// 地址栏草稿与新建标签焦点状态（主线程独占）。
	addrFocused     bool
	pendingNewTab   bool
	addrDirty       bool
	awaitingNavSync bool
	lastSyncedTabID string
	lastSyncedURL   string

	// 浮层、检视、休眠唤醒与后端快照状态（主线程独占）。
	viewportMenuOpen bool
	moreMenuOpen     bool
	crashed          bool
	lastErr          string
	mountSeq         uint64
	stateGen         uint64
	reloadingTabs    map[string]bool
	history          []panelHistoryEntry
	surfaceState     pluginapi.WebSurfaceStateResponse
}

func newBrowserPanelState(v pluginsurface.View, deps Deps, ctx *ui.Context, r ui.Reader[theme.Palette]) *browserPanelState {
	initCtx := parsePanelInitialContext(v.InitialContext)
	initState := initCtx.buildInitialState()
	mountSeq := v.MountSeq
	if mountSeq == 0 {
		mountSeq = initState.MountSeq
	}
	if mountSeq == 0 {
		mountSeq = 1
	}

	st := &browserPanelState{
		view:          v,
		deps:          deps,
		ctx:           ctx,
		r:             r,
		kp:            panelScopedKey(v),
		sessionID:     panelFirstNonEmpty(v.SessionID, v.OwnerSessionID),
		cwd:           strings.TrimSpace(initCtx.CWD),
		panelRev:      ui.NewSignal[uint64](0),
		bookmarkRev:   ui.NewSignal[uint64](0),
		inspectRev:    ui.NewSignal[uint64](0),
		overlayRev:    ui.NewSignal[uint64](0),
		focusRev:      ui.NewSignal[uint64](0),
		addrDraftSig:  ui.NewSignal(""),
		vpCustomWSig:  ui.NewSignal("1280"),
		vpCustomHSig:  ui.NewSignal("800"),
		addrEl:        new(ui.Element),
		emptyAddrEl:   new(ui.Element),
		addrFocused:   initCtx.AutoFocus,
		pendingNewTab: initCtx.PendingNewTab,
		mountSeq:      mountSeq,
		reloadingTabs: make(map[string]bool),
		surfaceState:  initState,
	}
	st.crashed = isCrashNotice(initState.Notice)
	for _, tab := range initState.Tabs {
		st.recordHistory(tab.Title, tab.URL)
	}
	if active := st.resolveActiveTab(); active != nil {
		if active.IsCrashed {
			st.crashed = true
		}
	}
	if active := st.resolveActiveTab(); active != nil && !st.pendingNewTab {
		st.addrDraftSig = ui.NewSignal(active.URL)
		st.lastSyncedTabID = active.ID
		st.lastSyncedURL = active.URL
		vp := panelNormalizeViewport(active.Viewport)
		if vp.Width > 0 {
			st.vpCustomWSig = ui.NewSignal(strconv.Itoa(vp.Width))
		}
		if vp.Height > 0 {
			st.vpCustomHSig = ui.NewSignal(strconv.Itoa(vp.Height))
		}
	}
	return st
}

func parsePanelInitialContext(raw json.RawMessage) panelInitialCtx {
	var ic panelInitialCtx
	_ = panelDecodeJSON(raw, &ic)
	return ic
}

func (ic panelInitialCtx) buildInitialState() pluginapi.WebSurfaceStateResponse {
	if ic.State != nil {
		cp := *ic.State
		if cp.Mode == "" {
			cp.Mode = "browser"
		}
		return cp
	}
	return pluginapi.WebSurfaceStateResponse{
		Mode:          panelFirstNonEmpty(ic.Mode, "browser"),
		ActiveID:      panelFirstNonEmpty(ic.ActiveID, ic.ResourceID),
		Tabs:          ic.Tabs,
		Approvals:     ic.Approvals,
		AgentLock:     ic.AgentLock,
		Inspect:       ic.Inspect,
		Settings:      ic.Settings,
		Wall:          ic.Wall,
		InspectActive: ic.InspectActive,
		Notice:        ic.Notice,
	}
}

func isCrashNotice(notice string) bool {
	return strings.Contains(strings.ToLower(strings.TrimSpace(notice)), "crash")
}

func (st *browserPanelState) bumpSig(sig *ui.Signal[uint64]) {
	if st != nil && !st.disposed && sig != nil {
		sig.Set(sig.Peek() + 1)
	}
}

func (st *browserPanelState) bumpPanel()    { st.bumpSig(st.panelRev) }
func (st *browserPanelState) bumpBookmark() { st.bumpSig(st.bookmarkRev) }
func (st *browserPanelState) bumpInspect()  { st.bumpSig(st.inspectRev) }
func (st *browserPanelState) bumpOverlay()  { st.bumpSig(st.overlayRev) }
func (st *browserPanelState) bumpFocus()    { st.bumpSig(st.focusRev) }

func (st *browserPanelState) isLocked() bool {
	return st.surfaceState.AgentLock != nil && st.surfaceState.AgentLock.Locked
}

func (st *browserPanelState) isFocused() bool {
	if st.deps.Focused != nil {
		return st.deps.Focused()
	}
	return !st.surfaceState.Blurred
}

func (st *browserPanelState) isAddrEditing() bool {
	if st.addrDirty || st.pendingNewTab {
		return true
	}
	if st.addrEl != nil && st.addrEl.Valid() && st.addrEl.Focused() {
		return true
	}
	if st.emptyAddrEl != nil && st.emptyAddrEl.Valid() && st.emptyAddrEl.Focused() {
		return true
	}
	return false
}

func (st *browserPanelState) resolveActiveTab() *pluginapi.BrowserTabView {
	tabs := st.surfaceState.Tabs
	if len(tabs) == 0 {
		return nil
	}
	// Agent 独占操作锁定期间优先跟随 Agent 正在操作的标签页，让用户实时看到虚拟光标轨迹。
	if st.isLocked() {
		if lockTabID := strings.TrimSpace(st.surfaceState.AgentLock.TabID); lockTabID != "" {
			for i := range tabs {
				if tabs[i].ID == lockTabID {
					cp := tabs[i]
					return &cp
				}
			}
		}
	}
	if want := strings.TrimSpace(st.surfaceState.ActiveID); want != "" {
		for i := range tabs {
			if tabs[i].ID == want {
				cp := tabs[i]
				return &cp
			}
		}
	}
	for i := range tabs {
		if tabs[i].ActiveForUser {
			cp := tabs[i]
			return &cp
		}
	}
	cp := tabs[0]
	return &cp
}

func (st *browserPanelState) activeResourceID() string {
	if tab := st.resolveActiveTab(); tab != nil {
		return tab.ID
	}
	return strings.TrimSpace(st.surfaceState.ActiveID)
}

func (st *browserPanelState) samplePanelSnap() *browserPanelSnap {
	active := st.resolveActiveTab()
	snap := &browserPanelSnap{
		tabs:      append([]pluginapi.BrowserTabView(nil), st.surfaceState.Tabs...),
		activeTab: active,
		approvals: append([]pluginapi.WebSurfaceApprovalView(nil), st.surfaceState.Approvals...),
		wall:      st.surfaceState.Wall,
		crashed:   st.crashed,
		notice:    strings.TrimSpace(st.surfaceState.Notice),
		lastErr:   strings.TrimSpace(st.lastErr),
		mountSeq:  st.mountSeq,
	}
	if st.surfaceState.AgentLock != nil {
		snap.agentLock = *st.surfaceState.AgentLock
	}
	if active != nil {
		snap.curURL = active.URL
		snap.curTitle = active.Title
		snap.curVP = panelNormalizeViewport(active.Viewport)
		snap.canBack = active.CanGoBack
		snap.canFwd = active.CanGoForward
		snap.loading = active.Loading
		snap.loaded = active.Loaded
		snap.creating = active.Creating
	} else {
		snap.curVP = panelNormalizeViewport(pluginapi.BrowserViewportSpec{})
	}
	return snap
}

func (st *browserPanelState) syncCustomViewportDraft(vp pluginapi.BrowserViewportSpec) {
	norm := panelNormalizeViewport(vp)
	w, h := norm.Width, norm.Height
	if w <= 0 {
		w = 1280
	}
	if h <= 0 {
		h = 800
	}
	st.vpCustomWSig.Set(strconv.Itoa(w))
	st.vpCustomHSig.Set(strconv.Itoa(h))
}

func (st *browserPanelState) syncAddrFromState(force bool) {
	active := st.resolveActiveTab()
	if active == nil {
		if force && !st.isAddrEditing() {
			st.lastSyncedTabID = ""
			st.lastSyncedURL = ""
		}
		return
	}
	// 铁律：地址栏正在聚焦编辑或处于新建空白标签草稿态时，网页加载/标题/进度变更绝不覆盖用户输入。
	allowNavSync := st.awaitingNavSync && !st.addrDirty && !st.pendingNewTab
	if !force && !allowNavSync && st.isAddrEditing() {
		return
	}
	if force || active.ID != st.lastSyncedTabID || active.URL != st.lastSyncedURL {
		st.lastSyncedTabID = active.ID
		st.lastSyncedURL = active.URL
		st.addrDirty = false
		st.awaitingNavSync = false
		if st.addrDraftSig.Peek() != active.URL {
			st.addrDraftSig.Set(active.URL)
		}
	}
}

func (st *browserPanelState) recordHistory(title, rawURL string) {
	u := strings.TrimSpace(rawURL)
	if u == "" || u == "about:blank" {
		return
	}
	t := strings.TrimSpace(title)
	if t == "" {
		t = u
	}
	for i := range st.history {
		if strings.EqualFold(st.history[i].URL, u) {
			st.history[i].Title = t
			if i > 0 {
				item := st.history[i]
				copy(st.history[1:i+1], st.history[0:i])
				st.history[0] = item
			}
			return
		}
	}
	st.history = append([]panelHistoryEntry{{Title: t, URL: u}}, st.history...)
	if len(st.history) > panelMaxHistory {
		st.history = st.history[:panelMaxHistory]
	}
}

func (st *browserPanelState) matchHistory(query string, limit int, excludeURLs map[string]bool) []panelHistoryEntry {
	if limit <= 0 || len(st.history) == 0 {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]panelHistoryEntry, 0, min(limit, len(st.history)))
	for _, h := range st.history {
		if excludeURLs[strings.ToLower(h.URL)] {
			continue
		}
		if q == "" || strings.Contains(strings.ToLower(h.Title), q) || strings.Contains(strings.ToLower(h.URL), q) {
			out = append(out, h)
			if len(out) >= limit {
				break
			}
		}
	}
	return out
}

func (st *browserPanelState) startNewBlankTab() {
	if st.disposed || st.isLocked() {
		return
	}
	st.pendingNewTab = true
	st.addrDirty = true
	st.addrFocused = true
	if st.addrDraftSig.Peek() != "" {
		st.addrDraftSig.Set("")
	}
	st.bumpFocus()
}

func (st *browserPanelState) consumePendingNewTab() bool {
	openNew := st.pendingNewTab
	st.pendingNewTab = false
	return openNew
}

func (st *browserPanelState) postUI(fn func()) {
	if st.disposed || fn == nil {
		return
	}
	if st.ctx != nil {
		st.ctx.Post(func() {
			if !st.disposed {
				fn()
			}
		})
		return
	}
	fn()
}

func (st *browserPanelState) callRPC(method string, payload any, done func(json.RawMessage, error)) {
	if st.disposed || st.view.Call == nil {
		return
	}
	reqSeq := st.mountSeq
	st.view.Call(method, panelMarshalJSON(payload), func(raw json.RawMessage, err error) {
		if st.disposed || reqSeq != st.mountSeq {
			return
		}
		if done != nil {
			done(raw, err)
		}
	})
}

func (st *browserPanelState) syncMount(visible, focused bool) {
	if st.disposed || st.view.Call == nil {
		return
	}
	req := pluginapi.WebSurfaceSyncMountRequest{
		ResourceID: st.activeResourceID(),
		MountSeq:   st.mountSeq,
		WindowID:   strings.TrimSpace(st.view.WindowID),
		Popout:     st.view.Popout,
		IsPanel:    true,
		Visible:    visible,
		Focused:    focused,
		Width:      panelPeekFloat(st.view.Width),
		Height:     panelPeekFloat(st.view.Height),
	}
	st.callRPC(panelRPCSyncMount, req, func(raw json.RawMessage, err error) {
		if err != nil {
			return
		}
		var resp pluginapi.WebSurfaceSyncMountResponse
		if !panelDecodeJSON(raw, &resp) {
			return
		}
		if resp.MountSeq > 0 && resp.MountSeq != st.mountSeq {
			return
		}
		if resp.ResourceID != "" && st.surfaceState.ActiveID == "" {
			st.surfaceState.ActiveID = resp.ResourceID
			st.bumpPanel()
		}
		if resp.ReloadNeeded {
			st.loadState()
		}
	})
}

func (st *browserPanelState) loadState() {
	if st.disposed || st.view.Call == nil {
		return
	}
	st.stateGen++
	gen := st.stateGen
	req := pluginapi.WebSurfaceStateRequest{
		ResourceID: st.activeResourceID(),
		MountSeq:   st.mountSeq,
		Limit:      pluginapi.MaxViewListLimit,
	}
	st.callRPC(panelRPCState, req, func(raw json.RawMessage, err error) {
		if gen != st.stateGen {
			return
		}
		if err != nil {
			st.lastErr = err.Error()
			st.bumpPanel()
			return
		}
		var next pluginapi.WebSurfaceStateResponse
		if !panelDecodeJSON(raw, &next) {
			return
		}
		if next.MountSeq > 0 && next.MountSeq != st.mountSeq {
			return
		}
		st.applyStateSnapshot(next)
	})
}

func (st *browserPanelState) applyStateSnapshot(next pluginapi.WebSurfaceStateResponse) {
	prevSettings := st.surfaceState.Settings
	prevInspectActive := st.surfaceState.InspectActive
	prevInspect := st.surfaceState.Inspect
	prevLocked := st.isLocked()

	if next.Mode == "" {
		next.Mode = "browser"
	}
	if next.Settings == nil && prevSettings != nil {
		next.Settings = prevSettings
	}
	st.lastErr = ""
	st.surfaceState = next
	active := st.resolveActiveTab()
	st.crashed = isCrashNotice(next.Notice) || (active != nil && active.IsCrashed)

	for _, tab := range next.Tabs {
		if tab.Loaded {
			delete(st.reloadingTabs, tab.ID)
		}
		st.recordHistory(tab.Title, tab.URL)
	}

	curLocked := st.isLocked()
	// 刚进入 Agent 锁定时强制把地址栏对齐为当前页，收起冲突的视口/更多浮层并退出元素检视模式。
	if !prevLocked && curLocked {
		st.syncAddrFromState(true)
		if st.viewportMenuOpen || st.moreMenuOpen {
			st.viewportMenuOpen = false
			st.moreMenuOpen = false
			st.bumpOverlay()
		}
		if st.surfaceState.InspectActive || st.surfaceState.Inspect != nil {
			st.surfaceState.InspectActive = false
			st.surfaceState.Inspect = nil
			st.bumpInspect()
			st.sendAction("toggle_inspect", "", "", map[string]string{"active": "false"}, false, nil)
		}
	} else {
		st.syncAddrFromState(false)
	}
	if active == nil && (st.viewportMenuOpen || st.moreMenuOpen) {
		st.viewportMenuOpen = false
		st.moreMenuOpen = false
		st.bumpOverlay()
	}

	if !panelSettingsBookmarksEqual(prevSettings, next.Settings) {
		st.bumpBookmark()
	}
	if prevInspectActive != next.InspectActive || !panelInspectEqual(prevInspect, next.Inspect) {
		st.bumpInspect()
	}
	st.bumpPanel()
	st.ensureDormantActiveTabWakeup()
}

// ensureDormantActiveTabWakeup 对 LRU 淘汰休眠的当前可见标签去重派发异步重载，主线程零阻塞。
func (st *browserPanelState) ensureDormantActiveTabWakeup() {
	if st.disposed || st.view.Call == nil || !panelPeekShown(st.view) || st.crashed {
		return
	}
	if st.deps.WebViewAvailable != nil && !st.deps.WebViewAvailable() {
		return
	}
	active := st.resolveActiveTab()
	if active == nil || active.Loaded || active.Loading || active.Creating {
		return
	}
	if st.reloadingTabs[active.ID] {
		return
	}
	tabID := active.ID
	st.reloadingTabs[tabID] = true
	req := pluginapi.WebSurfaceNavigateRequest{
		ResourceID: tabID,
		MountSeq:   st.mountSeq,
		Op:         "reload",
	}
	st.callRPC(panelRPCNavigate, req, func(raw json.RawMessage, err error) {
		delete(st.reloadingTabs, tabID)
		if err != nil {
			st.lastErr = err.Error()
			st.bumpPanel()
			return
		}
		var resp pluginapi.WebSurfaceActionResponse
		if panelDecodeJSON(raw, &resp) && resp.Refresh {
			st.loadState()
		}
	})
}

func panelSettingsBookmarksEqual(a, b *pluginapi.BrowserSettingsView) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return slices.Equal(a.Bookmarks, b.Bookmarks)
}

func panelInspectEqual(a, b *pluginapi.BrowserInspectCaptureView) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.TabID == b.TabID &&
		a.URL == b.URL &&
		a.Selector == b.Selector &&
		a.Tag == b.Tag &&
		a.MediaRef == b.MediaRef &&
		panelFormatInspectDimensions(a.Styles) == panelFormatInspectDimensions(b.Styles)
}
