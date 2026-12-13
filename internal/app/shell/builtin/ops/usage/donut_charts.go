// donut_charts.go 复用 mygo/ui/chart (Pie + Sector) 绘制 10 类 Token 构成环图与 4 段耗时构成环图（带图例显隐切换）。
package usage

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/tokens/theme"
)

func (p *Plugin) buildDonutChartsRow(m locales.Messages) {
	ui.Row().Key("usage-donuts-row").Style(
		s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space12), s.Align(s.Stretch),
	).Children(func() {
		p.buildTokenPartsDonut(m)
		p.buildTimingDonut(m)
	})
}

func (p *Plugin) buildTokenPartsDonut(m locales.Messages) {
	c := ui.Current()
	r := theme.Reader()
	tb := p.report.TokenParts
	ui.Column().Key("usage-token-donut-card").Style(
		s.Grow(1), s.Basis(300), s.MinWidth(260),
		s.Padding(theme.Space16), s.Gap(theme.Space12), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Row().Key("usage-token-donut-hdr").Style(
			s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(theme.Space6),
		).Children(func() {
			ui.Text(func() string { return liveMessages(c, m).UsageTokenPartsTitle() }).Style(
				s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightSemibold),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				s.Grow(1), s.MinWidth(0),
			)
			ui.DynamicOn(c.Locale, func(loc string) {
				lm := locales.In(loc)
				ui.Row().Key("usage-input-cache-shares").Style(s.Wrap(true), s.Align(s.Center), s.Gap(theme.Space4)).Children(func() {
					display.Badge(display.BadgeSpec{
						Key: "usage-cache-share-badge",
						Text: func() string {
							return fmt.Sprintf("%s %.1f%%", lm.UsageCacheReadShare(), tb.CacheInputShare*100)
						},
						Tone: display.BadgeSuccess,
					})
					display.Badge(display.BadgeSpec{
						Key: "usage-cache-write-badge",
						Text: func() string {
							return fmt.Sprintf("%s %.1f%%", lm.UsageCacheWriteShare(), tb.CacheWriteShare*100)
						},
						Tone: display.BadgeInfo,
					})
					display.Badge(display.BadgeSpec{
						Key: "usage-uncached-input-badge",
						Text: func() string {
							return fmt.Sprintf("%s %.1f%%", lm.UsageUncachedInputShare(), tb.UncachedInputShare*100)
						},
						Tone: display.BadgeNeutral,
					})
				})
			})
		})

		values := make([]float64, 0, len(tb.Slices))
		colorFns := make([]func(theme.Palette) s.Color, 0, len(tb.Slices))
		var visibleTotal float64
		for i, sl := range tb.Slices {
			if p.hiddenTokenPart[sl.Key] || sl.Value <= 0 {
				continue
			}
			idx := i
			values = append(values, sl.Value)
			colorFns = append(colorFns, func(cur theme.Palette) s.Color { return seriesColorAt(cur, idx) })
			visibleTotal += sl.Value
		}

		ui.Row().Key("usage-token-donut-body").Style(
			s.Width(s.Fill), s.Gap(theme.Space12), s.Align(s.Center),
		).Children(func() {
			drawDonut(r, "usage-token-ring", values, colorFns, formatCompactFloat(visibleTotal))
			ui.Column().Key("usage-token-legend").Style(
				s.Grow(1), s.MinWidth(0), s.Gap(theme.Space4),
			).Children(func() {
				for i, sl := range tb.Slices {
					key := sl.Key
					idx := i
					valStr := fmt.Sprintf("%s (%.0f%%)", formatCompactFloat(sl.Value), sl.Share*100)
					buildLegendToggle("usage-tp-"+key, func() string {
						return tokenPartLabel(liveMessages(c, m), key)
					}, valStr, func(cur theme.Palette) s.Color {
						return seriesColorAt(cur, idx)
					}, p.hiddenTokenPart[key], func() {
						p.hiddenTokenPart[key] = !p.hiddenTokenPart[key]
						p.bumpUI()
					})
				}
			})
		})
	})
}

