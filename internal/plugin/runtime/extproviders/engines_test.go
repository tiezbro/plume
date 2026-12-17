// engines_test.go 验证一等公民 AgentRegistry 的内置默认代理纳管、规范 AgentID、v2.2 声明比对、
// 模型查询、绝不向 providers.Registry 注入假供应商、单插件错误/超时隔离以及回合转发。
package extproviders

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/llm"
	"plume/internal/core/providers"
)

type fakeEngineInvoker struct {
	mu           sync.Mutex
	models       map[string][]pluginapi.EngineModel
	commands     map[string][]pluginapi.EngineSlashCommand
	listErr      map[string]error
	listFn       func(ctx context.Context, pluginID string, req pluginapi.EngineModelsRequest) (pluginapi.EngineModelsResponse, error)
	listCalls    map[string]int
	lastListReqs map[string][]pluginapi.EngineModelsRequest
	turnFn       func(ctx context.Context, pluginID string, req pluginapi.EngineTurnRequest, onEvent func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error)
	steerFn      func(ctx context.Context, pluginID string, req pluginapi.EngineTurnSteerRequest) (pluginapi.EngineTurnSteerResponse, error)
	cancelFn     func(pluginID string, body pluginapi.EngineTurnCancelBody) error
	lastTurnReq  pluginapi.EngineTurnRequest
	lastSteerReq pluginapi.EngineTurnSteerRequest
	lastCancel   pluginapi.EngineTurnCancelBody
}

func newFakeEngineInvoker() *fakeEngineInvoker {
	return &fakeEngineInvoker{
		models:       make(map[string][]pluginapi.EngineModel),
		commands:     make(map[string][]pluginapi.EngineSlashCommand),
		listErr:      make(map[string]error),
		listCalls:    make(map[string]int),
		lastListReqs: make(map[string][]pluginapi.EngineModelsRequest),
	}
}

func (f *fakeEngineInvoker) ListEngineModels(ctx context.Context, pluginID string, req pluginapi.EngineModelsRequest) (pluginapi.EngineModelsResponse, error) {
	f.mu.Lock()
	f.listCalls[pluginID]++
	f.lastListReqs[pluginID] = append(f.lastListReqs[pluginID], req)
	fn := f.listFn
	err := f.listErr[pluginID]
	models := slices.Clone(f.models[pluginID])
	cmds := slices.Clone(f.commands[pluginID])
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, pluginID, req)
	}
	if err != nil {
		return pluginapi.EngineModelsResponse{}, err
	}
	return pluginapi.EngineModelsResponse{Models: models, Commands: cmds}, nil
}

func (f *fakeEngineInvoker) StartEngineTurn(
	ctx context.Context,
	pluginID string,
	req pluginapi.EngineTurnRequest,
	onEvent func(pluginapi.EngineTurnEvent),
) (pluginapi.EngineTurnResult, error) {
	f.mu.Lock()
	f.lastTurnReq = req
	fn := f.turnFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, pluginID, req, onEvent)
	}
	return pluginapi.EngineTurnResult{StopReason: "done"}, nil
}

func (f *fakeEngineInvoker) SteerEngineTurn(ctx context.Context, pluginID string, req pluginapi.EngineTurnSteerRequest) (pluginapi.EngineTurnSteerResponse, error) {
	f.mu.Lock()
	f.lastSteerReq = req
	fn := f.steerFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, pluginID, req)
	}
	return pluginapi.EngineTurnSteerResponse{Accepted: true}, nil
}

func (f *fakeEngineInvoker) CancelEngineTurn(pluginID string, body pluginapi.EngineTurnCancelBody) error {
	f.mu.Lock()
	f.lastCancel = body
	fn := f.cancelFn
	f.mu.Unlock()
	if fn != nil {
		return fn(pluginID, body)
	}
	return nil
}

func (f *fakeEngineInvoker) callCount(pluginID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.listCalls[pluginID]
}

func (f *fakeEngineInvoker) listReqs(pluginID string) []pluginapi.EngineModelsRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.lastListReqs[pluginID])
}

