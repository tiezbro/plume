package layout

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/theme"
)

func testLayoutPalette(reduced bool) theme.Palette {
	p := theme.Compute(true, theme.AccentBlue, 0.5)
	p.Reduced = reduced
	return p
}

func captureScrollDriver(t *testing.T, targetKey string) func() *scrollPhysicsDriver {
	t.Helper()
	var captured *scrollPhysicsDriver
	prev := onMountScrollPhysicsHook
	onMountScrollPhysicsHook = func(key string, drv *scrollPhysicsDriver) {
		if key == targetKey {
			captured = drv
		}
		if prev != nil {
			prev(key, drv)
		}
	}
	t.Cleanup(func() { onMountScrollPhysicsHook = prev })
	return func() *scrollPhysicsDriver { return captured }
}

func TestNativeScrollRubberbandBounceAndMomentumClamp(t *testing.T) {
	ph := &nativeScrollPhysics{}
	posY := float32(0)
	axis := stubScrollAxis(&posY, 600)
	t0 := time.Date(2026, 12, 5, 14, 0, 0, 0, time.UTC)

	// 1. 顶部手指下拉越界（Precise, Phase=ScrollMoved）：必须被消费并产生负向橡皮筋位移。
	took := ph.handleScroll(t0, ui.ScrollEvent{DY: -40, Precise: true, Phase: ui.ScrollMoved}, axis, 400, false, NativeScrollOptions{}, nil)
	if !took {
		t.Fatal("顶部触控板越界拉伸必须由物理层接管消费")
	}
	if ph.overVisual >= 0 || ph.overVisual <= -rubberbandDim(400) {
		t.Fatalf("顶部越界位移应为严格有界负值，got=%.2f", ph.overVisual)
	}
	if posY != 0 {
		t.Fatalf("越界拉伸绝不可将负数写入滚动偏移，got=%.2f", posY)
	}

	// 2. 拉伸中收到反向高速 Momentum：仅触发一次零初速度归零且反复推进绝不穿零过冲到对侧。
	ph.handleScroll(t0.Add(16*time.Millisecond), ui.ScrollEvent{DY: 300, Precise: true, Momentum: true}, axis, 400, false, NativeScrollOptions{}, nil)
	if !ph.bouncing || ph.overVel != 0 {
		t.Fatalf("拉伸中反向惯性应以零初速度平滑收拢，bouncing=%v vel=%.2f", ph.bouncing, ph.overVel)
	}
	ph.handleScroll(t0.Add(32*time.Millisecond), ui.ScrollEvent{DY: 300, Precise: true, Momentum: true}, axis, 400, false, NativeScrollOptions{}, nil)
	if ph.overVel != 0 {
		t.Fatalf("后续反向惯性不得覆写回弹初速度导致穿零过冲，got vel=%.2f", ph.overVel)
	}

	// 3. 反向推回超过零点后应无缝归零并开始滚动真实内容。
	ph.handleScroll(t0.Add(32*time.Millisecond), ui.ScrollEvent{DY: 200, Precise: true, Phase: ui.ScrollMoved}, axis, 400, false, NativeScrollOptions{}, nil)
	if ph.overVisual != 0 || posY <= 0 {
		t.Fatalf("反向拉回越过边界应归零橡皮筋并顺滑滚入内容：over=%.2f posY=%.2f", ph.overVisual, posY)
	}

	// 4. 中段触控板与外接鼠标滚轮均必须返回 false，100% 直通 MyGo 原生引擎，并在真机非冻结时钟（+500ns 漂移）下准确认领防外层劫持。
	posY = 200
	claim := &innerScrollClaim{}
	tMid := t0.Add(48 * time.Millisecond)
	evMid := ui.ScrollEvent{DY: 24, Precise: true, Phase: ui.ScrollMoved}
	if ph.handleScroll(tMid, evMid, axis, 400, false, NativeScrollOptions{}, claim) {
		t.Fatal("中段触控板滑动不得被拦截，必须直通原生滚动")
	}
	if !claim.matched(tMid.Add(500*time.Nanosecond), evMid) {
		t.Fatal("真机同事件 Pass 1 纳秒级时钟漂移（+500ns）下外层仍必须准确命中内层认领")
	}
	if claim.matched(tMid.Add(8*time.Millisecond), evMid) {
		t.Fatal("下一硬件帧（+8ms）绝不可误命中上一笔事件的认领")
	}
	tWheel := t0.Add(64 * time.Millisecond)
	evWheel := ui.ScrollEvent{DY: 60, Precise: false}
	if ph.handleScroll(tWheel, evWheel, axis, 400, false, NativeScrollOptions{}, claim) {
		t.Fatal("中段外接鼠标滚轮应交还 MyGo 原生增量 wheelGlide")
	}
	if !claim.matched(tWheel.Add(1200*time.Nanosecond), evWheel) {
		t.Fatal("中段外接鼠标滚轮在真机微秒漂移下同样应命中认领防止外层截胡")
	}

	// 5. 横向主导手势在底部边界也必须直接放行，绝不劫持横滚宽表格。
	posY = 600
	if ph.handleScroll(t0.Add(80*time.Millisecond), ui.ScrollEvent{DX: 40, DY: 8, Precise: true}, axis, 400, false, NativeScrollOptions{}, nil) {
		t.Fatal("横向主导斜滑手势必须放行，不得被竖向橡皮筋截胡")
	}

	// 6. 惯性撞底（ScrollEnded 后紧接 Momentum=true）：仅首次触发柔和回弹速度，后续同向惯性帧不重复累加。
	ph.handleScroll(t0.Add(88*time.Millisecond), ui.ScrollEvent{Precise: true, Phase: ui.ScrollEnded}, axis, 400, false, NativeScrollOptions{}, nil)
	ph.lastScrollVel = 1200
	ph.handleScroll(t0.Add(96*time.Millisecond), ui.ScrollEvent{DY: 20, Precise: true, Momentum: true}, axis, 400, false, NativeScrollOptions{}, nil)
	if !ph.bouncing || ph.overVel <= 0 {
		t.Fatalf("高速惯性撞底应触发柔和弹簧缓冲：bouncing=%v vel=%.2f", ph.bouncing, ph.overVel)
	}
	v1 := ph.overVel
	ph.handleScroll(t0.Add(112*time.Millisecond), ui.ScrollEvent{DY: 20, Precise: true, Momentum: true}, axis, 400, false, NativeScrollOptions{}, nil)
	if ph.overVel != v1 {
		t.Fatalf("后续惯性帧不得反复累加越界速度：v1=%.2f now=%.2f", v1, ph.overVel)
	}

	// 7. 临界阻尼弹簧收敛至 < 0.05，与渲染阈值一致无亚像素残留。
	x, v := float64(ph.overVisual), float64(ph.overVel)
	for range 50 {
		x, v = stepCriticallyDamped(x, v, bounceSpringOmega, 0.016)
	}
	if abs32(float32(x)) >= 0.05 {
		t.Fatalf("临界阻尼弹簧收敛后不应存在 >=0.05 的亚像素残留，got x=%.4f v=%.4f", x, v)
	}
}

