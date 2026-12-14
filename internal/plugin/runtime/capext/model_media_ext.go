// model_media_ext.go 注册并实装模型补全、生图、用量统计、会话媒体读写与受控废纸篓高阶能力处理器。
// 核心入口 registerModelMediaExtHandlers 由 RegisterAll 装配，并串联 resources_git.go 的资源/Git/变更能力。
package capext

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"mime"
	"slices"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capimpl"
)

const (
	extMaxModelTokens      = 16384
	extMaxPromptBytes      = 64 * 1024
	extMaxMediaBytes       = 16 * 1024 * 1024
	extMaxMediaB64Bytes    = ((extMaxMediaBytes + 2) / 3) * 4
	extMediaReadChunkBytes = pluginapi.MaxStdioChunkBytes
	// usageScanPageByteBudget 预留余量给汇总字段、breakdown 与网关归一化包装，确保单页严格低于 MaxPayloadBytes（256 KiB）。
	usageScanPageByteBudget = 200 * 1024
	usageScanRecordMaxBytes = pluginapi.MaxPayloadBytes - 4096
	usageScanHeaderReserve  = 1024
)

type extGateway struct {
	r    *capimpl.Router
	deps Deps
}

func registerModelMediaExtHandlers(r *capimpl.Router, deps Deps) {
	if r == nil {
		return
	}
	gw := &extGateway{r: r, deps: deps}
	registerAudited(r, deps, pluginapi.CapModelComplete, gw.handleModelComplete)
	registerAudited(r, deps, pluginapi.CapModelImage, gw.handleModelImage)
	registerAudited(r, deps, pluginapi.CapUsageScan, gw.handleUsageScan)
	registerAudited(r, deps, pluginapi.CapMediaRW, gw.handleMediaRW)
	registerAudited(r, deps, pluginapi.CapSystemTrash, gw.handleSystemTrash)
	gw.registerResourceGitHandlers()
}

func (g *extGateway) handleModelComplete(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	if g.deps.ModelOps == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "model capability is not configured")
	}
	if a := strings.ToLower(strings.TrimSpace(req.Action)); a != "" && a != "complete" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown model.complete action %q", a))
	}
	in, err := extDecodeModelComplete(req.Payload)
	if err != nil {
		return nil, err
	}
	resp, err := g.deps.ModelOps.Complete(ctx, in)
	return marshalResult(ctx, resp, "{}", err)
}

func extDecodeModelComplete(raw json.RawMessage) (ModelCompleteRequest, error) {
	var wire struct {
		Model, System string
		Messages      []json.RawMessage
		MaxTokens     int
		Temperature   *float64
	}
	if err := DecodePayload(raw, &wire); err != nil {
		return ModelCompleteRequest{}, err
	}
	if len(wire.Messages) == 0 {
		return ModelCompleteRequest{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "model.complete requires non-empty messages")
	}
	msgs := make([]llm.Message, 0, len(wire.Messages))
	for i, rawMsg := range wire.Messages {
		var m llm.Message
		if err := json.Unmarshal(rawMsg, &m); err != nil {
			var simple struct{ Role, Content string }
			if json.Unmarshal(rawMsg, &simple) != nil {
				return ModelCompleteRequest{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("invalid message[%d]", i))
			}
			m = llm.Message{Role: simple.Role}
			if simple.Content != "" {
				m.Content = []llm.Content{{Type: "text", Text: simple.Content}}
			}
		}
		if m.Role = strings.TrimSpace(m.Role); m.Role == "" || len(m.Content) == 0 {
			return ModelCompleteRequest{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("message[%d] requires role and content", i))
		}
		msgs = append(msgs, m)
	}
	if wire.MaxTokens < 0 {
		return ModelCompleteRequest{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "maxTokens must be non-negative")
	}
	if wire.Temperature != nil {
		if t := *wire.Temperature; math.IsNaN(t) || math.IsInf(t, 0) || t < 0 || t > 2 {
			return ModelCompleteRequest{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "temperature must be in [0, 2]")
		}
	}
	return ModelCompleteRequest{
		Model: strings.TrimSpace(wire.Model), System: wire.System, Messages: msgs,
		MaxTokens: min(wire.MaxTokens, extMaxModelTokens), Temperature: wire.Temperature,
	}, nil
}

