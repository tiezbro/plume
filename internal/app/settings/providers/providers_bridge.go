// providers_bridge.go 衔接桌面应用状态内核与 internal/core/providers：提供 Vault 加密存储懒初始化、
// ChatGPT 订阅通道接入/故障暂停、Magpie 双向启停/断开以及旧版 ~/.plume 只读重加密导入。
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
	"plume/internal/core/llm/catalog"
	"plume/internal/core/providers"
	"plume/internal/core/providers/magpie"
	"plume/internal/infra/locales"
)

func (a *view) ensureProviderStore() *providers.Store {
	if a.DataDir == "" {
		return nil
	}
	if a.ProviderStore == nil || a.ProviderStore.DataDir() != a.DataDir {
		a.ProviderStore = providers.NewStore(a.DataDir)
		a.ChatgptSource = nil
		a.ChatgptProviders = nil
	}
	return a.ProviderStore
}

func (a *view) ensureChatGPTSource() *providers.ChatGPTSource {
	st := a.ensureProviderStore()
	if st == nil {
		return nil
	}
	if a.ChatgptSource == nil {
		mgr := providers.NewChatGPTOAuthManager(providers.ChatGPTOAuthConfig{
			DataDir:     a.DataDir,
			Vault:       st.Vault(),
			HTTPClient:  a.ProviderHTTPClient,
			OpenBrowser: a.openOAuthBrowserURL,
		})
		a.ChatgptSource = providers.NewChatGPTSource(mgr)
	}
	return a.ChatgptSource
}

// refreshChatGPTProviders 从加密盘面刷新内存态 ChatGPT 订阅供应商快照，避免 UI 每帧同步读盘解密。
func (a *view) refreshChatGPTProviders() {
	src := a.ensureChatGPTSource()
	if src == nil {
		a.ChatgptProviders = nil
		a.ChatgptAccountLabel = ""
		return
	}
	list, err := src.List()
	if err != nil || len(list) == 0 {
		a.ChatgptProviders = nil
		a.ChatgptAccountLabel = ""
		return
	}
	a.ChatgptProviders = list
	a.refreshChatGPTAccountLabel()
}

func (a *view) chatgptDisplayProviders() []llm.ProviderConfig {
	return a.ChatgptProviders
}

func (a *view) pluginDisplayProviders() []llm.ProviderConfig {
	return a.PluginProviders
}

func (a *view) uniquePluginProviders(chatgptList []llm.ProviderConfig) []llm.ProviderConfig {
	plugs := a.pluginDisplayProviders()
	if len(plugs) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(a.Providers)+len(chatgptList)+1)
	seen[MagpieVirtualProviderID] = true
	for _, p := range a.Providers {
		seen[p.ID] = true
	}
	for _, p := range chatgptList {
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
	if a.ProviderRegistry == nil {
		a.PluginProviders = nil
		a.rebuildModels()
		return
	}
	var out []llm.ProviderConfig
	for _, p := range a.ProviderRegistry.Providers() {
		if strings.TrimSpace(p.ManagedBy) == "" {
			continue
		}
		if p.ID == MagpieVirtualProviderID || p.ID == providers.ChatGPTProviderID {
			continue
		}
		out = append(out, p)
	}
	a.PluginProviders = out
	a.rebuildModels()
}

// SyncPluginProviders 将 providers.Registry 中已注册的外部插件托管供应商同步至主线程状态并重建模型目录。
func SyncPluginProviders(a *state.App, h *Host) {
	(&view{App: a, host: h.orEmpty()}).syncPluginProvidersFromRegistry()
}

