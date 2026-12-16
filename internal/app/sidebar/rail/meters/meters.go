// Package meters 渲染顶栏右上角与兼容竖条活动栏的插件原生环形配额指示器（rail_meter 轻槽位）、溢出聚合与悬停详情浮层。
package meters

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/theme"
)

// Host 定义环形配额指示器与悬停浮层所需的最小跨大域回调。
type Host struct {
	HasModalBackdropOpen func() bool
	IsBlocked            func() bool
	ClosePopovers        func()
	OpenPluginSettings   func(pluginID string)
	RailMeters           func() []stateplugins.RailMeterItem

	openCancel  func()
	closeCancel func()
}

func (h *Host) cancelOpen() {
	if h != nil && h.openCancel != nil {
		h.openCancel()
		h.openCancel = nil
	}
}

func (h *Host) cancelClose() {
	if h != nil && h.closeCancel != nil {
		h.closeCancel()
		h.closeCancel = nil
	}
}

func (h *Host) cancelTimers() {
	h.cancelOpen()
	h.cancelClose()
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

type view struct {
	meter         *kit.RailMeterPopoverState
	signals       *kit.UISignals
	host          *Host
	items         func() []stateplugins.RailMeterItem
	blocked       func() bool
	closePopovers func()
}

func newView(meter *kit.RailMeterPopoverState, signals *kit.UISignals, host *Host) *view {
	host = host.orEmpty()
	if meter == nil {
		meter = &kit.RailMeterPopoverState{}
	}
	if signals == nil {
		signals = &kit.UISignals{}
	}
	return &view{
		meter:   meter,
		signals: signals,
		host:    host,
		closePopovers: func() {
			if host.ClosePopovers != nil {
				host.ClosePopovers()
			}
		},
		items: func() []stateplugins.RailMeterItem {
			if host.RailMeters == nil {
				return nil
			}
			return host.RailMeters()
		},
		blocked: func() bool {
			if host.HasModalBackdropOpen != nil && host.HasModalBackdropOpen() {
				return true
			}
			return host.IsBlocked != nil && host.IsBlocked()
		},
	}
}

func (a *view) openSettings(meterID, pluginID string) {
	a.closePopovers()
	a.meter.Suppressed = meterID
	a.signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
	if a.host.OpenPluginSettings != nil && pluginID != "" {
		a.host.OpenPluginSettings(pluginID)
	}
}

const (
	railMeterMaxVisible        = 4
	railMeterPopoverOpenDelay  = 120 * time.Millisecond
	railMeterPopoverCloseDelay = 200 * time.Millisecond
	// OverflowID 是顶栏省略 `···` 按钮在 RailMeterPopoverState 中的固定标识。
	OverflowID         = "__rail_meter_overflow__"
	topMeterSlotSize   = float32(26)
	topMeterSlotGap    = float32(2)
	topMeterSepReserve = float32(13) // 左侧间距 6 + 1px 淡竖线 + 右侧间距 6
)

// BuildRailMeters 在兼容竖条活动栏底部垂直渲染插件环形配额指示器。
func BuildRailMeters(meter *kit.RailMeterPopoverState, signals *kit.UISignals, h *Host) {
	newView(meter, signals, h).buildRailMeters()
}

// TopRightReservedWidth 返回顶栏右上角用量环组（含可选分隔线）需要额外预留的横向宽度。
func TopRightReservedWidth(meter *kit.RailMeterPopoverState, signals *kit.UISignals, h *Host, winW float32, withSeparator bool) float32 {
	return newView(meter, signals, h).topRightMetersReservedWidth(winW, withSeparator)
}

// BuildTopRight 在 macOS 浮动顶栏右上角（右侧面板切换钮左侧）渲染紧凑用量环组与溢出 `···` 按钮。
func BuildTopRight(meter *kit.RailMeterPopoverState, signals *kit.UISignals, h *Host, topBarH, right, winW float32, withSeparator bool) {
	newView(meter, signals, h).buildTopRightMeters(topBarH, right, winW, withSeparator)
}

// BuildTopRightInline 在 Windows/Linux 顶带右侧内联渲染紧凑用量环组。
func BuildTopRightInline(meter *kit.RailMeterPopoverState, signals *kit.UISignals, h *Host, winW float32, withSeparator bool) {
	newView(meter, signals, h).buildTopRightMetersInline(winW, withSeparator)
}

// BuildPopover 渲染环形配额指示器的悬停详情浮层（顶栏模式向下右对齐，兼容竖条模式向右弹出）。
func BuildPopover(meter *kit.RailMeterPopoverState, signals *kit.UISignals, h *Host) {
	newView(meter, signals, h).buildRailMeterPopover()
}

func (a *view) resetRailMeterState() {
	rm := a.meter
	rm.HoveredID = ""
	rm.ShownID = ""
	rm.HoverSince = time.Time{}
	rm.LeaveSince = time.Time{}
	rm.VisibleCount = 0
}

func (a *view) visibleRailMeters() []stateplugins.RailMeterItem {
	items := a.items()
	if len(items) > railMeterMaxVisible {
		return items[:railMeterMaxVisible]
	}
	return items
}

func meterItemsSnapshotSig(items []stateplugins.RailMeterItem, visibleCount int, hasOverflow, withSep bool) string {
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d:%v:%v|", visibleCount, hasOverflow, withSep)
	for _, it := range items {
		fmt.Fprintf(&b, "%s/%s/%s/%v/%s/%s/%s|", it.ID, it.Title, it.IconName, it.Disabled, it.NoticeTone, it.Notice, it.Badge)
		for _, r := range it.Rings {
			fmt.Fprintf(&b, "%.1f,", r.RemainingPercent)
		}
		b.WriteByte(';')
	}
	return b.String()
}

func (a *view) buildRailMeters() {
	r := theme.Reader()
	snapMemo := ui.NewMemo(func() string {
		_ = a.signals.Watch(kit.DomainPlugins)
		items := a.visibleRailMeters()
		return meterItemsSnapshotSig(items, len(items), false, false)
	})
	ui.DynamicOn(snapMemo.Get, func(sig string) {
		items := a.visibleRailMeters()
		if sig == "" || len(items) == 0 {
			a.resetRailMeterState()
			return
		}
		rm := a.meter
		rm.TopRight = false
		rm.VisibleCount = len(items)
		if rm.Handles == nil {
			rm.Handles = make(map[string]ui.Element, len(items))
		}
		ui.Column().Key("rail-meters").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {
			for _, item := range items {
				it := item
				rm.Handles[it.ID] = a.buildRailMeterButton(r, it, false)
			}
			ui.Box().Key("rail-meters-sep").Style(
				s.Width(22), s.Height(1), s.Margin(2, 0),
				s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
			)
		})
	})
}

