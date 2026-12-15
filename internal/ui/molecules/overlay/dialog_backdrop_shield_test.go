// dialog_backdrop_shield_test.go 回归验证 ModalDialog 嵌套在 DialogHost 内、Prewarm 预热、
// 反复开关、无 DragWindow 标题栏、深浅主题动态重算样式下的防穿透稳定性，以及 RoleDialog 零 ActionPress 契约。
package overlay

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/theme"
)

const overlayAccessActionPress uint8 = 1 << 0

func assertRoleNoActionPress(t *testing.T, tt *ui.Tester, role ui.AccessRole, name string) {
	t.Helper()
	found := false
	for _, n := range tt.Access().Nodes {
		if n.Role == role && n.Label == name {
			found = true
			if uint8(n.Actions)&overlayAccessActionPress != 0 {
				t.Fatalf("无障碍节点 (%v, %q) 不应暴露 ActionPress，actions=%b", role, name, n.Actions)
			}
		}
	}
	if !found {
		t.Fatalf("Access 树中未找到无障碍节点 (%v, %q)，all=%+v", role, name, tt.AccessAll())
	}
}

func assertButtonHasActionPress(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	for _, n := range tt.Access().Nodes {
		if n.Role == ui.RoleButton && n.Label == name {
			if uint8(n.Actions)&overlayAccessActionPress == 0 {
				t.Fatalf("对照按钮 %q 应暴露 ActionPress，actions=%b", name, n.Actions)
			}
			return
		}
	}
	t.Fatalf("Access 树中未找到对照按钮 %q，all=%+v", name, tt.AccessAll())
}

