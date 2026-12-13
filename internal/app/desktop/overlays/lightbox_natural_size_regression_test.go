// lightbox_natural_size_regression_test.go 覆盖 ISS-05：看图器自然尺寸防暴拉、真实缩放百分比与平滑退场立即放行输入。
package overlays

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"math"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
)

func encodeSolidPNGBase64(t *testing.T, w, h int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 50, G: 130, B: 230, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestComputeLightboxDisplaySizeNaturalAndClamp(t *testing.T) {
	// 1. Retina 2x 局部小截图（物理 654x494 -> 逻辑 327x247）：1:1 清晰居中不拉伸。
	w, h, fit := ComputeLightboxDisplaySize(654, 494, false, 2.0, 1160, 660)
	if math.Abs(float64(w-327)) > 0.5 || math.Abs(float64(h-247)) > 0.5 || math.Abs(float64(fit-1.0)) > 0.001 {
		t.Fatalf("2x 小截图应 1:1 呈现 327x247 (100%%)，got=%.1fx%.1f fit=%.3f", w, h, fit)
	}

	// 2. 1x 普通屏小截图（327x247）：同样严禁放大。
	w, h, fit = ComputeLightboxDisplaySize(327, 247, false, 1.0, 1160, 660)
	if math.Abs(float64(w-327)) > 0.5 || math.Abs(float64(h-247)) > 0.5 || math.Abs(float64(fit-1.0)) > 0.001 {
		t.Fatalf("1x 小截图应 1:1 呈现 327x247 (100%%)，got=%.1fx%.1f fit=%.3f", w, h, fit)
	}

	// 3. 2K 抽帧（2588x1470 @ 2x -> 逻辑 1294x735）在 1160x660 视口内应等比缩小并报告真实比例 (~90%)。
	w, h, fit = ComputeLightboxDisplaySize(2588, 1470, false, 2.0, 1160, 660)
	if w > 1160.5 || h > 660.5 || fit >= 0.99 || fit <= 0.80 {
		t.Fatalf("2K 大图应等比缩进视口并反映真实比例，got=%.1fx%.1f fit=%.3f", w, h, fit)
	}

	// 4. 极小图标（24x24 @ 2x -> 12x12）保底放大至长边 64px 便于辨认。
	w, h, fit = ComputeLightboxDisplaySize(24, 24, false, 2.0, 1160, 660)
	if math.Abs(float64(w-64)) > 0.5 || math.Abs(float64(h-64)) > 0.5 || fit < 5.0 {
		t.Fatalf("极小图标应保底到 64x64，got=%.1fx%.1f fit=%.3f", w, h, fit)
	}

	// 5. SVG 矢量按逻辑尺寸计算，不除以 DPR。
	w, h, fit = ComputeLightboxDisplaySize(400, 300, true, 2.0, 1160, 660)
	if math.Abs(float64(w-400)) > 0.5 || math.Abs(float64(h-300)) > 0.5 || math.Abs(float64(fit-1.0)) > 0.001 {
		t.Fatalf("SVG 应按逻辑尺寸 400x300 渲染，got=%.1fx%.1f fit=%.3f", w, h, fit)
	}
}

func TestLightboxNaturalSizeAndSmoothCloseReleasesInputImmediately(t *testing.T) {
	a := &state.App{CurrentID: "s1"}
	h := &Host{}
	underlyingClicks := 0

	tester := ui.NewTester(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Start), s.Justify(s.Start)).Children(func() {
			btn := ui.ButtonBase().Key("bg-action").Style(s.Width(120), s.Height(36)).Label("底层按钮")
			btn.Children(func() { ui.Text("底层按钮") })
			btn.OnClick(func() { underlyingClicks++ })
		})
		newView(a, h).buildImageLightbox()
	}, 1200, 800)
	tester.SetLocale("zh-Hans")

	// 打开一张 327x247 小图，验证真像素渲染尺寸绝不暴拉到 800px 窗口高度，且左下显示 100%。
	a.OpenImageLightbox([]state.LightboxImage{{Title: "small.png", Data: encodeSolidPNGBase64(t, 327, 247)}}, 0)
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()
	tester.Advance(250 * time.Millisecond)
	tester.Frame()

	frame := tester.Image()
	minX, minY, maxX, maxY := frame.Bounds().Max.X, frame.Bounds().Max.Y, -1, -1
	for y := frame.Bounds().Min.Y; y < frame.Bounds().Max.Y; y++ {
		for x := frame.Bounds().Min.X; x < frame.Bounds().Max.X; x++ {
			c := frame.RGBAAt(x, y)
			// 检测蓝色图块 (50,130,230) 实际绘制区域（容忍圆角抗锯齿误差）
			if c.B > 180 && c.R < 90 && c.G > 90 && c.G < 170 {
				minX, minY = min(minX, x), min(minY, y)
				maxX, maxY = max(maxX, x), max(maxY, y)
			}
		}
	}
	if maxX < minX || maxY < minY {
		t.Fatal("打开看图器后画面中未绘制出目标蓝色小图")
	}
	drawnW, drawnH := maxX-minX+1, maxY-minY+1
	if drawnW < 300 || drawnW > 340 || drawnH < 220 || drawnH > 260 {
		t.Fatalf("327x247 小图在 1200x800 窗口内必须 1:1 自然居中呈现、严禁暴拉：drawn=%dx%d", drawnW, drawnH)
	}
	if !tester.HasText("100%") {
		t.Fatalf("小图 1:1 自然呈现时左下角应显示 100%%，texts=%q", tester.Texts())
	}

	// 关闭灯箱进入平滑退场动画期（未推进完动画）：底层按钮必须立即恢复可点击，无残留 Modal 阻断！
	a.CloseImageLightbox()
	tester.Frame()
	tester.Advance(30 * time.Millisecond)
	tester.Frame()
	if err := tester.Click("底层按钮"); err != nil {
		r, ok := tester.Find("底层按钮")
		t.Fatalf("退场动画期间底层按钮必须可立即点击（不得残留 Modal 阻断）: %v | find=(%+v,%v) access=%+v", err, r, ok, tester.AccessAll())
	}
	tester.Frame()
	if underlyingClicks != 1 {
		t.Fatalf("退场动画期间点击底层按钮应立即生效，got clicks=%d", underlyingClicks)
	}

	// 推进完退场动画后，灯箱节点应彻底卸载。
	tester.Advance(300 * time.Millisecond)
	tester.Frame()
	if tester.HasText("100%") {
		t.Fatalf("退场动画结束后灯箱控制条应彻底卸载，texts=%q", tester.Texts())
	}
}
