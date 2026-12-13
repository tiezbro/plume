// settings.go 定义设置弹窗、字体、项目分层、存储及模型供应商编辑模态框状态模型。
package state

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/prefs"
	"plume/internal/core/llm"
	"plume/internal/core/llm/catalog"
	"plume/internal/core/llm/transfer"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
)

// settingsUIState 封装设置浮层、已归档列表检索选择与存储统计状态。
type SettingsUIState struct {
	SettingsOpen                  bool
	SettingsSection               SettingsSectionID
	SettingsScroll                *ui.ScrollState
	SettingsGeneralActive         bool
	SettingsPersonalizationActive bool
	SettingsCommandsActive        bool
	SettingsOverlay               SettingsOverlayState
	SettingsModels                SettingsModelsState
	OpenAtLoginState              bool
	OpenAtLoginLoaded             bool
	RetryOpenKind                 llm.FailureKind
	ProjectLayers                 ProjectLayersState
	ColorPickerKey                string
	ColorPickerAnchors            map[string]*ui.Element
	AppearanceFonts               AppearanceFontsState

	ArchivedQuery          string
	ArchivedProjectFilter  string
	ArchivedExpandedGroups map[string]bool
	ArchivedSelectMode     bool
	ArchivedSelected       map[string]bool
	ArchivedClearConfirm   bool
	ArchivedClearBusy      bool
	ArchivedScroll         *ui.ScrollState
	ArchivedCacheValid     bool
	ArchivedCacheSig       uint64
	ArchivedCacheCount     int
	ArchivedAllCount       int
	ArchivedFiltered       []session.Summary

	StorageStats          session.StorageStats
	StorageLoaded         bool
	StorageLoading        bool
	StoragePurgeBusy      bool
	StorageDateStart      string
	StorageDateEnd        string
	StorageDateErr        string
	StorageDatePickerOpen bool
	StorageRangeBusy      bool

	Reactive *SettingsReactiveSignals
}

// SettingsSectionID 标识设置弹窗左侧导航的各个分组。
type SettingsSectionID string

// 设置弹窗各分组 ID 常量。
const (
	SecAppearance      SettingsSectionID = "appearance"      // 外观与主题
	SecGeneral         SettingsSectionID = "general"         // 常规与项目配置层
	SecPersonalization SettingsSectionID = "personalization" // 个性化（全局指令、语气、身份预设）
	SecModels          SettingsSectionID = "models"          // 模型与供应商
	SecDefaultModels   SettingsSectionID = "default-models"  // 默认模型（对话、生图、标题、记忆与侧边聊天）
	SecAgents          SettingsSectionID = "agents"          // 智能体与子智能体配置
	SecCommands        SettingsSectionID = "commands"        // 自定义斜杠命令
	SecPlugins         SettingsSectionID = "plugins"         // 内置与外部插件管理
	SecHooks           SettingsSectionID = "hooks"           // Claude 兼容钩子
	SecWebSearch       SettingsSectionID = "web-search"      // 网页搜索源与密钥
	SecIndex           SettingsSectionID = "index"           // 符号索引库与 LSP 概览
	SecMemory          SettingsSectionID = "memory"          // 长期记忆（用户与项目）
	SecScripts         SettingsSectionID = "scripts"         // 项目脚本
	SecWorktree        SettingsSectionID = "worktree"        // Git 工作树
	SecHosting         SettingsSectionID = "hosting"         // 代码托管（拉取请求）
	SecBrowser         SettingsSectionID = "browser"         // 内置浏览器
	SecUsage           SettingsSectionID = "usage"           // 使用统计
	SecStorage         SettingsSectionID = "storage"         // 本地存储与清理
	SecArchived        SettingsSectionID = "archived"        // 已归档会话
	SecAbout           SettingsSectionID = "about"           // 关于与更新
)

