// lightbox_test.go 回归验证 Satin 标杆级图片灯箱分子全部契约：
//  1. 320ms SatinOpen 原位展开与 260ms SatinBack 原位回飞时长与单调非弹性曲线；
//  2. 放大/平移态触发关闭时先 220ms SatinInOut 平滑回正至 1× 再同帧无缝衔接 260ms SatinBack 回飞；
//  3. 展开中途折返从实时插值姿态反向回飞，绝不跳回起点；
//  4. seenPart 滚动容器裁切计算与完全滚出视口降级原地淡出；
//  5. 单击图片本体切换缩放（1×→2×、放大/平移态回正 1×）且绝不关闭，单击暗幕原位关闭，
//     放大态拖拽平移不误关，同帧显隐零白闪与 ReduceMotion 瞬切。
package lightbox

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

func makeSolidTestBitmap(t *testing.T, w, h int, col color.RGBA) ui.ImageSource {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, col)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	bmp, err := ui.DecodeImage(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return bmp
}

func TestFlightControllerSatinOpenBackResetAndMidReverse(t *testing.T) {
	t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	origin := Origin{Rect: ui.Rect{X: 40, Y: 480, W: 120, H: 90}, Radius: 10}
	rest := ui.Rect{X: 160, Y: 80, W: 640, H: 480}

	// 1. 320ms SatinOpen 展开（双帧预热后起算，非弹性单调逼近目标）。
	var fc FlightController
	fc.StartOpen(t0, origin, false)
	fc.SetTarget(rest, 14)

	// 首帧 Sample 仍为起点，次帧 t1 定锚起跑。
	p0, bg0, moving0, _, ok0 := fc.Sample(t0)
	if !ok0 || !moving0 || math.Abs(float64(p0.Rect.W-120)) > 0.5 || bg0 != 0 {
		t.Fatalf("首帧预热应停在起点：pose=%+v bg=%.3f moving=%v ok=%v", p0, bg0, moving0, ok0)
	}
	tStart := t0.Add(16 * time.Millisecond)
	_, _, _, _, _ = fc.Sample(tStart) // 定锚

	pMid, bgMid, movingMid, _, okMid := fc.Sample(tStart.Add(160 * time.Millisecond))
	if !okMid || !movingMid || pMid.Rect.W <= 300 || pMid.Rect.W >= 640 || bgMid <= 0.4 {
		t.Fatalf("展开中段（160ms / 320ms SatinOpen）应大幅推进且无越界回弹：pose=%+v bg=%.3f", pMid, bgMid)
	}
	pEnd, bgEnd, movingEnd, _, _ := fc.Sample(tStart.Add(motion.DurationLightboxOpen))
	if movingEnd || fc.Phase != PhaseSettled || math.Abs(float64(pEnd.Rect.W-640)) > 0.5 || bgEnd != 1 {
		t.Fatalf("320ms 后应精确落定 PhaseSettled：phase=%v pose=%+v bg=%.3f", fc.Phase, pEnd, bgEnd)
	}

	// 2. 放大态关闭：先 220ms SatinInOut 回正至 1×，到点同帧无缝转入 260ms SatinBack 原位回飞。
	tClose := tStart.Add(500 * time.Millisecond)
	fc.StartClose(tClose, rest, 14, 2.0, 90, -50, origin, false)
	if fc.Phase != PhaseResetting {
		t.Fatalf("放大/平移态关闭必须先进入 PhaseResetting，实际=%v", fc.Phase)
	}
	pResetMid, _, movingR, finR, _ := fc.Sample(tClose.Add(110 * time.Millisecond))
	if !movingR || finR || pResetMid.Rect.W <= 640 || pResetMid.Rect.W >= 1280 {
		t.Fatalf("回正中段（110ms / 220ms）尺寸应平滑收拢回 1×：pose=%+v", pResetMid)
	}
	// 220ms 到点同帧转入 PhaseClosing。
	_, _, movingSwitch, finSwitch, _ := fc.Sample(tClose.Add(motion.DurationLightboxReset))
	if !movingSwitch || finSwitch || fc.Phase != PhaseClosing {
		t.Fatalf("220ms 回正结束须同帧无缝转入 PhaseClosing，actual phase=%v moving=%v fin=%v", fc.Phase, movingSwitch, finSwitch)
	}
	pBackMid, _, movingB, finB, _ := fc.Sample(tClose.Add(motion.DurationLightboxReset + 130*time.Millisecond))
	if !movingB || finB || pBackMid.Rect.W >= 640 || pBackMid.Rect.W <= 120 {
		t.Fatalf("回飞中段（130ms / 260ms）应向源矩形收拢：pose=%+v", pBackMid)
	}
	_, bgDone, movingDone, finDone, _ := fc.Sample(tClose.Add(motion.DurationLightboxReset + motion.DurationLightboxBack))
	if movingDone || !finDone || fc.Phase != PhaseIdle || bgDone != 0 {
		t.Fatalf("回正+回飞总计 480ms 后应精确结束：phase=%v fin=%v bg=%.3f", fc.Phase, finDone, bgDone)
	}

	// 3. 展开中途折返：展开 90ms 时立即关闭，从当前实时宽度反向回飞（严禁先跳到 640 再飞）。
	fc.StartOpen(t0, origin, false)
	fc.SetTarget(rest, 14)
	_, _, _, _, _ = fc.Sample(t0.Add(16 * time.Millisecond))
	tMid := t0.Add(106 * time.Millisecond)
	midOpen, _, _, _, _ := fc.Sample(tMid)
	fc.StartClose(tMid, rest, 14, 1, 0, 0, origin, false)
	if fc.Phase != PhaseClosing {
		t.Fatalf("中途折返应直接进入 PhaseClosing，actual=%v", fc.Phase)
	}
	revStart, _, _, _, _ := fc.Sample(tMid)
	if math.Abs(float64(revStart.Rect.W-midOpen.Rect.W)) > 1.0 {
		t.Fatalf("中途折返起点必须衔接当前实时宽度（%.1f），绝不能跳到终点（640），实际=%.1f", midOpen.Rect.W, revStart.Rect.W)
	}
}