func (g *extGateway) handleModelImage(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	if g.deps.ModelOps == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "model image capability is not configured")
	}
	if a := strings.ToLower(strings.TrimSpace(req.Action)); a != "" && a != "generate" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown model.image action %q", a))
	}
	var in ModelImageRequest
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	in.Prompt = strings.TrimSpace(in.Prompt)
	in.Model = strings.TrimSpace(in.Model)
	in.AspectRatio = strings.TrimSpace(in.AspectRatio)
	in.Size = strings.TrimSpace(in.Size)
	in.Quality = strings.TrimSpace(in.Quality)
	in.Background = strings.TrimSpace(in.Background)
	if in.Prompt == "" || len(in.Prompt) > extMaxPromptBytes {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "model.image requires valid prompt")
	}
	if in.Count < 0 {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "model.image count must be non-negative")
	}
	if in.Count > 4 {
		in.Count = 4
	}
	sid := g.boundSessionID(req, in.SessionID)
	if sid != "" && !IsSafeID(sid) {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid model.image sessionId")
	}
	in.SessionID = sid
	if len(in.ReferenceMediaRefs) > 10 {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "model.image accepts at most 10 reference media refs")
	}
	if len(in.ReferenceMediaRefs) > 0 {
		cleanedRefs := make([]string, 0, len(in.ReferenceMediaRefs))
		for _, rawRef := range in.ReferenceMediaRefs {
			ref := strings.TrimSpace(rawRef)
			if ref == "" {
				continue
			}
			if _, _, err := ValidateAuthorizedMediaRef(sid, ref); err != nil {
				return nil, err
			}
			cleanedRefs = append(cleanedRefs, ref)
		}
		in.ReferenceMediaRefs = cleanedRefs
	}
	if tc, ok := g.r.LookupCall(req.CallID); ok && tc.OnOutput != nil {
		startedAtMs := time.Now().UnixMilli()
		in.OnRetry = func(attempt int, delayMs int64, reason string) {
			line, mErr := json.Marshal(map[string]any{
				"stage":       "retrying",
				"model":       in.Model,
				"modelName":   in.Model,
				"aspectRatio": in.AspectRatio,
				"quality":     in.Quality,
				"count":       max(1, in.Count),
				"edit":        len(in.ReferenceMediaRefs) > 0,
				"startedAt":   startedAtMs,
				"prompt":      in.Prompt,
				"retry": map[string]any{
					"attempt": attempt,
					"delayMs": delayMs,
					"reason":  strings.TrimSpace(reason),
				},
			})
			if mErr == nil {
				tc.OnOutput(string(line) + "\n")
			}
		}
	}
	resp, err := g.deps.ModelOps.GenerateImage(ctx, in)
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	return normalizeModelImageResponse(resp, sid)
}

func normalizeModelImageResponse(resp ModelImageResponse, sessionID string) (json.RawMessage, error) {
	items := make([]ImageResult, 0, max(len(resp.Images), 1))
	if len(resp.Images) > 0 {
		for _, img := range resp.Images {
			ref := ensureSessionMediaRef(img.Ref, sessionID)
			if ref == "" {
				continue
			}
			img.Ref = ref
			img.MIME = strings.TrimSpace(img.MIME)
			img.RevisedPrompt = strings.TrimSpace(img.RevisedPrompt)
			img.Caption = strings.TrimSpace(img.Caption)
			items = append(items, img)
		}
	} else if ref := ensureSessionMediaRef(resp.MediaRef, sessionID); ref != "" {
		items = append(items, ImageResult{
			Ref:  ref,
			MIME: strings.TrimSpace(resp.MIME),
		})
	}
	out := map[string]any{"images": items}
	if m := strings.TrimSpace(resp.Model); m != "" {
		out["model"] = m
	}
	if p := strings.TrimSpace(resp.Protocol); p != "" {
		out["protocol"] = p
	}
	return MarshalJSON(out)
}

