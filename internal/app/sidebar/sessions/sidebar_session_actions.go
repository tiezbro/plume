// sidebar_session_actions.go 处理会话置顶、未读、归档、重命名、删除与历史前后步进状态操作。
package sessions

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/infra/locales"
)

func (a *view) openSessionMenuAtAnchor(sessionID, anchorKey string) {
	a.mainWin.CloseTransientPopovers()
	a.sessionList.Menu = &state.SessionMenuState{SessionID: sessionID, AnchorKey: anchorKey, WindowID: state.MainWindowID}
	a.signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
}

func (a *view) openSessionMenuBelowAnchor(sessionID string) {
	win := a.currentWindow()
	win.CloseTransientPopovers()
	a.sessionList.Menu = &state.SessionMenuState{SessionID: sessionID, BelowAnchor: true, WindowID: win.WindowID}
	a.signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
}

func (a *view) openSessionMenuAtPoint(sessionID string, pt ui.Point) {
	a.openSessionMenuAtPointForRow(sessionID, "", pt)
}

func (a *view) openSessionMenuAtPointForRow(sessionID, anchorKey string, pt ui.Point) {
	win := a.currentWindow()
	win.CloseTransientPopovers()
	a.sessionList.Menu = &state.SessionMenuState{
		SessionID: sessionID, AnchorKey: anchorKey, FromPoint: true, Point: pt, WindowID: win.WindowID,
	}
	a.signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
}

func (a *view) setSessionConfirmTarget(popoutPaneID, sessionID string) *state.WindowScope {
	if popoutPaneID != "" {
		popWin := a.windowForPaneID(popoutPaneID)
		popWin.SetConfirmTarget(popoutPaneID, sessionID)
		popWin.SyncConfirmDialogSignals()
		return popWin
	}
	mainWin := a.mainWin
	mainWin.ClearConfirmTarget()
	mainWin.SyncConfirmDialogSignals()
	return mainWin
}

func (a *view) clearSessionConfirmTarget(win *state.WindowScope) {
	if win != nil {
		win.ClearConfirmTarget()
		win.SyncConfirmDialogSignals()
	}
}

func (a *view) openSessionRenameFor(sum session.Summary, popoutPaneID string) {
	a.closeSessionMenu()
	win := a.setSessionConfirmTarget(popoutPaneID, sum.ID)
	a.sessionList.Rename = &state.SessionRenameState{SessionID: sum.ID, WindowID: win.WindowID, Draft: sum.Title}
	a.signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
}

func (a *view) openSessionDeleteConfirm(sum session.Summary) { a.openSessionDeleteConfirmFor(sum, "") }

type sessionDeleteProbeResult struct {
	hasWorktree            bool
	worktreeBranch         string
	worktreeUncommitted    []string
	worktreeUnmerged       int
	hasChatWorkspace       bool
	chatWorkspacePath      string
	chatWorkspaceFileCount int
}

func (a *view) openSessionDeleteConfirmFor(sum session.Summary, popoutPaneID string) {
	a.closeSessionMenu()
	win := a.setSessionConfirmTarget(popoutPaneID, sum.ID)
	title := sum.Title
	if title == "" {
		title = locales.TrayNewSessionFallback()
	}
	count := sum.MessageCount
	if v := a.views()[sum.ID]; v != nil && len(v.Messages) > count {
		count = len(v.Messages)
	}
	descendants := session.DescendantIDs(*a.sessions, sum.ID)
	delState := &state.SessionDeleteState{SessionID: sum.ID, WindowID: win.WindowID, Title: title, Messages: count, Descendants: descendants}
	// 首帧先复用内存缓存的工作树风险快照，零 I/O 立即弹出确认框，避免 git 子进程或目录扫描阻塞交互帧。
	if a.host.Worktree != nil {
		if snap, exists := a.host.Worktree.SnapshotOf(sum.ID); exists && snap.HasRisk {
			delState.HasWorktree = true
			delState.WorktreeBranch = strings.TrimSpace(snap.Branch)
			delState.WorktreeUncommitted = append([]string(nil), snap.Uncommitted...)
			delState.WorktreeUnmerged = snap.UnmergedCount
		}
	}
	baseCtx := context.Background()
	if a.rt != nil && a.rt.LifeCtx != nil {
		baseCtx = a.rt.LifeCtx
	}
	coord := a.host.Worktree
	warnFn := a.host.WorktreeDeleteWarning
	sid := sum.ID
	cwd := sum.CWD
	checkChatWS := sum.ProjectID == "" && a.isChatWorkspacePath != nil && a.isChatWorkspacePath(cwd)
	// 无头同步测试未绑定异步派发器时沿用内联探测，运行态则交由受控后台协程探测后切回 UI 线程原位回填。
	if a.rt == nil || a.rt.DispatchFn() == nil {
		applySessionDeleteProbeResult(delState, probeSessionDeleteRisk(baseCtx, coord, warnFn, sid, checkChatWS, cwd))
		a.sessionList.ConfirmDelete = delState
		a.signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
		return
	}
	delState.Probing = true
	a.sessionList.ConfirmDelete = delState
	a.signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
	rt := a.rt
	rt.Spawn(func() {
		res := probeSessionDeleteRisk(baseCtx, coord, warnFn, sid, checkChatWS, cwd)
		rt.PostUI(func() {
			if a.sessionList.ConfirmDelete != delState {
				return
			}
			if applySessionDeleteProbeResult(delState, res) {
				delState.RiskRev++
			}
			delState.Probing = false
			a.signals.Notify(kit.DomainOverlays)
		})
	})
}

