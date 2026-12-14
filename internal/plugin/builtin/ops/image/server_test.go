// server_test.go 通过 plugintest 端到端验证 plume.image 纯契约插件的：
// 清单声明与外部独立发行校验、ContractSpec 热重启收敛、KV 一次性旧种子迁移、
// 以及 StartPaneItem 发布、点击导航、多语言切换与会话归档/删除清理。
package image

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func allImageCapabilities() []pluginapi.Capability {
	return []pluginapi.Capability{
		pluginapi.CapModelImage,
		pluginapi.CapMediaRW,
		pluginapi.CapStoreRead,
		pluginapi.CapStoreWrite,
		pluginapi.CapWorkspaceRead,
		pluginapi.CapApprovalRequest,
		pluginapi.CapSessionsRead,
		pluginapi.CapSessionsWrite,
		pluginapi.CapUIPublish,
		pluginapi.CapUIHostAction,
	}
}

func waitForPublishedUI(
	t *testing.T,
	h *plugintest.Harness,
	desc string,
	match func(pub pluginapi.UIPublishBody, doc uischema.Document) bool,
) (pluginapi.UIPublishBody, uischema.Document) {
	t.Helper()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()

	for {
		pubs := h.PublishedUIs()
		for i := len(pubs) - 1; i >= 0; i-- {
			if len(pubs[i].Document) == 0 {
				continue
			}
			doc, err := uischema.DecodeDocument(pubs[i].Document)
			if err != nil {
				t.Fatalf("invalid published UI document (%s): %v raw=%s", desc, err, string(pubs[i].Document))
			}
			if match(pubs[i], doc) {
				return pubs[i], doc
			}
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatalf("timed out waiting for published UI: %s (total=%d)", desc, len(h.PublishedUIs()))
			return pluginapi.UIPublishBody{}, uischema.Document{}
		}
	}
}

func TestManifestDefaultsAndExternalPortabilityValidation(t *testing.T) {
	srv, m := NewServer(pluginapi.Identity{})
	if srv.Identity().ID != PluginID || srv.Identity().Version != "1.0.0" {
		t.Fatalf("unexpected default identity: %+v", srv.Identity())
	}
	if m.ManifestVersion != pluginapi.ManifestVersion || m.ID != PluginID || m.Runtime != pluginapi.RuntimeNativeBin {
		t.Fatalf("unexpected manifest header: %+v", m)
	}

	wantCaps := make(map[pluginapi.Capability]bool)
	for _, c := range allImageCapabilities() {
		wantCaps[c] = false
	}
	for _, cg := range m.Capabilities {
		if _, ok := wantCaps[cg.Name]; ok {
			wantCaps[cg.Name] = true
		}
	}
	for c, ok := range wantCaps {
		if !ok {
			t.Fatalf("manifest missing required capability %q", c)
		}
	}

	if len(m.Tools) != 1 || m.Tools[0].Name != ToolName || m.Tools[0].ReadOnly {
		t.Fatalf("unexpected manifest tools: %+v", m.Tools)
	}
	if err := pluginapi.ValidateJSONSchema(m.Tools[0].InputSchema); err != nil {
		t.Fatalf("image_generate inputSchema invalid: %v", err)
	}

	slotsByID := make(map[string]pluginapi.UISlotDecl, len(m.UISlots))
	for _, sl := range m.UISlots {
		slotsByID[sl.ID] = sl
	}
	pageSlot, ok := slotsByID[gallerySlotID]
	if !ok ||
		pageSlot.Kind != pluginapi.UISlotPage ||
		pageSlot.Presentation != pluginapi.PresentationHostNative ||
		pageSlot.NativeView != pluginapi.NativeViewMediaGallery ||
		pageSlot.Icon != "images" ||
		pageSlot.Order != 40 {
		t.Fatalf("unexpected gallery page slot: %+v", pageSlot)
	}
	cardSlot, ok := slotsByID[toolCardSlotID]
	if !ok ||
		cardSlot.Kind != pluginapi.UISlotToolCard ||
		cardSlot.Presentation != pluginapi.PresentationHostNative ||
		cardSlot.NativeView != pluginapi.NativeViewMediaGallery ||
		len(cardSlot.Tools) != 1 ||
		cardSlot.Tools[0] != ToolName {
		t.Fatalf("unexpected image-card slot: %+v", cardSlot)
	}
	startSlot, ok := slotsByID[startPaneSlotID]
	if !ok || startSlot.Kind != pluginapi.UISlotStartPaneItem {
		t.Fatalf("unexpected start-image slot: %+v", startSlot)
	}

	// 注入外部非保留身份与二进制产物后必须完整通过外部清单严格校验（可零源码改动仓库外独立发行）。
	extID := pluginapi.Identity{ID: "com.example.image-studio", Version: "2.1.0", API: pluginapi.V2_2Range}
	extManifest, runStream := ContractSpec(extID)
	if runStream == nil {
		t.Fatal("ContractSpec returned nil runner")
	}
	extManifest.Artifacts = map[string]pluginapi.Artifact{
		"darwin-arm64": {
			Path:   "bin/darwin-arm64/plugin",
			SHA256: strings.Repeat("a", 64),
			Size:   1024,
		},
	}
	if err := extManifest.Validate(); err != nil {
		t.Fatalf("external manifest validation failed: %v", err)
	}

	// 验证 ContractSpec 返回的流运行器可以正常处理完整 hello + shutdown。
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- runStream(ctx, inR, outW)
		_ = outW.Close()
	}()
	_ = inW.Close()
	_ = outR.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ContractSpec runner exited with error on clean EOF: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ContractSpec runner did not exit on EOF")
	}
}

