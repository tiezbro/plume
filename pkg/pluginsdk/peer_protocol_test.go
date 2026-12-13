// peer_protocol_test.go 验证 JSON Schema 校验、错误脱敏、握手拒绝、方向约束与有界写队列控制预留。
package pluginsdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func TestJSONSchemaValidationAndRedaction(t *testing.T) {
	t.Run("rejects_invalid_input_before_handler", func(t *testing.T) {
		srv := New(pluginapi.Identity{ID: "fixture.typed", Version: "1.0.0"})
		var hits atomic.Int32
		mustNoErr(t, srv.Tool("echo", testEchoTextSchema, func(_ context.Context, run ToolRun) (pluginapi.ToolResult, error) {
			hits.Add(1)
			return pluginapi.ToolResult{Output: run.Call.Input}, nil
		}))
		h := startServer(t, srv)
		h.handshake("fixture.typed", "1.0.0", 4)

		h.send(pluginapi.Envelope{
			V: 2, Kind: pluginapi.KindRequest, ID: "h:2", Op: pluginapi.OpToolCall, TimeoutMs: 5000,
			Body: json.RawMessage(`{"callId":"c1","tool":"echo","input":{"text":true}}`),
		})
		resp := h.read()
		if *resp.OK || resp.Error == nil || resp.Error.Code != pluginapi.CodeInvalidArgument || hits.Load() != 0 {
			t.Fatalf("expected invalid_argument with 0 hits, got resp=%+v hits=%d", resp, hits.Load())
		}
	})

	t.Run("with_manifest_binds_schema_and_aliases", func(t *testing.T) {
		srv := New(pluginapi.Identity{ID: "fixture.manifest", Version: "1.0.0"})
		m := pluginapi.Manifest{
			ManifestVersion: pluginapi.ManifestVersion,
			ID:              "fixture.manifest",
			Version:         "1.0.0",
			DisplayName:     "Manifest Fixture",
			API:             pluginapi.V2_0Range,
			Runtime:         pluginapi.RuntimeNativeBin,
			Artifacts: map[string]pluginapi.Artifact{
				"darwin-arm64": {Path: "bin/darwin-arm64/plugin", SHA256: testManifestSHA},
			},
			Tools: []pluginapi.ToolDef{{
				Name: "echo", Description: "Echo tool", Aliases: []string{"echo_alias"}, InputSchema: testEchoTextSchema,
			}},
			Limits: &pluginapi.ResourceLimits{MaxToolConcurrency: 3},
		}
		mustNoErr(t, srv.WithManifest(m))
		mustNoErr(t, srv.Tool("echo", nil, func(_ context.Context, run ToolRun) (pluginapi.ToolResult, error) {
			return pluginapi.ToolResult{Output: run.Call.Input}, nil
		}))
		h := startServer(t, srv)
		hr := h.handshake("fixture.manifest", "1.0.0", 0)
		if hr.Concurrency != 3 {
			t.Fatalf("expected manifest concurrency 3, got %d", hr.Concurrency)
		}
		h.send(pluginapi.Envelope{
			V: 2, Kind: pluginapi.KindRequest, ID: "h:2", Op: pluginapi.OpToolCall, TimeoutMs: 5000,
			Body: json.RawMessage(`{"callId":"c1","tool":"echo_alias","input":{"text":"via-alias"}}`),
		})
		if r := h.read(); !*r.OK || !strings.Contains(string(r.Body), `"via-alias"`) {
			t.Fatalf("alias call failed: %+v err=%+v", r, r.Error)
		}
	})

	t.Run("unbound_tool_refused_at_serve", func(t *testing.T) {
		srv := New(pluginapi.Identity{ID: "fixture.unbound", Version: "1.0.0"})
		mustNoErr(t, srv.Tool("echo", nil, func(_ context.Context, _ ToolRun) (pluginapi.ToolResult, error) {
			return pluginapi.ToolResult{}, nil
		}))
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		defer func() { _ = inR.Close(); _ = inW.Close(); _ = outR.Close(); _ = outW.Close() }()
		err := srv.Serve(context.Background(), inR, outW)
		var perr *pluginapi.Error
		if !errors.As(err, &perr) || perr.Code != pluginapi.CodeInvalidManifest {
			t.Fatalf("expected invalid_manifest, got %v", err)
		}
	})

	t.Run("ordinary_go_error_redacted", func(t *testing.T) {
		const sentinel = "SECRET_USER_INPUT_9911"
		srv := New(pluginapi.Identity{ID: "fixture.err", Version: "1.0.0"})
		mustNoErr(t, srv.Tool("fail_plain", testEmptySchema, func(_ context.Context, _ ToolRun) (pluginapi.ToolResult, error) {
			return pluginapi.ToolResult{}, fmt.Errorf("failed on %s at /private/path", sentinel)
		}))
		h := startServer(t, srv)
		h.handshake("fixture.err", "1.0.0", 4)
		h.send(pluginapi.Envelope{
			V: 2, Kind: pluginapi.KindRequest, ID: "h:2", Op: pluginapi.OpToolCall, TimeoutMs: 5000,
			Body: json.RawMessage(`{"callId":"c1","tool":"fail_plain","input":{}}`),
		})
		resp := h.read()
		if *resp.OK || resp.Error == nil || resp.Error.Code != pluginapi.CodeHandlerError || strings.Contains(resp.Error.Message, sentinel) {
			t.Fatalf("expected redacted handler_error, got %+v err=%+v", resp, resp.Error)
		}
	})
}

