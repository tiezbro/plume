// overflow.go 渲染顶栏省略 `···` 按钮及其悬停/点击展开的「更多状态」聚合浮层卡片。
package meters

import (
	"fmt"
	"math"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) buildTopRightMeterOverflowButton(r ui.Reader[theme.Palette], keyPrefix string, hidden []stateplugins.RailMeterItem) ui.Element {
	rm := a.meter
	hiddenLen := len(hidden)
	isActive := func() bool {
		_ = a.signals.Watch(kit.DomainOverlays)
		return rm.ShownID == OverflowID
	}

	_, hasAlert := overflowMeterAlertColor(hidden, r.Peek())
	// 指标浮层锚点禁用按压缩放，避免弹层随按钮回弹偏移。
	btn := primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:     keyPrefix + "top-meters-more",
		Label:   func() string { return fmt.Sprintf(locales.RailMeterMoreStatusCount(), hiddenLen) },
		Tone:    primitive.ToneGhost,
		Radius:  primitive.RadiusBtn,
		Width:   topMeterSlotSize,
		Height:  topMeterSlotSize,
		Justify: s.Center,
		Align:   s.Center,
		Active:  isActive,
		ExtraStyle: []s.Attr{
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				fg := cur.Icon
				if isActive() {
					fg = cur.Ink
				}
				return s.Of(s.TextColor(fg), s.Hover(s.TextColor(cur.Ink)), s.Pressed(s.TextColor(cur.Ink)))
			}),
		},
		OnHover: func(in bool) {
			if in {
				a.enterRailMeterHover(OverflowID)
				return
			}
			a.leaveRailMeterHover(OverflowID)
		},
		OnClick: func() {
			if rm.ShownID == OverflowID {
				rm.ShownID = ""
				rm.Suppressed = OverflowID
				rm.HoverSince = time.Time{}
				rm.LeaveSince = time.Time{}
				a.signals.Notify(kit.DomainOverlays)
				return
			}
			a.closePopovers()
			rm.Suppressed = ""
			rm.ShownID = OverflowID
			rm.HoverSince = time.Time{}
			rm.LeaveSince = time.Time{}
			a.signals.Notify(kit.DomainOverlays)
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Icon(icons.MoreHorizontal).Style(s.Width(14), s.Height(14))
			if hasAlert {
				ui.Box().Style(
					s.Position(s.Absolute), s.Right(3), s.Top(3),
					s.Width(5), s.Height(5), s.Radius(2.5), s.NoShrink(true),
					s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color {
						col, _ := overflowMeterAlertColor(hidden, cur)
						return col
					})),
				)
			}
		},
	})
	btn.OnPress(func(down bool) {
		if down {
			a.leaveRailMeterHover(OverflowID)
		}
	})
	return btn
}

// overflowMeterAlertColor 检查被折叠的用量环是否存在低余量预警（<=25%）或降级告警，用于 `···` 右上角微状态点提示。
func overflowMeterAlertColor(items []stateplugins.RailMeterItem, p theme.Palette) (s.Color, bool) {
	lowest := 101.0
	hasWarningNotice := false
	for _, it := range items {
		if it.NoticeTone == "danger" {
			return p.Danger, true
		}
		if it.NoticeTone == "warning" {
			hasWarningNotice = true
		}
		for _, r := range it.Rings {
			if r.RemainingPercent < lowest {
				lowest = r.RemainingPercent
			}
		}
	}
	if lowest <= 25 {
		return railMeterColor(lowest, p), true
	}
	if hasWarningNotice {
		return p.Warning, true
	}
	return s.Transparent, false
}

