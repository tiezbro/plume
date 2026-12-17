// queue_scheduler.go 负责输入框发送调度、斜杠命令与异步扩展触发以及发送/排队入口路由。
package turnctl

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	chatcomposer "plume/internal/app/chat/composer"
	deskmedia "plume/internal/app/desktop/media"
	deskwin "plume/internal/app/desktop/windows"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/commands"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

type composerSubmitOutcome uint8

const (
	composerSubmitRejected composerSubmitOutcome = iota
	composerSubmitAccepted
	composerSubmitAsyncPending
)

func isRuntimeClosed(rt *state.Runtime) bool {
	if rt == nil {
		return false
	}
	if ch := rt.Closed(); ch != nil {
		select {
		case <-ch:
			return true
		default:
		}
	}
	return false
}

func composerDraftText(d *pane.ComposerDraftState) string {
	if d == nil {
		return ""
	}
	if d.PendingDraftSet {
		return d.PendingDraft
	}
	return d.Input
}

func composerDraftMatches(
	d *pane.ComposerDraftState,
	wantText string,
	wantAtts []state.PendingAttachment,
	wantQuotes []state.DraftQuote,
) bool {
	if d == nil {
		return false
	}
	return composerDraftText(d) == wantText &&
		slices.Equal(d.Attachments, wantAtts) &&
		state.DraftQuotesEqual(d.Quotes, wantQuotes)
}

// Send 以纯文本发送一条当前会话消息。
func (t *Controller) Send(text string) { t.SendMessage(text, nil, "") }

// SendMessage 以文本、附件与可选引用发送当前会话消息。
func (t *Controller) SendMessage(rawText string, atts []state.PendingAttachment, quote string) {
	var qs []state.DraftQuote
	if q := strings.TrimSpace(quote); q != "" {
		qs = []state.DraftQuote{{Text: q}}
	}
	t.SendMessageWithQuotes(rawText, atts, qs)
}

// SubmitComposer 统一处理回车与发送按钮：本地内置命令免模型校验，普通消息按可用态放行。
func (t *Controller) SubmitComposer(raw string, later bool, setText func(string)) {
	_ = t.submitComposerWithCallback(raw, later, setText, nil)
}

func (t *Controller) submitComposerWithCallback(raw string, later bool, setText func(string), onAccepted func()) composerSubmitOutcome {
	if t == nil || t.App == nil || isRuntimeClosed(t.App.RT) {
		return composerSubmitRejected
	}
	a := t.App
	trimmed := strings.TrimSpace(raw)
	if kit.IsLocalBuiltinSlashCommand(trimmed) || turnhost.IsCompactCommandInput(trimmed) {
		return t.sendFromComposerCore(raw, later, setText, onAccepted)
	}
	if inv, ok := commands.ParseInvocation(trimmed); ok {
		hasSlash := inv.Trigger == '/' && t.HasPluginSlashCommand != nil && t.HasPluginSlashCommand(inv.Name)
		hasDollar := inv.Trigger == '$' && ((t.HasPluginDollarCommand != nil && t.HasPluginDollarCommand(inv.Name)) ||
			(t.HasPluginDollarCommand == nil && t.ChatComposer != nil && t.ChatComposer.HasPluginDollarCommand(inv.Name)))
		if hasSlash || hasDollar {
			return t.sendFromComposerCore(raw, later, setText, onAccepted)
		}
	}
	view := a.CurrentView()
	draft := &a.ActivePane().EnsureComposer().ComposerDraftState
	if (view != nil && (view.Loading || view.Disposed || view.Truncating)) ||
		a.RT == nil || a.RT.Agent == nil ||
		draft.HasLoadingAttachments() ||
		(trimmed == "" && len(draft.Attachments) == 0 && len(draft.Quotes) == 0) {
		draft.ComposerFlightPending = false
		return composerSubmitRejected
	}
	return t.sendFromComposerCore(raw, later, setText, onAccepted)
}