func TestAgentIDNormalizationAndBuiltinDefault(t *testing.T) {
	validPattern := regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	cases := []struct {
		pluginID string
		engineID string
		want     string
	}{
		{"com.vendor.alpha", "coder", "eng-com-vendor-alpha-coder"},
		{"com.vendor.beta", "coder", "eng-com-vendor-beta-coder"},
		{"Com_Vendor..Foo", "My_Engine--V2", "eng-com-vendor-foo-my-engine-v2"},
		{"   ", "___", "eng-plugin-engine"},
	}
	for _, tc := range cases {
		got := AgentID(tc.pluginID, tc.engineID)
		if got != tc.want {
			t.Fatalf("AgentID(%q, %q) = %q, want %q", tc.pluginID, tc.engineID, got, tc.want)
		}
		if !validPattern.MatchString(got) {
			t.Fatalf("AgentID(%q, %q) = %q violates pattern", tc.pluginID, tc.engineID, got)
		}
	}
	if AgentID(DefaultHarnessID, "") != DefaultHarnessID || AgentID(DefaultHarnessID, "default") != DefaultHarnessID {
		t.Fatalf("builtin harness must map to %q", DefaultHarnessID)
	}
	if AgentID("com.vendor.alpha", "coder") == AgentID("com.vendor.beta", "coder") {
		t.Fatal("different plugins with same engineId must generate distinct agent IDs")
	}
}

