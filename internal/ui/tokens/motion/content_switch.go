// content_switch.go 提供全站统一的内容切换显影控制器（ContentReveal），
// 基于纯 GPU LiveOpacity + LivePose，实时读取窗口级 motion.Profile（默认清透零位移淡入、轻息微移、聚焦安全缩放、瞬切零帧落定），
// 支持方向感知、连续切换不跌暗、大容器单边缩放 <= 3 DIP 上限与稳态 0fps 停钟。
package motion

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// 内容切换与标题轻换字默认参数常量（对齐「清透」默认方案：零位移、高起手透明度、短促收束）。
const (
	ContentSwitchOffsetY    float32 = 0.0
	ContentSwitchStartAlpha float32 = 0.84
	ContentSwitchSpringDur          = 140 * time.Millisecond
	LabelSwapOffsetY        float32 = 0.0
	LabelSwapStartAlpha     float32 = 0.90
	LabelSwapSpringDur              = 90 * time.Millisecond
	contentRevealPrecision          = 0.05
	rapidSwitchWindow               = 80 * time.Millisecond
)

// ContentRevealPreset 指定内容切换显影控制器所属的语义域（主内容切换或标题/面包屑轻换字）。
type ContentRevealPreset uint8

const (
	// RevealContent 用于主内容面板（设置页主体、会话消息流、欢迎页、插件详情、面板 Tab）切换。
	RevealContent ContentRevealPreset = iota
	// RevealLabel 用于顶部标题与面包屑轻换字（恒定零位移、零缩放）。
	RevealLabel
)

// ContentSwitchOpacityAnim 返回当前窗口 Profile 对应的主内容区透明度入场动画规格。
func ContentSwitchOpacityAnim() ui.Animation {
	rp := Peek().Content
	if rp.Duration <= 0 {
		return ui.Animation{Duration: -1}
	}
	return ui.Animation{Duration: rp.Duration, Ease: Curve(rp.Curve), NonMotion: true}
}

// ContentSwitchPoseAnim 返回当前窗口 Profile 对应的主内容区单调缓出姿态动画规格。
func ContentSwitchPoseAnim() ui.Animation {
	rp := Peek().Content
	if rp.Duration <= 0 {
		return ui.Animation{Duration: -1}
	}
	return ui.Animation{Duration: rp.Duration, Ease: Curve(rp.Curve)}
}

// LabelSwapOpacityAnim 返回当前窗口 Profile 对应的标题轻换字透明度入场动画规格。
func LabelSwapOpacityAnim() ui.Animation {
	rp := Peek().Label
	if rp.Duration <= 0 {
		return ui.Animation{Duration: -1}
	}
	return ui.Animation{Duration: rp.Duration, Ease: Curve(rp.Curve), NonMotion: true}
}

// LabelSwapPoseAnim 返回标题轻换字的静态/单调姿态动画规格。
func LabelSwapPoseAnim() ui.Animation {
	rp := Peek().Label
	if rp.Duration <= 0 {
		return ui.Animation{Duration: -1}
	}
	return ui.Animation{Duration: rp.Duration, Ease: Curve(rp.Curve)}
}

// ContentReveal 驱动单个内容容器或标题节点的纯 GPU 显影与可选轻姿态落定，
// 稳态（alpha=1, y=0, scale=1）严格 0fps 停钟，不触发布局重算。
type ContentReveal struct {
	preset      ContentRevealPreset
	reader      ui.Reader[Profile]
	ctx         *ui.Context
	alpha       *ui.Animated
	offsetY     *ui.Animated
	scale       *ui.Animated
	boundEl     ui.Element
	hasBoundEl  bool
	lastTrigger time.Time
}

// NewContentReveal 创建初始处于稳态 (alpha=1, y=0, scale=1) 的内容切换控制器（首帧挂载静止无闪烁）。
func NewContentReveal(preset ContentRevealPreset) *ContentReveal {
	return NewContentRevealWithReader(preset, Reader())
}

// NewContentRevealWithReader 使用显式 Profile 读取器创建内容切换控制器（供预览舞台或单测隔离使用）。
func NewContentRevealWithReader(preset ContentRevealPreset, reader ui.Reader[Profile]) *ContentReveal {
	if reader == nil {
		reader = Reader()
	}
	ctx := safeMotionContext()
	baseAnim := ui.Animation{Duration: 140 * time.Millisecond, Ease: EaseOut, NonMotion: true}
	poseAnim := ui.Animation{Duration: 140 * time.Millisecond, Ease: EaseOut}
	r := &ContentReveal{
		preset:  preset,
		reader:  reader,
		ctx:     ctx,
		alpha:   ui.NewAnimated(1, baseAnim),
		offsetY: ui.NewAnimated(0, poseAnim),
		scale:   ui.NewAnimated(1, poseAnim),
	}
	// 运行中若热切换至减少动态效果或全局瞬切，立即收束在途轨迹至终态 0fps。
	if ctx != nil {
		first := true
		ui.Watch(func() bool {
			return reader.Get().IsInstant()
		}, func(instant, _ bool) {
			if first {
				first = false
				return
			}
			if instant {
				r.Reset()
			}
		})
	}
	return r
}

// NewContentRevealEntering 创建挂载瞬间即以显影入场的控制器（reduced 为真或瞬切时直接落于稳态）。
func NewContentRevealEntering(preset ContentRevealPreset, dir int, reduced bool) *ContentReveal {
	r := NewContentReveal(preset)
	if !reduced {
		r.Trigger(dir, false)
	}
	return r
}

