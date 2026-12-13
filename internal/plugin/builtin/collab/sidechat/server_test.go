// server_test.go 使用 plugintest 端到端验证 plume.side-chat 的清单契约、旧设置一次性迁入 KV、
// 划选提问、排队条转侧聊、/side 命令、多标签 child_session 面板发布、关标签确认与生命周期钩子。
package sidechat

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestManifestAndContractSpecValidation(t *testing.T) {
	t.Parallel()

	_, builtinManifest := NewServer(pluginapi.Identity{})
	if builtinManifest.ID != PluginID || builtinManifest.Version != DefaultVersion {
		t.Fatalf("unexpected builtin identity: %s@%s", builtinManifest.ID, builtinManifest.Version)
	}

	// 验证注入外部发行身份与产物声明后，清单完整通过 v2.2 严格校验。
	extID := pluginapi.Identity{ID: "com.acme.sidechat", Version: "1.2.3", API: pluginapi.V2_2Range}
	extManifest, runStream := ContractSpec(extID)
	if runStream == nil {
		t.Fatal("ContractSpec returned nil runStream")
	}
	extManifest.Artifacts = map[string]pluginapi.Artifact{
		"darwin-arm64": {
			Path:   "bin/darwin-arm64/plugin",
			SHA256: strings.Repeat("a", 64),
			Size:   1024,
		},
	}
	if err := extManifest.Validate(); err != nil {
		t.Fatalf("externalized manifest failed Validate(): %v", err)
	}

	var foundPanel, foundQuote, foundQueue, foundStart, foundSettings bool
	for _, sl := range builtinManifest.UISlots {
		switch sl.Kind {
		case pluginapi.UISlotPanel:
			if sl.ID == PanelSlotID && sl.Presentation == pluginapi.PresentationHostNative && sl.NativeView == pluginapi.NativeViewChildSession {
				foundPanel = true
			}
		case pluginapi.UISlotQuoteAction:
			foundQuote = true
		case pluginapi.UISlotQueueAction:
			foundQueue = true
		case pluginapi.UISlotStartPaneItem:
			foundStart = true
		case pluginapi.UISlotNativeSettings:
			if sl.ID == SettingsSlotID {
				foundSettings = true
			}
		}
	}
	if !foundPanel || !foundQuote || !foundQueue || !foundStart || !foundSettings {
		t.Fatalf("missing expected UISlots: panel=%t quote=%t queue=%t start=%t settings=%t",
			foundPanel, foundQuote, foundQueue, foundStart, foundSettings)
	}

	// 验证 ContractSpec 双向流运行器可独立完成握手并优雅关闭。
	h2pR, h2pW := io.Pipe()
	p2hR, p2hW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- runStream(ctx, h2pR, p2hW)
	}()
	cancel()
	_ = h2pW.Close()
	_ = p2hR.Close()
	<-done
}

