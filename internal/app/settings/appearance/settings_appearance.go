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

	ss := a.app.SettingsSignals()
	kit.SettingsPageHeader(table.PageHeaderSpec{
		Key:      "appearance-header",
		Icon:     icons.Palette,
		Title:    func() string { return m.SettingsNavAppearance() },
		Subtitle: func() string { return m.SettingsAppearanceSubtitle() },
	})
	darkMemo := a.newDarkModeMemo()
	skinMemo := ui.NewMemo(func() skinBannerKey {
		_ = ss.Theme.Get()
		_ = a.app.Signals.Watch(kit.DomainTheme)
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
			a.app.Signals.Notify(kit.DomainSettings, kit.DomainTheme)
		})
	})
}

func (a *view) buildStaticSkinsSection(m locales.Messages) {
	hasStatic := ui.NewMemo(func() bool {
		_ = a.app.Signals.Watch(kit.DomainTheme)
		return len(a.app.Appearance.View.StaticSkins) > 0
	})
	ui.Show(hasStatic.Get, func() {
		kit.SettingsRowIcon(icons.Palette, m.SettingsAppearanceCurrentSkin(), m.SettingsAppearanceSubtitle(), func() {
			sel := form.Select(form.SelectSpec{
				Key:   "set-static-skin-select",
				Label: m.SettingsAppearanceCurrentSkin(),
				Value: func() string {
					_ = a.app.Signals.Watch(kit.DomainTheme)
					view := a.app.Appearance.View
					if sk, ok := view.ActiveSkin(); ok && view.Active.Source == appearance.SourceStatic {
						return sk.Name
					}
					return m.SkinStudioRestore()
				},
				Width: 186,
			})
			sel.Menu(func(menu *ui.Menu) {
				view := a.app.Appearance.View
				activeStaticID := ""
				if sk, ok := view.ActiveSkin(); ok && view.Active.Source == appearance.SourceStatic {
					activeStaticID = sk.ID
				}
				menu.Item(m.SkinStudioRestore()).Checked(activeStaticID == "").OnClick(func() {
					a.applySkinStudioID(nil)
					a.app.Signals.Notify(kit.DomainSettings, kit.DomainTheme)
				})
				for _, item := range view.StaticSkins {
					sk := item
					menu.Item(sk.Name).Checked(sk.ID == activeStaticID).OnClick(func() {
						id := sk.ID
						a.applySkinStudioID(&id)
						a.app.Signals.Notify(kit.DomainSettings, kit.DomainTheme)
					})
				}
			})
		})
	}, nil)
}

func (a *view) buildTypographySection(m locales.Messages, diffLabels, widthLabels, todoPosLabels []string) {
	ss := a.app.SettingsSignals()
	kit.SettingsSectionBlock(m.SettingsAppearanceTypographyGroup(), func() {
		kit.SettingsRowIcon(icons.Type, m.SettingsFontSizeTitle(), m.SettingsFontSizeDetail(), func() {
			fontSizeSig := watchFineSignal(ss.FontSize, func() float64 { return float64(a.app.Prefs.FontSizeValue()) })
			form.NumberField(form.NumberFieldSpec{
				Key:   "set-fontsize",
				Label: m.SettingsFontSizeTitle(),
				Value: fontSizeSig,
				Min:   11,
				Max:   20,
				Step:  1,
				Unit:  "px",
				OnChange: func(v float64) {
					a.app.Prefs.FontSize = int(math.Round(v))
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
					a.app.SyncSettingsSignals()
					a.app.Signals.Notify(kit.DomainSettings)
				})
			})
		}
		kit.SettingsRowIcon(icons.GitCompare, m.SettingsDiffMarkersTitle(), m.SettingsDiffMarkersDetail(), func() {
			diffSig := watchFineSignal(ss.DiffMarkers, func() int {
				if a.app.Prefs.DiffMarkersMode() == "symbols" {
					return 1
				}
				return 0
			})
			anim.PlumeSegmented("set-diffmarkers", diffSig, diffLabels, false, func(idx int) {
				if idx == 1 {
					a.app.Prefs.DiffMarkers = "symbols"
				} else {
					a.app.Prefs.DiffMarkers = "color"
				}
				a.saveAndNotify(kit.DomainSettings)
			})
		})
		kit.SettingsRowIcon(icons.Columns, m.SettingsChatWidthTitle(), m.SettingsChatWidthDetail(), func() {
			widthSig := watchFineSignal(ss.WideChat, func() int {
				if a.app.Prefs.WideChat {
					return 1
				}
				return 0
			})
			anim.PlumeSegmented("set-chatwidth", widthSig, widthLabels, false, func(idx int) {
				a.app.Prefs.WideChat = idx == 1
				a.saveAndNotify(kit.DomainSettings)
			})
		})
		kit.SettingsRowIcon(icons.ListTodo, m.SettingsTodoPositionTitle(), m.SettingsTodoPositionDetail(), func() {
			todoSig := watchFineSignal(ss.TodoPosition, func() int {
				if a.app.Prefs.TodoInTranscript() {
					return 1
				}
				return 0
			})
			anim.PlumeSegmented("set-todo-position", todoSig, todoPosLabels, false, func(idx int) {
				if idx == 1 {
					a.app.Prefs.TodoPosition = "transcript"
				} else {
					a.app.Prefs.TodoPosition = "corner"
				}
				a.saveAndNotify(kit.DomainSettings)
			})
		})
	})
}