func TestNativeScrollInterruptsScrollToAndProtectsInnerTextArea(t *testing.T) {
	// 1. ScrollTo 动画中途拨动外接鼠标滚轮应立即放行给 MyGo 原生打断 ScrollTo 滑行。
	st := ui.NewScrollState()
	p := testLayoutPalette(false)
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			NativeScroll("interrupt-demo", st, NativeScrollOptions{}, func() {
				for range 40 {
					ui.Box().Style(s.Width(s.Fill), s.Height(48))
				}
			})
		})
	}, 420, 320)
	tester.Frame()
	st.ScrollTo(0, 1200, ui.Animation{Duration: 400 * time.Millisecond, Ease: easeOut})
	tester.Frame()
	tester.Advance(80 * time.Millisecond)
	if !st.Scrolling() || st.Y() <= 10 {
		t.Fatalf("ScrollTo 中途应正在滑行且已离顶，scrolling=%v y=%.1f", st.Scrolling(), st.Y())
	}
	tester.Wheel(ui.Point{X: 200, Y: 160}, 0, -80, false, 0)
	if st.Scrolling() {
		t.Fatal("外接鼠标滚轮应立即打断正在进行的 ScrollTo 动画")
	}
	assertCleanReactive(t, tester)

	// 2. 嵌在 NativeScroll 内的受保护 TextAreaBase：
	// 在外层停在顶部时，对 TextArea 上下滚动应滚动 TextArea 自身，绝不被外层橡皮筋或外层滚轮抢走。
	outerSt := ui.NewScrollState()
	longText := ""
	for range 30 {
		longText += "inner textarea scrollable line\n"
	}
	textSig := ui.NewSignal(longText)
	testerTA := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			NativeScroll("outer-with-ta", outerSt, NativeScrollOptions{}, func() {
				ui.TextAreaBase(textSig).Key("inner-ta").Style(s.Width(s.Fill), s.Height(100))
				for range 30 {
					ui.Box().Style(s.Width(s.Fill), s.Height(40))
				}
			})
		})
	}, 420, 320)
	testerTA.Frame()
	testerTA.Wheel(ui.Point{X: 200, Y: 50}, 0, -80, false, 0)
	testerTA.Advance(200 * time.Millisecond)
	testerTA.Wheel(ui.Point{X: 200, Y: 50}, 0, 80, false, 0)
	testerTA.Advance(200 * time.Millisecond)
	if outerSt.Y() > 1 {
		t.Fatalf("光标在内嵌 TextArea 内上下滚动时外层容器不应被错误滚走，got outerSt.Y=%.1f", outerSt.Y())
	}
	assertCleanReactive(t, testerTA)
}

