// route_verify_test.go 验证 Server.HasActiveTurnRoute 在热启动、冷启动、代际不匹配、解绑及并发读写下的零信任路由核验行为。
package mcpbridge

import (
	"context"
	"sync"
	"testing"

	"plume/internal/core/agent"
)

func TestServerHasActiveTurnRouteLifecycleAndRace(t *testing.T) {
	reg := agent.NewRegistry()
	reg.RegisterTool(&stubTool{name: "echo_tool", desc: "echo", readOnly: true})

	srv := NewServer(ServerConfig{Registry: reg})
	defer func() { _ = srv.Close(context.Background()) }()

	if srv.HasActiveTurnRoute("com.plumeai.acp", 1, "sess-1", "turn-1") {
		t.Fatal("unbound route must return false")
	}

	// 1. 热启动显式代际（instanceGen == 2）：仅完全匹配的四元组返回 true。
	if _, ok, err := srv.BindTurn(TurnBinding{
		SessionID:   "sess-1",
		TurnID:      "turn-1",
		PluginID:    "com.plumeai.acp",
		InstanceGen: 2,
		IsTopLevel:  true,
		ToolCtx:     &agent.ToolContext{SessionID: "sess-1", TurnID: "turn-1"},
	}); err != nil || !ok {
		t.Fatalf("BindTurn warm failed: ok=%v err=%v", ok, err)
	}

	if !srv.HasActiveTurnRoute("com.plumeai.acp", 2, "sess-1", "turn-1") {
		t.Fatal("exact warm route must return true")
	}
	if srv.HasActiveTurnRoute("com.plumeai.acp", 3, "sess-1", "turn-1") {
		t.Fatal("mismatched instanceGen=3 must return false")
	}
	if srv.HasActiveTurnRoute("com.plumeai.acp", 0, "sess-1", "turn-1") {
		t.Fatal("zero caller instanceGen against warm route must return false")
	}
	if srv.HasActiveTurnRoute("com.other.plugin", 2, "sess-1", "turn-1") {
		t.Fatal("wrong pluginID must return false")
	}
	if srv.HasActiveTurnRoute("com.plumeai.acp", 2, "sess-other", "turn-1") {
		t.Fatal("wrong sessionID must return false")
	}
	if srv.HasActiveTurnRoute("com.plumeai.acp", 2, "sess-1", "turn-other") {
		t.Fatal("wrong turnID must return false")
	}

	// 2. 解绑回合后立即失效。
	srv.UnbindTurn("sess-1", "turn-1")
	if srv.HasActiveTurnRoute("com.plumeai.acp", 2, "sess-1", "turn-1") {
		t.Fatal("unbound turn must return false")
	}

	// 3. 冷启动绑定（route.instanceGen == 0）：同插件/会话/回合携带真实代际返回 true，错插件/会话/回合返回 false。
	if _, ok, err := srv.BindTurn(TurnBinding{
		SessionID:   "sess-cold",
		TurnID:      "turn-cold",
		PluginID:    "com.plumeai.acp",
		InstanceGen: 0,
		IsTopLevel:  true,
		ToolCtx:     &agent.ToolContext{SessionID: "sess-cold", TurnID: "turn-cold"},
	}); err != nil || !ok {
		t.Fatalf("BindTurn cold failed: ok=%v err=%v", ok, err)
	}
	if !srv.HasActiveTurnRoute("com.plumeai.acp", 9, "sess-cold", "turn-cold") {
		t.Fatal("cold-start route with matching plugin/session/turn must return true")
	}
	if srv.HasActiveTurnRoute("com.plumeai.acp", 0, "sess-cold", "turn-cold") {
		t.Fatal("cold-start route must reject zero caller instanceGen")
	}
	if srv.HasActiveTurnRoute("com.evil.plugin", 9, "sess-cold", "turn-cold") {
		t.Fatal("cold-start route must reject wrong plugin")
	}

	// 4. CloseInstance 与 DeleteSession 必须立即撤销路由。
	if _, ok, err := srv.BindTurn(TurnBinding{
		SessionID:   "sess-2",
		TurnID:      "turn-2",
		PluginID:    "com.plumeai.codex",
		InstanceGen: 4,
		IsTopLevel:  true,
		ToolCtx:     &agent.ToolContext{SessionID: "sess-2", TurnID: "turn-2"},
	}); err != nil || !ok {
		t.Fatalf("BindTurn sess-2 failed: ok=%v err=%v", ok, err)
	}
	srv.CloseInstance("com.plumeai.codex", 4)
	if srv.HasActiveTurnRoute("com.plumeai.codex", 4, "sess-2", "turn-2") {
		t.Fatal("CloseInstance must revoke active route")
	}

	srv.DeleteSession("sess-cold")
	if srv.HasActiveTurnRoute("com.plumeai.acp", 9, "sess-cold", "turn-cold") {
		t.Fatal("DeleteSession must revoke active route")
	}

	// 5. 并发 BindTurn / HasActiveTurnRoute / UnbindTurn 在 -race 下零数据竞态。
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_, _, _ = srv.BindTurn(TurnBinding{
					SessionID:   "sess-race",
					TurnID:      "turn-race",
					PluginID:    "com.plumeai.acp",
					InstanceGen: uint64(idx + 1),
					IsTopLevel:  true,
					ToolCtx:     &agent.ToolContext{SessionID: "sess-race", TurnID: "turn-race"},
				})
				_ = srv.HasActiveTurnRoute("com.plumeai.acp", uint64(idx+1), "sess-race", "turn-race")
				srv.UnbindTurn("sess-race", "turn-race")
			}
		}(i)
	}
	wg.Wait()

	// 6. Close 后返回 false。
	_ = srv.Close(context.Background())
	if srv.HasActiveTurnRoute("com.plumeai.acp", 1, "sess-race", "turn-race") {
		t.Fatal("closed server must return false")
	}
}
