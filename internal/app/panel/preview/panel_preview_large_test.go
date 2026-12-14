// panel_preview_large_test.go 验证大图片降采样/防炸弹/通道回退与大文本流式首尾读取及 UTF-8 边界处理。
package preview

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

func writeSolidPNG(t *testing.T, path string, w, h int) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	// 仅涂四个角和中心，避免测试里整张大图像素循环拖慢耗时，PNG 压缩后体积很小。
	c := color.RGBA{R: 48, G: 120, B: 220, A: 255}
	img.SetRGBA(0, 0, c)
	img.SetRGBA(w-1, h-1, c)
	img.SetRGBA(w/2, h/2, c)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode(%dx%d): %v", w, h, err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write png: %v", err)
	}
}

func writePaddedLargeJPEG(t *testing.T, path string, w, h int, minBytes int) int64 {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.SetRGBA(0, 0, color.RGBA{R: 200, G: 80, B: 60, A: 255})
	var base bytes.Buffer
	if err := jpeg.Encode(&base, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	src := base.Bytes()
	if len(src) < 2 || src[0] != 0xFF || src[1] != 0xD8 {
		t.Fatalf("unexpected jpeg header")
	}
	// 在合法 JPEG 流之后追加填充字节至目标大小，使 SOF 与 SOS 位于文件开头（与真实大壁纸一致），
	// 同时 Go image/jpeg 与 macOS sips 均能完整合法解码。
	var out bytes.Buffer
	out.Grow(minBytes + 4096)
	out.Write(src)
	if pad := minBytes - out.Len(); pad > 0 {
		out.Write(bytes.Repeat([]byte{0x00}, pad))
	}
	if err := os.WriteFile(path, out.Bytes(), 0o644); err != nil {
		t.Fatalf("write large jpeg: %v", err)
	}
	return int64(out.Len())
}

func fakePNGHeaderBytes(w, h uint32) []byte {
	// 最小 PNG 签名 + 带合法 CRC32 的 IHDR 头部，供 image.DecodeConfig 零全量解码读尺寸。
	buf := make([]byte, 33)
	copy(buf[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	binary.BigEndian.PutUint32(buf[8:12], 13)
	copy(buf[12:16], "IHDR")
	binary.BigEndian.PutUint32(buf[16:20], w)
	binary.BigEndian.PutUint32(buf[20:24], h)
	buf[24] = 8 // bit depth
	buf[25] = 2 // RGB
	binary.BigEndian.PutUint32(buf[29:33], crc32.ChecksumIEEE(buf[12:29]))
	return buf
}

func fakeBMPHeaderBytes(w, h uint32) []byte {
	// 最小 BITMAPINFOHEADER（54 字节）供 x/image/bmp DecodeConfig 读取尺寸。
	buf := make([]byte, 54)
	buf[0], buf[1] = 'B', 'M'
	binary.LittleEndian.PutUint32(buf[2:6], 54)
	binary.LittleEndian.PutUint32(buf[10:14], 54)
	binary.LittleEndian.PutUint32(buf[14:18], 40)
	binary.LittleEndian.PutUint32(buf[18:22], w)
	binary.LittleEndian.PutUint32(buf[22:26], h)
	binary.LittleEndian.PutUint16(buf[26:28], 1)
	binary.LittleEndian.PutUint16(buf[28:30], 24)
	return buf
}

func TestLoadImagePreviewScalesLargeResolutionAndPreservesOriginalDims(t *testing.T) {
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "wallpaper.png")
	writeSolidPNG(t, imgPath, 3600, 2400)
	info, err := os.Stat(imgPath)
	if err != nil {
		t.Fatal(err)
	}

	res := loadImagePreviewWith(context.Background(), imgPath, info.Size(), false, nil)
	if res.Bitmap == nil {
		t.Fatalf("应成功降采样 3600x2400 PNG，fallback=%v", res.FallbackReason)
	}
	bw, bh := res.Bitmap.Size()
	if bw != 2400 || bh != 1600 {
		t.Fatalf("降采样后位图应为 2400x1600，实际=%dx%d", bw, bh)
	}
	if res.ImgW != 3600 || res.ImgH != 2400 || !res.ImgScaled {
		t.Fatalf("应保留原图分辨率 3600x2400 并标记 ImgScaled=true，实际=%dx%d scaled=%v", res.ImgW, res.ImgH, res.ImgScaled)
	}
}

func TestLoadImagePreviewOver16MiBLoadsAndFallsBackCleanly(t *testing.T) {
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "big_wallpaper.jpg")
	size := writePaddedLargeJPEG(t, imgPath, 640, 360, 17*1024*1024)
	if size <= previewImageDirectMaxBytes {
		t.Fatalf("测试夹具应大于 16 MiB，实际=%d", size)
	}

	// 1. 非 macOS 路径（≤ 64 MiB）直接经 Go 通道解码成功。
	goRes := loadImagePreviewWith(context.Background(), imgPath, size, false, nil)
	if goRes.Bitmap == nil {
		t.Fatalf("17 MiB 合法 JPEG 应在纯 Go 通道解码成功，fallback=%v", goRes.FallbackReason)
	}
	if goRes.ImgW != 640 || goRes.ImgH != 360 || goRes.ImgScaled {
		t.Fatalf("640x360 不应被放大且应保留尺寸，实际=%dx%d scaled=%v", goRes.ImgW, goRes.ImgH, goRes.ImgScaled)
	}

	// 2. macOS sips 失败时，若仍在 64 MiB & 64M px 内，应自动回退纯 Go 通道。
	sipsCalled := false
	fbRes := loadImagePreviewWith(context.Background(), imgPath, size, true, func(context.Context, string, int) *ui.Bitmap {
		sipsCalled = true
		return nil
	})
	if !sipsCalled || fbRes.Bitmap == nil {
		t.Fatalf("sips 失败后应自动回退纯 Go 通道：sipsCalled=%v bmp=%v", sipsCalled, fbRes.Bitmap != nil)
	}

	// 3. 在真实 macOS 环境下直接调用 rasterizeScaledImageSIPS，验证小图不放大且大图准确缩小到 2400。
	if runtime.GOOS == "darwin" {
		bmp := rasterizeScaledImageSIPS(context.Background(), imgPath, previewImageMaxSide)
		if bmp == nil {
			t.Fatal("macOS 真实 rasterizeScaledImageSIPS 应成功解码 17 MiB 图片")
		}
		if bw, bh := bmp.Size(); bw != 640 || bh != 360 {
			t.Fatalf("sips 不应放大小图：期望 640x360，实际=%dx%d", bw, bh)
		}
		largePath := filepath.Join(dir, "large_3200.png")
		writeSolidPNG(t, largePath, 3200, 1800)
		largeBmp := rasterizeScaledImageSIPS(context.Background(), largePath, previewImageMaxSide)
		if largeBmp == nil {
			t.Fatal("macOS 真实 rasterizeScaledImageSIPS 应成功缩放 3200x1800 大图")
		}
		if bw, bh := largeBmp.Size(); bw != 2400 || bh != 1350 {
			t.Fatalf("sips 应将 3200x1800 缩小至 2400x1350，实际=%dx%d", bw, bh)
		}
	}
}

func TestLoadImagePreviewClassifiesTooLargeAndCorruptImages(t *testing.T) {
	dir := t.TempDir()

	// 1. 100M 像素 PNG 头（解压炸弹）必须被 IsImageDimensionsSafe 拦截且归类为 ImageTooLarge。
	bombBytes := fakePNGHeaderBytes(10000, 10000)
	if IsImageDimensionsSafe(bombBytes) {
		t.Fatal("10000x10000 PNG 应被 IsImageDimensionsSafe 拒绝")
	}
	bombPath := filepath.Join(dir, "bomb.png")
	if err := os.WriteFile(bombPath, bombBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	bombRes := loadImagePreviewWith(context.Background(), bombPath, int64(len(bombBytes)), false, nil)
	if bombRes.Bitmap != nil || bombRes.FallbackReason != FallbackImageTooLarge {
		t.Fatalf("超像素上限图片应落到 PreviewFallbackImageTooLarge，got bmp=%v reason=%v", bombRes.Bitmap != nil, bombRes.FallbackReason)
	}
	if bombRes.ImgW != 10000 || bombRes.ImgH != 10000 {
		t.Fatalf("超限提示应保留原图头部尺寸 10000x10000，got=%dx%d", bombRes.ImgW, bombRes.ImgH)
	}

	// 2. BMP 头部防炸弹同样生效。
	if IsImageDimensionsSafe(fakeBMPHeaderBytes(10000, 10000)) {
		t.Fatal("10000x10000 BMP 应被 IsImageDimensionsSafe 拒绝")
	}
	if !IsImageDimensionsSafe(fakeBMPHeaderBytes(1200, 800)) {
		t.Fatal("1200x800 BMP 应通过 IsImageDimensionsSafe")
	}

	// 3. 超过 macOS 256 MiB 硬上限时直接归类为 ImageTooLarge，不触发 sips。
	sipsInvoked := false
	hugeRes := loadImagePreviewWith(context.Background(), bombPath, previewImageMacOSMaxBytes+1, true, func(context.Context, string, int) *ui.Bitmap {
		sipsInvoked = true
		return nil
	})
	if sipsInvoked || hugeRes.FallbackReason != FallbackImageTooLarge {
		t.Fatalf("超过 256 MiB 不应调用 sips 且应归类为 ImageTooLarge，invoked=%v reason=%v", sipsInvoked, hugeRes.FallbackReason)
	}

	// 4. 损坏的 JPG 归类为 ImageDecodeFailed。
	corruptPath := filepath.Join(dir, "broken.jpg")
	if err := os.WriteFile(corruptPath, []byte("not-a-valid-jpeg-payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	corruptRes := loadImagePreviewWith(context.Background(), corruptPath, 24, false, nil)
	if corruptRes.Bitmap != nil || corruptRes.FallbackReason != FallbackImageDecodeFailed {
		t.Fatalf("损坏图片应归类为 PreviewFallbackImageDecodeFailed，got=%v", corruptRes.FallbackReason)
	}
}

func TestResolveImageDisplayDimsEXIFOrientationSwap(t *testing.T) {
	w, h, scaled := resolveImageDisplayDims(4000, 3000, "jpeg", true, 1800, 2400)
	if w != 3000 || h != 4000 || !scaled {
		t.Fatalf("JPEG EXIF 90° 旋转图应交换显示宽高为 3000x4000 且 scaled=true，实际=%dx%d scaled=%v", w, h, scaled)
	}
	gw, gh, gScaled := resolveImageDisplayDims(800, 600, "gif", true, 200, 400)
	if gw != 800 || gh != 600 || gScaled {
		t.Fatalf("GIF 局部首帧不应被误判为 EXIF 旋转或已缩放，实际=%dx%d scaled=%v", gw, gh, gScaled)
	}
}

func TestReadTextPreviewLargeFileHeadTailFullAndUTF8Boundaries(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "server.log")

	var b strings.Builder
	b.Grow(MaxPreviewFileBytes + 300*1024)
	b.WriteString("HEAD-MARKER-中文日志起始\n")
	// 故意使用非 2 的幂次字节长度的中文行，使 512 KiB 字节边界大概率切在多字节 UTF-8 字符中间。
	chunk := "2026-12-04 INFO 处理请求：这是一段包含多字节中文字符的模拟运行日志条目。\n"
	for b.Len() < MaxPreviewFileBytes+200*1024 {
		b.WriteString(chunk)
	}
	b.WriteString("TAIL-MARKER-日志末尾结束\n")
	raw := []byte(b.String())
	if err := os.WriteFile(logPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	size := int64(len(raw))

	// 1. 默认开头窗口：截断、合法 UTF-8、包含开头不含末尾。
	headRes, err := readTextPreview(logPath, SliceFull, false)
	if err != nil {
		t.Fatal(err)
	}
	if headRes.Binary || !headRes.Truncated || headRes.Slice != SliceHead || headRes.ActualSize != size {
		t.Fatalf("大文本默认应走开头流式窗口，got=%+v", headRes)
	}
	if headRes.ShownBytes <= 0 || headRes.ShownBytes > PreviewLargeTextSliceBytes {
		t.Fatalf("开头窗口字节数异常：%d", headRes.ShownBytes)
	}
	if !utf8.ValidString(headRes.Text) || !strings.Contains(headRes.Text, "HEAD-MARKER-中文日志起始") || strings.Contains(headRes.Text, "TAIL-MARKER-日志末尾结束") {
		t.Fatalf("开头窗口内容或 UTF-8 校验失败，len=%d", len(headRes.Text))
	}

	// 2. 末尾窗口：截断、合法 UTF-8、包含末尾不含开头；追加新日志后刷新尾段立即可见最新行。
	tailRes, err := readTextPreview(logPath, SliceTail, false)
	if err != nil {
		t.Fatal(err)
	}
	if tailRes.Binary || !tailRes.Truncated || tailRes.Slice != SliceTail {
		t.Fatalf("末尾模式应返回 PreviewSliceTail，got=%+v", tailRes)
	}
	if !utf8.ValidString(tailRes.Text) || !strings.Contains(tailRes.Text, "TAIL-MARKER-日志末尾结束") || strings.Contains(tailRes.Text, "HEAD-MARKER-中文日志起始") {
		t.Fatalf("末尾窗口内容或 UTF-8 校验失败，len=%d", len(tailRes.Text))
	}
	fAppend, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	const appendedLine = "TAIL-APPENDED-实时追加行\n"
	if _, err := fAppend.WriteString(appendedLine); err != nil {
		_ = fAppend.Close()
		t.Fatal(err)
	}
	_ = fAppend.Close()
	size += int64(len(appendedLine))
	tailRes2, err := readTextPreview(logPath, SliceTail, false)
	if err != nil {
		t.Fatal(err)
	}
	if tailRes2.ActualSize != size || !strings.Contains(tailRes2.Text, "TAIL-APPENDED-实时追加行") {
		t.Fatalf("日志追加后读取尾段应返回实时大小与最新行，got size=%d want=%d", tailRes2.ActualSize, size)
	}

	// 3. 显式全量加载（≤ 16 MiB）：返回完整内容。
	fullRes, err := readTextPreview(logPath, SliceFull, true)
	if err != nil {
		t.Fatal(err)
	}
	if fullRes.Binary || fullRes.Truncated || fullRes.Slice != SliceFull || int64(len(fullRes.Text)) != size {
		t.Fatalf("强制全量加载应返回完整文本，got truncated=%v slice=%v len=%d want=%d", fullRes.Truncated, fullRes.Slice, len(fullRes.Text), size)
	}

	// 4. 超过强制全量上限时即使传入 forceFull=true 也不得全量读取，仍安全回落窗口模式。
	cappedRes, err := readTextPreviewWithLimits(logPath, SliceFull, true, 1024, 2048, 512)
	if err != nil {
		t.Fatal(err)
	}
	if !cappedRes.Truncated || cappedRes.Slice != SliceHead || cappedRes.ActualSize != size {
		t.Fatalf("超过强制全量上限时 forceFull 应自动回落流式窗口，got=%+v", cappedRes)
	}

	// 5. 精确边界：尾段偏移恰好落在完整行首时不得误删第一行；首段末尾的非法 0xFF 字节不得被吞掉。
	exactPath := filepath.Join(dir, "exact.txt")
	firstPart := strings.Repeat("a", 99) + "\n"
	keepLine := "EXACT-LINE-START\n" + strings.Repeat("b", 100)
	if err := os.WriteFile(exactPath, []byte(firstPart+keepLine), 0o644); err != nil {
		t.Fatal(err)
	}
	exactTail, err := readTextPreviewWithLimits(exactPath, SliceTail, false, 64, 64, int64(len(keepLine)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(exactTail.Text, "EXACT-LINE-START\n") {
		t.Fatalf("尾段偏移恰在完整行首时不应误删第一行，got=%q", exactTail.Text[:min(len(exactTail.Text), 32)])
	}
	if got := trimUTF8TrailingFragment([]byte("hello\xff")); bytes.Equal(got, []byte("hello")) {
		t.Fatal("非法字节 0xFF 不应被当作未闭合 UTF-8 前缀剥离")
	}
	// 3 字节中文字符“中”（E4 B8 AD）截断成前 2 字节时应正确剥离。
	if got := trimUTF8TrailingFragment([]byte{'o', 'k', 0xE4, 0xB8}); !bytes.Equal(got, []byte("ok")) {
		t.Fatalf("合法未闭合 UTF-8 前缀应被正确剥离，got=%x", got)
	}
}

func TestReadTextPreviewLargeBinaryAndLongLineProtection(t *testing.T) {
	dir := t.TempDir()
	binPath := filepath.Join(dir, "archive.bin")
	buf := bytes.Repeat([]byte("ASCII-TAIL-DATA\n"), (MaxPreviewFileBytes+64*1024)/16)
	buf[16] = 0x00 // 头部含空字节，尾部为纯 ASCII
	if err := os.WriteFile(binPath, buf, 0o644); err != nil {
		t.Fatal(err)
	}

	for _, slice := range []TextSlice{SliceHead, SliceTail} {
		res, err := readTextPreview(binPath, slice, false)
		if err != nil {
			t.Fatal(err)
		}
		if !res.Binary {
			t.Fatalf("头部含 NUL 的大文件在 slice=%v 下必须被识别为二进制", slice)
		}
	}

	longSingleLine := `{"payload":"` + strings.Repeat("a", previewMaxHighlightLineBytes+100) + `"}`
	if !hasLongLine(longSingleLine, previewMaxHighlightLineBytes) {
		t.Fatal("超过 4096 字节的单行 JSON 应触发超长行保护")
	}
	if hasLongLine("line1\nline2\n", previewMaxHighlightLineBytes) {
		t.Fatal("常规短行文本不应误触发超长行保护")
	}
	if edBuf := buildPreviewEditorBuffer("bundle.json", longSingleLine); edBuf == nil || edBuf.Language() != nil {
		t.Fatalf("超长单行 JSON 应跳过语法高亮（Language()==nil），got lang=%v", edBuf.Language())
	}
	if normalBuf := buildPreviewEditorBuffer("normal.json", "{\n  \"ok\": true\n}\n"); normalBuf == nil || normalBuf.Language() == nil {
		t.Fatal("常规短行 JSON 应保留语法高亮（Language()!=nil）")
	}
}
