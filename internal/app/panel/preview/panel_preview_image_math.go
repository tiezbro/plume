// panel_preview_image_math.go 提供图片预览视口的纯几何计算、偏移边界夹紧、可见区裁剪与指针/滚轮/捏合状态机。
package preview

import (
	"math"

	"github.com/egoist/mygo/ui"
)

const (
	imageZoomMin           float32 = 0.05 // 常规最小缩放 5%，超大海报可进一步下探至 FittedScale
	imageZoomMax           float32 = 32.0 // 最大缩放 3200%，看清单个像素
	imageZoomStep          float32 = 1.4  // 底部 +/- 按钮单步倍率
	imagePixelatedMinScale float32 = 3.0  // 放大 ≥ 300% 且未降采样小图启用最近邻像素采样
	imagePixelatedMaxPix   int64   = 4 * 1000 * 1000
	imageFitPadding        float32 = 24.0
	imagePanVisibleMargin  float32 = 40.0 // 拖拽偏移夹紧时在视口内至少保留的可见图像边缘宽度
)

func isFiniteFloat32(v float32) bool {
	f := float64(v)
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}

func minImageScaleFor(iv *ImageViewState) float32 {
	if iv != nil && iv.FittedScale > 0 && iv.FittedScale < imageZoomMin {
		return iv.FittedScale
	}
	return imageZoomMin
}

func clampImageScaleFor(iv *ImageViewState, scale float32) float32 {
	lo := minImageScaleFor(iv)
	if scale < lo {
		return lo
	}
	if scale > imageZoomMax {
		return imageZoomMax
	}
	return scale
}

// computeImageFitScale 计算图片在当前视口内的适应倍数：只缩不放（≤ 1.0），留出四边呼吸间距。
func computeImageFitScale(viewW, viewH float32, imgW, imgH int) float32 {
	if !isFiniteFloat32(viewW) || !isFiniteFloat32(viewH) || viewW <= 0 || viewH <= 0 || imgW <= 0 || imgH <= 0 {
		return 1
	}
	availW := max(float32(1), viewW-imageFitPadding)
	availH := max(float32(1), viewH-imageFitPadding)
	fitted := min(float32(1), min(availW/float32(imgW), availH/float32(imgH)))
	if fitted < 0.001 {
		return 0.001
	}
	return fitted
}

func effectiveImageScale(iv *ImageViewState) float32 {
	if iv == nil {
		return 1
	}
	if iv.HasCustomScale && isFiniteFloat32(iv.Scale) && iv.Scale > 0 {
		return clampImageScaleFor(iv, iv.Scale)
	}
	if isFiniteFloat32(iv.FittedScale) && iv.FittedScale > 0 {
		return iv.FittedScale
	}
	return 1
}

// canPanImage 判断当前图片在视口中是否大于视口或已存在偏移，避免适应态单击误闪抓取光标并拖偏图片。
func canPanImage(iv *ImageViewState, imgW, imgH int) bool {
	if iv == nil || imgW <= 0 || imgH <= 0 {
		return false
	}
	if math.Abs(float64(iv.OffsetX)) > 0.5 || math.Abs(float64(iv.OffsetY)) > 0.5 {
		return true
	}
	scale := effectiveImageScale(iv)
	if iv.LastViewW > 0 && float32(imgW)*scale > iv.LastViewW+1 {
		return true
	}
	if iv.LastViewH > 0 && float32(imgH)*scale > iv.LastViewH+1 {
		return true
	}
	return false
}

// clampImageOffset 将平移偏移限制在合理边界内：若图像小于视口则归中，否则至少保留可见边缘不彻底甩丢。
func clampImageOffset(iv *ImageViewState, imgW, imgH int) {
	if iv == nil || imgW <= 0 || imgH <= 0 || iv.LastViewW <= 0 || iv.LastViewH <= 0 {
		return
	}
	scale := effectiveImageScale(iv)
	drawW, drawH := float32(imgW)*scale, float32(imgH)*scale
	if drawW <= iv.LastViewW+1 {
		iv.OffsetX = 0
	} else {
		maxOffX := max(float32(0), (drawW+iv.LastViewW)/2-min(imagePanVisibleMargin, drawW/2))
		iv.OffsetX = max(-maxOffX, min(maxOffX, iv.OffsetX))
	}
	if drawH <= iv.LastViewH+1 {
		iv.OffsetY = 0
	} else {
		maxOffY := max(float32(0), (drawH+iv.LastViewH)/2-min(imagePanVisibleMargin, drawH/2))
		iv.OffsetY = max(-maxOffY, min(maxOffY, iv.OffsetY))
	}
}

// zoomImageAt 以视口中心（hasPointer=false）或指针局部坐标 (ptrX, ptrY) 为不动点执行缩放，并按比例同步偏移。
func zoomImageAt(iv *ImageViewState, factor, viewW, viewH, ptrX, ptrY float32, hasPointer, glide bool, imgW, imgH int) {
	if iv == nil || !isFiniteFloat32(factor) || factor <= 0 {
		return
	}
	from := effectiveImageScale(iv)
	to := clampImageScaleFor(iv, from*factor)
	if math.Abs(float64(to-from)) < 1e-6 {
		return
	}
	var dx, dy float32
	if hasPointer && viewW > 0 && viewH > 0 {
		dx = ptrX - viewW/2
		dy = ptrY - viewH/2
	}
	ratio := to / from
	iv.OffsetX = dx - (dx-iv.OffsetX)*ratio
	iv.OffsetY = dy - (dy-iv.OffsetY)*ratio
	iv.HasCustomScale = true
	iv.Scale = to
	iv.Dragging = false
	iv.Gliding = glide
	clampImageOffset(iv, imgW, imgH)
}

