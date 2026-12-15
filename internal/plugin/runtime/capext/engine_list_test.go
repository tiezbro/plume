// engine_list_test.go 验证 capext 的只读脱敏能力 CapEngineList ("engine.list") 权限鉴权、
// 零子进程副作用、密钥与本地私有路径脱敏，以及带脱敏 turnId / rootSessionID 的全链路审计日志。
package capext

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent"
	"plume/internal/core/session"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capimpl"
	"plume/internal/plugin/runtime/extproviders"
)

type engineListStubInvoker struct {
	listCalls atomic.Int32
	models    map[string][]pluginapi.EngineModel
	errByPID  map[string]error
}

func (s *engineListStubInvoker) ListEngineModels(_ context.Context, pluginID string, _ pluginapi.EngineModelsRequest) (pluginapi.EngineModelsResponse, error) {
	s.listCalls.Add(1)
	if err := s.errByPID[pluginID]; err != nil {
		return pluginapi.EngineModelsResponse{}, err
	}
	return pluginapi.EngineModelsResponse{Models: s.models[pluginID]}, nil
}
func (s *engineListStubInvoker) StartEngineTurn(context.Context, string, pluginapi.EngineTurnRequest, func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
	return pluginapi.EngineTurnResult{}, nil
}
func (s *engineListStubInvoker) SteerEngineTurn(context.Context, string, pluginapi.EngineTurnSteerRequest) (pluginapi.EngineTurnSteerResponse, error) {
	return pluginapi.EngineTurnSteerResponse{}, nil
}
func (s *engineListStubInvoker) CancelEngineTurn(string, pluginapi.EngineTurnCancelBody) error {
	return nil
}

