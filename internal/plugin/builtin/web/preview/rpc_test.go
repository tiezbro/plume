// rpc_test.go 通过 plugintest 端到端验证 preview 工具预检门禁与发布、model.context 脏状态注入、
// web_surface.state/sync_mount/tweaks/action（含移窗 MountSeq 拒绝、重置调参、关闭页签不丢快照）与 slot.invoke。
package preview

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestPreviewToolCheckGatePublishAndStartPane(t *testing.T) {
	fake := newFakePreviewHost()
	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithSessionID("sess-preview"),
		plugintest.WithCapabilities(allPreviewCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapWebPreview, fake.handleCapability),
	)

	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "surf-card-1",
		SlotID:    CardSlotID,
		Kind:      pluginapi.UISlotToolCard,
		SessionID: "sess-preview",
		MountSeq:  1,
	}); err != nil {
		t.Fatalf("MountUI card failed: %v", err)
	}

	// 1. check=true 存在运行期异常：返回 IsError=true、附截图 MediaRef，且阻断凭 id 发布。
	badCheck, err := h.CallTool(ToolName, map[string]any{
		"id":    "broken-card",
		"title": "Broken Widget",
		"html":  "<script>THROW_ERR;CONSOLE_ERR;</script>",
		"check": true,
	})
	if err != nil {
		t.Fatalf("CallTool bad check rpc error: %v", err)
	}
	if !badCheck.Result.IsError {
		t.Fatalf("expected failed check to set IsError=true, got %+v", badCheck.Result)
	}
	if len(badCheck.Result.Images) != 1 || !strings.HasPrefix(badCheck.Result.Images[0].MediaURI, "media://sess-preview/") {
		t.Fatalf("expected check screenshot MediaRef attached, got %+v", badCheck.Result.Images)
	}
	var badDet CardDetails
	if err := json.Unmarshal(badCheck.Result.Details, &badDet); err != nil || !badDet.Check || badDet.CheckedOK || badDet.Published {
		t.Fatalf("unexpected bad check details: %+v err=%v", badDet, err)
	}

	blockedPub, err := h.CallTool(ToolName, map[string]any{"id": "broken-card"})
	if err != nil {
		t.Fatalf("CallTool blocked publish rpc error: %v", err)
	}
	if !blockedPub.Result.IsError {
		t.Fatalf("expected publish of failed-check snapshot blocked, got %+v", blockedPub.Result)
	}

	// 2. 修复后 check=true 通过：返回 OK 并附截图 MediaRef。
	goodCheck, err := h.CallTool(ToolName, map[string]any{
		"id":     "demo-chart",
		"title":  "Live Chart",
		"html":   "<div>ok</div>",
		"height": 420,
		"check":  true,
		"state":  map[string]any{"zoom": 1},
	})
	if err != nil || goodCheck.Result.IsError {
		t.Fatalf("expected clean check to succeed, err=%v res=%+v", err, goodCheck.Result)
	}
	if len(goodCheck.Result.Images) != 1 || goodCheck.Result.Images[0].MimeType != "image/png" {
		t.Fatalf("expected check screenshot attached, got %+v", goodCheck.Result.Images)
	}

	// 3. 凭 id 发布：写入结构化 Details、同步刷新 StartPaneItem 并推送 ui.publish 实时刷新事件。
	pubRes, err := h.CallTool(ToolName, map[string]any{"id": "demo-chart"})
	if err != nil || pubRes.Result.IsError {
		t.Fatalf("publish by id failed: err=%v res=%+v", err, pubRes.Result)
	}
	var pubDet CardDetails
	if err := json.Unmarshal(pubRes.Result.Details, &pubDet); err != nil {
		t.Fatalf("unmarshal publish details: %v", err)
	}
	if pubDet.SnapshotID != "demo-chart" || pubDet.Title != "Live Chart" ||
		pubDet.SourceKind != "html" || pubDet.Height != 420 || !pubDet.CheckedOK || !pubDet.Published {
		t.Fatalf("unexpected publish details: %+v", pubDet)
	}

	_, startDoc := waitForPublishedDoc(t, h, "start-pane artifact published", func(_ pluginapi.UIPublishBody, doc uischema.Document) bool {
		return doc.Slot == uischema.SlotStartPaneItem && !doc.Disabled &&
			doc.StartPaneItem != nil && doc.StartPaneItem.ID == "demo-chart"
	})
	if startDoc.StartPaneItem.Kind != "artifact" ||
		startDoc.StartPaneItem.TargetSlotID != "" ||
		startDoc.StartPaneItem.TargetPath != "" ||
		startDoc.StartPaneItem.ActionID != actionOpenSnapshot ||
		startDoc.StartPaneItem.SessionID != "sess-preview" {
		t.Fatalf("unexpected StartPaneItem: %+v", startDoc.StartPaneItem)
	}

	pubEv := waitForPublishedEvent(t, h, "web_surface published update event", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "surf-card-1" && pub.Event == eventSurfaceUpdated && strings.Contains(string(pub.Payload), `"published"`)
	})
	var evBody map[string]any
	if err := json.Unmarshal(pubEv.Payload, &evBody); err != nil {
		t.Fatalf("unmarshal update event payload: %v", err)
	}
	if _, hasMode := evBody["mode"]; hasMode {
		t.Fatalf("incremental eventSurfaceUpdated must not include mode field: %s", string(pubEv.Payload))
	}
	if evBody["refresh"] != true || evBody["snapshotId"] != "demo-chart" {
		t.Fatalf("unexpected incremental update payload: %s", string(pubEv.Payload))
	}

	// 4. 直接发布模式（多文件虚拟映射）与非法来源本地拦截。
	directPub, err := h.CallTool(ToolName, map[string]any{
		"id":    "direct-app",
		"title": "Direct Widget",
		"files": map[string]string{
			"index.html": "<h1>Direct</h1>",
			"app.js":     "console.log('ready')",
		},
	})
	if err != nil || directPub.Result.IsError {
		t.Fatalf("direct publish failed: err=%v res=%+v", err, directPub.Result)
	}
	var directDet CardDetails
	if err := json.Unmarshal(directPub.Result.Details, &directDet); err != nil || !directDet.Published || directDet.SourceKind != "files" {
		t.Fatalf("unexpected direct publish details: %+v err=%v", directDet, err)
	}

	conflict, err := h.CallTool(ToolName, map[string]any{"html": "<p>a</p>", "path": "/tmp/a.html"})
	if err != nil || !conflict.Result.IsError {
		t.Fatalf("expected conflicting sources rejected, err=%v res=%+v", err, conflict.Result)
	}
}

