// panel_preview_image.go 负责图片头探测、防解压炸弹校验、跨平台降采样、SVG 矢量/预光栅化、macOS sips 通道与按需像素位图解码。
package preview

import (
	"bytes"
	"context"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
)

const (
	previewImageMaxSide         = 2400              // 预览位图最大边长（Retina 2x 屏对应 1200 pt，显著压低驻留内存与显存）
	previewImageHeaderMaxBytes  = 1 * 1024 * 1024   // 头部宽高探测最大读取字节数（防超长元数据扫完整文件）
	previewImageDirectMaxBytes  = 16 * 1024 * 1024  // 常规图免子进程直走 Go 降采样的体积阈值（16 MiB）
	previewImageDirectMaxPixels = 16 * 1000 * 1000  // 常规图免子进程直走 Go 降采样的像素阈值（16M）
	previewImageGoMaxBytes      = 64 * 1024 * 1024  // 跨平台纯 Go 解码的硬体积上限（64 MiB）
	maxPreviewImagePixel        = 64 * 1000 * 1000  // 纯 Go 解码像素总数上限（64M，防高压缩比解压炸弹 OOM）
	previewImageMacOSMaxBytes   = 256 * 1024 * 1024 // macOS sips 缩放通道硬体积上限（256 MiB）
	previewImageSIPSTimeout     = 8 * time.Second   // macOS sips 缩放单次执行超时
	previewSVGMaxBytes          = 4 * 1024 * 1024   // SVG 矢量预览体积上限（4 MiB，防超大畸形 XML 卡顿）
	previewSVGMaxLogicalSide    = 100000            // SVG 逻辑尺寸安全上限（防极端属性导致整数溢出）
)

type imagePreviewResult struct {
	Bitmap         *ui.Bitmap
	SVG            *ui.SVG
	ImgW           int
	ImgH           int
	ImgScaled      bool
	FallbackReason state.PreviewFallbackReason
	Canceled       bool
}

// IsImageDimensionsSafe 检查已知图片格式头部的像素总数是否处于纯 Go 安全解码阈值内。
func IsImageDimensionsSafe(raw []byte) bool {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return true
	}
	return cfg.Width > 0 && cfg.Height > 0 && int64(cfg.Width)*int64(cfg.Height) <= maxPreviewImagePixel
}

func probeImageHeader(filePath string) (w, h int, format string, ok bool) {
	f, err := os.Open(filePath)
	if err != nil {
		return 0, 0, "", false
	}
	defer f.Close()
	cfg, fmtName, err := image.DecodeConfig(io.LimitReader(f, previewImageHeaderMaxBytes))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return 0, 0, "", false
	}
	return cfg.Width, cfg.Height, fmtName, true
}

func probeImageDimsSIPS(parent context.Context, absImg string) (w, h int, ok bool) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, previewImageSIPSTimeout/2)
	defer cancel()
	out, err := exec.CommandContext(ctx, "sips", "-g", "pixelWidth", "-g", "pixelHeight", absImg).Output()
	if err != nil {
		return 0, 0, false
	}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if val, found := strings.CutPrefix(line, "pixelWidth:"); found {
			if n, convErr := strconv.Atoi(strings.TrimSpace(val)); convErr == nil && n > 0 {
				w = n
			}
		} else if val, found := strings.CutPrefix(line, "pixelHeight:"); found {
			if n, convErr := strconv.Atoi(strings.TrimSpace(val)); convErr == nil && n > 0 {
				h = n
			}
		}
	}
	return w, h, w > 0 && h > 0
}

func loadImagePreview(ctx context.Context, filePath string, size int64) imagePreviewResult {
	return loadImagePreviewWith(ctx, filePath, size, runtime.GOOS == "darwin", rasterizeScaledImageSIPS)
}