func TestEngineListCapabilityAuthSanitizationAndZeroSubprocessSpawn(t *testing.T) {
	inv := &engineListStubInvoker{
		models: map[string][]pluginapi.EngineModel{
			"com.vendor.codex": {{
				EngineID: "codex", ModelID: "gpt-5-codex",
				Name:             "GPT-5 Codex Bearer sk-ant-api03-secretvalue1234567890",
				ContextWindow:    200000,
				MaxOutputTokens:  16384,
				SupportsThinking: true,
				SupportsTools:    true,
			}},
		},
		errByPID: map[string]error{
			"com.vendor.broken": errors.New(`auth failed reading /Users/alice/.codex/auth.json with api_key=sk-proj-supersecretkey1234567890 and C:\Users\alice\token.json`),
		},
	}

	ar := extproviders.NewAgentRegistry(extproviders.AgentRegistryConfig{Invoker: inv})
	_, _ = ar.SyncPlugin("com.vendor.codex", extproviders.EnginePluginMeta{Version: "1.0.0"}, []pluginapi.EngineDecl{{
		ID:           "codex",
		DisplayName:  "Codex CLI",
		Description:  "Uses ~/.codex/config.toml with token=ghp_1234567890abcdefghij1234567890",
		Icon:         "terminal",
		ModelMode:    pluginapi.EngineModelModeOwnModels,
		Capabilities: pluginapi.EngineCapabilities{Compact: true, Steer: true, ApprovalGranularity: pluginapi.EngineApprovalTurnOnly},
		NativeTools:  []string{"fs", "shell"},
	}})
	_, _ = ar.SyncPlugin("com.vendor.broken", extproviders.EnginePluginMeta{Version: "1.0.0"}, []pluginapi.EngineDecl{{
		ID:          "broken",
		DisplayName: "Broken CLI",
		Description: "Failing engine",
	}})
	_, _ = ar.SyncPlugin("com.vendor.lazy", extproviders.EnginePluginMeta{Version: "1.0.0"}, []pluginapi.EngineDecl{{
		ID:          "lazy",
		DisplayName: "Lazy CLI",
	}})

	// 预热 codex 与触发 broken 错误；故意不预热 lazy，以验证 engine.list 绝不拉起 lazy 子进程。
	_ = ar.ModelsForAgent(extproviders.AgentID("com.vendor.codex", "codex"))
	_, _ = ar.RefreshAgent(context.Background(), extproviders.AgentID("com.vendor.broken", "broken"), "")
	callsBeforeList := inv.listCalls.Load()

	r := capimpl.New(capimpl.Config{})
	RegisterAll(r, Deps{Agents: ar})

	ctx := context.Background()

	// 1. 权限鉴权：未获授 engine.list、缺失/非法 pluginId、非法 action 均必须拒绝。
	noGrantCaller := capgate.CallerIdentity{
		PluginID:     "com.example.observer",
		Capabilities: []pluginapi.CapabilityGrant{{Name: pluginapi.CapSessionsRead}},
	}
	_, err := r.Invoke(ctx, capgate.Request{Caller: noGrantCaller, Capability: CapEngineList, Action: "list"})
	assertSessErrCode(t, err, pluginapi.CodePermissionDenied)

	badIDCaller := capgate.CallerIdentity{
		PluginID:     "../evil",
		Capabilities: []pluginapi.CapabilityGrant{{Name: CapEngineList}},
	}
	_, err = r.Invoke(ctx, capgate.Request{Caller: badIDCaller, Capability: CapEngineList, Action: "list"})
	assertSessErrCode(t, err, pluginapi.CodePermissionDenied)

	validCaller := capgate.CallerIdentity{
		PluginID:     "com.example.observer",
		Capabilities: []pluginapi.CapabilityGrant{{Name: CapEngineList}},
	}
	_, err = r.Invoke(ctx, capgate.Request{Caller: validCaller, Capability: CapEngineList, Action: "delete"})
	assertSessErrCode(t, err, pluginapi.CodeInvalidArgument)

	// 未配置 Agents 时返回 CodeUnsupported。
	unwired := capimpl.New(capimpl.Config{})
	RegisterAll(unwired, Deps{})
	_, err = unwired.Invoke(ctx, capgate.Request{Caller: validCaller, Capability: CapEngineList, Action: "list"})
	assertSessErrCode(t, err, pluginapi.CodeUnsupported)

	// 2. 正常调用：返回只读脱敏清单，且严禁拉起未加载插件子进程。
	raw, err := r.Invoke(ctx, capgate.Request{Caller: validCaller, Capability: CapEngineList, Action: "list"})
	if err != nil {
		t.Fatalf("engine.list failed: %v", err)
	}
	if inv.listCalls.Load() != callsBeforeList {
		t.Fatalf("engine.list must not spawn plugin subprocesses: before=%d after=%d", callsBeforeList, inv.listCalls.Load())
	}

	rawStr := string(raw)
	for _, forbidden := range []string{
		"sk-ant-api03", "sk-proj-supersecretkey", "ghp_1234567890",
		"/Users/alice", `C:\Users\alice`, "~/.codex/config.toml",
	} {
		if strings.Contains(rawStr, forbidden) {
			t.Fatalf("engine.list leaked sensitive string %q in payload: %s", forbidden, rawStr)
		}
	}

	var resp struct {
		Agents []EngineListItem `json:"agents"`
		Total  int              `json:"total"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal engine.list resp: %v", err)
	}
	if resp.Total != 4 || len(resp.Agents) != 4 {
		t.Fatalf("expected 4 agents (builtin + 3 external), got total=%d len=%d", resp.Total, len(resp.Agents))
	}
	if resp.Agents[0].ID != extproviders.DefaultHarnessID || !resp.Agents[0].Builtin || resp.Agents[0].ModelMode != pluginapi.EngineModelModeHostModels {
		t.Fatalf("first agent must be builtin default harness, got %+v", resp.Agents[0])
	}

	byID := make(map[string]EngineListItem, len(resp.Agents))
	for _, a := range resp.Agents {
		byID[a.ID] = a
	}
	codex := byID[extproviders.AgentID("com.vendor.codex", "codex")]
	if codex.Icon != "terminal" || !codex.Capabilities.Compact || !codex.Capabilities.Steer ||
		codex.Capabilities.ApprovalGranularity != pluginapi.EngineApprovalTurnOnly ||
		codex.ModelCount != 1 || len(codex.Models) != 1 || codex.Models[0].ModelID != "gpt-5-codex" {
		t.Fatalf("unexpected codex engine.list entry: %+v", codex)
	}
	if !strings.Contains(codex.Description, "[path]") || !strings.Contains(codex.Description, "[secret]") {
		t.Fatalf("expected redacted path & secret in description, got %q", codex.Description)
	}
	if !strings.Contains(codex.Models[0].Name, "[secret]") {
		t.Fatalf("expected redacted secret in model name, got %q", codex.Models[0].Name)
	}
	broken := byID[extproviders.AgentID("com.vendor.broken", "broken")]
	if broken.Status != string(extproviders.AgentStatusError) ||
		!strings.Contains(broken.ErrorSummary, "[path]") || !strings.Contains(broken.ErrorSummary, "[secret]") {
		t.Fatalf("expected redacted error summary on broken agent, got %+v", broken)
	}

	// 3. includeModels=false 与 agentId 过滤。
	filteredRaw, err := r.Invoke(ctx, capgate.Request{
		Caller: validCaller, Capability: CapEngineList, Action: "",
		Payload: json.RawMessage(`{"includeModels":false,"agentId":"` + codex.ID + `"}`),
	})
	if err != nil {
		t.Fatalf("filtered engine.list failed: %v", err)
	}
	var filtered struct {
		Agents []EngineListItem `json:"agents"`
		Total  int              `json:"total"`
	}
	if err := json.Unmarshal(filteredRaw, &filtered); err != nil || filtered.Total != 1 || len(filtered.Agents[0].Models) != 0 || filtered.Agents[0].ModelCount != 1 {
		t.Fatalf("unexpected filtered response: %s err=%v", string(filteredRaw), err)
	}
}

func TestCapextAuditLoggingRedactsSecretsAndResolvesTurnAndRootSessionID(t *testing.T) {
	ctx := context.Background()
	store, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("session.Open: %v", err)
	}
	defer store.Close()

	rootSess, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "Root"})
	if err != nil {
		t.Fatalf("create root session: %v", err)
	}
	childSess, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "Child", ParentID: rootSess.ID, Owner: "plume.subagents"})
	if err != nil {
		t.Fatalf("create child session: %v", err)
	}

	var entries []AuditEntry
	ar := extproviders.NewAgentRegistry(extproviders.AgentRegistryConfig{})
	r := capimpl.New(capimpl.Config{})
	RegisterAll(r, Deps{
		Store:    store,
		Agents:   ar,
		AuditLog: func(e AuditEntry) { entries = append(entries, e) },
	})

	// 绑定活跃 ToolContext，验证审计日志准确提取 turnId 并向上归约 rootSessionID。
	r.BindCall("call-99", "com.example.audit", "", 0, &agent.ToolContext{
		SessionID: childSess.ID,
		TurnID:    "turn-secret-Bearer sk-proj-1234567890abcdefghij",
	})
	defer r.UnbindCall("call-99")

	caller := capgate.CallerIdentity{
		PluginID:     "com.example.audit",
		Capabilities: []pluginapi.CapabilityGrant{{Name: CapEngineList}},
	}
	// 即使请求载荷中夹带明文敏感字段，审计日志绝不记录明文载荷。
	_, err = r.Invoke(ctx, capgate.Request{
		Caller:     caller,
		Capability: CapEngineList,
		Action:     "list",
		CallID:     "call-99",
		SessionID:  childSess.ID,
		Payload:    json.RawMessage(`{"includeModels":true}`),
	})
	if err != nil {
		t.Fatalf("audited engine.list failed: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 audit entry, got %d", len(entries))
	}
	got := entries[0]
	if !got.OK || got.Capability != string(CapEngineList) || got.RootSessionID != rootSess.ID || got.SessionID != childSess.ID {
		t.Fatalf("unexpected audit entry: %+v (want root=%q)", got, rootSess.ID)
	}
	if strings.Contains(got.TurnID, "sk-proj-1234567890abcdefghij") || !strings.Contains(got.TurnID, "[secret]") {
		t.Fatalf("turnId must be redacted in audit entry, got %q", got.TurnID)
	}
	line := FormatAuditEntry(got)
	if !strings.Contains(line, "rootSessionId="+rootSess.ID) || strings.Contains(line, "sk-proj-1234567890abcdefghij") {
		t.Fatalf("unexpected formatted audit line: %q", line)
	}

	// 验证 MapErr 对底层报错中的明文密钥执行脱敏，绝不透出到能力错误响应与审计摘要。
	mapped := MapErr(ctx, errors.New("upstream failed: Authorization: Bearer sk-ant-api03-verysecretvalue1234567890"))
	if strings.Contains(mapped.Error(), "sk-ant-api03-verysecretvalue1234567890") || !strings.Contains(mapped.Error(), "[secret]") {
		t.Fatalf("MapErr must redact secrets, got %q", mapped.Error())
	}

	// 验证其他 capext 能力（如 sessions.read）同样经统一审计包装记录脱敏 turnId / rootSessionID 且不记录明文载荷。
	sessCaller := capgate.CallerIdentity{
		PluginID:     "com.example.audit",
		Capabilities: []pluginapi.CapabilityGrant{{Name: pluginapi.CapSessionsRead}},
	}
	_, _ = r.Invoke(ctx, capgate.Request{
		Caller:     sessCaller,
		Capability: pluginapi.CapSessionsRead,
		Action:     "get",
		CallID:     "call-99",
		SessionID:  childSess.ID,
		Payload:    json.RawMessage(`{"sessionId":"missing-sess"}`),
	})
	if len(entries) != 2 {
		t.Fatalf("expected 2 audit entries, got %d", len(entries))
	}
	failEntry := entries[1]
	if failEntry.OK || failEntry.Capability != string(pluginapi.CapSessionsRead) ||
		failEntry.RootSessionID != rootSess.ID || failEntry.ErrorCode != string(pluginapi.CodeNotFound) {
		t.Fatalf("unexpected failed session audit entry: %+v", failEntry)
	}
}

func TestEngineListReachableViaProductionCapGateAndManifest(t *testing.T) {
	manifestRaw := `{
		"manifestVersion": 2,
		"id": "com.example.engine-observer",
		"version": "1.0.0",
		"displayName": "Engine Observer",
		"api": {"major": 2, "minMinor": 0, "maxMinor": 2},
		"runtime": "native-bin",
		"artifacts": {
			"darwin-arm64": {"path": "bin/darwin-arm64/plugin", "sha256": "` + strings.Repeat("a", 64) + `"}
		},
		"capabilities": [
			{"name": "engine.list"}
		]
	}`
	m, err := pluginapi.ParseManifest([]byte(manifestRaw))
	if err != nil {
		t.Fatalf("ParseManifest with engine.list failed: %v", err)
	}

	ar := extproviders.NewAgentRegistry(extproviders.AgentRegistryConfig{})
	_, _ = ar.SyncPlugin("com.vendor.demo", extproviders.EnginePluginMeta{Version: "1.0.0"}, []pluginapi.EngineDecl{{
		ID:          "demo",
		DisplayName: "Demo Engine",
	}})

	r := capimpl.New(capimpl.Config{})
	RegisterAll(r, Deps{Agents: ar})
	gate := capgate.NewGate(r, capgate.QuotaConfig{})

	caller := capgate.CallerIdentity{
		PluginID:     m.ID,
		Capabilities: m.Capabilities,
	}
	raw, err := gate.Invoke(context.Background(), capgate.Request{
		Caller:     caller,
		Capability: pluginapi.CapEngineList,
		Action:     "list",
		Payload:    json.RawMessage(`{"includeModels":false}`),
	})
	if err != nil {
		t.Fatalf("production capgate.Gate Invoke(engine.list) failed: %v", err)
	}
	var resp struct {
		Agents []EngineListItem `json:"agents"`
		Total  int              `json:"total"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || resp.Total != 2 {
		t.Fatalf("unexpected gate engine.list response: %s err=%v", string(raw), err)
	}

	// 未在清单声明 engine.list 时，生产 Gate 在前置鉴权直接拒绝。
	_, err = gate.Invoke(context.Background(), capgate.Request{
		Caller:     capgate.CallerIdentity{PluginID: m.ID},
		Capability: pluginapi.CapEngineList,
		Action:     "list",
	})
	assertSessErrCode(t, err, pluginapi.CodePermissionDenied)
}
