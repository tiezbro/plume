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
	descendants := session.DescendantIDs(a.sessions(), sum.ID)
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

func (a *view) reportSessionWriteErr(errText string, reload bool, domains ...kit.UIDomain) {
	*a.errorText = errText
	a.pushToast(ui.Toast{Title: errText, Type: "error"})
	if reload && a.host.ReloadSessions != nil {
		a.host.ReloadSessions()
	}
	a.signals.Notify(domains...)
}

func (a *view) setSessionPinned(id string, pinned bool) {
	prev, hadPrev := a.findSession(id)
	if !hadPrev {
		return
	}
	a.patchSummary(id, func(cur *session.Summary) { cur.Pinned = pinned })
	a.dismissSidebarHoverCard()
	doneMsg := locales.SessionMenuUnpinnedToast()
	if pinned {
		doneMsg = locales.SessionMenuPinnedToast()
	}
	if a.rt == nil || a.rt.Data == nil || a.rt.Data.Store == nil {
		a.signals.Notify(kit.DomainSidebar)
		a.pushToast(ui.Toast{Title: doneMsg, Type: "success"})
		return
	}
	gen := nextMutationGen(&a.host.pinnedGen, id)
	store := a.rt.Data.Store
	revert := func(errText string, reload bool) {
		if a.host.pinnedGen[id] == gen {
			a.patchSummary(id, func(cur *session.Summary) { cur.Pinned = prev.Pinned })
		}
		a.reportSessionWriteErr(errText, reload, kit.DomainSidebar, kit.DomainOverlays)
	}
	finish := func(updated session.Summary, err error) {
		if a.host.pinnedGen[id] != gen {
			return
		}
		if err != nil {
			revert(err.Error(), true)
			return
		}
		if !a.patchSummary(updated.ID, func(cur *session.Summary) { cur.Pinned = updated.Pinned }) {
			return
		}
		a.signals.Notify(kit.DomainSidebar)
		a.pushToast(ui.Toast{Title: doneMsg, Type: "success"})
	}
	accepted := state.SubmitSessionWrite(a.rt, func() (session.Summary, error) {
		return store.SetPinned(context.Background(), id, pinned)
	}, finish)
	if !accepted {
		revert(context.Canceled.Error(), false)
		return
	}
	if a.rt.HasDispatch() {
		a.signals.Notify(kit.DomainSidebar)
	}
}

func (a *view) setSessionUnread(id string, unread bool) {
	a.setSessionUnreadWithToast(id, unread, false)
}

func (a *view) setSessionUnreadWithToast(id string, unread, notifySuccess bool) {
	prev, hadPrev := a.findSession(id)
	if !hadPrev {
		return
	}
	a.patchSummary(id, func(cur *session.Summary) { cur.Unread = unread })
	doneMsg := locales.SessionMenuMarkedReadToast()
	if unread {
		doneMsg = locales.SessionMenuMarkedUnreadToast()
	}
	if a.rt == nil || a.rt.Data == nil || a.rt.Data.Store == nil {
		a.signals.Notify(kit.DomainSidebar)
		if notifySuccess {
			a.pushToast(ui.Toast{Title: doneMsg, Type: "success"})
		}
		return
	}
	gen := nextMutationGen(&a.host.unreadGen, id)
	store := a.rt.Data.Store
	revert := func(errText string, reload bool) {
		if a.host.unreadGen[id] == gen {
			a.patchSummary(id, func(cur *session.Summary) { cur.Unread = prev.Unread })
		}
		a.reportSessionWriteErr(errText, reload, kit.DomainSidebar, kit.DomainOverlays)
	}
	finish := func(updated session.Summary, err error) {
		if a.host.unreadGen[id] != gen {
			return
		}
		if err != nil {
			revert(err.Error(), true)
			return
		}
		if !a.patchSummary(updated.ID, func(cur *session.Summary) { cur.Unread = updated.Unread }) {
			return
		}
		a.signals.Notify(kit.DomainSidebar)
		if notifySuccess {
			a.pushToast(ui.Toast{Title: doneMsg, Type: "success"})
		}
	}
	accepted := state.SubmitSessionWrite(a.rt, func() (session.Summary, error) {
		return store.SetUnread(context.Background(), id, unread)
	}, finish)
	if !accepted {
		revert(context.Canceled.Error(), false)
		return
	}
	if a.rt.HasDispatch() {
		a.signals.Notify(kit.DomainSidebar)
	}
}

func (a *view) setSessionArchived(id string, archived bool) {
	prev, exists := a.findSession(id)
	if !exists || a.sessionList.PendingDeletes[id] {
		return
	}
	a.patchSummary(id, func(cur *session.Summary) { cur.Archived = archived })
	if a.rt == nil || a.rt.Data == nil || a.rt.Data.Store == nil {
		change := session.ArchiveChange{Summary: prev, WasArchived: prev.Archived}
		change.Archived = archived
		a.applyArchiveTransition(change)
		return
	}
	store := a.rt.Data.Store
	gen := nextMutationGen(&a.host.archivedGen, id)
	revert := func(err error, reload bool) {
		a.patchSummary(id, func(cur *session.Summary) { cur.Archived = prev.Archived })
		a.reportSessionWriteErr(err.Error(), reload, kit.DomainSidebar, kit.DomainOverlays)
	}
	accepted := state.SubmitSessionWrite(a.rt, func() (session.ArchiveChange, error) {
		return store.SetArchived(context.Background(), id, archived)
	}, func(change session.ArchiveChange, err error) {
		if a.host.archivedGen[id] != gen {
			return
		}
		if err != nil {
			revert(err, true)
			return
		}
		if !a.patchSummary(id, func(cur *session.Summary) { cur.Archived = change.Archived }) {
			return
		}
		a.signals.Batch(func() { a.applyArchiveTransition(change) })
	})
	if !accepted {
		revert(context.Canceled, false)
		return
	}
	if a.rt.HasDispatch() {
		a.signals.Notify(kit.DomainSidebar)
	}
}

