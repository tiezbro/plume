// policy_tools_test.go 重点验证只读角色权限收紧（explore/review/plan/plan-review 与自定义只读角色）、
// 单父最多 4 并发 FIFO 排队与 stop_subagent 释放推进、代际 epoch 防漂移、resume 续跑与 yield 校验重试策略。
package subagents

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func TestStrictReadOnlyPolicyForBuiltinAndCustomRoles(t *testing.T) {
	fake := newFakeSubsessionHost()
	// 注入两种自定义只读角色：一种显式声明 readOnly=true 且混入写/执行工具，另一种仅声明纯只读工具列表。
	fake.workspace[".plume/agents/sec-ro.md"] = `---
name: sec-ro
description: Explicit readOnly role with dirty tool list
readOnly: true
tools: [read, grep, write, edit, multi_edit, delete_file, bash, bash_output]
---
Inspect safely.`
	fake.workspace[".plume/agents/implicit-ro.md"] = `---
name: implicit-ro
description: Custom role with read-only tool policy only
tools: [read, glob]
---
Search files only.`

	h, _ := newTestHarness(t, fake)

	forbidden := []string{"write", "write_file", "edit", "multi_edit", "delete_file", "bash", "bash_output", "task", "stop_subagent"}
	roRoles := []string{"explore", "review", "plan", "plan-review", "sec-ro", "implicit-ro"}

	for _, roleName := range roRoles {
		t.Run(roleName, func(t *testing.T) {
			fake.mu.Lock()
			listBefore := len(fake.listToolReqs)
			launchBefore := len(fake.launchReqs)
			fake.mu.Unlock()

			out, err := h.CallTool(ToolTask, map[string]any{
				"agent":       roleName,
				"description": "Audit " + roleName,
				"prompt":      "Inspect auth module",
			})
			if err != nil {
				t.Fatalf("call task(%s) error: %v", roleName, err)
			}
			if out.Result.IsError {
				t.Fatalf("task(%s) returned error result: %s", roleName, out.Result.Content)
			}

			var det TaskToolDetails
			if err := json.Unmarshal(out.Result.Details, &det); err != nil {
				t.Fatalf("decode task details: %v", err)
			}

			fake.mu.Lock()
			if len(fake.listToolReqs) <= listBefore {
				fake.mu.Unlock()
				t.Fatalf("role %s did not query ListTools before Launch", roleName)
			}
			ltReq := fake.listToolReqs[len(fake.listToolReqs)-1]
			if len(fake.launchReqs) <= launchBefore {
				fake.mu.Unlock()
				t.Fatalf("role %s did not call Launch", roleName)
			}
			launchReq := fake.launchReqs[len(fake.launchReqs)-1]
			fake.mu.Unlock()

			if !ltReq.ReadOnly || ltReq.IncludeMCP {
				t.Fatalf("role %s ListTools must enforce ReadOnly=true and IncludeMCP=false, got readOnly=%v includeMcp=%v", roleName, ltReq.ReadOnly, ltReq.IncludeMCP)
			}
			if !launchReq.ReadOnly {
				t.Fatalf("role %s Launch must enforce ReadOnly=true", roleName)
			}
			for _, bad := range forbidden {
				if slices.Contains(launchReq.ToolAllowlist, bad) {
					t.Fatalf("role %s Launch ToolAllowlist leaked forbidden tool %q: %v", roleName, bad, launchReq.ToolAllowlist)
				}
				if !slices.Contains(launchReq.ToolDenylist, bad) {
					t.Fatalf("role %s Launch ToolDenylist missing forbidden tool %q: %v", roleName, bad, launchReq.ToolDenylist)
				}
			}

			// 验证 tool.execute 同步兜底拦截器：写/执行/嵌套工具必须阻断，只读工具必须补丁 readOnly=true。
			for _, bad := range []string{"write", "edit", "multi_edit", "delete_file", "bash", "task", "stop_subagent"} {
				ic, err := h.Intercept(pluginapi.HookInterceptRequest{
					Hook:      pluginapi.InterceptToolExecute,
					Phase:     pluginapi.PhaseBefore,
					SessionID: det.SessionID,
					Payload:   json.RawMessage(`{"tool":"` + bad + `"}`),
				})
				if err != nil {
					t.Fatalf("intercept %s failed: %v", bad, err)
				}
				if !ic.Block {
					t.Fatalf("role %s InterceptToolExecute must block %q", roleName, bad)
				}
			}

			okIC, err := h.Intercept(pluginapi.HookInterceptRequest{
				Hook:      pluginapi.InterceptToolExecute,
				Phase:     pluginapi.PhaseBefore,
				SessionID: det.SessionID,
				Payload:   json.RawMessage(`{"tool":"read"}`),
			})
			if err != nil || okIC.Block || !strings.Contains(string(okIC.Patch), `"readOnly":true`) {
				t.Fatalf("role %s InterceptToolExecute for read expected readOnly patch, got block=%v patch=%s err=%v", roleName, okIC.Block, string(okIC.Patch), err)
			}

			// 清理刚启动的任务槽位，保证后续子用例不受单父 MaxRunning=4 限制阻塞。
			stopOut, err := h.CallTool(ToolStopSubagent, map[string]any{"id": det.TaskID})
			if err != nil || stopOut.Result.IsError {
				t.Fatalf("cleanup stop_subagent(%s) failed: out=%+v err=%v", det.TaskID, stopOut, err)
			}
		})
	}
}

