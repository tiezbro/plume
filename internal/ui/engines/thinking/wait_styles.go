// wait_styles.go 实现双轨星环（orbit）、韵律矩阵（pulse）单 Quad 零毛刺解析 SDF 着色器，以及统一的多样式等待指示器绘制入口。
package thinking

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

// orbitSmoothShader 绘制双倾角椭圆精密轨道、中心微核与两枚对向滑行的渐变彗尾光点（单 Quad 零毛刺 SDF）。
var orbitSmoothShader = shader.MustCompile(`package main

var InkColor vec4
var Elapsed float
var Reduced float

func segDist(p, a, b vec2) float {
	pa := p - a
	ba := b - a
	denom := dot(ba, ba)
	h := 0.0
	if denom > 1e-8 {
		h = clamp(dot(pa, ba)/denom, 0.0, 1.0)
	}
	return length(pa - ba*h)
}

func smoothCov(d, rad, aa float) float {
	t := clamp((rad+aa*0.5-d)/max(aa, 1e-4), 0.0, 1.0)
	return t * t * (3.0 - 2.0*t)
}

func rotPt(pt vec2, c, s float) vec2 {
	return vec2(pt.x*c-pt.y*s, pt.x*s+pt.y*c)
}

func orbitPt(th, cosA, sinA float) vec2 {
	local := vec2(23.5*cos(th), 11.2*sin(th))
	return vec2(32.0, 32.0) + rotPt(local, cosA, sinA)
}

func Fragment(dst vec4, pos vec2) vec4 {
	sz := rectSize()
	side := max(min(sz.x, sz.y), 1.0)
	ox := (sz.x - side) * 0.5
	oy := (sz.y - side) * 0.5
	p := (pos - vec2(ox, oy)) * (64.0 / side)

	pxPerUnit := max(side*pixelScale()/64.0, 0.2)
	aa := max(1.25/pxPerUnit, 0.75)

	// 两条 ±36° 对称倾角椭圆底轨（cos 36° ≈ 0.8090, sin 36° ≈ 0.5878）。
	c1, s1 := 0.80901699, 0.58778525
	c2, s2 := 0.80901699, -0.58778525

	dGuide := 1e6
	prev1 := orbitPt(0.0, c1, s1)
	prev2 := orbitPt(0.0, c2, s2)
	for i := 1; i <= 36; i++ {
		th := 6.2831853072 * float(i) / 36.0
		cur1 := orbitPt(th, c1, s1)
		cur2 := orbitPt(th, c2, s2)
		dGuide = min(dGuide, segDist(p, prev1, cur1))
		dGuide = min(dGuide, segDist(p, prev2, cur2))
		prev1, prev2 = cur1, cur2
	}
	aOut := 0.26 * smoothCov(dGuide, 1.45, aa)

	// 中心精密微核（温和呼吸，减弱动效冻结）。
	breath := 0.55
	if Reduced < 0.5 {
		breath = 0.42 + 0.30*(0.5+0.5*sin(Elapsed*3.0))
	}
	aCore := breath * smoothCov(length(p-vec2(32.0, 32.0)), 2.35, aa)
	aOut = max(aOut, aCore)

	// 双轨对向流光彗尾。
	t := Elapsed
	if Reduced >= 0.5 {
		t = 0.45
	}
	h1 := 2.35 * t
	h2 := -2.35*t + 2.4
	pA := orbitPt(h1-1.35, c1, s1)
	pB := orbitPt(h2+1.35, c2, s2)
	for i := 1; i <= 18; i++ {
		sMid := (float(i) - 0.5) / 18.0
		th1 := (h1 - 1.35) + 1.35*float(i)/18.0
		th2 := (h2 + 1.35) - 1.35*float(i)/18.0
		cA := orbitPt(th1, c1, s1)
		cB := orbitPt(th2, c2, s2)
		rad := 0.5 * (1.2 + 4.8*pow(sMid, 0.9))
		w := pow(sMid, 1.7)
		aOut = max(aOut, w*smoothCov(segDist(p, pA, cA), rad, aa))
		aOut = max(aOut, w*smoothCov(segDist(p, pB, cB), rad, aa))
		pA, pB = cA, cB
	}
	// 两枚前端微粒光点。
	aOut = max(aOut, 0.96*smoothCov(length(p-orbitPt(h1, c1, s1)), 3.5, aa))
	aOut = max(aOut, 0.96*smoothCov(length(p-orbitPt(h2, c2, s2)), 3.5, aa))

	outA := InkColor.a * aOut
	if outA <= 0.002 {
		return vec4(0.0)
	}
	return vec4(InkColor.rgb*outA, outA)
}
`)

