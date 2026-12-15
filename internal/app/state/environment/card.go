// card.go 负责汇总环境卡片分区快照并渲染浮于转录区右上角的实底环境卡片壳体、五段分区布局、可折叠分组与空态恢复入口。
package environment

import (
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

const (
	cardLaneInset       float32 = 12
	cardLaneMinWidth    float32 = 200
	cardLaneMaxWidth    float32 = 280
	cardLaneZIndex              = 25
	cardUnmountEpsilon  float32 = 0.001
	cardSettledEpsilon  float32 = 0.999
	groupCaretSize      float32 = 11
	groupRunningDotSize float32 = 6
	groupCaretAnimDur           = 150 * time.Millisecond
)

// BuildSections 汇总当前环境卡片的全部内建分区快照，作为 BuildToggle、BuildCard 与 BuildOverlays 共享的单一事实源。
func BuildSections(m locales.Messages, st *State, host Host) []SectionSnapshot {
	sections := []SectionSnapshot{
		BuildOpenInSection(m, st, host),
		BuildGitBranchSection(m, st, host),
		BuildGitActionsSection(m, st, host),
		BuildReferencesSection(m, st, host),
	}
	if len(host.ApprovedPlans) > 0 {
		sections = append(sections, BuildPlansSection(m, st, host))
	}
	return sections
}

// BuildCard 渲染实底环境卡片：
// 宽屏并排态（DockedActive）直接以流式子元素落位在右侧独立槽位中，不遮挡消息流；
// 窄屏悬浮态（ModeOverlay）与兼容悬浮态（ModeFloating）以右上角浮层渲染（空处点击穿透），
// 并在悬浮开合期间挂载 150ms/120ms 离屏缩放淡变，稳态零离屏纹理开销。
func BuildCard(m locales.Messages, st *State, host Host, stageWidth float32, sections []SectionSnapshot) {
	if st == nil {
		return
	}
	st.ResetForSession(host.SessionID, host.CWD)
	c := ui.Current()
	r := theme.Reader()
	readReduced := func() bool { return host.Reduced || r.Get().Reduced }
	syncCardMotion := func(now time.Time, open bool) (float32, bool, time.Duration) {
		prof := motion.Peek()
		reduced := host.Reduced || r.Peek().Reduced || prof.Reduced || prof.Instant
		enterDur := prof.Menu.Enter
		exitDur := prof.Menu.Exit
		startScale := prof.Menu.StartScale
		if enterDur <= 0 {
			enterDur = theme.CardEnterDuration
		}
		if exitDur <= 0 {
			exitDur = theme.CardExitDuration
		}
		return st.Motion.SyncWithSurface(now, open, reduced, enterDur, exitDur, startScale)
	}
	dockedFlow := st.DockedActive

	wantOpenFn := func() bool {
		_ = st.Version()
		return st.IsEffectiveOpen(host.Mode, host.currentPrefs())
	}

	initWantOpen := ui.Untrack(wantOpenFn)
	var initMounted, initAnimating, initMoving bool
	var initRemaining time.Duration
	var cancelMotion func()
	stopMotionTimer := func() {
		if cancelMotion != nil {
			cancelMotion()
			cancelMotion = nil
		}
	}
	ui.OnCleanup(stopMotionTimer)
	if dockedFlow {
		initMounted, st.OverlayVisible = true, false
	} else {
		progress, moving, remaining := syncCardMotion(c.Now(), initWantOpen)
		initMounted = initWantOpen || moving || progress > cardUnmountEpsilon
		initAnimating = initMounted && (moving || progress < cardSettledEpsilon)
		initMoving, initRemaining, st.OverlayVisible = moving, remaining, initWantOpen
		if !initMounted {
			st.LastCardHeight = 0
		}
	}

	mountedSig := ui.NewSignal(initMounted)
	animatingSig := ui.NewSignal(initAnimating)
	wantOpenSig := ui.NewSignal(initWantOpen)
	var scheduleMotionTimer func(remaining time.Duration)
	scheduleMotionTimer = func(remaining time.Duration) {
		stopMotionTimer()
		if remaining <= 0 {
			remaining = 16 * time.Millisecond
		}
		cancelMotion = c.After(remaining, func() {
			cancelMotion = nil
			curOpen := wantOpenSig.Peek()
			prog, stillMoving, rem := st.Motion.Sample(c.Now())
			if stillMoving {
				scheduleMotionTimer(rem)
				return
			}
			animatingSig.Set(curOpen && prog < cardSettledEpsilon)
			if !curOpen && prog <= cardUnmountEpsilon {
				st.LastCardHeight = 0
				mountedSig.Set(false)
			}
		})
	}
	scheduleMotionSettle := func(open bool) {
		stopMotionTimer()
		if dockedFlow {
			mountedSig.Set(true)
			animatingSig.Set(false)
			st.OverlayVisible = false
			return
		}
		progress, moving, remaining := syncCardMotion(c.Now(), open)
		st.OverlayVisible = open
		if !open && !moving && progress <= cardUnmountEpsilon {
			st.LastCardHeight = 0
			mountedSig.Set(false)
			animatingSig.Set(false)
			return
		}
		mountedSig.Set(true)
		animatingSig.Set(moving || progress < cardSettledEpsilon)
		if moving {
			scheduleMotionTimer(remaining)
		}
	}

	if !dockedFlow && initMoving {
		scheduleMotionTimer(initRemaining)
	}
	ui.Watch(wantOpenFn, func(open, _ bool) {
		wantOpenSig.Set(open)
		scheduleMotionSettle(open)
	})

	renderCard := func() {
		// 悬浮态环境卡片覆盖在对话流之上，挂防穿透护盾拦截卡片空白与标题区点击穿透到底层交互元素。
		attrs := []s.Attr{
			s.Width(s.Fill), s.MaxHeight(s.Percent(100)),
			s.BorderWidth(1), s.Overflow(s.Clip),
			overlay.BlockBackdropPointerAttr(),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(
					s.Radius(cur.RCard), s.BorderColor(cur.LineFloat),
					s.Background(CardSurfaceColor(cur)), theme.PopoverShadowAttr(cur.DarkMix),
				)
			}),
		}
		if dockedFlow {
			attrs = append(attrs, s.Shrink(1), s.MinHeight(0))
		}
		card := ui.Column().Key("env-card").Ref(&st.CardHandle).Style(attrs...)
		card.IgnoreInput(func() bool {
			return !wantOpenSig.Get() || (dockedFlow && host.Mode != ModeDocked)
		})

		if !dockedFlow {
			ui.Effect(func() {
				if animatingSig.Get() {
					card.Effect(theme.DialogScaleFadeEffectAt(&st.Motion, 1, 0, ui.Point{X: 2, Y: 2}))
				} else {
					card.Effect(nil)
				}
			})
		}

		if host.Mode == ModeOverlay {
			closeOverlay := func() {
				if !wantOpenSig.Peek() || st.HasOpenOverlay() || ui.Untrack(host.hasOpenSubMenu) || st.TogglePressedInside {
					return
				}
				st.OverlayOpen = false
				st.CloseMenus()
				if host.OnCloseSubMenus != nil {
					host.OnCloseSubMenus()
				}
				st.Touch()
			}
			card.OnPressOutside(closeOverlay)
			// 仅当卡片展开且无子菜单/确认弹窗打开时挂载 Esc，避免早退吞掉子菜单或全局 Esc。
			canCloseOnEsc := ui.NewMemo(func() bool {
				_ = st.Version()
				return wantOpenSig.Get() && !st.HasOpenOverlay() && !host.hasOpenSubMenu()
			})
			ui.Show(canCloseOnEsc, func() {
				ui.Shortcut(0, ui.KeyEscape, closeOverlay)
			})
		}

		// 捕获阶段监听右键按下，确保点击卡片内子按钮或空白内衬均稳定弹出显隐菜单。
		card.ObserveInput(func(ev ui.InputEvent) {
			if !wantOpenSig.Peek() || (dockedFlow && host.Mode != ModeDocked) {
				return
			}
			if ev.Kind != ui.InputPointerDown || ev.Button != 1 || st.SectionsMenu {
				return
			}
			b := card.Bounds()
			st.CloseMenus()
			st.SectionsMenu = true
			st.UsePointAnchor = true
			st.SectionsPoint = ui.Point{X: b.X + ev.X, Y: b.Y + ev.Y}
			st.Touch()
		})

		cardSize := card.Size()
		ui.Watch(func() float32 {
			if !wantOpenSig.Get() {
				return 0
			}
			return cardSize.Get().Height
		}, func(h, _ float32) {
			st.LastCardHeight = h
		})

		// 仅在隐藏分区集合变化时重建五段布局；分组折叠仅驱动 display.Collapse 内部信号，保证平滑收起不中断。
		hiddenKey := ui.NewMemo(func() string {
			return strings.Join(host.currentPrefs().Hidden, "\x00")
		})
		card.Children(func() {
			ui.DynamicOn(hiddenKey.Get, func(string) {
				prefs := ui.Untrack(host.currentPrefs)
				headSections := VisibleSectionsByPlace(prefs, sections, PlaceHead)
				vcsSections := VisibleSectionsByPlace(prefs, sections, PlaceVCS)
				bgSections := VisibleSectionsByPlace(prefs, sections, PlaceBackground)
				outSections := VisibleSectionsByPlace(prefs, sections, PlaceOutput)
				bodySections := make([]SectionSnapshot, 0, len(bgSections)+len(outSections))
				bodySections = append(bodySections, bgSections...)
				bodySections = append(bodySections, outSections...)
				footSections := VisibleSectionsByPlace(prefs, sections, PlaceFoot)
				hasAny := HasAnyVisibleContent(prefs, sections)

				buildCardTopHeader(r, st, host)

				var quickHead, toolHead []SectionSnapshot
				for _, sec := range headSections {
					if sec.Order < 0 {
						quickHead = append(quickHead, sec)
					} else {
						toolHead = append(toolHead, sec)
					}
				}

				hasBefore := false
				if len(quickHead) > 0 {
					buildCardBand(r, "env-card-quick", quickHead, false)
					hasBefore = true
				}
				if len(toolHead) > 0 {
					buildCardBand(r, "env-card-head", toolHead, hasBefore)
					hasBefore = true
				}
				if len(vcsSections) > 0 {
					buildCardBand(r, "env-card-vcs", vcsSections, hasBefore)
					hasBefore = true
				}
				if len(bodySections) > 0 {
					buildCardBody(r, st, host, bodySections, hasBefore, readReduced)
					hasBefore = true
				}
				if !hasAny {
					buildEmptySectionsPrompt(m, st)
					hasBefore = true
				}
				if len(footSections) > 0 {
					buildCardBand(r, "env-card-foot", footSections, hasBefore)
				}
			})
		})
	}

	ui.Show(mountedSig, func() {
		if dockedFlow {
			renderCard()
			return
		}
		laneW := cardLaneMaxWidth
		if stageWidth > 0 {
			laneW = min(cardLaneMaxWidth, max(cardLaneMinWidth, stageWidth-cardLaneInset*2))
		}
		ui.Column().Key("env-card-lane").Style(
			s.Position(s.Absolute),
			s.Top(cardLaneInset), s.Right(cardLaneInset+2), s.Bottom(cardLaneInset),
			s.Width(laneW), s.ZIndex(cardLaneZIndex),
		).PassThrough(true).Children(renderCard)
	})
}

