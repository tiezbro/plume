// tool_batch.go 负责默认推理单步的工具调用批处理（并发只读工具、串行写工具）、参数强转与工作流/防死循环观察。
package harness

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"plume/internal/core/agent"
	"plume/internal/core/agent/compaction"
	"plume/internal/core/agent/guard"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

// coerceReplyToolCalls 在助手回复入库前按各工具 Schema 无歧义强转顶层参数，避免模型字符串化数字/布尔导致执行或回放失败。
func (h *DefaultHarness) coerceReplyToolCalls(reply *llm.Message) {
	reg := h.kernel.Registry()
	if reg == nil || reply == nil {
		return
	}
	for i := range reply.Content {
		part := &reply.Content[i]
		if part.Type != "tool_use" || part.InputMalformed || len(part.Input) == 0 {
			continue
		}
		tool, ok := reg.Lookup(part.Name)
		if !ok {
			continue
		}
		part.Input = guard.CoerceArgs(part.Input, tool.Definition().InputSchema)
	}
}

func (h *DefaultHarness) toolSchemaOf(name string) map[string]any {
	reg := h.kernel.Registry()
	if reg == nil {
		return nil
	}
	if tool, ok := reg.Lookup(name); ok {
		return tool.Definition().InputSchema
	}
	return nil
}

func (h *DefaultHarness) toolKindOf(name string) string {
	reg := h.kernel.Registry()
	if reg == nil {
		return ""
	}
	tool, ok := reg.Lookup(name)
	if !ok {
		return ""
	}
	if mp, ok := tool.(agent.ToolMetadataProvider); ok {
		return string(mp.Meta().Kind)
	}
	if tool.ReadOnly() {
		return "view"
	}
	return "command"
}

func isArtifactReadCall(call llm.Content) bool {
	if call.Name != "read" || len(call.Input) == 0 {
		return false
	}
	var args struct {
		Path string `json:"path"`
	}
	return json.Unmarshal(call.Input, &args) == nil && strings.HasPrefix(strings.TrimSpace(args.Path), "artifact://")
}

func emitRejectedToolBatch(calls, rejected []llm.Content, cb agent.TurnCallbacks) {
	if cb.OnToolDone == nil {
		return
	}
	for i := range calls {
		if i < len(rejected) {
			cb.OnToolDone(calls[i], rejected[i])
		}
	}
}

func rejectedBatchResults(calls []llm.Content, reason string) []llm.Content {
	out := make([]llm.Content, len(calls))
	for i, call := range calls {
		out[i] = llm.Content{
			Type:      "tool_result",
			ToolUseID: call.ID,
			Name:      call.Name,
			Result:    reason,
			IsError:   true,
			Summary:   reason,
		}
	}
	return out
}

