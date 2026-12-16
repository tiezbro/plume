// lifecycle_changed_test.go 验证 plume.scheduled 的 OnUIMount/OnUIUnmount (surfaceID, mountSeq) 精确注销、
// 真实任务变化推送带有效 SurfaceID/MountSeq/正 Revision 的 scheduled.changed，以及 scheduled.list 绝不触发新通知的防死循环铁律。
package scheduled

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func collectScheduledChangedEvents(h *plugintest.Harness, surfaceID string) []pluginapi.UIPublishBody {
	pubs := h.PublishedUIs()
	var out []pluginapi.UIPublishBody
	for _, pub := range pubs {
		if pub.Event != eventScheduledChanged {
			continue
		}
		if surfaceID != "" && pub.SurfaceID != surfaceID {
			continue
		}
		out = append(out, pub)
	}
	return out
}

func assertValidScheduledChangedEvent(t *testing.T, pub pluginapi.UIPublishBody, wantSurfaceID string, wantMountSeq uint64, minRev uint64) {
	t.Helper()
	if pub.SurfaceID != wantSurfaceID {
		t.Fatalf("scheduled.changed SurfaceID 不匹配: got=%q want=%q", pub.SurfaceID, wantSurfaceID)
	}
	if pub.SlotID != RailPageID {
		t.Fatalf("scheduled.changed SlotID 不匹配: got=%q want=%q", pub.SlotID, RailPageID)
	}
	if pub.MountSeq != wantMountSeq {
		t.Fatalf("scheduled.changed MountSeq 不匹配: got=%d want=%d", pub.MountSeq, wantMountSeq)
	}
	if pub.Revision < minRev {
		t.Fatalf("scheduled.changed Revision 须严格递增且为正: got=%d want>=%d", pub.Revision, minRev)
	}
	if !bytes.Equal(bytes.TrimSpace(pub.Payload), []byte("{}")) {
		t.Fatalf("scheduled.changed Payload 须为 {}，got=%s", string(pub.Payload))
	}
}

