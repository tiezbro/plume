// stage1_mount_rpc_regression_test.go 验证 Stage 1 宿主代际与挂载序号隔离：
// 覆盖 UnmountUI 跨代不误伤、挂载态 InvokeUIRPC 严禁冷启动、半填写与未白名单非挂载 RPC 拒绝、
// OnUIHTMLPublish 真实实例代际透传及 DispatchActionForGeneration 真实 SurfaceID/SlotID/SessionID 回传。
package pluginhost

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestStage1HostMountGenerationUnmountIsolationAndNoColdStartRPC(t *testing.T) {
	const pid = "vendor.stage1.iso"
	pub, priv := generateTestKeypair(t)
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	installSignedManifestPlugin(
		t,
		filepath.Join(pluginsDir, pid),
		versionedEchoManifest(pid, "1.0.0", "Stage1 Iso"),
		"k1",
		priv,
	)

	var launches atomic.Int32
	host := New(Config{
		DataDir: dataDir,
		Launcher: &memChildLauncher{newChild: func() Child {
			n := launches.Add(1)
			return newMountSeqAwareChild(42000+int(n), true, false)
		}},
		TrustPolicy: TrustPolicy{Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}}},
	})
	t.Cleanup(func() { _ = host.Close(context.Background()) })

	ctx := context.Background()
	if _, err := host.Refresh(ctx); err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}

	// 1. 插件未运行时，挂载态 InvokeUIRPC 必须直接返 CodeProcessExited 且严禁冷启动（launches 仍为 0）。
	_, err := host.InvokeUIRPC(ctx, pid, "inst:vendor.stage1.iso:99", 1, pluginapi.UIRPCRequest{
		SurfaceID: "panel-1",
		Method:    "ping",
	})
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeProcessExited {
		t.Fatalf("mounted InvokeUIRPC on stopped plugin want CodeProcessExited, got %v", err)
	}
	if launches.Load() != 0 {
		t.Fatalf("mounted InvokeUIRPC must never cold-start plugin, got launches=%d", launches.Load())
	}

	// 2. 半填写（仅填 generation 或仅填 mountSeq）以及未入白名单的非挂载视图 RPC（含 I30 清理后的 5 个 usage/media_gallery 方法）一律返 CodeInvalidArgument 且零冷启动。
	for _, tc := range []struct {
		name   string
		gen    string
		seq    uint64
		method string
	}{
		{"gen_only", "inst:x:1", 0, "ping"},
		{"seq_only", "", 1, "ping"},
		{"unmounted_view_rpc", "", 0, "ping"},
		{"unmounted_usage_query", "", 0, "usage.query"},
		{"unmounted_usage_export", "", 0, "usage.exportCsv"},
		{"unmounted_media_gallery_list", "", 0, pluginapi.MediaGalleryRPCList},
		{"unmounted_media_gallery_detail", "", 0, pluginapi.MediaGalleryRPCDetail},
		{"unmounted_media_gallery_action", "", 0, pluginapi.MediaGalleryRPCAction},
	} {
		_, rerr := host.InvokeUIRPC(ctx, pid, tc.gen, tc.seq, pluginapi.UIRPCRequest{
			SurfaceID: "panel-1",
			Method:    tc.method,
		})
		if !errors.As(rerr, &perr) || perr.Code != pluginapi.CodeInvalidArgument {
			t.Fatalf("%s want CodeInvalidArgument, got %v", tc.name, rerr)
		}
	}
	if launches.Load() != 0 {
		t.Fatalf("rejected InvokeUIRPC must not cold-start plugin, got launches=%d", launches.Load())
	}

	// 3. 合法非挂载静态命令 slot.invoke 允许按需冷启动并直达插件（mountSeqAwareChild 对未挂载面返 CodeNotFound 说明已实际派发）。
	_, slotErr := host.InvokeUIRPC(ctx, pid, "", 0, pluginapi.UIRPCRequest{
		SurfaceID: "static-slot",
		Method:    "slot.invoke",
	})
	if !errors.As(slotErr, &perr) || perr.Code != pluginapi.CodeNotFound {
		t.Fatalf("static slot.invoke expected to reach plugin handler (not_found from mock), got %v", slotErr)
	}
	if launches.Load() != 1 {
		t.Fatalf("expected 1 launch after slot.invoke, got %d", launches.Load())
	}

	// 4. 在代际 1 挂载 surf-same (seq=1)，重启换代到代际 2 并同表面挂载 (seq=1)：
	//    旧代际 UnmountUI(gen1, surf-same, seq=1) 必须安全返回 nil 且绝不误伤代际 2 的 surf-same。
	gen1 := mustMountSeqPanel(t, host, pid, "surf-same", "slot-v1", 1)
	if err := host.SetUserEnabled(ctx, pid, false); err != nil {
		t.Fatalf("disable failed: %v", err)
	}
	if err := host.SetUserEnabled(ctx, pid, true); err != nil {
		t.Fatalf("enable failed: %v", err)
	}
	gen2 := mustMountSeqPanel(t, host, pid, "surf-same", "slot-v2", 1)
	if gen2 == gen1 {
		t.Fatalf("expected distinct instance generation after restart, both=%q", gen2)
	}

	if err := host.UnmountUI(ctx, pid, gen1, pluginapi.UIUnmountBody{
		SurfaceID: "surf-same",
		Reason:    "stale_gen_close",
		MountSeq:  1,
	}); err != nil {
		t.Fatalf("stale-generation UnmountUI must return nil, got %v", err)
	}

	// 代际 2 的 surf-same 必须仍活跃且可正常处理挂载态 RPC；旧代际 RPC 被拒返 CodeProcessExited。
	rpc2, err := host.InvokeUIRPC(ctx, pid, gen2, 1, pluginapi.UIRPCRequest{
		SurfaceID: "surf-same",
		Method:    "ping",
	})
	if err != nil || string(rpc2.Result) == "" {
		t.Fatalf("gen2 surf-same must stay alive after stale gen1 unmount: res=%+v err=%v", rpc2, err)
	}
	if _, staleErr := host.InvokeUIRPC(ctx, pid, gen1, 1, pluginapi.UIRPCRequest{
		SurfaceID: "surf-same",
		Method:    "ping",
	}); !errors.As(staleErr, &perr) || perr.Code != pluginapi.CodeProcessExited {
		t.Fatalf("stale gen1 mounted InvokeUIRPC want CodeProcessExited, got %v", staleErr)
	}
}

