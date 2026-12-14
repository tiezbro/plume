// ui_lifecycle_test.go 回归验证 plume.sessions 的 OnUIMount/OnUIUnmount 生命周期（I30/W35）：
// 覆盖未知槽位拒绝、乱序 MountSeq 守卫、卸载立即取消在途回执查询并阻断过期 PublishUI，以及设置页表面卸载。
package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func TestSessionsUIUnmountCancelsInFlightReceiptsAndGuardsMountSeq(t *testing.T) {
	receiptStarted := make(chan struct{}, 1)
	receiptCanceled := make(chan struct{}, 1)

	srv, _, svc := newServerWithService(pluginapi.Identity{ID: PluginID, Version: "1.0.0"})
	h := plugintest.New(t, srv,
		plugintest.WithSessionID("s-origin"),
		plugintest.WithConcurrency(4),
		plugintest.WithCapabilities(
			pluginapi.CapSessionPeer,
			pluginapi.CapUIPublish,
			pluginapi.CapUIHostAction,
		),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionPeer, func(ctx context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			if req.Action != "receipts" {
				return marshalCap(t, pluginapi.PeerReceiptsResponse{}), nil
			}
			var in pluginapi.PeerReceiptsRequest
			_ = json.Unmarshal(req.Payload, &in)
			if len(in.LetterIDs) == 1 && in.LetterIDs[0] == "let-block" {
				select {
				case receiptStarted <- struct{}{}:
				default:
				}
				<-ctx.Done()
				select {
				case receiptCanceled <- struct{}{}:
				default:
				}
				return pluginapi.CapabilityResult{}, ctx.Err()
			}
			return marshalCap(t, pluginapi.PeerReceiptsResponse{}), nil
		}),
	)

	// 1. 未知槽位拒绝且不记录挂载。
	err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "ext:plume.sessions:unknown",
		SlotID:    "unknown-slot",
		Kind:      pluginapi.UISlotPanel,
		MountSeq:  1,
	})
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeNotFound {
		t.Fatalf("expected CodeNotFound for unknown sessions slot, got %v", err)
	}

	// 2. 挂载 send-message-card（MountSeq=2）且乱序旧卸载（MountSeq=1）不得误卸。
	const cardSurf = "ext:plume.sessions:send-message-card:call-seq"
	fastCtx, _ := json.Marshal(map[string]any{
		"details": map[string]any{
			"letterId":  "let-fast",
			"toSession": "s-worker",
			"toLabel":   "worker",
			"fate":      "queued",
		},
	})
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: cardSurf,
		SlotID:    SendMessageCardSlotID,
		Kind:      pluginapi.UISlotToolCard,
		SessionID: "s-origin",
		MountSeq:  2,
		Context:   fastCtx,
	}); err != nil {
		t.Fatalf("MountUI(seq=2) failed: %v", err)
	}
	if err := h.UnmountUI(pluginapi.UIUnmountBody{
		SurfaceID: cardSurf,
		MountSeq:  1,
		Reason:    "stale",
	}); err != nil {
		t.Fatalf("stale UnmountUI(seq=1) returned error: %v", err)
	}
	if cards, _, unmounted := svc.surfaceLifecycleSnapshot(); cards != 1 || unmounted != 0 {
		t.Fatalf("stale unmount must preserve seq=2 card: cards=%d unmounted=%d", cards, unmounted)
	}
	if err := h.UnmountUI(pluginapi.UIUnmountBody{
		SurfaceID: cardSurf,
		MountSeq:  2,
		Reason:    "closed",
	}); err != nil {
		t.Fatalf("UnmountUI(seq=2) failed: %v", err)
	}
	if cards, _, unmounted := svc.surfaceLifecycleSnapshot(); cards != 0 || unmounted != 1 {
		t.Fatalf("expected cards=0 unmounted=1 after seq=2 unmount, got cards=%d unmounted=%d", cards, unmounted)
	}

	// 3. 在途回执查询阻塞期间卸载卡片：必须立刻取消在途查询，且不得向已卸载表面补发 PublishUI。
	const blockSurf = "ext:plume.sessions:send-message-card:call-block"
	blockCtx, _ := json.Marshal(map[string]any{
		"details": map[string]any{
			"letterId":  "let-block",
			"toSession": "s-worker",
			"toLabel":   "worker",
			"fate":      "queued",
		},
	})
	mountDone := make(chan error, 1)
	go func() {
		mountDone <- h.MountUI(pluginapi.UIMountRequest{
			SurfaceID: blockSurf,
			SlotID:    SendMessageCardSlotID,
			Kind:      pluginapi.UISlotToolCard,
			SessionID: "s-origin",
			MountSeq:  3,
			Context:   blockCtx,
		})
	}()

	select {
	case <-receiptStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for in-flight receipts query to start")
	}

	// 插件 SDK 对同一 surface 的 mount/unmount 走单键串行通道，因此直接通过 svc.handleUIUnmount 模拟并发卸载取消在途请求，
	// 再经正式 UnmountUI 路径核验设置表面卸载计数。
	if err := svc.handleUIUnmount(context.Background(), pluginapi.UIUnmountBody{
		SurfaceID: blockSurf,
		MountSeq:  3,
		Reason:    "unmounted_while_inflight",
	}, nil); err != nil {
		t.Fatalf("handleUIUnmount(inflight) failed: %v", err)
	}

	select {
	case <-receiptCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight receipts query was not canceled on unmount")
	}
	select {
	case mErr := <-mountDone:
		if mErr != nil {
			t.Fatalf("canceled mount should exit cleanly without error, got %v", mErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for in-flight MountUI to exit")
	}

	for _, pub := range h.PublishedUIs() {
		if pub.SurfaceID == blockSurf {
			t.Fatalf("unmounted in-flight surface must not emit stale PublishUI: %+v", pub)
		}
	}

	// 4. 设置页挂载与卸载完整更新卸载计数。
	const setSurf = "ext:plume.sessions:settings"
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: setSurf,
		SlotID:    SettingsSlotID,
		Kind:      pluginapi.UISlotNativeSettings,
		MountSeq:  4,
	}); err != nil {
		t.Fatalf("MountUI(settings, seq=4) failed: %v", err)
	}
	if err := h.UnmountUI(pluginapi.UIUnmountBody{
		SurfaceID: setSurf,
		MountSeq:  4,
		Reason:    "settings_closed",
	}); err != nil {
		t.Fatalf("UnmountUI(settings, seq=4) failed: %v", err)
	}
	if cards, settings, unmounted := svc.surfaceLifecycleSnapshot(); cards != 0 || settings != 0 || unmounted != 3 {
		t.Fatalf("unexpected final sessions surface counts: cards=%d settings=%d unmounted=%d", cards, settings, unmounted)
	}
	svc.mu.Lock()
	activeAfterUnmount := svc.settingsActive
	svc.mu.Unlock()
	if activeAfterUnmount {
		t.Fatal("settingsActive must reset to false after all mounted settings surfaces unmount")
	}
}
