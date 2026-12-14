// panel_preview_image_view_test.go 覆盖图片预览几何计算、中心/指针缩放、边界夹紧、可见区裁剪、输入状态机与 SVG/AVIF/ICO 加载通道。
package preview

import (
	"context"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/ui/tokens/theme"
)

func TestComputeImageFitScale(t *testing.T) {
	// 16x16 小图标只缩不放，保持 100%。
	if got := computeImageFitScale(800, 600, 16, 16); got != 1 {
		t.Fatalf("小图标不应被放大，got=%v want=1", got)
	}
	// 7364x4603 高分壁纸在 980x620 视口中约 13%。
	got := computeImageFitScale(980, 620, 7364, 4603)
	pct := int(math.Round(float64(got) * 100))
	if pct != 13 {
		t.Fatalf("7364x4603 在 980x620 视口适应百分比应为 13%%，got=%d%% (scale=%v)", pct, got)
	}
	// 0 尺寸视口安全回退 1.0 不除零。
	if s := computeImageFitScale(0, 0, 100, 100); s != 1 {
		t.Fatalf("零视口应返回 1，got=%v", s)
	}
}

func TestZoomImageAtPointerCenterClampingAndHugePoster(t *testing.T) {
	iv := &ImageViewState{FittedScale: 0.25, LastViewW: 800, LastViewH: 600}
	viewW, viewH := float32(800), float32(600)
	ptrX, ptrY := float32(620), float32(180)
	imgW, imgH := 3200, 2400

	// 1. 以指针为中心放大时，指针下逻辑图像坐标保持不动。
	fromScale := effectiveImageScale(iv)
	imgBeforeX := (ptrX - (viewW/2 + iv.OffsetX)) / fromScale
	imgBeforeY := (ptrY - (viewH/2 + iv.OffsetY)) / fromScale

	zoomImageAt(iv, 2.0, viewW, viewH, ptrX, ptrY, true, true, imgW, imgH)
	afterScale := effectiveImageScale(iv)
	if math.Abs(float64(afterScale-0.5)) > 1e-4 {
		t.Fatalf("放大 2 倍后应为 0.5，got=%v", afterScale)
	}
	imgAfterX := (ptrX - (viewW/2 + iv.OffsetX)) / afterScale
	imgAfterY := (ptrY - (viewH/2 + iv.OffsetY)) / afterScale
	if math.Abs(float64(imgAfterX-imgBeforeX)) > 1e-2 || math.Abs(float64(imgAfterY-imgBeforeY)) > 1e-2 {
		t.Fatalf("以指针为中心缩放后不动点偏移：before=(%.2f,%.2f) after=(%.2f,%.2f)", imgBeforeX, imgBeforeY, imgAfterX, imgAfterY)
	}

	// 2. 无指针缩放（底栏按钮）按视口中心同步缩小偏移，绝不把平移后的图甩出视口外。
	iv.Scale = 16.0
	iv.HasCustomScale = true
	iv.OffsetX, iv.OffsetY = -8000, -6000
	zoomImageAt(iv, 1.0/16.0, viewW, viewH, 0, 0, false, true, imgW, imgH)
	if math.Abs(float64(iv.Scale-1.0)) > 1e-3 || math.Abs(float64(iv.OffsetX+500)) > 2 || math.Abs(float64(iv.OffsetY+375)) > 2 {
		t.Fatalf("中心缩回 1x 应等比缩放偏移为 (-500,-375)，got scale=%v off=(%.1f,%.1f)", iv.Scale, iv.OffsetX, iv.OffsetY)
	}

	// 3. 上下限钳制 5% .. 3200%。
	zoomImageAt(iv, 1000, viewW, viewH, ptrX, ptrY, true, true, imgW, imgH)
	if iv.Scale != imageZoomMax {
		t.Fatalf("缩放上限应钳制在 %v，got=%v", imageZoomMax, iv.Scale)
	}
	zoomImageAt(iv, 0.0001, viewW, viewH, ptrX, ptrY, true, true, imgW, imgH)
	if iv.Scale != imageZoomMin {
		t.Fatalf("缩放下限应钳制在 %v，got=%v", imageZoomMin, iv.Scale)
	}

	// 4. 非法倍率忽略不破坏状态。
	prev := iv.Scale
	zoomImageAt(iv, 0, viewW, viewH, ptrX, ptrY, true, true, imgW, imgH)
	zoomImageAt(iv, -2, viewW, viewH, ptrX, ptrY, true, true, imgW, imgH)
	zoomImageAt(iv, float32(math.NaN()), viewW, viewH, ptrX, ptrY, true, true, imgW, imgH)
	if iv.Scale != prev {
		t.Fatalf("非法倍率不应修改缩放值：prev=%v got=%v", prev, iv.Scale)
	}

	// 5. 超大海报（FittedScale < 0.05）：缩小绝不反向放大，双击精准到 100%。
	poster := &ImageViewState{FittedScale: 0.03, LastViewW: 500, LastViewH: 400}
	zoomImageAt(poster, 1.0/1.4, 500, 400, 250, 200, true, true, 16000, 10000)
	if poster.HasCustomScale && poster.Scale > 0.0301 {
		t.Fatalf("超大海报缩小操作绝不能反向放大至 0.05，got=%v", poster.Scale)
	}
	resetImageFit(poster)
	handleImagePointer(poster, 16000, 10000, ui.PointerEvent{Kind: ui.PointerPress, Button: 0, Clicks: 2, X: 250, Y: 200})
	if math.Abs(float64(poster.Scale-1.0)) > 1e-3 {
		t.Fatalf("超大海报适应态双击应精准落到 100%%，got=%v", poster.Scale)
	}
}

