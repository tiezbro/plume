// desktop.go 定义浮层纯数据结构、每窗口细粒度响应式信号集合、看图器、多窗口句柄与偏好转导出模型（零同步原语）。
package state

import (
	"fmt"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	envview "plume/internal/app/state/environment"
	"plume/internal/app/state/kit"
	stateprefs "plume/internal/app/state/prefs"
	"plume/internal/core/workspace"
	"plume/internal/infra/locales"
)

// ModelMenuUIState 封装单个窗格模型选择弹层的开关、检索词、厂商筛选轨、键盘高亮、折叠组与缓存状态（主线程独占）。
type ModelMenuUIState struct {
	Gen          uint64
	Cache        ModelMenuCache
	Open         bool
	Collapsed    map[string]bool
	Query        string
	PrevQuery    string
	Pick         ModelRailPick
	Active       int
	Keyed        bool
	PtrInit      bool
	LastPtr      ui.Point
	Scroll       *ui.ScrollState
	SearchHandle ui.Element
}

// CmdKUIState 封装单个窗口 Cmd+K 快速命令面板的开关、搜索词、键盘高亮下标与滚动状态（主线程独占）。
type CmdKUIState struct {
	Open        bool
	Query       string
	PrevQuery   string
	Active      int
	InputHandle ui.Element
	Scroll      *ui.ScrollState
}

// ConfirmDialogsUIState 聚合单个窗口的全部二次确认弹窗、重命名弹窗及目标窗格归属（主线程独占）。
type ConfirmDialogsUIState struct {
	Revert                 *RevertConfirmState
	Retry                  *RetryConfirmState
	FullAccess             bool
	TerminalClose          *TerminalCloseConfirmState
	TerminalRename         *TerminalRenameState
	StoragePurge           *StoragePurgeConfirmState
	ArchivedBatchDeleteIDs []string
	FileDelete             *FileDeleteConfirmState
	FileConflict           *FileConflictConfirmState
	ModelSwitch            *ModelSwitchConfirmState
	TargetPaneID           string
	TargetSessionID        string
	ForkingSession         bool
}

// RetryConfirmState 是重试确认请求的不可变目标，nil 请求表示关闭。
type RetryConfirmState struct {
	PaneID    string
	SessionID string
}

// LightboxUIState 封装单个窗口的全屏图片看图器当前展示状态（主线程独占）。
type LightboxUIState struct {
	Active *ImageLightboxState
}

// EnvCardUIState 封装单个窗口的环境卡片浮层状态，别名复用 envview.State 以零转换承接内部细粒度修订信号（主线程独占）。
type EnvCardUIState = envview.State

// OverlayReactiveSignals 提供单个 WindowScope 的窗口级热路径细粒度信号（CmdK、确认弹窗、环境卡、悬停卡与窗格弹层汇总），
// 窗格级信号（ModelMenu / Context / Thinking / Perm）归属各自 PaneScope.Reactive，二者零重叠。
type OverlayReactiveSignals struct {
	CmdKOpen   *ui.Signal[bool]
	CmdKQuery  *ui.Signal[string]
	CmdKActive *ui.Signal[int]

	ConfirmTargetPane    *ui.Signal[string]
	FullAccessConfirm    *ui.Signal[bool]
	RevertConfirm        *ui.Signal[*RevertConfirmState]
	RetryConfirm         *ui.Signal[*RetryConfirmState]
	StorageConfirmOpen   *ui.Signal[bool]
	TerminalCloseConfirm *ui.Signal[*TerminalCloseConfirmState]
	TerminalRename       *ui.Signal[*TerminalRenameState]
	FilesConfirmOpen     *ui.Signal[bool]
	ModelSwitchConfirm   *ui.Signal[*ModelSwitchConfirmState]
	WorkflowRevertOpen   *ui.Signal[bool]
	WorkflowRevertKey    *ui.Signal[uint64]
	WorkflowUndoOpen     *ui.Signal[bool]

	EnvCardOverlayOpen *ui.Signal[bool]
	EnvCardRev         *ui.Signal[uint64]
	HoverCardKind      *ui.Signal[SidebarHoverCardKind]
	HoverCardID        *ui.Signal[string]
	HoverCardRect      *ui.Signal[ui.Rect]
	HoverCardStatsRev  *ui.Signal[uint64]

	// 派生汇总信号：任一下属 PaneScope 打开弹层时通知主窗插件遮挡检查，不持有重复状态。
	AnyPanePopoverOpen *ui.Signal[bool]

	envCardHash uint64
}

