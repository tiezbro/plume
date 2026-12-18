// providers_bridge.go 衔接桌面应用状态内核与 internal/core/providers：提供 Vault 加密存储懒初始化、
// 外部插件托管供应商同步与故障暂停、以及 Magpie 双向启停与断开流程。
package providers

import (
	"context"
	"errors"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/llm/anthropic"
	"plume/internal/core/llm/catalog"
	"plume/internal/core/llm/ops"
	"plume/internal/core/providers"
	"plume/internal/core/providers/magpie"
)

func (a *view) ensureProviderStore() *providers.Store {
	dataDir := a.app.DataDir
	if dataDir == "" {
		return nil
	}
	if a.app.ProviderStore == nil || a.app.ProviderStore.DataDir() != dataDir {
		a.app.ProviderStore = providers.NewStore(dataDir)
	}
	return a.app.ProviderStore
}

func (a *view) pluginDisplayProviders() []llm.ProviderConfig {
	return a.app.PluginProviders
}

func (a *view) uniquePluginProviders() []llm.ProviderConfig {
	plugs := a.pluginDisplayProviders()
	if len(plugs) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(a.app.Providers)+1)
	seen[MagpieVirtualProviderID] = true
	for _, p := range a.app.Providers {
		seen[p.ID] = true
	}
	var out []llm.ProviderConfig
	for _, p := range plugs {
		if p.ID != "" && !seen[p.ID] {
			seen[p.ID] = true
			out = append(out, p)
		}
	}
	return out
}

func (a *view) syncPluginProvidersFromRegistry() {
	reg := a.app.ProviderRegistry
	if reg == nil {
		a.app.PluginProviders = nil
		a.rebuildModels()
		return
	}
	var out []llm.ProviderConfig
	for _, p := range reg.Providers() {
		if strings.TrimSpace(p.ManagedBy) == "" {
			continue
		}
		if p.ID == MagpieVirtualProviderID {
			continue
		}
		out = append(out, p)
	}
	a.app.PluginProviders = out
	a.rebuildModels()
}

// SyncPluginProviders 将 providers.Registry 中已注册的外部插件托管供应商同步至主线程状态并重建模型目录。
func SyncPluginProviders(a *state.App, h *Host) {
	newView(a, h).syncPluginProvidersFromRegistry()
}

func (a *view) clearProviderAPIKey(providerID string) {
	idx := a.findUserProviderIndex(providerID)
	if idx < 0 {
		return
	}
	if store := a.ensureProviderStore(); store != nil {
		if err := store.ClearProviderKey(providerID); err != nil {
			a.app.Settings.SettingsModels.SaveError = err.Error()
			return
		}
	}
	a.app.Providers[idx].APIKey = ""
	a.app.Providers[idx].HasKey = false
	if a.app.Settings.SettingsModels.SelectedID == providerID {
		a.app.Settings.SettingsModels.DraftAPIKey = ""
		a.app.Settings.SettingsModels.ShowAPIKey = false
	}
	a.app.Settings.SettingsModels.SaveError = ""
	a.clearProviderTestResult(providerID)
	a.rebuildModels()
}

