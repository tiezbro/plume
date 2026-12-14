// heatmap.go 自绘 53 周按天活动热力图（月份刻度、跳过未来日期、悬停单日读数与 L0–L4 本地层级筛选）。
package usage

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/theme"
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

// computeHeatmapGeom 按 6dc16f93 的 10×10 格子与 2.5px 间隙比例（cell:gap = 4:1）统一计算绘制与命中几何，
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

	ui.Column().Key("usage-heatmap-card").Style(
		s.Width(s.Fill), s.Padding(theme.Space16), s.Gap(theme.Space10), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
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
			buildHeatmapBody(st, c, st.report.Heatmap)
		})
	})
}

func buildHeatmapBody(st *usageViewState, c *ui.Context, hm heatmapData) {
	r := theme.Reader()
	controlCursor := theme.ControlCursor()
	weeks := hm.Weeks
	if weeks <= 0 {
		weeks = defaultHeatmapWeeks
	}

	canvas := ui.Box().Key("usage-heatmap-canvas").Style(
		s.Width(s.Fill), s.Height(112), s.Cursor(controlCursor),
	)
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

	hiddenLevels := make(map[int]bool, len(st.hiddenHeatLevels))
	for lvl, hidden := range st.hiddenHeatLevels {
		hiddenLevels[lvl] = hidden
	}

	monthLayouts := make([]shapedMonthLabel, 0, len(hm.MonthLabels))
	if c != nil {
		labelStyle := s.FontSize(theme.FontMicro)
		for _, ml := range hm.MonthLabels {
			layout := c.ShapeText(fmt.Sprintf("%dM", ml.Month), labelStyle, 0)
			monthLayouts = append(monthLayouts, shapedMonthLabel{
				week: ml.Week,
				draw: func(pt *ui.Painter, x, y float32, col s.Color) {
					pt.Text(layout, x, y, col)
				},
			})
		}
	}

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

		for _, ml := range monthLayouts {
			mx := g.originX + float32(ml.week)*g.step
			ml.draw(pt, mx, rect.Y+1, monthInk)
		}

		hoveredIdx := st.hoveredHeatSig.Peek()
		for idx, cell := range hm.Cells {
			if cell.InFuture {
				continue
			}
			cx := g.originX + float32(cell.Week)*g.step
			cy := g.originY + float32(cell.Weekday)*g.step
			cr := ui.Rect{X: cx, Y: cy, W: g.cellSize, H: g.cellSize}
			col := lvlCols[0]
			if cell.Level >= 0 && cell.Level < len(lvlCols) && !hiddenLevels[cell.Level] {
				col = lvlCols[cell.Level]
			}
			pt.Fill(cr, col, 2)
			if idx == hoveredIdx {
				pt.Border(cr, hoverRing, 1.2, 2)
			}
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
						s.FontSize(theme.FontMicro), s.FontFeatures("tnum"), s.NoWrap(true),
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
