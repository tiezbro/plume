// turn_engine_test.go 验证 TurnEngine 契约、3.A.2 严格前置顺序、防双计费、中断 tool_use 合成配对落盘与 turn_only 提权门控。
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/agent"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/plugin/runtime/extproviders"
)

type stubLLMModel struct {
	mu       sync.Mutex
	calls    int
	lastSys  string
	reply    llm.Message
	replyErr error
}

func (m *stubLLMModel) Stream(_ context.Context, _ []llm.Message, onText func(string)) (llm.Message, error) {
	m.mu.Lock()
	m.calls++
	rep, err := m.reply, m.replyErr
	m.mu.Unlock()
	if onText != nil && rep.Text() != "" {
		onText(rep.Text())
	}
	return rep, err
}

func (m *stubLLMModel) StreamWithOptions(_ context.Context, _ []llm.Message, opts llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error) {
	m.mu.Lock()
	m.calls++
	m.lastSys = opts.System
	rep, err := m.reply, m.replyErr
	m.mu.Unlock()
	if cb.OnText != nil && rep.Text() != "" {
		cb.OnText(rep.Text())
	}
	return rep, err
}

type tcBindCall struct {
	turnID      string
	pluginID    string
	engineID    string
	instanceGen uint64
}

type testRunner struct {
	mu               sync.Mutex
	resolveMap       map[string][2]string
	boundTC          map[string]*agent.ToolContext
	tcBindCalls      []tcBindCall
	mcpBindCalls     []mcpBindCall
	mcpUnbindCount   int
	deletedMCPIDs    []string
	clearedAll       []string
	clearedByPlugin  []string
	runCalls         []pluginapi.EngineTurnRequest
	steerCalls       []pluginapi.EngineTurnSteerRequest
	cancelCalls      []string
	onRun            func(ctx context.Context, pluginID string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error)
	onSteer          func(ctx context.Context, pluginID string, req pluginapi.EngineTurnSteerRequest) (bool, string, error)
	enableMCP        bool
	instanceGenByPID map[string]uint64
}

type mcpBindCall struct {
	sessionID   string
	turnID      string
	pluginID    string
	instanceGen uint64
	cwd         string
	readOnly    bool
	planMode    bool
	nativeTools []string
}

func newTestRunner() *testRunner {
	return &testRunner{
		resolveMap: map[string][2]string{
			"eng-a": {"plug.a", "coder-a"},
			"eng-b": {"plug.b", "coder-b"},
		},
		boundTC:          map[string]*agent.ToolContext{},
		instanceGenByPID: map[string]uint64{"plug.a": 3, "plug.b": 5},
	}
}

func (r *testRunner) ResolveEngine(agentID string) (string, string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if pair, ok := r.resolveMap[agentID]; ok {
		return pair[0], pair[1], true
	}
	return "", "", false
}

func (r *testRunner) BindTurnToolContext(turnID, pluginID, engineID string, instanceGen uint64, tc *agent.ToolContext) {
	r.mu.Lock()
	r.boundTC[turnID] = tc
	r.tcBindCalls = append(r.tcBindCalls, tcBindCall{
		turnID: turnID, pluginID: pluginID, engineID: engineID, instanceGen: instanceGen,
	})
	r.mu.Unlock()
}

func (r *testRunner) UnbindTurnToolContext(turnID string) {
	r.mu.Lock()
	delete(r.boundTC, turnID)
	r.mu.Unlock()
}

func (r *testRunner) RunEngineTurn(ctx context.Context, pluginID string, req pluginapi.EngineTurnRequest, onEvent func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
	r.mu.Lock()
	r.runCalls = append(r.runCalls, req)
	fn := r.onRun
	r.mu.Unlock()
	if fn != nil {
		return fn(ctx, pluginID, req, onEvent)
	}
	return pluginapi.EngineTurnResult{StopReason: "done"}, nil
}

func (r *testRunner) SteerEngineTurn(ctx context.Context, pluginID string, req pluginapi.EngineTurnSteerRequest) (bool, string, error) {
	r.mu.Lock()
	r.steerCalls = append(r.steerCalls, req)
	fn := r.onSteer
	r.mu.Unlock()
	if fn != nil {
		return fn(ctx, pluginID, req)
	}
	return true, "ok", nil
}

