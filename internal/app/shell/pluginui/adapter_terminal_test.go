// adapter_terminal_test.go 验证 ExternalUIAdapter 的 terminal_opener/terminal_runner RPC 路由、错误透传、未接管回退及多张 conversation_card 渲染。
package pluginui

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func TestExternalUIAdapterTerminalOpenerAndRunnerRPC(t *testing.T) {
	mgr, rt, _ := newTestHarness(t)

	var calls []pluginapi.UIRPCRequest
	var openResp json.RawMessage = json.RawMessage(`{"handled":true}`)
	var runResp json.RawMessage = json.RawMessage(`{"handled":true}`)
	var rpcErr error

	rt.rpcFn = func(_ string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
		calls = append(calls, req)
		if rpcErr != nil {
			return pluginapi.UIRPCResponse{}, rpcErr
		}
		if req.Method == "terminal.open" {
			return pluginapi.UIRPCResponse{Result: openResp}, nil
		}
		if req.Method == "terminal.run" {
			return pluginapi.UIRPCResponse{Result: runResp}, nil
		}
		return pluginapi.UIRPCResponse{}, nil
	}

	slots := []ExternalSlotEntry{
		{PluginID: "com.acme.term", DisplayName: "Acme Term", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotTerminalOpener, ID: "open-iterm"}},
		{PluginID: "com.acme.term", DisplayName: "Acme Term", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotTerminalRunner, ID: "run-iterm"}},
		{PluginID: "com.acme.cards", DisplayName: "Cards", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotConversationCard, ID: "c1", Entry: "ui/card.html"}},
	}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		CatalogFn: func() []ExternalSlotEntry { return slots },
	})

	// 1. terminal.open 成功接管并透传 sessionId/cwd/title。
	var openFB bool
	var openErr error
	if !adapter.OpenTerminal(stateplugins.TerminalOpenReq{SessionID: "s1", CWD: "/work", Title: "Shell"}, func() { openFB = true }, func(err error) { openErr = err }) || openFB || openErr != nil {
		t.Fatalf("expected OpenTerminal handled without fallback/err, got fb=%v err=%v", openFB, openErr)
	}
	if len(calls) != 1 || calls[0].Method != "terminal.open" || calls[0].SurfaceID != "open-iterm" {
		t.Fatalf("unexpected terminal.open RPC call: %+v", calls)
	}
	var openArgs map[string]string
	if err := json.Unmarshal(calls[0].Args, &openArgs); err != nil || openArgs["cwd"] != "/work" || openArgs["sessionId"] != "s1" {
		t.Fatalf("unexpected terminal.open args: %s err=%v", string(calls[0].Args), err)
	}

	// 2. terminal.run 接管并透传 command。
	var runFB bool
	var runErr error
	if !adapter.RunInTerminal(stateplugins.TerminalRunReq{SessionID: "s1", CWD: "/work", Command: "go test ./..."}, func() { runFB = true }, func(err error) { runErr = err }) || runFB || runErr != nil {
		t.Fatalf("expected RunInTerminal handled without fallback/err, got fb=%v err=%v", runFB, runErr)
	}
	var runArgs map[string]string
	if err := json.Unmarshal(calls[1].Args, &runArgs); err != nil || runArgs["command"] != "go test ./..." {
		t.Fatalf("unexpected terminal.run args: %s err=%v", string(calls[1].Args), err)
	}

	// 3. handled=true 且携带 error 时调用 onError 且不回退内置终端。
	runResp = json.RawMessage(`{"handled":true,"error":"tmux session missing"}`)
	runFB, runErr = false, nil
	if !adapter.RunInTerminal(stateplugins.TerminalRunReq{SessionID: "s1", Command: "ls"}, func() { runFB = true }, func(err error) { runErr = err }) || runFB || runErr == nil || runErr.Error() != "tmux session missing" {
		t.Fatalf("expected handled error returned without fallback, got fb=%v err=%v", runFB, runErr)
	}

	// 4. handled=false 时触发回退；terminal.run 遇超时错误时报错且绝不回退内置 PTY 防止重复执行命令。
	openResp = json.RawMessage(`{"handled":false}`)
	openFB, openErr = false, nil
	if !adapter.OpenTerminal(stateplugins.TerminalOpenReq{SessionID: "s1"}, func() { openFB = true }, func(err error) { openErr = err }) || !openFB || openErr != nil {
		t.Fatalf("expected handled=false fallback, got fb=%v err=%v", openFB, openErr)
	}
	rpcErr = context.DeadlineExceeded
	runFB, runErr = false, nil
	if !adapter.RunInTerminal(stateplugins.TerminalRunReq{SessionID: "s1", Command: "ls"}, func() { runFB = true }, func(err error) { runErr = err }) || runFB || !errors.Is(runErr, context.DeadlineExceeded) {
		t.Fatalf("expected terminal.run timeout to surface error without double-executing fallback, got fb=%v err=%v", runFB, runErr)
	}
	rpcErr = errors.New("rpc unavailable")
	runFB, runErr = false, nil
	if !adapter.RunInTerminal(stateplugins.TerminalRunReq{SessionID: "s1", Command: "ls"}, func() { runFB = true }, func(err error) { runErr = err }) || !runFB || runErr != nil {
		t.Fatalf("expected non-timeout RPC error to fallback cleanly, got fb=%v err=%v", runFB, runErr)
	}

	// 5. HasConversationCards & BuildConversationCards 失败回退。
	if !adapter.HasConversationCards("s1") {
		t.Fatal("expected HasConversationCards true")
	}
	fbCalled := false
	rendered := true
	pal := theme.Compute(false, s.Color{}, 0.5)
	pal.Reduced = true
	ttConv := ui.NewTester(func() {
		rendered = adapter.BuildConversationCards(stateplugins.ConversationCardReq{SessionID: "s1", BuildFallback: func() { fbCalled = true }})
	}, 480, 320)
	ttConv.Frame()
	if rendered {
		t.Fatal("expected BuildConversationCards false when native WebView is unavailable")
	}
	if !fbCalled {
		t.Fatal("expected BuildConversationCards to call BuildFallback when unable to render")
	}
	assertNoReactiveIssues(t, ttConv)
}

