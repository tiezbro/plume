// motion.go 定义全局动效曲线常量、过渡参数、气泡到达入场动画与旋转指示箭头。
package anim

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"

	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

const (
	// DecorativeFrameRate 是装饰性循环动画的帧率上限。
	DecorativeFrameRate = 60

	// 对齐旧 Plume theme.css 的自定义时长档位。
	plumeDurationQuick  = 120 * time.Millisecond // --plume-t-quick
	PlumeDurationBase   = 200 * time.Millisecond // --plume-t-base
	PlumeDurationReveal = 260 * time.Millisecond // --plume-t-reveal
	PlumeDurationSlow   = 300 * time.Millisecond // --plume-t-slow
	PlumeDurationArrive = 450 * time.Millisecond // --plume-t-arrive

	// userBubbleSentWindow 对齐旧 Plume UserBubble.tsx 的 SENT_JUST_NOW（3000ms）。
	userBubbleSentWindow = 3 * time.Second

	// ReturnGlideDuration 对齐旧 Plume useFollowBottom.ts 的 GLIDE_MS（点「回到底部」的滑行时长）。
	ReturnGlideDuration = 420 * time.Millisecond
)

var (
	easeSineInOut = ui.CubicBezier(0.455, 0.03, 0.515, 0.955)
	// EasePlumeOut 对齐旧 Plume theme.css 的 --plume-e-out。
	EasePlumeOut = ui.CubicBezier(0.165, 0.84, 0.44, 1)
	// EasePlumeSoft 对齐旧 Plume theme.css 的柔和曲线（推理点阵脉冲等）。
	EasePlumeSoft = ui.CubicBezier(0.4, 0, 0.2, 1)
	// easePlumeOvershoot 对齐旧 Plume theme.css 的 --plume-e-overshoot（用户气泡发出微弹）。
	easePlumeOvershoot = ui.CubicBezier(0.34, 1.3, 0.64, 1)
)

// AnimateToOrJump 透传 theme.AnimateToOrJump，构造尊重 reduced 的 1.0 响应式动画数值。
func AnimateToOrJump(target func() float32, anim ui.Animation, reduced func() bool) *ui.Animated {
	return theme.AnimateToOrJump(target, anim, reduced)
}

// JumpOrAnimate 透传 theme.JumpOrAnimate，在已有 *ui.Animated 上按 instant 瞬切或动画推进。
func JumpOrAnimate(a *ui.Animated, target float32, anim ui.Animation, instant bool) {
	theme.JumpOrAnimate(a, target, anim, instant)
}

// HoverFadeAnimation 返回悬停显隐与次要元素淡入淡出的标准非零即时动画（永远不返回零时长动画）。
func HoverFadeAnimation() ui.Animation {
	return ui.Animation{Duration: motion.DurationInstant, Ease: motion.EaseOut}
}

// FadeRevealOpacity 返回常驻占位元素的悬停显隐目标透明度（visible=true 为 1，否则 0）。
func FadeRevealOpacity(visible bool) float32 {
	if visible {
		return 1
	}
	return 0
}

// EaseOutCubic 对齐旧 Plume useFollowBottom.ts 的 1 - (1 - progress)^3。
func EaseOutCubic(t float32) float32 {
	u := 1 - t
	return 1 - u*u*u
}

// VerticalRollTransition 返回换项先快退再接力落入的过渡规格（旧项 75ms 下落淡出，新项 170ms 从 Y:-9 滑入）。
func VerticalRollTransition() motion.Spec {
	return motion.Spec{
		Transition: ui.Transition{
			Animation:    ui.Animation{Duration: 170 * time.Millisecond, Ease: motion.EaseOutStrong},
			Colors:       true,
			Opacity:      true,
			Pose:         true,
			ExitDuration: 75 * time.Millisecond,
			ExitEase:     motion.EaseIn,
			AfterExits:   true,
		},
		Enter:    s.Of(s.Y(-9), s.Opacity(0)),
		Exit:     s.Of(s.Y(9), s.Opacity(0)),
		HasEnter: true,
		HasExit:  true,
	}
}

