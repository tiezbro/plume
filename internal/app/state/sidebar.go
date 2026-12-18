// sidebar.go 定义左侧项目菜单、会话列表树、悬停卡片、拖拽与分屏共享状态模型。
package state

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	stateext "plume/internal/app/state/extensions"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/core/workspace/project"
)

// chatSplitState 跟踪分栏开合动画的列宽缓存以及当前帧对话列净宽。
type ChatSplitState struct {
	ColumnSig [6]float32
	// StageW/StageH 是当前帧对话主区的实际布局宽高（扣除侧栏、顶栏、堆叠面板与停靠区后的净尺寸），
	// 让消息流、欢迎页与输入框首帧即拿到准确尺寸，不必滞后一帧读 Bounds()。
	StageW float32
	StageH float32
	// Share 记录当前内存态分屏左屏占比（仅用于同帧布局签名检测，不持久化落盘）。
	Share float32
	// LastStageW 记录最近一次分屏舞台布局测得的净宽，供跨子域在窄屏退化时判定双屏是否实际可见。
	LastStageW float32
}

type ProjectMenuState struct {
	ProjectID string
	FromPoint bool
	Point     ui.Point
}
type ProjectRemoveState struct{ ProjectID, Name, Path string }
type ProjectCreateState struct {
	Name      string
	Folders   []string
	NameInput ui.Element
}

type SessionActivity string

const (
	ActivityNone   SessionActivity = ""
	ActivityDone   SessionActivity = "done"
	ActivityFailed SessionActivity = "failed"
)

type SessionMenuState struct {
	SessionID           string
	AnchorKey           string
	FromPoint           bool
	BelowAnchor         bool
	Point               ui.Point
	WindowID            string // 归属窗口 ID（空串默认主窗口），用于隔离主窗与独立副窗会话菜单
	Mode                string // "" 主菜单 | "projects" 原地切换的项目页
	OpenInSubmenu       bool
	OpenInAnchorHandle  ui.Element
	OpenInLeaveAt       time.Time
	OpenInPointerInside bool
	OpenInRowWasHovered bool
}

type SessionRenameState struct {
	SessionID string
	WindowID  string // 归属窗口 ID（空串兼容旧夹具按 TargetPaneID 归属）
	Draft     string
	Saving    bool
	ErrText   string
	Input     ui.Element
}

type SessionDeleteState struct {
	SessionID              string
	WindowID               string // 归属窗口 ID（空串兼容旧夹具按 TargetPaneID 归属）
	Title                  string
	Messages               int
	Descendants            []string
	HasWorktree            bool
	WorktreeBranch         string
	WorktreeUncommitted    []string
	WorktreeUnmerged       int
	HasChatWorkspace       bool
	ChatWorkspacePath      string
	ChatWorkspaceFileCount int
	DeleteChatWorkspace    bool
	// Probing 标记后台工作树与临时工作区风险探测仍在进行；
	// RiskRev 在后台回填结果变更后单调递增，供弹窗内层细粒度原位重绘而不重建外层 ModalDialog。
	Probing bool
	RiskRev uint64
}

type SidebarProjectDragState struct {
	Active, Started                bool
	ProjID, Title                  string
	From, To                       int
	StartX, StartY, DeltaX, DeltaY float32
	PointerX, PointerY             float32
	DragY                          *ui.Signal[float32]
}
type SidebarSessionDragState struct {
	Active, Started                bool
	ProjectID, SessionID, Title    string
	From, To                       int
	StartX, StartY, DeltaX, DeltaY float32
	PointerX, PointerY             float32
	RootIDs                        []string
	DragY                          *ui.Signal[float32]
}
type SessionTreeNode struct {
	Summary  session.Summary
	Children []session.Summary
}

