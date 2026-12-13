// popover.go 渲染插件状态槽位（rail_meter）的通用悬停浮层外壳（120ms 移入延迟、200ms 跨隙保活）；
// 浮层主体优先交由插件声明式渲染器（RenderPopover）绘制，无自定义渲染器时回退到中性指标摘要。
package meters

import (
	"fmt"
	"math"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) enterRailMeterHover(id string) {
	rm := a.meter
	rm.HoveredID = id
	if rm.Suppressed != "" && rm.Suppressed != id {
		rm.Suppressed = ""
	}
	if a.blocked() || id == rm.Suppressed {
		rm.HoverSince = time.Time{}
		return
	}
	a.host.cancelClose()
	if rm.ShownID != "" {
		rm.LeaveSince = time.Time{}
		if rm.ShownID != id {
			rm.ShownID = id
			a.signals.Notify(kit.DomainOverlays)
		}
		return
	}
	c := ui.Current()
	now := c.Now()
	rm.HoverSince = now
	expectedID, expectedSince := id, now
	a.host.cancelOpen()
	a.host.openCancel = c.After(railMeterPopoverOpenDelay, func() {
		a.host.openCancel = nil
		cur := a.meter
		if cur.HoveredID != expectedID || !cur.HoverSince.Equal(expectedSince) || cur.Suppressed == expectedID {
			return
		}
		if a.blocked() {
			cur.HoverSince = time.Time{}
			return
		}
		a.closePopovers()
		cur.ShownID = expectedID
		cur.LeaveSince = time.Time{}
		a.signals.Notify(kit.DomainOverlays)
	})
}

func (a *view) leaveRailMeterHover(id string) {
	rm := a.meter
	if rm.HoveredID == id {
		a.host.cancelOpen()
		rm.HoveredID = ""
		rm.HoverSince = time.Time{}
	}
	if rm.Suppressed == id {
		rm.Suppressed = ""
	}
	if rm.ShownID != "" {
		a.scheduleRailMeterClose()
	}
}

func (a *view) scheduleRailMeterClose() {
	rm := a.meter
	if rm.ShownID == "" || rm.HoveredID != "" {
		return
	}
	c := ui.Current()
	now := c.Now()
	rm.LeaveSince = now
	expectedSince := now
	a.host.cancelClose()
	a.host.closeCancel = c.After(railMeterPopoverCloseDelay, func() {
		a.host.closeCancel = nil
		cur := a.meter
		if cur.HoveredID != "" || cur.LeaveSince.IsZero() || !cur.LeaveSince.Equal(expectedSince) {
			return
		}
		cur.ShownID = ""
		cur.LeaveSince = time.Time{}
		a.signals.Notify(kit.DomainOverlays)
	})
}

func (a *view) buildRailMeterPopover() {
	r := theme.Reader()
	ui.OnCleanup(a.host.cancelTimers)
	overlay.PopoverHostKeyed(func() string {
		_ = a.signals.Watch(kit.DomainOverlays)
		ver := a.signals.Watch(kit.DomainPlugins)
		rm := a.meter
		if a.blocked() || rm.ShownID == "" {
			return ""
		}
		return fmt.Sprintf("%s#%d", rm.ShownID, ver)
	}, overlay.PopoverHostOptions{}, func(activeKey string) {
		shownID, _, _ := strings.Cut(activeKey, "#")
		if shownID == "" {
			return
		}
		rm := a.meter
		items := a.visibleRailMeters()
		if len(items) == 0 {
			return
		}
		placement, align := overlay.PlacementRight, overlay.AlignEnd
		if rm.TopRight {
			placement, align = overlay.PlacementBottom, overlay.AlignEnd
		}
		if shownID == OverflowID {
			a.buildRailMeterOverflowPopover(r, items, placement, align)
			return
		}

		var active state.RailMeterItem
		found := false
		for _, it := range items {
			if it.ID == shownID {
				active, found = it, true
				break
			}
		}
		if !found {
			return
		}
		handle := rm.Handles[active.ID]
		if !handle.Valid() {
			return
		}
		dismiss := func() {
			if rm.HoveredID == active.ID {
				rm.Suppressed = active.ID
			}
			rm.ShownID = ""
			rm.HoverSince, rm.LeaveSince = time.Time{}, time.Time{}
			a.signals.Notify(kit.DomainOverlays)
		}

		overlay.Popover(overlay.PopoverSpec{
			Key:       "rail-meter-popover-" + active.ID,
			Anchor:    handle,
			Placement: placement,
			Align:     align,
			Width:     280,
			MaxHeight: 420,
			Surface:   overlay.SurfacePanel,
			NoScroll:  true,
			Role:      ui.RoleDialog,
			Label:     func() string { return active.Title },
			OnClose:   dismiss,
			OnCard: func(card ui.Element) {
				card.OnHover(func(in bool) {
					if in {
						a.host.cancelClose()
						rm.LeaveSince = time.Time{}
						return
					}
					a.scheduleRailMeterClose()
				})
			},
			Header: func() { a.buildRailMeterPopoverHeader(r, active) },
			Body:   func(_ ui.Element) { buildRailMeterPopoverBody(r, active) },
		})
	})
}

