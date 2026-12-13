// entry.go 定义 providers 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package providers

import (
	"context"

	"plume/internal/app/state"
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
	*state.App
	host *Host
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
	return (&view{App: a, host: h.orEmpty()}).addProvider(name, baseURL, api, apiKey, autoFetch)
}

func AllDisplayProviders(a *state.App) []llm.ProviderConfig {
	return (&view{App: a}).allDisplayProviders()
}

func ApplyFetchedModels(a *state.App, h *Host, providerID string, addIDs, removeIDs []string) {
	(&view{App: a, host: h.orEmpty()}).applyFetchedModels(providerID, addIDs, removeIDs)
}

func BootstrapProvidersAndGateway(a *state.App, h *Host) error {
	return (&view{App: a, host: h.orEmpty()}).bootstrapProvidersAndGateway()
}

// BuildProviderTestButton 渲染供应商连通性测试按钮，并透传 Host 以便 ChatGPT 失效重建后通知独立窗刷新。
func BuildProviderTestButton(a *state.App, h *Host, providerID string, testing, hasRes bool, res llm.ProviderTestResult, m locales.Messages, beforeTest func()) {
	(&view{App: a, host: h.orEmpty()}).buildProviderTestButton(providerID, testing, hasRes, res, m, beforeTest)
}

func BuildProviderTestFeedback(a *state.App, providerID string, testing, hasRes bool, res llm.ProviderTestResult, m locales.Messages) {
	(&view{App: a}).buildProviderTestFeedback(providerID, testing, hasRes, res, m)
}

func BuildFetchModelsButton(a *state.App, key string, fetching, disabled bool, m locales.Messages, onClick func()) {
	(&view{App: a}).buildFetchModelsButton(key, fetching, disabled, m, onClick)
}

// BuildModelTestButton 渲染单模型测速按钮，并透传 Host 以便令牌失效重建模型后通知独立窗刷新。
func BuildModelTestButton(a *state.App, h *Host, key, providerID, modelID string, isImage, testing bool, m locales.Messages) {
	(&view{App: a, host: h.orEmpty()}).buildModelTestButton(key, providerID, modelID, isImage, testing, m)
}

func BuildReadOnlyProviderConnectionCard(a *state.App, h *Host, prov llm.ProviderConfig, testing, hasTestRes bool, testRes llm.ProviderTestResult, m locales.Messages) {
	(&view{App: a, host: h.orEmpty()}).buildReadOnlyProviderConnectionCard(prov, testing, hasTestRes, testRes, m)
}

// CancelProviderTest 在主线程取消指定供应商或单模型的进行中连接探测，并清理测试态标记。
func CancelProviderTest(a *state.App, h *Host, providerID, targetModelID string) {
	(&view{App: a, host: h.orEmpty()}).cancelProviderTest(providerID, targetModelID)
}

// ClearProviderTestResult 在连接参数变更、清密钥或删除/断开供应商时取消进行中探测并清理过期结果。
func ClearProviderTestResult(a *state.App, h *Host, providerID string) {
	(&view{App: a, host: h.orEmpty()}).clearProviderTestResult(providerID)
}

func ChatGPTBusy(a *state.App) bool {
	return (&view{App: a}).chatGPTBusy()
}

func ChatgptDisplayProviders(a *state.App) []llm.ProviderConfig {
	return (&view{App: a}).chatgptDisplayProviders()
}

func ClearProviderAPIKey(a *state.App, h *Host, providerID string) {
	(&view{App: a, host: h.orEmpty()}).clearProviderAPIKey(providerID)
}

func ConfirmProviderImport(a *state.App, h *Host, chosen []llm.ProviderConfig) {
	(&view{App: a, host: h.orEmpty()}).confirmProviderImport(chosen)
}

func CreateTurnModel(a *state.App, model state.ComposerModel) agent.Model {
	return (&view{App: a}).createTurnModel(model)
}

func DeleteProvider(a *state.App, h *Host, id string) {
	(&view{App: a, host: h.orEmpty()}).deleteProvider(id)
}