func (a *view) applyArchiveTransition(change session.ArchiveChange) {
	id, projID := change.ID, change.ProjectID
	archived, wasArchived := change.Archived, change.WasArchived
	if archived {
		a.dismissSidebarHoverCard()
		if !wasArchived && a.currentID() == id {
			a.savePaneDraft(a.activePane())
		}
		// 归档不取消正在运行的当前轮（允许后台轮次自然收尾落库），仅对父会话及直接子会话结清未读来信与广播归档事件。
		ids := append(a.collectDirectTreeIDs(id), change.ChildIDs...)
		a.applyArchivedLocalForIDs(ids, wasArchived)
		if !wasArchived && projID != "" && a.prefs.CollapseProjectOnArchive {
			hasRemaining := false
			for _, item := range a.sessions() {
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
			a.replaceCurrentHistory(id, "")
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
}

// ApplyCommittedArchive 在主线程复用归档生命周期，不重复写入已由插件提交的会话。
func ApplyCommittedArchive(app *state.App, host *Host, change session.ArchiveChange) {
	a := newView(app, host)
	a.patchSummary(change.ID, func(row *session.Summary) { row.Archived = change.Archived })
	if change.Archived != change.WasArchived {
		a.signals.Batch(func() { a.applyArchiveTransition(change) })
	}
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
	closeRename := func() {
		if a.sessionList.Rename == st {
			st.Saving = false
			a.sessionList.Rename = nil
			a.clearSessionConfirmTarget(win)
			a.signals.Notify(kit.DomainOverlays)
		}
	}
	if _, exists := a.findSession(id); !exists {
		closeRename()
		return
	}
	gen := nextMutationGen(&a.host.renameGen, id)
	finish := func(updated session.Summary, err error) {
		if a.host.renameGen[id] != gen {
			closeRename()
			return
		}
		if err != nil {
			if a.sessionList.Rename == st {
				st.Saving = false
				st.ErrText = err.Error()
				a.signals.Notify(kit.DomainOverlays)
			}
			return
		}
		closeRename()
		if !a.patchSummary(id, func(cur *session.Summary) {
			cur.Title = updated.Title
			cur.TitleEdited = updated.TitleEdited
		}) {
			return
		}
		if a.hostBridge.RefreshTray != nil {
			a.hostBridge.RefreshTray()
		}
		a.signals.Notify(kit.DomainSidebar)
	}
	if a.rt == nil || a.rt.Data == nil || a.rt.Data.Store == nil {
		finish(session.Summary{Title: trimmed, TitleEdited: true}, nil)
		return
	}
	st.Saving = true
	st.ErrText = ""
	a.signals.Notify(kit.DomainOverlays)
	store := a.rt.Data.Store
	accepted := state.SubmitSessionWrite(a.rt, func() (session.Summary, error) {
		return store.Rename(context.Background(), id, trimmed)
	}, finish)
	if !accepted {
		finish(session.Summary{}, context.Canceled)
		a.reportSessionWriteErr(context.Canceled.Error(), false, kit.DomainOverlays)
	}
}

// StopSessionSteward 将单个会话退回普通模式，串行落盘并同步所有窗口的会话摘要。
func StopSessionSteward(a *state.App, h *Host, sid string) {
	newView(a, h).stopSessionSteward(sid)
}

func (a *view) stopSessionSteward(sid string) {
	if a == nil || a.rt == nil || a.rt.Data == nil || a.rt.Data.Store == nil {
		return
	}
	prev, exists := a.findSession(sid)
	if !exists {
		return
	}
	prevSteward := prev.Steward
	gen := nextMutationGen(&a.host.stewardGen, sid)
	store := a.rt.Data.Store
	finish := func(updated session.Summary, err error) {
		if a.host.stewardGen[sid] != gen {
			return
		}
		if err != nil {
			a.reportSessionWriteErr(err.Error(), true, kit.DomainOverlays)
			return
		}
		cur, ok := a.findSession(sid)
		if !ok {
			return
		}
		// 若等待期间会话已被重新认领（当前代管插件与发起停止前不一致），拦截迟到回包避免误清最新代管态。
		if cur.Steward != prevSteward && cur.Steward != "" {
			return
		}
		if !a.patchSummary(updated.ID, func(target *session.Summary) { target.Steward = updated.Steward }) {
			return
		}
		a.signals.Notify(kit.DomainChat, kit.DomainPlugins, kit.DomainSidebar)
	}
	accepted := state.SubmitSessionWrite(a.rt, func() (session.Summary, error) {
		return store.StopSteward(context.Background(), sid)
	}, finish)
	if !accepted {
		a.reportSessionWriteErr(context.Canceled.Error(), false, kit.DomainOverlays)
	}
}