func TestNativeScrollAndOverlayScrollbarEndToEndFrames(t *testing.T) {
	st := ui.NewScrollState()
	p := testLayoutPalette(false)
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			NativeScroll("demo-native", st, NativeScrollOptions{}, func() {
				for range 40 {
					ui.Box().Style(s.Width(s.Fill), s.Height(48), s.Background(p.Card))
				}
			})
		})
	}, 420, 320)
	tester.Frame()
	if st.MaxY() <= 1000 {
		t.Fatalf("长内容容器 MaxY 应大于 1000，got=%.1f", st.MaxY())
	}

	// 外接鼠标向下滚动走 MyGo 原生增量滑行：中途递增、200ms 后平滑收敛到 120。
	tester.Wheel(ui.Point{X: 200, Y: 160}, 0, 120, false, 0)
	tester.Advance(48 * time.Millisecond)
	midY := st.Y()
	tester.Advance(200 * time.Millisecond)
	if midY <= 0 || midY >= 120 {
		t.Fatalf("原生平滑滚轮中途应处于过渡中 (0, 120)，midY=%.2f", midY)
	}
	if abs32(st.Y()-120) > 1.5 {
		t.Fatalf("原生平滑滚轮最终应收敛到 120，got=%.2f", st.Y())
	}
	assertCleanReactive(t, tester)

	// 减弱动态效果：关闭平滑与回弹，1 帧即直达目标。
	stRed := ui.NewScrollState()
	pRed := testLayoutPalette(true)
	testerRed := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(pRed.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			theme.With(pRed, func() {
				NativeScroll("demo-reduced", stRed, NativeScrollOptions{}, func() {
					for range 30 {
						ui.Box().Style(s.Width(s.Fill), s.Height(40))
					}
				})
			})
		})
	}, 420, 320)
	testerRed.Frame()
	testerRed.Wheel(ui.Point{X: 200, Y: 160}, 0, 80, false, 0)
	testerRed.Frame()
	if abs32(stRed.Y()-80) > 1 {
		t.Fatalf("减弱动态效果下滚轮应 1 帧直达 80，got=%.2f", stRed.Y())
	}
	assertCleanReactive(t, testerRed)
}

