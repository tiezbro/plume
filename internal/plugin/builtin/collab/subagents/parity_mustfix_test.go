// parity_mustfix_test.go 回归验证四维全量核查补齐的全部后端核心契约：
// sa- 前缀与 subagent_type 别名、全 8 档 thinking 枚举、list_roles 宿主目录返回、
// ClaimApprovals=false 与审批态 HostActionSetUnread 同步、StartPane Kind="subagent"、
// checkpoint 续跑/Salvage/父会话 AwaitWatch 防轮询、环境区/投递行槽位与 Cmd+K 命令。
package subagents

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestTaskPrefixSubagentTypeFullThinkingAndMCPNestedGuard(t *testing.T) {
	fake := newFakeSubsessionHost()
	h, _ := newTestHarness(t, fake)

	// 1. 验证 subagent_type 别名 + 全 8 档 thinking（ultra）+ sa-* 任务 ID 前缀。
	out, err := h.CallToolContext(t.Context(), pluginapi.ToolCall{
		Tool:      ToolTask,
		CallID:    "call-alias-1",
		SessionID: "parent-alias",
		Input: json.RawMessage(`{
			"subagent_type": "explore",
			"description": "Scan repo",
			"prompt": "Find entrypoints",
			"thinking": "ultra"
		}`),
	})
	if err != nil || out.Result.IsError {
		t.Fatalf("dispatch via subagent_type failed: %+v err=%v", out, err)
	}
	var det TaskToolDetails
	if err := json.Unmarshal(out.Result.Details, &det); err != nil {
		t.Fatalf("unmarshal details: %v", err)
	}
	if !strings.HasPrefix(det.TaskID, "sa-") {
		t.Fatalf("expected sa- task ID prefix, got %q", det.TaskID)
	}
	if det.Agent != "explore" {
		t.Fatalf("expected explore role from subagent_type, got %q", det.Agent)
	}
	if det.RoleSlot != 0 {
		t.Fatalf("expected first explore task RoleSlot=0, got %d", det.RoleSlot)
	}
	snap, ok := fake.getTask(det.TaskID)
	if !ok || snap.Thinking != "ultra" {
		t.Fatalf("expected thinking=ultra preserved on ledger, got %+v", snap)
	}

	// 同角色第二个并行任务须获得 RoleSlot=1，用于前端头像配色错开。
	out2, err := h.CallToolContext(t.Context(), pluginapi.ToolCall{
		Tool:      ToolTask,
		CallID:    "call-alias-2",
		SessionID: "parent-alias",
		Input:     json.RawMessage(`{"agent":"explore","description":"Scan tests","prompt":"List tests"}`),
	})
	if err != nil || out2.Result.IsError {
		t.Fatalf("dispatch second explore failed: %+v err=%v", out2, err)
	}
	var det2 TaskToolDetails
	_ = json.Unmarshal(out2.Result.Details, &det2)
	if det2.RoleSlot != 1 {
		t.Fatalf("expected second parallel explore RoleSlot=1, got %d", det2.RoleSlot)
	}

	// 2. 验证全 8 档 thinking 枚举均可经 normalizeThinking 与 subagents.set_choice 原样保存。
	for _, lv := range []string{"off", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"} {
		if got := normalizeThinking(lv); got != lv {
			t.Fatalf("normalizeThinking(%q) = %q, want %q", lv, got, lv)
		}
		args, _ := json.Marshal(map[string]any{"agent": "explore", "thinking": lv})
		if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: SettingsSlotID,
			Method:    RPCSetChoice,
			Args:      args,
		}); err != nil {
			t.Fatalf("set_choice thinking=%q failed: %v", lv, err)
		}
	}

	// 3. 验证子会话工具拦截阻断 MCP task 别名嵌套派发。
	for _, toolName := range []string{"mcp__plume__task", "mcp__plume_direct__task", "mcp__plume-direct__task"} {
		payload, _ := json.Marshal(map[string]any{"sessionId": det.ChildSessionID, "tool": toolName})
		resp, err := h.Intercept(pluginapi.HookInterceptRequest{
			Hook:      pluginapi.InterceptToolExecute,
			Phase:     pluginapi.PhaseBefore,
			SessionID: det.ChildSessionID,
			Payload:   payload,
		})
		if err != nil {
			t.Fatalf("intercept %s error: %v", toolName, err)
		}
		if !resp.Block {
			t.Fatalf("expected nested MCP tool %q blocked inside child session, got %+v", toolName, resp)
		}
	}
}

