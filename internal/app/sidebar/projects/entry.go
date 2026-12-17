// entry.go 定义 projects 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package projects

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/gitutil"
	wt "plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/core/workspace/project"
	"plume/internal/ui/atoms/display"
)

// Host 定义侧栏项目分组与工作区条所需的最小跨大域回调契约。
type Host struct {
	Sessions *sidebarsess.Host
	Worktree *wt.Coordinator

	BuildSessionTreeNodes             func(keyPrefix, projectID string, nodes []state.SessionTreeNode, rootIDs []string, draggable bool, now time.Time)
	BuildWorktreeComposerBar          func(sessionID, paneID, windowID string)
	SessionHasWorktree                func(sessionID string) bool
	WorktreePickForProject            func(projectID string) bool
	SetWorktreePickForProject         func(projectID string, on bool)
	DisposeSessionView                func(view *state.SessionView)
	InvalidateAutocompleteCaches      func()
	IsPluginEnabled                   func(pluginID string) bool
	NotifyPopoutWindows               func()
	OpenFilesPanelFor                 func(cwd string, extra []string)
	OpenGitPanel                      func(cwd string)
	OpenSession                       func(sessionID string)
	ReloadSessions                    func()
	ShowSession                       func(sessionID string)
	SyncOpenPanelsWorkspace           func(force bool)
	SyncSessionModelAndEffortOnSwitch func()
	OnWorkspaceMutated                func(cwd string, paths ...string)

	moves map[string]*sessionMove
}

// 连续移动共享最后一次确认的归属。过期回包只能更新回滚基准，不能发布界面。
type sessionMove struct {
	generation     uint64
	projectID, cwd string
}

