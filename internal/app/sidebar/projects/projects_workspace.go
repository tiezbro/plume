// projects_workspace.go 管理项目多目录增删、会话归属变更、工作区切换与 Git/配置异步刷新。
package projects

import (
	"context"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

// addFolderToProjectFromDialog 给已有项目追加一个额外源目录。
func (a *view) addFolderToProjectFromDialog(projectID string) {
	dlg := a.app.Host.OpenDirDialog
	if dlg == nil {
		return
	}
	update := a.app.RT.Dispatch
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
	p, _ := a.app.FindProject(projectID)
	if p == nil {
		return
	}
	if err := p.AddFolder(dir); err != nil {
		a.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
		return
	}
	a.saveProjects()
	if a.host.SyncOpenPanelsWorkspace != nil {
		a.host.SyncOpenPanelsWorkspace(true)
	}
	a.app.PushToast(ui.Toast{Title: locales.ProjectFolderAddedToast(p.Name), Type: "success"})
	a.app.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays)
}

func (a *view) removeFolderFromProject(projectID, dir string) {
	p, _ := a.app.FindProject(projectID)
	if p == nil {
		return
	}
	if err := p.RemoveFolder(dir); err != nil {
		a.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
		return
	}
	a.saveProjects()
	a.onWorkspaceChanged()
	a.app.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
}

func (a *view) setPrimaryFolder(projectID, dir string) {
	p, _ := a.app.FindProject(projectID)
	if p == nil {
		return
	}
	if err := p.SetPrimary(dir); err != nil {
		a.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
		return
	}
	a.saveProjects()
	a.onWorkspaceChanged()
	a.app.PushToast(ui.Toast{Title: locales.ProjectPrimaryUpdatedToast(), Type: "success"})
	a.app.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
}

func (a *view) renameProject(projectID, newName string) {
	p, _ := a.app.FindProject(projectID)
	trimmed := strings.TrimSpace(newName)
	if p == nil || trimmed == "" || p.Name == trimmed {
		return
	}
	p.Name = trimmed
	a.saveProjects()
	a.app.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays)
}

func (a *view) removeProject(projectID string) {
	_, idx := a.app.FindProject(projectID)
	if idx < 0 {
		return
	}
	// 移除项目前先归档该项目下全部未归档聊天（静默，不与移除提示重复弹双 Toast）。
	a.archiveProjectSessionsSilent(projectID)
	name := a.app.Projects[idx].Name
	a.app.Projects = append(a.app.Projects[:idx], a.app.Projects[idx+1:]...)
	if a.app.Prefs.SelectedProjectID == projectID {
		a.app.SelectDraftProject("")
		a.app.SavePreferences()
	}
	if a.app.Workspace.ProjectFoldersModal == projectID {
		a.app.Workspace.ProjectFoldersModal = ""
	}
	a.saveProjects()
	a.onWorkspaceChanged()
	a.app.PushToast(ui.Toast{Title: locales.ProjectRemovedToast(name)})
	a.app.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays)
}

func (a *view) newChatInProject(projectID string) {
	if projectID != "" {
		secKey := state.ProjectKeyPrefix + projectID
		if sidebarsess.IsSectionCollapsed(a.app, secKey) {
			sidebarsess.ToggleSectionCollapsed(a.app, secKey)
		}
	}
	changed := a.app.Prefs.SelectedProjectID != projectID
	if changed {
		a.app.SelectDraftProject(projectID)
		a.app.SavePreferences()
	} else {
		a.app.ResetDraftModelSelection()
	}
	if changed && a.app.CurrentID == "" {
		a.host.DiscardDraft()
	}
	if a.host.OpenSession != nil {
		a.host.OpenSession("")
	}
	a.onWorkspaceChanged()
}

// selectWorkspaceProject 对齐旧 Plume ProjectPicker：只决定下一段新对话所属的项目，
// 不改动已有会话的归属（移动已有会话由会话菜单「移到项目」负责）。
func (a *view) selectWorkspaceProject(projectID string) {
	if a.app.Prefs.SelectedProjectID != projectID {
		a.app.SelectDraftProject(projectID)
		a.app.SavePreferences()
	} else {
		a.app.ResetDraftModelSelection()
	}
	if a.app.CurrentID != "" {
		a.host.DiscardDraft()
		if a.host.OpenSession != nil {
			a.host.OpenSession("")
		}
		a.app.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays)
		return
	}
	if a.host.DiscardDraft() && a.host.ShowSession != nil {
		a.host.ShowSession("")
	}
	a.onWorkspaceChanged()
}

