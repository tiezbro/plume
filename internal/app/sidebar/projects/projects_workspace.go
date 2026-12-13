// projects_workspace.go 管理项目多目录增删、会话归属变更、工作区切换与 Git/配置异步刷新。
package projects

import (
	"context"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

// addFolderToProjectFromDialog 给已有项目追加一个额外源目录。
func (a *view) addFolderToProjectFromDialog(projectID string) {
	dlg := a.Host.OpenDirDialog
	if dlg == nil {
		return
	}
	update := a.RT.Dispatch
	go func() {
		paths, err := dlg(mygo.OpenDialogOptions{
			Title:     locales.ProjectAddFolderDialogTitle(),
			Directory: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		dir := paths[0]
		update(func() { a.addFolderToProject(projectID, dir) })
	}()
}

func (a *view) addFolderToProject(projectID, dir string) {
	p, _ := a.FindProject(projectID)
	if p == nil {
		return
	}
	if err := p.AddFolder(dir); err != nil {
		a.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
		return
	}
	a.saveProjects()
	if a.host.SyncOpenPanelsWorkspace != nil {
		a.host.SyncOpenPanelsWorkspace(true)
	}
	a.PushToast(ui.Toast{Title: locales.ProjectFolderAddedToast(p.Name), Type: "success"})
	a.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays)
}

func (a *view) removeFolderFromProject(projectID, dir string) {
	p, _ := a.FindProject(projectID)
	if p == nil {
		return
	}
	if err := p.RemoveFolder(dir); err != nil {
		a.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
		return
	}
	a.saveProjects()
	a.onWorkspaceChanged()
	a.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
}

func (a *view) setPrimaryFolder(projectID, dir string) {
	p, _ := a.FindProject(projectID)
	if p == nil {
		return
	}
	if err := p.SetPrimary(dir); err != nil {
		a.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
		return
	}
	a.saveProjects()
	a.onWorkspaceChanged()
	a.PushToast(ui.Toast{Title: locales.ProjectPrimaryUpdatedToast(), Type: "success"})
	a.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
}

func (a *view) renameProject(projectID, newName string) {
	p, _ := a.FindProject(projectID)
	trimmed := strings.TrimSpace(newName)
	if p == nil || trimmed == "" || p.Name == trimmed {
		return
	}
	p.Name = trimmed
	a.saveProjects()
	a.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays)
}

func (a *view) removeProject(projectID string) {
	_, idx := a.FindProject(projectID)
	if idx < 0 {
		return
	}
	// 移除项目前先归档该项目下全部未归档聊天（静默，不与移除提示重复弹双 Toast）。
	a.archiveProjectSessionsSilent(projectID)
	name := a.Projects[idx].Name
	a.Projects = append(a.Projects[:idx], a.Projects[idx+1:]...)
	if a.Prefs.SelectedProjectID == projectID {
		a.SelectDraftProject("")
		a.SavePreferences()
	}
	if a.Workspace.ProjectFoldersModal == projectID {
		a.Workspace.ProjectFoldersModal = ""
	}
	a.saveProjects()
	a.onWorkspaceChanged()
	a.PushToast(ui.Toast{Title: locales.ProjectRemovedToast(name)})
	a.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays)
}

func (a *view) newChatInProject(projectID string) {
	if projectID != "" {
		secKey := state.ProjectKeyPrefix + projectID
		if sessions.IsSectionCollapsed(a.App, secKey) {
			sessions.ToggleSectionCollapsed(a.App, secKey)
		}
	}
	changed := a.Prefs.SelectedProjectID != projectID
	if changed {
		a.SelectDraftProject(projectID)
		a.SavePreferences()
	} else {
		a.ResetDraftModelSelection()
	}
	if changed && a.CurrentID == "" && a.Draft != nil {
		a.disposeDraft()
	}
	if a.host.OpenSession != nil {
		a.host.OpenSession("")
	}
	a.onWorkspaceChanged()
}

func (a *view) disposeDraft() {
	if a.host.DisposeSessionView != nil {
		a.host.DisposeSessionView(a.Draft)
	}
	a.Draft = nil
}

