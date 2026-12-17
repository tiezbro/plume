// scheduled_status_test.go 覆盖 InspectScheduledSessions 与 ScheduledSessionLiveStateOnUI 的全部边界：
// 父会话空闲但子会话忙碌、父/子会话待审批、归档与删除、超 200 分页、同会话多项引用、后台命令过滤及存储读取失败。
package sessionctl

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/core/workspace/scratch"
	"plume/internal/plugin/runtime/capext"
)

type stubPendingWaiters struct {
	mu     sync.Mutex
	counts map[string]int
	calls  map[string]int
}

func (w *stubPendingWaiters) PendingSummary(sessionID string) (int, string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.calls == nil {
		w.calls = make(map[string]int)
	}
	w.calls[sessionID]++
	return w.counts[sessionID], "custom waiter"
}

func newScheduledStatusTestApp(t *testing.T) (*state.App, *session.Store, *bgjobs.Manager) {
	t.Helper()
	ctx := context.Background()
	store, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("session.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	rt := state.NewRuntime(state.RuntimeOptions{DataDir: t.TempDir(), Store: store})
	rt.BindDispatch(func(fn func()) { fn() })
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

	bgMgr := bgjobs.NewManager(scratch.NewManager(t.TempDir()), nil, nil)
	bgMgr.SetSoftStopGrace(50 * time.Millisecond)
	t.Cleanup(bgMgr.CloseAll)
	rt.Ext.BgJobs = bgMgr

	a := &state.App{
		RT:    rt,
		Views: map[string]*state.SessionView{},
	}
	return a, store, bgMgr
}

func TestInspectScheduledSessionsCoversSubagentsApprovalsArchivedDeletedPaginationAndDuplicates(t *testing.T) {
	ctx := context.Background()
	a, store, bgMgr := newScheduledStatusTestApp(t)

	create := func(title string) session.Summary {
		t.Helper()
		sum, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: title})
		if err != nil {
			t.Fatalf("Create %s: %v", title, err)
		}
		return sum
	}

	parentIdleChildRun := create("parent-idle-child-run")
	parentIdleChildTracked := create("parent-idle-child-tracked")
	parentIdleChildApprove := create("parent-idle-child-approve")
	parentDirectApprove := create("parent-direct-approve")
	parentCollabChildTask := create("parent-collab-child-task")
	parentCollabLedger := create("parent-collab-ledger")
	parentNativeLedger := create("parent-native-ledger-only")
	parentBgCmd := create("parent-bg-cmd")
	parentBgMonitor := create("parent-bg-monitor")
	archivedSess := create("archived-sess")
	deletedSess := create("deleted-sess")
	beyondPageSess := create("beyond-200-page-sess")
	sharedSess := create("shared-by-multiple-tasks")

	if _, err := store.SetArchived(ctx, archivedSess.ID, true); err != nil {
		t.Fatalf("SetArchived: %v", err)
	}
	if err := store.Delete(ctx, deletedSess.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	// 模拟内存列表不含 beyondPageSess（超过 200 条分页之外）与 deletedSess。
	childRunningID := "subagent-running"
	childTrackedID := "subagent-tracked"
	childApproveID := "subagent-approve"
	a.Sessions = []session.Summary{
		parentIdleChildRun,
		parentIdleChildTracked,
		parentIdleChildApprove,
		parentDirectApprove,
		parentCollabChildTask,
		parentCollabLedger,
		parentNativeLedger,
		parentBgCmd,
		parentBgMonitor,
		archivedSess,
		sharedSess,
		{ID: childRunningID, ParentSessionID: parentIdleChildRun.ID, Owner: "plume.subagents"},
		{ID: childTrackedID, ParentSessionID: parentIdleChildTracked.ID, Owner: " plume.subagents "},
		{ID: childApproveID, ParentSessionID: parentIdleChildApprove.ID, Owner: "plume.subagents"},
		// 非 subagents 归属的子会话不应触发父会话子智能体忙碌态。
		{ID: "sidechat-child", ParentSessionID: parentNativeLedger.ID, Owner: "plume.sidechat"},
	}

	// 内存运行态：仅 childRunningID 和 sharedSess 处于运行中；父会话 parentIdleChildRun 本身空闲。
	a.Views[childRunningID] = &state.SessionView{Id: childRunningID, Cancel: func() {}}
	a.Views[sharedSess.ID] = &state.SessionView{Id: sharedSess.ID, Cancel: func() {}}
	a.Views["sidechat-child"] = &state.SessionView{Id: "sidechat-child", Cancel: func() {}}

	// 审批状态：父会话 ask_user（HumanReq）与子会话工具审批。
	a.AgentRuntime.Approvals = []*state.PendingApproval{
		{
			Req:      agent.ApprovalRequest{SessionID: parentDirectApprove.ID, ToolName: "ask_user"},
			HumanReq: &workflow.HumanRequest{SessionID: parentDirectApprove.ID},
		},
		{
			Req: agent.ApprovalRequest{SessionID: childApproveID, ToolName: "bash"},
		},
	}

	// 协作子任务与任务中心账本（外部原生任务不阻塞）。
	a.RT.Collab.ChildTasks().Enqueue(delivery.ChildTask{
		ID: "ct-1", ParentID: parentCollabChildTask.ID, ChildID: "c-1", Status: delivery.ChildTaskRunning,
	})
	a.RT.Collab.Tasks().Upsert(delivery.TaskRecord{
		ID: "tl-local", ParentSessionID: parentCollabLedger.ID, Origin: delivery.TaskOriginLocal, State: delivery.TaskQueued,
	})
	a.RT.Collab.Tasks().Upsert(delivery.TaskRecord{
		ID: "tl-native", ParentSessionID: parentNativeLedger.ID, Origin: delivery.TaskOriginProviderNative, State: delivery.TaskRunning,
	})

	// 后台命令：一次性命令阻塞，常驻 monitor 不阻塞。
	cmdJob, err := bgMgr.Launch(bgjobs.LaunchRequest{
		SessionID: parentBgCmd.ID, Kind: bgjobs.KindCommand, Command: "exec sleep 5", CWD: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("Launch cmdJob: %v", err)
	}
	t.Cleanup(func() { _ = bgMgr.Kill(cmdJob.ID, true) })

	monJob, err := bgMgr.Launch(bgjobs.LaunchRequest{
		SessionID: parentBgMonitor.ID, Kind: bgjobs.KindMonitor, Command: "exec sleep 5", CWD: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("Launch monJob: %v", err)
	}
	t.Cleanup(func() { _ = bgMgr.Kill(monJob.ID, true) })

	// 故意传入重复的 sharedSess.ID 模拟多项定时任务引用同一会话。
	inputIDs := []string{
		parentIdleChildRun.ID,
		parentIdleChildTracked.ID,
		parentIdleChildApprove.ID,
		parentDirectApprove.ID,
		parentCollabChildTask.ID,
		parentCollabLedger.ID,
		parentNativeLedger.ID,
		parentBgCmd.ID,
		parentBgMonitor.ID,
		archivedSess.ID,
		deletedSess.ID,
		beyondPageSess.ID,
		sharedSess.ID,
		sharedSess.ID,
		"  " + sharedSess.ID + "  ",
	}

	var storeErrCount atomic.Int32
	got := InspectScheduledSessions(ctx, a, func(sid string) bool {
		return sid == childTrackedID
	}, inputIDs, func(error) {
		storeErrCount.Add(1)
	})
	if storeErrCount.Load() != 0 {
		t.Fatalf("unexpected store errors: %d", storeErrCount.Load())
	}

	assertStatus := func(sid string, wantExists, wantRunning, wantWaiting bool) {
		t.Helper()
		st, ok := got[sid]
		if !ok {
			t.Fatalf("missing status for %s", sid)
		}
		if st.Exists != wantExists || st.Running != wantRunning || st.WaitingApproval != wantWaiting {
			t.Fatalf("status[%s] = %+v, want Exists=%v Running=%v Waiting=%v",
				sid, st, wantExists, wantRunning, wantWaiting)
		}
	}

	assertStatus(parentIdleChildRun.ID, true, true, false)
	assertStatus(parentIdleChildTracked.ID, true, true, false)
	assertStatus(parentIdleChildApprove.ID, true, false, true)
	assertStatus(parentDirectApprove.ID, true, false, true)
	assertStatus(parentCollabChildTask.ID, true, true, false)
	assertStatus(parentCollabLedger.ID, true, true, false)
	assertStatus(parentNativeLedger.ID, true, false, false)
	assertStatus(parentBgCmd.ID, true, true, false)
	assertStatus(parentBgMonitor.ID, true, false, false)
	assertStatus(archivedSess.ID, true, false, false)
	assertStatus(deletedSess.ID, false, false, false)
	assertStatus(beyondPageSess.ID, true, false, false)
	assertStatus(sharedSess.ID, true, true, false)
}

func TestInspectScheduledSessionsHandlesStoreReadErrorAndCustomWaiters(t *testing.T) {
	ctx := context.Background()
	a, store, _ := newScheduledStatusTestApp(t)

	inMemSess, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "in-mem"})
	if err != nil {
		t.Fatalf("Create in-mem: %v", err)
	}
	diskOnlySess, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "disk-only"})
	if err != nil {
		t.Fatalf("Create disk-only: %v", err)
	}
	a.Sessions = []session.Summary{inMemSess}

	waiters := &stubPendingWaiters{counts: map[string]int{inMemSess.ID: 2}}
	a.RT.Collab.Waiters = waiters

	// 关闭底层会话库模拟读取失败：必须触发 onStoreErr，同时内存已有会话仍准确识别且不伪造磁盘缺失会话存在。
	if err := store.Close(); err != nil {
		t.Fatalf("Close store: %v", err)
	}
	var gotErr error
	got := InspectScheduledSessions(ctx, a, nil, []string{inMemSess.ID, diskOnlySess.ID}, func(err error) {
		gotErr = err
	})
	if gotErr == nil {
		t.Fatal("expected store read error callback on closed store")
	}
	if !got[inMemSess.ID].Exists || !got[inMemSess.ID].Running {
		t.Fatalf("in-memory session with custom waiter should be Exists=true Running=true, got %+v", got[inMemSess.ID])
	}
	if got[diskOnlySess.ID].Exists {
		t.Fatalf("unloaded session must not be fabricated as Exists=true when store read fails, got %+v", got[diskOnlySess.ID])
	}
}

