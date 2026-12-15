// providers_engine_route_test.go 验证 rebuildModels 单向合成（直连 API + Magpie + AgentRegistry 外部引擎）、
// Magpie 默认 host_models 能力矩阵、ResolveTurnModel/CreateTurnModel 纯真 API 守卫以及 Force:true 强刷探测回调。
package providers_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	coreproviders "plume/internal/core/providers"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type stubAgentModel struct {
	id string
}

func (m stubAgentModel) Stream(_ context.Context, _ []llm.Message, _ func(string)) (llm.Message, error) {
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "ok:" + m.id}}}, nil
}

func newSynthesisTestApp(t *testing.T, ext *setproviders.ExternalEngineSource) (*state.App, *setproviders.Host, *atomic.Int32) {
	t.Helper()
	var httpCalls atomic.Int32
	reg := coreproviders.NewRegistry(nil)
	a := &state.App{
		RT:               &state.Runtime{},
		Prefs:            state.DefaultPreferences(),
		ProviderRegistry: reg,
		ProviderHTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			httpCalls.Add(1)
			return nil, errors.New("unexpected http request: " + r.URL.String())
		})},
	}
	a.Providers = []llm.ProviderConfig{{
		ID:      "openai",
		Name:    "OpenAI",
		API:     llm.APIOpenAIResponses,
		BaseURL: "https://api.openai.com/v1",
		APIKey:  "sk-direct-key",
		Enabled: true,
		Models: []llm.ProviderModel{
			{
				ModelID:          "gpt-5",
				Name:             "GPT-5",
				ContextWindow:    200000,
				MaxOutputTokens:  16384,
				SupportsThinking: true,
				SupportsImages:   true,
				SupportsTools:    true,
			},
		},
	}}
	a.Gateway = magpie.Gateway{
		Connected: true,
		Name:      "Magpie Gateway",
		API:       string(llm.APIAnthropicMessages),
		BaseURL:   "https://magpie.local/v1",
		APIKey:    "sk-magpie",
		Models: []magpie.Model{
			{ID: "claude-sonnet-4", Name: "Claude Sonnet 4", Context: 200000},
		},
	}
	host := &setproviders.Host{ExternalEngines: ext}
	return a, host, &httpCalls
}

