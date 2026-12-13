package delivery

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"plume/internal/core/llm"
	"plume/internal/core/session"
)

func TestBusThreeStatesIdlePreemptionAndConfirmSteered(t *testing.T) {
	bus := NewBus()
	if bus.State("s1") != StateIdle {
		t.Fatalf("初始应为 idle，got=%s", bus.State("s1"))
	}

	// 启动空闲后台任务（如空闲压缩）。
	idleCtx, release, ok := bus.AcquireIdleJob(context.Background(), "s1")
	if !ok || bus.State("s1") != StateBackground {
		t.Fatalf("空闲态应允许启动后台作业，ok=%v state=%s", ok, bus.State("s1"))
	}
	defer release()

	// 用户发来 Steer 插话：必须立即抢占取消后台空闲作业。
	bus.PushSteered("s1", session.QueueItem{ID: "st-1", Text: "换个写法"})
	select {
	case <-idleCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("PushSteered 应立即抢占取消后台空闲作业")
	}

	// PeekSteered 查看不出队，直到 confirm 被调用才移除。
	item, confirm, has := bus.PeekSteered("s1")
	if !has || item.ID != "st-1" {
		t.Fatalf("应读到 st-1，got=%+v has=%v", item, has)
	}
	if item2, _, has2 := bus.PeekSteered("s1"); !has2 || item2.ID != "st-1" {
		t.Fatal("confirm 前重复 Peek 仍应保留该项")
	}
	confirm()
	if _, _, has3 := bus.PeekSteered("s1"); has3 {
		t.Fatal("confirm 后该插话项应已移除")
	}

	// OnIdle 钩子在 EndTurn 后触发。
	bus.BeginTurn("s1")
	fired := false
	bus.OnIdle("s1", func() { fired = true })
	if fired {
		t.Fatal("运行中注册 OnIdle 不应立即触发")
	}
	bus.EndTurn("s1")
	if !fired || bus.State("s1") != StateIdle {
		t.Fatalf("EndTurn 后应触发 OnIdle 并回到 idle，fired=%v state=%s", fired, bus.State("s1"))
	}
}

func TestBackgroundCoalescerBatchesWithinWindow(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	var ids [][]string
	done := make(chan struct{}, 1)

	c := NewBackgroundCoalescer(30*time.Millisecond, func(_ string, body string, childIDs []string) {
		mu.Lock()
		bodies = append(bodies, body)
		ids = append(ids, childIDs)
		mu.Unlock()
		select {
		case done <- struct{}{}:
		default:
		}
	})
	defer c.Close()

	c.Push(BackgroundNotice{SessionID: "s1", ChildID: "c1", Summary: "task A done"})
	c.Push(BackgroundNotice{SessionID: "s1", ChildID: "c2", Summary: "task B done"})

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("聚合窗口到期未触发回调")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 1 || !strings.Contains(bodies[0], DeliveredHeader) || !strings.Contains(bodies[0], "task A done") || !strings.Contains(bodies[0], "task B done") {
		t.Fatalf("两条后台通知应合并为单条带安全头消息，got=%+v", bodies)
	}
	if len(ids[0]) != 2 {
		t.Fatalf("应收集 2 个 childID，got=%v", ids[0])
	}
}

func TestWithSteeringNoteDoesNotMutateOriginal(t *testing.T) {
	orig := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "first"}}},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "working"}}},
		{Role: llm.RoleUser, Steered: true, Content: []llm.Content{{Type: "text", Text: "pivot now"}}},
	}
	next := WithSteeringNote(orig, SteeringInline)
	if len(orig[2].Content) != 1 {
		t.Fatal("WithSteeringNote 不得修改原始消息切片")
	}
	if len(next[2].Content) != 3 ||
		next[2].Content[0].Text != SteerNoteText ||
		next[2].Content[1].Text != "pivot now" ||
		next[2].Content[2].Text != SteerAfterNoteText {
		t.Fatalf("普通插话请求副本应带前后双端 steering 说明，got=%+v", next[2].Content)
	}
}

