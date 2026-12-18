// sidebar_nav_more.go 负责双自定义导航入口的溢出「更多」菜单浮层、底部更多行及其展开动效槽位。
package rail

import (
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	sidebarext "plume/internal/app/sidebar/extensions"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) buildTopNavMorePopover() {
	c := ui.Current()
	overlay.PopoverHost(func() bool {
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		_ = a.app.Signals.Watch(kit.DomainSidebar)
		return a.app.SessionList.Shortcuts.TopMoreOpen
	}, overlay.PopoverHostOptions{}, func() {
		// 溢出项标题来自按语言构建的目录，语言作键随切换重建菜单，body 不再直接读语言。
		ui.DynamicOn(func() ui.Font {
			return ui.Font{Family: c.Theme().Font, Size: 13, Weight: int(theme.WeightMedium), Lang: c.Locale()}
		}, func(font ui.Font) {
			st := &a.app.SessionList.Shortcuts
			m := locales.In(font.Lang)
			topNav, _ := a.resolveDualNavPinned(a.buildShortcutCatalog(m))
			availW := max(float32(0), a.resolvedSidebarInnerWidth()-20)
			_, overflow := partitionTopNavItems(topNav, availW, state.SidebarTopNavMaxVisible, font)
			if len(overflow) == 0 {
				st.TopMoreOpen = false
				return
			}
			a.buildNavOverflowMenu(navOverflowSpec{
				Key: "sidebar-topnav-more-menu", Label: m.SidebarNavMoreTop(), CustomizeTitle: m.SidebarNavCustomize(),
				Slot: state.SidebarNavSlotTopBar, Anchor: st.TopMoreHandle, Placement: overlay.PlacementBottom, Items: overflow,
				OnClose: func() {
					st.TopMoreOpen, st.TopMoreClosedAt = false, ui.Current().Now()
					a.app.Signals.Notify(kit.DomainOverlays)
				},
			})
		})
	})
}

func (a *view) buildShortcutListMorePopover() {
	c := ui.Current()
	overlay.PopoverHost(func() bool {
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		_ = a.app.Signals.Watch(kit.DomainSidebar)
		return a.app.SessionList.Shortcuts.ListMoreOpen
	}, overlay.PopoverHostOptions{}, func() {
		ui.DynamicOn(c.Locale, func(loc string) {
			st := &a.app.SessionList.Shortcuts
			m := locales.In(loc)
			_, shortcuts := a.resolveDualNavPinned(a.buildShortcutCatalog(m))
			_, overflow := partitionShortcutListItems(shortcuts, state.SidebarShortcutMaxVisible, false)
			if len(overflow) == 0 {
				st.ListMoreOpen = false
				return
			}
			a.buildNavOverflowMenu(navOverflowSpec{
				Key: "sidebar-list-more-menu", Label: m.SidebarNavMoreList(), CustomizeTitle: m.SidebarNavCustomize(),
				Slot: state.SidebarNavSlotShortcutList, Anchor: st.ListMoreHandle, Placement: overlay.PlacementRight, Items: overflow,
				OnClose: func() {
					st.ListMoreOpen, st.ListMoreClosedAt = false, ui.Current().Now()
					a.app.Signals.Notify(kit.DomainOverlays)
				},
			})
		})
	})
}

type navOverflowSpec struct {
	Key, Label, CustomizeTitle, Slot string
	Anchor                           ui.Element
	Placement                        overlay.PopoverPlacement
	Items                            []sidebarShortcutItem
	OnClose                          func()
}