// BindBounds 绑定实际内容容器元素，用于在「聚焦」方案下按容器实时尺寸将单边缩放位移严控在 3 DIP 内。
func (r *ContentReveal) BindBounds(el ui.Element) {
	if r == nil {
		return
	}
	r.boundEl = el
	r.hasBoundEl = true
}

// Trigger 按当前窗口实时 Profile 触发一次可打断显影：
// 清透仅做高起手纯淡入（零位移零缩放），轻息叠加方向微移（±2 DIP），聚焦叠加容器安全中心缩放（单边 <= 3 DIP）；
// reduced 为真或瞬切策略生效时立刻零帧落定稳态。
func (r *ContentReveal) Trigger(dir int, reduced bool) {
	if r == nil {
		return
	}
	var w, h float32
	if r.hasBoundEl {
		b := r.boundEl.LayoutBounds()
		w, h = b.W, b.H
	}
	r.TriggerWithSize(dir, reduced, w, h)
}

// TriggerWithSize 使用显式容器尺寸触发一次可打断显影（供已知容器宽高或单元测试精确验证安全缩放边界）。
func (r *ContentReveal) TriggerWithSize(dir int, reduced bool, width, height float32) {
	if r == nil {
		return
	}
	prof := r.reader.Peek()
	if reduced || prof.Reduced || prof.Instant {
		r.Reset()
		return
	}
	rp := prof.Content
	if r.preset == RevealLabel {
		rp = prof.Label
	}
	if rp.Duration <= 0 {
		r.Reset()
		return
	}

	now := time.Now()
	if r.ctx != nil {
		now = r.ctx.Now()
	} else if c := safeMotionContext(); c != nil {
		now = c.Now()
	}
	rapid := !r.lastTrigger.IsZero() && now.Sub(r.lastTrigger) < rapidSwitchWindow
	r.lastTrigger = now

	inFlight := !ui.Untrack(r.alpha.Settled)
	startAlpha := rp.StartAlpha
	if inFlight {
		// 连切打断时从当前可见透明度向上衔接，避免反复跌暗引起闪烁。
		startAlpha = max(startAlpha, r.alpha.Peek())
	}

	var startY float32
	if r.preset != RevealLabel && rp.OffsetDIP > 0 && !rapid {
		startY = rp.OffsetDIP
		if dir < 0 {
			startY = -rp.OffsetDIP
		}
	}

	startScale := float32(1)
	if r.preset != RevealLabel && rp.StartScale < 1 && !rapid {
		startScale = BoundedStartScale(width, height, rp.StartScale)
	}

	if startAlpha >= 0.999 && startY == 0 && startScale >= 0.9999 {
		r.Reset()
		return
	}

	ease := Curve(rp.Curve)
	opAnim := ui.Animation{Duration: rp.Duration, Ease: ease, NonMotion: true}
	poseAnim := ui.Animation{Duration: rp.Duration, Ease: ease}

	if startAlpha < 0.999 {
		r.alpha.Jump(startAlpha)
		r.alpha.Animate(1, opAnim)
	} else {
		r.alpha.Jump(1)
	}

	if startY != 0 {
		r.offsetY.Jump(startY)
		r.offsetY.Animate(0, poseAnim)
	} else {
		r.offsetY.Jump(0)
	}

	if startScale < 0.9999 {
		r.scale.Jump(startScale)
		r.scale.Animate(1, poseAnim)
	} else {
		r.scale.Jump(1)
	}
}

// Reset 立即归零至稳态 (alpha=1, y=0, scale=1) 并停止任何进行中的动画。
func (r *ContentReveal) Reset() {
	if r == nil {
		return
	}
	r.alpha.Jump(1)
	r.offsetY.Jump(0)
	r.scale.Jump(1)
}

// Attr 返回绑定纯 GPU LiveOpacity 与 LivePose（Y + Scale）的 style.Attr。
// 标题预设（RevealLabel）永久只做透明度显影，自动跳过 LivePose 以零额外变换层开销。
func (r *ContentReveal) Attr() s.Attr {
	if r == nil {
		return s.Attr{}
	}
	if r.preset == RevealLabel {
		return ui.LiveOpacity(r.alpha)
	}
	return s.Of(
		ui.LiveOpacity(r.alpha),
		ui.LivePose(ui.AnimatedPose{Y: r.offsetY, Scale: r.scale}),
	)
}

// OpacityAttr 仅返回纯 GPU LiveOpacity 显影属性（严格零位偏移与零缩放），供欢迎页、输入框或内嵌原生容器使用。
func (r *ContentReveal) OpacityAttr() s.Attr {
	if r == nil {
		return s.Attr{}
	}
	return ui.LiveOpacity(r.alpha)
}

// Alpha 无订阅地读取当前显影透明度 [0, 1]。
func (r *ContentReveal) Alpha() float32 {
	if r == nil {
		return 1
	}
	return r.alpha.Peek()
}

// OffsetY 无订阅地读取当前纵向偏移量（单位 DIP），稳态与清透默认恒为 0。
func (r *ContentReveal) OffsetY() float32 {
	if r == nil {
		return 0
	}
	return r.offsetY.Peek()
}

// Scale 无订阅地读取当前中心缩放比例，稳态与清透/轻息默认恒为 1。
func (r *ContentReveal) Scale() float32 {
	if r == nil {
		return 1
	}
	return r.scale.Peek()
}

// Settled 报告透明度、位移与缩放轨迹是否全部收敛至稳态（0fps）。
func (r *ContentReveal) Settled() bool {
	if r == nil {
		return true
	}
	return r.alpha.Settled() && r.offsetY.Settled() && r.scale.Settled()
}
