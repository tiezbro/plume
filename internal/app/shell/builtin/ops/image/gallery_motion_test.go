package image

import (
	"image"
	"image/color"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/ops/image"
	"plume/internal/ui/tokens/theme"
)

func colorPixelBounds(img *image.RGBA, match func(color.RGBA) bool) (rect ui.Rect, count int) {
	if img == nil {
		return ui.Rect{}, 0
	}
	return colorPixelBoundsIn(img, img.Bounds(), match)
}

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
	dir := t.TempDir()
	bmpOrange, _ := writeTestMediaPNG(t, dir, "orange.png", 960, 600, color.NRGBA{R: 245, G: 110, B: 20, A: 255})
	bmpBlue, _ := writeTestMediaPNG(t, dir, "blue.png", 600, 600, color.NRGBA{R: 35, G: 110, B: 230, A: 255})
	bmps := map[string]*ui.Bitmap{"orange.png": bmpOrange, "blue.png": bmpBlue}

	app := &state.App{DataDir: dir}
	app.Prefs.ReduceMotion = "off"
	plg := newGalleryTestPlugin(t, app, &Host{
		MediaThumbBitmapState: func(path string, _ int) (*ui.Bitmap, bool) { return bmps[path], false },
		MediaBitmapState:      func(path string) (*ui.Bitmap, bool) { return bmps[path], false },
	})
	now := time.Now()
	if err := plg.Store().Add(
		domain.Record{
			ID: "r1", SessionID: "s1", AskText: "橙色主图", Prompt: "bright orange hero",
			Width: 960, Height: 600, MediaPath: "orange.png", CreatedAt: now,
		},
		domain.Record{
			ID: "r2", SessionID: "s1", AskText: "蓝色配图", Prompt: "blue companion",
			Width: 600, Height: 600, MediaPath: "blue.png", CreatedAt: now.Add(-time.Minute),
		},
	); err != nil {
		t.Fatalf("add records: %v", err)
	}

	m := locales.In("zh-Hans")
	tester := ui.NewTester(func() {
		pal := theme.Compute(false, theme.AccentBlue, 0.6)
		pal.Reduced = app.ReduceMotion()
		plg.BuildRailPage(m, galleryRailPageID, 1100, 720)
	}, 1100, 720)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	albumImg := tester.Image()
	tileBox, tileCount := colorPixelBounds(albumImg, isWarmOrange)
	if tileCount == 0 || tileBox.W <= 0 {
		t.Fatalf("expected orange tile rendered in album, count=%d box=%+v", tileCount, tileBox)
	}

	// 详情页右侧信息栏（宽度 galleryPanelDefaultW）内的生成链路也会渲染 44×44 橙色缩略图，
	// 采样详情舞台与飞行过程像素时限定在左侧主舞台区域，避免把右侧谱系缩略图计入主图包围盒。
	stageArea := image.Rect(0, 0, 1100-int(galleryPanelDefaultW), 720)

	// 点击相册中的橙色图块，进入详情放大动画。
	if err := tester.Click("橙色主图"); err != nil {
		t.Fatalf("click tile: %v", err)
	}
	tester.Frame()
	// 首帧建立起点（startPending），推进 16ms 定锚后再推进 64ms 采样中段飞行画面。
	tester.Advance(16 * time.Millisecond)
	tester.Frame()
	tester.Advance(64 * time.Millisecond)
	tester.Frame()
	midOpenImg := tester.Image()
	midOpenBox, midOpenCount := colorPixelBoundsIn(midOpenImg, stageArea, isWarmOrange)

	// 推进至 420ms，确保 300ms 飞行完全落定。
	tester.Advance(360 * time.Millisecond)
	tester.Frame()
	settledImg := tester.Image()
	stageBox, stageCount := colorPixelBoundsIn(settledImg, stageArea, isWarmOrange)

	if stageCount == 0 || stageBox.W <= tileBox.W+60 {
		t.Fatalf("expected settled stage image noticeably larger than tile: tile=%+v stage=%+v", tileBox, stageBox)
	}
	if midOpenCount == 0 {
		t.Fatal("expected orange image visible during mid-open flight")
	}
	if midOpenBox.W <= tileBox.W+4 || midOpenBox.W >= stageBox.W-8 {
		t.Fatalf("expected smooth intermediate zoom width during open flight: tileW=%.1f midW=%.1f stageW=%.1f",
			tileBox.W, midOpenBox.W, stageBox.W)
	}

	// 按 Esc 关闭详情：逻辑状态立即清空，同时播放飞回缩略图动画。
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if plg.HasRailPageOverlay() || plg.openMedia != "" {
		t.Fatalf("expected detail logical state closed immediately on Escape: overlay=%v media=%q",
			plg.HasRailPageOverlay(), plg.openMedia)
	}
	tester.Advance(16 * time.Millisecond)
	tester.Frame()
	tester.Advance(64 * time.Millisecond)
	tester.Frame()
	midCloseImg := tester.Image()
	midCloseBox, midCloseCount := colorPixelBoundsIn(midCloseImg, stageArea, isWarmOrange)
	if midCloseCount == 0 || midCloseBox.W <= tileBox.W+4 || midCloseBox.W >= stageBox.W-8 {
		t.Fatalf("expected smooth intermediate zoom width during close return flight: tileW=%.1f midCloseW=%.1f stageW=%.1f",
			tileBox.W, midCloseBox.W, stageBox.W)
	}

	tester.Advance(360 * time.Millisecond)
	tester.Frame()
	afterCloseImg := tester.Image()
	restoredBox, _ := colorPixelBounds(afterCloseImg, isWarmOrange)
	if diff := restoredBox.W - tileBox.W; diff < -2 || diff > 2 {
		t.Fatalf("expected tile restored cleanly after close flight: tile=%+v restored=%+v", tileBox, restoredBox)
	}

	// ReduceMotion=on 时点图应单帧瞬切，不留中段飞行。
	app.Prefs.ReduceMotion = "on"
	if err := tester.Click("橙色主图"); err != nil {
		t.Fatalf("click tile with reduce motion: %v", err)
	}
	tester.Frame()
	instantOpenBox, _ := colorPixelBoundsIn(tester.Image(), stageArea, isWarmOrange)
	if diff := instantOpenBox.W - stageBox.W; diff < -2 || diff > 2 {
		t.Fatalf("expected instant jump to stage under ReduceMotion: instant=%+v stage=%+v", instantOpenBox, stageBox)
	}

	// 点击详情舞台主图放大到全屏灯箱时，应透传主图舞台的精确起点矩形与圆角。
	if err := tester.Click(m.GalleryZoom()); err != nil {
		t.Fatalf("click stage zoom: %v", err)
	}
	tester.Frame()
	if app.MainWindow().Lightbox.Active == nil || len(app.MainWindow().Lightbox.Active.Images) != 1 {
		t.Fatalf("expected lightbox opened from stage, got %+v", app.MainWindow().Lightbox.Active)
	}
	gotOrigin := app.MainWindow().Lightbox.Active.Images[0].OriginRect
	if gotOrigin.W <= 0 || gotOrigin.H <= 0 {
		t.Fatalf("expected non-empty OriginRect passed to lightbox, got %+v", gotOrigin)
	}
	if diff := gotOrigin.W - stageBox.W; diff < -3 || diff > 3 {
		t.Fatalf("expected lightbox OriginRect width to match stage: origin=%+v stage=%+v", gotOrigin, stageBox)
	}
}
