// render_chart_interactive.go 实现原生 Chart（bar/line/area/pie）的柔和 Satin 绘制、
// 稳态 0fps 入场动画与悬停交互联动（严格遵循 MyGo 1.0 Draw 零 Signal.Get 与 ReduceMotion 瞬切契约）。
package nativeui

import (
	"fmt"
	"math"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"

	"plume/internal/ui/tokens/theme"
)

// chartEaseOut 以三次缓出近似 cubic-bezier(0.22, 1, 0.36, 1)，零额外跨包依赖且落定柔和。
func chartEaseOut(u float32) float32 {
	if u <= 0 {
		return 0
	}
	if u >= 1 {
		return 1
	}
	inv := 1 - u
	return 1 - inv*inv*inv
}

const (
	chartBarEnterDuration  = 320 * time.Millisecond
	chartLineEnterDuration = 380 * time.Millisecond
	chartPieEnterDuration  = 380 * time.Millisecond
)

type barHoverSlot struct {
	bucket int
	series int
}

// newChartEntranceLoop 为原生图表提供单次 0→1 入场缓动进度读取器：
// 减弱动效开启时直接停在 1.0 且零帧循环；播放完毕达 1.0 立即返回 false 停钟（稳态严格 0fps）。
// 进度由主线程局部普通 float32 持有，Draw 回调读取零 Signal.Get()，避免订阅泄漏。
func newChartEntranceLoop(el ui.Element, dur time.Duration, isReduced func() bool) func() float32 {
	if dur <= 0 || (isReduced != nil && ui.Untrack(isReduced)) {
		return func() float32 { return 1 }
	}
	progress := float32(0)
	var elapsed time.Duration
	// 因为 MyGo 1.0 OnFrame 返回 false 即永久停钟，所以此处单次创建并在收敛后返回 false 保障稳态 0fps。
	ui.OnFrame(func(f ui.Frame) bool {
		if isReduced != nil && ui.Untrack(isReduced) {
			progress = 1
			el.Repaint()
			return false
		}
		if f.Delta > 0 {
			elapsed += f.Delta
		}
		u := float32(elapsed.Seconds() / dur.Seconds())
		if u >= 1 {
			progress = 1
			el.Repaint()
			return false
		}
		progress = chartEaseOut(u)
		el.Repaint()
		return true
	})
	return func() float32 { return progress }
}

func chartHighlightColor(col s.Color, darkMix float32) s.Color {
	// 浅色下保持原色饱和度（仅极微提亮 5% 避免泛白发粉），暗色下轻提亮 10%，搭配其余项淡化突出焦点。
	return col.MixOklab(s.RGB(255, 255, 255), theme.Lerp(0.05, 0.10, darkMix))
}

func formatChartPointSummary(xLabel string, yKeys []string, seriesVals [][]float64, idx int, unit string) string {
	if idx < 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(xLabel)
	for si, yk := range yKeys {
		if idx >= len(seriesVals[si]) {
			continue
		}
		b.WriteString(" · ")
		if len(yKeys) > 1 {
			b.WriteString(yk)
			b.WriteString(": ")
		}
		b.WriteString(formatAny(seriesVals[si][idx]))
		b.WriteString(unit)
	}
	return b.String()
}

func drawVerticalDashedGuide(painter *ui.Painter, x, y0, y1 float32, col s.Color) {
	const dashLen float32 = 4
	const gapLen float32 = 3
	for y := y0; y < y1; y += dashLen + gapLen {
		endY := min(y+dashLen, y1)
		painter.Line(x, y, x, endY, 1, col)
	}
}

