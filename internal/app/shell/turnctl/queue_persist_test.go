// queue_persist_test.go 验证 SQLite 队列写败权威快照自愈、DeliveryBus 插话槽同步、QueueOpGen 并发防复活与孤儿视图守卫。
package turnctl

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/commands"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/infra/storage/sqlitedb"
)

func execQueueTriggerSQL(t *testing.T, dbPath, ddl string) {
	t.Helper()
	eng, err := sqlitedb.Open(context.Background(), sqlitedb.Config{Path: dbPath})
	if err != nil {
		t.Fatalf("open sqlitedb for trigger failed: %v", err)
	}
	defer func() { _ = eng.Close() }()
	if err := eng.ExecWrite(context.Background(), func(rw *sqlitedb.DB) error {
		_, execErr := rw.Execute(context.Background(), ddl)
		return execErr
	}); err != nil {
		t.Fatalf("execute trigger ddl %q failed: %v", ddl, err)
	}
}

func bindManualUIDispatch(a *state.App) func() int {
	ch := make(chan func(), 64)
	a.RT.BindDispatch(func(fn func()) {
		if fn != nil {
			ch <- fn
		}
	})
	return func() int {
		ran := 0
		for {
			select {
			case fn := <-ch:
				fn()
				ran++
			default:
				return ran
			}
		}
	}
}

func assertQueueHasNoID(t *testing.T, step string, queue []session.QueueItem, forbiddenID string) {
	t.Helper()
	for _, it := range queue {
		if it.ID == forbiddenID {
			t.Fatalf("%s: 已出队或已消费项 %q 不得复活回 view.Queue，实际=%+v", step, forbiddenID, queue)
		}
	}
}

