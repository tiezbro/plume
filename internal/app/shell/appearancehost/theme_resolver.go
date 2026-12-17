// theme_resolver.go 实现 appearance.ResolvedSkin 到 theme.SkinOverride 的全通道映射及响应式主题解析器构造。
package appearancehost

import (
	s "github.com/egoist/mygo/style"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/appearance"
	"plume/internal/ui/tokens/theme"
)

// BuildThemeSkinOverride 将已通过 L1 校验的 appearance.ResolvedSkin 映射为 L2 渲染所需的 theme.SkinOverride。
func BuildThemeSkinOverride(skin appearance.ResolvedSkin) theme.SkinOverride {
	col := func(key string) s.Color {
		raw, ok := skin.Colors[key]
		if !ok {
			return s.Color{}
		}
		rgba, valid := appearance.ParseHexColor(raw)
		if !valid {
			return s.Color{}
		}
		return s.RGBA(rgba.R, rgba.G, rgba.B, float32(rgba.A)/255)
	}
	ov := theme.SkinOverride{
		Key:            skin.ID,
		Dark:           skin.Base == "dark",
		WindowBg:       col("root"),
		WindowTint:     col("window-tint"),
		Shell:          col("shell"),
		Sidebar:        col("sidebar"),
		SidebarSurface: col("sidebar-surface"),
		Card:           col("card"),
		CardHover:      col("card-hover"),
		Elevated:       col("elevated"),
		Input:          col("input"),
		Float:          col("float"),
		Line:           col("line"),
		LineSoft:       col("line-soft"),
		LineFloat:      col("line-float"),
		Ink:            col("ink"),
		InkMuted:       col("ink-muted"),
		InkFaint:       col("ink-faint"),
		Accent:         col("accent"),
		AccentDim:      col("accent-dim"),
		OnAccent:       col("on-accent"),
		Violet:         col("violet"),
		Ok:             col("ok"),
		Warning:        col("warning"),
		Danger:         col("danger"),
		CodeBg:         col("code-bg"),
		CodeFg:         col("code-fg"),
		InlineCodeBg:   col("inline-code-bg"),
		InlineCodeFg:   col("inline-code-fg"),
		InlineCodeRing: col("inline-code-ring"),
	}
	if skin.CodeSize != nil {
		ov.HasCodeSize = true
		ov.CodeSize = *skin.CodeSize
	}
	if skin.CodeLineHeight != nil {
		ov.HasCodeLineHeight = true
		ov.CodeLineHeight = *skin.CodeLineHeight
	}
	if skin.CodeTrackingEm != nil {
		ov.HasCodeTracking = true
		ov.CodeTrackingEm = *skin.CodeTrackingEm
	}
	if skin.RadiusBtn != nil {
		ov.HasRadiusBtn = true
		ov.RadiusBtn = *skin.RadiusBtn
	}
	if skin.RadiusCard != nil {
		ov.HasRadiusCard = true
		ov.RadiusCard = *skin.RadiusCard
	}
	if skin.BackdropFrom != "" && skin.BackdropTo != "" {
		ov.HasBackdrop = true
		ov.BackdropFrom = theme.ParseHexOr(skin.BackdropFrom, ov.Sidebar)
		ov.BackdropTo = theme.ParseHexOr(skin.BackdropTo, ov.Shell)
	}
	return ov
}

// ThemeTarget 计算当前生效的 MyGo 1.0 主题目标（供 theme.NewResolver 驱动 190ms Oklab 平滑渐变）。
func ThemeTarget(a *state.App, h *Host) theme.Target {
	return themeTarget(a, h, true)
}

func themeTarget(a *state.App, h *Host, watchPrefs bool) theme.Target {
	dark := resolvedDarkTarget(a, h)
	uiFont := ""
	if a != nil {
		if raw := a.Prefs.UiFontStackFor(EffectiveDarkTarget(a, h)); raw != "" {
			uiFont = state.WithHanFallback(raw)
		}
	}
	reduced := false
	if a != nil {
		if watchPrefs {
			reduced = a.WatchReduceMotion()
		} else {
			reduced = a.ReduceMotion()
		}
	}
	var (
		accent   s.Color
		contrast float64
		base     theme.BaseColors
	)
	if a != nil {
		accent = a.Prefs.ResolvedAccentColorFor(dark)
		contrast = a.Prefs.ContrastValueFor(dark)
		base = a.Prefs.CustomBaseColors()
	}
	return theme.Target{
		Dark:     dark,
		Accent:   accent,
		Contrast: contrast,
		Base:     base,
		Skin:     ActiveSkinOverride(a),
		Reduced:  reduced,
		UIFont:   uiFont,
	}
}

// NewThemeResolver 创建订阅 DomainTheme 信号的窗口级响应式主题解析器。
func NewThemeResolver(a *state.App, h *Host) *theme.Resolver {
	return theme.NewResolver(func() theme.Target {
		if a != nil {
			_ = a.Signals.Watch(kit.DomainTheme)
		}
		return ThemeTarget(a, h)
	})
}

// ResolvedThemePalette 计算当前稳态主题调色板快照（适用于无过渡场景与静态渲染）。
func ResolvedThemePalette(a *state.App, h *Host) theme.Palette {
	t := themeTarget(a, h, false)
	var out theme.Palette
	if t.Skin != nil {
		skin := *t.Skin
		if skin.Accent.A == 0 {
			skin.Accent = t.Accent
		}
		out = theme.ApplySkin(theme.Compute(skin.Dark, skin.Accent, t.Contrast), skin)
	} else {
		out = theme.ComputeWithColors(t.Dark, t.Accent, t.Contrast, t.Base)
	}
	out.Reduced = t.Reduced
	return out
}
