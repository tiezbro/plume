// policy.go 实现插件能力访问控制策略、net.fetch 域名与 process.stdio 白名单匹配，以及每插件滑动窗口限流器。
package capgate

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const (
	// DefaultQuotaMaxRequests 是每插件在默认滑动窗口内允许的最大能力请求数。
	DefaultQuotaMaxRequests = 60
	// DefaultQuotaWindow 是能力限流器的默认滑动窗口长度。
	DefaultQuotaWindow = time.Second
	// processStdioWriteQuotaMultiplier 是 process.stdio/write 独立流式写桶相对普通配额的倍率（默认 600 req/s）。
	processStdioWriteQuotaMultiplier = 10
)

// CheckAccess 校验插件身份是否具备目标能力的清单授权及运行态作用域约束。
func CheckAccess(caller CallerIdentity, cap pluginapi.Capability, action string, payload json.RawMessage) error {
	if !pluginapi.ValidCapability(cap) {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("unknown capability %q", cap))
	}

	grant, ok := findCapabilityGrant(caller.Capabilities, cap)
	if !ok {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("capability %q is not granted", cap))
	}

	switch cap {
	case pluginapi.CapNetFetch:
		return checkNetFetchAccess(grant, payload)
	case pluginapi.CapProcessStdio:
		return checkProcessStdioAccess(grant, action, payload)
	case pluginapi.CapSessionManage:
		if caller.Manage != pluginapi.StewardManageSessions || !caller.StewardActive {
			return pluginapi.NewError(pluginapi.CodePermissionDenied, "session.manage requires manage=sessions scope and active steward state")
		}
	case pluginapi.CapSessionObserveAll:
		if caller.Observe != pluginapi.StewardObserveAll {
			return pluginapi.NewError(pluginapi.CodePermissionDenied, "session.observe.all requires observe=all scope")
		}
	case pluginapi.CapEngineList:
		if a := strings.ToLower(strings.TrimSpace(action)); a != "" && a != "list" {
			return pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unsupported engine.list action %q", action))
		}
	case pluginapi.CapSessionsRead, pluginapi.CapSessionsWrite, pluginapi.CapSessionsSubsession, pluginapi.CapWorktree:
		return checkSessionScopedAccess(cap, grant.Scope, action)
	}
	return nil
}

// CapabilityScope 返回调用方对指定能力声明的规范化小写 scope（未声明返回空串）。
func CapabilityScope(caller CallerIdentity, cap pluginapi.Capability) string {
	grant, ok := findCapabilityGrant(caller.Capabilities, cap)
	if !ok {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(grant.Scope))
}

func checkSessionScopedAccess(cap pluginapi.Capability, rawScope, rawAction string) error {
	scope := strings.ToLower(strings.TrimSpace(rawScope))
	if scope == "" {
		return nil
	}
	action := strings.ToLower(strings.TrimSpace(rawAction))
	switch cap {
	case pluginapi.CapSessionsRead:
		if scope != "owned" {
			return pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("unsupported sessions.read scope %q", rawScope))
		}
		switch action {
		case "models", "projects", "get", "messages", "approval":
			return nil
		}
	case pluginapi.CapSessionsWrite:
		if scope != "owned-lifecycle" {
			return pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("unsupported sessions.write scope %q", rawScope))
		}
		switch action {
		case "stop", "archive":
			return nil
		}
	case pluginapi.CapSessionsSubsession:
		if scope != "owned-readonly" && scope != "owned-worktree" {
			return pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("unsupported sessions.subsession scope %q", rawScope))
		}
		switch action {
		case "launch", "start", "wait", "report", "list_tools":
			return nil
		}
	case pluginapi.CapWorktree:
		if scope != "owned" {
			return pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("unsupported workspace.worktree scope %q", rawScope))
		}
		switch action {
		case "status", "list", "remove":
			return nil
		}
	}
	return pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("%s action %q is not permitted by scope %q", cap, rawAction, scope))
}

func findCapabilityGrant(grants []pluginapi.CapabilityGrant, cap pluginapi.Capability) (pluginapi.CapabilityGrant, bool) {
	for _, g := range grants {
		if g.Name == cap {
			return g, true
		}
	}
	return pluginapi.CapabilityGrant{}, false
}

