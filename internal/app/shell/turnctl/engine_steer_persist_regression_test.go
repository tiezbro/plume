package turnctl

import (
	"context"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/state"
	"plume/internal/core/llm"
)

func TestPluginEngineSteerPersistFailureAndRecovery(t *testing.T) {
	t.Run("pre_first_token_persist_failed_then_recovers_in_place", func(t *testing.T) {
		runner := newMockEngineRunner()
		started := make(chan struct{})
		release := make(chan struct{})
		runner.onRun = func(_ context.Context, _ string, _ pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			close(started)
			<-release
			return pluginapi.EngineTurnResult{StopReason: "done", Text: "已融合插话完成"}, nil
		}
		runner.onSteer = func(_ context.Context, _ string, _ pluginapi.EngineTurnSteerRequest) (bool, string, error) {
			return true, "accepted", nil
		}

		tc, sc, a, st, updates, engModel := newEngineTestHarness(t, runner)
		ctx := context.Background()
		sum, err := st.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		view := &state.SessionView{Id: sum.ID}
		a.Views[sum.ID] = view

		tc.StartTurn(view, "实现功能 A", nil, false, engModel)
		<-started

		// 仅拦截已受理插话写入 records，不阻断后续正常回复落盘。
		execQueueTriggerSQL(t, st.Path(), `
			CREATE TRIGGER fail_steered_record_insert
			BEFORE INSERT ON records
			WHEN NEW.body LIKE '%"steered":true%'
			BEGIN
				SELECT RAISE(ABORT, 'steer_record_write_failed');
			END;
		`)

		tc.EnqueueSteeredToView(view, "顺便补上边界测试", nil)
		waitCond(t, updates, "首段回复前插话受理并弹出保存失败提示", func() bool {
			return len(view.Queue) == 0 && len(view.Messages) >= 3 && hasErrorToastContaining(a, "steer_record_write_failed")
		})
		a.RT.FlushDB()
		drainUpdates(updates)

		if len(view.Messages) != 3 {
			close(release)
			t.Fatalf("期望 [user0, steeredUser, streamingReply] 共 3 条，got=%d", len(view.Messages))
		}
		if view.Messages[1].Seq >= 0 || !strings.Contains(view.Messages[1].PersistError, "steer_record_write_failed") {
			close(release)
			t.Fatalf("保存失败的插话气泡应保留 Seq<0 且带 PersistError，got seq=%d persistErr=%q", view.Messages[1].Seq, view.Messages[1].PersistError)
		}

		// 放行最终回复，此时插话触发器仍在生效。
		close(release)
		waitCond(t, updates, "首轮完成且不重复发起新轮", func() bool {
			return view.Cancel == nil && len(view.Messages) == 3 && view.Messages[2].Done
		})
		a.RT.FlushDB()
		drainUpdates(updates)

		midMsgs, err := st.Messages(ctx, sum.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(midMsgs) != 2 || midMsgs[0].Text() != "实现功能 A" || midMsgs[1].Text() != "已融合插话完成" {
			t.Fatalf("恢复写入前 records 应仅含原消息与最终回复，got=%+v", midMsgs)
		}
		midQueue, err := st.ListQueue(ctx, sum.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(midQueue) != 0 {
			t.Fatalf("引擎已受理的待补存插话不得进入普通待发队列，got=%+v", midQueue)
		}

		// 恢复写入并重开会话：应自动按原位补存插话且引擎不重复执行。
		execQueueTriggerSQL(t, st.Path(), `DROP TRIGGER fail_steered_record_insert;`)
		delete(a.Views, sum.ID)
		sc.ShowSession(sum.ID)
		waitCond(t, updates, "重开会话完成原位补存与回放", func() bool {
			v := a.Views[sum.ID]
			return v != nil && !v.Loading
		})
		drainUpdates(updates)

		reloaded := a.Views[sum.ID]
		if len(reloaded.Messages) != 3 {
			t.Fatalf("重开后期望 3 条消息，got=%d msgs=%+v", len(reloaded.Messages), reloaded.Messages)
		}
		if reloaded.Messages[0].Text != "实现功能 A" ||
			!reloaded.Messages[1].Steered || reloaded.Messages[1].Text != "顺便补上边界测试" || reloaded.Messages[1].Seq != 1 || reloaded.Messages[1].PersistError != "" ||
			reloaded.Messages[2].Text != "已融合插话完成" || reloaded.Messages[2].Seq != 2 {
			t.Fatalf("重开后插话位置或序号错误: m0=%+v m1=%+v m2=%+v", reloaded.Messages[0], reloaded.Messages[1], reloaded.Messages[2])
		}
		if len(reloaded.Queue) != 0 {
			t.Fatalf("重开恢复后待发队列应为空，got=%+v", reloaded.Queue)
		}
		assertEngineCallCounts(t, runner, 1, 1)
	})

	t.Run("mid_stream_persist_failed_then_recovers_in_place", func(t *testing.T) {
		runner := newMockEngineRunner()
		firstTextSent := make(chan struct{})
		releaseAfterSteer := make(chan struct{})
		runner.onRun = func(_ context.Context, _ string, _ pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "先完成主逻辑"})
			close(firstTextSent)
			<-releaseAfterSteer
			emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "已同步更新文档"})
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}
		runner.onSteer = func(_ context.Context, _ string, _ pluginapi.EngineTurnSteerRequest) (bool, string, error) {
			return true, "accepted", nil
		}

		tc, sc, a, st, updates, engModel := newEngineTestHarness(t, runner)
		ctx := context.Background()
		sum, err := st.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		view := &state.SessionView{Id: sum.ID}
		a.Views[sum.ID] = view

		tc.StartTurn(view, "开发主逻辑", nil, false, engModel)
		<-firstTextSent
		waitCond(t, updates, "首段正文上屏", func() bool {
			return len(view.Messages) >= 2 && view.Messages[1].Text == "先完成主逻辑"
		})

		execQueueTriggerSQL(t, st.Path(), `
			CREATE TRIGGER fail_mid_steered_record_insert
			BEFORE INSERT ON records
			WHEN NEW.body LIKE '%"steered":true%'
			BEGIN
				SELECT RAISE(ABORT, 'mid_steer_write_failed');
			END;
		`)

		tc.EnqueueSteeredToView(view, "别忘了更新文档", nil)
		waitCond(t, updates, "回复中途插话受理并弹出保存失败提示", func() bool {
			return len(view.Queue) == 0 && len(view.Messages) >= 4 && hasErrorToastContaining(a, "mid_steer_write_failed")
		})
		a.RT.FlushDB()
		drainUpdates(updates)

		if view.Messages[2].Seq >= 0 || !view.Messages[2].Steered || view.Messages[2].Text != "别忘了更新文档" || !strings.Contains(view.Messages[2].PersistError, "mid_steer_write_failed") {
			close(releaseAfterSteer)
			t.Fatalf("回复中途插话保存失败气泡状态异常: %+v", view.Messages[2])
		}

		close(releaseAfterSteer)
		waitCond(t, updates, "回合结束", func() bool {
			return view.Cancel == nil && len(view.Messages) == 4 && view.Messages[3].Done
		})
		a.RT.FlushDB()
		drainUpdates(updates)

		// 尚未恢复写入时模拟冷启动 UnsteerAll：绝不得把已受理待补存项洗白为普通队列项。
		_ = st.UnsteerAll(ctx)
		stillQueue, err := st.ListQueue(ctx, sum.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(stillQueue) != 0 {
			t.Fatalf("写入仍失败时 UnsteerAll 不得将已受理插话洗白进普通待发队列，got=%+v", stillQueue)
		}

		// 恢复写入后，模拟冷启动 UnsteerAll + 重开会话 ShowSession。
		execQueueTriggerSQL(t, st.Path(), `DROP TRIGGER fail_mid_steered_record_insert;`)
		if err := st.UnsteerAll(ctx); err != nil {
			t.Fatalf("恢复写入后 UnsteerAll 补存失败: %v", err)
		}
		delete(a.Views, sum.ID)
		sc.ShowSession(sum.ID)
		waitCond(t, updates, "重开会话回放完成", func() bool {
			v := a.Views[sum.ID]
			return v != nil && !v.Loading
		})
		drainUpdates(updates)

		reloaded := a.Views[sum.ID]
		if len(reloaded.Messages) != 4 {
			t.Fatalf("重开后期望 4 条消息，got=%d msgs=%+v", len(reloaded.Messages), reloaded.Messages)
		}
		if reloaded.Messages[0].Text != "开发主逻辑" ||
			reloaded.Messages[1].Text != "先完成主逻辑" ||
			!reloaded.Messages[2].Steered || reloaded.Messages[2].Text != "别忘了更新文档" || reloaded.Messages[2].Seq != 2 ||
			reloaded.Messages[3].Text != "已同步更新文档" || reloaded.Messages[3].Seq != 3 {
			t.Fatalf("回复中途插话重开后顺序异常: m0=%+v m1=%+v m2=%+v m3=%+v",
				reloaded.Messages[0], reloaded.Messages[1], reloaded.Messages[2], reloaded.Messages[3])
		}
		if len(reloaded.Queue) != 0 {
			t.Fatalf("重开恢复后待发队列应为空，got=%+v", reloaded.Queue)
		}
		assertEngineCallCounts(t, runner, 1, 1)
	})

	t.Run("message_saved_but_queue_delete_failed_recovers_without_resending", func(t *testing.T) {
		runner := newMockEngineRunner()
		started := make(chan struct{})
		release := make(chan struct{})
		runner.onRun = func(_ context.Context, _ string, _ pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			close(started)
			<-release
			return pluginapi.EngineTurnResult{StopReason: "done", Text: "最终结果"}, nil
		}
		runner.onSteer = func(_ context.Context, _ string, _ pluginapi.EngineTurnSteerRequest) (bool, string, error) {
			return true, "accepted", nil
		}

		tc, sc, a, st, updates, engModel := newEngineTestHarness(t, runner)
		ctx := context.Background()
		sum, err := st.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		view := &state.SessionView{Id: sum.ID}
		a.Views[sum.ID] = view

		tc.StartTurn(view, "原始任务", nil, false, engModel)
		<-started

		// 仅拦截 queue 删除，允许 records 正常写入。
		execQueueTriggerSQL(t, st.Path(), `
			CREATE TRIGGER fail_steer_queue_delete
			BEFORE DELETE ON queue
			BEGIN
				SELECT RAISE(ABORT, 'queue_delete_blocked');
			END;
		`)

		tc.EnqueueSteeredToView(view, "补充约束", nil)
		waitCond(t, updates, "插话已落盘且删队列写败弹错", func() bool {
			return len(view.Queue) == 0 && len(view.Messages) >= 3 && hasErrorToastContaining(a, "queue_delete_blocked")
		})
		a.RT.FlushDB()
		drainUpdates(updates)

		if view.Messages[1].Seq < 0 {
			close(release)
			t.Fatalf("消息保存成功时 Seq 应 >= 0，got=%d", view.Messages[1].Seq)
		}

		close(release)
		waitCond(t, updates, "首轮完成", func() bool {
			return view.Cancel == nil && len(view.Messages) == 3 && view.Messages[2].Done
		})
		a.RT.FlushDB()
		drainUpdates(updates)

		// 1) 在删除触发器仍未解除时直接重开 ShowSession：即使删库持续失败也不得复活回待发队列。
		delete(a.Views, sum.ID)
		sc.ShowSession(sum.ID)
		waitCond(t, updates, "删库仍受阻时重开会话完成", func() bool {
			v := a.Views[sum.ID]
			return v != nil && !v.Loading
		})
		drainUpdates(updates)
		if len(a.Views[sum.ID].Queue) != 0 {
			t.Fatalf("删库持续失败时直接重开会话也不得复活已保存插话到待发队列，got=%+v", a.Views[sum.ID].Queue)
		}

		// 2) 恢复 queue 删除能力，先执行冷启动 UnsteerAll，再补跑滞后 RemoveQueueItemDB，最后重开会话。
		execQueueTriggerSQL(t, st.Path(), `DROP TRIGGER fail_steer_queue_delete;`)
		savedClientID := a.Views[sum.ID].Messages[1].ClientID
		if err := st.UnsteerAll(ctx); err != nil {
			t.Fatalf("UnsteerAll 清理已保存残留队列失败: %v", err)
		}
		if savedClientID != "" {
			tc.RemoveQueueItemDB(sum.ID, savedClientID)
			a.RT.FlushDB()
			drainUpdates(updates)
		}
		delete(a.Views, sum.ID)
		sc.ShowSession(sum.ID)
		waitCond(t, updates, "重开会话完成", func() bool {
			v := a.Views[sum.ID]
			return v != nil && !v.Loading
		})
		drainUpdates(updates)

		reloaded := a.Views[sum.ID]
		if len(reloaded.Queue) != 0 {
			t.Fatalf("消息已保存、删队列失败恢复后不得复活回待发队列，got=%+v", reloaded.Queue)
		}
		if len(reloaded.Messages) != 3 || reloaded.Messages[0].Text != "原始任务" ||
			!reloaded.Messages[1].Steered || reloaded.Messages[1].Text != "补充约束" ||
			reloaded.Messages[2].Text != "最终结果" {
			t.Fatalf("重开后消息历史应恰好包含插话 1 次且保序，got=%+v", reloaded.Messages)
		}
		if _, startedAgain := tc.PumpIdleQueueHead(reloaded); startedAgain {
			t.Fatal("残留队列清理后不得再次启动引擎")
		}
		assertEngineCallCounts(t, runner, 1, 1)
	})

	t.Run("engine_rejected_steer_follows_normal_queue_rule", func(t *testing.T) {
		runner := newMockEngineRunner()
		started1 := make(chan struct{})
		release1 := make(chan struct{})
		steerRejected := make(chan struct{}, 1)
		turnCount := 0
		runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			turnCount++
			if turnCount == 1 {
				close(started1)
				<-release1
				return pluginapi.EngineTurnResult{StopReason: "done", Text: "第一轮完成"}, nil
			}
			return pluginapi.EngineTurnResult{StopReason: "done", Text: "第二轮回复:" + req.Text}, nil
		}
		runner.onSteer = func(_ context.Context, _ string, _ pluginapi.EngineTurnSteerRequest) (bool, string, error) {
			select {
			case steerRejected <- struct{}{}:
			default:
			}
			return false, "busy", nil
		}

		tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
		ctx := context.Background()
		sum, err := st.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		view := &state.SessionView{Id: sum.ID}
		a.Views[sum.ID] = view

		tc.StartTurn(view, "首轮任务", nil, false, engModel)
		<-started1

		tc.EnqueueSteeredToView(view, "拒绝后排队续发", nil)
		<-steerRejected
		a.RT.FlushDB()
		drainUpdates(updates)

		if len(view.Queue) != 1 || view.Queue[0].Text != "拒绝后排队续发" {
			close(release1)
			t.Fatalf("引擎拒绝时应保留原排队项，got=%+v", view.Queue)
		}

		close(release1)
		waitCond(t, updates, "轮末自动按普通队列续发第二轮", func() bool {
			return view.Cancel == nil && len(view.Queue) == 0 && len(view.Messages) >= 4 && view.Messages[3].Done
		})
		drainUpdates(updates)

		stored, err := st.Messages(ctx, sum.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(stored) != 4 || stored[2].Role != llm.RoleUser || stored[2].Steered || stored[2].Text() != "拒绝后排队续发" {
			t.Fatalf("引擎拒绝后应作为普通新回合落盘，got=%+v", stored)
		}
		assertEngineCallCounts(t, runner, 2, 1)
	})
}

func hasErrorToastContaining(a *state.App, substr string) bool {
	for _, toast := range a.PendingToasts {
		if toast.Type == "error" && strings.Contains(toast.Title, substr) {
			return true
		}
	}
	return false
}

func assertEngineCallCounts(t *testing.T, runner *mockEngineRunner, wantRuns, wantSteers int) {
	t.Helper()
	runner.mu.Lock()
	gotRuns, gotSteers := len(runner.runCalls), len(runner.steerCalls)
	runner.mu.Unlock()
	if gotRuns != wantRuns || gotSteers != wantSteers {
		t.Fatalf("引擎调用次数异常: want runs=%d steers=%d, got runs=%d steers=%d", wantRuns, wantSteers, gotRuns, gotSteers)
	}
}
