// host_services_regression_test.go 验证宿主服务注册、注入鉴权、连接器归属和停用清理。
package pluginruntime

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/plugin/host/capgate"
)

func TestHostServicesPlanAndDynamicMCP(t *testing.T) {
	ctx := context.Background()
	rt := New(t.TempDir(), nil)
	t.Cleanup(func() {
		if err := rt.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	if err := rt.RefreshAndSync(ctx); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"plume.plan", "plume.mcp"} {
		if owner := rt.ServiceRegistry().Snapshot()[name]; owner != "plume.host" {
			t.Fatalf("缺失宿主服务 %s %q", name, owner)
		}
	}
	called := 0
	rt.BindHostServices(HostServices{Plan: func(_ context.Context, pid, sid string, open bool) (json.RawMessage, error) {
		if pid != "com.example.fixture" || sid != "session-1" || !open {
			t.Fatalf("计划请求丢失归属 %q %q %v", pid, sid, open)
		}
		called++
		return json.RawMessage(`{"opened":true}`), nil
	}})
	caller := capgate.CallerIdentity{PluginID: "com.example.fixture", Capabilities: []pluginapi.CapabilityGrant{{Name: pluginapi.CapSessionsRead}, {Name: pluginapi.CapNetFetch, Domains: []string{"example.com"}}}}
	req := pluginapi.ServiceCallRequest{Service: "plume.plan", Method: "open", SessionID: "session-1", Payload: json.RawMessage(`{}`)}
	if _, err := rt.svcRouter.Route(ctx, caller, nil, req); err == nil {
		t.Fatal("未声明 inject 仍可调用")
	}
	if _, err := rt.svcRouter.Route(ctx, caller, []string{"plume.plan"}, req); err != nil {
		t.Fatal(err)
	}
	if called != 1 {
		t.Fatalf("计划未打开 %d", called)
	}
	rt.mu.Lock()
	rt.activePlugins = map[string]struct{}{caller.PluginID: {}}
	rt.mu.Unlock()
	req = pluginapi.ServiceCallRequest{Service: "plume.mcp", Method: "register", Payload: json.RawMessage(`{"name":"connector","config":{"id":"forged","plugin":"another.plugin","transport":"http","url":"https://example.com/mcp","enabled":false}}`)}
	if _, err := rt.svcRouter.Route(ctx, caller, []string{"plume.mcp"}, req); err != nil {
		t.Fatal(err)
	}
	servers := rt.DynamicMCPServers()
	if len(servers) != 1 || servers[0].Plugin != caller.PluginID || servers[0].ID != "dynamic__com.example.fixture__connector" {
		t.Fatalf("连接器归属可伪造 %+v", servers)
	}
	bad := caller
	bad.Capabilities = nil
	if _, err := rt.svcRouter.Route(ctx, bad, []string{"plume.mcp"}, req); err == nil {
		t.Fatal("未授权登记被放行")
	}
	req.Payload = json.RawMessage(`{"name":"connector","config":{"transport":"http","url":"https://ungranted.example/mcp"}}`)
	if _, err := rt.svcRouter.Route(ctx, caller, []string{"plume.mcp"}, req); err == nil {
		t.Fatal("域名越权被放行")
	}
	rt.syncSubsystemsWithDisabled(caller.PluginID)
	if got := rt.DynamicMCPServers(); len(got) != 0 {
		t.Fatalf("停用残留动态资源 %+v", got)
	}
	req.Method = "remove"
	if _, err := rt.svcRouter.Route(ctx, caller, []string{"plume.mcp"}, req); err == nil {
		t.Fatal("停用调用方仍可修改资源")
	}
}

func TestBuiltinHostServicesAndCleanup(t *testing.T) {
	rt := New(t.TempDir(), nil)
	ctx := context.Background()
	t.Cleanup(func() {
		if err := rt.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	if err := rt.RefreshAndSync(ctx); err != nil {
		t.Fatal(err)
	}
	enabled := true
	rt.BindHostServices(HostServices{BuiltinEnabled: func(id string) bool { return enabled && id == "plume.fixture" }, Plan: func(context.Context, string, string, bool) (json.RawMessage, error) {
		return json.RawMessage(`{"plan":null}`), nil
	}})
	if _, err := rt.CallBuiltinService(ctx, "com.example.forged", "plume.plan", "query", "session-1", nil); err == nil {
		t.Fatal("外部身份冒用内置入口")
	}
	if _, err := rt.CallBuiltinService(ctx, "plume.fixture", "plume.plan", "query", "session-1", nil); err != nil {
		t.Fatal(err)
	}
	payload := json.RawMessage(`{"name":"builtin-mcp","config":{"transport":"http","url":"https://example.com/mcp","enabled":false}}`)
	if _, err := rt.CallBuiltinService(ctx, "plume.fixture", "plume.mcp", "register", "", payload); err != nil {
		t.Fatal(err)
	}
	if len(rt.DynamicMCPServers()) != 1 {
		t.Fatal("内置插件连接器登记失败")
	}
	enabled = false
	rt.ClearPluginServiceResources("plume.fixture")
	if len(rt.DynamicMCPServers()) != 0 {
		t.Fatal("内置停用资源残留")
	}
	if _, err := rt.CallBuiltinService(ctx, "plume.fixture", "plume.plan", "query", "session-1", nil); err == nil {
		t.Fatal("停用的内置插件仍可调用服务")
	}
}
