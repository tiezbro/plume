// native_views_test.go 全面验证 I02–I05 与 I32 最终态契约：
// RegisterNativeView / LookupNativeView（严禁外置同名命中）/ ValidateBuiltinViewBindings（27 项全集 + 保留声明式 + 双生产者/缺绑/错类拒载）、
// pluginsurface.View 装配（Call/Subscribe/Gesture/卸载取消与迟到丢弃）、DispatchHostNativeViewEvent 与 ActiveNativeSurfaces，
// 以及 ExternalUIAdapter 全槽位单生产者排他路由。
package pluginui

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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

func buildFull27BuiltinCatalogAndKeys() ([]ExternalSlotEntry, []NativeViewKey) {
	type slotDef struct {
		pid, id, pageID string
		kind            pluginapi.UISlotKind
		tools           []string
		native          bool
	}
	defs := []slotDef{
		// 27 项内置原生视图（V01–V25 + V15b + Stage 3.5 subagent-delivery）
		{pid: "plume.worktree", kind: pluginapi.UISlotComposerChip, id: "worktree_chip", native: true},
		{pid: "plume.worktree", kind: pluginapi.UISlotNativeSettings, id: "settings", native: true},
		{pid: "plume.scheduled", kind: pluginapi.UISlotPage, id: "scheduled", native: true},
		{pid: "plume.review", kind: pluginapi.UISlotToolCard, id: "review-brief-card", tools: []string{"review_brief"}, native: true},
		{pid: "plume.sessions", kind: pluginapi.UISlotToolCard, id: "send-message-card", tools: []string{"send_message"}, native: true},
		{pid: "plume.spawn-session", kind: pluginapi.UISlotRequestCard, id: "offer-request", tools: []string{"spawn_session"}, native: true},
		{pid: "plume.spawn-session", kind: pluginapi.UISlotToolCard, id: "spawn-tool-card", tools: []string{"spawn_session", "hand_off_to_session"}, native: true},
		{pid: "plume.spawn-session", kind: pluginapi.UISlotComposerAbove, id: "spawn-composer-above", native: true},
		{pid: "plume.side-chat", kind: pluginapi.UISlotPanel, id: "side-chat", native: true},
		{pid: "plume.side-chat", kind: pluginapi.UISlotToolCard, id: "dispatch-task-card", tools: []string{"dispatch_task"}, native: true},
		{pid: "plume.side-chat", kind: pluginapi.UISlotNativeSettings, id: "settings", native: true},
		{pid: "plume.subagents", kind: pluginapi.UISlotPanel, id: "subagents", native: true},
		{pid: "plume.subagents", kind: pluginapi.UISlotToolCard, id: "subagent-task-card", tools: []string{"spawn_agent"}, native: true},
		{pid: "plume.subagents", kind: pluginapi.UISlotAgentDelivery, id: "subagent-delivery", native: true},
		{pid: "plume.subagents", kind: pluginapi.UISlotNativeSettings, id: "settings", native: true},
		{pid: "plume.pull-requests", kind: pluginapi.UISlotPage, id: "pull-requests", native: true},
		{pid: "plume.pull-requests", kind: pluginapi.UISlotPageSidebar, id: "pull-requests-sidebar", pageID: "pull-requests", native: true},
		{pid: "plume.pull-requests", kind: pluginapi.UISlotNativeSettings, id: "settings", native: true},
		{pid: "plume.image", kind: pluginapi.UISlotPage, id: "gallery", native: true},
		{pid: "plume.image", kind: pluginapi.UISlotToolCard, id: "image-card", tools: []string{"image_generate"}, native: true},
		{pid: "plume.ssh", kind: pluginapi.UISlotPage, id: "ssh", native: true},
		{pid: "plume.ssh", kind: pluginapi.UISlotPageSidebar, id: "ssh-hosts", pageID: "ssh", native: true},
		{pid: "plume.preview", kind: pluginapi.UISlotToolCard, id: "preview-card", tools: []string{"preview_web"}, native: true},
		{pid: "plume.preview", kind: pluginapi.UISlotPanel, id: "preview-panel", native: true},
		{pid: "plume.browser", kind: pluginapi.UISlotPanel, id: "browser-panel", native: true},
		{pid: "plume.browser", kind: pluginapi.UISlotNativeSettings, id: "browser-settings", native: true},
		{pid: "plume.usage", kind: pluginapi.UISlotSettings, id: "usage", native: true},

		// 保留的声明式轻槽位与命令入口
		{pid: "plume.review", kind: pluginapi.UISlotNativeSettings, id: "settings"},
		{pid: "plume.sessions", kind: pluginapi.UISlotNativeSettings, id: "settings"},
		{pid: "plume.scheduled", kind: pluginapi.UISlotNativeSettings, id: "settings"},
		{pid: "plume.scheduled", kind: pluginapi.UISlotComposerAbove, id: "alert"},
		{pid: "plume.spawn-session", kind: pluginapi.UISlotNativeSettings, id: "settings"},
		{pid: "plume.spawn-session", kind: pluginapi.UISlotGeneralSettings, id: "general-settings"},
		{pid: "plume.spawn-session", kind: pluginapi.UISlotEnvironmentSection, id: "started-sessions"},
		{pid: "plume.ssh", kind: pluginapi.UISlotNativeSettings, id: "settings"},
		{pid: "plume.pull-requests", kind: pluginapi.UISlotEnvironmentSection, id: "env-pr"},
		{pid: "plume.worktree", kind: pluginapi.UISlotDeleteNote, id: "delete_note"},
		{pid: "plume.session-status-cards", kind: pluginapi.UISlotSessionMark, id: "session-cards-mark"},
		{pid: "plume.session-status-cards", kind: pluginapi.UISlotNativeSettings, id: "settings"},
	}
	catalog := make([]ExternalSlotEntry, 0, len(defs))
	var keys []NativeViewKey
	for _, d := range defs {
		catalog = append(catalog, ExternalSlotEntry{
			PluginID: d.pid,
			Origin:   "builtin",
			Slot: pluginapi.UISlotDecl{
				Kind:   d.kind,
				ID:     d.id,
				PageID: d.pageID,
				Tools:  d.tools,
			},
		})
		if d.native {
			keys = append(keys, NativeViewKey{PluginID: d.pid, Slot: d.kind, SlotID: d.id})
		}
	}
	return catalog, keys
}