func TestRebuildModelsSynthesizesDirectMagpieAndExternalAgents(t *testing.T) {
	imgTrue := true
	thinkingRaw := json.RawMessage(`[{"id":"low","label":"Low"},{"id":"high","label":"High","isDefault":true}]`)
	codexCaps := pluginapi.EngineCapabilities{
		Compact:         false,
		AutoTitle:       false,
		OneshotText:     false,
		Steer:           true,
		CWDCommands:     true,
		MCPBridge:       true,
		ContextEstimate: true,
		SessionLock:     true,
	}

	ext := &setproviders.ExternalEngineSource{
		Snapshot: func() ([]setproviders.ExternalEngineModel, bool) {
			return []setproviders.ExternalEngineModel{
				{
					AgentID:      "codex",
					PluginID:     "com.plume.codex",
					EngineID:     "codex",
					AgentName:    "Codex CLI",
					Icon:         "codex",
					ModelMode:    pluginapi.EngineModelModeOwnModels,
					Capabilities: codexCaps,
					NativeTools:  []string{"shell", "file_edit"},
					Model: llm.ProviderModel{
						ModelID:          "gpt-5",
						Name:             "Codex GPT-5",
						ContextWindow:    256000,
						MaxOutputTokens:  16384,
						SupportsThinking: true,
						SupportsImages:   true,
						SupportsTools:    true,
						ThinkingOptions:  thinkingRaw,
					},
				},
				// 图片模型应跳过，不进入对话模型列表。
				{
					AgentID:   "codex",
					PluginID:  "com.plume.codex",
					ModelMode: pluginapi.EngineModelModeOwnModels,
					Model:     llm.ProviderModel{ModelID: "codex-img", ImageOutput: &imgTrue},
				},
				// host_models 外部占位项不应重复注入对话模型列表。
				{
					AgentID:   "host-only",
					PluginID:  "com.plume.hostonly",
					ModelMode: pluginapi.EngineModelModeHostModels,
					Model:     llm.ProviderModel{ModelID: "ignored-model"},
				},
			}, false
		},
	}

	a, host, _ := newSynthesisTestApp(t, ext)
	setproviders.RebuildModels(a, host)

	// 1. 供应商表 100% 纯净，不包含外部引擎假供应商。
	if len(a.PluginProviders) != 0 {
		t.Fatalf("外部引擎不得注入 PluginProviders：got %+v", a.PluginProviders)
	}
	for _, p := range setproviders.AllDisplayProviders(a) {
		if p.ID == "codex" || p.ManagedBy == "com.plume.codex" {
			t.Fatalf("设置供应商列表不得混入外部引擎假供应商：%+v", p)
		}
	}

	// 2. a.Models 精确包含 3 条模型：直连 OpenAI + Magpie + 外部 Codex CLI。
	if len(a.Models) != 3 {
		t.Fatalf("期望合成 3 个模型，实际 %d: %+v", len(a.Models), a.Models)
	}
	byID := make(map[string]state.ComposerModel, len(a.Models))
	for _, m := range a.Models {
		byID[m.Id] = m
	}

	direct, ok := byID["openai/gpt-5"]
	if !ok || direct.EngineModelMode != pluginapi.EngineModelModeHostModels || !direct.EngineMeta().CanDirectAPI() || !direct.EngineCaps.Compact {
		t.Fatalf("直连 API 模型能力矩阵不符：%+v", direct)
	}

	mp, ok := byID["magpie/claude-sonnet-4"]
	if !ok || mp.EngineModelMode != pluginapi.EngineModelModeHostModels || !mp.EngineMeta().CanDirectAPI() || !mp.EngineCaps.Compact || !mp.EngineCaps.AutoTitle || len(mp.NativeTools) == 0 {
		t.Fatalf("Magpie 模型必须自动挂载 host_models 与默认内置 Harness 能力位：%+v", mp)
	}

	codex, ok := byID["codex/gpt-5"]
	if !ok {
		t.Fatalf("缺少 AgentRegistry 合成的外部引擎模型 codex/gpt-5：%v", byID)
	}
	if codex.AgentID != "codex" || codex.PluginID != "com.plume.codex" || codex.ProviderID != "codex" ||
		codex.EngineModelMode != pluginapi.EngineModelModeOwnModels || codex.EngineIcon != "codex" ||
		codex.Route != "" || codex.EngineMeta().CanDirectAPI() || !codex.EngineMeta().IsExternalEngine() ||
		!codex.EngineCaps.MCPBridge || !codex.EngineCaps.SessionLock || codex.EngineCaps.Compact ||
		!slices.Equal(codex.NativeTools, []string{"shell", "file_edit"}) {
		t.Fatalf("外部引擎 ComposerModel 元数据不符：%+v", codex)
	}
	if len(codex.ThinkingOptions) != 2 || codex.ThinkingOptions[0].ID != llm.ThinkingLow || codex.ThinkingOptions[1].ID != llm.ThinkingHigh || !codex.ThinkingOptions[1].IsDefault {
		t.Fatalf("ThinkingOptions 未保留到外部引擎 ComposerModel：%+v", codex.ThinkingOptions)
	}
}

