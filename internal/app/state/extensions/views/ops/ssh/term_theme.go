// term_theme.go 提供 ops/ssh 视图包共用的响应式本地化读取、字节格式化、安全文件名校验与主题色辅助。
package ssh

import (
	"fmt"
	"math"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/tokens/theme"
)

func liveMessages(c *ui.Context) locales.Messages {
	if c != nil {
		return locales.In(c.Locale())
	}
	return locales.In("zh-Hans")
}

func peekMessages(c *ui.Context) locales.Messages {
	if c != nil {
		return locales.In(ui.Untrack(c.Locale))
	}
	return locales.In("zh-Hans")
}

func quantizedDarkMix(mix float32) float32 {
	clamped := min(float32(1), max(float32(0), mix))
	return float32(math.Round(float64(clamped)*20)) / 20
}

func toggleTone(active bool) action.ButtonTone {
	if active {
		return action.ToneSecondary
	}
	return action.ToneOutline
}

func ensureScroll(dst **ui.ScrollState) *ui.ScrollState {
	if *dst == nil {
		*dst = ui.NewScrollState()
	}
	return *dst
}

func formatBytes(b uint64) string {
	switch {
	case b >= 1<<30:
		return fmt.Sprintf("%.1fG", float64(b)/(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%.1fM", float64(b)/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.1fK", float64(b)/(1<<10))
	default:
		return fmt.Sprintf("%dB", b)
	}
}

func formatSignedBytes(b int64) string {
	if b <= 0 {
		return "0B"
	}
	return formatBytes(uint64(b))
}

// isSafeEntryName 严格校验 SFTP 原位改名的单个条目名，
// 拒绝空串、"."、".."、路径分隔符（"/"、"\\"）与控制字符，防路径穿越。
func isSafeEntryName(name string) bool {
	if name == "" || name == "." || name == ".." || len(name) > 255 {
		return false
	}
	if strings.ContainsAny(name, `/\`) {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// isHostKeyMismatchError 判断连接失败原文是否属于远端主机公钥指纹变更/不匹配告警。
func isHostKeyMismatchError(msg string) bool {
	low := strings.ToLower(strings.TrimSpace(msg))
	if low == "" {
		return false
	}
	return strings.Contains(low, "host key") ||
		strings.Contains(low, "fingerprint") ||
		strings.Contains(low, "key mismatch") ||
		strings.Contains(low, "known_hosts") ||
		strings.Contains(msg, "指纹") ||
		strings.Contains(msg, "公钥")
}

// TerminalPaletteColors 描述按当前主题色板与连续 DarkMix 派生的 16 色原生终端配色。
type TerminalPaletteColors struct {
	Background s.Color
	Foreground s.Color
	Cursor     s.Color
	CursorText s.Color
	Selection  s.Color
	Palette    [16]s.Color
}

// BuildTerminalPaletteColors 按 theme.Reader() 与连续 DarkMix 派生 16 色终端配色，供宿主壳层零重建同步终端色板。
func BuildTerminalPaletteColors(r ui.Reader[theme.Palette]) TerminalPaletteColors {
	p := r.Peek()
	mix := quantizedDarkMix(p.DarkMix)
	cyan := theme.AccentBlue.MixOklab(theme.AccentEmerald, 0.50)
	bright := func(c s.Color) s.Color { return c.MixOklab(p.Ink, theme.Lerp(0.14, 0.22, mix)) }
	return TerminalPaletteColors{
		Background: p.Shell,
		Foreground: p.Ink,
		Cursor:     p.Ink,
		CursorText: p.Shell,
		Selection:  p.Ink.Alpha(theme.Lerp(0.12, 0.16, mix)),
		Palette: [16]s.Color{
			p.Shell.MixOklab(p.Ink, 0.22), p.Danger, p.Ok, p.Warning,
			theme.AccentBlue, theme.AccentViolet, cyan, p.InkMuted,
			p.InkFaint, bright(p.Danger), bright(p.Ok), bright(p.Warning),
			bright(theme.AccentBlue), bright(theme.AccentViolet), bright(cyan), p.Ink,
		},
	}
}

func themeInk(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
}

func themeMuted(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
}

func themeFaint(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
}

func themeDanger(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })
}

func themeLineSoft(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })
}