func TestListRolesReturnsHostProjectsModelsAndToolsCatalog(t *testing.T) {
	fake := newFakeSubsessionHost()
	h, _ := newTestHarness(t, fake, plugintest.WithCapabilityHandler(pluginapi.CapSessionsRead, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
		switch req.Action {
		case "projects":
			return encodeCapResult(map[string]any{
				"projects": []map[string]any{
					{"id": "p1", "name": "Plume", "path": "/repo/plume"},
				},
			})
		case "models":
			return encodeCapResult(map[string]any{
				"models": []map[string]any{
					{
						"id":               "anthropic/claude-sonnet",
						"providerId":       "anthropic",
						"modelId":          "claude-sonnet",
						"name":             "Claude Sonnet",
						"provider":         "Anthropic",
						"supportsThinking": true,
					},
				},
			})
		default:
			return encodeCapResult(map[string]any{})
		}
	}))

	resp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    RPCListRoles,
		SessionID: "parent-cat",
		Args:      json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("list_roles failed: %v", err)
	}
	var parsed struct {
		Roles    []RoleSpec           `json:"roles"`
		Projects []settingsRPCProject `json:"projects"`
		Models   []settingsRPCModel   `json:"models"`
		Tools    []settingsRPCTool    `json:"tools"`
	}
	if err := json.Unmarshal(resp.Result, &parsed); err != nil {
		t.Fatalf("unmarshal list_roles response: %v", err)
	}
	if len(parsed.Projects) != 1 || parsed.Projects[0].Path != "/repo/plume" {
		t.Fatalf("expected host projects in list_roles, got %+v", parsed.Projects)
	}
	if len(parsed.Models) != 1 || parsed.Models[0].ID != "anthropic/claude-sonnet" || !parsed.Models[0].SupportsThinking {
		t.Fatalf("expected host models in list_roles, got %+v", parsed.Models)
	}
	if len(parsed.Tools) == 0 {
		t.Fatalf("expected host tools in list_roles, got empty")
	}
}