func TestAgentRegistryBuiltinExternalLifecycleAndNoFakeProviderInjection(t *testing.T) {
	engInv := newFakeEngineInvoker()
	provInv := newFakeProviderInvoker()

	const dualPluginID = "com.vendor.dual"
	const hostModePluginID = "com.vendor.hostmode"

	provInv.providers[dualPluginID] = []pluginapi.ProviderInfo{{
		ID:      "dual-std-gateway",
		Name:    "Dual Standard Gateway",
		Kind:    string(llm.APIOpenAIChat),
		BaseURL: "https://gateway.example/v1",
		Models:  []string{"std-model"},
	}}
	engInv.models[dualPluginID] = []pluginapi.EngineModel{
		{
			EngineID:         "coder",
			ModelID:          "coder-pro",
			Name:             "Coder Pro",
			ContextWindow:    200000,
			MaxOutputTokens:  16384,
			SupportsThinking: true,
			SupportsImages:   true,
			SupportsTools:    true,
			ThinkingOptions: []pluginapi.EngineThinkingOption{
				{ID: "low", Label: "Low"},
				{ID: "high", Label: "High", IsDefault: true},
			},
		},
		{EngineID: "coder", ModelID: "coder-pro", Name: "Duplicate Ignored"},
		{EngineID: "coder", ModelID: "coder-lite", Name: ""},
		{EngineID: "reviewer", ModelID: "rev-1", Name: "Reviewer 1", ContextWindow: 4096, MaxOutputTokens: 99999},
		{EngineID: "undeclared", ModelID: "evil-1", Name: "Evil"},
	}

	reg := providers.NewRegistry(nil)
	provHub := NewProviderHub(reg, provInv)
	if _, err := provHub.RegisterPlugin(dualPluginID); err != nil {
		t.Fatalf("RegisterPlugin on ProviderHub failed: %v", err)
	}

	ar := NewAgentRegistry(AgentRegistryConfig{Invoker: engInv})

	// 初始列表必须包含内置一号插件 plume.default-harness。
	initAgents := ar.ListAgents()
	if len(initAgents) != 1 || initAgents[0].ID != DefaultHarnessID || !initAgents[0].Builtin || initAgents[0].ModelMode != pluginapi.EngineModelModeHostModels {
		t.Fatalf("expected builtin default harness first, got %+v", initAgents)
	}
	if builtin, ok := ar.FindAgent(DefaultHarnessID); !ok || !builtin.Builtin || !builtin.Capabilities.Compact || len(builtin.NativeTools) != 8 {
		t.Fatalf("FindAgent(DefaultHarnessID) mismatch: ok=%v info=%+v", ok, builtin)
	}
	if _, err := ar.SyncPlugin(DefaultHarnessID, EnginePluginMeta{}, []pluginapi.EngineDecl{{ID: "x"}}); err == nil {
		t.Fatal("must reject overwriting builtin default harness")
	}

	dualDecls := []pluginapi.EngineDecl{
		{
			ID:           "coder",
			DisplayName:  "Coder Engine",
			Description:  "Coding agent",
			Icon:         "terminal",
			ModelMode:    pluginapi.EngineModelModeOwnModels,
			Capabilities: pluginapi.EngineCapabilities{Compact: true, Steer: true, ApprovalGranularity: pluginapi.EngineApprovalTurnOnly},
			NativeTools:  []string{"fs", "shell"},
		},
		{ID: "reviewer", DisplayName: "Review Engine"},
	}
	changed, err := ar.SyncPlugin(dualPluginID, EnginePluginMeta{Version: "1.0.0", ManifestSHA256: "sha-1"}, dualDecls)
	if err != nil || !changed {
		t.Fatalf("initial SyncPlugin(dual) = (%v, %v), want (true, nil)", changed, err)
	}
	// 重复同步相同声明与元数据返回 changed=false，不触发 RPC。
	if changed, err := ar.SyncPlugin(dualPluginID, EnginePluginMeta{Version: "1.0.0", ManifestSHA256: "sha-1"}, dualDecls); err != nil || changed {
		t.Fatalf("idempotent SyncPlugin = (%v, %v), want (false, nil)", changed, err)
	}
	// 仅变更 Capabilities 或 NativeTools 须经 EngineDecl.Equal 检出变更。
	updatedDecls := slices.Clone(dualDecls)
	updatedDecls[0].NativeTools = []string{"fs", "shell", "search"}
	if changed, err := ar.SyncPlugin(dualPluginID, EnginePluginMeta{Version: "1.0.0", ManifestSHA256: "sha-1"}, updatedDecls); err != nil || !changed {
		t.Fatalf("EngineDecl.Equal change detection failed: (%v, %v)", changed, err)
	}
	// 注册 host_models 外部引擎：不触发 ListEngineModels 探测。
	if changed, err := ar.SyncPlugin(hostModePluginID, EnginePluginMeta{Version: "1.0.0"}, []pluginapi.EngineDecl{{
		ID: "host-runner", DisplayName: "Host Runner", ModelMode: pluginapi.EngineModelModeHostModels,
	}}); err != nil || !changed {
		t.Fatalf("SyncPlugin(hostmode) = (%v, %v)", changed, err)
	}

	// 验证 providers.Registry 仅含真实供应商，绝无假引擎供应商注入。
	allProvs := reg.Providers()
	if len(allProvs) != 1 || allProvs[0].ID != "dual-std-gateway" {
		t.Fatalf("providers.Registry must not receive fake engine providers, got %+v", allProvs)
	}

	// 验证 ListAgents 与 FindAgent 完整暴露 v2.2 元数据。
	agents := ar.ListAgents()
	if len(agents) != 4 {
		t.Fatalf("expected 4 agents (builtin + 3 external), got %d: %+v", len(agents), agents)
	}
	coderID := AgentID(dualPluginID, "coder")
	reviewerID := AgentID(dualPluginID, "reviewer")
	hostAgentID := AgentID(hostModePluginID, "host-runner")
	coderInfo, ok := ar.FindAgent(coderID)
	if !ok || coderInfo.Icon != "terminal" || !coderInfo.Capabilities.Steer ||
		coderInfo.Capabilities.ApprovalGranularity != pluginapi.EngineApprovalTurnOnly ||
		!slices.Equal(coderInfo.NativeTools, []string{"fs", "shell", "search"}) {
		t.Fatalf("unexpected FindAgent(coder): ok=%v info=%+v", ok, coderInfo)
	}

	// ModelsForAgent 与 AllEngineModels：验证模型转换、去重、窗口裁剪与 host_models 跳过。
	allModels := ar.AllEngineModels()
	if engInv.callCount(hostModePluginID) != 0 {
		t.Fatalf("host_models agent must not invoke ListEngineModels, got %d", engInv.callCount(hostModePluginID))
	}
	if ar.ModelsForAgent(DefaultHarnessID) != nil || ar.ModelsForAgent(hostAgentID) != nil {
		t.Fatal("builtin and host_models agents must return nil from ModelsForAgent")
	}
	if len(allModels) != 3 {
		t.Fatalf("expected 3 deduplicated models across coder+reviewer, got %+v", allModels)
	}
	coderModels := ar.ModelsForAgent(coderID)
	if len(coderModels) != 2 || coderModels[0].Model.ModelID != "coder-pro" || coderModels[0].Model.ContextWindow != 200000 ||
		coderModels[0].Model.MaxOutputTokens != 16384 || coderModels[1].Model.ContextWindow != 0 ||
		coderModels[1].Model.MaxOutputTokens != llm.DefaultMaxOutputTokens {
		t.Fatalf("unexpected coder models: %+v", coderModels)
	}
	opts := llm.ModelThinkingOptions(coderModels[0].Model.SupportsThinking, coderModels[0].Model.ThinkingOptions)
	if len(opts) != 2 || opts[0].ID != llm.ThinkingLow || !opts[1].IsDefault {
		t.Fatalf("unexpected decoded thinkingOptions: %+v", opts)
	}
	revModels := ar.ModelsForAgent(reviewerID)
	if len(revModels) != 1 || revModels[0].Model.MaxOutputTokens != 4096 {
		t.Fatalf("expected reviewer maxOutputTokens clamped to 4096, got %+v", revModels)
	}
	// ResolveProvider 仅按规范 AgentID 精确解析。
	if pid, eid, ok := ar.ResolveProvider(coderID); !ok || pid != dualPluginID || eid != "coder" {
		t.Fatalf("ResolveProvider(coderID) = (%q, %q, %v)", pid, eid, ok)
	}
	if _, _, ok := ar.ResolveProvider("unknown"); ok {
		t.Fatal("ResolveProvider must not match unknown AgentID")
	}
	if _, _, ok := ar.ResolveProvider(dualPluginID); ok {
		t.Fatal("ResolveProvider must not match bare pluginID without engine suffix")
	}

	// OnProviderChanged 失效缓存并派发 OnChanged 回调；RemovePlugin 彻底移除但保留内置代理。
	var changedEvents []string
	ar.OnChanged(func(id string) { changedEvents = append(changedEvents, id) })
	engInv.mu.Lock()
	engInv.models[dualPluginID] = append(engInv.models[dualPluginID], pluginapi.EngineModel{
		EngineID: "reviewer", ModelID: "rev-2", Name: "Reviewer 2",
	})
	engInv.mu.Unlock()
	ar.OnProviderChanged(dualPluginID)
	if !slices.Equal(changedEvents, []string{dualPluginID}) {
		t.Fatalf("expected OnChanged for %q, got %v", dualPluginID, changedEvents)
	}
	if revAfter := ar.ModelsForAgent(reviewerID); len(revAfter) != 2 {
		t.Fatalf("expected rev-2 loaded after OnProviderChanged, got %+v", revAfter)
	}

	if removed, err := ar.RemovePlugin(dualPluginID); err != nil || !removed {
		t.Fatalf("RemovePlugin(dual) = (%v, %v)", removed, err)
	}
	if _, ok := ar.FindAgent(coderID); ok {
		t.Fatal("removed agent must no longer resolve")
	}
	ar.OnProviderChanged(dualPluginID)
	if len(changedEvents) != 1 {
		t.Fatalf("late OnProviderChanged for removed plugin must be ignored, got %v", changedEvents)
	}
	if removed, err := ar.RemovePlugin(DefaultHarnessID); err != nil || removed {
		t.Fatalf("RemovePlugin(DefaultHarnessID) must be no-op, got (%v, %v)", removed, err)
	}
}