func probeSessionDeleteRisk(
	baseCtx context.Context,
	coord *worktree.Coordinator,
	warnFn func(sessionID string) ([]string, int, string, bool),
	sessionID string,
	checkChatWS bool,
	cwd string,
) sessionDeleteProbeResult {
	var res sessionDeleteProbeResult
	seen := map[string]bool{}
	merge := func(files []string, unmerged int, branch string) {
		res.hasWorktree = true
		if res.worktreeBranch == "" && strings.TrimSpace(branch) != "" {
			res.worktreeBranch = strings.TrimSpace(branch)
		}
		if unmerged > res.worktreeUnmerged {
			res.worktreeUnmerged = unmerged
		}
		for _, f := range files {
			if f != "" && !seen[f] {
				seen[f] = true
				res.worktreeUncommitted = append(res.worktreeUncommitted, f)
			}
		}
	}
	if coord != nil {
		probeCtx, cancel := context.WithTimeout(baseCtx, 5*time.Second)
		// 即使 plume.worktree 插件已停用，仍经宿主协调器实时探测脏工作树风险，确保删会话警告不漏报。
		snap, hasRisk := coord.InspectDeleteRisk(probeCtx, sessionID)
		cancel()
		if hasRisk {
			merge(snap.Uncommitted, snap.UnmergedCount, snap.Branch)
		}
	}
	if warnFn != nil {
		if files, unmerged, branch, ok := warnFn(sessionID); ok {
			merge(files, unmerged, branch)
		}
	}
	if checkChatWS {
		if info := workspace.InspectChatWorkspace(cwd); info.Exists && info.FileCount > 0 {
			res.hasChatWorkspace = true
			res.chatWorkspacePath = cwd
			res.chatWorkspaceFileCount = info.FileCount
		}
	}
	return res
}

func applySessionDeleteProbeResult(delState *state.SessionDeleteState, res sessionDeleteProbeResult) bool {
	changed := delState.HasWorktree != res.hasWorktree ||
		delState.WorktreeBranch != res.worktreeBranch ||
		delState.WorktreeUnmerged != res.worktreeUnmerged ||
		!slices.Equal(delState.WorktreeUncommitted, res.worktreeUncommitted) ||
		delState.HasChatWorkspace != res.hasChatWorkspace ||
		delState.ChatWorkspacePath != res.chatWorkspacePath ||
		delState.ChatWorkspaceFileCount != res.chatWorkspaceFileCount
	delState.HasWorktree = res.hasWorktree
	delState.WorktreeBranch = res.worktreeBranch
	delState.WorktreeUncommitted = res.worktreeUncommitted
	delState.WorktreeUnmerged = res.worktreeUnmerged
	delState.HasChatWorkspace = res.hasChatWorkspace
	delState.ChatWorkspacePath = res.chatWorkspacePath
	delState.ChatWorkspaceFileCount = res.chatWorkspaceFileCount
	return changed
}

