// retry_window_routing_regression_test.go 通过真实浮层根验证主副窗的重试路由、目标更新和 Escape 消费。
package overlays

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func TestRetryConfirmationRoutesAndConsumesEscapeInOwningWindow(t *testing.T) {
	a := &state.App{Prefs: state.DefaultPreferences()}
	a.Prefs.ReduceMotion = "on"
	var retried string
	h := &Host{SessionActionsHost: SessionActionsHost{RetryLastTurn: func(sid string) { retried = sid }}}
	cp := state.NewChatPane("popout:session", state.ModeFull)
	popWin := a.EnsureWindow(cp.ID, true)
	popScope := popWin.EnsurePane(cp)
	var mainContext *ui.Context
	main := ui.NewTesterWith(func() {
		mainContext = ui.Current()
		theme.With(theme.Compute(false, theme.AccentBlue, 0.5), func() { BuildGlobalOverlays(a, h, 0) })
	}, 800, 600, ui.TesterOptions{ReduceMotion: true})
	t.Cleanup(main.Close)
	popout := ui.NewTesterWith(func() {
		popWin.BindContext(ui.Current())
		theme.With(theme.Compute(false, theme.AccentBlue, 0.5), func() {
			BuildSessionWindowOverlays(a, h, popWin, popScope)
		})
	}, 800, 600, ui.TesterOptions{ReduceMotion: true})
	t.Cleanup(popout.Close)
	main.SetLocale("zh-Hans")
	popout.SetLocale("zh-Hans")
	title := locales.In("zh-Hans").RetryConfirmTitle()
	mainContext.Post(func() { a.RequestRetryConfirmation(cp.ID, "popout-session") })
	main.Frame()
	popout.Frame()
	if main.HasText(title) || !popout.HasText(title) {
		t.Fatal("独立窗请求应只在目标独立窗展示")
	}
	main.Key(0, ui.KeyEscape)
	if popWin.Confirms.Retry == nil {
		t.Fatal("主窗 Escape 不应消费独立窗请求")
	}
	popout.Key(0, ui.KeyEscape)
	main.Frame()
	popout.Advance(time.Second)
	if popWin.Confirms.Retry != nil || main.HasText(title) || popout.HasText(title) {
		t.Fatal("目标独立窗 Escape 应关闭请求及其视图")
	}
	mainContext.Post(func() { a.RequestRetryConfirmation("primary", "first-main-session") })
	main.Frame()
	popout.Frame()
	if !main.HasText(title) || popout.HasText(title) {
		t.Fatal("主窗请求应只在主窗展示")
	}
	mainContext.Post(func() { a.RequestRetryConfirmation("secondary", "final-main-session") })
	main.Frame()
	if err := main.Click(locales.In("zh-Hans").RetryConfirmButton()); err != nil {
		t.Fatal(err)
	}
	main.Frame()
	if retried != "final-main-session" || a.MainWindow().Confirms.Retry != nil {
		t.Fatalf("同窗更新目标后应确认最新请求并关闭，retried=%q request=%+v", retried, a.MainWindow().Confirms.Retry)
	}
	for _, tester := range []*ui.Tester{main, popout} {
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
}

func TestRetryBackdropBlocksInputUntilEscape(t *testing.T) {
	a := &state.App{Prefs: state.DefaultPreferences()}
	a.Prefs.ReduceMotion = "on"
	var c *ui.Context
	clicks := 0
	tester := ui.NewTesterWith(func() {
		c = ui.Current()
		c.Root().Style(s.Background(s.RGB(255, 255, 255)))
		theme.With(theme.Compute(false, theme.AccentBlue, 0.5), func() {
			ui.Button("Underlying action").Style(
				s.Position(s.Absolute), s.Left(330), s.Top(280), s.Width(140), s.Height(32),
			).OnClick(func() { clicks++ })
			BuildGlobalOverlays(a, &Host{}, 0)
		})
	}, 800, 600, ui.TesterOptions{ReduceMotion: true})
	t.Cleanup(tester.Close)
	tester.SetLocale("zh-Hans")
	c.Post(func() { a.RequestRetryConfirmation("primary", "session") })
	tester.Frame()
	frame := tester.Image()
	corner := frame.RGBAAt(780, 580)
	if corner.R >= 250 || corner.G >= 250 || corner.B >= 250 || corner.A == 0 {
		t.Fatal("重试确认应绘制真实暗幕")
	}
	for _, node := range tester.AccessAll() {
		if node.Name == "Underlying action" {
			t.Fatal("打开确认框时底层动作应退出无障碍与键盘导航")
		}
	}
	tester.ClickAt(ui.Point{X: 400, Y: 295})
	if clicks != 0 {
		t.Fatal("暗幕打开期间底层动作应被模态层阻挡")
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if err := tester.Click("Underlying action"); err != nil {
		t.Fatal(err)
	}
	if clicks != 1 {
		t.Fatal("Escape 关闭重试后应恢复底层输入")
	}
	assertReactiveClean(t, tester)
}
