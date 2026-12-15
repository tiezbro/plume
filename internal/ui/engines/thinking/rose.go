// rose.go 实现三叶玫瑰曲线（r = cos 3θ）等待动画的 GPU 实例化 SDF 着色器、CPU 降级渲染与 1.6s 扫光标签。
package thinking

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

const (
	// RoseFrameRate 控制三叶玫瑰曲线平滑追踪帧率（60fps）。
	RoseFrameRate = 60
	// RoseAngularSpeed 定义轨迹头沿 r = cos 3θ 行进的角速度（2 rad/s）。
	RoseAngularSpeed = 2.0
	// RoseTrailArc 定义高亮拖尾覆盖的弧度长度（1.6 rad）。
	RoseTrailArc = 1.6
	// RoseShimmerPeriodMs 定义旁侧「Thinking」标签亮带扫过周期（1.6s）。
	RoseShimmerPeriodMs = 1600.0
	// RoseEnterDelay 是首块若在 300ms 内到达则跳过等待态的门槛。
	RoseEnterDelay = 300 * time.Millisecond
	// RoseEnterDuration 是等待态从 scale 0.9 淡入的时长（280ms）。
	RoseEnterDuration = 280 * time.Millisecond
	// RoseExitDuration 是首块到达后平滑淡出的时长（200ms）。
	RoseExitDuration = 200 * time.Millisecond

	roseGuideSegments = 96
	roseTrailSegments = 48
	roseUnitSpace     = 64.0
	roseRadiusUnits   = 26.0
	roseGuideWidth    = 2.4
	roseGuideAlpha    = 0.18
)

// roseSmoothShader 在单个 Quad 内解析计算三叶玫瑰曲线（r = cos 3θ）底轨与渐变粗细拖尾的精确 SDF 覆盖，
// 以 max 合成替代多段半透明胶囊叠加，彻底消除 20×20px 小尺寸下的顶点叠脏与边缘锯齿毛刺。
var roseSmoothShader = shader.MustCompile(`package main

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

func rosePt(th float) vec2 {
	r := 25.2 * cos(3.0*th)
	ang := th - 1.5707963268
	return vec2(32.0+r*cos(ang), 32.0+r*sin(ang))
}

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

	// 约 1.25 物理像素的亚像素抗锯齿柔边，小尺寸下无阶梯毛刺。
	pxPerUnit := max(side*pixelScale()/64.0, 0.2)
	aa := max(1.25/pxPerUnit, 0.75)

	// 1. 完整闭合三叶底轨（θ ∈ [0, π]），取最小距离实现绝对均匀透明度、零顶点叠黑。
	dGuide := 1e6
	prev := rosePt(0.0)
	for i := 1; i <= 54; i++ {
		th := 3.1415926536 * float(i) / 54.0
		cur := rosePt(th)
		dGuide = min(dGuide, segDist(p, prev, cur))
		prev = cur
	}
	aGuide := 0.28 * smoothCov(dGuide, 1.60, aa)

	// 2. 丝滑圆帽渐变拖尾：MAX 合成防重叠变黑。
	aTrail := 0.0
	if Reduced < 0.5 {
		head := 2.0 * Elapsed
		tail := head - 1.65
		prev = rosePt(tail)
		for i := 1; i <= 30; i++ {
			sMid := (float(i) - 0.5) / 30.0
			th := tail + 1.65*float(i)/30.0
			cur := rosePt(th)
			d := segDist(p, prev, cur)
			rad := 0.5 * (1.2 + 6.0*pow(sMid, 0.85))
			aSeg := pow(sMid, 1.75) * smoothCov(d, rad, aa)
			aTrail = max(aTrail, aSeg)
			prev = cur
		}
	} else {
		// 减弱动效静态代表帧：柔和点亮顶部花瓣微弧，保持视觉重心。
		prev = rosePt(-0.45)
		for i := 1; i <= 12; i++ {
			sMid := (float(i) - 0.5) / 12.0
			th := -0.45 + 0.90*float(i)/12.0
			cur := rosePt(th)
			d := segDist(p, prev, cur)
			aSeg := (0.35 + 0.45*sin(sMid*3.1415926536)) * smoothCov(d, 2.2, aa)
			aTrail = max(aTrail, aSeg)
			prev = cur
		}
	}

	outA := InkColor.a * max(aGuide, aTrail)
	if outA <= 0.002 {
		return vec4(0.0)
	}
	return vec4(InkColor.rgb*outA, outA)
}
`)

var (
	roseInkUniform     = roseSmoothShader.Uniform("InkColor")
	roseElapsedUniform = roseSmoothShader.Uniform("Elapsed")
	roseReducedUniform = roseSmoothShader.Uniform("Reduced")
)

// roseShimmerShader 在 1.6s 周期内令一道亮色光带扫过 Thinking 标签文字。
var roseShimmerShader = shader.MustCompile(`package main

var BaseColor vec4
var LitColor vec4
var Phase float

func Fragment(dst vec4, pos vec2) vec4 {
	sz := rectSize()
	w := max(sz.x, 1.0)
	// 光带从左外侧 -0.4w 扫至右外侧 +1.4w，平滑高斯过渡。
	center := (-0.4 + 1.8*Phase) * w
	half := max(w*0.28, 16.0)
	dist := abs(pos.x - center) / half
	t := clamp(1.0-dist, 0.0, 1.0)
	glow := t * t * (3.0 - 2.0*t)
	col := mix(BaseColor, LitColor, glow)
	return vec4(col.rgb*col.a, col.a)
}
`)

var (
	roseShimmerBase  = roseShimmerShader.Uniform("BaseColor")
	roseShimmerLit   = roseShimmerShader.Uniform("LitColor")
	roseShimmerPhase = roseShimmerShader.Uniform("Phase")
)