// ClearMutationGens 清理已删除会话在项目宿主中的移动代际记录，拦截删后迟到的移项回包。
func ClearMutationGens(h *Host, ids []string) {
	if h == nil || len(h.moves) == 0 {
		return
	}
	for _, id := range ids {
		delete(h.moves, id)
	}
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

type view struct {
	rt               *state.Runtime
	signals          *kit.UISignals
	prefs            *state.Preferences
	sessionWindows   func() map[string]*state.SessionPopoutWindow
	workspace        *state.WorkspaceUIState
	sessionList      *state.SessionListState
	composer         *state.ComposerUIState
	agentRuntime     *state.AgentRuntimeState
	hostBridge       *state.HostBridgeState
	mainWin          *state.WindowScope
	projects         *[]project.Project
	sessions         func() []session.Summary
	discardDraftView func(func(*state.SessionView)) bool
	host             *Host

	currentID                func() string
	dataDir                  func() string
	activePane               func() *state.ChatPane
	chatWorkspaceRoot        func() string
	currentSessionCWD        func() string
	currentWindow            func() *state.WindowScope
	dismissSidebarHoverCard  func()
	findProject              func(string) (*project.Project, int)
	findProjectByPath        func(string) (*project.Project, int)
	findSession              func(string) (session.Summary, bool)
	globalProjectSnapshot    func() project.GlobalSnapshot
	isChatWorkspacePath      func(string) bool
	patchSummary             func(string, func(*session.Summary)) bool
	projectForSession        func(string) *project.Project
	pushToast                func(ui.Toast)
	reduceMotion             func() bool
	resetDraftModelSelection func()
	savePreferences          func()
	selectDraftProject       func(string)
	sessionCWD               func(string) string
	visiblePanes             func() []*state.ChatPane
	windowForPane            func(*state.ChatPane) *state.WindowScope
	workspaceCacheEntryFor   func(string) *state.WorkspaceCacheEntry

	sessionMenuItem                func(string, *ui.SVG, string, bool, float32, func())
	hasRunningSessionOrSubsessions func(string) bool
	sidebarGroups                  func() *state.SidebarGroupsCache
	isSectionCollapsed             func(string) bool
	toggleSectionCollapsed         func(string)
	setSessionArchived             func(string, bool)
	pressSidebarHoverCard          func(state.SidebarHoverCardKind, string, bool, ui.Point)
	isSidebarDragging              func() bool
	trackSidebarHoverCard          func(state.SidebarHoverCardKind, string, ui.Rect)
	leaveSidebarHoverCard          func(state.SidebarHoverCardKind, string)
	moveSidebarHoverCard           func(state.SidebarHoverCardKind, string, ui.Rect, ui.Point)
	buildGroupActivity             func([]session.Summary, int, s.Color)
}

func newView(a *state.App, h *Host) *view {
	host := h.orEmpty()
	if a == nil {
		return &view{host: host}
	}
	return &view{
		rt:                       a.RT,
		signals:                  &a.Signals,
		prefs:                    &a.Prefs,
		sessionWindows:           func() map[string]*state.SessionPopoutWindow { return a.SessionWindows },
		workspace:                &a.Workspace,
		sessionList:              &a.SessionList,
		composer:                 &a.Composer,
		agentRuntime:             &a.AgentRuntime,
		hostBridge:               &a.Host,
		mainWin:                  a.MainWindow(),
		projects:                 &a.Projects,
		sessions:                 func() []session.Summary { return a.Sessions },
		discardDraftView:         a.DiscardDraftView,
		host:                     host,
		currentID:                func() string { return a.CurrentID },
		dataDir:                  func() string { return a.DataDir },
		activePane:               a.ActivePane,
		chatWorkspaceRoot:        a.ChatWorkspaceRoot,
		currentSessionCWD:        a.CurrentSessionCWD,
		currentWindow:            a.CurrentWindow,
		dismissSidebarHoverCard:  a.DismissSidebarHoverCard,
		findProject:              a.FindProject,
		findProjectByPath:        a.FindProjectByPath,
		findSession:              a.FindSession,
		globalProjectSnapshot:    a.GlobalProjectSnapshot,
		isChatWorkspacePath:      a.IsChatWorkspacePath,
		patchSummary:             a.PatchSessionSummary,
		projectForSession:        a.ProjectForSession,
		pushToast:                a.PushToast,
		reduceMotion:             a.ReduceMotion,
		resetDraftModelSelection: a.ResetDraftModelSelection,
		savePreferences:          a.SavePreferences,
		selectDraftProject:       a.SelectDraftProject,
		sessionCWD:               a.SessionCWD,
		visiblePanes:             a.VisiblePanes,
		windowForPane:            a.WindowForPane,
		workspaceCacheEntryFor:   a.WorkspaceCacheEntryFor,
		sessionMenuItem: func(key string, icon *ui.SVG, label string, danger bool, arg0 float32, onClick func()) {
			sidebarsess.SessionMenuItem(a, key, icon, label, danger, arg0, onClick)
		},
		hasRunningSessionOrSubsessions: func(id string) bool { return sidebarsess.HasRunningSessionOrSubsessions(a, id) },
		sidebarGroups:                  func() *state.SidebarGroupsCache { return sidebarsess.SidebarGroups(a, host.Sessions) },
		isSectionCollapsed:             func(key string) bool { return sidebarsess.IsSectionCollapsed(a, key) },
		toggleSectionCollapsed:         func(key string) { sidebarsess.ToggleSectionCollapsed(a, key) },
		setSessionArchived:             func(id string, archived bool) { sidebarsess.SetSessionArchived(a, host.Sessions, id, archived) },
		pressSidebarHoverCard: func(kind state.SidebarHoverCardKind, id string, hasPt bool, pt ui.Point) {
			sidebarsess.PressSidebarHoverCard(a, host.Sessions, kind, id, hasPt, pt)
		},
		isSidebarDragging: func() bool { return sidebarsess.IsSidebarDragging(a) },
		trackSidebarHoverCard: func(kind state.SidebarHoverCardKind, id string, rect ui.Rect) {
			sidebarsess.TrackSidebarHoverCard(a, host.Sessions, kind, id, rect)
		},
		leaveSidebarHoverCard: func(kind state.SidebarHoverCardKind, id string) {
			sidebarsess.LeaveSidebarHoverCard(a, host.Sessions, kind, id)
		},
		moveSidebarHoverCard: func(kind state.SidebarHoverCardKind, id string, rect ui.Rect, pt ui.Point) {
			sidebarsess.MoveSidebarHoverCard(a, host.Sessions, kind, id, rect, pt)
		},
		buildGroupActivity: func(list []session.Summary, count int, col s.Color) {
			sidebarsess.BuildGroupActivity(a, host.Sessions, list, count, col)
		},
	}
}

func AddFolderToProject(a *state.App, h *Host, projectID, dir string) {
	newView(a, h).addFolderToProject(projectID, dir)
}

func AddProjectFromDialog(a *state.App, h *Host) {
	newView(a, h).addProjectFromDialog()
}

func AddProjectPath(a *state.App, h *Host, dir string) *project.Project {
	return newView(a, h).addProjectPath(dir)
}

func ArchiveProjectSessions(a *state.App, h *Host, projectID string) {
	newView(a, h).archiveProjectSessions(projectID)
}

// BuildBranchMenuPopover 在主窗口挂载 Git 分支切换弹出菜单。
func BuildBranchMenuPopover(a *state.App, h *Host) {
	BuildBranchMenuPopoverFor(a, h, a.MainWindow())
}

// BuildBranchMenuPopoverFor 在指定窗口作用域挂载 Git 分支切换弹出菜单。
func BuildBranchMenuPopoverFor(a *state.App, h *Host, win *state.WindowScope) {
	newView(a, h).buildBranchMenuPopover(win)
}

func BuildComposerWorkspaceBar(a *state.App, h *Host) {
	var rp *state.ChatPane
	if win := a.CurrentWindow(); win != nil {
		rp = win.RenderPane
	}
	newView(a, h).buildComposerWorkspaceBarFor(rp)
}

// BuildComposerWorkspaceBarFor 为指定 ChatPane 渲染会话隔离的工作区项目与 Git 状态条。
func BuildComposerWorkspaceBarFor(a *state.App, h *Host, cp *state.ChatPane) {
	newView(a, h).buildComposerWorkspaceBarFor(cp)
}

// GitStatusForCWD 按目标工作目录读取 WorkspaceCache 隔离的 Git 状态快照（不覆盖激活窗格状态）。
func GitStatusForCWD(a *state.App, cwd string) *gitutil.Status {
	return newView(a, nil).gitStatusForCWD(cwd)
}

// EnsureWorkspaceGitStatusFor 按目标工作目录懒加载 Git 状态到 WorkspaceCache[cwd]，避免双分屏不同项目互相覆写。
func EnsureWorkspaceGitStatusFor(a *state.App, cwd string) {
	newView(a, nil).ensureWorkspaceGitStatusFor(cwd)
}

// EnsureWorkspaceConfigFor 按目标工作目录懒加载项目配置到 WorkspaceCache[cwd]，避免双分屏不同项目互相覆写。
func EnsureWorkspaceConfigFor(a *state.App, h *Host, cwd string) {
	newView(a, h).ensureWorkspaceConfigFor(cwd)
}

func BuildProjectCreateDialog(a *state.App, h *Host) {
	newView(a, h).buildProjectCreateDialog()
}

func BuildProjectFoldersDialog(a *state.App, h *Host) {
	newView(a, h).buildProjectFoldersDialog()
}

func BuildProjectMenu(a *state.App, h *Host) {
	newView(a, h).buildProjectMenu()
}

// BuildProjectPickerPopover 在主窗口挂载工作区项目选择弹出菜单。
func BuildProjectPickerPopover(a *state.App, h *Host) {
	BuildProjectPickerPopoverFor(a, h, a.MainWindow())
}

// BuildProjectPickerPopoverFor 在指定窗口作用域挂载工作区项目选择弹出菜单。
func BuildProjectPickerPopoverFor(a *state.App, h *Host, win *state.WindowScope) {
	newView(a, h).buildProjectPickerPopover(win)
}

// ToggleProjectPickerFor 切换打开或关闭目标窗格的项目选择器浮层（供顶栏项目面包屑与工作区条共用）。
func ToggleProjectPickerFor(a *state.App, cp *state.ChatPane) {
	v := newView(a, nil)
	win := a.WindowForPane(cp)
	pickerOpen := a.Workspace.ProjectPickerOpen && win != nil &&
		((win.AnchorPaneID == "" && !win.Popout) || cp == nil || win.AnchorPaneID == cp.ID)
	if pickerOpen {
		v.closeProjectPickerFor(win)
		return
	}
	v.openProjectPickerFor(cp)
}

func BuildProjectRemoveDialog(a *state.App, h *Host) {
	newView(a, h).buildProjectRemoveDialog()
}

func BuildSidebarCarriedPill(a *state.App) {
	newView(a, nil).buildSidebarCarriedPill()
}

// ProjectStickyHooks 衔接侧栏两级透明吸顶槽：列表流内登记项目头、容器与展开/后续状态，并在被二级吸顶槽接管时让位隐藏。
type ProjectStickyHooks struct {
	Register   func(projID string, headEl, wrapEl ui.Element, height float32, isOpen func() bool, hasNext bool)
	IsCaptured func(projID string) bool
}

func BuildSidebarProjectGroup(
	a *state.App,
	h *Host,
	keyPrefix string,
	projIdx int,
	proj project.Project,
	sessions []session.Summary,
	nodes []state.SessionTreeNode,
	rootIDs []string,
	now time.Time,
	sticky ProjectStickyHooks,
) {
	newView(a, h).buildSidebarProjectGroup(
		keyPrefix, projIdx, proj, sessions, nodes, rootIDs, now, sticky,
	)
}

// BuildSidebarProjectStickyHeader 在侧栏顶层独立透明吸顶槽内渲染当前吸顶项目头，完整复用点击/悬停/新建/菜单交互。
func BuildSidebarProjectStickyHeader(a *state.App, h *Host, keyPrefix string, proj project.Project, sessions []session.Summary, onToggle func()) {
	v := newView(a, h)
	secKey := state.ProjectKeyPrefix + proj.ID
	open := func() bool {
		_ = v.signals.Watch(kit.DomainSidebar)
		return !v.isSectionCollapsed(secKey)
	}
	v.buildProjectHeaderShell(keyPrefix+"sticky-proj-"+proj.ID, secKey, -1, proj, sessions, open, false, onToggle)
}

func CreateProject(a *state.App, h *Host, name string, folders []string) *project.Project {
	return newView(a, h).createProject(name, folders)
}

func CurrentScope(a *state.App) workspace.Scope {
	return newView(a, nil).currentScope()
}

func EffectivePermission(a *state.App) (mode agent.PermissionMode, tightened bool, warnings []string) {
	return newView(a, nil).effectivePermission()
}

func MoveProject(a *state.App, from, to int) {
	newView(a, nil).moveProject(from, to)
}

func MoveSessionToProject(a *state.App, h *Host, sessionID, projectID string) {
	newView(a, h).moveSessionToProject(sessionID, projectID)
}

// PromoteChatWorkspace 打开目录选择器将散聊临时工作区一键升级为正式项目。
func PromoteChatWorkspace(a *state.App, h *Host, sessionID, chatDir string) {
	newView(a, h).promoteChatWorkspaceDialog(sessionID, chatDir)
}

// PromoteChatWorkspaceToDir 将散聊临时工作区同步迁移并升级为指定目录的正式项目。
func PromoteChatWorkspaceToDir(a *state.App, h *Host, sessionID, chatDir, targetDir string) (*project.Project, int, error) {
	return newView(a, h).promoteChatWorkspaceToDir(sessionID, chatDir, targetDir)
}

func NewChatInProject(a *state.App, h *Host, projectID string) {
	newView(a, h).newChatInProject(projectID)
}

func OnWorkspaceChanged(a *state.App, h *Host) {
	newView(a, h).onWorkspaceChanged()
}

// LoadBranchesFor 异步加载指定工作区目录的 Git 分支列表并缓存。
func LoadBranchesFor(a *state.App, h *Host, cwd string) {
	newView(a, h).loadBranchesFor(cwd)
}

// SwitchGitBranch 将指定工作区切换到目标 Git 分支并刷新界面状态。
func SwitchGitBranch(a *state.App, h *Host, cwd, target string) {
	newView(a, h).switchGitBranch(cwd, target)
}

// CreateAndSwitchGitBranch 在指定工作区新建并切换到目标 Git 分支。
func CreateAndSwitchGitBranch(a *state.App, h *Host, cwd, target string) {
	newView(a, h).createAndSwitchGitBranch(cwd, target)
}

func OpenProjectCreateDialog(a *state.App) {
	newView(a, nil).openProjectCreateDialog()
}

func RefreshGitStatusFor(a *state.App, cwd string, force bool) {
	newView(a, nil).refreshGitStatusFor(cwd, force)
}

func RefreshProjectConfigFor(a *state.App, h *Host, cwd string) {
	newView(a, h).refreshProjectConfigFor(cwd)
}

// EffectiveProjectConfigFor 返回指定工作区目录的有效项目级配置覆写快照。
func EffectiveProjectConfigFor(a *state.App, cwd string) project.ProjectConfig {
	return newView(a, nil).effectiveProjectConfigFor(cwd)
}

func RemoveProject(a *state.App, h *Host, projectID string) {
	newView(a, h).removeProject(projectID)
}

func RenameProject(a *state.App, projectID, newName string) {
	newView(a, nil).renameProject(projectID, newName)
}

func ReorderProjectSession(a *state.App, h *Host, projectID string, currentRootIDs []string, from, to int) {
	newView(a, h).reorderProjectSession(projectID, currentRootIDs, from, to)
}

func SaveProjects(a *state.App) {
	newView(a, nil).saveProjects()
}

func ScopeForSession(a *state.App, sessionID string) workspace.Scope {
	return newView(a, nil).scopeForSession(sessionID)
}

func SelectWorkspaceProject(a *state.App, h *Host, projectID string) {
	newView(a, h).selectWorkspaceProject(projectID)
}

func SetAllProjectsCollapsed(a *state.App, collapsed bool) {
	newView(a, nil).setAllProjectsCollapsed(collapsed)
}

func SetGlobalProjectSortMode(a *state.App, mode string) {
	newView(a, nil).setGlobalProjectSortMode(mode)
}

// FormatGroupedInt 将非负整数按千分位格式化（委托给 internal/ui/atoms/display.FormatGroupedInt）。
func FormatGroupedInt(n int) string {
	if n < 0 {
		n = -n
	}
	return display.FormatGroupedInt(n)
}
