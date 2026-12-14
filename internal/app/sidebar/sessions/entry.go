// entry.go 定义 sessions 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package sessions

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	wt "plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

// Host 定义侧栏会话列表与操作菜单所需的最小跨大域回调契约。
type Host struct {
	Worktree *wt.Coordinator

	AllDisplayProviders          func() []llm.ProviderConfig
	CleanupDeletedSessions       func(ids []string, settled map[string]bool)
	ExportSessionMarkdown        func(sessionID string)
	ExportSessionSQLite          func(sessionID string)
	ForgetSessionScratchAsync    func(ids ...string)
	GarbageCollectMediaAsync     func()
	HasAnyOverlayOpen            func() bool
	HasPendingApprovalForSession func(sessionID string) bool
	MoveSessionToProject         func(sessionID, projectID string)
	OnSessionArchivedOrDeleted   func(sessionID string, deleted, wasArchived bool)
	OpenSessionWindow            func(sessionID string)
	OpenSplitSession             func(sessionID string)
	OpenTracePanel               func(sessionID string)
	PublishSessionLifecycle      func(kind, sessionID, parentID, projectID, cwd string, deleted, archived bool)
	ReloadSessions               func()
	ResetActiveSession           func()
	SetAllProjectsCollapsed      func(collapsed bool)
	SetGlobalProjectSortMode     func(mode string)
	SidebarMenuItems             func(req stateplugins.SidebarSessionReq, m locales.Messages) []stateplugins.SidebarMenuItem
	WorktreeDeleteWarning        func(sessionID string) (uncommitted []string, unmerged int, branch string, ok bool)

	pinnedGen        map[string]uint64
	unreadGen        map[string]uint64
	archivedGen      map[string]uint64
	hoverOpenCancel  func()
	hoverLeaveCancel func()
}

func (h *Host) cancelHoverOpen() {
	if h != nil && h.hoverOpenCancel != nil {
		h.hoverOpenCancel()
		h.hoverOpenCancel = nil
	}
}

func (h *Host) cancelHoverLeave() {
	if h != nil && h.hoverLeaveCancel != nil {
		h.hoverLeaveCancel()
		h.hoverLeaveCancel = nil
	}
}

func (h *Host) cancelHoverTimers() {
	h.cancelHoverOpen()
	h.cancelHoverLeave()
}

func nextMutationGen(m *map[string]uint64, id string) uint64 {
	if *m == nil {
		*m = map[string]uint64{}
	}
	(*m)[id]++
	return (*m)[id]
}

func (h *Host) clearMutationGens(ids []string) {
	if h == nil {
		return
	}
	for _, id := range ids {
		delete(h.pinnedGen, id)
		delete(h.unreadGen, id)
		delete(h.archivedGen, id)
	}
}

// submitSessionDBWrite 将侧栏会话摘要写库提交至 Runtime.DBWriter 串行队列（FIFO 保序），避免并发写库乱序。
func (a *view) submitSessionDBWrite(fn func()) {
	if a.rt != nil && a.rt.Data != nil && a.rt.Data.DBWriter != nil {
		a.rt.Data.DBWriter.Submit(fn)
		return
	}
	if a.rt != nil {
		a.rt.Spawn(fn)
		return
	}
	go fn()
}

// replaceSessionSummary 整条替换目标会话摘要并刷新侧栏。
func (a *view) replaceSessionSummary(updated session.Summary) {
	a.patchSessionSummary(updated.ID, func(cur *session.Summary) { *cur = updated })
}