func (a *view) buildMotionSection(m locales.Messages, runStyleLabels []string) {
	ss := a.app.SettingsSignals()
	r := theme.Reader()
	kit.SettingsSectionBlock(m.SettingsAppearanceMotionGroup(), func() {
		kit.SettingsRowIcon(icons.Activity, m.SettingsRunningIndicatorTitle(), m.SettingsRunningIndicatorDetail(), func() {
			runSig := watchFineSignal(ss.RunningIndicator, func() int {
				if a.app.Prefs.RunningIndicatorStyle() == "spinner" {
					return 1
				}
				return 0
			})
			anim.PlumeSegmented("set-runstyle", runSig, runStyleLabels, false, func(idx int) {
				a.app.Prefs.RunningIndicator = kit.RunStyleValues[idx]
				a.saveAndNotify(kit.DomainSettings)
			})
		})
		kit.SettingsRowIcon(icons.Zap, m.SettingsAppearanceMotionEntryTitle(), m.SettingsAppearanceMotionEntryDetail(), func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text(func() string {
					snap := ss.InteractionMotion.Get()
					_, meta := prefs.ResolveMotionSnapshot(snap, a.app.Appearance.View, false)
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
					a.app.OpenSettings(state.SecMotion)
				})
			})
		})
		kit.SettingsRowIcon(icons.Hand, m.SettingsPointerCursorTitle(), m.SettingsPointerCursorDetail(), func() {
			kit.SettingsSwitch("set-pointer-cursor", m.SettingsPointerCursorTitle(), ss.UsePointerCursor, func(on bool) {
				a.app.Prefs.UsePointerCursor = state.BoolPtr(on)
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
	a.app.Settings.ColorPickerKey = ""
	a.app.Prefs.Theme = string(mygo.ThemeSystem)
	a.app.Prefs.LightAccentColor = ""
	a.app.Prefs.DarkAccentColor = ""
	a.app.Prefs.LightBackground = ""
	a.app.Prefs.LightForeground = ""
	a.app.Prefs.DarkBackground = ""
	a.app.Prefs.DarkForeground = ""
	a.app.Prefs.LightUIFont = ""
	a.app.Prefs.DarkUIFont = ""
	a.app.Settings.AppearanceFonts.UiFontEditing = false
	a.app.Settings.AppearanceFonts.UiFontDraft = ""
	a.app.Prefs.LightContrast = nil
	a.app.Prefs.DarkContrast = nil
	a.app.Prefs.UsePointerCursor = nil
	a.app.Prefs.FontSize = 0
	a.app.Prefs.WideChat = false
	a.app.Prefs.TodoPosition = ""
	a.app.Prefs.DiffMarkers = ""
	a.resetCodeAppearanceDefaults()
	a.app.Prefs.RunningIndicator = ""
	a.app.Prefs.ChatBackground = nil
	a.app.Prefs.Grain = ""
	// 清空背景图偏好后再经 Host 撤下皮肤并触发 ClearBackdropCache 释放离屏烘焙纹理，防止弹出窗重绘旧图。
	a.applySkinStudioID(nil)
	if dir := a.app.DataDir; dir != "" {
		go func() { _, _ = background.PruneOrphans(dir) }()
	}
	a.app.Prefs.Vibrancy = nil
	if a.app.Host.SetVibrancy != nil {
		a.app.Host.SetVibrancy(true)
	}
	a.app.Prefs.FontSmoothing = state.BoolPtr(false)
	if a.app.Host.SetFontSmoothing != nil {
		a.app.Host.SetFontSmoothing(false)
	}
	a.setThemeSource(mygo.ThemeSystem)
	a.saveAndNotify()
	a.app.PushToast(ui.Toast{Title: m.SettingsResetAppearanceToast(), Type: "success"})
}
