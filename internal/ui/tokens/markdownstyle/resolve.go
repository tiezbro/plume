// resolve.go 实现参数归一化派生的 Profile、按 DarkMix 连续插值的行内/代码块表面色合成、暖底去冷灰与对比度保护。
package markdownstyle

import (
	"math"

	s "github.com/egoist/mygo/style"

	"plume/internal/ui/tokens/theme"
)

// InlineSurface 描述行内代码在指定色板与排版方案下解析后的最终绘制参数。
type InlineSurface struct {
	Background     s.Color
	Foreground     s.Color
	HideBackground bool
	PaddingX       float32
	Radius         float32
	RadiusExplicit bool
	Margin         float32
	InheritBold    bool
	// OutlineHint 标记当前为「细描边」风格；MyGo ui.Span 暂不支持 inline border，
	// 此处保留低噪声微轮廓底色与可选 RingColor，严禁粗暴混黑发脏。
	OutlineHint bool
	RingColor   s.Color
}

// CodeSurface 描述多行代码块容器在指定色板与排版方案下解析后的背景、边框与顶栏表面色。
type CodeSurface struct {
	Background    s.Color
	Border        s.Color
	BorderWidth   float32
	HeaderBg      s.Color
	HeaderDivider s.Color
}

// Resolve 将参数集归一化并派生为可直接供渲染层缓存消费的运行时 Profile。
func Resolve(params Parameters) Profile {
	n := params.Normalized()
	return Profile{
		Params:         n,
		LineHeight:     float32(n.LineHeightPct) / 100.0,
		BlockSpacing:   float32(n.BlockSpacingPct) / 100.0,
		ItemSpacing:    float32(n.ItemSpacingPct) / 100.0,
		ListIndent:     float32(n.ListIndentPct) / 100.0,
		LetterSpacing:  float32(n.LetterSpacingBp) / 1000.0,
		InlineSize:     float32(n.InlineSizePct) / 100.0,
		InlinePaddingX: float32(n.InlinePaddingX),
		InlineRadius:   float32(n.InlineRadius),
		InlineMargin:   float32(n.InlineMarginBp) / 100.0,
		InlineTint:     float32(n.InlineTintPct) / 100.0,
		CodeRadius:     float32(n.CodeRadius),
		CodePadding:    float32(n.CodePadding),
		HeadingGap:     float32(n.HeadingGapPct) / 100.0,
		QuoteBarWidth:  float32(n.QuoteBarWidth),
	}
}

// SoftenSkinInlineBg 收敛皮肤下偏重或纯中性冷灰的行内代码底色，避免叠在暖色/彩色画布上显脏发灰。
// targetLightAlpha 为浅色模式目标最大浓度（0 表示保持极轻默认上限 0.06）。
func SoftenSkinInlineBg(p theme.Palette, bg s.Color, targetLightAlpha float32) s.Color {
	if targetLightAlpha <= 0 {
		targetLightAlpha = 0.06
	}
	maxAlpha := theme.Lerp(targetLightAlpha, min(float32(0.18), targetLightAlpha*1.45), p.DarkMix)
	inkTint := p.Ink.Alpha(maxAlpha)
	if !bg.IsSet() || bg.A == 0 {
		return inkTint
	}
	isNeutral := bg.R == bg.G && bg.G == bg.B
	canvasTinted := p.Ink.R != p.Ink.G || p.Ink.G != p.Ink.B
	if bg.A < 255 {
		curAlpha := float32(bg.A) / 255.0
		alpha := min(curAlpha, maxAlpha)
		if isNeutral && canvasTinted {
			return p.Ink.Alpha(alpha)
		}
		return s.RGBA(bg.R, bg.G, bg.B, alpha)
	}
	// 不透明底色按目标浓度柔化融入画布；暖色画布上的中性灰改取前景同色系避免冷灰补丁。
	base := bg
	if isNeutral && canvasTinted {
		base = p.Ink
	}
	mixRatio := min(float32(0.55), max(maxAlpha*2.6, theme.Lerp(0.16, 0.28, p.DarkMix)))
	return p.Shell.Mix(base, mixRatio)
}

