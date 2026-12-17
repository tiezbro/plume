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

func TestCollapseExpandTailBottomFadeTapersWithoutLatePop(t *testing.T) {
	open := ui.NewSignal(false)
	var clip ui.Reader[float32]
	tt := ui.NewTester(func() {
		theme.With(theme.Palette{Shell: s.RGB(24, 24, 24)}, func() {
			ui.Current().Root().Style(s.Background(s.RGB(24, 24, 24)))
			clip = CollapseDynamic("tail-collapse", open, func() bool { return false }, func() {
				ui.Box().Style(s.Width(s.Fill), s.Height(92), s.Background(s.RGB(180, 180, 180)))
			})
		})
	}, 240, 160)
	defer tt.Close()

	tt.Frame()
	open.Set(true)

	// 中段（Advance(34ms) 含结尾 Frame 16ms，约 50ms）：内容仍在裁切推进，底边应保留柔化渐隐防硬腰斩。
	tt.Advance(34 * time.Millisecond)
	midH := ui.Untrack(clip.Get)
	if midH <= 30 || midH >= 85 {
		t.Fatalf("展开中段高度异常：midH=%.1f", midH)
	}
	midImg := tt.Image()
	midTopPx := midImg.RGBAAt(40, 10)
	midEdgePx := midImg.RGBAAt(40, int(midH)-2)
	if int(midTopPx.R)-int(midEdgePx.R) < 20 {
		t.Fatalf("展开中段底边缺少柔化渐隐：top=%v edge(y=%d)=%v", midTopPx, int(midH)-2, midEdgePx)
	}

	// 尾段（再推 114ms+16ms=130ms，总计约 180ms，剩余未展开不足 2px）：底部正文区（y=80）不应继续被 22px 渐隐压暗。
	tt.Advance(114 * time.Millisecond)
	tailH := ui.Untrack(clip.Get)
	if tailH < 88 || tailH >= 92 {
		t.Fatalf("展开尾段高度未落在预期减速尾区间：tailH=%.1f", tailH)
	}
	tailImg := tt.Image()
	tailBottomContent := tailImg.RGBAAt(40, 80)
	if delta := absInt(int(tailBottomContent.R) - 180); delta > 4 {
		t.Fatalf("展开尾段底部仍被渐隐压暗，存在末帧跳变延迟：tailH=%.1f px(y=80)=%v wantR≈180 delta=%d",
			tailH, tailBottomContent, delta)
	}

	tt.Advance(120 * time.Millisecond)
	assertCleanReactive(t, tt)
}
