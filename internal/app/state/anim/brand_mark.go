// brand_mark.go 提供纯净 Plume 品牌羽毛微动效姿态计算与交错入场原语（零资产耦合）。
package anim

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/theme"
)

const (
	// BrandMarkCycleMs 是 Plume 品牌羽毛呼吸微动效周期（与 1.8s 流光同频共振）。
	BrandMarkCycleMs = 1800.0
)

// PlumeBrandMarkTransform 计算纯净 Plume 羽毛本体的微动效姿态（完全无圆圈背景）：
// - active=true（思考/运行中）：1.8s 羽毛本体柔浮（±1.2px）、微摆（±4.8°）、微缩放（0.965~1.045）与细腻透明度呼吸（0.74~1.0）；
// - hovered=true（悬停）：轻快微翘（-1.0px、-6°、1.09）；
// - idle 或 reduced=true：静谧归位（0, 0, 1, 1）。
func PlumeBrandMarkTransform(elapsed time.Duration, active, hovered, reduced bool) (dy, rotDeg, scale, opacity float32) {
	if reduced {
		return 0, 0, 1, 1
	}
	if active {
		ms := math.Mod(float64(max(time.Duration(0), elapsed).Milliseconds()), BrandMarkCycleMs)
		phase := (ms / BrandMarkCycleMs) * 2 * math.Pi
		wave := float32(math.Sin(phase))
		sway := float32(math.Sin(phase - 0.65))
		breath := float32(0.5 + 0.5*math.Sin(phase-math.Pi/2))
		dy = -1.2 * wave
		rotDeg = 4.8 * sway
		scale = 1.0 + 0.042*wave
		opacity = 0.74 + 0.26*breath
		if hovered {
			scale += 0.04
			opacity = 1
		}
		return dy, rotDeg, scale, opacity
	}
	if hovered {
		return -1.0, -6.0, 1.09, 1
	}
	return 0, 0, 1, 1
}

// AnimateArcStaggerItem 为展开面板内首屏前 6 项施加轻盈微交错上浮淡入（每项间隔 18ms，最高 90ms），
// 超出首屏视野的后续项直接就位，避免长列表在展开途中出现大面积空白空洞与集体骤闪。
func AnimateArcStaggerItem(el ui.Element, idx int, reduced bool) {
	if reduced || theme.Peek().Reduced || idx >= 6 {
		return
	}
	delay := time.Duration(idx) * 18 * time.Millisecond
	AnimateFrom(el, s.Transform{Y: 3}, s.Transform{}, 0.55, 1, ui.Animation{
		Duration: 160 * time.Millisecond,
		Delay:    delay,
		Ease:     ui.CubicBezier(0.22, 1, 0.36, 1),
	})
}
