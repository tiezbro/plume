// sidebar_session_menu.go 渲染会话右键/更多操作菜单。
package sessions

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// buildSessionMenu 通过统一 PopoverHostKeyed 托管 190px 会话动作菜单生命周期，
// 保证开合零位移原位缩放、关闭完整内容淡出，以及主菜单与「移动到项目」原地无缝切页。
func (a *view) buildSessionMenu(win *state.WindowScope) {
	if win == nil {
		win = a.mainWin
	}
	c := ui.Current()
	overlay.PopoverHostKeyed(func() string {
		_ = a.signals.Watch(kit.DomainOverlays)
		_ = a.signals.Watch(kit.DomainSidebar)
		menu := a.sessionList.Menu
		if menu == nil {
			return ""
		}
		anchor, _ := a.resolveSessionMenuAnchor(menu, win)
		if !menu.FromPoint && !anchor.Valid() {
			return fmt.Sprintf("pending:%p:%s", menu, menu.SessionID)
		}
		return fmt.Sprintf("ready:%p:%s:%t:%s", menu, menu.SessionID, menu.BelowAnchor, c.Locale())
	}, overlay.PopoverHostOptions{}, func(activeKey string) {
		menu := a.sessionList.Menu
		if menu == nil {
			return
		}
		if strings.HasPrefix(activeKey, "pending:") {
			// 允许同帧侧栏行 revealMemo 挂载 moreBtn 并回填锚点，次帧若仍无锚点则自动收起。
			pendingMenu := menu
			ui.Current().Post(func() {
				if a.sessionList.Menu != pendingMenu {
					return
				}
				if anc, _ := a.resolveSessionMenuAnchor(pendingMenu, win); !anc.Valid() {
					a.closeSessionMenu()
					a.signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
				}
			})
			return
		}
		anchor, _ := a.resolveSessionMenuAnchor(menu, win)
		a.renderActiveSessionMenu(menu, anchor, ui.Untrack(c.Locale), win)
	})
}

func (a *view) renderActiveSessionMenu(menu *state.SessionMenuState, anchor ui.Element, locale string, win *state.WindowScope) {
	summary, ok := a.findSession(menu.SessionID)
	if !ok {
		a.closeSessionMenu()
		return
	}
	c := ui.Current()
	m := locales.In(locale)
	popoutPaneID := ""
	if win != nil && win.Popout {
		if cp := win.AnchorPane(); cp != nil && cp.ID != "" {
			popoutPaneID = cp.ID
		} else {
			popoutPaneID = win.WindowID
		}
	} else {
		popoutPaneID = a.windowPopoutPaneID()
	}
	closeMenu := func() {
		a.closeSessionMenu()
		a.signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
	}

	var (
		disposed         bool
		openInRowHovered bool
		submenuHovered   bool
		cancelLeave      func()
	)
	stopLeaveTimer := func() {
		if cancelLeave != nil {
			cancelLeave()
			cancelLeave = nil
		}
	}
	ui.OnCleanup(func() {
		disposed = true
		stopLeaveTimer()
	})

	scheduleSubmenuLeave := func() {
		if disposed || !menu.OpenInSubmenu || openInRowHovered || submenuHovered {
			return
		}
		stopLeaveTimer()
		expectedLeave := c.Now()
		menu.OpenInLeaveAt = expectedLeave
		cancelLeave = c.After(sessionSubmenuLeaveDelay, func() {
			cancelLeave = nil
			if disposed || a.sessionList.Menu != menu || openInRowHovered || submenuHovered || !menu.OpenInLeaveAt.Equal(expectedLeave) {
				return
			}
			menu.OpenInSubmenu = false
			menu.OpenInLeaveAt = time.Time{}
			menu.OpenInPointerInside = false
			a.signals.Notify(kit.DomainOverlays)
		})
	}

	menuLabelFn := func() string {
		_ = a.signals.Watch(kit.DomainOverlays)
		if menu.Mode == "projects" {
			return m.SessionMoveTargetLabel()
		}
		return m.SessionMenuLabel()
	}
	spec := overlay.PopoverSpec{
		Key:       "session-menu-" + summary.ID,
		Placement: overlay.PlacementRight,
		Align:     overlay.AlignStart,
		Width:     SessionMenuWidth,
		Role:      ui.RoleMenu,
		Label:     menuLabelFn,
		OnClose:   closeMenu,
	}
	switch {
	case menu.FromPoint:
		spec.FromPoint = true
		spec.Point = menu.Point
		spec.Placement = overlay.PlacementBottom
	case menu.BelowAnchor:
		anchorHandle, colHandle := a.resolveSessionMenuAnchor(menu, win)
		spec.Anchor = anchorHandle
		spec.Column = colHandle
		spec.Placement = overlay.PlacementBottom
		spec.HandleEscape = true
		spec.OnCard = func(card ui.Element) {
			card.OverlayShortcut(0, ui.KeyEscape, func() {
				closeMenu()
				if anchorHandle != (ui.Element{}) {
					anchorHandle.Focus()
				}
			})
		}
	default:
		spec.Anchor = anchor
	}

	r := theme.Reader()
	isRunning := a.hasRunningSessionOrSubsessions(summary.ID)
	var mainPluginItems, openInPluginItems []stateplugins.SidebarMenuItem
	if a.rt != nil && a.rt.Ext != nil && a.rt.Ext.Plugins != nil {
		req := a.sidebarSessionReq(summary, menu.BelowAnchor)
		for _, item := range a.rt.Ext.Plugins.SidebarMenuItems(req, m) {
			if item.Placement == stateplugins.SidebarMenuOpenIn {
				openInPluginItems = append(openInPluginItems, item)
			} else {
				mainPluginItems = append(mainPluginItems, item)
			}
		}
	}

	mainCtx := sessionMenuMainCtx{
		r:                    r,
		menu:                 menu,
		summary:              summary,
		m:                    m,
		popoutPaneID:         popoutPaneID,
		isRunning:            isRunning,
		mainPluginItems:      mainPluginItems,
		closeMenu:            closeMenu,
		stopLeaveTimer:       stopLeaveTimer,
		disposed:             &disposed,
		openInRowHovered:     &openInRowHovered,
		scheduleSubmenuLeave: scheduleSubmenuLeave,
	}
	spec.Body = func(_ ui.Element) {
		// 模式切换在卡片内部原地更新（退场期间维持最后一次 menu.Mode 不清空子节点，保证零空壳淡出）。
		ui.DynamicOn(func() string {
			_ = a.signals.Watch(kit.DomainOverlays)
			return menu.Mode
		}, func(curMode string) {
			if curMode == "projects" {
				a.buildSessionMenuProjectsPage(menu, summary, m)
				return
			}
			a.renderSessionMenuMainItems(mainCtx)
		})
	}
	overlay.Popover(spec)

	overlay.PopoverHost(func() bool {
		_ = a.signals.Watch(kit.DomainOverlays)
		return a.sessionList.Menu == menu && menu.Mode == "" && menu.OpenInSubmenu
	}, overlay.PopoverHostOptions{}, func() {
		a.buildSessionOpenInSubmenu(menu, summary, openInPluginItems, func(in bool) {
			if disposed {
				return
			}
			submenuHovered = in
			if in {
				stopLeaveTimer()
				menu.OpenInPointerInside = true
				menu.OpenInLeaveAt = time.Time{}
				return
			}
			scheduleSubmenuLeave()
		})
	})
}

