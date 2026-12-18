// sidebar_shortcuts.go 渲染默认对话侧栏的「新对话」按钮与快捷列表区（ItemEls 活体拖排、响应式徽标、条目进退场与激活指示胶囊）。
package rail

import (
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/theme"
)

type shortcutListSnap struct {
	catalog       []sidebarShortcutItem
	byID          map[string]sidebarShortcutItem
	listPinned    []sidebarShortcutItem
	visibleList   []sidebarShortcutItem
	overflowList  []sidebarShortcutItem
	pinnedIDs     []string
	pinnedIndex   map[string]int
	canDrag       bool
	wantMore      bool
	overflowCount int
}

func (a *view) computeShortcutListSnap(m locales.Messages) *shortcutListSnap {
	catalog := a.buildShortcutCatalog(m)
	byID := make(map[string]sidebarShortcutItem, len(catalog))
	for _, it := range catalog {
		byID[it.ID] = it
	}
	_, listPinned := a.resolveDualNavPinned(catalog)
	st := &a.app.SessionList.Shortcuts
	visibleList, overflowList := partitionShortcutListItems(listPinned, state.SidebarShortcutMaxVisible, false)
	pinnedIDs := make([]string, 0, len(visibleList))
	pinnedIndex := make(map[string]int, len(visibleList))
	for i, item := range visibleList {
		pinnedIDs = append(pinnedIDs, item.ID)
		pinnedIndex[item.ID] = i
	}
	if st.Drag.Active {
		if _, ok := pinnedIndex[st.Drag.ItemID]; !ok {
			dragY := st.Drag.DragY
			st.Drag = state.SidebarShortcutDragState{DragY: dragY}
		}
	}
	return &shortcutListSnap{
		catalog: catalog, byID: byID, listPinned: listPinned,
		visibleList: visibleList, overflowList: overflowList,
		pinnedIDs: pinnedIDs, pinnedIndex: pinnedIndex,
		canDrag:       len(visibleList) > 1,
		wantMore:      len(overflowList) > 0,
		overflowCount: len(overflowList),
	}
}

// buildSidebarChatTopSubZone 渲染默认对话侧栏内位于常驻顶栏正下方的「新对话」主按钮与快捷列表区（含直接拖拽排序与溢出更多行）。
func (a *view) buildSidebarChatTopSubZone(keyPrefix string) {
	c := ui.Current()
	r := theme.Reader()
	st := &a.app.SessionList.Shortcuts
	if st.LeavingCollapses == nil {
		st.LeavingCollapses = make(map[string]bool)
	}

	snapMemo := ui.NewMemo(func() *shortcutListSnap {
		_ = a.app.Signals.Watch(kit.DomainSidebar)
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		_ = a.app.Signals.Watch(kit.DomainPlugins)
		return a.computeShortcutListSnap(locales.In(c.Locale()))
	})

	var prevPinned map[string]bool
	orderTrackFn := func() []string {
		sn := snapMemo.Get()
		if prevPinned != nil {
			curReduced := a.app.ReduceMotion() || r.Peek().Reduced
			for id := range prevPinned {
				if _, stillPinned := sn.pinnedIndex[id]; !stillPinned && !curReduced {
					st.LeavingCollapses[id] = true
				}
			}
		}
		for id := range sn.pinnedIndex {
			delete(st.LeavingCollapses, id)
		}
		st.OrderTrack = syncShortcutOrderTrack(st.OrderTrack, sn.pinnedIDs, sn.catalog, st.LeavingCollapses)
		nextPinned := make(map[string]bool, len(sn.pinnedIndex))
		for id := range sn.pinnedIndex {
			nextPinned[id] = true
		}
		prevPinned = nextPinned
		return append([]string(nil), st.OrderTrack...)
	}

	ui.Column().Key(keyPrefix+"sidebar-top-zone").Style(
		s.Width(s.Fill), s.NoShrink(true), s.Padding(0, 10, 4, 10),
	).Children(func() {
		a.newChatRow()

		// 固定在「新对话」正下方的 0px 稳定锚点：无论下方快捷项如何增删，右侧「自定义侧栏导航」浮层 Y 坐标纹丝不动。
		ui.Box().Key(keyPrefix+"shortcuts-top-anchor").Style(
			s.Width(s.Fill), s.Height(0), s.NoShrink(true),
		).IgnoreInput(true).Ref(&st.TopAnchorHandle)

		ui.Column().Key(keyPrefix+"shortcuts-list").Style(
			s.Width(s.Fill),
			s.Dynamic(func() s.Attr {
				sn := snapMemo.Get()
				if len(sn.visibleList) > 0 || len(st.LeavingCollapses) > 0 || sn.wantMore {
					return s.Padding(3, 0, 0, 0)
				}
				return s.Padding(0)
			}),
		).Children(func() {
			ui.For(orderTrackFn, func(id string) string { return id }, func(id string) {
				if id == state.SidebarTopNavHome {
					return
				}
				if item, ok := snapMemo.Peek().byID[id]; ok {
					a.buildAnimatedShortcutRowSlot(r, keyPrefix, item, snapMemo)
				}
			})
			a.buildAnimatedShortcutMoreSlot(keyPrefix, snapMemo)
		})
	})
}

