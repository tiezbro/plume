// transition.go 提供 MyGo 1.0 主题安全的悬停/结构过渡、阴影与无回闪颜色动画门面。
package theme

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/motion"
)

// StripColorLag 剥离 Transition 上的 Colors 与 Shadow 颜色滞后，
// 防止 mygo/ui 在主题逐帧 Oklab 渐变期间不断重置计时器导致拖尾撕裂。
func StripColorLag(tr ui.Transition) ui.Transition {
	return motion.StripColorLag(tr)
}

// SanitizeMotion 清洗结构性出入场过渡规格：剥离颜色与阴影滞后，保留位移、缩放、折叠与淡入淡出。
func SanitizeMotion(sp motion.Spec) motion.Spec {
	return sp.WithoutColorLag()
}

// MotionAttr 返回已剥离颜色/阴影滞后的结构性过渡 style.Attr，可直接传入 el.Style(...)。
func MotionAttr(sp motion.Spec) s.Attr {
	return SanitizeMotion(sp).Attr()
}

// ApplyMotion 是全站所有结构性过渡（弹窗、浮层、抽屉、遮罩、折叠、标签弹入、Toast、换词滚动）的统一安全入口。
func ApplyMotion(el ui.Element, sp motion.Spec) ui.Element {
	el.Style(MotionAttr(sp))
	return el
}

// HoverAttr 根据当前是否处于全局主题动画期返回标准 120ms 悬停色过渡属性。
func HoverAttr(animating bool) s.Attr {
	if animating {
		return ui.Animate(nil)
	}
	return motion.HoverColors()
}

// HoverWithAttr 根据全局主题动画期按需返回自定义过渡属性；主题渐变期自动剥离颜色/阴影滞后。
func HoverWithAttr(sp motion.Spec, animating bool) s.Attr {
	return motion.SanitizeSpec(sp, animating)
}

// AnimateColorTo 为交互前景/图标色提供主题安全的 1.0 响应式颜色动画：
// 在全局主题渐变期、减少动态效果或主题 Epoch 世代切换时直接 Jump 到目标色（零滞后、零旧色回闪）；
// 稳态交互下按 anim 平滑过渡。
func AnimateColorTo(pal ui.Reader[Palette], target func() s.Color, anim ui.Animation) *ui.AnimatedColor {
	initP := pal.Peek()
	initC := ui.Untrack(target)
	ac := ui.NewAnimatedColor(initC, anim)
	lastEpoch := initP.Epoch
	type sample struct {
		color     s.Color
		animating bool
		reduced   bool
		epoch     uint64
	}
	ui.Watch(func() sample {
		p := pal.Get()
		return sample{
			color:     target(),
			animating: p.Animating,
			reduced:   p.Reduced,
			epoch:     p.Epoch,
		}
	}, func(cur, _ sample) {
		if cur.animating || cur.reduced || cur.epoch != lastEpoch {
			lastEpoch = cur.epoch
			ac.Jump(cur.color)
			return
		}
		ac.Animate(cur.color, anim)
	})
	return ac
}

// DialogShadowAttr 返回随 DarkMix 连续过渡的模态弹窗双层阴影属性。
func DialogShadowAttr(darkMix float32) s.Attr {
	return s.Shadow(
		s.BoxShadow{Y: 8, Blur: Lerp(20, 22, darkMix), Spread: -4, Color: s.RGBA(0, 0, 0, Lerp(0.07, 0.28, darkMix))},
		s.BoxShadow{Y: 2, Blur: 6, Spread: -1, Color: s.RGBA(0, 0, 0, Lerp(0.04, 0.16, darkMix))},
	)
}

// PopoverShadowAttr 返回随 DarkMix 连续过渡的锚点浮层双层阴影属性。
func PopoverShadowAttr(darkMix float32) s.Attr {
	return s.Shadow(
		s.BoxShadow{Y: 4, Blur: Lerp(12, 14, darkMix), Spread: -2, Color: s.RGBA(0, 0, 0, Lerp(0.06, 0.22, darkMix))},
		s.BoxShadow{Y: 1, Blur: Lerp(3, 4, darkMix), Color: s.RGBA(0, 0, 0, Lerp(0.04, 0.14, darkMix))},
	)
}

// CardShadowAttr 返回随 DarkMix 连续过渡的空气感卡片微投影，浅色下以极柔漫射拉出雪白卡片层次，深色下贴合收束。
func CardShadowAttr(darkMix float32) s.Attr {
	return s.Shadow(
		s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(15, 23, 42, Lerp(0.032, 0.16, darkMix))},
		s.BoxShadow{Y: 4, Blur: 12, Spread: -4, Color: s.RGBA(15, 23, 42, Lerp(0.028, 0.12, darkMix))},
	)
}

// PillShadowAttr 返回供雪白悬浮导航项与分段器激活胶囊使用的轻盈微投影。
func PillShadowAttr(darkMix float32) s.Attr {
	return s.Shadow(
		s.BoxShadow{Y: 1, Blur: 2, Color: s.RGBA(15, 23, 42, Lerp(0.055, 0.18, darkMix))},
	)
}
