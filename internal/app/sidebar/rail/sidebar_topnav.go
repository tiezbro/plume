// sidebar_topnav.go 渲染侧栏常驻顶部横向 Pill 胶囊导航栏（恒定槽位、丝滑弹簧切页、TopNavEls 活体拖排与自适应更多菜单）。
package rail

import (
	"strings"
	"time"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

var (
	topNavCapsuleSpring = ui.Animation{Spring: ui.SpringOptions{Duration: 260 * time.Millisecond, Bounce: 0.14}, NonMotion: true}
	topNavColorAnim     = ui.Animation{Duration: anim.PlumeDurationBase, Ease: anim.EasePlumeOut, NonMotion: true}
)

type topNavSnap struct {
	font            ui.Font
	visible         []sidebarShortcutItem
	overflow        []sidebarShortcutItem
	visibleIDs      []string
	visibleIdx      map[string]int
	visibleSig      string
	displayActiveID string
	canDragAny      bool
}

type topNavWidthKey struct {
	title string
	font  ui.Font
}

func (a *view) computeTopNavSnap(m locales.Messages, availW float32, font ui.Font, measureLabel func(string, ui.Font) float32) *topNavSnap {
	st := &a.app.SessionList.Shortcuts
	items, _ := a.resolveDualNavPinned(a.buildShortcutCatalog(m))
	displayActiveID := a.activeTopNavID()
	visible, overflow := partitionTopNavItemsWithMeasure(items, availW, state.SidebarTopNavMaxVisible, font, measureLabel)
	visibleIDs := make([]string, 0, len(visible))
	visibleIdx := make(map[string]int, len(visible))
	for i, it := range visible {
		visibleIDs = append(visibleIDs, it.ID)
		visibleIdx[it.ID] = i
	}
	if st.TopNavDrag.Active {
		if _, ok := visibleIdx[st.TopNavDrag.ItemID]; !ok {
			dragY := st.TopNavDrag.DragY
			st.TopNavDrag = state.SidebarShortcutDragState{DragY: dragY}
		}
	}
	return &topNavSnap{
		font: font, visible: visible, overflow: overflow, visibleIDs: visibleIDs, visibleIdx: visibleIdx,
		visibleSig: strings.Join(visibleIDs, "\x00"), displayActiveID: displayActiveID,
		canDragAny: len(visible) > 2,
	}
}

// buildSidebarTopNavOnly 渲染三段式常驻骨架顶部的横向胶囊导航栏（与默认对话页及插件自定义侧栏 0px 稳定对齐）。
func (a *view) buildSidebarTopNavOnly(keyPrefix string, availW func() float32) {
	r := theme.Reader()
	ui.Column().Key(keyPrefix+"sidebar-topnav-frame").Style(
		s.Width(s.Fill), s.NoShrink(true), s.Padding(4, 10),
	).Children(func() { a.buildSidebarTopNavBar(r, keyPrefix, availW) })
}

// buildSidebarTopNavBar 渲染常驻顶部横向 Pill 胶囊导航栏：恒定槽位零挤走、直接按住拖排、右键/长按呼出统一自定义浮层。
func (a *view) buildSidebarTopNavBar(r ui.Reader[theme.Palette], keyPrefix string, availW func() float32) {
	c := ui.Current()
	st := &a.app.SessionList.Shortcuts

	// 因为顶栏导航标签集合与字体在常规会话切换/插件刷新期间极少变化，
	// 在 UI 线程局部缓存整形宽度（有界 64 项、零锁）可避免每次 DomainSidebar/DomainPlugins 通知重复触发 CoreText 整形。
	labelWidthCache := map[topNavWidthKey]float32{}
	measureLabel := func(title string, font ui.Font) float32 {
		key := topNavWidthKey{title: title, font: font}
		if w, ok := labelWidthCache[key]; ok {
			return w
		}
		w := topNavLabelWrapWidth(title, font)
		if len(labelWidthCache) >= 64 {
			clear(labelWidthCache)
		}
		labelWidthCache[key] = w
		return w
	}

	var prevSnap *topNavSnap
	snapMemo := ui.NewMemo(func() *topNavSnap {
		_ = a.app.Signals.Watch(kit.DomainSidebar)
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		_ = a.app.Signals.Watch(kit.DomainPlugins)
		w := float32(0)
		if availW != nil {
			w = availW()
		}
		next := a.computeTopNavSnap(
			locales.In(c.Locale()),
			w,
			ui.Font{Family: c.Theme().Font, Size: 13, Weight: int(theme.WeightMedium), Lang: c.Locale()},
			measureLabel,
		)
		if prevSnap != nil && topNavSnapEquivalent(prevSnap, next) {
			return prevSnap
		}
		prevSnap = next
		return next
	})

	bar := ui.Row().Key(keyPrefix+"sidebar-topnav-bar").Style(
		s.Width(s.Fill), s.Height(topNavItemHeight+8), s.NoShrink(true), s.Padding(4, 0), s.Align(s.Center),
		s.Gap(topNavItemGap),
	).Ref(&st.TopNavAnchorHandle)

	bar.Children(func() {
		ui.DynamicOn(func() string { return snapMemo.Get().visibleSig }, func(_ string) {
			for idx, item := range snapMemo.Peek().visible {
				a.buildTopNavCapsuleItem(r, keyPrefix, idx, item, snapMemo, measureLabel)
			}
		})
		ui.Show(func() bool { return len(snapMemo.Get().overflow) > 0 }, func() {
			a.buildTopNavMoreButton(r, keyPrefix, snapMemo)
		})
	})
}

func (a *view) buildTopNavCapsuleItem(
	r ui.Reader[theme.Palette], keyPrefix string, idx int,
	initItem sidebarShortcutItem, snapMemo *ui.Memo[*topNavSnap],
	measureLabel func(string, ui.Font) float32,
) {
	st := &a.app.SessionList.Shortcuts
	itemID, itemKey, radius := initItem.ID, keyPrefix+"topnav-"+initItem.ID, topNavItemHeight/2
	liveItem := func() sidebarShortcutItem {
		sn := snapMemo.Get()
		if i, ok := sn.visibleIdx[itemID]; ok && i < len(sn.visible) {
			return sn.visible[i]
		}
		return initItem
	}
	labelWrapWidth := ui.NewMemo(func() float32 { return measureLabel(liveItem().Title, snapMemo.Get().font) })
	reducedFn := func() bool { return a.app.ReduceMotion() || r.Get().Reduced }
	activeFn := func() bool { return snapMemo.Get().displayActiveID == itemID }
	canDragFn := func() bool { return snapMemo.Get().canDragAny && !initItem.Locked }
	isDragging := func() bool {
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		return st.TopNavDrag.Started
	}

	ui.Show(func() bool {
		return canDragFn() && isDragging() && st.TopNavDrag.To == idx && st.TopNavDrag.From > idx
	}, func() { drawTopNavVerticalDropLine(keyPrefix+"tn-drop-before-"+itemID, r) })

	expand := anim.AnimateToOrJump(func() float32 {
		if activeFn() {
			return 1
		}
		return 0
	}, topNavCapsuleSpring, reducedFn)

	hoveredSig, pressedSig, chargeSig := ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal[float32](0)
	bgAnim := theme.AnimateColorTo(r, func() s.Color {
		cur := r.Get()
		act, hov, prs := activeFn(), hoveredSig.Get(), pressedSig.Get()
		switch {
		case prs:
			return cur.Elevated
		case act && hov:
			return cur.Ink.Alpha(theme.Lerp(0.105, 0.155, cur.DarkMix))
		case act:
			return cur.Ink.Alpha(theme.Lerp(0.075, 0.12, cur.DarkMix))
		case hov:
			return cur.CardHover
		default:
			return s.Transparent
		}
	}, topNavColorAnim)
	fgAnim := func(pickIdle func(theme.Palette) s.Color) *ui.AnimatedColor {
		return theme.AnimateColorTo(r, func() s.Color {
			cur := r.Get()
			if activeFn() || hoveredSig.Get() || pressedSig.Get() {
				return cur.Ink
			}
			return pickIdle(cur)
		}, topNavColorAnim)
	}
	iconFgAnim := fgAnim(func(cur theme.Palette) s.Color { return cur.Icon })
	textFgAnim := fgAnim(func(cur theme.Palette) s.Color { return cur.InkMuted })

	var slot ui.Element
	slot = ui.Box().Key(itemKey).Style(
		s.Height(topNavItemHeight), s.Radius(radius), s.NoShrink(true),
		s.Width(func() s.Length {
			expW := min(topNavExpandedMaxW, max(topNavExpandedMinW, float32(9)+16+labelWrapWidth.Get()))
			return s.Px(topNavIconWidth + (expW-topNavIconWidth)*clamp01(expand.Get()))
		}),
		s.Background(bgAnim.Get),
		s.Opacity(func() float32 {
			if canDragFn() && isDragging() && st.TopNavDrag.ItemID == itemID {
				return 0.42
			}
			return 1
		}),
	)
	slot.OnHover(func(in bool) { hoveredSig.Set(in) })
	if st.TopNavEls == nil {
		st.TopNavEls = map[string]ui.Element{}
	}
	st.TopNavEls[itemID] = slot
	ui.OnCleanup(func() {
		if st.TopNavEls != nil && st.TopNavEls[itemID] == slot {
			delete(st.TopNavEls, itemID)
		}
	})
	slot.DrawOver(func(painter *ui.Painter, rect ui.Rect) {
		if prog := chargeSig.Peek(); prog > 0.01 {
			drawLongPressRingOverlay(painter, rect, radius, prog, r.Peek().Accent)
		}
	})
	theme.RepaintOn(slot, r)

	slot.Children(func() {
		var consumeGesture func() bool
		btn := primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:   itemKey + "-btn",
			Label: func() string { return liveItem().Title },
			Tooltip: func() string {
				if activeFn() {
					return ""
				}
				return liveItem().Tooltip
			},
			TooltipPlacement: theme.TooltipBottom,
			Tone:             primitive.ToneBare,
			CustomRadius:     radius,
			FillWidth:        true,
			ExtraStyle:       []s.Attr{s.Height(s.Fill)},
			OnClick: func() {
				if consumeGesture == nil || !consumeGesture() {
					a.activateNavItem(itemID)
				}
			},
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 0, 0, 9), s.Align(s.Center)).Children(func() {
					ui.Box().Key(itemKey+"-ic-box").Style(
						s.Width(16), s.Height(16), s.NoShrink(true), s.Justify(s.Center), s.Align(s.Center),
						s.TextColor(iconFgAnim.Get),
					).Children(func() {
						kit.AnimatedIcon(itemKey+"-ic", initItem.Icon, 15.5, s.Color{}, func() bool {
							return hoveredSig.Get() && !isDragging()
						})
					})
					ui.Show(func() bool {
						return labelWrapWidth.Get()*clamp01(expand.Get()) > 1
					}, func() {
						ui.Row().Key(itemKey+"-label-wrap").Style(
							s.Height(topNavItemHeight), s.Padding(0, 10, 0, 5), s.Align(s.Center), s.Overflow(s.Clip),
							s.Width(func() s.Length {
								return s.Px(max(float32(0), labelWrapWidth.Get()*clamp01(expand.Get())))
							}),
							ui.LiveOpacity(func() float32 { return clamp01((clamp01(expand.Get()) - 0.22) / 0.78) }),
							ui.LivePose(func() s.Transform {
								ev := clamp01(expand.Get())
								if ev >= 0.995 {
									return s.Transform{}
								}
								return s.Transform{X: -4 * (1 - ev)}
							}),
						).Children(func() {
							ui.Text(func() string { return liveItem().Title }).Style(
								s.FontSize(13), s.FontWeight(theme.WeightMedium), s.TextColor(textFgAnim.Get),
								s.SingleLine(true), s.MinWidth(0),
							)
						})
					})
				})
			},
		})
		theme.ApplyPressMotion(btn)

		consumeGesture = a.bindNavItemGesture(btn, navGestureSpec{
			Slot: state.SidebarNavSlotTopBar, ItemID: itemID, Title: initItem.Title, Horizontal: true,
			CanDrag: func() bool { return snapMemo.Peek().canDragAny && !initItem.Locked },
			Index:   func() int { return idx },
			IDs:     func() []string { return snapMemo.Peek().visibleIDs },
			Host:    func() ui.Element { return slot },
			Charge:  chargeSig,
			ClampDropTo: func(ids []string, to int) int {
				if to == 0 && len(ids) > 0 && ids[0] == state.SidebarTopNavHome {
					return 1
				}
				return to
			},
			OnRightClick: func(_ ui.Point) { a.openTopNavContextMenu(slot, itemID, ui.Untrack(liveItem).Title) },
			OnLongPress:  func() { a.openUnifiedNavCustomizer(true) },
			OnReorder: func(ids []string, from, to int) {
				if a.app.Prefs.MoveSidebarTopNav(ids, from, to) {
					a.app.SavePreferences()
				}
			},
		})
		btn.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && ev.Button == 0 {
				pressedSig.Set(true)
			} else if ev.Kind == ui.PointerRelease || ev.Kind == ui.PointerCancel {
				pressedSig.Set(false)
			}
		})

		ui.Show(func() bool { return liveItem().BadgeCount > 0 }, func() {
			ui.Box().Key(itemKey+"-dot").Style(
				s.Position(s.Absolute), s.Right(5), s.Top(4), s.Width(6), s.Height(6), s.Radius(3), s.BorderWidth(1),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					dotColor := cur.Danger
					if !liveItem().BadgeDanger {
						dotColor = cur.Accent
					}
					return s.Of(s.Background(dotColor), s.BorderColor(cur.WindowBg))
				}),
			).HitTest(func(_, _ float32, _ ui.Rect) bool { return false })
		})
	})

	ui.Show(func() bool {
		return canDragFn() && isDragging() && st.TopNavDrag.To == idx && st.TopNavDrag.From < idx
	}, func() { drawTopNavVerticalDropLine(keyPrefix+"tn-drop-after-"+itemID, r) })
}

