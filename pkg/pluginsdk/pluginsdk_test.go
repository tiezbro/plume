// pluginsdk_test.go 覆盖 v2 握手、全部业务处理器注册与出站能力客户端（含取消与 tombstone）。
package pluginsdk

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

const (
	testManifestSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testNonce       = "0123456789abcdef0123456789abcdef"
)

var (
	testEmptySchema    = json.RawMessage(`{"type":"object","additionalProperties":false}`)
	testEchoTextSchema = json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"},"tags":{"type":"array","items":{"type":"string"}}},"required":["text"],"additionalProperties":false}`)
)

type pipeHarness struct {
	t      *testing.T
	hostW  *io.PipeWriter
	hostR  *bufio.Reader
	done   chan struct{}
	errMu  sync.Mutex
	err    error
	cancel context.CancelFunc
}

func startServer(t *testing.T, srv *Server) *pipeHarness {
	t.Helper()
	h2pR, h2pW := io.Pipe()
	p2hR, p2hW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	h := &pipeHarness{
		t:      t,
		hostW:  h2pW,
		hostR:  bufio.NewReader(p2hR),
		done:   done,
		cancel: cancel,
	}
	go func() {
		defer close(done)
		err := srv.RunStream(ctx, h2pR, p2hW)
		h.errMu.Lock()
		h.err = err
		h.errMu.Unlock()
		_ = p2hW.Close()
	}()
	t.Cleanup(func() {
		cancel()
		_ = h2pW.Close()
		_ = p2hR.Close()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Errorf("server did not stop in cleanup")
		}
	})
	return h
}

func (h *pipeHarness) serveErr() error {
	h.errMu.Lock()
	defer h.errMu.Unlock()
	return h.err
}

func (h *pipeHarness) send(env pluginapi.Envelope) {
	h.t.Helper()
	if err := pluginapi.WriteFrame(h.hostW, env); err != nil {
		h.t.Fatalf("WriteFrame failed: %v", err)
	}
}

func (h *pipeHarness) read() pluginapi.Envelope {
	h.t.Helper()
	env, err := pluginapi.ReadFrame(h.hostR)
	if err != nil {
		h.t.Fatalf("ReadFrame failed: %v", err)
	}
	return env
}

func (h *pipeHarness) handshake(id, version string, reqConc int) pluginapi.HelloResponse {
	h.t.Helper()
	body, _ := json.Marshal(pluginapi.HelloRequest{
		PluginID:       id,
		PluginVersion:  version,
		ManifestSHA256: testManifestSHA,
		API:            pluginapi.V2_0Range,
		Nonce:          testNonce,
		Concurrency:    reqConc,
	})
	h.send(pluginapi.Envelope{
		V: pluginapi.ProtocolVersion, Kind: pluginapi.KindRequest, ID: "h:1", Op: pluginapi.OpHello, TimeoutMs: 3000, Body: body,
	})
	resp := h.read()
	if resp.Kind != pluginapi.KindResponse || resp.ID != "h:1" || resp.OK == nil || !*resp.OK {
		h.t.Fatalf("hello failed: %+v err=%+v", resp, resp.Error)
	}
	hr, err := pluginapi.DecodeHelloResponse(resp.Body)
	if err != nil {
		h.t.Fatalf("DecodeHelloResponse failed: %v", err)
	}
	return hr
}

