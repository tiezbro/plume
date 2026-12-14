// native_web_surface_test.go 无头验证 L3 通用宿主原生视图 web_surface（零具体插件 ID 硬编码）：
// 覆盖 Browser 面板全链路（空态/Omnibox/书签/标签导航/视口/审批条/元素检视/崩溃恢复/接管停止/宿主动效）、
// Preview 工具卡与面板（流式占位/海报激活/活体 WebView 手势/失焦暂停/移入与退回面板/实时调参）、
// CleanupPanelTab 同步卸载，以及弹出副窗或移窗后 MountSeq 递增严格丢弃旧回调与旧副作用。
package pluginui

import (
	"context"
	"encoding/json"
	"image"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

type wsRPCLog struct {
	PluginID string
	Method   string
	Surface  string
	Session  string
	Args     json.RawMessage
}

type wsMountLog struct {
	Mode       string
	PluginID   string
	SessionID  string
	ResourceID string
	Mounted    bool
}

type wsHostActionLog struct {
	PluginID string
	Action   uischema.HostAction
}

func wsMarshalJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal(%T): %v", v, err)
	}
	return raw
}

func wsSignalWake(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func wsClick(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("Click(%q) failed: %v (texts=%q)", label, err, tt.Texts())
	}
	tt.Frame()
}

func wsClickLastAccess(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	var matched []ui.AccessInfo
	for _, a := range tt.AccessAll() {
		if a.Name == name && a.Bounds.W > 0 && a.Bounds.H > 0 {
			matched = append(matched, a)
		}
	}
	if len(matched) == 0 {
		t.Fatalf("no accessible control named %q (texts=%q)", name, tt.Texts())
	}
	b := matched[len(matched)-1].Bounds
	tt.ClickAt(ui.Point{X: b.X + b.W/2, Y: b.Y + b.H/2})
	tt.Frame()
}

func wsFocusTypeEnter(t *testing.T, tt *ui.Tester, label, text string, useLast bool) {
	t.Helper()
	if useLast {
		wsClickLastAccess(t, tt, label)
	} else {
		if err := tt.Focus(label); err != nil {
			t.Fatalf("Focus(%q) failed: %v (texts=%q)", label, err, tt.Texts())
		}
		tt.Frame()
	}
	tt.Type(text)
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
}

func TestWebSurfaceZeroPluginIDHardcoding(t *testing.T) {
	src, err := os.ReadFile("native_web_surface.go")
	if err != nil {
		t.Fatalf("read native_web_surface.go: %v", err)
	}
	lower := strings.ToLower(string(src))
	for _, forbidden := range []string{"plume.preview", "plume.browser"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("native_web_surface.go must not hardcode plugin ID %q", forbidden)
		}
	}

	RegisterWebSurfaceNativeView(nil, WebSurfaceDeps{})

	rt := newFakeRuntime()
	mgr := NewManager(ManagerConfig{Runtime: rt})
	t.Cleanup(mgr.Close)
	RegisterWebSurfaceNativeView(mgr, WebSurfaceDeps{})

	for _, key := range []NativeViewKey{
		{Slot: pluginapi.UISlotPanel, Kind: pluginapi.NativeViewWebSurface},
		{Slot: pluginapi.UISlotToolCard, Kind: pluginapi.NativeViewWebSurface},
	} {
		if _, ok := mgr.LookupNativeView(key); !ok {
			t.Fatalf("missing registered web_surface native view %+v", key)
		}
	}
}