func TestNativeScrollMaxHeightCompactAndGuardNestedWithReduced(t *testing.T) {
	shortSt, longSt := ui.NewScrollState(), ui.NewScrollState()
	var shortWrap, longWrap ui.Element
	p := testLayoutPalette(false)
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			shortWrap = NativeScroll("compact-short", shortSt, NativeScrollOptions{MaxHeight: 200}, func() {
				ui.Box().Style(s.Width(s.Fill), s.Height(60))
			})
			longWrap = NativeScroll("compact-long", longSt, NativeScrollOptions{MaxHeight: 200}, func() {
				for range 12 {
					ui.Box().Style(s.Width(s.Fill), s.Height(40))
				}
			})
		})
	}, 420, 600)
	tester.Frame()
	shortH := shortWrap.Bounds().H
	longH := longWrap.Bounds().H
	if shortH < 55 || shortH > 65 {
		t.Fatalf("短内容 MaxHeight 容器应保持紧凑高度 ~60，got=%.1f", shortH)
	}
	if abs32(longH-200) > 1 {
		t.Fatalf("长内容 MaxHeight 容器应封顶 200，got=%.1f", longH)
	}
	assertCleanReactive(t, tester)

	// GuardNested 在 ReduceMotion=true 下也必须继续防穿透（同波惯性/连续推不穿透，停顿 >=220ms 放行）。
	ph := &nativeScrollPhysics{}
	posY := float32(200)
	axis := stubScrollAxis(&posY, 240)
	t0 := time.Date(2026, 12, 5, 14, 10, 0, 0, time.UTC)
	opts := NativeScrollOptions{GuardNested: true}
	claim := &innerScrollClaim{}

	ev1 := ui.ScrollEvent{DY: 50, Precise: true}
	if ph.handleScroll(t0, ev1, axis, 200, true, opts, claim) {
		t.Fatal("嵌套内层触控板可滚时应返回 false 走原生滚动并盖章认领")
	}
	if !claim.matched(t0, ev1) {
		t.Fatal("嵌套内层可滚时必须认领事件防止外层抢跑")
	}
	posY = 240
	if !ph.handleScroll(t0.Add(16*time.Millisecond), ui.ScrollEvent{DY: 30, Precise: true, Momentum: true}, axis, 200, true, opts, claim) {
		t.Fatal("ReduceMotion 下嵌套内层同波惯性撞底仍应被锁住，不得穿透外层")
	}
	if ph.handleScroll(t0.Add(260*time.Millisecond), ui.ScrollEvent{DY: 30, Precise: true}, axis, 200, true, opts, claim) {
		t.Fatal("停顿超过 220ms 后再次主动向下滚应放行给外层容器")
	}
}

func TestOverlayScrollbarHiddenPassThroughAndWakeDragPageClick(t *testing.T) {
	st := ui.NewScrollState()
	rightBtnClicks := 0
	p := testLayoutPalette(false)
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			NativeScroll("sb-demo", st, NativeScrollOptions{}, func() {
				for i := range 40 {
					row := ui.Row().Style(s.Width(s.Fill), s.Height(40))
					if i == 6 {
						row.Children(func() {
							ui.Spacer()
							btn := ui.ButtonBase().Key("edge-action-btn").Style(s.Width(28), s.Height(36)).Label("EdgeAction")
							btn.OnClick(func() {
								rightBtnClicks++
							})
						})
					}
				}
			})
		})
	}, 400, 300)
	tester.Frame()

	// 1. 滚动条初始不可见时，直接点击最右侧按钮 100% 透传不触发翻页。
	tester.ClickAt(ui.Point{X: 395, Y: 255})
	tester.Frame()
	if rightBtnClicks != 1 || st.Y() != 0 {
		t.Fatalf("不可见滚动条不得吞右侧点击或误翻页：clicks=%d st.Y=%.1f", rightBtnClicks, st.Y())
	}

	// 2. 指针移入最右缘唤醒滚动条并推进淡入（>12% 可见），验证仅绘制滑块、无轨道底槽背景，随后点击下方轨道平滑向下翻页。
	tester.MoveTo(ui.Point{X: 395, Y: 250})
	tester.Advance(64 * time.Millisecond)
	if img := tester.Image(); img != nil {
		off := img.PixOffset(395, 200)
		if img.Pix[off] != p.Shell.R || img.Pix[off+1] != p.Shell.G || img.Pix[off+2] != p.Shell.B {
			t.Fatalf("悬停右缘时滑块外轨道区不得绘制底槽背景：got=(%d,%d,%d) want=(%d,%d,%d)",
				img.Pix[off], img.Pix[off+1], img.Pix[off+2], p.Shell.R, p.Shell.G, p.Shell.B)
		}
		thumbOff := img.PixOffset(395, 20)
		if img.Pix[thumbOff] == p.Shell.R && img.Pix[thumbOff+1] == p.Shell.G && img.Pix[thumbOff+2] == p.Shell.B {
			t.Fatal("悬停右缘推进淡入后顶部滑块像素应清晰可见")
		}
	}
	tester.ClickAt(ui.Point{X: 395, Y: 250})
	for range 20 {
		tester.Advance(16 * time.Millisecond)
	}
	if st.Y() < 180 {
		t.Fatalf("唤醒并淡入可见后点击下方轨道应向下平滑翻页，got st.Y=%.1f", st.Y())
	}

	// 3. 拖动滑块应跟手移动且轨道空白区保持透明无底槽，松手后正确清态不粘滞。
	beforeDrag := st.Y()
	tester.MoveTo(ui.Point{X: 395, Y: 60})
	tester.Advance(48 * time.Millisecond)
	tester.Press(ui.Point{X: 395, Y: 60}, 0)
	tester.MoveTo(ui.Point{X: 395, Y: 160})
	tester.Frame()
	if img := tester.Image(); img != nil {
		off := img.PixOffset(395, 10)
		if img.Pix[off] != p.Shell.R || img.Pix[off+1] != p.Shell.G || img.Pix[off+2] != p.Shell.B {
			t.Fatalf("拖拽滑块时轨道空白区不得绘制底槽背景：got=(%d,%d,%d) want=(%d,%d,%d)",
				img.Pix[off], img.Pix[off+1], img.Pix[off+2], p.Shell.R, p.Shell.G, p.Shell.B)
		}
	}
	tester.Release(ui.Point{X: 395, Y: 160})
	tester.Frame()
	if st.Y() <= beforeDrag+100 {
		t.Fatalf("向下拖拽滚动块应明显增加滚动偏移：before=%.1f after=%.1f", beforeDrag, st.Y())
	}

	// 4. 移出热区并静止超过 800ms + 淡出时长，滚动条平滑隐身；随后在内容区内移动鼠标不应请求重绘，且直接点击右缘不误翻页。
	tester.MoveTo(ui.Point{X: 10, Y: 10})
	for range 80 {
		tester.Advance(16 * time.Millisecond)
	}
	tester.MoveTo(ui.Point{X: 120, Y: 120})
	tester.MoveTo(ui.Point{X: 140, Y: 150})
	if tester.FrameRequested() {
		t.Fatal("滚动条淡出后在内容区移动鼠标不得触发任何额外重绘帧请求")
	}
	settledY := st.Y()
	tester.ClickAt(ui.Point{X: 395, Y: 20})
	tester.Advance(250 * time.Millisecond)
	if abs32(st.Y()-settledY) > 1 {
		t.Fatalf("淡出隐藏后直接点击右缘不得误触发翻页：settled=%.1f now=%.1f", settledY, st.Y())
	}
	assertCleanReactive(t, tester)
}