func TestInspectScheduledSessionsCanceledCtxAndSingleBatchParity(t *testing.T) {
	ctx := context.Background()
	a, store, _ := newScheduledStatusTestApp(t)

	ledgerParent, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "ledger-parent"})
	if err != nil {
		t.Fatalf("Create ledgerParent: %v", err)
	}
	comboParent, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "combo-parent"})
	if err != nil {
		t.Fatalf("Create comboParent: %v", err)
	}
	a.Sessions = []session.Summary{ledgerParent, comboParent}

	// 1. 自定义 Waiters 返回 0 但 TaskLedger 有活跃托管任务时，单会话与批量均应判定 Running=true。
	a.RT.Collab.Waiters = &stubPendingWaiters{counts: map[string]int{}}
	a.RT.Collab.Tasks().Upsert(delivery.TaskRecord{
		ID: "tl-custom-waiter", ParentSessionID: ledgerParent.ID, Origin: delivery.TaskOriginLocal, State: delivery.TaskRunning,
	})

	// 2. 待审批 + 活跃 ChildTask 组合态：单会话与批量均应返回 Running=true 且 WaitingApproval=true。
	a.RT.Collab.ChildTasks().Enqueue(delivery.ChildTask{
		ID: "ct-combo", ParentID: comboParent.ID, ChildID: "c-combo", Status: delivery.ChildTaskRunning,
	})
	a.AgentRuntime.Approvals = []*state.PendingApproval{
		{Req: agent.ApprovalRequest{SessionID: comboParent.ID, ToolName: "bash"}},
	}

	batch := InspectScheduledSessions(ctx, a, nil, []string{ledgerParent.ID, comboParent.ID}, nil)
	rLedger, wLedger := ScheduledSessionLiveStateOnUI(a, nil, ledgerParent.ID)
	if !batch[ledgerParent.ID].Running || !rLedger || batch[ledgerParent.ID].WaitingApproval || wLedger {
		t.Fatalf("TaskLedger parity mismatch: batch=%+v single=(%v,%v)", batch[ledgerParent.ID], rLedger, wLedger)
	}
	rCombo, wCombo := ScheduledSessionLiveStateOnUI(a, nil, comboParent.ID)
	if !batch[comboParent.ID].Running || !batch[comboParent.ID].WaitingApproval || !rCombo || !wCombo {
		t.Fatalf("approval+childTask combo parity mismatch: batch=%+v single=(%v,%v)", batch[comboParent.ID], rCombo, wCombo)
	}

	// 3. 已取消 ctx：触发存储报错且不再调用 CallUI。
	var uiCalls atomic.Int32
	a.RT.BindDispatch(func(fn func()) {
		uiCalls.Add(1)
		fn()
	})
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	var storeErr error
	_ = InspectScheduledSessions(canceledCtx, a, nil, []string{ledgerParent.ID}, func(err error) {
		storeErr = err
	})
	if storeErr == nil {
		t.Fatal("canceled ctx must report store error")
	}
	if uiCalls.Load() != 0 {
		t.Fatalf("canceled ctx must skip CallUI, got %d calls", uiCalls.Load())
	}
}

