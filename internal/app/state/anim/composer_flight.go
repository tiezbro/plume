// composer_flight.go 提供输入框停靠飞行曲线、浮动审批/问答卡受控入退场容器与内联卡片接力淡入。
package anim

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/motion"
)

const (
	// ComposerFlightDuration 是欢迎页居中输入框与对话页底部停靠位之间非线性弹簧飞行的总时长（迅速灵动且克制微弹）。
	ComposerFlightDuration = 380 * time.Millisecond
	// FloatCardExitDuration 是浮动审批/问答卡受控轻落退场时长（兼顾柔和感与待办/Plan 卡片迅速承接）。
	FloatCardExitDuration = 120 * time.Millisecond
	floatCardEnterOffsetY = float32(10)
	floatCardExitOffsetY  = float32(6)
)

// ComposerDockFlightTransform 计算输入框从欢迎页居中飞落到底部（或反向回中央）在时刻 elapsed 下的
// 非线性轻阻尼物理弹簧位移与微弹性缩放张力：前 120ms 爆发推进 ~70% 行程，落底带 ~2.2% 极轻缓冲回弹，380ms 精确归零。
func ComposerDockFlightTransform(elapsed time.Duration, deltaY float32) (y, scaleX, scaleY float32, done bool) {
	if deltaY == 0 {
		return 0, 1, 1, true
	}
	if elapsed <= 0 {
		return deltaY, 0.992, 0.992, false
	}
	if elapsed >= ComposerFlightDuration {
		return 0, 1, 1, true
	}
	t := float64(elapsed) / float64(ComposerFlightDuration)

	// 欠阻尼二阶弹簧解析解（ζ=0.76, ωn=11.5，对时间域 [0,1] 精确归一化并在末段平滑收敛至 1）。
	const (
		zeta  = 0.76
		omega = 11.5
	)
	wd := omega * math.Sqrt(1-zeta*zeta)
	raw := func(u float64) float64 {
		env := math.Exp(-zeta * omega * u)
		return 1 - env*(math.Cos(wd*u)+(zeta/math.Sqrt(1-zeta*zeta))*math.Sin(wd*u))
	}
	// 末尾 15% 引入平滑收口包络，保证 t=1 时数值与导数同时精确归位无跳变。
	rEnd := raw(1)
	p := raw(t) / rEnd
	if t > 0.85 {
		tail := (t - 0.85) / 0.15
		smooth := tail * tail * (3 - 2*tail)
		p = p*(1-smooth) + 1*smooth
	}

	y = deltaY * float32(1-p)

	// 按瞬时速度施加极克制（≤1.6%）的弹性拉伸/触底轻压微动效，增强灵动交互感。
	mag := math.Min(1, math.Abs(float64(deltaY))/220.0)
	stretch := math.Sin(math.Min(1, t/0.55)*math.Pi) * math.Exp(-2.2*t) * 0.016 * mag
	squash := 0.0
	if t > 0.48 {
		s := (t - 0.48) / 0.52
		squash = math.Sin(s*math.Pi) * math.Exp(-3.0*s) * 0.010 * mag
	}
	dyScale := float32(stretch - squash)
	scaleY = 1 + dyScale
	scaleX = 1 - dyScale*0.55
	return y, scaleX, scaleY, false
}