type AppearanceFontsState struct {
	ProbeStarted    bool
	Probed          bool
	ProbedSig       *ui.Signal[bool]
	AllFamilies     map[string]bool // lower-case family name -> installed
	ExtraMono       []string
	CodeCustomOpen  bool
	UiFontEditing   bool
	UiFontDraft     string
	UiFontHandle    ui.Element
	CodeFontEditing bool
	CodeFontDraft   string
	CodeFontHandle  ui.Element
}

// EnsureProbedSignal 惰性返回本机等宽字体探测完成信号，避免探测完成误触发代码预览卡重建。
func (s *AppearanceFontsState) EnsureProbedSignal() *ui.Signal[bool] {
	if s.ProbedSig == nil {
		s.ProbedSig = ui.NewSignal(s.Probed)
	}
	return s.ProbedSig
}

type ProviderAddModalState struct {
	Name      string
	Api       llm.APIFormat
	BaseURL   string
	ApiKey    string
	ShowKey   bool
	AutoFetch bool
	ErrText   string
	NameH     ui.Element
	UrlH      ui.Element
	KeyH      ui.Element
}

// modelEditorModalState 是新建/编辑模型弹窗的草稿。base 是被编辑的原模型：表单不展示的字段（思考档位、生图标记）原样带回。
// storedPricing 是表单这组价格对应的完整价格记录（目录填入的带阶梯和来源，或已保存的）；
// 价格框与 pricesAtStore 不再一致时它作废，保存时按表单数字存成手动价格。
type ModelEditorModalState struct {
	ProviderID       string
	BaseURL          string
	OrigModelID      string // 空表示新建
	Base             llm.ProviderModel
	ModelID          string
	LastModelID      string
	Name             string
	ContextWindow    string
	MaxOutputTokens  string
	SupportsThinking bool
	ThinkingOptions  []llm.ThinkingOption
	SupportsImages   bool
	SupportsTools    bool
	ImageOutput      bool
	ImageTouched     bool
	Prices           [4]string // 输入、输出、缓存命中、缓存写入
	PricesAtStore    [4]string
	StoredPricing    *llm.ModelPricing
	CatalogQuery     string
	CatalogScroll    *ui.ScrollState
	BodyScroll       *ui.ScrollState
	ErrText          string
	IdH              ui.Element
	NameH            ui.Element
	CtxH             ui.Element
	OutH             ui.Element
	CatalogH         ui.Element
}

type FetchModelsModalState struct {
	ProviderID string
	Listed     []string
	Custom     []string
	Search     string
	Unchecked  map[string]bool
	Scroll     *ui.ScrollState
	SearchH    ui.Element
}

type ProviderImportModalState struct {
	Preview  transfer.ProviderImportPreview
	Selected map[string]bool
	Scroll   *ui.ScrollState
}

type ProviderDeleteConfirmState struct {
	ProviderID, ProviderName string
	ModelCount               int
}
type ModelDeleteConfirmState struct {
	ProviderID string
	ModelIDs   []string
}

// settingsModelsState 保存模型设置页选中供应商、表单草稿、异步测速/拉取态与子弹窗状态。
type SettingsModelsState struct {
	SelectedID string

	DraftForID   string
	DraftName    string
	DraftBaseURL string
	DraftAPIKey  string
	ShowAPIKey   bool
	Renaming     bool
	RenameH      ui.Element
	UrlH         ui.Element
	KeyH         ui.Element
	SaveError    string

	ProviderListScroll *ui.ScrollState
	EditorScroll       *ui.ScrollState

	SelectingModels bool
	SelectedModels  map[string]bool

	TestingProviders    map[string]bool
	ProviderTestResults map[string]llm.ProviderTestResult
	TestingModels       map[string]bool
	ModelTestResults    map[string]llm.ProviderTestResult
	TestElapsedTick     *ui.Signal[uint64]
	FetchingProviders   map[string]bool
	FetchError          string

	UpdatingCatalog bool
	CatalogResult   *catalog.CatalogSyncResult

	TransferMenuOpen   bool
	TransferBtnH       ui.Element
	ChatgptAuthorizing bool
	ChatgptDeleting    bool
	RowMenuModelID     string
	RowMenuProviderID  string
	RowMenuHandles     map[string]*ui.Element
	AddModal           *ProviderAddModalState
	ModelModal         *ModelEditorModalState
	FetchModal         *FetchModelsModalState
	ImportModal        *ProviderImportModalState
	DeleteProviderConf *ProviderDeleteConfirmState
	DeleteModelsConf   *ModelDeleteConfirmState
	ExportConfirm      bool
}

