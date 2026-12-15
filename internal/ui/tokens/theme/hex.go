// hex.go 提供十六进制色值规范化、RGB 转 Hex 与亮度自适应对比前景色纯函数。
package theme

import (
	"fmt"
	"math"
	"strings"

	s "github.com/egoist/mygo/style"
)

// 默认浅色/深色主题背景与前景色规范 Hex 常量（唯一事实源，供偏好设置、色板推导与外观预设复用）。
const (
	DefaultLightBgHex = "#FFFFFF"
	DefaultLightFgHex = "#262626"
	DefaultDarkBgHex  = "#191919"
	DefaultDarkFgHex  = "#EEEEEE"
)

// CanonicalHex 将 #RGB / #RRGGBB（可省前导 #）规范化为大写 #RRGGBB；无法解析时返回 false。
func CanonicalHex(text string) (string, bool) {
	raw := strings.TrimSpace(text)
	raw = strings.TrimPrefix(raw, "#")
	if len(raw) != 3 && len(raw) != 6 {
		return "", false
	}
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			return "", false
		}
	}
	if len(raw) == 3 {
		raw = string([]byte{raw[0], raw[0], raw[1], raw[1], raw[2], raw[2]})
	}
	return "#" + strings.ToUpper(raw), true
}

// ColorToHex 将不透明 style.Color 格式化为大写 #RRGGBB 字符串。
func ColorToHex(col s.Color) string {
	return fmt.Sprintf("#%02X%02X%02X", col.R, col.G, col.B)
}

// ParseHex 解析规范化后的十六进制颜色字符串；非法时返回零值与 false。
func ParseHex(raw string) (s.Color, bool) {
	norm, ok := CanonicalHex(raw)
	if !ok {
		return s.Color{}, false
	}
	return s.Hex(norm), true
}

// ParseHexOr 解析十六进制颜色字符串，若非法则回退为 fallback。
func ParseHexOr(raw string, fallback s.Color) s.Color {
	if col, ok := ParseHex(raw); ok {
		return col
	}
	return fallback
}

// RelativeLuminance 按 WCAG 的 sRGB 线性化公式计算不透明色的相对亮度。
func RelativeLuminance(col s.Color) float64 {
	linear := func(v uint8) float64 {
		x := float64(v) / 255
		if x <= 0.04045 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*linear(col.R) + 0.7152*linear(col.G) + 0.0722*linear(col.B)
}

// ContrastRatio 返回两个不透明色按 WCAG 定义的对比度。
func ContrastRatio(a, b s.Color) float64 {
	x, y := RelativeLuminance(a), RelativeLuminance(b)
	return (max(x, y) + 0.05) / (min(x, y) + 0.05)
}

// ReadableInk 优先保留达到 4.5∶1 的皮肤前景，否则从黑白两色中选择对比度较高者。
func ReadableInk(background, preferred s.Color) s.Color {
	if preferred.A == 255 && ContrastRatio(background, preferred) >= 4.5 {
		return preferred
	}
	black, white := s.RGB(0, 0, 0), s.RGB(255, 255, 255)
	if ContrastRatio(background, black) >= ContrastRatio(background, white) {
		return black
	}
	return white
}

// GlyphInk 返回状态圆盘图形（对勾、感叹号）的笔画色：白色对比达到 3∶1 即取白，否则退回黑。
// 与 ReadableInk 的 4.5∶1 严格黑白择优分开：Ok/Danger 中深色底盘上黑色的数值对比更高，
// 直接套用会在「彩盘亮勾」设计上画出暗勾，故此处固定偏好白色。
func GlyphInk(background s.Color) s.Color {
	if ContrastRatio(background, s.RGB(255, 255, 255)) >= 3 {
		return s.RGB(255, 255, 255)
	}
	return s.RGB(0, 0, 0)
}

// ContrastingHexInk 根据色块的 WCAG 相对亮度选择可读前景色。
func ContrastingHexInk(hex string) s.Color {
	col, ok := ParseHex(hex)
	if !ok {
		return s.Hex("#1a1c1f")
	}
	return ReadableInk(col, s.Hex("#1a1c1f"))
}
