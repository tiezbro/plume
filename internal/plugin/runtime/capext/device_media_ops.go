// device_media_ops.go 实现 CapMediaRW 跨会话媒体授权校验、已授权会话缩略图元数据分页列表与输入框附加/剪贴板图片引用校验。
// 核心导出为 AuthorizeMediaSession、ValidateAuthorizedMediaRef、ValidateAttachMediaRefs、ValidateClipboardMediaRef 及 MediaMetaOps。
package capext

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	// 注册标准库常用光栅图像格式解码器，供 MediaOps 回退路径推导小体积图片宽高。
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"path"
	"slices"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const (
	// MediaNamespaceImageGen 是模型生图结果归属的受控共享只读媒体命名空间。
	MediaNamespaceImageGen = "_imagegen"
	// MediaNamespaceScreenCap 是屏幕采集结果归属的受控共享只读媒体命名空间。
	MediaNamespaceScreenCap = "_screencap"
	// MediaNamespaceSession 是宿主向插件只读暴露会话附件的受控共享只读媒体命名空间。
	MediaNamespaceSession = "_session"

	// DefaultMediaListLimit 是 media.rw list/list_meta 未指定 limit 时的默认单页条目数。
	DefaultMediaListLimit = 100
	// MaxMediaListLimit 是 media.rw list/list_meta 单页允许的最大条目数（与 pluginapi.MaxViewListLimit 对齐）。
	MaxMediaListLimit = 200
	// DefaultAttachMediaMaxCount 是单次向活跃会话输入框附加媒体引用的默认数量上限。
	DefaultAttachMediaMaxCount = 16

	mediaRefPrefix          = "media://"
	maxMediaRefLen          = 512
	mediaMetaProbeBytes     = 64 * 1024
	mediaMetaDecodeMaxBytes = 4 * 1024 * 1024
)

// MediaMetaItem 描述已授权会话媒体对象的缩略图与只读元数据（与 media.rw list_meta 线协议字段对齐）。
type MediaMetaItem struct {
	MediaRef      string `json:"mediaRef"`
	ThumbRef      string `json:"thumbRef,omitempty"`
	SessionID     string `json:"sessionId,omitempty"`
	MIME          string `json:"mime,omitempty"`
	Size          int64  `json:"size,omitempty"`
	Width         int    `json:"width,omitempty"`
	Height        int    `json:"height,omitempty"`
	UpdatedAtUnix int64  `json:"updatedAtUnix,omitempty"`
}

// MediaMetaOps 是 MediaOps 的可选扩展接口，供宿主直接提供含缩略图、体积、宽高与修改时间的媒体元数据列表。
type MediaMetaOps interface {
	ListMeta(ctx context.Context, sessionID string) ([]MediaMetaItem, error)
}