func resetImageFit(iv *ImageViewState) {
	if iv == nil {
		return
	}
	iv.HasCustomScale = false
	iv.Scale = 0
	iv.OffsetX = 0
	iv.OffsetY = 0
	iv.Dragging = false
	iv.Gliding = true
}

// computeVisibleImageDraw 将逻辑整图与视口求交，反算位图局部源矩形与屏幕绘制矩形，避免高倍放大时分配超大离屏纹理。
func computeVisibleImageDraw(viewport ui.Rect, imgW, imgH, bmpW, bmpH int, scale, offX, offY float32) (src, dst ui.Rect, visible bool) {
	if !isFiniteFloat32(viewport.X) || !isFiniteFloat32(viewport.Y) || !isFiniteFloat32(viewport.W) || !isFiniteFloat32(viewport.H) ||
		!isFiniteFloat32(scale) || !isFiniteFloat32(offX) || !isFiniteFloat32(offY) {
		return ui.Rect{}, ui.Rect{}, false
	}
	if viewport.W <= 0 || viewport.H <= 0 || imgW <= 0 || imgH <= 0 || bmpW <= 0 || bmpH <= 0 || scale <= 0 {
		return ui.Rect{}, ui.Rect{}, false
	}
	drawW := float32(imgW) * scale
	drawH := float32(imgH) * scale
	if !isFiniteFloat32(drawW) || !isFiniteFloat32(drawH) || drawW <= 0 || drawH <= 0 {
		return ui.Rect{}, ui.Rect{}, false
	}
	fullX := viewport.X + viewport.W/2 + offX - drawW/2
	fullY := viewport.Y + viewport.H/2 + offY - drawH/2

	left := max(viewport.X, fullX)
	top := max(viewport.Y, fullY)
	right := min(viewport.X+viewport.W, fullX+drawW)
	bottom := min(viewport.Y+viewport.H, fullY+drawH)
	if right <= left || bottom <= top {
		return ui.Rect{}, ui.Rect{}, false
	}

	bw, bh := float32(bmpW), float32(bmpH)
	srcX := max(float32(0), min(bw, (left-fullX)/drawW*bw))
	srcY := max(float32(0), min(bh, (top-fullY)/drawH*bh))
	srcW := max(float32(0), min(bw-srcX, (right-left)/drawW*bw))
	srcH := max(float32(0), min(bh-srcY, (bottom-top)/drawH*bh))
	if srcW <= 0 || srcH <= 0 {
		return ui.Rect{}, ui.Rect{}, false
	}
	return ui.Rect{X: srcX, Y: srcY, W: srcW, H: srcH},
		ui.Rect{X: left, Y: top, W: right - left, H: bottom - top},
		true
}

// handleImageScroll 处理滚轮或触控板双指滚动缩放。
func handleImageScroll(iv *ImageViewState, imgW, imgH int, ev ui.ScrollEvent) bool {
	if iv == nil || ev.DY == 0 {
		return false
	}
	factor := float32(math.Exp(float64(-ev.DY) / 320.0))
	// 精密触控板双指滚动即时跟手，离散鼠标滚轮启用短平滑过渡。
	zoomImageAt(iv, factor, iv.LastViewW, iv.LastViewH, ev.X, ev.Y, true, !ev.Precise, imgW, imgH)
	return true
}

// handleImagePinch 处理触控板/触摸屏双指捏合缩放。
func handleImagePinch(iv *ImageViewState, imgW, imgH int, ev ui.Pinch) bool {
	if iv == nil || ev.Scale <= 0 {
		return false
	}
	// 高频触控板捏合关闭滑行动画，避免每帧重启动画造成粘滞拖尾。
	zoomImageAt(iv, ev.Scale, iv.LastViewW, iv.LastViewH, ev.X, ev.Y, true, false, imgW, imgH)
	return true
}

// handleImagePointer 处理图片视口内的双击切缩放与拖拽平移。
func handleImagePointer(iv *ImageViewState, imgW, imgH int, ev ui.PointerEvent) bool {
	if iv == nil {
		return false
	}
	vw, vh := iv.LastViewW, iv.LastViewH
	switch ev.Kind {
	case ui.PointerPress:
		if ev.Button != 0 {
			return false
		}
		if ev.Clicks >= 2 {
			iv.Dragging = false
			// 仅偶数连击触发双击切换，快速三击等奇数连击不误进入拖拽态。
			if ev.Clicks%2 == 0 {
				if iv.HasCustomScale || math.Abs(float64(iv.OffsetX)) > 0.5 || math.Abs(float64(iv.OffsetY)) > 0.5 {
					resetImageFit(iv)
				} else {
					from := effectiveImageScale(iv)
					zoomImageAt(iv, 1.0/from, vw, vh, ev.X, ev.Y, true, true, imgW, imgH)
				}
			}
			return true
		}
		if !canPanImage(iv, imgW, imgH) {
			return false
		}
		iv.Dragging = true
		iv.Gliding = false
		iv.DragStartX = ev.X
		iv.DragStartY = ev.Y
		iv.DragOrigOffX = iv.OffsetX
		iv.DragOrigOffY = iv.OffsetY
		return true
	case ui.PointerMove:
		if !iv.Dragging {
			return false
		}
		iv.OffsetX = iv.DragOrigOffX + (ev.X - iv.DragStartX)
		iv.OffsetY = iv.DragOrigOffY + (ev.Y - iv.DragStartY)
		clampImageOffset(iv, imgW, imgH)
		return true
	case ui.PointerRelease:
		if iv.Dragging && ev.Button == 0 {
			iv.Dragging = false
			return true
		}
	case ui.PointerCancel:
		if iv.Dragging {
			iv.Dragging = false
			return true
		}
	}
	return false
}