func TestQueueWriteFailureRollbacksToAuthoritativeSnapshot(t *testing.T) {
	ctx := context.Background()
	tc, a, st := newTestTurnController(t)
	a.RT.Agent = agent.NewKernel(st, agent.NewRegistry())
	bus := a.RT.Agent.DeliveryBus()
	drainUI := bindManualUIDispatch(a)

	sum, err := st.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	q1, err := st.Enqueue(ctx, sum.ID, session.QueueItem{ID: "q-auth-1", Text: "auth-1"})
	if err != nil {
		t.Fatal(err)
	}
	q2, err := st.Enqueue(ctx, sum.ID, session.QueueItem{ID: "q-auth-2", Text: "auth-2"})
	if err != nil {
		t.Fatal(err)
	}

	view := &state.SessionView{
		Id:    sum.ID,
		Queue: []session.QueueItem{q1, q2},
	}
	a.Views[sum.ID] = view

	assertRolledBack := func(step string, prevToasts int, errSubstr string) {
		t.Helper()
		a.RT.FlushDB()
		drainUI()
		if len(a.PendingToasts) <= prevToasts {
			t.Fatalf("%s: 写库失败后应弹出错误 Toast，当前 PendingToasts=%+v", step, a.PendingToasts)
		}
		lastToast := a.PendingToasts[len(a.PendingToasts)-1]
		if lastToast.Type != "error" || !strings.Contains(lastToast.Title, errSubstr) {
			t.Fatalf("%s: 错误 Toast 类型或内容异常: %+v (期望包含 %q)", step, lastToast, errSubstr)
		}
		if len(view.Queue) != 2 || view.Queue[0].ID != q1.ID || view.Queue[1].ID != q2.ID || view.Queue[0].Steered || view.Queue[1].Steered {
			t.Fatalf("%s: view.Queue 未按 SQLite 权威快照回滚，实际=%+v", step, view.Queue)
		}
		if got, _, ok := bus.PeekSteered(sum.ID); ok {
			t.Fatalf("%s: 权威快照无插话项时 DeliveryBus 插话槽应清空，实际残留=%+v", step, got)
		}
	}

	// 1. Enqueue 写败回滚。
	execQueueTriggerSQL(t, st.Path(), `
		CREATE TRIGGER fail_queue_insert
		BEFORE INSERT ON queue
		BEGIN
			SELECT RAISE(ABORT, 'disk_full_insert');
		END;
	`)
	prevToasts := len(a.PendingToasts)
	tc.EnqueueToView(view, "optimistic-tail", nil)
	if len(view.Queue) != 3 {
		t.Fatalf("EnqueueToView 乐观阶段应有 3 项，实际=%d", len(view.Queue))
	}
	assertRolledBack("Enqueue", prevToasts, "disk_full_insert")

	// 2. PushSteered 写败回滚（验证真实 DeliveryBus 乐观入槽后被权威快照清理）。
	prevToasts = len(a.PendingToasts)
	tc.EnqueueSteeredToView(view, "optimistic-steer", nil)
	if len(view.Queue) != 3 || !view.Queue[0].Steered {
		t.Fatalf("EnqueueSteeredToView 乐观阶段应将插话置于队首，实际=%+v", view.Queue)
	}
	if peeked, _, ok := bus.PeekSteered(sum.ID); !ok || peeked.Text != "optimistic-steer" {
		t.Fatalf("EnqueueSteeredToView 乐观阶段应同步推入 DeliveryBus，实际 ok=%v item=%+v", ok, peeked)
	}
	assertRolledBack("PushSteered", prevToasts, "disk_full_insert")

	// 3. AdoptDraft 写败自愈（验证草稿转正写盘失败时回滚视图队列并清理 DeliveryBus 插话槽）。
	sumDraft, err := st.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	draftView := &state.SessionView{
		Queue: []session.QueueItem{
			{ID: "q-draft-steer", Text: "draft-steer", Steered: true},
			{ID: "q-draft-normal", Text: "draft-normal"},
		},
	}
	a.Draft = draftView
	prevToasts = len(a.PendingToasts)
	if !tc.AdoptDraft(draftView, sumDraft) {
		t.Fatal("AdoptDraft 应接纳活跃草稿视图")
	}
	if peeked, _, ok := bus.PeekSteered(sumDraft.ID); !ok || peeked.ID != "q-draft-steer" {
		t.Fatalf("AdoptDraft 乐观阶段应将草稿插话同步入 DeliveryBus，实际 ok=%v item=%+v", ok, peeked)
	}
	a.RT.FlushDB()
	drainUI()
	if len(a.PendingToasts) <= prevToasts || !strings.Contains(a.PendingToasts[len(a.PendingToasts)-1].Title, "disk_full_insert") {
		t.Fatalf("AdoptDraft 写败应弹出错误 Toast，实际=%+v", a.PendingToasts)
	}
	if len(draftView.Queue) != 0 {
		t.Fatalf("AdoptDraft 全部写败后 draftView.Queue 应回滚为空，实际=%+v", draftView.Queue)
	}
	if got, _, ok := bus.PeekSteered(sumDraft.ID); ok {
		t.Fatalf("AdoptDraft 写败回滚后 DeliveryBus 插话槽应清空，实际残留=%+v", got)
	}
	execQueueTriggerSQL(t, st.Path(), `DROP TRIGGER fail_queue_insert;`)

	// 4. RemoveQueueItem 写败回滚。
	execQueueTriggerSQL(t, st.Path(), `
		CREATE TRIGGER fail_queue_delete
		BEFORE DELETE ON queue
		BEGIN
			SELECT RAISE(ABORT, 'disk_full_delete');
		END;
	`)
	prevToasts = len(a.PendingToasts)
	tc.RemoveQueueItem(view, q1.ID)
	if len(view.Queue) != 1 {
		t.Fatalf("RemoveQueueItem 乐观阶段应仅剩 1 项，实际=%+v", view.Queue)
	}
	assertRolledBack("RemoveQueueItem", prevToasts, "disk_full_delete")
	execQueueTriggerSQL(t, st.Path(), `DROP TRIGGER fail_queue_delete;`)

	// 5. MoveQueueItem 写败回滚。
	execQueueTriggerSQL(t, st.Path(), `
		CREATE TRIGGER fail_queue_update
		BEFORE UPDATE ON queue
		BEGIN
			SELECT RAISE(ABORT, 'disk_full_update');
		END;
	`)
	prevToasts = len(a.PendingToasts)
	tc.MoveQueueItem(view, q2.ID, -1)
	if len(view.Queue) != 2 || view.Queue[0].ID != q2.ID {
		t.Fatalf("MoveQueueItem 乐观阶段应将 q2 移至队首，实际=%+v", view.Queue)
	}
	assertRolledBack("MoveQueueItem", prevToasts, "disk_full_update")

	// 6. PromoteQueueItem 写败回滚（验证真实 DeliveryBus 乐观入槽后被清理）。
	view.Cancel = func() {}
	prevToasts = len(a.PendingToasts)
	tc.PromoteQueueItemToSteer(view, q2.ID)
	if len(view.Queue) != 2 || view.Queue[0].ID != q2.ID || !view.Queue[0].Steered {
		t.Fatalf("PromoteQueueItemToSteer 乐观阶段应将 q2 提升为队首插话，实际=%+v", view.Queue)
	}
	if peeked, _, ok := bus.PeekSteered(sum.ID); !ok || peeked.ID != q2.ID {
		t.Fatalf("PromoteQueueItemToSteer 乐观阶段应推入 DeliveryBus，实际 ok=%v item=%+v", ok, peeked)
	}
	assertRolledBack("PromoteQueueItem", prevToasts, "disk_full_update")

	// 7. DemoteSteered（UnsteerSessionQueue）写败回滚：权威快照含 Steered=true 项，验证 DeliveryBus 被按快照重建。
	execQueueTriggerSQL(t, st.Path(), `DROP TRIGGER fail_queue_update;`)
	qSteer, err := st.PushSteered(ctx, sum.ID, session.QueueItem{ID: "q-auth-steer", Text: "auth-steer", Steered: true})
	if err != nil {
		t.Fatal(err)
	}
	view.Queue = []session.QueueItem{qSteer, q1, q2}
	view.QueueOpGen++
	bus.PushSteered(sum.ID, qSteer)
	execQueueTriggerSQL(t, st.Path(), `
		CREATE TRIGGER fail_queue_update
		BEFORE UPDATE ON queue
		BEGIN
			SELECT RAISE(ABORT, 'disk_full_demote');
		END;
	`)
	prevToasts = len(a.PendingToasts)
	tc.UnsteerSessionQueue(view, true)
	if got, _, ok := bus.PeekSteered(sum.ID); ok {
		t.Fatalf("UnsteerSessionQueue 乐观阶段应先清空 DeliveryBus 插话槽，实际残留=%+v", got)
	}
	if len(view.Queue) != 3 || view.Queue[0].Steered || view.Queue[2].Steered {
		t.Fatalf("UnsteerSessionQueue 乐观阶段应将插话项洗白，实际=%+v", view.Queue)
	}
	a.RT.FlushDB()
	drainUI()
	if len(a.PendingToasts) <= prevToasts || !strings.Contains(a.PendingToasts[len(a.PendingToasts)-1].Title, "disk_full_demote") {
		t.Fatalf("DemoteSteered 写败应弹出错误 Toast，实际=%+v", a.PendingToasts)
	}
	if len(view.Queue) != 3 || view.Queue[0].ID != qSteer.ID || !view.Queue[0].Steered {
		t.Fatalf("DemoteSteered 写败应恢复权威插话项至队首，实际=%+v", view.Queue)
	}
	rebuilt, _, ok := bus.PeekSteered(sum.ID)
	if !ok || rebuilt.ID != qSteer.ID || rebuilt.Text != qSteer.Text || !rebuilt.Steered {
		t.Fatalf("DemoteSteered 写败回滚后必须按权威快照重建 DeliveryBus 插话槽，实际 ok=%v item=%+v", ok, rebuilt)
	}
	execQueueTriggerSQL(t, st.Path(), `DROP TRIGGER fail_queue_update;`)
}