func TestConcurrencyQueueFIFOPumpAndEpochGuard(t *testing.T) {
	fake := newFakeSubsessionHost()
	h, _ := newTestHarness(t, fake)

	taskIDs := make([]string, 0, 5)
	for i := range 5 {
		out, err := h.CallTool(ToolTask, map[string]any{
			"agent":       "general",
			"description": "Worker task",
			"prompt":      "Run job",
		})
		if err != nil || out.Result.IsError {
			t.Fatalf("dispatch #%d failed: out=%+v err=%v", i+1, out, err)
		}
		var det TaskToolDetails
		if err := json.Unmarshal(out.Result.Details, &det); err != nil {
			t.Fatalf("decode details #%d: %v", i+1, err)
		}
		taskIDs = append(taskIDs, det.TaskID)
		if i < MaxRunning && det.State != string(pluginapi.CollabTaskStateRunning) {
			t.Fatalf("task #%d state = %q, want running", i+1, det.State)
		}
		if i == MaxRunning && det.State != string(pluginapi.CollabTaskStateQueued) {
			t.Fatalf("task #5 state = %q, want queued", det.State)
		}
	}

	fake.mu.Lock()
	launchCount := len(fake.launchReqs)
	fake.mu.Unlock()
	if launchCount != MaxRunning {
		t.Fatalf("expected exactly %d immediate launches, got %d", MaxRunning, launchCount)
	}

	// 停止第 1 个运行中任务，断言 CancelTask(StopSession=true) 被调用且第 5 个排队任务立即推泵启动。
	stopOut, err := h.CallTool(ToolStopSubagent, map[string]any{"id": taskIDs[0]})
	if err != nil || stopOut.Result.IsError {
		t.Fatalf("stop_subagent failed: out=%+v err=%v", stopOut, err)
	}

	fake.mu.Lock()
	if len(fake.cancelReqs) == 0 || !fake.cancelReqs[0].StopSession || fake.cancelReqs[0].TaskID != taskIDs[0] {
		t.Fatalf("unexpected cancel request: %+v", fake.cancelReqs)
	}
	launchAfterStop := len(fake.launchReqs)
	fake.mu.Unlock()
	if launchAfterStop != MaxRunning+1 {
		t.Fatalf("expected 5th queued task to be pumped after stop, got %d launches", launchAfterStop)
	}

	fifth, ok := fake.getTask(taskIDs[4])
	if !ok || fifth.State != pluginapi.CollabTaskStateRunning || fifth.ChildSessionID == "" {
		t.Fatalf("expected 5th task running with child session, got %+v", fifth)
	}

	// 排空前面 stop_subagent 留下的单条 cancel 信号，并预置一条 sidechat 任务以验证跨插件取消隔离。
	_ = waitChan(t, fake.cancelCh, "single stop cancel")
	fake.seedTask(pluginapi.CollabTaskSnapshot{
		ID:              "sidechat-task-1",
		ParentSessionID: "parent-1",
		ChildSessionID:  "sidechat-child-1",
		Owner:           "plume.sidechat",
		Origin:          pluginapi.CollabTaskOriginSideChat,
		Description:     "Active user sidechat",
		State:           pluginapi.CollabTaskStateRunning,
	})

	// 触发父会话停止事件，验证按本插件自有任务 ID 逐条取消（不使用无范围 CancelAll）且绝不误杀 sidechat 任务。
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventSessionStopped,
		EventID:   "ev-parent-stop",
		SessionID: "parent-1",
	}); err != nil {
		t.Fatalf("emit parent stopped: %v", err)
	}
	cancelledIDs := make(map[string]bool, 4)
	for range 4 {
		c := waitChan(t, fake.cancelCh, "subagent own task cancel")
		if c.CancelAll {
			t.Fatalf("parent stop must cancel own task IDs instead of unscoped CancelAll: %+v", c)
		}
		if !c.StopSession || c.TaskID == "" || c.TaskID == "sidechat-task-1" {
			t.Fatalf("unexpected cancel request on parent stop: %+v", c)
		}
		cancelledIDs[c.TaskID] = true
	}
	for _, wantID := range []string{taskIDs[1], taskIDs[2], taskIDs[3], taskIDs[4]} {
		if !cancelledIDs[wantID] {
			t.Fatalf("expected subagent task %q cancelled, got %v", wantID, cancelledIDs)
		}
	}
	sideSnap, ok := fake.getTask("sidechat-task-1")
	if !ok || sideSnap.State != pluginapi.CollabTaskStateRunning {
		t.Fatalf("sidechat task must remain untouched when subagents handles parent stop, got %+v", sideSnap)
	}
}

