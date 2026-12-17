// skin.go 提供宿主通用的声明式皮肤覆写契约（SkinOverride）、色板合成与外圈渐变绘制。
// 本文件仅依赖 mygo/style、mygo/ui，零业务依赖，可供内置换肤工坊与未来外部插件共用。
package theme

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// SkinOverride 描述一套皮肤对 Plume 全站语义色板、圆角与窗口外圈渐变的覆写项。
// 未提供的可选通道保持 zero 值（Alpha==0），由底层默认色板承接。
type SkinOverride struct {
	Key               string
	Dark              bool
	HasBackdrop       bool
	BackdropFrom      s.Color
	BackdropTo        s.Color
	WindowBg          s.Color
	WindowTint        s.Color
	Shell             s.Color
	Sidebar           s.Color
	SidebarSurface    s.Color
	Card              s.Color
	CardHover         s.Color
	Elevated          s.Color
	Input             s.Color
	Float             s.Color
	Line              s.Color
	LineSoft          s.Color
	LineFloat         s.Color
	Ink               s.Color
	InkMuted          s.Color
	InkFaint          s.Color
	Accent            s.Color
	AccentDim         s.Color
	OnAccent          s.Color
	Violet            s.Color
	Ok                s.Color
	Warning           s.Color
	Danger            s.Color
	CodeBg            s.Color
	CodeFg            s.Color
	InlineCodeBg      s.Color
	InlineCodeFg      s.Color
	InlineCodeRing    s.Color
	HasCodeSize       bool
	CodeSize          float32
	HasCodeLineHeight bool
	CodeLineHeight    float32
	HasCodeTracking   bool
	CodeTrackingEm    float32
	HasRadiusBtn      bool
	RadiusBtn         float32
	HasRadiusCard     bool
	RadiusCard        float32
}

func pickColor(override, fallback s.Color) s.Color {
	if override.A > 0 {
		return override
	}
	return fallback
}