func TestModelContextDirtyStateInjection(t *testing.T) {
	fake := newFakePreviewHost()
	fake.seedDirty("sess-ctx", pluginapi.PreviewStateChangeView{
		SnapshotID: "demo-chart",
		Title:      "Live Chart",
		State:      json.RawMessage(`{"selected":"Q4","zoom":2}`),
		Version:    3,
	})

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithSessionID("sess-ctx"),
		plugintest.WithCapabilities(allPreviewCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapWebPreview, fake.handleCapability),
	)

	// 同轮纯 tool_result 续步不消费脏状态，避免破坏前缀缓存。
	toolStepPayload := json.RawMessage(`{"messages":[{"role":"user","content":[{"type":"tool_result"}]}]}`)
	toolStepResp, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook:      pluginapi.InterceptModelContext,
		Phase:     pluginapi.PhaseBefore,
		SessionID: "sess-ctx",
		Payload:   toolStepPayload,
	})
	if err != nil {
		t.Fatalf("Intercept (tool_result step) failed: %v", err)
	}
	var toolStepPatch ModelContextPatch
	if err := json.Unmarshal(toolStepResp.Patch, &toolStepPatch); err != nil {
		t.Fatalf("unmarshal patch: %v", err)
	}
	if len(toolStepPatch.AddSections) != 1 || toolStepPatch.AddSections[0].ID != promptSectionGuideID {
		t.Fatalf("expected only guide section on tool_result step, got %+v", toolStepPatch.AddSections)
	}

	// 新一轮用户消息入口原子取出脏状态并注入 <preview-state-changes>。
	userPayload := json.RawMessage(`{"messages":[{"role":"user","content":[{"type":"text"}]}]}`)
	userResp, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook:      pluginapi.InterceptModelContext,
		Phase:     pluginapi.PhaseBefore,
		SessionID: "sess-ctx",
		Payload:   userPayload,
	})
	if err != nil {
		t.Fatalf("Intercept (user turn) failed: %v", err)
	}
	var userPatch ModelContextPatch
	if err := json.Unmarshal(userResp.Patch, &userPatch); err != nil {
		t.Fatalf("unmarshal user patch: %v", err)
	}
	if len(userPatch.AddSections) != 2 || userPatch.AddSections[1].ID != promptSectionStateChangesID {
		t.Fatalf("expected guide + state-changes sections, got %+v", userPatch.AddSections)
	}
	injected := userPatch.AddSections[1].Text
	if !strings.Contains(injected, "<preview-state-changes>") ||
		!strings.Contains(injected, "demo-chart (Live Chart) v3 state:") ||
		!strings.Contains(injected, `"selected":"Q4"`) {
		t.Fatalf("unexpected injected state block: %s", injected)
	}

	// 原子消费后再次调用不再重复注入。
	secondResp, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook:      pluginapi.InterceptModelContext,
		Phase:     pluginapi.PhaseBefore,
		SessionID: "sess-ctx",
		Payload:   userPayload,
	})
	if err != nil {
		t.Fatalf("second Intercept failed: %v", err)
	}
	var secondPatch ModelContextPatch
	if err := json.Unmarshal(secondResp.Patch, &secondPatch); err != nil {
		t.Fatalf("unmarshal second patch: %v", err)
	}
	if len(secondPatch.AddSections) != 1 {
		t.Fatalf("expected drained dirty state not re-injected, got %+v", secondPatch.AddSections)
	}
}