var (
	orbitInkUniform     = orbitSmoothShader.Uniform("InkColor")
	orbitElapsedUniform = orbitSmoothShader.Uniform("Elapsed")
	orbitReducedUniform = orbitSmoothShader.Uniform("Reduced")
)

// pulseGridShader 绘制 3×3 极简圆润微粒点阵，沿对角线相位波流畅明暗呼吸与微幅缩放（单 Quad 零毛刺 SDF）。
var pulseGridShader = shader.MustCompile(`package main

var InkColor vec4
var Elapsed float
var Reduced float

func smoothCov(d, rad, aa float) float {
	t := clamp((rad+aa*0.5-d)/max(aa, 1e-4), 0.0, 1.0)
	return t * t * (3.0 - 2.0*t)
}

func Fragment(dst vec4, pos vec2) vec4 {
	sz := rectSize()
	side := max(min(sz.x, sz.y), 1.0)
	ox := (sz.x - side) * 0.5
	oy := (sz.y - side) * 0.5
	p := (pos - vec2(ox, oy)) * (64.0 / side)

	pxPerUnit := max(side*pixelScale()/64.0, 0.2)
	aa := max(1.25/pxPerUnit, 0.75)

	t := Elapsed * 3.6
	if Reduced >= 0.5 {
		t = 0.85
	}

	aOut := 0.0
	for row := 0; row < 3; row++ {
		for col := 0; col < 3; col++ {
			cx := 16.5 + float(col)*15.5
			cy := 16.5 + float(row)*15.5
			phase := t - float(row+col)*0.68
			wave := 0.5 + 0.5*sin(phase)
			eased := wave * wave * (3.0 - 2.0*wave)
			rad := 3.45 + 1.50*eased
			alpha := 0.28 + 0.68*eased
			aOut = max(aOut, alpha*smoothCov(length(p-vec2(cx, cy)), rad, aa))
		}
	}

	outA := InkColor.a * aOut
	if outA <= 0.002 {
		return vec4(0.0)
	}
	return vec4(InkColor.rgb*outA, outA)
}
`)

var (
	pulseInkUniform     = pulseGridShader.Uniform("InkColor")
	pulseElapsedUniform = pulseGridShader.Uniform("Elapsed")
	pulseReducedUniform = pulseGridShader.Uniform("Reduced")
)

// WaitGlyphScratch 归属单个等待指示器元素复用着色器值与 3D 思考球缓冲，实现零每帧堆分配。
type WaitGlyphScratch struct {
	rose      RoseScratch
	orbitVals *shader.Values
	pulseVals *shader.Values
	orb       RenderScratch
	orbMood   string
	orbSize   float64
	orbRes    Resolved
	hasOrbRes bool
}

// PaintOrbitFrame 将双轨星环绘制到 box 中。
func PaintOrbitFrame(painter *ui.Painter, box ui.Rect, elapsedSec float64, ink s.Color, reduced bool, scratch *WaitGlyphScratch) {
	if painter == nil || box.W <= 0 || box.H <= 0 {
		return
	}
	if scratch == nil {
		scratch = &WaitGlyphScratch{}
	}
	if scratch.orbitVals == nil {
		scratch.orbitVals = orbitSmoothShader.NewValues()
	}
	red := float32(0)
	if reduced {
		red = 1
	}
	scratch.orbitVals.Color(orbitInkUniform, ink).
		Float(orbitElapsedUniform, float32(elapsedSec)).
		Float(orbitReducedUniform, red)
	orbitSmoothShader.Draw(painter, box, shader.Options{Values: scratch.orbitVals})
}

