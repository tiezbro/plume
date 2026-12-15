// providers_runtime.go 管理多协议模型供应商的持久化读写、模型目录聚合、多协议客户端路由与增删改操作。
package providers

import (
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/llm/ops"
	"plume/internal/core/providers"
	"plume/internal/infra/locales"
)

const MagpieVirtualProviderID = "magpie"

// loadProviders 从数据目录经 Vault 加密加载自有供应商（绝不信任文件中的明文 apiKey）并刷新全局可用模型列表。
func (a *view) loadProviders() error {
	store := a.ensureProviderStore()
	if store == nil {
		return nil
	}
	a.refreshChatGPTProviders()
	loaded, err := store.Load()
	if loaded != nil || err == nil {
		*a.providers = loaded
		a.rebuildModels()
	}
	return err
}
func (a *view) persistProviders(list []llm.ProviderConfig) error {
	if store := a.ensureProviderStore(); store != nil {
		return store.Save(list)
	}
	return nil
}

// allDisplayProviders 返回设置页左侧展示的全部供应商：用户自有供应商 + ChatGPT 订阅通道 + 外部插件托管供应商 + Magpie 网关。
func (a *view) allDisplayProviders() []llm.ProviderConfig {
	chatgptList := a.chatgptDisplayProviders()
	pluginList := a.uniquePluginProviders(chatgptList)
	out := make([]llm.ProviderConfig, 0, len(*a.providers)+len(chatgptList)+len(pluginList)+1)
	out = append(out, (*a.providers)...)
	out = append(out, chatgptList...)
	out = append(out, pluginList...)
	if a.gateway.Connected || *a.gatewayError != "" {
		models := make([]llm.ProviderModel, 0, len(a.gateway.Models))
		for _, m := range a.gateway.Models {
			spec := providers.ResolveMagpieProviderModel(a.gateway.BaseURL, m)
			models = append(models, llm.ProviderModel{
				ModelID:          m.ID,
				Name:             spec.Name,
				ContextWindow:    spec.ContextWindow,
				MaxOutputTokens:  spec.MaxOutputTokens,
				SupportsThinking: true,
				ThinkingOptions:  spec.ThinkingOptions,
				SupportsImages:   true,
				SupportsTools:    true,
			})
		}
		name := strings.TrimSpace(a.gateway.Name)
		if name == "" {
			name = "Magpie"
		}
		api := llm.APIFormat(strings.TrimSpace(a.gateway.API))
		if !llm.IsValidAPIFormat(api) {
			api = llm.APIAnthropicMessages
		}
		out = append(out, llm.ProviderConfig{
			ID:        MagpieVirtualProviderID,
			Name:      name,
			API:       api,
			BaseURL:   a.gateway.BaseURL,
			APIKey:    a.gateway.APIKey,
			Enabled:   a.gateway.Connected && a.gateway.IsEnabled(),
			Models:    models,
			ManagedBy: "Magpie",
		})
	}
	return out
}

// rebuildModels 单向合成直连真 API 供应商模型（含 ChatGPT、真 API 插件与 Magpie 网关）及 AgentRegistry 外部引擎模型到全局 a.Models。
func (a *view) rebuildModels() {
	*a.models = nil
	seen := make(map[string]struct{})
	hostCaps := pluginapi.DefaultHarnessCapabilities()
	hostTools := pluginapi.AllNativeToolGroups()
	appendAll := func(items []state.ComposerModel) {
		for _, m := range items {
			if m.Id == "" {
				continue
			}
			if _, dup := seen[m.Id]; dup {
				continue
			}
			seen[m.Id] = struct{}{}
			*a.models = append(*a.models, m)
		}
	}
	chatgptList := a.chatgptDisplayProviders()
	appendAll(buildDirectProviderComposerModels(*a.providers, hostCaps, hostTools))
	appendAll(buildDirectProviderComposerModels(chatgptList, hostCaps, hostTools))
	appendAll(buildDirectProviderComposerModels(a.uniquePluginProviders(chatgptList), hostCaps, hostTools))
	appendAll(buildMagpieComposerModels(*a.gateway, hostCaps, hostTools))
	extModels, extPending := a.collectExternalEngineModels()
	appendAll(extModels)

	*a.modelIdx = a.modelIndexByID(a.prefs.Model)
	if *a.modelIdx < 0 && a.gateway.DefaultModel != "" && a.gateway.IsEnabled() {
		*a.modelIdx = a.modelIndexByID("magpie/" + a.gateway.DefaultModel)
	}
	if *a.modelIdx < 0 {
		*a.modelIdx = 0
	}
	if !extPending && len(*a.models) > 0 && a.prefs.Model != "" && a.prefs.Model != (*a.models)[*a.modelIdx].Id {
		a.prefs.Model = (*a.models)[*a.modelIdx].Id
	}
	*a.modelCatalogGen++
	a.notifyPopoutWindows()
	a.signals.Notify(kit.DomainSettings, kit.DomainComposer)
}