func TestNativeScrollNoSecondaryBounceFromTailMomentum(t *testing.T) {
	st := ui.NewScrollState()
	getDrv := captureScrollDriver(t, "tail-momentum")
	p := testLayoutPalette(false)
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			NativeScroll("tail-momentum", st, NativeScrollOptions{}, func() {
				for range 30 {
					ui.Box().Style(s.Width(s.Fill), s.Height(48))
				}
			})
		})
	}, 420, 320)
	tester.Frame()
	drv := getDrv()
	if drv == nil {
		t.Fatal("未捕获到物理驱动器")
	}

	// 模拟高速向上甩动触发顶部首次惯性回弹，推进 650ms 使其完全归零静止。
	now := drv.c.Now()
	drv.ph.handleScroll(now, ui.ScrollEvent{Precise: true, Phase: ui.ScrollEnded}, drv.axis, 320, false, NativeScrollOptions{}, nil)
	drv.ph.lastScrollVel = -1400
	drv.ph.handleScroll(now, ui.ScrollEvent{DY: -24, Precise: true, Momentum: true}, drv.axis, 320, false, NativeScrollOptions{}, nil)
	drv.afterScroll(now)
	tester.Frame()
	tester.Advance(650 * time.Millisecond)
	if drv.ph.bouncing || abs32(drv.ph.overVisual) > 0.01 || drv.overSig.Peek() != 0 {
		t.Fatalf("首次惯性回弹在 650ms 后应已彻底归零静止：bouncing=%v over=%.3f sig=%.3f", drv.ph.bouncing, drv.ph.overVisual, drv.overSig.Peek())
	}

	// 静置 160ms 后，同一波尚未结束的 macOS AppKit 尾部惯性帧到达：绝不可再次触发二次弹飞！
	tester.Advance(160 * time.Millisecond)
	now2 := drv.c.Now()
	drv.ph.handleScroll(now2, ui.ScrollEvent{DY: -4, Precise: true, Momentum: true}, drv.axis, 320, false, NativeScrollOptions{}, nil)
	drv.afterScroll(now2)
	tester.Frame()
	tester.Advance(8 * time.Millisecond)
	if drv.ph.bouncing || abs32(drv.ph.overVisual) > 0.01 {
		t.Fatalf("滚动结束后的同波尾部惯性绝不可再次触发二次弹飞：bouncing=%v over=%.3f vel=%.2f", drv.ph.bouncing, drv.ph.overVisual, drv.ph.overVel)
	}
	assertCleanReactive(t, tester)
}

