// failure_classify.go 细化模型调用错误分类（含 22 条上下文超长规则、证书/代理/x-should-retry 终局识别）与 5 分钟上限 Retry-After 解析。
package llm

import (
	"encoding/json"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"plume/internal/infra/locales"
)

// FailureKind 把请求错误分为网络中断、上游临时故障、上下文超长和不可重试的终局错误。
type FailureKind string

// FailureNetwork 等常量对上游模型调用失败进行可恢复性与处置策略分类。
const (
	FailureNetwork        FailureKind = "network"
	FailureUpstream       FailureKind = "upstream"
	FailureContextTooLong FailureKind = "context_too_long"
	FailureFatal          FailureKind = "fatal"

	// FailureCodeContextOverflow 为上下文窗口超长的规范错误码（供上层自动压缩恢复识别）。
	FailureCodeContextOverflow = "context-overflow"
)

// Failure 描述一次模型调用失败的分类结果。
type Failure struct {
	Kind       FailureKind
	Code       string
	Summary    string
	Detail     string
	RetryAfter time.Duration
	StatusCode int
}

// Retryable 返回该错误是否允许进入自动重试流程（仅网络中断与上游临时故障可重试）。
func (f Failure) Retryable() bool {
	return f.Kind == FailureNetwork || f.Kind == FailureUpstream
}

// IsContextTooLong 判断错误是否属于上下文窗口超长。
func (f Failure) IsContextTooLong() bool {
	return f.Kind == FailureContextTooLong || f.Code == FailureCodeContextOverflow
}

// Error 实现 error 接口，按当前语言环境返回包含可选详细原因的失败描述。
func (f Failure) Error() string {
	if f.Detail != "" && f.Detail != f.Summary {
		return locales.LlmFailureWithDetail(f.Summary, f.Detail)
	}
	return f.Summary
}

var (
	notOverflowPattern   = regexp.MustCompile(`(?i)rate[_\s-]?limit|too many requests|throttl`)
	rateWindowUnitSuffix = regexp.MustCompile(`(?i)per\s+(?:second|minute|hour|day)`)
)

var contextOverflowPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)context[_\s-]?length[_\s-]?exceeded`),
	regexp.MustCompile(`(?i)(?:model_)?context_(?:window_)?exceeded`),
	regexp.MustCompile(`(?i)maximum context length`),
	regexp.MustCompile(`(?i)exceeds the context window`),
	regexp.MustCompile(`(?i)prompt (?:is )?too long`),
	regexp.MustCompile("(?i)input length and `?max_tokens`? exceed context limit"),
	regexp.MustCompile(`(?i)request_too_large`),
	regexp.MustCompile(`(?i)input is too long for requested model`),
	regexp.MustCompile(`(?i)input token count.{0,40}exceeds the maximum`),
	regexp.MustCompile(`(?i)exceeded model token limit`),
	regexp.MustCompile(`(?i)range of input length should be`),
	regexp.MustCompile(`(?i)context window exceeds limit`),
	regexp.MustCompile(`(?i)total message token length.{0,60}exceed`),
	regexp.MustCompile(`(?i)maximum prompt length is \d+`),
	regexp.MustCompile(`(?i)reduce the length of the messages`),
	regexp.MustCompile(`(?i)too large for model with \d+ maximum context length`),
	regexp.MustCompile(`(?i)longer than the model'?s context length`),
	regexp.MustCompile(`(?i)exceeds (?:the )?maximum allowed input length`),
	regexp.MustCompile(`(?i)exceeds the available context size|greater than the context length`),
	regexp.MustCompile(`(?i)prompt token count of \d+ exceeds the limit`),
	regexp.MustCompile(`(?:输入|上下文|提示词|请求).{0,16}(?:太长|过长|超出|超过).{0,16}(?:长度|上限|限制|窗口|token)`),
	regexp.MustCompile(`(?i)too many tokens`),
}

