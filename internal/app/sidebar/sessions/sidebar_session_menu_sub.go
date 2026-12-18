// sidebar_session_menu_sub.go 渲染项目排序菜单、会话菜单「项目」原地切换页与「打开方式」悬停子菜单。
package sessions

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
)

func (a *view) resolveSessionMenuAnchor(menu *state.SessionMenuState, win *state.WindowScope) (anchor, col ui.Element) {
	if menu == nil || menu.FromPoint {
		return ui.Element{}, ui.Element{}
	}
	if menu.BelowAnchor {
		anchor, col = a.app.ChatTitleMenuHandle, a.app.ChatPaneHandle
		if win == nil {
			win = a.app.CurrentWindow()
		}
		if cp := win.AnchorPane(); cp != nil && cp.IsPopout() {
			anchor, col = cp.TitleMenuHandle, cp.PaneHandle
		} else if a.app.Composer.Panes.IsSplit() {
			if cp := a.app.Composer.Panes.PaneForSession(menu.SessionID); cp != nil {
				anchor, col = cp.TitleMenuHandle, cp.PaneHandle
			}
		}
		return anchor, col
	}
	if h := a.app.SessionMenuAnchorHandle; h.Valid() {
		return h, ui.Element{}
	}
	return ui.Element{}, ui.Element{}
}

// buildProjectSortMenu 通过统一 PopoverHost 托管「项目」标题右侧的列表排序与展开/收起菜单。
func (a *view) buildProjectSortMenu() {
	overlay.PopoverHost(func() bool {
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		_ = a.app.Signals.Watch(kit.DomainSidebar)
		return a.app.SessionList.ProjectSortMenuOpen && a.app.SessionList.ProjectSortBtnHandle.Valid()
	}, overlay.PopoverHostOptions{}, func() {
		anchor := a.app.SessionList.ProjectSortBtnHandle
		if !anchor.Valid() {
			return
		}
		closeMenu := func() {
			a.app.SessionList.ProjectSortMenuOpen = false
			a.app.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
		}
		overlay.Popover(overlay.PopoverSpec{
			Key:       "project-sort-menu",
			Anchor:    anchor,
			Placement: overlay.PlacementBottom,
			Align:     overlay.AlignEnd,
			Width:     overlay.PopoverWidthCompact,
			Role:      ui.RoleMenu,
			Label:     locales.ProjectSortMenuLabel,
			OnClose:   closeMenu,
			Body: func(_ ui.Element) {
				c := ui.Current()
				type sortBodyKey struct {
					mode         string
					allCollapsed bool
					projCount    int
					locale       string
				}
				ui.DynamicOn(func() sortBodyKey {
					_ = a.app.Signals.Watch(kit.DomainSidebar)
					_ = a.app.Signals.Watch(kit.DomainSettings)
					allCollapsed := len(a.app.Projects) > 0
					for _, proj := range a.app.Projects {
						if !a.isSectionCollapsed(state.ProjectKeyPrefix + proj.ID) {
							allCollapsed = false
							break
						}
					}
					return sortBodyKey{
						mode:         a.app.Prefs.ResolvedProjectSortMode(),
						allCollapsed: allCollapsed,
						projCount:    len(a.app.Projects),
						locale:       c.Locale(),
					}
				}, func(sk sortBodyKey) {
					curM := locales.In(sk.locale)
					overlay.MenuSection("psort-label", curM.ProjectSortBy(), 4)
					sortOpts := []struct {
						mode, label string
						icon        *ui.SVG
					}{
						{"manual", curM.ProjectSortManual(), icons.GripVertical},
						{"updated", curM.ProjectSortUpdated(), icons.Clock},
						{"created", curM.ProjectSortCreated(), icons.CalendarPlus},
					}
					for _, opt := range sortOpts {
						mode := opt.mode
						overlay.MenuItem(overlay.MenuItemSpec{
							Key:      "psort-" + mode,
							Icon:     opt.icon,
							IconSize: 14,
							Title:    opt.label,
							Selected: func() bool { return sk.mode == mode },
							OnClick: func() {
								closeMenu()
								if a.host.SetGlobalProjectSortMode != nil {
									a.host.SetGlobalProjectSortMode(mode)
								}
							},
						})
					}
					if sk.projCount > 0 {
						overlay.MenuSeparator()
						foldKey := "psort-collapse-all"
						foldIcon := icons.ChevronsDownUp
						foldTitle := curM.ProjectCollapseAll()
						nextCollapsed := true
						if sk.allCollapsed {
							foldKey = "psort-expand-all"
							foldIcon = icons.ChevronsUpDown
							foldTitle = curM.ProjectExpandAll()
							nextCollapsed = false
						}
						overlay.MenuItem(overlay.MenuItemSpec{
							Key: foldKey, Icon: foldIcon, IconSize: 14, Title: foldTitle,
							OnClick: func() {
								closeMenu()
								if a.host.SetAllProjectsCollapsed != nil {
									a.host.SetAllProjectsCollapsed(nextCollapsed)
								}
							},
						})
					}
				})
			},
		})
	})
}

