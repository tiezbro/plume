// native_scroll_driver.go 将纯物理状态机桥接到 MyGo 1.0 Retained Mode 生命周期：
// 按需启动 ui.OnFrame 弹簧循环与 c.After 抬手超时，通过 ui.Watch 感知外部程序化滚动中断，并在卸载时自动清理。
package layout

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// onMountScrollPhysicsHook 仅用于包内回归测试观察挂载后的物理驱动器，生产环境恒为 nil。
var onMountScrollPhysicsHook func(key string, drv *scrollPhysicsDriver)

func verticalScrollAxis(sc ui.Element, st *ui.ScrollState) scrollAxis {
	return scrollAxis{
		pos:       func() float32 { return ui.Untrack(st.Y) },
		maxPos:    func() float32 { return ui.Untrack(st.MaxY) },
		scrolling: func() bool { return ui.Untrack(st.Scrolling) },
		setPos: func(v float32) {
			curX := ui.Untrack(st.X)
			if sc.Valid() {
				sc.ScrollTo(curX, v)
				return
			}
			st.ScrollTo(curX, v)
		},
	}
}

func horizontalScrollAxis(sc ui.Element, st *ui.ScrollState) scrollAxis {
	return scrollAxis{
		pos:       func() float32 { return ui.Untrack(st.X) },
		maxPos:    func() float32 { return ui.Untrack(st.MaxX) },
		scrolling: func() bool { return ui.Untrack(st.Scrolling) },
		setPos: func(v float32) {
			curY := ui.Untrack(st.Y)
			if sc.Valid() {
				sc.ScrollTo(v, curY)
				return
			}
			st.ScrollTo(v, curY)
		},
	}
}

type scrollPhysicsDriver struct {
	c             *ui.Context
	ph            *nativeScrollPhysics
	overSig       *ui.Signal[float32]
	liveY         *ui.Signal[float32]
	liveMaxY      *ui.Signal[float32]
	syncScroll    bool
	axis          scrollAxis
	reducedFn     func() bool
	horizontal    bool
	loop          *ui.FrameLoop
	cancelIdle    func()
	disposed      bool
	applyingWheel bool
	wheelActive   bool
	wheelStart    time.Time
	wheelTotal    float32
	wheelRem      float32
	wheelPrevFrac float32
}

func mountScrollPhysics(key string, sc ui.Element, st *ui.ScrollState, horizontal bool) *scrollPhysicsDriver {
	axis := verticalScrollAxis(sc, st)
	if horizontal {
		axis = horizontalScrollAxis(sc, st)
	}
	ph := &nativeScrollPhysics{
		lastY:    axis.pos(),
		hasLastY: true,
	}
	drv := &scrollPhysicsDriver{
		c:          ui.Current(),
		ph:         ph,
		overSig:    ui.NewSignal(float32(0)),
		axis:       axis,
		horizontal: horizontal,
	}
	drv.loop = ui.OnFrame(func(f ui.Frame) bool {
		return drv.step(f.Now)
	})
	drv.loop.Stop()
	ui.OnCleanup(drv.dispose)

	// 监听外部滚动（滚轮滑行、ScrollTo、拖拽滚动块）：若偏移变化超过 1px 或启动动画则中止残余回弹并同步 lastY。
	type axisSample struct {
		pos       float32
		maxPos    float32
		scrolling bool
	}
	ui.Watch(func() axisSample {
		if horizontal {
			return axisSample{pos: st.X(), maxPos: st.MaxX(), scrolling: st.Scrolling()}
		}
		return axisSample{pos: st.Y(), maxPos: st.MaxY(), scrolling: st.Scrolling()}
	}, func(cur, _ axisSample) {
		drv.syncFromState(cur.pos, cur.maxPos, cur.scrolling)
	})

	if onMountScrollPhysicsHook != nil {
		onMountScrollPhysicsHook(key, drv)
	}
	return drv
}

func (d *scrollPhysicsDriver) isReduced() bool {
	return (d.reducedFn != nil && d.reducedFn()) || (d.c != nil && d.c.Preferences().ReduceMotion)
}