func TestSettingsOneTimeSeedMigrationAndRPCs(t *testing.T) {
	t.Parallel()

	env := newSideChatTestEnv()
	env.models = []map[string]any{
		{"id": "claude-sonnet-4", "name": "Claude Sonnet 4", "provider": "Anthropic"},
		{"id": "gpt-5", "name": "GPT-5", "provider": "OpenAI"},
	}

	// 1. 首次启动且 KV 为空：旧 Settings 种子一次性迁入插件 KV。
	seed := &Settings{DefaultModelID: "claude-sonnet-4", ConfirmCloseTab: boolPtr(false)}
	srv, _ := NewServer(pluginapi.Identity{}, seed)
	h := plugintest.New(t, srv, env.harnessOpts()...)

	// 通过同步 RPC 等待启动初始化完成并核验读写结果。
	getResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    rpcMethodGetSettings,
	})
	if err != nil {
		t.Fatalf("sidechat.get_settings failed: %v", err)
	}
	var got struct {
		DefaultModelID  string `json:"defaultModelId"`
		ConfirmCloseTab bool   `json:"confirmCloseTab"`
	}
	if err := json.Unmarshal(getResp.Result, &got); err != nil {
		t.Fatalf("decode get_settings failed: %v", err)
	}
	if got.DefaultModelID != "claude-sonnet-4" || got.ConfirmCloseTab {
		t.Fatalf("expected migrated seed settings, got %+v", got)
	}

	rawKV, ok := h.StoreValue(kvKeySettings)
	if !ok {
		t.Fatal("expected first startup to persist migrated seed into KV store")
	}
	var persisted Settings
	if err := json.Unmarshal(rawKV, &persisted); err != nil || persisted.DefaultModelID != "claude-sonnet-4" || persisted.ConfirmCloseEnabled() {
		t.Fatalf("unexpected persisted KV settings: %s", string(rawKV))
	}

	// 2. 通过 sidechat.set_default_model 修改默认模型并落盘 KV。
	setArgs, _ := json.Marshal(map[string]any{"defaultModelId": "gpt-5"})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    rpcMethodSetDefaultModel,
		Args:      setArgs,
	}); err != nil {
		t.Fatalf("sidechat.set_default_model failed: %v", err)
	}
	rawKV2, _ := h.StoreValue(kvKeySettings)
	var updated Settings
	if err := json.Unmarshal(rawKV2, &updated); err != nil || updated.DefaultModelID != "gpt-5" {
		t.Fatalf("expected updated defaultModelId=gpt-5 in KV, got %s", string(rawKV2))
	}

	// 3. 切换语言到 en 并核验 native_settings 同步更新。
	if err := h.EmitStateSync(pluginapi.StateSyncBody{
		Scope: pluginapi.StateScopeLocale,
		Data:  json.RawMessage(`{"locale":"en"}`),
	}); err != nil {
		t.Fatalf("EmitStateSync(locale) failed: %v", err)
	}
	waitForPublishedUI(t, h, "english settings document", func(pub pluginapi.UIPublishBody) bool {
		if pub.SurfaceID != SettingsSlotID || len(pub.Document) == 0 {
			return false
		}
		doc, decErr := uischema.DecodeDocument(pub.Document)
		return decErr == nil && doc.Title == "Side Chat"
	})

	// 4. 第二次启动（KV 已有值 + 传入不同旧 seed）：严禁覆盖已有 KV 设置。
	srv2, _ := NewServer(pluginapi.Identity{}, &Settings{DefaultModelID: "legacy-old-model", ConfirmCloseTab: boolPtr(true)})
	h2 := plugintest.New(t, srv2, env.harnessOpts(plugintest.WithStore(map[string]any{
		kvKeySettings: updated,
	}))...)
	getResp2, err := h2.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    rpcMethodGetSettings,
	})
	if err != nil {
		t.Fatalf("second startup get_settings failed: %v", err)
	}
	var got2 struct {
		DefaultModelID  string `json:"defaultModelId"`
		ConfirmCloseTab bool   `json:"confirmCloseTab"`
	}
	_ = json.Unmarshal(getResp2.Result, &got2)
	if got2.DefaultModelID != "gpt-5" || got2.ConfirmCloseTab {
		t.Fatalf("existing KV settings must not be overwritten by legacy seed; got %+v", got2)
	}
}

