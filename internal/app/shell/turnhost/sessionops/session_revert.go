// session_revert.go 承接按目标会话作用域化的快捷撤回、撤回确认、写库失败草稿回滚与截断重发编排。
package sessionops

import (
	"context"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	deskmedia "plume/internal/app/desktop/media"
	deskwin "plume/internal/app/desktop/windows"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

// RequestRevertMessageSimpleFor 处理无文件变更的快捷撤回：最后一条立即确认，更早消息打开确认框。
func RequestRevertMessageSimpleFor(
	a *state.App,
	sessionID string,
	msg *state.ChatMessage,
	isLastUser bool,
	confirmFn func(),
) {
	view := ResolveViewForMessage(a, sessionID, msg)
	if view == nil || view.Disposed || view.Id == "" || view.Cancel != nil || view.Truncating || view.Compacting || msg == nil || !msg.Mine || msg.Seq < 0 {
		return
	}
	if isLastUser {
		win := a.CurrentWindow()
		win.Confirms.Revert = &state.RevertConfirmState{
			SessionID: view.Id,
			Seq:       msg.Seq,
			Restore:   msg.Text,
		}
		if confirmFn != nil {
			confirmFn()
		}
		return
	}
	OpenRevertConfirmFor(a, view.Id, msg)
}

// OpenRevertConfirmFor 打开绑定至目标会话的撤回二次确认弹窗。
func OpenRevertConfirmFor(a *state.App, sessionID string, msg *state.ChatMessage) {
	view := ResolveViewForMessage(a, sessionID, msg)
	if view == nil || view.Disposed || view.Id == "" || view.Cancel != nil || view.Truncating || view.Compacting || msg == nil || !msg.Mine || msg.Seq < 0 {
		return
	}
	preview := strings.TrimSpace(msg.SpokenText())
	if r := []rune(preview); len(r) > 60 {
		preview = string(r[:60]) + "…"
	}
	win := a.CurrentWindow()
	win.Confirms.Revert = &state.RevertConfirmState{
		SessionID: view.Id,
		Seq:       msg.Seq,
		Preview:   preview,
		Restore:   msg.Text,
	}
	win.SyncConfirmDialogSignals()
	a.Signals.Notify(kit.DomainOverlays)
}

// ConfirmRevertMessage 执行撤回确认：仅向目标会话恢复草稿，截断写库失败时按会话精确回滚内存与草稿。
func ConfirmRevertMessage(a *state.App) {
	if a == nil {
		return
	}
	win := a.CurrentWindow()
	if win == nil || win.Confirms.Revert == nil {
		return
	}
	st := win.Confirms.Revert
	win.Confirms.Revert = nil
	win.ClearConfirmTarget()
	win.SyncConfirmDialogSignals()
	a.Signals.Notify(kit.DomainOverlays)
	view := a.Views[st.SessionID]
	if view == nil || view.Disposed || view.Cancel != nil || view.Truncating || view.Compacting || a.RT.Data.Store == nil {
		return
	}
	view.Truncating = true
	prevMessages := append([]*state.ChatMessage(nil), view.Messages...)
	prevDraft := a.SnapshotSessionDraft(st.SessionID)
	kept := make([]*state.ChatMessage, 0, len(view.Messages))
	var targetMsg *state.ChatMessage
	for _, m := range view.Messages {
		if m.Seq == st.Seq {
			targetMsg = m
		}
		if m.Seq >= 0 && m.Seq < st.Seq {
			kept = append(kept, m)
		}
	}
	view.Messages = kept
	restoredDraft, restoredAtts := deskmedia.RestoreAttachmentsFromMessage(a, targetMsg)
	if targetMsg == nil {
		restoredDraft = st.Restore
	}
	RestoreSessionDraft(a, st.SessionID, restoredDraft, restoredAtts, true)
	a.Signals.Notify(kit.DomainChat)
	restoredSnap := state.SessionDraft{
		Text:        restoredDraft,
		Attachments: append([]state.PendingAttachment(nil), restoredAtts...),
		Quotes:      append([]state.DraftQuote(nil), prevDraft.Quotes...),
	}

	truncateHistory(a, view, st.Seq, historyEdit{
		rollback: func() {
			view.Messages = prevMessages
			rollbackRevertedDraft(a, st.SessionID, restoredSnap, prevDraft)
			a.Signals.Notify(kit.DomainComposer)
		},
		failureMessage: locales.AppRevertFailedToast,
	})
}

func rollbackRevertedDraft(a *state.App, sid string, restored, prev state.SessionDraft) {
	cur := a.SnapshotSessionDraft(sid)
	target := a.MainDraftPane(sid)
	if target != nil && target.Composer.PendingDraftSet {
		cur.Text = target.Composer.PendingDraft
	}
	if cur.Text != restored.Text || !slices.Equal(cur.Attachments, restored.Attachments) || !state.DraftQuotesEqual(cur.Quotes, restored.Quotes) {
		return
	}
	a.UpdateSessionDraft(sid, prev)
	if target != nil {
		target.Composer.AttachmentChips.Reset()
		target.Composer.QuoteChips.Reset()
	}
}

// TruncateAndRunTurn 原子截断目标会话记录并启动新回合；写库失败时完整回滚内存消息。
func TruncateAndRunTurn(
	a *state.App,
	view *state.SessionView,
	fromSeq int,
	text string,
	images []llm.Content,
	model state.ComposerModel,
	startTurn StartTurnFn,
	fileRefs ...llm.FileAttachment,
) {
	TruncateAndRunTurnWithHook(a, view, fromSeq, text, images, model, startTurn, nil, fileRefs...)
}

// TruncateAndRunTurnWithHook 原子截断目标会话记录并启动新回合；写库成功后回调 onTruncated 通知外部状态清理，写库失败时完整回滚内存消息。
func TruncateAndRunTurnWithHook(
	a *state.App,
	view *state.SessionView,
	fromSeq int,
	text string,
	images []llm.Content,
	model state.ComposerModel,
	startTurn StartTurnFn,
	onTruncated func(sessionID string),
	fileRefs ...llm.FileAttachment,
) {
	if a == nil || a.RT.Data.Store == nil || view == nil || view.Disposed || view.Truncating || view.Compacting || view.Cancel != nil {
		return
	}
	view.Truncating = true
	prevMessages := append([]*state.ChatMessage(nil), view.Messages...)
	kept := make([]*state.ChatMessage, 0, len(view.Messages))
	for _, m := range view.Messages {
		if m.Seq >= 0 && m.Seq < fromSeq {
			kept = append(kept, m)
		}
	}
	view.Messages = kept
	a.Signals.Notify(kit.DomainChat)
	truncateHistory(a, view, fromSeq, historyEdit{
		onTruncated: onTruncated,
		rollback:    func() { view.Messages = prevMessages },
		afterCommit: func() {
			if startTurn != nil {
				startTurn(view, text, images, false, model, fileRefs...)
			}
		},
		failureMessage: locales.AppHistoryUpdateFailedToast,
	})
}

// TruncateForResend 在模型选择写入之后截断历史，成功后才允许裁剪内存和重发。
func TruncateForResend(a *state.App, view *state.SessionView, seq int, success func()) {
	view.Truncating = true
	truncateHistory(a, view, seq, historyEdit{afterCommit: success, failureMessage: locales.AppHistoryUpdateFailedToast})
}

func cloneTurnStop(stop *session.TurnStop) *session.TurnStop {
	if stop == nil {
		return nil
	}
	cp := *stop
	return &cp
}

// ApplyTruncatedHistory 在主线程合并截断实际改变的字段，保留等待期间的新标题、模型及侧栏属性，
// 并为视图 LastStop 与摘要 Stop 各自建立独立值拷贝，避免共享内部指针。
func ApplyTruncatedHistory(a *state.App, view *state.SessionView, updated session.Summary, ctxRec session.ContextRecord) {
	if view != nil {
		view.CompactionRuns = ctxRec.Runs
		view.ContextEstimate = ctxRec.Estimate
		view.LastStop = cloneTurnStop(updated.Stop)
	}
	if a == nil {
		return
	}
	a.PatchSessionSummary(updated.ID, func(row *session.Summary) {
		row.MessageCount = updated.MessageCount
		row.Stop = cloneTurnStop(updated.Stop)
		row.UpdatedAt = updated.UpdatedAt
	})
}

// historyEdit 区分普通撤回、立即重试和切模型重发各自的回滚与提交动作。
type historyEdit struct {
	onTruncated    func(string)
	rollback       func()
	afterCommit    func()
	failureMessage func(string) string
}

func truncateHistory(a *state.App, view *state.SessionView, fromSeq int, edit historyEdit) {
	if a.RT.Agent != nil && view.Id != "" {
		a.RT.Agent.DeliveryBus().CancelIdle(view.Id)
	}
	rt, store, sid := a.RT, a.RT.Data.Store, view.Id
	presets, lifeCtx := rt.Data.PromptPresets, rt.LifeCtx
	onTruncated := edit.onTruncated
	if onTruncated == nil && rt.Ext != nil {
		onTruncated = rt.Ext.OnSessionTruncated
	}
	fail := func(err error) {
		view.Truncating = false
		if edit.rollback != nil {
			edit.rollback()
		}
		a.Signals.Notify(kit.DomainChat)
		deskwin.NotifyPopoutWindows(a)
		a.PushToast(ui.Toast{Title: edit.failureMessage(err.Error()), Type: "error"})
	}
	run := func(async bool) {
		if lifeCtx != nil && lifeCtx.Err() != nil {
			return
		}
		updated, err := store.TruncateFrom(context.Background(), sid, fromSeq)
		var ctxRec session.ContextRecord
		if err == nil {
			if onTruncated != nil && sid != "" {
				onTruncated(sid)
			}
			ctxRec, _ = store.Context(context.Background(), sid)
			if updated.MessageCount == 0 && presets != nil {
				presets.Forget(sid)
			}
		}
		apply := func() {
			view.Truncating = false
			if view.Disposed || a.Views[sid] != view {
				return
			}
			if err != nil {
				fail(err)
				return
			}
			ApplyTruncatedHistory(a, view, updated, ctxRec)
			if view.Cancel == nil && edit.afterCommit != nil {
				edit.afterCommit()
			}
			a.Signals.Notify(kit.DomainChat, kit.DomainSidebar)
			deskwin.NotifyPopoutWindows(a)
		}
		if async {
			rt.Dispatch(apply)
		} else {
			apply()
		}
	}
	if !rt.HasDispatch() {
		rt.FlushDB()
		run(false)
		return
	}
	if !rt.Data.DBWriter.Submit(func() { run(true) }) {
		fail(context.Canceled)
	}
}
