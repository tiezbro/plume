// chat_toolcard_popout_test.go 验证 R2-L4-02：
// 对话流工具卡片 ToolCardReq 准确透传 Popout、WindowID 与目标窗口 NewWebView 工厂，防止独立会话窗 WebView 黑屏。
package transcript

import (
	"context"
	"testing"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

type stubSessionPopoutWVWin struct {
	newWVCalls int
}

func (w *stubSessionPopoutWVWin) Focus()              {}
func (w *stubSessionPopoutWVWin) IsFocused() bool     { return true }
func (w *stubSessionPopoutWVWin) Close()              {}
func (w *stubSessionPopoutWVWin) SetAlwaysOnTop(bool) {}
func (w *stubSessionPopoutWVWin) Update(fn func()) {
	if fn != nil {
		fn()
	}
}
func (w *stubSessionPopoutWVWin) Bounds() mygo.Rectangle                { return mygo.Rectangle{} }
func (w *stubSessionPopoutWVWin) OnClose(func(*mygo.CloseEvent)) func() { return func() {} }
func (w *stubSessionPopoutWVWin) OnClosed(func()) func()                { return func() {} }
func (w *stubSessionPopoutWVWin) NewWebView(mygo.WebViewOptions) (*mygo.WebView, error) {
	w.newWVCalls++
	return nil, nil
}

type stubToolCardPlugin struct {
	reqs []stateplugins.ToolCardReq
}

func (p *stubToolCardPlugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{ID: "plume.test-toolcard-popout", Version: "1.0.0", DefaultEnabled: true, CanDisable: true}
}
func (p *stubToolCardPlugin) Activate(stateplugins.HostContext) error { return nil }
func (p *stubToolCardPlugin) Deactivate(context.Context) error        { return nil }
func (p *stubToolCardPlugin) MatchToolCard(req stateplugins.ToolCardReq) bool {
	return req.ToolName == "web_preview"
}
func (p *stubToolCardPlugin) BuildToolCard(_ locales.Messages, req stateplugins.ToolCardReq) {
	p.reqs = append(p.reqs, req)
	ui.Box().Key("stub-card-"+req.CallID).Style(s.Height(24), s.Width(s.Fill))
}
func (p *stubToolCardPlugin) MatchDeliveryRow(stateplugins.DeliveryRowReq) bool { return false }
func (p *stubToolCardPlugin) BuildDeliveryRow(locales.Messages, stateplugins.DeliveryRowReq) {
}

func TestToolCardReqForwardsPopoutWindowIDAndNewWebView(t *testing.T) {
	reg := stateplugins.NewRegistry()
	plug := &stubToolCardPlugin{}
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
		CurrentID: "sess-1",
		Host: state.HostBridgeState{
			NewWebView: func(mygo.WebViewOptions) (*mygo.WebView, error) {
				mainWVCalls++
				return nil, nil
			},
		},
	}

	pal := kit.PlumePalette(false, s.RGB(51, 156, 255), 0.5)
	sv := &state.SessionView{Id: "sess-1"}
	cp := pane.NewChatPane("primary", pane.ModeFull)
	cp.SessionID = "sess-1"
	members := []state.ToolGroupMember{{
		Call: &state.ToolCallEntry{Id: "call-1", Name: "web_preview", Done: true},
	}}

	// 1. 主窗渲染：Popout=false, WindowID="main", NewWebView 转发主窗工厂。
	a.MainWindow().RenderPane = nil
	ttMain := ui.NewTester(func() {
		theme.With(pal, func() {
			newView(a, nil).buildToolGroupOrPluginCardsFor(sv, cp, "g1", members, false, 480)
		})
	}, 600, 300)
	ttMain.Frame()
	assertCleanReactive(t, ttMain)

	if len(plug.reqs) == 0 {
		t.Fatal("主窗应派发 BuildToolCard")
	}
	mainReq := plug.reqs[len(plug.reqs)-1]
	if mainReq.Popout || mainReq.WindowID != "main" || mainReq.NewWebView == nil {
		t.Fatalf("主窗 ToolCardReq 字段异常：popout=%v windowID=%q hasWV=%v", mainReq.Popout, mainReq.WindowID, mainReq.NewWebView != nil)
	}
	_ = mainReq.NewWebView(mygo.WebViewOptions{})
	if mainWVCalls != 1 {
		t.Fatalf("主窗 ToolCardReq.NewWebView 应调用主窗工厂，calls=%d", mainWVCalls)
	}

	// 2. 独立会话窗渲染：Popout=true, WindowID="session-<sid>", NewWebView 转发独立窗工厂且不串用主窗。
	popWin := &stubSessionPopoutWVWin{}
	popSW := &state.SessionPopoutWindow{SessionID: "sess-pop-9", Win: popWin}
	popPane := popSW.EnsurePane()
	a.Panels.SessionWindows = map[string]*state.SessionPopoutWindow{"sess-pop-9": popSW}
	a.MainWindow().RenderPane = popPane
	plug.reqs = nil
	ttPop := ui.NewTester(func() {
		theme.With(pal, func() {
			newView(a, nil).buildToolGroupOrPluginCardsFor(sv, cp, "g2", members, false, 480)
		})
	}, 600, 300)
	ttPop.Frame()
	assertCleanReactive(t, ttPop)

	if len(plug.reqs) == 0 {
		t.Fatal("独立会话窗应派发 BuildToolCard")
	}
	popReq := plug.reqs[len(plug.reqs)-1]
	if !popReq.Popout || popReq.WindowID != "session-sess-pop-9" || popReq.NewWebView == nil {
		t.Fatalf("独立会话窗 ToolCardReq 字段异常：popout=%v windowID=%q hasWV=%v", popReq.Popout, popReq.WindowID, popReq.NewWebView != nil)
	}
	_ = popReq.NewWebView(mygo.WebViewOptions{})
	if popWin.newWVCalls != 1 || mainWVCalls != 1 {
		t.Fatalf("独立会话窗 ToolCardReq.NewWebView 应调用独立窗工厂：pop=%d main=%d", popWin.newWVCalls, mainWVCalls)
	}
}
