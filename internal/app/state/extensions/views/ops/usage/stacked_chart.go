// stacked_chart.go 复用 mygo/ui/chart 绘制使用统计堆叠柱状图（4 档指标、3 档分组、悬停明细与本地图例显隐切换）。
package usage

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"

	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

func buildStackedChartCard(st *usageViewState, c *ui.Context) {
	r := theme.Reader()
	metricOpts := []form.SegmentedOption{
		{Label: func() string { return liveMsgs(c).UsageMetricTokens() }},
		{Label: func() string { return liveMsgs(c).UsageMetricCost() }},
		{Label: func() string { return liveMsgs(c).UsageMetricRequests() }},
		{Label: func() string { return liveMsgs(c).UsageMetricSpeed() }},
	}
	groupOpts := []form.SegmentedOption{
		{Label: func() string { return liveMsgs(c).UsageGroupModel() }},
		{Label: func() string { return liveMsgs(c).UsageGroupModelProvider() }},
		{Label: func() string { return liveMsgs(c).UsageGroupProvider() }},
	}

	ui.Column().Key("usage-stacked-card").Style(
		s.Width(s.Fill), s.Padding(theme.Space16), s.Gap(theme.Space12), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		// 标题 + 指标切换 + 维度切换（保持外层稳定，切换时液态胶囊平滑过渡）
		ui.Row().Key("usage-stacked-hdr").Style(
			s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space8), s.Align(s.Center),
		).Children(func() {
			ui.Text(func() string { return liveMsgs(c).UsageStackedTitle() }).Style(
				s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightSemibold),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				s.Grow(1), s.MinWidth(0),
			)
			form.SegmentedOptions("usage-metric-seg", st.metricSig, metricOpts, true, func(idx int) {
				if idx < 0 || idx >= len(metricOrder) || idx == st.lastMetricIdx {
					return
				}
				st.lastMetricIdx = idx
				st.hoveredBucketSig.Set(-1)
				st.loadReport()
			})
			form.SegmentedOptions("usage-group-seg", st.groupSig, groupOpts, true, func(idx int) {
				if idx < 0 || idx >= len(groupOrder) || idx == st.lastGroupIdx {
					return
				}
				st.lastGroupIdx = idx
				clear(st.hiddenStacked)
				st.hoveredBucketSig.Set(-1)
				st.loadReport()
			})
		})

		ui.DynamicOn(st.stackedLegendRevSig.Get, func(uint64) {
			buildStackedChartBody(st, c, st.report.Stacked)
		})
	})
}

