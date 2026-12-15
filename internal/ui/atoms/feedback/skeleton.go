// skeleton.go 提供 Plume 全站原生统一骨架屏原子（Skeleton / SkeletonLines / SkeletonCard），
// 支持矩形、文本行、胶囊、圆形与空心圆环占位，配色完全由 theme.Palette 驱动并遵循减弱动效与卸载 0fps 停钟。
package feedback

import (
	"fmt"
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/theme"
)

const skeletonShimmerPeriod = 1500 * time.Millisecond

// SkeletonShape 定义原生骨架屏占位块的几何形态。
type SkeletonShape uint8

const (
	// SkeletonRect 圆角矩形块占位（默认）。
	SkeletonRect SkeletonShape = iota
	// SkeletonText 单行文本占位（默认高度 12px，圆角 4px）。
	SkeletonText
	// SkeletonPill 全圆角胶囊占位（标签、按钮、徽标）。
	SkeletonPill
	// SkeletonCircle 圆形占位（头像、图标）。
	SkeletonCircle
	// SkeletonRing 空心圆环占位（环形图、进度环）。
	SkeletonRing
)

// SkeletonSpec 描述单个原生骨架屏占位块的尺寸、形态与减弱动效覆盖策略。
type SkeletonSpec struct {
	Key        string
	Shape      SkeletonShape
	Width      s.Length    // 0 时默认铺满父宽（Circle/Ring 缺省时自动与 Height 等宽）
	Height     float32     // <=0 时按 Shape 自动选取默认高度；FillHeight 为真且 >0 时作为最小高度
	FillHeight bool        // true 时纵向铺满父容器（Grow(1) + Height(Fill)）
	Radius     float32     // <=0 时按 Shape 与 theme.Palette 推导圆角
	RingWidth  float32     // 仅 SkeletonRing 生效，<=0 时默认取外径的 16%
	Reduced    func() bool // 可选外部减弱动效覆盖；自动与当前主题 ReducedOf 叠加
}

func resolveSkeletonDims(spec SkeletonSpec) (w s.Length, h float32) {
	h = spec.Height
	if h <= 0 {
		switch spec.Shape {
		case SkeletonText:
			h = 12
		case SkeletonPill:
			h = 22
		case SkeletonCircle:
			h = 36
		case SkeletonRing:
			h = 96
		default:
			h = 16
		}
	}
	w = spec.Width
	if w == 0 {
		if spec.Shape == SkeletonCircle || spec.Shape == SkeletonRing {
			w = s.Px(h)
		} else {
			w = s.Fill
		}
	}
	return w, h
}

func resolveSkeletonRadius(spec SkeletonSpec, cur theme.Palette, rect ui.Rect) float32 {
	if spec.Radius > 0 {
		return spec.Radius
	}
	switch spec.Shape {
	case SkeletonText:
		return 4
	case SkeletonPill:
		return min(rect.W, rect.H) * 0.5
	case SkeletonCircle:
		return min(rect.W, rect.H) * 0.5
	default:
		return min(cur.RSM, min(rect.W, rect.H)*0.5)
	}
}