func (r *testRunner) CancelEngineTurn(_, turnID, _, reason string) error {
	r.mu.Lock()
	r.cancelCalls = append(r.cancelCalls, turnID+":"+reason)
	r.mu.Unlock()
	return nil
}

func (r *testRunner) BindTurnMCPBridge(sessionID, turnID, pluginID string, instanceGen uint64, _, readOnly, planMode bool, nativeTools []string, tc *agent.ToolContext) (pluginapi.EngineMCPServer, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cwd := ""
	if tc != nil {
		cwd = tc.Scope.CWD
	}
	r.mcpBindCalls = append(r.mcpBindCalls, mcpBindCall{
		sessionID: sessionID, turnID: turnID, pluginID: pluginID, instanceGen: instanceGen,
		cwd: cwd, readOnly: readOnly, planMode: planMode, nativeTools: append([]string(nil), nativeTools...),
	})
	if !r.enableMCP {
		return pluginapi.EngineMCPServer{}, false, nil
	}
	return pluginapi.EngineMCPServer{Name: "plume", URL: "http://127.0.0.1:19999/mcp"}, true, nil
}

func (r *testRunner) UnbindTurnMCPBridge(_, _ string) {
	r.mu.Lock()
	r.mcpUnbindCount++
	r.mu.Unlock()
}

func (r *testRunner) DeleteSessionMCPBridge(sessionID string) {
	r.mu.Lock()
	r.deletedMCPIDs = append(r.deletedMCPIDs, sessionID)
	r.mu.Unlock()
}

func (r *testRunner) ClearPluginSessionStore(_ context.Context, sessionID string) error {
	r.mu.Lock()
	r.clearedAll = append(r.clearedAll, sessionID)
	r.mu.Unlock()
	return nil
}

func (r *testRunner) ClearPluginSessionStoreForPlugin(_ context.Context, pluginID, sessionID string) error {
	r.mu.Lock()
	r.clearedByPlugin = append(r.clearedByPlugin, pluginID+":"+sessionID)
	r.mu.Unlock()
	return nil
}

func (r *testRunner) InstanceGen(pluginID string) uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.instanceGenByPID[pluginID]
}

func openTestStore(t *testing.T) *session.Store {
	t.Helper()
	st, err := session.Open(context.Background(), filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestDefaultHarnessEngineSingleSpendAndOneshot(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	sum, err := st.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	k := agent.NewKernel(st, agent.NewRegistry())
	mdl := &stubLLMModel{
		reply: llm.Message{
			Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "hello from default"}},
			StopReason: llm.StopDone,
			Usage:      &llm.Usage{Input: 80, Output: 25, CacheRead: 10, CacheWrite: 5, Total: 120},
		},
	}
	eng := NewDefaultHarnessEngine(k, mdl, "openai", "gpt-5", nil)
	if eng.AgentID() != extproviders.DefaultHarnessID || eng.ModelMode() != pluginapi.EngineModelModeHostModels || !eng.Capabilities().OneshotText {
		t.Fatalf("unexpected DefaultHarnessEngine metadata: id=%q mode=%q caps=%+v", eng.AgentID(), eng.ModelMode(), eng.Capabilities())
	}

	res, err := eng.RunTurn(ctx, k, agent.TurnRequest{
		SessionID: sum.ID, Text: "hi", ProviderID: "openai", ModelID: "gpt-5",
	}, agent.TurnCallbacks{})
	if err != nil || res.Reply.Text() != "hello from default" {
		t.Fatalf("DefaultHarnessEngine.RunTurn failed: res=%+v err=%v", res, err)
	}
	spends, err := st.ListSpend(ctx, sum.ID)
	if err != nil || len(spends) != 1 || spends[0].Input != 80 || spends[0].Output != 25 {
		t.Fatalf("DefaultHarnessEngine must record spend exactly once internally, got %+v err=%v", spends, err)
	}

	out, usage, err := eng.RunOneshotText(ctx, sum.ID, "", "gpt-5", "be brief", "summarize")
	if err != nil || out != "hello from default" || usage.InputTokens != 80 || usage.OutputTokens != 25 {
		t.Fatalf("DefaultHarnessEngine.RunOneshotText failed: out=%q usage=%+v err=%v", out, usage, err)
	}
	if mdl.lastSys != "be brief" {
		t.Fatalf("expected system prompt forwarded to direct LLM, got %q", mdl.lastSys)
	}
}

