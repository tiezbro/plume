// panel_state.go 管理内置浏览器主面板单挂载实例状态、web_surface.state/sync_mount 状态同步、
// 宿主局部合并快照、多 Agent 非抢焦视角、地址栏保焦策略、访问历史与 LRU 休眠标签唤醒（纯 UI 线程零锁）。
package browser

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

type browserPanelSnap struct {
	tabs                []pluginapi.BrowserTabView
	activeTab           *pluginapi.BrowserTabView
	curURL              string
	curTitle            string
	curVP               pluginapi.BrowserViewportSpec
	agentLock           pluginapi.BrowserAgentLockView
	activeTabLock       pluginapi.BrowserAgentLockView
	activeAgentCount    int
	approvals           []pluginapi.WebSurfaceApprovalView
	wall                *pluginapi.BrowserWallInfo
	canBack             bool
	canFwd              bool
	loading             bool
	loaded              bool
	creating            bool
	crashed             bool
	loadErr             string
	loadErrURL          string
	redirectLoopBlocked bool
	hasLiveWebView      bool
	notice              string
	lastErr             string
	mountSeq            uint64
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

	// 细粒度响应式信号：拆分面板/宿主局部/书签/检视/弹层/聚焦更新域，防止书签或网页加载重建地址栏。
	panelRev    *ui.Signal[uint64]
	localRev    *ui.Signal[uint64]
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

	startPage *startPageController

	// 地址栏草稿与新建标签焦点状态（主线程独占）。
	addrFocused     bool
	pendingNewTab   bool
	addrDirty       bool
	awaitingNavSync bool
	userPinnedLocal bool
	lastSyncedTabID string
	lastSyncedURL   string

	// 浮层、检视、休眠唤醒与后端快照状态（主线程独占）。
	viewportMenuOpen bool
	moreMenuOpen     bool
	crashed          bool
	lastErr          string
	mountSeq         uint64
	stateGen         uint64
	bookmarksGen     uint64
	bookmarksVer     uint64
	reloadingTabs    map[string]bool
	history          []panelHistoryEntry
	bookmarks        []browserBookmark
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
		localRev:      ui.NewSignal[uint64](0),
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
		bookmarks:     append([]browserBookmark(nil), initCtx.Bookmarks...),
		surfaceState:  initState,
	}
	st.startPage = newStartPageController(deps.StartPage, func(raw string) {
		st.consumePendingNewTab()
		st.navigateFromOmnibox(raw, true)
	})
	st.crashed = isCrashNotice(initState.Notice)
	for _, tab := range initState.Tabs {
		st.recordHistory(tab.Title, tab.URL)
	}
	if active := st.resolveActiveTab(); active != nil {
		if active.IsCrashed {
			st.crashed = true
		}
		if !st.pendingNewTab {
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
func (st *browserPanelState) bumpLocal()    { st.bumpSig(st.localRev) }
func (st *browserPanelState) bumpBookmark() { st.bumpSig(st.bookmarkRev) }
func (st *browserPanelState) bumpInspect()  { st.bumpSig(st.inspectRev) }
func (st *browserPanelState) bumpOverlay()  { st.bumpSig(st.overlayRev) }
func (st *browserPanelState) bumpFocus()    { st.bumpSig(st.focusRev) }

func (st *browserPanelState) isUserPinned() bool {
	if st.deps.UserPinnedTab != nil {
		return st.deps.UserPinnedTab()
	}
	return st.userPinnedLocal
}

func (st *browserPanelState) setUserPinned(pinned bool) {
	st.userPinnedLocal = pinned
	if st.deps.SetUserPinnedTab != nil {
		st.deps.SetUserPinnedTab(pinned)
	}
}

func (st *browserPanelState) isLocked() bool {
	snap := st.samplePanelSnap()
	return snap.activeTabLock.Locked || (snap.activeTab == nil && snap.agentLock.Locked)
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
	if st.addrEl != nil && st.addrEl.Valid() && ui.Untrack(st.addrEl.Focused) {
		return true
	}
	if st.emptyAddrEl != nil && st.emptyAddrEl.Valid() && ui.Untrack(st.emptyAddrEl.Focused) {
		return true
	}
	return false
}

func (st *browserPanelState) resolveTabLock(tabs []pluginapi.BrowserTabView, active *pluginapi.BrowserTabView, agg pluginapi.BrowserAgentLockView) pluginapi.BrowserAgentLockView {
	if active == nil {
		if agg.Locked && strings.TrimSpace(agg.TabID) == "" {
			return agg
		}
		return pluginapi.BrowserAgentLockView{}
	}
	if st.deps.TabLockState != nil {
		return st.deps.TabLockState(active.ID)
	}
	if len(active.ActiveAgents) > 0 {
		lead := active.ActiveAgents[0]
		queued := 0
		for _, ag := range active.ActiveAgents {
			if ag.Phase == "queued" {
				queued++
			}
		}
		return pluginapi.BrowserAgentLockView{
			Locked:      true,
			Phase:       lead.Phase,
			TabID:       active.ID,
			AgentID:     lead.AgentID,
			AgentLabel:  lead.AgentLabel,
			ColorIndex:  lead.ColorIndex,
			ActionLabel: lead.ActionLabel,
			StepIndex:   lead.StepIndex,
			StepTotal:   lead.StepTotal,
			ActiveCount: len(active.ActiveAgents),
			QueuedCount: queued,
		}
	}
	if agg.Locked && (strings.TrimSpace(agg.TabID) == "" || agg.TabID == active.ID) {
		return agg
	}
	_ = tabs
	return pluginapi.BrowserAgentLockView{}
}

func countActiveAgents(tabs []pluginapi.BrowserTabView, agg pluginapi.BrowserAgentLockView) int {
	seen := map[string]struct{}{}
	for _, t := range tabs {
		for _, ag := range t.ActiveAgents {
			if id := strings.TrimSpace(ag.AgentID); id != "" {
				seen[id] = struct{}{}
			}
		}
	}
	n := max(len(seen), agg.ActiveCount)
	if n > 0 {
		return n
	}
	if agg.Locked {
		return 1
	}
	return 0
}

func (st *browserPanelState) resolveActiveTabFrom(
	tabs []pluginapi.BrowserTabView,
	preferredID string,
	lock pluginapi.BrowserAgentLockView,
	activeAgentCount int,
) *pluginapi.BrowserTabView {
	if len(tabs) == 0 {
		return nil
	}
	if !lock.Locked && activeAgentCount == 0 {
		st.setUserPinned(false)
	}
	// 仅在用户未主动手动切页（且单 Agent 独占）时自动跟随展示 Agent 正在操作的标签页，
	// 多 Agent 并发或用户主动切换查看其他标签页时绝不强行抢焦跳页。
	if lock.Locked && strings.TrimSpace(lock.TabID) != "" && !st.isUserPinned() && activeAgentCount <= 1 {
		for i := range tabs {
			if tabs[i].ID == lock.TabID {
				cp := tabs[i]
				return &cp
			}
		}
	}
	if want := strings.TrimSpace(preferredID); want != "" {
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

func (st *browserPanelState) resolveActiveTab() *pluginapi.BrowserTabView {
	if st.deps.LocalSnapshot != nil {
		if ls := st.deps.LocalSnapshot(); ls != nil {
			return st.resolveActiveTabFrom(ls.Tabs, ls.ActiveTabID, ls.AgentLock, ls.ActiveAgentCount)
		}
	}
	var lock pluginapi.BrowserAgentLockView
	if st.surfaceState.AgentLock != nil {
		lock = *st.surfaceState.AgentLock
	}
	agCount := countActiveAgents(st.surfaceState.Tabs, lock)
	return st.resolveActiveTabFrom(st.surfaceState.Tabs, st.surfaceState.ActiveID, lock, agCount)
}

func (st *browserPanelState) activeResourceID() string {
	if tab := st.resolveActiveTab(); tab != nil {
		return tab.ID
	}
	return strings.TrimSpace(st.surfaceState.ActiveID)
}

func (st *browserPanelState) samplePanelSnap() *browserPanelSnap {
	if st.deps.LocalSnapshot != nil {
		if ls := st.deps.LocalSnapshot(); ls != nil {
			if ls.SessionID != "" {
				st.sessionID = ls.SessionID
			}
			active := st.resolveActiveTabFrom(ls.Tabs, ls.ActiveTabID, ls.AgentLock, ls.ActiveAgentCount)
			activeLock := ls.ActiveTabLock
			if active != nil && activeLock.TabID != active.ID {
				activeLock = st.resolveTabLock(ls.Tabs, active, ls.AgentLock)
			}
			snap := &browserPanelSnap{
				tabs:                append([]pluginapi.BrowserTabView(nil), ls.Tabs...),
				activeTab:           active,
				agentLock:           ls.AgentLock,
				activeTabLock:       activeLock,
				activeAgentCount:    ls.ActiveAgentCount,
				approvals:           append([]pluginapi.WebSurfaceApprovalView(nil), st.surfaceState.Approvals...),
				wall:                st.surfaceState.Wall,
				crashed:             ls.Crashed || st.crashed,
				loadErr:             ls.LoadErr,
				loadErrURL:          ls.LoadErrURL,
				redirectLoopBlocked: ls.RedirectLoopBlocked,
				hasLiveWebView:      ls.HasLiveWebView,
				notice:              strings.TrimSpace(st.surfaceState.Notice),
				lastErr:             strings.TrimSpace(st.lastErr),
				mountSeq:            st.mountSeq,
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
				if active.IsCrashed {
					snap.crashed = true
				}
			} else {
				snap.curVP = panelNormalizeViewport(pluginapi.BrowserViewportSpec{})
			}
			return snap
		}
	}

	var lock pluginapi.BrowserAgentLockView
	if st.surfaceState.AgentLock != nil {
		lock = *st.surfaceState.AgentLock
	}
	agCount := countActiveAgents(st.surfaceState.Tabs, lock)
	active := st.resolveActiveTabFrom(st.surfaceState.Tabs, st.surfaceState.ActiveID, lock, agCount)
	activeLock := st.resolveTabLock(st.surfaceState.Tabs, active, lock)

	snap := &browserPanelSnap{
		tabs:             append([]pluginapi.BrowserTabView(nil), st.surfaceState.Tabs...),
		activeTab:        active,
		agentLock:        lock,
		activeTabLock:    activeLock,
		activeAgentCount: agCount,
		approvals:        append([]pluginapi.WebSurfaceApprovalView(nil), st.surfaceState.Approvals...),
		wall:             st.surfaceState.Wall,
		crashed:          st.crashed,
		notice:           strings.TrimSpace(st.surfaceState.Notice),
		lastErr:          strings.TrimSpace(st.lastErr),
		mountSeq:         st.mountSeq,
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
		if active.IsCrashed {
			snap.crashed = true
		}
		if st.deps.TabErrorState != nil {
			snap.loadErr, snap.loadErrURL, snap.redirectLoopBlocked = st.deps.TabErrorState(active.ID)
		}
		wvAvail := (st.deps.BuildViewportStack != nil || st.deps.BuildViewport != nil) &&
			(st.deps.WebViewAvailable == nil || st.deps.WebViewAvailable())
		snap.hasLiveWebView = wvAvail && snap.loaded && !snap.crashed && snap.loadErr == ""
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
	st.setUserPinned(true)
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
