// turn_acc.go 实现外部执行引擎流式事件聚合器 TurnAcc：支持 v2.2 文件前像事件、步数预算监控与轮末单次真实用量计费。
package engine

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

// TurnAccConfig 描述构造外部执行引擎回合聚合器所需的纯后端依赖、模型规格与回调。
type TurnAccConfig struct {
	Deps              Deps
	Kernel            *agent.Kernel
	Store             *session.Store
	TurnID            string
	SessionID         string
	AgentID           string
	HasMCPBridge      bool
	Model             ModelSpec
	Pricing           *llm.ModelPricing
	Callbacks         agent.TurnCallbacks
	FileObs           *FileObserver
	Budget            *BudgetWatcher
	OnTitle           func(ctx context.Context, store *session.Store, sid, title string)
	InitialLastSeq    int
	HasInitialLastSeq bool
}

// TurnAcc 串行聚合外部执行引擎单回合内的思考、正文、工具、文件变更与上下文估算事件，并负责终态收口与单次计费。
type TurnAcc struct {
	sem                                     chan struct{}
	finished, hasMCPBridge                  bool
	deps                                    Deps
	kernel                                  *agent.Kernel
	store                                   *session.Store
	turnID, sessionID, agentID              string
	model                                   ModelSpec
	pricing                                 *llm.ModelPricing
	cb                                      agent.TurnCallbacks
	fileObs                                 *FileObserver
	budget                                  *BudgetWatcher
	onTitle                                 func(ctx context.Context, store *session.Store, sid, title string)
	turnStartedAt, startedAt, firstWordAt   int64
	turnFirstWordAt                         int64
	stepIdx, lastReplySeq, lastCommittedSeq int
	totalTools, toolErrors                  int
	toolMS                                  int64
	thinking, text                          strings.Builder
	toolOrder                               []string
	tools                                   map[string]*engineToolAcc
	pendingSteps                            []*engineStepSnap
	sawAnyText, sawAnyThinking, sawAnyEvent bool
	lastEstimate                            *session.ContextEstimate
}

// NewTurnAcc 构造外部执行引擎回合聚合器。
func NewTurnAcc(cfg TurnAccConfig) *TurnAcc {
	nowMs := time.Now().UnixMilli()
	store := cfg.Store
	if store == nil {
		store = cfg.Deps.Store
	}
	initialCommitted := -1
	if cfg.HasInitialLastSeq {
		initialCommitted = cfg.InitialLastSeq
	}
	return &TurnAcc{
		sem:              make(chan struct{}, 1),
		deps:             cfg.Deps,
		kernel:           cfg.Kernel,
		store:            store,
		turnID:           cfg.TurnID,
		sessionID:        cfg.SessionID,
		agentID:          cmp.Or(strings.TrimSpace(cfg.AgentID), strings.TrimSpace(cfg.Model.AgentID), strings.TrimSpace(cfg.Model.ProviderID)),
		hasMCPBridge:     cfg.HasMCPBridge,
		model:            cfg.Model,
		pricing:          cfg.Pricing,
		cb:               cfg.Callbacks,
		fileObs:          cfg.FileObs,
		budget:           cfg.Budget,
		onTitle:          cfg.OnTitle,
		turnStartedAt:    nowMs,
		startedAt:        nowMs,
		lastReplySeq:     -1,
		lastCommittedSeq: initialCommitted,
	}
}

// SawAnyEvent 线程安全地报告本回合是否已收到过至少一条上行流式事件。
func (acc *TurnAcc) SawAnyEvent() bool {
	if acc == nil {
		return false
	}
	acc.sem <- struct{}{}
	saw := acc.sawAnyEvent
	<-acc.sem
	return saw
}

func (acc *TurnAcc) ensureToolLocked(id, name string) *engineToolAcc {
	if acc.tools == nil {
		acc.tools = map[string]*engineToolAcc{}
	}
	if id == "" {
		id = fmt.Sprintf("eng-call-%d", len(acc.toolOrder)+1)
		if name == "" && len(acc.toolOrder) > 0 {
			id = acc.toolOrder[len(acc.toolOrder)-1]
		}
	}
	if entry, ok := acc.tools[id]; ok {
		entry.name = cmp.Or(name, entry.name)
		return entry
	}
	entry := &engineToolAcc{id: id, name: name}
	acc.tools[id] = entry
	acc.toolOrder = append(acc.toolOrder, id)
	return entry
}