type sessionMenuMainCtx struct {
	r                    ui.Reader[theme.Palette]
	menu                 *state.SessionMenuState
	summary              session.Summary
	m                    locales.Messages
	popoutPaneID         string
	isRunning            bool
	mainPluginItems      []stateplugins.SidebarMenuItem
	closeMenu            func()
	stopLeaveTimer       func()
	disposed             *bool
	openInRowHovered     *bool
	scheduleSubmenuLeave func()
}

func (a *view) renderSessionMenuMainItems(ctx sessionMenuMainCtx) {
	c := ui.Current()
	r, menu, summary, m := ctx.r, ctx.menu, ctx.summary, ctx.m
	popoutPaneID, isRunning, mainPluginItems := ctx.popoutPaneID, ctx.isRunning, ctx.mainPluginItems
	closeMenu, stopLeaveTimer, scheduleSubmenuLeave := ctx.closeMenu, ctx.stopLeaveTimer, ctx.scheduleSubmenuLeave
	disposed, openInRowHovered := ctx.disposed, ctx.openInRowHovered
	if summary.Steward != "" {
		a.sessionMenuItem("smenu-stop-steward", icons.ShieldCheck, m.StewardStopButton(), false, 0, func() {
			closeMenu()
			a.stopSessionSteward(summary.ID)
		})
	}
	if !summary.Archived {
		pinIcon, pinLabel := icons.Pin, m.SessionMenuPin()
		if summary.Pinned {
			pinIcon, pinLabel = icons.PinOff, m.SessionMenuUnpin()
		}
		a.sessionMenuItem("smenu-pin", pinIcon, pinLabel, false, 0, func() {
			closeMenu()
			a.setSessionPinned(summary.ID, !summary.Pinned)
		})
	}
	a.sessionMenuItem("smenu-rename", icons.Pencil, m.SessionMenuRename(), false, 0, func() {
		a.openSessionRenameFor(summary, popoutPaneID)
	})
	archiveIcon, archiveLabel := icons.Archive, m.SessionMenuArchive()
	if summary.Archived {
		archiveIcon, archiveLabel = icons.ArchiveRestore, m.SettingsArchivedRestore()
	}
	a.sessionMenuItem("smenu-archive", archiveIcon, archiveLabel, false, 0, func() {
		closeMenu()
		a.setSessionArchived(summary.ID, !summary.Archived)
	})
	if !summary.Archived {
		readIcon, readLabel := icons.Mail, m.SessionMenuMarkUnread()
		if summary.Unread {
			readIcon, readLabel = icons.MailOpen, m.SessionMenuMarkRead()
		}
		a.sessionMenuItem("smenu-unread", readIcon, readLabel, false, 0, func() {
			closeMenu()
			a.setSessionUnreadWithToast(summary.ID, !summary.Unread, true)
		})
	}

	overlay.MenuSeparator()
	overlay.MenuItem(overlay.MenuItemSpec{
		Key:      "smenu-project",
		Icon:     icons.Folder,
		IconSize: 13,
		Title:    m.SessionMenuProject(),
		Disabled: isRunning,
		OnClick: func() {
			stopLeaveTimer()
			menu.Mode = "projects"
			menu.OpenInSubmenu = false
			a.signals.Notify(kit.DomainOverlays)
		},
	})
	openInBtn := overlay.MenuItem(overlay.MenuItemSpec{
		Key:          "smenu-open-in",
		Icon:         icons.ExternalLink,
		IconSize:     13,
		Title:        m.SessionMenuOpenIn(),
		TrailingIcon: icons.Chevron,
		TrailingSize: 13,
		Ref:          &menu.OpenInAnchorHandle,
		OnClick: func() {
			stopLeaveTimer()
			menu.OpenInSubmenu = true
			menu.OpenInLeaveAt = time.Time{}
			menu.OpenInPointerInside = *openInRowHovered
			a.signals.Notify(kit.DomainOverlays)
		},
	})
	openInBtn.Style(theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		_ = a.signals.Watch(kit.DomainOverlays)
		bg := s.Transparent
		if a.sessionList.Menu == menu && menu.OpenInSubmenu {
			bg = cur.CardHover
		}
		return s.Of(
			s.Background(bg),
			s.Hover(s.Background(cur.CardHover)),
			s.Pressed(s.Background(cur.Elevated)),
			theme.HoverAttr(cur.Animating),
		)
	}))
	openInBtn.OnHover(func(in bool) {
		if *disposed {
			return
		}
		*openInRowHovered = in
		menu.OpenInRowWasHovered = in
		if in {
			stopLeaveTimer()
			menu.OpenInPointerInside = true
			menu.OpenInLeaveAt = time.Time{}
			if !menu.OpenInSubmenu {
				menu.OpenInSubmenu = true
				a.signals.Notify(kit.DomainOverlays)
			}
			return
		}
		scheduleSubmenuLeave()
	})
	if len(mainPluginItems) > 0 {
		overlay.MenuSeparator()
		a.renderSidebarPluginMenuItems("smenu-main-plugin", mainPluginItems)
	}

	overlay.MenuSeparator()
	if cwd := a.sessionCWD(summary.ID); cwd != "" {
		dir := cwd
		a.sessionMenuItem("smenu-reveal-cwd", icons.CornerUpRight, m.SettingsRevealInFinder(), false, 0, func() {
			closeMenu()
			mygo.Shell.ShowItemInFolder(dir)
		})
		a.sessionMenuItem("smenu-copy-cwd", icons.Copy, m.SessionMenuCopyCWD(), false, 0, func() {
			c.WriteClipboard(dir)
			closeMenu()
			a.pushToast(ui.Toast{Title: locales.SessionMenuCopiedCWDToast(), Type: "success"})
		})
	}
	a.sessionMenuItem("smenu-export-db", icons.FileDown, m.SessionMenuExportSQLite(), false, 0, func() {
		closeMenu()
		if a.host.ExportSessionSQLite != nil {
			a.host.ExportSessionSQLite(summary.ID)
		}
	})
	a.sessionMenuItem("smenu-export-md", icons.FileDown, m.SessionMenuExportMarkdown(), false, 0, func() {
		closeMenu()
		if a.host.ExportSessionMarkdown != nil {
			a.host.ExportSessionMarkdown(summary.ID)
		}
	})
	a.sessionMenuItem("smenu-view-trace", icons.History, m.SessionMenuViewTrace(), false, 0, func() {
		closeMenu()
		if a.host.OpenTracePanel != nil {
			a.host.OpenTracePanel(summary.ID)
			if popoutPaneID != "" {
				if a.rt != nil && a.rt.HasDispatch() {
					a.rt.Dispatch(func() {})
				}
				if a.hostBridge.FocusMainWindow != nil {
					a.hostBridge.FocusMainWindow()
				}
			}
		}
	})
	a.sessionMenuItem("smenu-copy-id", icons.Copy, m.SessionMenuCopyID(), false, 0, func() {
		c.WriteClipboard(summary.ID)
		closeMenu()
		a.pushToast(ui.Toast{Title: locales.SessionMenuCopiedIDToast(), Type: "success"})
	})

	overlay.MenuSeparator()
	a.sessionMenuItem("smenu-delete", icons.Trash2, m.CommonDelete(), true, 0, func() {
		a.openSessionDeleteConfirmFor(summary, popoutPaneID)
	})
}

func (a *view) sessionMenuItem(key string, icon *ui.SVG, label string, danger bool, _ float32, onClick func()) {
	overlay.MenuItem(overlay.MenuItemSpec{
		Key:      key,
		Icon:     icon,
		IconSize: 13,
		Title:    label,
		Danger:   danger,
		OnClick:  onClick,
	})
}
