// session_draft.go 负责输入草稿按会话/项目隔离存取、会话视图废弃清理与对话引用管理。
package sessionctl

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	deskmedia "plume/internal/app/desktop/media"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
)

// SaveCurrentDraft 保存当前窗格的草稿并刷新侧栏标记。
func (s *Controller) SaveCurrentDraft() {
	s.App.SavePaneDraft(s.App.ActivePane())
	s.App.Signals.Notify(kit.DomainSidebar)
}

// RestoreDraft 将已保存草稿恢复到刚切换的窗格。
func (s *Controller) RestoreDraft() {
	s.App.RestorePaneDraft(s.App.ActivePane())
	s.App.Signals.Notify(kit.DomainComposer)
}

func mergeComposerDraftText(existing, incoming string, appendMode bool) string {
	if incoming == "" {
		return existing
	}
	if !appendMode || strings.TrimSpace(existing) == "" {
		return incoming
	}
	if strings.HasSuffix(existing, "\n") || strings.HasPrefix(incoming, "\n") {
		return existing + incoming
	}
	return existing + "\n" + incoming
}

// ApplyComposerDraft 定向更新输入内容，空 ID 在调用时解析为活跃会话，不改变焦点。
func (s *Controller) ApplyComposerDraft(sessionID, text string, appendMode bool, attachPaths []string) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		sessionID = s.App.ActiveSessionID()
	}
	s.ApplyDraftToTarget(s.App.DraftTarget(sessionID), text, appendMode, attachPaths)
}

// ApplyDraftToTarget 在主线程写入发起时定位的草稿，跨项目切换后仍使用原空白页。
func (s *Controller) ApplyDraftToTarget(target state.DraftTarget, text string, appendMode bool, attachPaths []string) {
	app := s.App
	if editor := app.DraftPane(target); editor != nil {
		composer := editor.EnsureComposer()
		merged := mergeComposerDraftText(composer.Input, text, appendMode)
		if len(attachPaths) > 0 {
			s.attachFilePaths(editor, attachPaths, false)
		}
		if text == "" && (appendMode || len(attachPaths) > 0) {
			app.SavePaneDraft(editor)
			app.Signals.Notify(kit.DomainSidebar)
			return
		}
		app.UpdateSessionDraft(target.SessionID, state.SessionDraft{Text: merged, Attachments: composer.Attachments, Quotes: composer.Quotes})
		return
	}
	draft := app.SavedDraft(target)
	draft.Text = mergeComposerDraftText(draft.Text, text, appendMode)
	for _, path := range s.limitAttachmentBatch(attachPaths) {
		attachment, err := deskmedia.LoadFileAttachment(app, path)
		if err != nil {
			app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
			continue
		}
		draft.Attachments = append(draft.Attachments, attachment)
	}
	app.SaveDraft(target, draft)
	app.Signals.Notify(kit.DomainComposer, kit.DomainSidebar)
}

// AppendComposerPrompt 将面板操作产生的提示词追加到当前窗格并聚焦输入框。
func (s *Controller) AppendComposerPrompt(prompt string) {
	target := s.App.ActivePane()
	composer := target.EnsureComposer()
	if current := strings.TrimSpace(composer.Input); current != "" {
		prompt = current + "\n\n" + prompt
	}
	composer.PendingFocus = true
	s.ApplyComposerDraft(target.SessionID, prompt, false, nil)
}

