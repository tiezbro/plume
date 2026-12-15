// wait_styles_test.go 验证三叶玫瑰重制版、双轨星环、韵律矩阵与经典思考球多样式等待指示器的无头真渲染。
package thinking

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestAllWaitIndicatorStylesRenderCleanly(t *testing.T) {
	for _, kind := range []string{"rose", "orbit", "pulse", "orb"} {
		t.Run(kind, func(t *testing.T) {
			tt := ui.NewTester(func() {
				ui.Box().Style(s.Padding(12), s.Background(s.RGB(255, 255, 255))).Children(func() {
					DrawWaitIndicator(
						"wait-"+kind,
						kind,
						func() string { return "Thinking" },
						13.5,
						func() s.Color { return s.RGB(24, 24, 27) },
						func() s.Color { return s.RGBA(24, 24, 27, 0.48) },
						func() float32 { return 0 },
						func() bool { return false },
					)
				})
			}, 220, 64)
			defer tt.Close()

			tt.Frame()
			tt.Advance(240 * time.Millisecond)
			tt.Frame()

			img := tt.Image()
			b := img.Bounds()
			inkPx := 0
			for y := b.Min.Y; y < b.Max.Y; y++ {
				for x := b.Min.X; x < b.Min.X+44; x++ {
					off := img.PixOffset(x, y)
					if img.Pix[off] < 240 || img.Pix[off+1] < 240 || img.Pix[off+2] < 240 {
						inkPx++
					}
				}
			}
			if inkPx < 24 {
				t.Fatalf("等待样式 %q 图标区渲染墨水过少：inkPx=%d", kind, inkPx)
			}
			if len(tt.Untracked()) > 0 || len(tt.StaticEffects()) > 0 {
				t.Fatalf("等待样式 %q 存在响应式异常：untracked=%v static=%v", kind, tt.Untracked(), tt.StaticEffects())
			}
		})
	}
}

func TestWaitIndicatorGlyphsVisualAuditSnapshot(t *testing.T) {
	snapDir := os.Getenv("PLUME_POLISH_SNAP_DIR")
	if snapDir == "" {
		return
	}
	kinds := []string{"orb", "rose", "orbit", "pulse"}
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			for _, dark := range []bool{false, true} {
				bg := s.RGB(250, 250, 252)
				ink := s.RGB(24, 24, 27)
				dm := float32(0)
				if dark {
					bg = s.RGB(22, 23, 27)
					ink = s.RGB(240, 240, 245)
					dm = 1
				}
				ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.Background(bg), s.Padding(20), s.Gap(24), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					for _, k := range kinds {
						kind := k
						darkMix := dm
						inkCol := ink
						ui.Column().Style(s.Align(s.Center), s.Gap(14)).Children(func() {
							// 实际 20×20 尺寸
							s20 := &WaitGlyphScratch{}
							ui.Box().Style(s.Width(20), s.Height(20)).Draw(func(p *ui.Painter, r ui.Rect) {
								PaintWaitGlyph(p, r, kind, "breathing", 0.55, inkCol, darkMix, false, s20)
							})
							// 放大 64×64 细节检视尺寸
							s64 := &WaitGlyphScratch{}
							ui.Box().Style(s.Width(64), s.Height(64)).Draw(func(p *ui.Painter, r ui.Rect) {
								PaintWaitGlyph(p, r, kind, "breathing", 0.55, inkCol, darkMix, false, s64)
							})
							ui.Text(kind).Style(s.FontSize(12), s.TextColor(inkCol))
						})
					}
				})
			}
		})
	}, 520, 360)
	defer tt.Close()
	tt.Frame()
	if err := os.MkdirAll(snapDir, 0o755); err != nil {
		t.Fatalf("创建截图目录失败: %v", err)
	}
	f, err := os.Create(filepath.Join(snapDir, "00_wait_glyphs_zoom_light_dark.png"))
	if err != nil {
		t.Fatalf("创建 PNG 失败: %v", err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatalf("编码 PNG 失败: %v", err)
	}
}
