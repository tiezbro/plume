// sidebar_shortcuts_picker.go 渲染统一的「自定义侧栏导航」分区管理浮层（静息极净 + 原生指针拖拽排序与跨区拖入 + Hover/Focus 轻显操作）、溢出更多菜单与右键上下文菜单。
package rail

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const navCustomizerRevealDuration = 120 * time.Millisecond

func (a *view) buildSidebarShortcutsPicker() {
	a.buildTopNavMorePopover()
	a.buildShortcutListMorePopover()
	a.buildSidebarShortcutContextMenu()

	st := &a.app.SessionList.Shortcuts
	overlay.PopoverHost(func() bool {
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		return st.TopNavPickerOpen || st.PickerOpen
	}, overlay.PopoverHostOptions{}, func() {
		anchor := st.TopAnchorHandle
		fallback := ui.Point{X: kit.SidebarDefaultWidth + 8, Y: kit.MainToolbarHeight + 44}
		if st.TopNavPickerOpen || !anchor.Valid() {
			anchor = st.TopNavAnchorHandle
			fallback = ui.Point{X: kit.SidebarDefaultWidth + 8, Y: kit.MainToolbarHeight + 8}
		}
		a.buildUnifiedNavCustomizerPopover(anchor, fallback)
	})
}

// buildUnifiedNavCustomizerPopover 在单一浮层内极净分区管理顶部导航栏、快捷列表与未固定功能，支持原生指针上下拖拽与跨区拖入。
func (a *view) buildUnifiedNavCustomizerPopover(anchor ui.Element, fallback ui.Point) {
	c := ui.Current()
	r := theme.Reader()
	drag := newPickerDragController(a)
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })

	spec := overlay.PopoverSpec{
		Key:         "sidebar-nav-customizer",
		Anchor:      anchor,
		Placement:   overlay.PlacementRight,
		Align:       overlay.AlignStart,
		Width:       280,
		MaxHeight:   460,
		Surface:     overlay.SurfaceMenu,
		ClosePolicy: overlay.KeepOpen,
		Role:        ui.RoleDialog,
		Label:       func() string { return locales.SidebarNavCustomize() },
		OnClose: func() {
			drag.reset()
			a.closeUnifiedNavCustomizer()
		},
	}
	if !anchor.Valid() {
		spec.Anchor = ui.Element{}
		spec.FromPoint = true
		spec.Point = fallback
		spec.Placement = overlay.PlacementRight
	}

	spec.Body = func(_ ui.Element) {
		ui.DynamicOn(func() string {
			_ = a.app.Signals.Watch(kit.DomainSidebar)
			_ = a.app.Signals.Watch(kit.DomainPlugins)
			catalog := a.buildShortcutCatalog(locales.In(c.Locale()))
			topNavPinned, listPinned := a.resolveDualNavPinned(catalog)
			var b strings.Builder
			fmt.Fprintf(&b, "%s:%v:%v|", c.Locale(), a.app.Prefs.HasCustomSidebarTopNav(), a.app.Prefs.HasCustomSidebarShortcuts())
			for _, it := range topNavPinned {
				b.WriteString(it.ID + ",")
			}
			b.WriteByte('|')
			for _, it := range listPinned {
				b.WriteString(it.ID + ",")
			}
			b.WriteByte('|')
			for _, it := range catalog {
				b.WriteString(it.ID + "=" + it.Title + ",")
			}
			return b.String()
		}, func(key string) {
			m := locales.In(strings.SplitN(key, ":", 2)[0]) // 键以语言开头，body 用键里的语言
			catalog := a.buildShortcutCatalog(m)
			topNavPinned, listPinned := a.resolveDualNavPinned(catalog)

			assigned := make(map[string]bool, len(topNavPinned)+len(listPinned))
			topIDs := make([]string, 0, len(topNavPinned))
			for _, it := range topNavPinned {
				assigned[it.ID] = true
				topIDs = append(topIDs, it.ID)
			}
			listIDs := make([]string, 0, len(listPinned))
			for _, it := range listPinned {
				assigned[it.ID] = true
				listIDs = append(listIDs, it.ID)
			}
			var available []sidebarShortcutItem
			for _, it := range catalog {
				if !assigned[it.ID] && it.ID != state.SidebarTopNavHome {
					available = append(available, it)
				}
			}
			drag.syncCatalog(topIDs, listIDs, catalog)

			ui.Column().Style(s.Width(s.Fill), s.Gap(theme.Space2)).Children(func() {
				ui.Row().Key("nav-cust-header").Style(
					s.Width(s.Fill), s.Height(26), s.Padding(theme.Space2, theme.Space6, theme.Space4, theme.Space8),
					s.Align(s.Center), s.Gap(theme.Space6),
				).Children(func() {
					ui.Text(m.SidebarNavCustomize()).Style(s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium), s.TextColor(inkMuted), s.SingleLine(true))
					ui.Spacer()
					if a.app.Prefs.HasCustomSidebarTopNav() || a.app.Prefs.HasCustomSidebarShortcuts() {
						a.buildNavPillAction(r, "nav-cust-reset", m.SidebarNavReset(), m.SidebarNavReset(), false, func() {
							drag.reset()
							a.app.Prefs.ResetAllSidebarNav()
							a.app.SavePreferences()
							a.app.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
						})
					}
				})

				a.buildNavCustomizerSectionHeader(r, m.SidebarNavTopTitle(), m.SidebarNavDragHint())
				ui.Column().Key("nav-cust-zone-top").Ref(&drag.topZone).Style(s.Width(s.Fill), s.Gap(1)).Children(func() {
					for i, it := range topNavPinned {
						idx := i
						ui.Show(func() bool { return drag.showDropLine(navZoneTop, idx) }, func() {
							drawShortcutDropLine("nav-cust-drop-top-"+it.ID, r)
						})
						a.buildNavPinnedRow(r, drag, navZoneTop, it, idx, len(topNavPinned), topIDs, m)
					}
					endIdx := len(topNavPinned)
					ui.Show(func() bool { return drag.showDropLine(navZoneTop, endIdx) }, func() {
						drawShortcutDropLine("nav-cust-drop-top-end", r)
					})
				})

				overlay.MenuSeparator()

				a.buildNavCustomizerSectionHeader(r, m.SidebarNavListTitle(), m.SidebarNavListHint())
				ui.Column().Key("nav-cust-zone-list").Ref(&drag.listZone).Style(s.Width(s.Fill), s.Gap(1)).Children(func() {
					if len(listPinned) == 0 {
						ui.Show(func() bool { return !drag.active.Get().Started }, func() {
							ui.Box().Style(s.Width(s.Fill), s.Padding(theme.Space4, theme.Space8)).Children(func() {
								ui.Text(m.SidebarNavEmpty()).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })))
							})
						})
						ui.Show(func() bool { return drag.active.Get().Started }, func() {
							drag.buildDropZoneHint("nav-cust-list-empty-drop", navZoneList, m.SidebarNavDropHere(), r)
						})
					} else {
						for i, it := range listPinned {
							idx := i
							ui.Show(func() bool { return drag.showDropLine(navZoneList, idx) }, func() {
								drawShortcutDropLine("nav-cust-drop-list-"+it.ID, r)
							})
							a.buildNavPinnedRow(r, drag, navZoneList, it, idx, len(listPinned), listIDs, m)
						}
						endIdx := len(listPinned)
						ui.Show(func() bool { return drag.showDropLine(navZoneList, endIdx) }, func() {
							drawShortcutDropLine("nav-cust-drop-list-end", r)
						})
					}
				})

				if len(available) > 0 {
					overlay.MenuSeparator()
					a.buildNavCustomizerSectionHeader(r, m.SidebarNavAvailable(), m.SidebarNavAvailableHint())
					ui.Column().Key("nav-cust-zone-avail").Ref(&drag.availZone).Style(
						s.Width(s.Fill), s.Gap(1), s.Radius(theme.Space6), s.BorderWidth(1),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							if drag.isZoneDropHighlight(navZoneAvail) {
								return s.Of(
									s.Background(cur.Accent.Alpha(theme.Lerp(0.06, 0.12, cur.DarkMix))),
									s.BorderColor(cur.Accent.Alpha(0.40)),
								)
							}
							return s.Of(s.Background(s.Transparent), s.BorderColor(s.Transparent))
						}),
					).Children(func() {
						for _, it := range available {
							a.buildNavAvailableRow(r, drag, it, m)
						}
					})
				} else {
					a.buildNavUnpinDropTarget(drag, r, m)
				}
			})
		})
	}
	overlay.Popover(spec)
	drag.buildGhostOverlay(r)
}