func (a *view) buildRailMeterPopoverHeader(r ui.Reader[theme.Palette], item state.RailMeterItem) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	ui.Row().Key("rail-meter-pop-hdr").Style(
		s.Width(s.Fill), s.Padding(10, 10, 8, 12), s.Align(s.Center), s.Gap(6),
	).Children(func() {
		svg, mono := resolveRailMeterVisualIcon(item.IconName, item.Icon)
		if svg != nil {
			attrs := []s.Attr{s.Width(14), s.Height(14), s.NoShrink(true)}
			if mono {
				attrs = append(attrs, s.TextColor(ink))
			}
			ui.Image(svg).Fit(ui.Contain).Style(attrs...)
		}
		ui.Text(item.Title).Style(
			s.FontSize(theme.FontControl), s.FontWeight(theme.WeightSemibold),
			s.TextColor(ink), s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
		)
		if sub := strings.TrimSpace(item.Subtitle); sub != "" {
			ui.Box().Style(
				s.Padding(2, 6), s.BorderWidth(1), s.NoShrink(true),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RSM), s.Background(cur.Sidebar), s.BorderColor(cur.LineSoft))
				}),
			).Children(func() {
				ui.Text(sub).Style(s.FontSize(theme.FontMicro), s.TextColor(inkMuted), s.SingleLine(true))
			})
		}
		ui.Spacer()
		if item.RenderPopover == nil && item.OnRefresh != nil {
			a.buildRailMeterHeaderIconBtn(r, "rail-meter-refresh-"+item.ID, locales.RailMeterRefresh, icons.RefreshCw, item.OnRefresh)
		}
		if a.host.OpenPluginSettings != nil && item.PluginID != "" {
			a.buildRailMeterHeaderIconBtn(r, "rail-meter-settings-"+item.ID, locales.RailMeterOpenSettings, icons.Settings, func() {
				a.openSettings(item.ID, item.PluginID)
			})
		}
	})
}

func (a *view) buildRailMeterHeaderIconBtn(r ui.Reader[theme.Palette], key string, label func() string, icon *ui.SVG, onClick func()) {
	btn := ui.ButtonBase().Key(key).Style(
		s.Width(24), s.Height(24), s.Justify(s.Center), s.Align(s.Center), s.Cursor(theme.ControlCursor()),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Radius(cur.RSM), s.Background(s.Transparent), s.TextColor(cur.InkMuted),
				s.Hover(s.Background(cur.CardHover), s.TextColor(cur.Ink)),
				s.Pressed(s.Background(cur.Elevated), s.TextColor(cur.Ink)),
				theme.HoverAttr(cur.Animating),
			)
		}),
	).Label(label)
	theme.ApplyPressMotion(btn)
	btn.Children(func() { ui.Icon(icon).Style(s.Width(12), s.Height(12)) })
	btn.OnClick(onClick)
}

func buildRailMeterPopoverBody(r ui.Reader[theme.Palette], item state.RailMeterItem) {
	if item.RenderPopover != nil {
		item.RenderPopover()
		return
	}
	ui.Column().Key("rail-meter-pop-body").Style(
		s.Width(s.Fill), s.Padding(8, 12, 10, 12), s.Gap(10),
	).Children(func() {
		for i, ring := range item.Rings {
			buildRailMeterRingRow(r, fmt.Sprintf("%s-%d", item.ID, i), ring)
		}
		if item.Notice != "" {
			buildRailMeterNotice(r, item.Notice, item.NoticeTone)
		}
		if len(item.Details) > 0 {
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })))
			ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
				for _, kv := range item.Details {
					buildRailMeterKVRow(r, kv)
				}
			})
		}
	})
}

