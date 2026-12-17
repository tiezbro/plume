// reveal_handoff.go 在前台流式回复尚有可见播尾积压时协调快收尾与插话/排队交接，避免双回复并发打字。
package turnctl

import (
	"context"
	"sync"
	"time"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
)

const (
	// revealHandoffMaxWait 为前台播尾交接提供兜底上限（覆盖快收尾 420ms 与末字淡入 400ms），
	// 防止窗口最小化或帧循环暂停时无限挂起队列与步骤推进。
	revealHandoffMaxWait = 1600 * time.Millisecond
	// revealCheckDispatchWait 限制后台查询主线程挂载态的等待上限，防止退出期阻塞。
	revealCheckDispatchWait = 500 * time.Millisecond
)

func (t *Controller) cancelRevealPump(view *state.SessionView) {
	if view == nil {
		return
	}
	if view.RevealPump.CancelTimer != nil {
		view.RevealPump.CancelTimer()
		view.RevealPump.CancelTimer = nil
	}
	view.RevealPump.Pending = false
	view.RevealPump.Gen++
}

func (t *Controller) flushTrailingReplyReveal(view *state.SessionView) {
	if view == nil {
		return
	}
	for i := len(view.Messages) - 1; i >= 0; i-- {
		m := view.Messages[i]
		if m == nil {
			continue
		}
		if m.Mine {
			break
		}
		if m.Pace != nil {
			m.FlushReveal()
			m.SyncStream(false)
		}
	}
}

func (t *Controller) hasPendingPostTurnWake(view *state.SessionView) bool {
	a := t.App
	if a == nil || view == nil || view.Id == "" || a.RT == nil {
		return false
	}
	if a.RT.Collab != nil && a.RT.Collab.Hub() != nil && a.RT.Collab.Hub().ReadyCount(view.Id) > 0 && t.WakeCollabSession != nil {
		return true
	}
	return a.RT.Agent != nil && a.RT.Agent.DeliveryBus().PendingBackgroundNoticeCount(view.Id) > 0
}

func (t *Controller) pumpPostTurnWakes(view *state.SessionView) bool {
	a := t.App
	if a == nil || view == nil || view.Id == "" || a.RT == nil {
		return false
	}
	if a.RT.Collab != nil && a.RT.Collab.Hub() != nil && a.RT.Collab.Hub().ReadyCount(view.Id) > 0 && t.WakeCollabSession != nil {
		t.WakeCollabSession(view.Id)
		if view.Cancel != nil {
			return true
		}
	}
	if a.RT.Agent != nil && a.RT.Agent.DeliveryBus().PendingBackgroundNoticeCount(view.Id) > 0 {
		t.OnBackgroundNoticesReady(view.Id)
		if view.Cancel != nil {
			return true
		}
	}
	return false
}

// deferRevealPumpIfNeeded 在前台可见流式回复仍在播尾时启用快收尾并暂缓自动出队；
// 非前台、已播完或已开减少动效时直接返回 false，保持零延迟推进。
func (t *Controller) deferRevealPumpIfNeeded(view *state.SessionView, reply *state.ChatMessage) bool {
	a := t.App
	if a == nil || view == nil || reply == nil || !reply.NeedsRevealHandoff(a.ReduceMotion()) {
		return false
	}
	reply.ArmFastTailReveal()
	reply.SyncStream(true)
	t.cancelRevealPump(view)
	view.RevealPump.Pending = true
	gen := view.RevealPump.Gen
	reply.AddRevealWaiter(func() {
		t.completeRevealPump(view, gen)
	})
	if !view.RevealPump.Pending || view.RevealPump.Gen != gen {
		return true
	}
	// 因为后台兜底定时器运行在非主线程，所以须显式捕获并判空 DispatchFn 再回主线程完成出队。
	var dispatch func(func())
	if a.RT != nil {
		dispatch = a.RT.DispatchFn()
	}
	if dispatch != nil {
		timer := time.AfterFunc(revealHandoffMaxWait, func() {
			dispatch(func() {
				t.completeRevealPump(view, gen)
			})
		})
		view.RevealPump.CancelTimer = func() {
			timer.Stop()
		}
	}
	a.Signals.Notify(kit.DomainChat, kit.DomainComposer)
	t.refreshPopoutAndTray()
	return true
}

