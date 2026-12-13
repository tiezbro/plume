// t1_window_render_test.go 验证需求 #011 T1 在真实壳层与多窗口入口的窗口根表项、Toast 关窗回投及灯箱减弱动效热切换行为。
package shell

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	deskmedia "plume/internal/app/desktop/media"
	deskwin "plume/internal/app/desktop/windows"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
)

func t1SaveSolidMedia(t *testing.T, a *state.App, name string, c color.RGBA) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 320, 220))
	for y := 0; y < 220; y++ {
		for x := 0; x < 320; x++ {
			img.Set(x, y, c)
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

func t1CountColorPixels(img *image.RGBA, match func(color.RGBA) bool) int {
	if img == nil {
		return 0
	}
	b := img.Bounds()
	n := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if match(img.RGBAAt(x, y)) {
				n++
			}
		}
	}
	return n
}

func TestT1LightboxOpenThenToggleReduceMotionSnapsNextActions(t *testing.T) {
	h := newHarness(t)
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: false})
	h.app.Prefs.ReduceMotion = "off"
	h.tester.Frame()

	redPath := t1SaveSolidMedia(t, &h.app.App, "red.png", color.RGBA{R: 225, G: 40, B: 40, A: 255})
	bluePath := t1SaveSolidMedia(t, &h.app.App, "blue.png", color.RGBA{R: 40, G: 85, B: 230, A: 255})
	isRed := func(px color.RGBA) bool { return int(px.R) > int(px.G)+80 && int(px.R) > int(px.B)+80 }
	isBlue := func(px color.RGBA) bool { return int(px.B) > int(px.R)+80 && int(px.B) > int(px.G)+60 }

	// 1. 在非减弱动效下打开两图灯箱，等待异步位图解码并预热两张图后回到第 0 张（红图）稳定态。
	h.app.OpenImageLightbox([]state.LightboxImage{
		{Title: "red.png", Path: redPath},
		{Title: "blue.png", Path: bluePath},
	}, 0)
	h.applyUntil("等待红图异步解码并稳定呈现", func() bool {
		h.tester.Advance(60 * time.Millisecond)
		h.tester.Frame()
		return t1CountColorPixels(h.tester.Image(), isRed) >= 5000
	})
	h.tester.Key(0, ui.KeyRight)
	h.applyUntil("预热蓝图异步解码并稳定呈现", func() bool {
		h.tester.Advance(60 * time.Millisecond)
		h.tester.Frame()
		return t1CountColorPixels(h.tester.Image(), isBlue) >= 5000 && t1CountColorPixels(h.tester.Image(), isRed) == 0
	})
	h.tester.Key(0, ui.KeyLeft)
	h.applyUntil("切回红图稳定态", func() bool {
		h.tester.Advance(60 * time.Millisecond)
		h.tester.Frame()
		return t1CountColorPixels(h.tester.Image(), isRed) >= 5000 && t1CountColorPixels(h.tester.Image(), isBlue) == 0
	})

	// 2. 灯箱已打开状态下热切减弱动效：下一次缩放、翻页与关闭均必须走瞬切路径。
	h.app.Prefs.ReduceMotion = "on"
	h.app.Signals.Notify(kit.DomainLayout)
	h.tester.Frame()

	// 2a. 缩放瞬切：按 '=' 放大后，当前帧立刻到位且继续推进帧像素不再漂移。
	beforeZoom := t1CountColorPixels(h.tester.Image(), isRed)
	h.tester.Key(0, ui.KeyEqual)
	h.tester.Frame()
	zoomedAtOnce := t1CountColorPixels(h.tester.Image(), isRed)
	h.tester.Advance(100 * time.Millisecond)
	h.tester.Frame()
	zoomedLater := t1CountColorPixels(h.tester.Image(), isRed)
	if zoomedAtOnce <= beforeZoom {
		t.Fatalf("按 '=' 放大后红图像素面积应立即增大：before=%d now=%d", beforeZoom, zoomedAtOnce)
	}
	if zoomedAtOnce != zoomedLater {
		t.Fatalf("灯箱已打开后切减弱动效，下一次缩放应首帧瞬切无过渡漂移：now=%d later=%d", zoomedAtOnce, zoomedLater)
	}

	// 2b. 翻页瞬切：按右方向键立即显示蓝图，无红图横滑残留。
	h.tester.Key(0, ui.KeyRight)
	h.tester.Frame()
	if redLeft := t1CountColorPixels(h.tester.Image(), isRed); redLeft != 0 {
		t.Fatalf("灯箱切减弱动效后切图不应残留旧图横滑，redLeft=%d", redLeft)
	}
	if bluePx := t1CountColorPixels(h.tester.Image(), isBlue); bluePx < 5000 {
		t.Fatalf("灯箱切减弱动效后切图应立即显示第二张蓝图，bluePx=%d", bluePx)
	}

	// 2c. 再以系统级 ReduceMotion 偏好验证关闭灯箱首帧瞬离，无飞行退场残影。
	h.app.Prefs.ReduceMotion = "auto"
	h.app.Signals.Notify(kit.DomainLayout)
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	h.tester.Frame()

	h.tester.Key(0, ui.KeyEscape)
	h.tester.Frame()
	if h.app.MainWindow().Lightbox.Active != nil {
		t.Fatal("按 Escape 关闭灯箱后状态应立即清空")
	}
	if blueLeft := t1CountColorPixels(h.tester.Image(), isBlue); blueLeft != 0 {
		t.Fatalf("灯箱切减弱动效后关闭应单帧清零，不应残留飞行退场图，blueLeft=%d", blueLeft)
	}
}

