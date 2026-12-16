// step_observe.go 负责默认循环的脱敏诊断轨迹上报、步骤边界插话/协作保信消费、步数预算与 step.end 钩子结算。
package harness

import (
	"context"
	"fmt"
	"strings"
	"time"

	"plume/internal/core/agent"
	"plume/internal/core/agent/compaction"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/guard"
	"plume/internal/core/agent/runtime/diagnostics"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/redact"
)

type turnTraceState struct {
	sessionID  string
	turnID     string
	turnNo     int
	isTopLevel bool
	startedAt  int64
	lastSystem string
}

func (h *DefaultHarness) beginTurnObservation(ctx context.Context, req *agent.TurnRequest) turnTraceState {
	k := h.kernel
	store := k.Store()
	req.TurnID = agent.EnsureTurnID(req.TurnID)
	turnNo := 1
	if store != nil && req.SessionID != "" {
		if msgs, err := store.Messages(ctx, req.SessionID); err == nil {
			n := 0
			for _, m := range msgs {
				if m.Role == llm.RoleUser && !m.IsToolResultOnly() && !m.Synthetic {
					n++
				}
			}
			if n > 0 {
				turnNo = n
			}
		}
	}
	st := turnTraceState{
		sessionID: req.SessionID, turnID: req.TurnID, turnNo: turnNo,
		isTopLevel: k.IsTopLevelSession(ctx, *req), startedAt: time.Now().UnixMilli(),
	}
	obs := k.Observer()
	if obs == nil || strings.TrimSpace(req.SessionID) == "" {
		return st
	}
	summary := "turn start"
	if req.Continue {
		summary = "turn continue"
	}
	obs.RecordObservation(diagnostics.Observation{
		SessionID: req.SessionID, At: st.startedAt, Source: diagnostics.SourceLifecycle,
		Status: diagnostics.StatusRunning, Turn: turnNo, Summary: summary,
		Detail: redact.Text("turnId=" + req.TurnID), StartedAt: st.startedAt,
	})
	if !req.Continue && strings.TrimSpace(req.Text) != "" {
		src, sum := diagnostics.SourceUser, "user message"
		if isBackgroundDeliveryPayload(req.Text) {
			src, sum = diagnostics.SourceNotice, "background delivery"
		}
		obs.RecordObservation(diagnostics.Observation{
			SessionID: req.SessionID, At: st.startedAt, Source: src,
			Status: diagnostics.StatusDone, Turn: turnNo, Summary: sum,
			Input: redact.Text(diagnostics.ClipText(req.Text, diagnostics.MaxSnippetRunes)),
		})
	}
	return st
}

func (h *DefaultHarness) wrapStepCallbacks(turn turnTraceState, step int, cb agent.TurnCallbacks) agent.TurnCallbacks {
	if h.kernel.Observer() == nil || strings.TrimSpace(turn.sessionID) == "" {
		return cb
	}
	wrapped := cb
	origOnRetry := cb.OnRetry
	wrapped.OnRetry = func(n llm.RetryNotice) {
		h.observeRetry(turn, step, n)
		if origOnRetry != nil {
			origOnRetry(n)
		}
	}
	return wrapped
}

func (h *DefaultHarness) observeRetry(turn turnTraceState, step int, n llm.RetryNotice) {
	reqID := fmt.Sprintf("%s-s%d", turn.turnID, step+1)
	diagnostics.RecordRetry(
		h.kernel.Observer(), turn.sessionID, turn.turnNo, time.Now().UnixMilli(),
		reqID, string(n.Track), n.Attempt, n.MaxAttempts, n.Infinite, n.Delay.Milliseconds(), n.Reason, n.Detail,
	)
}

func (h *DefaultHarness) observeCompaction(ev compaction.ProgressEvent) {
	diagnostics.RecordCompaction(
		h.kernel.Observer(), ev.SessionID, time.Now().UnixMilli(),
		string(ev.Stage), ev.Via, ev.Reason, ev.Error, ev.Manual, ev.BeforeMsgs, ev.AfterMsgs,
	)
}