// buildSessionMenuProjectsPage 在同一菜单卡片内渲染「返回 / 项目列表 / 从 X 中移除」页面（对齐旧版 SessionMenu mode="projects"）。
func (a *view) buildSessionMenuProjectsPage(menu *state.SessionMenuState, summary session.Summary, m locales.Messages) {
	isRunning := a.hasRunningSessionOrSubsessions(summary.ID)
	curProj, _ := a.app.FindProject(summary.ProjectID)
	closeMenu := func() {
		a.app.CloseSessionMenu()
		a.app.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
	}

	overlay.MenuItem(overlay.MenuItemSpec{
		Key:      "smenu-proj-back",
		Icon:     icons.FolderInput,
		IconSize: 13,
		Title:    locales.CommonBack(),
		OnClick: func() {
			menu.Mode = ""
			a.app.Signals.Notify(kit.DomainOverlays)
		},
	})
	overlay.MenuSeparator()

	for _, proj := range a.app.Projects {
		prj := proj
		isCurrent := summary.ProjectID == prj.ID
		trailing := ""
		if isCurrent {
			trailing = locales.SessionMenuCurrentProject()
		}
		overlay.MenuItem(overlay.MenuItemSpec{
			Key:          "smenu-proj-" + prj.ID,
			Icon:         icons.Folder,
			IconSize:     13,
			Title:        prj.Name,
			TrailingText: trailing,
			Disabled:     isRunning || isCurrent,
			OnClick: func() {
				closeMenu()
				if a.host.MoveSessionToProject != nil {
					a.host.MoveSessionToProject(summary.ID, prj.ID)
				}
			},
		})
	}

	if summary.ProjectID != "" {
		removeName := m.SessionMenuProject()
		if curProj != nil && curProj.Name != "" {
			removeName = curProj.Name
		}
		overlay.MenuSeparator()
		overlay.MenuItem(overlay.MenuItemSpec{
			Key:      "smenu-proj-remove",
			Icon:     icons.FolderInput,
			IconSize: 13,
			Title:    locales.SessionMenuRemoveFrom(removeName),
			Disabled: isRunning,
			OnClick: func() {
				closeMenu()
				if a.host.MoveSessionToProject != nil {
					a.host.MoveSessionToProject(summary.ID, "")
				}
			},
		})
	}
}

// renderSidebarPluginMenuItems 渲染由侧栏插件贡献的上下文或「打开方式」子菜单条目。
func (a *view) renderSidebarPluginMenuItems(keyPrefix string, items []stateplugins.SidebarMenuItem) {
	for idx, item := range items {
		if item.Title == "" {
			continue
		}
		key := item.Key
		if key == "" {
			key = fmt.Sprintf("%d", idx)
		}
		onClick := item.OnClick
		overlay.MenuItem(overlay.MenuItemSpec{
			Key:          keyPrefix + "-" + key,
			Icon:         item.Icon,
			IconSize:     13,
			Title:        item.Title,
			TrailingText: item.TrailingText,
			Disabled:     item.Disabled,
			Danger:       item.Danger,
			OnClick: func() {
				a.app.CloseSessionMenu()
				a.app.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
				if onClick != nil {
					onClick()
				}
			},
		})
	}
}

// buildSessionOpenInSubmenu 渲染「打开方式 ›」右侧悬停子菜单，并经 onHover 协同 160ms 离开宽限计时。
func (a *view) buildSessionOpenInSubmenu(
	menu *state.SessionMenuState,
	summary session.Summary,
	openInItems []stateplugins.SidebarMenuItem,
	onHover func(bool),
) {
	if a.app.SessionList.Menu != menu || menu.Mode != "" || !menu.OpenInSubmenu {
		return
	}
	overlay.Popover(overlay.PopoverSpec{
		Key:       "session-openin-submenu-" + summary.ID,
		Anchor:    menu.OpenInAnchorHandle,
		Placement: overlay.PlacementRight,
		Align:     overlay.AlignStart,
		Width:     SessionMenuWidth,
		MaxHeight: overlay.PopoverMaxHeight,
		Role:      ui.RoleMenu,
		Label:     locales.SessionMenuOpenIn,
		OnClose: func() {
			menu.OpenInSubmenu = false
			menu.OpenInLeaveAt = time.Time{}
			menu.OpenInPointerInside = false
			a.app.Signals.Notify(kit.DomainOverlays)
		},
		OnCard: func(card ui.Element) {
			if onHover != nil {
				card.OnHover(onHover)
			}
		},
		Body: func(_ ui.Element) {
			overlay.MenuItem(overlay.MenuItemSpec{
				Key:      "smenu-open-window",
				Icon:     icons.ExternalLink,
				IconSize: 13,
				Title:    locales.SessionMenuNewWindow(),
				OnClick: func() {
					a.app.CloseSessionMenu()
					a.app.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
					if a.host.OpenSessionWindow != nil {
						a.host.OpenSessionWindow(summary.ID)
					}
				},
			})
			if !menu.BelowAnchor && summary.ID != "" && a.app.Prefs.IsSplitViewEnabled() && a.host.OpenSplitSession != nil {
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:      "smenu-open-split",
					Icon:     icons.Columns,
					IconSize: 13,
					Title:    locales.SplitMenuOpenIn(),
					OnClick: func() {
						a.app.CloseSessionMenu()
						a.app.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
						a.host.OpenSplitSession(summary.ID)
					},
				})
			}
			a.renderSidebarPluginMenuItems("smenu-openin-plugin", openInItems)
		},
	})
}
