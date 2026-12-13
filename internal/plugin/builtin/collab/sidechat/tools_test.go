// tools_test.go 使用 plugintest 验证 4 个侧聊专属工具的会话归属拦截、主会话分页只读、
// 控制主会话与清队列、dispatch_task 直排与交办卡动作、跨会话发信及 InterceptModelContext 增量同步。
package sidechat

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func seedParentAndSideSessions(env *sideChatTestEnv) {
	env.sessions["parent-1"] = sessionMeta{
		ID:         "parent-1",
		Title:      "Main Architecture",
		ProjectID:  "proj-1",
		CWD:        "/repo",
		Status:     "running",
		IsTopLevel: true,
	}
	env.sessions["side-1"] = sessionMeta{
		ID:        "side-1",
		Title:     "Side Investigation",
		ParentID:  "parent-1",
		Owner:     PluginID,
		ProjectID: "proj-1",
		CWD:       "/repo",
	}
	env.sessions["subagent-1"] = sessionMeta{
		ID:        "subagent-1",
		Title:     "Subagent Explore",
		ParentID:  "parent-1",
		Owner:     "plume.subagents",
		ProjectID: "proj-1",
		CWD:       "/repo",
	}
}

func TestToolsRejectTopLevelAndForeignChildSessions(t *testing.T) {
	t.Parallel()

	env := newSideChatTestEnv()
	seedParentAndSideSessions(env)
	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv, env.harnessOpts()...)

	cases := []struct {
		tool  string
		input map[string]any
	}{
		{ToolReadMainChat, map[string]any{"start": "latest"}},
		{ToolControlMain, map[string]any{"action": "status"}},
		{ToolDispatchTask, map[string]any{"title": "T", "instruction": "Do work", "direct": true}},
		{ToolSendToSession, map[string]any{"to": "peer-2", "message": "Hello"}},
	}

	for _, callerSID := range []string{"parent-1", "subagent-1"} {
		for _, tc := range cases {
			rawIn, _ := json.Marshal(tc.input)
			out, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
				Tool:      tc.tool,
				SessionID: callerSID,
				Input:     rawIn,
			})
			if err != nil {
				t.Fatalf("unexpected transport error for %s in %s: %v", tc.tool, callerSID, err)
			}
			if !out.Result.IsError || !strings.Contains(out.Result.Content, "only available inside side-chat") {
				t.Fatalf("expected %s to be rejected in %s, got %+v", tc.tool, callerSID, out.Result)
			}
		}
	}

	// 确认被拒绝调用零副作用（未写入父队列、未调用 Peer）。
	env.mu.Lock()
	enqLen := len(env.enqueueReqs)
	peerLen := len(env.peerSendReqs)
	env.mu.Unlock()
	if enqLen != 0 || peerLen != 0 {
		t.Fatalf("rejected tool calls leaked side effects: enqueue=%d peer=%d", enqLen, peerLen)
	}
}

func TestReadMainChatPaginationAndBudget(t *testing.T) {
	t.Parallel()

	env := newSideChatTestEnv()
	seedParentAndSideSessions(env)
	for i := 1; i <= 6; i++ {
		text := fmt.Sprintf("Message %d about %s %s", i, "sidechat", strings.Repeat("x", 3000))
		if i == 4 {
			text = "Special keyword needle-token in message 4"
		}
		env.messages["parent-1"] = append(env.messages["parent-1"], chatMessage{
			Seq:       i,
			Role:      "user",
			TextField: text,
		})
	}

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv, env.harnessOpts(plugintest.WithSessionID("side-1"))...)

	// 1. 超过 12,000 字时自动按 12,000 字/页截断并返回 hasMore=true。
	out, err := h.CallTool(ToolReadMainChat, map[string]any{"start": "oldest", "offset": 0, "limit": 10})
	if err != nil || out.Result.IsError {
		t.Fatalf("read_main_chat failed: out=%+v err=%v", out.Result, err)
	}
	var page ScanPage
	if err := json.Unmarshal(out.Result.Details, &page); err != nil {
		t.Fatalf("decode ScanPage failed: %v", err)
	}
	if runeLen(page.Content) > DefaultPageChars {
		t.Fatalf("page content exceeded 12000 runes: %d", runeLen(page.Content))
	}
	if !page.HasMore || !page.Truncated || page.Returned == 0 {
		t.Fatalf("expected truncated paginated page, got %+v", page)
	}

	// 2. 关键词检索命中单条消息。
	qOut, err := h.CallTool(ToolReadMainChat, map[string]any{"query": "needle-token"})
	if err != nil || qOut.Result.IsError {
		t.Fatalf("read_main_chat query failed: out=%+v err=%v", qOut.Result, err)
	}
	var qPage ScanPage
	_ = json.Unmarshal(qOut.Result.Details, &qPage)
	if qPage.TotalMatches != 1 || !strings.Contains(qPage.Content, "needle-token") {
		t.Fatalf("unexpected query page: %+v", qPage)
	}
}

