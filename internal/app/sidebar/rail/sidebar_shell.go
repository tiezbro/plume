// sidebar_shell.go 渲染侧栏常驻/抽屉容器、分组骨架与可折叠分组标题行。
package rail

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/edgefade"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

func (a *view) sidebarTreeStructuralSig(groups *state.SidebarGroupsCache) uint64 {
	return sidebarsess.SidebarTreeStructuralSig(a.app, groups)
}

func (a *view) buildSidebarFooter(keyPrefix string) {
	ui.Column().Key(keyPrefix+"sidebar-footer").Style(
		s.NoShrink(true), s.Width(s.Fill), s.Padding(4, 10, 10, 10),
	).Children(func() {
		a.settingsFooterRow(keyPrefix)
	})
}

// buildSidebarInner 采用三段式常驻骨架：顶部横向导航栏与底部系统栏永久常驻零重建，仅中部主体随插件自定义侧栏以方案 A 轻推淡入平滑切换。
func (a *view) buildSidebarInner(keyPrefix string, scroll *ui.ScrollState, stickyBg s.Color, vibrantOuter ui.Reader[bool], sidebarW func() float32) {
	m := locales.In(ui.Untrack(ui.Current().Locale))

	// 1. 顶部常驻段：入口一横向胶囊导航栏（切页/切插件侧栏 0 重建、0px 抖动、弹簧动画完整连贯）。
	a.buildSidebarTopNavOnly(keyPrefix, func() float32 { return max(float32(0), sidebarW()-20) })

	// 2. 中部独立切换段：主页默认侧栏与插件自定义侧栏（如 PR / SSH 主机）按导航顺序驱动方案 A 轻推淡入。
	a.buildSidebarBodySlide(m, sidebarBodySlideReq{
		keyPrefix: keyPrefix, sidebarW: sidebarW,
		scroll: scroll, stickyBg: stickyBg, vibrantOuter: vibrantOuter,
	})

	// 3. 底部常驻段：设置/通知/换肤 Footer（切页 0 重建、悬停态不丢失，且用量环已迁至顶栏保持底栏纯净）。
	a.buildSidebarFooter(keyPrefix)
}