// sidebarGroupsCache 缓存侧栏分组、排序与父子会话树，签名未变时每帧零排序零重分配。
type SidebarGroupsCache struct {
	Valid              bool
	Sig                uint64
	SessionCount       int
	ProjectCount       int
	Pinned             []session.Summary
	PinnedTree         []SessionTreeNode
	PinnedRootIDs      []string
	ByProject          map[string][]session.Summary
	ProjectTrees       map[string][]SessionTreeNode
	ProjectRootIDs     map[string][]string
	AllProjectSessions []session.Summary
	Loose              []session.Summary
	LooseTree          []SessionTreeNode
	LooseRootIDs       []string
}

type SessionListState struct {
	// PendingDeletes 在删库回包前隐藏侧栏行并阻止新轮次，保留原视图、草稿和历史供失败恢复。
	PendingDeletes map[string]bool
	Activity       map[string]SessionActivity
	Menu           *SessionMenuState
	Rename         *SessionRenameState
	ConfirmDelete  *SessionDeleteState

	ProjectSortMenuOpen  bool
	ProjectSortBtnHandle ui.Element
	ShownByProject       map[string]int

	ProjDrag         SidebarProjectDragState
	SessDrag         SidebarSessionDragState
	ProjRects        map[string]ui.Rect
	SessRects        map[string]ui.Rect
	ProjEls, SessEls map[string]ui.Element

	HoverCard   SidebarHoverCardState
	Shortcuts   SidebarShortcutsUIState
	RailMeter   kit.RailMeterPopoverState
	GroupsCache SidebarGroupsCache
	// TimeTickSig 由侧栏相对时间定时器每 30s 递增，仅由各会话行尾细粒度 DynamicOn 订阅，避免整棵侧栏树周期性重建闪烁。
	TimeTickSig *ui.Signal[uint64]
}

// SidebarShortcutDragState 追踪侧栏顶部自定义功能行的拖拽排序态。
type SidebarShortcutDragState struct {
	Active, Started                bool
	ItemID, Title                  string
	From, To                       int
	StartX, StartY, DeltaX, DeltaY float32
	PointerX, PointerY             float32
	IDs                            []string
	DragY                          *ui.Signal[float32]
}

// SidebarShortcutMenuState 描述右键快捷项、顶部导航项或「新对话」时在指针处弹出的上下文菜单。
type SidebarShortcutMenuState struct {
	ItemID, ItemTitle, Slot string
	Point                   ui.Point
}

// SidebarShortcutsUIState 聚合侧栏两套完全独立的自定义导航交互（顶部胶囊栏 + 下方快捷列表）状态。
type SidebarShortcutsUIState struct {
	EditMode, PickerOpen, ListMoreOpen                bool
	TopNavEditMode, TopNavPickerOpen, TopMoreOpen     bool
	LongPressFired                                    bool
	LongPressID, LongPressSlot                        string
	PickerClosedAt, TopNavPickerClosedAt              time.Time
	TopMoreClosedAt, ListMoreClosedAt, LongPressSince time.Time
	TopAnchorHandle, TopNavAnchorHandle               ui.Element
	TopMoreHandle, ListMoreHandle                     ui.Element
	ContextMenu                                       *SidebarShortcutMenuState
	Drag, TopNavDrag                                  SidebarShortcutDragState
	ItemRects, TopNavRects                            map[string]ui.Rect
	ItemEls, TopNavEls                                map[string]ui.Element
	OrderTrack                                        []string
	LeavingCollapses                                  map[string]bool
}

// HasOverlay 报告两套自定义导航入口是否存在打开中的自定义浮层、右键菜单或溢出「更多」菜单。
func (s SidebarShortcutsUIState) HasOverlay() bool {
	return s.PickerOpen || s.TopNavPickerOpen || s.ContextMenu != nil || s.TopMoreOpen || s.ListMoreOpen
}

// HasAnyEditMode 报告两套自定义导航入口中是否存在任一编辑态。
func (s SidebarShortcutsUIState) HasAnyEditMode() bool { return s.EditMode || s.TopNavEditMode }

// CloseTransient 统一关闭两套自定义导航入口的全部临时浮层与溢出菜单（不退出编辑态）。
func (s *SidebarShortcutsUIState) CloseTransient() {
	s.PickerOpen = false
	s.TopNavPickerOpen = false
	s.TopMoreOpen = false
	s.ListMoreOpen = false
	s.ContextMenu = nil
}

