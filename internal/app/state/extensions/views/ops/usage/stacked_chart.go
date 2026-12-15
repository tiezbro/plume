// stacked_chart.go 复用 mygo/ui/chart 绘制使用统计堆叠柱状图：
// niceMax 干净刻度、30 天 X 轴防叠字、220ms 紧凑入场动效、悬停引导轨、毛玻璃跟随浮窗与图例双向聚焦联动。
package usage

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/theme"
)

const (
	stackedBarGrowDuration = 220 * time.Millisecond
	stackedBarMaxStagger   = 48 * time.Millisecond
	stackedTickCount       = 3
	stackedPlotHeight      = float32(200)
	stackedRefPlotW        = float32(610)
	stackedMaxPopoverRows  = 6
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
		s.Width(s.Fill), s.Padding(14, 16), s.Gap(theme.Space12), s.BorderWidth(1),
		usageCardStyle(r),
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
				st.hoveredStackedSeriesSig.Set("")
				st.loadReport()
			})
			form.SegmentedOptions("usage-group-seg", st.groupSig, groupOpts, true, func(idx int) {
				if idx < 0 || idx >= len(groupOrder) || idx == st.lastGroupIdx {
					return
				}
				st.lastGroupIdx = idx
				clear(st.hiddenStacked)
				st.hoveredBucketSig.Set(-1)
				st.hoveredStackedSeriesSig.Set("")
				st.loadReport()
			})
		})

		ui.DynamicOn(st.stackedLegendRevSig.Get, func(uint64) {
			buildStackedChartBody(st, c, st.report.Stacked)
		})
	})
}

type stackedSeriesItem struct {
	key      string
	colorIdx int
}

