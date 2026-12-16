// resolve.go 将一套皮肤的 12 基础色和可选 tokens 覆写求值为最终语义色与圆角表（对齐 palette.ts）。
package skinstudio

import (
	"math"
	"strconv"
	"strings"
)

func evalColorMix(inner string, resolver func(string) (RGBA, bool), depth int) (RGBA, bool) {
	args, ok := splitTopLevel(strings.TrimSpace(inner), ',')
	if !ok || len(args) != 3 {
		return RGBA{}, false
	}
	parseStop := func(stop string) (RGBA, float64, bool, bool) {
		if c, ok := parseCSSColorDepth(stop, resolver, depth); ok {
			return c, 0, false, true
		}
		parts, ok := splitTopLevel(stop, ' ')
		if !ok || len(parts) != 2 {
			return RGBA{}, 0, false, false
		}
		if rePercentage.MatchString(parts[1]) {
			pct, err := strconv.ParseFloat(strings.TrimSuffix(parts[1], "%"), 64)
			c, cok := parseCSSColorDepth(parts[0], resolver, depth)
			return c, pct / 100.0, true, err == nil && cok
		}
		if rePercentage.MatchString(parts[0]) {
			pct, err := strconv.ParseFloat(strings.TrimSuffix(parts[0], "%"), 64)
			c, cok := parseCSSColorDepth(parts[1], resolver, depth)
			return c, pct / 100.0, true, err == nil && cok
		}
		return RGBA{}, 0, false, false
	}

	c1, p1, has1, ok1 := parseStop(args[1])
	c2, p2, has2, ok2 := parseStop(args[2])
	if !ok1 || !ok2 {
		return RGBA{}, false
	}
	switch {
	case !has1 && !has2:
		p1, p2 = 0.5, 0.5
	case has1 && !has2:
		p2 = 1 - p1
	case !has1 && has2:
		p1 = 1 - p2
	}
	sum := p1 + p2
	if sum <= 0 {
		return RGBA{0, 0, 0, 0}, true
	}
	alphaMult := 1.0
	if sum < 1 {
		alphaMult = sum
	}
	w1 := p1 / sum
	w2 := p2 / sum

	// CSS Color 5 color-mix 预乘 Alpha sRGB 混合。
	a1, a2 := float64(c1.A), float64(c2.A)
	outA := a1*w1 + a2*w2
	if outA <= 1e-6 {
		return RGBA{0, 0, 0, 0}, true
	}
	mixChan := func(v1, v2 uint8) uint8 {
		pre := (float64(v1)*a1*w1 + float64(v2)*a2*w2) / outA
		return uint8(math.Round(clamp01(pre/255.0) * 255.0))
	}
	return RGBA{
		R: mixChan(c1.R, c2.R),
		G: mixChan(c1.G, c2.G),
		B: mixChan(c1.B, c2.B),
		A: clampAlpha(outA * alphaMult),
	}, true
}

// ParsePxValue 解析形如 "14px" 或 "0" 的像素数值。
func ParsePxValue(raw string) (float32, bool) {
	v := strings.TrimSpace(raw)
	if v == "0" {
		return 0, true
	}
	if !strings.HasSuffix(v, "px") {
		return 0, false
	}
	f, err := strconv.ParseFloat(strings.TrimSuffix(v, "px"), 64)
	if err != nil {
		return 0, false
	}
	return float32(f), true
}

// ResolvedTokens 是单套皮肤完成 12 色映射与细粒度 tokens 覆写求值后的最终语义色、圆角与代码排版集合。
type ResolvedTokens struct {
	Colors            map[string]RGBA
	HasRadiusBtn      bool
	RadiusBtn         float32
	HasRadiusPan      bool
	RadiusPanel       float32
	HasCodeSize       bool
	CodeSize          float32
	HasCodeLineHeight bool
	CodeLineHeight    float32
	HasCodeTracking   bool
	CodeTrackingEm    float32
}

