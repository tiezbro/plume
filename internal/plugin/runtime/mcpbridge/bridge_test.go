// bridge_test.go 通过真实回环 HTTP 验证 mcpbridge 的协议链路、安全校验、工具过滤、会话生命周期、并发安全与性能指标。
package mcpbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
)

type stubTool struct {
	name     string
	desc     string
	schema   map[string]any
	readOnly bool
	exec     func(ctx context.Context, tc *agent.ToolContext, input json.RawMessage) agent.ToolOutput
}

func (t *stubTool) Definition() llm.ToolDefinition {
	return llm.ToolDefinition{Name: t.name, Description: t.desc, InputSchema: t.schema}
}
func (t *stubTool) ReadOnly() bool { return t.readOnly }
func (t *stubTool) Execute(ctx context.Context, tc *agent.ToolContext, input json.RawMessage) agent.ToolOutput {
	if t.exec != nil {
		return t.exec(ctx, tc, input)
	}
	return agent.ToolOutput{Content: "ok:" + t.name}
}

type topLevelStubTool struct {
	stubTool
	topLevelOnly bool
}

func (t *topLevelStubTool) TopLevelOnly() bool { return t.topLevelOnly }

type inputAwareStubTool struct {
	stubTool
	readOnlyFor func(input json.RawMessage) bool
}

func (t *inputAwareStubTool) ReadOnlyForInput(input json.RawMessage) bool {
	return t.readOnlyFor == nil || t.readOnlyFor(input)
}

type rpcReplyEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *rpcError       `json:"error"`
}

type callResultWire struct {
	Content []map[string]any `json:"content"`
	IsError bool             `json:"isError"`
}

func newLoopbackHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			MaxIdleConns:        32,
			MaxIdleConnsPerHost: 32,
			IdleConnTimeout:     30 * time.Second,
		},
	}
}

func postJSONRPC(t *testing.T, client *http.Client, ep Endpoint, payload any) (*http.Response, []byte) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return postRaw(t, client, ep.URL, ep.Headers, raw)
}

func postRaw(t *testing.T, client *http.Client, url string, headers map[string]string, body []byte) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	data, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if readErr != nil {
		t.Fatalf("read response: %v", readErr)
	}
	return resp, data
}

func decodeRPCReply(t *testing.T, body []byte) rpcReplyEnvelope {
	t.Helper()
	var env rpcReplyEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("decode rpc reply %q: %v", string(body), err)
	}
	return env
}

func decodeCallResult(t *testing.T, body []byte) callResultWire {
	t.Helper()
	env := decodeRPCReply(t, body)
	if env.Error != nil {
		t.Fatalf("unexpected rpc error: %+v", env.Error)
	}
	var out callResultWire
	if err := json.Unmarshal(env.Result, &out); err != nil {
		t.Fatalf("decode callResult %q: %v", string(env.Result), err)
	}
	return out
}

func decodeToolList(t *testing.T, body []byte) []mcpTool {
	t.Helper()
	env := decodeRPCReply(t, body)
	if env.Error != nil {
		t.Fatalf("unexpected rpc error: %+v", env.Error)
	}
	var listRes struct {
		Tools []mcpTool `json:"tools"`
	}
	if err := json.Unmarshal(env.Result, &listRes); err != nil {
		t.Fatalf("decode tools/list %q: %v", string(env.Result), err)
	}
	return listRes.Tools
}

