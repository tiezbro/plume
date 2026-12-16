// proxy.go 封装 OTA 网络客户端的系统代理自动发现、30 秒结果缓存、绕过规则匹配及直连回落传输层构建。
package ota

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	systemProxyCacheTTL      = 30 * time.Second
	defaultDialTimeout       = 10 * time.Second
	defaultTLSHandshakeWait  = 10 * time.Second
	defaultRespHeaderTimeout = 20 * time.Second
	defaultIdleConnTimeout   = 60 * time.Second
	manifestRetryDelay       = 500 * time.Millisecond
)

// systemProxySettings 描述一次探测得到的操作系统全局代理配置快照。
type systemProxySettings struct {
	httpProxy  string
	httpsProxy string
	socksProxy string
	bypass     []string
}

var (
	sysProxyMu      sync.Mutex
	sysProxyCached  systemProxySettings
	sysProxyFetched time.Time
	sysProxyProbeFn = probeOSProxySettings
)

func loadSystemProxySettings() systemProxySettings {
	sysProxyMu.Lock()
	defer sysProxyMu.Unlock()
	if !sysProxyFetched.IsZero() && time.Since(sysProxyFetched) < systemProxyCacheTTL {
		return sysProxyCached
	}
	sysProxyCached = sysProxyProbeFn()
	sysProxyFetched = time.Now()
	return sysProxyCached
}

// resolveSystemProxy 按「环境变量优先 → 操作系统全局代理 → 直连」顺序解析单次 HTTP 请求的目标代理。
func resolveSystemProxy(req *http.Request) (*url.URL, error) {
	if req == nil || req.URL == nil {
		return nil, nil
	}
	if isLoopbackHost(req.URL.Hostname()) {
		return nil, nil
	}
	if envURL, err := http.ProxyFromEnvironment(req); err != nil || envURL != nil {
		return envURL, err
	}
	return pickSystemProxyURL(loadSystemProxySettings(), req.URL)
}

func pickSystemProxyURL(cfg systemProxySettings, target *url.URL) (*url.URL, error) {
	if target == nil || isLoopbackHost(target.Hostname()) {
		return nil, nil
	}
	if shouldBypassProxy(target.Hostname(), cfg.bypass) {
		return nil, nil
	}
	scheme := strings.ToLower(strings.TrimSpace(target.Scheme))
	var raw string
	switch scheme {
	case "https":
		raw = firstNonEmpty(cfg.httpsProxy, cfg.httpProxy, cfg.socksProxy)
	case "http":
		raw = firstNonEmpty(cfg.httpProxy, cfg.httpsProxy, cfg.socksProxy)
	default:
		raw = firstNonEmpty(cfg.httpsProxy, cfg.httpProxy, cfg.socksProxy)
	}
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, nil
	}
	return u, nil
}

func formatProxyEndpoint(defaultScheme, host, port string) string {
	h := strings.TrimSpace(host)
	p := strings.TrimSpace(port)
	if h == "" {
		return ""
	}
	if strings.Contains(h, "://") {
		if u, err := url.Parse(h); err == nil && u.Host != "" {
			return u.String()
		}
		return ""
	}
	if p != "" && p != "0" {
		if strings.Contains(h, ":") && !strings.HasPrefix(h, "[") {
			h = "[" + h + "]"
		}
		h = h + ":" + p
	}
	return defaultScheme + "://" + h
}

// parseWindowsProxyServer 解析 Windows 注册表 ProxyServer（支持统一 host:port 或分协议 http=...;https=...;socks=...）。
func parseWindowsProxyServer(raw, bypassRaw string) systemProxySettings {
	var cfg systemProxySettings
	for _, token := range strings.FieldsFunc(bypassRaw, func(r rune) bool { return r == ';' || r == ',' || r == '\n' }) {
		if trimmed := strings.TrimSpace(token); trimmed != "" {
			cfg.bypass = append(cfg.bypass, trimmed)
		}
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return cfg
	}
	if !strings.Contains(trimmed, "=") {
		ep := formatProxyEndpoint("http", trimmed, "")
		cfg.httpProxy = ep
		cfg.httpsProxy = ep
		return cfg
	}
	for _, part := range strings.Split(trimmed, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "http":
			cfg.httpProxy = formatProxyEndpoint("http", v, "")
		case "https":
			cfg.httpsProxy = formatProxyEndpoint("http", v, "")
		case "socks":
			cfg.socksProxy = formatProxyEndpoint("socks5", v, "")
		}
	}
	return cfg
}

