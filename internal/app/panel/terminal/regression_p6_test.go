// regression_p6_test.go 回归测试 Phase P6 终端改造：已开终端响应 DomainSettings 热更新代码字体/字号，主题原地切换且零响应式违规。
package terminal

import (
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/ui/tokens/theme"
)

func TestTerminalP6SettingsHotUpdateFontAndReactiveTheme(t *testing.T) {
	dir := t.TempDir()
	a := &state.App{
		Prefs: state.Preferences{
			CodeFontSize: 13,
		},
	}
	h := &Host{
		NewTerminal: func(opts terminal.Options) (*terminal.Terminal, error) {
			opts.Command = []string{"/bin/sh"}
			opts.Dir = dir
			opts.ShellIntegration = false
			return terminal.New(opts)
		},
	}
	ref := statewf.PanelTabRef{
		ID:    1,
		Kind:  "terminal",
		Owner: statewf.PanelOwnerKey{WindowID: state.MainWindowID},
	}
	StartTab(a, h, ref, dir)
	st := h.tab(1)
	if st == nil || st.Term == nil {
		t.Fatalf("启动测试终端失败：%+v", st)
	}
	defer StopTab(a, h, 1)

	lightPal := theme.Compute(false, theme.AccentBlue, 0.5)
	darkPal := theme.Compute(true, theme.AccentBlue, 0.5)
	var palSig *ui.Signal[theme.Palette]

	tt := ui.NewTesterWith(func() {
		palSig = ui.NewSignal(lightPal)
		theme.Bind(palSig)
		ui.Current().Root().Style(s.Background(theme.ColorOf(palSig, func(cur theme.Palette) s.Color { return cur.Shell })))
		BuildTerminalPane(a, h, ref, 0)
	}, 640, 480, ui.TesterOptions{ReduceMotion: true})
	tt.Frame()

	if st.TermFontSize != 13 {
		t.Fatalf("初始终端字号应为 13，got=%v", st.TermFontSize)
	}

	// 1. 修改代码字号并通知 DomainSettings，已开终端应通过 ui.Watch 原地热更新，无需重建或重启。
	a.Prefs.CodeFontSize = 16
	a.Signals.Notify(kit.DomainSettings)
	tt.Frame()
	if st.TermFontSize != 16 {
		t.Fatalf("DomainSettings 更新后已开终端字号应热更新为 16，got=%v", st.TermFontSize)
	}

	// 2. 切换深色主题，终端底色与 darkMix 同步更新且零响应式违规。
	palSig.Set(darkPal)
	tt.Frame()
	if st.TermThemeBg != darkPal.Shell {
		t.Fatalf("切深色主题后终端底色应同步更新：want=%v got=%v", darkPal.Shell, st.TermThemeBg)
	}

	assertNoReactiveIssues(t, tt)
}