func (h *DefaultHarness) executeToolBatch(
	ctx context.Context,
	tc *agent.ToolContext,
	calls []llm.Content,
	hooks []agent.Hook,
	cb agent.TurnCallbacks,
) ([]llm.Content, []json.RawMessage, []bool, bool, string) {
	k := h.kernel
	results := make([]llm.Content, len(calls))
	effectiveInputs := make([]json.RawMessage, len(calls))
	skipRep := make([]bool, len(calls))
	allReadOnly := len(calls) > 0
	for _, call := range calls {
		tool, ok := k.LookupToolFor(tc, call.Name)
		if !ok || !agent.ToolReadOnlyForCall(tool, call.Input) {
			allReadOnly = false
			break
		}
	}
	var cbMu sync.Mutex
	var terminate string
	soloCall := len(calls) == 1 && k.Registry() != nil && len(k.DefinitionsFor(tc)) > 1
	runOne := func(i int) {
		call := calls[i]
		if cb.OnToolStart != nil {
			cbMu.Lock()
			cb.OnToolStart(call)
			cbMu.Unlock()
		}
		start := time.Now()
		callTC := *tc
		callTC.CallID = call.ID
		callTC.CurrentToolInput = call.Input
		callTC.SoloToolCall = soloCall
		k.ObserveToolStart(&callTC, call, start)
		if cb.OnToolOutputDelta != nil {
			callID := call.ID
			callTC.OnOutput = func(chunk string) {
				cbMu.Lock()
				cb.OnToolOutputDelta(callID, chunk)
				cbMu.Unlock()
			}
		}
		out := k.RunSingleTool(ctx, &callTC, call, hooks)
		effectiveCall := call
		if len(callTC.UpdatedToolInput) > 0 && len(callTC.CurrentToolInput) > 0 {
			effectiveCall.Input = callTC.CurrentToolInput
		}
		effectiveInputs[i] = effectiveCall.Input
		if len(out.Content) > compaction.FreshViewLimitBytes && !isArtifactReadCall(effectiveCall) && !compaction.IsInstructionDetails(out.Details) {
			out.Content = compaction.FreshView(tc.Artifacts, tc.SessionID, call.Name, out.Content)
		}
		res := llm.Content{
			AnsweredBy: callTC.AnsweredBy,
			Type:       "tool_result",
			ToolUseID:  call.ID,
			Name:       call.Name,
			Result:     out.Content,
			Images:     out.Images,
			IsError:    out.IsError,
			Status:     out.Status,
			Summary:    out.Summary,
			DiffPath:   out.DiffPath,
			DiffOld:    out.DiffOld,
			DiffNew:    out.DiffNew,
			Changes:    out.Changes,
			Details:    out.Details,
			DurationMs: time.Since(start).Milliseconds(),
		}
		results[i] = res
		k.ObserveToolDone(&callTC, effectiveCall, res, start)
		skipRep[i] = out.SkipRepetition
		if out.Terminate != "" {
			cbMu.Lock()
			terminate = out.Terminate
			cbMu.Unlock()
		}
		if cb.OnToolDone != nil {
			cbMu.Lock()
			cb.OnToolDone(effectiveCall, res)
			cbMu.Unlock()
		}
	}

	i := 0
	for i < len(calls) {
		tool, ok := k.LookupToolFor(tc, calls[i].Name)
		if ok && agent.ToolReadOnlyForCall(tool, calls[i].Input) {
			// 把相邻的只读工具打成一个并发组同时跑。
			j := i + 1
			for j < len(calls) {
				nextTool, nextOK := k.LookupToolFor(tc, calls[j].Name)
				if !nextOK || !agent.ToolReadOnlyForCall(nextTool, calls[j].Input) {
					break
				}
				j++
			}
			var wg sync.WaitGroup
			for idx := i; idx < j; idx++ {
				wg.Add(1)
				n := idx
				go func() {
					defer wg.Done()
					runOne(n)
				}()
			}
			wg.Wait()
			i = j
			continue
		}
		runOne(i)
		i++
	}
	return results, effectiveInputs, skipRep, allReadOnly, terminate
}

// runAndRecordToolStep 执行整批工具、更新重复检测与防空转观察器，并持久化 tool_result 与 spend 账本。
func (h *DefaultHarness) runAndRecordToolStep(
	ctx context.Context, req agent.TurnRequest, tc *agent.ToolContext, reply llm.Message,
	calls []llm.Content, hooks []agent.Hook, cb agent.TurnCallbacks,
	thinkingMS int64, stepSpend *compaction.SpendStepContext,
	repWatch *guard.RepetitionWatch, awaitWatch *guard.AwaitWatch,
	recovery *guard.RecoveryTracker, wfTrack *workflow.TurnTracker,
) (stalledReason, nextNote, terminate string, err error) {
	toolStart := time.Now()
	results, effectiveInputs, skipRep, allReadOnly, term := h.executeToolBatch(ctx, tc, calls, hooks, cb)
	toolMS := time.Since(toolStart).Milliseconds()
	toolErrors := 0
	var notes []string
	for i, r := range results {
		if r.IsError {
			toolErrors++
		}
		if i < len(calls) && !skipRep[i] {
			out := repWatch.Record(calls[i].ID, calls[i].Name, h.toolKindOf(calls[i].Name), effectiveInputs[i], r.Result, r.Images, r.IsError)
			if out.Stalled && stalledReason == "" {
				stalledReason = out.Reason
			} else if out.Nudge != "" {
				notes = append(notes, out.Nudge)
			}
		}
	}
	h.recordStepSpend(ctx, req.SessionID, req.ProviderID, req.ModelID, req.Pricing, reply, thinkingMS, len(calls), toolErrors, toolMS, stepSpend)
	if err := h.appendToolResults(ctx, req.SessionID, results); err != nil {
		return "", "", "", err
	}
	if waitNote := awaitWatch.Observe(req.SessionID, allReadOnly, req.Waiters); waitNote != "" {
		notes = append(notes, waitNote)
	}
	hasProse := strings.TrimSpace(reply.Text()) != ""
	if wfTrack != nil {
		silent, wfNote := wfTrack.ObserveToolStep(calls, results, hasProse)
		if silent && term == "" {
			term = "done"
		}
		if wfNote != "" {
			notes = append(notes, wfNote)
		}
	}
	if !wfTrack.ShouldSkipRecoveryProgressNote() {
		if progNote := recovery.TickStep(hasProse); progNote != "" {
			notes = append(notes, progNote)
		}
	}
	return stalledReason, strings.Join(notes, "\n"), term, nil
}

