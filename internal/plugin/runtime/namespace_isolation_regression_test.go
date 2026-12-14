// namespace_isolation_regression_test.go 验证外部插件运行时扫描 <DataDir>/plugins 下内置插件数据目录
// 及同名恶意外部目录时，绝不会反关共享 agent.Registry 中的 plume.* 内置插件工具与钩子。
package pluginruntime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"plume/internal/core/agent"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/llm"
)

type stubBuiltinAgentTool struct {
	name string
}

func (t stubBuiltinAgentTool) Definition() llm.ToolDefinition {
	return llm.ToolDefinition{Name: t.name}
}
func (t stubBuiltinAgentTool) ReadOnly() bool { return false }
func (t stubBuiltinAgentTool) Execute(_ context.Context, _ *agent.ToolContext, _ json.RawMessage) agent.ToolOutput {
	return agent.ToolOutput{Content: t.name}
}

type stubBuiltinPromptHook struct{}

func (stubBuiltinPromptHook) StaticPromptSections(agent.PromptHookContext) []prompt.Section {
	return []prompt.Section{{ID: "subagents:roster", Text: "Available Subagent Roles"}}
}
func (stubBuiltinPromptHook) DynamicPromptSections(agent.PromptHookContext) []prompt.Section {
	return nil
}

func TestExternalRuntimeRefreshPreservesBuiltinPluginsInSharedRegistry(t *testing.T) {
	dir := t.TempDir()

	// 1. 复现生产数据目录：plume.subagents / plume.side-chat / plume.scheduled 在 <DataDir>/plugins/<id> 下落盘状态文件（无 manifest.json）。
	for path, body := range map[string]string{
		filepath.Join(dir, "plugins", "plume.subagents", "subagents.json"): `{"tasks":[]}`,
		filepath.Join(dir, "plugins", "plume.side-chat", "bindings.json"):  `{}`,
		filepath.Join(dir, "plugins", "plume.scheduled", "tasks.json"):     `[]`,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// 模拟内置契约插件注册完成后共享 agent.Registry 的初始状态。
	agentReg := agent.NewRegistry()
	agentReg.RegisterPluginTool("plume.subagents", stubBuiltinAgentTool{name: "task"})
	agentReg.RegisterPluginTool("plume.subagents", stubBuiltinAgentTool{name: "stop_subagent"})
	agentReg.RegisterPluginHook("plume.subagents", agent.Hook{Name: "plume.subagents", PromptHook: stubBuiltinPromptHook{}})
	agentReg.SetPluginEnabled("plume.subagents", true)
	agentReg.RegisterPluginTool("plume.side-chat", stubBuiltinAgentTool{name: "read_main_chat"})
	agentReg.SetPluginEnabled("plume.side-chat", true)
	agentReg.SetPluginEnabled("plume.scheduled", true)

	rt := NewWithOptions(dir, nil, func(string) bool { return true })
	t.Cleanup(func() { _ = rt.Close(context.Background()) })
	rt.BindAgent(agentReg)

	// 模拟 run.go:223 StartAsync 中的 Refresh + SyncAgentTools。
	if err := rt.RefreshAndSync(context.Background()); err != nil {
		t.Fatalf("RefreshAndSync failed: %v", err)
	}

	for _, id := range []string{"plume.subagents", "plume.side-chat", "plume.scheduled"} {
		if !agentReg.IsPluginEnabled(id) {
			t.Fatalf("builtin plugin %q was unexpectedly disabled in shared agent.Registry after external refresh", id)
		}
	}

	defs := agentReg.DefinitionsForSession("top-session", true, rt.ToolFilter())
	var names []string
	for _, d := range defs {
		names = append(names, d.Name)
	}
	for _, want := range []string{"task", "stop_subagent"} {
		if !slices.Contains(names, want) {
			t.Fatalf("missing builtin subagent tool %q after external refresh; got=%v", want, names)
		}
	}

	hasRoster := false
	for _, h := range agentReg.Hooks() {
		if h.PromptHook != nil {
			for _, sec := range h.PromptHook.StaticPromptSections(agent.PromptHookContext{SessionID: "top-session"}) {
				if sec.ID == "subagents:roster" {
					hasRoster = true
				}
			}
		}
	}
	if !hasRoster {
		t.Fatal("subagents:roster hook disappeared from agent.Registry after external refresh")
	}

	for _, entry := range rt.CatalogSnapshot() {
		if entry.ID == "plume.subagents" || entry.ID == "plume.side-chat" || entry.ID == "plume.scheduled" {
			t.Fatalf("builtin data dir leaked into external CatalogSnapshot: %+v", entry)
		}
	}

	// 2. 对抗场景：local-plugins 下放置同名伪造 manifest 的 plume.subagents，并配对一个普通坏外部插件 vendor.broken。
	for path, body := range map[string]string{
		filepath.Join(dir, "local-plugins", "plume.subagents", "manifest.json"): `{"manifestVersion":2,"id":"plume.subagents"}`,
		filepath.Join(dir, "local-plugins", "vendor.broken", "readme.txt"):      `broken`,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if err := rt.RefreshAndSync(context.Background()); err != nil {
		t.Fatalf("second RefreshAndSync failed: %v", err)
	}

	if !agentReg.IsPluginEnabled("plume.subagents") {
		t.Fatal("hostile local-plugins/plume.subagents disabled builtin plume.subagents in agent.Registry")
	}
	if _, ok := agentReg.LookupFor("top-session", "task", rt.ToolFilter()); !ok {
		t.Fatal("task tool disappeared after hostile local-plugins/plume.subagents refresh")
	}

	foundBrokenThirdParty := false
	for _, entry := range rt.CatalogSnapshot() {
		if entry.ID == "vendor.broken" && entry.Status == "unavailable" {
			foundBrokenThirdParty = true
		}
	}
	if !foundBrokenThirdParty {
		t.Fatalf("expected vendor.broken to remain reported as unavailable; got=%+v", rt.CatalogSnapshot())
	}
	if agentReg.IsPluginEnabled("vendor.broken") {
		t.Fatal("expected inactive third-party plugin vendor.broken to be disabled in agent.Registry")
	}
}