func (a *view) buildSidebarDefaultChatBody(m locales.Messages, keyPrefix string, scroll *ui.ScrollState, _ s.Color, _ ui.Reader[bool]) {
	c := ui.Current()
	r := theme.Reader()
	reducedFn := func() bool { return a.app.ReduceMotion() || r.Get().Reduced }
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	a.buildSidebarChatTopSubZone(keyPrefix)
	sticky := anim.NewTwoLevelStickyController(scroll, func() uint64 { return a.app.Signals.Watch(kit.DomainSidebar) })
	timeTickSig := a.app.SessionList.TimeTickSig
	if timeTickSig == nil {
		timeTickSig = ui.NewSignal[uint64](0)
		a.app.SessionList.TimeTickSig = timeTickSig
	}
	// 因为相对时间文本仅影响各行尾部局部读数，所以定时器只推进 TimeTickSig 供行尾细粒度订阅，绝不触发整棵侧栏树重建。
	kit.StartIntervalTicker(c, sidebarsess.SessionTimeRefreshStep, nil, func(_ time.Time) {
		timeTickSig.Set(timeTickSig.Peek() + 1)
	})

	// 因为 8px 顶部留白若放在可滚 listCol 内部，起滚会先把首个分组头向上滚走 8px 再触发吸顶，所以这里固定在滚动容器外缘。
	ui.Box().Key(keyPrefix+"sidebar-scroll-host").Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Margin(8, 0, 0, 0),
	).Children(func() {
		layout.NativeScroll(keyPrefix+"sidebar-scroll", scroll, layout.NativeScrollOptions{
			TopInset: 4, BottomInset: func() float32 { return 4 },
			Sticky: sticky,
			OnScrollElement: func(sc ui.Element) {
				sticky.AttachScroll(sc)
				edgefade.Attach(sc, func() edgefade.Spec {
					return edgefade.Spec{
						TopClear:   float32(math.Ceil(float64(sticky.TopClear.Get()))),
						TopFade:    sticky.TopFade.Get(),
						BottomFade: sticky.BotFade.Get(),
					}
				})
			},
		}, func() {
			// 用结构签名保活子树：拖拽、每 30 秒时钟推进或同位置时间戳刷新均不销毁重建节点，避免闪烁与悬停/指针捕获中断。
			ui.DynamicOn(func() uint64 {
				_ = a.app.Signals.Watch(kit.DomainSidebar)
				return kit.FnvMixString(a.sidebarTreeStructuralSig(sidebarsess.SidebarGroups(a.app, a.host.Sessions)), c.Locale())
			}, func(_ uint64) {
				sticky.ResetEntries()
				groups := sidebarsess.SidebarGroups(a.app, a.host.Sessions)
				pinned, byProject, loose := groups.Pinned, groups.ByProject, groups.Loose
				// 传入零值 now，由每行尾部细粒度 DynamicOn 订阅 TimeTickSig 与最新 UpdatedAt 局部刷新。
				var now time.Time
				firstSection := true
				sectionWrapAttrs := func() []s.Attr {
					if firstSection {
						return []s.Attr{s.Width(s.Fill)}
					}
					return []s.Attr{s.Width(s.Fill), s.Padding(16, 0, 0, 0)}
				}
				sectionOpen := func(secKey string) func() bool {
					return func() bool {
						_ = a.app.Signals.Watch(kit.DomainSidebar)
						return !sidebarsess.IsSectionCollapsed(a.app, secKey)
					}
				}
				projSticky := projects.ProjectStickyHooks{
					Register: func(projID string, headEl, wrapEl ui.Element, height float32, isOpen func() bool, hasNext bool) {
						sticky.RegisterL2(state.SectionKeyProjects, projID, headEl, wrapEl, height, isOpen, hasNext)
					},
					IsCaptured: sticky.IsL2Captured,
				}
				sectionOpenUntracked := func(secKey string) func() bool {
					return func() bool { return !sidebarsess.IsSectionCollapsed(a.app, secKey) }
				}

				listCol := ui.Column().Style(s.Width(s.Fill), s.Padding(0, 10, 8, 10))
				listColSize := listCol.Size()
				listCol.Children(func() {
					if len(pinned) > 0 {
						pinnedWrap := ui.Column().Key(keyPrefix + "sec-wrap-pinned").Style(sectionWrapAttrs()...)
						pinnedWrap.Children(func() {
							open := sectionOpen(state.SectionKeyPinned)
							pinnedHead := a.sectionHeader(
								keyPrefix+"sec-pinned",
								locales.SidebarSectionPinned,
								true,
								func() bool { return sticky.IsL1Captured(state.SectionKeyPinned) },
								open,
								func() ([]session.Summary, int) {
									g := sidebarsess.SidebarGroups(a.app, a.host.Sessions)
									return g.Pinned, len(g.Pinned)
								},
								func() { sidebarsess.ToggleSectionCollapsed(a.app, state.SectionKeyPinned) },
								nil,
								nil,
								nil,
							)
							sticky.RegisterL1(state.SectionKeyPinned, pinnedHead, pinnedWrap, 28, sectionOpenUntracked(state.SectionKeyPinned))
							anim.PlumeCollapseDynamic(keyPrefix+"col-pinned", open, reducedFn, func() {
								a.buildSessionTreeNodes(keyPrefix+"pin-", "", groups.PinnedTree, groups.PinnedRootIDs, false, now)
							})
						})
						firstSection = false
					}
					projWrap := ui.Column().Key(keyPrefix + "sec-wrap-projects").Style(sectionWrapAttrs()...)
					projWrap.Children(func() {
						open := sectionOpen(state.SectionKeyProjects)
						projHead := a.sectionHeader(
							keyPrefix+"sec-projects",
							locales.SidebarSectionProjects,
							true,
							func() bool { return sticky.IsL1Captured(state.SectionKeyProjects) },
							open,
							func() ([]session.Summary, int) {
								g := sidebarsess.SidebarGroups(a.app, a.host.Sessions)
								return g.AllProjectSessions, len(a.app.Projects)
							},
							func() { sidebarsess.ToggleSectionCollapsed(a.app, state.SectionKeyProjects) },
							locales.SidebarNewProject,
							func() { projects.OpenProjectCreateDialog(a.app) },
							func() { a.buildProjectSortAction(keyPrefix) },
						)
						sticky.RegisterL1(state.SectionKeyProjects, projHead, projWrap, 28, sectionOpenUntracked(state.SectionKeyProjects))
						anim.PlumeCollapseDynamic(keyPrefix+"col-projects", open, reducedFn, func() {
							ui.Column().Style(s.Width(s.Fill)).Children(func() {
								for idx, proj := range a.app.Projects {
									projects.BuildSidebarProjectGroup(
										a.app, a.host.Projects,
										keyPrefix, idx, proj,
										byProject[proj.ID], groups.ProjectTrees[proj.ID], groups.ProjectRootIDs[proj.ID],
										now, projSticky,
									)
								}
							})
						})
					})
					firstSection = false
					if len(loose) > 0 {
						recentWrap := ui.Column().Key(keyPrefix + "sec-wrap-recent").Style(sectionWrapAttrs()...)
						recentWrap.Children(func() {
							open := sectionOpen(state.SectionKeyRecent)
							recentHead := a.sectionHeader(
								keyPrefix+"sec-recent",
								locales.SidebarSectionChats,
								true,
								func() bool { return sticky.IsL1Captured(state.SectionKeyRecent) },
								open,
								func() ([]session.Summary, int) {
									g := sidebarsess.SidebarGroups(a.app, a.host.Sessions)
									return g.Loose, len(g.Loose)
								},
								func() { sidebarsess.ToggleSectionCollapsed(a.app, state.SectionKeyRecent) },
								locales.SidebarNewLooseChat,
								a.openLooseNewChat,
								nil,
							)
							sticky.RegisterL1(state.SectionKeyRecent, recentHead, recentWrap, 28, sectionOpenUntracked(state.SectionKeyRecent))
							anim.PlumeCollapseDynamic(keyPrefix+"col-recent", open, reducedFn, func() {
								a.buildSessionTreeNodes(keyPrefix+"sess-", "", groups.LooseTree, groups.LooseRootIDs, false, now)
							})
						})
					}

					if len(pinned) == 0 && len(a.app.Projects) == 0 && len(loose) == 0 {
						ui.Column().Key(keyPrefix+"sidebar-empty").Style(
							s.Width(s.Fill), s.Padding(24, 8), s.Align(s.Center), s.Justify(s.Center),
						).Children(func() {
							ui.Text(locales.SidebarEmptyLine1).Style(s.FontSize(13), s.LineHeight(1.625), s.TextColor(inkFaint))
							ui.Text(locales.SidebarEmptyLine2).Style(s.FontSize(13), s.LineHeight(1.625), s.TextColor(inkFaint))
						})
					}
				})
				ui.Watch(listColSize.Get, func(_, _ ui.Size) { sticky.Sync() })
				c.Post(sticky.Sync)
			})
		})
		a.buildSidebarStickyOverlay(sticky, keyPrefix)
	})
}