func TestWebSurfaceBrowserPanelEndToEnd(t *testing.T) {
	const (
		pluginID = "com.demo.custom-browser"
		slotID   = "browser-pane"
		sessID   = "sess-browser-1"
	)
	kind := externalSlotKey(pluginID, slotID)
	sid := panelSurfaceID(kind, 7, false)

	wake := make(chan struct{}, 64)
	var (
		mu              sync.Mutex
		rpcs            []wsRPCLog
		liveQueries     []wsMountLog
		hostActions     []wsHostActionLog
		settingsSection string
		settingsHit     atomic.Int64
		state           = pluginapi.WebSurfaceStateResponse{
			Mode:     "browser",
			MountSeq: 1,
			Tabs:     []pluginapi.BrowserTabView{},
			Settings: &pluginapi.BrowserSettingsView{
				Bookmarks: []pluginapi.BrowserBookmarkView{
					{Title: "Example Docs", URL: "https://example.com/docs"},
				},
			},
		}
	)

	rt := newFakeRuntime()
	rt.rpcFn = func(pid string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
		mu.Lock()
		rpcs = append(rpcs, wsRPCLog{
			PluginID: pid, Method: req.Method, Surface: req.SurfaceID, Session: req.SessionID, Args: req.Args,
		})
		curState := state
		mu.Unlock()
		defer wsSignalWake(wake)

		switch req.Method {
		case pluginapi.WebSurfaceRPCSyncMount:
			return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, pluginapi.WebSurfaceSyncMountResponse{
				OK: true, MountSeq: 1,
			})}, nil
		case pluginapi.WebSurfaceRPCState:
			return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, curState)}, nil
		case pluginapi.WebSurfaceRPCAction:
			var act pluginapi.WebSurfaceActionRequest
			_ = json.Unmarshal(req.Args, &act)
			resp := pluginapi.WebSurfaceActionResponse{OK: true}
			if act.ActionID == "inspect_send" {
				resp.DraftText = "Inspect `#hero` section"
				resp.OpenURL = "https://example.com/inspect"
				resp.AttachMediaRefs = []string{"media-shot-1"}
				resp.Message = "sent_to_chat"
			}
			return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, resp)}, nil
		case pluginapi.WebSurfaceRPCNavigate:
			return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, pluginapi.WebSurfaceActionResponse{OK: true})}, nil
		default:
			return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"ok":true}`)}, nil
		}
	}

	mgr := NewManager(ManagerConfig{
		Runtime: rt,
		HostActionFn: func(_ context.Context, pid string, act uischema.HostAction) (json.RawMessage, error) {
			mu.Lock()
			hostActions = append(hostActions, wsHostActionLog{PluginID: pid, Action: act})
			mu.Unlock()
			wsSignalWake(wake)
			return json.RawMessage(`{"ok":true}`), nil
		},
	})
	t.Cleanup(mgr.Close)

	RegisterWebSurfaceNativeView(mgr, WebSurfaceDeps{
		SyncMount: func(pid, surfID string, isPanel bool, minSeq uint64, winID string, popout bool, _ func(mygo.WebViewOptions) *mygo.WebView) (uint64, bool) {
			if pid != pluginID || surfID != sid || !isPanel || minSeq < 1 || winID != "win-main" || popout {
				t.Errorf("unexpected SyncMount args: pid=%q surf=%q panel=%v minSeq=%d win=%q popout=%v", pid, surfID, isPanel, minSeq, winID, popout)
			}
			return max(minSeq, 1), false
		},
		LiveWebView: func(mode, pid, sID, resID, surfID string, seq uint64) *mygo.WebView {
			if surfID == sid && seq == 1 {
				mu.Lock()
				liveQueries = append(liveQueries, wsMountLog{Mode: mode, PluginID: pid, SessionID: sID, ResourceID: resID, Mounted: true})
				mu.Unlock()
				wsSignalWake(wake)
			}
			return nil
		},
		OpenSettings: func(section string) {
			mu.Lock()
			settingsSection = section
			mu.Unlock()
			settingsHit.Add(1)
			wsSignalWake(wake)
		},
	})

	entries := []ExternalSlotEntry{{
		PluginID: pluginID, DisplayName: "Custom Browser", Generation: "g1",
		Slot: pluginapi.UISlotDecl{
			ID: slotID, Kind: pluginapi.UISlotPanel, Title: "Browser",
			Presentation: pluginapi.PresentationHostNative, NativeView: pluginapi.NativeViewWebSurface,
		},
	}}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		CatalogFn: func() []ExternalSlotEntry { return entries },
	})

	palSig := ui.NewSignal(makeNativeRichPalette(false))
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			adapter.BuildPanelBody(locales.Messages{}, stateplugins.PanelBodyReq{
				TabID: 7, Kind: kind, Shown: true, SessionID: sessID,
				WindowID: "win-main", CWD: "/workspace/demo", PanelW: 960, PanelH: 720,
			})
		})
	}, 960, 720)
	t.Cleanup(tt.Close)

	hasRPC := func(method string, match func(raw json.RawMessage) bool) bool {
		mu.Lock()
		defer mu.Unlock()
		for _, r := range rpcs {
			if r.Method == method && (match == nil || match(r.Args)) {
				return true
			}
		}
		return false
	}
	hasAction := func(actionID string, match func(pluginapi.WebSurfaceActionRequest) bool) bool {
		return hasRPC(pluginapi.WebSurfaceRPCAction, func(raw json.RawMessage) bool {
			var req pluginapi.WebSurfaceActionRequest
			return json.Unmarshal(raw, &req) == nil && req.ActionID == actionID && (match == nil || match(req))
		})
	}
	hasNav := func(op, resID string) bool {
		return hasRPC(pluginapi.WebSurfaceRPCNavigate, func(raw json.RawMessage) bool {
			var req pluginapi.WebSurfaceNavigateRequest
			return json.Unmarshal(raw, &req) == nil && req.Op == op && (resID == "" || req.ResourceID == resID)
		})
	}

	// 1. 首帧同步挂载与空态书签渲染。
	waitNativeCond(t, tt, wake, func() bool {
		return tt.HasText("Example Docs") && hasRPC(pluginapi.WebSurfaceRPCSyncMount, func(raw json.RawMessage) bool {
			var req pluginapi.WebSurfaceSyncMountRequest
			return json.Unmarshal(raw, &req) == nil && req.MountSeq == 1 && req.Visible && req.WindowID == "win-main" && req.Width == 960
		})
	}, "initial browser empty state and sync_mount")

	// 点击书签应以 newTab=true 触发 omnibox 并携带宿主签发的 32 位 hex GestureToken。
	wsClick(t, tt, "Example Docs")
	waitNativeCond(t, tt, wake, func() bool {
		return hasAction("omnibox", func(req pluginapi.WebSurfaceActionRequest) bool {
			return req.Text == "https://example.com/docs" && req.Params["newTab"] == "true" &&
				req.Params["cwd"] == "/workspace/demo" && isHostGestureTokenHex(req.GestureToken)
		})
	}, "bookmark omnibox action with gesture token")

	// 空态居中地址框回车提交（newTab=true）。
	wsFocusTypeEnter(t, tt, locales.BrowserAddressPlaceholder(), "https://typed.dev", true)
	waitNativeCond(t, tt, wake, func() bool {
		return hasAction("omnibox", func(req pluginapi.WebSurfaceActionRequest) bool {
			return req.Text == "https://typed.dev" && req.Params["newTab"] == "true"
		})
	}, "empty omnibox submit")

	// 2. 推送双标签激活态 + 跨源审批条 + Inspect 捕获卡片。
	publishState := func(next pluginapi.WebSurfaceStateResponse) {
		mu.Lock()
		state = next
		mu.Unlock()
		if !dispatchTestNativeEvent(t, mgr, pluginID, sid, "web_surface.updated", next) {
			t.Fatalf("DispatchNativeViewEvent returned false for %q", sid)
		}
		wsSignalWake(wake)
	}
	baseTabs := []pluginapi.BrowserTabView{
		{ID: "t1", Title: "Home", URL: "https://app.local", ActiveForUser: true, CanGoBack: true, CanGoForward: true},
		{ID: "t2", Title: "Docs", URL: "https://docs.local"},
	}
	publishState(pluginapi.WebSurfaceStateResponse{
		Mode: "browser", MountSeq: 1, ActiveID: "t1", Tabs: baseTabs,
		Approvals: []pluginapi.WebSurfaceApprovalView{{
			ApprovalID: "apr-1", Origin: "https://auth.example", Kind: "navigate",
			Title: "Allow cross-origin navigation?", AllowAlways: true,
		}},
		Inspect: &pluginapi.BrowserInspectCaptureView{Selector: "#hero", Tag: "section"},
		Wall:    &pluginapi.BrowserWallInfo{Reason: "captcha", Hint: "Manual sign-in required"},
	})
	waitNativeCond(t, tt, wake, func() bool {
		return tt.HasText("Home") && tt.HasText("Allow cross-origin navigation?") && tt.HasText("#hero") &&
			tt.HasText("Manual sign-in required") && tt.HasText(locales.BrowserWebViewUnavailable())
	}, "active tab, approval bar, wall, and inspect dock")

	// 校验 LiveWebView 已按 (browser, pluginID, sessID, t1, sid, seq=1) 查询。
	mu.Lock()
	queriedT1 := false
	for _, ml := range liveQueries {
		if ml.Mode == "browser" && ml.PluginID == pluginID && ml.SessionID == sessID && ml.ResourceID == "t1" {
			queriedT1 = true
		}
	}
	mu.Unlock()
	if !queriedT1 {
		t.Fatalf("expected LiveWebView(browser, %s, %s, t1) query, got %+v", pluginID, sessID, liveQueries)
	}

	// 工具栏导航、标签页与动作按钮验证。
	wsClick(t, tt, locales.BrowserBack())
	wsClick(t, tt, locales.BrowserForward())
	wsClick(t, tt, locales.BrowserReload())
	wsClick(t, tt, "Docs")
	wsClickLastAccess(t, tt, locales.BrowserCloseTab())
	wsClick(t, tt, locales.BrowserNewTab())
	wsClick(t, tt, locales.BrowserBookmarkAdd())
	wsClick(t, tt, locales.BrowserViewportLabel())
	waitNativeCond(t, tt, wake, func() bool {
		return tt.HasText(locales.BrowserViewportMobile())
	}, "viewport preset bar open")
	wsClick(t, tt, locales.BrowserViewportMobile())
	wsClick(t, tt, locales.BrowserInspect())
	wsClick(t, tt, locales.BrowserDevTools())
	wsClick(t, tt, locales.BrowserOpenExternal())
	wsClick(t, tt, locales.BrowserCmdOpenSettings())

	// 跨源审批条：单次允许、永久允许、拒绝。
	wsClick(t, tt, locales.ApprovalAllowOnce())
	wsClick(t, tt, locales.ApprovalAllowAlways())
	wsClick(t, tt, locales.ApprovalDeny())

	// 元素检视发送（触发宿主副作用）与关闭。
	wsClick(t, tt, locales.BrowserInspectSendToAgent())
	wsClick(t, tt, locales.BrowserInspectCancel())

	// 工具栏地址栏提交（newTab 留空）。
	wsFocusTypeEnter(t, tt, locales.BrowserAddressPlaceholder(), "/settings", false)

	waitNativeCond(t, tt, wake, func() bool {
		return hasNav("back", "t1") &&
			hasNav("forward", "t1") &&
			hasNav("reload", "t1") &&
			hasNav("switch_tab", "t2") &&
			hasNav("close_tab", "t2") &&
			hasNav("new_tab", "") &&
			hasAction("toggle_bookmark", func(r pluginapi.WebSurfaceActionRequest) bool {
				return r.Params["url"] == "https://app.local" && isHostGestureTokenHex(r.GestureToken)
			}) &&
			hasAction("set_viewport", func(r pluginapi.WebSurfaceActionRequest) bool { return r.Params["preset"] == "mobile" }) &&
			hasAction("toggle_inspect", nil) &&
			hasAction("open_devtools", nil) &&
			hasAction("open_external", func(r pluginapi.WebSurfaceActionRequest) bool { return r.Params["url"] == "https://app.local" }) &&
			hasAction("open_settings", nil) &&
			hasAction("approve_origin", func(r pluginapi.WebSurfaceActionRequest) bool {
				return r.ResourceID == "apr-1" && r.Params["origin"] == "https://auth.example" && r.Params["always"] == ""
			}) &&
			hasAction("approve_origin", func(r pluginapi.WebSurfaceActionRequest) bool {
				return r.ResourceID == "apr-1" && r.Params["always"] == "true"
			}) &&
			hasAction("deny_approval", func(r pluginapi.WebSurfaceActionRequest) bool { return r.ResourceID == "apr-1" }) &&
			hasAction("inspect_send", nil) &&
			hasAction("inspect_dismiss", nil) &&
			hasAction("omnibox", func(r pluginapi.WebSurfaceActionRequest) bool {
				return strings.Contains(r.Text, "/settings") && r.Params["newTab"] == "" && isHostGestureTokenHex(r.GestureToken)
			}) &&
			settingsHit.Load() >= 1
	}, "browser toolbar, approvals, inspect, and omnibox RPCs")

	mu.Lock()
	gotSection := settingsSection
	mu.Unlock()
	if gotSection != "browser" {
		t.Fatalf("expected OpenSettings to receive mode \"browser\", got %q", gotSection)
	}

	// 核验 inspect_send 返回的宿主副作用（草稿 + 附件 + 外链 + 通知）。
	waitNativeCond(t, tt, wake, func() bool {
		mu.Lock()
		defer mu.Unlock()
		var gotDraft, gotOpen, gotNotify bool
		for _, a := range hostActions {
			switch a.Action.Kind {
			case uischema.HostActionDraftInSession:
				if a.Action.Payload["text"] == "Inspect `#hero` section" {
					gotDraft = true
				}
			case uischema.HostActionOpenExternal:
				if a.Action.Target == "https://example.com/inspect" {
					gotOpen = true
				}
			case uischema.HostActionNotify:
				if a.Action.Payload["title"] == "sent_to_chat" {
					gotNotify = true
				}
			}
		}
		return gotDraft && gotOpen && gotNotify
	}, "inspect_send host action effects")

	// 3. Loading=true 时点击 reload 自动转为 stop；并显示加载占位。
	loadingTabs := []pluginapi.BrowserTabView{{
		ID: "t1", Title: "Home", URL: "https://app.local", ActiveForUser: true, Loading: true,
		Viewport: pluginapi.BrowserViewportSpec{Preset: "mobile", Width: 390, Height: 600},
	}}
	publishState(pluginapi.WebSurfaceStateResponse{Mode: "browser", MountSeq: 1, ActiveID: "t1", Tabs: loadingTabs})
	waitNativeCond(t, tt, wake, func() bool {
		return tt.HasText(locales.CommonLoading())
	}, "loading state placeholder")
	wsClick(t, tt, locales.BrowserReload())
	waitNativeCond(t, tt, wake, func() bool { return hasNav("stop", "t1") }, "reload switches to stop while loading")

	// 4. 崩溃态与恢复按钮。
	publishState(pluginapi.WebSurfaceStateResponse{
		Mode: "browser", MountSeq: 1, ActiveID: "t1", Tabs: baseTabs, Notice: "WebView process crashed",
	})
	waitNativeCond(t, tt, wake, func() bool {
		return tt.HasText(locales.BrowserCrashReload())
	}, "crash recovery button")
	wsClick(t, tt, locales.BrowserCrashReload())
	waitNativeCond(t, tt, wake, func() bool { return hasAction("recover_crash", nil) }, "recover_crash action")

	// 5. AgentLock 接管停止按钮。
	publishState(pluginapi.WebSurfaceStateResponse{
		Mode: "browser", MountSeq: 1, ActiveID: "t1", Tabs: baseTabs,
		AgentLock: &pluginapi.BrowserAgentLockView{Locked: true, TabID: "t1"},
	})
	waitNativeCond(t, tt, wake, func() bool {
		return tt.HasText(locales.CommonStop())
	}, "agent lock stop takeover button")
	wsClick(t, tt, locales.CommonStop())
	waitNativeCond(t, tt, wake, func() bool { return hasAction("stop_takeover", nil) }, "stop_takeover action")

	// 6. 窗口失活触发 web_surface.sync_mount focused=false。
	tt.SetWindowActive(false)
	tt.Frame()
	waitNativeCond(t, tt, wake, func() bool {
		return hasRPC(pluginapi.WebSurfaceRPCSyncMount, func(raw json.RawMessage) bool {
			var req pluginapi.WebSurfaceSyncMountRequest
			return json.Unmarshal(raw, &req) == nil && req.Visible && !req.Focused
		})
	}, "sync_mount focused=false on window deactivate")

	assertNativeNoReactiveIssues(t, tt)
	tt.Close()
}