func TestStage1HostHTMLPublishGenerationAndActionRealSlotIDSessionID(t *testing.T) {
	const pid = "plume.stage1.action"
	actionCh := make(chan pluginapi.UIActionRequest, 2)
	htmlEvCh := make(chan struct {
		pluginID string
		gen      string
		body     pluginapi.UIPublishBody
	}, 2)

	manifest := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              pid,
		Version:         "1.0.0",
		DisplayName:     "Stage1 Action Probe",
		API:             pluginapi.V2_2Range,
		Runtime:         pluginapi.RuntimeNativeBin,
		Capabilities: []pluginapi.CapabilityGrant{
			{Name: pluginapi.CapUIPublish, Reason: "publish declarative docs and view events"},
		},
		UISlots: []pluginapi.UISlotDecl{
			{Kind: pluginapi.UISlotComposerChip, ID: "real-chip-slot", Title: "Chip"},
		},
	}

	batch := NewUIBatch(UIBatchConfig{
		Deliver:     func(fn func()) { fn() },
		MinInterval: time.Nanosecond,
	})
	host := New(Config{
		DataDir: t.TempDir(),
		UIBatch: batch,
		OnUIHTMLPublish: func(pluginID, instanceGeneration string, body pluginapi.UIPublishBody) {
			htmlEvCh <- struct {
				pluginID string
				gen      string
				body     pluginapi.UIPublishBody
			}{pluginID: pluginID, gen: instanceGeneration, body: body}
		},
	})
	t.Cleanup(func() { _ = host.Close(context.Background()) })

	err := host.RegisterInProcessPlugin(InProcessPluginSpec{
		Manifest: manifest,
		RunStream: func(_ context.Context, r io.Reader, w io.Writer) error {
			var writeMu sync.Mutex
			writeEnv := func(env pluginapi.Envelope) error {
				writeMu.Lock()
				defer writeMu.Unlock()
				return pluginapi.WriteFrame(w, env)
			}
			br := bufio.NewReaderSize(r, 64*1024)
			for {
				env, rerr := pluginapi.ReadFrame(br)
				if rerr != nil {
					return nil
				}
				if env.Kind != pluginapi.KindRequest {
					continue
				}
				switch env.Op {
				case pluginapi.OpHello:
					req, derr := pluginapi.DecodeHelloRequest(env.Body)
					if derr != nil {
						return derr
					}
					sel, nerr := pluginapi.Negotiate(req.API, pluginapi.V2_2Range)
					if nerr != nil {
						return nerr
					}
					body, _ := json.Marshal(pluginapi.HelloResponse{
						PluginID:       req.PluginID,
						PluginVersion:  req.PluginVersion,
						ManifestSHA256: req.ManifestSHA256,
						Selected:       sel,
						Nonce:          req.Nonce,
						Concurrency:    2,
						Features:       []string{pluginapi.FeatureUIMountSeq},
					})
					_ = writeEnv(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: body})
				case pluginapi.OpPing:
					_ = writeEnv(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{}`)})
				case pluginapi.OpShutdown:
					_ = writeEnv(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{}`)})
					return nil
				case pluginapi.OpUIMount:
					req, derr := pluginapi.DecodeUIMountRequest(env.Body)
					if derr != nil {
						return derr
					}
					rawDoc, _ := json.Marshal(uischema.Document{
						SchemaVersion: uischema.SchemaVersion,
						Slot:          uischema.SlotComposerChip,
						ID:            "chip-doc",
						Title:         "Chip",
						Nodes:         []uischema.Node{{Kind: uischema.NodeButton, ID: "act-run", Label: "Run"}},
					})
					docPub, _ := json.Marshal(pluginapi.UIPublishBody{
						SurfaceID: "session:sess-9:chip-surface",
						SlotID:    "real-chip-slot",
						Revision:  1,
						Document:  rawDoc,
					})
					_ = writeEnv(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindNotify, Op: pluginapi.OpUIPublish, Body: docPub})
					evPub, _ := json.Marshal(pluginapi.UIPublishBody{
						SurfaceID: req.SurfaceID,
						SlotID:    req.SlotID,
						MountSeq:  req.MountSeq,
						Revision:  1,
						Event:     "panel.ready",
						Payload:   json.RawMessage(`{"ready":true}`),
					})
					_ = writeEnv(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindNotify, Op: pluginapi.OpUIPublish, Body: evPub})
					_ = writeEnv(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{}`)})
				case pluginapi.OpUIAction:
					var actReq pluginapi.UIActionRequest
					_ = json.Unmarshal(env.Body, &actReq)
					actionCh <- actReq
					_ = writeEnv(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{}`)})
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("RegisterInProcessPlugin failed: %v", err)
	}

	ctx := context.Background()
	_, gen, err := host.MountUI(ctx, pid, pluginapi.UIMountRequest{
		SurfaceID: "panel-surf",
		SlotID:    "real-chip-slot",
		Kind:      pluginapi.UISlotComposerChip,
		MountSeq:  5,
	})
	if err != nil || gen == "" {
		t.Fatalf("MountUI failed: gen=%q err=%v", gen, err)
	}

	select {
	case ev := <-htmlEvCh:
		if ev.pluginID != pid || ev.gen != gen || ev.body.SurfaceID != "panel-surf" || ev.body.MountSeq != 5 || ev.body.Event != "panel.ready" {
			t.Fatalf("unexpected OnUIHTMLPublish event: %+v (want gen=%q)", ev, gen)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for OnUIHTMLPublish callback")
	}

	waitUntil(t, 2*time.Second, func() bool {
		_, ok := batch.Lookup(pid, gen, "session:sess-9:chip-surface", "sess-9", "chip-doc")
		return ok
	}, "session scoped doc in UIBatch")

	if err := host.DispatchActionForGeneration(ctx, pid, gen, "session:sess-9:chip-surface", "sess-9", uischema.ActionEvent{
		DocumentID: "chip-doc",
		Slot:       uischema.SlotComposerChip,
		Revision:   1,
		ActionID:   "act-run",
	}); err != nil {
		t.Fatalf("DispatchActionForGeneration failed: %v", err)
	}

	select {
	case got := <-actionCh:
		if got.SurfaceID != "session:sess-9:chip-surface" || got.SlotID != "real-chip-slot" || got.SessionID != "sess-9" || got.ActionID != "act-run" {
			t.Fatalf("UIActionRequest did not preserve real SurfaceID/SlotID/SessionID: %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for plugin OnUIAction")
	}
}
