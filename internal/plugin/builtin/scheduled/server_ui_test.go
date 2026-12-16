// server_ui_test.go 验证 SlotComposerAbove 失败提示条与清空、HostActionSetBadge 同步、
// Cmd+K 命令执行、生命周期事件驱动刷新、中英语言切换以及外部发行身份 ContractSpec 端到端运行。
package scheduled

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestComposerAboveAlertDismissLookAndBadgeSync(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 6, 10, 10, 0, 0, 0, loc)
	older := pluginapi.ScheduledTask{
		ID:            "t-old",
		Name:          "旧失败任务",
		Prompt:        "p1",
		Enabled:       true,
		Kind:          pluginapi.ScheduledTaskKindDaily,
		DailyTime:     "08:00",
		LastRunAt:     now.Add(-2 * time.Hour).UnixMilli(),
		LastSessionID: "sess-old",
		LastStatus:    pluginapi.ScheduledTaskStatusFailed,
		LastError:     "timeout",
		UnseenFailure: true,
	}
	latest := pluginapi.ScheduledTask{
		ID:              "t-new",
		Name:            "新失败任务",
		Prompt:          "p2",
		Enabled:         true,
		Kind:            pluginapi.ScheduledTaskKindInterval,
		IntervalMinutes: 30,
		LastRunAt:       now.Add(-5 * time.Minute).UnixMilli(),
		LastSessionID:   "sess-new",
		LastStatus:      pluginapi.ScheduledTaskStatusFailed,
		LastError:       "model rate limit",
		UnseenFailure:   true,
	}
	backend := newFakeWakeupsBackend(now, older, latest)
	h := newTestHarness(t, now, backend)

	// 1. 挂载 SlotComposerAbove，验证最近失败摘要、其余失败计数与角标为 2
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: AlertSlotID,
		SlotID:    AlertSlotID,
		Kind:      pluginapi.UISlotComposerAbove,
	}); err != nil {
		t.Fatalf("MountUI composer_above 失败: %v", err)
	}
	alertDoc, ok := latestDocBySlot(t, h, uischema.SlotComposerAbove)
	if !ok || alertDoc.Disabled {
		t.Fatalf("存在 2 个未看失败时 composer_above 应处于活跃展示状态: ok=%v doc=%+v", ok, alertDoc)
	}
	if alertDoc.Badge != "2" || !docContainsText(alertDoc, "新失败任务") || !docContainsText(alertDoc, "model rate limit") || !docContainsText(alertDoc, "另有 1 个失败") {
		t.Fatalf("composer_above 提醒文案异常: %+v", alertDoc)
	}
	if cnt, ok := latestBadgeCount(h); !ok || cnt != 2 {
		t.Fatalf("角标应同步为 2，got=(%d, %v)", cnt, ok)
	}

	// 2. 点击「知道了」清空 SlotComposerAbove（Disabled=true、无 Nodes）且角标归零
	dismissEv, _ := json.Marshal(uischema.ActionEvent{
		DocumentID: AlertSlotID,
		Slot:       uischema.SlotComposerAbove,
		Revision:   1,
		ActionID:   actionAlertDismiss,
	})
	if err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: AlertSlotID,
		ActionID:  actionAlertDismiss,
		Payload:   dismissEv,
	}); err != nil {
		t.Fatalf("点击「知道了」失败: %v", err)
	}
	alertDoc, ok = latestDocBySlot(t, h, uischema.SlotComposerAbove)
	if !ok || !alertDoc.Disabled || len(alertDoc.Nodes) != 0 {
		t.Fatalf("点击「知道了」后 composer_above 应发布 Disabled=true 且空 Nodes 清空文档，got=%+v", alertDoc)
	}
	if cnt, ok := latestBadgeCount(h); !ok || cnt != 0 {
		t.Fatalf("点击「知道了」后角标应归零，got=(%d, %v)", cnt, ok)
	}

	// 3. 重新注入未看失败，测试「查看」缺失 gestureToken 拒绝、携带 gestureToken 导航并传递 focusTaskId
	backend.setTask(latest)
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: AlertSlotID,
		SlotID:    AlertSlotID,
		Kind:      pluginapi.UISlotComposerAbove,
	}); err != nil {
		t.Fatalf("重新挂载 composer_above 失败: %v", err)
	}
	badLookEv, _ := json.Marshal(uischema.ActionEvent{
		DocumentID: AlertSlotID,
		Slot:       uischema.SlotComposerAbove,
		Revision:   2,
		ActionID:   actionAlertLook,
	})
	if err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: AlertSlotID,
		ActionID:  actionAlertLook,
		Payload:   badLookEv,
	}); err == nil {
		t.Fatal("缺少 gestureToken 的「查看」操作必须返回错误")
	}

	lookEv, _ := json.Marshal(uischema.ActionEvent{
		DocumentID:   AlertSlotID,
		Slot:         uischema.SlotComposerAbove,
		Revision:     2,
		ActionID:     actionAlertLook,
		GestureToken: "ui:2:1",
	})
	if err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: AlertSlotID,
		ActionID:  actionAlertLook,
		Payload:   lookEv,
	}); err != nil {
		t.Fatalf("带手势令牌点击「查看」失败: %v", err)
	}
	alertDoc, _ = latestDocBySlot(t, h, uischema.SlotComposerAbove)
	if !alertDoc.Disabled {
		t.Fatalf("点击「查看」后提醒条应清空，got=%+v", alertDoc)
	}
	foundNav := false
	for _, act := range h.HostActions() {
		if act.Kind == uischema.HostActionOpenPanel && act.Target == RailPageID && act.GestureToken == "ui:2:1" {
			if act.Payload["focusTaskId"] == "t-new" {
				foundNav = true
			}
		}
	}
	if !foundNav {
		t.Fatalf("期望「查看」触发 HostActionOpenPanel(scheduled, focusTaskId=t-new)，actions=%+v", h.HostActions())
	}

	listResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: RailPageID, Method: rpcMethodList})
	if err != nil {
		t.Fatalf("scheduled.list 失败: %v", err)
	}
	var listData listRPCResponse
	if err := json.Unmarshal(listResp.Result, &listData); err != nil || listData.FocusTaskID != "t-new" {
		t.Fatalf("期望 scheduled.list 透传 focusTaskId=t-new，got=%+v err=%v", listData, err)
	}
}

