// surface_guards_test.go 验证切标签保留动态标题/未读、关闭确认「不再询问」与 panel_closed 闭环、
// 子窗格划选/排队守卫、工具卡 startedAt、设置页活跃 sessionID、原生视图子弹层守卫与内置面板快捷键元数据。
package pluginui

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	stateplugins "plume/internal/app/state/extensions/plugins"
	stateprefs "plume/internal/app/state/prefs"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func TestReleaseNativeViewPreservesSlotMetaUntilClose(t *testing.T) {
	mgr, _, _ := newTestHarness(t)
	panelKind := stateprefs.CanonicalPanelKindSideChat
	tabSID := panelSurfaceID(panelKind, 7, true)
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager: mgr,
		CatalogFn: func() []ExternalSlotEntry {
			return []ExternalSlotEntry{{
				PluginID: "plume.side-chat", Origin: "builtin", DisplayName: "Side Chat", Generation: "g1",
				Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "side-chat", Title: "侧边聊天", MultiInstance: true},
			}}
		},
	})

	seq, ok := mgr.EnsureNativeViewMounted(NativeViewContext{
		PluginID: "plume.side-chat", Generation: "g1", SlotID: "side-chat", SurfaceID: tabSID, Slot: pluginapi.UISlotPanel,
	})
	if !ok || seq == 0 {
		t.Fatalf("mount native view failed: seq=%d ok=%v", seq, ok)
	}
	mgr.SetSlotTitle("plume.side-chat", tabSID, "后台侧聊标题")
	mgr.SetSlotUnread("plume.side-chat", tabSID, true)

	// 普通切标签释放视图挂载时必须保留动态标题与未读点。
	if !mgr.ReleaseNativeViewMount(tabSID, seq, "view_unmounted") {
		t.Fatal("ReleaseNativeViewMount must succeed")
	}
	if meta, has := adapter.PanelTabMeta(7, panelKind, locales.In("zh-Hans")); !has || meta.Title != "后台侧聊标题" || !meta.Unread {
		t.Fatalf("tab switch must preserve PanelTabMeta, got has=%v meta=%+v", has, meta)
	}

	// 真正关闭标签（CleanupPanelTab）时必须清理 SlotMeta。
	adapter.CleanupPanelTab(7, panelKind)
	if meta, has := adapter.PanelTabMeta(7, panelKind, locales.In("zh-Hans")); has {
		t.Fatalf("CleanupPanelTab must clear PanelTabMeta, got %+v", meta)
	}
}

func TestPanelCloseOverlayDontAskAgainAndConfirmRPC(t *testing.T) {
	mgr, rt, _ := newTestHarness(t)
	var mu sync.Mutex
	var calls []map[string]any
	rt.rpcFn = func(_ string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
		if req.Method == "panel.beforeClose" {
			var payload map[string]any
			_ = json.Unmarshal(req.Args, &payload)
			mu.Lock()
			calls = append(calls, payload)
			mu.Unlock()
			if payload["phase"] == "check" {
				return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"preventClose":true,"message":"关闭将删除此侧聊","confirmLabel":"关闭并删除","dontAskLabel":"不再询问"}`)}, nil
			}
		}
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"ok":true}`)}, nil
	}

	panelKind := stateprefs.CanonicalPanelKindSideChat
	tabSID := panelSurfaceID(panelKind, 3, true)
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager: mgr,
		CatalogFn: func() []ExternalSlotEntry {
			return []ExternalSlotEntry{{
				PluginID: "plume.side-chat", Origin: "builtin", DisplayName: "Side Chat", Generation: "g1",
				Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "side-chat", Title: "侧边聊天", MultiInstance: true},
			}}
		},
	})
	if _, ok := mgr.EnsureNativeViewMounted(NativeViewContext{
		PluginID: "plume.side-chat", Generation: "g1", SlotID: "side-chat", SurfaceID: tabSID, Slot: pluginapi.UISlotPanel,
	}); !ok {
		t.Fatal("mount native side-chat failed")
	}

	mZH := locales.In("zh-Hans")
	tt := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{Dark: false, Accent: s.Hex("#339cff"), Contrast: 0.5, Reduced: true}
		})
		theme.Bind(res)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			adapter.BuildPanelTabOverlay(mZH)
		})
	}, 640, 480)
	tt.Frame()

	confirmed := false
	if !adapter.InterceptClosePanelTab(3, panelKind, func() { confirmed = true }) {
		t.Fatal("expected InterceptClosePanelTab to block close")
	}
	tt.Frame()
	if !tt.HasText("关闭将删除此侧聊") || !tt.HasText("不再询问") || !tt.HasText("关闭并删除") {
		t.Fatalf("expected localized close modal with dont-ask switch, got %v", tt.Texts())
	}
	if err := tt.Click("不再询问"); err != nil {
		t.Fatalf("toggle dontAskAgain failed: %v", err)
	}
	tt.Frame()
	if err := tt.Click("关闭并删除"); err != nil {
		t.Fatalf("click confirm failed: %v", err)
	}
	tt.Frame()

	if !confirmed {
		t.Fatal("expected confirmClose callback to run")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 2 {
		t.Fatalf("expected check + confirm RPC calls, got %d: %+v", len(calls), calls)
	}
	if calls[1]["phase"] != "confirm" || calls[1]["confirmed"] != true || calls[1]["delete"] != true || calls[1]["dontAskAgain"] != true {
		t.Fatalf("unexpected confirm RPC payload: %+v", calls[1])
	}
}

