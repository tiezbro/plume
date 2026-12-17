// session_remove.go 在主线程统一收尾侧栏删除和存储清理，数据库写入时机由各入口决定。
package sessionctl

import (
	"strings"

	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/plugin/runtime/capext"
)

// CleanupDeletedSessions 仅在删库成功后释放资源。settled 标记已结清协作运行态的磁盘子会话。
func (s *Controller) CleanupDeletedSessions(ids []string, settled map[string]bool) {
	if s == nil || s.App == nil {
		return
	}
	app := s.App
	if s.deletedSessionIDs == nil {
		s.deletedSessionIDs = make(map[string]bool)
	}
	removed := make(map[string]bool, len(ids))
	deduped := make([]string, 0, len(ids))
	for _, id := range ids {
		if strings.TrimSpace(id) == "" || s.deletedSessionIDs[id] {
			continue
		}
		s.deletedSessionIDs[id] = true
		removed[id] = true
		deduped = append(deduped, id)
		if view := app.Views[id]; view != nil {
			s.DisposeSessionView(view)
			app.DetachSessionView(id, view)
		} else {
			app.DismissApprovalsForSession(id)
			app.AgentRuntime.Workflow.CleanupSession(id, "")
		}
		if s.selectionWrites != nil {
			delete(s.selectionWrites, selectionKey{id: id, model: true})
			delete(s.selectionWrites, selectionKey{id: id, model: false})
		}
		if !settled[id] && app.RT != nil {
			app.RT.OnSessionDeleted(id)
		}
		app.ClearNativeUIDiagnostics(id)
		sidebarsess.NotifySessionDeleted(app, s.SidebarSess, id)
	}
	if len(removed) == 0 {
		return
	}
	sidebarproj.ClearMutationGens(s.SidebarProj, deduped)
	for id := range removed {
		app.SaveSessionDraft(id, state.SessionDraft{})
		app.AgentRuntime.MemoryPreview.DismissSessionHint(id)
	}
	sidebarsess.RemoveDeletedSessions(app, s.SidebarSess, deduped, removed)
	if removed[app.CurrentID] {
		app.PushHistory("")
		s.ResetActiveSession()
	}
	app.SyncKeepAwake()
	if app.Host.RefreshTray != nil {
		app.Host.RefreshTray()
	}
	app.Signals.Notify(kit.DomainSidebar, kit.DomainChat, kit.DomainSettings, kit.DomainOverlays)
}

// ApplyPluginSessionWrite 在主线程结清插件已提交的生命周期操作，再重读以淘汰在途旧列表。
func (s *Controller) ApplyPluginSessionWrite(change capext.SessionWrite) {
	if change.Archive != nil && !s.deletedSessionIDs[change.Archive.ID] {
		sidebarsess.ApplyCommittedArchive(s.App, s.SidebarSess, *change.Archive)
	}
	if ids := change.DeletedIDs; len(ids) > 0 {
		s.CleanupDeletedSessions(ids, nil)
		if h := s.SidebarSess; h != nil {
			if h.ForgetSessionScratchAsync != nil {
				h.ForgetSessionScratchAsync(ids...)
			}
			if h.GarbageCollectMediaAsync != nil {
				h.GarbageCollectMediaAsync()
			}
		}
	}
	s.ReloadSessions()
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
