package overlays

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	deskmedia "plume/internal/app/desktop/media"
	"plume/internal/app/state"
)

func lightboxColorBounds(img *image.RGBA, match func(color.RGBA) bool) (ui.Rect, int) {
	if img == nil {
		return ui.Rect{}, 0
	}
	b := img.Bounds()
	minX, minY := b.Max.X, b.Max.Y
	maxX, maxY := b.Min.X-1, b.Min.Y-1
	count := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if match(img.RGBAAt(x, y)) {
				count++
				if x < minX {
					minX = x
				}
				if y < minY {
					minY = y
				}
				if x > maxX {
					maxX = x
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}
	if count == 0 {
		return ui.Rect{}, 0
	}
	return ui.Rect{
		X: float32(minX),
		Y: float32(minY),
		W: float32(maxX - minX + 1),
		H: float32(maxY - minY + 1),
	}, count
}

func isGreenTint(px color.RGBA) bool {
	return int(px.G) > int(px.R)+40 && int(px.G) > int(px.B)+40
}

func saveGreenTestMedia(t *testing.T, a *state.App, w, h int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 30, G: 225, B: 60, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	att, err := deskmedia.SaveImageAttachment(a, "hero.png", buf.Bytes(), "image/png")
	if err != nil {
		t.Fatal(err)
	}
	return att.MediaPath
}

func TestLightboxOpensAndClosesWithAnimation(t *testing.T) {
	dir := t.TempDir()
	a := &state.App{DataDir: dir}
	a.Prefs.ReduceMotion = "off"
	mediaPath := saveGreenTestMedia(t, a, 640, 400)

	tester := ui.NewTester(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.RGB(255, 255, 255))).Children(func() {
			BuildGlobalOverlays(a, nil, 0)
		})
	}, 1000, 700)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 1. 无起点矩形打开：应温和放大淡入而非首帧直接满尺寸弹出。
	a.OpenImageLightbox([]state.LightboxImage{{Title: "hero.png", Path: mediaPath}}, 0)
	tester.Frame()
	tester.Frame()
	tester.Advance(20 * time.Millisecond)
	midOpenBox, midCount := lightboxColorBounds(tester.Image(), isGreenTint)

	tester.Advance(360 * time.Millisecond)
	tester.Frame()
	restBox, restCount := lightboxColorBounds(tester.Image(), isGreenTint)

	if restCount == 0 || restBox.W < 400 {
		t.Fatalf("expected settled lightbox image rendered full size, count=%d box=%+v", restCount, restBox)
	}
	if midCount == 0 {
		t.Fatal("expected lightbox image visible during open animation")
	}
	if midOpenBox.W >= restBox.W-4 {
		t.Fatalf("expected lightbox image animating up to resting size, got midW=%.1f restW=%.1f", midOpenBox.W, restBox.W)
	}

	// 关闭灯箱：逻辑状态立即清空，中段仍可见退场动画，结束后彻底清零。
	a.CloseImageLightbox()
	tester.Frame()
	if a.MainWindow().Lightbox.Active != nil {
		t.Fatal("expected Lightbox logical state cleared immediately")
	}
	tester.Advance(16 * time.Millisecond)
	tester.Frame()
	tester.Advance(48 * time.Millisecond)
	tester.Frame()
	if _, midCloseCount := lightboxColorBounds(tester.Image(), isGreenTint); midCloseCount == 0 {
		t.Fatal("expected lightbox image still animating out mid-close rather than instant vanish")
	}

	tester.Advance(360 * time.Millisecond)
	tester.Frame()
	if _, left := lightboxColorBounds(tester.Image(), isGreenTint); left != 0 {
		t.Fatalf("expected lightbox cleared after exit animation, leftover green pixels=%d", left)
	}

	// 2. 带画廊舞台 OriginRect 打开：应从源矩形飞行放大到居中尺寸，并在关闭时飞回源矩形。
	origin := ui.Rect{X: 60, Y: 90, W: 220, H: 140}
	a.OpenImageLightbox([]state.LightboxImage{{
		Title:        "hero.png",
		Path:         mediaPath,
		OriginRect:   origin,
		OriginRadius: 10,
	}}, 0)
	tester.Frame()
	tester.Frame()
	tester.Advance(32 * time.Millisecond)
	flightMidBox, flightMidCount := lightboxColorBounds(tester.Image(), isGreenTint)
	if flightMidCount == 0 || flightMidBox.W <= origin.W+10 || flightMidBox.W >= restBox.W-10 {
		t.Fatalf("expected origin flight intermediate width: originW=%.1f midW=%.1f restW=%.1f",
			origin.W, flightMidBox.W, restBox.W)
	}
	if flightMidBox.X <= origin.X+2 || flightMidBox.X >= restBox.X-2 {
		t.Fatalf("expected origin flight intermediate X: originX=%.1f midX=%.1f restX=%.1f",
			origin.X, flightMidBox.X, restBox.X)
	}

	tester.Advance(320 * time.Millisecond)
	tester.Frame()
	a.CloseImageLightbox()
	tester.Frame()
	tester.Advance(48 * time.Millisecond)
	backMidBox, backMidCount := lightboxColorBounds(tester.Image(), isGreenTint)
	if backMidCount == 0 || backMidBox.W <= origin.W+10 || backMidBox.W >= restBox.W-10 {
		t.Fatalf("expected return flight intermediate width: originW=%.1f backW=%.1f restW=%.1f",
			origin.W, backMidBox.W, restBox.W)
	}

	tester.Advance(320 * time.Millisecond)
	tester.Frame()
	if _, left := lightboxColorBounds(tester.Image(), isGreenTint); left != 0 {
		t.Fatalf("expected lightbox cleared after origin return flight, leftover=%d", left)
	}

	// 3. ReduceMotion=on 时单帧瞬切到终态并单帧关闭。
	a.Prefs.ReduceMotion = "on"
	a.OpenImageLightbox([]state.LightboxImage{{Title: "hero.png", Path: mediaPath, OriginRect: origin, OriginRadius: 10}}, 0)
	tester.Frame()
	instantBox, _ := lightboxColorBounds(tester.Image(), isGreenTint)
	if diff := instantBox.W - restBox.W; diff < -2 || diff > 2 {
		t.Fatalf("expected ReduceMotion instant open: instant=%+v rest=%+v", instantBox, restBox)
	}
	a.CloseImageLightbox()
	tester.Frame()
	if _, left := lightboxColorBounds(tester.Image(), isGreenTint); left != 0 {
		t.Fatalf("expected ReduceMotion instant close, leftover=%d", left)
	}
}