func TestSeenPartOriginCaptureAndClippedViewport(t *testing.T) {
	vp := ui.Rect{X: 0, Y: 100, W: 800, H: 400}
	// 顶部被滚出 30px 的部分可见图：seenPart 保留 Clip.Top=30。
	partial := OriginFromRect(ui.Rect{X: 50, Y: 70, W: 160, H: 120}, vp, 10)
	if !partial.Valid() || math.Abs(float64(partial.Clip.Top-30)) > 0.1 || partial.Clip.Bottom != 0 {
		t.Fatalf("部分可见图应记录准确 Clip.Top=30，got=%+v", partial)
	}
	// 完全滚出视口底部的图：Valid() 必须为 false（关闭降级原地轻缩淡出）。
	offscreen := OriginFromRect(ui.Rect{X: 50, Y: 560, W: 160, H: 120}, vp, 10)
	if offscreen.Valid() {
		t.Fatalf("完全滑出滚动视口的源图应标记为无效以触发原地淡出，got=%+v", offscreen)
	}
}

func TestLightboxViewClickImageTogglesZoomBackdropClosesAndDragDoesNotClose(t *testing.T) {
	bmp := makeSolidTestBitmap(t, 400, 300, color.RGBA{R: 220, G: 60, B: 60, A: 255})
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	origin := Origin{Rect: ui.Rect{X: 60, Y: 420, W: 120, H: 90}, Radius: 10}

	var fc FlightController
	var slide SlideTrack
	var lastSrc ui.ImageSource = bmp
	var lastRest ui.Rect

	openSig := ui.NewSignal(false)
	animSig := ui.NewSignal(false)
	scaleSig := ui.NewSignal[float32](1)
	offXSig := ui.NewSignal[float32](0)
	offYSig := ui.NewSignal[float32](0)
	reducedSig := ui.NewSignal(false)
	thumbHiddenSig := ui.NewSignal(false)
	closeCompleteCount := 0

	var ctx *ui.Context
	requestClose := func() {
		if !openSig.Peek() {
			return
		}
		openSig.Set(false)
		fc.StartClose(
			ctx.Now(), lastRest, 14,
			scaleSig.Peek(), offXSig.Peek(), offYSig.Peek(),
			origin, reducedSig.Peek(),
		)
		animSig.Set(fc.Animating())
		if !fc.Animating() {
			thumbHiddenSig.Set(false)
			closeCompleteCount++
		}
	}
	openLightbox := func() {
		scaleSig.Set(1)
		offXSig.Set(0)
		offYSig.Set(0)
		thumbHiddenSig.Set(true)
		fc.StartOpen(ctx.Now(), origin, reducedSig.Peek())
		animSig.Set(fc.Animating())
		openSig.Set(true)
	}

	tt := ui.NewTester(func() {
		ctx = ui.Current()
		theme.With(p, func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
				View(ViewSpec{
					Key:          "test-lb",
					Flight:       &fc,
					Slide:        &slide,
					Open:         openSig.Get,
					Reduced:      reducedSig.Get,
					Index:        func() int { return 0 },
					Count:        func() int { return 1 },
					Scale:        scaleSig.Get,
					OffsetX:      offXSig.Get,
					OffsetY:      offYSig.Get,
					AnimatingSig: animSig,
					LastSource:   &lastSrc,
					LastRest:     &lastRest,
					ResolveSource: func(int) (ui.ImageSource, bool, string) {
						return bmp, false, "hero.png"
					},
					OnRequestClose:   requestClose,
					OnSetScale:       func(next float32) { scaleSig.Set(min(float32(5), max(float32(0.25), next))) },
					OnPanDelta:       func(dx, dy float32) { offXSig.Set(offXSig.Peek() + dx); offYSig.Set(offYSig.Peek() + dy) },
					OnResetTransform: func() { scaleSig.Set(1); offXSig.Set(0); offYSig.Set(0) },
					OnCloseComplete: func() {
						thumbHiddenSig.Set(false)
						closeCompleteCount++
					},
				})
			})
		})
	}, 900, 640)

	// 1. 打开中（PhaseOpening）单击与滚轮应被门控，避免飞行落地时突然跳变到 2×。
	openLightbox()
	tt.Frame()
	tt.ClickAt(ui.Point{X: 450, Y: 320})
	tt.Wheel(ui.Point{X: 450, Y: 320}, 0, -40, false, 0)
	tt.Frame()
	if scaleSig.Peek() != 1 {
		t.Fatalf("展开动画期（PhaseOpening）不应响应缩放手势：scale=%.2f", scaleSig.Peek())
	}
	tt.Advance(380 * time.Millisecond)
	tt.Frame()
	if !openSig.Peek() || fc.Phase != PhaseSettled || !thumbHiddenSig.Peek() {
		t.Fatalf("展开 320ms 后应稳态打开且源图保持隐藏：open=%v phase=%v hidden=%v", openSig.Peek(), fc.Phase, thumbHiddenSig.Peek())
	}

	// 1.5 滚轮/捏合按比例缩放（含暗幕空白区全视口生效、触控板横向斜滑忽略）。
	tt.Wheel(ui.Point{X: 450, Y: 320}, 0, -40, false, 0)
	tt.Frame()
	if !openSig.Peek() || math.Abs(float64(scaleSig.Peek())-math.Exp(40*0.0022)) > 0.01 {
		t.Fatalf("滚轮上滑一格（DY=-40）应按指数映射放大到 ≈1.092×：scale=%.3f", scaleSig.Peek())
	}
	// 在图片外暗幕空白处滚轮与捏合同样生效，缩小后鼠标偏出图框也不会失灵。
	tt.Wheel(ui.Point{X: 20, Y: 20}, 0, 40, false, 0)
	tt.Frame()
	if math.Abs(float64(scaleSig.Peek()-1)) > 0.01 {
		t.Fatalf("暗幕空白区滚轮下滑一格应回到 1×：scale=%.3f", scaleSig.Peek())
	}
	tt.Pinch(ui.Point{X: 20, Y: 20}, 1.25)
	tt.Frame()
	if math.Abs(float64(scaleSig.Peek()-1.25)) > 0.01 {
		t.Fatalf("暗幕空白区捏合增量 1.25 应乘入当前倍率：scale=%.3f", scaleSig.Peek())
	}
	tt.Pinch(ui.Point{X: 450, Y: 320}, 0.8)
	tt.Frame()
	if math.Abs(float64(scaleSig.Peek()-1)) > 0.01 {
		t.Fatalf("捏合增量 0.8 应回到 1×：scale=%.3f", scaleSig.Peek())
	}
	// 触控板横向主导斜滑不应误触发缩放。
	tt.Wheel(ui.Point{X: 450, Y: 320}, 30, -10, true, 0)
	tt.Frame()
	if math.Abs(float64(scaleSig.Peek()-1)) > 0.01 {
		t.Fatalf("触控板横向主导滑动不应误缩放：scale=%.3f", scaleSig.Peek())
	}

	// 2. 1× 正常预览态单击图片偏心局部 → 放大到 2× 并朝点击点锚定偏移，绝不关闭；
	//    放大态再单击图片本体 → 回正 1× 居中 (0, 0)，仍不关闭。
	tt.ClickAt(ui.Point{X: 520, Y: 360})
	tt.Frame()
	if !openSig.Peek() || fc.Phase != PhaseSettled || scaleSig.Peek() < 1.9 {
		t.Fatalf("1× 态单击图片本体应放大到 2× 且绝不关闭：open=%v phase=%v scale=%.2f", openSig.Peek(), fc.Phase, scaleSig.Peek())
	}
	if offXSig.Peek() >= -1 || offYSig.Peek() >= -1 {
		t.Fatalf("单击图片右下方应向焦点锚定补偿偏移（负向平移）：offX=%.1f offY=%.1f", offXSig.Peek(), offYSig.Peek())
	}
	tt.ClickAt(ui.Point{X: 450, Y: 320})
	tt.Frame()
	if !openSig.Peek() || scaleSig.Peek() > 1.05 || offXSig.Peek() != 0 || offYSig.Peek() != 0 || closeCompleteCount != 0 {
		t.Fatalf("放大态单击图片本体应回正 1× 居中且绝不关闭：open=%v scale=%.2f offX=%.1f offY=%.1f closeCnt=%d",
			openSig.Peek(), scaleSig.Peek(), offXSig.Peek(), offYSig.Peek(), closeCompleteCount)
	}

	// 3. 放大到 2× 后拖拽平移：松手绝不误关；点击暗幕空白处先 220ms 回正再 260ms 回飞关闭。
	scaleSig.Set(2.0)
	tt.Frame()
	tt.Drag(ui.Point{X: 450, Y: 320}, ui.Point{X: 520, Y: 350})
	tt.Frame()
	if !openSig.Peek() || offXSig.Peek() <= 0 {
		t.Fatalf("放大态拖拽平移绝不应误关灯箱：open=%v offX=%.1f", openSig.Peek(), offXSig.Peek())
	}
	// 点击暗幕左上角空白区 → 先回正（PhaseResetting）再回飞（PhaseClosing）。
	tt.ClickAt(ui.Point{X: 12, Y: 12})
	tt.Frame()
	if openSig.Peek() || fc.Phase != PhaseResetting {
		t.Fatalf("放大平移态点击暗幕应先进入 PhaseResetting，open=%v phase=%v", openSig.Peek(), fc.Phase)
	}
	tt.Advance(240 * time.Millisecond)
	tt.Frame()
	if fc.Phase != PhaseClosing {
		t.Fatalf("220ms 回正完成后应无缝衔接 PhaseClosing，actual=%v", fc.Phase)
	}
	tt.Advance(280 * time.Millisecond)
	tt.Frame()
	tt.Frame()
	if fc.Phase != PhaseIdle || thumbHiddenSig.Peek() || closeCompleteCount != 1 {
		t.Fatalf("放大态回正+回飞结束后应归位零残影：phase=%v hidden=%v closeCnt=%d", fc.Phase, thumbHiddenSig.Peek(), closeCompleteCount)
	}

	// 4. ReduceMotion=true 单帧瞬切打开与关闭：单击图片本体仍只切换缩放，单击暗幕单帧关闭。
	reducedSig.Set(true)
	openLightbox()
	tt.Frame()
	if fc.Phase != PhaseSettled {
		t.Fatalf("ReduceMotion=true 打开应单帧直达 PhaseSettled，got=%v", fc.Phase)
	}
	tt.ClickAt(ui.Point{X: 450, Y: 320})
	tt.Frame()
	if !openSig.Peek() || scaleSig.Peek() < 1.9 {
		t.Fatalf("ReduceMotion=true 下单击图片本体应只切换缩放到 2× 不关闭：open=%v scale=%.2f", openSig.Peek(), scaleSig.Peek())
	}
	tt.ClickAt(ui.Point{X: 12, Y: 12})
	tt.Frame()
	if fc.Phase != PhaseIdle || thumbHiddenSig.Peek() || closeCompleteCount != 2 {
		t.Fatalf("ReduceMotion=true 下单击暗幕应单帧关闭并恢复源图可见：phase=%v hidden=%v closeCnt=%d", fc.Phase, thumbHiddenSig.Peek(), closeCompleteCount)
	}
}