func TestRebuildModelsExternalWarmupSyncAndAsyncSingleflight(t *testing.T) {
	// 1. 无 Dispatch（同步模式）：发现 unloaded 立即预热并重采快照，同版本不重复预热。
	var syncWarmups atomic.Int32
	var loaded atomic.Bool
	extSync := &setproviders.ExternalEngineSource{
		CatalogVersion: func() uint64 { return 1 },
		WarmupAll: func() {
			syncWarmups.Add(1)
			loaded.Store(true)
		},
		Snapshot: func() ([]setproviders.ExternalEngineModel, bool) {
			if !loaded.Load() {
				return nil, true
			}
			return []setproviders.ExternalEngineModel{{
				AgentID: "agy", PluginID: "com.plume.agy", AgentName: "AGY",
				ModelMode: pluginapi.EngineModelModeOwnModels,
				Model:     llm.ProviderModel{ModelID: "gemini-2.5-pro", Name: "Gemini 2.5 Pro"},
			}}, false
		},
	}
	aSync, hostSync, _ := newSynthesisTestApp(t, extSync)
	setproviders.RebuildModels(aSync, hostSync)
	setproviders.RebuildModels(aSync, hostSync)
	if syncWarmups.Load() != 1 {
		t.Fatalf("同目录版本应仅同步预热 1 次，实际 %d", syncWarmups.Load())
	}
	foundAgy := false
	for _, m := range aSync.Models {
		if m.Id == "agy/gemini-2.5-pro" {
			foundAgy = true
		}
	}
	if !foundAgy {
		t.Fatalf("同步预热后应立即可见 agy/gemini-2.5-pro，实际：%v", aSync.Models)
	}

	// 2. 有 Dispatch（异步单飞模式）：连续调用仅启动 1 次后台预热，完成后经 Dispatch 重建并通知 UI。
	var asyncWarmups atomic.Int32
	var asyncLoaded atomic.Bool
	release := make(chan struct{})
	var dispatched []func()
	var dispMu sync.Mutex
	doneCh := make(chan struct{})

	extAsync := &setproviders.ExternalEngineSource{
		CatalogVersion: func() uint64 { return 2 },
		WarmupAll: func() {
			asyncWarmups.Add(1)
			<-release
			asyncLoaded.Store(true)
		},
		Snapshot: func() ([]setproviders.ExternalEngineModel, bool) {
			if !asyncLoaded.Load() {
				return nil, true
			}
			return []setproviders.ExternalEngineModel{{
				AgentID: "codex", PluginID: "com.plume.codex", AgentName: "Codex",
				ModelMode: pluginapi.EngineModelModeOwnModels,
				Model:     llm.ProviderModel{ModelID: "o4-mini", Name: "o4-mini"},
			}}, false
		},
	}
	aAsync, hostAsync, _ := newSynthesisTestApp(t, extAsync)
	aAsync.RT.BindDispatch(func(fn func()) {
		dispMu.Lock()
		dispatched = append(dispatched, fn)
		dispMu.Unlock()
		close(doneCh)
	})
	setproviders.RebuildModels(aAsync, hostAsync)
	setproviders.RebuildModels(aAsync, hostAsync)
	close(release)
	<-doneCh
	dispMu.Lock()
	fns := slices.Clone(dispatched)
	dispMu.Unlock()
	for _, fn := range fns {
		fn()
	}
	if asyncWarmups.Load() != 1 {
		t.Fatalf("异步并发预热应严格单飞（1 次），实际 %d", asyncWarmups.Load())
	}
	foundCodex := false
	for _, m := range aAsync.Models {
		if m.Id == "codex/o4-mini" {
			foundCodex = true
		}
	}
	if !foundCodex {
		t.Fatalf("异步预热经 Dispatch 完成后应合入 codex/o4-mini，实际：%v", aAsync.Models)
	}
}