func syncOverlaySignal[T comparable](sig *ui.Signal[T], next T) bool {
	if sig == nil || sig.Peek() == next {
		return false
	}
	sig.Set(next)
	return true
}

func bumpOverlayRev(sig *ui.Signal[uint64]) {
	if sig != nil {
		sig.Set(sig.Peek() + 1)
	}
}

// WatchModalSignals 订阅本窗口全部模态浮层（Cmd+K 与各类二次确认弹窗）的细粒度信号，供快捷键门控使用。
func (s *OverlayReactiveSignals) WatchModalSignals() {
	if s == nil {
		return
	}
	_ = s.CmdKOpen.Get()
	_ = s.FullAccessConfirm.Get()
	_ = s.RevertConfirm.Get()
	_ = s.RetryConfirm.Get()
	_ = s.StorageConfirmOpen.Get()
	_ = s.TerminalCloseConfirm.Get()
	_ = s.TerminalRename.Get()
	_ = s.FilesConfirmOpen.Get()
	_ = s.ModelSwitchConfirm.Get()
	_ = s.WorkflowRevertOpen.Get()
	_ = s.WorkflowUndoOpen.Get()
}

// WatchAllOverlaySignals 订阅本窗口全部窗口级浮层与窗格弹层汇总信号，供窗口 WebView 遮挡状态实时同步。
func (s *OverlayReactiveSignals) WatchAllOverlaySignals() {
	if s == nil {
		return
	}
	s.WatchModalSignals()
	_ = s.EnvCardOverlayOpen.Get()
	_ = s.AnyPanePopoverOpen.Get()
}

// LightboxImage 是全屏看图器中的一张图片（Root 为 workspace 根目录，Data 为可选内联 base64，FromBubble 标明来源）。
type LightboxImage struct {
	Title, Path, Root, Data string
	FromBubble              bool
	OriginRect              ui.Rect
	OriginRadius            float32
	OnAttach                func(rawPNG []byte)
}

// ImageLightboxState 描述全屏图片灯箱当前的图片列表、索引、缩放与平移偏移态。
type ImageLightboxState struct {
	PaneID                  string
	Images                  []LightboxImage
	Index                   int
	Scale, OffsetX, OffsetY float32
	CopiedUntil             time.Time
}

// PopoutWindow 抽象独立窗口句柄，生产环境由 *mygo.Window 实现，测试中可注入轻量替身。
type PopoutWindow interface {
	Focus()
	IsFocused() bool
	Close()
	SetAlwaysOnTop(bool)
	Update(fn func())
	Bounds() mygo.Rectangle
	OnClose(fn func(e *mygo.CloseEvent)) func()
	OnClosed(fn func()) func()
}

// PopoutWindowFactory 构造独立弹出窗口句柄的工厂函数类型。
type PopoutWindowFactory func(opts mygo.WindowOptions) PopoutWindow

// SessionPopoutWindow 表示通过「在新窗口中打开」弹出的独立会话窗口。
// 窗口级浮层、环境卡（EnvCard/EnvRuntime）、灯箱与确认框唯一归属 Scope (*WindowScope)，绝不重复保存。
type SessionPopoutWindow struct {
	SessionID                      string
	Win                            PopoutWindow
	UICtx                          *ui.Context
	Scope                          *WindowScope
	AlwaysOnTop                    bool
	Viewport                       TranscriptViewport
	Pane                           *ChatPane
	InputDirty, Expanding, Closing bool
	PendingToasts                  []ui.Toast
}

// EnsureScope 惰性关联并返回本独立会话窗口专属的 WindowScope（当 a 非空时自动登记到 App 窗口表）。
func (sw *SessionPopoutWindow) EnsureScope(a *App) *WindowScope {
	if sw == nil {
		return nil
	}
	winID := SessionWindowID(sw.SessionID)
	if a != nil {
		w := a.EnsureWindow(winID, true)
		if sw.Scope != nil && sw.Scope != w && sw.Scope.app == nil {
			// 若测试先在无 App 环境下初始化了 sw.Scope，则平滑继承其 EnvCard/EnvRuntime 状态。
			w.EnvCard = sw.Scope.EnvCard
			w.EnvRuntime = sw.Scope.EnvRuntime
		}
		sw.Scope = w
	} else if sw.Scope == nil {
		sw.Scope = &WindowScope{
			WindowID: winID,
			Popout:   true,
			panes:    map[string]*PaneScope{},
		}
	}
	if sw.Win != nil {
		sw.Scope.Win = sw.Win
	}
	if sw.UICtx != nil {
		sw.Scope.UICtx = sw.UICtx
	}
	return sw.Scope
}

