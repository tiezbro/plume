// scroll_gesture.go 基于 MyGo 原生 ScrollEvent.Phase 判定真实触控板手势会话，
// 并提供虚拟列表方向一致滑块稳定器，在 L2 原子层实现零平台桥接的「触控板回弹 / 鼠标滚轮零回弹」与跨未测量行滑块零反跳。
package layout

import (
	"time"

	"github.com/egoist/mygo/ui"
)

const scrollTouchFreshWindow = 1500 * time.Millisecond

// scrollGestureState 描述单笔 ScrollEvent 经原生 Phase 状态机判定后的设备手势语义。
type scrollGestureState struct {
	allowBounce bool // 仅真实触控板手势（或其紧随惯性）为 true；普通/平滑滚轮鼠标一律 false
	touchEnded  bool // 触控板手指明确抬起或取消（0ms 立即启动回弹）
	momentum    bool // 是否处于系统惯性滑行阶段
}

// scrollGestureTracker 跟踪单个滚动容器上的真实触控板手势会话：
//   - 真实触控板手势（macOS NSEvent.phase / Windows DirectManipulation / Linux Wayland）会发出非 ScrollNoPhase 的阶段事件；
//   - 普通滚轮与平滑滚轮鼠标（Logi Options+/Mos/LinearMouse）永远只有 ScrollNoPhase，即使驱动伪造 Momentum 也因无前置触摸阶段而零回弹。
type scrollGestureTracker struct {
	touchActive bool
	lastTouchAt time.Time
}

func (t *scrollGestureTracker) observe(now time.Time, ev ui.ScrollEvent) scrollGestureState {
	switch ev.Phase {
	case ui.ScrollBegan, ui.ScrollMoved:
		t.touchActive = ev.Precise
		if ev.Precise {
			t.lastTouchAt = now
		}
		return scrollGestureState{allowBounce: ev.Precise}
	case ui.ScrollEnded:
		// 保留短窗口内的活跃标记，使紧随抬手到达的同波惯性事件被识别为真实触控板惯性。
		t.touchActive = ev.Precise
		if ev.Precise {
			t.lastTouchAt = now
		}
		return scrollGestureState{allowBounce: ev.Precise, touchEnded: true}
	case ui.ScrollCanceled:
		t.touchActive = false
		return scrollGestureState{allowBounce: ev.Precise, touchEnded: true}
	default:
		if ev.Momentum {
			if ev.Precise && t.touchActive && !t.lastTouchAt.IsZero() && now.Sub(t.lastTouchAt) <= scrollTouchFreshWindow {
				t.lastTouchAt = now
				return scrollGestureState{allowBounce: true, momentum: true}
			}
			// 未经过真实触摸阶段却带有 Momentum 的事件（如第三方平滑鼠标驱动伪造惯性）一律禁止回弹。
			t.touchActive = false
			return scrollGestureState{momentum: true}
		}
		// 无阶段且非惯性的事件属于滚轮输入（含平滑滚轮鼠标），立即结束触控手势会话。
		t.touchActive = false
		return scrollGestureState{}
	}
}

const (
	scrollbarIntentWindow    = 240 * time.Millisecond
	scrollbarMaxShrinkStep   = float32(6)
	scrollbarMaxGrowStep     = float32(8)
	scrollbarEdgeSnapEpsilon = float32(0.5)
)

// scrollbarStabilizer 针对变高虚拟列表跨未测量大块行滚动导致 maxY 突变的问题，
// 用剩余路程比例微分映射保持滑块位置与真实滚动方向严格单调一致，并阻尼滑块高度骤缩，
// 同时保证触顶归 0、触底归底、调头无瞬移且拖拽结束零跳变衔接。
type scrollbarStabilizer struct {
	initialized bool
	trackH      float32
	dispTop     float32
	dispH       float32
	lastY       float32
	lastMaxY    float32
	intentDir   int
	intentAt    time.Time
}

func (s *scrollbarStabilizer) noteIntent(dir int, now time.Time) {
	if dir != 0 {
		s.intentDir, s.intentAt = dir, now
	}
}

func (s *scrollbarStabilizer) syncFromDrag(top, h, trackH, scrollY, maxY float32) {
	s.initialized = trackH > overlayBarMinSquish+4 && maxY > 1
	s.trackH, s.dispTop, s.dispH = trackH, top, h
	s.lastY, s.lastMaxY, s.intentDir = scrollY, maxY, 0
}

func (s *scrollbarStabilizer) activeDir(now time.Time, scrollY, maxY float32, extDir int, extAt time.Time) int {
	if extDir != 0 && !extAt.IsZero() && now.Sub(extAt) <= scrollbarIntentWindow {
		return extDir
	}
	if s.intentDir != 0 && !s.intentAt.IsZero() && now.Sub(s.intentAt) <= scrollbarIntentWindow {
		return s.intentDir
	}
	prevDist, curDist := max(float32(0), s.lastMaxY-s.lastY), max(float32(0), maxY-scrollY)
	dY, dMaxY, dDist := scrollY-s.lastY, maxY-s.lastMaxY, curDist-prevDist
	if dMaxY > 1 {
		if dDist > 0.5 {
			return -1
		}
		if dY > 0.5 && dDist <= 0.5 {
			return 1
		}
	}
	if abs32(dMaxY) <= 1 {
		if dY < -0.5 {
			return -1
		}
		if dY > 0.5 {
			return 1
		}
	}
	return 0
}

