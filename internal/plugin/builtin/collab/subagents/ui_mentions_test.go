// ui_mentions_test.go 验证 @角色提及、model.context 动态注入、右侧面板状态投影
// （覆盖本地子会话与无 ChildSessionID 的 provider_native 只读详情）、child_session.state / subagents.select_task RPC、
// card.updated 完整业务详情推送、开始页摘要项与用户级角色 CRUD / 模型覆写持久化。
package subagents

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestMentionQueryAndModelContextIntercept(t *testing.T) {
	fake := newFakeSubsessionHost()
	h, _ := newTestHarness(t, fake)

	// 1. 提及候选过滤应命中 review 与 plan-review。
	mResp, err := h.QueryMention(pluginapi.MentionQueryRequest{Query: "rev"})
	if err != nil {
		t.Fatalf("query mention failed: %v", err)
	}
	if len(mResp.Items) < 2 {
		t.Fatalf("expected review and plan-review mention hits, got %+v", mResp.Items)
	}

	// 2. 禁用 review 后应同时从 @提及 与父会话 model.context 名册中消失。
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    RPCSetDisabled,
		Args:      json.RawMessage(`{"agent":"review","disabled":true}`),
	}); err != nil {
		t.Fatalf("disable review failed: %v", err)
	}

	mAfter, err := h.QueryMention(pluginapi.MentionQueryRequest{Query: "review"})
	if err != nil {
		t.Fatalf("query mention after disable failed: %v", err)
	}
	for _, it := range mAfter.Items {
		if it.ID == "review" {
			t.Fatalf("disabled role review must not appear in mention.query")
		}
	}

	parentIC, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook:      pluginapi.InterceptModelContext,
		Phase:     pluginapi.PhaseBefore,
		SessionID: "parent-1",
		Payload:   json.RawMessage(`{"sessionId":"parent-1","cwd":"/workspace"}`),
	})
	if err != nil {
		t.Fatalf("parent model.context intercept failed: %v", err)
	}
	var parentPatch modelContextPatch
	if err := json.Unmarshal(parentIC.Patch, &parentPatch); err != nil {
		t.Fatalf("decode parent patch: %v", err)
	}
	if len(parentPatch.AddSections) == 0 || !strings.Contains(parentPatch.AddSections[0].Text, "@explore") || strings.Contains(parentPatch.AddSections[0].Text, "`@review`") {
		t.Fatalf("unexpected parent roster section: %+v", parentPatch)
	}

	// 3. 派生一个 explore 子任务，验证子会话 model.context 替换 identity 并注入只读协议与 yield Schema。
	out, err := h.CallTool(ToolTask, map[string]any{
		"agent":       "explore",
		"description": "Scan routing",
		"prompt":      "Find router",
	})
	if err != nil || out.Result.IsError {
		t.Fatalf("dispatch explore failed: %+v %v", out, err)
	}
	var det TaskToolDetails
	_ = json.Unmarshal(out.Result.Details, &det)

	childIC, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook:      pluginapi.InterceptModelContext,
		Phase:     pluginapi.PhaseBefore,
		SessionID: det.SessionID,
		Payload:   json.RawMessage(`{"sessionId":"` + det.SessionID + `"}`),
	})
	if err != nil {
		t.Fatalf("child model.context intercept failed: %v", err)
	}
	var childPatch modelContextPatch
	if err := json.Unmarshal(childIC.Patch, &childPatch); err != nil {
		t.Fatalf("decode child patch: %v", err)
	}
	var hasIdentity, hasWork bool
	for _, sec := range childPatch.AddSections {
		if sec.ID == sectionIDIdentity && strings.Contains(sec.Text, "@explore") {
			hasIdentity = true
		}
		if sec.ID == sectionIDWorkingNote && strings.Contains(sec.Text, "read-only") && strings.Contains(sec.Text, "yield") {
			hasWork = true
		}
	}
	if !hasIdentity || !hasWork {
		t.Fatalf("child model.context missing identity or working-note: %+v", childPatch)
	}
}