func TestWebSurfacePreviewToolCardAndPanel(t *testing.T) {
	const (
		pluginID = "com.demo.custom-preview"
		cardSlot = "preview-card"
		paneSlot = "preview-pane"
		sessID   = "sess-preview-1"
		snapID   = "snap-demo-1"
	)

	t.Run("pending_streaming_toolcard_does_not_mount_webview", func(t *testing.T) {
		var liveCalls atomic.Int64
		rt := newFakeRuntime()
		mgr := NewManager(ManagerConfig{Runtime: rt})
		t.Cleanup(mgr.Close)
		RegisterWebSurfaceNativeView(mgr, WebSurfaceDeps{
			LiveWebView: func(_, _, _, _, _ string, _ uint64) *mygo.WebView {
				liveCalls.Add(1)
				return new(mygo.WebView)
			},
		})
		entries := []ExternalSlotEntry{{
			PluginID: pluginID, DisplayName: "Custom Preview", Generation: "g1",
			Slot: pluginapi.UISlotDecl{
				ID: cardSlot, Kind: pluginapi.UISlotToolCard, Title: "Preview",
				Presentation: pluginapi.PresentationHostNative, NativeView: pluginapi.NativeViewWebSurface,
				Tools: []string{"render_preview"},
			},
		}}
		adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
			Manager:   mgr,
			CatalogFn: func() []ExternalSlotEntry { return entries },
		})

		palSig := ui.NewSignal(makeNativeRichPalette(false))
		tt := ui.NewTester(func() {
			theme.Bind(palSig)
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				adapter.BuildToolCard(locales.Messages{}, stateplugins.ToolCardReq{
					SessionID: sessID, CallID: "call-stream-1", ToolName: "render_preview",
					Pending: true, Done: false, Width: 560,
				})
			})
		}, 640, 480)
		t.Cleanup(tt.Close)
		tt.Frame()

		if !tt.HasText(locales.PreviewWebDraftBadge()) {
			t.Fatalf("expected streaming draft badge %q (texts=%q)", locales.PreviewWebDraftBadge(), tt.Texts())
		}
		if liveCalls.Load() != 0 {
			t.Fatalf("streaming preview card must not call LiveWebView, got %d", liveCalls.Load())
		}
		assertNativeNoReactiveIssues(t, tt)
	})

	t.Run("active_toolcard_poster_blur_panel_and_tweaks", func(t *testing.T) {
		wake := make(chan struct{}, 64)
		var (
			mu         sync.Mutex
			rpcs       []wsRPCLog
			tweaksReqs []pluginapi.WebSurfaceTweaksRequest
			liveCalls  atomic.Int64
			posterHits atomic.Int64
			appBlurred atomic.Bool
		)
		poster := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 8, 8)))

		art := pluginapi.PreviewArtifactView{
			SnapshotID: snapID,
			Title:      "Wave Sim",
			Height:     360,
			Tweak: &pluginapi.PreviewTweakSchema{
				Groups: []pluginapi.PreviewTweakGroup{{
					Title: "Controls",
					Controls: []pluginapi.PreviewTweakControl{
						{Key: "wireframe", Label: "Wireframe", Type: "toggle", Value: false},
						{Key: "speed", Label: "Speed", Type: "slider", Value: float64(1), Min: 0, Max: 10},
						{Key: "theme", Label: "Theme", Type: "select", Value: "day", Options: []pluginapi.PreviewTweakOption{
							{Label: "Day", Value: "day"}, {Label: "Night", Value: "night"},
						}},
						{Key: "caption", Label: "Caption", Type: "text", Value: "Hello"},
					},
				}},
			},
		}
		curState := pluginapi.WebSurfaceStateResponse{
			Mode: "preview", MountSeq: 1, ActiveID: snapID, Artifacts: []pluginapi.PreviewArtifactView{art},
		}

		rt := newFakeRuntime()
		rt.rpcFn = func(pid string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
			mu.Lock()
			rpcs = append(rpcs, wsRPCLog{PluginID: pid, Method: req.Method, Surface: req.SurfaceID, Args: req.Args})
			stCopy := curState
			if req.Method == pluginapi.WebSurfaceRPCTweaks {
				var tr pluginapi.WebSurfaceTweaksRequest
				if json.Unmarshal(req.Args, &tr) == nil {
					tweaksReqs = append(tweaksReqs, tr)
				}
			}
			mu.Unlock()
			defer wsSignalWake(wake)

			switch req.Method {
			case pluginapi.WebSurfaceRPCSyncMount:
				return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, pluginapi.WebSurfaceSyncMountResponse{OK: true, MountSeq: 1})}, nil
			case pluginapi.WebSurfaceRPCState:
				return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, stCopy)}, nil
			default:
				return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, pluginapi.WebSurfaceActionResponse{OK: true})}, nil
			}
		}

		mgr := NewManager(ManagerConfig{Runtime: rt})
		t.Cleanup(mgr.Close)
		RegisterWebSurfaceNativeView(mgr, WebSurfaceDeps{
			SyncMount: func(_, _ string, _ bool, minSeq uint64, _ string, _ bool, _ func(mygo.WebViewOptions) *mygo.WebView) (uint64, bool) {
				return max(minSeq, 1), false
			},
			LiveWebView: func(mode, pid, sID, resID, _ string, _ uint64) *mygo.WebView {
				if mode == "preview" && pid == pluginID && sID == sessID && resID == snapID {
					liveCalls.Add(1)
					wsSignalWake(wake)
				}
				return nil
			},
			PosterBitmap: func(pid, id string) *ui.Bitmap {
				if pid == pluginID && id == snapID {
					posterHits.Add(1)
					return poster
				}
				return nil
			},
			IsAppBlurred: func() bool { return appBlurred.Load() },
		})

		entries := []ExternalSlotEntry{{
			PluginID: pluginID, DisplayName: "Custom Preview", Generation: "g1",
			Slot: pluginapi.UISlotDecl{
				ID: cardSlot, Kind: pluginapi.UISlotToolCard, Title: "Preview",
				Presentation: pluginapi.PresentationHostNative, NativeView: pluginapi.NativeViewWebSurface,
				Tools: []string{"render_preview"},
			},
		}}
		adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
			Manager:   mgr,
			CatalogFn: func() []ExternalSlotEntry { return entries },
		})

		sid := externalSlotKey(pluginID, cardSlot) + ":call-1"
		palSig := ui.NewSignal(makeNativeRichPalette(false))
		tt := ui.NewTester(func() {
			theme.Bind(palSig)
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				adapter.BuildToolCard(locales.Messages{}, stateplugins.ToolCardReq{
					SessionID: sessID, CallID: "call-1", ToolName: "render_preview",
					Pending: false, Done: true, Width: 560,
					Details: json.RawMessage(`{"mode":"preview","snapshotId":"snap-demo-1"}`),
				})
			})
		}, 680, 760)
		t.Cleanup(tt.Close)

		hasAct := func(id string) bool {
			mu.Lock()
			defer mu.Unlock()
			for _, r := range rpcs {
				if r.Method == pluginapi.WebSurfaceRPCAction {
					var req pluginapi.WebSurfaceActionRequest
					if json.Unmarshal(r.Args, &req) == nil && req.ActionID == id && isHostGestureTokenHex(req.GestureToken) {
						return true
					}
				}
			}
			return false
		}

		// 1. 初始未激活时显示海报并尝试查询 LiveWebView，点击海报发送 activate。
		waitNativeCond(t, tt, wake, func() bool {
			return tt.HasText(locales.PreviewWebClickToActivate()) && liveCalls.Load() >= 1 && posterHits.Load() >= 1
		}, "preview poster fallback")
		wsClick(t, tt, locales.PreviewWebClickToActivate())
		waitNativeCond(t, tt, wake, func() bool { return hasAct("activate") }, "preview activate action")

		// 2. 失焦时退回海报并显示暂停提示，且失焦期间不查询 LiveWebView。
		beforeBlur := liveCalls.Load()
		appBlurred.Store(true)
		dispatchTestNativeEvent(t, mgr, pluginID, sid, "web_surface.updated", curState)
		waitNativeCond(t, tt, wake, func() bool {
			return tt.HasText(locales.PreviewWebPausedBlur())
		}, "preview blur fallback")
		if liveCalls.Load() != beforeBlur {
			t.Fatalf("blurred preview must not query LiveWebView (before=%d after=%d)", beforeBlur, liveCalls.Load())
		}
		appBlurred.Store(false)

		// 4. 复制与移入面板、面板退回聊天。
		dispatchTestNativeEvent(t, mgr, pluginID, sid, "web_surface.updated", curState)
		waitNativeCond(t, tt, wake, func() bool {
			return tt.HasText(locales.PreviewWebMoveToPanel())
		}, "preview header controls")
		wsClick(t, tt, locales.PreviewWebCopyFullPage())
		wsClick(t, tt, locales.PreviewWebMoveToPanel())
		waitNativeCond(t, tt, wake, func() bool {
			return hasAct("capture_copy") && hasAct("move_to_panel")
		}, "capture_copy and move_to_panel actions")

		inPanelArt := art
		inPanelArt.InPanel = true
		movedState := pluginapi.WebSurfaceStateResponse{
			Mode: "preview", MountSeq: 1, ActiveID: snapID, Artifacts: []pluginapi.PreviewArtifactView{inPanelArt},
		}
		dispatchTestNativeEvent(t, mgr, pluginID, sid, "web_surface.updated", movedState)
		waitNativeCond(t, tt, wake, func() bool {
			return tt.HasText(locales.PreviewWebReturnToChat())
		}, "moved-to-panel return button")
		wsClick(t, tt, locales.PreviewWebReturnToChat())
		waitNativeCond(t, tt, wake, func() bool { return hasAct("return_from_panel") }, "return_from_panel action")

		// 5. 切回卡片并展开调参面板，触发 toggle/select/text/send/reset。
		dispatchTestNativeEvent(t, mgr, pluginID, sid, "web_surface.updated", curState)
		waitNativeCond(t, tt, wake, func() bool {
			return tt.HasText(locales.PreviewWebTweakToggle())
		}, "tweak toggle button")
		wsClick(t, tt, locales.PreviewWebTweakToggle())
		waitNativeCond(t, tt, wake, func() bool {
			return tt.HasText("Night") && hasAct("toggle_tweaks")
		}, "tweak bar expanded")

		wsClickLastAccess(t, tt, "Wireframe")
		wsClick(t, tt, "Night")
		wsClickLastAccess(t, tt, "Caption")
		tt.Type("!")
		tt.Frame()
		wsClick(t, tt, locales.PreviewWebTweakSend())
		wsClick(t, tt, locales.PreviewWebTweakReset())

		waitNativeCond(t, tt, wake, func() bool {
			mu.Lock()
			defer mu.Unlock()
			var gotEdit, gotSend, gotReset bool
			for _, tr := range tweaksReqs {
				if tr.ResourceID != snapID {
					continue
				}
				if tr.Reset {
					gotReset = true
				} else if tr.Send {
					if tr.Values["wireframe"] == true && tr.Values["theme"] == "night" {
						gotSend = true
					}
				} else if tr.Values["theme"] == "night" {
					gotEdit = true
				}
			}
			return gotEdit && gotSend && gotReset
		}, "preview tweaks edit, send, and reset RPCs")

		assertNativeNoReactiveIssues(t, tt)
	})

	t.Run("preview_panel_empty_live_and_cleanup_panel_tab", func(t *testing.T) {
		wake := make(chan struct{}, 32)
		var panelLiveCalls atomic.Int64
		rt := newFakeRuntime()
		rt.rpcFn = func(_ string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
			defer wsSignalWake(wake)
			switch req.Method {
			case pluginapi.WebSurfaceRPCSyncMount:
				return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, pluginapi.WebSurfaceSyncMountResponse{OK: true, MountSeq: 1})}, nil
			case pluginapi.WebSurfaceRPCState:
				return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, pluginapi.WebSurfaceStateResponse{
					Mode: "preview", MountSeq: 1, Artifacts: []pluginapi.PreviewArtifactView{},
				})}, nil
			default:
				return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, pluginapi.WebSurfaceActionResponse{OK: true})}, nil
			}
		}

		mgr := NewManager(ManagerConfig{Runtime: rt})
		t.Cleanup(mgr.Close)
		RegisterWebSurfaceNativeView(mgr, WebSurfaceDeps{
			LiveWebView: func(mode, _, _, resID, _ string, _ uint64) *mygo.WebView {
				if mode == "preview" && resID == snapID {
					panelLiveCalls.Add(1)
					wsSignalWake(wake)
				}
				return nil
			},
		})
		entries := []ExternalSlotEntry{{
			PluginID: pluginID, DisplayName: "Custom Preview", Generation: "g1",
			Slot: pluginapi.UISlotDecl{
				ID: paneSlot, Kind: pluginapi.UISlotPanel, Title: "Preview Panel",
				Presentation: pluginapi.PresentationHostNative, NativeView: pluginapi.NativeViewWebSurface,
			},
		}}
		adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
			Manager:   mgr,
			CatalogFn: func() []ExternalSlotEntry { return entries },
		})

		kind := externalSlotKey(pluginID, paneSlot)
		sid := panelSurfaceID(kind, 11, false)
		palSig := ui.NewSignal(makeNativeRichPalette(false))
		tt := ui.NewTester(func() {
			theme.Bind(palSig)
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				adapter.BuildPanelBody(locales.Messages{}, stateplugins.PanelBodyReq{
					TabID: 11, Kind: kind, Shown: true, SessionID: sessID, PanelW: 720, PanelH: 600,
				})
			})
		}, 720, 600)
		t.Cleanup(tt.Close)

		waitNativeCond(t, tt, wake, func() bool {
			return tt.HasText(locales.PreviewWebPanelDesc())
		}, "preview panel empty state")

		dispatchTestNativeEvent(t, mgr, pluginID, sid, "web_surface.updated", pluginapi.WebSurfaceStateResponse{
			Mode: "preview", MountSeq: 1, ActiveID: snapID,
			Artifacts: []pluginapi.PreviewArtifactView{{SnapshotID: snapID, Title: "Panel Art", InPanel: true}},
		})
		waitNativeCond(t, tt, wake, func() bool {
			return tt.HasText(locales.PreviewWebReturnToChat()) && panelLiveCalls.Load() >= 1
		}, "preview panel active artifact, LiveWebView query, and return button")

		assertNativeNoReactiveIssues(t, tt)

		adapter.CleanupPanelTab(11, kind)
		unmounted := rt.unmountSurfaceIDs()
		found := false
		for _, id := range unmounted {
			if id == sid {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("CleanupPanelTab should trigger UnmountNativeView for %q, got unmounts=%v", sid, unmounted)
		}
	})

	t.Run("bind_mounted_tracks_mount_and_cleanup_lifecycle", func(t *testing.T) {
		var logs []wsMountLog
		vm := &webSurfaceVM{
			h: richAsyncHost{nvCtx: NativeViewContext{PluginID: pluginID, SessionID: sessID}},
			deps: WebSurfaceDeps{
				SetMounted: func(mode, pid, sID, resID string, mounted bool) {
					logs = append(logs, wsMountLog{Mode: mode, PluginID: pid, SessionID: sID, ResourceID: resID, Mounted: mounted})
				},
			},
		}
		tt := ui.NewTester(func() {
			vm.bindMounted("preview", snapID)
			ui.Text("mounted")
		}, 200, 100)
		tt.Frame()
		if len(logs) != 1 || !logs[0].Mounted || logs[0].Mode != "preview" || logs[0].ResourceID != snapID {
			t.Fatalf("expected SetMounted(..., true) on mount, got %+v", logs)
		}
		assertNativeNoReactiveIssues(t, tt)
		tt.Close()
		if len(logs) != 2 || logs[1].Mounted || logs[1].ResourceID != snapID {
			t.Fatalf("expected SetMounted(..., false) on unmount, got %+v", logs)
		}
	})
}

