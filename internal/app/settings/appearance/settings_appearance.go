// settings_appearance.go 渲染外观设置页（明暗主题、强调色、对比度、字号、代码高亮主题与动效偏好）。
package appearance

import (
	"math"
	"runtime"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/prefs"
	"plume/internal/core/appearance"
	"plume/internal/core/appearance/background"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/table"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

type skinBannerKey struct {
	hasSkin  bool
	skinName string
}

func (a *view) buildAppearancePage(m locales.Messages) {
	widthLabels := []string{m.SettingsChatWidthStandard(), m.SettingsChatWidthWide()}
	todoPosLabels := []string{m.SettingsTodoPositionCorner(), m.SettingsTodoPositionTranscript()}
	runStyleLabels := []string{m.SettingsRunningIndicatorBreathe(), m.SettingsRunningIndicatorSpinner()}
	diffLabels := []string{m.SettingsDiffMarkersColor(), m.SettingsDiffMarkersSymbols()}

	ss := a.settingsSignals()
	kit.SettingsPageHeader(table.PageHeaderSpec{
		Key:      "appearance-header",
		Icon:     icons.Palette,
		Title:    func() string { return m.SettingsNavAppearance() },
		Subtitle: func() string { return m.SettingsAppearanceSubtitle() },
	})
	darkMemo := a.newDarkModeMemo()
	skinMemo := ui.NewMemo(func() skinBannerKey {
		_ = ss.Theme.Get()
		_ = a.signals.Watch(kit.DomainTheme)
		name, _, ok := a.activeStudioSkinInfo(m)
		return skinBannerKey{hasSkin: ok, skinName: name}
	})

	ui.DynamicOn(skinMemo.Get, func(k skinBannerKey) {
		a.buildSkinBanner(m, k)
	})
	a.buildStaticSkinsSection(m)

	a.buildThemeAndColorsSections(m, darkMemo, skinMemo)

	a.buildCodeAppearanceSection(m, darkMemo)

	a.buildTypographySection(m, diffLabels, widthLabels, todoPosLabels)

	a.buildMotionSection(m, runStyleLabels)
}

func (a *view) buildSkinBanner(m locales.Messages, k skinBannerKey) {
	if !k.hasSkin {
		return
	}
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	ui.Row().Key("settings-skin-banner").Style(
		s.Width(s.Fill), s.Wrap(true), s.Padding(10, 12), s.GapX(10), s.GapY(8),
		s.Align(s.Center), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.BorderColor(cur.Accent.Alpha(0.35)), s.Background(cur.AccentDim))
		}),
	).Children(func() {
		ui.Icon(icons.Palette).Style(s.Width(16), s.Height(16), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })), s.NoShrink(true))
		ui.Text(m.SkinStudioAppearanceBanner(k.skinName)).Style(
			s.FontSize(12.5), s.TextColor(ink), s.Grow(1), s.Basis(200), s.MinWidth(0), s.MaxWidth(s.Percent(100)),
		)
		kit.SettingsButton("settings-skin-restore", m.SkinStudioRestore(), func() {
			a.applySkinStudioID(nil)
			a.signals.Notify(kit.DomainSettings, kit.DomainTheme)
		})
	})
}

func (a *view) buildStaticSkinsSection(m locales.Messages) {
	if a.appearanceView == nil {
		return
	}
	hasStatic := ui.NewMemo(func() bool {
		_ = a.signals.Watch(kit.DomainTheme)
		return len(a.appearanceView().StaticSkins) > 0
	})
	ui.Show(hasStatic.Get, func() {
		kit.SettingsRowIcon(icons.Palette, m.SettingsAppearanceCurrentSkin(), m.SettingsAppearanceSubtitle(), func() {
			sel := form.Select(form.SelectSpec{
				Key:   "set-static-skin-select",
				Label: m.SettingsAppearanceCurrentSkin(),
				Value: func() string {
					_ = a.signals.Watch(kit.DomainTheme)
					view := a.appearanceView()
					if sk, ok := view.ActiveSkin(); ok && view.Active.Source == appearance.SourceStatic {
						return sk.Name
					}
					return m.SkinStudioRestore()
				},
				Width: 186,
			})
			sel.Menu(func(menu *ui.Menu) {
				view := a.appearanceView()
				activeStaticID := ""
				if sk, ok := view.ActiveSkin(); ok && view.Active.Source == appearance.SourceStatic {
					activeStaticID = sk.ID
				}
				menu.Item(m.SkinStudioRestore()).Checked(activeStaticID == "").OnClick(func() {
					a.applySkinStudioID(nil)
					a.signals.Notify(kit.DomainSettings, kit.DomainTheme)
				})
				for _, item := range view.StaticSkins {
					sk := item
					menu.Item(sk.Name).Checked(sk.ID == activeStaticID).OnClick(func() {
						id := sk.ID
						a.applySkinStudioID(&id)
						a.signals.Notify(kit.DomainSettings, kit.DomainTheme)
					})
				}
			})
		})
	}, nil)
}

