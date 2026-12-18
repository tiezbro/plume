// Package netguard 提供全仓统一的 L0 抗 SSRF 与 DNS Rebinding HTTP 客户端及 URL/IP 校验器。
// 仅依赖 Go 标准库，零业务与 GUI 依赖，默认禁用环境代理并强制 TLS 1.2+。
//
// netguard.go 定义 Options、NewClient、ValidateURL、ValidateIP、IsBlockedSSRFPrefix、
// SameOriginStrict 与安全拨号/重定向策略。
package netguard

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

const (
	defaultMaxRedirects          = 5
	defaultDialTimeout           = 15 * time.Second
	defaultKeepAlive             = 30 * time.Second
	defaultTLSHandshakeTimeout   = 15 * time.Second
	defaultResponseHeaderTimeout = 30 * time.Second
	defaultIdleConnTimeout       = 30 * time.Second
)

// blockedSSRFPrefixes 覆盖标准库 IsPrivate/IsLoopback/IsLinkLocal*/IsMulticast/IsUnspecified
// 之外的全部 SSRF 高危保留/过渡网段：当前网络 0.0.0.0/8、CGNAT/云元数据/Tailscale 100.64.0.0/10、
// IETF/文档/基准（含 Fake-IP 198.18.0.0/15）/未来保留 240.0.0.0/4、NAT64 64:ff9b::/96 与 64:ff9b:1::/48、
// 丢弃/文档/ORCHID/6to4/IPv4 兼容段 ::/96 以及废弃 IPv6 站点本地段 fec0::/10。
var blockedSSRFPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	FakeIPPrefix,
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2001:10::/28"),
	netip.MustParsePrefix("2001:20::/28"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("fec0::/10"),
}

// Options 配置统一抗 SSRF / DNS Rebinding HTTP 客户端的超时、重定向、协议、回环、TUN Fake-IP 与主机白名单策略。
type Options struct {
	Timeout       time.Duration
	MaxRedirects  int
	AllowHTTP     bool
	AllowLoopback bool
	// AllowTunnelFakeIP 仅在检测到本机活跃 TUN Fake-IP 网卡（198.18.0.0/15）时，
	// 放行合法公网 FQDN 域名经系统 DNS 解析出的 198.18.0.0/15 地址拨号；
	// 绝不放行 URL 字面 IP、内网/元数据域名、带 Zone 地址或任何真实私网/回环/云元数据网段。
	AllowTunnelFakeIP bool
	HostValidator     func(host string) error
}

// NewClient 构造禁用环境代理、强制 TLS 1.2+、解析后逐 IP 复检直连（抗 DNS Rebinding）
// 并在重定向每跳执行 URL/主机复检与跨源凭据剥离的安全 HTTP 客户端。
func NewClient(opts Options) *http.Client {
	maxRedirects := opts.MaxRedirects
	if maxRedirects <= 0 {
		maxRedirects = defaultMaxRedirects
	}
	dialTimeout := defaultDialTimeout
	if opts.Timeout > 0 && opts.Timeout < dialTimeout {
		dialTimeout = opts.Timeout
	}
	respHeaderTimeout := defaultResponseHeaderTimeout
	if opts.Timeout > respHeaderTimeout {
		respHeaderTimeout = opts.Timeout
	}
	dialer := &net.Dialer{
		Timeout:   dialTimeout,
		KeepAlive: defaultKeepAlive,
	}
	tr := &http.Transport{
		Proxy:                 nil, // 显式禁用环境代理，避免 HTTP_PROXY/HTTPS_PROXY 绕过抗 SSRF 拨号器
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   defaultTLSHandshakeTimeout,
		ResponseHeaderTimeout: respHeaderTimeout,
		IdleConnTimeout:       defaultIdleConnTimeout,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return safeDialContext(ctx, dialer, network, addr, opts)
		},
	}
	return &http.Client{
		Transport: tr,
		Timeout:   opts.Timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return fmt.Errorf("netguard: too many redirects (max %d)", maxRedirects)
			}
			if _, err := ValidateURL(req.URL.String(), opts.AllowHTTP, opts.AllowLoopback); err != nil {
				return err
			}
			if opts.HostValidator != nil {
				if err := opts.HostValidator(req.URL.Hostname()); err != nil {
					return err
				}
			}
			if len(via) > 0 && (!sameOrigin(via[0].URL, req.URL) || !sameOrigin(via[len(via)-1].URL, req.URL)) {
				req.Header.Del("Authorization")
				req.Header.Del("Proxy-Authorization")
				req.Header.Del("X-Api-Key")
				req.Header.Del("Cookie")
			}
			return nil
		},
	}
}