func (h *DefaultHarness) observeModelStep(
	turn *turnTraceState,
	step int,
	startedAt int64,
	req agent.TurnRequest,
	prepared preparedStepContext,
	reply llm.Message,
	modelErr, ctxErr error,
) {
	obs := h.kernel.Observer()
	if obs == nil || turn == nil || strings.TrimSpace(turn.sessionID) == "" {
		return
	}
	finishedAt := reply.FinishedAt
	if finishedAt <= 0 {
		finishedAt = time.Now().UnixMilli()
	}
	status, detail := diagnostics.StatusDone, ""
	if ctxErr != nil && modelErr == nil {
		status, detail = diagnostics.StatusInterrupted, redact.Text(ctxErr.Error())
	} else if modelErr != nil {
		status, detail = diagnostics.StatusError, redact.Text(modelErr.Error())
	}
	provider, modelID := strings.TrimSpace(reply.Provider), strings.TrimSpace(reply.Model)
	if provider == "" {
		provider = strings.TrimSpace(req.ProviderID)
	}
	if modelID == "" {
		modelID = strings.TrimSpace(req.ModelID)
	}
	var usageSnap *diagnostics.UsageSnapshot
	if reply.Usage != nil {
		cost, _ := agent.ComputeSpendCost(*reply.Usage, req.Pricing)
		usageSnap = &diagnostics.UsageSnapshot{
			Input: max(0, reply.Usage.Input), Output: max(0, reply.Usage.Output),
			CacheRead: max(0, reply.Usage.CacheRead), CacheWrite: max(0, reply.Usage.CacheWrite), CostUSD: cost,
		}
	}
	reqID := fmt.Sprintf("%s-s%d", turn.turnID, step+1)
	if strings.TrimSpace(prepared.System) != "" && prepared.System != turn.lastSystem {
		turn.lastSystem = prepared.System
		diagnostics.RecordSystem(obs, turn.sessionID, turn.turnNo, startedAt, reqID, prepared.System, len(prepared.Sections))
	}
	msgAnys := make([]any, len(prepared.Messages))
	for i := range prepared.Messages {
		msgAnys[i] = prepared.Messages[i]
	}
	summary := fmt.Sprintf("request step %d (%d msgs, %d tools) -> %s",
		step+1, len(prepared.Messages), len(prepared.Tools), string(reply.StopReason))
	obsEntry := diagnostics.Observation{
		SessionID: turn.sessionID, At: finishedAt, Source: diagnostics.SourceRequest, Status: status,
		Turn: turn.turnNo, Summary: redact.Text(summary), Detail: detail,
		RequestID: reqID, Provider: provider, Model: modelID,
		StartedAt: startedAt, FinishedAt: finishedAt, DurationMs: max(int64(0), finishedAt-startedAt), Usage: usageSnap,
	}
	obs.RecordRequest(obsEntry, prepared.System, prepared.Tools, msgAnys)
	if thinking := replyThinkingText(reply); thinking != "" {
		diagnostics.RecordThinking(obs, turn.sessionID, turn.turnNo, startedAt, finishedAt, reqID, provider, modelID, thinking)
	}
	diagnostics.RecordAssistant(obs, turn.sessionID, turn.turnNo, startedAt, finishedAt, reqID, provider, modelID, string(reply.StopReason), reply.Text(), status, detail)
}

func replyThinkingText(reply llm.Message) string {
	var parts []string
	for _, c := range reply.Content {
		if c.Type == "thinking" && strings.TrimSpace(c.Thinking) != "" {
			parts = append(parts, c.Thinking)
		}
	}
	return strings.Join(parts, "\n")
}

func isBackgroundDeliveryPayload(text string) bool {
	return strings.Contains(text, "<background_job ") ||
		strings.Contains(text, "<background_monitor ") ||
		strings.Contains(text, "<scheduled_wakeup ")
}

func (h *DefaultHarness) drainHeldCollabIntoSession(ctx context.Context, sessionID string, cb agent.TurnCallbacks) {
	hub, store := h.kernel.CollabHub(), h.kernel.Store()
	if hub == nil || store == nil || sessionID == "" {
		return
	}
	batch := hub.DrainHeld(sessionID)
	if batch.Empty() {
		return
	}
	msg := llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: batch.Text}}, Synthetic: true, Timestamp: time.Now().UnixMilli()}
	meta := batchDeliveryMeta(batch)
	seq, err := store.AppendRecord(context.WithoutCancel(ctx), sessionID, session.Record{Message: msg, Delivery: meta})
	if err != nil {
		hub.RestoreHeld(sessionID, batch)
		return
	}
	if meta != nil && cb.OnDelivery != nil {
		cb.OnDelivery(batch.Text, meta, seq)
	}
}

func (h *DefaultHarness) consumeCollabBoundary(ctx context.Context, sessionID string, ending bool, cb agent.TurnCallbacks) bool {
	store := h.kernel.Store()
	if ctx.Err() != nil || store == nil || sessionID == "" {
		return false
	}
	hub := h.kernel.CollabHub()
	if hub == nil {
		return false
	}
	batch, ok := hub.ConsumeBoundary(sessionID, ending, nil, true)
	if !ok || batch.Empty() {
		return false
	}
	if ctx.Err() != nil {
		hub.RestoreHeld(sessionID, batch)
		return false
	}
	msg := llm.Message{
		Role:      llm.RoleUser,
		Content:   []llm.Content{{Type: "text", Text: batch.Text}},
		Synthetic: true,
		MidTurn:   true,
		Timestamp: time.Now().UnixMilli(),
	}
	meta := batchDeliveryMeta(batch)
	seq, err := store.AppendRecord(context.WithoutCancel(ctx), sessionID, session.Record{Message: msg, Delivery: meta})
	if err != nil {
		hub.RestoreHeld(sessionID, batch)
		return false
	}
	if meta != nil && cb.OnDelivery != nil {
		cb.OnDelivery(batch.Text, meta, seq)
	}
	return true
}