func TestControlMainStatusPauseResumeAndClearQueue(t *testing.T) {
	t.Parallel()

	env := newSideChatTestEnv()
	seedParentAndSideSessions(env)
	env.parentQueue["parent-1"] = []pluginapi.ParentEnqueueItem{
		{QueueItemID: "q-user", Text: "User item", Origin: "user"},
		{QueueItemID: "q-child", Text: "Side item", Origin: "child", FromPlugin: PluginID},
	}
	env.approvals["parent-1"] = []map[string]any{{"id": "apr-1"}}
	// 故意让假宿主 ListTasks 忽略 Owner 过滤，验证侧聊仍只取消本插件自有任务、绝不误杀 subagents 任务。
	env.ignoreOwnerFilterInListTasks = true
	env.tasks["sc-task-own"] = pluginapi.CollabTaskSnapshot{
		ID:              "sc-task-own",
		ParentSessionID: "parent-1",
		ChildSessionID:  "side-1",
		Owner:           PluginID,
		Origin:          pluginapi.CollabTaskOriginSideChat,
		State:           pluginapi.CollabTaskStateQueued,
	}
	env.tasks["sub-task-foreign"] = pluginapi.CollabTaskSnapshot{
		ID:              "sub-task-foreign",
		ParentSessionID: "parent-1",
		ChildSessionID:  "sub-session-1",
		Owner:           "plume.subagents",
		Origin:          pluginapi.CollabTaskOriginLocal,
		State:           pluginapi.CollabTaskStateRunning,
	}

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv, env.harnessOpts(plugintest.WithSessionID("side-1"))...)

	// 1. status
	stOut, err := h.CallTool(ToolControlMain, map[string]any{"action": "status"})
	if err != nil || stOut.Result.IsError {
		t.Fatalf("control_main status failed: out=%+v err=%v", stOut.Result, err)
	}
	var st struct {
		Running          bool `json:"running"`
		QueuedCount      int  `json:"queuedCount"`
		SideChatQueued   int  `json:"sideChatQueued"`
		PendingApprovals int  `json:"pendingApprovals"`
	}
	_ = json.Unmarshal(stOut.Result.Details, &st)
	if !st.Running || st.QueuedCount != 2 || st.SideChatQueued != 1 || st.PendingApprovals != 1 {
		t.Fatalf("unexpected control_main status: %+v", st)
	}

	// 2. pause + discardPlan=true：停止父会话、仅清空 origin=="child" 的侧聊队列项，且仅按 ID 取消本插件任务（不误杀 subagents）。
	pauseOut, err := h.CallTool(ToolControlMain, map[string]any{"action": "pause", "discardPlan": true})
	if err != nil || pauseOut.Result.IsError {
		t.Fatalf("control_main pause failed: out=%+v err=%v", pauseOut.Result, err)
	}
	env.mu.Lock()
	stopped := append([]string(nil), env.stoppedSessions...)
	remQ := append([]pluginapi.ParentEnqueueItem(nil), env.parentQueue["parent-1"]...)
	cancels := append([]pluginapi.SubsessionCancelTaskRequest(nil), env.cancelReqs...)
	ownTask := env.tasks["sc-task-own"]
	foreignTask := env.tasks["sub-task-foreign"]
	env.mu.Unlock()
	if len(stopped) != 1 || stopped[0] != "parent-1" {
		t.Fatalf("expected parent stopped, got %v", stopped)
	}
	if len(cancels) != 1 || cancels[0].CancelAll || cancels[0].StopSession || cancels[0].TaskID != "sc-task-own" {
		t.Fatalf("expected single scoped cancel for sc-task-own without CancelAll/StopSession, got %+v", cancels)
	}
	if ownTask.State != pluginapi.CollabTaskStateStopped {
		t.Fatalf("expected own sidechat task stopped, got %+v", ownTask)
	}
	if foreignTask.State != pluginapi.CollabTaskStateRunning {
		t.Fatalf("expected foreign subagents task untouched, got %+v", foreignTask)
	}
	if len(remQ) != 1 || remQ[0].QueueItemID != "q-user" {
		t.Fatalf("expected only child queue item cleared, remaining=%+v", remQ)
	}

	// 3. resume：调用 sessions.subsession/start (IsContinue=true) 恢复父会话。
	resOut, err := h.CallTool(ToolControlMain, map[string]any{"action": "resume"})
	if err != nil || resOut.Result.IsError {
		t.Fatalf("control_main resume failed: out=%+v err=%v", resOut.Result, err)
	}
	env.mu.Lock()
	starts := append([]pluginapi.SubsessionStartRequest(nil), env.startReqs...)
	env.mu.Unlock()
	if len(starts) != 1 || starts[0].SessionID != "parent-1" || !starts[0].IsContinue {
		t.Fatalf("expected continue start on parent-1, got %+v", starts)
	}

	// 4. clear_queue：直接清空侧聊父队列。
	env.mu.Lock()
	env.parentQueue["parent-1"] = append(env.parentQueue["parent-1"], pluginapi.ParentEnqueueItem{
		QueueItemID: "q-child-2", Text: "Another side task", Origin: "child",
	})
	env.mu.Unlock()
	clrOut, err := h.CallTool(ToolControlMain, map[string]any{"action": "clear_queue"})
	if err != nil || clrOut.Result.IsError {
		t.Fatalf("control_main clear_queue failed: out=%+v err=%v", clrOut.Result, err)
	}
	var clrRes struct {
		Cleared int `json:"cleared"`
	}
	_ = json.Unmarshal(clrOut.Result.Details, &clrRes)
	if clrRes.Cleared != 1 {
		t.Fatalf("expected cleared=1, got %+v", clrRes)
	}
}

