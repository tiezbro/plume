// adapter_p0_test.go 覆盖 P0 回归测试：静态槽位 slot.invoke RPC 与错误 Toast、ResolveRequestFn 缺省 unsupported、
// 手势令牌限频与跨表面隔离、新增 Contributor 接口（LinkOpener/DeleteNote/ComposerChip/PanelTabMeta/CloseGuard）、
// 缺失 HTML 与原生轻槽位入口、副窗 NewWebView 工厂、BuildToolCard 载荷透传与回退及按 SlotKind 缓存。
package pluginui

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	stateplugins "plume/internal/app/state/extensions/plugins"
	stateprefs "plume/internal/app/state/prefs"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func TestResolveRequestUnsupportedAndGestureRateLimit(t *testing.T) {
	mgr, _, _ := newTestHarness(t) // ResolveRequestFn == nil
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	mgr.nowFn = func() time.Time { return now }

	instA, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.demo.req", SurfaceID: "req-a", Slot: uischema.SlotRequestCard,
	})
	if err != nil {
		t.Fatal(err)
	}
	instB, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.demo.req", SurfaceID: "req-b", Slot: uischema.SlotRequestCard,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. 跨表面令牌必须被拒绝且不消耗目标令牌。
	tokA, err := mgr.IssueGestureToken("com.demo.req", "req-a", instA.Page(), "click")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.HandleBridgeCall(context.Background(), "com.demo.req", "req-b", instB.Page(), BridgeRequest{
		Kind: "request.answer", RequestID: "r1", GestureToken: tokA,
	}); err == nil {
		t.Fatal("cross-surface gestureToken must be rejected")
	}

	// 2. ResolveRequestFn == nil 时消费合法令牌并返回 CodeUnsupported。
	_, err = mgr.HandleBridgeCall(context.Background(), "com.demo.req", "req-a", instA.Page(), BridgeRequest{
		Kind: "request.answer", RequestID: "r1", GestureToken: tokA,
	})
	var apiErr *pluginapi.Error
	if !errors.As(err, &apiErr) || apiErr.Code != pluginapi.CodeUnsupported {
		t.Fatalf("expected CodeUnsupported when ResolveRequestFn is nil, got %v", err)
	}

	// 3. 单表面限频防刷：超过 maxGesturesPerWindow 返回 CodeQuotaExceeded。
	for i := 1; i < maxGesturesPerWindow; i++ {
		if _, err := mgr.IssueGestureToken("com.demo.req", "req-a", instA.Page(), "click"); err != nil {
			t.Fatalf("issue #%d unexpectedly failed: %v", i, err)
		}
	}
	if _, err := mgr.IssueGestureToken("com.demo.req", "req-a", instA.Page(), "click"); !errors.As(err, &apiErr) || apiErr.Code != pluginapi.CodeQuotaExceeded {
		t.Fatalf("expected CodeQuotaExceeded after rate limit, got %v", err)
	}
}

