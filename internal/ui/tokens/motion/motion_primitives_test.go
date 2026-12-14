// motion_primitives_test.go 验证 Satin 非线性曲线、零位移菜单预设、交互过渡清洗与共享元素飞行几何契约。
package motion

import (
	"math"
	"testing"
	"time"
)

func TestSatinCurvesBoundsMonotonicityAndAsymmetry(t *testing.T) {
	curves := []struct {
		name string
		fn   func(float32) float32
	}{
		{"SatinOpen", SatinOpen},
		{"SatinBack", SatinBack},
		{"SatinInOut", SatinInOut},
	}
	for _, tc := range curves {
		if got := tc.fn(0); got != 0 {
			t.Fatalf("%s(0) = %v, want 0", tc.name, got)
		}
		if got := tc.fn(1); got != 1 {
			t.Fatalf("%s(1) = %v, want 1", tc.name, got)
		}
		prev := float32(-0.001)
		for i := 0; i <= 20; i++ {
			x := float32(i) / 20
			y := tc.fn(x)
			if y < prev-1e-4 || y > 1.0001 {
				t.Fatalf("%s 曲线应单调且零回弹: x=%.2f y=%.4f prev=%.4f", tc.name, x, y, prev)
			}
			prev = y
		}
	}
	// SatinOpen(0.25) 应比 SatinBack(0.25) 起手更快（非对称手感）。
	if SatinOpen(0.25) <= SatinBack(0.25) {
		t.Fatalf("期望 SatinOpen 起手快于 SatinBack: open=%.4f back=%.4f", SatinOpen(0.25), SatinBack(0.25))
	}
	// SatinBack(0.5) 应落在中段饱满区间 [0.72, 0.82]，防止退化为 90% 长尾拖沓。
	if mid := SatinBack(0.5); mid < 0.72 || mid > 0.82 {
		t.Fatalf("SatinBack(0.5) 应保持中段饱满（~0.77），实际 %.4f", mid)
	}
}

func TestOverlayMenuSpecsAndReducedInstant(t *testing.T) {
	menu := OverlayMenu(AnchorBottom)
	if menu.Transition.Animation.Duration != 150*time.Millisecond || menu.Transition.ExitDuration != 110*time.Millisecond {
		t.Fatalf("OverlayMenu 时长不符规格: in=%v out=%v", menu.Transition.Animation.Duration, menu.Transition.ExitDuration)
	}
	if !menu.Transition.Opacity || !menu.Transition.Pose || menu.Transition.Colors || menu.Transition.Shadow {
		t.Fatalf("OverlayMenu 仅应启用 Opacity+Pose 零颜色滞后: %+v", menu.Transition)
	}
	if !menu.HasBase || !menu.HasEnter || !menu.HasExit {
		t.Fatalf("OverlayMenu 应同时包含稳态 Base(Origin) 与 Enter/Exit 样式")
	}

	crisp := OverlayMenuCrisp(AnchorTop)
	if crisp.Transition.Animation.Duration != DurationOverlayCrispIn || crisp.Transition.ExitDuration != DurationOverlayCrispOut || !crisp.HasBase {
		t.Fatalf("OverlayMenuCrisp 规格不符: %+v", crisp)
	}

	dlg := OverlayDialog()
	if !dlg.HasBase || !dlg.HasEnter || !dlg.HasExit || dlg.Transition.Animation.Duration != OverlayDialogInMs || dlg.Transition.ExitDuration != OverlayDialogOutMs {
		t.Fatalf("OverlayDialog 规格不符: %+v", dlg)
	}

	ox, oy := AnchorOrigin(AnchorBottom)
	if ox != 0.5 || oy != 0 {
		t.Fatalf("AnchorBottom 基准点应为 (0.5,0), got (%.2f,%.2f)", ox, oy)
	}
	ox, oy = AnchorOrigin(AnchorRight)
	if ox != 0 || oy != 0.5 {
		t.Fatalf("AnchorRight 基准点应为 (0,0.5), got (%.2f,%.2f)", ox, oy)
	}
	ox, oy = AnchorOriginAligned(AnchorRight, 0)
	if ox != 0 || oy != 0 {
		t.Fatalf("AnchorRight+Start 基准点应为 (0,0), got (%.2f,%.2f)", ox, oy)
	}
	ox, oy = AnchorOriginAligned(AnchorBottom, 1)
	if ox != 1 || oy != 0 {
		t.Fatalf("AnchorBottom+End 基准点应为 (1,0), got (%.2f,%.2f)", ox, oy)
	}

	if anim := OverlayAnim(true, true); anim.Duration >= 0 {
		t.Fatalf("减弱动效必须返回负时长瞬切，禁止零值退化 500ms 弹簧: %+v", anim)
	}
	if anim := OverlayAnim(false, false); anim.Duration != DurationOverlayOut {
		t.Fatalf("OverlayAnim(exit) 时长应为 %v, got %v", DurationOverlayOut, anim.Duration)
	}
}

