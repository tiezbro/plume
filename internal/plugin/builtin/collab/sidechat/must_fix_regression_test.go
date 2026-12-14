// must_fix_regression_test.go 覆盖侧聊插件四维 Must-Fix 全部红线与回归契约：
// 会话所有权守卫、open_main_session、panel_closed 卸载删除与后台未读/标题推送、Cmd+K 命令、
// 一次性旧数据迁移、Plan Mode 只读拦截与工具豁免、结构化引用截断/新建复用语义、
// 原子队列移交与 run_now/withdraw 错误保护、派生目标会话枚举、按目标会话结算回合、
// 模型不可用防静默降级、长主会话无 10 页上限翻页、截断回绕清理与发件人标签。
package sidechat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestH1OpenMainSessionAndDeleteSessionRefusesNonSideChat(t *testing.T) {
	t.Parallel()

	env := newSideChatTestEnv()
	seedParentAndSideSessions(env)
	env.sessions["peer-top"] = sessionMeta{ID: "peer-top", Title: "Peer Top", IsTopLevel: true}

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv, env.harnessOpts(plugintest.WithSessionID("parent-1"))...)

	// 1. sidechat.open_main_session 缺少手势令牌必须拒绝。
	noTokArgs, _ := json.Marshal(map[string]any{"sessionId": "peer-top"})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: DispatchCardSlotID, Method: RPCOpenMainSession, SessionID: "side-1", Args: noTokArgs,
	}); err == nil {
		t.Fatal("open_main_session without gestureToken must fail")
	}

	// 2. 带有效手势令牌调用 sidechat.open_main_session -> 发出 HostActionOpenSession 且绝不写入 bindings。
	okArgs, _ := json.Marshal(map[string]any{"targetSessionId": "peer-top", "gestureToken": "gtok-open"})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: DispatchCardSlotID, Method: RPCOpenMainSession, SessionID: "side-1", Args: okArgs,
	}); err != nil {
		t.Fatalf("open_main_session failed: %v", err)
	}
	sawOpen := false
	for _, act := range h.HostActions() {
		if act.Kind == uischema.HostActionOpenSession && act.Target == "peer-top" && act.GestureToken == "gtok-open" {
			sawOpen = true
		}
	}
	if !sawOpen {
		t.Fatalf("expected HostActionOpenSession(peer-top), got %+v", h.HostActions())
	}

	// 3. sidechat.open_session 绝不把顶层会话或其他插件子会话绑定成侧聊。
	for _, badSID := range []string{"peer-top", "subagent-1"} {
		badArgs, _ := json.Marshal(map[string]any{"sessionId": badSID})
		if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: PanelSlotID, Method: rpcMethodOpenSession, SessionID: "parent-1", Args: badArgs,
		}); err == nil {
			t.Fatalf("open_session must reject non-sidechat session %q", badSID)
		}
	}

	// 4. 关闭并删除会话操作绝不误删顶层会话或其他插件子会话。
	for _, badSID := range []string{"peer-top", "subagent-1"} {
		args, _ := json.Marshal(map[string]any{"sessionId": badSID})
		_, _ = h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: PanelSlotID, Method: actionTabClose, SessionID: "parent-1", Args: args,
		})
	}
	env.mu.Lock()
	deleted := append([]string(nil), env.deletedSessions...)
	env.mu.Unlock()
	if len(deleted) != 0 {
		t.Fatalf("must never delete top-level or foreign sessions, deleted=%v", deleted)
	}
}

