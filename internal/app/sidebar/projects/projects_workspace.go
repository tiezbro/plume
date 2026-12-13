// projects_workspace.go 管理项目多目录增删、会话归属变更、工作区切换与 Git/配置异步刷新。
package projects

import (
	"context"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

// addFolderToProjectFromDialog 给已有项目追加一个额外源目录。
func (a *view) addFolderToProjectFromDialog(projectID string) {
	dlg := a.hostBridge.OpenDirDialog
	if dlg == nil {
		return
	}
	update := a.rt.Dispatch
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
	p, _ := a.findProject(projectID)
	if p == nil {
		return
	}
	if err := p.AddFolder(dir); err != nil {
		a.pushToast(ui.Toast{Title: err.Error(), Type: "error"})
		return
	}
	a.saveProjects()
	if a.host.SyncOpenPanelsWorkspace != nil {
		a.host.SyncOpenPanelsWorkspace(true)
	}
	a.pushToast(ui.Toast{Title: locales.ProjectFolderAddedToast(p.Name), Type: "success"})
	a.signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays)
}

func (a *view) removeFolderFromProject(projectID, dir string) {
	p, _ := a.findProject(projectID)
	if p == nil {
		return
	}
	if err := p.RemoveFolder(dir); err != nil {
		a.pushToast(ui.Toast{Title: err.Error(), Type: "error"})
		return
	}
	a.saveProjects()
	a.onWorkspaceChanged()
	a.signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
}

func (a *view) setPrimaryFolder(projectID, dir string) {
	p, _ := a.findProject(projectID)
	if p == nil {
		return
	}
	if err := p.SetPrimary(dir); err != nil {
		a.pushToast(ui.Toast{Title: err.Error(), Type: "error"})
		return
	}
	a.saveProjects()
	a.onWorkspaceChanged()
	a.pushToast(ui.Toast{Title: locales.ProjectPrimaryUpdatedToast(), Type: "success"})
	a.signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
}

func (a *view) renameProject(projectID, newName string) {
	p, _ := a.findProject(projectID)
	trimmed := strings.TrimSpace(newName)
	if p == nil || trimmed == "" || p.Name == trimmed {
		return
	}
	p.Name = trimmed
	a.saveProjects()
	a.signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays)
}

func (a *view) removeProject(projectID string) {
	_, idx := a.findProject(projectID)
	if idx < 0 {
		return
	}
	// 移除项目前先归档该项目下全部未归档聊天（静默，不与移除提示重复弹双 Toast）。
	a.archiveProjectSessionsSilent(projectID)
	name := (*a.projects)[idx].Name
	*a.projects = append((*a.projects)[:idx], (*a.projects)[idx+1:]...)
	if a.prefs.SelectedProjectID == projectID {
		a.selectDraftProject("")
		a.savePreferences()
	}
	if a.workspace.ProjectFoldersModal == projectID {
		a.workspace.ProjectFoldersModal = ""
	}
	a.saveProjects()
	a.onWorkspaceChanged()
	a.pushToast(ui.Toast{Title: locales.ProjectRemovedToast(name)})
	a.signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays)
}

func (a *view) newChatInProject(projectID string) {
	if projectID != "" {
		secKey := state.ProjectKeyPrefix + projectID
		if a.isSectionCollapsed(secKey) {
			a.toggleSectionCollapsed(secKey)
		}
	}
	changed := a.prefs.SelectedProjectID != projectID
	if changed {
		a.selectDraftProject(projectID)
		a.savePreferences()
	} else {
		a.resetDraftModelSelection()
	}
	if changed && a.currentID() == "" && *a.draft != nil {
		a.disposeDraft()
	}
	if a.host.OpenSession != nil {
		a.host.OpenSession("")
	}
	a.onWorkspaceChanged()
}

func (a *view) disposeDraft() {
	if a.host.DisposeSessionView != nil {
		a.host.DisposeSessionView(*a.draft)
	}
	*a.draft = nil
}