func (a *view) clearProviderAPIKey(providerID string) {
	idx := a.findUserProviderIndex(providerID)
	if idx < 0 {
		return
	}
	if store := a.ensureProviderStore(); store != nil {
		if err := store.ClearProviderKey(providerID); err != nil {
			a.Settings.SettingsModels.SaveError = err.Error()
			return
		}
	}
	a.Providers[idx].APIKey = ""
	a.Providers[idx].HasKey = false
	if a.Settings.SettingsModels.SelectedID == providerID {
		a.Settings.SettingsModels.DraftAPIKey = ""
		a.Settings.SettingsModels.ShowAPIKey = false
	}
	a.Settings.SettingsModels.SaveError = ""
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
	lostDefault := a.Prefs.Model == ""
	cand := a.Providers[idx]
	kept := make([]llm.ProviderModel, 0, len(cand.Models)+len(addIDs))
	seen := map[string]bool{}
	for _, m := range cand.Models {
		if removeSet[m.ModelID] {
			if a.Prefs.Model == providerID+"/"+m.ModelID {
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
		a.Settings.SettingsModels.SaveError = err.Error()
		return
	}
	list := append([]llm.ProviderConfig(nil), a.Providers...)
	list[idx] = clean
	if err := a.persistProviders(list); err != nil {
		a.Settings.SettingsModels.SaveError = err.Error()
		return
	}
	a.Providers = list
	a.rebuildModels()
	if lostDefault && len(added) > 0 {
		a.setDefaultModelID(providerID + "/" + added[0])
	}
}

func (a *view) handleTurnProviderFailure(providerID string, err error) {
	if err == nil {
		return
	}
	if providerID != providers.ChatGPTProviderID {
		if a.ProviderRegistry == nil || providerID == "" || providerID == MagpieVirtualProviderID {
			return
		}
		var fail llm.Failure
		if !errors.As(err, &fail) {
			return
		}
		if handled, nErr := a.ProviderRegistry.NotifyFailure(providerID, fail); nErr == nil && handled {
			a.syncPluginProvidersFromRegistry()
		}
		return
	}
	src := a.ensureChatGPTSource()
	if src == nil {
		return
	}
	var fail llm.Failure
	handled := false
	if errors.As(err, &fail) {
		var herr error
		handled, herr = src.OnFailure(providerID, fail)
		if herr != nil {
			handled = false
		}
	}
	// 无论是否由 OnFailure 暂停，还是由 EnsureAccessToken 遇到 invalid_grant/401 在盘面自动停用，均同步刷新内存快照与可用模型。
	prevEnabled := len(a.ChatgptProviders) > 0 && a.ChatgptProviders[0].Enabled
	prevLen := len(a.ChatgptProviders)
	a.refreshChatGPTProviders()
	nowEnabled := len(a.ChatgptProviders) > 0 && a.ChatgptProviders[0].Enabled
	if handled || prevLen != len(a.ChatgptProviders) || prevEnabled != nowEnabled {
		a.rebuildModels()
		if (prevEnabled && !nowEnabled) || handled {
			a.PushToast(ui.Toast{Title: locales.ProviderChatGPTPausedToast(), Type: "warning"})
		}
	}
}

// bootstrapProvidersAndGateway 按安全启动顺序先同步预读本地 Magpie 网关，再加载供应商并重建模型列表。
// 这样重启期间若 Magpie 仍连接则保留原选中模型不被覆写；若重启期间 Magpie 已断开则精确恢复 PreMagpieModel。
func (a *view) bootstrapProvidersAndGateway() error {
	wasMagpie := strings.HasPrefix(a.Prefs.Model, "magpie/")
	if a.DataDir != "" {
		gw, err := magpie.Read(a.DataDir)
		if err != nil {
			a.GatewayError = err.Error()
		} else {
			a.GatewayError = ""
			a.Gateway = gw
		}
	}
	loadErr := a.loadProviders()
	if !a.Gateway.Connected && wasMagpie {
		a.restorePreMagpieModel()
	}
	return loadErr
}

func (a *view) restorePreMagpieModel() {
	avail := make([]providers.ModelRef, 0, len(a.Models))
	for _, m := range a.Models {
		avail = append(avail, providers.ModelRef{ProviderID: m.ProviderID, ModelID: m.ModelID})
	}
	restored := false
	if prev, ok := a.MagpieFallback.ResolveAfterDisconnect(avail); ok {
		prevID := prev.ProviderID + "/" + prev.ModelID
		if idx := a.ModelIndexByID(prevID); idx >= 0 {
			a.ModelIdx = idx
			a.Prefs.Model = prevID
			restored = true
		}
	}
	if restored || a.Prefs.PreMagpieModel != "" {
		a.Prefs.PreMagpieModel = ""
		a.SavePreferences()
	}
}

func (a *view) toggleMagpieEnabled(enabled bool) {
	if !a.Gateway.Connected {
		return
	}
	wasMagpieModel := strings.HasPrefix(a.Prefs.Model, "magpie/")
	v := enabled
	next := a.Gateway
	next.Enabled = &v
	if a.DataDir != "" {
		if err := magpie.Write(a.DataDir, next); err != nil {
			a.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
			return
		}
	}
	a.Gateway = next
	a.rebuildModels()
	if !enabled && wasMagpieModel {
		a.restorePreMagpieModel()
		a.syncSessionModelAndEffort()
	}
}

func (a *view) disconnectMagpie() {
	if a.DataDir != "" {
		if err := magpie.Disconnect(a.DataDir); err != nil {
			a.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
			return
		}
	}
	a.clearProviderTestResult(MagpieVirtualProviderID)
	a.GatewayError = ""
	if a.host != nil && a.host.SetGateway != nil {
		a.host.SetGateway(magpie.Gateway{})
	}
	a.notifyPopoutWindows()
}

func (a *view) selectSettingsProvider(id string) {
	if a.Settings.SettingsModels.SelectedID == id {
		return
	}
	st := &a.Settings.SettingsModels
	st.SelectedID, st.Renaming, st.SaveError, st.FetchError = id, false, "", ""
	st.SelectingModels, st.SelectedModels, st.RowMenuModelID = false, nil, ""
	st.SyncEditorDraft(a.findDisplayProvider(id))
	a.Signals.Notify(kit.DomainSettings)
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
	model := (&view{App: a}).createTurnModel(picked)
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
	v := &view{App: a, host: h.orEmpty()}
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