func TestCmdKCommandsHookEventsAndLocaleSwitch(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 6, 10, 9, 15, 0, 0, loc)
	dueTask := pluginapi.ScheduledTask{
		ID:        "t-due",
		Name:      "每日构建",
		Prompt:    "跑构建测试",
		Enabled:   true,
		Kind:      pluginapi.ScheduledTaskKindDaily,
		DailyTime: "09:00",
		CreatedAt: time.Date(2026, 6, 10, 8, 0, 0, 0, loc).UnixMilli(),
	}
	backend := newFakeWakeupsBackend(now, dueTask)
	backend.markDue("t-due")
	h := newTestHarness(t, now, backend)

	// 1. Cmd+K 命令列举（中文）
	cmdList, err := h.ListCommands()
	if err != nil {
		t.Fatalf("ListCommands 失败: %v", err)
	}
	if len(cmdList.Commands) != 2 || cmdList.Commands[0].Name != cmdOpenPage || cmdList.Commands[1].Name != cmdCheckDue {
		t.Fatalf("Cmd+K 命令列表异常: %+v", cmdList.Commands)
	}
	if cmdList.Commands[0].Title != "定时任务" || !strings.Contains(cmdList.Commands[0].Description, "已启用 1 / 共 1 项") {
		t.Fatalf("中文命令文案异常: %+v", cmdList.Commands[0])
	}

	// 2. 执行「定时任务（打开独立页）」与「立即检查定时任务」命令
	openRes, err := h.ExecCommand(pluginapi.CommandExecRequest{Command: cmdOpenPage, Prefix: "/"})
	if err != nil || !openRes.Handled {
		t.Fatalf("执行 /scheduled 失败: res=%+v err=%v", openRes, err)
	}
	var openPayload struct {
		Action string `json:"action"`
		PageID string `json:"pageId"`
	}
	if err := json.Unmarshal(openRes.Data, &openPayload); err != nil {
		t.Fatalf("解码 /scheduled 响应 Data 失败: %v (raw=%s)", err, string(openRes.Data))
	}
	if openPayload.Action != actionOpenPage || openPayload.PageID != RailPageID {
		t.Fatalf("期望 /scheduled 返回 open_page/scheduled，got=%+v", openPayload)
	}
	for _, act := range h.HostActions() {
		if act.Kind == uischema.HostActionOpenPanel && act.Target == RailPageID {
			t.Fatalf("/scheduled 命令不得在无交互手势令牌时发送 HostActionOpenPanel，actions=%+v", h.HostActions())
		}
	}

	checkRes, err := h.ExecCommand(pluginapi.CommandExecRequest{Command: cmdCheckDue, Prefix: "/"})
	if err != nil || !checkRes.Handled || !strings.Contains(checkRes.Output, "已触发 1 个到期定时任务") {
		t.Fatalf("执行 /scheduled-check 异常: res=%+v err=%v", checkRes, err)
	}
	foundCheckNotify := false
	for _, act := range h.HostActions() {
		if act.Kind == uischema.HostActionNotify {
			if title, _ := act.Payload["title"].(string); strings.Contains(title, "已触发 1 个到期定时任务") {
				foundCheckNotify = true
			}
		}
	}
	if !foundCheckNotify {
		t.Fatalf("期望 /scheduled-check 发送 HostActionNotify 通知，actions=%+v", h.HostActions())
	}

	// 3. 派发 turn.finished 失败事件：同步更新提醒条、角标并发送失败 Notify
	failedAfterTurn := dueTask
	failedAfterTurn.LastRunAt = now.Add(time.Minute).UnixMilli()
	failedAfterTurn.LastSessionID = "sess-due-1"
	failedAfterTurn.LastStatus = pluginapi.ScheduledTaskStatusFailed
	failedAfterTurn.LastError = "build failed"
	failedAfterTurn.UnseenFailure = true
	backend.setTask(failedAfterTurn)

	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		EventID:   "ev-turn-fail",
		SessionID: "sess-due-1",
		TurnID:    "turn-1",
		Outcome:   pluginapi.OutcomeFailed,
	}); err != nil {
		t.Fatalf("EmitHook turn.finished 失败: %v", err)
	}
	waitForCondition(t, "turn.finished 同步失败提醒、角标与 Notify", 2*time.Second, func() bool {
		cnt, ok := latestBadgeCount(h)
		if !ok || cnt != 1 {
			return false
		}
		for _, act := range h.HostActions() {
			if act.Kind == uischema.HostActionNotify && act.Payload["type"] == "error" {
				if body, _ := act.Payload["body"].(string); strings.Contains(body, "build failed") {
					return true
				}
			}
		}
		return false
	})

	// 4. 派发 session.opened 打开该失败会话：自动标为已看并清空提醒条与角标
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventSessionOpened,
		EventID:   "ev-open-fail-sess",
		SessionID: "sess-due-1",
	}); err != nil {
		t.Fatalf("EmitHook session.opened 失败: %v", err)
	}
	waitForCondition(t, "session.opened 自动标为已看并归零角标", 2*time.Second, func() bool {
		cnt, ok := latestBadgeCount(h)
		if !ok || cnt != 0 {
			return false
		}
		doc, ok := latestDocBySlot(t, h, uischema.SlotComposerAbove)
		return ok && doc.Disabled
	})

	// 5. 派发 session.deleted 正常刷新
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventSessionDeleted,
		EventID:   "ev-del-sess",
		SessionID: "sess-due-1",
	}); err != nil {
		t.Fatalf("EmitHook session.deleted 失败: %v", err)
	}

	// 6. 切换语言至英文，验证 native_settings 与 Cmd+K 立即切换为英文
	if err := h.EmitStateSync(pluginapi.StateSyncBody{
		Scope: pluginapi.StateScopeLocale,
		Data:  json.RawMessage(`{"locale":"en"}`),
	}); err != nil {
		t.Fatalf("EmitStateSync locale 失败: %v", err)
	}
	waitForCondition(t, "语言切换为英文并重推 native_settings", 2*time.Second, func() bool {
		doc, ok := latestDocBySlot(t, h, uischema.SlotNativeSettings)
		return ok && doc.Title == "Scheduled Tasks" && docContainsText(doc, "Total tasks 1") && docContainsText(doc, "Open Scheduled Tasks")
	})

	enCmds, err := h.ListCommands()
	if err != nil {
		t.Fatalf("英文 ListCommands 失败: %v", err)
	}
	if len(enCmds.Commands) != 2 || enCmds.Commands[0].Title != "Scheduled Tasks" || enCmds.Commands[1].Title != "Check Scheduled Tasks Now" {
		t.Fatalf("英文 Cmd+K 命令文案异常: %+v", enCmds.Commands)
	}
}