func (a *view) buildNavOverflowMenu(cfg navOverflowSpec) {
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	spec := overlay.PopoverSpec{
		Key:       cfg.Key,
		Anchor:    cfg.Anchor,
		Placement: cfg.Placement,
		Align:     overlay.AlignStart,
		Width:     overlay.PopoverWidthCompact,
		MaxHeight: overlay.PopoverMaxHeight,
		Surface:   overlay.SurfaceMenu,
		Role:      ui.RoleMenu,
		Label:     func() string { return cfg.Label },
		OnClose:   cfg.OnClose,
	}
	if !cfg.Anchor.Valid() {
		spec.Anchor, spec.FromPoint, spec.Placement = ui.Element{}, true, overlay.PlacementRight
		spec.Point = ui.Point{X: kit.SidebarDefaultWidth + 8, Y: kit.MainToolbarHeight + 44}
	}

	spec.Body = func(_ ui.Element) {
		ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
			for _, item := range cfg.Items {
				it := item
				active := a.isTopNavItemActive(it.ID)
				rowKey := cfg.Key + "-item-" + it.ID
				weight := theme.WeightRegular
				if active {
					weight = theme.WeightMedium
				}
				row := primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key: rowKey, Label: func() string { return it.Title }, Tone: primitive.ToneGhost, Radius: primitive.RadiusMenuItem,
					FillWidth: true, Height: theme.HeightForm, Padding: s.Padding(0, theme.Space8),
					PressScale: theme.PressScaleDown, Active: func() bool { return active },
				})

				row.Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
						ui.Box().Key(rowKey+"-ic-slot").Style(
							s.Width(18), s.NoShrink(true), s.Justify(s.Center), s.Align(s.Center),
							theme.StyleOf(r, func(cur theme.Palette) s.Attr {
								iconFg := cur.Icon
								if active {
									iconFg = cur.Ink
								}
								return s.Of(s.TextColor(iconFg), s.GroupHover(s.TextColor(cur.Ink)), s.GroupPressed(s.TextColor(cur.Ink)))
							}),
						).Children(func() { kit.AnimatedIconGroup(rowKey+"-ic", it.Icon, 15, s.Color{}) })
						ui.Text(it.Title).Style(
							s.FontSize(theme.FontControl), s.FontWeight(weight),
							s.TextColor(ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
						)
						if it.BadgeCount > 0 {
							buildShortcutBadgePill(rowKey+"-badge", it.BadgeCount, it.BadgeDanger)
						} else if active {
							ui.Icon(icons.Check).Style(s.Width(13), s.Height(13), s.TextColor(ink))
						}
					})
				})
				row.OnPointer(func(ev ui.PointerEvent) {
					if ev.Kind == ui.PointerPress && ev.Button == 1 {
						cfg.OnClose()
						if cfg.Slot == state.SidebarNavSlotTopBar {
							a.openTopNavContextMenu(row, it.ID, it.Title)
						} else {
							a.openShortcutContextMenuAt(ev.Window, it.ID, it.Title)
						}
					}
				})
				row.OnClick(func() {
					cfg.OnClose()
					a.activateNavItem(it.ID)
				})
			}

			overlay.MenuSeparator()
			overlay.MenuItem(overlay.MenuItemSpec{
				Key: cfg.Key + "-customize", Icon: icons.Sliders, Title: cfg.CustomizeTitle,
				OnClick: func() {
					cfg.OnClose()
					a.openUnifiedNavCustomizer(cfg.Slot == state.SidebarNavSlotTopBar)
				},
			})
		})
	}
	overlay.Popover(spec)
}

func (a *view) resolvedSidebarInnerWidth() float32 {
	winW := ui.Current().Size().Peek().Width
	if winW > 0 && winW < kit.CompactWindowWidth {
		return min(kit.SidebarDefaultWidth, max(float32(220), winW-kit.CardInset*2-36))
	}
	w, _ := a.sidebarWidthFor(winW)
	return w
}

// buildShortcutActivePill 渲染快捷项与「更多」行左侧通用的 2.5px 强调色竖胶囊激活指示条。
func buildShortcutActivePill(key string, pillP ui.Reader[float32], r ui.Reader[theme.Palette]) {
	ui.Show(func() bool { return pillP.Get() > 0.02 }, func() {
		ui.Box().Key(key).Style(
			s.Position(s.Absolute), s.Left(2), s.Width(2.5), s.Radius(1.25),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				v := pillP.Get()
				h := 14 * v
				return s.Of(s.Top((30-h)/2), s.Height(h), s.Background(cur.Accent.Alpha(v)))
			}),
		).IgnoreInput(true)
	})
}