func (a *view) buildNavCustomizerSectionHeader(r ui.Reader[theme.Palette], title, hint string) {
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	hintCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint.Alpha(0.75) })
	ui.Row().Style(s.Width(s.Fill), s.Padding(theme.Space2, theme.Space8), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
		ui.Text(title).Style(s.FontSize(11), s.FontWeight(theme.WeightMedium), s.TextColor(inkFaint), s.SingleLine(true))
		ui.Spacer()
		ui.Text(hint).Style(s.FontSize(10.5), s.TextColor(hintCol), s.SingleLine(true))
	})
}

func (a *view) buildNavPinnedRow(
	r ui.Reader[theme.Palette], drag *pickerDragController, zone string, it sidebarShortcutItem, idx, total int, ids []string, m locales.Messages,
) {
	isTop := zone == navZoneTop
	rowKey := "nav-cust-" + zone + "-" + it.ID
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })

	hoveredSig := ui.NewSignal(false)
	var rowEl ui.Element
	reducedFn := func() bool { return a.app.ReduceMotion() || r.Get().Reduced || drag.active.Get().Started }
	hotFn := func() bool {
		if drag.active.Get().Started {
			return false
		}
		return hoveredSig.Get() || (rowEl.Valid() && rowEl.FocusWithin())
	}
	revealAnim := theme.AnimateToOrJump(func() float32 {
		if hotFn() {
			return 1
		}
		return 0
	}, ui.Animation{Duration: navCustomizerRevealDuration, Ease: ui.EaseOut, NonMotion: true}, reducedFn)

	rowEl = ui.Row().Key(rowKey).Style(
		s.Width(s.Fill), s.Height(theme.HeightForm), s.Padding(0, theme.Space6, 0, theme.Space6),
		s.Align(s.Center), s.Gap(theme.Space4), s.Radius(overlay.PopoverRowRadius()),
		s.Opacity(func() float32 {
			if drag.isDraggingItem(it.ID) {
				return 0.35
			}
			return 1
		}),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Hover(s.Background(cur.CardHover.Alpha(0.65))),
				theme.HoverAttr(cur.Animating),
			)
		}),
	)
	c := ui.Current()
	rowEl.OnHover(func(in bool) {
		// 因为兄弟子树构建期 IgnoreInput 触发的 e.rehover 会同步回调 OnHover，通过 Post 投递可杜绝 OwnedWrites。
		if hoveredSig.Peek() == in {
			return
		}
		c.Post(func() { hoveredSig.Set(in) })
	})
	if isTop {
		drag.topEls[it.ID] = rowEl
	} else {
		drag.listEls[it.ID] = rowEl
	}

	// 非锁定项支持键盘无障碍调序（Up / Down 及 Alt+Up / Alt+Down）与 Delete/Backspace 移出。
	if !it.Locked {
		rowEl.Focusable().Role(ui.RoleListItem).Label(it.Title)
		rowEl.OnKey(func(ev ui.KeyEvent) bool {
			minIdx := 0
			if isTop && len(ids) > 0 && ids[0] == state.SidebarTopNavHome {
				minIdx = 1
			}
			switch ev.Key {
			case ui.KeyUp:
				if idx <= minIdx {
					return false
				}
				if isTop {
					a.app.Prefs.MoveSidebarTopNav(ids, idx, idx-1)
				} else {
					a.app.Prefs.MoveSidebarShortcut(ids, idx, idx-1)
				}
				a.app.SavePreferences()
				a.app.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
				return true
			case ui.KeyDown:
				if idx >= total-1 {
					return false
				}
				if isTop {
					a.app.Prefs.MoveSidebarTopNav(ids, idx, idx+1)
				} else {
					a.app.Prefs.MoveSidebarShortcut(ids, idx, idx+1)
				}
				a.app.SavePreferences()
				a.app.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
				return true
			case ui.KeyDelete, ui.KeyBackspace:
				a.removeNavItemFromSlot(it.ID, isTop)
				return true
			default:
				return false
			}
		})
	}

	rowEl.Children(func() {
		// 左侧主体区承担拖拽手柄与功能说明 Tooltip，避免误吞右侧轻量动作按钮点击。
		handle := ui.Row().Key(rowKey+"-handle").Style(
			s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Align(s.Center), s.Gap(theme.Space6),
		)
		if !it.Locked {
			handle.Style(s.Cursor(s.CursorGrab))
			drag.bindRowPointer(handle, zone, it)
		}
		if tip := strings.TrimSpace(it.Description); tip != "" {
			handle.Tooltip(tip)
		}
		handle.Children(func() {
			// 固定 12px 握点槽防止悬停显现握点时文字横向跳动。
			ui.Box().Style(
				s.Width(12), s.Height(14), s.NoShrink(true), s.Justify(s.Center), s.Align(s.Center),
				s.Opacity(func() float32 {
					if it.Locked {
						return 0
					}
					return revealAnim.Get()
				}),
				s.TextColor(inkFaint),
			).Children(func() {
				if !it.Locked {
					ui.Icon(icons.GripVertical).Style(s.Width(11), s.Height(11))
				}
			})
			ui.Box().Style(s.Width(16), s.NoShrink(true), s.Justify(s.Center), s.Align(s.Center), s.TextColor(ink)).Children(func() {
				kit.AnimatedIcon(rowKey+"-ic", it.Icon, 14.5, s.Color{}, func() bool {
					return hoveredSig.Get() && !drag.active.Get().Started
				})
			})
			ui.Text(it.Title).Style(
				s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink),
				s.SingleLine(true), s.Grow(1), s.MinWidth(0),
			)
		})

		if it.Locked {
			ui.Text(m.SidebarNavFixed()).Style(s.FontSize(10.5), s.FontWeight(theme.WeightMedium), s.TextColor(inkFaint), s.SingleLine(true))
			return
		}

		otherSlot, moveLabel := state.RailNavSlotShortcutList, m.SidebarNavMoveListItem(it.Title)
		if !isTop {
			otherSlot, moveLabel = state.RailNavSlotTopBar, m.SidebarNavMoveTopItem(it.Title)
		}
		canCross := it.NavPlacement.AllowsSlot(otherSlot)
		if !canCross {
			lockTag := m.SidebarNavTopOnly()
			if !isTop {
				lockTag = m.SidebarNavListOnly()
			}
			ui.Text(lockTag).Style(s.FontSize(10), s.TextColor(inkFaint), s.SingleLine(true))
		}

		// 右侧微操作区在静息态完全隐形（0 视觉噪声），悬停或键盘聚焦时 120ms 柔和淡入，最多 1-2 个轻量按钮。
		ui.Row().Key(rowKey+"-acts").Style(
			s.NoShrink(true), s.Align(s.Center), s.Gap(2),
			s.Opacity(func() float32 { return revealAnim.Get() }),
		).Children(func() {
			if canCross {
				a.buildNavRowMiniIcon(r, rowKey+"-move", icons.ArrowRightLeft, moveLabel, false, func() {
					drag.reset()
					a.moveNavItemToOtherSlot(it.ID, isTop)
				})
			}
			rmLabel := m.SidebarNavRemoveTopItem(it.Title)
			if !isTop {
				rmLabel = m.SidebarNavRemoveListItem(it.Title)
			}
			a.buildNavRowMiniIcon(r, rowKey+"-rm", icons.Close, rmLabel, true, func() {
				drag.reset()
				a.removeNavItemFromSlot(it.ID, isTop)
			})
		})
	})
}