// ResolveSkinTokens 将皮肤的 12 基础色和可选 tokens 覆写完整映射并求值为语义色表。
func ResolveSkinTokens(skin Skin) ResolvedTokens {
	c := skin.Colors
	onAccent := "#000000"
	if Contrast(c.Accent, "#FFFFFF") >= Contrast(c.Accent, "#000000") {
		onAccent = "#FFFFFF"
	}
	raw := map[string]string{
		"root":        c.BgRoot,
		"window-tint": c.BgRoot,
		"bg":          c.BgMain,
		"shell":       c.BgMain,
		"sidebar":     c.BgSidebar,
		"card":        c.BgElevated,
		"input":       c.BgElevated,
		"float":       c.BgElevated,
		"card-hover":  c.BgHover,
		"elevated":    c.BgActive,
		"fg":          c.TextPrimary,
		"ink":         c.TextPrimary,
		"code-fg":     c.TextPrimary,
		"ink-muted":   c.TextSecondary,
		"ink-faint":   c.TextTertiary,
		"accent":      c.Accent,
		"accent-dim":  c.AccentDim,
		"on-accent":   onAccent,
		"line":        c.Border,
		"line-soft":   c.Border,
	}
	for k, v := range skin.Tokens {
		raw[k] = v
	}

	resolved := make(map[string]RGBA, len(raw))
	visiting := make(map[string]bool)
	var resolveKey func(key string) (RGBA, bool)
	resolveKey = func(key string) (RGBA, bool) {
		if col, ok := resolved[key]; ok {
			return col, true
		}
		if visiting[key] {
			return RGBA{}, false
		}
		expr, ok := raw[key]
		if !ok {
			return RGBA{}, false
		}
		visiting[key] = true
		col, ok := ParseCSSColor(expr, resolveKey)
		delete(visiting, key)
		if ok {
			resolved[key] = col
		}
		return col, ok
	}
	for k := range raw {
		if _, isColor := colorTokenSet[k]; isColor {
			resolveKey(k)
		}
	}

	out := ResolvedTokens{Colors: resolved}
	if r, ok := raw["radius-field"]; ok {
		if px, ok := ParsePxValue(r); ok && px >= 2 && px <= 20 {
			out.HasRadiusBtn = true
			out.RadiusBtn = px
		}
	}
	if r, ok := raw["radius-panel"]; ok {
		if px, ok := ParsePxValue(r); ok && px >= 4 && px <= 24 {
			out.HasRadiusPan = true
			out.RadiusPanel = px
		}
	}
	if cs, ok := raw["code-size"]; ok {
		if px, ok := ParsePxValue(cs); ok && px >= 10 && px <= 20 {
			out.HasCodeSize = true
			out.CodeSize = px
		}
	}
	if lh, ok := raw["code-line-height"]; ok {
		if v, err := strconv.ParseFloat(strings.TrimSpace(lh), 64); err == nil && v >= 1.0 && v <= 3.0 {
			out.HasCodeLineHeight = true
			out.CodeLineHeight = float32(v)
		}
	}
	if tr, ok := raw["code-tracking"]; ok {
		tv := strings.TrimSpace(tr)
		if tv == "0" {
			out.HasCodeTracking = true
			out.CodeTrackingEm = 0
		} else if strings.HasSuffix(tv, "em") {
			if v, err := strconv.ParseFloat(strings.TrimSuffix(tv, "em"), 64); err == nil && v >= -0.05 && v <= 0.20 {
				out.HasCodeTracking = true
				out.CodeTrackingEm = float32(v)
			}
		} else if px, ok := ParsePxValue(tv); ok {
			base := float32(13)
			if out.HasCodeSize && out.CodeSize > 0 {
				base = out.CodeSize
			}
			em := px / base
			if em >= -0.05 && em <= 0.20 {
				out.HasCodeTracking = true
				out.CodeTrackingEm = em
			}
		}
	}
	return out
}