func TestQuoteActionCreatesSideChatAndPublishesChildSessionState(t *testing.T) {
	t.Parallel()

	env := newSideChatTestEnv()
	env.sessions["parent-1"] = sessionMeta{
		ID:        "parent-1",
		Title:     "Main Feature",
		ProjectID: "proj-1",
		CWD:       "/repo",
		Model:     "main-model",
	}

	srv, _ := NewServer(pluginapi.Identity{}, &Settings{DefaultModelID: "side-fast-model"})
	h := plugintest.New(t, srv, env.harnessOpts(plugintest.WithSessionID("parent-1"))...)

	// 挂载 child_session 原生面板。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "ext:plume.side-chat:side-chat:1",
		SlotID:    PanelSlotID,
		Kind:      pluginapi.UISlotPanel,
		SessionID: "parent-1",
	}); err != nil {
		t.Fatalf("MountUI panel failed: %v", err)
	}

	// 触发划选动作（slot.invoke quote_action）。
	slotArgs, _ := json.Marshal(map[string]any{
		"slotId":    QuoteActionSlotID,
		"slotKind":  string(pluginapi.UISlotQuoteAction),
		"actionId":  "quote",
		"sessionId": "parent-1",
		"payload":   map[string]any{"text": "Explain how mutex lock ordering prevents deadlocks"},
	})
	resp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: QuoteActionSlotID,
		Method:    rpcMethodSlotInvoke,
		SessionID: "parent-1",
		Args:      slotArgs,
	})
	if err != nil {
		t.Fatalf("quote slot.invoke failed: %v", err)
	}
	var out struct {
		OK        bool   `json:"ok"`
		TabID     string `json:"tabId"`
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(resp.Result, &out); err != nil || !out.OK || out.SessionID == "" {
		t.Fatalf("unexpected quote action response: %s", string(resp.Result))
	}

	// 验证通过 sessions.subsession/launch 创建了 Owner==plume.side-chat 且使用默认模型的子会话。
	env.mu.Lock()
	if len(env.launchReqs) != 1 {
		env.mu.Unlock()
		t.Fatalf("expected 1 subsession launch, got %d", len(env.launchReqs))
	}
	launched := env.launchReqs[0]
	draftCount := len(env.draftWrites)
	var draftText string
	if draftCount > 0 {
		draftText = env.draftWrites[0].Text
	}
	env.mu.Unlock()

	if launched.Owner != PluginID || launched.ParentSessionID != "parent-1" || launched.Model != "side-fast-model" {
		t.Fatalf("unexpected launch request: %+v", launched)
	}
	if draftCount != 1 || !strings.Contains(draftText, "> Explain how mutex lock ordering") {
		t.Fatalf("expected quoted draft in side-chat, got count=%d text=%q", draftCount, draftText)
	}

	// 验证已向面板推送 ChildSessionViewState（Mode==tabs、包含新建标签与当前激活 SessionID）并发布 StartPaneItem。
	panelPub := waitForPublishedUI(t, h, "child_session view state after quote", func(pub pluginapi.UIPublishBody) bool {
		if pub.SurfaceID != "ext:plume.side-chat:side-chat:1" || pub.Event != eventChildSessionState {
			return false
		}
		var st pluginapi.ChildSessionViewState
		return json.Unmarshal(pub.Payload, &st) == nil && st.SessionID == out.SessionID && len(st.Tabs) == 1
	})
	var state pluginapi.ChildSessionViewState
	_ = json.Unmarshal(panelPub.Payload, &state)
	if state.Mode != pluginapi.ChildSessionModeTabs || state.ViewKind != pluginapi.NativeViewChildSession || state.ActiveTabID != out.TabID {
		t.Fatalf("unexpected ChildSessionViewState: %+v", state)
	}

	waitForPublishedUI(t, h, "start_pane_item published", func(pub pluginapi.UIPublishBody) bool {
		return pub.SlotID == string(uischema.SlotStartPaneItem) && len(pub.Document) > 0
	})

	// 第二次划选应复用当前活跃侧聊标签，不再重复派生新子会话。
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: QuoteActionSlotID,
		Method:    rpcMethodSlotInvoke,
		SessionID: "parent-1",
		Args:      slotArgs,
	}); err != nil {
		t.Fatalf("second quote action failed: %v", err)
	}
	env.mu.Lock()
	launchCount := len(env.launchReqs)
	env.mu.Unlock()
	if launchCount != 1 {
		t.Fatalf("second quote should reuse active tab, got %d launches", launchCount)
	}
}