func (a *view) buildTypographySection(m locales.Messages, diffLabels, widthLabels, todoPosLabels []string) {
	ss := a.settingsSignals()
	kit.SettingsSectionBlock(m.SettingsAppearanceTypographyGroup(), func() {
		kit.SettingsRowIcon(icons.Type, m.SettingsFontSizeTitle(), m.SettingsFontSizeDetail(), func() {
			fontSizeSig := watchFineSignal(ss.FontSize, func() float64 { return float64(a.prefs.FontSizeValue()) })
			form.NumberField(form.NumberFieldSpec{
				Key:   "set-fontsize",
				Label: m.SettingsFontSizeTitle(),
				Value: fontSizeSig,
				Min:   11,
				Max:   20,
				Step:  1,
				Unit:  "px",
				OnChange: func(v float64) {
					a.prefs.FontSize = int(math.Round(v))
					a.saveAndNotify(kit.DomainSettings)
				},
			})
		})
		if runtime.GOOS == "darwin" {
			kit.SettingsRowIcon(icons.Eye, m.SettingsFontSmoothingTitle(), m.SettingsFontSmoothingDetail(), func() {
				kit.SettingsSwitch("set-fontsmoothing", m.SettingsFontSmoothingTitle(), ss.FontSmoothing, func(on bool) {
					if a.host.SetFontSmoothingPreference != nil {
						a.host.SetFontSmoothingPreference(on, m.SettingsFontSmoothingRestartToast())
					}
					a.syncSettingsSignals()
					a.signals.Notify(kit.DomainSettings)
				})
			})
		}
		kit.SettingsRowIcon(icons.GitCompare, m.SettingsDiffMarkersTitle(), m.SettingsDiffMarkersDetail(), func() {
			diffSig := watchFineSignal(ss.DiffMarkers, func() int {
				if a.prefs.DiffMarkersMode() == "symbols" {
					return 1
				}
				return 0
			})
			anim.PlumeSegmented("set-diffmarkers", diffSig, diffLabels, false, func(idx int) {
				if idx == 1 {
					a.prefs.DiffMarkers = "symbols"
				} else {
					a.prefs.DiffMarkers = "color"
				}
				a.saveAndNotify(kit.DomainSettings)
			})
		})
		kit.SettingsRowIcon(icons.Columns, m.SettingsChatWidthTitle(), m.SettingsChatWidthDetail(), func() {
			widthSig := watchFineSignal(ss.WideChat, func() int {
				if a.prefs.WideChat {
					return 1
				}
				return 0
			})
			anim.PlumeSegmented("set-chatwidth", widthSig, widthLabels, false, func(idx int) {
				a.prefs.WideChat = idx == 1
				a.saveAndNotify(kit.DomainSettings)
			})
		})
		kit.SettingsRowIcon(icons.ListTodo, m.SettingsTodoPositionTitle(), m.SettingsTodoPositionDetail(), func() {
			todoSig := watchFineSignal(ss.TodoPosition, func() int {
				if a.prefs.TodoInTranscript() {
					return 1
				}
				return 0
			})
			anim.PlumeSegmented("set-todo-position", todoSig, todoPosLabels, false, func(idx int) {
				if idx == 1 {
					a.prefs.TodoPosition = "transcript"
				} else {
					a.prefs.TodoPosition = "corner"
				}
				a.saveAndNotify(kit.DomainSettings)
			})
		})
	})
}

