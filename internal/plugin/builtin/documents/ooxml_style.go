// ooxml_style.go 提供 Word 与 PPT 共用的 OOXML 主题色板解析、颜色明暗修饰计算与安全 CSS 属性格式化工具。
package documents

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"math"
	"strconv"
	"strings"
)

type ooxmlThemeColors struct {
	colors map[string]string
}

var defaultThemeColors = map[string]string{
	"dk1":      "000000",
	"lt1":      "FFFFFF",
	"dk2":      "44546A",
	"lt2":      "E7E6E6",
	"accent1":  "4472C4",
	"accent2":  "ED7D31",
	"accent3":  "A5A5A5",
	"accent4":  "FFC000",
	"accent5":  "5B9BD5",
	"accent6":  "70AD47",
	"hlink":    "0563C1",
	"folhlink": "954F72",
}

var wordHighlightColors = map[string]string{
	"yellow":      "#FFFF00",
	"green":       "#00FF00",
	"cyan":        "#00FFFF",
	"magenta":     "#FF00FF",
	"blue":        "#0000FF",
	"red":         "#FF0000",
	"darkblue":    "#000080",
	"darkcyan":    "#008080",
	"darkgreen":   "#008000",
	"darkmagenta": "#800080",
	"darkred":     "#800000",
	"darkyellow":  "#808000",
	"darkgray":    "#808080",
	"lightgray":   "#C0C0C0",
	"black":       "#000000",
	"white":       "#FFFFFF",
}

func newDefaultThemeColors() ooxmlThemeColors {
	m := make(map[string]string, len(defaultThemeColors))
	for k, v := range defaultThemeColors {
		m[k] = v
	}
	return ooxmlThemeColors{colors: m}
}

func parseOOXMLThemeColors(za *zipArchive, themePath string) ooxmlThemeColors {
	th := newDefaultThemeColors()
	if za == nil || themePath == "" {
		return th
	}
	data, err := za.readEntry(themePath, 1024*1024)
	if err != nil {
		return th
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	inScheme := false
	curSlot := ""
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "clrScheme":
				inScheme = true
			case "dk1", "lt1", "dk2", "lt2", "accent1", "accent2", "accent3", "accent4", "accent5", "accent6", "hlink", "folHlink":
				if inScheme {
					curSlot = strings.ToLower(t.Name.Local)
				}
			case "srgbClr":
				if inScheme && curSlot != "" {
					if hex := normalizeHexRGB(attrVal(t.Attr, "val")); hex != "" {
						th.colors[curSlot] = hex
					}
				}
			case "sysClr":
				if inScheme && curSlot != "" {
					if hex := normalizeHexRGB(attrVal(t.Attr, "lastClr")); hex != "" {
						th.colors[curSlot] = hex
					}
				}
			}
		case xml.EndElement:
			if t.Name.Local == "clrScheme" {
				inScheme = false
				curSlot = ""
			} else if inScheme && strings.EqualFold(t.Name.Local, curSlot) {
				curSlot = ""
			}
		}
	}
	return th
}

func (th ooxmlThemeColors) resolve(name string, clrMap map[string]string) string {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		return ""
	}
	if mapped, ok := clrMap[key]; ok && mapped != "" {
		key = strings.ToLower(mapped)
	}
	switch key {
	case "bg1", "background1", "light1":
		key = "lt1"
	case "tx1", "text1", "dark1":
		key = "dk1"
	case "bg2", "background2", "light2":
		key = "lt2"
	case "tx2", "text2", "dark2":
		key = "dk2"
	case "followedhyperlink":
		key = "folhlink"
	case "hyperlink":
		key = "hlink"
	}
	if hex, ok := th.colors[key]; ok {
		return hex
	}
	if hex, ok := defaultThemeColors[key]; ok {
		return hex
	}
	return ""
}

// normalizeHexRGB 严格校验并归一化 6 位十六进制 RGB 字符串（不含 #），拒绝任意非十六进制输入防 CSS 注入。
func normalizeHexRGB(raw string) string {
	s := strings.TrimSpace(strings.TrimPrefix(raw, "#"))
	if len(s) != 6 {
		return ""
	}
	for i := 0; i < 6; i++ {
		c := s[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return ""
		}
	}
	return strings.ToUpper(s)
}

