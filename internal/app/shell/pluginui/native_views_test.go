// native_views_test.go 无头验证通用宿主原生视图注册表、零 WebView 路由、内置 NativeViewSummaryCard
// 渲染/明暗主题/折叠展开/ui.publish 实时增量刷新/受控动作与手势令牌，以及 1,000 卡片帧耗时 P95 预算。
package pluginui

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func mustJSONRaw(v any) json.RawMessage {
	if raw, ok := v.(json.RawMessage); ok {
		return raw
	}
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return json.RawMessage(b)
}

func dispatchTestNativeEvent(t testing.TB, mgr *Manager, pluginID, surfaceID, event string, payload any) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	instGen, mountSeq, _, err := mgr.WaitSurfaceIdentity(ctx, pluginID, surfaceID)
	if err != nil {
		t.Fatalf("WaitSurfaceIdentity(%s, %s) failed: %v", pluginID, surfaceID, err)
	}
	return mgr.DispatchNativeViewEvent(pluginID, instGen, pluginapi.UIPublishBody{
		SurfaceID: surfaceID,
		MountSeq:  mountSeq,
		Event:     event,
		Payload:   mustJSONRaw(payload),
	})
}

func assertNativeNoReactiveIssues(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("发现未追踪信号读取 Untracked: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("发现视图内非法写信号 OwnedWrites: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("发现静态无依赖副作用 StaticEffects: %v", se)
	}
}