func (d *scrollPhysicsDriver) syncFromState(pos, maxPos float32, scrolling bool) {
	if d.disposed {
		return
	}
	if d.syncScroll && d.liveY != nil && d.liveMaxY != nil {
		livePos, liveMax := pos, maxPos
		if d.axis.pos != nil && d.axis.maxPos != nil {
			livePos, liveMax = d.axis.pos(), d.axis.maxPos()
		}
		if d.liveY.Peek() != livePos {
			d.liveY.Set(livePos)
		}
		if d.liveMaxY.Peek() != liveMax {
			d.liveMaxY.Set(liveMax)
		}
		pos, maxPos = livePos, liveMax
	}
	if d.applyingWheel {
		d.ph.lastY, d.ph.hasLastY = pos, true
		return
	}
	if d.isReduced() {
		d.ph.lastY, d.ph.hasLastY = pos, true
		return
	}
	if !d.ph.hasLastY {
		d.ph.lastY, d.ph.hasLastY = pos, true
		return
	}
	if d.wheelActive {
		// 仅外部显式启动程序化 ScrollTo 动画（scrolling==true）时中止滚轮滑行；
		// 流式输出增长或虚拟列表跨未测量行重测引发的 pos/maxPos 变动绝不可误杀 150ms 滑行。
		if scrolling {
			d.stopWheelGlide()
			d.ph.stopBounce()
			d.clearIdleTimer()
			d.stopLoop()
			d.overSig.Set(0)
			d.ph.momentumBouncedDir = 0
		}
		d.ph.lastY = pos
		return
	}
	moved := abs32(pos-d.ph.lastY) > 1
	if scrolling || moved {
		d.ph.stopBounce()
		d.clearIdleTimer()
		d.stopLoop()
		d.overSig.Set(0)
		if scrolling || (pos > 1 && pos < maxPos-1) {
			d.ph.momentumBouncedDir = 0
		}
	}
	d.ph.lastY = pos
}

// afterScroll 在 OnScroll 消费事件后同步视觉越界位移，按需拉起弹簧帧循环或抬手超时计时器。
func (d *scrollPhysicsDriver) afterScroll(now time.Time) {
	if d.disposed {
		return
	}
	if d.isReduced() {
		d.cancel()
		return
	}
	d.overSig.Set(quantizeOverscroll(d.ph.overVisual))
	if d.ph.bouncing {
		d.clearIdleTimer()
		d.startLoop()
		return
	}
	if abs32(d.ph.overVisual) > 0 || abs32(d.ph.overRaw) > 0 {
		idle := now.Sub(d.ph.lastTouchAt)
		wait := touchReleaseIdleWindow - idle
		if wait <= 0 {
			if d.step(now) {
				d.startLoop()
			}
			return
		}
		d.scheduleIdle(wait)
		return
	}
	d.clearIdleTimer()
	d.stopLoop()
}

func (d *scrollPhysicsDriver) step(now time.Time) bool {
	if d.disposed {
		return false
	}
	wheelAnim := d.stepWheelGlide(now)
	// 帧首 OnFrame 早于帧末 ScrollState.sync 运行，不能用尚未刷新的陈旧 ScrollState 偏移误杀刚启动的回弹；
	// 外部滚动位移与 ScrollTo 动画由 ui.Watch -> syncFromState 在 sync 后权威同步，此处沿用 d.ph.lastY 推进弹簧。
	over, animating, idleWait := d.ph.stepAxisPhysics(now, d.ph.lastY, d.axis.maxPos(), d.axis.scrolling(), d.isReduced())
	d.overSig.Set(over)
	if idleWait > 0 {
		d.scheduleIdle(idleWait)
	} else {
		d.clearIdleTimer()
	}
	return animating || wheelAnim
}

const listWheelGlideDuration = 150 * time.Millisecond

func (d *scrollPhysicsDriver) stopWheelGlide() {
	d.wheelActive = false
	d.wheelTotal, d.wheelRem, d.wheelPrevFrac = 0, 0, 0
}