// applyFetchedModels 应用拉取弹窗的改动。被删的若是默认模型、又加了新的，默认换成新加的第一个（对齐 Electron applyChange）；
// 只删不加时由 rebuildModels 落到下一个可用的。
func (a *view) applyFetchedModels(providerID string, addIDs, removeIDs []string) {
	idx := a.findUserProviderIndex(providerID)
	if idx < 0 {
		return
	}
	removeSet := make(map[string]bool, len(removeIDs))
	for _, id := range removeIDs {
		removeSet[id] = true
	}
	lostDefault := a.app.Prefs.Model == ""
	cand := a.app.Providers[idx]
	kept := make([]llm.ProviderModel, 0, len(cand.Models)+len(addIDs))
	seen := map[string]bool{}
	for _, m := range cand.Models {
		if removeSet[m.ModelID] {
			if a.app.Prefs.Model == providerID+"/"+m.ModelID {
				lostDefault = true
			}
			continue
		}
		seen[m.ModelID] = true
		kept = append(kept, m)
	}
	added := []string{}
	for _, id := range addIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] || removeSet[id] {
			continue
		}
		seen[id] = true
		added = append(added, id)
		kept = append(kept, llm.ApplyImageModelDefaults(catalog.DefaultProviderModel(cand.BaseURL, id)))
	}
	cand.Models = kept
	clean, err := llm.ValidateProvider(cand)
	if err != nil {
		a.app.Settings.SettingsModels.SaveError = err.Error()
		return
	}
	list := append([]llm.ProviderConfig(nil), a.app.Providers...)
	list[idx] = clean
	if err := a.persistProviders(list); err != nil {
		a.app.Settings.SettingsModels.SaveError = err.Error()
		return
	}
	a.app.Providers = list
	a.rebuildModels()
	if lostDefault && len(added) > 0 {
		a.setDefaultModelID(providerID + "/" + added[0])
	}
}

func (a *view) handleTurnProviderFailure(providerID string, err error) {
	if err == nil {
		return
	}
	var fail llm.Failure
	if !errors.As(err, &fail) {
		return
	}
	a.handleManagedTurnFailure(providerID, fail)
}

// bootstrapProvidersAndGateway 按安全启动顺序先同步预读本地 Magpie 网关，再加载供应商并重建模型列表。
// 这样重启期间若 Magpie 仍连接则保留原选中模型不被覆写；若重启期间 Magpie 已断开则精确恢复 PreMagpieModel。
func (a *view) bootstrapProvidersAndGateway() error {
	wasMagpie := strings.HasPrefix(a.app.Prefs.Model, "magpie/")
	if a.app.DataDir != "" {
		gw, err := magpie.Read(a.app.DataDir)
		if err != nil {
			a.app.GatewayError = err.Error()
		} else {
			a.app.GatewayError = ""
			a.app.Gateway = gw
		}
	}
	loadErr := a.loadProviders()
	if !a.app.Gateway.Connected && wasMagpie {
		a.restorePreMagpieModel()
	}
	return loadErr
}

func (a *view) restorePreMagpieModel() {
	avail := make([]providers.ModelRef, 0, len(a.app.Models))
	for _, m := range a.app.Models {
		avail = append(avail, providers.ModelRef{ProviderID: m.ProviderID, ModelID: m.ModelID})
	}
	restored := false
	if prev, ok := a.app.MagpieFallback.ResolveAfterDisconnect(avail); ok {
		prevID := prev.ProviderID + "/" + prev.ModelID
		if idx := a.app.ModelIndexByID(prevID); idx >= 0 {
			a.app.ModelIdx = idx
			a.app.Prefs.Model = prevID
			restored = true
		}
	}
	if restored || a.app.Prefs.PreMagpieModel != "" {
		a.app.Prefs.PreMagpieModel = ""
		a.app.SavePreferences()
	}
}

func (a *view) toggleMagpieEnabled(enabled bool) {
	if !a.app.Gateway.Connected {
		return
	}
	wasMagpieModel := strings.HasPrefix(a.app.Prefs.Model, "magpie/")
	v := enabled
	next := a.app.Gateway
	next.Enabled = &v
	if a.app.DataDir != "" {
		if err := magpie.Write(a.app.DataDir, next); err != nil {
			a.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
			return
		}
	}
	a.app.Gateway = next
	a.rebuildModels()
	if !enabled && wasMagpieModel {
		a.restorePreMagpieModel()
		a.syncSessionModelAndEffort()
	}
}