func TestHandshakeRejectionsAndDirectionChecks(t *testing.T) {
	t.Run("non_hello_first", func(t *testing.T) {
		srv := New(pluginapi.Identity{ID: "fixture.bad", Version: "1.0.0"})
		h := startServer(t, srv)
		h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindRequest, ID: "h:1", Op: pluginapi.OpPing, TimeoutMs: 1000, Body: json.RawMessage(`{}`)})
		resp := h.read()
		if *resp.OK || resp.Error.Code != pluginapi.CodeProtocolError {
			t.Fatalf("expected protocol_error before hello, got %+v", resp)
		}
		<-h.done
		if h.serveErr() == nil {
			t.Fatal("expected Serve to fail on pre-hello request")
		}
	})

	t.Run("wrong_cancel_direction", func(t *testing.T) {
		srv := New(pluginapi.Identity{ID: "fixture.dir", Version: "1.0.0"})
		h := startServer(t, srv)
		h.handshake("fixture.dir", "1.0.0", 4)
		h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindNotify, Op: pluginapi.OpCancel, Body: json.RawMessage(`{"requestId":"p:1"}`)})
		<-h.done
		var perr *pluginapi.Error
		if !errors.As(h.serveErr(), &perr) || perr.Code != pluginapi.CodeProtocolError {
			t.Fatalf("expected protocol_error on wrong cancel direction, got %v", h.serveErr())
		}
	})

	t.Run("wrong_notify_direction", func(t *testing.T) {
		srv := New(pluginapi.Identity{ID: "fixture.dir2", Version: "1.0.0"})
		h := startServer(t, srv)
		h.handshake("fixture.dir2", "1.0.0", 4)
		h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindNotify, Op: pluginapi.OpUIPublish, Body: json.RawMessage(`{"surfaceId":"s1","event":"x"}`)})
		<-h.done
		var perr *pluginapi.Error
		if !errors.As(h.serveErr(), &perr) || perr.Code != pluginapi.CodeProtocolError {
			t.Fatalf("expected protocol_error on P->H notify arriving H->P, got %v", h.serveErr())
		}
	})
}

type blockingWriter struct {
	entered chan struct{}
	once    sync.Once
	unblock chan struct{}
	writes  chan []byte
}

func (b *blockingWriter) Write(p []byte) (int, error) {
	b.once.Do(func() { close(b.entered) })
	<-b.unblock
	cp := make([]byte, len(p))
	copy(cp, p)
	b.writes <- cp
	return len(p), nil
}