func TestSelectionQueueChildGuardAndToolCardStartedAtAndSettingsSession(t *testing.T) {
	activeSID := "sess-main-42"
	mgr := NewManager(ManagerConfig{
		SessionIDFn: func() string { return activeSID },
	})
	t.Cleanup(mgr.Close)

	var gotSettingsSID string
	mgr.RegisterNativeView(NativeViewKey{
		PluginID: "plume.subagents", Slot: pluginapi.UISlotNativeSettings, SlotID: "subagents-settings",
	}, func(v pluginsurface.View) {
		gotSettingsSID = v.SessionID
		ui.Text("subagents-settings-body")
	})

	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager: mgr,
		CatalogFn: func() []ExternalSlotEntry {
			return []ExternalSlotEntry{
				{PluginID: "plume.side-chat", Origin: "builtin", DisplayName: "Side Chat", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotQuoteAction, ID: "quote", Title: "追问"}},
				{PluginID: "plume.side-chat", Origin: "builtin", DisplayName: "Side Chat", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotQueueAction, ID: "queue", Title: "转侧聊"}},
				{PluginID: "plume.subagents", Origin: "builtin", DisplayName: "Subagents", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotNativeSettings, ID: "subagents-settings", Title: "子智能体"}},
			}
		},
	})

	if got := adapter.SelectionActions(stateplugins.SelectionActionReq{SessionID: "child-1", IsChild: true, SelectedText: "hi"}, locales.In("zh-Hans")); len(got) != 0 {
		t.Fatalf("child pane must block SelectionActions, got %d", len(got))
	}
	if got := adapter.SelectionActions(stateplugins.SelectionActionReq{SessionID: activeSID, IsChild: false, SelectedText: "hi", FromLabel: "assistant"}, locales.In("zh-Hans")); len(got) != 1 {
		t.Fatalf("main pane should expose SelectionActions, got %d", len(got))
	}
	if got := adapter.QueueActions(stateplugins.QueueActionReq{SessionID: "child-1", IsChild: true, ItemID: "q1", ItemText: "hi"}, locales.In("zh-Hans")); len(got) != 0 {
		t.Fatalf("child pane must block QueueActions, got %d", len(got))
	}

	started := time.UnixMilli(1730000123456)
	raw := buildToolCardContext(stateplugins.ToolCardReq{ToolName: "generate_image", StartedAt: started})
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	if got, ok := parsed["startedAt"].(float64); !ok || int64(got) != started.UnixMilli() {
		t.Fatalf("expected startedAt=%d in tool card context, got %v", started.UnixMilli(), parsed["startedAt"])
	}

	tt := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{Dark: false, Accent: s.Hex("#339cff"), Contrast: 0.5, Reduced: true}
		})
		theme.Bind(res)
		adapter.BuildPluginSettingsBody("plume.subagents")
	}, 480, 320)
	tt.Frame()
	if gotSettingsSID != activeSID {
		t.Fatalf("UISlotNativeSettings must receive active sessionID %q, got %q", activeSID, gotSettingsSID)
	}
}