func TestStaticManifestSlotsInvokeUIRPCAndErrorToast(t *testing.T) {
	var toastMu sync.Mutex
	var toasts []string
	rpcCh := make(chan pluginapi.UIRPCRequest, 8)
	var failNext atomic.Bool
	mgr, rt, _ := newTestHarness(t, func(cfg *ManagerConfig) {
		cfg.OnErrorToast = func(msg string) {
			toastMu.Lock()
			toasts = append(toasts, msg)
			toastMu.Unlock()
		}
	})
	rt.rpcFn = func(_ string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
		rpcCh <- req
		if failNext.Load() {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeHandlerError, "boom")
		}
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"ok":true}`)}, nil
	}

	slots := []ExternalSlotEntry{
		{PluginID: "com.demo.act", Origin: "marketplace", DisplayName: "ActPlugin", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotSessionMenuItem, ID: "export", Title: "Export"}},
		{PluginID: "com.demo.act", Origin: "marketplace", DisplayName: "ActPlugin", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotQuoteAction, ID: "ask", Title: "Ask"}},
		{PluginID: "com.demo.act", Origin: "marketplace", DisplayName: "ActPlugin", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotQueueAction, ID: "prio", Title: "Prioritize"}},
		{PluginID: "com.demo.act", Origin: "marketplace", DisplayName: "ActPlugin", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotComposerItem, ID: "quick", Title: "Quick"}},
	}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager: mgr,
		CatalogFn: func() []ExternalSlotEntry {
			return slots
		},
	})
	m := locales.Messages{}

	menuItems := adapter.SessionMenuItems(stateplugins.SidebarSessionReq{SessionID: "s1"}, m)
	quoteItems := adapter.SelectionActions(stateplugins.SelectionActionReq{SessionID: "s1", SelectedText: "hello"}, m)
	queueItems := adapter.QueueActions(stateplugins.QueueActionReq{SessionID: "s1", ItemID: "q1", ItemText: "task"}, m)
	cmdkItems := adapter.CmdKEntries("s1", m)
	if len(menuItems) != 1 || len(quoteItems) != 1 || len(queueItems) != 1 || len(cmdkItems) < 2 {
		t.Fatalf("unexpected static slot items: menu=%d quote=%d queue=%d cmdk=%d", len(menuItems), len(quoteItems), len(queueItems), len(cmdkItems))
	}

	menuItems[0].OnClick()
	quoteItems[0].OnClick()
	queueItems[0].OnClick()
	cmdkItems[0].Run()

	for i := 0; i < 4; i++ {
		select {
		case req := <-rpcCh:
			if req.Method != "slot.invoke" || req.SurfaceID == "" {
				t.Fatalf("expected ui.rpc slot.invoke, got %+v", req)
			}
			var args struct {
				GestureToken string `json:"gestureToken"`
			}
			if err := json.Unmarshal(req.Args, &args); err != nil || !isHostGestureTokenHex(args.GestureToken) {
				t.Fatalf("static slot.invoke #%d must auto-issue 16-byte hex gestureToken, args=%s err=%v", i, string(req.Args), err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for slot.invoke #%d", i)
		}
	}

	// 调用方载荷自带 gestureToken（无论非空还是空白）必须被剥离并替换为宿主单源登记表签发的一次性令牌。
	if _, err := mgr.InvokeStaticSlotSync(context.Background(), "com.demo.act", "ActPlugin", "ask", pluginapi.UISlotQuoteAction, "quote", "s1", map[string]any{
		"text":         "quoted",
		"gestureToken": "explicit-gesture-token-42",
	}); err != nil {
		t.Fatalf("InvokeStaticSlotSync with explicit gestureToken failed: %v", err)
	}
	explicitReq := <-rpcCh
	var explicitArgs struct {
		GestureToken string         `json:"gestureToken"`
		Payload      map[string]any `json:"payload"`
	}
	if err := json.Unmarshal(explicitReq.Args, &explicitArgs); err != nil || !isHostGestureTokenHex(explicitArgs.GestureToken) || explicitArgs.GestureToken == "explicit-gesture-token-42" {
		t.Fatalf("payload gestureToken must be ignored and replaced with host 16-byte hex token, args=%s err=%v", string(explicitReq.Args), err)
	}
	if _, leaked := explicitArgs.Payload["gestureToken"]; leaked {
		t.Fatalf("payload gestureToken must be stripped before forwarding, payload=%+v", explicitArgs.Payload)
	}
	// 静态划选/菜单槽令牌不得越权执行高危动作（send/openExternal/pickDirectory），且调用方代际不得为空。
	if mgr.VerifyHostActionGesture("com.demo.act", "inst-gen-1", "ask", string(uischema.HostActionOpenExternal), "https://example.com", explicitArgs.GestureToken) {
		t.Fatal("static slot token with action=quote must not authorize openExternal")
	}
	if mgr.VerifyHostActionGesture("com.demo.act", "inst-gen-1", "ask", string(uischema.HostActionSend), "s1", explicitArgs.GestureToken) {
		t.Fatal("static slot token with action=quote must not authorize send")
	}
	if mgr.VerifyHostActionGesture("com.demo.act", "inst-gen-1", "ask", string(uischema.HostActionPickDirectory), "s1", explicitArgs.GestureToken) {
		t.Fatal("static slot token with action=quote must not authorize pickDirectory")
	}
	if mgr.VerifyHostActionGesture("com.demo.act", "", "ask", string(uischema.HostActionDraftInSession), "s1", explicitArgs.GestureToken) {
		t.Fatal("static slot verification must reject empty instanceGeneration")
	}
	if !mgr.VerifyHostActionGesture("com.demo.act", "inst-gen-1", "ask", string(uischema.HostActionDraftInSession), "s1", explicitArgs.GestureToken) {
		t.Fatalf("host-issued static slot gestureToken must pass non-high-risk verification")
	}
	if mgr.VerifyHostActionGesture("com.demo.act", "inst-gen-1", "ask", string(uischema.HostActionDraftInSession), "s1", explicitArgs.GestureToken) {
		t.Fatalf("host-issued static slot gestureToken must be single-use")
	}

	// 运行态已有活跃代际时，静态槽位令牌必须绑定该代际，拒绝错代际重放；
	// 仅当 actionID 与 targetID 均精确绑定高危动作与目标时才允许放行。
	rt.mu.Lock()
	rt.activeGenFn = func(pid string) (string, bool) {
		if pid == "com.demo.act" {
			return "inst-gen-active", true
		}
		return "", false
	}
	rt.mu.Unlock()
	if _, err := mgr.InvokeStaticSlotSync(context.Background(), "com.demo.act", "ActPlugin", "ask", pluginapi.UISlotQuoteAction, string(uischema.HostActionOpenExternal), "https://example.com", nil); err != nil {
		t.Fatalf("InvokeStaticSlotSync exact high-risk binding failed: %v", err)
	}
	boundReq := <-rpcCh
	var boundArgs struct {
		GestureToken string `json:"gestureToken"`
	}
	if err := json.Unmarshal(boundReq.Args, &boundArgs); err != nil || !isHostGestureTokenHex(boundArgs.GestureToken) {
		t.Fatalf("expected valid host gestureToken, args=%s err=%v", string(boundReq.Args), err)
	}
	if mgr.VerifyHostActionGesture("com.demo.act", "inst-gen-stale", "ask", string(uischema.HostActionOpenExternal), "https://example.com", boundArgs.GestureToken) {
		t.Fatal("static slot token bound to active generation must reject mismatched generation")
	}
	if mgr.VerifyHostActionGesture("com.demo.act", "inst-gen-active", "ask", string(uischema.HostActionOpenExternal), "https://evil.example", boundArgs.GestureToken) {
		t.Fatal("static slot token bound to openExternal must reject mismatched target")
	}
	if !mgr.VerifyHostActionGesture("com.demo.act", "inst-gen-active", "ask", string(uischema.HostActionOpenExternal), "https://example.com", boundArgs.GestureToken) {
		t.Fatal("static slot token with exact action, target, and generation must succeed")
	}
	rt.mu.Lock()
	rt.activeGenFn = nil
	rt.mu.Unlock()
	if _, err := mgr.InvokeStaticSlotSync(context.Background(), "com.demo.act", "ActPlugin", "prio", pluginapi.UISlotQueueAction, "queue", "s1", map[string]any{
		"itemId":       "q1",
		"gestureToken": "   ",
	}); err != nil {
		t.Fatalf("InvokeStaticSlotSync with blank gestureToken failed: %v", err)
	}
	blankReq := <-rpcCh
	var blankArgs struct {
		GestureToken string         `json:"gestureToken"`
		Payload      map[string]any `json:"payload"`
	}
	if err := json.Unmarshal(blankReq.Args, &blankArgs); err != nil || !isHostGestureTokenHex(blankArgs.GestureToken) {
		t.Fatalf("blank gestureToken must issue host 16-byte hex token, args=%s err=%v", string(blankReq.Args), err)
	}
	if _, leaked := blankArgs.Payload["gestureToken"]; leaked {
		t.Fatalf("blank payload gestureToken must be stripped, payload=%+v", blankArgs.Payload)
	}

	failNext.Store(true)
	if _, err := mgr.InvokeStaticSlotSync(context.Background(), "com.demo.act", "ActPlugin", "export", pluginapi.UISlotSessionMenuItem, "click", "s1", nil); err == nil {
		t.Fatal("expected error from failing slot.invoke")
	}
	toastMu.Lock()
	defer toastMu.Unlock()
	if len(toasts) == 0 || !strings.Contains(toasts[0], "boom") {
		t.Fatalf("expected OnErrorToast on failure, got %v", toasts)
	}
}

func TestAdapterContributorsMetadataExtraSlotsAndCache(t *testing.T) {
	mgr, rt, _ := newTestHarness(t)
	rt.rpcFn = func(_ string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
		switch req.Method {
		case "panel.beforeClose":
			return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"preventClose":true,"message":"unsaved"}`)}, nil
		case "link.open":
			return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"handled":true}`)}, nil
		default:
			return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"ok":true}`)}, nil
		}
	}
	surfState := pluginsurface.NewState(nil)
	surfState.SetSurfaces([]pluginsurface.Surface{
		{
			Owner: "com.demo.ext", OwnerName: "Ext", Generation: "g1", Revision: 1,
			Document: uischema.Document{SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotDeleteNote, ID: "dn1", Title: "Active Worker", Subtitle: "Still syncing"},
		},
		{
			Owner: "com.demo.ext", OwnerName: "Ext", Generation: "g1", Revision: 1,
			Document: uischema.Document{SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotWelcomeLine, ID: "wl1", Title: "Stay curious"},
		},
	})

	var catalogCalls atomic.Int32
	var catalogVer atomic.Uint64
	catalogVer.Store(1)
	slots := []ExternalSlotEntry{
		{PluginID: "com.demo.ext", DisplayName: "Ext", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "home", Title: "Home", Entry: "ui/index.html", NavPlacement: pluginapi.NavPlacementTopBar, DefaultNavSlot: pluginapi.NavSlotTopBar}},
		{PluginID: "com.demo.ext", DisplayName: "Ext", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "inspect", Title: "Inspect", Entry: "ui/panel.html", MultiInstance: true}},
		{PluginID: "com.demo.ext", DisplayName: "Ext", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotLinkOpener, ID: "opener"}},
		{PluginID: "com.demo.ext", DisplayName: "Ext", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotRequestCard, ID: "approval", Entry: "ui/req.html", Tools: []string{"bash"}}},
		{PluginID: "com.demo.ext", DisplayName: "Ext", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotCodeBlock, ID: "mermaid", Entry: "ui/code.html", Languages: []string{"mermaid"}}},
		{PluginID: "com.demo.ext", DisplayName: "Ext", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotDocumentViewer, ID: "pdf", Entry: "ui/doc.html", Extensions: []string{".pdf"}}},
		{PluginID: "com.demo.ext", DisplayName: "Ext", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotConversationCard, ID: "summary", Entry: "ui/conv.html"}},
	}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager: mgr, Surfaces: surfState,
		CatalogVersionFn: func() uint64 { return catalogVer.Load() },
		CatalogFn: func() []ExternalSlotEntry {
			catalogCalls.Add(1)
			return slots
		},
	})
	m := locales.Messages{}

	// 1. CatalogVersionFn 命中缓存，多次查询零重复扫描。
	_ = adapter.RailPages(m)
	_ = adapter.PanelSpecs(m)
	_ = adapter.MatchCodeBlock(stateplugins.CodeBlockReq{Language: "MERMAID"})
	if catalogCalls.Load() != 1 {
		t.Fatalf("expected cached single CatalogFn scan, got %d", catalogCalls.Load())
	}

	// 2. 动态 Badge/Title/Unread 穿透 RailPages 与 PanelTabMeta。
	mgr.SetSlotBadge("com.demo.ext", "home", 9)
	if pages := adapter.RailPages(m); len(pages) != 1 || pages[0].BadgeCount != 9 ||
		pages[0].NavPlacement != stateplugins.RailNavPlacementTopBar ||
		pages[0].DefaultNavSlot != stateplugins.RailNavSlotTopBar {
		t.Fatalf("expected live BadgeCount=9 and navPlacement/defaultNavSlot forwarded in RailPages, got %+v", pages)
	}
	panelKind := externalSlotKey("com.demo.ext", "inspect")
	mgr.SetSlotTitle("com.demo.ext", panelSurfaceID(panelKind, 4, true), "Inspect (4)")
	mgr.SetSlotUnread("com.demo.ext", panelSurfaceID(panelKind, 4, true), true)
	if meta, ok := adapter.PanelTabMeta(4, panelKind, m); !ok || meta.Title != "Inspect (4)" || !meta.Unread {
		t.Fatalf("unexpected PanelTabMeta: ok=%v meta=%+v", ok, meta)
	}

	// 3. PanelTabCloseGuard 触发 ui.rpc panel.beforeClose 并接管关闭。
	panelSID := panelSurfaceID(panelKind, 4, true)
	if _, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.demo.ext", SurfaceID: panelSID, Slot: uischema.SlotPanel, Entry: "ui/panel.html",
	}); err != nil {
		t.Fatal(err)
	}
	if !adapter.InterceptClosePanelTab(4, panelKind, func() {}) {
		t.Fatal("expected PanelTabCloseGuard to intercept close when panel.beforeClose prevents close")
	}
	if !adapter.PanelConsumesEscape(4, panelKind) {
		t.Fatal("expected PanelConsumesEscape true while close confirmation is pending")
	}
	adapter.CleanupPanelTab(4, panelKind)
	if adapter.PanelConsumesEscape(4, panelKind) {
		t.Fatal("CleanupPanelTab must clear pending close prompt")
	}

	// 4. LinkOpenerContributor（forceExternal=true 让渡系统浏览器，false 由外部插件接管）。
	if handled, err := adapter.OpenLink("https://example.com", "s1", true); handled || err != nil {
		t.Fatalf("forceExternal link must not be hijacked: handled=%v err=%v", handled, err)
	}
	if handled, err := adapter.OpenLink("https://example.com", "s1", false); !handled || err != nil {
		t.Fatalf("expected link_opener plugin to handle link: handled=%v err=%v", handled, err)
	}

	// 5. DeleteNoteContributor 与 WelcomeLineContributor。
	if note, ok := adapter.NativeSessionDeleteNoteOnUI(); !ok || note.Title != "Active Worker" || note.Detail != "Still syncing" {
		t.Fatalf("unexpected NativeSessionDeleteNoteOnUI: ok=%v note=%+v", ok, note)
	}
	if !adapter.HasWelcomeLine() {
		t.Fatal("expected HasWelcomeLine true")
	}
	if text, ready := adapter.CurrentWelcomeLine("zh-Hans"); !ready || text != "Stay curious" {
		t.Fatalf("unexpected CurrentWelcomeLine: text=%q ready=%v", text, ready)
	}

	// 6. 新增 HTML 槽位匹配（request_card/code_block/document_viewer/conversation_card）。
	if !adapter.MatchRequestCard(stateplugins.RequestCardReq{ToolName: "bash"}) ||
		!adapter.MatchCodeBlock(stateplugins.CodeBlockReq{Language: "mermaid"}) ||
		!adapter.MatchDocumentViewer(stateplugins.DocumentViewerReq{FilePath: "/tmp/spec.PDF"}) ||
		!adapter.MatchConversationCard(stateplugins.ConversationCardReq{}) {
		t.Fatal("expected all extra HTML slots to match declared manifests")
	}
}