func TestWithSteeringNoteInterruptedContext(t *testing.T) {
	t.Run("mid-stream aborted reply", func(t *testing.T) {
		orig := []llm.Message{
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "old task"}}},
			{Role: llm.RoleAssistant, StopReason: llm.StopAborted, Content: []llm.Content{{Type: "text", Text: "half answer"}}},
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "new direction"}}},
		}
		next := WithSteeringNote(orig, SteeringInterrupted)
		if len(orig[1].Content) != 1 || len(orig[2].Content) != 1 {
			t.Fatal("主动打断说明不得污染原消息切片")
		}
		if len(next[1].Content) != 2 || next[1].Content[1].Text != InterruptedPrevReplyNoteText {
			t.Fatalf("停在半截的前一条助手消息副本应标明中断，got=%+v", next[1].Content)
		}
		if len(next[2].Content) != 3 ||
			next[2].Content[0].Text != InterruptedBeforeNoteText ||
			next[2].Content[1].Text != "new direction" ||
			next[2].Content[2].Text != InterruptedAfterNoteText {
			t.Fatalf("主动打断新消息副本应包含前后说明，got=%+v", next[2].Content)
		}
	})

	t.Run("canceled tool batch keeps tool_use order", func(t *testing.T) {
		orig := []llm.Message{
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "run build"}}},
			{Role: llm.RoleAssistant, StopReason: llm.StopToolUse, Content: []llm.Content{
				{Type: "text", Text: "running"},
				{Type: "tool_use", ID: "call_1", Name: "bash"},
			}},
			{Role: llm.RoleUser, Content: []llm.Content{
				{Type: "tool_result", ToolUseID: "call_1", Status: "stopped", IsError: true, Result: "命令在完成前已被取消，结果不可视为执行成功。"},
			}},
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "stop and answer this"}}},
		}
		next := WithSteeringNote(orig, SteeringInterrupted)
		if len(next[1].Content) != 3 || next[1].Content[1].Text != InterruptedPrevReplyNoteText || next[1].Content[2].Type != "tool_use" {
			t.Fatalf("含 tool_use 的中断前文应在 tool_use 之前插入中断标记，got=%+v", next[1].Content)
		}
		if len(next[3].Content) != 3 || next[3].Content[0].Text != InterruptedBeforeNoteText || next[3].Content[2].Text != InterruptedAfterNoteText {
			t.Fatalf("工具取消后的主动打断消息应带前后说明，got=%+v", next[3].Content)
		}
	})

	t.Run("does not mark earlier completed reply when interrupted before first token", func(t *testing.T) {
		orig := []llm.Message{
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "done turn"}}},
			{Role: llm.RoleAssistant, StopReason: llm.StopDone, Content: []llm.Content{{Type: "text", Text: "complete"}}},
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "interrupted empty turn"}}},
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "send now"}}},
		}
		next := WithSteeringNote(orig, SteeringInterrupted)
		if len(next[1].Content) != 1 {
			t.Fatalf("更早已完成的助手消息不应被误加中断标记，got=%+v", next[1].Content)
		}
		if len(next[3].Content) != 3 || next[3].Content[0].Text != InterruptedBeforeNoteText {
			t.Fatalf("最新用户消息仍应带主动打断说明，got=%+v", next[3].Content)
		}
	})

	t.Run("does not mark earlier completed tool turn when next step aborted before first token", func(t *testing.T) {
		orig := []llm.Message{
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "check status"}}},
			{Role: llm.RoleAssistant, StopReason: llm.StopToolUse, Content: []llm.Content{
				{Type: "text", Text: "checking"},
				{Type: "tool_use", ID: "call_ok", Name: "bash"},
			}},
			{Role: llm.RoleUser, Content: []llm.Content{
				{Type: "tool_result", ToolUseID: "call_ok", Result: "all clean"},
			}},
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "switch task"}}},
		}
		next := WithSteeringNote(orig, SteeringInterrupted)
		if len(next[1].Content) != 2 {
			t.Fatalf("工具已成功完成的上一轮助手消息不应被误标中断，got=%+v", next[1].Content)
		}
		if len(next[3].Content) != 3 || next[3].Content[0].Text != InterruptedBeforeNoteText || next[3].Content[2].Text != InterruptedAfterNoteText {
			t.Fatalf("新用户消息仍应带主动打断前后说明，got=%+v", next[3].Content)
		}
	})

	t.Run("marks unpaired tool_use when aborted before tool_result persisted", func(t *testing.T) {
		orig := []llm.Message{
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "run tool"}}},
			{Role: llm.RoleAssistant, StopReason: llm.StopToolUse, Content: []llm.Content{
				{Type: "text", Text: "running"},
				{Type: "tool_use", ID: "call_pending", Name: "bash"},
			}},
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "cancel and pivot"}}},
		}
		next := WithSteeringNote(orig, SteeringInterrupted)
		if len(next[1].Content) != 3 || next[1].Content[1].Text != InterruptedPrevReplyNoteText || next[1].Content[2].Type != "tool_use" {
			t.Fatalf("未配对 tool_use 的助手消息应在 tool_use 前插入中断标记，got=%+v", next[1].Content)
		}
	})
}

func TestQueueSliceOpsAndSafeSendNow(t *testing.T) {
	q := []session.QueueItem{
		{ID: "q1", Text: "normal1"},
		{ID: "q2", Text: "normal2"},
	}
	q = InsertSteeredInSlice(q, session.QueueItem{ID: "s1", Text: "steer1"})
	if q[0].ID != "s1" || !q[0].Steered || q[1].ID != "q1" {
		t.Fatalf("Steered 项应排在普通项之前：%+v", q)
	}
	if _, _, movable := CanMoveItemInSlice(q, "s1"); movable {
		t.Fatal("Steered 项不可拖动")
	}
	if _, minIdx, movable := CanMoveItemInSlice(q, "q2"); !movable || minIdx != 1 {
		t.Fatalf("普通项可移动但不能越过 Steered 区：minIdx=%d movable=%v", minIdx, movable)
	}
	// SafeSendNow 失败时不删项。
	qAfterFail, ok := SafeSendNow(q, "q1", func(session.QueueItem) bool { return false })
	if ok || len(qAfterFail) != 3 {
		t.Fatalf("dispatch 失败时不得移除队列项：ok=%v len=%d", ok, len(qAfterFail))
	}
	qAfterOK, ok := SafeSendNow(q, "q1", func(session.QueueItem) bool { return true })
	if !ok || len(qAfterOK) != 2 {
		t.Fatalf("dispatch 成功后应移除队列项：ok=%v len=%d", ok, len(qAfterOK))
	}
}

