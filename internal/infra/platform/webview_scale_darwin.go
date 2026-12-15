//go:build darwin

// webview_scale_darwin.go 基于 purego/objc 为 macOS WKWebView 提供原生视图等比缩放（_setViewScale:），
// 避免低倍率 pageZoom 触发 WebKit 9pt 最小逻辑字号反噬导致窄面板文字撑爆重叠。
package platform

import (
	"math"
	"sync"

	"github.com/ebitengine/purego/objc"
)

var (
	wvScaleOnce     sync.Once
	selRespondsTo   objc.SEL
	selLayoutMode   objc.SEL
	selViewScale    objc.SEL
	selSetViewScale objc.SEL
	selSetLayout    objc.SEL
)

const (
	wkLayoutModeViewSize         uintptr = 0
	wkLayoutModeDynamicFromScale uintptr = 2
	webViewScaleEps              float64 = 0.005
)

func initWebViewScaleSelectors() {
	wvScaleOnce.Do(func() {
		selRespondsTo = objc.RegisterName("respondsToSelector:")
		selLayoutMode = objc.RegisterName("_layoutMode")
		selViewScale = objc.RegisterName("_viewScale")
		selSetViewScale = objc.RegisterName("_setViewScale:")
		selSetLayout = objc.RegisterName("_setLayoutMode:")
	})
}

// planWebViewScaleUpdate 根据当前 WKWebView 布局模式与缩放倍率计算本次实际需要下发的私有 SPI 变更，
// 在模式与倍率未超出 webViewScaleEps 抖动阈值时跳过冗余下发，避免反复触发 WebKit 子像素重排。
func planWebViewScaleUpdate(
	curMode uintptr, hasCurMode bool,
	curScale float64, hasCurScale bool,
	targetScale float64,
) (mode uintptr, scale float64, setLayout, setScale bool) {
	mode = wkLayoutModeDynamicFromScale
	scale = targetScale
	if math.Abs(scale-1.0) <= webViewScaleEps {
		mode = wkLayoutModeViewSize
		scale = 1.0
	}
	setLayout = !hasCurMode || curMode != mode
	// 因为切换 _layoutMode 会改变 WebKit 内部缩放语义，所以布局模式变更后必须同步重设 _viewScale；
	// 模式未变且缩放倍率差在阈值内时双跳过，彻底消除无效重排。
	setScale = setLayout || !hasCurScale || math.Abs(curScale-scale) > webViewScaleEps
	return mode, scale, setLayout, setScale
}

// SetWebViewScale 在 macOS 主线程对原生 WKWebView 句柄设置视图级等比缩放倍率（scale > 0）。
// 同步配合 WKLayoutModeDynamicSizeComputedFromViewScale（2）使布局视口自动按 viewWidth/scale 展开铺满面板，
// scale 回到 1.0 时恢复 WKLayoutModeViewSize（0）；若当前模式与倍率均已匹配则幂等跳过，返回 true 表示原生视图缩放已接管。
func SetWebViewScale(nativeHandle uintptr, scale float64) bool {
	if nativeHandle == 0 || math.IsNaN(scale) || math.IsInf(scale, 0) || scale <= 0 {
		return false
	}
	initWebViewScaleSelectors()
	h := objc.ID(nativeHandle)
	if h.Send(selRespondsTo, selSetViewScale) == 0 || h.Send(selRespondsTo, selSetLayout) == 0 {
		return false
	}
	var (
		curMode     uintptr
		hasCurMode  bool
		curScale    float64
		hasCurScale bool
	)
	if h.Send(selRespondsTo, selLayoutMode) != 0 {
		curMode = objc.Send[uintptr](h, selLayoutMode)
		hasCurMode = true
	}
	if h.Send(selRespondsTo, selViewScale) != 0 {
		curScale = objc.Send[float64](h, selViewScale)
		hasCurScale = !math.IsNaN(curScale) && !math.IsInf(curScale, 0) && curScale > 0
	}
	mode, nextScale, setLayout, setScale := planWebViewScaleUpdate(curMode, hasCurMode, curScale, hasCurScale, scale)
	if setLayout {
		h.Send(selSetLayout, mode)
	}
	if setScale {
		h.Send(selSetViewScale, nextScale)
	}
	return true
}