func TestExternalIdentityServerHandshakeAndSettingsAction(t *testing.T) {
	now := time.Date(2026, 6, 10, 11, 0, 0, 0, time.UTC)
	backend := newFakeWakeupsBackend(now)
	extID := pluginapi.Identity{
		ID:      "vendor.scheduled",
		Version: "2.3.0",
		API:     pluginapi.V2_2Range,
	}
	srv, manifest := NewServer(extID)
	if manifest.ID != extID.ID {
		t.Fatalf("期望外部身份 %q，got=%q", extID.ID, manifest.ID)
	}
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(
			pluginapi.CapWakeupsSchedule,
			pluginapi.CapSessionsRead,
			pluginapi.CapUIPublish,
			pluginapi.CapUIHostAction,
		),
		plugintest.WithCapabilityHandler(pluginapi.CapWakeupsSchedule, backend.handle),
	)
	if h.Hello().PluginID != extID.ID || h.Hello().PluginVersion != extID.Version {
		t.Fatalf("握手返回身份未透传外部发行身份: %+v", h.Hello())
	}

	// 验证设置页「打开定时任务」按钮点击带手势令牌触发 HostActionOpenPanel(scheduled)
	openEv, _ := json.Marshal(uischema.ActionEvent{
		DocumentID:   SettingsSlotID,
		Slot:         uischema.SlotNativeSettings,
		Revision:     1,
		ActionID:     actionOpenPage,
		GestureToken: "ui:1:9",
	})
	if err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: SettingsSlotID,
		ActionID:  actionOpenPage,
		Payload:   openEv,
	}); err != nil {
		t.Fatalf("点击设置页打开按钮失败: %v", err)
	}
	foundOpen := false
	for _, act := range h.HostActions() {
		if act.Kind == uischema.HostActionOpenPanel && act.Target == RailPageID && act.GestureToken == "ui:1:9" {
			foundOpen = true
		}
	}
	if !foundOpen {
		t.Fatalf("期望触发 HostActionOpenPanel(scheduled)，actions=%+v", h.HostActions())
	}
}