// BackToLatestTransition 对齐旧 Plume BackToLatest.tsx：出现从下方 6px 上浮淡入（200ms），离开原地纯淡出（120ms）。
func BackToLatestTransition() motion.Spec {
	return motion.Spec{
		Transition: ui.Transition{
			Animation:    ui.Animation{Duration: PlumeDurationBase, Ease: EasePlumeOut},
			Colors:       true,
			Opacity:      true,
			Pose:         true,
			ExitDuration: motion.DurationInstant,
			ExitEase:     EasePlumeOut,
		},
		Enter:    s.Of(s.Y(6), s.Opacity(0)),
		Exit:     s.Opacity(0),
		HasEnter: true,
		HasExit:  true,
	}
}

// HoverRevealTransition 用于侧栏悬停操作按钮：120ms 纯淡入、即时退场。
func HoverRevealTransition() motion.Spec {
	return motion.Spec{
		Transition: ui.Transition{
			Animation: ui.Animation{Duration: motion.DurationInstant, Ease: motion.EaseOut},
			Opacity:   true,
		},
		Enter:    s.Opacity(0),
		HasEnter: true,
	}
}

// spinnerRingShader 以纯 GPU SDF 绘制圆头旋转弧，避免每帧动态 Path.Trim 触发 CPU 光栅化并打爆全局 MaskAtlas。
var spinnerRingShader = shader.MustCompile(`package main

var Color vec4
var Phase float
var Sweep float
var Radius float
var HalfW float
var Mode float

func Fragment(dst vec4, pos vec2) vec4 {
	const twoPi = 6.2831853
	const sixthPi = 1.0471976
	sz := rectSize()
	p := pos - sz*0.5
	distR := length(p)
	ang := atan2(p.y, p.x)
	hs := 0.5 * Sweep
	var rel float
	if Mode > 0.5 {
		rel = ang - Phase
		rel = rel - sixthPi*floor(rel/sixthPi) - 0.5*sixthPi
	} else {
		rel = ang - (Phase + hs)
		rel = rel - twoPi*floor((rel+3.1415927)/twoPi)
	}
	a := abs(rel)
	var d float
	if a <= hs {
		d = abs(distR - Radius)
	} else {
		da := a - hs
		ex := distR*cos(da) - Radius
		ey := distR*sin(da)
		d = sqrt(ex*ex + ey*ey)
	}
	cov := clamp(HalfW+0.5-d, 0.0, 1.0)
	outA := Color.a * cov
	return vec4(Color.rgb*outA, outA)
}
`)

var (
	spinnerColorVar  = spinnerRingShader.Uniform("Color")
	spinnerPhaseVar  = spinnerRingShader.Uniform("Phase")
	spinnerSweepVar  = spinnerRingShader.Uniform("Sweep")
	spinnerRadiusVar = spinnerRingShader.Uniform("Radius")
	spinnerHalfWVar  = spinnerRingShader.Uniform("HalfW")
	spinnerModeVar   = spinnerRingShader.Uniform("Mode")
)

// DrawActionSpinner 对齐原版 Plume ActionSpinner：0.18 淡圆轨 + 110° 亮弧 1100ms 匀速旋转；
// reduced 时隐藏亮弧并把轨道提亮到 0.5。GPU 走纯 SDF 着色器，软件后端走原生矢量描边。
func DrawActionSpinner[C ColorValue](size float32, colVal C, reduced bool) {
	readCol, _, _ := colorValueReader(colVal)
	box := ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true))
	theme.RepaintOnTheme(box)
	values := spinnerRingShader.NewValues()
	box.Draw(func(painter *ui.Painter, r ui.Rect) {
		paintActionSpinner(painter, r, ui.Untrack(readCol), reduced || theme.Peek().Reduced, values)
	})
}

