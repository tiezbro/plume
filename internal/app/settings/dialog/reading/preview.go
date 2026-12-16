// preview.go 实现「设置 › 阅读排版」上半区实时隔离 Markdown 预览舞台：
// 支持浅/深画布切换与 3 种场景（密集代码 / 长文文档 / 代码块），通过 markdownstyle.With 零重建联动草稿参数。
package reading

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/codetheme"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/markdownstyle"
	"plume/internal/ui/tokens/theme"
)

func buildPreviewStage(m locales.Messages, st *State) {
	outerR := theme.Reader()
	ui.Column().Key("reading-preview-stage").Style(
		s.Width(s.Fill), s.Padding(14, 18, 12, 18), s.Gap(10),
	).Children(func() {
		// 顶部轻量工具条：右侧提供场景切换与浅/深画布切换。
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Wrap(true), s.Gap(8)).Children(func() {
			ui.Row().Key("reading-preview-scenes").Style(
				s.Padding(2), s.Gap(2), s.Radius(8),
				theme.StyleOf(outerR, func(cur theme.Palette) s.Attr {
					bg := s.RGBA(15, 23, 42, 0.055).Mix(s.RGBA(255, 255, 255, 0.08), cur.DarkMix)
					return s.Background(bg)
				}),
			).Children(func() {
				sceneBtn := func(sc previewScene, label string) {
					isSel := func() bool { return st.previewSceneSig.Get() == sc }
					primitive.ClickableBox(primitive.ClickableBoxSpec{
						Key:          "reading-scene-" + string(sc),
						Label:        func() string { return label },
						Tone:         primitive.ToneBare,
						CustomRadius: 6,
						Height:       24,
						Padding:      s.Padding(0, 9),
						Align:        s.Center,
						Justify:      s.Center,
						Selected:     isSel,
						ExtraStyle: []s.Attr{
							s.Dynamic(func() s.Attr {
								cur := outerR.Get()
								if isSel() {
									bg := s.RGB(255, 255, 255).Mix(s.RGBA(255, 255, 255, 0.16), cur.DarkMix)
									return s.Of(s.Background(bg), theme.PillShadowAttr(cur.DarkMix))
								}
								return s.Background(s.RGBA(0, 0, 0, 0))
							}),
						},
						OnClick: func() { st.previewSceneSig.Set(sc) },
						Children: func(_ primitive.InteractiveState) {
							ui.Text(label).Style(
								s.FontSize(11.5), s.SingleLine(true),
								s.Dynamic(func() s.Attr {
									cur := outerR.Get()
									if isSel() {
										return s.Of(s.FontWeight(theme.WeightMedium), s.TextColor(cur.Ink))
									}
									return s.TextColor(cur.InkMuted)
								}),
							)
						},
					})
				}
				sceneBtn(sceneDense, m.SettingsReadingPreviewSceneDense())
				sceneBtn(sceneDoc, m.SettingsReadingPreviewSceneDoc())
				sceneBtn(sceneCode, m.SettingsReadingPreviewSceneCode())
			})
			ui.Spacer()
			buildPreviewThemeToggle(m, st, outerR)
		})

		// 独立预览画布：同明暗态沿用当前色板（支持直接检视当前皮肤），异明暗态构造对照色板。
		type canvasKey struct {
			dark    bool
			hasSkin bool
			skinRev uint64
		}
		canvasMemo := ui.NewMemo(func() canvasKey {
			outer := outerR.Get()
			return canvasKey{
				dark:    st.previewDarkSig.Get(),
				hasSkin: outer.HasSkin,
				skinRev: st.skinRevSig.Get(),
			}
		})
		ui.DynamicOn(canvasMemo.Get, func(ck canvasKey) {
			outer := ui.Untrack(outerR.Get)
			pal := outer
			if (pal.DarkMix >= 0.5) != ck.dark {
				pal = theme.Compute(ck.dark, outer.Accent, 0.55)
			}
			theme.With(pal, func() {
				markdownstyle.With(st.previewProfSig, func() {
					buildPreviewCanvas(m, st)
				})
			})
		})
	})
}