func TestQueueActionTransfersItemAndPreservesOnSendError(t *testing.T) {
	t.Parallel()

	env := newSideChatTestEnv()
	env.sessions["parent-1"] = sessionMeta{ID: "parent-1", Title: "Main"}
	env.parentQueue["parent-1"] = []pluginapi.ParentEnqueueItem{
		{QueueItemID: "q-keep", Text: "Refactor config loader"},
		{QueueItemID: "q-move", Text: "Check SQLite migration index"},
	}

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv, env.harnessOpts(plugintest.WithSessionID("parent-1"))...)

	// 1. 正常转侧聊（省略 payload.text 以验证从 parent.enqueue/list 自动反查正文）：先发侧聊再清理父队列。
	queueArgs, _ := json.Marshal(map[string]any{
		"slotId":    QueueActionSlotID,
		"slotKind":  string(pluginapi.UISlotQueueAction),
		"actionId":  "queue",
		"sessionId": "parent-1",
		"payload":   map[string]any{"itemId": "q-move"},
	})
	resp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: QueueActionSlotID,
		Method:    rpcMethodSlotInvoke,
		SessionID: "parent-1",
		Args:      queueArgs,
	})
	if err != nil {
		t.Fatalf("queue slot.invoke failed: %v", err)
	}
	var out struct {
		OK        bool   `json:"ok"`
		SessionID string `json:"sessionId"`
		Cleared   int    `json:"cleared"`
	}
	_ = json.Unmarshal(resp.Result, &out)
	if !out.OK || out.SessionID == "" || out.Cleared != 1 {
		t.Fatalf("unexpected queue transfer output: %s", string(resp.Result))
	}

	env.mu.Lock()
	remaining := append([]pluginapi.ParentEnqueueItem(nil), env.parentQueue["parent-1"]...)
	sent := append([]pluginsdk.SessionSendRequest(nil), env.sentWrites...)
	env.mu.Unlock()
	if len(sent) != 1 || sent[0].Text != "Check SQLite migration index" {
		t.Fatalf("expected queue item text sent to side-chat, got %+v", sent)
	}
	if len(remaining) != 1 || remaining[0].QueueItemID != "q-keep" {
		t.Fatalf("expected only q-move cleared from parent queue, got %+v", remaining)
	}

	// 2. 负面保护：目标侧聊发送失败时，绝不可删除原父会话排队项。
	env.mu.Lock()
	env.failSendFor[out.SessionID] = errors.New("engine unavailable")
	env.mu.Unlock()

	failArgs, _ := json.Marshal(map[string]any{
		"slotId":    QueueActionSlotID,
		"slotKind":  string(pluginapi.UISlotQueueAction),
		"actionId":  "queue",
		"sessionId": "parent-1",
		"payload":   map[string]any{"itemId": "q-keep", "text": "Refactor config loader"},
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: QueueActionSlotID,
		Method:    rpcMethodSlotInvoke,
		SessionID: "parent-1",
		Args:      failArgs,
	}); err == nil {
		t.Fatal("expected error when side-chat send fails")
	}
	env.mu.Lock()
	remainingAfterFail := len(env.parentQueue["parent-1"])
	env.mu.Unlock()
	if remainingAfterFail != 1 {
		t.Fatalf("source queue item must remain intact on send error, got %d items", remainingAfterFail)
	}
}

