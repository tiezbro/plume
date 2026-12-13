// engines_mcp_wire_test.go 验证 BindTurnMCPBridge 完整透传 PluginID、InstanceGen（含 0 值 host 兜底）、
// PlanMode 与 NativeTools 至 mcpbridge.TurnBinding。
package pluginruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/plugin/runtime/mcpbridge"
)

type mcpWireStubTool struct {
	name     string
	readOnly bool
}

func (t mcpWireStubTool) Definition() llm.ToolDefinition {
	return llm.ToolDefinition{Name: t.name, Description: t.name}
}
func (t mcpWireStubTool) ReadOnly() bool { return t.readOnly }
func (t mcpWireStubTool) Execute(context.Context, *agent.ToolContext, json.RawMessage) agent.ToolOutput {
	return agent.ToolOutput{Content: "ok"}
}

func listBridgeToolsHTTP(t *testing.T, url, auth string) []string {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", auth)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("tools/list http error: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("tools/list unexpected status: %d", resp.StatusCode)
	}
	var payload struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	names := make([]string, 0, len(payload.Result.Tools))
	for _, item := range payload.Result.Tools {
		names = append(names, item.Name)
	}
	slices.Sort(names)
	return names
}

func TestBindTurnMCPBridgeForwardsPluginGenPlanModeAndNativeTools(t *testing.T) {
	reg := agent.NewRegistry()
	reg.RegisterTool(mcpWireStubTool{name: "read", readOnly: true})
	reg.RegisterTool(mcpWireStubTool{name: "task", readOnly: false})
	reg.RegisterTool(mcpWireStubTool{name: "submit_plan", readOnly: false})
	reg.RegisterTool(mcpWireStubTool{name: "memory_search", readOnly: true})

	ag := agent.NewKernel(&session.Store{}, reg)
	rt := &Runtime{mcpBridge: mcpbridge.NewServer(mcpbridge.ServerConfig{})}
	rt.BindMCPBridgeAgent(ag)
	t.Cleanup(rt.closeMCPBridge)

	// 1. 显式传入 PluginID + InstanceGen=1 + NativeTools=[]string{}（无原生工具，全量补齐 8 组）+ PlanMode=false。
	ep1, ok, err := rt.BindTurnMCPBridge("sess-1", "turn-1", "vendor.alpha", 1, true, false, false, []string{}, &agent.ToolContext{SessionID: "sess-1"})
	if err != nil || !ok {
		t.Fatalf("BindTurnMCPBridge turn-1 failed: ok=%v err=%v", ok, err)
	}
	tools1 := listBridgeToolsHTTP(t, ep1.URL, ep1.Headers["Authorization"])
	if !slices.Contains(tools1, "read") || !slices.Contains(tools1, "task") || !slices.Contains(tools1, "memory_search") {
		t.Fatalf("empty NativeTools slice must expose base fs/subagents tools, got %v", tools1)
	}

	// 2. 同插件同代际复用稳定路由与令牌；切换 NativeTools=["fs","subagents"] 后差集剔除 read/task。
	ep2, ok, err := rt.BindTurnMCPBridge("sess-1", "turn-2", "vendor.alpha", 1, true, false, false, []string{"fs", "subagents"}, &agent.ToolContext{SessionID: "sess-1"})
	if err != nil || !ok {
		t.Fatalf("BindTurnMCPBridge turn-2 failed: ok=%v err=%v", ok, err)
	}
	if ep2.URL != ep1.URL || ep2.Headers["Authorization"] != ep1.Headers["Authorization"] {
		t.Fatalf("same plugin+gen must reuse route & bearer token: ep1=%+v ep2=%+v", ep1, ep2)
	}
	tools2 := listBridgeToolsHTTP(t, ep2.URL, ep2.Headers["Authorization"])
	if slices.Contains(tools2, "read") || slices.Contains(tools2, "task") || !slices.Contains(tools2, "memory_search") {
		t.Fatalf("NativeTools=[fs,subagents] must exclude read/task while keeping memory_search, got %v", tools2)
	}

	// 3. InstanceGen 递增（1 -> 2）保持会话稳定路由 URL 并立即轮换 Bearer 令牌。
	ep3, ok, err := rt.BindTurnMCPBridge("sess-1", "turn-3", "vendor.alpha", 2, true, true, true, []string{"fs", "shell", "search", "monitor"}, &agent.ToolContext{SessionID: "sess-1"})
	if err != nil || !ok {
		t.Fatalf("BindTurnMCPBridge turn-3 failed: ok=%v err=%v", ok, err)
	}
	if ep3.URL != ep2.URL || ep3.Headers["Authorization"] == ep2.Headers["Authorization"] {
		t.Fatalf("incremented InstanceGen must preserve session URL and rotate bearer token: ep2=%+v ep3=%+v", ep2, ep3)
	}
	// PlanMode=true + ReadOnly=true + IsTopLevel=true 显式放行 submit_plan。
	tools3 := listBridgeToolsHTTP(t, ep3.URL, ep3.Headers["Authorization"])
	if !slices.Contains(tools3, "submit_plan") || !slices.Contains(tools3, "memory_search") || slices.Contains(tools3, "task") {
		t.Fatalf("PlanMode=true + ReadOnly=true must allow submit_plan and hide non-ro task, got %v", tools3)
	}

	// 4. PlanMode=false + ReadOnly=true 严禁暴露 submit_plan；PluginID 变化亦轮换令牌。
	ep4, ok, err := rt.BindTurnMCPBridge("sess-1", "turn-4", "vendor.beta", 1, true, true, false, []string{"fs", "shell", "search", "monitor"}, &agent.ToolContext{SessionID: "sess-1"})
	if err != nil || !ok {
		t.Fatalf("BindTurnMCPBridge turn-4 failed: ok=%v err=%v", ok, err)
	}
	if ep4.URL != ep3.URL || ep4.Headers["Authorization"] == ep3.Headers["Authorization"] {
		t.Fatalf("switching PluginID must preserve session URL and rotate bearer token: ep3=%+v ep4=%+v", ep3, ep4)
	}
	tools4 := listBridgeToolsHTTP(t, ep4.URL, ep4.Headers["Authorization"])
	if slices.Contains(tools4, "submit_plan") || !slices.Contains(tools4, "memory_search") {
		t.Fatalf("PlanMode=false + ReadOnly=true must hide submit_plan, got %v", tools4)
	}
}

