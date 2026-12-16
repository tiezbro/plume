// chat_running_tail.go 渲染运行指示行尾部的互斥活性槽（实时速率/心电图 ↔ 静候状态）与原位错峰淡切。
package running

import (
	"fmt"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

const (
	runningTailNone uint8 = iota
	runningTailLive
	runningTailStage
)

// runningTailSwapAttr 定义运行行尾部互斥态（实时速率/心电图 ↔ 静候状态）的原位错峰淡切：
// 旧态脱离文档流 70ms 原地淡尽，新态借助 AfterExits 在同一 X 锚点 140ms 淡入，零横向飞入或右推。
var runningTailSwapAttr = theme.MotionAttr(motion.Spec{
	Transition: ui.Transition{
		Animation:    ui.Animation{Duration: 140 * time.Millisecond, Ease: motion.EaseOut},
		Opacity:      true,
		ExitDuration: 70 * time.Millisecond,
		ExitEase:     motion.EaseIn,
		AfterExits:   true,
	},
	Enter:    s.Opacity(0),
	Exit:     s.Opacity(0),
	HasEnter: true,
	HasExit:  true,
})

type runningTailSpec struct {
	cp           *state.ChatPane
	turnKey      int
	reduced      bool
	readRed      func() bool
	accent       s.Color
	sep          func()
	readoutText  func(func() string) func()
	snapMemo     *ui.Memo[runningViewSnap]
	budgetMemo   *ui.Memo[runningRowBudget]
	statusMemo   *ui.Memo[runningStatus]
	rateAnim     ui.Reader[float32]
	stageBaseCol func() s.Color
	stageLitCol  func() s.Color
}

// renderRunningTail 统一托管运行行尾部的「实时速率/心电图」与「静候下文/静候回音」互斥槽：
// 外层与 run-tokens 同拍开合，内层通过 DynamicOn + AfterExits 原位替换，杜绝并行缩宽拽飞文本。
func renderRunningTail(sp runningTailSpec) {
	liveRateOpen := func() bool {
		return sp.budgetMemo.Get().showRate && sp.snapMemo.Get().showRate && sp.rateAnim.Get() >= 0.05
	}
	liveTraceOpen := func() bool {
		return sp.budgetMemo.Get().showTrace && sp.snapMemo.Get().showTrace
	}
	stageOpen := func() bool {
		return sp.budgetMemo.Get().showStage && sp.snapMemo.Get().statusText != ""
	}
	tailOpen := func() bool {
		return stageOpen() || liveRateOpen() || liveTraceOpen()
	}

	// 因为整槽收起时外层 PlumeReadoutFlush 仍需保留内容完成淡出，所以此处冻结最近一次有效模式，避免退场期触发内层误切。
	lastTailMode := runningTailNone
	tailModeMemo := ui.NewMemo(func() uint8 {
		switch {
		case stageOpen():
			lastTailMode = runningTailStage
		case liveRateOpen() || liveTraceOpen():
			lastTailMode = runningTailLive
		}
		return lastTailMode
	})

	tailSwapAttr := s.Dynamic(func() s.Attr {
		if sp.readRed() {
			return s.Attr{}
		}
		return runningTailSwapAttr
	})

	anim.PlumeReadoutFlush(paneScopedKey(sp.cp, "run-tail"), tailOpen, sp.reduced, func() {
		ui.DynamicOn(tailModeMemo.Get, func(mode uint8) {
			switch mode {
			case runningTailLive:
				ui.Row().Key(paneScopedKey(sp.cp, fmt.Sprintf("run-tail-live-%d", sp.turnKey))).Style(
					s.NoShrink(true), s.Align(s.Center), tailSwapAttr,
				).Children(func() {
					anim.PlumeReadout(
						paneScopedKey(sp.cp, "run-rate"),
						liveRateOpen,
						true,
						sp.sep,
						sp.reduced,
						sp.readoutText(func() string { return fmt.Sprintf("%.1f tok/s", sp.rateAnim.Get()) }),
					)
					anim.PlumeReadout(
						paneScopedKey(sp.cp, "run-trace"),
						liveTraceOpen,
						true,
						sp.sep,
						sp.reduced,
						func() {
							anim.DrawStreamTrace(func() []anim.TextArrival { return sp.snapMemo.Get().arrivals }, sp.accent, sp.reduced)
						},
					)
				})
			case runningTailStage:
				ui.Row().Key(paneScopedKey(sp.cp, fmt.Sprintf("run-tail-stage-%d", sp.turnKey))).Style(
					s.NoShrink(true), s.Gap(8), s.Padding(0, 0, 0, 8), s.Align(s.Center), tailSwapAttr,
				).Children(func() {
					sp.sep()
					primitive.Text(primitive.TextSpec{
						Value:         func() string { return sp.statusMemo.Get().text },
						FontSize:      13,
						Color:         sp.stageBaseCol,
						GlideLitColor: sp.stageLitCol,
						TabularNums:   true,
						SingleLine:    true,
						Glide:         func() bool { return !sp.readRed() },
					})
				})
			}
		})
	})
}
