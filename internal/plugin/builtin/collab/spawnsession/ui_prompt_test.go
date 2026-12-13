// ui_prompt_test.go 验证 composer_above 顶部联动条（来源/关联跳转与工作树状态）、environment_section 环境区、
// native_settings 常规设置项持久化、locale.changed 双语同步及 InterceptModelContext 提示词注入。
package spawnsession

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

func TestComposerAboveEnvSectionSettingsAndLocaleSync(t *testing.T) {
	srv, _ := NewServer(pluginapi.Identity{ID: PluginID})

	h := plugintest.New(t, srv,
		plugintest.WithAllCapabilities(),
		plugintest.WithSessionID("sess-src"),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsRead, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			var in struct {
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(req.Payload, &in)
			raw, _ := json.Marshal(map[string]any{
				"session": map[string]any{
					"id":         firstNonEmpty(in.SessionID, "sess-src"),
					"title":      "Origin Session",
					"cwd":        "/repo",
					"projectId":  "proj-ui",
					"isTopLevel": true,
				},
			})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsSubsession, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			var lr pluginapi.SubsessionLaunchRequest
			_ = json.Unmarshal(req.Payload, &lr)
			raw, _ := json.Marshal(pluginapi.SubsessionLaunchResponse{
				OK:              true,
				SessionID:       "sess-wt-child",
				ParentSessionID: lr.ParentSessionID,
				Title:           lr.Title,
				Name:            lr.Name,
				WorktreePath:    "/wt/ui-polish",
				WorktreeBranch:  "plume/ui-polish",
			})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapWorktree, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			var in pluginapi.WorktreeStatusRequest
			_ = json.Unmarshal(req.Payload, &in)
			if in.SessionID == "sess-wt-child" {
				raw, _ := json.Marshal(pluginapi.WorktreeStatusResponse{
					SessionID:         "sess-wt-child",
					HasActiveWorktree: true,
					Branch:            "plume/ui-polish",
					Exists:            true,
					Dirty:             true,
					Uncommitted:       []string{"ui.go"},
				})
				return pluginapi.CapabilityResult{Data: raw}, nil
			}
			raw, _ := json.Marshal(pluginapi.WorktreeStatusResponse{SessionID: in.SessionID})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
	)

	// 1. 通过 user_asked 派生一个带独立工作树的关联会话。
	out, err := h.CallTool(ToolSpawnSession, map[string]any{
		"initiation":   "user_asked",
		"title":        "Polish UI Tokens",
		"context":      "fork",
		"prompt":       "Align spacing tokens",
		"use_worktree": true,
	})
	if err != nil || out.Result.IsError {
		t.Fatalf("spawn failed: res=%+v err=%v", out.Result, err)
	}

	// 2. 在派生会话挂载 composer_above：展示来源会话跳转按钮 + 工作树分支脏状态，点击触发 openSession。
	childCompSurf := sessionScopedSurfaceID("sess-wt-child", ComposerAboveSlotID)
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: childCompSurf,
		SlotID:    ComposerAboveSlotID,
		Kind:      pluginapi.UISlotComposerAbove,
		SessionID: "sess-wt-child",
	}); err != nil {
		t.Fatalf("MountUI child composer_above failed: %v", err)
	}
	childDoc, ok := decodeLatestDocument(t, h.PublishedUIs(), childCompSurf)
	if !ok || childDoc.Disabled {
		t.Fatalf("expected active child composer_above document, got ok=%v doc=%+v", ok, childDoc)
	}
	if !strings.Contains(childDoc.Badge, "plume/ui-polish") || !strings.Contains(childDoc.Badge, zhTexts.wtDirty) {
		t.Fatalf("expected worktree branch and dirty status in badge, got %q", childDoc.Badge)
	}

	evRaw, _ := json.Marshal(uischema.ActionEvent{
		DocumentID:   ComposerAboveSlotID,
		Slot:         uischema.SlotComposerAbove,
		Revision:     1,
		ActionID:     actionOpenOrigin,
		GestureToken: "gt:back-origin",
		Values:       map[string]json.RawMessage{},
	})
	if err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: childCompSurf,
		SlotID:    ComposerAboveSlotID,
		SessionID: "sess-wt-child",
		ActionID:  actionOpenOrigin,
		Payload:   evRaw,
	}); err != nil {
		t.Fatalf("TriggerUIAction open_origin failed: %v", err)
	}
	actions := h.HostActions()
	if len(actions) == 0 || actions[len(actions)-1].Kind != uischema.HostActionOpenSession || actions[len(actions)-1].Target != "sess-src" {
		t.Fatalf("expected HostActionOpenSession to sess-src, got %+v", actions)
	}

	// 3. 在源会话挂载 environment_section 与 composer_above：展示关联会话列表，点击跳转派生会话。
	srcEnvSurf := sessionScopedSurfaceID("sess-src", EnvSectionSlotID)
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: srcEnvSurf,
		SlotID:    EnvSectionSlotID,
		Kind:      pluginapi.UISlotEnvironmentSection,
		SessionID: "sess-src",
	}); err != nil {
		t.Fatalf("MountUI env_section failed: %v", err)
	}
	envDoc, ok := decodeLatestDocument(t, h.PublishedUIs(), srcEnvSurf)
	if !ok || envDoc.Disabled || envDoc.Slot != uischema.SlotEnvSection || envDoc.Position != uischema.EnvPositionAfterTools {
		t.Fatalf("unexpected environment_section doc: ok=%v doc=%+v", ok, envDoc)
	}
	if envDoc.Title != zhTexts.envSectionTitle || envDoc.Badge != "1" {
		t.Fatalf("unexpected env_section header: title=%q badge=%q", envDoc.Title, envDoc.Badge)
	}

	openChildRaw, _ := json.Marshal(uischema.ActionEvent{
		DocumentID:   EnvSectionSlotID,
		Slot:         uischema.SlotEnvSection,
		Revision:     1,
		ActionID:     actionOpenPrefix + "0",
		GestureToken: "gt:open-child",
		Values:       map[string]json.RawMessage{},
	})
	if err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: srcEnvSurf,
		SlotID:    EnvSectionSlotID,
		SessionID: "sess-src",
		ActionID:  actionOpenPrefix + "0",
		Payload:   openChildRaw,
	}); err != nil {
		t.Fatalf("TriggerUIAction env open_session_0 failed: %v", err)
	}
	actions = h.HostActions()
	if actions[len(actions)-1].Target != "sess-wt-child" {
		t.Fatalf("expected HostActionOpenSession to sess-wt-child, got %+v", actions[len(actions)-1])
	}

	// 4. native_settings 切换「另开会话前先问我」开关并持久化至插件 KV。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: SettingsSlotID,
		SlotID:    SettingsSlotID,
		Kind:      pluginapi.UISlotNativeSettings,
	}); err != nil {
		t.Fatalf("MountUI settings failed: %v", err)
	}
	toggleEv, _ := json.Marshal(uischema.ActionEvent{
		DocumentID: SettingsSlotID,
		Slot:       uischema.SlotNativeSettings,
		Revision:   1,
		ActionID:   ctrlOffersEnabled,
		Values:     map[string]json.RawMessage{ctrlOffersEnabled: json.RawMessage(`false`)},
	})
	if err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: SettingsSlotID,
		SlotID:    SettingsSlotID,
		ActionID:  ctrlOffersEnabled,
		Payload:   toggleEv,
	}); err != nil {
		t.Fatalf("TriggerUIAction toggle offers failed: %v", err)
	}
	rawSet, found := h.StoreValue(kvKeySettings)
	if !found {
		t.Fatal("expected settings saved to KV")
	}
	var saved Settings
	if err := json.Unmarshal(rawSet, &saved); err != nil || saved.OffersEnabled() {
		t.Fatalf("expected offers=false persisted in KV, got %s err=%v", string(rawSet), err)
	}

	// 5. 切换界面语言至 en（locale.changed）：设置页、环境区与顶部联动条同步切换为英文文案。
	if err := h.EmitStateSync(pluginapi.StateSyncBody{
		Scope: pluginapi.StateScopeLocale,
		Data:  json.RawMessage(`{"locale":"en"}`),
	}); err != nil {
		t.Fatalf("EmitStateSync locale=en failed: %v", err)
	}

	waitForPublishedDoc(t, h, SettingsSlotID, "English settings title after locale.changed", func(doc uischema.Document) bool {
		return doc.Title == enTexts.pluginName
	})
	waitForPublishedDoc(t, h, srcEnvSurf, "English env_section title after locale.changed", func(doc uischema.Document) bool {
		return doc.Title == enTexts.envSectionTitle
	})
	waitForPublishedDoc(t, h, childCompSurf, "English composer_above title and worktree dirty label", func(doc uischema.Document) bool {
		return doc.Title == enTexts.composerAboveTitle && strings.Contains(doc.Badge, enTexts.wtDirty)
	})

	// 6. InterceptModelContext：派生会话与源会话分别注入精简协作引导，且先删旧段保证跨轮幂等。
	childResp, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook:      pluginapi.InterceptModelContext,
		Phase:     pluginapi.PhaseBefore,
		SessionID: "sess-wt-child",
		Payload:   json.RawMessage(`{"sections":[]}`),
	})
	if err != nil {
		t.Fatalf("InterceptModelContext child failed: %v", err)
	}
	var childPatch ModelContextPatch
	if err := json.Unmarshal(childResp.Patch, &childPatch); err != nil {
		t.Fatalf("unmarshal child patch: %v", err)
	}
	if len(childPatch.AddSections) != 1 || childPatch.AddSections[0].ID != SpawnedPromptSectionID {
		t.Fatalf("expected SpawnedPromptSectionID for child session, got %+v", childPatch)
	}
	if !strings.Contains(childPatch.AddSections[0].Text, "sess-src") || !strings.Contains(childPatch.AddSections[0].Text, "400 characters") {
		t.Fatalf("child prompt section missing origin or 400-char guidance: %q", childPatch.AddSections[0].Text)
	}

	srcResp, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook:      pluginapi.InterceptModelContext,
		Phase:     pluginapi.PhaseBefore,
		SessionID: "sess-src",
		Payload:   json.RawMessage(`{"sections":[]}`),
	})
	if err != nil {
		t.Fatalf("InterceptModelContext origin failed: %v", err)
	}
	var srcPatch ModelContextPatch
	if err := json.Unmarshal(srcResp.Patch, &srcPatch); err != nil {
		t.Fatalf("unmarshal origin patch: %v", err)
	}
	if len(srcPatch.AddSections) != 1 || srcPatch.AddSections[0].ID != OriginPromptSectionID {
		t.Fatalf("expected OriginPromptSectionID for origin session, got %+v", srcPatch)
	}
	if !strings.Contains(srcPatch.AddSections[0].Text, "sess-wt-child") || !strings.Contains(srcPatch.AddSections[0].Text, "do not poll") {
		t.Fatalf("origin prompt section missing spawned child or no-poll guidance: %q", srcPatch.AddSections[0].Text)
	}
}