func TestSlashCommandMultiTabCloseConfirmAndLifecycle(t *testing.T) {
	t.Parallel()

	env := newSideChatTestEnv()
	env.sessions["parent-1"] = sessionMeta{ID: "parent-1", Title: "Main"}

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv, env.harnessOpts(plugintest.WithSessionID("parent-1"))...)

	// 1. 验证 command.list 声明 /side 与 /btw，执行 /side 带问题派生新侧聊标签。
	cmdList, err := h.ListCommands()
	if err != nil {
		t.Fatalf("ListCommands failed: %v", err)
	}
	if len(cmdList.Commands) < 2 || cmdList.Commands[0].Name != SlashCommandSide {
		t.Fatalf("unexpected commands: %+v", cmdList.Commands)
	}

	cmdRes, err := h.ExecCommand(pluginapi.CommandExecRequest{
		Command:   SlashCommandSide,
		Prefix:    "/",
		Args:      "How does capgate rate-limit?",
		SessionID: "parent-1",
	})
	if err != nil || !cmdRes.Handled {
		t.Fatalf("/side exec failed: res=%+v err=%v", cmdRes, err)
	}
	var cmdData struct {
		TabID     string `json:"tabId"`
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(cmdRes.Data, &cmdData)
	if cmdData.TabID == "" || cmdData.SessionID == "" {
		t.Fatalf("unexpected /side response data: %s", string(cmdRes.Data))
	}

	// 2. 新建第二个空标签并挂载面板，随后在后台第一个标签触发 turn.finished 应点亮未读圆点。
	if err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: PanelSlotID,
		SlotID:    PanelSlotID,
		ActionID:  actionTabNew,
		SessionID: "parent-1",
	}); err != nil {
		t.Fatalf("tab_new failed: %v", err)
	}
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		EventID:   "ev:turn-side-1",
		SessionID: cmdData.SessionID,
		TurnID:    "turn:1",
		Outcome:   pluginapi.OutcomeCompleted,
	}); err != nil {
		t.Fatalf("EmitHook(turn.finished) failed: %v", err)
	}
	waitForPublishedUI(t, h, "unread dot on background side tab", func(pub pluginapi.UIPublishBody) bool {
		if pub.Event != eventChildSessionState {
			return false
		}
		var st pluginapi.ChildSessionViewState
		if json.Unmarshal(pub.Payload, &st) != nil {
			return false
		}
		for _, tab := range st.Tabs {
			if tab.SessionID == cmdData.SessionID && tab.Unread {
				return true
			}
		}
		return false
	})

	// 3. 通过 sidechat.open_session 恢复并激活第一个标签，应清除未读圆点。
	openArgs, _ := json.Marshal(map[string]any{"parentSessionId": "parent-1", "sideSessionId": cmdData.SessionID})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: PanelSlotID,
		Method:    rpcMethodOpenSession,
		SessionID: "parent-1",
		Args:      openArgs,
	}); err != nil {
		t.Fatalf("sidechat.open_session failed: %v", err)
	}
	waitForPublishedUI(t, h, "unread cleared after open_session", func(pub pluginapi.UIPublishBody) bool {
		if pub.Event != eventChildSessionState {
			return false
		}
		var st pluginapi.ChildSessionViewState
		if json.Unmarshal(pub.Payload, &st) != nil || st.SessionID != cmdData.SessionID {
			return false
		}
		for _, tab := range st.Tabs {
			if tab.SessionID == cmdData.SessionID && !tab.Unread {
				return true
			}
		}
		return false
	})

	// 4. 关闭面板前确认 RPC：当前激活的侧聊含消息且 ConfirmCloseTab 默认开启，应返回 preventClose=true。
	bcResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: PanelSlotID,
		Method:    rpcMethodPanelBeforeClose,
		SessionID: "parent-1",
	})
	if err != nil {
		t.Fatalf("panel.beforeClose failed: %v", err)
	}
	var bcData struct {
		PreventClose bool `json:"preventClose"`
		Allow        bool `json:"allow"`
	}
	if err := json.Unmarshal(bcResp.Result, &bcData); err != nil || !bcData.PreventClose || bcData.Allow {
		t.Fatalf("expected panel.beforeClose preventClose=true, got %s", string(bcResp.Result))
	}

	// 关闭含消息的第一个标签（ConfirmCloseTab 默认开启）：先弹出 TopBanner 确认，不立即删会话。
	closePayload, _ := json.Marshal(map[string]any{"tabId": cmdData.TabID})
	if err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: PanelSlotID,
		SlotID:    PanelSlotID,
		ActionID:  actionTabClose,
		SessionID: "parent-1",
		Payload:   closePayload,
	}); err != nil {
		t.Fatalf("tab_close failed: %v", err)
	}
	waitForPublishedUI(t, h, "close confirmation banner shown", func(pub pluginapi.UIPublishBody) bool {
		if pub.Event != eventChildSessionState {
			return false
		}
		var st pluginapi.ChildSessionViewState
		return json.Unmarshal(pub.Payload, &st) == nil && len(st.TopBanners) == 1 && len(st.Tabs) == 2
	})

	// 点击「不再询问并关闭」：删除该子会话且将 ConfirmCloseTab=false 持久化到 KV。
	if err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: PanelSlotID,
		SlotID:    PanelSlotID,
		ActionID:  actionTabCloseDontAsk,
		SessionID: "parent-1",
	}); err != nil {
		t.Fatalf("tab_close_dont_ask failed: %v", err)
	}
	env.mu.Lock()
	deleted := append([]string(nil), env.deletedSessions...)
	env.mu.Unlock()
	if len(deleted) != 1 || deleted[0] != cmdData.SessionID {
		t.Fatalf("expected deleted side session %s, got %+v", cmdData.SessionID, deleted)
	}

	// 5. 父会话删除事件（session.deleted）：清理剩余绑定与 StartPaneItem。
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventSessionDeleted,
		EventID:   "ev:del-parent",
		SessionID: "parent-1",
	}); err != nil {
		t.Fatalf("EmitHook(session.deleted) failed: %v", err)
	}
	waitForPublishedUI(t, h, "start_pane_item disabled after parent deleted", func(pub pluginapi.UIPublishBody) bool {
		if pub.SlotID != string(uischema.SlotStartPaneItem) || len(pub.Document) == 0 {
			return false
		}
		doc, decErr := uischema.DecodeDocument(pub.Document)
		return decErr == nil && doc.Disabled
	})
}