func (s *SettingsModelsState) SyncEditorDraft(p *llm.ProviderConfig) {
	if s.RowMenuHandles != nil {
		clear(s.RowMenuHandles)
	}
	s.DraftForID = ""
	s.DraftName = ""
	s.DraftBaseURL = ""
	s.DraftAPIKey = ""
	s.ShowAPIKey = false
	if p != nil {
		s.DraftForID = p.ID
		s.DraftName = p.Name
		s.DraftBaseURL = p.BaseURL
	}
}
func (s *SettingsModelsState) EnsureTestElapsedTick() *ui.Signal[uint64] {
	if s.TestElapsedTick == nil {
		s.TestElapsedTick = ui.NewSignal(uint64(0))
	}
	return s.TestElapsedTick
}
func (s *SettingsModelsState) OpenAddModal() {
	s.AddModal = &ProviderAddModalState{Api: llm.APIOpenAIChat, AutoFetch: true}
}

func (s *SettingsModelsState) OpenModelModal(provider llm.ProviderConfig, m *llm.ProviderModel) {
	base := llm.DefaultModelLimits
	if m != nil {
		base = *m
	}
	d := &ModelEditorModalState{
		ProviderID:       provider.ID,
		BaseURL:          provider.BaseURL,
		Base:             base,
		ModelID:          base.ModelID,
		LastModelID:      base.ModelID,
		Name:             base.Name,
		ContextWindow:    strconv.Itoa(base.ContextWindow),
		MaxOutputTokens:  strconv.Itoa(base.MaxOutputTokens),
		SupportsThinking: base.SupportsThinking,
		ThinkingOptions:  llm.DecodeThinkingOptions(base.ThinkingOptions),
		SupportsImages:   base.SupportsImages,
		SupportsTools:    base.SupportsTools,
		ImageOutput:      llm.IsImageModel(base),
		ImageTouched:     base.ImageOutput != nil,
	}
	if m != nil {
		d.OrigModelID = m.ModelID
	}
	d.SetStoredPricing(base.Pricing)
	s.ModelModal = d
}

// setStoredPricing 把一份完整价格记录填进价格框，并记下此刻的框值用来判断之后有没有被改过。
func (d *ModelEditorModalState) SetStoredPricing(pricing *llm.ModelPricing) {
	d.StoredPricing = pricing
	d.Prices = [4]string{}
	if pricing != nil {
		d.Prices = [4]string{FormatPrice(&pricing.Input), FormatPrice(&pricing.Output), FormatPrice(pricing.CacheRead), FormatPrice(pricing.CacheWrite)}
	}
	d.PricesAtStore = d.Prices
}

func FormatPrice(v *float64) string {
	if v == nil {
		return ""
	}
	return strconv.FormatFloat(*v, 'f', -1, 64)
}
func (s *SettingsModelsState) OpenFetchModal(providerID string, listed []string) {
	s.FetchModal = &FetchModelsModalState{ProviderID: providerID, Listed: append([]string(nil), listed...), Unchecked: map[string]bool{}}
}
func (s *SettingsModelsState) OpenImportModal(preview transfer.ProviderImportPreview) {
	sel := make(map[string]bool, len(preview.Entries))
	for _, e := range preview.Entries {
		sel[e.Provider.ID] = true
	}
	s.ImportModal = &ProviderImportModalState{Preview: preview, Selected: sel}
}
func (s *SettingsModelsState) RowMenuHandleFor(providerID, modelID string) *ui.Element {
	if s.RowMenuHandles == nil {
		s.RowMenuHandles = map[string]*ui.Element{}
	}
	key := providerID + "/" + modelID
	if h, ok := s.RowMenuHandles[key]; ok {
		return h
	}
	var h ui.Element
	s.RowMenuHandles[key] = &h
	return &h
}

