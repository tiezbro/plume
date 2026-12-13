// task_ledger_test.go 验证 TaskLedger 版本隔离、不可变快照缓存、atomicfile 持久化、ResolveTask 优先级、
// 锁外回调与生命周期级联清理、外部引擎原生子任务直写及三层纯值轮次归属逻辑。
package delivery

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTaskLedgerVersionIsolationAndSnapshotCache(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	ledger := NewTaskLedger()
	ledger.SetClock(func() time.Time { return now })

	if err := ledger.Upsert(TaskRecord{
		ID: "t-a1", ParentSessionID: "parent-a", ChildSessionID: "child-a1",
		Origin: TaskOriginLocal, Agent: "explore", State: TaskRunning,
	}); err != nil {
		t.Fatalf("Upsert t-a1 failed: %v", err)
	}
	if err := ledger.Upsert(TaskRecord{
		ID: "t-b1", ParentSessionID: "parent-b", ChildSessionID: "child-b1",
		Origin: TaskOriginSidechat, Agent: "review", State: TaskQueued,
	}); err != nil {
		t.Fatalf("Upsert t-b1 failed: %v", err)
	}

	verGlobalBefore := ledger.Version()
	verABefore := ledger.ParentVersion("parent-a")
	verBBefore := ledger.ParentVersion("parent-b")
	snapB1 := ledger.ListForParent("parent-b")
	if len(snapB1) != 1 || cap(snapB1) != len(snapB1) {
		t.Fatalf("unexpected parent-b snapshot: len=%d cap=%d", len(snapB1), cap(snapB1))
	}

	// 修改 parent-a 不应使 parent-b 的版本号或不可变快照缓存失效。
	now = now.Add(time.Second)
	if err := ledger.UpsertMemory(TaskRecord{
		ID: "t-a1", ParentSessionID: "parent-a", ChildSessionID: "child-a1",
		Origin: TaskOriginLocal, Agent: "explore", State: TaskRunning, CurrentActivity: "reading files",
	}); err != nil {
		t.Fatalf("UpsertMemory t-a1 failed: %v", err)
	}

	if ledger.Version() != verGlobalBefore+1 {
		t.Fatalf("global version did not increment: got=%d want=%d", ledger.Version(), verGlobalBefore+1)
	}
	if ledger.ParentVersion("parent-a") != verABefore+1 {
		t.Fatalf("parent-a version did not increment: got=%d want=%d", ledger.ParentVersion("parent-a"), verABefore+1)
	}
	if ledger.ParentVersion("parent-b") != verBBefore {
		t.Fatalf("unrelated parent-b version changed: got=%d want=%d", ledger.ParentVersion("parent-b"), verBBefore)
	}

	snapB2 := ledger.ListForParent("parent-b")
	if len(snapB2) != 1 || &snapB1[0] != &snapB2[0] {
		t.Fatal("unrelated parent-b snapshot cache should be reused without rebuild")
	}

	all1 := ledger.ListAll()
	all2 := ledger.ListAll()
	if len(all1) != 2 || &all1[0] != &all2[0] {
		t.Fatal("ListAll should reuse cached snapshot when ledger is unchanged")
	}
}

