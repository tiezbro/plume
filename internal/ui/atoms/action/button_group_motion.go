// button_group_motion.go 封装 ButtonGroup 底层滑行高亮、发丝分隔线隐显状态机与原地交叉微升换字动效。
package action

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/theme"
)

const (
	btnGroupSnappyDur       = 200 * time.Millisecond
	btnGroupFadeDur         = 150 * time.Millisecond
	btnGroupLabelOutDur     = 140 * time.Millisecond
	btnGroupLabelInDur      = 200 * time.Millisecond
	btnGroupSettleThreshold = float64(0.9985)
	btnGroupHighlightInset  = float32(3)
	btnGroupDividerInsetY   = float32(9)
)

var (
	btnGroupSnappySpring = ui.SpringOptions{Duration: btnGroupSnappyDur, Bounce: 0}
	btnGroupSnappySettle = btnGroupSnappySpring.SettleTime()
)

type btnGroupScalarAnim struct {
	val, from, target float32
	startAt           time.Time
	dur               time.Duration
	moving            bool
}

func (a *btnGroupScalarAnim) set(now time.Time, target float32, dur time.Duration, reduced bool) {
	cur := a.sample(now)
	if reduced || dur <= 0 {
		a.val, a.from, a.target, a.moving = target, target, target, false
		return
	}
	if math.Abs(float64(a.target-target)) < 0.001 && (a.moving || math.Abs(float64(cur-target)) < 0.001) {
		return
	}
	a.from, a.target, a.startAt, a.dur = cur, target, now, dur
	a.moving = math.Abs(float64(target-cur)) > 0.002
	if !a.moving {
		a.val = target
	}
}

func (a *btnGroupScalarAnim) sample(now time.Time) float32 {
	if !a.moving {
		return a.val
	}
	elapsed := now.Sub(a.startAt)
	if elapsed <= 0 {
		return a.from
	}
	t := float32(elapsed.Seconds() / a.dur.Seconds())
	if t >= 1 {
		a.moving = false
		a.val = a.target
		return a.val
	}
	inv := 1 - t
	a.val = a.from + (a.target-a.from)*(1-inv*inv*inv)
	return a.val
}

func easeBtnGroupEnter(t float32) float32 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	return float32(1 - math.Pow(float64(1-t), 3.6))
}

func easeBtnGroupStandard(t float32) float32 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	inv := 1 - t
	return 1 - inv*inv*inv
}

// buttonGroupMotionState 维护底层滑行高亮几何、透明度、按压态与发丝分隔线的逐帧动画状态（主线程零锁）。
type buttonGroupMotionState struct {
	hasTarget bool
	sliding   bool
	activeIdx int
	from      [2]float32
	target    [2]float32
	slideAt   time.Time
	alpha     btnGroupScalarAnim
	press     btnGroupScalarAnim
	divAlphas []float32
	divLastAt time.Time
}

func newButtonGroupMotionState(segCount int) *buttonGroupMotionState {
	divs := make([]float32, max(0, segCount-1))
	for i := range divs {
		divs[i] = 1
	}
	return &buttonGroupMotionState{activeIdx: -1, divAlphas: divs}
}

func (m *buttonGroupMotionState) syncTarget(
	now time.Time, idx int, left, right float32, pressed, instant, reduced bool,
) {
	if idx < 0 || right <= left {
		if m.activeIdx != -1 || reduced {
			m.activeIdx = -1
			m.alpha.set(now, 0, btnGroupFadeDur, reduced)
			m.press.set(now, 0, btnGroupFadeDur, reduced)
			if reduced {
				m.hasTarget, m.sliding = false, false
			}
		}
		return
	}
	prevIdx := m.activeIdx
	m.activeIdx = idx
	if !m.hasTarget || prevIdx < 0 || instant || reduced {
		m.hasTarget, m.sliding = true, false
		m.from, m.target = [2]float32{left, right}, [2]float32{left, right}
	} else if idx != prevIdx {
		curL, curR, _ := m.sampleRect(now)
		m.from = [2]float32{curL, curR}
		m.target = [2]float32{left, right}
		m.slideAt = now
		m.sliding = true
	} else if !m.sliding {
		m.from, m.target = [2]float32{left, right}, [2]float32{left, right}
	} else {
		m.target = [2]float32{left, right}
	}
	m.alpha.set(now, 1, btnGroupFadeDur, reduced)
	if pressed {
		m.press.set(now, 1, 100*time.Millisecond, reduced)
	} else {
		m.press.set(now, 0, btnGroupFadeDur, reduced)
	}
}

func (m *buttonGroupMotionState) sampleRect(now time.Time) (left, right float32, moving bool) {
	if !m.hasTarget {
		return 0, 0, false
	}
	if !m.sliding {
		return m.target[0], m.target[1], false
	}
	elapsed := max(time.Duration(0), now.Sub(m.slideAt))
	rawP := btnGroupSnappySpring.Progress(elapsed)
	if elapsed >= btnGroupSnappySettle || rawP >= btnGroupSettleThreshold {
		m.sliding = false
		m.from = m.target
		return m.target[0], m.target[1], false
	}
	p := float32(max(0.0, min(1.0, rawP)))
	return m.from[0] + (m.target[0]-m.from[0])*p, m.from[1] + (m.target[1]-m.from[1])*p, true
}