func (a *view) buildNavAvailableRow(r ui.Reader[theme.Palette], drag *pickerDragController, it sidebarShortcutItem, m locales.Messages) {
	rowKey := "nav-cust-avail-" + it.ID
	allowTop := it.NavPlacement.AllowsSlot(state.RailNavSlotTopBar)
	allowList := it.NavPlacement.AllowsSlot(state.RailNavSlotShortcutList)
	iconCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Icon })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })

	hoveredSig := ui.NewSignal(false)
	var rowEl ui.Element
	reducedFn := func() bool { return a.app.ReduceMotion() || r.Get().Reduced || drag.active.Get().Started }
	revealAnim := theme.AnimateToOrJump(func() float32 {
		if drag.active.Get().Started {
			return 0
		}
		if hoveredSig.Get() || (rowEl.Valid() && rowEl.FocusWithin()) {
			return 1
		}
		return 0
	}, ui.Animation{Duration: navCustomizerRevealDuration, Ease: ui.EaseOut, NonMotion: true}, reducedFn)

	rowEl = ui.Row().Key(rowKey).Style(
		s.Width(s.Fill), s.Height(theme.HeightForm), s.Padding(0, theme.Space6, 0, theme.Space6),
		s.Align(s.Center), s.Gap(theme.Space4), s.Radius(overlay.PopoverRowRadius()),
		s.Opacity(func() float32 {
			if drag.isDraggingItem(it.ID) {
				return 0.35
			}
			return 1
		}),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Hover(s.Background(cur.CardHover.Alpha(0.65))),
				theme.HoverAttr(cur.Animating),
			)
		}),
	)
	c := ui.Current()
	rowEl.OnHover(func(in bool) {
		// 因为兄弟子树构建期 IgnoreInput 触发的 e.rehover 会同步回调 OnHover，通过 Post 投递可杜绝 OwnedWrites。
		if hoveredSig.Peek() == in {
			return
		}
		c.Post(func() { hoveredSig.Set(in) })
	})
	rowEl.Children(func() {
		handle := ui.Row().Key(rowKey+"-handle").Style(
			s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Align(s.Center), s.Gap(theme.Space6), s.Cursor(s.CursorGrab),
		)
		drag.bindRowPointer(handle, navZoneAvail, it)
		if tip := strings.TrimSpace(it.Description); tip != "" {
			handle.Tooltip(tip)
		}
		handle.Children(func() {
			ui.Box().Style(
				s.Width(12), s.Height(14), s.NoShrink(true), s.Justify(s.Center), s.Align(s.Center),
				s.Opacity(func() float32 { return revealAnim.Get() }),
				s.TextColor(inkFaint),
			).Children(func() {
				ui.Icon(icons.GripVertical).Style(s.Width(11), s.Height(11))
			})
			ui.Box().Style(s.Width(16), s.NoShrink(true), s.Justify(s.Center), s.Align(s.Center), s.TextColor(iconCol)).Children(func() {
				kit.AnimatedIcon(rowKey+"-ic", it.Icon, 14.5, s.Color{}, func() bool {
					return hoveredSig.Get() && !drag.active.Get().Started
				})
			})
			ui.Text(it.Title).Style(
				s.FontSize(theme.FontControl), s.FontWeight(theme.WeightRegular), s.TextColor(inkMuted),
				s.SingleLine(true), s.Grow(1), s.MinWidth(0),
			)
		})

		ui.Row().Key(rowKey+"-acts").Style(
			s.NoShrink(true), s.Align(s.Center), s.Gap(theme.Space4),
			s.Opacity(func() float32 { return revealAnim.Get() }),
		).Children(func() {
			if allowTop {
				a.buildNavPillAction(r, rowKey+"-add-top", m.SidebarNavTopShort(), m.SidebarNavAddTop(it.Title), false, func() {
					drag.reset()
					a.moveNavItemToOtherSlot(it.ID, false)
				})
			}
			if allowList {
				a.buildNavPillAction(r, rowKey+"-add-list", m.SidebarNavListShort(), m.SidebarNavAddList(it.Title), false, func() {
					drag.reset()
					a.moveNavItemToOtherSlot(it.ID, true)
				})
			}
		})
	})
}