func TestNativeScrollFirstBounceFrameNo50msTeleport(t *testing.T) {
	st := ui.NewScrollState()
	getDrv := captureScrollDriver(t, "no-teleport")
	p := testLayoutPalette(false)
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			NativeScroll("no-teleport", st, NativeScrollOptions{}, func() {
				for range 30 {
					ui.Box().Style(s.Width(s.Fill), s.Height(48))
				}
			})
		})
	}, 420, 320)
	tester.Frame()
	drv := getDrv()

	// 先静止 2 秒模拟用户停留阅读后再快速甩动撞顶。
	tester.Advance(2 * time.Second)
	now := drv.c.Now()
	drv.ph.handleScroll(now, ui.ScrollEvent{Precise: true, Phase: ui.ScrollEnded}, drv.axis, 320, false, NativeScrollOptions{}, nil)
	drv.ph.lastScrollVel = -1400
	drv.ph.handleScroll(now, ui.ScrollEvent{DY: -22, Precise: true, Momentum: true}, drv.axis, 320, false, NativeScrollOptions{}, nil)
	drv.afterScroll(now)

	// 触发首帧与下一 60Hz VSync 帧：第 1 帧绝不可吃掉 50ms 一步瞬移至峰值后卡死。
	tester.Frame()
	frame1 := abs32(drv.ph.overVisual)
	tester.Frame()
	frame2 := abs32(drv.ph.overVisual)
	if frame1 > 7.5 {
		t.Fatalf("静止后撞边第 1 帧不应瞬移超过 7.5 DIP，got=%.2f（疑似使用了旧 lastStepAt 的 50ms dt）", frame1)
	}
	if frame2 <= frame1+1.0 {
		t.Fatalf("撞边前两帧应平滑加速探出而非首帧跳顶后次帧僵停：frame1=%.2f frame2=%.2f", frame1, frame2)
	}
	if q := quantizeOverscroll(0.35); q != 0 {
		t.Fatalf("小于 0.4 DIP 的亚像素残留必须量化归零，got=%.3f", q)
	}
	if q := quantizeOverscroll(-3.72); q != -3.5 {
		t.Fatalf("越界偏移必须对齐至 0.5 DIP Retina 2x 物理像素网格，got=%.3f", q)
	}
	assertCleanReactive(t, tester)
}

func TestNativeScrollCleanStopNoSubpixelJitterTail(t *testing.T) {
	st := ui.NewScrollState()
	getDrv := captureScrollDriver(t, "clean-stop")
	p := testLayoutPalette(false)
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			NativeScroll("clean-stop", st, NativeScrollOptions{}, func() {
				for range 30 {
					ui.Box().Style(s.Width(s.Fill), s.Height(48))
				}
			})
		})
	}, 420, 320)
	tester.Frame()
	drv := getDrv()

	now := drv.c.Now()
	drv.ph.handleScroll(now, ui.ScrollEvent{Precise: true, Phase: ui.ScrollEnded}, drv.axis, 320, false, NativeScrollOptions{}, nil)
	drv.ph.lastScrollVel = -1400
	drv.ph.handleScroll(now, ui.ScrollEvent{DY: -20, Precise: true, Momentum: true}, drv.axis, 320, false, NativeScrollOptions{}, nil)
	drv.afterScroll(now)
	tester.Frame()

	// 370ms 内必须干脆收敛归零，杜绝 240-440ms 亚像素长尾微颤。
	tester.Advance(368 * time.Millisecond)
	if drv.ph.bouncing || abs32(drv.ph.overVisual) > 0 || drv.overSig.Peek() != 0 {
		t.Fatalf("惯性回弹应在 370ms 内干脆归零，不得拖尾微颤：bouncing=%v over=%.4f vel=%.2f", drv.ph.bouncing, drv.ph.overVisual, drv.ph.overVel)
	}
	assertCleanReactive(t, tester)
}