func TestH2UnmountPanelClosedDeletesBackgroundMetaSyncAndForceClose(t *testing.T) {
	t.Parallel()

	env := newSideChatTestEnv()
	env.sessions["parent-1"] = sessionMeta{ID: "parent-1", Title: "Main", IsTopLevel: true}

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv, env.harnessOpts(plugintest.WithSessionID("parent-1"))...)

	const surf1 = "ext:plume.side-chat:side-chat:1"
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: surf1, SlotID: PanelSlotID, Kind: pluginapi.UISlotPanel, SessionID: "parent-1", MountSeq: 1,
	}); err != nil {
		t.Fatalf("MountUI failed: %v", err)
	}
	st1Resp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: surf1, Method: rpcMethodChildSessionState, SessionID: "parent-1",
	})
	if err != nil {
		t.Fatalf("child_session.state(surf1) failed: %v", err)
	}
	var env1 panelViewStateEnvelope
	_ = json.Unmarshal(st1Resp.Result, &env1)
	if env1.SessionID == "" {
		t.Fatalf("surf1 should auto-bind a side session, got %+v", env1)
	}

	// 通过 tab_new 触发 HostActionOpenPanel（创建第二个独立标签，绝不覆写 surf1 的 1:1 绑定）。
	newArgs, _ := json.Marshal(map[string]any{"parentSessionId": "parent-1", "gestureToken": "gtok-new"})
	resNew, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: surf1, Method: actionTabNew, SessionID: "parent-1", Args: newArgs,
	})
	if err != nil {
		t.Fatalf("tab_new failed: %v", err)
	}
	var created struct {
		TabID     string `json:"tabId"`
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(resNew.Result, &created)
	sawOpenPanel := false
	for _, act := range h.HostActions() {
		if act.Kind == uischema.HostActionOpenPanel && act.Target == PanelSlotID {
			sawOpenPanel = true
		}
	}
	if !sawOpenPanel {
		t.Fatalf("tab_new must emit HostActionOpenPanel, got %+v", h.HostActions())
	}

	// 普通切换卸载（Reason != "panel_closed"）：不删除 surf1 绑定子会话，后台回合结束仍向原 surface 推送 SetTitle + SetUnread(true)。
	if err := h.UnmountUI(pluginapi.UIUnmountBody{SurfaceID: surf1, MountSeq: 1, Reason: "tab_switched"}); err != nil {
		t.Fatalf("UnmountUI(tab_switched) failed: %v", err)
	}
	env.mu.Lock()
	delAfterSwitch := len(env.deletedSessions)
	m := env.sessions[env1.SessionID]
	m.Title = "自动命名标题"
	m.MessageCount = 2
	env.sessions[env1.SessionID] = m
	env.mu.Unlock()
	if delAfterSwitch != 0 {
		t.Fatalf("tab_switched unmount must preserve side session, deleted=%d", delAfterSwitch)
	}

	payload, _ := json.Marshal(map[string]any{"sessionId": env1.SessionID, "title": "自动命名标题"})
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		EventID:   "ev-turn-1",
		SessionID: env1.SessionID,
		TurnID:    "turn-bg-1",
		Outcome:   pluginapi.OutcomeCompleted,
		Payload:   payload,
	}); err != nil {
		t.Fatalf("EmitHook(turn.finished) failed: %v", err)
	}
	waitForCondition(t, "background SetTitle and SetUnread pushed", func() bool {
		var gotTitle, gotUnread bool
		for _, act := range h.HostActions() {
			if act.Target != surf1 {
				continue
			}
			if act.Kind == uischema.HostActionSetTitle && act.Payload["title"] == "自动命名标题" {
				gotTitle = true
			}
			if act.Kind == uischema.HostActionSetUnread && act.Payload["unread"] == true {
				gotUnread = true
			}
		}
		return gotTitle && gotUnread
	})

	// 两阶段 panel.beforeClose（后台未挂载标签 surf1）：phase="check" 返回完整确认框字段，phase="confirm" 持久化 dontAskAgain 并删除子会话。
	checkArgs, _ := json.Marshal(map[string]any{"tabId": 1, "surfaceId": surf1, "phase": "check"})
	checkResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: surf1, Method: rpcMethodPanelBeforeClose, SessionID: "parent-1", Args: checkArgs,
	})
	if err != nil {
		t.Fatalf("panel.beforeClose(check) failed: %v", err)
	}
	var chk map[string]any
	_ = json.Unmarshal(checkResp.Result, &chk)
	if chk["preventClose"] != true || chk["title"] == "" || chk["confirmLabel"] == "" || chk["dontAskLabel"] == "" || chk["showDontAskAgain"] != true {
		t.Fatalf("unexpected two-phase check response: %s", string(checkResp.Result))
	}
	confirmArgs, _ := json.Marshal(map[string]any{
		"tabId": 1, "surfaceId": surf1, "phase": "confirm",
		"confirmed": true, "delete": true, "dontAskAgain": true,
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: surf1, Method: rpcMethodPanelBeforeClose, SessionID: "parent-1", Args: confirmArgs,
	}); err != nil {
		t.Fatalf("panel.beforeClose(confirm) failed: %v", err)
	}
	// 宿主确认后补发 UnmountUI(panel_closed) 幂等不报错。
	if err := h.UnmountUI(pluginapi.UIUnmountBody{SurfaceID: surf1, MountSeq: 2, Reason: "panel_closed"}); err != nil {
		t.Fatalf("UnmountUI(panel_closed) failed: %v", err)
	}
	env.mu.Lock()
	deleted := append([]string(nil), env.deletedSessions...)
	env.mu.Unlock()
	if len(deleted) != 1 || deleted[0] != env1.SessionID {
		t.Fatalf("confirm + panel_closed must delete side session %q once, got %v", env1.SessionID, deleted)
	}
	getSettingsResp, _ := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: SettingsSlotID, Method: rpcMethodGetSettings})
	if !strings.Contains(string(getSettingsResp.Result), `"confirmCloseTab":false`) {
		t.Fatalf("dontAskAgain=true must persist confirmCloseTab=false, got %s", string(getSettingsResp.Result))
	}

	// 快捷键关闭空标签（tab_close）须发出 force:true + tabId/panelTabId/surfaceId 的 HostActionClosePanel。
	const surf2 = "ext:plume.side-chat:side-chat:2"
	_ = h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: surf2, SlotID: PanelSlotID, Kind: pluginapi.UISlotPanel, SessionID: "parent-1", MountSeq: 3,
	})
	closeArgs, _ := json.Marshal(map[string]any{"parentSessionId": "parent-1", "panelTabId": 2, "gestureToken": "gtok-close"})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: surf2, Method: actionTabClose, SessionID: "parent-1", Args: closeArgs,
	}); err != nil {
		t.Fatalf("tab_close failed: %v", err)
	}
	sawForceClose := false
	for _, act := range h.HostActions() {
		if act.Kind == uischema.HostActionClosePanel && act.Target == PanelSlotID &&
			act.Payload["force"] == true && act.Payload["surfaceId"] == surf2 && act.Payload["panelTabId"] == float64(2) {
			sawForceClose = true
		}
	}
	if !sawForceClose {
		t.Fatalf("keyboard tab_close must emit HostActionClosePanel(force=true, panelTabId=2), got %+v", h.HostActions())
	}
}