func TestRegisterLookupAndValidateBuiltinViewBindings(t *testing.T) {
	mgr, _, _ := newTestHarness(t)
	noop := func(pluginsurface.View) {}

	// 1. RegisterNativeView 校验空字段、不支持的槽位、空函数与重复注册。
	badKeys := []NativeViewKey{
		{PluginID: "", Slot: pluginapi.UISlotPage, SlotID: "p"},
		{PluginID: "plume.demo", Slot: "", SlotID: "p"},
		{PluginID: "plume.demo", Slot: pluginapi.UISlotPage, SlotID: ""},
		{PluginID: "plume.demo", Slot: pluginapi.UISlotQuoteAction, SlotID: "q"},
		{PluginID: "plume.demo", Slot: pluginapi.UISlotEnvironmentSection, SlotID: "env"},
		{PluginID: "plume.demo", Slot: pluginapi.UISlotSessionMark, SlotID: "mark"},
	}
	for _, k := range badKeys {
		if err := mgr.RegisterNativeView(k, noop); err == nil {
			t.Fatalf("RegisterNativeView(%+v) must fail", k)
		}
	}
	validKey := NativeViewKey{PluginID: "plume.scheduled", Slot: pluginapi.UISlotPage, SlotID: "scheduled"}
	if err := mgr.RegisterNativeView(validKey, nil); err == nil {
		t.Fatal("RegisterNativeView with nil renderer must fail")
	}

	// 2. 全量 27 项内置绑定 + 全部保留声明式槽位 + 同名外置条目共存，ValidateBuiltinViewBindings 必须通过。
	catalog, keys := buildFull27BuiltinCatalogAndKeys()
	if len(keys) != 27 {
		t.Fatalf("expected 27 builtin native view keys, got %d", len(keys))
	}
	for _, k := range keys {
		if err := mgr.RegisterNativeView(k, noop); err != nil {
			t.Fatalf("RegisterNativeView(%+v) unexpected error: %v", k, err)
		}
	}
	if err := mgr.RegisterNativeView(keys[0], noop); err == nil {
		t.Fatal("duplicate RegisterNativeView must fail without overwriting")
	}

	// 追加外置同名同槽条目，核验 ValidateBuiltinViewBindings 不受外置干扰且 LookupNativeView 严禁命中外置。
	extSame := ExternalSlotEntry{
		PluginID: "plume.scheduled",
		Origin:   "market",
		Slot:     pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "scheduled", Entry: "ui/index.html", Presentation: pluginapi.PresentationHTML},
	}
	if err := mgr.ValidateBuiltinViewBindings(append(slices.Clone(catalog), extSame)); err != nil {
		t.Fatalf("ValidateBuiltinViewBindings failed on valid 27-entry catalog: %v", err)
	}

	// 3. LookupNativeView 仅 Origin == "builtin" 命中，任何外置或空来源均返回 false。
	for _, origin := range []string{"market", "marketplace", "local", "env", ""} {
		if fn, ok := mgr.LookupNativeView(ExternalSlotEntry{
			PluginID: "plume.scheduled",
			Origin:   origin,
			Slot:     pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "scheduled"},
		}); ok || fn != nil {
			t.Fatalf("LookupNativeView must reject non-builtin origin %q", origin)
		}
	}
	if fn, ok := mgr.LookupNativeView(ExternalSlotEntry{
		PluginID: "plume.scheduled",
		Origin:   "builtin",
		Slot:     pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "scheduled"},
	}); !ok || fn == nil {
		t.Fatal("LookupNativeView must hit registered builtin slot")
	}

	// 4. ValidateBuiltinViewBindings 负例：漏绑强制槽位、错槽位类型、多余注册、内置残余 HTML Entry、多生产者冲突。
	t.Run("missing_mandatory_page_sidebar_fails", func(t *testing.T) {
		m2, _, _ := newTestHarness(t)
		for _, k := range keys {
			if k.PluginID == "plume.pull-requests" && k.Slot == pluginapi.UISlotPageSidebar {
				continue
			}
			if err := m2.RegisterNativeView(k, noop); err != nil {
				t.Fatal(err)
			}
		}
		err := m2.ValidateBuiltinViewBindings(catalog)
		if err == nil || !strings.Contains(err.Error(), "pull-requests-sidebar") {
			t.Fatalf("expected missing pull-requests-sidebar error, got %v", err)
		}
	})

	t.Run("slot_kind_mismatch_and_orphan_key_fail", func(t *testing.T) {
		m2, _, _ := newTestHarness(t)
		if err := m2.RegisterNativeView(NativeViewKey{
			PluginID: "plume.scheduled", Slot: pluginapi.UISlotPanel, SlotID: "scheduled",
		}, noop); err != nil {
			t.Fatal(err)
		}
		if err := m2.RegisterNativeView(NativeViewKey{
			PluginID: "plume.ghost", Slot: pluginapi.UISlotPage, SlotID: "missing",
		}, noop); err != nil {
			t.Fatal(err)
		}
		err := m2.ValidateBuiltinViewBindings([]ExternalSlotEntry{{
			PluginID: "plume.scheduled", Origin: "builtin",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "scheduled"},
		}})
		if err == nil || !strings.Contains(err.Error(), "slot kind mismatch") || !strings.Contains(err.Error(), "plume.ghost") {
			t.Fatalf("expected kind mismatch + orphan errors, got %v", err)
		}
	})

	t.Run("builtin_html_entry_and_dual_producers_fail", func(t *testing.T) {
		catWithHTML := slices.Clone(catalog)
		catWithHTML[2].Slot.Entry = "ui/index.html"
		if err := mgr.ValidateBuiltinViewBindings(catWithHTML); err == nil || !strings.Contains(err.Error(), "HTML entry") {
			t.Fatalf("expected builtin HTML entry rejection, got %v", err)
		}

		catDualTool := append(slices.Clone(catalog), ExternalSlotEntry{
			PluginID: "plume.extra", Origin: "builtin",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotToolCard, ID: "dup-card", Tools: []string{"review_brief"}},
		})
		if err := mgr.ValidateBuiltinViewBindings(catDualTool); err == nil || !strings.Contains(err.Error(), "dual builtin tool_card producer") {
			t.Fatalf("expected dual tool_card producer error, got %v", err)
		}

		catDualSidebar := append(slices.Clone(catalog), ExternalSlotEntry{
			PluginID: "plume.ssh", Origin: "builtin",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPageSidebar, ID: "ssh-hosts-2", PageID: "ssh"},
		})
		if err := mgr.ValidateBuiltinViewBindings(catDualSidebar); err == nil || !strings.Contains(err.Error(), "duplicate builtin page_sidebar") {
			t.Fatalf("expected duplicate page_sidebar error, got %v", err)
		}
	})
}

