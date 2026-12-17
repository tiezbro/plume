// validate.go 提供外观底座的全通道色值白名单校验、半透明 alpha 合成与 WCAG 2.1 文字对比度统一校验。
package appearance

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"plume/internal/core/appearance/background"
)

// 全部允许出现在 ResolvedSkin.Colors 中的语义色通道（与 theme.SkinOverride 一一对应）。
var allowedColorKeys = map[string]bool{
	"root":             true,
	"window-tint":      true,
	"shell":            true,
	"sidebar":          true,
	"sidebar-surface":  true,
	"card":             true,
	"card-hover":       true,
	"elevated":         true,
	"input":            true,
	"float":            true,
	"line":             true,
	"line-soft":        true,
	"line-float":       true,
	"ink":              true,
	"ink-muted":        true,
	"ink-faint":        true,
	"accent":           true,
	"accent-dim":       true,
	"on-accent":        true,
	"violet":           true,
	"ok":               true,
	"warning":          true,
	"danger":           true,
	"code-bg":          true,
	"code-fg":          true,
	"inline-code-bg":   true,
	"inline-code-fg":   true,
	"inline-code-ring": true,
}

// 核心 10 个底色与文本通道强制要求不透明 #RRGGBB，防止透明文字或透明主画布绕过对比度校验。
var requiredOpaqueColorKeys = []string{
	"root",
	"shell",
	"sidebar",
	"card",
	"ink",
	"ink-muted",
	"ink-faint",
	"accent",
	"accent-dim",
	"line",
}

// ParseHexColor 解析 #RGB、#RGBA、#RRGGBB 或 #RRGGBBAA 为规范 RGBA。
func ParseHexColor(raw string) (RGBA, bool) {
	s := strings.TrimSpace(raw)
	if len(s) == 0 || s[0] != '#' {
		return RGBA{}, false
	}
	hex := s[1:]
	switch len(hex) {
	case 3:
		r, ok1 := parseHexNibble(hex[0])
		g, ok2 := parseHexNibble(hex[1])
		b, ok3 := parseHexNibble(hex[2])
		if !ok1 || !ok2 || !ok3 {
			return RGBA{}, false
		}
		return RGBA{R: r * 17, G: g * 17, B: b * 17, A: 255}, true
	case 4:
		r, ok1 := parseHexNibble(hex[0])
		g, ok2 := parseHexNibble(hex[1])
		b, ok3 := parseHexNibble(hex[2])
		a, ok4 := parseHexNibble(hex[3])
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return RGBA{}, false
		}
		return RGBA{R: r * 17, G: g * 17, B: b * 17, A: a * 17}, true
	case 6:
		r, ok1 := parseHexByte(hex[0:2])
		g, ok2 := parseHexByte(hex[2:4])
		b, ok3 := parseHexByte(hex[4:6])
		if !ok1 || !ok2 || !ok3 {
			return RGBA{}, false
		}
		return RGBA{R: r, G: g, B: b, A: 255}, true
	case 8:
		r, ok1 := parseHexByte(hex[0:2])
		g, ok2 := parseHexByte(hex[2:4])
		b, ok3 := parseHexByte(hex[4:6])
		a, ok4 := parseHexByte(hex[6:8])
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return RGBA{}, false
		}
		return RGBA{R: r, G: g, B: b, A: a}, true
	default:
		return RGBA{}, false
	}
}

func parseHexNibble(ch byte) (uint8, bool) {
	switch {
	case ch >= '0' && ch <= '9':
		return ch - '0', true
	case ch >= 'a' && ch <= 'f':
		return ch - 'a' + 10, true
	case ch >= 'A' && ch <= 'F':
		return ch - 'A' + 10, true
	default:
		return 0, false
	}
}

func parseHexByte(two string) (uint8, bool) {
	v, err := strconv.ParseUint(two, 16, 8)
	if err != nil {
		return 0, false
	}
	return uint8(v), true
}

// FormatHex 将 RGBA 规范化为大写 #RRGGBB（全不透明）或 #RRGGBBAA。
func FormatHex(c RGBA) string {
	if c.A == 255 {
		return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B)
	}
	return fmt.Sprintf("#%02X%02X%02X%02X", c.R, c.G, c.B, c.A)
}

// CompositeOver 将前景半透明色 fg 按标准 sRGB source-over 合成到不透明底色 bg 上。
func CompositeOver(fg, bg RGBA) RGBA {
	if fg.A == 255 {
		return fg
	}
	if fg.A == 0 {
		return RGBA{R: bg.R, G: bg.G, B: bg.B, A: 255}
	}
	a := float64(fg.A) / 255.0
	inv := 1.0 - a
	blend := func(fc, bc uint8) uint8 {
		return uint8(math.Round(float64(fc)*a + float64(bc)*inv))
	}
	return RGBA{
		R: blend(fg.R, bg.R),
		G: blend(fg.G, bg.G),
		B: blend(fg.B, bg.B),
		A: 255,
	}
}