func (h *DefaultHarness) consumeBackgroundNoticeBoundary(ctx context.Context, sessionID string, cb agent.TurnCallbacks) bool {
	store := h.kernel.Store()
	if ctx.Err() != nil || store == nil || sessionID == "" {
		return false
	}
	bus := h.kernel.DeliveryBus()
	if bus == nil {
		return false
	}
	notices := bus.DrainBackgroundNotices(sessionID)
	if len(notices) == 0 {
		return false
	}
	if ctx.Err() != nil {
		bus.RestoreBackgroundNotices(sessionID, notices)
		return false
	}
	body, meta := delivery.FormatSystemNoticesBatch(notices)
	if strings.TrimSpace(body) == "" {
		return false
	}
	msg := llm.Message{
		Role:      llm.RoleUser,
		Content:   []llm.Content{{Type: "text", Text: body}},
		Synthetic: true,
		MidTurn:   true,
		Timestamp: time.Now().UnixMilli(),
	}
	seq, err := store.AppendRecord(context.WithoutCancel(ctx), sessionID, session.Record{Message: msg, Delivery: meta})
	if err != nil {
		bus.RestoreBackgroundNotices(sessionID, notices)
		return false
	}
	if meta != nil && cb.OnDelivery != nil {
		cb.OnDelivery(body, meta, seq)
	}
	return true
}

func (h *DefaultHarness) consumeSteeredBoundary(ctx context.Context, req agent.TurnRequest, cb agent.TurnCallbacks) bool {
	if ctx.Err() != nil {
		return false
	}
	store := h.kernel.Store()
	consumer := req.ConsumeSteered
	if consumer == nil && req.SessionID != "" {
		bus := h.kernel.DeliveryBus()
		consumer = func() (session.QueueItem, func(), bool) {
			return bus.PeekSteered(req.SessionID)
		}
	}
	if consumer == nil {
		return false
	}
	item, confirmRemoved, ok := consumer()
	if !ok {
		return false
	}
	var content []llm.Content
	content = append(content, item.Attachments...)
	if item.Text != "" || len(content) == 0 {
		content = append(content, llm.Content{Type: "text", Text: item.Text})
	}
	msg := llm.Message{
		Role:        llm.RoleUser,
		Content:     content,
		DisplayText: item.DisplayText,
		Attachments: append([]llm.FileAttachment(nil), item.FileRefs...),
		Timestamp:   time.Now().UnixMilli(),
		Steered:     true,
	}
	seq, err := store.AppendRecord(context.WithoutCancel(ctx), req.SessionID, session.Record{
		ClientID:   item.ID,
		Origin:     item.Origin,
		FromPlugin: item.FromPlugin,
		Message:    msg,
	})
	if err != nil {
		return false
	}
	// 落库成功后立即清理 SQLite queue 表：优先经宿主串行 FIFO 通道，杜绝与异步 Enqueue/PushSteered 乱序复活。
	if item.ID != "" && req.SessionID != "" {
		if req.RemoveQueueItem != nil {
			req.RemoveQueueItem(item.ID)
		} else if store != nil {
			if rErr := store.RemoveQueueItem(context.WithoutCancel(ctx), req.SessionID, item.ID); rErr != nil {
				// 兜底直删失败不阻断对话推进。
				_ = rErr
			}
		}
	}
	if cb.OnSteered != nil {
		cb.OnSteered(item, seq)
	}
	if confirmRemoved != nil {
		confirmRemoved()
	}
	return true
}

func (h *DefaultHarness) consumeStepBoundary(
	ctx context.Context,
	req agent.TurnRequest,
	cb agent.TurnCallbacks,
	ending bool,
	repWatch *guard.RepetitionWatch,
	recovery *guard.RecoveryTracker,
	wfTrack *workflow.TurnTracker,
	pendingSteering *delivery.SteeringMode,
	nextSyntheticNote *string,
) bool {
	if h.consumeSteeredBoundary(ctx, req, cb) {
		if recovery != nil {
			recovery.ResetNormalProgress()
		}
		if repWatch != nil {
			repWatch.ResetForNewUserTurn()
		}
		if wfTrack != nil {
			wfTrack.ResetForSteer()
		}
		*pendingSteering = delivery.SteeringInline
		*nextSyntheticNote = ""
		return true
	}
	if h.consumeCollabBoundary(ctx, req.SessionID, ending, cb) {
		if recovery != nil {
			recovery.ResetNormalProgress()
		}
		*nextSyntheticNote = ""
		return true
	}
	if h.consumeBackgroundNoticeBoundary(ctx, req.SessionID, cb) {
		if recovery != nil {
			recovery.ResetNormalProgress()
		}
		*nextSyntheticNote = ""
		return true
	}
	return false
}

func batchDeliveryMeta(batch delivery.Batch) *session.RecordDeliveryMeta {
	sum, ok := batch.DeliverySummary()
	if !ok {
		return nil
	}
	return &session.RecordDeliveryMeta{
		Kind: sum.Kind, SourceSession: sum.SourceSession,
		Status: sum.Status, Summary: sum.Summary, Details: sum.Details,
	}
}