func TestNativeViewRegistryAndToolCardRouting(t *testing.T) {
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

	// 内置通用 (UISlotToolCard, NativeViewSummaryCard) 应已默认注册。
	if _, ok := mgr.LookupNativeView(NativeViewKey{
		Slot: pluginapi.UISlotToolCard,
		Kind: pluginapi.NativeViewSummaryCard,
	}); !ok {
		t.Fatalf("built-in (tool_card, summary_card) renderer not registered")
	}

	// 自定义注册通用 (slot, kind) 视图。
	var customRendered atomic.Int64
	mgr.RegisterNativeView(NativeViewKey{
		Slot: pluginapi.UISlotToolCard,
		Kind: pluginapi.NativeViewDiff,
	}, func(nvCtx NativeViewContext) {
		customRendered.Add(1)
		ui.Text("custom:" + nvCtx.SurfaceID)
	})

	entries := []ExternalSlotEntry{
		{
			PluginID:    "com.demo.alpha",
			DisplayName: "Demo Alpha",
			Generation:  "gen-1",
			Slot: pluginapi.UISlotDecl{
				ID:           "demo-summary-card",
				Kind:         pluginapi.UISlotToolCard,
				Presentation: pluginapi.PresentationHostNative,
				NativeView:   pluginapi.NativeViewSummaryCard,
				Tools:        []string{"send_note"},
			},
		},
		{
			PluginID:    "com.demo.alpha",
			DisplayName: "Demo Alpha",
			Generation:  "gen-1",
			Slot: pluginapi.UISlotDecl{
				ID:           "demo-unregistered-card",
				Kind:         pluginapi.UISlotToolCard,
				Presentation: pluginapi.PresentationHostNative,
				NativeView:   pluginapi.NativeViewGallery,
				Tools:        []string{"fallback_tool"},
			},
		},
		{
			PluginID:    "com.demo.beta",
			DisplayName: "Demo Beta",
			Generation:  "gen-2",
			Slot: pluginapi.UISlotDecl{
				ID:           "beta-custom-card",
				Kind:         pluginapi.UISlotToolCard,
				Presentation: pluginapi.PresentationHostNative,
				NativeView:   pluginapi.NativeViewDiff,
				Tools:        []string{"custom_tool"},
			},
		},
	}

	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		CatalogFn: func() []ExternalSlotEntry { return entries },
	})

	// MatchToolCard 同时支持裸工具名与 pluginID/toolName，且不跨插件误配。
	if !adapter.MatchToolCard(stateplugins.ToolCardReq{ToolName: "send_note"}) {
		t.Fatalf("MatchToolCard should match bare tool name")
	}
	if !adapter.MatchToolCard(stateplugins.ToolCardReq{ToolName: "com.demo.alpha/send_note"}) {
		t.Fatalf("MatchToolCard should match namespaced pluginID/toolName")
	}
	if adapter.MatchToolCard(stateplugins.ToolCardReq{ToolName: "com.demo.other/send_note"}) {
		t.Fatalf("MatchToolCard must not match mismatched plugin prefix")
	}

	var fallbackCalled atomic.Int64
	pal := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	pal.Reduced = true
	tester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(pal))
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			adapter.BuildToolCard(locales.Messages{}, stateplugins.ToolCardReq{
				SessionID: "sess-1",
				CallID:    "call-1",
				ToolName:  "com.demo.alpha/send_note",
				Details:   json.RawMessage(`{"summaryCard":{"title":"Demo Card","status":"OK"}}`),
			})
			adapter.BuildToolCard(locales.Messages{}, stateplugins.ToolCardReq{
				SessionID: "sess-1",
				CallID:    "call-2",
				ToolName:  "custom_tool",
			})
			adapter.BuildToolCard(locales.Messages{}, stateplugins.ToolCardReq{
				SessionID:     "sess-1",
				CallID:        "call-3",
				ToolName:      "fallback_tool",
				BuildFallback: func() { fallbackCalled.Add(1) },
			})
		})
	}, 640, 480)
	tester.Frame()
	assertNativeNoReactiveIssues(t, tester)

	if webViewCalls.Load() != 0 {
		t.Fatalf("host_native views must create 0 WebViews, got %d", webViewCalls.Load())
	}
	if customRendered.Load() != 1 {
		t.Fatalf("custom native view render count = %d, want 1", customRendered.Load())
	}
	if fallbackCalled.Load() != 1 {
		t.Fatalf("unregistered native view fallback count = %d, want 1", fallbackCalled.Load())
	}
	if !tester.HasText("Demo Card") {
		t.Fatalf("rendered native summary card missing title")
	}

	// 收集两个异步 MountUI 请求，验证 MountSeq 递增。
	var mounts []pluginapi.UIMountRequest
	for i := 0; i < 2; i++ {
		select {
		case req := <-rt.mountCh:
			mounts = append(mounts, req)
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for MountUI #%d", i+1)
		}
	}
	var alphaMount pluginapi.UIMountRequest
	for _, mReq := range mounts {
		if mReq.SlotID == "demo-summary-card" {
			alphaMount = mReq
		}
	}
	if alphaMount.SurfaceID == "" || alphaMount.MountSeq == 0 {
		t.Fatalf("missing alpha native mount request: %+v", mounts)
	}

	// 幂等重挂载返回相同 MountSeq 且不触发重复 MountUI。
	seqAgain, ok := mgr.EnsureNativeViewMounted(NativeViewContext{
		PluginID:   "com.demo.alpha",
		Generation: "gen-1",
		SlotID:     "demo-summary-card",
		SurfaceID:  alphaMount.SurfaceID,
		Slot:       pluginapi.UISlotToolCard,
		Kind:       pluginapi.NativeViewSummaryCard,
	})
	if !ok || seqAgain != alphaMount.MountSeq {
		t.Fatalf("idempotent remount seq=%d ok=%v, want %d", seqAgain, ok, alphaMount.MountSeq)
	}

	// 未挂载表面、空 SurfaceID、插件不匹配、错代际或错 MountSeq 的事件必须被严格拒绝，不得写入 nativePayloads 造成泄漏。
	instGen, activeSeq, _, err := mgr.WaitSurfaceIdentity(context.Background(), "com.demo.alpha", alphaMount.SurfaceID)
	if err != nil || instGen == "" || activeSeq != alphaMount.MountSeq {
		t.Fatalf("WaitSurfaceIdentity alpha failed: gen=%q seq=%d err=%v", instGen, activeSeq, err)
	}
	if mgr.DispatchNativeViewEvent("com.demo.alpha", instGen, pluginapi.UIPublishBody{
		SurfaceID: "unmounted-surface", MountSeq: alphaMount.MountSeq, Event: "update", Payload: mustJSONRaw(map[string]any{"title": "Leak"}),
	}) {
		t.Fatalf("DispatchNativeViewEvent must reject unmounted surface")
	}
	if mgr.NativeViewPayloadSeq("unmounted-surface") != 0 {
		t.Fatalf("unmounted surface leaked into nativePayloads")
	}
	if mgr.DispatchNativeViewEvent("com.demo.alpha", instGen, pluginapi.UIPublishBody{
		SurfaceID: "", MountSeq: alphaMount.MountSeq, Event: "update", Payload: mustJSONRaw(map[string]any{"title": "Broadcast"}),
	}) {
		t.Fatalf("DispatchNativeViewEvent must reject empty surfaceId")
	}
	if mgr.DispatchNativeViewEvent("com.demo.other", instGen, pluginapi.UIPublishBody{
		SurfaceID: alphaMount.SurfaceID, MountSeq: alphaMount.MountSeq, Event: "update", Payload: mustJSONRaw(map[string]any{"title": "Spoof"}),
	}) {
		t.Fatalf("DispatchNativeViewEvent must reject mismatched pluginID")
	}
	if mgr.DispatchNativeViewEvent("com.demo.alpha", "wrong-gen", pluginapi.UIPublishBody{
		SurfaceID: alphaMount.SurfaceID, MountSeq: alphaMount.MountSeq, Event: "update", Payload: mustJSONRaw(map[string]any{"title": "WrongGen"}),
	}) {
		t.Fatalf("DispatchNativeViewEvent must reject mismatched instanceGeneration")
	}
	if mgr.DispatchNativeViewEvent("com.demo.alpha", instGen, pluginapi.UIPublishBody{
		SurfaceID: alphaMount.SurfaceID, MountSeq: alphaMount.MountSeq + 1, Event: "update", Payload: mustJSONRaw(map[string]any{"title": "WrongSeq"}),
	}) {
		t.Fatalf("DispatchNativeViewEvent must reject mismatched mountSeq")
	}
	if mgr.NativeViewPayloadSeq(alphaMount.SurfaceID) != 0 {
		t.Fatalf("rejected events overwrote nativePayloads")
	}

	// 卸载单个原生视图，验证精确匹配 (SurfaceID, MountSeq) 才执行卸载并携带原 MountSeq 通知 UnmountUI、清理载荷及拒绝迟到事件。
	if !mgr.DispatchNativeViewEvent("com.demo.alpha", instGen, pluginapi.UIPublishBody{
		SurfaceID: alphaMount.SurfaceID, MountSeq: alphaMount.MountSeq, Event: "update",
		Payload: mustJSONRaw(map[string]any{"summaryCard": map[string]any{"title": "Updated"}}),
	}) {
		t.Fatalf("exact DispatchNativeViewEvent must succeed")
	}
	if _, _, hasPayload := mgr.NativeViewPayload(alphaMount.SurfaceID); !hasPayload {
		t.Fatalf("expected payload stored before unmount")
	}
	if mgr.UnmountNativeView(alphaMount.SurfaceID, alphaMount.MountSeq+99, "stale_seq") {
		t.Fatalf("UnmountNativeView must ignore mismatched mountSeq")
	}
	if !mgr.UnmountNativeView(alphaMount.SurfaceID, alphaMount.MountSeq, "test_unmount") {
		t.Fatalf("UnmountNativeView returned false")
	}
	if _, _, hasPayload := mgr.NativeViewPayload(alphaMount.SurfaceID); hasPayload {
		t.Fatalf("expected payload cleared after unmount")
	}
	if mgr.DispatchNativeViewEvent("com.demo.alpha", instGen, pluginapi.UIPublishBody{
		SurfaceID: alphaMount.SurfaceID, MountSeq: alphaMount.MountSeq, Event: "late", Payload: mustJSONRaw(map[string]any{"title": "Late"}),
	}) {
		t.Fatalf("late event after unmount must not be stored")
	}
	if mgr.NativeViewPayloadSeq(alphaMount.SurfaceID) != 0 {
		t.Fatalf("late event leaked back into nativePayloads after unmount")
	}
	rt.mu.Lock()
	unmounts := append([]pluginapi.UIUnmountBody(nil), rt.unmounts...)
	rt.mu.Unlock()
	if len(unmounts) != 1 || unmounts[0].SurfaceID != alphaMount.SurfaceID || unmounts[0].MountSeq != alphaMount.MountSeq {
		t.Fatalf("unexpected UnmountUI bodies: %+v", unmounts)
	}
}

