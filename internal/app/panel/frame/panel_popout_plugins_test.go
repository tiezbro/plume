// panel_popout_plugins_test.go 验证 L4-03/08：PanelBodyReq 透传 NewWebView/OwnerSessionID 与热停用插件关闭弹出面板窗。
package frame

import (
	"context"
	"fmt"
	"testing"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

type stubWebViewPopoutWin struct {
	closed     bool
	newWVCalls int
}

func (w *stubWebViewPopoutWin) Focus()              {}
func (w *stubWebViewPopoutWin) IsFocused() bool     { return true }
func (w *stubWebViewPopoutWin) Close()              { w.closed = true }
func (w *stubWebViewPopoutWin) SetAlwaysOnTop(bool) {}
func (w *stubWebViewPopoutWin) Update(fn func()) {
	if fn != nil {
		fn()
	}
}
func (w *stubWebViewPopoutWin) Bounds() mygo.Rectangle                { return mygo.Rectangle{} }
func (w *stubWebViewPopoutWin) OnClose(func(*mygo.CloseEvent)) func() { return func() {} }
func (w *stubWebViewPopoutWin) OnClosed(func()) func()                { return func() {} }
func (w *stubWebViewPopoutWin) NewWebView(mygo.WebViewOptions) (*mygo.WebView, error) {
	w.newWVCalls++
	return nil, nil
}

type stubPluginPanel struct {
	lastReq stateplugins.PanelBodyReq
}

func (p *stubPluginPanel) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{
		ID:             "plume.test-wv-panel",
		Version:        "1.0.0",
		DefaultEnabled: true,
		CanDisable:     true,
	}
}
func (p *stubPluginPanel) Activate(stateplugins.HostContext) error { return nil }
func (p *stubPluginPanel) Deactivate(context.Context) error        { return nil }
func (p *stubPluginPanel) PanelSpecs(locales.Messages) []stateplugins.PluginPanelSpec {
	return []stateplugins.PluginPanelSpec{{Kind: "test-wv-kind", Title: "WV Panel"}}
}
func (p *stubPluginPanel) BuildPanelBody(_ locales.Messages, req stateplugins.PanelBodyReq) {
	p.lastReq = req
	ui.Box().Key("wv-body").Style(s.Width(s.Fill), s.Height(s.Fill))
}
func (p *stubPluginPanel) CleanupPanelTab(int, string)          {}
func (p *stubPluginPanel) PanelConsumesEscape(int, string) bool { return false }

var _ stateplugins.PanelTabContributor = (*stubPluginPanel)(nil)