// SendFromComposer 以默认立即/插话模式发送输入框内容。
func (t *Controller) SendFromComposer(text string) { t.SendFromComposerWithMode(text, false) }

// SendFromComposerWithMode 按是否排入本轮之后（later）发送输入框内容。
func (t *Controller) SendFromComposerWithMode(text string, later bool) {
	t.SendFromComposerCore(text, later, nil)
}

// SendFromComposerCore 路由内置斜杠命令、异步命令/技能扩展以及最终消息投递。
func (t *Controller) SendFromComposerCore(text string, later bool, setText func(string)) {
	_ = t.sendFromComposerCore(text, later, setText, nil)
}

func (t *Controller) sendFromComposerCore(text string, later bool, setText func(string), onAccepted func()) composerSubmitOutcome {
	if t == nil || t.App == nil || isRuntimeClosed(t.App.RT) {
		return composerSubmitRejected
	}
	a := t.App
	if inv, ok := commands.ParseInvocation(strings.TrimSpace(text)); ok && inv.Trigger == '/' {
		switch inv.Name {
		case "clear":
			chatcomposer.ExecuteBuiltinClear(a, t.ChatComposer, inv.Rest, setText)
			return composerSubmitAccepted
		case "commands":
			chatcomposer.ExecuteBuiltinManage(a, t.ChatComposer, inv.Rest, setText)
			return composerSubmitAccepted
		case "compact":
			t.ExecuteBuiltinCompact(inv.Rest, setText)
			return composerSubmitAccepted
		case "plan":
			outcome := composerSubmitAccepted
			turnhost.ExecuteSlashPlan(a, inv.Rest, setText, func(fn func(string)) {
				chatcomposer.ClearComposerDraft(a, t.ChatComposer, fn)
			}, func(task string) {
				outcome = t.sendFromComposerCore(task, later, setText, onAccepted)
			})
			return outcome
		default:
			if t.ExecutePluginSlashCommand != nil && t.ExecutePluginSlashCommand(a.ActiveSessionID(), inv.Name, inv.Rest) {
				chatcomposer.ClearComposerDraft(a, t.ChatComposer, setText)
				return composerSubmitAccepted
			}
		}
	}
	if inv, ok := commands.ParseInvocation(strings.TrimSpace(text)); ok && inv.Trigger == '$' {
		execDollar := t.ExecutePluginDollarCommand
		if execDollar == nil && t.ChatComposer != nil {
			execDollar = t.ChatComposer.ExecutePluginDollarCommand
		}
		if execDollar != nil && execDollar(a.ActiveSessionID(), inv.Name, inv.Rest) {
			chatcomposer.ClearComposerDraft(a, t.ChatComposer, setText)
			return composerSubmitAccepted
		}
	}
	if note, ok := turnhost.ParseAtCompactCommand(strings.TrimSpace(text)); ok {
		t.ExecuteBuiltinCompact(note, setText)
		return composerSubmitAccepted
	}
	originPane := a.ActivePane()
	composer := originPane.EnsureComposer()
	ac := &composer.Ac
	draft := &composer.ComposerDraftState
	if ac.Expanding || draft.HasLoadingAttachments() || a.RT == nil || a.RT.Agent == nil || !a.CanSubmitToSession(a.CurrentID) {
		draft.ComposerFlightPending = false
		return composerSubmitRejected
	}
	curView := a.CurrentView()
	if curView != nil && (curView.Loading || curView.Disposed || curView.Truncating) {
		draft.ComposerFlightPending = false
		return composerSubmitRejected
	}
	if curView != nil && curView.Compacting {
		draft.ComposerFlightPending = false
		a.PushToast(ui.Toast{Title: locales.CompactInProgressSendError(), Type: "error"})
		return composerSubmitRejected
	}
	initialInput := composerDraftText(draft)
	atts := slices.Clone(draft.Attachments)
	qs := slices.Clone(draft.Quotes)

	if text != "" {
		snap, needsIO := chatcomposer.CaptureComposerExpandSnapshot(a, text)
		if needsIO && a.RT != nil && a.RT.HasDispatch() {
			ac.Expanding = true
			rt := a.RT
			originAc := ac
			originDraft := draft
			targetID := a.CurrentID
			targetView := curView
			savedRaw := text
			rt.Spawn(func() {
				res := chatcomposer.ExpandComposerTextWithSnapshot(savedRaw, snap)
				rt.Dispatch(func() {
					t.finishAsyncComposerSend(
						originPane, originAc, originDraft,
						snap.ExtKey, targetID, targetView,
						initialInput, atts, qs, later, setText, res, onAccepted,
					)
				})
			})
			return composerSubmitAsyncPending
		}
		res := chatcomposer.ExpandComposerTextWithSnapshot(text, snap)
		if res.Scanned {
			chatcomposer.ApplyScannedLocalExtensions(a, snap.ExtKey, res.Cmds, res.Skills)
		}
		if res.ErrMsg != "" {
			draft.ComposerFlightPending = false
			a.PushToast(ui.Toast{Title: res.ErrMsg, Type: "error"})
			return composerSubmitRejected
		}
		// 因为本轮可能因文件撤销或压缩等前置守卫拒启，所以确认受理成功后再清空原草稿并触发一次成功提示，避免丢失未展开输入与附件引用。
		if t.sendMessageToViewWithDeliveryCore(curView, true, res.Text, atts, qs, res.Deliver, later, true, nil) {
			chatcomposer.ClearComposerDraft(a, t.ChatComposer, setText)
			if onAccepted != nil {
				onAccepted()
			}
			return composerSubmitAccepted
		}
		draft.ComposerFlightPending = false
		return composerSubmitRejected
	}
	if t.sendMessageToViewWithDeliveryCore(curView, true, "", atts, qs, commands.DeliveryDefault, later, true, nil) {
		chatcomposer.ClearComposerDraft(a, t.ChatComposer, setText)
		if onAccepted != nil {
			onAccepted()
		}
		return composerSubmitAccepted
	}
	draft.ComposerFlightPending = false
	return composerSubmitRejected
}