func TestBoundedWriterReservesControlCapacity(t *testing.T) {
	bw := &blockingWriter{
		entered: make(chan struct{}),
		unblock: make(chan struct{}),
		writes:  make(chan []byte, maxWriterFrames+4),
	}
	w := newBoundedWriter(bw, nil)
	defer func() {
		select {
		case <-bw.unblock:
		default:
			close(bw.unblock)
		}
		w.close()
		<-w.done
	}()

	normalEnv := pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindNotify, Op: pluginapi.OpCancel,
		Body: json.RawMessage(`{"requestId":"p:1"}`),
	}
	mustNoErr(t, w.enqueue(normalEnv, false, nil))
	<-bw.entered

	for i := 0; i < maxNormalWriterFrames; i++ {
		if err := w.enqueue(normalEnv, false, nil); err != nil {
			t.Fatalf("normal enqueue %d unexpectedly failed: %v", i, err)
		}
	}
	if err := w.enqueue(normalEnv, false, nil); err == nil {
		t.Fatal("expected normal queue full error")
	}

	ctrlEnv := pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindResponse, ID: "h:99", OK: pluginapi.BoolPtr(true),
		Body: json.RawMessage(`{}`),
	}
	mustNoErr(t, w.enqueue(ctrlEnv, true, nil))
	close(bw.unblock)

	totalExpected := maxNormalWriterFrames + 2
	var lastGot pluginapi.Envelope
	for i := 0; i < totalExpected; i++ {
		raw := <-bw.writes
		env, err := pluginapi.DecodeFrame(raw[:len(raw)-1])
		if err != nil {
			t.Fatalf("frame %d decode failed: %v", i, err)
		}
		lastGot = env
		if i < totalExpected-1 && env.ID == "h:99" {
			t.Fatalf("control frame jumped FIFO order at index %d", i)
		}
	}
	if lastGot.ID != "h:99" {
		t.Fatalf("expected control frame last in FIFO order, got %+v", lastGot)
	}
}

