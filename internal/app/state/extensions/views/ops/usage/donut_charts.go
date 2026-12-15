// donut_charts.go 复用 mygo/ui/chart (Pie + Sector + SliceAt) 绘制 10 类 Token 构成环图与 4 段耗时构成环图，
// 支持顺时针 420ms 展开动效、扇区径向突出、图例双向悬停联动与环心数值动态切换。
package usage

import (
	"fmt"
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"

	"plume/internal/ui/tokens/theme"
)

const (
	donutSize          = float32(132)
	donutMidRadius     = float32(47)
	donutBaseStrokeW   = float32(17)
	donutActiveStrokeW = float32(22)
	donutSweepDuration = 420 * time.Millisecond
)

type donutSliceSpec struct {
	key          string
	labelFn      func() string
	value        float64
	formattedVal string
	colorFn      func(theme.Palette) s.Color
}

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
		s.Padding(14, 16), s.Gap(theme.Space12), s.BorderWidth(1),
		usageCardStyle(r),
	).Children(func() {
		ui.Row().Key("usage-token-donut-hdr").Style(
			s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(theme.Space6),
		).Children(func() {
			ui.Text(func() string { return liveMsgs(c).UsageTokenPartsTitle() }).Style(
				s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightSemibold),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				s.Grow(1), s.MinWidth(0),
			)
			ui.Row().Key("usage-input-cache-shares").Style(s.Wrap(true), s.Align(s.Center), s.Gap(5)).Children(func() {
				buildSoftBadge("usage-cache-share-badge", func() string {
					_ = st.reportRevSig.Get()
					return fmt.Sprintf("%s %.1f%%", liveMsgs(c).UsageCacheReadShare(), st.report.TokenParts.CacheInputShare*100)
				}, softBadgeSuccess)
				buildSoftBadge("usage-cache-write-badge", func() string {
					_ = st.reportRevSig.Get()
					return fmt.Sprintf("%s %.1f%%", liveMsgs(c).UsageCacheWriteShare(), st.report.TokenParts.CacheWriteShare*100)
				}, softBadgeInfo)
				buildSoftBadge("usage-uncached-input-badge", func() string {
					_ = st.reportRevSig.Get()
					return fmt.Sprintf("%s %.1f%%", liveMsgs(c).UsageUncachedInputShare(), st.report.TokenParts.UncachedInputShare*100)
				}, softBadgeNeutral)
			})
		})

		ui.DynamicOn(st.tokenLegendRevSig.Get, func(uint64) {
			tb := st.report.TokenParts
			active := make([]donutSliceSpec, 0, len(tb.Slices))
			var visibleTotal float64
			for i, sl := range tb.Slices {
				if st.hiddenTokenParts[sl.Key] || sl.Value <= 0 {
					continue
				}
				key := sl.Key
				idx := i
				active = append(active, donutSliceSpec{
					key:          key,
					labelFn:      func() string { return tokenPartLabel(liveMsgs(c), key) },
					value:        sl.Value,
					formattedVal: formatCompactFloat(sl.Value),
					colorFn:      func(cur theme.Palette) s.Color { return seriesColorAt(cur, idx) },
				})
				visibleTotal += sl.Value
			}

			ui.Row().Key("usage-token-donut-body").Style(
				s.Width(s.Fill), s.Gap(14), s.Align(s.Center),
			).Children(func() {
				drawInteractiveDonut(
					r, c, "usage-token-ring", active,
					formatCompactFloat(visibleTotal),
					st.hoveredTokenKeySig,
					st.lastRevealInstant,
				)
				ui.Column().Key("usage-token-legend").Style(
					s.Grow(1), s.MinWidth(0), s.Gap(3),
				).Children(func() {
					for i, sl := range tb.Slices {
						key := sl.Key
						idx := i
						hasVal := sl.Value > 0
						valStr := fmt.Sprintf("%s (%.0f%%)", formatCompactFloat(sl.Value), math.Round(sl.Share*100))
						buildLegendToggle(
							"usage-tp-"+key,
							key,
							func() string { return tokenPartLabel(liveMsgs(c), key) },
							valStr,
							func(cur theme.Palette) s.Color { return seriesColorAt(cur, idx) },
							st.hiddenTokenParts[key],
							st.hoveredTokenKeySig,
							func() {
								st.hiddenTokenParts[key] = !st.hiddenTokenParts[key]
								if st.hoveredTokenKeySig.Peek() == key {
									st.hoveredTokenKeySig.Set("")
								}
								st.tokenLegendRevSig.Update(func(v uint64) uint64 { return v + 1 })
							},
							func(in bool) {
								if in && hasVal && !st.hiddenTokenParts[key] {
									st.hoveredTokenKeySig.Set(key)
								} else if !in && st.hoveredTokenKeySig.Peek() == key {
									st.hoveredTokenKeySig.Set("")
								}
							},
						)
					}
				})
			})
		})
	})
}