func TestPageMountUnmountAndScheduledChangedNotifications(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 6, 10, 9, 30, 0, 0, loc)
	backend := newFakeWakeupsBackend(now)
	h := newTestHarness(t, now, backend, plugintest.WithSessions(pluginsdk.SessionSummary{
		ID: "sess-run-1", Title: "定时巡检", Status: "running",
	}))

	const pageSurfID = "page:plume.scheduled:scheduled"
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: pageSurfID,
		SlotID:    RailPageID,
		Kind:      pluginapi.UISlotPage,
		MountSeq:  11,
	}); err != nil {
		t.Fatalf("MountUI page(seq=11) 失败: %v", err)
	}

	// 刚挂载页面本身不发多余 scheduled.changed。
	if evs := collectScheduledChangedEvents(h, pageSurfID); len(evs) != 0 {
		t.Fatalf("MountUI 页面本身不应发出 scheduled.changed，got=%d", len(evs))
	}

	// 1. 创建任务 -> 收到第 1 条 scheduled.changed（mountSeq=11, rev>=1）。
	saveResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: pageSurfID,
		Method:    rpcMethodSave,
		Args:      json.RawMessage(`{"task":{"name":"每日构建","prompt":"跑单测","enabled":true,"kind":"daily","dailyTime":"09:00"}}`),
	})
	if err != nil {
		t.Fatalf("scheduled.save 创建失败: %v", err)
	}
	var saveData struct {
		Task pluginapi.ScheduledTask `json:"task"`
	}
	if err := json.Unmarshal(saveResp.Result, &saveData); err != nil || saveData.Task.ID == "" {
		t.Fatalf("解码创建任务失败: err=%v data=%+v", err, saveData)
	}
	taskID := saveData.Task.ID

	evs := collectScheduledChangedEvents(h, pageSurfID)
	if len(evs) != 1 {
		t.Fatalf("创建任务后期望收到 1 条 scheduled.changed，got=%d", len(evs))
	}
	assertValidScheduledChangedEvent(t, evs[0], pageSurfID, 11, 1)
	lastRev := evs[0].Revision

	// 2. 更新任务、切换启停、立即运行 -> 每次均向已挂载页面推送递增 Revision 的 scheduled.changed。
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: pageSurfID,
		Method:    rpcMethodSave,
		Args:      json.RawMessage(fmt.Sprintf(`{"task":{"id":%q,"name":"每日构建 v2","prompt":"跑单测","enabled":true,"kind":"interval","intervalMinutes":30}}`, taskID)),
	}); err != nil {
		t.Fatalf("scheduled.save 更新失败: %v", err)
	}
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: pageSurfID,
		Method:    rpcMethodSave,
		Args:      json.RawMessage(fmt.Sprintf(`{"task":{"id":%q},"toggleEnabled":false}`, taskID)),
	}); err != nil {
		t.Fatalf("scheduled.save 启停失败: %v", err)
	}
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: pageSurfID,
		Method:    rpcMethodRunNow,
		Args:      json.RawMessage(fmt.Sprintf(`{"taskId":%q}`, taskID)),
	}); err != nil {
		t.Fatalf("scheduled.run_now 失败: %v", err)
	}

	evs = collectScheduledChangedEvents(h, pageSurfID)
	if len(evs) != 4 {
		t.Fatalf("更新/启停/运行后累计期望 4 条 scheduled.changed，got=%d", len(evs))
	}
	for i := 1; i < len(evs); i++ {
		assertValidScheduledChangedEvent(t, evs[i], pageSurfID, 11, lastRev+1)
		lastRev = evs[i].Revision
	}

	// 3. 后台回合失败事件 -> 推送 scheduled.changed；随后标记单条已读 -> 再推送。
	failedTask := saveData.Task
	failedTask.LastRunAt = now.Add(time.Minute).UnixMilli()
	failedTask.LastSessionID = "sess-run-1"
	failedTask.LastStatus = pluginapi.ScheduledTaskStatusFailed
	failedTask.LastError = "exit code 1"
	failedTask.UnseenFailure = true
	backend.setTask(failedTask)

	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		EventID:   "ev-fail-notify",
		SessionID: "sess-run-1",
		TurnID:    "turn-1",
		Outcome:   pluginapi.OutcomeFailed,
	}); err != nil {
		t.Fatalf("EmitHook turn.finished 失败: %v", err)
	}
	waitForCondition(t, "turn.finished 后发出第 5 条 scheduled.changed", 2*time.Second, func() bool {
		return len(collectScheduledChangedEvents(h, pageSurfID)) >= 5
	})
	evs = collectScheduledChangedEvents(h, pageSurfID)
	assertValidScheduledChangedEvent(t, evs[len(evs)-1], pageSurfID, 11, lastRev+1)
	lastRev = evs[len(evs)-1].Revision
	beforeMarkSeen := len(evs)

	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: pageSurfID,
		Method:    rpcMethodMarkSeen,
		Args:      json.RawMessage(fmt.Sprintf(`{"taskId":%q}`, taskID)),
	}); err != nil {
		t.Fatalf("scheduled.mark_seen 失败: %v", err)
	}
	evs = collectScheduledChangedEvents(h, pageSurfID)
	if len(evs) != beforeMarkSeen+1 {
		t.Fatalf("mark_seen 后期望新增 1 条 scheduled.changed，got=%d want=%d", len(evs), beforeMarkSeen+1)
	}
	assertValidScheduledChangedEvent(t, evs[len(evs)-1], pageSurfID, 11, lastRev+1)
	lastRev = evs[len(evs)-1].Revision

	// 4. 重挂至更高序号 mountSeq=12 后，迟到的旧序号 mountSeq=11 卸载绝不得误注销新挂载！
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: pageSurfID,
		SlotID:    RailPageID,
		Kind:      pluginapi.UISlotPage,
		MountSeq:  12,
	}); err != nil {
		t.Fatalf("MountUI page(seq=12) 失败: %v", err)
	}
	if err := h.UnmountUI(pluginapi.UIUnmountBody{
		SurfaceID: pageSurfID,
		Reason:    "stale_replaced",
		MountSeq:  11,
	}); err != nil {
		t.Fatalf("UnmountUI(stale seq=11) 返回错误: %v", err)
	}

	beforeRemove := len(collectScheduledChangedEvents(h, pageSurfID))
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: pageSurfID,
		Method:    rpcMethodRemove,
		Args:      json.RawMessage(fmt.Sprintf(`{"taskId":%q}`, taskID)),
	}); err != nil {
		t.Fatalf("scheduled.remove 失败: %v", err)
	}
	evs = collectScheduledChangedEvents(h, pageSurfID)
	if len(evs) != beforeRemove+1 {
		t.Fatalf("旧序号卸载不得注销新挂载 seq=12，删除任务后应收到事件，got=%d want=%d", len(evs), beforeRemove+1)
	}
	assertValidScheduledChangedEvent(t, evs[len(evs)-1], pageSurfID, 12, lastRev+1)

	// 5. 精确按 (surfaceID, mountSeq=12) 卸载后，后续任务变更不再向该页面发送 scheduled.changed。
	if err := h.UnmountUI(pluginapi.UIUnmountBody{
		SurfaceID: pageSurfID,
		Reason:    "closed",
		MountSeq:  12,
	}); err != nil {
		t.Fatalf("UnmountUI(seq=12) 失败: %v", err)
	}
	countAfterUnmount := len(collectScheduledChangedEvents(h, pageSurfID))
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: pageSurfID,
		Method:    rpcMethodSave,
		Args:      json.RawMessage(`{"task":{"name":"卸载后新建","prompt":"hi","enabled":false,"kind":"daily","dailyTime":"10:00"}}`),
	}); err != nil {
		t.Fatalf("卸载后保存任务失败: %v", err)
	}
	if got := len(collectScheduledChangedEvents(h, pageSurfID)); got != countAfterUnmount {
		t.Fatalf("页面按 (surfaceID, mountSeq) 卸载后绝不得再收到 scheduled.changed，got=%d want=%d", got, countAfterUnmount)
	}
}