func buildCardTopHeader(r ui.Reader[theme.Palette], st *State, host Host) {
	c := ui.Current()
	titleFn := func() string {
		loc := strings.TrimSpace(strings.ToLower(c.Locale()))
		if loc == "" || strings.HasPrefix(loc, "zh") {
			return "概览"
		}
		return "Overview"
	}
	moreLabelFn := func() string {
		if loc := c.Locale(); loc != "" {
			return locales.In(loc).EnvSectionsTitle()
		}
		return "显示哪些内容"
	}
	menuOpenFn := func() bool {
		_ = st.Version()
		return st.SectionsMenu && !st.UsePointAnchor
	}
	ui.Row().Key("env-card-topbar").Style(
		s.Width(s.Fill), s.NoShrink(true), s.Height(28),
		s.Padding(theme.Space6, theme.Space12, theme.Space2, theme.Space16),
		s.Align(s.Center), s.Gap(theme.Space6),
	).Children(func() {
		ui.Text(titleFn).Key("env-card-title").Style(
			s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
			s.SingleLine(true), s.Grow(1), s.MinWidth(0),
		)
		// 顶部 ⋮ 显隐管理锚点按钮：严禁挂载 PressScale，避免弹出菜单微幅右抖。
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:              "env-card-more-btn",
			Label:            moreLabelFn,
			Tooltip:          moreLabelFn,
			TooltipPlacement: theme.TooltipLeft,
			Tone:             primitive.ToneBare,
			Radius:           primitive.RadiusSM,
			Width:            22,
			Height:           22,
			ShrinkZero:       true,
			Align:            s.Center,
			Justify:          s.Center,
			Expanded:         menuOpenFn,
			Ref:              &st.SectionsAnchor,
			ExtraStyle: []s.Attr{
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					bg, fg := s.Transparent, cur.InkFaint
					if menuOpenFn() {
						bg, fg = cur.Elevated, cur.Ink
					}
					return s.Of(
						s.Radius(cur.RSM), s.Background(bg), s.TextColor(fg),
						s.Hover(s.Background(cur.CardHover), s.TextColor(cur.Ink)),
						s.Pressed(s.Background(cur.Elevated), s.TextColor(cur.Ink)),
						theme.HoverAttr(cur.Animating),
					)
				}),
			},
			OnClick: func() {
				wasOpen := st.SectionsMenu && !st.UsePointAnchor
				st.CloseMenus()
				if host.OnCloseSubMenus != nil {
					host.OnCloseSubMenus()
				}
				if !wasOpen {
					st.SectionsMenu = true
					st.UsePointAnchor = false
					st.Touch()
				}
			},
			Children: func(primitive.InteractiveState) {
				ui.Icon(icons.MoreVertical).Style(s.Width(13), s.Height(13), s.NoShrink(true))
			},
		})
	})
}