func TestComputeVisibleImageDrawClipsHighZoomAndGuardsNaN(t *testing.T) {
	vp := ui.Rect{X: 10, Y: 20, W: 600, H: 400}

	// 7364x4603 降采样到 2400x1500，放大到 3200% 时仅裁剪视口内可见区。
	src, dst, ok := computeVisibleImageDraw(vp, 7364, 4603, 2400, 1500, 32.0, 1200, -800)
	if !ok {
		t.Fatal("中心附近放大至 3200% 应可见")
	}
	if dst.X < vp.X || dst.Y < vp.Y || dst.X+dst.W > vp.X+vp.W+0.01 || dst.Y+dst.H > vp.Y+vp.H+0.01 {
		t.Fatalf("裁剪目标矩形超出视口：dst=%+v vp=%+v", dst, vp)
	}
	if src.X < 0 || src.Y < 0 || src.W <= 0 || src.H <= 0 || src.X+src.W > 2400.01 || src.Y+src.H > 1500.01 {
		t.Fatalf("映射源矩形超出位图像素边界：src=%+v", src)
	}

	// NaN / Inf 输入守卫必须返回不可见。
	if _, _, vis := computeVisibleImageDraw(vp, 100, 100, 100, 100, float32(math.NaN()), 0, 0); vis {
		t.Fatal("NaN scale 应被拦截返回 visible=false")
	}
	if _, _, vis := computeVisibleImageDraw(vp, 100, 100, 100, 100, 1.0, float32(math.Inf(1)), 0); vis {
		t.Fatal("Inf offset 应被拦截返回 visible=false")
	}
	// 完全拖出视口外时返回不可见。
	if _, _, vis := computeVisibleImageDraw(vp, 100, 100, 100, 100, 1.0, 2000, 2000); vis {
		t.Fatal("完全拖出视口外应返回 visible=false")
	}
}