// buildSidebarDrawer 在窄窗口（< compactWindowWidth）下把侧栏画成覆盖正文的浮层抽屉，不挤压对话列。
func (a *view) buildSidebarDrawer(topInset float32) {
	c := ui.Current()
	r := theme.Reader()
	winSize := c.Size()
	ui.Show(func() bool {
		_ = a.app.Signals.Watch(kit.DomainLayout)
		_ = a.app.Signals.Watch(kit.DomainSidebar)
		winW := winSize.Get().Width
		return a.app.SidebarOpen && winW > 0 && winW < kit.CompactWindowWidth
	}, func() {
		sz := winSize.Peek()
		drawerW := min(kit.SidebarDefaultWidth, max(float32(220), sz.Width-kit.CardInset*2-36))
		closeDrawer := func() {
			win := a.app.MainWindow()
			if (a.app.SessionList.Menu != nil && win.OwnsSharedConfirm(a.app.SessionList.Menu.WindowID)) ||
				win.HasSessionDialog() || a.app.Workspace.ProjectMenu != nil || a.app.SessionList.ProjectSortMenuOpen ||
				a.app.SessionList.Shortcuts.HasOverlay() || a.app.HasProjectDialog() ||
				(a.host.HasModalBackdropOpen != nil && a.host.HasModalBackdropOpen()) {
				return
			}
			a.app.SidebarOpen = false
			a.app.Signals.Notify(kit.DomainLayout, kit.DomainSidebar)
		}

		ui.Overlay(func() {
			backdrop := theme.ApplyMotion(
				ui.Box().Key("sidebar-drawer-backdrop").Style(
					s.Position(s.Absolute), s.Left(0), s.Top(topInset), s.Right(0), s.Bottom(0),
					s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color {
						return s.RGBA(0, 0, 0, kit.LerpFloat32(0.24, 0.40, cur.DarkMix))
					})),
				),
				motion.BackdropFadeSpec(),
			)
			backdrop.OnPress(func(down bool) {
				if down {
					closeDrawer()
				}
			})
			// 因为侧栏抽屉叠在 sidebar-drawer-backdrop.OnPress 之上，所以必须挂防穿透护盾拦截空白区点击，且不污染 RoleNavigation 无障碍动作。
			drawer := ui.Column().Key("sidebar-drawer").Style(
				s.Position(s.Absolute), s.Left(kit.CardInset), s.Top(topInset),
				s.Width(drawerW), s.Height(max(float32(0), sz.Height-topInset-kit.CardInset)), s.BorderWidth(1), s.Overflow(s.Clip),
				overlay.BlockBackdropPointerAttr(),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RCard), s.Background(cur.SidebarSurface), s.BorderColor(cur.LineFloat))
				}),
			).Role(ui.RoleNavigation).Label(locales.SidebarNavLabel)
			theme.ApplyMotion(drawer, motion.DrawerSpec(false))
			kit.ApplyDialogShadow(drawer)
			drawer.OverlayShortcut(0, ui.KeyEscape, closeDrawer)
			drawer.Children(func() {
				a.buildSidebarInner("drawer-", kit.EnsureScroll(&a.app.SidebarDrawerScroll), r.Peek().SidebarSurface, nil, func() float32 { return drawerW })
			})
		})
	})
}