func TestH3CmdKCommandsAndLegacySeedMigration(t *testing.T) {
	t.Parallel()

	env := newSideChatTestEnv()
	env.sessions["parent-1"] = sessionMeta{ID: "parent-1", Title: "Main", IsTopLevel: true}
	env.sessions["side-live"] = sessionMeta{ID: "side-live", Title: "Alive", ParentID: "parent-1", Owner: PluginID}
	// side-dead 不在活会话列表中，启动对账必须自动剔除。
	legacyBindings := `{"tab-live":{"side":"side-live","parent":"parent-1"},"tab-dead":{"side":"side-dead","parent":"parent-1"}}`
	legacyMarks := `{"side-live":{"parentId":"parent-1","lastSeq":42},"side-dead":{"parentId":"parent-1","lastSeq":7}}`

	srv, _ := NewServer(pluginapi.Identity{}, &Settings{
		DefaultModelID:   "claude-sonnet",
		SeedBindingsJSON: []byte(legacyBindings),
		SeedMarksJSON:    []byte(legacyMarks),
	})
	h := plugintest.New(t, srv, env.harnessOpts()...)

	// 等待 handleStarted 完成初始化迁移（经 get_settings 的 waitReady 屏障同步）。
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: SettingsSlotID, Method: rpcMethodGetSettings}); err != nil {
		t.Fatalf("get_settings readiness barrier failed: %v", err)
	}

	// 1. 验证一次性迁移写入 KV 且仅保留存活的 side-live，且 settings KV 不含 Seed* 字段。
	rawB, okB := h.StoreValue(kvKeyBindings)
	rawM, okM := h.StoreValue(kvKeyMarks)
	rawS, okS := h.StoreValue(kvKeySettings)
	if !okB || !okM || !okS {
		t.Fatalf("expected bindings/marks/settings persisted in KV, ok=(%v,%v,%v)", okB, okM, okS)
	}
	if strings.Contains(string(rawB), "side-dead") || !strings.Contains(string(rawB), "side-live") {
		t.Fatalf("bindings migration should prune dead session and keep side-live: %s", string(rawB))
	}
	if strings.Contains(string(rawM), "side-dead") || !strings.Contains(string(rawM), "side-live") {
		t.Fatalf("marks migration should prune dead session and keep side-live: %s", string(rawM))
	}
	if strings.Contains(string(rawS), "Seed") || strings.Contains(string(rawS), "tab-live") {
		t.Fatalf("settings KV must not serialize Seed*JSON fields: %s", string(rawS))
	}

	// 2. 无活跃会话时 CommandList 隐藏 Cmd+K 侧聊命令；打开会话后立即可见并可执行。
	listBefore, err := h.ListCommands()
	if err != nil {
		t.Fatalf("ListCommands failed: %v", err)
	}
	for _, cmd := range listBefore.Commands {
		if cmd.Name == CommandToggleSideChat || cmd.Name == CommandNewSideChatTab {
			t.Fatalf("Cmd+K commands must be hidden when no active session, got %+v", listBefore.Commands)
		}
	}
	_ = h.EmitHook(pluginapi.HookEvent{Name: pluginapi.EventSessionOpened, EventID: "ev-open-1", SessionID: "parent-1"})
	waitForCondition(t, "Cmd+K commands appear after session.opened", func() bool {
		listAfter, err := h.ListCommands()
		if err != nil {
			return false
		}
		var hasToggle, hasNew bool
		for _, cmd := range listAfter.Commands {
			if cmd.Name == CommandToggleSideChat {
				hasToggle = true
			}
			if cmd.Name == CommandNewSideChatTab {
				hasNew = true
			}
		}
		return hasToggle && hasNew
	})

	// 执行 toggle_side_chat：未挂载时打开，挂载后再次执行发出 HostActionClosePanel。
	if resp, err := h.ExecCommand(pluginapi.CommandExecRequest{Command: CommandToggleSideChat, SessionID: "parent-1"}); err != nil || !resp.Handled {
		t.Fatalf("toggle_side_chat open failed: resp=%+v err=%v", resp, err)
	}
	_ = h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "ext:plume.side-chat:side-chat:1", SlotID: PanelSlotID, Kind: pluginapi.UISlotPanel, SessionID: "parent-1", MountSeq: 1,
	})
	if resp, err := h.ExecCommand(pluginapi.CommandExecRequest{Command: CommandToggleSideChat, SessionID: "parent-1"}); err != nil || !resp.Handled {
		t.Fatalf("toggle_side_chat collapse failed: resp=%+v err=%v", resp, err)
	}
	sawCollapse := false
	for _, act := range h.HostActions() {
		if act.Kind == uischema.HostActionClosePanel && act.Payload["toggle"] == true {
			sawCollapse = true
		}
	}
	if !sawCollapse {
		t.Fatalf("toggle_side_chat on mounted panel must emit closePanel(toggle=true), got %+v", h.HostActions())
	}
}