func TestScheduledListNeverTriggersChangedNotificationLoop(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 6, 10, 9, 30, 0, 0, loc)
	backend := newFakeWakeupsBackend(now, pluginapi.ScheduledTask{
		ID:        "t-1",
		Name:      "初始任务",
		Prompt:    "检查状态",
		Enabled:   true,
		Kind:      pluginapi.ScheduledTaskKindDaily,
		DailyTime: "09:00",
	})
	h := newTestHarness(t, now, backend)

	const pageSurfID = "page:plume.scheduled:loop-guard"
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: pageSurfID,
		SlotID:    RailPageID,
		Kind:      pluginapi.UISlotPage,
		MountSeq:  21,
	}); err != nil {
		t.Fatalf("MountUI 失败: %v", err)
	}

	// 即使底层数据在两次 scheduled.list 之间发生变化，scheduled.list 读取本身也绝不得发出 scheduled.changed。
	for round := 0; round < 3; round++ {
		backend.setTask(pluginapi.ScheduledTask{
			ID:        fmt.Sprintf("t-ext-%d", round),
			Name:      fmt.Sprintf("外部写入-%d", round),
			Prompt:    "check",
			Enabled:   true,
			Kind:      pluginapi.ScheduledTaskKindInterval,
			UpdatedAt: now.Add(time.Duration(round+1) * time.Minute).UnixMilli(),
		})
		if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: pageSurfID,
			Method:    rpcMethodList,
		}); err != nil {
			t.Fatalf("第 %d 轮 scheduled.list 失败: %v", round+1, err)
		}
	}
	if evs := collectScheduledChangedEvents(h, pageSurfID); len(evs) != 0 {
		t.Fatalf("scheduled.list 读取本身严禁触发 scheduled.changed（防刷新死循环），got=%d (%+v)", len(evs), evs)
	}
}

