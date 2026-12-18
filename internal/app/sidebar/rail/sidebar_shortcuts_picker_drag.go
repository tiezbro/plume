// sidebar_shortcuts_picker_drag.go 管理「自定义侧栏导航」浮层内的原生指针拖拽排序、跨区拖入落点判定与顶层跟随幽灵浮卡。
package rail

import (
	"math"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	navZoneTop   = "top"
	navZoneList  = "list"
	navZoneAvail = "avail"
)

type pickerDragSnap struct {
	Started    bool
	ItemID     string
	Title      string
	Icon       *ui.SVG
	FromZone   string
	TargetZone string
	InsertIdx  int
	Allowed    bool
	NoOp       bool
}

type pickerDragController struct {
	view      *view
	active    *ui.Signal[pickerDragSnap]
	pos       *ui.Signal[ui.Point]
	topIDs    []string
	listIDs   []string
	byID      map[string]sidebarShortcutItem
	topEls    map[string]ui.Element
	listEls   map[string]ui.Element
	topZone   ui.Element
	listZone  ui.Element
	availZone ui.Element
}

func newPickerDragController(a *view) *pickerDragController {
	return &pickerDragController{
		view:    a,
		active:  ui.NewSignal(pickerDragSnap{}),
		pos:     ui.NewSignal(ui.Point{}),
		byID:    map[string]sidebarShortcutItem{},
		topEls:  map[string]ui.Element{},
		listEls: map[string]ui.Element{},
	}
}

func (d *pickerDragController) syncCatalog(topIDs, listIDs []string, catalog []sidebarShortcutItem) {
	d.topIDs = topIDs
	d.listIDs = listIDs
	clear(d.byID)
	for _, it := range catalog {
		d.byID[it.ID] = it
	}
	clear(d.topEls)
	clear(d.listEls)
}

func (d *pickerDragController) reset() {
	if d.active.Peek().Started {
		d.active.Set(pickerDragSnap{})
	}
}

func (d *pickerDragController) isDraggingItem(id string) bool {
	sn := d.active.Get()
	return sn.Started && sn.ItemID == id
}

func (d *pickerDragController) showDropLine(zone string, insertIdx int) bool {
	sn := d.active.Get()
	return sn.Started && sn.Allowed && !sn.NoOp && sn.TargetZone == zone && sn.InsertIdx == insertIdx
}

func (d *pickerDragController) isZoneDropHighlight(zone string) bool {
	sn := d.active.Get()
	return sn.Started && sn.Allowed && !sn.NoOp && sn.TargetZone == zone
}

func (d *pickerDragController) bindRowPointer(handle ui.Element, zone string, it sidebarShortcutItem) {
	if it.Locked {
		return
	}
	var (
		pressing       bool
		startX, startY float32
		started        bool
	)
	finish := func(commit bool) {
		if !pressing && !started {
			return
		}
		wasStarted := started
		pressing, started = false, false
		if !wasStarted {
			return
		}
		sn := d.active.Peek()
		d.active.Set(pickerDragSnap{})
		if commit && sn.Started && sn.ItemID == it.ID && sn.Allowed && !sn.NoOp {
			d.commitDrop(sn)
		}
	}

	handle.OnPointer(func(ev ui.PointerEvent) {
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button != 0 {
				return
			}
			pressing, started = true, false
			startX, startY = ev.Window.X, ev.Window.Y
			if zone == navZoneTop {
				if el, ok := d.topEls[it.ID]; ok && el.Valid() {
					el.Focus()
				}
			} else if zone == navZoneList {
				if el, ok := d.listEls[it.ID]; ok && el.Valid() {
					el.Focus()
				}
			}
		case ui.PointerMove:
			if !pressing {
				return
			}
			if !started {
				if float32(math.Hypot(float64(ev.Window.X-startX), float64(ev.Window.Y-startY))) < state.SidebarDragThreshold {
					return
				}
				started = true
			}
			d.pos.Set(ev.Window)
			sn := d.computeTarget(it, zone, ev.Window)
			if sn != d.active.Peek() {
				d.active.Set(sn)
			}
		case ui.PointerRelease:
			finish(true)
		case ui.PointerCancel:
			finish(false)
		}
	})
	ui.OnCleanup(func() {
		if started {
			finish(false)
		}
	})
}