// selectWorkspaceProject 对齐旧 Plume ProjectPicker：只决定下一段新对话所属的项目，
// 不改动已有会话的归属（移动已有会话由会话菜单「移到项目」负责）。
func (a *view) selectWorkspaceProject(projectID string) {
	if a.Prefs.SelectedProjectID != projectID {
		a.SelectDraftProject(projectID)
		a.SavePreferences()
	} else {
		a.ResetDraftModelSelection()
	}
	if a.CurrentID != "" {
		a.disposeDraft()
		if a.host.OpenSession != nil {
			a.host.OpenSession("")
		}
		a.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays)
		return
	}
	if a.Draft != nil {
		a.disposeDraft()
		if a.host.ShowSession != nil {
			a.host.ShowSession("")
		}
	}
	a.onWorkspaceChanged()
}

func (a *view) moveSessionToProject(sessionID, projectID string) {
	if sessions.HasRunningSessionOrSubsessions(a.App, sessionID) {
		a.PushToast(ui.Toast{Title: locales.SessionMoveRunningDeniedToast(), Type: "error"})
		return
	}
	cwd := ""
	if p, _ := a.FindProject(projectID); p != nil {
		cwd = p.Path
	} else {
		projectID = ""
	}
	for i := range a.Sessions {
		if a.Sessions[i].ID == sessionID {
			a.Sessions[i].ProjectID = projectID
			// 移出项目（projectID == ""）时保留原工作目录，不清空 CWD。
			if projectID != "" && cwd != "" {
				a.Sessions[i].CWD = cwd
			}
			break
		}
	}
	if a.CurrentID == sessionID {
		a.onWorkspaceChanged()
	}
	a.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainChat, kit.DomainOverlays)
	if a.RT == nil || a.RT.Data == nil || a.RT.Data.Store == nil {
		return
	}
	store, update := a.RT.Data.Store, a.RT.Dispatch
	go func() {
		updated, err := store.MoveToProject(context.Background(), sessionID, projectID, cwd)
		update(func() {
			if err != nil {
				a.PushToast(ui.Toast{Title: locales.ProjectMoveSessionFailedToast(err.Error()), Type: "error"})
				if a.host.ReloadSessions != nil {
					a.host.ReloadSessions()
				}
				return
			}
			sessions.ReplaceSessionSummary(a.App, updated)
			a.Signals.Notify(kit.DomainChat, kit.DomainComposer, kit.DomainOverlays)
		})
	}()
}

func (a *view) archiveProjectSessionsSilent(projectID string) int {
	count := 0
	for _, s := range a.Sessions {
		if !s.Archived && s.ProjectID == projectID {
			sessions.SetSessionArchived(a.App, a.host.Sessions, s.ID, true)
			count++
		}
	}
	if count > 0 && a.Prefs.CollapseProjectOnArchive {
		secKey := state.ProjectKeyPrefix + projectID
		if !sessions.IsSectionCollapsed(a.App, secKey) {
			sessions.ToggleSectionCollapsed(a.App, secKey)
		}
	}
	return count
}

func (a *view) archiveProjectSessions(projectID string) {
	if count := a.archiveProjectSessionsSilent(projectID); count > 0 {
		a.PushToast(ui.Toast{Title: locales.ProjectArchivedSessionsToast(count), Type: "success"})
	}
}

// onWorkspaceChanged 在切换会话、切换项目或改项目目录后触发：刷新 Git 状态、项目配置和打开的文件/Git 面板。
func (a *view) onWorkspaceChanged() {
	cwd := a.CurrentSessionCWD()
	if cwd != a.Workspace.GitStatusPath {
		a.Workspace.BranchMenuOpen = false
		a.Workspace.BranchSwitching = false
	}
	a.Overlays.EnvCard.ResetForSession(a.CurrentID, cwd)
	if a.host.InvalidateAutocompleteCaches != nil {
		a.host.InvalidateAutocompleteCaches()
	}
	a.Composer.Md.ClearImages()
	a.Composer.BubbleMD.ClearImages()
	a.Composer.ThinkingMD.ClearImages()
	for _, cp := range a.VisiblePanes() {
		cp.Composer.Md.ClearImages()
		cp.Composer.BubbleMD.ClearImages()
		cp.Composer.ThinkingMD.ClearImages()
	}
	a.refreshGitStatusFor(cwd, false)
	a.refreshProjectConfigFor(cwd)
	if a.host.SyncOpenPanelsWorkspace != nil {
		a.host.SyncOpenPanelsWorkspace(false)
	}
	a.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays)
}