func TestHandleImageViewportInputGesturesPanGuardsAndTripleClick(t *testing.T) {
	iv := &ImageViewState{
		FittedScale: 0.25,
		LastViewW:   800,
		LastViewH:   600,
	}
	imgW, imgH := 3200, 2400

	// 1. 适应态下左键单击不进入拖拽态（避免闪 CursorGrabbing 与拖偏小图）。
	handleImagePointer(iv, imgW, imgH, ui.PointerEvent{Kind: ui.PointerPress, Button: 0, Clicks: 1, X: 400, Y: 300})
	if iv.Dragging {
		t.Fatal("适应态图像完全在视口内时，单击不应进入拖拽态")
	}

	// 2. 离散鼠标滚轮向上放大启用 Gliding；精密触控板滚轮关闭 Gliding。
	handleImageScroll(iv, imgW, imgH, ui.ScrollEvent{DY: -160, X: 400, Y: 300, Precise: false})
	if !iv.HasCustomScale || iv.Scale <= 0.25 || !iv.Gliding {
		t.Fatalf("离散滚轮应放大并开启滑行：%+v", iv)
	}
	handleImageScroll(iv, imgW, imgH, ui.ScrollEvent{DY: -40, X: 400, Y: 300, Precise: true})
	if iv.Gliding {
		t.Fatal("精密触控板滚轮应关闭滑行即时跟手")
	}

	// 3. 触控板捏合关闭滑行即时跟手。
	before := iv.Scale
	handleImagePinch(iv, imgW, imgH, ui.Pinch{Scale: 1.5, X: 400, Y: 300})
	if iv.Scale <= before || iv.Gliding {
		t.Fatalf("Pinch 应放大且关闭滑行：before=%v got=%+v", before, iv)
	}

	// 4. 双击自定义缩放态复位回适应，快速三击绝不进入拖拽。
	handleImagePointer(iv, imgW, imgH, ui.PointerEvent{Kind: ui.PointerPress, Button: 0, Clicks: 2, X: 400, Y: 300})
	if iv.HasCustomScale || iv.Dragging || iv.OffsetX != 0 || iv.OffsetY != 0 {
		t.Fatalf("双击应复位回适应：%+v", iv)
	}
	handleImagePointer(iv, imgW, imgH, ui.PointerEvent{Kind: ui.PointerPress, Button: 0, Clicks: 3, X: 400, Y: 300})
	if iv.Dragging {
		t.Fatal("快速三击（Clicks==3）绝不应进入拖拽态")
	}

	// 5. 放大至 100% 后可拖拽平移且被边界夹紧，PointerCancel 强制清态。
	handleImagePointer(iv, imgW, imgH, ui.PointerEvent{Kind: ui.PointerPress, Button: 0, Clicks: 2, X: 400, Y: 300})
	handleImagePointer(iv, imgW, imgH, ui.PointerEvent{Kind: ui.PointerPress, Button: 0, Clicks: 1, X: 100, Y: 100})
	if !iv.Dragging || iv.Gliding {
		t.Fatalf("放大超过视口后单击应进入拖拽且关闭滑行：%+v", iv)
	}
	handleImagePointer(iv, imgW, imgH, ui.PointerEvent{Kind: ui.PointerMove, X: 145, Y: 130})
	if iv.OffsetX != 45 || iv.OffsetY != 30 {
		t.Fatalf("拖拽偏移不符预期：got=(%.1f,%.1f) want=(45,30)", iv.OffsetX, iv.OffsetY)
	}
	handleImagePointer(iv, imgW, imgH, ui.PointerEvent{Kind: ui.PointerMove, X: 99999, Y: 99999})
	if iv.OffsetX > 2000 || iv.OffsetY > 1600 {
		t.Fatalf("拖拽极端偏移应被夹紧保留可见边缘：got=(%.1f,%.1f)", iv.OffsetX, iv.OffsetY)
	}
	handleImagePointer(iv, imgW, imgH, ui.PointerEvent{Kind: ui.PointerCancel, Button: 1})
	if iv.Dragging {
		t.Fatal("收到 PointerCancel 必须强制退出拖拽态")
	}
}

func TestBuildImagePreviewPaneRenderAndInteractions(t *testing.T) {
	bmp := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 1200, 800)))
	a := &state.App{}
	h := &Host{}
	st := &TabState{
		Path:   "/tmp/photo.png",
		Mode:   ModeImage,
		Bitmap: bmp,
		ImgW:   1200,
		ImgH:   800,
	}
	h.setTabState(1, st)
	ref := statewf.PanelTabRef{ID: 1, Kind: string(state.PanelPreview)}
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			BuildPreviewPane(a, h, ref)
		})
	}, 640, 440)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	if !tester.HasText("1200 × 800") {
		t.Fatalf("图片预览底栏应展示分辨率，texts=%v", tester.Texts())
	}
	tester.Wheel(ui.Point{X: 320, Y: 200}, 0, -160, true, 0)
	if !st.ImgView.HasCustomScale {
		t.Fatal("滚轮缩放后应进入自定义缩放态")
	}
	tester.Pinch(ui.Point{X: 320, Y: 200}, 1.25)
	assertPreviewSignalHygiene(t, tester)
}