// ResolveInlineSurface 结合色板、排版方案与基础行内配色计算最终行内代码绘制参数，并执行合成后 >= 4.5:1 对比度保护。
func ResolveInlineSurface(p theme.Palette, prof Profile, baseBg, baseFg s.Color, followApp bool) InlineSurface {
	n := prof.Params
	d := p.DarkMix
	fg := baseFg
	if !fg.IsSet() || fg.A == 0 {
		fg = p.Shell.Mix(p.Ink, theme.Lerp(0.84, 0.88, d))
	}
	out := InlineSurface{
		Foreground:     fg,
		PaddingX:       prof.InlinePaddingX,
		Radius:         prof.InlineRadius,
		RadiusExplicit: true,
		Margin:         prof.InlineMargin,
		InheritBold:    n.InlineInheritBold,
	}
	if n.InlineStyle == InlineNone {
		out.HideBackground = true
		out.Background = s.Color{}
		out.PaddingX = 0
		out.Radius = 0
		out.Foreground = EnsureContrast(fg, p.Shell, p.Ink, 4.5)
		return out
	}

	lightAlpha := prof.InlineTint
	if n.InlineStyle == InlinePill && lightAlpha > 0 {
		// 柔胶囊略微圆润，未显式拉大圆角/内边距时仍尊重用户滑块，仅做极轻微饱和度兜底。
		lightAlpha = min(float32(0.14), lightAlpha)
	}
	effAlpha := theme.Lerp(lightAlpha, min(float32(0.19), lightAlpha*1.45), d)

	var bg s.Color
	switch {
	case followApp && p.HasSkin:
		bg = SoftenSkinInlineBg(p, baseBg, max(lightAlpha, 0.001))
		if lightAlpha == 0 {
			bg = s.Color{}
		}
	case followApp:
		if effAlpha > 0 {
			bg = p.Ink.Alpha(effAlpha)
		}
	default:
		bg = baseBg
		if p.HasSkin && bg.IsSet() && bg.A > 0 && lightAlpha > 0 {
			// 非跟随界面色（syntax/custom）仍保留原色相，仅做对比度保护与极重暖底防脏。
			if bg.A < 255 {
				bg = s.RGBA(bg.R, bg.G, bg.B, min(float32(bg.A)/255.0, max(effAlpha, 0.14)))
			}
		}
	}

	if n.InlineStyle == InlineOutline {
		// MyGo ui.Span 当前仅支持 Background/Padding/Radius/Margin，不支持 inline border；
		// 此处不粗暴混黑底色，而是使用极轻低噪声轮廓色（优先皮肤 inline-code-ring）微幅抬升边界辨识度。
		out.OutlineHint = true
		ring := p.InlineCodeRing
		if !ring.IsSet() || ring.A == 0 {
			ring = p.Ink.Alpha(theme.Lerp(0.14, 0.20, d))
		}
		out.RingColor = ring
		if !bg.IsSet() || bg.A == 0 {
			bg = p.Ink.Alpha(theme.Lerp(0.032, 0.055, d))
		} else {
			bg = compositeOver(p.Shell, bg).Mix(ringBaseColor(ring, p.Ink), theme.Lerp(0.022, 0.036, d))
		}
	}

	if !bg.IsSet() || bg.A == 0 {
		out.HideBackground = true
		out.Background = s.Color{}
		out.Foreground = EnsureContrast(fg, p.Shell, p.Ink, 4.5)
		return out
	}

	out.Background = bg
	compBg := compositeOver(p.Shell, bg)
	out.Foreground = EnsureContrast(fg, compBg, p.Ink, 4.5)
	return out
}

// ResolveCompactInlineSurface 为更新日志等紧凑只读场景提供无硬编码重灰底的行内代码表面色。
func ResolveCompactInlineSurface(p theme.Palette) InlineSurface {
	prof := Reader().Get()
	baseBg := p.InlineCodeBg
	baseFg := p.InlineCodeFg
	if !baseFg.IsSet() || baseFg.A == 0 {
		baseFg = p.Ink
	}
	return ResolveInlineSurface(p, prof, baseBg, baseFg, true)
}

// ResolveCodeSurface 根据色板与排版方案解析多行代码块的背景、边框与顶栏表面色。
func ResolveCodeSurface(p theme.Palette, prof Profile, baseBg, codeInk s.Color) CodeSurface {
	n := prof.Params
	d := p.DarkMix
	if !codeInk.IsSet() || codeInk.A == 0 {
		codeInk = p.Ink
	}
	bg := baseBg
	if !bg.IsSet() || bg.A == 0 {
		bg = p.Shell.Mix(p.Ink, theme.Lerp(0.03, 0.06, d))
	}
	switch n.CodeSurface {
	case SurfaceBlend:
		bg = p.Shell.Mix(bg, theme.Lerp(0.50, 0.58, d))
	case SurfaceDistinct:
		bg = bg.Mix(p.Ink, theme.Lerp(0.03, 0.045, d))
	}

	var borderW float32 = 1
	var borderAlpha float32 = theme.Lerp(0.08, 0.11, d)
	switch n.CodeBorder {
	case BorderNone:
		borderW = 0
		borderAlpha = 0
	case BorderStandard:
		borderAlpha = theme.Lerp(0.15, 0.19, d)
	}
	if n.CodeStyle == CodeBorderless && n.CodeBorder == BorderSubtle {
		borderW = 0
		borderAlpha = 0
	}
	border := s.Color{}
	if borderW > 0 {
		border = codeInk.Alpha(borderAlpha)
	}

	headerAlpha := theme.Lerp(0.024, 0.038, d)
	if n.CodeStyle == CodeTerminal {
		headerAlpha = theme.Lerp(0.045, 0.072, d)
	}
	headerBg := codeInk.Alpha(headerAlpha)
	divider := codeInk.Alpha(theme.Lerp(0.07, 0.10, d))
	if n.CodeStyle == CodeBorderless {
		headerBg = s.Color{}
		divider = codeInk.Alpha(theme.Lerp(0.05, 0.075, d))
	}
	return CodeSurface{
		Background:    bg,
		Border:        border,
		BorderWidth:   borderW,
		HeaderBg:      headerBg,
		HeaderDivider: divider,
	}
}