// patchSessionSummary 仅按回调局部更新目标会话摘要字段，避免滞后的异步回包覆盖其他字段的较新乐观态。
func (a *view) patchSessionSummary(id string, patch func(*session.Summary)) {
	for i := range *a.sessions {
		if (*a.sessions)[i].ID == id {
			patch(&(*a.sessions)[i])
			a.signals.Notify(kit.DomainSidebar)
			return
		}
	}
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

type view struct {
	rt                  *state.Runtime
	signals             *kit.UISignals
	prefs               *state.Preferences
	sessionList         *state.SessionListState
	composer            *state.ComposerUIState
	agentRuntime        *state.AgentRuntimeState
	hostBridge          *state.HostBridgeState
	mainWin             *state.WindowScope
	sessions            *[]session.Summary
	projects            *[]project.Project
	history             *[]string
	historyIdx          *int
	errorText           *string
	sidebarScroll       **ui.ScrollState
	sidebarDrawerScroll **ui.ScrollState
	host                *Host

	currentID                 func() string
	dataDir                   func() string
	views                     func() map[string]*state.SessionView
	chatTitleMenuHandle       func() ui.Element
	chatPaneHandle            func() ui.Element
	sessionMenuAnchorHandle   func() ui.Element
	activePane                func() *state.ChatPane
	closeSessionMenu          func()
	commitActiveSession       func(string)
	currentWindow             func() *state.WindowScope
	dismissSidebarHoverCard   func()
	findProject               func(string) (*project.Project, int)
	findProjectByPath         func(string) (*project.Project, int)
	findSession               func(string) (session.Summary, bool)
	handleSplitSessionRemoval func(string, bool) (bool, bool)
	hasProjectDialog          func() bool
	hasSessionDraft           func(string) bool
	inspectChatWorkspace      func(string) workspace.ChatWorkspaceInfo
	isChatWorkspacePath       func(string) bool
	isRunning                 func(string) bool
	pushToast                 func(ui.Toast)
	reduceMotion              func() bool
	restorePaneDraft          func(*state.ChatPane)
	savePaneDraft             func(*state.ChatPane)
	savePreferences           func()
	saveSessionDraft          func(string, state.SessionDraft)
	savedDraftCount           func() int
	sessionActivity           func(string) state.SessionActivity
	sessionCWD                func(string) string
	visibleStageSessionIDs    func() []string
	window                    func(string) *state.WindowScope
	windowForPaneID           func(string) *state.WindowScope
	windowPopoutPaneID        func() string
}

func newView(a *state.App, h *Host) *view {
	host := h.orEmpty()
	if a == nil {
		return &view{host: host}
	}
	return &view{
		rt:                        a.RT,
		signals:                   &a.Signals,
		prefs:                     &a.Prefs,
		sessionList:               &a.SessionList,
		composer:                  &a.Composer,
		agentRuntime:              &a.AgentRuntime,
		hostBridge:                &a.Host,
		mainWin:                   a.MainWindow(),
		sessions:                  &a.Sessions,
		projects:                  &a.Projects,
		history:                   &a.History,
		historyIdx:                &a.HistoryIdx,
		errorText:                 &a.ErrorText,
		sidebarScroll:             &a.SidebarScroll,
		sidebarDrawerScroll:       &a.SidebarDrawerScroll,
		host:                      host,
		currentID:                 func() string { return a.CurrentID },
		dataDir:                   func() string { return a.DataDir },
		views:                     func() map[string]*state.SessionView { return a.Views },
		chatTitleMenuHandle:       func() ui.Element { return a.ChatTitleMenuHandle },
		chatPaneHandle:            func() ui.Element { return a.ChatPaneHandle },
		sessionMenuAnchorHandle:   func() ui.Element { return a.SessionMenuAnchorHandle },
		activePane:                a.ActivePane,
		closeSessionMenu:          a.CloseSessionMenu,
		commitActiveSession:       a.CommitActiveSession,
		currentWindow:             a.CurrentWindow,
		dismissSidebarHoverCard:   a.DismissSidebarHoverCard,
		findProject:               a.FindProject,
		findProjectByPath:         a.FindProjectByPath,
		findSession:               a.FindSession,
		handleSplitSessionRemoval: a.HandleSplitSessionRemoval,
		hasProjectDialog:          a.HasProjectDialog,
		hasSessionDraft:           a.HasSessionDraft,
		inspectChatWorkspace:      a.InspectChatWorkspace,
		isChatWorkspacePath:       a.IsChatWorkspacePath,
		isRunning:                 a.IsRunning,
		pushToast:                 a.PushToast,
		reduceMotion:              a.ReduceMotion,
		restorePaneDraft:          a.RestorePaneDraft,
		savePaneDraft:             a.SavePaneDraft,
		savePreferences:           a.SavePreferences,
		saveSessionDraft:          a.SaveSessionDraft,
		savedDraftCount:           a.SavedDraftCount,
		sessionActivity:           a.SessionActivity,
		sessionCWD:                a.SessionCWD,
		visibleStageSessionIDs:    a.VisibleStageSessionIDs,
		window:                    a.Window,
		windowForPaneID:           a.WindowForPaneID,
		windowPopoutPaneID:        a.WindowPopoutPaneID,
	}
}

func BuildGroupActivity(a *state.App, h *Host, sessions []session.Summary, count int, countColor s.Color) {
	newView(a, h).buildGroupActivity(sessions, count, countColor)
}

func BuildProjectSortMenu(a *state.App, h *Host) {
	newView(a, h).buildProjectSortMenu()
}

// BuildSessionDeleteDialog 在主窗口挂载会话删除二次确认弹窗。
func BuildSessionDeleteDialog(a *state.App, h *Host) {
	BuildSessionDeleteDialogFor(a, h, a.MainWindow())
}

// BuildSessionDeleteDialogFor 在指定窗口作用域挂载会话删除二次确认弹窗。
func BuildSessionDeleteDialogFor(a *state.App, h *Host, win *state.WindowScope) {
	newView(a, h).buildSessionDeleteDialog(win)
}

// BuildSessionMenu 在主窗口挂载会话右键与标题栏操作菜单。
func BuildSessionMenu(a *state.App, h *Host) {
	BuildSessionMenuFor(a, h, a.MainWindow())
}

// BuildSessionMenuFor 在指定窗口作用域挂载会话右键与标题栏操作菜单。
func BuildSessionMenuFor(a *state.App, h *Host, win *state.WindowScope) {
	newView(a, h).buildSessionMenu(win)
}

// BuildSessionRenameDialog 在主窗口挂载会话重命名弹窗。
func BuildSessionRenameDialog(a *state.App) {
	BuildSessionRenameDialogFor(a, nil, a.MainWindow())
}

// BuildSessionRenameDialogFor 在指定窗口作用域挂载会话重命名弹窗。
func BuildSessionRenameDialogFor(a *state.App, h *Host, win *state.WindowScope) {
	newView(a, h).buildSessionRenameDialog(win)
}

func BuildSidebarHoverCard(a *state.App, h *Host, topInset float32) {
	newView(a, h).buildSidebarHoverCard(topInset)
}

func BuildThreadFoldButton(a *state.App, key, sessionID, title string, collapsed, reduced bool, onRightClick func(ui.Element)) ui.Element {
	return newView(a, nil).buildThreadFoldButton(key, sessionID, title, collapsed, reduced, onRightClick)
}

func BuildThreadFoldedBadge(a *state.App, h *Host, children []session.Summary, reduced bool) {
	newView(a, h).buildThreadFoldedBadge(children, reduced)
}

func CanStepHistory(a *state.App, delta int) bool {
	return newView(a, nil).canStepHistory(delta)
}

func DeleteSession(a *state.App, h *Host, id string) {
	newView(a, h).deleteSession(id)
}

func EnsureSessionCardStats(a *state.App, summary session.Summary) (session.Stats, session.SpendSummary, bool, bool) {
	return newView(a, nil).ensureSessionCardStats(summary)
}

func ExpandParentForSession(a *state.App, sessionID string) {
	newView(a, nil).expandParentForSession(sessionID)
}

func GroupActivityOf(a *state.App, h *Host, sessions []session.Summary) (mark GroupActivityMark, activeCount int) {
	return newView(a, h).groupActivityOf(sessions)
}

func GroupedSidebarSessions(a *state.App, h *Host) (pinned []session.Summary, byProject map[string][]session.Summary, loose []session.Summary) {
	return newView(a, h).groupedSidebarSessions()
}

func HistoryStepTarget(a *state.App, delta int) (idx int, ok bool) {
	return newView(a, nil).historyStepTarget(delta)
}

func IsParentSessionCollapsed(a *state.App, parentID string) bool {
	return newView(a, nil).isParentSessionCollapsed(parentID)
}

func IsSectionCollapsed(a *state.App, key string) bool {
	return newView(a, nil).isSectionCollapsed(key)
}

func IsSidebarDragging(a *state.App) bool {
	return newView(a, nil).isSidebarDragging()
}

func LeaveSidebarHoverCard(a *state.App, h *Host, kind state.SidebarHoverCardKind, id string) {
	newView(a, h).leaveSidebarHoverCard(kind, id)
}

// PressSidebarHoverCard 在按下或点击侧栏会话/项目行时平滑收起悬停卡并登记短冷却点击抑制，
// 杜绝 MouseDown 瞬移左上角、已淡出旧卡幽灵复活与点击瞬间卡片回弹遮挡点击反馈。
func PressSidebarHoverCard(a *state.App, h *Host, kind state.SidebarHoverCardKind, id string, hasPt bool, pt ui.Point) {
	newView(a, h).pressSidebarHoverCard(kind, id, hasPt, pt)
}

// MoveSidebarHoverCard 在侧栏行内未按压移动光标时做极轻量 O(1) 检查，
// 让点击收起或滚动/弹窗关闭后仍停留在行内的光标经轻微移动即可重新唤醒悬停卡。
func MoveSidebarHoverCard(a *state.App, h *Host, kind state.SidebarHoverCardKind, id string, rect ui.Rect, pt ui.Point) {
	newView(a, h).moveSidebarHoverCard(kind, id, rect, pt)
}

func MarkSessionViewed(a *state.App, h *Host, id string) {
	newView(a, h).markSessionViewed(id)
}

func OpenSessionDeleteConfirm(a *state.App, h *Host, sum session.Summary) {
	newView(a, h).openSessionDeleteConfirm(sum)
}

func OpenSessionMenuAtAnchor(a *state.App, sessionID, anchorKey string) {
	newView(a, nil).openSessionMenuAtAnchor(sessionID, anchorKey)
}

func OpenSessionMenuAtPoint(a *state.App, sessionID string, pt ui.Point) {
	newView(a, nil).openSessionMenuAtPoint(sessionID, pt)
}

func OpenSessionMenuAtPointForRow(a *state.App, sessionID, anchorKey string, pt ui.Point) {
	newView(a, nil).openSessionMenuAtPointForRow(sessionID, anchorKey, pt)
}

func OpenSessionMenuBelowAnchor(a *state.App, sessionID string) {
	newView(a, nil).openSessionMenuBelowAnchor(sessionID)
}

func ProjectNameForSession(a *state.App, sum session.Summary) string {
	return newView(a, nil).projectNameForSession(sum)
}

func RemoveDeletedSessions(a *state.App, h *Host, ids []string, removed map[string]bool) {
	newView(a, h).removeDeletedSessions(ids, removed)
}

func NotifySessionDeleted(a *state.App, h *Host, id string) {
	newView(a, h).notifySessionArchivedOrDeleted(id, true, false)
}

func ReplaceSessionSummary(a *state.App, updated session.Summary) {
	newView(a, nil).replaceSessionSummary(updated)
}

// ApplyAutoTitle 仅应用自动标题字段，保留异步回包之后的模型选择和手动命名。
func ApplyAutoTitle(a *state.App, updated session.Summary) {
	newView(a, nil).patchSessionSummary(updated.ID, func(cur *session.Summary) {
		// 自动标题写库后，用户仍可能在主线程完成改名，晚到的回包须尊重当前手动标记。
		if !cur.TitleEdited {
			cur.Title = updated.Title
		}
	})
}

func ResolveComposerModelPricing(a *state.App, h *Host, model state.ComposerModel) *llm.ModelPricing {
	return newView(a, h).resolveComposerModelPricing(model)
}

func SessionIsActivelyRunningOrWaiting(a *state.App, h *Host, id string) bool {
	return newView(a, h).sessionIsActivelyRunningOrWaiting(id)
}

// HasRunningSessionOrSubsessions 校验目标会话或其名下全部隐藏子会话（含子 Agent / 侧边聊天）是否有任意活跃轮次。
func HasRunningSessionOrSubsessions(a *state.App, id string) bool {
	return newView(a, nil).hasRunningSessionOrSubsessions(id)
}

// SessionStatusRollup 返回指定会话及其隐藏子会话树的聚合状态（waiting > running > failed > done）。
func SessionStatusRollup(a *state.App, h *Host, id string) SessionRollupStatus {
	return newView(a, h).sessionStatusRollup(id)
}

func SessionMenuItem(a *state.App, key string, icon *ui.SVG, label string, danger bool, arg0 float32, onClick func()) {
	newView(a, nil).sessionMenuItem(key, icon, label, danger, arg0, onClick)
}

func SetSessionActivity(a *state.App, id string, mark state.SessionActivity) {
	newView(a, nil).setSessionActivity(id, mark)
}

func SetSessionArchived(a *state.App, h *Host, id string, archived bool) {
	newView(a, h).setSessionArchived(id, archived)
}

func SetSessionPinned(a *state.App, h *Host, id string, pinned bool) {
	newView(a, h).setSessionPinned(id, pinned)
}

func SetSessionUnreadWithToast(a *state.App, h *Host, id string, unread, notifySuccess bool) {
	newView(a, h).setSessionUnreadWithToast(id, unread, notifySuccess)
}

func ShouldShowSessionInSidebar(a *state.App, h *Host, sum session.Summary) bool {
	return newView(a, h).shouldShowSessionInSidebar(sum)
}

func SidebarGroups(a *state.App, h *Host) *state.SidebarGroupsCache {
	return newView(a, h).sidebarGroups()
}

// SidebarTreeStructuralSig 对实际进入侧栏展示的分组树计算结构签名（不混入 CurrentID 或运行态），
// 避免点击切换会话或任务启停时销毁重建整棵侧栏树导致按钮失焦或布局跳变。
func SidebarTreeStructuralSig(a *state.App, groups *state.SidebarGroupsCache, tick uint64) uint64 {
	h := kit.FnvMixUint64(14695981039346656037, tick)
	mixNodes := func(nodes []state.SessionTreeNode) {
		h = kit.FnvMixUint64(h, uint64(len(nodes)))
		for _, n := range nodes {
			h = kit.FnvMixString(h, n.Summary.ID)
			h = kit.FnvMixString(h, n.Summary.Title)
			h = kit.FnvMixString(h, n.Summary.ProjectID)
			h = kit.FnvMixBool(h, n.Summary.Pinned)
			h = kit.FnvMixUint64(h, uint64(n.Summary.UpdatedAt))
			h = kit.FnvMixUint64(h, uint64(len(n.Children)))
			for _, ch := range n.Children {
				h = kit.FnvMixString(h, ch.ID)
				h = kit.FnvMixString(h, ch.Title)
				h = kit.FnvMixUint64(h, uint64(ch.UpdatedAt))
			}
		}
	}
	mixNodes(groups.PinnedTree)
	h = kit.FnvMixUint64(h, uint64(len(a.Projects)))
	for _, proj := range a.Projects {
		h = kit.FnvMixString(h, proj.ID)
		h = kit.FnvMixString(h, proj.Name)
		if a.SessionList.ShownByProject != nil {
			h = kit.FnvMixUint64(h, uint64(a.SessionList.ShownByProject[proj.ID]))
		}
		mixNodes(groups.ProjectTrees[proj.ID])
	}
	mixNodes(groups.LooseTree)
	return h
}

func ToggleParentSessionCollapsed(a *state.App, parentID string) {
	newView(a, nil).toggleParentSessionCollapsed(parentID)
}

func ToggleSectionCollapsed(a *state.App, key string) {
	newView(a, nil).toggleSectionCollapsed(key)
}

func TrackSidebarHoverCard(a *state.App, h *Host, kind state.SidebarHoverCardKind, id string, rect ui.Rect) {
	newView(a, h).trackSidebarHoverCard(kind, id, rect)
}

// EnsureDragY 懒初始化并返回拖拽垂直坐标信号，避免重置拖拽状态结构体时清空既有信号引用。
func EnsureDragY(sig **ui.Signal[float32], initial float32) *ui.Signal[float32] {
	if *sig == nil {
		*sig = ui.NewSignal(initial)
	}
	return *sig
}

// ComputeDropTargetFromEls 按挂载期登记的活体元素实时 Bounds 计算拖拽落点索引；仅当测试未挂载整列时回退 rects。
func ComputeDropTargetFromEls(ids []string, els map[string]ui.Element, fallbackRects map[string]ui.Rect, keyPrefix string, from int, pointerY float32) int {
	if len(ids) == 0 {
		return from
	}
	rects := make(map[string]ui.Rect, len(ids))
	for _, id := range ids {
		k := keyPrefix + id
		if el, ok := els[k]; ok && el.Valid() {
			if b := el.Bounds(); b.H > 0 {
				rects[k] = b
				continue
			}
		}
		if fallbackRects != nil {
			if r, ok := fallbackRects[k]; ok && r.H > 0 {
				rects[k] = r
			}
		}
	}
	return kit.ComputeDropTargetIndex(ids, rects, keyPrefix, from, pointerY)
}
