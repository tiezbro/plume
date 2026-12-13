// stacked_chart.go 复用 mygo/ui/chart 绘制使用统计堆叠柱状图（指标/分组切换、悬停明细与可点击图例显隐）。
package usage

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"

	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/ops/usage"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/theme"
)

var (
	metricOrder = []domain.ChartMetric{domain.MetricTokens, domain.MetricCost, domain.MetricRequests, domain.MetricSpeed}
	groupOrder  = []domain.GroupBy{domain.GroupModel, domain.GroupModelProvider, domain.GroupProvider}
)

func (p *Plugin) buildStackedChartCard(m locales.Messages) {
	c := ui.Current()
	r := theme.Reader()
	sc := p.report.Stacked

	ui.Column().Key("usage-stacked-card").Style(
		s.Width(s.Fill), s.Padding(theme.Space16), s.Gap(theme.Space12), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		// 标题 + 指标切换 + 维度切换
		ui.Row().Key("usage-stacked-hdr").Style(
			s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space8), s.Align(s.Center),
		).Children(func() {
			ui.Text(func() string { return liveMessages(c, m).UsageStackedTitle() }).Style(
				s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightSemibold),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				s.Grow(1), s.MinWidth(0),
			)
			ui.DynamicOn(c.Locale, func(loc string) {
				lm := locales.In(loc)
				metricLabels := []string{lm.UsageMetricTokens(), lm.UsageMetricCost(), lm.UsageMetricRequests(), lm.UsageMetricSpeed()}
				form.Segmented("usage-metric-seg", p.metricSig, metricLabels, true, func(idx int) {
					p.metricIdx = idx
					if idx >= 0 && idx < len(metricOrder) {
						p.filter.Metric = metricOrder[idx]
						p.recomputeReport()
					}
				})
				groupLabels := []string{lm.UsageGroupModel(), lm.UsageGroupModelProvider(), lm.UsageGroupProvider()}
				form.Segmented("usage-group-seg", p.groupSig, groupLabels, true, func(idx int) {
					p.groupIdx = idx
					if idx >= 0 && idx < len(groupOrder) {
						p.filter.GroupBy = groupOrder[idx]
						clear(p.hiddenStacked)
						p.recomputeReport()
					}
				})
			})
		})

		if len(sc.Buckets) == 0 || len(sc.Series) == 0 {
			ui.Text(func() string { return liveMessages(c, m).UsageEmpty() }).Style(
				s.FontSize(theme.FontSmall),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
			)
			return
		}

		// 过滤被图例隐藏的系列后构造堆叠数据矩阵。
		visibleSeries := make([]string, 0, len(sc.Series))
		visibleSeriesIdx := make([]int, 0, len(sc.Series))
		for i, sKey := range sc.Series {
			if p.hiddenStacked[sKey] {
				continue
			}
			visibleSeries = append(visibleSeries, sKey)
			visibleSeriesIdx = append(visibleSeriesIdx, i)
		}

		labels := make([]string, len(sc.Buckets))
		for i, b := range sc.Buckets {
			labels[i] = b.Label
		}
		matrix := make([][]float64, len(visibleSeries))
		for si, sKey := range visibleSeries {
			row := make([]float64, len(sc.Buckets))
			for bi, b := range sc.Buckets {
				row[bi] = b.Values[sKey]
			}
			matrix[si] = row
		}
		stacked := chart.Stack(matrix, chart.StackStandard)
		maxY := 1.0
		for _, ser := range stacked {
			for _, seg := range ser {
				if seg.Hi > maxY {
					maxY = seg.Hi
				}
			}
		}

		xScale := chart.NewBand(labels...).Padding(0.26, 0.12)
		yScale := chart.NewLinear(0, maxY).Nice(4)
		yScale.Format = func(v float64) string { return formatMetricValue(sc.Metric, v) }
		xTicks := sparseBandTicks(xScale.Ticks(), 8)
		yTicks := yScale.Ticks(4)
		xs := make([]float32, len(sc.Buckets))
		for i := range sc.Buckets {
			xs[i] = xScale.At(i)
		}

		chart.Plot(chart.Axes{
			Left:   yTicks,
			Bottom: xTicks,
			Gap:    theme.Space6,
			Label: func(_ chart.Side, tick chart.Tick) {
				ui.Text(tick.Label).Style(
					s.FontSize(theme.FontMicro), s.NoWrap(true),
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
				Index: p.stackedSelectedSig,
				Xs:    func() []float32 { return xs },
				Describe: func(i int) string {
					b := sc.Buckets[i]
					return fmt.Sprintf("%s: %s", b.Label, formatMetricValue(sc.Metric, b.Total))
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
						Style(s.Radius(2), s.Dynamic(func() s.Attr {
							sel := p.stackedSelectedSig.Get()
							barCol := seriesColorAt(r.Get(), colorIdx)
							if sel >= 0 && sel != bucketIdx {
								barCol = barCol.Alpha(0.45)
							}
							return s.Background(barCol)
						}))
				}
			}
			ui.DynamicOn(p.stackedSelectedSig.Get, func(idx int) {
				p.stackedSelected = idx
				if idx < 0 || idx >= len(sc.Buckets) {
					return
				}
				b := sc.Buckets[idx]
				chart.RuleX(xs[idx], 1).Key("usage-bar-rule").Style(
					s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint.Alpha(0.4) })),
				)
				tipText := fmt.Sprintf("%s · %s (%d req)", b.Label, formatMetricValue(sc.Metric, b.Total), b.Requests)
				chart.Anchor(xs[idx], 0.96, s.Center, s.Start, func() {
					ui.Row().Style(
						s.Padding(theme.Space4, theme.Space8), s.BorderWidth(1),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RSM), s.Background(cur.Float), s.BorderColor(cur.LineFloat))
						}),
					).Children(func() {
						ui.Text(tipText).Style(
							s.FontSize(theme.FontMicro), s.NoWrap(true),
							s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
						)
					})
				}).Key("usage-bar-tip")
			})
		}).Key("usage-stacked-plot").Style(s.Width(s.Fill), s.Height(196))

		// 可点击图例（切换单系列显隐）
		ui.Row().Key("usage-stacked-legend").Style(
			s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space6), s.Align(s.Center),
		).Children(func() {
			for i, sKey := range sc.Series {
				key := sKey
				seriesIdx := i
				hidden := p.hiddenStacked[key]
				labelFn := func() string {
					if key == domain.OtherSeriesKey {
						return liveMessages(c, m).UsageOtherSeries()
					}
					return key
				}
				valStr := formatMetricValue(sc.Metric, sc.Totals[key])
				if sc.Metric != domain.MetricSpeed {
					if share, ok := sc.Shares[key]; ok {
						valStr = fmt.Sprintf("%s (%.1f%%)", valStr, share*100)
					}
				}
				buildLegendToggle(fmt.Sprintf("usage-leg-%d", i), labelFn, valStr, func(cur theme.Palette) s.Color {
					return seriesColorAt(cur, seriesIdx)
				}, hidden, func() {
					p.hiddenStacked[key] = !p.hiddenStacked[key]
					p.bumpUI()
				})
			}
		})
	})
}

