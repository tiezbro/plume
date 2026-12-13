// lightbox_save_regression_test.go 验证图片灯箱剪贴板写入失败时自动降级另存为。
package overlays

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	deskmedia "plume/internal/app/desktop/media"
	"plume/internal/app/state"
)

func assertReactiveClean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
	if st := tt.StaticEffects(); len(st) > 0 {
		t.Fatalf("static effects: %v", st)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("owned writes: %v", ow)
	}
}

func TestLightboxClipboardFailureFallsBackToSaveAs(t *testing.T) {
	dir := t.TempDir()
	updates := make(chan func(), 64)
	rt := state.NewRuntime(state.RuntimeOptions{DataDir: dir, Dispatch: func(fn func()) { updates <- fn }})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	a := &state.App{RT: rt, DataDir: dir}
	a.Prefs.ReduceMotion = "on"

	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			img.Set(x, y, color.RGBA{R: 40, G: 120, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	pngBytes := buf.Bytes()

	att, err := deskmedia.SaveImageAttachment(a, "shot.png", pngBytes, "image/png")
	if err != nil {
		t.Fatal(err)
	}
	saveDst := filepath.Join(t.TempDir(), "saved-shot.png")
	a.Host.WriteClipboardImage = func([]byte) error {
		return errors.New("clipboard unavailable")
	}
	a.Host.SaveFileDialog = func(mygo.SaveDialogOptions) (string, error) {
		return saveDst, nil
	}
	a.OpenImageLightbox([]state.LightboxImage{{Title: "shot.png", Path: att.MediaPath}}, 0)

	tester := ui.NewTester(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			newView(a, nil).buildImageLightbox()
		})
	}, 900, 640)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	assertReactiveClean(t, tester)

	if err := tester.Click("复制图片"); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	for {
		raw, err := os.ReadFile(saveDst)
		if err == nil && len(raw) == len(pngBytes) {
			assertReactiveClean(t, tester)
			return
		}
		select {
		case fn := <-updates:
			fn()
			tester.Frame()
		case <-deadline:
			t.Fatal("剪贴板失败后自动降级另存超时")
		}
	}
}