func TestModalDialogNestedInDialogHostBackdropShieldAndA11y(t *testing.T) {
	darkSig := ui.NewSignal(false)
	parentOpen := ui.NewSignal(true)
	childOpen := ui.NewSignal(false)
	inputSig := ui.NewSignal("")
	parentBackdropPresses := 0
	childCloses := 0
	suppressParent := false

	tester := ui.NewTester(func() {
		palRes := theme.NewResolver(func() theme.Target {
			return theme.Target{
				Dark:     darkSig.Get(),
				Accent:   s.Hex("#339cff"),
				Contrast: 0.5,
				Reduced:  true,
			}
		})
		theme.Bind(palRes)
		r := theme.Reader()
		ui.Current().Root().Style(s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })))

		// 模拟主设置弹窗（DialogHost，故意不挂 DragWindow 模拟 Windows/Linux 无标题栏拖动标志场景）。
		hostDialog := BindDialogHost(nil, parentOpen.Get, func() bool { return true })
		ui.Show(hostDialog.Mounted.Get, func() {
			hostDialog.Build(DialogHostSpec{
				BackdropKey: "nested-parent-backdrop",
				HostKey:     "nested-parent-host",
				OnBackdropPress: func(down bool) {
					if !down {
						suppressParent = false
						return
					}
					if childOpen.Peek() {
						suppressParent = true
						return
					}
					if !suppressParent {
						parentBackdropPresses++
						parentOpen.Set(false)
					}
				},
			}, func() {
				card := ui.Row().Key("nested-parent-card").Style(
					s.Width(640), s.Height(420), s.BorderWidth(1), s.Overflow(s.Clip),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(s.Radius(cur.RDialog), s.Background(cur.Float), s.BorderColor(cur.LineFloat))
					}),
				).Role(ui.RoleDialog).Label("设置主弹窗")
				hostDialog.BindCard(card)
				// 在 BindCard 之后叠加 s.Dynamic 模拟主题动态样式重算，验证不会覆盖或清除 flagHovers。
				card.Style(s.Dynamic(func() s.Attr {
					return theme.DialogShadowAttr(r.Get().DarkMix)
				}))
				card.Children(func() {
					// 左侧导航栏（底部保留大块空白区）。
					ui.Column().Key("nested-parent-nav").Style(
						s.Width(180), s.Height(s.Fill), s.Padding(16), s.Gap(8),
					).Children(func() {
						ui.Text("模型配置")
					})
					// 右侧工作区：无 DragWindow 标题栏 + 打开二级弹窗按钮。
					ui.Column().Key("nested-parent-right").Style(
						s.Grow(1), s.Height(s.Fill),
					).Children(func() {
						ui.Row().Key("nested-parent-header").Style(
							s.Width(s.Fill), s.Height(46), s.Padding(0, 16), s.Align(s.Center),
						).Children(func() {
							ui.Text("模型设置标题")
						})
						ui.Column().Style(s.Grow(1), s.Padding(20), s.Gap(12)).Children(func() {
							DialogActionButton("open-child-btn", "添加供应商", DialogTonePrimary, false, func() {
								childOpen.Set(true)
							})
						})
					})
				})
			})
		})

		// 嵌套二级弹窗（ModalDialog，模拟「添加模型供应商」表单）。
		ui.Show(childOpen, func() {
			ModalDialog(ModalDialogSpec{
				BackdropKey: "nested-child-backdrop",
				DialogKey:   "nested-child-dialog",
				Label:       func() string { return "添加模型供应商" },
				Width:       420,
				OnClose: func() {
					childCloses++
					childOpen.Set(false)
				},
				Body: func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(20), s.Gap(16)).Children(func() {
						ui.Text("添加模型供应商")
						ui.Text("名称")
						ui.TextInputBase(inputSig).Key("nested-child-input").Label("供应商名称").Style(
							s.Width(s.Fill), s.Height(34),
						)
						ui.Box().Style(s.Width(s.Fill), s.Height(40))
						ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
							ui.Spacer()
							DialogActionButton("nested-child-cancel", "取消", DialogToneSecondary, false, func() {
								childCloses++
								childOpen.Set(false)
							})
						})
					})
				},
			})
		})
	}, 960, 640)
	defer tester.Close()
	tester.Frame()

	// 1. 打开嵌套二级弹窗并验证无障碍树动作契约。
	if err := tester.Click("添加供应商"); err != nil {
		t.Fatalf("点击打开二级弹窗按钮失败：%v", err)
	}
	tester.Frame()
	if !childOpen.Peek() {
		t.Fatal("点击添加供应商后应打开二级弹窗")
	}

	childInfo, okChild := tester.AccessByRole(ui.RoleDialog, "添加模型供应商")
	if !okChild {
		t.Fatalf("找不到二级弹窗 RoleDialog，all=%+v", tester.AccessAll())
	}
	assertRoleNoActionPress(t, tester, ui.RoleDialog, "添加模型供应商")
	assertButtonHasActionPress(t, tester, "取消")

	// 2. 点击二级弹窗内部表单空白与底部 Spacer 空白：均不关闭二级或主弹窗。
	clickChildPoints := []struct {
		name string
		pt   ui.Point
	}{
		{"二级弹窗顶部内衬", ui.Point{X: childInfo.Bounds.X + 12, Y: childInfo.Bounds.Y + 10}},
		{"二级弹窗表单中间留白", ui.Point{X: childInfo.Bounds.X + childInfo.Bounds.W/2, Y: childInfo.Bounds.Y + childInfo.Bounds.H - 72}},
		{"二级弹窗底部 Spacer 空白", ui.Point{X: childInfo.Bounds.X + 40, Y: childInfo.Bounds.Y + childInfo.Bounds.H - 28}},
	}
	for _, tc := range clickChildPoints {
		tester.ClickAt(tc.pt)
		tester.Frame()
		if !childOpen.Peek() || !parentOpen.Peek() || childCloses != 0 || parentBackdropPresses != 0 {
			t.Fatalf("点击%s不应关闭任何弹窗：childOpen=%v parentOpen=%v childCloses=%d parentBackdropPresses=%d",
				tc.name, childOpen.Peek(), parentOpen.Peek(), childCloses, parentBackdropPresses)
		}
	}

	// 3. 深浅主题动态切换（浅→深→浅）后再次点击二级弹窗空白区：护盾持续生效不关闭。
	for _, dark := range []bool{true, false} {
		darkSig.Set(dark)
		tester.SetDark(dark)
		tester.Frame()
		tester.Advance(100 * time.Millisecond)
		tester.Frame()
		tester.ClickAt(ui.Point{X: childInfo.Bounds.X + 40, Y: childInfo.Bounds.Y + childInfo.Bounds.H - 28})
		tester.Frame()
		if !childOpen.Peek() || !parentOpen.Peek() {
			t.Fatalf("切换主题 dark=%v 后点击二级弹窗底部空白不应关闭：childOpen=%v parentOpen=%v",
				dark, childOpen.Peek(), parentOpen.Peek())
		}
	}

	// 4. 点击二级弹窗外部暗幕：仅关闭二级弹窗，绝不穿透关闭底下的主弹窗！
	childOutsidePt := ui.Point{X: 16, Y: 16}
	tester.Press(childOutsidePt, 0)
	tester.Release(childOutsidePt)
	tester.Frame()
	if childOpen.Peek() || childCloses != 1 {
		t.Fatalf("点击二级暗幕应关闭二级弹窗：childOpen=%v childCloses=%d", childOpen.Peek(), childCloses)
	}
	if !parentOpen.Peek() || parentBackdropPresses != 0 {
		t.Fatalf("点击二级暗幕绝不应穿透关闭底层主弹窗：parentOpen=%v parentBackdropPresses=%d",
			parentOpen.Peek(), parentBackdropPresses)
	}

	// 5. 回到主弹窗：验证 RoleDialog 不暴露 ActionPress，且无 DragWindow 标题栏/左导航空白点击不关闭。
	parentInfo, okParent := tester.AccessByRole(ui.RoleDialog, "设置主弹窗")
	if !okParent {
		t.Fatalf("关闭二级弹窗后应恢复主弹窗 RoleDialog 可见，all=%+v", tester.AccessAll())
	}
	assertRoleNoActionPress(t, tester, ui.RoleDialog, "设置主弹窗")

	parentInsidePoints := []struct {
		name string
		pt   ui.Point
	}{
		{"主弹窗无 DragWindow 标题栏空白", ui.Point{X: parentInfo.Bounds.X + 420, Y: parentInfo.Bounds.Y + 22}},
		{"主弹窗左侧导航底部空白", ui.Point{X: parentInfo.Bounds.X + 80, Y: parentInfo.Bounds.Y + parentInfo.Bounds.H - 30}},
		{"主弹窗右下角空白", ui.Point{X: parentInfo.Bounds.X + parentInfo.Bounds.W - 24, Y: parentInfo.Bounds.Y + parentInfo.Bounds.H - 24}},
	}
	for _, tc := range parentInsidePoints {
		tester.ClickAt(tc.pt)
		tester.Frame()
		if !parentOpen.Peek() || parentBackdropPresses != 0 {
			t.Fatalf("点击%s不应关闭主弹窗：parentOpen=%v parentBackdropPresses=%d",
				tc.name, parentOpen.Peek(), parentBackdropPresses)
		}
	}

	// 6. 点击主弹窗外部暗幕：正常关闭。
	tester.Press(ui.Point{X: 16, Y: 16}, 0)
	tester.Release(ui.Point{X: 16, Y: 16})
	tester.Frame()
	if parentOpen.Peek() || parentBackdropPresses != 1 {
		t.Fatalf("点击主弹窗外部暗幕应关闭主弹窗：parentOpen=%v parentBackdropPresses=%d",
			parentOpen.Peek(), parentBackdropPresses)
	}
	assertNoReactiveIssues(t, tester)
}

