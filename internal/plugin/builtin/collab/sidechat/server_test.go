// server_test.go 使用 plugintest 端到端验证 plume.side-chat 的清单契约（MultiInstance: true）、
// 旧设置一次性迁入 KV、划选提问、排队条转侧聊、/side 命令、顶层多实例 1:1 面板绑定、
// child_session.state RPC、定向 panel.beforeClose 及 HostActionSetTitle/HostActionSetUnread 同步。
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

	var foundPanel, foundCard, foundQuote, foundQueue, foundStart, foundSettings bool
	for _, sl := range builtinManifest.UISlots {
		switch sl.Kind {
		case pluginapi.UISlotPanel:
			if sl.ID == PanelSlotID && sl.MultiInstance && sl.Presentation == "" && sl.Entry == "" {
				foundPanel = true
			}
		case pluginapi.UISlotToolCard:
			if sl.ID == DispatchCardSlotID && sl.Presentation == "" && sl.Entry == "" {
				foundCard = true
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
	if !foundPanel || !foundCard || !foundQuote || !foundQueue || !foundStart || !foundSettings {
		t.Fatalf("missing expected UISlots: panel=%t card=%t quote=%t queue=%t start=%t settings=%t",
			foundPanel, foundCard, foundQuote, foundQueue, foundStart, foundSettings)
	}

	// 外置发行清单若含空入口的可挂载视图槽位必须被 ParseManifest 拒绝；补齐隔离 HTML 入口与 uiAssets 后通过校验。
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
	rawRejected, err := json.Marshal(extManifest)
	if err != nil {
		t.Fatalf("marshal rejected external manifest: %v", err)
	}
	if _, err := pluginapi.ParseManifest(rawRejected); err == nil {
		t.Fatal("external manifest with empty-entry panel/tool_card must be rejected by ParseManifest")
	}
	for i := range extManifest.UISlots {
		if pluginapi.IsMountableViewSlot(extManifest.UISlots[i].Kind) {
			entry := "ui/" + extManifest.UISlots[i].ID + ".html"
			extManifest.UISlots[i].Entry = entry
			extManifest.UIAssets = append(extManifest.UIAssets, pluginapi.AssetDigest{
				Path:   entry,
				SHA256: strings.Repeat("b", 64),
				Size:   128,
			})
		}
	}
	rawExt, err := json.Marshal(extManifest)
	if err != nil {
		t.Fatalf("marshal external manifest: %v", err)
	}
	if _, err := pluginapi.ParseManifest(rawExt); err != nil {
		t.Fatalf("externalized manifest failed ParseManifest(): %v", err)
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

	// 1. 首次启动且 KV 为空：旧 Settings 种子一次性迁入插件 KV，且不发布旧声明式设置文档。
	seed := &Settings{DefaultModelID: "claude-sonnet-4", ConfirmCloseTab: boolPtr(false)}
	srv, _ := NewServer(pluginapi.Identity{}, seed)
	h := plugintest.New(t, srv, env.harnessOpts()...)

	// 挂载原生设置视图，校验下发 settings.updated 事件（带 MountSeq，不含旧 Document）。
	const setSurf = "ext:plume.side-chat:settings"
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: setSurf,
		SlotID:    SettingsSlotID,
		Kind:      pluginapi.UISlotNativeSettings,
		MountSeq:  2,
	}); err != nil {
		t.Fatalf("MountUI(settings) failed: %v", err)
	}
	initSetPub := waitForPublishedUI(t, h, "initial settings.updated event", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == setSurf && pub.Event == eventSettingsUpdated
	})
	if initSetPub.MountSeq != 2 || len(initSetPub.Document) != 0 {
		t.Fatalf("settings mount must emit settings.updated with MountSeq=2 and no Document, got %+v", initSetPub)
	}

	// 通过 sidechat.get_settings RPC 核验读写结果。
	getResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: setSurf,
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

	// 2. 通过 sidechat.set_default_model 与 sidechat.set_settings 更新设置、落盘 KV 并推送 settings.updated。
	setArgs, _ := json.Marshal(map[string]any{"defaultModelId": "gpt-5"})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: setSurf,
		Method:    rpcMethodSetDefaultModel,
		Args:      setArgs,
	}); err != nil {
		t.Fatalf("sidechat.set_default_model failed: %v", err)
	}
	waitForPublishedUI(t, h, "updated settings.updated after set_default_model", func(pub pluginapi.UIPublishBody) bool {
		if pub.SurfaceID != setSurf || pub.Event != eventSettingsUpdated {
			return false
		}
		var payload struct {
			DefaultModelID string `json:"defaultModelId"`
		}
		return json.Unmarshal(pub.Payload, &payload) == nil && payload.DefaultModelID == "gpt-5"
	})
	rawKV2, _ := h.StoreValue(kvKeySettings)
	var updated Settings
	if err := json.Unmarshal(rawKV2, &updated); err != nil || updated.DefaultModelID != "gpt-5" {
		t.Fatalf("expected updated defaultModelId=gpt-5 in KV, got %s", string(rawKV2))
	}

	// 3. 第二次启动（KV 已有值 + 传入不同旧 seed）：严禁覆盖已有 KV 设置。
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