func TestRebuildModelsColdStartPreservesPrefsModelAndRewarmsOnRegistryGen(t *testing.T) {
	// 1. pluginRT 未就绪（ExternalEngines == nil）时，Prefs.Model 指向外部引擎不得被覆写为直连模型。
	aNil, hostNil, _ := newSynthesisTestApp(t, nil)
	aNil.Prefs.Model = "codex/gpt-5.4"
	setproviders.RebuildModels(aNil, hostNil)
	if aNil.ModelIdx != 0 {
		t.Fatalf("未就绪冷启动临时展示下标应为 0，got=%d", aNil.ModelIdx)
	}
	if aNil.Prefs.Model != "codex/gpt-5.4" {
		t.Fatalf("pluginRT 未就绪时严禁覆写 Prefs.Model，got=%q", aNil.Prefs.Model)
	}

	// 2. 存在未预热外部引擎期间同样保活 Prefs.Model；预热完成后自动恢复选中；随后 RegistryGen 递增（CatalogVersion 不变）必触发重新预热。
	var regGen atomic.Uint64
	regGen.Store(1)
	var warmups atomic.Int32
	var loaded atomic.Bool
	var modelID atomic.Value
	modelID.Store("gpt-5.4")

	ext := &setproviders.ExternalEngineSource{
		CatalogVersion: func() uint64 { return 7 },
		RegistryGen:    func() uint64 { return regGen.Load() },
		WarmupAll: func() {
			warmups.Add(1)
			loaded.Store(true)
		},
		Snapshot: func() ([]setproviders.ExternalEngineModel, bool) {
			if !loaded.Load() {
				return nil, true
			}
			mid := modelID.Load().(string)
			return []setproviders.ExternalEngineModel{{
				AgentID: "codex", PluginID: "com.plume.codex", AgentName: "Codex",
				ModelMode: pluginapi.EngineModelModeOwnModels,
				Model:     llm.ProviderModel{ModelID: mid, Name: mid},
			}}, false
		},
	}
	a, host, _ := newSynthesisTestApp(t, ext)
	a.Prefs.Model = "codex/gpt-5.4"
	var pendingFn func()
	doneCh := make(chan struct{}, 2)
	a.RT.BindDispatch(func(fn func()) {
		pendingFn = fn
		doneCh <- struct{}{}
	})

	// 首次异步触发预热：本帧尚未拿到 codex 模型，但 Prefs.Model 必须保持原值。
	setproviders.RebuildModels(a, host)
	if a.Prefs.Model != "codex/gpt-5.4" {
		t.Fatalf("预热期间严禁覆写 Prefs.Model，got=%q", a.Prefs.Model)
	}
	<-doneCh
	pendingFn()
	if warmups.Load() != 1 || a.Models[a.ModelIdx].Id != "codex/gpt-5.4" {
		t.Fatalf("预热完成后应自动恢复命中 codex/gpt-5.4，warmups=%d active=%+v", warmups.Load(), a.Models[a.ModelIdx])
	}

	// 模拟 provider.changed：CatalogVersion 仍为 7，但 RegistryGen 递增且缓存失效，必须重新预热加载新模型。
	loaded.Store(false)
	modelID.Store("gpt-5.5")
	regGen.Store(2)
	setproviders.RebuildModels(a, host)
	<-doneCh
	pendingFn()
	if warmups.Load() != 2 {
		t.Fatalf("RegistryGen 递增后必须触发第 2 次预热，got=%d", warmups.Load())
	}
	foundNew := false
	for _, m := range a.Models {
		if m.Id == "codex/gpt-5.5" {
			foundNew = true
		}
	}
	if !foundNew {
		t.Fatalf("失效代际重预热后应看到新模型 codex/gpt-5.5，got=%+v", a.Models)
	}
}

