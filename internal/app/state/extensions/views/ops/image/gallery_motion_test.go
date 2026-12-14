package image

import (
	"image"
	"image/color"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
)

func colorPixelBoundsIn(img *image.RGBA, region image.Rectangle, match func(color.RGBA) bool) (rect ui.Rect, count int) {
	if img == nil {
		return ui.Rect{}, 0
	}
	b := img.Bounds().Intersect(region)
	minX, minY := b.Max.X, b.Max.Y
	maxX, maxY := b.Min.X-1, b.Min.Y-1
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

func isWarmOrange(px color.RGBA) bool {
	return px.R > 210 && px.G > 70 && px.G < 160 && px.B < 60
}

func TestGalleryTileClickAnimatesOpenAndCloseFlight(t *testing.T) {
	h := newGalleryTestHarness(1100, 720)
	h.setBitmap("media://s1/orange.png", makeSolidBitmap(960, 600, color.NRGBA{R: 245, G: 110, B: 20, A: 255}))
	h.setBitmap("media://s1/blue.png", makeSolidBitmap(600, 600, color.NRGBA{R: 35, G: 110, B: 230, A: 255}))

	now := time.Now()
	h.items = []pluginapi.MediaGalleryItem{
		{
			ID: "r1", Kind: "drawn", SessionID: "s1", Title: "橙色主图", Prompt: "bright orange hero",
			Width: 960, Height: 600, MediaRef: "media://s1/orange.png", CreatedAtUnix: now.Unix(),
		},
		{
			ID: "r2", Kind: "drawn", SessionID: "s1", Title: "蓝色配图", Prompt: "blue companion",
			Width: 600, Height: 600, MediaRef: "media://s1/blue.png", CreatedAtUnix: now.Add(-time.Minute).Unix(),
		},
	}

	reducedSig := ui.NewSignal(false)
	m := locales.In("zh-Hans")
	tester := mountGalleryTester(t, h, 1100, 720, nil, reducedSig, nil)
	tester.Frame()
	tester.Frame()

	albumImg := tester.Image()
	tileBox, tileCount := colorPixelBoundsIn(albumImg, albumImg.Bounds(), isWarmOrange)
	if tileCount == 0 || tileBox.W <= 0 {
		t.Fatalf("expected orange tile rendered in album, count=%d box=%+v", tileCount, tileBox)
	}

	stageArea := image.Rect(0, 0, 1100-int(galleryPanelDefaultW), 720)

	// 1. 点击相册橙色图块，进入 300ms 飞入详情放大动画并触发 deps.Flight(..., opening=true)。
	if err := tester.Click("橙色主图"); err != nil {
		t.Fatalf("click tile: %v", err)
	}
	tester.Frame()
	tester.Advance(16 * time.Millisecond)
	tester.Frame()
	tester.Advance(64 * time.Millisecond)
	tester.Frame()
	midOpenBox, midOpenCount := colorPixelBoundsIn(tester.Image(), stageArea, isWarmOrange)

	tester.Advance(360 * time.Millisecond)
	tester.Frame()
	stageBox, stageCount := colorPixelBoundsIn(tester.Image(), stageArea, isWarmOrange)

	if stageCount == 0 || stageBox.W <= tileBox.W+60 {
		t.Fatalf("expected settled stage image noticeably larger than tile: tile=%+v stage=%+v", tileBox, stageBox)
	}
	if midOpenCount == 0 || midOpenBox.W <= tileBox.W+4 || midOpenBox.W >= stageBox.W-8 {
		t.Fatalf("expected smooth intermediate open flight width: tileW=%.1f midW=%.1f stageW=%.1f",
			tileBox.W, midOpenBox.W, stageBox.W)
	}
	foundDetailOpen := false
	for _, fl := range h.flights {
		if fl.Key == "detail:r1" && fl.Opening && fl.From.W > 0 && fl.To.W > fl.From.W {
			foundDetailOpen = true
			break
		}
	}
	if !foundDetailOpen {
		t.Fatalf("expected deps.Flight opening=true recorded for detail:r1, got=%+v", h.flights)
	}

	// 2. 按 Esc 关闭详情：逻辑状态立即退出（调宽手柄即时卸载），同时触发回飞动画与 deps.Flight(..., opening=false)。
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if _, ok := tester.Find(m.GalleryResizePanel()); ok {
		t.Fatal("expected detail resizer unmounted immediately when entering leaving flight on Escape")
	}
	tester.Advance(16 * time.Millisecond)
	tester.Frame()
	tester.Advance(64 * time.Millisecond)
	tester.Frame()
	midCloseBox, midCloseCount := colorPixelBoundsIn(tester.Image(), stageArea, isWarmOrange)
	if midCloseCount == 0 || midCloseBox.W <= tileBox.W+4 || midCloseBox.W >= stageBox.W-8 {
		t.Fatalf("expected smooth intermediate close return flight: tileW=%.1f midCloseW=%.1f stageW=%.1f",
			tileBox.W, midCloseBox.W, stageBox.W)
	}
	foundDetailClose := false
	for _, fl := range h.flights {
		if fl.Key == "detail:r1" && !fl.Opening && fl.From.W > 0 && fl.To.W > 0 {
			foundDetailClose = true
			break
		}
	}
	if !foundDetailClose {
		t.Fatalf("expected deps.Flight opening=false with re-measured tile target, got=%+v", h.flights)
	}

	tester.Advance(360 * time.Millisecond)
	tester.Frame()
	if _, ok := tester.Find(m.GalleryCloseDetail()); ok {
		t.Fatal("expected detail overlay fully unmounted after close flight completes")
	}
	afterCloseImg := tester.Image()
	restoredBox, _ := colorPixelBoundsIn(afterCloseImg, afterCloseImg.Bounds(), isWarmOrange)
	if diff := restoredBox.W - tileBox.W; diff < -2 || diff > 2 {
		t.Fatalf("expected tile restored cleanly after close flight: tile=%+v restored=%+v", tileBox, restoredBox)
	}

	// 3. ReduceMotion=on 时点图应单帧瞬切，不留中段飞行。
	reducedSig.Set(true)
	tester.Frame()
	if err := tester.Click("橙色主图"); err != nil {
		t.Fatalf("click tile with reduce motion: %v", err)
	}
	tester.Frame()
	instantOpenBox, _ := colorPixelBoundsIn(tester.Image(), stageArea, isWarmOrange)
	if diff := instantOpenBox.W - stageBox.W; diff < -2 || diff > 2 {
		t.Fatalf("expected instant jump to stage under ReduceMotion: instant=%+v stage=%+v", instantOpenBox, stageBox)
	}

	// 4. 点击详情舞台进入全屏灯箱，验证 deps.Flight 收到精准舞台起点矩形与关闭回测目标矩形。
	h.flights = nil
	if err := tester.Click(m.GalleryZoom()); err != nil {
		t.Fatalf("click stage zoom: %v", err)
	}
	tester.Frame()
	if len(h.flights) == 0 || h.flights[0].Key != "lightbox:r1" || !h.flights[0].Opening {
		t.Fatalf("expected lightbox opening flight recorded, got=%+v", h.flights)
	}
	if diff := h.flights[0].From.W - stageBox.W; diff < -4 || diff > 4 {
		t.Fatalf("expected lightbox origin width to match stage: origin=%+v stage=%+v", h.flights[0].From, stageBox)
	}

	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	foundLBClose := false
	for _, fl := range h.flights {
		if fl.Key == "lightbox:r1" && !fl.Opening && fl.To.W > 0 {
			foundLBClose = true
			break
		}
	}
	if !foundLBClose {
		t.Fatalf("expected lightbox closing flight with re-measured stage target, got=%+v", h.flights)
	}
	assertCleanGallerySignals(t, tester)
}

func TestGalleryFlightCloseDegradesToFadeWhenTileUnmounted(t *testing.T) {
	var dm galleryDetailMotion
	now := time.Now()
	dm.albumBounds = ui.Rect{X: 0, Y: 0, W: 800, H: 600}
	dm.recordTileBounds("offscreen", ui.Rect{X: 20, Y: 900, W: 160, H: 120})

	// 滚出相册可视区（虚拟卸载/不可见）时，measureVisibleTileRect 必须返回空矩形触发淡出降级。
	if got := dm.measureVisibleTileRect("offscreen", 8); got.valid() {
		t.Fatalf("expected offscreen tile target invalid for fade-out degradation, got=%+v", got)
	}
	var track galleryFlightTrack
	track.startClose(now, galleryFlightRect{Rect: ui.Rect{X: 100, Y: 100, W: 400, H: 300}, Radius: 10}, galleryFlightRect{}, false)
	if !track.FadeOnly || track.Duration != galleryFallbackExitDur {
		t.Fatalf("expected fade-only exit fallback (%v), got fadeOnly=%v dur=%v",
			galleryFallbackExitDur, track.FadeOnly, track.Duration)
	}
	_, alphaMid, moving, ok := track.sampleVisual(now.Add(galleryFallbackExitDur / 2))
	if !ok || !moving || alphaMid <= 0 || alphaMid >= 1 {
		t.Fatalf("expected fade-out alpha strictly between 0 and 1, got ok=%v moving=%v alpha=%.3f", ok, moving, alphaMid)
	}
}

func TestGalleryDetailEditFocusDoesNotSwallowNavigationShortcuts(t *testing.T) {
	h := newGalleryTestHarness(1100, 720)
	h.setBitmap("media://s1/a.png", makeSolidBitmap(160, 100, color.NRGBA{R: 40, G: 110, B: 210, A: 255}))
	h.setBitmap("media://s1/b.png", makeSolidBitmap(120, 120, color.NRGBA{R: 210, G: 100, B: 50, A: 255}))
	now := time.Now()
	h.items = []pluginapi.MediaGalleryItem{
		{
			ID: "r2", Kind: "drawn", SessionID: "s1", SessionTitle: "视觉画廊",
			Title: "图二", Prompt: "p2", Width: 120, Height: 120, MediaRef: "media://s1/b.png", CreatedAtUnix: now.Unix(),
		},
		{
			ID: "r1", Kind: "drawn", SessionID: "s1", SessionTitle: "视觉画廊",
			Title: "图一", Prompt: "p1", Width: 160, Height: 100, MediaRef: "media://s1/a.png", CreatedAtUnix: now.Add(-time.Minute).Unix(),
		},
	}

	m := locales.In("zh-Hans")
	tester := mountGalleryTester(t, h, 1100, 720, nil, nil, nil)
	tester.Frame()
	tester.Frame()

	if err := tester.Click("图二"); err != nil {
		t.Fatalf("click tile: %v", err)
	}
	tester.Frame()
	if !tester.HasText("1 / 2") {
		t.Fatalf("expected detail opened on r2 (1 / 2), texts=%v", tester.Texts())
	}

	// 聚焦改图输入框，键入文本并用 ←/→ 移动光标：绝不能翻图。
	if err := tester.Click(m.GalleryEditPlaceholder()); err != nil {
		t.Fatalf("focus edit bar: %v", err)
	}
	tester.Frame()
	tester.Type("abc")
	tester.Key(0, ui.KeyLeft)
	tester.Type("X")
	tester.Key(0, ui.KeyRight)
	tester.Type("Y")
	tester.Frame()
	if !tester.HasText("1 / 2") {
		t.Fatalf("arrow keys in focused edit bar must not navigate images, texts=%v", tester.Texts())
	}
	if got := tester.TextInputState().Text; got != "abXcY" {
		t.Fatalf("expected edit bar cursor movement to yield abXcY, got=%q", got)
	}

	// 聚焦态按 Esc 仅退焦不关闭详情。
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if !tester.HasText("1 / 2") {
		t.Fatalf("Escape while editing must blur instead of closing detail, texts=%v", tester.Texts())
	}

	// 退焦后快捷键自动恢复：→ 翻到 r1 (2 / 2)，Esc 关闭详情。
	tester.Key(0, ui.KeyRight)
	tester.Frame()
	if !tester.HasText("2 / 2") {
		t.Fatalf("expected Right arrow after blur to step to 2 / 2, texts=%v", tester.Texts())
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if _, ok := tester.Find(m.GalleryResizePanel()); ok {
		t.Fatal("expected Escape after blur to close detail immediately")
	}
	tester.Advance(320 * time.Millisecond)
	tester.Frame()
	if _, ok := tester.Find(m.GalleryCloseDetail()); ok {
		t.Fatal("expected detail fully unmounted after close flight")
	}
	assertCleanGallerySignals(t, tester)
}

func TestGalleryZeroRebuildOnThemeAndLocaleSwitch(t *testing.T) {
	h := newGalleryTestHarness(1100, 720)
	h.initialCtx = marshalJSON(galleryInitContext{OpenItemID: "r1"})
	h.setBitmap("media://s1/pic.png", makeSolidBitmap(160, 120, color.NRGBA{R: 80, G: 140, B: 220, A: 255}))
	h.items = []pluginapi.MediaGalleryItem{{
		ID: "r1", Kind: "drawn", SessionID: "s1", SessionTitle: "零重建测试",
		Title: "测试海报", Prompt: "poster prompt", Model: "GPT Image 1",
		Width: 160, Height: 120, MediaRef: "media://s1/pic.png", CreatedAtUnix: time.Now().Unix(),
	}}

	darkSig := ui.NewSignal(false)
	reducedSig := ui.NewSignal(false)
	mounts := 0
	mZH := locales.In("zh-Hans")
	tester := mountGalleryTester(t, h, 1100, 720, darkSig, reducedSig, &mounts)
	tester.Frame()
	tester.Frame()

	if mounts != 1 {
		t.Fatalf("expected 1 initial mount, got %d", mounts)
	}
	if err := tester.Click(mZH.GalleryEditPlaceholder()); err != nil {
		t.Fatalf("focus edit input: %v", err)
	}
	tester.Type("草稿保焦")
	tester.Frame()

	// 明暗渐变 + 减弱动效热切均不得重建画廊根子树。
	darkSig.Set(true)
	tester.Advance(60 * time.Millisecond)
	tester.Advance(240 * time.Millisecond)
	reducedSig.Set(true)
	tester.Frame()
	if mounts != 1 {
		t.Fatalf("theme/reduced switch must not rebuild gallery root: mounts=%d", mounts)
	}
	if got := tester.TextInputState().Text; got != "草稿保焦" {
		t.Fatalf("edit draft or focus lost during theme transition, input=%q", got)
	}

	// 语言热切 zh-Hans → en 原地更新详情标签。
	tester.SetLocale("en")
	tester.Frame()
	if mounts != 1 {
		t.Fatalf("locale switch must not rebuild gallery root: mounts=%d", mounts)
	}
	mEN := locales.In("en")
	if !tester.HasText(mEN.GalleryLocateChat()) || !tester.HasText(mEN.GalleryDetailPrompt()) {
		t.Fatalf("expected English detail labels after locale switch, texts=%v", tester.Texts())
	}
	assertCleanGallerySignals(t, tester)
}