func TestNativeScrollDiscreteWheelBoundaryZeroJitter(t *testing.T) {
	ph := &nativeScrollPhysics{}
	posY := float32(0)
	axis := stubScrollAxis(&posY, 600)
	t0 := time.Date(2026, 12, 5, 15, 0, 0, 0, time.UTC)

	for i := range 4 {
		took := ph.handleScroll(t0.Add(time.Duration(i*30)*time.Millisecond), ui.ScrollEvent{DY: -40, Precise: false}, axis, 400, false, NativeScrollOptions{}, nil)
		if took || ph.bouncing || ph.overVisual != 0 || ph.overVel != 0 {
			t.Fatalf("外接鼠标滚轮在顶部边界不得触发抽搐弹跳：took=%v bouncing=%v over=%.2f vel=%.2f", took, ph.bouncing, ph.overVisual, ph.overVel)
		}
	}
	posY = 600
	took := ph.handleScroll(t0.Add(200*time.Millisecond), ui.ScrollEvent{DY: 40, Precise: false}, axis, 400, false, NativeScrollOptions{}, nil)
	if took || ph.bouncing || ph.overVisual != 0 || ph.overVel != 0 {
		t.Fatalf("外接鼠标滚轮在底部边界不得触发抽搐弹跳：took=%v bouncing=%v over=%.2f vel=%.2f", took, ph.bouncing, ph.overVisual, ph.overVel)
	}
}

func TestNativeScrollRubberbandSmoothAsymptoteAndExactCatch(t *testing.T) {
	ph := &nativeScrollPhysics{}
	posY := float32(0)
	axis := stubScrollAxis(&posY, 800)
	t0 := time.Date(2026, 12, 5, 15, 10, 0, 0, time.UTC)

	// 1. 连续大幅下拉必须保持平滑渐近单调递增（绝无硬墙撞死突然水平截断）。
	prev := float32(0)
	for i := range 12 {
		ph.handleScroll(t0.Add(time.Duration(i*12)*time.Millisecond), ui.ScrollEvent{DY: -45, Precise: true, Phase: ui.ScrollMoved}, axis, 780, false, NativeScrollOptions{}, nil)
		cur := abs32(ph.overVisual)
		if cur <= prev {
			t.Fatalf("橡皮筋拉伸第 %d 步撞死硬墙不再渐近递增：prev=%.3f cur=%.3f", i, prev, cur)
		}
		prev = cur
	}

	// 2. 回弹途中手指重新接管：必须使用精确逆映射无瞬移跳变。
	ph.bouncing = true
	ph.overVisual = -48
	ph.overVel = 120
	beforeCatch := ph.overVisual
	ph.handleScroll(t0.Add(260*time.Millisecond), ui.ScrollEvent{DY: -0.2, Precise: true, Phase: ui.ScrollMoved}, axis, 780, false, NativeScrollOptions{}, nil)
	if diff := abs32(ph.overVisual - beforeCatch); diff > 1.0 {
		t.Fatalf("回弹途中手指重新接管发生瞬移跳变：before=%.2f after=%.2f diff=%.2f", beforeCatch, ph.overVisual, diff)
	}

	// 3. 松手后 48ms 内必须及时启动回弹，不再僵死悬空 75ms。
	stLive := ui.NewScrollState()
	getDrv := captureScrollDriver(t, "quick-release")
	p := testLayoutPalette(false)
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			NativeScroll("quick-release", stLive, NativeScrollOptions{}, func() {
				for range 30 {
					ui.Box().Style(s.Width(s.Fill), s.Height(48))
				}
			})
		})
	}, 420, 320)
	tester.Frame()
	drvLive := getDrv()
	tester.SendScroll(ui.Point{X: 200, Y: 160}, ui.ScrollEvent{DY: -60, Precise: true, Phase: ui.ScrollMoved})
	tester.Frame()
	if abs32(drvLive.ph.overVisual) < 5 {
		t.Fatalf("顶部手指下拉应产生有效橡皮筋拉伸，got=%.2f", drvLive.ph.overVisual)
	}
	tester.Advance(48 * time.Millisecond)
	if !drvLive.ph.bouncing {
		t.Fatalf("松手停顿 48ms 后应已启动平滑回弹而非僵死悬空 75ms：over=%.2f", drvLive.ph.overVisual)
	}
	assertCleanReactive(t, tester)
}