func buildLegendToggle(key string, labelFn func() string, value string, colorFn func(theme.Palette) s.Color, hidden bool, onToggle func()) {
	r := theme.Reader()
	attrs := []s.Attr{
		s.Height(theme.HeightXS), s.Padding(0, theme.Space8), s.Gap(theme.Space6),
		s.Align(s.Center), s.Cursor(theme.ControlCursor()),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Radius(cur.RSM),
				s.Background(cur.Ink.Alpha(0.04)),
				s.Hover(s.Background(cur.Ink.Alpha(0.08))),
			)
		}),
		theme.HoverOf(r),
	}
	if hidden {
		attrs = append(attrs, s.Opacity(0.42))
	}
	btn := ui.ButtonBase().Key(key).Style(attrs...).Label(labelFn)
	btn.Children(func() {
		ui.Box().Style(
			s.Width(8), s.Height(8), s.Radius(4), s.NoShrink(true),
			s.Background(theme.ColorOf(r, colorFn)),
		)
		ui.Text(labelFn).Style(
			s.FontSize(theme.FontMicro), s.NoWrap(true),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
		)
		if value != "" {
			ui.Text(value).Style(
				s.FontSize(theme.FontMicro), s.NoWrap(true),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
			)
		}
	})
	if onToggle != nil {
		btn.OnClick(onToggle)
	}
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

func formatMetricValue(metric domain.ChartMetric, v float64) string {
	switch metric {
	case domain.MetricCost:
		return formatCost(v, false)
	case domain.MetricRequests:
		return fmt.Sprintf("%.0f", v)
	case domain.MetricSpeed:
		return fmt.Sprintf("%.0f t/s", v)
	default:
		return formatCompactFloat(v)
	}
}