// DisposeSessionView 标记会话视图已废弃，清空待续发/排队队列并取消在途请求与自动标题，防止回调在孤儿视图上重启新轮。
func (s *Controller) DisposeSessionView(view *state.SessionView) {
	a := s.App
	if view == nil {
		return
	}
	wasDisposed := view.Disposed
	view.Disposed = true
	view.PendingSendNow = nil
	view.PendingResend = nil
	view.Queue = nil
	view.QueueOpGen++
	view.NativeUI = state.SessionNativeUIStates{}
	if a.RT != nil && a.RT.Agent != nil && view.Id != "" {
		a.RT.Agent.DeliveryBus().ForgetSession(view.Id)
	}
	a.DismissApprovalsForSession(view.Id)
	a.AgentRuntime.Workflow.CleanupSession(view.Id, view.UiKey())
	sessionops.ClearSessionPermissionOverride(a, view.Id)
	if view.Cancel != nil {
		view.Cancel()
		view.Cancel = nil
	}
	if view.TitleCancel != nil {
		view.TitleCancel()
		view.TitleCancel = nil
	}
	if !wasDisposed && view.Id != "" {
		s.publishSessionMetaEvent("session.closed", view.Id, "")
	}
	a.Signals.Notify(kit.DomainChat, kit.DomainComposer, kit.DomainOverlays)
}

// ClearSessionConfirmModals 清理不属于目标会话的撤回/退回确认弹窗。
func (s *Controller) ClearSessionConfirmModals(targetID string) {
	a := s.App
	mainWin := a.MainWindow()
	if mainWin.Confirms.Revert != nil && mainWin.Confirms.Revert.SessionID != targetID {
		mainWin.Confirms.Revert = nil
		mainWin.SyncConfirmDialogSignals()
	}
	if rm := a.AgentRuntime.Workflow.RevertModal; rm != nil && rm.SessionID != targetID && mainWin.OwnsSharedConfirm(rm.WindowID) {
		a.AgentRuntime.Workflow.RevertModal = nil
	}
	if uc := a.AgentRuntime.Workflow.UndoConfirm; uc != nil && uc.SessionID != targetID && mainWin.OwnsSharedConfirm(uc.WindowID) {
		a.AgentRuntime.Workflow.UndoConfirm = nil
	}
}

// NotifySessionSwitched 向插件微内核发布会话切换生命周期事件。
func (s *Controller) NotifySessionSwitched(prevID, nextID string) {
	if prevID == nextID {
		return
	}
	if prevID != "" {
		s.publishSessionMetaEvent("session.closed", prevID, "")
	}
	if nextID != "" {
		s.publishSessionMetaEvent("session.opened", nextID, "")
	}
}

// AddQuote 追加一条对话引用签（支持多引用，来自划词引用或整条消息引用）。
func (s *Controller) AddQuote(rawText, from string) {
	a := s.App
	text := strings.TrimSpace(rawText)
	if text == "" {
		return
	}
	if r := []rune(text); len(r) > 600 {
		text = string(r[:600]) + "…"
	}
	if from != "user" {
		from = "assistant"
	}
	a.Composer.NextQuoteID++
	a.Composer.Quotes = append(a.Composer.Quotes, state.DraftQuote{
		Id:            fmt.Sprintf("q-%d", a.Composer.NextQuoteID),
		Text:          text,
		From:          from,
		PendingInsert: true,
	})
	a.Signals.Notify(kit.DomainComposer)
	if a.Composer.InputHandle != (ui.Element{}) {
		a.Composer.InputHandle.Focus()
	}
}

// RemoveQuote 按 ID 移除待发引用签。
func (s *Controller) RemoveQuote(id string) {
	a := s.App
	if a.Composer.QuotePreviewID == id {
		a.Composer.QuotePreviewID = ""
		a.Composer.QuoteChips.AnchorRect = ui.Rect{}
	}
	next := a.Composer.Quotes[:0]
	for _, q := range a.Composer.Quotes {
		if q.Id != id {
			next = append(next, q)
		}
	}
	a.Composer.Quotes = next
	a.Composer.QuoteChips.Version++
	a.Signals.Notify(kit.DomainComposer)
}

// QuoteMessage 把一条消息摘要引用到输入框上方。
func (s *Controller) QuoteMessage(msg *state.ChatMessage) {
	if msg == nil {
		return
	}
	from := "assistant"
	if msg.Mine {
		from = "user"
	}
	s.AddQuote(msg.SpokenText(), from)
}