func (d *pickerDragController) computeTarget(it sidebarShortcutItem, fromZone string, pt ui.Point) pickerDragSnap {
	sn := pickerDragSnap{
		Started:  true,
		ItemID:   it.ID,
		Title:    it.Title,
		Icon:     it.Icon,
		FromZone: fromZone,
	}
	targetZone := d.hitZone(pt)
	sn.TargetZone = targetZone
	switch targetZone {
	case navZoneTop:
		sn.Allowed = it.NavPlacement.AllowsSlot(state.RailNavSlotTopBar)
		if !sn.Allowed {
			return sn
		}
		idx := d.computeInsertIndex(d.topIDs, d.topEls, pt.Y)
		if len(d.topIDs) > 0 && d.topIDs[0] == state.SidebarTopNavHome && idx < 1 {
			idx = 1
		}
		sn.InsertIdx = idx
		if fromZone == navZoneTop {
			if fromIdx := slices.Index(d.topIDs, it.ID); fromIdx >= 0 && (idx == fromIdx || idx == fromIdx+1) {
				sn.NoOp = true
			}
		}
	case navZoneList:
		sn.Allowed = it.NavPlacement.AllowsSlot(state.RailNavSlotShortcutList)
		if !sn.Allowed {
			return sn
		}
		idx := d.computeInsertIndex(d.listIDs, d.listEls, pt.Y)
		sn.InsertIdx = idx
		if fromZone == navZoneList {
			if fromIdx := slices.Index(d.listIDs, it.ID); fromIdx >= 0 && (idx == fromIdx || idx == fromIdx+1) {
				sn.NoOp = true
			}
		}
	case navZoneAvail:
		if fromZone == navZoneAvail {
			sn.Allowed = true
			sn.NoOp = true
		} else {
			sn.Allowed = !it.Locked
		}
	}
	return sn
}

func (d *pickerDragController) hitZone(pt ui.Point) string {
	const pad float32 = 6
	type zoneBound struct {
		name string
		b    ui.Rect
		ok   bool
	}
	readBound := func(name string, el ui.Element) zoneBound {
		if el.Valid() {
			if b := el.Bounds(); b.H > 0 {
				return zoneBound{name: name, b: b, ok: true}
			}
		}
		return zoneBound{name: name}
	}
	zones := []zoneBound{
		readBound(navZoneTop, d.topZone),
		readBound(navZoneList, d.listZone),
		readBound(navZoneAvail, d.availZone),
	}
	for _, z := range zones {
		if z.ok && pt.Y >= z.b.Y-pad && pt.Y <= z.b.Y+z.b.H+pad {
			return z.name
		}
	}
	// 指针滑出上下边界时归入最近的有效分区，防止拖拽至首尾边缘时插槽线突然消失。
	bestName := ""
	bestDist := float32(math.MaxFloat32)
	for _, z := range zones {
		if !z.ok {
			continue
		}
		var dist float32
		if pt.Y < z.b.Y {
			dist = z.b.Y - pt.Y
		} else {
			dist = pt.Y - (z.b.Y + z.b.H)
		}
		if dist < bestDist {
			bestDist = dist
			bestName = z.name
		}
	}
	return bestName
}

func (d *pickerDragController) computeInsertIndex(ids []string, els map[string]ui.Element, py float32) int {
	if len(ids) == 0 {
		return 0
	}
	idx := 0
	for _, id := range ids {
		el, ok := els[id]
		if !ok || !el.Valid() {
			idx++
			continue
		}
		b := el.Bounds()
		if b.H <= 0 {
			idx++
			continue
		}
		if py < b.Y+b.H/2 {
			return idx
		}
		idx++
	}
	return len(ids)
}

func (d *pickerDragController) commitDrop(sn pickerDragSnap) {
	a := d.view
	changed := false
	switch sn.TargetZone {
	case navZoneTop:
		// 因为跨区迁出若直接触发 prefs 从 nil 固化，可能丢失经 DefaultNavSlot 自动落位的插件，
		// 所以先用当前完整可见列表固化源分区，再执行目标分区按位插入与全局互斥。
		if sn.FromZone == navZoneList && a.app.Prefs.SidebarShortcuts == nil {
			a.app.Prefs.SetSidebarShortcuts(d.listIDs)
		}
		changed = a.app.Prefs.PlaceSidebarTopNavAt(d.topIDs, sn.ItemID, sn.InsertIdx)
	case navZoneList:
		if sn.FromZone == navZoneTop && a.app.Prefs.SidebarTopNav == nil {
			a.app.Prefs.SetSidebarTopNav(d.topIDs)
		}
		changed = a.app.Prefs.PlaceSidebarShortcutAt(d.listIDs, sn.ItemID, sn.InsertIdx)
	case navZoneAvail:
		if sn.FromZone == navZoneTop || sn.FromZone == navZoneList {
			a.removeNavItemFromSlot(sn.ItemID, sn.FromZone == navZoneTop)
			return
		}
	}
	if changed {
		a.app.SavePreferences()
		a.app.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
	}
}