func ensureSessionMediaRef(rawRef, sessionID string) string {
	ref := strings.TrimSpace(rawRef)
	if ref == "" || !strings.HasPrefix(ref, "media://") {
		return ref
	}
	rest := strings.TrimPrefix(ref, "media://")
	if rest == "" || strings.Contains(rest, "/") {
		return ref
	}
	sid := pickFirst(sessionID, "_imagegen")
	return "media://" + sid + "/" + rest
}

func (g *extGateway) handleUsageScan(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	if g.deps.ModelOps == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "usage scan capability is not configured")
	}
	if a := strings.ToLower(strings.TrimSpace(req.Action)); a != "" && a != "scan" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown usage.scan action %q", a))
	}
	var in UsageScanRequest
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	in.SessionID = strings.TrimSpace(in.SessionID)
	in.SinceRFC = strings.TrimSpace(in.SinceRFC)
	in.UntilRFC = strings.TrimSpace(in.UntilRFC)
	in.Cursor = strings.TrimSpace(in.Cursor)
	if in.SessionID != "" && !IsSafeID(in.SessionID) {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid usage.scan sessionId")
	}
	if in.Limit < 0 {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "usage.scan limit must be non-negative")
	}
	if in.Limit == 0 {
		in.Limit = DefaultUsageScanLimit
	} else if in.Limit > MaxUsageScanLimit {
		in.Limit = MaxUsageScanLimit
	}
	if in.Cursor != "" && !isSafeUsageCursor(in.Cursor) {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid usage.scan cursor")
	}
	if in.SinceUnix < 0 || in.UntilUnix < 0 {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "usage.scan unix timestamp must be non-negative")
	}
	sinceT, err1 := resolveUsageTimestamp(&in.SinceRFC, &in.SinceUnix)
	untilT, err2 := resolveUsageTimestamp(&in.UntilRFC, &in.UntilUnix)
	if err1 != nil || err2 != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid RFC3339 usage.scan timestamp")
	}
	if !sinceT.IsZero() && !untilT.IsZero() && sinceT.After(untilT) {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "usage.scan since must not be after until")
	}
	raw, err := g.deps.ModelOps.ScanUsage(ctx, in)
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	return normalizeUsageScanResponse(raw)
}

func resolveUsageTimestamp(rfc *string, unixSec *int64) (time.Time, error) {
	if *rfc != "" {
		t, err := time.Parse(time.RFC3339Nano, *rfc)
		if err != nil {
			return time.Time{}, err
		}
		if *unixSec == 0 {
			*unixSec = t.Unix()
		}
		return t, nil
	}
	if *unixSec > 0 {
		t := time.Unix(*unixSec, 0).UTC()
		*rfc = t.Format(time.RFC3339)
		return t, nil
	}
	return time.Time{}, nil
}

