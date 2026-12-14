// dialog_host_test.go 验证生产常驻模态宿主的窗口隔离、挂载和计时器清理。
package overlay

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestDialogHostIsolatesWindowsAndCancelsTimers(t *testing.T) {
	mainOpen := ui.NewSignal(false)
	popoutOpen := ui.NewSignal(false)
	mainPresent := ui.NewSignal(true)
	popoutPresent := ui.NewSignal(true)
	var mainHost, popoutHost *DialogHost
	build := func(open, present *ui.Signal[bool], ref **DialogHost) func() {
		return func() {
			ui.Show(present.Get, func() {
				dialog := BindDialogHost(nil, open.Get, func() bool { return false })
				*ref = dialog
				ui.Show(dialog.Mounted.Get, func() {
					dialog.Build(DialogHostSpec{BackdropKey: "backdrop", HostKey: "host"}, func() {
						card := ui.Box().Key("card").Style(s.Width(100), s.Height(80), s.Background(s.RGB(240, 240, 240)))
						dialog.BindCard(card)
					})
				})
			})
		}
	}
	main := ui.NewTester(build(mainOpen, mainPresent, &mainHost), 300, 200)
	defer main.Close()
	popout := ui.NewTester(build(popoutOpen, popoutPresent, &popoutHost), 300, 200)
	defer popout.Close()
	mainOpen.Set(true)
	main.Frame()
	popout.Frame()
	if !mainHost.Mounted.Peek() || popoutHost.Mounted.Peek() || mainHost.Track == popoutHost.Track {
		t.Fatal("各窗口应使用独立动效轨迹和挂载状态")
	}
	if main.Timers() == 0 || popout.Timers() != 0 {
		t.Fatalf("仅打开窗口注册动效定时器，main=%d popout=%d", main.Timers(), popout.Timers())
	}
	popoutOpen.Set(true)
	popout.Frame()
	mainPresent.Set(false)
	main.Frame()
	if main.Timers() != 0 || !popoutHost.Mounted.Peek() {
		t.Fatalf("关闭一个宿主应清理自身定时器，main=%d popoutMounted=%v", main.Timers(), popoutHost.Mounted.Peek())
	}
	popout.Advance(260 * time.Millisecond)
	popoutOpen.Set(false)
	popout.Advance(220 * time.Millisecond)
	if popoutHost.Mounted.Peek() || popout.Timers() != 0 || popout.FrameRequested() {
		t.Fatalf("退场结束应卸载并停钟，mounted=%v timers=%d frame=%v", popoutHost.Mounted.Peek(), popout.Timers(), popout.FrameRequested())
	}
	for _, tester := range []*ui.Tester{main, popout} {
		if len(tester.Untracked()) != 0 || len(tester.StaticEffects()) != 0 || len(tester.OwnedWrites()) != 0 {
			t.Fatalf("模态宿主信号异常，untracked=%v static=%v writes=%v", tester.Untracked(), tester.StaticEffects(), tester.OwnedWrites())
		}
	}
}

func TestDialogHostClickInsideCardDoesNotTriggerBackdropPress(t *testing.T) {
	open := ui.NewSignal(true)
	backdropPresses := 0
	buttonClicks := 0

	tester := ui.NewTester(func() {
		dialog := BindDialogHost(nil, open.Get, func() bool { return true })
		ui.Show(dialog.Mounted.Get, func() {
			dialog.Build(DialogHostSpec{
				BackdropKey: "dh-shield-backdrop",
				HostKey:     "dh-shield-host",
				OnBackdropPress: func(down bool) {
					if down {
						backdropPresses++
						open.Set(false)
					}
				},
			}, func() {
				card := ui.Column().Key("dh-shield-card").Style(
					s.Width(320), s.Height(200), s.Background(s.RGB(250, 250, 250)), s.Padding(20), s.Gap(12),
				).Role(ui.RoleDialog).Label("常驻宿主弹窗")
				dialog.BindCard(card)
				card.Children(func() {
					ui.Text("卡片说明区域")
					ui.ButtonBase().Key("dh-shield-btn").Style(s.Width(80), s.Height(30)).Label("内部按钮").OnClick(func() {
						buttonClicks++
					})
				})
			})
		})
	}, 640, 480)
	defer tester.Close()
	tester.Frame()

	cardInfo, ok := tester.AccessByRole(ui.RoleDialog, "常驻宿主弹窗")
	if !ok {
		t.Fatal("找不到常驻宿主对话框无障碍节点")
	}
	textRect, ok := tester.Find("卡片说明区域")
	if !ok {
		t.Fatalf("找不到卡片说明区域，texts=%v", tester.Texts())
	}

	// 点击卡片内静态文字与右下角空白区：不得穿透触发暗幕关闭。
	tester.ClickAt(ui.Point{X: textRect.X + textRect.W/2, Y: textRect.Y + textRect.H/2})
	tester.Frame()
	if !open.Peek() || backdropPresses != 0 {
		t.Fatalf("点击 DialogHost 卡片文字不应关闭弹窗：open=%v backdropPresses=%d", open.Peek(), backdropPresses)
	}
	tester.ClickAt(ui.Point{X: cardInfo.Bounds.X + cardInfo.Bounds.W - 10, Y: cardInfo.Bounds.Y + cardInfo.Bounds.H - 10})
	tester.Frame()
	if !open.Peek() || backdropPresses != 0 {
		t.Fatalf("点击 DialogHost 卡片空白区不应关闭弹窗：open=%v backdropPresses=%d", open.Peek(), backdropPresses)
	}

	// 内部按钮正常响应。
	if err := tester.Click("内部按钮"); err != nil {
		t.Fatalf("点击 DialogHost 内部按钮失败：%v", err)
	}
	tester.Frame()
	if buttonClicks != 1 || !open.Peek() || backdropPresses != 0 {
		t.Fatalf("点击 DialogHost 内部按钮状态异常：buttonClicks=%d open=%v backdropPresses=%d", buttonClicks, open.Peek(), backdropPresses)
	}

	// 点击暗幕外部应正常关闭。
	tester.Press(ui.Point{X: 12, Y: 12}, 0)
	tester.Release(ui.Point{X: 12, Y: 12})
	tester.Frame()
	if open.Peek() || backdropPresses != 1 {
		t.Fatalf("点击 DialogHost 暗幕外部应关闭弹窗：open=%v backdropPresses=%d", open.Peek(), backdropPresses)
	}
	assertNoReactiveIssues(t, tester)
}
