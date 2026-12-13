// collapse_alpha_test.go 验证透明背景上的折叠中段只衰减内容 Alpha，不额外绘制实色底带。
package display

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"plume/internal/ui/tokens/theme"
	"testing"
	"time"
)

func TestCollapseTransitionPreservesTransparentBackground(t *testing.T) {
	for _, dark := range []bool{false, true} {
		pal := theme.Palette{}
		if dark {
			pal = theme.Palette{Shell: s.RGB(25, 25, 25)}
		} else {
			pal = theme.Palette{Shell: s.RGB(255, 255, 255)}
		}
		open := ui.NewSignal(true)
		var clip ui.Reader[float32]
		tt := ui.NewTester(func() {
			theme.With(pal, func() {
				ui.Current().Root().Style(s.Background(s.RGB(48, 126, 214)))
				clip = CollapseDynamic("alpha-collapse", open, func() bool { return false }, func() {
					ui.Box().Style(s.Width(s.Fill), s.Height(180))
				})
			})
		}, 240, 260)
		tt.Frame()
		open.Set(false)
		tt.Advance(48 * time.Millisecond)
		tt.Frame()
		height := ui.Untrack(clip.Get)
		if height <= 8 || height >= 180 {
			t.Fatalf("缺少折叠中段：h=%.1f", height)
		}
		img := tt.Image()
		maxDelta := 0
		for y := max(0, int(height)-24); y < int(height); y++ {
			px := img.RGBAAt(14, y)
			d := max(absInt(int(px.R)-48), absInt(int(px.G)-126), absInt(int(px.B)-214))
			maxDelta = max(maxDelta, d)
		}
		if maxDelta > 1 {
			t.Errorf("折叠中段透明空白被实色底带覆盖：dark=%v maxDelta=%d", dark, maxDelta)
		}
		tt.Advance(300 * time.Millisecond)
		tt.Frame()
		assertCleanReactive(t, tt)
		tt.Close()
	}
}