func saveColoredTestMedia(t *testing.T, a *state.App, name string, col color.RGBA, w, h int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, col)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	att, err := deskmedia.SaveImageAttachment(a, name, buf.Bytes(), "image/png")
	if err != nil {
		t.Fatal(err)
	}
	return att.MediaPath
}

func isRedTint(px color.RGBA) bool {
	return int(px.R) > int(px.G)+40 && int(px.R) > int(px.B)+40
}

func isBlueTint(px color.RGBA) bool {
	return int(px.B) > int(px.R)+40 && int(px.B) > int(px.G)+40
}

func TestLightboxSlideTransitionAndModalTabFocus(t *testing.T) {
	dir := t.TempDir()
	a := &state.App{DataDir: dir}
	a.Prefs.ReduceMotion = "off"
	redPath := saveColoredTestMedia(t, a, "red.png", color.RGBA{R: 225, G: 40, B: 40, A: 255}, 420, 280)
	greenPath := saveColoredTestMedia(t, a, "green.png", color.RGBA{R: 35, G: 215, B: 60, A: 255}, 420, 280)
	bluePath := saveColoredTestMedia(t, a, "blue.png", color.RGBA{R: 45, G: 90, B: 230, A: 255}, 420, 280)

	bgClicks := 0
	tester := ui.NewTester(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.RGB(255, 255, 255))).Children(func() {
			bgBtn := ui.ButtonBase().Key("bg-action").Style(s.Width(120), s.Height(32)).Label("背景按钮")
			bgBtn.OnClick(func() { bgClicks++ })
			BuildGlobalOverlays(a, nil, 0)
		})
	}, 1000, 700)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 1. 打开三图灯箱并落定，红图居中。
	a.OpenImageLightbox([]state.LightboxImage{
		{Title: "red.png", Path: redPath},
		{Title: "green.png", Path: greenPath},
		{Title: "blue.png", Path: bluePath},
	}, 0)
	tester.Frame()
	tester.Advance(360 * time.Millisecond)
	tester.Frame()
	redRest, redCnt := lightboxColorBounds(tester.Image(), isRedTint)
	if redCnt == 0 {
		t.Fatal("expected settled red image in lightbox")
	}

	// 2. 按右方向键触发 300ms 同屏横滑：中段红图向左退出、绿图从右进入，两张图同屏可见。
	tester.Key(0, ui.KeyRight)
	tester.Frame()
	tester.Frame()
	tester.Advance(54 * time.Millisecond)
	midImg := tester.Image()
	redMid, redMidCnt := lightboxColorBounds(midImg, isRedTint)
	greenMid, greenMidCnt := lightboxColorBounds(midImg, isGreenTint)
	if redMidCnt == 0 || greenMidCnt == 0 {
		t.Fatalf("expected both departing red and entering green visible mid-slide: redCnt=%d greenCnt=%d", redMidCnt, greenMidCnt)
	}
	if redMid.X >= redRest.X-10 || greenMid.X <= redRest.X+10 {
		t.Fatalf("expected red sliding left and green entering from right: restX=%.1f redMid=%+v greenMid=%+v", redRest.X, redMid, greenMid)
	}

	// 3. 300ms 滑动完成后仅绿图居中，红图彻底离场。
	tester.Advance(320 * time.Millisecond)
	tester.Frame()
	if _, leftRed := lightboxColorBounds(tester.Image(), isRedTint); leftRed != 0 {
		t.Fatalf("expected departing red cleared after slide, leftover=%d", leftRed)
	}
	if _, greenRestCnt := lightboxColorBounds(tester.Image(), isGreenTint); greenRestCnt == 0 {
		t.Fatal("expected entering green image settled at center")
	}

	// 4. 滑行中途鼠标点击「下一张」同样触发横滑并落定到蓝图（Index=2），且滑行中途关闭不残留旧图。
	if err := tester.Click("下一张"); err != nil {
		t.Fatalf("click next button failed: %v", err)
	}
	tester.Frame()
	tester.Frame()
	tester.Advance(54 * time.Millisecond)
	if a.MainWindow().Lightbox.Active.Index != 2 {
		t.Fatalf("expected index 2 after clicking next, got %d", a.MainWindow().Lightbox.Active.Index)
	}
	clickMidImg := tester.Image()
	if _, gMid := lightboxColorBounds(clickMidImg, isGreenTint); gMid == 0 {
		t.Fatal("expected departing green visible mid-slide after clicking next button")
	}
	if _, bMid := lightboxColorBounds(clickMidImg, isBlueTint); bMid == 0 {
		t.Fatal("expected entering blue visible mid-slide after clicking next button")
	}
	tester.Advance(360 * time.Millisecond)
	tester.Frame()
	if _, blueCnt := lightboxColorBounds(tester.Image(), isBlueTint); blueCnt == 0 {
		t.Fatal("expected blue image rendered after click slide")
	}

	// 5. ReduceMotion=on 时切图瞬切，不残留旧图。
	a.Prefs.ReduceMotion = "on"
	tester.Key(0, ui.KeyRight)
	tester.Frame()
	if a.MainWindow().Lightbox.Active.Index != 0 {
		t.Fatalf("expected wrap to index 0 under ReduceMotion, got %d", a.MainWindow().Lightbox.Active.Index)
	}
	if _, blueLeft := lightboxColorBounds(tester.Image(), isBlueTint); blueLeft != 0 {
		t.Fatalf("expected no departing slide under ReduceMotion, leftover blue=%d", blueLeft)
	}
	if _, redBack := lightboxColorBounds(tester.Image(), isRedTint); redBack == 0 {
		t.Fatal("expected immediate red render under ReduceMotion")
	}

	// 6. Modal 焦点作用域：此前点击「下一张」把焦点留在灯箱内，Shift+Tab 移到「上一张」回车切 0→2，再 Tab 回「下一张」回车切 2→0，且全程不逃逸到背景按钮。
	tester.Key(ui.Shift, ui.KeyTab)
	tester.Frame()
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if a.MainWindow().Lightbox.Active == nil || a.MainWindow().Lightbox.Active.Index != 2 {
		t.Fatalf("expected Shift+Tab + Enter from next button to activate prev button (index 0->2), got lb=%+v", a.MainWindow().Lightbox.Active)
	}
	tester.Key(0, ui.KeyTab)
	tester.Frame()
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if a.MainWindow().Lightbox.Active == nil || a.MainWindow().Lightbox.Active.Index != 0 {
		t.Fatalf("expected Tab + Enter from prev button to activate next button (index 2->0), got lb=%+v", a.MainWindow().Lightbox.Active)
	}
	for i := 0; i < 12; i++ {
		tester.Key(0, ui.KeyTab)
		tester.Frame()
	}
	if bgClicks != 0 {
		t.Fatalf("Modal Tab 焦点不应逃逸到底层背景按钮：bgClicks=%d", bgClicks)
	}

	// 7. 单击图片本体切换缩放不关闭：1× 态单击放大到 2×，放大态单击回正 1×；点击暗幕空白处才关闭。
	tester.ClickAt(ui.Point{X: 500, Y: 350})
	tester.Frame()
	if a.MainWindow().Lightbox.Active == nil || a.MainWindow().Lightbox.Active.Scale <= 1.05 {
		t.Fatalf("1× 态单击图片本体应放大到 2× 且绝不关闭灯箱，got=%+v", a.MainWindow().Lightbox.Active)
	}
	tester.ClickAt(ui.Point{X: 500, Y: 350})
	tester.Frame()
	if a.MainWindow().Lightbox.Active == nil || a.MainWindow().Lightbox.Active.Scale > 1.05 {
		t.Fatalf("放大态单击图片本体应回正 1× 且绝不关闭灯箱，got=%+v", a.MainWindow().Lightbox.Active)
	}

	// + 快捷键进入放大态后单击图片本体同样只回正不误关；最后点击暗幕空白处关闭。
	tester.Key(0, ui.KeyEqual)
	tester.Frame()
	if a.MainWindow().Lightbox.Active == nil || a.MainWindow().Lightbox.Active.Scale <= 1.05 {
		t.Fatalf("按 + 键后应进入放大态，got=%+v", a.MainWindow().Lightbox.Active)
	}
	tester.ClickAt(ui.Point{X: 500, Y: 350})
	tester.Frame()
	if a.MainWindow().Lightbox.Active == nil {
		t.Fatal("放大态单击图片本体不应误关灯箱")
	}
	tester.ClickAt(ui.Point{X: 10, Y: 10})
	tester.Frame()
	if a.MainWindow().Lightbox.Active != nil {
		t.Fatal("点击暗幕空白区域应关闭灯箱")
	}
}