// BuildUsageScanResponse 对账本记录按会话过滤并汇总全窗口统计，同时按 (ts ASC, id ASC) 确定性顺序
// 执行条数上限与 200 KiB 字节预算双重保护的游标分页编码，保证单页响应永不超出 256 KiB 线协议上限。
func BuildUsageScanResponse(recs []session.SpendRecord, req UsageScanRequest) (json.RawMessage, error) {
	if req.Limit < 0 {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "usage.scan limit must be non-negative")
	}
	limit := req.Limit
	if limit == 0 {
		limit = DefaultUsageScanLimit
	} else if limit > MaxUsageScanLimit {
		limit = MaxUsageScanLimit
	}

	var hasCursor bool
	var cursorTS, cursorID int64
	if rawCursor := strings.TrimSpace(req.Cursor); rawCursor != "" {
		var err error
		cursorTS, cursorID, err = ParseUsageScanCursor(rawCursor)
		if err != nil {
			return nil, err
		}
		hasCursor = true
	}

	sessionFilter := strings.TrimSpace(req.SessionID)
	matched := make([]session.SpendRecord, 0, len(recs))
	var inTokens, outTokens, cacheRead, cacheWrite int64
	var totalCost float64
	for _, r := range recs {
		if sessionFilter != "" && r.SessionID != sessionFilter {
			continue
		}
		matched = append(matched, r)
		inTokens += int64(r.Input)
		outTokens += int64(r.Output)
		cacheRead += int64(r.CacheRead)
		cacheWrite += int64(r.CacheWrite)
		totalCost += finiteFloat64(r.Cost)
	}
	if !slices.IsSortedFunc(matched, compareSpendRecordOrder) {
		slices.SortStableFunc(matched, compareSpendRecordOrder)
	}

	start := 0
	if hasCursor {
		lo, hi := 0, len(matched)
		for lo < hi {
			mid := int(uint(lo+hi) >> 1)
			r := matched[mid]
			if r.Timestamp > cursorTS || (r.Timestamp == cursorTS && r.ID > cursorID) {
				hi = mid
			} else {
				lo = mid + 1
			}
		}
		start = lo
	}

	var pageRecords []json.RawMessage
	var lastIncluded session.SpendRecord
	usedBytes := usageScanHeaderReserve
	for i := start; i < len(matched) && len(pageRecords) < limit; i++ {
		recBytes, err := json.Marshal(spendRecordToUsage(matched[i]))
		if err != nil {
			return nil, pluginapi.NewError(pluginapi.CodeHandlerError, "failed to encode usage.scan record")
		}
		if len(recBytes) > usageScanRecordMaxBytes {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidResult, "usage.scan record exceeds payload limit")
		}
		// 因为 capability.request 响应载荷存在 256 KiB 硬上限，超预算时在当前页提前截断并由下一页游标续读。
		if len(pageRecords) > 0 && usedBytes+len(recBytes)+1 > usageScanPageByteBudget {
			break
		}
		pageRecords = append(pageRecords, json.RawMessage(recBytes))
		usedBytes += len(recBytes) + 1
		lastIncluded = matched[i]
	}

	nextCursor := ""
	if start+len(pageRecords) < len(matched) {
		nextCursor = FormatUsageScanCursor(lastIncluded.Timestamp, lastIncluded.ID)
	}

	totalEntries := int64(len(matched))
	resp := struct {
		Entries          int64             `json:"entries"`
		Requests         int64             `json:"requests"`
		TotalCost        float64           `json:"totalCost"`
		InputTokens      int64             `json:"inputTokens"`
		OutputTokens     int64             `json:"outputTokens"`
		CacheReadTokens  int64             `json:"cacheReadTokens"`
		CacheWriteTokens int64             `json:"cacheWriteTokens"`
		Records          []json.RawMessage `json:"records,omitempty"`
		NextCursor       string            `json:"nextCursor,omitempty"`
	}{
		Entries:          totalEntries,
		Requests:         totalEntries,
		TotalCost:        totalCost,
		InputTokens:      inTokens,
		OutputTokens:     outTokens,
		CacheReadTokens:  cacheRead,
		CacheWriteTokens: cacheWrite,
		Records:          pageRecords,
		NextCursor:       nextCursor,
	}
	return MarshalJSON(resp)
}

func isJSONNumber(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || (trimmed[0] != '-' && (trimmed[0] < '0' || trimmed[0] > '9')) {
		return false
	}
	var n json.Number
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	return dec.Decode(&n) == nil
}

func normalizeUsageScanResponse(raw json.RawMessage) (json.RawMessage, error) {
	// 使用 json.RawMessage 保留原始数值与 records 明细，避免 map[string]any 将大 int64 毫秒时间戳转为科学计数法。
	obj := map[string]json.RawMessage{}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 {
		if !json.Valid(trimmed) || trimmed[0] != '{' {
			return nil, pluginapi.NewError(pluginapi.CodeHandlerError, "usage.scan returned invalid JSON")
		}
		if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
			return nil, pluginapi.NewError(pluginapi.CodeHandlerError, "usage.scan returned invalid JSON")
		}
	}
	if _, hasReq := obj["requests"]; !hasReq {
		if ent, hasEnt := obj["entries"]; hasEnt && isJSONNumber(ent) {
			obj["requests"] = ent
		}
	}
	if _, hasEnt := obj["entries"]; !hasEnt {
		if reqs, hasReq := obj["requests"]; hasReq && isJSONNumber(reqs) {
			obj["entries"] = reqs
		}
	}
	zero := json.RawMessage("0")
	for _, k := range []string{"inputTokens", "outputTokens", "cacheReadTokens", "cacheWriteTokens", "requests", "totalCost", "entries"} {
		if v, ok := obj[k]; !ok || bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			obj[k] = zero
		}
	}
	if v, ok := obj["breakdown"]; !ok || bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
		obj["breakdown"] = json.RawMessage("{}")
	}
	if v, ok := obj["nextCursor"]; ok {
		clean := bytes.TrimSpace(v)
		if bytes.Equal(clean, []byte(`""`)) || bytes.Equal(clean, []byte("null")) {
			delete(obj, "nextCursor")
		}
	}
	out, err := MarshalJSON(obj)
	if err != nil {
		return nil, err
	}
	if len(out) > pluginapi.MaxPayloadBytes {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidResult, "usage.scan response exceeds 256 KiB payload limit")
	}
	return out, nil
}

