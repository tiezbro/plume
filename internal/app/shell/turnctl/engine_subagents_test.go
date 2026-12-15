// engine_subagents_test.go 验证外部引擎 MCP 工具名归一化、协作路由提示词与原生 subagent 事件转发及中止收敛。
package turnctl

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/llm"
)

type stubCollabTool struct{ name string }

func (t stubCollabTool) Definition() llm.ToolDefinition {
	return llm.ToolDefinition{Name: t.name}
}
func (t stubCollabTool) ReadOnly() bool { return false }
func (t stubCollabTool) Execute(_ context.Context, _ *agent.ToolContext, _ json.RawMessage) agent.ToolOutput {
	return agent.ToolOutput{Content: "ok"}
}

type stubSubagentEngineRunner struct {
	gotReq   pluginapi.EngineTurnRequest
	onStream func(onEvent func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error)
}

func (r *stubSubagentEngineRunner) ResolveEngine(string) (string, string, bool) {
	return "com.plumeai.codex", "codex", true
}
func (r *stubSubagentEngineRunner) BindTurnToolContext(string, string, string, uint64, *agent.ToolContext) {
}
func (r *stubSubagentEngineRunner) UnbindTurnToolContext(string) {}
func (r *stubSubagentEngineRunner) BindTurnMCPBridge(_, _, _ string, _ uint64, _, _, _ bool, _ []string, _ *agent.ToolContext) (pluginapi.EngineMCPServer, bool, error) {
	return pluginapi.EngineMCPServer{Name: "plume", URL: "http://127.0.0.1:4321/mcp/test"}, true, nil
}
func (r *stubSubagentEngineRunner) UnbindTurnMCPBridge(string, string) {}
func (r *stubSubagentEngineRunner) DeleteSessionMCPBridge(string)      {}
func (r *stubSubagentEngineRunner) RunEngineTurn(_ context.Context, _ string, req pluginapi.EngineTurnRequest, onEvent func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
	r.gotReq = req
	if r.onStream != nil {
		return r.onStream(onEvent)
	}
	return pluginapi.EngineTurnResult{StopReason: "done", Text: "ok"}, nil
}
func (r *stubSubagentEngineRunner) SteerEngineTurn(context.Context, string, pluginapi.EngineTurnSteerRequest) (bool, string, error) {
	return false, "", nil
}
func (r *stubSubagentEngineRunner) CancelEngineTurn(string, string, string, string) error { return nil }