func loadImagePreviewWith(
	ctx context.Context,
	filePath string,
	size int64,
	allowSIPS bool,
	sipsFn func(context.Context, string, int) *ui.Bitmap,
) imagePreviewResult {
	if ctx != nil && ctx.Err() != nil {
		return imagePreviewResult{Canceled: true}
	}

	ext := strings.ToLower(filepath.Ext(filePath))
	if ext == ".svg" {
		return loadSVGPreviewWith(ctx, filePath, size, allowSIPS, sipsFn)
	}

	hardMaxBytes := int64(previewImageGoMaxBytes)
	if allowSIPS && sipsFn != nil {
		hardMaxBytes = previewImageMacOSMaxBytes
	}
	if size > hardMaxBytes {
		return imagePreviewResult{FallbackReason: state.PreviewFallbackImageTooLarge}
	}

	// AVIF / ICO 无纯 Go 解码器，跳过 Go 通道直接走平台 sips 转 PNG 解码。
	needsNative := ext == ".avif" || ext == ".ico"
	origW, origH, format, hasDim := 0, 0, "", false
	if !needsNative {
		origW, origH, format, hasDim = probeImageHeader(filePath)
	} else if allowSIPS && runtime.GOOS == "darwin" {
		if absImg, err := filepath.Abs(filePath); err == nil && absImg != "" {
			if sw, sh, ok := probeImageDimsSIPS(ctx, absImg); ok {
				origW, origH, hasDim = sw, sh, true
			}
		}
	}
	pixels := int64(origW) * int64(origH)
	pixelsTooLargeForGo := hasDim && pixels > maxPreviewImagePixel
	canDirectGo := !needsNative && size <= previewImageDirectMaxBytes && (!hasDim || pixels <= previewImageDirectMaxPixels)
	canFallbackGo := !needsNative && size <= previewImageGoMaxBytes && !pixelsTooLargeForGo

	var bmp *ui.Bitmap
	var decodeAttempted bool

	switch {
	case canDirectGo:
		decodeAttempted = true
		bmp = decodeImageFileScaled(filePath, previewImageMaxSide)
	case allowSIPS && size <= previewImageMacOSMaxBytes && sipsFn != nil:
		decodeAttempted = true
		bmp = sipsFn(ctx, filePath, previewImageMaxSide)
		if ctx != nil && ctx.Err() != nil {
			return imagePreviewResult{Canceled: true}
		}
		if bmp == nil && canFallbackGo {
			bmp = decodeImageFileScaled(filePath, previewImageMaxSide)
		}
	case canFallbackGo:
		decodeAttempted = true
		bmp = decodeImageFileScaled(filePath, previewImageMaxSide)
	default:
		reason := state.PreviewFallbackImageTooLarge
		if needsNative {
			reason = state.PreviewFallbackImageDecodeFailed
		}
		return imagePreviewResult{
			ImgW:           origW,
			ImgH:           origH,
			FallbackReason: reason,
		}
	}

	if ctx != nil && ctx.Err() != nil {
		return imagePreviewResult{Canceled: true}
	}
	if bmp == nil {
		reason := state.PreviewFallbackImageDecodeFailed
		if !needsNative && (!decodeAttempted || (hasDim && (size > previewImageGoMaxBytes || pixelsTooLargeForGo))) {
			reason = state.PreviewFallbackImageTooLarge
		}
		return imagePreviewResult{
			ImgW:           origW,
			ImgH:           origH,
			FallbackReason: reason,
		}
	}

	bmpW, bmpH := bmp.Size()
	dispW, dispH, scaled := resolveImageDisplayDims(origW, origH, format, hasDim, bmpW, bmpH)
	return imagePreviewResult{
		Bitmap:    bmp,
		ImgW:      dispW,
		ImgH:      dispH,
		ImgScaled: scaled,
	}
}