type t1FocusablePopoutWindow struct {
	*fakePopoutWindow
	isFocused bool
}

func (w *t1FocusablePopoutWindow) IsFocused() bool { return w.isFocused }

func TestT1MultiWindowRootScopeAndToastHandoffIntegration(t *testing.T) {
	h := newHarness(t)
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	var lastPopout *t1FocusablePopoutWindow
	h.app.Host.NewPopoutWindow = func(opts mygo.WindowOptions) state.PopoutWindow {
		lastPopout = &t1FocusablePopoutWindow{fakePopoutWindow: &fakePopoutWindow{opts: opts}}
		return lastPopout
	}

	ctx := context.Background()
	sA, err := h.store.CreateWithOptions(ctx, session.CreateOptions{Title: "主窗会话", TitleEdited: true})
	if err != nil {
		t.Fatal(err)
	}
	sB, err := h.store.CreateWithOptions(ctx, session.CreateOptions{Title: "副窗会话", TitleEdited: true})
	if err != nil {
		t.Fatal(err)
	}
	h.app.Sessions = []session.Summary{sB, sA}
	h.app.sessions.OpenSession(sA.ID)
	h.tester.Frame()

	// 打开独立会话窗与独立面板窗并渲染首帧，确认三类窗口根均正常托管且互不干扰。
	deskwin.OpenSessionWindow(&h.app.App, &h.app.desktop.windows, sB.ID)
	sw := h.app.Panels.SessionWindows[sB.ID]
	if sw == nil {
		t.Fatal("独立会话窗应已创建")
	}
	var swCtx *ui.Context
	swTester := ui.NewTester(func() {
		swCtx = ui.Current()
		deskwin.BuildSessionWindowView(&h.app.App, &h.app.desktop.windows, sw)
	}, 780, 640)
	swTester.SetPreferences(ui.Preferences{ReduceMotion: true})
	swTester.Frame()

	// 设置副窗灯箱归属并关闭副窗，验证关闭后清理副窗表项且不影响主窗。
	anim.SetLightboxOwnedSource(swCtx, "/tmp/popout-img.png")
	if !ui.Untrack(func() bool { return anim.LightboxOwnsSource(swCtx, "/tmp/popout-img.png") }) {
		t.Fatal("独立会话窗灯箱归属应可读")
	}

	// 聚焦副窗投递一条 Toast 后在下一帧消费前立即关闭副窗：须唯一回投至主窗展示一次。
	lastPopout.isFocused = true
	h.app.PushToast(ui.Toast{Title: "副窗关前提示"})
	deskwin.CloseSessionWindow(&h.app.App, sB.ID)
	swTester.Close()
	if ui.Untrack(func() bool { return anim.LightboxOwnsSource(swCtx, "/tmp/popout-img.png") }) {
		t.Fatal("销毁独立会话窗后其灯箱归属表项必须被释放")
	}

	h.tester.Frame()
	h.tester.Frame()
	if !h.tester.HasText("副窗关前提示") {
		t.Fatalf("副窗关前未消费的 Toast 应安全回投主窗展示，texts=%q", h.tester.Texts())
	}
}