func (a *view) buildTopNavMoreButton(r ui.Reader[theme.Palette], keyPrefix string, snapMemo *ui.Memo[*topNavSnap]) {
	controlCursor := theme.ControlCursor()

	st := &a.app.SessionList.Shortcuts
	btnKey, radius := keyPrefix+"topnav-more", topNavItemHeight/2

	moreState := func() (activeTitle string, badgeSum int, active bool) {
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		activeTitle, badgeSum = overflowHasActiveAndBadge(snapMemo.Get().overflow, a.isTopNavItemActive)
		return activeTitle, badgeSum, activeTitle != "" || st.TopMoreOpen
	}
	tipFn := func() string {
		if activeTitle, _, _ := moreState(); activeTitle != "" {
			return locales.SidebarNavMoreActiveTooltip(activeTitle)
		}
		return locales.SidebarNavMoreTooltip()
	}

	var shell ui.Element
	shell = ui.Box().Key(btnKey).Style(
		s.Width(topNavIconWidth), s.Height(topNavItemHeight), s.Radius(radius), s.NoShrink(true),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			bg := s.Transparent
			if _, _, act := moreState(); act {
				bg = cur.Ink.Alpha(theme.Lerp(0.075, 0.12, cur.DarkMix))
			}
			return s.Of(s.Background(bg), s.Hover(s.Background(cur.CardHover)), s.Pressed(s.Background(cur.Elevated)), theme.HoverAttr(cur.Animating))
		}),
	).Ref(&st.TopMoreHandle)

	shell.Children(func() {
		btn := primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key: btnKey + "-btn", Label: locales.SidebarNavMoreTop, Tooltip: tipFn,
			TooltipPlacement: theme.TooltipBottom, Tone: primitive.ToneBare,
			ExtraStyle: []s.Attr{
				s.Width(s.Fill), s.Height(s.Fill), s.Radius(radius), s.Cursor(controlCursor),
				s.Justify(s.Center), s.Align(s.Center),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					fg := cur.Icon
					if _, _, act := moreState(); act {
						fg = cur.Ink
					}
					return s.Of(s.TextColor(fg), s.Hover(s.TextColor(cur.Ink)), s.Pressed(s.TextColor(cur.Ink)))
				}),
			},
		})
		theme.ApplyPressMotion(btn)
		btn.Children(func() { kit.AnimatedIconGroup(btnKey+"-ic", icons.MoreHorizontal, 15.5, s.Color{}) })
		btn.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && ev.Button == 1 {
				a.openTopNavContextMenu(shell, "", "")
			}
		})
		btn.OnClick(a.toggleTopNavMore)

		ui.Show(func() bool {
			activeTitle, badgeSum, _ := moreState()
			return badgeSum > 0 || activeTitle != ""
		}, func() {
			ui.Box().Key(btnKey+"-dot").Style(
				s.Position(s.Absolute), s.Right(5), s.Top(4), s.Width(6), s.Height(6), s.Radius(3), s.BorderWidth(1),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					col := cur.Accent
					if _, badgeSum, _ := moreState(); badgeSum > 0 {
						col = cur.Danger
					}
					return s.Of(s.Background(col), s.BorderColor(cur.WindowBg))
				}),
			).IgnoreInput(true)
		})
	})
}