// 透明转导出 state/prefs 偏好模型与辅助入口，确保各垂直包统一通过 state 引用。
type (
	Preferences         = stateprefs.Preferences
	ChatBackgroundPrefs = stateprefs.ChatBackgroundPrefs
	SavedPanelTab       = stateprefs.SavedPanelTab
	SavedPanelState     = stateprefs.SavedPanelState
	AccentPreset        = stateprefs.AccentPreset
)

const (
	DefaultLightBgHex, DefaultLightFgHex = stateprefs.DefaultLightBgHex, stateprefs.DefaultLightFgHex
	DefaultDarkBgHex, DefaultDarkFgHex   = stateprefs.DefaultDarkBgHex, stateprefs.DefaultDarkFgHex
	MaxFontStackLen                      = stateprefs.MaxFontStackLen
	SidebarTopNavHome                    = stateprefs.SidebarTopNavHome
	SidebarShortcutExtensions            = stateprefs.SidebarShortcutExtensions
	SidebarShortcutScheduled             = stateprefs.SidebarShortcutScheduled
	SidebarShortcutGallery               = stateprefs.SidebarShortcutGallery
	SidebarShortcutSSH                   = stateprefs.SidebarShortcutSSH
	SidebarShortcutPullRequests          = stateprefs.SidebarShortcutPullRequests
	SidebarNavSlotTopBar                 = stateprefs.SidebarNavSlotTopBar
	SidebarNavSlotShortcutList           = stateprefs.SidebarNavSlotShortcutList
	SidebarTopNavMaxVisible              = stateprefs.SidebarTopNavMaxVisible
	SidebarShortcutMaxVisible            = stateprefs.SidebarShortcutMaxVisible
	UpdateChannelStable                  = stateprefs.UpdateChannelStable
	UpdateChannelBeta                    = stateprefs.UpdateChannelBeta
	KeepAwakePolicyOff                   = stateprefs.KeepAwakePolicyOff
	KeepAwakePolicySystem                = stateprefs.KeepAwakePolicySystem
	KeepAwakePolicyDisplay               = stateprefs.KeepAwakePolicyDisplay

	// 跨垂直大域共享的媒体缩略图尺寸与虚拟供应商标识常量。
	MediaThumbLargeMax, MediaThumbCardMax, MediaThumbSmallMax = 800, 256, 128
	MagpieVirtualProviderID                                   = "magpie"
)

var (
	AccentPresets, IntPtr, BoolPtr = stateprefs.AccentPresets, stateprefs.IntPtr, stateprefs.BoolPtr
	DefaultPreferences             = stateprefs.DefaultPreferences
	NormalizeSidebarWidth          = stateprefs.NormalizeSidebarWidth
	NormalizePanelWidth            = stateprefs.NormalizePanelWidth
	PreferencesPath                = stateprefs.PreferencesPath
	LoadPreferences                = stateprefs.LoadPreferences
	UpgradeRawPreferences          = stateprefs.UpgradeRawPreferences
	WritePreferences               = stateprefs.WritePreferences
	SanitizeFontStack              = stateprefs.SanitizeFontStack
	WithHanFallback                = stateprefs.WithHanFallback
	SplitFontStack                 = stateprefs.SplitFontStack
	UnquoteFontName                = stateprefs.UnquoteFontName
)

// IsCompactWindow 报告主窗口当前是否处于窄屏紧凑形态（< 760px，与 Electron layoutMode=="compact" 对齐）。
func (a *App) IsCompactWindow() bool {
	return a != nil && a.MainWindow().IsCompact()
}

// SetPopoutWindowFocused 委托至 Runtime.UI.PopoutFocus 无锁同步独立弹出窗的聚焦集合与原子计数。
func (a *App) SetPopoutWindowFocused(key any, focused bool) {
	if a == nil || a.RT == nil || a.RT.UI == nil || a.RT.UI.PopoutFocus == nil {
		return
	}
	a.RT.UI.PopoutFocus.SetFocused(key, focused)
}