func TestNativeViewCallSubscribeGestureAndHostEvents(t *testing.T) {
	releaseMount := make(chan struct{})
	rpcCalled := make(chan pluginapi.UIRPCRequest, 4)
	rpcBlock := make(chan struct{})

	mgr, rt, _ := newTestHarness(t)
	rt.mountFn = func(_ context.Context, _ string, _ pluginapi.UIMountRequest) (json.RawMessage, string, error) {
		<-releaseMount
		return json.RawMessage(`{"ok":true}`), "inst-gen-42", nil
	}
	var rpcGate atomic.Bool
	rt.rpcFn = func(_ string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
		rpcCalled <- req
		if rpcGate.Load() {
			<-rpcBlock
		}
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"echo":"` + req.Method + `"}`)}, nil
	}

	nvCtx := NativeViewContext{
		PluginID: "plume.ssh", Generation: "g1", SlotID: "ssh", SurfaceID: "ext:plume.ssh:ssh",
		Slot: pluginapi.UISlotPage, SessionID: "sess-1", OwnerSessionID: "owner-1",
		PaneID: "pane-a", WindowID: "win-1", TabID: 9,
		Width: 800, Height: 600, Shown: true, Popout: true,
		InitialContext: json.RawMessage(`{"hostId":"h1"}`),
	}
	seq, ok := mgr.EnsureNativeViewMounted(nvCtx)
	if !ok || seq == 0 {
		t.Fatalf("EnsureNativeViewMounted failed: seq=%d ok=%v", seq, ok)
	}

	// 未挂载表面 DispatchHostNativeViewEvent 返回 false 且不缓存。
	if mgr.DispatchHostNativeViewEvent("ext:plume.ssh:unmounted", "ssh", "metrics", json.RawMessage(`{"cpu":1}`)) {
		t.Fatal("unmounted surface must reject host event")
	}

	view := mgr.buildNativeView(nvCtx, seq, nil, nil)
	if view.PluginID != "plume.ssh" || view.SlotID != "ssh" || view.SurfaceID != "ext:plume.ssh:ssh" ||
		view.SessionID != "sess-1" || view.OwnerSessionID != "owner-1" || view.PaneID != "pane-a" ||
		view.WindowID != "win-1" || view.MountSeq != seq || view.TabID != 9 || !view.Popout ||
		view.Width.Peek() != 800 || view.Height.Peek() != 600 || !view.Shown.Peek() {
		t.Fatalf("unexpected pluginsurface.View fields: %+v", view)
	}

	// 挂载提交前发起 Call：必须等待挂载提交后再发起 InvokeUIRPC。
	callResCh := make(chan string, 1)
	view.Call("terminal_session.state", json.RawMessage(`{"page":1}`), func(res json.RawMessage, err error) {
		if err != nil {
			callResCh <- "ERR:" + err.Error()
			return
		}
		callResCh <- string(res)
	})
	select {
	case req := <-rpcCalled:
		t.Fatalf("Call must wait for MountUI commit before InvokeUIRPC, got early %+v", req)
	default:
	}

	// 放行挂载提交，验证 Call 自动携带真实 (inst-gen-42, mountSeq) 并回调结果。
	close(releaseMount)
	select {
	case got := <-callResCh:
		if got != `{"echo":"terminal_session.state"}` {
			t.Fatalf("unexpected Call result: %s", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Call result")
	}
	rt.mu.Lock()
	if len(rt.rpcGens) != 1 || rt.rpcGens[0] != "inst-gen-42" || rt.rpcSeqs[0] != seq {
		t.Fatalf("InvokeUIRPC identity mismatch: gens=%v seqs=%v", rt.rpcGens, rt.rpcSeqs)
	}
	rt.mu.Unlock()

	// 验证 ActiveNativeSurfaces 快照。
	snaps := mgr.ActiveNativeSurfaces("plume.ssh")
	if len(snaps) != 1 || snaps[0].SurfaceID != "ext:plume.ssh:ssh" || snaps[0].InstanceGeneration != "inst-gen-42" ||
		snaps[0].SlotID != "ssh" || !snaps[0].MountCommitted || snaps[0].TabID != 9 {
		t.Fatalf("unexpected ActiveNativeSurfaces: %+v", snaps)
	}

	// 订阅前到达的已提交事件应缓存在 readyEvents 并在 Subscribe 后按序补发。
	if !mgr.DispatchNativeViewEvent("plume.ssh", "inst-gen-42", pluginapi.UIPublishBody{
		SurfaceID: "ext:plume.ssh:ssh", MountSeq: seq, Revision: 2, Event: "terminal_session.connected",
		Payload: json.RawMessage(`{"conn":"c1"}`),
	}) {
		t.Fatal("committed plugin event should be accepted")
	}
	// 旧 Revision=1 必须被丢弃；独立宿主事件不受插件 Revision=2 阻挡。
	if mgr.DispatchNativeViewEvent("plume.ssh", "inst-gen-42", pluginapi.UIPublishBody{
		SurfaceID: "ext:plume.ssh:ssh", MountSeq: seq, Revision: 1, Event: "terminal_session.connected",
		Payload: json.RawMessage(`{"conn":"stale"}`),
	}) {
		t.Fatal("stale plugin Revision <= 2 must be rejected")
	}
	if mgr.DispatchHostNativeViewEvent("ext:plume.ssh:ssh", "wrong-slot", "metrics", json.RawMessage(`{"cpu":99}`)) {
		t.Fatal("host event with mismatched slotID must be rejected")
	}
	if !mgr.DispatchHostNativeViewEvent("ext:plume.ssh:ssh", "ssh", "metrics", json.RawMessage(`{"cpu":12}`)) {
		t.Fatal("host event with matching (surfaceID, slotID) must succeed")
	}

	var evMu sync.Mutex
	var events []string
	unsub := view.Subscribe(func(topic string, payload json.RawMessage) {
		evMu.Lock()
		events = append(events, topic+":"+string(payload))
		evMu.Unlock()
	})
	defer unsub()

	evMu.Lock()
	gotEvents := append([]string(nil), events...)
	evMu.Unlock()
	wantEvents := []string{
		`terminal_session.connected:{"conn":"c1"}`,
		`metrics:{"cpu":12}`,
	}
	if !slices.Equal(gotEvents, wantEvents) {
		t.Fatalf("events mismatch: got=%v want=%v", gotEvents, wantEvents)
	}

	// 验证 Gesture 签发与校验。
	tok, err := view.Gesture(string(uischema.HostActionOpenPanel), "settings")
	if err != nil || !isHostGestureTokenHex(tok) {
		t.Fatalf("view.Gesture failed: tok=%q err=%v", tok, err)
	}
	if !mgr.VerifyHostActionGesture("plume.ssh", "inst-gen-42", "ext:plume.ssh:ssh", string(uischema.HostActionOpenPanel), "settings", tok) {
		t.Fatal("VerifyHostActionGesture rejected valid native view gesture")
	}

	// 卸载后在途 Call 迟到回调必须被丢弃，后续 Gesture 必须失败。
	rpcGate.Store(true)
	var lateCalled atomic.Bool
	view.Call("terminal_session.slow", json.RawMessage(`{}`), func(json.RawMessage, error) {
		lateCalled.Store(true)
	})
	<-rpcCalled
	if !mgr.UnmountNativeView("ext:plume.ssh:ssh", seq, "closed") {
		t.Fatal("UnmountNativeView must return true")
	}
	close(rpcBlock)
	if _, err := view.Gesture("openPanel", "settings"); err == nil {
		t.Fatal("view.Gesture after unmount must fail")
	}
	if lateCalled.Load() {
		t.Fatal("late Call callback after unmount must be dropped")
	}
}

func TestAdapterRoutesBuiltinNativeSlotsExclusivelyWithoutDualProducer(t *testing.T) {
	mgr, _, _ := newTestHarness(t)
	surfState := pluginsurface.NewState(nil)

	// 注册内置原生视图：page_sidebar、native_settings、settings(V25)、request_card、composer_chip、composer_above。
	var mu sync.Mutex
	seen := map[string]pluginsurface.View{}
	record := func(tag string) NativeViewRenderer {
		return func(v pluginsurface.View) {
			mu.Lock()
			seen[tag] = v
			mu.Unlock()
			ui.Text("NATIVE:" + tag)
		}
	}
	for _, item := range []struct {
		key NativeViewKey
		tag string
	}{
		{NativeViewKey{PluginID: "plume.pull-requests", Slot: pluginapi.UISlotPageSidebar, SlotID: "pull-requests-sidebar"}, "pr-sidebar"},
		{NativeViewKey{PluginID: "plume.worktree", Slot: pluginapi.UISlotNativeSettings, SlotID: "settings"}, "wt-settings"},
		{NativeViewKey{PluginID: "plume.usage", Slot: pluginapi.UISlotSettings, SlotID: "usage"}, "usage-settings"},
		{NativeViewKey{PluginID: "plume.spawn-session", Slot: pluginapi.UISlotRequestCard, SlotID: "offer-request"}, "offer-req"},
		{NativeViewKey{PluginID: "plume.worktree", Slot: pluginapi.UISlotComposerChip, SlotID: "worktree_chip"}, "wt-chip"},
		{NativeViewKey{PluginID: "plume.spawn-session", Slot: pluginapi.UISlotComposerAbove, SlotID: "spawn-composer-above"}, "spawn-above"},
	} {
		if err := mgr.RegisterNativeView(item.key, record(item.tag)); err != nil {
			t.Fatalf("RegisterNativeView(%s): %v", item.tag, err)
		}
	}

	// 同时向 pluginsurface 投递：
	// 1) 与 wt-settings 冲突的声明式文档（应被排他过滤）；
	// 2) 保留声明式文档 review/settings 与 scheduled/alert（必须正常渲染）。
	surfState.SetSurfaces([]pluginsurface.Surface{
		{
			Owner: "plume.worktree", OwnerName: "Worktree", Generation: "g1", SurfaceID: "ext:plume.worktree:settings",
			Document: uischema.Document{SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotNativeSettings, ID: "settings", Title: "STALE-WT-DECL"},
		},
		{
			Owner: "plume.review", OwnerName: "Review", Generation: "g1", SurfaceID: "ext:plume.review:settings",
			Document: uischema.Document{SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotNativeSettings, ID: "settings", Title: "KEEP-REVIEW-DECL"},
		},
		{
			Owner: "plume.scheduled", OwnerName: "Scheduled", Generation: "g1", SurfaceID: "ext:plume.scheduled:alert",
			Document: uischema.Document{SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotComposerAbove, ID: "alert", Title: "KEEP-SCHED-ALERT"},
		},
	})

	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:    mgr,
		Surfaces:   surfState,
		WindowIDFn: func() string { return "win-main" },
		CatalogFn: func() []ExternalSlotEntry {
			return []ExternalSlotEntry{
				{PluginID: "plume.pull-requests", Origin: "builtin", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "pull-requests"}},
				{PluginID: "plume.pull-requests", Origin: "builtin", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPageSidebar, ID: "pull-requests-sidebar", PageID: "pull-requests"}},
				{PluginID: "plume.worktree", Origin: "builtin", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotNativeSettings, ID: "settings"}},
				{PluginID: "plume.review", Origin: "builtin", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotNativeSettings, ID: "settings"}},
				{PluginID: "plume.usage", Origin: "builtin", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotSettings, ID: "usage"}},
				{PluginID: "plume.spawn-session", Origin: "builtin", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotRequestCard, ID: "offer-request", Tools: []string{"spawn_session"}}},
				{PluginID: "plume.worktree", Origin: "builtin", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotComposerChip, ID: "worktree_chip"}},
				{PluginID: "plume.spawn-session", Origin: "builtin", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotComposerAbove, ID: "spawn-composer-above"}},
				{PluginID: "plume.scheduled", Origin: "builtin", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotComposerAbove, ID: "alert"}},
			}
		},
	})

	expTime := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	pal := theme.Compute(false, s.Color{}, 0.5)
	pal.Reduced = true
	tt := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(pal))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			adapter.BuildRailPageSidebar(locales.Messages{}, stateplugins.PageSidebarReq{
				PageID: "ext:plume.pull-requests:pull-requests", KeyPrefix: "drawer-", Width: 260, VibrantOuter: true, ReducedMotion: true,
			})
			adapter.BuildPluginSettingsBody("")
			adapter.BuildRequestCard(stateplugins.RequestCardReq{
				PaneID: "pane-r", WindowID: "win-r", SessionID: "sess-r", RequestID: "req-1", ToolName: "spawn_session",
				ExtraCount: func() int { return 3 }, ExpiresAt: expTime, HostManagedMotion: true, Width: 420,
			})
			// 新草稿会话 sessionID 为空：绝不得借用 SessionIDFn 污染为其他会话。
			adapter.BuildComposerChips("", "pane-draft", "win-main")
			adapter.BuildComposerAbove(locales.Messages{}, stateplugins.ComposerAboveReq{
				PaneID: "pane-a", WindowID: "win-main", SessionID: "sess-a", Width: 500,
			})
		})
	}, 900, 700)
	defer tt.Close()
	tt.Frame()

	for _, wantText := range []string{
		"NATIVE:pr-sidebar", "NATIVE:wt-settings", "NATIVE:usage-settings",
		"NATIVE:offer-req", "NATIVE:wt-chip", "NATIVE:spawn-above",
		"KEEP-REVIEW-DECL", "KEEP-SCHED-ALERT",
	} {
		if !tt.HasText(wantText) {
			t.Fatalf("missing expected rendered text %q", wantText)
		}
	}
	if tt.HasText("STALE-WT-DECL") {
		t.Fatal("registered native_settings slot must suppress colliding declarative document")
	}

	mu.Lock()
	prSide := seen["pr-sidebar"]
	reqV := seen["offer-req"]
	chipV := seen["wt-chip"]
	mu.Unlock()

	if !strings.Contains(string(prSide.InitialContext), `"keyPrefix":"drawer-"`) ||
		!strings.Contains(string(prSide.InitialContext), `"drawer":true`) ||
		prSide.Width.Peek() != 260 {
		t.Fatalf("page_sidebar InitialContext/Width mismatch: ctx=%s w=%v", string(prSide.InitialContext), prSide.Width.Peek())
	}
	if reqV.ExtraCount == nil || reqV.ExtraCount() != 3 || !reqV.ExpiresAt.Equal(expTime) || !reqV.HostManagedMotion || reqV.WindowID != "win-r" || reqV.PaneID != "pane-r" {
		t.Fatalf("request_card View metadata mismatch: %+v", reqV)
	}
	if chipV.SessionID != "" || chipV.PaneID != "pane-draft" {
		t.Fatalf("new draft composer_chip must preserve empty SessionID, got sid=%q pane=%q", chipV.SessionID, chipV.PaneID)
	}
}

func TestNativeViewUIThreadPostReactiveCleanAndExternalSameIDRejected(t *testing.T) {
	mgr, rt, _ := newTestHarness(t)
	rt.rpcFn = func(_ string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"status":"loaded:` + req.Method + `"}`)}, nil
	}

	var builtinHits atomic.Int32
	rpcReady := make(chan struct{}, 1)
	if err := mgr.RegisterNativeView(NativeViewKey{
		PluginID: "plume.scheduled", Slot: pluginapi.UISlotPage, SlotID: "scheduled",
	}, func(v pluginsurface.View) {
		builtinHits.Add(1)
		statusSig := ui.NewSignal("init")
		eventSig := ui.NewSignal("")
		unsub := v.Subscribe(func(topic string, payload json.RawMessage) {
			eventSig.Set(topic + ":" + string(payload))
		})
		ui.OnCleanup(unsub)
		c := ui.Current()
		c.Post(func() {
			v.Call("scheduled.list", json.RawMessage(`{}`), func(res json.RawMessage, err error) {
				if err != nil {
					statusSig.Set("err:" + err.Error())
				} else {
					statusSig.Set(string(res))
				}
				select {
				case rpcReady <- struct{}{}:
				default:
				}
			})
		})
		ui.Column().Key("sched-test-root").Children(func() {
			ui.Text(statusSig.Get)
			ui.Text(eventSig.Get)
		})
	}); err != nil {
		t.Fatalf("RegisterNativeView: %v", err)
	}

	curOrigin := "builtin"
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:    mgr,
		WindowIDFn: func() string { return "win-main" },
		CatalogFn: func() []ExternalSlotEntry {
			return []ExternalSlotEntry{{
				PluginID: "plume.scheduled", Origin: curOrigin, Generation: "g1",
				Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "scheduled", Entry: "ui/index.html"},
			}}
		},
	})

	pal := theme.Compute(false, s.Color{}, 0.5)
	pal.Reduced = true
	tt := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(pal))
		adapter.BuildRailPage(locales.Messages{}, "ext:plume.scheduled:scheduled", 800, 600)
	}, 800, 600)
	tt.Frame()
	tt.Frame()

	select {
	case <-rpcReady:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for UI-thread Call callback")
	}
	tt.Frame()
	if !tt.HasText(`{"status":"loaded:scheduled.list"}`) {
		t.Fatal("UI-thread Call callback did not update reactive text")
	}

	// 验证插件事件与宿主事件均经 uiCtx.Post 投递且零反应式违例。
	if !mgr.DispatchHostNativeViewEvent("ext:plume.scheduled:scheduled", "scheduled", "scheduled.changed", json.RawMessage(`{"refresh":true}`)) {
		t.Fatal("DispatchHostNativeViewEvent failed for active page")
	}
	tt.Frame()
	if !tt.HasText(`scheduled.changed:{"refresh":true}`) {
		t.Fatal("UI-thread Subscribe callback did not deliver host event")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected Untracked signal reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected OwnedWrites: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected StaticEffects: %v", se)
	}
	tt.Close()

	// 同名同槽外置插件（Origin == "market"）绝不得命中内置原生视图函数。
	curOrigin = "market"
	adapter.InvalidateCatalogCache()
	hitsBefore := builtinHits.Load()
	ttExt := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(pal))
		adapter.BuildRailPage(locales.Messages{}, "ext:plume.scheduled:scheduled", 800, 600)
	}, 800, 600)
	ttExt.Frame()
	ttExt.Close()
	if builtinHits.Load() != hitsBefore {
		t.Fatalf("external market plugin with same PluginID/SlotID must never invoke builtin renderer: before=%d after=%d", hitsBefore, builtinHits.Load())
	}
}