func (a *view) refreshGitStatusFor(cwd string, force bool) {
	if cwd == "" {
		a.Workspace.GitStatusPath = ""
		a.Workspace.GitStatus = nil
		a.Workspace.GitStatusBusy = false
		a.Workspace.GitStatusGen++
		return
	}
	if !force && a.Workspace.GitStatusPath == cwd && (a.Workspace.GitStatus != nil || a.Workspace.GitStatusBusy) {
		return
	}
	samePath := a.Workspace.GitStatusPath == cwd
	a.Workspace.GitStatusPath = cwd
	if !samePath {
		// 切回已查过的目录时先用最近一次快照顶上，后台静默刷新，避免分支与改动行数晚一帧弹出。
		if cached, ok := a.Workspace.GitStatusCache[cwd]; ok {
			cp := cached
			a.Workspace.GitStatus = &cp
		} else {
			a.Workspace.GitStatus = nil
		}
	}
	a.Workspace.GitStatusBusy = true
	a.Workspace.GitStatusGen++
	gen := a.Workspace.GitStatusGen
	update := a.RT.Dispatch
	go func() {
		st, err := gitutil.Inspect(context.Background(), cwd)
		update(func() {
			if err == nil {
				if a.Workspace.GitStatusCache == nil {
					a.Workspace.GitStatusCache = map[string]gitutil.Status{}
				}
				a.Workspace.GitStatusCache[cwd] = st
				if e := a.WorkspaceCacheEntryFor(cwd); e != nil {
					e.GitStatus, e.HasGit = st, true
				}
			} else if st.ErrReason != "" {
				if e := a.WorkspaceCacheEntryFor(cwd); e != nil {
					e.GitStatus, e.HasGit = st, true
				}
			}
			if a.Workspace.GitStatusGen != gen || a.Workspace.GitStatusPath != cwd {
				return
			}
			a.Workspace.GitStatusBusy = false
			if err != nil {
				delete(a.Workspace.GitStatusCache, cwd)
				if st.ErrReason != "" {
					cp := st
					a.Workspace.GitStatus = &cp
				} else {
					if e := a.WorkspaceCacheEntryFor(cwd); e != nil {
						e.HasGit = false
					}
					a.Workspace.GitStatus = nil
				}
				a.Signals.Notify(kit.DomainComposer, kit.DomainOverlays)
				return
			}
			cp := st
			a.Workspace.GitStatus = &cp
			a.Signals.Notify(kit.DomainComposer, kit.DomainOverlays)
		})
	}()
}

func (a *view) refreshProjectConfigFor(cwd string) {
	if cwd == "" {
		a.Workspace.ProjectCfgCWD = ""
		a.Workspace.ProjectCfgLoaded = false
		a.Workspace.ProjectCfg = project.ProjectConfig{}
		a.Workspace.ProjectCfgGen++
		if a.host.SyncSessionModelAndEffortOnSwitch != nil {
			a.host.SyncSessionModelAndEffortOnSwitch()
		}
		return
	}
	// 入口即标记目标目录并清加载标志，避免后台读盘完成前每帧重复派发刷新。
	a.Workspace.ProjectCfgCWD = cwd
	a.Workspace.ProjectCfgLoaded = false
	snap := a.GlobalProjectSnapshot()
	snapSig := snap.Signature()
	a.Workspace.ProjectCfgGen++
	gen := a.Workspace.ProjectCfgGen
	update := a.RT.DispatchFn()
	applyCfg := func(cfg project.ProjectConfig) {
		if a.Workspace.ProjectCfgGen != gen || a.Workspace.ProjectCfgCWD != cwd {
			return
		}
		a.Workspace.ProjectCfgLoaded = true
		a.Workspace.ProjectCfg = cfg
		if e := a.WorkspaceCacheEntryFor(cwd); e != nil {
			e.ProjectCfg = cfg
			e.HasCfg = true
			e.CfgSnapSig = snapSig
		}
		a.emitProjectConfigNoticeIfChanged(cwd, cfg)
		if a.host.SyncSessionModelAndEffortOnSwitch != nil {
			a.host.SyncSessionModelAndEffortOnSwitch()
		}
	}
	if update == nil {
		applyCfg(project.LoadProjectConfigWithGlobal(cwd, snap))
		return
	}
	go func() {
		cfg := project.LoadProjectConfigWithGlobal(cwd, snap)
		update(func() {
			applyCfg(cfg)
			a.Signals.Notify(kit.DomainComposer, kit.DomainOverlays)
		})
	}()
}