// IsContextOverflowMessage 判断给定 HTTP 状态码与错误文本是否命中上下文窗口超长特征。
// 受 HTTP 429 与限流词负向保护，避免把 RPM/TPM 限流误判为上下文超长。
func IsContextOverflowMessage(statusCode int, detail string) bool {
	if statusCode == http.StatusTooManyRequests {
		return false
	}
	if statusCode == http.StatusRequestEntityTooLarge {
		return true
	}
	if strings.TrimSpace(detail) == "" || notOverflowPattern.MatchString(detail) {
		return false
	}
	for i, re := range contextOverflowPatterns {
		if re.MatchString(detail) {
			if i == len(contextOverflowPatterns)-1 && rateWindowUnitSuffix.MatchString(detail) {
				continue
			}
			return true
		}
	}
	return false
}

var (
	fatalTransportPattern = regexp.MustCompile(`(?i)x509:|certificate|unable_to_verify_leaf_signature|unsupported protocol|invalid url|missing protocol scheme|proxyconnect.*407|proxy authentication required|wrong version number`)
	bodyRetryInPattern    = regexp.MustCompile(`(?i)(?:try again|retry)\s+(?:in|after)\s+(\d+(?:\.\d+)?)\s*(milliseconds?|ms|seconds?|sec|minutes?|min|s|m)\b`)
	bodyRetryFieldPattern = regexp.MustCompile(`(?i)"(?:retry_after_ms|retry_after_seconds|retry_after|retryAfter|reset_seconds|retryDelay)"\s*:\s*"?(\d+(?:\.\d+)?)(ms|s|m)?"?`)
)

// ClassifyHTTPFailure 根据 HTTP 状态码、响应头与正文将上游错误归类为结构化 Failure。
func ClassifyHTTPFailure(statusCode int, statusText string, header http.Header, body string) Failure {
	detail, errCode := extractAPIErrorDetail(body)
	if detail == "" {
		detail = strings.TrimSpace(body)
	}
	detail = TruncateRuneString(detail, 600)
	checkText := detail
	if errCode != "" && !strings.Contains(strings.ToLower(detail), strings.ToLower(errCode)) {
		checkText = errCode + ": " + detail
	}

	if f, ok := classifyChatGPTPlanFailure(errCode, checkText, detail, statusCode); ok {
		if f.Retryable() && f.RetryAfter == 0 {
			f.RetryAfter = parseServerRetryDelay(header, body, time.Now())
		}
		return f
	}
	if IsContextOverflowMessage(statusCode, checkText) {
		return Failure{
			Kind:       FailureContextTooLong,
			Code:       FailureCodeContextOverflow,
			Summary:    locales.LlmBadRequest(statusCode),
			Detail:     detail,
			StatusCode: statusCode,
		}
	}
	// 上游显式返回 x-should-retry: false/0 时尊重契约，直接归终局错误不再重试。
	if header != nil {
		if should := strings.ToLower(strings.TrimSpace(header.Get("x-should-retry"))); should == "false" || should == "0" {
			return Failure{
				Kind:       FailureFatal,
				Code:       errCode,
				Summary:    locales.LlmStatusReturned(statusText),
				Detail:     detail,
				StatusCode: statusCode,
			}
		}
	}

	retryAfter := parseServerRetryDelay(header, body, time.Now())

	switch statusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusProxyAuthRequired:
		return Failure{Kind: FailureFatal, Code: errCode, Summary: locales.LlmAuthFailed(statusCode), Detail: detail, StatusCode: statusCode}
	case http.StatusPaymentRequired:
		return Failure{Kind: FailureFatal, Code: errCode, Summary: locales.LlmQuotaExceeded(), Detail: detail, StatusCode: statusCode}
	case http.StatusNotFound:
		return Failure{Kind: FailureFatal, Code: errCode, Summary: locales.LlmNotFound(), Detail: detail, StatusCode: statusCode}
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		lower := strings.ToLower(checkText)
		if strings.Contains(lower, "overloaded") || strings.Contains(lower, "rate_limit") || strings.Contains(lower, "too many requests") {
			return Failure{Kind: FailureUpstream, Code: errCode, Summary: locales.LlmUpstreamBusy(statusCode), Detail: detail, RetryAfter: retryAfter, StatusCode: statusCode}
		}
		return Failure{Kind: FailureFatal, Code: errCode, Summary: locales.LlmBadRequest(statusCode), Detail: detail, StatusCode: statusCode}
	case http.StatusTooManyRequests:
		return Failure{Kind: FailureUpstream, Code: errCode, Summary: locales.LlmRateLimited(), Detail: detail, RetryAfter: retryAfter, StatusCode: statusCode}
	case http.StatusRequestTimeout, 499, http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout, 529:
		return Failure{Kind: FailureUpstream, Code: errCode, Summary: locales.LlmUnavailable(statusCode), Detail: detail, RetryAfter: retryAfter, StatusCode: statusCode}
	default:
		if statusCode >= 500 {
			return Failure{Kind: FailureUpstream, Code: errCode, Summary: locales.LlmStatusReturned(statusText), Detail: detail, RetryAfter: retryAfter, StatusCode: statusCode}
		}
		return Failure{Kind: FailureFatal, Code: errCode, Summary: locales.LlmStatusReturned(statusText), Detail: detail, StatusCode: statusCode}
	}
}

