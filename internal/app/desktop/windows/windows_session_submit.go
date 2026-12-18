// windows_session_submit.go 负责独立会话窗口的斜杠命令执行、异步命令展开与带附件/引文的消息提交。
package windows

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/core/commands"
	"plume/internal/infra/locales"
)

func (a *view) executeSessionWindowCommand(sw *state.SessionPopoutWindow, action commands.BuiltinAction, rest string, setText func(string)) {
	if problem := sw.EnsurePane().EnsureComposer().LocalCommandError(action, rest); problem != nil {
		a.app.EnqueueSessionWindowToast(sw, *problem)
		return
	}
	if action == commands.ActionManage {
		a.clearSessionWindowText(sw, setText)
		a.host.OpenCommandsSettings()
	} else {
		a.clearSessionWindowInput(sw, setText)
		a.host.ApplySessionProjectForClear(sw.SessionID)
		a.app.ResetDraftModelSelection()
		a.host.DiscardDraft()
		a.app.SyncKeepAwake()
		if a.app.CurrentID == "" {
			a.host.ShowSession("")
			a.host.OnWorkspaceChanged()
		} else {
			a.host.OpenSession("")
		}
	}
	a.notifyAndFocusMainWindow()
}

func (a *view) executeSessionWindowCompact(sw *state.SessionPopoutWindow, note string, setText func(string)) {
	if sw == nil || sw.SessionID == "" || a.host.ExecuteCompactForSession == nil {
		return
	}
	a.host.ExecuteCompactForSession(sw.SessionID, note, func() {
		a.clearSessionWindowInput(sw, setText)
	}, func(t ui.Toast) {
		a.app.EnqueueSessionWindowToast(sw, t)
	})
	if sw.Win != nil {
		sw.Win.Update(func() {})
	}
}

func (a *view) submitPopoutComposer(sessionID, raw string, later bool, setText func(string)) {
	sessWins := a.sessionWindows()
	if sessionID == "" || sessWins == nil {
		return
	}
	if sw := sessWins[sessionID]; sw != nil {
		a.submitSessionWindowComposer(sw, raw, later, setText)
	}
}

// submitSessionWindowComposer 处理独立会话窗发送：内置 /clear、/commands、/compact、/plan 与 @compact 免模型校验，支持附件/引文、自定义命令异步展开与 steer/排队。
func (a *view) submitSessionWindowComposer(sw *state.SessionPopoutWindow, raw string, later bool, setText func(string)) {
	if sw == nil || sw.Closing || sw.SessionID == "" {
		return
	}
	cp := sw.EnsurePane()
	draft := cp.EnsureComposer()
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" && len(draft.Attachments) == 0 && len(draft.Quotes) == 0 {
		return
	}
	if inv, ok := commands.ParseInvocation(trimmed); ok && inv.Trigger == '/' {
		switch inv.Name {
		case "clear":
			a.executeSessionWindowCommand(sw, commands.ActionClear, inv.Rest, setText)
			return
		case "commands":
			a.executeSessionWindowCommand(sw, commands.ActionManage, inv.Rest, setText)
			return
		case "compact":
			a.executeSessionWindowCompact(sw, inv.Rest, setText)
			return
		case "plan":
			a.host.ExecuteSlashPlanFor(sw.SessionID, inv.Rest, func() {
				a.clearSessionWindowInput(sw, setText)
			}, func(task string) {
				a.submitSessionWindowComposer(sw, task, later, setText)
			})
			return
		default:
			if a.host.ExecutePluginSlashCommand != nil && a.host.ExecutePluginSlashCommand(sw.SessionID, inv.Name, inv.Rest) {
				a.clearSessionWindowInput(sw, setText)
				return
			}
		}
	}
	if note, ok := commands.ParseAtCompactCommand(trimmed); ok {
		a.executeSessionWindowCompact(sw, note, setText)
		return
	}
	if sw.Expanding || draft.HasLoadingAttachments() {
		return
	}
	view := a.app.Views[sw.SessionID]
	if view == nil || view.Disposed || view.Loading || view.Truncating {
		return
	}
	if view.Compacting {
		a.app.EnqueueSessionWindowToast(sw, ui.Toast{Title: locales.CompactInProgressSendError(), Type: "error"})
		return
	}
	if _, ok := a.host.ModelForSession(sw.SessionID); !ok || (a.app.RT == nil || a.app.RT.Agent == nil) {
		return
	}

	atts := append([]state.PendingAttachment(nil), draft.Attachments...)
	qs := append([]state.DraftQuote(nil), draft.Quotes...)
	if trimmed == "" {
		if a.host.SendMessageToViewWithDelivery(view, false, "", atts, qs, commands.DeliveryDefault, later) {
			a.clearSessionWindowInput(sw, setText)
		}
		if sw.Win != nil {
			sw.Win.Update(func() {})
		}
		return
	}

	initialInput := draft.Input
	initialPendingSet := draft.PendingDraftSet
	initialPending := draft.PendingDraft
	sw.Expanding = true
	syncText, syncDeliver, syncErr, async := a.host.ExpandComposerForSessionAsync(sw.SessionID, raw, func(text string, deliver commands.Delivery, errMsg string) {
		sw.Expanding = false
		if sw.Closing {
			return
		}
		if errMsg != "" {
			a.app.EnqueueSessionWindowToast(sw, ui.Toast{Title: errMsg, Type: "error"})
			return
		}
		pendingChanged := draft.PendingDraftSet && (!initialPendingSet || draft.PendingDraft != initialPending)
		if draft.Input != initialInput || pendingChanged || !slices.Equal(draft.Attachments, atts) || !state.DraftQuotesEqual(draft.Quotes, qs) {
			return
		}
		v := a.app.Views[sw.SessionID]
		if v != view || v.Disposed || v.Loading || v.Truncating {
			return
		}
		if v.Compacting {
			a.app.EnqueueSessionWindowToast(sw, ui.Toast{Title: locales.CompactInProgressSendError(), Type: "error"})
			return
		}
		if _, ok := a.host.ModelForSession(sw.SessionID); !ok {
			return
		}
		if a.host.SendMessageToViewWithDelivery(v, false, text, atts, qs, deliver, later) {
			a.clearSessionWindowInput(sw, nil)
		}
		if sw.Win != nil {
			sw.Win.Update(func() {})
		}
	})
	if async {
		return
	}
	sw.Expanding = false
	if syncErr != "" {
		a.app.EnqueueSessionWindowToast(sw, ui.Toast{Title: syncErr, Type: "error"})
		return
	}
	if a.host.SendMessageToViewWithDelivery(view, false, syncText, atts, qs, syncDeliver, later) {
		a.clearSessionWindowInput(sw, setText)
	}
	if sw.Win != nil {
		sw.Win.Update(func() {})
	}
}