func TestLegacySeedOneTimeMigrationAndKVPrecedence(t *testing.T) {
	seed := []Record{{
		ID:        "seed-1",
		Kind:      RecordKindDrawn,
		SessionID: "s-seed",
		Prompt:    "migrated fox",
		Model:     "gpt-image-1",
		MediaPath: "media://s-seed/fox.png",
		MediaType: "image/png",
		Width:     512,
		Height:    512,
		CreatedAt: time.Unix(1700000000, 0).UTC(),
	}}

	// 1. 空 KV 首次启动：自动迁移 legacySeed 并写入 KV。
	srv1, _ := NewServer(pluginapi.Identity{}, seed...)
	h1 := plugintest.New(t, srv1,
		plugintest.WithCapabilities(allImageCapabilities()...),
	)
	listResp, err := h1.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    pluginapi.MediaGalleryRPCList,
	})
	if err != nil {
		t.Fatalf("list after migration failed: %v", err)
	}
	var got1 pluginapi.MediaGalleryListResponse
	if err := json.Unmarshal(listResp.Result, &got1); err != nil || got1.Total != 1 || got1.Items[0].ID != "seed-1" {
		t.Fatalf("unexpected migrated list: %+v err=%v", got1, err)
	}
	if _, ok := h1.StoreValue(StoreKVKey); !ok {
		t.Fatalf("expected legacy seed migrated to KV %q", StoreKVKey)
	}

	// 2. KV 已有记录时：绝不被 legacySeed 覆盖。
	existing := persistedIndex{
		Version: 1,
		Records: []Record{{
			ID:        "kv-existing",
			Kind:      RecordKindDrawn,
			SessionID: "s-kv",
			Prompt:    "kv wins",
			Model:     "gpt-image-1",
			MediaPath: "media://s-kv/win.png",
			MediaType: "image/png",
			CreatedAt: time.Unix(1700000500, 0).UTC(),
		}},
	}
	srv2, _ := NewServer(pluginapi.Identity{}, seed...)
	h2 := plugintest.New(t, srv2,
		plugintest.WithCapabilities(allImageCapabilities()...),
		plugintest.WithStore(map[string]any{StoreKVKey: existing}),
	)
	listResp2, err := h2.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    pluginapi.MediaGalleryRPCList,
	})
	if err != nil {
		t.Fatalf("list with existing KV failed: %v", err)
	}
	var got2 pluginapi.MediaGalleryListResponse
	if err := json.Unmarshal(listResp2.Result, &got2); err != nil || got2.Total != 1 || got2.Items[0].ID != "kv-existing" {
		t.Fatalf("existing KV must win over legacy seed, got %+v err=%v", got2, err)
	}
}