func TestPopoutPanelWebViewFactoryAndToolCardPayloadFallback(t *testing.T) {
	mgr, rt, _ := newTestHarness(t)

	// 1. 副窗挂载尊重 req.NewWebView 且绝不误用主窗工厂。
	popoutCalled := false
	var gotPopoutOpts mygo.WebViewOptions
	_, err := mgr.EnsureMounted(new(mygo.Window), SurfaceDescriptor{
		PluginID: "com.demo.pop", SurfaceID: "ext:com.demo.pop:p:1", Slot: uischema.SlotPanel,
		Popout: true, WindowID: "win-pop-1",
		NewWebView: func(opts mygo.WebViewOptions) *mygo.WebView {
			popoutCalled = true
			gotPopoutOpts = opts
			return nil
		},
	})
	if !popoutCalled || !errors.Is(err, ErrWebViewUnavailable) {
		t.Fatalf("expected popout NewWebView invoked without main-window fallback: called=%v err=%v", popoutCalled, err)
	}
	if !gotPopoutOpts.Page.Untrusted || gotPopoutOpts.Page.Session == nil || gotPopoutOpts.Page.DevTools != mygo.DevToolsDisabled {
		t.Fatalf("popout WebViewOptions violated isolation: %+v", gotPopoutOpts.Page)
	}

	// 2. BuildToolCard 透传 Input/Result/Details/Status 至 MountUI 初始载荷，无可用 WebView 时回退 BuildFallback。
	slots := []ExternalSlotEntry{
		{PluginID: "com.demo.tool", DisplayName: "ToolUI", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotToolCard, ID: "jira", Title: "Jira", Entry: "ui/card.html", Tools: []string{"jira_issue"}}},
	}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		CatalogFn: func() []ExternalSlotEntry { return slots },
	})
	req := stateplugins.ToolCardReq{
		SessionID: "s1", CallID: "call-42", ToolName: "jira_issue",
		Input:   json.RawMessage(`{"key":"PLM-1"}`),
		Result:  "resolved",
		Details: json.RawMessage(`{"priority":"P0"}`),
		Status:  "done",
	}
	ctxBytes := buildToolCardContext(req)
	if _, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.demo.tool", SurfaceID: "ext:com.demo.tool:jira:call-42", SlotID: "jira",
		Slot: uischema.SlotToolCard, SessionID: "s1", InitialContext: ctxBytes,
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case mReq := <-rt.mountCh:
		var parsed map[string]any
		if err := json.Unmarshal(mReq.Context, &parsed); err != nil {
			t.Fatalf("unmarshal MountUI context failed: %v", err)
		}
		if parsed["status"] != "done" || parsed["result"] != "resolved" || parsed["input"] == nil || parsed["details"] == nil {
			t.Fatalf("MountUI missing tool card payload fields: %s", string(mReq.Context))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for MountUI with ToolCard context")
	}

	// 3. BuildToolCard 在原生 WebView 不可用时触发 req.BuildFallback()，且无响应式缺陷。
	fallbackHit := false
	req.BuildFallback = func() { fallbackHit = true }
	pal := theme.Compute(false, s.Color{}, 0.5)
	pal.Reduced = true
	tt := ui.NewTester(func() {
		adapter.BuildToolCard(locales.Messages{}, req)
	}, 480, 320)
	tt.Frame()
	if !fallbackHit {
		t.Fatal("expected BuildToolCard to invoke req.BuildFallback on mount failure")
	}
	assertNoReactiveIssues(t, tt)

	// 4. document_viewer 绑定路径供 ResolveDocumentFile 校验。
	docFile := filepath.Join(t.TempDir(), "report.pdf")
	if err := os.WriteFile(docFile, []byte("%PDF-1.7"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.demo.doc", SurfaceID: "ext:com.demo.doc:pdf:v1", Slot: uischema.SlotDocumentViewer, DocumentPath: docFile,
	}); err != nil {
		t.Fatal(err)
	}
	if got, ok := mgr.ResolveDocumentFile("com.demo.doc", "ext:com.demo.doc:pdf:v1", docFile); !ok || filepath.Base(got) != "report.pdf" {
		t.Fatalf("expected ResolveDocumentFile to succeed for mounted document_viewer, got %q ok=%v", got, ok)
	}
}

