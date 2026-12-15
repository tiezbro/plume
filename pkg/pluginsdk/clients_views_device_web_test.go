// clients_views_device_web_test.go 验证 WebPreviewClient（8 项动作）、WebBrowserClient（7 项动作）、
// 长请求超时预算分配、空切片归一化、收发双向校验及 DispatchWebSurfaceRPC 全部 5 类 ui.rpc 分发路径。
package pluginsdk_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func samplePreviewArtifact() pluginapi.PreviewArtifactView {
	return pluginapi.PreviewArtifactView{
		SnapshotID:    "snap-1",
		SessionID:     "sess-1",
		Title:         "Demo Card",
		SourceKind:    "html",
		Height:        360,
		Checked:       true,
		CheckedOK:     true,
		Published:     true,
		State:         json.RawMessage(`{"count":1}`),
		StateVersion:  1,
		UpdatedAtUnix: 1700000100,
	}
}

func sampleBrowserTab() pluginapi.BrowserTabView {
	return pluginapi.BrowserTabView{
		ID:            "tab-1",
		SessionID:     "sess-1",
		URL:           "https://example.com",
		Title:         "Example",
		ActiveForUser: true,
		Loaded:        true,
		Viewport:      pluginapi.BrowserViewportSpec{Preset: "desktop", Width: 1280, Height: 800, Zoom: 1.0},
	}
}

