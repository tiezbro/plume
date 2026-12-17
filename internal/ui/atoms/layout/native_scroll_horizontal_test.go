package layout

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestNativeScrollSmoothMouseZeroBounceVerticalAndHorizontal(t *testing.T) {
	// 平滑滚轮鼠标（Logi Options+ / Mos / LinearMouse）Precise=true 但 Phase=ScrollNoPhase、Momentum=false。
	t0 := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)

	// 1. 竖向滚动：平滑滚轮鼠标在顶边/底边绝不触发回弹；中段保留直通原生滚动。
	vph := &nativeScrollPhysics{}
	vpos := float32(0)
	vaxis := stubScrollAxis(&vpos, 800)
	for i := range 5 {
		took := vph.handleScroll(t0.Add(time.Duration(i*12)*time.Millisecond), ui.ScrollEvent{DY: -24, Precise: true}, vaxis, 420, false, NativeScrollOptions{}, nil)
		if took || vph.bouncing || vph.overVisual != 0 || vph.overRaw != 0 {
			t.Fatalf("平滑滚轮鼠标在竖向顶边不得触发橡皮筋回弹：took=%v bouncing=%v over=%.2f raw=%.2f", took, vph.bouncing, vph.overVisual, vph.overRaw)
		}
	}
	vpos = 800
	tookBot := vph.handleScroll(t0.Add(100*time.Millisecond), ui.ScrollEvent{DY: 28, Precise: true}, vaxis, 420, false, NativeScrollOptions{}, nil)
	if tookBot || vph.bouncing || vph.overVisual != 0 {
		t.Fatalf("平滑滚轮鼠标在竖向底边不得触发橡皮筋回弹：took=%v bouncing=%v over=%.2f", tookBot, vph.bouncing, vph.overVisual)
	}
	vpos = 200
	claim := &innerScrollClaim{}
	tMid := t0.Add(120 * time.Millisecond)
	evMid := ui.ScrollEvent{DY: 18, Precise: true}
	if vph.handleScroll(tMid, evMid, vaxis, 420, false, NativeScrollOptions{}, claim) {
		t.Fatal("平滑滚轮鼠标在竖向中段必须直通 MyGo 原生像素滚动")
	}
	if !claim.matched(tMid, evMid) {
		t.Fatal("平滑滚轮鼠标在竖向中段应认领事件防止外层抢跑")
	}

	// 2. 横向滚动：平滑滚轮鼠标（侧滚轮/驱动横滚）与 Shift+鼠标滚轮在左右边界均零回弹。
	hph := &nativeScrollPhysics{}
	hpos := float32(0)
	haxis := stubScrollAxis(&hpos, 600)
	tookLeft := hph.handleHorizontalScroll(t0.Add(140*time.Millisecond), ui.ScrollEvent{DX: -22, Precise: true}, haxis, 360, false, false, nil)
	if tookLeft || hph.bouncing || hph.overVisual != 0 || hph.overRaw != 0 {
		t.Fatalf("平滑滚轮鼠标在横向左端不得触发回弹：took=%v bouncing=%v over=%.2f", tookLeft, hph.bouncing, hph.overVisual)
	}
	hpos = 600
	tookRight := hph.handleHorizontalScroll(t0.Add(160*time.Millisecond), ui.ScrollEvent{DX: 22, Precise: true}, haxis, 360, false, false, nil)
	if tookRight || hph.bouncing || hph.overVisual != 0 || hph.overRaw != 0 {
		t.Fatalf("平滑滚轮鼠标在横向右端不得触发回弹：took=%v bouncing=%v over=%.2f", tookRight, hph.bouncing, hph.overVisual)
	}
	// Shift + 鼠标滚轮横滚同样零回弹且可立即打断已有残余触控板横向回弹。
	hph.overVisual = 18
	hph.bouncing = true
	tookShift := hph.handleHorizontalScroll(t0.Add(180*time.Millisecond), ui.ScrollEvent{DY: 40, Mods: ui.Shift, Precise: false}, haxis, 360, false, false, nil)
	if tookShift || hph.bouncing || hph.overVisual != 0 {
		t.Fatalf("Shift+鼠标滚轮横滚应打断残余横向回弹且不触发新回弹：took=%v bouncing=%v over=%.2f", tookShift, hph.bouncing, hph.overVisual)
	}
}

func TestNativeScrollFakeMomentumWithoutRealTouchZeroBounce(t *testing.T) {
	ph := &nativeScrollPhysics{lastScrollVel: -1500}
	posY := float32(0)
	axis := stubScrollAxis(&posY, 600)
	t0 := time.Date(2026, 12, 7, 15, 5, 0, 0, time.UTC)

	took := ph.handleScroll(t0, ui.ScrollEvent{DY: -30, Precise: true, Momentum: true}, axis, 400, false, NativeScrollOptions{}, nil)
	if took || ph.bouncing || ph.overVisual != 0 {
		t.Fatalf("未经真实手指触摸却仅伪造 Momentum 的驱动不得触发回弹：took=%v bouncing=%v over=%.2f", took, ph.bouncing, ph.overVisual)
	}
}

