// sidebar_session_actions.go 处理会话置顶、未读、归档、重命名、删除与历史前后步进状态操作。
package sessions

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/infra/locales"
)

func (a *view) openSessionMenuAtAnchor(sessionID, anchorKey string) {
	a.app.MainWindow().CloseTransientPopovers()
	a.app.SessionList.Menu = &state.SessionMenuState{SessionID: sessionID, AnchorKey: anchorKey, WindowID: state.MainWindowID}
	a.app.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
}

func (a *view) openSessionMenuBelowAnchor(sessionID string) {
	win := a.app.CurrentWindow()
	win.CloseTransientPopovers()
	a.app.SessionList.Menu = &state.SessionMenuState{SessionID: sessionID, BelowAnchor: true, WindowID: win.WindowID}
	a.app.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
}

func (a *view) openSessionMenuAtPoint(sessionID string, pt ui.Point) {
	a.openSessionMenuAtPointForRow(sessionID, "", pt)
}

func (a *view) openSessionMenuAtPointForRow(sessionID, anchorKey string, pt ui.Point) {
	win := a.app.CurrentWindow()
	win.CloseTransientPopovers()
	a.app.SessionList.Menu = &state.SessionMenuState{
		SessionID: sessionID, AnchorKey: anchorKey, FromPoint: true, Point: pt, WindowID: win.WindowID,
	}
	a.app.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
}

func (a *view) setSessionConfirmTarget(popoutPaneID, sessionID string) *state.WindowScope {
	if popoutPaneID != "" {
		popWin := a.app.WindowForPaneID(popoutPaneID)
		popWin.SetConfirmTarget(popoutPaneID, sessionID)
		popWin.SyncConfirmDialogSignals()
		return popWin
	}
	mainWin := a.app.MainWindow()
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
	a.app.CloseSessionMenu()
	win := a.setSessionConfirmTarget(popoutPaneID, sum.ID)
	a.app.SessionList.Rename = &state.SessionRenameState{SessionID: sum.ID, WindowID: win.WindowID, Draft: sum.Title}
	a.app.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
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
	a.app.CloseSessionMenu()
	win := a.setSessionConfirmTarget(popoutPaneID, sum.ID)
	title := sum.Title
	if title == "" {
		title = locales.TrayNewSessionFallback()
	}
	count := sum.MessageCount
	if v := a.app.Views[sum.ID]; v != nil && len(v.Messages) > count {
		count = len(v.Messages)
	}
	descendants := session.DescendantIDs(a.app.Sessions, sum.ID)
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
	if a.app.RT != nil && a.app.RT.LifeCtx != nil {
		baseCtx = a.app.RT.LifeCtx
	}
	coord := a.host.Worktree
	sid := sum.ID
	cwd := sum.CWD
	checkChatWS := sum.ProjectID == "" && a.app.IsChatWorkspacePath(cwd)
	// 先在 UI 主线程截取原生 delete_note 轻槽位不可变快照，再将纯 RPC 探测交由后台执行，防止跨线程读写 pluginsurface.State。
	var (
		immediateNote stateplugins.SessionDeleteNote
		hasImmediate  bool
		probeRPC      func() (stateplugins.SessionDeleteNote, bool)
	)
	if a.host.PrepareDeleteWarning != nil {
		immediateNote, hasImmediate, probeRPC = a.host.PrepareDeleteWarning(sid)
		if hasImmediate {
			var immRes sessionDeleteProbeResult
			mergeDeleteNoteIntoResult(&immRes, immediateNote)
			if immRes.hasWorktree {
				delState.HasWorktree = true
				if delState.WorktreeBranch == "" {
					delState.WorktreeBranch = immRes.worktreeBranch
				}
				if immRes.worktreeUnmerged > delState.WorktreeUnmerged {
					delState.WorktreeUnmerged = immRes.worktreeUnmerged
				}
				delState.WorktreeUncommitted = append(delState.WorktreeUncommitted, immRes.worktreeUncommitted...)
			}
		}
	}
	// 无头同步测试未绑定异步派发器时沿用内联探测，运行态则交由受控后台协程探测后切回 UI 线程原位回填。
	if a.app.RT == nil || a.app.RT.DispatchFn() == nil {
		applySessionDeleteProbeResult(delState, probeSessionDeleteRisk(baseCtx, coord, immediateNote, hasImmediate, probeRPC, sid, checkChatWS, cwd))
		a.app.SessionList.ConfirmDelete = delState
		a.app.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
		return
	}
	delState.Probing = true
	a.app.SessionList.ConfirmDelete = delState
	a.app.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
	rt := a.app.RT
	rt.Spawn(func() {
		res := probeSessionDeleteRisk(baseCtx, coord, immediateNote, hasImmediate, probeRPC, sid, checkChatWS, cwd)
		rt.PostUI(func() {
			if a.app.SessionList.ConfirmDelete != delState {
				return
			}
			if applySessionDeleteProbeResult(delState, res) {
				delState.RiskRev++
			}
			delState.Probing = false
			a.app.Signals.Notify(kit.DomainOverlays)
		})
	})
}

