// collab_subsessions_test.go 验证 child_session 原生视图状态、sessions.subsession 与 parent.enqueue 常量及全部 DTO JSON 往返契约。
package pluginapi

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/internal/strictjson"
)

func TestCollabSubsessionsConstantsAndManifestCompat(t *testing.T) {
	if CapSessionsSubsession != "sessions.subsession" || !ValidCapability(CapSessionsSubsession) {
		t.Fatalf("unexpected CapSessionsSubsession: %q", CapSessionsSubsession)
	}
	if CapParentEnqueue != "parent.enqueue" || !ValidCapability(CapParentEnqueue) {
		t.Fatalf("unexpected CapParentEnqueue: %q", CapParentEnqueue)
	}

	gotSubActions := []string{
		SubsessionActionLaunch,
		SubsessionActionStart,
		SubsessionActionWait,
		SubsessionActionReport,
		SubsessionActionRegisterTask,
		SubsessionActionUpdateTask,
		SubsessionActionGetTask,
		SubsessionActionListTasks,
		SubsessionActionCancelTask,
		SubsessionActionListTools,
	}
	wantSubActions := []string{
		"launch", "start", "wait", "report",
		"register_task", "update_task", "get_task", "list_tasks", "cancel_task", "list_tools",
	}
	if !reflect.DeepEqual(gotSubActions, wantSubActions) {
		t.Fatalf("subsession actions mismatch: got=%v want=%v", gotSubActions, wantSubActions)
	}

	gotParentActions := []string{
		ParentEnqueueActionEnqueue,
		ParentEnqueueActionSend,
		ParentEnqueueActionSteer,
		ParentEnqueueActionClear,
		ParentEnqueueActionList,
	}
	wantParentActions := []string{"enqueue", "send", "steer", "clear", "list"}
	if !reflect.DeepEqual(gotParentActions, wantParentActions) {
		t.Fatalf("parent enqueue actions mismatch: got=%v want=%v", gotParentActions, wantParentActions)
	}

	states := []CollabTaskState{
		CollabTaskStateQueued,
		CollabTaskStateRunning,
		CollabTaskStateDone,
		CollabTaskStateFailed,
		CollabTaskStateStopped,
	}
	for _, st := range states {
		if !ValidCollabTaskState(st) {
			t.Fatalf("expected valid CollabTaskState %q", st)
		}
	}
	if ValidCollabTaskState("unknown") {
		t.Fatalf("expected invalid CollabTaskState for unknown")
	}
	if !CollabTaskStateQueued.IsActive() || !CollabTaskStateRunning.IsActive() || CollabTaskStateDone.IsActive() {
		t.Fatalf("unexpected IsActive results")
	}
	if CollabTaskStateRunning.IsTerminal() || !CollabTaskStateDone.IsTerminal() ||
		!CollabTaskStateFailed.IsTerminal() || !CollabTaskStateStopped.IsTerminal() {
		t.Fatalf("unexpected IsTerminal results")
	}

	origins := []CollabTaskOrigin{
		CollabTaskOriginLocal,
		CollabTaskOriginProviderNative,
		CollabTaskOriginSideChat,
		CollabTaskOriginSpawn,
	}
	for _, o := range origins {
		if !ValidCollabTaskOrigin(o) {
			t.Fatalf("expected valid CollabTaskOrigin %q", o)
		}
	}
	if ValidCollabTaskOrigin("custom") {
		t.Fatalf("expected invalid CollabTaskOrigin for custom")
	}

	for _, mode := range []string{ParentDeliverModeEnqueue, ParentDeliverModeSend, ParentDeliverModeSteer} {
		if !ValidParentDeliverMode(mode) {
			t.Fatalf("expected valid ParentDeliverMode %q", mode)
		}
	}
	if ValidParentDeliverMode("drop") {
		t.Fatalf("expected invalid ParentDeliverMode for drop")
	}

	m := baseManifestForSlotTest([]UISlotDecl{{
		Kind:         UISlotPanel,
		ID:           "child_panel",
		Title:        "Child Panel",
		Presentation: PresentationHTML,
		Entry:        "ui/child.html",
	}})
	m.UIAssets = []AssetDigest{{Path: "ui/child.html", SHA256: strings.Repeat("b", 64)}}
	m.Capabilities = []CapabilityGrant{
		{Name: CapSessionsSubsession, Reason: "orchestrate child sessions and tasks"},
		{Name: CapParentEnqueue, Reason: "enqueue traceable follow-ups to parent session"},
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	if _, err := ParseManifest(raw); err != nil {
		t.Fatalf("ParseManifest failed: %v", err)
	}

	badRaw := `{"manifestVersion":2,"id":"com.acme.child","version":"1.0.0","displayName":"Child","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + strings.Repeat("a", 64) + `"}},"uiSlots":[{"kind":"panel","id":"child_panel","presentation":"host_native","nativeView":"child_session"}]}`
	if _, err := ParseManifest([]byte(badRaw)); err == nil {
		t.Fatal("expected retired host_native/child_session rejected")
	}

	schemaBytes, err := os.ReadFile("manifest-v2.schema.json")
	if err != nil {
		t.Fatalf("read manifest-v2.schema.json: %v", err)
	}
	if _, err := strictjson.Parse(schemaBytes, 24); err != nil {
		t.Fatalf("manifest-v2.schema.json invalid strict JSON: %v", err)
	}
	schemaText := string(schemaBytes)
	for _, token := range []string{`"sessions.subsession"`, `"parent.enqueue"`} {
		if !strings.Contains(schemaText, token) {
			t.Fatalf("manifest-v2.schema.json missing %s", token)
		}
	}
	if strings.Contains(schemaText, `"child_session"`) {
		t.Fatal("manifest-v2.schema.json must not contain retired child_session nativeView")
	}
}

func TestChildSessionViewStateJSONRoundtrip(t *testing.T) {
	// 覆盖多标签侧聊与无子会话（provider_native）只读详情两种代表形态，确保零 PluginID 字段且无损往返。
	tabsState := ChildSessionViewState{
		Mode:               ChildSessionModeTabs,
		PaneID:             "pane-tabs-1",
		ParentSessionID:    "parent-1",
		SessionID:          "side-2",
		Title:              "侧边探讨",
		Subtitle:           "关联主会话",
		Icon:               "messages-square",
		SteerMode:          false,
		ReadOnly:           false,
		ReadOnlyModelBadge: false,
		Popout:             true,
		Placeholder:        "向侧边会话提问…",
		ClaimApprovals:     true,
		ClaimOwner:         "panel-slot-1",
		ActiveTabID:        "tab-2",
		AllowAddTab:        true,
		AddTabActionID:     "tab.add",
		SelectTabActionID:  "tab.select",
		CloseTabActionID:   "tab.close",
		Tabs: []ChildSessionTabItem{{
			ID:              "tab-2",
			SessionID:       "side-2",
			Title:           "边界分析",
			State:           CollabTaskStateRunning,
			Unread:          true,
			WaitingApproval: true,
			Closable:        true,
			Badges:          []ChildSessionBadge{{ID: "b1", Label: "待审批", Tone: "warning", Icon: "shield"}},
		}},
		Badges: []ChildSessionBadge{{ID: "m1", Label: "Plan", Tone: "info", Tooltip: "Plan mode"}},
		HeaderActions: []ChildSessionAction{{
			ID:      "dispatch_parent",
			Label:   "派单至主会话",
			Icon:    "send",
			Tone:    "primary",
			Tooltip: "写入父会话排队条",
		}},
		TopBanners: []ChildSessionBanner{{
			ID:    "top-1",
			Tone:  "info",
			Title: "上下文已关联",
			Text:  "当前侧聊只读父会话最近消息",
		}},
		AboveComposerBanners: []ChildSessionBanner{{
			ID:        "queue-1",
			Tone:      "warning",
			Text:      "主会话排队中（1 项）",
			DismissID: "dismiss-queue-1",
			Actions:   []ChildSessionAction{{ID: "cancel_queue", Label: "撤回", Tone: "danger", Confirm: "确认撤回？"}},
		}},
		EmptyTitle:       "尚无子会话",
		EmptyDescription: "划选对话文本或点击新建开始探讨",
		EmptyActions:     []ChildSessionAction{{ID: "new_tab", Label: "新建标签", Tone: "primary"}},
		UpdatedAtUnixMs:  1700001000123,
	}

	raw, err := json.Marshal(tabsState)
	if err != nil {
		t.Fatalf("marshal ChildSessionViewState(tabs): %v", err)
	}
	for _, key := range []string{
		"mode", "paneId", "parentSessionId", "sessionId", "claimApprovals",
		"tabs", "activeTabId", "badges", "headerActions", "topBanners", "aboveComposerBanners",
	} {
		if !strings.Contains(string(raw), `"`+key+`"`) {
			t.Fatalf("ChildSessionViewState missing key %q: %s", key, string(raw))
		}
	}
	if strings.Contains(string(raw), `"viewKind"`) {
		t.Fatalf("ChildSessionViewState must not emit retired viewKind: %s", string(raw))
	}
	var gotTabs ChildSessionViewState
	if err := json.Unmarshal(raw, &gotTabs); err != nil {
		t.Fatalf("unmarshal ChildSessionViewState(tabs): %v", err)
	}
	if !reflect.DeepEqual(gotTabs, tabsState) {
		t.Fatalf("ChildSessionViewState(tabs) mismatch:\ngot:  %+v\nwant: %+v", gotTabs, tabsState)
	}

	nativeDetail := ChildSessionViewState{
		Mode:             ChildSessionModeReadOnlyDetail,
		ParentSessionID:  "parent-1",
		TaskID:           "ns-a1b2c3",
		Title:            "外部代码审查",
		State:            CollabTaskStateRunning,
		Origin:           CollabTaskOriginProviderNative,
		Provider:         "codex",
		MascotState:      "writing",
		ReadOnly:         true,
		ComposerDisabled: true,
		Prompt:           "检查 diff 中的竞态风险",
		CurrentActivity:  "reading pkg/pluginapi/collab_subsessions.go",
		ActivityLog:      []string{"started review", "scanned 4 files"},
		ResultText:       "发现 0 处阻塞问题",
		Yielded:          json.RawMessage(`{"score":100}`),
		YieldWarnings:    []string{"partial context"},
	}
	rawDetail, err := json.Marshal(nativeDetail)
	if err != nil {
		t.Fatalf("marshal ChildSessionViewState(readonly_detail): %v", err)
	}
	var gotDetail ChildSessionViewState
	if err := json.Unmarshal(rawDetail, &gotDetail); err != nil {
		t.Fatalf("unmarshal ChildSessionViewState(readonly_detail): %v", err)
	}
	if gotDetail.SessionID != "" || gotDetail.Origin != CollabTaskOriginProviderNative ||
		!reflect.DeepEqual(gotDetail.ActivityLog, nativeDetail.ActivityLog) ||
		string(gotDetail.Yielded) != `{"score":100}` {
		t.Fatalf("ChildSessionViewState(readonly_detail) mismatch: %+v", gotDetail)
	}
}

func TestSubsessionAndTaskDTOJSONRoundtrip(t *testing.T) {
	reported := true
	nativeTask := CollabTaskSnapshot{
		ID:              "ns-dead01",
		ParentSessionID: "parent-1",
		ChildSessionID:  "",
		ToolCallID:      "tc-1",
		Owner:           "plume.subagents",
		Origin:          CollabTaskOriginProviderNative,
		Agent:           "reviewer",
		Description:     "审查权限边界",
		Prompt:          "核对全部 capability 校验",
		CWD:             "/workspace/repo",
		Model:           "codex-5",
		Thinking:        "high",
		PinModel:        true,
		State:           CollabTaskStateDone,
		StopReason:      "done",
		ResultText:      "已核验通过",
		Yielded:         json.RawMessage(`{"ok":true}`),
		YieldWarnings:   []string{"warn-1"},
		Resumable:       false,
		Reported:        &reported,
		ResumedCount:    1,
		Provider:        "codex",
		NativeID:        "agent-77",
		NativeTurnID:    "turn-9",
		CurrentActivity: "completed",
		ToolCallCount:   6,
		ActivityLog:     []string{"step 1", "step 2"},
		CreatedAt:       1700000100,
		StartedAt:       1700000105,
		UpdatedAt:       1700000120,
		FinishedAt:      1700000120,
	}
	if !nativeTask.IsProviderNative() {
		t.Fatalf("expected IsProviderNative() == true")
	}

	rawTask, err := json.Marshal(nativeTask)
	if err != nil {
		t.Fatalf("marshal CollabTaskSnapshot: %v", err)
	}
	if strings.Contains(string(rawTask), `"childSessionId"`) {
		t.Fatalf("empty childSessionId should be omitted for provider_native task: %s", string(rawTask))
	}
	var gotTask CollabTaskSnapshot
	if err := json.Unmarshal(rawTask, &gotTask); err != nil {
		t.Fatalf("unmarshal CollabTaskSnapshot: %v", err)
	}
	if !reflect.DeepEqual(gotTask, nativeTask) {
		t.Fatalf("CollabTaskSnapshot mismatch:\ngot:  %+v\nwant: %+v", gotTask, nativeTask)
	}

	launchReq := SubsessionLaunchRequest{
		ParentSessionID:    "parent-1",
		ProjectID:          "proj-1",
		CWD:                "/workspace/repo",
		Owner:              "plume.spawn-session",
		Kind:               "spawn",
		Title:              "拆分测试子任务",
		Name:               "split-tests",
		Prompt:             "执行独立隔离修复",
		StartTurn:          true,
		Model:              "gpt-5",
		ThinkingEffort:     "medium",
		PinModel:           true,
		ForkFromSessionID:  "parent-1",
		ForkUpToSeq:        12,
		UseWorktree:        true,
		WorktreeBranch:     "plume/split-tests",
		WorktreeBase:       "main",
		RunWorktreeInit:    true,
		ReportBack:         true,
		AutoArchive:        true,
		OriginLabel:        "主会话",
		CallIn:             "proposal-1",
		Role:               "explorer",
		ReadOnly:           true,
		ToolAllowlist:      []string{"read_file", "grep"},
		ToolDenylist:       []string{"write_file"},
		SystemPromptAppend: "保持只读审查",
		TaskID:             "task-1",
		ToolCallID:         "tc-launch",
		Description:        "只读探索",
		Steward:            "com.example.steward",
	}
	rawLaunch, err := json.Marshal(launchReq)
	if err != nil {
		t.Fatalf("marshal SubsessionLaunchRequest: %v", err)
	}
	for _, key := range []string{
		"parentSessionId", "owner", "kind", "forkFromSessionId", "forkUpToSeq",
		"useWorktree", "worktreeBranch", "worktreeBase", "runWorktreeInit",
		"reportBack", "autoArchive", "originLabel", "callIn",
		"role", "readOnly", "toolAllowlist", "toolDenylist", "systemPromptAppend",
		"taskId", "toolCallId", "description", "steward",
	} {
		if !strings.Contains(string(rawLaunch), `"`+key+`"`) {
			t.Fatalf("SubsessionLaunchRequest missing key %q: %s", key, string(rawLaunch))
		}
	}
	var gotLaunch SubsessionLaunchRequest
	if err := json.Unmarshal(rawLaunch, &gotLaunch); err != nil || !reflect.DeepEqual(gotLaunch, launchReq) {
		t.Fatalf("SubsessionLaunchRequest roundtrip mismatch: got=%+v err=%v", gotLaunch, err)
	}

	errText := ""
	resText := "done text"
	resumable := false
	resumedCount := 2
	activity := "running tests"
	toolCalls := 4
	updateReq := SubsessionUpdateTaskRequest{
		TaskID:          "task-1",
		ParentSessionID: "parent-1",
		ChildSessionID:  "child-1",
		State:           CollabTaskStateRunning,
		Error:           &errText,
		ResultText:      &resText,
		Yielded:         json.RawMessage(`{"step":2}`),
		YieldWarnings:   []string{"w1"},
		Resumable:       &resumable,
		Reported:        &reported,
		ResumedCount:    &resumedCount,
		CurrentActivity: &activity,
		ToolCallCount:   &toolCalls,
		AppendActivity:  []string{"delta 1"},
		MemoryOnly:      true,
	}

	launchResp := SubsessionLaunchResponse{
		OK:              true,
		SessionID:       "child-1",
		ParentSessionID: "parent-1",
		TaskID:          "task-1",
		WorktreeBranch:  "plume/b",
		Task:            &nativeTask,
	}
	reportResp := SubsessionReportResponse{
		SessionID:  "child-1",
		TaskID:     "task-1",
		State:      CollabTaskStateDone,
		Summary:    "ok",
		ResultText: "all green",
		Task:       &nativeTask,
	}
	waitResp := SubsessionWaitResponse{
		SessionID: "child-1",
		TaskID:    "task-1",
		State:     CollabTaskStateDone,
		TimedOut:  false,
		Task:      &nativeTask,
	}
	cancelResp := SubsessionCancelTaskResponse{
		OK:           true,
		Cancelled:    1,
		CancelledIDs: []string{"task-1"},
		Task:         &nativeTask,
		Version:      10,
	}

	pairs := map[string][2]any{
		"LaunchResp":   {launchResp, &SubsessionLaunchResponse{}},
		"StartReq":     {SubsessionStartRequest{SessionID: "child-1", Prompt: "go", Model: "m1", TaskID: "task-1"}, &SubsessionStartRequest{}},
		"StartResp":    {SubsessionStartResponse{OK: true, SessionID: "child-1", TurnID: "turn-1", Result: json.RawMessage(`{"accepted":true}`)}, &SubsessionStartResponse{}},
		"WaitReq":      {SubsessionWaitRequest{SessionID: "child-1", TaskID: "task-1", TimeoutMs: 5000}, &SubsessionWaitRequest{}},
		"WaitResp":     {waitResp, &SubsessionWaitResponse{}},
		"ReportReq":    {SubsessionReportRequest{SessionID: "child-1", TaskID: "task-1"}, &SubsessionReportRequest{}},
		"ReportResp":   {reportResp, &SubsessionReportResponse{}},
		"RegTaskReq":   {SubsessionRegisterTaskRequest{Task: nativeTask}, &SubsessionRegisterTaskRequest{}},
		"RegTaskResp":  {SubsessionRegisterTaskResponse{Task: nativeTask, Version: 7}, &SubsessionRegisterTaskResponse{}},
		"UpdTaskReq":   {updateReq, &SubsessionUpdateTaskRequest{}},
		"UpdTaskResp":  {SubsessionUpdateTaskResponse{Task: nativeTask, Version: 8}, &SubsessionUpdateTaskResponse{}},
		"GetTaskReq":   {SubsessionGetTaskRequest{TaskID: "task-1", ParentSessionID: "parent-1", Query: "reviewer"}, &SubsessionGetTaskRequest{}},
		"GetTaskResp":  {SubsessionGetTaskResponse{Found: true, Task: &nativeTask}, &SubsessionGetTaskResponse{}},
		"ListTaskReq":  {SubsessionListTasksRequest{ParentSessionID: "parent-1", Origin: CollabTaskOriginLocal, ActiveOnly: true}, &SubsessionListTasksRequest{}},
		"ListTaskResp": {SubsessionListTasksResponse{ParentSessionID: "parent-1", Tasks: []CollabTaskSnapshot{nativeTask}, Version: 9}, &SubsessionListTasksResponse{}},
		"CancelReq":    {SubsessionCancelTaskRequest{TaskID: "task-1", Reason: "user_stop", StopSession: true}, &SubsessionCancelTaskRequest{}},
		"CancelResp":   {cancelResp, &SubsessionCancelTaskResponse{}},
		"ListToolsReq": {SubsessionListToolsRequest{SessionID: "child-1", ReadOnly: true, Allowlist: []string{"read_file"}, IncludeMCP: true}, &SubsessionListToolsRequest{}},
		"ListToolsRes": {SubsessionListToolsResponse{Tools: []SubsessionToolInfo{{Name: "read_file", Source: "builtin", ReadOnly: true}}}, &SubsessionListToolsResponse{}},
	}
	for name, pair := range pairs {
		b, err := json.Marshal(pair[0])
		if err != nil {
			t.Fatalf("marshal %s: %v", name, err)
		}
		if err := json.Unmarshal(b, pair[1]); err != nil {
			t.Fatalf("unmarshal %s: %v", name, err)
		}
	}
}

func TestParentEnqueueDTOJSONRoundtrip(t *testing.T) {
	req := ParentEnqueueRequest{
		ParentSessionID: "parent-1",
		SessionID:       "parent-1",
		ChildID:         "side-1",
		TaskID:          "sctask-1",
		Origin:          "child",
		Title:           "更新方案",
		Text:            "请采用方案 B",
		DisplayText:     "来自侧聊：请采用方案 B",
		Steer:           true,
		DeliverMode:     ParentDeliverModeEnqueue,
		PumpIfIdle:      true,
	}
	rawReq, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal ParentEnqueueRequest: %v", err)
	}
	for _, key := range []string{
		"parentSessionId", "sessionId", "childId", "taskId", "origin",
		"title", "text", "displayText", "steer", "deliverMode", "pumpIfIdle",
	} {
		if !strings.Contains(string(rawReq), `"`+key+`"`) {
			t.Fatalf("ParentEnqueueRequest missing key %q: %s", key, string(rawReq))
		}
	}
	var gotReq ParentEnqueueRequest
	if err := json.Unmarshal(rawReq, &gotReq); err != nil || gotReq != req {
		t.Fatalf("ParentEnqueueRequest mismatch: got=%+v err=%v", gotReq, err)
	}

	resp := ParentEnqueueResponse{
		OK:              true,
		ParentSessionID: "parent-1",
		SessionID:       "parent-1",
		TurnID:          "turn-5",
		QueueItemID:     "q-1",
		Queued:          true,
		Pumped:          true,
		QueueLen:        2,
	}
	rawResp, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal ParentEnqueueResponse: %v", err)
	}
	for _, key := range []string{"ok", "parentSessionId", "sessionId", "turnId", "queueItemId", "queued", "pumped", "queueLen"} {
		if !strings.Contains(string(rawResp), `"`+key+`"`) {
			t.Fatalf("ParentEnqueueResponse missing key %q: %s", key, string(rawResp))
		}
	}
	var gotResp ParentEnqueueResponse
	if err := json.Unmarshal(rawResp, &gotResp); err != nil || gotResp != resp {
		t.Fatalf("ParentEnqueueResponse mismatch: got=%+v err=%v", gotResp, err)
	}

	clearReq := ParentEnqueueClearRequest{ParentSessionID: "parent-1", ChildID: "side-1", TaskID: "sctask-1", QueueItemID: "q-1", Origin: "child"}
	clearResp := ParentEnqueueClearResponse{OK: true, ParentSessionID: "parent-1", Cleared: 1, RemovedIDs: []string{"q-1"}, QueueLen: 0}
	listReq := ParentEnqueueListRequest{ParentSessionID: "parent-1", ChildID: "side-1", Origin: "child"}
	listResp := ParentEnqueueListResponse{
		ParentSessionID: "parent-1",
		Items: []ParentEnqueueItem{{
			QueueItemID: "q-2",
			Text:        "继续验证",
			Title:       "侧聊派单",
			Origin:      "child",
			ChildID:     "side-1",
			TaskID:      "sctask-2",
			FromPlugin:  "plume.side-chat",
			Steered:     false,
			CreatedAt:   1700000500,
		}},
		QueueLen: 1,
	}

	for name, pair := range map[string][2]any{
		"ClearReq":  {clearReq, &ParentEnqueueClearRequest{}},
		"ClearResp": {clearResp, &ParentEnqueueClearResponse{}},
		"ListReq":   {listReq, &ParentEnqueueListRequest{}},
		"ListResp":  {listResp, &ParentEnqueueListResponse{}},
	} {
		b, err := json.Marshal(pair[0])
		if err != nil {
			t.Fatalf("marshal %s: %v", name, err)
		}
		if err := json.Unmarshal(b, pair[1]); err != nil {
			t.Fatalf("unmarshal %s: %v", name, err)
		}
	}
}