// PaintPulseFrame 将 3×3 韵律矩阵绘制到 box 中。
func PaintPulseFrame(painter *ui.Painter, box ui.Rect, elapsedSec float64, ink s.Color, reduced bool, scratch *WaitGlyphScratch) {
	if painter == nil || box.W <= 0 || box.H <= 0 {
		return
	}
	if scratch == nil {
		scratch = &WaitGlyphScratch{}
	}
	if scratch.pulseVals == nil {
		scratch.pulseVals = pulseGridShader.NewValues()
	}
	red := float32(0)
	if reduced {
		red = 1
	}
	scratch.pulseVals.Color(pulseInkUniform, ink).
		Float(pulseElapsedUniform, float32(elapsedSec)).
		Float(pulseReducedUniform, red)
	pulseGridShader.Draw(painter, box, shader.Options{Values: scratch.pulseVals})
}

// PaintWaitGlyph 按 styleKind（"rose" / "orbit" / "pulse" / "orb"）绘制统一尺寸的高清零毛刺等待指示器图形。
func PaintWaitGlyph(
	painter *ui.Painter,
	box ui.Rect,
	styleKind string,
	mood string,
	elapsedSec float64,
	ink s.Color,
	darkMix float32,
	reduced bool,
	scratch *WaitGlyphScratch,
) {
	if painter == nil || box.W <= 0 || box.H <= 0 {
		return
	}
	if scratch == nil {
		scratch = &WaitGlyphScratch{}
	}
	switch styleKind {
	case "orb":
		side := float64(min(box.W, box.H))
		// 默认空或空闲呼吸态采用 Plume 标志性 3D 经纬球面点阵（globe / searching），20×20 下饱满立体零断线；
		// 真实对话进入读写/重构/连线/重试等具体工具情绪时完整保留 9 情绪联动。
		if mood == "" || mood == "breathing" {
			mood = "searching"
		}
		if !scratch.hasOrbRes || scratch.orbMood != mood || math.Abs(scratch.orbSize-side) > 0.5 {
			scratch.orbRes = ResolvePreset(mood, side)
			scratch.orbMood, scratch.orbSize, scratch.hasOrbRes = mood, side, true
		}
		t := StaticSeconds
		if !reduced {
			t = elapsedSec * scratch.orbRes.Speed()
		}
		frame := BuildFrameInto(&scratch.orbRes, side, t, &scratch.orb)
		PaintFrameWithScratch(painter, box, frame, darkMix, &scratch.orb)
	case "orbit":
		PaintOrbitFrame(painter, box, elapsedSec, ink, reduced, scratch)
	case "pulse":
		PaintPulseFrame(painter, box, elapsedSec, ink, reduced, scratch)
	default:
		PaintRoseFrame(painter, box, elapsedSec, ink, reduced, &scratch.rose)
	}
}