func TestAgentRegistryMultiPluginErrorAndTimeoutIsolation(t *testing.T) {
	slowCancelled := make(chan struct{}, 1)
	slowRelease := make(chan struct{})
	t.Cleanup(func() { close(slowRelease) })

	inv := newFakeEngineInvoker()
	inv.listFn = func(ctx context.Context, pluginID string, _ pluginapi.EngineModelsRequest) (pluginapi.EngineModelsResponse, error) {
		switch pluginID {
		case "com.vendor.ok":
			return pluginapi.EngineModelsResponse{
				Models: []pluginapi.EngineModel{{EngineID: "fast", ModelID: "m1", Name: "M1"}},
			}, nil
		case "com.vendor.err":
			return pluginapi.EngineModelsResponse{}, errors.New("engine rpc crashed")
		case "com.vendor.slow":
			select {
			case <-ctx.Done():
				select {
				case slowCancelled <- struct{}{}:
				default:
				}
				return pluginapi.EngineModelsResponse{}, ctx.Err()
			case <-slowRelease:
				return pluginapi.EngineModelsResponse{}, nil
			}
		default:
			return pluginapi.EngineModelsResponse{}, nil
		}
	}

	ar := NewAgentRegistry(AgentRegistryConfig{Invoker: inv, ListTimeout: 60 * time.Millisecond})
	for _, item := range []struct{ pid, eid string }{
		{"com.vendor.err", "bad"},
		{"com.vendor.slow", "hang"},
		{"com.vendor.ok", "fast"},
	} {
		if _, err := ar.SyncPlugin(item.pid, EnginePluginMeta{}, []pluginapi.EngineDecl{{ID: item.eid, DisplayName: item.eid}}); err != nil {
			t.Fatalf("SyncPlugin(%s) failed: %v", item.pid, err)
		}
	}

	start := time.Now()
	models := ar.AllEngineModels()
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("AllEngineModels blocked too long on slow plugin: %v", elapsed)
	}
	select {
	case <-slowCancelled:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("expected slow plugin ListEngineModels context cancelled on timeout")
	}
	if len(models) != 1 || models[0].AgentID != AgentID("com.vendor.ok", "fast") || models[0].Model.ModelID != "m1" {
		t.Fatalf("expected only healthy plugin model returned, got %+v", models)
	}
	if errInfo, ok := ar.FindAgent(AgentID("com.vendor.err", "bad")); !ok || errInfo.Status != AgentStatusError || errInfo.LastError == "" {
		t.Fatalf("expected error status recorded on failing agent, got ok=%v info=%+v", ok, errInfo)
	}
}

