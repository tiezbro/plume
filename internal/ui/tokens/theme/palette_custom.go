// palette_custom.go 提供可选自定义浅/深背景与前景色（BaseColors）的色板派生与 Oklab 平滑插值支持。
package theme

import s "github.com/egoist/mygo/style"

// BaseColors 描述用户在外观页自定义的浅色/深色背景与前景色；Alpha==0 的通道自动回退 Plume 出厂基底色。
type BaseColors struct {
	LightBg s.Color
	LightFg s.Color
	DarkBg  s.Color
	DarkFg  s.Color
}

// HasCustom 报告是否存在任一非零自定义基底色。
func (b BaseColors) HasCustom() bool {
	return b.LightBg.A > 0 || b.LightFg.A > 0 || b.DarkBg.A > 0 || b.DarkFg.A > 0
}

// ResolvePair 返回指定明暗模式下的最终基底背景色与前景色。
func (b BaseColors) ResolvePair(dark bool) (bg, fg s.Color) {
	if dark {
		bg = s.Hex("#191919")
		fg = s.Hex("#eeeeee")
		if b.DarkBg.A > 0 {
			bg = b.DarkBg
		}
		if b.DarkFg.A > 0 {
			fg = b.DarkFg
		}
		return bg, fg
	}
	bg = s.Hex("#ffffff")
	fg = s.Hex("#262626")
	if b.LightBg.A > 0 {
		bg = b.LightBg
	}
	if b.LightFg.A > 0 {
		fg = b.LightFg
	}
	return bg, fg
}

