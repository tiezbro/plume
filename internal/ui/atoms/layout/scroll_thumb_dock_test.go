// scroll_thumb_dock_test.go 验证底部浮动控件变化时轨道、拖拽几何与右缘唤醒共用动态底缩。
package layout

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"plume/internal/ui/tokens/theme"
	"testing"
	"time"
)

func TestOverlayScrollbarDynamicDockInset(t *testing.T) {
	inset := ui.NewSignal(float32(120))
	st := ui.NewScrollState()
	var rt *overlayScrollbarRuntime
	var edge bool
	tt := ui.NewTester(func() {
		theme.With(testLayoutPalette(false), func() {
			ui.ScrollView().Style(s.Width(300), s.Height(400)).TrackScroll(st).Scrollbars(false).Children(func() { ui.Box().Style(s.Width(300), s.Height(1200)) })
			cfg := normalizeOverlayScrollbarSpec(OverlayScrollbarSpec{State: st, TopInset: 6, BottomInset: inset.Get, ViewHeight: func() float32 { return 400 }})
			rt = newOverlayScrollbarRuntime(ui.Current(), cfg, theme.Reader(), func() bool { return true })
		})
	}, 300, 400)
	defer tt.Close()
	tt.Frame()
	tt.Frame()
	for _, h := range []float32{120, 220, 160} {
		inset.Set(h)
		tt.Frame()
		m := rt.metrics.Peek()
		if m.trackH != 400-6-h {
			t.Fatalf("轨道未跟随底缩：inset=%.1f track=%.1f", h, m.trackH)
		}
		ph := nativeScrollPhysics{}
		opts := NativeScrollOptions{TopInset: 6, BottomInset: inset.Get}
		ph.handleEdgeHover(298, 400-h+2, st, 300, 400, opts)
		if ph.edgeHot {
			t.Fatal("浮动底栏右侧空白唤醒了滚动条")
		}
		edge = ph.handleEdgeHover(298, 400-h-2, st, 300, 400, opts)
		if !edge || !ph.edgeHot {
			t.Fatal("轨道范围内右缘应可唤醒")
		}
		rt.beginGrabDrag(ui.PointerEvent{Kind: ui.PointerPress, Window: ui.Point{Y: 20}})
		rt.updateGrabDrag(ui.PointerEvent{Kind: ui.PointerMove, Window: ui.Point{Y: 70}})
		tt.Frame()
		if d := rt.metrics.Peek(); d.thumbTop+d.thumbH > d.trackH+1 {
			t.Fatalf("拖拽滑块越过轨道：%+v", d)
		}
		rt.handleGrabPointer(ui.PointerEvent{Kind: ui.PointerRelease})
	}
	tt.Advance(time.Second)
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked=%v", u)
	}
	if e := tt.StaticEffects(); len(e) > 0 {
		t.Fatalf("static effects=%v", e)
	}
}
