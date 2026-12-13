// heatmap_view.go 自绘 53 周按天活动热力图（带月份刻度、悬停单日明细提示与热度层级图例显隐切换）。
package usage

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/ops/usage"
	"plume/internal/ui/tokens/theme"
)

func heatmapLevelColors(pal theme.Palette) [5]s.Color {
	empty := pal.Ink.Alpha(theme.Lerp(0.06, 0.09, pal.DarkMix))
	base := pal.Accent
	return [5]s.Color{
		empty,
		base.Alpha(theme.Lerp(0.24, 0.28, pal.DarkMix)),
		base.Alpha(theme.Lerp(0.46, 0.50, pal.DarkMix)),
		base.Alpha(theme.Lerp(0.72, 0.76, pal.DarkMix)),
		base,
	}
}

type shapedMonthLabel struct {
	week int
	draw func(pt *ui.Painter, x, y float32, col s.Color)
}

func (p *Plugin) buildHeatmapCard(m locales.Messages) {
	controlCursor := theme.ControlCursor()

	c := ui.Current()
	r := theme.Reader()
	hm := p.report.Heatmap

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
				ui.Text(func() string { return liveMessages(c, m).UsageHeatmapTitle() }).Style(
					s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightSemibold),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				)
				ui.Text(func() string { return liveMessages(c, m).UsageHeatmapNote() }).Style(
					s.FontSize(theme.FontMicro),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				)
			})
			// 悬停单日明细读数条
			ui.DynamicOn(p.hoveredHeatSig.Get, func(idx int) {
				if idx < 0 || idx >= len(hm.Cells) {
					return
				}
				cell := hm.Cells[idx]
				if cell.InFuture {
					return
				}
				ui.Text(fmt.Sprintf("%s · %s tok · %s · %d req",
					cell.Date, formatCompactInt(cell.Tokens), formatCost(cell.Cost, false), cell.Requests,
				)).Style(
					s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
					s.NoWrap(true),
				)
			})
		})

		// 53×7 自绘网格画布
		canvas := ui.Box().Key("usage-heatmap-canvas").Style(
			s.Width(s.Fill), s.Height(112), s.Cursor(controlCursor),
		)
		canvas.OnPointerMove(func(px, py float32) {
			if b := canvas.Bounds(); b.W > 0 && b.H > 0 {
				idx := hitTestHeatmapCell(px, py, b, hm.Weeks)
				if idx != p.hoveredHeatIdx {
					p.hoveredHeatIdx = idx
					p.hoveredHeatSig.Set(idx)
				}
			}
		})
		canvas.OnHover(func(in bool) {
			if !in && p.hoveredHeatIdx != -1 {
				p.hoveredHeatIdx = -1
				p.hoveredHeatSig.Set(-1)
			}
		})
		ui.Watch(p.hoveredHeatSig.Get, func(_, _ int) {
			canvas.Repaint()
		})
		theme.RepaintOn(canvas, r)

		hiddenLevels := map[int]bool{}
		for lvl, h := range p.hiddenHeatLvl {
			hiddenLevels[lvl] = h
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
			if hm.Weeks <= 0 || len(hm.Cells) == 0 || rect.W <= 0 || rect.H <= 0 {
				return
			}
			cur := r.Peek()
			lvlCols := heatmapLevelColors(cur)
			monthInk := cur.InkFaint
			hoverRing := cur.Ink

			const topMonthH = float32(16)
			const gap = float32(2)
			gridH := max(float32(14), rect.H-topMonthH)
			cellW := max(float32(3), (rect.W-float32(hm.Weeks-1)*gap)/float32(hm.Weeks))
			cellH := max(float32(3), (gridH-6*gap)/7)
			cellSize := min(cellW, cellH)
			stepX := (rect.W - cellSize) / max(float32(1), float32(hm.Weeks-1))
			if cellW <= cellH {
				stepX = cellW + gap
			}
			stepY := cellSize + gap

			for _, ml := range monthLayouts {
				mx := rect.X + float32(ml.week)*stepX
				ml.draw(pt, mx, rect.Y+1, monthInk)
			}

			hoveredIdx := p.hoveredHeatSig.Peek()
			for idx, cell := range hm.Cells {
				if cell.InFuture {
					continue
				}
				cx := rect.X + float32(cell.Week)*stepX
				cy := rect.Y + topMonthH + float32(cell.Weekday)*stepY
				cr := ui.Rect{X: cx, Y: cy, W: cellSize, H: cellSize}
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

		// 热度层级图例（支持点击切换显隐高亮）
		ui.Row().Key("usage-heatmap-legend").Style(
			s.Width(s.Fill), s.Justify(s.End), s.Align(s.Center), s.Gap(theme.Space6),
		).Children(func() {
			for lvl := 0; lvl < 5; lvl++ {
				level := lvl
				hidden := p.hiddenHeatLvl[level]
				attrs := []s.Attr{
					s.Height(theme.HeightXS), s.Padding(0, theme.Space6), s.Gap(theme.Space4),
					s.Align(s.Center), s.Cursor(controlCursor),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(
							s.Radius(cur.RSM),
							s.Background(s.Transparent),
							s.Hover(s.Background(cur.CardHover)),
						)
					}),
					theme.HoverOf(r),
				}
				if hidden {
					attrs = append(attrs, s.Opacity(0.35))
				}
				btn := ui.ButtonBase().Key(fmt.Sprintf("usage-heat-lvl-%d", level)).Style(attrs...).Label(fmt.Sprintf("L%d", level))
				btn.Children(func() {
					ui.Box().Style(
						s.Width(10), s.Height(10), s.Radius(2),
						s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color {
							return heatmapLevelColors(cur)[level]
						})),
					)
					ui.Text(fmt.Sprintf("L%d", level)).Style(
						s.FontSize(theme.FontMicro),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
					)
				})
				btn.OnClick(func() {
					p.hiddenHeatLvl[level] = !p.hiddenHeatLvl[level]
					p.bumpUI()
				})
			}
		})
	})
}

func hitTestHeatmapCell(px, py float32, b ui.Rect, weeks int) int {
	const topMonthH = float32(16)
	const gap = float32(2)
	if py < topMonthH || weeks <= 0 || b.W <= 0 || b.H <= topMonthH {
		return -1
	}
	gridH := max(float32(14), b.H-topMonthH)
	cellW := max(float32(3), (b.W-float32(weeks-1)*gap)/float32(weeks))
	cellH := max(float32(3), (gridH-6*gap)/7)
	cellSize := min(cellW, cellH)
	stepX := (b.W - cellSize) / max(float32(1), float32(weeks-1))
	if cellW <= cellH {
		stepX = cellW + gap
	}
	stepY := cellSize + gap

	w := int(px / max(float32(1), stepX))
	wd := int((py - topMonthH) / max(float32(1), stepY))
	if w < 0 || w >= weeks || wd < 0 || wd >= 7 {
		return -1
	}
	idx := w*7 + wd
	if idx < 0 || idx >= domain.HeatmapWeeks*7 {
		return -1
	}
	return idx
}