func (g *extGateway) handleMediaRW(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	if g.deps.MediaOps == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "media capability is not configured")
	}
	sessionID := g.boundSessionID(req, "")
	// 因为独立画廊等无活跃会话界面仍需只读访问受控共享命名空间，所以仅在非空且非法时前置拒绝；
	// 写操作 save 强制要求非空会话，其余动作交由 AuthorizeMediaSession / ValidateAuthorizedMediaRef 统一裁决。
	if sessionID != "" && !IsSafeID(sessionID) {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "media.rw requires valid sessionId")
	}
	switch action := strings.ToLower(strings.TrimSpace(req.Action)); action {
	case "save":
		if sessionID == "" {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "media.save requires valid sessionId")
		}
		return extMediaSave(ctx, g.deps.MediaOps, sessionID, req.Payload)
	case "read":
		return extMediaRead(ctx, g.deps.MediaOps, sessionID, req.Payload)
	case "list":
		return extMediaList(ctx, g.deps.MediaOps, sessionID, req.Payload)
	case "list_meta":
		return extMediaListMeta(ctx, g.deps.MediaOps, sessionID, req.Payload)
	case "validate_attach":
		return extMediaValidateAttach(sessionID, req.Payload)
	case "validate_clipboard":
		return extMediaValidateClipboard(sessionID, req.Payload)
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown media.rw action %q", action))
	}
}

func extMediaSave(ctx context.Context, ops MediaOps, sessionID string, payload json.RawMessage) (json.RawMessage, error) {
	var in struct{ MIME, MimeType, DataBase64, Data string }
	// 媒体写入最大允许 16 MiB 原始字节对应的 Base64 载荷，使用专属体积上限避免被常规 256 KiB 载荷限制误拒。
	if err := decodePayloadMax(payload, &in, extMaxMediaB64Bytes+4096); err != nil {
		return nil, err
	}
	mediaType, err := extValidateMediaMIME(pickFirst(in.MIME, in.MimeType))
	if err != nil {
		return nil, err
	}
	rawB64 := strings.TrimSpace(pickFirst(in.DataBase64, in.Data))
	if rawB64 == "" || len(rawB64) > extMaxMediaB64Bytes {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "media payload must be non-empty and <= 16 MiB")
	}
	data, err := base64.StdEncoding.DecodeString(rawB64)
	if err != nil || len(data) == 0 || len(data) > extMaxMediaBytes {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid or oversized base64 media payload")
	}
	ref, err := ops.Save(ctx, sessionID, mediaType, data)
	return marshalResult(ctx, map[string]any{"mediaRef": ref, "uri": ref, "mime": mediaType, "mimeType": mediaType, "size": len(data)}, "{}", err)
}

type mediaRangeReader interface {
	ReadRange(ctx context.Context, sessionID, mediaRef string, offset, maxBytes int) (mimeType string, chunk []byte, totalSize int, err error)
}

