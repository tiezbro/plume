// sidebar.go 负责侧栏顶部「新对话」行、左下角底栏（设置、通知、换肤工坊与更新）与两级透明吸顶槽渲染。
package rail

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	sidebarext "plume/internal/app/sidebar/extensions"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/edgefade"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// newChatRow 渲染侧栏顶部柔和轻底「新对话」主操作行，对齐极简工作台胶囊按钮风格。
func (a *view) newChatRow() {
	c := ui.Current()
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })

	chargeSig := ui.NewSignal[float32](0)
	var row ui.Element
	var consumeGesture func() bool
	row = primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:   "btn-new-chat",
		Label: locales.MenuNewChat,
		Tooltip: func() string {
			_ = a.signals.Watch(kit.DomainOverlays)
			if a.sessionList.Shortcuts.HasOverlay() {
				return ""
			}
			return locales.SidebarNewChatTooltip(kit.ShortcutLabel("N"))
		},
		TooltipPlacement: theme.TooltipBottom,
		Tone:             primitive.ToneBare,
		Radius:           primitive.RadiusBtn,
		FillWidth:        true,
		Height:           32,
		Align:            s.Center,
		Padding:          s.Padding(0, 10),
		ExtraStyle: []s.Attr{
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				baseBg := cur.Ink.Alpha(theme.Lerp(0.045, 0.06, cur.DarkMix))
				hoverBg := cur.Ink.Alpha(theme.Lerp(0.08, 0.11, cur.DarkMix))
				return s.Of(
					s.Background(baseBg), s.TextColor(cur.Ink),
					s.Hover(s.Background(hoverBg)), s.Pressed(s.Background(cur.Elevated)),
					theme.HoverAttr(cur.Animating),
				)
			}),
		},
		OnClick: func() {
			if consumeGesture != nil && consumeGesture() {
				return
			}
			a.sessionList.Shortcuts.ExitAllEditModes()
			a.leavePluginRailPage()
			a.agentRuntime.LeaveExtensions()
			sidebarext.SyncRailNavState(&a.agentRuntime.SidebarNav)
			a.openLooseNewChat()
			if winW := c.Size().Peek().Width; winW > 0 && winW < kit.CompactWindowWidth {
				*a.sidebarOpen = false
			}
			a.signals.Notify(kit.DomainSidebar, kit.DomainOverlays, kit.DomainLayout)
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				kit.AnimatedIconGroup("btn-new-chat-plus", icons.Plus, 15, s.Color{})
				ui.Text(locales.MenuNewChat).Style(
					s.FontSize(13.5), s.LineHeight(1.2), s.FontWeight(theme.WeightMedium), s.TextColor(ink), s.SingleLine(true),
				)
			})
		},
	})
	theme.ApplyPressMotion(row)
	row.DrawOver(func(painter *ui.Painter, rect ui.Rect) {
		if prog := chargeSig.Peek(); prog > 0.01 {
			cur := r.Peek()
			drawLongPressRingOverlay(painter, rect, cur.RBtn, prog, cur.Accent)
		}
	})
	theme.RepaintOn(row, r)

	consumeGesture = a.bindNavItemGesture(row, navGestureSpec{
		Slot:         state.SidebarNavSlotShortcutList,
		ItemID:       shortcutLongPressNewChat,
		Host:         func() ui.Element { return row },
		Charge:       chargeSig,
		OnRightClick: func(pt ui.Point) { a.openShortcutContextMenuAt(pt, "", "") },
		OnLongPress:  func() { a.openUnifiedNavCustomizer(false) },
	})
}

// openLooseNewChat 清空先前选中的项目并打开无项目自由新对话。
func (a *view) openLooseNewChat() {
	if a.prefs.SelectedProjectID != "" && a.host.Projects != nil {
		a.selectWorkspaceProject("")
		return
	}
	if a.prefs.SelectedProjectID != "" {
		a.selectDraftProject("")
		a.savePreferences()
	}
	if a.host.OpenSession != nil {
		a.host.OpenSession("")
	}
}