func TestCreateAndResolveTurnModelDirectAPIGuard(t *testing.T) {
	ext := &setproviders.ExternalEngineSource{
		Snapshot: func() ([]setproviders.ExternalEngineModel, bool) {
			return []setproviders.ExternalEngineModel{{
				AgentID:   "codex",
				PluginID:  "com.plume.codex",
				AgentName: "Codex CLI",
				ModelMode: pluginapi.EngineModelModeOwnModels,
				Model:     llm.ProviderModel{ModelID: "gpt-5", Name: "Codex GPT-5"},
			}}, false
		},
	}
	a, host, httpCalls := newSynthesisTestApp(t, ext)
	var factoryCalls []string
	a.NewModel = func(_ magpie.Gateway, modelID string) agent.Model {
		factoryCalls = append(factoryCalls, "magpie/"+modelID)
		return stubAgentModel{id: "magpie/" + modelID}
	}
	a.NewProviderModel = func(cm state.ComposerModel) agent.Model {
		factoryCalls = append(factoryCalls, cm.Id)
		return stubAgentModel{id: cm.Id}
	}
	setproviders.RebuildModels(a, host)

	// 1. CreateTurnModel 绝不为外部 own_models 引擎构造直连模型或调用工厂。
	var codexModel state.ComposerModel
	for _, m := range a.Models {
		if m.Id == "codex/gpt-5" {
			codexModel = m
		}
	}
	if got := setproviders.CreateTurnModel(a, codexModel); got != nil {
		t.Fatalf("CreateTurnModel 对外部引擎模型必须返回 nil，实际 %#v", got)
	}
	if len(factoryCalls) != 0 {
		t.Fatalf("CreateTurnModel 不得为外部引擎调用 NewProviderModel：%v", factoryCalls)
	}

	// 2. ResolveTurnModel 显式请求外部引擎 ID 必须返回 (nil, "")。
	if m, id := setproviders.ResolveTurnModel(a, "codex/gpt-5"); m != nil || id != "" {
		t.Fatalf("ResolveTurnModel 显式请求外部引擎必须拒绝，实际 (%#v, %q)", m, id)
	}

	// 3. 显式请求同名裸 ModelID（外部引擎与 OpenAI 均有 gpt-5）仅命中 host_models 真 API 模型。
	if m, id := setproviders.ResolveTurnModel(a, "gpt-5"); m == nil || id != "openai/gpt-5" {
		t.Fatalf("ResolveTurnModel 应仅匹配真 API 模型 openai/gpt-5，实际 (%#v, %q)", m, id)
	}

	// 4. 显式请求 Magpie 模型（host_models）正常解析。
	if m, id := setproviders.ResolveTurnModel(a, "magpie/claude-sonnet-4"); m == nil || id != "magpie/claude-sonnet-4" {
		t.Fatalf("ResolveTurnModel 应支持 Magpie host_models 模型，实际 (%#v, %q)", m, id)
	}

	// 5. 显式请求不存在的模型 ID 严禁静默回退到其他模型。
	if m, id := setproviders.ResolveTurnModel(a, "does-not-exist"); m != nil || id != "" {
		t.Fatalf("ResolveTurnModel 未命中显式目标时必须返回 (nil, \"\")，实际 (%#v, %q)", m, id)
	}

	// 6. want 为空且当前选中外部 CLI 引擎时，跳过外部引擎回退到首个 host_models 真 API 模型。
	a.ModelIdx = a.ModelIndexByID("codex/gpt-5")
	if m, id := setproviders.ResolveTurnModel(a, ""); m == nil || id != "openai/gpt-5" {
		t.Fatalf("活跃模型为外部引擎时 ResolveTurnModel(\"\") 应回退至真 API 模型，实际 (%#v, %q)", m, id)
	}

	// 7. 仅存外部 CLI 引擎（零真 API / Magpie）时，ResolveTurnModel(\"\") 必须返回 (nil, "")。
	a.Providers = nil
	a.Gateway = magpie.Gateway{}
	setproviders.RebuildModels(a, host)
	if len(a.Models) != 1 || a.Models[0].Id != "codex/gpt-5" {
		t.Fatalf("预期仅剩 1 个外部引擎模型，实际：%v", a.Models)
	}
	if m, id := setproviders.ResolveTurnModel(a, ""); m != nil || id != "" {
		t.Fatalf("零真 API 模型时 ResolveTurnModel(\"\") 绝不可误调外部引擎，实际 (%#v, %q)", m, id)
	}
	if httpCalls.Load() != 0 {
		t.Fatalf("测试全过程不得发起任何真实 HTTP 请求，实际 %d", httpCalls.Load())
	}
}

func TestNewExternalEngineProbeActionSuccessAndFailure(t *testing.T) {
	var models []setproviders.ExternalEngineModel
	ext := &setproviders.ExternalEngineSource{
		Snapshot: func() ([]setproviders.ExternalEngineModel, bool) { return models, false },
	}
	a, host, _ := newSynthesisTestApp(t, ext)
	a.CurrentID = "s1"
	a.Sessions = []session.Summary{{ID: "s1", CWD: "/workspace/demo"}}

	// 1. 失败时绝不吞错：原样透传错误到 onDone 并弹 error Toast。
	var gotCWD string
	boom := errors.New("codex cli exited with status 127")
	failAction := setproviders.NewExternalEngineProbeAction(a, host, "Codex", func(_ context.Context, cwd string) (int, error) {
		gotCWD = cwd
		return 0, boom
	})
	var doneErr error
	failAction(func(err error) { doneErr = err })
	if gotCWD != "/workspace/demo" {
		t.Fatalf("强刷探测应传入当前会话 CWD，实际 %q", gotCWD)
	}
	if !errors.Is(doneErr, boom) {
		t.Fatalf("探测失败必须透传真实错误，实际 %v", doneErr)
	}
	if len(a.PendingToasts) != 1 || a.PendingToasts[0].Type != "error" || !strings.Contains(a.PendingToasts[0].Title, boom.Error()) {
		t.Fatalf("探测失败必须弹出包含真实错误的 error Toast，实际 %+v", a.PendingToasts)
	}

	// 2. 成功时重建模型目录、弹 success Toast 并回调 onDone(nil)。
	a.PendingToasts = nil
	okAction := setproviders.NewExternalEngineProbeAction(a, host, "Codex", func(_ context.Context, _ string) (int, error) {
		models = []setproviders.ExternalEngineModel{{
			AgentID:   "codex",
			PluginID:  "com.plume.codex",
			AgentName: "Codex",
			ModelMode: pluginapi.EngineModelModeOwnModels,
			Model:     llm.ProviderModel{ModelID: "gpt-5.3-codex", Name: "GPT-5.3 Codex"},
		}}
		return len(models), nil
	})
	doneErr = errors.New("sentinel")
	okAction(func(err error) { doneErr = err })
	if doneErr != nil {
		t.Fatalf("探测成功 onDone 应收到 nil，实际 %v", doneErr)
	}
	if len(a.PendingToasts) != 1 || a.PendingToasts[0].Type != "success" {
		t.Fatalf("探测成功应弹 success Toast，实际 %+v", a.PendingToasts)
	}
	found := false
	for _, m := range a.Models {
		if m.Id == "codex/gpt-5.3-codex" {
			found = true
		}
	}
	if !found {
		t.Fatalf("探测成功后应立即经 RebuildModels 合入新模型，实际：%v", a.Models)
	}
}

