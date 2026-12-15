// Package motion 提供 Plume 标准动效时长、缓动曲线、MyGo 1.0 过渡样式规格与双沿差速液态轨迹器。
// 本文件定义标准动效时长常量与 8 条缓动曲线求解器。
package motion

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
)

// Plume 标准动效时长档位。
const (
	DurationInstant          = 120 * time.Millisecond // 即时反馈：悬停、按下（100–150ms）
	DurationOverlayIn        = 150 * time.Millisecond // 菜单/浮层原位微缩入场（零位移）
	DurationOverlayOut       = 110 * time.Millisecond // 菜单/浮层原位微缩退场（零位移）
	DurationSmall            = 180 * time.Millisecond // 小型进入：Toast、Tooltip、勾选（150–250ms）
	DurationSmallOut         = 140 * time.Millisecond // 小型离开（120–200ms）
	DurationLabelSwap        = 180 * time.Millisecond // 标题/面包屑轻换字时长
	DurationContentSwitch    = 210 * time.Millisecond // 主内容区微升显影时长（起手利落、收尾丝滑无拖尾）
	DurationLightboxReset    = 220 * time.Millisecond // 灯箱缩放/平移态关闭前回正至 1×
	DurationLightboxBack     = 260 * time.Millisecond // 灯箱原位回飞关闭（起手轻柔、落地干脆）
	DurationLightboxBackdrop = 260 * time.Millisecond // 灯箱暗幕同步淡入/淡出
	DurationMedium           = 280 * time.Millisecond // 中型进入：对话框、抽屉（250–350ms）
	DurationMediumOut        = 190 * time.Millisecond // 中型离开（短约三分之一）
	DurationLightboxOpen     = 320 * time.Millisecond // 灯箱从原位可见区非线性展开（前载曲线尾段近乎静止，较 340ms 收短 20ms 去拖尾）
	DurationLarge            = 400 * time.Millisecond // 大型整页切换、全屏面板（350–500ms）
	DurationStagger          = 40 * time.Millisecond  // 子元素错峰（20–50ms）
	DurationSpring           = 270 * time.Millisecond // 弹簧、过冲（同档 1.5 倍）
)

// cubicBezier 按 CSS cubic-bezier(x1, y1, x2, y2) 用牛顿迭代配合二分兜底求解缓动值。
func cubicBezier(x1, y1, x2, y2 float64) ui.Easing {
	cx := 3 * x1
	bx := 3*(x2-x1) - cx
	ax := 1 - cx - bx
	cy := 3 * y1
	by := 3*(y2-y1) - cy
	ay := 1 - cy - by
	sampleX := func(t float64) float64 { return ((ax*t+bx)*t + cx) * t }
	sampleY := func(t float64) float64 { return ((ay*t+by)*t + cy) * t }
	sampleDX := func(t float64) float64 { return (3*ax*t+2*bx)*t + cx }
	return func(xf float32) float32 {
		x := float64(xf)
		if x <= 0 {
			return 0
		}
		if x >= 1 {
			return 1
		}
		t := x
		for i := 0; i < 8; i++ {
			err := sampleX(t) - x
			if math.Abs(err) < 1e-6 {
				return float32(sampleY(t))
			}
			d := sampleDX(t)
			if math.Abs(d) < 1e-6 {
				break
			}
			t -= err / d
		}
		lo, hi := 0.0, 1.0
		t = x
		for i := 0; i < 16; i++ {
			v := sampleX(t)
			if math.Abs(v-x) < 1e-6 {
				break
			}
			if x > v {
				lo = t
			} else {
				hi = t
			}
			t = 0.5 * (lo + hi)
		}
		return float32(sampleY(t))
	}
}

// linearStops 按关键帧采样表做分段线性插值。
func linearStops(stops ...float64) ui.Easing {
	return func(tf float32) float32 {
		t := float64(tf)
		if t <= 0 {
			return float32(stops[0])
		}
		if t >= 1 {
			return float32(stops[len(stops)-1])
		}
		pos := t * float64(len(stops)-1)
		i := int(pos)
		if i >= len(stops)-1 {
			return float32(stops[len(stops)-1])
		}
		f := pos - float64(i)
		return float32(stops[i] + (stops[i+1]-stops[i])*f)
	}
}

// Plume 标准缓动曲线。
var (
	// EaseOut 用于进入、悬停与按下反馈。
	EaseOut = cubicBezier(0, 0, 0.58, 1)
	// EaseOutStrong 用于小件落定与容器出现后的错峰子元素。
	EaseOutStrong = cubicBezier(0.22, 1, 0.36, 1)
	// EaseEnter 对齐 Arc UI cubic-bezier(0.16, 1, 0.3, 1)：内容切换与轻换字专属入场曲线，起手敏捷利落、收尾极柔无拖尾。
	EaseEnter = cubicBezier(0.16, 1, 0.3, 1)
	// EaseIn 仅用于退场离开。
	EaseIn = cubicBezier(0.42, 0, 1, 1)
	// EaseInOut 用于留在屏上的换位与尺寸变化。
	EaseInOut = cubicBezier(0.42, 0, 0.58, 1)
	// EaseOvershoot 用于小型确认反馈（勾选、开关圆钮、徽标）。
	EaseOvershoot = cubicBezier(0.34, 1.56, 0.64, 1)
	// EaseOpen 用于展开和收回（卡片详情、抽屉、面板）。
	EaseOpen = cubicBezier(0.32, 0.72, 0, 1)
	// EaseSpring 用于拖拽或滑动松手后的回弹。
	EaseSpring = linearStops(0, 0.32, 0.78, 1.04, 1.09, 1.06, 1.02, 1, 0.99, 0.99, 1)
	// EaseLinear 仅用于旋转加载与匀速进度条。
	EaseLinear ui.Easing = func(t float32) float32 { return t }
	// SatinOpen 对齐 Satin cubic-bezier(0.2, 0.9, 0.3, 1.0)：灯箱 320ms 展开与菜单 150ms 原位微缩入场，丝滑零回弹。
	SatinOpen = cubicBezier(0.2, 0.9, 0.3, 1.0)
	// SatinBack 对齐 cubic-bezier(0.30, 0.60, 0.58, 1.0)：灯箱 260ms 原位回飞，
	// 初速 ≈2.0× 匀速保证敏捷响应，中点 u=0.5 真实进度 ≈77%（u=0.7 达 92%），避免前段过猛与尾段近静止拖尾。
	SatinBack = cubicBezier(0.30, 0.60, 0.58, 1.0)
	// SatinInOut 对齐 Satin cubic-bezier(0.4, 0.0, 0.2, 1.0)：灯箱 220ms 缩放/平移态回正至 1×。
	SatinInOut = cubicBezier(0.4, 0.0, 0.2, 1.0)
)