// HasFocusedPopoutAtomic 委托至 Runtime.UI.PopoutFocus 线程安全报告当前是否存在聚焦中的独立弹出窗。
func (a *App) HasFocusedPopoutAtomic() bool {
	return a != nil && a.RT != nil && a.RT.UI != nil && a.RT.UI.PopoutFocus.HasFocused()
}

// OpenSettings 在主窗口打开设置并同步互斥浮层；空分组保留上次浏览位置。
func (a *App) OpenSettings(section SettingsSectionID) {
	mainWin := a.MainWindow()
	mainWin.CloseTransientPopovers()
	mainWin.CmdK.Open = false
	mainWin.SyncCmdKSignals()
	a.SkinStudio.DialogOpen = false
	if section != "" {
		a.Settings.SettingsSection = section
		a.Settings.ColorPickerKey = ""
		a.Settings.StorageDatePickerOpen = false
		if a.Settings.SettingsScroll != nil {
			a.Settings.SettingsScroll.ScrollTo(0, 0)
		}
	}
	a.Settings.SettingsOpen = true
	a.SyncSettingsSignals()
	a.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
}

// CloseSettings 关闭设置及主窗口内打开的模型菜单，同步细粒度信号和浮层可见性。
func (a *App) CloseSettings() {
	if !a.Settings.SettingsOpen {
		return
	}
	a.MainWindow().CloseAllModelMenus()
	a.Settings.SettingsOpen = false
	a.SyncSettingsSignals()
	a.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
}

// OpenLocalPath 在后台解析实际文件，只在 UI 线程调用系统应用和显示错误。
func (a *App) OpenLocalPath(path string) {
	apply := func(target workspace.LocalOpenTarget, err error) {
		if err == nil {
			err = a.Host.openTarget(target)
		}
		if err != nil {
			a.PushToast(ui.Toast{Title: fmt.Sprintf("%s：%v", locales.PreviewOpenFailedTitle(), err), Type: "error"})
		}
	}
	dispatch := a.RT.DispatchFn()
	if dispatch == nil {
		apply(workspace.ResolveLocalOpen(path))
		return
	}
	a.RT.Spawn(func() {
		target, err := workspace.ResolveLocalOpen(path)
		dispatch(func() { apply(target, err) })
	})
}

// OpenLocalPathChecked 供需要同步返回错误的宿主回调使用。
func (h *HostBridgeState) OpenLocalPathChecked(path string) error {
	target, err := workspace.ResolveLocalOpen(path)
	if err != nil {
		return err
	}
	return h.openTarget(target)
}

func (h *HostBridgeState) openTarget(target workspace.LocalOpenTarget) error {
	if target.Reveal {
		reveal := h.RevealPathFn
		if reveal == nil {
			reveal = mygo.Shell.ShowItemInFolder
		}
		reveal(target.Path)
		return nil
	}
	if h.OpenPathFn != nil {
		return h.OpenPathFn(target.Path)
	}
	return mygo.Shell.OpenPath(target.Path)
}

// ValidateChatWorkspaceRoot 校验用户选定的自定义聊天工作区根目录是否安全合法。
func (a *App) ValidateChatWorkspaceRoot(raw string) (string, error) {
	return workspace.ValidateChatWorkspaceRoot(raw, a.DataDir)
}

// InspectChatWorkspace 检查指定聊天临时工作区的存在状态与用户文件计数。
func (a *App) InspectChatWorkspace(dir string) workspace.ChatWorkspaceInfo {
	return workspace.InspectChatWorkspace(dir)
}

// CleanupChatWorkspaces 在后台协程中安全清理聊天工作区目录（纯值参数，无主线程字段访问）。
func CleanupChatWorkspaces(configuredRoot, dataDir string, dirs []string, removeNonEmpty bool) {
	for _, dir := range dirs {
		if !workspace.IsChatWorkspacePath(configuredRoot, dataDir, dir) {
			continue
		}
		if info := workspace.InspectChatWorkspace(dir); info.Exists && (removeNonEmpty || info.FileCount == 0) {
			_ = workspace.RemoveChatWorkspace(configuredRoot, dataDir, dir)
		}
	}
}