func TestLaunchLocalOriginReportBackFalseAndWorkspaceCallID(t *testing.T) {
	fake := newFakeSubsessionHost()
	fake.requireWorkspaceCallID = true
	fake.workspace[".plume/agents/strict-ro.md"] = `---
name: strict-ro
description: Workspace role loaded via active tool callId
readOnly: true
tools: [read, grep]
---
Inspect workspace safely.`

	h, _ := newTestHarness(t, fake)

	out, err := h.CallTool(ToolTask, map[string]any{
		"agent":       "strict-ro",
		"description": "Strict callID check",
		"prompt":      "Inspect files",
	})
	if err != nil || out.Result.IsError {
		t.Fatalf("task with strict workspace callId failed: out=%+v err=%v", out, err)
	}
	var det TaskToolDetails
	if err := json.Unmarshal(out.Result.Details, &det); err != nil {
		t.Fatalf("decode task details: %v", err)
	}

	fake.mu.Lock()
	var sawListWithCallID, sawReadWithCallID bool
	for _, wreq := range fake.workspaceReqs {
		if wreq.Action == "list" && strings.TrimSpace(wreq.CallID) != "" {
			sawListWithCallID = true
		}
		if wreq.Action == "read" && strings.TrimSpace(wreq.CallID) != "" {
			sawReadWithCallID = true
		}
	}
	lastLaunch := fake.launchReqs[len(fake.launchReqs)-1]
	fake.mu.Unlock()

	if !sawListWithCallID || !sawReadWithCallID {
		t.Fatalf("expected non-empty callID on workspace.read list and read (list=%v read=%v)", sawListWithCallID, sawReadWithCallID)
	}
	if lastLaunch.Kind != "subagent" || lastLaunch.ReportBack || lastLaunch.Owner != PluginID || !lastLaunch.ReadOnly {
		t.Fatalf("unexpected Launch params: kind=%q reportBack=%v owner=%q readOnly=%v", lastLaunch.Kind, lastLaunch.ReportBack, lastLaunch.Owner, lastLaunch.ReadOnly)
	}
	snap, ok := fake.getTask(det.TaskID)
	if !ok || snap.Origin != pluginapi.CollabTaskOriginLocal {
		t.Fatalf("expected CollabTaskOriginLocal task snapshot, got %+v", snap)
	}

	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "panel-local-1",
		SlotID:    PanelSlotID,
		Kind:      pluginapi.UISlotPanel,
		SessionID: "parent-1",
	}); err != nil {
		t.Fatalf("mount panel failed: %v", err)
	}
	view := latestChildSessionView(t, h.PublishedUIs(), "panel-local-1")
	if view.TaskID != det.TaskID || view.Origin != pluginapi.CollabTaskOriginLocal {
		t.Fatalf("local subagent task must be visible in panel, got %+v", view)
	}
}