func TestDialogHostPrewarmReopenAndDynamicStylePreserveShield(t *testing.T) {
	openSig := ui.NewSignal(false)
	prewarmSig := ui.NewSignal(true)
	accentDarkSig := ui.NewSignal(false)
	backdropCloses := 0

	tester := ui.NewTester(func() {
		palRes := theme.NewResolver(func() theme.Target {
			return theme.Target{
				Dark:     accentDarkSig.Get(),
				Accent:   s.Hex("#339cff"),
				Contrast: 0.5,
				Reduced:  true,
			}
		})
		theme.Bind(palRes)
		r := theme.Reader()
		dialog := BindDialogHost(nil, openSig.Get, func() bool { return true })
		renderBody := func(prewarm bool) {
			dialog.Build(DialogHostSpec{
				BackdropKey: "prewarm-backdrop",
				HostKey:     "prewarm-host",
				Prewarm:     prewarm,
				OnBackdropPress: func(down bool) {
					if down && openSig.Peek() {
						backdropCloses++
						openSig.Set(false)
					}
				},
			}, func() {
				card := ui.Column().Key("prewarm-card").Style(
					s.Width(360), s.Height(220), s.Padding(16),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(s.Radius(cur.RDialog), s.Background(cur.Float))
					}),
				).Role(ui.RoleDialog).Label("预热复开弹窗")
				dialog.BindCard(card)
				card.Style(s.Dynamic(func() s.Attr {
					return s.Of(s.BorderWidth(1), s.BorderColor(r.Get().LineFloat))
				}))
				card.Children(func() {
					ui.Text("预热弹窗正文")
				})
			})
		}
		realMounted := func() bool { return openSig.Get() || dialog.Mounted.Get() }
		ui.Show(realMounted, func() { renderBody(false) })
		ui.Show(func() bool { return !realMounted() && prewarmSig.Get() }, func() { renderBody(true) })
	}, 640, 480)
	defer tester.Close()

	// 1. 先跑一帧预热，再卸掉预热分支。
	tester.Frame()
	prewarmSig.Set(false)
	tester.Frame()

	// 2. 连续两轮打开→切主题→点内部空白不关→点暗幕关闭，验证反复开关后护盾不丢失。
	for round := 1; round <= 2; round++ {
		openSig.Set(true)
		tester.Frame()

		info, ok := tester.AccessByRole(ui.RoleDialog, "预热复开弹窗")
		if !ok {
			t.Fatalf("第 %d 轮打开后找不到 RoleDialog", round)
		}
		assertRoleNoActionPress(t, tester, ui.RoleDialog, "预热复开弹窗")

		accentDarkSig.Set(round%2 == 1)
		tester.SetDark(round%2 == 1)
		tester.Frame()

		tester.ClickAt(ui.Point{X: info.Bounds.X + info.Bounds.W - 12, Y: info.Bounds.Y + info.Bounds.H - 12})
		tester.Frame()
		if !openSig.Peek() || backdropCloses != round-1 {
			t.Fatalf("第 %d 轮点击卡片内部空白不应触发关闭：open=%v backdropCloses=%d", round, openSig.Peek(), backdropCloses)
		}

		tester.Press(ui.Point{X: 10, Y: 10}, 0)
		tester.Release(ui.Point{X: 10, Y: 10})
		tester.Frame()
		if openSig.Peek() || backdropCloses != round {
			t.Fatalf("第 %d 轮点击暗幕应正常关闭：open=%v backdropCloses=%d", round, openSig.Peek(), backdropCloses)
		}
	}
	assertNoReactiveIssues(t, tester)
}