func buildPreviewThemeToggle(m locales.Messages, st *State, r ui.Reader[theme.Palette]) {
	ui.Row().Key("reading-preview-mode").Style(
		s.Padding(2), s.Gap(2), s.Radius(8),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			bg := s.RGBA(15, 23, 42, 0.055).Mix(s.RGBA(255, 255, 255, 0.08), cur.DarkMix)
			return s.Background(bg)
		}),
	).Children(func() {
		modeBtn := func(key string, dark bool, ic *ui.SVG, label string) {
			isSel := func() bool { return st.previewDarkSig.Get() == dark }
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:          "reading-preview-" + key,
				Label:        func() string { return label },
				Tone:         primitive.ToneBare,
				CustomRadius: 6,
				Height:       24,
				Padding:      s.Padding(0, 8),
				Gap:          4,
				Align:        s.Center,
				Justify:      s.Center,
				Selected:     isSel,
				ExtraStyle: []s.Attr{
					s.Dynamic(func() s.Attr {
						cur := r.Get()
						if isSel() {
							bg := s.RGB(255, 255, 255).Mix(s.RGBA(255, 255, 255, 0.16), cur.DarkMix)
							return s.Of(s.Background(bg), theme.PillShadowAttr(cur.DarkMix))
						}
						return s.Background(s.RGBA(0, 0, 0, 0))
					}),
				},
				OnClick: func() { st.previewDarkSig.Set(dark) },
				Children: func(_ primitive.InteractiveState) {
					ui.Icon(ic).Style(
						s.Width(12), s.Height(12), s.NoShrink(true),
						s.TextColor(func() s.Color {
							cur := r.Get()
							if isSel() {
								return cur.Accent
							}
							return cur.IconMuted
						}),
					)
					ui.Text(label).Style(
						s.FontSize(11.5), s.SingleLine(true),
						s.TextColor(func() s.Color {
							cur := r.Get()
							if isSel() {
								return cur.Ink
							}
							return cur.InkMuted
						}),
					)
				},
			})
		}
		modeBtn("light", false, icons.Sun, m.SettingsReadingPreviewLight())
		modeBtn("dark", true, icons.Moon, m.SettingsReadingPreviewDark())
	})
}

func buildPreviewCanvas(m locales.Messages, st *State) {
	r := theme.Reader()
	sampleReader := func() string {
		switch st.previewSceneSig.Get() {
		case sceneDoc:
			return m.SettingsReadingSampleDoc()
		case sceneCode:
			return m.SettingsReadingSampleCode()
		default:
			return m.SettingsReadingSampleDense()
		}
	}
	opts := &markdown.Options{
		Theme: func() *markdown.Theme {
			prof := st.previewProfSig.Get()
			inline := st.inlineSpecSig.Get()
			return previewMarkdownTheme(st, r, prof, inline)
		},
		WrapCode: st.previewProfSig.Peek().Params.CodeWrap,
		CodeBlock: func(cb *markdown.CodeBlockView) {
			buildPreviewCodeBlock(st, r, cb)
		},
	}

	ui.Box().Key("reading-preview-card").Style(
		s.Width(s.Fill), s.Padding(16, 20), s.Radius(12), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Background(cur.Shell), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		markdown.View(sampleReader, opts).Key("reading-preview-md")
	})
}

