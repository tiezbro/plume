// session_remove.go 在主线程统一收尾侧栏删除和存储清理，数据库写入时机由各入口决定。
package sessionctl

import (
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
)

// CleanupDeletedSessions 每个会话只释放一次。settled 标记删除树写库前已结清协作运行态的磁盘子会话。
func (s *Controller) CleanupDeletedSessions(ids []string, settled map[string]bool) {
	app := s.App
	removed := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" || removed[id] {
			continue
		}
		removed[id] = true
		if view := app.Views[id]; view != nil {
			s.DisposeSessionView(view)
			delete(app.Views, id)
		} else {
			app.DismissApprovalsForSession(id)
			app.AgentRuntime.Workflow.CleanupSession(id, "")
		}
		if !settled[id] {
			app.RT.OnSessionDeleted(id)
		}
		app.ClearNativeUIDiagnostics(id)
		sidebarsess.NotifySessionDeleted(app, s.SidebarSess, id)
	}
	if len(removed) == 0 {
		return
	}
	for id := range removed {
		app.SaveSessionDraft(id, state.SessionDraft{})
		app.AgentRuntime.MemoryPreview.DismissSessionHint(id)
	}
	sidebarsess.RemoveDeletedSessions(app, s.SidebarSess, ids, removed)
	if removed[app.CurrentID] {
		if app.History[app.HistoryIdx] != "" {
			app.History = append(app.History[:app.HistoryIdx+1], "")
			app.HistoryIdx++
		}
		s.ResetActiveSession()
	}
	app.SyncKeepAwake()
	if app.Host.RefreshTray != nil {
		app.Host.RefreshTray()
	}
	app.Signals.Notify(kit.DomainSidebar, kit.DomainChat, kit.DomainSettings, kit.DomainOverlays)
}

// ResetActiveSession 将已归档或删除的当前会话切回新对话，不再保存刚离开的窗格草稿。
func (s *Controller) ResetActiveSession() {
	app := s.App
	app.Signals.Batch(func() {
		if active := app.Composer.Panes.Active(); active != nil && active.SessionID == app.CurrentID {
			active.SessionID = ""
			active.BumpSessionEpoch()
		}
		app.CommitActiveSession("")
		if s.ActivatePanelScope != nil {
			s.ActivatePanelScope("")
		}
	})
	app.Composer.WelcomeShown++
	s.RestoreDraft()
	sidebarproj.OnWorkspaceChanged(app, s.SidebarProj)
	app.SyncSessionModelAndEffortOnSwitch()
}
