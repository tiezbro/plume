// entry.go 定义 bridge 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package bridge

import (
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
)

// Host 定义桌面原生桥接（菜单、托盘、窗口按钮与模态门控）所需的最小跨大域回调契约。
type Host struct {
	CloseAllSessionTerminals     func()
	HasDiagnosticsModalOpen      func() bool
	HasExtensionsModalOpen       func() bool
	HasFocusedPopoutWindow       func() bool
	HasMainGitDialog             func() bool
	HasPluginModalOpen           func() bool
	HasSettingsChildOverlay      func() bool
	HasSettingsCommandsOverlay   func() bool
	IsOpenAtLogin                func() bool
	NotifyPopoutWindows          func()
	OnMainWindowFocused          func()
	OpenAboutAndCheckUpdates     func()
	OpenLooseNewChat             func()
	OpenSession                  func(sessionID string)
	SaveCurrentSessionPanelState func()
	StartAutoUpdateLoop          func(stopCh <-chan struct{})
	ToggleOpenAtLogin            func(enabled bool)
	TogglePanelKindShortcut      func(kind state.PanelTabKind)
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

func callBool(fn func() bool) bool {
	return fn != nil && fn()
}

type view struct {
	signals                   *kit.UISignals
	appHost                   *state.HostBridgeState
	settings                  *state.SettingsUIState
	agentRuntime              *state.AgentRuntimeState
	sessionList               *state.SessionListState
	sidebarOpen               *bool
	mainWindow                func() *state.WindowScope
	closeSettings             func()
	leavePluginRailPage       func()
	hasProjectDialog          func() bool
	hasSettingsModelsOverlay  func() bool
	retryConfirmationInWindow func(*state.RetryConfirmState, string) bool
	host                      *Host
}

func newView(a *state.App, h *Host) *view {
	v := &view{host: h.orEmpty()}
	if a == nil {
		return v
	}
	v.signals = &a.Signals
	v.appHost = &a.Host
	v.settings = &a.Settings
	v.agentRuntime = &a.AgentRuntime
	v.sessionList = &a.SessionList
	v.sidebarOpen = &a.SidebarOpen
	v.mainWindow = a.MainWindow
	v.closeSettings = a.CloseSettings
	v.leavePluginRailPage = a.LeavePluginRailPage
	v.hasProjectDialog = a.HasProjectDialog
	v.hasSettingsModelsOverlay = a.HasSettingsModelsOverlay
	v.retryConfirmationInWindow = a.RetryConfirmationInWindow
	return v
}

func BuildWindowsCaptionButtons(a *state.App, h *Host, height float32) {
	newView(a, h).buildWindowsCaptionButtons(height)
}

func BuildWindowsCaptionButtonsFor(a *state.App, h float32, keyPrefix string, dimmed bool, onMin, onMax, onClose func()) {
	newView(a, nil).buildWindowsCaptionButtonsFor(h, keyPrefix, dimmed, onMin, onMax, onClose)
}

// BuildWindowsCaptionButtonsForLive 渲染响应式压暗态的 Windows 自绘窗口控制按钮，供零重建弹出窗使用。
func BuildWindowsCaptionButtonsForLive(a *state.App, h float32, keyPrefix string, dimmedFn func() bool, onMin, onMax, onClose func()) {
	newView(a, nil).buildWindowsCaptionButtonsForLive(h, keyPrefix, dimmedFn, onMin, onMax, onClose)
}

func ChangeLocale(a *state.App, tag string) {
	newView(a, nil).changeLocale(tag)
}

func CurrentChosenLocale(a *state.App) string {
	return newView(a, nil).currentChosenLocale()
}

func HasBlockingNavModal(a *state.App, h *Host, allowSettings, allowCmdK bool) bool {
	return newView(a, h).hasBlockingNavModal(allowSettings, allowCmdK)
}

func HasModalBackdropOpen(a *state.App, h *Host) bool {
	return newView(a, h).hasModalBackdropOpen()
}

func ToggleSidebarClean(a *state.App) {
	newView(a, nil).toggleSidebarClean()
}
