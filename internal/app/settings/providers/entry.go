// entry.go 定义 providers 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package providers

import (
	"context"
	"net/http"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/providers"
	"plume/internal/core/providers/magpie"
	"plume/internal/infra/locales"
)

// Host 定义供应商管理包所需的最小跨大域回调契约，并持有本域运行态连接探测句柄。
type Host struct {
	EffectiveProjectImageModel        func(cwd string) string
	NotifyPopoutWindows               func()
	SetGateway                        func(gateway magpie.Gateway)
	SyncSessionModelAndEffortOnSwitch func()
	ExternalEngines                   *ExternalEngineSource

	// activeTests 仅在主线程读写，持有运行态连接探测的取消句柄与防竞态世代序号。
	activeTests *providerTestStore
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

type view struct {
	rt                  *state.Runtime
	signals             *kit.UISignals
	prefs               *state.Preferences
	settings            *state.SettingsUIState
	appHost             *state.HostBridgeState
	magpieFallback      *providers.MagpieFallbackTracker
	dataDir             *string
	gateway             *magpie.Gateway
	gatewayError        *string
	providers           *[]llm.ProviderConfig
	chatgptProviders    *[]llm.ProviderConfig
	pluginProviders     *[]llm.ProviderConfig
	chatgptAccountLabel *string
	providerStore       **providers.Store
	chatgptSource       **providers.ChatGPTSource
	providerRegistry    func() *providers.Registry
	providerHTTPClient  func() *http.Client
	openExternalURL     func() func(string) error
	models              *[]state.ComposerModel
	modelIdx            *int
	modelCatalogGen     *uint64
	newModel            func() state.ModelFactory
	newProviderModel    func() func(state.ComposerModel) agent.Model
	currentSessionCWD   func() string
	modelIndexByID      func(string) int
	savePreferences     func()
	pushToast           func(ui.Toast)
	drawActionSpinner   func(float32, s.Color)
	host                *Host
}

func newView(a *state.App, h *Host) *view {
	return &view{
		rt:                  a.RT,
		signals:             &a.Signals,
		prefs:               &a.Prefs,
		settings:            &a.Settings,
		appHost:             &a.Host,
		magpieFallback:      &a.MagpieFallback,
		dataDir:             &a.DataDir,
		gateway:             &a.Gateway,
		gatewayError:        &a.GatewayError,
		providers:           &a.Providers,
		chatgptProviders:    &a.ChatgptProviders,
		pluginProviders:     &a.PluginProviders,
		chatgptAccountLabel: &a.ChatgptAccountLabel,
		providerStore:       &a.ProviderStore,
		chatgptSource:       &a.ChatgptSource,
		providerRegistry:    func() *providers.Registry { return a.ProviderRegistry },
		providerHTTPClient:  func() *http.Client { return a.ProviderHTTPClient },
		openExternalURL:     func() func(string) error { return a.OpenExternalURL },
		models:              &a.Models,
		modelIdx:            &a.ModelIdx,
		modelCatalogGen:     &a.ModelCatalogGen,
		newModel:            func() state.ModelFactory { return a.NewModel },
		newProviderModel:    func() func(state.ComposerModel) agent.Model { return a.NewProviderModel },
		currentSessionCWD:   a.CurrentSessionCWD,
		modelIndexByID:      a.ModelIndexByID,
		savePreferences:     a.SavePreferences,
		pushToast:           a.PushToast,
		drawActionSpinner:   a.DrawActionSpinner,
		host:                h.orEmpty(),
	}
}

func (a *view) notifyPopoutWindows() {
	if a.host != nil && a.host.NotifyPopoutWindows != nil {
		a.host.NotifyPopoutWindows()
	}
}

func (a *view) syncSessionModelAndEffort() {
	if a.host != nil && a.host.SyncSessionModelAndEffortOnSwitch != nil {
		a.host.SyncSessionModelAndEffortOnSwitch()
	}
}

func AddProvider(a *state.App, h *Host, name, baseURL string, api llm.APIFormat, apiKey string, autoFetch bool) error {
	return newView(a, h).addProvider(name, baseURL, api, apiKey, autoFetch)
}

func AllDisplayProviders(a *state.App) []llm.ProviderConfig {
	return newView(a, nil).allDisplayProviders()
}

func ApplyFetchedModels(a *state.App, h *Host, providerID string, addIDs, removeIDs []string) {
	newView(a, h).applyFetchedModels(providerID, addIDs, removeIDs)
}

func BootstrapProvidersAndGateway(a *state.App, h *Host) error {
	return newView(a, h).bootstrapProvidersAndGateway()
}

// BuildProviderTestButton 渲染供应商连通性测试按钮，并透传 Host 以便 ChatGPT 失效重建后通知独立窗刷新。
func BuildProviderTestButton(a *state.App, h *Host, providerID string, testing, hasRes bool, res llm.ProviderTestResult, m locales.Messages, beforeTest func()) {
	newView(a, h).buildProviderTestButton(providerID, testing, hasRes, res, m, beforeTest)
}

func BuildProviderTestFeedback(a *state.App, providerID string, testing, hasRes bool, res llm.ProviderTestResult, m locales.Messages) {
	newView(a, nil).buildProviderTestFeedback(providerID, testing, hasRes, res, m)
}

func BuildFetchModelsButton(a *state.App, key string, fetching, disabled bool, m locales.Messages, onClick func()) {
	newView(a, nil).buildFetchModelsButton(key, fetching, disabled, m, onClick)
}

// BuildModelTestButton 渲染单模型测速按钮，并透传 Host 以便令牌失效重建模型后通知独立窗刷新。
func BuildModelTestButton(a *state.App, h *Host, key, providerID, modelID string, isImage, testing bool, m locales.Messages) {
	newView(a, h).buildModelTestButton(key, providerID, modelID, isImage, testing, m)
}

func BuildReadOnlyProviderConnectionCard(a *state.App, h *Host, prov llm.ProviderConfig, testing, hasTestRes bool, testRes llm.ProviderTestResult, m locales.Messages) {
	newView(a, h).buildReadOnlyProviderConnectionCard(prov, testing, hasTestRes, testRes, m)
}

// CancelProviderTest 在主线程取消指定供应商或单模型的进行中连接探测，并清理测试态标记。
func CancelProviderTest(a *state.App, h *Host, providerID, targetModelID string) {
	newView(a, h).cancelProviderTest(providerID, targetModelID)
}

// ClearProviderTestResult 在连接参数变更、清密钥或删除/断开供应商时取消进行中探测并清理过期结果。
func ClearProviderTestResult(a *state.App, h *Host, providerID string) {
	newView(a, h).clearProviderTestResult(providerID)
}

func ChatGPTBusy(a *state.App) bool {
	return newView(a, nil).chatGPTBusy()
}

func ChatgptDisplayProviders(a *state.App) []llm.ProviderConfig {
	return newView(a, nil).chatgptDisplayProviders()
}

func ClearProviderAPIKey(a *state.App, h *Host, providerID string) {
	newView(a, h).clearProviderAPIKey(providerID)
}

func ConfirmProviderImport(a *state.App, h *Host, chosen []llm.ProviderConfig) {
	newView(a, h).confirmProviderImport(chosen)
}

func CreateTurnModel(a *state.App, model state.ComposerModel) agent.Model {
	return newView(a, nil).createTurnModel(model)
}

func DeleteProvider(a *state.App, h *Host, id string) {
	newView(a, h).deleteProvider(id)
}

func DeleteProviderModels(a *state.App, h *Host, providerID string, modelIDs []string) {
	newView(a, h).deleteProviderModels(providerID, modelIDs)
}

func DisconnectMagpie(a *state.App, h *Host) {
	newView(a, h).disconnectMagpie()
}

func EffectiveImageModelID(a *state.App, h *Host) string {
	return newView(a, h).effectiveImageModelID()
}

func EnsureChatGPTSource(a *state.App) *providers.ChatGPTSource {
	return newView(a, nil).ensureChatGPTSource()
}

func EnsureProviderStore(a *state.App) *providers.Store {
	return newView(a, nil).ensureProviderStore()
}

func ExportProvidersFile(a *state.App) {
	newView(a, nil).exportProvidersFile()
}

func FindDisplayProvider(a *state.App, id string) *llm.ProviderConfig {
	return newView(a, nil).findDisplayProvider(id)
}

func HandleTurnProviderFailure(a *state.App, providerID string, err error) {
	newView(a, nil).handleTurnProviderFailure(providerID, err)
}

func ImageModels(a *state.App) []state.ComposerModel {
	return newView(a, nil).imageModels()
}

func LoadProviders(a *state.App, h *Host) error {
	return newView(a, h).loadProviders()
}

func OpenProviderImportPicker(a *state.App) {
	newView(a, nil).openProviderImportPicker()
}

func RebuildModels(a *state.App, h *Host) {
	newView(a, h).rebuildModels()
}

func RefreshChatGPTProviders(a *state.App, h *Host) {
	newView(a, h).refreshChatGPTProviders()
}

func RestorePreMagpieModel(a *state.App, h *Host) {
	newView(a, h).restorePreMagpieModel()
}

func RunProviderFetchModels(a *state.App, providerID string) {
	newView(a, nil).runProviderFetchModels(providerID)
}

// RunProviderTest 启动指定供应商或单模型的连接探测，并将运行句柄与世代序号登记在共享 Host 中。
func RunProviderTest(a *state.App, h *Host, providerID, targetModelID string) {
	newView(a, h).runProviderTest(providerID, targetModelID)
}

func SaveProviderModel(a *state.App, h *Host, providerID string, next llm.ProviderModel, origModelID string) string {
	return newView(a, h).saveProviderModel(providerID, next, origModelID)
}

func SelectSettingsProvider(a *state.App, id string) {
	newView(a, nil).selectSettingsProvider(id)
}

func SetDefaultModelID(a *state.App, h *Host, fullID string) {
	newView(a, h).setDefaultModelID(fullID)
}

func SetImageModelID(a *state.App, id string) {
	newView(a, nil).setImageModelID(id)
}

func StartChatGPTOAuth(a *state.App, h *Host) {
	newView(a, h).startChatGPTOAuth()
}

func StartModelCatalogSync(a *state.App, h *Host, ctx context.Context) {
	newView(a, h).startModelCatalogSync(ctx)
}

func ToggleMagpieEnabled(a *state.App, h *Host, enabled bool) {
	newView(a, h).toggleMagpieEnabled(enabled)
}

func UpdateModelCatalogNow(a *state.App, h *Host) {
	newView(a, h).updateModelCatalogNow()
}

func UpdateProvider(a *state.App, h *Host, id string, mutate func(*llm.ProviderConfig)) {
	newView(a, h).updateProvider(id, mutate)
}