// TestMeasureInspectScheduledSessionsPerf 在 sessionctl 边界复用真实 SQLite 会话库与 ScheduledTaskScheduler
// 测量三档与 2,000 条历史库对照耗时（通过 PLUME_MEASURE_SCHEDULED=1 启用）。
func TestMeasureInspectScheduledSessionsPerf(t *testing.T) {
	if os.Getenv("PLUME_MEASURE_SCHEDULED") != "1" {
		t.Skip("set PLUME_MEASURE_SCHEDULED=1 to run scheduled session inspection measurement")
	}
	const runsPerScale = 7

	cases := []struct {
		label           string
		tasks           int
		totalDBSessions int
		memLimit        int
	}{
		{label: "100_tasks_100_db", tasks: 100, totalDBSessions: 100, memLimit: 0},
		{label: "500_tasks_500_db", tasks: 500, totalDBSessions: 500, memLimit: 0},
		{label: "1000_tasks_1000_db", tasks: 1000, totalDBSessions: 1000, memLimit: 0},
		{label: "5_tasks_2000_db_page200", tasks: 5, totalDBSessions: 2000, memLimit: 200},
	}

	for _, tc := range cases {
		ctx := context.Background()
		a, store, _ := newScheduledStatusTestApp(t)

		var (
			curUIDur   time.Duration
			curUICalls int
		)
		a.RT.BindDispatch(func(fn func()) {
			curUICalls++
			start := time.Now()
			fn()
			curUIDur += time.Since(start)
		})

		sched, err := capext.NewScheduledTaskScheduler("", nil, capext.ScheduledSchedulerOptions{
			InspectTaskSessions: func(c context.Context, ids []string) map[string]pluginapi.ScheduledTaskSessionStatus {
				return InspectScheduledSessions(c, a, nil, ids, func(err error) { t.Errorf("store err: %v", err) })
			},
		})
		if err != nil {
			t.Fatalf("NewScheduledTaskScheduler: %v", err)
		}

		created := make([]session.Summary, 0, tc.totalDBSessions)
		for i := 0; i < tc.totalDBSessions; i++ {
			sum, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: fmt.Sprintf("bench-sess-%04d", i)})
			if err != nil {
				t.Fatalf("Create %d: %v", i, err)
			}
			if err := store.Append(ctx, sum.ID, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "ping"}}}); err != nil {
				t.Fatalf("Append %d: %v", i, err)
			}
			created = append(created, sum)
		}

		memCount := tc.totalDBSessions
		if tc.memLimit > 0 && tc.memLimit < memCount {
			memCount = tc.memLimit
		}
		a.Sessions = make([]session.Summary, 0, memCount+1)
		for i := tc.totalDBSessions - memCount; i < tc.totalDBSessions; i++ {
			a.Sessions = append(a.Sessions, created[i])
		}

		tasks := make([]pluginapi.ScheduledTask, 0, tc.tasks)
		for i := 0; i < tc.tasks; i++ {
			tasks = append(tasks, pluginapi.ScheduledTask{
				ID:            fmt.Sprintf("task-%04d", i),
				Name:          fmt.Sprintf("Task %d", i),
				LastSessionID: created[i].ID,
			})
		}

		parentApproveSID := created[0].ID
		childParentSID := created[min(1, tc.tasks-1)].ID
		childSID := "bench-subagent-child-1"
		a.Sessions = append(a.Sessions, session.Summary{ID: childSID, ParentSessionID: childParentSID, Owner: "plume.subagents"})
		a.AgentRuntime.Approvals = []*state.PendingApproval{
			{Req: agent.ApprovalRequest{SessionID: parentApproveSID, ToolName: "bash"}},
			{Req: agent.ApprovalRequest{SessionID: childSID, ToolName: "ask_user"}, HumanReq: &workflow.HumanRequest{SessionID: childSID}},
		}

		totalRuns := make([]float64, 0, runsPerScale)
		uiRuns := make([]float64, 0, runsPerScale)
		for r := 0; r < runsPerScale; r++ {
			curUIDur = 0
			curUICalls = 0
			start := time.Now()
			got := sched.InspectTaskSessions(ctx, tasks)
			elapsed := time.Since(start)
			if len(got) != tc.tasks || !got[parentApproveSID].WaitingApproval || !got[childParentSID].WaitingApproval {
				t.Fatalf("%s run %d: unexpected result len=%d", tc.label, r, len(got))
			}
			for i := 0; i < tc.tasks; i++ {
				if !got[created[i].ID].Exists {
					t.Fatalf("%s run %d: missing Exists for %s", tc.label, r, created[i].ID)
				}
			}
			totalRuns = append(totalRuns, float64(elapsed.Microseconds())/1000.0)
			uiRuns = append(uiRuns, float64(curUIDur.Microseconds())/1000.0)
		}
		sortT, sortU := slices.Clone(totalRuns), slices.Clone(uiRuns)
		slices.Sort(sortT)
		slices.Sort(sortU)
		t.Logf("MEASURE scale=%s runs=%d checked=%d errs=0 callUI_calls=%d total_med_ms=%.3f total_range=[%.3f,%.3f] ui_med_ms=%.3f ui_range=[%.3f,%.3f] total_all=%v ui_all=%v",
			tc.label, runsPerScale, tc.tasks, curUICalls,
			sortT[len(sortT)/2], sortT[0], sortT[len(sortT)-1],
			sortU[len(sortU)/2], sortU[0], sortU[len(sortU)-1],
			totalRuns, uiRuns)
	}
}