func TestTaskLedgerPersistenceAndUpsertMemory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks", "ledger.json")
	ledger, err := OpenTaskLedger(path)
	if err != nil {
		t.Fatalf("OpenTaskLedger failed: %v", err)
	}
	base := time.Date(2026, 12, 13, 13, 0, 0, 0, time.UTC)
	ledger.SetClock(func() time.Time { return base })

	reported := true
	orig := TaskRecord{
		ID:              "sa-persist-1",
		ParentSessionID: "sess-1",
		ChildSessionID:  "",
		ToolCallID:      "tc-1",
		Owner:           "plume.subagents",
		Origin:          TaskOriginSpawn,
		Agent:           "plan",
		Description:     "Design storage",
		Prompt:          "Draft schema",
		CWD:             "/workspace/demo",
		Model:           "gpt-5.4",
		Thinking:        "high",
		PinModel:        true,
		State:           TaskRunning,
		Yielded:         json.RawMessage(`{"ok":true}`),
		YieldWarnings:   []string{"warn-1"},
		Resumable:       false,
		Reported:        &reported,
		ResumedCount:    2,
		Provider:        "codex",
		NativeID:        "thr-1",
		NativeTurnID:    "turn-1",
		CurrentActivity: "step 1",
		ToolCallCount:   4,
		ActivityLog:     []string{"step 1"},
		StartedAt:       base.UnixMilli(),
	}
	if err := ledger.Upsert(orig); err != nil {
		t.Fatalf("Upsert failed: %v", err)
	}

	// UpsertMemory 仅更新内存，不触发磁盘写入。
	memUpdate := orig.Clone()
	memUpdate.CurrentActivity = "step 2 in memory"
	memUpdate.ActivityLog = append(memUpdate.ActivityLog, "step 2 in memory")
	if err := ledger.UpsertMemory(memUpdate); err != nil {
		t.Fatalf("UpsertMemory failed: %v", err)
	}
	inMem, ok := ledger.Get(orig.ID)
	if !ok || inMem.CurrentActivity != "step 2 in memory" {
		t.Fatalf("UpsertMemory should update memory state, got=%+v ok=%v", inMem, ok)
	}

	reopenedBeforeFlush, err := OpenTaskLedger(path)
	if err != nil {
		t.Fatalf("reopen before flush failed: %v", err)
	}
	diskRec, ok := reopenedBeforeFlush.Get(orig.ID)
	if !ok || diskRec.CurrentActivity != "step 1" {
		t.Fatalf("UpsertMemory must not flush to disk, got=%+v ok=%v", diskRec, ok)
	}

	// 正式 Upsert 落盘后重开，所有字段均无损恢复。
	memUpdate.State = TaskDone
	memUpdate.StopReason = TaskStopDone
	memUpdate.ResultText = "all good"
	if err := ledger.Upsert(memUpdate); err != nil {
		t.Fatalf("final Upsert failed: %v", err)
	}
	reopened, err := OpenTaskLedger(path)
	if err != nil {
		t.Fatalf("reopen failed: %v", err)
	}
	loaded, ok := reopened.Get(orig.ID)
	var yieldedObj map[string]bool
	if err := json.Unmarshal(loaded.Yielded, &yieldedObj); err != nil {
		t.Fatalf("unmarshal yielded failed: %v", err)
	}
	if !ok || loaded.State != TaskDone || loaded.ResultText != "all good" || !loaded.PinModel ||
		loaded.ResumedCount != 2 || len(loaded.ActivityLog) != 2 || !yieldedObj["ok"] {
		t.Fatalf("loaded record mismatch: ok=%v rec=%+v", ok, loaded)
	}

	// 损坏 JSON 应返回明确错误。
	badPath := filepath.Join(t.TempDir(), "broken.json")
	if err := os.WriteFile(badPath, []byte("{bad json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenTaskLedger(badPath); err == nil {
		t.Fatal("OpenTaskLedger should fail on malformed json")
	}
}