func TestNativeSettingsSlotHasSettingsAndDeduplicatedMount(t *testing.T) {
	mgr, rt, _ := newTestHarness(t)
	surfaces := pluginsurface.NewState(nil)
	slots := []ExternalSlotEntry{
		{
			PluginID: "com.demo.native", DisplayName: "NativePlugin", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotNativeSettings, ID: "settings", Title: "Native Settings"},
		},
	}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		Surfaces:  surfaces,
		CatalogFn: func() []ExternalSlotEntry { return slots },
	})
	if !adapter.HasPluginSettings("com.demo.native") {
		t.Fatal("expected HasPluginSettings=true for declared native_settings slot before first publish")
	}

	// 同代际重复触发 EnsureNativeSlotMounted 仅发送一次 MountUI。
	adapter.ensureNativeSettingsMounted(slots)
	adapter.ensureNativeSettingsMounted(slots)
	select {
	case req := <-rt.mountCh:
		if req.Kind != pluginapi.UISlotNativeSettings || req.SlotID != "settings" || req.SurfaceID != "ext:com.demo.native:settings" {
			t.Fatalf("unexpected native_settings MountUI request: %+v", req)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for native_settings MountUI")
	}
	select {
	case extra := <-rt.mountCh:
		t.Fatalf("expected deduplicated MountUI, got extra %+v", extra)
	case <-time.After(60 * time.Millisecond):
	}

	// 停用卸载后应清空去重状态，允许重新挂载。
	mgr.UnmountPlugin("com.demo.native", UnmountAllMountSeq)
	adapter.ensureNativeSettingsMounted(slots)
	select {
	case req := <-rt.mountCh:
		if req.Kind != pluginapi.UISlotNativeSettings || req.SlotID != "settings" {
			t.Fatalf("unexpected re-mount request after UnmountPlugin: %+v", req)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for native_settings re-mount after UnmountPlugin")
	}

	// 实例异常退出/空闲回收触发 ClearNativeMounts 后，同代际也应清理去重标记并允许自动重挂，避免永久卡在加载中。
	mgr.ClearNativeMounts("com.demo.native", 0, 0)
	adapter.ensureNativeSettingsMounted(slots)
	select {
	case req := <-rt.mountCh:
		if req.Kind != pluginapi.UISlotNativeSettings || req.SlotID != "settings" {
			t.Fatalf("unexpected re-mount request after ClearNativeMounts: %+v", req)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for native_settings re-mount after ClearNativeMounts")
	}
}

func TestSessionMarkRowDecorationAndSessionBadgesNoDuplicate(t *testing.T) {
	mgr, _, _ := newTestHarness(t)
	surfState := pluginsurface.NewState(nil)
	surfState.SetSurfaces([]pluginsurface.Surface{
		{
			Owner:     "com.demo.cards",
			OwnerName: "Demo Cards",
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotSessionMark,
				ID:            "row:sess-done",
				Badge:         "02:27",
				Icon:          "check",
				Nodes:         []uischema.Node{{Kind: uischema.NodeBadge, Label: "done", Tone: uischema.ToneSuccess}},
			},
		},
	})
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:  mgr,
		Surfaces: surfState,
	})
	m := locales.Messages{}

	// 1. PluginSurfaces.SessionRowDecoration 直接命中绿色 02:27 胶囊，且不重复出现在 SessionBadges。
	dec, ok := surfState.SessionRowDecoration("sess-done")
	if !ok || !dec.Active || dec.Tone != pluginsurface.ToneSuccess || !dec.HasPill || dec.PillText != "02:27" || dec.PillIcon != "check" {
		t.Fatalf("expected SessionRowDecoration for sess-done, ok=%v dec=%+v", ok, dec)
	}
	if badges := adapter.SessionBadges(stateplugins.SidebarSessionReq{SessionID: "sess-done"}, m); len(badges) != 0 {
		t.Fatalf("row:-prefixed session_mark must not duplicate in SessionBadges, got %+v", badges)
	}
	// 2. 不匹配其他会话 ID。
	if other, hit := surfState.SessionRowDecoration("sess-other"); hit || other.Active {
		t.Fatalf("unrelated session must not be decorated, hit=%v dec=%+v", hit, other)
	}
}