func TestWebSurfaceRPCMountSeqGuardTweaksActionsAndPanelClosePreservesSnapshot(t *testing.T) {
	fake := newFakePreviewHost()
	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithSessionID("sess-ui"),
		plugintest.WithCapabilities(allPreviewCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapWebPreview, fake.handleCapability),
	)

	pub, err := h.CallTool(ToolName, map[string]any{
		"id":    "wave-sim",
		"title": "Wave Simulator",
		"html":  "<canvas></canvas>",
		"state": map[string]any{"theme": "dark"},
	})
	if err != nil || pub.Result.IsError {
		t.Fatalf("publish wave-sim failed: err=%v res=%+v", err, pub.Result)
	}
	fake.seedTweakSchema("wave-sim", pluginapi.PreviewTweakSchema{
		Groups: []pluginapi.PreviewTweakGroup{{
			ID:    "sim",
			Title: "Simulation",
			Controls: []pluginapi.PreviewTweakControl{
				{Key: "speed", Label: "Speed", Type: "slider", Value: 1.0, Min: 0, Max: 5, Step: 0.5},
				{Key: "wireframe", Label: "Wireframe", Type: "toggle", Value: false},
			},
		}},
	})

	// 1. sync_mount 登记初始挂载 MountSeq=1，随后移窗弹出递增至 MountSeq=2。
	sync1Raw, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "surf-panel-1",
		Method:    pluginapi.WebSurfaceRPCSyncMount,
		SessionID: "sess-ui",
		Args:      json.RawMessage(`{"resourceId":"wave-sim","mountSeq":1,"isPanel":true,"visible":true,"width":640,"height":480}`),
	})
	if err != nil {
		t.Fatalf("sync_mount #1 failed: %v", err)
	}
	var sync1 pluginapi.WebSurfaceSyncMountResponse
	if err := json.Unmarshal(sync1Raw.Result, &sync1); err != nil || !sync1.OK || sync1.MountSeq != 1 {
		t.Fatalf("unexpected sync_mount #1 response: %+v err=%v", sync1, err)
	}

	sync2Raw, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "surf-panel-1",
		Method:    pluginapi.WebSurfaceRPCSyncMount,
		SessionID: "sess-ui",
		Args:      json.RawMessage(`{"resourceId":"wave-sim","mountSeq":2,"popout":true,"windowId":"win-pop-1","isPanel":true,"visible":true}`),
	})
	if err != nil {
		t.Fatalf("sync_mount #2 (popout) failed: %v", err)
	}
	var sync2 pluginapi.WebSurfaceSyncMountResponse
	if err := json.Unmarshal(sync2Raw.Result, &sync2); err != nil || !sync2.OK || sync2.MountSeq != 2 || !sync2.ReloadNeeded {
		t.Fatalf("unexpected sync_mount #2 response: %+v err=%v", sync2, err)
	}

	// 2. 移窗 MountSeq 递增后，所有旧 MountSeq 请求（state / sync_mount / tweaks / action）必须全部拒绝！
	_, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "surf-panel-1",
		Method:    pluginapi.WebSurfaceRPCState,
		SessionID: "sess-ui",
		Args:      json.RawMessage(`{"resourceId":"wave-sim","mountSeq":1}`),
	})
	assertPluginErrorCode(t, err, pluginapi.CodeInvalidArgument)

	_, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "surf-panel-1",
		Method:    pluginapi.WebSurfaceRPCState,
		SessionID: "sess-ui",
		Args:      json.RawMessage(`{"resourceId":"wave-sim"}`),
	})
	assertPluginErrorCode(t, err, pluginapi.CodeInvalidArgument)

	_, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "surf-panel-1",
		Method:    pluginapi.WebSurfaceRPCSyncMount,
		SessionID: "sess-ui",
		Args:      json.RawMessage(`{"resourceId":"wave-sim","mountSeq":1,"isPanel":true}`),
	})
	assertPluginErrorCode(t, err, pluginapi.CodeInvalidArgument)

	_, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "surf-panel-1",
		Method:    pluginapi.WebSurfaceRPCTweaks,
		SessionID: "sess-ui",
		Args:      json.RawMessage(`{"resourceId":"wave-sim","mountSeq":1,"values":{"speed":3.5}}`),
	})
	assertPluginErrorCode(t, err, pluginapi.CodeInvalidArgument)

	_, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "surf-panel-1",
		Method:    pluginapi.WebSurfaceRPCAction,
		SessionID: "sess-ui",
		Args:      json.RawMessage(`{"actionId":"toggle_tweaks","resourceId":"wave-sim","mountSeq":1}`),
	})
	assertPluginErrorCode(t, err, pluginapi.CodeInvalidArgument)

	// 3. 使用最新 MountSeq=2 执行 tweaks 更新、send=true 生成修改草稿与 reset=true 重置。
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "surf-panel-1",
		Method:    pluginapi.WebSurfaceRPCTweaks,
		SessionID: "sess-ui",
		Args:      json.RawMessage(`{"resourceId":"wave-sim","mountSeq":2,"values":{"speed":2.5,"wireframe":true}}`),
	}); err != nil {
		t.Fatalf("tweaks update with current mountSeq=2 failed: %v", err)
	}

	sendRaw, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "surf-panel-1",
		Method:    pluginapi.WebSurfaceRPCTweaks,
		SessionID: "sess-ui",
		Args:      json.RawMessage(`{"resourceId":"wave-sim","mountSeq":2,"send":true}`),
	})
	if err != nil {
		t.Fatalf("tweaks send failed: %v", err)
	}
	var sendResp pluginapi.WebSurfaceActionResponse
	if err := json.Unmarshal(sendRaw.Result, &sendResp); err != nil || !sendResp.OK {
		t.Fatalf("unexpected tweaks send resp: %+v err=%v", sendResp, err)
	}
	if sendResp.DraftText != "" {
		t.Fatalf("tweaks send must not overwrite composer draft, got DraftText=%q", sendResp.DraftText)
	}
	fake.mu.Lock()
	lastTweakCall := fake.tweakCalls[len(fake.tweakCalls)-1]
	fake.mu.Unlock()
	if !strings.Contains(lastTweakCall.SendText, "wave-sim") ||
		!strings.Contains(lastTweakCall.SendText, "speed = 2.5") ||
		!strings.Contains(lastTweakCall.SendText, "wireframe = true") {
		t.Fatalf("unexpected tweak SendText forwarded to host: %q", lastTweakCall.SendText)
	}

	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "surf-panel-1",
		Method:    pluginapi.WebSurfaceRPCTweaks,
		SessionID: "sess-ui",
		Args:      json.RawMessage(`{"resourceId":"wave-sim","mountSeq":2,"reset":true}`),
	}); err != nil {
		t.Fatalf("tweaks reset failed: %v", err)
	}

	// 4. activate/deactivate/toggle_tweaks/move_to_panel/capture_copy/return_from_panel 全动作覆盖。
	for _, act := range []string{"activate", "deactivate", "toggle_tweaks"} {
		if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: "surf-panel-1",
			Method:    pluginapi.WebSurfaceRPCAction,
			SessionID: "sess-ui",
			Args:      json.RawMessage(`{"actionId":"` + act + `","resourceId":"wave-sim","mountSeq":2}`),
		}); err != nil {
			t.Fatalf("action %s failed: %v", act, err)
		}
	}

	stateRaw, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "surf-panel-1",
		Method:    pluginapi.WebSurfaceRPCState,
		SessionID: "sess-ui",
		Args:      json.RawMessage(`{"resourceId":"wave-sim","mountSeq":2}`),
	})
	if err != nil {
		t.Fatalf("web_surface.state failed: %v", err)
	}
	var st pluginapi.WebSurfaceStateResponse
	if err := json.Unmarshal(stateRaw.Result, &st); err != nil {
		t.Fatalf("unmarshal state resp: %v", err)
	}
	if st.Mode != "preview" || st.ActiveID != "wave-sim" || st.MountSeq != 2 || !st.TweakOpen || len(st.Artifacts) != 1 {
		t.Fatalf("unexpected web_surface.state: %+v", st)
	}

	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "surf-panel-1",
		Method:    pluginapi.WebSurfaceRPCAction,
		SessionID: "sess-ui",
		Args:      json.RawMessage(`{"actionId":"move_to_panel","resourceId":"wave-sim","mountSeq":2,"gestureToken":"gest-move-1"}`),
	}); err != nil {
		t.Fatalf("move_to_panel failed: %v", err)
	}
	waitForHostAction(t, h, "HostActionSetTitle(Wave Simulator)", func(act uischema.HostAction) bool {
		return act.Kind == uischema.HostActionSetTitle && act.Target == PanelSlotID && act.Payload["title"] == "Wave Simulator"
	})
	actions := h.HostActions()
	var openCount int
	for _, act := range actions {
		if act.Kind == uischema.HostActionOpenPanel && act.Target == PanelSlotID {
			openCount++
		}
	}
	if openCount != 1 {
		t.Fatalf("expected HostActionOpenPanel(%s), got %+v", PanelSlotID, actions)
	}

	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "surf-panel-1",
		Method:    pluginapi.WebSurfaceRPCAction,
		SessionID: "sess-ui",
		Args:      json.RawMessage(`{"actionId":"capture_copy","resourceId":"wave-sim","mountSeq":2}`),
	}); err != nil {
		t.Fatalf("capture_copy failed: %v", err)
	}
	fake.mu.Lock()
	capCount := len(fake.captures)
	fullPage := capCount > 0 && fake.captures[0].FullPage
	fake.mu.Unlock()
	if capCount != 1 || !fullPage {
		t.Fatalf("expected FullPage=true capture call, got count=%d fullPage=%v", capCount, fullPage)
	}

	// 5. 迟到的旧 MountSeq=1 卸载通知必须被忽略，不能释放 MountSeq=2 的活视图。
	fake.mu.Lock()
	ctrlBeforeStale := len(fake.controls)
	fake.mu.Unlock()
	if err := h.UnmountUI(pluginapi.UIUnmountBody{
		SurfaceID: "surf-panel-1",
		MountSeq:  1,
		Reason:    "stale_unmount",
	}); err != nil {
		t.Fatalf("stale UnmountUI failed: %v", err)
	}
	fake.mu.Lock()
	ctrlAfterStale := len(fake.controls)
	fake.mu.Unlock()
	if ctrlAfterStale != ctrlBeforeStale {
		t.Fatalf("stale unmount must not trigger host Control, before=%d after=%d", ctrlBeforeStale, ctrlAfterStale)
	}

	// 6. 当前 MountSeq=2 关闭预览面板页签（ui.unmount）：仅释放活面板 WebView，快照绝不丢失！
	if err := h.UnmountUI(pluginapi.UIUnmountBody{
		SurfaceID: "surf-panel-1",
		MountSeq:  2,
		Reason:    "tab_closed",
	}); err != nil {
		t.Fatalf("UnmountUI failed: %v", err)
	}
	fake.mu.Lock()
	lastCtrl := fake.controls[len(fake.controls)-1]
	_, stillExists := fake.artifacts["wave-sim"]
	fake.mu.Unlock()
	if lastCtrl.Op != "return_from_panel" || lastCtrl.SnapshotID != "wave-sim" || !stillExists {
		t.Fatalf("expected panel unmount to return_from_panel without losing snapshot: ctrl=%+v exists=%v", lastCtrl, stillExists)
	}

	afterCloseRaw, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "surf-panel-2",
		Method:    pluginapi.WebSurfaceRPCState,
		SessionID: "sess-ui",
		Args:      json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("state after close failed: %v", err)
	}
	var afterClose pluginapi.WebSurfaceStateResponse
	if err := json.Unmarshal(afterCloseRaw.Result, &afterClose); err != nil || len(afterClose.Artifacts) != 1 || afterClose.ActiveID != "wave-sim" {
		t.Fatalf("expected snapshot preserved after panel close, got %+v err=%v", afterClose, err)
	}

	// 7. slot.invoke 从开始页点击条目重新打开指定快照至右侧预览面板。
	invokeRaw, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: StartPaneSlotID,
		Method:    "slot.invoke",
		SessionID: "sess-ui",
		Args:      json.RawMessage(`{"slotId":"preview-artifacts","actionId":"open_snapshot","payload":{"itemId":"wave-sim","gestureToken":"gest-start-1"}}`),
	})
	if err != nil {
		t.Fatalf("slot.invoke open_snapshot failed: %v", err)
	}
	if !strings.Contains(string(invokeRaw.Result), `"wave-sim"`) {
		t.Fatalf("unexpected slot.invoke result: %s", string(invokeRaw.Result))
	}
	gotActions := h.HostActions()
	openCount = 0
	for _, act := range gotActions {
		if act.Kind == uischema.HostActionOpenPanel && act.Target == PanelSlotID {
			openCount++
		}
	}
	if openCount != 2 {
		t.Fatalf("expected slot.invoke to trigger second HostActionOpenPanel(%s), got %+v", PanelSlotID, gotActions)
	}

	// 8. 不支持的动作返回 CodeUnsupported。
	_, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "surf-panel-2",
		Method:    pluginapi.WebSurfaceRPCAction,
		SessionID: "sess-ui",
		Args:      json.RawMessage(`{"actionId":"unknown_op","resourceId":"wave-sim"}`),
	})
	assertPluginErrorCode(t, err, pluginapi.CodeUnsupported)
}

