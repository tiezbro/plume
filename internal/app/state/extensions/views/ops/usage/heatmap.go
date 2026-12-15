// heatmap.go 自绘 53 周按天活动热力图：清透 5 档靛蓝梯度、双语月份刻度、按周错峰淡入、
// 悬停 1.24 倍中心微缩放、防遮挡智能毛玻璃浮窗、顶栏读数及 L0–L4 本地层级筛选。
package usage

import (
	"fmt"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/theme"
)

const (
	heatmapCellFadeDuration = 160 * time.Millisecond
	heatmapMaxWeekStagger   = 48 * time.Millisecond
	heatmapCellRadius       = float32(2.2)
	heatmapHoverScale       = float32(1.24)
)

type shapedMonthLabel struct {
	week int
	draw func(pt *ui.Painter, x, y float32, col s.Color)
}

type heatmapGeom struct {
	topMonthH float32
	cellSize  float32
	gap       float32
	step      float32
	originX   float32
	originY   float32
}

// computeHeatmapGeom 按 10×10 格子与 2.5px 间隙比例（cell:gap = 4:1）统一计算绘制与命中几何，
// 确保格子严格正方形且悬停命中与真实格框像素级对齐。
func computeHeatmapGeom(rect ui.Rect, weeks int) (heatmapGeom, bool) {
	const (
		topMonthH    = float32(16)
		refCell      = float32(10)
		refGap       = float32(2.5)
		cellFraction = refCell / (refCell + refGap)
	)
	if weeks <= 0 || rect.W <= 0 || rect.H <= topMonthH {
		return heatmapGeom{}, false
	}
	availH := max(float32(14), rect.H-topMonthH)
	stepW := rect.W / (float32(weeks-1) + cellFraction)
	stepH := availH / (6 + cellFraction)
	step := min(stepW, stepH)
	if step < 3 {
		step = 3
	}
	cellSize := step * cellFraction
	return heatmapGeom{
		topMonthH: topMonthH,
		cellSize:  cellSize,
		gap:       step - cellSize,
		step:      step,
		originX:   rect.X,
		originY:   rect.Y + topMonthH,
	}, true
}

func buildHeatmapCard(st *usageViewState, c *ui.Context) {
	r := theme.Reader()
	var cardEl, canvasEl ui.Element

	cardEl = ui.Column().Key("usage-heatmap-card").Style(
		s.Width(s.Fill), s.Position(s.Relative),
		s.Padding(14, 16), s.Gap(theme.Space10), s.BorderWidth(1),
		usageCardStyle(r),
	)
	cardEl.Children(func() {
		ui.Row().Key("usage-heatmap-hdr").Style(
			s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8), s.Wrap(true),
		).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space2)).Children(func() {
				ui.Text(func() string { return liveMsgs(c).UsageHeatmapTitle() }).Style(
					s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightSemibold),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				)
				ui.Text(func() string { return liveMsgs(c).UsageHeatmapNote() }).Style(
					s.FontSize(theme.FontMicro),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				)
			})
			ui.Text(func() string {
				_ = st.reportRevSig.Get()
				idx := st.hoveredHeatSig.Get()
				hm := st.report.Heatmap
				if idx < 0 || idx >= len(hm.Cells) {
					return ""
				}
				cell := hm.Cells[idx]
				if cell.InFuture {
					return ""
				}
				return fmt.Sprintf("%s · %s tok · %s · %d req",
					cell.Date, formatCompactInt(cell.Tokens), formatCost(cell.Cost, false), cell.Requests,
				)
			}).Key("usage-heatmap-readout").Style(
				s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.FontFeatures("tnum"),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				s.NoWrap(true),
			)
		})

		ui.DynamicOn(st.heatmapLegendRevSig.Get, func(uint64) {
			buildHeatmapBody(st, c, st.report.Heatmap, &canvasEl)
		})

		// 紧贴毛玻璃单日提示浮窗：以热力图网格上沿为安全天花板，前几行悬停时自动向下弹出绝不遮挡标题与月份轴。
		ui.DynamicOn(st.hoveredHeatSig.Get, func(idx int) {
			hm := st.report.Heatmap
			if idx < 0 || idx >= len(hm.Cells) || hm.Cells[idx].InFuture {
				return
			}
			buildHeatmapPopover(r, c, hm, idx, cardEl, canvasEl)
		})
	})
}