func TestPluginEngineNormalizesMCPToolNamesAndForwardsNativeSubagents(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	rt := state.NewRuntime(state.RuntimeOptions{DataDir: t.TempDir()})
	defer rt.Close(time.Second, nil, nil)
	app := &state.App{DataDir: t.TempDir(), RT: rt}

	reg := agent.NewRegistry()
	reg.RegisterTool(stubCollabTool{name: "task"})
	reg.RegisterTool(stubCollabTool{name: "spawn_session"})
	turnAgent := agent.NewKernel(nil, reg)

	var seenStarts []string
	runner := &stubSubagentEngineRunner{
		onStream: func(onEvent func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			// 1. Plume MCP 桥接工具名应自动归一化为裸工具名，确保内联卡片匹配。
			onEvent(pluginapi.EngineTurnEvent{
				Kind: "tool_start", ToolCallID: "call-mcp-1", ToolName: "mcp__plume_direct__task",
				ToolInput: json.RawMessage(`{"description":"audit","prompt":"check"}`),
			})
			onEvent(pluginapi.EngineTurnEvent{Kind: "tool_done", ToolCallID: "call-mcp-1", ToolOutput: "Dispatched subagent task sa-abcdef123456"})
			// 非 Plume MCP 工具名应保持原样。
			onEvent(pluginapi.EngineTurnEvent{Kind: "tool_start", ToolCallID: "call-ext-1", ToolName: "mcp__github__list_issues"})
			onEvent(pluginapi.EngineTurnEvent{Kind: "tool_done", ToolCallID: "call-ext-1", ToolOutput: "[]"})
			// 2. 外部引擎原生 subagent 事件应实时投影进 plume.subagents。
			onEvent(pluginapi.EngineTurnEvent{
				Kind: "tool_start", ToolCallID: "subagent-thr-9", ToolName: "subagent",
				ToolInput: json.RawMessage(`{"provider":"codex","childSessionId":"thr-9","agent":"explorer","description":"Scan router","prompt":"Inspect router.go","toolCalls":1}`),
			})
			onEvent(pluginapi.EngineTurnEvent{Kind: "tool_output_delta", ToolCallID: "subagent-thr-9", ToolOutput: "→ read router.go\n"})
			onEvent(pluginapi.EngineTurnEvent{
				Kind: "tool_done", ToolCallID: "subagent-thr-9", ToolOutput: "router.go forwards approvals only.",
				ToolInput: json.RawMessage(`{"provider":"codex","toolCalls":2,"status":"completed"}`),
			})
			return pluginapi.EngineTurnResult{StopReason: "done", Text: "all checked"}, nil
		},
	}

	ctrl := &Controller{App: app, EngineRunner: runner}
	_, err := ctrl.runPluginEngineTurn(context.Background(), nil, turnAgent, agent.TurnRequest{
		SessionID: "sess-parent",
		Text:      "check repo",
	}, state.ComposerModel{AgentID: "codex", ProviderID: "codex", ModelID: "gpt-5.4", EngineCaps: pluginapi.EngineCapabilities{MCPBridge: true}}, agent.TurnCallbacks{
		OnToolStart: func(c llm.Content) { seenStarts = append(seenStarts, c.Name) },
	})
	if err != nil {
		t.Fatalf("runPluginEngineTurn failed: %v", err)
	}

	if !strings.Contains(runner.gotReq.SystemPromptAppend, "<plume_orchestration_routing>") ||
		!strings.Contains(runner.gotReq.SystemPromptAppend, "spawn_session") {
		t.Fatalf("expected orchestration routing prompt in SystemPromptAppend, got %q", runner.gotReq.SystemPromptAppend)
	}
	if len(seenStarts) != 3 || seenStarts[0] != "task" || seenStarts[1] != "mcp__github__list_issues" || seenStarts[2] != "subagent" {
		t.Fatalf("unexpected normalized tool names: %v", seenStarts)
	}
	tasks := rt.Collab.Tasks().ListForParent("sess-parent")
	if len(tasks) != 1 {
		t.Fatalf("expected 1 projected native subagent task, got %d (%+v)", len(tasks), tasks)
	}
	if !tasks[0].IsProviderNative() || tasks[0].State != delivery.TaskDone || tasks[0].Agent != "explorer" ||
		tasks[0].ToolCallCount != 2 || len(tasks[0].ActivityLog) != 1 || tasks[0].ResultText != "router.go forwards approvals only." {
		t.Fatalf("unexpected projected native task: %+v", tasks[0])
	}
}

func TestPluginEngineFinalizeConvergesUnfinishedNativeSubagents(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	rt := state.NewRuntime(state.RuntimeOptions{DataDir: t.TempDir()})
	defer rt.Close(time.Second, nil, nil)
	app := &state.App{DataDir: t.TempDir(), RT: rt}

	runner := &stubSubagentEngineRunner{
		onStream: func(onEvent func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			onEvent(pluginapi.EngineTurnEvent{
				Kind: "tool_start", ToolCallID: "subagent-thr-orphan", ToolName: "subagent",
				ToolInput: json.RawMessage(`{"provider":"codex","childSessionId":"thr-orphan","agent":"worker","description":"Long task"}`),
			})
			return pluginapi.EngineTurnResult{StopReason: "cancelled"}, context.Canceled
		},
	}

	ctrl := &Controller{App: app, EngineRunner: runner}
	_, _ = ctrl.runPluginEngineTurn(context.Background(), nil, agent.NewKernel(nil, nil), agent.TurnRequest{
		SessionID: "sess-abort",
		Text:      "run task",
	}, state.ComposerModel{AgentID: "codex", ProviderID: "codex", ModelID: "gpt-5.4", EngineCaps: pluginapi.EngineCapabilities{MCPBridge: true}}, agent.TurnCallbacks{})

	tasks := rt.Collab.Tasks().ListForParent("sess-abort")
	if len(tasks) != 1 || tasks[0].State != delivery.TaskStopped || tasks[0].StopReason != delivery.TaskStopAborted {
		t.Fatalf("expected unfinished native subagent stopped on aborted turn, got %+v", tasks)
	}
}