func (a *view) setSessionPinned(id string, pinned bool) {
	for i := range *a.sessions {
		if (*a.sessions)[i].ID == id {
			(*a.sessions)[i].Pinned = pinned
			break
		}
	}
	a.dismissSidebarHoverCard()
	a.signals.Notify(kit.DomainSidebar)
	doneMsg := locales.SessionMenuUnpinnedToast()
	if pinned {
		doneMsg = locales.SessionMenuPinnedToast()
	}
	if a.rt == nil || a.rt.Data == nil || a.rt.Data.Store == nil {
		a.pushToast(ui.Toast{Title: doneMsg, Type: "success"})
		return
	}
	gen := nextMutationGen(&a.host.pinnedGen, id)
	store, update := a.rt.Data.Store, a.rt.Dispatch
	a.submitSessionDBWrite(func() {
		updated, err := store.SetPinned(context.Background(), id, pinned)
		update(func() {
			if a.host.pinnedGen[id] != gen {
				return
			}
			if err != nil {
				*a.errorText = err.Error()
				a.pushToast(ui.Toast{Title: err.Error(), Type: "error"})
				if a.host.ReloadSessions != nil {
					a.host.ReloadSessions()
				}
				return
			}
			a.patchSessionSummary(updated.ID, func(cur *session.Summary) { cur.Pinned = updated.Pinned })
			a.pushToast(ui.Toast{Title: doneMsg, Type: "success"})
		})
	})
}

func (a *view) setSessionUnread(id string, unread bool) {
	a.setSessionUnreadWithToast(id, unread, false)
}

func (a *view) setSessionUnreadWithToast(id string, unread, notifySuccess bool) {
	for i := range *a.sessions {
		if (*a.sessions)[i].ID == id {
			(*a.sessions)[i].Unread = unread
			break
		}
	}
	a.signals.Notify(kit.DomainSidebar)
	doneMsg := locales.SessionMenuMarkedReadToast()
	if unread {
		doneMsg = locales.SessionMenuMarkedUnreadToast()
	}
	if a.rt == nil || a.rt.Data == nil || a.rt.Data.Store == nil {
		if notifySuccess {
			a.pushToast(ui.Toast{Title: doneMsg, Type: "success"})
		}
		return
	}
	gen := nextMutationGen(&a.host.unreadGen, id)
	store, update := a.rt.Data.Store, a.rt.Dispatch
	a.submitSessionDBWrite(func() {
		updated, err := store.SetUnread(context.Background(), id, unread)
		update(func() {
			if a.host.unreadGen[id] != gen {
				return
			}
			if err != nil {
				*a.errorText = err.Error()
				a.pushToast(ui.Toast{Title: err.Error(), Type: "error"})
				if a.host.ReloadSessions != nil {
					a.host.ReloadSessions()
				}
				return
			}
			a.patchSessionSummary(updated.ID, func(cur *session.Summary) { cur.Unread = updated.Unread })
			if notifySuccess {
				a.pushToast(ui.Toast{Title: doneMsg, Type: "success"})
			}
		})
	})
}