// settingsFooterRow 渲染固定置底在侧栏左下角的「设置」主行与右侧轻量工具按钮（更新、换肤工坊悬停快切与通知中心）。
func (a *view) settingsFooterRow(keyPrefix string) {
	r := theme.Reader()
	ui.Row().Key(keyPrefix+"sidebar-footer-row").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {
		isActive := func() bool {
			_ = a.signals.Watch(kit.DomainOverlays)
			_ = a.signals.Watch(kit.DomainSettings)
			return a.settings.SettingsOpen
		}
		row := primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key: keyPrefix + "btn-settings", Label: locales.SettingsTitle,
			Tooltip:          func() string { return locales.RailSettingsTooltip(kit.ShortcutLabel(",")) },
			TooltipPlacement: theme.TooltipRight, Tone: primitive.ToneGhost, Radius: primitive.RadiusBtn,
			Height: 32, Padding: s.Padding(0, 10), Active: isActive, PressScale: theme.PressScaleDown,
			ExtraStyle: []s.Attr{
				s.Grow(1), s.MinWidth(0),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					fg := cur.InkMuted
					if isActive() {
						fg = cur.Ink
					}
					return s.Of(s.TextColor(fg), s.Hover(s.TextColor(cur.Ink)), s.Pressed(s.TextColor(cur.Ink)))
				}),
			},
		})
		row.Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Box().Style(
					s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						fg := cur.Icon
						if isActive() {
							fg = cur.Ink
						}
						return s.Of(s.TextColor(fg), s.GroupHover(s.TextColor(cur.Ink)), s.GroupPressed(s.TextColor(cur.Ink)))
					}),
				).Children(func() { kit.AnimatedIconGroup(keyPrefix+"btn-settings-cog", icons.Settings, 15.5, s.Color{}) })
				ui.Text(locales.SettingsTitle).Style(
					s.FontSize(13.5), s.LineHeight(1.2), s.FontWeight(theme.WeightRegular), s.SingleLine(true),
				)
			})
		})
		row.OnClick(func() {
			a.openSettings("")
			a.signals.Notify(kit.DomainSidebar)
		})

		ui.Show(func() bool {
			_ = a.signals.Watch(kit.DomainOverlays)
			_ = a.signals.Watch(kit.DomainSidebar)
			return a.host.HasUpdateIndicator != nil && a.host.HasUpdateIndicator()
		}, func() { a.buildFooterUpdateButton(r, keyPrefix) })
		a.buildFooterNotifyButton(r, keyPrefix)
		a.buildFooterSkinButton(r, keyPrefix)
	})
}

func (a *view) buildFooterIconButton(r ui.Reader[theme.Palette], key string, label func() string, activeFn func() bool, ref *ui.Element) ui.Element {
	return primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key: key, Label: label, Tone: primitive.ToneGhost, Radius: primitive.RadiusBtn,
		Width: 30, Height: 30, Justify: s.Center, Active: activeFn, Ref: ref,
		ExtraStyle: []s.Attr{theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			fg := cur.Icon
			if activeFn() {
				fg = cur.Ink
			}
			return s.Of(s.TextColor(fg), s.Hover(s.TextColor(cur.Ink)), s.Pressed(s.TextColor(cur.Ink)))
		})},
	})
}

func (a *view) buildFooterSkinButton(r ui.Reader[theme.Palette], keyPrefix string) {
	skinBtn := a.buildFooterIconButton(r, keyPrefix+"footer-skin-studio", locales.SkinStudioTitle, func() bool {
		_ = a.signals.Watch(kit.DomainOverlays)
		return a.skinStudio.DialogOpen || a.skinStudio.QuickPopoverOpen
	}, &a.skinStudio.RailBtnHandle)
	theme.ApplyPressMotion(skinBtn)
	skinBtn.Children(func() {
		kit.AnimatedIconGroup(keyPrefix+"footer-skin-studio-anim", icons.Palette, 15.5, s.Color{})
	})
	skinBtn.OnHover(func(in bool) {
		a.skinStudio.RailHovered = in
		a.signals.Notify(kit.DomainOverlays)
	})
	skinBtn.OnPress(func(down bool) {
		if down {
			a.skinStudio.RailHovered = false
			a.signals.Notify(kit.DomainOverlays)
		}
	})
	skinBtn.OnClick(func() {
		if a.host.OpenSkinStudio != nil {
			a.host.OpenSkinStudio()
		}
	})
}

