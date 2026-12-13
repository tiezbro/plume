// decode_pool.go 提供受限并发的媒体后台解码与降采样工作池，确保 UI 线程零同步读盘、零 Base64 解码与零全分辨率位图硬解。
package media

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	_ "golang.org/x/image/webp"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
)

const (
	// mediaDecodeWorkers 限制并发图片解码/降采样协程数，避免快速滚动 20 张大图时打满 CPU 与内存。
	mediaDecodeWorkers = 4
	// maxMediaBitmapBytes 限制全局缩略图/位图内存 LRU 总像素字节预算（192 MiB）。
	maxMediaBitmapBytes int64 = 192 << 20
	// maxMediaBitmapEntries 限制全局位图内存 LRU 最多常驻张数（覆盖 60-200+ 高清多图滚动零反复淘汰）。
	maxMediaBitmapEntries = 256
	// MediaThumbCardMax 为工具结果缩略图与卡片网格提供 256px Retina 清晰档位。
	MediaThumbCardMax = 256
)

var mediaDecodeSem = make(chan struct{}, mediaDecodeWorkers)

// runMediaDecodeJob 将耗时媒体 I/O 与像素解码提交至受限并发池执行，并接入 Runtime 生命周期追踪避免关停竞态。
func runMediaDecodeJob(rt *state.Runtime, fn func()) {
	task := func() {
		mediaDecodeSem <- struct{}{}
		defer func() { <-mediaDecodeSem }()
		fn()
	}
	if rt != nil {
		rt.Spawn(task)
		return
	}
	go task()
}

// MediaInlineThumbBitmapState 为工具结果图（相对路径、绝对路径或历史纯 Base64 内联图）提供异步降采样缩略图查询。
// UI 主线程仅做 O(1) 缓存查找，严禁执行任何 base64.Decode、os.ReadFile 或全分辨率 ui.DecodeBitmap。
func MediaInlineThumbBitmapState(a *state.App, relOrAbsPath, dataB64, mediaType string, maxSide int) (src ui.ImageSource, loading bool) {
	if a == nil {
		return nil, false
	}
	if maxSide <= 0 {
		maxSide = MediaThumbCardMax
	}
	p := strings.TrimSpace(relOrAbsPath)
	// 1. session-media 相对路径优先复用统一多级缩略图缓存（含内存兜底直出）。
	if p != "" && !filepath.IsAbs(p) && !isSVGMedia(mediaType, p) {
		if bmp, isLoading := newView(a).mediaThumbBitmapState(p, maxSide); bmp != nil || isLoading {
			return bitmapImageSource(bmp), isLoading
		}
		if dataB64 == "" {
			return nil, false
		}
	}

	key := inlineMediaCacheKey(p, dataB64, maxSide)
	if key == "" {
		return nil, false
	}
	if isSVGMedia(mediaType, p) {
		return resolveInlineSVGState(a, key, p, dataB64)
	}
	if cached, ok := a.Composer.MediaBitmaps.Get(key); ok {
		return bitmapImageSource(cached), false
	}
	if a.Composer.MediaBitmaps.Failed[key] {
		return nil, false
	}

	mediaDir := filepath.Join(a.DataDir, "session-media")
	decodeTask := func() (*ui.Bitmap, error) {
		raw, err := loadRawMediaForThumb(mediaDir, p, dataB64)
		if err != nil || len(raw) == 0 {
			return nil, err
		}
		if !llm.IsImageDimensionsSafe(raw) {
			return nil, os.ErrInvalid
		}
		return ui.DecodeBitmapScaled(raw, maxSide)
	}

	if !a.RT.HasDispatch() {
		bmp, err := decodeTask()
		finishMediaBitmapCacheOnly(a, key, bmp, err)
		return bitmapImageSource(bmp), false
	}
	a.Composer.MediaBitmaps.Init()
	if !a.Composer.MediaBitmaps.Loading[key] {
		a.Composer.MediaBitmaps.Loading[key] = true
		update := a.RT.Dispatch
		runMediaDecodeJob(a.RT, func() {
			bmp, err := decodeTask()
			update(func() {
				finishMediaBitmapCacheOnly(a, key, bmp, err)
			})
		})
	}
	return nil, true
}