func TestPanelApprovalsNoClaimUnreadSyncAndStartPaneKind(t *testing.T) {
	fake := newFakeSubsessionHost()
	fake.seedTask(pluginapi.CollabTaskSnapshot{
		ID:              "sa-apr-1",
		ParentSessionID: "parent-apr",
		ChildSessionID:  "child-apr-1",
		Owner:           PluginID,
		Origin:          pluginapi.CollabTaskOriginLocal,
		Agent:           "general",
		Description:     "Run command",
		State:           pluginapi.CollabTaskStateRunning,
		CreatedAt:       100,
		UpdatedAt:       100,
	})

	var hasApproval atomic.Bool
	hasApproval.Store(true)

	h, _ := newTestHarness(t, fake, plugintest.WithCapabilityHandler(pluginapi.CapSessionsRead, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
		if req.Action == "approval" {
			if hasApproval.Load() {
				return encodeCapResult(map[string]any{
					"sessionId": "child-apr-1",
					"approval": []map[string]any{
						{"id": "apr-1", "toolName": "bash", "title": "Run tests"},
					},
				})
			}
			return encodeCapResult(map[string]any{"sessionId": "child-apr-1", "approval": []any{}})
		}
		return encodeCapResult(map[string]any{})
	}))

	const surfID = "ext:plume.subagents:subagents"
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: surfID,
		SlotID:    PanelSlotID,
		Kind:      pluginapi.UISlotPanel,
		SessionID: "parent-apr",
	}); err != nil {
		t.Fatalf("mount panel failed: %v", err)
	}

	view := latestChildSessionView(t, h.PublishedUIs(), surfID)
	if view.ClaimApprovals || view.ClaimOwner != "" {
		t.Fatalf("subagents panel must not claim parent approvals, got claim=%v owner=%q", view.ClaimApprovals, view.ClaimOwner)
	}
	if view.MascotState != "listening" {
		t.Fatalf("expected mascotState=listening when waiting approval, got %q", view.MascotState)
	}
	if len(view.Tabs) != 1 || !view.Tabs[0].WaitingApproval {
		t.Fatalf("expected tab WaitingApproval=true, got %+v", view.Tabs)
	}

	var sawUnreadTrue bool
	for _, act := range h.HostActions() {
		if act.Kind == uischema.HostActionSetUnread && act.Target == surfID && act.Payload["unread"] == true {
			sawUnreadTrue = true
		}
	}
	if !sawUnreadTrue {
		t.Fatalf("expected HostActionSetUnread(true) on pending approval, got %+v", h.HostActions())
	}

	// 清除审批并刷新面板 -> 必须发出 HostActionSetUnread(false)。
	hasApproval.Store(false)
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: surfID,
		SlotID:    PanelSlotID,
		Kind:      pluginapi.UISlotPanel,
		SessionID: "parent-apr",
		MountSeq:  2,
	}); err != nil {
		t.Fatalf("remount panel failed: %v", err)
	}
	actions := h.HostActions()
	if len(actions) == 0 || actions[len(actions)-1].Kind != uischema.HostActionSetUnread || actions[len(actions)-1].Payload["unread"] != false {
		t.Fatalf("expected trailing HostActionSetUnread(false) after approval clears, got %+v", actions)
	}

	// 验证 StartPaneItem.Kind == "subagent"（与 startpane 宿主归类一致）。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "start:parent-apr",
		SlotID:    StartPaneSlotID,
		Kind:      pluginapi.UISlotStartPaneItem,
		SessionID: "parent-apr",
	}); err != nil {
		t.Fatalf("mount start pane failed: %v", err)
	}
	var startKind string
	for i := len(h.PublishedUIs()) - 1; i >= 0; i-- {
		pub := h.PublishedUIs()[i]
		if pub.SlotID == string(uischema.SlotStartPaneItem) && len(pub.Document) > 0 {
			doc, err := uischema.DecodeDocument(pub.Document)
			if err != nil {
				t.Fatalf("invalid start_pane_item document: %v", err)
			}
			if doc.StartPaneItem != nil {
				startKind = doc.StartPaneItem.Kind
				break
			}
		}
	}
	if startKind != "subagent" {
		t.Fatalf("expected StartPaneItem.Kind=\"subagent\", got %q", startKind)
	}

	// 验证 isIncompleteTask 覆盖所有非 done/completed 的 StopReason。
	if !isIncompleteTask(pluginapi.CollabTaskSnapshot{State: pluginapi.CollabTaskStateDone, StopReason: "salvage_exhausted"}) {
		t.Fatal("expected salvage_exhausted treated as incomplete")
	}
	if isIncompleteTask(pluginapi.CollabTaskSnapshot{State: pluginapi.CollabTaskStateDone, StopReason: "completed"}) {
		t.Fatal("expected completed not treated as incomplete")
	}
}