func TestWebSurfaceMountSeqStaleCallbacksDiscarded(t *testing.T) {
	const (
		pluginID = "com.demo.popout-browser"
		slotID   = "popout-pane"
		sessID   = "sess-popout-1"
	)
	kind := externalSlotKey(pluginID, slotID)
	sid := panelSurfaceID(kind, 3, false)

	wake := make(chan struct{}, 64)
	staleStateStarted := make(chan struct{})
	releaseStaleState := make(chan struct{})
	staleActStarted := make(chan struct{})
	releaseStaleAct := make(chan struct{})
	staleStateDone := make(chan struct{})
	staleActDone := make(chan struct{})

	var (
		mu          sync.Mutex
		syncSeqs    []uint64
		hostActions []wsHostActionLog
		curMountSeq atomic.Uint64
		state1Once  sync.Once
		act1Once    sync.Once
	)
	curMountSeq.Store(1)

	rt := newFakeRuntime()
	rt.rpcFn = func(_ string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
		switch req.Method {
		case pluginapi.WebSurfaceRPCSyncMount:
			var sr pluginapi.WebSurfaceSyncMountRequest
			_ = json.Unmarshal(req.Args, &sr)
			mu.Lock()
			syncSeqs = append(syncSeqs, sr.MountSeq)
			mu.Unlock()
			wsSignalWake(wake)
			return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, pluginapi.WebSurfaceSyncMountResponse{
				OK: true, MountSeq: sr.MountSeq,
			})}, nil

		case pluginapi.WebSurfaceRPCState:
			var sr pluginapi.WebSurfaceStateRequest
			_ = json.Unmarshal(req.Args, &sr)
			if sr.MountSeq == 1 {
				// 首次加载立即返回初始 browser 状态以展示触发按钮；第二次 seq=1 加载阻塞模拟在途旧回调。
				first := false
				state1Once.Do(func() { first = true })
				if first {
					wsSignalWake(wake)
					return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, pluginapi.WebSurfaceStateResponse{
						Mode: "browser", MountSeq: 1, ActiveID: "t-old",
						Tabs: []pluginapi.BrowserTabView{{ID: "t-old", Title: "Old Tab", URL: "https://old.local"}},
					})}, nil
				}
				close(staleStateStarted)
				<-releaseStaleState
				defer func() {
					close(staleStateDone)
					wsSignalWake(wake)
				}()
				return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, pluginapi.WebSurfaceStateResponse{
					Mode: "browser", MountSeq: 1, ActiveID: "t-stale",
					Tabs: []pluginapi.BrowserTabView{{ID: "t-stale", Title: "STALE_STATE_TAB", URL: "https://stale.local"}},
				})}, nil
			}
			wsSignalWake(wake)
			return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, pluginapi.WebSurfaceStateResponse{
				Mode: "browser", MountSeq: sr.MountSeq, ActiveID: "t-fresh",
				Tabs: []pluginapi.BrowserTabView{{ID: "t-fresh", Title: "FRESH_POPOUT_TAB", URL: "https://fresh.local"}},
			})}, nil

		case pluginapi.WebSurfaceRPCAction:
			var ar pluginapi.WebSurfaceActionRequest
			_ = json.Unmarshal(req.Args, &ar)
			if ar.MountSeq == 1 {
				act1Once.Do(func() { close(staleActStarted) })
				<-releaseStaleAct
				defer func() {
					close(staleActDone)
					wsSignalWake(wake)
				}()
				return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, pluginapi.WebSurfaceActionResponse{
					OK: true, ActiveID: "t-stale-act", DraftText: "STALE_DRAFT", Message: "STALE_MSG",
				})}, nil
			}
			wsSignalWake(wake)
			return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, pluginapi.WebSurfaceActionResponse{
				OK: true, DraftText: "FRESH_DRAFT",
			})}, nil
		}
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"ok":true}`)}, nil
	}

	mgr := NewManager(ManagerConfig{
		Runtime: rt,
		HostActionFn: func(_ context.Context, pid string, act uischema.HostAction) (json.RawMessage, error) {
			mu.Lock()
			hostActions = append(hostActions, wsHostActionLog{PluginID: pid, Action: act})
			mu.Unlock()
			wsSignalWake(wake)
			return json.RawMessage(`{"ok":true}`), nil
		},
	})
	t.Cleanup(mgr.Close)

	var lastSeq atomic.Uint64
	RegisterWebSurfaceNativeView(mgr, WebSurfaceDeps{
		SyncMount: func(_, _ string, _ bool, minSeq uint64, _ string, _ bool, _ func(mygo.WebViewOptions) *mygo.WebView) (uint64, bool) {
			seq := max(curMountSeq.Load(), minSeq)
			prev := lastSeq.Swap(seq)
			return seq, prev != 0 && prev != seq
		},
	})

	entries := []ExternalSlotEntry{{
		PluginID: pluginID, DisplayName: "Popout Browser", Generation: "g1",
		Slot: pluginapi.UISlotDecl{
			ID: slotID, Kind: pluginapi.UISlotPanel, Title: "Browser",
			Presentation: pluginapi.PresentationHostNative, NativeView: pluginapi.NativeViewWebSurface,
		},
	}}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		CatalogFn: func() []ExternalSlotEntry { return entries },
	})

	palSig := ui.NewSignal(makeNativeRichPalette(false))
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			adapter.BuildPanelBody(locales.Messages{}, stateplugins.PanelBodyReq{
				TabID: 3, Kind: kind, Shown: true, SessionID: sessID, WindowID: "win-1", PanelW: 800, PanelH: 600,
			})
		})
	}, 800, 600)
	t.Cleanup(tt.Close)

	// 等待初始 MountSeq=1 状态渲染完成。
	waitNativeCond(t, tt, wake, func() bool {
		return tt.HasText("Old Tab")
	}, "initial MountSeq=1 tab")

	// 在 MountSeq=1 下发起在途 state 刷新与在途 action（均卡在通道上）。
	dispatchTestNativeEvent(t, mgr, pluginID, sid, "web_surface.refresh", map[string]any{"refresh": true})
	tt.Frame()
	wsClick(t, tt, locales.BrowserDevTools())
	waitNativeCond(t, tt, wake, func() bool {
		select {
		case <-staleStateStarted:
		default:
			return false
		}
		select {
		case <-staleActStarted:
			return true
		default:
			return false
		}
	}, "stale MountSeq=1 RPCs in flight")

	// 模拟弹出副窗/移窗：MountSeq 递增至 2 并通知 UI 同步挂载。
	curMountSeq.Store(2)
	mgr.invalidate()
	waitNativeCond(t, tt, wake, func() bool {
		mu.Lock()
		gotSeq2 := false
		for _, seq := range syncSeqs {
			if seq == 2 {
				gotSeq2 = true
			}
		}
		mu.Unlock()
		return gotSeq2 && tt.HasText("FRESH_POPOUT_TAB")
	}, "popout MountSeq=2 sync_mount and fresh state")

	// 放行在途的 MountSeq=1 旧 state 与旧 action 响应，断言状态与宿主副作用均被丢弃。
	close(releaseStaleState)
	close(releaseStaleAct)
	<-staleStateDone
	<-staleActDone
	// 发起一个 MountSeq=2 动作，确保新世代回调正常落盘并顺带刷过 UI 事件队列。
	wsClick(t, tt, locales.BrowserDevTools())
	waitNativeCond(t, tt, wake, func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, a := range hostActions {
			if a.Action.Kind == uischema.HostActionDraftInSession && a.Action.Payload["text"] == "FRESH_DRAFT" {
				return true
			}
		}
		return false
	}, "fresh MountSeq=2 action applied")

	if !tt.HasText("FRESH_POPOUT_TAB") || tt.HasText("STALE_STATE_TAB") {
		t.Fatalf("stale MountSeq=1 state leaked into UI: texts=%q", tt.Texts())
	}
	mu.Lock()
	for _, a := range hostActions {
		if txt, _ := a.Action.Payload["text"].(string); txt == "STALE_DRAFT" {
			mu.Unlock()
			t.Fatalf("stale MountSeq=1 draft effect must be discarded, got %+v", a)
		}
		if title, _ := a.Action.Payload["title"].(string); title == "STALE_MSG" {
			mu.Unlock()
			t.Fatalf("stale MountSeq=1 notify effect must be discarded, got %+v", a)
		}
	}
	mu.Unlock()

	assertNativeNoReactiveIssues(t, tt)
}

func TestWebSurfaceNonFirstViewMountSeqAndPopoutUnmount(t *testing.T) {
	const (
		pluginID = "com.demo.second-web"
		slotID   = "panel-web"
		sessID   = "sess-seq-1"
	)
	kind := externalSlotKey(pluginID, slotID)
	sid := panelSurfaceID(kind, 9, false)
	wake := make(chan struct{}, 32)

	var (
		mu          sync.Mutex
		seenMinSeqs []uint64
		rpcSeqs     []uint64
		bridgeSeq   atomic.Uint64
	)
	// 模拟桌面桥接按 (lease, surfaceID) 从 1 起算，而 Manager 已挂载过其它原生视图（mountSeq=1），本视图应拿到 MountSeq=2。
	bridgeSeq.Store(1)

	rt := newFakeRuntime()
	rt.rpcFn = func(_ string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
		defer wsSignalWake(wake)
		switch req.Method {
		case pluginapi.WebSurfaceRPCSyncMount:
			var sr pluginapi.WebSurfaceSyncMountRequest
			_ = json.Unmarshal(req.Args, &sr)
			mu.Lock()
			rpcSeqs = append(rpcSeqs, sr.MountSeq)
			mu.Unlock()
			return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, pluginapi.WebSurfaceSyncMountResponse{
				OK: true, MountSeq: sr.MountSeq,
			})}, nil
		case pluginapi.WebSurfaceRPCState:
			var sr pluginapi.WebSurfaceStateRequest
			_ = json.Unmarshal(req.Args, &sr)
			mu.Lock()
			rpcSeqs = append(rpcSeqs, sr.MountSeq)
			mu.Unlock()
			return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, pluginapi.WebSurfaceStateResponse{
				Mode: "preview", MountSeq: sr.MountSeq, ActiveID: "snap-seq",
				Artifacts: []pluginapi.PreviewArtifactView{{SnapshotID: "snap-seq", Title: "Seq Art", InPanel: true}},
			})}, nil
		}
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"ok":true}`)}, nil
	}

	mgr := NewManager(ManagerConfig{Runtime: rt})
	t.Cleanup(mgr.Close)

	// 先挂载一个无关原生视图，使 Manager.st.mountSeq 推进至 1，随后 web_surface 将获得 MountUI(MountSeq=2)。
	priorSeq, ok := mgr.EnsureNativeViewMounted(NativeViewContext{
		PluginID: "com.demo.other", SurfaceID: "prior-surface", SlotID: "prior",
		Slot: pluginapi.UISlotPanel, Kind: pluginapi.NativeViewSummaryCard,
	})
	if !ok || priorSeq != 1 {
		t.Fatalf("expected prior native view mountSeq=1, got seq=%d ok=%v", priorSeq, ok)
	}

	RegisterWebSurfaceNativeView(mgr, WebSurfaceDeps{
		SyncMount: func(_, _ string, _ bool, minSeq uint64, _ string, _ bool, _ func(mygo.WebViewOptions) *mygo.WebView) (uint64, bool) {
			mu.Lock()
			seenMinSeqs = append(seenMinSeqs, minSeq)
			mu.Unlock()
			cur := bridgeSeq.Load()
			return cur, cur > minSeq
		},
	})

	entries := []ExternalSlotEntry{{
		PluginID: pluginID, DisplayName: "Second Web", Generation: "g1",
		Slot: pluginapi.UISlotDecl{
			ID: slotID, Kind: pluginapi.UISlotPanel, Title: "Preview",
			Presentation: pluginapi.PresentationHostNative, NativeView: pluginapi.NativeViewWebSurface,
		},
	}}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		CatalogFn: func() []ExternalSlotEntry { return entries },
	})

	palSig := ui.NewSignal(makeNativeRichPalette(false))
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			adapter.BuildPanelBody(locales.Messages{}, stateplugins.PanelBodyReq{
				TabID: 9, Kind: kind, Shown: true, SessionID: sessID, WindowID: "win-main", PanelW: 720, PanelH: 560,
			})
		})
	}, 720, 560)
	t.Cleanup(tt.Close)

	waitNativeCond(t, tt, wake, func() bool {
		return tt.HasText("Seq Art")
	}, "non-first web_surface loaded with MountSeq >= 2")

	mu.Lock()
	if len(seenMinSeqs) == 0 || seenMinSeqs[0] != 2 {
		t.Fatalf("expected SyncMount to receive minMountSeq=2 from Manager, got %v", seenMinSeqs)
	}
	for _, seq := range rpcSeqs {
		if seq < 2 {
			t.Fatalf("all initial web_surface RPCs for non-first view must carry MountSeq >= 2, got %v", rpcSeqs)
		}
	}
	mu.Unlock()

	// 模拟弹出移窗使桥接返回 MountSeq=4，确认回写 Manager 且后续 CleanupPanelTab -> UnmountUI 携带 MountSeq=4。
	bridgeSeq.Store(4)
	mgr.invalidate()
	waitNativeCond(t, tt, wake, func() bool {
		return mgr.NativeViewMountSeq(sid) == 4
	}, "popout MountSeq=4 synced back to Manager")

	assertNativeNoReactiveIssues(t, tt)

	adapter.CleanupPanelTab(9, kind)
	rt.mu.Lock()
	var unmountSeq uint64
	for _, u := range rt.unmounts {
		if u.SurfaceID == sid {
			unmountSeq = u.MountSeq
		}
	}
	rt.mu.Unlock()
	if unmountSeq != 4 {
		t.Fatalf("expected CleanupPanelTab UnmountUI to carry latest MountSeq=4, got %d", unmountSeq)
	}
}