func TestNativeSummaryCardRenderLiveUpdateThemeAndActions(t *testing.T) {
	rt := newFakeRuntime()
	rpcCh := make(chan pluginapi.UIRPCRequest, 4)
	rt.rpcFn = func(_ string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
		rpcCh <- req
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"ok":true}`)}, nil
	}

	type hostActCall struct {
		pluginID string
		act      uischema.HostAction
	}
	actCh := make(chan hostActCall, 8)
	mgr := NewManager(ManagerConfig{
		Runtime: rt,
		HostActionFn: func(_ context.Context, pluginID string, act uischema.HostAction) (json.RawMessage, error) {
			actCh <- hostActCall{pluginID: pluginID, act: act}
			return json.RawMessage(`{"ok":true}`), nil
		},
	})
	defer mgr.Close()

	entries := []ExternalSlotEntry{
		{
			PluginID:    "com.demo.cards",
			DisplayName: "Demo Cards",
			Generation:  "gen-1",
			Slot: pluginapi.UISlotDecl{
				ID:           "summary-slot",
				Kind:         pluginapi.UISlotToolCard,
				Presentation: pluginapi.PresentationHostNative,
				NativeView:   pluginapi.NativeViewSummaryCard,
				Tools:        []string{"brief_tool", "receipt_tool", "rpc_tool"},
			},
		},
	}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		CatalogFn: func() []ExternalSlotEntry { return entries },
	})

	briefDetails := json.RawMessage(`{
		"summaryCard": {
			"title": "审阅简报",
			"icon": "search",
			"status": "已就绪",
			"statusTone": "success",
			"badges": [{"label": "8 个文件", "tone": "neutral"}, {"label": "含批准计划", "tone": "info"}],
			"fields": [{"label": "背景", "value": "统一插件原生视图渲染"}],
			"items": ["a/f1.go", "a/f2.go", "a/f3.go", "a/f4.go", "a/f5.go", "a/f6.go", "a/f7.go", "a/f8.go"],
			"preview": "review/intent.md",
			"primaryAction": {
				"id": "preview-btn",
				"label": "预览简报",
				"icon": "eye",
				"hostAction": "openPanel",
				"target": "file_preview",
				"payload": {"path": "review/intent.md"}
			},
			"linkAction": {
				"id": "open-link",
				"label": "review/intent.md",
				"icon": "file-text",
				"hostAction": "openPanel",
				"target": "file_preview",
				"targetPath": "review/intent.md"
			}
		}
	}`)
	receiptDetails := json.RawMessage(`{
		"summaryCard": {
			"title": "发给 Worker A",
			"icon": "send",
			"status": "排队中",
			"statusTone": "info",
			"preview": "请检查鉴权逻辑",
			"body": "完整信件正文内容：请检查鉴权与限频边界",
			"primaryAction": {
				"id": "jump-peer",
				"label": "跳转会话",
				"icon": "arrow-up-right",
				"hostAction": "openSession",
				"target": "sess-target-1"
			}
		}
	}`)
	rpcDetails := json.RawMessage(`{
		"summaryCard": {
			"title": "异步刷新卡片",
			"status": "待同步",
			"primaryAction": {
				"id": "sync-btn",
				"label": "立即刷新",
				"rpcMethod": "demo.refresh",
				"rpcArgs": {"force": true}
			}
		}
	}`)

	lightPal := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	lightPal.Reduced = true
	darkPal := kit.PlumePalette(true, state.AccentPresets[0].Color, 0.5)
	darkPal.Reduced = true
	palSig := ui.NewSignal(lightPal)

	tester := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill), s.Gap(theme.Space8), s.Padding(theme.Space8)).Children(func() {
			adapter.BuildToolCard(locales.Messages{}, stateplugins.ToolCardReq{
				SessionID: "sess-main",
				CallID:    "call-brief",
				ToolName:  "brief_tool",
				Details:   briefDetails,
			})
			adapter.BuildToolCard(locales.Messages{}, stateplugins.ToolCardReq{
				SessionID: "sess-main",
				CallID:    "call-receipt",
				ToolName:  "receipt_tool",
				Details:   receiptDetails,
			})
			adapter.BuildToolCard(locales.Messages{}, stateplugins.ToolCardReq{
				SessionID: "sess-main",
				CallID:    "call-rpc",
				ToolName:  "rpc_tool",
				Details:   rpcDetails,
			})
		})
	}, 720, 760)
	tester.Frame()
	tester.Frame()
	assertNativeNoReactiveIssues(t, tester)

	// 1. 验证基础字段、徽标、溢出芯片（8 -> 显示 6 + "+2"）与默认折叠正文。
	for _, want := range []string{"审阅简报", "已就绪", "8 个文件", "含批准计划", "统一插件原生视图渲染", "f1.go", "+2", "发给 Worker A", "排队中"} {
		if !tester.HasText(want) {
			t.Fatalf("missing rendered text %q", want)
		}
	}
	if tester.HasText("完整信件正文内容") {
		t.Fatalf("collapsible body should stay hidden before click")
	}

	// 2. 明暗主题热切换验证零违例。
	palSig.Set(darkPal)
	tester.Frame()
	assertNativeNoReactiveIssues(t, tester)

	// 3. 点击回执卡片头展开折叠正文，再次点击收起。
	if err := tester.Click("发给 Worker A"); err != nil {
		t.Fatalf("click receipt header failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("完整信件正文内容：请检查鉴权与限频边界") {
		t.Fatalf("expanded body text not visible after header click")
	}
	if err := tester.Click("发给 Worker A"); err != nil {
		t.Fatalf("collapse receipt header failed: %v", err)
	}
	tester.Frame()
	if tester.HasText("完整信件正文内容：请检查鉴权与限频边界") {
		t.Fatalf("body text should collapse after second click")
	}

	// 4. 模拟插件经 ui.publish 实时更新回执状态（排队中 -> 已回复）。
	receiptSID := externalSlotKey("com.demo.cards", "summary-slot") + ":call-receipt"
	dispatchTestNativeEvent(t, mgr, "com.demo.cards", receiptSID, "summary.update", map[string]any{
		"summaryCard": map[string]any{
			"title":      "发给 Worker A",
			"icon":       "send",
			"status":     "已回复",
			"statusTone": "success",
			"preview":    "请检查鉴权逻辑",
			"body":       "完整信件正文内容：请检查鉴权与限频边界",
			"primaryAction": map[string]any{
				"id":         "jump-peer",
				"label":      "跳转会话",
				"icon":       "arrow-up-right",
				"hostAction": "openSession",
				"target":     "sess-target-1",
			},
		},
	})
	tester.Frame()
	assertNativeNoReactiveIssues(t, tester)
	if !tester.HasText("已回复") {
		t.Fatalf("live ui.publish status update did not reflect in rendered tree")
	}

	// 4b. 同数量徽标仅修改文案与色调时（仍为 2 个徽标）必须即时重绘，不得因 len(Badges) 未变而漏刷。
	briefSID := externalSlotKey("com.demo.cards", "summary-slot") + ":call-brief"
	dispatchTestNativeEvent(t, mgr, "com.demo.cards", briefSID, "summary.update", map[string]any{
		"summaryCard": map[string]any{
			"title":      "审阅简报",
			"icon":       "search",
			"status":     "已更新",
			"statusTone": "warning",
			"badges": []map[string]any{
				{"label": "12 个文件", "tone": "warning"},
				{"label": "计划已修订", "tone": "success"},
			},
			"fields": []map[string]any{
				{"label": "背景", "value": "统一插件原生视图渲染"},
			},
			"items":   []string{"a/f1.go", "a/f2.go", "a/f3.go", "a/f4.go", "a/f5.go", "a/f6.go", "a/f7.go", "a/f8.go"},
			"preview": "review/intent.md",
			"primaryAction": map[string]any{
				"id":         "preview-btn",
				"label":      "预览简报",
				"icon":       "eye",
				"hostAction": "openPanel",
				"target":     "file_preview",
				"payload":    map[string]any{"path": "review/intent.md"},
			},
		},
	})
	tester.Frame()
	assertNativeNoReactiveIssues(t, tester)
	if !tester.HasText("12 个文件") || !tester.HasText("计划已修订") || tester.HasText("8 个文件") {
		t.Fatalf("same-length badge label/tone update did not trigger redraw")
	}

	// 5. 点击 primaryAction（openPanel + file_preview）、linkAction（openPanel）、openSession 与 rpcMethod。
	if err := tester.Click("预览简报"); err != nil {
		t.Fatalf("click 预览简报 failed: %v", err)
	}
	select {
	case got := <-actCh:
		if got.act.Kind != uischema.HostActionOpenPanel || got.act.Target != "file_preview" ||
			got.act.Payload["path"] != "review/intent.md" || got.act.Payload["sessionId"] != "sess-main" {
			t.Fatalf("unexpected openPanel primaryAction: %+v", got)
		}
		if err := got.act.Validate(); err != nil {
			t.Fatalf("openPanel action invalid: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for openPanel host action")
	}

	if err := tester.Click("跳转会话"); err != nil {
		t.Fatalf("click 跳转会话 failed: %v", err)
	}
	select {
	case got := <-actCh:
		if got.act.Kind != uischema.HostActionOpenSession || got.act.Target != "sess-target-1" {
			t.Fatalf("unexpected openSession primaryAction: %+v", got)
		}
		if len(got.act.GestureToken) < 16 || got.act.Validate() != nil {
			t.Fatalf("openSession missing valid auto-minted GestureToken: %+v", got.act)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for openSession host action")
	}

	if err := tester.Click("立即刷新"); err != nil {
		t.Fatalf("click 立即刷新 failed: %v", err)
	}
	select {
	case got := <-rpcCh:
		if got.Method != "demo.refresh" || got.SessionID != "sess-main" {
			t.Fatalf("unexpected ui.rpc request: %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for ui.rpc request")
	}

	// 6. 兼容旧 navigate 动作归一化校验。
	navSess, ok := resolveSummaryCardHostAction(summaryCardAction{
		HostAction: "navigate", TargetKind: "session", TargetSessionID: "sess-nav",
	}, "")
	if !ok || navSess.Kind != uischema.HostActionOpenSession || navSess.Target != "sess-nav" {
		t.Fatalf("navigate session normalization failed: %+v ok=%v", navSess, ok)
	}
	navFile, ok := resolveSummaryCardHostAction(summaryCardAction{
		HostAction: "navigate", TargetKind: "file_preview", TargetPath: "review/intent.md",
	}, "sess-split-2")
	if !ok || navFile.Kind != uischema.HostActionOpenPanel || navFile.Target != "file_preview" ||
		navFile.Payload["path"] != "review/intent.md" || navFile.Payload["sessionId"] != "sess-split-2" {
		t.Fatalf("navigate file_preview normalization failed: %+v ok=%v", navFile, ok)
	}
	openFileDefaultSID, ok := resolveSummaryCardHostAction(summaryCardAction{
		HostAction: "openPanel", Target: "file_preview", Payload: map[string]any{"path": "review/intent.md", "sessionId": "   "},
	}, "sess-pane-a")
	if !ok || openFileDefaultSID.Payload["sessionId"] != "sess-pane-a" {
		t.Fatalf("openPanel file_preview should backfill blank sessionId from defaultSessionID: %+v ok=%v", openFileDefaultSID, ok)
	}
	openFileExplicitSID, ok := resolveSummaryCardHostAction(summaryCardAction{
		HostAction: "openPanel", Target: "file_preview", TargetSessionID: "sess-explicit", TargetPath: "review/intent.md",
	}, "sess-pane-a")
	if !ok || openFileExplicitSID.Payload["sessionId"] != "sess-explicit" {
		t.Fatalf("openPanel file_preview should prefer targetSessionId over defaultSessionID: %+v ok=%v", openFileExplicitSID, ok)
	}
}

func TestNativeSummaryCards1000FrameP95Budget(t *testing.T) {
	const cardCount = 1000
	mgr := NewManager(ManagerConfig{Runtime: newFakeRuntime()})
	defer mgr.Close()

	entries := []ExternalSlotEntry{
		{
			PluginID:    "com.demo.scale",
			DisplayName: "Scale Plugin",
			Generation:  "gen-1",
			Slot: pluginapi.UISlotDecl{
				ID:           "receipt-card",
				Kind:         pluginapi.UISlotToolCard,
				Presentation: pluginapi.PresentationHostNative,
				NativeView:   pluginapi.NativeViewSummaryCard,
				Tools:        []string{"send_msg"},
			},
		},
	}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		CatalogFn: func() []ExternalSlotEntry { return entries },
	})

	reqs := make([]stateplugins.ToolCardReq, cardCount)
	for i := 0; i < cardCount; i++ {
		reqs[i] = stateplugins.ToolCardReq{
			SessionID: "sess-scale",
			CallID:    fmt.Sprintf("call-%04d", i),
			ToolName:  "send_msg",
			Details: json.RawMessage(fmt.Sprintf(
				`{"summaryCard":{"title":"Peer #%04d","icon":"send","status":"排队中","statusTone":"info","preview":"message payload %d","body":"full body %d","primaryAction":{"id":"open","label":"查看","hostAction":"openSession","target":"sess-%04d"}}}`,
				i, i, i, i,
			)),
		}
	}

	pal := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	pal.Reduced = true
	tester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(pal))
		ui.Column().Style(s.Width(s.Fill), s.Gap(theme.Space4)).Children(func() {
			for _, req := range reqs {
				adapter.BuildToolCard(locales.Messages{}, req)
			}
		})
	}, 720, 900)
	// 首帧建树预热，随后在 1,000 张同屏卡片下连续测试单卡实时推送 + 整帧渲染耗时。
	tester.Frame()
	tester.Frame()
	assertNativeNoReactiveIssues(t, tester)

	const samples = 25
	durations := make([]time.Duration, 0, samples)
	prefix := externalSlotKey("com.demo.scale", "receipt-card")
	type cardIdent struct {
		sid string
		gen string
		seq uint64
	}
	idents := make([]cardIdent, samples)
	for i := 0; i < samples; i++ {
		sid := fmt.Sprintf("%s:call-%04d", prefix, i)
		gen, seq, _, err := mgr.WaitSurfaceIdentity(context.Background(), "com.demo.scale", sid)
		if err != nil {
			t.Fatalf("WaitSurfaceIdentity(%s) failed: %v", sid, err)
		}
		idents[i] = cardIdent{sid: sid, gen: gen, seq: seq}
	}
	for i := 0; i < samples; i++ {
		id := idents[i]
		start := time.Now()
		mgr.DispatchNativeViewEvent("com.demo.scale", id.gen, pluginapi.UIPublishBody{
			SurfaceID: id.sid,
			MountSeq:  id.seq,
			Event:     "summary.update",
			Payload: mustJSONRaw(map[string]any{
				"summaryCard": map[string]any{
					"title":      fmt.Sprintf("Peer #%04d", i),
					"icon":       "send",
					"status":     "已送达",
					"statusTone": "success",
					"preview":    fmt.Sprintf("message payload %d", i),
					"body":       fmt.Sprintf("full body %d", i),
				},
			}),
		})
		tester.Frame()
		durations = append(durations, time.Since(start))
	}

	slices.Sort(durations)
	p95Idx := (len(durations)*95 + 99) / 100
	if p95Idx >= len(durations) {
		p95Idx = len(durations) - 1
	}
	p95 := durations[p95Idx]
	t.Logf("1000 NativeViewSummaryCards incremental frame render: p50=%v p95=%v max=%v",
		durations[len(durations)/2], p95, durations[len(durations)-1])
	const budget = 8330 * time.Microsecond
	if p95 > budget {
		t.Fatalf("1000 NativeViewSummaryCards frame P95 = %v exceeds 8.33ms budget", p95)
	}
}

func TestNativeRequestCardSummaryRendererAndRPCAction(t *testing.T) {
	rt := newFakeRuntime()
	rpcCh := make(chan pluginapi.UIRPCRequest, 4)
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

	if _, ok := mgr.LookupNativeView(NativeViewKey{
		Slot: pluginapi.UISlotRequestCard,
		Kind: pluginapi.NativeViewSummaryCard,
	}); !ok {
		t.Fatalf("built-in (request_card, summary_card) renderer not registered")
	}

	entries := []ExternalSlotEntry{
		{
			PluginID:    "plume.spawn-session",
			DisplayName: "派生会话",
			Generation:  "gen-req-1",
			Slot: pluginapi.UISlotDecl{
				ID:           "offer-request",
				Kind:         pluginapi.UISlotRequestCard,
				Title:        "另开会话确认",
				Presentation: pluginapi.PresentationHostNative,
				NativeView:   pluginapi.NativeViewSummaryCard,
				Tools:        []string{"spawn_session"},
			},
		},
	}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		CatalogFn: func() []ExternalSlotEntry { return entries },
	})

	if !adapter.MatchRequestCard(stateplugins.RequestCardReq{ToolName: "spawn_session"}) {
		t.Fatal("MatchRequestCard should match bare tool name")
	}
	if !adapter.MatchRequestCard(stateplugins.RequestCardReq{ToolName: "plume.spawn-session/spawn_session"}) {
		t.Fatal("MatchRequestCard should match namespaced pluginID/toolName")
	}
	if adapter.MatchRequestCard(stateplugins.RequestCardReq{ToolName: "com.other.plugin/spawn_session"}) {
		t.Fatal("MatchRequestCard must not match mismatched plugin prefix")
	}

	var rendered atomic.Bool
	var fallbackCalled atomic.Int64
	pal := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	pal.Reduced = true
	tester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(pal))
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			ok := adapter.BuildRequestCard(stateplugins.RequestCardReq{
				SessionID: "sess-req-1",
				RequestID: "offer-1",
				ToolName:  "plume.spawn-session/spawn_session",
				Title:     "另开会话确认",
				Payload: json.RawMessage(`{
					"summaryCard": {
						"title": "是否在新会话中处理重构任务",
						"status": "待确认",
						"statusTone": "info",
						"preview": "点击确认后创建独立会话",
						"primaryAction": {
							"id": "accept-offer",
							"label": "开启新会话",
							"icon": "play",
							"rpcMethod": "offer.accept",
							"rpcArgs": {"offerId": "offer-1", "sessionId": "sess-req-1"}
						}
					}
				}`),
				BuildFallback: func() { fallbackCalled.Add(1) },
			})
			rendered.Store(ok)
		})
	}, 640, 320)
	tester.Frame()
	assertNativeNoReactiveIssues(t, tester)

	if !rendered.Load() || fallbackCalled.Load() != 0 {
		t.Fatalf("BuildRequestCard host_native summary_card failed: rendered=%v fallback=%d", rendered.Load(), fallbackCalled.Load())
	}
	if webViewCalls.Load() != 0 {
		t.Fatalf("host_native request_card must create 0 WebViews, got %d", webViewCalls.Load())
	}
	if !tester.HasText("是否在新会话中处理重构任务") || !tester.HasText("开启新会话") {
		t.Fatalf("request_card summary_card missing expected text, got=%q", tester.Texts())
	}

	select {
	case mReq := <-rt.mountCh:
		if mReq.Kind != pluginapi.UISlotRequestCard || mReq.SlotID != "offer-request" {
			t.Fatalf("unexpected MountUI for request_card: %+v", mReq)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for MountUI on host_native request_card")
	}

	if err := tester.Click("开启新会话"); err != nil {
		t.Fatalf("clicking request_card primary action failed: %v", err)
	}
	select {
	case rpcReq := <-rpcCh:
		if rpcReq.Method != "offer.accept" || rpcReq.SessionID != "sess-req-1" {
			t.Fatalf("unexpected request_card RPC: %+v", rpcReq)
		}
		var args struct {
			OfferID string `json:"offerId"`
		}
		if err := json.Unmarshal(rpcReq.Args, &args); err != nil || args.OfferID != "offer-1" {
			t.Fatalf("unexpected offer.accept RPC args: %s err=%v", string(rpcReq.Args), err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for offer.accept RPC after request_card button click")
	}
	tester.Frame()
	assertNativeNoReactiveIssues(t, tester)
}

func BenchmarkNativeSummaryCards1000(b *testing.B) {
	const cardCount = 1000
	mgr := NewManager(ManagerConfig{Runtime: newFakeRuntime()})
	defer mgr.Close()

	entries := []ExternalSlotEntry{
		{
			PluginID:    "com.demo.bench",
			DisplayName: "Bench Plugin",
			Generation:  "gen-1",
			Slot: pluginapi.UISlotDecl{
				ID:           "receipt-card",
				Kind:         pluginapi.UISlotToolCard,
				Presentation: pluginapi.PresentationHostNative,
				NativeView:   pluginapi.NativeViewSummaryCard,
				Tools:        []string{"send_msg"},
			},
		},
	}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		CatalogFn: func() []ExternalSlotEntry { return entries },
	})

	reqs := make([]stateplugins.ToolCardReq, cardCount)
	for i := 0; i < cardCount; i++ {
		reqs[i] = stateplugins.ToolCardReq{
			SessionID: "sess-bench",
			CallID:    fmt.Sprintf("call-%04d", i),
			ToolName:  "send_msg",
			Details: json.RawMessage(fmt.Sprintf(
				`{"summaryCard":{"title":"Peer #%04d","icon":"send","status":"排队中","statusTone":"info","preview":"msg %d","body":"body %d"}}`,
				i, i, i,
			)),
		}
	}

	pal := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	pal.Reduced = true
	tester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(pal))
		ui.Column().Style(s.Width(s.Fill), s.Gap(theme.Space4)).Children(func() {
			for _, req := range reqs {
				adapter.BuildToolCard(locales.Messages{}, req)
			}
		})
	}, 720, 900)
	tester.Frame()
	tester.Frame()

	prefix := externalSlotKey("com.demo.bench", "receipt-card")
	type benchIdent struct {
		sid string
		gen string
		seq uint64
	}
	idents := make([]benchIdent, cardCount)
	for i := 0; i < cardCount; i++ {
		sid := fmt.Sprintf("%s:call-%04d", prefix, i)
		gen, seq, _, err := mgr.WaitSurfaceIdentity(context.Background(), "com.demo.bench", sid)
		if err != nil {
			b.Fatalf("WaitSurfaceIdentity(%s) failed: %v", sid, err)
		}
		idents[i] = benchIdent{sid: sid, gen: gen, seq: seq}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		idx := i % cardCount
		id := idents[idx]
		mgr.DispatchNativeViewEvent("com.demo.bench", id.gen, pluginapi.UIPublishBody{
			SurfaceID: id.sid,
			MountSeq:  id.seq,
			Event:     "summary.update",
			Payload: mustJSONRaw(map[string]any{
				"summaryCard": map[string]any{
					"title":      fmt.Sprintf("Peer #%04d", idx),
					"icon":       "send",
					"status":     fmt.Sprintf("已更新-%d", i),
					"statusTone": "success",
					"preview":    fmt.Sprintf("msg %d", idx),
				},
			}),
		})
		tester.Frame()
	}
}