func TestServerAllV2HandlersAndShutdown(t *testing.T) {
	srv := NewV2(pluginapi.Identity{ID: "fixture.all", Version: "2.0.0"})

	hookGot := make(chan pluginapi.HookEvent, 1)
	sessGot := make(chan pluginapi.SessionEventBody, 1)
	syncGot := make(chan pluginapi.StateSyncBody, 1)
	unmountGot := make(chan pluginapi.UIUnmountBody, 1)

	mustNoErr(t, srv.Tool("echo", testEchoTextSchema, func(ctx context.Context, run ToolRun) (pluginapi.ToolResult, error) {
		if err := run.ProgressMessage(ctx, "working"); err != nil {
			return pluginapi.ToolResult{}, err
		}
		return pluginapi.ToolResult{Content: "echoed", Output: run.Call.Input}, nil
	}))
	mustNoErr(t, srv.Tool("boom", testEmptySchema, func(_ context.Context, _ ToolRun) (pluginapi.ToolResult, error) {
		panic("secret stack value")
	}))
	mustNoErr(t, srv.OnHook(string(pluginapi.EventSessionOpened), func(_ context.Context, ev pluginapi.HookEvent) error {
		hookGot <- ev
		return nil
	}))
	mustNoErr(t, srv.OnIntercept(pluginapi.InterceptPromptSubmit, pluginapi.PhaseBefore, func(_ context.Context, req pluginapi.HookInterceptRequest, _ *Host) (pluginapi.HookInterceptResponse, error) {
		return pluginapi.HookInterceptResponse{Action: "allow", Patch: req.Payload}, nil
	}))
	mustNoErr(t, srv.OnCommand("review", func(_ context.Context, req pluginapi.CommandExecRequest, _ *Host) (pluginapi.CommandExecResponse, error) {
		return pluginapi.CommandExecResponse{Handled: true, Output: "cmd:" + req.Args}, nil
	}))
	mustNoErr(t, srv.OnCommandList(func(_ context.Context, _ *Host) ([]pluginapi.CommandDecl, error) {
		return []pluginapi.CommandDecl{{Name: "review", Prefix: "/", Description: "Run review"}}, nil
	}))
	mustNoErr(t, srv.OnMention(func(_ context.Context, req pluginapi.MentionQueryRequest, _ *Host) (pluginapi.MentionQueryResponse, error) {
		return pluginapi.MentionQueryResponse{Items: []pluginapi.MentionCandidate{{ID: "1", Label: req.Query}}}, nil
	}))
	mustNoErr(t, srv.OnProvider(ProviderHandlers{
		List: func(_ context.Context, _ *Host) ([]pluginapi.ProviderInfo, error) {
			return []pluginapi.ProviderInfo{{ID: "p1", Name: "P1"}}, nil
		},
		Save:   func(_ context.Context, _ pluginapi.ProviderSaveRequest, _ *Host) error { return nil },
		Remove: func(_ context.Context, _ pluginapi.ProviderRemoveRequest, _ *Host) error { return nil },
		Failed: func(_ context.Context, _ pluginapi.ProviderFailedRequest, _ *Host) error { return nil },
		Token: func(_ context.Context, req pluginapi.ProviderTokenRequest, _ *Host) (pluginapi.ProviderTokenResponse, error) {
			return pluginapi.ProviderTokenResponse{Token: "tok:" + req.ProviderID, ExpiresAt: 1700000000}, nil
		},
	}))
	mustNoErr(t, srv.OnResource("note", ResourceHandlers{
		List: func(_ context.Context, _ pluginapi.ResourceListRequest, _ *Host) ([]pluginapi.ResourceEntry, error) {
			return []pluginapi.ResourceEntry{{URI: "note://a", Name: "A"}}, nil
		},
		Read: func(_ context.Context, req pluginapi.ResourceReadRequest, _ *Host) (pluginapi.ResourceReadResponse, error) {
			return pluginapi.ResourceReadResponse{URI: req.URI, MimeType: "text/plain", Text: "hello-note"}, nil
		},
	}))
	mustNoErr(t, srv.OnService("idx.search", func(_ context.Context, req pluginapi.ServiceCallRequest, _ *Host) (pluginapi.ServiceCallResponse, error) {
		return pluginapi.ServiceCallResponse{Data: json.RawMessage(`{"method":"` + req.Method + `"}`)}, nil
	}))
	mustNoErr(t, srv.OnSessionEvent(func(_ context.Context, ev pluginapi.SessionEventBody) error {
		sessGot <- ev
		return nil
	}))
	mustNoErr(t, srv.OnStateSync(func(_ context.Context, body pluginapi.StateSyncBody) error {
		syncGot <- body
		return nil
	}))
	mustNoErr(t, srv.OnUIMount(func(_ context.Context, _ pluginapi.UIMountRequest, _ *Host) error { return nil }))
	mustNoErr(t, srv.OnUIUnmount(func(_ context.Context, body pluginapi.UIUnmountBody, _ *Host) error {
		unmountGot <- body
		return nil
	}))
	mustNoErr(t, srv.OnUIRPC(func(_ context.Context, req pluginapi.UIRPCRequest, _ *Host) (pluginapi.UIRPCResponse, error) {
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"ok":true,"m":"` + req.Method + `"}`)}, nil
	}))
	mustNoErr(t, srv.OnUIAction(func(ctx context.Context, req pluginapi.UIActionRequest, host *Host) error {
		return host.PublishDocument(ctx, 2, uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotComposerChip,
			ID:            req.SurfaceID,
			Title:         "Updated",
			Nodes:         []uischema.Node{{Kind: uischema.NodeBadge, Text: "ok", Tone: uischema.ToneSuccess}},
		})
	}))

	h := startServer(t, srv)
	hr := h.handshake("fixture.all", "2.0.0", 0)
	if hr.Selected != (pluginapi.Version{Major: 2, Minor: 0}) || hr.Concurrency != pluginapi.DefaultToolConcurrency || hr.Nonce != testNonce {
		t.Fatalf("unexpected v2 hello response: %+v", hr)
	}

	// 1. tool.call + tool.progress 通知。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:2", Op: pluginapi.OpToolCall, TimeoutMs: 5000,
		Body: json.RawMessage(`{"callId":"call_1","tool":"echo","sessionId":"s1","input":{"text":"Plume","tags":["v2"]}}`),
	})
	prog := h.read()
	if prog.Kind != pluginapi.KindNotify || prog.Op != pluginapi.OpToolProgress {
		t.Fatalf("expected tool.progress notify, got %+v", prog)
	}
	tp, err := pluginapi.DecodeToolProgress(prog.Body)
	if err != nil || tp.CallID != "call_1" || tp.Message != "working" {
		t.Fatalf("unexpected tool.progress: %+v err=%v", tp, err)
	}
	echoResp := h.read()
	if echoResp.ID != "h:2" || !*echoResp.OK {
		t.Fatalf("unexpected echo resp: %+v err=%+v", echoResp, echoResp.Error)
	}

	// 2. panic 脱敏。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:3", Op: pluginapi.OpToolCall, TimeoutMs: 5000,
		Body: json.RawMessage(`{"callId":"call_2","tool":"boom","input":{}}`),
	})
	boomResp := h.read()
	if *boomResp.OK || boomResp.Error.Code != pluginapi.CodeHandlerError || boomResp.Error.Message != "handler panicked" {
		t.Fatalf("expected sanitized panic error, got %+v err=%+v", boomResp, boomResp.Error)
	}

	// 3. hook.intercept / command.list / command.exec / mention.query。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:4", Op: pluginapi.OpHookIntercept, TimeoutMs: 1000,
		Body: json.RawMessage(`{"hook":"prompt.submit","phase":"before","sessionId":"s1","payload":{"text":"hi"}}`),
	})
	if r := h.read(); r.ID != "h:4" || !*r.OK {
		t.Fatalf("hook.intercept failed: %+v err=%+v", r, r.Error)
	}
	h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindRequest, ID: "h:5", Op: pluginapi.OpCommandList, TimeoutMs: 1000, Body: json.RawMessage(`{}`)})
	if r := h.read(); r.ID != "h:5" || !*r.OK || !strings.Contains(string(r.Body), `"review"`) {
		t.Fatalf("command.list failed: %+v", r)
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:6", Op: pluginapi.OpCommandExec, TimeoutMs: 2000,
		Body: json.RawMessage(`{"command":"review","prefix":"/","args":"PR#9"}`),
	})
	if r := h.read(); r.ID != "h:6" || !*r.OK || !strings.Contains(string(r.Body), `"cmd:PR#9"`) {
		t.Fatalf("command.exec failed: %+v", r)
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:7", Op: pluginapi.OpMentionQuery, TimeoutMs: 500,
		Body: json.RawMessage(`{"query":"src"}`),
	})
	if r := h.read(); r.ID != "h:7" || !*r.OK || !strings.Contains(string(r.Body), `"src"`) {
		t.Fatalf("mention.query failed: %+v", r)
	}

	// 4. provider.* / resource.* / service.call。
	h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindRequest, ID: "h:8", Op: pluginapi.OpProviderList, TimeoutMs: 1000, Body: json.RawMessage(`{}`)})
	if r := h.read(); r.ID != "h:8" || !*r.OK || !strings.Contains(string(r.Body), `"p1"`) {
		t.Fatalf("provider.list failed: %+v", r)
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:9", Op: pluginapi.OpProviderSave, TimeoutMs: 1000,
		Body: json.RawMessage(`{"provider":{"id":"p2","name":"P2"}}`),
	})
	if r := h.read(); r.ID != "h:9" || !*r.OK {
		t.Fatalf("provider.save failed: %+v", r)
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:10", Op: pluginapi.OpProviderRemove, TimeoutMs: 1000,
		Body: json.RawMessage(`{"providerId":"p2"}`),
	})
	if r := h.read(); r.ID != "h:10" || !*r.OK {
		t.Fatalf("provider.remove failed: %+v", r)
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:11", Op: pluginapi.OpProviderFailed, TimeoutMs: 1000,
		Body: json.RawMessage(`{"providerId":"p1","message":"quota"}`),
	})
	if r := h.read(); r.ID != "h:11" || !*r.OK {
		t.Fatalf("provider.failed failed: %+v", r)
	}
	h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindRequest, ID: "h:12", Op: pluginapi.OpResourceList, TimeoutMs: 1000, Body: json.RawMessage(`{}`)})
	if r := h.read(); r.ID != "h:12" || !*r.OK || !strings.Contains(string(r.Body), `"note://a"`) {
		t.Fatalf("resource.list failed: %+v", r)
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:13", Op: pluginapi.OpResourceRead, TimeoutMs: 1000,
		Body: json.RawMessage(`{"uri":"note://a"}`),
	})
	if r := h.read(); r.ID != "h:13" || !*r.OK || !strings.Contains(string(r.Body), `"hello-note"`) {
		t.Fatalf("resource.read failed: %+v", r)
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:14", Op: pluginapi.OpServiceCall, TimeoutMs: 1000,
		Body: json.RawMessage(`{"service":"idx.search","method":"query","payload":{}}`),
	})
	if r := h.read(); r.ID != "h:14" || !*r.OK || !strings.Contains(string(r.Body), `"query"`) {
		t.Fatalf("service.call failed: %+v", r)
	}

	// 5. UI mount / rpc / action + publish / unmount 及三类异步通知。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:15", Op: pluginapi.OpUIMount, TimeoutMs: 1000,
		Body: json.RawMessage(`{"surfaceId":"surf1","slotId":"chip1","kind":"composer_chip"}`),
	})
	if r := h.read(); r.ID != "h:15" || !*r.OK {
		t.Fatalf("ui.mount failed: %+v", r)
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:16", Op: pluginapi.OpUIRPC, TimeoutMs: 1000,
		Body: json.RawMessage(`{"surfaceId":"surf1","method":"refresh","args":{}}`),
	})
	if r := h.read(); r.ID != "h:16" || !*r.OK || !strings.Contains(string(r.Body), `"refresh"`) {
		t.Fatalf("ui.rpc failed: %+v", r)
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:17", Op: pluginapi.OpUIAction, TimeoutMs: 2000,
		Body: json.RawMessage(`{"surfaceId":"surf1","slotId":"composer_chip","actionId":"ack"}`),
	})
	pub := h.read()
	if pub.Kind != pluginapi.KindNotify || pub.Op != pluginapi.OpUIPublish {
		t.Fatalf("expected ui.publish notify, got %+v", pub)
	}
	pubBody, err := pluginapi.DecodeUIPublishBody(pub.Body)
	if err != nil || pubBody.SurfaceID != "surf1" || pubBody.Revision != 2 {
		t.Fatalf("unexpected ui.publish body: %+v err=%v", pubBody, err)
	}
	if r := h.read(); r.ID != "h:17" || !*r.OK {
		t.Fatalf("ui.action failed: %+v", r)
	}

	h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindNotify, Op: pluginapi.OpHookEvent, Body: json.RawMessage(`{"name":"session.opened","eventId":"e1","sessionId":"s1"}`)})
	h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindNotify, Op: pluginapi.OpSessionEvent, Body: json.RawMessage(`{"event":"draft","sessionId":"s1","draft":"abc"}`)})
	h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindNotify, Op: pluginapi.OpStateSync, Body: json.RawMessage(`{"scope":"settings","revision":1,"data":{"k":"v"}}`)})
	h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindNotify, Op: pluginapi.OpUIUnmount, Body: json.RawMessage(`{"surfaceId":"surf1","reason":"closed"}`)})

	waitChan(t, hookGot, "hook.event")
	waitChan(t, sessGot, "session.event")
	waitChan(t, syncGot, "state.sync")
	waitChan(t, unmountGot, "ui.unmount")

	// 5.5 provider.token 动态按需取令牌。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:18", Op: pluginapi.OpProviderToken, TimeoutMs: 1000,
		Body: json.RawMessage(`{"providerId":"p1","model":"gpt-5.4"}`),
	})
	if r := h.read(); r.ID != "h:18" || !*r.OK || !strings.Contains(string(r.Body), `"tok:p1"`) {
		t.Fatalf("provider.token failed: %+v", r)
	}

	// 6. shutdown 优雅退出。
	h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindRequest, ID: "h:19", Op: pluginapi.OpShutdown, TimeoutMs: 1000, Body: json.RawMessage(`{}`)})
	shut := h.read()
	if shut.ID != "h:19" || !*shut.OK {
		t.Fatalf("shutdown resp unexpected: %+v", shut)
	}
	select {
	case <-h.done:
		if err := h.serveErr(); err != nil {
			t.Fatalf("expected nil Serve error after shutdown, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not exit after shutdown")
	}
}

func TestServerCapabilityCancelTombstoneAndMonotoneIDs(t *testing.T) {
	srv := New(pluginapi.Identity{ID: "fixture.cap", Version: "1.0.0", API: pluginapi.V2_0Range})
	mustNoErr(t, srv.Tool("req_cap", testEmptySchema, func(ctx context.Context, run ToolRun) (pluginapi.ToolResult, error) {
		cctx, cancel := context.WithTimeout(ctx, 40*time.Millisecond)
		defer cancel()
		_, err := run.Workspace().Read(cctx, "README.md")
		var perr *pluginapi.Error
		if !errors.As(err, &perr) || perr.Code != pluginapi.CodeDeadlineExceeded {
			return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "unexpected cap error")
		}
		return pluginapi.ToolResult{Output: json.RawMessage(`{"timed_out":true}`)}, nil
	}))

	const nReqs = 12
	mustNoErr(t, srv.Tool("burst_caps", testEmptySchema, func(ctx context.Context, run ToolRun) (pluginapi.ToolResult, error) {
		var wg sync.WaitGroup
		for i := 0; i < nReqs; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _ = run.Host.Capability(ctx, pluginapi.CapWorkspaceRead, "read", "", "", json.RawMessage(`{"path":"a"}`))
			}()
		}
		wg.Wait()
		return pluginapi.ToolResult{Output: json.RawMessage(`{}`)}, nil
	}))

	h := startServer(t, srv)
	h.handshake("fixture.cap", "1.0.0", 4)

	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:2", Op: pluginapi.OpToolCall, TimeoutMs: 5000,
		Body: json.RawMessage(`{"callId":"call_cap","tool":"req_cap","sessionId":"s1","input":{}}`),
	})
	capReq := h.read()
	if capReq.Kind != pluginapi.KindRequest || capReq.ID != "p:1" || capReq.Op != pluginapi.OpCapabilityRequest {
		t.Fatalf("expected p:1 capability.request, got %+v", capReq)
	}
	decoded, err := pluginapi.DecodeCapabilityRequest(capReq.Body)
	if err != nil || decoded.CallID != "call_cap" || decoded.SessionID != "s1" || decoded.Capability != pluginapi.CapWorkspaceRead {
		t.Fatalf("unexpected decoded cap req: %+v err=%v", decoded, err)
	}

	var gotCancel, gotToolResp bool
	for !(gotCancel && gotToolResp) {
		f := h.read()
		if f.Kind == pluginapi.KindNotify && f.Op == pluginapi.OpCancel {
			cb, _ := pluginapi.DecodeCancelBody(f.Body)
			if cb.RequestID == "p:1" {
				gotCancel = true
			}
		} else if f.Kind == pluginapi.KindResponse && f.ID == "h:2" && *f.OK {
			gotToolResp = true
		}
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindResponse, ID: "p:1", OK: pluginapi.BoolPtr(false),
		Error: pluginapi.NewError(pluginapi.CodePermissionDenied, "late"),
	})

	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:3", Op: pluginapi.OpToolCall, TimeoutMs: 5000,
		Body: json.RawMessage(`{"callId":"call_burst","tool":"burst_caps","input":{}}`),
	})
	var lastSeq uint64 = 1
	for seen := 0; seen < nReqs; seen++ {
		f := h.read()
		if f.Kind != pluginapi.KindRequest {
			t.Fatalf("expected p: request, got %+v", f)
		}
		prefix, seq, ok := pluginapi.ParseRequestID(f.ID)
		if !ok || prefix != 'p' || seq <= lastSeq {
			t.Fatalf("outbound plugin request IDs not strictly monotone: prev=%d got=%q", lastSeq, f.ID)
		}
		lastSeq = seq
		h.send(pluginapi.Envelope{
			V: 2, Kind: pluginapi.KindResponse, ID: f.ID, OK: pluginapi.BoolPtr(false),
			Error: pluginapi.NewError(pluginapi.CodePermissionDenied, "denied"),
		})
	}
	final := h.read()
	if final.ID != "h:3" || !*final.OK {
		t.Fatalf("expected ok response for h:3, got %+v", final)
	}
}

func TestAskHuman30mTimeoutAndUnifiedCapabilityContracts(t *testing.T) {
	srv := NewV2(pluginapi.Identity{ID: "fixture.wire", Version: "2.0.0"})
	mustNoErr(t, srv.Tool("check_wire", testEmptySchema, func(ctx context.Context, run ToolRun) (pluginapi.ToolResult, error) {
		// 使用无 deadline 的 Background context 验证默认预算：human.request 30m，其余能力保持 10s。
		ans, err := run.AskHuman(context.Background(), AskHumanRequest{Question: "confirm?"})
		if err != nil || !ans.Answered || ans.Answer != "yes" {
			return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "askHuman mismatch")
		}
		if _, err := run.Workspace().Read(context.Background(), "a.txt"); err != nil {
			return pluginapi.ToolResult{}, err
		}
		imgRes, err := run.Model().GenerateImage(ctx, ImageGenRequest{
			Prompt: "a cat", Size: "1024x1024", Quality: "high", Count: 1, SessionID: "s1",
		})
		if err != nil || len(imgRes.Images) != 1 || imgRes.Images[0].Ref != "media://s1/out.png" || imgRes.Images[0].Mime != "image/png" || imgRes.Images[0].Width != 1024 {
			return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "model.image mismatch")
		}
		usageRes, err := run.Model().ScanUsage(ctx, UsageScanRequest{
			SinceUnix: 100, UntilUnix: 200, Since: "2026-01-01T00:00:00Z", Until: "2026-01-02T00:00:00Z",
			SessionID: "s1", Limit: 50, Cursor: "v1:1767225600000:1",
		})
		if err != nil || usageRes.InputTokens != 120 || usageRes.CacheReadTokens != 30 || usageRes.CacheWriteTokens != 10 ||
			usageRes.TotalCost != 0.42 || usageRes.Requests != 2 || usageRes.Entries != 2 ||
			len(usageRes.Records) != 1 || usageRes.Records[0].ID != 2 || usageRes.Records[0].Priced ||
			usageRes.Records[0].CreatedAtMS != 1767225600456 || usageRes.NextCursor != "v1:1767225600456:2" {
			return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "usage.scan mismatch")
		}
		gitRes, err := run.Workspace().Git(ctx, GitRequest{
			Op: "log", CWD: "/repo", Path: "main.go", Staged: false, Limit: 5, Args: []string{"--oneline"},
		})
		if err != nil || gitRes.Branch != "main" || !gitRes.Dirty || len(gitRes.Entries) != 1 {
			return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "workspace.git mismatch")
		}
		sendRes, err := run.Sessions().Send(ctx, SessionSendRequest{SessionID: "s1", Text: "draft text", Draft: true})
		if err != nil || !sendRes.OK || !sendRes.Drafted {
			return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "sessions.write mismatch")
		}
		return pluginapi.ToolResult{Content: "all-wire-ok"}, nil
	}))

	h := startServer(t, srv)
	h.handshake("fixture.wire", "2.0.0", 4)
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:2", Op: pluginapi.OpToolCall, TimeoutMs: pluginapi.MaxTimeoutMs,
		Body: json.RawMessage(`{"callId":"c1","tool":"check_wire","sessionId":"s1","input":{}}`),
	})

	// 1. human.request 默认 30m 超时。
	askEnv := h.read()
	if askEnv.Op != pluginapi.OpCapabilityRequest || askEnv.TimeoutMs != pluginapi.MaxTimeoutMs {
		t.Fatalf("expected human.request timeoutMs=%d, got %+v", pluginapi.MaxTimeoutMs, askEnv)
	}
	h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindResponse, ID: askEnv.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{"data":{"answered":true,"answer":"yes"}}`)})

	// 2. 其他能力默认超时仍保持 10s。
	readEnv := h.read()
	if readEnv.Op != pluginapi.OpCapabilityRequest || readEnv.TimeoutMs != defaultCapabilityBudget {
		t.Fatalf("expected workspace.read default timeoutMs=%d, got %+v", defaultCapabilityBudget, readEnv)
	}
	h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindResponse, ID: readEnv.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{"data":{"path":"a.txt","content":"ok","stamp":{"mtimeUnixNano":1,"size":2,"sha256":"` + testManifestSHA + `"}}}`)})

	// 3. model.image 线协议核对。
	imgEnv := h.read()
	imgCap, err := pluginapi.DecodeCapabilityRequest(imgEnv.Body)
	if err != nil || imgCap.Capability != pluginapi.CapModelImage || !strings.Contains(string(imgCap.Payload), `"quality":"high"`) || !strings.Contains(string(imgCap.Payload), `"count":1`) {
		t.Fatalf("unexpected model.image request: %+v err=%v", imgCap, err)
	}
	h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindResponse, ID: imgEnv.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{"data":{"images":[{"ref":"media://s1/out.png","mime":"image/png","width":1024,"height":1024,"caption":"a cat"}]}}`)})

	// 4. usage.scan 线协议核对（保留数字 entries/requests 兼容并核验 limit/cursor/records/nextCursor）。
	usageEnv := h.read()
	usageCap, err := pluginapi.DecodeCapabilityRequest(usageEnv.Body)
	if err != nil || usageCap.Capability != pluginapi.CapUsageScan ||
		!strings.Contains(string(usageCap.Payload), `"since":"2026-01-01T00:00:00Z"`) ||
		!strings.Contains(string(usageCap.Payload), `"sinceUnix":100`) ||
		!strings.Contains(string(usageCap.Payload), `"limit":50`) ||
		!strings.Contains(string(usageCap.Payload), `"cursor":"v1:1767225600000:1"`) {
		t.Fatalf("unexpected usage.scan request: %+v err=%v", usageCap, err)
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindResponse, ID: usageEnv.ID, OK: pluginapi.BoolPtr(true),
		Body: json.RawMessage(`{"data":{"inputTokens":120,"outputTokens":40,"cacheReadTokens":30,"cacheWriteTokens":10,"requests":2,"entries":2,"totalCost":0.42,"records":[{"id":2,"sessionId":"s1","createdAtMs":1767225600456,"provider":"openai","model":"gpt-5","inputTokens":120,"outputTokens":40,"cacheReadTokens":30,"cacheWriteTokens":10,"costUsd":0.42,"priced":false}],"nextCursor":"v1:1767225600456:2","breakdown":{"byModel":{"m":1}}}}`),
	})

	// 5. workspace.git 线协议核对。
	gitEnv := h.read()
	gitCap, err := pluginapi.DecodeCapabilityRequest(gitEnv.Body)
	if err != nil || gitCap.Capability != pluginapi.CapWorkspaceGit || !strings.Contains(string(gitCap.Payload), `"cwd":"/repo"`) || !strings.Contains(string(gitCap.Payload), `"limit":5`) {
		t.Fatalf("unexpected workspace.git request: %+v err=%v", gitCap, err)
	}
	h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindResponse, ID: gitEnv.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{"data":{"output":"abc init","branch":"main","dirty":true,"entries":[{"hash":"abc"}]}}`)})

	// 6. sessions.write 线协议核对。
	sendEnv := h.read()
	sendCap, err := pluginapi.DecodeCapabilityRequest(sendEnv.Body)
	if err != nil || sendCap.Capability != pluginapi.CapSessionsWrite || !strings.Contains(string(sendCap.Payload), `"draft":true`) {
		t.Fatalf("unexpected sessions.write request: %+v err=%v", sendCap, err)
	}
	h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindResponse, ID: sendEnv.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{"data":{"ok":true,"drafted":true}}`)})

	done := h.read()
	if done.ID != "h:2" || done.OK == nil || !*done.OK || !strings.Contains(string(done.Body), `"all-wire-ok"`) {
		t.Fatalf("expected all-wire-ok, got %+v err=%+v", done, done.Error)
	}
}