func TestCheckpointContinuationSalvageAndParentAwaitWatch(t *testing.T) {
	fake := newFakeSubsessionHost()
	h, _ := newTestHarness(t, fake)

	out, err := h.CallToolContext(t.Context(), pluginapi.ToolCall{
		Tool:      ToolTask,
		CallID:    "call-cp-1",
		SessionID: "parent-cp",
		Input:     json.RawMessage(`{"agent":"explore","description":"Deep scan","prompt":"Inspect all modules"}`),
	})
	if err != nil || out.Result.IsError {
		t.Fatalf("dispatch failed: %+v err=%v", out, err)
	}
	var det TaskToolDetails
	_ = json.Unmarshal(out.Result.Details, &det)

	// 1. 首次 max_turns 且无 todo 清单 -> checkpointNudgeTodos 续跑，不终结任务。
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		EventID:   "ev-cp-1",
		SessionID: det.ChildSessionID,
		TurnID:    "turn-cp-1",
		Outcome:   pluginapi.OutcomeCompleted,
		Payload:   json.RawMessage(`{"stopReason":"max_turns"}`),
	}); err != nil {
		t.Fatalf("emit first max_turns failed: %v", err)
	}
	st1 := waitChan(t, fake.startCh, "first checkpoint continuation Start")
	if !st1.IsContinue {
		t.Fatalf("expected IsContinue=true on first checkpoint nudge, got %+v", st1)
	}
	if snap, _ := fake.getTask(det.TaskID); snap.State != pluginapi.CollabTaskStateRunning {
		t.Fatalf("task must remain running after first checkpoint nudge, got %+v", snap)
	}

	// 2. 二次 max_turns 仍无 todo 清单 -> 转入 Salvage 抢救阶段（model.context 注入 salvage 段落，非 yield 工具被拒）。
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		EventID:   "ev-cp-2",
		SessionID: det.ChildSessionID,
		TurnID:    "turn-cp-2",
		Outcome:   pluginapi.OutcomeCompleted,
		Payload:   json.RawMessage(`{"stopReason":"max_turns"}`),
	}); err != nil {
		t.Fatalf("emit second max_turns failed: %v", err)
	}
	st2 := waitChan(t, fake.startCh, "second checkpoint salvage Start")
	if !st2.IsContinue || !strings.Contains(st2.Prompt, "yield") {
		t.Fatalf("expected salvage Start prompt instructing yield, got %+v", st2)
	}

	mcResp, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook:      pluginapi.InterceptModelContext,
		Phase:     pluginapi.PhaseBefore,
		SessionID: det.ChildSessionID,
	})
	if err != nil || !strings.Contains(string(mcResp.Patch), sectionIDSalvage) {
		t.Fatalf("expected salvage prompt section in model.context patch, got patch=%s err=%v", string(mcResp.Patch), err)
	}

	// 3. 活跃期间父会话连续推进 AwaitPollNudgeSteps 步 -> model.context 注入 subagents:await-watch 防轮询提醒。
	var sawAwaitReminder bool
	for range AwaitPollNudgeSteps {
		_, _ = h.Intercept(pluginapi.HookInterceptRequest{
			Hook:      pluginapi.InterceptToolExecute,
			Phase:     pluginapi.PhaseBefore,
			SessionID: "parent-cp",
			Payload:   json.RawMessage(`{"tool":"read"}`),
		})
		resp, err := h.Intercept(pluginapi.HookInterceptRequest{
			Hook:      pluginapi.InterceptModelContext,
			Phase:     pluginapi.PhaseBefore,
			SessionID: "parent-cp",
		})
		if err == nil && strings.Contains(string(resp.Patch), sectionIDAwaitWatch) && strings.Contains(string(resp.Patch), "Stop polling") {
			sawAwaitReminder = true
			break
		}
	}
	if !sawAwaitReminder {
		t.Fatal("expected parent AwaitWatch reminder injected into model.context while subagent active")
	}

	// 4. 三次 max_turns（Salvage 耗尽）-> 强制停跑并记录 StopReason=salvage_exhausted。
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		EventID:   "ev-cp-3",
		SessionID: det.ChildSessionID,
		TurnID:    "turn-cp-3",
		Outcome:   pluginapi.OutcomeCompleted,
		Payload:   json.RawMessage(`{"stopReason":"max_turns"}`),
	}); err != nil {
		t.Fatalf("emit third max_turns failed: %v", err)
	}
	for {
		up := waitChan(t, fake.updateCh, "salvage exhausted update")
		if up.TaskID == det.TaskID && up.State == pluginapi.CollabTaskStateStopped {
			if up.StopReason != "salvage_exhausted" {
				t.Fatalf("expected StopReason=salvage_exhausted, got %+v", up)
			}
			break
		}
	}
}