func checkNetFetchAccess(grant pluginapi.CapabilityGrant, payload json.RawMessage) error {
	if len(grant.Domains) == 0 {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "net.fetch requires non-empty domains allowlist")
	}
	if len(payload) == 0 {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "net.fetch payload is empty")
	}
	var req struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "net.fetch payload must be a JSON object with string url")
	}
	rawURL := req.URL
	if rawURL == "" || strings.TrimSpace(rawURL) != rawURL {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "net.fetch url is missing or contains surrounding whitespace")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "net.fetch url is invalid")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "net.fetch only permits http and https schemes")
	}
	if u.Opaque != "" || u.Host == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "net.fetch url is invalid")
	}
	host := u.Hostname()
	if host == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "net.fetch url has empty host")
	}
	if !MatchDomain(host, grant.Domains) {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("net.fetch host %q is not in allowed domains", host))
	}
	return nil
}

func checkProcessStdioAccess(grant pluginapi.CapabilityGrant, action string, payload json.RawMessage) error {
	if len(grant.Binaries) == 0 {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "process.stdio requires non-empty binaries allowlist")
	}
	switch action {
	case "resolve", "spawn":
		if len(payload) == 0 {
			return pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("process.stdio %s payload is empty", action))
		}
		var req struct {
			Binary string `json:"binary"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("process.stdio %s payload must be a JSON object with string binary", action))
		}
		if req.Binary == "" {
			return pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("process.stdio %s binary is missing", action))
		}
		if !pluginapi.IsValidAllowedBinaryName(req.Binary) {
			return pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("process.stdio binary %q is invalid or disallowed", req.Binary))
		}
		if !matchAllowedBinary(req.Binary, grant.Binaries) {
			return pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("process.stdio binary %q is not in allowed binaries", req.Binary))
		}
		return nil
	case "write", "close_stdin", "kill":
		if len(payload) == 0 {
			return pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("process.stdio %s payload is empty", action))
		}
		var req struct {
			ProcID string `json:"procId"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("process.stdio %s payload must be a JSON object with string procId", action))
		}
		if strings.TrimSpace(req.ProcID) == "" {
			return pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("process.stdio %s requires non-empty procId", action))
		}
		return nil
	default:
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unsupported process.stdio action %q", action))
	}
}

func matchAllowedBinary(binary string, allowed []string) bool {
	if !pluginapi.IsValidAllowedBinaryName(binary) || len(allowed) == 0 {
		return false
	}
	for _, raw := range allowed {
		// 白名单条目本身亦须通过合法文件名与禁 Shell 校验，防止绕过清单解析注入非法项。
		if !pluginapi.IsValidAllowedBinaryName(raw) {
			continue
		}
		if strings.EqualFold(binary, raw) {
			return true
		}
	}
	return false
}

// MatchDomain 判断目标主机名是否命中白名单中的精确域名或 *.suffix 通配模式（不区分大小写）。
func MatchDomain(host string, patterns []string) bool {
	h, ok := normalizeHost(host)
	if !ok || len(patterns) == 0 {
		return false
	}
	for _, raw := range patterns {
		pat := strings.ToLower(strings.TrimSpace(raw))
		if pat == "" {
			continue
		}
		if strings.HasPrefix(pat, "*.") {
			suffix, valid := normalizeWildcardSuffix(pat[2:])
			if !valid {
				continue
			}
			// *.example.com 仅匹配子域名（至少包含一级子域前缀 + "."），绝不放行裸根域 example.com。
			if len(h) > len(suffix)+1 && strings.HasSuffix(h, "."+suffix) {
				return true
			}
			continue
		}
		exact, valid := normalizeHost(pat)
		if !valid {
			continue
		}
		if h == exact {
			return true
		}
	}
	return false
}

