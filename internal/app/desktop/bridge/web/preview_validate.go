// preview_validate.go 实现交互网页预览的安全/配额校验、bridge.js 注入、32767px 整页 PNG 拼接引擎，
// 以及 PreviewHost 的静帧缓存、旋钮参数与 0.14s 拖宽防抖辅助方法。
package web

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"maps"
	"math"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"plume/internal/app/state/kit"
)

//go:embed bridge.js
var previewBridgeJS string

// ScrollSlice 表示单次分段滚屏截取到的 PNG 位图及其在整页中的纵向逻辑像素起点 Y。
type ScrollSlice struct {
	OffsetY int
	PNG     []byte
}

// ValidateSnapshotID 强校验快照 ID 仅由小写字母、数字和连字符构成（^[a-z0-9-]+$，长度 1..64）。
func ValidateSnapshotID(id string) error {
	if len(id) == 0 || len(id) > MaxSnapshotIDLen {
		return ErrInvalidSnapshotID
	}
	for i := 0; i < len(id); i++ {
		ch := id[i]
		if !((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-') {
			return ErrInvalidSnapshotID
		}
	}
	return nil
}

// ValidateStateJSON 校验并压缩规范化 plume.state JSON，强制 <= 16 KiB。
func ValidateStateJSON(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return json.RawMessage(`{}`), nil
	}
	if !json.Valid(trimmed) {
		return nil, ErrInvalidStateJSON
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err != nil {
		return nil, ErrInvalidStateJSON
	}
	if compact.Len() > MaxStateBytes {
		return nil, fmt.Errorf("%w: got %d bytes (max %d)", ErrStateTooLarge, compact.Len(), MaxStateBytes)
	}
	return json.RawMessage(compact.Bytes()), nil
}

// ValidateTweakSchema 严格校验 plume.tweak 配额：<=12 组 x <=12 控件 x <=12 下拉项。
func ValidateTweakSchema(schema TweakSchema) (TweakSchema, error) {
	if len(schema.Groups) > MaxTweakGroups {
		return TweakSchema{}, fmt.Errorf("%w: %d groups", ErrTweakLimitExceeded, len(schema.Groups))
	}
	seenKeys := map[string]struct{}{}
	out := TweakSchema{Groups: make([]TweakGroup, 0, len(schema.Groups))}
	for gi, grp := range schema.Groups {
		if len(grp.Controls) > MaxTweakControls {
			return TweakSchema{}, fmt.Errorf("%w: group %d controls=%d", ErrTweakLimitExceeded, gi, len(grp.Controls))
		}
		ng := TweakGroup{
			ID:       strings.TrimSpace(grp.ID),
			Title:    strings.TrimSpace(grp.Title),
			Controls: make([]TweakControl, 0, len(grp.Controls)),
		}
		if ng.ID == "" {
			ng.ID = fmt.Sprintf("grp-%d", gi+1)
		}
		if ng.Title == "" {
			ng.Title = ng.ID
		}
		for ci, ctrl := range grp.Controls {
			key := strings.TrimSpace(ctrl.Key)
			if key == "" {
				return TweakSchema{}, fmt.Errorf("%w: empty key %s[%d]", ErrTweakLimitExceeded, ng.ID, ci)
			}
			if _, dup := seenKeys[key]; dup {
				return TweakSchema{}, fmt.Errorf("%w: duplicate key %q", ErrTweakLimitExceeded, key)
			}
			seenKeys[key] = struct{}{}
			typ := TweakControlType(strings.ToLower(strings.TrimSpace(string(ctrl.Type))))
			switch typ {
			case TweakSlider, TweakNumber, TweakToggle, TweakSelect, TweakColor, TweakText:
			default:
				return TweakSchema{}, fmt.Errorf("%w: unsupported type %q", ErrTweakLimitExceeded, ctrl.Type)
			}
			if typ == TweakSelect && (len(ctrl.Options) == 0 || len(ctrl.Options) > MaxTweakOptions) {
				return TweakSchema{}, fmt.Errorf("%w: select %q options=%d", ErrTweakLimitExceeded, key, len(ctrl.Options))
			}
			nc := ctrl
			nc.Key = key
			nc.Label = strings.TrimSpace(ctrl.Label)
			if nc.Label == "" {
				nc.Label = key
			}
			nc.Type = typ
			if typ == TweakSlider && nc.Max <= nc.Min {
				nc.Min = 0
				nc.Max = 100
			}
			if (typ == TweakSlider || typ == TweakNumber) && nc.Step <= 0 {
				nc.Step = 1
			}
			ng.Controls = append(ng.Controls, nc)
		}
		out.Groups = append(out.Groups, ng)
	}
	return out, nil
}

// ValidateSend 校验 plume.send(text)：非空、<=2000 Unicode 字符、真实手势、非只读会话。
func ValidateSend(text string, trustedGesture bool, sessionReadOnly bool) (string, error) {
	if sessionReadOnly {
		return "", ErrSendReadOnly
	}
	if !trustedGesture {
		return "", ErrSendUntrusted
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", fmt.Errorf("preview: plume.send text is empty")
	}
	if n := utf8.RuneCountInString(trimmed); n > MaxSendChars {
		return "", fmt.Errorf("%w: got %d chars", ErrSendTooLong, n)
	}
	return trimmed, nil
}

// SanitizeVirtualFiles 清洗 files 虚拟文件映射，拒绝绝对路径与目录穿越，要求包含 HTML 入口。
func SanitizeVirtualFiles(files map[string]string) (map[string]string, error) {
	if len(files) == 0 {
		return nil, ErrInvalidSource
	}
	out := make(map[string]string, len(files))
	hasEntry := false
	for rawName, body := range files {
		norm := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(rawName), "\\", "/"), "./")
		if norm == "" || strings.HasPrefix(norm, "/") || strings.Contains(norm, "..") {
			return nil, fmt.Errorf("preview: invalid virtual file path %q", rawName)
		}
		cleaned := filepath.ToSlash(filepath.Clean(norm))
		if cleaned == "." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
			return nil, fmt.Errorf("preview: invalid virtual file path %q", rawName)
		}
		out[cleaned] = body
		lower := strings.ToLower(cleaned)
		if lower == "index.html" || lower == "index.htm" ||
			strings.HasSuffix(lower, ".html") || strings.HasSuffix(lower, ".htm") {
			hasEntry = true
		}
	}
	if !hasEntry {
		return nil, fmt.Errorf("preview: virtual files must include index.html or an .html entry")
	}
	return out, nil
}

