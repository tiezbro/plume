// entry.go 定义 projects 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package projects

import (
	"time"

	"github.com/egoist/mygo/ui"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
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
	DiscardDraft                      func() bool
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
	app  *state.App
	host *Host
}

func newView(a *state.App, h *Host) *view {
	return &view{app: a, host: h.orEmpty()}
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
		_ = v.app.Signals.Watch(kit.DomainSidebar)
		return !sidebarsess.IsSectionCollapsed(v.app, secKey)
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
