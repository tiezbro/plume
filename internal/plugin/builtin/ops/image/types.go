// types.go 定义 plume.image 领域常量、生图进度载荷、结构化错误分类、结果详情与纯标准库参数归一化辅助。
package image

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const (
	// PluginID 是 AI 生图与画廊内置插件的保留插件 ID。
	PluginID = "plume.image"
	// ToolName 是注册给 Agent 的生图/改图工具名。
	ToolName = "image_generate"
	// StoreKVKey 是画廊谱系索引在插件持久化 KV 中的主键名。
	StoreKVKey = "image-gallery/index.json"
	// RecordKindDrawn 表示由 image_generate 生成的图片记录。
	RecordKindDrawn = "drawn"
	// RecordKindGiven 表示作为参考输入（附件、截图、标注副本等）记录的非生成图。
	RecordKindGiven = "given"

	// ErrorHintBilling 表示模型额度用完或触发限流。
	ErrorHintBilling = "check-billing"
	// ErrorHintKey 表示当前 API 密钥无权限使用目标模型。
	ErrorHintKey = "check-key"
	// ErrorHintBlocked 表示请求被内容安全策略拒绝。
	ErrorHintBlocked = "blocked"

	// MaxImageCount 限制单次生图最大张数。
	MaxImageCount = 4

	maxErrorDetailRunes = 400
)

// RetryInfo 描述生图网络不稳定等待重试时的状态。
type RetryInfo struct {
	Attempt int    `json:"attempt"`
	DelayMs int64  `json:"delayMs"`
	Reason  string `json:"reason,omitempty"`
}

// ErrorInfo 描述需向用户呈现具体处理建议的结构化生图错误。
type ErrorInfo struct {
	Hint         string `json:"hint,omitempty"`
	Summary      string `json:"summary"`
	Detail       string `json:"detail,omitempty"`
	RetryAfterMs int64  `json:"retryAfterMs,omitempty"`
}

// ToolOutputDetails 是通过 ToolResult.Details 传给宿主 media_gallery 工具卡渲染的结构化载荷。
type ToolOutputDetails struct {
	Title          string                       `json:"title,omitempty"`
	Prompt         string                       `json:"prompt"`
	Model          string                       `json:"model"`
	ModelName      string                       `json:"modelName,omitempty"`
	Protocol       string                       `json:"protocol,omitempty"`
	AspectRatio    string                       `json:"aspectRatio,omitempty"`
	Quality        string                       `json:"quality,omitempty"`
	Background     string                       `json:"background,omitempty"`
	Count          int                          `json:"count"`
	RequestedCount int                          `json:"requestedCount,omitempty"`
	Edit           bool                         `json:"edit,omitempty"`
	DurationMs     int64                        `json:"durationMs,omitempty"`
	ShapeHint      float64                      `json:"shapeHint,omitempty"`
	SourceMedias   []string                     `json:"sourceMedias,omitempty"`
	MediaRefs      []string                     `json:"mediaRefs,omitempty"`
	Paths          []string                     `json:"paths,omitempty"`
	RevisedPrompt  string                       `json:"revisedPrompt,omitempty"`
	Records        []Record                     `json:"records,omitempty"`
	Items          []pluginapi.MediaGalleryItem `json:"items,omitempty"`
	Status         string                       `json:"status,omitempty"`
	StatusTone     string                       `json:"statusTone,omitempty"`
	Error          string                       `json:"error,omitempty"`
	ErrorText      string                       `json:"errorText,omitempty"`
	ErrorInfo      *ErrorInfo                   `json:"errorInfo,omitempty"`
}

// ProgressPayload 是执行期间经 ToolProgress 推送给对话卡片的实时进度元数据。
type ProgressPayload struct {
	Stage       string     `json:"stage"`
	Model       string     `json:"model,omitempty"`
	ModelName   string     `json:"modelName,omitempty"`
	AspectRatio string     `json:"aspectRatio,omitempty"`
	Quality     string     `json:"quality,omitempty"`
	Count       int        `json:"count"`
	Edit        bool       `json:"edit,omitempty"`
	StartedAt   int64      `json:"startedAt,omitempty"`
	ShapeHint   float64    `json:"shapeHint,omitempty"`
	Retry       *RetryInfo `json:"retry,omitempty"`
	Prompt      string     `json:"prompt,omitempty"`
}

// NormalizeCount 将生图张数钳制在 [1, MaxImageCount] 合法范围内。
func NormalizeCount(n int) int {
	if n <= 0 {
		return 1
	}
	if n > MaxImageCount {
		return MaxImageCount
	}
	return n
}

// NormalizeQuality 归一化质量档位（low|medium|high|max），未知或空值保持空以便由模型使用默认档。
func NormalizeQuality(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "low":
		return "low"
	case "medium":
		return "medium"
	case "high":
		return "high"
	case "max":
		return "max"
	default:
		return ""
	}
}

// NormalizeBackground 归一化背景模式（opaque|transparent），未知或空值保持空。
func NormalizeBackground(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "opaque":
		return "opaque"
	case "transparent":
		return "transparent"
	default:
		return ""
	}
}

// AspectRatioToSize 将常见宽高比映射为生图协议标准像素尺寸串；空值返回空串以便沿用宿主默认尺寸。
func AspectRatioToSize(ratio string) string {
	clean := strings.TrimSpace(strings.ToLower(ratio))
	switch clean {
	case "", "auto":
		return ""
	case "1:1", "square":
		return "1024x1024"
	case "16:9", "landscape", "3:2":
		return "1536x1024"
	case "9:16", "portrait", "2:3":
		return "1024x1536"
	case "4:3":
		return "1280x960"
	case "3:4":
		return "960x1280"
	case "21:9":
		return "1792x768"
	default:
		if isPixelSizeLiteral(clean) {
			return clean
		}
		return "1024x1024"
	}
}

