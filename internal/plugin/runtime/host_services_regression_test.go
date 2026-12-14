// host_services_regression_test.go 验证宿主服务注册、注入鉴权、统一内置契约插件路由、受控连接器传输与停用清理。
package pluginruntime

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"sync/atomic"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	mcpstore "plume/internal/core/agent/runtime/mcp/store"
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

func makeMinimalInProcStream() func(ctx context.Context, in io.Reader, out io.Writer) error {
	return func(ctx context.Context, in io.Reader, out io.Writer) error {
		br := bufio.NewReaderSize(in, 64*1024)
		for {
			if ctx.Err() != nil {
				return nil
			}
			env, err := pluginapi.ReadFrame(br)
			if err != nil {
				return nil
			}
			if env.Kind != pluginapi.KindRequest {
				continue
			}
			switch env.Op {
			case pluginapi.OpHello:
				req, derr := pluginapi.DecodeHelloRequest(env.Body)
				if derr != nil {
					return derr
				}
				sel, nerr := pluginapi.Negotiate(req.API, pluginapi.V2_0Range)
				if nerr != nil {
					return nerr
				}
				body, _ := json.Marshal(pluginapi.HelloResponse{
					PluginID: req.PluginID, PluginVersion: req.PluginVersion,
					ManifestSHA256: req.ManifestSHA256, Selected: sel, Nonce: req.Nonce,
				})
				if werr := pluginapi.WriteFrame(out, pluginapi.Envelope{
					V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse,
					ID: env.ID, OK: pluginapi.BoolPtr(true), Body: body,
				}); werr != nil {
					return werr
				}
			case pluginapi.OpPing:
				if werr := pluginapi.WriteFrame(out, pluginapi.Envelope{
					V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse,
					ID: env.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{}`),
				}); werr != nil {
					return werr
				}
			case pluginapi.OpShutdown:
				_ = pluginapi.WriteFrame(out, pluginapi.Envelope{
					V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse,
					ID: env.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{}`),
				})
				return nil
			}
		}
	}
}