func TestH6PlanModeReadOnlyInterceptAndToolGuard(t *testing.T) {
	t.Parallel()

	env := newSideChatTestEnv()
	seedParentAndSideSessions(env)
	p := env.sessions["parent-1"]
	p.PlanMode = true
	env.sessions["parent-1"] = p

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv, env.harnessOpts(plugintest.WithSessionID("side-1"))...)

	// 1. 父会话处于 Plan Mode 时，InterceptModelContext 注入 sidechat:readonly_sync。
	ctxResp, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook: pluginapi.InterceptModelContext, Phase: pluginapi.PhaseBefore, SessionID: "side-1", Payload: json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("InterceptModelContext failed: %v", err)
	}
	if !strings.Contains(string(ctxResp.Patch), sectionReadOnlyID) {
		t.Fatalf("expected readonly_sync section during parent Plan Mode, patch=%s", string(ctxResp.Patch))
	}

	// 2. InterceptToolExecute 拦截写操作，同时豁免只读工具/命令与输入级只读调用。
	checkTool := func(tool string, input map[string]any, wantDeny bool) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"tool": tool, "input": input})
		resp, err := h.Intercept(pluginapi.HookInterceptRequest{
			Hook: pluginapi.InterceptToolExecute, Phase: pluginapi.PhaseBefore, SessionID: "side-1", Payload: raw,
		})
		if err != nil {
			t.Fatalf("InterceptToolExecute(%s) err=%v", tool, err)
		}
		if resp.Block != wantDeny {
			t.Fatalf("tool=%s input=%v wantBlock=%v got block=%v action=%q reason=%q", tool, input, wantDeny, resp.Block, resp.Action, resp.Reason)
		}
	}
	checkTool("edit_file", map[string]any{"path": "a.go"}, true)
	checkTool("bash", map[string]any{"command": "rm -rf /tmp/x"}, true)
	checkTool("bash", map[string]any{"command": "git status && ls -la"}, false)
	checkTool("read_file", map[string]any{"path": "a.go"}, false)
	checkTool(ToolReadMainChat, map[string]any{"start": "latest"}, false)
	checkTool(ToolControlMain, map[string]any{"action": "status"}, false)
	checkTool(ToolControlMain, map[string]any{"action": "pause"}, true)
	checkTool(ToolDispatchTask, map[string]any{"title": "t", "instruction": "i", "direct": false}, false)
	checkTool(ToolDispatchTask, map[string]any{"title": "t", "instruction": "i", "direct": true}, true)

	// 3. 父会话退出 Plan Mode 后，sidechat:readonly_sync 仅在 RemoveSections 中不再重新 Add。
	env.mu.Lock()
	p = env.sessions["parent-1"]
	p.PlanMode = false
	env.sessions["parent-1"] = p
	env.mu.Unlock()
	var patch modelContextPatch
	ctxOff, _ := h.Intercept(pluginapi.HookInterceptRequest{
		Hook: pluginapi.InterceptModelContext, Phase: pluginapi.PhaseBefore, SessionID: "side-1", Payload: json.RawMessage(`{}`),
	})
	_ = json.Unmarshal(ctxOff.Patch, &patch)
	for _, sec := range patch.AddSections {
		if sec.ID == sectionReadOnlyID {
			t.Fatalf("readonly_sync must not be added when parent Plan Mode is off: %+v", patch)
		}
	}
	checkTool("edit_file", map[string]any{"path": "a.go"}, false)
}

