// spec.go 定义 MyGo 1.0 结构化过渡规格 Spec、颜色滞后清洗函数及各类界面动效预设。
package motion

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Spec 描述一条完整的 MyGo 1.0 过渡规格（可选稳态 Base + Transition + 可选 Enter/Exit 样式属性）。
// 调用方既可直接通过 Attr() 生成 style.Attr，也可借助 WithoutColorLag() / SanitizeSpec(...)
// 剥离 Colors 与 Shadow 滞后（避免深浅主题 Oklab 平滑渐变期间出现双动画拖尾）。
type Spec struct {
	Base       s.Attr
	Transition ui.Transition
	Enter      s.Attr
	Exit       s.Attr
	HasBase    bool
	HasEnter   bool
	HasExit    bool
}

// Attr 将 Spec 组合为可直接传入 el.Style(...) 的 style.Attr。
func (sp Spec) Attr() s.Attr {
	tr := sp.Transition
	attrs := make([]s.Attr, 0, 4)
	if sp.HasBase {
		attrs = append(attrs, sp.Base)
	}
	attrs = append(attrs, ui.Animate(&tr))
	if sp.HasEnter {
		attrs = append(attrs, s.Enter(sp.Enter))
	}
	if sp.HasExit {
		attrs = append(attrs, s.Exit(sp.Exit))
	}
	return s.Of(attrs...)
}

// StripColorLag 剥离 Transition 中的 Colors 与 Shadow 过渡滞后。
// 若原 Transition 未显式设置任何属性标志（MyGo 1.0 默认等价于全部绘制属性），
// 则自动展开非颜色绘制属性（Opacity/Radius/Pose/ClipInset），防止剥离后退回全量开启。
func StripColorLag(tr ui.Transition) ui.Transition {
	noneSet := !tr.Colors && !tr.Opacity && !tr.Radius && !tr.Shadow && !tr.Pose &&
		!tr.Position && !tr.Size && !tr.Width && !tr.Height && !tr.ClipInset
	if noneSet {
		tr.Opacity = true
		tr.Radius = true
		tr.Pose = true
		tr.ClipInset = true
	}
	tr.Colors = false
	tr.Shadow = false
	return tr
}

// HasNonColorMotion 报告 Transition 是否启用了除 Colors/Shadow 之外的过渡属性。
func HasNonColorMotion(tr ui.Transition) bool {
	return tr.Opacity || tr.Radius || tr.Pose || tr.Position || tr.Size || tr.Width || tr.Height || tr.ClipInset
}

// WithoutColorLag 返回剥离 Colors/Shadow 滞后的 Spec 副本。
func (sp Spec) WithoutColorLag() Spec {
	sp.Transition = StripColorLag(sp.Transition)
	return sp
}

// SanitizeSpec 按需剥离 Colors/Shadow 滞后并生成最终 style.Attr。
// 当 stripColorLag 为 true 且该规格不含任何非颜色动画或出入场样式时，返回 ui.Animate(nil) 关闭过渡。
func SanitizeSpec(sp Spec, stripColorLag bool) s.Attr {
	if !stripColorLag {
		return sp.Attr()
	}
	cleaned := sp.WithoutColorLag()
	if !HasNonColorMotion(cleaned.Transition) && !cleaned.HasEnter && !cleaned.HasExit {
		return ui.Animate(nil)
	}
	return cleaned.Attr()
}

// HoverColorsTransition 返回仅过渡背景与边框颜色的 *ui.Transition（120ms EaseOut）。
func HoverColorsTransition() *ui.Transition {
	return &ui.Transition{
		Animation: ui.Animation{Duration: DurationInstant, Ease: EaseOut},
		Colors:    true,
	}
}

// HoverColorsSpec 返回仅过渡背景与边框颜色的结构化规格（120ms EaseOut）。
func HoverColorsSpec() Spec {
	return Spec{
		Transition: *HoverColorsTransition(),
	}
}

// HoverColors 仅过渡背景与边框颜色（120ms EaseOut），避免误过渡位置与尺寸。
func HoverColors() s.Attr {
	return HoverColorsSpec().Attr()
}