// FloatCardPresence 为输入框上方浮动交互卡提供零 flagExiting 脱离布局流的受控入退场容器：
// 入场播放 200ms 纯 GPU Y:+10→0 + Opacity:0→1；退场期间保持子树占高不坍塌、施加 IgnoreInput+AccessHidden
// 并经 onExiting(true) 冻结父槽 Bottom 与抑制内联待办/Plan 卡片，待 120ms 轻落淡出完毕后再卸载并回调 onExiting(false)；
// 若 instantExit(prevKey) 返回 true（如减弱动效、或审批被子窗格认领迁移/切会话而非真正关闭），则立即瞬切卸载防双卡同屏。
func FloatCardPresence[K comparable](
	key string,
	target ui.Reader[K],
	isVisible func(K) bool,
	reducedFn func() bool,
	instantExit func(K) bool,
	onExiting func(bool),
	render func(K),
) {
	c, initKey, initAlpha := ui.Current(), ui.Untrack(target.Get), float32(0)
	if isVisible(initKey) {
		initAlpha = 1
	}
	enterAnim := ui.Animation{Duration: PlumeDurationBase, Ease: EasePlumeOut}
	exitAnim := ui.Animation{Duration: FloatCardExitDuration, Ease: motion.EaseIn}
	shownKeySig, exitingSig := ui.NewSignal(initKey), ui.NewSignal(false)
	alphaAnim, offsetYAnim := ui.NewAnimated(initAlpha, enterAnim), ui.NewAnimated(float32(0), enterAnim)
	var exitCancel func()
	var exitGen uint64
	jumpPose := func(a, y float32) {
		alphaAnim.Jump(a)
		offsetYAnim.Jump(y)
	}
	setExiting := func(v bool) {
		if exitingSig.Peek() != v {
			exitingSig.Set(v)
		}
		if onExiting != nil {
			onExiting(v)
		}
	}
	cancelExit := func() {
		exitGen++
		if exitCancel != nil {
			exitCancel()
			exitCancel = nil
		}
	}
	ui.OnCleanup(func() {
		cancelExit()
		if onExiting != nil {
			onExiting(false)
		}
	})
	ui.Watch(target.Get, func(next, _ K) {
		curShown, wasExiting := shownKeySig.Peek(), exitingSig.Peek()
		wasVis, nextVis, instant := isVisible(curShown), isVisible(next), reducedFn != nil && reducedFn()
		cancelExit()
		if nextVis {
			setExiting(false)
			if curShown != next {
				shownKeySig.Set(next)
			}
			if instant {
				jumpPose(1, 0)
			} else if !wasVis || wasExiting || curShown != next {
				jumpPose(0, floatCardEnterOffsetY)
				alphaAnim.Animate(1, enterAnim)
				offsetYAnim.Animate(0, enterAnim)
			}
			return
		}
		if !wasVis || instant || (instantExit != nil && instantExit(curShown)) {
			setExiting(false)
			if curShown != next {
				shownKeySig.Set(next)
			}
			jumpPose(0, 0)
			return
		}
		setExiting(true)
		alphaAnim.Animate(0, exitAnim)
		offsetYAnim.Animate(floatCardExitOffsetY, exitAnim)
		gen := exitGen
		exitCancel = c.After(FloatCardExitDuration, func() {
			if exitGen != gen {
				return
			}
			exitCancel = nil
			shownKeySig.Set(next)
			setExiting(false)
			jumpPose(0, 0)
		})
	})
	ui.Show(func() bool { return isVisible(shownKeySig.Get()) }, func() {
		ui.Column().Key(key).Style(s.Width(s.Fill), ui.LiveOpacity(alphaAnim), ui.LivePose(ui.AnimatedPose{Y: offsetYAnim})).
			PassThrough(true).IgnoreInput(exitingSig).AccessHidden(exitingSig).Children(func() {
			ui.DynamicOn(shownKeySig.Get, func(k K) {
				if isVisible(k) {
					render(k)
				}
			})
		})
	})
}

// InlineRelayFade 包装受审批浮卡抑制的内联卡片（如待办 / Agent Plan 卡片）：
// 仅当 suppressed 从 true→false 且当前确实存在待恢复内容、未开启减弱动效时，
// 播放 140ms 纯 GPU 轻浮淡入（Opacity 0→1 + Y:+6→0，不改布局高度、零 Scale/Mask）。
func InlineRelayFade(key string, suppressed, hasContent, reducedFn func() bool, body func()) {
	relayAnim := ui.Animation{Duration: 140 * time.Millisecond, Ease: EasePlumeOut}
	alpha, offsetY := ui.NewAnimated(float32(1), relayAnim), ui.NewAnimated(float32(0), relayAnim)
	wasSup := suppressed != nil && ui.Untrack(suppressed)
	if suppressed != nil {
		ui.Watch(suppressed, func(cur, _ bool) {
			prev := wasSup
			wasSup = cur
			if cur || !prev {
				return
			}
			if (reducedFn != nil && reducedFn()) || (hasContent != nil && !ui.Untrack(hasContent)) {
				alpha.Jump(1)
				offsetY.Jump(0)
				return
			}
			alpha.Jump(0)
			offsetY.Jump(floatCardExitOffsetY)
			alpha.Animate(1, relayAnim)
			offsetY.Animate(0, relayAnim)
		})
	}
	ui.Box().Key(key).Style(s.Width(s.Fill), s.Shrink(0), ui.LiveOpacity(alpha), ui.LivePose(ui.AnimatedPose{Y: offsetY})).PassThrough(true).Children(body)
}