func TestWebSurfaceIncrementalBroadcastPreservesActiveArtifacts(t *testing.T) {
	const (
		pluginID = "com.demo.inc-preview"
		cardSlot = "inc-card"
		sessID   = "sess-inc-1"
		snapID   = "snap-inc-1"
	)
	wake := make(chan struct{}, 32)
	secondStateStarted := make(chan struct{})
	releaseSecondState := make(chan struct{})

	var (
		stateCalls atomic.Int32
		liveCalls  atomic.Int64
	)

	rt := newFakeRuntime()
	rt.rpcFn = func(_ string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
		switch req.Method {
		case pluginapi.WebSurfaceRPCSyncMount:
			wsSignalWake(wake)
			return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, pluginapi.WebSurfaceSyncMountResponse{OK: true, MountSeq: 1})}, nil
		case pluginapi.WebSurfaceRPCState:
			n := stateCalls.Add(1)
			if n == 1 {
				wsSignalWake(wake)
				return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, pluginapi.WebSurfaceStateResponse{
					Mode: "preview", MountSeq: 1, ActiveID: snapID,
					Artifacts: []pluginapi.PreviewArtifactView{{SnapshotID: snapID, Title: "Wave Sim v1", Height: 340}},
				})}, nil
			}
			if n == 2 {
				close(secondStateStarted)
				<-releaseSecondState
			}
			wsSignalWake(wake)
			return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, pluginapi.WebSurfaceStateResponse{
				Mode: "preview", MountSeq: 1, ActiveID: snapID,
				Artifacts: []pluginapi.PreviewArtifactView{{SnapshotID: snapID, Title: "Wave Sim v2", Height: 340}},
			})}, nil
		}
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"ok":true}`)}, nil
	}

	mgr := NewManager(ManagerConfig{Runtime: rt})
	t.Cleanup(mgr.Close)
	RegisterWebSurfaceNativeView(mgr, WebSurfaceDeps{
		LiveWebView: func(mode, _, _, resID, _ string, _ uint64) *mygo.WebView {
			if mode == "preview" && resID == snapID {
				liveCalls.Add(1)
			}
			return nil
		},
	})
	entries := []ExternalSlotEntry{{
		PluginID: pluginID, DisplayName: "Inc Preview", Generation: "g1",
		Slot: pluginapi.UISlotDecl{
			ID: cardSlot, Kind: pluginapi.UISlotToolCard, Title: "Preview",
			Presentation: pluginapi.PresentationHostNative, NativeView: pluginapi.NativeViewWebSurface,
			Tools: []string{"inc_preview"},
		},
	}}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		CatalogFn: func() []ExternalSlotEntry { return entries },
	})

	sid := externalSlotKey(pluginID, cardSlot) + ":call-inc"
	palSig := ui.NewSignal(makeNativeRichPalette(false))
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			adapter.BuildToolCard(locales.Messages{}, stateplugins.ToolCardReq{
				SessionID: sessID, CallID: "call-inc", ToolName: "inc_preview",
				Pending: false, Done: true, Width: 560,
				Details: json.RawMessage(`{"mode":"preview","snapshotId":"snap-inc-1"}`),
			})
		})
	}, 640, 520)
	t.Cleanup(tt.Close)

	waitNativeCond(t, tt, wake, func() bool {
		return tt.HasText("Wave Sim v1") && liveCalls.Load() >= 1
	}, "initial preview v1 rendered")

	// 推送含 mode:"preview" 与单数 artifact、但无 artifacts 数组的增量广播，验证异步刷新完成前绝不清零现场导致闪空态。
	dispatchTestNativeEvent(t, mgr, pluginID, sid, "web_surface.updated", map[string]any{
		"mode":       "preview",
		"reason":     "published",
		"snapshotId": snapID,
		"artifact":   pluginapi.PreviewArtifactView{SnapshotID: snapID, Title: "Wave Sim v2"},
		"refresh":    true,
	})
	waitNativeCond(t, tt, wake, func() bool {
		select {
		case <-secondStateStarted:
			return true
		default:
			return false
		}
	}, "incremental broadcast triggered async loadState")

	tt.Frame()
	if !tt.HasText("Wave Sim v1") || !tt.HasText(locales.PreviewWebClickToActivate()) {
		t.Fatalf("incremental broadcast must not clear active Artifacts before loadState returns (texts=%q)", tt.Texts())
	}

	close(releaseSecondState)
	waitNativeCond(t, tt, wake, func() bool {
		return tt.HasText("Wave Sim v2")
	}, "state refreshed to Wave Sim v2")

	assertNativeNoReactiveIssues(t, tt)
}

func TestWebSurfacePreviewTweakResetWaitsForBackendDefaults(t *testing.T) {
	const (
		pluginID = "com.demo.tweak-preview"
		cardSlot = "tweak-card"
		sessID   = "sess-tweak-1"
		snapID   = "snap-tweak-1"
	)
	wake := make(chan struct{}, 64)
	resetStarted := make(chan struct{})
	releaseReset := make(chan struct{})

	var (
		mu              sync.Mutex
		wireframeOn     = false
		themeVal        = "day"
		sentTweaks      []pluginapi.WebSurfaceTweaksRequest
		resetDone       atomic.Bool
		postResetStates atomic.Int32
	)
	buildState := func() pluginapi.WebSurfaceStateResponse {
		mu.Lock()
		wf, th := wireframeOn, themeVal
		mu.Unlock()
		return pluginapi.WebSurfaceStateResponse{
			Mode: "preview", MountSeq: 1, ActiveID: snapID, TweakOpen: true,
			Artifacts: []pluginapi.PreviewArtifactView{{
				SnapshotID: snapID, Title: "Tweak Lab", Height: 340,
				Tweak: &pluginapi.PreviewTweakSchema{
					Groups: []pluginapi.PreviewTweakGroup{{
						Title: "Params",
						Controls: []pluginapi.PreviewTweakControl{
							{Key: "wireframe", Label: "Wireframe", Type: "toggle", Value: wf},
							{Key: "theme", Label: "Theme", Type: "select", Value: th, Options: []pluginapi.PreviewTweakOption{
								{Label: "Day", Value: "day"}, {Label: "Night", Value: "night"},
							}},
						},
					}},
				},
			}},
		}
	}

	rt := newFakeRuntime()
	rt.rpcFn = func(_ string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
		defer wsSignalWake(wake)
		switch req.Method {
		case pluginapi.WebSurfaceRPCSyncMount:
			return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, pluginapi.WebSurfaceSyncMountResponse{OK: true, MountSeq: 1})}, nil
		case pluginapi.WebSurfaceRPCState:
			if resetDone.Load() {
				postResetStates.Add(1)
			}
			return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, buildState())}, nil
		case pluginapi.WebSurfaceRPCTweaks:
			var tr pluginapi.WebSurfaceTweaksRequest
			_ = json.Unmarshal(req.Args, &tr)
			if tr.Reset {
				close(resetStarted)
				<-releaseReset
				mu.Lock()
				wireframeOn, themeVal = false, "day"
				mu.Unlock()
				resetDone.Store(true)
				return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, pluginapi.WebSurfaceActionResponse{
					OK: true, Refresh: true, ActiveID: snapID,
				})}, nil
			}
			mu.Lock()
			if v, ok := tr.Values["wireframe"].(bool); ok {
				wireframeOn = v
			}
			if v, ok := tr.Values["theme"].(string); ok && v != "" {
				themeVal = v
			}
			if tr.Send {
				sentTweaks = append(sentTweaks, tr)
			}
			mu.Unlock()
			return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, pluginapi.WebSurfaceActionResponse{OK: true})}, nil
		}
		return pluginapi.UIRPCResponse{Result: wsMarshalJSON(t, pluginapi.WebSurfaceActionResponse{OK: true})}, nil
	}

	mgr := NewManager(ManagerConfig{Runtime: rt})
	t.Cleanup(mgr.Close)
	RegisterWebSurfaceNativeView(mgr, WebSurfaceDeps{})

	entries := []ExternalSlotEntry{{
		PluginID: pluginID, DisplayName: "Tweak Preview", Generation: "g1",
		Slot: pluginapi.UISlotDecl{
			ID: cardSlot, Kind: pluginapi.UISlotToolCard, Title: "Preview",
			Presentation: pluginapi.PresentationHostNative, NativeView: pluginapi.NativeViewWebSurface,
			Tools: []string{"tweak_preview"},
		},
	}}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		CatalogFn: func() []ExternalSlotEntry { return entries },
	})

	palSig := ui.NewSignal(makeNativeRichPalette(false))
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			adapter.BuildToolCard(locales.Messages{}, stateplugins.ToolCardReq{
				SessionID: sessID, CallID: "call-tweak", ToolName: "tweak_preview",
				Pending: false, Done: true, Width: 560,
				Details: json.RawMessage(`{"mode":"preview","snapshotId":"snap-tweak-1"}`),
			})
		})
	}, 680, 680)
	t.Cleanup(tt.Close)

	waitNativeCond(t, tt, wake, func() bool {
		return tt.HasText("Night") && tt.HasText(locales.PreviewWebTweakReset())
	}, "tweak bar rendered")

	// 先修改参数使后端状态变成 wireframe=true, theme="night"，再拉一次最新状态模拟后端已覆写 a.Tweak。
	wsClickLastAccess(t, tt, "Wireframe")
	wsClick(t, tt, "Night")
	waitNativeCond(t, tt, wake, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return wireframeOn && themeVal == "night"
	}, "tweaked values persisted on backend")

	sid := externalSlotKey(pluginID, cardSlot) + ":call-tweak"
	dispatchTestNativeEvent(t, mgr, pluginID, sid, "web_surface.refresh", map[string]any{"refresh": true})
	tt.Frame()

	// 点击 Reset（卡在通道上），放行后等待 Refresh 带回默认值，再点 Send 验证本地与控件已恢复默认值而非卡死旧值。
	wsClick(t, tt, locales.PreviewWebTweakReset())
	waitNativeCond(t, tt, wake, func() bool {
		select {
		case <-resetStarted:
			return true
		default:
			return false
		}
	}, "tweak reset RPC started")

	switchChecked := func(name string) bool {
		if a, ok := tt.AccessByRole(ui.RoleSwitch, name); ok {
			return a.Checked
		}
		return false
	}

	// 在 Reset RPC 完成前，本地控件应保持当前已修改状态，不提前用旧 a.Tweak 重建。
	tt.Frame()
	if !switchChecked("Wireframe") {
		t.Fatalf("tweak Reset must not prematurely clear/rebuild controls before Reset RPC completes")
	}

	close(releaseReset)
	// 等待后端恢复默认状态并经 Refresh -> loadState 刷新回 UI（Wireframe Switch 恢复未勾选）后再点击 Send。
	waitNativeCond(t, tt, wake, func() bool {
		return postResetStates.Load() >= 1 && !switchChecked("Wireframe")
	}, "UI tweak controls refreshed to defaults after Reset")

	wsClick(t, tt, locales.PreviewWebTweakSend())
	waitNativeCond(t, tt, wake, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(sentTweaks) >= 1
	}, "send after reset completed")

	mu.Lock()
	last := sentTweaks[len(sentTweaks)-1]
	mu.Unlock()
	if last.Values["wireframe"] != false || last.Values["theme"] != "day" {
		t.Fatalf("after Reset, tweak values must reflect defaults (false, day), got %+v", last.Values)
	}

	assertNativeNoReactiveIssues(t, tt)
}
