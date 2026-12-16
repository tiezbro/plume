package turnctl

import (
	"context"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	turnengine "plume/internal/plugin/engine"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"plume/internal/core/agent"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/llm"
	"plume/internal/core/workspace"
)

type stubEnginePromptHook struct {
	staticSections  []prompt.Section
	dynamicSections []prompt.Section
	seenCtx         agent.PromptHookContext
}

func (h *stubEnginePromptHook) StaticPromptSections(pctx agent.PromptHookContext) []prompt.Section {
	h.seenCtx = pctx
	return h.staticSections
}

func (h *stubEnginePromptHook) DynamicPromptSections(_ agent.PromptHookContext) []prompt.Section {
	return h.dynamicSections
}

func TestBuildEngineSystemPromptAppendOrderingAndPlanMode(t *testing.T) {
	reg := agent.NewRegistry()
	subHook := &stubEnginePromptHook{
		staticSections: []prompt.Section{
			{ID: "identity", Text: "Subagent Identity (@reviewer): Report concrete defects only."},
			{ID: "spawnsession:report", Text: "Report back concisely when finished."},
		},
		dynamicSections: []prompt.Section{
			{ID: "subagents:inflight", Text: "In-flight subagents (1 active): @explore"},
		},
	}
	reg.RegisterHook(agent.Hook{Name: "test.prompt", PromptHook: subHook})
	ag := agent.NewKernel(nil, reg)

	// 1. 顶层 Plan 模式：包含自定义指令、非默认语气、静态/动态钩子段与 Plan 规划指引。
	topOut := turnengine.BuildSystemPromptAppend(ag, agent.TurnRequest{
		SessionID: "sess-top",
		Scope:     workspace.Scope{CWD: "/ws/app", ExtraRoots: []string{"/ws/shared"}},
		Prompt: agent.PromptConfig{
			Tone:               prompt.ToneConcise,
			CustomInstructions: "Always begin with [PLUME-CTX-OK].",
			ScratchDir:         "/tmp/scratch/sess-top",
			ReadOnly:           true,
		},
	}, true)
	for _, want := range []string{
		"Always begin with [PLUME-CTX-OK].",
		"extremely concise",
		"Subagent Identity (@reviewer)",
		"Report back concisely",
		"In-flight subagents (1 active)",
		"/tmp/scratch/sess-top/plans",
		"```choices",
	} {
		if !strings.Contains(topOut, want) {
			t.Fatalf("SystemPromptAppend missing %q in:\n%s", want, topOut)
		}
	}
	if subHook.seenCtx.SessionID != "sess-top" || subHook.seenCtx.CWD != "/ws/app" || subHook.seenCtx.IsChild {
		t.Fatalf("PromptHookContext mismatch: %+v", subHook.seenCtx)
	}

	// 2. 子会话 + 默认语气：不重复拼接默认 friendly 语气，也不注入顶层 Plan 规划段与 ```choices 选择卡协议。
	childOut := turnengine.BuildSystemPromptAppend(ag, agent.TurnRequest{
		SessionID: "sess-child",
		Scope:     workspace.Scope{CWD: "/ws/app"},
		Prompt: agent.PromptConfig{
			Tone:         prompt.ToneFriendly,
			ParentID:     "sess-top",
			IsSubsession: true,
			ScratchDir:   "/tmp/scratch/sess-child",
		},
	}, true)
	if strings.Contains(childOut, "warm, helpful") {
		t.Fatalf("default friendly tone should be omitted: %s", childOut)
	}
	if strings.Contains(childOut, "/tmp/scratch/sess-child/plans") {
		t.Fatalf("subsession must not include top-level Plan section: %s", childOut)
	}
	if strings.Contains(childOut, "```choices") {
		t.Fatalf("subsession must not include top-level Choices section: %s", childOut)
	}
	if !subHook.seenCtx.IsChild || subHook.seenCtx.ParentID != "sess-top" {
		t.Fatalf("child PromptHookContext mismatch: %+v", subHook.seenCtx)
	}
}