// ClassifyStreamEventError 将 SSE 错误事件归类为结构化 Failure。
func ClassifyStreamEventError(errType, message string) Failure {
	detail := strings.TrimSpace(message)
	if detail == "" {
		detail = strings.TrimSpace(errType)
	}
	checkText := detail
	if errType != "" && !strings.Contains(strings.ToLower(detail), strings.ToLower(errType)) {
		checkText = errType + ": " + detail
	}
	if f, ok := classifyChatGPTPlanFailure(errType, checkText, detail, 0); ok {
		return f
	}
	if IsContextOverflowMessage(0, checkText) || strings.EqualFold(errType, "context_length_exceeded") || strings.EqualFold(errType, "request_too_large") {
		return Failure{
			Kind:    FailureContextTooLong,
			Code:    FailureCodeContextOverflow,
			Summary: locales.LlmServiceError(),
			Detail:  detail,
		}
	}
	switch strings.ToLower(strings.TrimSpace(errType)) {
	case "authentication_error", "permission_error", "invalid_request_error", "not_found_error",
		"content_filter", "content_policy_violation", "invalid_api_key", "insufficient_quota",
		"model_not_found", "invalid_prompt", "billing_hard_limit_reached", "account_deactivated":
		return Failure{Kind: FailureFatal, Code: errType, Summary: locales.LlmServiceError(), Detail: detail}
	case "rate_limit_error", "overloaded_error", "api_error", "":
		return Failure{Kind: FailureUpstream, Code: errType, Summary: locales.LlmStreamInterrupted(), Detail: detail}
	default:
		return Failure{Kind: FailureUpstream, Code: errType, Summary: locales.LlmServiceError(), Detail: detail}
	}
}

// ClassifyTransportError 将网络连接、TLS、代理与超时错误归类为结构化 Failure。
func ClassifyTransportError(err error) Failure {
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	detail := TruncateRuneString(msg, 600)
	if fatalTransportPattern.MatchString(msg) {
		return Failure{
			Kind:    FailureFatal,
			Summary: locales.LlmConnectFailed(),
			Detail:  detail,
		}
	}
	return Failure{
		Kind:    FailureNetwork,
		Summary: locales.LlmConnectFailed(),
		Detail:  detail,
	}
}

func extractAPIErrorDetail(body string) (message string, code string) {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" || !strings.HasPrefix(trimmed, "{") {
		return trimmed, ""
	}
	var payload struct {
		Message string `json:"message"`
		Code    string `json:"code"`
		Error   struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(trimmed), &payload); err != nil {
		return trimmed, ""
	}
	code = payload.Error.Code
	if code == "" {
		code = payload.Error.Type
	}
	if code == "" {
		code = payload.Code
	}
	// 当 error.code 与 error.type 同时存在且不同，保留二者信息供专有错误码匹配（避免其中一个遮蔽另一个）。
	if payload.Error.Code != "" && payload.Error.Type != "" && !strings.EqualFold(payload.Error.Code, payload.Error.Type) {
		if !strings.Contains(strings.ToLower(payload.Error.Message), strings.ToLower(payload.Error.Type)) {
			if payload.Error.Message != "" {
				return payload.Error.Type + ": " + payload.Error.Message, code
			}
			return payload.Error.Type, code
		}
	}
	if payload.Error.Message != "" {
		return payload.Error.Message, code
	}
	if payload.Message != "" {
		return payload.Message, code
	}
	return trimmed, code
}

