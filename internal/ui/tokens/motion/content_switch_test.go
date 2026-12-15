// content_switch_test.go 验证 Arc UI 风格 EaseEnter 曲线与 ContentReveal 方向微升、
// 单调收敛、高速可打断、ReduceMotion 瞬切及稳态 0fps 停钟契约。
package motion

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestEaseEnterMonotonicAndCrispStart(t *testing.T) {
	if v := EaseEnter(0); v != 0 {
		t.Fatalf("EaseEnter(0) = %v, want 0", v)
	}
	if v := EaseEnter(1); v != 1 {
		t.Fatalf("EaseEnter(1) = %v, want 1", v)
	}
	// cubic-bezier(0.16, 1, 0.3, 1) 在中点 t=0.5 应已完成 > 85% 进度（起手利落、收尾丝滑）。
	if mid := EaseEnter(0.5); mid < 0.85 || mid > 0.99 {
		t.Fatalf("EaseEnter(0.5) = %.3f, expected in [0.85, 0.99]", mid)
	}
	prev := float32(0)
	for i := 1; i <= 20; i++ {
		cur := EaseEnter(float32(i) / 20)
		if cur < prev-1e-4 {
			t.Fatalf("EaseEnter must be monotonic: prev=%v cur=%v at step %d", prev, cur, i)
		}
		prev = cur
	}
}

func TestContentRevealDirectionInterruptReducedAndZeroFPS(t *testing.T) {
	// 1. 验证默认「清透」方案：零位移、高起手透明度 0.84、140ms 收敛至稳态 0fps。
	var clearRev *ContentReveal
	ttClear := ui.NewTester(func() {
		clearRev = NewContentReveal(RevealContent)
		ui.Box().Style(s.Width(200), s.Height(100), clearRev.Attr())
	}, 240, 140)
	ttClear.Frame()
	if clearRev.Alpha() != 1 || clearRev.OffsetY() != 0 || clearRev.Scale() != 1 || ttClear.Animating() {
		t.Fatalf("initial clear state must be settled 0fps: alpha=%v y=%v scale=%v anim=%v",
			clearRev.Alpha(), clearRev.OffsetY(), clearRev.Scale(), ttClear.Animating())
	}
	clearRev.Trigger(+1, false)
	if a0 := clearRev.Alpha(); a0 < 0.82 || a0 > 0.86 {
		t.Fatalf("default clear start alpha = %.3f, expected ~0.84", a0)
	}
	if y0 := clearRev.OffsetY(); y0 != 0 {
		t.Fatalf("default clear must keep zero Y offset, got %.2f", y0)
	}
	for range 12 {
		ttClear.Advance(16 * time.Millisecond)
	}
	if !clearRev.Settled() || ttClear.Animating() {
		t.Fatalf("default clear must settle to 0fps within 192ms: settled=%v anim=%v", clearRev.Settled(), ttClear.Animating())
	}

	// 2. 使用「轻息」方案显式夹具验证方向感知（±2 DIP）、单调无过冲、打断不跌暗与 ReduceMotion 瞬切。
	var rev *ContentReveal
	breatheSig := ui.NewSignal(Resolve(Preset(PresetBreathe), false))
	tt := ui.NewTester(func() {
		Bind(breatheSig)
		rev = NewContentReveal(RevealContent)
		ui.Box().Style(s.Width(200), s.Height(100), rev.Attr())
	}, 240, 140)
	tt.Frame()

	rev.Trigger(+1, false)
	if a0 := rev.Alpha(); a0 < 0.74 || a0 > 0.78 {
		t.Fatalf("breathe Trigger(+1) start alpha = %.3f, expected ~0.76", a0)
	}
	if y0 := rev.OffsetY(); y0 < 1.8 || y0 > 2.2 {
		t.Fatalf("breathe Trigger(+1) start Y = %.2f, expected +2.0", y0)
	}
	prevA := rev.Alpha()
	for frame := 1; frame <= 14; frame++ {
		tt.Advance(16 * time.Millisecond)
		a := rev.Alpha()
		if a < prevA-0.002 {
			t.Fatalf("alpha regressed at frame %d: prev=%.3f cur=%.3f", frame, prevA, a)
		}
		prevA = a
		if y := rev.OffsetY(); y < -0.05 {
			t.Fatalf("breathe must not overshoot below 0, got y=%.3f", y)
		}
	}
	if !rev.Settled() || tt.Animating() {
		t.Fatalf("converged ContentReveal must stop animating (0fps): settled=%v anim=%v y=%.3f", rev.Settled(), tt.Animating(), rev.OffsetY())
	}

	// 推进超过快速切页窗口后测试向上切回（dir=-1 → -2 DIP）与中途打断（不跌暗）。
	tt.Advance(120 * time.Millisecond)
	rev.Trigger(-1, false)
	if rev.OffsetY() > -1.8 {
		t.Fatalf("Trigger(-1) start Y = %.2f, expected -2.0", rev.OffsetY())
	}
	tt.Advance(96 * time.Millisecond)
	midAlpha := rev.Alpha()
	rev.Trigger(+1, false)
	if rev.Alpha() < midAlpha-0.01 {
		t.Fatalf("interrupted Trigger should not drop alpha below current %.3f, got %.3f", midAlpha, rev.Alpha())
	}

	// 3. 热切至「聚焦」方案并按容器尺寸触发中心安全缩放。
	breatheSig.Set(Resolve(Preset(PresetFocus), false))
	tt.Frame()
	tt.Advance(120 * time.Millisecond)
	rev.TriggerWithSize(+1, false, 800, 600)
	if rev.OffsetY() != 0 {
		t.Fatalf("focus must keep zero Y offset, got %.2f", rev.OffsetY())
	}
	if sc := rev.Scale(); sc < 0.99 || sc >= 1.0 {
		t.Fatalf("focus start scale expected ~0.995, got %.4f", sc)
	}

	// 4. ReduceMotion 瞬切零帧落定。
	rev.Trigger(+1, true)
	if rev.Alpha() != 1 || rev.OffsetY() != 0 || rev.Scale() != 1 || !rev.Settled() {
		t.Fatalf("reduced trigger must snap immediately: alpha=%v y=%v scale=%v settled=%v",
			rev.Alpha(), rev.OffsetY(), rev.Scale(), rev.Settled())
	}
}
