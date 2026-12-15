// content_switch.go 提供全站统一的内容切换微升显影控制器（ContentReveal），
// 基于纯 GPU LiveOpacity + LivePose（零过冲临界阻尼弹簧 + EaseEnter 曲线），支持方向感知、高速打断、减弱动效瞬切与稳态 0fps 停钟。
package motion

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// 全站内容切换与标题轻换字参数（对齐 Arc UI Calm Motion：克制 6px 纵向呼吸位移 + 防闪白起手透明度）。
const (
	ContentSwitchOffsetY    float32 = 6.0
	ContentSwitchStartAlpha float32 = 0.28
	ContentSwitchSpringDur          = 280 * time.Millisecond
	LabelSwapOffsetY        float32 = 3.5
	LabelSwapStartAlpha     float32 = 0.18
	LabelSwapSpringDur              = 220 * time.Millisecond
	contentRevealPrecision          = 0.05
)

// ContentRevealPreset 指定内容切换微升显影的预设档位。
type ContentRevealPreset uint8

const (
	// RevealContent 用于主内容面板（设置页主体、会话消息流、欢迎页、插件详情）切换：
	// Opacity 0.28→1.0（210ms EaseEnter）+ Y ±6px→0（280ms 零过冲弹簧）。
	RevealContent ContentRevealPreset = iota
	// RevealLabel 用于顶部标题与面包屑轻换字：
	// Opacity 0.18→1.0（180ms EaseEnter）+ Y ±3.5px→0（220ms 零过冲弹簧）。
	RevealLabel
)

// ContentSwitchOpacityAnim 返回主内容区微升显影的透明度入场动画规格。
func ContentSwitchOpacityAnim() ui.Animation {
	return ui.Animation{Duration: DurationContentSwitch, Ease: EaseEnter, NonMotion: true}
}

// ContentSwitchPoseAnim 返回主内容区微升显影的零过冲平滑弹簧位移规格。
func ContentSwitchPoseAnim() ui.Animation {
	return ui.Animation{
		Spring: ui.SpringOptions{
			Duration:  ContentSwitchSpringDur,
			Bounce:    0,
			Precision: contentRevealPrecision,
		},
	}
}

// LabelSwapOpacityAnim 返回标题与面包屑轻换字的透明度入场动画规格。
func LabelSwapOpacityAnim() ui.Animation {
	return ui.Animation{Duration: DurationLabelSwap, Ease: EaseEnter, NonMotion: true}
}

// LabelSwapPoseAnim 返回标题与面包屑轻换字的零过冲平滑弹簧位移规格。
func LabelSwapPoseAnim() ui.Animation {
	return ui.Animation{
		Spring: ui.SpringOptions{
			Duration:  LabelSwapSpringDur,
			Bounce:    0,
			Precision: contentRevealPrecision,
		},
	}
}

// ContentReveal 驱动单个内容容器或标题节点的纯 GPU 透明显影与纵向呼吸落定，
// 稳态（alpha=1, y=0）严格 0fps 停钟，不触发布局重算。
type ContentReveal struct {
	alpha       *ui.Animated
	offsetY     *ui.Animated
	opacityAnim ui.Animation
	poseAnim    ui.Animation
	startAlpha  float32
	offsetMag   float32
}

// NewContentReveal 创建初始处于稳态 (alpha=1, y=0) 的内容切换控制器（首帧挂载静止无闪烁）。
func NewContentReveal(preset ContentRevealPreset) *ContentReveal {
	opAnim, poseAnim, startA, offY := contentRevealParams(preset)
	return &ContentReveal{
		alpha:       ui.NewAnimated(1, opAnim),
		offsetY:     ui.NewAnimated(0, poseAnim),
		opacityAnim: opAnim,
		poseAnim:    poseAnim,
		startAlpha:  startA,
		offsetMag:   offY,
	}
}

// NewContentRevealEntering 创建挂载瞬间即以微升显影入场的控制器（reduced 为真时直接落于稳态）。
func NewContentRevealEntering(preset ContentRevealPreset, dir int, reduced bool) *ContentReveal {
	r := NewContentReveal(preset)
	if !reduced {
		r.Trigger(dir, false)
	}
	return r
}

func contentRevealParams(preset ContentRevealPreset) (opAnim, poseAnim ui.Animation, startA, offY float32) {
	if preset == RevealLabel {
		return LabelSwapOpacityAnim(), LabelSwapPoseAnim(), LabelSwapStartAlpha, LabelSwapOffsetY
	}
	return ContentSwitchOpacityAnim(), ContentSwitchPoseAnim(), ContentSwitchStartAlpha, ContentSwitchOffsetY
}

// Trigger 触发一次可打断的微升显影：dir >= 0 时自下而上（+offsetY → 0），dir < 0 时自上而下（-offsetY → 0）；
// reduced 为真时立刻零帧瞬切至稳态。
func (r *ContentReveal) Trigger(dir int, reduced bool) {
	if r == nil {
		return
	}
	if reduced {
		r.Reset()
		return
	}
	startY := r.offsetMag
	if dir < 0 {
		startY = -r.offsetMag
	}
	r.alpha.Jump(r.startAlpha)
	r.alpha.Animate(1, r.opacityAnim)
	r.offsetY.Jump(startY)
	r.offsetY.Animate(0, r.poseAnim)
}

// Reset 立即归零至稳态 (alpha=1, y=0) 并停止任何进行中的动画，用于切入内嵌原生 WebView 等无需叠层变换的场景。
func (r *ContentReveal) Reset() {
	if r == nil {
		return
	}
	r.alpha.Jump(1)
	r.offsetY.Jump(0)
}

// Attr 返回绑定纯 GPU LiveOpacity 与 LivePose 的 style.Attr，可直接附加至容器 .Style(...)。
func (r *ContentReveal) Attr() s.Attr {
	if r == nil {
		return s.Attr{}
	}
	return s.Of(
		ui.LiveOpacity(r.alpha),
		ui.LivePose(ui.AnimatedPose{Y: r.offsetY}),
	)
}

// OpacityAttr 仅返回纯 GPU LiveOpacity 显影属性（零位偏移），供内部已自带独立位移动效或要求输入控件零垂直跳变的容器使用。
func (r *ContentReveal) OpacityAttr() s.Attr {
	if r == nil {
		return s.Attr{}
	}
	return ui.LiveOpacity(r.alpha)
}

// Alpha 无订阅地读取当前显影透明度 [0, 1]，供单测与探针观测。
func (r *ContentReveal) Alpha() float32 {
	if r == nil {
		return 1
	}
	return r.alpha.Peek()
}

// OffsetY 无订阅地读取当前纵向呼吸偏移量（单位 DIP），稳态为 0。
func (r *ContentReveal) OffsetY() float32 {
	if r == nil {
		return 0
	}
	return r.offsetY.Peek()
}

// Settled 报告透明度与位移弹簧是否均已收敛至稳态（0fps）。
func (r *ContentReveal) Settled() bool {
	if r == nil {
		return true
	}
	return r.alpha.Settled() && r.offsetY.Settled()
}