func TestDispatchTaskDirectAndCardActions(t *testing.T) {
	t.Parallel()

	env := newSideChatTestEnv()
	seedParentAndSideSessions(env)

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv, env.harnessOpts(
		plugintest.WithSessionID("side-1"),
		plugintest.WithStore(map[string]any{
			kvKeyBindings: persistedBindings{
				Order:        []string{"tab-1"},
				Items:        map[string]tabBinding{"tab-1": {TabID: "tab-1", ParentID: "parent-1", SideID: "side-1", Title: "Side 1"}},
				ActiveParent: map[string]string{"parent-1": "tab-1"},
			},
		}),
	)...)

	// 1. direct=true：调用 host.ParentQueue().Enqueue 写入父队列、落合成回执并在面板 AboveComposerBanners 展示。
	directOut, err := h.CallTool(ToolDispatchTask, map[string]any{
		"title":       "Apply migration patch",
		"instruction": "Update schema version and run tests",
		"direct":      true,
	})
	if err != nil || directOut.Result.IsError {
		t.Fatalf("dispatch_task(direct) failed: out=%+v err=%v", directOut.Result, err)
	}
	if !strings.Contains(directOut.Result.Content, "Synthetic receipt") {
		t.Fatalf("expected synthetic receipt in tool output, got %q", directOut.Result.Content)
	}
	env.mu.Lock()
	enqCount := len(env.enqueueReqs)
	var enqReq pluginapi.ParentEnqueueRequest
	if enqCount > 0 {
		enqReq = env.enqueueReqs[0]
	}
	env.mu.Unlock()
	if enqCount != 1 || enqReq.ParentSessionID != "parent-1" || enqReq.ChildID != "side-1" || enqReq.Origin != "child" {
		t.Fatalf("unexpected ParentQueue.Enqueue request: count=%d req=%+v", enqCount, enqReq)
	}

	waitForPublishedUI(t, h, "AboveComposerBanners reflects direct dispatch", func(pub pluginapi.UIPublishBody) bool {
		if pub.Event != eventChildSessionState {
			return false
		}
		var st pluginapi.ChildSessionViewState
		return json.Unmarshal(pub.Payload, &st) == nil && len(st.AboveComposerBanners) == 1 && st.AboveComposerBanners[0].Title == "Apply migration patch"
	})

	// 2. direct=false（card 模式）：不立即入队，输出 4 动作交互确认卡，随后通过 sidechat.dispatch_action 逐一验证。
	cardOut, err := h.CallTool(ToolDispatchTask, map[string]any{
		"title":       "Refactor parser",
		"instruction": "Split parser into lexer and ast",
		"direct":      false,
	})
	if err != nil || cardOut.Result.IsError {
		t.Fatalf("dispatch_task(card) failed: out=%+v err=%v", cardOut.Result, err)
	}
	var det DispatchCardDetails
	if err := json.Unmarshal(cardOut.Result.Details, &det); err != nil {
		t.Fatalf("decode DispatchCardDetails failed: %v", err)
	}
	if det.Mode != "card" || det.Status != "pending" || len(det.Actions) != 4 {
		t.Fatalf("unexpected pending dispatch card details: %+v", det)
	}
	env.mu.Lock()
	enqAfterCard := len(env.enqueueReqs)
	env.mu.Unlock()
	if enqAfterCard != 1 {
		t.Fatalf("card mode must not enqueue before user action, got %d enqueues", enqAfterCard)
	}

	// 验证 enqueue / steer / send / withdraw / dismiss 用户动作。
	runCardAction := func(act, taskID string) {
		t.Helper()
		rawArgs, _ := json.Marshal(map[string]any{"action": act, "taskId": taskID})
		if _, rErr := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: DispatchCardSlotID,
			Method:    rpcMethodDispatchAction,
			SessionID: "side-1",
			Args:      rawArgs,
		}); rErr != nil {
			t.Fatalf("sidechat.dispatch_action(%s) failed: %v", act, rErr)
		}
	}
	runCardAction("enqueue", det.TaskID)
	runCardAction("steer", det.TaskID)
	runCardAction("send", det.TaskID)
	runCardAction("withdraw", det.TaskID)
	runCardAction("dismiss", det.TaskID)

	env.mu.Lock()
	enqCnt := len(env.enqueueReqs)
	steerCnt := len(env.steerReqs)
	sendCnt := len(env.sendParentReqs)
	draftCnt := len(env.draftWrites)
	env.mu.Unlock()
	if enqCnt != 2 || steerCnt != 1 || sendCnt != 1 || draftCnt != 1 {
		t.Fatalf("expected enqueue=2 steer=1 send=1 draft=1, got enqueue=%d steer=%d send=%d draft=%d",
			enqCnt, steerCnt, sendCnt, draftCnt)
	}
}