func loadSVGPreviewWith(
	ctx context.Context,
	filePath string,
	size int64,
	allowSIPS bool,
	sipsFn func(context.Context, string, int) *ui.Bitmap,
) imagePreviewResult {
	if size > previewSVGMaxBytes {
		return imagePreviewResult{FallbackReason: state.PreviewFallbackImageTooLarge}
	}
	raw, err := readFileLimited(filePath, previewSVGMaxBytes+1)
	if ctx != nil && ctx.Err() != nil {
		return imagePreviewResult{Canceled: true}
	}
	if err != nil {
		return imagePreviewResult{FallbackReason: state.PreviewFallbackImageDecodeFailed}
	}
	if int64(len(raw)) > previewSVGMaxBytes {
		return imagePreviewResult{FallbackReason: state.PreviewFallbackImageTooLarge}
	}
	if parsed, parseErr := ui.ParseSVG(raw); parseErr == nil && parsed != nil && len(parsed.Unsupported()) == 0 {
		sw, sh := parsed.Size()
		if !math.IsNaN(float64(sw)) && !math.IsInf(float64(sw), 0) &&
			!math.IsNaN(float64(sh)) && !math.IsInf(float64(sh), 0) &&
			sw > 0 && sh > 0 && sw <= previewSVGMaxLogicalSide && sh <= previewSVGMaxLogicalSide {
			w, h := max(1, int(math.Round(float64(sw)))), max(1, int(math.Round(float64(sh))))
			// 在后台同步预光栅一份高清位图，供滑行动画及超过 MyGo 4096px SVG 硬上限的高倍放大无缝回退裁剪绘制。
			rw, rh := svgFallbackRasterDims(w, h)
			var fallbackBmp *ui.Bitmap
			if rgba := parsed.Image(rw, rh, color.RGBA{R: 128, G: 128, B: 128, A: 255}); rgba != nil {
				fallbackBmp = ui.NewBitmap(rgba)
			}
			return imagePreviewResult{
				Bitmap: fallbackBmp,
				SVG:    parsed,
				ImgW:   w,
				ImgH:   h,
			}
		}
	}
	// 包含不支持滤镜/嵌入图或无固有尺寸的 SVG 在 macOS 下尝试回退 sips 光栅化。
	if allowSIPS && sipsFn != nil {
		bmp := sipsFn(ctx, filePath, previewImageMaxSide)
		if ctx != nil && ctx.Err() != nil {
			return imagePreviewResult{Canceled: true}
		}
		if bmp != nil {
			bw, bh := bmp.Size()
			return imagePreviewResult{Bitmap: bmp, ImgW: bw, ImgH: bh}
		}
	}
	return imagePreviewResult{FallbackReason: state.PreviewFallbackImageDecodeFailed}
}

func svgFallbackRasterDims(w, h int) (rw, rh int) {
	if w <= 0 || h <= 0 {
		return 1, 1
	}
	// 优先以 2x 高清光栅化（小图最多升至 1024px，大图限在 previewImageMaxSide 内）。
	scale := 2.0
	maxDim := float64(max(w, h))
	if maxDim*scale < 1024 {
		scale = min(8.0, 1024/maxDim)
	}
	if maxDim*scale > float64(previewImageMaxSide) {
		scale = float64(previewImageMaxSide) / maxDim
	}
	return max(1, int(math.Round(float64(w)*scale))), max(1, int(math.Round(float64(h)*scale)))
}