func TestLoadImagePreviewSVGAVIFAndICO(t *testing.T) {
	if !kit.IsPreviewImageExt(".svg") || !kit.IsPreviewImageExt(".avif") || !kit.IsPreviewImageExt(".ico") {
		t.Fatal("IsPreviewImageExt 应支持 .svg / .avif / .ico")
	}

	dir := t.TempDir()

	// 1. 合法 SVG 走原生矢量解析并同步生成高倍回退位图，防 MyGo drawSVG 4096 上限消失。
	svgPath := filepath.Join(dir, "icon.svg")
	svgBody := `<svg xmlns="http://www.w3.org/2000/svg" width="128" height="64" viewBox="0 0 128 64"><rect width="128" height="64" fill="#2f9268"/></svg>`
	if err := os.WriteFile(svgPath, []byte(svgBody), 0o644); err != nil {
		t.Fatal(err)
	}
	res := loadImagePreviewWith(context.Background(), svgPath, int64(len(svgBody)), false, nil)
	if res.SVG == nil || res.Bitmap == nil || res.ImgW != 128 || res.ImgH != 64 {
		t.Fatalf("合法 SVG 应解析为矢量源+回退位图 128x64，got svg=%v bmp=%v dims=%dx%d", res.SVG != nil, res.Bitmap != nil, res.ImgW, res.ImgH)
	}

	// 2. 显式 0 尺寸 SVG 拒绝直接返回不可绘制的空 SVG。
	zeroSVGPath := filepath.Join(dir, "zero.svg")
	zeroSVG := `<svg xmlns="http://www.w3.org/2000/svg" width="0" height="0"></svg>`
	if err := os.WriteFile(zeroSVGPath, []byte(zeroSVG), 0o644); err != nil {
		t.Fatal(err)
	}
	zeroRes := loadImagePreviewWith(context.Background(), zeroSVGPath, int64(len(zeroSVG)), false, nil)
	if zeroRes.SVG != nil || zeroRes.FallbackReason != FallbackImageDecodeFailed {
		t.Fatalf("0 尺寸 SVG 无 sips 时应返回 ImageDecodeFailed，got=%+v", zeroRes)
	}

	// 3. 超过 4 MiB 的 SVG 归类为 ImageTooLarge。
	tooBigSVG := loadImagePreviewWith(context.Background(), svgPath, previewSVGMaxBytes+1, false, nil)
	if tooBigSVG.SVG != nil || tooBigSVG.FallbackReason != FallbackImageTooLarge {
		t.Fatalf("超限 SVG 应归类为 ImageTooLarge，got=%+v", tooBigSVG)
	}

	// 4. 损坏 SVG 在无 sips 时回落 ImageDecodeFailed。
	badSVGPath := filepath.Join(dir, "broken.svg")
	if err := os.WriteFile(badSVGPath, []byte("<not-svg"), 0o644); err != nil {
		t.Fatal(err)
	}
	badRes := loadImagePreviewWith(context.Background(), badSVGPath, 8, false, nil)
	if badRes.SVG != nil || badRes.Bitmap != nil || badRes.FallbackReason != FallbackImageDecodeFailed {
		t.Fatalf("损坏 SVG 应归类为 ImageDecodeFailed，got=%+v", badRes)
	}

	// 5. AVIF / ICO 在 macOS sips 可用时走 sips 通道，不可用时优雅回落 ImageDecodeFailed。
	dummyBmp := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 64, 64)))
	for _, ext := range []string{".avif", ".ico"} {
		p := filepath.Join(dir, "sample"+ext)
		if err := os.WriteFile(p, []byte("mock-bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
		sipsCalled := false
		okRes := loadImagePreviewWith(context.Background(), p, 10, true, func(context.Context, string, int) *ui.Bitmap {
			sipsCalled = true
			return dummyBmp
		})
		if !sipsCalled || okRes.Bitmap == nil || okRes.ImgW != 64 || okRes.ImgH != 64 {
			t.Fatalf("%s 在 allowSIPS=true 时应经 sips 解码为 64x64，called=%v res=%+v", ext, sipsCalled, okRes)
		}
		noSips := loadImagePreviewWith(context.Background(), p, 10, false, nil)
		if noSips.Bitmap != nil || noSips.FallbackReason != FallbackImageDecodeFailed {
			t.Fatalf("%s 在非 macOS 下应回落 ImageDecodeFailed，got=%+v", ext, noSips)
		}
	}

	// 6. 棋盘格瓦片位图生成正常。
	tile := getCheckerTileBitmap()
	if tile == nil {
		t.Fatal("getCheckerTileBitmap 不应返回 nil")
	}
	tw, th := tile.Size()
	if tw != imageCheckerTileSide || th != imageCheckerTileSide {
		t.Fatalf("棋盘格瓦片尺寸不符预期：got=%dx%d want=%dx%d", tw, th, imageCheckerTileSide, imageCheckerTileSide)
	}
	_ = color.NRGBA{}
}