// parseDarwinScutilProxy 解析 macOS `scutil --proxy` 标准文本输出。
func parseDarwinScutilProxy(out string) systemProxySettings {
	kv := map[string]string{}
	var bypass []string
	inExceptions := false
	for _, rawLine := range strings.Split(out, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "ExceptionsList") && strings.Contains(line, "{") {
			inExceptions = true
			continue
		}
		if inExceptions {
			if line == "}" {
				inExceptions = false
				continue
			}
			if _, val, ok := strings.Cut(line, ":"); ok {
				if entry := strings.TrimSpace(val); entry != "" {
					bypass = append(bypass, entry)
				}
			}
			continue
		}
		if k, v, ok := strings.Cut(line, ":"); ok {
			kv[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	cfg := systemProxySettings{bypass: bypass}
	if kv["HTTPEnable"] == "1" {
		cfg.httpProxy = formatProxyEndpoint("http", kv["HTTPProxy"], kv["HTTPPort"])
	}
	if kv["HTTPSEnable"] == "1" {
		cfg.httpsProxy = formatProxyEndpoint("http", kv["HTTPSProxy"], kv["HTTPSPort"])
	}
	if kv["SOCKSEnable"] == "1" {
		cfg.socksProxy = formatProxyEndpoint("socks5", kv["SOCKSProxy"], kv["SOCKSPort"])
	}
	return cfg
}

func shouldBypassProxy(host string, rules []string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return true
	}
	for _, raw := range rules {
		rule := strings.ToLower(strings.TrimSpace(raw))
		if rule == "" {
			continue
		}
		if rule == "<local>" {
			if !strings.Contains(h, ".") {
				return true
			}
			continue
		}
		if rule == "*" || rule == h {
			return true
		}
		if strings.HasPrefix(rule, "*.") {
			suffix := rule[1:]
			if strings.HasSuffix(h, suffix) || h == rule[2:] {
				return true
			}
		} else if strings.HasPrefix(rule, ".") && strings.HasSuffix(h, rule) {
			return true
		}
		if strings.Contains(rule, "/") {
			if _, cidr, err := net.ParseCIDR(rule); err == nil {
				if ip := net.ParseIP(h); ip != nil && cidr.Contains(ip) {
					return true
				}
			}
		}
	}
	return false
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func newDefaultOTATransport(useProxy bool) *http.Transport {
	dialer := &net.Dialer{
		Timeout:   defaultDialTimeout,
		KeepAlive: 30 * time.Second,
	}
	tr := &http.Transport{
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          8,
		IdleConnTimeout:       defaultIdleConnTimeout,
		TLSHandshakeTimeout:   defaultTLSHandshakeWait,
		ResponseHeaderTimeout: defaultRespHeaderTimeout,
		ExpectContinueTimeout: 2 * time.Second,
	}
	if useProxy {
		tr.Proxy = resolveSystemProxy
	}
	return tr
}

var (
	defaultOTAProxyTransport  = newDefaultOTATransport(true)
	defaultOTADirectTransport = newDefaultOTATransport(false)
)

func isTransientNetworkError(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if ctx != nil && ctx.Err() != nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "eof") ||
		strings.Contains(low, "connection reset") ||
		strings.Contains(low, "broken pipe") ||
		strings.Contains(low, "proxyconnect") ||
		strings.Contains(low, "connection refused") ||
		strings.Contains(low, "tls handshake timeout") ||
		strings.Contains(low, "temporary failure")
}

func isProxyFailureError(err error) bool {
	if err == nil {
		return false
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "proxyconnect") ||
		strings.Contains(low, "socks") ||
		strings.Contains(low, "bad gateway") ||
		strings.Contains(low, "connection refused")
}
