// native_scroll_physics.go 实现轴无关的 macOS 原生滚动纯物理状态机（同时支持竖向与横向容器）：
// 中段触控板与鼠标滚轮 100% 交还 MyGo 原生 Pass 2 通道，仅对真实触控板手势在边界叠加光滑橡皮筋与临界阻尼回弹，
// 支持 NSEventPhaseEnded 0ms 立即回弹且保留紧随惯性动量，所有鼠标滚轮（含平滑滚轮驱动）抵边静默停稳零回弹。
package layout

import (
	"time"

	"github.com/egoist/mygo/ui"
)

const endedMomentumCatchWindow = 32 * time.Millisecond

// scrollAxis 抽象单轴滚动状态读写，使物理状态机同时兼容 MyGo 1.0 *ui.ScrollState 与无头纯物理测试桩。
type scrollAxis struct {
	pos       func() float32
	maxPos    func() float32
	scrolling func() bool
	setPos    func(float32)
}

func stubScrollAxis(pos *float32, maxPos float32) scrollAxis {
	return scrollAxis{
		pos:       func() float32 { return *pos },
		maxPos:    func() float32 { return maxPos },
		scrolling: func() bool { return false },
		setPos:    func(v float32) { *pos = v },
	}
}

type nativeScrollPhysics struct {
	overRaw            float32
	overVisual         float32
	overVel            float32
	bouncing           bool
	bounceFresh        bool // 刚启动回弹标记，确保首帧使用 120Hz 微步而非陈旧 lastStepAt
	endedAwaitingMom   bool // 刚收到 PhaseEnded 0ms 启弹，32ms 内仍允许紧随的首笔同向惯性注入柔和动量
	endedAt            time.Time
	lastTouchAt        time.Time
	lastEventAt        time.Time
	lastScrollVel      float32
	momentumBouncedDir int // -1 首边本波惯性已弹，+1 尾边本波惯性已弹，0 未弹（stopBounce 绝不清除）

	nestedLockDir     int
	nestedLastAt      time.Time
	nestedWasMomentum bool
	glideDir          int
	glideTarget       float32
	glideUntil        time.Time

	lastY      float32 // 复用记录竖向或横向已追踪轴偏移（竖向兼容历史测试字段名）
	hasLastY   bool
	lastStepAt time.Time
	edgeHot    bool
	touch      scrollGestureTracker
}

// stopBounce 仅收敛当前越界位移与弹簧状态，绝不重置 momentumBouncedDir，杜绝尾部惯性在静止后再次弹飞。
func (ph *nativeScrollPhysics) stopBounce() {
	ph.overRaw, ph.overVisual, ph.overVel = 0, 0, 0
	ph.bouncing, ph.bounceFresh, ph.endedAwaitingMom = false, false, false
}

// cancelBounce 用于用户拖拽滚动条、鼠标介入、程序化跳转或减弱动效等中止场景，同步清零残余惯性速度。
func (ph *nativeScrollPhysics) cancelBounce() {
	ph.stopBounce()
	ph.lastScrollVel = 0
}

func (ph *nativeScrollPhysics) startBounce(vel float32) {
	if !ph.bouncing {
		ph.bounceFresh = true
	}
	ph.bouncing = true
	ph.overRaw = 0
	ph.overVel = vel
}

func (ph *nativeScrollPhysics) resetNested() {
	ph.nestedLockDir, ph.nestedWasMomentum, ph.glideDir = 0, false, 0
}

func (ph *nativeScrollPhysics) hasOverscroll() bool {
	return ph.bouncing || abs32(ph.overVisual) >= bounceStopVisual || abs32(ph.overRaw) > 0.05
}

