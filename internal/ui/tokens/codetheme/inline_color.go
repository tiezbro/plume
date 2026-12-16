// inline_color.go 实现行内代码三模式（跟界面/跟代码主题/自定义）配色解析与 WCAG AA 对比度自动字色算法。
package codetheme

import (
	"fmt"
	"math"
	"strconv"

	"github.com/egoist/mygo/style"

	"plume/internal/ui/tokens/theme"
)

const (
	// InlineModeApp 表示行内代码跟随界面语义色。
	InlineModeApp = "app"
	// InlineModeSyntax 表示行内代码跟随所选代码高亮主题。
	InlineModeSyntax = "syntax"
	// InlineModeCustom 表示行内代码使用自定义浅/深色配置。
	InlineModeCustom = "custom"

	// DefaultInlineLightBg 是自定义模式下浅色行内代码默认背景色。
	DefaultInlineLightBg = "#F5F5F6"
	// DefaultInlineLightFg 是自定义模式下浅色行内代码默认前景色。
	DefaultInlineLightFg = "#3B3B40"
	// DefaultInlineDarkBg 是自定义模式下深色行内代码默认背景色。
	DefaultInlineDarkBg = "#232325"
	// DefaultInlineDarkFg 是自定义模式下深色行内代码默认前景色。
	DefaultInlineDarkFg = "#D4D4D8"
)

type inlineRGBColor struct {
	r, g, b int
}

type inlineHSLColor struct {
	h, s, l float64
}

// ReadableInk 保留底色色相并分别向深浅两头迭代，挑选满足 WCAG AA（>=4.5）且对比度更高的可读字色。
func ReadableInk(background string) string {
	rgb, ok := parseHexRGB(background)
	if !ok {
		return "#1A1C1F"
	}
	hsl := rgbToHSL(rgb)
	deep := settleReadableInk(rgb, inlineHSLColor{h: hsl.h, s: min(hsl.s*1.6, 0.85), l: 0.12}, -0.03)
	pale := settleReadableInk(rgb, inlineHSLColor{h: hsl.h, s: min(hsl.s*0.9, 0.35), l: 0.93}, 0.03)
	if contrastRatio(rgb, deep) >= contrastRatio(rgb, pale) {
		return formatHexRGB(deep)
	}
	return formatHexRGB(pale)
}

func parseHexRGB(hex string) (inlineRGBColor, bool) {
	norm, ok := theme.CanonicalHex(hex)
	if !ok {
		return inlineRGBColor{}, false
	}
	v, err := strconv.ParseUint(norm[1:], 16, 32)
	if err != nil {
		return inlineRGBColor{}, false
	}
	return inlineRGBColor{
		r: int((v >> 16) & 0xff),
		g: int((v >> 8) & 0xff),
		b: int(v & 0xff),
	}, true
}

func formatHexRGB(c inlineRGBColor) string {
	clamp := func(v int) int { return min(255, max(0, v)) }
	return fmt.Sprintf("#%02X%02X%02X", clamp(c.r), clamp(c.g), clamp(c.b))
}

func settleReadableInk(bg inlineRGBColor, from inlineHSLColor, step float64) inlineRGBColor {
	ink := hslToRGB(from)
	for l := from.l; contrastRatio(bg, ink) < 4.5 && l > 0 && l < 1; {
		l = min(1, max(0, l+step))
		ink = hslToRGB(inlineHSLColor{h: from.h, s: from.s, l: l})
	}
	return ink
}