func (a *view) buildRailMeterOverflowPopover(
	r ui.Reader[theme.Palette],
	items []stateplugins.RailMeterItem,
	placement overlay.PopoverPlacement,
	align overlay.PopoverAlign,
) {
	rm := a.meter
	start := rm.VisibleCount
	if start < 0 || start >= len(items) {
		return
	}
	hidden := items[start:]
	handle := rm.Handles[OverflowID]
	if !handle.Valid() {
		return
	}

	dismiss := func() {
		if rm.HoveredID == OverflowID {
			rm.Suppressed = OverflowID
		}
		rm.ShownID = ""
		rm.HoverSince = time.Time{}
		rm.LeaveSince = time.Time{}
		a.signals.Notify(kit.DomainOverlays)
	}

	overlay.Popover(overlay.PopoverSpec{
		Key:       "rail-meter-popover-overflow",
		Anchor:    handle,
		Placement: placement,
		Align:     align,
		Width:     288,
		MaxHeight: 420,
		Surface:   overlay.SurfacePanel,
		NoScroll:  true,
		Role:      ui.RoleDialog,
		Label:     locales.RailMeterMoreStatus,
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
		Header: func() { a.buildOverflowMeterHeader(r, hidden) },
		Body:   func(_ ui.Element) { a.buildOverflowMeterBody(r, hidden) },
	})
}

func (a *view) buildOverflowMeterHeader(r ui.Reader[theme.Palette], hidden []stateplugins.RailMeterItem) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	hasAnyRefresh := false
	for _, it := range hidden {
		if it.OnRefresh != nil {
			hasAnyRefresh = true
			break
		}
	}
	ui.Row().Key("rail-meter-ovf-hdr").Style(
		s.Width(s.Fill), s.Padding(10, 10, 8, 12), s.Align(s.Center), s.Gap(6),
	).Children(func() {
		ui.Text(locales.RailMeterMoreStatus).Style(
			s.FontSize(theme.FontControl), s.FontWeight(theme.WeightSemibold), s.TextColor(ink), s.SingleLine(true),
		)
		ui.Box().Style(
			s.Padding(1, 6), s.BorderWidth(1), s.NoShrink(true),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RSM), s.Background(cur.Sidebar), s.BorderColor(cur.LineSoft))
			}),
		).Children(func() {
			ui.Text(fmt.Sprintf("%d", len(hidden))).Style(
				s.FontSize(theme.FontMicro), s.TextColor(inkMuted), s.FontFeatures("tnum"), s.SingleLine(true),
			)
		})
		ui.Spacer()
		if hasAnyRefresh {
			a.buildRailMeterHeaderIconBtn(r, "rail-meter-ovf-refresh-all", locales.RailMeterRefreshAll, icons.RefreshCw, func() {
				for _, it := range hidden {
					if it.OnRefresh != nil {
						it.OnRefresh()
					}
				}
			})
		}
	})
}

func (a *view) buildOverflowMeterBody(r ui.Reader[theme.Palette], hidden []stateplugins.RailMeterItem) {
	ui.Column().Key("rail-meter-ovf-body").Style(
		s.Width(s.Fill), s.Padding(6, 6, 8, 6), s.Gap(4),
	).Children(func() {
		for _, item := range hidden {
			a.buildOverflowMeterRow(r, item)
		}
	})
}

