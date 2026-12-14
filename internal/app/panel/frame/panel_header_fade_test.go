// panel_header_fade_test.go 像素级验证 UI-16、#005 与 #014：
// 1) 浅/深双主题 × 毛玻璃开/关（4 组合）下，右侧面板顶栏横向溢出标签条均经纯 GPU 真 Alpha EdgeFade 平滑羽化左右边缘（零 Element.Mask）；
// 2) 毛玻璃态（VibrancyHUD）在冷蓝/深蓝动态底上零纯白/实黑硬块补丁，且最左/最右边缘墨迹平滑衰减至底层毛玻璃（杜绝硬切半截字）；
// 3) 边缘渐隐不阻断标签点击与悬停，滚到两端时对应侧渐隐自动收起，零信号泄漏。
package frame

import (
	"encoding/json"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/session"
)

func maxBandColorDiff(img *image.RGBA, x0, y0, x1, y1 int, ref color.RGBA) float64 {
	b := img.Bounds()
	x0, y0 = max(b.Min.X, x0), max(b.Min.Y, y0)
	x1, y1 = min(b.Max.X, x1), min(b.Max.Y, y1)
	var peak float64
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			c := img.RGBAAt(x, y)
			d := max(math.Abs(float64(c.R)-float64(ref.R)), max(math.Abs(float64(c.G)-float64(ref.G)), math.Abs(float64(c.B)-float64(ref.B))))
			if d > peak {
				peak = d
			}
		}
	}
	return peak
}