func TestTurnFinishedReportBackAndResume(t *testing.T) {
	fake := newFakeSubsessionHost()
	h, _ := newTestHarness(t, fake)

	out, err := h.CallTool(ToolTask, map[string]any{
		"agent":       "general",
		"description": "Initial pass",
		"prompt":      "Analyze build pipeline",
	})
	if err != nil || out.Result.IsError {
		t.Fatalf("dispatch task failed: out=%+v err=%v", out, err)
	}
	var det TaskToolDetails
	_ = json.Unmarshal(out.Result.Details, &det)

	// 模拟子会话完成回合：应更新任务终态为 done 且将 <subagent_result> 推入父会话队列。
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		EventID:   "ev-child-done",
		SessionID: det.SessionID,
		TurnID:    "turn-1",
		Outcome:   pluginapi.OutcomeCompleted,
		Payload:   json.RawMessage(`{"text":"Pipeline looks clean."}`),
	}); err != nil {
		t.Fatalf("emit child turn.finished: %v", err)
	}
	enq := waitChan(t, fake.parentEnqCh, "parent enqueue")
	if enq.ParentSessionID != "parent-1" || enq.TaskID != det.TaskID || !strings.Contains(enq.Text, "<subagent_result") || !strings.Contains(enq.Text, "Pipeline looks clean.") {
		t.Fatalf("unexpected parent enqueue payload: %+v", enq)
	}

	// 同步等待 Reported=true 回写落盘。
	_ = waitChan(t, fake.updateCh, "done update")

	// 续跑同一任务，断言通过 sessions.subsession/start(isContinue=true) 复用原 childSessionID。
	resOut, err := h.CallTool(ToolTask, map[string]any{
		"resume": det.TaskID,
		"prompt": "Now also check release script",
	})
	if err != nil || resOut.Result.IsError {
		t.Fatalf("resume task failed: out=%+v err=%v", resOut, err)
	}
	fake.mu.Lock()
	if len(fake.startReqs) != 1 || !fake.startReqs[0].IsContinue || fake.startReqs[0].SessionID != det.SessionID {
		t.Fatalf("unexpected subsession start request on resume: %+v", fake.startReqs)
	}
	fake.mu.Unlock()
}