func lerpTransform(from, to s.Transform, k float32) s.Transform {
	out := s.Transform{
		X:        from.X + (to.X-from.X)*k,
		Y:        from.Y + (to.Y-from.Y)*k,
		XPercent: from.XPercent + (to.XPercent-from.XPercent)*k,
		YPercent: from.YPercent + (to.YPercent-from.YPercent)*k,
		Rotate:   from.Rotate + (to.Rotate-from.Rotate)*k,
		OriginX:  to.OriginX,
		OriginY:  to.OriginY,
	}
	if from.Scale != 0 || to.Scale != 0 {
		fs, ts := from.Scale, to.Scale
		if fs == 0 {
			fs = 1
		}
		if ts == 0 {
			ts = 1
		}
		out.Scale = fs + (ts-fs)*k
	}
	if from.ScaleX != 0 || to.ScaleX != 0 {
		fs, ts := from.ScaleX, to.ScaleX
		if fs == 0 {
			fs = 1
		}
		if ts == 0 {
			ts = 1
		}
		out.ScaleX = fs + (ts-fs)*k
	}
	if from.ScaleY != 0 || to.ScaleY != 0 {
		fs, ts := from.ScaleY, to.ScaleY
		if fs == 0 {
			fs = 1
		}
		if ts == 0 {
			ts = 1
		}
		out.ScaleY = fs + (ts-fs)*k
	}
	if _, ok := out.OriginX.Value(); !ok {
		out.OriginX = from.OriginX
	}
	if _, ok := out.OriginY.Value(); !ok {
		out.OriginY = from.OriginY
	}
	return out
}

// AnimateFrom 在元素首次挂载时从 (from, fromOpacity) 按 anim 平滑过渡到 (to, toOpacity)，
// 使用 ui.Keyframes + LivePose/LiveOpacity 在绘制阶段推进，零 layout、零额外信号写入。
func AnimateFrom(el ui.Element, from, to s.Transform, fromOpacity, toOpacity float32, anim ui.Animation) {
	dur := anim.Duration
	if dur <= 0 {
		dur = PlumeDurationBase
	}
	prog := ui.Keyframes([]ui.Keyframe{
		{At: 0, Value: 0},
		{At: dur, Value: 1, Ease: anim.Ease},
	}, ui.KeyframeOptions{
		Delay:     anim.Delay,
		NonMotion: anim.NonMotion,
	})
	var attrs []s.Attr
	if from != to {
		attrs = append(attrs, ui.LivePose(func() s.Transform {
			return lerpTransform(from, to, prog.Get())
		}))
	}
	if fromOpacity != toOpacity {
		attrs = append(attrs, ui.LiveOpacity(func() float32 {
			k := prog.Get()
			return fromOpacity + (toOpacity-fromOpacity)*k
		}))
	}
	if len(attrs) > 0 {
		el.Style(attrs...)
	}
}

// FreshMountTracker 追踪容器是否处于首次挂载窗口（首帧内已有历史消息不播到达动画，首帧后转为实时模式）。
type FreshMountTracker struct {
	settled bool
}

// NewFreshMountTracker 在当前组件作用域创建一个首帧挂载追踪器，首帧过后自动切为非 fresh。
func NewFreshMountTracker() *FreshMountTracker {
	tr := &FreshMountTracker{}
	loop := ui.OnFrame(func(ui.Frame) bool {
		tr.settled = true
		return false
	})
	ui.OnCleanup(loop.Stop)
	return tr
}

// IsFresh 返回当前是否仍在首次挂载阶段。
func (t *FreshMountTracker) IsFresh() bool {
	if t == nil {
		return false
	}
	return !t.settled
}

type userBubbleArriveState struct {
	sentAt time.Time
	done   bool
}