func TestBridgeFullProtocolAndContextPassthrough(t *testing.T) {
	reg := agent.NewRegistry()
	reg.RegisterTool(&stubTool{
		name:     "collab_inspect",
		desc:     "Read-only inspect with image",
		readOnly: true,
		exec: func(_ context.Context, tc *agent.ToolContext, _ json.RawMessage) agent.ToolOutput {
			return agent.ToolOutput{
				Content: fmt.Sprintf("session=%s call=%s input=%s", tc.SessionID, tc.CallID, string(tc.CurrentToolInput)),
				Images:  []llm.Content{{Type: "image", MediaType: "image/png", Data: "iVBORw0KGgo="}},
			}
		},
	})
	reg.RegisterTool(&stubTool{
		name:     "plugin_deploy",
		desc:     "Writable tool requiring approval",
		schema:   map[string]any{"type": "object", "properties": map[string]any{"env": map[string]any{"type": "string"}}},
		readOnly: false,
		exec: func(ctx context.Context, tc *agent.ToolContext, input json.RawMessage) agent.ToolOutput {
			ok, err := tc.Approve(ctx, agent.ApprovalRequest{ToolName: "plugin_deploy", Title: "Deploy", Detail: string(input)})
			if err != nil {
				return agent.ToolOutput{Content: err.Error(), IsError: true}
			}
			if !ok {
				return agent.ToolOutput{Content: "approval denied", Status: "denied"}
			}
			return agent.ToolOutput{Content: "deployed"}
		},
	})
	reg.RegisterTool(&stubTool{
		name:     "ask_user",
		desc:     "Ask human question",
		readOnly: true,
		exec: func(ctx context.Context, tc *agent.ToolContext, input json.RawMessage) agent.ToolOutput {
			resp, err := tc.AskHuman(ctx, workflow.HumanRequest{Kind: workflow.HumanKindQuestion, Title: "Confirm", Payload: input})
			if err != nil {
				return agent.ToolOutput{Content: err.Error(), IsError: true}
			}
			return agent.ToolOutput{Content: "human:" + string(resp.Payload)}
		},
	})

	var allowApproval atomic.Bool
	allowApproval.Store(true)
	var approvalCount, humanCount atomic.Int32

	tc := &agent.ToolContext{
		SessionID:  "sess-full",
		TurnID:     "turn-1",
		IsTopLevel: true,
		HumanRequester: func(_ context.Context, req workflow.HumanRequest) (workflow.HumanResponse, error) {
			humanCount.Add(1)
			if req.SessionID != "sess-full" || req.CallID == "" {
				return workflow.HumanResponse{}, fmt.Errorf("missing session/call id: %+v", req)
			}
			return workflow.HumanResponse{Payload: json.RawMessage(`{"choice":"A"}`)}, nil
		},
	}
	tc.SetApprover(func(_ context.Context, req agent.ApprovalRequest) (agent.ApprovalDecision, error) {
		approvalCount.Add(1)
		if req.SessionID != "sess-full" || req.CallID == "" || len(req.ToolInput) == 0 {
			return agent.DecisionDeny, fmt.Errorf("missing approval context: %+v", req)
		}
		if allowApproval.Load() {
			return agent.DecisionAllowOnce, nil
		}
		return agent.DecisionDeny, nil
	})

	srv := NewServer(ServerConfig{Registry: reg})
	t.Cleanup(func() { _ = srv.Close(context.Background()) })

	ep, ok, err := srv.BindTurn(TurnBinding{SessionID: "sess-full", TurnID: "turn-1", IsTopLevel: true, ToolCtx: tc})
	if err != nil || !ok || ep.Name != DefaultServerName || ep.ToolCount != 3 {
		t.Fatalf("BindTurn unexpected: ep=%+v ok=%v err=%v", ep, ok, err)
	}
	routeID := strings.TrimPrefix(ep.URL[strings.Index(ep.URL, "/mcp/"):], "/mcp/")
	client := newLoopbackHTTPClient()

	// initialize：校验 2024-11-05/2025-03-26 回显、未知版本回落、capabilities 与 Mcp-Session-Id 响应头
	for _, tcVer := range []struct{ reqVer, wantVer string }{
		{"2024-11-05", "2024-11-05"},
		{"2025-03-26", "2025-03-26"},
		{"2099-01-01", "2025-03-26"},
	} {
		resp, body := postJSONRPC(t, client, ep, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "initialize",
			"params": map[string]any{"protocolVersion": tcVer.reqVer},
		})
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Mcp-Session-Id") != routeID {
			t.Fatalf("initialize status=%d hdr=%q body=%s", resp.StatusCode, resp.Header.Get("Mcp-Session-Id"), body)
		}
		var initRes mcpInitializeResult
		if err := json.Unmarshal(decodeRPCReply(t, body).Result, &initRes); err != nil {
			t.Fatalf("decode initRes: %v", err)
		}
		if initRes.ProtocolVersion != tcVer.wantVer || initRes.Capabilities.Tools.ListChanged ||
			initRes.ServerInfo.Name != DefaultServerName || initRes.ServerInfo.Version != DefaultServerVersion {
			t.Fatalf("unexpected initRes: %+v", initRes)
		}
	}

	// notifications/initialized 与无 id 通知 -> 202 空体
	for _, method := range []string{"notifications/initialized", "notifications/cancelled"} {
		resp, body := postJSONRPC(t, client, ep, map[string]any{"jsonrpc": "2.0", "method": method})
		if resp.StatusCode != http.StatusAccepted || len(body) != 0 || resp.Header.Get("Mcp-Session-Id") != routeID {
			t.Fatalf("%s: status=%d hdr=%q body=%q", method, resp.StatusCode, resp.Header.Get("Mcp-Session-Id"), body)
		}
	}

	// ping -> {}
	_, body := postJSONRPC(t, client, ep, map[string]any{"jsonrpc": "2.0", "id": "p1", "method": "ping"})
	if env := decodeRPCReply(t, body); env.Error != nil || string(bytes.TrimSpace(env.Result)) != "{}" {
		t.Fatalf("unexpected ping reply: %s", body)
	}

	// tools/list：校验工具列表与空 InputSchema 自动补全
	_, body = postJSONRPC(t, client, ep, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
	tools := decodeToolList(t, body)
	if len(tools) != 3 {
		t.Fatalf("tools/list len=%d want 3", len(tools))
	}
	for _, tl := range tools {
		if tl.InputSchema["type"] != "object" {
			t.Fatalf("tool %s missing object inputSchema: %+v", tl.Name, tl.InputSchema)
		}
	}

	// tools/call 只读工具（文本 + 图片块）
	_, body = postJSONRPC(t, client, ep, map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{"name": "collab_inspect", "arguments": map[string]any{"target": "repo"}},
	})
	callRes := decodeCallResult(t, body)
	if callRes.IsError || len(callRes.Content) != 2 ||
		!strings.Contains(fmt.Sprint(callRes.Content[0]["text"]), "session=sess-full") ||
		callRes.Content[1]["type"] != "image" || callRes.Content[1]["mimeType"] != "image/png" || callRes.Content[1]["data"] != "iVBORw0KGgo=" {
		t.Fatalf("unexpected collab_inspect result: %+v", callRes)
	}

	// tools/call 可写工具（Approver 放行与拒绝均透传）
	_, body = postJSONRPC(t, client, ep, map[string]any{
		"jsonrpc": "2.0", "id": 4, "method": "tools/call",
		"params": map[string]any{"name": "plugin_deploy", "arguments": map[string]any{"env": "staging"}},
	})
	if res := decodeCallResult(t, body); res.IsError || res.Content[0]["text"] != "deployed" {
		t.Fatalf("expected deployed, got %+v", res)
	}
	allowApproval.Store(false)
	_, body = postJSONRPC(t, client, ep, map[string]any{
		"jsonrpc": "2.0", "id": 5, "method": "tools/call",
		"params": map[string]any{"name": "plugin_deploy", "arguments": map[string]any{"env": "prod"}},
	})
	if res := decodeCallResult(t, body); !res.IsError || approvalCount.Load() != 2 {
		t.Fatalf("expected denied isError=true count=2, got res=%+v count=%d", res, approvalCount.Load())
	}

	// tools/call 人工提问工具（HumanRequester 透传）
	_, body = postJSONRPC(t, client, ep, map[string]any{
		"jsonrpc": "2.0", "id": 6, "method": "tools/call",
		"params": map[string]any{"name": "ask_user", "arguments": map[string]any{"q": "ok?"}},
	})
	if res := decodeCallResult(t, body); res.IsError || humanCount.Load() != 1 || res.Content[0]["text"] != `human:{"choice":"A"}` {
		t.Fatalf("unexpected ask_user result: count=%d res=%+v", humanCount.Load(), res)
	}
}

