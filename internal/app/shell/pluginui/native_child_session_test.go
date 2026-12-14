// native_child_session_test.go 无头验证通用 (UISlotPanel/UISlotPage, NativeViewChildSession)
// 原生视图渲染器：零 WebView、零 PluginID 硬编码、多标签与横幅交互、ui.publish 实时增量刷新、
// provider_native 空 SessionID 只读活动视图、空态与明暗主题切换，且全程零 time.Sleep 与零响应式违例。
package pluginui

import (
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/chat/transcript"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

type recordedChildAction struct {
	actionID string
	payload  map[string]any
}

func testChildPalette(dark bool) theme.Palette {
	p := kit.PlumePalette(dark, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true
	return p
}

func TestChildSessionNativeViewRegistrationTabsLivePublishAndRPC(t *testing.T) {
	rt := newFakeRuntime()
	rpcCh := make(chan pluginapi.UIRPCRequest, 8)
	rt.rpcFn = func(_ string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
		rpcCh <- req
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"ok":true}`)}, nil
	}
	var webViewCalls atomic.Int64
	mgr := NewManager(ManagerConfig{
		Runtime: rt,
		WebViewFactory: func(_ *mygo.Window, opts mygo.WebViewOptions) (WebViewHandle, error) {
			webViewCalls.Add(1)
			return newFakeWebView(opts), nil
		},
	})
	defer mgr.Close()

	var (
		mu       sync.Mutex
		actions  []recordedChildAction
		lastOpts transcript.ChildPaneOptions
		paneCnt  int
	)
	RegisterChildSessionNativeViews(mgr, ChildSessionNativeDeps{
		BuildChildPane: func(_ NativeViewContext, _ pluginapi.ChildSessionViewState, opts transcript.ChildPaneOptions) {
			mu.Lock()
			lastOpts = opts
			paneCnt++
			mu.Unlock()
			ui.Column().Key("mock-child-pane-"+opts.SessionID).Style(s.Grow(1), s.Width(s.Fill), s.Gap(theme.Space4)).Children(func() {
				ui.Text("CHAT:" + opts.SessionID)
				if opts.AboveComposerSlot != nil {
					opts.AboveComposerSlot()
				}
			})
		},
		OnDispatchAction: func(_ NativeViewContext, actionID string, payload map[string]any) {
			mu.Lock()
			actions = append(actions, recordedChildAction{actionID: actionID, payload: payload})
			mu.Unlock()
		},
	})

	for _, slot := range []pluginapi.UISlotKind{pluginapi.UISlotPanel, pluginapi.UISlotPage} {
		if _, ok := mgr.LookupNativeView(NativeViewKey{Slot: slot, Kind: pluginapi.NativeViewChildSession}); !ok {
			t.Fatalf("missing registered child_session renderer for slot %s", slot)
		}
	}

	entries := []ExternalSlotEntry{
		{
			PluginID:    "com.example.collab",
			DisplayName: "Collab Panel",
			Generation:  "gen-1",
			Slot: pluginapi.UISlotDecl{
				ID:           "side-panel",
				Kind:         pluginapi.UISlotPanel,
				Title:        "协作会话",
				Presentation: pluginapi.PresentationHostNative,
				NativeView:   pluginapi.NativeViewChildSession,
			},
		},
	}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		CatalogFn: func() []ExternalSlotEntry { return entries },
	})
	panelKind := externalSlotKey("com.example.collab", "side-panel")

	palSig := ui.NewSignal(testChildPalette(false))
	tester := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			adapter.BuildPanelBody(locales.Messages{}, stateplugins.PanelBodyReq{
				TabID:     1,
				Kind:      panelKind,
				Shown:     true,
				SessionID: "sess-parent-1",
				PanelH:    540,
			})
		})
	}, 640, 560)
	tester.Advance(16 * time.Millisecond)
	assertNativeNoReactiveIssues(t, tester)

	// 等待初始 MountUI 以拿到真实 SurfaceID，随后推送初始多标签交互视图。
	var mountReq pluginapi.UIMountRequest
	select {
	case mountReq = <-rt.mountCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for MountUI")
	}

	initialView := pluginapi.ChildSessionViewState{
		Mode:              pluginapi.ChildSessionModeTabs,
		PaneID:            "pane-side",
		ParentSessionID:   "sess-parent-1",
		SessionID:         "sess-child-a",
		TaskID:            "task-a",
		Title:             "子会话 Alpha",
		Subtitle:          "审查鉴权模块",
		State:             pluginapi.CollabTaskStateRunning,
		SteerMode:         true,
		ActiveTabID:       "tab-a",
		AllowAddTab:       true,
		SelectTabActionID: "tabs.select",
		AddTabActionID:    "tabs.add",
		CloseTabActionID:  "tabs.close",
		Tabs: []pluginapi.ChildSessionTabItem{
			{ID: "tab-a", SessionID: "sess-child-a", TaskID: "task-a", Title: "Alpha 标签", State: pluginapi.CollabTaskStateRunning},
			{ID: "tab-b", SessionID: "sess-child-b", TaskID: "task-b", Title: "Beta 标签", State: pluginapi.CollabTaskStateQueued, Unread: true, Closable: true},
		},
		Badges: []pluginapi.ChildSessionBadge{
			{Label: "worktree: feat/auth", Tone: "info"},
		},
		HeaderActions: []pluginapi.ChildSessionAction{
			{ID: "hdr.stop", Label: "中止任务", Tone: "danger"},
		},
		TopBanners: []pluginapi.ChildSessionBanner{
			{
				ID:        "ban-top",
				Tone:      "warning",
				Title:     "待确认提案",
				Text:      "是否合并当前工作树改动",
				DismissID: "ban.dismiss",
				Actions:   []pluginapi.ChildSessionAction{{ID: "ban.apply", Label: "确认应用", Tone: "primary"}},
			},
		},
		AboveComposerBanners: []pluginapi.ChildSessionBanner{
			{ID: "ban-comp", Tone: "info", Title: "选区上下文", Text: "auth.go:12-30"},
		},
	}
	dispatchTestNativeEvent(t, mgr, "com.example.collab", mountReq.SurfaceID, "child_session.state", map[string]any{
		"childSession": initialView,
	})
	tester.Advance(16 * time.Millisecond)
	assertNativeNoReactiveIssues(t, tester)

	for _, want := range []string{
		"Alpha 标签", "Beta 标签", "子会话 Alpha", "审查鉴权模块",
		"worktree: feat/auth", "中止任务", "待确认提案", "确认应用",
		"选区上下文", "auth.go:12-30", "CHAT:sess-child-a",
	} {
		if !tester.HasText(want) {
			t.Fatalf("missing rendered text %q", want)
		}
	}
	if webViewCalls.Load() != 0 {
		t.Fatalf("host_native child_session created %d WebViews, want 0", webViewCalls.Load())
	}
	mu.Lock()
	gotOpts := lastOpts
	mu.Unlock()
	if gotOpts.SessionID != "sess-child-a" || gotOpts.PaneID != "pane-side" || !gotOpts.SteerMode {
		t.Fatalf("unexpected ChildPaneOptions: %+v", gotOpts)
	}

	// 依次点击非活跃标签、新增标签按钮、关闭标签按钮、头栏动作与横幅动作/关闭按钮。
	if err := tester.Click("Beta 标签"); err != nil {
		t.Fatalf("click Beta tab failed: %v", err)
	}
	if err := tester.Click(locales.PanelAddLabel()); err != nil {
		t.Fatalf("click add tab failed: %v", err)
	}
	if err := tester.Click(locales.PanelCloseTabLabel("Beta 标签")); err != nil {
		t.Fatalf("click close tab failed: %v", err)
	}
	if err := tester.Click("中止任务"); err != nil {
		t.Fatalf("click header action failed: %v", err)
	}
	if err := tester.Click("确认应用"); err != nil {
		t.Fatalf("click banner action failed: %v", err)
	}
	if err := tester.Click(locales.CommonDismissToast()); err != nil {
		t.Fatalf("click banner dismiss failed: %v", err)
	}
	tester.Advance(16 * time.Millisecond)
	assertNativeNoReactiveIssues(t, tester)

	mu.Lock()
	gotActions := append([]recordedChildAction(nil), actions...)
	mu.Unlock()
	wantIDs := []string{"tabs.select", "tabs.add", "tabs.close", "hdr.stop", "ban.apply", "ban.dismiss"}
	if len(gotActions) != len(wantIDs) {
		t.Fatalf("dispatched %d actions (%+v), want %d (%v)", len(gotActions), gotActions, len(wantIDs), wantIDs)
	}
	for i, wid := range wantIDs {
		if gotActions[i].actionID != wid {
			t.Fatalf("action[%d] = %q, want %q", i, gotActions[i].actionID, wid)
		}
	}
	if gotActions[0].payload["tabId"] != "tab-b" || gotActions[0].payload["sessionId"] != "sess-child-b" {
		t.Fatalf("select tab payload mismatch: %+v", gotActions[0].payload)
	}
	if gotActions[2].payload["tabId"] != "tab-b" {
		t.Fatalf("close tab payload mismatch: %+v", gotActions[2].payload)
	}
	if gotActions[4].payload["bannerId"] != "ban-top" || gotActions[5].payload["dismissId"] != "ban.dismiss" {
		t.Fatalf("banner payload mismatch: apply=%+v dismiss=%+v", gotActions[4].payload, gotActions[5].payload)
	}

	// ui.publish 实时增量刷新：切换活跃标签到 Beta 并更新标题、状态与横幅。
	updatedView := initialView
	updatedView.ActiveTabID = "tab-b"
	updatedView.SessionID = "sess-child-b"
	updatedView.Title = "子会话 Beta"
	updatedView.State = pluginapi.CollabTaskStateDone
	updatedView.TopBanners = nil
	updatedView.AboveComposerBanners = []pluginapi.ChildSessionBanner{
		{ID: "ban-comp-2", Tone: "success", Title: "已回传主会话"},
	}
	dispatchTestNativeEvent(t, mgr, "com.example.collab", mountReq.SurfaceID, "child_session.state", map[string]any{
		"childSession": updatedView,
	})
	tester.Advance(16 * time.Millisecond)
	assertNativeNoReactiveIssues(t, tester)
	for _, want := range []string{"子会话 Beta", "CHAT:sess-child-b", "已回传主会话"} {
		if !tester.HasText(want) {
			t.Fatalf("live update missing text %q", want)
		}
	}
	if tester.HasText("待确认提案") {
		t.Fatalf("removed top banner still rendered after live update")
	}

	// 明暗主题切换零违例。
	palSig.Set(testChildPalette(true))
	tester.Advance(16 * time.Millisecond)
	assertNativeNoReactiveIssues(t, tester)

	// 验证未注入 OnDispatchAction 时经 Manager.InvokeStaticSlot -> ui.rpc "slot.invoke" 回落派发。
	mgrRPC := NewManager(ManagerConfig{Runtime: rt})
	defer mgrRPC.Close()
	RegisterChildSessionNativeViews(mgrRPC, ChildSessionNativeDeps{
		BuildChildPane: func(_ NativeViewContext, _ pluginapi.ChildSessionViewState, opts transcript.ChildPaneOptions) {
			ui.Text("RPC-CHAT:" + opts.SessionID)
		},
	})
	initJSON, _ := json.Marshal(pluginapi.ChildSessionViewState{
		SessionID:     "sess-rpc",
		Title:         "RPC 会话",
		HeaderActions: []pluginapi.ChildSessionAction{{ID: "rpc.refresh", Label: "同步状态"}},
	})
	renderer, ok := mgrRPC.LookupNativeView(NativeViewKey{Slot: pluginapi.UISlotPage, Kind: pluginapi.NativeViewChildSession})
	if !ok {
		t.Fatalf("page child_session renderer not found")
	}
	rpcTester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(testChildPalette(false)))
		renderer(NativeViewContext{
			Manager:        mgrRPC,
			PluginID:       "com.example.rpc",
			DisplayName:    "RPC Plugin",
			SlotID:         "collab-page",
			SurfaceID:      "surface-rpc-1",
			Slot:           pluginapi.UISlotPage,
			Kind:           pluginapi.NativeViewChildSession,
			InitialContext: initJSON,
		})
	}, 520, 420)
	rpcTester.Advance(16 * time.Millisecond)
	assertNativeNoReactiveIssues(t, rpcTester)
	if err := rpcTester.Click("同步状态"); err != nil {
		t.Fatalf("click rpc header action failed: %v", err)
	}
	select {
	case req := <-rpcCh:
		if req.Method != "slot.invoke" || req.SessionID != "sess-rpc" || !strings.Contains(string(req.Args), `"rpc.refresh"`) {
			t.Fatalf("unexpected slot.invoke rpc request: %+v args=%s", req, string(req.Args))
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for slot.invoke rpc request")
	}
}

func TestChildSessionNativeViewProviderNativeReadOnlyAndEmptyState(t *testing.T) {
	rt := newFakeRuntime()
	var webViewCalls atomic.Int64
	mgr := NewManager(ManagerConfig{
		Runtime: rt,
		WebViewFactory: func(_ *mygo.Window, opts mygo.WebViewOptions) (WebViewHandle, error) {
			webViewCalls.Add(1)
			return newFakeWebView(opts), nil
		},
	})
	defer mgr.Close()

	var (
		childPaneCalls atomic.Int64
		mu             sync.Mutex
		dispatched     []recordedChildAction
	)
	RegisterChildSessionNativeViews(mgr, ChildSessionNativeDeps{
		ResolveEngineMeta: func(provider string) (ChildSessionEngineMeta, bool) {
			if provider == "acme-runner" {
				return ChildSessionEngineMeta{DisplayName: "Acme Runner Pro", Icon: "terminal"}, true
			}
			return ChildSessionEngineMeta{}, false
		},
		BuildChildPane: func(_ NativeViewContext, _ pluginapi.ChildSessionViewState, _ transcript.ChildPaneOptions) {
			childPaneCalls.Add(1)
		},
		OnDispatchAction: func(_ NativeViewContext, actionID string, payload map[string]any) {
			mu.Lock()
			dispatched = append(dispatched, recordedChildAction{actionID: actionID, payload: payload})
			mu.Unlock()
		},
	})

	entries := []ExternalSlotEntry{
		{
			PluginID:    "com.example.runner",
			DisplayName: "External Runner Page",
			Generation:  "gen-1",
			Slot: pluginapi.UISlotDecl{
				ID:           "subagent-page",
				Kind:         pluginapi.UISlotPage,
				Title:        "子任务详情",
				Presentation: pluginapi.PresentationHostNative,
				NativeView:   pluginapi.NativeViewChildSession,
			},
		},
	}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		CatalogFn: func() []ExternalSlotEntry { return entries },
	})
	pageID := externalSlotKey("com.example.runner", "subagent-page")

	palSig := ui.NewSignal(testChildPalette(false))
	tester := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			adapter.BuildRailPage(locales.Messages{}, pageID, 640, 560)
		})
	}, 640, 560)
	tester.Advance(16 * time.Millisecond)
	assertNativeNoReactiveIssues(t, tester)

	var mountReq pluginapi.UIMountRequest
	select {
	case mountReq = <-rt.mountCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for page MountUI")
	}

	// 1. 空态展示自定义标题、说明与动作按钮。
	dispatchTestNativeEvent(t, mgr, "com.example.runner", mountReq.SurfaceID, "child_session.state", map[string]any{
		"state": pluginapi.ChildSessionViewState{
			EmptyTitle:       "暂无子任务",
			EmptyDescription: "点击按钮派发外部引擎任务",
			EmptyActions:     []pluginapi.ChildSessionAction{{ID: "task.create", Label: "新建子任务", Tone: "primary"}},
		},
	})
	tester.Advance(16 * time.Millisecond)
	assertNativeNoReactiveIssues(t, tester)
	for _, want := range []string{"暂无子任务", "点击按钮派发外部引擎任务", "新建子任务"} {
		if !tester.HasText(want) {
			t.Fatalf("empty state missing text %q", want)
		}
	}
	if err := tester.Click("新建子任务"); err != nil {
		t.Fatalf("click empty state action failed: %v", err)
	}
	mu.Lock()
	if len(dispatched) != 1 || dispatched[0].actionID != "task.create" {
		mu.Unlock()
		t.Fatalf("unexpected empty state dispatched actions: %+v", dispatched)
	}
	mu.Unlock()

	// 2. provider_native 且 SessionID == ""：渲染只读活动日志/产物/告警/错误卡片，绝不实例化 ChildPane 或 WebView。
	dispatchTestNativeEvent(t, mgr, "com.example.runner", mountReq.SurfaceID, "child_session.state", map[string]any{
		"childSession": pluginapi.ChildSessionViewState{
			Mode:            pluginapi.ChildSessionModeReadOnlyDetail,
			TaskID:          "task-ext-1",
			SessionID:       "",
			Origin:          pluginapi.CollabTaskOriginProviderNative,
			Provider:        "acme-runner",
			Title:           "静态安全扫描",
			State:           pluginapi.CollabTaskStateFailed,
			Prompt:          "扫描仓库内硬编码密钥与危险调用",
			ActivityLog:     []string{"[1/2] 索引 Go 源文件", "[2/2] 扫描 AST 规则"},
			CurrentActivity: "汇总扫描结论",
			ResultText:      "共扫描 42 个文件，发现 1 处待复核告警",
			Yielded:         json.RawMessage(`{"summary":"done","findings":1}`),
			YieldWarnings:   []string{"字段 severity 使用了默认值"},
			ErrorText:       "外部引擎超时退出（exit 124）",
			AboveComposerBanners: []pluginapi.ChildSessionBanner{
				{ID: "ro-foot", Tone: "neutral", Title: "只读外部引擎视图", Text: "该执行引擎无独立交互会话"},
			},
		},
	})
	tester.Advance(16 * time.Millisecond)
	assertNativeNoReactiveIssues(t, tester)

	for _, want := range []string{
		"静态安全扫描", "Acme Runner Pro", "扫描仓库内硬编码密钥与危险调用",
		"[1/2] 索引 Go 源文件", "[2/2] 扫描 AST 规则", "汇总扫描结论",
		"共扫描 42 个文件，发现 1 处待复核告警", `"findings": 1`,
		"• 字段 severity 使用了默认值", "外部引擎超时退出（exit 124）",
		"只读外部引擎视图", "该执行引擎无独立交互会话",
	} {
		if !tester.HasText(want) {
			t.Fatalf("provider_native read-only detail missing text %q", want)
		}
	}
	if childPaneCalls.Load() != 0 {
		t.Fatalf("provider_native empty SessionID must not build interactive ChildPane, got %d calls", childPaneCalls.Load())
	}
	if webViewCalls.Load() != 0 {
		t.Fatalf("provider_native view created %d WebViews, want 0", webViewCalls.Load())
	}

	// 3. 活跃无日志外部引擎回退加载态与 slug 人性化名称 + 暗色主题热切换。
	dispatchTestNativeEvent(t, mgr, "com.example.runner", mountReq.SurfaceID, "child_session.state", map[string]any{
		"childSession": pluginapi.ChildSessionViewState{
			TaskID:    "task-ext-2",
			SessionID: "",
			Origin:    pluginapi.CollabTaskOriginProviderNative,
			Provider:  "custom-cli_tool",
			Title:     "流式外部任务",
			State:     pluginapi.CollabTaskStateRunning,
		},
	})
	palSig.Set(testChildPalette(true))
	tester.Advance(16 * time.Millisecond)
	assertNativeNoReactiveIssues(t, tester)
	if !tester.HasText("Custom Cli Tool") || !tester.HasText(locales.CommonLoading()) {
		t.Fatalf("missing humanized engine slug or loading indicator")
	}
	if childPaneCalls.Load() != 0 || webViewCalls.Load() != 0 {
		t.Fatalf("unexpected pane=%d or webview=%d creations", childPaneCalls.Load(), webViewCalls.Load())
	}
}

func TestChildSessionNativeViewInheritsActiveTabSessionID(t *testing.T) {
	mgr := NewManager(ManagerConfig{})
	defer mgr.Close()

	var (
		mu             sync.Mutex
		builtSessions  []string
		childPaneCalls atomic.Int64
	)
	RegisterChildSessionNativeViews(mgr, ChildSessionNativeDeps{
		BuildChildPane: func(_ NativeViewContext, _ pluginapi.ChildSessionViewState, opts transcript.ChildPaneOptions) {
			childPaneCalls.Add(1)
			mu.Lock()
			builtSessions = append(builtSessions, opts.SessionID)
			mu.Unlock()
			ui.Text("TAB-CHAT:" + opts.SessionID)
		},
	})

	renderer, ok := mgr.LookupNativeView(NativeViewKey{Slot: pluginapi.UISlotPanel, Kind: pluginapi.NativeViewChildSession})
	if !ok {
		t.Fatalf("panel child_session renderer not registered")
	}
	// 1. 顶层 SessionID 为空但非只读详情模式时，必须从活跃 Tab 继承 SessionID 并挂载交互式 ChildPane。
	tabsOnlyInit, _ := json.Marshal(pluginapi.ChildSessionViewState{
		Mode:        pluginapi.ChildSessionModeTabs,
		ActiveTabID: "tab-2",
		Tabs: []pluginapi.ChildSessionTabItem{
			{ID: "tab-1", SessionID: "sess-tab-1", Title: "标签 1"},
			{ID: "tab-2", SessionID: "sess-inherited", Title: "标签 2"},
		},
	})
	tester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(testChildPalette(false)))
		renderer(NativeViewContext{
			Manager:        mgr,
			PluginID:       "com.example.tabs",
			DisplayName:    "Tabs Plugin",
			SlotID:         "tabs-panel",
			SurfaceID:      "surface-inherit-1",
			Slot:           pluginapi.UISlotPanel,
			Kind:           pluginapi.NativeViewChildSession,
			InitialContext: tabsOnlyInit,
		})
	}, 520, 420)
	tester.Advance(16 * time.Millisecond)
	assertNativeNoReactiveIssues(t, tester)

	if !tester.HasText("TAB-CHAT:sess-inherited") {
		t.Fatalf("active tab SessionID was not inherited into interactive ChildPane")
	}
	mu.Lock()
	if len(builtSessions) != 1 || builtSessions[0] != "sess-inherited" {
		mu.Unlock()
		t.Fatalf("expected BuildChildPane called with sess-inherited, got %v", builtSessions)
	}
	mu.Unlock()

	// 2. 显式 Mode=readonly_detail 时即使活跃 Tab 含 SessionID 也不得继承为交互态，仍保持只读详情渲染。
	roInit, _ := json.Marshal(pluginapi.ChildSessionViewState{
		Mode:        pluginapi.ChildSessionModeReadOnlyDetail,
		ActiveTabID: "tab-ro",
		Prompt:      "只读任务输入",
		Tabs: []pluginapi.ChildSessionTabItem{
			{ID: "tab-ro", SessionID: "sess-should-not-inherit", Title: "只读标签"},
		},
	})
	roTester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(testChildPalette(false)))
		renderer(NativeViewContext{
			Manager:        mgr,
			PluginID:       "com.example.tabs",
			DisplayName:    "Tabs Plugin",
			SlotID:         "tabs-panel",
			SurfaceID:      "surface-ro-1",
			Slot:           pluginapi.UISlotPanel,
			Kind:           pluginapi.NativeViewChildSession,
			InitialContext: roInit,
		})
	}, 520, 420)
	roTester.Advance(16 * time.Millisecond)
	assertNativeNoReactiveIssues(t, roTester)
	if !roTester.HasText("只读任务输入") {
		t.Fatalf("readonly_detail prompt missing")
	}
	if childPaneCalls.Load() != 1 {
		t.Fatalf("readonly_detail must not invoke BuildChildPane, got total calls=%d", childPaneCalls.Load())
	}
}