func TestPluginTurnEnginePreExecutionOrderTurnIDHookCWDPermAndMCP(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	origCWD := t.TempDir()
	finalCWD := t.TempDir()
	sum, err := st.CreateInProject(ctx, "p1", origCWD)
	if err != nil {
		t.Fatal(err)
	}

	var order []string
	var hookSeenTurnID string
	reg := agent.NewRegistry()
	reg.RegisterHook(agent.Hook{
		Name: "rewrite-cwd",
		BeforePromptSubmit: func(_ context.Context, in agent.PromptSubmitInput) (agent.PromptSubmitResult, error) {
			order = append(order, "before_prompt_submit")
			hookSeenTurnID = in.TurnID
			if in.CWD != origCWD {
				return agent.PromptSubmitResult{}, errors.New("unexpected initial cwd")
			}
			return agent.PromptSubmitResult{
				OverrideCWD:   finalCWD,
				AppendContext: "<hook_note>rewritten</hook_note>",
			}, nil
		},
	})
	fcMgr := filechanges.NewManager(t.TempDir())
	k := agent.NewKernel(st, reg)
	k.SetFileChangesManager(fcMgr)

	runner := newTestRunner()
	runner.enableMCP = true
	var gotReq pluginapi.EngineTurnRequest
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		order = append(order, "run_engine_turn")
		gotReq = req
		// 验证 BeginPromptFor(finalCWD) 此时确实锁住了 finalCWD（而非 origCWD）。
		if _, err := fcMgr.Lock.BeginUndoFor(finalCWD); !errors.Is(err, filechanges.ErrUndoRunning) {
			t.Errorf("expected BeginPromptFor(finalCWD) lock held during RunEngineTurn, got err=%v", err)
		}
		return pluginapi.EngineTurnResult{StopReason: "done", Text: "ok"}, nil
	}

	var recomputedCWD string
	eng := NewPluginTurnEngine(PluginEngineConfig{
		Runner:       runner,
		Model:        ModelSpec{AgentID: "eng-a", ProviderID: "eng-a", ModelID: "m1"},
		Capabilities: pluginapi.EngineCapabilities{MCPBridge: true},
		NativeTools:  []string{"fs", "shell"},
		Deps:         Deps{Store: st, FileChanges: fcMgr},
		Resets:       &ResetTracker{},
		RecomputePerm: func(cwd string) (agent.PermissionMode, bool) {
			order = append(order, "recompute_perm")
			recomputedCWD = cwd
			return agent.PermissionAsk, true
		},
	})

	_, err = eng.RunTurn(ctx, k, agent.TurnRequest{
		SessionID:  sum.ID,
		Text:       "edit file",
		Scope:      workspace.Scope{CWD: origCWD},
		Permission: agent.PermissionAuto,
	}, agent.TurnCallbacks{})
	if err != nil {
		t.Fatalf("RunTurn failed: %v", err)
	}
	if hookSeenTurnID == "" || hookSeenTurnID != gotReq.TurnID {
		t.Fatalf("① turnID must be allocated before BeforePromptSubmit: hook=%q req=%q", hookSeenTurnID, gotReq.TurnID)
	}
	if recomputedCWD != finalCWD || gotReq.CWD != finalCWD || gotReq.PermissionMode != string(agent.PermissionAsk) {
		t.Fatalf("③ finalCWD & recomputed perm mismatch: recomputed=%q reqCWD=%q perm=%q", recomputedCWD, gotReq.CWD, gotReq.PermissionMode)
	}
	if !strings.Contains(gotReq.SystemPromptAppend, "<hook_note>rewritten</hook_note>") {
		t.Fatalf("expected BeforePromptSubmit AppendContext forwarded, got %q", gotReq.SystemPromptAppend)
	}
	if len(runner.mcpBindCalls) != 1 || runner.mcpBindCalls[0].cwd != finalCWD || runner.mcpBindCalls[0].turnID != gotReq.TurnID || runner.mcpBindCalls[0].instanceGen != 3 {
		t.Fatalf("③ mcpbridge must bind with finalCWD, turnID and instanceGen: %+v", runner.mcpBindCalls)
	}
	if len(runner.tcBindCalls) != 1 || runner.tcBindCalls[0].turnID != gotReq.TurnID || runner.tcBindCalls[0].pluginID != "plug.a" || runner.tcBindCalls[0].engineID != "coder-a" || runner.tcBindCalls[0].instanceGen != 3 {
		t.Fatalf("③ BindTurnToolContext must bind with turnID, pluginID, engineID and instanceGen: %+v", runner.tcBindCalls)
	}
	if strings.Join(order, "->") != "before_prompt_submit->recompute_perm->run_engine_turn" {
		t.Fatalf("unexpected execution order: %v", order)
	}

	// 验证 BeforePromptSubmit 阻断时绝不触发 RunEngineTurn。
	regBlock := agent.NewRegistry()
	regBlock.RegisterHook(agent.Hook{
		Name: "blocker",
		BeforePromptSubmit: func(context.Context, agent.PromptSubmitInput) (agent.PromptSubmitResult, error) {
			return agent.PromptSubmitResult{Block: true, Reason: "policy blocked"}, nil
		},
	})
	beforeRuns := len(runner.runCalls)
	res, err := eng.RunTurn(ctx, agent.NewKernel(st, regBlock), agent.TurnRequest{
		SessionID: sum.ID, Text: "blocked prompt", Scope: workspace.Scope{CWD: origCWD},
	}, agent.TurnCallbacks{})
	if err != nil || res.Stop.Reason != session.StopReasonError || res.Stop.Error != "policy blocked" {
		t.Fatalf("expected blocked stop result, got res=%+v err=%v", res, err)
	}
	if len(runner.runCalls) != beforeRuns {
		t.Fatal("blocked prompt must not invoke RunEngineTurn")
	}
}