func isShortcutPinned(sn *shortcutListSnap, id string) bool {
	_, ok := sn.pinnedIndex[id]
	return ok
}

func isShortcutDraggable(sn *shortcutListSnap, id string) bool {
	return isShortcutPinned(sn, id) && sn.canDrag
}

// buildAnimatedShortcutRowSlot 用固定 32px 临界阻尼刚体缩放承载快捷行增删进退场，无裁切、无纯白渐变遮罩。
func (a *view) buildAnimatedShortcutRowSlot(
	r ui.Reader[theme.Palette], keyPrefix string, item sidebarShortcutItem, snapMemo *ui.Memo[*shortcutListSnap],
) {
	st := &a.app.SessionList.Shortcuts
	isPinnedFn := func() bool { return isShortcutPinned(snapMemo.Get(), item.ID) }
	reducedFn := func() bool { return a.app.ReduceMotion() || r.Get().Reduced }
	rowP := anim.AnimateToOrJump(func() float32 {
		if isPinnedFn() {
			return 1
		}
		return 0
	}, shortcutRowMotionAnim, reducedFn)
	ui.Watch(func() bool { return !isPinnedFn() && clamp01(rowP.Get()) > 0.02 }, func(leaving, _ bool) {
		if leaving {
			st.LeavingCollapses[item.ID] = true
		} else {
			delete(st.LeavingCollapses, item.ID)
		}
	})
	buildAnimatedShortcutRigidSlot(
		keyPrefix+"shortcut-slot-"+item.ID, rowP, shortcutRowSlotHeight, 30, 16, 0.97, 0.70,
		isPinnedFn, func() bool { return !isPinnedFn() },
		func() {
			a.buildSidebarShortcutRow(r, keyPrefix, item, snapMemo, func() bool { return !isPinnedFn() })
		},
	)
}