func (a *view) buildNavRowMiniIcon(r ui.Reader[theme.Palette], key string, ic *ui.SVG, label string, danger bool, onClick func()) {
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key: key, Label: func() string { return label }, Tooltip: func() string { return label }, TooltipPlacement: theme.TooltipTop,
		Tone: primitive.ToneGhost, Radius: primitive.RadiusSM, Width: 20, Height: 20, Justify: s.Center,
		PressScale: theme.PressScaleDown, OnClick: onClick,
		ExtraStyle: []s.Attr{theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			hoverFg := cur.Ink
			if danger {
				hoverFg = cur.Danger
			}
			return s.Of(s.TextColor(cur.InkFaint), s.Hover(s.TextColor(hoverFg)), s.Pressed(s.TextColor(hoverFg)))
		})},
	}).Children(func() { ui.Icon(ic).Style(s.Width(12), s.Height(12)) })
}

func (a *view) buildNavPillAction(r ui.Reader[theme.Palette], key, text, label string, danger bool, onClick func()) {
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key: key, Label: func() string { return label }, Tone: primitive.ToneGhost, Radius: primitive.RadiusSM,
		Height: 20, Padding: s.Padding(0, theme.Space6), Justify: s.Center, ShrinkZero: true,
		PressScale: theme.PressScaleDown, OnClick: onClick,
		ExtraStyle: []s.Attr{theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			fg := cur.InkMuted
			if danger {
				fg = cur.Danger
			}
			return s.Of(s.Background(cur.Ink.Alpha(theme.Lerp(0.045, 0.08, cur.DarkMix))), s.TextColor(fg),
				s.Hover(s.TextColor(cur.Ink)), s.Pressed(s.TextColor(cur.Ink)))
		})},
	}).Children(func() { ui.Text(text).Style(s.FontSize(11), s.FontWeight(theme.WeightMedium), s.SingleLine(true)) })
}