// RoseSegment 描述 64 单位空间内的一段胶囊线段几何，用于渲染与单测断言。
type RoseSegment struct {
	X1, Y1 float64
	X2, Y2 float64
	Radius float64
	Alpha  float64
}

// RosePoint 计算极坐标三叶玫瑰曲线 r = cos(3θ) 在 64×64 单位空间内的笛卡尔坐标。
func RosePoint(theta float64) (x, y float64) {
	r := roseRadiusUnits * math.Cos(3*theta)
	// 旋转 -π/2 使主花瓣自然居中向上，视觉重心端正。
	angle := theta - math.Pi/2
	return 32.0 + r*math.Cos(angle), 32.0 + r*math.Sin(angle)
}

// BuildRoseSegments 生成某时刻 elapsedSec 下的底轨与追踪轨迹胶囊线段集合（reduced=true 时冻结静态代表帧）。
func BuildRoseSegments(elapsedSec float64, reduced bool, dst []RoseSegment) []RoseSegment {
	out := dst[:0]
	// 1. 完整底轨（θ ∈ [0, π] 恰好闭合三瓣玫瑰），宽 2.4 单位、不透明度 18%。
	guideRad := roseGuideWidth * 0.5
	px, py := RosePoint(0)
	for i := 1; i <= roseGuideSegments; i++ {
		th := math.Pi * float64(i) / float64(roseGuideSegments)
		nx, ny := RosePoint(th)
		out = append(out, RoseSegment{X1: px, Y1: py, X2: nx, Y2: ny, Radius: guideRad, Alpha: roseGuideAlpha})
		px, py = nx, ny
	}
	if reduced {
		return out
	}
	// 2. 轨迹点以 2 rad/s 前进，拖尾长 1.6 rad：从尾 s=0 到头 s=1，透明度 s^1.8、线宽 0.4 + 7*s^0.9。
	head := RoseAngularSpeed * elapsedSec
	tail := head - RoseTrailArc
	px, py = RosePoint(tail)
	for i := 1; i <= roseTrailSegments; i++ {
		sMid := (float64(i) - 0.5) / float64(roseTrailSegments)
		th := tail + RoseTrailArc*float64(i)/float64(roseTrailSegments)
		nx, ny := RosePoint(th)
		alpha := math.Pow(sMid, 1.8)
		width := 0.4 + 7.0*math.Pow(sMid, 0.9)
		if alpha > 0.005 {
			out = append(out, RoseSegment{
				X1: px, Y1: py, X2: nx, Y2: ny,
				Radius: width * 0.5,
				Alpha:  alpha,
			})
		}
		px, py = nx, ny
	}
	return out
}

// RoseScratch 归属单个三叶玫瑰元素复用几何与实例化缓冲，实现 60fps 零每帧堆分配。
type RoseScratch struct {
	segs  []RoseSegment
	quads []ui.Rect
	data  []float32
	vals  *shader.Values
}

// PaintRoseFrame 使用单 Quad 解析抗锯齿 GPU 着色器将零毛刺三叶玫瑰曲线绘制到 box 中，仅使用指定墨色 ink。
func PaintRoseFrame(painter *ui.Painter, box ui.Rect, elapsedSec float64, ink s.Color, reduced bool, scratch *RoseScratch) {
	if painter == nil || box.W <= 0 || box.H <= 0 {
		return
	}
	if scratch == nil {
		scratch = &RoseScratch{}
	}
	if scratch.vals == nil {
		scratch.vals = roseSmoothShader.NewValues()
	}
	red := float32(0)
	if reduced {
		red = 1
	}
	scratch.vals.Color(roseInkUniform, ink).
		Float(roseElapsedUniform, float32(elapsedSec)).
		Float(roseReducedUniform, red)
	roseSmoothShader.Draw(painter, box, shader.Options{Values: scratch.vals})
}

// DrawRoseWait 渲染完整的三叶玫瑰曲线 + 1.6s 扫光等待标签（如「Thinking」），尺寸为字号的 1.5 倍。
func DrawRoseWait(
	key string,
	label func() string,
	fontSize float32,
	ink func() s.Color,
	muted func() s.Color,
	reduced func() bool,
) ui.Element {
	if fontSize <= 0 {
		fontSize = 13
	}
	iconSide := float32(math.Round(float64(fontSize * 1.5)))
	rowH := max(iconSide, fontSize*1.5)
	c := ui.Current()
	origin := c.Now()
	scratch := &RoseScratch{}
	shimmerVals := roseShimmerShader.NewValues()

	row := ui.Row().Key(key).Style(s.Align(s.Center), s.Gap(6), s.Height(rowH), s.NoShrink(true))
	row.Children(func() {
		iconBox := ui.Box().Key(key+"-rose").Style(s.Width(iconSide), s.Height(iconSide), s.NoShrink(true))
		iconBox.AccessHidden(true)
		iconBox.Draw(func(painter *ui.Painter, rect ui.Rect) {
			red := (reduced != nil && ui.Untrack(reduced)) || painter.ReduceMotion()
			if !red {
				painter.AnimationFrameRate(RoseFrameRate)
			}
			elapsed := max(0.0, painter.Now().Sub(origin).Seconds())
			col := s.RGB(20, 20, 20)
			if ink != nil {
				col = ui.Untrack(ink)
			}
			PaintRoseFrame(painter, rect, elapsed, col, red, scratch)
		})

		lblBox := ui.Box().Key(key+"-label").Style(s.Height(rowH), s.NoShrink(true)).Style(s.Width(func() s.Length {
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
	})
	return row
}