func previewMarkdownTheme(st *State, r ui.Reader[theme.Palette], prof markdownstyle.Profile, inline codetheme.InlineSpec) *markdown.Theme {
	p := r.Get()
	cs := st.readCodeStyle()
	bodySize := float32(13.5)
	if st.host.ReadBodyFontSize != nil {
		if v := st.host.ReadBodyFontSize(); v > 0 {
			bodySize = v
		}
	}
	uiFont := ""
	if st.host.ReadUIFont != nil {
		uiFont = st.host.ReadUIFont(p.DarkMix >= 0.5)
	}
	d := p.DarkMix
	fallbackCodeBg := p.CodeBg
	if fallbackCodeBg.A == 0 {
		fallbackCodeBg = p.Shell.Mix(s.RGB(0, 0, 0), theme.Lerp(0.04, 0.18, d))
	}
	lightSpec := codetheme.FindLight(cs.LightThemeID)
	darkSpec := codetheme.FindDark(cs.DarkThemeID)
	codeColors := codetheme.SyntaxColors(p, fallbackCodeBg, cs.LightThemeID, cs.DarkThemeID)
	inline.Mode = string(prof.Params.InlineColorMode)
	rawBg, rawFg := codetheme.ResolveInlineColors(p, fallbackCodeBg, lightSpec, darkSpec, inline)
	inlineSurf := markdownstyle.ResolveInlineSurface(p, prof, rawBg, rawFg, inline.Mode == codetheme.InlineModeApp)

	sunkLightBg, sunkDarkBg := fallbackCodeBg, fallbackCodeBg
	if !lightSpec.Inherit {
		sunkLightBg = theme.ParseHexOr(lightSpec.Background, fallbackCodeBg).Mix(s.RGB(0, 0, 0), 0.04)
	}
	if !darkSpec.Inherit {
		sunkDarkBg = theme.ParseHexOr(darkSpec.Background, fallbackCodeBg).Mix(s.RGB(0, 0, 0), 0.18)
	}
	sunkCodeBg := codetheme.MixColor(sunkLightBg, sunkDarkBg, d)
	codeInk := codeColors.Text
	if !codeInk.IsSet() || codeInk.A == 0 {
		codeInk = p.Ink
	}
	codeSurf := markdownstyle.ResolveCodeSurface(p, prof, sunkCodeBg, codeInk)

	var stripe s.Color
	if prof.Params.TableZebra {
		stripe = p.Ink.Alpha(theme.Lerp(0.036, 0.048, d))
	}
	quoteBar := p.LineSoft
	if prof.Params.QuoteTone == markdownstyle.QuoteAccent {
		quoteBar = p.Accent.Alpha(theme.Lerp(0.62, 0.72, d))
	}

	th := &markdown.Theme{
		Font:                  uiFont,
		CodeFont:              cs.Font,
		FontSize:              bodySize,
		LineHeight:            prof.LineHeight,
		CodeLineHeight:        cs.LineHeight,
		LetterSpacing:         prof.LetterSpacing,
		Text:                  p.Shell.Mix(p.Ink, 0.88),
		Muted:                 p.InkMuted,
		Link:                  p.Accent,
		Strong:                p.Ink,
		StrongWeight:          int(theme.WeightSemibold),
		Code:                  inlineSurf.Foreground,
		CodeBackground:        inlineSurf.Background,
		HideCodeBackground:    inlineSurf.HideBackground,
		CodeSize:              prof.InlineSize,
		CodePaddingX:          inlineSurf.PaddingX,
		CodeRadius:            inlineSurf.Radius,
		CodeRadiusExplicit:    inlineSurf.RadiusExplicit,
		InlineCodeMargin:      inlineSurf.Margin,
		InlineCodeInheritBold: inlineSurf.InheritBold,
		BlockSpacing:          prof.BlockSpacing,
		ItemSpacing:           prof.ItemSpacing,
		ListIndent:            prof.ListIndent,
		QuoteBar:              quoteBar,
		QuoteText:             p.InkMuted,
		QuoteBarWidth:         prof.QuoteBarWidth,
		Rule:                  markdownstyle.RuleColor(p, prof.Params.RuleStrength),
		HideRule:              prof.Params.RuleStrength == markdownstyle.RuleHidden,
		CodeBlockBackground:   codeSurf.Background,
		CodeBlockBorder:       codeSurf.Border,
		CodeBlockRadius:       prof.CodeRadius,
		CodeBlockPadding:      prof.CodePadding / bodySize,
		CodeColors:            codeColors,
		CodeWrapSet:           true,
		CodeWrap:              prof.Params.CodeWrap,
		TableBorder:           p.Line,
		TableHeader:           p.Card,
		TableStripe:           stripe,
		TableCellPadding:      markdownstyle.TableCellPaddingEm(prof.Params.TableDensity),
		ImageRadius:           p.RSM,
	}
	switch prof.Params.LinkUnderline {
	case markdownstyle.LinkUnderlineNever:
		th.LinkUnderline = -1
	case markdownstyle.LinkUnderlineAlways:
		th.LinkUnderline = 0.42
	default:
		th.LinkUnderline = 0.42
		th.LinkUnderlineHoverOnly = true
	}

	const ref = 14.0
	sizes := markdownstyle.HeadingSizesPx(prof.Params.HeadingScale)
	tops := [...]float32{22, 18, 15, 13, 13, 13}
	bottoms := [...]float32{8, 6, 5, 5, 5, 5}
	for i := range th.Headings {
		th.Headings[i] = markdown.HeadingStyle{
			Size:       sizes[i] / ref,
			Weight:     th.StrongWeight,
			Color:      p.Ink,
			Top:        (tops[i] * prof.HeadingGap) / ref,
			Bottom:     (bottoms[i] * prof.HeadingGap) / ref,
			LineHeight: 1.38,
		}
	}
	return th
}