func TestWelcomeLineSlotOnDemandMountAndDisabled(t *testing.T) {
	mgr, rt, _ := newTestHarness(t)
	surfaces := pluginsurface.NewState(nil)
	slots := []ExternalSlotEntry{
		{
			PluginID: "com.demo.welcome", DisplayName: "Welcome", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotWelcomeLine, ID: "daily", Title: "Welcome Line"},
		},
	}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		Surfaces:  surfaces,
		CatalogFn: func() []ExternalSlotEntry { return slots },
	})

	// 1. 已声明槽位但尚未推送首份文档：HasWelcomeLine=true，CurrentWelcomeLine 返回 ("", false) 留占位。
	if !adapter.HasWelcomeLine() {
		t.Fatal("expected HasWelcomeLine=true for declared welcome_line slot before first publish")
	}
	if text, ready := adapter.CurrentWelcomeLine("zh-Hans"); ready || text != "" {
		t.Fatalf("expected pending placeholder before first publish, got text=%q ready=%v", text, ready)
	}

	// 2. 连续调用 RefreshWelcomeLine 应按 (surfaceID, generation) 去重仅发送一次 MountUI。
	adapter.RefreshWelcomeLine(context.Background(), "zh-Hans")
	adapter.RefreshWelcomeLine(context.Background(), "zh-Hans")
	select {
	case req := <-rt.mountCh:
		if req.Kind != pluginapi.UISlotWelcomeLine || req.SlotID != "daily" || req.SurfaceID != "ext:com.demo.welcome:daily" {
			t.Fatalf("unexpected welcome_line MountUI request: %+v", req)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for welcome_line MountUI")
	}
	select {
	case extra := <-rt.mountCh:
		t.Fatalf("expected deduplicated welcome_line MountUI, got extra %+v", extra)
	case <-time.After(60 * time.Millisecond):
	}

	// 3. 插件推送文案后返回就绪文本。
	surfaces.SetSurfaces([]pluginsurface.Surface{{
		Owner: "com.demo.welcome", OwnerName: "Welcome", Generation: "g1", Revision: 1,
		Document: uischema.Document{SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotWelcomeLine, ID: "daily", Title: "Stay calm"},
	}})
	if text, ready := adapter.CurrentWelcomeLine("zh-Hans"); !ready || text != "Stay calm" {
		t.Fatalf("expected published welcome_line text, got text=%q ready=%v", text, ready)
	}

	// 4. 插件显式推送 Disabled 文档时视为已就绪且留空，不再卡在 loading 占位态。
	surfaces.SetSurfaces([]pluginsurface.Surface{{
		Owner: "com.demo.welcome", OwnerName: "Welcome", Generation: "g1", Revision: 2,
		Document: uischema.Document{SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotWelcomeLine, ID: "daily", Badge: "hidden", Icon: "sparkles", Disabled: true},
	}})
	if text, ready := adapter.CurrentWelcomeLine("zh-Hans"); !ready || text != "" {
		t.Fatalf("expected disabled welcome_line to return ready empty, got text=%q ready=%v", text, ready)
	}

	// 5. 空闲回收或停用清态后应允许再次挂载。
	surfaces.SetSurfaces(nil)
	mgr.ClearNativeMounts("com.demo.welcome", 0, 0)
	adapter.RefreshWelcomeLine(context.Background(), "zh-Hans")
	select {
	case req := <-rt.mountCh:
		if req.Kind != pluginapi.UISlotWelcomeLine || req.SlotID != "daily" {
			t.Fatalf("unexpected re-mount request after ClearNativeMounts: %+v", req)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for welcome_line re-mount after ClearNativeMounts")
	}
}

func TestGeneralSettingsSlotOnDemandMountAndRender(t *testing.T) {
	mgr, rt, _ := newTestHarness(t)
	surfaces := pluginsurface.NewState(nil)
	slots := []ExternalSlotEntry{
		{
			PluginID: "com.demo.general", DisplayName: "Demo", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotGeneralSettings, ID: "general-settings", Title: "Demo General", Icon: "git-fork"},
		},
	}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		Surfaces:  surfaces,
		CatalogFn: func() []ExternalSlotEntry { return slots },
	})

	// 1. 连续调用 RefreshGeneralSettings 应按 (surfaceID, generation) 去重仅发送一次 MountUI。
	adapter.RefreshGeneralSettings()
	adapter.RefreshGeneralSettings()
	select {
	case req := <-rt.mountCh:
		if req.Kind != pluginapi.UISlotGeneralSettings || req.SlotID != "general-settings" || req.SurfaceID != "ext:com.demo.general:general-settings" {
			t.Fatalf("unexpected general_settings MountUI request: %+v", req)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for general_settings MountUI")
	}
	select {
	case extra := <-rt.mountCh:
		t.Fatalf("expected deduplicated general_settings MountUI, got extra %+v", extra)
	case <-time.After(60 * time.Millisecond):
	}

	// 2. 文档发布后 BuildGeneralSettingsRows 实时渲染嵌入式行，不产生左侧动态导航项。
	if nav := adapter.SettingsNavEntries(locales.In("zh-Hans")); len(nav) != 0 {
		t.Fatalf("general_settings 不应注册独立左侧导航项，got=%+v", nav)
	}
	surfaces.SetSurfaces([]pluginsurface.Surface{{
		Owner: "com.demo.general", OwnerName: "Demo", Generation: "g1", SurfaceID: "general-settings", SlotID: "general-settings", Revision: 1,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotGeneralSettings,
			ID:            "general-settings",
			Icon:          "git-fork",
			Nodes: []uischema.Node{
				{Kind: uischema.NodeToggle, ID: "demo_flag", Label: "常规页插件开关", Tooltip: "嵌入常规页的插件行", Value: true, SubmitOnChange: true},
			},
		},
	}})

	tt := ui.NewTester(func() {
		p := theme.Compute(true, theme.AccentBlue, 0.5)
		p.Reduced = true
		theme.Bind(ui.NewSignal(p))
		adapter.BuildGeneralSettingsRows()
	}, 640, 220)
	defer tt.Close()
	tt.Frame()
	if !tt.HasText("常规页插件开关") || !tt.HasText("嵌入常规页的插件行") {
		t.Fatalf("BuildGeneralSettingsRows 未渲染目标行，texts=%q", tt.Texts())
	}
	assertNoReactiveIssues(t, tt)
}

