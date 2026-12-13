// media_async_regression_test.go 覆盖 ISS-01/03/04/13：内联 2K 图零主线程同步解码、降采样 LRU 与气泡缩略图内存兜底首帧直出。
package media

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
)

func TestActiveDraftMediaKeepsUnsavedWindowUntilClosed(t *testing.T) {
	a := &state.App{CurrentID: "main"}
	sw := &state.SessionPopoutWindow{SessionID: "popout"}
	a.Panels.SessionWindows = map[string]*state.SessionPopoutWindow{sw.SessionID: sw}
	sw.EnsurePane().Composer.Attachments = []state.PendingAttachment{{MediaPath: "window.png"}}
	a.Composer.Attachments = []state.PendingAttachment{{MediaPath: "main.png"}}
	a.SaveSessionDraft("saved", state.SessionDraft{Attachments: []state.PendingAttachment{{MediaPath: "saved.png"}}})
	if keep := newView(a).activeDraftMediaKeepSet(); !keep["window.png"] || !keep["saved.png"] || !keep["main.png"] {
		t.Errorf("未覆盖当前全部草稿 %v", keep)
	}
	delete(a.Panels.SessionWindows, sw.SessionID)
	if keep := newView(a).activeDraftMediaKeepSet(); keep["window.png"] || !keep["saved.png"] || !keep["main.png"] {
		t.Fatalf("关闭独立窗后应只释放该窗独占的媒体 %v", keep)
	}
}

func encodeTestRectPNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func newSyncDispatchQueue(t *testing.T) (dispatch func(func()), drain func(timeout time.Duration, cond func() bool)) {
	t.Helper()
	var mu sync.Mutex
	var q []func()
	notify := make(chan struct{}, 64)
	dispatch = func(fn func()) {
		mu.Lock()
		q = append(q, fn)
		mu.Unlock()
		select {
		case notify <- struct{}{}:
		default:
		}
	}
	drain = func(timeout time.Duration, cond func() bool) {
		deadline := time.Now().Add(timeout)
		for {
			mu.Lock()
			pending := q
			q = nil
			mu.Unlock()
			for _, fn := range pending {
				fn()
			}
			if cond() {
				return
			}
			rem := time.Until(deadline)
			if rem <= 0 {
				t.Fatalf("等待异步媒体任务超时 (%v)", timeout)
			}
			select {
			case <-notify:
			case <-time.After(min(rem, 15*time.Millisecond)):
			}
		}
	}
	return dispatch, drain
}

func TestMediaInlineThumbBitmapStateZeroSyncDecodeAndDownscale(t *testing.T) {
	dispatch, drain := newSyncDispatchQueue(t)
	rt := state.NewRuntime(state.RuntimeOptions{Dispatch: dispatch})
	defer rt.Close(time.Second, nil, nil)
	app := &state.App{DataDir: t.TempDir(), RT: rt}

	// 准备 12 张 1920x1080 纯内联 base64 视频帧，模拟视频分析会话首帧批量进入视口。
	frames := make([]string, 12)
	for i := range frames {
		raw := encodeTestRectPNG(t, 1920, 1080, color.RGBA{R: uint8(20 * i), G: 110, B: 200, A: 255})
		frames[i] = base64.StdEncoding.EncodeToString(raw)
	}

	start := time.Now()
	for i, b64 := range frames {
		src, loading := MediaInlineThumbBitmapState(app, "", b64, "image/png", state.MediaThumbCardMax)
		if src != nil || !loading {
			t.Fatalf("第 %d 张内联 2K 图首帧必须异步加载不阻塞主线程：src=%v loading=%v", i, src, loading)
		}
	}
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("12 张 2K 内联图主线程派发耗时过长 (%v)，疑似主线程做了同步解码或全量哈希", elapsed)
	}

	drain(5*time.Second, func() bool {
		for _, b64 := range frames {
			src, loading := MediaInlineThumbBitmapState(app, "", b64, "image/png", state.MediaThumbCardMax)
			if src == nil || loading {
				return false
			}
		}
		return true
	})

	for i, b64 := range frames {
		src, loading := MediaInlineThumbBitmapState(app, "", b64, "image/png", state.MediaThumbCardMax)
		if loading || src == nil {
			t.Fatalf("第 %d 张内联图解码完成后应命中缓存", i)
		}
		bmp, ok := src.(*ui.Bitmap)
		if !ok || bmp == nil {
			t.Fatalf("第 %d 张内联图应返回 *ui.Bitmap，got=%T", i, src)
		}
		w, h := bmp.Size()
		if w > state.MediaThumbCardMax || h > state.MediaThumbCardMax {
			t.Fatalf("第 %d 张内联缩略图应降采样至 <=%dpx，got=%dx%d", i, state.MediaThumbCardMax, w, h)
		}
	}
	if app.Composer.MediaBitmaps.TotalBytes <= 0 || app.Composer.MediaBitmaps.TotalBytes > 16*1024*1024 {
		t.Fatalf("12 张降采样缩略图应受字节预算约束且显著小于全分辨率：totalBytes=%d", app.Composer.MediaBitmaps.TotalBytes)
	}
}