// DrawWaitIndicator 渲染任意一款矢量等待指示器（"rose" / "orbit" / "pulse" / "orb"）配 1.6s 扫光标签。
func DrawWaitIndicator(
	key string,
	styleKind string,
	label func() string,
	fontSize float32,
	ink func() s.Color,
	muted func() s.Color,
	darkMix func() float32,
	reduced func() bool,
) ui.Element {
	if fontSize <= 0 {
		fontSize = 13
	}
	iconSide := float32(math.Round(float64(fontSize * 1.5)))
	rowH := max(iconSide, fontSize*1.5)
	c := ui.Current()
	origin := c.Now()
	scratch := &WaitGlyphScratch{}

	row := ui.Row().Key(key).Style(s.Align(s.Center), s.Gap(6), s.Height(rowH), s.NoShrink(true))
	row.Children(func() {
		iconBox := ui.Box().Key(key+"-glyph").Style(s.Width(iconSide), s.Height(iconSide), s.NoShrink(true))
		iconBox.AccessHidden(true)
		iconBox.Draw(func(painter *ui.Painter, rect ui.Rect) {
			red := (reduced != nil && ui.Untrack(reduced)) || painter.ReduceMotion()
			if !red {
				fps := float32(RoseFrameRate)
				if styleKind == "orb" {
					fps = float32(FrameRate)
				}
				painter.AnimationFrameRate(fps)
			}
			elapsed := max(0.0, painter.Now().Sub(origin).Seconds())
			col := s.RGB(20, 20, 20)
			if ink != nil {
				col = ui.Untrack(ink)
			}
			dm := float32(0)
			if darkMix != nil {
				dm = ui.Untrack(darkMix)
			}
			PaintWaitGlyph(painter, rect, styleKind, "breathing", elapsed, col, dm, red, scratch)
		})

		lblBox := DrawShimmerLabel(key+"-label", label, fontSize, rowH, ink, muted, reduced)
		_ = lblBox
	})
	return row
}

// DrawShimmerLabel 渲染带 1.6s 连续光泽扫描动效的单行提示文案（供三叶玫瑰、模型 Logo 等各类等待行复用）。
func DrawShimmerLabel(
	key string,
	label func() string,
	fontSize, rowH float32,
	ink, muted func() s.Color,
	reduced func() bool,
) ui.Element {
	if fontSize <= 0 {
		fontSize = 13
	}
	if rowH <= 0 {
		rowH = fontSize * 1.5
	}
	c := ui.Current()
	origin := c.Now()
	shimmerVals := roseShimmerShader.NewValues()
	lblBox := ui.Box().Key(key).Style(s.Height(rowH), s.NoShrink(true)).Style(s.Width(func() s.Length {
		txt := ""
		if label != nil {
			txt = label()
		}
		if txt == "" {
			return s.Px(0)
		}
		lay := c.ShapeText(txt, s.Of(s.FontSize(fontSize), s.FontWeight(500)), 0)
		return s.Px(lay.Width + 2)
	}))
	lblBox.Draw(func(painter *ui.Painter, rect ui.Rect) {
		txt := ""
		if label != nil {
			txt = ui.Untrack(label)
		}
		if txt == "" || rect.W <= 0 || rect.H <= 0 {
			return
		}
		red := (reduced != nil && ui.Untrack(reduced)) || painter.ReduceMotion()
		baseCol := s.RGBA(20, 20, 20, 0.55)
		if muted != nil {
			baseCol = ui.Untrack(muted)
		}
		litCol := s.RGB(20, 20, 20)
		if ink != nil {
			litCol = ui.Untrack(ink)
		}
		lay := painter.ShapeText(txt, s.Of(s.FontSize(fontSize), s.FontWeight(500)), 0)
		ty := rect.Y + (rect.H-lay.Height)*0.5
		if red {
			painter.Text(lay, rect.X, ty, baseCol)
			return
		}
		painter.AnimationFrameRate(30)
		phase := float32(math.Mod(float64(painter.Now().Sub(origin).Milliseconds()), RoseShimmerPeriodMs) / RoseShimmerPeriodMs)
		shimmerVals.Color(roseShimmerBase, baseCol).Color(roseShimmerLit, litCol).Float(roseShimmerPhase, phase)
		textBox := ui.Rect{X: rect.X, Y: ty, W: max(lay.Width, 1), H: max(lay.Height, 1)}
		roseShimmerShader.Fill(painter, textBox, shader.Options{Values: shimmerVals}, func() {
			painter.Text(lay, rect.X, ty, s.RGB(255, 255, 255))
		})
	})
	return lblBox
}