// TabLabelColorSpec 返回 Tab 触发器文字颜色过渡规格（150ms EaseOutStrong，仅过渡颜色严禁缩放或变字重防抖宽）。
func TabLabelColorSpec() Spec {
	return Spec{
		Transition: ui.Transition{
			Animation: ui.Animation{Duration: 150 * time.Millisecond, Ease: EaseOutStrong},
			Colors:    true,
		},
	}
}

// CardActionRevealSpec 返回 Arc UI 画廊卡片悬停/聚焦浮现动作过渡规格（160ms EaseEnter，透明度 + 2px 轻升）。
func CardActionRevealSpec() Spec {
	return Spec{
		Transition: ui.Transition{
			Animation: ui.Animation{Duration: 160 * time.Millisecond, Ease: EaseEnter},
			Opacity:   true,
			Pose:      true,
		},
	}
}

// ButtonTransitionSpec 返回按钮颜色、阴影与按压姿态过渡规格（120ms EaseOut）。
func ButtonTransitionSpec() Spec {
	return Spec{
		Transition: ui.Transition{
			Animation: ui.Animation{Duration: DurationInstant, Ease: EaseOut},
			Colors:    true,
			Shadow:    true,
			Pose:      true,
		},
	}
}

// FieldFocusSpec 返回输入框/下拉框/文本域聚焦过渡规格（180ms EaseOut）。
func FieldFocusSpec() Spec {
	return Spec{
		Transition: ui.Transition{
			Animation: ui.Animation{Duration: DurationSmall, Ease: EaseOut},
			Colors:    true,
			Shadow:    true,
		},
	}
}

// BackdropFadeSpec 返回弹窗/抽屉遮罩压暗与淡出规格（200ms EaseOut 入 / 180ms EaseIn 出）。
func BackdropFadeSpec() Spec {
	return Spec{
		Transition: ui.Transition{
			Animation:    ui.Animation{Duration: 200 * time.Millisecond, Ease: EaseOut},
			Opacity:      true,
			ExitDuration: 180 * time.Millisecond,
			ExitEase:     EaseIn,
		},
		Enter:    s.Opacity(0),
		Exit:     s.Opacity(0),
		HasEnter: true,
		HasExit:  true,
	}
}

// SmallFadeSpec 返回轻量出现/消失规格（徽标、通知卡、空状态元素）。
func SmallFadeSpec() Spec {
	return Spec{
		Transition: ui.Transition{
			Animation:    ui.Animation{Duration: DurationSmall, Ease: EaseOutStrong},
			Colors:       true,
			Opacity:      true,
			Pose:         true,
			ExitDuration: DurationSmallOut,
			ExitEase:     EaseIn,
		},
		Enter:    s.Of(s.Y(6), s.Opacity(0)),
		Exit:     s.Of(s.Y(4), s.Opacity(0)),
		HasEnter: true,
		HasExit:  true,
	}
}

// ToastSpec 返回轻提示胶囊出入动画规格（380ms EaseOvershoot 入 / 200ms EaseIn 出）。
func ToastSpec() Spec {
	return Spec{
		Transition: ui.Transition{
			Animation:    ui.Animation{Duration: 380 * time.Millisecond, Ease: EaseOvershoot},
			Colors:       true,
			Shadow:       true,
			Opacity:      true,
			Pose:         true,
			ExitDuration: 200 * time.Millisecond,
			ExitEase:     EaseIn,
		},
		Enter:    s.Of(s.Y(14), s.Scale(0.94), s.Opacity(0)),
		Exit:     s.Of(s.Y(8), s.Scale(0.96), s.Opacity(0)),
		HasEnter: true,
		HasExit:  true,
	}
}

// PopoverSpec 返回浮层与下拉菜单出入动画规格（220ms EaseOutStrong 入 / 160ms EaseIn 出，自动随附着翻转）。
func PopoverSpec() Spec {
	return Spec{
		Transition: ui.Transition{
			Animation:    ui.Animation{Duration: 220 * time.Millisecond, Ease: EaseOutStrong},
			Colors:       true,
			Opacity:      true,
			Pose:         true,
			Flip:         true,
			ExitDuration: 160 * time.Millisecond,
			ExitEase:     EaseIn,
		},
		Enter:    s.Of(s.Y(-6), s.Scale(0.96), s.Opacity(0)),
		Exit:     s.Of(s.Y(-6), s.Scale(0.96), s.Opacity(0)),
		HasEnter: true,
		HasExit:  true,
	}
}

