// panel_plan_detail_primitives.go 提供统一计划右侧详情面板共享的 Satin 克制原语：
// 6 态纯 GPU 矢量状态图标、响应式语义微标与样式辅助、卡片容器、语言色文件胶囊、零 Mask 折叠块与 Markdown 块。
package plan

import (
	"math"
	"path/filepath"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	corewf "plume/internal/core/agent/workflow"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	planDetailPulsePeriodMs  = 1200.0
	planDetailDecorativeFPS  = 30
	planDetailMaxContentW    = float32(720)
	planDetailContentSlidePx = float32(4)
	planDetailContentFadeDur = 180 * time.Millisecond
)

type planBadgeColors struct{ fg, bg, dot s.Color }

// planReactiveColors 聚合详情视图高频响应式语义单色，消除跨文件重复 theme.ColorOf 样板。
type planReactiveColors struct {
	pal                                   ui.Reader[theme.Palette]
	ink, inkMuted, inkFaint               func() s.Color
	accent, accentDim, violet, danger, ok func() s.Color
}

func newPlanReactiveColors() planReactiveColors {
	pal := theme.Reader()
	c := func(fn func(theme.Palette) s.Color) func() s.Color { return theme.ColorOf(pal, fn) }
	return planReactiveColors{
		pal:       pal,
		ink:       c(func(p theme.Palette) s.Color { return p.Ink }),
		inkMuted:  c(func(p theme.Palette) s.Color { return p.InkMuted }),
		inkFaint:  c(func(p theme.Palette) s.Color { return p.InkFaint }),
		accent:    c(func(p theme.Palette) s.Color { return p.Accent }),
		accentDim: c(func(p theme.Palette) s.Color { return p.AccentDim }),
		violet:    c(func(p theme.Palette) s.Color { return p.Violet }),
		danger:    c(func(p theme.Palette) s.Color { return p.Danger }),
		ok:        c(func(p theme.Palette) s.Color { return p.Ok }),
	}
}

func planRadiusXSStyle(pal ui.Reader[theme.Palette]) s.Attr {
	return theme.StyleOf(pal, func(p theme.Palette) s.Attr { return s.Radius(p.RXS) })
}

func planInkBadgeColors(p theme.Palette) planBadgeColors {
	return planBadgeColors{fg: p.Ink, bg: p.Elevated}
}
func planMutedBadgeColors(p theme.Palette) planBadgeColors {
	return planBadgeColors{fg: p.InkMuted, bg: p.Elevated}
}
func planAccentBadgeColors(p theme.Palette) planBadgeColors {
	return planBadgeColors{fg: p.Accent, bg: p.AccentDim}
}
func planVioletBadgeColors(p theme.Palette) planBadgeColors {
	return planBadgeColors{fg: p.Violet, bg: p.Violet.Alpha(0.14), dot: p.Violet}
}

func planPhaseMeta(phase corewf.PlanPhase, p theme.Palette, m locales.Messages) (string, planBadgeColors) {
	switch phase {
	case corewf.PhaseReviewing:
		return m.PlanDetailPhaseReviewing(), planVioletBadgeColors(p)
	case corewf.PhaseRunning:
		return m.PlanDetailPhaseRunning(), planBadgeColors{fg: p.Accent, bg: p.AccentDim, dot: p.Accent}
	case corewf.PhasePaused:
		return m.PlanDetailPhasePaused(), planBadgeColors{fg: p.Warning, bg: p.Warning.Alpha(0.14), dot: p.Warning}
	case corewf.PhaseDone:
		return m.PlanDetailPhaseDone(), planBadgeColors{fg: p.Ok, bg: p.Ok.Alpha(0.14), dot: p.Ok}
	default:
		return m.PlanDetailPhaseDraft(), planBadgeColors{fg: p.InkMuted, bg: p.Elevated, dot: p.InkMuted}
	}
}