// HasSettingsModelsOverlay 判断模型设置子页是否存在展开中的菜单或子弹窗。
func (a *App) HasSettingsModelsOverlay() bool {
	st := &a.Settings.SettingsModels
	return st.TransferMenuOpen || st.RowMenuModelID != "" || st.AddModal != nil ||
		st.ModelModal != nil || st.FetchModal != nil || st.ImportModal != nil ||
		st.DeleteProviderConf != nil ||
		st.DeleteModelsConf != nil || st.ExportConfirm
}

// settingsOverlayState 追踪设置浮层的打开边沿与初始焦点落位，避免散落字段堆入 app。
// focusStage 采用两帧延迟（1=等待 coreOverlay 记录打开前焦点，2=把焦点切到当前选中章节），
// 确保 MyGo 的 openOverlay 先保存原焦点，关闭设置时能自动归还给打开前的控件。
type SettingsOverlayState struct {
	WasOpen               bool
	FocusStage            uint8
	SuppressBackdropPress bool
}

type ProjectLayerCard struct {
	Name string
	Cfg  project.ProjectConfig
}

type ProjectLayersState struct {
	Loaded, Loading bool
	Gen             int
	Sig             uint64
	Items           []ProjectLayerCard
}

// SettingsNavItem 与 SettingsNavGroup 定义设置侧栏及命令面板共享的静态导航分组元数据。
type SettingsNavItem struct {
	ID    SettingsSectionID
	Label func(locales.Messages) string
	Icon  *ui.SVG
}

type SettingsNavGroup struct {
	ID    string
	Title func(locales.Messages) string
	Items []SettingsNavItem
}

var SettingsNavGroups = []SettingsNavGroup{
	{ID: "basic", Title: func(m locales.Messages) string { return m.SettingsNavGroupBasic() }, Items: []SettingsNavItem{
		{ID: SecGeneral, Label: func(m locales.Messages) string { return m.SettingsNavGeneral() }, Icon: icons.Settings2},
		{ID: SecAppearance, Label: func(m locales.Messages) string { return m.SettingsNavAppearance() }, Icon: icons.Palette},
		{ID: SecModels, Label: func(m locales.Messages) string { return m.SettingsNavModels() }, Icon: icons.Layers},
		{ID: SecDefaultModels, Label: func(m locales.Messages) string { return m.SettingsNavDefaultModels() }, Icon: icons.Sliders},
		{ID: SecPersonalization, Label: func(m locales.Messages) string { return m.SettingsNavPersonalization() }, Icon: icons.Sparkles},
		{ID: SecMemory, Label: func(m locales.Messages) string { return m.SettingsNavMemory() }, Icon: icons.Brain},
	}},
	{ID: "agent", Title: func(m locales.Messages) string { return m.SettingsNavGroupAgent() }, Items: []SettingsNavItem{
		{ID: SecAgents, Label: func(m locales.Messages) string { return m.SettingsNavAgents() }, Icon: icons.Bot},
		{ID: SecCommands, Label: func(m locales.Messages) string { return m.SettingsNavCommands() }, Icon: icons.SquareTerminal},
		{ID: SecHooks, Label: func(m locales.Messages) string { return m.SettingsNavHooks() }, Icon: icons.Webhook},
		{ID: SecWebSearch, Label: func(m locales.Messages) string { return m.SettingsNavWebSearch() }, Icon: icons.Globe},
		{ID: SecIndex, Label: func(m locales.Messages) string { return m.SettingsNavIndex() }, Icon: icons.Code2},
		{ID: SecBrowser, Label: func(m locales.Messages) string { return m.SettingsNavBrowser() }, Icon: icons.Compass},
		{ID: SecPlugins, Label: func(m locales.Messages) string { return m.SettingsNavPlugins() }, Icon: icons.Box},
	}},
	{ID: "vcs", Title: func(m locales.Messages) string { return m.SettingsNavGroupVCS() }, Items: []SettingsNavItem{
		{ID: SecScripts, Label: func(m locales.Messages) string { return m.SettingsNavScripts() }, Icon: icons.PlayOutline},
		{ID: SecWorktree, Label: func(m locales.Messages) string { return m.SettingsNavWorktree() }, Icon: icons.GitFork},
		{ID: SecHosting, Label: func(m locales.Messages) string { return m.SettingsNavHosting() }, Icon: icons.GitPullRequestArrow},
	}},
	{ID: "data", Title: func(m locales.Messages) string { return m.SettingsNavGroupData() }, Items: []SettingsNavItem{
		{ID: SecUsage, Label: func(m locales.Messages) string { return m.SettingsNavUsage() }, Icon: icons.BarChart3},
		{ID: SecStorage, Label: func(m locales.Messages) string { return m.SettingsNavStorage() }, Icon: icons.HardDrive},
	}},
	{ID: "about", Title: func(m locales.Messages) string { return m.SettingsNavGroupAbout() }, Items: []SettingsNavItem{
		{ID: SecAbout, Label: func(m locales.Messages) string { return m.SettingsNavAbout() }, Icon: icons.Info},
		{ID: SecArchived, Label: func(m locales.Messages) string { return m.SettingsNavArchived() }, Icon: icons.Archive},
	}},
}

