// thinking_limit_and_max_steps_test.go 验证单轮步数上限独立报错文案、纯思考触顶收敛提示与自动思考降档恢复。
package harness

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"plume/internal/core/agent"
	"plume/internal/core/agent/guard"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

type optsCapturingModel struct {
	steps     []llm.Message
	seenOpts  []llm.StreamOptions
	seenHist  [][]llm.Message
	callIndex int
}

func (m *optsCapturingModel) Stream(ctx context.Context, history []llm.Message, onText func(string)) (llm.Message, error) {
	return m.StreamWithOptions(ctx, history, llm.StreamOptions{}, llm.StreamCallbacks{OnText: onText})
}

func (m *optsCapturingModel) StreamWithOptions(_ context.Context, history []llm.Message, opts llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error) {
	m.seenOpts = append(m.seenOpts, opts)
	m.seenHist = append(m.seenHist, append([]llm.Message(nil), history...))
	if m.callIndex >= len(m.steps) {
		return llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "done"}}, StopReason: llm.StopDone}, nil
	}
	out := m.steps[m.callIndex]
	m.callIndex++
	if cb.OnText != nil && out.Text() != "" {
		cb.OnText(out.Text())
	}
	return out, nil
}

func TestMaxStepsLimitReportsDistinctStepsError(t *testing.T) {
	store := openGuardTestStore(t)
	reg := agent.NewRegistry()
	reg.RegisterTool(&strictEchoTool{})
	ag := agent.NewKernel(store, reg)
	ctx := context.Background()
	s, err := store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}

	toolCallStep := llm.Message{
		Role: llm.RoleAssistant,
		Content: []llm.Content{{
			Type:  "tool_use",
			ID:    "c1",
			Name:  "strict_echo",
			Input: json.RawMessage(`{"path":"a.go","count":1}`),
		}},
		StopReason: llm.StopToolUse,
	}
	toolCallStep2 := llm.Message{
		Role: llm.RoleAssistant,
		Content: []llm.Content{{
			Type:  "tool_use",
			ID:    "c2",
			Name:  "strict_echo",
			Input: json.RawMessage(`{"path":"b.go","count":2}`),
		}},
		StopReason: llm.StopToolUse,
	}
	model := &optsCapturingModel{steps: []llm.Message{toolCallStep, toolCallStep2}}
	res, err := NewDefaultHarness(ag).RunTurn(ctx, model, agent.TurnRequest{
		SessionID: s.ID,
		Text:      "loop",
		MaxSteps:  2,
		Approver: func(context.Context, agent.ApprovalRequest) (agent.ApprovalDecision, error) {
			return agent.DecisionAllowOnce, nil
		},
	}, agent.TurnCallbacks{})
	if err != nil {
		t.Fatalf("RunTurn failed: %v", err)
	}
	if res.Stop.Reason != session.StopReasonMaxTurns {
		t.Fatalf("Stop.Reason = %q, want %q", res.Stop.Reason, session.StopReasonMaxTurns)
	}
	if res.Stop.Error != locales.LoopMaxStepsLimit() {
		t.Fatalf("步数上限报错文案 = %q, want %q", res.Stop.Error, locales.LoopMaxStepsLimit())
	}
	if res.Stop.Error == locales.LoopOutputLimit() {
		t.Fatalf("步数上限不得复用输出上限报错文案：%q", res.Stop.Error)
	}
}

func TestThinkingOnlyStopLengthStepsDownEffortAndRecovers(t *testing.T) {
	store := openGuardTestStore(t)
	reg := agent.NewRegistry()
	reg.RegisterTool(&strictEchoTool{})
	ag := agent.NewKernel(store, reg)
	ctx := context.Background()
	s, err := store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}

	supports := true
	model := &optsCapturingModel{steps: []llm.Message{
		// 第 1 步（high）：纯思考阶段耗尽 max_tokens。
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "thinking", Thinking: "very long reasoning 1"}}, StopReason: llm.StopLength},
		// 第 2 步（应降档为 medium）：再次纯思考触顶。
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "thinking", Thinking: "very long reasoning 2"}}, StopReason: llm.StopLength},
		// 第 3 步（应降档为 low）：成功发出工具调用。
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "tool_use", ID: "t1", Name: "strict_echo", Input: json.RawMessage(`{"path":"x.go","count":1}`)}}, StopReason: llm.StopToolUse},
		// 第 4 步（正常推进后应恢复原配置 high）：输出最终结论。
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "recovered final answer"}}, StopReason: llm.StopDone},
	}}

	res, err := NewDefaultHarness(ag).RunTurn(ctx, model, agent.TurnRequest{
		SessionID: s.ID,
		Text:      "solve hard task",
		Options: llm.StreamOptions{
			Thinking:         llm.ThinkingHigh,
			SupportsThinking: &supports,
			ThinkingOptions:  llm.DefaultThinkingOptions(),
		},
		Approver: func(context.Context, agent.ApprovalRequest) (agent.ApprovalDecision, error) {
			return agent.DecisionAllowOnce, nil
		},
	}, agent.TurnCallbacks{})
	if err != nil {
		t.Fatalf("RunTurn failed: %v", err)
	}
	if res.Stop.Reason != session.StopReasonDone {
		t.Fatalf("期望纯思考降档后成功恢复完成，got stop=%+v", res.Stop)
	}
	if len(model.seenOpts) != 4 {
		t.Fatalf("期望调用模型 4 步，实际=%d", len(model.seenOpts))
	}
	wantEfforts := []llm.ThinkingEffort{llm.ThinkingHigh, llm.ThinkingMedium, llm.ThinkingLow, llm.ThinkingHigh}
	for i, want := range wantEfforts {
		if got := model.seenOpts[i].Thinking; got != want {
			t.Fatalf("step %d thinking effort = %q, want %q", i+1, got, want)
		}
	}
	// 核验第 2 步注入的是纯思考收敛续写指令。
	lastMsg2 := model.seenHist[1][len(model.seenHist[1])-1].Text()
	if !strings.Contains(lastMsg2, guard.ThinkingLimitContinueNote) {
		t.Fatalf("纯思考触顶后应注入收敛思考提示，实际最后一条消息=%q", lastMsg2)
	}
}