// HeadingSizesPx 返回给定缩放档位下 H1–H6 的相对字号（基于 14px 基准）。
func HeadingSizesPx(scale HeadingScale) [6]float32 {
	switch scale {
	case HeadingSubtle:
		return [6]float32{18, 16, 14.75, 14, 14, 14}
	case HeadingProminent:
		return [6]float32{22, 19, 16.5, 15, 14.25, 14}
	default:
		return [6]float32{20, 17.5, 15.5, 14.5, 14, 14}
	}
}

// TableCellPaddingEm 返回表格单元格的 (padX, padY) 内边距（单位 em）。
func TableCellPaddingEm(density TableDensity) [2]float32 {
	switch density {
	case TableCompact:
		return [2]float32{0.68, 0.36}
	case TableRelaxed:
		return [2]float32{1.18, 0.72}
	default:
		return [2]float32{1.0, 0.57}
	}
}

// RuleColor 返回按强弱档位解析后的分割线颜色；Hidden 返回零值色。
func RuleColor(p theme.Palette, strength RuleStrength) s.Color {
	switch strength {
	case RuleHidden:
		return s.Color{}
	case RuleStandard:
		return p.Ink.Alpha(theme.Lerp(0.18, 0.24, p.DarkMix))
	default:
		return p.LineSoft
	}
}

// EnsureContrast 确保前景色 fg 在不透明背景 bg 上满足目标 WCAG 相对亮度对比度 minRatio；
// 若不足，先向 fallbackInk（通常为 p.Ink）拉近，仍不足则向纯黑或纯白高对比端收敛。
func EnsureContrast(fg, bg, fallbackInk s.Color, minRatio float64) s.Color {
	if minRatio <= 1 {
		return fg
	}
	compFg := compositeOver(bg, fg)
	if ContrastRatio(compFg, bg) >= minRatio {
		return fg
	}
	target := fallbackInk
	if !target.IsSet() || target.A == 0 {
		target = s.RGB(0, 0, 0)
	}
	target = compositeOver(bg, target)
	if ContrastRatio(target, bg) < minRatio {
		black := s.RGB(0, 0, 0)
		white := s.RGB(255, 255, 255)
		if ContrastRatio(black, bg) >= ContrastRatio(white, bg) {
			target = black
		} else {
			target = white
		}
	}
	lo, hi := float32(0), float32(1)
	best := target
	for range 10 {
		mid := (lo + hi) * 0.5
		cand := compFg.Mix(target, mid)
		if ContrastRatio(cand, bg) >= minRatio {
			best = cand
			hi = mid
		} else {
			lo = mid
		}
	}
	return best
}

// ContrastRatio 计算两种 sRGB 颜色的 WCAG 2.1 相对亮度对比度（假定调用方已完成透明合成）。
func ContrastRatio(a, b s.Color) float64 {
	la := relativeLuminance(a)
	lb := relativeLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// CompositeOver 将前景色 fg 按 sRGB Alpha 合成在不透明底色 bg 之上。
func CompositeOver(bg, fg s.Color) s.Color {
	return compositeOver(bg, fg)
}

func compositeOver(bg, fg s.Color) s.Color {
	if !fg.IsSet() || fg.A == 0 {
		return s.RGB(bg.R, bg.G, bg.B)
	}
	if fg.A == 255 {
		return fg
	}
	a := float64(fg.A) / 255.0
	inv := 1.0 - a
	ch := func(fv, bv uint8) uint8 {
		v := math.Round(float64(fv)*a + float64(bv)*inv)
		if v < 0 {
			return 0
		}
		if v > 255 {
			return 255
		}
		return uint8(v)
	}
	return s.RGB(ch(fg.R, bg.R), ch(fg.G, bg.G), ch(fg.B, bg.B))
}

func ringBaseColor(ring, fallback s.Color) s.Color {
	if ring.IsSet() && ring.A > 0 {
		return s.RGB(ring.R, ring.G, ring.B)
	}
	return s.RGB(fallback.R, fallback.G, fallback.B)
}

func relativeLuminance(c s.Color) float64 {
	ch := func(v uint8) float64 {
		x := float64(v) / 255.0
		if x <= 0.03928 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(c.R) + 0.7152*ch(c.G) + 0.0722*ch(c.B)
}