func (a *view) buildMotionSection(m locales.Messages, runStyleLabels []string) {
	ss := a.settingsSignals()
	r := theme.Reader()
	kit.SettingsSectionBlock(m.SettingsAppearanceMotionGroup(), func() {
		kit.SettingsRowIcon(icons.Activity, m.SettingsRunningIndicatorTitle(), m.SettingsRunningIndicatorDetail(), func() {
			runSig := watchFineSignal(ss.RunningIndicator, func() int {
				if a.prefs.RunningIndicatorStyle() == "spinner" {
					return 1
				}
				return 0
			})
			anim.PlumeSegmented("set-runstyle", runSig, runStyleLabels, false, func(idx int) {
				a.prefs.RunningIndicator = kit.RunStyleValues[idx]
				a.saveAndNotify(kit.DomainSettings)
			})
		})
		kit.SettingsRowIcon(icons.Zap, m.SettingsAppearanceMotionEntryTitle(), m.SettingsAppearanceMotionEntryDetail(), func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text(func() string {
					snap := ss.InteractionMotion.Get()
					var sv appearance.View
					if a.appearanceView != nil {
						sv = a.appearanceView()
					}
					_, meta := prefs.ResolveMotionSnapshot(snap, sv, false)
					if meta.EffectiveSource == prefs.MotionCustom {
						return m.SettingsMotionPresetCustom()
					}
					if meta.SkinName != "" && (meta.EffectiveSource == prefs.MotionPlugin || meta.EffectiveSource == prefs.MotionSkin) {
						return meta.SkinName
					}
					switch meta.Preset {
					case motion.PresetBreathe:
						return m.SettingsMotionPresetBreathe()
					case motion.PresetFocus:
						return m.SettingsMotionPresetFocus()
					case motion.PresetInstant:
						return m.SettingsMotionPresetInstant()
					default:
						return m.SettingsMotionPresetClear()
					}
				}).Style(
					s.FontSize(12), s.SingleLine(true),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
				)
				kit.SettingsButton("appearance-open-motion", m.SettingsAppearanceMotionEntryAction(), func() {
					if a.openSettings != nil {
						a.openSettings(state.SecMotion)
					}
				})
			})
		})
		kit.SettingsRowIcon(icons.Hand, m.SettingsPointerCursorTitle(), m.SettingsPointerCursorDetail(), func() {
			kit.SettingsSwitch("set-pointer-cursor", m.SettingsPointerCursorTitle(), ss.UsePointerCursor, func(on bool) {
				a.prefs.UsePointerCursor = state.BoolPtr(on)
				a.saveAndNotify(kit.DomainSettings)
			})
		})
		kit.SettingsRowIcon(icons.RotateCcw, m.SettingsResetAppearanceTitle(), m.SettingsResetAppearanceDetail(), func() {
			kit.SettingsButton("reset-appearance", m.SettingsResetAppearanceButton(), func() {
				a.resetAllAppearanceDefaults(m)
			})
		})
	})
}

func (a *view) resetAllAppearanceDefaults(m locales.Messages) {
	a.settings.ColorPickerKey = ""
	a.prefs.Theme = string(mygo.ThemeSystem)
	a.prefs.LightAccentColor = ""
	a.prefs.DarkAccentColor = ""
	a.prefs.LightBackground = ""
	a.prefs.LightForeground = ""
	a.prefs.DarkBackground = ""
	a.prefs.DarkForeground = ""
	a.prefs.LightUIFont = ""
	a.prefs.DarkUIFont = ""
	a.settings.AppearanceFonts.UiFontEditing = false
	a.settings.AppearanceFonts.UiFontDraft = ""
	a.prefs.LightContrast = nil
	a.prefs.DarkContrast = nil
	a.prefs.UsePointerCursor = nil
	a.prefs.FontSize = 0
	a.prefs.WideChat = false
	a.prefs.TodoPosition = ""
	a.prefs.DiffMarkers = ""
	a.resetCodeAppearanceDefaults()
	a.prefs.RunningIndicator = ""
	a.prefs.ChatBackground = nil
	a.prefs.Grain = ""
	// 清空背景图偏好后再经 Host 撤下皮肤并触发 ClearBackdropCache 释放离屏烘焙纹理，防止弹出窗重绘旧图。
	a.applySkinStudioID(nil)
	if dir := a.dataDir; dir != "" {
		go func() { _, _ = background.PruneOrphans(dir) }()
	}
	a.prefs.Vibrancy = nil
	if a.appHost.SetVibrancy != nil {
		a.appHost.SetVibrancy(true)
	}
	a.prefs.FontSmoothing = state.BoolPtr(false)
	if a.appHost.SetFontSmoothing != nil {
		a.appHost.SetFontSmoothing(false)
	}
	a.setThemeSource(mygo.ThemeSystem)
	a.saveAndNotify()
	a.pushToast(ui.Toast{Title: m.SettingsResetAppearanceToast(), Type: "success"})
}
