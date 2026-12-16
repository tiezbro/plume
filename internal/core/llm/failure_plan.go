// failure_plan.go 识别 ChatGPT 订阅通道（chatgpt-plan）的终局错误码及 v2 兼容别名，确保优先于 429 限流直接判终局。
package llm

import (
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"plume/internal/infra/locales"
)

const (
	// FailureCodeProviderUsageLimit 表示 ChatGPT 订阅额度已用尽，需停止重试并自动暂停该供应商。
	FailureCodeProviderUsageLimit = "provider-usage-limit"
	// FailureCodeProviderNotEligible 表示当前账号不符合订阅共享资格，需停止重试并自动暂停该供应商。
	FailureCodeProviderNotEligible = "provider-not-eligible"
)

type chatGPTPlanFatalRule struct {
	rawCode  string
	normCode string
	useQuota bool
	useAuth  bool
}

var chatGPTPlanFatalRules = []chatGPTPlanFatalRule{
	{rawCode: "subscription_sharing_usage_limit_exceeded", normCode: FailureCodeProviderUsageLimit, useQuota: true},
	{rawCode: "subscription_sharing_user_not_eligible", normCode: FailureCodeProviderNotEligible, useAuth: true},
	{rawCode: "subscription_sharing_v2_user_not_eligible", normCode: FailureCodeProviderNotEligible, useAuth: true},
	{rawCode: "subscription_sharing_unsupported_capability", normCode: "subscription_sharing_unsupported_capability"},
	{rawCode: "subscription_sharing_route_not_supported", normCode: "subscription_sharing_route_not_supported"},
	{rawCode: "subscription_sharing_v2_route_not_supported", normCode: "subscription_sharing_route_not_supported"},
	{rawCode: "subscription_sharing_invalid_user", normCode: "subscription_sharing_invalid_user", useAuth: true},
	{rawCode: "subscription_sharing_v2_invalid_user", normCode: "subscription_sharing_invalid_user", useAuth: true},
	{rawCode: "subscription_sharing_v2_client_not_enabled", normCode: "subscription_sharing_v2_client_not_enabled", useAuth: true},
	{rawCode: "chatpass_v2_scope_not_authorized", normCode: "chatpass_v2_scope_not_authorized", useAuth: true},
	{rawCode: "chatpass_v2_invalid_authorization_context", normCode: "chatpass_v2_invalid_authorization_context", useAuth: true},
}

var chatGPTPlanRetryableCodes = []string{
	"subscription_sharing_usage_unavailable",
	"subscription_sharing_user_unavailable",
	"subscription_sharing_v2_user_unavailable",
}

// classifyChatGPTPlanFailure 优先匹配订阅通道终局错误码与可重试临时不可用码（含官方 v2 兼容别名）。
// usage_unavailable / user_unavailable 无论携带何种 HTTP 状态码均显式归为可重试 FailureUpstream。
func classifyChatGPTPlanFailure(errCode, checkText, detail string, statusCode int) (Failure, bool) {
	codeLower := strings.ToLower(strings.TrimSpace(errCode))
	textLower := strings.ToLower(checkText)
	for _, retryable := range chatGPTPlanRetryableCodes {
		if codeLower == retryable || strings.Contains(textLower, retryable) {
			summary := locales.LlmStreamInterrupted()
			if statusCode > 0 {
				summary = locales.LlmUnavailable(statusCode)
			}
			return Failure{
				Kind:       FailureUpstream,
				Code:       retryable,
				Summary:    summary,
				Detail:     detail,
				StatusCode: statusCode,
			}, true
		}
	}
	for _, rule := range chatGPTPlanFatalRules {
		if codeLower == rule.rawCode || strings.Contains(textLower, rule.rawCode) {
			summary := locales.LlmServiceError()
			switch {
			case rule.useQuota:
				summary = locales.LlmQuotaExceeded()
			case rule.useAuth && statusCode > 0:
				summary = locales.LlmAuthFailed(statusCode)
			}
			return Failure{
				Kind:       FailureFatal,
				Code:       rule.normCode,
				Summary:    summary,
				Detail:     detail,
				StatusCode: statusCode,
			}, true
		}
	}
	return Failure{}, false
}

// safeScaledDuration 在浮点转 time.Duration 前先做上限截断，彻底避免超大值 int64 溢出变负。
func safeScaledDuration(v float64, unit time.Duration) time.Duration {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0
	}
	maxUnits := float64(MaxServerRetryWait) / float64(unit)
	if v >= maxUnits {
		return MaxServerRetryWait
	}
	return clampServerWait(time.Duration(v * float64(unit)))
}

func clampServerWait(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	if d > MaxServerRetryWait {
		return MaxServerRetryWait
	}
	return d
}

func parseRetryAfter(raw string, now time.Time) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if sec, err := strconv.ParseFloat(raw, 64); err == nil && sec > 0 {
		return safeScaledDuration(sec, time.Second)
	}
	if ts, err := http.ParseTime(raw); err == nil {
		if d := ts.Sub(now); d > 0 {
			return clampServerWait(d)
		}
	}
	return 0
}