func TestPanelProjectionLocalAndProviderNativeAndSelectRPC(t *testing.T) {
	fake := newFakeSubsessionHost()
	// 预置一条无 ChildSessionID 的外部引擎原生子任务（provider_native）。
	fake.seedTask(pluginapi.CollabTaskSnapshot{
		ID:              "native-task-1",
		ParentSessionID: "parent-1",
		ChildSessionID:  "",
		ToolCallID:      "tc-native-1",
		Origin:          pluginapi.CollabTaskOriginProviderNative,
		Provider:        "claude-code",
		Agent:           "explore",
		Description:     "Claude native explore",
		Prompt:          "Trace authentication pipeline",
		Model:           "claude-opus-4-6",
		Thinking:        "high",
		State:           pluginapi.CollabTaskStateRunning,
		CurrentActivity: "Reading auth.go",
		ToolCallCount:   3,
		ActivityLog:     []string{"grep auth", "read auth.go", "read session.go"},
		ResultText:      "Found middleware entry",
		CreatedAt:       100,
		UpdatedAt:       200,
	})

	h, _ := newTestHarness(t, fake)

	// 再派生一条本地子会话任务。
	out, err := h.CallTool(ToolTask, map[string]any{
		"agent":       "plan",
		"description": "Local plan task",
		"prompt":      "Design refactor",
	})
	if err != nil || out.Result.IsError {
		t.Fatalf("dispatch local plan failed: %+v %v", out, err)
	}
	var localDet TaskToolDetails
	_ = json.Unmarshal(out.Result.Details, &localDet)
	if strings.Contains(string(out.Result.Details), `"summaryCard"`) {
		t.Fatalf("task tool details must not contain legacy summaryCard: %s", string(out.Result.Details))
	}
	if localDet.TaskID == "" || localDet.ParentSessionID != "parent-1" || localDet.ChildSessionID == "" || localDet.Agent != "plan" || localDet.Description != "Local plan task" {
		t.Fatalf("unexpected task business details: %+v", localDet)
	}

	// 挂载右侧面板时携带 mount context(taskId/parentSessionId)，验证立即定位到指定任务并携带 MountSeq。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "panel-ctx",
		SlotID:    PanelSlotID,
		Kind:      pluginapi.UISlotPanel,
		SessionID: "parent-1",
		MountSeq:  3,
		Context:   json.RawMessage(`{"taskId":"native-task-1","parentSessionId":"parent-1"}`),
	}); err != nil {
		t.Fatalf("mount panel with context failed: %v", err)
	}
	ctxView := latestChildSessionView(t, h.PublishedUIs(), "panel-ctx")
	if ctxView.TaskID != "native-task-1" || ctxView.Mode != pluginapi.ChildSessionModeReadOnlyDetail {
		t.Fatalf("panel mount context did not focus requested task: %+v", ctxView)
	}
	var sawPanelMountSeq bool
	for _, pub := range h.PublishedUIs() {
		if pub.SurfaceID == "panel-ctx" && pub.Event == childSessionEvt && pub.MountSeq == 3 {
			sawPanelMountSeq = true
		}
	}
	if !sawPanelMountSeq {
		t.Fatalf("expected child_session.updated to preserve MountSeq=3")
	}

	// 验证 child_session.state RPC 返回包含 tasks 与当前选中任务的面板快照。
	stateResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "panel-ctx",
		SessionID: "parent-1",
		Method:    rpcChildSessionState,
		Args:      json.RawMessage(`{"surfaceId":"panel-ctx","sessionId":"parent-1"}`),
	})
	if err != nil {
		t.Fatalf("child_session.state RPC failed: %v", err)
	}
	var rpcPanel panelPayload
	if err := json.Unmarshal(stateResp.Result, &rpcPanel); err != nil {
		t.Fatalf("decode child_session.state RPC result: %v", err)
	}
	if rpcPanel.TaskID != "native-task-1" || len(rpcPanel.Tasks) != 2 {
		t.Fatalf("unexpected child_session.state payload: task=%q tasks=%d", rpcPanel.TaskID, len(rpcPanel.Tasks))
	}

	// 通过 ui.rpc "slot.invoke" 切换标签回本地任务并验证面板视图更新。
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: PanelSlotID,
		SessionID: "parent-1",
		Method:    "slot.invoke",
		Args: json.RawMessage(`{` +
			`"slotId":"` + PanelSlotID + `",` +
			`"slotKind":"panel",` +
			`"actionId":"select_task",` +
			`"sessionId":"` + localDet.SessionID + `",` +
			`"payload":{"taskId":"` + localDet.TaskID + `","tabId":"` + localDet.TaskID + `","parentSessionId":"parent-1"}` +
			`}`),
	}); err != nil {
		t.Fatalf("slot.invoke select_task failed: %v", err)
	}
	switchedView := latestChildSessionView(t, h.PublishedUIs(), "panel-ctx")
	if switchedView.TaskID != localDet.TaskID || switchedView.Mode != pluginapi.ChildSessionModeSingle {
		t.Fatalf("slot.invoke select_task did not switch panel to local task: %+v", switchedView)
	}

	// 挂载右侧面板，默认选中当前任务 -> ChildSessionModeSingle + SessionID 非空。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "panel-1",
		SlotID:    PanelSlotID,
		Kind:      pluginapi.UISlotPanel,
		SessionID: "parent-1",
	}); err != nil {
		t.Fatalf("mount panel failed: %v", err)
	}

	localView := latestChildSessionView(t, h.PublishedUIs(), "panel-1")
	if localView.Mode != pluginapi.ChildSessionModeSingle {
		t.Fatalf("expected local single view, got mode=%q", localView.Mode)
	}
	if localView.SessionID != localDet.SessionID || !localView.SteerMode || localView.ReadOnly || len(localView.Tabs) != 2 {
		t.Fatalf("unexpected local panel view: %+v", localView)
	}
	var sawLocalStop bool
	for _, act := range localView.HeaderActions {
		if act.ID == "stop_task:"+localDet.TaskID {
			sawLocalStop = true
		}
	}
	if !sawLocalStop {
		t.Fatalf("active local child session must render stop_task header action, got %+v", localView.HeaderActions)
	}

	// 通过 subagents.select_task（按 toolCallId）切换到无 ChildSessionID 的 provider_native 任务。
	rpcResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "panel-1",
		SessionID: "parent-1",
		Method:    RPCSelectTask,
		Args:      json.RawMessage(`{"toolCallId":"tc-native-1","openPanel":true,"gestureToken":"gt-click-1"}`),
	})
	if err != nil {
		t.Fatalf("select_task RPC failed: %v", err)
	}
	if !strings.Contains(string(rpcResp.Result), `"mode":"readonly_detail"`) {
		t.Fatalf("expected readonly_detail mode in RPC result, got %s", string(rpcResp.Result))
	}

	nativeView := latestChildSessionView(t, h.PublishedUIs(), "panel-1")
	if nativeView.Mode != pluginapi.ChildSessionModeReadOnlyDetail || nativeView.SessionID != "" || !nativeView.ReadOnly || !nativeView.ComposerDisabled {
		t.Fatalf("provider_native task must project to ChildSessionModeReadOnlyDetail with empty SessionID, got %+v", nativeView)
	}
	if nativeView.Origin != pluginapi.CollabTaskOriginProviderNative || nativeView.Provider != "claude-code" || len(nativeView.ActivityLog) != 3 || nativeView.CurrentActivity != "Reading auth.go" {
		t.Fatalf("provider_native view lost metadata/activity log: %+v", nativeView)
	}
	for _, act := range nativeView.HeaderActions {
		if strings.HasPrefix(act.ID, "stop_task:") {
			t.Fatalf("active provider_native subagent must not render pseudo stop_task header action, got %+v", nativeView.HeaderActions)
		}
	}

	// 校验 openPanel 宿主动作与开始页 StartPaneItem 均已合法发布。
	var sawOpenPanel bool
	for _, act := range h.HostActions() {
		if act.Kind == uischema.HostActionOpenPanel && act.Target == PanelSlotID {
			sawOpenPanel = true
		}
	}
	if !sawOpenPanel {
		t.Fatalf("expected openPanel host action for %q", PanelSlotID)
	}

	var sawStartPane bool
	for _, pub := range h.PublishedUIs() {
		if pub.SlotID == string(uischema.SlotStartPaneItem) && len(pub.Document) > 0 {
			doc, err := uischema.DecodeDocument(pub.Document)
			if err != nil {
				t.Fatalf("invalid start_pane_item document: %v", err)
			}
			if doc.StartPaneItem != nil && doc.StartPaneItem.TargetSlotID == PanelSlotID {
				sawStartPane = true
			}
		}
	}
	if !sawStartPane {
		t.Fatalf("expected valid start_pane_item document published for subagent tasks")
	}

	// 挂载工具卡片，验证 card.updated 事件、MountSeq 与完整业务详情载荷（无 summaryCard）。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "card-1",
		SlotID:    ToolCardSlotID,
		Kind:      pluginapi.UISlotToolCard,
		SessionID: "parent-1",
		MountSeq:  7,
		Context:   json.RawMessage(`{"taskId":"` + localDet.TaskID + `"}`),
	}); err != nil {
		t.Fatalf("mount tool card failed: %v", err)
	}
	var sawCard bool
	for _, pub := range h.PublishedUIs() {
		if pub.SurfaceID == "card-1" && pub.Event == cardUpdatedEvt && pub.MountSeq == 7 {
			if strings.Contains(string(pub.Payload), `"summaryCard"`) {
				t.Fatalf("card.updated payload must not contain legacy summaryCard: %s", string(pub.Payload))
			}
			var det TaskToolDetails
			if err := json.Unmarshal(pub.Payload, &det); err == nil && det.TaskID == localDet.TaskID && det.Agent == "plan" && det.ChildSessionID == localDet.ChildSessionID {
				sawCard = true
			}
		}
	}
	if !sawCard {
		t.Fatalf("expected valid card.updated publish with MountSeq=7 for mounted tool card")
	}

	// 通过 ui.rpc "slot.invoke" 触发 stop_task:<id> 按钮，验证取消任务并落盘为 stopped。
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: PanelSlotID,
		SessionID: "parent-1",
		Method:    "slot.invoke",
		Args: json.RawMessage(`{` +
			`"slotId":"` + PanelSlotID + `",` +
			`"slotKind":"panel",` +
			`"actionId":"stop_task:` + localDet.TaskID + `",` +
			`"sessionId":"` + localDet.SessionID + `",` +
			`"payload":{"taskId":"` + localDet.TaskID + `","parentSessionId":"parent-1"}` +
			`}`),
	}); err != nil {
		t.Fatalf("slot.invoke stop_task failed: %v", err)
	}
	stoppedSnap, _ := fake.getTask(localDet.TaskID)
	if stoppedSnap.State != pluginapi.CollabTaskStateStopped {
		t.Fatalf("slot.invoke stop_task did not stop task, got %+v", stoppedSnap)
	}
}