// ExitAllEditModes 退出两套自定义导航的编辑态并清空拖拽状态。
func (s *SidebarShortcutsUIState) ExitAllEditModes() {
	s.EditMode, s.TopNavEditMode = false, false
	s.Drag, s.TopNavDrag = SidebarShortcutDragState{}, SidebarShortcutDragState{}
}

type SidebarHoverCardKind int

const (
	HoverCardNone SidebarHoverCardKind = iota
	HoverCardSession
	HoverCardProject
)

type CachedSessionStats struct {
	UpdatedAt int64
	Stats     session.Stats
	Spend     session.SpendSummary
	HasSpend  bool
	Loaded    bool
}

type SidebarHoverCardState struct {
	// 悬停意图层：仅描述当前鼠标指向、等待打开或等待跨行接力的目标；
	// 退场定时器到期时严禁清空本层，彻底杜绝旧行退场误杀新行打开。
	HoverKind  SidebarHoverCardKind
	HoverID    string
	HoverRect  ui.Rect
	HoverSince time.Time
	HoverGen   uint64

	// 光标驻留与点击抑制层：记录光标当前所在行与点击瞬间保护，
	// 防止点击收起后卡片立刻弹回遮挡点击反馈，同时允许微移或再悬停正常恢复。
	PointerKind         SidebarHoverCardKind
	PointerID           string
	PointerRect         ui.Rect
	ClickSuppressedKind SidebarHoverCardKind
	ClickSuppressedID   string
	ClickSuppressedAt   time.Time
	ClickPressPoint     ui.Point
	HasClickPressPoint  bool

	// 展示与退场层：描述当前已挂载的悬停卡片及淡出状态；
	// 淡出/关闭期间严禁清零 ShownRect、严禁清零 MeasuredHSig、严禁将 LeavingSig 反转回 false。
	ShownKind  SidebarHoverCardKind
	ShownID    string
	ShownRect  ui.Rect
	Leaving    bool
	LeaveSince time.Time
	LeaveGen   uint64
	DismissGen uint64

	SeenThisFrame     bool
	LastScrollY       float32
	LastDrawerScrollY float32
	MeasuredH         float32
	MeasuredHSig      *ui.Signal[float32]
	LeavingSig        *ui.Signal[bool]
	StatsCache        map[string]CachedSessionStats
	StatsLoading      map[string]int64
	LoadCancel        context.CancelFunc
}

func (hc *SidebarHoverCardState) CancelLoad() {
	if hc.LoadCancel != nil {
		hc.LoadCancel()
		hc.LoadCancel = nil
	}
}

// DismissSidebarHoverCard 安全收起侧栏会话/项目悬停预览卡（用于失焦、滚动、弹窗/菜单打开与拖拽打断等场景）。
// 仅清空展示与待打开身份并同步通知 DomainOverlays 卸载卡片节点；
// 严禁清零 ShownRect、严禁重置 MeasuredHSig 为 0、严禁将 LeavingSig 反转回 false，
// 避免节点尚未卸载前坐标跳回左上角 (0,0) 或已淡出旧卡复活闪现。
func (a *App) DismissSidebarHoverCard() {
	hc := &a.SessionList.HoverCard
	hadHover := hc.HoverKind != HoverCardNone || hc.HoverID != "" ||
		hc.ShownKind != HoverCardNone || hc.ShownID != "" || hc.Leaving
	hc.HoverGen++
	hc.LeaveGen++
	hc.DismissGen++
	hc.HoverKind = HoverCardNone
	hc.HoverID = ""
	hc.HoverRect = ui.Rect{}
	hc.HoverSince = time.Time{}
	hc.ShownKind = HoverCardNone
	hc.ShownID = ""
	hc.Leaving = false
	hc.LeaveSince = time.Time{}
	hc.SeenThisFrame = false

	rm := &a.SessionList.RailMeter
	hadRail := rm.ShownID != "" || !rm.HoverSince.IsZero() || !rm.LeaveSince.IsZero()
	rm.ShownID = ""
	rm.HoverSince = time.Time{}
	rm.LeaveSince = time.Time{}

	if hadHover {
		if mainWin := a.MainWindow(); mainWin != nil && mainWin.Reactive != nil {
			mainWin.SyncHoverCardSignals()
		} else {
			a.Signals.Notify(kit.DomainOverlays)
		}
	}
	if hadRail {
		a.Signals.Notify(kit.DomainOverlays)
	}
}

