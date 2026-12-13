// entry.go 定义 storage 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package storage

import (
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

// Host 定义存储清理与关于页所需的跨大域回调契约。
type Host struct {
	AppVersionString          func() string
	CancelPendingUpdate       func()
	CheckForUpdates           func(manual bool)
	CleanupDeletedSessions    func(ids []string)
	ExportAllSQLite           func()
	ForgetSessionScratchAsync func(ids ...string)
	GarbageCollectMediaAsync  func()
	InstallPendingUpdate      func()
	LocalizedUpdateNotes      func(raw, locale string) string
	PausePendingUpdate        func()
	RelaunchForUpdate         func()
	ReloadSessions            func()
	ResumePendingUpdate       func()
	SetUpdateChannel          func(channel string)
	UpdateProgressRatio       func() float32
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
	settings        *state.SettingsUIState
	appHost         *state.HostBridgeState
	dataDir         string
	sessions        func() []session.Summary
	viewByID        func(string) *state.SessionView
	mainWindow      func() *state.WindowScope
	savePreferences func()
	pushToast       func(ui.Toast)
	host            *Host
}

func newView(a *state.App, h *Host) *view {
	return &view{
		rt:       a.RT,
		signals:  &a.Signals,
		prefs:    &a.Prefs,
		settings: &a.Settings,
		appHost:  &a.Host,
		dataDir:  a.DataDir,
		sessions: func() []session.Summary { return a.Sessions },
		viewByID: func(id string) *state.SessionView {
			if a.Views == nil {
				return nil
			}
			return a.Views[id]
		},
		mainWindow:      a.MainWindow,
		savePreferences: a.SavePreferences,
		pushToast:       a.PushToast,
		host:            h.orEmpty(),
	}
}

// BuildAboutPage 渲染「设置 › 关于」页面。
func BuildAboutPage(a *state.App, h *Host, m locales.Messages) {
	v := newView(a, h)
	// 关于页按语言挑选更新日志并刷新全部双语词条；语言仅作为 DynamicOn 键读取，避免构建体读语言触发整窗重建。
	ui.DynamicOn(ui.Current().Locale, func(locale string) {
		msg := m
		if locale != "" {
			msg = locales.In(locale)
		}
		v.buildAboutPage(msg, locale)
	})
}

// BuildStorageAndArchiveConfirmDialogs 在主窗口渲染存储清理与已归档批量删除的二次确认弹窗。
func BuildStorageAndArchiveConfirmDialogs(a *state.App, h *Host) {
	BuildStorageAndArchiveConfirmDialogsFor(a, h, a.MainWindow())
}

// BuildStorageAndArchiveConfirmDialogsFor 在指定窗口作用域渲染存储清理与已归档批量删除的二次确认弹窗。
func BuildStorageAndArchiveConfirmDialogsFor(a *state.App, h *Host, win *state.WindowScope) {
	newView(a, h).buildStorageAndArchiveConfirmDialogs(win)
}

// BuildStoragePage 渲染「设置 › 存储」页面。
func BuildStoragePage(a *state.App, h *Host, m locales.Messages) {
	newView(a, h).buildStoragePage(m)
}

// DeleteAllArchivedSessions 触发清空全部已归档会话。
func DeleteAllArchivedSessions(a *state.App, h *Host) {
	newView(a, h).deleteAllArchivedSessions()
}

// PurgeSessionsInDateRange 按已选日期区间执行会话清理。
func PurgeSessionsInDateRange(a *state.App, h *Host) {
	newView(a, h).purgeSessionsInDateRange(0, 0)
}

// RefreshStorageInfo 异步刷新本地数据库存储统计信息。
func RefreshStorageInfo(a *state.App) {
	newView(a, nil).refreshStorageInfo()
}

// RequestPurgeSessionsInDateRange 校验日期区间并打开区间清理确认弹窗。
func RequestPurgeSessionsInDateRange(a *state.App, h *Host) {
	newView(a, h).requestPurgeSessionsInDateRange()
}

// RequestPurgeSessionsOlderThan 打开按天数清理旧会话的确认弹窗。
func RequestPurgeSessionsOlderThan(a *state.App, h *Host, days int) {
	newView(a, h).requestPurgeSessionsOlderThan(days)
}