func buildStackedChartBody(st *usageViewState, c *ui.Context, sc stackedChart) {
	r := theme.Reader()
	if len(sc.Buckets) == 0 || len(sc.Series) == 0 {
		ui.Text(func() string { return liveMsgs(c).UsageEmpty() }).Style(
			s.FontSize(theme.FontSmall),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
		)
		return
	}

	visibleSeries := make([]string, 0, len(sc.Series))
	visibleSeriesIdx := make([]int, 0, len(sc.Series))
	for i, sKey := range sc.Series {
		if st.hiddenStacked[sKey] {
			continue
		}
		visibleSeries = append(visibleSeries, sKey)
		visibleSeriesIdx = append(visibleSeriesIdx, i)
	}

	labels := make([]string, len(sc.Buckets))
	visibleTotals := make([]float64, len(sc.Buckets))
	for bi, b := range sc.Buckets {
		labels[bi] = b.Label
		var sum float64
		for _, sKey := range visibleSeries {
			if v := b.Values[sKey]; v > 0 {
				sum += v
			}
		}
		visibleTotals[bi] = sum
	}

	matrix := make([][]float64, len(visibleSeries))
	for si, sKey := range visibleSeries {
		row := make([]float64, len(sc.Buckets))
		for bi, b := range sc.Buckets {
			if v := b.Values[sKey]; v > 0 {
				row[bi] = v
			}
		}
		matrix[si] = row
	}
	stacked := chart.Stack(matrix, chart.StackStandard)
	maxY := 0.0
	for _, ser := range stacked {
		for _, seg := range ser {
			if seg.Hi > maxY {
				maxY = seg.Hi
			}
		}
	}
	if maxY <= 0 {
		maxY = 1.0
	}

	xScale := chart.NewBand(labels...).Padding(0.28, 0.12)
	yScale := chart.NewLinear(0, maxY)
	yScale.Format = func(v float64) string { return formatMetricValue(sc.Metric, v) }
	xTicks := sparseBandTicks(xScale.Ticks(), 8)
	yTicks := make([]chart.Tick, 5)
	for ti := 0; ti <= 4; ti++ {
		frac := float64(ti) / 4.0
		val := maxY * frac
		yTicks[ti] = chart.Tick{
			At:    yScale.At(val),
			Label: formatMetricValue(sc.Metric, val),
		}
	}
	xs := make([]float32, len(sc.Buckets))
	for i := range sc.Buckets {
		xs[i] = xScale.At(i)
	}

	// 悬停非目标柱 120ms cubic-bezier(.25,.1,.25,1) 透明度过渡（对齐 6dc16f93 .bar-rect，ReduceMotion 时瞬切）。
	barFadeSpec := motion.Spec{
		Transition: ui.Transition{
			Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.CubicBezier(0.25, 0.1, 0.25, 1)},
			Opacity:   true,
		},
	}
	barFadeAttr := theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		if cur.Reduced {
			return ui.Animate(nil)
		}
		return theme.MotionAttr(barFadeSpec)
	})

	// 悬停桶读数条（对齐 app.js stacked-tip，显示可见系列合计与请求数）
	ui.Row().Key("usage-stacked-tip").Style(s.Width(s.Fill), s.MinHeight(18), s.Align(s.Center)).Children(func() {
		ui.Text(func() string {
			idx := st.hoveredBucketSig.Get()
			if idx < 0 || idx >= len(sc.Buckets) {
				return ""
			}
			b := sc.Buckets[idx]
			return fmt.Sprintf("%s · %s (%d req)", b.Label, formatMetricValue(sc.Metric, visibleTotals[idx]), b.Requests)
		}).Style(
			s.FontSize(theme.FontLabel), s.FontFeatures("tnum"), s.SingleLine(true),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
		)
	})

	chart.Plot(chart.Axes{
		Left:   yTicks,
		Bottom: xTicks,
		Gap:    theme.Space6,
		Label: func(_ chart.Side, tick chart.Tick) {
			ui.Text(tick.Label).Style(
				s.FontSize(theme.FontMicro), s.FontFeatures("tnum"), s.NoWrap(true),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
			)
		},
	}, func(area ui.Element) {
		theme.RepaintOn(area, r)
		area.Draw(func(pt *ui.Painter, rect ui.Rect) {
			gridCol := r.Peek().LineSoft
			for _, tick := range yTicks {
				y := chart.Y(rect, tick.At)
				pt.Line(rect.X, y, rect.X+rect.W, y, 1, gridCol)
			}
		})
		chart.Select(area, chart.Selection{
			Index: st.hoveredBucketSig,
			Xs:    func() []float32 { return xs },
			Describe: func(i int) string {
				b := sc.Buckets[i]
				return fmt.Sprintf("%s: %s", b.Label, formatMetricValue(sc.Metric, visibleTotals[i]))
			},
		})
		for si, ser := range stacked {
			colorIdx := visibleSeriesIdx[si]
			for bi, seg := range ser {
				if seg.Hi <= seg.Lo {
					continue
				}
				bucketIdx := bi
				chart.Rect(xScale.Band(bi), yScale.Span(seg.Lo, seg.Hi)).
					Key(fmt.Sprintf("usage-bar-%d-%d", si, bi)).
					Style(s.Align(s.Center), s.Justify(s.Center), s.MinHeight(1)).
					Children(func() {
						ui.Box().Key(fmt.Sprintf("usage-bar-fill-%d-%d", si, bi)).Style(
							s.Width(s.Fill), s.MinWidth(3), s.MaxWidth(28),
							s.Height(s.Fill), s.MinHeight(1), s.Radius(1.5),
							s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return seriesColorAt(cur, colorIdx) })),
							s.Opacity(func() float32 {
								sel := st.hoveredBucketSig.Get()
								if sel >= 0 && sel != bucketIdx {
									return 0.35
								}
								return 1
							}),
							barFadeAttr,
						)
					})
			}
		}
		// 仅保留顶栏单一读数（usage-stacked-tip）与竖向参考线，移除柱上重复浮动读数避免遮挡 Y 轴刻度。
		ui.DynamicOn(st.hoveredBucketSig.Get, func(idx int) {
			if idx < 0 || idx >= len(sc.Buckets) {
				return
			}
			chart.RuleX(xs[idx], 1).Key("usage-bar-rule").Style(
				s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint.Alpha(0.4) })),
			)
		})
	}).Key("usage-stacked-plot").Style(s.Width(s.Fill), s.Height(196))

	// 可点击系列图例芯片（本地切换系列显隐，零后端 RPC）
	ui.Row().Key("usage-stacked-legend").Style(
		s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space6), s.Align(s.Center),
	).Children(func() {
		for i, sKey := range sc.Series {
			key := sKey
			seriesIdx := i
			hidden := st.hiddenStacked[key]
			labelFn := func() string {
				if key == otherSeriesKey {
					return liveMsgs(c).UsageOtherSeries()
				}
				if strings.TrimSpace(key) == "" {
					return "unknown"
				}
				return key
			}
			valStr := formatMetricValue(sc.Metric, sc.Totals[key])
			if sc.Metric != metricSpeed {
				if share, ok := sc.Shares[key]; ok {
					valStr = fmt.Sprintf("%s (%.1f%%)", valStr, share*100)
				}
			}
			buildLegendToggle(fmt.Sprintf("usage-leg-%d", i), labelFn, valStr, func(cur theme.Palette) s.Color {
				return seriesColorAt(cur, seriesIdx)
			}, hidden, func() {
				st.hiddenStacked[key] = !st.hiddenStacked[key]
				st.stackedLegendRevSig.Update(func(v uint64) uint64 { return v + 1 })
			})
		}
	})
}

