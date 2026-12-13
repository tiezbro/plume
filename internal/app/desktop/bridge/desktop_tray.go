// desktop_tray.go 负责系统托盘图标初始化、左键显隐切换与动态「最近会话」托盘菜单构建。
package bridge

import (
	"runtime"
	"sort"
	"strings"

	"github.com/egoist/mygo"

	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/assets"
	"plume/internal/infra/locales"
)

// RecentSessionsForTray 返回最多 limit 条未归档的顶层会话（按最近更新倒序），
// 过滤隐藏子会话与插件独立会话，供系统托盘「最近会话」子菜单使用。
func RecentSessionsForTray(sessions []session.Summary, limit int) []session.Summary {
	if limit <= 0 {
		limit = 8
	}
	out := make([]session.Summary, 0, min(len(sessions), limit))
	for _, s := range sessions {
		if s.Archived || s.SessionKind() != session.SessionKindTop {
			continue
		}
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt > out[j].UpdatedAt })
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (b *DesktopBridge) shouldHideMainWindow() bool {
	if b == nil || b.window == nil {
		return false
	}
	if runtime.GOOS == "windows" {
		// Windows 点击托盘图标时任务栏会先抢走焦点，按可见且未最小化判定显隐切换。
		return b.window.IsVisible() && !b.window.IsMinimized()
	}
	return b.window.IsVisible() && !b.window.IsMinimized() && b.window.IsFocused()
}

func (b *DesktopBridge) toggleMainWindow(showMain func()) {
	if b.shouldHideMainWindow() {
		b.window.Hide()
		b.refreshTrayMenu()
		return
	}
	showMain()
	b.refreshTrayMenu()
}

func (b *DesktopBridge) refreshTrayMenu() {
	if b != nil && b.appHost != nil && b.appHost.RefreshTray != nil {
		b.appHost.RefreshTray()
	}
}

// trayWindowActionLabel 根据主窗当前是否处于可隐藏态返回动态托盘文案（隐藏/显示 Plume）。
func trayWindowActionLabel(m locales.Messages, canHide bool) string {
	if canHide {
		return m.TrayHideWindow()
	}
	return m.TrayShowWindow()
}

func (b *DesktopBridge) setupTray(showMain func()) {
	trayIcon := assets.TrayPNG()
	isTemplate := false
	if runtime.GOOS == "darwin" {
		trayIcon = assets.TrayTemplatePNG()
		isTemplate = true
	}
	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:             "plume-tray",
		Icon:           trayIcon,
		IconIsTemplate: isTemplate,
		ToolTip:        "Plume",
		Menu:           b.buildTrayMenu(showMain),
	})
	if err != nil {
		return
	}
	b.tray = tray
	// 按 MyGo Tray.OnClick 契约，托盘已挂 Menu 时不注册 OnClick（避免 Linux 降级为双击超时或 macOS 无效注册）。
	if b.appHost != nil {
		b.appHost.RefreshTray = func() {
			if b.tray != nil {
				b.tray.SetMenu(b.buildTrayMenu(showMain))
			}
		}
	}
}

func (b *DesktopBridge) buildTrayMenu(showMain func()) *mygo.Menu {
	return b.BuildTrayMenuFor(locales.In(mygo.App.Locale()), showMain)
}

func (b *DesktopBridge) BuildTrayMenuFor(m locales.Messages, showMain func()) *mygo.Menu {
	host := b.host.orEmpty()
	v := b.view
	if v == nil {
		v = &view{host: host}
	}
	var allSessions []session.Summary
	if b.sessions != nil {
		allSessions = b.sessions()
	}
	recent := RecentSessionsForTray(allSessions, 8)
	var recentItems []*mygo.MenuItem
	if len(recent) == 0 {
		recentItems = []*mygo.MenuItem{{
			Label:    m.TrayNoSessions(),
			Disabled: true,
		}}
	} else {
		for _, s := range recent {
			sid := s.ID
			title := strings.TrimSpace(s.Title)
			if title == "" {
				title = m.TrayNewSessionFallback()
			}
			if r := []rune(title); len(r) > 32 {
				title = string(r[:32]) + "…"
			}
			recentItems = append(recentItems, &mygo.MenuItem{
				Label: title,
				Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
					showMain()
					b.window.Update(func() {
						if v.hasBlockingNavModal(true, true) {
							return
						}
						b.closeSettings()
						mainWin := b.mainWindow()
						mainWin.CmdK.Open = false
						mainWin.SyncCmdKSignals()
						mainWin.CloseTransientPopovers()
						b.signals.Notify(kit.DomainSettings, kit.DomainOverlays)
						host.OpenSession(sid)
					})
				},
			})
		}
	}

	return mygo.NewMenu([]*mygo.MenuItem{
		{
			Label: trayWindowActionLabel(m, b.shouldHideMainWindow()),
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				b.toggleMainWindow(showMain)
			},
		},
		mygo.Separator(),
		{
			Label:       m.MenuNewChat(),
			Accelerator: "CmdOrCtrl+N",
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				showMain()
				b.window.Update(func() {
					v.triggerNewChatAction()
				})
			},
		},
		{
			Label:   m.TrayRecentSessions(),
			Type:    mygo.MenuItemSubmenu,
			Submenu: recentItems,
		},
		{
			Label:       m.MenuCommandPalette(),
			Accelerator: "CmdOrCtrl+K",
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				showMain()
				b.window.Update(func() {
					mainWin := b.mainWindow()
					if mainWin.CmdK.Open {
						mainWin.CmdK.Open = false
						mainWin.SyncCmdKSignals()
						b.signals.Notify(kit.DomainOverlays)
						return
					}
					if v.hasBlockingNavModal(true, false) {
						return
					}
					b.closeSettings()
					mainWin.CloseTransientPopovers()
					mainWin.CmdK.Open = true
					mainWin.CmdK.Query = ""
					mainWin.CmdK.Active = 0
					mainWin.SyncCmdKSignals()
					b.signals.Notify(kit.DomainSettings, kit.DomainOverlays)
				})
			},
		},
		{
			Label:       m.MenuSettings(),
			Accelerator: "CmdOrCtrl+,",
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				showMain()
				b.window.Update(func() {
					if v.hasBlockingNavModal(true, true) {
						return
					}
					b.openSettings("")
				})
			},
		},
		{
			Label: m.TrayCheckUpdates(),
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				showMain()
				b.window.Update(func() {
					if v.hasBlockingNavModal(true, true) {
						return
					}
					host.OpenAboutAndCheckUpdates()
				})
			},
		},
		mygo.Separator(),
		{
			Label:   m.TrayLaunchAtLogin(),
			Type:    mygo.MenuItemCheckbox,
			Checked: callBool(host.IsOpenAtLogin),
			Click: func(item *mygo.MenuItem, _ *mygo.Window) {
				next := item.Checked
				b.window.Update(func() { host.ToggleOpenAtLogin(next) })
			},
		},
		mygo.Separator(),
		{
			Label: m.TrayQuitApp(),
			Role:  mygo.RoleQuit,
		},
	})
}