func TestBuildComposerAboveHidesDisabledAlertUpdatesReactivelyAndSkipsChild(t *testing.T) {
	mgr, _, _ := newTestHarness(t)

	if err := mgr.RegisterNativeView(NativeViewKey{
		PluginID: "plume.spawn-session",
		Slot:     pluginapi.UISlotComposerAbove,
		SlotID:   "spawn-composer-above",
	}, func(v pluginsurface.View) {
		ui.Text("NATIVE:spawn-above:" + v.PaneID)
	}); err != nil {
		t.Fatalf("RegisterNativeView: %v", err)
	}

	surfState := pluginsurface.NewState(nil)
	surfState.SetSurfaces([]pluginsurface.Surface{{
		Owner: "plume.scheduled", OwnerName: "定时任务", Generation: "g1", SurfaceID: "alert", Revision: 1,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotComposerAbove,
			ID:            "alert",
			Title:         "定时任务状态",
			Icon:          "clock",
			Disabled:      true,
		},
	}})

	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:    mgr,
		Surfaces:   surfState,
		WindowIDFn: func() string { return "win-main" },
		CatalogFn: func() []ExternalSlotEntry {
			return []ExternalSlotEntry{
				{PluginID: "plume.spawn-session", Origin: "builtin", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotComposerAbove, ID: "spawn-composer-above"}},
				{PluginID: "plume.scheduled", Origin: "builtin", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotComposerAbove, ID: "alert"}},
			}
		},
	})

	pal := theme.Compute(false, s.Color{}, 0.5)
	pal.Reduced = true
	tt := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(pal))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			adapter.BuildComposerAbove(locales.Messages{}, stateplugins.ComposerAboveReq{
				PaneID: "pane-main", WindowID: "win-main", SessionID: "", Width: 500, IsChild: false,
			})
		})
	}, 720, 400)
	defer tt.Close()
	tt.Frame()

	if tt.HasText("定时任务状态") || tt.HasText("插件 · 定时任务") {
		t.Fatalf("empty disabled scheduled alert must stay hidden in composer_above, got %q", tt.Texts())
	}

	// 变为活跃失败提醒后应响应式出现，不带「插件 · 定时任务」卡片表头。
	surfState.SetSurfaces([]pluginsurface.Surface{
		{
			Owner: "plume.scheduled", OwnerName: "定时任务", Generation: "g1", SurfaceID: "alert", Revision: 2,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotComposerAbove,
				ID:            "alert",
				Title:         "定时任务状态",
				Badge:         "1",
				Nodes:         []uischema.Node{{Kind: uischema.NodeText, Text: "定时任务失败：巡检"}},
			},
		},
		{
			Owner: "com.demo.child", OwnerName: "子会话扩展", Generation: "g1", SurfaceID: "session:sess-child:hint", SessionID: "sess-child", Revision: 1,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotComposerAbove,
				ID:            "child-note",
				Title:         "子会话专属提示",
				Nodes:         []uischema.Node{{Kind: uischema.NodeText, Text: "仅子会话可见"}},
			},
		},
	})
	tt.Frame()
	if !tt.HasText("定时任务失败：巡检") {
		t.Fatalf("expected active scheduled alert to appear reactively in mixed composer_above, got %q", tt.Texts())
	}
	if tt.HasText("插件 · 定时任务") {
		t.Fatalf("composer_above alert must not use card meta header, got %q", tt.Texts())
	}

	// 子会话窗格（IsChild=true）跳过全局定时任务提醒，但保留绑定到本子会话的声明式提示。
	ttChild := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(pal))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			adapter.BuildComposerAbove(locales.Messages{}, stateplugins.ComposerAboveReq{
				PaneID: "pane-child", WindowID: "win-main", SessionID: "sess-child", Width: 500, IsChild: true,
			})
		})
	}, 720, 400)
	defer ttChild.Close()
	ttChild.Frame()
	if ttChild.HasText("定时任务失败：巡检") || ttChild.HasText("定时任务状态") {
		t.Fatalf("child session must skip global scheduled alert, got %q", ttChild.Texts())
	}
	if !ttChild.HasText("仅子会话可见") {
		t.Fatalf("child session must still render session-scoped composer_above surface, got %q", ttChild.Texts())
	}

	// 主会话再次清空回 Disabled + 空 Nodes 时立即消失。
	surfState.SetSurfaces([]pluginsurface.Surface{{
		Owner: "plume.scheduled", OwnerName: "定时任务", Generation: "g1", SurfaceID: "alert", Revision: 3,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotComposerAbove,
			ID:            "alert",
			Title:         "定时任务状态",
			Disabled:      true,
		},
	}})
	tt.Frame()
	if tt.HasText("定时任务失败：巡检") || tt.HasText("定时任务状态") {
		t.Fatalf("cleared scheduled alert must disappear reactively, got %q", tt.Texts())
	}
	for name, tester := range map[string]*ui.Tester{"main": tt, "child": ttChild} {
		if u := tester.Untracked(); len(u) > 0 {
			t.Fatalf("%s unexpected Untracked reads: %v", name, u)
		}
		if w := tester.OwnedWrites(); len(w) > 0 {
			t.Fatalf("%s unexpected OwnedWrites: %v", name, w)
		}
		if se := tester.StaticEffects(); len(se) > 0 {
			t.Fatalf("%s unexpected StaticEffects: %v", name, se)
		}
	}
}