func hexToRGB(hex string) (r, g, b uint8, ok bool) {
	norm := normalizeHexRGB(hex)
	if norm == "" {
		return 0, 0, 0, false
	}
	rv, err1 := strconv.ParseUint(norm[0:2], 16, 8)
	gv, err2 := strconv.ParseUint(norm[2:4], 16, 8)
	bv, err3 := strconv.ParseUint(norm[4:6], 16, 8)
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, 0, 0, false
	}
	return uint8(rv), uint8(gv), uint8(bv), true
}

func formatHexRGB(r, g, b uint8) string {
	return fmt.Sprintf("#%02X%02X%02X", r, g, b)
}

// applyWordTintShade 按 WordprocessingML 规范应用 0..255 十六进制 themeTint 或 themeShade。
func applyWordTintShade(baseHex, tintHex, shadeHex string) string {
	r, g, b, ok := hexToRGB(baseHex)
	if !ok {
		return ""
	}
	rf, gf, bf := float64(r), float64(g), float64(b)
	if t := strings.TrimSpace(tintHex); t != "" {
		if v, err := strconv.ParseUint(t, 16, 8); err == nil {
			f := float64(v) / 255.0
			rf = rf*f + 255.0*(1.0-f)
			gf = gf*f + 255.0*(1.0-f)
			bf = bf*f + 255.0*(1.0-f)
		}
	}
	if sh := strings.TrimSpace(shadeHex); sh != "" {
		if v, err := strconv.ParseUint(sh, 16, 8); err == nil {
			f := float64(v) / 255.0
			rf *= f
			gf *= f
			bf *= f
		}
	}
	return formatHexRGB(clampByte(rf), clampByte(gf), clampByte(bf))
}

type colorModSpec struct {
	hasTint, hasShade     bool
	hasLumMod, hasLumOff  bool
	hasAlpha              bool
	tint, shade           float64
	lumMod, lumOff, alpha float64
}

// formatDrawingColor 将 DrawingML 基准色与 tint/shade/lumMod/lumOff/alpha 修饰合成安全 CSS 颜色。
func formatDrawingColor(baseHex string, mod colorModSpec) string {
	r, g, b, ok := hexToRGB(baseHex)
	if !ok {
		return ""
	}
	rf, gf, bf := float64(r)/255.0, float64(g)/255.0, float64(b)/255.0
	if mod.hasTint {
		f := clampUnit(mod.tint)
		rf = rf*f + (1.0 - f)
		gf = gf*f + (1.0 - f)
		bf = bf*f + (1.0 - f)
	}
	if mod.hasShade {
		f := clampUnit(mod.shade)
		rf *= f
		gf *= f
		bf *= f
	}
	if mod.hasLumMod || mod.hasLumOff {
		h, s, l := rgbToHSL(rf, gf, bf)
		if mod.hasLumMod {
			l *= mod.lumMod
		}
		if mod.hasLumOff {
			l += mod.lumOff
		}
		rf, gf, bf = hslToRGB(h, s, clampUnit(l))
	}
	rb, gb, bb := clampByte(rf*255.0), clampByte(gf*255.0), clampByte(bf*255.0)
	if mod.hasAlpha && mod.alpha < 0.995 {
		a := clampUnit(mod.alpha)
		return fmt.Sprintf("rgba(%d,%d,%d,%.3f)", rb, gb, bb, a)
	}
	return formatHexRGB(rb, gb, bb)
}

func parseDrawingPercent(raw string) (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil {
		return 0, false
	}
	return v / 100000.0, true
}

func rgbToHSL(r, g, b float64) (h, s, l float64) {
	maxV := math.Max(r, math.Max(g, b))
	minV := math.Min(r, math.Min(g, b))
	l = (maxV + minV) / 2.0
	if maxV == minV {
		return 0, 0, l
	}
	d := maxV - minV
	if l > 0.5 {
		s = d / (2.0 - maxV - minV)
	} else {
		s = d / (maxV + minV)
	}
	switch maxV {
	case r:
		h = (g - b) / d
		if g < b {
			h += 6.0
		}
	case g:
		h = (b-r)/d + 2.0
	default:
		h = (r-g)/d + 4.0
	}
	h /= 6.0
	return h, s, l
}