func (a *view) buildSidebarShortcutRow(
	r ui.Reader[theme.Palette], keyPrefix string, initItem sidebarShortcutItem, snapMemo *ui.Memo[*shortcutListSnap],
	closingFn func() bool,
) {
	st := &a.app.SessionList.Shortcuts
	itemID, rowKey := initItem.ID, keyPrefix+"shortcut-"+initItem.ID
	liveItem := func() sidebarShortcutItem {
		if it, ok := snapMemo.Get().byID[itemID]; ok {
			return it
		}
		return initItem
	}
	reducedFn := func() bool { return a.app.ReduceMotion() || r.Get().Reduced }
	itemIndex := func() int {
		if idx, ok := snapMemo.Get().pinnedIndex[itemID]; ok {
			return idx
		}
		return -1
	}
	canDrag := func() bool { return isShortcutDraggable(snapMemo.Get(), itemID) }
	isDragging := func() bool {
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		return st.Drag.Started
	}
	showDrop := func(before bool) bool {
		if !canDrag() || !isDragging() {
			return false
		}
		idx := itemIndex()
		return idx >= 0 && st.Drag.To == idx && ((before && st.Drag.From > idx) || (!before && st.Drag.From < idx))
	}
	ui.Show(func() bool { return showDrop(true) }, func() { drawShortcutDropLine(keyPrefix+"sc-drop-before-"+itemID, r) })

	hoveredSig, pressedSig, chargeSig := ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal[float32](0)
	activeFn := func() bool {
		_ = a.app.Signals.Watch(kit.DomainSidebar)
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		_ = a.app.Signals.Watch(kit.DomainSettings)
		return a.isShortcutActive(itemID)
	}

	var shell ui.Element
	shell = ui.Box().Key(rowKey).Style(
		s.Width(s.Fill), s.Height(30), s.Align(s.Center), s.Justify(s.Center),
		s.Opacity(func() float32 {
			if canDrag() && isDragging() && st.Drag.ItemID == itemID {
				return 0.42
			}
			return 1
		}),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			bg := s.Transparent
			if !closingFn() && pressedSig.Get() {
				bg = cur.Elevated
			} else if activeFn() || (!closingFn() && hoveredSig.Get()) {
				bg = cur.CardHover
			}
			return s.Of(s.Radius(cur.RBtn), s.Background(bg), theme.HoverAttr(cur.Animating))
		}),
	)
	shell.OnHover(func(in bool) { hoveredSig.Set(in) })
	if st.ItemEls == nil {
		st.ItemEls = map[string]ui.Element{}
	}
	st.ItemEls[itemID] = shell
	ui.OnCleanup(func() {
		if st.ItemEls != nil && st.ItemEls[itemID] == shell {
			delete(st.ItemEls, itemID)
		}
	})
	shell.DrawOver(func(painter *ui.Painter, rect ui.Rect) {
		if prog := chargeSig.Peek(); prog > 0.01 {
			cur := r.Peek()
			drawLongPressRingOverlay(painter, rect, cur.RBtn, prog, cur.Accent)
		}
	})
	theme.RepaintOn(shell, r)

	pillP := anim.AnimateToOrJump(func() float32 {
		if activeFn() {
			return 1
		}
		return 0
	}, ui.Animation{Duration: anim.PlumeDurationBase, Ease: anim.EasePlumeOut, NonMotion: true}, reducedFn)

	shell.Children(func() {
		var consumeGesture func() bool
		hotFn := func() bool { return activeFn() || (!closingFn() && (hoveredSig.Get() || pressedSig.Get())) }
		mainBtn := primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:        rowKey + "-btn",
			Label:      func() string { return liveItem().Title },
			Tone:       primitive.ToneBare,
			Radius:     primitive.RadiusBtn,
			FillWidth:  true,
			Align:      s.Center,
			Padding:    s.Padding(0, 8, 0, 10),
			ExtraStyle: []s.Attr{s.Height(s.Fill)},
			OnClick: func() {
				if consumeGesture == nil || !consumeGesture() {
					a.activateShortcut(itemID)
				}
			},
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center)).Children(func() {
					ui.Box().Style(s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.TextColor(func() s.Color {
						cur := r.Get()
						if hotFn() {
							return cur.Ink
						}
						return cur.Icon
					})).Children(func() {
						kit.AnimatedIcon(rowKey+"-icon", initItem.Icon, 15, s.Color{}, func() bool {
							return !closingFn() && hoveredSig.Get() && !isDragging()
						})
					})
					ui.Box().Key(rowKey+"-ic-gap").Style(s.Width(8), s.NoShrink(true))
					ui.Text(func() string { return liveItem().Title }).Style(
						s.FontSize(13.5), s.LineHeight(1.2), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							w, col := theme.WeightRegular, cur.InkMuted
							if activeFn() {
								w = theme.WeightMedium
							}
							if hotFn() {
								col = cur.Ink
							}
							return s.Of(s.FontWeight(w), s.TextColor(col))
						}),
					)
					type badgeKey struct {
						count  int
						danger bool
						show   bool
					}
					ui.DynamicOn(func() badgeKey {
						it := liveItem()
						return badgeKey{count: it.BadgeCount, danger: it.BadgeDanger, show: it.BadgeCount > 0 && !activeFn()}
					}, func(bk badgeKey) {
						if bk.show {
							buildShortcutBadgePill(rowKey+"-badge", bk.count, bk.danger)
						}
					})
				})
			},
		}).IgnoreInput(closingFn)
		mainBtn.OnPress(func(down bool) { pressedSig.Set(down) })
		theme.ApplyPressMotion(mainBtn)

		consumeGesture = a.bindNavItemGesture(mainBtn, navGestureSpec{
			Slot: state.SidebarNavSlotShortcutList, ItemID: itemID, Title: initItem.Title,
			CanDrag:      func() bool { return isShortcutDraggable(snapMemo.Peek(), itemID) },
			Index:        func() int { return snapMemo.Peek().pinnedIndex[itemID] },
			IDs:          func() []string { return snapMemo.Peek().pinnedIDs },
			Host:         func() ui.Element { return shell },
			Charge:       chargeSig,
			OnRightClick: func(pt ui.Point) { a.openShortcutContextMenuAt(pt, itemID, ui.Untrack(liveItem).Title) },
			OnLongPress:  func() { a.openUnifiedNavCustomizer(false) },
			OnReorder: func(ids []string, from, to int) {
				if a.app.Prefs.MoveSidebarShortcut(ids, from, to) {
					a.app.SavePreferences()
				}
			},
		})

		buildShortcutActivePill(rowKey+"-pill", pillP, r)
	})
	ui.Show(func() bool { return showDrop(false) }, func() { drawShortcutDropLine(keyPrefix+"sc-drop-after-"+itemID, r) })
}

