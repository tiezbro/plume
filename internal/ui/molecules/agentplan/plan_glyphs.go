// plan_glyphs.go 提供 6 态 16×16 纯 GPU 矢量状态图形绘制（含 220ms 完成对勾描边与 3×2 六点呼吸脉冲点阵）、
// 默认可插拔居中旋转折叠箭头、品牌微标兜底、2px 二合一微推进弹簧进度条与 260ms 临界阻尼弹簧折叠容器。
package agentplan

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	planGlyphSize         float32 = 16
	planCheckDrawDur              = 220 * time.Millisecond
	planProgressSpringDur         = 260 * time.Millisecond
	planMorphCrossDur             = 220 * time.Millisecond
	planPulsePeriodMs             = 1200.0
	planDecorativeFPS             = 30
	planChevronRotateDur          = 150 * time.Millisecond
)

// buildStepGlyph 在固定 16×16 槽位绘制六态专属矢量图形（不依赖单一颜色编码）：
// Done 实心绿盘白勾（完成瞬间 220ms 淡入+描边）、Active 3×2 横向六点顺时针呼吸脉冲点阵、Paused 双竖杠、
// Failed 实心红盘白感叹号、Skipped 虚线圆环、Pending 细描边空心圆环。
func buildStepGlyph(
	key string, pal ui.Reader[theme.Palette], stateFn func() StepState,
	openFn, reducedFn func() bool, labels labelSource,
) ui.Element {
	initState, curOpen := ui.Untrack(stateFn), true
	if openFn != nil {
		curOpen = ui.Untrack(openFn)
	}
	initProg := float32(0)
	if initState == StepDone {
		initProg = 1
	}
	checkAnim := ui.NewAnimated(initProg, ui.Animation{Duration: planCheckDrawDur, Ease: theme.EasePlumeOut})
	curState, curReduced := initState, reducedFn != nil && ui.Untrack(reducedFn)

	box := ui.Box().Key(key).Style(
		s.Width(planGlyphSize), s.Height(planGlyphSize), s.Shrink(0),
	).Label(func() string {
		l := labels.read()
		switch stateFn() {
		case StepFailed:
			return l.FailedBadge
		case StepPaused:
			return l.Pause
		case StepSkipped:
			return l.SkippedBadge
		default:
			return ""
		}
	})

	type glyphSample struct {
		state   StepState
		open    bool
		reduced bool
	}
	firstWatch := true
	ui.Watch(func() glyphSample {
		return glyphSample{
			state:   stateFn(),
			open:    openFn == nil || openFn(),
			reduced: reducedFn != nil && reducedFn(),
		}
	}, func(next, prev glyphSample) {
		curState, curOpen, curReduced = next.state, next.open, next.reduced
		if firstWatch {
			firstWatch = false
			return
		}
		if next.state == StepDone && prev.state != StepDone {
			if next.reduced {
				checkAnim.Jump(1)
			} else {
				checkAnim.Jump(0)
				checkAnim.Animate(1, ui.Animation{Duration: planCheckDrawDur, Ease: theme.EasePlumeOut})
			}
		} else if next.state != StepDone {
			checkAnim.Jump(0)
		} else if next.reduced {
			checkAnim.Jump(1)
		}
		box.Repaint()
	})
	ui.Watch(checkAnim.Get, func(_, _ float32) { box.Repaint() })
	theme.RepaintOn(box, pal)

	box.Draw(func(painter *ui.Painter, r ui.Rect) {
		cur := pal.Peek()
		cx, cy := r.X+r.W*0.5, r.Y+r.H*0.5
		switch curState {
		case StepDone:
			doneDiscCol := cur.Ok.MixOklab(s.RGB(0, 0, 0), theme.Lerp(0.34, 0.22, cur.DarkMix))
			// 对勾笔画色必须按绿盘自身背景算，不能用 OnAccent（那是强调色上的可读墨色，亮强调色下会变暗勾）。
			paintDoneGlyph(painter, cx, cy, doneDiscCol, theme.GlyphInk(doneDiscCol), checkAnim.Peek())
		case StepActive:
			paintActivePulseMatrixGlyph(painter, cx, cy, cur.Ink, !curReduced && curOpen)
		case StepPaused:
			paintPausedGlyph(painter, cx, cy, cur.InkMuted)
		case StepFailed:
			paintFailedGlyph(painter, cx, cy, cur.Danger, theme.GlyphInk(cur.Danger))
		case StepSkipped:
			paintSkippedGlyph(painter, cx, cy, cur.InkFaint)
		default:
			pendingRingCol := cur.Line.MixOklab(cur.IconMuted, 0.34)
			paintPendingGlyph(painter, cx, cy, pendingRingCol)
		}
	})
	return box
}

