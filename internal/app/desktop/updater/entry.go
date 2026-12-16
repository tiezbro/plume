// entry.go 定义 updater 原子业务包的控制器视图壳与对外公开入口。
package updater

import (
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/ui/tokens/theme"
)

// Host 定义独立更新对话框所需的最小可选跨大域回调契约。
type Host struct {
	ResolvedThemePalette func() theme.Palette
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

type view struct {
	rt              *state.Runtime
	signals         *kit.UISignals
	prefs           *state.Preferences
	appHost         *state.HostBridgeState
	settings        *state.SettingsUIState
	host            *Host
	openSettings    func(state.SettingsSectionID)
	savePreferences func()
	pushToast       func(ui.Toast)
	closePopovers   func()
	hasActiveTasks  func() bool
}

func newView(a *state.App, h *Host) *view {
	if a == nil {
		return &view{host: h.orEmpty()}
	}
	return &view{
		rt:              a.RT,
		signals:         &a.Signals,
		prefs:           &a.Prefs,
		appHost:         &a.Host,
		settings:        &a.Settings,
		host:            h.orEmpty(),
		openSettings:    a.OpenSettings,
		savePreferences: a.SavePreferences,
		pushToast:       a.PushToast,
		closePopovers:   func() { a.MainWindow().CloseTransientPopovers() },
		hasActiveTasks:  a.HasActiveUpdateTasks,
	}
}

// AppVersionString 返回当前应用语义化版本号字符串。
func AppVersionString(a *state.App) string {
	return newView(a, nil).appVersionString()
}

// CheckForUpdates 发起一次手动或后台静默更新检查。
func CheckForUpdates(a *state.App, manual bool) {
	newView(a, nil).checkForUpdates(manual)
}

// SetUpdateChannel 切换更新订阅渠道（stable / beta）、持久化偏好并在空闲时自动刷新检查。
func SetUpdateChannel(a *state.App, channel string) {
	newView(a, nil).setUpdateChannel(channel)
}

// HasUpdateIndicator 报告当前是否处于可向用户展示顶栏更新胶囊的活跃更新状态。
func HasUpdateIndicator(a *state.App) bool {
	return newView(a, nil).hasUpdateIndicator()
}

// InstallPendingUpdate 开始或继续下载当前已发现的待安装更新包。
func InstallPendingUpdate(a *state.App) {
	newView(a, nil).installPendingUpdate()
}

// PausePendingUpdate 暂停当前下载并保留已下载字节偏移与 .part/.meta 断点文件。
func PausePendingUpdate(a *state.App) {
	newView(a, nil).pausePendingUpdate()
}

// ResumePendingUpdate 从暂停断点无缝继续下载更新包（绝不清零已有进度）。
func ResumePendingUpdate(a *state.App) {
	newView(a, nil).resumePendingUpdate()
}

// CancelPendingUpdate 取消当前下载并清理暂存分片回到待下载状态。
func CancelPendingUpdate(a *state.App) {
	newView(a, nil).cancelPendingUpdate()
}

// ShutdownAndFlush 在应用退出时安全取消正在进行的下载协程并限时等待 .part/.meta 刷盘落位。
func ShutdownAndFlush(a *state.App, timeout time.Duration) {
	newView(a, nil).shutdownAndFlush(timeout)
}

// CleanupOldFilesAsync 在应用启动期非阻塞静默清理上次更新替换残留的 .old / .prev 备份文件。
func CleanupOldFilesAsync(a *state.App) {
	newView(a, nil).cleanupOldFilesAsync()
}

// IsOpenAtLogin 返回当前缓存的系统开机自启开关状态。
func IsOpenAtLogin(a *state.App) bool {
	return newView(a, nil).isOpenAtLogin()
}

// OpenAboutAndCheckUpdates 打开设置页「关于」分区并触发手动检查更新。
func OpenAboutAndCheckUpdates(a *state.App) {
	newView(a, nil).openAboutAndCheckUpdates()
}

// RelaunchForUpdate 弹出「重启后更新」二次确认弹窗，由用户明确确认后再执行安装与热重启。
func RelaunchForUpdate(a *state.App) {
	newView(a, nil).relaunchForUpdate()
}

// ConfirmRelaunchForUpdate 在用户确认二次弹窗后，对已就绪更新包执行最终替换与热重启。
func ConfirmRelaunchForUpdate(a *state.App) {
	newView(a, nil).confirmRelaunchForUpdate()
}

// CloseRelaunchConfirm 关闭「重启后更新」二次确认弹窗（保留已就绪更新状态）。
func CloseRelaunchConfirm(a *state.App) {
	newView(a, nil).closeRelaunchConfirm()
}

// IsRelaunchConfirmOpen 报告「重启后更新」二次确认弹窗当前是否处于打开状态。
func IsRelaunchConfirmOpen(a *state.App) bool {
	return newView(a, nil).isRelaunchConfirmOpen()
}

// ToggleOpenAtLogin 切换系统开机自启设置并同步托盘菜单。
func ToggleOpenAtLogin(a *state.App, enabled bool) {
	newView(a, nil).toggleOpenAtLogin(enabled)
}

// UpdateProgressRatio 返回当前更新下载的归一化进度比例（[0, 1]）。
func UpdateProgressRatio(a *state.App) float32 {
	return newView(a, nil).updateProgressRatio()
}

// StartAutoUpdateLoop 启动按偏好周期执行的后台静默巡检协程。
func StartAutoUpdateLoop(a *state.App, stopCh <-chan struct{}) {
	newView(a, nil).startAutoUpdateLoop(stopCh)
}

// OpenUpdateDialog 打开独立的软件更新模态对话框（供活动栏更新圆钮或菜单调用）。
func OpenUpdateDialog(a *state.App) {
	newView(a, nil).openUpdateDialog()
}

// CloseUpdateDialog 关闭并清理独立更新对话框状态。
func CloseUpdateDialog(a *state.App) {
	newView(a, nil).closeUpdateDialog()
}

// IsUpdateDialogOpen 报告独立更新对话框当前是否处于打开状态。
func IsUpdateDialogOpen(a *state.App) bool {
	return newView(a, nil).isUpdateDialogOpen()
}

// BuildUpdateDialog 渲染独立更新对话框，允许注入主题解析回退宿主。
func BuildUpdateDialog(a *state.App, h *Host) {
	newView(a, h).buildUpdateDialog()
}

// HeaderUpdatePillReservedWidth 返回顶栏更新提示胶囊在顶行右侧需要预留的精确稳定宽度（无更新时为 0）。
func HeaderUpdatePillReservedWidth(a *state.App) float32 {
	return newView(a, nil).headerUpdatePillReservedWidth()
}

// HeaderUpdatePillReservedWidthFor 按显式界面语言返回顶栏更新提示胶囊的精确稳定宽度（供响应式布局在切换语言时零误差联动）。
func HeaderUpdatePillReservedWidthFor(a *state.App, locale string) float32 {
	return newView(a, nil).headerUpdatePillReservedWidthFor(locale)
}

// BuildHeaderUpdatePill 在 Windows/Linux 顶栏流式行内渲染克制主题色更新提示胶囊（无更新时零渲染）。
func BuildHeaderUpdatePill(a *state.App, h *Host, rightMargin float32) {
	newView(a, h).buildHeaderUpdatePillInline(rightMargin)
}

// BuildHeaderUpdatePillAt 在 macOS 顶行右上角绝对定位渲染克制主题色更新提示胶囊（无更新时零渲染）。
func BuildHeaderUpdatePillAt(a *state.App, h *Host, top, right float32) {
	newView(a, h).buildHeaderUpdatePillAt(top, right)
}

// IsHeaderUpdatePopoverOpen 报告顶栏更新轻盈进度浮层当前是否处于打开状态。
func IsHeaderUpdatePopoverOpen(a *state.App) bool {
	return newView(a, nil).isHeaderUpdatePopoverOpen()
}

// BuildHeaderUpdatePopover 渲染锚定于顶栏更新胶囊的轻盈更新与实时进度浮层。
func BuildHeaderUpdatePopover(a *state.App, h *Host) {
	newView(a, h).buildHeaderUpdatePopover()
}