func TestNativeScrollSameVSyncArriveBoundaryThenBounceNotKilled(t *testing.T) {
	st := ui.NewScrollState()
	getDrv := captureScrollDriver(t, "same-vsync-hit")
	p := testLayoutPalette(false)
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			NativeScroll("same-vsync-hit", st, NativeScrollOptions{}, func() {
				for range 30 {
					ui.Box().Style(s.Width(s.Fill), s.Height(48))
				}
			})
		})
	}, 420, 320)
	tester.Frame()
	st.ScrollTo(0, 30)
	tester.Frame()
	drv := getDrv()
	if drv.ph.lastY != 30 {
		t.Fatalf("前置应停在 st.Y=30，got lastY=%.1f", drv.ph.lastY)
	}

	// 模拟 60Hz VSync 间隔内连续到达两笔触控板惯性事件：
	// 事件 1 将容器从 30 滑到 0（未运行 Frame，ph.lastY 仍为 30）；
	// 事件 2 紧接在 y == 0 处撞顶启动惯性回弹；随后 Frame N+1 同步 st.Y()==0 时绝不可误杀回弹！
	now := drv.c.Now()
	zeroY := float32(0)
	drv.ph.handleScroll(now, ui.ScrollEvent{Precise: true, Phase: ui.ScrollEnded}, stubScrollAxis(&zeroY, st.MaxY()), 320, false, NativeScrollOptions{}, nil)
	drv.ph.lastScrollVel = -1400
	st.ScrollTo(0, 0)
	drv.ph.handleScroll(now, ui.ScrollEvent{DY: -24, Precise: true, Momentum: true}, stubScrollAxis(&zeroY, st.MaxY()), 320, false, NativeScrollOptions{}, nil)
	drv.afterScroll(now)
	tester.Frame()
	if !drv.ph.bouncing || abs32(drv.ph.overVisual) < 2 {
		t.Fatalf("同 VSync 滑抵边界并紧接撞顶回弹绝不可被步进误杀：bouncing=%v over=%.2f", drv.ph.bouncing, drv.ph.overVisual)
	}
	assertCleanReactive(t, tester)

	// 场景 B：刚轻压过顶部边界（-1.2 DIP）紧接着同向高速惯性甩出，应注入惯性柔和探出而非生硬刹停。
	ph2 := &nativeScrollPhysics{}
	pos2 := float32(0)
	axis2 := stubScrollAxis(&pos2, 600)
	t0 := time.Date(2026, 12, 5, 16, 0, 0, 0, time.UTC)
	ph2.lastScrollVel = -1600
	ph2.handleScroll(t0, ui.ScrollEvent{DY: -1.2, Precise: true, Phase: ui.ScrollMoved}, axis2, 400, false, NativeScrollOptions{}, nil)
	ph2.handleScroll(t0.Add(10*time.Millisecond), ui.ScrollEvent{DY: -28, Precise: true, Momentum: true}, axis2, 400, false, NativeScrollOptions{}, nil)
	if !ph2.bouncing || ph2.overVel > -200 {
		t.Fatalf("刚压过顶边紧接高速同向惯性应注入柔和初速度，不应零速刹停：bouncing=%v vel=%.2f", ph2.bouncing, ph2.overVel)
	}

	// 场景 C：刚触发顶部 startBounce 但尚未 step（overVisual==0）时，同 VSync 手指反向向下滑，
	// 必须清理弹簧并落穿返回 false 正常滚入内容，绝不可在顶边反向拉出底边橡皮筋。
	ph3 := &nativeScrollPhysics{}
	ph3.startBounce(-800)
	tookRev := ph3.handleScroll(t0.Add(20*time.Millisecond), ui.ScrollEvent{DY: 20, Precise: true, Phase: ui.ScrollMoved}, axis2, 400, false, NativeScrollOptions{}, nil)
	if tookRev || ph3.bouncing || ph3.overVisual != 0 || ph3.overRaw != 0 {
		t.Fatalf("刚起步零位移回弹时手指反向滑入必须直接放行滚内容：took=%v bouncing=%v over=%.2f raw=%.2f", tookRev, ph3.bouncing, ph3.overVisual, ph3.overRaw)
	}
}