// finishAsyncComposerSend 在主线程接收异步命令展开结果：先解除发起端 Expanding，
// 校验运行态未关闭、来源窗格、目标会话与完整草稿快照后直接走本控制器受理链路，
// 仅在确认受理后清稿并触发一次 onAccepted，拒绝或目标变化时完整保留原有输入、附件与引用。
func (t *Controller) finishAsyncComposerSend(
	originPane *state.ChatPane,
	originAc *state.ComposerAutocompleteState,
	originDraft *pane.ComposerDraftState,
	extKey, targetID string,
	targetView *state.SessionView,
	initialInput string,
	atts []state.PendingAttachment,
	qs []state.DraftQuote,
	later bool,
	setText func(string),
	res chatcomposer.ComposerExpandResult,
	onAccepted func(),
) {
	if originAc != nil {
		originAc.Expanding = false
	}
	a := t.App
	if a == nil || isRuntimeClosed(a.RT) {
		if originDraft != nil {
			originDraft.ComposerFlightPending = false
		}
		return
	}
	if res.Scanned {
		chatcomposer.ApplyScannedLocalExtensions(a, extKey, res.Cmds, res.Skills)
	}
	if res.ErrMsg != "" {
		if originDraft != nil {
			originDraft.ComposerFlightPending = false
		}
		a.PushToast(ui.Toast{Title: res.ErrMsg, Type: "error"})
		return
	}
	curPane := a.ActivePane()
	curDraft := &curPane.EnsureComposer().ComposerDraftState
	curID := a.CurrentID
	samePane := originPane == nil || curPane == originPane
	sameSession := curID == targetID || (targetID == "" && targetView != nil && targetView.Id != "" && curID == targetView.Id && a.Views[targetView.Id] == targetView)
	if !samePane || !sameSession || a.CurrentView() != targetView || !composerDraftMatches(curDraft, initialInput, atts, qs) {
		if originDraft != nil {
			originDraft.ComposerFlightPending = false
		}
		return
	}
	if targetView != nil && (targetView.Disposed || targetView.Loading || targetView.Truncating) {
		curDraft.ComposerFlightPending = false
		return
	}
	if targetView != nil && targetView.Compacting {
		curDraft.ComposerFlightPending = false
		a.PushToast(ui.Toast{Title: locales.CompactInProgressSendError(), Type: "error"})
		return
	}
	if curDraft.HasLoadingAttachments() || a.RT == nil || a.RT.Agent == nil || !a.CanSubmitToSession(curID) {
		curDraft.ComposerFlightPending = false
		return
	}
	// 因为目标会话可能在异步展开期间进入文件撤销锁定或引擎失效，所以确认本控制器受理后再清稿并触发一次成功提示。
	if !t.sendMessageToViewWithDeliveryCore(targetView, true, res.Text, atts, qs, res.Deliver, later, true, nil) {
		curDraft.ComposerFlightPending = false
		return
	}
	if composerDraftMatches(curDraft, initialInput, atts, qs) {
		chatcomposer.ClearComposerDraft(a, t.ChatComposer, setText)
	}
	if onAccepted != nil {
		onAccepted()
	}
}

