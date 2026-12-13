// entry.go 定义 dialog 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package dialog

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/settings/appearance"
	commandsview "plume/internal/app/settings/commands"
	"plume/internal/app/settings/dialog/defaultmodels"
	hooksset "plume/internal/app/settings/dialog/hooks"
	memset "plume/internal/app/settings/dialog/memory"
	persview "plume/internal/app/settings/dialog/personalization"
	pluginsview "plume/internal/app/settings/dialog/plugins"
	searchset "plume/internal/app/settings/dialog/searchindex"
	"plume/internal/app/settings/models"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/settings/storage"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/commands"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/tokens/theme"
)

// Host 定义设置弹窗主容器与常规/归档/扩展子页所需的跨大域回调契约。
type Host struct {
	Appearance *appearance.Host
	Models     *models.Host
	Providers  *setproviders.Host
	Storage    *storage.Host

	ChangeLocale                      func(tag string)
	CurrentChosenLocale               func() string
	HasBlockingNavModal               func(allowSettings, allowCmdK bool) bool
	HasSkinStudioDialog               func() bool
	InvalidateAutocompleteCaches      func()
	IsOpenAtLogin                     func() bool
	MemorySummarizeDisabledReason     func() string
	NotifyPopoutWindows               func()
	OpenFilePreviewAtLine             func(filePath string, line int)
	OpenHookRunsModal                 func(sessionID string)
	OpenOnboarding                    func()
	OpenSession                       func(sessionID string)
	OpenSessionDeleteConfirm          func(s session.Summary)
	RefreshPendingHooks               func(cwd string)
	RequestPermissionModeChange       func(mode agent.PermissionMode)
	SetSessionArchived                func(id string, archived bool)
	SetSideChatDefaultModel           func(modelID string) error
	SetSplitViewEnabled               func(enabled bool)
	SideChatDefaultModel              func() (modelID string, enabled bool)
	SyncSessionModelAndEffortOnSwitch func()
	ToggleCmdK                        func()
	ToggleOpenAtLogin                 func(enabled bool)

	overlayTrack    theme.DialogMotionTrack
	prewarmDone     bool
	defaultModels   *defaultmodels.State
	personalization *persview.State
	commands        *commandsview.State
	hooks           *hooksset.State
	webSearch       *searchset.WebSearchState
	index           *searchset.IndexState
	memory          *memset.State
	plugins         *pluginsview.State
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

func (h *Host) defaultModelsState() *defaultmodels.State {
	if h == nil {
		return defaultmodels.NewState()
	}
	if h.defaultModels == nil {
		h.defaultModels = defaultmodels.NewState()
	}
	return h.defaultModels
}

func (h *Host) personalizationState() *persview.State {
	if h == nil {
		return persview.NewState()
	}
	if h.personalization == nil {
		h.personalization = persview.NewState()
	}
	return h.personalization
}

func (h *Host) commandsState() *commandsview.State {
	if h == nil {
		return commandsview.NewState()
	}
	if h.commands == nil {
		h.commands = commandsview.NewState()
	}
	return h.commands
}

func (h *Host) hooksState() *hooksset.State {
	if h == nil {
		return hooksset.NewState()
	}
	if h.hooks == nil {
		h.hooks = hooksset.NewState()
	}
	return h.hooks
}

func (h *Host) webSearchState() *searchset.WebSearchState {
	if h == nil {
		return searchset.NewWebSearchState()
	}
	if h.webSearch == nil {
		h.webSearch = searchset.NewWebSearchState()
	}
	return h.webSearch
}

func (h *Host) indexState() *searchset.IndexState {
	if h == nil {
		return searchset.NewIndexState()
	}
	if h.index == nil {
		h.index = searchset.NewIndexState()
	}
	return h.index
}

func (h *Host) memoryState() *memset.State {
	if h == nil {
		return memset.NewState()
	}
	if h.memory == nil {
		h.memory = memset.NewState()
	}
	return h.memory
}

func (h *Host) pluginsState() *pluginsview.State {
	if h == nil {
		return pluginsview.NewState()
	}
	if h.plugins == nil {
		h.plugins = pluginsview.NewState()
	}
	return h.plugins
}

type view struct {
	*state.App
	host *Host
}

// BuildSettingsOverlay 渲染主设置模态浮层壳与当前分组页。
func BuildSettingsOverlay(a *state.App, h *Host) {
	(&view{App: a, host: h.orEmpty()}).buildSettingsOverlay()
}

// HasSettingsChildOverlay 报告设置弹窗上方是否存在未关闭的子浮层或弹窗。
func HasSettingsChildOverlay(a *state.App, h *Host) bool {
	return (&view{App: a, host: h.orEmpty()}).hasSettingsChildOverlay()
}

// OpenCommandsSettings 打开设置弹窗并定位到自定义斜杠命令管理页。
func OpenCommandsSettings(a *state.App, h *Host) {
	(&view{App: a, host: h.orEmpty()}).openCommandsSettings()
}

// OpenPluginSettings 打开设置弹窗定位到「插件」页，并直接进入指定插件的二级配置详情页。
func OpenPluginSettings(a *state.App, h *Host, pluginID string) {
	(&view{App: a, host: h.orEmpty()}).openPluginSettings(pluginID)
}

// BuildCommandsSettingsOverlays 渲染设置命令页的表单与删除确认子浮层。
func BuildCommandsSettingsOverlays(a *state.App, h *Host) {
	(&view{App: a, host: h.orEmpty()}).buildCommandsSettingsOverlays()
}

// HasSettingsCommandsOverlay 报告设置命令页当前是否打开了子浮层。
func HasSettingsCommandsOverlay(a *state.App, h *Host) bool {
	v := &view{App: a, host: h.orEmpty()}
	return a.Settings.SettingsOpen && a.Settings.SettingsSection == state.SecCommands && v.commandsState().HasChildOverlay()
}

// BuildPersonalizationSettingsOverlays 渲染设置个性化页的语气下拉、预设编辑与确认子浮层。
func BuildPersonalizationSettingsOverlays(a *state.App, h *Host) {
	(&view{App: a, host: h.orEmpty()}).buildPersonalizationSettingsOverlays()
}

// OpenScriptsSettings 打开设置弹窗并定位到「项目脚本」页（可选指定初始项目作用域）。
func OpenScriptsSettings(a *state.App, projectID string) {
	(&view{App: a}).openScriptsSettings(projectID)
}

// OpenScriptEditor 打开设置弹窗定位到「项目脚本」页，并直接唤起目标脚本编辑弹窗。
func OpenScriptEditor(a *state.App, projectID, scriptID string) {
	(&view{App: a}).openScriptEditor(projectID, scriptID)
}

// BuildScriptsSettingsOverlays 渲染项目脚本设置页的作用域菜单、480px 编辑弹窗与确认弹窗。
func BuildScriptsSettingsOverlays(a *state.App) {
	(&view{App: a}).buildScriptsSettingsOverlays()
}

// BuildSetupStatusBar 渲染工作树初始化同步屏障期间位于输入框上方的等待状态条。
func BuildSetupStatusBar(a *state.App) {
	(&view{App: a}).buildSetupStatusBar()
}

// BuildSettingsExtOverlays 渲染 Phase 6 钩子、网页搜索、索引库、默认模型、记忆与插件设置页的子浮层。
func BuildSettingsExtOverlays(a *state.App, h *Host) {
	(&view{App: a, host: h.orEmpty()}).buildExtSettingsOverlays()
}

// RefreshSettingsPersonalization 失效个性化设置页的预设与指令缓存，以便主窗回前台时重读磁盘。
func RefreshSettingsPersonalization(a *state.App, h *Host) {
	st := (&view{App: a, host: h.orEmpty()}).personalizationState()
	st.PresetsLoaded = false
	a.Signals.Notify(kit.DomainSettings)
}

// RefreshSettingsCommands 刷新设置命令页当前选定项目与全局目录的命令列表。
func RefreshSettingsCommands(a *state.App, h *Host, force bool) {
	(&view{App: a, host: h.orEmpty()}).refreshSettingsCommands(force)
}

// OpenProviderSettings 从空模型目录进入供应商编辑，复用设置页的离页清理和滚动复位。
func OpenProviderSettings(a *state.App, h *Host) {
	a.Settings.SettingsOpen = true
	a.Settings.SettingsModels.OpenAddModal()
	SwitchSettingsSection(a, h, state.SecModels)
}

// SwitchSettingsSection 切换设置弹窗的当前分组并清理上一分组的临时子浮层。
func SwitchSettingsSection(a *state.App, h *Host, id state.SettingsSectionID) {
	(&view{App: a, host: h.orEmpty()}).switchSettingsSection(id)
}

// CommandsState 返回绑定在 Host 上的设置命令页状态实例。
func CommandsState(a *state.App, h *Host) *commandsview.State {
	return (&view{App: a, host: h.orEmpty()}).commandsState()
}

// PersonalizationState 返回绑定在 Host 上的设置个性化页状态实例。
func PersonalizationState(a *state.App, h *Host) *persview.State {
	return (&view{App: a, host: h.orEmpty()}).personalizationState()
}

// CommandsSettingsProjects 返回设置命令页可用的项目目录选项。
func CommandsSettingsProjects(a *state.App) []commandsview.ProjectChoice {
	return (&view{App: a}).commandsSettingsProjects()
}

// CommandsSettingsActiveCWD 返回设置命令页当前选中的有效项目绝对路径。
func CommandsSettingsActiveCWD(a *state.App, h *Host) string {
	return (&view{App: a, host: h.orEmpty()}).commandsSettingsActiveCWD()
}

// RemoveCommandFromSettings 从设置命令页移出并删除指定磁盘命令。
func RemoveCommandFromSettings(a *state.App, h *Host, cmd commands.DiskCommand, cwd string, m locales.Messages) {
	(&view{App: a, host: h.orEmpty()}).removeCommandFromSettings(cmd, cwd, m)
}

func settingsSectionName(m locales.Messages, id state.SettingsSectionID) string {
	for _, group := range SettingsNavGroups {
		for _, item := range group.Items {
			if item.ID == id {
				return item.Label(m)
			}
		}
	}
	return ""
}

func (a *view) settingsSectionTitle(m locales.Messages, id state.SettingsSectionID) string {
	if name := settingsSectionName(m, id); name != "" {
		return name
	}
	if pluginID, ok := strings.CutPrefix(string(id), externalSettingsSectionPrefix); ok && pluginID != "" {
		if entry, found := a.findExternalSettingsNavEntry(m, pluginID); found && entry.Title != "" {
			return entry.Title
		}
		return pluginID
	}
	return ""
}

type settingsNavMetrics struct {
	compact bool
	tight   bool
}

func computeSettingsNavMetrics(winW float32) settingsNavMetrics {
	return settingsNavMetrics{
		compact: winW > 0 && winW < kit.CompactWindowWidth,
		tight:   winW > 0 && winW < 960,
	}
}

func settingsDialogBounds(winW, winH float32) (w, h float32) {
	margin := float32(64)
	switch {
	case winW < 520:
		margin = 16
	case winW < 960:
		margin = 24
	}
	w = min(winW-margin, float32(1280))
	if minW := min(winW, float32(360)); w < minW {
		w = minW
	}
	h = min(winH*0.85, float32(872))
	if h < 400 {
		h = max(winH-32, min(winH, float32(320)))
	}
	return w, h
}

type archivedProjectGroup struct {
	key, label string
	sessions   []session.Summary
}

type archivedFlatRow struct {
	key, groupKey, label string
	isHeader, first      bool
	count                int
	summary              session.Summary
}

type archivedViewData struct {
	query         string
	allCount      int
	archived      []session.Summary
	groups        []archivedProjectGroup
	forceExpanded bool
}

func (a *view) resolveArchivedData(rawQuery string, m locales.Messages) archivedViewData {
	if a.Settings.ArchivedProjectFilter != "" && a.Settings.ArchivedProjectFilter != archivedLooseGroupKey {
		if pr, _ := a.FindProject(a.Settings.ArchivedProjectFilter); pr == nil {
			a.Settings.ArchivedProjectFilter = ""
		}
	}
	q := strings.ToLower(strings.TrimSpace(rawQuery))
	allCount, archived := a.archivedSessionsCached(q, a.Settings.ArchivedProjectFilter)
	return archivedViewData{
		query: q, allCount: allCount, archived: archived,
		groups:        a.buildArchivedGroups(archived, m),
		forceExpanded: q != "" || a.Settings.ArchivedProjectFilter != "" || a.Settings.ArchivedSelectMode,
	}
}

func (a *view) archivedSelectedIDs(archived []session.Summary) []string {
	selectedIDs := make([]string, 0)
	for _, sess := range archived {
		if a.Settings.ArchivedSelected[sess.ID] {
			selectedIDs = append(selectedIDs, sess.ID)
		}
	}
	return selectedIDs
}

func (a *view) anyArchivedGroupCollapsed(groups []archivedProjectGroup) bool {
	for _, g := range groups {
		if !a.Settings.ArchivedExpandedGroups[g.key] {
			return true
		}
	}
	return false
}

func (a *view) toggleArchivedSelected(sessionID string) {
	if a.Settings.ArchivedSelected[sessionID] {
		delete(a.Settings.ArchivedSelected, sessionID)
	} else {
		a.Settings.ArchivedSelected[sessionID] = true
	}
	a.Signals.Notify(kit.DomainSettings)
}

type archivedPalette struct {
	r        ui.Reader[theme.Palette]
	ink      func() s.Color
	inkMuted func() s.Color
	inkFaint func() s.Color
	accent   func() s.Color
	lineSoft func() s.Color
	card     s.Attr
}

func newArchivedPalette() archivedPalette {
	r := theme.Reader()
	return archivedPalette{
		r:        r,
		ink:      theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink }),
		inkMuted: theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted }),
		inkFaint: theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint }),
		accent:   theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent }),
		lineSoft: theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft }),
		card: theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	}
}