// buildGhostOverlay 渲染拖拽期间跟随指针移动的顶层幽灵浮卡（完全透传指针事件，不遮挡下方落点判定）。
func (d *pickerDragController) buildGhostOverlay(r ui.Reader[theme.Palette]) {
	winSize := ui.Current().Size()
	ui.Show(func() bool { return d.active.Get().Started }, func() {
		ui.Overlay(func() {
			readPos := func() (float32, float32) {
				pt := d.pos.Get()
				ws := winSize.Get()
				x, y := pt.X+12, pt.Y-14
				if ws.Width > 0 {
					x = min(max(float32(8), x), max(float32(8), ws.Width-228))
				}
				if ws.Height > 0 {
					y = min(max(float32(8), y), max(float32(8), ws.Height-40))
				}
				return x, y
			}
			pill := ui.Row().Key("nav-cust-drag-ghost").Style(
				s.Position(s.Absolute),
				s.Left(func() s.Length {
					x, _ := readPos()
					return s.Px(x)
				}),
				s.Top(func() s.Length {
					_, y := readPos()
					return s.Px(y)
				}),
				s.MaxWidth(220), s.Height(30), s.Padding(0, 10, 0, 8), s.Gap(6), s.Align(s.Center), s.BorderWidth(1),
				s.Opacity(func() float32 {
					if !d.active.Get().Allowed {
						return 0.65
					}
					return 0.96
				}),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					border := cur.LineFloat
					if sn := d.active.Get(); !sn.Allowed {
						border = cur.Danger.Alpha(0.55)
					} else if !sn.NoOp {
						border = cur.Accent.Alpha(0.45)
					}
					return s.Of(s.Radius(cur.RBtn), s.Background(cur.Float), s.BorderColor(border))
				}),
			// 因为 Overlay 幽灵浮卡在拖拽帧频更新，使用 HitTest 返回 false 彻底透传输入且避免 IgnoreInput 同步触发 rehover。
			).HitTest(func(_, _ float32, _ ui.Rect) bool { return false })
			kit.ApplyPopoverShadow(pill)
			pill.Children(func() {
				sn := d.active.Peek()
				ui.Icon(icons.GripVertical).Style(
					s.Width(11), s.Height(11), s.NoShrink(true),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				)
				if sn.Icon != nil {
					ui.Icon(sn.Icon).Style(
						s.Width(14), s.Height(14), s.NoShrink(true),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
					)
				}
				ui.Text(func() string { return d.active.Get().Title }).Style(
					s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				)
			})
		})
	})
}

func (d *pickerDragController) buildDropZoneHint(key, zone, text string, r ui.Reader[theme.Palette]) {
	box := ui.Box().Key(key).Style(
		s.Width(s.Fill), s.Padding(theme.Space6, theme.Space8), s.Radius(theme.Space6), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			if d.isZoneDropHighlight(zone) {
				return s.Of(
					s.Background(cur.Accent.Alpha(theme.Lerp(0.08, 0.14, cur.DarkMix))),
					s.BorderColor(cur.Accent.Alpha(0.45)),
				)
			}
			return s.Of(s.Background(s.Transparent), s.BorderColor(s.Transparent))
		}),
	)
	box.Children(func() {
		ui.Text(text).Style(
			s.FontSize(theme.FontCaption),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
				if d.isZoneDropHighlight(zone) {
					return cur.Accent
				}
				return cur.InkFaint
			})),
		)
	})
}

func (a *view) buildNavUnpinDropTarget(drag *pickerDragController, r ui.Reader[theme.Palette], m locales.Messages) {
	ui.Show(func() bool {
		sn := drag.active.Get()
		return sn.Started && (sn.FromZone == navZoneTop || sn.FromZone == navZoneList)
	}, func() {
		overlay.MenuSeparator()
		ui.Column().Key("nav-cust-unpin-drop").Ref(&drag.availZone).Style(s.Width(s.Fill), s.Padding(theme.Space2, 0)).Children(func() {
			drag.buildDropZoneHint("nav-cust-unpin-hint", navZoneAvail, m.SidebarNavDropUnpin(), r)
		})
	})
}
