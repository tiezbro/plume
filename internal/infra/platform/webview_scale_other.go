//go:build !darwin

// webview_scale_other.go 为非 macOS 平台提供 SetWebViewScale 降级实现（直接回落至标准 SetZoomFactor）。
package platform

// SetWebViewScale 在非 macOS 平台返回 false，交由浏览器句柄继续使用标准 SetZoomFactor。
func SetWebViewScale(_ uintptr, _ float64) bool {
	return false
}