type mediaListRequest struct {
	SessionID string `json:"sessionId,omitempty"`
	Offset    int    `json:"offset,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

type mediaListMetaResponse struct {
	SessionID string          `json:"sessionId"`
	Items     []MediaMetaItem `json:"items"`
	Total     int             `json:"total"`
	Offset    int             `json:"offset"`
	Limit     int             `json:"limit"`
	HasMore   bool            `json:"hasMore"`
}

// IsSharedMediaNamespace 报告 sessionID 是否属于宿主允许跨会话只读访问的受控共享命名空间。
func IsSharedMediaNamespace(sessionID string) bool {
	switch strings.TrimSpace(sessionID) {
	case MediaNamespaceImageGen, MediaNamespaceScreenCap, MediaNamespaceSession:
		return true
	default:
		return false
	}
}

// AuthorizeMediaSession 校验调用方会话对目标媒体会话命名空间的访问权限。
// requestedSessionID 留空时回落至 callerSessionID；同会话或受控共享命名空间放行；
// 非法段/路径穿越返回 CodeInvalidArgument，未授权跨会话访问严格返回 CodePermissionDenied。
func AuthorizeMediaSession(callerSessionID, requestedSessionID string) (string, error) {
	caller := strings.TrimSpace(callerSessionID)
	requested := strings.TrimSpace(requestedSessionID)

	if caller != "" && !IsSafeID(caller) {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid caller media sessionId")
	}
	if requested == "" {
		if caller == "" {
			return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "media sessionId is required")
		}
		return caller, nil
	}
	if !IsSafeID(requested) {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid requested media sessionId")
	}
	if IsSharedMediaNamespace(requested) || (caller != "" && requested == caller) {
		return requested, nil
	}
	// 因为目标会话既非调用方自身也不属于受控共享命名空间，所以在此严格阻断跨会话媒体越权访问。
	return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "cross-session media access is forbidden")
}

// ValidateAuthorizedMediaRef 校验 media:// 引用的格式安全性与跨会话授权边界。
// 两段引用 media://<sid>/<file> 必须通过 AuthorizeMediaSession 放行；单段引用 media://<file> 归属 callerSessionID。
func ValidateAuthorizedMediaRef(callerSessionID, mediaRef string) (targetSessionID, fileName string, err error) {
	ref := strings.TrimSpace(mediaRef)
	if !strings.HasPrefix(ref, mediaRefPrefix) || len(ref) > maxMediaRefLen {
		return "", "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "mediaRef must be a valid media:// URI")
	}
	rest := strings.TrimPrefix(ref, mediaRefPrefix)
	if rest == "" || !pluginapi.IsSafeRelativePath(rest) {
		return "", "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "mediaRef contains unsafe path segments")
	}

	first, second, hasSlash := strings.Cut(rest, "/")
	if hasSlash {
		if strings.Contains(second, "/") || !IsSafeID(first) || !isSafeMediaFileName(second) {
			return "", "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "mediaRef must use safe media://<sessionId>/<file> format")
		}
		targetSID, authErr := AuthorizeMediaSession(callerSessionID, first)
		if authErr != nil {
			return "", "", authErr
		}
		return targetSID, second, nil
	}

	if !isSafeMediaFileName(first) {
		return "", "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "mediaRef contains unsafe file name")
	}
	targetSID, authErr := AuthorizeMediaSession(callerSessionID, "")
	if authErr != nil {
		return "", "", authErr
	}
	return targetSID, first, nil
}

// ValidateAttachMediaRefs 在宿主将授权 media:// 引用附加到活跃会话输入框前执行统一校验。
// 默认数量上限为 16（maxCount==0 时生效），按规范化两段引用去重并保持首次出现顺序，任一未授权、非法或超限即拒绝。
func ValidateAttachMediaRefs(callerSessionID string, refs []string, maxCount int) ([]string, error) {
	if maxCount < 0 {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "attach media maxCount must be non-negative")
	}
	if maxCount == 0 {
		maxCount = DefaultAttachMediaMaxCount
	}
	if len(refs) == 0 {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "at least one mediaRef is required")
	}
	// 因为输入切片可能包含大量重复项导致无意义循环，所以设置合理的原始条目数护栏。
	maxInput := max(maxCount*8, 128)
	if len(refs) > maxInput {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "too many mediaRefs in attach request")
	}

	out := make([]string, 0, min(len(refs), maxCount))
	seen := make(map[string]struct{}, min(len(refs), maxCount))
	for _, raw := range refs {
		targetSID, fileName, err := ValidateAuthorizedMediaRef(callerSessionID, raw)
		if err != nil {
			return nil, err
		}
		canonical := formatCanonicalMediaRef(targetSID, fileName)
		if _, dup := seen[canonical]; dup {
			continue
		}
		if len(out) >= maxCount {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "attached mediaRefs exceed maximum count")
		}
		seen[canonical] = struct{}{}
		out = append(out, canonical)
	}
	return out, nil
}

// ValidateClipboardMediaRef 在宿主将媒体复制到系统剪贴板前校验其跨会话授权与图片扩展名白名单。
func ValidateClipboardMediaRef(callerSessionID, mediaRef string) (string, error) {
	targetSID, fileName, err := ValidateAuthorizedMediaRef(callerSessionID, mediaRef)
	if err != nil {
		return "", err
	}
	if !isAllowedClipboardImageExt(path.Ext(fileName)) {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "clipboard mediaRef must reference a supported image file")
	}
	return formatCanonicalMediaRef(targetSID, fileName), nil
}

func extMediaList(ctx context.Context, ops MediaOps, callerSessionID string, payload json.RawMessage) (json.RawMessage, error) {
	targetSID, offset, limit, err := decodeAuthorizedMediaListReq(callerSessionID, payload)
	if err != nil {
		return nil, err
	}
	rawItems, err := ops.List(ctx, targetSID)
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	all := sanitizeAuthorizedMediaRefs(targetSID, rawItems)
	total := len(all)
	page := slicePage(all, offset, limit)
	return MarshalJSON(map[string]any{
		"sessionId": targetSID,
		"items":     page,
		"mediaRefs": page,
		"total":     total,
		"offset":    offset,
		"limit":     limit,
		"hasMore":   offset+len(page) < total,
	})
}

func extMediaListMeta(ctx context.Context, ops MediaOps, callerSessionID string, payload json.RawMessage) (json.RawMessage, error) {
	targetSID, offset, limit, err := decodeAuthorizedMediaListReq(callerSessionID, payload)
	if err != nil {
		return nil, err
	}

	if metaOps, ok := ops.(MediaMetaOps); ok {
		rawItems, err := metaOps.ListMeta(ctx, targetSID)
		if err != nil {
			return nil, MapErr(ctx, err)
		}
		all := normalizeMediaMetaItems(targetSID, rawItems)
		slices.SortStableFunc(all, compareMediaMetaOrder)
		page := slicePage(all, offset, limit)
		return MarshalJSON(mediaListMetaResponse{
			SessionID: targetSID,
			Items:     page,
			Total:     len(all),
			Offset:    offset,
			Limit:     limit,
			HasMore:   offset+len(page) < len(all),
		})
	}

	rawRefs, err := ops.List(ctx, targetSID)
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	sortedRefs := sanitizeAuthorizedMediaRefs(targetSID, rawRefs)
	total := len(sortedRefs)
	// 因为回退路径下所有条目的 UpdatedAtUnix 均为 0，确定性顺序完全等价于 MediaRef 字典序，
	// 所以先切片出当前页再按需读取图片头，避免对未展示的大量媒体做无意义读盘。
	pageRefs := slicePage(sortedRefs, offset, limit)
	items := make([]MediaMetaItem, 0, len(pageRefs))
	for _, ref := range pageRefs {
		if ctx != nil && ctx.Err() != nil {
			return nil, MapErr(ctx, ctx.Err())
		}
		items = append(items, buildFallbackMediaMetaItem(ctx, ops, targetSID, ref))
	}
	return MarshalJSON(mediaListMetaResponse{
		SessionID: targetSID,
		Items:     items,
		Total:     total,
		Offset:    offset,
		Limit:     limit,
		HasMore:   offset+len(items) < total,
	})
}

func extMediaValidateAttach(callerSessionID string, payload json.RawMessage) (json.RawMessage, error) {
	var in struct {
		MediaRefs []string `json:"mediaRefs,omitempty"`
		Refs      []string `json:"refs,omitempty"`
		MediaRef  string   `json:"mediaRef,omitempty"`
		MaxCount  int      `json:"maxCount,omitempty"`
	}
	if err := DecodePayload(payload, &in); err != nil {
		return nil, err
	}
	if in.MaxCount < 0 {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "attach media maxCount must be non-negative")
	}
	refs := in.MediaRefs
	if len(refs) == 0 {
		refs = in.Refs
	}
	if len(refs) == 0 && strings.TrimSpace(in.MediaRef) != "" {
		refs = []string{in.MediaRef}
	}
	// 因为插件不得通过请求参数突破宿主输入框附加数量硬上限，所以仅允许收紧至 DefaultAttachMediaMaxCount 以内。
	limit := DefaultAttachMediaMaxCount
	if in.MaxCount > 0 && in.MaxCount < limit {
		limit = in.MaxCount
	}
	validated, err := ValidateAttachMediaRefs(callerSessionID, refs, limit)
	if err != nil {
		return nil, err
	}
	return MarshalJSON(map[string]any{
		"valid":     true,
		"sessionId": callerSessionID,
		"mediaRefs": validated,
		"count":     len(validated),
	})
}

func extMediaValidateClipboard(callerSessionID string, payload json.RawMessage) (json.RawMessage, error) {
	var in struct {
		MediaRef string `json:"mediaRef,omitempty"`
		URI      string `json:"uri,omitempty"`
	}
	if err := DecodePayload(payload, &in); err != nil {
		return nil, err
	}
	validated, err := ValidateClipboardMediaRef(callerSessionID, pickFirst(in.MediaRef, in.URI))
	if err != nil {
		return nil, err
	}
	return MarshalJSON(map[string]any{
		"valid":     true,
		"sessionId": callerSessionID,
		"mediaRef":  validated,
		"uri":       validated,
	})
}

func decodeAuthorizedMediaListReq(callerSessionID string, payload json.RawMessage) (targetSID string, offset, limit int, err error) {
	var in mediaListRequest
	if err = DecodePayload(payload, &in); err != nil {
		return "", 0, 0, err
	}
	targetSID, err = AuthorizeMediaSession(callerSessionID, in.SessionID)
	if err != nil {
		return "", 0, 0, err
	}
	limit, offset, err = clampPage(in.Limit, in.Offset, DefaultMediaListLimit, MaxMediaListLimit)
	if err != nil {
		return "", 0, 0, err
	}
	return targetSID, offset, limit, nil
}

func normalizeMediaMetaItems(targetSID string, raw []MediaMetaItem) []MediaMetaItem {
	out := make([]MediaMetaItem, 0, len(raw))
	for _, it := range raw {
		it.MediaRef = strings.TrimSpace(it.MediaRef)
		if it.MediaRef == "" {
			continue
		}
		if _, _, err := ValidateAuthorizedMediaRef(targetSID, it.MediaRef); err != nil {
			continue
		}
		it.SessionID = strings.TrimSpace(it.SessionID)
		if it.SessionID == "" {
			it.SessionID = targetSID
		}
		it.MIME = strings.TrimSpace(it.MIME)
		if it.MIME == "" {
			it.MIME = mediaMIMEFromRef(it.MediaRef)
		}
		it.ThumbRef = strings.TrimSpace(it.ThumbRef)
		if it.ThumbRef != "" {
			if _, _, err := ValidateAuthorizedMediaRef(targetSID, it.ThumbRef); err != nil {
				it.ThumbRef = ""
			}
		}
		if it.ThumbRef == "" && isImageMIME(it.MIME) {
			it.ThumbRef = it.MediaRef
		}
		if it.Size < 0 {
			it.Size = 0
		}
		if it.Width < 0 {
			it.Width = 0
		}
		if it.Height < 0 {
			it.Height = 0
		}
		if it.UpdatedAtUnix < 0 {
			it.UpdatedAtUnix = 0
		}
		out = append(out, it)
	}
	return out
}

func buildFallbackMediaMetaItem(ctx context.Context, ops MediaOps, targetSID, ref string) MediaMetaItem {
	item := MediaMetaItem{
		MediaRef:  ref,
		SessionID: targetSID,
		MIME:      mediaMIMEFromRef(ref),
	}
	if _, _, err := ValidateAuthorizedMediaRef(targetSID, ref); err != nil {
		return item
	}
	probeImage := item.MIME == "" || isImageMIME(item.MIME)
	if rr, ok := ops.(mediaRangeReader); ok {
		fillFallbackMetaFromRange(ctx, ops, rr, targetSID, ref, probeImage, &item)
	} else if probeImage {
		fillFallbackMetaFromRead(ctx, ops, targetSID, ref, &item)
	}
	if isImageMIME(item.MIME) {
		item.ThumbRef = item.MediaRef
	}
	return item
}

func fillFallbackMetaFromRange(
	ctx context.Context,
	ops MediaOps,
	rr mediaRangeReader,
	targetSID, ref string,
	probeImage bool,
	item *MediaMetaItem,
) {
	probeBytes := 1
	if probeImage {
		probeBytes = mediaMetaProbeBytes
	}
	mt, chunk, total, err := rr.ReadRange(ctx, targetSID, ref, 0, probeBytes)
	if err != nil {
		return
	}
	if cleanMT := strings.TrimSpace(mt); cleanMT != "" {
		item.MIME = cleanMT
	}
	if total > 0 {
		item.Size = int64(total)
	}
	if total <= 0 || total > mediaMetaDecodeMaxBytes || !isImageMIME(item.MIME) {
		return
	}
	if w, h, ok := decodeImageDimensions(chunk); ok {
		item.Width, item.Height = w, h
		return
	}
	if len(chunk) >= total {
		return
	}
	// 因为部分 JPEG 的 EXIF/ICC 元数据头可能超过首批 64 KiB，所以在安全体积上限内回退全量读一次以推导宽高。
	_, full, err := ops.Read(ctx, targetSID, ref)
	if err != nil || len(full) > mediaMetaDecodeMaxBytes {
		return
	}
	if w, h, ok := decodeImageDimensions(full); ok {
		item.Width, item.Height = w, h
	}
}

func fillFallbackMetaFromRead(ctx context.Context, ops MediaOps, targetSID, ref string, item *MediaMetaItem) {
	mt, data, err := ops.Read(ctx, targetSID, ref)
	if err != nil {
		return
	}
	if cleanMT := strings.TrimSpace(mt); cleanMT != "" {
		item.MIME = cleanMT
	}
	item.Size = int64(len(data))
	if len(data) == 0 || len(data) > mediaMetaDecodeMaxBytes || !isImageMIME(item.MIME) {
		return
	}
	if w, h, ok := decodeImageDimensions(data); ok {
		item.Width, item.Height = w, h
	}
}

func decodeImageDimensions(data []byte) (int, int, bool) {
	if len(data) == 0 {
		return 0, 0, false
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return 0, 0, false
	}
	return cfg.Width, cfg.Height, true
}

func compareMediaMetaOrder(a, b MediaMetaItem) int {
	if a.UpdatedAtUnix != b.UpdatedAtUnix {
		if a.UpdatedAtUnix > b.UpdatedAtUnix {
			return -1
		}
		return 1
	}
	return strings.Compare(a.MediaRef, b.MediaRef)
}

func sanitizeAuthorizedMediaRefs(targetSID string, raw []string) []string {
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, r := range raw {
		clean := strings.TrimSpace(r)
		if clean == "" {
			continue
		}
		// 因为底层 MediaOps.List 可能来自自定义实现，所以在网关层复检跨会话授权并去重，防止未授权引用外泄。
		if _, _, err := ValidateAuthorizedMediaRef(targetSID, clean); err != nil {
			continue
		}
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	slices.Sort(out)
	return out
}

func formatCanonicalMediaRef(targetSessionID, fileName string) string {
	return mediaRefPrefix + targetSessionID + "/" + fileName
}

func isSafeMediaFileName(name string) bool {
	return IsSafeID(name) && !strings.HasPrefix(name, ".")
}

func isAllowedClipboardImageExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp", ".tif", ".tiff":
		return true
	default:
		return false
	}
}

func isImageMIME(mimeType string) bool {
	mt := strings.ToLower(strings.TrimSpace(mimeType))
	if semi := strings.IndexByte(mt, ';'); semi >= 0 {
		mt = strings.TrimSpace(mt[:semi])
	}
	return strings.HasPrefix(mt, "image/") && mt != "image/svg+xml"
}

func mediaMIMEFromRef(mediaRef string) string {
	switch strings.ToLower(path.Ext(strings.TrimSpace(mediaRef))) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".bmp":
		return "image/bmp"
	case ".tif", ".tiff":
		return "image/tiff"
	case ".pdf":
		return "application/pdf"
	case ".txt":
		return "text/plain"
	case ".mp3":
		return "audio/mpeg"
	case ".wav":
		return "audio/wav"
	default:
		return ""
	}
}
