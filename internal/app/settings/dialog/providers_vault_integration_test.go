package dialog_test

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state"
	"plume/internal/core/llm"
	"plume/internal/core/llm/catalog"
	"plume/internal/core/providers"
	"plume/internal/core/providers/magpie"
)

func TestRootProvidersVaultZeroPlaintextAndModelEditorImageOutputLabel(t *testing.T) {
	h := newSettingsHarness(t)
	if err := setproviders.AddProvider(&h.app.App, &h.app.providersHost, "OpenAI", "https://api.openai.com/v1", llm.APIOpenAIResponses, "sk-root-vault-only", false); err != nil {
		t.Fatal(err)
	}
	setproviders.SaveProviderModel(&h.app.App, &h.app.providersHost, "openai", catalog.DefaultProviderModel("https://api.openai.com/v1", "gpt-5.4"), "")

	// 1. 验证 providers.json 零明文，credentials.json 仅含 v1: 密文，重载恢复原密钥。
	rawProviders, err := os.ReadFile(llm.ProvidersPath(h.app.DataDir))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawProviders), "sk-root-vault-only") {
		t.Fatalf("providers.json 绝不可含明文 apiKey：%s", string(rawProviders))
	}
	h.app.Providers = nil
	if err := setproviders.LoadProviders(&h.app.App, &h.app.providersHost); err != nil {
		t.Fatalf("loadProviders failed: %v", err)
	}
	if len(h.app.Providers) != 1 || h.app.Providers[0].APIKey != "sk-root-vault-only" {
		t.Fatalf("Vault 重载应恢复密钥：%+v", h.app.Providers)
	}

	// 2. 验证模型编辑器中「图像生成」与「视觉输入」文案独立，不再重复显示两个「视觉输入」。
	h.app.Settings.SettingsSection = state.SecModels
	h.app.Settings.SettingsOpen = true
	setproviders.SelectSettingsProvider(&h.app.App, "openai")
	h.app.Settings.SettingsModels.OpenModelModal(h.app.Providers[0], &h.app.Providers[0].Models[0])
	h.tester.Frame()
	h.settle()
	if !h.tester.HasText("图像生成") || !h.tester.HasText("视觉输入") {
		t.Fatal("模型编辑弹窗应分别展示「图像生成」与「视觉输入」独立开关文案")
	}

	// 3. 验证输入待提交 API Key 后点击「显示密钥」可安全预览不清空草稿，点「保存」加密落盘，点「清除已保存密钥」删除 Vault 密文。
	h.app.Settings.SettingsModels.ModelModal = nil
	h.app.Settings.SettingsModels.DraftAPIKey = "sk-draft-preview"
	h.tester.Frame()
	h.settle()
	if err := h.tester.Click("显示密钥"); err != nil {
		t.Fatalf("点击显示密钥失败：%v", err)
	}
	h.tester.Frame()
	h.settle()
	if !h.app.Settings.SettingsModels.ShowAPIKey || h.app.Settings.SettingsModels.DraftAPIKey != "sk-draft-preview" {
		t.Fatalf("点击小眼睛不应提前提交清空草稿：show=%v draft=%q", h.app.Settings.SettingsModels.ShowAPIKey, h.app.Settings.SettingsModels.DraftAPIKey)
	}
	if err := h.tester.Click("保存"); err != nil {
		t.Fatalf("点击保存新密钥失败：%v", err)
	}
	h.tester.Frame()
	h.settle()
	if h.app.Providers[0].APIKey != "sk-draft-preview" || h.app.Settings.SettingsModels.DraftAPIKey != "" {
		t.Fatalf("点击保存应更新密钥并清空草稿：key=%q draft=%q", h.app.Providers[0].APIKey, h.app.Settings.SettingsModels.DraftAPIKey)
	}

	if err := h.tester.Click("清除已保存密钥"); err != nil {
		t.Fatalf("点击清除已保存密钥失败：%v", err)
	}
	h.tester.Frame()
	h.settle()
	if h.app.Providers[0].APIKey != "" || h.app.Providers[0].HasKey {
		t.Fatalf("清除后运行时密钥应为空：%+v", h.app.Providers[0])
	}
	reloaded, err := providers.NewStore(h.app.DataDir).Load()
	if err != nil || len(reloaded) != 1 || reloaded[0].APIKey != "" {
		t.Fatalf("清除后 Vault 密文应已删除：%+v err=%v", reloaded, err)
	}
	assertCleanDialogTestSignals(t, h.tester)
}