func TestBridgeHTTPSecurityAndLimits(t *testing.T) {
	reg := agent.NewRegistry()
	reg.RegisterTool(&stubTool{name: "collab_ping", readOnly: true})

	srv := NewServer(ServerConfig{Registry: reg})
	t.Cleanup(func() { _ = srv.Close(context.Background()) })

	ep, ok, err := srv.BindTurn(TurnBinding{SessionID: "s-sec", TurnID: "t-1", IsTopLevel: true})
	if err != nil || !ok {
		t.Fatalf("BindTurn failed: ok=%v err=%v", ok, err)
	}
	client := newLoopbackHTTPClient()

	for _, hdr := range []map[string]string{{"Authorization": "Bearer wrong"}, {"Authorization": "Basic x"}, {}} {
		resp, _ := postRaw(t, client, ep.URL, hdr, []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("hdr=%v: status=%d want 401", hdr, resp.StatusCode)
		}
	}

	baseURL := ep.URL[:strings.Index(ep.URL, "/mcp/")]
	for _, badURL := range []string{baseURL + "/mcp/unknown", ep.URL + "/extra", baseURL + "/mcp/"} {
		resp, _ := postRaw(t, client, badURL, ep.Headers, []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("url=%s: status=%d want 404", badURL, resp.StatusCode)
		}
	}

	oversized := bytes.Repeat([]byte("a"), MaxRequestBodyBytes+1024)
	if resp, _ := postRaw(t, client, ep.URL, ep.Headers, oversized); resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status=%d want 413", resp.StatusCode)
	}

	for _, tcMethod := range []struct {
		method string
		want   int
	}{
		{http.MethodDelete, http.StatusNoContent},
		{http.MethodGet, http.StatusMethodNotAllowed},
	} {
		req, _ := http.NewRequest(tcMethod.method, ep.URL, nil)
		req.Header.Set("Authorization", ep.Headers["Authorization"])
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s failed: %v", tcMethod.method, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != tcMethod.want {
			t.Fatalf("%s status=%d want %d", tcMethod.method, resp.StatusCode, tcMethod.want)
		}
	}

	for _, remote := range []string{"192.0.2.10:12345", "[2001:db8::1]:9999", "invalid"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, ep.URL[strings.Index(ep.URL, "/mcp/"):], strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		req.RemoteAddr = remote
		req.Header.Set("Authorization", ep.Headers["Authorization"])
		srv.serveHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("remote=%s status=%d want 403", remote, rec.Code)
		}
	}
	if !isLoopbackRemoteAddr("127.0.0.1:4321") || !isLoopbackRemoteAddr("[::1]:4321") {
		t.Fatal("loopback IPv4/IPv6 should be allowed")
	}
}

