// resolve.go 将用户交互动效参数与辅助功能策略统一解析为四域运行时 Profile 与安全过渡规格。
package motion

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Resolve 根据归一化参数与生效中的辅助功能减少动态标志，生成当前窗口的四域运行时 Profile。
// 辅助功能策略（reduced=true）或全局瞬切（Base=PresetInstant）始终拥有最高优先级，跳过普通时长钳位。
func Resolve(raw Parameters, reduced bool) Profile {
	if reduced || raw.Base == PresetInstant {
		return InstantProfile(reduced)
	}
	p := raw.Normalized()
	speed := p.SpeedPercent

	content := resolveContentReveal(p, speed)
	label := resolveLabelReveal(p, speed)
	tabDur := resolveTabDuration(p, speed)
	menu, crisp, dialog, drawer := resolveSurfaces(p, speed)
	feedback := resolveFeedback(p, speed)

	return Profile{
		Reduced:  false,
		Instant:  false,
		Content:  content,
		Label:    label,
		Tab:      tabDur,
		Menu:     menu,
		Crisp:    crisp,
		Dialog:   dialog,
		Drawer:   drawer,
		Feedback: feedback,
	}
}

func resolveContentReveal(p Parameters, speed int) RevealProfile {
	if p.ContentStyle == ContentInstant {
		return RevealProfile{StartAlpha: 1, StartScale: 1, Curve: p.Curve}
	}
	dur := scaleDuration(p.ContentMS, speed, 65, 260)
	alpha := float32(p.StartAlphaPct) / 100.0
	var off float32
	var startScale float32 = 1
	switch p.ContentStyle {
	case ContentShift:
		off = float32(p.OffsetQuarterDIP) * 0.25
	case ContentFocus:
		startScale = 1.0 - float32(p.ScaleBasisPoints)/10000.0
	}
	// 无有效视觉变化时跳过过渡轨道，避免白跑时钟。
	if alpha >= 0.999 && off == 0 && startScale >= 0.9999 {
		return RevealProfile{StartAlpha: 1, StartScale: 1, Curve: p.Curve}
	}
	return RevealProfile{
		Duration:   dur,
		StartAlpha: alpha,
		OffsetDIP:  off,
		StartScale: startScale,
		Curve:      p.Curve,
	}
}

func resolveLabelReveal(p Parameters, speed int) RevealProfile {
	// 标题与面包屑始终保持零位移、零缩放，起手透明度略高于正文保持定位稳定。
	startAlpha := float32(0.90)
	switch p.Base {
	case PresetBreathe:
		startAlpha = 0.84
	case PresetFocus:
		startAlpha = 0.88
	}
	dur := scaleDuration(p.NavigationMS, speed, 50, 180)
	return RevealProfile{
		Duration:   dur,
		StartAlpha: startAlpha,
		OffsetDIP:  0,
		StartScale: 1,
		Curve:      p.Curve,
	}
}

func resolveTabDuration(p Parameters, speed int) time.Duration {
	baseMS := 140
	switch p.Base {
	case PresetBreathe:
		baseMS = 190
	case PresetFocus:
		baseMS = 165
	}
	// 让用户调节的 NavigationMS 按比例微调 Tab 滑块响应速度。
	navDef := Preset(p.Base).NavigationMS
	if navDef > 0 {
		baseMS = int(math.Round(float64(baseMS) * float64(p.NavigationMS) / float64(navDef)))
	}
	return scaleDuration(baseMS, speed, 70, 220)
}

func resolveSurfaces(p Parameters, speed int) (menu, crisp, dialog SurfaceProfile, drawer time.Duration) {
	menuIn, menuOut := 150, 110
	crispIn, crispOut := 105, 75
	dlgIn, dlgOut := 200, 150
	drawerMS := 220
	menuScale := float32(0.985)
	dlgScale := float32(0.980)

	switch p.Base {
	case PresetBreathe:
		menuScale = 0.980
		dlgScale = 0.980
	case PresetFocus:
		menuScale = 0.970
		dlgScale = 0.975
	}
	switch p.SurfaceRhythm {
	case RhythmQuick:
		menuIn, menuOut = 120, 85
		crispIn, crispOut = 85, 65
		dlgIn, dlgOut = 160, 115
		drawerMS = 175
	case RhythmSoft:
		menuIn, menuOut = 175, 125
		crispIn, crispOut = 115, 85
		dlgIn, dlgOut = 225, 165
		drawerMS = 255
	}

	menu = SurfaceProfile{
		Enter:      scaleDuration(menuIn, speed, 90, 200),
		Exit:       scaleDuration(menuOut, speed, 65, 160),
		StartScale: menuScale,
		EndScale:   min(float32(0.992), menuScale+0.01),
	}
	crisp = SurfaceProfile{
		Enter:      scaleDuration(crispIn, speed, 65, 130),
		Exit:       scaleDuration(crispOut, speed, 50, 110),
		StartScale: min(float32(0.99), menuScale+0.005),
		EndScale:   min(float32(0.995), menuScale+0.012),
	}
	dialog = SurfaceProfile{
		Enter:      scaleDuration(dlgIn, speed, 120, 260),
		Exit:       scaleDuration(dlgOut, speed, 80, 180),
		StartScale: dlgScale,
		EndScale:   min(float32(0.99), dlgScale+0.008),
	}
	drawer = scaleDuration(drawerMS, speed, 140, 300)
	return menu, crisp, dialog, drawer
}