type stubManagedChatGPTSource struct {
	mu      sync.Mutex
	enabled bool
	models  []llm.ProviderModel
}

func (s *stubManagedChatGPTSource) ID() string                    { return "com.plumeai.chatgpt" }
func (s *stubManagedChatGPTSource) SupportsFailureCallback() bool { return true }

func (s *stubManagedChatGPTSource) List() ([]llm.ProviderConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return []llm.ProviderConfig{{
		ID:                 providers.ChatGPTProviderID,
		Name:               "ChatGPT",
		API:                llm.APIOpenAIResponses,
		BaseURL:            providers.ChatGPTBaseURL,
		Enabled:            s.enabled,
		Models:             append([]llm.ProviderModel(nil), s.models...),
		Route:              llm.ProviderRouteChatGPTPlan,
		ManagedBy:          s.ID(),
		ReadOnlyConnection: true,
		HasKey:             true,
		TokenSource:        func(context.Context) (string, error) { return "access-tok", nil },
	}}, nil
}

func (s *stubManagedChatGPTSource) Save(p llm.ProviderConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.enabled = p.Enabled
	s.models = append([]llm.ProviderModel(nil), p.Models...)
	return nil
}

func (s *stubManagedChatGPTSource) Remove(string) error { return nil }

func (s *stubManagedChatGPTSource) OnFailure(providerID string, failure llm.Failure) (bool, error) {
	if providerID != providers.ChatGPTProviderID {
		return false, nil
	}
	if failure.Code != llm.FailureCodeProviderUsageLimit && failure.Code != llm.FailureCodeProviderNotEligible {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.enabled = false
	return true, nil
}

func drainNextUpdate(t *testing.T, h *settingsHarness) {
	t.Helper()
	select {
	case fn := <-h.updates:
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("等待后台托管供应商操作回主线程超时")
	}
}

func TestRootManagedChatGPTPlanReadOnlyAndAutoPause(t *testing.T) {
	h := newSettingsHarness(t)
	baseModel := catalog.DefaultProviderModel(providers.ChatGPTBaseURL, "gpt-5.4")
	baseModel.Name = "GPT-5.4"
	baseModel.Pricing = llm.ZeroPricing()
	src := &stubManagedChatGPTSource{
		enabled: true,
		models:  []llm.ProviderModel{baseModel},
	}
	reg := providers.NewRegistry(setproviders.EnsureProviderStore(&h.app.App))
	if err := reg.RegisterSource(src); err != nil {
		t.Fatal(err)
	}
	h.app.ProviderRegistry = reg
	setproviders.SyncPluginProviders(&h.app.App, &h.app.providersHost)

	// 验证外部插件 chatgpt-plan 模型进入全局列表且携带 route，增删模型写回插件源并强制全 0 定价。
	idx := h.app.ModelIndexByID("chatgpt/gpt-5.4")
	if idx < 0 || h.app.Models[idx].Route != llm.ProviderRouteChatGPTPlan {
		t.Fatalf("ChatGPT 订阅模型未携带 chatgpt-plan route：%+v", h.app.Models)
	}
	added := catalog.DefaultProviderModel(providers.ChatGPTBaseURL, "gpt-5.4-mini")
	added.Pricing = &llm.ModelPricing{Input: 99, Output: 199}
	if errMsg := setproviders.SaveProviderModel(&h.app.App, &h.app.providersHost, providers.ChatGPTProviderID, added, ""); errMsg != "" {
		t.Fatalf("为托管 ChatGPT 订阅通道添加模型失败：%s", errMsg)
	}
	drainNextUpdate(t, h)
	if h.app.ModelIndexByID("chatgpt/gpt-5.4-mini") < 0 {
		t.Fatal("添加的 ChatGPT 模型应进入全局模型列表")
	}
	if got := h.app.PluginProviders[0].Models[1].Pricing; got == nil || got.Input != 0 {
		t.Fatalf("ChatGPT 订阅模型必须强制全 0 定价：%+v", got)
	}
	setproviders.DeleteProviderModels(&h.app.App, &h.app.providersHost, providers.ChatGPTProviderID, []string{"gpt-5.4-mini"})
	drainNextUpdate(t, h)
	if h.app.ModelIndexByID("chatgpt/gpt-5.4-mini") >= 0 {
		t.Fatal("删除后 chatgpt/gpt-5.4-mini 应从列表移除")
	}

	// 验证设置页展示通用托管只读提示与托管插件 ID，不再渲染内置 ChatGPT 专属外链按钮。
	h.app.Settings.SettingsSection = state.SecModels
	h.app.Settings.SettingsOpen = true
	setproviders.SelectSettingsProvider(&h.app.App, providers.ChatGPTProviderID)
	h.tester.Frame()
	h.settle()
	if !h.tester.HasText("com.plumeai.chatgpt") {
		t.Fatalf("托管供应商设置页应显示托管插件 ID，texts=%v", h.tester.Texts())
	}

	// 验证运行期配额用尽错误经 Registry.NotifyFailure 自动暂停托管供应商并下线模型。
	setproviders.HandleTurnProviderFailure(&h.app.App, providers.ChatGPTProviderID, llm.Failure{
		Kind: llm.FailureFatal,
		Code: llm.FailureCodeProviderUsageLimit,
	})
	drainNextUpdate(t, h)
	if h.app.ModelIndexByID("chatgpt/gpt-5.4") >= 0 {
		t.Fatal("配额耗尽自动暂停后 chatgpt/gpt-5.4 应立即退出可用模型列表")
	}
	src.mu.Lock()
	stillEnabled := src.enabled
	src.mu.Unlock()
	if stillEnabled {
		t.Fatal("暂停状态应已写回托管插件源")
	}
	assertCleanDialogTestSignals(t, h.tester)
}

func TestRootMagpieToggleWritebackAndDisconnectRestoresOriginalDefault(t *testing.T) {
	h := newSettingsHarness(t)
	if err := magpie.Setup(h.app.DataDir); err != nil {
		t.Fatal(err)
	}
	if err := setproviders.AddProvider(&h.app.App, &h.app.providersHost, "OpenAI", "https://api.openai.com/v1", llm.APIOpenAIResponses, "k1", false); err != nil {
		t.Fatal(err)
	}
	setproviders.SaveProviderModel(&h.app.App, &h.app.providersHost, "openai", catalog.DefaultProviderModel("https://api.openai.com/v1", "gpt-5.4"), "")
	if err := setproviders.AddProvider(&h.app.App, &h.app.providersHost, "Anthropic", "https://api.anthropic.com", llm.APIAnthropicMessages, "k2", false); err != nil {
		t.Fatal(err)
	}
	setproviders.SaveProviderModel(&h.app.App, &h.app.providersHost, "anthropic", catalog.DefaultProviderModel("https://api.anthropic.com", "claude-sonnet-4-5"), "")

	// 用户原本选用的是排在第二位的 anthropic/claude-sonnet-4-5。
	setproviders.SetDefaultModelID(&h.app.App, &h.app.providersHost, "anthropic/claude-sonnet-4-5")

	gw := magpie.Gateway{
		Connected:    true,
		BaseURL:      "http://127.0.0.1:4321",
		APIKey:       "mg-key",
		DefaultModel: "company/gpt-5",
		Models:       []magpie.Model{{ID: "company/gpt-5", Name: "GPT-5", Context: 200000}},
	}
	if err := magpie.Write(h.app.DataDir, gw); err != nil {
		t.Fatal(err)
	}
	h.app.setGateway(gw)
	if h.app.Prefs.Model != "magpie/company/gpt-5" {
		t.Fatalf("接入 Magpie 后应切至 magpie/company/gpt-5，实际 %q", h.app.Prefs.Model)
	}

	// 停用 Magpie 应写回 magpie/credentials.json，模型退出列表，并自动恢复原默认模型 anthropic/claude-sonnet-4-5。
	setproviders.ToggleMagpieEnabled(&h.app.App, &h.app.providersHost, false)
	readBack, err := magpie.Read(h.app.DataDir)
	if err != nil || readBack.IsEnabled() {
		t.Fatalf("停用 Magpie 应持久化写回 credentials.json：%+v err=%v", readBack, err)
	}
	if h.app.ModelIndexByID("magpie/company/gpt-5") >= 0 {
		t.Fatal("停用 Magpie 后其模型不应出现在对话模型列表")
	}
	if h.app.Prefs.Model != "anthropic/claude-sonnet-4-5" {
		t.Fatalf("停用 Magpie 应恢复原默认模型 anthropic/claude-sonnet-4-5，实际 %q", h.app.Prefs.Model)
	}

	// 重新启用并手动切入 Magpie（验证 setDefaultModelID 持久化 PreMagpieModel），再断开 Magpie 恢复原默认模型。
	setproviders.ToggleMagpieEnabled(&h.app.App, &h.app.providersHost, true)
	setproviders.SetDefaultModelID(&h.app.App, &h.app.providersHost, "magpie/company/gpt-5")
	if h.app.Prefs.PreMagpieModel != "anthropic/claude-sonnet-4-5" {
		t.Fatalf("手动切入 Magpie 应持久化 PreMagpieModel，实际 %q", h.app.Prefs.PreMagpieModel)
	}
	// 验证重启顺序（bootstrapProvidersAndGateway）：重启期间 Magpie 断开时精准恢复 PreMagpieModel，仍连接时保留 magpie 模型。
	if err := magpie.Write(h.app.DataDir, gw); err != nil {
		t.Fatal(err)
	}
	h.app.setGateway(gw)
	setproviders.SetDefaultModelID(&h.app.App, &h.app.providersHost, "magpie/company/gpt-5")
	savedPrefs := h.app.Prefs

	// 场景 A：重启期间 Magpie 仍连接，bootstrapProvidersAndGateway 不应把模型覆盖成首项 openai/gpt-5.4。
	restartedConn := newSettingsApp(t, h.app.DataDir, savedPrefs, func(fn func()) { fn() })
	if err := setproviders.BootstrapProvidersAndGateway(&restartedConn.App, &restartedConn.providersHost); err != nil {
		t.Fatal(err)
	}
	if restartedConn.Prefs.Model != "magpie/company/gpt-5" {
		t.Fatalf("重启期间 Magpie 仍连接，模型应保留 magpie/company/gpt-5，实际 %q", restartedConn.Prefs.Model)
	}

	// 场景 B：重启期间 Magpie 已断开，bootstrapProvidersAndGateway 应跨重启精准恢复 PreMagpieModel。
	if err := magpie.Disconnect(h.app.DataDir); err != nil {
		t.Fatal(err)
	}
	restartedDisc := newSettingsApp(t, h.app.DataDir, savedPrefs, func(fn func()) { fn() })
	if err := setproviders.BootstrapProvidersAndGateway(&restartedDisc.App, &restartedDisc.providersHost); err != nil {
		t.Fatal(err)
	}
	if restartedDisc.Prefs.Model != "anthropic/claude-sonnet-4-5" || restartedDisc.Prefs.PreMagpieModel != "" {
		t.Fatalf("重启期间 Magpie 断开应跨重启恢复 anthropic/claude-sonnet-4-5：model=%q pre=%q",
			restartedDisc.Prefs.Model, restartedDisc.Prefs.PreMagpieModel)
	}
}