func TestNativeSettingsCRUDAndModelOverrides(t *testing.T) {
	fake := newFakeSubsessionHost()
	h, _ := newTestHarness(t, fake)

	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: SettingsSlotID,
		SlotID:    SettingsSlotID,
		Kind:      pluginapi.UISlotNativeSettings,
		MountSeq:  2,
	}); err != nil {
		t.Fatalf("mount settings failed: %v", err)
	}

	// 1. 原生设置页不再发布旧版 uischema.Document。
	for _, pub := range h.PublishedUIs() {
		if pub.SlotID == SettingsSlotID && len(pub.Document) > 0 {
			t.Fatalf("native settings must not publish legacy uischema.Document: %s", string(pub.Document))
		}
	}

	// 2. 通过 subagents.set_choice 为 explore 保存模型与思考深度覆写，并验证后续 task 自动继承该覆写。
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    RPCSetChoice,
		Args:      json.RawMessage(`{"agent":"explore","model":"claude-sonnet-4-5","thinking":"high"}`),
	}); err != nil {
		t.Fatalf("set_choice RPC failed: %v", err)
	}

	var sawSettingsEvt bool
	for _, pub := range h.PublishedUIs() {
		if pub.SurfaceID == SettingsSlotID && pub.Event == settingsUpdatedEvt && pub.MountSeq == 2 {
			sawSettingsEvt = true
		}
	}
	if !sawSettingsEvt {
		t.Fatalf("expected settings.updated event with MountSeq=2 after set_choice")
	}

	out, err := h.CallTool(ToolTask, map[string]any{
		"agent":  "explore",
		"prompt": "Find entrypoints",
	})
	if err != nil || out.Result.IsError {
		t.Fatalf("dispatch explore with choice failed: %+v %v", out, err)
	}
	fake.mu.Lock()
	lastLaunch := fake.launchReqs[len(fake.launchReqs)-1]
	fake.mu.Unlock()
	if lastLaunch.Model != "claude-sonnet-4-5" || lastLaunch.ThinkingEffort != "high" {
		t.Fatalf("task did not inherit persisted role choice: model=%q thinking=%q", lastLaunch.Model, lastLaunch.ThinkingEffort)
	}

	// 3. 通过 subagents.save_role 新建用户级自定义只读角色（故意混入 bash 验证自动收紧），再通过 ui.rpc 列举与删除。
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    RPCSaveRole,
		Args: json.RawMessage(`{` +
			`"name":"sql-reviewer",` +
			`"description":"Inspect SQL queries",` +
			`"readOnly":true,` +
			`"tools":["read","grep","bash"],` +
			`"prompt":"Audit SQL queries for injection risks.",` +
			`"scope":"user"` +
			`}`),
	}); err != nil {
		t.Fatalf("save_role RPC failed: %v", err)
	}

	if _, ok := h.StoreValue(kvKeyCustomRoles); !ok {
		t.Fatalf("expected custom_roles persisted in plugin KV store")
	}

	listResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    RPCListRoles,
	})
	if err != nil {
		t.Fatalf("list_roles RPC failed: %v", err)
	}
	var listed struct {
		Roles []RoleSpec `json:"roles"`
	}
	if err := json.Unmarshal(listResp.Result, &listed); err != nil {
		t.Fatalf("decode list_roles: %v", err)
	}
	var foundCustom *RoleSpec
	for i := range listed.Roles {
		if listed.Roles[i].Name == "sql-reviewer" {
			foundCustom = &listed.Roles[i]
		}
	}
	if foundCustom == nil || !foundCustom.ReadOnly || strings.Contains(strings.Join(foundCustom.Tools, ","), "bash") {
		t.Fatalf("expected sanitized custom read-only role sql-reviewer, got %+v", foundCustom)
	}

	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    RPCDeleteRole,
		Args:      json.RawMessage(`{"name":"sql-reviewer","scope":"user"}`),
	}); err != nil {
		t.Fatalf("delete_role RPC failed: %v", err)
	}
}

