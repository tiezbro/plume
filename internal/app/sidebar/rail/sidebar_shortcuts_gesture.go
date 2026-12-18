// sidebar_shortcuts_gesture.go 负责侧栏顶部快捷区的三态手势仲裁（短按切页、按住移动拖拽排序、按住不动 420ms 长按进编辑态）与编辑态切换。
package rail

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"

	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
)

const (
	shortcutToggleDebounce    = 220 * time.Millisecond
	shortcutLongPressVisualAt = 100 * time.Millisecond
	shortcutLongPressDuration = 420 * time.Millisecond
	shortcutLongPressNewChat  = "__new_chat__"
)

// toggleDebouncedOverlay 统一处理带 220ms 关后防抖的浮层显隐切换，防止点击触发钮自身先关再立刻重开。
func (a *view) toggleDebouncedOverlay(open *bool, closedAt *time.Time, onOpen func()) {
	now := ui.Current().Now()
	if *open {
		*open, *closedAt = false, now
		a.app.Signals.Notify(kit.DomainOverlays)
		return
	}
	if !closedAt.IsZero() && now.Sub(*closedAt) < shortcutToggleDebounce {
		*closedAt = time.Time{}
		return
	}
	a.app.MainWindow().CloseTransientPopovers()
	if onOpen != nil {
		onOpen()
	}
	*open = true
	a.app.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
}

func resetShortcutDrag(sd *state.SidebarShortcutDragState) {
	dragY := sd.DragY
	*sd = state.SidebarShortcutDragState{DragY: dragY}
}

// openUnifiedNavCustomizer 打开统一「自定义侧栏导航」管理浮层，关闭浮层即自动保存，绝不进入挤走图标或闪现 × 的残余编辑态。
func (a *view) openUnifiedNavCustomizer(anchorTop bool) {
	a.app.DismissSidebarHoverCard()
	a.app.MainWindow().CloseTransientPopovers()
	st := &a.app.SessionList.Shortcuts
	st.EditMode, st.TopNavEditMode = false, false
	resetShortcutDrag(&st.Drag)
	resetShortcutDrag(&st.TopNavDrag)
	st.TopNavPickerOpen = anchorTop
	st.PickerOpen = !anchorTop
	st.TopNavPickerClosedAt, st.PickerClosedAt = time.Time{}, time.Time{}
	a.app.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
}

func (a *view) closeUnifiedNavCustomizer() {
	st := &a.app.SessionList.Shortcuts
	now := ui.Current().Now()
	st.TopNavEditMode, st.EditMode = false, false
	st.TopNavPickerOpen, st.PickerOpen = false, false
	st.TopNavPickerClosedAt, st.PickerClosedAt = now, now
	st.ContextMenu = nil
	a.app.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
}

func (a *view) removeNavItemFromSlot(id string, fromTop bool) {
	m := locales.In(ui.Current().Locale())
	topPinned, listPinned := a.resolveDualNavPinned(a.buildShortcutCatalog(m))
	filterOut := func(items []sidebarShortcutItem) []string {
		out := make([]string, 0, len(items))
		for _, it := range items {
			if it.ID != id {
				out = append(out, it.ID)
			}
		}
		return out
	}
	if fromTop {
		a.app.Prefs.SetSidebarTopNav(filterOut(topPinned))
	} else {
		a.app.Prefs.SetSidebarShortcuts(filterOut(listPinned))
	}
	a.app.SavePreferences()
	a.app.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
}

func (a *view) moveNavItemToOtherSlot(id string, fromTop bool) {
	m := locales.In(ui.Current().Locale())
	topPinned, listPinned := a.resolveDualNavPinned(a.buildShortcutCatalog(m))
	toIDs := func(items []sidebarShortcutItem, skip string) []string {
		out := make([]string, 0, len(items)+1)
		for _, it := range items {
			if it.ID != skip {
				out = append(out, it.ID)
			}
		}
		return out
	}
	if fromTop {
		a.app.Prefs.SetSidebarTopNav(toIDs(topPinned, id))
		a.app.Prefs.SetSidebarShortcuts(append(toIDs(listPinned, id), id))
	} else {
		a.app.Prefs.SetSidebarShortcuts(toIDs(listPinned, id))
		a.app.Prefs.SetSidebarTopNav(append(toIDs(topPinned, id), id))
	}
	a.app.SavePreferences()
	a.app.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
}

func (a *view) toggleTopNavMore() {
	a.toggleDebouncedOverlay(&a.app.SessionList.Shortcuts.TopMoreOpen, &a.app.SessionList.Shortcuts.TopMoreClosedAt, nil)
}
func (a *view) toggleListMore() {
	a.toggleDebouncedOverlay(&a.app.SessionList.Shortcuts.ListMoreOpen, &a.app.SessionList.Shortcuts.ListMoreClosedAt, nil)
}