func TestLocaleInitialAndDynamicSync(t *testing.T) {
	t.Setenv(pluginapi.EnvPluginLocale, "en-US")
	srv := NewV2(pluginapi.Identity{ID: "fixture.locale", Version: "2.0.0"})
	if got := srv.Locale(); got != pluginapi.LocaleEn {
		t.Fatalf("expected initial PLUME_LOCALE=en-US -> %q, got %q", pluginapi.LocaleEn, got)
	}

	changedCh := make(chan string, 2)
	mustNoErr(t, srv.OnLocaleChanged(func(_ context.Context, loc string, host *Host) error {
		if host.Locale() != loc {
			t.Errorf("host.Locale()=%q mismatch callback loc=%q", host.Locale(), loc)
		}
		changedCh <- loc
		return nil
	}))

	h := startServer(t, srv)
	h.handshake("fixture.locale", "2.0.0", 2)

	// 切换到简体中文触发回调；再次切换回英文同样触发回调。
	h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindNotify, Op: pluginapi.OpStateSync, Body: json.RawMessage(`{"scope":"locale","data":{"locale":"zh-CN"}}`)})
	if got := waitChan(t, changedCh, "locale change to zh-Hans"); got != pluginapi.LocaleZhHans {
		t.Fatalf("expected %q, got %q", pluginapi.LocaleZhHans, got)
	}
	if srv.Locale() != pluginapi.LocaleZhHans {
		t.Fatalf("expected srv.Locale()=%q, got %q", pluginapi.LocaleZhHans, srv.Locale())
	}
	h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindNotify, Op: pluginapi.OpStateSync, Body: json.RawMessage(`{"scope":"locale","data":{"locale":"en"}}`)})
	if got := waitChan(t, changedCh, "locale change to en"); got != pluginapi.LocaleEn {
		t.Fatalf("expected %q, got %q", pluginapi.LocaleEn, got)
	}
}