func TestYieldSchemaValidationRetriesPermissiveAndStrict(t *testing.T) {
	fake := newFakeSubsessionHost()
	fake.workspace[".plume/agents/strict-checker.md"] = `---
name: strict-checker
description: Strict yield validator
readOnly: true
schemaMode: strict
tools: [read]
output:
  type: object
  required: [verdict]
  properties:
    verdict:
      type: string
      enum: [pass, fail]
---
Validate strictly.`

	h, _ := newTestHarness(t, fake)

	// 1. Permissive 模式（review 内置角色）：前 2 次失败引导重试，第 3 次耗尽重试带 YieldWarnings 接受并持久化。
	revOut, err := h.CallTool(ToolTask, map[string]any{
		"agent":       "review",
		"description": "Review diff",
		"prompt":      "Review patch",
	})
	if err != nil || revOut.Result.IsError {
		t.Fatalf("dispatch review failed: %+v %v", revOut, err)
	}
	var revDet TaskToolDetails
	_ = json.Unmarshal(revOut.Result.Details, &revDet)

	badPayload := json.RawMessage(`{"summary":"missing findings field"}`)
	for attempt := 1; attempt <= 2; attempt++ {
		yOut, err := h.CallToolContext(t.Context(), pluginapi.ToolCall{
			Tool:      ToolYield,
			SessionID: revDet.SessionID,
			Input:     badPayload,
		})
		if err != nil {
			t.Fatalf("yield attempt %d transport error: %v", attempt, err)
		}
		if !yOut.Result.IsError || !strings.Contains(yOut.Result.Content, "findings") {
			t.Fatalf("attempt %d should fail with schema guidance, got %+v", attempt, yOut.Result)
		}
	}
	yThird, err := h.CallToolContext(t.Context(), pluginapi.ToolCall{
		Tool:      ToolYield,
		SessionID: revDet.SessionID,
		Input:     badPayload,
	})
	if err != nil || yThird.Result.IsError || yThird.Result.Terminate != "done" {
		t.Fatalf("3rd permissive yield should accept with warnings and terminate=done, got %+v err=%v", yThird.Result, err)
	}
	revSnap, _ := fake.getTask(revDet.TaskID)
	if len(revSnap.YieldWarnings) == 0 || len(revSnap.Yielded) == 0 {
		t.Fatalf("expected persisted Yielded + YieldWarnings on task ledger, got %+v", revSnap)
	}

	// 2. Strict 模式：前 2 次非法拒收且不终止，第 3 次耗尽重试直接以 failed(yield_rejected) 与 terminate=stop 终止。
	stOut, err := h.CallTool(ToolTask, map[string]any{
		"agent":       "strict-checker",
		"description": "Strict check fail",
		"prompt":      "Check",
	})
	if err != nil || stOut.Result.IsError {
		t.Fatalf("dispatch strict-checker failed: %+v %v", stOut, err)
	}
	var stDet TaskToolDetails
	_ = json.Unmarshal(stOut.Result.Details, &stDet)

	for attempt := 1; attempt <= 2; attempt++ {
		yOut, err := h.CallToolContext(t.Context(), pluginapi.ToolCall{
			Tool:      ToolYield,
			SessionID: stDet.SessionID,
			Input:     json.RawMessage(`{"verdict":"maybe"}`),
		})
		if err != nil || !yOut.Result.IsError || yOut.Result.Terminate != "" {
			t.Fatalf("strict attempt %d must reject without terminating, got %+v err=%v", attempt, yOut.Result, err)
		}
	}
	yExhausted, err := h.CallToolContext(t.Context(), pluginapi.ToolCall{
		Tool:      ToolYield,
		SessionID: stDet.SessionID,
		Input:     json.RawMessage(`{"verdict":"maybe"}`),
	})
	if err != nil || !yExhausted.Result.IsError || yExhausted.Result.Terminate != "stop" {
		t.Fatalf("strict attempt 3 must reject and terminate=stop, got %+v err=%v", yExhausted.Result, err)
	}
	stSnap, _ := fake.getTask(stDet.TaskID)
	if stSnap.State != pluginapi.CollabTaskStateFailed || stSnap.StopReason != "yield_rejected" {
		t.Fatalf("expected failed(yield_rejected) on strict exhaustion, got %+v", stSnap)
	}

	// 3. Strict 模式：重试上限内提交合规载荷通过且零告警。
	stOKOut, err := h.CallTool(ToolTask, map[string]any{
		"agent":       "strict-checker",
		"description": "Strict check ok",
		"prompt":      "Check",
	})
	if err != nil || stOKOut.Result.IsError {
		t.Fatalf("dispatch second strict-checker failed: %+v %v", stOKOut, err)
	}
	var stOKDet TaskToolDetails
	_ = json.Unmarshal(stOKOut.Result.Details, &stOKDet)

	yValid, err := h.CallToolContext(t.Context(), pluginapi.ToolCall{
		Tool:      ToolYield,
		SessionID: stOKDet.SessionID,
		Input:     json.RawMessage(`{"verdict":"pass"}`),
	})
	if err != nil || yValid.Result.IsError || yValid.Result.Terminate != "done" {
		t.Fatalf("valid strict yield must succeed with terminate=done, got %+v err=%v", yValid.Result, err)
	}
	stOKSnap, _ := fake.getTask(stOKDet.TaskID)
	if len(stOKSnap.YieldWarnings) != 0 || string(stOKSnap.Yielded) != `{"verdict":"pass"}` {
		t.Fatalf("unexpected strict task ledger state: %+v", stOKSnap)
	}
	_ = plugintest.WithTimeout(0) // keep import clear if needed
}