func (a *view) openTopNavContextMenu(slotEl ui.Element, itemID, itemTitle string) {
	b := slotEl.Bounds()
	a.openNavContextMenuAt(state.SidebarNavSlotTopBar, ui.Point{X: b.X, Y: b.Y + b.H + 4}, itemID, itemTitle)
}

func (a *view) openShortcutContextMenuAt(pt ui.Point, itemID, itemTitle string) {
	a.openNavContextMenuAt(state.SidebarNavSlotShortcutList, pt, itemID, itemTitle)
}

func (a *view) openNavContextMenuAt(slot string, pt ui.Point, itemID, itemTitle string) {
	a.app.DismissSidebarHoverCard()
	a.app.MainWindow().CloseTransientPopovers()
	a.app.SessionList.Shortcuts.ContextMenu = &state.SidebarShortcutMenuState{ItemID: itemID, ItemTitle: itemTitle, Slot: slot, Point: pt}
	a.app.Signals.Notify(kit.DomainOverlays)
}

func computeHorizontalDropFromEls(ids []string, els map[string]ui.Element, fallback map[string]ui.Rect, from int, pointerX float32) int {
	if len(ids) == 0 {
		return from
	}
	rects := make(map[string]ui.Rect, len(ids))
	for _, id := range ids {
		if el, ok := els[id]; ok && el.Valid() {
			if b := el.Bounds(); b.W > 0 {
				rects[id] = b
				continue
			}
		}
		if r, ok := fallback[id]; ok && r.W > 0 {
			rects[id] = r
		}
	}
	return kit.ComputeHorizontalDropTargetIndex(ids, rects, "", from, pointerX)
}

type navGestureSpec struct {
	Slot, ItemID, Title string
	Horizontal          bool
	CanDrag             func() bool
	Index               func() int
	IDs                 func() []string
	Host                func() ui.Element
	Charge              *ui.Signal[float32]
	OnRightClick        func(ui.Point)
	OnLongPress         func()
	OnReorder           func(ids []string, from, to int)
	ClampDropTo         func(ids []string, to int) int
	SuppressCheck       func() bool
}