func TestDocumentMarkdownMultiImageLightboxInPopoutPanelWindow(t *testing.T) {
	docDir := t.TempDir()
	writeSolid := func(name string, col color.RGBA) {
		t.Helper()
		img := image.NewRGBA(image.Rect(0, 0, 80, 60))
		for y := 0; y < 60; y++ {
			for x := 0; x < 80; x++ {
				img.Set(x, y, col)
			}
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(docDir, name), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeSolid("first.png", color.RGBA{R: 225, G: 40, B: 40, A: 255})
	writeSolid("second.png", color.RGBA{R: 40, G: 215, B: 60, A: 255})
	docMd := "说明 ![图一](first.png)\n\n| 列 |\n| --- |\n| ![图二](second.png) |\n"

	a := &state.App{DataDir: t.TempDir()}
	a.Prefs.ReduceMotion = "on"

	panelWin := a.EnsureWindow("popout:panel:9", true)
	opened := false
	tester := ui.NewTester(func() {
		panelWin.BindContext(ui.Current())
		BindPanelPopoutPaneID("popout:panel:9")
		if !opened {
			opened = true
			OpenDocumentMarkdownImageLightbox(a, docDir, docMd, "second.png", "图二")
		}
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			BuildPanelWindowLightbox(a, nil, panelWin, "popout:panel:9")
		})
	}, 900, 640)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	lb := panelWin.Lightbox.Active
	if lb == nil || lb.PaneID != "popout:panel:9" || len(lb.Images) != 2 || lb.Index != 1 {
		t.Fatalf("独立面板窗文档多图灯箱状态异常：got=%+v", lb)
	}
	if !tester.HasText("2 / 2") {
		t.Fatalf("独立面板窗应显示多图页码 2 / 2，texts=%q", tester.Texts())
	}
	if err := tester.Click("上一张"); err != nil {
		t.Fatalf("独立面板窗点击上一张失败：%v", err)
	}
	tester.Frame()
	if panelWin.Lightbox.Active.Index != 0 || !tester.HasText("1 / 2") {
		t.Fatalf("独立面板窗点击上一张后应切到 1 / 2，idx=%d texts=%q", panelWin.Lightbox.Active.Index, tester.Texts())
	}
}