func TestIdleJobGenerationPreventsStaleReleaseRace(t *testing.T) {
	bus := NewBus()
	ctx := context.Background()

	ctx1, release1, ok1 := bus.AcquireIdleJob(ctx, "s-gen")
	if !ok1 || ctx1 == nil || bus.State("s-gen") != StateBackground {
		t.Fatal("空闲会话应能获取第一个后台作业并进入 StateBackground")
	}
	// 前台对话抢占取消 J1 后快速结束，紧接着启动第二个后台作业 J2。
	bus.BeginTurn("s-gen")
	if ctx1.Err() == nil {
		t.Fatal("BeginTurn 应立即取消 J1")
	}
	bus.EndTurn("s-gen")
	ctx2, release2, ok2 := bus.AcquireIdleJob(ctx, "s-gen")
	if !ok2 || ctx2 == nil || bus.State("s-gen") != StateBackground {
		t.Fatal("回归空闲后应能获取第二个后台作业 J2")
	}
	idleFired := 0
	bus.OnIdle("s-gen", func() { idleFired++ })

	// J1 滞后执行 release1：绝不能把 J2 的槽位清回 StateIdle 或误触发 OnIdle。
	release1()
	if bus.State("s-gen") != StateBackground || idleFired != 0 {
		t.Fatalf("滞后 release1 不得破坏 J2 状态或误触发 OnIdle：state=%v idleFired=%d", bus.State("s-gen"), idleFired)
	}
	// J2 正常释放后才回归 StateIdle 并唤醒 OnIdle。
	release2()
	if bus.State("s-gen") != StateIdle || idleFired != 1 {
		t.Fatalf("J2 释放后应回到 StateIdle 并准确触发一次 OnIdle：state=%v idleFired=%d", bus.State("s-gen"), idleFired)
	}
}

func TestBeginTurnGenerationPreventsStaleEndTurnClobberingNextTurn(t *testing.T) {
	bus := NewBus()
	end1 := bus.BeginTurn("s-turn")
	end2 := bus.BeginTurn("s-turn")

	idleFired := 0
	bus.OnIdle("s-turn", func() { idleFired++ })

	// Turn 1 滞后调用 end1()：绝不能篡改 Turn 2 的 StateRunning 或误唤醒 OnIdle。
	end1()
	if bus.State("s-turn") != StateRunning || idleFired != 0 {
		t.Fatalf("旧轮滞后 end1 不得覆盖新轮运行态：state=%v idleFired=%d", bus.State("s-turn"), idleFired)
	}

	// Turn 2 正常调用 end2()：恢复 StateIdle 并唤醒一次 OnIdle。
	end2()
	if bus.State("s-turn") != StateIdle || idleFired != 1 {
		t.Fatalf("Turn 2 结束后应回到 StateIdle 并触发 OnIdle：state=%v idleFired=%d", bus.State("s-turn"), idleFired)
	}

	// CancelIdle 立即取消在途后台作业并回归 StateIdle。
	jCtx, release, ok := bus.AcquireIdleJob(context.Background(), "s-turn")
	if !ok {
		t.Fatal("空闲态应成功获取后台作业")
	}
	defer release()
	bus.CancelIdle("s-turn")
	if jCtx.Err() == nil || bus.State("s-turn") != StateIdle {
		t.Fatalf("CancelIdle 应立即取消后台作业并回归 StateIdle：err=%v state=%v", jCtx.Err(), bus.State("s-turn"))
	}

	// OnIdleOrDefer 在空闲态同步走 syncFn，在运行态延后走 deferredFn。
	syncHits, deferHits := 0, 0
	bus.OnIdleOrDefer("s-turn", func() { syncHits++ }, func() { deferHits++ })
	if syncHits != 1 || deferHits != 0 {
		t.Fatalf("空闲态应仅同步调用 syncFn：sync=%d defer=%d", syncHits, deferHits)
	}
	end3 := bus.BeginTurn("s-turn")
	bus.OnIdleOrDefer("s-turn", func() { syncHits++ }, func() { deferHits++ })
	if syncHits != 1 || deferHits != 0 {
		t.Fatalf("运行态不得立即触发回调：sync=%d defer=%d", syncHits, deferHits)
	}
	end3()
	if syncHits != 1 || deferHits != 1 {
		t.Fatalf("运行结束后应准确触发一次 deferredFn：sync=%d defer=%d", syncHits, deferHits)
	}
}