func buildLegendToggle(
	key string,
	labelFn func() string,
	value string,
	colorFn func(theme.Palette) s.Color,
	hidden bool,
	onToggle func(),
) {
	r := theme.Reader()
	var extra []s.Attr
	if hidden {
		extra = append(extra, s.Opacity(0.40))
	}
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        key,
		Label:      labelFn,
		Tone:       primitive.ToneSoft,
		Radius:     primitive.RadiusSM,
		Height:     theme.HeightXS,
		Padding:    s.Padding(0, theme.Space8),
		Gap:        theme.Space6,
		Selected:   func() bool { return !hidden },
		ExtraStyle: extra,
		OnClick:    onToggle,
		Children: func(_ primitive.InteractiveState) {
			ui.Box().Style(
				s.Width(8), s.Height(8), s.Radius(4), s.NoShrink(true),
				s.Background(theme.ColorOf(r, colorFn)),
			)
			ui.Text(labelFn).Style(
				s.FontSize(theme.FontMicro), s.SingleLine(true),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
			)
			if value != "" {
				ui.Text(value).Style(
					s.FontSize(theme.FontMicro), s.FontFeatures("tnum"), s.NoWrap(true), s.NoShrink(true),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				)
			}
		},
	})
}

func sparseBandTicks(ticks []chart.Tick, maxCount int) []chart.Tick {
	if len(ticks) <= maxCount || maxCount <= 1 {
		return ticks
	}
	step := (len(ticks) + maxCount - 1) / maxCount
	out := make([]chart.Tick, 0, maxCount+1)
	for i := 0; i < len(ticks); i += step {
		out = append(out, ticks[i])
	}
	if last := ticks[len(ticks)-1]; len(out) == 0 || out[len(out)-1].Label != last.Label {
		out = append(out, last)
	}
	return out
}
