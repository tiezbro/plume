// entry.go 定义 models 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package models

import (
	"net/http"

	"github.com/egoist/mygo/ui"

	setcatalog "plume/internal/app/settings/catalog"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/providers"
	"plume/internal/core/providers/magpie"
	"plume/internal/infra/locales"
)

// Host 定义模型设置页与子弹窗所需的最小跨大域回调契约。
type Host struct {
	ToggleModelStar func(id string)
	Providers       *setproviders.Host
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

func (h *Host) catalogHost() *setcatalog.Host {
	if h == nil {
		return nil
	}
	return &setcatalog.Host{
		ToggleModelStar: h.ToggleModelStar,
		Providers:       h.Providers,
	}
}

type view struct {
	rt                  *state.Runtime
	signals             *kit.UISignals
	prefs               *state.Preferences
	settings            *state.SettingsUIState
	gateway             *magpie.Gateway
	gatewayError        *string
	dataDir             string
	chatgptAccountLabel func() string
	providersSlice      func() []llm.ProviderConfig
	chatgptProviders    func() []llm.ProviderConfig
	providerHTTPClient  func() *http.Client
	activeModel         func() (state.ComposerModel, bool)
	isModelStarred      func(string) bool
	savePreferences     func()
	pushToast           func(ui.Toast)

	allDisplayProviders                 func() []llm.ProviderConfig
	ensureProviderStore                 func() *providers.Store
	selectSettingsProvider              func(id string)
	chatGPTBusy                         func() bool
	startChatGPTOAuth                   func()
	updateModelCatalogNow               func()
	findDisplayProvider                 func(id string) *llm.ProviderConfig
	effectiveImageModelID               func() string
	updateProvider                      func(id string, mutate func(*llm.ProviderConfig))
	clearProviderAPIKey                 func(providerID string)
	buildProviderTestButton             func(providerID string, testing, hasRes bool, res llm.ProviderTestResult, m locales.Messages, beforeTest func())
	buildProviderTestFeedback           func(providerID string, testing, hasRes bool, res llm.ProviderTestResult, m locales.Messages)
	buildReadOnlyProviderConnectionCard func(prov llm.ProviderConfig, testing, hasTestRes bool, testRes llm.ProviderTestResult, m locales.Messages)
	toggleMagpieEnabled                 func(enabled bool)
	disconnectMagpie                    func()
	rebuildModels                       func()
	clearProviderTestResult             func(providerID string)
	buildFetchModelsButton              func(key string, fetching, disabled bool, m locales.Messages, onClick func())
	addProvider                         func(name, baseURL string, api llm.APIFormat, apiKey string, autoFetch bool) error
	deleteProvider                      func(id string)
	deleteProviderModels                func(providerID string, modelIDs []string)
	exportProvidersFile                 func()
	saveProviderModel                   func(providerID string, next llm.ProviderModel, origModelID string) string
	openProviderImportPicker            func()
	setImageModelID                     func(id string)
	setDefaultModelID                   func(fullID string)
	buildFetchModelsDialog              func(m locales.Messages)
	buildProviderImportDialog           func(m locales.Messages)
	buildProviderModelsSection          func(prov llm.ProviderConfig, m locales.Messages)
	buildModelCatalogFill               func(d *state.ModelEditorModalState, trimmedID func() string, onFilled func(), m locales.Messages)
	host                                *Host
}

func newView(a *state.App, h *Host) *view {
	host := h.orEmpty()
	provHost := host.Providers
	catHost := host.catalogHost()
	return &view{
		rt:                  a.RT,
		signals:             &a.Signals,
		prefs:               &a.Prefs,
		settings:            &a.Settings,
		gateway:             &a.Gateway,
		gatewayError:        &a.GatewayError,
		dataDir:             a.DataDir,
		chatgptAccountLabel: func() string { return a.ChatgptAccountLabel },
		providersSlice:      func() []llm.ProviderConfig { return a.Providers },
		chatgptProviders:    func() []llm.ProviderConfig { return a.ChatgptProviders },
		providerHTTPClient:  func() *http.Client { return a.ProviderHTTPClient },
		activeModel:         a.ActiveModel,
		isModelStarred:      a.IsModelStarred,
		savePreferences:     a.SavePreferences,
		pushToast:           a.PushToast,

		allDisplayProviders:    func() []llm.ProviderConfig { return setproviders.AllDisplayProviders(a) },
		ensureProviderStore:    func() *providers.Store { return setproviders.EnsureProviderStore(a) },
		selectSettingsProvider: func(id string) { setproviders.SelectSettingsProvider(a, id) },
		chatGPTBusy:            func() bool { return setproviders.ChatGPTBusy(a) },
		startChatGPTOAuth:      func() { setproviders.StartChatGPTOAuth(a, provHost) },
		updateModelCatalogNow:  func() { setproviders.UpdateModelCatalogNow(a, provHost) },
		findDisplayProvider:    func(id string) *llm.ProviderConfig { return setproviders.FindDisplayProvider(a, id) },
		effectiveImageModelID:  func() string { return setproviders.EffectiveImageModelID(a, provHost) },
		updateProvider: func(id string, mutate func(*llm.ProviderConfig)) {
			setproviders.UpdateProvider(a, provHost, id, mutate)
		},
		clearProviderAPIKey: func(providerID string) { setproviders.ClearProviderAPIKey(a, provHost, providerID) },
		buildProviderTestButton: func(providerID string, testing, hasRes bool, res llm.ProviderTestResult, m locales.Messages, beforeTest func()) {
			setproviders.BuildProviderTestButton(a, provHost, providerID, testing, hasRes, res, m, beforeTest)
		},
		buildProviderTestFeedback: func(providerID string, testing, hasRes bool, res llm.ProviderTestResult, m locales.Messages) {
			setproviders.BuildProviderTestFeedback(a, providerID, testing, hasRes, res, m)
		},
		buildReadOnlyProviderConnectionCard: func(prov llm.ProviderConfig, testing, hasTestRes bool, testRes llm.ProviderTestResult, m locales.Messages) {
			setproviders.BuildReadOnlyProviderConnectionCard(a, provHost, prov, testing, hasTestRes, testRes, m)
		},
		toggleMagpieEnabled:     func(enabled bool) { setproviders.ToggleMagpieEnabled(a, provHost, enabled) },
		disconnectMagpie:        func() { setproviders.DisconnectMagpie(a, provHost) },
		rebuildModels:           func() { setproviders.RebuildModels(a, provHost) },
		clearProviderTestResult: func(providerID string) { setproviders.ClearProviderTestResult(a, provHost, providerID) },
		buildFetchModelsButton: func(key string, fetching, disabled bool, m locales.Messages, onClick func()) {
			setproviders.BuildFetchModelsButton(a, key, fetching, disabled, m, onClick)
		},
		addProvider: func(name, baseURL string, api llm.APIFormat, apiKey string, autoFetch bool) error {
			return setproviders.AddProvider(a, provHost, name, baseURL, api, apiKey, autoFetch)
		},
		deleteProvider: func(id string) { setproviders.DeleteProvider(a, provHost, id) },
		deleteProviderModels: func(providerID string, modelIDs []string) {
			setproviders.DeleteProviderModels(a, provHost, providerID, modelIDs)
		},
		exportProvidersFile: func() { setproviders.ExportProvidersFile(a) },
		saveProviderModel: func(providerID string, next llm.ProviderModel, origModelID string) string {
			return setproviders.SaveProviderModel(a, provHost, providerID, next, origModelID)
		},
		openProviderImportPicker: func() { setproviders.OpenProviderImportPicker(a) },
		setImageModelID:          func(id string) { setproviders.SetImageModelID(a, id) },
		setDefaultModelID:        func(fullID string) { setproviders.SetDefaultModelID(a, provHost, fullID) },
		buildFetchModelsDialog:   func(m locales.Messages) { setcatalog.BuildFetchModelsDialog(a, catHost, m) },
		buildProviderImportDialog: func(m locales.Messages) {
			setcatalog.BuildProviderImportDialog(a, catHost, m)
		},
		buildProviderModelsSection: func(prov llm.ProviderConfig, m locales.Messages) {
			setcatalog.BuildProviderModelsSection(a, catHost, prov, m)
		},
		buildModelCatalogFill: func(d *state.ModelEditorModalState, trimmedID func() string, onFilled func(), m locales.Messages) {
			setcatalog.BuildModelCatalogFill(a, catHost, d, trimmedID, onFilled, m)
		},
		host: host,
	}
}

// BuildModelsPage 渲染「设置 › 模型」主页面。
func BuildModelsPage(a *state.App, h *Host, m locales.Messages) {
	newView(a, h).buildModelsPage(m)
}

// BuildSettingsModelsOverlays 渲染模型设置页相关的全部锚点菜单与模态弹窗。
func BuildSettingsModelsOverlays(a *state.App, h *Host) {
	newView(a, h).buildSettingsModelsOverlays()
}