func TestQueueConsecutiveEnqueueFirstWriteFailurePreservesSecondOptimisticItem(t *testing.T) {
	ctx := context.Background()
	tc, a, st := newTestTurnController(t)
	a.RT.Agent = agent.NewKernel(st, agent.NewRegistry())
	bus := a.RT.Agent.DeliveryBus()
	drainUI := bindManualUIDispatch(a)

	sum, err := st.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// 仅对第一条包含 poison-first 的入队触发 SQLite 写库失败，第二条入队正常成功。
	execQueueTriggerSQL(t, st.Path(), fmt.Sprintf(`
		CREATE TRIGGER fail_first_enqueue_only
		BEFORE INSERT ON queue
		WHEN NEW.session_id = '%s' AND NEW.body LIKE '%%poison-first%%'
		BEGIN
			SELECT RAISE(ABORT, 'first_enqueue_io_error');
		END;
	`, sum.ID))

	view := &state.SessionView{Id: sum.ID}
	a.Views[sum.ID] = view

	tc.EnqueueToView(view, "poison-first", nil)
	if view.QueueOpGen != 1 {
		t.Fatalf("第一次乐观入队后 QueueOpGen 应为 1，实际=%d", view.QueueOpGen)
	}
	tc.EnqueueToView(view, "keep-second", nil)
	if view.QueueOpGen != 2 {
		t.Fatalf("第二次乐观入队后 QueueOpGen 应推进为 2，实际=%d", view.QueueOpGen)
	}

	// 等待串行写队列依序执行完第一条（失败+回读空列表）与第二条（落盘成功），随后在主线程冲刷回调。
	a.RT.FlushDB()
	drainUI()

	if len(a.PendingToasts) != 1 || a.PendingToasts[0].Type != "error" {
		t.Fatalf("第一条写败应弹出 1 条错误 Toast，实际=%+v", a.PendingToasts)
	}
	wantPrefix := locales.AppQueueWriteFailedToast("")
	if !strings.Contains(a.PendingToasts[0].Title, "first_enqueue_io_error") && !strings.Contains(a.PendingToasts[0].Title, wantPrefix) {
		t.Fatalf("错误 Toast 文案未复用本地化队列写败提示: %+v", a.PendingToasts[0])
	}

	hasSecond := false
	for _, it := range view.Queue {
		if it.Text == "keep-second" {
			hasSecond = true
			break
		}
	}
	if !hasSecond {
		t.Fatalf("第一条旧世代（opGen=1）写败回调不得误吞/覆盖第二条（opGen=2）乐观入队消息，实际 view.Queue=%+v", view.Queue)
	}

	persisted, err := st.ListQueue(ctx, sum.ID)
	if err != nil || len(persisted) != 1 || persisted[0].Text != "keep-second" {
		t.Fatalf("SQLite 权威队列应持久化保留第二条消息，实际=%+v err=%v", persisted, err)
	}

	// 补验 RemoveQueueItemMemory 递增 QueueOpGen：已消费插话在先前在途写败回调到达时绝不复活回队列或总线。
	steeredItem, err := st.PushSteered(ctx, sum.ID, session.QueueItem{ID: "q-consumed-steer", Text: "already-consumed", Steered: true})
	if err != nil {
		t.Fatal(err)
	}
	view.Queue = []session.QueueItem{steeredItem}
	view.QueueOpGen++
	tc.EnqueueToView(view, "poison-first", nil)
	a.RT.FlushDB()
	genBeforeConsume := view.QueueOpGen
	sessionops.RemoveQueueItemMemory(view, steeredItem.ID)
	if view.QueueOpGen != genBeforeConsume+1 {
		t.Fatalf("RemoveQueueItemMemory 应递增 QueueOpGen，before=%d after=%d", genBeforeConsume, view.QueueOpGen)
	}
	drainUI()
	assertQueueHasNoID(t, "RemoveQueueItemMemory", view.Queue, steeredItem.ID)
	if got, _, ok := bus.PeekSteered(sum.ID); ok && got.ID == steeredItem.ID {
		t.Fatalf("已消费插话项不得被旧写败回调重新推回 DeliveryBus，实际=%+v", got)
	}
}