func TestBuildEngineBriefingForkAndPerf200Messages(t *testing.T) {
	if got := turnengine.BuildBriefing(nil, turnengine.MaxBriefingBytes); got != "" {
		t.Fatalf("empty history must yield empty briefing, got %q", got)
	}

	// 构造 200 条历史消息（总计约 1 MiB 文本，含中文与工具调用）。
	chunk := strings.Repeat("架构结论：采用本地回环 HTTP 桥接工具并隔离密钥。", 90) // ~5.1 KiB per message
	msgs := make([]llm.Message, 0, 200)
	for i := 0; i < 200; i++ {
		if i%2 == 0 {
			msgs = append(msgs, llm.Message{
				Role:    llm.RoleUser,
				Content: []llm.Content{{Type: "text", Text: chunk}},
			})
		} else {
			msgs = append(msgs, llm.Message{
				Role: llm.RoleAssistant,
				Content: []llm.Content{
					{Type: "text", Text: chunk},
					{Type: "tool_use", ID: "c1", Name: "grep"},
				},
			})
		}
	}
	msgs[len(msgs)-2].Content = []llm.Content{{Type: "text", Text: "请记住代号 QUARTZ-9981"}}
	msgs[len(msgs)-1].Content = []llm.Content{{Type: "text", Text: "已记住代号 QUARTZ-9981"}}

	samples := make([]time.Duration, 0, 9)
	var out string
	for i := 0; i < 9; i++ {
		start := time.Now()
		out = turnengine.BuildBriefing(msgs, turnengine.MaxBriefingBytes)
		samples = append(samples, time.Since(start))
	}
	slices.Sort(samples)
	p95 := samples[len(samples)-1]
	t.Logf("turnengine.BuildBriefing(200 msgs ~1MiB): p95=%v bytes=%d", p95, len(out))
	if p95 >= 15*time.Millisecond {
		t.Fatalf("turnengine.BuildBriefing P95 exceeded 15ms budget: %v", p95)
	}
	if len(out) > turnengine.MaxBriefingBytes {
		t.Fatalf("briefing exceeded 64 KiB budget: %d", len(out))
	}
	if !utf8.ValidString(out) {
		t.Fatal("briefing output is not valid UTF-8")
	}
	if !strings.Contains(out, "QUARTZ-9981") || !strings.Contains(out, "[Tools: grep]") {
		t.Fatalf("briefing missing latest conversation facts or tool summary")
	}
}

func TestRunPluginEngineTurnPopulatesSystemPromptAndForkBriefing(t *testing.T) {
	runner := newMockEngineRunner()
	var gotReq pluginapi.EngineTurnRequest
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		gotReq = req
		return pluginapi.EngineTurnResult{StopReason: "done", Text: "ok"}, nil
	}

	tc, _, a, st, _, engModel := newEngineTestHarness(t, runner)
	sum, err := st.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// 预先写入两轮前文模拟 fork 或中途切换到外部引擎。
	if _, err := st.AppendReturningSeq(context.Background(), sum.ID, llm.Message{
		Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "我们约定项目代号叫 ORBIT-7"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendReturningSeq(context.Background(), sum.ID, llm.Message{
		Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "好的，已记住项目代号 ORBIT-7"}},
	}); err != nil {
		t.Fatal(err)
	}
	a.RT.Agent.Registry().RegisterHook(agent.Hook{
		Name: "test.role",
		PromptHook: &stubEnginePromptHook{
			staticSections: []prompt.Section{{ID: "identity", Text: "Role: @auditor"}},
		},
	})

	_, err = tc.runPluginEngineTurn(context.Background(), st, a.RT.Agent, agent.TurnRequest{
		SessionID: sum.ID,
		Text:      "刚才约定的代号是什么？",
		Prompt: agent.PromptConfig{
			Tone:               prompt.ToneCandid,
			CustomInstructions: "首行输出 [PLUME-CTX-OK]",
		},
	}, engModel, agent.TurnCallbacks{})
	if err != nil {
		t.Fatalf("runPluginEngineTurn failed: %v", err)
	}
	if !strings.Contains(gotReq.SystemPromptAppend, "[PLUME-CTX-OK]") || !strings.Contains(gotReq.SystemPromptAppend, "Role: @auditor") || !strings.Contains(gotReq.SystemPromptAppend, "candid") {
		t.Fatalf("SystemPromptAppend missing expected parts: %q", gotReq.SystemPromptAppend)
	}
	if !strings.Contains(gotReq.Briefing, "ORBIT-7") || strings.Contains(gotReq.Briefing, "刚才约定的代号是什么") {
		t.Fatalf("Briefing must carry prior history only (excluding current turn): %q", gotReq.Briefing)
	}
}