func assertNoReactiveIssues(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected Untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected OwnedWrites: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected StaticEffects: %v", se)
	}
}

func TestPanelCloseOverlayAndOcclusionReactive(t *testing.T) {
	mgr, rt, _ := newTestHarness(t)
	rt.rpcFn = func(_ string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
		if req.Method == "panel.beforeClose" {
			return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"preventClose":true,"message":"存在未保存草稿"}`)}, nil
		}
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"ok":true}`)}, nil
	}
	panelKind := externalSlotKey("com.demo.ext", "inspect")
	slots := []ExternalSlotEntry{
		{PluginID: "com.demo.ext", DisplayName: "DemoExt", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "inspect", Title: "Inspector", Entry: "ui/panel.html"}},
	}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		CatalogFn: func() []ExternalSlotEntry { return slots },
	})
	if _, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.demo.ext", SurfaceID: panelKind, Slot: uischema.SlotPanel, Entry: "ui/panel.html",
	}); err != nil {
		t.Fatal(err)
	}

	pal := theme.Compute(false, s.Hex("#3B82F6"), 0.5)
	pal.Reduced = true
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			adapter.BuildHTMLSurfaceWithFallback(SurfaceDescriptor{
				PluginID: "com.demo.ext", DisplayName: "DemoExt", SurfaceID: panelKind,
				Slot: uischema.SlotPanel, Title: "Panel Surface", Entry: "ui/panel.html",
			}, 0, 200, func() {
				ui.Text("panel-fallback")
			})
			adapter.BuildHTMLSurfaceWithFallback(SurfaceDescriptor{
				PluginID: "com.demo.ext", DisplayName: "DemoExt", SurfaceID: "ext:com.demo.ext:settings",
				Slot: uischema.SlotSettings, Title: "Settings Surface", Entry: "ui/settings.html",
			}, 0, 200, func() {
				ui.Text("settings-fallback")
			})
		})
		adapter.BuildPanelTabOverlay(locales.In("zh-Hans"))
	}, 640, 560)
	tt.Frame()

	// 1. 初始未遮挡：两条视图均未进入遮挡占位，进入无头 fallback。
	if !tt.HasText("panel-fallback") || !tt.HasText("settings-fallback") {
		t.Fatalf("expected fallback texts before occlusion, got %v", tt.Texts())
	}

	// 2. 打开设置弹窗：SlotPanel 切至遮挡占位盒，SlotSettings 保持可见不受自身弹窗遮挡。
	mgr.SetOcclusionState(false, true, false)
	tt.Frame()
	if !tt.HasText("Panel Surface") || tt.HasText("panel-fallback") {
		t.Fatalf("SlotPanel must switch to occlusion placeholder under settingsModalOpen, got %v", tt.Texts())
	}
	if !tt.HasText("settings-fallback") {
		t.Fatalf("SlotSettings must remain unoccluded under settingsModalOpen, got %v", tt.Texts())
	}

	// 3. 打开设置上方二级弹窗：SlotSettings 也切入遮挡占位；全关后双双恢复。
	mgr.SetOcclusionState(false, true, true)
	tt.Frame()
	if !tt.HasText("Settings Surface") || tt.HasText("settings-fallback") {
		t.Fatalf("SlotSettings must be occluded under secondaryAboveSettings, got %v", tt.Texts())
	}
	mgr.SetOcclusionState(false, false, false)
	tt.Frame()
	if !tt.HasText("panel-fallback") || !tt.HasText("settings-fallback") {
		t.Fatalf("both surfaces must recover after occlusion clears, got %v", tt.Texts())
	}

	// 4. 触发关闭守卫弹窗：响应式展示，点「取消」关闭且不调 confirmClose；再次触发点「仍然关闭」触发 confirmClose。
	confirmed := 0
	if !adapter.InterceptClosePanelTab(1, panelKind, func() { confirmed++ }) {
		t.Fatal("expected InterceptClosePanelTab true")
	}
	tt.Frame()
	if !tt.HasText("Inspector") || !tt.HasText("存在未保存草稿") {
		t.Fatalf("expected close confirmation overlay rendered, got %v", tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click cancel failed: %v", err)
	}
	tt.Frame()
	if tt.HasText("存在未保存草稿") || confirmed != 0 || adapter.PanelConsumesEscape(1, panelKind) {
		t.Fatalf("cancel must dismiss overlay without confirming: confirmed=%d texts=%v", confirmed, tt.Texts())
	}

	if !adapter.InterceptClosePanelTab(1, panelKind, func() { confirmed++ }) {
		t.Fatal("expected second InterceptClosePanelTab true")
	}
	tt.Frame()
	if err := tt.Click(locales.In("zh-Hans").BrowserCloseTab()); err != nil {
		t.Fatalf("click confirm failed: %v", err)
	}
	tt.Frame()
	if tt.HasText("存在未保存草稿") || confirmed != 1 {
		t.Fatalf("confirm must dismiss overlay and call confirmClose once: confirmed=%d texts=%v", confirmed, tt.Texts())
	}
	assertNoReactiveIssues(t, tt)
}