func mergeDeleteNoteIntoResult(res *sessionDeleteProbeResult, note stateplugins.SessionDeleteNote) {
	seen := make(map[string]bool, len(res.worktreeUncommitted))
	for _, f := range res.worktreeUncommitted {
		seen[f] = true
	}
	addFiles := func(files []string) {
		for _, f := range files {
			if f != "" && !seen[f] {
				seen[f] = true
				res.worktreeUncommitted = append(res.worktreeUncommitted, f)
			}
		}
	}
	if len(note.Uncommitted) > 0 || note.Unmerged > 0 || strings.TrimSpace(note.Branch) != "" {
		res.hasWorktree = true
		if res.worktreeBranch == "" && strings.TrimSpace(note.Branch) != "" {
			res.worktreeBranch = strings.TrimSpace(note.Branch)
		}
		if note.Unmerged > res.worktreeUnmerged {
			res.worktreeUnmerged = note.Unmerged
		}
		addFiles(note.Uncommitted)
		return
	}
	label := strings.TrimSpace(note.Title)
	if label == "" {
		label = strings.TrimSpace(note.PluginID)
	}
	detail := strings.TrimSpace(note.Detail)
	if label != "" || detail != "" {
		res.hasWorktree = true
		if res.worktreeBranch == "" {
			res.worktreeBranch = label
		}
		if detail != "" {
			addFiles([]string{detail})
		}
	}
}