func paintDoneGlyph(painter *ui.Painter, cx, cy float32, discCol, checkCol s.Color, prog float32) {
	prog = min(float32(1), max(float32(0), prog))
	const rad float32 = 7.2
	discAlpha := min(float32(1), prog/0.45)
	if discAlpha > 0.01 {
		painter.Fill(ui.Rect{X: cx - rad, Y: cy - rad, W: rad * 2, H: rad * 2}, discCol.Alpha(discAlpha), rad)
	}
	strokeT := min(float32(1), max(float32(0), (prog-0.16)/0.84))
	if strokeT <= 0.01 {
		return
	}
	p0x, p0y := cx-3.25, cy+0.15
	p1x, p1y := cx-0.85, cy+2.55
	p2x, p2y := cx+3.45, cy-2.35
	path := (&ui.Path{}).MoveTo(p0x, p0y).Cap(ui.RoundCap).Join(ui.RoundJoin)
	if strokeT <= 0.38 {
		k := strokeT / 0.38
		path.LineTo(theme.Lerp(p0x, p1x, k), theme.Lerp(p0y, p1y, k))
	} else {
		k := (strokeT - 0.38) / 0.62
		path.LineTo(p1x, p1y)
		path.LineTo(theme.Lerp(p1x, p2x, k), theme.Lerp(p1y, p2y, k))
	}
	painter.StrokePath(path, 1.75, checkCol)
}

// paintActivePulseMatrixGlyph 复原旧版 TodoList 经典的 3×2 横向六点顺时针波浪呼吸脉冲点阵：
// 上排左中右 → 下排右中左顺时针波浪流转，与 Draft 态竖排 2×3 拖拽手柄清晰区分；
// 纯 GPU painter.Fill 绘制，ReduceMotion / 收起 / 静态时零帧率停钟绘清晰静帧。
func paintActivePulseMatrixGlyph(painter *ui.Painter, cx, cy float32, col s.Color, animate bool) {
	const (
		dx        float32 = 4.2
		dy        float32 = 4.2
		staticA   float32 = 0.88
		staticRad float32 = 1.38
	)
	pts := [6][2]float32{
		{-dx, -dy / 2}, {0, -dy / 2}, {dx, -dy / 2},
		{dx, dy / 2}, {0, dy / 2}, {-dx, dy / 2},
	}
	live := animate && !painter.ReduceMotion()
	var phase float64
	if live {
		painter.AnimationFrameRate(planDecorativeFPS)
		ms := math.Mod(float64(painter.Now().UnixMilli()), planPulsePeriodMs)
		if ms < 0 {
			ms += planPulsePeriodMs
		}
		phase = ms / planPulsePeriodMs * 2 * math.Pi
	}
	for i, pt := range pts {
		alpha, rad := staticA, staticRad
		if live {
			wave := 0.5 + 0.5*math.Sin(phase-float64(i)*math.Pi/3)
			alpha = float32(0.42 + 0.58*wave)
			rad = float32(1.25 + 0.30*wave)
		}
		painter.Fill(ui.Rect{X: cx + pt[0] - rad, Y: cy + pt[1] - rad, W: rad * 2, H: rad * 2}, col.Alpha(alpha), rad)
	}
}

func paintPausedGlyph(painter *ui.Painter, cx, cy float32, col s.Color) {
	const barW, barH, gap float32 = 2.4, 8.8, 2.6
	topY := cy - barH*0.5
	painter.Fill(ui.Rect{X: cx - gap*0.5 - barW, Y: topY, W: barW, H: barH}, col, 1.1)
	painter.Fill(ui.Rect{X: cx + gap*0.5, Y: topY, W: barW, H: barH}, col, 1.1)
}

func paintFailedGlyph(painter *ui.Painter, cx, cy float32, discCol, markCol s.Color) {
	const rad float32 = 7.2
	painter.Fill(ui.Rect{X: cx - rad, Y: cy - rad, W: rad * 2, H: rad * 2}, discCol, rad)
	stem := (&ui.Path{}).MoveTo(cx, cy-3.4).LineTo(cx, cy+0.65).Cap(ui.RoundCap)
	painter.StrokePath(stem, 1.8, markCol)
	const dotR float32 = 1.05
	painter.Fill(ui.Rect{X: cx - dotR, Y: cy + 3.05 - dotR, W: dotR * 2, H: dotR * 2}, markCol, dotR)
}

func paintSkippedGlyph(painter *ui.Painter, cx, cy float32, col s.Color) {
	const rad float32 = 6.2
	ring := (&ui.Path{}).Circle(cx, cy, rad).Cap(ui.RoundCap).Dash(0, 3.0, 2.55)
	painter.StrokePath(ring, 1.35, col)
}

func paintPendingGlyph(painter *ui.Painter, cx, cy float32, col s.Color) {
	const dia float32 = 13.6
	painter.Border(ui.Rect{X: cx - dia*0.5, Y: cy - dia*0.5, W: dia, H: dia}, col, 1.25, dia*0.5)
}