// SettingsReactiveSignals 持有设置弹窗壳层、外观、通用偏好与默认模型热路径的细粒度主线程响应式信号。
// 仅在首次访问时按当前快照惰性分配，所有写回严格做值相等守卫，保证切换任意单项开关时零无关重算与零整页重建。
type SettingsReactiveSignals struct {
	Open            *ui.Signal[bool]
	Section         *ui.Signal[SettingsSectionID]
	ColorPickerKey  *ui.Signal[string]
	RetryOpenKind   *ui.Signal[llm.FailureKind]
	PluginDetailRev *ui.Signal[uint64]

	AppearanceRev    *ui.Signal[uint64]
	Theme            *ui.Signal[string]
	ModeColors       *ui.Signal[prefs.AppearanceColorsSnap]
	ModePrefs        *ui.Signal[prefs.AppearanceModeSnap]
	FontSize         *ui.Signal[float32]
	FontSmoothing    *ui.Signal[bool]
	Vibrancy         *ui.Signal[bool]
	DiffMarkers      *ui.Signal[string]
	WideChat         *ui.Signal[bool]
	TodoPosition     *ui.Signal[string]
	RunningIndicator *ui.Signal[string]
	ReduceMotion     *ui.Signal[string]
	UsePointerCursor *ui.Signal[bool]
	CodeStyle        *ui.Signal[prefs.CodeAppearanceSnap]

	GeneralRev               *ui.Signal[uint64]
	AutoTitle                *ui.Signal[bool]
	ShowThinking             *ui.Signal[bool]
	ThinkingEffort           *ui.Signal[string]
	PermissionMode           *ui.Signal[string]
	CollapseProjectOnArchive *ui.Signal[bool]
	SplitViewEnabled         *ui.Signal[bool]
	NativeUIEnabled          *ui.Signal[bool]
	Notifications            *ui.Signal[bool]
	KeepAwake                *ui.Signal[bool]
	OpenAtLogin              *ui.Signal[bool]
	PreferredEditor          *ui.Signal[string]
	ChatWorkspaceRoot        *ui.Signal[string]
	RetryRev                 *ui.Signal[uint64]
	ProjectLayersRev         *ui.Signal[uint64]
	AlwaysAllowRev           *ui.Signal[uint64]

	DefaultModelsRev  *ui.Signal[uint64]
	DefaultChatModel  *ui.Signal[string]
	DefaultImageModel *ui.Signal[string]
	TitleModel        *ui.Signal[string]
	SideChatEnabled   *ui.Signal[bool]
	SideChatModel     *ui.Signal[string]
	MemoryAutoEnabled *ui.Signal[bool]
	MemoryModel       *ui.Signal[string]

	retryHash       uint64
	alwaysAllowHash uint64
}

