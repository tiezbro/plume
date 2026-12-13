// flight_motion.go 提供 Satin 标杆同款共享元素图片飞行插值原语与几何求解函数。
// 本文件纯计算、零 UI 状态副作用，统一承载 seenPart 可见裁切区、目标居中适配与非线性时长曲线。
package motion

import "github.com/egoist/mygo/ui"

// FlightRect 表示窗口局部坐标系下的矩形位置与尺寸（单位 DIP）。
type FlightRect struct {
	X, Y, W, H float32
}

// Valid 报告矩形是否具有正宽高。
func (r FlightRect) Valid() bool {
	return r.W > 0 && r.H > 0
}

// FlightClip 表示元素四边相对完整外框的内缩裁切距离（用于复刻 Satin seenPart 滚动裁切还原）。
type FlightClip struct {
	Top, Right, Bottom, Left float32
}

// FlightPose 描述共享元素飞行某时刻的完整姿态：逻辑矩形、圆角、四边裁切与不透明度。
type FlightPose struct {
	Rect    FlightRect
	Radius  float32
	Clip    FlightClip
	Opacity float32
}

// ComputeSeenPart 计算源图矩形 imgRect 与祖先滚动视口 clipViewport 的真实可见交集矩形，
// 同时输出相对完整 imgRect 的四边裁切距离 clip（与 Satin lightbox.js seenPart 语义一致）。
// 若 clipViewport 无效则原样返回完整 imgRect；若完全滑出视口则返回 visible=false。
func ComputeSeenPart(imgRect, clipViewport FlightRect) (seen FlightRect, clip FlightClip, visible bool) {
	if !imgRect.Valid() {
		return FlightRect{}, FlightClip{}, false
	}
	if !clipViewport.Valid() {
		return imgRect, FlightClip{}, true
	}
	left := max(imgRect.X, clipViewport.X)
	top := max(imgRect.Y, clipViewport.Y)
	right := min(imgRect.X+imgRect.W, clipViewport.X+clipViewport.W)
	bottom := min(imgRect.Y+imgRect.H, clipViewport.Y+clipViewport.H)
	if right <= left || bottom <= top {
		return FlightRect{}, FlightClip{}, false
	}
	seen = FlightRect{
		X: left,
		Y: top,
		W: right - left,
		H: bottom - top,
	}
	clip = FlightClip{
		Top:    max(float32(0), top-imgRect.Y),
		Right:  max(float32(0), (imgRect.X+imgRect.W)-right),
		Bottom: max(float32(0), (imgRect.Y+imgRect.H)-bottom),
		Left:   max(float32(0), left-imgRect.X),
	}
	return seen, clip, true
}

// FitStageRect 在舞台区域 (stageW, stageH) 内扣除四边留白 (padX, padY) 后，
// 按自然宽高 (natW, natH) 等比居中适配 1× 预览目标矩形（不放大超出可用区，保持宽高比）。
func FitStageRect(natW, natH, stageW, stageH, padX, padY float32) FlightRect {
	availW := max(float32(1), stageW-padX*2)
	availH := max(float32(1), stageH-padY*2)
	if natW <= 0 || natH <= 0 {
		side := min(availW, availH)
		return FlightRect{
			X: (stageW - side) * 0.5,
			Y: (stageH - side) * 0.5,
			W: side,
			H: side,
		}
	}
	scale := min(availW/natW, availH/natH)
	if scale <= 0 {
		scale = 1
	}
	w := natW * scale
	h := natH * scale
	return FlightRect{
		X: (stageW - w) * 0.5,
		Y: (stageH - h) * 0.5,
		W: w,
		H: h,
	}
}

// InterpolateFlightPose 按归一化缓动进度 t∈[0,1] 连续插值共享元素的矩形、圆角、裁切与不透明度。
func InterpolateFlightPose(from, to FlightPose, t float32) FlightPose {
	if t <= 0 {
		return from
	}
	if t >= 1 {
		return to
	}
	lerp := func(a, b float32) float32 { return a + (b-a)*t }
	return FlightPose{
		Rect: FlightRect{
			X: lerp(from.Rect.X, to.Rect.X),
			Y: lerp(from.Rect.Y, to.Rect.Y),
			W: lerp(from.Rect.W, to.Rect.W),
			H: lerp(from.Rect.H, to.Rect.H),
		},
		Radius: lerp(from.Radius, to.Radius),
		Clip: FlightClip{
			Top:    lerp(from.Clip.Top, to.Clip.Top),
			Right:  lerp(from.Clip.Right, to.Clip.Right),
			Bottom: lerp(from.Clip.Bottom, to.Clip.Bottom),
			Left:   lerp(from.Clip.Left, to.Clip.Left),
		},
		Opacity: lerp(from.Opacity, to.Opacity),
	}
}

// FlightOpenAnim 返回灯箱原位展开动画（320ms SatinOpen；reduced 时瞬切 Duration: -1）。
func FlightOpenAnim(reduced bool) ui.Animation {
	if reduced {
		return ui.Animation{Duration: -1}
	}
	return ui.Animation{Duration: DurationLightboxOpen, Ease: SatinOpen}
}

// FlightBackAnim 返回灯箱原位回飞关闭动画（260ms SatinBack；reduced 时瞬切 Duration: -1）。
func FlightBackAnim(reduced bool) ui.Animation {
	if reduced {
		return ui.Animation{Duration: -1}
	}
	return ui.Animation{Duration: DurationLightboxBack, Ease: SatinBack}
}

// FlightResetAnim 返回灯箱缩放/平移态关闭前回正至 1× 的动画（220ms SatinInOut；reduced 时瞬切 Duration: -1）。
func FlightResetAnim(reduced bool) ui.Animation {
	if reduced {
		return ui.Animation{Duration: -1}
	}
	return ui.Animation{Duration: DurationLightboxReset, Ease: SatinInOut}
}

// FlightBackdropAnim 返回灯箱暗幕同步淡入/淡出动画（展开 260ms EaseOut，关闭 260ms SatinBack）。
func FlightBackdropAnim(opening, reduced bool) ui.Animation {
	if reduced {
		return ui.Animation{Duration: -1}
	}
	ease := SatinBack
	if opening {
		ease = EaseOut
	}
	return ui.Animation{Duration: DurationLightboxBackdrop, Ease: ease}
}