// RejectCrossOriginRedirect 拦截跨协议、跨主机或跨端口的 HTTP 重定向，防止凭据请求头与 307/308 正文泄露至第三方源。
func RejectCrossOriginRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("netguard: stopped after 10 redirects")
	}
	if len(via) == 0 || !SameOriginStrict(via[0].URL, req.URL) {
		return http.ErrUseLastResponse
	}
	return nil
}

// ValidateURL 校验远端请求 URL 的控制字符、userinfo、协议白名单以及目标主机/IP 的 SSRF 安全边界。
func ValidateURL(raw string, allowHTTP, allowLoopback bool) (*url.URL, error) {
	if hasControlChar(raw) {
		return nil, errors.New("netguard: URL contains control characters")
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("netguard: URL is empty")
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" || u.Hostname() == "" {
		return nil, fmt.Errorf("netguard: invalid URL %q", raw)
	}
	if u.User != nil {
		return nil, errors.New("netguard: URL must not contain userinfo")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
	case "http":
		if !allowHTTP {
			return nil, fmt.Errorf("netguard: disallowed URL scheme %q (https required)", u.Scheme)
		}
	default:
		return nil, fmt.Errorf("netguard: disallowed URL scheme %q", u.Scheme)
	}
	if err := validateHost(u.Hostname(), allowLoopback); err != nil {
		return nil, err
	}
	return u, nil
}

// IsBlockedSSRFPrefix 判断解包 IPv4-mapped IPv6 并剥离 Zone 后的有效地址是否命中 SSRF 高危保留/过渡网段。
//
// 契约边界：
//   - 仅判断标准库 IsPrivate/IsLoopback/IsLinkLocal*/IsMulticast/IsUnspecified 之外的高危 CIDR 禁段
//     （含 198.18.0.0/15，不执行本机 TUN Fake-IP 豁免；需对公网域名经 DNS 解析出的 Fake-IP 放行时，
//     由调用方在解析阶段结合 IsAllowedTUNFakeIP 判定，或直接使用 NewClient）；
//   - 无效地址（!addr.IsValid()）返回 false，调用方应先校验 addr.IsValid() 与 Zone；
//   - 注意 ::/96 数值上覆盖 ::/128 与 ::1/128，若调用方需要支持 allowLoopback（如 ValidateIP），
//     必须先单独判定 addr.Unmap().IsLoopback()，再调用本函数。
func IsBlockedSSRFPrefix(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	u := addr.Unmap().WithZone("")
	for _, pfx := range blockedSSRFPrefixes {
		if pfx.Contains(u) {
			return true
		}
	}
	return false
}

// ValidateIP 校验 IP 地址属于可公开路由单播地址；自动解包 IPv4-mapped IPv6，
// 拒绝任何携带非空 Zone 的地址，仅在 allowLoopback 为 true 时放行 127.0.0.0/8 与 ::1/128。
func ValidateIP(ip netip.Addr, allowLoopback bool) error {
	if !ip.IsValid() {
		return errors.New("netguard: invalid IP address")
	}
	if ip.Zone() != "" {
		return fmt.Errorf("netguard: blocked SSRF IP with zone %q", ip.String())
	}
	u := ip.Unmap()
	if u.IsLoopback() {
		if allowLoopback {
			return nil
		}
		return fmt.Errorf("netguard: blocked SSRF loopback IP %s", u)
	}
	if u.IsPrivate() || u.IsLinkLocalUnicast() || u.IsLinkLocalMulticast() ||
		u.IsInterfaceLocalMulticast() || u.IsMulticast() || u.IsUnspecified() || !u.IsGlobalUnicast() {
		return fmt.Errorf("netguard: blocked SSRF non-public IP %s", u)
	}
	if IsBlockedSSRFPrefix(u) {
		return fmt.Errorf("netguard: blocked SSRF reserved IP %s", u)
	}
	return nil
}

func validateDialIP(host string, ip netip.Addr, opts Options, fromHostname bool) error {
	err := ValidateIP(ip, opts.AllowLoopback)
	if err == nil {
		return nil
	}
	if fromHostname && opts.AllowTunnelFakeIP && ip.IsValid() && ip.Zone() == "" && IsAllowedTUNFakeIP(host, ip) {
		return nil
	}
	return err
}

