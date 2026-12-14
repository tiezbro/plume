// panel_header_toggle_overlap_test.go 真渲染回归测试右侧面板开合动画全过程，
// 验证顶栏标签与按钮严守右上角 panel-toggle 保护区，在毛玻璃与非毛玻璃下均零重叠遮挡。
package shell

import (
	"image"
	"runtime"
	"testing"
	"time"

	"plume/internal/app/state/kit"
)

func diffRectPixels(a, b *image.RGBA, x0, y0, x1, y1 int) int {
	if a == nil || b == nil {
		return -1
	}
	bnds := a.Bounds()
	x0, y0 = max(x0, bnds.Min.X), max(y0, bnds.Min.Y)
	x1, y1 = min(x1, bnds.Max.X), min(y1, bnds.Max.Y)
	diff := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			pa, pb := a.RGBAAt(x, y), b.RGBAAt(x, y)
			if pa != pb {
				diff++
			}
		}
	}
	return diff
}

func captureToggleSlideFrames(t *testing.T, vibrancy, withTabs, closing bool) (toggleRect struct{ X, Y, W, H int }, frames []*image.RGBA) {
	t.Helper()
	h := newHarness(t)
	h.app.Prefs.ReduceMotion = "off"
	h.tester.SetVibrancy(vibrancy)
	h.settle()

	if withTabs {
		openPreviewTabs(t, h, "terminal-1.go", "workspace-long-preview-tab.go")
	} else {
		h.setPanelOpen(true)
		h.app.Signals.Notify(kit.DomainPanel)
		h.settle()
	}

	clickLabel := "收起面板"
	if !closing {
		h.setPanelOpen(false)
		h.app.Signals.Notify(kit.DomainPanel)
		h.settle()
		clickLabel = "打开面板"
	}

	rect, ok := h.tester.Find(clickLabel)
	if !ok {
		t.Fatalf("找不到右上角「%s」开关 (withTabs=%v)", clickLabel, withTabs)
	}
	toggleRect = struct{ X, Y, W, H int }{
		X: int(rect.X), Y: int(rect.Y), W: int(rect.W), H: int(rect.H),
	}

	// 点击触发真实展开/收起动画，逐帧（16ms 步进，覆盖全过程进度）采样图像。
	if err := h.tester.Click(clickLabel); err != nil {
		t.Fatalf("点击%s失败：%v", clickLabel, err)
	}
	for i := 0; i < 20; i++ {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
		src := h.tester.Image()
		cp := image.NewRGBA(src.Bounds())
		copy(cp.Pix, src.Pix)
		frames = append(frames, cp)
	}
	return toggleRect, frames
}

func TestSidePanelSlideNeverOverlapsPanelToggle(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS 顶部外圈 panel-top-row 滑行回归仅在 darwin 顶行布局下运行")
	}
	for _, tc := range []struct {
		name     string
		vibrancy bool
		closing  bool
	}{
		{name: "close-vibrancy-on", vibrancy: true, closing: true},
		{name: "close-vibrancy-off", vibrancy: false, closing: true},
		{name: "open-vibrancy-on", vibrancy: true, closing: false},
		{name: "open-vibrancy-off", vibrancy: false, closing: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			toggleEmpty, emptyFrames := captureToggleSlideFrames(t, tc.vibrancy, false, tc.closing)
			toggleTabs, tabFrames := captureToggleSlideFrames(t, tc.vibrancy, true, tc.closing)
			if toggleEmpty != toggleTabs {
				t.Fatalf("panel-toggle 位置漂移：empty=%+v tabs=%+v", toggleEmpty, toggleTabs)
			}
			// 检查 panel-toggle 整块矩形（含左侧 2px 保护边界）：无论是否有宽标签，展开/收起任意帧内像素必须完全一致，
			// 不得有顶栏标签或胶囊滑入开关下方造成重叠穿帮。
			for i := range emptyFrames {
				leaked := diffRectPixels(
					emptyFrames[i], tabFrames[i],
					toggleTabs.X-2, toggleTabs.Y,
					toggleTabs.X+toggleTabs.W, toggleTabs.Y+toggleTabs.H,
				)
				if leaked > 0 {
					t.Fatalf("第 %d 帧（约 %dms）右侧面板顶栏标签侵入右上角 panel-toggle 保护区（rect=%+v）：差异像素=%d",
						i+1, (i+1)*16, toggleTabs, leaked)
				}
			}
		})
	}
}