func TestAgentRegistryRunSteerAndCancelTurn(t *testing.T) {
	inv := newFakeEngineInvoker()
	inv.turnFn = func(_ context.Context, pluginID string, req pluginapi.EngineTurnRequest, onEvent func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		if pluginID != "com.vendor.exec" {
			t.Fatalf("unexpected pluginID %q", pluginID)
		}
		if onEvent != nil {
			onEvent(pluginapi.EngineTurnEvent{
				TurnID: req.TurnID, SessionID: req.SessionID, Kind: "text", Text: "hello ",
				ToolInput: json.RawMessage(`{"k":"v"}`),
			})
		}
		return pluginapi.EngineTurnResult{
			StopReason: "done", Text: "hello world", InputTokens: 12, OutputTokens: 34,
		}, nil
	}
	inv.steerFn = func(_ context.Context, _ string, req pluginapi.EngineTurnSteerRequest) (pluginapi.EngineTurnSteerResponse, error) {
		return pluginapi.EngineTurnSteerResponse{Accepted: true, Message: "queued:" + req.Text}, nil
	}

	ar := NewAgentRegistry(AgentRegistryConfig{Invoker: inv})
	var events []pluginapi.EngineTurnEvent
	res, err := ar.RunTurn(context.Background(), "com.vendor.exec", pluginapi.EngineTurnRequest{
		TurnID: "turn-1", SessionID: "sess-1", EngineID: "coder", Text: "build",
	}, func(ev pluginapi.EngineTurnEvent) { events = append(events, ev) })
	if err != nil || res.StopReason != "done" || res.Text != "hello world" || len(events) != 1 {
		t.Fatalf("unexpected RunTurn result: res=%+v events=%+v err=%v", res, events, err)
	}

	steerResp, err := ar.SteerTurn(context.Background(), "com.vendor.exec", pluginapi.EngineTurnSteerRequest{
		TurnID: "turn-1", SessionID: "sess-1", EngineID: "coder", Text: "focus tests",
	})
	if err != nil || !steerResp.Accepted || steerResp.Message != "queued:focus tests" {
		t.Fatalf("unexpected SteerTurn response: resp=%+v err=%v", steerResp, err)
	}

	if err := ar.CancelTurn("com.vendor.exec", pluginapi.EngineTurnCancelBody{
		TurnID: "turn-1", SessionID: "sess-1", Reason: "user_stop",
	}); err != nil || inv.lastCancel.TurnID != "turn-1" {
		t.Fatalf("unexpected CancelTurn: err=%v body=%+v", err, inv.lastCancel)
	}

	nilReg := NewAgentRegistry(AgentRegistryConfig{})
	if _, err := nilReg.RunTurn(context.Background(), "com.vendor.exec", pluginapi.EngineTurnRequest{}, nil); err == nil {
		t.Fatal("expected error for nil invoker")
	}
	if err := ar.CancelTurn("", pluginapi.EngineTurnCancelBody{}); err == nil {
		t.Fatal("expected error for empty pluginID")
	}
}