func TestBindTurnMCPBridgeZeroInstanceGenFallsBackToHost(t *testing.T) {
	dir := t.TempDir()
	rt := NewWithOptions(dir, nil, func(string) bool { return true })
	t.Cleanup(func() { _ = rt.Close(context.Background()) })

	reg := agent.NewRegistry()
	reg.RegisterTool(mcpWireStubTool{name: "memory_search", readOnly: true})
	rt.BindMCPBridgeAgent(agent.NewKernel(&session.Store{}, reg))

	// rt.host 非空但插件未运行时，InstanceGen=0 安全兜底返回 0 且可正常绑定。
	ep, ok, err := rt.BindTurnMCPBridge("sess-host", "turn-1", "demo.unknown", 0, true, false, false, nil, &agent.ToolContext{SessionID: "sess-host"})
	if err != nil || !ok || ep.URL == "" {
		t.Fatalf("BindTurnMCPBridge with host fallback failed: ep=%+v ok=%v err=%v", ep, ok, err)
	}
	rt.UnbindTurnMCPBridge("sess-host", "turn-1")
}

func TestMCPBridgeOnTurnActivityHookTracksPluginAndTurn(t *testing.T) {
	var (
		gotPlugin string
		gotTurn   string
		acquired  int
		released  int
	)
	srv := mcpbridge.NewServer(mcpbridge.ServerConfig{
		OnTurnActivity: func(pluginID, turnID string) func() {
			gotPlugin, gotTurn = pluginID, turnID
			acquired++
			return func() { released++ }
		},
	})
	t.Cleanup(func() { _ = srv.Close(context.Background()) })

	reg := agent.NewRegistry()
	reg.RegisterTool(mcpWireStubTool{name: "memory_search", readOnly: true})
	srv.SetAgent(reg, nil)

	ep, ok, err := srv.BindTurn(mcpbridge.TurnBinding{
		SessionID:  "sess-act",
		TurnID:     "turn-act-1",
		PluginID:   "com.plumeai.codex",
		IsTopLevel: true,
		ToolCtx:    &agent.ToolContext{SessionID: "sess-act", TurnID: "turn-act-1"},
	})
	if err != nil || !ok {
		t.Fatalf("BindTurn failed: ok=%v err=%v", ok, err)
	}
	defer srv.UnbindTurn("sess-act", "turn-act-1")

	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"memory_search","arguments":{}}}`
	req, err := http.NewRequest(http.MethodPost, ep.URL, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", ep.Headers["Authorization"])
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("tools/call failed: %v", err)
	}
	_ = resp.Body.Close()

	if acquired != 1 || released != 1 || gotPlugin != "com.plumeai.codex" || gotTurn != "turn-act-1" {
		t.Fatalf("unexpected OnTurnActivity tracking: acq=%d rel=%d plugin=%q turn=%q", acquired, released, gotPlugin, gotTurn)
	}
}

func TestMCPBridgeCloseInstanceIsScopedByPluginAndGen(t *testing.T) {
	reg := agent.NewRegistry()
	reg.RegisterTool(mcpWireStubTool{name: "memory_search", readOnly: true})
	srv := mcpbridge.NewServer(mcpbridge.ServerConfig{Registry: reg})
	t.Cleanup(func() { _ = srv.Close(context.Background()) })

	bind := func(sid, pid string, gen uint64) mcpbridge.Endpoint {
		t.Helper()
		ep, ok, err := srv.BindTurn(mcpbridge.TurnBinding{
			SessionID:   sid,
			TurnID:      "turn-" + sid,
			PluginID:    pid,
			InstanceGen: gen,
			IsTopLevel:  true,
			ToolCtx:     &agent.ToolContext{SessionID: sid},
		})
		if err != nil || !ok {
			t.Fatalf("BindTurn(%s,%s,%d) failed: ok=%v err=%v", sid, pid, gen, ok, err)
		}
		return ep
	}

	epGen1 := bind("sess-g1", "vendor.alpha", 1)
	epGen2 := bind("sess-g2", "vendor.alpha", 2)
	epDir := bind("sess-g0", "vendor.alpha", 0)
	epOther := bind("sess-other", "vendor.beta", 1)

	if removed := srv.CloseInstance("vendor.alpha", 0); removed != 0 {
		t.Fatalf("CloseInstance with gen=0 must be no-op, removed=%d", removed)
	}
	if removed := srv.CloseInstance("vendor.alpha", 1); removed != 1 {
		t.Fatalf("CloseInstance(vendor.alpha, 1) removed=%d, want 1", removed)
	}

	// gen=1 路由返回 404，其余 gen=2、gen=0 与另一插件路由均不受影响。
	req, _ := http.NewRequest(http.MethodPost, epGen1.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", epGen1.Headers["Authorization"])
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("probe closed route: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for closed gen1 route, got %d", resp.StatusCode)
	}

	for name, ep := range map[string]mcpbridge.Endpoint{"gen2": epGen2, "dir(gen0)": epDir, "other-plugin": epOther} {
		if tools := listBridgeToolsHTTP(t, ep.URL, ep.Headers["Authorization"]); !slices.Contains(tools, "memory_search") {
			t.Fatalf("route %s must remain active after closing vendor.alpha gen1, got %v", name, tools)
		}
	}
}