func resolveInlineSVGState(a *state.App, key, path, dataB64 string) (ui.ImageSource, bool) {
	if a.Composer.MarkdownImages.Entries == nil {
		a.Composer.MarkdownImages.Entries = map[string]*state.MarkdownImageEntry{}
	}
	entry := a.Composer.MarkdownImages.Entries[key]
	if entry != nil && (entry.Source != nil || entry.Failed) {
		return entry.Source, false
	}
	if entry != nil && entry.Loading {
		return nil, true
	}
	if entry == nil {
		entry = &state.MarkdownImageEntry{}
		a.Composer.MarkdownImages.Entries[key] = entry
	}
	mediaDir := filepath.Join(a.DataDir, "session-media")
	parseTask := func() (*ui.SVG, error) {
		raw, err := loadRawMediaForThumb(mediaDir, path, dataB64)
		if err != nil || len(raw) == 0 {
			return nil, err
		}
		return ui.ParseSVG(raw)
	}
	if !a.RT.HasDispatch() {
		svg, err := parseTask()
		entry.Source = svgImageSource(svg)
		entry.Failed = svg == nil || err != nil
		return entry.Source, false
	}
	entry.Loading = true
	update := a.RT.Dispatch
	runMediaDecodeJob(a.RT, func() {
		svg, err := parseTask()
		update(func() {
			entry.Loading = false
			entry.Source = svgImageSource(svg)
			entry.Failed = svg == nil || err != nil
			a.Composer.MediaBitmaps.BumpKey(key)
			a.Composer.MediaBitmaps.Bump()
		})
	})
	return nil, true
}

func finishMediaBitmapCacheOnly(a *state.App, key string, bmp *ui.Bitmap, err error) {
	a.Composer.MediaBitmaps.Init()
	delete(a.Composer.MediaBitmaps.Loading, key)
	if err != nil || bmp == nil {
		a.Composer.MediaBitmaps.Failed[key] = true
	} else {
		a.Composer.MediaBitmaps.PutWithBudget(key, bmp, maxMediaBitmapEntries, maxMediaBitmapBytes)
	}
	a.Composer.MediaBitmaps.BumpKey(key)
	a.Composer.MediaBitmaps.Bump()
}

func inlineMediaCacheKey(path, dataB64 string, maxSide int) string {
	if path != "" {
		return fmt.Sprintf("thumb:%d:path:%s", maxSide, filepath.Clean(path))
	}
	n := len(dataB64)
	if n == 0 {
		return ""
	}
	if n <= 96 {
		return fmt.Sprintf("thumb:%d:b64:%d:%s", maxSide, n, dataB64)
	}
	mid := n / 2
	return fmt.Sprintf("thumb:%d:b64:%d:%s:%s:%s", maxSide, n, dataB64[:32], dataB64[mid-16:mid+16], dataB64[n-32:])
}

func loadRawMediaForThumb(mediaDir, path, dataB64 string) ([]byte, error) {
	if path != "" {
		target := path
		if !filepath.IsAbs(target) && mediaDir != "" {
			target = filepath.Join(mediaDir, filepath.Base(path))
		}
		if info, err := os.Stat(target); err == nil && info.Mode().IsRegular() && info.Size() <= llm.WireImageMaxSourceBytes {
			if raw, rerr := os.ReadFile(target); rerr == nil && len(raw) > 0 {
				return raw, nil
			}
		}
	}
	if dataB64 != "" {
		return base64.StdEncoding.DecodeString(dataB64)
	}
	return nil, os.ErrNotExist
}

func isSVGMedia(mediaType, path string) bool {
	return strings.Contains(strings.ToLower(mediaType), "svg") || strings.EqualFold(filepath.Ext(path), ".svg")
}

// loadOrGenerateDiskThumb 后台按需加载磁盘缩略图；若缺失（如老会话或 tool_read 刚落盘图）则现场安全降采样并补写 thumbs/。
func loadOrGenerateDiskThumb(mediaDir, relPath string, maxSide int) (*ui.Bitmap, error) {
	base := filepath.Base(relPath)
	thumbPath := MediaThumbPath(mediaDir, base, maxSide)
	if thumbPath != "" {
		if raw, err := os.ReadFile(thumbPath); err == nil && len(raw) > 0 && llm.IsImageDimensionsSafe(raw) {
			if bmp, decErr := ui.DecodeBitmapScaled(raw, maxSide); decErr == nil && bmp != nil {
				return bmp, nil
			}
		}
	}
	origPath := filepath.Join(mediaDir, base)
	raw, err := os.ReadFile(origPath)
	if err != nil {
		return nil, err
	}
	if !llm.IsImageDimensionsSafe(raw) {
		return nil, os.ErrInvalid
	}
	if thumbPath != "" && !strings.EqualFold(filepath.Ext(base), ".gif") {
		if src, _, decErr := image.Decode(bytes.NewReader(raw)); decErr == nil {
			resized := scaleImageMaxSide(src, maxSide)
			var buf bytes.Buffer
			if encErr := jpeg.Encode(&buf, resized, &jpeg.Options{Quality: 85}); encErr == nil {
				_ = WriteFileAtomic(thumbPath, buf.Bytes(), 0o600)
			}
			return ui.NewBitmap(resized), nil
		}
	}
	return ui.DecodeBitmapScaled(raw, maxSide)
}

func (a *view) finishMediaBitmapLoad(key string, bmp *ui.Bitmap, err error) {
	a.composer.MediaBitmaps.Init()
	delete(a.composer.MediaBitmaps.Loading, key)
	if err != nil || bmp == nil {
		a.composer.MediaBitmaps.Failed[key] = true
	} else {
		a.composer.MediaBitmaps.PutWithBudget(key, bmp, maxMediaBitmapEntries, maxMediaBitmapBytes)
	}
	a.composer.MediaBitmaps.BumpKey(key)
	a.composer.MediaBitmaps.Bump()
}

