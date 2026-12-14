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

func TestPluginPanelBodyReqForwardsNewWebViewAndOwnerSessionID(t *testing.T) {
	var lastReq stateplugins.PanelBodyReq
	h := &Host{
		PluginSlotsHost: PluginSlotsHost{
			PluginPanelSpecs: func(locales.Messages) []stateplugins.PluginPanelSpec {
				return []stateplugins.PluginPanelSpec{{Kind: "test-wv-kind", Title: "WV Panel"}}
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
		newView(a, h).buildPluginPanelTabContent(mainTab, nil)
	}, 600, 400)
	tester.Frame()
	assertNoReactiveIssues(t, tester)

	if lastReq.Popout || lastReq.OwnerSessionID != "sess-main" || lastReq.WindowID != "main" || lastReq.NewWebView == nil {
		t.Fatalf("主窗 PanelBodyReq 字段异常：%+v", lastReq)
	}
	_ = lastReq.NewWebView(mygo.WebViewOptions{})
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
		newView(a, h).buildPluginPanelTabContent(popTab, nil)
	}, 600, 400)
	popTester.Frame()
	assertNoReactiveIssues(t, popTester)

	wantPopWinID := fmt.Sprintf("panel-%p", popWin)
	if !lastReq.Popout || lastReq.OwnerSessionID != "sess-owner" || lastReq.WindowID != wantPopWinID || lastReq.NewWebView == nil {
		t.Fatalf("弹出窗 PanelBodyReq 字段异常：got=%+v wantWindowID=%q", lastReq, wantPopWinID)
	}
	_ = lastReq.NewWebView(mygo.WebViewOptions{})
	if popWin.newWVCalls != 1 || mainWVCalls != 1 {
		t.Fatalf("弹出窗 PanelBodyReq.NewWebView 应调用弹出窗自身工厂：pop=%d main=%d", popWin.newWVCalls, mainWVCalls)
	}

	// 3. 无 Win 句柄的弹出窗：WindowID 回落为稳定的 panel-tab-<tabID>。
	noWinTab := &state.PanelTab{Id: 42, Kind: "test-wv-kind"}
	pwNoWin := &state.PanelPopoutWindow{Id: 10, OwnerSessionID: "sess-owner", Tab: noWinTab, Win: nil}
	a.Panels.PanelWindows = []*state.PanelPopoutWindow{pwNoWin}
	noWinTester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(pal))
		newView(a, h).buildPluginPanelTabContent(noWinTab, nil)
	}, 600, 400)
	noWinTester.Frame()
	assertNoReactiveIssues(t, noWinTester)
	if lastReq.WindowID != "panel-tab-42" {
		t.Fatalf("无 Win 弹出窗 WindowID 应回落 panel-tab-42，实际=%q", lastReq.WindowID)
	}
}

func TestPruneDisabledPluginTabsClosesPopoutPanelWindows(t *testing.T) {
	enabled := true
	popWin := &stubWebViewPopoutWin{}
	popTab := &state.PanelTab{Id: 21, Kind: "test-wv-kind"}
	pw := &state.PanelPopoutWindow{Id: 3, OwnerSessionID: "s1", Tab: popTab, Win: popWin}

	var closedPW *state.PanelPopoutWindow
	var cleaned bool
	var a *state.App
	a = &state.App{
		RT: &state.Runtime{},
		// 故意让主窗 PanelTabs 为空，验证即使主窗无标签仍能清理停用插件的弹出窗。
		Panels: state.PanelHostState{
			PanelTabs:    nil,
			PanelWindows: []*state.PanelPopoutWindow{pw},
		},
	}
	h := &Host{
		PluginSlotsHost: PluginSlotsHost{
			HasPluginPanelKind: func(kind string) bool {
				return enabled && kind == "test-wv-kind"
			},
		},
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

	enabled = false
	newView(a, h).pruneDisabledPluginTabs(true)

	if closedPW != pw || !cleaned || !popWin.closed || len(a.Panels.PanelWindows) != 0 {
		t.Fatalf("停用插件后应关闭并清理其独立弹出窗：closedPW=%v cleaned=%v winClosed=%v remaining=%d",
			closedPW, cleaned, popWin.closed, len(a.Panels.PanelWindows))
	}
}