func TestNativeOverlayGuardsAndBuiltinPanelSpecMetadata(t *testing.T) {
	mgr := NewManager(ManagerConfig{})
	t.Cleanup(mgr.Close)

	var settingsCall func(string, json.RawMessage, func(json.RawMessage, error))
	mgr.RegisterNativeView(NativeViewKey{
		PluginID: "plume.worktree", Slot: pluginapi.UISlotNativeSettings, SlotID: "worktree-settings",
	}, func(v pluginsurface.View) {
		settingsCall = v.Call
		ui.Text("worktree-settings")
	})
	var pageCall func(string, json.RawMessage, func(json.RawMessage, error))
	mgr.RegisterNativeView(NativeViewKey{
		PluginID: "plume.image", Slot: pluginapi.UISlotPage, SlotID: "gallery",
	}, func(v pluginsurface.View) {
		pageCall = v.Call
		ui.Text("image-gallery")
	})

	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager: mgr,
		CatalogFn: func() []ExternalSlotEntry {
			return []ExternalSlotEntry{
				{PluginID: "plume.worktree", Origin: "builtin", DisplayName: "Worktree", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotNativeSettings, ID: "worktree-settings"}},
				{PluginID: "plume.image", Origin: "builtin", DisplayName: "Image", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "gallery"}},
				{PluginID: "plume.side-chat", Origin: "builtin", DisplayName: "Side Chat", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "side-chat", Title: "侧边聊天", MultiInstance: true}},
				{PluginID: "plume.subagents", Origin: "builtin", DisplayName: "Subagents", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "subagents", Title: "子智能体"}},
				{PluginID: "plume.browser", Origin: "builtin", DisplayName: "Browser", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "browser-panel", Title: "浏览器"}},
				{PluginID: "plume.preview", Origin: "builtin", DisplayName: "Preview", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "preview-panel", Title: "预览"}},
			}
		},
	})

	tt := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{Dark: false, Accent: s.Hex("#339cff"), Contrast: 0.5, Reduced: true}
		})
		theme.Bind(res)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			adapter.BuildPluginSettingsBody("plume.worktree")
			adapter.BuildRailPage(locales.In("zh-Hans"), "ext:plume.image:gallery", 640, 480)
		})
	}, 640, 480)
	tt.Frame()

	if settingsCall == nil || pageCall == nil {
		t.Fatal("expected native views to mount and expose Call")
	}
	settingsCall("host.overlay_state", json.RawMessage(`{"open":true}`), nil)
	if !adapter.HasSettingsChildOverlay("plume.worktree") || !adapter.HasSettingsChildOverlay("") {
		t.Fatal("expected HasSettingsChildOverlay true after host.overlay_state open=true")
	}
	settingsCall("host.overlay_state", json.RawMessage(`{"open":false}`), nil)
	if adapter.HasSettingsChildOverlay("plume.worktree") {
		t.Fatal("expected HasSettingsChildOverlay false after close")
	}

	pageCall("host.overlay_state", json.RawMessage(`{"consumesEscape":true}`), nil)
	if !adapter.HasRailPageOverlay("ext:plume.image:gallery") {
		t.Fatal("expected HasRailPageOverlay true after consumesEscape=true")
	}
	pageCall("host.overlay_state", json.RawMessage(`{"consumesEscape":false}`), nil)
	if adapter.HasRailPageOverlay("ext:plume.image:gallery") {
		t.Fatal("expected HasRailPageOverlay false after close")
	}

	// 面板内置快捷键与无会话禁用元数据校验。
	specs := adapter.PanelSpecs(locales.In("zh-Hans"))
	byKind := map[string]stateplugins.PluginPanelSpec{}
	for _, sp := range specs {
		byKind[sp.Kind] = sp
	}
	sideSpec := byKind[stateprefs.CanonicalPanelKindSideChat]
	if !strings.Contains(sideSpec.ShortcutHint, "S") || sideSpec.TailKey != ui.KeyS || sideSpec.IsAvailable(stateplugins.PanelAvailabilityContext{Session: false}) || !sideSpec.IsAvailable(stateplugins.PanelAvailabilityContext{Session: true}) {
		t.Fatalf("unexpected side-chat PanelSpec: %+v", sideSpec)
	}
	subSpec := byKind[stateprefs.CanonicalPanelKindSubagents]
	if !strings.Contains(subSpec.ShortcutHint, "U") || subSpec.TailKey != ui.KeyU || subSpec.IsAvailable(stateplugins.PanelAvailabilityContext{Session: false}) {
		t.Fatalf("unexpected subagents PanelSpec: %+v", subSpec)
	}
	browserSpec := byKind[canonicalPanelKindBrowser]
	if !strings.Contains(browserSpec.ShortcutHint, "B") || browserSpec.TailKey != ui.KeyB || !browserSpec.IsAvailable(stateplugins.PanelAvailabilityContext{Session: false}) {
		t.Fatalf("unexpected browser PanelSpec: %+v", browserSpec)
	}
	previewSpec := byKind[canonicalPanelKindPreview]
	if previewSpec.IsAvailable(stateplugins.PanelAvailabilityContext{Session: false}) || !previewSpec.IsAvailable(stateplugins.PanelAvailabilityContext{Session: true}) {
		t.Fatalf("unexpected preview PanelSpec: %+v", previewSpec)
	}
}

func TestMatchToolCardLowercaseFallbackForExternalAgentAlias(t *testing.T) {
	mgr := NewManager(ManagerConfig{})
	t.Cleanup(mgr.Close)
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager: mgr,
		CatalogFn: func() []ExternalSlotEntry {
			return []ExternalSlotEntry{{
				PluginID: "plume.subagents", Origin: "builtin", DisplayName: "Subagents",
				Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotToolCard, ID: "task-card", Tools: []string{"task", "agent"}},
			}}
		},
	})
	if !adapter.HasToolCard("Agent") || !adapter.HasToolCard("plume.subagents/Agent") {
		t.Fatal("matchToolCard must match uppercase Agent alias against lowercase manifest declaration")
	}
}
