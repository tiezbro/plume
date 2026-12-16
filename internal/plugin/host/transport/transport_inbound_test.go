package transport

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/host/uibatch"
)

// 验证入站 capability.request 经 capgate.Gate 放行、拒权、域名白名单、限流 quota_exceeded、并发取消与无 Router 返 unsupported。
func TestInboundCapabilityRequestGateAndCancel(t *testing.T) {
	gate := capgate.NewGate(nil, capgate.QuotaConfig{MaxRequests: 3, Window: time.Minute})
	gate.Register(pluginapi.CapNetFetch, func(_ context.Context, _ capgate.Request) (json.RawMessage, error) {
		return json.RawMessage(`{"status":200,"body":"ok"}`), nil
	})

	blockedStarted := make(chan struct{})
	blockedCancelled := make(chan struct{})
	gate.Register(pluginapi.CapStoreRead, func(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
		if req.Action == "block" {
			close(blockedStarted)
			<-ctx.Done()
			close(blockedCancelled)
			return nil, ctx.Err()
		}
		return json.RawMessage(`{"found":true,"value":"v1"}`), nil
	})

	var denyCount atomic.Int32
	h := newMockPipeHarness(t, Callbacks{
		PluginID: "com.example.cap",
		Caller: func() capgate.CallerIdentity {
			return capgate.CallerIdentity{
				PluginID: "com.example.cap",
				Capabilities: []pluginapi.CapabilityGrant{
					{Name: pluginapi.CapNetFetch, Domains: []string{"*.allowed.dev"}},
					{Name: pluginapi.CapStoreRead},
				},
			}
		},
		CapabilityRouter: gate,
		OnCapabilityDeny: func() { denyCount.Add(1) },
	})

	readResp := func() pluginapi.Envelope {
		t.Helper()
		env, err := pluginapi.ReadFrame(h.inR)
		if err != nil {
			t.Fatalf("failed to read host response: %v", err)
		}
		if env.Kind != pluginapi.KindResponse {
			t.Fatalf("expected response frame, got %+v", env)
		}
		return env
	}

	sendCap := func(id string, req pluginapi.CapabilityRequest) {
		t.Helper()
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		if err := h.writePluginFrame(pluginapi.Envelope{
			V: pluginapi.ProtocolVersion, Kind: pluginapi.KindRequest, ID: id, Op: pluginapi.OpCapabilityRequest, TimeoutMs: 5000, Body: raw,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// 1. 允许的域名放行（消耗配额 1/3）
	sendCap("p:1", pluginapi.CapabilityRequest{
		Capability: pluginapi.CapNetFetch,
		Action:     "fetch",
		Payload:    json.RawMessage(`{"url":"https://api.allowed.dev/ping"}`),
	})
	resp := readResp()
	if resp.ID != "p:1" || resp.OK == nil || !*resp.OK {
		t.Fatalf("expected p:1 OK, got %+v", resp)
	}
	capRes, err := pluginapi.DecodeCapabilityResult(resp.Body)
	if err != nil || string(capRes.Data) != `{"status":200,"body":"ok"}` {
		t.Fatalf("unexpected capability result: %+v err=%v", capRes, err)
	}

	// 2. 越权域名拒绝（不消耗配额，触发 OnCapabilityDeny）
	sendCap("p:2", pluginapi.CapabilityRequest{
		Capability: pluginapi.CapNetFetch,
		Action:     "fetch",
		Payload:    json.RawMessage(`{"url":"https://evil.example.com/steal"}`),
	})
	resp = readResp()
	if resp.ID != "p:2" || resp.OK == nil || *resp.OK || resp.Error == nil || resp.Error.Code != pluginapi.CodePermissionDenied {
		t.Fatalf("expected p:2 permission_denied, got %+v", resp)
	}
	if denyCount.Load() != 1 {
		t.Fatalf("OnCapabilityDeny count = %d, want 1", denyCount.Load())
	}

	// 3. 并发发起可取消的 p:3（配额 2/3）与快速 p:4（配额 3/3），并精准取消 p:3
	sendCap("p:3", pluginapi.CapabilityRequest{
		Capability: pluginapi.CapStoreRead, Action: "block", Payload: json.RawMessage(`{"key":"k"}`),
	})
	select {
	case <-blockedStarted:
	case <-time.After(time.Second):
		t.Fatal("p:3 handler did not start")
	}

	sendCap("p:4", pluginapi.CapabilityRequest{
		Capability: pluginapi.CapStoreRead, Action: "get", Payload: json.RawMessage(`{"key":"k"}`),
	})
	resp4 := readResp()
	if resp4.ID != "p:4" || resp4.OK == nil || !*resp4.OK {
		t.Fatalf("expected concurrent p:4 OK while p:3 blocked, got %+v", resp4)
	}

	cancelBody, _ := json.Marshal(pluginapi.CancelBody{RequestID: "p:3"})
	if err := h.writePluginFrame(pluginapi.Envelope{
		V: pluginapi.ProtocolVersion, Kind: pluginapi.KindNotify, Op: pluginapi.OpCancel, Body: cancelBody,
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-blockedCancelled:
	case <-time.After(time.Second):
		t.Fatal("p:3 handler context was not cancelled by plugin cancel notify")
	}
	resp3 := readResp()
	if resp3.ID != "p:3" || resp3.OK == nil || *resp3.OK || resp3.Error == nil || resp3.Error.Code != pluginapi.CodeCancelled {
		t.Fatalf("expected p:3 cancelled error response, got %+v", resp3)
	}

	// 4. 第 4 次通过鉴权的请求命中限流 quota_exceeded（可重试且 retryAfterMs > 0）
	sendCap("p:5", pluginapi.CapabilityRequest{
		Capability: pluginapi.CapStoreRead, Action: "get", Payload: json.RawMessage(`{"key":"k"}`),
	})
	resp5 := readResp()
	if resp5.ID != "p:5" || resp5.OK == nil || *resp5.OK || resp5.Error == nil ||
		resp5.Error.Code != pluginapi.CodeQuotaExceeded || !resp5.Error.Retryable || resp5.Error.RetryAfterMs <= 0 {
		t.Fatalf("expected p:5 retryable quota_exceeded, got %+v", resp5)
	}

	// 5. 未配置 CapabilityRouter 时返回 CodeUnsupported（绝非 permission_denied）
	hNoRouter := newMockPipeHarness(t, Callbacks{PluginID: "com.example.norouter"})
	rawCap, _ := json.Marshal(pluginapi.CapabilityRequest{
		Capability: pluginapi.CapStoreRead, Payload: json.RawMessage(`{}`),
	})
	if err := hNoRouter.writePluginFrame(pluginapi.Envelope{
		V: pluginapi.ProtocolVersion, Kind: pluginapi.KindRequest, ID: "p:1", Op: pluginapi.OpCapabilityRequest, TimeoutMs: 2000, Body: rawCap,
	}); err != nil {
		t.Fatal(err)
	}
	noRouterResp, err := pluginapi.ReadFrame(hNoRouter.inR)
	if err != nil {
		t.Fatal(err)
	}
	if noRouterResp.Error == nil || noRouterResp.Error.Code != pluginapi.CodeUnsupported {
		t.Fatalf("expected CodeUnsupported without router, got %+v", noRouterResp)
	}
}

// 验证单插件入站并发上限（16）生效，第 17 条并发请求立返可重试 CodeBusy 防泛洪。
func TestInboundInflightLimitBusy(t *testing.T) {
	gate := capgate.NewGate(nil, capgate.QuotaConfig{MaxRequests: 100, Window: time.Minute})
	release := make(chan struct{})
	started := make(chan struct{}, hostMaxInboundInflight)
	gate.Register(pluginapi.CapStoreRead, func(ctx context.Context, _ capgate.Request) (json.RawMessage, error) {
		started <- struct{}{}
		select {
		case <-release:
			return json.RawMessage(`{"ok":true}`), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})

	h := newMockPipeHarness(t, Callbacks{
		PluginID: "com.example.flood",
		Caller: func() capgate.CallerIdentity {
			return capgate.CallerIdentity{
				PluginID:     "com.example.flood",
				Capabilities: []pluginapi.CapabilityGrant{{Name: pluginapi.CapStoreRead}},
			}
		},
		CapabilityRouter: gate,
	})

	rawCap, _ := json.Marshal(pluginapi.CapabilityRequest{
		Capability: pluginapi.CapStoreRead, Payload: json.RawMessage(`{}`),
	})
	for i := 1; i <= hostMaxInboundInflight; i++ {
		if err := h.writePluginFrame(pluginapi.Envelope{
			V: pluginapi.ProtocolVersion, Kind: pluginapi.KindRequest, ID: fmt.Sprintf("p:%d", i),
			Op: pluginapi.OpCapabilityRequest, TimeoutMs: 5000, Body: rawCap,
		}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < hostMaxInboundInflight; i++ {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatalf("only %d/%d inbound handlers started", i, hostMaxInboundInflight)
		}
	}

	overflowID := fmt.Sprintf("p:%d", hostMaxInboundInflight+1)
	if err := h.writePluginFrame(pluginapi.Envelope{
		V: pluginapi.ProtocolVersion, Kind: pluginapi.KindRequest, ID: overflowID,
		Op: pluginapi.OpCapabilityRequest, TimeoutMs: 5000, Body: rawCap,
	}); err != nil {
		t.Fatal(err)
	}
	resp, err := pluginapi.ReadFrame(h.inR)
	if err != nil {
		t.Fatal(err)
	}
	if resp.ID != overflowID || resp.Error == nil || resp.Error.Code != pluginapi.CodeBusy || !resp.Error.Retryable {
		t.Fatalf("expected %s retryable busy, got %+v", overflowID, resp)
	}
	close(release)
}

// 验证入站通知（tools.sync / provider.changed / state.sync / 双层 ui.publish）、入站请求（ui.host_action / service.call）
// 与全部强类型出站操作、StderrBytes 及 CloseWithErr/Done 生命周期。
func TestInboundNotifiesBidirectionalOpsAndLifecycle(t *testing.T) {
	toolsCh := make(chan []pluginapi.ToolDef, 1)
	provCh := make(chan pluginapi.ProviderChangedBody, 1)
	stateCh := make(chan pluginapi.StateSyncBody, 1)
	htmlCh := make(chan pluginapi.UIPublishBody, 1)
	snapCh := make(chan []uibatch.PublishedDocument, 2)

	batch := uibatch.NewUIBatch(uibatch.UIBatchConfig{
		OnSnapshot: func(docs []uibatch.PublishedDocument) {
			snapCh <- docs
		},
	})
	defer batch.Close()

	h := newMockPipeHarness(t, Callbacks{
		PluginID:       "com.example.full",
		DisplayName:    "Full Plugin",
		Generation:     "inst:1",
		AllowUIPublish: true,
		UIBatch:        batch,
		Caller: func() capgate.CallerIdentity {
			return capgate.CallerIdentity{PluginID: "com.example.full", Generation: "inst:1"}
		},
		OnToolsSync:       func(tools []pluginapi.ToolDef) { toolsCh <- tools },
		OnProviderChanged: func(body pluginapi.ProviderChangedBody) { provCh <- body },
		OnStateSync:       func(body pluginapi.StateSyncBody) { stateCh <- body },
		OnUIHTMLPublish:   func(body pluginapi.UIPublishBody) { htmlCh <- body },
		OnHostAction: func(_ context.Context, req pluginapi.UIHostActionRequest) (json.RawMessage, error) {
			return json.RawMessage(`{"handled":"` + req.Action + `"}`), nil
		},
		OnServiceCall: func(_ context.Context, caller capgate.CallerIdentity, req pluginapi.ServiceCallRequest) (pluginapi.ServiceCallResponse, error) {
			return pluginapi.ServiceCallResponse{
				Data: json.RawMessage(`{"caller":"` + caller.PluginID + `","method":"` + req.Method + `"}`),
			}, nil
		},
	})

	if _, err := h.errW.Write([]byte("stderr-diagnostic")); err != nil {
		t.Fatal(err)
	}

	toolsRaw, _ := json.Marshal(pluginapi.ToolsSyncBody{
		Tools: []pluginapi.ToolDef{{
			Name:        "dyn_tool",
			Description: "Dynamic tool",
			InputSchema: json.RawMessage(`{"type":"object"}`),
		}},
	})
	_ = h.writePluginFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindNotify, Op: pluginapi.OpToolsSync, Body: toolsRaw})

	provRaw, _ := json.Marshal(pluginapi.ProviderChangedBody{Reason: "oauth-refresh"})
	_ = h.writePluginFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindNotify, Op: pluginapi.OpProviderChanged, Body: provRaw})

	stateRaw, _ := json.Marshal(pluginapi.StateSyncBody{Scope: "store", Revision: 2, Data: json.RawMessage(`{"k":"v"}`)})
	_ = h.writePluginFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindNotify, Op: pluginapi.OpStateSync, Body: stateRaw})

	nativeDocRaw, _ := json.Marshal(uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotComposerChip,
		ID:            "chip-status",
		Title:         "Ready",
	})
	nativePubRaw, _ := json.Marshal(pluginapi.UIPublishBody{
		SurfaceID: "chip-status",
		SlotID:    string(uischema.SlotComposerChip),
		Revision:  1,
		Document:  nativeDocRaw,
	})
	_ = h.writePluginFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindNotify, Op: pluginapi.OpUIPublish, Body: nativePubRaw})

	htmlPubRaw, _ := json.Marshal(pluginapi.UIPublishBody{
		SurfaceID: "panel-1",
		Event:     "items.updated",
		Payload:   json.RawMessage(`{"count":3}`),
	})
	_ = h.writePluginFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindNotify, Op: pluginapi.OpUIPublish, Body: htmlPubRaw})

	haRaw, _ := json.Marshal(pluginapi.UIHostActionRequest{Action: "notify", Payload: json.RawMessage(`{"text":"hello"}`)})
	_ = h.writePluginFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindRequest, ID: "p:1", Op: pluginapi.OpUIHostAction, TimeoutMs: 2000, Body: haRaw})

	scRaw, _ := json.Marshal(pluginapi.ServiceCallRequest{Service: "peer.svc", Method: "echo", Payload: json.RawMessage(`{}`)})
	_ = h.writePluginFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindRequest, ID: "p:2", Op: pluginapi.OpServiceCall, TimeoutMs: 2000, Body: scRaw})

	resps := map[string]pluginapi.Envelope{}
	for i := 0; i < 2; i++ {
		env, err := pluginapi.ReadFrame(h.inR)
		if err != nil {
			t.Fatal(err)
		}
		resps[env.ID] = env
	}
	if string(resps["p:1"].Body) != `{"handled":"notify"}` {
		t.Fatalf("unexpected ui.host_action response: %+v", resps["p:1"])
	}
	var scResp pluginapi.ServiceCallResponse
	if err := json.Unmarshal(resps["p:2"].Body, &scResp); err != nil || string(scResp.Data) != `{"caller":"com.example.full","method":"echo"}` {
		t.Fatalf("unexpected inbound service.call response: body=%s err=%v", resps["p:2"].Body, err)
	}

	select {
	case got := <-toolsCh:
		if len(got) != 1 || got[0].Name != "dyn_tool" {
			t.Fatalf("unexpected tools.sync: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for tools.sync")
	}
	select {
	case got := <-provCh:
		if got.Reason != "oauth-refresh" {
			t.Fatalf("unexpected provider.changed: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for provider.changed")
	}
	select {
	case got := <-stateCh:
		if got.Scope != "store" || got.Revision != 2 {
			t.Fatalf("unexpected state.sync: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for state.sync")
	}
	select {
	case docs := <-snapCh:
		if len(docs) != 1 || docs[0].Document.ID != "chip-status" {
			t.Fatalf("unexpected native UIBatch snapshot: %+v", docs)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for native UIBatch snapshot")
	}
	select {
	case got := <-htmlCh:
		if got.SurfaceID != "panel-1" || got.Event != "items.updated" {
			t.Fatalf("unexpected html ui.publish: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for html ui.publish")
	}

	notifies := make(chan pluginapi.Op, 8)
	go func() {
		for {
			env, err := pluginapi.ReadFrame(h.inR)
			if err != nil {
				return
			}
			if env.Kind == pluginapi.KindNotify {
				notifies <- env.Op
				continue
			}
			var body json.RawMessage
			switch env.Op {
			case pluginapi.OpHello:
				req, _ := pluginapi.DecodeHelloRequest(env.Body)
				body, _ = json.Marshal(pluginapi.HelloResponse{
					PluginID: req.PluginID, PluginVersion: req.PluginVersion,
					ManifestSHA256: req.ManifestSHA256, Selected: pluginapi.Version{Major: 2, Minor: 0},
					Nonce: req.Nonce, Concurrency: 4,
				})
			case pluginapi.OpCommandList:
				body = json.RawMessage(`{"commands":[{"name":"hello","description":"say hi"}]}`)
			case pluginapi.OpCommandExec:
				body = json.RawMessage(`{"handled":true,"output":"ok"}`)
			case pluginapi.OpMentionQuery:
				body = json.RawMessage(`{"items":[{"id":"1","label":"item1"}]}`)
			case pluginapi.OpProviderList:
				body = json.RawMessage(`{"providers":[{"id":"p1","name":"Prov"}]}`)
			case pluginapi.OpProviderSave:
				body = json.RawMessage(`{"saved":true}`)
			case pluginapi.OpProviderToken:
				body = json.RawMessage(`{"token":"tok-live","expiresAt":1800000000}`)
			case pluginapi.OpResourceList:
				body = json.RawMessage(`{"resources":[{"uri":"demo://a"}]}`)
			case pluginapi.OpResourceRead:
				body = json.RawMessage(`{"uri":"demo://a","text":"hello"}`)
			case pluginapi.OpUIMount:
				body = json.RawMessage(`{"mounted":true}`)
			default:
				body = json.RawMessage(`{}`)
			}
			_ = h.writePluginFrame(pluginapi.Envelope{
				V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: body,
			})
		}
	}()

	ctx := context.Background()
	sha := strings.Repeat("a", 64)
	if hr, err := h.tr.Hello(ctx, pluginapi.HelloRequest{
		PluginID: "com.example.full", PluginVersion: "1.0.0", ManifestSHA256: sha, API: pluginapi.V2_0Range,
	}); err != nil || hr.Concurrency != 4 {
		t.Fatalf("Hello failed: hr=%+v err=%v", hr, err)
	}
	if err := h.tr.Ping(ctx); err != nil {
		t.Fatalf("Ping failed: %v", err)
	}
	if cmds, err := h.tr.ListCommands(ctx); err != nil || len(cmds.Commands) != 1 {
		t.Fatalf("ListCommands failed: %+v %v", cmds, err)
	}
	if execRes, err := h.tr.ExecCommand(ctx, pluginapi.CommandExecRequest{Command: "hello"}); err != nil || !execRes.Handled {
		t.Fatalf("ExecCommand failed: %+v %v", execRes, err)
	}
	if mq, err := h.tr.QueryMention(ctx, pluginapi.MentionQueryRequest{Query: "it"}); err != nil || len(mq.Items) != 1 {
		t.Fatalf("QueryMention failed: %+v %v", mq, err)
	}
	if pl, err := h.tr.ListProviders(ctx); err != nil || len(pl.Providers) != 1 {
		t.Fatalf("ListProviders failed: %+v %v", pl, err)
	}
	if raw, err := h.tr.SaveProvider(ctx, pluginapi.ProviderSaveRequest{Provider: pluginapi.ProviderInfo{ID: "p1", Name: "Prov"}}); err != nil || string(raw) != `{"saved":true}` {
		t.Fatalf("SaveProvider failed: %s %v", raw, err)
	}
	if err := h.tr.RemoveProvider(ctx, pluginapi.ProviderRemoveRequest{ProviderID: "p1"}); err != nil {
		t.Fatalf("RemoveProvider failed: %v", err)
	}
	if err := h.tr.NotifyProviderFailed(ctx, pluginapi.ProviderFailedRequest{ProviderID: "p1", Message: "401"}); err != nil {
		t.Fatalf("NotifyProviderFailed failed: %v", err)
	}
	if tr, err := h.tr.FetchProviderToken(ctx, pluginapi.ProviderTokenRequest{ProviderID: "p1"}); err != nil || tr.Token != "tok-live" || tr.ExpiresAt != 1800000000 {
		t.Fatalf("FetchProviderToken failed: %+v %v", tr, err)
	}
	if rl, err := h.tr.ListResources(ctx, pluginapi.ResourceListRequest{Scheme: "demo"}); err != nil || len(rl.Resources) != 1 {
		t.Fatalf("ListResources failed: %+v %v", rl, err)
	}
	if rr, err := h.tr.ReadResource(ctx, pluginapi.ResourceReadRequest{URI: "demo://a"}); err != nil || rr.Text != "hello" {
		t.Fatalf("ReadResource failed: %+v %v", rr, err)
	}
	if raw, err := h.tr.MountUI(ctx, pluginapi.UIMountRequest{SurfaceID: "s1", SlotID: "panel", Kind: pluginapi.UISlotPanel}); err != nil || string(raw) != `{"mounted":true}` {
		t.Fatalf("MountUI failed: %s %v", raw, err)
	}
	if err := h.tr.UnmountUI(ctx, pluginapi.UIUnmountBody{SurfaceID: "s1"}); err != nil {
		t.Fatalf("UnmountUI failed: %v", err)
	}
	if err := h.tr.SendHookEvent(ctx, pluginapi.HookEvent{Name: pluginapi.EventSessionOpened, EventID: "ev1", SessionID: "sess1"}); err != nil {
		t.Fatalf("SendHookEvent failed: %v", err)
	}
	if err := h.tr.SendSessionEvent(ctx, pluginapi.SessionEventBody{Event: "draft", SessionID: "sess1", Draft: "abc"}); err != nil {
		t.Fatalf("SendSessionEvent failed: %v", err)
	}
	if err := h.tr.SendStateSync(ctx, pluginapi.StateSyncBody{Scope: "settings", Data: json.RawMessage(`{"x":1}`)}); err != nil {
		t.Fatalf("SendStateSync failed: %v", err)
	}
	if err := h.tr.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}

	gotOps := map[pluginapi.Op]bool{}
	for i := 0; i < 4; i++ {
		select {
		case op := <-notifies:
			gotOps[op] = true
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for outbound notifies, got %v", gotOps)
		}
	}
	for _, wantOp := range []pluginapi.Op{pluginapi.OpUIUnmount, pluginapi.OpHookEvent, pluginapi.OpSessionEvent, pluginapi.OpStateSync} {
		if !gotOps[wantOp] {
			t.Fatalf("missing outbound notify %q in %v", wantOp, gotOps)
		}
	}

	h.tr.CloseWithErr(pluginapi.NewError(pluginapi.CodeProcessExited, "manual close"))
	select {
	case <-h.tr.Done():
	case <-time.After(time.Second):
		t.Fatal("Done() not closed after CloseWithErr")
	}
	select {
	case <-h.tr.StderrDone():
	case <-time.After(time.Second):
		t.Fatal("StderrDone() not closed after CloseWithErr")
	}
	if got := h.tr.StderrBytes(); got != int64(len("stderr-diagnostic")) {
		t.Fatalf("StderrBytes() = %d, want %d", got, len("stderr-diagnostic"))
	}
}