// SendMessageWithQuotes 向当前会话发送带多条引用签与附件的消息。
func (t *Controller) SendMessageWithQuotes(rawText string, atts []state.PendingAttachment, quotes []state.DraftQuote) {
	t.SendMessageToView(t.App.CurrentView(), true, rawText, atts, quotes)
}

// SendMessageToView 向指定会话视图发送消息。
func (t *Controller) SendMessageToView(view *state.SessionView, allowCreateDraft bool, rawText string, atts []state.PendingAttachment, quotes []state.DraftQuote) {
	t.SendMessageToViewWithDelivery(view, allowCreateDraft, rawText, atts, quotes, commands.DeliveryDefault, false)
}

// DeliverBackgroundNotice 将后台任务/监视器/定时唤醒通知压入 DeliveryBus 系统后台通知槽（400ms 聚合、按 sourceID 去重/可撤回），
// 不直接塞入面向人类手动输入的 view.Queue。
func (t *Controller) DeliverBackgroundNotice(sessionID, sourceID, payload string) {
	sid := strings.TrimSpace(sessionID)
	body := strings.TrimSpace(payload)
	if t == nil || t.App == nil || t.App.RT == nil || sid == "" || body == "" {
		return
	}
	if t.App.RT.Agent != nil {
		srcID, kind := delivery.ExtractBackgroundSourceID(body)
		if sourceID != "" {
			srcID = sourceID
		}
		t.App.RT.Agent.DeliveryBus().PushBackgroundNotice(delivery.SystemNotice{
			SessionID: sid,
			SourceID:  srcID,
			Kind:      kind,
			Payload:   body,
			At:        time.Now(),
		})
		return
	}
	t.App.RT.Dispatch(func() {
		if v := t.App.Views[sid]; v != nil && !v.Disposed {
			t.DeliverBackgroundMessageToView(v, body)
		}
	})
}