func TestQuoteActionCreatesSideChatAndPublishesSingleSessionState(t *testing.T) {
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

	// 挂载顶层单实例面板 ext:plume.side-chat:side-chat:1。
	const surf1 = "ext:plume.side-chat:side-chat:1"
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: surf1,
		SlotID:    PanelSlotID,
		Kind:      pluginapi.UISlotPanel,
		SessionID: "parent-1",
		MountSeq:  10,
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

	if launched.Owner != PluginID || launched.ParentSessionID != "parent-1" || launched.Model != "side-fast-model" || launched.Title != "" {
		t.Fatalf("unexpected launch request (title must stay empty for auto-naming): %+v", launched)
	}
	if draftCount != 0 {
		t.Fatalf("structured quote must not write markdown '> ' via draftToSession, got count=%d text=%q", draftCount, draftText)
	}
	quotePub := waitForPublishedUI(t, h, "structured sidechat.quote event", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == surf1 && pub.Event == eventSideChatQuote
	})
	var qEv struct {
		QuoteID   string `json:"quoteId"`
		SessionID string `json:"sessionId"`
		Quote     string `json:"quote"`
		FromLabel string `json:"fromLabel"`
	}
	if err := json.Unmarshal(quotePub.Payload, &qEv); err != nil || qEv.QuoteID == "" || qEv.SessionID != out.SessionID ||
		!strings.Contains(qEv.Quote, "Explain how mutex lock ordering") || qEv.FromLabel != "assistant" {
		t.Fatalf("unexpected structured quote event: %s", string(quotePub.Payload))
	}

	// 验证向 surf1 推送单子会话快照（Mode==single、无 Tabs/AllowAddTab/HeaderActions、带匹配 MountSeq 与路由信封）。
	panelPub := waitForPublishedUI(t, h, "single child_session view state after quote", func(pub pluginapi.UIPublishBody) bool {
		if pub.SurfaceID != surf1 || pub.Event != eventChildSessionState {
			return false
		}
		var envState panelViewStateEnvelope
		return json.Unmarshal(pub.Payload, &envState) == nil && envState.SessionID == out.SessionID
	})
	if panelPub.MountSeq != 10 {
		t.Fatalf("expected MountSeq=10 on panel publish, got %d", panelPub.MountSeq)
	}
	var state panelViewStateEnvelope
	_ = json.Unmarshal(panelPub.Payload, &state)
	if state.Mode != pluginapi.ChildSessionModeSingle || state.ActiveTabID != out.TabID ||
		len(state.Tabs) != 0 || state.AllowAddTab || len(state.HeaderActions) != 0 ||
		state.SurfaceID != surf1 || state.PanelTabID != 1 {
		t.Fatalf("unexpected single-session ChildSessionViewState: %+v", state)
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

func TestMultiInstanceOneToOneBindingTitleUnreadAndBeforeClose(t *testing.T) {
	t.Parallel()

	env := newSideChatTestEnv()
	env.sessions["parent-1"] = sessionMeta{ID: "parent-1", Title: "Main"}

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv, env.harnessOpts(plugintest.WithSessionID("parent-1"))...)

	// 1. 经 /side 创建第一个带消息的侧聊子会话 side-1，再通过 tab_new 创建第二个空子会话 side-2。
	cmdRes, err := h.ExecCommand(pluginapi.CommandExecRequest{
		Command:   SlashCommandSide,
		Prefix:    "/",
		Args:      "Inspect lock hierarchy",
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

	tab2Resp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: PanelSlotID,
		Method:    actionTabNew,
		SessionID: "parent-1",
	})
	if err != nil {
		t.Fatalf("tab_new RPC failed: %v", err)
	}
	var tab2Data struct {
		TabID     string `json:"tabId"`
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(tab2Resp.Result, &tab2Data)
	if tab2Data.SessionID == "" || tab2Data.SessionID == cmdData.SessionID {
		t.Fatalf("expected distinct second side session, got tab1=%+v tab2=%+v", cmdData, tab2Data)
	}

	// 2. 挂载两个顶层面板实例（:101 与 :102）：按 1:1 分别绑定 side-2（当前活跃）与 side-1，绝不互串。
	const surf1 = "ext:plume.side-chat:side-chat:101"
	const surf2 = "ext:plume.side-chat:side-chat:102"
	ctx1, _ := json.Marshal(map[string]any{"parentSessionId": "parent-1", "sideSessionId": cmdData.SessionID, "tabId": 101})
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: surf1,
		SlotID:    PanelSlotID,
		Kind:      pluginapi.UISlotPanel,
		SessionID: "parent-1",
		MountSeq:  1,
		Context:   ctx1,
	}); err != nil {
		t.Fatalf("MountUI surf1 failed: %v", err)
	}
	ctx2, _ := json.Marshal(map[string]any{"parentSessionId": "parent-1", "sideSessionId": tab2Data.SessionID, "tabId": 102})
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: surf2,
		SlotID:    PanelSlotID,
		Kind:      pluginapi.UISlotPanel,
		SessionID: "parent-1",
		MountSeq:  2,
		Context:   ctx2,
	}); err != nil {
		t.Fatalf("MountUI surf2 failed: %v", err)
	}

	// 3. 验证 child_session.state RPC（携带数值 tabId 与 surfaceId）严格返回各自绑定的单子会话快照。
	for _, tc := range []struct {
		surf   string
		tabNum int
		wantID string
	}{
		{surf1, 101, cmdData.SessionID},
		{surf2, 102, tab2Data.SessionID},
	} {
		args, _ := json.Marshal(map[string]any{
			"surfaceId":       tc.surf,
			"sessionId":       "parent-1",
			"parentSessionId": "parent-1",
			"tabId":           tc.tabNum,
		})
		rpcResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: tc.surf,
			Method:    rpcMethodChildSessionState,
			SessionID: "parent-1",
			Args:      args,
		})
		if err != nil {
			t.Fatalf("child_session.state(%s) failed: %v", tc.surf, err)
		}
		var envState panelViewStateEnvelope
		if err := json.Unmarshal(rpcResp.Result, &envState); err != nil {
			t.Fatalf("decode child_session.state(%s) failed: %v", tc.surf, err)
		}
		if envState.Mode != pluginapi.ChildSessionModeSingle || envState.SessionID != tc.wantID ||
			envState.SurfaceID != tc.surf || envState.PanelTabID != tc.tabNum || len(envState.Tabs) != 0 {
			t.Fatalf("unexpected child_session.state(%s): %+v", tc.surf, envState)
		}
	}

	// 4. 验证 panel.beforeClose 按 req.SurfaceID 精确定位各自绑定的单一 SideID：
	// surf1（绑定有消息的 side-1）阻止关闭，surf2（绑定空消息的 side-2）放行关闭。
	bc1, err := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: surf1, Method: rpcMethodPanelBeforeClose, SessionID: "parent-1"})
	if err != nil {
		t.Fatalf("panel.beforeClose(surf1) failed: %v", err)
	}
	var bc1Res struct {
		PreventClose bool `json:"preventClose"`
		Allow        bool `json:"allow"`
	}
	if err := json.Unmarshal(bc1.Result, &bc1Res); err != nil || !bc1Res.PreventClose || bc1Res.Allow {
		t.Fatalf("non-empty surf1 must preventClose=true, got %s", string(bc1.Result))
	}

	bc2, err := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: surf2, Method: rpcMethodPanelBeforeClose, SessionID: "parent-1"})
	if err != nil {
		t.Fatalf("panel.beforeClose(surf2) failed: %v", err)
	}
	var bc2Res struct {
		PreventClose bool `json:"preventClose"`
		Allow        bool `json:"allow"`
	}
	if err := json.Unmarshal(bc2.Result, &bc2Res); err != nil || bc2Res.PreventClose || !bc2Res.Allow {
		t.Fatalf("empty surf2 must allow close, got %s", string(bc2.Result))
	}

	// 5. 此时活跃标签为 surf2（side-2）；在后台 side-1 上修改标题并触发 turn.finished，
	// 必须定向向 surf1 发出 HostActionSetTitle("Lock Audit") 与 HostActionSetUnread(true)。
	env.mu.Lock()
	s1Meta := env.sessions[cmdData.SessionID]
	s1Meta.Title = "Lock Audit"
	env.sessions[cmdData.SessionID] = s1Meta
	env.mu.Unlock()

	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		EventID:   "ev:turn-side-bg",
		SessionID: cmdData.SessionID,
		TurnID:    "turn:bg-1",
		Outcome:   pluginapi.OutcomeCompleted,
	}); err != nil {
		t.Fatalf("EmitHook(turn.finished) failed: %v", err)
	}

	waitForCondition(t, "HostActionSetTitle and HostActionSetUnread(true) for surf1", func() bool {
		var sawTitle, sawUnread bool
		for _, act := range h.HostActions() {
			if act.Target != surf1 {
				continue
			}
			if act.Kind == uischema.HostActionSetTitle && act.Payload["title"] == "Lock Audit" {
				sawTitle = true
			}
			if act.Kind == uischema.HostActionSetUnread && act.Payload["unread"] == true {
				sawUnread = true
			}
		}
		return sawTitle && sawUnread
	})

	// 6. 切回聚焦 surf1（调用 sidechat.open_session），必须清除未读并同步 HostActionSetUnread(false) 至 surf1。
	openArgs, _ := json.Marshal(map[string]any{"parentSessionId": "parent-1", "sideSessionId": cmdData.SessionID})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: surf1,
		Method:    rpcMethodOpenSession,
		SessionID: "parent-1",
		Args:      openArgs,
	}); err != nil {
		t.Fatalf("sidechat.open_session(surf1) failed: %v", err)
	}

	waitForCondition(t, "HostActionSetUnread(false) after focusing surf1", func() bool {
		actions := h.HostActions()
		for i := len(actions) - 1; i >= 0; i-- {
			act := actions[i]
			if act.Target == surf1 && act.Kind == uischema.HostActionSetUnread {
				return act.Payload["unread"] == false
			}
		}
		return false
	})
}