func TestBuiltinRailPagesAndPanelSpecsEnglishLocaleNoChineseResidual(t *testing.T) {
	mgr, _, _ := newTestHarness(t)
	var catalogVer atomic.Uint64
	catalogVer.Store(1)
	slots := []ExternalSlotEntry{
		{PluginID: "plume.scheduled", Origin: "builtin", DisplayName: "定时任务", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "scheduled", Title: "定时任务", Order: 10}},
		{PluginID: "plume.image", Origin: "builtin", DisplayName: "AI 生图与画廊", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "gallery", Title: "画廊", Order: 20}},
		{PluginID: "plume.ssh", Origin: "builtin", DisplayName: "SSH", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "ssh", Title: "SSH", Order: 30}},
		{PluginID: "plume.pull-requests", Origin: "builtin", DisplayName: "拉取请求", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "pull-requests", Title: "拉取请求", Order: 40}},
		{PluginID: "plume.side-chat", Origin: "builtin", DisplayName: "侧边聊天", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "side-chat", Title: "侧边聊天", MultiInstance: true, Order: 10}},
		{PluginID: "plume.subagents", Origin: "builtin", DisplayName: "子智能体", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "subagents", Title: "子智能体", Order: 20}},
		{PluginID: "plume.preview", Origin: "builtin", DisplayName: "交互网页预览", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "preview-panel", Title: "交互预览", Order: 30}},
		{PluginID: "plume.browser", Origin: "builtin", DisplayName: "内置浏览器", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "browser-panel", Title: "浏览器", Order: 40}},
		{PluginID: "com.acme.custom", Origin: "market", DisplayName: "自定义外置插件", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "custom", Title: "自定义面板", Entry: "ui/index.html", Order: 50}},
	}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:          mgr,
		CatalogVersionFn: func() uint64 { return catalogVer.Load() },
		CatalogFn:        func() []ExternalSlotEntry { return slots },
	})

	zh, en := locales.In("zh-Hans"), locales.In("en")
	hasHan := func(text string) bool {
		for _, r := range text {
			if unicode.Is(unicode.Han, r) {
				return true
			}
		}
		return false
	}

	zhPages := adapter.RailPages(zh)
	enPages1 := adapter.RailPages(en)
	enPages2 := adapter.RailPages(en)
	if len(enPages1) != 4 || &enPages1[0] != &enPages2[0] || cap(enPages1) != len(enPages1) {
		t.Fatalf("English RailPages must reuse clipped backing array: len=%d cap=%d", len(enPages1), cap(enPages1))
	}
	wantZHPage := map[string]string{
		stateprefs.SidebarShortcutScheduled:    "定时任务",
		stateprefs.SidebarShortcutGallery:      "画廊",
		stateprefs.SidebarShortcutSSH:          "SSH",
		stateprefs.SidebarShortcutPullRequests: "拉取请求",
	}
	for _, p := range zhPages {
		if want := wantZHPage[p.ID]; p.Title != want {
			t.Fatalf("zh RailPage %q mismatch: got=%q want=%q", p.ID, p.Title, want)
		}
	}
	wantENPage := map[string]string{
		stateprefs.SidebarShortcutScheduled:    en.EnvSectionWakeups(),
		stateprefs.SidebarShortcutGallery:      en.GalleryPageTitle(),
		stateprefs.SidebarShortcutSSH:          en.SshRailTitle(),
		stateprefs.SidebarShortcutPullRequests: en.PrPageTitle(),
	}
	for _, p := range enPages1 {
		if want := wantENPage[p.ID]; p.Title != want {
			t.Fatalf("en RailPage %q mismatch: got=%q want=%q", p.ID, p.Title, want)
		}
		if hasHan(p.Title) || hasHan(p.Tooltip) {
			t.Fatalf("en RailPage %q still contains Chinese: %+v", p.ID, p)
		}
	}

	zhPanels := adapter.PanelSpecs(zh)
	enPanels1 := adapter.PanelSpecs(en)
	enPanels2 := adapter.PanelSpecs(en)
	if len(enPanels1) != 5 || &enPanels1[0] != &enPanels2[0] || cap(enPanels1) != len(enPanels1) {
		t.Fatalf("English PanelSpecs must reuse clipped backing array: len=%d cap=%d", len(enPanels1), cap(enPanels1))
	}
	wantZHPanel := map[string]string{
		stateprefs.CanonicalPanelKindSideChat:  "侧边聊天",
		stateprefs.CanonicalPanelKindSubagents: "子智能体",
		canonicalPanelKindPreview:              "交互预览",
		canonicalPanelKindBrowser:              "浏览器",
		"ext:com.acme.custom:custom":           "自定义面板",
	}
	for _, sp := range zhPanels {
		if want := wantZHPanel[sp.Kind]; sp.Title != want {
			t.Fatalf("zh PanelSpec %q mismatch: got=%q want=%q", sp.Kind, sp.Title, want)
		}
	}
	wantENPanel := map[string]string{
		stateprefs.CanonicalPanelKindSideChat:  "Side Chat",
		stateprefs.CanonicalPanelKindSubagents: en.ContextSegSubagents(),
		canonicalPanelKindPreview:              en.PreviewWebPanelTitle(),
		canonicalPanelKindBrowser:              en.BrowserPanelTitle(),
		"ext:com.acme.custom:custom":           "自定义面板",
	}
	for _, sp := range enPanels1 {
		if want := wantENPanel[sp.Kind]; sp.Title != want {
			t.Fatalf("en PanelSpec %q mismatch: got=%q want=%q", sp.Kind, sp.Title, want)
		}
		if sp.Kind != "ext:com.acme.custom:custom" && (hasHan(sp.Title) || hasHan(sp.Description)) {
			t.Fatalf("en builtin PanelSpec %q still contains Chinese: %+v", sp.Kind, sp)
		}
	}
}

func TestBuildPluginSettingsBodyReactiveMountFromEmptyToPublished(t *testing.T) {
	mgr, rt, _ := newTestHarness(t)
	surfaces := pluginsurface.NewState(nil)
	slots := []ExternalSlotEntry{{
		PluginID:    "com.demo.acp",
		DisplayName: "ACP CLI Engines",
		Generation:  "gen1",
		Slot:        pluginapi.UISlotDecl{Kind: pluginapi.UISlotNativeSettings, ID: "acp-settings", Title: "ACP CLI Engines"},
	}}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		Surfaces:  surfaces,
		CatalogFn: func() []ExternalSlotEntry { return slots },
	})

	buildCalls := 0
	tester := ui.NewTester(func() {
		buildCalls++
		p := theme.Compute(false, s.Hex("#3B82F6"), 0)
		theme.With(p, func() {
			adapter.BuildPluginSettingsBody("com.demo.acp")
		})
	}, 820, 640)
	defer tester.Close()

	// 1. 首次打开配置页时插件尚未首推文档：应发出 MountUI 并展示骨架占位。
	tester.Frame()
	select {
	case req := <-rt.mountCh:
		if req.Kind != pluginapi.UISlotNativeSettings || req.SlotID != "acp-settings" {
			t.Fatalf("unexpected native_settings MountUI: %+v", req)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for native_settings MountUI")
	}
	if tester.HasText("CLI 路径配置") {
		t.Fatalf("文档未到达前不应出现表单文本，texts=%v", tester.Texts())
	}

	// 2. 插件异步响应 MountUI 发布文档后，无需二次点击或重建外层即可原地切出配置表单。
	surfaces.SetSurfaces([]pluginsurface.Surface{{
		Owner:      "com.demo.acp",
		OwnerName:  "ACP CLI Engines",
		Generation: "gen1",
		SurfaceID:  "ext:com.demo.acp:acp-settings",
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotNativeSettings,
			ID:            "acp-settings",
			Title:         "CLI 路径配置",
			Nodes: []uischema.Node{
				{Kind: uischema.NodeText, Text: "Antigravity CLI 可执行路径"},
			},
		},
	}})
	tester.Frame()
	if !tester.HasText("CLI 路径配置") || !tester.HasText("Antigravity CLI 可执行路径") {
		t.Fatalf("首开后异步到达的 native_settings 文档应原地渲染，texts=%v", tester.Texts())
	}
	if buildCalls != 1 {
		t.Fatalf("文档到达应由响应式列表原地更新，不应重建整棵测试根视图：buildCalls=%d", buildCalls)
	}
	if got := tester.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected Untracked reads: %v", got)
	}
	if got := tester.OwnedWrites(); len(got) > 0 {
		t.Fatalf("unexpected OwnedWrites: %v", got)
	}
	if got := tester.StaticEffects(); len(got) > 0 {
		t.Fatalf("unexpected StaticEffects: %v", got)
	}
}