func TestFlightSeenPartFitAndInterpolation(t *testing.T) {
	// 1. 顶部滑出滚动视口 30px，仅可见底部 70px。
	img := FlightRect{X: 100, Y: 70, W: 200, H: 100}
	vp := FlightRect{X: 0, Y: 100, W: 800, H: 400}
	seen, clip, ok := ComputeSeenPart(img, vp)
	if !ok {
		t.Fatalf("部分可见图应返回 visible=true")
	}
	if seen != (FlightRect{X: 100, Y: 100, W: 200, H: 70}) {
		t.Fatalf("seen 矩形错误: got %+v", seen)
	}
	if clip != (FlightClip{Top: 30, Right: 0, Bottom: 0, Left: 0}) {
		t.Fatalf("clip inset 错误: got %+v", clip)
	}

	// 2. 完全滑出视口不可见。
	if _, _, vis := ComputeSeenPart(FlightRect{X: 10, Y: -200, W: 100, H: 100}, vp); vis {
		t.Fatalf("完全滚出视口应返回 visible=false")
	}

	// 3. FitStageRect 等比居中适配。
	dst := FitStageRect(1600, 900, 1000, 700, 50, 50)
	if math.Abs(float64(dst.W-900)) > 0.5 || math.Abs(float64(dst.H-506.25)) > 0.5 {
		t.Fatalf("FitStageRect 宽高计算偏差: %+v", dst)
	}
	if math.Abs(float64(dst.X-50)) > 0.5 || math.Abs(float64(dst.Y-96.875)) > 0.5 {
		t.Fatalf("FitStageRect 居中坐标偏差: %+v", dst)
	}

	// 4. 中途姿态插值。
	from := FlightPose{Rect: img, Radius: 12, Clip: clip, Opacity: 1}
	to := FlightPose{Rect: dst, Radius: 0, Clip: FlightClip{}, Opacity: 1}
	mid := InterpolateFlightPose(from, to, 0.5)
	if math.Abs(float64(mid.Radius-6)) > 1e-4 || math.Abs(float64(mid.Clip.Top-15)) > 1e-4 {
		t.Fatalf("InterpolateFlightPose 中点偏差: %+v", mid)
	}

	// 5. 灯箱时长与减弱动效瞬切契约。
	if FlightOpenAnim(false).Duration != 320*time.Millisecond {
		t.Fatalf("FlightOpenAnim 应为 320ms")
	}
	if FlightBackAnim(false).Duration != 260*time.Millisecond {
		t.Fatalf("FlightBackAnim 应为 260ms")
	}
	if FlightResetAnim(false).Duration != 220*time.Millisecond {
		t.Fatalf("FlightResetAnim 应为 220ms")
	}
	if FlightOpenAnim(true).Duration >= 0 || FlightBackAnim(true).Duration >= 0 || FlightResetAnim(true).Duration >= 0 || FlightBackdropAnim(true, true).Duration >= 0 {
		t.Fatalf("灯箱减弱动效全部应返回负时长瞬切")
	}
}