func contrastRatio(a, b inlineRGBColor) float64 {
	la := relativeLuminance(a)
	lb := relativeLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func relativeLuminance(c inlineRGBColor) float64 {
	ch := func(v int) float64 {
		x := float64(v) / 255.0
		if x <= 0.03928 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(c.r) + 0.7152*ch(c.g) + 0.0722*ch(c.b)
}

func rgbToHSL(c inlineRGBColor) inlineHSLColor {
	r := float64(c.r) / 255.0
	g := float64(c.g) / 255.0
	b := float64(c.b) / 255.0
	hi := max(r, max(g, b))
	lo := min(r, min(g, b))
	l := (hi + lo) / 2.0
	delta := hi - lo
	if delta == 0 {
		return inlineHSLColor{0, 0, l}
	}
	s := delta / (1.0 - math.Abs(2.0*l-1.0))
	var h float64
	switch hi {
	case r:
		h = 60.0 * math.Mod((g-b)/delta, 6.0)
	case g:
		h = 60.0 * ((b-r)/delta + 2.0)
	default:
		h = 60.0 * ((r-g)/delta + 4.0)
	}
	h = math.Mod(h+360.0, 360.0)
	return inlineHSLColor{h, s, l}
}

func hslToRGB(hsl inlineHSLColor) inlineRGBColor {
	c := (1.0 - math.Abs(2.0*hsl.l-1.0)) * hsl.s
	x := c * (1.0 - math.Abs(math.Mod(hsl.h/60.0, 2.0)-1.0))
	m := hsl.l - c/2.0
	var r, g, b float64
	switch {
	case hsl.h < 60:
		r, g, b = c, x, 0
	case hsl.h < 120:
		r, g, b = x, c, 0
	case hsl.h < 180:
		r, g, b = 0, c, x
	case hsl.h < 240:
		r, g, b = 0, x, c
	case hsl.h < 300:
		r, g, b = x, 0, c
	default:
		r, g, b = c, 0, x
	}
	return inlineRGBColor{
		r: int(math.Round((r + m) * 255.0)),
		g: int(math.Round((g + m) * 255.0)),
		b: int(math.Round((b + m) * 255.0)),
	}
}

// ContrastRatioHex 计算两个十六进制色值之间的 WCAG 相对亮度对比度。
func ContrastRatioHex(bgHex, fgHex string) (float64, bool) {
	bg, ok1 := parseHexRGB(bgHex)
	fg, ok2 := parseHexRGB(fgHex)
	if !ok1 || !ok2 {
		return 0, false
	}
	return contrastRatio(bg, fg), true
}

// InlineSpec 描述行内代码配色偏好，供 Markdown 主题缓存键与渲染共用。
type InlineSpec struct {
	Mode    string
	LightBg string
	LightFg string
	DarkBg  string
	DarkFg  string
}

// ResolveInlineColors 按当前明暗混合度与行内代码模式计算最终底色与字色。
func ResolveInlineColors(p theme.Palette, fallbackCodeBg style.Color, lightSpec, darkSpec Spec, inline InlineSpec) (bg, fg style.Color) {
	switch inline.Mode {
	case InlineModeSyntax:
		lBaseBg, dBaseBg := p.InlineCodeBg, p.InlineCodeBg
		if !lBaseBg.IsSet() || lBaseBg.A == 0 {
			lBaseBg = p.Ink.Alpha(0.05)
		}
		if !dBaseBg.IsSet() || dBaseBg.A == 0 {
			dBaseBg = p.Ink.Alpha(0.075)
		}
		fallbackFg := p.InlineCodeFg
		if !fallbackFg.IsSet() || fallbackFg.A == 0 {
			fallbackFg = p.Shell.Mix(p.Ink, 0.84)
		}
		lBaseFg, dBaseFg := fallbackFg, fallbackFg
		lBg, dBg := lBaseBg, dBaseBg
		if !lightSpec.Inherit {
			lBaseBg = style.Hex(lightSpec.Background)
			lBaseFg = style.Hex(lightSpec.Foreground)
			lBg = lBaseBg.Mix(lBaseFg, 0.045)
		}
		if !darkSpec.Inherit {
			dBaseBg = style.Hex(darkSpec.Background)
			dBaseFg = style.Hex(darkSpec.Foreground)
			dBg = dBaseBg.Mix(dBaseFg, 0.06)
		}
		return MixColor(lBg, dBg, p.DarkMix), MixColor(lBaseFg, dBaseFg, p.DarkMix)
	case InlineModeCustom:
		lBg := style.Hex(inline.LightBg)
		lFg := style.Hex(inline.LightFg)
		dBg := style.Hex(inline.DarkBg)
		dFg := style.Hex(inline.DarkFg)
		return MixColor(lBg, dBg, p.DarkMix), MixColor(lFg, dFg, p.DarkMix)
	default:
		bg = p.InlineCodeBg
		if !bg.IsSet() || bg.A == 0 {
			bg = p.Ink.Alpha(theme.Lerp(0.05, 0.075, p.DarkMix))
		}
		fg = p.InlineCodeFg
		if !fg.IsSet() || fg.A == 0 {
			fg = p.Shell.Mix(p.Ink, 0.84)
		}
		return bg, fg
	}
}