func TestStartPaneItemPublishLocaleSwitchUIActionAndSessionCleanup(t *testing.T) {
	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithSessionID("sess-main"),
		plugintest.WithCapabilities(allImageCapabilities()...),
		plugintest.WithSessions(pluginsdk.SessionSummary{
			ID:         "sess-main",
			Title:      "封面设计",
			IsTopLevel: true,
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapModelImage, func(_ context.Context, _ pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			raw, _ := json.Marshal(pluginsdk.ImageGenResult{
				Images: []pluginsdk.GeneratedImage{{
					Ref:    "media://sess-main/cover.png",
					Mime:   "image/png",
					Width:  1024,
					Height: 1024,
				}},
			})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
	)

	// 1. 生成图片自动发布 StartPaneItem。
	out, err := h.CallTool(ToolName, json.RawMessage(`{"prompt":"minimalist book cover"}`))
	if err != nil || out.Result.IsError {
		t.Fatalf("generate failed: err=%v res=%+v", err, out.Result)
	}
	_, doc := waitForPublishedUI(t, h, "start-pane published", func(_ pluginapi.UIPublishBody, d uischema.Document) bool {
		return d.Slot == uischema.SlotStartPaneItem && !d.Disabled && d.StartPaneItem != nil && d.StartPaneItem.SessionID == "sess-main"
	})
	if doc.StartPaneItem.TargetSlotID != gallerySlotID || doc.StartPaneItem.TargetPath != "sess-main/cover.png" {
		t.Fatalf("unexpected StartPaneItem target: %+v", doc.StartPaneItem)
	}

	// 2. 点击开始页条目：无 gestureToken 必须拒绝；带真实 gestureToken 触发 openPanel(gallery)。
	if err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: doc.ID,
		SlotID:    string(uischema.SlotStartPaneItem),
		ActionID:  openGalleryActionID,
		SessionID: "sess-main",
	}); err == nil {
		t.Fatal("expected missing gestureToken rejected")
	}
	actPayload, _ := json.Marshal(uischema.ActionEvent{
		Slot:         uischema.SlotStartPaneItem,
		DocumentID:   doc.ID,
		ActionID:     openGalleryActionID,
		GestureToken: "gesture-tok-gallery-1",
	})
	if err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: doc.ID,
		SlotID:    string(uischema.SlotStartPaneItem),
		ActionID:  openGalleryActionID,
		SessionID: "sess-main",
		Payload:   actPayload,
	}); err != nil {
		t.Fatalf("TriggerUIAction with valid gestureToken failed: %v", err)
	}
	actions := h.HostActions()
	if len(actions) != 1 || actions[0].Kind != uischema.HostActionOpenPanel || actions[0].Target != gallerySlotID {
		t.Fatalf("unexpected host actions: %+v", actions)
	}

	// 3. 切换语言至英文，StartPaneItem 自动以英文重发。
	if err := h.EmitStateSync(pluginapi.StateSyncBody{
		Scope: pluginapi.StateScopeLocale,
		Data:  json.RawMessage(`{"locale":"en"}`),
	}); err != nil {
		t.Fatalf("EmitStateSync locale failed: %v", err)
	}
	_, enDoc := waitForPublishedUI(t, h, "start-pane english refresh", func(_ pluginapi.UIPublishBody, d uischema.Document) bool {
		return d.Slot == uischema.SlotStartPaneItem && !d.Disabled && d.StartPaneItem != nil && d.StartPaneItem.Title == "Generated Images"
	})
	if enDoc.StartPaneItem.Badge != "1 image" {
		t.Fatalf("expected english badge '1 image', got %q", enDoc.StartPaneItem.Badge)
	}

	// 4. 会话归档清理 StartPaneItem，但保留画廊历史作品。
	if err := h.EmitSessionEvent(pluginapi.SessionEventBody{
		Event:     string(pluginapi.EventSessionArchived),
		SessionID: "sess-main",
		Payload:   json.RawMessage(`{"archived":true}`),
	}); err != nil {
		t.Fatalf("EmitSessionEvent session.archived failed: %v", err)
	}
	waitForPublishedUI(t, h, "start-pane cleared on archive", func(_ pluginapi.UIPublishBody, d uischema.Document) bool {
		return d.Slot == uischema.SlotStartPaneItem && d.Disabled && d.StartPaneItem != nil && d.StartPaneItem.SessionID == "sess-main"
	})
	listAfterArchive, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    pluginapi.MediaGalleryRPCList,
	})
	if err != nil {
		t.Fatalf("list after session archive failed: %v", err)
	}
	var keptAfterArchive pluginapi.MediaGalleryListResponse
	if err := json.Unmarshal(listAfterArchive.Result, &keptAfterArchive); err != nil || keptAfterArchive.Total != 1 {
		t.Fatalf("archived session should keep gallery works, got %+v err=%v", keptAfterArchive, err)
	}

	// 5. 会话删除事件同时清理画廊索引中的该会话记录。
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventSessionDeleted,
		EventID:   "ev-del-1",
		SessionID: "sess-main",
	}); err != nil {
		t.Fatalf("EmitHook session.deleted failed: %v", err)
	}
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for {
		listAfterDel, err := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: gallerySlotID,
			Method:    pluginapi.MediaGalleryRPCList,
		})
		if err != nil {
			t.Fatalf("list after session delete failed: %v", err)
		}
		var emptyAfterDel pluginapi.MediaGalleryListResponse
		if err := json.Unmarshal(listAfterDel.Result, &emptyAfterDel); err == nil && emptyAfterDel.EmptyLibrary && emptyAfterDel.Total == 0 {
			break
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatal("timed out waiting for deleted session records removed from gallery")
		}
	}
}