// parseServerRetryWait 优先识别 x-should-retry 与 retry-after-ms，其次解析标准 Retry-After 与限流重置头。
func parseServerRetryWait(header http.Header, now time.Time) time.Duration {
	return parseServerRetryDelay(header, "", now)
}

// parseServerRetryDelay 按优先级从响应头与正文提取服务端建议等待时间，受 x-should-retry 保护并封顶 5 分钟。
func parseServerRetryDelay(header http.Header, body string, now time.Time) time.Duration {
	if header != nil {
		if should := strings.ToLower(strings.TrimSpace(header.Get("x-should-retry"))); should == "false" || should == "0" {
			return 0
		}
		if rawMs := strings.TrimSpace(header.Get("retry-after-ms")); rawMs != "" {
			if ms, err := strconv.ParseFloat(rawMs, 64); err == nil && ms > 0 {
				return safeScaledDuration(ms, time.Millisecond)
			}
		}
		if d := parseRetryAfter(header.Get("Retry-After"), now); d > 0 {
			return clampServerWait(d)
		}
		if d := parseRateLimitResetHeader(header, now); d > 0 {
			return clampServerWait(d)
		}
	}
	if d := parseBodyRetryDelay(body); d > 0 {
		return clampServerWait(d)
	}
	return 0
}

func parseRateLimitResetHeader(header http.Header, now time.Time) time.Duration {
	for _, pair := range [][2]string{
		{"x-ratelimit-remaining-requests", "x-ratelimit-reset-requests"},
		{"x-ratelimit-remaining-tokens", "x-ratelimit-reset-tokens"},
		{"x-ratelimit-remaining", "x-ratelimit-reset"},
	} {
		if strings.TrimSpace(header.Get(pair[0])) != "0" {
			continue
		}
		raw := strings.TrimSpace(header.Get(pair[1]))
		if raw == "" {
			continue
		}
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			return d
		}
		if v, err := strconv.ParseFloat(raw, 64); err == nil && v > 0 && !math.IsInf(v, 0) && !math.IsNaN(v) {
			switch {
			case v > 1e12:
				// Unix 毫秒时间戳。
				if d := time.UnixMilli(int64(v)).Sub(now); d > 0 {
					return d
				}
			case v > 1e9:
				// Unix 秒级时间戳。
				if d := time.Unix(int64(v), 0).Sub(now); d > 0 {
					return d
				}
			default:
				return safeScaledDuration(v, time.Second)
			}
		}
	}
	return 0
}

func parseBodyRetryDelay(body string) time.Duration {
	if strings.TrimSpace(body) == "" {
		return 0
	}
	if m := bodyRetryFieldPattern.FindStringSubmatch(body); m != nil {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil && v > 0 {
			unit := strings.ToLower(m[2])
			fieldLower := strings.ToLower(m[0])
			switch {
			case unit == "ms" || strings.Contains(fieldLower, "_ms"):
				return safeScaledDuration(v, time.Millisecond)
			case unit == "m":
				return safeScaledDuration(v, time.Minute)
			default:
				return safeScaledDuration(v, time.Second)
			}
		}
	}
	if m := bodyRetryInPattern.FindStringSubmatch(body); m != nil {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil && v > 0 {
			switch strings.ToLower(m[2]) {
			case "ms", "millisecond", "milliseconds":
				return safeScaledDuration(v, time.Millisecond)
			case "m", "min", "minute", "minutes":
				return safeScaledDuration(v, time.Minute)
			default:
				return safeScaledDuration(v, time.Second)
			}
		}
	}
	return 0
}