// buildSidebarLive 响应式渲染无框极简常驻侧栏：收起时以 Hidden 保留子树零拆建，滑行/拖拽期间仅更新外框宽与淡隐层。
func (a *view) buildSidebarLive(live SidebarLiveLayout) {
	r := theme.Reader()
	readF := func(fn func() float32) float32 {
		if fn != nil {
			return fn()
		}
		return 0
	}
	sidebarWMemo := ui.NewMemo(func() float32 { return float32(math.Round(float64(readF(live.SidebarW)))) })
	metricsMemo := ui.NewMemo(func() [3]float32 {
		sw, op := sidebarWMemo.Get(), readF(live.OpenProgress)
		return [3]float32{sw, op, kit.SplitShellWidth(sw, op)}
	})
	visibleMemo := ui.NewMemo(func() bool { return metricsMemo.Get()[2] >= 0.5 })
	ui.Watch(visibleMemo.Get, func(visible, _ bool) {
		if !visible {
			a.closeAnchoredSidebarMenus()
		}
	})
	vibrancy := ui.Current().Vibrancy()
	ui.Column().Key("sidebar-shell").Hidden(func() bool { return !visibleMemo.Get() }).Style(
		s.Width(func() s.Length { return s.Px(metricsMemo.Get()[2]) }), s.NoShrink(true), s.Height(s.Fill), s.Align(s.End), s.Overflow(s.Clip),
	).Children(func() {
		if live.TopSpacerH > 0 {
			ui.Box().Key("sidebar-top-spacer").Style(s.Width(s.Fill), s.Height(live.TopSpacerH), s.NoShrink(true)).DragWindow()
		}
		body := ui.Column().Key("sidebar-body").Style(s.Width(func() s.Length { return s.Px(sidebarWMemo.Get()) }), s.Grow(1), s.MinHeight(0), s.NoShrink(true))
		body.DrawOver(func(painter *ui.Painter, rect ui.Rect) {
			if vibrancy.Peek() {
				return
			}
			if op := metricsMemo.Peek()[1]; op < 0.999 {
				painter.Fill(rect, r.Peek().WindowOuterColor(false).Alpha(1-op), 0)
			}
		})
		theme.RepaintOn(body, r)
		ui.Watch(func() [2]float32 {
			v := float32(0)
			if vibrancy.Get() {
				v = 1
			}
			return [2]float32{metricsMemo.Get()[1], v}
		}, func(_, _ [2]float32) {
			if visibleMemo.Peek() {
				body.Repaint()
			}
		})
		body.Children(func() {
			ui.Column().Key("sidebar-content").Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).IgnoreInput(func() bool {
				_ = a.app.Signals.Watch(kit.DomainSidebar)
				return !a.app.SidebarOpen
			}).Children(func() {
				a.buildSidebarInner("", kit.EnsureScroll(&a.app.SidebarScroll), r.Peek().WindowBg, vibrancy, sidebarWMemo.Get)
			})
		})
	})
}