type mockEngineRunnerWithMCP struct {
	*mockEngineRunner
	hasTools    bool
	bindCalls   int
	unbindCalls int
	lastBoundRO bool
}

func (m *mockEngineRunnerWithMCP) BindTurnMCPBridge(sessionID, turnID, _ string, _ uint64, _ bool, readOnly, _ bool, _ []string, _ *agent.ToolContext) (pluginapi.EngineMCPServer, bool, error) {
	m.bindCalls++
	m.lastBoundRO = readOnly
	if !m.hasTools {
		return pluginapi.EngineMCPServer{}, false, nil
	}
	return pluginapi.EngineMCPServer{
		Name:    "plume",
		URL:     "http://127.0.0.1:45678/mcp/" + sessionID,
		Headers: map[string]string{"Authorization": "Bearer tok-" + turnID},
	}, true, nil
}

func (m *mockEngineRunnerWithMCP) UnbindTurnMCPBridge(_, _ string) {
	m.unbindCalls++
}

func (m *mockEngineRunnerWithMCP) DeleteSessionMCPBridge(string) {}

func TestRunPluginEngineTurnBindsAndUnbindsMCPBridge(t *testing.T) {
	base := newMockEngineRunner()
	runner := &mockEngineRunnerWithMCP{mockEngineRunner: base, hasTools: true}
	var gotReq pluginapi.EngineTurnRequest
	base.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		gotReq = req
		return pluginapi.EngineTurnResult{StopReason: "done", Text: "ok"}, nil
	}
	tc, _, a, st, _, engModel := newEngineTestHarness(t, runner)
	sum, err := st.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tc.runPluginEngineTurn(context.Background(), st, a.RT.Agent, agent.TurnRequest{
		SessionID: sum.ID, Text: "use host tools",
	}, engModel, agent.TurnCallbacks{}); err != nil {
		t.Fatalf("runPluginEngineTurn failed: %v", err)
	}
	if runner.bindCalls != 1 || runner.unbindCalls != 1 || len(gotReq.MCPServers) != 1 || gotReq.MCPServers[0].Name != "plume" {
		t.Fatalf("MCP bridge bind/unbind mismatch: bind=%d unbind=%d mcps=%+v", runner.bindCalls, runner.unbindCalls, gotReq.MCPServers)
	}

	// 可用工具数为 0 时，不注入 MCPServers 且不调用 Unbind。
	runner.hasTools = false
	if _, err := tc.runPluginEngineTurn(context.Background(), st, a.RT.Agent, agent.TurnRequest{
		SessionID: sum.ID, Text: "strict readonly no tools", Prompt: agent.PromptConfig{ReadOnly: true},
	}, engModel, agent.TurnCallbacks{}); err != nil {
		t.Fatalf("runPluginEngineTurn zero-tools failed: %v", err)
	}
	if !runner.lastBoundRO || len(gotReq.MCPServers) != 0 || runner.unbindCalls != 1 {
		t.Fatalf("zero-tool turn must pass empty MCPServers without extra unbind: ro=%v mcps=%+v unbind=%d", runner.lastBoundRO, gotReq.MCPServers, runner.unbindCalls)
	}
}

