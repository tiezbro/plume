//go:build darwin && !ios

// display_snapshot_test.go 验证选屏与采集返回同一时刻的全局指针快照。
package screencap

import (
	"image"
	"testing"
)

func TestDarwinCaptureKeepsSelectedDisplayPointerSnapshot(t *testing.T) {
	bounds := image.Rect(-640, -200, 0, 280)
	selected := darwinDisplay{index: 2, bounds: bounds}
	snapshot := image.Pt(-430, -75)
	selected.cursor = snapshot
	img := image.NewNRGBA(image.Rect(0, 0, 1280, 960))
	result := selected.captureResult(img, nil)
	if !result.HasCursor || result.Cursor != snapshot {
		t.Fatalf("选屏时的指针位置丢失：cursor=%v valid=%v", result.Cursor, result.HasCursor)
	}
}

func TestDarwinDisplaySelectionAcrossSyntheticDesktop(t *testing.T) {
	displays := []darwinDisplay{
		{index: 1, bounds: image.Rect(0, 0, 1440, 900)},
		{index: 2, bounds: image.Rect(-1920, -180, 0, 900)},
		{index: 3, bounds: image.Rect(1440, 100, 3360, 1180)},
		{index: 4, bounds: image.Rect(100, -1080, 2020, 0)},
		{index: 5, bounds: image.Rect(100, 1180, 2020, 2260)},
	}
	for _, display := range displays {
		points := []image.Point{display.bounds.Min, display.bounds.Min.Add(image.Pt(40, 40)), display.bounds.Max.Sub(image.Pt(1, 1))}
		for _, point := range points {
			selected, err := selectDarwinDisplay(displays, point)
			if err != nil || selected.index != display.index || selected.bounds != display.bounds {
				t.Fatalf("显示器命中错误：pointer=%v selected=%+v err=%v want=%+v", point, selected, err, display)
			}
		}
	}
	if _, err := selectDarwinDisplay(displays, image.Pt(20, 1100)); err == nil {
		t.Fatal("显示器间隙应明确报告无法定位")
	}
}

func TestDarwinAppKitMouseEdgeClampingAcrossMultiDisplay(t *testing.T) {
	const primaryH = 900.0
	displays := []darwinDisplay{
		{index: 1, bounds: image.Rect(0, 0, 1440, 900)},
		{index: 2, bounds: image.Rect(-1920, -180, 0, 900)},
		{index: 3, bounds: image.Rect(1440, 100, 3360, 1180)},
		{index: 4, bounds: image.Rect(100, -1080, 2020, 0)},
		{index: 5, bounds: image.Rect(100, 1180, 2020, 2260)},
	}
	cases := []struct {
		name       string
		mouse      cgPoint
		wantIndex  int
		wantCursor image.Point
	}{
		{name: "主屏最底边Dock边缘", mouse: cgPoint{X: 720, Y: 0}, wantIndex: 1, wantCursor: image.Pt(720, 899)},
		{name: "主屏与上方副屏接缝优先主屏", mouse: cgPoint{X: 720, Y: 900}, wantIndex: 1, wantCursor: image.Pt(720, 0)},
		{name: "上方副屏悬空底边", mouse: cgPoint{X: 1600, Y: 900}, wantIndex: 4, wantCursor: image.Pt(1600, -1)},
		{name: "上方副屏顶边", mouse: cgPoint{X: 500, Y: 1980}, wantIndex: 4, wantCursor: image.Pt(500, -1080)},
		{name: "左侧副屏底边", mouse: cgPoint{X: -500, Y: 0}, wantIndex: 2, wantCursor: image.Pt(-500, 899)},
		{name: "右侧副屏右下角", mouse: cgPoint{X: 3360, Y: -280}, wantIndex: 3, wantCursor: image.Pt(3359, 1179)},
		{name: "下方副屏最底边", mouse: cgPoint{X: 800, Y: -1360}, wantIndex: 5, wantCursor: image.Pt(800, 2259)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveDarwinDisplayAt(displays, tc.mouse, primaryH)
			if err != nil {
				t.Fatalf("resolveDarwinDisplayAt(%+v) failed: %v", tc.mouse, err)
			}
			if got.index != tc.wantIndex || got.cursor != tc.wantCursor {
				t.Fatalf("got index=%d cursor=%v, want index=%d cursor=%v", got.index, got.cursor, tc.wantIndex, tc.wantCursor)
			}
			if !got.cursor.In(got.bounds) {
				t.Fatalf("clamped cursor %v must be strictly inside bounds %v", got.cursor, got.bounds)
			}
		})
	}
	if _, err := resolveDarwinDisplayAt(displays, cgPoint{X: 20, Y: -200}, primaryH); err == nil {
		t.Fatal("多屏间隙处仍应返回错误")
	}
}