// HandleEvent 在事件信号量保护下处理单条流式事件，并将所有外部 UI 回调延迟到锁外执行。
func (acc *TurnAcc) HandleEvent(ctx context.Context, ev pluginapi.EngineTurnEvent) {
	acc.sem <- struct{}{}
	if acc.finished {
		<-acc.sem
		return
	}
	// 因为 warning 属于非进度类提示（如原会话失效回落重建告警），不应将启动前即失败的回合误判为已受理进展。
	if ev.Kind != "warning" {
		acc.sawAnyEvent = true
	}
	postFn := acc.applyEventLocked(ctx, ev)
	<-acc.sem
	if acc.budget != nil {
		acc.budget.ObserveEvent(ev)
	}
	if postFn != nil {
		postFn()
	}
}

func (acc *TurnAcc) applyEventLocked(ctx context.Context, ev pluginapi.EngineTurnEvent) func() {
	switch ev.Kind {
	case "thinking":
		if ev.Text != "" {
			var stepPost func()
			if len(acc.toolOrder) > 0 {
				stepPost = acc.advanceStepLocked(ctx)
			}
			acc.thinking.WriteString(ev.Text)
			acc.sawAnyThinking = true
			return combinePostFns(stepPost, func() { callIf(acc.cb.OnThinking, ev.Text) })
		}
	case "text":
		if ev.Text != "" {
			var stepPost func()
			if len(acc.toolOrder) > 0 {
				stepPost = acc.advanceStepLocked(ctx)
			}
			nowMs := time.Now().UnixMilli()
			acc.firstWordAt = cmp.Or(acc.firstWordAt, nowMs)
			acc.turnFirstWordAt = cmp.Or(acc.turnFirstWordAt, nowMs)
			acc.text.WriteString(ev.Text)
			acc.sawAnyText = true
			return combinePostFns(stepPost, func() { callIf(acc.cb.OnText, ev.Text) })
		}
	case "tool_use_start", "tool_use_delta", "tool_start", "tool_output_delta", "tool_done":
		return acc.applyToolEventLocked(ctx, ev)
	case "file_will_write":
		acc.fileObs.RecordFileWillWrite(ev)
	case "file_changed":
		acc.fileObs.RecordFileChanged(ev)
	case "retry":
		n := llm.RetryNotice{
			Track: llm.FailureUpstream, Attempt: ev.Attempt, MaxAttempts: ev.MaxAttempts,
			Infinite: ev.MaxAttempts <= 0, Delay: time.Duration(max(0, ev.RetryAfterMs)) * time.Millisecond, Reason: ev.Text,
		}
		return func() { callIf(acc.cb.OnRetry, n) }
	case "context_estimate":
		if ev.UsedTokens > 0 || ev.WindowTokens > 0 {
			est := MergeContextEstimate(acc.lastEstimate, ev.UsedTokens, ev.WindowTokens)
			acc.lastEstimate = &est
			return func() { callIf(acc.cb.OnContextEstimate, est) }
		}
	case "compaction":
		return acc.applyCompactionEventLocked(ctx, ev)
	case "session_title":
		if title := strings.TrimSpace(ev.Text); title != "" && acc.onTitle != nil {
			onTitle, store, sid := acc.onTitle, acc.store, acc.sessionID
			return func() { onTitle(ctx, store, sid, title) }
		}
	case "step_start":
		return acc.advanceStepLocked(ctx)
	case "warning":
		if msg := strings.TrimSpace(ev.Text); msg != "" {
			return func() { callIf(acc.cb.OnWarning, msg) }
		}
	}
	return nil
}

