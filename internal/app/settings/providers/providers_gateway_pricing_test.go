// providers_gateway_pricing_test.go 验证 Magpie 模型工厂、网关切换回滚与输入框模型计价解析契约。
package providers_test

import (
	"testing"

	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/llm/anthropic"
	"plume/internal/core/llm/catalog"
	"plume/internal/core/providers/magpie"
)

func TestAnthropicModelProtocolRouting(t *testing.T) {
	defaultModel := setproviders.AnthropicModel(magpie.Gateway{
		BaseURL: "https://magpie.example.com",
		APIKey:  "magpie-key",
		Models: []magpie.Model{
			{ID: "claude-sonnet-4-5", MaxOutputTokens: 16384},
		},
	}, "claude-sonnet-4-5")
	if _, ok := defaultModel.(*anthropic.Anthropic); !ok {
		t.Fatalf("默认 Magpie 网关应构造 *anthropic.Anthropic，实际 %T", defaultModel)
	}
	if _, ok := defaultModel.(agent.RichModel); !ok {
		t.Fatalf("默认 Magpie 模型应实现 agent.RichModel，实际 %T", defaultModel)
	}

	for _, api := range []llm.APIFormat{llm.APIOpenAIChat, llm.APIOpenAIResponses} {
		mdl := setproviders.AnthropicModel(magpie.Gateway{
			API:     string(api),
			BaseURL: "https://magpie.example.com/v1",
			APIKey:  "magpie-key",
			Models:  []magpie.Model{{ID: "gpt-5", MaxOutputTokens: 32768}},
		}, "gpt-5")
		if mdl == nil {
			t.Fatalf("api=%q 返回了 nil 模型", api)
		}
		if _, isAnthropic := mdl.(*anthropic.Anthropic); isAnthropic {
			t.Fatalf("api=%q 不应走 Anthropic 客户端", api)
		}
		if _, ok := mdl.(agent.RichModel); !ok {
			t.Fatalf("api=%q 模型应实现 agent.RichModel，实际 %T", api, mdl)
		}
	}
}