func (m *buttonGroupMotionState) stepDividers(now time.Time, reduced bool) bool {
	if len(m.divAlphas) == 0 {
		return false
	}
	var dt float32
	if !m.divLastAt.IsZero() {
		dt = min(float32(0.1), max(float32(0), float32(now.Sub(m.divLastAt).Seconds())))
	}
	m.divLastAt = now
	step := dt / float32(btnGroupFadeDur.Seconds())
	moving := false
	for i := range m.divAlphas {
		want := float32(1)
		if m.activeIdx >= 0 && (m.activeIdx == i || m.activeIdx == i+1) {
			want = 0
		}
		if reduced {
			m.divAlphas[i] = want
			continue
		}
		diff := want - m.divAlphas[i]
		if math.Abs(float64(diff)) <= 0.005 {
			m.divAlphas[i] = want
			continue
		}
		if step <= 0 {
			moving = true
			continue
		}
		if math.Abs(float64(diff)) <= float64(step) {
			m.divAlphas[i] = want
		} else if diff > 0 {
			m.divAlphas[i] += step
			moving = true
		} else {
			m.divAlphas[i] -= step
			moving = true
		}
	}
	return moving
}

// buildCrossfadeSegmentLabel 复刻 Arc UI ButtonGroup 原地交叉微升换字动效：
// 文案变化时旧文案 140ms 向上轻飘消隐（0→-3.5px），新文案 200ms EaseEnter 自下轻升显影（+4.5→0px），稳态 0fps 停钟。
func buildCrossfadeSegmentLabel(
	key string, labelFn func() string, fontSize float32, fgColor func() s.Color, isReducedFn func() bool,
) {
	initText := ui.Untrack(labelFn)
	curTextSig := ui.NewSignal(initText)
	prevTextSig := ui.NewSignal("")
	inAlphaSig := ui.NewSignal(float32(1))
	inYSig := ui.NewSignal(float32(0))
	outAlphaSig := ui.NewSignal(float32(0))
	outYSig := ui.NewSignal(float32(0))

	var (
		animating bool
		elapsed   time.Duration
	)
	reset := func() {
		animating = false
		prevTextSig.Set("")
		inAlphaSig.Set(1)
		inYSig.Set(0)
		outAlphaSig.Set(0)
		outYSig.Set(0)
	}
	loop := ui.OnFrame(func(f ui.Frame) bool {
		if !animating {
			return false
		}
		if ui.Untrack(isReducedFn) {
			reset()
			return false
		}
		if f.Delta > 0 {
			elapsed += f.Delta
		}
		tOut := float32(elapsed.Seconds() / btnGroupLabelOutDur.Seconds())
		if tOut >= 1 {
			if prevTextSig.Peek() != "" {
				prevTextSig.Set("")
			}
			outAlphaSig.Set(0)
			outYSig.Set(-3.5)
		} else {
			pOut := easeBtnGroupStandard(tOut)
			outAlphaSig.Set(1 - pOut)
			outYSig.Set(-3.5 * pOut)
		}
		tIn := float32(elapsed.Seconds() / btnGroupLabelInDur.Seconds())
		if tIn >= 1 {
			reset()
			return false
		}
		pIn := easeBtnGroupEnter(tIn)
		inAlphaSig.Set(pIn)
		inYSig.Set(4.5 * (1 - pIn))
		return true
	})
	loop.Stop()

	firstWatch := true
	ui.Watch(labelFn, func(next, _ string) {
		if firstWatch {
			firstWatch = false
			curTextSig.Set(next)
			return
		}
		prev := curTextSig.Peek()
		if next == prev {
			return
		}
		curTextSig.Set(next)
		if ui.Untrack(isReducedFn) {
			loop.Stop()
			reset()
			return
		}
		prevTextSig.Set(prev)
		elapsed, animating = 0, true
		inAlphaSig.Set(0)
		inYSig.Set(4.5)
		outAlphaSig.Set(1)
		outYSig.Set(0)
		loop.Start()
	})
	ui.OnCleanup(func() {
		animating = false
		loop.Stop()
	})

	ui.Box().Key(key).Style(s.Position(s.Relative), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Text(curTextSig.Get).Style(
			s.FontSize(fontSize), s.FontWeight(theme.WeightMedium), s.TextColor(fgColor), s.SingleLine(true),
			s.Dynamic(func() s.Attr {
				a, y := inAlphaSig.Get(), inYSig.Get()
				if a >= 0.999 && y == 0 {
					return s.Of()
				}
				return s.Of(s.Opacity(a), s.Y(y))
			}),
		)
		ui.Show(func() bool { return prevTextSig.Get() != "" }, func() {
			ui.Row().PassThrough(true).Style(
				s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
				s.Align(s.Center), s.Justify(s.Center),
				s.Dynamic(func() s.Attr { return s.Of(s.Opacity(outAlphaSig.Get()), s.Y(outYSig.Get())) }),
			).Children(func() {
				ui.Text(prevTextSig.Get).Style(
					s.FontSize(fontSize), s.FontWeight(theme.WeightMedium), s.TextColor(fgColor), s.SingleLine(true),
				)
			})
		})
	})
}
