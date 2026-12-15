// step_stream.go 封装默认推理单步流式拉取、草稿快照、异常截断/空回复自愈以及向微内核提交的纯数值账本结算。
package harness

import (
	"context"
	"strings"
	"sync"
	"time"

	"plume/internal/core/agent"
	"plume/internal/core/agent/compaction"
	"plume/internal/core/agent/guard"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

func (h *DefaultHarness) streamStep(
	ctx context.Context,
	model agent.Model,
	sessionID string,
	head session.DraftHead,
	startedAt int64,
	history []llm.Message,
	opts llm.StreamOptions,
	cb agent.TurnCallbacks,
) (llm.Message, int64, int, error) {
	store := h.kernel.Store()
	var (
		mu                sync.Mutex
		partialText       strings.Builder
		partialThink      strings.Builder
		firstWordAt       int64
		thinkingStartedAt time.Time
		thinkingMS        int64
		discardedOut      int
	)
	updateDraft := func() {
		mu.Lock()
		blocks := draftContentSnapshot(partialThink.String(), partialText.String())
		mu.Unlock()
		if len(blocks) == 0 || store == nil {
			return
		}
		// 草稿为崩溃恢复辅助，单次写入失败由下一次增量重试覆盖。
		_ = store.UpdateDraft(context.WithoutCancel(ctx), sessionID, head, blocks)
	}
	closeThink := func() {
		if !thinkingStartedAt.IsZero() && thinkingMS == 0 {
			thinkingMS = max(int64(1), time.Since(thinkingStartedAt).Milliseconds())
		}
	}

	onText := func(delta string) {
		mu.Lock()
		closeThink()
		if firstWordAt == 0 && delta != "" {
			firstWordAt = time.Now().UnixMilli()
		}
		partialText.WriteString(delta)
		mu.Unlock()
		if cb.OnText != nil {
			cb.OnText(delta)
		}
		updateDraft()
	}
	onThinking := func(delta string) {
		mu.Lock()
		if thinkingStartedAt.IsZero() && delta != "" {
			thinkingStartedAt = time.Now()
		}
		partialThink.WriteString(delta)
		mu.Unlock()
		if cb.OnThinking != nil {
			cb.OnThinking(delta)
		}
		updateDraft()
	}
	onReset := func() {
		mu.Lock()
		discardedOut += compaction.EstimateTextTokens(partialText.String()) + compaction.EstimateTextTokens(partialThink.String())
		partialText.Reset()
		partialThink.Reset()
		firstWordAt = 0
		thinkingStartedAt = time.Time{}
		thinkingMS = 0
		mu.Unlock()
		if store != nil {
			_ = store.DropDraft(context.WithoutCancel(ctx), sessionID)
		}
		if cb.OnReset != nil {
			cb.OnReset()
		}
	}

	var reply llm.Message
	var modelErr error
	if rich, ok := model.(agent.RichModel); ok {
		reply, modelErr = rich.StreamWithOptions(ctx, history, opts, llm.StreamCallbacks{
			OnText:         onText,
			OnThinking:     onThinking,
			OnToolUseStart: cb.OnToolUseStart,
			OnToolUseDelta: cb.OnToolUseDelta,
			OnToolUse:      cb.OnToolUse,
			OnRetry:        cb.OnRetry,
			OnReset:        onReset,
		})
	} else {
		reply, modelErr = model.Stream(ctx, history, onText)
	}
	mu.Lock()
	closeThink()
	finalThinkingMS, finalFirstWord, finalDiscarded := thinkingMS, firstWordAt, discardedOut
	mu.Unlock()
	if reply.StartedAt == 0 {
		reply.StartedAt = startedAt
	}
	if reply.FirstWordAt == 0 && finalFirstWord != 0 {
		reply.FirstWordAt = finalFirstWord
	}
	if reply.FinishedAt == 0 {
		reply.FinishedAt = time.Now().UnixMilli()
	}
	if reply.Timestamp == 0 {
		reply.Timestamp = reply.FinishedAt
	}
	return reply, finalThinkingMS, finalDiscarded, modelErr
}

// handleAbnormalReply 处理输出截断（纯文本续写/纯思考收敛降档/工具调用截断拆小）与完全空回复自愈。
func (h *DefaultHarness) handleAbnormalReply(
	ctx context.Context, req agent.TurnRequest, stepOpts llm.StreamOptions, reply llm.Message, calls []llm.Content,
	thinkingMS int64, stepSpend *compaction.SpendStepContext, cb agent.TurnCallbacks,
	recovery *guard.RecoveryTracker, nextNote *string, thinkingOverride *llm.ThinkingEffort,
) (handled, cont bool, stopReason session.TurnStopReason, stopErr string, err error) {
	if reply.StopReason == llm.StopLength {
		h.recordStepSpend(ctx, req.SessionID, req.ProviderID, req.ModelID, req.Pricing, reply, thinkingMS, 0, 0, 0, stepSpend)
		if len(calls) > 0 {
			note, exhausted, reason := recovery.OnTruncatedToolCalls()
			errRes := rejectedBatchResults(calls, "Tool call arguments were truncated at max_tokens.")
			emitRejectedToolBatch(calls, errRes, cb)
			if aErr := h.appendToolResults(ctx, req.SessionID, errRes); aErr != nil {
				return true, false, session.StopReasonError, aErr.Error(), aErr
			}
			if exhausted {
				return true, false, session.StopReasonError, reason, nil
			}
			*nextNote = note
			return true, true, "", "", nil
		}
		if isThinkingOnlyReply(reply) {
			note, exhausted, reason := recovery.OnThinkingMaxTokens()
			if exhausted {
				return true, false, session.StopReasonMaxTurns, reason, nil
			}
			if thinkingOverride != nil {
				supportsThinking := stepOpts.SupportsThinking == nil || *stepOpts.SupportsThinking
				curEffort := llm.EffectiveThinking(stepOpts.Thinking, supportsThinking, stepOpts.ThinkingOptions)
				if stepped := llm.StepDownThinkingEffort(curEffort, stepOpts.ThinkingOptions); stepped != "" && stepped != curEffort {
					*thinkingOverride = stepped
				}
			}
			*nextNote = note
			return true, true, "", "", nil
		}
		note, exhausted, reason := recovery.OnMaxTokens()
		if exhausted {
			return true, false, session.StopReasonMaxTurns, reason, nil
		}
		*nextNote = note
		return true, true, "", "", nil
	}
	if !hasDeliverableContent(reply) {
		h.recordStepSpend(ctx, req.SessionID, req.ProviderID, req.ModelID, req.Pricing, reply, thinkingMS, 0, 0, 0, stepSpend)
		note, exhausted, reason := recovery.OnEmptyReply(guard.EmptyReplyHint(req.SessionID, req.Waiters))
		if exhausted {
			return true, false, session.StopReasonError, reason, nil
		}
		*nextNote = note
		return true, true, "", "", nil
	}
	return false, false, "", "", nil
}

func buildStepSpendContext(prepared preparedStepContext, ctxRec session.ContextRecord, discardedOut int) *compaction.SpendStepContext {
	secs := make([]compaction.SectionInput, 0, len(prepared.Sections))
	for _, s := range prepared.Sections {
		secs = append(secs, compaction.SectionInput{ID: s.ID, Text: s.Text})
	}
	return &compaction.SpendStepContext{
		System:           prepared.System,
		Sections:         secs,
		Tools:            prepared.Tools,
		Messages:         prepared.Messages,
		CompactionsCount: len(ctxRec.Compactions),
		ViewsAt:          ctxRec.ViewsAt,
		WithheldCount:    len(ctxRec.Withheld),
		DiscardedOutput:  discardedOut,
	}
}

func (h *DefaultHarness) recordStepSpend(
	ctx context.Context,
	sessionID, fallbackProvider, fallbackModel string,
	pricing *llm.ModelPricing,
	reply llm.Message,
	thinkingMS int64,
	toolsCount, toolErrors int,
	toolMS int64,
	stepCtx *compaction.SpendStepContext,
) {
	if h == nil || h.kernel == nil || h.kernel.Store() == nil || reply.Usage == nil {
		return
	}
	u := *reply.Usage
	u.Input = max(0, u.Input)
	u.Output = max(0, u.Output)
	u.CacheRead = max(0, u.CacheRead)
	u.CacheWrite = max(0, u.CacheWrite)
	if u.Input+u.Output+u.CacheRead+u.CacheWrite == 0 {
		return
	}
	provider := strings.TrimSpace(reply.Provider)
	if provider == "" {
		provider = strings.TrimSpace(fallbackProvider)
	}
	modelID := strings.TrimSpace(reply.Model)
	if modelID == "" {
		modelID = strings.TrimSpace(fallbackModel)
	}
	effPricing := agent.ResolveEffectivePricing(provider, modelID, pricing)
	cost, priced := agent.ComputeSpendCost(u, effPricing)
	tmp := session.SpendRecord{
		SessionID: sessionID, Provider: provider, Model: modelID,
		Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite,
		Cost: cost, Priced: priced,
	}
	h.kernel.SpendTracker().PopulateSpendRecord(&tmp, stepCtx, reply, effPricing)
	ts := reply.FinishedAt
	if ts == 0 {
		ts = reply.Timestamp
	}
	tmp.Timestamp = ts
	if thinkingMS > 0 {
		tms := thinkingMS
		tmp.ThinkingMS = &tms
	}
	if toolsCount > 0 {
		tc, te, tm := toolsCount, toolErrors, toolMS
		tmp.Tools, tmp.ToolErrors, tmp.ToolMS = &tc, &te, &tm
	}
	// 账本落盘为辅助计量，不覆盖主对话返回错误。
	_ = h.kernel.RecordSpend(ctx, agent.TurnSpendInput{
		Record:      tmp,
		StartedAt:   reply.StartedAt,
		FirstWordAt: reply.FirstWordAt,
		FinishedAt:  reply.FinishedAt,
		Pricing:     effPricing,
		HasParts:    true,
	})
}

func (h *DefaultHarness) appendToolResults(ctx context.Context, sessionID string, results []llm.Content) error {
	toolMsg := llm.Message{
		Role:      llm.RoleUser,
		Content:   results,
		Timestamp: time.Now().UnixMilli(),
	}
	_, err := h.kernel.Store().AppendReturningSeq(context.WithoutCancel(ctx), sessionID, toolMsg)
	return err
}

func syntheticMidTurnMessage(text string) llm.Message {
	return llm.Message{
		Role:      llm.RoleUser,
		Content:   []llm.Content{{Type: "text", Text: text}},
		Timestamp: time.Now().UnixMilli(),
		Synthetic: true,
		MidTurn:   true,
	}
}

func draftContentSnapshot(thinking, text string) []llm.Content {
	var blocks []llm.Content
	if thinking != "" {
		blocks = append(blocks, llm.Content{Type: "thinking", Thinking: thinking})
	}
	if text != "" {
		blocks = append(blocks, llm.Content{Type: "text", Text: text})
	}
	return blocks
}

func hasDeliverableContent(m llm.Message) bool {
	if strings.TrimSpace(m.ErrorMessage) != "" {
		return true
	}
	for _, b := range m.Content {
		switch b.Type {
		case "text":
			if strings.TrimSpace(b.Text) != "" {
				return true
			}
		case "tool_use":
			return true
		case "image":
			if b.Data != "" || b.Path != "" {
				return true
			}
		}
	}
	return false
}

func isThinkingOnlyReply(m llm.Message) bool {
	if hasDeliverableContent(m) {
		return false
	}
	for _, b := range m.Content {
		if b.Type == "thinking" && strings.TrimSpace(b.Thinking) != "" {
			return true
		}
	}
	return false
}

func hasReplyContent(m llm.Message) bool {
	if strings.TrimSpace(m.ErrorMessage) != "" {
		return true
	}
	for _, b := range m.Content {
		switch b.Type {
		case "text":
			if b.Text != "" {
				return true
			}
		case "thinking":
			if b.Thinking != "" {
				return true
			}
		case "tool_use":
			return true
		case "image":
			if b.Data != "" || b.Path != "" {
				return true
			}
		}
	}
	return false
}

func continuePromptText(custom string) string {
	if s := strings.TrimSpace(custom); s != "" {
		return s
	}
	return "请接着刚才中断的地方继续回答，不要重复已经写过的内容。"
}
