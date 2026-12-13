// retry_target_regression_test.go 通过实际壳层动作验证重试确认固定发起时的目标会话。
package shell

import (
	"testing"

	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/app/shell/pluginui"
	"plume/internal/infra/locales"
)

func TestRetryConfirmationKeepsRequestedSessionAfterNavigation(t *testing.T) {
	a, tester, probes := newFineGrainedOverlayProbeTester(t)
	tester.SetLocale("zh-Hans")
	var retried string
	a.desktop.overlays.RetryLastTurn = func(sid string) { retried = sid }
	probes.ctx.Post(func() { a.chat.cards.RetryTurnFromTodo(a.ActivePane().ID, a.ActiveSessionID()) })
	tester.Frame()
	if !tester.HasText(locales.In("zh-Hans").RetryConfirmTitle()) {
		t.Fatal("壳层重试动作应挂载确认框")
	}
	a.CurrentID = "s-2"
	a.ActivePane().SessionID = "s-2"
	if err := tester.Click(locales.In("zh-Hans").RetryConfirmButton()); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if retried != "s-1" {
		t.Fatalf("导航后确认应重试发起时的 s-1，实际=%q", retried)
	}
	assertReactiveCleanForOverlays(t, tester, "导航后确认重试")
}

func TestRetryConfirmationPluginOcclusionFollowsMainWindow(t *testing.T) {
	h := newHarness(t)
	h.app.pluginUIMgr = pluginui.NewManager(pluginui.ManagerConfig{SessionIDFn: h.app.RT.CurrentSessionID})
	t.Cleanup(h.app.pluginUIMgr.Close)
	h.app.RequestRetryConfirmation("popout:session", "popout-session")
	h.settle()
	if h.app.pluginUIMgr.IsOccludedFor(uischema.SlotPanel) || h.app.pluginUIMgr.IsOccludedFor(uischema.SlotSettings) {
		t.Fatal("独立窗重试不应遮挡主窗的原生插件 WebView")
	}
	h.app.RequestRetryConfirmation("primary", "main-session")
	h.settle()
	if !h.app.pluginUIMgr.IsOccludedFor(uischema.SlotPanel) || !h.app.pluginUIMgr.IsOccludedFor(uischema.SlotSettings) {
		t.Fatal("主窗重试应遮挡主窗插件面板与设置槽位")
	}
	h.app.CloseRetryConfirmation(h.app.MainWindow())
	h.settle()
	if h.app.pluginUIMgr.IsOccludedFor(uischema.SlotPanel) || h.app.pluginUIMgr.IsOccludedFor(uischema.SlotSettings) {
		t.Fatal("主窗重试关闭后应恢复插件 WebView 可见")
	}
	assertReactiveCleanForOverlays(t, h.tester, "重试插件遮挡")
}