// ComputeWithColors 在可选自定义浅/深基底色之上计算完整语义色板；base 全零时结果与 Compute 完全一致。
func ComputeWithColors(dark bool, accent s.Color, contrast float64, base BaseColors) Palette {
	if !base.HasCustom() {
		return Compute(dark, accent, contrast)
	}
	if accent.A == 0 {
		accent = s.Hex("#339cff")
	}
	rXS, rSM, rBtn, rCard, rDialog := ComputeRadii()
	k := float32(0.5 + contrast)
	bg, fg := base.ResolvePair(dark)
	if dark {
		// 因为深色下各层级统一向前景提亮以保持对话主区（Shell）最深，所以外圈底色略浅于 Shell。
		windowBg := bg.Mix(fg, 0.03*k)
		sidebarBase := bg.Mix(fg, 0.042*k)
		sidebarSurface := bg.MixOklab(sidebarBase, 0.40)
		floatCol := bg.Mix(fg, 0.10*k)
		cardCol := bg.Mix(fg, 0.03)
		cardHoverCol := fg.Alpha(0.075)
		lineSoftCol := bg.Mix(fg, 0.05*k)
		return Palette{
			Dark:               true,
			DarkMix:            1,
			HasCustomColors:    true,
			WindowBg:           windowBg,
			WindowTint:         windowBg.Alpha(0.76),
			Shell:              bg,
			Sidebar:            sidebarBase,
			SidebarSurface:     sidebarSurface,
			Card:               cardCol,
			CardHover:          cardHoverCol,
			Elevated:           fg.Alpha(0.15),
			Input:              bg.Mix(fg, 0.035*k),
			Float:              floatCol,
			Line:               bg.Mix(fg, 0.075*k),
			LineSoft:           lineSoftCol,
			LineFloat:          fg.Alpha(0.10),
			SettingsBg:         bg,
			SettingsNav:        sidebarBase,
			SettingsNavActive:  cardHoverCol,
			SettingsNavHover:   cardHoverCol,
			SettingsCard:       cardCol,
			SettingsBorder:     lineSoftCol,
			SettingsCardBorder: lineSoftCol,
			Ink:                fg,
			InkMuted:           bg.Mix(fg, 0.72),
			InkFaint:           bg.Mix(fg, 0.56),
			Icon:               bg.Mix(fg, 0.80),
			IconMuted:          bg.Mix(fg, 0.64),
			Accent:             accent,
			AccentDim:          accent.Alpha(0.14),
			OnAccent:           ReadableInk(accent, s.Color{}),
			Violet:             s.Hex("#b18cf5"),
			Ok:                 s.Hex("#3ecf8e"),
			Warning:            s.Hex("#fbbf24"),
			Danger:             s.Hex("#f2555a"),
			BubbleUserBg:       bg.Mix(fg, 0.03),
			ComposerTray:       fg.Alpha(0.05),
			CodeBg:             bg.Mix(s.RGB(0, 0, 0), 0.18),
			CodeFg:             fg,
			InlineCodeBg:       fg.Alpha(0.075),
			InlineCodeFg:       bg.Mix(fg, 0.84),
			BackdropFrom:       bg,
			BackdropTo:         bg,
			RXS:                rXS,
			RSM:                rSM,
			RBtn:               rBtn,
			RCard:              rCard,
			RDialog:            rDialog,
			RBubble:            rDialog,
			RPill:              999,
		}
	}

	windowBg := bg.Mix(fg, 0.03*k*0.6)
	sidebarBase := bg.Mix(fg, 0.042*k*0.45)
	sidebarSurface := bg.MixOklab(sidebarBase, 0.40)
	inputBg := bg
	floatBg := bg
	if base.LightBg.A == 0 {
		inputBg = s.Hex("#ffffff")
		floatBg = s.Hex("#ffffff")
	}
	cardCol := bg.Mix(fg, 0.06*k*0.45)
	cardHoverCol := fg.Alpha(0.05)
	lineSoftCol := bg.Mix(fg, 0.05*k*1.7)
	settingsBg := s.RGB(250, 251, 252)
	settingsNav := s.RGB(243, 244, 247)
	settingsNavActive := s.RGB(255, 255, 255)
	settingsNavHover := s.RGBA(15, 23, 42, 0.04)
	settingsCard := s.RGB(255, 255, 255)
	settingsBorder := s.RGBA(15, 23, 42, 0.08)
	settingsCardBorder := s.RGBA(15, 23, 42, 0.055)
	// 仅在浅色模式本身存在自定义基底色时覆盖默认浅色设置表面，避免只改深色时误影响浅色视觉。
	if base.LightBg.A > 0 || base.LightFg.A > 0 {
		settingsBg = bg
		settingsNav = sidebarBase
		settingsNavActive = bg
		settingsNavHover = cardHoverCol
		settingsCard = cardCol
		settingsBorder = lineSoftCol
		settingsCardBorder = lineSoftCol
	}
	return Palette{
		Dark:               false,
		DarkMix:            0,
		HasCustomColors:    true,
		WindowBg:           windowBg,
		WindowTint:         bg.Alpha(0.80),
		Shell:              bg,
		Sidebar:            sidebarBase,
		SidebarSurface:     sidebarSurface,
		Card:               cardCol,
		CardHover:          cardHoverCol,
		Elevated:           fg.Alpha(0.10),
		Input:              inputBg,
		Float:              floatBg,
		Line:               bg.Mix(fg, 0.075*k*1.7),
		LineSoft:           lineSoftCol,
		LineFloat:          fg.Alpha(0.10),
		SettingsBg:         settingsBg,
		SettingsNav:        settingsNav,
		SettingsNavActive:  settingsNavActive,
		SettingsNavHover:   settingsNavHover,
		SettingsCard:       settingsCard,
		SettingsBorder:     settingsBorder,
		SettingsCardBorder: settingsCardBorder,
		Ink:                fg,
		InkMuted:           bg.Mix(fg, 0.72),
		InkFaint:           bg.Mix(fg, 0.54),
		Icon:               bg.Mix(fg, 0.80),
		IconMuted:          bg.Mix(fg, 0.64),
		Accent:             accent,
		AccentDim:          accent.Alpha(0.10),
		OnAccent:           ReadableInk(accent, s.Color{}),
		Violet:             s.Hex("#b18cf5"),
		Ok:                 s.Hex("#3ecf8e"),
		Warning:            s.Hex("#d97706"),
		Danger:             s.Hex("#c92a30"),
		BubbleUserBg:       fg.Alpha(0.05),
		ComposerTray:       fg.Alpha(0.03),
		CodeBg:             bg.Mix(s.RGB(0, 0, 0), 0.04),
		CodeFg:             fg,
		InlineCodeBg:       fg.Alpha(0.05),
		InlineCodeFg:       bg.Mix(fg, 0.84),
		BackdropFrom:       bg,
		BackdropTo:         bg,
		RXS:                rXS,
		RSM:                rSM,
		RBtn:               rBtn,
		RCard:              rCard,
		RDialog:            rDialog,
		RBubble:            rDialog,
		RPill:              999,
	}
}
