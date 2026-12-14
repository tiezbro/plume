package pluginsdk

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestPublishUIMountSeqScopeActiveAndOverride(t *testing.T) {
	srv := New(pluginapi.Identity{ID: "fixture.uipub.seq", Version: "1.0.0"})

	notifyMounted := make(chan struct{}, 1)
	mustNoErr(t, srv.OnUIMount(func(ctx context.Context, req pluginapi.UIMountRequest, host *Host) error {
		switch req.SurfaceID {
		case "surf-fail":
			return pluginapi.NewError(pluginapi.CodeHandlerError, "mount rejected")
		case "surf-a":
			if req.MountSeq == 3 {
				if err := host.PublishUI(ctx, pluginapi.UIPublishBody{
					Event:   "mount_auto",
					Payload: json.RawMessage(`{"k":"a"}`),
				}); err != nil {
					return err
				}
				return host.PublishUI(ctx, pluginapi.UIPublishBody{
					Event:    "mount_override",
					MountSeq: 77,
					Payload:  json.RawMessage(`{"k":"override"}`),
				})
			}
		case "surf-b":
			if err := host.PublishUI(ctx, pluginapi.UIPublishBody{
				Event:   "notify_auto",
				Payload: json.RawMessage(`{"k":"b"}`),
			}); err != nil {
				return err
			}
			// 跨 surface 发布不得把当前 scope.mountSeq(11) 错填到 surf-a，而应命中 surf-a 的 activeSeq(3)。
			if err := host.PublishUI(ctx, pluginapi.UIPublishBody{
				SurfaceID: "surf-a",
				Event:     "cross_surface",
				Payload:   json.RawMessage(`{"k":"cross"}`),
			}); err != nil {
				return err
			}
			notifyMounted <- struct{}{}
		}
		return nil
	}))
	mustNoErr(t, srv.OnUIUnmount(func(_ context.Context, _ pluginapi.UIUnmountBody, _ *Host) error {
		return nil
	}))
	mustNoErr(t, srv.OnUIRPC(func(ctx context.Context, req pluginapi.UIRPCRequest, host *Host) (pluginapi.UIRPCResponse, error) {
		switch req.Method {
		case "rpc_auto":
			if err := host.PublishUI(ctx, pluginapi.UIPublishBody{
				Event:   "rpc_auto",
				Payload: json.RawMessage(`{"from":"rpc"}`),
			}); err != nil {
				return pluginapi.UIRPCResponse{}, err
			}
			if err := host.PublishUI(ctx, pluginapi.UIPublishBody{
				Event:    "rpc_override",
				MountSeq: 88,
				Payload:  json.RawMessage(`{"from":"rpc-override"}`),
			}); err != nil {
				return pluginapi.UIRPCResponse{}, err
			}
		}
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"ok":true}`)}, nil
	}))
	mustNoErr(t, srv.Tool("emit", json.RawMessage(`{"type":"object","properties":{"surfaceId":{"type":"string"},"event":{"type":"string"},"docOnly":{"type":"boolean"},"badSeq":{"type":"boolean"}},"additionalProperties":false}`), func(ctx context.Context, run ToolRun) (pluginapi.ToolResult, error) {
		var in struct {
			SurfaceID string `json:"surfaceId"`
			Event     string `json:"event"`
			DocOnly   bool   `json:"docOnly"`
			BadSeq    bool   `json:"badSeq"`
		}
		if err := json.Unmarshal(run.Call.Input, &in); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if in.BadSeq {
			err := run.Host.PublishUI(ctx, pluginapi.UIPublishBody{
				SurfaceID: in.SurfaceID,
				Event:     "bad",
				MountSeq:  uint64(pluginapi.MaxSafeInt) + 1,
			})
			var perr *pluginapi.Error
			if !errors.As(err, &perr) || perr.Code != pluginapi.CodeInvalidArgument {
				return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "expected invalid_argument for oversized mountSeq")
			}
			return pluginapi.ToolResult{Content: "rejected"}, nil
		}
		if in.DocOnly {
			if err := run.Host.PublishDocument(ctx, 1, uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotEnvSection,
				ID:            in.SurfaceID,
				Title:         "Light Slot",
			}); err != nil {
				return pluginapi.ToolResult{}, err
			}
			return pluginapi.ToolResult{Content: "doc"}, nil
		}
		if err := run.Host.PublishUI(ctx, pluginapi.UIPublishBody{
			SurfaceID: in.SurfaceID,
			Event:     in.Event,
			Payload:   json.RawMessage(`{}`),
		}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		return pluginapi.ToolResult{Content: "event"}, nil
	}))

	h := startServer(t, srv)
	h.handshake("fixture.uipub.seq", "1.0.0", 4)

	readPublish := func(wantEvent string, wantSurface string, wantSeq uint64) {
		t.Helper()
		env := h.read()
		if env.Kind != pluginapi.KindNotify || env.Op != pluginapi.OpUIPublish {
			t.Fatalf("expected ui.publish notify for %q, got %+v", wantEvent, env)
		}
		body, err := pluginapi.DecodeUIPublishBody(env.Body)
		if err != nil {
			t.Fatalf("DecodeUIPublishBody failed: %v", err)
		}
		if body.SurfaceID != wantSurface || body.Event != wantEvent || body.MountSeq != wantSeq {
			t.Fatalf("publish mismatch: got surface=%q event=%q seq=%d, want surface=%q event=%q seq=%d (raw=%s)",
				body.SurfaceID, body.Event, body.MountSeq, wantSurface, wantEvent, wantSeq, string(env.Body))
		}
		if wantSeq == 0 && strings.Contains(string(env.Body), `"mountSeq"`) {
			t.Fatalf("expected wire JSON to omit mountSeq when 0, got %s", string(env.Body))
		}
	}

	// 1. ui.mount 请求路径：自动回填 scope.mountSeq=3，显式 MountSeq=77 覆盖。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:2", Op: pluginapi.OpUIMount, TimeoutMs: 1000,
		Body: json.RawMessage(`{"surfaceId":"surf-a","slotId":"slot-a","kind":"panel","mountSeq":3}`),
	})
	readPublish("mount_auto", "surf-a", 3)
	readPublish("mount_override", "surf-a", 77)
	if r := h.read(); r.ID != "h:2" || !*r.OK {
		t.Fatalf("mount surf-a(3) failed: %+v", r)
	}

	// 2. ui.mount 通知路径：回填自身 scope.mountSeq=11，且跨 surface 发布不串用当前 scope。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindNotify, Op: pluginapi.OpUIMount,
		Body: json.RawMessage(`{"surfaceId":"surf-b","slotId":"slot-b","kind":"panel","mountSeq":11}`),
	})
	readPublish("notify_auto", "surf-b", 11)
	readPublish("cross_surface", "surf-a", 3)
	waitChan(t, notifyMounted, "notify mount surf-b")

	// 3. ui.rpc 回调中自动回填 activeSeq=3，并允许显式覆盖为 88。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:3", Op: pluginapi.OpUIRPC, TimeoutMs: 1000,
		Body: json.RawMessage(`{"surfaceId":"surf-a","method":"rpc_auto"}`),
	})
	readPublish("rpc_auto", "surf-a", 3)
	readPublish("rpc_override", "surf-a", 88)
	if r := h.read(); r.ID != "h:3" || !*r.OK {
		t.Fatalf("ui.rpc rpc_auto failed: %+v", r)
	}

	// 4. 替换挂载 surf-a(4) 后收到陈旧 unmount(3)：activeSeq 仍保持 4。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:4", Op: pluginapi.OpUIMount, TimeoutMs: 1000,
		Body: json.RawMessage(`{"surfaceId":"surf-a","slotId":"slot-a2","kind":"panel","mountSeq":4}`),
	})
	if r := h.read(); r.ID != "h:4" || !*r.OK {
		t.Fatalf("mount surf-a(4) failed: %+v", r)
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:5", Op: pluginapi.OpUIUnmount, TimeoutMs: 1000,
		Body: json.RawMessage(`{"surfaceId":"surf-a","reason":"replaced","mountSeq":3}`),
	})
	if r := h.read(); r.ID != "h:5" || !*r.OK {
		t.Fatalf("stale unmount surf-a(3) failed: %+v", r)
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:6", Op: pluginapi.OpToolCall, TimeoutMs: 1000,
		Body: json.RawMessage(`{"callId":"c:1","tool":"emit","input":{"surfaceId":"surf-a","event":"bg_active"}}`),
	})
	readPublish("bg_active", "surf-a", 4)
	if r := h.read(); r.ID != "h:6" || !*r.OK {
		t.Fatalf("tool emit bg_active failed: %+v", r)
	}

	// 5. 匹配序号 unmount(4) 精确清理 activeSeq，后续事件不再携带 mountSeq。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:7", Op: pluginapi.OpUIUnmount, TimeoutMs: 1000,
		Body: json.RawMessage(`{"surfaceId":"surf-a","reason":"closed","mountSeq":4}`),
	})
	if r := h.read(); r.ID != "h:7" || !*r.OK {
		t.Fatalf("unmount surf-a(4) failed: %+v", r)
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:8", Op: pluginapi.OpToolCall, TimeoutMs: 1000,
		Body: json.RawMessage(`{"callId":"c:2","tool":"emit","input":{"surfaceId":"surf-a","event":"bg_cleared"}}`),
	})
	readPublish("bg_cleared", "surf-a", 0)
	if r := h.read(); r.ID != "h:8" || !*r.OK {
		t.Fatalf("tool emit bg_cleared failed: %+v", r)
	}

	// 6. 挂载失败自动回滚 activeSeq，后续事件不会误填失效 mountSeq。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:9", Op: pluginapi.OpUIMount, TimeoutMs: 1000,
		Body: json.RawMessage(`{"surfaceId":"surf-fail","slotId":"slot-f","kind":"panel","mountSeq":9}`),
	})
	if r := h.read(); r.ID != "h:9" || *r.OK {
		t.Fatalf("mount surf-fail(9) expected error, got %+v", r)
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:10", Op: pluginapi.OpToolCall, TimeoutMs: 1000,
		Body: json.RawMessage(`{"callId":"c:3","tool":"emit","input":{"surfaceId":"surf-fail","event":"after_fail"}}`),
	})
	readPublish("after_fail", "surf-fail", 0)
	if r := h.read(); r.ID != "h:10" || !*r.OK {
		t.Fatalf("tool emit after_fail failed: %+v", r)
	}

	// 7. 轻槽位纯文档发布不回填 activeSeq（即使 docID 与活跃表面同名），且越界 mountSeq 被直接拒绝。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:11", Op: pluginapi.OpToolCall, TimeoutMs: 1000,
		Body: json.RawMessage(`{"callId":"c:4","tool":"emit","input":{"surfaceId":"surf-b","docOnly":true}}`),
	})
	readPublish("", "surf-b", 0)
	if r := h.read(); r.ID != "h:11" || !*r.OK {
		t.Fatalf("tool emit docOnly failed: %+v", r)
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:12", Op: pluginapi.OpToolCall, TimeoutMs: 1000,
		Body: json.RawMessage(`{"callId":"c:5","tool":"emit","input":{"surfaceId":"surf-b","badSeq":true}}`),
	})
	if r := h.read(); r.ID != "h:12" || !*r.OK {
		t.Fatalf("tool emit badSeq failed: %+v", r)
	}
}