func TestBridgeNativeToolExclusionAndFilters(t *testing.T) {
	baseTools := []string{"read", "write", "edit", "bash", "bash_output", "glob", "grep", "ls", "monitor"}
	if got := ExcludedGroupsSet(nil); len(got) != 0 {
		t.Fatalf("nil NativeTools must expose all 8 groups without compat exclusion, got %v", got)
	}
	if got := ExcludedGroupsSet([]string{}); len(got) != 0 {
		t.Fatalf("empty NativeTools must expose all 8 groups, got %v", got)
	}
	fourGroups := []string{GroupFS, GroupShell, GroupSearch, GroupMonitor}
	for _, name := range []string{"read", " WRITE ", "Edit", "bash", "BASH_OUTPUT", "glob", "grep", "ls", "Monitor"} {
		grp, ok := ToolGroup(name)
		if !ok || !ExcludedGroupsSet(fourGroups)[grp] {
			t.Fatalf("ToolGroup(%q) = (%q, %v), want in base 4 groups", name, grp, ok)
		}
	}

	reg := agent.NewRegistry()
	for _, name := range baseTools {
		reg.RegisterTool(&stubTool{name: name, readOnly: true})
	}
	reg.RegisterTool(&stubTool{name: "collab_send", readOnly: false})
	reg.RegisterPluginTool("ext.demo", &stubTool{name: "plugin_search", readOnly: true})
	reg.RegisterTool(&stubTool{name: "mcp__github__search", readOnly: true})
	reg.RegisterTool(&topLevelStubTool{stubTool: stubTool{name: "subagent_spawn", readOnly: true}, topLevelOnly: true})

	srv := NewServer(ServerConfig{})
	t.Cleanup(func() { _ = srv.Close(context.Background()) })
	srv.SetAgent(reg, func() agent.SessionToolFilter {
		return func(sessionID string, tl agent.Tool) bool {
			return !(sessionID == "s-child" && tl.Definition().Name == "plugin_search")
		}
	})

	epTop, ok, err := srv.BindTurn(TurnBinding{SessionID: "s-top", TurnID: "t1", IsTopLevel: true, NativeTools: fourGroups})
	if err != nil || !ok {
		t.Fatalf("BindTurn top failed: ok=%v err=%v", ok, err)
	}
	client := newLoopbackHTTPClient()

	_, body := postJSONRPC(t, client, epTop, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	var gotTop []string
	excl := ExcludedGroupsSet(fourGroups)
	for _, tl := range decodeToolList(t, body) {
		if grp, isGrouped := ToolGroup(tl.Name); isGrouped && excl[grp] {
			t.Fatalf("native tool leaked: %s", tl.Name)
		}
		gotTop = append(gotTop, tl.Name)
	}
	slices.Sort(gotTop)
	if !slices.Equal(gotTop, []string{"collab_send", "mcp__github__search", "plugin_search", "subagent_spawn"}) {
		t.Fatalf("top tools=%v", gotTop)
	}

	_, body = postJSONRPC(t, client, epTop, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "bash", "arguments": map[string]any{"command": "pwd"}},
	})
	if env := decodeRPCReply(t, body); env.Error == nil || env.Error.Code != rpcCodeInvalidParams {
		t.Fatalf("expected -32602 for native tool bash, got %s", body)
	}

	epChild, ok, err := srv.BindTurn(TurnBinding{SessionID: "s-child", TurnID: "t1", IsTopLevel: false, NativeTools: fourGroups})
	if err != nil || !ok {
		t.Fatalf("BindTurn child failed: ok=%v err=%v", ok, err)
	}
	_, body = postJSONRPC(t, client, epChild, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/list"})
	var gotChild []string
	for _, tl := range decodeToolList(t, body) {
		gotChild = append(gotChild, tl.Name)
	}
	slices.Sort(gotChild)
	if !slices.Equal(gotChild, []string{"collab_send", "mcp__github__search"}) {
		t.Fatalf("child tools=%v", gotChild)
	}
	_, body = postJSONRPC(t, client, epChild, map[string]any{
		"jsonrpc": "2.0", "id": 4, "method": "tools/call",
		"params": map[string]any{"name": "subagent_spawn", "arguments": map[string]any{}},
	})
	if env := decodeRPCReply(t, body); env.Error == nil || env.Error.Code != rpcCodeInvalidParams {
		t.Fatalf("expected -32602 for top-level-only tool in child session, got %s", body)
	}
}

func TestBridgeReadOnlyAndZeroToolShortCircuit(t *testing.T) {
	onlyNative := agent.NewRegistry()
	for _, name := range []string{"read", "write", "edit", "bash", "bash_output", "glob", "grep", "ls", "monitor"} {
		onlyNative.RegisterTool(&stubTool{name: name, readOnly: true})
	}
	onlyNative.RegisterTool(&stubTool{name: "custom_write", readOnly: false})
	fourGroups := []string{GroupFS, GroupShell, GroupSearch, GroupMonitor}

	idleSrv := NewServer(ServerConfig{Registry: onlyNative})
	t.Cleanup(func() { _ = idleSrv.Close(context.Background()) })
	for _, b := range []TurnBinding{
		{SessionID: "", TurnID: "t1", IsTopLevel: true, NativeTools: fourGroups},
		{SessionID: "s1", TurnID: "", IsTopLevel: true, NativeTools: fourGroups},
		{SessionID: "s1", TurnID: "t1", IsTopLevel: true, ReadOnly: true, NativeTools: fourGroups},
	} {
		if ep, ok, err := idleSrv.BindTurn(b); err != nil || ok || ep.URL != "" {
			t.Fatalf("binding=%+v expected (empty, false, nil), got (%+v, %v, %v)", b, ep, ok, err)
		}
	}
	idleSrv.mu.RLock()
	started := idleSrv.listener != nil
	idleSrv.mu.RUnlock()
	if started {
		t.Fatal("server must not start HTTP listener when allowed tool count is 0")
	}

	reg := agent.NewRegistry()
	reg.RegisterTool(&stubTool{name: "custom_read", readOnly: true})
	reg.RegisterTool(&stubTool{name: "custom_write", readOnly: false})
	reg.RegisterTool(&inputAwareStubTool{
		stubTool:    stubTool{name: "smart_op", readOnly: true},
		readOnlyFor: func(in json.RawMessage) bool { return !strings.Contains(string(in), `"mutate"`) },
	})

	srv := NewServer(ServerConfig{Registry: reg})
	t.Cleanup(func() { _ = srv.Close(context.Background()) })
	ep, ok, err := srv.BindTurn(TurnBinding{SessionID: "s-ro", TurnID: "t-ro", IsTopLevel: true, ReadOnly: true})
	if err != nil || !ok {
		t.Fatalf("BindTurn readonly failed: ok=%v err=%v", ok, err)
	}
	client := newLoopbackHTTPClient()

	_, body := postJSONRPC(t, client, ep, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	for _, tl := range decodeToolList(t, body) {
		if tl.Name == "custom_write" {
			t.Fatal("custom_write must not appear in ReadOnly tools/list")
		}
	}

	_, body = postJSONRPC(t, client, ep, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "custom_write", "arguments": map[string]any{}},
	})
	if env := decodeRPCReply(t, body); env.Error == nil || env.Error.Code != rpcCodeInvalidParams {
		t.Fatalf("expected -32602 for custom_write in ReadOnly turn, got %s", body)
	}

	_, body = postJSONRPC(t, client, ep, map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{"name": "smart_op", "arguments": map[string]any{"action": "query"}},
	})
	if decodeCallResult(t, body).IsError {
		t.Fatalf("expected smart_op query allowed, got %s", body)
	}
	_, body = postJSONRPC(t, client, ep, map[string]any{
		"jsonrpc": "2.0", "id": 4, "method": "tools/call",
		"params": map[string]any{"name": "smart_op", "arguments": map[string]any{"action": "mutate"}},
	})
	if !decodeCallResult(t, body).IsError {
		t.Fatalf("expected smart_op mutate denied with isError=true, got %s", body)
	}

	ep2, ok, err := srv.BindTurn(TurnBinding{
		SessionID: "s-ro", TurnID: "t-eff-ro", IsTopLevel: true,
		ToolCtx: &agent.ToolContext{EffectiveReadOnly: true},
	})
	if err != nil || !ok {
		t.Fatalf("BindTurn eff-ro failed: ok=%v err=%v", ok, err)
	}
	_, body = postJSONRPC(t, client, ep2, map[string]any{
		"jsonrpc": "2.0", "id": 5, "method": "tools/call",
		"params": map[string]any{"name": "custom_write", "arguments": map[string]any{}},
	})
	if !decodeCallResult(t, body).IsError {
		t.Fatalf("expected EffectiveReadOnly to deny custom_write with isError=true, got %s", body)
	}
}