func planPhaseLabel(phase corewf.PlanPhase, m locales.Messages) string {
	lbl, _ := planPhaseMeta(phase, theme.Palette{}, m)
	return lbl
}
func planPhaseColors(phase corewf.PlanPhase, p theme.Palette) planBadgeColors {
	_, cols := planPhaseMeta(phase, p, locales.Messages{})
	return cols
}
func planStepStateLabel(st corewf.TodoStatus, m locales.Messages) string {
	lbl, _ := planStepStateMeta(st, theme.Palette{}, m)
	return lbl
}
func planStepStateColors(st corewf.TodoStatus, p theme.Palette) planBadgeColors {
	_, cols := planStepStateMeta(st, p, locales.Messages{})
	return cols
}

func planStepStateMeta(st corewf.TodoStatus, p theme.Palette, m locales.Messages) (string, planBadgeColors) {
	switch st {
	case corewf.TodoStatus("paused"):
		return m.PlanNodeStatePaused(), planBadgeColors{fg: p.Warning, bg: p.Warning.Alpha(0.14), dot: p.Warning}
	case corewf.TodoInProgress:
		return m.PlanNodeStateRunning(), planBadgeColors{fg: p.Accent, bg: p.AccentDim, dot: p.Accent}
	case corewf.TodoCompleted:
		return m.PlanNodeStateDone(), planBadgeColors{fg: p.Ok, bg: p.Ok.Alpha(0.14), dot: p.Ok}
	case corewf.TodoFailed:
		return m.PlanNodeStateFailed(), planBadgeColors{fg: p.Danger, bg: p.Danger.Alpha(0.14), dot: p.Danger}
	case corewf.TodoSkipped:
		return m.PlanNodeStateSkipped(), planBadgeColors{fg: p.InkMuted, bg: p.Elevated, dot: p.InkFaint}
	default:
		return m.PlanNodeStatePending(), planBadgeColors{fg: p.InkMuted, bg: p.Elevated, dot: p.InkFaint}
	}
}

func effectiveStepStatus(phase corewf.PlanPhase, st corewf.TodoStatus) corewf.TodoStatus {
	if phase == corewf.PhasePaused && st == corewf.TodoInProgress {
		return corewf.TodoStatus("paused")
	}
	return st
}

// planStatusGlyph 绘制与中栏 Arc Agent Plan 100% 同源的 16×16 纯 GPU 矢量状态图形（进行态为 3×2 六点呼吸脉冲点阵）。
func planStatusGlyph(key string, stateFn func() corewf.TodoStatus, reducedFn func() bool) ui.Element {
	pal := theme.Reader()
	palReduced := theme.ReducedOf(pal)
	readRed := func() bool {
		return palReduced() || (reducedFn != nil && reducedFn())
	}
	curState := ui.Untrack(stateFn)
	curReduced := ui.Untrack(readRed)
	box := ui.Box().Key(key).Style(s.Width(16), s.Height(16), s.Shrink(0))
	theme.RepaintOn(box, pal)
	type glyphKey struct {
		st  corewf.TodoStatus
		red bool
	}
	first := true
	ui.Watch(func() glyphKey {
		return glyphKey{st: stateFn(), red: readRed()}
	}, func(next, _ glyphKey) {
		curState, curReduced = next.st, next.red
		if !first {
			box.Repaint()
		}
		first = false
	})
	box.Draw(func(painter *ui.Painter, r ui.Rect) {
		curP := pal.Peek()
		paintPlanStatusGlyph(painter, r, curState, curReduced || painter.ReduceMotion(), curP)
	})
	return box
}

func planStatusGlyphStatic(key string, st corewf.TodoStatus, reducedFn func() bool) ui.Element {
	pal := theme.Reader()
	readRed := theme.ReducedOf(pal)
	box := ui.Box().Key(key).Style(s.Width(16), s.Height(16), s.Shrink(0))
	theme.RepaintOn(box, pal)
	box.Draw(func(painter *ui.Painter, r ui.Rect) {
		curP := pal.Peek()
		red := ui.Untrack(readRed) || painter.ReduceMotion() || (reducedFn != nil && ui.Untrack(reducedFn))
		paintPlanStatusGlyph(painter, r, st, red, curP)
	})
	return box
}

