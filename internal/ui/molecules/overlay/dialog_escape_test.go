package overlay_test

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/theme"
)

func TestModalDialogOnEscapeBlursThenCloses(t *testing.T) {
	open := ui.NewSignal(true)
	draft := ui.NewSignal("")
	focusSig := ui.NewSignal("input")
	reducedSig := ui.NewSignal(true)
	closed := 0

	tt := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{Accent: theme.AccentBlue, Contrast: 0.5, Reduced: reducedSig.Get()}
		})
		theme.Bind(res)

		ui.Show(open, func() {
			overlay.ModalDialog(overlay.ModalDialogSpec{
				DialogKey: "esc-test-dialog",
				Label:     func() string { return "Escape Test" },
				Width:     360,
				OnEscape: func() bool {
					if focusSig.Peek() == "input" {
						focusSig.Set("dialog")
						return true
					}
					return false
				},
				OnClose: func() {
					closed++
					open.Set(false)
				},
				Body: func() {
					ui.Box().Key("esc-test-anchor").Style(s.Height(24)).FocusBind(focusSig, "dialog")
					ui.TextInput(draft).Label("field").FocusBind(focusSig, "input")
				},
			})
		})
	}, 600, 400)
	defer tt.Close()

	// 第一次按 Esc：由 OnEscape 消费并退焦，不关闭弹窗。
	tt.Key(0, ui.KeyEscape)
	if closed != 0 || !open.Peek() {
		t.Fatalf("first Escape should blur input without closing dialog: closed=%d open=%v", closed, open.Peek())
	}
	if focusSig.Peek() != "dialog" {
		t.Fatalf("expected focusSig='dialog' after first Escape, got %q", focusSig.Peek())
	}

	// 第二次按 Esc：OnEscape 返回 false，正常关闭弹窗。
	tt.Key(0, ui.KeyEscape)
	if closed != 1 || open.Peek() {
		t.Fatalf("second Escape should close dialog: closed=%d open=%v", closed, open.Peek())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("unexpected owned writes: %v", ow)
	}
}

func TestModalDialogRestoresFocusAndIgnoresTopToastClick(t *testing.T) {
	open := ui.NewSignal(false)
	reducedSig := ui.NewSignal(true)
	toastClicks := 0
	dialogCloses := 0
	var toastCtx *ui.Context

	tt := ui.NewTester(func() {
		toastCtx = ui.Current()
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{Accent: theme.AccentBlue, Contrast: 0.5, Reduced: reducedSig.Get()}
		})
		theme.Bind(res)

		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(20)).Children(func() {
			ui.Button("打开弹窗").OnClick(func() { open.Set(true) })
		})

		ui.Show(open, func() {
			overlay.ModalDialog(overlay.ModalDialogSpec{
				DialogKey: "toast-guard-dialog",
				Label:     func() string { return "Toast Guard Dialog" },
				Width:     320,
				OnClose: func() {
					dialogCloses++
					open.Set(false)
				},
				Body: func() {
					ui.Column().Style(s.Padding(16), s.Gap(8)).Children(func() {
						ui.Text("弹窗正文")
						ui.Button("确认").OnClick(func() { open.Set(false) })
					})
				},
			})
		})

		ui.ToastViewportBase(func(v ui.Element) {
			v.Style(s.Position(s.Absolute), s.Top(8), s.Right(8))
		}, func(tp ui.ToastParts) {
			tp.ActionButton().Label("处理通知").Style(s.Padding(6, 10)).Children(func() {
				ui.Text("处理通知")
			})
		})
	}, 640, 420)
	defer tt.Close()

	// 1. 聚焦触发按钮并打开弹窗。
	if err := tt.Click("打开弹窗"); err != nil {
		t.Fatalf("click trigger failed: %v", err)
	}
	tt.Frame()
	if !open.Peek() {
		t.Fatal("dialog should be open")
	}

	// 2. 弹出位于 layerTop 的 Toast 并点击其按钮：必须触发 Toast 动作且不得误关下层弹窗。
	toastCtx.ToastAction("后台提醒", "处理通知", func() { toastClicks++ })
	tt.Frame()
	if err := tt.Click("处理通知"); err != nil {
		t.Fatalf("click toast action failed: %v", err)
	}
	tt.Frame()
	if toastClicks != 1 {
		t.Fatalf("expected toast action click=1, got %d", toastClicks)
	}
	if !open.Peek() || dialogCloses != 0 {
		t.Fatalf("clicking top toast must not close ModalDialog: open=%v closes=%d", open.Peek(), dialogCloses)
	}

	// 3. 按 Escape 关闭弹窗后，DialogBase 应自动将焦点归还至触发按钮。
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if open.Peek() || dialogCloses != 1 {
		t.Fatalf("Escape should close dialog: open=%v closes=%d", open.Peek(), dialogCloses)
	}
	if btn, ok := tt.AccessByRole(ui.RoleButton, "打开弹窗"); !ok || !btn.Focused {
		t.Fatalf("closing ModalDialog should restore focus to opener button: ok=%v node=%+v", ok, btn)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("unexpected owned writes: %v", ow)
	}
}