func buildCardBand(r ui.Reader[theme.Palette], key string, sections []SectionSnapshot, withTopBorder bool) {
	attrs := []s.Attr{s.Width(s.Fill), s.NoShrink(true), s.Padding(theme.Space4, theme.Space6)}
	if withTopBorder {
		attrs = append(attrs, s.BorderWidth(1, 0, 0, 0), s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineFloat })))
	}
	ui.Column().Key(key).Style(attrs...).Children(func() {
		for _, sec := range sections {
			if sec.Render == nil {
				continue
			}
			render := sec.Render
			ui.Column().Key("env-sec-" + string(sec.ID)).Style(s.Width(s.Fill)).Children(func() {
				render()
			})
		}
	})
}

func buildCardBody(r ui.Reader[theme.Palette], st *State, host Host, sections []SectionSnapshot, withTopBorder bool, readReduced func() bool) {
	attrs := []s.Attr{s.Width(s.Fill), s.Shrink(1), s.MinHeight(0)}
	if withTopBorder {
		attrs = append(attrs, s.BorderWidth(1, 0, 0, 0), s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineFloat })))
	}
	ui.Column().Key("env-card-body-wrap").Style(attrs...).Children(func() {
		buildCardBodyScroll(r, st, host, sections, readReduced, nil, "", "")
	})
}