func TestLightboxLoadsAndExportsAbsoluteLocalImageAndInlineDataImage(t *testing.T) {
	workDir := t.TempDir()
	extDir := t.TempDir()
	a := &state.App{DataDir: t.TempDir()}
	a.Prefs.ReduceMotion = "on"

	img := image.NewRGBA(image.Rect(0, 0, 20, 20))
	for y := 0; y < 20; y++ {
		for x := 0; x < 20; x++ {
			img.Set(x, y, color.RGBA{R: 200, G: 80, B: 50, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	pngBytes := buf.Bytes()
	extPath := filepath.Join(extDir, "outside.png")
	if err := os.WriteFile(extPath, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	v := newView(a, nil)
	// 1. 文档/正文允许的本机绝对路径图片，在灯箱加载与导出复验中均应成功。
	if src, loading := v.markdownImageSourceState(workDir, extPath); src == nil || loading {
		t.Fatalf("工作区外安全本机绝对路径图片应在灯箱成功加载：src=%v loading=%v", src, loading)
	}
	gotRaw, err := v.readLightboxImageBytes(state.LightboxImage{Title: "outside.png", Path: extPath, Root: workDir})
	if err != nil || !bytes.Equal(gotRaw, pngBytes) {
		t.Fatalf("安全绝对路径图片导出读取失败：err=%v len=%d", err, len(gotRaw))
	}

	// 2. 导出复验仍必须拦截系统设备路径与敏感凭据路径。
	secretDir := filepath.Join(extDir, ".ssh")
	if err := os.MkdirAll(secretDir, 0o700); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(secretDir, "id_rsa")
	if err := os.WriteFile(secretFile, pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, blocked := range []string{"/dev/null", secretFile} {
		if src, _ := v.markdownImageSourceState(workDir, blocked); src != nil {
			t.Fatalf("危险路径 %q 不应在灯箱加载", blocked)
		}
		if _, err := v.readLightboxImageBytes(state.LightboxImage{Title: "bad", Path: blocked, Root: workDir}); err == nil {
			t.Fatalf("危险路径 %q 导出复验必须返回错误", blocked)
		}
	}

	// 3. 仅有内联 Data（Path 为空）的工具结果 PNG 与 SVG 图片在灯箱加载与导出均应正常。
	b64PNG := base64.StdEncoding.EncodeToString(pngBytes)
	if src, loading := v.inlineImageSourceState(b64PNG); src == nil || loading {
		t.Fatalf("纯 Data PNG 应在灯箱同步解码成功：src=%v loading=%v", src, loading)
	}
	rawInline, err := v.readLightboxImageBytes(state.LightboxImage{Title: "inline.png", Data: b64PNG})
	if err != nil || !bytes.Equal(rawInline, pngBytes) {
		t.Fatalf("纯 Data PNG 导出读取失败：err=%v len=%d", err, len(rawInline))
	}
	svgBytes := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"><rect width="16" height="16"/></svg>`)
	b64SVG := base64.StdEncoding.EncodeToString(svgBytes)
	if src, loading := v.inlineImageSourceState(b64SVG); src == nil || loading {
		t.Fatalf("纯 Data SVG 应在灯箱成功解析：src=%v loading=%v", src, loading)
	}
}

func TestLightboxHidesImageTitleAndKeepsTopRightToolbar(t *testing.T) {
	dir := t.TempDir()
	a := &state.App{DataDir: dir}
	a.Prefs.ReduceMotion = "on"

	srcImg := image.NewRGBA(image.Rect(0, 0, 640, 400))
	for y := 0; y < 400; y++ {
		for x := 0; x < 640; x++ {
			srcImg.Set(x, y, color.RGBA{R: 30, G: 225, B: 60, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, srcImg); err != nil {
		t.Fatal(err)
	}
	att, err := deskmedia.SaveImageAttachment(a, "hero.png", buf.Bytes(), "image/png")
	if err != nil {
		t.Fatal(err)
	}

	tester := ui.NewTester(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.RGB(255, 255, 255))).Children(func() {
			newView(a, nil).buildImageLightbox()
		})
	}, 1000, 700)
	tester.SetLocale("zh-Hans")

	const title = "剪贴板图片.png"
	a.OpenImageLightbox([]state.LightboxImage{{Title: title, Path: att.MediaPath}}, 0)
	tester.Frame()

	if slices.Contains(tester.Texts(), title) {
		t.Fatalf("图片放大灯箱不应渲染文件名文本节点 %q，当前文本=%q", title, tester.Texts())
	}
	// 真渲染像素校验：左上角（原顶栏文件名区域 X∈[0,400), Y∈[0,60)）应仅有均匀暗幕，不得出现亮色文字像素。
	rendered := tester.Image()
	bgPx := rendered.RGBAAt(2, 2)
	brightCount := 0
	for y := 0; y < 60; y++ {
		for x := 0; x < 400; x++ {
			px := rendered.RGBAAt(x, y)
			if int(px.R) > int(bgPx.R)+20 || int(px.G) > int(bgPx.G)+20 || int(px.B) > int(bgPx.B)+20 {
				brightCount++
			}
		}
	}
	if brightCount != 0 {
		t.Fatalf("灯箱左上角应无文件名文字渲染，但检测到 %d 个亮像素（背景色=%+v）", brightCount, bgPx)
	}
	closeRect, ok := tester.Find("关闭图片预览")
	if !ok {
		t.Fatal("图片放大灯箱右上角关闭按钮未渲染")
	}
	if closeRect.X <= 800 || closeRect.Y >= 80 {
		t.Fatalf("右上角工具条位置异常，关闭按钮矩形=%+v", closeRect)
	}
	if err := tester.Click("关闭图片预览"); err != nil {
		t.Fatalf("点击关闭按钮失败: %v", err)
	}
	tester.Frame()
	if a.MainWindow().Lightbox.Active != nil {
		t.Fatal("点击关闭按钮后应关闭灯箱")
	}
}