func TestScrollZoomFactorFiltersMomentumAndClampsDelta(t *testing.T) {
	if _, ok := scrollZoomFactor(ui.ScrollEvent{DY: -40, Precise: true, Momentum: true}); ok {
		t.Fatal("触控板惯性滚动（Momentum=true）必须忽略，避免松手后失控缩放")
	}
	if _, ok := scrollZoomFactor(ui.ScrollEvent{DX: 40, DY: -12, Precise: true}); ok {
		t.Fatal("触控板横向主导滚动不应误缩放")
	}
	if f, ok := scrollZoomFactor(ui.ScrollEvent{DY: -40}); !ok || math.Abs(float64(f)-math.Exp(40*0.0022)) > 1e-4 {
		t.Fatalf("滚轮一格上滑应映射为 ≈1.092×，got f=%.4f ok=%v", f, ok)
	}
	if f, ok := scrollZoomFactor(ui.ScrollEvent{DY: -5000}); !ok || f != 2 {
		t.Fatalf("异常极大上滑 delta 应夹紧到 2×，got f=%.4f ok=%v", f, ok)
	}
	if f, ok := scrollZoomFactor(ui.ScrollEvent{DY: 5000}); !ok || f != 0.5 {
		t.Fatalf("异常极大下滑 delta 应夹紧到 0.5×，got f=%.4f ok=%v", f, ok)
	}
}

