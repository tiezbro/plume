// proxy.go 封装 OTA 网络客户端的系统代理发现（复用 mygo/netproxy）及代理/直连回落传输层构建。
package ota

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo/netproxy"
)

const (
	defaultDialTimeout       = 10 * time.Second
	defaultTLSHandshakeWait  = 10 * time.Second
	defaultRespHeaderTimeout = 20 * time.Second
	defaultIdleConnTimeout   = 60 * time.Second
	manifestRetryDelay       = 500 * time.Millisecond
)

// resolveSystemProxy 委托 mygo/netproxy 按「回环直连 → 环境变量优先 → 操作系统全局代理与 PAC」顺序解析代理。
func resolveSystemProxy(req *http.Request) (*url.URL, error) {
	if req == nil || req.URL == nil {
		return nil, nil
	}
	return netproxy.Proxy(req)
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
