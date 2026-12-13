// overlay_bridge_lifecycle_regression_test.go 验证常驻浮层根拥有桥接订阅并随挂载生命周期释放。
package overlays

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/ui/tokens/theme"
)

func TestGlobalOverlayBridgeRunsOncePerBatchAndCleansUp(t *testing.T) {
	a := &state.App{Prefs: state.DefaultPreferences()}
	a.Prefs.ReduceMotion = "on"
	mounted := ui.NewSignal(true)
	var c *ui.Context
	tester := ui.NewTester(func() {
		c = ui.Current()
		theme.With(theme.Compute(false, theme.AccentBlue, 0.5), func() {
			ui.Show(mounted.Get, func() {
				BuildGlobalOverlaysLive(a, &Host{}, nil)
				a.MainWindow().WatchOverlaysDomainBridge()
			})
		})
	}, 800, 600)
	t.Cleanup(tester.Close)
	tester.Frame()
	before := tester.Stats().Bindings
	c.Post(func() { a.Signals.Notify(kit.DomainPanel, kit.DomainPanel) })
	tester.Frame()
	if got := tester.Stats().Bindings - before; got != 1 {
		t.Fatalf("常驻浮层根、Cmd+K 和嵌套消费者同批应只同步一次，响应式执行=%d", got)
	}
	mounted.Set(false)
	tester.Frame()
	before = tester.Stats().Bindings
	c.Post(func() { a.Signals.Notify(kit.DomainPanel) })
	tester.Frame()
	if got := tester.Stats().Bindings - before; got != 0 {
		t.Fatalf("卸载后应无浮层桥订阅，响应式执行=%d", got)
	}
	mounted.Set(true)
	tester.Frame()
	before = tester.Stats().Bindings
	c.Post(func() { a.Signals.Notify(kit.DomainPanel) })
	tester.Frame()
	if got := tester.Stats().Bindings - before; got != 1 {
		t.Fatalf("重新挂载后应恢复唯一浮层桥，响应式执行=%d", got)
	}
	if got := tester.Untracked(); len(got) != 0 {
		t.Fatalf("存在未跟踪信号读取：%v", got)
	}
	if got := tester.OwnedWrites(); len(got) != 0 {
		t.Fatalf("存在构建期信号写入：%v", got)
	}
	if got := tester.StaticEffects(); len(got) != 0 {
		t.Fatalf("存在无依赖响应式副作用：%v", got)
	}
}

func TestOverlayBridgeWindowsKeepIndependentLifetimes(t *testing.T) {
	a := &state.App{Prefs: state.DefaultPreferences()}
	a.Prefs.ReduceMotion = "on"
	var mainContext *ui.Context
	main := ui.NewTester(func() {
		mainContext = ui.Current()
		theme.With(theme.Compute(false, theme.AccentBlue, 0.5), func() {
			BuildGlobalOverlays(a, &Host{}, 0)
		})
	}, 800, 600)
	t.Cleanup(main.Close)
	popWin := a.EnsureWindow("popout:session", true)
	popPane := state.NewChatPane("popout:session", state.ModeFull)
	popScope := popWin.EnsurePane(popPane)
	popout := ui.NewTester(func() {
		popWin.BindContext(ui.Current())
		theme.With(theme.Compute(false, theme.AccentBlue, 0.5), func() {
			BuildSessionWindowOverlays(a, &Host{}, popWin, popScope)
		})
	}, 800, 600)
	t.Cleanup(popout.Close)
	main.Frame()
	popout.Frame()
	before := main.Stats().Bindings
	mainContext.Post(func() { a.Signals.Notify(kit.DomainPanel) })
	main.Frame()
	popout.Frame()
	if got := main.Stats().Bindings - before; got != 2 {
		t.Fatalf("主副窗同批应各自同步一次，响应式执行=%d", got)
	}
	popout.Close()
	before = main.Stats().Bindings
	mainContext.Post(func() { a.Signals.Notify(kit.DomainPanel) })
	main.Frame()
	if got := main.Stats().Bindings - before; got != 1 {
		t.Fatalf("副窗关闭后主窗桥应继续独立同步，响应式执行=%d", got)
	}
	main.Close()
	before = main.Stats().Bindings
	a.Signals.Notify(kit.DomainPanel)
	if got := main.Stats().Bindings - before; got != 0 {
		t.Fatalf("两窗关闭后应无桥接执行，响应式执行=%d", got)
	}
	assertReactiveClean(t, main)
	assertReactiveClean(t, popout)
}

func TestStandaloneCmdKBridgeReleasesWithComponent(t *testing.T) {
	a := &state.App{Prefs: state.DefaultPreferences()}
	a.Prefs.ReduceMotion = "on"
	mounted := ui.NewSignal(true)
	var c *ui.Context
	tester := ui.NewTester(func() {
		c = ui.Current()
		theme.With(theme.Compute(false, theme.AccentBlue, 0.5), func() {
			ui.Show(mounted.Get, func() { newView(a, nil).buildCmdKOverlay(a.MainWindow()) })
		})
	}, 800, 600)
	t.Cleanup(tester.Close)
	tester.Frame()
	before := tester.Stats().Bindings
	c.Post(func() { a.Signals.Notify(kit.DomainPanel) })
	tester.Frame()
	if got := tester.Stats().Bindings - before; got != 1 {
		t.Fatalf("独立 Cmd+K 应保留自身桥接，响应式执行=%d", got)
	}
	mounted.Set(false)
	tester.Frame()
	before = tester.Stats().Bindings
	c.Post(func() { a.Signals.Notify(kit.DomainPanel) })
	tester.Frame()
	if got := tester.Stats().Bindings - before; got != 0 {
		t.Fatalf("独立 Cmd+K 卸载后应释放桥接，响应式执行=%d", got)
	}
	assertReactiveClean(t, tester)
}
