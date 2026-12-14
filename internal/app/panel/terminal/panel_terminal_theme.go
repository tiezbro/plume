// panel_terminal_theme.go 维护终端浅/深色板、Oklab 连续插值主题与 SetTheme/SetFont 外观同步。
package terminal

import (
	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/ui/tokens/theme"
)

// plumeTerminalTheme 返回对齐 Plume 浅/深色板的终端主题，底色与 16 色 ANSI 槽统一取自 tokens/theme 令牌源。
func plumeTerminalTheme(dark bool) *terminal.Theme {
	tp := theme.TerminalLightPalette
	if dark {
		tp = theme.TerminalDarkPalette
	}
	return &terminal.Theme{
		Background: tp.Background,
		Foreground: tp.Foreground,
		Cursor:     tp.Foreground,
		CursorText: tp.Background,
		Selection:  tp.Selection,
		Palette:    tp.ANSI,
	}
}

var (
	plumeTerminalLightTheme = plumeTerminalTheme(false)
	plumeTerminalDarkTheme  = plumeTerminalTheme(true)
)

// MixTerminalTheme 按连续 darkMix∈[0,1] 对终端背景、前景、光标与 16 色 ANSI 槽做 Oklab 平滑插值，
// 避免主题明暗过渡期间终端区域提前硬切为深黑/纯白。
func MixTerminalTheme(darkMix float32) *terminal.Theme {
	if darkMix <= 0.002 {
		return plumeTerminalLightTheme
	}
	if darkMix >= 0.998 {
		return plumeTerminalDarkTheme
	}
	l, d := plumeTerminalLightTheme, plumeTerminalDarkTheme
	out := &terminal.Theme{
		Background: l.Background.MixOklab(d.Background, darkMix),
		Foreground: l.Foreground.MixOklab(d.Foreground, darkMix),
		Cursor:     l.Cursor.MixOklab(d.Cursor, darkMix),
		CursorText: l.CursorText.MixOklab(d.CursorText, darkMix),
		Selection:  l.Selection.MixOklab(d.Selection, darkMix),
	}
	for i := range out.Palette {
		out.Palette[i] = l.Palette[i].MixOklab(d.Palette[i], darkMix)
	}
	return out
}

// mixTerminalThemeFor 按 darkMix 插值 16 色 ANSI 槽，并将背景/前景同步为当前主界面 shell/ink（兼容自定义 4 色与皮肤）。
func mixTerminalThemeFor(bg, fg s.Color, darkMix float32) *terminal.Theme {
	base := MixTerminalTheme(darkMix)
	out := *base
	if bg.A > 0 {
		out.Background = bg
		out.CursorText = bg
	}
	if fg.A > 0 {
		out.Foreground = fg
		out.Cursor = fg
		out.Selection = fg.Alpha(kit.LerpFloat32(0.12, 0.16, darkMix))
	}
	return &out
}

func (a *view) syncTerminalAppearance(st *TabState, pal ui.Reader[theme.Palette]) {
	if st == nil || st.Term == nil {
		return
	}
	var cur theme.Palette
	if pal != nil {
		cur = pal.Peek()
	} else {
		cur = theme.Peek()
	}
	// 终端配色必须调用 SetTheme(th, th)（UseTheme 仅对无 View 服务端终端生效），
	// 并按 (darkMix, shell, ink) 缓存同步：兼顾明暗过渡、自定义基底色与换肤工坊皮肤。
	targetMix := kit.QuantizedDarkMix(cur.DarkMix)
	if !st.TermDarkMixSet || st.TermDarkMix != targetMix || st.TermThemeBg != cur.Shell || st.TermThemeFg != cur.Ink {
		st.TermDarkMix = targetMix
		st.TermThemeBg = cur.Shell
		st.TermThemeFg = cur.Ink
		st.TermDarkMixSet = true
		th := mixTerminalThemeFor(cur.Shell, cur.Ink, targetMix)
		st.Term.SetTheme(th, th)
	}
	wantFontFamily := a.resolvedCodeFont()
	wantFontSize := float32(13)
	if a.prefs != nil {
		wantFontSize = a.prefs.CodeFontSizeValue()
	}
	if st.TermFontFamily != wantFontFamily || st.TermFontSize != wantFontSize {
		st.TermFontFamily = wantFontFamily
		st.TermFontSize = wantFontSize
		st.Term.SetFont(terminal.Font{Family: wantFontFamily, Size: wantFontSize, LineHeight: 1.2})
	}
}