func buildHeatmapPopover(
	r ui.Reader[theme.Palette],
	c *ui.Context,
	hm heatmapData,
	idx int,
	cardEl, canvasEl ui.Element,
) {
	cell := hm.Cells[idx]
	weeks := hm.Weeks
	if weeks <= 0 {
		weeks = defaultHeatmapWeeks
	}
	cw, ch := float32(928), float32(210)
	canvasOffX, canvasOffY := float32(16), float32(58)
	canvasW, canvasH := float32(896), float32(112)
	if cb := cardEl.Bounds(); cb.W > 0 && cb.H > 0 {
		cw, ch = cb.W, cb.H
		if cvb := canvasEl.Bounds(); cvb.W > 0 && cvb.H > 0 {
			canvasOffX = cvb.X - cb.X
			canvasOffY = cvb.Y - cb.Y
			canvasW = cvb.W
			canvasH = cvb.H
		}
	}
	g, ok := computeHeatmapGeom(ui.Rect{X: canvasOffX, Y: canvasOffY, W: canvasW, H: canvasH}, weeks)
	if !ok {
		return
	}

	const (
		popEstW = float32(182)
		popEstH = float32(54)
		pad     = float32(8)
	)
	anchorX := g.originX + float32(cell.Week)*g.step + g.cellSize*0.5
	anchorY := g.originY + float32(cell.Weekday)*g.step
	gridTopY := g.originY

	left := anchorX - popEstW*0.5
	left = max(pad, min(left, max(pad, cw-popEstW-pad)))

	aboveTop := anchorY - popEstH - 10
	belowTop := anchorY + g.cellSize + 10
	top := belowTop
	if aboveTop >= gridTopY {
		top = aboveTop
	}
	if top+popEstH > ch-pad {
		top = max(gridTopY, ch-popEstH-pad)
	}

	buildChartPopover("usage-heatmap-popover", left, top, func() {
		ui.Row().Style(
			s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(theme.Space10),
			s.Padding(0, 0, theme.Space4, 0), s.BorderWidth(0, 0, 1, 0),
			s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
		).Children(func() {
			ui.Text(cell.Date).Style(
				s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightSemibold), s.FontFeatures("tnum"), s.NoWrap(true),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
			)
			ui.Text(formatCompactInt(cell.Tokens)+" tok").Style(
				s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightSemibold), s.FontFeatures("tnum"), s.NoWrap(true),
				s.TextColor(theme.ColorOf(r, usageToneAccent)),
			)
		})
		ui.Text(func() string {
			return fmt.Sprintf("%s · %d %s", formatCost(cell.Cost, false), cell.Requests, liveMsgs(c).UsageReqUnit())
		}).Style(
			s.FontSize(theme.FontMicro), s.FontFeatures("tnum"), s.NoWrap(true),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
		)
	})
}