func topNavItemsEqual(a, b []sidebarShortcutItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID ||
			a[i].Title != b[i].Title ||
			a[i].Tooltip != b[i].Tooltip ||
			a[i].BadgeCount != b[i].BadgeCount ||
			a[i].BadgeDanger != b[i].BadgeDanger ||
			a[i].Locked != b[i].Locked {
			return false
		}
	}
	return true
}

func topNavSnapEquivalent(a, b *topNavSnap) bool {
	return a.font == b.font && a.visibleSig == b.visibleSig && a.displayActiveID == b.displayActiveID && a.canDragAny == b.canDragAny &&
		topNavItemsEqual(a.visible, b.visible) && topNavItemsEqual(a.overflow, b.overflow)
}

func overflowHasActiveAndBadge(items []sidebarShortcutItem, isActive func(string) bool) (activeTitle string, badgeSum int) {
	for _, it := range items {
		if isActive != nil && isActive(it.ID) && activeTitle == "" {
			activeTitle = it.Title
		}
		badgeSum += max(0, it.BadgeCount)
	}
	return activeTitle, badgeSum
}

func truncateNavLabel(str string, maxRunes int) string {
	if utf8.RuneCountInString(str) <= maxRunes {
		return str
	}
	return string([]rune(str)[:maxRunes]) + "…"
}