func TestSetGatewayConnectSwitchAndDisconnectRestoresPreMagpieModel(t *testing.T) {
	// nil App 安全空操作。
	setproviders.SetGateway(nil, nil, magpie.Gateway{Connected: true})

	a := &state.App{
		DataDir: t.TempDir(),
		Prefs: state.Preferences{
			Model: "openai/gpt-5",
		},
		Providers: []llm.ProviderConfig{
			{
				ID:      "openai",
				Name:    "OpenAI",
				API:     llm.APIOpenAIChat,
				BaseURL: "https://api.openai.com/v1",
				APIKey:  "sk-test",
				Enabled: true,
				Models: []llm.ProviderModel{
					{ModelID: "gpt-5", Name: "GPT-5", ContextWindow: 128000},
				},
			},
		},
	}
	syncCalls := 0
	popoutCalls := 0
	h := &setproviders.Host{
		SyncSessionModelAndEffortOnSwitch: func() { syncCalls++ },
		NotifyPopoutWindows:               func() { popoutCalls++ },
	}

	composerBefore := a.Signals.Signal(kit.DomainComposer).Peek()
	settingsBefore := a.Signals.Signal(kit.DomainSettings).Peek()
	chatBefore := a.Signals.Signal(kit.DomainChat).Peek()

	// 1. 首次连接 Magpie：记住切换前的非 Magpie 默认模型并切到 magpie/<default>。
	setproviders.SetGateway(a, h, magpie.Gateway{
		Connected:    true,
		BaseURL:      "https://magpie.example.com",
		APIKey:       "magpie-key",
		DefaultModel: "claude-sonnet",
		Models: []magpie.Model{
			{ID: "claude-sonnet"},
			{ID: "claude-opus"},
		},
	})
	if a.Prefs.PreMagpieModel != "openai/gpt-5" {
		t.Fatalf("接入 Magpie 应记录 PreMagpieModel=openai/gpt-5，实际 %q", a.Prefs.PreMagpieModel)
	}
	if a.Prefs.MagpieDefault != "claude-sonnet" || a.Prefs.Model != "magpie/claude-sonnet" {
		t.Fatalf("接入 Magpie 后默认模型异常：MagpieDefault=%q Model=%q", a.Prefs.MagpieDefault, a.Prefs.Model)
	}
	if syncCalls != 1 || popoutCalls == 0 {
		t.Fatalf("接入 Magpie 应触发模型同步与副窗通知：sync=%d popout=%d", syncCalls, popoutCalls)
	}
	if a.Signals.Signal(kit.DomainComposer).Peek() == composerBefore ||
		a.Signals.Signal(kit.DomainSettings).Peek() == settingsBefore ||
		a.Signals.Signal(kit.DomainChat).Peek() == chatBefore {
		t.Fatal("接入 Magpie 后应通知 Composer/Settings/Chat 信号域")
	}

	// 2. Magpie 切换默认模型时不得用 magpie/* 覆盖先前记录的 PreMagpieModel。
	setproviders.SetGateway(a, h, magpie.Gateway{
		Connected:    true,
		BaseURL:      "https://magpie.example.com",
		APIKey:       "magpie-key",
		DefaultModel: "claude-opus",
		Models: []magpie.Model{
			{ID: "claude-sonnet"},
			{ID: "claude-opus"},
		},
	})
	if a.Prefs.PreMagpieModel != "openai/gpt-5" {
		t.Fatalf("切换 Magpie 默认模型不应覆盖 PreMagpieModel，实际 %q", a.Prefs.PreMagpieModel)
	}
	if a.Prefs.MagpieDefault != "claude-opus" || a.Prefs.Model != "magpie/claude-opus" {
		t.Fatalf("切换 Magpie 默认模型失败：MagpieDefault=%q Model=%q", a.Prefs.MagpieDefault, a.Prefs.Model)
	}
	if syncCalls != 2 {
		t.Fatalf("切换 Magpie 默认模型后 syncCalls = %d，期望 2", syncCalls)
	}

	// 3. 断开 Magpie：保留上次 MagpieDefault 记忆并恢复 PreMagpieModel。
	setproviders.SetGateway(a, h, magpie.Gateway{Connected: false})
	if a.Prefs.MagpieDefault != "claude-opus" {
		t.Fatalf("断开 Magpie 应保留上次 MagpieDefault 记忆，实际 %q", a.Prefs.MagpieDefault)
	}
	if a.Prefs.Model != "openai/gpt-5" {
		t.Fatalf("断开 Magpie 应恢复 PreMagpieModel=openai/gpt-5，实际 %q", a.Prefs.Model)
	}
	if a.Prefs.PreMagpieModel != "" {
		t.Fatalf("恢复后应清空 PreMagpieModel，实际 %q", a.Prefs.PreMagpieModel)
	}
	if a.ModelIdx < 0 || a.ModelIdx >= len(a.Models) || a.Models[a.ModelIdx].Id != "openai/gpt-5" {
		t.Fatalf("断开后 ModelIdx 应指向 openai/gpt-5，idx=%d models=%+v", a.ModelIdx, a.Models)
	}
	if syncCalls != 3 {
		t.Fatalf("断开 Magpie 后 syncCalls = %d，期望 3", syncCalls)
	}

	// 4. Host 为 nil 时回落调用 state.App.SyncSessionModelAndEffortOnSwitch，不 panic 且正确更新 ModelIdx。
	a.ModelIdx = 99
	setproviders.SetGateway(a, nil, magpie.Gateway{Connected: false})
	if a.ModelIdx != 0 {
		t.Fatalf("nil Host 下断开网关应同步重置 ModelIdx=0，实际 %d", a.ModelIdx)
	}
}

