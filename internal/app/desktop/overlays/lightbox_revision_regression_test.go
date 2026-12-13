// lightbox_revision_regression_test.go 回归同批浮层通知与位图完成通知驱动真实灯箱主图更新。
package overlays

import (
	"encoding/base64"
	"testing"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/desktop/media"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
)

func TestLightboxKeepsBatchedDomainAndBitmapVersions(t *testing.T) {
	a := &state.App{Prefs: state.DefaultPreferences(), DataDir: t.TempDir()}
	a.Prefs.ReduceMotion = "on"
	a.Composer.MediaBitmaps.Init()
	a.Composer.MediaBitmaps.Loading["ready.png"] = true
	// 缩略图先可用，主图稍后完成，沿生产完成入口写入缓存。
	raw, err := base64.StdEncoding.DecodeString(encodeSolidPNGBase64(t, 327, 247))
	if err != nil {
		t.Fatal(err)
	}
	bmp, err := ui.DecodeBitmap(raw)
	if err != nil {
		t.Fatal(err)
	}
	a.Composer.MediaBitmaps.Put(media.MediaThumbPath(media.MediaDir(a), "ready.png", 800), bmp, 8)
	var c *ui.Context
	tester := ui.NewTester(func() {
		c = ui.Current()
		newView(a, nil).buildImageLightbox()
	}, 1000, 700)
	t.Cleanup(tester.Close)
	a.OpenImageLightbox([]state.LightboxImage{{Path: "ready.png", Title: "Loading image"}}, 0)
	a.Signals.Notify(kit.DomainOverlays, kit.DomainOverlays)
	tester.Frame()
	// 使用明确缓存中的另一张主图，蓝色色块由 327×247 变成 180×120。
	raw, err = base64.StdEncoding.DecodeString(encodeSolidPNGBase64(t, 180, 120))
	if err != nil {
		t.Fatal(err)
	}
	full, err := ui.DecodeBitmap(raw)
	if err != nil {
		t.Fatal(err)
	}
	c.Post(func() {
		media.FinishMediaBitmapLoad(a, "ready.png", full, nil)
		a.Signals.Notify(kit.DomainOverlays, kit.DomainOverlays)
	})
	tester.Frame()
	frame := tester.Image()
	minX, maxX := frame.Bounds().Max.X, -1
	for y := frame.Bounds().Min.Y; y < frame.Bounds().Max.Y; y++ {
		for x := frame.Bounds().Min.X; x < frame.Bounds().Max.X; x++ {
			pixel := frame.RGBAAt(x, y)
			if pixel.B > 180 && pixel.R < 90 && pixel.G > 90 && pixel.G < 170 {
				minX, maxX = min(minX, x), max(maxX, x)
			}
		}
	}
	if width := maxX - minX + 1; width < 170 || width > 190 {
		t.Fatalf("原图完成与浮层通知合批后应展示 180px 原图，实际蓝色色块宽=%d", width)
	}
	if got := tester.Untracked(); len(got) != 0 {
		t.Fatalf("存在未跟踪信号读取：%v", got)
	}
	if got := tester.OwnedWrites(); len(got) != 0 {
		t.Fatalf("存在构建期信号写入：%v", got)
	}
	if got := tester.StaticEffects(); len(got) != 0 {
		t.Fatalf("存在无依赖响应式副作用：%v", got)
	}
}