func buildCardBodyScroll(
	r ui.Reader[theme.Palette],
	st *State,
	host Host,
	sections []SectionSnapshot,
	readReduced func() bool,
	revealIDs map[SectionID]bool,
	prevSID, curSID string,
) {
	bodyScroll := st.EnsureBodyScroll()
	layout.NativeScroll("env-card-body", bodyScroll, layout.NativeScrollOptions{
		FitContent:  true,
		GuardNested: true,
		TopInset:    2,
		BottomInset: func() float32 { return 6 },
	}, func() {
		ui.Column().Key("env-card-body-inner").Style(s.Width(s.Fill), s.Padding(0, 0, theme.Space8, 0)).Children(func() {
			for i, sec := range sections {
				reveal := revealIDs != nil && shouldRevealSessionSection(true, prevSID, curSID, revealIDs, sec.ID)
				buildGroupWithReveal(r, host, sec, i > 0, readReduced, reveal)
			}
		})
	})
	buildCardBodyBottomFade(r, bodyScroll)
}

func buildCardBodyBottomFade(r ui.Reader[theme.Palette], bodyScroll *ui.ScrollState) {
	// 当下方仍有未滚到底的内容时，叠加纯 GPU 20px 底缘渐隐雾，彻底杜绝文字被底边框一刀切平。
	showFade := ui.NewMemo(func() bool {
		return bodyScroll.MaxY()-bodyScroll.Y() > 0.5
	})
	ui.Show(showFade, func() {
		fadeBox := ui.Box().Key("env-card-body-fade").Style(
			s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(0), s.Height(20), s.ZIndex(4),
		).IgnoreInput(true)
		theme.RepaintOn(fadeBox, r)
		fadeBox.Draw(func(painter *ui.Painter, rect ui.Rect) {
			if rect.W <= 0 || rect.H <= 0 {
				return
			}
			surf := CardSurfaceColor(r.Peek())
			const bands = 6
			bh := rect.H / bands
			for i := 0; i < bands; i++ {
				t := float32(i+1) / bands
				painter.Fill(ui.Rect{X: rect.X, Y: rect.Y + float32(i)*bh, W: rect.W, H: bh + 0.5}, surf.Alpha(t*t*0.95), 0)
			}
		})
	})
}

func buildGroup(r ui.Reader[theme.Palette], host Host, sec SectionSnapshot, withTopBorder bool, readReduced func() bool) {
	buildGroupWithReveal(r, host, sec, withTopBorder, readReduced, false)
}

