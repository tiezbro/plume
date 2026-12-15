package anim_test

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/anim"
	"plume/internal/ui/tokens/theme"
)

// TestT2DrawStreamTraceHotReduceMotion 验证 DrawStreamTrace 挂载后热切 ReduceMotion=true
// 立即停止动画帧循环，切回 false 后恢复。
func TestT2DrawStreamTraceHotReduceMotion(t *testing.T) {
	reducedSig := ui.NewSignal(false)
	arrivals := ui.NewSignalFunc([]anim.TextArrival{}, func(a, b []anim.TextArrival) bool { return len(a) == len(b) })

	tt := ui.NewTesterWith(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{
				Dark:     false,
				Accent:   theme.AccentBlue,
				Contrast: 0.5,
				Reduced:  reducedSig.Get(),
			}
		})
		theme.Bind(res)

		anim.DrawStreamTrace(arrivals, theme.AccentBlue, false)
	}, 120, 40, ui.TesterOptions{Now: time.Unix(1_000_000, 0)})
	defer tt.Close()

	arrivals.Set(anim.AppendTextArrival(nil, time.Unix(1_000_000, 0), 12))
	tt.Frame()
	if tt.Timers() == 0 && !tt.FrameRequested() {
		t.Fatalf("ReduceMotion=false 时 DrawStreamTrace 应挂起刷新时钟（Timers/FrameRequested）")
	}

	reducedSig.Set(true)
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if tt.Timers() != 0 || tt.FrameRequested() {
		t.Fatalf("挂载后热切 ReduceMotion=true 时 DrawStreamTrace 应停止一切帧刷新：timers=%d frameReq=%v", tt.Timers(), tt.FrameRequested())
	}

	reducedSig.Set(false)
	tt.Frame()
	if tt.Timers() == 0 && !tt.FrameRequested() {
		t.Fatalf("挂载后热切 ReduceMotion=false 时 DrawStreamTrace 应恢复刷新时钟")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("Untracked=%v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("StaticEffects=%v", se)
	}
}