func TestWebPreviewAndBrowserClientsAllActionsAndValidation(t *testing.T) {
	var seenPreview []string
	var seenBrowser []string
	var seenCreateSess string
	var badAction string

	srv := pluginsdk.New(pluginapi.Identity{ID: "com.example.webclient", Version: "1.0.0"})
	if err := srv.Tool("probe_web", json.RawMessage(`{"type":"object"}`), func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		var nilPreview *pluginsdk.WebPreviewClient
		if _, err := nilPreview.Get(ctx, pluginapi.WebPreviewGetRequest{SnapshotID: "snap-1"}); err == nil {
			t.Errorf("expected nil WebPreviewClient rejected")
		}
		if err := nilPreview.DeleteSession(ctx, pluginapi.WebPreviewDeleteSessionRequest{SessionID: "sess-1"}); err == nil {
			t.Errorf("expected nil WebPreviewClient.DeleteSession rejected")
		}
		var nilBrowser *pluginsdk.WebBrowserClient
		if _, err := nilBrowser.Tabs(ctx, pluginapi.WebBrowserTabsRequest{Op: "list"}); err == nil {
			t.Errorf("expected nil WebBrowserClient rejected")
		}

		// 本地请求边界拦截（不发往宿主）。
		if _, err := run.WebPreview().Get(ctx, pluginapi.WebPreviewGetRequest{SnapshotID: "BAD_ID"}); err == nil {
			t.Errorf("expected invalid snapshotId rejected locally")
		}
		if _, err := run.WebBrowser().Open(ctx, pluginapi.WebBrowserOpenRequest{URL: "javascript:alert(1)"}); err == nil {
			t.Errorf("expected javascript URL rejected locally")
		}

		// 覆盖全部 8 项 web.preview 动作。
		prev := run.WebPreview()
		createResp, err := prev.Create(ctx, pluginapi.WebPreviewCreateRequest{Title: "Demo", HTML: "<h1>Hi</h1>", Check: true})
		if err != nil || createResp.Exceptions == nil || createResp.ConsoleErrors == nil {
			t.Fatalf("Create failed or nil slices: %+v err=%v", createResp, err)
		}
		if _, err := prev.Get(ctx, pluginapi.WebPreviewGetRequest{SnapshotID: "snap-1"}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		listResp, err := prev.List(ctx, pluginapi.WebPreviewListRequest{Limit: 10})
		if err != nil || listResp.Items == nil {
			t.Fatalf("List failed or nil slice: %+v err=%v", listResp, err)
		}
		if _, err := prev.SetTweaks(ctx, pluginapi.WebPreviewSetTweaksRequest{
			SnapshotID: "snap-1", Values: map[string]any{"count": 2}, MarkDirty: true,
		}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if _, err := prev.Capture(ctx, pluginapi.WebPreviewCaptureRequest{SnapshotID: "snap-1", FullPage: true}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		dirtyResp, err := prev.DrainDirty(ctx, pluginapi.WebPreviewDrainDirtyRequest{})
		if err != nil || dirtyResp.Changes == nil {
			t.Fatalf("DrainDirty failed or nil slice: %+v err=%v", dirtyResp, err)
		}
		if _, err := prev.Control(ctx, pluginapi.WebPreviewControlRequest{SnapshotID: "snap-1", Op: "move_to_panel", MountSeq: 2}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if err := run.Host.WebPreview().WithSession("sess-2").DeleteSession(ctx, pluginapi.WebPreviewDeleteSessionRequest{}); err != nil {
			return pluginapi.ToolResult{}, err
		}

		// 覆盖全部 7 项 web.browser 动作。
		br := run.WebBrowser()
		openResp, err := br.Open(ctx, pluginapi.WebBrowserOpenRequest{
			URL: "https://example.com", FromAgent: true, Viewport: &pluginapi.BrowserViewportSpec{Preset: "desktop"},
		})
		if err != nil || openResp.Elements == nil || openResp.Dialogs == nil {
			t.Fatalf("Open failed or nil slices: %+v err=%v", openResp, err)
		}
		actResp, err := br.Act(ctx, pluginapi.WebBrowserActRequest{TabID: "tab-1", Action: "click", Ref: "e1", Read: true})
		if err != nil || actResp.Dialogs == nil || actResp.Page == nil || actResp.Page.Elements == nil {
			t.Fatalf("Act failed or nil slices: %+v err=%v", actResp, err)
		}
		tabsResp, err := br.Tabs(ctx, pluginapi.WebBrowserTabsRequest{Op: "list"})
		if err != nil || tabsResp.Tabs == nil {
			t.Fatalf("Tabs failed or nil slice: %+v err=%v", tabsResp, err)
		}
		if _, err := br.Viewport(ctx, pluginapi.WebBrowserViewportRequest{
			TabID: "tab-1", Viewport: pluginapi.BrowserViewportSpec{Preset: "mobile", Zoom: 1.0},
		}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if _, err := br.Screenshot(ctx, pluginapi.WebBrowserScreenshotRequest{TabID: "tab-1"}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		stResp, err := br.Settings(ctx, pluginapi.WebBrowserSettingsRequest{Op: "get"})
		if err != nil || stResp.Settings.Bookmarks == nil || stResp.Settings.ChromeProfiles == nil {
			t.Fatalf("Settings failed or nil slices: %+v err=%v", stResp, err)
		}
		if _, err := run.Host.WebBrowser().WithSession("sess-2").LinkRoute(ctx, pluginapi.WebBrowserLinkRouteRequest{
			URL: "https://example.com",
		}); err != nil {
			return pluginapi.ToolResult{}, err
		}

		// 宿主返回畸形响应必须转为 CodeInvalidResult。
		badAction = pluginapi.WebBrowserActionScreenshot
		_, badErr := br.Screenshot(ctx, pluginapi.WebBrowserScreenshotRequest{TabID: "tab-1"})
		assertPluginErrCode(t, badErr, pluginapi.CodeInvalidResult)
		badAction = ""

		return pluginapi.ToolResult{Content: "ok"}, nil
	}); err != nil {
		t.Fatalf("register tool: %v", err)
	}

	h := plugintest.New(t, srv,
		plugintest.WithSessionID("sess-1"),
		plugintest.WithCapabilities(pluginapi.CapWebPreview, pluginapi.CapBrowser),
		plugintest.WithCapabilityHandler(pluginapi.CapWebPreview, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			seenPreview = append(seenPreview, req.Action)
			switch req.Action {
			case pluginapi.WebPreviewActionCreate:
				var in pluginapi.WebPreviewCreateRequest
				_ = json.Unmarshal(req.Payload, &in)
				seenCreateSess = in.SessionID
				b, _ := json.Marshal(pluginapi.WebPreviewCreateResponse{Artifact: samplePreviewArtifact(), OK: true})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.WebPreviewActionGet, pluginapi.WebPreviewActionSetTweaks, pluginapi.WebPreviewActionControl:
				b, _ := json.Marshal(samplePreviewArtifact())
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.WebPreviewActionList:
				return pluginapi.CapabilityResult{Data: json.RawMessage(`{}`)}, nil
			case pluginapi.WebPreviewActionCapture:
				b, _ := json.Marshal(pluginapi.WebPreviewCaptureResponse{
					SnapshotID: "snap-1", MediaRef: "media://sess-1/p.png", Width: 640, Height: 480,
				})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.WebPreviewActionDrainDirty:
				b, _ := json.Marshal(pluginapi.WebPreviewDrainDirtyResponse{SessionID: "sess-1"})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.WebPreviewActionDeleteSession:
				return pluginapi.CapabilityResult{Data: json.RawMessage(`{}`)}, nil
			default:
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unexpected preview action")
			}
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapBrowser, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			seenBrowser = append(seenBrowser, req.Action)
			if badAction == req.Action {
				b, _ := json.Marshal(pluginapi.WebBrowserScreenshotResponse{
					TabID: "tab-1", MediaRef: "http://not-media.example.com/a.png",
				})
				return pluginapi.CapabilityResult{Data: b}, nil
			}
			switch req.Action {
			case pluginapi.WebBrowserActionOpen:
				var open pluginapi.WebBrowserOpenRequest
				if err := json.Unmarshal(req.Payload, &open); err != nil || open.Viewport == nil || open.Viewport.Preset != "desktop" {
					t.Errorf("打开请求未透传首屏视口：%s", req.Payload)
				}
				b, _ := json.Marshal(pluginapi.WebBrowserOpenResponse{Tab: sampleBrowserTab()})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.WebBrowserActionAct:
				page := pluginapi.WebBrowserOpenResponse{Tab: sampleBrowserTab()}
				b, _ := json.Marshal(pluginapi.WebBrowserActResponse{TabID: "tab-1", OK: true, Page: &page})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.WebBrowserActionTabs:
				return pluginapi.CapabilityResult{Data: json.RawMessage(`{}`)}, nil
			case pluginapi.WebBrowserActionViewport:
				b, _ := json.Marshal(sampleBrowserTab())
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.WebBrowserActionScreenshot:
				b, _ := json.Marshal(pluginapi.WebBrowserScreenshotResponse{
					TabID: "tab-1", MediaRef: "media://sess-1/shot.png", Width: 1280, Height: 800,
				})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.WebBrowserActionSettings:
				b, _ := json.Marshal(pluginapi.WebBrowserSettingsResponse{
					Settings: pluginapi.BrowserSettingsView{DefaultOpenLinks: true, SearchEngine: "bing"},
				})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.WebBrowserActionLinkRoute:
				b, _ := json.Marshal(pluginapi.WebBrowserLinkRouteResponse{Route: "in_app", Scheme: "https", Handled: true})
				return pluginapi.CapabilityResult{Data: b}, nil
			default:
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unexpected browser action")
			}
		}),
	)

	if _, err := h.CallTool("probe_web", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("CallTool probe_web failed: %v", err)
	}
	if len(seenPreview) != 8 {
		t.Fatalf("expected 8 web.preview calls, got %d: %v", len(seenPreview), seenPreview)
	}
	if len(seenBrowser) != 8 {
		t.Fatalf("expected 8 web.browser calls (7 actions + 1 bad resp), got %d: %v", len(seenBrowser), seenBrowser)
	}
	if seenCreateSess != "sess-1" {
		t.Fatalf("expected ToolRun.WebPreview().Create to auto-fill sessionId=sess-1, got %q", seenCreateSess)
	}
}

func TestWebCapabilityTimeoutBudgets(t *testing.T) {
	srv := pluginsdk.New(pluginapi.Identity{ID: "com.example.webbudget", Version: "1.0.0"})
	if err := srv.Tool("check_budget", json.RawMessage(`{"type":"object"}`), func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		noDeadline := context.WithoutCancel(ctx)
		if _, err := run.WebPreview().List(noDeadline, pluginapi.WebPreviewListRequest{}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if _, err := run.WebPreview().Create(noDeadline, pluginapi.WebPreviewCreateRequest{HTML: "<h1>a</h1>", Check: true}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if _, err := run.WebPreview().Capture(noDeadline, pluginapi.WebPreviewCaptureRequest{SnapshotID: "snap-1", FullPage: true}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if _, err := run.WebBrowser().Tabs(noDeadline, pluginapi.WebBrowserTabsRequest{Op: "list"}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if _, err := run.WebBrowser().Open(noDeadline, pluginapi.WebBrowserOpenRequest{URL: "https://example.com"}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if _, err := run.WebBrowser().Act(noDeadline, pluginapi.WebBrowserActRequest{Action: "eval", Script: "1+1"}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if _, err := run.WebBrowser().Screenshot(noDeadline, pluginapi.WebBrowserScreenshotRequest{TabID: "tab-1"}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if _, err := run.WebBrowser().Settings(noDeadline, pluginapi.WebBrowserSettingsRequest{Op: "sync_chrome"}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		return pluginapi.ToolResult{Content: "done"}, nil
	}); err != nil {
		t.Fatalf("register tool: %v", err)
	}

	h2pR, h2pW := io.Pipe()
	p2hR, p2hW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	serveDone := make(chan error, 1)
	go func() { serveDone <- srv.Serve(ctx, h2pR, p2hW) }()
	t.Cleanup(func() {
		cancel()
		_ = h2pW.Close()
		_ = p2hR.Close()
		<-serveDone
	})

	br := bufio.NewReader(p2hR)
	sendEnv := func(env pluginapi.Envelope) {
		t.Helper()
		if err := pluginapi.WriteFrame(h2pW, env); err != nil {
			t.Fatalf("write frame: %v", err)
		}
	}
	readEnv := func() pluginapi.Envelope {
		t.Helper()
		env, err := pluginapi.ReadFrame(br)
		if err != nil {
			t.Fatalf("read frame: %v", err)
		}
		return env
	}

	sha := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	nonce := "0123456789abcdef0123456789abcdef"
	helloBody, _ := json.Marshal(pluginapi.HelloRequest{
		PluginID: "com.example.webbudget", PluginVersion: "1.0.0",
		ManifestSHA256: sha, API: pluginapi.HostAPIRange, Nonce: nonce,
	})
	sendEnv(pluginapi.Envelope{V: 2, Kind: pluginapi.KindRequest, ID: "h:1", Op: pluginapi.OpHello, TimeoutMs: 5000, Body: helloBody})
	if env := readEnv(); env.OK == nil || !*env.OK {
		t.Fatalf("hello failed: %+v", env)
	}

	sendEnv(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:2", Op: pluginapi.OpToolCall, TimeoutMs: pluginapi.MaxTimeoutMs,
		Body: json.RawMessage(`{"callId":"call-1","tool":"check_budget","sessionId":"sess-1","input":{}}`),
	})

	createRaw, _ := json.Marshal(pluginapi.WebPreviewCreateResponse{Artifact: samplePreviewArtifact(), OK: true})
	capRaw, _ := json.Marshal(pluginapi.WebPreviewCaptureResponse{SnapshotID: "snap-1", MediaRef: "media://sess-1/p.png", Width: 100, Height: 100})
	openRaw, _ := json.Marshal(pluginapi.WebBrowserOpenResponse{Tab: sampleBrowserTab()})
	actRaw, _ := json.Marshal(pluginapi.WebBrowserActResponse{TabID: "tab-1", OK: true})
	shotRaw, _ := json.Marshal(pluginapi.WebBrowserScreenshotResponse{TabID: "tab-1", MediaRef: "media://sess-1/s.png", Width: 100, Height: 100})
	setRaw, _ := json.Marshal(pluginapi.WebBrowserSettingsResponse{Settings: pluginapi.BrowserSettingsView{SearchEngine: "bing"}})

	expectations := []struct {
		cap       pluginapi.Capability
		action    string
		wantMs    int
		respBytes json.RawMessage
	}{
		{pluginapi.CapWebPreview, pluginapi.WebPreviewActionList, 10000, json.RawMessage(`{"data":{}}`)},
		{pluginapi.CapWebPreview, pluginapi.WebPreviewActionCreate, 60000, json.RawMessage(`{"data":` + string(createRaw) + `}`)},
		{pluginapi.CapWebPreview, pluginapi.WebPreviewActionCapture, 60000, json.RawMessage(`{"data":` + string(capRaw) + `}`)},
		{pluginapi.CapBrowser, pluginapi.WebBrowserActionTabs, 10000, json.RawMessage(`{"data":{}}`)},
		{pluginapi.CapBrowser, pluginapi.WebBrowserActionOpen, pluginapi.MaxTimeoutMs, json.RawMessage(`{"data":` + string(openRaw) + `}`)},
		{pluginapi.CapBrowser, pluginapi.WebBrowserActionAct, pluginapi.MaxTimeoutMs, json.RawMessage(`{"data":` + string(actRaw) + `}`)},
		{pluginapi.CapBrowser, pluginapi.WebBrowserActionScreenshot, 60000, json.RawMessage(`{"data":` + string(shotRaw) + `}`)},
		{pluginapi.CapBrowser, pluginapi.WebBrowserActionSettings, 60000, json.RawMessage(`{"data":` + string(setRaw) + `}`)},
	}
	for _, exp := range expectations {
		env := readEnv()
		capReq, err := pluginapi.DecodeCapabilityRequest(env.Body)
		if err != nil || capReq.Capability != exp.cap || capReq.Action != exp.action {
			t.Fatalf("unexpected capability request: %+v err=%v", capReq, err)
		}
		if env.TimeoutMs != exp.wantMs {
			t.Fatalf("expected %s/%s timeout=%dms, got %dms", exp.cap, exp.action, exp.wantMs, env.TimeoutMs)
		}
		sendEnv(pluginapi.Envelope{V: 2, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: exp.respBytes})
	}
	if toolResp := readEnv(); toolResp.ID != "h:2" || toolResp.OK == nil || !*toolResp.OK {
		t.Fatalf("expected tool response ok, got %+v", toolResp)
	}
}

func TestDispatchWebSurfaceRPCAllMethods(t *testing.T) {
	srv := pluginsdk.New(pluginapi.Identity{ID: "com.example.webview", Version: "1.0.0"})
	handlers := pluginsdk.WebSurfaceRPCHandlers{
		State: func(_ context.Context, req pluginapi.WebSurfaceStateRequest, _ *pluginsdk.Host) (pluginapi.WebSurfaceStateResponse, error) {
			if req.ResourceID == "bad-resp" {
				return pluginapi.WebSurfaceStateResponse{Mode: "invalid-mode"}, nil
			}
			// 刻意返回 nil 切片与 Settings 嵌套 nil 切片，验证分发器统一归一化。
			return pluginapi.WebSurfaceStateResponse{
				Mode:     "browser",
				MountSeq: req.MountSeq,
				Settings: &pluginapi.BrowserSettingsView{DefaultOpenLinks: true, SearchEngine: "bing"},
			}, nil
		},
		Action: func(_ context.Context, req pluginapi.WebSurfaceActionRequest, _ *pluginsdk.Host) (pluginapi.WebSurfaceActionResponse, error) {
			return pluginapi.WebSurfaceActionResponse{OK: true, Message: req.ActionID, Refresh: true}, nil
		},
		SyncMount: func(_ context.Context, req pluginapi.WebSurfaceSyncMountRequest, _ *pluginsdk.Host) (pluginapi.WebSurfaceSyncMountResponse, error) {
			return pluginapi.WebSurfaceSyncMountResponse{OK: true, MountSeq: req.MountSeq + 1, ResourceID: req.ResourceID}, nil
		},
		Tweaks: func(_ context.Context, req pluginapi.WebSurfaceTweaksRequest, _ *pluginsdk.Host) (pluginapi.WebSurfaceActionResponse, error) {
			return pluginapi.WebSurfaceActionResponse{OK: true, ActiveID: req.ResourceID}, nil
		},
		// 刻意不注册 Navigate 以验证返回 CodeUnsupported。
	}

	if err := srv.OnUIRPC(func(ctx context.Context, req pluginapi.UIRPCRequest, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
		if resp, handled, err := pluginsdk.DispatchWebSurfaceRPC(ctx, req, host, handlers); handled {
			return resp, err
		}
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"fallback":true}`)}, nil
	}); err != nil {
		t.Fatalf("OnUIRPC: %v", err)
	}

	h := plugintest.New(t, srv, plugintest.WithSessionID("sess-1"))

	stateResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "ws", Method: pluginapi.WebSurfaceRPCState, Args: json.RawMessage(`{"mountSeq":3}`),
	})
	if err != nil {
		t.Fatalf("web_surface.state failed: %v", err)
	}
	var gotState pluginapi.WebSurfaceStateResponse
	if err := json.Unmarshal(stateResp.Result, &gotState); err != nil ||
		gotState.Artifacts == nil || gotState.Tabs == nil || gotState.Approvals == nil || gotState.Settings == nil {
		t.Fatalf("expected non-nil normalized slices in state, raw=%s err=%v", string(stateResp.Result), err)
	}

	for _, tc := range []struct {
		method string
		args   string
	}{
		{pluginapi.WebSurfaceRPCAction, `{"actionId":"reload","resourceId":"tab-1","mountSeq":3}`},
		{pluginapi.WebSurfaceRPCSyncMount, `{"resourceId":"tab-1","mountSeq":3,"popout":true,"width":800,"height":600}`},
		{pluginapi.WebSurfaceRPCTweaks, `{"resourceId":"snap-1","mountSeq":3,"values":{"speed":2},"send":true}`},
	} {
		if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: "ws", Method: tc.method, Args: json.RawMessage(tc.args),
		}); err != nil {
			t.Fatalf("%s failed: %v", tc.method, err)
		}
	}

	// 反例：未注册方法、未知字段、非法参数、非法返回值、未命中穿透。
	_, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "ws", Method: pluginapi.WebSurfaceRPCNavigate, Args: json.RawMessage(`{"op":"reload"}`),
	})
	assertPluginErrCode(t, err, pluginapi.CodeUnsupported)

	_, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "ws", Method: pluginapi.WebSurfaceRPCState, Args: json.RawMessage(`{"unknown":1}`),
	})
	assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument)

	_, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "ws", Method: pluginapi.WebSurfaceRPCTweaks, Args: json.RawMessage(`{"resourceId":"BAD_ID"}`),
	})
	assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument)

	_, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "ws", Method: pluginapi.WebSurfaceRPCState, Args: json.RawMessage(`{"resourceId":"bad-resp"}`),
	})
	assertPluginErrCode(t, err, pluginapi.CodeInvalidResult)

	fallback, err := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: "ws", Method: "custom.web_echo"})
	if err != nil || string(fallback.Result) != `{"fallback":true}` {
		t.Fatalf("expected fallthrough to custom handler, got raw=%s err=%v", string(fallback.Result), err)
	}
}