func extMediaRead(ctx context.Context, ops MediaOps, sessionID string, payload json.RawMessage) (json.RawMessage, error) {
	var in struct {
		MediaRef, URI    string
		Offset, MaxBytes int
	}
	if err := DecodePayload(payload, &in); err != nil {
		return nil, err
	}
	if in.Offset < 0 || in.MaxBytes < 0 {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "media.read requires non-negative range")
	}
	ref := strings.TrimSpace(pickFirst(in.MediaRef, in.URI))
	// 因为底层 MediaOps 实现可能是自定义存储或测试替身，所以在网关层强制执行跨会话授权校验，杜绝越权读盘。
	if _, _, err := ValidateAuthorizedMediaRef(sessionID, ref); err != nil {
		return nil, err
	}
	var (
		mediaType string
		chunk     []byte
		total     int
		err       error
	)
	if in.Offset > 0 || in.MaxBytes > 0 {
		limit := in.MaxBytes
		if limit <= 0 || limit > extMediaReadChunkBytes {
			limit = extMediaReadChunkBytes
		}
		if rr, ok := ops.(mediaRangeReader); ok {
			mediaType, chunk, total, err = rr.ReadRange(ctx, sessionID, ref, in.Offset, limit)
		} else {
			mediaType, chunk, err = ops.Read(ctx, sessionID, ref)
			if err == nil {
				total = len(chunk)
				start := min(in.Offset, total)
				chunk = chunk[start:min(start+limit, total)]
			}
		}
	} else {
		mediaType, chunk, err = ops.Read(ctx, sessionID, ref)
		total = len(chunk)
	}
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	if total > extMaxMediaBytes {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidResult, "media object exceeds 16 MiB limit")
	}
	start := min(in.Offset, total)
	nextOffset := start + len(chunk)
	return marshalResult(ctx, map[string]any{
		"mediaRef": ref, "uri": ref, "mime": mediaType, "mimeType": mediaType,
		"dataBase64": base64.StdEncoding.EncodeToString(chunk), "size": total,
		"offset": start, "chunkBytes": len(chunk), "nextOffset": nextOffset, "eof": nextOffset >= total,
	}, "{}", nil)
}

func extValidateMediaMIME(raw string) (string, error) {
	mt, _, err := mime.ParseMediaType(strings.TrimSpace(raw))
	if err != nil {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid media MIME type")
	}
	mt = strings.ToLower(strings.TrimSpace(mt))
	major, sub, ok := strings.Cut(mt, "/")
	if !ok || len(sub) == 0 || len(sub) > 64 || !isLowerAlnum(sub[0]) {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid media MIME subtype")
	}
	for i := 1; i < len(sub); i++ {
		if c := sub[i]; !isLowerAlnum(c) && c != '.' && c != '+' && c != '-' {
			return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid media MIME subtype")
		}
	}
	if major == "image" || major == "audio" || mt == "application/pdf" || mt == "text/plain" {
		return mt, nil
	}
	return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("disallowed media MIME type %q", mt))
}

func (g *extGateway) handleSystemTrash(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	if g.deps.TrashFn == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "system.trash is not configured")
	}
	if a := strings.ToLower(strings.TrimSpace(req.Action)); a != "" && a != "trash" && a != "move" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown system.trash action %q", a))
	}
	var in struct{ Path string }
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	rawPath := strings.TrimSpace(in.Path)
	if rawPath == "" || strings.ContainsRune(rawPath, '\x00') {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "system.trash requires valid path")
	}
	scope, readOnly := g.resolveWorkspaceScope(ctx, req)
	abs, err := extValidateWorkspaceMutationPath(scope, g.deps.DataDir, readOnly, rawPath)
	if err != nil {
		return nil, err
	}
	return marshalResult(ctx, map[string]any{"trashed": true, "path": abs}, "{}", g.deps.TrashFn(ctx, abs))
}

// ResolveAuthorizedAttachMediaPaths 对草稿附加的 media:// 引用批量执行跨会话授权校验并解析为本地路径列表。
func ResolveAuthorizedAttachMediaPaths(sessionID string, rawRefs []string, resolve func(string) (string, string, error)) []string {
	refs := make([]string, 0, len(rawRefs))
	for _, item := range rawRefs {
		if t := strings.TrimSpace(item); t != "" {
			refs = append(refs, t)
		}
	}
	validated, err := ValidateAttachMediaRefs(strings.TrimSpace(sessionID), refs, 0)
	if len(refs) == 0 || err != nil || resolve == nil {
		return nil
	}
	paths := make([]string, 0, len(validated))
	for _, ref := range validated {
		if absPath, _, resolveErr := resolve(ref); resolveErr == nil && absPath != "" {
			paths = append(paths, absPath)
		}
	}
	return paths
}