func renderCartesianChartNative(
	pal ui.Reader[theme.Palette],
	key, kind, title string,
	xLabels, yKeys []string,
	seriesVals [][]float64,
	minVal, maxVal float64,
	unit string,
	height float32,
	isReduced func() bool,
	hoverReadout *ui.Signal[string],
) {
	xScale := chart.NewBand(xLabels...).Padding(0.25, 0.1)
	yScale := chart.NewLinear(min(minVal, 0), maxVal).Nice(4)
	if unit != "" {
		yScale.Format = func(v float64) string { return formatAny(math.Round(v*100)/100) + unit }
	}
	xTicks := xScale.Ticks()
	if len(xTicks) > 8 {
		step := (len(xTicks) + 6) / 7
		filtered := make([]chart.Tick, 0, 8)
		for i := 0; i < len(xTicks); i += step {
			filtered = append(filtered, xTicks[i])
		}
		xTicks = filtered
	}
	yTicks := yScale.Ticks(4)
	faintCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })
	axes := chart.Axes{
		Left:   yTicks,
		Bottom: xTicks,
		Gap:    theme.Space8,
		Label: func(_ chart.Side, t chart.Tick) {
			ui.Text(t.Label).Style(s.FontSize(theme.FontMicro), s.FontFeatures("tnum"), s.TextColor(faintCol), s.NoWrap(true))
		},
	}

	chart.Plot(axes, func(area ui.Element) {
		theme.RepaintOn(area, pal)
		if kind == "line" || kind == "area" {
			renderLineAreaPlot(area, pal, title, kind, xScale, yScale, yTicks, xLabels, yKeys, seriesVals, unit, isReduced, hoverReadout)
			return
		}
		renderBarPlot(area, pal, xScale, yScale, yTicks, xLabels, yKeys, seriesVals, unit, isReduced, hoverReadout)
	}).Key(key+"-plot").Style(s.Width(s.Fill), s.Height(height))
}

func renderLineAreaPlot(
	area ui.Element,
	pal ui.Reader[theme.Palette],
	title, kind string,
	xScale chart.Band,
	yScale chart.Linear,
	yTicks []chart.Tick,
	xLabels, yKeys []string,
	seriesVals [][]float64,
	unit string,
	isReduced func() bool,
	hoverReadout *ui.Signal[string],
) {
	xs := make([]float32, len(xLabels))
	for i := range xLabels {
		xs[i] = xScale.At(i)
	}
	ysBySeries := make([][]float32, len(seriesVals))
	for si, vals := range seriesVals {
		ys := make([]float32, len(vals))
		for i, v := range vals {
			ys[i] = yScale.At(v)
		}
		ysBySeries[si] = ys
	}

	selIdx := ui.NewSignal(-1)
	chart.Select(area, chart.Selection{
		Index: selIdx,
		Xs:    func() []float32 { return xs },
		Label: title,
		Describe: func(i int) string {
			if i < 0 || i >= len(xLabels) {
				return ""
			}
			return formatChartPointSummary(xLabels[i], yKeys, seriesVals, i, unit)
		},
	})
	firstSel := true
	ui.Watch(selIdx.Get, func(curIdx, _ int) {
		if firstSel {
			firstSel = false
			return
		}
		if curIdx >= 0 && curIdx < len(xLabels) {
			hoverReadout.Set(formatChartPointSummary(xLabels[curIdx], yKeys, seriesVals, curIdx, unit))
		} else {
			hoverReadout.Set("")
		}
		area.Repaint()
	})

	readProg := newChartEntranceLoop(area, chartLineEnterDuration, isReduced)
	area.Draw(func(painter *ui.Painter, rect ui.Rect) {
		cur := pal.Peek()
		colors := chartSeriesColors(cur)
		for _, tk := range yTicks {
			yy := chart.Y(rect, tk.At)
			painter.Line(rect.X, yy, rect.X+rect.W, yy, 1, cur.LineSoft)
		}
		prog := readProg()
		// 仅使用纯 GPU 矩形 scissor Clip 从左到右平滑揭示曲线与面积（零 ClipMask），曲率全程零抖动。
		revealW := rect.W * prog
		if revealW > 0.5 {
			clipRect := ui.Rect{X: rect.X - 4, Y: rect.Y - 8, W: revealW + 8, H: rect.H + 16}
			painter.Clip(clipRect, 0, func() {
				for si, ys := range ysBySeries {
					col := colors[si%len(colors)]
					if kind == "area" {
						painter.FillPath(chart.Area(rect, xs, nil, ys, chart.CurveMonotone), col.Alpha(theme.Lerp(0.16, 0.24, cur.DarkMix)))
					}
					painter.StrokePath(chart.Line(rect, xs, ys, chart.CurveMonotone), 2.2, col)
				}
			})
		}

		if idx := selIdx.Peek(); idx >= 0 && idx < len(xs) && prog > 0.05 {
			gx := chart.X(rect, xs[idx])
			drawVerticalDashedGuide(painter, gx, rect.Y, rect.Y+rect.H, cur.InkFaint.Alpha(0.55))
			for si, ys := range ysBySeries {
				if idx >= len(ys) {
					continue
				}
				col := colors[si%len(colors)]
				py := chart.Y(rect, ys[idx])
				// 三层圆润节点：外圈柔光晕 + 卡片底色净边 + 饱和中心圆点。
				painter.Fill(ui.Rect{X: gx - 8, Y: py - 8, W: 16, H: 16}, col.Alpha(0.22), 8)
				painter.Fill(ui.Rect{X: gx - 5, Y: py - 5, W: 10, H: 10}, cur.Card, 5)
				painter.Fill(ui.Rect{X: gx - 3.5, Y: py - 3.5, W: 7, H: 7}, col, 3.5)
			}
		}
	})
}