// stepAxisPhysics 推进纯 GPU 橡皮筋弹簧回弹（绝不改写 ScrollState 偏移），
// 返回像素对齐后的越界位移、是否需继续按帧步进，以及抬手超时兜底等待时长。
func (ph *nativeScrollPhysics) stepAxisPhysics(
	now time.Time, pos, maxPos float32, scrolling, reduced bool,
) (over float32, animating bool, idleWait time.Duration) {
	if reduced {
		ph.cancelBounce()
		ph.momentumBouncedDir = 0
		ph.lastStepAt = now
		ph.lastY, ph.hasLastY = pos, true
		return 0, false, 0
	}

	if !ph.hasLastY {
		ph.lastY, ph.hasLastY = pos, true
	} else {
		moved := abs32(pos-ph.lastY) > 1
		if scrolling || moved {
			ph.stopBounce()
			if scrolling || (pos > 1 && pos < maxPos-1) {
				ph.momentumBouncedDir = 0
			}
		}
		ph.lastY = pos
	}

	dt := float64(0)
	if !ph.lastStepAt.IsZero() && now.After(ph.lastStepAt) {
		dt = now.Sub(ph.lastStepAt).Seconds()
	}
	ph.lastStepAt = now

	// 1. 兜底抬手超时窗口（40ms）：即使无头测试或极端丢包未收到 PhaseEnded，也保证不悬空僵停。
	if !ph.bouncing && (abs32(ph.overVisual) > 0 || abs32(ph.overRaw) > 0) {
		idle := now.Sub(ph.lastTouchAt)
		if idle >= touchReleaseIdleWindow {
			if abs32(ph.overVisual) < bounceStopVisual {
				ph.stopBounce()
			} else {
				ph.startBounce(0)
				animating = true
			}
		} else {
			idleWait = touchReleaseIdleWindow - idle
		}
	}

	// 2. 推进临界阻尼弹簧回弹（首帧 120Hz 微步防瞬移、防穿零过冲、高阈值干脆收尾零微颤）。
	if ph.bouncing {
		stepDt := dt
		if ph.bounceFresh {
			ph.bounceFresh = false
			if stepDt <= 0 || stepDt > bounceFirstFrameDt {
				stepDt = bounceFirstFrameDt
			}
		} else if stepDt > bounceMaxStepDt {
			stepDt = bounceMaxStepDt
		}
		if stepDt > 0 {
			prevOver := ph.overVisual
			nx, nv := stepCriticallyDamped(float64(prevOver), float64(ph.overVel), bounceSpringOmega, stepDt)
			if (prevOver < 0 && nx > 0) || (prevOver > 0 && nx < 0) {
				ph.stopBounce()
				return 0, false, 0
			}
			ph.overVisual, ph.overVel = float32(nx), float32(nv)
		}
		if abs32(ph.overVisual) < bounceStopVisual && abs32(ph.overVel) < bounceStopVel {
			ph.stopBounce()
		} else {
			animating = true
		}
	}

	return quantizeOverscroll(ph.overVisual), animating, idleWait
}

func (ph *nativeScrollPhysics) sampleDeltaTime(now time.Time) float32 {
	dt := float32(0.016)
	if !ph.lastEventAt.IsZero() && now.After(ph.lastEventAt) {
		gap := now.Sub(ph.lastEventAt)
		if gap > scrollVelStaleWindow {
			ph.lastScrollVel = 0
		}
		if d := float32(gap.Seconds()); d > 0.002 && d < 0.12 {
			dt = d
		}
	}
	ph.lastEventAt = now
	return dt
}

// handleTouchEnded 处理触控板明确抬手（ui.ScrollEnded / ui.ScrollCanceled，往往 DX==0 && DY==0）：
// 若当前正处于橡皮筋拉伸态，立即 0ms 启动回弹并标记 32ms 惯性衔接窗口，返回 true 触发即刻首帧。
func (ph *nativeScrollPhysics) handleTouchEnded(now time.Time, pos float32, gesture scrollGestureState, allowBounce bool) bool {
	if !allowBounce || !gesture.touchEnded || ph.bouncing {
		return false
	}
	if abs32(ph.overVisual) < bounceStopVisual && abs32(ph.overRaw) <= 0.05 {
		if ph.overVisual != 0 || ph.overRaw != 0 {
			ph.stopBounce()
			ph.lastY, ph.hasLastY = pos, true
			return true
		}
		return false
	}
	ph.startBounce(0)
	ph.endedAwaitingMom = true
	ph.endedAt = now
	ph.lastY, ph.hasLastY = pos, true
	return true
}