func (a *view) notifySessionMoveCommitted(sessionID string) {
	if a.app.CurrentID == sessionID {
		// onWorkspaceChanged 已通知 Sidebar/Composer/Overlays，此处仅补通知 Chat 避免同阶段重复刷新。
		a.onWorkspaceChanged()
		a.app.Signals.Notify(kit.DomainChat)
		return
	}
	a.app.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainChat, kit.DomainOverlays)
}

func (a *view) moveSessionToProject(sessionID, projectID string) {
	if sidebarsess.HasRunningSessionOrSubsessions(a.app, sessionID) {
		a.app.PushToast(ui.Toast{Title: locales.SessionMoveRunningDeniedToast(), Type: "error"})
		return
	}
	cwd := ""
	if p, _ := a.app.FindProject(projectID); p != nil {
		cwd = p.Path
	} else {
		projectID = ""
	}
	prev, hadPrev := a.app.FindSession(sessionID)
	if !hadPrev {
		return
	}
	preview := func(cur *session.Summary) {
		cur.ProjectID = projectID
		if projectID != "" && cwd != "" {
			cur.CWD = cwd
		}
	}
	if a.app.RT == nil || a.app.RT.Data == nil || a.app.RT.Data.Store == nil {
		a.app.PatchSessionSummary(sessionID, preview)
		a.notifySessionMoveCommitted(sessionID)
		return
	}
	if a.host.moves == nil {
		a.host.moves = make(map[string]*sessionMove)
	}
	move := a.host.moves[sessionID]
	if move == nil {
		move = &sessionMove{projectID: prev.ProjectID, cwd: prev.CWD}
		a.host.moves[sessionID] = move
	}
	move.generation++
	generation := move.generation
	store := a.app.RT.Data.Store
	finish := func(updated session.Summary, err error) {
		if a.host.moves[sessionID] != move {
			return
		}
		if err == nil {
			// 移出项目时，库内保留的目录可能与上次乐观移动的目标不同。
			move.projectID, move.cwd = updated.ProjectID, updated.CWD
		}
		if generation != move.generation {
			return
		}
		delete(a.host.moves, sessionID)
		patched := a.app.PatchSessionSummary(sessionID, func(cur *session.Summary) {
			cur.ProjectID, cur.CWD = move.projectID, move.cwd
		})
		if err != nil {
			a.app.PushToast(ui.Toast{Title: locales.ProjectMoveSessionFailedToast(err.Error()), Type: "error"})
			if a.host.ReloadSessions != nil {
				a.host.ReloadSessions()
			}
		}
		if patched {
			a.notifySessionMoveCommitted(sessionID)
		}
	}
	accepted := state.SubmitSessionWrite(a.app.RT, func() (session.Summary, error) {
		return store.MoveToProject(context.Background(), sessionID, projectID, cwd)
	}, finish)
	if !accepted {
		move.generation--
		if move.generation == 0 {
			delete(a.host.moves, sessionID)
		}
		a.app.PushToast(ui.Toast{Title: locales.ProjectMoveSessionFailedToast(context.Canceled.Error()), Type: "error"})
		a.app.Signals.Notify(kit.DomainOverlays)
		return
	}
	if a.host.moves[sessionID] == move {
		a.app.PatchSessionSummary(sessionID, preview)
		a.notifySessionMoveCommitted(sessionID)
	}
}

func (a *view) archiveProjectSessionsSilent(projectID string) int {
	var targets []string
	for _, s := range a.app.Sessions {
		if !s.Archived && s.ProjectID == projectID {
			targets = append(targets, s.ID)
		}
	}
	for _, id := range targets {
		sidebarsess.SetSessionArchived(a.app, a.host.Sessions, id, true)
	}
	count := len(targets)
	if count > 0 && a.app.Prefs.CollapseProjectOnArchive {
		secKey := state.ProjectKeyPrefix + projectID
		if !sidebarsess.IsSectionCollapsed(a.app, secKey) {
			sidebarsess.ToggleSectionCollapsed(a.app, secKey)
		}
	}
	return count
}

func (a *view) archiveProjectSessions(projectID string) {
	if count := a.archiveProjectSessionsSilent(projectID); count > 0 {
		a.app.PushToast(ui.Toast{Title: locales.ProjectArchivedSessionsToast(count), Type: "success"})
	}
}

// onWorkspaceChanged 在切换会话、切换项目或改项目目录后触发：刷新 Git 状态、项目配置和打开的文件/Git 面板。
func (a *view) onWorkspaceChanged() {
	cwd := a.app.CurrentSessionCWD()
	if cwd != a.app.Workspace.GitStatusPath {
		a.app.Workspace.BranchMenuOpen = false
		a.app.Workspace.BranchSwitching = false
	}
	a.app.MainWindow().EnvCard.ResetForSession(a.app.CurrentID, cwd)
	if a.host.InvalidateAutocompleteCaches != nil {
		a.host.InvalidateAutocompleteCaches()
	}
	a.app.Composer.Md.ClearImages()
	a.app.Composer.BubbleMD.ClearImages()
	a.app.Composer.ThinkingMD.ClearImages()
	for _, cp := range a.app.VisiblePanes() {
		cp.Composer.Md.ClearImages()
		cp.Composer.BubbleMD.ClearImages()
		cp.Composer.ThinkingMD.ClearImages()
	}
	a.refreshGitStatusFor(cwd, false)
	a.refreshProjectConfigFor(cwd)
	if a.host.SyncOpenPanelsWorkspace != nil {
		a.host.SyncOpenPanelsWorkspace(false)
	}
	a.app.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays)
}