func buildPreviewCodeBlock(st *State, r ui.Reader[theme.Palette], cb *markdown.CodeBlockView) {
	lang := strings.TrimSpace(cb.Language)
	cs := st.readCodeStyle()
	readSurf := func() (theme.Palette, markdownstyle.Profile, markdownstyle.CodeSurface) {
		cur := r.Get()
		prof := st.previewProfSig.Get()
		th := previewMarkdownTheme(st, r, prof, st.inlineSpecSig.Get())
		ink := cur.Ink
		if th.CodeColors != nil && th.CodeColors.Text.A > 0 {
			ink = th.CodeColors.Text
		}
		surf := markdownstyle.ResolveCodeSurface(cur, prof, th.CodeBlockBackground, ink)
		surf.Background = th.CodeBlockBackground
		return cur, prof, surf
	}
	showHeader := ui.NewMemo(func() bool {
		prof := st.previewProfSig.Get()
		if prof.Params.CodeStyle == markdownstyle.CodeFloating {
			return false
		}
		if prof.Params.CodeStyle == markdownstyle.CodeBorderless && lang == "" {
			return false
		}
		if prof.Params.CodeHideEmptyHeader && lang == "" && prof.Params.CodeStyle != markdownstyle.CodeTerminal {
			return false
		}
		return true
	})

	ui.Column().Style(
		s.Width(s.Fill), s.Overflow(s.Clip),
		s.Dynamic(func() s.Attr {
			_, prof, surf := readSurf()
			attr := s.Of(s.Background(surf.Background), s.Radius(prof.CodeRadius), s.BorderWidth(surf.BorderWidth))
			if surf.BorderWidth > 0 {
				attr = s.Of(attr, s.BorderColor(surf.Border))
			}
			return attr
		}),
	).Children(func() {
		ui.Show(showHeader, func() {
			ui.Row().Style(
				s.Width(s.Fill), s.Align(s.Center), s.Padding(5, 10, 5, 12), s.Gap(6),
				s.Dynamic(func() s.Attr {
					_, _, surf := readSurf()
					if surf.HeaderBg.IsSet() && surf.HeaderBg.A > 0 {
						return s.Background(surf.HeaderBg)
					}
					return s.Attr{}
				}),
			).Children(func() {
				ui.Show(func() bool { return st.previewProfSig.Get().Params.CodeStyle == markdownstyle.CodeTerminal }, func() {
					dot := func(pick func(theme.Palette) s.Color) {
						ui.Box().Style(s.Width(6), s.Height(6), s.Radius(999), s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color {
							return pick(cur).Alpha(0.75)
						})))
					}
					ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
						dot(func(cur theme.Palette) s.Color { return cur.Danger })
						dot(func(cur theme.Palette) s.Color { return cur.Warning })
						dot(func(cur theme.Palette) s.Color { return cur.Ok })
					})
				})
				ui.Text(func() string {
					if lang != "" {
						return lang
					}
					if st.previewProfSig.Get().Params.CodeStyle == markdownstyle.CodeTerminal {
						return "terminal"
					}
					return ""
				}).Style(s.Font(cs.Font), s.FontSize(11), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })))
				ui.Spacer()
				ui.Icon(icons.Copy).Style(
					s.Width(12), s.Height(12), s.NoShrink(true),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted.Alpha(0.55) })),
				)
			})
			ui.Show(func() bool { return st.previewProfSig.Get().Params.CodeStyle != markdownstyle.CodeBorderless }, func() {
				ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Dynamic(func() s.Attr {
					_, _, surf := readSurf()
					return s.Background(surf.HeaderDivider)
				}))
			})
		})
		ui.Box().Style(
			s.Width(s.Fill),
			s.Dynamic(func() s.Attr {
				pad := st.previewProfSig.Get().CodePadding
				padV := max(float32(6), pad-2)
				return s.Padding(padV, pad, padV, pad)
			}),
		).Children(func() {
			cb.BodyWithPadding(max(float32(11.5), cs.FontSize-0.5), 0, 0, 0, 0)
		})
	})
}