func TestMediaThumbMemoryFallbackZeroBlankFrameAndGeneratingGuard(t *testing.T) {
	dataDir := t.TempDir()
	dispatch, drain := newSyncDispatchQueue(t)
	rt := state.NewRuntime(state.RuntimeOptions{Dispatch: dispatch})
	defer rt.Close(time.Second, nil, nil)
	app := &state.App{DataDir: dataDir, RT: rt}

	// 写入真实媒体原图并模拟刚粘贴截图：原图已在内存 LRU，且后台正在生成 .800.jpg 缩略图。
	relName := "shot_test.png"
	mediaDir := filepath.Join(dataDir, "session-media")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw := encodeTestRectPNG(t, 400, 300, color.RGBA{R: 90, G: 180, B: 120, A: 255})
	if err := os.WriteFile(filepath.Join(mediaDir, relName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	origBmp, err := ui.DecodeBitmap(raw)
	if err != nil {
		t.Fatal(err)
	}
	app.Composer.MediaBitmaps.PutWithBudget(relName, origBmp, maxMediaBitmapEntries, maxMediaBitmapBytes)
	app.Composer.MediaBitmaps.Init()
	app.Composer.MediaBitmaps.Generating[relName] = true

	// 1. 气泡首帧请求 800px 缩略图：即使 .800.jpg 尚未写盘，也必须 0ms 立即回退返回内存原图，且绝不记入 Failed！
	thumbKey := MediaThumbPath(mediaDir, relName, state.MediaThumbLargeMax)
	bmp, loading := MediaThumbBitmapState(app, relName, state.MediaThumbLargeMax)
	if bmp != origBmp {
		t.Fatalf("缩略图生成中应 0ms 回退返回内存已预热原图（零灰框），got=%v loading=%v", bmp, loading)
	}
	if app.Composer.MediaBitmaps.Failed[thumbKey] {
		t.Fatal("Generating 期间绝不可把尚未写完的缩略图误记入 Failed 集合")
	}

	// 2. 解除 Generating 后请求 800px，后台按需生成并落盘，随后 Bump 版本号可供气泡无缝原地升级。
	delete(app.Composer.MediaBitmaps.Generating, relName)
	vBefore := app.Composer.MediaBitmaps.EnsureVersion().Peek()
	bmp2, _ := MediaThumbBitmapState(app, relName, state.MediaThumbLargeMax)
	if bmp2 != origBmp {
		t.Fatalf("异步生成期间仍应持续展示兜底原图不闪灰框，got=%v", bmp2)
	}
	drain(5*time.Second, func() bool {
		_, ok := app.Composer.MediaBitmaps.Get(thumbKey)
		return ok
	})
	if app.Composer.MediaBitmaps.EnsureVersion().Peek() <= vBefore {
		t.Fatal("缩略图生成回填后必须递增 MediaBitmaps 版本号信号以触发气泡局部刷新")
	}
	gotFinal, loadingFinal := MediaThumbBitmapState(app, relName, state.MediaThumbLargeMax)
	if loadingFinal || gotFinal == nil {
		t.Fatalf("就绪后应直接返回 800px 缩略图：bmp=%v loading=%v", gotFinal, loadingFinal)
	}
}

func TestImageSourceNeverReturnsTypedNil(t *testing.T) {
	dispatch, _ := newSyncDispatchQueue(t)
	rt := state.NewRuntime(state.RuntimeOptions{Dispatch: dispatch})
	defer rt.Close(time.Second, nil, nil)
	dataDir := t.TempDir()
	mediaDir := filepath.Join(dataDir, "session-media")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw := encodeTestRectPNG(t, 64, 64, color.RGBA{R: 30, G: 120, B: 210, A: 255})
	if err := os.WriteFile(filepath.Join(mediaDir, "pending.png"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	app := &state.App{DataDir: dataDir, RT: rt}

	if src, loading := ResolveLightboxSource(app, state.LightboxImage{Path: "pending.png"}); src != nil || !loading {
		t.Fatalf("异步加载期间 ResolveLightboxSource 必须返回 untyped nil 而非 typed-nil：src=%#v loading=%v", src, loading)
	}
	if src, loading := InlineImageSourceState(app, base64.StdEncoding.EncodeToString(raw)); src != nil || !loading {
		t.Fatalf("异步加载期间 InlineImageSourceState 必须返回 untyped nil：src=%#v loading=%v", src, loading)
	}
	if src, loading := MediaInlineThumbBitmapState(app, "pending.png", "", "image/png", state.MediaThumbCardMax); src != nil || !loading {
		t.Fatalf("异步加载期间 MediaInlineThumbBitmapState 必须返回 untyped nil：src=%#v loading=%v", src, loading)
	}
	// 无效 SVG 也不得产生 typed-nil (*ui.SVG)(nil)。
	badSVG := base64.StdEncoding.EncodeToString([]byte("<svg><broken"))
	if src, _ := InlineImageSourceState(app, badSVG); src != nil {
		t.Fatalf("无效内联 SVG 不得返回 typed-nil：src=%#v", src)
	}
}