// CloseSessionMenu 关闭侧栏会话右键菜单。
func (a *App) CloseSessionMenu() {
	a.SessionList.Menu = nil
	a.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
}

// HasSessionDialog 判断是否存在打开中的会话重命名或删除确认框。
func (a *App) HasSessionDialog() bool {
	return a.SessionList.Rename != nil || a.SessionList.ConfirmDelete != nil
}
func (a *App) HasProjectDialog() bool {
	return a.Workspace.ProjectFoldersModal != "" || a.Workspace.ProjectRemoveConfirm != nil || a.Workspace.ProjectCreate != nil
}
func (a *App) CurrentView() *SessionView {
	if a.CurrentID == "" {
		return a.Draft
	}
	return a.Views[a.CurrentID]
}
func (a *App) IsRunning(sessionID string) bool {
	view := a.Views[sessionID]
	return view != nil && view.Cancel != nil
}

// FindSession 按会话 ID 只读查询摘要副本，与集合变更入口共用定位逻辑且不暴露底层切片元素地址。
func (a *App) FindSession(id string) (session.Summary, bool) {
	idx := a.sessionIndexByID(id)
	if idx < 0 {
		return session.Summary{}, false
	}
	return a.Sessions[idx], true
}

// SessionActivity 返回会话的完成/失败角标状态。
func (a *App) SessionActivity(id string) SessionActivity {
	if a.SessionList.Activity == nil {
		return ActivityNone
	}
	return a.SessionList.Activity[id]
}

// FindProject 按 ID 查找项目配置及下标。
func (a *App) FindProject(id string) (*project.Project, int) {
	if id == "" {
		return nil, -1
	}
	for i := range a.Projects {
		if a.Projects[i].ID == id {
			return &a.Projects[i], i
		}
	}
	return nil, -1
}

// FindProjectByPath 按归一化主目录路径查找项目配置及下标。
func (a *App) FindProjectByPath(dir string) (*project.Project, int) {
	clean := filepath.Clean(dir)
	for i := range a.Projects {
		if filepath.Clean(a.Projects[i].Path) == clean {
			return &a.Projects[i], i
		}
	}
	return nil, -1
}

// ProjectForSession 返回指定会话（空 ID 表示欢迎页草稿）关联的项目。
func (a *App) ProjectForSession(sessionID string) *project.Project {
	if sessionID != "" {
		if s, ok := a.FindSession(sessionID); ok {
			if p, _ := a.FindProject(s.ProjectID); p != nil {
				return p
			}
			if s.CWD != "" {
				if p, _ := a.FindProjectByPath(s.CWD); p != nil {
					return p
				}
			}
			return nil
		}
	}
	if a.Prefs.SelectedProjectID != "" {
		if p, _ := a.FindProject(a.Prefs.SelectedProjectID); p != nil {
			return p
		}
	}
	return nil
}

// CurrentProject 返回当前会话或新对话关联的项目。
func (a *App) CurrentProject() *project.Project { return a.ProjectForSession(a.CurrentID) }

// SessionCWD 返回指定会话所属的工作目录。
func (a *App) SessionCWD(sessionID string) string {
	if sessionID != "" {
		if s, ok := a.FindSession(sessionID); ok {
			if s.CWD != "" {
				return s.CWD
			}
			if p, _ := a.FindProject(s.ProjectID); p != nil {
				return p.Path
			}
			return ""
		}
	}
	if p := a.ProjectForSession(sessionID); p != nil {
		return p.Path
	}
	return ""
}
func (a *App) CurrentSessionCWD() string { return a.SessionCWD(a.CurrentID) }
func (a *App) OpenPluginMarket() {
	if a != nil {
		a.AgentRuntime.SidebarNav.OpenExtensions(&a.AgentRuntime.ExtensionsHub, stateext.TabPlugins)
	}
}

