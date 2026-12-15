//go:build darwin

// webview_scale_darwin.go 基于 purego/objc 为 macOS WKWebView 提供原生视图等比缩放（_setViewScale:），
// 避免低倍率 pageZoom 触发 WebKit 9pt 最小逻辑字号反噬导致窄面板文字撑爆重叠。
package platform

import (
	"sync"

	"github.com/ebitengine/purego/objc"
)

var (
	wvScaleOnce     sync.Once
	selRespondsTo   objc.SEL
	selSetViewScale objc.SEL
	selSetLayout    objc.SEL
)

const (
	wkLayoutModeViewSize         uintptr = 0
	wkLayoutModeDynamicFromScale uintptr = 2
)

func initWebViewScaleSelectors() {
	wvScaleOnce.Do(func() {
		selRespondsTo = objc.RegisterName("respondsToSelector:")
		selSetViewScale = objc.RegisterName("_setViewScale:")
		selSetLayout = objc.RegisterName("_setLayoutMode:")
	})
}

// SetWebViewScale 在 macOS 主线程对原生 WKWebView 句柄设置视图级等比缩放倍率（scale > 0）。
// 同步配合 WKLayoutModeDynamicSizeComputedFromViewScale（2）使布局视口自动按 viewWidth/scale 展开铺满面板，
// scale 回到 1.0 时恢复 WKLayoutModeViewSize（0）；返回 true 表示原生视图缩放已接管（调用方保持 pageZoom=1.0）。
func SetWebViewScale(nativeHandle uintptr, scale float64) bool {
	if nativeHandle == 0 || scale <= 0 {
		return false
	}
	initWebViewScaleSelectors()
	h := objc.ID(nativeHandle)
	if h.Send(selRespondsTo, selSetViewScale) == 0 || h.Send(selRespondsTo, selSetLayout) == 0 {
		return false
	}
	mode := wkLayoutModeDynamicFromScale
	if scale >= 0.995 && scale <= 1.005 {
		mode = wkLayoutModeViewSize
		scale = 1.0
	}
	h.Send(selSetLayout, mode)
	h.Send(selSetViewScale, scale)
	return true
}