func TestLightboxSlideAsymmetricImagesNoOverlapOrGhosting(t *testing.T) {
	dir := t.TempDir()
	a := &state.App{DataDir: dir}
	a.Prefs.ReduceMotion = "off"
	// 窄高红图（600×600）与宽矮绿图（1080×360），复现录屏中不同宽高比图片左右切换场景。
	narrowPath := saveColoredTestMedia(t, a, "narrow.png", color.RGBA{R: 225, G: 40, B: 40, A: 255}, 600, 600)
	widePath := saveColoredTestMedia(t, a, "wide.png", color.RGBA{R: 35, G: 215, B: 60, A: 255}, 1080, 360)

	tester := ui.NewTester(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.RGB(255, 255, 255))).Children(func() {
			BuildGlobalOverlays(a, nil, 0)
		})
	}, 1200, 800)
	defer tester.Close()
	tester.SetLocale("zh-Hans")
	tester.Frame()

	a.OpenImageLightbox([]state.LightboxImage{
		{Title: "narrow.png", Path: narrowPath},
		{Title: "wide.png", Path: widePath},
	}, 0)
	tester.Frame()
	tester.Advance(360 * time.Millisecond)
	tester.Frame()

	redSettled, redSettledCnt := lightboxColorBounds(tester.Image(), isRedTint)
	if redSettledCnt == 0 || redSettled.W < 590 || redSettled.H < 590 {
		t.Fatalf("初始窄高红图应按 600×600 居中落定，got count=%d box=%+v", redSettledCnt, redSettled)
	}

	// 1. 右切：窄高红图（600×600）→ 宽矮绿图（1080×360）。
	// Key 内部渲染首帧（k=0 定锚帧）：进场绿图应完全在视口外，不得提前露头或按旧图高度裁切。
	tester.Key(0, ui.KeyRight)
	if greenF0, cnt := lightboxColorBounds(tester.Image(), isGreenTint); cnt > 0 {
		t.Fatalf("右切首帧进场绿图应在视口外不得提前露头或按旧图高度裁切：count=%d box=%+v", cnt, greenF0)
	}

	// 逐 16ms 采样整段 300ms 横滑（含首帧推进）。
	sawBothRight := false
	for step := 1; step <= 18; step++ {
		tester.Advance(16 * time.Millisecond)
		img := tester.Image()
		redBox, redCnt := lightboxColorBounds(img, isRedTint)
		greenBox, greenCnt := lightboxColorBounds(img, isGreenTint)
		if greenCnt > 0 {
			if greenBox.H < 350 || greenBox.H > 370 {
				t.Fatalf("右切第 %dms 帧进场绿图高度畸变（应 ≈360px）：box=%+v", step*16, greenBox)
			}
		}
		if redCnt > 0 && greenCnt > 0 {
			sawBothRight = true
			if redBox.X+redBox.W > greenBox.X+1 {
				t.Fatalf("右切第 %dms 帧新旧图横向重叠：red=%+v green=%+v", step*16, redBox, greenBox)
			}
		}
		// 272ms–288ms（滑行结束前末段）旧图应已彻底移出视口，绝不在左侧残留后突消。
		if step*16 >= 272 && redCnt > 0 {
			t.Fatalf("右切末段第 %dms 帧离场红图仍残留在视口内（拖影/残片）：count=%d box=%+v", step*16, redCnt, redBox)
		}
	}
	if !sawBothRight {
		t.Fatal("右切中段应观察到旧红图与新绿图同屏无重叠滑行")
	}

	tester.Advance(60 * time.Millisecond)
	tester.Frame()
	greenSettled, greenSettledCnt := lightboxColorBounds(tester.Image(), isGreenTint)
	if greenSettledCnt == 0 || greenSettled.W < 1070 || greenSettled.H < 350 || greenSettled.H > 370 {
		t.Fatalf("右切落定后宽矮绿图尺寸异常，got count=%d box=%+v", greenSettledCnt, greenSettled)
	}

	// 2. 左切：宽矮绿图（1080×360）→ 窄高红图（600×600）。
	tester.Key(0, ui.KeyLeft)
	if redF0, cnt := lightboxColorBounds(tester.Image(), isRedTint); cnt > 0 {
		t.Fatalf("左切首帧进场红图应在视口外不得提前露头或按旧图高度裁切：count=%d box=%+v", cnt, redF0)
	}

	sawBothLeft := false
	for step := 1; step <= 18; step++ {
		tester.Advance(16 * time.Millisecond)
		img := tester.Image()
		redBox, redCnt := lightboxColorBounds(img, isRedTint)
		greenBox, greenCnt := lightboxColorBounds(img, isGreenTint)
		if redCnt > 0 {
			if redBox.H < 590 || redBox.H > 610 {
				t.Fatalf("左切第 %dms 帧进场红图高度畸变（应 ≈600px）：box=%+v", step*16, redBox)
			}
		}
		if redCnt > 0 && greenCnt > 0 {
			sawBothLeft = true
			if redBox.X+redBox.W > greenBox.X+1 {
				t.Fatalf("左切第 %dms 帧新旧图横向重叠：red=%+v green=%+v", step*16, redBox, greenBox)
			}
		}
		if step*16 >= 272 && greenCnt > 0 {
			t.Fatalf("左切末段第 %dms 帧离场绿图仍残留在视口内（拖影/残片）：count=%d box=%+v", step*16, greenCnt, greenBox)
		}
	}
	if !sawBothLeft {
		t.Fatal("左切中段应观察到新红图与旧绿图同屏无重叠滑行")
	}

	tester.Advance(60 * time.Millisecond)
	tester.Frame()
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("Untracked: %v", u)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("StaticEffects: %v", se)
	}
}