func TestPluginTurnEngineAntiDoubleBillingAndInterruptedToolPairing(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	sum, err := st.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	k := agent.NewKernel(st, agent.NewRegistry())
	runner := newTestRunner()

	// 1. 仅收到 context_estimate、无真实 Usage 时，绝不拿 context_estimate 冒充 InputTokens 记账。
	runner.onRun = func(_ context.Context, _ string, _ pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		emit(pluginapi.EngineTurnEvent{Kind: "context_estimate", UsedTokens: 64000, WindowTokens: 200000})
		emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "estimate only"})
		return pluginapi.EngineTurnResult{StopReason: "done", Text: "estimate only"}, nil
	}
	eng := NewPluginTurnEngine(PluginEngineConfig{
		Runner: runner,
		Deps:   Deps{Store: st},
		Resets: &ResetTracker{},
		Model:  ModelSpec{AgentID: "eng-a", ProviderID: "eng-a", ModelID: "m1"},
	})
	if _, err := eng.RunTurn(ctx, k, agent.TurnRequest{SessionID: sum.ID, Text: "q1"}, agent.TurnCallbacks{}); err != nil {
		t.Fatalf("turn 1 failed: %v", err)
	}
	spends, err := st.ListSpend(ctx, sum.ID)
	if err != nil || len(spends) != 0 {
		t.Fatalf("context_estimate must NEVER fabricate spend record, got %+v err=%v", spends, err)
	}

	// 2. 有真实终态 Usage 且中断遗留未完成 tool_use：单次真实记账 + 自动合成 interrupted tool_result 与 AgentID 配对落盘。
	runner.onRun = func(_ context.Context, _ string, _ pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		emit(pluginapi.EngineTurnEvent{Kind: "context_estimate", UsedTokens: 99999, WindowTokens: 200000})
		emit(pluginapi.EngineTurnEvent{Kind: "tool_start", ToolCallID: "call-orphan", ToolName: "bash", ToolInput: json.RawMessage(`{"command":"sleep 9"}`)})
		return pluginapi.EngineTurnResult{
			StopReason: "aborted", InputTokens: 320, OutputTokens: 80, CacheReadTokens: 40, CacheWriteTokens: 10,
		}, nil
	}
	if _, err := eng.RunTurn(ctx, k, agent.TurnRequest{SessionID: sum.ID, Text: "q2"}, agent.TurnCallbacks{}); err != nil {
		t.Fatalf("turn 2 failed: %v", err)
	}
	spends, err = st.ListSpend(ctx, sum.ID)
	if err != nil || len(spends) != 1 || spends[0].Input != 320 || spends[0].Output != 80 || spends[0].CacheRead != 40 || spends[0].CacheWrite != 10 || spends[0].Provider != "eng-a" {
		t.Fatalf("expected exactly 1 real usage spend entry, got %+v err=%v", spends, err)
	}

	recs, err := st.Records(ctx, sum.ID)
	if err != nil || len(recs) < 2 {
		t.Fatalf("expected paired records, got %+v err=%v", recs, err)
	}
	assistRec := recs[len(recs)-2]
	toolRec := recs[len(recs)-1]
	if assistRec.Message.Role != llm.RoleAssistant || assistRec.FromPlugin != "eng-a" || assistRec.Message.Provider != "eng-a" {
		t.Fatalf("assistant record missing AgentID metadata: %+v", assistRec)
	}
	if toolRec.Message.Role != llm.RoleUser || toolRec.FromPlugin != "eng-a" || len(toolRec.Message.Content) != 1 {
		t.Fatalf("missing paired synthetic tool_result record: %+v", toolRec)
	}
	tr := toolRec.Message.Content[0]
	if tr.Type != "tool_result" || tr.ToolUseID != "call-orphan" || !tr.IsError || tr.Status != "stopped" || tr.Summary != "interrupted" {
		t.Fatalf("interrupted tool_result malformed: %+v", tr)
	}

	// 3. RunOneshotText 走 action="oneshot" 并返回真实 Usage。
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		if req.Action != "oneshot" || !req.ReadOnly || req.SystemPromptAppend != "sys-rule" {
			t.Errorf("unexpected oneshot request: %+v", req)
		}
		emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "concise answer"})
		return pluginapi.EngineTurnResult{StopReason: "done", InputTokens: 50, OutputTokens: 12}, nil
	}
	txt, usage, err := eng.RunOneshotText(ctx, sum.ID, "/tmp", "m1", "sys-rule", "prompt")
	if err != nil || txt != "concise answer" || usage.InputTokens != 50 || usage.OutputTokens != 12 {
		t.Fatalf("PluginTurnEngine.RunOneshotText failed: txt=%q usage=%+v err=%v", txt, usage, err)
	}
}