// bindNavItemGesture 在 MyGo 1.0 OnPointer 事件流上统一仲裁三态手势：
// 依托 TopNavEls / ItemEls 活体元素 Bounds 计算排序落点并经 DragY 信号跟踪，零 Draw 缓存写入。
func (a *view) bindNavItemGesture(btn ui.Element, spec navGestureSpec) (consumeSuppressed func() bool) {
	c := ui.Current()
	st := &a.app.SessionList.Shortcuts
	dragPtr := func() *state.SidebarShortcutDragState {
		if spec.Horizontal {
			return &st.TopNavDrag
		}
		return &st.Drag
	}

	var (
		suppressClick, pressing bool
		startX, startY          float32
		cancelVis, cancelFire   func()
		frameLoop               *ui.FrameLoop
	)
	repaintHost := func() {
		if spec.Host != nil {
			if h := spec.Host(); h != (ui.Element{}) {
				h.Repaint()
			}
		}
	}
	stopLongPressTimers := func() {
		if cancelVis != nil {
			cancelVis()
			cancelVis = nil
		}
		if cancelFire != nil {
			cancelFire()
			cancelFire = nil
		}
		if frameLoop != nil {
			frameLoop.Stop()
			frameLoop = nil
		}
		if spec.Charge != nil && spec.Charge.Peek() != 0 {
			spec.Charge.Set(0)
			repaintHost()
		}
	}
	clearLongPressState := func() {
		stopLongPressTimers()
		if st.LongPressID == spec.ItemID && st.LongPressSlot == spec.Slot {
			st.LongPressID = ""
			st.LongPressSlot = ""
			st.LongPressSince = time.Time{}
			st.LongPressFired = false
		}
	}
	clearDragState := func(notify bool) {
		if sd := dragPtr(); sd.Active && sd.ItemID == spec.ItemID {
			wasStarted := sd.Started
			resetShortcutDrag(sd)
			if notify && wasStarted {
				a.app.Signals.Notify(kit.DomainOverlays)
			}
		}
	}
	isHoldingSame := func(since time.Time) bool {
		return pressing && st.LongPressID == spec.ItemID && st.LongPressSlot == spec.Slot && st.LongPressSince.Equal(since) && !st.LongPressFired
	}
	setCharge := func(elapsed time.Duration) {
		if spec.Charge == nil || elapsed < shortcutLongPressVisualAt {
			return
		}
		spec.Charge.Set(max(float32(0), min(float32(1), float32(elapsed-shortcutLongPressVisualAt)/float32(shortcutLongPressDuration-shortcutLongPressVisualAt))))
		repaintHost()
	}
	fireLongPress := func(since time.Time) {
		if !isHoldingSame(since) {
			return
		}
		stopLongPressTimers()
		st.LongPressFired, suppressClick = true, true
		resetShortcutDrag(dragPtr())
		if spec.OnLongPress != nil {
			spec.OnLongPress()
		}
	}

	btn.OnPointer(func(ev ui.PointerEvent) {
		if spec.SuppressCheck != nil && spec.SuppressCheck() {
			return
		}
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button == 1 {
				if spec.OnRightClick != nil {
					spec.OnRightClick(ev.Window)
				}
				return
			}
			if ev.Button != 0 {
				return
			}
			suppressClick, pressing = false, true
			startX, startY = ev.Window.X, ev.Window.Y
			since := c.Now()
			st.LongPressID = spec.ItemID
			st.LongPressSlot = spec.Slot
			st.LongPressSince = since
			st.LongPressFired = false
			stopLongPressTimers()
			cancelVis = c.After(shortcutLongPressVisualAt, func() {
				cancelVis = nil
				if !isHoldingSame(since) {
					return
				}
				if elapsed := c.Now().Sub(since); elapsed >= shortcutLongPressDuration {
					fireLongPress(since)
					return
				} else {
					setCharge(elapsed)
					cancelFire = c.After(shortcutLongPressDuration-elapsed, func() {
						cancelFire = nil
						fireLongPress(since)
					})
					frameLoop = ui.OnFrame(func(f ui.Frame) bool {
						if !isHoldingSame(since) {
							frameLoop = nil
							return false
						}
						if el := f.Now.Sub(since); el >= shortcutLongPressDuration {
							frameLoop = nil
							fireLongPress(since)
							return false
						} else {
							setCharge(el)
						}
						return true
					})
				}
			})

			if spec.CanDrag != nil && spec.CanDrag() {
				idx, ids := 0, []string(nil)
				if spec.Index != nil {
					idx = spec.Index()
				}
				if spec.IDs != nil {
					ids = spec.IDs()
				}
				sd := dragPtr()
				dragY := sidebarsess.EnsureDragY(&sd.DragY, ev.Window.Y)
				*sd = state.SidebarShortcutDragState{
					Active: true, ItemID: spec.ItemID, Title: spec.Title, From: idx, To: idx,
					StartX: ev.Window.X, StartY: ev.Window.Y, PointerX: ev.Window.X, PointerY: ev.Window.Y, IDs: ids, DragY: dragY,
				}
			}

		case ui.PointerMove:
			if !pressing {
				return
			}
			dx, dy := ev.Window.X-startX, ev.Window.Y-startY
			sd := dragPtr()
			if sd.Active && sd.ItemID == spec.ItemID {
				sd.DeltaX, sd.DeltaY, sd.PointerX, sd.PointerY = dx, dy, ev.Window.X, ev.Window.Y
				dragY := sidebarsess.EnsureDragY(&sd.DragY, ev.Window.Y)
				axisDelta := dy
				if spec.Horizontal {
					axisDelta = dx
				}
				if !sd.Started && float32(math.Abs(float64(axisDelta))) >= state.SidebarDragThreshold {
					sd.Started = true
					dragY.Set(ev.Window.Y)
					clearLongPressState()
					a.app.Signals.Notify(kit.DomainOverlays)
				}
				if sd.Started {
					dragY.Set(ev.Window.Y)
					var to int
					if spec.Horizontal {
						to = computeHorizontalDropFromEls(sd.IDs, st.TopNavEls, st.TopNavRects, sd.From, sd.PointerX)
					} else {
						to = sidebarsess.ComputeDropTargetFromEls(sd.IDs, st.ItemEls, st.ItemRects, "", sd.From, sd.PointerY)
					}
					if spec.ClampDropTo != nil {
						to = spec.ClampDropTo(sd.IDs, to)
					}
					if to != sd.To {
						sd.To = to
						a.app.Signals.Notify(kit.DomainOverlays)
					}
				}
				return
			}
			if math.Hypot(float64(dx), float64(dy)) >= float64(state.SidebarDragThreshold) {
				clearLongPressState()
			}

		case ui.PointerRelease:
			if !pressing {
				return
			}
			pressing = false
			if st.LongPressID == spec.ItemID && st.LongPressSlot == spec.Slot && st.LongPressFired {
				suppressClick = true
			}
			clearLongPressState()
			sd := dragPtr()
			if sd.Active && sd.ItemID == spec.ItemID {
				snap := *sd
				resetShortcutDrag(sd)
				if snap.Started {
					suppressClick = true
					if snap.From != snap.To && spec.OnReorder != nil {
						spec.OnReorder(snap.IDs, snap.From, snap.To)
					}
					a.app.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
				}
			}

		case ui.PointerCancel:
			pressing, suppressClick = false, false
			clearLongPressState()
			clearDragState(true)
		}
	})

	ui.OnCleanup(func() {
		pressing, suppressClick = false, false
		clearLongPressState()
		clearDragState(false)
	})

	return func() bool {
		if !suppressClick {
			return false
		}
		suppressClick = false
		return true
	}
}