func (a *view) buildOverflowMeterRow(r ui.Reader[theme.Palette], item stateplugins.RailMeterItem) {
	key := "rail-meter-ovf-row-" + item.ID
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })

	ui.Row().Key(key).Style(
		s.Width(s.Fill), s.Padding(6, 6, 6, 8), s.Align(s.Center), s.Gap(6),
		s.Radius(overlay.PopoverRowRadius()),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Background(s.Transparent),
				s.Hover(s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating),
			)
		}),
	).Children(func() {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:        key + "-main",
			Label:      func() string { return item.Title },
			Tone:       primitive.ToneBare,
			Align:      s.Center,
			Gap:        8,
			ExtraStyle: []s.Attr{s.Grow(1), s.MinWidth(0)},
			OnClick: func() {
				a.openSettings(OverflowID, item.PluginID)
			},
			Children: func(_ primitive.InteractiveState) {
				glyph := ui.Box().Key(key+"-glyph").Style(
					s.Width(24), s.Height(24), s.Justify(s.Center), s.Align(s.Center), s.NoShrink(true),
				)
				glyph.Draw(func(painter *ui.Painter, rect ui.Rect) {
					cur := r.Peek()
					trackCol := cur.Ink.Alpha(theme.Lerp(0.12, 0.16, cur.DarkMix))
					drawMeterRingGlyph(painter, rect, item, trackCol, cur, true)
				})
				theme.RepaintOn(glyph, r)
				glyph.Children(func() {
					svg, mono := resolveRailMeterVisualIcon(item.IconName, item.Icon)
					iconSz := float32(9.5)
					if !item.Disabled && len(item.Rings) >= 2 {
						iconSz = 8
					}
					attrs := []s.Attr{s.Width(iconSz), s.Height(iconSz), s.NoShrink(true)}
					if mono {
						attrs = append(attrs, s.TextColor(ink))
					}
					if item.Disabled {
						attrs = append(attrs, s.Opacity(0.45))
					}
					ui.Image(svg).Fit(ui.Contain).Style(attrs...)
				})

				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5)).Children(func() {
						ui.Text(item.Title).Style(
							s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium),
							s.TextColor(ink), s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
						)
						if plan := strings.TrimSpace(item.Subtitle); plan != "" {
							ui.Box().Style(
								s.Padding(1, 5), s.BorderWidth(1), s.NoShrink(true),
								theme.StyleOf(r, func(cur theme.Palette) s.Attr {
									return s.Of(s.Radius(cur.RSM), s.Background(cur.Sidebar), s.BorderColor(cur.LineSoft))
								}),
							).Children(func() {
								ui.Text(plan).Style(s.FontSize(theme.FontMicro), s.TextColor(inkMuted), s.SingleLine(true))
							})
						}
					})
					buildOverflowMeterSummaryLine(r, item)
				})
			},
		})

		if item.OnRefresh != nil {
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:     key + "-refresh",
				Label:   func() string { return fmt.Sprintf(locales.RailMeterRefreshItem(), item.Title) },
				Tone:    primitive.ToneBare,
				Radius:  primitive.RadiusSM,
				Width:   24,
				Height:  24,
				Justify: s.Center,
				Align:   s.Center,
				ExtraStyle: []s.Attr{
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						rHoverBg := cur.Ink.Alpha(theme.Lerp(0.08, 0.14, cur.DarkMix))
						return s.Of(
							s.Background(s.Transparent), s.TextColor(cur.InkMuted),
							s.Hover(s.Background(rHoverBg), s.TextColor(cur.Ink)),
							s.Pressed(s.Background(cur.Elevated), s.TextColor(cur.Ink)),
							theme.HoverAttr(cur.Animating),
						)
					}),
				},
				OnClick: item.OnRefresh,
				Children: func(_ primitive.InteractiveState) {
					ui.Icon(icons.RefreshCw).Style(s.Width(11.5), s.Height(11.5))
				},
			})
		}
	})
}

func buildOverflowMeterSummaryLine(r ui.Reader[theme.Palette], item stateplugins.RailMeterItem) {
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	if len(item.Rings) > 0 {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			for i, ring := range item.Rings {
				if i >= 2 {
					break
				}
				rem := ring.RemainingPercent
				pct := int(math.Round(math.Min(100, math.Max(0, rem))))
				lbl := compactMeterRingLabel(ring.Label, i)
				ui.Row().Style(s.Align(s.Center), s.Gap(3), s.Shrink(1), s.MinWidth(0)).Children(func() {
					ui.Box().Style(
						s.Width(5), s.Height(5), s.Radius(2.5), s.NoShrink(true),
						s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return railMeterColor(rem, cur) })),
					)
					ui.Text(fmt.Sprintf("%s %d%%", lbl, pct)).Style(
						s.FontSize(theme.FontMicro), s.TextColor(inkMuted),
						s.FontFeatures("tnum"), s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
					)
				})
			}
		})
		return
	}
	rawMsg := strings.TrimSpace(item.Notice)
	if rawMsg == "" {
		rawMsg = strings.TrimSpace(item.Badge)
	}
	ui.Text(func() string {
		if rawMsg != "" {
			return rawMsg
		}
		return locales.RailMeterClickOpenSettings()
	}).Style(s.FontSize(theme.FontMicro), s.TextColor(inkFaint), s.SingleLine(true))
}

func compactMeterRingLabel(raw string, idx int) string {
	if trimmed := strings.TrimSpace(raw); trimmed != "" {
		return trimmed
	}
	return fmt.Sprintf("#%d", idx+1)
}