const (
	SectionKeyPinned, SectionKeyRecent, SectionKeyProjects = "§pinned", "§recent", "§projects"
	ProjectKeyPrefix, SidebarDragThreshold                 = "proj:", float32(4)
)

// StoragePurgeConfirmState 保存存储按时间清理确认弹窗的冻结范围与异步数量预览状态。
type StoragePurgeConfirmState struct {
	Days         int
	Start, End   string
	CutoffMs     int64
	StartMs      int64
	EndMs        int64
	Loading      bool
	PreviewReady bool
	RootCount    int
	ChildCount   int
	PreviewErr   string
}

// MarkPendingDoneNotify 标记指定会话的完成桌面通知正等待活跃后台任务全部结束。
func (a *App) MarkPendingDoneNotify(sessionID string) {
	if a == nil || sessionID == "" {
		return
	}
	if a.HostRuntime.pendingDoneNotify == nil {
		a.HostRuntime.pendingDoneNotify = map[string]bool{}
	}
	a.HostRuntime.pendingDoneNotify[sessionID] = true
}

// ClearPendingDoneNotify 清理指定会话的待补发完成通知标记（新回合启动或已即时通知时调用）。
func (a *App) ClearPendingDoneNotify(sessionID string) {
	if a == nil || sessionID == "" || a.HostRuntime.pendingDoneNotify == nil {
		return
	}
	delete(a.HostRuntime.pendingDoneNotify, sessionID)
}

// TryFlushPendingDoneNotify 在活跃后台任务全部收束且无待唤醒跟进轮时，补发此前暂扣的完成桌面通知。
func (a *App) TryFlushPendingDoneNotify(sessionID, title, body string) bool {
	if a == nil || sessionID == "" || !a.HostRuntime.pendingDoneNotify[sessionID] {
		return false
	}
	if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.BgJobs != nil && a.RT.Ext.BgJobs.PendingCount(sessionID) > 0 {
		return false
	}
	if v := a.Views[sessionID]; v != nil && v.Cancel != nil {
		delete(a.HostRuntime.pendingDoneNotify, sessionID)
		return false
	}
	if a.RT != nil && a.RT.Agent != nil && a.RT.Agent.DeliveryBus().PendingBackgroundNoticeCount(sessionID) > 0 {
		return false
	}
	delete(a.HostRuntime.pendingDoneNotify, sessionID)
	if !a.Prefs.NotificationsEnabled() || a.Host.NotifyDesktop == nil {
		return false
	}
	targetID, ok := a.ResolveDesktopNotifySessionID(sessionID)
	if !ok {
		return false
	}
	a.Host.NotifyDesktop(targetID, title, body)
	return true
}

// WorkspaceCacheEntryFor 返回指定工作目录在 WorkspaceCache 中的唯一条目，不存在时按需初始化。
func (a *App) WorkspaceCacheEntryFor(cwd string) *WorkspaceCacheEntry {
	cwd = strings.TrimSpace(cwd)
	if a == nil || cwd == "" {
		return nil
	}
	if a.Workspace.WorkspaceCache == nil {
		a.Workspace.WorkspaceCache = map[string]*WorkspaceCacheEntry{}
	}
	e, ok := a.Workspace.WorkspaceCache[cwd]
	if !ok || e == nil {
		e = &WorkspaceCacheEntry{}
		a.Workspace.WorkspaceCache[cwd] = e
	}
	return e
}

func (a *App) workspaceCacheEntryIfPresent(cwd string) *WorkspaceCacheEntry {
	cwd = strings.TrimSpace(cwd)
	if a == nil || cwd == "" || a.Workspace.WorkspaceCache == nil {
		return nil
	}
	return a.Workspace.WorkspaceCache[cwd]
}