func paintPlanStatusGlyph(painter *ui.Painter, r ui.Rect, st corewf.TodoStatus, reduced bool, p theme.Palette) {
	doneDisc := p.Ok.MixOklab(s.RGB(0, 0, 0), theme.Lerp(0.32, 0.20, p.DarkMix))
	pendingRing := p.Line.MixOklab(p.IconMuted, 0.34)
	cx, cy := r.X+r.W*0.5, r.Y+r.H*0.5
	switch st {
	case corewf.TodoCompleted:
		const rad float32 = 7.0
		painter.Fill(ui.Rect{X: cx - rad, Y: cy - rad, W: rad * 2, H: rad * 2}, doneDisc, rad)
		path := (&ui.Path{}).MoveTo(cx-3.1, cy+0.2).LineTo(cx-0.8, cy+2.5).LineTo(cx+3.3, cy-2.2).Cap(ui.RoundCap).Join(ui.RoundJoin)
		// 笔画色按绿盘自身背景算，OnAccent 是强调色墨色，亮强调色下会画出暗勾。
		painter.StrokePath(path, 1.75, theme.GlyphInk(doneDisc))
	case corewf.TodoInProgress:
		paintPlanPulseMatrixGlyph(painter, cx, cy, p.Ink, !reduced, 1.0)
	case corewf.TodoStatus("paused"):
		const bw, bh, gap float32 = 2.3, 8.6, 2.5
		painter.Fill(ui.Rect{X: cx - gap*0.5 - bw, Y: cy - bh*0.5, W: bw, H: bh}, p.InkMuted, 1.1)
		painter.Fill(ui.Rect{X: cx + gap*0.5, Y: cy - bh*0.5, W: bw, H: bh}, p.InkMuted, 1.1)
	case corewf.TodoFailed:
		const rad, dr float32 = 7.0, 1.05
		painter.Fill(ui.Rect{X: cx - rad, Y: cy - rad, W: rad * 2, H: rad * 2}, p.Danger, rad)
		failedInk := theme.GlyphInk(p.Danger)
		painter.StrokePath((&ui.Path{}).MoveTo(cx, cy-3.2).LineTo(cx, cy+0.6).Cap(ui.RoundCap), 1.8, failedInk)
		painter.Fill(ui.Rect{X: cx - dr, Y: cy + 2.95 - dr, W: dr * 2, H: dr * 2}, failedInk, dr)
	case corewf.TodoSkipped:
		painter.StrokePath((&ui.Path{}).Circle(cx, cy, 6.0).Cap(ui.RoundCap).Dash(0, 3.0, 2.5), 1.35, p.InkFaint)
	default:
		const dia float32 = 13.2
		painter.Border(ui.Rect{X: cx - dia*0.5, Y: cy - dia*0.5, W: dia, H: dia}, pendingRing, 1.25, dia*0.5)
	}
}

