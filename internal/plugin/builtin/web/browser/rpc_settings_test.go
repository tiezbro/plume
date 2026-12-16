// rpc_settings_test.go 验证确定性外链接管（link.open）、slot.invoke、
// web_surface.* 全量强类型 RPC 与 MountSeq 过期拒绝、无旧表单文档的原生设置挂载、
// 斜杠命令（/open、/new-tab）、中英文切换及会话生命周期钩子清理。
package browser

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func callWebSurfaceRPC(
	t *testing.T,
	h *plugintest.Harness,
	surfaceID, method string,
	args any,
) (pluginapi.UIRPCResponse, error) {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal rpc args %s: %v", method, err)
	}
	return h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: surfaceID,
		Method:    method,
		Args:      raw,
	})
}

func TestLinkOpenAndSlotInvokeRPC(t *testing.T) {
	backend := newFakeBrowserBackend()
	var (
		actionMu sync.Mutex
		actions  []uischema.HostAction
	)

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allBrowserCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapBrowser, backend.capabilityHandler(t)),
		plugintest.WithHostActionHandler(func(_ context.Context, act uischema.HostAction) (json.RawMessage, error) {
			actionMu.Lock()
			actions = append(actions, act)
			actionMu.Unlock()
			return json.RawMessage(`{"ok":true}`), nil
		}),
	)

	// 1. in_app 路由（带真实手势令牌）：接管并触发 HostActionOpenPanel。
	respInApp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: LinkOpenerSlotID,
		Method:    rpcMethodLinkOpen,
		Args:      json.RawMessage(`{"url":"https://docs.example.com/guide","gestureToken":"gest-1"}`),
	})
	if err != nil {
		t.Fatalf("link.open in_app failed: %v", err)
	}
	var resInApp linkOpenRPCResult
	if err := json.Unmarshal(respInApp.Result, &resInApp); err != nil {
		t.Fatalf("decode link.open in_app: %v", err)
	}
	if !resInApp.Handled || resInApp.Error != "" || resInApp.TabID == "" {
		t.Fatalf("unexpected in_app result: %+v", resInApp)
	}
	actionMu.Lock()
	gotActions := len(actions)
	actionMu.Unlock()
	if gotActions != 1 || actions[0].Kind != uischema.HostActionOpenPanel || actions[0].Target != PanelSlotID {
		t.Fatalf("expected HostActionOpenPanel with gesture, got %+v", actions)
	}

	// 2. in_app 无手势令牌时不得伪造 HostActionOpenPanel。
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: LinkOpenerSlotID,
		Method:    rpcMethodLinkOpen,
		Args:      json.RawMessage(`{"url":"https://docs.example.com/no-gesture"}`),
	}); err != nil {
		t.Fatalf("link.open without gesture failed: %v", err)
	}
	actionMu.Lock()
	if len(actions) != 1 {
		t.Fatalf("must not invoke HostActionOpenPanel without gestureToken, got %d", len(actions))
	}
	actionMu.Unlock()

	// 3. external 路由返回 handled=false，允许宿主回退系统浏览器。
	respExt, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: LinkOpenerSlotID,
		Method:    rpcMethodLinkOpen,
		Args:      json.RawMessage(`{"url":"https://external.example.com","forceExternal":true}`),
	})
	if err != nil {
		t.Fatalf("link.open external failed: %v", err)
	}
	var resExt linkOpenRPCResult
	_ = json.Unmarshal(respExt.Result, &resExt)
	if resExt.Handled {
		t.Fatalf("expected handled=false for external route, got %+v", resExt)
	}

	// 4. blocked 危险协议返回 handled=true + error，严禁静默回退系统浏览器。
	respBlk, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: LinkOpenerSlotID,
		Method:    rpcMethodLinkOpen,
		Args:      json.RawMessage(`{"url":"javascript:alert(1)"}`),
	})
	if err != nil {
		t.Fatalf("link.open blocked failed: %v", err)
	}
	var resBlk linkOpenRPCResult
	_ = json.Unmarshal(respBlk.Result, &resBlk)
	if !resBlk.Handled || resBlk.Error == "" {
		t.Fatalf("expected handled=true with error for blocked scheme, got %+v", resBlk)
	}

	// 5. slot.invoke 切换标签并发送显式面板展开事件。
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: StartPaneSlotID,
		Method:    rpcMethodSlotInvoke,
		Args:      json.RawMessage(`{"tabId":"` + resInApp.TabID + `"}`),
	}); err != nil {
		t.Fatalf("slot.invoke failed: %v", err)
	}
	waitForPublishedEvent(t, h, "slot.invoke reveal", func(pub pluginapi.UIPublishBody) bool {
		return pub.Event == eventSurfaceUpdated && strings.Contains(string(pub.Payload), `"revealPanel":true`)
	})
}