func (ph *nativeScrollPhysics) handleScroll(
	now time.Time, ev ui.ScrollEvent, axis scrollAxis, viewH float32,
	reduced bool, opts NativeScrollOptions, claim *innerScrollClaim,
) bool {
	if axis.pos == nil || axis.maxPos == nil {
		return false
	}
	gesture := ph.touch.observe(now, ev)
	if ev.DY == 0 {
		return ph.handleTouchEnded(now, axis.pos(), gesture, !reduced && !opts.DisableBounce && !opts.GuardNested)
	}
	// 放行缩放、Shift 水平滚轮以及横向主导手势（避免斜滑宽表格时被竖向橡皮筋截胡）。
	if ev.Mods&(ui.Ctrl|ui.Cmd) != 0 || (ev.Mods&ui.Shift != 0 && ev.DX == 0) || abs32(ev.DX) > abs32(ev.DY) {
		return false
	}
	if axis.scrolling != nil && axis.scrolling() {
		ph.cancelBounce()
		ph.momentumBouncedDir = 0
		if !opts.syncScroll {
			return false
		}
		if axis.setPos != nil {
			axis.setPos(axis.pos())
		}
	}
	if claim != nil && claim.matched(now, ev) {
		return false
	}
	maxY := axis.maxPos()
	if maxY <= 0.5 {
		ph.cancelBounce()
		ph.momentumBouncedDir = 0
		ph.resetNested()
		return false
	}
	if opts.GuardNested {
		return ph.handleNested(now, ev, axis, reduced, opts, claim)
	}
	dt := ph.sampleDeltaTime(now)
	if gesture.allowBounce {
		return ph.handleAxisTrackpad(axis, maxY, ev.DY, viewH, dt, now, ev, gesture, trackpadScrollPolicy{
			allowBounce: !reduced && !opts.DisableBounce,
			syncPrecise: opts.syncScroll,
		}, claim)
	}
	return ph.handleAxisMouse(axis, maxY, ev.DY, now, ev, mouseScrollPolicy{
		reduced:      reduced,
		disableWheel: opts.DisableWheel,
		syncScroll:   opts.syncScroll,
	}, claim)
}

type trackpadScrollPolicy struct {
	allowBounce bool
	syncPrecise bool
}

func (ph *nativeScrollPhysics) handleAxisTrackpad(
	axis scrollAxis, maxPos, delta, viewDim, dt float32, now time.Time,
	ev ui.ScrollEvent, gesture scrollGestureState, policy trackpadScrollPolicy, claim *innerScrollClaim,
) bool {
	allowBounce, syncPrecise := policy.allowBounce, policy.syncPrecise
	momentum := gesture.momentum
	if !momentum {
		ph.momentumBouncedDir = 0
	}
	instVel := max(-maxTrackpadImpactVel, min(maxTrackpadImpactVel, delta/dt))
	ph.lastScrollVel = ph.lastScrollVel*0.35 + instVel*0.65
	curPos := axis.pos()

	if allowBounce && ph.hasOverscroll() {
		if momentum {
			dir := scrollDir(delta)
			sameSide := (ph.overVisual < 0 && dir < 0) || (ph.overVisual > 0 && dir > 0)
			canInjectAfterEnd := ph.endedAwaitingMom && !ph.endedAt.IsZero() && now.Sub(ph.endedAt) <= endedMomentumCatchWindow
			if (!ph.bouncing || canInjectAfterEnd) && sameSide && ph.momentumBouncedDir != dir {
				ph.momentumBouncedDir = dir
				ph.endedAwaitingMom = false
				impact := ph.lastScrollVel
				if (dir < 0 && impact >= 0) || (dir > 0 && impact <= 0) {
					impact = instVel
				}
				ph.lastScrollVel = 0
				v0 := float32(0)
				if abs32(impact) >= minMomentumImpactVel {
					v0 = max(-maxBounceImpactVel, min(maxBounceImpactVel, impact*momentumImpactGain))
				}
				ph.startBounce(v0)
			} else {
				ph.endedAwaitingMom = false
				if ph.overVisual < 0 {
					ph.momentumBouncedDir = -1
				} else if ph.overVisual > 0 {
					ph.momentumBouncedDir = 1
				}
				if !ph.bouncing {
					ph.startBounce(0)
				}
				ph.lastScrollVel = 0
			}
			ph.lastY, ph.hasLastY = curPos, true
			return true
		}
		ph.endedAwaitingMom = false
		if ph.bouncing {
			ph.bouncing, ph.bounceFresh, ph.overVel = false, false, 0
			if abs32(ph.overVisual) > 0 {
				ph.overRaw = rubberbandInverse(ph.overVisual, viewDim)
			}
		}
		prevSign := ph.overRaw
		if prevSign == 0 {
			prevSign = ph.overVisual
		}
		if prevSign != 0 {
			nextRaw := ph.overRaw + delta
			if (prevSign < 0 && nextRaw >= 0) || (prevSign > 0 && nextRaw <= 0) {
				ph.stopBounce()
				nextPos := min(maxPos, max(float32(0), curPos+nextRaw))
				if axis.setPos != nil {
					axis.setPos(nextPos)
				}
				ph.lastY, ph.hasLastY = nextPos, true
				return true
			}
			ph.overRaw = nextRaw
			ph.overVisual = applyRubberband(ph.overRaw, viewDim)
			ph.lastTouchAt = now
			ph.lastY, ph.hasLastY = curPos, true
			return true
		}
	}

	atStartPush := curPos <= 0.5 && delta < 0
	atEndPush := curPos >= maxPos-0.5 && delta > 0
	if !atStartPush && !atEndPush {
		if !syncPrecise {
			if claim != nil {
				claim.mark(now, ev)
			}
			return false
		}
		// 因为启用了帧前同步吸顶（syncScroll），触控板中段位移须在 Pass 1 直接落到 ScrollTo 并同帧刷新吸顶，
		// 杜绝 Pass 2 改写 xe.scrollY 后 ScrollState 晚 1 帧同步导致的吸顶跳位。
		rawNext := curPos + delta
		if rawNext >= 0 && rawNext <= maxPos {
			if claim != nil {
				claim.mark(now, ev)
			}
			if axis.setPos != nil {
				axis.setPos(rawNext)
			}
			ph.lastY, ph.hasLastY = rawNext, true
			return true
		}
		if rawNext < 0 {
			if axis.setPos != nil {
				axis.setPos(0)
			}
			curPos = 0
			ph.lastY, ph.hasLastY = 0, true
			delta = rawNext
			atStartPush = true
		} else {
			if axis.setPos != nil {
				axis.setPos(maxPos)
			}
			curPos = maxPos
			ph.lastY, ph.hasLastY = maxPos, true
			delta = rawNext - maxPos
			atEndPush = true
		}
		if !allowBounce {
			if claim != nil {
				claim.mark(now, ev)
			}
			return true
		}
	}
	if !allowBounce {
		return false
	}

	if !momentum {
		ph.bouncing, ph.bounceFresh, ph.overVel, ph.endedAwaitingMom = false, false, 0, false
		ph.overRaw += delta
		ph.overVisual = applyRubberband(ph.overRaw, viewDim)
		ph.lastTouchAt = now
		ph.lastY, ph.hasLastY = curPos, true
		return true
	}

	dir := scrollDir(delta)
	if ph.momentumBouncedDir != dir {
		ph.momentumBouncedDir = dir
		impact := ph.lastScrollVel
		if (atStartPush && impact >= 0) || (atEndPush && impact <= 0) {
			impact = instVel
		}
		ph.lastScrollVel = 0
		if abs32(impact) >= minMomentumImpactVel {
			v0 := max(-maxBounceImpactVel, min(maxBounceImpactVel, impact*momentumImpactGain))
			ph.startBounce(v0)
		}
	}
	ph.lastY, ph.hasLastY = curPos, true
	return true
}