func TestAnchoredZoomOffsetKeepsFocusInBounds(t *testing.T) {
	rest := ui.Rect{X: 100, Y: 100, W: 400, H: 300} // 中心 (300, 250)
	// 点击正中心放大：偏移保持 (0, 0)。
	ox, oy := anchoredZoomOffset(rest, 1, 2, 0, 0, 300, 250)
	if ox != 0 || oy != 0 {
		t.Fatalf("中心放大应保持居中偏移 (0,0)，got (%.1f, %.1f)", ox, oy)
	}
	// 点击中心右偏 80、下偏 50 放大到 2×：平移补偿应为 (-80, -50)，让点击点稳停原处。
	ox, oy = anchoredZoomOffset(rest, 1, 2, 0, 0, 380, 300)
	if math.Abs(float64(ox+80)) > 0.5 || math.Abs(float64(oy+50)) > 0.5 {
		t.Fatalf("偏心放大偏移应补偿 (-80, -50)，got (%.1f, %.1f)", ox, oy)
	}
	// 鼠标在远处暗幕角落 (0, 0) 放大：偏移应被钳位在最大半幅 [±200, ±150] 内，不把图甩出视口。
	ox, oy = anchoredZoomOffset(rest, 1, 2, 0, 0, 0, 0)
	if ox < -200 || ox > 200 || oy < -150 || oy > 150 {
		t.Fatalf("暗幕远角缩放偏移越界：got (%.1f, %.1f)", ox, oy)
	}
}