func hslToRGB(h, s, l float64) (r, g, b float64) {
	if s == 0 {
		return l, l, l
	}
	var q float64
	if l < 0.5 {
		q = l * (1.0 + s)
	} else {
		q = l + s - l*s
	}
	p := 2.0*l - q
	return hueToRGB(p, q, h+1.0/3.0), hueToRGB(p, q, h), hueToRGB(p, q, h-1.0/3.0)
}

func hueToRGB(p, q, t float64) float64 {
	if t < 0 {
		t += 1
	}
	if t > 1 {
		t -= 1
	}
	switch {
	case t < 1.0/6.0:
		return p + (q-p)*6.0*t
	case t < 0.5:
		return q
	case t < 2.0/3.0:
		return p + (q-p)*(2.0/3.0-t)*6.0
	default:
		return p
	}
}

func clampUnit(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func clampByte(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(math.Round(v))
}

func clampFloat(v, minV, maxV float64) float64 {
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}

// sanitizeCSSFontName 过滤掉引号、分号、括号等可能逃逸 CSS 属性值的字符，仅保留安全字体名。
func sanitizeCSSFontName(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 80 {
		return ""
	}
	if strings.HasPrefix(s, "+") {
		// 跳过 DrawingML 占位字体标记（如 +mn-lt / +mj-ea）。
		return ""
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '_':
			b.WriteRune(r)
		case r >= 0x4E00 && r <= 0x9FFF:
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

func mapWordAlignCSS(val string) string {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "center":
		return "center"
	case "right", "end":
		return "right"
	case "both", "distribute":
		return "justify"
	case "left", "start":
		return "left"
	default:
		return ""
	}
}

func mapDrawingAlignCSS(val string) string {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "ctr":
		return "center"
	case "r":
		return "right"
	case "just", "dist":
		return "justify"
	case "l":
		return "left"
	default:
		return ""
	}
}

func mapWordHighlightCSS(val string) string {
	return wordHighlightColors[strings.ToLower(strings.TrimSpace(val))]
}

func parseIntAttr(attrs []xml.Attr, local string) (int, bool) {
	raw := strings.TrimSpace(attrVal(attrs, local))
	if raw == "" {
		return 0, false
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return 0, false
	}
	return v, true
}

func parseInt64Attr(attrs []xml.Attr, local string) (int64, bool) {
	raw := strings.TrimSpace(attrVal(attrs, local))
	if raw == "" {
		return 0, false
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func isColorDark(cssHex string) bool {
	r, g, b, ok := hexToRGB(cssHex)
	if !ok {
		return false
	}
	// WCAG 感知亮度阈值，用于深色背景幻灯片自动切换浅色默认前景色。
	lum := (0.299*float64(r) + 0.587*float64(g) + 0.114*float64(b)) / 255.0
	return lum < 0.45
}

func formatListOrdinal(numFmt string, n int) string {
	switch strings.ToLower(strings.TrimSpace(numFmt)) {
	case "lowerletter", "alphalcperiod", "alphalcparenr", "alphalcparenboth":
		return string(rune('a' + (n-1)%26))
	case "upperletter", "alphaucperiod", "alphaucparenr", "alphaucparenboth":
		return string(rune('A' + (n-1)%26))
	case "lowerroman", "romanlcperiod", "romanlcparenr":
		return strings.ToLower(toSimpleRoman(n))
	case "upperroman", "romanucperiod", "romanucparenr":
		return toSimpleRoman(n)
	default:
		return fmt.Sprintf("%d", n)
	}
}

func toSimpleRoman(n int) string {
	if n <= 0 || n >= 4000 {
		return fmt.Sprintf("%d", n)
	}
	vals := []int{1000, 900, 500, 400, 100, 90, 50, 40, 10, 9, 5, 4, 1}
	syms := []string{"M", "CM", "D", "CD", "C", "XC", "L", "XL", "X", "IX", "V", "IV", "I"}
	var b strings.Builder
	for i, v := range vals {
		for n >= v {
			b.WriteString(syms[i])
			n -= v
		}
	}
	return b.String()
}