func TestU08StartScheduledSessionRollbackHeadShiftAndViewSwap(t *testing.T) {
	t.Run("new_session_reject_with_head_shift_and_undo_busy_rolls_back_by_id", func(t *testing.T) {
		a, _, _ := newScheduledStatusTestApp(t)
		a.AgentRuntime.Workflow.FileChanges = a.RT.Data.FileChanges
		a.InsertSessionSummary(session.Summary{ID: "s-old", Title: "已有会话"}, 0)

		releaseUndo, err := a.RT.Data.FileChanges.Lock.BeginUndoFor(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer releaseUndo()

		var capturedView *state.SessionView
		launchSum := session.Summary{ID: "s-sched-new", Title: "定时任务", TitleEdited: true, Model: "openai/gpt-5"}
		startErr := StartScheduledSessionOnUI(a, launchSum, "run check", state.ComposerModel{Id: "openai/gpt-5"}, func(v *state.SessionView, _ string, _ []llm.Content, _ bool, _ state.ComposerModel, _ ...llm.FileAttachment) bool {
			capturedView = v
			// 模拟启动期间有更高优先会话插到首位，使 s-sched-new 不再位于索引 0。
			a.InsertSessionSummary(session.Summary{ID: "s-head", Title: "并发新首位"}, 0)
			return false
		})
		if !errors.Is(startErr, filechanges.ErrUndoBusy) {
			t.Fatalf("文件撤销锁定拒启应保留 ErrUndoBusy，got=%v", startErr)
		}
		if capturedView == nil || !capturedView.Disposed || a.Views["s-sched-new"] != nil {
			t.Fatalf("拒启应标记并摘除本次新建临时视图: view=%v disposed=%v inMap=%v",
				capturedView != nil, capturedView != nil && capturedView.Disposed, a.Views["s-sched-new"] != nil)
		}
		if len(a.Sessions) != 2 || a.Sessions[0].ID != "s-head" || a.Sessions[1].ID != "s-old" {
			t.Fatalf("按 ID 回滚不得误删并发插入的首位会话: got=%+v", a.Sessions)
		}
	})

	t.Run("view_swap_during_reject_does_not_detach_replacement_view", func(t *testing.T) {
		a, _, _ := newScheduledStatusTestApp(t)
		var replacement *state.SessionView
		err := StartScheduledSessionOnUI(a, session.Summary{ID: "s-swap", Title: "换代会话"}, "prompt", state.ComposerModel{Id: "openai/gpt-5"}, func(v *state.SessionView, _ string, _ []llm.Content, _ bool, _ state.ComposerModel, _ ...llm.FileAttachment) bool {
			a.DetachSessionView("s-swap", v)
			replacement = &state.SessionView{Id: "s-swap"}
			a.AttachSessionView("s-swap", replacement)
			return false
		})
		if err == nil {
			t.Fatal("拒启应返回错误")
		}
		if a.Views["s-swap"] != replacement || replacement.Disposed {
			t.Fatalf("拒启回滚不得摘除或销毁期间已换代的新视图: same=%v disposed=%v",
				a.Views["s-swap"] == replacement, replacement.Disposed)
		}
	})

	t.Run("existing_session_patch_preserves_unrelated_and_concurrent_fields_on_reject", func(t *testing.T) {
		a, _, _ := newScheduledStatusTestApp(t)
		existing := session.Summary{
			ID:        "s-exist",
			Title:     "原标题",
			ProjectID: "proj-orig",
			CWD:       "/orig",
			Model:     "old/model",
			HarnessID: "old-h",
			Pinned:    true,
			Unread:    true,
			UpdatedAt: 100,
		}
		a.InsertSessionSummary(existing, 0)
		existingView, _ := a.EnsureSessionView("s-exist")

		launch := session.Summary{
			ID:          "s-exist",
			Title:       "定时覆盖标题",
			TitleEdited: true,
			ProjectID:   "proj-sched",
			CWD:         "/sched",
			Model:       "new/model",
			HarnessID:   "new-h",
			UpdatedAt:   200,
		}
		err := StartScheduledSessionOnUI(a, launch, "prompt", state.ComposerModel{Id: "new/model"}, func(v *state.SessionView, _ string, _ []llm.Content, _ bool, _ state.ComposerModel, _ ...llm.FileAttachment) bool {
			if v != existingView {
				t.Fatal("应复用已有活视图")
			}
			cur, ok := a.FindSession("s-exist")
			if !ok || !cur.Pinned || !cur.Unread || cur.Model != "new/model" || cur.CWD != "/sched" {
				t.Fatalf("启动补丁应保留无关字段并应用本次字段: ok=%v cur=%+v", ok, cur)
			}
			// 模拟并发修改了 Title：回滚时只恢复仍等于本次启动值的字段，不得覆盖用户新标题。
			a.PatchSessionSummary("s-exist", func(row *session.Summary) { row.Title = "用户新标题" })
			return false
		})
		if err == nil {
			t.Fatal("拒启应返回错误")
		}
		if a.Views["s-exist"] != existingView || existingView.Disposed {
			t.Fatal("复用已有视图拒启后不得释放或摘除原视图")
		}
		got, ok := a.FindSession("s-exist")
		if !ok || got.Title != "用户新标题" || got.Model != "old/model" || got.HarnessID != "old-h" ||
			got.ProjectID != "proj-orig" || got.CWD != "/orig" || !got.Pinned || !got.Unread || got.UpdatedAt != 100 {
			t.Fatalf("局部回滚结果异常: ok=%v got=%+v", ok, got)
		}
	})

	t.Run("disposed_view_or_blank_id_refused_cleanly", func(t *testing.T) {
		a, _, _ := newScheduledStatusTestApp(t)
		a.Views["s-disp"] = &state.SessionView{Id: "s-disp", Disposed: true}
		called := 0
		if err := StartScheduledSessionOnUI(a, session.Summary{ID: "s-disp"}, "p", state.ComposerModel{}, func(*state.SessionView, string, []llm.Content, bool, state.ComposerModel, ...llm.FileAttachment) bool {
			called++
			return true
		}); err == nil || called != 0 || len(a.Sessions) != 0 {
			t.Fatalf("已释放视图应拒绝启动且不修改会话列表: err=%v called=%d sessions=%d", err, called, len(a.Sessions))
		}
		if err := StartScheduledSessionOnUI(a, session.Summary{ID: "  "}, "p", state.ComposerModel{}, func(*state.SessionView, string, []llm.Content, bool, state.ComposerModel, ...llm.FileAttachment) bool {
			called++
			return true
		}); err == nil || called != 0 || len(a.Sessions) != 0 {
			t.Fatalf("空白 ID 应拒绝启动: err=%v called=%d sessions=%d", err, called, len(a.Sessions))
		}
	})
}