func buildTimingDonut(st *usageViewState, c *ui.Context) {
	r := theme.Reader()

	ui.Column().Key("usage-timing-donut-card").Style(
		s.Grow(1), s.Basis(280), s.MinWidth(280),
		s.Padding(14, 16), s.Gap(theme.Space12), s.BorderWidth(1),
		usageCardStyle(r),
	).Children(func() {
		ui.Text(func() string { return liveMsgs(c).UsageTimingTitle() }).Style(
			s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightSemibold),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
		)

		ui.DynamicOn(st.timingLegendRevSig.Get, func(uint64) {
			tm := st.report.Timing
			active := make([]donutSliceSpec, 0, len(tm.Slices))
			var visibleTotal float64
			for i, sl := range tm.Slices {
				if st.hiddenTiming[sl.Key] || sl.Value <= 0 {
					continue
				}
				key := sl.Key
				idx := i
				active = append(active, donutSliceSpec{
					key:          key,
					labelFn:      func() string { return timingStageLabel(liveMsgs(c), key) },
					value:        sl.Value,
					formattedVal: formatDurationMS(int64(math.Round(sl.Value))),
					colorFn:      func(cur theme.Palette) s.Color { return timingStageColorAt(cur, idx) },
				})
				visibleTotal += sl.Value
			}

			ui.Row().Key("usage-timing-donut-body").Style(
				s.Width(s.Fill), s.Gap(14), s.Align(s.Center),
			).Children(func() {
				drawInteractiveDonut(
					r, c, "usage-timing-ring", active,
					formatDurationMS(int64(math.Round(visibleTotal))),
					st.hoveredTimingKeySig,
					st.lastRevealInstant,
				)
				ui.Column().Key("usage-timing-legend").Style(
					s.Grow(1), s.MinWidth(0), s.Gap(3),
				).Children(func() {
					for i, sl := range tm.Slices {
						key := sl.Key
						idx := i
						hasVal := sl.Value > 0
						valStr := fmt.Sprintf("%s (%.0f%%)", formatDurationMS(int64(math.Round(sl.Value))), math.Round(sl.Share*100))
						buildLegendToggle(
							"usage-tm-"+key,
							key,
							func() string { return timingStageLabel(liveMsgs(c), key) },
							valStr,
							func(cur theme.Palette) s.Color { return timingStageColorAt(cur, idx) },
							st.hiddenTiming[key],
							st.hoveredTimingKeySig,
							func() {
								st.hiddenTiming[key] = !st.hiddenTiming[key]
								if st.hoveredTimingKeySig.Peek() == key {
									st.hoveredTimingKeySig.Set("")
								}
								st.timingLegendRevSig.Update(func(v uint64) uint64 { return v + 1 })
							},
							func(in bool) {
								if in && hasVal && !st.hiddenTiming[key] {
									st.hoveredTimingKeySig.Set(key)
								} else if !in && st.hoveredTimingKeySig.Peek() == key {
									st.hoveredTimingKeySig.Set("")
								}
							},
						)
					}
				})
			})
		})

		// 底栏统计徽标（零多余横分割线，与卡片内间距自然留白对齐）
		ui.Row().Key("usage-timing-meta").Style(
			s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space8), s.Padding(2, 0, 0, 0),
		).Children(func() {
			buildSoftBadge("usage-meta-sessions", func() string {
				_ = st.reportRevSig.Get()
				tm := st.report.Timing
				return fmt.Sprintf("%s %d (%d)", liveMsgs(c).UsageStatSessions(), tm.SessionCount, tm.ArchivedSessions)
			}, softBadgeNeutral)
			buildSoftBadge("usage-meta-turns", func() string {
				_ = st.reportRevSig.Get()
				return fmt.Sprintf("%s %d", liveMsgs(c).UsageStatTurns(), st.report.Timing.TotalTurns)
			}, softBadgeNeutral)
			buildSoftBadge("usage-meta-tools", func() string {
				_ = st.reportRevSig.Get()
				return fmt.Sprintf("%s %d", liveMsgs(c).UsageStatTools(), st.report.Timing.TotalTools)
			}, softBadgeNeutral)
		})
	})
}