// createTurnModel 根据当前模型所属供应商与协议构造对应的直连真 API agent.Model 客户端。
// 非直连模型（如外部 own_models CLI 引擎）直接返回 nil，绝不误建 HTTP 客户端。
func (a *view) createTurnModel(model state.ComposerModel) agent.Model {
	if !model.EngineMeta().CanDirectAPI() {
		return nil
	}
	if model.ProviderID == MagpieVirtualProviderID || model.ManagedBy == "Magpie" {
		nm := a.newModel()
		if nm == nil {
			return nil
		}
		return nm(*a.gateway, model.ModelID)
	}
	if npm := a.newProviderModel(); npm != nil {
		return npm(model)
	}
	cfg := llm.ProviderConfig{
		ID:      model.ProviderID,
		Name:    model.Provider,
		API:     model.Api,
		BaseURL: model.BaseURL,
		APIKey:  model.ApiKey,
		Route:   model.Route,
		Enabled: true,
	}
	if model.ProviderID == providers.ChatGPTProviderID && model.ManagedBy == providers.ChatGPTPluginID &&
		model.Route == llm.ProviderRouteChatGPTPlan && strings.TrimRight(strings.TrimSpace(model.BaseURL), "/") == providers.ChatGPTBaseURL {
		if src := a.ensureChatGPTSource(); src != nil {
			cfg.TokenSource = src.OAuth().EnsureAccessToken
		}
	}
	return ops.NewProviderClient(cfg, model.ModelID, model.MaxOutputTokens, a.providerHTTPClient())
}

func (a *view) findUserProviderIndex(id string) int {
	for i := range *a.providers {
		if (*a.providers)[i].ID == id {
			return i
		}
	}
	return -1
}

func (a *view) findDisplayProvider(id string) *llm.ProviderConfig {
	all := a.allDisplayProviders()
	for i := range all {
		if all[i].ID == id {
			p := all[i]
			return &p
		}
	}
	return nil
}

func (a *view) addProvider(name, baseURL string, api llm.APIFormat, apiKey string, autoFetch bool) error {
	takenNames := make([]string, 0, len(*a.providers))
	for _, existing := range *a.providers {
		takenNames = append(takenNames, existing.Name)
	}
	p := llm.ProviderConfig{
		ID: llm.MakeProviderID(name, *a.providers), Name: llm.UniqueProviderName(takenNames, strings.TrimSpace(name)),
		API: api, BaseURL: strings.TrimSpace(baseURL), APIKey: strings.TrimSpace(apiKey), Enabled: true, Models: []llm.ProviderModel{},
	}
	clean, err := llm.ValidateProvider(p)
	if err != nil {
		return err
	}
	providers := append(append([]llm.ProviderConfig(nil), (*a.providers)...), clean)
	if err := a.persistProviders(providers); err != nil {
		return err
	}
	*a.providers = providers
	a.rebuildModels()
	a.selectSettingsProvider(clean.ID)
	if autoFetch {
		a.runProviderFetchModels(clean.ID)
	}
	return nil
}