// buildAnimatedShortcutRigidSlot 复用无裁切居中刚体缩放模板承载编辑槽、快捷行与更多行进退场。
func buildAnimatedShortcutRigidSlot(
	key string, prog ui.Reader[float32], slotH, innerH, centerY, minScaleX, alphaDenom float32,
	slideX func() bool, ignoreInput func() bool, body func(),
) {
	alphaFn := func() float32 { return clamp01((clamp01(prog.Get()) - 0.22) / alphaDenom) }
	slot := ui.Box().Key(key).Style(
		s.Width(s.Fill), s.NoShrink(true),
		s.Height(func() s.Length { return s.Px(slotH * clamp01(prog.Get())) }),
	)
	slot.Children(func() {
		ui.Show(func() bool { return alphaFn() > 0.01 }, func() {
			wrap := ui.Box().Key(key+"-wrap").Style(
				s.Position(s.Absolute), s.Left(0), s.Right(0), s.Height(innerH),
				s.Top(func() s.Length { return s.Px(centerY*clamp01(prog.Get()) - innerH/2) }),
				ui.LiveOpacity(alphaFn),
				ui.LivePose(func() s.Transform {
					pv := clamp01(prog.Get())
					if pv >= 0.995 {
						return s.Transform{}
					}
					tr := s.Transform{ScaleX: minScaleX + (1-minScaleX)*pv, ScaleY: pv}
					if slideX != nil && slideX() {
						tr.X = -6 * (1 - pv)
					}
					return tr
				}),
			).IgnoreInput(ignoreInput)
			wrap.Children(body)
		})
	})
}

// buildAnimatedShortcutMoreSlot 以 220ms 临界阻尼刚体缩放承载入口二底端「更多」收纳行进退场。
func (a *view) buildAnimatedShortcutMoreSlot(keyPrefix string, snapMemo *ui.Memo[*shortcutListSnap]) {
	r := theme.Reader()
	wantMoreFn := func() bool { return snapMemo.Get().wantMore }
	moreP := anim.AnimateToOrJump(func() float32 {
		if wantMoreFn() {
			return 1
		}
		return 0
	}, shortcutRowMotionAnim, func() bool { return a.app.ReduceMotion() || r.Get().Reduced })
	buildAnimatedShortcutRigidSlot(
		keyPrefix+"shortcuts-more-slot",
		moreP, shortcutRowSlotHeight, 30, 16, 0.97, 0.70,
		nil,
		func() bool { return !wantMoreFn() },
		func() {
			overflowFn := func() ([]sidebarShortcutItem, int) {
				sn := snapMemo.Get()
				return sn.overflowList, sn.overflowCount
			}
			a.buildShortcutListMoreRow(r, keyPrefix, overflowFn, wantMoreFn)
		},
	)
}