func TestBridgeSessionRouteReuseIdleFailClosedAndDelete(t *testing.T) {
	reg := agent.NewRegistry()
	reg.RegisterTool(&stubTool{name: "collab_echo", readOnly: true})

	srv := NewServer(ServerConfig{Registry: reg})
	t.Cleanup(func() { _ = srv.Close(context.Background()) })
	client := newLoopbackHTTPClient()

	ep1, ok, err := srv.BindTurn(TurnBinding{SessionID: "s-reuse", TurnID: "turn-1", IsTopLevel: true})
	if err != nil || !ok {
		t.Fatalf("BindTurn turn-1 failed: ok=%v err=%v", ok, err)
	}
	ep2, ok, err := srv.BindTurn(TurnBinding{SessionID: "s-reuse", TurnID: "turn-2", IsTopLevel: true})
	if err != nil || !ok || ep1.URL != ep2.URL || ep1.Headers["Authorization"] != ep2.Headers["Authorization"] {
		t.Fatalf("same session must reuse URL and token: ep1=%+v ep2=%+v err=%v", ep1, ep2, err)
	}

	// 旧回合延迟 UnbindTurn 不能清掉 turn-2
	srv.UnbindTurn("s-reuse", "turn-1")
	_, body := postJSONRPC(t, client, ep2, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "collab_echo", "arguments": map[string]any{}},
	})
	if decodeCallResult(t, body).IsError {
		t.Fatalf("stale UnbindTurn broke turn-2: %s", body)
	}

	// 正常 UnbindTurn 后空闲期：tools/list 返回空列表，tools/call fail-closed 返回 -32000
	srv.UnbindTurn("s-reuse", "turn-2")
	_, body = postJSONRPC(t, client, ep2, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
	if string(bytes.TrimSpace(decodeRPCReply(t, body).Result)) != `{"tools":[]}` {
		t.Fatalf("expected empty tools list in idle state, got %s", body)
	}
	_, body = postJSONRPC(t, client, ep2, map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{"name": "collab_echo", "arguments": map[string]any{}},
	})
	if env := decodeRPCReply(t, body); env.Error == nil || env.Error.Code != rpcCodeNoActiveTurn || env.Error.Message != "no active turn for session" {
		t.Fatalf("expected fail-closed -32000 error in idle state, got %s", body)
	}

	srv.DeleteSession("s-reuse")
	if resp, _ := postJSONRPC(t, client, ep2, map[string]any{"jsonrpc": "2.0", "id": 4, "method": "ping"}); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 after DeleteSession, got %d", resp.StatusCode)
	}
}

func TestBridgeConcurrentEightSessions(t *testing.T) {
	reg := agent.NewRegistry()
	reg.RegisterTool(&stubTool{
		name:     "collab_tag",
		readOnly: true,
		exec: func(_ context.Context, tc *agent.ToolContext, input json.RawMessage) agent.ToolOutput {
			return agent.ToolOutput{Content: fmt.Sprintf("%s|%s|%s", tc.SessionID, tc.CallID, string(input))}
		},
	})

	srv := NewServer(ServerConfig{Registry: reg})
	t.Cleanup(func() { _ = srv.Close(context.Background()) })

	const sessions, callsPerSession = 8, 10
	var wg sync.WaitGroup
	errCh := make(chan error, sessions)
	for i := range sessions {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			client := newLoopbackHTTPClient()
			sid, tid := fmt.Sprintf("sess-conc-%d", idx), fmt.Sprintf("turn-%d", idx)
			ep, ok, err := srv.BindTurn(TurnBinding{
				SessionID: sid, TurnID: tid, IsTopLevel: true,
				ToolCtx: &agent.ToolContext{SessionID: sid, TurnID: tid},
			})
			if err != nil || !ok {
				errCh <- fmt.Errorf("%s BindTurn: ok=%v err=%v", sid, ok, err)
				return
			}
			defer srv.DeleteSession(sid)
			defer srv.UnbindTurn(sid, tid)

			seenCalls := make(map[string]bool, callsPerSession)
			for j := range callsPerSession {
				payload, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0", "id": j + 1, "method": "tools/call",
					"params": map[string]any{"name": "collab_tag", "arguments": map[string]any{"n": j}},
				})
				req, _ := http.NewRequest(http.MethodPost, ep.URL, bytes.NewReader(payload))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", ep.Headers["Authorization"])
				resp, err := client.Do(req)
				if err != nil {
					errCh <- fmt.Errorf("%s call %d: %w", sid, j, err)
					return
				}
				raw, readErr := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				var env rpcReplyEnvelope
				var res callResultWire
				if readErr != nil || resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &env) != nil || env.Error != nil || json.Unmarshal(env.Result, &res) != nil || len(res.Content) == 0 {
					errCh <- fmt.Errorf("%s call %d failed: status=%d body=%s err=%v", sid, j, resp.StatusCode, raw, readErr)
					return
				}
				parts := strings.Split(fmt.Sprint(res.Content[0]["text"]), "|")
				if len(parts) != 3 || parts[0] != sid || seenCalls[parts[1]] {
					errCh <- fmt.Errorf("%s call %d unexpected output: %q", sid, j, res.Content[0]["text"])
					return
				}
				seenCalls[parts[1]] = true
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}