// AnthropicModel 根据 Magpie 网关协议与模型元数据构造直连对话模型客户端，默认走 Anthropic Messages 协议。
func AnthropicModel(gateway magpie.Gateway, modelID string) agent.Model {
	gm := magpie.Model{ID: modelID}
	for _, item := range gateway.Models {
		if item.ID == modelID {
			gm = item
			break
		}
	}
	maxOut := providers.ResolveMagpieProviderModel(gateway.BaseURL, gm).MaxOutputTokens
	if api := llm.APIFormat(gateway.API); api == llm.APIOpenAIResponses || api == llm.APIOpenAIChat {
		return ops.NewProviderClient(llm.ProviderConfig{
			ID:      MagpieVirtualProviderID,
			Name:    "Magpie",
			API:     api,
			BaseURL: gateway.BaseURL,
			APIKey:  gateway.APIKey,
			Enabled: true,
		}, modelID, maxOut, nil)
	}
	// Magpie 网关统一翻译 Chat Completions、Responses 与 Anthropic Messages，未显式指定 OpenAI 协议时默认走 Messages。
	return anthropic.NewAnthropic(anthropic.AnthropicConfig{
		BaseURL:   gateway.BaseURL,
		APIKey:    gateway.APIKey,
		Model:     modelID,
		Provider:  MagpieVirtualProviderID,
		MaxTokens: maxOut,
	})
}

func (a *view) setGateway(gateway magpie.Gateway) {
	wasMagpieModel := strings.HasPrefix(a.app.Prefs.Model, "magpie/")
	a.app.Gateway = gateway
	if gateway.Connected && gateway.IsEnabled() && gateway.DefaultModel != "" && gateway.DefaultModel != a.app.Prefs.MagpieDefault {
		if prev := ParseModelRefString(a.app.Prefs.Model); prev.ProviderID != "" && prev.ProviderID != state.MagpieVirtualProviderID {
			a.app.MagpieFallback.RememberBeforeMagpie(prev)
			a.app.Prefs.PreMagpieModel = prev.ProviderID + "/" + prev.ModelID
		}
		a.app.Prefs.MagpieDefault = gateway.DefaultModel
		a.app.Prefs.Model = "magpie/" + gateway.DefaultModel
		a.app.SavePreferences()
	}
	if !gateway.Connected {
		a.rebuildModels()
		if wasMagpieModel {
			a.restorePreMagpieModel()
		}
		a.syncSessionModelAndEffort()
		return
	}
	a.rebuildModels()
	a.syncSessionModelAndEffort()
	a.app.Signals.Notify(kit.DomainComposer, kit.DomainSettings, kit.DomainChat)
}

func (a *view) resolveComposerModelPricing(model state.ComposerModel) *llm.ModelPricing {
	return resolveModelPricing(model.Id, a.allDisplayProviders())
}

func resolveModelPricing(modelKey string, provs []llm.ProviderConfig) *llm.ModelPricing {
	key := strings.TrimSpace(modelKey)
	if key == "" {
		return nil
	}
	var providerID, modelID string
	if idx := strings.Index(key, "/"); idx >= 0 {
		providerID = key[:idx]
		modelID = key[idx+1:]
	} else {
		modelID = key
	}
	// ChatGPT 订阅套餐固定零费用计价，即使后续退出登录移除该供应商也不回落到按量目录价。
	if providerID == "chatgpt" {
		return llm.ZeroPricing()
	}

	var matchedBaseURL string
	for _, p := range provs {
		if providerID != "" && p.ID != providerID {
			continue
		}
		for _, m := range p.Models {
			if m.ModelID == modelID || p.ID+"/"+m.ModelID == key {
				if m.Pricing != nil {
					return m.Pricing
				}
				if matchedBaseURL == "" {
					matchedBaseURL = p.BaseURL
				}
			}
		}
	}
	// 第二轮不限 providerID，兼容历史消息只写了裸 modelID 或更换了 providerID 的场景。
	for _, p := range provs {
		for _, m := range p.Models {
			if m.ModelID == modelID || m.ModelID == key {
				if m.Pricing != nil {
					return m.Pricing
				}
				if matchedBaseURL == "" {
					matchedBaseURL = p.BaseURL
				}
			}
		}
	}
	if entry, ok := catalog.CatalogModelFor(matchedBaseURL, modelID); ok {
		return catalog.CatalogPricing(entry.Model)
	}
	return nil
}