// handleListWheel 为虚拟列表（ui.List）提供外接鼠标滚轮 150ms cubic ease-out 增量滑行，
// 跨未测量行时不因总高重测而截断，并立即打断正在进行的程序化 ScrollTo 动画。
func (d *scrollPhysicsDriver) handleListWheel(now time.Time, ev ui.ScrollEvent, claim *innerScrollClaim) bool {
	if d.disposed || d.axis.pos == nil || d.axis.maxPos == nil || d.axis.setPos == nil {
		return false
	}
	if claim != nil && claim.matched(now, ev) {
		return false
	}
	maxY := d.axis.maxPos()
	if maxY <= 0.5 {
		d.stopWheelGlide()
		return false
	}
	if d.wheelActive && d.wheelRem*ev.DY > 0 && now.After(d.wheelStart) {
		// 先把上次事件到此刻已滑过的距离同步落账，避免高频滚轮持续重置 wheelStart 导致滑行停滞。
		d.stepWheelGlide(now)
	}
	curY := d.axis.pos()
	atStartPush := curY <= 0.5 && ev.DY < 0
	atEndPush := curY >= maxY-0.5 && ev.DY > 0
	if atStartPush || atEndPush {
		d.stopWheelGlide()
		if d.syncScroll {
			if atStartPush && curY > 0 {
				d.applyingWheel = true
				d.axis.setPos(0)
				d.applyingWheel = false
				d.ph.lastY = 0
				return true
			}
			if atEndPush && curY < maxY {
				d.applyingWheel = true
				d.axis.setPos(maxY)
				d.applyingWheel = false
				d.ph.lastY = maxY
				return true
			}
		}
		return false
	}
	if claim != nil {
		claim.mark(now, ev)
	}
	d.ph.cancelBounce()
	d.ph.momentumBouncedDir = 0
	d.overSig.Set(0)
	if d.axis.scrolling != nil && d.axis.scrolling() {
		d.applyingWheel = true
		d.axis.setPos(curY)
		d.applyingWheel = false
		d.ph.lastY = curY
	}
	if d.wheelActive && (d.wheelRem*ev.DY > 0) {
		d.wheelTotal = d.wheelRem + ev.DY
	} else {
		d.wheelTotal = ev.DY
	}
	d.wheelRem = d.wheelTotal
	d.wheelStart = now
	d.wheelPrevFrac = 0
	d.wheelActive = true
	d.startLoop()
	return true
}

func (d *scrollPhysicsDriver) stepWheelGlide(now time.Time) bool {
	if !d.wheelActive || d.axis.pos == nil || d.axis.maxPos == nil || d.axis.setPos == nil {
		return false
	}
	if d.isReduced() {
		rem := d.wheelRem
		d.stopWheelGlide()
		if rem != 0 {
			maxY := d.axis.maxPos()
			nextY := min(maxY, max(float32(0), d.axis.pos()+rem))
			d.applyingWheel = true
			d.axis.setPos(nextY)
			d.applyingWheel = false
			d.ph.lastY = nextY
		}
		return false
	}
	if now.Before(d.wheelStart) {
		d.wheelStart = now
	}
	elapsed := now.Sub(d.wheelStart)
	t := float32(elapsed) / float32(listWheelGlideDuration)
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	inv := 1 - t
	frac := 1 - inv*inv*inv
	delta := (frac - d.wheelPrevFrac) * d.wheelTotal
	d.wheelPrevFrac = frac
	d.wheelRem -= delta
	if delta != 0 {
		maxY := d.axis.maxPos()
		nextY := min(maxY, max(float32(0), d.axis.pos()+delta))
		hitBoundary := false
		if nextY <= 0.5 && d.wheelTotal < 0 {
			nextY, hitBoundary = 0, true
		} else if nextY >= maxY-0.5 && d.wheelTotal > 0 {
			nextY, hitBoundary = maxY, true
		}
		d.applyingWheel = true
		d.axis.setPos(nextY)
		d.applyingWheel = false
		d.ph.lastY = nextY
		if hitBoundary {
			d.stopWheelGlide()
			return false
		}
	}
	if t >= 1 || abs32(d.wheelRem) < 0.25 {
		d.stopWheelGlide()
		return false
	}
	return true
}

func (d *scrollPhysicsDriver) startLoop() {
	if d.disposed || d.loop == nil {
		return
	}
	d.loop.Start()
}

func (d *scrollPhysicsDriver) stopLoop() {
	if d.loop != nil {
		d.loop.Stop()
	}
}

func (d *scrollPhysicsDriver) scheduleIdle(wait time.Duration) {
	if d.disposed || wait <= 0 {
		return
	}
	d.clearIdleTimer()
	d.cancelIdle = d.c.After(wait, func() {
		d.cancelIdle = nil
		if d.disposed {
			return
		}
		if d.step(d.c.Now()) {
			d.startLoop()
		}
	})
}

func (d *scrollPhysicsDriver) clearIdleTimer() {
	if d.cancelIdle != nil {
		d.cancelIdle()
		d.cancelIdle = nil
	}
}

func (d *scrollPhysicsDriver) cancel() {
	d.stopWheelGlide()
	d.ph.cancelBounce()
	d.clearIdleTimer()
	d.stopLoop()
	d.overSig.Set(0)
}

func (d *scrollPhysicsDriver) dispose() {
	d.disposed = true
	d.clearIdleTimer()
	d.stopLoop()
}