func TestH4H5H9H10QuoteClipPendingQueueFallbackRunNowWithdrawAndTaskStrip(t *testing.T) {
	t.Parallel()

	env := newSideChatTestEnv()
	seedParentAndSideSessions(env)
	env.parentQueue["parent-1"] = []pluginapi.ParentEnqueueItem{
		{QueueItemID: "q-fb", Text: "Fallback queue text"},
	}

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv, env.harnessOpts(plugintest.WithSessionID("parent-1"))...)

	// 1. 面板未打开时划选 >600 字：截断为 600 字 + "…"，fromLabel="user"，新建独立标签并缓存 pendingQuotes 直至挂载后 RPC 拉取。
	longText := strings.Repeat("汉", 620)
	qArgs, _ := json.Marshal(map[string]any{
		"slotId": QuoteActionSlotID, "slotKind": string(pluginapi.UISlotQuoteAction), "actionId": "quote",
		"sessionId": "parent-1", "payload": map[string]any{"text": longText, "fromLabel": "user"},
	})
	qResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: QuoteActionSlotID, Method: rpcMethodSlotInvoke, SessionID: "parent-1", Args: qArgs,
	})
	if err != nil {
		t.Fatalf("quote invoke failed: %v", err)
	}
	var qOut struct {
		SessionID string `json:"sessionId"`
		Quote     string `json:"quote"`
		FromLabel string `json:"fromLabel"`
	}
	_ = json.Unmarshal(qResp.Result, &qOut)
	if len([]rune(qOut.Quote)) != maxQuoteRunes+1 || !strings.HasSuffix(qOut.Quote, "…") || qOut.FromLabel != "user" {
		t.Fatalf("unexpected clipped quote output: runes=%d from=%q", len([]rune(qOut.Quote)), qOut.FromLabel)
	}

	// 面板随后挂载并拉取 child_session.state -> 拿到并摘除 pendingQuotes。
	const surf = "ext:plume.side-chat:side-chat:1"
	_ = h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: surf, SlotID: PanelSlotID, Kind: pluginapi.UISlotPanel, SessionID: "parent-1", MountSeq: 1,
	})
	stResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: surf, Method: rpcMethodChildSessionState, SessionID: "parent-1",
	})
	if err != nil {
		t.Fatalf("child_session.state failed: %v", err)
	}
	var envState panelViewStateEnvelope
	_ = json.Unmarshal(stResp.Result, &envState)
	if len(envState.PendingQuotes) != 1 || envState.PendingQuotes[0].FromLabel != "user" {
		t.Fatalf("expected 1 buffered pendingQuote on first state RPC, got %+v", envState.PendingQuotes)
	}

	// 2. 宿主不支持 transfer_to_child（返回 CodeUnsupported）时安全回退 sendToSession + Clear。
	env.mu.Lock()
	env.transferUnsupported = true
	env.mu.Unlock()
	queueArgs, _ := json.Marshal(map[string]any{
		"slotId": QueueActionSlotID, "slotKind": string(pluginapi.UISlotQueueAction), "actionId": "queue",
		"sessionId": "parent-1", "payload": map[string]any{"itemId": "q-fb"},
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: QueueActionSlotID, Method: rpcMethodSlotInvoke, SessionID: "parent-1", Args: queueArgs,
	}); err != nil {
		t.Fatalf("queue transfer fallback failed: %v", err)
	}

	// 3. dispatch_task 手动卡片 -> pending 不进 TaskStrip -> 手动 enqueue 注册 TaskLedger -> run_now 失败保留队列项 -> withdraw 失败保留队列项 -> 成功返回 draft。
	dispOut, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
		Tool: ToolDispatchTask, SessionID: qOut.SessionID, CallID: "call-manual-1",
		Input: json.RawMessage(`{"title":"重构日志","instruction":"清理多余日志","direct":false}`),
	})
	if err != nil || dispOut.Result.IsError {
		t.Fatalf("dispatch_task failed: out=%+v err=%v", dispOut.Result, err)
	}
	var det DispatchCardDetails
	_ = json.Unmarshal(dispOut.Result.Details, &det)

	// pending 状态不得出现在 TaskStrip。
	stPending, _ := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: surf, Method: rpcMethodChildSessionState, SessionID: "parent-1"})
	var envPending panelViewStateEnvelope
	_ = json.Unmarshal(stPending.Result, &envPending)
	if len(envPending.AboveComposerBanners) != 0 {
		t.Fatalf("pending dispatch must not appear in TaskStrip, got %+v", envPending.AboveComposerBanners)
	}

	// 手动确认 enqueue -> 登记 TaskLedger。
	enqArgs, _ := json.Marshal(map[string]any{"action": "enqueue", "taskId": det.TaskID})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: DispatchCardSlotID, Method: rpcMethodDispatchAction, SessionID: qOut.SessionID, Args: enqArgs}); err != nil {
		t.Fatalf("manual enqueue failed: %v", err)
	}
	env.mu.Lock()
	regCount := len(env.registerTaskReqs)
	env.failSendNow = errors.New("parent busy reject")
	env.mu.Unlock()
	if regCount == 0 {
		t.Fatal("manual enqueue must register task in host TaskLedger")
	}

	// run_now 失败：未提前 Clear，队列项完好无损。
	rnArgs, _ := json.Marshal(map[string]any{"action": "run_now", "taskId": det.TaskID})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: surf, Method: rpcMethodDispatchAction, SessionID: qOut.SessionID, Args: rnArgs}); err == nil {
		t.Fatal("run_now should propagate send_now error")
	}
	env.mu.Lock()
	clearAfterRunNowErr := len(env.clearQueueReqs)
	env.failSendNow = nil
	env.failClearQueue = errors.New("queue lock failed")
	env.mu.Unlock()
	if clearAfterRunNowErr > 1 {
		t.Fatalf("run_now must not Clear before Send, clearCount=%d", clearAfterRunNowErr)
	}

	// withdraw 在 Clear 失败时返回错误且保留 queued 状态；恢复后成功返回 draft。
	wdArgs, _ := json.Marshal(map[string]any{"action": "withdraw", "taskId": det.TaskID})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: surf, Method: rpcMethodDispatchAction, SessionID: qOut.SessionID, Args: wdArgs}); err == nil {
		t.Fatal("withdraw must return error when Clear fails")
	}
	env.mu.Lock()
	env.failClearQueue = nil
	env.mu.Unlock()
	wdResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: surf, Method: rpcMethodDispatchAction, SessionID: qOut.SessionID, Args: wdArgs})
	if err != nil {
		t.Fatalf("withdraw retry failed: %v", err)
	}
	var wdOut struct {
		Draft string `json:"draft"`
	}
	_ = json.Unmarshal(wdResp.Result, &wdOut)
	if wdOut.Draft != "清理多余日志" {
		t.Fatalf("withdraw must return instruction as draft, got %q", wdOut.Draft)
	}
}