// selectWorkspaceProject 对齐旧 Plume ProjectPicker：只决定下一段新对话所属的项目，
// 不改动已有会话的归属（移动已有会话由会话菜单「移到项目」负责）。
func (a *view) selectWorkspaceProject(projectID string) {
	if a.prefs.SelectedProjectID != projectID {
		a.selectDraftProject(projectID)
		a.savePreferences()
	} else {
		a.resetDraftModelSelection()
	}
	if a.currentID() != "" {
		a.disposeDraft()
		if a.host.OpenSession != nil {
			a.host.OpenSession("")
		}
		a.signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays)
		return
	}
	if *a.draft != nil {
		a.disposeDraft()
		if a.host.ShowSession != nil {
			a.host.ShowSession("")
		}
	}
	a.onWorkspaceChanged()
}

func (a *view) moveSessionToProject(sessionID, projectID string) {
	if a.hasRunningSessionOrSubsessions(sessionID) {
		a.pushToast(ui.Toast{Title: locales.SessionMoveRunningDeniedToast(), Type: "error"})
		return
	}
	cwd := ""
	if p, _ := a.findProject(projectID); p != nil {
		cwd = p.Path
	} else {
		projectID = ""
	}
	for i := range *a.sessions {
		if (*a.sessions)[i].ID == sessionID {
			(*a.sessions)[i].ProjectID = projectID
			// 移出项目（projectID == ""）时保留原工作目录，不清空 CWD。
			if projectID != "" && cwd != "" {
				(*a.sessions)[i].CWD = cwd
			}
			break
		}
	}
	if a.currentID() == sessionID {
		a.onWorkspaceChanged()
	}
	a.signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainChat, kit.DomainOverlays)
	if a.rt == nil || a.rt.Data == nil || a.rt.Data.Store == nil {
		return
	}
	store, update := a.rt.Data.Store, a.rt.Dispatch
	go func() {
		updated, err := store.MoveToProject(context.Background(), sessionID, projectID, cwd)
		update(func() {
			if err != nil {
				a.pushToast(ui.Toast{Title: locales.ProjectMoveSessionFailedToast(err.Error()), Type: "error"})
				if a.host.ReloadSessions != nil {
					a.host.ReloadSessions()
				}
				return
			}
			a.replaceSessionSummary(updated)
			a.signals.Notify(kit.DomainChat, kit.DomainComposer, kit.DomainOverlays)
		})
	}()
}

func (a *view) archiveProjectSessionsSilent(projectID string) int {
	count := 0
	for _, s := range *a.sessions {
		if !s.Archived && s.ProjectID == projectID {
			a.setSessionArchived(s.ID, true)
			count++
		}
	}
	if count > 0 && a.prefs.CollapseProjectOnArchive {
		secKey := state.ProjectKeyPrefix + projectID
		if !a.isSectionCollapsed(secKey) {
			a.toggleSectionCollapsed(secKey)
		}
	}
	return count
}

func (a *view) archiveProjectSessions(projectID string) {
	if count := a.archiveProjectSessionsSilent(projectID); count > 0 {
		a.pushToast(ui.Toast{Title: locales.ProjectArchivedSessionsToast(count), Type: "success"})
	}
}

// onWorkspaceChanged 在切换会话、切换项目或改项目目录后触发：刷新 Git 状态、项目配置和打开的文件/Git 面板。
func (a *view) onWorkspaceChanged() {
	cwd := a.currentSessionCWD()
	if cwd != a.workspace.GitStatusPath {
		a.workspace.BranchMenuOpen = false
		a.workspace.BranchSwitching = false
	}
	a.mainWin.EnvCard.ResetForSession(a.currentID(), cwd)
	if a.host.InvalidateAutocompleteCaches != nil {
		a.host.InvalidateAutocompleteCaches()
	}
	a.composer.Md.ClearImages()
	a.composer.BubbleMD.ClearImages()
	a.composer.ThinkingMD.ClearImages()
	for _, cp := range a.visiblePanes() {
		cp.Composer.Md.ClearImages()
		cp.Composer.BubbleMD.ClearImages()
		cp.Composer.ThinkingMD.ClearImages()
	}
	a.refreshGitStatusFor(cwd, false)
	a.refreshProjectConfigFor(cwd)
	if a.host.SyncOpenPanelsWorkspace != nil {
		a.host.SyncOpenPanelsWorkspace(false)
	}
	a.signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays)
}

