// projects_ui.go 管理项目列表查找、重排、排序偏好与项目创建/持久化逻辑。
package projects

import (
	"path/filepath"
	"slices"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

// projects_ui.go 承载项目（Project）与多源目录的前端状态、落盘、侧栏菜单、管理弹窗、
// 输入框上方项目/分支工作区条，以及 `.plume/config.json` 权限收紧提示。

// currentScope 组装当前工作区读写边界（主目录 + 项目额外源目录 + 受保护的 ~/.plume-mygo）。
func (a *view) currentScope() workspace.Scope {
	return a.scopeForSession(a.app.CurrentID)
}

// scopeForSession 按指定会话组装工作区读写边界。
func (a *view) scopeForSession(sessionID string) workspace.Scope {
	cwd := a.app.SessionCWD(sessionID)
	var extra []string
	p := a.app.ProjectForSession(sessionID)
	if p != nil {
		extra = p.ExtraFolders()
	}
	isChatWS := p == nil && cwd != "" && a.app.IsChatWorkspacePath(cwd)
	chatRoot := ""
	if isChatWS {
		chatRoot = a.app.ChatWorkspaceRoot()
	}
	return workspace.Scope{
		CWD:               cwd,
		ExtraRoots:        extra,
		DataDir:           a.app.DataDir,
		ChatWorkspace:     isChatWS,
		ChatWorkspaceRoot: chatRoot,
	}
}

// effectivePermission 返回结合当前项目 `.plume/config.json` 收紧规则后的实际权限档位。
func (a *view) effectivePermission() (mode agent.PermissionMode, tightened bool, warnings []string) {
	global := a.app.Prefs.ResolvedPermissionMode()
	cwd := a.app.CurrentSessionCWD()
	if cwd == "" || a.app.Workspace.ProjectCfgCWD != cwd || !a.app.Workspace.ProjectCfgLoaded {
		return global, false, nil
	}
	eff, tight := project.EffectivePermission(string(global), a.app.Workspace.ProjectCfg.PermissionMode)
	return agent.NormalizePermissionMode(agent.PermissionMode(eff)), tight, a.app.Workspace.ProjectCfg.Warnings
}

func cloneProjects(list []project.Project) []project.Project {
	out := make([]project.Project, len(list))
	for i, p := range list {
		cp := p
		if len(p.Folders) > 0 {
			cp.Folders = append([]string(nil), p.Folders...)
		}
		if len(p.SessionOrder) > 0 {
			cp.SessionOrder = append([]string(nil), p.SessionOrder...)
		}
		out[i] = cp
	}
	return out
}

func (a *view) moveProject(from, to int) {
	projs := a.app.Projects
	if from < 0 || from >= len(projs) || to < 0 || to >= len(projs) || from == to {
		return
	}
	item := projs[from]
	rest := make([]project.Project, 0, len(projs)-1)
	rest = append(rest, projs[:from]...)
	rest = append(rest, projs[from+1:]...)
	next := make([]project.Project, 0, len(projs))
	next = append(next, rest[:to]...)
	next = append(next, item)
	next = append(next, rest[to:]...)
	a.app.Projects = next
	a.saveProjects()
	a.app.Signals.Notify(kit.DomainSidebar)
}

func (a *view) reorderProjectSession(projectID string, currentRootIDs []string, from, to int) {
	proj, idx := a.app.FindProject(projectID)
	if proj == nil || idx < 0 || from < 0 || from >= len(currentRootIDs) || to < 0 || to >= len(currentRootIDs) || from == to {
		return
	}
	order := append([]string(nil), currentRootIDs...)
	moved := order[from]
	order = append(order[:from], order[from+1:]...)
	next := make([]string, 0, len(currentRootIDs))
	next = append(next, order[:to]...)
	next = append(next, moved)
	next = append(next, order[to:]...)
	// 保留分页隐藏在后面的同项目顶层会话，避免拖拽前几条后把隐藏会话挤到手动排序最前面。
	if fullIDs := sidebarsess.SidebarGroups(a.app, a.host.Sessions).ProjectRootIDs[projectID]; len(fullIDs) > len(next) {
		seen := make(map[string]bool, len(next))
		for _, id := range next {
			seen[id] = true
		}
		for _, id := range fullIDs {
			if !seen[id] {
				next = append(next, id)
			}
		}
	}
	a.app.Projects[idx].SessionOrder = next
	a.app.Projects[idx].SortMode = "manual"
	a.saveProjects()
	a.app.Signals.Notify(kit.DomainSidebar)
}

func (a *view) setGlobalProjectSortMode(mode string) {
	switch mode {
	case "created", "manual", "updated":
	default:
		mode = "created"
	}
	a.app.Prefs.ProjectSortMode = mode
	a.app.SavePreferences()
	changedProj := false
	for i := range a.app.Projects {
		if a.app.Projects[i].SortMode != "" {
			a.app.Projects[i].SortMode = ""
			changedProj = true
		}
	}
	if changedProj {
		a.saveProjects()
	}
	a.app.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
}

func (a *view) setAllProjectsCollapsed(collapsed bool) {
	changed := false
	for _, proj := range a.app.Projects {
		secKey := state.ProjectKeyPrefix + proj.ID
		cur := sidebarsess.IsSectionCollapsed(a.app, secKey)
		if cur != collapsed {
			sidebarsess.ToggleSectionCollapsed(a.app, secKey)
			changed = true
		}
	}
	if !changed {
		a.app.SavePreferences()
	}
	a.app.Signals.Notify(kit.DomainSidebar)
}

func (a *view) saveProjects() {
	if a.app.RT == nil || a.app.RT.Data == nil || a.app.RT.Data.ProjectWriter == nil {
		return
	}
	rt := a.app.RT
	dataDir := a.app.DataDir
	snap := cloneProjects(a.app.Projects)
	rt.Data.ProjectWriter.Submit(func() {
		if err := project.Save(dataDir, snap); err != nil {
			msg := locales.ProjectSaveFailed(err.Error())
			rt.Dispatch(func() { a.app.PushToast(ui.Toast{Title: msg, Type: "error"}) })
		}
	})
}

// addProjectFromDialog 调系统目录选择框新增项目。
func (a *view) addProjectFromDialog() {
	dlg := a.app.Host.OpenDirDialog
	if dlg == nil {
		return
	}
	rt := a.app.RT
	go func() {
		paths, err := dlg(mygo.OpenDialogOptions{
			Title:     locales.ProjectChooseDirTitle(),
			Directory: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		dir := paths[0]
		rt.Dispatch(func() { a.addProjectPath(dir) })
	}()
}

// addProjectPath 把指定目录登记为项目；已存在则直接选中并提示。
func (a *view) addProjectPath(dir string) *project.Project {
	return a.createProject("", []string{dir})
}

// createProject 用主文件夹 folders[0] 和其余源文件夹登记一个项目，name 为空时取主文件夹名；
// 主文件夹已登记过则直接选中并提示。
func (a *view) createProject(name string, folders []string) *project.Project {
	created, err := project.New(folders[0], name)
	if err != nil {
		a.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
		return nil
	}
	for _, dir := range folders[1:] {
		if err := created.AddFolder(dir); err != nil {
			a.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
			return nil
		}
	}
	if existing, _ := a.app.FindProjectByPath(created.Path); existing != nil {
		a.app.SelectDraftProject(existing.ID)
		a.app.SavePreferences()
		a.onWorkspaceChanged()
		a.app.PushToast(ui.Toast{Title: locales.ProjectAlreadyExistsToast(existing.Name)})
		return existing
	}
	a.app.Projects = append(a.app.Projects, created)
	a.app.SelectDraftProject(created.ID)
	a.saveProjects()
	a.app.SavePreferences()
	a.onWorkspaceChanged()
	a.app.PushToast(ui.Toast{Title: locales.ProjectAddedToast(created.Name), Type: "success"})
	a.app.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays)
	return &a.app.Projects[len(a.app.Projects)-1]
}

// openProjectCreateDialog 打开「创建项目」对话框（对齐旧 Plume ProjectList.tsx 的 setCreating(true)）。
func (a *view) openProjectCreateDialog() {
	a.app.MainWindow().CloseTransientPopovers()
	a.app.Workspace.ProjectCreate = &state.ProjectCreateState{}
	a.app.Signals.Notify(kit.DomainOverlays)
}

// pickProjectCreateFolder 调系统目录选择框，把选中的目录追加进草稿（已在列表里的不重复加）。
func (a *view) pickProjectCreateFolder() {
	dlg := a.app.Host.OpenDirDialog
	if dlg == nil || a.app.RT == nil || !a.app.RT.HasDispatch() {
		return
	}
	st := a.app.Workspace.ProjectCreate
	update := a.app.RT.Dispatch
	go func() {
		paths, err := dlg(mygo.OpenDialogOptions{
			Title:     locales.ProjectCreateAddFolderTitle(),
			Directory: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		picked := filepath.Clean(paths[0])
		update(func() {
			if a.app.Workspace.ProjectCreate != st || slices.Contains(st.Folders, picked) {
				return
			}
			st.Folders = append(st.Folders, picked)
			a.app.Signals.Notify(kit.DomainOverlays)
		})
	}()
}

func (a *view) submitProjectCreate() {
	st := a.app.Workspace.ProjectCreate
	if st == nil || len(st.Folders) == 0 {
		return
	}
	if created := a.createProject(st.Name, st.Folders); created != nil {
		a.app.Workspace.ProjectCreate = nil
		a.app.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
		// 创建完成后直接基于新项目进入新对话，避免停留在旧会话里只切了草稿项目。
		a.newChatInProject(created.ID)
	}
}

func (a *view) selectWorkspaceProjectFromPickerFor(win *state.WindowScope, projectID string) {
	if win == nil {
		win = a.app.CurrentWindow()
	}
	fromPopout := win != nil && (win.Popout || win.AnchorPane().IsPopout())
	a.closeProjectPickerFor(win)
	a.selectWorkspaceProject(projectID)
	if fromPopout {
		if a.app.RT != nil && a.app.RT.HasDispatch() {
			a.app.RT.Dispatch(func() {})
		}
		if a.app.Host.FocusMainWindow != nil {
			a.app.Host.FocusMainWindow()
		}
	}
}

func (a *view) openProjectPickerFor(cp *state.ChatPane) {
	win := a.app.WindowForPane(cp)
	win.CloseTransientPopovers()
	a.app.Workspace.ProjectPickerOpen = true
	a.app.Workspace.ProjectPickerWindowID = win.WindowID
	a.app.Workspace.ProjectPickerQuery = ""
	kit.EnsureScroll(&a.app.Workspace.ProjectPickerScroll).ScrollTo(0, 0)
	win.SetAnchorPane(cp)
	a.app.Signals.Notify(kit.DomainOverlays)
}

func (a *view) closeProjectPickerFor(win *state.WindowScope) {
	if !a.app.Workspace.ProjectPickerOpen {
		return
	}
	a.app.Workspace.ProjectPickerOpen = false
	a.app.Workspace.ProjectPickerWindowID = ""
	a.app.Workspace.ProjectPickerQuery = ""
	a.app.Workspace.ProjectSearchHandle = ui.Element{}
	if win == nil {
		win = a.app.CurrentWindow()
	}
	win.ClearAnchorPane()
	a.app.Signals.Notify(kit.DomainOverlays)
}

func (a *view) openBranchMenuFor(cp *state.ChatPane, cwd string) {
	win := a.app.WindowForPane(cp)
	win.CloseTransientPopovers()
	a.app.Workspace.BranchMenuOpen = true
	a.app.Workspace.BranchMenuWindowID = win.WindowID
	a.app.Workspace.BranchMenuQuery = ""
	kit.EnsureScroll(&a.app.Workspace.BranchMenuScroll).ScrollTo(0, 0)
	win.SetAnchorPane(cp)
	a.loadBranchesFor(cwd)
	a.app.Signals.Notify(kit.DomainOverlays)
}

func (a *view) closeBranchMenuFor(win *state.WindowScope) {
	if !a.app.Workspace.BranchMenuOpen {
		return
	}
	a.app.Workspace.BranchMenuOpen = false
	a.app.Workspace.BranchMenuWindowID = ""
	a.app.Workspace.BranchMenuQuery = ""
	a.app.Workspace.BranchSearchHandle = ui.Element{}
	if win == nil {
		win = a.app.CurrentWindow()
	}
	win.ClearAnchorPane()
	a.app.Signals.Notify(kit.DomainOverlays)
}

func (a *view) openProjectMenuAtAnchor(projectID string) {
	a.app.MainWindow().CloseTransientPopovers()
	a.app.Workspace.ProjectMenu = &state.ProjectMenuState{ProjectID: projectID}
	a.app.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
}

func (a *view) openProjectMenuAtPoint(projectID string, pt ui.Point) {
	a.app.MainWindow().CloseTransientPopovers()
	a.app.Workspace.ProjectMenu = &state.ProjectMenuState{ProjectID: projectID, FromPoint: true, Point: pt}
	a.app.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
}
