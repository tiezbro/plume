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
)

const MagpieVirtualProviderID = "magpie"

// loadProviders 从数据目录经 Vault 加密加载自有供应商（绝不信任文件中的明文 apiKey）并刷新全局可用模型列表。
func (a *view) loadProviders() error {
	store := a.ensureProviderStore()
	if store == nil {
		return nil
	}
	loaded, err := store.Load()
	if loaded != nil || err == nil {
		a.app.Providers = loaded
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

// allDisplayProviders 返回设置页左侧展示的全部供应商：用户自有供应商 + 外部插件托管供应商 + Magpie 网关。
func (a *view) allDisplayProviders() []llm.ProviderConfig {
	pluginList := a.uniquePluginProviders()
	out := make([]llm.ProviderConfig, 0, len(a.app.Providers)+len(pluginList)+1)
	out = append(out, a.app.Providers...)
	out = append(out, pluginList...)
	if a.app.Gateway.Connected || a.app.GatewayError != "" {
		models := make([]llm.ProviderModel, 0, len(a.app.Gateway.Models))
		for _, m := range a.app.Gateway.Models {
			spec := providers.ResolveMagpieProviderModel(a.app.Gateway.BaseURL, m)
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
		name := strings.TrimSpace(a.app.Gateway.Name)
		if name == "" {
			name = "Magpie"
		}
		api := llm.APIFormat(strings.TrimSpace(a.app.Gateway.API))
		if !llm.IsValidAPIFormat(api) {
			api = llm.APIAnthropicMessages
		}
		out = append(out, llm.ProviderConfig{
			ID:        MagpieVirtualProviderID,
			Name:      name,
			API:       api,
			BaseURL:   a.app.Gateway.BaseURL,
			APIKey:    a.app.Gateway.APIKey,
			Enabled:   a.app.Gateway.Connected && a.app.Gateway.IsEnabled(),
			Models:    models,
			ManagedBy: "Magpie",
		})
	}
	return out
}

// rebuildModels 单向合成直连真 API 供应商模型（含外部插件供应商与 Magpie 网关）及 AgentRegistry 外部引擎模型到全局 a.Models。
func (a *view) rebuildModels() {
	a.app.Models = nil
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
			a.app.Models = append(a.app.Models, m)
		}
	}
	appendAll(buildDirectProviderComposerModels(a.app.Providers, hostCaps, hostTools))
	appendAll(buildDirectProviderComposerModels(a.uniquePluginProviders(), hostCaps, hostTools))
	appendAll(buildMagpieComposerModels(a.app.Gateway, hostCaps, hostTools))
	extModels, extPending := a.collectExternalEngineModels()
	appendAll(extModels)

	a.app.ModelIdx = a.app.ModelIndexByID(a.app.Prefs.Model)
	if a.app.ModelIdx < 0 && a.app.Gateway.DefaultModel != "" && a.app.Gateway.IsEnabled() {
		a.app.ModelIdx = a.app.ModelIndexByID("magpie/" + a.app.Gateway.DefaultModel)
	}
	if a.app.ModelIdx < 0 {
		a.app.ModelIdx = 0
	}
	if !extPending && len(a.app.Models) > 0 && a.app.Prefs.Model != "" && a.app.Prefs.Model != a.app.Models[a.app.ModelIdx].Id {
		a.app.Prefs.Model = a.app.Models[a.app.ModelIdx].Id
	}
	a.app.ModelCatalogGen++
	a.notifyPopoutWindows()
	a.app.Signals.Notify(kit.DomainSettings, kit.DomainComposer)
}

// createTurnModel 根据当前模型所属供应商与协议构造对应的直连真 API agent.Model 客户端。
// 非直连模型（如外部 own_models CLI 引擎）直接返回 nil，绝不误建 HTTP 客户端。
func (a *view) createTurnModel(model state.ComposerModel) agent.Model {
	if !model.EngineMeta().CanDirectAPI() {
		return nil
	}
	if model.ProviderID == MagpieVirtualProviderID || model.ManagedBy == "Magpie" {
		nm := a.app.NewModel
		if nm == nil {
			return nil
		}
		return nm(a.app.Gateway, model.ModelID)
	}
	if npm := a.app.NewProviderModel; npm != nil {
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
	a.attachManagedTokenSource(&cfg, model.ManagedBy)
	return ops.NewProviderClient(cfg, model.ModelID, model.MaxOutputTokens, a.app.ProviderHTTPClient)
}

func (a *view) findUserProviderIndex(id string) int {
	for i := range a.app.Providers {
		if a.app.Providers[i].ID == id {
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
	takenNames := make([]string, 0, len(a.app.Providers))
	for _, existing := range a.app.Providers {
		takenNames = append(takenNames, existing.Name)
	}
	p := llm.ProviderConfig{
		ID: llm.MakeProviderID(name, a.app.Providers), Name: llm.UniqueProviderName(takenNames, strings.TrimSpace(name)),
		API: api, BaseURL: strings.TrimSpace(baseURL), APIKey: strings.TrimSpace(apiKey), Enabled: true, Models: []llm.ProviderModel{},
	}
	clean, err := llm.ValidateProvider(p)
	if err != nil {
		return err
	}
	providers := append(append([]llm.ProviderConfig(nil), a.app.Providers...), clean)
	if err := a.persistProviders(providers); err != nil {
		return err
	}
	a.app.Providers = providers
	a.rebuildModels()
	a.selectSettingsProvider(clean.ID)
	if autoFetch {
		a.runProviderFetchModels(clean.ID)
	}
	return nil
}

func (a *view) updateProvider(id string, mutate func(*llm.ProviderConfig)) {
	idx := a.findUserProviderIndex(id)
	if idx < 0 {
		a.updateManagedProvider(id, mutate)
		return
	}
	prev := a.app.Providers[idx]
	cand := prev
	mutate(&cand)
	clean, err := llm.ValidateProvider(cand)
	if err != nil {
		a.app.Settings.SettingsModels.SaveError = err.Error()
		return
	}
	providers := append([]llm.ProviderConfig(nil), a.app.Providers...)
	providers[idx] = clean
	if err := a.persistProviders(providers); err != nil {
		a.app.Settings.SettingsModels.SaveError = err.Error()
		return
	}
	a.app.Providers = providers
	a.app.Settings.SettingsModels.SaveError = ""
	if clean.BaseURL != prev.BaseURL || clean.API != prev.API || clean.APIKey != prev.APIKey {
		a.clearProviderTestResult(id)
	}
	a.rebuildModels()
}

func (a *view) deleteProvider(id string) {
	idx := a.findUserProviderIndex(id)
	if idx < 0 {
		a.deleteManagedProvider(id)
		return
	}
	providers := append([]llm.ProviderConfig(nil), a.app.Providers[:idx]...)
	providers = append(providers, a.app.Providers[idx+1:]...)
	if err := a.persistProviders(providers); err != nil {
		a.app.Settings.SettingsModels.SaveError = err.Error()
		return
	}
	a.app.Providers = providers
	a.clearProviderTestResult(id)
	a.rebuildModels()
	next := ""
	if all := a.allDisplayProviders(); len(all) > 0 {
		next = all[0].ID
	}
	a.selectSettingsProvider(next)
}

func (a *view) saveProviderModel(providerID string, next llm.ProviderModel, origModelID string) string {
	idx := a.findUserProviderIndex(providerID)
	if idx < 0 {
		return a.saveManagedProviderModel(providerID, next, origModelID)
	}
	cand := a.app.Providers[idx]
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
	providers := append([]llm.ProviderConfig(nil), a.app.Providers...)
	providers[idx] = clean
	if err := a.persistProviders(providers); err != nil {
		return err.Error()
	}
	a.app.Providers = providers
	if origModelID != "" && origModelID != next.ModelID {
		oldFull, newFull := providerID+"/"+origModelID, providerID+"/"+next.ModelID
		changedPref := false
		if a.app.Prefs.Model == oldFull {
			a.app.Prefs.Model, changedPref = newFull, true
		}
		if a.app.Prefs.ImageModel == oldFull {
			a.app.Prefs.ImageModel, changedPref = newFull, true
		}
		if changedPref {
			a.app.SavePreferences()
		}
	}
	a.rebuildModels()
	if a.app.Prefs.Model == "" && len(a.app.Models) > 0 {
		a.setDefaultModelID(providerID + "/" + next.ModelID)
	}
	return ""
}

func (a *view) deleteProviderModels(providerID string, modelIDs []string) {
	idx := a.findUserProviderIndex(providerID)
	if idx < 0 {
		a.deleteManagedProviderModels(providerID, modelIDs)
		return
	}
	if len(modelIDs) == 0 {
		return
	}
	drop := make(map[string]bool, len(modelIDs))
	for _, id := range modelIDs {
		drop[id] = true
	}
	cand, kept := a.app.Providers[idx], make([]llm.ProviderModel, 0, len(a.app.Providers[idx].Models))
	for _, m := range cand.Models {
		if !drop[m.ModelID] {
			kept = append(kept, m)
		}
	}
	cand.Models = kept
	clean, err := llm.ValidateProvider(cand)
	if err == nil {
		nextList := append([]llm.ProviderConfig(nil), a.app.Providers...)
		nextList[idx] = clean
		if err = a.persistProviders(nextList); err == nil {
			a.app.Providers = nextList
			a.rebuildModels()
			return
		}
	}
	a.app.Settings.SettingsModels.SaveError = err.Error()
}