func TestSingleInstancePanelRebindsOnSessionSwitchAndSelectTask(t *testing.T) {
	fake := newFakeSubsessionHost()
	fake.seedTask(pluginapi.CollabTaskSnapshot{
		ID:              "task-a1",
		ParentSessionID: "parent-a",
		ChildSessionID:  "child-a1",
		ToolCallID:      "tc-a1",
		Owner:           PluginID,
		Origin:          pluginapi.CollabTaskOriginLocal,
		Agent:           "explore",
		Description:     "Inspect session A",
		State:           pluginapi.CollabTaskStateRunning,
		CreatedAt:       100,
		UpdatedAt:       100,
	})
	fake.seedTask(pluginapi.CollabTaskSnapshot{
		ID:              "task-b1",
		ParentSessionID: "parent-b",
		ChildSessionID:  "child-b1",
		ToolCallID:      "tc-b1",
		Owner:           PluginID,
		Origin:          pluginapi.CollabTaskOriginLocal,
		Agent:           "review",
		Description:     "Review session B",
		State:           pluginapi.CollabTaskStateRunning,
		CreatedAt:       200,
		UpdatedAt:       200,
	})
	fake.seedTask(pluginapi.CollabTaskSnapshot{
		ID:              "task-b2",
		ParentSessionID: "parent-b",
		ChildSessionID:  "child-b2",
		ToolCallID:      "tc-b2",
		Owner:           PluginID,
		Origin:          pluginapi.CollabTaskOriginLocal,
		Agent:           "plan",
		Description:     "Plan session B",
		State:           pluginapi.CollabTaskStateDone,
		CreatedAt:       300,
		UpdatedAt:       300,
	})

	readCh := make(chan string, 16)
	h, _ := newTestHarness(t, fake, plugintest.WithCapabilityHandler(pluginapi.CapSessionsRead, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
		var in struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(req.Payload, &in)
		if req.Action == "approval" {
			return encodeCapResult(map[string]any{"sessionId": in.SessionID, "approval": []any{}})
		}
		select {
		case readCh <- in.SessionID:
		default:
		}
		switch in.SessionID {
		case "sidechat-child-a":
			return encodeCapResult(map[string]any{
				"session": map[string]any{
					"id":         "sidechat-child-a",
					"parentId":   "parent-a",
					"kind":       "sidechat",
					"isTopLevel": false,
				},
			})
		default:
			return encodeCapResult(map[string]any{
				"session": map[string]any{
					"id":         in.SessionID,
					"isTopLevel": true,
				},
			})
		}
	}))

	const sharedSurfaceID = "ext:plume.subagents:subagents"
	countPanelPubs := func() int {
		n := 0
		for _, pub := range h.PublishedUIs() {
			if pub.SurfaceID == sharedSurfaceID && pub.Event == childSessionEvt {
				n++
			}
		}
		return n
	}

	// 1. 在会话 A 挂载单实例右侧面板，验证初始视图绑定会话 A 的任务列表。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: sharedSurfaceID,
		SlotID:    PanelSlotID,
		Kind:      pluginapi.UISlotPanel,
		SessionID: "parent-a",
	}); err != nil {
		t.Fatalf("mount panel on parent-a failed: %v", err)
	}
	viewA := latestChildSessionView(t, h.PublishedUIs(), sharedSurfaceID)
	if viewA.ParentSessionID != "parent-a" || viewA.TaskID != "task-a1" || len(viewA.Tabs) != 1 {
		t.Fatalf("expected initial panel bound to parent-a, got %+v", viewA)
	}

	// 2. 子会话（子智能体子会话与侧聊子会话）的 session.opened 必须被排除，不得覆盖主会话绑定。
	pubsBeforeChild := countPanelPubs()
	for _, childSID := range []string{"child-a1", "sidechat-child-a"} {
		if err := h.EmitHook(pluginapi.HookEvent{
			Name:      pluginapi.EventSessionOpened,
			EventID:   "ev-open-" + childSID,
			SessionID: childSID,
		}); err != nil {
			t.Fatalf("emit session.opened for child %q failed: %v", childSID, err)
		}
	}
	if gotSID := waitChan(t, readCh, "CapSessionsRead sidechat-child-a"); gotSID != "sidechat-child-a" {
		t.Fatalf("expected CapSessionsRead lookup for sidechat-child-a, got %q", gotSID)
	}

	// 3. 切换到主会话 B（EventSessionOpened）：单实例面板须同步重绑至 B 并推送 B 的任务列表。
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventSessionOpened,
		EventID:   "ev-open-parent-b",
		SessionID: "parent-b",
	}); err != nil {
		t.Fatalf("emit session.opened for parent-b failed: %v", err)
	}
	viewB := waitForChildSessionView(t, h, sharedSurfaceID, "rebind to parent-b via EventSessionOpened", func(st pluginapi.ChildSessionViewState) bool {
		return st.ParentSessionID == "parent-b" && len(st.Tabs) == 2
	})
	if viewB.Tabs[0].TaskID != "task-b1" || viewB.Tabs[1].TaskID != "task-b2" {
		t.Fatalf("EventSessionOpened(parent-b) pushed unexpected tabs: %+v", viewB.Tabs)
	}

	// 4. 切回主会话 A 后，直接经 subagents.select_task 点击会话 B 胶囊：须重绑至 B 并聚焦目标任务。
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventSessionOpened,
		EventID:   "ev-open-parent-a-again",
		SessionID: "parent-a",
	}); err != nil {
		t.Fatalf("emit session.opened back to parent-a failed: %v", err)
	}
	viewABack := waitForChildSessionView(t, h, sharedSurfaceID, "rebind back to parent-a", func(st pluginapi.ChildSessionViewState) bool {
		return st.ParentSessionID == "parent-a" && st.TaskID == "task-a1"
	})
	if viewABack.ParentSessionID != "parent-a" {
		t.Fatalf("expected panel back on parent-a, got %+v", viewABack)
	}

	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: PanelSlotID,
		SessionID: "parent-b",
		Method:    RPCSelectTask,
		Args:      json.RawMessage(`{"parentSessionId":"parent-b","taskId":"task-b2","openPanel":false}`),
	}); err != nil {
		t.Fatalf("subagents.select_task for parent-b failed: %v", err)
	}
	viewBSelected := latestChildSessionView(t, h.PublishedUIs(), sharedSurfaceID)
	if viewBSelected.ParentSessionID != "parent-b" || viewBSelected.TaskID != "task-b2" || viewBSelected.ActiveTabID != "task-b2" || len(viewBSelected.Tabs) != 2 {
		t.Fatalf("subagents.select_task did not rebind panel to parent-b task-b2, got %+v", viewBSelected)
	}

	// 5. 确认后续来自 B 子会话的 turn.finished 仍能命中重绑后的面板并刷新状态，且全程从未向任何子会话推送面板绑定。
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		EventID:   "ev-finish-child-b1",
		SessionID: "child-b1",
		TurnID:    "turn-b1",
		Outcome:   pluginapi.OutcomeCompleted,
		Payload:   json.RawMessage(`{"text":"Review complete"}`),
	}); err != nil {
		t.Fatalf("emit turn.finished for child-b1 failed: %v", err)
	}
	viewBAfterFinish := waitForChildSessionView(t, h, sharedSurfaceID, "refresh parent-b after child-b1 finished", func(st pluginapi.ChildSessionViewState) bool {
		return st.ParentSessionID == "parent-b" && len(st.Tabs) == 2 && st.Tabs[0].State == pluginapi.CollabTaskStateDone
	})
	if viewBAfterFinish.ParentSessionID != "parent-b" {
		t.Fatalf("expected refreshed parent-b panel, got %+v", viewBAfterFinish)
	}
	if countPanelPubs() <= pubsBeforeChild {
		t.Fatalf("expected additional panel publishes after parent switches")
	}
	for _, pub := range h.PublishedUIs() {
		if pub.SurfaceID != sharedSurfaceID || pub.Event != childSessionEvt {
			continue
		}
		var st pluginapi.ChildSessionViewState
		if err := json.Unmarshal(pub.Payload, &st); err != nil {
			t.Fatalf("decode panel publish: %v", err)
		}
		if st.ParentSessionID == "child-a1" || st.ParentSessionID == "sidechat-child-a" {
			t.Fatalf("panel must never rebind to child session %q: %+v", st.ParentSessionID, st)
		}
	}
}