func TestExternalUIAdapterTerminalLatestEnabledWinsAndFallback(t *testing.T) {
	mgr, rt, _ := newTestHarness(t)
	var calledPlugins []string
	rt.rpcFn = func(pluginID string, _ pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
		calledPlugins = append(calledPlugins, pluginID)
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"handled":true}`)}, nil
	}

	slots := []ExternalSlotEntry{
		{PluginID: "com.alpha.term", DisplayName: "Alpha", Generation: "g1", EnabledOrder: 1, Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotTerminalOpener, ID: "open"}},
		{PluginID: "com.zeta.term", DisplayName: "Zeta", Generation: "g1", EnabledOrder: 2, Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotTerminalOpener, ID: "open"}},
	}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		CatalogFn: func() []ExternalSlotEntry { return slots },
	})

	var fb bool
	var termErr error
	if !adapter.OpenTerminal(stateplugins.TerminalOpenReq{SessionID: "s1"}, func() { fb = true }, func(err error) { termErr = err }) || fb || termErr != nil {
		t.Fatalf("expected OpenTerminal handled, got fb=%v err=%v", fb, termErr)
	}
	if len(calledPlugins) != 1 || calledPlugins[0] != "com.zeta.term" {
		t.Fatalf("expected latest-enabled plugin com.zeta.term to win over alphabetically earlier com.alpha.term, got %v", calledPlugins)
	}

	// 停用/移除后注册插件后，自动回落到先前注册的插件。
	calledPlugins = nil
	slots = slots[:1]
	adapter.InvalidateCatalogCache()
	fb, termErr = false, nil
	if !adapter.OpenTerminal(stateplugins.TerminalOpenReq{SessionID: "s1"}, func() { fb = true }, func(err error) { termErr = err }) || fb || termErr != nil {
		t.Fatalf("expected fallback OpenTerminal handled, got fb=%v err=%v", fb, termErr)
	}
	if len(calledPlugins) != 1 || calledPlugins[0] != "com.alpha.term" {
		t.Fatalf("expected fallback to com.alpha.term after disabling com.zeta.term, got %v", calledPlugins)
	}
}

func TestExternalUIAdapterCleanupRequestCardAndDocumentViewer(t *testing.T) {
	mgr, rt, _ := newTestHarness(t)
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{Manager: mgr})

	reqSID := "ext:com.acme.req:card:req-42"
	nativeReqSID := "ext:com.acme.native:card:req-42"
	otherNativeReqSID := "ext:com.acme.native:card:req-99"
	docSID := "ext:com.acme.doc:viewer:tab-7"
	if _, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.acme.req", Generation: "g1", SurfaceID: reqSID, SlotID: "card", Slot: uischema.SlotRequestCard, Entry: "ui/index.html",
	}); err != nil {
		t.Fatalf("mount request_card failed: %v", err)
	}
	nativeSeq, ok := mgr.EnsureNativeViewMounted(NativeViewContext{
		PluginID: "com.acme.native", Generation: "g1", SlotID: "card", SurfaceID: nativeReqSID,
		Slot: pluginapi.UISlotRequestCard,
	})
	if !ok || nativeSeq == 0 {
		t.Fatalf("mount native request_card failed: seq=%d ok=%v", nativeSeq, ok)
	}
	otherNativeSeq, ok := mgr.EnsureNativeViewMounted(NativeViewContext{
		PluginID: "com.acme.native", Generation: "g1", SlotID: "card", SurfaceID: otherNativeReqSID,
		Slot: pluginapi.UISlotRequestCard,
	})
	if !ok || otherNativeSeq == 0 {
		t.Fatalf("mount unrelated native request_card failed: seq=%d ok=%v", otherNativeSeq, ok)
	}
	if _, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.acme.doc", Generation: "g1", SurfaceID: docSID, SlotID: "viewer", Slot: uischema.SlotDocumentViewer, Entry: "ui/index.html", DocumentPath: "/tmp/a.csv",
	}); err != nil {
		t.Fatalf("mount document_viewer failed: %v", err)
	}
	if _, _, _, err := mgr.WaitSurfaceIdentity(context.Background(), "com.acme.native", nativeReqSID); err != nil {
		t.Fatalf("wait native request_card mount: %v", err)
	}

	adapter.CleanupRequestCard("req-42")
	if _, ok := mgr.Instance(reqSID); ok {
		t.Fatalf("expected HTML request_card %q unmounted by CleanupRequestCard", reqSID)
	}
	if mgr.NativeViewMountSeq(nativeReqSID) != 0 {
		t.Fatalf("expected native request_card %q unmounted by CleanupRequestCard", nativeReqSID)
	}
	if mgr.NativeViewMountSeq(otherNativeReqSID) != otherNativeSeq {
		t.Fatalf("CleanupRequestCard must not unmount unrelated native request_card %q", otherNativeReqSID)
	}
	if _, ok := mgr.Instance(docSID); !ok {
		t.Fatalf("CleanupRequestCard must not unmount unrelated document_viewer %q", docSID)
	}
	rt.mu.Lock()
	var foundNativeUnmount bool
	for _, u := range rt.unmounts {
		if u.SurfaceID == nativeReqSID && u.MountSeq == nativeSeq {
			foundNativeUnmount = true
		}
	}
	rt.mu.Unlock()
	if !foundNativeUnmount {
		t.Fatalf("CleanupRequestCard must send UnmountUI with exact (SurfaceID=%q, MountSeq=%d)", nativeReqSID, nativeSeq)
	}

	adapter.CleanupDocumentViewer("tab-7")
	if _, ok := mgr.Instance(docSID); ok {
		t.Fatalf("expected document_viewer %q unmounted by CleanupDocumentViewer", docSID)
	}
}

func TestExternalUIAdapterRailMetersMappingHiddenAndCap(t *testing.T) {
	var gotOwner, gotGen, gotAction string
	var gotDocID string
	var gotRev uint64
	surfaces := pluginsurface.NewState(func(owner, gen, _, _ string, ev uischema.ActionEvent) error {
		gotOwner, gotGen, gotDocID, gotRev, gotAction = owner, gen, ev.DocumentID, ev.Revision, ev.ActionID
		return nil
	})
	surfaces.SetSurfaces([]pluginsurface.Surface{
		{
			Owner: "com.plumeai.codex", OwnerName: "Codex CLI", Generation: "g-codex", Revision: 3,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotRailMeter,
				ID:            "codex-quota",
				Title:         "Codex CLI",
				Subtitle:      "Pro",
				Icon:          "openai",
				Priority:      10,
				Nodes: []uischema.Node{
					{Kind: uischema.NodeProgress, Label: "每周配额", Value: 72.0, Max: 100, Tooltip: "3d 4h 后重置"},
					{Kind: uischema.NodeProgress, Label: "5 小时配额", Value: 41.0, Max: 100, Tooltip: "1h 20m 后重置"},
					{Kind: uischema.NodeKV, Key: "余额", Value: "$12.50", Mono: true},
					{Kind: uischema.NodeButton, ID: "refresh", Label: "刷新配额"},
				},
			},
		},
		{
			// 第三方/无配额时发布空节点非禁用文档，应完全隐藏。
			Owner: "com.thirdparty.hidden", OwnerName: "Hidden", Generation: "g-hide", Revision: 1,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotRailMeter,
				ID:            "hidden-quota",
				Title:         "Hidden",
				Icon:          "openai",
				Priority:      15,
			},
		},
		{
			// 瞬时错误降级态：无环但有 callout，应灰显并保留可点击刷新动作。
			Owner: "com.anthropic.claude", OwnerName: "Claude", Generation: "g-claude", Revision: 2,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotRailMeter,
				ID:            "claude-quota",
				Title:         "Claude",
				Icon:          "claude",
				Priority:      20,
				Nodes: []uischema.Node{
					{Kind: uischema.NodeCallout, Text: "配额接口暂时超时", Tone: uischema.ToneWarning},
					{Kind: uischema.NodeButton, ID: "refresh", Label: "重试"},
				},
			},
		},
		{
			Owner: "com.acme.m3", Generation: "g3", Revision: 1,
			Document: uischema.Document{SchemaVersion: 2, Slot: uischema.SlotRailMeter, ID: "m3", Title: "M3", Priority: 30, Nodes: []uischema.Node{{Kind: uischema.NodeProgress, Label: "W", Value: 80.0, Max: 100}}},
		},
		{
			Owner: "com.acme.m4", Generation: "g4", Revision: 1,
			Document: uischema.Document{SchemaVersion: 2, Slot: uischema.SlotRailMeter, ID: "m4", Title: "M4", Priority: 40, Nodes: []uischema.Node{{Kind: uischema.NodeProgress, Label: "W", Value: 60.0, Max: 100}}},
		},
		{
			Owner: "com.acme.m5", Generation: "g5", Revision: 1,
			Document: uischema.Document{SchemaVersion: 2, Slot: uischema.SlotRailMeter, ID: "m5", Title: "M5", Priority: 50, Nodes: []uischema.Node{{Kind: uischema.NodeProgress, Label: "W", Value: 50.0, Max: 100}}},
		},
	})

	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{Surfaces: surfaces})
	items := adapter.RailMeters()
	if len(items) != 4 {
		t.Fatalf("expected 4 visible capped rail meters (empty hidden, 5th capped), got %d", len(items))
	}
	if items[0].PluginID != "com.plumeai.codex" || items[0].IconName != "openai" || len(items[0].Rings) != 2 || items[0].Disabled {
		t.Fatalf("unexpected codex rail meter item: %+v", items[0])
	}
	if items[0].Rings[0].RemainingPercent != 72 || items[0].Rings[1].RemainingPercent != 41 {
		t.Fatalf("unexpected codex ring percentages: %+v", items[0].Rings)
	}
	if len(items[0].Details) != 1 || items[0].Details[0].Key != "余额" || items[0].Details[0].Value != "$12.50" {
		t.Fatalf("unexpected codex details: %+v", items[0].Details)
	}
	if items[0].OnRefresh == nil {
		t.Fatal("expected codex rail meter to expose OnRefresh callback")
	}
	items[0].OnRefresh()
	if gotOwner != "com.plumeai.codex" || gotGen != "g-codex" || gotDocID != "codex-quota" || gotRev != 3 || gotAction != "refresh" {
		t.Fatalf("unexpected refresh dispatch: owner=%q gen=%q doc=%q rev=%d act=%q", gotOwner, gotGen, gotDocID, gotRev, gotAction)
	}

	if items[1].PluginID != "com.anthropic.claude" || items[1].IconName != "claude" || !items[1].Disabled || items[1].Notice != "配额接口暂时超时" || items[1].OnRefresh == nil {
		t.Fatalf("unexpected degraded claude rail meter: %+v", items[1])
	}
}

func TestExternalUIAdapterPageSidebarContributor(t *testing.T) {
	var gotOwner, gotGen, gotDocID, gotAction string
	var gotRev uint64
	surfaces := pluginsurface.NewState(func(owner, gen, _, _ string, ev uischema.ActionEvent) error {
		gotOwner, gotGen, gotDocID, gotRev, gotAction = owner, gen, ev.DocumentID, ev.Revision, ev.ActionID
		return nil
	})
	catalog := []ExternalSlotEntry{
		{
			PluginID: "com.acme.ops", DisplayName: "Ops Console", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "console", Title: "Ops", Entry: "ui/index.html"},
		},
		{
			PluginID: "com.acme.ops", DisplayName: "Ops Console", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPageSidebar, ID: "ops-sidebar", Title: "集群列表", Icon: "server", PageID: "console"},
		},
	}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Surfaces:  surfaces,
		CatalogFn: func() []ExternalSlotEntry { return catalog },
	})

	pageID := "ext:com.acme.ops:console"
	if !adapter.HasRailPageSidebar(pageID) {
		t.Fatalf("expected HasRailPageSidebar(%q) to be true", pageID)
	}
	if adapter.HasRailPageSidebar("ext:com.acme.ops:other") {
		t.Fatal("expected unrelated pageID to return false")
	}

	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	testerEmpty := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			adapter.BuildRailPageSidebar(locales.In("zh-Hans"), stateplugins.PageSidebarReq{
				PageID: pageID, Width: 248, StickyBg: pal.WindowBg, ReducedMotion: true,
			})
		})
	}, 248, 520)
	testerEmpty.SetLocale("zh-Hans")
	testerEmpty.Frame()
	if !testerEmpty.HasText("集群列表") || !testerEmpty.HasText("等待插件推送侧栏内容…") {
		t.Fatalf("未发布快照时应展示占位标题与提示，got=%v", testerEmpty.Texts())
	}

	// 发布 page_sidebar 后，已挂载的 Retained 视图无需重建即可响应式原地切换至自定义节点。
	surfaces.SetSurfaces([]pluginsurface.Surface{{
		Owner: "com.acme.ops", OwnerName: "Ops Console", Generation: "g1", Revision: 4,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotPageSidebar,
			ID:            "ops-sidebar",
			Title:         "生产节点",
			Subtitle:      "2 台在线",
			Nodes: []uischema.Node{
				{Kind: uischema.NodeButton, ID: "connect-prod", Label: "连接 prod-01", Style: uischema.StylePrimary},
				{Kind: uischema.NodeKV, Key: "region", Value: "ap-east-1"},
			},
		},
	}})
	testerEmpty.Frame()
	if !testerEmpty.HasText("生产节点") || !testerEmpty.HasText("连接 prod-01") || !testerEmpty.HasText("ap-east-1") {
		t.Fatalf("发布 page_sidebar 后已挂载视图应响应式渲染自定义节点，got=%v", testerEmpty.Texts())
	}
	if err := testerEmpty.Click("连接 prod-01"); err != nil {
		t.Fatalf("点击 page_sidebar 按钮失败: %v", err)
	}
	testerEmpty.Frame()
	if gotOwner != "com.acme.ops" || gotGen != "g1" || gotDocID != "ops-sidebar" || gotRev != 4 || gotAction != "connect-prod" {
		t.Fatalf("unexpected page_sidebar action dispatch: owner=%q gen=%q doc=%q rev=%d act=%q",
			gotOwner, gotGen, gotDocID, gotRev, gotAction)
	}
	assertNoReactiveIssues(t, testerEmpty)
}

func TestRailPageSidebarDeclarativeAutoMount(t *testing.T) {
	mgr, rt, _ := newTestHarness(t)
	surfaces := pluginsurface.NewState(nil)
	catalog := []ExternalSlotEntry{
		{
			PluginID: "dev.example.bots", Origin: "local", DisplayName: "Bots", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "bots-main", Title: "Bots", Entry: "ui/index.html"},
		},
		{
			PluginID: "dev.example.bots", Origin: "local", DisplayName: "Bots", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPageSidebar, ID: "bots-sidebar", Title: "Bots", PageID: "bots-main"},
		},
	}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		Surfaces:  surfaces,
		CatalogFn: func() []ExternalSlotEntry { return catalog },
	})
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			adapter.BuildRailPageSidebar(locales.In("zh-Hans"), stateplugins.PageSidebarReq{
				PageID: "ext:dev.example.bots:bots-main", Width: 248, StickyBg: pal.WindowBg, ReducedMotion: true,
			})
		})
	}, 248, 400)
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	select {
	case req := <-rt.mountCh:
		if req.Kind != pluginapi.UISlotPageSidebar || req.SlotID != "bots-sidebar" || req.SurfaceID != "ext:dev.example.bots:bots-sidebar" {
			t.Fatalf("unexpected page_sidebar MountUI: %+v", req)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for declarative page_sidebar MountUI")
	}
	select {
	case extra := <-rt.mountCh:
		t.Fatalf("expected deduplicated page_sidebar MountUI, got extra %+v", extra)
	case <-time.After(60 * time.Millisecond):
	}
}

func TestRailMetersDeduplicatedAutoMountAndRemount(t *testing.T) {
	mgr, rt, _ := newTestHarness(t)
	surfaces := pluginsurface.NewState(nil)
	slots := []ExternalSlotEntry{
		{
			PluginID: "com.plumeai.acp", DisplayName: "Antigravity (ACP)", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotRailMeter, ID: "acp-quota", Title: "Antigravity 配额"},
		},
		{
			PluginID: "com.plumeai.codex", DisplayName: "Codex CLI", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotRailMeter, ID: "codex-quota", Title: "Codex 配额"},
		},
	}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		Surfaces:  surfaces,
		CatalogFn: func() []ExternalSlotEntry { return slots },
	})

	// 首次与同代际重复读取 RailMeters，每个插件应且仅应触发一次 rail_meter ui.mount。
	_ = adapter.RailMeters()
	_ = adapter.RailMeters()
	got := map[string]pluginapi.UIMountRequest{}
	for len(got) < 2 {
		select {
		case req := <-rt.mountCh:
			got[req.SurfaceID] = req
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for 2 rail_meter MountUI requests, got=%+v", got)
		}
	}
	for _, want := range []struct {
		surfID string
		slotID string
	}{
		{surfID: "ext:com.plumeai.acp:acp-quota", slotID: "acp-quota"},
		{surfID: "ext:com.plumeai.codex:codex-quota", slotID: "codex-quota"},
	} {
		req, ok := got[want.surfID]
		if !ok || req.Kind != pluginapi.UISlotRailMeter || req.SlotID != want.slotID {
			t.Fatalf("unexpected rail_meter MountUI for %s: %+v", want.surfID, req)
		}
	}
	select {
	case extra := <-rt.mountCh:
		t.Fatalf("expected deduplicated rail_meter MountUI, got extra %+v", extra)
	case <-time.After(60 * time.Millisecond):
	}

	// 插件重启清理挂载态后，下次读取 RailMeters 应自动重挂。
	mgr.ClearNativeMounts("com.plumeai.acp", 0, 0)
	_ = adapter.RailMeters()
	select {
	case req := <-rt.mountCh:
		if req.Kind != pluginapi.UISlotRailMeter || req.SlotID != "acp-quota" || req.SurfaceID != "ext:com.plumeai.acp:acp-quota" {
			t.Fatalf("unexpected remount request after ClearNativeMounts: %+v", req)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for rail_meter remount after ClearNativeMounts")
	}
}

func TestExternalUIAdapterRailMeterPopoverRendersArbitraryPluginNodes(t *testing.T) {
	var gotOwner, gotGen, gotDocID, gotAction string
	var gotRev uint64
	surfaces := pluginsurface.NewState(func(owner, gen, _, _ string, ev uischema.ActionEvent) error {
		gotOwner, gotGen, gotDocID, gotRev, gotAction = owner, gen, ev.DocumentID, ev.Revision, ev.ActionID
		return nil
	})
	surfaces.SetSurfaces([]pluginsurface.Surface{{
		Owner: "com.acme.proxy", OwnerName: "Local Proxy", Generation: "g-proxy", Revision: 7,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotRailMeter,
			ID:            "proxy-status",
			Title:         "Local Proxy",
			Subtitle:      "SOCKS5",
			Nodes: []uischema.Node{
				{Kind: uischema.NodeProgress, Label: "连接池", Value: 65.0, Max: 100, Tooltip: "65/100 活跃连接"},
				{Kind: uischema.NodeKV, Key: "监听地址", Value: "127.0.0.1:7890", Mono: true},
				{Kind: uischema.NodeButton, ID: "restart-svc", Label: "重启代理", Style: uischema.StyleGhost},
			},
		},
	}})

	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{Surfaces: surfaces})
	items := adapter.RailMeters()
	if len(items) != 1 || items[0].RenderPopover == nil {
		t.Fatalf("expected 1 rail_meter item with RenderPopover populated, got %+v", items)
	}

	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	tester := ui.NewTester(func() {
		ui.Column().Style(s.Width(280)).Children(func() {
			items[0].RenderPopover()
		})
	}, 300, 320)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	for _, want := range []string{"连接池", "65/100 活跃连接", "127.0.0.1:7890", "重启代理"} {
		if !tester.HasText(want) {
			t.Fatalf("插件浮层主体缺少期望文案 %q，got=%v", want, tester.Texts())
		}
	}
	if err := tester.Click("重启代理"); err != nil {
		t.Fatalf("点击插件渲染的自定义按钮失败: %v", err)
	}
	tester.Frame()
	if gotOwner != "com.acme.proxy" || gotGen != "g-proxy" || gotDocID != "proxy-status" || gotRev != 7 || gotAction != "restart-svc" {
		t.Fatalf("unexpected custom popover action dispatch: owner=%q gen=%q doc=%q rev=%d act=%q",
			gotOwner, gotGen, gotDocID, gotRev, gotAction)
	}
}
