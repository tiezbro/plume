//go:build darwin && !ios

package screencap

import (
	"image"
	"testing"
)

func TestDarwinCoreGraphicsDisplaySizeNoPanic(t *testing.T) {
	// L3-14: 验证 CoreGraphics purego 符号加载与主屏逻辑点尺寸查询不 panic
	w, h := mainDisplayLogicalSize()
	if (w < 0) || (h < 0) {
		t.Fatalf("unexpected negative logical display size: %dx%d", w, h)
	}
}

func TestDarwinCaptureResultLogicalDIPContract(t *testing.T) {
	// R2-L3-02: Retina 2x 下 Bounds 必须返回逻辑坐标 (0,0)-(1440,900)，Scale=2.0，
	// Windows 保持原始逻辑坐标不再提前乘 2 放大。
	img := image.NewNRGBA(image.Rect(0, 0, 2880, 1800))
	wins := []WindowRect{
		{ID: 7, Title: "Editor", Bounds: image.Rect(100, 50, 700, 550)},
	}
	res := buildDarwinCaptureResult(img, wins, image.Rect(0, 0, 1440, 900))
	wantBounds := image.Rect(0, 0, 1440, 900)
	if res.Bounds != wantBounds {
		t.Fatalf("darwin CaptureResult.Bounds = %v, want logical %v", res.Bounds, wantBounds)
	}
	if res.Scale != 2.0 {
		t.Fatalf("darwin CaptureResult.Scale = %v, want 2.0", res.Scale)
	}
	if len(res.Windows) != 1 || res.Windows[0].Bounds != wins[0].Bounds {
		t.Fatalf("darwin CaptureResult.Windows must stay logical: got %+v want %+v", res.Windows, wins)
	}

	// logW/logH <= 0 时安全回落像素边界与 1.0 缩放比
	fallback := buildDarwinCaptureResult(img, wins, image.Rectangle{})
	if fallback.Bounds != img.Bounds() || fallback.Scale != 1.0 {
		t.Fatalf("fallback bounds/scale mismatch: bounds=%v scale=%v", fallback.Bounds, fallback.Scale)
	}
}

func TestDarwinSecondaryDisplayRetainsGlobalOriginAndRetinaScale(t *testing.T) {
	displays := []darwinDisplay{
		{index: 1, bounds: image.Rect(0, 0, 1440, 900)},
		{index: 2, bounds: image.Rect(-1920, -180, 0, 900)},
		{index: 3, bounds: image.Rect(1440, 100, 3360, 1180)},
	}
	for _, display := range displays {
		got, err := selectDarwinDisplay(displays, display.bounds.Min.Add(image.Pt(40, 40)))
		if err != nil || got != display {
			t.Fatalf("display selection=%+v err=%v want=%+v", got, err, display)
		}
		img := image.NewNRGBA(image.Rect(0, 0, display.bounds.Dx()*2, display.bounds.Dy()*2))
		window := WindowRect{ID: 2, Bounds: display.bounds.Inset(100)}
		result := buildDarwinCaptureResult(img, []WindowRect{window}, display.bounds)
		if result.Bounds != display.bounds || result.Scale != 2 || result.Windows[0].Bounds != window.Bounds {
			t.Fatalf("lost display coordinates: %+v", result)
		}
	}
	if _, err := selectDarwinDisplay(displays, image.Pt(4000, 4000)); err == nil {
		t.Fatal("outside display point accepted")
	}
}