func (a *view) buildSidebarShortcutContextMenu() {
	c := ui.Current()
	var lastMenu *state.SidebarShortcutMenuState
	overlay.PopoverHostKeyed(func() string {
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		menu := a.app.SessionList.Shortcuts.ContextMenu
		if menu == nil {
			return ""
		}
		lastMenu = menu
		return menu.ItemID + "@" + string(menu.Slot) + "@" + c.Locale()
	}, overlay.PopoverHostOptions{}, func(activeKey string) {
		menu := lastMenu
		if menu == nil {
			return
		}
		closeMenu := func() {
			a.app.SessionList.Shortcuts.ContextMenu = nil
			a.app.Signals.Notify(kit.DomainOverlays)
		}
		isTopSlot := menu.Slot == state.SidebarNavSlotTopBar
		m := locales.In(activeKey[strings.LastIndex(activeKey, "@")+1:])
		var targetItem *sidebarShortcutItem
		if menu.ItemID != "" {
			for _, it := range a.buildShortcutCatalog(m) {
				if it.ID == menu.ItemID {
					cp := it
					targetItem = &cp
					break
				}
			}
		}

		overlay.Popover(overlay.PopoverSpec{
			Key:       "sidebar-shortcut-context-menu",
			FromPoint: true,
			Point:     menu.Point,
			Placement: overlay.PlacementBottom,
			Align:     overlay.AlignStart,
			Width:     overlay.PopoverWidthCompact,
			Role:      ui.RoleMenu,
			Label:     func() string { return locales.SidebarNavMenu() },
			OnClose:   closeMenu,
			Body: func(_ ui.Element) {
				ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
					overlay.MenuItem(overlay.MenuItemSpec{
						Key: "sc-ctx-customize", Icon: icons.Sliders, Title: m.SidebarNavCustomize(),
						OnClick: func() {
							top := isTopSlot
							closeMenu()
							a.openUnifiedNavCustomizer(top)
						},
					})
					if targetItem != nil && !targetItem.Locked {
						targetID := targetItem.ID
						otherSlot, moveTitle := state.RailNavSlotTopBar, m.SidebarNavMoveTop()
						if isTopSlot {
							otherSlot, moveTitle = state.RailNavSlotShortcutList, m.SidebarNavMoveList()
						}
						if targetItem.NavPlacement.AllowsSlot(otherSlot) {
							overlay.MenuItem(overlay.MenuItemSpec{
								Key: "sc-ctx-move-slot", Icon: icons.ArrowRightLeft, Title: moveTitle,
								OnClick: func() {
									closeMenu()
									a.moveNavItemToOtherSlot(targetID, isTopSlot)
								},
							})
						}
						overlay.MenuSeparator()
						removeTitle := m.SidebarNavRemoveList()
						if isTopSlot {
							removeTitle = m.SidebarNavRemoveTop()
						}
						overlay.MenuItem(overlay.MenuItemSpec{
							Key: "sc-ctx-remove", Icon: icons.Close, Title: removeTitle, Danger: true,
							OnClick: func() {
								closeMenu()
								a.removeNavItemFromSlot(targetID, isTopSlot)
							},
						})
					}
				})
			},
		})
	})
}