func (a *view) refreshGitStatusFor(cwd string, force bool) {
	if cwd == "" {
		a.workspace.GitStatusPath = ""
		a.workspace.GitStatus = nil
		a.workspace.GitStatusBusy = false
		a.workspace.GitStatusGen++
		return
	}
	if !force && a.workspace.GitStatusPath == cwd && (a.workspace.GitStatus != nil || a.workspace.GitStatusBusy) {
		return
	}
	samePath := a.workspace.GitStatusPath == cwd
	a.workspace.GitStatusPath = cwd
	if !samePath {
		// 切回已查过的目录时先用最近一次快照顶上，后台静默刷新，避免分支与改动行数晚一帧弹出。
		if cached, ok := a.workspace.GitStatusCache[cwd]; ok {
			cp := cached
			a.workspace.GitStatus = &cp
		} else {
			a.workspace.GitStatus = nil
		}
	}
	a.workspace.GitStatusBusy = true
	a.workspace.GitStatusGen++
	gen := a.workspace.GitStatusGen
	update := a.rt.Dispatch
	go func() {
		st, err := gitutil.Inspect(context.Background(), cwd)
		update(func() {
			if err == nil {
				if a.workspace.GitStatusCache == nil {
					a.workspace.GitStatusCache = map[string]gitutil.Status{}
				}
				a.workspace.GitStatusCache[cwd] = st
				if e := a.workspaceCacheEntryFor(cwd); e != nil {
					e.GitStatus, e.HasGit = st, true
				}
			} else if st.ErrReason != "" {
				if e := a.workspaceCacheEntryFor(cwd); e != nil {
					e.GitStatus, e.HasGit = st, true
				}
			}
			if a.workspace.GitStatusGen != gen || a.workspace.GitStatusPath != cwd {
				return
			}
			a.workspace.GitStatusBusy = false
			if err != nil {
				delete(a.workspace.GitStatusCache, cwd)
				if st.ErrReason != "" {
					cp := st
					a.workspace.GitStatus = &cp
				} else {
					if e := a.workspaceCacheEntryFor(cwd); e != nil {
						e.HasGit = false
					}
					a.workspace.GitStatus = nil
				}
				a.signals.Notify(kit.DomainComposer, kit.DomainOverlays)
				return
			}
			cp := st
			a.workspace.GitStatus = &cp
			a.signals.Notify(kit.DomainComposer, kit.DomainOverlays)
		})
	}()
}

func (a *view) refreshProjectConfigFor(cwd string) {
	if cwd == "" {
		a.workspace.ProjectCfgCWD = ""
		a.workspace.ProjectCfgLoaded = false
		a.workspace.ProjectCfg = project.ProjectConfig{}
		a.workspace.ProjectCfgGen++
		if a.host.SyncSessionModelAndEffortOnSwitch != nil {
			a.host.SyncSessionModelAndEffortOnSwitch()
		}
		return
	}
	// 入口即标记目标目录并清加载标志，避免后台读盘完成前每帧重复派发刷新。
	a.workspace.ProjectCfgCWD = cwd
	a.workspace.ProjectCfgLoaded = false
	snap := a.globalProjectSnapshot()
	snapSig := snap.Signature()
	a.workspace.ProjectCfgGen++
	gen := a.workspace.ProjectCfgGen
	update := a.rt.DispatchFn()
	applyCfg := func(cfg project.ProjectConfig) {
		if a.workspace.ProjectCfgGen != gen || a.workspace.ProjectCfgCWD != cwd {
			return
		}
		a.workspace.ProjectCfgLoaded = true
		a.workspace.ProjectCfg = cfg
		if e := a.workspaceCacheEntryFor(cwd); e != nil {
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
			a.signals.Notify(kit.DomainComposer, kit.DomainOverlays)
		})
	}()
}
