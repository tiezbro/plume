// desktop_menu.go 构建 macOS/桌面端原生顶部应用程序菜单栏与快捷键映射。
package bridge

import (
	"runtime"

	"github.com/egoist/mygo"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
)

// triggerNewChatAction 统一处理原生菜单与托盘的「新对话」入口，确保清空项目绑定与空白页临时模型。
func (v *view) triggerNewChatAction() bool {
	if v.hasBlockingNavModal(true, true) {
		return false
	}
	host := v.host
	mainWin := v.app.MainWindow()
	v.app.CloseSettings()
	mainWin.CmdK.Open = false
	mainWin.SyncCmdKSignals()
	mainWin.CloseTransientPopovers()
	v.app.AgentRuntime.LeaveExtensions()
	v.app.LeavePluginRailPage()
	v.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays, kit.DomainChat, kit.DomainSidebar)
	if host.OpenLooseNewChat != nil {
		host.OpenLooseNewChat()
	} else if host.OpenSession != nil {
		host.OpenSession("")
	}
	return true
}

func buildApplicationMenu(window *mygo.Window, a *state.App, h *Host, showMain func()) *mygo.Menu {
	return BuildApplicationMenuFor(locales.In(mygo.App.Locale()), window, a, h, showMain)
}

func BuildApplicationMenuFor(m locales.Messages, window *mygo.Window, a *state.App, h *Host, showMain func()) *mygo.Menu {
	host := h.orEmpty()
	v := newView(a, host)
	var top []*mygo.MenuItem
	if runtime.GOOS == "darwin" {
		top = append(top, &mygo.MenuItem{
			Label: "Plume",
			Submenu: []*mygo.MenuItem{
				{Label: m.MenuAboutApp(), Role: mygo.RoleAbout},
				mygo.Separator(),
				{
					Label:       m.MenuSettings(),
					Accelerator: "CmdOrCtrl+,",
					Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
						window.Update(func() {
							if v.hasBlockingNavModal(true, true) {
								showMain()
								return
							}
							a.OpenSettings("")
							showMain()
						})
					},
				},
				mygo.Separator(),
				{Role: mygo.RoleHide},
				{Role: mygo.RoleHideOthers},
				{Role: mygo.RoleUnhide},
				mygo.Separator(),
				{Role: mygo.RoleQuit},
			},
		})
	}
	top = append(top,
		&mygo.MenuItem{
			Label: m.MenuFile(),
			Submenu: []*mygo.MenuItem{
				{
					Label:       m.MenuNewChat(),
					Accelerator: "CmdOrCtrl+N",
					Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
						window.Update(func() {
							v.triggerNewChatAction()
							showMain()
						})
					},
				},
				{
					Label:       m.MenuCommandPalette(),
					Accelerator: "CmdOrCtrl+K",
					Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
						window.Update(func() {
							mainWin := a.MainWindow()
							if mainWin.CmdK.Open {
								mainWin.CmdK.Open = false
								mainWin.SyncCmdKSignals()
								a.Signals.Notify(kit.DomainOverlays)
								showMain()
								return
							}
							if v.hasBlockingNavModal(true, false) {
								showMain()
								return
							}
							a.CloseSettings()
							mainWin.CloseTransientPopovers()
							mainWin.CmdK.Open = true
							mainWin.CmdK.Query = ""
							mainWin.CmdK.Active = 0
							mainWin.SyncCmdKSignals()
							a.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
							showMain()
						})
					},
				},
				mygo.Separator(),
				{Role: mygo.RoleClose},
			},
		},
		&mygo.MenuItem{
			Label: m.MenuEdit(),
			Submenu: []*mygo.MenuItem{
				{Role: mygo.RoleUndo},
				{Role: mygo.RoleRedo},
				mygo.Separator(),
				{Role: mygo.RoleCut},
				{Role: mygo.RoleCopy},
				{Role: mygo.RolePaste},
				{Role: mygo.RoleDelete},
				{Role: mygo.RoleSelectAll},
			},
		},
		&mygo.MenuItem{
			Label: m.MenuView(),
			Submenu: []*mygo.MenuItem{
				{
					Label:       m.MenuToggleSidebar(),
					Accelerator: "CmdOrCtrl+B",
					Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
						window.Update(func() {
							if v.hasBlockingNavModal(false, false) || a.Settings.SettingsOpen {
								showMain()
								return
							}
							v.toggleSidebarClean()
							showMain()
						})
					},
				},
				{
					Label:       m.MenuToggleTerminal(),
					Accelerator: "Ctrl+`",
					Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
						window.Update(func() {
							if v.hasBlockingNavModal(false, false) {
								showMain()
								return
							}
							a.MainWindow().CloseTransientPopovers()
							a.AgentRuntime.LeaveExtensions()
							a.LeavePluginRailPage()
							if host.TogglePanelKindShortcut != nil {
								host.TogglePanelKindShortcut(state.PanelTerminal)
							}
							a.Signals.Notify(kit.DomainPanel, kit.DomainSidebar, kit.DomainOverlays)
							showMain()
						})
					},
				},
				{
					Label:       m.MenuProjectFiles(),
					Accelerator: "CmdOrCtrl+P",
					Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
						window.Update(func() {
							if v.hasBlockingNavModal(false, false) {
								showMain()
								return
							}
							a.MainWindow().CloseTransientPopovers()
							a.AgentRuntime.LeaveExtensions()
							a.LeavePluginRailPage()
							if host.TogglePanelKindShortcut != nil {
								host.TogglePanelKindShortcut(state.PanelFiles)
							}
							a.Signals.Notify(kit.DomainPanel, kit.DomainSidebar, kit.DomainOverlays)
							showMain()
						})
					},
				},
				{
					Label:       m.MenuGitPanel(),
					Accelerator: "CmdOrCtrl+Shift+R",
					Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
						window.Update(func() {
							if v.hasBlockingNavModal(false, false) {
								showMain()
								return
							}
							a.MainWindow().CloseTransientPopovers()
							a.AgentRuntime.LeaveExtensions()
							a.LeavePluginRailPage()
							if host.TogglePanelKindShortcut != nil {
								host.TogglePanelKindShortcut(state.PanelGit)
							}
							a.Signals.Notify(kit.DomainPanel, kit.DomainSidebar, kit.DomainOverlays)
							showMain()
						})
					},
				},
				mygo.Separator(),
				{Role: mygo.RoleToggleFullScreen},
			},
		},
		&mygo.MenuItem{
			Label: m.MenuWindow(),
			Submenu: []*mygo.MenuItem{
				{Role: mygo.RoleMinimize},
				{Role: mygo.RoleZoom},
			},
		},
	)
	return mygo.NewMenu(top)
}