func TestEnvironmentSectionDeliverySlotAndCommands(t *testing.T) {
	fake := newFakeSubsessionHost()
	fake.seedTask(pluginapi.CollabTaskSnapshot{
		ID:              "sa-slot-1",
		ParentSessionID: "parent-slot",
		ChildSessionID:  "child-slot-1",
		Owner:           PluginID,
		Origin:          pluginapi.CollabTaskOriginLocal,
		Agent:           "review",
		Description:     "Audit PR",
		State:           pluginapi.CollabTaskStateRunning,
		CreatedAt:       100,
		UpdatedAt:       100,
	})
	h, _ := newTestHarness(t, fake)

	// 1. 环境区槽位挂载发布合法 uischema.Document（Slot=environment_section, Priority=20），点击停止按钮立即终止任务。
	envSurf := sessionScopedSurfaceID("parent-slot", EnvSectionSlotID)
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: envSurf,
		SlotID:    EnvSectionSlotID,
		Kind:      pluginapi.UISlotEnvironmentSection,
		SessionID: "parent-slot",
	}); err != nil {
		t.Fatalf("mount env section failed: %v", err)
	}
	var envDoc uischema.Document
	for i := len(h.PublishedUIs()) - 1; i >= 0; i-- {
		pub := h.PublishedUIs()[i]
		if pub.SurfaceID == envSurf && len(pub.Document) > 0 {
			if err := json.Unmarshal(pub.Document, &envDoc); err != nil {
				t.Fatalf("unmarshal env doc: %v", err)
			}
			break
		}
	}
	if envDoc.Slot != uischema.SlotEnvSection || envDoc.Priority != 20 || envDoc.Disabled {
		t.Fatalf("unexpected env section doc: %+v", envDoc)
	}

	// 2. 投递行槽位挂载发布 delivery.updated 载荷并解析批量 reports。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "delivery:parent-slot:1",
		SlotID:    DeliverySlotID,
		Kind:      pluginapi.UISlotAgentDelivery,
		SessionID: "parent-slot",
		Context: json.RawMessage(`{
			"sessionId":"parent-slot",
			"deliveryKind":"subagent",
			"details":{"reports":[{"taskId":"sa-slot-1","agent":"review","description":"Audit PR","status":"done"}]}
		}`),
	}); err != nil {
		t.Fatalf("mount delivery slot failed: %v", err)
	}
	var delivPayload struct {
		Entries []SubagentDeliveryEntry `json:"entries"`
	}
	for i := len(h.PublishedUIs()) - 1; i >= 0; i-- {
		pub := h.PublishedUIs()[i]
		if pub.SurfaceID == "delivery:parent-slot:1" && pub.Event == deliveryUpdatedEvt {
			_ = json.Unmarshal(pub.Payload, &delivPayload)
			break
		}
	}
	if len(delivPayload.Entries) != 1 || delivPayload.Entries[0].TaskID != "sa-slot-1" {
		t.Fatalf("expected parsed delivery entry for sa-slot-1, got %+v", delivPayload.Entries)
	}

	// 3. Cmd+K 命令清单与 stop-all 执行取消活跃任务。
	cmdList, err := h.ListCommands()
	if err != nil || len(cmdList.Commands) != 2 {
		t.Fatalf("expected 2 commands from ListCommands, got %+v err=%v", cmdList, err)
	}
	stopResp, err := h.ExecCommand(pluginapi.CommandExecRequest{
		Command:   CommandStopAll,
		SessionID: "parent-slot",
	})
	if err != nil || !stopResp.Handled {
		t.Fatalf("exec stop-all failed: %+v err=%v", stopResp, err)
	}
	if snap, _ := fake.getTask("sa-slot-1"); snap.State != pluginapi.CollabTaskStateStopped {
		t.Fatalf("expected sa-slot-1 stopped by command, got %+v", snap)
	}
}