func TestFormatCapextModelsMarksExternalEngines(t *testing.T) {
	items := setproviders.FormatCapextModels([]state.ComposerModel{
		{
			Id:               "openai/gpt-5",
			ProviderID:       "openai",
			ModelID:          "gpt-5",
			Name:             "GPT-5",
			Provider:         "OpenAI",
			SupportsThinking: true,
		},
		{
			Id:               "gemini/default",
			ProviderID:       "gemini",
			ModelID:          "default",
			Name:             "Default",
			Provider:         "Gemini CLI (ACP)",
			AgentID:          "gemini",
			PluginID:         "com.plumeai.acp",
			EngineModelMode:  pluginapi.EngineModelModeOwnModels,
			SupportsThinking: true,
		},
	})
	if len(items) != 2 {
		t.Fatalf("expected 2 formatted models, got %d", len(items))
	}
	if ext, _ := items[0]["isExternalEngine"].(bool); ext {
		t.Fatalf("direct provider model must have isExternalEngine=false, got %+v", items[0])
	}
	if _, hasAgentID := items[0]["agentId"]; hasAgentID {
		t.Fatalf("direct provider model must omit agentId, got %+v", items[0])
	}
	if ext, _ := items[1]["isExternalEngine"].(bool); !ext {
		t.Fatalf("external ACP model must have isExternalEngine=true, got %+v", items[1])
	}
	if aid, _ := items[1]["agentId"].(string); aid != "gemini" {
		t.Fatalf("external ACP model must expose agentId=gemini, got %+v", items[1])
	}
}

func TestRebuildModelsIgnoresUnrelatedCatalogVersionChurnWhenRegistryGenSet(t *testing.T) {
	var catVer atomic.Uint64
	catVer.Store(1)
	var regGen atomic.Uint64
	regGen.Store(1)
	var warmups atomic.Int32

	ext := &setproviders.ExternalEngineSource{
		CatalogVersion: func() uint64 { return catVer.Load() },
		RegistryGen:    func() uint64 { return regGen.Load() },
		WarmupAll: func() {
			warmups.Add(1)
		},
		// 模拟有未加载项时，无关插件高频推高 CatalogVersion，但外部引擎 RegistryGen 保持不变。
		Snapshot: func() ([]setproviders.ExternalEngineModel, bool) {
			return nil, true
		},
	}
	a, host, _ := newSynthesisTestApp(t, ext)
	for i := 0; i < 10; i++ {
		catVer.Add(1)
		setproviders.RebuildModels(a, host)
	}
	if got := warmups.Load(); got != 1 {
		t.Fatalf("CatalogVersion churn with unchanged RegistryGen must not re-trigger WarmupAll, got %d", got)
	}

	// 一旦外部引擎 RegistryGen 真实推进，应立即触发下一次预热。
	regGen.Add(1)
	setproviders.RebuildModels(a, host)
	if got := warmups.Load(); got != 2 {
		t.Fatalf("expected WarmupAll=2 after RegistryGen incremented, got %d", got)
	}
}