func TestQueueDequeueBumpsOpGenPreventsStaleRollbackResurrection(t *testing.T) {
	t.Run("sendMessageToViewWithDeliveryCore", func(t *testing.T) {
		ctx := context.Background()
		runner := newMockEngineRunner()
		startedCh := make(chan string, 2)
		releaseTurn := make(chan struct{})
		runner.onRun = func(runCtx context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			startedCh <- req.Text
			select {
			case <-releaseTurn:
			case <-runCtx.Done():
			}
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}

		tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
		sum, err := st.CreateWithOptions(ctx, session.CreateOptions{Model: engModel.Id, HarnessID: engModel.EngineMeta().HarnessID()})
		if err != nil {
			t.Fatal(err)
		}
		a.Sessions = []session.Summary{sum}
		qHead, err := st.Enqueue(ctx, sum.ID, session.QueueItem{ID: "q-head-send", Text: "head-must-not-resurrect"})
		if err != nil {
			t.Fatal(err)
		}
		view := &state.SessionView{Id: sum.ID, Queue: []session.QueueItem{qHead}}
		a.Views[sum.ID] = view

		// 仅令 sendMessageToViewWithDeliveryCore 内入队新消息写败，使它在 RemoveQueueItemDB 之前读到仍含 qHead 的快照。
		execQueueTriggerSQL(t, st.Path(), fmt.Sprintf(`
			CREATE TRIGGER fail_send_tail_insert
			BEFORE INSERT ON queue
			WHEN NEW.session_id = '%s' AND NEW.body LIKE '%%poison-tail%%'
			BEGIN
				SELECT RAISE(ABORT, 'send_tail_insert_err');
			END;
		`, sum.ID))

		tc.SendMessageToViewWithDelivery(view, false, "poison-tail", nil, nil, commands.DeliveryFollowUp, false)
		if view.QueueOpGen != 2 {
			t.Fatalf("sendMessageToViewWithDeliveryCore 应先入队(+1)再出队(+1)将 QueueOpGen 推至 2，实际=%d", view.QueueOpGen)
		}
		assertQueueHasNoID(t, "sendMessageToViewWithDeliveryCore 乐观阶段", view.Queue, qHead.ID)

		select {
		case gotText := <-startedCh:
			if gotText != qHead.Text {
				t.Fatalf("应启动原队首项 %q，实际=%q", qHead.Text, gotText)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("等待 sendMessageToViewWithDeliveryCore 启动队首项超时")
		}

		a.RT.FlushDB()
		drainUpdates(updates)

		if len(a.PendingToasts) == 0 || !strings.Contains(a.PendingToasts[len(a.PendingToasts)-1].Title, "send_tail_insert_err") {
			t.Fatalf("上方入队写败应弹出错误 Toast，实际=%+v", a.PendingToasts)
		}
		assertQueueHasNoID(t, "sendMessageToViewWithDeliveryCore 写败回流后", view.Queue, qHead.ID)

		if view.Cancel != nil {
			view.Cancel()
		}
		close(releaseTurn)
		waitCond(t, updates, "sendMessageToViewWithDeliveryCore 测试回合收敛", func() bool {
			return view.Cancel == nil
		})
	})

	t.Run("PumpIdleQueueHead", func(t *testing.T) {
		ctx := context.Background()
		runner := newMockEngineRunner()
		startedCh := make(chan string, 2)
		releaseTurn := make(chan struct{})
		runner.onRun = func(runCtx context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			startedCh <- req.Text
			select {
			case <-releaseTurn:
			case <-runCtx.Done():
			}
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}

		tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
		bus := a.RT.Agent.DeliveryBus()
		sum, err := st.CreateWithOptions(ctx, session.CreateOptions{Model: engModel.Id, HarnessID: engModel.EngineMeta().HarnessID()})
		if err != nil {
			t.Fatal(err)
		}
		a.Sessions = []session.Summary{sum}
		qHead, err := st.PushSteered(ctx, sum.ID, session.QueueItem{ID: "q-head-pump", Text: "pump-head-item", Steered: true})
		if err != nil {
			t.Fatal(err)
		}
		view := &state.SessionView{Id: sum.ID, Queue: []session.QueueItem{qHead}}
		a.Views[sum.ID] = view
		bus.PushSteered(sum.ID, qHead)

		// 同时拦截 INSERT 与 DELETE，验证前序写败回读与出队删库写败均不会复活已启动的 qHead。
		execQueueTriggerSQL(t, st.Path(), `
			CREATE TRIGGER fail_pump_insert
			BEFORE INSERT ON queue
			BEGIN
				SELECT RAISE(ABORT, 'prior_write_failed');
			END;
		`)
		execQueueTriggerSQL(t, st.Path(), `
			CREATE TRIGGER fail_pump_delete
			BEFORE DELETE ON queue
			BEGIN
				SELECT RAISE(ABORT, 'dequeue_delete_failed');
			END;
		`)

		// 先制造一笔在途写败（opGen=1），确保其在 DBWriter 中回读到含 qHead 的权威快照，但暂不冲刷 UI 回调。
		tc.EnqueueToView(view, "poison-before-pump", nil)
		a.RT.FlushDB()

		startedID, ok := tc.PumpIdleQueueHead(view)
		if !ok || startedID != qHead.ID {
			t.Fatalf("PumpIdleQueueHead 应启动队首项 %q，实际 ok=%v id=%q", qHead.ID, ok, startedID)
		}
		if view.QueueOpGen != 2 {
			t.Fatalf("PumpIdleQueueHead 弹出队首后应将 QueueOpGen 推进至 2，实际=%d", view.QueueOpGen)
		}

		select {
		case gotText := <-startedCh:
			if gotText != qHead.Text {
				t.Fatalf("PumpIdleQueueHead 应启动 %q，实际=%q", qHead.Text, gotText)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("等待 PumpIdleQueueHead 启动队首项超时")
		}

		a.RT.FlushDB()
		drainUpdates(updates)

		sawPriorErr, sawDeleteErr := false, false
		for _, toast := range a.PendingToasts {
			if strings.Contains(toast.Title, "prior_write_failed") {
				sawPriorErr = true
			}
			if strings.Contains(toast.Title, "dequeue_delete_failed") {
				sawDeleteErr = true
			}
		}
		if !sawPriorErr || !sawDeleteErr {
			t.Fatalf("前序写败与出队删库写败均应弹错提示，actual toasts=%+v", a.PendingToasts)
		}
		assertQueueHasNoID(t, "PumpIdleQueueHead 写败回流后", view.Queue, qHead.ID)
		if got, _, has := bus.PeekSteered(sum.ID); has && got.ID == qHead.ID {
			t.Fatalf("PumpIdleQueueHead 写败回流后不得将已启动项复活回 DeliveryBus，实际=%+v", got)
		}

		if view.Cancel != nil {
			view.Cancel()
		}
		close(releaseTurn)
		waitCond(t, updates, "PumpIdleQueueHead 测试回合收敛", func() bool {
			return view.Cancel == nil
		})
	})

	t.Run("dispatchSteeredBubbleToView", func(t *testing.T) {
		ctx := context.Background()
		tc, a, st := newTestTurnController(t)
		a.RT.Agent = agent.NewKernel(st, agent.NewRegistry())
		bus := a.RT.Agent.DeliveryBus()
		drainUI := bindManualUIDispatch(a)

		sum, err := st.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		steered, err := st.PushSteered(ctx, sum.ID, session.QueueItem{ID: "q-engine-steer", Text: "accepted-steer", Steered: true})
		if err != nil {
			t.Fatal(err)
		}
		view := &state.SessionView{Id: sum.ID, Queue: []session.QueueItem{steered}}
		a.Views[sum.ID] = view
		bus.PushSteered(sum.ID, steered)

		execQueueTriggerSQL(t, st.Path(), `
			CREATE TRIGGER fail_steer_bubble_delete
			BEFORE DELETE ON queue
			BEGIN
				SELECT RAISE(ABORT, 'steer_delete_failed');
			END;
		`)

		tc.dispatchSteeredBubbleToView(view, steered, 7)
		drainUI()
		if view.QueueOpGen != 1 {
			t.Fatalf("dispatchSteeredBubbleToView 应递增 QueueOpGen 至 1，实际=%d", view.QueueOpGen)
		}
		a.RT.FlushDB()
		drainUI()

		if len(a.PendingToasts) != 1 || a.PendingToasts[0].Type != "error" || !strings.Contains(a.PendingToasts[0].Title, "steer_delete_failed") {
			t.Fatalf("dispatchSteeredBubbleToView 删库写败应弹出错误 Toast，实际=%+v", a.PendingToasts)
		}
		assertQueueHasNoID(t, "dispatchSteeredBubbleToView 删库写败后", view.Queue, steered.ID)
		if got, _, ok := bus.PeekSteered(sum.ID); ok {
			t.Fatalf("dispatchSteeredBubbleToView 删库写败后不得复活 DeliveryBus 插话槽，实际残留=%+v", got)
		}
		if len(view.Messages) != 1 || !view.Messages[0].Mine || !view.Messages[0].Steered ||
			view.Messages[0].Text != steered.Text || view.Messages[0].Seq != 7 {
			t.Fatalf("dispatchSteeredBubbleToView 删库写败后已追加的用户插话气泡应保留，实际=%+v", view.Messages)
		}
	})
}

func TestQueueWriteFailureOrphanViewDoesNotPolluteActiveDeliveryBus(t *testing.T) {
	ctx := context.Background()
	tc, a, st := newTestTurnController(t)
	a.RT.Agent = agent.NewKernel(st, agent.NewRegistry())
	bus := a.RT.Agent.DeliveryBus()
	drainUI := bindManualUIDispatch(a)

	sum, err := st.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	execQueueTriggerSQL(t, st.Path(), `
		CREATE TRIGGER fail_orphan_insert
		BEFORE INSERT ON queue
		BEGIN
			SELECT RAISE(ABORT, 'disk_full_orphan');
		END;
	`)

	// oldView 未标记 Disposed，模拟已被新活跃视图替换但仍存在在途写败回调的孤儿视图。
	oldView := &state.SessionView{Id: sum.ID}
	a.Views[sum.ID] = oldView
	tc.EnqueueSteeredToView(oldView, "orphan-steer", nil)
	a.RT.FlushDB()

	newSteer := session.QueueItem{ID: "q-active-steer", Text: "active-steer-keep", Steered: true}
	newView := &state.SessionView{
		Id:    sum.ID,
		Queue: []session.QueueItem{newSteer},
	}
	a.Views[sum.ID] = newView
	bus.ClearSteered(sum.ID)
	bus.PushSteered(sum.ID, newSteer)

	drainUI()

	if len(a.PendingToasts) != 1 || a.PendingToasts[0].Type != "error" || !strings.Contains(a.PendingToasts[0].Title, "disk_full_orphan") {
		t.Fatalf("孤儿视图写败仍应弹出错误 Toast，实际=%+v", a.PendingToasts)
	}
	if len(newView.Queue) != 1 || newView.Queue[0].ID != newSteer.ID {
		t.Fatalf("孤儿视图回调不得影响新活跃视图队列，实际=%+v", newView.Queue)
	}
	got, _, ok := bus.PeekSteered(sum.ID)
	if !ok || got.ID != newSteer.ID || got.Text != newSteer.Text {
		t.Fatalf("孤儿视图旧写败回调不得清空或污染新活跃视图的 DeliveryBus，实际 ok=%v item=%+v", ok, got)
	}
	if len(oldView.Queue) != 1 || oldView.Queue[0].Text != "orphan-steer" {
		t.Fatalf("孤儿视图被守卫拦截后不应回写覆盖其旧队列切片，实际=%+v", oldView.Queue)
	}
}

func TestQueueWriteFailureResyncConvergence(t *testing.T) {
	t.Run("consecutive_A_fail_then_B_win_resyncs_to_B_only", func(t *testing.T) {
		ctx := context.Background()
		tc, a, st := newTestTurnController(t)
		a.RT.Agent = agent.NewKernel(st, agent.NewRegistry())
		bus := a.RT.Agent.DeliveryBus()
		drainUI := bindManualUIDispatch(a)

		sum, err := st.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		execQueueTriggerSQL(t, st.Path(), fmt.Sprintf(`
			CREATE TRIGGER fail_only_a_insert
			BEFORE INSERT ON queue
			WHEN NEW.session_id = '%s' AND NEW.body LIKE '%%poison-a%%'
			BEGIN
				SELECT RAISE(ABORT, 'poison_a_io_err');
			END;
		`, sum.ID))

		view := &state.SessionView{Id: sum.ID}
		a.Views[sum.ID] = view

		// A（插话）与 B（普通）连续入队时 QueueNeedsResync 均为 false（!resyncHint），
		// DBWriter 按 FIFO 先 A 败后 B 胜。
		tc.EnqueueSteeredToView(view, "poison-a", nil)
		tc.EnqueueToView(view, "keep-b", nil)
		if len(view.Queue) != 2 || view.QueueOpGen != 2 || view.QueueNeedsResync {
			t.Fatalf("连续入队乐观阶段异常：len=%d opGen=%d needsResync=%v", len(view.Queue), view.QueueOpGen, view.QueueNeedsResync)
		}

		// 第一轮冲刷：A 写败因 opGen=1!=2 置 QueueNeedsResync=true；
		// B 写胜（!resyncHint）看到 QueueNeedsResync==true && QueueOpGen==2 立即触发 submitQueueResync。
		a.RT.FlushDB()
		drainUI()
		if len(a.PendingToasts) != 1 || !strings.Contains(a.PendingToasts[0].Title, "poison_a_io_err") {
			t.Fatalf("A 写败应弹出错误 Toast，实际=%+v", a.PendingToasts)
		}

		// 第二轮冲刷：只读 ListQueue 对账任务回流主线程，精确剔除幽灵 A 并同步清理 DeliveryBus 与 QueueNeedsResync。
		a.RT.FlushDB()
		drainUI()

		if len(view.Queue) != 1 || view.Queue[0].Text != "keep-b" || view.Queue[0].Steered {
			t.Fatalf("A 写败 B 写胜收敛后 view.Queue 必须仅含 B，实际=%+v", view.Queue)
		}
		if view.QueueNeedsResync {
			t.Fatal("收敛完成后 view.QueueNeedsResync 必须清零为 false")
		}
		if got, _, ok := bus.PeekSteered(sum.ID); ok {
			t.Fatalf("写败幽灵插话 A 经对账收敛后不得残留于 DeliveryBus，实际=%+v", got)
		}
		persisted, err := st.ListQueue(ctx, sum.ID)
		if err != nil || len(persisted) != 1 || persisted[0].ID != view.Queue[0].ID || persisted[0].Text != "keep-b" {
			t.Fatalf("内存 view.Queue 与 SQLite 权威快照不一致：mem=%+v db=%+v err=%v", view.Queue, persisted, err)
		}
	})

	t.Run("prior_needs_resync_piggybacks_on_next_write_single_roundtrip", func(t *testing.T) {
		ctx := context.Background()
		tc, a, st := newTestTurnController(t)
		a.RT.Agent = agent.NewKernel(st, agent.NewRegistry())
		bus := a.RT.Agent.DeliveryBus()
		drainUI := bindManualUIDispatch(a)

		sum, err := st.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		execQueueTriggerSQL(t, st.Path(), fmt.Sprintf(`
			CREATE TRIGGER fail_prior_a_insert
			BEFORE INSERT ON queue
			WHEN NEW.session_id = '%s' AND NEW.body LIKE '%%poison-prior-a%%'
			BEGIN
				SELECT RAISE(ABORT, 'prior_a_io_err');
			END;
		`, sum.ID))

		view := &state.SessionView{Id: sum.ID}
		a.Views[sum.ID] = view

		// 先制造一笔因 QueueOpGen 推进未能即时覆写的写败，使主线程明确进入 QueueNeedsResync=true 状态，
		// 同时内存队列与 DeliveryBus 均残留未落盘的幽灵 A。
		tc.EnqueueSteeredToView(view, "poison-prior-a", nil)
		view.QueueOpGen++
		a.RT.FlushDB()
		drainUI()
		if !view.QueueNeedsResync {
			t.Fatal("前序写败因 QueueOpGen 不匹配未能即时回滚时，必须置 view.QueueNeedsResync=true")
		}
		if len(view.Queue) != 1 || view.Queue[0].Text != "poison-prior-a" {
			t.Fatalf("前序写败未能回滚时应暂保留现状等待后续写入收敛，实际=%+v", view.Queue)
		}

		// 在 QueueNeedsResync==true 时再写入 B：主线程采样 resyncHint=true，DBWriter 同任务顺带回读 ListQueue，
		// 单次 FlushDB + drainUI 即可直接收敛（无需二次只读往返）。
		tc.EnqueueToView(view, "keep-b", nil)
		a.RT.FlushDB()
		drainUI()

		if len(view.Queue) != 1 || view.Queue[0].Text != "keep-b" || view.Queue[0].Steered {
			t.Fatalf("前序已置 QueueNeedsResync 后再写入 B，单轮收敛后 view.Queue 必须仅含 B，实际=%+v", view.Queue)
		}
		if view.QueueNeedsResync {
			t.Fatal("顺带回读应用权威快照后 view.QueueNeedsResync 必须清零为 false")
		}
		if got, _, ok := bus.PeekSteered(sum.ID); ok {
			t.Fatalf("顺带回读应用权威快照后 DeliveryBus 不得残留幽灵插话 A，实际=%+v", got)
		}
		persisted, err := st.ListQueue(ctx, sum.ID)
		if err != nil || len(persisted) != 1 || persisted[0].ID != view.Queue[0].ID || persisted[0].Text != "keep-b" {
			t.Fatalf("内存 view.Queue 与 SQLite 权威快照不一致：mem=%+v db=%+v err=%v", view.Queue, persisted, err)
		}
	})

	t.Run("remove_move_promote_and_newer_opgen_convergence", func(t *testing.T) {
		ctx := context.Background()
		tc, a, st := newTestTurnController(t)
		a.RT.Agent = agent.NewKernel(st, agent.NewRegistry())
		bus := a.RT.Agent.DeliveryBus()
		drainUI := bindManualUIDispatch(a)

		sum, err := st.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		q1, err := st.Enqueue(ctx, sum.ID, session.QueueItem{ID: "q-1", Text: "item-1"})
		if err != nil {
			t.Fatal(err)
		}
		q2, err := st.Enqueue(ctx, sum.ID, session.QueueItem{ID: "q-2", Text: "item-2"})
		if err != nil {
			t.Fatal(err)
		}
		q3, err := st.Enqueue(ctx, sum.ID, session.QueueItem{ID: "q-3", Text: "item-3"})
		if err != nil {
			t.Fatal(err)
		}

		// 1. MoveQueueItem 在 QueueNeedsResync=true 时顺带回读并剔除内存幽灵项。
		ghost := session.QueueItem{ID: "q-ghost", Text: "ghost-never-persisted"}
		view := &state.SessionView{
			Id:               sum.ID,
			Queue:            []session.QueueItem{q1, q2, q3, ghost},
			QueueNeedsResync: true,
			Cancel:           func() {},
		}
		a.Views[sum.ID] = view

		tc.MoveQueueItem(view, q2.ID, -1)
		a.RT.FlushDB()
		drainUI()
		if view.QueueNeedsResync || len(view.Queue) != 3 || view.Queue[0].ID != q2.ID || view.Queue[1].ID != q1.ID || view.Queue[2].ID != q3.ID {
			t.Fatalf("MoveQueueItem 写胜后应对账收敛并剔除幽灵项，needsResync=%v queue=%+v", view.QueueNeedsResync, view.Queue)
		}

		// 2. PromoteQueueItemToSteer 在 QueueNeedsResync=true 且后续又有新操作（opGen 推进）时，
		// 旧 opGen 回调不得提前清零 QueueNeedsResync，须待最新操作 RemoveQueueItem 收敛。
		view.Queue = append(view.Queue, ghost)
		view.QueueNeedsResync = true
		tc.PromoteQueueItemToSteer(view, q3.ID)
		tc.RemoveQueueItem(view, q1.ID)
		a.RT.FlushDB()
		drainUI()

		if view.QueueNeedsResync {
			t.Fatal("最新操作 RemoveQueueItem 写胜收敛后 QueueNeedsResync 应清零为 false")
		}
		if len(view.Queue) != 2 || view.Queue[0].ID != q3.ID || !view.Queue[0].Steered || view.Queue[1].ID != q2.ID {
			t.Fatalf("Promote + Remove 连续写胜收敛后队列顺序或状态异常，实际=%+v", view.Queue)
		}
		gotSteer, _, ok := bus.PeekSteered(sum.ID)
		if !ok || gotSteer.ID != q3.ID {
			t.Fatalf("收敛后 DeliveryBus 应保留已提升的 q3 插话，实际 ok=%v item=%+v", ok, gotSteer)
		}
	})
}