func TestNativeViewColdStartGestureFallbackPanelContextAndBuiltinSidebarGuard(t *testing.T) {
	t.Run("cold_start_gesture_falls_back_to_runtime_and_sibling_generation", func(t *testing.T) {
		releaseMount := make(chan struct{})
		mgr, rt, _ := newTestHarness(t)
		rt.mountFn = func(_ context.Context, _ string, req pluginapi.UIMountRequest) (json.RawMessage, string, error) {
			if req.SurfaceID == "ext:plume.side-chat:side-chat:1" {
				<-releaseMount
				return json.RawMessage(`{"ok":true}`), "inst-live-9", nil
			}
			return json.RawMessage(`{"ok":true}`), "inst-sibling-7", nil
		}
		rt.activeGenFn = func(pid string) (string, bool) {
			if pid == "plume.side-chat" {
				return "inst-live-9", true
			}
			return "", false
		}

		// 1. MountUI 尚未提交时，view.Gesture 从运行态获取活跃代际，首击立即可通过 VerifyHostActionGesture。
		nvCtx := NativeViewContext{
			PluginID: "plume.side-chat", Generation: "g1", SlotID: "side-chat", SurfaceID: "ext:plume.side-chat:side-chat:1",
			Slot: pluginapi.UISlotPanel, Shown: true,
		}
		seq, ok := mgr.EnsureNativeViewMounted(nvCtx)
		if !ok || seq == 0 {
			t.Fatalf("EnsureNativeViewMounted failed: seq=%d ok=%v", seq, ok)
		}
		view := mgr.buildNativeView(nvCtx, seq, nil, nil)
		tok, err := view.Gesture(string(uischema.HostActionOpenPanel), "ext:plume.side-chat:side-chat")
		if err != nil {
			t.Fatalf("cold-start view.Gesture failed: %v", err)
		}
		if !mgr.VerifyHostActionGesture("plume.side-chat", "inst-live-9", nvCtx.SurfaceID, string(uischema.HostActionOpenPanel), "ext:plume.side-chat:side-chat", tok) {
			t.Fatal("cold-start gesture token with runtime fallback generation must verify immediately")
		}
		close(releaseMount)
		if _, _, _, err := mgr.WaitSurfaceIdentity(context.Background(), "plume.side-chat", nvCtx.SurfaceID); err != nil {
			t.Fatalf("WaitSurfaceIdentity failed: %v", err)
		}

		// 2. 无运行时 InstanceGeneration 提供者时，回退至同插件已提交的活跃表面代际。
		releaseSecond := make(chan struct{})
		rt.mu.Lock()
		rt.activeGenFn = nil
		rt.mountFn = func(_ context.Context, _ string, req pluginapi.UIMountRequest) (json.RawMessage, string, error) {
			if req.SurfaceID == "ext:plume.sib:panel:2" {
				<-releaseSecond
			}
			return json.RawMessage(`{"ok":true}`), "inst-sibling-7", nil
		}
		rt.mu.Unlock()
		sib1 := NativeViewContext{
			PluginID: "plume.sib", Generation: "g1", SlotID: "panel", SurfaceID: "ext:plume.sib:panel:1",
			Slot: pluginapi.UISlotPanel, Shown: true,
		}
		if _, ok := mgr.EnsureNativeViewMounted(sib1); !ok {
			t.Fatal("mount sib1 failed")
		}
		if _, _, _, err := mgr.WaitSurfaceIdentity(context.Background(), "plume.sib", sib1.SurfaceID); err != nil {
			t.Fatalf("wait sib1 failed: %v", err)
		}
		sib2 := NativeViewContext{
			PluginID: "plume.sib", Generation: "g1", SlotID: "panel", SurfaceID: "ext:plume.sib:panel:2",
			Slot: pluginapi.UISlotPanel, Shown: true,
		}
		seq2, ok := mgr.EnsureNativeViewMounted(sib2)
		if !ok {
			t.Fatal("mount sib2 failed")
		}
		view2 := mgr.buildNativeView(sib2, seq2, nil, nil)
		tok2, err := view2.Gesture(string(uischema.HostActionOpenSession), "sess-9")
		if err != nil {
			t.Fatalf("sibling fallback view.Gesture failed: %v", err)
		}
		if !mgr.VerifyHostActionGesture("plume.sib", "inst-sibling-7", sib2.SurfaceID, string(uischema.HostActionOpenSession), "sess-9", tok2) {
			t.Fatal("cold-start gesture token with sibling fallback generation must verify")
		}
		close(releaseSecond)
		if _, _, _, err := mgr.WaitSurfaceIdentity(context.Background(), "plume.sib", sib2.SurfaceID); err != nil {
			t.Fatalf("wait sib2 failed: %v", err)
		}
	})

	t.Run("panel_body_forwards_tab_key_tab_id_and_cwd_to_mount_context", func(t *testing.T) {
		mgr, rt, _ := newTestHarness(t)
		var capturedInit json.RawMessage
		if err := mgr.RegisterNativeView(NativeViewKey{
			PluginID: "plume.side-chat", Slot: pluginapi.UISlotPanel, SlotID: "side-chat",
		}, func(v pluginsurface.View) {
			capturedInit = v.InitialContext
			ui.Text("SIDECHAT-MOUNTED")
		}); err != nil {
			t.Fatalf("RegisterNativeView: %v", err)
		}
		kind := externalSlotKey("plume.side-chat", "side-chat")
		adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
			Manager:    mgr,
			WindowIDFn: func() string { return "win-main" },
			CatalogFn: func() []ExternalSlotEntry {
				return []ExternalSlotEntry{{
					PluginID: "plume.side-chat", Origin: "builtin", DisplayName: "Side Chat", Generation: "g1",
					Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "side-chat", Title: "Side Chat", MultiInstance: true},
				}}
			},
		})
		pal := theme.Compute(false, s.Color{}, 0.5)
		pal.Reduced = true
		tt := ui.NewTester(func() {
			theme.Bind(ui.NewSignal(pal))
			adapter.BuildPanelBody(locales.Messages{}, stateplugins.PanelBodyReq{
				TabID:     7,
				TabKey:    "ext:plume.side-chat:side-chat:side-42",
				Kind:      kind,
				SessionID: "sess-parent",
				CWD:       "/repo/demo",
				PanelW:    420,
				PanelH:    560,
				Shown:     true,
			})
		}, 420, 560)
		defer tt.Close()
		tt.Frame()

		var viewCtx map[string]any
		if err := json.Unmarshal(capturedInit, &viewCtx); err != nil {
			t.Fatalf("unmarshal view.InitialContext=%q failed: %v", string(capturedInit), err)
		}
		if viewCtx["cwd"] != "/repo/demo" || viewCtx["tabKey"] != "ext:plume.side-chat:side-chat:side-42" || viewCtx["tabId"] != float64(7) {
			t.Fatalf("view.InitialContext mismatch: %+v", viewCtx)
		}
		select {
		case mountReq := <-rt.mountCh:
			var mountCtx map[string]any
			if err := json.Unmarshal(mountReq.Context, &mountCtx); err != nil {
				t.Fatalf("unmarshal ui.mount Context=%q failed: %v", string(mountReq.Context), err)
			}
			if mountCtx["cwd"] != "/repo/demo" || mountCtx["tabKey"] != "ext:plume.side-chat:side-chat:side-42" || mountCtx["tabId"] != float64(7) {
				t.Fatalf("ui.mount Context mismatch: %+v", mountCtx)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for MountUI request")
		}
	})

	t.Run("builtin_page_sidebar_without_native_renderer_does_not_fallback_to_declarative", func(t *testing.T) {
		mgr, _, _ := newTestHarness(t)
		surfState := pluginsurface.NewState(nil)
		surfState.SetSurfaces([]pluginsurface.Surface{{
			Owner: "plume.ssh", OwnerName: "SSH", Generation: "g1", Revision: 1,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotPageSidebar,
				ID:            "ssh-hosts",
				Title:         "SHOULD-NOT-FALLBACK",
				Nodes:         []uischema.Node{{Kind: uischema.NodeText, Text: "DECLARATIVE-LEAK"}},
			},
		}})
		adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
			Manager:  mgr,
			Surfaces: surfState,
			CatalogFn: func() []ExternalSlotEntry {
				return []ExternalSlotEntry{{
					PluginID: "plume.ssh", Origin: "builtin", DisplayName: "SSH", Generation: "g1",
					Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPageSidebar, ID: "ssh-hosts", PageID: "ssh", Title: "SSH Hosts"},
				}}
			},
		})
		pal := theme.Compute(false, s.Color{}, 0.5)
		pal.Reduced = true
		tt := ui.NewTester(func() {
			theme.Bind(ui.NewSignal(pal))
			adapter.BuildRailPageSidebar(locales.Messages{}, stateplugins.PageSidebarReq{
				PageID: "ext:plume.ssh:ssh", Width: 240,
			})
		}, 240, 400)
		defer tt.Close()
		tt.Frame()
		if tt.HasText("DECLARATIVE-LEAK") || tt.HasText("SHOULD-NOT-FALLBACK") || tt.HasText("等待插件推送侧栏内容…") {
			t.Fatalf("builtin page_sidebar without registered native renderer must not fall back to declarative sidebar, got=%v", tt.Texts())
		}
	})

	t.Run("panel_and_page_resize_reactively_updates_width_height_and_reentry_shown", func(t *testing.T) {
		mgr, _, _ := newTestHarness(t)
		var buildCount atomic.Int32
		var lastW, lastH atomic.Int32
		var lastShown atomic.Bool
		if err := mgr.RegisterNativeView(NativeViewKey{
			PluginID: "plume.ssh", Slot: pluginapi.UISlotPage, SlotID: "ssh",
		}, func(v pluginsurface.View) {
			buildCount.Add(1)
			ui.Column().Key("ssh-resize-probe").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.Text(func() string {
					w := v.Width.Get()
					h := v.Height.Get()
					shown := v.Shown.Get()
					lastW.Store(int32(w))
					lastH.Store(int32(h))
					lastShown.Store(shown)
					if w < 1080 {
						return "NARROW"
					}
					return "WIDE"
				})
			})
		}); err != nil {
			t.Fatalf("RegisterNativeView ssh: %v", err)
		}
		adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
			Manager:    mgr,
			WindowIDFn: func() string { return "win-main" },
			CatalogFn: func() []ExternalSlotEntry {
				return []ExternalSlotEntry{{
					PluginID: "plume.ssh", Origin: "builtin", DisplayName: "SSH", Generation: "g1",
					Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "ssh", Title: "SSH"},
				}}
			},
		})
		pal := theme.Compute(false, s.Color{}, 0.5)
		pal.Reduced = true
		tt := ui.NewTester(func() {
			theme.Bind(ui.NewSignal(pal))
			adapter.BuildRailPage(locales.Messages{}, "ext:plume.ssh:ssh", 1200, 720)
		}, 1200, 720)
		defer tt.Close()
		tt.Frame()
		tt.Frame()
		if !tt.HasText("WIDE") || lastW.Load() != 1200 || lastH.Load() != 720 || !lastShown.Load() {
			t.Fatalf("initial wide page mismatch: texts=%v w=%d h=%d shown=%v", tt.Texts(), lastW.Load(), lastH.Load(), lastShown.Load())
		}

		// 窗口缩放至 <1080：不重建子树即可驱动 v.Width/v.Height 实时更新。
		tt.Resize(900, 540)
		tt.Frame()
		tt.Frame()
		if buildCount.Load() != 1 {
			t.Fatalf("resize must update v.Width/v.Height reactively without rebuilding renderer, builds=%d", buildCount.Load())
		}
		if !tt.HasText("NARROW") || lastW.Load() != 900 || lastH.Load() != 540 {
			t.Fatalf("resized narrow page mismatch: texts=%v w=%d h=%d", tt.Texts(), lastW.Load(), lastH.Load())
		}

		// 复入 EnsureNativeViewMounted 更新 Shown=false 时，单轨 shownSig 应响应式同步。
		if seqRe, ok := mgr.EnsureNativeViewMounted(NativeViewContext{
			PluginID: "plume.ssh", Generation: "g1", SlotID: "ssh", SurfaceID: "ext:plume.ssh:ssh",
			Slot: pluginapi.UISlotPage, Width: 900, Height: 540, Shown: false,
		}); !ok {
			t.Fatal("re-entrant EnsureNativeViewMounted(Shown=false) failed")
		} else {
			defer mgr.ReleaseNativeViewMount("ext:plume.ssh:ssh", seqRe, "test_cleanup")
		}
		tt.Frame()
		if lastShown.Load() {
			t.Fatal("v.Shown must reactively flip to false after re-entrant EnsureNativeViewMounted")
		}
		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected Untracked reads: %v", u)
		}
		if w := tt.OwnedWrites(); len(w) > 0 {
			t.Fatalf("unexpected OwnedWrites: %v", w)
		}
		if se := tt.StaticEffects(); len(se) > 0 {
			t.Fatalf("unexpected StaticEffects: %v", se)
		}
	})

	t.Run("dynamic_scope_remount_handoff_preserves_instance_until_last_scope_cleans_up", func(t *testing.T) {
		mgr, rt, _ := newTestHarness(t)
		rt.rpcFn = func(_ string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
			return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"ok":true,"method":"` + req.Method + `"}`)}, nil
		}

		var mu sync.Mutex
		var latestView pluginsurface.View
		if err := mgr.RegisterNativeView(NativeViewKey{
			PluginID: "plume.subagents", Slot: pluginapi.UISlotToolCard, SlotID: "subagent-task-card",
		}, func(v pluginsurface.View) {
			mu.Lock()
			latestView = v
			mu.Unlock()
			ui.Text("TASK-CARD")
		}); err != nil {
			t.Fatalf("RegisterNativeView: %v", err)
		}

		adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
			Manager:    mgr,
			WindowIDFn: func() string { return "win-main" },
			CatalogFn: func() []ExternalSlotEntry {
				return []ExternalSlotEntry{{
					PluginID: "plume.subagents", Origin: "builtin", DisplayName: "Subagents", Generation: "g1",
					Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotToolCard, ID: "subagent-task-card", Tools: []string{"spawn_agent"}},
				}}
			},
		})

		wideSig := ui.NewSignal(false)
		pal := theme.Compute(false, s.Color{}, 0.5)
		pal.Reduced = true
		tt := ui.NewTester(func() {
			theme.Bind(ui.NewSignal(pal))
			// 模拟 WideChat 切换：DynamicOn 先构建新作用域（复用同 surfaceID/mountSeq），随后清理旧作用域。
			ui.DynamicOn(wideSig.Get, func(bool) {
				adapter.BuildToolCard(locales.Messages{}, stateplugins.ToolCardReq{
					SessionID: "sess-1", PaneID: "pane-1", CallID: "call-r2-sa-1", ToolName: "spawn_agent", Width: 600,
				})
			})
		}, 700, 320)
		tt.Frame()

		const surfID = "ext:plume.subagents:subagent-task-card:call-r2-sa-1"
		instGen, seq1, _, err := mgr.WaitSurfaceIdentity(context.Background(), "plume.subagents", surfID)
		if err != nil || seq1 == 0 {
			t.Fatalf("WaitSurfaceIdentity initial failed: gen=%q seq=%d err=%v", instGen, seq1, err)
		}

		// 触发父级 DynamicOn 重建：新旧作用域交接后实例必须保持存活，UnmountUI 次数为 0。
		wideSig.Set(true)
		tt.Frame()
		tt.Frame()

		if gotSeq := mgr.NativeViewMountSeq(surfID); gotSeq != seq1 {
			t.Fatalf("remount handoff must keep surface alive with same mountSeq=%d, got=%d", seq1, gotSeq)
		}
		rt.mu.Lock()
		unmountsAfterHandoff := len(rt.unmounts)
		rt.mu.Unlock()
		if unmountsAfterHandoff != 0 {
			t.Fatalf("old scope cleanup during remount handoff must not trigger UnmountUI, got=%d", unmountsAfterHandoff)
		}

		// 交接后的新视图 v.Gesture 与 v.Call 均须正常工作。
		mu.Lock()
		v := latestView
		mu.Unlock()
		tok, err := v.Gesture(string(uischema.HostActionOpenPanel), "subagents")
		if err != nil || !isHostGestureTokenHex(tok) {
			t.Fatalf("v.Gesture after remount handoff failed: tok=%q err=%v", tok, err)
		}
		if !mgr.VerifyHostActionGesture("plume.subagents", instGen, surfID, string(uischema.HostActionOpenPanel), "subagents", tok) {
			t.Fatal("VerifyHostActionGesture rejected gesture after remount handoff")
		}
		callCh := make(chan error, 1)
		v.Call("subagents.select_task", json.RawMessage(`{"taskId":"t1"}`), func(_ json.RawMessage, callErr error) {
			callCh <- callErr
		})
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		deadline := time.After(2 * time.Second)
	waitCall:
		for {
			tt.Frame()
			select {
			case callErr := <-callCh:
				if callErr != nil {
					t.Fatalf("v.Call after remount handoff failed: %v", callErr)
				}
				break waitCall
			case <-tick.C:
			case <-deadline:
				t.Fatal("timed out waiting for v.Call after remount handoff")
			}
		}

		// 最终卸载关闭窗口时引用归零，精确触发 1 次 UnmountUI。
		tt.Close()
		if gotSeq := mgr.NativeViewMountSeq(surfID); gotSeq != 0 {
			t.Fatalf("final cleanup must unmount surface, got seq=%d", gotSeq)
		}
		rt.mu.Lock()
		gotUnmounts := append([]pluginapi.UIUnmountBody(nil), rt.unmounts...)
		rt.mu.Unlock()
		if len(gotUnmounts) != 1 || gotUnmounts[0].SurfaceID != surfID || gotUnmounts[0].MountSeq != seq1 {
			t.Fatalf("final cleanup must trigger exactly 1 UnmountUI for (%s, %d), got=%+v", surfID, seq1, gotUnmounts)
		}
	})

	t.Run("sync_mount_seq_resets_ui_refs_for_cross_window_handoff", func(t *testing.T) {
		mgr, rt, _ := newTestHarness(t)
		const surfID = "ext:plume.side-chat:side-chat:popout-1"
		nvCtx := NativeViewContext{
			PluginID:   "plume.side-chat",
			Generation: "g1",
			SlotID:     "side-chat",
			SurfaceID:  surfID,
			WindowID:   "win-main",
			Slot:       pluginapi.UISlotPanel,
			Shown:      true,
		}

		// 1. 主窗口挂载得到 seq1（uiRefs=1）。
		seq1, ok := mgr.EnsureNativeViewMounted(nvCtx)
		if !ok || seq1 == 0 {
			t.Fatalf("initial EnsureNativeViewMounted failed: seq=%d ok=%v", seq1, ok)
		}
		if _, gotSeq, _, err := mgr.WaitSurfaceIdentity(context.Background(), "plume.side-chat", surfID); err != nil || gotSeq != seq1 {
			t.Fatalf("WaitSurfaceIdentity(seq1) failed: gotSeq=%d want=%d err=%v", gotSeq, seq1, err)
		}

		// 2. 跨窗口弹出推进到 seq2：卸载 seq1 并将新实例 uiRefs 归零。
		seq2 := mgr.SyncNativeViewMountSeq(surfID, "win-popout", seq1+1)
		if seq2 <= seq1 {
			t.Fatalf("SyncNativeViewMountSeq must advance mountSeq: seq1=%d seq2=%d", seq1, seq2)
		}
		if _, gotSeq, _, err := mgr.WaitSurfaceIdentity(context.Background(), "plume.side-chat", surfID); err != nil || gotSeq != seq2 {
			t.Fatalf("WaitSurfaceIdentity(seq2) failed: gotSeq=%d want=%d err=%v", gotSeq, seq2, err)
		}

		// 3. 旧窗口作用域清理旧序号（seq1）：因序号已失效返回 false，不得误伤 seq2。
		if mgr.ReleaseNativeViewMount(surfID, seq1, "view_unmounted") {
			t.Fatal("stale ReleaseNativeViewMount(seq1) must return false after SyncNativeViewMountSeq")
		}
		if gotSeq := mgr.NativeViewMountSeq(surfID); gotSeq != seq2 {
			t.Fatalf("stale release must preserve seq2=%d, got=%d", seq2, gotSeq)
		}

		// 4. 新窗口挂载复用 seq2（uiRefs: 0 -> 1）。
		popCtx := nvCtx
		popCtx.WindowID = "win-popout"
		gotSeq2, ok := mgr.EnsureNativeViewMounted(popCtx)
		if !ok || gotSeq2 != seq2 {
			t.Fatalf("new window EnsureNativeViewMounted mismatch: gotSeq=%d want=%d ok=%v", gotSeq2, seq2, ok)
		}

		// 5. 新窗口关闭释放 seq2（uiRefs: 1 -> 0）：必须触发 UnmountUI(seq2) 并清空 nativeInstances。
		if !mgr.ReleaseNativeViewMount(surfID, seq2, "view_unmounted") {
			t.Fatal("ReleaseNativeViewMount(seq2) must tear down cross-window instance when last scope unmounts")
		}
		if gotSeq := mgr.NativeViewMountSeq(surfID); gotSeq != 0 {
			t.Fatalf("nativeInstances must be cleared after ReleaseNativeViewMount(seq2), got seq=%d", gotSeq)
		}
		rt.mu.Lock()
		gotUnmounts := append([]pluginapi.UIUnmountBody(nil), rt.unmounts...)
		rt.mu.Unlock()
		if len(gotUnmounts) != 2 ||
			gotUnmounts[0].SurfaceID != surfID || gotUnmounts[0].MountSeq != seq1 ||
			gotUnmounts[1].SurfaceID != surfID || gotUnmounts[1].MountSeq != seq2 {
			t.Fatalf("expected UnmountUI for seq1=%d then seq2=%d, got=%+v", seq1, seq2, gotUnmounts)
		}

		// 6. Runtime == nil 分支同样须重置 uiRefs，避免单测/无运行时场景泄漏实例。
		mgrNoRT := NewManager(ManagerConfig{})
		defer mgrNoRT.Close()
		noRTSeq1, ok := mgrNoRT.EnsureNativeViewMounted(nvCtx)
		if !ok || noRTSeq1 == 0 {
			t.Fatalf("no-runtime EnsureNativeViewMounted failed: seq=%d ok=%v", noRTSeq1, ok)
		}
		noRTSeq2 := mgrNoRT.SyncNativeViewMountSeq(surfID, "win-popout", noRTSeq1+1)
		if mgrNoRT.ReleaseNativeViewMount(surfID, noRTSeq1, "view_unmounted") {
			t.Fatal("no-runtime stale ReleaseNativeViewMount must return false")
		}
		if gotSeq, ok := mgrNoRT.EnsureNativeViewMounted(popCtx); !ok || gotSeq != noRTSeq2 {
			t.Fatalf("no-runtime second EnsureNativeViewMounted mismatch: got=%d want=%d ok=%v", gotSeq, noRTSeq2, ok)
		}
		if !mgrNoRT.ReleaseNativeViewMount(surfID, noRTSeq2, "view_unmounted") {
			t.Fatal("no-runtime ReleaseNativeViewMount(seq2) must tear down instance")
		}
		if gotSeq := mgrNoRT.NativeViewMountSeq(surfID); gotSeq != 0 {
			t.Fatalf("no-runtime nativeInstances must be cleared, got seq=%d", gotSeq)
		}
	})
}