func TestUIMountSeqFeatureAndStaleGuard(t *testing.T) {
	// 1. 验证默认与自定义 WithFeatures 均自动宣告 FeatureUIMountSeq 且不超 32 项上限。
	defSrv := New(pluginapi.Identity{ID: "fixture.uiseq.def", Version: "1.0.0"})
	if !slices.Contains(defSrv.copyFeatures(), pluginapi.FeatureUIMountSeq) {
		t.Fatalf("default features must include %q, got %v", pluginapi.FeatureUIMountSeq, defSrv.copyFeatures())
	}
	customSrv := New(pluginapi.Identity{ID: "fixture.uiseq.custom", Version: "1.0.0"})
	mustNoErr(t, customSrv.WithFeatures("custom.alpha"))
	if feats := customSrv.copyFeatures(); !slices.Contains(feats, "custom.alpha") || !slices.Contains(feats, pluginapi.FeatureUIMountSeq) {
		t.Fatalf("custom features must preserve custom flag and include %q, got %v", pluginapi.FeatureUIMountSeq, feats)
	}
	full32 := make([]string, 32)
	for i := range full32 {
		full32[i] = fmt.Sprintf("feat-%02d", i)
	}
	capSrv := New(pluginapi.Identity{ID: "fixture.uiseq.cap", Version: "1.0.0"})
	mustNoErr(t, capSrv.WithFeatures(full32...))
	if feats := capSrv.copyFeatures(); len(feats) != 32 {
		t.Fatalf("features must not exceed 32 items, got %d", len(feats))
	}

	// 2. 验证请求入口与通知入口：mount A -> mount B -> 延迟 unmount A -> B 仍正常收发 ui.rpc。
	srv := New(pluginapi.Identity{ID: "fixture.uiseq.guard", Version: "1.0.0"})
	var (
		stateMu     sync.Mutex
		activeSlots = map[string]string{}
		unmounts    []pluginapi.UIUnmountBody
	)
	unmountCh := make(chan pluginapi.UIUnmountBody, 8)
	mountCh := make(chan pluginapi.UIMountRequest, 8)

	mustNoErr(t, srv.OnUIMount(func(_ context.Context, req pluginapi.UIMountRequest, _ *Host) error {
		stateMu.Lock()
		activeSlots[req.SurfaceID] = req.SlotID
		stateMu.Unlock()
		mountCh <- req
		return nil
	}))
	mustNoErr(t, srv.OnUIUnmount(func(_ context.Context, body pluginapi.UIUnmountBody, _ *Host) error {
		stateMu.Lock()
		delete(activeSlots, body.SurfaceID)
		unmounts = append(unmounts, body)
		stateMu.Unlock()
		unmountCh <- body
		return nil
	}))
	mustNoErr(t, srv.OnUIRPC(func(_ context.Context, req pluginapi.UIRPCRequest, _ *Host) (pluginapi.UIRPCResponse, error) {
		stateMu.Lock()
		slot, ok := activeSlots[req.SurfaceID]
		stateMu.Unlock()
		if !ok {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "surface not mounted")
		}
		raw, _ := json.Marshal(map[string]string{"slot": slot, "method": req.Method})
		return pluginapi.UIRPCResponse{Result: raw}, nil
	}))

	h := startServer(t, srv)
	hr := h.handshake("fixture.uiseq.guard", "1.0.0", 4)
	if !slices.Contains(hr.Features, pluginapi.FeatureUIMountSeq) {
		t.Fatalf("hello response must advertise %q, got %v", pluginapi.FeatureUIMountSeq, hr.Features)
	}

	// 请求入口：mount A(1) -> mount B(2) -> 延迟 unmount A(1) -> 延迟 mount A(1) -> ui.rpc 仍命中 B。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:2", Op: pluginapi.OpUIMount, TimeoutMs: 1000,
		Body: json.RawMessage(`{"surfaceId":"surf-req","slotId":"slot-A","kind":"panel","mountSeq":1}`),
	})
	if r := h.read(); !*r.OK {
		t.Fatalf("mount A failed: %+v", r)
	}
	waitChan(t, mountCh, "mount A")

	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:3", Op: pluginapi.OpUIMount, TimeoutMs: 1000,
		Body: json.RawMessage(`{"surfaceId":"surf-req","slotId":"slot-B","kind":"panel","mountSeq":2}`),
	})
	if r := h.read(); !*r.OK {
		t.Fatalf("mount B failed: %+v", r)
	}
	waitChan(t, mountCh, "mount B")

	// 延迟 unmount A(1) 与延迟 mount A(1) 均须被静默吸收（返回 {}，不触发 handler）。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:4", Op: pluginapi.OpUIUnmount, TimeoutMs: 1000,
		Body: json.RawMessage(`{"surfaceId":"surf-req","reason":"replaced","mountSeq":1}`),
	})
	if r := h.read(); !*r.OK || string(r.Body) != `{}` {
		t.Fatalf("stale unmount A must return ok {}: %+v", r)
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:5", Op: pluginapi.OpUIMount, TimeoutMs: 1000,
		Body: json.RawMessage(`{"surfaceId":"surf-req","slotId":"slot-A","kind":"panel","mountSeq":1}`),
	})
	if r := h.read(); !*r.OK || string(r.Body) != `{}` {
		t.Fatalf("stale mount A must return ok {}: %+v", r)
	}

	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:6", Op: pluginapi.OpUIRPC, TimeoutMs: 1000,
		Body: json.RawMessage(`{"surfaceId":"surf-req","method":"ping"}`),
	})
	if r := h.read(); !*r.OK || !strings.Contains(string(r.Body), `"slot-B"`) {
		t.Fatalf("ui.rpc after stale unmount A must still hit slot-B, got %+v err=%+v", r, r.Error)
	}

	// 非法 mountSeq=0 必须返回 invalid_argument。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:7", Op: pluginapi.OpUIUnmount, TimeoutMs: 1000,
		Body: json.RawMessage(`{"surfaceId":"surf-req","mountSeq":0}`),
	})
	if r := h.read(); *r.OK || r.Error == nil || r.Error.Code != pluginapi.CodeInvalidArgument {
		t.Fatalf("mountSeq=0 must return invalid_argument, got %+v", r)
	}

	// 匹配序号 unmount B(2) 正常卸载。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:8", Op: pluginapi.OpUIUnmount, TimeoutMs: 1000,
		Body: json.RawMessage(`{"surfaceId":"surf-req","reason":"closed","mountSeq":2}`),
	})
	if r := h.read(); !*r.OK {
		t.Fatalf("unmount B failed: %+v", r)
	}
	if u := waitChan(t, unmountCh, "unmount B"); u.MountSeq != 2 || u.Reason != "closed" {
		t.Fatalf("unexpected unmount B body: %+v", u)
	}

	// 通知入口：mount A(10) -> mount B(11) -> 延迟 unmount A(10) -> 延迟 mount A(10) -> ui.rpc 仍命中 B。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindNotify, Op: pluginapi.OpUIMount,
		Body: json.RawMessage(`{"surfaceId":"surf-ntf","slotId":"slot-A","kind":"panel","mountSeq":10}`),
	})
	if got := waitChan(t, mountCh, "notify mount A"); got.MountSeq != 10 {
		t.Fatalf("unexpected notify mount A: %+v", got)
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindNotify, Op: pluginapi.OpUIMount,
		Body: json.RawMessage(`{"surfaceId":"surf-ntf","slotId":"slot-B","kind":"panel","mountSeq":11}`),
	})
	if got := waitChan(t, mountCh, "notify mount B"); got.MountSeq != 11 {
		t.Fatalf("unexpected notify mount B: %+v", got)
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindNotify, Op: pluginapi.OpUIUnmount,
		Body: json.RawMessage(`{"surfaceId":"surf-ntf","reason":"replaced","mountSeq":10}`),
	})
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindNotify, Op: pluginapi.OpUIMount,
		Body: json.RawMessage(`{"surfaceId":"surf-ntf","slotId":"slot-A","kind":"panel","mountSeq":10}`),
	})

	// 通知先于 ui.rpc 写入流，先发一次无害 ping 确保读环已处理上述两条通知，再核验 B 仍活跃。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:9", Op: pluginapi.OpPing, TimeoutMs: 1000, Body: json.RawMessage(`{}`),
	})
	if r := h.read(); !*r.OK {
		t.Fatalf("ping failed: %+v", r)
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:10", Op: pluginapi.OpUIRPC, TimeoutMs: 1000,
		Body: json.RawMessage(`{"surfaceId":"surf-ntf","method":"ping"}`),
	})
	if r := h.read(); !*r.OK || !strings.Contains(string(r.Body), `"slot-B"`) {
		t.Fatalf("notify path: ui.rpc after stale unmount A must still hit slot-B, got %+v err=%+v", r, r.Error)
	}

	// 兼容旧调用方无序号 ui.unmount 通知：直接卸载并清理活跃记录。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindNotify, Op: pluginapi.OpUIUnmount,
		Body: json.RawMessage(`{"surfaceId":"surf-ntf","reason":"legacy_close"}`),
	})
	if u := waitChan(t, unmountCh, "legacy notify unmount"); u.SurfaceID != "surf-ntf" || u.MountSeq != 0 {
		t.Fatalf("unexpected legacy unmount body: %+v", u)
	}
	stateMu.Lock()
	gotUnmounts := len(unmounts)
	stateMu.Unlock()
	if gotUnmounts != 2 {
		t.Fatalf("stale unmounts must never invoke onUIUnmount, expected 2 total unmounts, got %d", gotUnmounts)
	}
}