func syncSettingsSignal[T comparable](sig *ui.Signal[T], next T) bool {
	if sig == nil || sig.Peek() == next {
		return false
	}
	sig.Set(next)
	return true
}

func bumpSettingsRev(sig *ui.Signal[uint64]) {
	if sig != nil {
		sig.Set(sig.Peek() + 1)
	}
}

// SettingsSignals 惰性创建并返回设置域细粒度主线程响应式信号集合（构建期仅新建信号，零 Set 写入）。
func (a *App) SettingsSignals() *SettingsReactiveSignals {
	if a.Settings.Reactive != nil {
		return a.Settings.Reactive
	}
	p := &a.Prefs
	fonts := &a.Settings.AppearanceFonts
	s := &SettingsReactiveSignals{
		Open:                     ui.NewSignal(a.Settings.SettingsOpen),
		Section:                  ui.NewSignal(a.Settings.SettingsSection),
		ColorPickerKey:           ui.NewSignal(a.Settings.ColorPickerKey),
		RetryOpenKind:            ui.NewSignal(a.Settings.RetryOpenKind),
		PluginDetailRev:          ui.NewSignal(uint64(0)),
		AppearanceRev:            ui.NewSignal(uint64(0)),
		Theme:                    ui.NewSignal(p.Theme),
		ModeColors:               ui.NewSignal(p.AppearanceColorsSnap()),
		ModePrefs:                ui.NewSignal(p.AppearanceModeSnap()),
		FontSize:                 ui.NewSignal(p.FontSizeValue()),
		FontSmoothing:            ui.NewSignal(p.FontSmoothingEnabled()),
		Vibrancy:                 ui.NewSignal(p.VibrancyEnabled()),
		DiffMarkers:              ui.NewSignal(p.DiffMarkersMode()),
		WideChat:                 ui.NewSignal(p.WideChat),
		TodoPosition:             ui.NewSignal(p.TodoPosition),
		RunningIndicator:         ui.NewSignal(p.RunningIndicatorStyle()),
		ReduceMotion:             ui.NewSignal(p.ReduceMotionMode()),
		UsePointerCursor:         ui.NewSignal(p.UsePointerCursorEnabled()),
		CodeStyle:                ui.NewSignal(p.CodeAppearanceSnap(fonts.CodeCustomOpen)),
		GeneralRev:               ui.NewSignal(uint64(0)),
		AutoTitle:                ui.NewSignal(p.AutoTitleEnabled()),
		ShowThinking:             ui.NewSignal(p.ShowThinking),
		ThinkingEffort:           ui.NewSignal(string(p.ResolvedThinkingEffort())),
		PermissionMode:           ui.NewSignal(string(p.ResolvedPermissionMode())),
		CollapseProjectOnArchive: ui.NewSignal(p.CollapseProjectOnArchive),
		SplitViewEnabled:         ui.NewSignal(p.IsSplitViewEnabled()),
		NativeUIEnabled:          ui.NewSignal(p.IsNativeUIEnabled()),
		Notifications:            ui.NewSignal(p.NotificationsEnabled()),
		KeepAwake:                ui.NewSignal(p.KeepAwakeEnabled()),
		OpenAtLogin:              ui.NewSignal(a.Settings.OpenAtLoginState),
		PreferredEditor:          ui.NewSignal(strings.TrimSpace(p.PreferredEditor)),
		ChatWorkspaceRoot:        ui.NewSignal(strings.TrimSpace(p.ChatWorkspaceRoot)),
		RetryRev:                 ui.NewSignal(uint64(0)),
		ProjectLayersRev:         ui.NewSignal(uint64(0)),
		AlwaysAllowRev:           ui.NewSignal(uint64(0)),
		retryHash:                prefs.RetryPolicyHash(p.ResolvedRetryPolicy()),
		alwaysAllowHash:          a.alwaysAllowListHash(),
		DefaultModelsRev:         ui.NewSignal(uint64(0)),
		DefaultChatModel:         ui.NewSignal(strings.TrimSpace(p.Model)),
		DefaultImageModel:        ui.NewSignal(strings.TrimSpace(p.ImageModel)),
		TitleModel:               ui.NewSignal(strings.TrimSpace(p.TitleModel)),
		SideChatEnabled:          ui.NewSignal(p.PluginEnabled("plume.side-chat", true)),
		SideChatModel:            ui.NewSignal(""),
		MemoryAutoEnabled:        ui.NewSignal(false),
		MemoryModel:              ui.NewSignal(""),
	}
	a.Settings.Reactive = s
	return s
}