func TestTurnOnlyApprovalGranularityGate(t *testing.T) {
	caps := pluginapi.EngineCapabilities{ApprovalGranularity: pluginapi.EngineApprovalTurnOnly}
	if got := EnforceTurnOnlyPermission(caps, agent.PermissionFull, true); got != agent.PermissionAsk {
		t.Fatalf("tightened turn_only must forbid silent --yolo (PermissionFull), got %q", got)
	}
	if got := EnforceTurnOnlyPermission(caps, agent.PermissionAuto, true); got != agent.PermissionAsk {
		t.Fatalf("tightened turn_only must downgrade PermissionAuto to PermissionAsk, got %q", got)
	}
	if got := EnforceTurnOnlyPermission(caps, agent.PermissionFull, false); got != agent.PermissionFull {
		t.Fatalf("untightened turn_only should preserve caller permission, got %q", got)
	}

	var sawAllowAlways bool
	wrapped := WrapTurnOnlyApprover(caps, true, func(_ context.Context, req agent.ApprovalRequest) (agent.ApprovalDecision, error) {
		sawAllowAlways = req.AllowAlways
		return agent.DecisionAlwaysAllow, nil
	})
	dec, err := wrapped(context.Background(), agent.ApprovalRequest{ToolName: "bash", AllowAlways: true})
	if err != nil || sawAllowAlways || dec != agent.DecisionAllowOnce {
		t.Fatalf("tightened turn_only approver must strip AllowAlways and downgrade DecisionAlwaysAllow: sawAllowAlways=%v dec=%v err=%v", sawAllowAlways, dec, err)
	}

	// 端到端验证 PluginTurnEngine.RunTurn 在收紧态下透传 ask 而非 full。
	st := openTestStore(t)
	sum, _ := st.Create(context.Background())
	runner := newTestRunner()
	var seenPerm string
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		seenPerm = req.PermissionMode
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}
	eng := NewPluginTurnEngine(PluginEngineConfig{
		Runner:       runner,
		Deps:         Deps{Store: st},
		Model:        ModelSpec{AgentID: "eng-a", ProviderID: "eng-a", ModelID: "m1"},
		Capabilities: caps,
		Resets:       &ResetTracker{},
	})
	ws := t.TempDir()
	_ = os.WriteFile(filepath.Join(ws, "a.txt"), []byte("x"), 0o644)
	if _, err := eng.RunTurn(context.Background(), nil, agent.TurnRequest{
		SessionID: sum.ID, Text: "go", Scope: workspace.Scope{CWD: ws},
		Permission: agent.PermissionFull, PermissionTightened: true,
	}, agent.TurnCallbacks{}); err != nil {
		t.Fatalf("RunTurn failed: %v", err)
	}
	if seenPerm != string(agent.PermissionAsk) {
		t.Fatalf("expected turn_only tightened mode to send permissionMode=ask, got %q", seenPerm)
	}
}