// OnBackgroundNoticesReady 在 UI 主线程响应 DeliveryBus 后台系统通知聚合就绪：
// 运行态交由内置 Harness 步骤边界或外部引擎实时 Steer 消费；空闲态启动 Synthetic 后台跟进轮；临界不可启动态挂入 Bus.OnIdle。
func (t *Controller) OnBackgroundNoticesReady(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if t == nil || t.App == nil || t.App.RT == nil || t.App.RT.Agent == nil || sid == "" {
		return
	}
	a := t.App
	bus := a.RT.Agent.DeliveryBus()
	if bus.PendingBackgroundNoticeCount(sid) == 0 {
		return
	}
	if summary, found := a.FindSession(sid); found && summary.Archived {
		bus.ClearBackgroundNotices(sid)
		return
	}
	v := a.Views[sid]
	if v == nil || v.Disposed {
		if v != nil && v.Disposed {
			bus.ClearBackgroundNotices(sid)
		}
		return
	}
	if v.Cancel != nil {
		// 外部引擎运行中优先经 SteerEngineTurn 实时注入；内置 Harness 留待下一个 step boundary / ending 静默消费。
		_ = t.TrySteerActiveEngineBackgroundNotices(v)
		return
	}
	if v.Loading || v.Truncating || v.Compacting || bus.State(sid) != delivery.StateIdle {
		if bus.State(sid) != delivery.StateIdle {
			rt := a.RT
			bus.OnIdle(sid, func() {
				rt.Dispatch(func() { t.OnBackgroundNoticesReady(sid) })
			})
		}
		return
	}
	// 若存在未发的人类排队消息（如用户中止后暂存），保留后台通知在 DeliveryBus，待下一轮边界静默消费而不强启暂停队列。
	if len(v.Queue) > 0 {
		return
	}
	if _, ok := a.ModelForSession(sid); !ok {
		return
	}
	notices := bus.DrainBackgroundNotices(sid)
	if len(notices) == 0 {
		return
	}
	body, meta := delivery.FormatSystemNoticesBatch(notices)
	if strings.TrimSpace(body) == "" {
		return
	}
	t.DeliverBackgroundBatchToView(v, body, meta)
	if v.Cancel == nil {
		bus.RestoreBackgroundNotices(sid, notices)
	}
}

// DeliverBackgroundMessageToView 由后台任务/唤醒器在主线程向目标会话投递非人类触发的跟进消息。
// 运行态系统后台通知自动转入 DeliveryBus 系统后台通知槽，绝不污染人类排队列表；空闲态以 Synthetic 后台跟进轮直接启动。
func (t *Controller) DeliverBackgroundMessageToView(view *state.SessionView, payload string) {
	if view == nil || strings.TrimSpace(payload) == "" {
		return
	}
	if delivery.IsBackgroundSystemPayload(payload) {
		srcID, kind := delivery.ExtractBackgroundSourceID(payload)
		notice := delivery.SystemNotice{
			SessionID: view.Id,
			SourceID:  srcID,
			Kind:      kind,
			Payload:   payload,
			At:        time.Now(),
		}
		if (view.Cancel != nil || len(view.Queue) > 0) && view.Id != "" && t.App != nil && t.App.RT != nil && t.App.RT.Agent != nil {
			t.App.RT.Agent.DeliveryBus().PushBackgroundNotice(notice)
			if view.Cancel != nil {
				_ = t.TrySteerActiveEngineBackgroundNotices(view)
			}
			return
		}
		body, meta := delivery.FormatSystemNoticesBatch([]delivery.SystemNotice{notice})
		t.DeliverBackgroundBatchToView(view, body, meta)
		return
	}
	t.DeliverBackgroundBatchToView(view, payload, nil)
}

// DeliverBackgroundBatchToView 向目标会话投递携带可选结构化投递元数据（如子智能体回报）的后台消息。
func (t *Controller) DeliverBackgroundBatchToView(view *state.SessionView, payload string, deliveryMeta *session.RecordDeliveryMeta) {
	if view == nil {
		return
	}
	sessionops.MarkBackgroundWakeCause(t.App.RT, view.Id)
	t.sendMessageToViewWithDeliveryCore(view, false, payload, nil, nil, commands.DeliveryFollowUp, false, false, deliveryMeta)
}

