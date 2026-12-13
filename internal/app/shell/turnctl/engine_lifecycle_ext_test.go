// engine_lifecycle_ext_test.go 验证 PR-4 ExtraRoots 透传、warning 事件非侵入透出、原生 revert/fork 调度与降级回退。
package turnctl

import (
	"context"
	"errors"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	turnengine "plume/internal/plugin/engine"
	"slices"
	"sync"
	"testing"

	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
)

func TestPluginEnginePR4ExtraRootsWarningAndRevertForkLifecycle(t *testing.T) {
	ws := t.TempDir()
	extraDir := t.TempDir()

	var (
		mu          sync.Mutex
		seenReqs    []pluginapi.EngineTurnRequest
		revertFail  bool
		gotWarnings []string
	)
	runner := newMockEngineRunner()
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		mu.Lock()
		seenReqs = append(seenReqs, req)
		failRev := revertFail
		mu.Unlock()
		switch req.Action {
		case "revert":
			if failRev {
				return pluginapi.EngineTurnResult{StopReason: "error"}, errors.New("unsupported revert")
			}
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		case "fork":
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		default:
			emit(pluginapi.EngineTurnEvent{Kind: "warning", Text: "Model rerouted to backup"})
			emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "answer ok"})
			return pluginapi.EngineTurnResult{StopReason: "done", Text: "answer ok"}, nil
		}
	}

	tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
	sum, err := st.CreateInProject(context.Background(), "proj-pr4", ws)
	if err != nil {
		t.Fatal(err)
	}
	a.Sessions = []session.Summary{sum}

	// 1. 验证 ExtraRoots 透传与 warning 事件经 OnWarning 透出且不污染正文。
	res, err := tc.runPluginEngineTurn(context.Background(), st, nil, agent.TurnRequest{
		SessionID: sum.ID,
		Text:      "turn 1",
		Scope:     workspace.Scope{CWD: ws, ExtraRoots: []string{extraDir}},
	}, engModel, agent.TurnCallbacks{
		OnWarning: func(msg string) {
			mu.Lock()
			gotWarnings = append(gotWarnings, msg)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("runPluginEngineTurn 1 failed: %v", err)
	}
	if len(gotWarnings) != 1 || gotWarnings[0] != "Model rerouted to backup" {
		t.Fatalf("expected OnWarning fired, got %v", gotWarnings)
	}
	for _, b := range res.Reply.Content {
		if b.Type == "text" && b.Text != "answer ok" {
			t.Fatalf("warning must not pollute reply text, got %q", b.Text)
		}
	}
	mu.Lock()
	if !slices.Equal(seenReqs[0].ExtraRoots, []string{extraDir}) {
		mu.Unlock()
		t.Fatalf("expected ExtraRoots=[%s], got %v", extraDir, seenReqs[0].ExtraRoots)
	}
	mu.Unlock()

	// 再跑第 2 轮以便测试保留 1 轮的原生 revert 与 fork。
	if _, err := tc.runPluginEngineTurn(context.Background(), st, nil, agent.TurnRequest{
		SessionID: sum.ID,
		Text:      "turn 2",
		Scope:     workspace.Scope{CWD: ws},
	}, engModel, agent.TurnCallbacks{}); err != nil {
		t.Fatalf("runPluginEngineTurn 2 failed: %v", err)
	}

	// 2. 分叉会话触发原生 fork 动作（携带 SourceSessionID 与 KeepTurns=2）。
	forked, err := st.Fork(context.Background(), sum.ID, 3)
	if err != nil {
		t.Fatalf("store.Fork failed: %v", err)
	}
	tc.HandleEngineSessionForked(context.Background(), sum.ID, forked.ID)
	mu.Lock()
	lastFork := seenReqs[len(seenReqs)-1]
	mu.Unlock()
	if lastFork.Action != "fork" || lastFork.SessionID != forked.ID || lastFork.SourceSessionID != sum.ID || lastFork.KeepTurns != 2 {
		t.Fatalf("unexpected fork action request: %+v", lastFork)
	}

	// 3. 截断保留第 1 轮：原生 revert 成功时不设置 ResetSession。
	if _, err := st.TruncateFrom(context.Background(), sum.ID, 2); err != nil {
		t.Fatalf("TruncateFrom failed: %v", err)
	}
	tc.HandleEngineSessionTruncated(context.Background(), sum.ID)
	if tc.TakeEngineSessionReset(sum.ID) {
		t.Fatal("原生 revert 成功时不得标记 ResetSession")
	}
	mu.Lock()
	lastRev := seenReqs[len(seenReqs)-1]
	mu.Unlock()
	if lastRev.Action != "revert" || lastRev.SessionID != sum.ID || lastRev.KeepTurns != 1 {
		t.Fatalf("unexpected revert action request: %+v", lastRev)
	}

	// 4. 插件不支持 revert 时必须无缝退回 ResetSession。
	mu.Lock()
	revertFail = true
	mu.Unlock()
	tc.HandleEngineSessionTruncated(context.Background(), sum.ID)
	if !tc.TakeEngineSessionReset(sum.ID) {
		t.Fatal("原生 revert 失败时必须回退标记 ResetSession=true")
	}

	// 5. 首条用户消息分叉（throughSeq=-1，空新会话）绝不得触发原生 fork 动作。
	emptyFork, err := st.Fork(context.Background(), sum.ID, -1)
	if err != nil {
		t.Fatalf("empty store.Fork failed: %v", err)
	}
	mu.Lock()
	beforeCount := len(seenReqs)
	mu.Unlock()
	tc.HandleEngineSessionForked(context.Background(), sum.ID, emptyFork.ID)
	mu.Lock()
	afterCount := len(seenReqs)
	mu.Unlock()
	if afterCount != beforeCount {
		t.Fatalf("empty fork (KeepTurns==0) must not emit fork action, got extra reqs=%+v", seenReqs[beforeCount:])
	}

	// 6. Controller.TruncateAndRunTurn 必须经 HandleEngineSessionTruncated 触发原生 revert（不再硬编码 ResetSession）。
	mu.Lock()
	revertFail = false
	seenReqs = nil
	mu.Unlock()
	sum2, err := st.CreateInProject(context.Background(), "proj-trunc-entry", ws)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tc.runPluginEngineTurn(context.Background(), st, nil, agent.TurnRequest{SessionID: sum2.ID, Text: "r1", Scope: workspace.Scope{CWD: ws}}, engModel, agent.TurnCallbacks{}); err != nil {
		t.Fatal(err)
	}
	if _, err := tc.runPluginEngineTurn(context.Background(), st, nil, agent.TurnRequest{SessionID: sum2.ID, Text: "r2", Scope: workspace.Scope{CWD: ws}}, engModel, agent.TurnCallbacks{}); err != nil {
		t.Fatal(err)
	}
	a.Sessions = append(a.Sessions, sum2)
	view2 := &state.SessionView{Id: sum2.ID}
	a.Views[sum2.ID] = view2
	tc.TruncateAndRunTurn(view2, 2, "r2-retry", nil, engModel)
	waitCond(t, updates, "TruncateAndRunTurn 完成并触发 revert", func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, r := range seenReqs {
			if r.SessionID == sum2.ID && r.Action == "revert" && r.KeepTurns == 1 {
				return view2.Cancel == nil
			}
		}
		return false
	})
	drainUpdates(updates)
}

