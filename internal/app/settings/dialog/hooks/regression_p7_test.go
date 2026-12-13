// regression_p7_test.go 验证 P7 Hooks 编辑弹窗 Esc 退焦/关闭以及切换 ModeShell 时不再因 Args 失焦卡死。
package hooks

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	corehooks "plume/internal/core/agent/runtime/hooks"
	"plume/internal/ui/tokens/theme"
)

func assertCleanHooksSignals(t *testing.T, tester *ui.Tester) {
	t.Helper()
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("存在未追踪信号读取 Untracked=%v", u)
	}
	if w := tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在反应体内写信号 OwnedWrites=%v", w)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在无依赖静态 Effect StaticEffects=%v", se)
	}
}

func TestP7HooksEditorModeShellEscapeAndTwoStepEscape(t *testing.T) {
	store := corehooks.NewStore(t.TempDir())
	st := NewState()
	host := Host{Store: store, Reduced: true}
	p := theme.Compute(false, theme.AccentBlue, 0.5)

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		BuildPage(st, host)
		BuildOverlays(st, host)
	}, 900, 860)
	tester.Frame()

	// 1. 打开新建钩子弹窗（切换至 ModeProcess），聚焦 Args 输入框后切换到 ModeShell（Args 被隐藏）。
	st.Editor.OpenCreate(corehooks.EventPreToolUse)
	st.Editor.Mode = corehooks.ModeProcess
	st.Editor.FocusField = "args"
	st.Notify()
	tester.Frame()
	if !st.Editor.Open || st.Editor.Mode != corehooks.ModeProcess {
		t.Fatalf("预期以 ModeProcess 打开编辑弹窗，实际=%+v", st.Editor)
	}

	if err := tester.Click("Shell"); err != nil {
		t.Fatalf("切换至 ModeShell 失败：%v", err)
	}
	tester.Frame()
	if st.Editor.Mode != corehooks.ModeShell {
		t.Fatalf("点击 Shell 后应切到 ModeShell，实际=%q", st.Editor.Mode)
	}
	if st.Editor.FocusField != "dialog" {
		t.Fatalf("切换至 ModeShell 隐藏 Args 后焦点应复位至 dialog，实际=%q", st.Editor.FocusField)
	}

	// 此时按一次 Esc 应直接正常关闭弹窗，不卡死。
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if st.Editor.Open {
		t.Fatal("切换到 ModeShell 后按 Esc 应正常关闭 Hooks 编辑弹窗")
	}

	// 2. 再次打开弹窗并聚焦命令输入框：首次 Esc 退焦至 dialog（弹窗保持打开），二次 Esc 正常关闭。
	st.Editor.OpenCreate(corehooks.EventPreToolUse)
	st.Editor.FocusField = "command"
	st.Notify()
	tester.Frame()

	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if !st.Editor.Open {
		t.Fatal("输入框聚焦时首次 Esc 应先退焦至弹窗锚点，而非直接关闭")
	}
	if st.Editor.FocusField != "dialog" {
		t.Fatalf("首次 Esc 后焦点应退回 dialog，实际=%q", st.Editor.FocusField)
	}

	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if st.Editor.Open {
		t.Fatal("焦点已在 dialog 时第二次 Esc 应正常关闭 Hooks 编辑弹窗")
	}

	assertCleanHooksSignals(t, tester)
}
