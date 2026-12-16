// session_actions.go 承接按目标会话作用域化的视图定位、草稿恢复、续跑、重试、行内编辑与分叉编排。
package sessionops

import (
	"context"
	"strings"

	"github.com/egoist/mygo/ui"

	deskmedia "plume/internal/app/desktop/media"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

// StartTurnFn 定义启动目标会话单轮对话的壳层回调函数签名，返回 true 表示本轮已进入执行。
type StartTurnFn = func(view *state.SessionView, text string, images []llm.Content, isContinue bool, model state.ComposerModel, fileRefs ...llm.FileAttachment) bool

// TruncateAndRunFn 定义截断目标会话并重发单轮对话的壳层回调函数签名。
type TruncateAndRunFn = func(view *state.SessionView, fromSeq int, text string, images []llm.Content, model state.ComposerModel, fileRefs ...llm.FileAttachment)

// RequestEditResendFn 定义带文件变更预演的行内编辑重发回调签名，避免 sessionops 反向依赖 turnhost。
type RequestEditResendFn = func(a *state.App, sessionID string, msg *state.ChatMessage, editedText string, fallback TruncateAndRunFn)

// ResolveSessionView 按显式 sessionID 定位会话视图；显式传入非空 ID 时严格查找 a.Views[sessionID]，不回落到当前会话。
func ResolveSessionView(a *state.App, sessionID string) *state.SessionView {
	if a == nil {
		return nil
	}
	sid := strings.TrimSpace(sessionID)
	if sid != "" {
		if a.Views == nil {
			return nil
		}
		return a.Views[sid]
	}
	return a.CurrentView()
}

// ResolveViewForMessage 按显式 sessionID 或消息归属查找目标会话视图；显式传入非空 ID 时严格定位该会话。
func ResolveViewForMessage(a *state.App, sessionID string, msg *state.ChatMessage) *state.SessionView {
	if a == nil {
		return nil
	}
	if strings.TrimSpace(sessionID) != "" {
		return ResolveSessionView(a, sessionID)
	}
	cur := a.CurrentView()
	if msg == nil {
		return cur
	}
	if viewContainsMessage(cur, msg) {
		return cur
	}
	for _, v := range a.Views {
		if viewContainsMessage(v, msg) {
			return v
		}
	}
	return cur
}

func viewContainsMessage(view *state.SessionView, msg *state.ChatMessage) bool {
	if view == nil || msg == nil {
		return false
	}
	for _, m := range view.Messages {
		if m == msg {
			return true
		}
	}
	return false
}

// RestoreSessionDraft 将撤回或编辑排队恢复出的草稿写回目标会话，保留既有引用签并仅允许当前窗格获得焦点。
func RestoreSessionDraft(a *state.App, sessionID, text string, atts []state.PendingAttachment, focus bool) {
	if a == nil {
		return
	}
	draft := a.SnapshotSessionDraft(sessionID)
	RestoreSessionDraftWithQuotes(a, sessionID, text, atts, draft.Quotes, focus)
}

// RestoreSessionDraftWithQuotes 将发送失败或撤回恢复出的完整草稿（含文本、附件与引用签）写回目标会话。
func RestoreSessionDraftWithQuotes(
	a *state.App,
	sessionID, text string,
	atts []state.PendingAttachment,
	quotes []state.DraftQuote,
	focus bool,
) {
	if a == nil {
		return
	}
	draft := a.SnapshotSessionDraft(sessionID)
	draft.Text = text
	draft.Attachments = atts
	draft.Quotes = quotes
	a.UpdateSessionDraft(sessionID, draft)
	if target := a.MainDraftPane(sessionID); target != nil {
		composer := target.EnsureComposer()
		composer.InputHistoryCursor = -1
		composer.InputHistoryBackup = ""
		composer.AttachmentChips.Reset()
		composer.QuoteChips.Reset()
		if focus && a.IsActivePane(target) {
			if composer.InputHandle != (ui.Element{}) {
				composer.InputHandle.Focus()
			} else {
				composer.PendingFocus = true
			}
		}
	}
}

// ContinueSession 接着指定会话中断或失败的回复继续生成（供主窗、分屏与独立会话窗复用）。
func ContinueSession(a *state.App, sessionID string, startTurn StartTurnFn) {
	CarryOnSession(a, sessionID, "", startTurn)
}

// CarryOnSession 以界面合成续跑指令接着指定会话继续执行，不画成用户气泡（对齐 Electron carryOn）。
func CarryOnSession(a *state.App, sessionID, prompt string, startTurn StartTurnFn) {
	if a == nil || a.RT.Agent == nil || startTurn == nil {
		return
	}
	view := ResolveSessionView(a, sessionID)
	if view == nil || view.Disposed || view.Id == "" || view.Cancel != nil || view.Loading || view.Truncating || view.Compacting {
		return
	}
	model, ok := a.ModelForSession(view.Id)
	if !ok {
		return
	}
	startTurn(view, prompt, nil, true, model)
}

// RetryLastTurnFor 从指定会话最近一条用户消息重新发出。
func RetryLastTurnFor(a *state.App, sessionID string, truncateAndRun TruncateAndRunFn) {
	if a == nil || a.RT.Agent == nil || truncateAndRun == nil {
		return
	}
	view := ResolveSessionView(a, sessionID)
	if view == nil || view.Disposed || view.Id == "" || view.Cancel != nil || view.Loading || view.Truncating || view.Compacting {
		return
	}
	model, ok := a.ModelForSession(view.Id)
	if !ok {
		return
	}
	var lastUser *state.ChatMessage
	for i := len(view.Messages) - 1; i >= 0; i-- {
		if view.Messages[i].Mine && view.Messages[i].Seq >= 0 {
			lastUser = view.Messages[i]
			break
		}
	}
	if lastUser == nil {
		return
	}
	view.SaveTurnVersionBeforeRetry(lastUser.Seq)
	truncateAndRun(view, lastUser.Seq, lastUser.Text, lastUser.Images, model, lastUser.FileRefs...)
}

// BeginInlineEditFor 让指定会话的目标用户消息在气泡原地切换为内嵌编辑框。
func BeginInlineEditFor(a *state.App, sessionID string, msg *state.ChatMessage) {
	view := ResolveViewForMessage(a, sessionID, msg)
	if view == nil || view.Disposed || view.Cancel != nil || view.Truncating || view.Compacting || msg == nil || !msg.Mine || msg.Seq < 0 {
		return
	}
	for _, m := range view.Messages {
		m.InlineEditing = false
	}
	msg.InlineEditing = true
	msg.InlineEditDraft = msg.SpokenText()
	msg.InlineEditFocus = true
	if msg.InlineEditHandle != (ui.Element{}) {
		msg.InlineEditHandle.Focus()
	}
	if a != nil {
		a.Signals.Notify(kit.DomainChat)
	}
}

// CancelInlineEdit 退出指定消息的原地编辑态并清空临时编辑草稿。
func CancelInlineEdit(msg *state.ChatMessage) {
	if msg == nil {
		return
	}
	msg.InlineEditing = false
	msg.InlineEditDraft = ""
}

// SubmitInlineEditFor 提交指定会话的用户气泡原地编辑，使用目标会话模型截断重发或弹出连文件撤回确认。
func SubmitInlineEditFor(
	a *state.App,

	sessionID string,
	msg *state.ChatMessage,
	requestEditResend RequestEditResendFn,
	truncateAndRun TruncateAndRunFn,
) {
	view := ResolveViewForMessage(a, sessionID, msg)
	if a == nil || a.RT.Agent == nil ||
		view == nil || view.Disposed || view.Id == "" ||
		view.Cancel != nil || view.Truncating || view.Compacting ||
		msg == nil || !msg.Mine || msg.Seq < 0 {
		return
	}
	if _, ok := a.ModelForSession(view.Id); !ok {
		return
	}
	edited := strings.TrimSpace(msg.InlineEditDraft)
	msg.InlineEditing = false
	msg.InlineEditDraft = ""
	a.Signals.Notify(kit.DomainChat)
	if edited == "" && len(msg.Images) == 0 && len(msg.FileRefs) == 0 {
		return
	}
	outText := deskmedia.RecomposeInlineEditText(a, msg, edited)
	if requestEditResend != nil {
		requestEditResend(a, view.Id, msg, outText, truncateAndRun)
	}
}

// ForkAtMessageFor 从指定会话的目标消息分叉出新会话并切换打开，用户消息分叉时将正文与附件放回新会话草稿。
func ForkAtMessageFor(a *state.App, sessionID string, msg *state.ChatMessage, openSession func(string)) {
	view := ResolveViewForMessage(a, sessionID, msg)
	win := a.CurrentWindow()
	if a == nil || win == nil || view == nil || view.Disposed || view.Id == "" || msg == nil || msg.Seq < 0 || a.RT.Data.Store == nil || win.Confirms.ForkingSession {
		return
	}
	win.Confirms.ForkingSession = true
	a.Signals.Notify(kit.DomainOverlays)
	throughSeq := msg.Seq
	var restoreMsg *state.ChatMessage
	if msg.Mine {
		throughSeq = msg.Seq - 1
		cp := *msg
		cp.Images = append([]llm.Content(nil), msg.Images...)
		cp.FileRefs = append([]llm.FileAttachment(nil), msg.FileRefs...)
		restoreMsg = &cp
	}
	rt, store, sid := a.RT, a.RT.Data.Store, view.Id
	presets, lifeCtx, onForked := rt.Data.PromptPresets, rt.LifeCtx, rt.Ext.OnSessionForked
	run := func(async bool) {
		if lifeCtx != nil && lifeCtx.Err() != nil {
			return
		}
		forked, err := store.Fork(context.Background(), sid, throughSeq)
		if err == nil && presets != nil {
			// 分叉成功即刻锁定父会话身份副本，防止原会话随后被删除导致继承丢失。
			presets.ForRequest(forked.ID, sid, true)
		}
		if err == nil && onForked != nil && sid != "" && forked.ID != "" {
			onForked(sid, forked.ID)
		}
		apply := func() {
			win.Confirms.ForkingSession = false
			if err != nil {
				a.PushToast(ui.Toast{Title: locales.AppForkFailedToast(err.Error()), Type: "error"})
				return
			}
			a.Sessions = append([]session.Summary{forked}, a.Sessions...)
			if openSession != nil {
				openSession(forked.ID)
			}
			if restoreMsg != nil {
				draft, atts := deskmedia.RestoreAttachmentsFromMessage(a, restoreMsg)
				if draft != "" || len(atts) > 0 {
					RestoreSessionDraft(a, forked.ID, draft, atts, true)
				}
			}
			a.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar, kit.DomainChat)
		}
		if async {
			rt.Dispatch(apply)
			return
		}
		apply()
	}
	if !rt.HasDispatch() {
		run(false)
		return
	}
	rt.Spawn(func() { run(true) })
}

// ForgetSessionScratchAsync 异步回收被删会话的临时目录、身份预设、文件变更存档、权限覆写与 Agent 运行态。
func ForgetSessionScratchAsync(s *state.App, ids ...string) {
	if s == nil {
		return
	}
	deskmedia.ForgetSessionScratchAsync(s, ids...)
	presets := s.RT.Data.PromptPresets
	fc := s.AgentRuntime.Workflow.FileChanges
	hasFC := fc != nil && fc.Store != nil
	if len(ids) > 0 && (presets != nil || hasFC) {
		copied := append([]string(nil), ids...)
		doneTurn := s.RT.TrackTurn()
		go func() {
			defer doneTurn()
			for _, id := range copied {
				if presets != nil {
					presets.Forget(id)
				}
				if hasFC {
					fc.Store.Forget(id)
				}
			}
		}()
	}
	for _, id := range ids {
		ClearSessionPermissionOverride(s, id)
	}
	if s.RT.Agent != nil {
		for _, id := range ids {
			s.RT.Agent.ForgetSession(id)
		}
	}
}