func TestWebSurfaceRPCsAndMountSeq(t *testing.T) {
	backend := newFakeBrowserBackend()
	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allBrowserCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapBrowser, backend.capabilityHandler(t)),
	)

	surfaceID := "browser-surface-1"
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: surfaceID,
		SlotID:    PanelSlotID,
		Kind:      pluginapi.UISlotPanel,
		MountSeq:  2,
	}); err != nil {
		t.Fatalf("MountUI panel: %v", err)
	}

	// 1. sync_mount 主窗口 -> 弹出窗口迁移触发 ReloadNeeded=true；过期 MountSeq 被拒绝。
	sync1Raw, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCSyncMount, pluginapi.WebSurfaceSyncMountRequest{
		MountSeq: 2,
		WindowID: "main",
		Popout:   false,
		IsPanel:  true,
		Visible:  true,
		Focused:  true,
	})
	if err != nil {
		t.Fatalf("sync_mount #1: %v", err)
	}
	var sync1 pluginapi.WebSurfaceSyncMountResponse
	_ = json.Unmarshal(sync1Raw.Result, &sync1)
	if !sync1.OK || sync1.MountSeq != 2 {
		t.Fatalf("unexpected sync1: %+v", sync1)
	}

	sync2Raw, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCSyncMount, pluginapi.WebSurfaceSyncMountRequest{
		MountSeq: 3,
		WindowID: "popout-1",
		Popout:   true,
		IsPanel:  true,
		Visible:  true,
	})
	if err != nil {
		t.Fatalf("sync_mount #2 popout: %v", err)
	}
	var sync2 pluginapi.WebSurfaceSyncMountResponse
	_ = json.Unmarshal(sync2Raw.Result, &sync2)
	if !sync2.ReloadNeeded || sync2.MountSeq != 3 {
		t.Fatalf("expected ReloadNeeded=true on popout change, got %+v", sync2)
	}

	if _, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCSyncMount, pluginapi.WebSurfaceSyncMountRequest{
		MountSeq: 1,
		WindowID: "stale",
	}); err == nil {
		t.Fatal("expected stale sync_mount to be rejected")
	}

	// 2. web_surface.navigate（goto / search / new_tab / switch_tab / reload / stop / close_tab + stale 拒绝）。
	navGoto, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCNavigate, pluginapi.WebSurfaceNavigateRequest{
		MountSeq: 3,
		Op:       "goto",
		URL:      "https://example.com/start",
	})
	if err != nil {
		t.Fatalf("navigate goto: %v", err)
	}
	var gotoResp pluginapi.WebSurfaceActionResponse
	_ = json.Unmarshal(navGoto.Result, &gotoResp)
	if !gotoResp.OK || gotoResp.ActiveID == "" {
		t.Fatalf("unexpected goto response: %+v", gotoResp)
	}

	if _, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCNavigate, pluginapi.WebSurfaceNavigateRequest{
		MountSeq: 3,
		Op:       "search",
		Query:    "plume browser",
		NewTab:   true,
	}); err != nil {
		t.Fatalf("navigate search: %v", err)
	}
	if _, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCNavigate, pluginapi.WebSurfaceNavigateRequest{
		MountSeq: 3,
		Op:       "new_tab",
	}); err != nil {
		t.Fatalf("navigate new_tab: %v", err)
	}
	if _, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCNavigate, pluginapi.WebSurfaceNavigateRequest{
		MountSeq:   3,
		Op:         "reload",
		ResourceID: gotoResp.ActiveID,
	}); err != nil {
		t.Fatalf("navigate reload: %v", err)
	}
	if _, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCNavigate, pluginapi.WebSurfaceNavigateRequest{
		MountSeq:   3,
		Op:         "stop",
		ResourceID: gotoResp.ActiveID,
	}); err != nil {
		t.Fatalf("navigate stop: %v", err)
	}
	if _, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCNavigate, pluginapi.WebSurfaceNavigateRequest{
		MountSeq: 2,
		Op:       "reload",
	}); err == nil {
		t.Fatal("expected stale navigate MountSeq to be rejected")
	}

	// 3. web_surface.state 返回 Mode="browser"、Tabs 与 MountSeq=3，且拒绝过期 MountSeq。
	stateRaw, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCState, pluginapi.WebSurfaceStateRequest{
		MountSeq: 3,
	})
	if err != nil {
		t.Fatalf("web_surface.state: %v", err)
	}
	var stateResp pluginapi.WebSurfaceStateResponse
	_ = json.Unmarshal(stateRaw.Result, &stateResp)
	if stateResp.Mode != "browser" || stateResp.MountSeq != 3 || len(stateResp.Tabs) < 2 {
		t.Fatalf("unexpected state response: %+v", stateResp)
	}
	if _, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCState, pluginapi.WebSurfaceStateRequest{
		MountSeq: 1,
	}); err == nil {
		t.Fatal("expected stale state MountSeq to be rejected")
	}

	// 4. web_surface.action：Omnibox、书签、视口、审批条、元素检视捕获与 Markdown 发送、外部打开安全校验、崩溃恢复、停止接管与设置入口。
	if _, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCAction, pluginapi.WebSurfaceActionRequest{
		MountSeq: 3,
		ActionID: "omnibox",
		Text:     "golang slices package",
	}); err != nil {
		t.Fatalf("action omnibox search: %v", err)
	}
	if _, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCAction, pluginapi.WebSurfaceActionRequest{
		MountSeq: 3,
		ActionID: "omnibox",
		Text:     "javascript:void(0)",
	}); err == nil {
		t.Fatal("expected unsafe omnibox scheme to be rejected")
	}
	settingsCallsBefore := len(backend.settingsCalls)
	longBookmarkURL := "https://example.com/search?" + strings.Repeat("filter=alpha&", 24) + "page=1"
	toggledAdd, err := callBrowserBookmarksRPC(t, h, surfaceID, browserBookmarksRequest{
		Op: "toggle",
		Bookmark: &browserBookmark{
			Title: "Example Long Search",
			URL:   longBookmarkURL,
		},
	})
	if err != nil || len(toggledAdd.Bookmarks) != 1 || toggledAdd.Bookmarks[0].URL != longBookmarkURL || toggledAdd.Version == 0 {
		t.Fatalf("browser.bookmarks toggle add failed: %+v err=%v", toggledAdd, err)
	}
	listed, err := callBrowserBookmarksRPC(t, h, surfaceID, browserBookmarksRequest{Op: "list"})
	if err != nil || len(listed.Bookmarks) != 1 || listed.Bookmarks[0].URL != longBookmarkURL {
		t.Fatalf("expected 1 bookmark in plugin KV after toggle add, got %+v err=%v", listed.Bookmarks, err)
	}
	toggledRm, err := callBrowserBookmarksRPC(t, h, surfaceID, browserBookmarksRequest{
		Op:       "toggle",
		Bookmark: &browserBookmark{URL: longBookmarkURL},
	})
	if err != nil || len(toggledRm.Bookmarks) != 0 || toggledRm.Version <= toggledAdd.Version {
		t.Fatalf("browser.bookmarks toggle remove failed: %+v err=%v", toggledRm, err)
	}
	listedAfter, err := callBrowserBookmarksRPC(t, h, surfaceID, browserBookmarksRequest{Op: "list"})
	if err != nil || len(listedAfter.Bookmarks) != 0 {
		t.Fatalf("expected bookmark removed from plugin KV, got %+v err=%v", listedAfter.Bookmarks, err)
	}
	if len(backend.settingsCalls) != settingsCallsBefore {
		t.Fatalf("browser.bookmarks toggle must not invoke host web.browser/settings, got calls=%d", len(backend.settingsCalls)-settingsCallsBefore)
	}

	if _, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCAction, pluginapi.WebSurfaceActionRequest{
		MountSeq:   3,
		ActionID:   "set_viewport",
		ResourceID: gotoResp.ActiveID,
		Params:     map[string]string{"preset": "tablet", "zoom": "1.25"},
	}); err != nil {
		t.Fatalf("action set_viewport: %v", err)
	}

	// 元素检视链路：toggle -> capture -> send 返回 Markdown DraftText + AttachMediaRefs。
	if _, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCAction, pluginapi.WebSurfaceActionRequest{
		MountSeq: 3,
		ActionID: "toggle_inspect",
		Params:   map[string]string{"active": "true"},
	}); err != nil {
		t.Fatalf("action toggle_inspect: %v", err)
	}
	if _, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCAction, pluginapi.WebSurfaceActionRequest{
		MountSeq:   3,
		ActionID:   "inspect_capture",
		ResourceID: gotoResp.ActiveID,
		Params: map[string]string{
			"url":       "https://example.com/start",
			"title":     "Example",
			"selector":  "button.primary",
			"tag":       "button",
			"text":      "Continue",
			"outerHtml": `<button class="primary">Continue</button>`,
			"mediaRef":  "media://browser/inspect-1.png",
		},
	}); err != nil {
		t.Fatalf("action inspect_capture: %v", err)
	}
	sendRaw, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCAction, pluginapi.WebSurfaceActionRequest{
		MountSeq: 3,
		ActionID: "inspect_send",
	})
	if err != nil {
		t.Fatalf("action inspect_send: %v", err)
	}
	var sendResp pluginapi.WebSurfaceActionResponse
	_ = json.Unmarshal(sendRaw.Result, &sendResp)
	if !strings.Contains(sendResp.DraftText, "button.primary") || len(sendResp.AttachMediaRefs) != 1 {
		t.Fatalf("unexpected inspect_send response: %+v", sendResp)
	}

	// open_external 仅允许 http/https，拒绝 file://。
	extOKRaw, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCAction, pluginapi.WebSurfaceActionRequest{
		MountSeq: 3,
		ActionID: "open_external",
		Params:   map[string]string{"url": "https://example.com/start"},
	})
	if err != nil {
		t.Fatalf("action open_external https: %v", err)
	}
	var extOK pluginapi.WebSurfaceActionResponse
	_ = json.Unmarshal(extOKRaw.Result, &extOK)
	if extOK.OpenURL != "https://example.com/start" {
		t.Fatalf("unexpected open_external URL: %+v", extOK)
	}
	if _, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCAction, pluginapi.WebSurfaceActionRequest{
		MountSeq: 3,
		ActionID: "open_external",
		Params:   map[string]string{"url": "file:///tmp/demo.html"},
	}); err == nil {
		t.Fatal("expected file:// open_external to be rejected")
	}

	for _, act := range []string{"approve_origin", "deny_approval", "open_devtools", "recover_crash", "stop_takeover", "open_settings", "inspect_dismiss"} {
		if _, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCAction, pluginapi.WebSurfaceActionRequest{
			MountSeq:   3,
			ActionID:   act,
			ResourceID: gotoResp.ActiveID,
			Params:     map[string]string{"origin": "https://example.com", "approvalId": "ap-1"},
		}); err != nil {
			t.Fatalf("action %s failed: %v", act, err)
		}
	}

	if _, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCAction, pluginapi.WebSurfaceActionRequest{
		MountSeq: 1,
		ActionID: "stop_takeover",
	}); err == nil {
		t.Fatal("expected stale action MountSeq to be rejected")
	}
}

