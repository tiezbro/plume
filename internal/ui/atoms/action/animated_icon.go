// animated_icon.go 参考 Lucide Animated（lucide-animated.com）提供全站原生分段 SVG 悬停微动效引擎。
// 所有子图层共享 24×24 坐标系与 1.85 线宽：静息态与原 Lucide 图标像素级重合，悬停时按物理部件语义做克制弹簧联动，
// 开启减少动态效果（reduced=true）时自动退回单层静态绘制，零多余重绘。
package action

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/theme"
)

func animSVG(body string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.85" stroke-linecap="round" stroke-linejoin="round">` + body + `</svg>`))
}

var (
	// 弹簧动效参数（对齐 Lucide Animated 克制而带物理回弹的手感，兼顾快速收敛零持续重绘）
	iconSpringSnappy = ui.Animation{Spring: ui.SpringOptions{Duration: 260 * time.Millisecond, Bounce: 0.22}}
	iconSpringBouncy = ui.Animation{Spring: ui.SpringOptions{Duration: 310 * time.Millisecond, Bounce: 0.28}}
	iconSpringSmooth = ui.Animation{Spring: ui.SpringOptions{Duration: 320 * time.Millisecond, Bounce: 0.14}}
)

type iconMotionLayer struct {
	suffix   string
	svg      *ui.SVG
	originX  float32
	originY  float32
	hasOrig  bool
	hoverPos s.Transform
	anim     ui.Animation
}

// animatedIconLayers 按 Lucide 图标指针返回部件级分段微动效图层表；未命中时返回 nil 走通用轻浮兜底。
func animatedIconLayers(icon *ui.SVG) []iconMotionLayer {
	if layers := animatedCoreIconLayers(icon); len(layers) > 0 {
		return layers
	}
	if layers := animatedUIIconLayers(icon); len(layers) > 0 {
		return layers
	}
	return animatedExtIconLayers(icon)
}

// HasAnimatedLayers 报告指定 Lucide 图标是否具备专属多部件路径级微动效定义。
func HasAnimatedLayers(icon *ui.SVG) bool {
	return len(animatedIconLayers(icon)) > 0
}

// scaleIconMotionPose 按实际图标渲染尺寸自适应缩放位移幅度，保证 11px 迷你钮到 24px 大图标位移比例统一和谐。
func scaleIconMotionPose(p s.Transform, size float32) s.Transform {
	if p.X == 0 && p.Y == 0 {
		return p
	}
	k := size / 16
	if k < 0.72 {
		k = 0.72
	} else if k > 1.25 {
		k = 1.25
	}
	p.X *= k
	p.Y *= k
	return p
}

// AnimatedIcon 渲染由显式悬停值（bool / func() bool / *ui.Signal[bool] / *ui.Memo[bool] / *ui.Async[bool]）
// 驱动的 Lucide Animated 部件级分段弹簧微动效图标。
// fg 为零值时继承父级 TextColor，内部实时遵循当前作用域 theme.Reduced()。
func AnimatedIcon[H ui.BoolValue](key string, icon *ui.SVG, size float32, fg s.Color, hovered H) {
	renderAnimatedIcon(key, icon, size, fg, func(pose s.Transform) s.Attr {
		return hoverWhenAttr(hovered, s.Pose(pose))
	})
}

// AnimatedIconGroup 渲染跟随最近祖先 Element.Group() 悬停状态的 Lucide Animated 分段弹簧微动效图标。
// 全程使用 MyGo 1.0 零绑定 s.GroupHover + ui.Animate，无需额外信号或 OnHover 回调；
// fg 为零值时继承父级 TextColor，内部实时遵循当前作用域 theme.Reduced()。
func AnimatedIconGroup(key string, icon *ui.SVG, size float32, fg s.Color) {
	renderAnimatedIcon(key, icon, size, fg, func(pose s.Transform) s.Attr {
		return s.GroupHover(s.Pose(pose))
	})
}

func hoverWhenAttr(hovered any, attrs ...s.Attr) s.Attr {
	switch x := hovered.(type) {
	case bool:
		return s.When(x, attrs...)
	case func() bool:
		return s.When(x, attrs...)
	case *ui.Signal[bool]:
		return s.When(x, attrs...)
	case *ui.Memo[bool]:
		return s.When(x, attrs...)
	case *ui.Async[bool]:
		return s.When(x.Get, attrs...)
	default:
		return s.Attr{}
	}
}

func optionalTextColor(fg s.Color) s.Attr {
	if !fg.IsSet() {
		return s.Attr{}
	}
	return s.TextColor(fg)
}

func animatedIconMotionAttr(r ui.Reader[theme.Palette], reducedFn func() bool, makeHover func(s.Transform) s.Attr, pose s.Transform, anim ui.Animation) s.Attr {
	hoverAttr := s.Of(
		makeHover(pose),
		ui.Animate(&ui.Transition{Animation: anim, Pose: true}),
	)
	enabledFn := theme.ControlMotionEnabled(r, reducedFn)
	return s.Dynamic(func() s.Attr {
		if !enabledFn() {
			return s.Attr{}
		}
		return hoverAttr
	})
}

func renderAnimatedIcon(key string, icon *ui.SVG, size float32, fg s.Color, makeHover func(s.Transform) s.Attr) {
	if icon == nil {
		return
	}
	fgAttr := optionalTextColor(fg)
	r, _ := theme.BoundReader()
	var reducedFn func() bool
	if r == nil {
		reducedFn = theme.Reduced()
	}
	stage := ui.Box().Key(key+"-stage").Style(
		s.Width(size), s.Height(size),
		s.Align(s.Center), s.Justify(s.Center),
		s.NoShrink(true),
		fgAttr,
	)
	layers := animatedIconLayers(icon)
	if len(layers) == 0 {
		hoverPose := scaleIconMotionPose(s.Transform{Y: -0.6, Scale: 1.06}, size)
		stage.Children(func() {
			ui.Icon(icon).Key(key+"-glyph").Style(
				s.Width(size), s.Height(size),
				animatedIconMotionAttr(r, reducedFn, makeHover, hoverPose, iconSpringSnappy),
			)
		})
		return
	}
	stage.Children(func() {
		for _, layer := range layers {
			attrs := make([]s.Attr, 0, 7)
			attrs = append(attrs,
				s.Position(s.Absolute),
				s.Left(0),
				s.Top(0),
				s.Width(size),
				s.Height(size),
			)
			if layer.hasOrig {
				attrs = append(attrs, s.Origin(layer.originX, layer.originY))
			}
			pose := scaleIconMotionPose(layer.hoverPos, size)
			if pose != (s.Transform{}) {
				// s.Pose 会覆写 Transform 全量字段，因此若图层声明了自定义枢轴，必须一并写入 pose。
				if layer.hasOrig {
					pose.OriginX = s.Frac(layer.originX)
					pose.OriginY = s.Frac(layer.originY)
				}
				attrs = append(attrs, animatedIconMotionAttr(r, reducedFn, makeHover, pose, layer.anim))
			}
			ui.Icon(layer.svg).Key(key + "-" + layer.suffix).Style(attrs...)
		}
	})
}