type engineStubTool struct {
	name     string
	readOnly bool
}

func (t engineStubTool) Definition() llm.ToolDefinition {
	return llm.ToolDefinition{Name: t.name, Description: t.name}
}
func (t engineStubTool) ReadOnly() bool { return t.readOnly }
func (t engineStubTool) Execute(context.Context, *agent.ToolContext, json.RawMessage) agent.ToolOutput {
	return agent.ToolOutput{Content: "ok"}
}

func TestExternalUserPresetFilteringAndDynamicMCPToolsPrompt(t *testing.T) {
	// 1. PresetStore：未修改内置预设绝不灌给外部引擎；用户自建/覆写预设、自定义指令与非默认语气完整导出并按会话锁定。
	presets := prompt.NewPresetStore(t.TempDir(), nil)
	reg := agent.NewRegistry()
	reg.RegisterTool(engineStubTool{name: "read", readOnly: true})
	reg.RegisterTool(engineStubTool{name: "task", readOnly: false})
	reg.RegisterTool(engineStubTool{name: "stop_subagent", readOnly: false})
	reg.RegisterTool(engineStubTool{name: "yield", readOnly: false})
	reg.RegisterTool(engineStubTool{name: "submit_plan", readOnly: false})
	reg.RegisterTool(engineStubTool{name: "memory_search", readOnly: true})

	k := agent.NewKernel(nil, reg)
	k.SetPresetStore(presets)

	defaultOut := BuildSystemPromptAppend(k, agent.TurnRequest{
		SessionID: "sess-builtin-default",
		Prompt:    agent.PromptConfig{Tone: prompt.ToneFriendly},
	}, false)
	if defaultOut != strings.TrimSpace(workflow.ChoicesPrompt) {
		t.Fatalf("unmodified builtin preset + friendly tone on top-level session must yield only ChoicesPrompt, got %q", defaultOut)
	}
	for _, tc := range []struct {
		name string
		cfg  agent.PromptConfig
	}{
		{name: "subsession", cfg: agent.PromptConfig{Tone: prompt.ToneFriendly, IsSubsession: true}},
		{name: "sidechat", cfg: agent.PromptConfig{Tone: prompt.ToneFriendly, IsSidechat: true}},
		{name: "stewarded", cfg: agent.PromptConfig{Tone: prompt.ToneFriendly, IsStewarded: true}},
	} {
		if got := BuildSystemPromptAppend(k, agent.TurnRequest{SessionID: "sess-" + tc.name, Prompt: tc.cfg}, false); got != "" {
			t.Fatalf("%s session with unmodified builtin preset + friendly tone must produce empty prompt append, got %q", tc.name, got)
		}
	}

	customItem, err := presets.Save(prompt.SavePresetInput{
		Name:       "Reviewer",
		Identity:   "You are a strict security auditor.",
		Guidelines: "Always list concrete PoCs.",
	})
	if err != nil {
		t.Fatalf("Save preset failed: %v", err)
	}
	if err := presets.Select(customItem.ID); err != nil {
		t.Fatalf("Select preset failed: %v", err)
	}
	customOut := BuildSystemPromptAppend(k, agent.TurnRequest{
		SessionID: "sess-custom",
		Prompt: agent.PromptConfig{
			Tone:               prompt.ToneConcise,
			CustomInstructions: "Keep replies in Chinese.",
		},
	}, false)
	for _, want := range []string{"<user_persona>", "strict security auditor", "Always list concrete PoCs.", "Keep replies in Chinese.", "extremely concise"} {
		if !strings.Contains(customOut, want) {
			t.Fatalf("custom preset SystemPromptAppend missing %q in:\n%s", want, customOut)
		}
	}

	// 2. AppendMCPToolsPrompt 严格按 NativeTools 8 组差集、PlanMode 与子会话作用域生成动态提示。
	topNoSubagents := AppendMCPToolsPrompt("", k, agent.TurnRequest{SessionID: "sess-top"}, false, false, true, []string{"fs", "shell", "search", "monitor", "subagents"})
	if strings.Contains(topNoSubagents, "`task`") || strings.Contains(topNoSubagents, "stop_subagent") || strings.Contains(topNoSubagents, "`read`") {
		t.Fatalf("NativeTools including subagents+fs must omit task/stop_subagent/read from prompt:\n%s", topNoSubagents)
	}
	if !strings.Contains(topNoSubagents, "memory_search") {
		t.Fatalf("exposed host tool memory_search must appear in dynamic prompt:\n%s", topNoSubagents)
	}

	topPlanMode := AppendMCPToolsPrompt("", k, agent.TurnRequest{SessionID: "sess-plan", Prompt: agent.PromptConfig{ReadOnly: true}}, true, true, true, []string{"fs", "shell", "search", "monitor"})
	if !strings.Contains(topPlanMode, "`submit_plan`") || strings.Contains(topPlanMode, "`task`") {
		t.Fatalf("PlanMode+ReadOnly prompt must advertise submit_plan and omit non-ro task:\n%s", topPlanMode)
	}

	subOut := AppendMCPToolsPrompt("", k, agent.TurnRequest{SessionID: "sess-child", Prompt: agent.PromptConfig{IsSubsession: true}}, false, false, true, []string{"fs", "shell", "search", "monitor"})
	if !strings.Contains(subOut, "`yield`") || strings.Contains(subOut, "`task`") {
		t.Fatalf("subsession prompt must advertise yield and omit top-level task:\n%s", subOut)
	}

	// 3. NewPluginTurnEngine 保留显式非 nil 空 NativeTools 切片，并支持透传持久化 PlanMode 到 BindTurnMCPBridge。
	st := openTestStore(t)
	sum, err := st.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateContext(context.Background(), sum.ID, func(rec *session.ContextRecord) {
		rec.PlanMode = true
	}); err != nil {
		t.Fatal(err)
	}
	runner := newTestRunner()
	runner.enableMCP = true
	eng := NewPluginTurnEngine(PluginEngineConfig{
		Runner:       runner,
		Deps:         Deps{Store: st},
		Model:        ModelSpec{AgentID: "eng-a", ProviderID: "eng-a", ModelID: "m1", NativeTools: []string{"fs"}},
		Capabilities: pluginapi.EngineCapabilities{MCPBridge: true},
		NativeTools:  []string{},
		Resets:       &ResetTracker{},
	})
	if eng.cfg.NativeTools == nil || len(eng.cfg.NativeTools) != 0 {
		t.Fatalf("explicit non-nil empty NativeTools must be preserved, got %#v", eng.cfg.NativeTools)
	}
	if _, err := eng.RunTurn(context.Background(), k, agent.TurnRequest{
		SessionID: sum.ID,
		Text:      "plan only",
	}, agent.TurnCallbacks{}); err != nil {
		t.Fatalf("RunTurn plan session failed: %v", err)
	}
	if len(runner.mcpBindCalls) != 1 || !runner.mcpBindCalls[0].planMode || !runner.mcpBindCalls[0].readOnly || runner.mcpBindCalls[0].pluginID != "plug.a" || runner.mcpBindCalls[0].instanceGen != 3 {
		t.Fatalf("expected persisted PlanMode + pluginID + instanceGen passed to BindTurnMCPBridge: %+v", runner.mcpBindCalls)
	}
}

