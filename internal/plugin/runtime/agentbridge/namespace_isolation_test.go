// namespace_isolation_test.go 验证 agentbridge 完整管理已接入的 plume.* 内置契约插件与第三方外部插件，
// 且对单个契约插件的同步/启停/移除绝不干扰共享 agent.Registry 中其他内置插件的工具与钩子。
package agentbridge

import (
	"slices"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent"
)

func TestBridgeAndHookAdapterManageBuiltinContractAndPreservePeers(t *testing.T) {
	reg := agent.NewRegistry()
	reg.RegisterPluginTool("plume.subagents", stubCoreTool{name: "task", readOnly: false})
	reg.RegisterPluginHook("plume.subagents", agent.Hook{Name: "plume.subagents"})
	reg.SetPluginEnabled("plume.subagents", true)

	br := New(reg, &fakeInvoker{}, newFakeBinder())
	ha := NewHookAdapter(reg, &haTestInvoker{})

	// 已通过宿主 OriginBuiltin 注册的 plume.* 契约插件可经 Bridge 与 HookAdapter 完整管理工具与拦截器。
	br.SyncPluginTools("plume.contract-demo", []pluginapi.ToolDef{{Name: "inspect", ReadOnly: true}})
	ha.SyncPluginInterceptors("plume.contract-demo", []pluginapi.InterceptorDecl{{
		Hook:  pluginapi.InterceptPromptSubmit,
		Phase: pluginapi.PhaseBefore,
		Order: 10,
	}})

	names := toolNames(reg.DefinitionsForSession("s1", true, br.ToolFilter()))
	if !slices.Contains(names, "plume.contract-demo/inspect") {
		t.Fatalf("expected builtin contract tool plume.contract-demo/inspect registered, got=%v", names)
	}
	if !slices.Contains(names, "task") || !reg.IsPluginEnabled("plume.subagents") {
		t.Fatalf("peer builtin plume.subagents must remain intact, got=%v", names)
	}
	if gotHooks := len(reg.Hooks()); gotHooks != 2 {
		t.Fatalf("expected original builtin hook + contract interceptor hook (2), got %d", gotHooks)
	}

	// 停用与移除 plume.contract-demo 仅回收自身工具与拦截器，绝不影响同命名空间的其他原生内置插件。
	br.SetPluginEnabled("plume.contract-demo", false)
	if reg.IsPluginEnabled("plume.contract-demo") {
		t.Fatal("expected plume.contract-demo to be disabled")
	}
	names = toolNames(reg.DefinitionsForSession("s1", true, br.ToolFilter()))
	if slices.Contains(names, "plume.contract-demo/inspect") {
		t.Fatalf("disabled builtin contract tool must be hidden, got=%v", names)
	}
	br.RemovePluginTools("plume.contract-demo")
	ha.RemovePluginInterceptors("plume.contract-demo")

	if !reg.IsPluginEnabled("plume.subagents") {
		t.Fatal("removing contract plugin must not disable peer builtin plume.subagents")
	}
	names = toolNames(reg.DefinitionsForSession("s1", true, br.ToolFilter()))
	if !slices.Contains(names, "task") {
		t.Fatalf("peer builtin tool task vanished; got=%v", names)
	}
	hooks := reg.Hooks()
	if len(hooks) != 1 || hooks[0].Name != "plume.subagents" {
		t.Fatalf("expected only original peer builtin hook to remain, got %+v", hooks)
	}

	// 配对正例：普通第三方外部插件仍受桥接器正常管理（注册、停用、移除）。
	br.SyncPluginTools("vendor.demo", []pluginapi.ToolDef{{Name: "ping"}})
	names = toolNames(reg.DefinitionsForSession("s1", true, br.ToolFilter()))
	if !slices.Contains(names, "vendor.demo/ping") {
		t.Fatalf("expected third-party tool vendor.demo/ping to register, got=%v", names)
	}
	br.SetPluginEnabled("vendor.demo", false)
	if reg.IsPluginEnabled("vendor.demo") {
		t.Fatal("expected third-party plugin vendor.demo to be disabled")
	}
	names = toolNames(reg.DefinitionsForSession("s1", true, br.ToolFilter()))
	if slices.Contains(names, "vendor.demo/ping") {
		t.Fatalf("disabled third-party tool vendor.demo/ping should be hidden; got=%v", names)
	}
}