func (a *view) maybeStartPixelatedDecode(st *state.PreviewPanelState) {
	if st == nil || st.ImgScaled || st.Bitmap == nil || st.ImgView.SVG != nil ||
		st.ImgView.PixelatedBmp != nil || st.ImgView.PixelatedTried || st.Path == "" {
		return
	}
	if int64(st.ImgW)*int64(st.ImgH) > imagePixelatedMaxPix || !a.rt.HasDispatch() {
		return
	}
	st.ImgView.PixelatedTried = true
	gen := st.LoadGen
	filePath := st.Path
	ext := strings.ToLower(filepath.Ext(filePath))
	wantW, wantH := st.ImgW, st.ImgH
	parentCtx := st.LoadCtx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	update := a.rt.Dispatch
	go func() {
		if parentCtx.Err() != nil {
			return
		}
		var bmp *ui.Bitmap
		if ext == ".avif" || ext == ".ico" {
			if runtime.GOOS == "darwin" {
				bmp = rasterizeScaledImageSIPS(parentCtx, filePath, previewImageMaxSide)
			}
		} else {
			raw, err := readFileLimited(filePath, previewImageGoMaxBytes+1)
			if err == nil && int64(len(raw)) <= previewImageGoMaxBytes && IsImageDimensionsSafe(raw) {
				// DecodeBitmapScaled 不会在 remake 闭包里常驻原始文件字节，同时防止磁盘文件替换成大图 OOM。
				bmp, _ = ui.DecodeBitmapScaled(raw, previewImageMaxSide)
			}
		}
		if parentCtx.Err() != nil || bmp == nil {
			return
		}
		bw, bh := bmp.Size()
		if bw != wantW || bh != wantH {
			return
		}
		bmp.Pixelated()
		update(func() {
			if st.LoadGen != gen || st.Mode != state.PreviewImage {
				return
			}
			st.ImgView.PixelatedBmp = bmp
			a.signals.Notify(kit.DomainPanel)
			if a.host.WindowSyncer != nil {
				a.host.WindowSyncer.NotifyPopoutWindows()
			}
		})
	}()
}

func resolveImageDisplayDims(origW, origH int, format string, hasDim bool, bmpW, bmpH int) (dispW, dispH int, scaled bool) {
	if !hasDim || origW <= 0 || origH <= 0 {
		return bmpW, bmpH, false
	}
	// 仅 JPEG 存在 EXIF 90°/270° 旋转，避免 GIF 局部首帧尺寸小于逻辑画布时被误判为旋转或降采样。
	if format == "jpeg" && ((origW > origH && bmpW < bmpH) || (origW < origH && bmpW > bmpH)) {
		origW, origH = origH, origW
	}
	return origW, origH, origW > previewImageMaxSide || origH > previewImageMaxSide
}

func decodeImageFileScaled(filePath string, maxSide int) *ui.Bitmap {
	raw, err := readFileLimited(filePath, previewImageGoMaxBytes+1)
	if err != nil || int64(len(raw)) > previewImageGoMaxBytes || !IsImageDimensionsSafe(raw) {
		return nil
	}
	bmp, err := ui.DecodeBitmapScaled(raw, maxSide)
	if err != nil {
		return nil
	}
	return bmp
}

func rasterizeScaledImageSIPS(parent context.Context, imgPath string, maxSide int) *ui.Bitmap {
	absImg, err := filepath.Abs(imgPath)
	if err != nil || absImg == "" {
		return nil
	}
	tmpDir, err := os.MkdirTemp("", "plume-img-*")
	if err != nil {
		return nil
	}
	defer func() {
		if rmErr := os.RemoveAll(tmpDir); rmErr != nil {
			log.Printf("plume: preview remove temp dir %s: %v", tmpDir, rmErr)
		}
	}()
	outPNG := filepath.Join(tmpDir, "preview.png")
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, previewImageSIPSTimeout)
	defer cancel()
	args := []string{"-s", "format", "png"}
	origW, origH, _, ok := probeImageHeader(absImg)
	if !ok {
		origW, origH, ok = probeImageDimsSIPS(ctx, absImg)
	}
	// 仅在确认原图超边长或无法探测尺寸时传 -Z，绝不把 32x32 等小 .ico/.avif 强行放大至 2400px。
	if maxSide > 0 && (!ok || origW > maxSide || origH > maxSide) {
		args = append(args, "-Z", strconv.Itoa(maxSide))
	}
	args = append(args, absImg, "--out", outPNG)
	cmd := exec.CommandContext(ctx, "sips", args...)
	if err := cmd.Run(); err != nil {
		return nil
	}
	raw, err := readFileLimited(outPNG, previewImageGoMaxBytes+1)
	if err != nil || int64(len(raw)) > previewImageGoMaxBytes || !IsImageDimensionsSafe(raw) {
		return nil
	}
	bmp, err := ui.DecodeBitmapScaled(raw, maxSide)
	if err != nil {
		return nil
	}
	return bmp
}