func TestSendToSessionUsesParentPeerAndRejectsArchived(t *testing.T) {
	t.Parallel()

	env := newSideChatTestEnv()
	seedParentAndSideSessions(env)

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv, env.harnessOpts(plugintest.WithSessionID("side-1"))...)

	out, err := h.CallTool(ToolSendToSession, map[string]any{
		"to":      "peer-2",
		"message": "Please verify API compatibility",
	})
	if err != nil || out.Result.IsError {
		t.Fatalf("send_to_session failed: out=%+v err=%v", out.Result, err)
	}
	env.mu.Lock()
	peers := append([]recordedPeerSend(nil), env.peerSendReqs...)
	env.mu.Unlock()
	if len(peers) != 1 || peers[0].SessionID != "parent-1" || peers[0].Req.To != "peer-2" {
		t.Fatalf("expected peer send using parent-1 identity, got %+v", peers)
	}

	// 已归档父会话下的侧聊禁止向外寄信。
	env.mu.Lock()
	p := env.sessions["parent-1"]
	p.Archived = true
	env.sessions["parent-1"] = p
	env.mu.Unlock()

	archOut, err := h.CallTool(ToolSendToSession, map[string]any{
		"to":      "peer-2",
		"message": "Should be blocked",
	})
	if err != nil || !archOut.Result.IsError {
		t.Fatalf("expected archived parent rejection, got out=%+v err=%v", archOut.Result, err)
	}
}

