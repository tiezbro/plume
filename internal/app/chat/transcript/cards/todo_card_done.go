// todo_card_done.go 管理计划与待办卡片全完成时的短暂确认停留期（展示完整打勾动画与完成进度）及退场透明度曲线。
package cards

import (
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent/workflow"
	"plume/internal/ui/molecules/agentplan"
	"plume/internal/ui/tokens/motion"
)

const (
	// todoDoneHoldDur 与 planCheckDrawDur(220ms) 描边完成点及既有 shell 355ms 退场回归窗对齐：
	// 停留期保持 StatusCompleted 与 N/N 进度完整可见，随后经 140ms 两段式退场（总计 340ms）。
	todoDoneHoldDur = 200 * time.Millisecond
	todoDoneExitDur = 140 * time.Millisecond
	// todoExitFadeFloor 将淡出与高度收拢拆为互斥两段：g∈[0.35,1] 保持完整高度与圆角底边框柔滑淡出，
	// g∈[0,0.35) 在透明度严格为 0 时再收拢高度，彻底避免可见态 ClipY 腰斩文字与底边框。
	todoExitFadeFloor float32 = 0.35
)

func todoDoneExitAnimation() ui.Animation {
	return ui.Animation{Duration: todoDoneExitDur, Ease: motion.EaseIn, NonMotion: true}
}

func todoSlotExitAnimation() ui.Animation {
	return ui.Animation{Duration: todoDoneExitDur, Ease: ui.Easing(func(t float32) float32 { return t }), NonMotion: true}
}

// todoExitOpacity 在 g∈[todoExitFadeFloor, 1] 柔滑淡出/淡入，进入高度收拢段前严格归零。
func todoExitOpacity(g float32) float32 {
	if g >= 0.998 {
		return 1
	}
	t := min(float32(1), max(float32(0), (g-todoExitFadeFloor)/(1-todoExitFadeFloor)))
	return t * t
}

// todoExitOffsetY 在可见淡出段给予轻微 4px 下沉（严格小于输入框 8px 间距，零压盖）。
func todoExitOffsetY(g float32) float32 {
	if g >= 0.998 {
		return 0
	}
	t := min(float32(1), max(float32(0), (g-todoExitFadeFloor)/(1-todoExitFadeFloor)))
	return (1 - t) * 4
}

// todoExitHeightFrac 在可见淡出段保持 1.0 完整高度，仅在完全透明段线性收拢至 0。
func todoExitHeightFrac(g float32) float32 {
	if g >= todoExitFadeFloor {
		return 1
	}
	return max(float32(0), g/todoExitFadeFloor)
}

type todoDoneHold struct {
	holding *ui.Signal[bool]
	rev     *ui.Signal[uint64]
	cancel  func()
	hasSnap bool
	snap    agentplan.Snapshot
}

func newTodoDoneHold() *todoDoneHold {
	return &todoDoneHold{
		holding: ui.NewSignal(false),
		rev:     ui.NewSignal(uint64(0)),
	}
}

func (h *todoDoneHold) stop() {
	if h == nil {
		return
	}
	if h.cancel != nil {
		h.cancel()
		h.cancel = nil
	}
	if h.holding.Peek() {
		h.holding.Set(false)
	}
}

func (h *todoDoneHold) clearSnap() {
	if h == nil || !h.hasSnap {
		return
	}
	h.hasSnap = false
	h.snap = agentplan.Snapshot{}
	h.rev.Set(h.rev.Peek() + 1)
}

func (h *todoDoneHold) start(c *ui.Context, snap agentplan.Snapshot, onDone func()) {
	h.stop()
	h.snap = snap
	h.hasSnap = true
	h.rev.Set(h.rev.Peek() + 1)
	if c == nil {
		if onDone != nil {
			onDone()
		}
		return
	}
	h.holding.Set(true)
	h.cancel = c.After(todoDoneHoldDur, func() {
		h.cancel = nil
		if h.holding.Peek() {
			h.holding.Set(false)
		}
		if onDone != nil {
			onDone()
		}
	})
}

func isSessionPlanCompleted(a *state.App, planKey string, tl statewf.TodoTimelineSnap) bool {
	if a != nil && planKey != "" {
		if plans := a.AgentRuntime.Workflow.Plans; plans != nil {
			if st := plans.Get(planKey); st != nil && st.Plan != nil && len(st.Plan.Steps) > 0 {
				return isUnifiedPlanDone(st)
			}
		}
	}
	return len(tl.Items) > 0 && workflow.AllCompleted(tl.Items)
}
