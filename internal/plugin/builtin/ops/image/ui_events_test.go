// ui_events_test.go 覆盖 plume.image 原生视图实时事件契约：
// 验证生图落盘、批注登记、会话删除/归档与回合起止事件按已挂载表面的 (SurfaceID, SlotID, MountSeq) 与单调 Revision 推送，且未挂载时不发空广播。
package image

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func waitForSurfaceEvents(
	t *testing.T,
	h *plugintest.Harness,
	surfaceID string,
	wantCount int,
) []pluginapi.UIPublishBody {
	t.Helper()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for {
		var matched []pluginapi.UIPublishBody
		for _, pub := range h.PublishedUIs() {
			if pub.Event != "" && pub.SurfaceID == surfaceID {
				matched = append(matched, pub)
			}
		}
		if len(matched) >= wantCount {
			return matched
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatalf("timed out waiting for %d events on %s, got %d: %+v", wantCount, surfaceID, len(matched), matched)
		}
	}
}

func TestImageNativeSurfaceEventsContract(t *testing.T) {
	pngBytes := makeTestPNGBytes(t, 48, 32, 240, 120, 40)
	pngB64 := base64.StdEncoding.EncodeToString(pngBytes)

	srv, manifest := NewServer(pluginapi.Identity{ID: PluginID, Version: "1.0.0"})
	if !slices.Contains(manifest.Events, pluginapi.EventTurnFinished) {
		t.Fatalf("manifest.Events missing %q: %+v", pluginapi.EventTurnFinished, manifest.Events)
	}

	h := plugintest.New(t, srv,
		plugintest.WithSessionID("sess-ev"),
		plugintest.WithCapabilities(allImageCapabilities()...),
		plugintest.WithSessions(pluginsdk.SessionSummary{
			ID:         "sess-ev",
			Title:      "事件验证会话",
			IsTopLevel: true,
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapModelImage, func(_ context.Context, _ pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			raw, _ := json.Marshal(pluginsdk.ImageGenResult{
				Images: []pluginsdk.GeneratedImage{{
					Ref:    "media://sess-ev/out-1.png",
					Mime:   "image/png",
					Width:  48,
					Height: 32,
				}},
			})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapMediaRW, func(_ context.Context, _ pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			raw, _ := json.Marshal(map[string]any{
				"mime":       "image/png",
				"dataBase64": pngB64,
			})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
	)

	// 1. 未挂载画廊/卡片时，触发 turn.finished 不得向任何原生表面发事件。
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		EventID:   "ev-turn-unmounted",
		SessionID: "sess-ev",
		TurnID:    "turn-0",
		Outcome:   pluginapi.OutcomeCompleted,
	}); err != nil {
		t.Fatalf("EmitHook turn.finished failed: %v", err)
	}
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: gallerySlotID, Method: pluginapi.MediaGalleryRPCList}); err != nil {
		t.Fatalf("sync list failed: %v", err)
	}
	for _, pub := range h.PublishedUIs() {
		if pub.Event != "" {
			t.Fatalf("unexpected surface event published while unmounted: %+v", pub)
		}
	}

	// 2. 挂载画廊独立页（V17）与生图卡片（V18）。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "surf-gallery-1",
		SlotID:    gallerySlotID,
		Kind:      pluginapi.UISlotPage,
		MountSeq:  7,
	}); err != nil {
		t.Fatalf("MountUI gallery failed: %v", err)
	}
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "surf-card-1",
		SlotID:    toolCardSlotID,
		Kind:      pluginapi.UISlotToolCard,
		SessionID: "sess-ev",
		MountSeq:  3,
	}); err != nil {
		t.Fatalf("MountUI card failed: %v", err)
	}

	// 3. 执行 image_generate，应向已挂载画廊页推送 media_gallery.updated。
	out, err := h.CallTool(ToolName, json.RawMessage(`{"prompt":"sunset mountains"}`))
	if err != nil || out.Result.IsError {
		t.Fatalf("CallTool image_generate failed: err=%v res=%+v", err, out.Result)
	}

	// 4. 登记批注图，应再次推送 media_gallery.updated。
	actRaw, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "surf-gallery-1",
		Method:    pluginapi.MediaGalleryRPCAction,
		Args: json.RawMessage(`{
			"itemId":"media://sess-ev/out-1.png",
			"actionId":"record_annotation",
			"params":{"mediaRef":"media://sess-ev/annotated-1.png","sessionId":"sess-ev"}
		}`),
	})
	if err != nil {
		t.Fatalf("record_annotation failed: %v", err)
	}
	var actResp pluginapi.MediaGalleryActionResponse
	if err := json.Unmarshal(actRaw.Result, &actResp); err != nil || !actResp.OK {
		t.Fatalf("unexpected record_annotation response: raw=%s err=%v", string(actRaw.Result), err)
	}

	// 5. 依次推送 turn.started / session.state / turn.finished 与 session.deleted 并按序校验。
	if err := h.EmitSessionEvent(pluginapi.SessionEventBody{
		Event:     eventTurnStarted,
		SessionID: "sess-ev",
		Payload:   json.RawMessage(`{"sessionId":"sess-ev"}`),
	}); err != nil {
		t.Fatalf("EmitSessionEvent turn.started failed: %v", err)
	}
	waitForSurfaceEvents(t, h, "surf-gallery-1", 3)

	if err := h.EmitSessionEvent(pluginapi.SessionEventBody{
		Event:   eventSessionState,
		Payload: json.RawMessage(`{"runningSessionIds":["sess-ev"]}`),
	}); err != nil {
		t.Fatalf("EmitSessionEvent session.state failed: %v", err)
	}
	waitForSurfaceEvents(t, h, "surf-gallery-1", 4)

	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		EventID:   "ev-turn-1",
		SessionID: "sess-ev",
		TurnID:    "turn-1",
		Outcome:   pluginapi.OutcomeCompleted,
	}); err != nil {
		t.Fatalf("EmitHook turn.finished failed: %v", err)
	}
	waitForSurfaceEvents(t, h, "surf-gallery-1", 5)

	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventSessionDeleted,
		EventID:   "ev-del-1",
		SessionID: "sess-ev",
	}); err != nil {
		t.Fatalf("EmitHook session.deleted failed: %v", err)
	}

	galleryPubs := waitForSurfaceEvents(t, h, "surf-gallery-1", 7)
	cardPubs := waitForSurfaceEvents(t, h, "surf-card-1", 1)

	wantGallery := []string{
		eventMediaGalleryUpdated, // image_generate
		eventMediaGalleryUpdated, // record_annotation
		eventTurnStarted,
		eventSessionState,
		eventTurnFinished,
		eventSessionDeleted,
		eventMediaGalleryUpdated, // session.deleted cleanup refresh
	}
	if len(galleryPubs) != len(wantGallery) {
		t.Fatalf("gallery events mismatch: got=%d want=%d (%+v)", len(galleryPubs), len(wantGallery), galleryPubs)
	}
	var prevRev uint64
	for i, pub := range galleryPubs {
		if pub.SlotID != gallerySlotID || pub.MountSeq != 7 {
			t.Fatalf("unexpected gallery metadata[%d]: %+v", i, pub)
		}
		if pub.Revision <= prevRev {
			t.Fatalf("non-monotonic gallery revision[%d]: prev=%d cur=%d", i, prevRev, pub.Revision)
		}
		prevRev = pub.Revision
		if pub.Event != wantGallery[i] {
			t.Fatalf("gallery event[%d]=%q want %q", i, pub.Event, wantGallery[i])
		}
	}
	if len(cardPubs) != 1 || cardPubs[0].Event != eventSessionDeleted || cardPubs[0].SlotID != toolCardSlotID || cardPubs[0].MountSeq != 3 {
		t.Fatalf("unexpected card events: %+v", cardPubs)
	}
}