func TestComposerOfferUIActionAndProposalDismissClear(t *testing.T) {
	offerReady := make(chan PendingOffer, 2)
	srv, _ := newServerWithOptions(
		pluginapi.Identity{ID: PluginID},
		nil,
		withOfferPendingHook(func(o PendingOffer) {
			offerReady <- o
		}),
	)

	h := plugintest.New(t, srv,
		plugintest.WithAllCapabilities(),
		plugintest.WithSessionID("sess-a"),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsRead, func(_ context.Context, _ pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			raw, _ := json.Marshal(map[string]any{
				"session": map[string]any{"id": "sess-a", "title": "Session A", "isTopLevel": true},
			})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
	)

	// 1. 发起 initiation="offer"，在 composer_above 原生槽位触发 offer_never_ask，验证关闭开关并持久化 KV。
	offerDone := make(chan plugintest.ToolCallOutcome, 1)
	go func() {
		out, _ := h.CallTool(ToolSpawnSession, map[string]any{
			"initiation": "offer",
			"title":      "Check Docs Drift",
		})
		offerDone <- out
	}()

	select {
	case <-offerReady:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for offer in composer_above")
	}

	compSurf := sessionScopedSurfaceID("sess-a", ComposerAboveSlotID)
	waitForPublishedDoc(t, h, compSurf, "offer form in composer_above", func(doc uischema.Document) bool {
		return !doc.Disabled && doc.Title == zhTexts.offerHeadline
	})

	neverEv, _ := json.Marshal(uischema.ActionEvent{
		DocumentID: ComposerAboveSlotID,
		Slot:       uischema.SlotComposerAbove,
		Revision:   1,
		ActionID:   actionOfferNeverAsk,
		Values:     map[string]json.RawMessage{},
	})
	if err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: compSurf,
		SlotID:    ComposerAboveSlotID,
		SessionID: "sess-a",
		ActionID:  actionOfferNeverAsk,
		Payload:   neverEv,
	}); err != nil {
		t.Fatalf("TriggerUIAction offer_never_ask failed: %v", err)
	}

	select {
	case out := <-offerDone:
		if out.Result.IsError || !strings.Contains(out.Result.Content, "does not want to be asked") {
			t.Fatalf("unexpected offer never_ask result: %+v", out.Result)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for offer tool completion")
	}
	rawSet, ok := h.StoreValue(kvKeySettings)
	var saved Settings
	if !ok || json.Unmarshal(rawSet, &saved) != nil || saved.OffersEnabled() {
		t.Fatalf("offer_never_ask must persist offers=false to KV, got %s", string(rawSet))
	}

	// 2. 生成 own_initiative 提案并通过 proposal.dismiss RPC 忽略，再在 native_settings 点击清空已忽略记录。
	propOut, err := h.CallTool(ToolSpawnSession, map[string]any{
		"initiation": "own_initiative",
		"title":      "Tidy Lint Rules",
		"summary":    "Consolidate duplicate lint configs.",
		"context":    "fork",
		"prompt":     "Consolidate lint configs.",
	})
	if err != nil || propOut.Result.IsError {
		t.Fatalf("own_initiative failed: %+v err=%v", propOut.Result, err)
	}
	var propDet SpawnToolDetails
	_ = json.Unmarshal(propOut.Result.Details, &propDet)

	dismissArgs, _ := json.Marshal(map[string]any{"proposalId": propDet.ProposalID})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "conv:" + propDet.ProposalID,
		Method:    rpcProposalDismiss,
		SessionID: "sess-a",
		Args:      dismissArgs,
	}); err != nil {
		t.Fatalf("proposal.dismiss RPC failed: %v", err)
	}
	rawSet, _ = h.StoreValue(kvKeySettings)
	if !strings.Contains(string(rawSet), propDet.ProposalID) {
		t.Fatalf("expected dismissed proposalId in KV, got %s", string(rawSet))
	}

	clearEv, _ := json.Marshal(uischema.ActionEvent{
		DocumentID: SettingsSlotID,
		Slot:       uischema.SlotNativeSettings,
		Revision:   1,
		ActionID:   actionClearDismiss,
		Values:     map[string]json.RawMessage{},
	})
	if err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: SettingsSlotID,
		SlotID:    SettingsSlotID,
		ActionID:  actionClearDismiss,
		Payload:   clearEv,
	}); err != nil {
		t.Fatalf("TriggerUIAction clear_dismissed failed: %v", err)
	}
	rawSet, _ = h.StoreValue(kvKeySettings)
	var cleared Settings
	if err := json.Unmarshal(rawSet, &cleared); err != nil || len(cleared.Dismissed) != 0 {
		t.Fatalf("expected cleared dismissed list in KV, got %s", string(rawSet))
	}
}