func TestAgentRegistryRefreshAllRecoversAfterInitialFailure(t *testing.T) {
	const pid = "com.plumeai.codex"
	inv := newFakeEngineInvoker()
	inv.listErr[pid] = pluginapi.NewError(pluginapi.CodeIsolationUnavailable, "node runtime downloading")

	ar := NewAgentRegistry(AgentRegistryConfig{Invoker: inv})
	var events []string
	ar.OnChanged(func(id string) { events = append(events, id) })

	if changed, err := ar.SyncPlugin(pid, EnginePluginMeta{}, []pluginapi.EngineDecl{{ID: "codex", DisplayName: "Codex CLI"}}); err != nil || !changed {
		t.Fatalf("SyncPlugin = (%v, %v)", changed, err)
	}
	if got := ar.AllEngineModels(); len(got) != 0 {
		t.Fatalf("expected 0 models while initial ListEngineModels failed, got %+v", got)
	}

	inv.mu.Lock()
	delete(inv.listErr, pid)
	inv.models[pid] = []pluginapi.EngineModel{{EngineID: "codex", ModelID: "gpt-5.3-codex", Name: "GPT-5.3 Codex", SupportsTools: true}}
	inv.mu.Unlock()

	refreshed := ar.RefreshAll()
	if !slices.Equal(refreshed, []string{pid}) || !slices.Equal(events, []string{pid}) {
		t.Fatalf("unexpected RefreshAll result: refreshed=%v events=%v", refreshed, events)
	}
	models := ar.ModelsForAgent(AgentID(pid, "codex"))
	if len(models) != 1 || models[0].AgentName != "Codex CLI" || models[0].Model.ModelID != "gpt-5.3-codex" {
		t.Fatalf("expected recovered Codex CLI model, got %+v", models)
	}
}

