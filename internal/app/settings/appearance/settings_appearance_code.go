// settings_appearance_code.go 渲染外观页的「代码外观」分组：浅/深代码高亮选择、行内代码三模式配色、双主题实时预览、代码字号/行高与独立重置。
package appearance

import (
	"math"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/table"
	"plume/internal/ui/tokens/codetheme"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

var (
	inlineCodeModeValues     = []string{codetheme.InlineModeApp, codetheme.InlineModeSyntax, codetheme.InlineModeCustom}
	codeLineHeightPresetVals = []float32{1.4, 1.6, 1.8, 2.0}
	codePreviewSampleLines   = []string{
		"// 把名字招呼一下",
		"function greet(name: string): string {",
		"  const times = 2;",
		"  return `Hello, ${name}!`.repeat(times);",
		"}",
	}
)

func (a *view) effectiveDarkMode() bool {
	if a.host.ActiveSkinOverride != nil {
		if skin := a.host.ActiveSkinOverride(); skin != nil {
			return skin.Dark
		}
	}
	if a.host.ResolvedDarkTarget != nil {
		return a.host.ResolvedDarkTarget()
	}
	return false
}

func (a *view) resetCodeAppearanceDefaults() {
	a.prefs.CodeLightTheme = ""
	a.prefs.CodeDarkTheme = ""
	a.prefs.CodeFont = ""
	a.prefs.CodeFontSize = 0
	a.prefs.CodeLineHeight = 0
	a.prefs.CodeLetterSpacing = 0
	a.prefs.InlineCodeBorder = nil
	a.prefs.InlineCodeMode = ""
	a.prefs.InlineCodeLightBg = ""
	a.prefs.InlineCodeLightFg = ""
	a.prefs.InlineCodeDarkBg = ""
	a.prefs.InlineCodeDarkFg = ""
	a.settings.AppearanceFonts.CodeCustomOpen = false
	a.settings.AppearanceFonts.CodeFontEditing = false
	a.settings.AppearanceFonts.CodeFontDraft = ""
}

func (a *view) buildCodeAppearanceSection(m locales.Messages, darkMemo *ui.Memo[bool]) {
	ss := a.settingsSignals()
	table.SectionBlockWithAction(m.SettingsCodeAppearanceGroup(), func() {
		action.Button(action.ButtonSpec{
			Key:      "reset-code-appearance",
			Label:    func() string { return m.SettingsCodeResetButton() },
			Icon:     icons.RotateCcw,
			Tone:     action.ToneGhost,
			Size:     action.SizeSM,
			IconSize: 12,
			OnClick: func() {
				a.resetCodeAppearanceDefaults()
				a.saveAndNotify(kit.DomainSettings)
				a.pushToast(ui.Toast{Title: m.SettingsCodeResetToast(), Type: "success"})
			},
		})
	}, func() {
		kit.SettingsRow(m.SettingsCodeLightThemeTitle(), m.SettingsCodeLightThemeDetail(), func() {
			sel := form.Select(form.SelectSpec{
				Key:   "set-code-light-theme",
				Label: m.SettingsCodeLightThemeTitle(),
				Value: func() string {
					return codetheme.Label(m, codetheme.FindLight(ss.CodeStyle.Get().LightTheme))
				},
				Width: 186,
			})
			sel.Menu(func(menu *ui.Menu) {
				cur := codetheme.FindLight(a.prefs.CodeLightThemeID())
				for _, spec := range codetheme.LightThemes {
					item := spec
					menu.Item(codetheme.Label(m, item)).Checked(item.ID == cur.ID).OnClick(func() {
						a.prefs.CodeLightTheme = item.ID
						a.saveAndNotify(kit.DomainSettings)
					})
				}
			})
		})

		kit.SettingsRow(m.SettingsCodeDarkThemeTitle(), m.SettingsCodeDarkThemeDetail(), func() {
			sel := form.Select(form.SelectSpec{
				Key:   "set-code-dark-theme",
				Label: m.SettingsCodeDarkThemeTitle(),
				Value: func() string {
					return codetheme.Label(m, codetheme.FindDark(ss.CodeStyle.Get().DarkTheme))
				},
				Width: 186,
			})
			sel.Menu(func(menu *ui.Menu) {
				cur := codetheme.FindDark(a.prefs.CodeDarkThemeID())
				for _, spec := range codetheme.DarkThemes {
					item := spec
					menu.Item(codetheme.Label(m, item)).Checked(item.ID == cur.ID).OnClick(func() {
						a.prefs.CodeDarkTheme = item.ID
						a.saveAndNotify(kit.DomainSettings)
					})
				}
			})
		})

		kit.SettingsRow(m.SettingsInlineCodeTitle(), m.SettingsInlineCodeDetail(), func() {
			modeSig := watchFineSignal(ss.CodeStyle, func() int {
				cur := a.prefs.ResolvedInlineCodeMode()
				for i, v := range inlineCodeModeValues {
					if v == cur {
						return i
					}
				}
				return 0
			})
			labels := []string{m.SettingsInlineCodeApp(), m.SettingsInlineCodeSyntax(), m.SettingsInlineCodeCustom()}
			anim.PlumeSegmented("set-inline-code-mode", modeSig, labels, false, func(idx int) {
				a.prefs.InlineCodeMode = inlineCodeModeValues[idx]
				a.saveAndNotify(kit.DomainSettings)
			})
		})

		customInlineSig := watchFineSignal(ss.CodeStyle, func() bool {
			return a.prefs.ResolvedInlineCodeMode() == codetheme.InlineModeCustom
		})
		ui.Show(customInlineSig, func() {
			a.buildInlineCodeCustomRows(m, darkMemo)
		})

		kit.SettingsRow(m.SettingsInlineCodeBorderTitle(), m.SettingsInlineCodeBorderDetail(), func() {
			borderSig := watchFineSignal(ss.CodeStyle, func() bool { return a.prefs.InlineCodeBorderEnabled() })
			kit.SettingsSwitch("set-inline-code-border", m.SettingsInlineCodeBorderTitle(), borderSig, func(on bool) {
				a.prefs.InlineCodeBorder = state.BoolPtr(on)
				a.saveAndNotify(kit.DomainSettings)
			})
		})

		type codePreviewKey struct {
			style    state.CodeAppearanceSnap
			bodySize float32
			darkMode bool
		}
		ui.DynamicOn(func() codePreviewKey {
			return codePreviewKey{
				style:    ss.CodeStyle.Get(),
				bodySize: ss.FontSize.Get(),
				darkMode: darkMemo.Get(),
			}
		}, func(k codePreviewKey) {
			lightSpec := codetheme.FindLight(k.style.LightTheme)
			darkSpec := codetheme.FindDark(k.style.DarkTheme)
			a.buildCodeAppearancePreviewRow(m, lightSpec, darkSpec)
		})

		a.buildCodeFontRows(m)

		kit.SettingsRow(m.SettingsCodeFontSizeTitle(), m.SettingsCodeFontSizeDetail(), func() {
			codeSizeSig := watchFineSignal(ss.CodeStyle, func() float64 { return float64(a.prefs.CodeFontSizeValue()) })
			form.NumberField(form.NumberFieldSpec{
				Key:   "set-codefontsize",
				Label: m.SettingsCodeFontSizeTitle(),
				Value: codeSizeSig,
				Min:   10,
				Max:   20,
				Step:  1,
				Unit:  "px",
				OnChange: func(v float64) {
					a.prefs.CodeFontSize = int(math.Round(v))
					a.saveAndNotify(kit.DomainSettings)
				},
			})
		})

		kit.SettingsRow(m.SettingsCodeLineHeightTitle(), m.SettingsCodeLineHeightDetail(), func() {
			lhPresetSig := watchFineSignal(ss.CodeStyle, func() int {
				curLH := a.prefs.CodeLineHeightValue()
				for i, v := range codeLineHeightPresetVals {
					if math.Abs(float64(curLH-v)) < 0.005 {
						return i
					}
				}
				return -1
			})
			lhNumSig := watchFineSignal(ss.CodeStyle, func() float64 { return float64(a.prefs.CodeLineHeightValue()) })
			labels := []string{
				m.SettingsCodeLineHeightCompact(),
				m.SettingsCodeLineHeightStandard(),
				m.SettingsCodeLineHeightRelaxed(),
				m.SettingsCodeLineHeightWidest(),
			}
			ui.Row().Style(s.Wrap(true), s.Align(s.Center), s.Gap(8)).Children(func() {
				anim.PlumeSegmented("set-code-lh-preset", lhPresetSig, labels, false, func(idx int) {
					if idx >= 0 && idx < len(codeLineHeightPresetVals) {
						a.prefs.CodeLineHeight = codeLineHeightPresetVals[idx]
						a.saveAndNotify(kit.DomainSettings)
					}
				})
				form.NumberField(form.NumberFieldSpec{
					Key:   "set-code-lh-num",
					Label: m.SettingsCodeLineHeightTitle(),
					Value: lhNumSig,
					Min:   1.0,
					Max:   3.0,
					Step:  0.05,
					Width: 74,
					OnChange: func(v float64) {
						a.prefs.CodeLineHeight = float32(v)
						a.saveAndNotify(kit.DomainSettings)
					},
				})
			})
		})

		kit.SettingsRow(m.SettingsCodeLetterSpacingTitle(), m.SettingsCodeLetterSpacingDetail(), func() {
			lsSig := watchFineSignal(ss.CodeStyle, func() float64 { return float64(a.prefs.CodeLetterSpacingValue()) })
			form.NumberField(form.NumberFieldSpec{
				Key:   "set-code-letter-spacing",
				Label: m.SettingsCodeLetterSpacingTitle(),
				Value: lsSig,
				Min:   -0.05,
				Max:   0.20,
				Step:  0.01,
				Unit:  "em",
				Width: 96,
				OnChange: func(v float64) {
					a.prefs.CodeLetterSpacing = float32(math.Round(v*100) / 100)
					a.saveAndNotify(kit.DomainSettings)
				},
			})
		})
	})
}

func (a *view) buildInlineCodeCustomRows(m locales.Messages, darkMemo *ui.Memo[bool]) {
	ss := a.settingsSignals()
	type inlineSyncKey struct {
		dark  bool
		style state.CodeAppearanceSnap
	}
	syncMemo := ui.NewMemo(func() inlineSyncKey {
		return inlineSyncKey{dark: darkMemo.Get(), style: ss.CodeStyle.Get()}
	})
	readBg := func() string {
		if darkMemo.Peek() {
			return a.prefs.ResolvedInlineCodeDarkBg()
		}
		return a.prefs.ResolvedInlineCodeLightBg()
	}
	readFg := func() string {
		if darkMemo.Peek() {
			return a.prefs.ResolvedInlineCodeDarkFg()
		}
		return a.prefs.ResolvedInlineCodeLightFg()
	}
	isAutoFg := func() bool {
		savedFg := a.prefs.InlineCodeLightFg
		if darkMemo.Peek() {
			savedFg = a.prefs.InlineCodeDarkFg
		}
		return savedFg == "" || strings.EqualFold(readFg(), codetheme.ReadableInk(readBg()))
	}

	r := theme.Reader()
	buildReactiveAppearanceRow(r, icons.Code, func() string {
		if darkMemo.Get() {
			return m.SettingsInlineCodeDarkBg()
		}
		return m.SettingsInlineCodeLightBg()
	}, func() {
		buildColorFieldWithPicker(a, "set-inline-bg", m.SettingsInlineCodeLightBg(), syncMemo, readBg, false, func(hex string) {
			nextFg := readFg()
			if isAutoFg() {
				nextFg = codetheme.ReadableInk(hex)
			}
			if darkMemo.Peek() {
				a.prefs.InlineCodeDarkBg = hex
				a.prefs.InlineCodeDarkFg = nextFg
			} else {
				a.prefs.InlineCodeLightBg = hex
				a.prefs.InlineCodeLightFg = nextFg
			}
			a.saveAndNotify(kit.DomainSettings)
		})
	})

	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	autoFgMemo := ui.NewMemo(func() bool {
		_ = syncMemo.Get()
		return isAutoFg()
	})

	ui.Row().Style(
		s.Width(s.Fill), s.Wrap(true), s.Padding(14, theme.Space16),
		s.GapX(theme.Space16), s.GapY(theme.Space10), s.Align(s.Center),
	).Children(func() {
		ui.Column().Style(s.Grow(1), s.Basis(180), s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Gap(3)).Children(func() {
			ui.Text(func() string {
				if darkMemo.Get() {
					return m.SettingsInlineCodeDarkFg()
				}
				return m.SettingsInlineCodeLightFg()
			}).Style(s.FontSize(theme.FontBody), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
			ui.Show(autoFgMemo, func() {
				ui.Text(m.SettingsInlineCodeFollowsBg()).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint)).Selectable()
			})
		})
		ui.Box().Style(s.NoShrink(true), s.MaxWidth(s.Percent(100))).Children(func() {
			buildColorFieldWithPicker(a, "set-inline-fg", m.SettingsInlineCodeLightFg(), syncMemo, readFg, false, func(hex string) {
				if darkMemo.Peek() {
					a.prefs.InlineCodeDarkFg = hex
				} else {
					a.prefs.InlineCodeLightFg = hex
				}
				a.saveAndNotify(kit.DomainSettings)
			})
		})
	})
}