func TestLightboxTriggerToneBareHiddenZeroBgAndOriginCapture(t *testing.T) {
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	hidden := ui.NewSignal(false)
	var gotOrigin Origin
	var trigEl ui.Element

	tt := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24), s.Align(s.Start), s.Background(p.Shell)).Children(func() {
				trigEl = Trigger(TriggerSpec{
					Key:    "lb-trig",
					Label:  func() string { return "预览缩略图" },
					Radius: 8,
					Hidden: hidden.Get,
					OnOpen: func(o Origin) { gotOrigin = o },
					Children: func() {
						ui.Box().Style(s.Width(80), s.Height(60), s.Radius(8), s.Background(s.Hex("#dc3c3c")))
					},
				})
			})
		})
	}, 240, 180)
	defer tt.Close()

	tt.Frame()
	if !trigEl.Valid() {
		t.Fatal("Trigger 应返回有效元素")
	}
	b := trigEl.Bounds()
	// 1. ToneBare 悬停态不得给透明热区叠画底色或描边（边缘采样与 Shell 保持一致，内容中心保持红色）。
	tt.MoveTo(b.Center())
	tt.Frame()
	hoverCenter := tt.Image().RGBAAt(int(b.X+b.W/2), int(b.Y+b.H/2))
	if hoverCenter.R < 200 || hoverCenter.G > 80 {
		t.Fatalf("ToneBare 悬停态不应覆盖缩略图本色，got=%+v", hoverCenter)
	}

	// 2. 点击 Trigger 准确采集元素 Bounds 与圆角半径。
	if err := tt.Click("预览缩略图"); err != nil {
		t.Fatalf("点击 Lightbox Trigger 失败：%v", err)
	}
	tt.Frame()
	if !gotOrigin.Valid() || gotOrigin.Radius != 8 || math.Abs(float64(gotOrigin.Rect.W-80)) > 1 {
		t.Fatalf("Trigger 点击采集 Origin 异常：got=%+v", gotOrigin)
	}

	// 3. Hidden=true 时以 Opacity(0) 透明占位防双影且保留原布局几何。
	hidden.Set(true)
	tt.Frame()
	hiddenCenter := tt.Image().RGBAAt(int(b.X+b.W/2), int(b.Y+b.H/2))
	if hiddenCenter.R != p.Shell.R || hiddenCenter.G != p.Shell.G || hiddenCenter.B != p.Shell.B {
		t.Fatalf("Hidden=true 时缩略图区域应完全透明露出底板 Shell(%+v)，got=%+v", p.Shell, hiddenCenter)
	}
	if trigEl.Bounds().W < 79 {
		t.Fatalf("Hidden=true 应维持原占位宽度防布局抖动，got=%+v", trigEl.Bounds())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("Untracked: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("OwnedWrites: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("StaticEffects: %v", se)
	}
}