func DeleteProviderModels(a *state.App, h *Host, providerID string, modelIDs []string) {
	(&view{App: a, host: h.orEmpty()}).deleteProviderModels(providerID, modelIDs)
}

func DisconnectMagpie(a *state.App, h *Host) {
	(&view{App: a, host: h.orEmpty()}).disconnectMagpie()
}

func EffectiveImageModelID(a *state.App, h *Host) string {
	return (&view{App: a, host: h.orEmpty()}).effectiveImageModelID()
}

func EnsureChatGPTSource(a *state.App) *providers.ChatGPTSource {
	return (&view{App: a}).ensureChatGPTSource()
}

func EnsureProviderStore(a *state.App) *providers.Store {
	return (&view{App: a}).ensureProviderStore()
}

func ExportProvidersFile(a *state.App) {
	(&view{App: a}).exportProvidersFile()
}

func FindDisplayProvider(a *state.App, id string) *llm.ProviderConfig {
	return (&view{App: a}).findDisplayProvider(id)
}

func HandleTurnProviderFailure(a *state.App, providerID string, err error) {
	(&view{App: a}).handleTurnProviderFailure(providerID, err)
}

func ImageModels(a *state.App) []state.ComposerModel {
	return (&view{App: a}).imageModels()
}

func LoadProviders(a *state.App, h *Host) error {
	return (&view{App: a, host: h.orEmpty()}).loadProviders()
}

func OpenProviderImportPicker(a *state.App) {
	(&view{App: a}).openProviderImportPicker()
}

func RebuildModels(a *state.App, h *Host) {
	(&view{App: a, host: h.orEmpty()}).rebuildModels()
}

func RefreshChatGPTProviders(a *state.App, h *Host) {
	(&view{App: a, host: h.orEmpty()}).refreshChatGPTProviders()
}

func RestorePreMagpieModel(a *state.App, h *Host) {
	(&view{App: a, host: h.orEmpty()}).restorePreMagpieModel()
}

func RunProviderFetchModels(a *state.App, providerID string) {
	(&view{App: a}).runProviderFetchModels(providerID)
}

// RunProviderTest 启动指定供应商或单模型的连接探测，并将运行句柄与世代序号登记在共享 Host 中。
func RunProviderTest(a *state.App, h *Host, providerID, targetModelID string) {
	(&view{App: a, host: h.orEmpty()}).runProviderTest(providerID, targetModelID)
}

func SaveProviderModel(a *state.App, h *Host, providerID string, next llm.ProviderModel, origModelID string) string {
	return (&view{App: a, host: h.orEmpty()}).saveProviderModel(providerID, next, origModelID)
}

func SelectSettingsProvider(a *state.App, id string) {
	(&view{App: a}).selectSettingsProvider(id)
}

func SetDefaultModelID(a *state.App, h *Host, fullID string) {
	(&view{App: a, host: h.orEmpty()}).setDefaultModelID(fullID)
}

func SetImageModelID(a *state.App, id string) {
	(&view{App: a}).setImageModelID(id)
}

func StartChatGPTOAuth(a *state.App, h *Host) {
	(&view{App: a, host: h.orEmpty()}).startChatGPTOAuth()
}

func StartModelCatalogSync(a *state.App, h *Host, ctx context.Context) {
	(&view{App: a, host: h.orEmpty()}).startModelCatalogSync(ctx)
}

func ToggleMagpieEnabled(a *state.App, h *Host, enabled bool) {
	(&view{App: a, host: h.orEmpty()}).toggleMagpieEnabled(enabled)
}

func UpdateModelCatalogNow(a *state.App, h *Host) {
	(&view{App: a, host: h.orEmpty()}).updateModelCatalogNow()
}

func UpdateProvider(a *state.App, h *Host, id string, mutate func(*llm.ProviderConfig)) {
	(&view{App: a, host: h.orEmpty()}).updateProvider(id, mutate)
}