// sectionHeader 对齐旧 Plume ProjectList.tsx 的 SectionLabel：
// 28px 高、13px medium、折叠箭头紧跟标题后悬停显示并旋转 90°；折起时右侧动态展示状态摘要或数量，悬停动作按钮出现时让位。
func (a *view) sectionHeader(
	key string, title func() string, first bool, captured func() bool, open func() bool,
	summaryFn func() ([]session.Summary, int),
	onToggle func(), actionLabel func() string, onAction, extraActions func(),
) ui.Element {
	r := theme.Reader()
	wrapAttrs := []s.Attr{s.Width(s.Fill), s.Height(28), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)}
	var actionTop float32
	if !first {
		actionTop = 16
		wrapAttrs = append(wrapAttrs, s.Padding(16, 0, 0, 0), s.Height(44))
	}
	wrap := ui.Box().Key("box-" + key).Style(wrapAttrs...)
	hoveredSig := ui.NewSignal(false)
	wrap.OnHover(func(in bool) { hoveredSig.Set(in) })
	fgColor := func() s.Color {
		cur := r.Get()
		if hoveredSig.Get() {
			return cur.InkMuted
		}
		return cur.InkFaint
	}
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	reducedFn := func() bool { return a.app.ReduceMotion() || r.Get().Reduced }
	collapsible := onToggle != nil
	showSelf := func() bool { return captured == nil || !captured() }
	wrap.Children(func() {
		ui.Show(showSelf, func() {
			renderContent := func() {
				ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(4), s.Align(s.Center)).Children(func() {
					ui.Text(title).Style(
						s.FontSize(13), s.LineHeight(1.2), s.FontWeight(theme.WeightMedium), s.TextColor(fgColor), s.SingleLine(true),
					)
					if collapsible {
						anim.RotatingChevronReveal(open, func() bool { return !open() || hoveredSig.Get() }, 12, inkMuted, false)
					}
					ui.Spacer()
					ui.Show(func() bool { return !open() }, func() {
						summaryRow := ui.Row().Key(key+"-summary").Style(
							s.Height(s.Fill), s.MinWidth(20), s.Justify(s.End), s.Align(s.Center),
						)
						if onAction != nil || extraActions != nil {
							alpha := anim.AnimateToOrJump(func() float32 {
								if hoveredSig.Get() {
									return 0
								}
								return 1
							}, anim.HoverFadeAnimation(), reducedFn)
							summaryRow.Style(ui.LiveOpacity(alpha))
						}
						type summaryKey struct {
							mark          sidebarsess.GroupActivityMark
							active, count int
						}
						summaryRow.Children(func() {
							ui.DynamicOn(func() summaryKey {
								_ = a.app.Signals.Watch(kit.DomainSidebar)
								_ = a.app.Signals.Watch(kit.DomainOverlays)
								list, cnt := summaryFn()
								mark, active := sidebarsess.GroupActivityOf(a.app, a.host.Sessions, list)
								return summaryKey{mark: mark, active: active, count: cnt}
							}, func(_ summaryKey) {
								list, cnt := summaryFn()
								sidebarsess.BuildGroupActivity(a.app, a.host.Sessions, list, cnt, s.Color{})
							})
						})
					})
				})
			}
			if collapsible {
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key: key, Label: title, Tone: primitive.ToneBare,
					FillWidth: true, Padding: s.Padding(0, 8), Radius: primitive.RadiusBtn,
					ExtraStyle: []s.Attr{s.Height(s.Fill)}, OnClick: onToggle,
				}).Children(renderContent)
			} else {
				ui.Row().Key(key).Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 8), s.Align(s.Center)).Children(renderContent)
			}
			if onAction != nil || extraActions != nil {
				ui.Show(func() bool {
					_ = a.app.Signals.Watch(kit.DomainOverlays)
					return hoveredSig.Get() || (extraActions != nil && a.app.SessionList.ProjectSortMenuOpen)
				}, func() {
					theme.ApplyMotion(
						ui.Row().Key(key+"-actions").Style(
							s.Position(s.Absolute), s.Top(actionTop), s.Bottom(0), s.Right(4), s.Align(s.Center), s.Gap(2),
						),
						anim.HoverRevealTransition(),
					).Children(func() {
						if extraActions != nil {
							extraActions()
						}
						if onAction != nil {
							action.IconButton(action.IconSpec{
								Key:      key + "-add",
								Icon:     icons.Plus,
								Label:    actionLabel,
								Tooltip:  actionLabel,
								Size:     22,
								IconSize: 13,
								Radius:   theme.Peek().RBtn,
								OnClick:  onAction,
							})
						}
					})
				})
			}
		})
	})
	return wrap
}