func (acc *TurnAcc) applyToolEventLocked(ctx context.Context, ev pluginapi.EngineTurnEvent) func() {
	if acc.hasMCPBridge && ev.ToolName != "" {
		ev.ToolName, _ = NormalizePlumeMCPToolName(ev.ToolName)
	}
	var tc *engineToolAcc
	inPending := false
	if pending := acc.findPendingToolLocked(ev.ToolCallID); pending != nil {
		tc, inPending = pending, true
		tc.name = cmp.Or(ev.ToolName, tc.name)
	} else {
		tc = acc.ensureToolLocked(ev.ToolCallID, ev.ToolName)
	}
	if len(ev.ToolInput) > 0 {
		tc.input = append(json.RawMessage(nil), ev.ToolInput...)
	}
	id := tc.id
	switch ev.Kind {
	case "tool_use_start":
		name := tc.name
		subPost := acc.subagentPostFn(ev.Kind, id, name, tc.input, "", false)
		return combinePostFns(subPost, func() {
			callIf2(acc.cb.OnToolUseStart, id, name)
		})
	case "tool_use_delta":
		tc.partial.WriteString(ev.Text)
		if ev.Text != "" {
			return func() { callIf2(acc.cb.OnToolUseDelta, id, ev.Text) }
		}
	case "tool_start":
		if tc.startedAt.IsZero() {
			tc.startedAt = time.Now()
		}
		call := tc.callBlock()
		acc.fileObs.RecordToolStartIfNeeded(call)
		subPost := acc.subagentPostFn(ev.Kind, id, tc.name, tc.input, "", false)
		return combinePostFns(subPost, func() {
			callIf(acc.cb.OnToolStart, call)
		})
	case "tool_output_delta":
		if chunk := cmp.Or(ev.ToolOutput, ev.Text); chunk != "" {
			tc.liveOutput.WriteString(chunk)
			subPost := acc.subagentPostFn(ev.Kind, id, tc.name, ev.ToolInput, chunk, false)
			return combinePostFns(subPost, func() { callIf2(acc.cb.OnToolOutputDelta, id, chunk) })
		}
	default: // "tool_done"
		out := cmp.Or(ev.ToolOutput, tc.liveOutput.String())
		var durMs int64
		if !tc.startedAt.IsZero() {
			durMs = max(int64(0), time.Since(tc.startedAt).Milliseconds())
		}
		acc.totalTools++
		acc.toolMS += durMs
		if ev.IsError {
			acc.toolErrors++
		}
		tr := llm.Content{
			Type: "tool_result", ToolUseID: id, Name: tc.name, Result: out,
			DiffPath: ev.DiffPath, DiffOld: ev.DiffOld, DiffNew: ev.DiffNew, IsError: ev.IsError, DurationMs: durMs,
		}
		if !ev.IsError && out == "" {
			tr.Summary = "ok"
		}
		tc.result = &tr
		acc.fileObs.RecordToolResultIfNeeded(tr, ev.PreImageState)
		var flushPost func()
		if inPending {
			flushPost = acc.flushCompletedPendingStepsLocked(ctx)
		}
		call := tc.callBlock()
		subPost := acc.subagentPostFn("tool_done", id, tc.name, tc.input, out, ev.IsError)
		return combinePostFns(subPost, combinePostFns(flushPost, func() { callIf2(acc.cb.OnToolDone, call, tr) }))
	}
	return nil
}