func TestEngineContextReviewRegressions(t *testing.T) {
	reg := agent.NewRegistry()
	var beforeApproveCalled bool
	reg.RegisterHook(agent.Hook{
		Name: "test.sysprompt",
		SystemPrompt: func(cwd string, _ []string) string {
			return "<skills>skill-from-hook:" + cwd + "</skills>"
		},
		SessionReadOnly: func(sid string) bool {
			return sid == "sess-ro-sub"
		},
		BeforeToolApprove: func(_ context.Context, _ agent.ToolApproveInput) (agent.ToolApproveResult, error) {
			beforeApproveCalled = true
			return agent.ToolApproveResult{Decision: agent.ToolApproveAllow}, nil
		},
	})
	reg.RegisterHook(agent.Hook{
		Name: "test.static",
		PromptHook: &stubEnginePromptHook{
			staticSections: []prompt.Section{{ID: "role", Text: "Role: static-section"}},
		},
	})
	ag := agent.NewKernel(nil, reg)

	// 1. Hook.SystemPrompt 必须收集且排在 PromptHook.StaticPromptSections 之前（修复 B4）。
	sysOut := turnengine.BuildSystemPromptAppend(ag, agent.TurnRequest{
		SessionID: "sess-1",
		Scope:     workspace.Scope{CWD: "/ws/demo"},
	}, false)
	idxSys := strings.Index(sysOut, "<skills>skill-from-hook:/ws/demo</skills>")
	idxStatic := strings.Index(sysOut, "Role: static-section")
	if idxSys < 0 || idxStatic < 0 || idxSys > idxStatic {
		t.Fatalf("SystemPrompt must appear before StaticPromptSections, got:\n%s", sysOut)
	}

	// 2. resolveEffectiveTurnReadOnly 必须识别只读子智能体钩子（修复 B3a）。
	if !turnengine.ResolveEffectiveTurnReadOnly(context.Background(), nil, ag, "sess-ro-sub", false) {
		t.Fatal("expected read-only subagent session to resolve effReadOnly=true even when planMode=false")
	}
	if turnengine.ResolveEffectiveTurnReadOnly(context.Background(), nil, ag, "sess-rw", false) {
		t.Fatal("expected normal session to stay read-write")
	}

	// 3. BuildToolContext 必须经 NewExternalToolContext 绑定 Registry，使 BeforeToolApprove 钩子生效（修复 B3b）。
	tc := turnengine.BuildToolContext(context.Background(), "turn-ctx-1", nil, ag, nil, agent.TurnRequest{
		SessionID:  "sess-1",
		Permission: agent.PermissionAsk,
		Scope:      workspace.Scope{CWD: "/ws/demo"},
	}, false)
	approved, err := tc.Approve(context.Background(), agent.ApprovalRequest{ToolName: "custom_write", Title: "Write"})
	if err != nil || !approved || !beforeApproveCalled {
		t.Fatalf("expected BeforeToolApprove hook to run via bound Registry: approved=%v called=%v err=%v", approved, beforeApproveCalled, err)
	}

	// 4. 纯图片历史消息在交接摘要中保留占位，Continue 续跑不重复回放最后一条相同用户消息（修复 #4）。
	prior := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "image", MediaType: "image/png", Path: "a.png"}}},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "收到截图"}}},
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "继续分析"}}},
	}
	trimmed := turnengine.TrimContinueDuplicateUserMsg(prior, agent.TurnRequest{Continue: true, Text: "继续分析"})
	briefing := turnengine.BuildBriefing(trimmed, turnengine.MaxBriefingBytes)
	if !strings.Contains(briefing, "[User] [Image]") {
		t.Fatalf("expected image-only prior message placeholder in briefing, got:\n%s", briefing)
	}
	if strings.Contains(briefing, "继续分析") {
		t.Fatalf("expected duplicate trailing user message to be trimmed on Continue, got:\n%s", briefing)
	}
}