// paintPlanPulseMatrixGlyph 绘制与中栏 Agent Plan 100% 同源的 3×2 横向六点顺时针波浪呼吸脉冲点阵：
// dx=4.2, dy=4.2, period=1200ms, phase step=π/3, alpha=0.42+0.58*wave, rad=1.25+0.30*wave；
// 纯 GPU painter.Fill 绘制，ReduceMotion/静态时零帧率停钟 0 CPU。
func paintPlanPulseMatrixGlyph(painter *ui.Painter, cx, cy float32, col s.Color, animate bool, scale float32) {
	dx, dy := float32(4.2)*scale, float32(4.2)*scale
	staticA, staticRad := float32(0.88), float32(1.38)*scale
	pts := [6][2]float32{
		{-dx, -dy / 2}, {0, -dy / 2}, {dx, -dy / 2},
		{dx, dy / 2}, {0, dy / 2}, {-dx, dy / 2},
	}
	live := animate && !painter.ReduceMotion()
	var phase float64
	if live {
		painter.AnimationFrameRate(planDetailDecorativeFPS)
		ms := math.Mod(float64(painter.Now().UnixMilli()), planDetailPulsePeriodMs)
		if ms < 0 {
			ms += planDetailPulsePeriodMs
		}
		phase = ms / planDetailPulsePeriodMs * 2 * math.Pi
	}
	for i, pt := range pts {
		alpha, rad := staticA, staticRad
		if live {
			wave := 0.5 + 0.5*math.Sin(phase-float64(i)*math.Pi/3)
			alpha, rad = float32(0.42+0.58*wave), float32(1.25+0.30*wave)*scale
		}
		painter.Fill(ui.Rect{X: cx + pt[0] - rad, Y: cy + pt[1] - rad, W: rad * 2, H: rad * 2}, col.Alpha(alpha), rad)
	}
}

// planPillBadge 渲染 Satin 克制圆角语义微标（hasDot 为真时展示 6px 语义彩点，零重建响应主题与语言）。
func planPillBadge(key string, textFn func() string, hasDot bool, colorFn func(theme.Palette) planBadgeColors) ui.Element {
	pal := theme.Reader()
	el := ui.Row().Style(
		s.NoShrink(true), s.Height(theme.HeightXS), s.Padding(0, theme.Space8), s.Gap(5), s.Align(s.Center),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Of(s.Radius(cur.RSM), s.Background(colorFn(cur).bg)) }),
	)
	if key != "" {
		el.Key(key)
	}
	el.Children(func() {
		if hasDot {
			ui.Box().Style(
				s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true),
				s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return colorFn(cur).dot })),
			)
		}
		ui.Text(textFn).Style(
			s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium), s.FontFeatures("tnum"), s.SingleLine(true),
			s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return colorFn(cur).fg })),
		)
	})
	return el
}

// planSectionCard 渲染去套娃极简无外框分区（干净留白、0 嵌套边框，分区之间配合 1px 细线分隔）。
func planSectionCard(key string, body func()) ui.Element {
	sec := ui.Column().Style(s.Width(s.Fill), s.Padding(2, 0), s.Gap(8), s.NoShrink(true))
	if key != "" {
		sec.Key(key)
	}
	if body != nil {
		sec.Children(body)
	}
	return sec
}

// planLineDivider 渲染 1px 极简水平细分隔线（遵循 Arc / Satin 0 竖线 + 1px 行横线规范）。
func planLineDivider() {
	pal := theme.Reader()
	ui.Box().Style(
		s.Width(s.Fill), s.Height(1), s.NoShrink(true),
		s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineSoft })),
	)
}

// planSectionHeading 渲染分区小标题与可选右侧计数/操作插槽。
func planSectionHeading(titleFn func() string, badge string, right func()) {
	pal := theme.Reader()
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.MinWidth(0)).Children(func() {
		ui.Text(titleFn).Style(
			s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightSemibold), s.SingleLine(true),
			s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })),
		)
		if badge != "" {
			ui.Text(badge).Style(
				s.FontSize(theme.FontMicro), s.FontFeatures("tnum"), s.FontWeight(theme.WeightMedium), s.Padding(1, 6), s.SingleLine(true), s.NoShrink(true),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					fg := cur.Ink.Alpha(theme.Lerp(0.58, 0.78, cur.DarkMix))
					return s.Of(s.TextColor(fg), s.Radius(999), s.Background(cur.Elevated))
				}),
			)
		}
		ui.Spacer()
		if right != nil {
			right()
		}
	})
}