func (a *view) buildFooterNotifyButton(r ui.Reader[theme.Palette], keyPrefix string) {
	unreadFn := func() int {
		_ = a.signals.Watch(kit.DomainOverlays)
		if a.host.UnreadNotificationCount != nil {
			return a.host.UnreadNotificationCount()
		}
		return 0
	}
	tipFn := func() string {
		if n := unreadFn(); n > 0 {
			return locales.RailNotificationsUnread(n)
		}
		return locales.RailNotifications()
	}
	win := a.mainWin
	button := a.buildFooterIconButton(r, keyPrefix+"footer-notify", locales.RailNotifications, func() bool {
		_ = a.signals.Watch(kit.DomainOverlays)
		return win.NotifyOpen
	}, &win.NotifyBtnHandle)
	theme.AttachTooltip(button, tipFn, theme.TooltipTop)
	// 通知按钮作为弹出浮层锚点禁用按压缩放，避免松手回弹拖抖浮层。
	button.Children(func() {
		kit.AnimatedIconGroup(keyPrefix+"footer-notify-icon", icons.Bell, 15.5, s.Color{})
		ui.Show(func() bool { return unreadFn() > 0 }, func() {
			ui.Box().Style(
				s.Position(s.Absolute), s.Right(4), s.Top(4),
				s.Width(7), s.Height(7), s.Radius(3.5), s.NoShrink(true),
				s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })),
			)
		})
	})
	button.OnClick(func() {
		a.toggleDebouncedOverlay(&win.NotifyOpen, &win.NotifyClosedAt, nil)
	})
}

// buildSidebarStickyOverlay 在 ScrollView 硬件 ClipInset 裁剪区之外渲染全透明两级独立吸顶槽：
// L1（置顶/项目/聊天）居顶，L2（具体展开项目目录）紧贴 L1 下沿；零 Element.Mask，
// 吸顶推挤顶缘通过纯 GPU 真 Alpha EdgeFade 着色器柔和消融，毛玻璃与实底双模式下均零色差、零白块。
func (a *view) buildSidebarStickyOverlay(sticky *anim.TwoLevelStickyController, keyPrefix string) {
	c := ui.Current()
	type l2StickyKey struct {
		projID string
		name   string
		count  int
		mark   sidebarsess.GroupActivityMark
		active int
		locale string
	}
	ui.Show(func() bool { return sticky.Pair.Get().L1ID != "" }, func() {
		outerH := func() float32 {
			pr := sticky.Pair.Get()
			return pr.L1H + pr.L2H
		}
		outer := ui.Box().Key(keyPrefix+"sidebar-sticky-slot").Style(
			s.Position(s.Absolute), s.Top(0), s.Left(10), s.Right(10), s.ZIndex(30), s.Overflow(s.Clip),
			s.Height(func() s.Length { return s.Px(outerH()) }),
		)
		edgefade.Attach(outer, func() edgefade.Spec {
			return edgefade.Spec{TopFade: sticky.OuterTopFade.Get()}
		})
		outer.Children(func() {
			ui.Column().Key(keyPrefix+"sidebar-sticky-group").Style(
				s.Width(s.Fill),
				ui.LivePose(func() s.Transform {
					if py := float32(math.Round(float64(sticky.GroupPushY.Get()))); py != 0 {
						return s.Transform{Y: py}
					}
					return s.Transform{}
				}),
			).Children(func() {
				ui.DynamicOn(func() string { return sticky.Pair.Get().L1ID }, func(l1ID string) {
					a.buildStickyL1Header(sticky, l1ID, keyPrefix)
				})
				ui.Show(func() bool { return sticky.Pair.Get().L2ID != "" }, func() {
					l2Clip := ui.Box().Key(keyPrefix+"sidebar-sticky-l2-clip").Style(
						s.Width(s.Fill), s.Height(32), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Overflow(s.Clip),
					)
					edgefade.Attach(l2Clip, func() edgefade.Spec {
						return edgefade.Spec{TopFade: sticky.L2TopFade.Get()}
					})
					l2Clip.Children(func() {
						ui.Box().Key(keyPrefix+"sidebar-sticky-l2-mover").Style(
							s.Width(s.Fill), s.Height(s.Fill),
							ui.LivePose(func() s.Transform {
								if py := float32(math.Round(float64(sticky.L2PushY.Get()))); py != 0 {
									return s.Transform{Y: py}
								}
								return s.Transform{}
							}),
						).Children(func() {
							ui.DynamicOn(func() l2StickyKey {
								_ = a.signals.Watch(kit.DomainSidebar)
								_ = a.signals.Watch(kit.DomainOverlays)
								pid := sticky.Pair.Get().L2ID
								if pid == "" {
									return l2StickyKey{}
								}
								proj, _ := a.findProject(pid)
								if proj == nil {
									return l2StickyKey{}
								}
								list := a.sidebarGroups().ByProject[pid]
								mark, active := a.groupActivityOf(list)
								return l2StickyKey{projID: pid, name: proj.Name, count: len(list), mark: mark, active: active, locale: c.Locale()}
							}, func(k l2StickyKey) {
								if k.projID == "" {
									return
								}
								proj, _ := a.findProject(k.projID)
								if proj == nil {
									return
								}
								groups := a.sidebarGroups()
								pid := proj.ID
								a.buildSidebarProjectStickyHeader(keyPrefix, *proj, groups.ByProject[pid], func() {
									if a.isSectionCollapsed(state.ProjectKeyPrefix + pid) {
										sticky.RevealCollapsed(true, pid)
									}
								})
							})
						})
					})
				})
			})
		})
	})
}