// UserBubbleArriveTracker 按窗口维度独立追踪用户消息气泡到达微弹的播放状态，防止虚拟列表重挂重播。
type UserBubbleArriveTracker struct {
	items map[int]*userBubbleArriveState
}

// NewUserBubbleArriveTracker 创建一个用户消息到达动效追踪器。
func NewUserBubbleArriveTracker() *UserBubbleArriveTracker {
	return &UserBubbleArriveTracker{items: map[int]*userBubbleArriveState{}}
}

// UserBubbleArriveTransform 计算用户消息气泡入场在时刻 elapsed 下的位移与缩放，
// 严格对齐旧 Plume：450ms、cubic-bezier(0.34, 1.3, 0.64, 1)、translateY(6px) scale(0.92) -> 原位、无淡入。
func UserBubbleArriveTransform(elapsed time.Duration) (y, scale float32, done bool) {
	if elapsed <= 0 {
		return 6, 0.92, false
	}
	if elapsed >= PlumeDurationArrive {
		return 0, 1, true
	}
	frac := float32(elapsed) / float32(PlumeDurationArrive)
	p := easePlumeOvershoot(frac)
	return 6 * (1 - p), 0.92 + 0.08*p, false
}

// ApplyUserBubbleArrive 为新发送的用户消息气泡施加 450ms 原位微弹（变换原点 1, 0.5），
// 仅在实时新消息首次挂载且未开减少动态效果时播放一次，纯 paint 阶段推进零重排。
func ApplyUserBubbleArrive(tracker *UserBubbleArriveTracker, row ui.Element, msgID int, sentAt time.Time, freshMount, reduced bool) {
	if tracker == nil || sentAt.IsZero() {
		return
	}
	if tracker.items == nil {
		tracker.items = map[int]*userBubbleArriveState{}
	}
	if _, exists := tracker.items[msgID]; exists {
		return
	}
	if len(tracker.items) > 32 {
		for id, item := range tracker.items {
			if item.done && time.Since(item.sentAt) >= userBubbleSentWindow {
				delete(tracker.items, id)
			}
		}
	}
	if reduced || theme.Peek().Reduced || freshMount || time.Since(sentAt) >= userBubbleSentWindow {
		tracker.items[msgID] = &userBubbleArriveState{sentAt: sentAt, done: true}
		return
	}
	st := &userBubbleArriveState{sentAt: sentAt}
	tracker.items[msgID] = st
	startAt := ui.Current().Now()
	y0, s0, _ := UserBubbleArriveTransform(0)
	poseSig := ui.NewSignal(s.Transform{
		Y: y0, Scale: s0, OriginX: s.Frac(1), OriginY: s.Frac(0.5),
	})
	row.Style(ui.LivePose(poseSig))
	loop := ui.OnFrame(func(f ui.Frame) bool {
		y, scale, done := UserBubbleArriveTransform(f.Now.Sub(startAt))
		if done || theme.Peek().Reduced {
			st.done = true
			poseSig.Set(s.Transform{})
			return false
		}
		poseSig.Set(s.Transform{Y: y, Scale: scale, OriginX: s.Frac(1), OriginY: s.Frac(0.5)})
		return true
	})
	ui.OnCleanup(func() {
		loop.Stop()
		st.done = true
	})
}

// AnimateArrivalFade 让新出现在实时消息流里的元素按 dur 轻柔淡入；减少动态效果时直接到位。
func AnimateArrivalFade(el ui.Element, dur time.Duration, ease ui.Easing, reduced bool) {
	if reduced || theme.Peek().Reduced {
		return
	}
	if dur <= 0 {
		dur = PlumeDurationBase
	}
	alpha := ui.Keyframes([]ui.Keyframe{
		{At: 0, Value: 0},
		{At: dur, Value: 1, Ease: ease},
	}, ui.KeyframeOptions{NonMotion: true})
	el.Style(ui.LiveOpacity(alpha))
}