func hasRoleStatusNode(tt *ui.Tester) bool {
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleStatus {
			return true
		}
	}
	return false
}

func TestBuildPluginSettingsBodyHidesSkeletonOnMountFailureAndGraceExpiry(t *testing.T) {
	// 1. MountUI 失败：首帧加载中显示骨架，失败后立即撤除骨架并将 HasPluginSettings 收敛为 false；
	//    若后续插件推送了文档，应重新变为可用并原地渲染配置表单。
	t.Run("mount_failure", func(t *testing.T) {
		rt := newFakeRuntime()
		unblockMount := make(chan struct{})
		rt.mountFn = func(_ context.Context, _ string, _ pluginapi.UIMountRequest) (json.RawMessage, string, error) {
			<-unblockMount
			return nil, "", pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "startup deadline exceeded")
		}
		invalidated := make(chan struct{}, 8)
		mgr := NewManager(ManagerConfig{
			Runtime: rt,
			OnInvalidate: func() {
				select {
				case invalidated <- struct{}{}:
				default:
				}
			},
		})
		t.Cleanup(mgr.Close)

		surfaces := pluginsurface.NewState(nil)
		slots := []ExternalSlotEntry{{
			PluginID:    "com.demo.failing",
			DisplayName: "Failing ACP",
			Generation:  "gen1",
			Slot:        pluginapi.UISlotDecl{Kind: pluginapi.UISlotNativeSettings, ID: "acp-settings", Title: "Failing ACP"},
		}}
		adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
			Manager:   mgr,
			Surfaces:  surfaces,
			CatalogFn: func() []ExternalSlotEntry { return slots },
		})

		tester := ui.NewTester(func() {
			p := theme.Compute(false, s.Hex("#3B82F6"), 0)
			theme.With(p, func() {
				adapter.BuildPluginSettingsBody("com.demo.failing")
			})
		}, 820, 640)
		defer tester.Close()

		tester.Frame()
		select {
		case <-rt.mountCh:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for native_settings MountUI")
		}
		if !hasRoleStatusNode(tester) {
			t.Fatal("MountUI 进行中应展示加载骨架屏")
		}
		if !adapter.HasPluginSettings("com.demo.failing") {
			t.Fatal("MountUI 进行中 HasPluginSettings 应保持 true")
		}

		close(unblockMount)
		select {
		case <-invalidated:
		case <-time.After(2 * time.Second):
			t.Fatal("MountUI 失败后应触发 OnInvalidate 通知界面撤除骨架屏")
		}
		tester.Frame()
		if hasRoleStatusNode(tester) {
			t.Fatal("MountUI 失败后不得继续滞留骨架屏")
		}
		if adapter.HasPluginSettings("com.demo.failing") {
			t.Fatal("MountUI 失败且无已发布文档时 HasPluginSettings 应返回 false")
		}

		// 若插件晚到发布了配置文档，应立即恢复可用并原地渲染表单。
		surfaces.SetSurfaces([]pluginsurface.Surface{{
			Owner:      "com.demo.failing",
			OwnerName:  "Failing ACP",
			Generation: "gen1",
			SurfaceID:  "ext:com.demo.failing:acp-settings",
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotNativeSettings,
				ID:            "acp-settings",
				Title:         "延迟恢复配置",
				Nodes:         []uischema.Node{{Kind: uischema.NodeText, Text: "已恢复展示"}},
			},
		}})
		tester.Frame()
		if !adapter.HasPluginSettings("com.demo.failing") || !tester.HasText("延迟恢复配置") {
			t.Fatalf("晚到推送配置文档后应恢复可用并渲染表单，has=%v texts=%v", adapter.HasPluginSettings("com.demo.failing"), tester.Texts())
		}
		if got := tester.Untracked(); len(got) > 0 {
			t.Fatalf("unexpected Untracked reads: %v", got)
		}
		if got := tester.OwnedWrites(); len(got) > 0 {
			t.Fatalf("unexpected OwnedWrites: %v", got)
		}
		if got := tester.StaticEffects(); len(got) > 0 {
			t.Fatalf("unexpected StaticEffects: %v", got)
		}
	})

	// 2. MountUI 返回成功但插件始终不推送文档：首推宽限期到期后自动撤除骨架屏并隐藏不可用配置区。
	t.Run("silent_grace_expiry", func(t *testing.T) {
		rt := newFakeRuntime()
		invalidated := make(chan struct{}, 8)
		mgr := NewManager(ManagerConfig{
			Runtime: rt,
			OnInvalidate: func() {
				select {
				case invalidated <- struct{}{}:
				default:
				}
			},
		})
		mgr.nativeSlotGraceDur = 25 * time.Millisecond
		t.Cleanup(mgr.Close)

		surfaces := pluginsurface.NewState(nil)
		slots := []ExternalSlotEntry{{
			PluginID:    "com.demo.silent",
			DisplayName: "Silent Plugin",
			Generation:  "gen1",
			Slot:        pluginapi.UISlotDecl{Kind: pluginapi.UISlotNativeSettings, ID: "cfg", Title: "Silent"},
		}}
		adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
			Manager:   mgr,
			Surfaces:  surfaces,
			CatalogFn: func() []ExternalSlotEntry { return slots },
		})

		tester := ui.NewTester(func() {
			p := theme.Compute(false, s.Hex("#3B82F6"), 0)
			theme.With(p, func() {
				adapter.BuildPluginSettingsBody("com.demo.silent")
			})
		}, 820, 640)
		defer tester.Close()

		tester.Frame()
		select {
		case <-rt.mountCh:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for silent native_settings MountUI")
		}
		// 宽限计时器到期后会再次触发 invalidate，轮询至宽限耗尽。
		deadline := time.Now().Add(2 * time.Second)
		for mgr.IsNativeSlotLoading("ext:com.demo.silent:cfg", "gen1") {
			if time.Now().After(deadline) {
				t.Fatal("timed out waiting for native_settings grace expiry")
			}
			select {
			case <-invalidated:
			case <-time.After(10 * time.Millisecond):
			}
		}
		tester.Frame()
		if hasRoleStatusNode(tester) {
			t.Fatal("首推宽限期到期且无文档后不得继续滞留骨架屏")
		}
		if adapter.HasPluginSettings("com.demo.silent") {
			t.Fatal("首推宽限期到期且无文档时 HasPluginSettings 应返回 false")
		}
		if got := tester.Untracked(); len(got) > 0 {
			t.Fatalf("unexpected Untracked reads: %v", got)
		}
		if got := tester.OwnedWrites(); len(got) > 0 {
			t.Fatalf("unexpected OwnedWrites: %v", got)
		}
		if got := tester.StaticEffects(); len(got) > 0 {
			t.Fatalf("unexpected StaticEffects: %v", got)
		}
	})
}
