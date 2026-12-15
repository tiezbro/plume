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
	var rev *ContentReveal
	tt := ui.NewTester(func() {
		rev = NewContentReveal(RevealContent)
		ui.Box().Style(s.Width(200), s.Height(100), rev.Attr())
	}, 240, 140)

	// 首次挂载稳态静止、0fps。
	if rev.Alpha() != 1 || rev.OffsetY() != 0 || tt.Animating() {
		t.Fatalf("initial state must be settled 0fps: alpha=%v y=%v animating=%v", rev.Alpha(), rev.OffsetY(), tt.Animating())
	}

	// 向下切入：dir=+1 从 +6px 微升至 0，透明度从 0.28 单调升至 1.0 且在 224ms 内收敛 >= 0.99。
	rev.Trigger(+1, false)
	if a0 := rev.Alpha(); a0 < 0.25 || a0 > 0.35 {
		t.Fatalf("Trigger(+1) start alpha = %.3f, expected ~0.28", a0)
	}
	if y0 := rev.OffsetY(); y0 < 5.5 || y0 > 6.5 {
		t.Fatalf("Trigger(+1) start Y = %.2f, expected +6.0", y0)
	}
	prevA := rev.Alpha()
	for frame := 1; frame <= 14; frame++ {
		tt.Advance(16 * time.Millisecond)
		a := rev.Alpha()
		if a < prevA-0.002 {
			t.Fatalf("alpha regressed at frame %d: prev=%.3f cur=%.3f", frame, prevA, a)
		}
		prevA = a
	}
	if rev.Alpha() < 0.99 {
		t.Fatalf("224ms 后 Opacity 应收敛 >= 0.99，got=%.3f", rev.Alpha())
	}
	// 再推进至弹簧完全静默，确认 0fps 停钟且无过冲（OffsetY 不应穿过 0 变负）。
	for range 20 {
		tt.Advance(16 * time.Millisecond)
		if y := rev.OffsetY(); y < -0.1 {
			t.Fatalf("zero-bounce spring must not overshoot below 0, got y=%.3f", y)
		}
	}
	if !rev.Settled() || tt.Animating() {
		t.Fatalf("converged ContentReveal must stop animating (0fps): settled=%v anim=%v y=%.3f", rev.Settled(), tt.Animating(), rev.OffsetY())
	}

	// 向上切回 + 中途高速打断：dir=-1 从 -6px 落定至 0。
	rev.Trigger(-1, false)
	if rev.OffsetY() > -5.5 {
		t.Fatalf("Trigger(-1) start Y = %.2f, expected -6.0", rev.OffsetY())
	}
	tt.Advance(32 * time.Millisecond)
	rev.Trigger(+1, false)
	if rev.OffsetY() < 5.5 {
		t.Fatalf("interrupted Trigger(+1) should immediately restart from +6.0, got %.2f", rev.OffsetY())
	}

	// ReduceMotion 瞬切零帧落定。
	rev.Trigger(+1, true)
	if rev.Alpha() != 1 || rev.OffsetY() != 0 || !rev.Settled() {
		t.Fatalf("reduced trigger must snap immediately: alpha=%v y=%v settled=%v", rev.Alpha(), rev.OffsetY(), rev.Settled())
	}
}