// computeTopRightMeterLayout 按会话窗（或顶栏）可用宽度计算直接露出的用量环数量与是否折叠出 `···` 溢出按钮。
func computeTopRightMeterLayout(total int, stageW float32) (visibleCount int, hasOverflow bool) {
	if total <= 0 {
		return 0, false
	}
	maxSlots := 2
	switch {
	case stageW > 0 && stageW < 420:
		maxSlots = 1
	case stageW >= 760:
		maxSlots = 3
	}
	if maxSlots > railMeterMaxVisible {
		maxSlots = railMeterMaxVisible
	}
	if total <= maxSlots {
		return total, false
	}
	if maxSlots == 1 {
		return 0, true
	}
	return maxSlots - 1, true
}

// topRightMetersReservedWidth 返回顶栏右上角用量环组（含右侧分隔线）在主顶栏右侧需额外预留的横向宽度；无可见项时为 0。
func (a *view) topRightMetersReservedWidth(winW float32, withSeparator bool) float32 {
	items := a.visibleRailMeters()
	if len(items) == 0 {
		return 0
	}
	visibleCount, hasOverflow := computeTopRightMeterLayout(len(items), winW)
	slots := visibleCount
	if hasOverflow {
		slots++
	}
	if slots <= 0 {
		return 0
	}
	w := float32(slots)*topMeterSlotSize + float32(slots-1)*topMeterSlotGap
	if withSeparator {
		w += topMeterSepReserve
	} else {
		w += 6
	}
	return w
}

// buildTopRightMeters 在 macOS 浮动顶栏右上角（右侧面板切换钮左侧）绝对定位渲染紧凑用量环组与可选 1px 淡竖分隔线。
func (a *view) buildTopRightMeters(topBarH, right, winW float32, withSeparator bool) {
	r := theme.Reader()
	snapMemo := ui.NewMemo(func() string {
		_ = a.signals.Watch(kit.DomainPlugins)
		items := a.visibleRailMeters()
		vis, ovf := computeTopRightMeterLayout(len(items), winW)
		return meterItemsSnapshotSig(items, vis, ovf, withSeparator)
	})
	ui.DynamicOn(snapMemo.Get, func(sig string) {
		items := a.visibleRailMeters()
		if sig == "" || len(items) == 0 {
			a.resetRailMeterState()
			return
		}
		ui.Row().Key("top-right-meters-wrap").Style(
			s.Position(s.Absolute), s.Top((topBarH-topMeterSlotSize)/2), s.Right(right),
			s.Height(topMeterSlotSize), s.ZIndex(30), s.Align(s.Center),
		).Children(func() {
			a.buildTopRightMetersContent(r, "top-", items, winW, withSeparator)
		})
	})
}

// buildTopRightMetersInline 在 Windows/Linux 顶带右侧内联渲染紧凑用量环组。
func (a *view) buildTopRightMetersInline(winW float32, withSeparator bool) {
	r := theme.Reader()
	snapMemo := ui.NewMemo(func() string {
		_ = a.signals.Watch(kit.DomainPlugins)
		items := a.visibleRailMeters()
		vis, ovf := computeTopRightMeterLayout(len(items), winW)
		return meterItemsSnapshotSig(items, vis, ovf, withSeparator)
	})
	ui.DynamicOn(snapMemo.Get, func(sig string) {
		items := a.visibleRailMeters()
		if sig == "" || len(items) == 0 {
			a.resetRailMeterState()
			return
		}
		a.buildTopRightMetersContent(r, "hdr-", items, winW, withSeparator)
	})
}

