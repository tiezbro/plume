// donut_charts.go 复用 mygo/ui/chart (Pie + Sector) 绘制 10 类 Token 构成环图（含三路缓存占比徽标）
// 与 4 段耗时构成环图（含归档会话/轮次/工具调用元信息及图例本地显隐切换）。
package usage

import (
	"fmt"
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"

	"plume/internal/ui/atoms/display"
	"plume/internal/ui/tokens/theme"
)

func buildDonutChartsRow(st *usageViewState, c *ui.Context) {
	ui.Row().Key("usage-donuts-row").Style(
		s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space12), s.Align(s.Stretch),
	).Children(func() {
		buildTokenPartsDonut(st, c)
		buildTimingDonut(st, c)
	})
}

func buildTokenPartsDonut(st *usageViewState, c *ui.Context) {
	r := theme.Reader()
	ui.Column().Key("usage-token-donut-card").Style(
		s.Grow(1), s.Basis(280), s.MinWidth(280),
		s.Padding(theme.Space16), s.Gap(theme.Space12), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Row().Key("usage-token-donut-hdr").Style(
			s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(theme.Space6),
		).Children(func() {
			ui.Text(func() string { return liveMsgs(c).UsageTokenPartsTitle() }).Style(
				s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightSemibold),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				s.Grow(1), s.MinWidth(0),
			)
			ui.Row().Key("usage-input-cache-shares").Style(s.Wrap(true), s.Align(s.Center), s.Gap(theme.Space4)).Children(func() {
				display.Badge(display.BadgeSpec{
					Key: "usage-cache-share-badge",
					Text: func() string {
						_ = st.reportRevSig.Get()
						tb := st.report.TokenParts
						return fmt.Sprintf("%s %.1f%%", liveMsgs(c).UsageCacheReadShare(), tb.CacheInputShare*100)
					},
					Tone: display.BadgeSuccess,
				})
				display.Badge(display.BadgeSpec{
					Key: "usage-cache-write-badge",
					Text: func() string {
						_ = st.reportRevSig.Get()
						tb := st.report.TokenParts
						return fmt.Sprintf("%s %.1f%%", liveMsgs(c).UsageCacheWriteShare(), tb.CacheWriteShare*100)
					},
					Tone: display.BadgeInfo,
				})
				display.Badge(display.BadgeSpec{
					Key: "usage-uncached-input-badge",
					Text: func() string {
						_ = st.reportRevSig.Get()
						tb := st.report.TokenParts
						return fmt.Sprintf("%s %.1f%%", liveMsgs(c).UsageUncachedInputShare(), tb.UncachedInputShare*100)
					},
					Tone: display.BadgeNeutral,
				})
			})
		})

		ui.DynamicOn(st.tokenLegendRevSig.Get, func(uint64) {
			tb := st.report.TokenParts
			values := make([]float64, 0, len(tb.Slices))
			colorFns := make([]func(theme.Palette) s.Color, 0, len(tb.Slices))
			var visibleTotal float64
			for i, sl := range tb.Slices {
				if st.hiddenTokenParts[sl.Key] || sl.Value <= 0 {
					continue
				}
				idx := i
				values = append(values, sl.Value)
				colorFns = append(colorFns, func(cur theme.Palette) s.Color { return seriesColorAt(cur, idx) })
				visibleTotal += sl.Value
			}

			ui.Row().Key("usage-token-donut-body").Style(
				s.Width(s.Fill), s.Gap(14), s.Align(s.Center),
			).Children(func() {
				drawDonut(r, "usage-token-ring", values, colorFns, formatCompactFloat(visibleTotal))
				ui.Column().Key("usage-token-legend").Style(
					s.Grow(1), s.MinWidth(0), s.Gap(theme.Space4),
				).Children(func() {
					for i, sl := range tb.Slices {
						key := sl.Key
						idx := i
						valStr := fmt.Sprintf("%s (%.0f%%)", formatCompactFloat(sl.Value), math.Round(sl.Share*100))
						buildLegendToggle("usage-tp-"+key, func() string {
							return tokenPartLabel(liveMsgs(c), key)
						}, valStr, func(cur theme.Palette) s.Color {
							return seriesColorAt(cur, idx)
						}, st.hiddenTokenParts[key], func() {
							st.hiddenTokenParts[key] = !st.hiddenTokenParts[key]
							st.tokenLegendRevSig.Update(func(v uint64) uint64 { return v + 1 })
						})
					}
				})
			})
		})
	})
}