func TestOpenSessionAndMarkSeenAvoidRedundantListReads(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 6, 10, 9, 30, 0, 0, loc)
	fail1 := pluginapi.ScheduledTask{
		ID:            "t-fail-1",
		Name:          "失败巡检一",
		Prompt:        "check",
		Enabled:       true,
		Kind:          pluginapi.ScheduledTaskKindDaily,
		DailyTime:     "09:00",
		LastRunAt:     now.Add(-2 * time.Minute).UnixMilli(),
		LastSessionID: "sess-shared-fail",
		LastStatus:    pluginapi.ScheduledTaskStatusFailed,
		LastError:     "exit 1",
		UnseenFailure: true,
	}
	fail2 := pluginapi.ScheduledTask{
		ID:              "t-fail-2",
		Name:            "失败巡检二",
		Prompt:          "check",
		Enabled:         true,
		Kind:            pluginapi.ScheduledTaskKindInterval,
		IntervalMinutes: 30,
		LastRunAt:       now.Add(-time.Minute).UnixMilli(),
		LastSessionID:   "sess-shared-fail",
		LastStatus:      pluginapi.ScheduledTaskStatusFailed,
		LastError:       "exit 2",
		UnseenFailure:   true,
	}
	okTask := pluginapi.ScheduledTask{
		ID:            "t-ok-1",
		Name:          "正常巡检",
		Prompt:        "check",
		Enabled:       true,
		Kind:          pluginapi.ScheduledTaskKindDaily,
		DailyTime:     "10:00",
		LastRunAt:     now.Add(-5 * time.Minute).UnixMilli(),
		LastSessionID: "sess-ok-1",
		LastStatus:    pluginapi.ScheduledTaskStatusDone,
	}
	backend := newFakeWakeupsBackend(now, fail1, fail2, okTask)
	h := newTestHarness(t, now, backend, plugintest.WithSessions(
		pluginsdk.SessionSummary{ID: "sess-shared-fail", Title: "失败会话", Status: "failed"},
		pluginsdk.SessionSummary{ID: "sess-ok-1", Title: "正常会话", Status: "done"},
	))

	const pageA = "page:plume.scheduled:a"
	const pageB = "page:plume.scheduled:b"
	for i, sid := range []string{pageA, pageB} {
		if err := h.MountUI(pluginapi.UIMountRequest{
			SurfaceID: sid, SlotID: RailPageID, Kind: pluginapi.UISlotPage, MountSeq: uint64(i + 1),
		}); err != nil {
			t.Fatalf("MountUI %s: %v", sid, err)
		}
	}

	// 1. 打开无关普通会话（EventSessionOpened）与打开正常任务会话（scheduled.open_session）均不得触发 ListTasks。
	baseLists := backend.listCallCount()
	if err := h.EmitHook(pluginapi.HookEvent{
		Name: pluginapi.EventSessionOpened, EventID: "ev-open-unrelated", SessionID: "sess-unrelated",
	}); err != nil {
		t.Fatalf("EmitHook unrelated: %v", err)
	}
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: pageA,
		Method:    rpcMethodOpenSession,
		Args:      json.RawMessage(`{"sessionId":"sess-ok-1","taskId":"t-ok-1","gestureToken":"gt-ok-1"}`),
	}); err != nil {
		t.Fatalf("open_session ok task: %v", err)
	}
	if got := backend.listCallCount(); got != baseLists {
		t.Fatalf("打开无关会话与正常任务会话不应触发 ListTasks，before=%d after=%d", baseLists, got)
	}

	// 2. 通过 scheduled.open_session 打开共享失败会话（不传 taskId）：批量标已读且零新增 ListTasks，角标归零。
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: pageA,
		Method:    rpcMethodOpenSession,
		Args:      json.RawMessage(`{"sessionId":"sess-shared-fail","gestureToken":"gt-fail-1"}`),
	}); err != nil {
		t.Fatalf("open_session shared fail: %v", err)
	}
	if got := backend.listCallCount(); got != baseLists {
		t.Fatalf("open_session 标已读不应触发全量 ListTasks，before=%d after=%d", baseLists, got)
	}
	if cnt, ok := latestBadgeCount(h); !ok || cnt != 0 {
		t.Fatalf("共享失败会话打开后两条未看失败均应清零角标，got=(%d, %v)", cnt, ok)
	}

	// 3. 重新制造未看失败并刷新列表后，mark_seen 与 mark_all_seen 均不得触发 ListTasks；
	// 且 pageA 发起 mark_all_seen 时只通知其他已挂载页 pageB，不向 pageA 自身回弹 scheduled.changed。
	backend.setTask(fail1)
	backend.setTask(fail2)
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: pageA, Method: rpcMethodList}); err != nil {
		t.Fatalf("scheduled.list reload: %v", err)
	}
	afterReload := backend.listCallCount()

	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: pageA,
		Method:    rpcMethodMarkSeen,
		Args:      json.RawMessage(`{"taskId":"t-fail-1"}`),
	}); err != nil {
		t.Fatalf("mark_seen t-fail-1: %v", err)
	}
	if got := backend.listCallCount(); got != afterReload {
		t.Fatalf("mark_seen 不应触发全量 ListTasks，before=%d after=%d", afterReload, got)
	}

	beforeMarkAllA := len(collectScheduledChangedEvents(h, pageA))
	beforeMarkAllB := len(collectScheduledChangedEvents(h, pageB))
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: pageA,
		Method:    rpcMethodMarkAllSeen,
	}); err != nil {
		t.Fatalf("mark_all_seen: %v", err)
	}
	if got := backend.listCallCount(); got != afterReload {
		t.Fatalf("mark_all_seen 不应触发全量 ListTasks，before=%d after=%d", afterReload, got)
	}
	if gotA := len(collectScheduledChangedEvents(h, pageA)); gotA != beforeMarkAllA {
		t.Fatalf("pageA 发起 mark_all_seen 不应向自身回弹 scheduled.changed，before=%d after=%d", beforeMarkAllA, gotA)
	}
	if gotB := len(collectScheduledChangedEvents(h, pageB)); gotB != beforeMarkAllB+1 {
		t.Fatalf("其他已挂载页 pageB 仍应收到 scheduled.changed，before=%d after=%d", beforeMarkAllB, gotB)
	}

	// 4. 打开失败会话（EventSessionOpened 钩子）触发原地标已读、角标归零且零新增 ListTasks。
	backend.setTask(fail1)
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: pageA, Method: rpcMethodList}); err != nil {
		t.Fatalf("scheduled.list reload for hook: %v", err)
	}
	beforeHookOpen := backend.listCallCount()
	if err := h.EmitHook(pluginapi.HookEvent{
		Name: pluginapi.EventSessionOpened, EventID: "ev-open-fail-zero-list", SessionID: "sess-shared-fail",
	}); err != nil {
		t.Fatalf("EmitHook fail session opened: %v", err)
	}
	waitForCondition(t, "EventSessionOpened 原地清零角标", 2*time.Second, func() bool {
		cnt, ok := latestBadgeCount(h)
		return ok && cnt == 0
	})
	if got := backend.listCallCount(); got != beforeHookOpen {
		t.Fatalf("失败会话触发 EventSessionOpened 不应触发全量 ListTasks，before=%d after=%d", beforeHookOpen, got)
	}

	// 5. scheduled.save 传 markSeen / markAllSeen 同样走本地收口，零新增 ListTasks。
	backend.setTask(fail1)
	backend.setTask(fail2)
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: pageA, Method: rpcMethodList}); err != nil {
		t.Fatalf("scheduled.list reload for save-mark: %v", err)
	}
	beforeSaveMark := backend.listCallCount()
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: pageA,
		Method:    rpcMethodSave,
		Args:      json.RawMessage(`{"task":{"id":"t-fail-1"},"markSeen":true}`),
	}); err != nil {
		t.Fatalf("scheduled.save(markSeen): %v", err)
	}
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: pageA,
		Method:    rpcMethodSave,
		Args:      json.RawMessage(`{"markAllSeen":true}`),
	}); err != nil {
		t.Fatalf("scheduled.save(markAllSeen): %v", err)
	}
	if got := backend.listCallCount(); got != beforeSaveMark {
		t.Fatalf("scheduled.save(markSeen/markAllSeen) 不应触发全量 ListTasks，before=%d after=%d", beforeSaveMark, got)
	}

	// 6. 共享会话传入非失败任务 taskId 调 scheduled.open_session 时，仍把共享该会话的未看失败任务标已读且零 ListTasks。
	okShared := okTask
	okShared.ID = "t-ok-shared"
	okShared.LastSessionID = "sess-shared-fail"
	backend.setTask(okShared)
	backend.setTask(fail2)
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: pageA, Method: rpcMethodList}); err != nil {
		t.Fatalf("scheduled.list reload for shared open: %v", err)
	}
	beforeSharedOpen := backend.listCallCount()
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: pageA,
		Method:    rpcMethodOpenSession,
		Args:      json.RawMessage(`{"sessionId":"sess-shared-fail","taskId":"t-ok-shared","gestureToken":"gt-shared-1"}`),
	}); err != nil {
		t.Fatalf("open_session with non-failing sibling taskId: %v", err)
	}
	if got := backend.listCallCount(); got != beforeSharedOpen {
		t.Fatalf("open_session 共享会话标已读不应触发 ListTasks，before=%d after=%d", beforeSharedOpen, got)
	}
	if cnt, ok := latestBadgeCount(h); !ok || cnt != 0 {
		t.Fatalf("共享会话打开后同会话未看失败应归零角标，got=(%d, %v)", cnt, ok)
	}
}