// Finalize 收口本轮全部未落盘步（含中断未完成工具自动补齐合成 interrupted tool_result）、落盘上下文估算，
// 并严格按外部引擎终态真实 Usage 调用 Kernel.RecordSpend 记账一次（绝不拿 context_estimate 冒充 InputTokens）。
func (acc *TurnAcc) Finalize(ctx context.Context, result agent.TurnResult, engRes pluginapi.EngineTurnResult, runErr error) (agent.TurnResult, error) {
	acc.sem <- struct{}{}
	acc.finished = true
	var fbThink, fbText string
	var fbStepPost func()
	if (!acc.sawAnyThinking && engRes.Thinking != "") || (!acc.sawAnyText && engRes.Text != "") {
		if len(acc.toolOrder) > 0 {
			fbStepPost = acc.advanceStepLocked(ctx)
		}
		if !acc.sawAnyThinking && engRes.Thinking != "" {
			acc.thinking.WriteString(engRes.Thinking)
			fbThink = engRes.Thinking
		}
		if !acc.sawAnyText && engRes.Text != "" {
			nowMs := time.Now().UnixMilli()
			acc.firstWordAt = cmp.Or(acc.firstWordAt, nowMs)
			acc.turnFirstWordAt = cmp.Or(acc.turnFirstWordAt, nowMs)
			acc.text.WriteString(engRes.Text)
			fbText = engRes.Text
		}
	}
	llmStop, stopReason, stopErr, finalErr := ResolveStopOutcome(ctx, engRes, runErr)
	finalChanges := acc.fileObs.Finish(ctx)
	pendingPost, pendingErr := acc.flushAllPendingStepsLocked(ctx)
	usage, lastEst, stepIdx := BuildUsage(engRes), acc.lastEstimate, acc.stepIdx
	nowMs := time.Now().UnixMilli()
	replyMsg := llm.Message{
		Role: llm.RoleAssistant, Provider: acc.agentID, Model: acc.model.ModelID,
		StopReason: llmStop, Usage: usage, StartedAt: acc.startedAt, FinishedAt: nowMs, Timestamp: nowMs,
		FileChanges: finalChanges,
	}
	savedSeq, saveErr := -1, error(nil)
	if acc.hasContentLocked() || finalChanges != nil || (stopReason == session.StopReasonError && stopErr != "") {
		bubbleErr := ""
		if stopReason == session.StopReasonError {
			bubbleErr = stopErr
		}
		snap := acc.takeStepSnapLocked()
		replyMsg, savedSeq, saveErr = acc.persistStepSnapLocked(ctx, snap, llmStop, bubbleErr, usage, finalChanges)
	}
	if saveErr == nil && pendingErr != nil {
		saveErr = pendingErr
	}
	lastSeq := acc.lastReplySeq
	totalTools, toolErrors, toolMS := acc.totalTools, acc.toolErrors, acc.toolMS
	turnStartedAt, turnFirstWordAt := acc.turnStartedAt, acc.turnFirstWordAt
	<-acc.sem

	aborted := stopReason != session.StopReasonDone
	if acc.deps.TaskSink != nil && strings.TrimSpace(acc.sessionID) != "" {
		acc.deps.TaskSink.FinishEngineTurn(acc.sessionID, acc.turnID, aborted)
	}
	if acc.deps.OnFinishSubagents != nil {
		acc.deps.OnFinishSubagents(acc.sessionID, acc.turnID, aborted)
	}
	if fbStepPost != nil {
		fbStepPost()
	}
	callIfText(acc.cb.OnThinking, fbThink)
	callIfText(acc.cb.OnText, fbText)
	if pendingPost != nil {
		pendingPost()
	}
	if savedSeq >= 0 {
		callIf2(acc.cb.OnStepSaved, stepIdx, savedSeq)
	}
	if lastEst != nil && acc.store != nil && acc.sessionID != "" {
		// 上下文估算落盘为辅助遥测，失败不覆盖本轮主结果。
		_ = acc.store.UpdateContext(context.WithoutCancel(ctx), acc.sessionID, func(cur *session.ContextRecord) {
			cp := *lastEst
			cur.Estimate = &cp
		})
	}
	// 外部引擎仅在轮末按真实 Usage 记账一次，严禁使用 lastEstimate 伪造 InputTokens。
	if acc.kernel != nil && usage != nil && acc.sessionID != "" {
		turns := stepIdx + 1
		rec := session.SpendRecord{
			SessionID:  acc.sessionID,
			Timestamp:  nowMs,
			Provider:   acc.agentID,
			Model:      acc.model.ModelID,
			Input:      usage.Input,
			Output:     usage.Output,
			CacheRead:  usage.CacheRead,
			CacheWrite: usage.CacheWrite,
			Turns:      &turns,
		}
		if totalTools > 0 {
			tc, te, tm := totalTools, toolErrors, toolMS
			rec.Tools, rec.ToolErrors, rec.ToolMS = &tc, &te, &tm
		}
		_ = acc.kernel.RecordSpend(ctx, agent.TurnSpendInput{
			Record:      rec,
			StartedAt:   turnStartedAt,
			FirstWordAt: turnFirstWordAt,
			FinishedAt:  nowMs,
			Pricing:     acc.pricing,
		})
	}
	result.Reply, result.ReplySeq, result.Steps = replyMsg, lastSeq, stepIdx+1
	if saveErr != nil && finalErr == nil {
		finalErr, stopReason, stopErr = saveErr, session.StopReasonError, saveErr.Error()
	}
	result.Stop = session.TurnStop{Reason: session.StopReasonDone}
	if stopReason != session.StopReasonDone {
		result.Stop = PersistTurnStop(ctx, acc.store, acc.sessionID, stopReason, stopErr)
	}
	return result, finalErr
}
