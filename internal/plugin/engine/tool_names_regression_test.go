package engine

import (
	"strings"
	"testing"

	"plume/internal/core/agent"
)

func TestWireToolNameEnginePrompt(t *testing.T) {
	names := []string{
		"plume.subagents/task", "plume.subagents/stop_subagent", "plume.spawn-session/spawn_session",
		"other.plugin/task", "plume_subagents__task_516af4dc",
	}
	reg := agent.NewRegistry()
	for _, name := range names {
		reg.RegisterTool(engineStubTool{name: name})
	}
	reg.RegisterTool(engineStubTool{name: "plume.subagents/yield"})
	kernel := agent.NewKernel(nil, reg)
	req := agent.TurnRequest{SessionID: "top"}
	top := AppendMCPToolsPrompt("", kernel, req, false, false, true, nil)
	for _, prompt := range []string{top, ExternalEngineToolsPrompt(names)} {
		for _, want := range []string{
			"`plume_subagents__task_e1ed40eb` tool when delegating",
			"Use `plume_subagents__stop_subagent_cfa46e14` to cancel",
			"`plume_spawn-session__spawn_session_69d2cc43` tool to open",
			"Additional host tools: other_plugin__task_eee60a64, plume_subagents__task_516af4dc",
		} {
			if !strings.Contains(prompt, want) {
				t.Fatalf("路由提示缺少 %q，得到 %s", want, prompt)
			}
		}
	}
	if strings.Contains(top, "yield") {
		t.Errorf("顶层提示泄露子会话工具 %s", top)
	}
	req.Prompt.IsSubsession = true
	child := AppendMCPToolsPrompt("", kernel, req, false, false, true, nil)
	if !strings.Contains(child, "`plume_subagents__yield_06a7efb6` tool to return") || strings.Contains(child, "delegating") {
		t.Errorf("子会话路由异常 %s", child)
	}
	native := AppendMCPToolsPrompt("", kernel, req, false, false, true, []string{"subagents"})
	if strings.Contains(native, "yield") || !strings.Contains(native, "other_plugin__task_eee60a64") {
		t.Errorf("原生工具差集异常 %s", native)
	}
}