func (p *Plugin) buildTimingDonut(m locales.Messages) {
	c := ui.Current()
	r := theme.Reader()
	tm := p.report.Timing
	ui.Column().Key("usage-timing-donut-card").Style(
		s.Grow(1), s.Basis(300), s.MinWidth(260),
		s.Padding(theme.Space16), s.Gap(theme.Space12), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Text(func() string { return liveMessages(c, m).UsageTimingTitle() }).Style(
			s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightSemibold),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
		)

		stageCols := []s.Color{theme.AccentAmber, theme.AccentViolet, theme.AccentBlue, theme.AccentEmerald}
		values := make([]float64, 0, len(tm.Slices))
		colorFns := make([]func(theme.Palette) s.Color, 0, len(tm.Slices))
		var visibleTotal float64
		for i, sl := range tm.Slices {
			if p.hiddenTiming[sl.Key] || sl.Value <= 0 {
				continue
			}
			col := stageCols[i%len(stageCols)]
			values = append(values, sl.Value)
			colorFns = append(colorFns, func(theme.Palette) s.Color { return col })
			visibleTotal += sl.Value
		}

		ui.Row().Key("usage-timing-donut-body").Style(
			s.Width(s.Fill), s.Gap(theme.Space12), s.Align(s.Center),
		).Children(func() {
			drawDonut(r, "usage-timing-ring", values, colorFns, formatDurationMS(int64(visibleTotal)))
			ui.Column().Key("usage-timing-legend").Style(
				s.Grow(1), s.MinWidth(0), s.Gap(theme.Space6),
			).Children(func() {
				for i, sl := range tm.Slices {
					key := sl.Key
					col := stageCols[i%len(stageCols)]
					valStr := fmt.Sprintf("%s (%.0f%%)", formatDurationMS(int64(sl.Value)), sl.Share*100)
					buildLegendToggle("usage-tm-"+key, func() string {
						return timingStageLabel(liveMessages(c, m), key)
					}, valStr, func(theme.Palette) s.Color {
						return col
					}, p.hiddenTiming[key], func() {
						p.hiddenTiming[key] = !p.hiddenTiming[key]
						p.bumpUI()
					})
				}
			})
		})

		// 会话数（含归档）/ 轮次 / 工具数
		ui.Row().Key("usage-timing-meta").Style(
			s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space8),
			s.Padding(theme.Space8, 0, 0, 0), s.BorderWidth(1, 0, 0, 0),
			s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
		).Children(func() {
			ui.DynamicOn(c.Locale, func(loc string) {
				lm := locales.In(loc)
				display.Badge(display.BadgeSpec{
					Key: "usage-meta-sessions",
					Text: func() string {
						return fmt.Sprintf("%s %d (%d)", lm.UsageStatSessions(), tm.SessionCount, tm.ArchivedSessions)
					},
					Tone: display.BadgeNeutral,
				})
				display.Badge(display.BadgeSpec{
					Key:  "usage-meta-turns",
					Text: func() string { return fmt.Sprintf("%s %d", lm.UsageStatTurns(), tm.TotalTurns) },
					Tone: display.BadgeNeutral,
				})
				display.Badge(display.BadgeSpec{
					Key:  "usage-meta-tools",
					Text: func() string { return fmt.Sprintf("%s %d", lm.UsageStatTools(), tm.TotalTools) },
					Tone: display.BadgeNeutral,
				})
			})
		})
	})
}

func drawDonut(r ui.Reader[theme.Palette], key string, values []float64, colorFns []func(theme.Palette) s.Color, centerText string) {
	slices := chart.Pie(values, 0.03)
	box := ui.Box().Key(key).Style(
		s.Width(124), s.Height(124), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center),
	)
	theme.RepaintOn(box, r)
	box.Draw(func(pt *ui.Painter, rect ui.Rect) {
		cur := r.Peek()
		trackCol := cur.Ink.Alpha(0.08)
		cx, cy := rect.X+rect.W/2, rect.Y+rect.H/2
		outer := min(rect.W, rect.H) * 0.46
		inner := outer * 0.62
		if len(slices) == 0 {
			full := chart.Pie([]float64{1}, 0)
			pt.FillPath(chart.Sector(cx, cy, inner, outer, full[0]), trackCol)
			return
		}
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
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
			s.NoWrap(true),
		)
	})
}

func tokenPartLabel(m locales.Messages, key string) string {
	switch key {
	case "system":
		return m.UsagePartSystem()
	case "instructions":
		return m.UsagePartInstructions()
	case "skills":
		return m.UsagePartSkills()
	case "tool_defs":
		return m.UsagePartToolDefs()
	case "user":
		return m.UsagePartUser()
	case "injected":
		return m.UsagePartInjected()
	case "assistant":
		return m.UsagePartAssistant()
	case "tool_results":
		return m.UsagePartToolResults()
	case "output_thinking":
		return m.UsagePartOutputThinking()
	default:
		return m.UsagePartOutputReply()
	}
}

func timingStageLabel(m locales.Messages, key string) string {
	switch key {
	case "wait_first":
		return m.UsageTimingWaitFirst()
	case "thinking":
		return m.UsageTimingThinking()
	case "reply":
		return m.UsageTimingReply()
	default:
		return m.UsageTimingTools()
	}
}
