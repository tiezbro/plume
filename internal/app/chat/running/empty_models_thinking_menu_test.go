// empty_models_thinking_menu_test.go 验证空模型列表渲染思考菜单时自动关闭防止越界。
package running_test

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	chatrun "plume/internal/app/chat/running"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/ui/tokens/theme"
)

func assertCleanReactiveExt(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("Untracked signal reads: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("OwnedWrites detected: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("StaticEffects detected: %v", got)
	}
}

func TestEmptyModelsThinkingMenuNoPanic(t *testing.T) {
	a := &state.App{}
	ps := a.ActivePaneScope()
	ps.ThinkingOpen = true
	if m := a.CurrentComposerModel(0); m.Id != "" {
		t.Fatalf("空模型列表应返回零值 ComposerModel，实际 %+v", m)
	}
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	tt := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				chatrun.BuildThinkingMenu(a, &chatrun.Host{})
			})
		})
	}, 600, 400)
	tt.Frame()
	if ps.ThinkingOpen {
		t.Fatal("空模型列表渲染思考菜单时应自动关闭 ThinkingMenuOpen 防止越界")
	}
	assertCleanReactiveExt(t, tt)
}