func normalizeHost(s string) (string, bool) {
	h := strings.ToLower(strings.TrimSpace(s))
	if h == "" {
		return "", false
	}
	if strings.HasSuffix(h, ".") {
		h = h[:len(h)-1]
	}
	if len(h) == 0 || len(h) > 253 {
		return "", false
	}
	if strings.ContainsAny(h, "*:/ \t\r\n") {
		return "", false
	}
	labels := strings.Split(h, ".")
	for _, label := range labels {
		if !isValidHostLabel(label) {
			return "", false
		}
	}
	return h, true
}

func normalizeWildcardSuffix(s string) (string, bool) {
	if strings.HasSuffix(s, ".") || !strings.Contains(s, ".") {
		return "", false
	}
	return normalizeHost(s)
}

func isValidHostLabel(label string) bool {
	if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
		return false
	}
	for i := 0; i < len(label); i++ {
		c := label[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
			return false
		}
	}
	return true
}

// QuotaLimiter 实现按插件 ID 隔离的滑动窗口能力请求速率限制器。
type QuotaLimiter struct {
	maxRequests int
	window      time.Duration
	now         func() time.Time

	mu            sync.Mutex
	buckets       map[string][]time.Time
	streamBuckets map[string][]time.Time
}

// NewQuotaLimiter 按给定配置构造每插件滑动窗口限流器，非正配置回退为默认 60 req / 1s。
func NewQuotaLimiter(cfg QuotaConfig) *QuotaLimiter {
	maxReq := cfg.MaxRequests
	if maxReq <= 0 {
		maxReq = DefaultQuotaMaxRequests
	}
	win := cfg.Window
	if win <= 0 {
		win = DefaultQuotaWindow
	}
	return &QuotaLimiter{
		maxRequests:   maxReq,
		window:        win,
		now:           time.Now,
		buckets:       make(map[string][]time.Time),
		streamBuckets: make(map[string][]time.Time),
	}
}

// Allow 检查 pluginID 在当前滑动窗口内是否尚有配额；超限时返回带退避毫秒数的可重试 quota_exceeded 错误。
func (l *QuotaLimiter) Allow(pluginID string) error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.buckets == nil {
		l.buckets = make(map[string][]time.Time)
	}
	return l.allowLocked(l.buckets, pluginID, l.maxRequests)
}

// AllowCapability 按能力与动作选择限流桶：process.stdio/write 走独立高吞吐流式桶（默认 600 req/s，按配置等比缩放），其余能力沿用普通配额桶。
func (l *QuotaLimiter) AllowCapability(pluginID string, cap pluginapi.Capability, action string) error {
	if l == nil {
		return nil
	}
	if cap == pluginapi.CapProcessStdio && action == "write" {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.streamBuckets == nil {
			l.streamBuckets = make(map[string][]time.Time)
		}
		limit := l.maxRequests * processStdioWriteQuotaMultiplier
		if limit <= 0 || limit < l.maxRequests {
			limit = DefaultQuotaMaxRequests * processStdioWriteQuotaMultiplier
		}
		return l.allowLocked(l.streamBuckets, pluginID, limit)
	}
	return l.Allow(pluginID)
}

func (l *QuotaLimiter) allowLocked(buckets map[string][]time.Time, pluginID string, limit int) error {
	nowFn := l.now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()
	hits := buckets[pluginID]

	drop := 0
	for drop < len(hits) && now.Sub(hits[drop]) >= l.window {
		drop++
	}
	if drop > 0 {
		copy(hits, hits[drop:])
		hits = hits[:len(hits)-drop]
	}

	if len(hits) >= limit {
		buckets[pluginID] = hits
		rem := l.window - now.Sub(hits[0])
		if rem > l.window {
			rem = l.window
		}
		retryAfterMs := int((rem + time.Millisecond - 1) / time.Millisecond)
		if retryAfterMs < 1 {
			retryAfterMs = 1
		}
		return pluginapi.NewRetryableError(pluginapi.CodeQuotaExceeded, "capability rate limit exceeded", retryAfterMs)
	}

	hits = append(hits, now)
	buckets[pluginID] = hits
	return nil
}

// Reset 清除指定插件的限流滑动窗口计数状态（含普通桶与流式写桶）。
func (l *QuotaLimiter) Reset(pluginID string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	delete(l.buckets, pluginID)
	delete(l.streamBuckets, pluginID)
	l.mu.Unlock()
}