func resolveFeedback(p Parameters, speed int) FeedbackProfile {
	switch p.Feedback {
	case FeedbackOff:
		return FeedbackProfile{
			Hover:      0,
			Release:    0,
			PressScale: 1,
			IconMotion: false,
		}
	case FeedbackStandard:
		return FeedbackProfile{
			Hover:      scaleDuration(130, speed, 50, 180),
			Release:    scaleDuration(160, speed, 60, 180),
			PressScale: 0.980,
			IconMotion: true,
		}
	default:
		// FeedbackSubtle（清透与聚焦默认）：保持短促清晰反馈及轻量图标微动效。
		return FeedbackProfile{
			Hover:      scaleDuration(100, speed, 50, 180),
			Release:    scaleDuration(120, speed, 50, 180),
			PressScale: 0.985,
			IconMotion: true,
		}
	}
}

func scaleDuration(baseMS, speedPercent, minMS, maxMS int) time.Duration {
	if baseMS <= 0 {
		return 0
	}
	if speedPercent <= 0 {
		speedPercent = 100
	}
	scaled := int(math.Round(float64(baseMS) * 100.0 / float64(speedPercent)))
	scaled = clampInt(scaled, minMS, maxMS)
	return time.Duration(scaled) * time.Millisecond
}

// OverlayMenuWithProfile 返回按指定 Profile 解析后的零位移菜单开合规格。
func OverlayMenuWithProfile(anchor OverlayAnchor, prof Profile) Spec {
	if prof.Instant || prof.Reduced || prof.Menu.Enter <= 0 {
		return Spec{}
	}
	ox, oy := AnchorOrigin(anchor)
	return Spec{
		Base: s.Origin(ox, oy),
		Transition: ui.Transition{
			Animation:    ui.Animation{Duration: prof.Menu.Enter, Ease: SatinOpen},
			Opacity:      true,
			Pose:         true,
			ExitDuration: prof.Menu.Exit,
			ExitEase:     EaseIn,
		},
		Enter:    s.Of(s.Origin(ox, oy), s.Scale(prof.Menu.StartScale), s.Opacity(0)),
		Exit:     s.Of(s.Origin(ox, oy), s.Scale(prof.Menu.EndScale), s.Opacity(0)),
		HasBase:  true,
		HasEnter: true,
		HasExit:  prof.Menu.Exit > 0,
	}
}

// OverlayMenuCrispWithProfile 返回按指定 Profile 解析后的高频补全菜单开合规格。
func OverlayMenuCrispWithProfile(anchor OverlayAnchor, prof Profile) Spec {
	if prof.Instant || prof.Reduced || prof.Crisp.Enter <= 0 {
		return Spec{}
	}
	ox, oy := AnchorOrigin(anchor)
	return Spec{
		Base: s.Origin(ox, oy),
		Transition: ui.Transition{
			Animation:    ui.Animation{Duration: prof.Crisp.Enter, Ease: SatinOpen},
			Opacity:      true,
			Pose:         true,
			ExitDuration: prof.Crisp.Exit,
			ExitEase:     EaseIn,
		},
		Enter:    s.Of(s.Origin(ox, oy), s.Scale(prof.Crisp.StartScale), s.Opacity(0)),
		Exit:     s.Of(s.Origin(ox, oy), s.Scale(prof.Crisp.EndScale), s.Opacity(0)),
		HasBase:  true,
		HasEnter: true,
		HasExit:  prof.Crisp.Exit > 0,
	}
}

// InteractiveTransitionWithProfile 返回受 Profile 控件反馈档位与主题渐变状态共同约束的安全过渡属性。
func InteractiveTransitionWithProfile(prof Profile, animating, includePose bool) s.Attr {
	if prof.Instant || prof.Reduced || prof.Feedback.Hover <= 0 {
		return ui.Animate(nil)
	}
	sp := Spec{
		Transition: ui.Transition{
			Animation: ui.Animation{Duration: prof.Feedback.Hover, Ease: EaseOut},
			Colors:    true,
			Pose:      includePose && prof.Feedback.PressScale < 0.999,
		},
	}
	return SanitizeSpec(sp, animating)
}