func buildGroupWithReveal(r ui.Reader[theme.Palette], host Host, sec SectionSnapshot, withTopBorder bool, readReduced func() bool, reveal bool) {
	secID := sec.ID
	isCollapsed := ui.NewMemo(func() bool {
		return host.currentPrefs().IsCollapsed(secID)
	})
	isOpen := func() bool { return !isCollapsed.Get() }

	groupAttrs := []s.Attr{s.Width(s.Fill), s.Padding(theme.Space4, theme.Space6)}
	if withTopBorder {
		groupAttrs = append(groupAttrs, s.BorderWidth(1, 0, 0, 0), s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineFloat })))
	}

	groupEl := ui.Column().Key("env-group-" + string(secID)).Style(groupAttrs...)
	if reveal {
		attachSectionReveal(groupEl, ui.Untrack(readReduced))
	}
	groupEl.Children(func() {
		ui.Box().Key("env-group-head-" + string(secID)).Style(s.Width(s.Fill)).Children(func() {
			var btn ui.Element
			// 因为 sec.Label 可能携带 MyGo i18n.Say 响应式翻译标记，必须将 string 直接传入 .Label(...) 才能在切换语言时原位更新。
			action.RowSurface(primitive.ClickableBoxSpec{
				Key:      "env-group-toggle-" + string(secID),
				Tone:     primitive.ToneBare,
				Padding:  s.Padding(theme.Space4, theme.Space10),
				Expanded: isOpen,
				Ref:      &btn,
				OnClick: func() {
					if host.OnSavePrefs != nil {
						host.OnSavePrefs(host.currentPrefs().ToggleCollapsed(secID))
					}
				},
				Children: func(st primitive.InteractiveState) {
					hotFn := func() bool { return st.Hovered() || btn.Focused() }

					rotAnim := theme.AnimateToOrJump(func() float32 {
						if isOpen() {
							return 90
						}
						return 0
					}, ui.Animation{Duration: groupCaretAnimDur, Ease: theme.EasePlumeOut}, readReduced)
					alphaAnim := theme.AnimateToOrJump(func() float32 {
						if hotFn() || isCollapsed.Get() {
							return 1
						}
						return 0
					}, ui.Animation{Duration: groupCaretAnimDur, Ease: theme.EasePlumeOut, NonMotion: true}, readReduced)

					textAttr := s.Of(
						s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.SingleLine(true),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(s.TextColor(cur.InkFaint), s.GroupHover(s.TextColor(cur.Ink)), s.GroupFocusWithin(s.TextColor(cur.Ink)), theme.HoverAttr(cur.Animating))
						}),
					)
					ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space6), s.Align(s.Center)).Children(func() {
						ui.Text(sec.Label).Style(textAttr)
						ui.Show(func() bool { return (sec.ShowCount || isCollapsed.Get()) && sec.ItemCount > 0 }, func() {
							ui.Box().Key("env-group-count-"+string(secID)).Style(
								s.Padding(1, 6), s.Radius(999), s.NoShrink(true),
								s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Elevated })),
							).Children(func() {
								ui.Text(strconv.Itoa(sec.ItemCount)).Style(
									s.FontSize(theme.FontMicro), s.FontFeatures("tnum"), s.FontWeight(theme.WeightMedium),
									s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
										return cur.Ink.Alpha(theme.Lerp(0.60, 0.78, cur.DarkMix))
									})),
									s.SingleLine(true),
								)
							})
						})
						ui.Show(func() bool { return sec.Running }, func() {
							ui.Box().Key("env-group-running-"+string(secID)).Style(
								s.Width(groupRunningDotSize), s.Height(groupRunningDotSize),
								s.Radius(groupRunningDotSize/2), s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ok })), s.NoShrink(true),
							).IgnoreInput(true)
						})
						ui.Spacer()
						ui.Icon(icons.Chevron).Key("env-group-caret-"+string(secID)).Style(
							s.Width(groupCaretSize), s.Height(groupCaretSize), s.NoShrink(true),
							theme.StyleOf(r, func(cur theme.Palette) s.Attr {
								return s.Of(s.TextColor(cur.InkFaint), s.GroupHover(s.TextColor(cur.InkMuted)), s.GroupFocusWithin(s.TextColor(cur.InkMuted)), theme.HoverAttr(cur.Animating))
							}),
							ui.LivePose(ui.AnimatedPose{Rotate: rotAnim}),
							ui.LiveOpacity(alphaAnim),
						)
					})
				},
			}).Label(sec.Label)
		})
		if sec.Render != nil {
			render := sec.Render
			display.CollapseDynamic("env-sec-collapse-"+string(secID), isOpen, readReduced, func() {
				ui.Column().Key("env-sec-"+string(secID)).Style(s.Width(s.Fill), s.Padding(0, 0, theme.Space2, 0)).Children(func() {
					render()
				})
			})
		}
	})
}