func TestBridgePerformanceProbes(t *testing.T) {
	reg := agent.NewRegistry()
	reg.RegisterTool(&stubTool{
		name:     "collab_noop",
		readOnly: true,
		exec: func(_ context.Context, _ *agent.ToolContext, _ json.RawMessage) agent.ToolOutput {
			return agent.ToolOutput{Content: "ok"}
		},
	})

	srv := NewServer(ServerConfig{Registry: reg})
	ep, ok, err := srv.BindTurn(TurnBinding{
		SessionID: "s-perf", TurnID: "t-perf", IsTopLevel: true,
		ToolCtx: &agent.ToolContext{SessionID: "s-perf", TurnID: "t-perf"},
	})
	if err != nil || !ok {
		t.Fatalf("BindTurn perf failed: ok=%v err=%v", ok, err)
	}
	client := newLoopbackHTTPClient()

	postJSONRPC(t, client, ep, map[string]any{"jsonrpc": "2.0", "id": 0, "method": "initialize"})
	postJSONRPC(t, client, ep, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})

	const samples = 100
	listDur := make([]time.Duration, samples)
	listPayload := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	for i := range samples {
		start := time.Now()
		resp, _ := postRaw(t, client, ep.URL, ep.Headers, listPayload)
		listDur[i] = time.Since(start)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("tools/list[%d] status=%d", i, resp.StatusCode)
		}
	}

	callDur := make([]time.Duration, samples)
	callPayload := []byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"collab_noop","arguments":{}}}`)
	for i := range samples {
		start := time.Now()
		resp, _ := postRaw(t, client, ep.URL, ep.Headers, callPayload)
		callDur[i] = time.Since(start)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("tools/call[%d] status=%d", i, resp.StatusCode)
		}
	}

	closeStart := time.Now()
	if err := srv.Close(context.Background()); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	closeDur := time.Since(closeStart)
	if err := srv.Close(context.Background()); err != nil {
		t.Fatalf("second Close must be idempotent: %v", err)
	}

	listP95, callP95 := percentileDuration(listDur, 95), percentileDuration(callDur, 95)
	t.Logf("perf probes: tools/list P95=%v (max=%v), tools/call P95=%v (max=%v), Close=%v",
		listP95, slices.Max(listDur), callP95, slices.Max(callDur), closeDur)

	if listP95 >= 3*time.Millisecond {
		t.Fatalf("tools/list P95=%v exceeded 3ms threshold", listP95)
	}
	if callP95 >= 5*time.Millisecond {
		t.Fatalf("tools/call P95=%v exceeded 5ms threshold", callP95)
	}
	if closeDur >= 200*time.Millisecond {
		t.Fatalf("Close()=%v exceeded 200ms threshold", closeDur)
	}
}

func percentileDuration(samples []time.Duration, p int) time.Duration {
	cp := slices.Clone(samples)
	slices.Sort(cp)
	idx := (len(cp)*p + 99) / 100
	if idx <= 0 {
		idx = 1
	}
	if idx > len(cp) {
		idx = len(cp)
	}
	return cp[idx-1]
}

func TestBridgeReviewRegressionsCancelHooksAndInputAwareReadOnly(t *testing.T) {
	reg := agent.NewRegistry()
	var beforeCount, afterCount atomic.Int32
	reg.RegisterHook(agent.Hook{
		Name: "test.audit",
		BeforeTool: func(_ context.Context, _ *agent.ToolContext, call llm.Content) *agent.ToolOutput {
			beforeCount.Add(1)
			if strings.Contains(string(call.Input), `"block_me"`) {
				return &agent.ToolOutput{Content: "blocked by hook", IsError: true, Status: "denied"}
			}
			return nil
		},
		AfterTool: func(_ context.Context, _ *agent.ToolContext, _ llm.Content, out agent.ToolOutput) agent.ToolOutput {
			afterCount.Add(1)
			out.Content += "|after"
			return out
		},
	})
	started := make(chan struct{})
	cancelled := make(chan struct{})
	reg.RegisterTool(&stubTool{
		name:     "slow_tool",
		readOnly: true,
		exec: func(ctx context.Context, _ *agent.ToolContext, _ json.RawMessage) agent.ToolOutput {
			close(started)
			<-ctx.Done()
			close(cancelled)
			return agent.ToolOutput{Content: "cancelled", IsError: true, Status: "stopped"}
		},
	})
	reg.RegisterTool(&stubTool{
		name:     "strict_schema_tool",
		readOnly: true,
		schema: map[string]any{
			"type":       "object",
			"required":   []string{"query"},
			"properties": map[string]any{"query": map[string]any{"type": "string"}},
		},
		exec: func(_ context.Context, _ *agent.ToolContext, in json.RawMessage) agent.ToolOutput {
			return agent.ToolOutput{Content: "schema-ok:" + string(in)}
		},
	})
	// 模拟 mcp_call：ReadOnly() 返回 false，但实现 InputAwareReadOnlyTool 按入参精确放行只读调用。
	reg.RegisterTool(&inputAwareStubTool{
		stubTool: stubTool{name: "mcp_call_sim", readOnly: false},
		readOnlyFor: func(in json.RawMessage) bool {
			return strings.Contains(string(in), `"ro_target"`)
		},
	})
	reg.RegisterTool(&stubTool{name: "plain_write", readOnly: false})

	ag := agent.NewKernel(nil, reg)
	srv := NewServer(ServerConfig{})
	t.Cleanup(func() { _ = srv.Close(context.Background()) })
	srv.SetAgent(reg, func() agent.SessionToolFilter {
		return func(_ string, tl agent.Tool) bool {
			return tl.Definition().Name != "hidden_by_filter"
		}
	})
	srv.SetExecutor(ag.ExecuteExternalTool)
	// SetRegistry 绝不能清空已绑定的 filterFn 与 execFn（修复 #2）。
	srv.SetRegistry(reg)

	client := newLoopbackHTTPClient()

	// 1. 只读模式下 InputAwareReadOnlyTool（即使 ReadOnly()==false）在清单可见，按入参放行只读、拦截写操作（修复 #3）。
	epRO, ok, err := srv.BindTurn(TurnBinding{
		SessionID: "s-rev", TurnID: "t-ro", IsTopLevel: true, ReadOnly: true,
		ToolCtx: ag.NewExternalToolContext(context.Background(), agent.TurnRequest{SessionID: "s-rev", TurnID: "t-ro"}, true, true),
	})
	if err != nil || !ok {
		t.Fatalf("BindTurn ro failed: ok=%v err=%v", ok, err)
	}
	_, body := postJSONRPC(t, client, epRO, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	var roNames []string
	for _, tl := range decodeToolList(t, body) {
		roNames = append(roNames, tl.Name)
	}
	if !slices.Contains(roNames, "mcp_call_sim") || slices.Contains(roNames, "plain_write") {
		t.Fatalf("unexpected readonly tools/list: %v", roNames)
	}
	_, body = postJSONRPC(t, client, epRO, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "mcp_call_sim", "arguments": map[string]any{"tool": "ro_target"}},
	})
	if res := decodeCallResult(t, body); res.IsError || res.Content[0]["text"] != "ok:mcp_call_sim|after" {
		t.Fatalf("expected ro_target allowed with AfterTool hook, got %+v", res)
	}
	_, body = postJSONRPC(t, client, epRO, map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{"name": "mcp_call_sim", "arguments": map[string]any{"tool": "write_target"}},
	})
	if res := decodeCallResult(t, body); !res.IsError {
		t.Fatalf("expected write_target denied in read-only mode, got %+v", res)
	}

	// 2. EffectiveReadOnly=true（即使 TurnBinding.ReadOnly=false）在 tools/list 中也必须隐藏 plain_write（修复 #3）。
	epEffRO, ok, err := srv.BindTurn(TurnBinding{
		SessionID: "s-eff", TurnID: "t-eff", IsTopLevel: true, ReadOnly: false,
		ToolCtx: ag.NewExternalToolContext(context.Background(), agent.TurnRequest{SessionID: "s-eff", TurnID: "t-eff"}, true, true),
	})
	if err != nil || !ok {
		t.Fatalf("BindTurn eff-ro failed: ok=%v err=%v", ok, err)
	}
	_, body = postJSONRPC(t, client, epEffRO, map[string]any{"jsonrpc": "2.0", "id": 4, "method": "tools/list"})
	for _, tl := range decodeToolList(t, body) {
		if tl.Name == "plain_write" {
			t.Fatal("plain_write must be hidden in tools/list when ToolCtx.EffectiveReadOnly is true")
		}
	}

	// 3. ToolExecutor 必须执行 BeforeTool 拦截与 JSON Schema 必填参数校验（修复 B3c）。
	_, body = postJSONRPC(t, client, epRO, map[string]any{
		"jsonrpc": "2.0", "id": 5, "method": "tools/call",
		"params": map[string]any{"name": "strict_schema_tool", "arguments": map[string]any{}},
	})
	if res := decodeCallResult(t, body); !res.IsError || !strings.Contains(fmt.Sprint(res.Content[0]["text"]), "Invalid arguments") {
		t.Fatalf("expected JSON Schema rejection via ExecuteExternalTool, got %+v", res)
	}
	_, body = postJSONRPC(t, client, epRO, map[string]any{
		"jsonrpc": "2.0", "id": 6, "method": "tools/call",
		"params": map[string]any{"name": "strict_schema_tool", "arguments": map[string]any{"query": "block_me"}},
	})
	if res := decodeCallResult(t, body); !res.IsError || fmt.Sprint(res.Content[0]["text"]) != "blocked by hook" {
		t.Fatalf("expected BeforeTool block override, got %+v", res)
	}
	if beforeCount.Load() == 0 || afterCount.Load() == 0 {
		t.Fatalf("expected BeforeTool/AfterTool hooks to run, before=%d after=%d", beforeCount.Load(), afterCount.Load())
	}

	// 4. UnbindTurn 必须立刻取消在途阻塞工具执行（修复 B3c）。
	callDone := make(chan callResultWire, 1)
	go func() {
		_, respBody := postJSONRPC(t, client, epRO, map[string]any{
			"jsonrpc": "2.0", "id": 7, "method": "tools/call",
			"params": map[string]any{"name": "slow_tool", "arguments": map[string]any{}},
		})
		callDone <- decodeCallResult(t, respBody)
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for slow_tool to start")
	}
	srv.UnbindTurn("s-rev", "t-ro")
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("UnbindTurn failed to cancel in-flight MCP tool execution")
	}
	select {
	case res := <-callDone:
		if !res.IsError {
			t.Fatalf("expected cancelled tool call to return isError=true, got %+v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for cancelled slow_tool HTTP response")
	}
}

func TestBridgeToolsListReadOnlyHintAnnotations(t *testing.T) {
	reg := agent.NewRegistry()
	reg.RegisterTool(&stubTool{name: "collab_read", desc: "Read only tool", readOnly: true})
	reg.RegisterTool(&stubTool{name: "custom_write", desc: "Write tool", readOnly: false})
	reg.RegisterTool(&stubTool{name: "submit_plan", desc: "Submit plan", readOnly: false})
	reg.RegisterTool(&inputAwareStubTool{
		stubTool:    stubTool{name: "mcp_call", desc: "Input aware bridge tool", readOnly: false},
		readOnlyFor: func(in json.RawMessage) bool { return strings.Contains(string(in), `"ro":true`) },
	})

	srv := NewServer(ServerConfig{Registry: reg})
	t.Cleanup(func() { _ = srv.Close(context.Background()) })
	client := newLoopbackHTTPClient()

	decodeRawTools := func(t *testing.T, body []byte) map[string]map[string]any {
		t.Helper()
		env := decodeRPCReply(t, body)
		if env.Error != nil {
			t.Fatalf("unexpected rpc error: %+v", env.Error)
		}
		var res struct {
			Tools []map[string]any `json:"tools"`
		}
		if err := json.Unmarshal(env.Result, &res); err != nil {
			t.Fatalf("unmarshal tools/list raw result: %v", err)
		}
		byName := make(map[string]map[string]any, len(res.Tools))
		for _, item := range res.Tools {
			name, _ := item["name"].(string)
			byName[name] = item
		}
		return byName
	}

	assertReadOnlyHint := func(t *testing.T, tools map[string]map[string]any, name string, wantHint bool) {
		t.Helper()
		raw, ok := tools[name]
		if !ok {
			t.Fatalf("expected tool %q in tools/list, got keys=%v", name, tools)
		}
		ann, hasAnn := raw["annotations"].(map[string]any)
		if wantHint {
			if !hasAnn || ann["readOnlyHint"] != true {
				t.Fatalf("tool %q expected annotations.readOnlyHint=true, got %#v", name, raw["annotations"])
			}
			return
		}
		if hasAnn {
			if v, ok := ann["readOnlyHint"].(bool); ok && v {
				t.Fatalf("tool %q must NOT falsely set readOnlyHint=true, got %#v", name, raw["annotations"])
			}
		}
	}

	// 1. 普通顶层回合（非 Plan 模式）：仅只读工具带 readOnlyHint=true；写工具、非 Plan 的 submit_plan 与静态非只读 mcp_call 绝不伪标。
	epNormal, ok, err := srv.BindTurn(TurnBinding{
		SessionID: "s-ann", TurnID: "t-normal", IsTopLevel: true, ReadOnly: false, PlanMode: false,
	})
	if err != nil || !ok {
		t.Fatalf("BindTurn normal failed: ok=%v err=%v", ok, err)
	}
	_, body := postJSONRPC(t, client, epNormal, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	normalTools := decodeRawTools(t, body)
	assertReadOnlyHint(t, normalTools, "collab_read", true)
	assertReadOnlyHint(t, normalTools, "custom_write", false)
	assertReadOnlyHint(t, normalTools, "submit_plan", false)
	assertReadOnlyHint(t, normalTools, "mcp_call", false)

	// 2. 顶层 Plan 只读回合：只读工具与顶层放行的 submit_plan 均标注 readOnlyHint=true；写工具被过滤；mcp_call 仍不伪标 true。
	epPlan, ok, err := srv.BindTurn(TurnBinding{
		SessionID: "s-ann", TurnID: "t-plan", IsTopLevel: true, ReadOnly: true, PlanMode: true,
	})
	if err != nil || !ok {
		t.Fatalf("BindTurn plan failed: ok=%v err=%v", ok, err)
	}
	_, body = postJSONRPC(t, client, epPlan, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
	planTools := decodeRawTools(t, body)
	assertReadOnlyHint(t, planTools, "collab_read", true)
	assertReadOnlyHint(t, planTools, "submit_plan", true)
	assertReadOnlyHint(t, planTools, "mcp_call", false)
	if _, hasWrite := planTools["custom_write"]; hasWrite {
		t.Fatal("custom_write must not appear in read-only Plan mode tools/list")
	}

	// 3. 子会话即使标记 PlanMode：submit_plan 被作用域过滤不可见，只读工具仍带 readOnlyHint=true。
	epChild, ok, err := srv.BindTurn(TurnBinding{
		SessionID: "s-ann-child", TurnID: "t-child", IsTopLevel: false, ReadOnly: true, PlanMode: true,
	})
	if err != nil || !ok {
		t.Fatalf("BindTurn child failed: ok=%v err=%v", ok, err)
	}
	_, body = postJSONRPC(t, client, epChild, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/list"})
	childTools := decodeRawTools(t, body)
	assertReadOnlyHint(t, childTools, "collab_read", true)
	if _, hasSubmit := childTools["submit_plan"]; hasSubmit {
		t.Fatal("submit_plan must not appear in subsession tools/list")
	}
}
