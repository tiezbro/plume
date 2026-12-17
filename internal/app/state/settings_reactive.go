// settings_reactive.go 管理设置弹窗、外观、流式对话、通用偏好与默认模型热路径的细粒度主线程响应式信号与差量同步。
package state

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/app/state/prefs"
	"plume/internal/core/llm"
	"plume/internal/core/skinstudio"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/theme"
)

// SettingsReactiveSignals 持有设置弹窗壳层、外观、通用偏好与默认模型热路径的细粒度主线程响应式信号。
// 仅在首次访问时按当前快照惰性分配，所有写回严格做值相等守卫，保证切换任意单项开关时零无关重算与零整页重建。
type SettingsReactiveSignals struct {
	Open            *ui.Signal[bool]
	Section         *ui.Signal[SettingsSectionID]
	ColorPickerKey  *ui.Signal[string]
	RetryOpenKind   *ui.Signal[llm.FailureKind]
	PluginDetailRev *ui.Signal[uint64]

	AppearanceRev      *ui.Signal[uint64]
	Theme              *ui.Signal[string]
	ModeColors         *ui.Signal[prefs.AppearanceColorsSnap]
	ModePrefs          *ui.Signal[prefs.AppearanceModeSnap]
	FontSize           *ui.Signal[float32]
	FontSmoothing      *ui.Signal[bool]
	Vibrancy           *ui.Signal[bool]
	DiffMarkers        *ui.Signal[string]
	WideChat           *ui.Signal[bool]
	TodoPosition       *ui.Signal[string]
	RunningIndicator   *ui.Signal[string]
	ReduceMotion       *ui.Signal[string]
	InteractionMotion  *ui.Signal[prefs.MotionSnapshot]
	MotionDraft        *ui.Signal[prefs.MotionDraftSnap]
	MarkdownStyle      *ui.Signal[prefs.MarkdownStyleSnapshot]
	MarkdownStyleDraft *ui.Signal[prefs.MarkdownStyleDraftSnap]
	UsePointerCursor   *ui.Signal[bool]
	CodeStyle          *ui.Signal[prefs.CodeAppearanceSnap]
	StreamText         *ui.Signal[markdown.StreamTextConfig]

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
		InteractionMotion:        ui.NewSignal(p.MotionSnapshot()),
		MotionDraft:              ui.NewSignal(prefs.MotionDraftSnap{}),
		MarkdownStyle:            ui.NewSignal(p.MarkdownStyleSnapshot()),
		MarkdownStyleDraft:       ui.NewSignal(prefs.MarkdownStyleDraftSnap{}),
		UsePointerCursor:         ui.NewSignal(p.UsePointerCursorEnabled()),
		CodeStyle:                ui.NewSignal(p.CodeAppearanceSnap(fonts.CodeCustomOpen)),
		StreamText:               ui.NewSignal(p.ResolvedStreamText()),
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
	changed = syncSettingsSignal(s.InteractionMotion, p.MotionSnapshot()) || changed
	changed = syncSettingsSignal(s.MarkdownStyle, p.MarkdownStyleSnapshot()) || changed
	changed = syncSettingsSignal(s.UsePointerCursor, p.UsePointerCursorEnabled()) || changed
	changed = syncSettingsSignal(s.CodeStyle, p.CodeAppearanceSnap(fonts.CodeCustomOpen)) || changed
	changed = syncSettingsSignal(s.StreamText, p.ResolvedStreamText()) || changed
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

// BindWindowAppearance 为主窗口绑定主题色板与零重建交互动效 Profile 读取器（响应拖动草稿实时预览）。
func (a *App) BindWindowAppearance(palette ui.Reader[theme.Palette]) {
	a.bindWindowAppearanceInternal(palette, true)
}

// BindPopoutWindowAppearance 为独立会话/面板副窗绑定主题色板与交互动效 Profile 读取器（仅响应已提交配置，拖动期零跨窗扰动）。
func (a *App) BindPopoutWindowAppearance(palette ui.Reader[theme.Palette]) {
	a.bindWindowAppearanceInternal(palette, false)
}

func (a *App) bindWindowAppearanceInternal(palette ui.Reader[theme.Palette], acceptDraft bool) {
	theme.Bind(palette)
	if a == nil {
		return
	}
	ss := a.SettingsSignals()
	// 为减少动态效果建立独立布尔 Memo，彻底隔离主题 DarkMix 逐帧渐变信号。
	reducedMemo := ui.NewMemo(func() bool {
		_ = ss.ReduceMotion.Get()
		return a.WatchReduceMotion()
	})
	var readDraft func() prefs.MotionDraftSnap
	var readMDDraft func() prefs.MarkdownStyleDraftSnap
	if acceptDraft {
		readDraft = ss.MotionDraft.Get
		readMDDraft = ss.MarkdownStyleDraft.Get
	}
	readSkinView := func() skinstudio.View {
		_ = a.Signals.Watch(kit.DomainTheme)
		_ = a.Signals.Watch(kit.DomainPlugins)
		return a.SkinStudio.View
	}
	prefs.BindWindowMotion(
		ss.InteractionMotion.Get,
		readDraft,
		readSkinView,
		reducedMemo.Get,
	)
	prefs.BindWindowMarkdownStyle(
		ss.MarkdownStyle.Get,
		readMDDraft,
		readSkinView,
	)
}

// ReconcileSkinMotionOwner 在外部插件完成皮肤热同步或卸载后对账，若当前绑定的插件动效已失效则平滑回退本地方案并持久化。
func (a *App) ReconcileSkinMotionOwner(owner string) {
	if a == nil {
		return
	}
	view := a.SkinStudio.View
	if a.SkinStudio.Store != nil {
		if latest, err := a.SkinStudio.Store.View(); err == nil {
			view = latest
			a.SkinStudio.View = latest
		}
	}
	motionChanged := a.Prefs.ReconcileMotionPluginOwner(owner, view)
	mdChanged := a.Prefs.ReconcileMarkdownPluginOwner(owner, view)
	if motionChanged || mdChanged {
		a.SavePreferences()
		a.SyncSettingsSignals()
		a.Signals.Notify(kit.DomainSettings, kit.DomainTheme)
	}
}
