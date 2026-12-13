package primitive

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"plume/internal/ui/tokens/theme"
)

func TestPointerCursorPreferenceUpdatesMountedControlsAndPreservesSpecialCursors(t *testing.T) {
	enabled := ui.NewSignal(false)
	makeView := func() {
		theme.BindPointerCursor(enabled)
		ui.Column().Children(func() {
			ClickableBox(ClickableBoxSpec{Label: func() string { return "按钮" }, Tone: ToneGhost, Width: 120, Height: 35})
			ClickableBox(ClickableBoxSpec{Label: func() string { return "禁用按钮" }, Tone: ToneGhost, Width: 120, Height: 35, Disabled: func() bool { return true }})
			ClickableBox(ClickableBoxSpec{Label: func() string { return "标签页" }, Tone: ToneSubtle, Width: 120, Height: 35})
			ClickableBox(ClickableBoxSpec{Label: func() string { return "可点击行" }, Tone: ToneBare, Width: 120, Height: 35})
			ui.Link("链接", "https://example.com").Style(s.Height(35))
			ui.TextInput(ui.NewSignal("")).Label("文本").Style(s.Width(120), s.Height(35))
			ui.Box().Label("拖拽").Style(s.Width(120), s.Height(35), s.Cursor(s.CursorResizeColumn))
		})
	}
	first := ui.NewTester(makeView, 320, 320)
	defer first.Close()
	second := ui.NewTester(makeView, 320, 320)
	defer second.Close()
	for _, on := range []bool{false, true, false} {
		enabled.Set(on)
		for _, tt := range []*ui.Tester{first, second} {
			tt.Frame()
			for _, label := range []string{"按钮", "禁用按钮", "标签页", "可点击行", "链接", "文本", "拖拽"} {
				bounds, ok := tt.Find(label)
				if !ok {
					t.Fatalf("missing %s", label)
				}
				tt.MoveTo(ui.Point{X: bounds.X + bounds.W/2, Y: bounds.Y + bounds.H/2})
				tt.Frame()
				want := s.CursorDefault
				switch label {
				case "禁用按钮":
					want = s.CursorDefault
				case "链接":
					want = s.CursorPointer
				case "文本":
					want = s.CursorText
				case "拖拽":
					want = s.CursorResizeColumn
				default:
					if on {
						want = s.CursorPointer
					}
				}
				if got := tt.Cursor(); got != want {
					t.Errorf("enabled=%v %s cursor=%v want=%v", on, label, got, want)
				}
			}
		}
	}
	for _, tt := range []*ui.Tester{first, second} {
		if len(tt.Untracked()) > 0 {
			t.Errorf("untracked: %v", tt.Untracked())
		}
		if len(tt.StaticEffects()) > 0 {
			t.Errorf("static effects: %v", tt.StaticEffects())
		}
	}
}