// PumpIdleQueueHead 在目标会话空闲时按 FIFO 队首顺序消费下一项排队任务（不抢占队首、不将子会话交办误记为人类触发，且在 StartTurn 拒启时不丢弃队列项）。
func (t *Controller) PumpIdleQueueHead(view *state.SessionView) (string, bool) {
	a := t.App
	if view == nil || view.Cancel != nil || view.Loading || view.Truncating || view.Compacting || view.PendingSendNow != nil || len(view.Queue) == 0 {
		return "", false
	}
	model, ok := a.ModelForSession(view.Id)
	if !ok || a.RT == nil || a.RT.Agent == nil {
		return "", false
	}
	next := view.Queue[0]
	if next.Origin == "child" || next.Origin == "background" || next.Delivery != nil {
		sessionops.MarkBackgroundWakeCause(a.RT, view.Id)
	} else {
		sessionops.MarkHumanTurnStart(a.RT, view.Id)
	}
	meta := turnLaunchMeta{origin: next.Origin, fromPlugin: next.FromPlugin}
	if !t.startTurnCore(view, next.Text, next.Attachments, false, model, next.Delivery, meta, next.FileRefs...) || view.Cancel == nil {
		return "", false
	}
	if len(view.Queue) > 0 && view.Queue[0].ID == next.ID {
		view.Queue = view.Queue[1:]
		// 因为队首项已弹出并启动执行，所以推进 QueueOpGen 使前序在途写败回调失效，防止旧快照复活已启动项。
		view.QueueOpGen++
	}
	if a.RT.Agent != nil && view.Id != "" {
		a.RT.Agent.DeliveryBus().RemoveSteered(view.Id, next.ID)
	}
	// 出队项已进入执行态，删库走 RemoveQueueItemDB（不回写权威快照），避免删库失败反将运行中条目复活回队列。
	t.RemoveQueueItemDB(view.Id, next.ID)
	t.NotifyQueueChanged()
	return next.ID, true
}

// SendMessageToViewWithDelivery 按指定投递语义与排队模式向会话发送人类消息。
// 返回 true 表示消息已成功启动执行或已成功入队消费；返回 false 表示被拦截未消费。
func (t *Controller) SendMessageToViewWithDelivery(
	view *state.SessionView,
	allowCreateDraft bool,
	rawText string,
	atts []state.PendingAttachment,
	quotes []state.DraftQuote,
	deliver commands.Delivery,
	later bool,
) bool {
	return t.sendMessageToViewWithDeliveryCore(view, allowCreateDraft, rawText, atts, quotes, deliver, later, true, nil)
}