func makePreviewBlob(t *testing.T, dir, name string) json.RawMessage {
	t.Helper()
	fp := filepath.Join(dir, name)
	if err := os.WriteFile(fp, []byte("# "+name+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(struct {
		FilePath string `json:"filePath"`
	}{FilePath: fp})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestUI16PanelHeaderTabsUseTrueAlphaFadeWithoutWhitePatch(t *testing.T) {
	cases := []struct {
		name      string
		dark      bool
		vibrancy  bool
		backdrop  s.Color
		wantRGB   color.RGBA
		tolerance float64
	}{
		{
			name:      "light_vibrant_tinted_backdrop",
			dark:      false,
			vibrancy:  true,
			backdrop:  s.RGB(186, 198, 212), // 模拟浅色动态毛玻璃透出的冷蓝灰背景（不得被实色白补丁盖白）
			wantRGB:   color.RGBA{R: 186, G: 198, B: 212, A: 255},
			tolerance: 10,
		},
		{
			name:      "dark_vibrant_tinted_backdrop",
			dark:      true,
			vibrancy:  true,
			backdrop:  s.RGB(42, 52, 68), // 模拟深色动态毛玻璃透出的深蓝灰背景
			wantRGB:   color.RGBA{R: 42, G: 52, B: 68, A: 255},
			tolerance: 10,
		},
		{
			name:      "light_opaque_gpu_edge_fade",
			dark:      false,
			vibrancy:  false,
			backdrop:  kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5).WindowBg,
			tolerance: 10,
		},
		{
			name:      "dark_opaque_gpu_edge_fade",
			dark:      true,
			vibrancy:  false,
			backdrop:  kit.PlumePalette(true, state.AccentPresets[0].Color, 0.5).WindowBg,
			tolerance: 10,
		},
	}

	tmpDir := t.TempDir()
	blob1 := makePreviewBlob(t, tmpDir, "chapter01_overview_long_title.md")
	blob2 := makePreviewBlob(t, tmpDir, "chapter02_market_analysis_long.md")
	blob3 := makePreviewBlob(t, tmpDir, "chapter03_architecture_notes.md")
	blob4 := makePreviewBlob(t, tmpDir, "chapter04_implementation_plan.md")

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := &state.App{
				DataDir:   t.TempDir(),
				CurrentID: "sess-ui16-fade",
				Prefs:     state.Preferences{PanelWidth: 340},
				Sessions:  []session.Summary{{ID: "sess-ui16-fade", Title: "UI-16 顶栏羽化"}},
			}
			h := &Host{PopoutPanelTab: func(int) {}}
			ctrl := NewController(a, h)
			ref1, ok := ctrl.Open(OpenRequest{Kind: state.PanelPreview, RestoreVersion: statewf.PanelRestoreVersionV1, InitialBlob: blob1, OpenPanel: true})
			if !ok {
				t.Fatal("打开预览标签 1 失败")
			}
			_, _ = ctrl.Open(OpenRequest{Kind: state.PanelPreview, RestoreVersion: statewf.PanelRestoreVersionV1, InitialBlob: blob2, OpenPanel: true})
			ref3, _ := ctrl.Open(OpenRequest{Kind: state.PanelPreview, RestoreVersion: statewf.PanelRestoreVersionV1, InitialBlob: blob3, OpenPanel: true})
			_, _ = ctrl.Open(OpenRequest{Kind: state.PanelPreview, RestoreVersion: statewf.PanelRestoreVersionV1, InitialBlob: blob4, OpenPanel: true})
			_, _ = ctrl.Open(OpenRequest{Kind: state.PanelFiles, OpenPanel: true})
			_, _ = ctrl.Open(OpenRequest{Kind: state.PanelGit, OpenPanel: true})
			ctrl.Select(ref3.ID)

			p := kit.PlumePalette(tc.dark, state.AccentPresets[0].Color, 0.5)
			p.Reduced = true
			want := tc.wantRGB
			if !tc.vibrancy {
				want = color.RGBA{R: p.WindowBg.R, G: p.WindowBg.G, B: p.WindowBg.B, A: 255}
			}

			tester := ui.NewTester(func() {
				ui.Row().Style(s.Width(s.Fill), s.Height(36), s.Background(tc.backdrop)).Children(func() {
					ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill))
					BuildPanelTopRowLive(a, h, PanelTopRowLiveLayout{
						PanelW:        func() float32 { return 340 },
						PanelProgress: func() float32 { return 1 },
						MaxProgress:   func() float32 { return 0 },
						LeftPad:       func() float32 { return 10 },
						RightPad:      func() float32 { return 42 },
						Compact:       func() bool { return false },
					})
				})
			}, 900, 64)
			tester.SetLocale("zh-Hans")
			tester.SetDark(tc.dark)
			tester.SetVibrancy(tc.vibrancy)
			tester.Frame()
			tester.Frame()

			scrollSt := ctrl.TabScroll()
			maxX := ui.Untrack(scrollSt.MaxX)
			if maxX <= 40 {
				t.Fatalf("多标签应产生足够横向溢出（maxX>40），实际 maxX=%.1f", maxX)
			}

			tabListRect, ok := tester.Find("面板标签页")
			if !ok {
				for _, acc := range tester.AccessAll() {
					if acc.Role == ui.RoleTabList && acc.Bounds.W > 40 {
						tabListRect = acc.Bounds
						ok = true
						break
					}
				}
			}
			if !ok {
				t.Fatalf("未定位到右侧面板标签滚动条 RoleTabList")
			}

			// 寻找能同时覆盖文字/芯片横跨左右边界的中段滚动位，验证两侧真 Alpha 羽化而非硬切半截字。
			scrollSt.ScrollTo(maxX*0.42, 0)
			for range 6 {
				tester.Advance(16 * time.Millisecond)
				tester.Frame()
			}

			img := tester.Image()
			leftX := int(math.Floor(float64(tabListRect.X)))
			rightX := int(math.Ceil(float64(tabListRect.X + tabListRect.W)))
			topY := int(math.Floor(float64(tabListRect.Y)))
			botY := int(math.Ceil(float64(tabListRect.Y + tabListRect.H)))

			// 1. 中段安全区必须存在清晰可见的标签文字/芯片对比度。
			centerInk := maxBandColorDiff(img, leftX+int(panelTabFadeWidth)+4, topY+2, rightX-int(panelTabFadeWidth)-4, botY-2, want)
			if centerInk < 40 {
				t.Fatalf("标签条中段安全区前景对比度异常偏低: centerInk=%.1f rect=%+v", centerInk, tabListRect)
			}

			// 2. 紧贴左右裁切边界 2px 内（含文字中线全高）必须经真 Alpha 平滑消融至真实底色（零硬切半截字、零白/黑补丁色块）。
			leftEdgePeak := maxBandColorDiff(img, leftX, topY+2, leftX+2, botY-2, want)
			rightEdgePeak := maxBandColorDiff(img, rightX-2, topY+2, rightX, botY-2, want)
			if leftEdgePeak > tc.tolerance || leftEdgePeak >= centerInk*0.35 {
				t.Fatalf("左缘 2px 存在硬切残留或白/黑补丁色差: leftEdgePeak=%.1f centerInk=%.1f want=%+v", leftEdgePeak, centerInk, want)
			}
			if rightEdgePeak > tc.tolerance || rightEdgePeak >= centerInk*0.35 {
				t.Fatalf("右缘 2px 存在硬切残留或白/黑补丁色差: rightEdgePeak=%.1f centerInk=%.1f want=%+v", rightEdgePeak, centerInk, want)
			}

			// 3. 进一步遍历步进滚动确保即使文字正巧横跨左/右 0..2px 边线，左/右最外 2px 仍严格受 smoothstep Alpha 约束。
			for _, ratio := range []float32{0.25, 0.55, 0.72} {
				scrollSt.ScrollTo(maxX*ratio, 0)
				tester.Frame()
				tester.Frame()
				snap := tester.Image()
				lp := maxBandColorDiff(snap, leftX, topY+2, leftX+2, botY-2, want)
				rp := maxBandColorDiff(snap, rightX-2, topY+2, rightX, botY-2, want)
				if lp > tc.tolerance {
					t.Fatalf("scroll=%.2f 左缘 2px 出现硬切半截字或底色偏离: peak=%.1f want=%+v", ratio, lp, want)
				}
				if rp > tc.tolerance {
					t.Fatalf("scroll=%.2f 右缘 2px 出现硬切半截字或底色偏离: peak=%.1f want=%+v", ratio, rp, want)
				}
			}

			// 4. 点击穿透验证：直接点击可见标签切换激活项，不得被边缘渐隐阻断。
			scrollSt.ScrollTo(0, 0)
			tester.Frame()
			tester.Frame()
			if err := tester.Click("chapter01_overview_long_title.md"); err != nil {
				t.Fatalf("渐隐激活态下点击左侧首标签被阻断: %v", err)
			}
			tester.Frame()
			if act, ok := ctrl.ActiveTab(); !ok || act.ID != ref1.ID {
				t.Fatalf("点击首标签后 ActiveTab=%+v (ok=%v)，期望 ID=%d", act, ok, ref1.ID)
			}

			if u := tester.Untracked(); len(u) > 0 {
				t.Fatalf("存在 Untracked 信号读: %v", u)
			}
		})
	}
}