func TestUsageSpendRecordJSONRoundTripAll34Columns(t *testing.T) {
	i64 := func(v int64) *int64 { return &v }
	i32 := func(v int) *int { return &v }
	f64 := func(v float64) *float64 { return &v }
	str := func(v string) *string { return &v }

	want := UsageSpendRecord{
		ID:               42,
		SessionID:        "sess-full",
		CreatedAtMS:      1767225600789,
		Provider:         "anthropic",
		Model:            "claude-sonnet-4",
		InputTokens:      1200,
		OutputTokens:     450,
		CacheReadTokens:  800,
		CacheWriteTokens: 150,
		CostUSD:          0.0321,
		Priced:           false,
		AttemptOutput:    480,
		StreamMS:         i64(2350),
		FirstTokenMS:     i64(0),
		DurationMS:       i64(3400),
		ThinkingMS:       i64(900),
		Prompt:           i32(2150),
		Parts: &UsageSpendParts{
			System:         f64(110.5),
			Instructions:   f64(220.25),
			Skills:         f64(33.0),
			ToolDefs:       f64(440.5),
			User:           f64(55.0),
			Injected:       f64(66.5),
			Assistant:      f64(77.25),
			ToolResults:    f64(88.5),
			OutputThinking: f64(99.0),
			OutputReply:    f64(0.0),
		},
		Turns:      i32(3),
		Tools:      i32(5),
		ToolErrors: i32(1),
		ToolMS:     i64(620),
		MissTokens: i32(2048),
		MissCost:   f64(0.0045),
		MissCause:  str("compaction"),
	}

	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshal UsageSpendRecord: %v", err)
	}
	if !strings.Contains(string(raw), `"priced":false`) || !strings.Contains(string(raw), `"firstTokenMs":0`) || !strings.Contains(string(raw), `"outputReply":0`) {
		t.Fatalf("expected explicit false/zero pointer fields in JSON: %s", raw)
	}
	var got UsageSpendRecord
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal UsageSpendRecord: %v", err)
	}
	if got.ID != want.ID || got.SessionID != want.SessionID || got.CreatedAtMS != want.CreatedAtMS ||
		got.Provider != want.Provider || got.Model != want.Model ||
		got.InputTokens != want.InputTokens || got.OutputTokens != want.OutputTokens ||
		got.CacheReadTokens != want.CacheReadTokens || got.CacheWriteTokens != want.CacheWriteTokens ||
		got.CostUSD != want.CostUSD || got.Priced != want.Priced || got.AttemptOutput != want.AttemptOutput {
		t.Fatalf("scalar fields mismatch: got=%+v want=%+v", got, want)
	}
	if got.StreamMS == nil || *got.StreamMS != 2350 || got.FirstTokenMS == nil || *got.FirstTokenMS != 0 ||
		got.DurationMS == nil || *got.DurationMS != 3400 || got.ThinkingMS == nil || *got.ThinkingMS != 900 ||
		got.Prompt == nil || *got.Prompt != 2150 || got.Turns == nil || *got.Turns != 3 ||
		got.Tools == nil || *got.Tools != 5 || got.ToolErrors == nil || *got.ToolErrors != 1 ||
		got.ToolMS == nil || *got.ToolMS != 620 || got.MissTokens == nil || *got.MissTokens != 2048 ||
		got.MissCost == nil || *got.MissCost != 0.0045 || got.MissCause == nil || *got.MissCause != "compaction" {
		t.Fatalf("nullable metrics mismatch: got=%+v", got)
	}
	if got.Parts == nil ||
		got.Parts.System == nil || *got.Parts.System != 110.5 ||
		got.Parts.Instructions == nil || *got.Parts.Instructions != 220.25 ||
		got.Parts.Skills == nil || *got.Parts.Skills != 33.0 ||
		got.Parts.ToolDefs == nil || *got.Parts.ToolDefs != 440.5 ||
		got.Parts.User == nil || *got.Parts.User != 55.0 ||
		got.Parts.Injected == nil || *got.Parts.Injected != 66.5 ||
		got.Parts.Assistant == nil || *got.Parts.Assistant != 77.25 ||
		got.Parts.ToolResults == nil || *got.Parts.ToolResults != 88.5 ||
		got.Parts.OutputThinking == nil || *got.Parts.OutputThinking != 99.0 ||
		got.Parts.OutputReply == nil || *got.Parts.OutputReply != 0.0 {
		t.Fatalf("parts mismatch: got=%+v", got.Parts)
	}
}

func mustNoErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func waitChan[T any](t *testing.T, ch <-chan T, label string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s", label)
		var zero T
		return zero
	}
}
