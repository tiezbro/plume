// panel_popout_plugins_test.go 验证 L4-03/08：PanelBodyReq 透传 NewWebView/OwnerSessionID 与热停用插件关闭弹出面板窗。
package frame

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func TestPluginPanelBodyReqForwardsNewWebViewAndOwnerSessionID(t *testing.T) {
	var lastReq stateplugins.PanelBodyReq
	h := &Host{
		PluginSlotsHost: PluginSlotsHost{
			PluginPanelSpecs: func(locales.Messages) []stateplugins.PluginPanelSpec {
				return []stateplugins.PluginPanelSpec{{Kind: "test-wv-kind", Title: "WV Panel", Multiple: true}}
			},
			HasPluginPanelKind: func(kind string) bool {
				return kind == "test-wv-kind"
			},
			BuildPluginPanelBody: func(_ locales.Messages, req stateplugins.PanelBodyReq) {
				lastReq = req
				ui.Box().Key("wv-body").Style(s.Width(s.Fill), s.Height(s.Fill))
			},
		},
	}

	mainWVCalls := 0
	a := &state.App{
		RT:        &state.Runtime{},
		CurrentID: "sess-main",
		Host: state.HostBridgeState{
			NewWebView: func(mygo.WebViewOptions) (*mygo.WebView, error) {
				mainWVCalls++
				return nil, nil
			},
		},
	}
	ctrl := NewController(a, h)

	pal := kit.PlumePalette(false, s.RGB(51, 156, 255), 0.5)

	// 1. 主窗渲染：透传主窗 NewWebView、当前会话 ID 与稳定 TabKey。
	mainRef, ok := ctrl.Open(OpenRequest{Kind: "test-wv-kind", Key: "test-wv-kind:side-1", Multiple: true, OpenPanel: true})
	if !ok {
		t.Fatal("主窗打开插件标签失败")
	}
	tester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(pal))
		ctrl.buildPluginPanelTabContent(mainRef, nil)
	}, 600, 400)
	tester.Frame()
	assertNoReactiveIssues(t, tester)

	if lastReq.Popout || lastReq.OwnerSessionID != "sess-main" || lastReq.WindowID != state.MainWindowID || lastReq.NewWebView == nil || lastReq.TabKey != "test-wv-kind:side-1" {
		t.Fatalf("主窗 PanelBodyReq 字段异常：%+v", lastReq)
	}
	_ = lastReq.NewWebView(mygo.WebViewOptions{})
	if mainWVCalls != 1 {
		t.Fatalf("主窗 PanelBodyReq.NewWebView 应转发至主窗工厂，calls=%d", mainWVCalls)
	}

	// 2. 弹出窗渲染：透传弹出窗专属 NewWebView、OwnerSessionID 与稳定 WindowID，绝不串用主窗工厂。
	popWVCalls := 0
	ownerScope := statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "sess-owner"}
	tab2, ok := ctrl.Open(OpenRequest{Scope: ownerScope, Kind: "test-wv-kind", Key: "test-wv-kind:side-2", Multiple: true, OpenPanel: true})
	if !ok {
		t.Fatal("打开待弹出标签失败")
	}
	popRef, ok := ctrl.Detach(tab2.ID, "panel-pop-9")
	if !ok {
		t.Fatal("Detach 到独立弹出窗失败")
	}
	ctrl.BindPopoutWebViewFactory(popRef.ID, func(mygo.WebViewOptions) (*mygo.WebView, error) {
		popWVCalls++
		return nil, nil
	})

	popTester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(pal))
		ctrl.buildPluginPanelTabContent(popRef, nil)
	}, 600, 400)
	popTester.Frame()
	assertNoReactiveIssues(t, popTester)

	if !lastReq.Popout || lastReq.OwnerSessionID != "sess-owner" || lastReq.WindowID != "panel-pop-9" || lastReq.NewWebView == nil || lastReq.TabKey != "test-wv-kind:side-2" {
		t.Fatalf("弹出窗 PanelBodyReq 字段异常：got=%+v", lastReq)
	}
	_ = lastReq.NewWebView(mygo.WebViewOptions{})
	if popWVCalls != 1 || mainWVCalls != 1 {
		t.Fatalf("弹出窗 PanelBodyReq.NewWebView 应调用弹出窗自身工厂：pop=%d main=%d", popWVCalls, mainWVCalls)
	}

	// 3. 无显式 WindowID 的弹出窗：WindowID 回落为稳定的 panel-tab-<tabID>。
	tab3, ok := ctrl.Open(OpenRequest{Scope: ownerScope, Kind: "test-wv-kind", Multiple: true, OpenPanel: true})
	if !ok {
		t.Fatal("打开无显式 WindowID 弹出标签失败")
	}
	noWinRef, ok := ctrl.Detach(tab3.ID, "")
	if !ok {
		t.Fatal("空 targetWindowID Detach 失败")
	}
	noWinTester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(pal))
		ctrl.buildPluginPanelTabContent(noWinRef, nil)
	}, 600, 400)
	noWinTester.Frame()
	assertNoReactiveIssues(t, noWinTester)
	wantFallbackID := fmt.Sprintf("panel-tab-%d", noWinRef.ID)
	if lastReq.WindowID != wantFallbackID {
		t.Fatalf("无显式 WindowID 的弹出窗应回落 %s，实际=%q", wantFallbackID, lastReq.WindowID)
	}
}