func TestTaskLedgerResolveTaskPriorityAndLookups(t *testing.T) {
	ledger := NewTaskLedger()
	_ = ledger.Upsert(TaskRecord{
		ID: "shared-key", ParentSessionID: "p1", ChildSessionID: "child-1",
		ToolCallID: "tc-1", Agent: "explore", State: TaskDone,
	})
	_ = ledger.Upsert(TaskRecord{
		ID: "task-child-hit", ParentSessionID: "p1", ChildSessionID: "match-2",
		ToolCallID: "shared-key", Agent: "review", State: TaskRunning,
	})
	_ = ledger.Upsert(TaskRecord{
		ID: "task-tc-hit", ParentSessionID: "p1", ChildSessionID: "",
		ToolCallID: "match-2", Agent: "match-3", State: TaskRunning, Origin: TaskOriginProviderNative,
	})
	_ = ledger.Upsert(TaskRecord{
		ID: "task-agent-done", ParentSessionID: "p1", Agent: "verify", State: TaskDone,
	})
	_ = ledger.Upsert(TaskRecord{
		ID: "task-agent-active", ParentSessionID: "p1", Agent: "verify", State: TaskRunning,
	})
	_ = ledger.Upsert(TaskRecord{
		ID: "task-agent-done-newer", ParentSessionID: "p1", Agent: "verify", State: TaskDone,
	})
	_ = ledger.Upsert(TaskRecord{
		ID: "task-other-parent", ParentSessionID: "p2", ChildSessionID: "child-other", Agent: "verify", State: TaskRunning,
	})

	// 空 ChildSessionID 绝不命中原生任务。
	if _, ok := ledger.FindBySession(""); ok {
		t.Fatal("FindBySession(\"\") must return false even when provider_native tasks have empty ChildSessionID")
	}
	if rec, ok := ledger.FindBySession("child-1"); !ok || rec.ID != "shared-key" {
		t.Fatalf("FindBySession(child-1) mismatch: ok=%v rec=%+v", ok, rec)
	}
	if rec, ok := ledger.FindByToolCall("p1", "match-2"); !ok || rec.ID != "task-tc-hit" {
		t.Fatalf("FindByToolCall mismatch: ok=%v rec=%+v", ok, rec)
	}

	// TaskID > ToolCallID
	if rec, ok := ledger.ResolveTask("p1", "shared-key"); !ok || rec.ID != "shared-key" {
		t.Fatalf("TaskID priority failed: ok=%v rec=%+v", ok, rec)
	}
	// ChildSessionID > ToolCallID
	if rec, ok := ledger.ResolveTask("p1", "match-2"); !ok || rec.ID != "task-child-hit" {
		t.Fatalf("ChildSessionID priority failed: ok=%v rec=%+v", ok, rec)
	}
	// ToolCallID > Agent
	_ = ledger.Upsert(TaskRecord{
		ID: "task-tc-over-agent", ParentSessionID: "p1", ToolCallID: "match-3", Agent: "other", State: TaskDone,
	})
	if rec, ok := ledger.ResolveTask("p1", "match-3"); !ok || rec.ID != "task-tc-over-agent" {
		t.Fatalf("ToolCallID priority failed: ok=%v rec=%+v", ok, rec)
	}
	// Agent 支持 @ 前缀、忽略大小写，且活跃任务优先于较新终态任务。
	if rec, ok := ledger.ResolveTask("p1", "@VERIFY"); !ok || rec.ID != "task-agent-active" {
		t.Fatalf("Agent active-first lookup failed: ok=%v rec=%+v", ok, rec)
	}
	// 父会话隔离。
	if _, ok := ledger.ResolveTask("p1", "child-other"); ok {
		t.Fatal("ResolveTask must respect parentID isolation")
	}
}