func TestPreviewStage35InPanelReadOnlyAndPopoutDirty(t *testing.T) {
	fake := newFakePreviewHost()
	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithSessionID("sess-s35"),
		plugintest.WithCapabilities(allPreviewCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapWebPreview, fake.handleCapability),
	)

	if _, err := h.CallTool(ToolName, map[string]any{
		"id": "card-s35", "title": "Stage 3.5 Card", "html": "<div>ok</div>",
	}); err != nil {
		t.Fatalf("publish card-s35 failed: %v", err)
	}
	fake.seedTweakSchema("card-s35", pluginapi.PreviewTweakSchema{
		Groups: []pluginapi.PreviewTweakGroup{{
			ID: "g1", Title: "G1",
			Controls: []pluginapi.PreviewTweakControl{{Key: "speed", Label: "Speed", Type: "slider", Value: 1.0, Min: 0, Max: 5, Step: 0.5}},
		}},
	})

	// 1. move_to_panel 后刷新 state 保持 InPanel=true；return_from_panel 后清除 InPanel 并清空标题覆写。
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "card-surf", Method: pluginapi.WebSurfaceRPCAction, SessionID: "sess-s35",
		Args: json.RawMessage(`{"actionId":"move_to_panel","resourceId":"card-s35"}`),
	}); err != nil {
		t.Fatalf("move_to_panel failed: %v", err)
	}
	stRaw, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "card-surf", Method: pluginapi.WebSurfaceRPCState, SessionID: "sess-s35",
		Args: json.RawMessage(`{"resourceId":"card-s35"}`),
	})
	if err != nil {
		t.Fatalf("state after move_to_panel failed: %v", err)
	}
	var st pluginapi.WebSurfaceStateResponse
	if err := json.Unmarshal(stRaw.Result, &st); err != nil || len(st.Artifacts) != 1 || !st.Artifacts[0].InPanel {
		t.Fatalf("expected InPanel=true preserved across refresh, got %+v err=%v", st, err)
	}

	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "panel-surf", Method: pluginapi.WebSurfaceRPCAction, SessionID: "sess-s35",
		Args: json.RawMessage(`{"actionId":"return_from_panel","resourceId":"card-s35"}`),
	}); err != nil {
		t.Fatalf("return_from_panel failed: %v", err)
	}
	stRaw2, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "card-surf", Method: pluginapi.WebSurfaceRPCState, SessionID: "sess-s35",
		Args: json.RawMessage(`{"resourceId":"card-s35"}`),
	})
	if err != nil {
		t.Fatalf("state after return_from_panel failed: %v", err)
	}
	var st2 pluginapi.WebSurfaceStateResponse
	if err := json.Unmarshal(stRaw2.Result, &st2); err != nil || len(st2.Artifacts) != 1 || st2.Artifacts[0].InPanel {
		t.Fatalf("expected InPanel=false after return_from_panel, got %+v err=%v", st2, err)
	}

	// 2. 调参后 state 下发 TweakDirty=true（供 Popout 重挂恢复）；只读会话拒绝发送且保留 TweakDirty=true。
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "panel-surf", Method: pluginapi.WebSurfaceRPCTweaks, SessionID: "sess-s35",
		Args: json.RawMessage(`{"resourceId":"card-s35","values":{"speed":3.5}}`),
	}); err != nil {
		t.Fatalf("tweaks update failed: %v", err)
	}
	fake.mu.Lock()
	art := fake.artifacts["card-s35"]
	art.ReadOnly = true
	fake.artifacts["card-s35"] = art
	fake.mu.Unlock()

	stRaw3, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "panel-surf", Method: pluginapi.WebSurfaceRPCState, SessionID: "sess-s35",
		Args: json.RawMessage(`{"resourceId":"card-s35"}`),
	})
	if err != nil {
		t.Fatalf("state with dirty+readonly failed: %v", err)
	}
	var st3 pluginapi.WebSurfaceStateResponse
	if err := json.Unmarshal(stRaw3.Result, &st3); err != nil || !st3.TweakDirty || !st3.ReadOnly {
		t.Fatalf("expected TweakDirty=true and ReadOnly=true, got %+v err=%v", st3, err)
	}
	_, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "panel-surf", Method: pluginapi.WebSurfaceRPCTweaks, SessionID: "sess-s35",
		Args: json.RawMessage(`{"resourceId":"card-s35","send":true}`),
	})
	assertPluginErrorCode(t, err, pluginapi.CodePermissionDenied)

	// 发送失败后 TweakDirty 必须仍保留为 true。
	stRaw4, _ := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "panel-surf", Method: pluginapi.WebSurfaceRPCState, SessionID: "sess-s35",
		Args: json.RawMessage(`{"resourceId":"card-s35"}`),
	})
	var st4 pluginapi.WebSurfaceStateResponse
	if err := json.Unmarshal(stRaw4.Result, &st4); err != nil || !st4.TweakDirty {
		t.Fatalf("failed send must preserve TweakDirty=true, got %+v err=%v", st4, err)
	}
}