func TestAgentRegistrySlashCommandsCacheDedupCapAndCleanup(t *testing.T) {
	const singlePID = "com.vendor.solo"
	const multiPID = "com.vendor.multi"

	inv := newFakeEngineInvoker()
	inv.models[singlePID] = []pluginapi.EngineModel{{ModelID: "solo-1", Name: "Solo 1"}}

	soloCmds := []pluginapi.EngineSlashCommand{
		{Name: "   ", Description: "blank"},
		{Name: "/review", Description: "  Review changes  ", ArgumentHint: " [path] "},
		{Name: "REVIEW", Description: "duplicate upper"},
		{EngineID: "solo", Name: "deploy", Description: "Deploy target"},
	}
	for i := 0; i < pluginapi.MaxEngineSlashCommands+20; i++ {
		soloCmds = append(soloCmds, pluginapi.EngineSlashCommand{Name: fmt.Sprintf("cmd-%03d", i)})
	}
	inv.commands[singlePID] = soloCmds

	inv.models[multiPID] = []pluginapi.EngineModel{
		{EngineID: "alpha", ModelID: "a-1", Name: "Alpha 1"},
		{EngineID: "beta", ModelID: "b-1", Name: "Beta 1"},
		{EngineID: "gamma", ModelID: "g-1", Name: "Gamma 1"},
	}
	inv.commands[multiPID] = []pluginapi.EngineSlashCommand{
		{EngineID: "alpha", Name: "lint", Description: "Lint alpha"},
		{EngineID: "beta", Name: "test", Description: "Run beta tests"},
		{EngineID: "gamma", Name: "bench", Description: "Run gamma bench"},
		{EngineID: "", Name: "orphan", Description: "Multi-engine missing engineId must be dropped"},
		{EngineID: "undeclared", Name: "evil", Description: "Undeclared engine must be dropped"},
	}

	ar := NewAgentRegistry(AgentRegistryConfig{Invoker: inv})
	if _, err := ar.SyncPlugin(singlePID, EnginePluginMeta{}, []pluginapi.EngineDecl{{ID: "solo", DisplayName: "Solo"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := ar.SyncPlugin(multiPID, EnginePluginMeta{}, []pluginapi.EngineDecl{
		{ID: "alpha", DisplayName: "Alpha"},
		{ID: "beta", DisplayName: "Beta"},
		{ID: "gamma", DisplayName: "Gamma"},
	}); err != nil {
		t.Fatal(err)
	}
	_ = ar.AllEngineModels()

	soloID := AgentID(singlePID, "solo")
	alphaID := AgentID(multiPID, "alpha")
	betaID := AgentID(multiPID, "beta")

	gotSolo := ar.SlashCommands(soloID, "")
	if len(gotSolo) != pluginapi.MaxEngineSlashCommands {
		t.Fatalf("单引擎命令上限应截断为 %d，got=%d", pluginapi.MaxEngineSlashCommands, len(gotSolo))
	}
	if gotSolo[0].EngineID != "solo" || gotSolo[0].Name != "review" || gotSolo[0].Description != "Review changes" || gotSolo[0].ArgumentHint != "[path]" {
		t.Fatalf("首条命令规范化不符预期：%+v", gotSolo[0])
	}
	if gotSolo[1].Name != "deploy" {
		t.Fatalf("大小写重复项应被去重跳过，第二条应为 deploy，got=%+v", gotSolo[1])
	}

	gotSolo[0].Name = "mutated"
	if check := ar.SlashCommands(soloID, ""); len(check) == 0 || check[0].Name != "review" {
		t.Fatalf("防御拷贝失败：%+v", check)
	}
	if gotAlpha := ar.SlashCommands(alphaID, ""); len(gotAlpha) != 1 || gotAlpha[0].Name != "lint" {
		t.Fatalf("alpha 引擎命令异常：%+v", gotAlpha)
	}
	if gotBeta := ar.SlashCommands(betaID, ""); len(gotBeta) != 1 || gotBeta[0].Name != "test" {
		t.Fatalf("beta 引擎命令异常：%+v", gotBeta)
	}
	if unknown := ar.SlashCommands("unknown", ""); len(unknown) != 0 {
		t.Fatalf("未知 AgentID 不应命中命令：%+v", unknown)
	}

	if _, err := ar.SyncPlugin(multiPID, EnginePluginMeta{}, []pluginapi.EngineDecl{
		{ID: "alpha", DisplayName: "Alpha"},
		{ID: "gamma", DisplayName: "Gamma"},
	}); err != nil {
		t.Fatal(err)
	}
	_ = ar.AllEngineModels()
	if got := ar.SlashCommands(betaID, ""); len(got) != 0 {
		t.Fatalf("被移除引擎 beta 的命令缓存应立即清空，got=%+v", got)
	}
	if got := ar.SlashCommands(alphaID, ""); len(got) != 1 || got[0].Name != "lint" {
		t.Fatalf("保留引擎 alpha 的命令应继续可用，got=%+v", got)
	}

	if _, err := ar.RemovePlugin(singlePID); err != nil {
		t.Fatal(err)
	}
	if got := ar.SlashCommands(soloID, ""); len(got) != 0 {
		t.Fatalf("RemovePlugin 后命令缓存应彻底清理，got=%+v", got)
	}
}

func TestChangedHubUnsubscribeOnlyOwnRegistration(t *testing.T) {
	var hub changedHub
	calls := 0
	listener := func(string) { calls++ }
	first := hub.OnChanged(listener)
	second := hub.OnChanged(listener)
	first()
	first()
	hub.emit("example")
	if calls != 1 || len(hub.fns) != 1 {
		t.Fatalf("同一回调独立订阅，调用 %d 次，残留 %d 项", calls, len(hub.fns))
	}
	second()
	hub.emit("example")
	if calls != 1 || len(hub.fns) != 0 {
		t.Fatalf("解绑后调用 %d 次，残留 %d 项", calls, len(hub.fns))
	}
}