func TestPluginPanelBodyReqForwardsNewWebViewAndOwnerSessionID(t *testing.T) {
	reg := stateplugins.NewRegistry()
	plug := &stubPluginPanel{}
	if err := reg.Register(plug); err != nil {
		t.Fatal(err)
	}
	reg.ConfigureEnabled(func(string, bool) bool { return true })
	if err := reg.ActivateAll(func(string) stateplugins.HostContext { return nil }); err != nil {
		t.Fatal(err)
	}

	mainWVCalls := 0
	a := &state.App{
		RT:        &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}},
		CurrentID: "sess-main",
		Panels: state.PanelHostState{
			PanelOpen: true,
		},
		Host: state.HostBridgeState{
			NewWebView: func(mygo.WebViewOptions) (*mygo.WebView, error) {
				mainWVCalls++
				return nil, nil
			},
		},
	}

	pal := kit.PlumePalette(false, s.RGB(51, 156, 255), 0.5)

	// 1. 主窗渲染：透传主窗 NewWebView 与当前会话 ID。
	mainTab := &state.PanelTab{Id: 1, Kind: "test-wv-kind"}
	a.Panels.PanelTabs = []*state.PanelTab{mainTab}
	tester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(pal))
		newView(a, nil).buildPluginPanelTabContent(mainTab, nil)
	}, 600, 400)
	tester.Frame()
	assertNoReactiveIssues(t, tester)

	if plug.lastReq.Popout || plug.lastReq.OwnerSessionID != "sess-main" || plug.lastReq.WindowID != "main" || plug.lastReq.NewWebView == nil {
		t.Fatalf("主窗 PanelBodyReq 字段异常：%+v", plug.lastReq)
	}
	_ = plug.lastReq.NewWebView(mygo.WebViewOptions{})
	if mainWVCalls != 1 {
		t.Fatalf("主窗 PanelBodyReq.NewWebView 应转发至主窗工厂，calls=%d", mainWVCalls)
	}

	// 2. 弹出窗渲染：透传弹出窗 pw.Win.NewWebView、pw.OwnerSessionID 与稳定 WindowID，绝不串用主窗工厂。
	popWin := &stubWebViewPopoutWin{}
	popTab := &state.PanelTab{Id: 2, Kind: "test-wv-kind"}
	pw := &state.PanelPopoutWindow{Id: 9, OwnerSessionID: "sess-owner", Tab: popTab, Win: popWin}
	a.Panels.PanelWindows = []*state.PanelPopoutWindow{pw}

	popTester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(pal))
		newView(a, nil).buildPluginPanelTabContent(popTab, nil)
	}, 600, 400)
	popTester.Frame()
	assertNoReactiveIssues(t, popTester)

	wantPopWinID := fmt.Sprintf("panel-%p", popWin)
	if !plug.lastReq.Popout || plug.lastReq.OwnerSessionID != "sess-owner" || plug.lastReq.WindowID != wantPopWinID || plug.lastReq.NewWebView == nil {
		t.Fatalf("弹出窗 PanelBodyReq 字段异常：got=%+v wantWindowID=%q", plug.lastReq, wantPopWinID)
	}
	_ = plug.lastReq.NewWebView(mygo.WebViewOptions{})
	if popWin.newWVCalls != 1 || mainWVCalls != 1 {
		t.Fatalf("弹出窗 PanelBodyReq.NewWebView 应调用弹出窗自身工厂：pop=%d main=%d", popWin.newWVCalls, mainWVCalls)
	}

	// 3. 无 Win 句柄的弹出窗：WindowID 回落为稳定的 panel-tab-<tabID>。
	noWinTab := &state.PanelTab{Id: 42, Kind: "test-wv-kind"}
	pwNoWin := &state.PanelPopoutWindow{Id: 10, OwnerSessionID: "sess-owner", Tab: noWinTab, Win: nil}
	a.Panels.PanelWindows = []*state.PanelPopoutWindow{pwNoWin}
	noWinTester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(pal))
		newView(a, nil).buildPluginPanelTabContent(noWinTab, nil)
	}, 600, 400)
	noWinTester.Frame()
	assertNoReactiveIssues(t, noWinTester)
	if plug.lastReq.WindowID != "panel-tab-42" {
		t.Fatalf("无 Win 弹出窗 WindowID 应回落 panel-tab-42，实际=%q", plug.lastReq.WindowID)
	}
}

func TestPruneDisabledPluginTabsClosesPopoutPanelWindows(t *testing.T) {
	reg := stateplugins.NewRegistry()
	plug := &stubPluginPanel{}
	if err := reg.Register(plug); err != nil {
		t.Fatal(err)
	}
	reg.ConfigureEnabled(func(string, bool) bool { return true })
	if err := reg.ActivateAll(func(string) stateplugins.HostContext { return nil }); err != nil {
		t.Fatal(err)
	}

	popWin := &stubWebViewPopoutWin{}
	popTab := &state.PanelTab{Id: 21, Kind: "test-wv-kind"}
	pw := &state.PanelPopoutWindow{Id: 3, OwnerSessionID: "s1", Tab: popTab, Win: popWin}

	var closedPW *state.PanelPopoutWindow
	var cleaned bool
	var a *state.App
	a = &state.App{
		RT: &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}},
		// 故意让主窗 PanelTabs 为空，验证即使主窗无标签仍能清理停用插件的弹出窗。
		Panels: state.PanelHostState{
			PanelTabs:    nil,
			PanelWindows: []*state.PanelPopoutWindow{pw},
		},
	}
	h := &Host{
		ClosePanelWindow: func(target *state.PanelPopoutWindow, cleanup bool) {
			closedPW = target
			cleaned = cleanup
			target.Closing = true
			if target.Win != nil {
				target.Win.Close()
			}
			a.Panels.PanelWindows = nil
		},
	}

	if err := reg.SetEnabled("plume.test-wv-panel", false, func(string) stateplugins.HostContext { return nil }); err != nil {
		t.Fatal(err)
	}
	newView(a, h).pruneDisabledPluginTabs(true)

	if closedPW != pw || !cleaned || !popWin.closed || len(a.Panels.PanelWindows) != 0 {
		t.Fatalf("停用插件后应关闭并清理其独立弹出窗：closedPW=%v cleaned=%v winClosed=%v remaining=%d",
			closedPW, cleaned, popWin.closed, len(a.Panels.PanelWindows))
	}
}