func TestUIMountSeqUnmountedHighWaterMark(t *testing.T) {
	srv := New(pluginapi.Identity{ID: "fixture.uiseq.hwm", Version: "1.0.0"})
	var (
		mu          sync.Mutex
		activeSlots = map[string]string{}
		mounts      []pluginapi.UIMountRequest
		unmounts    []pluginapi.UIUnmountBody
	)
	mustNoErr(t, srv.OnUIMount(func(_ context.Context, req pluginapi.UIMountRequest, _ *Host) error {
		mu.Lock()
		activeSlots[req.SurfaceID] = req.SlotID
		mounts = append(mounts, req)
		mu.Unlock()
		return nil
	}))
	mustNoErr(t, srv.OnUIUnmount(func(_ context.Context, body pluginapi.UIUnmountBody, _ *Host) error {
		mu.Lock()
		delete(activeSlots, body.SurfaceID)
		unmounts = append(unmounts, body)
		mu.Unlock()
		return nil
	}))
	mustNoErr(t, srv.OnUIRPC(func(_ context.Context, req pluginapi.UIRPCRequest, _ *Host) (pluginapi.UIRPCResponse, error) {
		mu.Lock()
		slot, ok := activeSlots[req.SurfaceID]
		mu.Unlock()
		if !ok {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "surface not mounted")
		}
		raw, _ := json.Marshal(map[string]string{"slot": slot})
		return pluginapi.UIRPCResponse{Result: raw}, nil
	}))

	h := startServer(t, srv)
	h.handshake("fixture.uiseq.hwm", "1.0.0", 4)

	nextID := 1
	sendReq := func(op pluginapi.Op, body string) pluginapi.Envelope {
		nextID++
		h.send(pluginapi.Envelope{
			V: 2, Kind: pluginapi.KindRequest, ID: fmt.Sprintf("h:%d", nextID), Op: op, TimeoutMs: 1000,
			Body: json.RawMessage(body),
		})
		return h.read()
	}

	// 1. 先到 unmount(1) 再到延迟 mount(1)：不得复活已卸载表面。
	if r := sendReq(pluginapi.OpUIUnmount, `{"surfaceId":"surf-early","reason":"closed","mountSeq":1}`); !*r.OK {
		t.Fatalf("early unmount(1) failed: %+v", r)
	}
	if r := sendReq(pluginapi.OpUIMount, `{"surfaceId":"surf-early","slotId":"slot-A","kind":"panel","mountSeq":1}`); !*r.OK || string(r.Body) != `{}` {
		t.Fatalf("delayed mount(1) after unmount(1) must return ok {}: %+v", r)
	}
	if r := sendReq(pluginapi.OpUIRPC, `{"surfaceId":"surf-early","method":"ping"}`); *r.OK || r.Error == nil || r.Error.Code != pluginapi.CodeNotFound {
		t.Fatalf("delayed mount(1) must not resurrect surf-early, got %+v", r)
	}

	// 2. mount(1) -> mount(2) -> unmount(2) -> stale mount(1) / stale unmount(1) 均忽略，后续 mount(3) 正常生效。
	if r := sendReq(pluginapi.OpUIMount, `{"surfaceId":"surf-seq","slotId":"slot-A","kind":"panel","mountSeq":1}`); !*r.OK {
		t.Fatalf("mount(1) failed: %+v", r)
	}
	if r := sendReq(pluginapi.OpUIMount, `{"surfaceId":"surf-seq","slotId":"slot-B","kind":"panel","mountSeq":2}`); !*r.OK {
		t.Fatalf("mount(2) failed: %+v", r)
	}
	if r := sendReq(pluginapi.OpUIUnmount, `{"surfaceId":"surf-seq","reason":"closed","mountSeq":2}`); !*r.OK {
		t.Fatalf("unmount(2) failed: %+v", r)
	}
	if r := sendReq(pluginapi.OpUIMount, `{"surfaceId":"surf-seq","slotId":"slot-A","kind":"panel","mountSeq":1}`); !*r.OK || string(r.Body) != `{}` {
		t.Fatalf("stale mount(1) must be ignored: %+v", r)
	}
	if r := sendReq(pluginapi.OpUIUnmount, `{"surfaceId":"surf-seq","reason":"replaced","mountSeq":1}`); !*r.OK || string(r.Body) != `{}` {
		t.Fatalf("stale unmount(1) must be ignored: %+v", r)
	}
	if r := sendReq(pluginapi.OpUIRPC, `{"surfaceId":"surf-seq","method":"ping"}`); *r.OK || r.Error == nil || r.Error.Code != pluginapi.CodeNotFound {
		t.Fatalf("surf-seq must stay unmounted after stale mount(1), got %+v", r)
	}
	if r := sendReq(pluginapi.OpUIMount, `{"surfaceId":"surf-seq","slotId":"slot-C","kind":"panel","mountSeq":3}`); !*r.OK {
		t.Fatalf("mount(3) after unmount(2) failed: %+v", r)
	}
	if r := sendReq(pluginapi.OpUIRPC, `{"surfaceId":"surf-seq","method":"ping"}`); !*r.OK || !strings.Contains(string(r.Body), `"slot-C"`) {
		t.Fatalf("mount(3) must be active on surf-seq, got %+v", r)
	}

	// 3. mount(10) -> 无序号 unmount -> stale mount(10) 仍被高水位拦截；无序号重挂后迟到 unmount(10) 也被拦截。
	if r := sendReq(pluginapi.OpUIMount, `{"surfaceId":"surf-legacy","slotId":"slot-10","kind":"panel","mountSeq":10}`); !*r.OK {
		t.Fatalf("mount(10) failed: %+v", r)
	}
	if r := sendReq(pluginapi.OpUIUnmount, `{"surfaceId":"surf-legacy","reason":"legacy_close"}`); !*r.OK {
		t.Fatalf("legacy unmount failed: %+v", r)
	}
	if r := sendReq(pluginapi.OpUIMount, `{"surfaceId":"surf-legacy","slotId":"slot-10","kind":"panel","mountSeq":10}`); !*r.OK || string(r.Body) != `{}` {
		t.Fatalf("stale mount(10) after legacy unmount must be ignored: %+v", r)
	}
	if r := sendReq(pluginapi.OpUIRPC, `{"surfaceId":"surf-legacy","method":"ping"}`); *r.OK || r.Error == nil || r.Error.Code != pluginapi.CodeNotFound {
		t.Fatalf("stale mount(10) must not resurrect surf-legacy, got %+v", r)
	}
	if r := sendReq(pluginapi.OpUIMount, `{"surfaceId":"surf-legacy","slotId":"slot-unseq","kind":"panel"}`); !*r.OK {
		t.Fatalf("legacy mount failed: %+v", r)
	}
	if r := sendReq(pluginapi.OpUIUnmount, `{"surfaceId":"surf-legacy","reason":"stale","mountSeq":10}`); !*r.OK || string(r.Body) != `{}` {
		t.Fatalf("stale unmount(10) after legacy remount must be ignored: %+v", r)
	}
	if r := sendReq(pluginapi.OpUIRPC, `{"surfaceId":"surf-legacy","method":"ping"}`); !*r.OK || !strings.Contains(string(r.Body), `"slot-unseq"`) {
		t.Fatalf("legacy remount must stay alive after stale unmount(10), got %+v", r)
	}

	mu.Lock()
	gotMounts, gotUnmounts := len(mounts), len(unmounts)
	mu.Unlock()
	if gotMounts != 5 || gotUnmounts != 3 {
		t.Fatalf("expected 5 effective mounts and 3 effective unmounts, got mounts=%d unmounts=%d", gotMounts, gotUnmounts)
	}
}