// partitionShortcutListItems 按直出条数上限切分「新对话」下方快捷列表；编辑态临时全部展开以便排序管理。
func partitionShortcutListItems(items []sidebarShortcutItem, maxVisible int, editMode bool) (visible, overflow []sidebarShortcutItem) {
	if len(items) == 0 {
		return nil, nil
	}
	if maxVisible <= 0 {
		maxVisible = state.SidebarShortcutMaxVisible
	}
	if editMode || len(items) <= maxVisible {
		return items, nil
	}
	return items[:maxVisible], items[maxVisible:]
}

func (a *view) closeAnchoredSidebarMenus() {
	if (a.app.Workspace.ProjectMenu != nil && !a.app.Workspace.ProjectMenu.FromPoint) ||
		(a.app.SessionList.Menu != nil && !a.app.SessionList.Menu.FromPoint && !a.app.SessionList.Menu.BelowAnchor) {
		ui.Current().Post(func() {
			changed := false
			if a.app.Workspace.ProjectMenu != nil && !a.app.Workspace.ProjectMenu.FromPoint {
				a.app.Workspace.ProjectMenu = nil
				changed = true
			}
			if a.app.SessionList.Menu != nil && !a.app.SessionList.Menu.FromPoint && !a.app.SessionList.Menu.BelowAnchor {
				a.app.CloseSessionMenu()
				changed = true
			}
			if changed {
				a.app.Signals.Notify(kit.DomainOverlays)
			}
		})
	}
}

func formatShortcutBadgeCount(n int) string {
	switch {
	case n <= 0:
		return ""
	case n > 99:
		return "99+"
	default:
		return strconv.Itoa(n)
	}
}

func buildShortcutBadgePill(key string, count int, danger bool) {
	label := formatShortcutBadgeCount(count)
	if label == "" {
		return
	}
	r := theme.Reader()
	bg := theme.ColorOf(r, func(cur theme.Palette) s.Color {
		if danger {
			return cur.Danger
		}
		return cur.Accent
	})
	foreground := theme.ColorOf(r, func(cur theme.Palette) s.Color {
		background := cur.Accent
		if danger {
			background = cur.Danger
		}
		return theme.ReadableInk(background, cur.OnAccent)
	})
	ui.Box().Key(key).Style(
		s.MinWidth(16), s.Height(16), s.Padding(0, 4), s.Radius(8),
		s.Background(bg), s.Justify(s.Center), s.Align(s.Center), s.NoShrink(true),
	).IgnoreInput(true).Children(func() {
		ui.Text(label).Style(
			s.Font("monospace"), s.FontSize(9.5), s.FontWeight(theme.WeightSemibold),
			s.LineHeight(1), s.FontFeatures("tnum"), s.TextColor(foreground), s.SingleLine(true),
		)
	})
}