func (s *scrollbarStabilizer) resolve(
	now time.Time,
	viewH, topInset, bottomInset, scrollY, maxY, overscroll float32,
	reduced bool,
	extDir int,
	extAt time.Time,
) overlayBarMetrics {
	raw := computeOverlayBarMetrics(viewH, topInset, bottomInset, scrollY, maxY, overscroll)
	if raw.trackH <= overlayBarMinSquish+4 || maxY <= 1 {
		s.initialized = false
		return raw
	}
	if abs32(overscroll) >= 0.5 {
		s.lastY, s.lastMaxY = scrollY, maxY
		return raw
	}
	if !s.initialized || abs32(raw.trackH-s.trackH) > 1 {
		s.initialized = true
		s.trackH = raw.trackH
		s.dispTop = raw.thumbTop
		s.dispH = raw.thumbH
		s.lastY, s.lastMaxY = scrollY, maxY
		return raw
	}
	if scrollY <= scrollbarEdgeSnapEpsilon {
		s.dispH, s.dispTop, s.lastY, s.lastMaxY = raw.thumbH, 0, scrollY, maxY
		return buildOverlayBarMetrics(viewH, raw.trackH, 0, raw.thumbH, max(float32(0), raw.trackH-raw.thumbH))
	}
	if maxY-scrollY <= scrollbarEdgeSnapEpsilon {
		travel := max(float32(0), raw.trackH-raw.thumbH)
		s.dispH, s.dispTop, s.lastY, s.lastMaxY = raw.thumbH, travel, scrollY, maxY
		return buildOverlayBarMetrics(viewH, raw.trackH, travel, raw.thumbH, travel)
	}
	if abs32(scrollY-s.lastY) < 0.01 && abs32(maxY-s.lastMaxY) < 0.01 {
		return buildOverlayBarMetrics(viewH, raw.trackH, s.dispTop, s.dispH, max(float32(0), raw.trackH-s.dispH))
	}
	dir := s.activeDir(now, scrollY, maxY, extDir, extAt)
	if dir == 0 {
		s.dispTop, s.dispH, s.lastY, s.lastMaxY = raw.thumbTop, raw.thumbH, scrollY, maxY
		return raw
	}
	nextH := raw.thumbH
	if !reduced && abs32(raw.thumbH-s.dispH) > 0.5 {
		if dh := raw.thumbH - s.dispH; dh < 0 {
			nextH = s.dispH - min(-dh, min(scrollbarMaxShrinkStep, max(float32(1), -dh*0.20)))
		} else {
			nextH = s.dispH + min(dh, min(scrollbarMaxGrowStep, max(float32(1), dh*0.25)))
		}
		nextH = min(raw.trackH, max(overlayBarMinThumb, nextH))
	}
	nextTravel := max(float32(0), raw.trackH-nextH)
	prevDist, curDist := max(float32(0), s.lastMaxY-s.lastY), max(float32(0), maxY-scrollY)
	nextTop := s.dispTop
	if dir < 0 {
		stepUp := curDist - prevDist
		if stepUp <= 0.1 {
			stepUp = max(float32(0), s.lastY-scrollY)
		}
		if stepUp > 0 && scrollY+stepUp > 0 {
			nextTop = max(float32(0), s.dispTop-s.dispTop*(stepUp/(scrollY+stepUp)))
		}
		if raw.thumbTop <= s.dispTop && abs32(maxY-s.lastMaxY) <= 2 && abs32(raw.thumbTop-nextTop) <= 1.5 {
			nextTop = raw.thumbTop
		}
		nextTop = min(nextTop, min(s.dispTop, nextTravel))
	} else {
		stepDown := scrollY - s.lastY
		if stepDown <= 0.1 {
			stepDown = max(float32(0), prevDist-curDist)
		}
		remBot := max(float32(0), nextTravel-s.dispTop)
		if stepDown > 0 && curDist+stepDown > 0 {
			nextTop = min(nextTravel, s.dispTop+remBot*(stepDown/(curDist+stepDown)))
		}
		if raw.thumbTop >= s.dispTop && abs32(maxY-s.lastMaxY) <= 2 && abs32(raw.thumbTop-nextTop) <= 1.5 {
			nextTop = raw.thumbTop
		}
		nextTop = max(nextTop, min(s.dispTop, nextTravel))
	}
	s.dispTop, s.dispH, s.lastY, s.lastMaxY = nextTop, nextH, scrollY, maxY
	return buildOverlayBarMetrics(viewH, raw.trackH, nextTop, nextH, nextTravel)
}