func TestTaskLedgerCallbacksOutsideLockAndLifecycleCascade(t *testing.T) {
	now := time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC)
	ledger := NewTaskLedger()
	ledger.SetClock(func() time.Time { return now })

	var notifiedParents []string
	var unsub func()
	unsub = ledger.Subscribe(func(parentID string) {
		// 严格锁外回调验证：回调内直接重入读方法和退订不死锁。
		_ = ledger.ListForParent(parentID)
		_ = ledger.ParentVersion(parentID)
		notifiedParents = append(notifiedParents, parentID)
	})
	defer unsub()

	var cancelled []TaskRecord
	ledger.SetOnCancel(func(rec TaskRecord) {
		_, _ = ledger.Get(rec.ID)
		cancelled = append(cancelled, rec)
	})

	_ = ledger.Upsert(TaskRecord{ID: "t1", ParentSessionID: "p1", ChildSessionID: "c1", State: TaskRunning})
	_ = ledger.Upsert(TaskRecord{ID: "t2", ParentSessionID: "p1", ChildSessionID: "c2", State: TaskQueued})
	_ = ledger.Upsert(TaskRecord{ID: "t3", ParentSessionID: "p1", ChildSessionID: "c3", State: TaskDone, StopReason: TaskStopDone})
	_ = ledger.Upsert(TaskRecord{ID: "t4", ParentSessionID: "p2", ChildSessionID: "c4", State: TaskRunning})

	// OnSessionTruncated 仅取消 p1 下活跃任务，StopReason="parent_truncated" 并触发 onCancel。
	truncated := ledger.OnSessionTruncated("p1")
	if len(truncated) != 2 || len(cancelled) != 2 {
		t.Fatalf("OnSessionTruncated expected 2 cancelled tasks, got truncated=%d callbacks=%d", len(truncated), len(cancelled))
	}
	for _, rec := range truncated {
		if rec.State != TaskStopped || rec.StopReason != "parent_truncated" || rec.IsReported() {
			t.Fatalf("unexpected truncated task state: %+v", rec)
		}
	}
	if rec, _ := ledger.Get("t3"); rec.State != TaskDone {
		t.Fatalf("completed task t3 must stay done, got=%+v", rec)
	}
	if rec, _ := ledger.Get("t4"); rec.State != TaskRunning {
		t.Fatalf("other parent task t4 must stay running, got=%+v", rec)
	}

	// OnSessionStopped 取消 p2 活跃任务。
	stopped := ledger.OnSessionStopped("p2")
	if len(stopped) != 1 || stopped[0].StopReason != TaskStopParentStopped || len(cancelled) != 3 {
		t.Fatalf("OnSessionStopped mismatch: stopped=%+v callbacks=%d", stopped, len(cancelled))
	}

	// OnSessionDeleted 取消活跃任务并彻底删除父/子关联记录。
	_ = ledger.Upsert(TaskRecord{ID: "t5", ParentSessionID: "p3", ChildSessionID: "c-del", State: TaskRunning})
	_ = ledger.Upsert(TaskRecord{ID: "t6", ParentSessionID: "c-del", ChildSessionID: "gc-1", State: TaskQueued})
	removed := ledger.OnSessionDeleted("c-del")
	if len(removed) != 2 || len(cancelled) != 5 {
		t.Fatalf("OnSessionDeleted expected 2 removed and 2 newly cancelled, got removed=%d callbacks=%d", len(removed), len(cancelled))
	}
	if _, ok := ledger.Get("t5"); ok {
		t.Fatal("child-linked task t5 should be deleted")
	}
	if _, ok := ledger.Get("t6"); ok {
		t.Fatal("parent-linked task t6 should be deleted")
	}

	// 退订后不再收到通知。
	beforeCount := len(notifiedParents)
	unsub()
	unsub() // 幂等验证
	_ = ledger.Upsert(TaskRecord{ID: "t7", ParentSessionID: "p9", State: TaskQueued})
	if len(notifiedParents) != beforeCount {
		t.Fatalf("unsubscribed listener should not be called: before=%d after=%d", beforeCount, len(notifiedParents))
	}
}