func isPixelSizeLiteral(s string) bool {
	left, right, ok := strings.Cut(s, "x")
	if !ok || left == "" || right == "" {
		return false
	}
	w, errW := strconv.Atoi(left)
	h, errH := strconv.Atoi(right)
	return errW == nil && errH == nil && w > 0 && h > 0
}

// LastProgressPayload 从换行分隔的实时输出日志中提取最后一行合法的 ProgressPayload。
func LastProgressPayload(raw string) (ProgressPayload, bool) {
	if strings.TrimSpace(raw) == "" {
		return ProgressPayload{}, false
	}
	lines := strings.Split(raw, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		var p ProgressPayload
		if json.Unmarshal([]byte(line), &p) == nil && (p.Stage != "" || p.Count > 0 || p.Model != "" || p.StartedAt > 0) {
			return p, true
		}
	}
	return ProgressPayload{}, false
}

// ClassifyErrorMessage 基于协议错误码与上游错误文本分类生图失败原因（billing / key / blocked）。
func ClassifyErrorMessage(code pluginapi.Code, message string, retryAfterMs int64) *ErrorInfo {
	detail := truncateRunes(strings.TrimSpace(message), maxErrorDetailRunes)
	if detail == "" && code == "" {
		return nil
	}
	if detail == "" {
		detail = string(code)
	}
	if retryAfterMs < 0 {
		retryAfterMs = 0
	}
	low := strings.ToLower(detail)

	if isPolicyBlockedError(low) {
		return &ErrorInfo{
			Hint:    ErrorHintBlocked,
			Summary: detail,
			Detail:  detail,
		}
	}
	if isBillingOrQuotaError(code, low) {
		return &ErrorInfo{
			Hint:         ErrorHintBilling,
			Summary:      detail,
			Detail:       detail,
			RetryAfterMs: retryAfterMs,
		}
	}
	if isAuthOrKeyError(code, low) {
		return &ErrorInfo{
			Hint:    ErrorHintKey,
			Summary: detail,
			Detail:  detail,
		}
	}
	return &ErrorInfo{
		Summary:      detail,
		Detail:       detail,
		RetryAfterMs: retryAfterMs,
	}
}

// ClassifyToolError 将上游生图错误（含 *pluginapi.Error 与普通错误）映射为结构化 ErrorInfo。
func ClassifyToolError(err error) *ErrorInfo {
	if err == nil {
		return nil
	}
	var perr *pluginapi.Error
	if errors.As(err, &perr) && perr != nil {
		msg := strings.TrimSpace(perr.Message)
		if msg == "" {
			msg = perr.Error()
		}
		return ClassifyErrorMessage(perr.Code, msg, int64(perr.RetryAfterMs))
	}
	return ClassifyErrorMessage("", err.Error(), 0)
}

func isPolicyBlockedError(low string) bool {
	for _, kw := range []string{
		"content_policy", "content policy", "safety", "moderation",
		"nsfw", "rejected", "blocked", "prohibited", "policy violation",
	} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func isBillingOrQuotaError(code pluginapi.Code, low string) bool {
	if code == pluginapi.CodeQuotaExceeded {
		return true
	}
	for _, kw := range []string{
		"insufficient_quota", "billing", "rate_limit", "rate limit",
		"quota exceeded", "quota_exceeded", "too many requests",
		"429", "402", "payment required", "out of credits",
	} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func isAuthOrKeyError(code pluginapi.Code, low string) bool {
	if code == pluginapi.CodePermissionDenied || code == pluginapi.CodeUntrusted {
		return true
	}
	for _, kw := range []string{
		"invalid_api_key", "invalid api key", "unauthorized",
		"authentication", "forbidden", "401", "403", "api key",
	} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

// StripAttachmentMarkers 从用户原话中去除【图片 1】等与附件对应的标记，保留普通中文方括号。
func StripAttachmentMarkers(text string, attachmentNames []string) string {
	s := strings.TrimSpace(text)
	if s == "" || len(attachmentNames) == 0 || !strings.Contains(s, "【") {
		return s
	}
	taken := make([]bool, len(attachmentNames))
	var out strings.Builder
	at := 0
	for at < len(s) {
		openRel := strings.Index(s[at:], "【")
		if openRel < 0 {
			break
		}
		open := at + openRel
		closeRel := strings.Index(s[open+len("【"):], "】")
		if closeRel < 0 {
			break
		}
		closeIdx := open + len("【") + closeRel
		name := s[open+len("【") : closeIdx]
		matched := -1
		for i, cand := range attachmentNames {
			if !taken[i] && cand != "" && cand == name {
				matched = i
				break
			}
		}
		if matched < 0 {
			out.WriteString(s[at : open+len("【")])
			at = open + len("【")
			continue
		}
		taken[matched] = true
		out.WriteString(s[at:open])
		at = closeIdx + len("】")
	}
	out.WriteString(s[at:])
	cleaned := strings.TrimSpace(out.String())
	for strings.Contains(cleaned, "  ") {
		cleaned = strings.ReplaceAll(cleaned, "  ", " ")
	}
	for strings.Contains(cleaned, "\n\n\n") {
		cleaned = strings.ReplaceAll(cleaned, "\n\n\n", "\n\n")
	}
	return strings.TrimSpace(cleaned)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	count := 0
	for idx := range s {
		if count == maxRunes {
			return s[:idx]
		}
		count++
	}
	return s
}