func (t *Controller) sendMessageToViewWithDeliveryCore(
	view *state.SessionView,
	allowCreateDraft bool,
	rawText string,
	atts []state.PendingAttachment,
	quotes []state.DraftQuote,
	deliver commands.Delivery,
	later bool,
	isHuman bool,
	deliveryMeta *session.RecordDeliveryMeta,
) bool {
	a := t.App
	outText, images := deskmedia.ComposeOutgoingPayloadWithQuotes(rawText, quotes, atts)
	if outText == "" && len(images) == 0 {
		return false
	}
	fileRefs := state.ExtractFileAttachmentRefs(atts)
	targetSessionID := a.CurrentID
	if view != nil {
		targetSessionID = view.Id
	}
	model, err := a.ResolveSessionModel(targetSessionID)
	if err != nil {
		a.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
		return false
	}
	if model.Id == "" || a.RT == nil || a.RT.Agent == nil {
		return false
	}
	createdDraft := false
	prevArriveAt := a.Composer.ComposerArriveAt
	prevFlight := a.Composer.ComposerFlightPending
	if view == nil {
		if !allowCreateDraft {
			return false
		}
		view = &state.SessionView{
			GroupExpanded: map[string]bool{},
			QnavHovered:   -1,
		}
		a.Draft = view
		a.Composer.ComposerArriveAt = time.Now()
		a.Composer.ComposerFlightPending = true
		createdDraft = true
	}
	rollbackDraft := func() {
		if !createdDraft {
			return
		}
		if a.Draft == view {
			a.Draft = nil
		}
		a.Composer.ComposerArriveAt = prevArriveAt
		a.Composer.ComposerFlightPending = prevFlight
	}
	if view.Loading || view.Truncating {
		rollbackDraft()
		return false
	}
	if view.Compacting {
		rollbackDraft()
		a.PushToast(ui.Toast{Title: locales.CompactInProgressSendError(), Type: "error"})
		if isHuman {
			t.restoreRejectedHumanDraftIfEmpty(view.Id, rawText, atts, quotes)
		}
		return false
	}

	if view.Cancel != nil {
		if !later && deliver != commands.DeliveryFollowUp {
			if isHuman {
				sessionops.MarkHumanSteer(a.RT, targetSessionID)
			}
			t.EnqueueSteeredToView(view, outText, images, fileRefs...)
			return true
		}
		t.enqueueToViewWithDelivery(view, outText, images, isHuman, deliveryMeta, fileRefs...)
		return true
	}

	if len(view.Queue) > 0 && (deliver != commands.DeliverySteer || later) {
		t.enqueueToViewWithDelivery(view, outText, images, isHuman, deliveryMeta, fileRefs...)
		next := view.Queue[0]
		if next.Origin == "child" || next.Origin == "background" || next.Delivery != nil {
			sessionops.MarkBackgroundWakeCause(a.RT, view.Id)
		} else if isHuman {
			sessionops.MarkHumanTurnStart(a.RT, targetSessionID)
		}
		meta := turnLaunchMeta{origin: next.Origin, fromPlugin: next.FromPlugin}
		// 因为新消息已成功排到队尾，所以先确认队首真正启动再移除并删库，拒启时保留原队首与完整队列顺序。
		if t.startTurnCore(view, next.Text, next.Attachments, false, model, next.Delivery, meta, next.FileRefs...) {
			if len(view.Queue) > 0 && view.Queue[0].ID == next.ID {
				view.Queue = view.Queue[1:]
				// 因为队首项已弹出并进入执行态，所以推进 QueueOpGen，防止上方入队或更早在途写败回读复活正在执行的队首项。
				view.QueueOpGen++
			}
			if a.RT.Agent != nil && view.Id != "" {
				a.RT.Agent.DeliveryBus().RemoveSteered(view.Id, next.ID)
			}
			// 出队项已进入执行态，删库走 RemoveQueueItemDB（不回写权威快照），避免删库失败复活运行中条目。
			t.RemoveQueueItemDB(view.Id, next.ID)
			t.NotifyQueueChanged()
		}
		return true
	}

	if isHuman {
		sessionops.MarkHumanTurnStart(a.RT, targetSessionID)
	}
	if !t.startTurnCore(view, outText, images, false, model, deliveryMeta, turnLaunchMeta{}, fileRefs...) {
		rollbackDraft()
		if isHuman {
			t.restoreRejectedHumanDraftIfEmpty(targetSessionID, rawText, atts, quotes)
		}
		return false
	}
	return true
}

// restoreRejectedHumanDraftIfEmpty 在压缩期拦截发送时兜底把已清空的草稿原样退回目标会话输入框，避免丢稿。
func (t *Controller) restoreRejectedHumanDraftIfEmpty(sessionID, rawText string, atts []state.PendingAttachment, quotes []state.DraftQuote) {
	a := t.App
	cur := a.SnapshotSessionDraft(sessionID)
	if strings.TrimSpace(cur.Text) != "" || len(cur.Attachments) > 0 || len(cur.Quotes) > 0 {
		return
	}
	sessionops.RestoreSessionDraftWithQuotes(a, sessionID, rawText, atts, quotes, true)
	deskwin.NotifyPopoutWindows(a)
}