func TestBuiltinContractHostServicesTransportAndCleanup(t *testing.T) {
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

	var changedCount atomic.Int32
	rt.BindHostServices(HostServices{
		Plan: func(_ context.Context, pid, sid string, open bool) (json.RawMessage, error) {
			if pid != "plume.fixture" || sid != "session-1" || open {
				t.Fatalf("unexpected plan call: pid=%q sid=%q open=%v", pid, sid, open)
			}
			return json.RawMessage(`{"plan":null}`), nil
		},
		Changed: func() { changedCount.Add(1) },
	})

	builtinCaps := []pluginapi.CapabilityGrant{
		{Name: pluginapi.CapSessionsRead},
		{Name: pluginapi.CapNetFetch, Domains: []string{"example.com"}},
	}
	spec := BuiltinContractSpec{
		Manifest: pluginapi.Manifest{
			ManifestVersion: pluginapi.ManifestVersion,
			ID:              "plume.fixture",
			Version:         "1.0.0",
			DisplayName:     "Builtin Fixture",
			API:             pluginapi.V2_0Range,
			Runtime:         pluginapi.RuntimeNativeBin,
			Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnDemand},
			Inject:          []string{"plume.plan", "plume.mcp"},
			Capabilities:    builtinCaps,
		},
		RunStream: makeMinimalInProcStream(),
	}
	if err := rt.RegisterBuiltinContractPlugin(spec); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugin: %v", err)
	}
	if !rt.IsPluginEnabled("plume.fixture") {
		t.Fatal("builtin contract plugin must be active in rt.activePlugins")
	}

	// 1. 未注册的 plume.* 身份与外部伪造身份均无权调用宿主服务、登记动态 MCP 或获取受控传输（旧 BuiltinEnabled 回退已彻底删除）。
	forgedCaller := capgate.CallerIdentity{PluginID: "plume.forged", Capabilities: builtinCaps}
	planReq := pluginapi.ServiceCallRequest{Service: "plume.plan", Method: "query", SessionID: "session-1", Payload: json.RawMessage(`{}`)}
	if _, err := rt.svcRouter.Route(ctx, forgedCaller, rt.pluginInjectList("plume.forged"), planReq); err == nil {
		t.Fatal("未注册 plume.* 身份仍可调用 plume.plan")
	}
	mcpPayload := json.RawMessage(`{"name":"builtin-mcp","config":{"transport":"http","url":"https://example.com/mcp","enabled":false}}`)
	mcpRegReq := pluginapi.ServiceCallRequest{Service: "plume.mcp", Method: "register", Payload: mcpPayload}
	if _, err := rt.svcRouter.Route(ctx, forgedCaller, []string{"plume.mcp"}, mcpRegReq); err == nil {
		t.Fatal("未激活 plume.* 身份仍可登记动态 MCP")
	}
	if _, err := rt.PluginMCPTransport(mcpstore.ServerConfig{
		ID:        "dynamic__plume.forged__builtin-mcp",
		Plugin:    "plume.forged",
		Transport: mcpstore.TransportHTTP,
		URL:       "https://example.com/mcp",
	}, nil, nil, nil, nil); err == nil {
		t.Fatal("未注册 plume.* 插件仍能经 PluginMCPTransport 建立连接")
	}

	// 2. 已注册且激活的内置契约插件统一走 rt.activePlugins + svcRouter + host.List 权限边界。
	caller := capgate.CallerIdentity{PluginID: "plume.fixture", Capabilities: builtinCaps}
	inject := rt.pluginInjectList("plume.fixture")
	if _, err := rt.svcRouter.Route(ctx, caller, inject, planReq); err != nil {
		t.Fatalf("builtin plume.plan query failed: %v", err)
	}
	if _, err := rt.svcRouter.Route(ctx, caller, inject, mcpRegReq); err != nil {
		t.Fatalf("builtin plume.mcp register failed: %v", err)
	}
	servers := rt.DynamicMCPServers()
	if len(servers) != 1 || servers[0].Plugin != "plume.fixture" || servers[0].ID != "dynamic__plume.fixture__builtin-mcp" {
		t.Fatalf("unexpected builtin dynamic MCP servers: %+v", servers)
	}
	if changedCount.Load() == 0 {
		t.Fatal("expected HostServices.Changed callback on register")
	}

	// 3. PluginMCPTransport 对已启用内置契约插件放行已授权域名，拒绝越权域名。
	tr, err := rt.PluginMCPTransport(servers[0], nil, nil, nil, nil)
	if err != nil || tr == nil {
		t.Fatalf("PluginMCPTransport for enabled builtin failed: tr=%v err=%v", tr, err)
	}
	ungranted := servers[0].Clone()
	ungranted.URL = "https://ungranted.example/mcp"
	if _, err := rt.PluginMCPTransport(ungranted, nil, nil, nil, nil); err == nil {
		t.Fatal("PluginMCPTransport must reject ungranted domain for builtin contract plugin")
	}

	// 4. 停用内置契约插件后，立即退出 activePlugins、清理动态连接器并拒绝后续服务修改与传输创建。
	if err := rt.SetPluginEnabled(ctx, "plume.fixture", false); err != nil {
		t.Fatalf("SetPluginEnabled(false): %v", err)
	}
	if rt.IsPluginEnabled("plume.fixture") {
		t.Fatal("disabled builtin plugin must not remain enabled")
	}
	if got := rt.DynamicMCPServers(); len(got) != 0 {
		t.Fatalf("内置停用资源残留: %+v", got)
	}
	if _, err := rt.PluginMCPTransport(servers[0], nil, nil, nil, nil); err == nil {
		t.Fatal("停用的内置插件仍可通过 PluginMCPTransport")
	}
	if _, err := rt.svcRouter.Route(ctx, caller, inject, mcpRegReq); err == nil {
		t.Fatal("停用的内置插件仍可登记动态连接器")
	}
	mcpRemoveReq := pluginapi.ServiceCallRequest{Service: "plume.mcp", Method: "remove", Payload: mcpPayload}
	if _, err := rt.svcRouter.Route(ctx, caller, inject, mcpRemoveReq); err == nil {
		t.Fatal("停用的内置插件仍可移除动态连接器")
	}

	// 5. 重新启用后恢复激活态与连接器传输能力。
	if err := rt.SetPluginEnabled(ctx, "plume.fixture", true); err != nil {
		t.Fatalf("SetPluginEnabled(true): %v", err)
	}
	if !rt.IsPluginEnabled("plume.fixture") {
		t.Fatal("re-enabled builtin plugin must be active")
	}
	if tr, err := rt.PluginMCPTransport(servers[0], nil, nil, nil, nil); err != nil || tr == nil {
		t.Fatalf("PluginMCPTransport after re-enable failed: tr=%v err=%v", tr, err)
	}
}