type stackedSegEntry struct {
	key      string
	colorIdx int
	value    float64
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

	visibleSeries := make([]stackedSeriesItem, 0, len(sc.Series))
	for i, sKey := range sc.Series {
		if st.hiddenStacked[sKey] {
			continue
		}
		visibleSeries = append(visibleSeries, stackedSeriesItem{key: sKey, colorIdx: i % 10})
	}

	labels := make([]string, len(sc.Buckets))
	visibleTotals := make([]float64, len(sc.Buckets))
	rawMaxY := 0.0
	for bi, b := range sc.Buckets {
		labels[bi] = b.Label
		var sum float64
		for _, item := range visibleSeries {
			if v := b.Values[item.key]; v > 0 {
				sum += v
			}
		}
		visibleTotals[bi] = sum
		if sum > rawMaxY {
			rawMaxY = sum
		}
	}
	maxY := float64(stackedTickCount)
	if rawMaxY > 0 {
		maxY = niceMax(rawMaxY, stackedTickCount)
	}

	xScale := chart.NewBand(labels...).Padding(0.28, 0.12)
	yScale := chart.NewLinear(0, maxY)
	yScale.Format = func(v float64) string { return formatAxisMetricValue(sc.Metric, v) }
	xTicks := computeNonOverlappingXTicks(xScale.Ticks(), stackedRefPlotW)
	yTicks := make([]chart.Tick, stackedTickCount+1)
	for ti := 0; ti <= stackedTickCount; ti++ {
		frac := float64(ti) / float64(stackedTickCount)
		val := maxY * frac
		yTicks[ti] = chart.Tick{
			At:    yScale.At(val),
			Label: formatAxisMetricValue(sc.Metric, val),
		}
	}
	xs := make([]float32, len(sc.Buckets))
	for i := range sc.Buckets {
		xs[i] = xScale.At(i)
	}

	var plotEl, areaEl ui.Element
	instantReveal := st.lastRevealInstant

	ui.Box().Key("usage-stacked-stage").Style(s.Width(s.Fill), s.Position(s.Relative)).Children(func() {
		plotEl = chart.Plot(chart.Axes{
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
			areaEl = area
			theme.RepaintOn(area, r)
			// 因为 Draw 回调严禁调用 Signal.Get()，所以用 Watch(带首帧跳过守卫) 驱动重绘。
			firstBucketWatch := true
			ui.Watch(st.hoveredBucketSig.Get, func(_, _ int) {
				if firstBucketWatch {
					firstBucketWatch = false
					return
				}
				area.Repaint()
			})
			firstSeriesWatch := true
			ui.Watch(st.hoveredStackedSeriesSig.Get, func(_, _ string) {
				if firstSeriesWatch {
					firstSeriesWatch = false
					return
				}
				area.Repaint()
			})

			chart.Select(area, chart.Selection{
				Index: st.hoveredBucketSig,
				Xs:    func() []float32 { return xs },
				Describe: func(i int) string {
					b := sc.Buckets[i]
					return fmt.Sprintf("%s: %s", b.Label, formatMetricValue(sc.Metric, visibleTotals[i]))
				},
			})

			nBuckets := len(sc.Buckets)
			staggerStep := time.Duration(0)
			if nBuckets > 1 {
				staggerStep = min(6*time.Millisecond, stackedBarMaxStagger/time.Duration(nBuckets))
			}
			maxStagger := min(stackedBarMaxStagger, time.Duration(max(0, nBuckets-1))*staggerStep)
			totalDur := stackedBarGrowDuration + maxStagger
			readProg := startEntranceProgress(area, totalDur, instantReveal, theme.ReducedOf(r))

			area.Draw(func(pt *ui.Painter, rect ui.Rect) {
				if rect.W <= 0 || rect.H <= 0 {
					return
				}
				cur := r.Peek()
				gridCol := usageGridLineColor(cur)
				for _, tick := range yTicks {
					y := chart.Y(rect, tick.At)
					pt.Line(rect.X, y, rect.X+rect.W, y, 1, gridCol)
				}

				slotW := rect.W / float32(max(1, nBuckets))
				barW := max(float32(4), min(float32(30), slotW*0.68))
				railW := max(float32(4), min(slotW-2, barW+12))
				hovBucket := st.hoveredBucketSig.Peek()
				hovSeries := st.hoveredStackedSeriesSig.Peek()

				if hovBucket >= 0 && hovBucket < nBuckets {
					cx := rect.X + float32(hovBucket)*slotW + slotW*0.5
					railRect := ui.Rect{
						X: cx - railW*0.5,
						Y: rect.Y - 2,
						W: railW,
						H: rect.H + 4,
					}
					pt.Fill(railRect, usageHoverRailColor(cur), 6)
				}

				u := readProg()
				baseY := rect.Y + rect.H
				const segGap = float32(1.5)
				cornerR := min(float32(4), barW*0.45)

				for bi, b := range sc.Buckets {
					tot := visibleTotals[bi]
					if tot <= 0 {
						continue
					}
					activeSegs := make([]stackedSegEntry, 0, len(visibleSeries))
					for _, item := range visibleSeries {
						if v := b.Values[item.key]; v > 0 {
							activeSegs = append(activeSegs, stackedSegEntry{key: item.key, colorIdx: item.colorIdx, value: v})
						}
					}
					if len(activeSegs) == 0 {
						continue
					}

					colScaleY := float32(1)
					colAlpha := float32(1)
					if u < 1 && totalDur > 0 {
						delay := min(stackedBarMaxStagger, time.Duration(bi)*staggerStep)
						elapsed := time.Duration(float64(u) * float64(totalDur))
						localU := float32(0)
						if elapsed > delay {
							localU = min(float32(1), float32((elapsed-delay).Seconds()/stackedBarGrowDuration.Seconds()))
						}
						eased := usageEaseOut(localU)
						colScaleY = 0.22 + 0.78*eased
						colAlpha = 0.92 + 0.08*eased
					}

					fullH := max(float32(2), float32(tot/maxY)*rect.H)
					totalH := max(float32(1.5), fullH*colScaleY)
					topY := baseY - totalH
					effR := min(cornerR, totalH*0.5)

					cx := rect.X + float32(bi)*slotW + slotW*0.5
					x := cx - barW*0.5

					totalGapH := float32(max(0, len(activeSegs)-1)) * segGap
					hasGap := totalH > totalGapH+float32(len(activeSegs))*2
					effGap := float32(0)
					if hasGap {
						effGap = segGap
					}
					usableH := max(float32(len(activeSegs))*1.5, totalH-effGap*float32(max(0, len(activeSegs)-1)))

					curBottom := baseY
					for si, seg := range activeSegs {
						isTop := si == len(activeSegs)-1
						segH := max(float32(1.5), float32(seg.value/tot)*usableH)
						segY := curBottom - segH
						if isTop {
							segY = min(segY, topY)
							segH = max(float32(1.5), curBottom-segY)
						}
						col := seriesColorAt(cur, seg.colorIdx)
						switch {
						case hovSeries != "":
							if seg.key == hovSeries {
								col = usageHighlightColor(col, cur.DarkMix)
							} else {
								col = col.Alpha(0.22)
							}
						case hovBucket >= 0:
							if bi == hovBucket {
								col = usageHighlightColor(col, cur.DarkMix)
							} else {
								col = col.Alpha(0.30)
							}
						}
						if colAlpha < 1 {
							col = col.Alpha(float32(col.A) / 255.0 * colAlpha)
						}
						segRect := ui.Rect{X: x, Y: segY, W: barW, H: segH}
						if isTop {
							pt.FillRadii(segRect, [4]float32{effR, effR, 0, 0}, col)
						} else {
							pt.Fill(segRect, col, 0)
						}
						curBottom = segY - effGap
					}
				}
			})
		}).Key("usage-stacked-plot").Style(s.Width(s.Fill), s.Height(stackedPlotHeight))

		// 毛玻璃跟随浮窗：替代旧版顶栏单行读数，按柱轨左右智能翻转避障并列出降序前 6 系列明细。
		ui.DynamicOn(st.hoveredBucketSig.Get, func(idx int) {
			if idx < 0 || idx >= len(sc.Buckets) {
				return
			}
			buildStackedPopover(r, c, sc, visibleSeries, visibleTotals, maxY, idx, plotEl, areaEl)
		})
	})

	// 可点击系列图例芯片（本地切换显隐零 RPC + 悬停与柱体双向聚焦高亮）
	ui.Row().Key("usage-stacked-legend").Style(
		s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space6), s.Align(s.Center),
	).Children(func() {
		for i, sKey := range sc.Series {
			key := sKey
			seriesIdx := i
			hidden := st.hiddenStacked[key]
			labelFn := func() string {
				return formatSeriesDisplayName(liveMsgs(c), key)
			}
			valStr := formatMetricValue(sc.Metric, sc.Totals[key])
			if sc.Metric != metricSpeed {
				if share, ok := sc.Shares[key]; ok {
					valStr = fmt.Sprintf("%s (%.1f%%)", valStr, share*100)
				}
			}
			buildLegendToggle(
				fmt.Sprintf("usage-leg-%d", i),
				key,
				labelFn,
				valStr,
				func(cur theme.Palette) s.Color { return seriesColorAt(cur, seriesIdx) },
				hidden,
				st.hoveredStackedSeriesSig,
				func() {
					st.hiddenStacked[key] = !st.hiddenStacked[key]
					if st.hoveredStackedSeriesSig.Peek() == key {
						st.hoveredStackedSeriesSig.Set("")
					}
					st.stackedLegendRevSig.Update(func(v uint64) uint64 { return v + 1 })
				},
				func(in bool) {
					if in && !st.hiddenStacked[key] {
						st.hoveredStackedSeriesSig.Set(key)
					} else if !in && st.hoveredStackedSeriesSig.Peek() == key {
						st.hoveredStackedSeriesSig.Set("")
					}
				},
			)
		}
	})
}