// buildShortcutListMoreRow 渲染入口二（新对话下方快捷列表）超出条数后的底端「更多」收纳行。
func (a *view) buildShortcutListMoreRow(r ui.Reader[theme.Palette], keyPrefix string, overflowFn func() ([]sidebarShortcutItem, int), interactiveFn func() bool) {
	controlCursor := theme.ControlCursor()

	st, rowKey := &a.app.SessionList.Shortcuts, keyPrefix+"shortcut-list-more"
	hoveredSig, pressedSig := ui.NewSignal(false), ui.NewSignal(false)
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	activeState := func() (activeTitle string, badgeSum, overflowCount int, active bool) {
		_ = a.app.Signals.Watch(kit.DomainSidebar)
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		ov, cnt := overflowFn()
		activeTitle, badgeSum = overflowHasActiveAndBadge(ov, a.isShortcutActive)
		return activeTitle, badgeSum, cnt, activeTitle != "" || st.ListMoreOpen
	}

	shell := ui.Box().Key(rowKey).Style(
		s.Width(s.Fill), s.Height(30),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			_, _, _, active := activeState()
			inter := interactiveFn()
			bg := s.Transparent
			if inter && pressedSig.Get() {
				bg = cur.Elevated
			} else if active || (inter && hoveredSig.Get()) {
				bg = cur.CardHover
			}
			return s.Of(s.Radius(cur.RBtn), s.Background(bg), theme.HoverAttr(cur.Animating))
		}),
	).Ref(&st.ListMoreHandle)
	shell.OnHover(func(in bool) { hoveredSig.Set(in) })

	pillP := anim.AnimateToOrJump(func() float32 {
		if activeTitle, _, _, _ := activeState(); activeTitle != "" {
			return 1
		}
		return 0
	}, ui.Animation{Duration: anim.PlumeDurationBase, Ease: anim.EasePlumeOut, NonMotion: true}, func() bool { return a.app.ReduceMotion() || r.Get().Reduced })

	shell.Children(func() {
		btn := primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key: rowKey + "-btn", Label: locales.SidebarNavMoreList, Tone: primitive.ToneBare,
			ExtraStyle: []s.Attr{
				s.Width(s.Fill), s.Height(30), s.Padding(0, 8, 0, 10),
				s.Radius(func() float32 { return r.Get().RBtn }), s.Cursor(controlCursor),
			},
		}).IgnoreInput(func() bool { return !interactiveFn() })
		btn.OnPress(func(down bool) { pressedSig.Set(down) })
		// 更多快捷菜单锚点禁用按压缩放，防右侧弹层随回弹抖动。

		btn.Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				hot := func() bool {
					_, _, _, active := activeState()
					return active || (interactiveFn() && (hoveredSig.Get() || pressedSig.Get()))
				}
				ui.Box().Style(s.NoShrink(true), s.TextColor(func() s.Color {
					cur := r.Get()
					if hot() {
						return cur.Ink
					}
					return cur.Icon
				})).Children(func() {
					kit.AnimatedIcon(rowKey+"-icon", icons.MoreHorizontal, 15, s.Color{}, func() bool { return interactiveFn() && hoveredSig.Get() })
				})
				ui.Text(func() string {
					if activeTitle, _, _, _ := activeState(); activeTitle != "" {
						return locales.SidebarNavMoreActive(truncateNavLabel(activeTitle, 6))
					}
					return locales.SidebarNavMore()
				}).Style(
					s.FontSize(13.5), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						activeTitle, _, _, _ := activeState()
						w, col := theme.WeightRegular, cur.InkMuted
						if activeTitle != "" {
							w = theme.WeightMedium
						}
						if hot() {
							col = cur.Ink
						}
						return s.Of(s.FontWeight(w), s.TextColor(col))
					}),
				)
				type moreCountKey struct {
					badgeSum int
					cnt      int
				}
				ui.DynamicOn(func() moreCountKey {
					_, badgeSum, cnt, _ := activeState()
					return moreCountKey{badgeSum: badgeSum, cnt: cnt}
				}, func(k moreCountKey) {
					if k.badgeSum > 0 {
						buildShortcutBadgePill(rowKey+"-badge", k.badgeSum, true)
						return
					}
					ui.Text(strconv.Itoa(k.cnt)).Style(s.FontSize(11), s.FontWeight(theme.WeightMedium), s.TextColor(inkFaint), s.SingleLine(true))
				})
			})
		})
		btn.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && ev.Button == 1 && interactiveFn() {
				a.openShortcutContextMenuAt(ev.Window, "", "")
			}
		})
		btn.OnClick(func() {
			if interactiveFn() {
				a.toggleListMore()
			}
		})
		buildShortcutActivePill(rowKey+"-pill", pillP, r)
	})
}

func (a *view) prepareNavActivation() {
	win := a.app.MainWindow()
	a.app.DismissSidebarHoverCard()
	win.CloseTransientPopovers()
	a.app.SessionList.Shortcuts.ExitAllEditModes()
	a.app.CloseSettings()
	win.CmdK.Open = false
	win.SyncCmdKSignals()
}

func (a *view) finishNavActivation(closeCompactDrawer bool) {
	sidebarext.SyncRailNavState(&a.app.AgentRuntime.SidebarNav)
	if closeCompactDrawer {
		if winW := ui.Current().Size().Peek().Width; winW > 0 && winW < kit.CompactWindowWidth {
			a.app.SidebarOpen = false
		}
	}
	a.app.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays, kit.DomainLayout)
}

func (a *view) activateNavItem(id string) {
	if id == state.SidebarTopNavHome {
		a.activateTopNavHome()
		return
	}
	a.activateShortcut(id)
}

func (a *view) activateTopNavHome() {
	a.prepareNavActivation()
	a.app.LeavePluginRailPage()
	a.app.AgentRuntime.LeaveExtensions()
	a.finishNavActivation(true)
}

func (a *view) activateShortcut(id string) {
	a.prepareNavActivation()
	if a.isShortcutActive(id) {
		a.app.LeavePluginRailPage()
		a.app.AgentRuntime.LeaveExtensions()
		a.finishNavActivation(false)
		return
	}
	if id == state.SidebarShortcutExtensions {
		a.app.LeavePluginRailPage()
		a.app.AgentRuntime.SidebarNav.SwitchTo("extensions")
	} else {
		a.app.OpenPluginRailPage(id)
	}
	a.finishNavActivation(true)
}