func (a *view) updateProvider(id string, mutate func(*llm.ProviderConfig)) {
	if id == providers.ChatGPTProviderID {
		a.updateChatGPTProvider(mutate)
		return
	}
	idx := a.findUserProviderIndex(id)
	if idx < 0 {
		return
	}
	prev := (*a.providers)[idx]
	cand := prev
	mutate(&cand)
	clean, err := llm.ValidateProvider(cand)
	if err != nil {
		a.settings.SettingsModels.SaveError = err.Error()
		return
	}
	providers := append([]llm.ProviderConfig(nil), (*a.providers)...)
	providers[idx] = clean
	if err := a.persistProviders(providers); err != nil {
		a.settings.SettingsModels.SaveError = err.Error()
		return
	}
	*a.providers = providers
	a.settings.SettingsModels.SaveError = ""
	if clean.BaseURL != prev.BaseURL || clean.API != prev.API || clean.APIKey != prev.APIKey {
		a.clearProviderTestResult(id)
	}
	a.rebuildModels()
}

func (a *view) deleteProvider(id string) {
	if id == providers.ChatGPTProviderID {
		a.deleteChatGPTProvider()
		return
	}
	idx := a.findUserProviderIndex(id)
	if idx < 0 {
		return
	}
	providers := append([]llm.ProviderConfig(nil), (*a.providers)[:idx]...)
	providers = append(providers, (*a.providers)[idx+1:]...)
	if err := a.persistProviders(providers); err != nil {
		a.settings.SettingsModels.SaveError = err.Error()
		return
	}
	*a.providers = providers
	a.clearProviderTestResult(id)
	a.rebuildModels()
	next := ""
	if all := a.allDisplayProviders(); len(all) > 0 {
		next = all[0].ID
	}
	a.selectSettingsProvider(next)
}

func (a *view) saveProviderModel(providerID string, next llm.ProviderModel, origModelID string) string {
	if providerID == providers.ChatGPTProviderID {
		return a.saveChatGPTModel(next, origModelID)
	}
	idx := a.findUserProviderIndex(providerID)
	if idx < 0 {
		return locales.ProviderNotFound()
	}
	cand := (*a.providers)[idx]
	models := append([]llm.ProviderModel(nil), cand.Models...)
	replaced := false
	if origModelID != "" {
		for i := range models {
			if models[i].ModelID == origModelID {
				models[i] = next
				replaced = true
				break
			}
		}
	}
	if !replaced {
		models = append(models, next)
	}
	cand.Models = models
	clean, err := llm.ValidateProvider(cand)
	if err != nil {
		return err.Error()
	}
	providers := append([]llm.ProviderConfig(nil), (*a.providers)...)
	providers[idx] = clean
	if err := a.persistProviders(providers); err != nil {
		return err.Error()
	}
	*a.providers = providers
	if origModelID != "" && origModelID != next.ModelID {
		oldFull, newFull := providerID+"/"+origModelID, providerID+"/"+next.ModelID
		changedPref := false
		if a.prefs.Model == oldFull {
			a.prefs.Model, changedPref = newFull, true
		}
		if a.prefs.ImageModel == oldFull {
			a.prefs.ImageModel, changedPref = newFull, true
		}
		if changedPref {
			a.savePreferences()
		}
	}
	a.rebuildModels()
	if a.prefs.Model == "" && len(*a.models) > 0 {
		a.setDefaultModelID(providerID + "/" + next.ModelID)
	}
	return ""
}

func (a *view) deleteProviderModels(providerID string, modelIDs []string) {
	if providerID == providers.ChatGPTProviderID {
		a.deleteChatGPTModels(modelIDs)
		return
	}
	idx := a.findUserProviderIndex(providerID)
	if idx < 0 || len(modelIDs) == 0 {
		return
	}
	drop := make(map[string]bool, len(modelIDs))
	for _, id := range modelIDs {
		drop[id] = true
	}
	cand, kept := (*a.providers)[idx], make([]llm.ProviderModel, 0, len((*a.providers)[idx].Models))
	for _, m := range cand.Models {
		if !drop[m.ModelID] {
			kept = append(kept, m)
		}
	}
	cand.Models = kept
	clean, err := llm.ValidateProvider(cand)
	if err == nil {
		nextList := append([]llm.ProviderConfig(nil), (*a.providers)...)
		nextList[idx] = clean
		if err = a.persistProviders(nextList); err == nil {
			*a.providers = nextList
			a.rebuildModels()
			return
		}
	}
	a.settings.SettingsModels.SaveError = err.Error()
}