type mouseScrollPolicy struct {
	reduced      bool
	disableWheel bool
	syncScroll   bool
}

func (ph *nativeScrollPhysics) handleAxisMouse(
	axis scrollAxis, maxPos, delta float32, now time.Time, ev ui.ScrollEvent,
	policy mouseScrollPolicy, claim *innerScrollClaim,
) bool {
	if ph.bouncing || abs32(ph.overVisual) > 0 || abs32(ph.overRaw) > 0 {
		ph.cancelBounce()
	}
	curPos := axis.pos()
	atStartPush := curPos <= 0.5 && delta < 0
	atEndPush := curPos >= maxPos-0.5 && delta > 0
	if !atStartPush && !atEndPush {
		if claim != nil {
			claim.mark(now, ev)
		}
		if (policy.syncScroll && (ev.Precise || policy.reduced || policy.disableWheel)) ||
			(policy.reduced && !ev.Precise && !policy.disableWheel) {
			nextPos := min(maxPos, max(float32(0), curPos+delta))
			if axis.setPos != nil {
				axis.setPos(nextPos)
			}
			ph.lastY, ph.hasLastY = nextPos, true
			return true
		}
		return false
	}
	// 启用帧前同步吸顶时，将残留于 (0, 0.5] 或 [maxPos-0.5, maxPos) 的亚像素直接归边，防止落入 Pass 2 异步起滚。
	if policy.syncScroll && axis.setPos != nil {
		if atStartPush && curPos > 0 {
			axis.setPos(0)
			ph.lastY, ph.hasLastY = 0, true
			return true
		}
		if atEndPush && curPos < maxPos {
			axis.setPos(maxPos)
			ph.lastY, ph.hasLastY = maxPos, true
			return true
		}
	}
	// 所有鼠标滚轮（含平滑滚轮鼠标）抵边一律静默停稳、零越界、零回弹。
	return false
}