func buildHeatmapBody(st *usageViewState, c *ui.Context, hm heatmapData, canvasRef *ui.Element) {
	r := theme.Reader()
	controlCursor := theme.ControlCursor()
	weeks := hm.Weeks
	if weeks <= 0 {
		weeks = defaultHeatmapWeeks
	}

	canvas := ui.Box().Key("usage-heatmap-canvas").Style(
		s.Width(s.Fill), s.Height(112), s.Cursor(controlCursor),
	)
	if canvasRef != nil {
		*canvasRef = canvas
	}
	canvas.OnPointerMove(func(px, py float32) {
		b := canvas.Bounds()
		if b.W <= 0 || b.H <= 0 {
			return
		}
		idx := hitTestHeatmapCell(px, py, b, weeks, len(hm.Cells))
		if idx >= 0 && hm.Cells[idx].InFuture {
			idx = -1
		}
		if idx != st.hoveredHeatSig.Peek() {
			st.hoveredHeatSig.Set(idx)
		}
	})
	canvas.OnHover(func(in bool) {
		if !in && st.hoveredHeatSig.Peek() != -1 {
			st.hoveredHeatSig.Set(-1)
		}
	})

	firstHoverWatch := true
	ui.Watch(st.hoveredHeatSig.Get, func(_, _ int) {
		if firstHoverWatch {
			firstHoverWatch = false
			return
		}
		canvas.Repaint()
	})
	theme.RepaintOn(canvas, r)

	// 按当前语言惰性塑形月份刻度（"1月"…"12月" / "Jan"…"Dec"），语言热切时原位重绘零重建。
	var cachedLocale string
	var monthLayouts []shapedMonthLabel
	if c != nil {
		firstLocWatch := true
		ui.Watch(c.Locale, func(_, _ string) {
			if firstLocWatch {
				firstLocWatch = false
				return
			}
			cachedLocale = ""
			monthLayouts = nil
			canvas.Repaint()
		})
	}

	hiddenLevels := make(map[int]bool, len(st.hiddenHeatLevels))
	for lvl, hidden := range st.hiddenHeatLevels {
		hiddenLevels[lvl] = hidden
	}

	totalDur := heatmapCellFadeDuration + heatmapMaxWeekStagger
	readProg := startEntranceProgress(canvas, totalDur, !st.lastHeatmapAnimate, theme.ReducedOf(r))

	canvas.Draw(func(pt *ui.Painter, rect ui.Rect) {
		if len(hm.Cells) == 0 {
			return
		}
		g, ok := computeHeatmapGeom(rect, weeks)
		if !ok {
			return
		}
		cur := r.Peek()
		lvlCols := heatmapLevelColors(cur)
		monthInk := cur.InkFaint
		hoverRing := cur.Ink

		if c != nil {
			curLoc := ui.Untrack(c.Locale)
			if curLoc != cachedLocale || (len(hm.MonthLabels) > 0 && len(monthLayouts) == 0) {
				cachedLocale = curLoc
				lm := peekMsgs(c)
				labelStyle := s.FontSize(theme.FontMicro)
				monthLayouts = make([]shapedMonthLabel, 0, len(hm.MonthLabels))
				for _, ml := range hm.MonthLabels {
					layout := pt.ShapeText(formatMonthLabel(lm, ml.Month), labelStyle, 0)
					monthLayouts = append(monthLayouts, shapedMonthLabel{
						week: ml.Week,
						draw: func(p *ui.Painter, x, y float32, col s.Color) {
							p.Text(layout, x, y, col)
						},
					})
				}
			}
		}
		for _, ml := range monthLayouts {
			mx := g.originX + float32(ml.week)*g.step
			ml.draw(pt, mx, rect.Y+1, monthInk)
		}

		u := readProg()
		hoveredIdx := st.hoveredHeatSig.Peek()
		var hoveredCell *heatmapCell
		var hoveredCol s.Color
		var hoveredFiltered bool

		for idx := range hm.Cells {
			cell := hm.Cells[idx]
			if cell.InFuture {
				continue
			}
			rawLvl := max(0, min(4, cell.Level))
			filteredOut := hiddenLevels[rawLvl]
			effLvl := rawLvl
			if filteredOut {
				effLvl = 0
			}
			col := lvlCols[effLvl]
			if filteredOut {
				col = col.Alpha(float32(col.A) / 255.0 * 0.25)
			}
			if u < 1 && totalDur > 0 {
				delay := min(heatmapMaxWeekStagger, time.Duration(float64(cell.Week)/float64(max(1, weeks))*float64(heatmapMaxWeekStagger)))
				elapsed := time.Duration(float64(u) * float64(totalDur))
				localU := float32(0)
				if elapsed > delay {
					localU = min(float32(1), float32((elapsed-delay).Seconds()/heatmapCellFadeDuration.Seconds()))
				}
				fade := usageEaseOut(localU)
				if fade <= 0.01 {
					continue
				}
				col = col.Alpha(float32(col.A) / 255.0 * fade)
			}
			if idx == hoveredIdx {
				cCopy := cell
				hoveredCell = &cCopy
				hoveredCol = col
				hoveredFiltered = filteredOut
				continue
			}
			cx := g.originX + float32(cell.Week)*g.step
			cy := g.originY + float32(cell.Weekday)*g.step
			pt.Fill(ui.Rect{X: cx, Y: cy, W: g.cellSize, H: g.cellSize}, col, heatmapCellRadius)
		}

		// 悬停格最后绘制并按中心 1.24 倍微缩放（减弱动效下不缩放）+ 1.25px 细描边，确保永远压在邻格上方。
		if hoveredCell != nil {
			_ = hoveredFiltered
			cx := g.originX + float32(hoveredCell.Week)*g.step
			cy := g.originY + float32(hoveredCell.Weekday)*g.step
			sz := g.cellSize
			if !cur.Reduced {
				sz = g.cellSize * heatmapHoverScale
			}
			off := (sz - g.cellSize) * 0.5
			cr := ui.Rect{X: cx - off, Y: cy - off, W: sz, H: sz}
			pt.Fill(cr, hoveredCol, heatmapCellRadius)
			pt.Border(cr, hoverRing, 1.25, heatmapCellRadius)
		}
	})

	// 热度层级图例（L0–L4，点击本地显隐高亮，零后端 RPC）
	ui.Row().Key("usage-heatmap-legend").Style(
		s.Width(s.Fill), s.Justify(s.End), s.Align(s.Center), s.Gap(theme.Space6), s.Wrap(true),
	).Children(func() {
		for lvl := 0; lvl < 5; lvl++ {
			level := lvl
			hidden := st.hiddenHeatLevels[level]
			lbl := fmt.Sprintf("L%d", level)
			var extra []s.Attr
			if hidden {
				extra = append(extra, s.Opacity(0.35))
			}
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:        fmt.Sprintf("usage-heat-lvl-%d", level),
				Label:      func() string { return lbl },
				Tone:       primitive.ToneGhost,
				Radius:     primitive.RadiusSM,
				Height:     theme.HeightXS,
				Padding:    s.Padding(0, theme.Space6),
				Gap:        theme.Space4,
				Selected:   func() bool { return !hidden },
				ExtraStyle: extra,
				OnClick: func() {
					st.hiddenHeatLevels[level] = !st.hiddenHeatLevels[level]
					st.heatmapLegendRevSig.Update(func(v uint64) uint64 { return v + 1 })
				},
				Children: func(_ primitive.InteractiveState) {
					ui.Box().Style(
						s.Width(10), s.Height(10), s.Radius(2), s.NoShrink(true),
						s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color {
							return heatmapLevelColors(cur)[level]
						})),
					)
					ui.Text(lbl).Style(
						s.FontSize(theme.FontLabel), s.FontFeatures("tnum"), s.NoWrap(true),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
					)
				},
			})
		}
	})
}

func hitTestHeatmapCell(px, py float32, b ui.Rect, weeks, cellCount int) int {
	g, ok := computeHeatmapGeom(ui.Rect{W: b.W, H: b.H}, weeks)
	if !ok {
		return -1
	}
	rx, ry := px-g.originX, py-g.originY
	if rx < 0 || ry < 0 {
		return -1
	}
	w := int(rx / g.step)
	wd := int(ry / g.step)
	if w < 0 || w >= weeks || wd < 0 || wd >= 7 {
		return -1
	}
	// 命中格子间隙时返回 -1，避免偏移错选相邻日期。
	localX := rx - float32(w)*g.step
	localY := ry - float32(wd)*g.step
	if localX < 0 || localX > g.cellSize || localY < 0 || localY > g.cellSize {
		return -1
	}
	idx := w*7 + wd
	if idx < 0 || idx >= cellCount {
		return -1
	}
	return idx
}
