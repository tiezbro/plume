// error_format.go 将底层 OTA 网络、代理、验签与安装系统错误转译为面向用户的清晰本地化提示，并记录原始详情至宿主日志。
package updater

import (
	"context"
	"errors"
	"log"
	"net"
	"os"
	"strings"

	"plume/internal/infra/locales"
	"plume/internal/infra/platform/ota"
)

// FormatFriendlyUpdateError 将底层更新异常归一化为清晰本地化人话（同时把原始细节写入宿主运行日志），
// 避免在设置页、顶栏轻浮层或 Toast 中裸露 Go/HTTP 英文底层报错或长 URL。
func FormatFriendlyUpdateError(m locales.Messages, err error) string {
	if err == nil {
		return ""
	}
	log.Printf("plume: updater error: %v", err)

	if errors.Is(err, ota.ErrInvalidSignature) || errors.Is(err, ota.ErrDigestMismatch) || errors.Is(err, ota.ErrInsecurePublicKey) {
		return m.UpdaterErrVerify()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return m.UpdaterErrTimeout()
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return m.UpdaterErrTimeout()
	}
	if errors.Is(err, os.ErrPermission) {
		return m.UpdaterErrPermission()
	}

	low := strings.ToLower(err.Error())
	switch {
	case strings.Contains(low, "translocation") || strings.Contains(low, "read-only") || strings.Contains(low, "readonly") || strings.Contains(low, "/volumes/"):
		return m.UpdaterErrTranslocation()
	case strings.Contains(low, "permission denied") || strings.Contains(low, "access is denied") || strings.Contains(low, "operation not permitted"):
		return m.UpdaterErrPermission()
	case strings.Contains(low, "signature") || strings.Contains(low, "sha256") || strings.Contains(low, "digest mismatch") || strings.Contains(low, "codesign"):
		return m.UpdaterErrVerify()
	case strings.Contains(low, "deadline exceeded") || strings.Contains(low, "timeout") || strings.Contains(low, "timed out"):
		return m.UpdaterErrTimeout()
	case strings.Contains(low, "http 404") || strings.Contains(low, "404 not found"):
		return m.UpdaterErrNotFound()
	case strings.Contains(low, "http 500") || strings.Contains(low, "http 502") || strings.Contains(low, "http 503") ||
		strings.Contains(low, "http 504") || strings.Contains(low, "bad gateway") || strings.Contains(low, "service unavailable"):
		return m.UpdaterErrServer()
	case strings.Contains(low, "no such host") || strings.Contains(low, "connection refused") || strings.Contains(low, "connection reset") ||
		strings.Contains(low, "network is unreachable") || strings.Contains(low, "proxyconnect") || strings.Contains(low, "socks") ||
		strings.Contains(low, "eof") || strings.Contains(low, "dial tcp") || strings.Contains(low, "tls:"):
		return m.UpdaterErrNetwork()
	default:
		return m.UpdaterErrGeneric()
	}
}