func drawInteractiveDonut(
	r ui.Reader[theme.Palette],
	c *ui.Context,
	key string,
	specs []donutSliceSpec,
	defaultVal string,
	hoveredKeySig *ui.Signal[string],
	instant bool,
) {
	values := make([]float64, len(specs))
	specByKey := make(map[string]donutSliceSpec, len(specs))
	total := 0.0
	for i, sp := range specs {
		values[i] = sp.value
		specByKey[sp.key] = sp
		total += sp.value
	}
	padAngle := float64(1.8 / donutMidRadius)
	if len(values) <= 1 {
		padAngle = 0
	}
	pieSlices := chart.Pie(values, padAngle)

	box := ui.Box().Key(key).Style(
		s.Width(donutSize), s.Height(donutSize), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center),
		s.Cursor(theme.ControlCursor()),
	)
	theme.RepaintOn(box, r)

	firstHoverWatch := true
	ui.Watch(hoveredKeySig.Get, func(_, _ string) {
		if firstHoverWatch {
			firstHoverWatch = false
			return
		}
		box.Repaint()
	})

	box.OnPointerMove(func(px, py float32) {
		b := box.Bounds()
		if b.W <= 0 || b.H <= 0 || len(pieSlices) == 0 {
			return
		}
		scale := min(b.W, b.H) / donutSize
		inner := (donutMidRadius - donutBaseStrokeW*0.5) * scale
		outer := (donutMidRadius + donutBaseStrokeW*0.5) * scale
		dx := px - b.W*0.5
		dy := py - b.H*0.5
		if idx, ok := chart.SliceAt(pieSlices, dx, dy, inner*0.85, outer*1.16); ok && idx >= 0 && idx < len(specs) {
			if k := specs[idx].key; hoveredKeySig.Peek() != k {
				hoveredKeySig.Set(k)
			}
		} else if hoveredKeySig.Peek() != "" {
			hoveredKeySig.Set("")
		}
	})
	box.OnHover(func(in bool) {
		if !in && hoveredKeySig.Peek() != "" {
			hoveredKeySig.Set("")
		}
	})

	readProg := startEntranceProgress(box, donutSweepDuration, instant, theme.ReducedOf(r))

	box.Draw(func(pt *ui.Painter, rect ui.Rect) {
		cur := r.Peek()
		cx, cy := rect.X+rect.W*0.5, rect.Y+rect.H*0.5
		scale := min(rect.W, rect.H) / donutSize
		midR := donutMidRadius * scale
		baseW := donutBaseStrokeW * scale
		inner := (donutMidRadius - donutBaseStrokeW*0.5) * scale
		outer := (donutMidRadius + donutBaseStrokeW*0.5) * scale
		activeOuter := inner + donutActiveStrokeW*scale

		// 用闭合圆环描边绘制柔和底层轨道，避免 chart.Sector 2π 整圆退化并在间隙透出浅灰底轨。
		pt.StrokePath((&ui.Path{}).Circle(cx, cy, midR), baseW, cur.Ink.Alpha(0.08))

		sweepEnd := float64(usageEaseOut(readProg())) * 2 * math.Pi
		hovKey := hoveredKeySig.Peek()
		_, hasFocus := specByKey[hovKey]

		for i, sl := range pieSlices {
			if sl.End <= sl.Start || sl.Start >= sweepEnd {
				continue
			}
			vis := sl
			if vis.End > sweepEnd {
				vis.End = sweepEnd
			}
			if vis.End-vis.Start <= 1e-4 {
				continue
			}
			col := specs[i].colorFn(cur)
			sOuter := outer
			if hasFocus {
				if specs[i].key == hovKey {
					col = usageHighlightColor(col, cur.DarkMix)
					sOuter = activeOuter
				} else {
					col = col.Alpha(0.26)
				}
			}
			pt.FillPath(chart.Sector(cx, cy, inner, sOuter, vis), col)
		}
	})

	// 环心采用 PassThrough 响应式文本，既不抢占扇区指针命中，又保留完整可访问性与无头断言可见性。
	box.Children(func() {
		ui.Column().PassThrough(true).Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(1)).Children(func() {
			ui.Text(func() string {
				if k := hoveredKeySig.Get(); k != "" {
					if sp, ok := specByKey[k]; ok {
						return sp.formattedVal
					}
				}
				return defaultVal
			}).Style(
				s.FontSize(theme.FontControl), s.FontWeight(theme.WeightSemibold),
				s.FontFeatures("tnum"), s.NoWrap(true),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
			)
			ui.Text(func() string {
				if k := hoveredKeySig.Get(); k != "" {
					if sp, ok := specByKey[k]; ok {
						pct := 0
						if total > 0 {
							pct = int(math.Round(sp.value / total * 100))
						}
						return fmt.Sprintf("%s · %d%%", truncateLabel(sp.labelFn(), 6), pct)
					}
				}
				return liveMsgs(c).UsageDonutTotal()
			}).Style(
				s.FontSize(9.5), s.FontWeight(theme.WeightMedium), s.FontFeatures("tnum"), s.NoWrap(true),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
			)
		})
	})
}
