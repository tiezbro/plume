// state_convergence_test.go 覆盖 U07（草稿转正冲突/幂等/切窗/拒收）与 U11（队列视图换代/落库失败/并发转交/目标拒收）。
package turnctl

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/state"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/commands"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

func TestU07DraftAdoptConflictIdempotenceAndSendRejection(t *testing.T) {
	ctx := context.Background()

	t.Run("duplicate_adopt_same_pointer_is_idempotent_without_double_persist_or_panel", func(t *testing.T) {
		tc, a, st := newTestTurnController(t)
		sum, err := st.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		panelAdopts := 0
		openedCount := 0
		tc.AdoptDraftPanel = func(string) { panelAdopts++ }
		tc.OnSessionOpened = func(string) { openedCount++ }

		view := &state.SessionView{
			Queue: []session.QueueItem{
				{ID: "q-s1", Text: "steer-item", Steered: true},
				{ID: "q-n1", Text: "normal-item"},
			},
		}
		a.Draft = view

		if !tc.AdoptDraft(view, sum) {
			t.Fatal("首次 AdoptDraft 应成功")
		}
		if !tc.AdoptDraft(view, sum) {
			t.Fatal("同一活指针重复 AdoptDraft 应幂等返回 true")
		}
		a.RT.FlushDB()

		if panelAdopts != 1 || openedCount != 1 || len(a.Sessions) != 1 {
			t.Fatalf("重复转正不得二次过继面板、开窗或重复插行: panels=%d opened=%d sessions=%d",
				panelAdopts, openedCount, len(a.Sessions))
		}
		persisted, err := st.ListQueue(ctx, sum.ID)
		if err != nil || len(persisted) != 2 {
			t.Fatalf("待发与插话队列只能持久化一次，got=%+v err=%v", persisted, err)
		}
	})

	t.Run("id_conflict_protects_owned_live_view_and_recycles_unowned_orphan", func(t *testing.T) {
		tc, a, st := newTestTurnController(t)
		ownedSum, err := st.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		otherLive := &state.SessionView{Id: ownedSum.ID}
		a.AttachSessionView(ownedSum.ID, otherLive)
		draftView := &state.SessionView{}
		a.Draft = draftView

		// 1. 目标 ID 已归属另一活视图：拒绝且不改任一视图，且绝不误删对方的数据库记录。
		if tc.AdoptDraft(draftView, ownedSum) {
			t.Fatal("同 ID 异指针冲突必须拒绝转正")
		}
		waitTurnsExited(t, a.RT)
		if a.Views[ownedSum.ID] != otherLive || otherLive.Disposed || draftView.Id != "" {
			t.Fatalf("冲突拒绝不得修改原有活视图或待转正视图: same=%v disposed=%v draftID=%q",
				a.Views[ownedSum.ID] == otherLive, otherLive.Disposed, draftView.Id)
		}
		if _, err := st.Get(ctx, ownedSum.ID); err != nil {
			t.Fatalf("冲突拒绝严禁删除已归属其他活视图的持久会话: %v", err)
		}

		// 2. 视图已绑定其他 ID，而 summary.ID 是未归属任何活视图的孤儿库记录：拒绝且回收孤儿库记录。
		orphanSum, err := st.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		boundView := &state.SessionView{Id: "already-bound"}
		if tc.AdoptDraft(boundView, orphanSum) {
			t.Fatal("已绑定其他 ID 的视图必须拒绝转正到新 ID")
		}
		waitTurnsExited(t, a.RT)
		if boundView.Id != "already-bound" || a.Views[orphanSum.ID] != nil {
			t.Fatalf("冲突拒绝不得改动原视图或污染 Views: id=%q inMap=%v", boundView.Id, a.Views[orphanSum.ID] != nil)
		}
		if _, err := st.Get(ctx, orphanSum.ID); err == nil {
			t.Fatal("未归属任何活视图的新建孤儿记录应被回收删除")
		}
	})

	t.Run("adopt_after_switching_window_preserves_current_id_and_history_slot", func(t *testing.T) {
		tc, a, st := newTestTurnController(t)
		sum, err := st.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		draftView := &state.SessionView{}
		a.Draft = draftView
		a.History = []string{"", "s-other"}
		a.HistoryIdx = 1
		a.CommitActiveSession("s-other")
		a.ActivePane().SessionID = "s-other"

		panelAdopts := 0
		tc.AdoptDraftPanel = func(id string) {
			if id == sum.ID {
				panelAdopts++
			}
		}
		if !tc.AdoptDraft(draftView, sum) {
			t.Fatal("切窗后原草稿仍应完成转正")
		}
		if a.CurrentID != "s-other" || a.History[1] != "s-other" || a.History[0] != "" {
			t.Fatalf("已切走后转正不得覆盖当前会话或历史槽: cur=%q history=%v", a.CurrentID, a.History)
		}
		if a.Views[sum.ID] != draftView || a.Draft != nil || panelAdopts != 1 {
			t.Fatalf("切窗后转正应登记视图并过继草稿面板: inMap=%v draftNil=%v panels=%d",
				a.Views[sum.ID] == draftView, a.Draft == nil, panelAdopts)
		}
	})

	t.Run("orphan_delete_failure_reports_error_and_reloads", func(t *testing.T) {
		tc, _, a, st, updates, engModel := newEngineTestHarness(t, newMockEngineRunner())
		tc.draftAdoptTimeout = 30 * time.Millisecond

		view := &state.SessionView{}
		a.Draft = view
		a.CurrentID = ""
		if !tc.StartTurn(view, "孤儿删除失败回归", nil, false, engModel) {
			t.Fatal("StartTurn 应启动")
		}
		staleAdoptCB := waitQueuedCallback(t, updates, "草稿转正回调")
		execQueueTriggerSQL(t, st.Path(), `
			CREATE TRIGGER fail_orphan_session_delete
			BEFORE DELETE ON sessions
			BEGIN
				SELECT RAISE(ABORT, 'disk_err_orphan_delete');
			END;
		`)
		defer execQueueTriggerSQL(t, st.Path(), `DROP TRIGGER IF EXISTS fail_orphan_session_delete;`)

		waitTurnsExited(t, a.RT)
		staleAdoptCB()
		drainUpdates(updates)
		a.RT.FlushDB()
		drainUpdates(updates)

		if !strings.Contains(a.ErrorText, "disk_err_orphan_delete") || len(a.PendingToasts) == 0 {
			t.Fatalf("孤儿删库失败应上报错误并触发对账: errText=%q toasts=%+v", a.ErrorText, a.PendingToasts)
		}
		if len(a.Sessions) != 1 {
			t.Fatalf("删库失败触发重读后应真实反映磁盘现存会话，got=%d", len(a.Sessions))
		}
	})

	t.Run("send_to_session_rejection_cleans_only_temp_view_and_keeps_existing_view_and_draft", func(t *testing.T) {
		tc, _, a, st, _, engModel := newEngineTestHarness(t, newMockEngineRunner())
		a.AgentRuntime.Workflow.FileChanges = a.RT.Data.FileChanges

		sTemp, err := st.CreateWithOptions(ctx, session.CreateOptions{Model: engModel.Id, HarnessID: engModel.EngineMeta().HarnessID()})
		if err != nil {
			t.Fatal(err)
		}
		sExist, err := st.CreateWithOptions(ctx, session.CreateOptions{Model: engModel.Id, HarnessID: engModel.EngineMeta().HarnessID()})
		if err != nil {
			t.Fatal(err)
		}
		a.InsertSessionSummary(sTemp, 0)
		a.InsertSessionSummary(sExist, 1)
		a.SaveSessionDraft(sTemp.ID, state.SessionDraft{Text: "保留输入草稿"})

		// 1. 临时新建视图在 send 阶段被撤销锁拒绝（绕过入口前锁检查以验证 SendToSession 自身回滚，通过把模型清空或直接测试拒绝路径）。
		existingView, _ := a.EnsureSessionView(sExist.ID)
		releaseUndo, err := a.RT.Data.FileChanges.Lock.BeginUndoFor(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tc.SendToSession(sTemp.ID, "会被拒绝", commands.DeliveryDefault); err == nil {
			t.Fatal("撤销锁期间 SendToSession 应拒绝")
		}
		if _, err := tc.SendToSession(sExist.ID, "会被拒绝", commands.DeliveryDefault); err == nil {
			t.Fatal("撤销锁期间已有视图 SendToSession 应拒绝")
		}
		releaseUndo()
		if a.Views[sTemp.ID] != nil {
			t.Fatal("未加载目标拒收不得残留临时视图")
		}
		if a.Views[sExist.ID] != existingView || existingView.Disposed {
			t.Fatal("已有活视图拒收必须保持原视图完好")
		}
		if draft := a.SnapshotSessionDraft(sTemp.ID); draft.Text != "保留输入草稿" {
			t.Fatalf("拒收后原输入草稿必须保留，got=%q", draft.Text)
		}

		// 2. 目标已绑定缺失模型（ResolveSessionModel 返回错误）：SendToSession 通过前置 ModelForSession 守卫或 EnsureSessionView 后拒收清理临时实例。
		sBadModel, err := st.CreateWithOptions(ctx, session.CreateOptions{Model: engModel.Id, HarnessID: "missing-harness"})
		if err != nil {
			t.Fatal(err)
		}
		a.InsertSessionSummary(sBadModel, 0)
		if _, err := tc.SendToSession(sBadModel.ID, "缺失引擎", commands.DeliveryDefault); err == nil {
			t.Fatal("缺失绑定引擎应拒收")
		}
		if a.Views[sBadModel.ID] != nil {
			t.Fatal("缺失引擎拒收不得残留临时视图")
		}
	})
}

func TestU11QueueViewSwapPersistFailTransferAndTargetReject(t *testing.T) {
	ctx := context.Background()

	t.Run("disposed_view_blocks_background_batch_and_restores_notices", func(t *testing.T) {
		tc, _, a, st, _, engModel := newEngineTestHarness(t, newMockEngineRunner())
		a.AgentRuntime.Workflow.FileChanges = a.RT.Data.FileChanges
		sum, err := st.CreateWithOptions(ctx, session.CreateOptions{Model: engModel.Id, HarnessID: engModel.EngineMeta().HarnessID()})
		if err != nil {
			t.Fatal(err)
		}
		a.InsertSessionSummary(sum, 0)
		v, _ := a.EnsureSessionView(sum.ID)

		// 1. 已释放视图必须被 DeliverBackgroundBatchToView 直接拒绝并返回 false。
		v.Disposed = true
		if ok := tc.DeliverBackgroundBatchToView(v, "bg-payload", nil); ok {
			t.Fatal("已释放视图必须拒绝 DeliverBackgroundBatchToView 并返回 false")
		}
		v.Disposed = false

		// 2. 撤销锁导致 DeliverBackgroundBatchToView 返回 false 时，OnBackgroundNoticesReady 必须归还通知不丢失。
		bus := a.RT.Agent.DeliveryBus()
		bus.PushBackgroundNotice(delivery.SystemNotice{
			SessionID: sum.ID,
			SourceID:  "job-u11",
			Kind:      "job",
			Payload:   "background job done",
			At:        time.Now(),
		})
		releaseUndo, err := a.RT.Data.FileChanges.Lock.BeginUndoFor(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		tc.OnBackgroundNoticesReady(sum.ID)
		releaseUndo()
		if got := bus.PendingBackgroundNoticeCount(sum.ID); got != 1 {
			t.Fatalf("后台批次拒启时必须归还 DeliveryBus 通知，got=%d", got)
		}
	})

	t.Run("queue_write_failure_on_replaced_view_does_not_overwrite_new_view", func(t *testing.T) {
		tc, a, st := newTestTurnController(t)
		drainUI := bindManualUIDispatch(a)
		sum, err := st.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		v1, _ := a.EnsureSessionView(sum.ID)
		execQueueTriggerSQL(t, st.Path(), `
			CREATE TRIGGER fail_u11_insert
			BEFORE INSERT ON queue
			BEGIN
				SELECT RAISE(ABORT, 'disk_full_u11');
			END;
		`)
		defer execQueueTriggerSQL(t, st.Path(), `DROP TRIGGER IF EXISTS fail_u11_insert;`)

		tc.EnqueueToView(v1, "will-fail-on-v1", nil)
		a.RT.FlushDB()

		// 写败回包抵达主线程前视图已被替换为 v2。
		a.DetachSessionView(sum.ID, v1)
		v2, _ := a.EnsureSessionView(sum.ID)
		v2.Queue = []session.QueueItem{{ID: "q-v2-live", Text: "新视图现存队列"}}
		v2Gen := v2.QueueOpGen

		drainUI()
		if len(v2.Queue) != 1 || v2.Queue[0].ID != "q-v2-live" || v2.QueueOpGen != v2Gen {
			t.Fatalf("旧视图迟到写败回滚不得覆盖替换后的新视图队列: queue=%+v gen=%d->%d", v2.Queue, v2Gen, v2.QueueOpGen)
		}
	})

	t.Run("transfer_target_reject_detaches_temp_view_preserves_attachments_and_opgen", func(t *testing.T) {
		runner := newMockEngineRunner()
		var runs atomic.Int32
		var mu sync.Mutex
		var seenTexts []string
		runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			runs.Add(1)
			mu.Lock()
			seenTexts = append(seenTexts, req.Text)
			mu.Unlock()
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}
		tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
		a.AgentRuntime.Workflow.FileChanges = a.RT.Data.FileChanges

		parentSum, err := st.CreateWithOptions(ctx, session.CreateOptions{Model: engModel.Id, HarnessID: engModel.EngineMeta().HarnessID()})
		if err != nil {
			t.Fatal(err)
		}
		childSum, err := st.CreateWithOptions(ctx, session.CreateOptions{
			ParentID: parentSum.ID, Owner: "plume.side-chat",
			Model: engModel.Id, HarnessID: engModel.EngineMeta().HarnessID(),
		})
		if err != nil {
			t.Fatal(err)
		}
		imgPath := filepath.Join(t.TempDir(), "u11.png")
		refPath := filepath.Join(t.TempDir(), "u11.go")
		qItem, err := st.Enqueue(ctx, parentSum.ID, session.QueueItem{
			ID:          "q-u11-att",
			Text:        "带附件转交",
			Attachments: []llm.Content{{Type: "image", MediaType: "image/png", Path: imgPath, Name: "u11.png"}},
			FileRefs:    []llm.FileAttachment{{Name: "u11.go", Path: refPath, Kind: "file", MediaType: "text/plain"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		a.InsertSessionSummary(parentSum, 0)
		a.InsertSessionSummary(childSum, 1)
		parentView, _ := a.EnsureSessionView(parentSum.ID)
		parentView.Queue = []session.QueueItem{qItem}

		runTransfer := func() error {
			ch := make(chan error, 1)
			go func() { ch <- tc.TransferCollabQueueItem(ctx, parentSum.ID, childSum.ID, qItem.ID) }()
			deadline := time.After(5 * time.Second)
			for {
				select {
				case fn := <-updates:
					fn()
				case err := <-ch:
					return err
				case <-deadline:
					t.Fatal("等待转交超时")
				}
			}
		}

		// 1. 目标视图未加载且撤销锁阻断发轮：拒收必须摘除临时子视图，保留父队列附件、FileRefs 与 QueueOpGen。
		genBefore := parentView.QueueOpGen
		releaseUndo, err := a.RT.Data.FileChanges.Lock.BeginUndoFor(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err := runTransfer(); err == nil || errors.Is(err, ErrTransferSourceCleanupFailed) {
			t.Fatalf("目标拒收应返回未受理错误，got=%v", err)
		}
		releaseUndo()
		if a.Views[childSum.ID] != nil {
			t.Fatal("目标拒收必须摘除本次临时新建的子视图")
		}
		if parentView.QueueOpGen != genBefore || len(parentView.Queue) != 1 ||
			len(parentView.Queue[0].Attachments) != 1 || len(parentView.Queue[0].FileRefs) != 1 {
			t.Fatalf("目标拒收不得改动父队列、附件、引用或 QueueOpGen: gen=%d->%d queue=%+v",
				genBefore, parentView.QueueOpGen, parentView.Queue)
		}
		if diskQ, err := st.ListQueue(ctx, parentSum.ID); err != nil || len(diskQ) != 1 || diskQ[0].ID != qItem.ID {
			t.Fatalf("目标拒收不得删除底层 SQLite 队列项: disk=%+v err=%v", diskQ, err)
		}

		// 2. 目标视图处于 Disposed 状态：拒绝转交且不投递。
		a.Views[childSum.ID] = &state.SessionView{Id: childSum.ID, Disposed: true}
		if err := runTransfer(); err == nil || runs.Load() != 0 {
			t.Fatalf("已释放目标视图应拒绝转交: err=%v runs=%d", err, runs.Load())
		}
		delete(a.Views, childSum.ID)

		// 3. 恢复后正常转交一次，验证不重复投递、QueueOpGen 推进且底层队列清空。
		if err := runTransfer(); err != nil {
			t.Fatalf("恢复后转交应成功: %v", err)
		}
		waitCond(t, updates, "等待子会话完成转发轮次", func() bool {
			cv := a.Views[childSum.ID]
			return runs.Load() == 1 && cv != nil && cv.Cancel == nil
		})
		if parentView.QueueOpGen <= genBefore || len(parentView.Queue) != 0 {
			t.Fatalf("转交成功后父队列应移除并推进 QueueOpGen: gen=%d->%d queue=%+v",
				genBefore, parentView.QueueOpGen, parentView.Queue)
		}
		if diskQ, err := st.ListQueue(ctx, parentSum.ID); err != nil || len(diskQ) != 0 {
			t.Fatalf("转交成功后底层队列应为空: disk=%+v err=%v", diskQ, err)
		}
		if runs.Load() != 1 || len(seenTexts) != 1 {
			t.Fatalf("转交消息只能投递一次: runs=%d texts=%v", runs.Load(), seenTexts)
		}
	})
}

func TestBusyQueueRejectsWhenWriterClosed(t *testing.T) {
	ctx := context.Background()
	tc, _, a, store, _, model := newEngineTestHarness(t, newMockEngineRunner())
	sum, err := store.CreateWithOptions(ctx, session.CreateOptions{Model: model.Id, HarnessID: model.EngineMeta().HarnessID()})
	if err != nil {
		t.Fatal(err)
	}
	a.InsertSessionSummary(sum, 0)
	v, _ := a.EnsureSessionView(sum.ID)
	causes := a.RT.Collab.Causes()
	causes.SetCause(sum.ID, delivery.TurnCause{By: delivery.CauseHuman})
	a.AgentRuntime.Workflow.FileChanges = a.RT.Data.FileChanges
	release, err := a.RT.Data.FileChanges.Lock.BeginUndoFor(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	refused := tc.DeliverBackgroundBatchToView(v, "blocked", nil)
	release()
	if cause, ok := causes.Current(sum.ID); refused || !ok || !cause.IsHuman() {
		t.Fatal("文件撤销期间的拒启改变了当前轮次来源")
	}
	v.Cancel = func() {}
	before := v.QueueOpGen
	a.RT.Data.DBWriter.Close()
	accepted := tc.DeliverBackgroundBatchToView(v, "background", &session.RecordDeliveryMeta{Kind: "steward"})
	if tc.EnqueueSteeredToView(v, "steer", nil) {
		t.Fatal("写队列关闭仍受理了插话")
	}
	if _, _, ok := a.RT.Agent.DeliveryBus().PeekSteered(sum.ID); ok {
		t.Fatal("拒收的插话进入投递总线")
	}
	if cause, ok := causes.Current(sum.ID); !ok || !cause.IsHuman() {
		t.Fatal("拒收的后台消息改变了当前轮次来源")
	}
	rows, err := store.ListQueue(ctx, sum.ID)
	if err != nil {
		t.Fatal(err)
	}
	if accepted || len(v.Queue) != 0 || len(rows) != 0 || v.QueueOpGen != before {
		t.Fatalf("拒收后队列状态异常：accepted=%v ui=%d db=%d gen=%d->%d", accepted, len(v.Queue), len(rows), before, v.QueueOpGen)
	}
}

func TestDraftQueueWriterRejectedKeepsDraft(t *testing.T) {
	tc, _, a, store, _, _ := newEngineTestHarness(t, newMockEngineRunner())
	ctx := context.Background()
	sum, err := store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	view := &state.SessionView{Queue: []session.QueueItem{{ID: "first", Steered: true, Text: "先插话"}, {ID: "last", Text: "下一条"}}}
	a.Draft = view
	a.Composer.DraftModelID = "draft/model"
	a.AgentRuntime.Workflow.PlanDraftMode = true
	adoptedPanels := 0
	tc.AdoptDraftPanel = func(string) { adoptedPanels++ }
	a.RT.Data.DBWriter.Close()
	adopted := tc.adoptDraft(view, sum, true)
	waitTurnsExited(t, a.RT)
	_, _, steered := a.RT.Agent.DeliveryBus().PeekSteered(sum.ID)
	_, exists := a.FindSession(sum.ID)
	if adopted || exists || a.Views[sum.ID] != nil || steered || adoptedPanels != 0 || a.CurrentID != "" || a.History[0] != "" {
		t.Fatalf("写队列拒收时发布了正式会话：adopted=%v exists=%v steered=%v panels=%d", adopted, exists, steered, adoptedPanels)
	}
	if a.Draft != view || view.Id != "" || view.Disposed || len(view.Queue) != 2 || !view.Queue[0].Steered || view.Queue[1].ID != "last" || a.Composer.DraftModelID != "draft/model" || !a.AgentRuntime.Workflow.PlanDraftMode || a.AgentRuntime.Workflow.PlanModeBySess[sum.ID] {
		t.Fatal("拒收后应保留原草稿、队列、模型和计划模式")
	}
	if _, err := store.Get(ctx, sum.ID); !errors.Is(err, session.ErrSessionNotFound) {
		t.Fatalf("临时会话未回收：%v", err)
	}
}

func TestQueueEditWriterRejectedPreservesOrderAndDelivery(t *testing.T) {
	tc, _, a, store, _, model := newEngineTestHarness(t, newMockEngineRunner())
	ctx := context.Background()
	sum, err := store.CreateWithOptions(ctx, session.CreateOptions{Model: model.Id, HarnessID: model.EngineMeta().HarnessID()})
	if err != nil {
		t.Fatal(err)
	}
	a.InsertSessionSummary(sum, 0)
	v, _ := a.EnsureSessionView(sum.ID)
	tc.EnqueueToView(v, "first", nil)
	tc.EnqueueToView(v, "last", nil)
	tc.EnqueueSteeredToView(v, "steer", nil)
	a.RT.Data.DBWriter.Close()
	originalGen := v.QueueOpGen
	steerID, firstID, lastID := v.Queue[0].ID, v.Queue[1].ID, v.Queue[2].ID
	v.Cancel = func() { t.Error("拒收时不应中断当前轮") }
	defer func() { v.Cancel = nil }()
	check := func(action string) {
		t.Helper()
		item, _, ok := a.RT.Agent.DeliveryBus().PeekSteered(sum.ID)
		if !ok || item.ID != steerID || len(v.Queue) != 3 || v.Queue[0].ID != steerID || !v.Queue[0].Steered || v.Queue[1].ID != firstID || v.Queue[1].Steered || v.Queue[2].ID != lastID || v.Queue[2].Steered || v.QueueOpGen != originalGen || v.PendingSendNow != nil {
			t.Fatalf("%s 拒收改变了队列：gen=%d count=%d steered=%v", action, v.QueueOpGen, len(v.Queue), ok)
		}
	}
	tc.MoveQueueItem(v, lastID, -1)
	check("移动")
	tc.PromoteQueueItemToSteer(v, firstID)
	check("提升")
	tc.UnsteerSessionQueue(v, true)
	check("降级")
	if _, ok := tc.TakeQueueItem(v, steerID); ok {
		t.Fatal("拒收后仍弹出了队列项")
	}
	check("取出")
	tc.SendQueueItemNow(v, firstID)
	check("立即发送")
	v.Cancel = nil
	if _, started := tc.PumpIdleQueueHead(v); started {
		t.Fatal("拒收出队写入时仍启动了队首")
	}
	check("空闲续发")
	tc.SendQueueItemNow(v, firstID)
	if v.Cancel != nil {
		t.Fatal("拒收出队写入时仍启动了手动发送")
	}
	check("空闲立即发送")
}

func TestFirstTurnDraftQueueRejectionAfterListReload(t *testing.T) {
	runner := newMockEngineRunner()
	var runs atomic.Int32
	runner.onRun = func(context.Context, string, pluginapi.EngineTurnRequest, func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		runs.Add(1)
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}
	tc, _, a, store, updates, model := newEngineTestHarness(t, runner)
	view := a.CreateDraftView()
	if !tc.StartTurn(view, "首轮", nil, false, model) {
		t.Fatal("未能启动草稿")
	}
	adopt := waitQueuedCallback(t, updates, "首轮接管")
	// 模拟重读在接管前已经发布了新建的行。
	rows, err := store.List(context.Background())
	if err != nil || len(rows) != 1 {
		t.Fatalf("建库结果异常：%v", err)
	}
	a.ReplaceSessionList(rows)
	tc.EnqueueSteeredToView(view, "待发", nil)
	a.RT.Data.DBWriter.Close()
	adopt()
	waitTurnsExited(t, a.RT)
	drainUpdates(updates)
	if runs.Load() != 0 || view.Cancel != nil || !view.Messages[1].Stopped || a.Draft != view || view.Id != "" || len(view.Queue) != 1 || view.Queue[0].Text != "待发" {
		t.Fatal("接管拒收后必须停止首轮并保留未发草稿")
	}
	if _, ok := a.FindSession(rows[0].ID); ok {
		t.Fatal("删除补偿成功后仍显示重读发布的孤儿会话")
	}
	if _, err := store.Get(context.Background(), rows[0].ID); !errors.Is(err, session.ErrSessionNotFound) {
		t.Fatalf("数据库残留孤儿会话：%v", err)
	}
}