func TestMarkAllSeenRefreshesWhenStartupSnapshotNotLoaded(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 6, 10, 9, 30, 0, 0, loc)
	existing := pluginapi.ScheduledTask{
		ID:        "t-live-1",
		Name:      "线上巡检",
		Prompt:    "check",
		Enabled:   true,
		Kind:      pluginapi.ScheduledTaskKindDaily,
		DailyTime: "09:00",
	}
	backend := newFakeWakeupsBackend(now, existing)
	backend.failNextLists = 1 // 模拟启动期首拉失败，插件本地处于未加载空快照状态。
	h := newTestHarness(t, now, backend)

	resp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: RailPageID,
		Method:    rpcMethodMarkAllSeen,
	})
	if err != nil {
		t.Fatalf("mark_all_seen after startup list failure: %v", err)
	}
	var out struct {
		Tasks []pluginapi.ScheduledTask `json:"tasks"`
	}
	if err := json.Unmarshal(resp.Result, &out); err != nil {
		t.Fatalf("unmarshal mark_all_seen resp: %v", err)
	}
	if len(out.Tasks) != 1 || out.Tasks[0].ID != existing.ID {
		t.Fatalf("启动未加载快照时 mark_all_seen 必须回退刷新返回真实任务列表，got=%+v", out.Tasks)
	}
}