func buildRailMeterRingRow(r ui.Reader[theme.Palette], key string, ring state.RailMeterRing) {
	pct := int(math.Round(math.Min(100, math.Max(0, ring.RemainingPercent))))
	ratio := float32(math.Min(1, math.Max(0, ring.RemainingPercent/100)))
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	colFn := theme.ColorOf(r, func(cur theme.Palette) s.Color { return railMeterColor(ring.RemainingPercent, cur) })
	trackFn := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink.Alpha(theme.Lerp(0.10, 0.15, cur.DarkMix)) })

	ui.Column().Key("rail-meter-ring-"+key).Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
			rawLbl := strings.TrimSpace(ring.Label)
			ui.Text(func() string {
				if rawLbl != "" {
					return rawLbl
				}
				return locales.RailMeterMetricFallback()
			}).Style(
				s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium),
				s.TextColor(ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
			)
			ui.Text(fmt.Sprintf("%d%%", pct)).Style(
				s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightSemibold),
				s.FontFeatures("tnum"), s.TextColor(colFn), s.SingleLine(true), s.NoShrink(true),
			)
		})
		bar := ui.Box().Key("rail-meter-bar-"+key).Style(
			s.Width(s.Fill), s.Height(5), s.Radius(2.5), s.Background(trackFn), s.Overflow(s.Clip),
		)
		bar.Draw(func(painter *ui.Painter, rect ui.Rect) {
			if ratio <= 0 || rect.W <= 0 {
				return
			}
			fillW := max(float32(3), rect.W*ratio)
			painter.Fill(ui.Rect{X: rect.X, Y: rect.Y, W: min(rect.W, fillW), H: rect.H}, railMeterColor(ring.RemainingPercent, r.Peek()), 2.5)
		})
		theme.RepaintOn(bar, r)
		if reset := strings.TrimSpace(ring.ResetText); reset != "" {
			ui.Text(reset).Style(s.FontSize(theme.FontMicro), s.TextColor(inkMuted), s.SingleLine(true))
		}
	})
}

func buildRailMeterNotice(r ui.Reader[theme.Palette], text, tone string) {
	ui.Box().Style(
		s.Width(s.Fill), s.Padding(6, 8), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			accent := cur.InkMuted
			switch tone {
			case "danger":
				accent = cur.Danger
			case "warning":
				accent = cur.Warning
			case "info":
				accent = cur.Accent
			case "success":
				accent = cur.Ok
			}
			return s.Of(s.Radius(cur.RSM), s.Background(accent.Alpha(0.12)), s.BorderColor(accent.Alpha(0.32)))
		}),
	).Children(func() {
		ui.Text(text).Style(s.FontSize(theme.FontMicro), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })))
	})
}

func buildRailMeterKVRow(r ui.Reader[theme.Palette], kv state.RailMeterKV) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
		if kv.Key != "" {
			ui.Text(kv.Key).Style(s.FontSize(theme.FontMicro), s.TextColor(inkMuted), s.SingleLine(true), s.NoShrink(true))
			ui.Spacer()
		}
		ui.Text(kv.Value).Style(s.FontSize(theme.FontMicro), s.TextColor(ink), s.SingleLine(true))
	})
}

func drawMeterArc(painter *ui.Painter, cx, cy, radius, strokeW float32, trackCol s.Color, remaining float64, p theme.Palette) {
	painter.StrokePath(meterCircleFromTop(cx, cy, radius), strokeW, trackCol)
	if ratio := float32(math.Min(1, math.Max(0, remaining/100))); ratio > 0 {
		painter.StrokePath(meterCircleFromTop(cx, cy, radius).Cap(ui.RoundCap).Trim(0, max(float32(0.03), ratio)), strokeW, railMeterColor(remaining, p))
	}
}

func railMeterColor(remaining float64, p theme.Palette) s.Color {
	switch {
	case remaining > 50:
		return p.Ok
	case remaining > 25:
		return p.Warning
	case remaining > 10:
		return p.Warning.MixOklab(p.Danger, 0.5)
	default:
		return p.Danger
	}
}

func meterCircleFromTop(cx, cy, r float32) *ui.Path {
	const k = 0.5522847498
	p := &ui.Path{}
	p.MoveTo(cx, cy-r)
	p.CubeTo(cx+r*k, cy-r, cx+r, cy-r*k, cx+r, cy)
	p.CubeTo(cx+r, cy+r*k, cx+r*k, cy+r, cx, cy+r)
	p.CubeTo(cx-r*k, cy+r, cx-r, cy+r*k, cx-r, cy)
	p.CubeTo(cx-r, cy-r*k, cx-r*k, cy-r, cx, cy-r)
	return p.Close()
}

func resolveRailMeterVisualIcon(iconName string, fallback *ui.SVG) (*ui.SVG, bool) {
	if key := strings.ToLower(strings.TrimSpace(iconName)); key != "" {
		if spec, ok := kit.BrandMarks[kit.ModelBrand(key)]; ok && spec.SVG != nil {
			return spec.SVG, spec.Mono
		}
	}
	if fallback != nil {
		return fallback, true
	}
	return icons.Puzzle, true
}