func TestNativeScrollTrackpadImmediateEndedBounceAndMomentumHandoff(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 15, 10, 0, 0, time.UTC)

	// 场景 A：触控板停顿轻抬手（DX=0, DY=0, Phase=ScrollEnded）无需等待 40ms，0ms 立即启弹。
	phA := &nativeScrollPhysics{}
	posA := float32(0)
	axisA := stubScrollAxis(&posA, 600)
	if !phA.handleScroll(t0, ui.ScrollEvent{DY: -36, Precise: true, Phase: ui.ScrollMoved}, axisA, 400, false, NativeScrollOptions{}, nil) {
		t.Fatal("触控板顶边下拉应产生橡皮筋拉伸")
	}
	if phA.bouncing || phA.overVisual >= 0 {
		t.Fatalf("手指仍在板上时不应开始回弹且应有负向拉伸：bouncing=%v over=%.2f", phA.bouncing, phA.overVisual)
	}
	if !phA.handleScroll(t0.Add(12*time.Millisecond), ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollEnded}, axisA, 400, false, NativeScrollOptions{}, nil) {
		t.Fatal("触控板 ScrollEnded 抬手事件应立即消费以触发 0ms 回弹重绘帧")
	}
	if !phA.bouncing || phA.overVel != 0 {
		t.Fatalf("触控板抬手后应 0ms 启动回弹：bouncing=%v vel=%.2f", phA.bouncing, phA.overVel)
	}

	// 场景 B：快速甩手抬起（ScrollEnded 后 8ms 紧接同向 Momentum），必须完整保留柔和惯性初速度。
	phB := &nativeScrollPhysics{lastScrollVel: -1500}
	posB := float32(0)
	axisB := stubScrollAxis(&posB, 600)
	phB.handleScroll(t0, ui.ScrollEvent{DY: -12, Precise: true, Phase: ui.ScrollMoved}, axisB, 400, false, NativeScrollOptions{}, nil)
	phB.handleScroll(t0.Add(4*time.Millisecond), ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollEnded}, axisB, 400, false, NativeScrollOptions{}, nil)
	phB.handleScroll(t0.Add(12*time.Millisecond), ui.ScrollEvent{DY: -26, Precise: true, Momentum: true}, axisB, 400, false, NativeScrollOptions{}, nil)
	if !phB.bouncing || phB.overVel >= -150 {
		t.Fatalf("ScrollEnded 后 8ms 紧接同向惯性应保留柔和撞边动量而非被归零按死：bouncing=%v vel=%.2f", phB.bouncing, phB.overVel)
	}
}

func TestNativeScrollHorizontalTrackpadBounceAndMouseZeroBounceEndToEnd(t *testing.T) {
	hst := ui.NewScrollState()
	var overX ui.Reader[float32]
	p := testLayoutPalette(false)
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			sc := ui.ScrollView().Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.Width(s.Fill), s.Height(80)).Key("h-demo").TrackScroll(hst).Scrollbars(false)
			overX = AttachNativeHorizontalPhysics(sc, hst, NativeScrollHorizontalOptions{})
			sc.Children(func() {
				row := ui.Row().Key("h-demo-body").Style(
					s.NoShrink(true),
					ui.LivePose(func() s.Transform {
						ox := overX.Get()
						if ox == 0 {
							return s.Transform{}
						}
						return s.Transform{X: -ox}
					}),
				)
				row.Children(func() {
					ui.Box().Style(s.Width(1200), s.Height(60), s.Background(p.Card))
				})
			})
		})
	}, 360, 120)
	tester.Frame()
	if hst.MaxX() < 700 {
		t.Fatalf("横向溢出容器 MaxX 应 > 700，got=%.1f", hst.MaxX())
	}

	// 1. 触控板双指在左端向左拉越界：产生负向橡皮筋且不污染 ScrollState.X，抬手后干净归零。
	for range 3 {
		tester.SendScroll(ui.Point{X: 180, Y: 40}, ui.ScrollEvent{DX: -35, Precise: true, Phase: ui.ScrollMoved})
		tester.Advance(16 * time.Millisecond)
	}
	if hst.X() != 0 {
		t.Fatalf("横向橡皮筋拉伸绝不可污染 ScrollState.X，got=%.2f", hst.X())
	}
	if overX.Peek() >= -5 {
		t.Fatalf("触控板左端越界应产生有效负向横向橡皮筋位移，got=%.2f", overX.Peek())
	}
	tester.SendScroll(ui.Point{X: 180, Y: 40}, ui.ScrollEvent{Precise: true, Phase: ui.ScrollEnded})
	tester.Advance(700 * time.Millisecond)
	if overX.Peek() != 0 {
		t.Fatalf("触控板横向回弹收敛后应彻底归零，got=%.2f", overX.Peek())
	}

	// 2. 切换为平滑滚轮鼠标（Precise=true, Phase=ScrollNoPhase）在左端越界滚：严格 0px 回弹。
	for range 4 {
		tester.Scroll(ui.Point{X: 180, Y: 40}, -40, 0)
		tester.Advance(16 * time.Millisecond)
	}
	if overX.Peek() != 0 {
		t.Fatalf("平滑滚轮鼠标在横向左端绝不可产生回弹，got=%.2f", overX.Peek())
	}

	// 3. 传统鼠标横向滚动中段正常推进，滚到右端贴边同样 0px 回弹。
	tester.Wheel(ui.Point{X: 180, Y: 40}, 120, 0, false, 0)
	tester.Advance(220 * time.Millisecond)
	if hst.X() < 100 {
		t.Fatalf("鼠标横向滚动中段应正常推进，got X=%.2f", hst.X())
	}
	hst.ScrollTo(hst.MaxX(), 0)
	tester.Frame()
	tester.Wheel(ui.Point{X: 180, Y: 40}, 120, 0, false, 0)
	tester.Advance(48 * time.Millisecond)
	if overX.Peek() != 0 {
		t.Fatalf("鼠标横向滚动在右端抵边绝不可产生回弹，got=%.2f", overX.Peek())
	}
	assertCleanReactive(t, tester)
}