// defaultDropdownChevron 复用统一 L2 action.DropdownChevron 绘制围绕正中心 0°↔180° 对称旋转的折叠箭头。
func defaultDropdownChevron(key string, open *ui.Signal[bool], size float32, col func() s.Color) ui.Element {
	return action.DropdownChevron(key, open, size, col)
}

func defaultBrandMark(size float32, pal ui.Reader[theme.Palette]) {
	ui.Icon(icons.Sparkles).Style(
		s.Width(size), s.Height(size),
		s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Accent })),
		s.NoShrink(true),
	)
}

func buildInlinePlanActionBtn(key string, pal ui.Reader[theme.Palette], icon *ui.SVG, labels labelSource, pickLabel, pickTip func(Labels) string, primary bool, onClick func()) {
	tone := primitive.ToneOutline
	if primary {
		tone = primitive.TonePrimary
	}
	var tipFn func() string
	if pickTip != nil {
		tipFn = func() string { return pickTip(labels.read()) }
	}
	iconCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color {
		if primary {
			return cur.Shell
		}
		return cur.InkMuted
	})
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        key,
		Label:      func() string { return pickLabel(labels.read()) },
		Tooltip:    tipFn,
		Tone:       tone,
		Radius:     primitive.RadiusSM,
		Height:     28,
		Padding:    s.Padding(0, 12),
		Gap:        6,
		Justify:    s.Center,
		ShrinkZero: true,
		PressScale: theme.PressScaleDown,
		OnClick:    onClick,
		Children: func(_ primitive.InteractiveState) {
			ui.Icon(icon).Style(s.Width(12.5), s.Height(12.5), s.TextColor(iconCol), s.Shrink(0))
			labels.text(pickLabel).Style(s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.SingleLine(true))
		},
	})
}

func springCollapseFadeGrad(base s.Color) ui.LinearGradient {
	return ui.LinearGradient{
		Angle: 0,
		Stops: []ui.GradientStop{
			{Color: base.Alpha(1.00), At: 0.00},
			{Color: base.Alpha(0.58), At: 0.52},
			{Color: base.Alpha(0.00), At: 1.00},
		},
	}
}

// springCollapse 使用统一 260ms 临界阻尼弹簧（Bounce: 0）平滑展开/收起列表体、子活动行、历史轨迹、失败详情与 Footer，
// 收起途中阻断输入并叠加同底色柔化渐隐防文字腰斩，ReduceMotion 时单帧瞬切。
func springCollapse(key string, pal ui.Reader[theme.Palette], readOpen, reducedFn func() bool, surfaceBgFn func(theme.Palette) s.Color, fn func()) {
	springSpec := ui.Animation{Spring: ui.SpringOptions{Duration: planProgressSpringDur, Bounce: 0}, NonMotion: true}
	grow := theme.AnimateToOrJump(func() float32 {
		if readOpen() {
			return 1
		}
		return 0
	}, springSpec, reducedFn)

	withScope := theme.CaptureScope()
	mounted := ui.NewMemo(func() bool { return readOpen() || grow.Get() > 0.005 })
	ui.Show(mounted, func() {
		clip := ui.Column().Key(key).Style(s.Width(s.Fill), s.NoShrink(true))
		var bodySize ui.Reader[ui.Size]
		clip.Children(func() {
			body := ui.Column().Key(key+"-body").Style(
				s.Width(s.Fill), s.NoShrink(true),
				s.When(func() bool { return grow.Get() < 0.998 },
					s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0),
				),
			).IgnoreInput(func() bool { return !readOpen() })
			bodySize = body.Size()
			if fn != nil {
				body.Children(func() { withScope(fn) })
			}
			ui.Show(func() bool {
				g := grow.Get()
				return g > 0.02 && g < 0.99 && g*bodySize.Get().Height > 8
			}, func() {
				fadeBox := ui.Box().Key(key+"-fade").Style(
					s.Position(s.Absolute), s.Bottom(0), s.Left(0), s.Right(0), s.ZIndex(20),
					s.Height(func() s.Length { return s.Px(min(float32(20), grow.Get()*bodySize.Get().Height*0.42)) }),
				).IgnoreInput(true)
				fadeBox.Draw(func(painter *ui.Painter, r ui.Rect) {
					cur := pal.Peek()
					bg := cur.Float
					if surfaceBgFn != nil {
						bg = surfaceBgFn(cur)
					}
					if bg.A > 0 {
						painter.FillGradient(r, springCollapseFadeGrad(bg), 0)
					}
				})
				theme.RepaintOn(fadeBox, pal)
			})
		})
		clip.Style(s.Dynamic(func() s.Attr {
			g := grow.Get()
			if g >= 0.998 {
				return s.Attr{}
			}
			fade := min(float32(1), g*1.25)
			return s.Of(s.Overflow(s.ClipY), s.Height(max(float32(0), g*bodySize.Get().Height)), s.Opacity(fade))
		}))
	})
}