func (a *view) disconnectMagpie() {
	if a.app.DataDir != "" {
		if err := magpie.Disconnect(a.app.DataDir); err != nil {
			a.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
			return
		}
	}
	a.clearProviderTestResult(MagpieVirtualProviderID)
	a.app.GatewayError = ""
	if a.host != nil && a.host.SetGateway != nil {
		a.host.SetGateway(magpie.Gateway{})
	} else {
		a.setGateway(magpie.Gateway{})
	}
	a.notifyPopoutWindows()
}

func (a *view) selectSettingsProvider(id string) {
	if a.app.Settings.SettingsModels.SelectedID == id {
		return
	}
	st := &a.app.Settings.SettingsModels
	st.SelectedID, st.Renaming, st.SaveError, st.FetchError = id, false, "", ""
	st.SelectingModels, st.SelectedModels, st.RowMenuModelID = false, nil, ""
	st.SyncEditorDraft(a.findDisplayProvider(id))
	a.app.Signals.Notify(kit.DomainSettings)
}

func ParseModelRefString(fullID string) providers.ModelRef {
	providerID, modelID, ok := strings.Cut(strings.TrimSpace(fullID), "/")
	if !ok || providerID == "" || modelID == "" {
		return providers.ModelRef{}
	}
	return providers.ModelRef{ProviderID: providerID, ModelID: modelID}
}

// ResolveTurnModel 严格限定仅从直连真 API 模型（EngineModelMode == host_models，即 EngineMeta().CanDirectAPI()，含 Magpie）
// 解析并构造可执行对话模型实例；绝不匹配或误调无 HTTP 端点的外部 CLI 引擎。
func ResolveTurnModel(a *state.App, want string) (agent.Model, string) {
	if a == nil {
		return nil, ""
	}
	picked, ok := pickDirectAPITurnModel(a, want)
	if !ok {
		return nil, ""
	}
	model := newView(a, nil).createTurnModel(picked)
	if model == nil {
		return nil, ""
	}
	return model, picked.Id
}

// RunTextCompletion 以禁重试非思考模式执行一次纯文本模型补全并返回文本与 token 用量。
func RunTextCompletion(ctx context.Context, model agent.Model, system string, msgs []llm.Message, maxTokens int) (text string, inTok, outTok int, err error) {
	noRetry := llm.NoRetryPolicy()
	var reply llm.Message
	if rich, ok := model.(agent.RichModel); ok {
		reply, err = rich.StreamWithOptions(ctx, msgs, llm.StreamOptions{System: system, Thinking: llm.ThinkingOff, MaxTokens: maxTokens, Retry: &noRetry}, llm.StreamCallbacks{})
	} else {
		reply, err = model.Stream(ctx, msgs, func(string) {})
	}
	if reply.Usage != nil {
		inTok, outTok = reply.Usage.Input, reply.Usage.Output
	}
	return reply.Text(), inTok, outTok, err
}

// ResolveImageModelEndpoint 解析指定或默认生效的图像生成模型对应供应商端点与密钥。
func ResolveImageModelEndpoint(a *state.App, h *Host, want string) (baseURL, apiKey, modelID string) {
	if a == nil {
		return "", "", ""
	}
	v := newView(a, h)
	w := strings.TrimSpace(want)
	if w == "" {
		w = v.effectiveImageModelID()
	}
	for _, p := range v.allDisplayProviders() {
		if !p.Enabled {
			continue
		}
		for _, md := range p.Models {
			if llm.IsImageModel(md) && (w == "" || w == p.ID+"/"+md.ModelID || w == md.ModelID) {
				return p.BaseURL, p.APIKey, md.ModelID
			}
		}
	}
	return "", "", ""
}