// ContrastRGBA 计算两个不透明 sRGB 颜色间的 WCAG 2.1 对比度（1.0–21.0）。
func ContrastRGBA(first, second RGBA) float64 {
	a := relativeLuminanceRGBA(first)
	b := relativeLuminanceRGBA(second)
	hi, lo := a, b
	if b > a {
		hi, lo = b, a
	}
	return (hi + 0.05) / (lo + 0.05)
}

// ContrastHex 计算两个 hex 颜色之间的 WCAG 2.1 对比度。
func ContrastHex(first, second string) float64 {
	c1, ok1 := ParseHexColor(first)
	c2, ok2 := ParseHexColor(second)
	if !ok1 || !ok2 {
		return 1
	}
	return ContrastRGBA(c1, c2)
}

func relativeLuminanceRGBA(c RGBA) float64 {
	lin := func(v uint8) float64 {
		f := float64(v) / 255.0
		if f <= 0.04045 {
			return f / 12.92
		}
		return math.Pow((f+0.055)/1.055, 2.4)
	}
	return lin(c.R)*0.2126 + lin(c.G)*0.7152 + lin(c.B)*0.0722
}

// ValidateResolvedSkin 对已解析皮肤执行统一的白名单、圆角、背景与合成后 WCAG 2.1 对比度校验。
func ValidateResolvedSkin(in ResolvedSkin) (ResolvedSkin, error) {
	id := strings.TrimSpace(in.ID)
	if id == "" || len(id) > 160 {
		return ResolvedSkin{}, newCodeError(ErrInvalidSkin, fmt.Errorf("invalid skin id %q", in.ID))
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len([]rune(name)) > 80 {
		return ResolvedSkin{}, newCodeError(ErrInvalidName, nil)
	}
	if in.Base != "light" && in.Base != "dark" {
		return ResolvedSkin{}, newCodeError(ErrInvalidBase, nil)
	}
	if len(in.Colors) == 0 {
		return ResolvedSkin{}, newCodeError(ErrInvalidColors, fmt.Errorf("colors map is empty"))
	}

	parsed := make(map[string]RGBA, len(in.Colors))
	normColors := make(map[string]string, len(in.Colors))
	for k, raw := range in.Colors {
		if !allowedColorKeys[k] {
			return ResolvedSkin{}, newCodeError(ErrInvalidColors, fmt.Errorf("unsupported color key %q", k))
		}
		rgba, ok := ParseHexColor(raw)
		if !ok {
			return ResolvedSkin{}, newCodeError(ErrInvalidColors, fmt.Errorf("invalid hex color %q for %q", raw, k))
		}
		parsed[k] = rgba
		normColors[k] = FormatHex(rgba)
	}
	for _, req := range requiredOpaqueColorKeys {
		rgba, ok := parsed[req]
		if !ok {
			return ResolvedSkin{}, newCodeError(ErrInvalidColors, fmt.Errorf("missing required color %q", req))
		}
		if rgba.A != 255 {
			return ResolvedSkin{}, newCodeError(ErrInvalidColors, fmt.Errorf("core color %q must be opaque", req))
		}
	}

	var bdFrom, bdTo string
	var bdColors []RGBA
	if strings.TrimSpace(in.BackdropFrom) != "" || strings.TrimSpace(in.BackdropTo) != "" {
		c1, ok1 := ParseHexColor(in.BackdropFrom)
		c2, ok2 := ParseHexColor(in.BackdropTo)
		if !ok1 || !ok2 || c1.A != 255 || c2.A != 255 {
			return ResolvedSkin{}, newCodeError(ErrInvalidBackdrop, nil)
		}
		bdFrom, bdTo = FormatHex(c1), FormatHex(c2)
		bdColors = append(bdColors, c1, c2)
	}

	var rBtn, rCard *float32
	if in.RadiusBtn != nil {
		v := *in.RadiusBtn
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) || v < 2 || v > 20 {
			return ResolvedSkin{}, newCodeError(ErrInvalidRadius, fmt.Errorf("radiusBtn %v out of [2..20]", v))
		}
		cp := v
		rBtn = &cp
	}
	if in.RadiusCard != nil {
		v := *in.RadiusCard
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) || v < 4 || v > 24 {
			return ResolvedSkin{}, newCodeError(ErrInvalidRadius, fmt.Errorf("radiusCard %v out of [4..24]", v))
		}
		cp := v
		rCard = &cp
	}

	var codeSize, codeLineH, codeTrack *float32
	if in.CodeSize != nil {
		v := *in.CodeSize
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) || v < 10 || v > 20 {
			return ResolvedSkin{}, newCodeError(ErrInvalidSkin, fmt.Errorf("codeSize %v out of [10..20]", v))
		}
		cp := v
		codeSize = &cp
	}
	if in.CodeLineHeight != nil {
		v := *in.CodeLineHeight
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) || v < 1.0 || v > 3.0 {
			return ResolvedSkin{}, newCodeError(ErrInvalidSkin, fmt.Errorf("codeLineHeight %v out of [1.0..3.0]", v))
		}
		cp := v
		codeLineH = &cp
	}
	if in.CodeTrackingEm != nil {
		v := *in.CodeTrackingEm
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) || v < -0.05 || v > 0.20 {
			return ResolvedSkin{}, newCodeError(ErrInvalidSkin, fmt.Errorf("codeTrackingEm %v out of [-0.05..0.20]", v))
		}
		cp := v
		codeTrack = &cp
	}

	var motionSug *MotionSuggestion
	if in.Motion != nil && in.Motion.Valid() {
		motionSug = in.Motion.Clone()
	}

	var markdownSug *MarkdownSuggestion
	if in.Markdown != nil {
		if !in.Markdown.Valid() {
			return ResolvedSkin{}, newCodeError(ErrInvalidMarkdown, nil)
		}
		markdownSug = in.Markdown.Clone()
	}

	var skinBG *background.SkinBackground
	if in.Background != nil {
		validatedBG, err := background.ValidateSkinBackground(in.Background)
		if err != nil {
			return ResolvedSkin{}, newCodeError(ErrInvalidBackground, err)
		}
		skinBG = validatedBG
	}

	// 核验主/次/弱文字在 6 大表面及可选外圈渐变上的真实合成对比度，半透明交互层按合成到 shell/card 的最终色计算。
	shellCol := parsed["shell"]
	cardCol := parsed["card"]
	surfaces := []RGBA{
		parsed["root"],
		shellCol,
		parsed["sidebar"],
		cardCol,
	}
	if ch, ok := parsed["card-hover"]; ok {
		surfaces = append(surfaces, CompositeOver(ch, cardCol))
	}
	if el, ok := parsed["elevated"]; ok {
		surfaces = append(surfaces, CompositeOver(el, shellCol))
	}
	surfaces = append(surfaces, bdColors...)

	ink := parsed["ink"]
	inkMuted := parsed["ink-muted"]
	inkFaint := parsed["ink-faint"]
	for _, bg := range surfaces {
		if ContrastRGBA(ink, bg) < 4.5 || ContrastRGBA(inkMuted, bg) < 4.5 || ContrastRGBA(inkFaint, bg) < 3.0 {
			return ResolvedSkin{}, newCodeError(ErrLowContrast, nil)
		}
	}
	if !checkCodeColorContrast(parsed, shellCol, ink) {
		return ResolvedSkin{}, newCodeError(ErrLowContrast, nil)
	}

	return ResolvedSkin{
		ID:             id,
		Name:           name,
		Base:           in.Base,
		PluginID:       strings.TrimSpace(in.PluginID),
		ManifestSkinID: strings.TrimSpace(in.ManifestSkinID),
		Colors:         normColors,
		BackdropFrom:   bdFrom,
		BackdropTo:     bdTo,
		RadiusBtn:      rBtn,
		RadiusCard:     rCard,
		CodeSize:       codeSize,
		CodeLineHeight: codeLineH,
		CodeTrackingEm: codeTrack,
		Motion:         motionSug,
		Markdown:       markdownSug,
		Background:     skinBG,
	}, nil
}

// checkCodeColorContrast 校验显式声明的代码块与行内代码色值在主画布合成后的对比度（>= 4.5:1）。
func checkCodeColorContrast(parsed map[string]RGBA, shellCol, ink RGBA) bool {
	inlineBg, hasInlineBg := parsed["inline-code-bg"]
	inlineFg, hasInlineFg := parsed["inline-code-fg"]
	if hasInlineBg || hasInlineFg {
		bg := shellCol
		if hasInlineBg {
			bg = CompositeOver(inlineBg, shellCol)
		}
		fg := ink
		if hasInlineFg {
			fg = inlineFg
		}
		if ContrastRGBA(CompositeOver(fg, bg), bg) < 4.5 {
			return false
		}
	}
	codeBg, hasCodeBg := parsed["code-bg"]
	codeFg, hasCodeFg := parsed["code-fg"]
	if hasCodeBg || hasCodeFg {
		bg := shellCol
		if hasCodeBg {
			bg = CompositeOver(codeBg, shellCol)
		}
		fg := ink
		if hasCodeFg {
			fg = codeFg
		}
		if ContrastRGBA(CompositeOver(fg, bg), bg) < 4.5 {
			return false
		}
	}
	return true
}