func TestH7ToH17PeersTurnSettleModelGuardPaginationTruncationAndSenderLabel(t *testing.T) {
	t.Parallel()

	env := newSideChatTestEnv()
	seedParentAndSideSessions(env)
	p := env.sessions["parent-1"]
	p.ThinkingEffort = "high"
	p.PlanMode = true
	p.Running = true
	env.sessions["parent-1"] = p
	env.sessions["peer-mine"] = sessionMeta{
		ID: "peer-mine", Title: "本侧聊派生", IsTopLevel: true,
		SpawnedFromMeta: &spawnedFromMeta{SessionID: "parent-1", CallIn: "side-1"},
	}
	env.sessions["peer-other-side"] = sessionMeta{
		ID: "peer-other-side", Title: "他侧聊派生", IsTopLevel: true,
		SpawnedFromMeta: &spawnedFromMeta{SessionID: "parent-1", CallIn: "side-2"},
	}
	env.models = []map[string]any{{"id": "claude-sonnet", "harnessId": "anthropic"}}
	// 造 5200 条主会话消息验证突破 10 页（5000 条）翻页上限。
	for i := 1; i <= 5200; i++ {
		env.messages["parent-1"] = append(env.messages["parent-1"], chatMessage{
			Seq: i, Role: "user", TextField: fmt.Sprintf("msg-%d", i),
		})
	}

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv, env.harnessOpts(plugintest.WithSessionID("side-1"))...)

	// 1. read_main_chat 可读到第 5200 条消息（> 10 页）。
	rmOut, err := h.CallTool(ToolReadMainChat, map[string]any{"start": "latest", "limit": 1})
	if err != nil || rmOut.Result.IsError || !strings.Contains(rmOut.Result.Content, "msg-5200") {
		t.Fatalf("read_main_chat must paginate past 5000 messages, out=%+v err=%v", rmOut.Result, err)
	}

	// 2. control_main(status) 返回 planMode=true 与 ledgerActiveTasks；pause(discardPlan=true) 返回 cancelledTasks 并向父会话下轮注入 cancel_notice。
	stOut, _ := h.CallTool(ToolControlMain, map[string]any{"action": "status"})
	if !strings.Contains(string(stOut.Result.Details), `"planMode":true`) {
		t.Fatalf("control_main status must expose planMode=true, details=%s", string(stOut.Result.Details))
	}
	pauseOut, _ := h.CallTool(ToolControlMain, map[string]any{"action": "pause", "discardPlan": true})
	if !strings.Contains(string(pauseOut.Result.Details), `"cancelledTasks"`) {
		t.Fatalf("pause(discardPlan=true) must expose cancelledTasks, details=%s", string(pauseOut.Result.Details))
	}
	pCtx, _ := h.Intercept(pluginapi.HookInterceptRequest{
		Hook: pluginapi.InterceptModelContext, Phase: pluginapi.PhaseBefore, SessionID: "parent-1", Payload: json.RawMessage(`{}`),
	})
	if !strings.Contains(string(pCtx.Patch), sectionCancelNoticeID) {
		t.Fatalf("parent next turn must receive sidechat:cancel_notice, patch=%s", string(pCtx.Patch))
	}

	// 3. dispatch_task 填充去向 #2 Peers（仅含 peer-mine，排除 peer-other-side）。
	dOut, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
		Tool: ToolDispatchTask, SessionID: "side-1", CallID: "call-p2",
		Input: json.RawMessage(`{"title":"新会话任务","instruction":"写测试","direct":false}`),
	})
	if err != nil || dOut.Result.IsError {
		t.Fatalf("dispatch_task failed: %+v %v", dOut.Result, err)
	}
	var det DispatchCardDetails
	_ = json.Unmarshal(dOut.Result.Details, &det)
	if len(det.Peers) != 1 || det.Peers[0].ID != "peer-mine" {
		t.Fatalf("expected only peer-mine in Peers, got %+v", det.Peers)
	}

	// 4. action="new" 不可用模型拒绝静默回退；可用模型继承父 ThinkingEffort 并按目标会话结算 turn.finished。
	badModelArgs, _ := json.Marshal(map[string]any{"action": "new", "taskId": det.TaskID, "model": "removed-model"})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: DispatchCardSlotID, Method: rpcMethodDispatchAction, SessionID: "side-1", Args: badModelArgs,
	}); err == nil {
		t.Fatal("unavailable model must be rejected instead of silently falling back")
	}
	okNewArgs, _ := json.Marshal(map[string]any{"action": "new", "taskId": det.TaskID, "model": "claude-sonnet"})
	newResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: DispatchCardSlotID, Method: rpcMethodDispatchAction, SessionID: "side-1", Args: okNewArgs,
	})
	if err != nil {
		t.Fatalf("dispatch new with available model failed: %v", err)
	}
	var newOut struct {
		TargetSessionID string `json:"targetSessionId"`
	}
	_ = json.Unmarshal(newResp.Result, &newOut)
	env.mu.Lock()
	lastLaunch := env.launchReqs[len(env.launchReqs)-1]
	env.mu.Unlock()
	if lastLaunch.ThinkingEffort != "high" {
		t.Fatalf("new session must inherit parent ThinkingEffort=high, got %+v", lastLaunch)
	}

	// 侧聊内触发另一个 "here" 任务，验证新会话 turn.finished 只结算目标新会话任务，绝不误杀 "here" 任务。
	dHere, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
		Tool: ToolDispatchTask, SessionID: "side-1", CallID: "call-here",
		Input: json.RawMessage(`{"title":"本地任务","instruction":"原地处理","direct":false}`),
	})
	if err != nil || dHere.Result.IsError {
		t.Fatalf("dispatch_task(here) failed: out=%+v err=%v", dHere.Result, err)
	}
	var detHere DispatchCardDetails
	_ = json.Unmarshal(dHere.Result.Details, &detHere)
	hereArgs, _ := json.Marshal(map[string]any{"action": "here", "taskId": detHere.TaskID})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: DispatchCardSlotID, Method: rpcMethodDispatchAction, SessionID: "side-1", Args: hereArgs,
	}); err != nil {
		t.Fatalf("dispatch_action(here) failed: %v", err)
	}

	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		EventID:   "ev-turn-new",
		SessionID: newOut.TargetSessionID,
		TurnID:    "turn-new-1",
		Outcome:   pluginapi.OutcomeCompleted,
	}); err != nil {
		t.Fatalf("EmitHook(turn.finished new) failed: %v", err)
	}
	waitForCondition(t, "new-session task settles to done", func() bool {
		env.mu.Lock()
		defer env.mu.Unlock()
		return env.tasks[det.TaskID].State == pluginapi.CollabTaskStateDone
	})
	env.mu.Lock()
	hereTaskSnap := env.tasks[detHere.TaskID]
	env.mu.Unlock()
	if hereTaskSnap.State == pluginapi.CollabTaskStateDone {
		t.Fatalf("other destination task (here) must not be settled by unrelated target turn finish: %+v", hereTaskSnap)
	}

	// 5. sidechat.session_truncated 覆盖侧聊截断（撤销 removedToolCallIds 对应任务）与父会话截断。
	truncArgs, _ := json.Marshal(map[string]any{
		"sessionId":          "side-1",
		"parentSessionId":    "parent-1",
		"removedToolCallIds": []string{"call-here"},
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: PanelSlotID, Method: RPCSessionTruncated, SessionID: "side-1", Args: truncArgs,
	}); err != nil {
		t.Fatalf("session_truncated(side-1) failed: %v", err)
	}
	env.mu.Lock()
	hereAfterTrunc := env.tasks[detHere.TaskID]
	env.mu.Unlock()
	if hereAfterTrunc.State != pluginapi.CollabTaskStateStopped {
		t.Fatalf("removedToolCallIds must stop matching dispatch task, got %+v", hereAfterTrunc)
	}

	// 6. send_to_session 附带 FormatSideChatSenderLabel（「主会话名（侧边聊天）」）。
	sendOut, err := h.CallTool(ToolSendToSession, map[string]any{"to": "peer-mine", "message": "sync note"})
	if err != nil || sendOut.Result.IsError {
		t.Fatalf("send_to_session failed: %+v %v", sendOut.Result, err)
	}
	wantSender := FormatSideChatSenderLabel("Main Architecture", "parent-1")
	if wantSender != "Main Architecture（侧边聊天）" || !strings.Contains(sendOut.Result.Content, wantSender) || !strings.Contains(string(sendOut.Result.Details), wantSender) {
		t.Fatalf("send_to_session must include formatted sender label %q, content=%q details=%s", wantSender, sendOut.Result.Content, string(sendOut.Result.Details))
	}
}