// ApplySkin 将 SkinOverride 叠加到基础色板上，产出可直接渲染的稳态 Palette。
func ApplySkin(base Palette, skin SkinOverride) Palette {
	out := base
	out.Dark = skin.Dark
	if skin.Dark {
		out.DarkMix = 1
	} else {
		out.DarkMix = 0
	}
	out.HasSkin = true

	out.WindowBg = pickColor(skin.WindowBg, out.WindowBg)
	out.WindowTint = pickColor(skin.WindowTint, out.WindowBg)
	out.Shell = pickColor(skin.Shell, out.Shell)
	out.Sidebar = pickColor(skin.Sidebar, out.Sidebar)
	if skin.SidebarSurface.A > 0 {
		out.SidebarSurface = skin.SidebarSurface
	} else {
		// 对齐旧版停靠侧栏与主区 6:4 OKLab 混合层次。
		out.SidebarSurface = out.Shell.MixOklab(out.Sidebar, 0.40)
	}
	out.Card = pickColor(skin.Card, out.Card)
	out.CardHover = pickColor(skin.CardHover, out.CardHover)
	out.Elevated = pickColor(skin.Elevated, out.Elevated)
	out.Input = pickColor(skin.Input, out.Input)
	out.Float = pickColor(skin.Float, out.Float)
	out.Line = pickColor(skin.Line, out.Line)
	out.LineSoft = pickColor(skin.LineSoft, out.Line)
	out.LineFloat = pickColor(skin.LineFloat, out.Ink.Alpha(0.12))
	out.Ink = pickColor(skin.Ink, out.Ink)
	out.InkMuted = pickColor(skin.InkMuted, out.InkMuted)
	out.InkFaint = pickColor(skin.InkFaint, out.InkFaint)
	out.Icon = out.Shell.Mix(out.Ink, 0.80)
	out.IconMuted = out.Shell.Mix(out.Ink, 0.64)
	out.Accent = pickColor(skin.Accent, out.Accent)
	out.AccentDim = pickColor(skin.AccentDim, out.AccentDim)
	out.OnAccent = ReadableInk(out.Accent, pickColor(skin.OnAccent, out.OnAccent))
	out.Violet = pickColor(skin.Violet, out.Violet)
	out.Ok = pickColor(skin.Ok, out.Ok)
	out.Warning = pickColor(skin.Warning, out.Warning)
	out.Danger = pickColor(skin.Danger, out.Danger)

	if skin.LineFloat.A == 0 {
		out.LineFloat = out.Ink.Alpha(0.12)
	}
	// 皮肤模式下设置页壳层、导航栏与分组卡片统一跟随皮肤色板，避免浅色皮肤退回默认冷灰白。
	out.SettingsBg = out.Shell
	out.SettingsNav = out.Sidebar
	out.SettingsCard = out.Card
	out.SettingsBorder = out.LineSoft
	out.SettingsCardBorder = out.LineSoft
	out.SettingsNavHover = out.CardHover
	if skin.Dark {
		out.SettingsNavActive = out.CardHover
	} else if out.Shell != out.Sidebar {
		out.SettingsNavActive = out.Shell
	} else if out.Float != out.Sidebar {
		out.SettingsNavActive = out.Float
	} else {
		out.SettingsNavActive = out.CardHover
	}
	if skin.Dark {
		out.BubbleUserBg = out.Shell.Mix(out.Ink, 0.05)
		out.ComposerTray = out.Ink.Alpha(0.06)
	} else {
		out.BubbleUserBg = out.Ink.Alpha(0.05)
		out.ComposerTray = out.Ink.Alpha(0.04)
	}

	out.CodeBg = pickColor(skin.CodeBg, out.Shell.Mix(s.RGB(0, 0, 0), Lerp(0.04, 0.16, out.DarkMix)))
	out.CodeFg = pickColor(skin.CodeFg, out.Ink)
	out.InlineCodeBg = pickColor(skin.InlineCodeBg, out.Ink.Alpha(Lerp(0.05, 0.075, out.DarkMix)))
	out.InlineCodeFg = pickColor(skin.InlineCodeFg, out.Shell.Mix(out.Ink, 0.84))
	out.InlineCodeRing = skin.InlineCodeRing
	if skin.HasCodeSize {
		out.SkinCodeSize = skin.CodeSize
	}
	if skin.HasCodeLineHeight {
		out.SkinCodeLineHeight = skin.CodeLineHeight
	}
	if skin.HasCodeTracking {
		out.SkinCodeTrackingEm = skin.CodeTrackingEm
	}

	if skin.HasBackdrop {
		out.BackdropFrom = skin.BackdropFrom
		out.BackdropTo = skin.BackdropTo
		out.BackdropAlpha = 1
	} else {
		out.BackdropFrom = out.WindowBg
		out.BackdropTo = out.WindowBg
		out.BackdropAlpha = 0
	}

	if skin.HasRadiusBtn {
		out.RBtn = skin.RadiusBtn
		out.RSM = max(float32(2), skin.RadiusBtn*0.75)
		out.RXS = max(float32(2), skin.RadiusBtn*0.5)
	}
	if skin.HasRadiusCard {
		out.RCard = skin.RadiusCard
		out.RDialog = max(skin.RadiusCard*1.28, skin.RadiusCard+4)
		out.RBubble = min(out.RDialog, max(skin.RadiusCard+4, 16))
	}
	if out.RPill <= 0 {
		out.RPill = 999
	}
	if out.RBubble <= 0 {
		out.RBubble = out.RDialog
	}
	return out
}

// DrawWindowBackdrop 在存在外圈渐变底纹（BackdropAlpha > 0）时于窗口根层绘制 160° Oklab 线性渐变。
func (p Palette) DrawWindowBackdrop(painter *ui.Painter, r ui.Rect) {
	if p.BackdropAlpha <= SnapEpsilon {
		return
	}
	painter.FillGradient(r, ui.LinearGradient{
		From:  p.BackdropFrom.Alpha(p.BackdropAlpha),
		To:    p.BackdropTo.Alpha(p.BackdropAlpha),
		Angle: 160,
		Oklab: true,
	}, 0)
}