func probeSessionDeleteRisk(
	baseCtx context.Context,
	coord *worktree.Coordinator,
	immediateNote stateplugins.SessionDeleteNote,
	hasImmediate bool,
	probeRPC func() (stateplugins.SessionDeleteNote, bool),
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
	if hasImmediate {
		mergeDeleteNoteIntoResult(&res, immediateNote)
	} else if probeRPC != nil {
		if note, ok := probeRPC(); ok {
			mergeDeleteNoteIntoResult(&res, note)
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
	a.app.ErrorText = errText
	a.app.PushToast(ui.Toast{Title: errText, Type: "error"})
	if reload && a.host.ReloadSessions != nil {
		a.host.ReloadSessions()
	}
	a.app.Signals.Notify(domains...)
}

func (a *view) setSessionPinned(id string, pinned bool) {
	prev, hadPrev := a.app.FindSession(id)
	if !hadPrev {
		return
	}
	a.app.PatchSessionSummary(id, func(cur *session.Summary) { cur.Pinned = pinned })
	a.app.DismissSidebarHoverCard()
	doneMsg := locales.SessionMenuUnpinnedToast()
	if pinned {
		doneMsg = locales.SessionMenuPinnedToast()
	}
	if a.app.RT == nil || a.app.RT.Data == nil || a.app.RT.Data.Store == nil {
		a.app.Signals.Notify(kit.DomainSidebar)
		a.app.PushToast(ui.Toast{Title: doneMsg, Type: "success"})
		return
	}
	gen := nextMutationGen(&a.host.pinnedGen, id)
	store := a.app.RT.Data.Store
	revert := func(errText string, reload bool) {
		if a.host.pinnedGen[id] == gen {
			a.app.PatchSessionSummary(id, func(cur *session.Summary) { cur.Pinned = prev.Pinned })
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
		if !a.app.PatchSessionSummary(updated.ID, func(cur *session.Summary) { cur.Pinned = updated.Pinned }) {
			return
		}
		a.app.Signals.Notify(kit.DomainSidebar)
		a.app.PushToast(ui.Toast{Title: doneMsg, Type: "success"})
	}
	accepted := state.SubmitSessionWrite(a.app.RT, func() (session.Summary, error) {
		return store.SetPinned(context.Background(), id, pinned)
	}, finish)
	if !accepted {
		revert(context.Canceled.Error(), false)
		return
	}
	if a.app.RT.HasDispatch() {
		a.app.Signals.Notify(kit.DomainSidebar)
	}
}

func (a *view) setSessionUnread(id string, unread bool) {
	a.setSessionUnreadWithToast(id, unread, false)
}

func (a *view) setSessionUnreadWithToast(id string, unread, notifySuccess bool) {
	prev, hadPrev := a.app.FindSession(id)
	if !hadPrev {
		return
	}
	a.app.PatchSessionSummary(id, func(cur *session.Summary) { cur.Unread = unread })
	doneMsg := locales.SessionMenuMarkedReadToast()
	if unread {
		doneMsg = locales.SessionMenuMarkedUnreadToast()
	}
	if a.app.RT == nil || a.app.RT.Data == nil || a.app.RT.Data.Store == nil {
		a.app.Signals.Notify(kit.DomainSidebar)
		if notifySuccess {
			a.app.PushToast(ui.Toast{Title: doneMsg, Type: "success"})
		}
		return
	}
	gen := nextMutationGen(&a.host.unreadGen, id)
	store := a.app.RT.Data.Store
	revert := func(errText string, reload bool) {
		if a.host.unreadGen[id] == gen {
			a.app.PatchSessionSummary(id, func(cur *session.Summary) { cur.Unread = prev.Unread })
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
		if !a.app.PatchSessionSummary(updated.ID, func(cur *session.Summary) { cur.Unread = updated.Unread }) {
			return
		}
		a.app.Signals.Notify(kit.DomainSidebar)
		if notifySuccess {
			a.app.PushToast(ui.Toast{Title: doneMsg, Type: "success"})
		}
	}
	accepted := state.SubmitSessionWrite(a.app.RT, func() (session.Summary, error) {
		return store.SetUnread(context.Background(), id, unread)
	}, finish)
	if !accepted {
		revert(context.Canceled.Error(), false)
		return
	}
	if a.app.RT.HasDispatch() {
		a.app.Signals.Notify(kit.DomainSidebar)
	}
}

func (a *view) setSessionArchived(id string, archived bool) {
	prev, exists := a.app.FindSession(id)
	if !exists || a.app.SessionList.PendingDeletes[id] {
		return
	}
	a.app.PatchSessionSummary(id, func(cur *session.Summary) { cur.Archived = archived })
	if a.app.RT == nil || a.app.RT.Data == nil || a.app.RT.Data.Store == nil {
		change := session.ArchiveChange{Summary: prev, WasArchived: prev.Archived}
		change.Archived = archived
		a.applyArchiveTransition(change)
		return
	}
	store := a.app.RT.Data.Store
	gen := nextMutationGen(&a.host.archivedGen, id)
	revert := func(err error, reload bool) {
		a.app.PatchSessionSummary(id, func(cur *session.Summary) { cur.Archived = prev.Archived })
		a.reportSessionWriteErr(err.Error(), reload, kit.DomainSidebar, kit.DomainOverlays)
	}
	accepted := state.SubmitSessionWrite(a.app.RT, func() (session.ArchiveChange, error) {
		return store.SetArchived(context.Background(), id, archived)
	}, func(change session.ArchiveChange, err error) {
		if a.host.archivedGen[id] != gen {
			return
		}
		if err != nil {
			revert(err, true)
			return
		}
		if !a.app.PatchSessionSummary(id, func(cur *session.Summary) { cur.Archived = change.Archived }) {
			return
		}
		a.app.Signals.Batch(func() { a.applyArchiveTransition(change) })
	})
	if !accepted {
		revert(context.Canceled, false)
		return
	}
	if a.app.RT.HasDispatch() {
		a.app.Signals.Notify(kit.DomainSidebar)
	}
}

func (a *view) applyArchiveTransition(change session.ArchiveChange) {
	id, projID := change.ID, change.ProjectID
	archived, wasArchived := change.Archived, change.WasArchived
	if archived {
		a.app.DismissSidebarHoverCard()
		if !wasArchived && a.app.CurrentID == id {
			a.app.SavePaneDraft(a.app.ActivePane())
		}
		// 归档不取消正在运行的当前轮（允许后台轮次自然收尾落库），仅对父会话及直接子会话结清未读来信与广播归档事件。
		ids := append(a.collectDirectTreeIDs(id), change.ChildIDs...)
		a.applyArchivedLocalForIDs(ids, wasArchived)
		if !wasArchived && projID != "" && a.app.Prefs.CollapseProjectOnArchive {
			hasRemaining := false
			for _, item := range a.app.Sessions {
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
		if !wasArchived && a.app.CurrentID == id {
			a.app.ReplaceCurrentHistory(id, "")
			if a.host.ResetActiveSession != nil {
				a.host.ResetActiveSession()
			} else {
				a.clearActivePaneIfMatch(id)
				a.app.CommitActiveSession("")
				a.app.RestorePaneDraft(a.app.ActivePane())
				a.app.Composer.WelcomeShown++
			}
		}
	} else if wasArchived {
		a.notifySessionUnarchivedIfUnwired(id)
	}
	if a.app.Host.RefreshTray != nil {
		a.app.Host.RefreshTray()
	}
	a.app.Signals.Notify(kit.DomainSidebar, kit.DomainChat, kit.DomainSettings, kit.DomainOverlays)
}

// ApplyCommittedArchive 在主线程复用归档生命周期，不重复写入已由插件提交的会话。
func ApplyCommittedArchive(app *state.App, host *Host, change session.ArchiveChange) {
	a := newView(app, host)
	a.app.PatchSessionSummary(change.ID, func(row *session.Summary) { row.Archived = change.Archived })
	if change.Archived != change.WasArchived {
		a.app.Signals.Batch(func() { a.applyArchiveTransition(change) })
	}
}

func (a *view) submitSessionRenameFor(win *state.WindowScope) {
	st := a.app.SessionList.Rename
	if st == nil || st.Saving {
		return
	}
	trimmed := strings.TrimSpace(st.Draft)
	if trimmed == "" {
		return
	}
	id := st.SessionID
	closeRename := func() {
		if a.app.SessionList.Rename == st {
			st.Saving = false
			a.app.SessionList.Rename = nil
			a.clearSessionConfirmTarget(win)
			a.app.Signals.Notify(kit.DomainOverlays)
		}
	}
	if _, exists := a.app.FindSession(id); !exists {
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
			if a.app.SessionList.Rename == st {
				st.Saving = false
				st.ErrText = err.Error()
				a.app.Signals.Notify(kit.DomainOverlays)
			}
			return
		}
		closeRename()
		if !a.app.PatchSessionSummary(id, func(cur *session.Summary) {
			cur.Title = updated.Title
			cur.TitleEdited = updated.TitleEdited
		}) {
			return
		}
		if a.app.Host.RefreshTray != nil {
			a.app.Host.RefreshTray()
		}
		a.app.Signals.Notify(kit.DomainSidebar)
	}
	if a.app.RT == nil || a.app.RT.Data == nil || a.app.RT.Data.Store == nil {
		finish(session.Summary{Title: trimmed, TitleEdited: true}, nil)
		return
	}
	st.Saving = true
	st.ErrText = ""
	a.app.Signals.Notify(kit.DomainOverlays)
	store := a.app.RT.Data.Store
	accepted := state.SubmitSessionWrite(a.app.RT, func() (session.Summary, error) {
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
	if a == nil || a.app.RT == nil || a.app.RT.Data == nil || a.app.RT.Data.Store == nil {
		return
	}
	prev, exists := a.app.FindSession(sid)
	if !exists {
		return
	}
	prevSteward := prev.Steward
	gen := nextMutationGen(&a.host.stewardGen, sid)
	store := a.app.RT.Data.Store
	finish := func(updated session.Summary, err error) {
		if a.host.stewardGen[sid] != gen {
			return
		}
		if err != nil {
			a.reportSessionWriteErr(err.Error(), true, kit.DomainOverlays)
			return
		}
		cur, ok := a.app.FindSession(sid)
		if !ok {
			return
		}
		// 若等待期间会话已被重新认领（当前代管插件与发起停止前不一致），拦截迟到回包避免误清最新代管态。
		if cur.Steward != prevSteward && cur.Steward != "" {
			return
		}
		if !a.app.PatchSessionSummary(updated.ID, func(target *session.Summary) { target.Steward = updated.Steward }) {
			return
		}
		a.app.Signals.Notify(kit.DomainChat, kit.DomainPlugins, kit.DomainSidebar)
	}
	accepted := state.SubmitSessionWrite(a.app.RT, func() (session.Summary, error) {
		return store.StopSteward(context.Background(), sid)
	}, finish)
	if !accepted {
		a.reportSessionWriteErr(context.Canceled.Error(), false, kit.DomainOverlays)
	}
}
