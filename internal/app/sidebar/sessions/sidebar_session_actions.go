// sidebar_session_actions.go 处理会话置顶、未读、归档、重命名、删除与历史前后步进状态操作。
package sessions

import (
	"context"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

func (a *view) openSessionMenuAtAnchor(sessionID, anchorKey string) {
	a.CloseTransientPopovers()
	a.SessionList.Menu = &state.SessionMenuState{SessionID: sessionID, AnchorKey: anchorKey}
	a.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
}

func (a *view) openSessionMenuBelowAnchor(sessionID string) {
	a.CloseTransientPopovers()
	a.SessionList.Menu = &state.SessionMenuState{SessionID: sessionID, BelowAnchor: true}
	a.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
}

func (a *view) openSessionMenuAtPoint(sessionID string, pt ui.Point) {
	a.openSessionMenuAtPointForRow(sessionID, "", pt)
}

func (a *view) openSessionMenuAtPointForRow(sessionID, anchorKey string, pt ui.Point) {
	a.CloseTransientPopovers()
	a.SessionList.Menu = &state.SessionMenuState{
		SessionID: sessionID, AnchorKey: anchorKey, FromPoint: true, Point: pt,
	}
	a.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
}

func (a *view) openSessionRenameFor(sum session.Summary, popoutPaneID string) {
	a.CloseSessionMenu()
	if popoutPaneID != "" {
		a.SetConfirmTarget(popoutPaneID, sum.ID)
	} else {
		a.ClearConfirmTarget()
	}
	a.SessionList.Rename = &state.SessionRenameState{SessionID: sum.ID, Draft: sum.Title}
	a.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
}

func (a *view) openSessionDeleteConfirm(sum session.Summary) { a.openSessionDeleteConfirmFor(sum, "") }

func (a *view) openSessionDeleteConfirmFor(sum session.Summary, popoutPaneID string) {
	a.CloseSessionMenu()
	if popoutPaneID != "" {
		a.SetConfirmTarget(popoutPaneID, sum.ID)
	} else {
		a.ClearConfirmTarget()
	}
	title := sum.Title
	if title == "" {
		title = locales.TrayNewSessionFallback()
	}
	count := sum.MessageCount
	if v := a.Views[sum.ID]; v != nil && len(v.Messages) > count {
		count = len(v.Messages)
	}
	descendants := session.DescendantIDs(a.Sessions, sum.ID)
	delState := &state.SessionDeleteState{SessionID: sum.ID, Title: title, Messages: count, Descendants: descendants}
	if a.host.WorktreeDeleteWarning != nil {
		if files, unmerged, branch, ok := a.host.WorktreeDeleteWarning(sum.ID); ok {
			delState.HasWorktree, delState.WorktreeBranch = true, branch
			delState.WorktreeUncommitted, delState.WorktreeUnmerged = append([]string(nil), files...), unmerged
		}
	}
	if sum.ProjectID == "" && a.IsChatWorkspacePath(sum.CWD) {
		if info := a.InspectChatWorkspace(sum.CWD); info.Exists && info.FileCount > 0 {
			delState.HasChatWorkspace = true
			delState.ChatWorkspacePath = sum.CWD
			delState.ChatWorkspaceFileCount = info.FileCount
		}
	}
	a.SessionList.ConfirmDelete = delState
	a.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
}

func (a *view) setSessionPinned(id string, pinned bool) {
	for i := range a.Sessions {
		if a.Sessions[i].ID == id {
			a.Sessions[i].Pinned = pinned
			break
		}
	}
	a.DismissSidebarHoverCard()
	a.Signals.Notify(kit.DomainSidebar)
	doneMsg := locales.SessionMenuUnpinnedToast()
	if pinned {
		doneMsg = locales.SessionMenuPinnedToast()
	}
	if a.RT == nil || a.RT.Data == nil || a.RT.Data.Store == nil {
		a.PushToast(ui.Toast{Title: doneMsg, Type: "success"})
		return
	}
	gen := nextMutationGen(&a.host.pinnedGen, id)
	store, update := a.RT.Data.Store, a.RT.Dispatch
	a.submitSessionDBWrite(func() {
		updated, err := store.SetPinned(context.Background(), id, pinned)
		update(func() {
			if a.host.pinnedGen[id] != gen {
				return
			}
			if err != nil {
				a.ErrorText = err.Error()
				a.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
				if a.host.ReloadSessions != nil {
					a.host.ReloadSessions()
				}
				return
			}
			a.patchSessionSummary(updated.ID, func(cur *session.Summary) { cur.Pinned = updated.Pinned })
			a.PushToast(ui.Toast{Title: doneMsg, Type: "success"})
		})
	})
}

func (a *view) setSessionUnread(id string, unread bool) {
	a.setSessionUnreadWithToast(id, unread, false)
}

func (a *view) setSessionUnreadWithToast(id string, unread, notifySuccess bool) {
	for i := range a.Sessions {
		if a.Sessions[i].ID == id {
			a.Sessions[i].Unread = unread
			break
		}
	}
	a.Signals.Notify(kit.DomainSidebar)
	doneMsg := locales.SessionMenuMarkedReadToast()
	if unread {
		doneMsg = locales.SessionMenuMarkedUnreadToast()
	}
	if a.RT == nil || a.RT.Data == nil || a.RT.Data.Store == nil {
		if notifySuccess {
			a.PushToast(ui.Toast{Title: doneMsg, Type: "success"})
		}
		return
	}
	gen := nextMutationGen(&a.host.unreadGen, id)
	store, update := a.RT.Data.Store, a.RT.Dispatch
	a.submitSessionDBWrite(func() {
		updated, err := store.SetUnread(context.Background(), id, unread)
		update(func() {
			if a.host.unreadGen[id] != gen {
				return
			}
			if err != nil {
				a.ErrorText = err.Error()
				a.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
				if a.host.ReloadSessions != nil {
					a.host.ReloadSessions()
				}
				return
			}
			a.patchSessionSummary(updated.ID, func(cur *session.Summary) { cur.Unread = updated.Unread })
			if notifySuccess {
				a.PushToast(ui.Toast{Title: doneMsg, Type: "success"})
			}
		})
	})
}

func (a *view) setSessionArchived(id string, archived bool) {
	wasArchived, projID := false, ""
	for i := range a.Sessions {
		if a.Sessions[i].ID == id {
			wasArchived = a.Sessions[i].Archived
			projID = a.Sessions[i].ProjectID
			a.Sessions[i].Archived = archived
			break
		}
	}
	var archivedNotified map[string]bool
	if archived {
		a.DismissSidebarHoverCard()
		if !wasArchived && a.CurrentID == id {
			a.SavePaneDraft(a.ActivePane())
		}
		// 归档不取消正在运行的当前轮（允许后台轮次自然收尾落库），仅对父会话及直接子会话结清未读来信与广播归档事件。
		archivedNotified = a.applyArchivedLocalForIDs(a.collectDirectTreeIDs(id), wasArchived)
		if !wasArchived && projID != "" && a.Prefs.CollapseProjectOnArchive {
			hasRemaining := false
			for _, item := range a.Sessions {
				if item.ProjectID == projID && !item.Archived {
					hasRemaining = true
					break
				}
			}
			if !hasRemaining {
				secKey := state.ProjectKeyPrefix + projID
				if !a.isSectionCollapsed(secKey) {
					a.toggleSectionCollapsed(secKey)
				}
			}
		}
		// 刚从未归档变成归档且正停在它上面：切回新对话（对齐旧 Plume sessions.ts）。
		if !wasArchived && a.CurrentID == id {
			if a.HistoryIdx >= 0 && a.HistoryIdx < len(a.History) && a.History[a.HistoryIdx] == id {
				a.History[a.HistoryIdx] = ""
			}
			if a.host.ResetActiveSession != nil {
				a.host.ResetActiveSession()
			} else {
				a.clearActivePaneIfMatch(id)
				a.CommitActiveSession("")
				a.RestorePaneDraft(a.ActivePane())
				a.Composer.WelcomeShown++
			}
		}
	} else if wasArchived {
		a.notifySessionUnarchivedIfUnwired(id)
	}
	if a.Host.RefreshTray != nil {
		a.Host.RefreshTray()
	}
	a.Signals.Notify(kit.DomainSidebar, kit.DomainChat, kit.DomainSettings, kit.DomainOverlays)
	if a.RT == nil || a.RT.Data == nil || a.RT.Data.Store == nil {
		return
	}
	gen := nextMutationGen(&a.host.archivedGen, id)
	a.persistArchiveWithChildrenAsync(id, archived, wasArchived, archivedNotified, gen)
}

func (a *view) submitSessionRename() {
	st := a.SessionList.Rename
	if st == nil || st.Saving {
		return
	}
	trimmed := strings.TrimSpace(st.Draft)
	if trimmed == "" {
		return
	}
	id := st.SessionID
	if a.RT == nil || a.RT.Data == nil || a.RT.Data.Store == nil {
		for i := range a.Sessions {
			if a.Sessions[i].ID == id {
				a.Sessions[i].Title = trimmed
				a.Sessions[i].TitleEdited = true
				break
			}
		}
		a.SessionList.Rename = nil
		a.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
		return
	}
	st.Saving = true
	st.ErrText = ""
	a.Signals.Notify(kit.DomainOverlays)
	store, update := a.RT.Data.Store, a.RT.Dispatch
	a.submitSessionDBWrite(func() {
		updated, err := store.Rename(context.Background(), id, trimmed)
		update(func() {
			if err != nil {
				if a.SessionList.Rename == st {
					st.Saving = false
					st.ErrText = err.Error()
					a.Signals.Notify(kit.DomainOverlays)
				}
				return
			}
			a.patchSessionSummary(updated.ID, func(cur *session.Summary) { cur.Title, cur.TitleEdited = updated.Title, updated.TitleEdited })
			if a.Host.RefreshTray != nil {
				a.Host.RefreshTray()
			}
			if a.SessionList.Rename == st {
				a.SessionList.Rename = nil
			}
			a.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
		})
	})
}

func (a *view) deleteSession(id string) {
	a.deleteSessionWithOptions(id, false)
}

func (a *view) deleteSessionWithOptions(id string, removeChatWorkspace bool) {
	ids := a.collectDirectTreeIDs(id)
	if len(ids) == 0 {
		return
	}
	var chatDirs []string
	seenDirs := map[string]bool{}
	for _, cid := range ids {
		if sum, ok := a.FindSession(cid); ok && sum.ProjectID == "" && a.IsChatWorkspacePath(sum.CWD) && !seenDirs[sum.CWD] {
			seenDirs[sum.CWD] = true
			chatDirs = append(chatDirs, sum.CWD)
		}
	}
	chatRootSnap, dataDirSnap := a.Prefs.ChatWorkspaceRoot, a.DataDir
	a.cleanupDeletedSessions(ids, nil)
	if len(chatDirs) > 0 {
		go state.CleanupChatWorkspaces(chatRootSnap, dataDirSnap, chatDirs, removeChatWorkspace)
	}
	if a.RT == nil || a.RT.Data == nil || a.RT.Data.Store == nil {
		if a.host.ForgetSessionScratchAsync != nil {
			a.host.ForgetSessionScratchAsync(ids...)
		}
		return
	}
	a.deleteSessionTreeAsync(id, ids)
}

func (a *view) pruneDeletedHistory(removed map[string]bool) {
	cleaned := make([]string, 0, len(a.History))
	newIdx := 0
	for i, id := range a.History {
		if removed[id] {
			continue
		}
		if len(cleaned) > 0 && cleaned[len(cleaned)-1] == id {
			if i <= a.HistoryIdx {
				newIdx = len(cleaned) - 1
			}
			continue
		}
		cleaned = append(cleaned, id)
		if i <= a.HistoryIdx {
			newIdx = len(cleaned) - 1
		}
	}
	if len(cleaned) == 0 {
		cleaned = []string{""}
		newIdx = 0
	}
	a.History = cleaned
	a.HistoryIdx = min(max(0, newIdx), len(cleaned)-1)
}

func (a *view) historyStepTarget(delta int) (idx int, ok bool) {
	if delta == 0 {
		return 0, false
	}
	step := 1
	if delta < 0 {
		step = -1
	}
	for i := a.HistoryIdx + step; i >= 0 && i < len(a.History); i += step {
		id := a.History[i]
		if id == "" {
			return i, true
		}
		if _, exists := a.FindSession(id); exists {
			return i, true
		}
	}
	return 0, false
}

func (a *view) canStepHistory(delta int) bool {
	_, ok := a.historyStepTarget(delta)
	return ok
}

// StopSessionSteward 将单个会话退回普通模式，串行落盘并同步所有窗口的会话摘要。
func StopSessionSteward(a *state.App, h *Host, sid string) {
	v := &view{App: a, host: h.orEmpty()}
	if a == nil || a.RT == nil || a.RT.Data.Store == nil {
		return
	}
	rt, store := a.RT, a.RT.Data.Store
	v.submitSessionDBWrite(func() {
		updated, err := store.StopSteward(context.Background(), sid)
		rt.PostUI(func() {
			if err != nil {
				a.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
				return
			}
			v.replaceSessionSummary(updated)
			a.Signals.Notify(kit.DomainChat, kit.DomainPlugins, kit.DomainSidebar)
		})
	})
}