func TestSecBrowserNativeSettingsCommandsAndLifecycle(t *testing.T) {
	backend := newFakeBrowserBackend()
	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allBrowserCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapBrowser, backend.capabilityHandler(t)),
	)

	// 1. 挂载原生设置槽位仅预热缓存且绝不发布废弃的 native_settings 表单文档。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: SettingsSlotID,
		SlotID:    SettingsSlotID,
		Kind:      pluginapi.UISlotNativeSettings,
		MountSeq:  1,
	}); err != nil {
		t.Fatalf("MountUI settings: %v", err)
	}
	for _, pub := range h.PublishedUIs() {
		if len(pub.Document) == 0 {
			continue
		}
		var doc uischema.Document
		if json.Unmarshal(pub.Document, &doc) == nil && doc.Slot == uischema.SlotNativeSettings {
			t.Fatalf("D26: browser must no longer publish native_settings form document: %+v", pub)
		}
	}

	// 2. 通过 browser.settings 私有 RPC 核验读写闭环，返回结果绝不含明文 Cookie。
	got, err := callBrowserSettingsRPC(t, h, SettingsSlotID, pluginapi.WebBrowserSettingsRequest{Op: "get"})
	if err != nil {
		t.Fatalf("browser.settings get: %v", err)
	}
	rawGot, _ := json.Marshal(got)
	if strings.Contains(strings.ToLower(string(rawGot)), "set-cookie") || strings.Contains(string(rawGot), "session_token") {
		t.Fatalf("settings rpc must never contain plaintext cookies: %s", string(rawGot))
	}

	// 3. 斜杠命令 /open、/new-tab、/browser-devtools 与 /browser-settings。
	cmdList, err := h.ListCommands()
	if err != nil || len(cmdList.Commands) != 4 {
		t.Fatalf("ListCommands failed: err=%v cmds=%+v", err, cmdList.Commands)
	}
	openCmdRes, err := h.ExecCommand(pluginapi.CommandExecRequest{
		Command: cmdOpenName,
		Args:    "https://example.com/cmd",
	})
	if err != nil || !openCmdRes.Handled {
		t.Fatalf("/open failed: err=%v res=%+v", err, openCmdRes)
	}
	newTabCmdRes, err := h.ExecCommand(pluginapi.CommandExecRequest{
		Command: cmdNewTabName,
	})
	if err != nil || !newTabCmdRes.Handled {
		t.Fatalf("/new-tab failed: err=%v res=%+v", err, newTabCmdRes)
	}
	waitForPublishedEvent(t, h, "new-tab startNewBlankTab", func(pub pluginapi.UIPublishBody) bool {
		return pub.Event == eventSurfaceUpdated && strings.Contains(string(pub.Payload), `"startNewBlankTab":true`)
	})
	if devRes, err := h.ExecCommand(pluginapi.CommandExecRequest{Command: cmdDevToolsName}); err != nil || !devRes.Handled {
		t.Fatalf("/browser-devtools failed: err=%v res=%+v", err, devRes)
	}
	waitForPublishedEvent(t, h, "devtools cmd", func(pub pluginapi.UIPublishBody) bool {
		return pub.Event == eventSurfaceOpenDevTools
	})
	if setRes, err := h.ExecCommand(pluginapi.CommandExecRequest{Command: cmdSettingsName}); err != nil || !setRes.Handled {
		t.Fatalf("/browser-settings failed: err=%v res=%+v", err, setRes)
	}
	waitForPublishedEvent(t, h, "settings cmd", func(pub pluginapi.UIPublishBody) bool {
		return pub.Event == eventSurfaceOpenSettings
	})

	// 4. 切换语言至 en，验证命令文案切换为英文且不发布旧 native_settings 表单文档。
	if err := h.EmitStateSync(pluginapi.StateSyncBody{
		Scope: pluginapi.StateScopeLocale,
		Data:  json.RawMessage(`{"locale":"en"}`),
	}); err != nil {
		t.Fatalf("EmitStateSync en: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	var enCmds pluginapi.CommandListResponse
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		enCmds, err = h.ListCommands()
		if err == nil && len(enCmds.Commands) == 4 && enCmds.Commands[0].Title == "Open Browser" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected English commands after locale sync, got err=%v cmds=%+v", err, enCmds.Commands)
		}
		<-ticker.C
	}
	for _, pub := range h.PublishedUIs() {
		if len(pub.Document) == 0 {
			continue
		}
		var doc uischema.Document
		if json.Unmarshal(pub.Document, &doc) == nil && doc.Slot == uischema.SlotNativeSettings {
			t.Fatalf("D26: locale sync must not publish native_settings form document: %+v", pub)
		}
	}

	// 5. 生命周期事件：turn.finished 广播解绑；session.deleted 清理 StartPaneItem(Disabled=true) 并调用 tabs(clear_session)。
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		SessionID: "test-session",
		TurnID:    "turn-1",
		Outcome:   "completed",
	}); err != nil {
		t.Fatalf("EmitHook turn.finished: %v", err)
	}
	waitForPublishedEvent(t, h, "turn_finished broadcast", func(pub pluginapi.UIPublishBody) bool {
		return pub.Event == eventSurfaceTurnFinished
	})

	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventSessionDeleted,
		SessionID: "test-session",
	}); err != nil {
		t.Fatalf("EmitHook session.deleted: %v", err)
	}
	waitForPublishedDoc(t, h, "start pane item cleared", func(_ pluginapi.UIPublishBody, doc uischema.Document) bool {
		return doc.Slot == uischema.SlotStartPaneItem && doc.StartPaneItem != nil && doc.Disabled
	})
	waitForPublishedEvent(t, h, "session_deleted broadcast", func(pub pluginapi.UIPublishBody) bool {
		return pub.Event == eventSurfaceSessionDeleted
	})
	backend.mu.Lock()
	cleared := append([]string(nil), backend.clearedSessions...)
	backend.mu.Unlock()
	if len(cleared) != 1 || cleared[0] != "test-session" {
		t.Fatalf("expected clear_session for test-session, got %v", cleared)
	}
}