func archivedReactiveBtn(key string, labelFn func() string, onClick func()) {
	action.Button(action.ButtonSpec{
		Key:     key,
		Tone:    action.ToneOutline,
		Size:    action.SizeMD,
		Label:   labelFn,
		OnClick: onClick,
	})
}

func isPluginSettingsSection(sec state.SettingsSectionID) bool {
	if strings.HasPrefix(string(sec), externalSettingsSectionPrefix) {
		return true
	}
	switch sec {
	case state.SecAgents, state.SecPlugins, state.SecWorktree, state.SecHosting, state.SecBrowser, state.SecUsage:
		return true
	}
	return false
}

func (a *view) hasPluginSettingsChildOverlay() bool {
	if a.RT == nil || a.RT.Ext == nil || a.RT.Ext.Plugins == nil {
		return false
	}
	for _, soc := range a.RT.Ext.Plugins.AllSettingsOverlayContributors() {
		if soc.HasSettingsOverlay() {
			return true
		}
	}
	return false
}

func (a *view) resetPluginSettingsOverlays() {
	if a.RT == nil || a.RT.Ext == nil || a.RT.Ext.Plugins == nil {
		return
	}
	for _, soc := range a.RT.Ext.Plugins.AllSettingsOverlayContributors() {
		soc.ResetSettingsOverlays()
	}
}

func (a *view) activePluginDetailName(m locales.Messages) string {
	if a.Settings.SettingsSection != state.SecPlugins || a.RT == nil || a.RT.Ext == nil || a.RT.Ext.Plugins == nil {
		return ""
	}
	if selectedID := a.pluginsState().SelectedID(); selectedID != "" {
		for _, item := range a.RT.Ext.Plugins.Catalog(m) {
			if item.ID == selectedID && item.HasSettings {
				return item.Name
			}
		}
	}
	return ""
}