func TestScheduledHostSessionStatusesFocusInvokeAndCompactAlertDoc(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 6, 10, 10, 0, 0, 0, loc)
	tWait := pluginapi.ScheduledTask{
		ID: "t-wait", Name: "等待审批任务", Prompt: "p", Enabled: true,
		Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "09:00",
		LastRunAt: now.Add(-5 * time.Minute).UnixMilli(), LastSessionID: "sess-over-200-wait",
		LastStatus: pluginapi.ScheduledTaskStatusRunning,
	}
	tDone := pluginapi.ScheduledTask{
		ID: "t-done", Name: "超200已完成", Prompt: "p", Enabled: true,
		Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "08:00",
		LastRunAt: now.Add(-2 * time.Hour).UnixMilli(), LastSessionID: "sess-over-200-done",
		LastStatus: pluginapi.ScheduledTaskStatusFailed, LastError: "err", UnseenFailure: true,
	}
	backend := newFakeWakeupsBackend(now, tWait, tDone)
	backend.sessionStatuses = map[string]pluginapi.ScheduledTaskSessionStatus{
		"sess-over-200-wait": {Exists: true, Running: true, WaitingApproval: true},
		"sess-over-200-done": {Exists: true, Running: false, WaitingApproval: false},
	}
	// 故意不向 Sessions().List() 注册任何会话，模拟超出 200 条分页窗口的场景。
	h := newTestHarness(t, now, backend)

	// 1. scheduled.list 优先采用宿主精确投影，还原 waiting_approval 与超 200 条存在态。
	listResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: RailPageID, Method: rpcMethodList})
	if err != nil {
		t.Fatalf("scheduled.list 失败: %v", err)
	}
	var listData listRPCResponse
	if err := json.Unmarshal(listResp.Result, &listData); err != nil {
		t.Fatalf("解码 scheduled.list 失败: %v", err)
	}
	waitSnap := listData.SessionStatus["sess-over-200-wait"]
	if !waitSnap.Exists || waitSnap.Status != "waiting_approval" {
		t.Fatalf("等待审批态应由宿主投影直接映射为 waiting_approval，got=%+v", waitSnap)
	}
	doneSnap := listData.SessionStatus["sess-over-200-done"]
	if !doneSnap.Exists || doneSnap.Status != "" {
		t.Fatalf("超 200 分页非运行会话应由宿主投影确认 Exists=true 且状态为空，got=%+v", doneSnap)
	}

	// 2. 挂载独立页后通过 slot.invoke(actionId="focus") 透传 focusTaskId 到 scheduled.changed 载荷。
	const surfID = "page:plume.scheduled:focus-test"
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: surfID, SlotID: RailPageID, Kind: pluginapi.UISlotPage, MountSeq: 1,
	}); err != nil {
		t.Fatalf("MountUI page 失败: %v", err)
	}
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: RailPageID,
		Method:    rpcMethodSlotInvoke,
		Args:      json.RawMessage(`{"actionId":"focus","payload":{"focusTaskId":"t-done"}}`),
	}); err != nil {
		t.Fatalf("slot.invoke focus 失败: %v", err)
	}
	var foundFocus bool
	for _, pub := range h.PublishedUIs() {
		if pub.Event != eventScheduledChanged || pub.SurfaceID != surfID {
			continue
		}
		var payload struct {
			FocusTaskID string `json:"focusTaskId"`
		}
		if json.Unmarshal(pub.Payload, &payload) == nil && payload.FocusTaskID == "t-done" {
			foundFocus = true
		}
	}
	if !foundFocus {
		t.Fatalf("slot.invoke focus 应向已挂载独立页广播带 focusTaskId=t-done 的 scheduled.changed")
	}

	// 3. 失败提醒条为紧凑单行结构：无大标题、时钟图标、Wrap=false。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: AlertSlotID, SlotID: AlertSlotID, Kind: pluginapi.UISlotComposerAbove,
	}); err != nil {
		t.Fatalf("MountUI composer_above 失败: %v", err)
	}
	alertDoc, ok := latestDocBySlot(t, h, uischema.SlotComposerAbove)
	if !ok || alertDoc.Disabled || alertDoc.Title != "" || alertDoc.Icon != "clock" || len(alertDoc.Nodes) != 1 || alertDoc.Nodes[0].Wrap {
		t.Fatalf("失败提醒条应为紧凑单行结构(Title=\"\", Icon=\"clock\", Wrap=false)，got=%+v", alertDoc)
	}
}