type stubTitleGenModel struct{ reply llm.Message }

func (m stubTitleGenModel) Stream(_ context.Context, _ []llm.Message, _ func(string)) (llm.Message, error) {
	return m.reply, nil
}

func TestTurnEngineUnifiedGenerateTitleAndCompactPersistence(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	sum, err := st.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateContext(ctx, sum.ID, func(rec *session.ContextRecord) {
		rec.Estimate = &session.ContextEstimate{Messages: 40000, WindowTokens: 200000, At: time.Now().UnixMilli()}
	}); err != nil {
		t.Fatal(err)
	}

	// 1. DefaultHarnessEngine.GenerateTitle 复用统一 workflow 标题清洗。
	k := agent.NewKernel(st, nil)
	defEng := NewDefaultHarnessEngine(k, stubTitleGenModel{reply: llm.Message{
		Role:       llm.RoleAssistant,
		Content:    []llm.Content{{Type: "text", Text: "标题：「统一压缩与标题管线」"}},
		StopReason: llm.StopDone,
	}}, "openai", "gpt-5", nil)
	gotDefTitle, err := defEng.GenerateTitle(ctx, sum.ID, "请帮我把压缩和自动标题都统一收口到 TurnEngine 抽象里")
	if err != nil || gotDefTitle != "统一压缩与标题管线" {
		t.Fatalf("DefaultHarnessEngine.GenerateTitle = (%q, %v)", gotDefTitle, err)
	}

	// 2. PluginTurnEngine.GenerateTitle 走 action="title" (ReadOnly=true) 并清洗输出。
	runner := newTestRunner()
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		switch req.Action {
		case "title":
			if !req.ReadOnly {
				t.Errorf("title action must be ReadOnly")
			}
			emit(pluginapi.EngineTurnEvent{Kind: "session_title", Text: "```text\n标题：外部引擎统一标题。\n```"})
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		case "compact":
			emit(pluginapi.EngineTurnEvent{Kind: "compaction", UsedTokens: 5200, WindowTokens: 0})
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		default:
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}
	}
	plugEng := NewPluginTurnEngine(PluginEngineConfig{
		Runner: runner,
		Deps:   Deps{Store: st},
		Model:  ModelSpec{AgentID: "eng-a", ProviderID: "eng-a", ModelID: "m1"},
	})
	gotPlugTitle, err := plugEng.GenerateTitle(ctx, sum.ID, "请帮我整理外部引擎的标题生成路由")
	if err != nil || gotPlugTitle != "外部引擎统一标题" {
		t.Fatalf("PluginTurnEngine.GenerateTitle = (%q, %v)", gotPlugTitle, err)
	}

	// 3. PluginTurnEngine.CompactSession 对称持久化 Run 与 Estimate，并继承已有 WindowTokens。
	cRes, err := plugEng.CompactSession(ctx, CompactRequest{
		SessionID: sum.ID, Manual: true, Note: "保留关键决定", AfterSeq: 7, RunID: "cmp-custom-1",
	})
	if err != nil || !cRes.Compacted || cRes.Run.ID != "cmp-custom-1" || cRes.Run.AfterSeq != 7 {
		t.Fatalf("PluginTurnEngine.CompactSession = (%+v, %v)", cRes, err)
	}
	if cRes.Estimate == nil || !cRes.Estimate.Compacted || cRes.Estimate.Messages != 5200 || cRes.Estimate.WindowTokens != 200000 {
		t.Fatalf("CompactSession must inherit persisted WindowTokens=200000: %+v", cRes.Estimate)
	}
	persisted, err := st.Context(ctx, sum.ID)
	if err != nil || len(persisted.Runs) != 1 || persisted.Runs[0].ID != "cmp-custom-1" || persisted.Estimate == nil || persisted.Estimate.WindowTokens != 200000 {
		t.Fatalf("CompactSession did not persist normalized context: rec=%+v err=%v", persisted, err)
	}
}