func renderBarPlot(
	area ui.Element,
	pal ui.Reader[theme.Palette],
	xScale chart.Band,
	yScale chart.Linear,
	yTicks []chart.Tick,
	xLabels, yKeys []string,
	seriesVals [][]float64,
	unit string,
	isReduced func() bool,
	hoverReadout *ui.Signal[string],
) {
	hoveredSig := ui.NewSignal(barHoverSlot{bucket: -1, series: -1})
	firstHover := true
	ui.Watch(hoveredSig.Get, func(curSlot, _ barHoverSlot) {
		if firstHover {
			firstHover = false
			return
		}
		if curSlot.bucket >= 0 && curSlot.bucket < len(xLabels) && curSlot.series >= 0 && curSlot.series < len(yKeys) {
			tip := fmt.Sprintf("%s · %s: %s%s", xLabels[curSlot.bucket], yKeys[curSlot.series], formatAny(seriesVals[curSlot.series][curSlot.bucket]), unit)
			hoverReadout.Set(tip)
		} else {
			hoverReadout.Set("")
		}
		area.Repaint()
	})

	readProg := newChartEntranceLoop(area, chartBarEnterDuration, isReduced)
	nSeries := float32(max(1, len(seriesVals)))
	nBuckets := len(xLabels)

	area.Draw(func(painter *ui.Painter, rect ui.Rect) {
		cur := pal.Peek()
		colors := chartSeriesColors(cur)
		for _, tk := range yTicks {
			yy := chart.Y(rect, tk.At)
			painter.Line(rect.X, yy, rect.X+rect.W, yy, 1, cur.LineSoft)
		}
		prog := readProg()
		hov := hoveredSig.Peek()
		hasHover := hov.bucket >= 0
		baseY := chart.Y(rect, yScale.At(0))

		if hasHover && hov.bucket < nBuckets {
			band := xScale.Band(hov.bucket)
			rx0 := chart.X(rect, band.Lo) - 4
			rx1 := chart.X(rect, band.Hi) + 4
			railCol := colors[0].Alpha(theme.Lerp(0.07, 0.13, cur.DarkMix))
			painter.Fill(ui.Rect{X: rx0, Y: rect.Y, W: max(4, rx1-rx0), H: rect.H}, railCol, 6)
		}

		for i := range nBuckets {
			band := xScale.Band(i)
			subW := (band.Hi - band.Lo) / nSeries
			// 列间轻量错峰（总错峰封顶在进度 0.35 内），到达 1.0 时全列同步收敛落定。
			colProg := prog
			if prog < 1 && nBuckets > 1 {
				delay := float32(i) / float32(nBuckets-1) * 0.32
				colProg = min(float32(1), max(float32(0), (prog-delay)/(1-delay)))
			}
			for si, vals := range seriesVals {
				sp := chart.Span{Lo: band.Lo + float32(si)*subW, Hi: band.Lo + float32(si+1)*subW - 0.004}
				if sp.Hi <= sp.Lo {
					sp.Hi = sp.Lo + subW
				}
				x0 := chart.X(rect, sp.Lo)
				x1 := chart.X(rect, sp.Hi)
				w := max(float32(2), x1-x0)
				targetY := chart.Y(rect, yScale.At(vals[i]))
				curY := baseY + (targetY-baseY)*colProg
				top := min(baseY, curY)
				h := float32(math.Abs(float64(curY - baseY)))
				if h < 0.5 {
					continue
				}
				col := colors[si%len(colors)]
				isSelf := hasHover && hov.bucket == i && hov.series == si
				if isSelf {
					col = chartHighlightColor(col, cur.DarkMix)
					x0 -= 1
					w += 2
				} else if hasHover {
					col = col.Alpha(0.32)
				}
				rad := min(float32(3.5), min(w*0.45, h*0.5))
				radii := [4]float32{rad, rad, 0, 0}
				if vals[i] < 0 {
					radii = [4]float32{0, 0, rad, rad}
				}
				painter.FillRadii(ui.Rect{X: x0, Y: top, W: w, H: h}, radii, col)
			}
		}
	})

	// 为每根柱子挂载透明命中槽：零绘制开销，既承接精准 OnHover 交互高亮，又完整保留原生 Tooltip。
	fullY := chart.Span{Lo: 0, Hi: 1}
	for i := range nBuckets {
		band := xScale.Band(i)
		subW := (band.Hi - band.Lo) / nSeries
		for si, vals := range seriesVals {
			bIdx, sIdx := i, si
			sp := chart.Span{Lo: band.Lo + float32(si)*subW, Hi: band.Lo + float32(si+1)*subW - 0.004}
			if sp.Hi <= sp.Lo {
				sp.Hi = sp.Lo + subW
			}
			tip := fmt.Sprintf("%s · %s: %s%s", xLabels[i], yKeys[si], formatAny(vals[i]), unit)
			chart.Rect(sp, fullY).Tooltip(tip).OnHover(func(in bool) {
				if in {
					hoveredSig.Set(barHoverSlot{bucket: bIdx, series: sIdx})
				} else if cur := hoveredSig.Peek(); cur.bucket == bIdx && cur.series == sIdx {
					hoveredSig.Set(barHoverSlot{bucket: -1, series: -1})
				}
			})
		}
	}
}