func (a *view) refreshGitStatusFor(cwd string, force bool) {
	if cwd == "" {
		a.app.Workspace.GitStatusPath = ""
		a.app.Workspace.GitStatus = nil
		a.app.Workspace.GitStatusBusy = false
		a.app.Workspace.GitStatusGen++
		return
	}
	if !force && a.app.Workspace.GitStatusPath == cwd && (a.app.Workspace.GitStatus != nil || a.app.Workspace.GitStatusBusy) {
		return
	}
	samePath := a.app.Workspace.GitStatusPath == cwd
	a.app.Workspace.GitStatusPath = cwd
	if !samePath {
		// 切回已查过的目录时先用最近一次快照顶上，后台静默刷新，避免分支与改动行数晚一帧弹出。
		if cached, ok := a.app.Workspace.GitStatusCache[cwd]; ok {
			cp := cached
			a.app.Workspace.GitStatus = &cp
		} else {
			a.app.Workspace.GitStatus = nil
		}
	}
	a.app.Workspace.GitStatusBusy = true
	a.app.Workspace.GitStatusGen++
	gen := a.app.Workspace.GitStatusGen
	update := a.app.RT.Dispatch
	go func() {
		st, err := gitutil.Inspect(context.Background(), cwd)
		update(func() {
			if err == nil {
				if a.app.Workspace.GitStatusCache == nil {
					a.app.Workspace.GitStatusCache = map[string]gitutil.Status{}
				}
				a.app.Workspace.GitStatusCache[cwd] = st
				if e := a.app.WorkspaceCacheEntryFor(cwd); e != nil {
					e.GitStatus, e.HasGit = st, true
				}
			} else if st.ErrReason != "" {
				if e := a.app.WorkspaceCacheEntryFor(cwd); e != nil {
					e.GitStatus, e.HasGit = st, true
				}
			}
			if a.app.Workspace.GitStatusGen != gen || a.app.Workspace.GitStatusPath != cwd {
				return
			}
			a.app.Workspace.GitStatusBusy = false
			if err != nil {
				delete(a.app.Workspace.GitStatusCache, cwd)
				if st.ErrReason != "" {
					cp := st
					a.app.Workspace.GitStatus = &cp
				} else {
					if e := a.app.WorkspaceCacheEntryFor(cwd); e != nil {
						e.HasGit = false
					}
					a.app.Workspace.GitStatus = nil
				}
				a.app.Signals.Notify(kit.DomainComposer, kit.DomainOverlays)
				return
			}
			cp := st
			a.app.Workspace.GitStatus = &cp
			a.app.Signals.Notify(kit.DomainComposer, kit.DomainOverlays)
		})
	}()
}

func (a *view) refreshProjectConfigFor(cwd string) {
	if cwd == "" {
		a.app.Workspace.ProjectCfgCWD = ""
		a.app.Workspace.ProjectCfgLoaded = false
		a.app.Workspace.ProjectCfg = project.ProjectConfig{}
		a.app.Workspace.ProjectCfgGen++
		if a.host.SyncSessionModelAndEffortOnSwitch != nil {
			a.host.SyncSessionModelAndEffortOnSwitch()
		}
		return
	}
	// 入口即标记目标目录并清加载标志，避免后台读盘完成前每帧重复派发刷新。
	a.app.Workspace.ProjectCfgCWD = cwd
	a.app.Workspace.ProjectCfgLoaded = false
	snap := a.app.GlobalProjectSnapshot()
	snapSig := snap.Signature()
	a.app.Workspace.ProjectCfgGen++
	gen := a.app.Workspace.ProjectCfgGen
	update := a.app.RT.DispatchFn()
	applyCfg := func(cfg project.ProjectConfig) {
		if a.app.Workspace.ProjectCfgGen != gen || a.app.Workspace.ProjectCfgCWD != cwd {
			return
		}
		a.app.Workspace.ProjectCfgLoaded = true
		a.app.Workspace.ProjectCfg = cfg
		if e := a.app.WorkspaceCacheEntryFor(cwd); e != nil {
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
			a.app.Signals.Notify(kit.DomainComposer, kit.DomainOverlays)
		})
	}()
}