func TestOmniboxDeniedAndApprovalKindIsolation(t *testing.T) {
	backend := newFakeBrowserBackend()
	var (
		approveMu   sync.Mutex
		approveReqs []pluginsdk.ApproveRequest
	)

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allBrowserCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapBrowser, backend.capabilityHandler(t)),
		plugintest.WithApproveHandler(func(_ context.Context, req pluginsdk.ApproveRequest) (pluginsdk.ApproveResult, error) {
			approveMu.Lock()
			approveReqs = append(approveReqs, req)
			approveMu.Unlock()
			return pluginsdk.ApproveResult{Decision: pluginsdk.ApproveDecisionAllowOnce}, nil
		}),
	)

	surfaceID := "browser-approval-surface"
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: surfaceID,
		SlotID:    PanelSlotID,
		Kind:      pluginapi.UISlotPanel,
		MountSeq:  1,
	}); err != nil {
		t.Fatalf("MountUI panel: %v", err)
	}

	// 1. omnibox 与 navigate(search) 在宿主返回 Denied 时不得吞错返回 OK=true。
	backend.mu.Lock()
	backend.denyFirstOpenURL = "https://blocked.example.com/"
	backend.denyReason = "site blocked by host policy"
	backend.mu.Unlock()
	omniRaw, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCAction, pluginapi.WebSurfaceActionRequest{
		MountSeq: 1,
		ActionID: "omnibox",
		Text:     "https://blocked.example.com/",
	})
	if err != nil {
		t.Fatalf("omnibox denied rpc error: %v", err)
	}
	var omniResp pluginapi.WebSurfaceActionResponse
	if err := json.Unmarshal(omniRaw.Result, &omniResp); err != nil {
		t.Fatalf("decode omnibox denied resp: %v", err)
	}
	if omniResp.OK || omniResp.Message != "site blocked by host policy" || !omniResp.Refresh {
		t.Fatalf("expected omnibox denial surfaced with OK=false and reason, got %+v", omniResp)
	}

	// 2. approve_origin(kind="eval", always="true") 仅写入 approvedEvalOrigins 并透传 kind/always，不污染 approvedOrigins。
	if _, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCAction, pluginapi.WebSurfaceActionRequest{
		MountSeq:   1,
		ActionID:   "approve_origin",
		ResourceID: "ap-eval-1",
		Text:       "https://eval-only.example.com/page",
		Params: map[string]string{
			"origin": "https://eval-only.example.com/page",
			"kind":   "eval",
			"always": "true",
		},
	}); err != nil {
		t.Fatalf("approve_origin eval failed: %v", err)
	}
	evEval := waitForPublishedEvent(t, h, "eval approval resolved", func(pub pluginapi.UIPublishBody) bool {
		return pub.Event == eventSurfaceApprovalResolved && strings.Contains(string(pub.Payload), `"approvalId":"ap-eval-1"`)
	})
	var evalPayload struct {
		Kind     string `json:"kind"`
		Always   bool   `json:"always"`
		Approved bool   `json:"approved"`
	}
	if err := json.Unmarshal(evEval.Payload, &evalPayload); err != nil {
		t.Fatalf("decode eval approval payload: %v", err)
	}
	if evalPayload.Kind != "eval" || !evalPayload.Always || !evalPayload.Approved {
		t.Fatalf("expected kind=eval always=true approved=true, got %+v", evalPayload)
	}

	// 确认 approvedOrigins 未被 eval 授权污染：browser_open 仍需走审批。
	if res, err := h.CallTool(ToolOpen, map[string]any{"url": "https://eval-only.example.com/page"}); err != nil || res.Result.IsError {
		t.Fatalf("open eval-only page failed: err=%v res=%+v", err, res.Result)
	}
	approveMu.Lock()
	openApproveCount := len(approveReqs)
	approveMu.Unlock()
	if openApproveCount != 1 || approveReqs[0].Action != ToolOpen {
		t.Fatalf("eval approval must not bypass navigation approval, got %+v", approveReqs)
	}

	// 确认 approvedEvalOrigins 已生效：browser_act(eval) 直接执行且不再追加审批请求。
	if res, err := h.CallTool(ToolAct, map[string]any{"action": "eval", "script": "1+1"}); err != nil || res.Result.IsError {
		t.Fatalf("eval after approve_origin(kind=eval) failed: err=%v res=%+v", err, res.Result)
	}
	approveMu.Lock()
	afterEvalCount := len(approveReqs)
	approveMu.Unlock()
	if afterEvalCount != openApproveCount {
		t.Fatalf("expected kind=eval approval to allow eval without re-prompting, got %d -> %d", openApproveCount, afterEvalCount)
	}

	// 3. approve_origin(kind="local_file") 写入 approvedFiles 并透传 kind="local_file" 与 always=false。
	if _, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCAction, pluginapi.WebSurfaceActionRequest{
		MountSeq:   1,
		ActionID:   "approve_origin",
		ResourceID: "ap-file-1",
		Params: map[string]string{
			"origin": "file:///tmp/preview-demo.html",
			"kind":   "local_file",
			"always": "false",
		},
	}); err != nil {
		t.Fatalf("approve_origin local_file failed: %v", err)
	}
	evFile := waitForPublishedEvent(t, h, "local_file approval resolved", func(pub pluginapi.UIPublishBody) bool {
		return pub.Event == eventSurfaceApprovalResolved && strings.Contains(string(pub.Payload), `"approvalId":"ap-file-1"`)
	})
	var filePayload struct {
		Kind     string `json:"kind"`
		Always   bool   `json:"always"`
		Approved bool   `json:"approved"`
	}
	_ = json.Unmarshal(evFile.Payload, &filePayload)
	if filePayload.Kind != "local_file" || filePayload.Always || !filePayload.Approved {
		t.Fatalf("expected kind=local_file always=false approved=true, got %+v", filePayload)
	}
	if res, err := h.CallTool(ToolOpen, map[string]any{"url": "file:///tmp/preview-demo.html"}); err != nil || res.Result.IsError {
		t.Fatalf("open approved local_file failed: err=%v res=%+v", err, res.Result)
	}
	approveMu.Lock()
	afterFileOpen := len(approveReqs)
	approveMu.Unlock()
	if afterFileOpen != afterEvalCount {
		t.Fatalf("expected local_file approval to skip re-prompting, got %d -> %d", afterEvalCount, afterFileOpen)
	}

	// 4. approve_origin(kind="navigation", always="true") 仅放行导航且不绕过 eval 审批；云元数据强制 always=false。
	if _, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCAction, pluginapi.WebSurfaceActionRequest{
		MountSeq:   1,
		ActionID:   "approve_origin",
		ResourceID: "ap-nav-1",
		Params: map[string]string{
			"origin": "https://nav-only.example.com",
			"kind":   "navigation",
			"always": "true",
		},
	}); err != nil {
		t.Fatalf("approve_origin navigation failed: %v", err)
	}
	evNav := waitForPublishedEvent(t, h, "navigation approval resolved", func(pub pluginapi.UIPublishBody) bool {
		return pub.Event == eventSurfaceApprovalResolved && strings.Contains(string(pub.Payload), `"approvalId":"ap-nav-1"`)
	})
	var navPayload struct {
		Kind     string `json:"kind"`
		Always   bool   `json:"always"`
		Approved bool   `json:"approved"`
	}
	_ = json.Unmarshal(evNav.Payload, &navPayload)
	if navPayload.Kind != "navigation" || !navPayload.Always || !navPayload.Approved {
		t.Fatalf("expected kind=navigation always=true approved=true, got %+v", navPayload)
	}

	beforeNavOpen := afterEvalCount
	if res, err := h.CallTool(ToolOpen, map[string]any{"url": "https://nav-only.example.com/home"}); err != nil || res.Result.IsError {
		t.Fatalf("open nav-only page failed: err=%v res=%+v", err, res.Result)
	}
	approveMu.Lock()
	afterNavOpen := len(approveReqs)
	approveMu.Unlock()
	if afterNavOpen != beforeNavOpen {
		t.Fatalf("expected navigation approval to skip re-prompting, got %d -> %d", beforeNavOpen, afterNavOpen)
	}
	if res, err := h.CallTool(ToolAct, map[string]any{"action": "eval", "script": "2+2"}); err != nil || res.Result.IsError {
		t.Fatalf("eval on nav-only page failed: err=%v res=%+v", err, res.Result)
	}
	approveMu.Lock()
	afterNavEval := len(approveReqs)
	lastReq := approveReqs[len(approveReqs)-1]
	approveMu.Unlock()
	if afterNavEval != afterNavOpen+1 || lastReq.Action != "browser_eval" || lastReq.Op != pluginsdk.ApproveOpConfirm || lastReq.ForceHuman || !lastReq.AllowAlways || !strings.HasPrefix(lastReq.Subject, "browser:eval:") {
		t.Fatalf("navigation approval must not bypass eval approval, got count %d -> %d last=%+v", afterNavOpen, afterNavEval, lastReq)
	}

	// 云元数据即便传入 always=true 也必须降级为 always=false。
	if _, err := callWebSurfaceRPC(t, h, surfaceID, pluginapi.WebSurfaceRPCAction, pluginapi.WebSurfaceActionRequest{
		MountSeq:   1,
		ActionID:   "approve_origin",
		ResourceID: "ap-meta-1",
		Params: map[string]string{
			"origin": "http://169.254.169.254/latest/meta-data/",
			"kind":   "navigation",
			"always": "true",
		},
	}); err != nil {
		t.Fatalf("approve_origin metadata failed: %v", err)
	}
	evMeta := waitForPublishedEvent(t, h, "metadata approval resolved", func(pub pluginapi.UIPublishBody) bool {
		return pub.Event == eventSurfaceApprovalResolved && strings.Contains(string(pub.Payload), `"approvalId":"ap-meta-1"`)
	})
	var metaPayload struct {
		Always bool `json:"always"`
	}
	_ = json.Unmarshal(evMeta.Payload, &metaPayload)
	if metaPayload.Always {
		t.Fatalf("cloud metadata must force always=false, got %s", string(evMeta.Payload))
	}
}