func (t *Controller) completeRevealPump(view *state.SessionView, gen uint64) {
	a := t.App
	if a == nil || view == nil || !view.RevealPump.Pending || view.RevealPump.Gen != gen {
		return
	}
	t.cancelRevealPump(view)
	if view.Disposed || a.SessionList.PendingDeletes[view.Id] {
		return
	}
	orphaned := (view.Id != "" && a.Views[view.Id] != view) || (view.Id == "" && a.Draft != view)
	if orphaned || view.Cancel != nil || view.PendingResend != nil || view.PendingSendNow != nil {
		return
	}
	if len(view.Queue) > 0 {
		if _, started := t.PumpIdleQueueHead(view); started {
			return
		}
	}
	t.UnsteerSessionQueue(view, true)
	if len(view.Queue) == 0 {
		if t.pumpPostTurnWakes(view) {
			return
		}
		t.ScheduleIdleCompactionForView(view)
	}
	a.Signals.Notify(kit.DomainChat, kit.DomainComposer, kit.DomainSidebar)
	t.refreshPopoutAndTray()
}

// buildSteerRevealConsumer 为 L1 harness 注入步骤边界插话消费钩子：
// 无插话时零开销直返；有插话且上一条回复正在前台逐字播尾时先快收尾播完，再重窥 DeliveryBus 避免发出已撤销项。
func (t *Controller) buildSteerRevealConsumer(
	ctx context.Context,
	snap *turnLaunchSnapshot,
	sessionID string,
	curReply **state.ChatMessage,
) func() (session.QueueItem, func(), bool) {
	if snap == nil || snap.rt == nil || snap.rt.Agent == nil || sessionID == "" {
		return nil
	}
	bus := snap.rt.Agent.DeliveryBus()
	if bus == nil {
		return nil
	}
	return func() (session.QueueItem, func(), bool) {
		if ctx.Err() != nil {
			return session.QueueItem{}, nil, false
		}
		if _, _, ok := bus.PeekSteered(sessionID); !ok {
			return session.QueueItem{}, nil, false
		}
		t.waitForReplyRevealBeforeSteer(ctx, snap, curReply)
		if ctx.Err() != nil {
			return session.QueueItem{}, nil, false
		}
		return bus.PeekSteered(sessionID)
	}
}

func (t *Controller) waitForReplyRevealBeforeSteer(
	ctx context.Context,
	snap *turnLaunchSnapshot,
	curReply **state.ChatMessage,
) {
	if snap == nil || snap.UpdateAndNotify == nil || curReply == nil {
		return
	}
	checked := make(chan struct{})
	waitCh := make(chan struct{})
	var closeWait sync.Once
	needWait := false
	// 因为本方法运行在后台回合协程，所以所有 *state.App 与 *state.ChatMessage 读写必须经 UpdateAndNotify 回到主线程。
	snap.UpdateAndNotify(func() {
		defer close(checked)
		a := t.App
		cur := *curReply
		if a == nil || cur == nil || !cur.NeedsRevealHandoff(a.ReduceMotion()) {
			return
		}
		cur.Done = true
		cur.ArmFastTailReveal()
		cur.SyncStream(false)
		needWait = true
		cur.AddRevealWaiter(func() {
			closeWait.Do(func() { close(waitCh) })
		})
		a.Signals.Notify(kit.DomainChat)
	})
	checkTimer := time.NewTimer(revealCheckDispatchWait)
	select {
	case <-checked:
		checkTimer.Stop()
	case <-ctx.Done():
		checkTimer.Stop()
		return
	case <-checkTimer.C:
		return
	}
	if !needWait {
		return
	}
	waitTimer := time.NewTimer(revealHandoffMaxWait)
	defer waitTimer.Stop()
	select {
	case <-waitCh:
	case <-ctx.Done():
	case <-waitTimer.C:
	}
}