// BuildStrictCSP 生成交互网页预览的严格 Content-Security-Policy，过滤非法 origin 防头注入。
func BuildStrictCSP(origin string) string {
	orig := sanitizeCSPOrigin(origin)
	return strings.Join([]string{
		"default-src " + orig + " 'self'",
		"script-src " + orig + " 'self' 'unsafe-inline'",
		"style-src " + orig + " 'self' 'unsafe-inline'",
		"img-src " + orig + " 'self' data: blob:",
		"font-src " + orig + " 'self' data:",
		"connect-src " + orig + " 'self'",
		"media-src " + orig + " 'self' data: blob:",
		"object-src 'none'",
		"frame-src 'none'",
		"base-uri 'none'",
		"form-action " + orig + " 'self'",
	}, "; ")
}

func sanitizeCSPOrigin(origin string) string {
	orig := strings.TrimSpace(origin)
	prefix := PreviewScheme + "://"
	if !strings.HasPrefix(orig, prefix) || ValidateSnapshotID(orig[len(prefix):]) != nil {
		return "'self'"
	}
	return orig
}

var (
	reScriptBlock    = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script>`)
	reStyleBlock     = regexp.MustCompile(`(?is)<style\b[^>]*>.*?</style>`)
	reScriptUnclosed = regexp.MustCompile(`(?is)<script\b[\s\S]*$`)
	reStyleUnclosed  = regexp.MustCompile(`(?is)<style\b[\s\S]*$`)
	reHTMLTags       = regexp.MustCompile(`(?s)<[^>]+>`)
	reTagUnclosed    = regexp.MustCompile(`(?s)<[^>]*$`)
	reMultiSpace     = regexp.MustCompile(`\s+`)
)

// StripScriptsForDraft 移除已闭合与未闭合脚本/样式块，生成安全的流式草稿无脚本纯文本摘要。
func StripScriptsForDraft(raw string, maxRunes int) string {
	if maxRunes <= 0 {
		maxRunes = 400
	}
	s := reScriptBlock.ReplaceAllString(raw, " ")
	s = reStyleBlock.ReplaceAllString(s, " ")
	s = reScriptUnclosed.ReplaceAllString(s, " ")
	s = reStyleUnclosed.ReplaceAllString(s, " ")
	s = reHTMLTags.ReplaceAllString(s, " ")
	s = reTagUnclosed.ReplaceAllString(s, " ")
	s = strings.TrimSpace(reMultiSpace.ReplaceAllString(s, " "))
	runes := []rune(s)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes]) + "…"
	}
	return s
}

// InjectBridgeScript 将初始 plume.state 与 window.plume 沙箱垫片安全注入 HTML 头部。
func InjectBridgeScript(rawHTML string, initialState json.RawMessage) string {
	trimmed := strings.TrimSpace(string(initialState))
	stateLiteral := "{}"
	if trimmed != "" && json.Valid([]byte(trimmed)) {
		stateLiteral = strings.NewReplacer("</", `<\/`, "<!--", `<\!--`, "\u2028", `\u2028`, "\u2029", `\u2029`).Replace(trimmed)
	}
	inject := "<script>window.__PLUME_INITIAL_STATE__=" + stateLiteral + ";\n" + previewBridgeJS + "\n</script>"
	if pos, ok := kit.FindTagEndFoldASCII(rawHTML, "<head"); ok {
		return rawHTML[:pos] + inject + rawHTML[pos:]
	}
	if pos, ok := kit.FindTagEndFoldASCII(rawHTML, "<html"); ok {
		return rawHTML[:pos] + "<head>" + inject + "</head>" + rawHTML[pos:]
	}
	return "<!doctype html><html><head>" + inject + "</head><body>" + rawHTML + "</body></html>"
}

// ExtractPartialStringField 从未闭合 JSON 流式片段中提取指定字符串字段值。
func ExtractPartialStringField(raw, field string) string {
	return kit.ExtractPartialJSONString(raw, field)
}

// ComputeFullPageScrollOffsets 计算安全的分段滚屏纵向偏移列表，强校验宽/高/面积/步长/切片数上限。
func ComputeFullPageScrollOffsets(totalWidth, totalHeight, viewportHeight int) ([]int, error) {
	if totalHeight > MaxSnapshotHeightPx {
		return nil, fmt.Errorf("%w: %d px", ErrSnapshotTooTall, totalHeight)
	}
	if totalWidth <= 0 || totalHeight <= 0 {
		return nil, fmt.Errorf("preview: invalid page dimensions %dx%d", totalWidth, totalHeight)
	}
	if totalWidth > MaxSnapshotWidthPx || int64(totalWidth)*int64(totalHeight) > MaxSnapshotPixels {
		return nil, fmt.Errorf("%w: bounds %dx%d exceed limit", ErrSnapshotTooLarge, totalWidth, totalHeight)
	}
	step := viewportHeight
	if step <= 0 {
		step = totalHeight
	}
	if step < MinSnapshotStepPx {
		step = min(totalHeight, MinSnapshotStepPx)
	}
	offsets := make([]int, 0, min(MaxSnapshotSlices, totalHeight/step+1))
	for y := 0; y < totalHeight; y += step {
		if len(offsets) >= MaxSnapshotSlices {
			return nil, fmt.Errorf("%w: scroll slices exceed max %d", ErrSnapshotTooLarge, MaxSnapshotSlices)
		}
		offsets = append(offsets, y)
		if y+step >= totalHeight {
			break
		}
	}
	return offsets, nil
}

// StitchFullPagePNG 将多段滚屏 PNG 拼合为单张整页 PNG（强校验 32767px 高、16384px 宽、64M 面积、64 切片）。
func StitchFullPagePNG(totalWidth, totalHeight int, parts []ScrollSlice) ([]byte, error) {
	if totalHeight > MaxSnapshotHeightPx {
		return nil, fmt.Errorf("%w: totalHeight=%d px", ErrSnapshotTooTall, totalHeight)
	}
	if totalWidth <= 0 || totalHeight <= 0 || len(parts) == 0 {
		return nil, fmt.Errorf("preview: empty snapshot dimensions (%dx%d, slices=%d)", totalWidth, totalHeight, len(parts))
	}
	if len(parts) > MaxSnapshotSlices || totalWidth > MaxSnapshotWidthPx || int64(totalWidth)*int64(totalHeight) > MaxSnapshotPixels {
		return nil, fmt.Errorf("%w: logical bounds %dx%d slices=%d", ErrSnapshotTooLarge, totalWidth, totalHeight, len(parts))
	}
	firstImg, err := decodeBoundedPNG(parts[0].PNG, 0)
	if err != nil {
		return nil, err
	}
	firstBounds := firstImg.Bounds()
	scale := 1.0
	if firstBounds.Dx() > totalWidth {
		scale = float64(firstBounds.Dx()) / float64(totalWidth)
	}
	canvasW := max(int(float64(totalWidth)*scale+0.5), firstBounds.Dx())
	canvasH := max(int(float64(totalHeight)*scale+0.5), firstBounds.Dy())
	if canvasH > MaxSnapshotHeightPx {
		return nil, fmt.Errorf("%w: pixel height=%d px", ErrSnapshotTooTall, canvasH)
	}
	if canvasW > MaxSnapshotWidthPx || int64(canvasW)*int64(canvasH) > MaxSnapshotPixels {
		return nil, fmt.Errorf("%w: pixel bounds %dx%d exceed limit", ErrSnapshotTooLarge, canvasW, canvasH)
	}
	canvas := image.NewNRGBA(image.Rect(0, 0, canvasW, canvasH))
	for i, sl := range parts {
		img := firstImg
		if i > 0 {
			dec, dErr := decodeBoundedPNG(sl.PNG, i)
			if dErr != nil {
				return nil, dErr
			}
			img = dec
		}
		sb := img.Bounds()
		dstY := max(int(float64(sl.OffsetY)*scale+0.5), 0)
		srcStartY := sb.Min.Y
		copyH := sb.Dy()
		if dstY+copyH > canvasH {
			overflow := (dstY + copyH) - canvasH
			if overflow >= copyH {
				continue
			}
			srcStartY += overflow
			copyH -= overflow
		}
		draw.Draw(canvas, image.Rect(0, dstY, min(sb.Dx(), canvasW), dstY+copyH), img, image.Pt(sb.Min.X, srcStartY), draw.Src)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, canvas); err != nil {
		return nil, fmt.Errorf("preview: encode stitched png: %w", err)
	}
	return buf.Bytes(), nil
}

func decodeBoundedPNG(raw []byte, idx int) (image.Image, error) {
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("preview: decode slice %d config: %w", idx, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, fmt.Errorf("preview: slice %d has empty dimensions", idx)
	}
	if cfg.Width > MaxSnapshotWidthPx || cfg.Height > MaxSnapshotHeightPx || int64(cfg.Width)*int64(cfg.Height) > MaxSnapshotPixels {
		return nil, fmt.Errorf("%w: slice %d (%dx%d)", ErrSnapshotTooLarge, idx, cfg.Width, cfg.Height)
	}
	return png.Decode(bytes.NewReader(raw))
}

// CaptureFullPagePNG 对交互网页执行分段滚屏截屏并拼合为整页 PNG。
func (h *PreviewHost) CaptureFullPagePNG(ctx context.Context, lease Lease, snapID string) ([]byte, error) {
	wv := h.LiveHandle(snapID)
	ephemeral := false
	if wv == nil {
		snap, ok := h.svc.previewStore.Get(snapID)
		if !ok {
			return nil, ErrSnapshotNotFound
		}
		surfID := "preview-capture:" + snapID
		mountSeq := h.svc.EnsureSurfaceMountSeq(lease, surfID, false)
		if mountSeq == 0 {
			return nil, ErrLeaseRevoked
		}
		binding := PageBinding{
			Lease: lease.Normalize(), SessionID: snap.SessionID,
			ResourceID: snapID, SurfaceID: surfID, MountSeq: mountSeq,
		}
		var err error
		wv, err = h.createSandboxedHandleAndWait(ctx, binding, true, h.svc.opts.DefaultNewWebView)
		if err != nil {
			return nil, err
		}
		if wv == nil {
			if poster := h.PosterPNG(snapID); len(poster) > 0 {
				return poster, nil
			}
			return nil, errors.New("preview: native WebView unavailable for full-page capture")
		}
		ephemeral = true
	}
	if ephemeral {
		defer h.destroyHandle(wv)
	}
	pngBytes, err := capturePreviewFullPage(ctx, wv)
	// 因为静帧卡片临时离屏抓图在无头或隐藏环境下可能失败，所以非取消/非超限错误时安全回退缓存静帧 PNG。
	if err != nil && ephemeral && ctx.Err() == nil &&
		!errors.Is(err, ErrSnapshotTooTall) && !errors.Is(err, ErrSnapshotTooLarge) {
		if poster := h.PosterPNG(snapID); len(poster) > 0 {
			return poster, nil
		}
	}
	return pngBytes, err
}

func capturePreviewFullPage(ctx context.Context, wv PageHandle) ([]byte, error) {
	val, err := wv.EvalContext(ctx, "window.__plumeMeasure ? window.__plumeMeasure() : ''")
	if err != nil {
		return nil, err
	}
	var dims struct {
		Width          int `json:"width"`
		Height         int `json:"height"`
		ViewportHeight int `json:"viewportHeight"`
	}
	if raw, ok := val.(string); ok && raw != "" {
		_ = json.Unmarshal([]byte(raw), &dims)
	}
	if dims.Width <= 0 {
		dims.Width = 640
	}
	if dims.Height <= 0 {
		dims.Height = 480
	}
	offsets, err := ComputeFullPageScrollOffsets(dims.Width, dims.Height, dims.ViewportHeight)
	if err != nil {
		return nil, err
	}
	capGate := wv.CaptureGate()
	if capGate == nil {
		capGate = &CaptureGate{}
	}
	parts := make([]ScrollSlice, 0, len(offsets))
	for _, y := range offsets {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		_, _ = wv.EvalContext(ctx, fmt.Sprintf("window.scrollTo(0, %d)", y))
		shot, cErr := capGate.Run(ctx, previewSliceCaptureTimeout, wv.CapturePage)
		if cErr != nil {
			return nil, cErr
		}
		parts = append(parts, ScrollSlice{OffsetY: y, PNG: shot})
	}
	_, _ = wv.EvalContext(ctx, "window.scrollTo(0, 0)")
	return StitchFullPagePNG(dims.Width, dims.Height, parts)
}

// StorePoster 缓存交互卡片的静帧 PNG 字节副本。
func (h *PreviewHost) StorePoster(snapID string, pngBytes []byte) {
	if len(pngBytes) == 0 {
		return
	}
	copied := append([]byte(nil), pngBytes...)
	h.mutate(func(next *previewHostState) bool {
		if next.disposed {
			return false
		}
		rt := next.ensureCard(snapID)
		rt.posterPNG = copied
		next.cards[snapID] = rt
		return true
	})
}

// PosterPNG 返回指定快照已缓存的静帧 PNG 字节副本。
func (h *PreviewHost) PosterPNG(snapID string) []byte {
	rt, ok := h.loadState().cards[snapID]
	if !ok || len(rt.posterPNG) == 0 {
		return nil
	}
	return append([]byte(nil), rt.posterPNG...)
}

// MergeTweakDefaults 将新注册的旋钮定义默认值合入卡片当前调参表。
func (h *PreviewHost) MergeTweakDefaults(snapID string, snap PreviewSnapshot) {
	if snap.Tweak == nil {
		return
	}
	h.mutate(func(next *previewHostState) bool {
		rt := next.ensureCard(snapID)
		vals := maps.Clone(rt.tweakValues)
		if vals == nil {
			vals = map[string]any{}
		}
		for _, g := range snap.Tweak.Groups {
			for _, ctrl := range g.Controls {
				if _, exists := vals[ctrl.Key]; !exists {
					vals[ctrl.Key] = ctrl.Value
				}
			}
		}
		rt.tweakValues = vals
		next.cards[snapID] = rt
		return true
	})
}

// UpdateTweakValue 更新单个旋钮值并实时推送给活 WebView，同时标记脏状态。
func (h *PreviewHost) UpdateTweakValue(snapID, key string, val any) map[string]any {
	var cp map[string]any
	h.mutate(func(next *previewHostState) bool {
		rt := next.ensureCard(snapID)
		vals := maps.Clone(rt.tweakValues)
		if vals == nil {
			vals = map[string]any{}
		}
		vals[key] = val
		rt.tweakValues = vals
		rt.tweakDirty = true
		next.cards[snapID] = rt
		cp = maps.Clone(vals)
		return true
	})
	h.ApplyTweaksToLiveWebView(snapID, cp)
	return cp
}

// ApplyTweaksToLiveWebView 将当前旋钮值实时下发给活跃预览页。
func (h *PreviewHost) ApplyTweaksToLiveWebView(snapID string, values map[string]any) {
	wv := h.LiveHandle(snapID)
	if wv == nil {
		return
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _ = wv.EvalContext(ctx, "window.__plumeApplyTweaks && window.__plumeApplyTweaks("+string(raw)+")")
}

// SetLastError 记录预览页通过 /__plume_bridge 上报的最近一条运行期异常。
func (h *PreviewHost) SetLastError(snapID, msg string) {
	h.mutate(func(next *previewHostState) bool {
		rt := next.ensureCard(snapID)
		rt.lastErr = msg
		next.cards[snapID] = rt
		return true
	})
}

// LastError 返回指定预览页最近一条运行期异常文本。
func (h *PreviewHost) LastError(snapID string) string {
	return h.loadState().cards[snapID].lastErr
}

// ResolveDebouncedWidth 实现 0.14s（ResizeDebounce）拖宽防抖重排状态机。
func (h *PreviewHost) ResolveDebouncedWidth(snapID string, inPanel bool, width float32, now time.Time) (float32, bool) {
	var (
		effective float32
		waiting   bool
	)
	h.mutate(func(next *previewHostState) bool {
		rt := next.ensureCard(snapID)
		st := &rt.chatResize
		if inPanel {
			st = &rt.panelResize
		}
		if width <= 0 {
			effective = st.committedW
			waiting = false
			return false
		}
		switch {
		case st.committedW <= 0:
			st.committedW = width
			st.pendingW = width
			st.debouncing = false
			effective = width
			waiting = false
		case math.Abs(float64(width-st.committedW)) < 1.0:
			st.pendingW = width
			st.debouncing = false
			effective = st.committedW
			waiting = false
		case !st.debouncing || math.Abs(float64(width-st.pendingW)) >= 1.0:
			st.pendingW = width
			st.changedAt = now
			st.debouncing = true
			effective = st.committedW
			waiting = true
		case now.Sub(st.changedAt) >= ResizeDebounce:
			st.committedW = st.pendingW
			st.debouncing = false
			effective = st.committedW
			waiting = false
		default:
			effective = st.committedW
			waiting = true
		}
		next.cards[snapID] = rt
		return true
	})
	return effective, waiting
}