func buildStackedPopover(
	r ui.Reader[theme.Palette],
	c *ui.Context,
	sc stackedChart,
	visibleSeries []stackedSeriesItem,
	visibleTotals []float64,
	maxY float64,
	idx int,
	plotEl, areaEl ui.Element,
) {
	b := sc.Buckets[idx]
	breakdown := make([]stackedSegEntry, 0, len(visibleSeries))
	for _, item := range visibleSeries {
		if v := b.Values[item.key]; v > 0 {
			breakdown = append(breakdown, stackedSegEntry{key: item.key, colorIdx: item.colorIdx, value: v})
		}
	}
	slices.SortStableFunc(breakdown, func(x, y stackedSegEntry) int {
		return cmp.Compare(y.value, x.value)
	})
	shown := min(len(breakdown), stackedMaxPopoverRows)

	cw, ch := float32(680), stackedPlotHeight
	areaOffX, areaOffY := float32(56), float32(10)
	areaW, areaH := stackedRefPlotW, float32(166)
	if pb := plotEl.Bounds(); pb.W > 0 && pb.H > 0 {
		cw, ch = pb.W, pb.H
		if ab := areaEl.Bounds(); ab.W > 0 && ab.H > 0 {
			areaOffX = ab.X - pb.X
			areaOffY = ab.Y - pb.Y
			areaW = ab.W
			areaH = ab.H
		}
	}
	slotW := areaW / float32(max(1, len(sc.Buckets)))
	barW := max(float32(4), min(float32(30), slotW*0.68))
	railW := max(float32(4), min(slotW-2, barW+12))
	cx := areaOffX + (float32(idx)+0.5)*slotW
	railLeft := cx - railW*0.5
	railRight := cx + railW*0.5

	const (
		popEstW = float32(204)
		pad     = float32(8)
		gap     = float32(12)
	)
	popEstH := float32(52 + shown*18)
	if len(breakdown) > stackedMaxPopoverRows {
		popEstH += 16
	}
	left := railRight + gap
	if left+popEstW > cw-pad {
		left = railLeft - popEstW - gap
	}
	left = max(pad, min(left, max(pad, cw-popEstW-pad)))

	topFrac := float32(min(1.0, visibleTotals[idx]/max(1e-9, maxY)))
	anchorY := areaOffY + max(float32(14), areaH*(1-topFrac))
	top := anchorY - popEstH*0.5
	top = max(pad, min(top, max(pad, ch-popEstH-pad)))

	buildChartPopover("usage-stacked-popover", left, top, func() {
		ui.Row().Style(
			s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(theme.Space10),
			s.Padding(0, 0, theme.Space4, 0), s.BorderWidth(0, 0, 1, 0),
			s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
		).Children(func() {
			ui.Text(b.Label).Style(
				s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightSemibold), s.NoWrap(true),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
			)
			ui.Text(formatMetricValue(sc.Metric, visibleTotals[idx])).Style(
				s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightSemibold), s.FontFeatures("tnum"), s.NoWrap(true),
				s.TextColor(theme.ColorOf(r, usageToneAccent)),
			)
		})

		if shown > 0 {
			ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
				for ri := range shown {
					entry := breakdown[ri]
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
						ui.Box().Style(
							s.Width(7), s.Height(7), s.Radius(3.5), s.NoShrink(true),
							s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return seriesColorAt(cur, entry.colorIdx) })),
						)
						ui.Text(func() string { return formatSeriesDisplayName(liveMsgs(c), entry.key) }).Style(
							s.FontSize(theme.FontLabel), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
							s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
						)
						ui.Text(formatMetricValue(sc.Metric, entry.value)).Style(
							s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium), s.FontFeatures("tnum"), s.NoWrap(true), s.NoShrink(true),
							s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
						)
					})
				}
				if extra := len(breakdown) - stackedMaxPopoverRows; extra > 0 {
					ui.Text(func() string {
						return fmt.Sprintf("+%d %s", extra, liveMsgs(c).UsageMoreSeriesSuffix())
					}).Style(
						s.FontSize(theme.FontMicro), s.FontFeatures("tnum"),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
					)
				}
			})
		}

		ui.Text(func() string {
			return fmt.Sprintf("%d %s", b.Requests, liveMsgs(c).UsageReqUnit())
		}).Style(
			s.FontSize(theme.FontMicro), s.FontFeatures("tnum"),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
		)
	})
}