func resolveTurnMaxSteps(reqMax int, sessionID string, hooks []agent.Hook) int {
	if reqMax > 0 {
		return reqMax
	}
	best := 0
	for _, hk := range hooks {
		if hk.SessionMaxSteps == nil {
			continue
		}
		if limit := hk.SessionMaxSteps(sessionID); limit > 0 && (best == 0 || limit < best) {
			best = limit
		}
	}
	if best > 0 {
		return best
	}
	return defaultMaxSteps
}

func (h *DefaultHarness) runAfterStepEnd(
	ctx context.Context, req agent.TurnRequest, perm agent.PermissionMode, step int,
	reply llm.Message, hadTools, naturalFinish bool, continueCount *int, canContinue bool,
) (cont bool, stopReason session.TurnStopReason, stopErr, guidance string) {
	hooks := h.kernel.EnabledHooks()
	if len(hooks) == 0 {
		return false, "", "", ""
	}
	curCount := 0
	if continueCount != nil {
		curCount = *continueCount
	}
	in := agent.StepEndInput{
		SessionID: req.SessionID, TurnID: req.TurnID, CWD: req.Scope.CWD,
		PermissionMode: perm, Step: step, ContinueCount: curCount, MaxContinues: agent.MaxStepEndContinues,
		Reply: reply, HadToolCalls: hadTools, NaturalFinish: naturalFinish,
	}
	var guides []string
	var decided agent.StepEndAction
	var decidedReason string
	for i := len(hooks) - 1; i >= 0; i-- {
		if hooks[i].AfterStepEnd == nil {
			continue
		}
		res, err := hooks[i].AfterStepEnd(ctx, in)
		if err != nil {
			continue
		}
		switch res.Action {
		case agent.StepEndStop:
			return false, session.StopReasonAborted, strings.TrimSpace(res.Reason), ""
		case agent.StepEndDone:
			decided = agent.StepEndDone
			decidedReason = strings.TrimSpace(res.Reason)
		case agent.StepEndContinue:
			if decided != agent.StepEndDone {
				decided = agent.StepEndContinue
			}
			if g := strings.TrimSpace(res.Guidance); g != "" {
				guides = append(guides, g)
			}
		}
	}
	if decided == agent.StepEndDone {
		return false, session.StopReasonDone, decidedReason, ""
	}
	if decided == agent.StepEndContinue {
		if !canContinue || curCount >= agent.MaxStepEndContinues {
			if naturalFinish {
				return false, session.StopReasonDone, "", ""
			}
			return false, "", "", ""
		}
		if continueCount != nil {
			*continueCount = curCount + 1
		}
		note := strings.Join(guides, "\n\n")
		if note == "" && naturalFinish {
			note = "Continue."
		}
		return true, "", "", note
	}
	return false, "", "", ""
}

func joinStepNote(existing, extra string) string {
	a, b := strings.TrimSpace(existing), strings.TrimSpace(extra)
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return a + "\n" + b
}