// GitStatusFor 从唯一缓存读取指定目录当前有效的 Git 状态快照。
func (a *App) GitStatusFor(cwd string) (gitutil.Status, bool) {
	if e := a.workspaceCacheEntryIfPresent(cwd); e != nil && e.HasGit {
		return e.GitStatus, true
	}
	return gitutil.Status{}, false
}

// GitStatusBusyFor 报告指定工作目录当前是否有在途的 Git 状态刷新。
func (a *App) GitStatusBusyFor(cwd string) bool {
	e := a.workspaceCacheEntryIfPresent(cwd)
	return e != nil && e.GitStatusBusy
}

// BranchLoadingFor 报告指定工作目录当前是否有在途的 Git 分支列表加载。
func (a *App) BranchLoadingFor(cwd string) bool {
	e := a.workspaceCacheEntryIfPresent(cwd)
	return e != nil && e.BranchLoading
}

// BeginGitStatusProbe 为指定工作目录递增 Git 状态探测代际号，并按需置位在途忙碌标记。
func (a *App) BeginGitStatusProbe(cwd string, markBusy bool) int {
	e := a.WorkspaceCacheEntryFor(cwd)
	if e == nil {
		return 0
	}
	if markBusy {
		e.GitStatusBusy = true
	}
	e.GitStatusGen++
	return e.GitStatusGen
}

// AbandonGitStatusProbe 在异步 Git 探测提前中止或失败时按代际清除在途忙碌标记，返回是否实际清除了忙碌态。
func (a *App) AbandonGitStatusProbe(cwd string, gen int) bool {
	if gen <= 0 {
		return false
	}
	e := a.workspaceCacheEntryIfPresent(cwd)
	if e == nil || e.GitStatusGen != gen {
		return false
	}
	wasBusy := e.GitStatusBusy
	e.GitStatusBusy = false
	return wasBusy
}

// CommitGitStatus 按目录代际校验并提交最新 Git 状态；若 gen 已过期则拒绝覆盖缓存。
func (a *App) CommitGitStatus(cwd string, gen int, st gitutil.Status) bool {
	e := a.WorkspaceCacheEntryFor(cwd)
	if e == nil {
		return false
	}
	// 先校验代际再写入，防止同目录重叠并发刷新中较早返回的旧快照倒灌覆盖较新结果。
	if e.GitStatusGen != gen {
		return false
	}
	e.GitStatusBusy = false
	e.GitStatus = st
	e.HasGit = true
	return true
}

// SetGitStatusSnapshot 写入来自 Git 面板等新鲜探测的快照，并递增代际号使更早的异步刷新自动失效。
func (a *App) SetGitStatusSnapshot(cwd string, st gitutil.Status) {
	e := a.WorkspaceCacheEntryFor(cwd)
	if e == nil {
		return
	}
	e.GitStatusGen++
	e.GitStatusBusy = false
	e.GitStatus = st
	e.HasGit = true
}

// InvalidateGitStatus 在刷新报错且无错误原因时清空有效标记并归零 GitStatus，杜绝下游误读过期 IsRepo。
func (a *App) InvalidateGitStatus(cwd string, gen int) bool {
	e := a.WorkspaceCacheEntryFor(cwd)
	if e == nil {
		return false
	}
	if e.GitStatusGen != gen {
		return false
	}
	e.GitStatusBusy = false
	e.HasGit = false
	e.GitStatus = gitutil.Status{}
	return true
}

// BranchesFor 从唯一缓存读取指定目录最近加载的 Git 分支列表。
func (a *App) BranchesFor(cwd string) (gitutil.BranchList, bool) {
	if e := a.workspaceCacheEntryIfPresent(cwd); e != nil && e.HasBranch {
		return e.Branches, true
	}
	return gitutil.BranchList{}, false
}

// ProjectCfgFor 从唯一缓存读取指定目录已加载的项目级安全配置。
func (a *App) ProjectCfgFor(cwd string) (project.ProjectConfig, bool) {
	if e := a.workspaceCacheEntryIfPresent(cwd); e != nil && e.HasCfg {
		return e.ProjectCfg, true
	}
	return project.ProjectConfig{}, false
}
