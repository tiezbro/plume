// settings_appearance_code_preview.go 渲染外观页代码外观分组的实时行内代码与浅/深代码块预览卡片。
package appearance

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/codetheme"
	"plume/internal/ui/tokens/markdownstyle"
	"plume/internal/ui/tokens/theme"
)

func (a *view) buildCodeAppearancePreviewRow(m locales.Messages, lightSpec, darkSpec codetheme.Spec) {
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	cs := a.app.Prefs.CodeStyle()
	codeSize := cs.FontSize
	lineHeight := cs.LineHeight
	letterSpacingPx := codeSize * cs.LetterSpacingEm
	codeFont := a.app.ResolvedCodeFont()
	resolveInline := func(cur theme.Palette) markdownstyle.InlineSurface {
		fallbackCodeBg := cur.CodeBg
		if fallbackCodeBg.A == 0 {
			fallbackCodeBg = cur.Shell.Mix(s.RGB(0, 0, 0), kit.LerpFloat32(0.04, 0.18, cur.DarkMix))
		}
		prof := markdownstyle.Reader().Get()
		inlineSpec := cs.InlineCode
		inlineSpec.Mode = string(prof.Params.InlineColorMode)
		rawBg, rawFg := codetheme.ResolveInlineColors(cur, fallbackCodeBg, lightSpec, darkSpec, inlineSpec)
		return markdownstyle.ResolveInlineSurface(cur, prof, rawBg, rawFg, inlineSpec.Mode == codetheme.InlineModeApp)
	}

	ui.Column().Key("code-appearance-preview").Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(10)).Children(func() {
		// 行内代码实时例句预览（支持实时预览描边与代码字距）。
		previewBox := ui.Box().Style(
			s.Width(s.Fill), s.Padding(10, 12), s.BorderWidth(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RBtn), s.Background(cur.Shell), s.BorderColor(cur.LineSoft))
			}),
		)
		previewBox.Children(func() {
			parts := strings.Split(m.SettingsCodePreviewInline(), "`")
			bodySize := a.app.Prefs.FontSizeValue()
			inlineSize := max(float32(10), codeSize*0.86)
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(4)).Children(func() {
				for i, part := range parts {
					if part == "" {
						continue
					}
					if i%2 == 1 {
						ui.Box().Style(
							theme.StyleOf(r, func(cur theme.Palette) s.Attr {
								surf := resolveInline(cur)
								if surf.HideBackground {
									return s.Attr{}
								}
								return s.Of(s.Padding(1, surf.PaddingX), s.Radius(surf.Radius), s.Background(surf.Background))
							}),
						).Children(func() {
							tAttrs := []s.Attr{
								s.Font(codeFont), s.FontSize(inlineSize),
								s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
									return resolveInline(cur).Foreground
								})),
							}
							if cs.LetterSpacingEm != 0 {
								tAttrs = append(tAttrs, s.LetterSpacing(inlineSize*cs.LetterSpacingEm))
							}
							ui.Text(part).Style(tAttrs...)
						})
					} else {
						ui.Text(part).Style(s.FontSize(bodySize), s.TextColor(ink))
					}
				}
			})
		})

		// 浅色与深色双卡代码语法 + 增删底色预览；窄宽容器下自动上下堆叠。
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(10), s.Align(s.Stretch)).Children(func() {
			commentLine := m.SettingsCodePreviewComment()
			buildCodePreviewCard(
				"preview-light", m.SettingsCodePreviewLight(), codetheme.Label(m, lightSpec),
				commentLine, lightSpec, codeFont, codeSize, lineHeight, letterSpacingPx,
			)
			buildCodePreviewCard(
				"preview-dark", m.SettingsCodePreviewDark(), codetheme.Label(m, darkSpec),
				commentLine, darkSpec, codeFont, codeSize, lineHeight, letterSpacingPx,
			)
		})
	})
}

func buildCodePreviewCard(key, modeLabel, themeName, commentLine string, spec codetheme.Spec, codeFont string, codeSize, lineHeight, letterSpacingPx float32) {
	r := theme.Reader()
	edTheme := codetheme.SingleModeTheme(spec)
	bg := edTheme.Background
	fg := edTheme.Text
	border := fg.Alpha(0.12)
	lang := editor.LanguageFor("sample.ts")

	ui.Column().Key(key).Style(
		s.Grow(1), s.Basis(240), s.MinWidth(0), s.MaxWidth(s.Percent(100)),
		s.Background(bg), s.BorderWidth(1), s.BorderColor(border), s.Overflow(s.Clip),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Radius(cur.RBtn) }),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill), s.Padding(6, 10),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(border),
			s.Align(s.Center), s.Gap(6),
		).Children(func() {
			ui.Text(modeLabel).Style(s.FontSize(11), s.FontWeight(theme.WeightMedium), s.TextColor(fg.Alpha(0.65)), s.NoShrink(true))
			ui.Spacer()
			ui.Text(themeName).Style(s.FontSize(11), s.TextColor(fg.Alpha(0.65)), s.SingleLine(true))
		})
		ui.Column().Style(s.Width(s.Fill), s.Padding(8, 0), s.Gap(0)).Children(func() {
			var tokState uint64
			for idx, line := range codePreviewSampleLines {
				if idx == 0 && commentLine != "" {
					line = commentLine
				}
				rowAttrs := []s.Attr{s.Width(s.Fill), s.Padding(0, 10)}
				switch idx {
				case 1:
					rowAttrs = append(rowAttrs, s.Background(spec.RemovedBg))
				case 2:
					rowAttrs = append(rowAttrs, s.Background(spec.AddedBg))
				}
				spans := tokenizePreviewLine(lang, line, &tokState, edTheme, codeFont, codeSize, letterSpacingPx)
				ui.Box().Style(rowAttrs...).Children(func() {
					ui.RichText(func() {
						ui.Spans(spans)
					}).Style(s.LineHeight(lineHeight), s.NoWrap(true))
				})
			}
		})
	})
}

func tokenizePreviewLine(lang *editor.Language, line string, tokState *uint64, edTheme *editor.Theme, codeFont string, fontSize, letterSpacingPx float32) []ui.Span {
	makeSpan := func(text string, col s.Color) ui.Span {
		attrs := []s.Attr{s.Font(codeFont), s.FontSize(fontSize), s.TextColor(col)}
		if letterSpacingPx != 0 {
			attrs = append(attrs, s.LetterSpacing(letterSpacingPx))
		}
		return ui.Span{Text: text, Style: s.Of(attrs...)}
	}
	if line == "" {
		return []ui.Span{makeSpan(" ", edTheme.Text)}
	}
	if lang == nil || lang.Tokenizer == nil {
		return []ui.Span{makeSpan(line, edTheme.Text)}
	}
	toks, next := lang.Tokenizer.Tokenize(line, *tokState, nil)
	*tokState = next
	if len(toks) == 0 {
		return []ui.Span{makeSpan(line, edTheme.Text)}
	}
	spans := make([]ui.Span, 0, len(toks)+1)
	pos := 0
	for _, tok := range toks {
		end := tok.End
		if end > len(line) {
			end = len(line)
		}
		if end <= pos {
			continue
		}
		col := edTheme.Tokens[tok.Kind].Color
		if col.A == 0 {
			col = edTheme.Text
		}
		spans = append(spans, makeSpan(line[pos:end], col))
		pos = end
	}
	if pos < len(line) {
		spans = append(spans, makeSpan(line[pos:], edTheme.Text))
	}
	return spans
}