func buildTimingDonut(st *usageViewState, c *ui.Context) {
	r := theme.Reader()
	stageCols := [4]s.Color{theme.AccentAmber, theme.AccentViolet, theme.AccentBlue, theme.AccentEmerald}

	ui.Column().Key("usage-timing-donut-card").Style(
		s.Grow(1), s.Basis(280), s.MinWidth(280),
		s.Padding(theme.Space16), s.Gap(theme.Space12), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Text(func() string { return liveMsgs(c).UsageTimingTitle() }).Style(
			s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightSemibold),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
		)

		ui.DynamicOn(st.timingLegendRevSig.Get, func(uint64) {
			tm := st.report.Timing
			values := make([]float64, 0, len(tm.Slices))
			colorFns := make([]func(theme.Palette) s.Color, 0, len(tm.Slices))
			var visibleTotal float64
			for i, sl := range tm.Slices {
				if st.hiddenTiming[sl.Key] || sl.Value <= 0 {
					continue
				}
				col := stageCols[i%len(stageCols)]
				values = append(values, sl.Value)
				colorFns = append(colorFns, func(theme.Palette) s.Color { return col })
				visibleTotal += sl.Value
			}

			ui.Row().Key("usage-timing-donut-body").Style(
				s.Width(s.Fill), s.Gap(14), s.Align(s.Center),
			).Children(func() {
				drawDonut(r, "usage-timing-ring", values, colorFns, formatDurationMS(int64(math.Round(visibleTotal))))
				ui.Column().Key("usage-timing-legend").Style(
					s.Grow(1), s.MinWidth(0), s.Gap(theme.Space6),
				).Children(func() {
					for i, sl := range tm.Slices {
						key := sl.Key
						col := stageCols[i%len(stageCols)]
						valStr := fmt.Sprintf("%s (%.0f%%)", formatDurationMS(int64(math.Round(sl.Value))), math.Round(sl.Share*100))
						buildLegendToggle("usage-tm-"+key, func() string {
							return timingStageLabel(liveMsgs(c), key)
						}, valStr, func(theme.Palette) s.Color {
							return col
						}, st.hiddenTiming[key], func() {
							st.hiddenTiming[key] = !st.hiddenTiming[key]
							st.timingLegendRevSig.Update(func(v uint64) uint64 { return v + 1 })
						})
					}
				})
			})
		})

		// 底栏统计徽标：会话（含归档与已删账本会话）、轮次、工具调用
		ui.Row().Key("usage-timing-meta").Style(
			s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space8),
			s.Padding(theme.Space8, 0, 0, 0), s.BorderWidth(1, 0, 0, 0),
			s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
		).Children(func() {
			display.Badge(display.BadgeSpec{
				Key: "usage-meta-sessions",
				Text: func() string {
					_ = st.reportRevSig.Get()
					tm := st.report.Timing
					return fmt.Sprintf("%s %d (%d)", liveMsgs(c).UsageStatSessions(), tm.SessionCount, tm.ArchivedSessions)
				},
				Tone: display.BadgeNeutral,
			})
			display.Badge(display.BadgeSpec{
				Key: "usage-meta-turns",
				Text: func() string {
					_ = st.reportRevSig.Get()
					tm := st.report.Timing
					return fmt.Sprintf("%s %d", liveMsgs(c).UsageStatTurns(), tm.TotalTurns)
				},
				Tone: display.BadgeNeutral,
			})
			display.Badge(display.BadgeSpec{
				Key: "usage-meta-tools",
				Text: func() string {
					_ = st.reportRevSig.Get()
					tm := st.report.Timing
					return fmt.Sprintf("%s %d", liveMsgs(c).UsageStatTools(), tm.TotalTools)
				},
				Tone: display.BadgeNeutral,
			})
		})
	})
}

func drawDonut(
	r ui.Reader[theme.Palette],
	key string,
	values []float64,
	colorFns []func(theme.Palette) s.Color,
	centerText string,
) {
	// 对齐 6dc16f93：124px 环图半径 r=46、线宽 18（内径 37 / 外径 55），多段间留 1.5px 间隙并始终绘制完整底轨。
	padAngle := 1.5 / 46.0
	if len(values) <= 1 {
		padAngle = 0
	}
	slices := chart.Pie(values, padAngle)
	fullTrack := chart.Pie([]float64{1}, 0)
	box := ui.Box().Key(key).Style(
		s.Width(124), s.Height(124), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center),
	)
	theme.RepaintOn(box, r)
	box.Draw(func(pt *ui.Painter, rect ui.Rect) {
		cur := r.Peek()
		trackCol := cur.Ink.Alpha(0.08)
		cx, cy := rect.X+rect.W/2, rect.Y+rect.H/2
		scale := min(rect.W, rect.H) / 124.0
		inner := 37.0 * scale
		outer := 55.0 * scale
		pt.FillPath(chart.Sector(cx, cy, inner, outer, fullTrack[0]), trackCol)
		for i, sl := range slices {
			if sl.End <= sl.Start {
				continue
			}
			pt.FillPath(chart.Sector(cx, cy, inner, outer, sl), colorFns[i%len(colorFns)](cur))
		}
	})
	box.Children(func() {
		ui.Text(centerText).Style(
			s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightSemibold),
			s.FontFeatures("tnum"),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
			s.NoWrap(true),
		)
	})
}