// SyncSettingsSignals 在主线程按值比对差量同步全部设置细粒度信号（未变化字段静音零触发；打开前先同步章节与字段避免旧章节空挂）。
func (a *App) SyncSettingsSignals() {
	s := a.Settings.Reactive
	if s == nil {
		return
	}
	if !a.Settings.SettingsOpen {
		syncSettingsSignal(s.Open, false)
	}
	syncSettingsSignal(s.Section, a.Settings.SettingsSection)
	syncSettingsSignal(s.ColorPickerKey, a.Settings.ColorPickerKey)
	syncSettingsSignal(s.RetryOpenKind, a.Settings.RetryOpenKind)
	a.syncAppearanceSignals(s)
	a.syncGeneralAndModelSignals(s)
	if a.Settings.SettingsOpen {
		syncSettingsSignal(s.Open, true)
	}
}

func (a *App) syncAppearanceSignals(s *SettingsReactiveSignals) {
	p, fonts := &a.Prefs, &a.Settings.AppearanceFonts
	changed := syncSettingsSignal(s.Theme, p.Theme)
	changed = syncSettingsSignal(s.ModeColors, p.AppearanceColorsSnap()) || changed
	changed = syncSettingsSignal(s.ModePrefs, p.AppearanceModeSnap()) || changed
	changed = syncSettingsSignal(s.FontSize, p.FontSizeValue()) || changed
	changed = syncSettingsSignal(s.FontSmoothing, p.FontSmoothingEnabled()) || changed
	changed = syncSettingsSignal(s.Vibrancy, p.VibrancyEnabled()) || changed
	changed = syncSettingsSignal(s.DiffMarkers, p.DiffMarkersMode()) || changed
	changed = syncSettingsSignal(s.WideChat, p.WideChat) || changed
	changed = syncSettingsSignal(s.TodoPosition, p.TodoPosition) || changed
	changed = syncSettingsSignal(s.RunningIndicator, p.RunningIndicatorStyle()) || changed
	changed = syncSettingsSignal(s.ReduceMotion, p.ReduceMotionMode()) || changed
	changed = syncSettingsSignal(s.UsePointerCursor, p.UsePointerCursorEnabled()) || changed
	changed = syncSettingsSignal(s.CodeStyle, p.CodeAppearanceSnap(fonts.CodeCustomOpen)) || changed
	syncSettingsSignal(fonts.ProbedSig, fonts.Probed)
	if changed {
		bumpSettingsRev(s.AppearanceRev)
	}
}