type selectiveEngineRunner struct{ *mockEngineRunner }

func (s selectiveEngineRunner) ResolveEngine(agentID string) (string, string, bool) {
	if agentID != "eng-test-coder" {
		return "", "", false
	}
	return s.mockEngineRunner.ResolveEngine(agentID)
}

func TestResolveEngineLifecycleTargetSafetyCases(t *testing.T) {
	runner := selectiveEngineRunner{newMockEngineRunner()}
	u := func(txt string) llm.Message {
		return llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: txt}}}
	}
	a := func(prov string) llm.Message {
		return llm.Message{Role: llm.RoleAssistant, Provider: prov, Content: []llm.Content{{Type: "text", Text: "ok"}}}
	}
	toolRes := llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "tool_result", ToolUseID: "t1", Text: "done"}}}

	toRecs := func(msgs ...llm.Message) []session.Record {
		recs := make([]session.Record, len(msgs))
		for i, m := range msgs {
			recs[i] = session.Record{Seq: i, Message: m}
		}
		return recs
	}
	// 多步工具单回合：[U1, A1_step1, U_tool_result, A1_step2] 应精确计为 1 轮。
	if c := turnengine.InspectRetainedAgentContinuity(runner, toRecs(u("hi"), a("eng-test-coder"), toolRes, a("eng-test-coder"))); !c.SingleExternal || c.PluginID != "demo.engine.plugin" || c.EngineID != "runner-main" || c.KeepTurns != 1 {
		t.Fatalf("multi-step turn miscounted: %+v", c)
	}
	// 非外部引擎历史不可穿透。
	if c := turnengine.InspectRetainedAgentContinuity(runner, toRecs(u("hi"), a("anthropic"))); c.SingleExternal {
		t.Fatal("builtin anthropic history must not resolve to external engine")
	}
	// 混合引擎必须保守返回 false。
	if c := turnengine.InspectRetainedAgentContinuity(runner, toRecs(u("t1"), a("anthropic"), u("t2"), a("eng-test-coder"))); c.SingleExternal {
		t.Fatal("mixed-engine history must return SingleExternal=false")
	}
	// 合成用户消息必须保守返回 false。
	syn := u("batch")
	syn.Synthetic = true
	if c := turnengine.InspectRetainedAgentContinuity(runner, toRecs(syn, a("eng-test-coder"))); c.SingleExternal {
		t.Fatal("synthetic turn must return SingleExternal=false")
	}
	// Continue 产生的连续两个助手回复必须保守返回 false。
	if c := turnengine.InspectRetainedAgentContinuity(runner, toRecs(u("t1"), a("eng-test-coder"), a("eng-test-coder"))); c.SingleExternal {
		t.Fatal("back-to-back assistant replies (Continue) must return SingleExternal=false")
	}
	// 尾部未回复用户消息必须返回 false。
	if c := turnengine.InspectRetainedAgentContinuity(runner, toRecs(u("t1"), a("eng-test-coder"), u("orphan"))); c.SingleExternal {
		t.Fatal("trailing unanswered user turn must return SingleExternal=false")
	}
}