func TestBrowserStage35MustFixRegressions(t *testing.T) {
	backend := newFakeBrowserBackend()
	backend.tabsBySession["sess-m"] = []pluginapi.BrowserTabView{{
		ID: "tab-crash", SessionID: "sess-m", URL: "https://docs.example.com/guide",
		Title: "Crash Guide", ActiveForUser: true, Loaded: true, IsCrashed: true,
		LastPopupLogin: &pluginapi.BrowserPopupLoginView{
			PopupURL: "https://auth.example.com/login", OpenerURL: "https://docs.example.com/guide",
			OpenerTitle: "Crash Guide", Wall: "sign-in", WallCleared: true, CompletedAtUnix: 1700000100,
		},
	}}
	backend.activeBySession["sess-m"] = "tab-crash"

	var actionMu sync.Mutex
	var hostActions []uischema.HostAction
	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithSessionID("sess-m"),
		plugintest.WithCapabilities(allBrowserCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapBrowser, backend.capabilityHandler(t)),
		plugintest.WithHostActionHandler(func(_ context.Context, act uischema.HostAction) (json.RawMessage, error) {
			actionMu.Lock()
			hostActions = append(hostActions, act)
			actionMu.Unlock()
			return json.RawMessage(`{"ok":true}`), nil
		}),
	)

	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: PanelSlotID, SlotID: PanelSlotID, Kind: pluginapi.UISlotPanel, SessionID: "sess-m", MountSeq: 1,
	}); err != nil {
		t.Fatalf("MountUI panel failed: %v", err)
	}

	// 1. 崩溃标签触发 Notice="renderer_crashed"，并经 HostActionSetTitle 同步面板标题。
	stateRaw, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: PanelSlotID, Method: pluginapi.WebSurfaceRPCState, SessionID: "sess-m",
		Args: json.RawMessage(`{"mountSeq":1}`),
	})
	if err != nil {
		t.Fatalf("web_surface.state failed: %v", err)
	}
	var st pluginapi.WebSurfaceStateResponse
	if err := json.Unmarshal(stateRaw.Result, &st); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	if st.Notice != "renderer_crashed" {
		t.Fatalf("expected Notice=renderer_crashed for crashed tab, got %q", st.Notice)
	}
	titleDeadline := time.NewTimer(3 * time.Second)
	defer titleDeadline.Stop()
	titleTicker := time.NewTicker(time.Millisecond)
	defer titleTicker.Stop()
	sawTitle := false
	for !sawTitle {
		actionMu.Lock()
		for _, act := range hostActions {
			if act.Kind == uischema.HostActionSetTitle && act.Target == PanelSlotID && act.Payload["title"] == "Crash Guide" {
				sawTitle = true
				break
			}
		}
		actionMu.Unlock()
		if sawTitle {
			break
		}
		select {
		case <-titleDeadline.C:
			actionMu.Lock()
			got := append([]uischema.HostAction(nil), hostActions...)
			actionMu.Unlock()
			t.Fatalf("expected HostActionSetTitle(Crash Guide), got %+v", got)
		case <-titleTicker.C:
		}
	}

	// 2. 用户工具栏 back/forward/reload 与 recover_crash 全部携带 UserInitiated=true。
	for _, op := range []string{"back", "forward", "reload"} {
		if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: PanelSlotID, Method: pluginapi.WebSurfaceRPCNavigate, SessionID: "sess-m",
			Args: json.RawMessage(`{"resourceId":"tab-crash","mountSeq":1,"op":"` + op + `"}`),
		}); err != nil {
			t.Fatalf("navigate %s failed: %v", op, err)
		}
	}
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: PanelSlotID, Method: pluginapi.WebSurfaceRPCAction, SessionID: "sess-m",
		Args: json.RawMessage(`{"actionId":"recover_crash","resourceId":"tab-crash","mountSeq":1}`),
	}); err != nil {
		t.Fatalf("recover_crash failed: %v", err)
	}
	backend.mu.Lock()
	acts := append([]pluginapi.WebBrowserActRequest(nil), backend.actCalls...)
	backend.mu.Unlock()
	if len(acts) < 4 {
		t.Fatalf("expected 4 user navigation act calls, got %d", len(acts))
	}
	for i := len(acts) - 4; i < len(acts); i++ {
		if !acts[i].UserInitiated {
			t.Fatalf("user nav act[%d]=%+v must set UserInitiated=true", i, acts[i])
		}
	}

	// 3. inspect_send 置 AppendDraft=true 且带本地化提示文案。
	sendRaw, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: PanelSlotID, Method: pluginapi.WebSurfaceRPCAction, SessionID: "sess-m",
		Args: json.RawMessage(`{"actionId":"inspect_send","resourceId":"tab-crash","mountSeq":1,"params":{"selector":"h1","tag":"h1","text":"Title","url":"https://docs.example.com/guide"}}`),
	})
	if err != nil {
		t.Fatalf("inspect_send failed: %v", err)
	}
	var sendResp pluginapi.WebSurfaceActionResponse
	if err := json.Unmarshal(sendRaw.Result, &sendResp); err != nil || !sendResp.OK || !sendResp.AppendDraft || strings.TrimSpace(sendResp.Message) == "" {
		t.Fatalf("expected AppendDraft=true and localized Message, got %+v err=%v", sendResp, err)
	}

	// 4. formatOpenSnapshotResult 透传 popupLogin 脱敏字段。
	res := formatOpenSnapshotResult(pluginapi.WebBrowserOpenResponse{
		Tab:  backend.tabsBySession["sess-m"][0],
		Text: "ok",
	}, "ok")
	if !strings.Contains(res.Content, `"popupLogin"`) || !strings.Contains(res.Content, `"wallCleared":true`) {
		t.Fatalf("expected popupLogin serialized in tool payload, got %s", res.Content)
	}
}