func TestModelContextInterceptDeltaRewindAndParentChanges(t *testing.T) {
	t.Parallel()

	env := newSideChatTestEnv()
	seedParentAndSideSessions(env)
	env.messages["parent-1"] = []chatMessage{
		{Seq: 1, Role: "user", TextField: "First user turn"},
		{Seq: 2, Role: "assistant", TextField: "First assistant answer"},
	}
	env.messages["side-1"] = []chatMessage{
		{
			Seq:  1,
			Role: "user",
			Content: []chatContent{{
				Type:      "tool_result",
				ToolUseID: "tu-1",
				Name:      "edit",
				Changes:   &chatFileChangeRef{Paths: []string{"pkg/api.go"}},
			}},
		},
	}

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv, env.harnessOpts(
		plugintest.WithStore(map[string]any{
			kvKeyBindings: persistedBindings{
				Order:        []string{"tab-1"},
				Items:        map[string]tabBinding{"tab-1": {TabID: "tab-1", ParentID: "parent-1", SideID: "side-1"}},
				ActiveParent: map[string]string{"parent-1": "tab-1"},
			},
		}),
	)...)

	// 1. 侧聊子会话首次拦截：注入 identity 与 <main-chat-delta> 并落盘阅读水位。
	resp1, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook:      pluginapi.InterceptModelContext,
		Phase:     pluginapi.PhaseBefore,
		SessionID: "side-1",
	})
	if err != nil {
		t.Fatalf("Intercept(side-1 #1) failed: %v", err)
	}
	var patch1 modelContextPatch
	if err := json.Unmarshal(resp1.Patch, &patch1); err != nil {
		t.Fatalf("decode patch1 failed: %v", err)
	}
	if len(patch1.AddSections) != 2 || !strings.Contains(patch1.AddSections[1].Text, "First assistant answer") {
		t.Fatalf("expected identity + delta sections, got %+v", patch1.AddSections)
	}
	if _, hasMarks := h.StoreValue(kvKeyMarks); !hasMarks {
		t.Fatal("expected read watermark persisted to KV")
	}

	// 2. 父会话无新消息时，二次拦截不重复注入 delta。
	resp2, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook:      pluginapi.InterceptModelContext,
		Phase:     pluginapi.PhaseBefore,
		SessionID: "side-1",
	})
	if err != nil {
		t.Fatalf("Intercept(side-1 #2) failed: %v", err)
	}
	var patch2 modelContextPatch
	_ = json.Unmarshal(resp2.Patch, &patch2)
	if len(patch2.AddSections) != 1 || patch2.AddSections[0].ID != sectionIdentityID {
		t.Fatalf("expected only identity section when parent unchanged, got %+v", patch2.AddSections)
	}

	// 3. 父会话截断回退后，自动重算并标注 reverted。
	env.mu.Lock()
	env.messages["parent-1"] = []chatMessage{
		{Seq: 1, Role: "user", TextField: "Edited first turn"},
	}
	env.mu.Unlock()
	resp3, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook:      pluginapi.InterceptModelContext,
		Phase:     pluginapi.PhaseBefore,
		SessionID: "side-1",
	})
	if err != nil {
		t.Fatalf("Intercept(side-1 #3) failed: %v", err)
	}
	var patch3 modelContextPatch
	_ = json.Unmarshal(resp3.Patch, &patch3)
	if len(patch3.AddSections) != 2 || !strings.Contains(patch3.AddSections[1].Text, "reverted or edited") {
		t.Fatalf("expected rewound delta section, got %+v", patch3.AddSections)
	}

	// 4. 主会话拦截：检测到侧聊净文件改动并注入一次 <side-chat-changes>，再次无变化不重复注入。
	pResp1, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook:      pluginapi.InterceptModelContext,
		Phase:     pluginapi.PhaseBefore,
		SessionID: "parent-1",
	})
	if err != nil {
		t.Fatalf("Intercept(parent-1 #1) failed: %v", err)
	}
	var pPatch1 modelContextPatch
	_ = json.Unmarshal(pResp1.Patch, &pPatch1)
	if len(pPatch1.AddSections) != 1 || !strings.Contains(pPatch1.AddSections[0].Text, "pkg/api.go") {
		t.Fatalf("expected <side-chat-changes> with pkg/api.go, got %+v", pPatch1.AddSections)
	}

	pResp2, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook:      pluginapi.InterceptModelContext,
		Phase:     pluginapi.PhaseBefore,
		SessionID: "parent-1",
	})
	if err != nil {
		t.Fatalf("Intercept(parent-1 #2) failed: %v", err)
	}
	if len(pResp2.Patch) != 0 {
		t.Fatalf("expected empty patch when side-chat changes already reported, got %s", string(pResp2.Patch))
	}
}