func TestTaskLedgerApplyEngineEventAndFinishTurn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "native.json")
	ledger, err := OpenTaskLedger(path)
	if err != nil {
		t.Fatalf("OpenTaskLedger failed: %v", err)
	}
	now := time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC)
	ledger.SetClock(func() time.Time { return now })

	var events atomic.Int32
	ledger.Subscribe(func(string) { events.Add(1) })

	startInput, _ := json.Marshal(map[string]any{
		"provider":       "codex",
		"childSessionId": "thr-native-1",
		"agent":          "explorer",
		"description":    "Scan delivery ledger",
		"prompt":         "Inspect files",
		"model":          "gpt-5.4",
		"status":         "running",
		"activity":       "Reading task_ledger.go",
		"toolCalls":      1,
	})
	rec, ok := ledger.ApplyEngineEvent(EngineTaskEvent{
		ParentSessionID: "sess-p1",
		TurnID:          "turn-1",
		Kind:            "tool_start",
		ToolCallID:      "call-sub-1",
		ToolInput:       startInput,
	})
	if !ok || !rec.IsProviderNative() || rec.Origin != TaskOriginProviderNative || rec.ChildSessionID != "" || rec.Resumable {
		t.Fatalf("unexpected native task start: ok=%v rec=%+v", ok, rec)
	}
	if !strings.HasPrefix(rec.ID, "ns-") || rec.ID != EngineNativeTaskID("sess-p1", "call-sub-1", "thr-native-1") {
		t.Fatalf("unexpected deterministic native task ID: %q", rec.ID)
	}

	// 高频 delta：验证 120 行上限与去重，且内存直写不刷盘。
	var lines []string
	for i := 0; i < 150; i++ {
		lines = append(lines, fmt.Sprintf("step %03d", i))
	}
	rec, ok = ledger.ApplyEngineEvent(EngineTaskEvent{
		ParentSessionID: "sess-p1",
		TurnID:          "turn-1",
		Kind:            "tool_output_delta",
		ToolCallID:      "call-sub-1",
		ToolOutput:      strings.Join(lines, "\n") + "\nstep 149\n",
	})
	if !ok || len(rec.ActivityLog) != maxEngineActivityLines || rec.ActivityLog[0] != "step 030" ||
		rec.ActivityLog[len(rec.ActivityLog)-1] != "step 149" || rec.CurrentActivity != "step 149" {
		t.Fatalf("bounded activity log mismatch: len=%d first=%q last=%q cur=%q",
			len(rec.ActivityLog), rec.ActivityLog[0], rec.ActivityLog[len(rec.ActivityLog)-1], rec.CurrentActivity)
	}

	// 字节上限（32 KiB）校验。
	bigChunk := strings.Repeat(strings.Repeat("x", 1024)+"\n", 40)
	bigRec, ok := ledger.ApplyEngineEvent(EngineTaskEvent{
		ParentSessionID: "sess-p1",
		TurnID:          "turn-2",
		Kind:            "tool_output_delta",
		ToolCallID:      "call-sub-big",
		ToolInput:       json.RawMessage(`{"provider":"acp","label":"Big Worker"}`),
		ToolOutput:      bigChunk,
	})
	if !ok || bigRec.Agent != "big-worker" {
		t.Fatalf("unexpected big worker task: ok=%v rec=%+v", ok, bigRec)
	}
	totalBytes := 0
	for _, l := range bigRec.ActivityLog {
		totalBytes += len(l) + 1
	}
	if totalBytes > maxEngineActivityBytes {
		t.Fatalf("activity log exceeded 32KiB cap: %d", totalBytes)
	}

	// 另一条 turn-1 终态完成并落盘。
	doneInput, _ := json.Marshal(map[string]any{"provider": "codex", "toolCalls": 5, "status": "completed"})
	rec, ok = ledger.ApplyEngineEvent(EngineTaskEvent{
		ParentSessionID: "sess-p1",
		TurnID:          "turn-1",
		Kind:            "tool_done",
		ToolCallID:      "call-sub-1",
		ToolInput:       doneInput,
		ToolOutput:      "Done inspecting ledger.",
	})
	if !ok || rec.State != TaskDone || !rec.IsReported() || rec.ToolCallCount != 5 || rec.ResultText != "Done inspecting ledger." {
		t.Fatalf("unexpected done record: %+v", rec)
	}

	// FinishEngineTurn 不匹配 turnID 不误关，匹配 turn-2 且 aborted=true 应收敛为 stopped/aborted。
	if n := ledger.FinishEngineTurn("sess-p1", "other-turn", true); n != 0 {
		t.Fatalf("other turn should finish 0 tasks, got %d", n)
	}
	if n := ledger.FinishEngineTurn("sess-p1", "turn-2", true); n != 1 {
		t.Fatalf("turn-2 should abort 1 active native task, got %d", n)
	}
	abortedRec, _ := ledger.Get(bigRec.ID)
	if abortedRec.State != TaskStopped || abortedRec.StopReason != TaskStopAborted || abortedRec.IsReported() || abortedRec.CurrentActivity != "" {
		t.Fatalf("unexpected aborted turn record: %+v", abortedRec)
	}

	// 重新从磁盘打开应完整保留两条记录终态。
	reopened, err := OpenTaskLedger(path)
	if err != nil {
		t.Fatalf("reopen native ledger failed: %v", err)
	}
	if got := reopened.ListForParent("sess-p1"); len(got) != 2 {
		t.Fatalf("expected 2 persisted native tasks, got %d", len(got))
	}
	if events.Load() < 4 {
		t.Fatalf("expected subscriber notifications >= 4, got %d", events.Load())
	}
}