func TestSlideTrackExitEnterInvariantsAndAsyncNilClearsLastSource(t *testing.T) {
	t0 := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)
	redBmp := makeSolidTestBitmap(t, 400, 300, color.RGBA{R: 220, G: 50, B: 50, A: 255})

	// 1. 窄图→宽图：EnsureEntering 补齐步距后，k=0 进场图完全在视口外、k=1 离场图完全出屏且全程零重叠。
	var st SlideTrack
	const vpW float32 = 1200
	narrow := ui.Rect{X: 300, Y: 100, W: 600, H: 600}
	wide := ui.Rect{X: 60, Y: 220, W: 1080, H: 360}
	st.Start(t0, 1, vpW, redBmp, narrow, 12, false)
	st.EnsureEntering(wide)
	part0, enter0, moving0 := st.SampleOffsets(t0)
	if !moving0 || part0 != 0 || wide.X+enter0 < vpW {
		t.Fatalf("k=0 进场宽图应位于视口右侧外：part0=%.1f enter0=%.1f left=%.1f", part0, enter0, wide.X+enter0)
	}
	tStart := t0.Add(16 * time.Millisecond)
	_, _, _ = st.SampleOffsets(tStart)
	partMid, enterMid, _ := st.SampleOffsets(tStart.Add(48 * time.Millisecond))
	if narrow.X+narrow.W+partMid >= wide.X+enterMid {
		t.Fatalf("滑行中段两图不得重叠：partRight=%.1f enterLeft=%.1f", narrow.X+narrow.W+partMid, wide.X+enterMid)
	}
	partEnd, enterEnd, movingEnd := st.SampleOffsets(tStart.Add(slideDuration))
	if movingEnd || enterEnd != 0 || narrow.X+narrow.W+partEnd > 0 {
		t.Fatalf("k=1 离场窄图应已彻底移出视口左侧：partRight=%.1f moving=%v", narrow.X+narrow.W+partEnd, movingEnd)
	}

	// 2. 放大态切图：PartingRectAt 还原 2× 放大矩形后，步距仍保证放大离场图完全出屏且不压进场图。
	zoomedParting := st.PartingRectAt(tStart, narrow, 12, 2.0, 80, 0)
	st.Start(tStart, 1, vpW, redBmp, zoomedParting, 12, false)
	st.EnsureEntering(wide)
	_, _, _ = st.SampleOffsets(tStart.Add(16 * time.Millisecond))
	zPartEnd, _, _ := st.SampleOffsets(tStart.Add(16*time.Millisecond + slideDuration))
	if zoomedParting.X+zoomedParting.W+zPartEnd > 0 {
		t.Fatalf("放大平移态离场图在 k=1 时必须完全移出左边缘：right=%.1f", zoomedParting.X+zoomedParting.W+zPartEnd)
	}

	// 3. 切向尚未解码完成（ResolveSource 返回 nil）的图片时，LastSource 与 LastRest 必须清空，避免滑出两张旧图。
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	var fc FlightController
	var viewSlide SlideTrack
	var lastSrc ui.ImageSource = redBmp
	var lastRest ui.Rect
	openSig := ui.NewSignal(true)
	idxSig := ui.NewSignal(0)
	slideSig := ui.NewSignal(false)
	fc.Phase = PhaseSettled

	tt := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
				View(ViewSpec{
					Key:        "async-nil-lb",
					Flight:     &fc,
					Slide:      &viewSlide,
					Open:       openSig.Get,
					Index:      idxSig.Get,
					Count:      func() int { return 2 },
					SlidingSig: slideSig,
					LastSource: &lastSrc,
					LastRest:   &lastRest,
					ResolveSource: func(idx int) (ui.ImageSource, bool, string) {
						if idx == 0 {
							return redBmp, false, "first.png"
						}
						return nil, true, "loading.png"
					},
				})
			})
		})
	}, 900, 640)
	defer tt.Close()

	tt.Frame()
	if lastSrc == nil || lastRest.W <= 0 {
		t.Fatalf("首图就绪后应缓存 LastSource 与 LastRest，got src=%v rest=%+v", lastSrc, lastRest)
	}
	idxSig.Set(1)
	tt.Frame()
	if lastSrc != nil || lastRest.W != 0 {
		t.Fatalf("切向未解码图片时必须清空 LastSource 与 LastRest 避免复绘旧图，got src=%v rest=%+v", lastSrc, lastRest)
	}
}