func TestResolveComposerModelPricing(t *testing.T) {
	if got := setproviders.ResolveComposerModelPricing(nil, nil, state.ComposerModel{Id: "openai/gpt-5"}); got != nil {
		t.Fatalf("nil App 应返回 nil，实际 %+v", got)
	}

	customPrice := &llm.ModelPricing{Input: 1.25, Output: 5.5}
	otherPrice := &llm.ModelPricing{Input: 9.0, Output: 18.0}
	a := &state.App{
		Providers: []llm.ProviderConfig{
			{
				ID:      "custom",
				Name:    "Custom",
				API:     llm.APIOpenAIChat,
				BaseURL: "https://custom.example.com/v1",
				Enabled: true,
				Models: []llm.ProviderModel{
					{ModelID: "shared-model", Pricing: customPrice},
					{ModelID: "only-custom", Pricing: customPrice},
				},
			},
			{
				ID:      "other",
				Name:    "Other",
				API:     llm.APIOpenAIChat,
				BaseURL: "https://other.example.com/v1",
				Enabled: true,
				Models: []llm.ProviderModel{
					{ModelID: "shared-model", Pricing: otherPrice},
					{ModelID: "gpt-5.4", Pricing: &llm.ModelPricing{Input: 2.5, Output: 15.0}},
				},
			},
			{
				ID:      "anth",
				Name:    "Anthropic",
				API:     llm.APIAnthropicMessages,
				BaseURL: "https://api.anthropic.com/v1",
				Enabled: true,
				Models: []llm.ProviderModel{
					{ModelID: "claude-sonnet-4-5"},
				},
			},
		},
	}
	h := &setproviders.Host{}

	// 1. 空模型 ID 返回 nil。
	if got := setproviders.ResolveComposerModelPricing(a, h, state.ComposerModel{Id: "   "}); got != nil {
		t.Fatalf("空模型 ID 应返回 nil，实际 %+v", got)
	}

	// 2. ChatGPT 订阅模型固定零费率，即使 chatgpt 供应商已移除且其他供应商配置了同名付费模型。
	gotZero := setproviders.ResolveComposerModelPricing(a, h, state.ComposerModel{Id: "chatgpt/gpt-5.4"})
	if gotZero == nil || gotZero.Input != 0 || gotZero.Output != 0 {
		t.Fatalf("chatgpt 订阅模型应固定返回零费率，实际 %+v", gotZero)
	}

	// 3. 精确 providerID/modelID 优先匹配对应供应商。
	gotCustom := setproviders.ResolveComposerModelPricing(a, h, state.ComposerModel{Id: "custom/shared-model"})
	if gotCustom == nil || gotCustom.Input != 1.25 || gotCustom.Output != 5.5 {
		t.Fatalf("custom/shared-model 应命中 custom 费率，实际 %+v", gotCustom)
	}
	gotOther := setproviders.ResolveComposerModelPricing(a, h, state.ComposerModel{Id: "other/shared-model"})
	if gotOther == nil || gotOther.Input != 9.0 || gotOther.Output != 18.0 {
		t.Fatalf("other/shared-model 应命中 other 费率，实际 %+v", gotOther)
	}

	// 4. 裸 modelID 或已改名的 providerID 回落到第二轮无 providerID 限制匹配。
	gotBare := setproviders.ResolveComposerModelPricing(a, h, state.ComposerModel{Id: "only-custom"})
	if gotBare == nil || gotBare.Input != 1.25 {
		t.Fatalf("裸 modelID 应兜底匹配，实际 %+v", gotBare)
	}
	gotRenamed := setproviders.ResolveComposerModelPricing(a, h, state.ComposerModel{Id: "removed-provider/only-custom"})
	if gotRenamed == nil || gotRenamed.Input != 1.25 {
		t.Fatalf("旧 providerID 应按裸 modelID 兜底匹配，实际 %+v", gotRenamed)
	}

	// 5. 供应商未配置显式定价时回落到内置 catalog 目录定价。
	entry, ok := catalog.CatalogModelFor("https://api.anthropic.com/v1", "claude-sonnet-4-5")
	if !ok {
		t.Fatal("内置目录缺少 claude-sonnet-4-5 基准数据")
	}
	wantCatalog := catalog.CatalogPricing(entry.Model)
	gotCatalog := setproviders.ResolveComposerModelPricing(a, h, state.ComposerModel{Id: "anth/claude-sonnet-4-5"})
	if gotCatalog == nil || wantCatalog == nil || gotCatalog.Input != wantCatalog.Input || gotCatalog.Output != wantCatalog.Output {
		t.Fatalf("目录兜底定价不匹配：got=%+v want=%+v", gotCatalog, wantCatalog)
	}

	// 6. 未知模型返回 nil。
	if got := setproviders.ResolveComposerModelPricing(a, h, state.ComposerModel{Id: "unknown/no-such-model-xyz"}); got != nil {
		t.Fatalf("未知模型应返回 nil，实际 %+v", got)
	}
}