func TestGroupTasksByRoundThreeTierRules(t *testing.T) {
	if got := GroupTasksByRound(nil, nil); got != nil {
		t.Fatalf("empty tasks must return nil, got %+v", got)
	}
	rounds := []TaskRoundWindow{
		{RoundIdx: 0, ToolCallIDs: []string{"tc-r0"}, StartMs: 1000, EndMs: 2000},
		{RoundIdx: 1, StartMs: 2000, EndMs: 3000},
		{RoundIdx: 2, ToolCallIDs: []string{"tc-r2"}, StartMs: 3000, EndMs: 0},
	}
	tasks := []TaskRecord{
		{ID: "by-call-r0", ToolCallID: "tc-r0", CreatedAt: 3500, State: TaskDone},    // 第一层：ToolCallID 优先于时间窗
		{ID: "by-time-r1", CreatedAt: 2500, State: TaskDone},                         // 第二层：CreatedAt 落入第 1 轮
		{ID: "by-start-r0", StartedAt: 500, State: TaskDone},                         // 第二层：早于首轮归首轮
		{ID: "orphan-done", State: TaskDone},                                         // 第三层：历史孤立归首轮
		{ID: "orphan-active", State: TaskRunning},                                    // 第三层：活跃孤立归末轮
		{ID: "by-call-r2", ToolCallID: "tc-r2", CreatedAt: 3100, State: TaskRunning}, // 第一层：归末轮
	}

	// 无回合窗口时全归入 RoundIdx=-1。
	noRounds := GroupTasksByRound(tasks[:2], nil)
	if len(noRounds) != 1 || noRounds[0].RoundIdx != -1 || len(noRounds[0].TaskIDs) != 2 {
		t.Fatalf("unexpected no-round grouping: %+v", noRounds)
	}

	groups := GroupTasksByRound(tasks, rounds)
	if len(groups) != 3 {
		t.Fatalf("expected 3 round groups, got %+v", groups)
	}
	if groups[0].RoundIdx != 0 || groups[0].GroupKey != "r0" || strings.Join(groups[0].TaskIDs, ",") != "by-call-r0,by-start-r0,orphan-done" {
		t.Fatalf("round 0 mismatch: %+v", groups[0])
	}
	if groups[1].RoundIdx != 1 || groups[1].GroupKey != "r1" || strings.Join(groups[1].TaskIDs, ",") != "by-time-r1" {
		t.Fatalf("round 1 mismatch: %+v", groups[1])
	}
	if groups[2].RoundIdx != 2 || groups[2].GroupKey != "r2" || strings.Join(groups[2].TaskIDs, ",") != "orphan-active,by-call-r2" {
		t.Fatalf("round 2 mismatch: %+v", groups[2])
	}
}

func TestTaskLedgerConcurrentAccess(t *testing.T) {
	ledger := NewTaskLedger()
	var subCalls atomic.Int64
	unsub := ledger.Subscribe(func(parentID string) {
		subCalls.Add(1)
		_ = ledger.ListForParent(parentID)
	})
	defer unsub()
	ledger.SetOnCancel(func(rec TaskRecord) {
		_, _ = ledger.Get(rec.ID)
	})

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			pid := fmt.Sprintf("p-%d", idx%3)
			tid := fmt.Sprintf("t-%d", idx)
			_ = ledger.UpsertMemory(TaskRecord{
				ID: tid, ParentSessionID: pid, Agent: "explore", State: TaskRunning,
			})
			_, _ = ledger.ApplyEngineEvent(EngineTaskEvent{
				ParentSessionID: pid,
				TurnID:          fmt.Sprintf("turn-%d", idx),
				Kind:            "tool_output_delta",
				ToolCallID:      fmt.Sprintf("call-%d", idx),
				ToolOutput:      "working\n",
			})
			_ = ledger.ListForParent(pid)
			_ = ledger.ListAll()
			_, _ = ledger.ResolveTask(pid, tid)
			_, _ = ledger.Cancel(tid, TaskStopAborted)
			_ = ledger.FinishEngineTurn(pid, fmt.Sprintf("turn-%d", idx), false)
		}(i)
	}
	wg.Wait()

	if subCalls.Load() == 0 {
		t.Fatal("expected concurrent subscriber callbacks")
	}
}