func TestUIMountSeqSameSurfaceFIFOSerialization(t *testing.T) {
	srv := New(pluginapi.Identity{ID: "fixture.uiseq.fifo", Version: "1.0.0"})
	var (
		mu              sync.Mutex
		activeSlots     = map[string]string{}
		trace           []string
		mount2Started   atomic.Bool
		cancel2Started  atomic.Bool
		cancel3Started  atomic.Bool
		unmount1Started = make(chan struct{})
		releaseUnmount1 = make(chan struct{})
		unmountCStarted = make(chan struct{})
		releaseUnmountC = make(chan struct{})
	)
	mustNoErr(t, srv.OnUIMount(func(_ context.Context, req pluginapi.UIMountRequest, _ *Host) error {
		if req.SurfaceID == "surf-race" && req.MountSeq == 2 {
			mount2Started.Store(true)
		}
		if req.SurfaceID == "surf-cancel" && req.MountSeq == 2 {
			cancel2Started.Store(true)
		}
		if req.SurfaceID == "surf-cancel" && req.MountSeq == 3 {
			cancel3Started.Store(true)
		}
		mu.Lock()
		if req.SurfaceID == "surf-race" {
			trace = append(trace, fmt.Sprintf("mount:%d:start", req.MountSeq))
		}
		activeSlots[req.SurfaceID] = req.SlotID
		if req.SurfaceID == "surf-race" {
			trace = append(trace, fmt.Sprintf("mount:%d:end", req.MountSeq))
		}
		mu.Unlock()
		return nil
	}))
	mustNoErr(t, srv.OnUIUnmount(func(ctx context.Context, body pluginapi.UIUnmountBody, _ *Host) error {
		if body.SurfaceID == "surf-race" && body.MountSeq == 1 {
			mu.Lock()
			trace = append(trace, "unmount:1:start")
			mu.Unlock()
			close(unmount1Started)
			select {
			case <-releaseUnmount1:
			case <-ctx.Done():
				return ctx.Err()
			}
			mu.Lock()
			delete(activeSlots, body.SurfaceID)
			trace = append(trace, "unmount:1:end")
			mu.Unlock()
			return nil
		}
		if body.SurfaceID == "surf-cancel" && body.MountSeq == 1 {
			close(unmountCStarted)
			select {
			case <-releaseUnmountC:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		mu.Lock()
		delete(activeSlots, body.SurfaceID)
		mu.Unlock()
		return nil
	}))
	mustNoErr(t, srv.OnUIRPC(func(_ context.Context, req pluginapi.UIRPCRequest, _ *Host) (pluginapi.UIRPCResponse, error) {
		mu.Lock()
		slot, ok := activeSlots[req.SurfaceID]
		mu.Unlock()
		if !ok {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "surface not mounted")
		}
		raw, _ := json.Marshal(map[string]string{"slot": slot})
		return pluginapi.UIRPCResponse{Result: raw}, nil
	}))

	h := startServer(t, srv)
	h.handshake("fixture.uiseq.fifo", "1.0.0", 4)

	// 1. 先挂载 A(1)，然后无人工同步屏障连续发出 notify unmount(1) 紧接 request mount(2)。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:2", Op: pluginapi.OpUIMount, TimeoutMs: 1000,
		Body: json.RawMessage(`{"surfaceId":"surf-race","slotId":"slot-A","kind":"panel","mountSeq":1}`),
	})
	if r := h.read(); !*r.OK {
		t.Fatalf("mount A(1) failed: %+v", r)
	}

	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindNotify, Op: pluginapi.OpUIUnmount,
		Body: json.RawMessage(`{"surfaceId":"surf-race","reason":"replaced","mountSeq":1}`),
	})
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:3", Op: pluginapi.OpUIMount, TimeoutMs: 2000,
		Body: json.RawMessage(`{"surfaceId":"surf-race","slotId":"slot-B","kind":"panel","mountSeq":2}`),
	})

	waitChan(t, unmount1Started, "slow unmount(1) start")

	// 慢 unmount(1) 阻塞期间：跨 surfaceId 挂载与控制通道 ping 均不得被阻塞，且 mount(2) 不得抢跑。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:4", Op: pluginapi.OpUIMount, TimeoutMs: 1000,
		Body: json.RawMessage(`{"surfaceId":"surf-other","slotId":"slot-other","kind":"panel","mountSeq":1}`),
	})
	if r := h.read(); !*r.OK || r.ID != "h:4" {
		t.Fatalf("other surface mount must run in parallel while surf-race is blocked, got %+v", r)
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:5", Op: pluginapi.OpPing, TimeoutMs: 1000,
		Body: json.RawMessage(`{}`),
	})
	if r := h.read(); !*r.OK || r.ID != "h:5" {
		t.Fatalf("ping must not be blocked by slow unmount(1), got %+v", r)
	}
	if mount2Started.Load() {
		t.Fatal("mount(2) must wait for slow unmount(1) on the same surfaceId")
	}

	close(releaseUnmount1)
	if r := h.read(); !*r.OK || r.ID != "h:3" {
		t.Fatalf("mount B(2) failed after unmount(1) finished: %+v", r)
	}

	mu.Lock()
	gotTrace := append([]string(nil), trace...)
	mu.Unlock()
	wantTrace := []string{"mount:1:start", "mount:1:end", "unmount:1:start", "unmount:1:end", "mount:2:start", "mount:2:end"}
	if !slices.Equal(gotTrace, wantTrace) {
		t.Fatalf("expected strict FIFO trace %v, got %v", wantTrace, gotTrace)
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:6", Op: pluginapi.OpUIRPC, TimeoutMs: 1000,
		Body: json.RawMessage(`{"surfaceId":"surf-race","method":"ping"}`),
	})
	if r := h.read(); !*r.OK || !strings.Contains(string(r.Body), `"slot-B"`) {
		t.Fatalf("ui.rpc must hit active slot-B after serialized replacement, got %+v", r)
	}

	// 2. 排队期间被取消的请求跳过 handler 立即返回 cancelled，且不破坏前驱与后继之间的互斥。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindNotify, Op: pluginapi.OpUIUnmount,
		Body: json.RawMessage(`{"surfaceId":"surf-cancel","reason":"replaced","mountSeq":1}`),
	})
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:7", Op: pluginapi.OpUIMount, TimeoutMs: 2000,
		Body: json.RawMessage(`{"surfaceId":"surf-cancel","slotId":"slot-cancelled","kind":"panel","mountSeq":2}`),
	})
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:8", Op: pluginapi.OpUIMount, TimeoutMs: 2000,
		Body: json.RawMessage(`{"surfaceId":"surf-cancel","slotId":"slot-after","kind":"panel","mountSeq":3}`),
	})
	waitChan(t, unmountCStarted, "slow surf-cancel unmount start")

	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindNotify, Op: pluginapi.OpCancel,
		Body: json.RawMessage(`{"requestId":"h:7"}`),
	})
	if r := h.read(); *r.OK || r.ID != "h:7" || r.Error == nil || r.Error.Code != pluginapi.CodeCancelled {
		t.Fatalf("queued mount h:7 must return cancelled immediately, got %+v", r)
	}
	if cancel2Started.Load() {
		t.Fatal("cancelled queued mount h:7 must never invoke onUIMount")
	}
	if cancel3Started.Load() {
		t.Fatal("queued mount h:8 must still wait until predecessor unmount(1) finishes")
	}

	close(releaseUnmountC)
	if r := h.read(); !*r.OK || r.ID != "h:8" {
		t.Fatalf("mount h:8 failed after predecessor completed: %+v", r)
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:9", Op: pluginapi.OpUIRPC, TimeoutMs: 1000,
		Body: json.RawMessage(`{"surfaceId":"surf-cancel","method":"ping"}`),
	})
	if r := h.read(); !*r.OK || !strings.Contains(string(r.Body), `"slot-after"`) {
		t.Fatalf("ui.rpc must hit slot-after, got %+v", r)
	}
}