func safeDialContext(ctx context.Context, dialer *net.Dialer, network, addr string, opts Options) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("netguard: invalid dial address %q: %w", addr, err)
	}
	if err := validateHost(host, opts.AllowLoopback); err != nil {
		return nil, err
	}
	if opts.HostValidator != nil {
		if err := opts.HostValidator(host); err != nil {
			return nil, err
		}
	}
	norm := normalizeHost(host)
	if ip, err := netip.ParseAddr(norm); err == nil {
		if err := validateDialIP(norm, ip, opts, false); err != nil {
			return nil, err
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", norm)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("netguard: host %q resolved no IP", host)
	}
	allowed := make([]netip.Addr, 0, len(ips))
	for _, ip := range ips {
		if err := validateDialIP(norm, ip, opts, true); err != nil {
			return nil, fmt.Errorf("netguard: host %q resolved to disallowed IP: %w", host, err)
		}
		allowed = append(allowed, ip.Unmap())
	}
	var lastErr error
	for _, ip := range allowed {
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	return nil, lastErr
}

func validateHost(host string, allowLoopback bool) error {
	if hasControlChar(host) {
		return fmt.Errorf("netguard: host %q contains control characters", host)
	}
	h := normalizeHost(host)
	if h == "" {
		return errors.New("netguard: empty host")
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		if allowLoopback {
			return nil
		}
		return fmt.Errorf("netguard: blocked SSRF host %q", host)
	}
	if h == "local" || strings.HasSuffix(h, ".local") || h == "internal" || strings.HasSuffix(h, ".internal") {
		return fmt.Errorf("netguard: blocked SSRF host %q", host)
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		return ValidateIP(addr, allowLoopback)
	}
	if strings.ContainsRune(h, '%') {
		return fmt.Errorf("netguard: blocked SSRF host %q", host)
	}
	return nil
}

func normalizeHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	return strings.TrimRight(h, ".")
}

func hasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// SameOriginStrict 按严格同源规则（scheme、大小写不敏感主机名与规范化默认端口）判断两个 URL 是否同源。
//
// 契约边界：
//   - 任一参数为 nil、去除空白后 scheme 为空、或剥离至多一个 FQDN 尾点后主机名为空均返回 false；
//   - 仅剥离单个 FQDN 尾点（example.com. 与 example.com 同源），多尾点（example.com..）与单点（.）不视为同源；
//   - 默认端口按 http→80、https→443 规范化，其余协议仅比较显式端口；
//   - 适用于 OAuth 凭据注入、MCP HTTP/SSE 重定向与端点校验等严格凭据隔离路径。
func SameOriginStrict(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	sa := strings.ToLower(strings.TrimSpace(a.Scheme))
	sb := strings.ToLower(strings.TrimSpace(b.Scheme))
	if sa == "" || sa != sb {
		return false
	}
	ha := strings.ToLower(strings.TrimSuffix(a.Hostname(), "."))
	hb := strings.ToLower(strings.TrimSuffix(b.Hostname(), "."))
	if ha == "" || ha != hb {
		return false
	}
	return effectivePort(sa, a.Port()) == effectivePort(sb, b.Port())
}

// sameOrigin 仅供 NewClient.CheckRedirect 判定是否剥离跨源重定向敏感请求头（Authorization/Proxy-Authorization/Cookie）。
//
// 刻意保留与 SameOriginStrict 的宽松语义差异（不可直接复用于凭据授权或跨源阻断路径）：
//   - 调用前每跳目标 URL 均已由 ValidateURL 校验为非空 http/https 与合法主机名；
//   - 直接调用本函数时，不对 Scheme 做 TrimSpace，对双空 scheme（//host）、双空 host（https:///）返回 true，
//     且经 normalizeHost 使用 strings.TrimRight(h, ".") 吸收多尾点（example.com.. 与 example.com 等价）；
//   - 凡需严格拒绝空 scheme/空 host/多尾点的凭据隔离路径，应改用 SameOriginStrict。
func sameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	schemeA, schemeB := strings.ToLower(a.Scheme), strings.ToLower(b.Scheme)
	return schemeA == schemeB &&
		normalizeHost(a.Hostname()) == normalizeHost(b.Hostname()) &&
		effectivePort(schemeA, a.Port()) == effectivePort(schemeB, b.Port())
}

func effectivePort(scheme, port string) string {
	if port != "" {
		return port
	}
	switch scheme {
	case "https":
		return "443"
	case "http":
		return "80"
	default:
		return ""
	}
}