func (a *App) syncGeneralAndModelSignals(s *SettingsReactiveSignals) {
	p := &a.Prefs
	genChanged := syncSettingsSignal(s.AutoTitle, p.AutoTitleEnabled())
	genChanged = syncSettingsSignal(s.ShowThinking, p.ShowThinking) || genChanged
	genChanged = syncSettingsSignal(s.ThinkingEffort, string(p.ResolvedThinkingEffort())) || genChanged
	genChanged = syncSettingsSignal(s.PermissionMode, string(p.ResolvedPermissionMode())) || genChanged
	genChanged = syncSettingsSignal(s.CollapseProjectOnArchive, p.CollapseProjectOnArchive) || genChanged
	genChanged = syncSettingsSignal(s.SplitViewEnabled, p.IsSplitViewEnabled()) || genChanged
	genChanged = syncSettingsSignal(s.NativeUIEnabled, p.IsNativeUIEnabled()) || genChanged
	genChanged = syncSettingsSignal(s.Notifications, p.NotificationsEnabled()) || genChanged
	genChanged = syncSettingsSignal(s.KeepAwake, p.KeepAwakeEnabled()) || genChanged
	genChanged = syncSettingsSignal(s.OpenAtLogin, a.Settings.OpenAtLoginState) || genChanged
	genChanged = syncSettingsSignal(s.PreferredEditor, strings.TrimSpace(p.PreferredEditor)) || genChanged
	genChanged = syncSettingsSignal(s.ChatWorkspaceRoot, strings.TrimSpace(p.ChatWorkspaceRoot)) || genChanged
	if nextHash := prefs.RetryPolicyHash(p.ResolvedRetryPolicy()); nextHash != s.retryHash {
		s.retryHash = nextHash
		bumpSettingsRev(s.RetryRev)
		genChanged = true
	}
	if nextAA := a.alwaysAllowListHash(); nextAA != s.alwaysAllowHash {
		s.alwaysAllowHash = nextAA
		bumpSettingsRev(s.AlwaysAllowRev)
	}
	if genChanged {
		bumpSettingsRev(s.GeneralRev)
	}
	dmChanged := syncSettingsSignal(s.DefaultChatModel, strings.TrimSpace(p.Model))
	dmChanged = syncSettingsSignal(s.DefaultImageModel, strings.TrimSpace(p.ImageModel)) || dmChanged
	dmChanged = syncSettingsSignal(s.TitleModel, strings.TrimSpace(p.TitleModel)) || dmChanged
	if dmChanged {
		bumpSettingsRev(s.DefaultModelsRev)
	}
}

func (a *App) alwaysAllowListHash() uint64 {
	h := uint64(14695981039346656037)
	if a.RT == nil || a.RT.Data == nil || a.RT.Data.AlwaysAllow == nil {
		return h
	}
	grants := a.RT.Data.AlwaysAllow.List()
	h = kit.FnvMixUint64(h, uint64(len(grants)))
	for _, g := range grants {
		h = kit.FnvMixString(kit.FnvMixString(h, g.Subject), g.Plugin)
	}
	return h
}

// NotifySettingsPluginDetail 递增插件详情面包屑修订号。
func (a *App) NotifySettingsPluginDetail() {
	if s := a.Settings.Reactive; s != nil {
		bumpSettingsRev(s.PluginDetailRev)
	}
}

// NotifySettingsProjectLayers 递增项目配置分层提示卡修订号。
func (a *App) NotifySettingsProjectLayers() {
	if s := a.Settings.Reactive; s != nil {
		bumpSettingsRev(s.ProjectLayersRev)
	}
}

func syncDefaultModelPair(rev *ui.Signal[uint64], modelSig *ui.Signal[string], enabledSig *ui.Signal[bool], modelID string, enabled bool) {
	changed := syncSettingsSignal(modelSig, strings.TrimSpace(modelID))
	if syncSettingsSignal(enabledSig, enabled) || changed {
		bumpSettingsRev(rev)
	}
}

// SyncSideChatSettingsSignal 差量同步侧边聊天默认模型与启用状态细粒度信号。
func (a *App) SyncSideChatSettingsSignal(modelID string, enabled bool) {
	if s := a.Settings.Reactive; s != nil {
		syncDefaultModelPair(s.DefaultModelsRev, s.SideChatModel, s.SideChatEnabled, modelID, enabled)
	}
}

// SyncMemorySettingsSignal 差量同步长期记忆整理模型与自动整理开关细粒度信号。
func (a *App) SyncMemorySettingsSignal(modelID string, autoEnabled bool) {
	if s := a.Settings.Reactive; s != nil {
		syncDefaultModelPair(s.DefaultModelsRev, s.MemoryModel, s.MemoryAutoEnabled, modelID, autoEnabled)
	}
}