func waitForChildSessionView(
	t *testing.T,
	h *plugintest.Harness,
	surfaceID, desc string,
	match func(pluginapi.ChildSessionViewState) bool,
) pluginapi.ChildSessionViewState {
	t.Helper()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()

	for {
		pubs := h.PublishedUIs()
		for i := len(pubs) - 1; i >= 0; i-- {
			if pubs[i].SurfaceID != surfaceID || pubs[i].Event != childSessionEvt {
				continue
			}
			var state pluginapi.ChildSessionViewState
			if err := json.Unmarshal(pubs[i].Payload, &state); err != nil {
				t.Fatalf("decode ChildSessionViewState (%s): %v", desc, err)
			}
			if match(state) {
				return state
			}
			break
		}
		select {
		case <-deadline.C:
			t.Fatalf("timed out waiting for child_session view %q (%s), total=%d", surfaceID, desc, len(h.PublishedUIs()))
		case <-ticker.C:
		}
	}
}

func latestChildSessionView(t *testing.T, pubs []pluginapi.UIPublishBody, surfaceID string) pluginapi.ChildSessionViewState {
	t.Helper()
	for i := len(pubs) - 1; i >= 0; i-- {
		if pubs[i].SurfaceID == surfaceID && pubs[i].Event == childSessionEvt {
			var state pluginapi.ChildSessionViewState
			if err := json.Unmarshal(pubs[i].Payload, &state); err != nil {
				t.Fatalf("decode ChildSessionViewState: %v", err)
			}
			return state
		}
	}
	t.Fatalf("no %q publish found for surface %q", childSessionEvt, surfaceID)
	return pluginapi.ChildSessionViewState{}
}