// Skeleton 渲染统一原生骨架屏占位块，内置纯 GPU 柔和斜向扫光（圆环态为柔和呼吸），
// 挂载即动、卸载或开启减弱动效时立刻停钟（稳态严格 0fps）。
func Skeleton(spec SkeletonSpec) ui.Element {
	r := theme.Reader()
	palReduced := theme.ReducedOf(r)
	isReduced := func() bool {
		if spec.Reduced != nil && spec.Reduced() {
			return true
		}
		return palReduced()
	}

	w, h := resolveSkeletonDims(spec)
	attrs := []s.Attr{s.Width(w)}
	if spec.FillHeight {
		attrs = append(attrs, s.Grow(1), s.Height(s.Fill))
		if spec.Height > 0 {
			attrs = append(attrs, s.MinHeight(spec.Height))
		} else {
			attrs = append(attrs, s.MinHeight(0))
		}
	} else {
		attrs = append(attrs, s.Height(h))
	}
	if spec.Shape == SkeletonCircle || spec.Shape == SkeletonRing {
		attrs = append(attrs, s.NoShrink(true))
	}
	box := ui.Box()
	if spec.Key != "" {
		box.Key(spec.Key)
	}
	box.Style(attrs...)
	theme.RepaintOn(box, r)

	// 进度由主线程普通局部变量持有，Draw 回调严禁调用任何 Signal.Get()，避免订阅泄漏。
	phase := float32(-1)
	var elapsed time.Duration
	initRed := ui.Untrack(isReduced)
	if !initRed {
		phase = 0
	}

	loop := ui.OnFrame(func(f ui.Frame) bool {
		if ui.Untrack(isReduced) {
			if phase >= 0 {
				phase = -1
				box.Repaint()
			}
			return false
		}
		if f.Delta > 0 {
			elapsed += f.Delta
			if elapsed >= skeletonShimmerPeriod {
				elapsed %= skeletonShimmerPeriod
			}
		}
		phase = float32(elapsed.Seconds() / skeletonShimmerPeriod.Seconds())
		box.Repaint()
		return true
	})
	if initRed {
		loop.Stop()
	}
	syncReduced := func(red bool) {
		if red {
			if phase >= 0 {
				phase = -1
				loop.Stop()
				box.Repaint()
			}
			return
		}
		if phase < 0 {
			elapsed = 0
			phase = 0
			loop.Start()
			box.Repaint()
		}
	}
	// 使用 theme.WatchOn 监听窗口主题的 Reduced 热切，静态 theme.With 预览下零 StaticEffects。
	firstPalRed := true
	theme.WatchOn(r, func(_, _ theme.Palette) {
		if firstPalRed {
			firstPalRed = false
			return
		}
		syncReduced(ui.Untrack(isReduced))
	})
	if spec.Reduced != nil {
		firstSpecRed := true
		ui.Watch(spec.Reduced, func(_, _ bool) {
			if firstSpecRed {
				firstSpecRed = false
				return
			}
			syncReduced(ui.Untrack(isReduced))
		})
	}
	ui.OnCleanup(func() {
		loop.Stop()
	})

	box.Draw(func(painter *ui.Painter, rect ui.Rect) {
		if rect.W <= 0 || rect.H <= 0 {
			return
		}
		cur := r.Peek()
		baseAlpha := theme.Lerp(0.095, 0.13, cur.DarkMix)
		baseCol := cur.Ink.Alpha(baseAlpha)

		if spec.Shape == SkeletonRing {
			dim := min(rect.W, rect.H)
			ringW := spec.RingWidth
			if ringW <= 0 {
				ringW = max(float32(4), dim*0.16)
			}
			midR := max(float32(2), (dim-ringW)*0.5)
			col := baseCol
			if phase >= 0 {
				pulse := float32(0.5 - 0.5*math.Cos(float64(phase)*2*math.Pi))
				col = cur.Ink.Alpha(baseAlpha + theme.Lerp(0.04, 0.06, cur.DarkMix)*pulse)
			}
			painter.StrokePath((&ui.Path{}).Circle(rect.X+rect.W*0.5, rect.Y+rect.H*0.5, midR), ringW, col)
			return
		}

		rad := resolveSkeletonRadius(spec, cur, rect)
		painter.Fill(rect, baseCol, rad)
		if phase < 0 {
			return
		}
		// 柔和斜向流光自左外侧平稳滑过至右外侧，纯 GPU 线性渐变零 ClipMask。
		center := -0.35 + phase*1.70
		const halfBand float32 = 0.28
		lo := max(float32(0), center-halfBand)
		hi := min(float32(1), center+halfBand)
		if hi <= lo {
			return
		}
		mid := min(hi, max(lo, center))
		sheenCol := s.RGB(255, 255, 255).Alpha(theme.Lerp(0.55, 0.12, cur.DarkMix))
		clearCol := sheenCol.Alpha(0)
		painter.FillGradient(rect, ui.LinearGradient{
			Angle: 105,
			Stops: []ui.GradientStop{
				{Color: clearCol, At: lo},
				{Color: sheenCol, At: mid},
				{Color: clearCol, At: hi},
			},
		}, rad)
	})
	return box
}

// SkeletonLines 渲染多行自然错落宽度的文本行骨架占位（默认 3 行，高 12px、间距 8px）。
func SkeletonLines(key string, count int, lineH, gap float32) ui.Element {
	if count <= 0 {
		count = 3
	}
	if lineH <= 0 {
		lineH = 12
	}
	if gap <= 0 {
		gap = theme.Space8
	}
	widths := []float32{100, 88, 72, 92, 64}
	col := ui.Column().Style(s.Width(s.Fill), s.Gap(gap))
	if key != "" {
		col.Key(key)
	}
	col.Children(func() {
		for i := range count {
			pct := widths[i%len(widths)]
			if i == count-1 && count > 1 && pct > 76 {
				pct = 62
			}
			lineKey := ""
			if key != "" {
				lineKey = fmt.Sprintf("%s-%d", key, i)
			}
			Skeleton(SkeletonSpec{
				Key:    lineKey,
				Shape:  SkeletonText,
				Width:  s.Percent(pct),
				Height: lineH,
			})
		}
	})
	return col
}

// SkeletonCard 渲染带标准 Satin 卡片外框的统一骨架屏卡片（含标题粗条与指定行数的错落文本占位）。
func SkeletonCard(key string, lines int) ui.Element {
	if lines <= 0 {
		lines = 2
	}
	r := theme.Reader()
	card := ui.Column().Role(ui.RoleStatus).Style(
		s.Width(s.Fill),
		s.Padding(theme.Space12, theme.Space16),
		s.Gap(theme.Space10),
		s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	)
	if key != "" {
		card.Key(key)
	}
	card.Children(func() {
		titleKey := ""
		if key != "" {
			titleKey = key + "-title"
		}
		Skeleton(SkeletonSpec{Key: titleKey, Shape: SkeletonText, Width: s.Percent(38), Height: 14, Radius: 5})
		SkeletonLines(key+"-lines", lines, 11, theme.Space8)
	})
	return card
}
