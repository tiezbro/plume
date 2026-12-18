// settings_appearance_code.go 渲染外观页的「代码外观」分组：浅/深代码高亮选择、阅读排版跳转入口、双主题实时预览、代码字号/行高与独立重置。
package appearance

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/prefs"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/table"
	"plume/internal/ui/tokens/codetheme"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/markdownstyle"
	"plume/internal/ui/tokens/theme"
)

var (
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
	a.app.Prefs.CodeLightTheme = ""
	a.app.Prefs.CodeDarkTheme = ""
	a.app.Prefs.CodeFont = ""
	a.app.Prefs.CodeFontSize = 0
	a.app.Prefs.CodeLineHeight = 0
	a.app.Prefs.CodeLetterSpacing = 0
	a.app.Prefs.InlineCodeBorder = nil
	a.app.Prefs.InlineCodeMode = ""
	a.app.Prefs.InlineCodeLightBg = ""
	a.app.Prefs.InlineCodeLightFg = ""
	a.app.Prefs.InlineCodeDarkBg = ""
	a.app.Prefs.InlineCodeDarkFg = ""
	a.app.Settings.AppearanceFonts.CodeCustomOpen = false
	a.app.Settings.AppearanceFonts.CodeFontEditing = false
	a.app.Settings.AppearanceFonts.CodeFontDraft = ""
}

func (a *view) buildCodeAppearanceSection(m locales.Messages, darkMemo *ui.Memo[bool]) {
	ss := a.app.SettingsSignals()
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
				a.app.PushToast(ui.Toast{Title: m.SettingsCodeResetToast(), Type: "success"})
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
				cur := codetheme.FindLight(a.app.Prefs.CodeLightThemeID())
				for _, spec := range codetheme.LightThemes {
					item := spec
					menu.Item(codetheme.Label(m, item)).Checked(item.ID == cur.ID).OnClick(func() {
						a.app.Prefs.CodeLightTheme = item.ID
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
				cur := codetheme.FindDark(a.app.Prefs.CodeDarkThemeID())
				for _, spec := range codetheme.DarkThemes {
					item := spec
					menu.Item(codetheme.Label(m, item)).Checked(item.ID == cur.ID).OnClick(func() {
						a.app.Prefs.CodeDarkTheme = item.ID
						a.saveAndNotify(kit.DomainSettings)
					})
				}
			})
		})

		a.buildReadingEntryRow(m)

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
			codeSizeSig := watchFineSignal(ss.CodeStyle, func() float64 { return float64(a.app.Prefs.CodeFontSizeValue()) })
			form.NumberField(form.NumberFieldSpec{
				Key:   "set-codefontsize",
				Label: m.SettingsCodeFontSizeTitle(),
				Value: codeSizeSig,
				Min:   10,
				Max:   20,
				Step:  1,
				Unit:  "px",
				OnChange: func(v float64) {
					a.app.Prefs.CodeFontSize = int(math.Round(v))
					a.saveAndNotify(kit.DomainSettings)
				},
			})
		})

		kit.SettingsRow(m.SettingsCodeLineHeightTitle(), m.SettingsCodeLineHeightDetail(), func() {
			lhPresetSig := watchFineSignal(ss.CodeStyle, func() int {
				curLH := a.app.Prefs.CodeLineHeightValue()
				for i, v := range codeLineHeightPresetVals {
					if math.Abs(float64(curLH-v)) < 0.005 {
						return i
					}
				}
				return -1
			})
			lhNumSig := watchFineSignal(ss.CodeStyle, func() float64 { return float64(a.app.Prefs.CodeLineHeightValue()) })
			labels := []string{
				m.SettingsCodeLineHeightCompact(),
				m.SettingsCodeLineHeightStandard(),
				m.SettingsCodeLineHeightRelaxed(),
				m.SettingsCodeLineHeightWidest(),
			}
			ui.Row().Style(s.Wrap(true), s.Align(s.Center), s.Gap(8)).Children(func() {
				anim.PlumeSegmented("set-code-lh-preset", lhPresetSig, labels, false, func(idx int) {
					if idx >= 0 && idx < len(codeLineHeightPresetVals) {
						a.app.Prefs.CodeLineHeight = codeLineHeightPresetVals[idx]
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
						a.app.Prefs.CodeLineHeight = float32(v)
						a.saveAndNotify(kit.DomainSettings)
					},
				})
			})
		})

		kit.SettingsRow(m.SettingsCodeLetterSpacingTitle(), m.SettingsCodeLetterSpacingDetail(), func() {
			lsSig := watchFineSignal(ss.CodeStyle, func() float64 { return float64(a.app.Prefs.CodeLetterSpacingValue()) })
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
					a.app.Prefs.CodeLetterSpacing = float32(math.Round(v*100) / 100)
					a.saveAndNotify(kit.DomainSettings)
				},
			})
		})
	})
}

func (a *view) buildReadingEntryRow(m locales.Messages) {
	ss := a.app.SettingsSignals()
	r := theme.Reader()
	kit.SettingsRowIcon(icons.BookOpen, m.SettingsAppearanceReadingEntryTitle(), m.SettingsAppearanceReadingEntryDetail(), func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text(func() string {
				snap := ss.MarkdownStyle.Get()
				_, meta := prefs.ResolveMarkdownStyleSnapshot(snap, a.app.Appearance.View)
				if meta.EffectiveSource == prefs.MarkdownCustom {
					return m.SettingsReadingPresetCustom()
				}
				if meta.SkinName != "" && (meta.EffectiveSource == prefs.MarkdownPlugin || meta.EffectiveSource == prefs.MarkdownSkin) {
					return meta.SkinName
				}
				switch meta.Preset {
				case markdownstyle.PresetCodex:
					return m.SettingsReadingPresetCodex()
				case markdownstyle.PresetMinimal:
					return m.SettingsReadingPresetMinimal()
				case markdownstyle.PresetCompact:
					return m.SettingsReadingPresetCompact()
				default:
					return m.SettingsReadingPresetAiry()
				}
			}).Style(
				s.FontSize(12), s.SingleLine(true),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
			)
			kit.SettingsButton("appearance-open-reading", m.SettingsAppearanceReadingEntryAction(), func() {
				a.app.OpenSettings(state.SecReading)
			})
		})
	})
}