func TestDirectDispatchTaskLedgerSyncOnTurnFinished(t *testing.T) {
	t.Parallel()

	env := newSideChatTestEnv()
	seedParentAndSideSessions(env)
	env.pumpOnEnqueue = true
	env.ignoreOwnerFilterInListTasks = true
	// 同父会话并存 subagents 运行中任务与重启前遗留的侧聊运行中任务，验证按 Owner 精确收敛且不越权。
	env.tasks["sub-foreign-run"] = pluginapi.CollabTaskSnapshot{
		ID: "sub-foreign-run", ParentSessionID: "parent-1", ChildSessionID: "sub-session-2",
		Owner: "plume.subagents", Origin: pluginapi.CollabTaskOriginLocal, State: pluginapi.CollabTaskStateRunning,
	}
	env.tasks["sc-orphan-run"] = pluginapi.CollabTaskSnapshot{
		ID: "sc-orphan-run", ParentSessionID: "parent-1", ChildSessionID: "side-1",
		Owner: PluginID, Origin: pluginapi.CollabTaskOriginSideChat, State: pluginapi.CollabTaskStateRunning,
	}

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv, env.harnessOpts(
		plugintest.WithSessionID("side-1"),
		plugintest.WithStore(map[string]any{
			kvKeyBindings: persistedBindings{
				Order:        []string{"tab-1"},
				Items:        map[string]tabBinding{"tab-1": {TabID: "tab-1", ParentID: "parent-1", SideID: "side-1", Title: "Side 1"}},
				ActiveParent: map[string]string{"parent-1": "tab-1"},
			},
		}),
	)...)

	taskState := func(id string) pluginapi.CollabTaskSnapshot {
		env.mu.Lock()
		defer env.mu.Unlock()
		return env.tasks[id]
	}
	emitParentTurn := func(evID string, outcome pluginapi.HookOutcome) {
		t.Helper()
		if err := h.EmitHook(pluginapi.HookEvent{
			Name: pluginapi.EventTurnFinished, EventID: evID, SessionID: "parent-1", TurnID: evID, Outcome: outcome,
		}); err != nil {
			t.Fatalf("EmitHook(%s) failed: %v", evID, err)
		}
	}

	// 1. direct=true 且父会话空闲（Pumped=true）：登记 running，父回合完成时同步 UpdateTask -> done。
	out1, err := h.CallTool(ToolDispatchTask, map[string]any{
		"title": "Run migration", "instruction": "Apply migration and verify", "direct": true,
	})
	if err != nil || out1.Result.IsError {
		t.Fatalf("dispatch_task #1 failed: out=%+v err=%v", out1.Result, err)
	}
	var det1 DispatchCardDetails
	if err := json.Unmarshal(out1.Result.Details, &det1); err != nil {
		t.Fatalf("decode det1 failed: %v", err)
	}
	if reg := taskState(det1.TaskID); reg.Owner != PluginID || reg.State != pluginapi.CollabTaskStateRunning {
		t.Fatalf("expected registered running sidechat task, got %+v", reg)
	}

	emitParentTurn("ev:parent-done", pluginapi.OutcomeCompleted)
	waitForCondition(t, "direct task1 and orphan synced to done", func() bool {
		return taskState(det1.TaskID).State == pluginapi.CollabTaskStateDone &&
			taskState("sc-orphan-run").State == pluginapi.CollabTaskStateDone
	})
	if done1 := taskState(det1.TaskID); done1.StopReason != "completed" {
		t.Fatalf("expected task1 stopReason=completed, got %+v", done1)
	}
	if foreign := taskState("sub-foreign-run"); foreign.State != pluginapi.CollabTaskStateRunning {
		t.Fatalf("expected foreign subagents task untouched, got %+v", foreign)
	}

	// 2. direct=true 排队态（Pumped=false）：队列未出队时保持 queued；出队运行后随父回合取消落 stopped。
	env.mu.Lock()
	env.pumpOnEnqueue = false
	beforeListCnt := len(env.listTaskReqs)
	env.mu.Unlock()
	out2, err := h.CallTool(ToolDispatchTask, map[string]any{
		"title": "Queued follow-up", "instruction": "Verify edge cases", "direct": true,
	})
	if err != nil || out2.Result.IsError {
		t.Fatalf("dispatch_task #2 failed: out=%+v err=%v", out2.Result, err)
	}
	var det2 DispatchCardDetails
	_ = json.Unmarshal(out2.Result.Details, &det2)

	emitParentTurn("ev:parent-still-queued", pluginapi.OutcomeCompleted)
	waitForCondition(t, "onTurnFinished processed while task2 still queued", func() bool {
		env.mu.Lock()
		defer env.mu.Unlock()
		return len(env.listTaskReqs) > beforeListCnt
	})
	if q := taskState(det2.TaskID); q.State != pluginapi.CollabTaskStateQueued {
		t.Fatalf("expected task2 to remain queued while still in parent queue, got %+v", q)
	}

	// 模拟宿主出队推泵进入下一回合 -> 推进为 running，再随父回合取消同步 UpdateTask 落 stopped。
	env.mu.Lock()
	env.parentQueue["parent-1"] = nil
	env.mu.Unlock()
	emitParentTurn("ev:parent-pumped", pluginapi.OutcomeCompleted)
	waitForCondition(t, "task2 advanced to running after queue pop", func() bool {
		return taskState(det2.TaskID).State == pluginapi.CollabTaskStateRunning
	})

	emitParentTurn("ev:parent-cancelled", pluginapi.OutcomeCancelled)
	waitForCondition(t, "task2 synced to stopped on parent cancel", func() bool {
		return taskState(det2.TaskID).State == pluginapi.CollabTaskStateStopped
	})
	if stopped2 := taskState(det2.TaskID); stopped2.StopReason != "parent_turn_cancelled" {
		t.Fatalf("expected stopReason=parent_turn_cancelled, got %+v", stopped2)
	}
	if foreign := taskState("sub-foreign-run"); foreign.State != pluginapi.CollabTaskStateRunning {
		t.Fatalf("expected foreign subagents task still untouched, got %+v", foreign)
	}
}