func formatSeriesDisplayName(m locales.Messages, key string) string {
	if key == otherSeriesKey {
		return m.UsageOtherSeries()
	}
	if strings.TrimSpace(key) == "" {
		return "unknown"
	}
	return key
}

func buildLegendToggle(
	key, itemKey string,
	labelFn func() string,
	value string,
	colorFn func(theme.Palette) s.Color,
	hidden bool,
	focusKeySig *ui.Signal[string],
	onToggle func(),
	onHover func(in bool),
) {
	r := theme.Reader()
	extra := []s.Attr{
		s.BorderWidth(1),
		s.Dynamic(func() s.Attr {
			cur := r.Get()
			focus := ""
			if focusKeySig != nil {
				focus = focusKeySig.Get()
			}
			isFocused := focus != "" && focus == itemKey && !hidden
			isDimmed := focus != "" && focus != itemKey && !hidden

			bg := cur.Ink.Alpha(0.045)
			borderCol := cur.Ink.Alpha(0)
			if isFocused {
				s0 := seriesColorAt(cur, 0)
				bg = usageCardBg(cur).Mix(s0, 0.10)
				borderCol = s0.Alpha(0.26)
			}
			op := float32(1)
			switch {
			case hidden:
				op = 0.36
			case isDimmed:
				op = 0.45
			}
			return s.Of(
				s.Background(bg),
				s.BorderColor(borderCol),
				s.Opacity(op),
				theme.HoverAttr(cur.Animating || cur.Reduced),
			)
		}),
	}
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        key,
		Label:      labelFn,
		Tone:       primitive.ToneBare,
		Radius:     primitive.RadiusSM,
		Height:     theme.HeightXS,
		Padding:    s.Padding(0, theme.Space8),
		Gap:        theme.Space6,
		Selected:   func() bool { return !hidden },
		ExtraStyle: extra,
		OnClick:    onToggle,
		OnHover:    onHover,
		Children: func(_ primitive.InteractiveState) {
			ui.Box().Style(
				s.Width(8), s.Height(8), s.Radius(4), s.NoShrink(true),
				s.Background(theme.ColorOf(r, colorFn)),
			)
			ui.Text(labelFn).Style(
				s.FontSize(theme.FontLabel), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
			)
			if value != "" {
				ui.Text(value).Style(
					s.FontSize(theme.FontLabel), s.FontFeatures("tnum"), s.NoWrap(true), s.NoShrink(true),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				)
			}
		},
	})
}