func (a *view) buildStickyL1Header(sticky *anim.TwoLevelStickyController, l1ID string, keyPrefix string) {
	openFn := func(secKey string) func() bool {
		return func() bool {
			_ = a.signals.Watch(kit.DomainSidebar)
			return !a.isSectionCollapsed(secKey)
		}
	}
	toggleL1 := func(secKey string) func() {
		return func() {
			a.toggleSectionCollapsed(secKey)
			if a.isSectionCollapsed(secKey) {
				sticky.RevealCollapsed(false, secKey)
			}
		}
	}
	switch l1ID {
	case state.SectionKeyPinned:
		a.sectionHeader(keyPrefix+"sticky-sec-pinned", locales.SidebarSectionPinned, true, nil, openFn(state.SectionKeyPinned), func() ([]session.Summary, int) {
			g := a.sidebarGroups()
			return g.Pinned, len(g.Pinned)
		}, toggleL1(state.SectionKeyPinned), nil, nil, nil)
	case state.SectionKeyProjects:
		a.sectionHeader(
			keyPrefix+"sticky-sec-projects",
			locales.SidebarSectionProjects,
			true,
			nil,
			openFn(state.SectionKeyProjects),
			func() ([]session.Summary, int) {
				g := a.sidebarGroups()
				return g.AllProjectSessions, len(a.projects())
			},
			toggleL1(state.SectionKeyProjects),
			locales.SidebarNewProject,
			func() { a.openProjectCreateDialog() },
			func() { a.buildProjectSortAction(keyPrefix + "sticky-") },
		)
	case state.SectionKeyRecent:
		a.sectionHeader(keyPrefix+"sticky-sec-recent", locales.SidebarSectionChats, true, nil, openFn(state.SectionKeyRecent), func() ([]session.Summary, int) {
			g := a.sidebarGroups()
			return g.Loose, len(g.Loose)
		}, toggleL1(state.SectionKeyRecent), locales.SidebarNewLooseChat, a.openLooseNewChat, nil)
	}
}