func renderPieChartNative(
	pal ui.Reader[theme.Palette],
	key string,
	labels []string,
	values []float64,
	unit string,
	height float32,
	isReduced func() bool,
	hoverReadout *ui.Signal[string],
) {
	safeVals := make([]float64, len(values))
	total := 0.0
	for i, v := range values {
		if !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0 {
			safeVals[i] = v
			total += v
		}
	}
	slices := chart.Pie(safeVals, 0.022)
	displayTotal := total
	if total <= 0 || math.IsNaN(total) || math.IsInf(total, 0) {
		total = 1
		displayTotal = 0
	}
	ringDim := min(height, 184)
	inkCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })
	mutedCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })
	hoveredIdx := ui.NewSignal(-1)

	ui.Row().Key(key+"-pie").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space20), s.Wrap(true)).Children(func() {
		pie := ui.Box().Style(s.Width(ringDim), s.Height(ringDim), s.NoShrink(true))
		theme.RepaintOn(pie, pal)
		firstPieHover := true
		ui.Watch(hoveredIdx.Get, func(idx, _ int) {
			if firstPieHover {
				firstPieHover = false
				return
			}
			if idx >= 0 && idx < len(labels) {
				pct := int(math.Round(max(0.0, safeVals[idx]) / total * 100))
				hoverReadout.Set(fmt.Sprintf("%s · %s%s (%d%%)", labels[idx], formatAny(safeVals[idx]), unit, pct))
			} else {
				hoverReadout.Set("")
			}
			pie.Repaint()
		})

		pie.OnPointer(func(e ui.PointerEvent) {
			b := pie.Bounds()
			if b.W <= 0 || b.H <= 0 {
				return
			}
			outer := min(b.W, b.H) * 0.42
			inner := outer * 0.64
			dx := e.X - b.W/2
			dy := e.Y - b.H/2
			if idx, ok := chart.SliceAt(slices, dx, dy, inner*0.85, outer*1.12); ok {
				if hoveredIdx.Peek() != idx {
					hoveredIdx.Set(idx)
				}
			} else if hoveredIdx.Peek() != -1 {
				hoveredIdx.Set(-1)
			}
		}).OnHover(func(in bool) {
			if !in && hoveredIdx.Peek() != -1 {
				hoveredIdx.Set(-1)
			}
		})

		readProg := newChartEntranceLoop(pie, chartPieEnterDuration, isReduced)
		pie.Draw(func(painter *ui.Painter, rect ui.Rect) {
			cur := pal.Peek()
			colors := chartSeriesColors(cur)
			cx, cy := rect.X+rect.W/2, rect.Y+rect.H/2
			outer := min(rect.W, rect.H) * 0.42
			inner := outer * 0.64
			prog := readProg()
			sweepEnd := float64(prog) * 2 * math.Pi
			hov := hoveredIdx.Peek()

			// 用闭合圆环描边绘制柔和底层轨道（避开 chart.Sector 2π 整圆退化），使扇区间隙自然透出柔灰底轨而非深暗硬缝。
			midR := (inner + outer) * 0.5
			trackCol := cur.Card.MixOklab(cur.Ink, theme.Lerp(0.07, 0.11, cur.DarkMix))
			painter.StrokePath((&ui.Path{}).Circle(cx, cy, midR), outer-inner, trackCol)

			for i, sl := range slices {
				if sl.Start >= sweepEnd {
					continue
				}
				vis := sl
				if vis.End > sweepEnd {
					vis.End = sweepEnd
				}
				if vis.End-vis.Start <= 1e-4 {
					continue
				}
				col := colors[i%len(colors)]
				if cur.DarkMix > 0 {
					col = col.MixOklab(cur.Card, theme.Lerp(0, 0.08, cur.DarkMix))
				}
				sOuter := outer
				if hov >= 0 {
					if hov == i {
						col = chartHighlightColor(col, cur.DarkMix)
						// 固定内径、同心平滑外扩 4.5px，聚焦醒目且消除内壁月牙裂缝。
						sOuter = outer + 4.5
					} else {
						col = col.Alpha(0.28)
					}
				}
				painter.FillPath(chart.Sector(cx, cy, inner, sOuter, vis), col)
			}

			// 环心动态文字：悬停时显示当前项数值与占比，静息态显示合计值。
			valStr := formatAny(displayTotal) + unit
			subStr := ""
			if hov >= 0 && hov < len(labels) {
				pct := int(math.Round(max(0.0, safeVals[hov]) / total * 100))
				valStr = fmt.Sprintf("%d%%", pct)
				subStr = labels[hov]
				if len([]rune(subStr)) > 7 {
					subStr = string([]rune(subStr)[:6]) + "…"
				}
			}
			valLay := painter.ShapeText(valStr, s.Of(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightSemibold), s.FontFeatures("tnum")), 0)
			if subStr == "" {
				painter.Text(valLay, cx-valLay.Width/2, cy-valLay.Height/2, cur.Ink)
				return
			}
			subLay := painter.ShapeText(subStr, s.Of(s.FontSize(theme.FontMicro)), 0)
			totalH := valLay.Height + subLay.Height + 1
			painter.Text(valLay, cx-valLay.Width/2, cy-totalH/2, cur.Ink)
			painter.Text(subLay, cx-subLay.Width/2, cy-totalH/2+valLay.Height+1, cur.InkMuted)
		})

		ui.Column().Style(s.Grow(1), s.MinWidth(120), s.Gap(theme.Space4)).Children(func() {
			for i, lbl := range labels {
				idx := i
				pct := int(math.Round(max(0.0, safeVals[i]) / total * 100))
				row := ui.Row().Style(
					s.Align(s.Center), s.Gap(theme.Space8), s.Padding(3, 6), s.Radius(6),
					s.Dynamic(func() s.Attr {
						cur := pal.Get()
						hov := hoveredIdx.Get()
						// 必须显式传入 set=true 的零透明度色（而非零值 s.Color{}），
						// 否则 MyGo Transition(Colors:true) 在移出时不会把背景色归零导致悬停底色残留。
						bg := cur.Accent.Alpha(0)
						op := float32(1)
						if hov >= 0 {
							if hov == idx {
								bg = cur.Accent.Alpha(theme.Lerp(0.09, 0.16, cur.DarkMix))
							} else {
								op = 0.45
							}
						}
						return s.Of(s.Background(bg), s.Opacity(op), theme.HoverAttr(cur.Animating))
					}),
				).OnHover(func(in bool) {
					if in {
						hoveredIdx.Set(idx)
					} else if hoveredIdx.Peek() == idx {
						hoveredIdx.Set(-1)
					}
				})
				row.Children(func() {
					ui.Box().Style(s.Width(9), s.Height(9), s.Radius(4.5), s.Background(chartSeriesColorOf(pal, idx)), s.NoShrink(true))
					ui.Text(lbl).Style(s.FontSize(theme.FontSmall), s.TextColor(inkCol), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
					ui.Text(fmt.Sprintf("%s%s (%d%%)", formatAny(safeVals[idx]), unit, pct)).Style(
						s.FontSize(theme.FontCaption), s.FontFeatures("tnum"), s.TextColor(mutedCol), s.SingleLine(true),
					)
				})
			}
		})
	})
}