// mediaBitmapState 查询原图 LRU 缓存（供灯箱等需要全分辨率原图的场景）；未命中时由受限后台池异步读盘解码。
func (a *view) mediaBitmapState(relOrAbs string) (bmp *ui.Bitmap, loading bool) {
	if relOrAbs == "" {
		return nil, false
	}
	key := filepath.Base(relOrAbs)
	filePath := filepath.Join(a.mediaDir(), key)
	if filepath.IsAbs(relOrAbs) {
		key = filepath.Clean(relOrAbs)
		filePath = key
	}
	if cached, ok := a.composer.MediaBitmaps.Get(key); ok {
		return cached, false
	}
	if a.composer.MediaBitmaps.Failed[key] {
		return nil, false
	}
	if !a.rt.HasDispatch() {
		raw, err := os.ReadFile(filePath)
		if err != nil || !llm.IsImageDimensionsSafe(raw) {
			if err == nil {
				err = os.ErrInvalid
			}
			a.finishMediaBitmapLoad(key, nil, err)
			return nil, false
		}
		decoded, err := ui.DecodeBitmap(raw)
		a.finishMediaBitmapLoad(key, decoded, err)
		return decoded, false
	}
	a.composer.MediaBitmaps.Init()
	if !a.composer.MediaBitmaps.Loading[key] {
		a.composer.MediaBitmaps.Loading[key] = true
		update := a.rt.Dispatch
		runMediaDecodeJob(a.rt, func() {
			raw, err := os.ReadFile(filePath)
			var decoded *ui.Bitmap
			if err == nil {
				if !llm.IsImageDimensionsSafe(raw) {
					err = os.ErrInvalid
				} else {
					decoded, err = ui.DecodeBitmap(raw)
				}
			}
			update(func() {
				a.finishMediaBitmapLoad(key, decoded, err)
				a.signals.Notify(kit.DomainOverlays)
			})
		})
	}
	return nil, true
}

// mediaThumbBitmapState 优先命中目标档位缩略图；未命中时立即以内存中已有的其他档位缩略图或原图兜底直出（0ms 无灰框），
// 同时规避 Generating 竞态，并在后台工作池按需加载或降采样生成目标缩略图。
func (a *view) mediaThumbBitmapState(relPath string, maxSide int) (bmp *ui.Bitmap, loading bool) {
	if relPath == "" {
		return nil, false
	}
	if filepath.IsAbs(relPath) || strings.EqualFold(filepath.Ext(relPath), ".gif") || a.dataDir == "" {
		return a.mediaBitmapState(relPath)
	}
	dir := a.mediaDir()
	base := filepath.Base(relPath)
	thumb := MediaThumbPath(dir, base, maxSide)
	if thumb != "" {
		if cached, ok := a.composer.MediaBitmaps.Get(thumb); ok {
			return cached, false
		}
	}
	var fallback *ui.Bitmap
	for _, cand := range []string{
		MediaThumbPath(dir, base, MediaThumbLargeMax),
		MediaThumbPath(dir, base, MediaThumbCardMax),
		MediaThumbPath(dir, base, MediaThumbSmallMax),
		base,
	} {
		if cand == "" || cand == thumb {
			continue
		}
		if cached, ok := a.composer.MediaBitmaps.Get(cand); ok && cached != nil {
			fallback = cached
			break
		}
	}
	if a.composer.MediaBitmaps.Generating != nil && a.composer.MediaBitmaps.Generating[base] {
		return fallback, fallback == nil
	}
	if thumb == "" || a.composer.MediaBitmaps.Failed[thumb] {
		if fallback != nil {
			return fallback, false
		}
		return a.mediaBitmapState(relPath)
	}
	if !a.rt.HasDispatch() {
		decoded, err := loadOrGenerateDiskThumb(dir, base, maxSide)
		a.finishMediaBitmapLoad(thumb, decoded, err)
		if decoded != nil {
			return decoded, false
		}
		if fallback != nil {
			return fallback, false
		}
		return a.mediaBitmapState(relPath)
	}
	a.composer.MediaBitmaps.Init()
	if !a.composer.MediaBitmaps.Loading[thumb] {
		a.composer.MediaBitmaps.Loading[thumb] = true
		update := a.rt.Dispatch
		runMediaDecodeJob(a.rt, func() {
			decoded, err := loadOrGenerateDiskThumb(dir, base, maxSide)
			update(func() {
				a.finishMediaBitmapLoad(thumb, decoded, err)
			})
		})
	}
	if fallback != nil {
		return fallback, false
	}
	return nil, true
}

// mediaBitmap 读取并缓存 session-media/ 里的位图，未加载完成时返回 nil 并在后台触发解码。
func (a *view) mediaBitmap(relPath string) *ui.Bitmap {
	bmp, _ := a.mediaBitmapState(relPath)
	return bmp
}