func TestMountAutoCreatesOneToOneChildSessionsAndRespectsTabKey(t *testing.T) {
	t.Parallel()

	env := newSideChatTestEnv()
	env.sessions["parent-1"] = sessionMeta{ID: "parent-1", Title: "Main"}

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv, env.harnessOpts(plugintest.WithSessionID("parent-1"))...)

	// 1. 首次挂载空白顶层面板 surfA（无现有侧聊标签），应自动创建 1:1 侧聊子会话并发布单子会话快照。
	surfA := "ext:plume.side-chat:side-chat:201"
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: surfA,
		SlotID:    PanelSlotID,
		Kind:      pluginapi.UISlotPanel,
		SessionID: "parent-1",
		MountSeq:  1,
	}); err != nil {
		t.Fatalf("MountUI(surfA) failed: %v", err)
	}
	resA, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: surfA,
		Method:    rpcMethodChildSessionState,
		SessionID: "parent-1",
	})
	if err != nil {
		t.Fatalf("child_session.state(surfA) failed: %v", err)
	}
	var envA panelViewStateEnvelope
	if err := json.Unmarshal(resA.Result, &envA); err != nil || envA.SessionID == "" {
		t.Fatalf("expected auto-created side session for surfA, got %s err=%v", string(resA.Result), err)
	}

	// 2. 再次新开第二个顶层面板 surfB（无 tabKey），不得复用 surfA 已占用的子会话，必须自动新建独立子会话。
	surfB := "ext:plume.side-chat:side-chat:202"
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: surfB,
		SlotID:    PanelSlotID,
		Kind:      pluginapi.UISlotPanel,
		SessionID: "parent-1",
		MountSeq:  2,
	}); err != nil {
		t.Fatalf("MountUI(surfB) failed: %v", err)
	}
	resB, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: surfB,
		Method:    rpcMethodChildSessionState,
		SessionID: "parent-1",
	})
	if err != nil {
		t.Fatalf("child_session.state(surfB) failed: %v", err)
	}
	var envB panelViewStateEnvelope
	if err := json.Unmarshal(resB.Result, &envB); err != nil || envB.SessionID == "" || envB.SessionID == envA.SessionID {
		t.Fatalf("expected distinct auto-created side session for surfB, got A=%q B=%q", envA.SessionID, envB.SessionID)
	}

	// 3. 通过 tabKey 定向挂载 surfC 到 sideA，应精确命中既有绑定而不创建第三个子会话。
	surfC := "ext:plume.side-chat:side-chat:203"
	tabKeyCtx, _ := json.Marshal(map[string]any{
		"tabId":  203,
		"tabKey": "ext:plume.side-chat:side-chat:" + envA.SessionID,
	})
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: surfC,
		SlotID:    PanelSlotID,
		Kind:      pluginapi.UISlotPanel,
		SessionID: "parent-1",
		MountSeq:  3,
		Context:   tabKeyCtx,
	}); err != nil {
		t.Fatalf("MountUI(surfC) failed: %v", err)
	}
	resC, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: surfC,
		Method:    rpcMethodChildSessionState,
		SessionID: "parent-1",
	})
	if err != nil {
		t.Fatalf("child_session.state(surfC) failed: %v", err)
	}
	var envC panelViewStateEnvelope
	if err := json.Unmarshal(resC.Result, &envC); err != nil || envC.SessionID != envA.SessionID {
		t.Fatalf("expected tabKey mount to bind %q, got %+v", envA.SessionID, envC)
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

func TestSlashCommandCloseConfirmDispatchCardEventAndLifecycle(t *testing.T) {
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

	// 2. 挂载 dispatch_task 卡片并核验推送 card.updated 事件（带 MountSeq，无 summaryCard）。
	cardOut, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
		CallID:    "call-disp-1",
		Tool:      ToolDispatchTask,
		SessionID: cmdData.SessionID,
		Input:     json.RawMessage(`{"title":"Check limits","instruction":"Verify capgate tests"}`),
	})
	if err != nil || cardOut.Result.IsError {
		t.Fatalf("dispatch_task failed: out=%+v err=%v", cardOut, err)
	}
	var rawDetMap map[string]any
	if err := json.Unmarshal(cardOut.Result.Details, &rawDetMap); err != nil {
		t.Fatalf("unmarshal dispatch details map failed: %v", err)
	}
	if _, hasLegacy := rawDetMap["summaryCard"]; hasLegacy {
		t.Fatalf("DispatchCardDetails must not contain legacy summaryCard: %s", string(cardOut.Result.Details))
	}
	const cardSurf = "ext:plume.side-chat:dispatch-task-card:call-disp-1"
	cardMountCtx, _ := json.Marshal(map[string]any{"callId": "call-disp-1", "details": json.RawMessage(cardOut.Result.Details)})
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: cardSurf,
		SlotID:    DispatchCardSlotID,
		Kind:      pluginapi.UISlotToolCard,
		SessionID: cmdData.SessionID,
		MountSeq:  6,
		Context:   cardMountCtx,
	}); err != nil {
		t.Fatalf("MountUI dispatch card failed: %v", err)
	}
	cardPub := waitForPublishedUI(t, h, "dispatch card.updated event", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == cardSurf && pub.Event == eventCardUpdated
	})
	if cardPub.MountSeq != 6 {
		t.Fatalf("expected MountSeq=6 on dispatch card.updated, got %d", cardPub.MountSeq)
	}

	// 3. 关闭含消息的第一个标签（ConfirmCloseTab 默认开启）：先弹出 TopBanner 确认，不立即删会话。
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
		return json.Unmarshal(pub.Payload, &st) == nil && len(st.TopBanners) == 1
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

	// 4. 父会话删除事件（session.deleted）：清理剩余绑定与 StartPaneItem。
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