// DialogSpec 返回对话框出入动画规格（260ms EaseOutStrong 入 / 180ms EaseIn 出）。
func DialogSpec() Spec {
	return Spec{
		Transition: ui.Transition{
			Animation:    ui.Animation{Duration: 260 * time.Millisecond, Ease: EaseOutStrong},
			Colors:       true,
			Opacity:      true,
			Pose:         true,
			ExitDuration: 180 * time.Millisecond,
			ExitEase:     EaseIn,
		},
		Enter:    s.Of(s.Y(8), s.Scale(0.96), s.Opacity(0.15)),
		Exit:     s.Of(s.Y(5), s.Scale(0.97), s.Opacity(0)),
		HasEnter: true,
		HasExit:  true,
	}
}

// CmdKSpec 返回命令面板出入动画规格（240ms EaseOutStrong 入 / 120ms EaseIn 出）。
func CmdKSpec() Spec {
	return Spec{
		Transition: ui.Transition{
			Animation:    ui.Animation{Duration: 240 * time.Millisecond, Ease: EaseOutStrong},
			Colors:       true,
			Opacity:      true,
			Pose:         true,
			ExitDuration: 120 * time.Millisecond,
			ExitEase:     EaseIn,
		},
		Enter:    s.Of(s.Y(-6), s.Scale(0.98), s.Opacity(0)),
		Exit:     s.Of(s.Y(-4), s.Scale(0.98), s.Opacity(0)),
		HasEnter: true,
		HasExit:  true,
	}
}

// DrawerSpec 返回抽屉面板滑入滑出规格（320ms EaseOpen 入 / 220ms EaseIn 出）。
func DrawerSpec(right bool) Spec {
	xp := float32(-100)
	dx := float32(-16)
	if right {
		xp = 100
		dx = 16
	}
	pose := s.Pose(s.Transform{XPercent: xp, X: dx})
	return Spec{
		Transition: ui.Transition{
			Animation:    ui.Animation{Duration: 320 * time.Millisecond, Ease: EaseOpen},
			Colors:       true,
			Pose:         true,
			ExitDuration: 220 * time.Millisecond,
			ExitEase:     EaseIn,
		},
		Enter:    pose,
		Exit:     pose,
		HasEnter: true,
		HasExit:  true,
	}
}

// CollapseSpec 返回沿父容器主轴折叠/展开的规格（200ms EaseOut 入 / 160ms EaseIn 出）。
func CollapseSpec() Spec {
	return Spec{
		Transition: ui.Transition{
			Animation:    ui.Animation{Duration: 200 * time.Millisecond, Ease: EaseOut},
			Colors:       true,
			Opacity:      true,
			ExitDuration: 160 * time.Millisecond,
			ExitEase:     EaseIn,
		},
		Enter:    s.Of(s.Collapse(true), s.Opacity(0)),
		Exit:     s.Of(s.Collapse(true), s.Opacity(0)),
		HasEnter: true,
		HasExit:  true,
	}
}

// TagPopSpec 返回标签新增弹入与移除缩隐规格（260ms EaseOvershoot 入 / 160ms EaseIn 出）。
func TagPopSpec() Spec {
	return Spec{
		Transition: ui.Transition{
			Animation:    ui.Animation{Duration: 260 * time.Millisecond, Ease: EaseOvershoot},
			Colors:       true,
			Opacity:      true,
			Pose:         true,
			ExitDuration: 160 * time.Millisecond,
			ExitEase:     EaseIn,
		},
		Enter:    s.Of(s.Scale(0.8), s.Opacity(0)),
		Exit:     s.Of(s.Scale(0.82), s.Opacity(0)),
		HasEnter: true,
		HasExit:  true,
	}
}

// SwitchOvershootAnim 返回 Switch 圆钮专属过冲弹动动画（260ms EaseOvershoot）。
func SwitchOvershootAnim() ui.Animation {
	return ui.Animation{
		Duration: 260 * time.Millisecond,
		Ease:     EaseOvershoot,
	}
}