// computeNonOverlappingXTicks 根治 30 天等密集柱图的 X 轴末位叠字：
// 首/尾刻度优先保留，中间常规刻度距前一项和末位均需满足 44px 最小安全间距。
func computeNonOverlappingXTicks(ticks []chart.Tick, plotRefW float32) []chart.Tick {
	n := len(ticks)
	if n <= 1 {
		return ticks
	}
	const (
		maxXTicks   = 8
		minLabelGap = float32(44)
	)
	if plotRefW <= 0 {
		plotRefW = stackedRefPlotW
	}
	slotW := plotRefW / float32(n)
	xStep := max(1, (n+maxXTicks-1)/maxXTicks)
	lastCx := float32(n-1)*slotW + slotW*0.5
	lastLabelX := float32(-1e9)
	out := make([]chart.Tick, 0, maxXTicks+1)
	for i, tk := range ticks {
		cx := float32(i)*slotW + slotW*0.5
		isFirst := i == 0
		isLast := i == n-1
		canDrawMid := !isFirst && !isLast && i%xStep == 0 && (cx-lastLabelX >= minLabelGap) && (lastCx-cx >= minLabelGap)
		canDrawLast := isLast && (isFirst || cx-lastLabelX >= minLabelGap)
		if isFirst || canDrawMid || canDrawLast {
			out = append(out, tk)
			lastLabelX = cx
		}
	}
	return out
}