func (a *view) setSessionArchived(id string, archived bool) {
	wasArchived, projID := false, ""
	for i := range *a.sessions {
		if (*a.sessions)[i].ID == id {
			wasArchived = (*a.sessions)[i].Archived
			projID = (*a.sessions)[i].ProjectID
			(*a.sessions)[i].Archived = archived
			break
		}
	}
	var archivedNotified map[string]bool
	if archived {
		a.dismissSidebarHoverCard()
		if !wasArchived && a.currentID() == id {
			a.savePaneDraft(a.activePane())
		}
		// 归档不取消正在运行的当前轮（允许后台轮次自然收尾落库），仅对父会话及直接子会话结清未读来信与广播归档事件。
		archivedNotified = a.applyArchivedLocalForIDs(a.collectDirectTreeIDs(id), wasArchived)
		if !wasArchived && projID != "" && a.prefs.CollapseProjectOnArchive {
			hasRemaining := false
			for _, item := range *a.sessions {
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
		if !wasArchived && a.currentID() == id {
			if *a.historyIdx >= 0 && *a.historyIdx < len(*a.history) && (*a.history)[*a.historyIdx] == id {
				(*a.history)[*a.historyIdx] = ""
			}
			if a.host.ResetActiveSession != nil {
				a.host.ResetActiveSession()
			} else {
				a.clearActivePaneIfMatch(id)
				a.commitActiveSession("")
				a.restorePaneDraft(a.activePane())
				a.composer.WelcomeShown++
			}
		}
	} else if wasArchived {
		a.notifySessionUnarchivedIfUnwired(id)
	}
	if a.hostBridge.RefreshTray != nil {
		a.hostBridge.RefreshTray()
	}
	a.signals.Notify(kit.DomainSidebar, kit.DomainChat, kit.DomainSettings, kit.DomainOverlays)
	if a.rt == nil || a.rt.Data == nil || a.rt.Data.Store == nil {
		return
	}
	gen := nextMutationGen(&a.host.archivedGen, id)
	a.persistArchiveWithChildrenAsync(id, archived, wasArchived, archivedNotified, gen)
}

func (a *view) submitSessionRenameFor(win *state.WindowScope) {
	st := a.sessionList.Rename
	if st == nil || st.Saving {
		return
	}
	trimmed := strings.TrimSpace(st.Draft)
	if trimmed == "" {
		return
	}
	id := st.SessionID
	if a.rt == nil || a.rt.Data == nil || a.rt.Data.Store == nil {
		for i := range *a.sessions {
			if (*a.sessions)[i].ID == id {
				(*a.sessions)[i].Title = trimmed
				(*a.sessions)[i].TitleEdited = true
				break
			}
		}
		a.sessionList.Rename = nil
		a.clearSessionConfirmTarget(win)
		a.signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
		return
	}
	st.Saving = true
	st.ErrText = ""
	a.signals.Notify(kit.DomainOverlays)
	store, update := a.rt.Data.Store, a.rt.Dispatch
	a.submitSessionDBWrite(func() {
		updated, err := store.Rename(context.Background(), id, trimmed)
		update(func() {
			if err != nil {
				if a.sessionList.Rename == st {
					st.Saving = false
					st.ErrText = err.Error()
					a.signals.Notify(kit.DomainOverlays)
				}
				return
			}
			a.patchSessionSummary(updated.ID, func(cur *session.Summary) { cur.Title, cur.TitleEdited = updated.Title, updated.TitleEdited })
			if a.hostBridge.RefreshTray != nil {
				a.hostBridge.RefreshTray()
			}
			if a.sessionList.Rename == st {
				a.sessionList.Rename = nil
				a.clearSessionConfirmTarget(win)
			}
			a.signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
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
		if sum, ok := a.findSession(cid); ok && sum.ProjectID == "" && a.isChatWorkspacePath(sum.CWD) && !seenDirs[sum.CWD] {
			seenDirs[sum.CWD] = true
			chatDirs = append(chatDirs, sum.CWD)
		}
	}
	chatRootSnap, dataDirSnap := a.prefs.ChatWorkspaceRoot, a.dataDir()
	a.cleanupDeletedSessions(ids, nil)
	if len(chatDirs) > 0 {
		go state.CleanupChatWorkspaces(chatRootSnap, dataDirSnap, chatDirs, removeChatWorkspace)
	}
	if a.rt == nil || a.rt.Data == nil || a.rt.Data.Store == nil {
		if a.host.ForgetSessionScratchAsync != nil {
			a.host.ForgetSessionScratchAsync(ids...)
		}
		return
	}
	a.deleteSessionTreeAsync(id, ids)
}

func (a *view) pruneDeletedHistory(removed map[string]bool) {
	hist := *a.history
	histIdx := *a.historyIdx
	cleaned := make([]string, 0, len(hist))
	newIdx := 0
	for i, id := range hist {
		if removed[id] {
			continue
		}
		if len(cleaned) > 0 && cleaned[len(cleaned)-1] == id {
			if i <= histIdx {
				newIdx = len(cleaned) - 1
			}
			continue
		}
		cleaned = append(cleaned, id)
		if i <= histIdx {
			newIdx = len(cleaned) - 1
		}
	}
	if len(cleaned) == 0 {
		cleaned = []string{""}
		newIdx = 0
	}
	*a.history = cleaned
	*a.historyIdx = min(max(0, newIdx), len(cleaned)-1)
}

func (a *view) historyStepTarget(delta int) (idx int, ok bool) {
	if delta == 0 {
		return 0, false
	}
	step := 1
	if delta < 0 {
		step = -1
	}
	hist := *a.history
	for i := *a.historyIdx + step; i >= 0 && i < len(hist); i += step {
		id := hist[i]
		if id == "" {
			return i, true
		}
		if _, exists := a.findSession(id); exists {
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
	newView(a, h).stopSessionSteward(sid)
}

func (a *view) stopSessionSteward(sid string) {
	if a == nil || a.rt == nil || a.rt.Data == nil || a.rt.Data.Store == nil {
		return
	}
	rt, store := a.rt, a.rt.Data.Store
	a.submitSessionDBWrite(func() {
		updated, err := store.StopSteward(context.Background(), sid)
		rt.PostUI(func() {
			if err != nil {
				a.pushToast(ui.Toast{Title: err.Error(), Type: "error"})
				return
			}
			a.replaceSessionSummary(updated)
			a.signals.Notify(kit.DomainChat, kit.DomainPlugins, kit.DomainSidebar)
		})
	})
}