func TestPruneDisabledPluginTabsClosesPopoutPanelWindows(t *testing.T) {
	enabled := true
	var closedTabID int
	var cleanedTabID int
	var cleanedKind string

	a := &state.App{
		RT:        &state.Runtime{},
		CurrentID: "s1",
	}
	h := &Host{
		PluginSlotsHost: PluginSlotsHost{
			HasPluginPanelKind: func(kind string) bool {
				return enabled && kind == "test-wv-kind"
			},
			CleanupPanelTab: func(tabID int, kind string) {
				cleanedTabID = tabID
				cleanedKind = kind
			},
		},
		ClosePopoutWindowByTabID: func(tabID int, _ bool) {
			closedTabID = tabID
		},
	}
	ctrl := NewController(a, h)

	// 打开插件标签并全部弹出，使主窗停靠列表为空，验证热停用仍能彻底清理独立弹出窗。
	tabRef, ok := ctrl.Open(OpenRequest{Kind: "test-wv-kind", OpenPanel: true})
	if !ok {
		t.Fatal("打开插件标签失败")
	}
	popRef, ok := ctrl.Detach(tabRef.ID, "panel-pop-3")
	if !ok {
		t.Fatal("弹出插件标签失败")
	}
	if snap := ctrl.LayoutSnapshot("s1"); len(snap.Tabs) != 0 || len(snap.Detached) != 1 {
		t.Fatalf("前置条件异常：docked=%d detached=%d", len(snap.Tabs), len(snap.Detached))
	}

	enabled = false
	ctrl.ReconcileCatalog()

	if closedTabID != popRef.ID || cleanedTabID != popRef.ID || cleanedKind != "test-wv-kind" || ctrl.HasPopoutTab(popRef.ID) {
		t.Fatalf("停用插件后应关闭并清理其独立弹出窗：closed=%d cleaned=%d:%q stillPopout=%v",
			closedTabID, cleanedTabID, cleanedKind, ctrl.HasPopoutTab(popRef.ID))
	}
}

func TestSingleInstancePluginPopoutReopenFocusesExistingPopout(t *testing.T) {
	var focusedTabID int
	a := &state.App{
		RT:        &state.Runtime{},
		CurrentID: "s1",
	}
	h := &Host{
		PluginSlotsHost: PluginSlotsHost{
			HasPluginPanelKind: func(kind string) bool {
				return kind == "ext:plume.preview:preview-panel" || kind == "ext:plume.browser:browser-panel"
			},
		},
		FocusPopoutWindowByTabID: func(tabID int) bool {
			focusedTabID = tabID
			return true
		},
	}
	ctrl := NewController(a, h)

	ref, ok := ctrl.Open(OpenRequest{Kind: state.PanelTabKind("ext:plume.preview:preview-panel"), OpenPanel: true})
	if !ok {
		t.Fatal("打开单实例预览面板失败")
	}
	popRef, ok := ctrl.Detach(ref.ID, "pop-preview")
	if !ok {
		t.Fatal("弹出预览面板失败")
	}

	reopened, ok := ctrl.Open(OpenRequest{Kind: state.PanelTabKind("ext:plume.preview:preview-panel"), OpenPanel: true})
	if !ok || reopened.ID != popRef.ID {
		t.Fatalf("再次打开已弹出单实例插件应复用副窗 %d，实际=%+v ok=%v", popRef.ID, reopened, ok)
	}
	if focusedTabID != popRef.ID {
		t.Fatalf("预期聚焦副窗 %d，实际=%d", popRef.ID, focusedTabID)
	}
	if snap := ctrl.LayoutSnapshot("s1"); len(snap.Tabs) != 0 || len(snap.Detached) != 1 {
		t.Fatalf("主窗不应克隆重复标签：docked=%d detached=%d", len(snap.Tabs), len(snap.Detached))
	}
}

func TestCoreFlatPanelKindRecognizesCanonicalBuiltinPanels(t *testing.T) {
	for _, kind := range []state.PanelTabKind{
		"ext:plume.side-chat:side-chat",
		"ext:plume.subagents:subagents",
		"ext:plume.browser:browser-panel",
		"ext:plume.preview:preview-panel",
	} {
		if !isCoreFlatPanelKind(kind) {
			t.Fatalf("核心内置面板 %q 必须在 StartPane 顶层平铺展示", kind)
		}
	}
	if isCoreFlatPanelKind("ext:com.thirdparty:board") {
		t.Fatal("第三方插件面板应归入 Plugins 子菜单而非顶层平铺")
	}
}