// planFileRow 渲染带语言扩展色图标的无框极简文件行：以文件名为主展示并附精简相对目录，避免长临时绝对路径前缀挤没文件名。
func planFileRow(key, path string, onOpen func(string), onRemove func()) {
	planFileRowInDir(key, path, "", onOpen, onRemove)
}

func planFileRowInDir(key, path, cwd string, onOpen func(string), onRemove func()) {
	c := ui.Current()
	rc := newPlanReactiveColors()
	msgsFn := func() locales.Messages { return locales.In(c.Locale()) }
	ext := strings.ToLower(filepath.Ext(path))
	base, dirHint := splitPlanFileDisplay(path, cwd)
	icoCol := theme.ColorOf(rc.pal, func(cur theme.Palette) s.Color { return theme.FileExtColor(ext, cur) })
	tipPath := base
	if dirHint != "" {
		tipPath = dirHint + "/" + base
	}

	ui.Row().Key(key).Style(
		s.Width(s.Fill), s.MinHeight(theme.HeightMD), s.Padding(3, 2), s.Gap(6), s.Align(s.Center),
	).Children(func() {
		renderLabel := func() {
			ui.Icon(icons.FileCode).Style(s.Width(12.5), s.Height(12.5), s.TextColor(icoCol), s.NoShrink(true))
			ui.Text(base).Style(
				s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium),
				s.TextColor(rc.ink), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
			)
			if dirHint != "" {
				ui.Text(dirHint).Style(
					s.FontSize(theme.FontLabel), s.TextColor(rc.inkFaint),
					s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
				)
			} else {
				ui.Spacer()
			}
		}
		if onOpen != nil {
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:              key + "-open",
				Label:            func() string { return tipPath },
				Tooltip:          func() string { return msgsFn().PlanNodeOpenFileTip() + ": " + tipPath },
				TooltipPlacement: theme.TooltipLeft,
				Tone:             primitive.ToneGhost,
				Radius:           primitive.RadiusSM,
				Align:            s.Center,
				Justify:          s.Start,
				Gap:              6,
				Padding:          s.Padding(4, 6),
				ExtraStyle:       []s.Attr{s.Grow(1), s.MinWidth(0)},
				OnClick:          func() { onOpen(path) },
				Children: func(primitive.InteractiveState) {
					renderLabel()
					ui.Icon(icons.ArrowUpRight).Style(s.Width(11), s.Height(11), s.TextColor(rc.inkFaint), s.NoShrink(true))
				},
			})
		} else {
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(6), s.Padding(4, 6)).Children(renderLabel)
		}
		if onRemove != nil {
			rmTip := func() string { return msgsFn().PlanNodeRemoveFileTip() }
			action.IconButton(action.IconSpec{
				Key:        key + "-rm",
				Icon:       icons.Close,
				Label:      rmTip,
				Tooltip:    rmTip,
				Size:       20,
				IconSize:   10.5,
				ShrinkZero: true,
				OnClick:    onRemove,
			}).Style(planRadiusXSStyle(rc.pal))
		}
	})
}

func splitPlanFileDisplay(raw, cwd string) (name, dirHint string) {
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return "", ""
	}
	if cwd = strings.TrimSpace(cwd); cwd != "" {
		if rel, err := filepath.Rel(cwd, clean); err == nil && rel != "" && !strings.HasPrefix(rel, "..") {
			relSlash := filepath.ToSlash(rel)
			base := filepath.Base(relSlash)
			dir := filepath.ToSlash(filepath.Dir(relSlash))
			if dir == "." || dir == "/" {
				return base, ""
			}
			return base, dir
		}
	}
	base := filepath.Base(clean)
	dir := filepath.ToSlash(filepath.Dir(clean))
	if dir == "." || dir == "/" || strings.HasPrefix(dir, "/var/folders/") || strings.HasPrefix(dir, "/tmp/") {
		return base, ""
	}
	return base, kit.ShortenHomePath(dir)
}