func (a *view) buildTopRightMetersContent(r ui.Reader[theme.Palette], keyPrefix string, items []stateplugins.RailMeterItem, winW float32, withSeparator bool) {
	rm := a.meter
	visibleCount, hasOverflow := computeTopRightMeterLayout(len(items), winW)
	rm.TopRight = true
	rm.VisibleCount = visibleCount
	if rm.Handles == nil {
		rm.Handles = make(map[string]ui.Element, len(items)+1)
	}

	ui.Row().Key(keyPrefix+"top-right-meters").Style(
		s.NoShrink(true), s.Align(s.Center), s.Gap(topMeterSlotGap),
	).Children(func() {
		for _, item := range items[:visibleCount] {
			it := item
			rm.Handles[it.ID] = a.buildRailMeterButton(r, it, true)
		}
		if hasOverflow {
			hidden := items[visibleCount:]
			rm.Handles[OverflowID] = a.buildTopRightMeterOverflowButton(r, keyPrefix, hidden)
		}
		if withSeparator {
			ui.Box().Key(keyPrefix+"top-meters-sep").Style(
				s.Width(1), s.Height(14), s.Margin(0, 4, 0, 6), s.NoShrink(true),
				s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
			)
		}
	})
}

func (a *view) buildRailMeterButton(r ui.Reader[theme.Palette], item stateplugins.RailMeterItem, compact bool) ui.Element {
	dual := !item.Disabled && len(item.Rings) >= 2
	size, radius := float32(36), float32(18)
	iconSize := float32(14)
	if dual {
		iconSize = 12
	}
	if compact {
		size, radius = topMeterSlotSize, topMeterSlotSize/2
		iconSize = 10
		if dual {
			iconSize = 8.5
		}
	}

	// 指标详情浮层锚点禁用按压缩放，避免弹层随按钮回弹偏移。
	btn := primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:          "rail-meter-" + item.ID,
		Label:        func() string { return item.Title },
		Tone:         primitive.ToneGhost,
		CustomRadius: radius,
		Width:        size,
		Height:       size,
		Justify:      s.Center,
		Align:        s.Center,
		Active: func() bool {
			_ = a.signals.Watch(kit.DomainOverlays)
			return a.meter.ShownID == item.ID
		},
		OnHover: func(in bool) {
			if in {
				a.enterRailMeterHover(item.ID)
				return
			}
			a.leaveRailMeterHover(item.ID)
		},
		OnClick: func() {
			a.openSettings(item.ID, item.PluginID)
		},
		Children: func(_ primitive.InteractiveState) {
			svg, mono := resolveRailMeterVisualIcon(item.IconName, item.Icon)
			attrs := []s.Attr{s.Width(iconSize), s.Height(iconSize), s.NoShrink(true)}
			if mono {
				attrs = append(attrs, s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })))
			}
			if item.Disabled {
				attrs = append(attrs, s.Opacity(0.45))
			}
			ui.Image(svg).Fit(ui.Contain).Style(attrs...)
		},
	})
	btn.OnPress(func(down bool) {
		if down {
			a.leaveRailMeterHover(item.ID)
		}
	})

	btn.Draw(func(painter *ui.Painter, rect ui.Rect) {
		cur := r.Peek()
		trackCol := cur.Ink.Alpha(theme.Lerp(0.12, 0.16, cur.DarkMix))
		drawMeterRingGlyph(painter, rect, item, trackCol, cur, compact)
	})
	theme.RepaintOn(btn, r)
	return btn
}

func drawMeterRingGlyph(painter *ui.Painter, r ui.Rect, item stateplugins.RailMeterItem, trackCol s.Color, p theme.Palette, compact bool) {
	cx, cy := r.X+r.W/2, r.Y+r.H/2
	if compact {
		if item.Disabled || len(item.Rings) == 0 {
			painter.StrokePath(meterCircleFromTop(cx, cy, 8.6), 1.75, trackCol)
			return
		}
		if len(item.Rings) == 1 {
			drawMeterArc(painter, cx, cy, 8.8, 1.85, trackCol, item.Rings[0].RemainingPercent, p)
			return
		}
		drawMeterArc(painter, cx, cy, 10.0, 1.75, trackCol, item.Rings[0].RemainingPercent, p)
		drawMeterArc(painter, cx, cy, 7.1, 1.65, trackCol, item.Rings[1].RemainingPercent, p)
		return
	}
	if item.Disabled || len(item.Rings) == 0 {
		painter.StrokePath(meterCircleFromTop(cx, cy, 12.875), 2.25, trackCol)
		return
	}
	if len(item.Rings) == 1 {
		drawMeterArc(painter, cx, cy, 12.75, 2.5, trackCol, item.Rings[0].RemainingPercent, p)
		return
	}
	drawMeterArc(painter, cx, cy, 15.875, 2.25, trackCol, item.Rings[0].RemainingPercent, p)
	drawMeterArc(painter, cx, cy, 11.375, 2.25, trackCol, item.Rings[1].RemainingPercent, p)
}
