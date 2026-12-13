// settings_appearance_theme.go 渲染外观页独立浅/深色配色预设、自定义三色（强调色/背景/前景）、安全取色浮层与皮肤只读态。
package appearance

import (
	"fmt"
	"math"
	"runtime"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/theme"
)

func presetAt(darkMode bool, idx int) theme.AppearancePreset {
	if darkMode {
		return theme.DarkAppearancePresets[idx]
	}
	return theme.LightAppearancePresets[idx]
}

func (a *view) buildThemeAndColorsSections(m locales.Messages, darkMemo *ui.Memo[bool], skinMemo *ui.Memo[skinBannerKey]) {
	// 1. 主题缩略图卡片组（跟随系统 / 浅色 / 深色）：零重建，局部样式与画布响应主题/取色变化。
	a.buildThemeSourceCards(m, darkMemo, skinMemo)

	// 2. 当前浅色/深色主题独立配色卡片：零外层 DynamicOn 重建，切浅/深主题、调色、拖滑块、输入字体均原位响应。
	a.buildModeColorSection(m, darkMemo, skinMemo)
}

func (a *view) readModeColors(r ui.Reader[theme.Palette], darkMode, hasSkin bool) (accentHex, bgHex, fgHex string) {
	if hasSkin {
		cur := r.Peek()
		return form.ColorToHex(cur.Accent), form.ColorToHex(cur.Shell), form.ColorToHex(cur.Ink)
	}
	accentHex = a.prefs.AccentHexFor(darkMode)
	if darkMode {
		return accentHex, a.prefs.DarkBgHex(), a.prefs.DarkFgHex()
	}
	return accentHex, a.prefs.LightBgHex(), a.prefs.LightFgHex()
}

func buildReactiveAppearanceSection(r ui.Reader[theme.Palette], titleFn func() string, rows func()) {
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	ui.Column().Style(s.Width(s.Fill), s.Gap(theme.Space8)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(0, theme.Space2), s.Gap(theme.Space8)).Children(func() {
			ui.Text(titleFn).Style(s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.Grow(1), s.MinWidth(0), s.TextColor(inkMuted))
		})
		ui.Column().Style(
			s.Width(s.Fill), s.BorderWidth(1), s.Gap(1), s.Overflow(s.Clip),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
			}),
		).Dividers(s.Rule{Width: 1, Color: s.Palette.Border}).Children(rows)
	})
}

func buildReactiveAppearanceRow(r ui.Reader[theme.Palette], titleFn func() string, control func()) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	ui.Row().Style(
		s.Width(s.Fill), s.Wrap(true), s.Padding(14, theme.Space16),
		s.GapX(theme.Space16), s.GapY(theme.Space10), s.Align(s.Center),
	).Children(func() {
		ui.Column().Style(s.Grow(1), s.Basis(180), s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Gap(3)).Children(func() {
			ui.Text(titleFn).Style(s.FontSize(theme.FontBody), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
		})
		if control != nil {
			ui.Box().Style(s.NoShrink(true), s.MaxWidth(s.Percent(100))).Children(control)
		}
	})
}

func (a *view) buildModeColorSection(m locales.Messages, darkMemo *ui.Memo[bool], skinMemo *ui.Memo[skinBannerKey]) {
	r := theme.Reader()
	ss := a.settingsSignals()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	type colorSyncKey struct {
		dark   bool
		colors state.AppearanceColorsSnap
		skin   skinBannerKey
	}
	colorSyncMemo := ui.NewMemo(func() colorSyncKey {
		return colorSyncKey{dark: darkMemo.Get(), colors: ss.ModeColors.Get(), skin: skinMemo.Get()}
	})
	type contrastSyncKey struct {
		dark  bool
		prefs state.AppearanceModeSnap
	}
	contrastSyncMemo := ui.NewMemo(func() contrastSyncKey {
		return contrastSyncKey{dark: darkMemo.Get(), prefs: ss.ModePrefs.Get()}
	})

	buildReactiveAppearanceSection(r, func() string {
		if darkMemo.Get() {
			return m.SettingsAppearanceDarkThemeGroup()
		}
		return m.SettingsAppearanceLightThemeGroup()
	}, func() {
		buildReactiveAppearanceRow(r, func() string {
			if skinMemo.Get().hasSkin {
				return m.SettingsAppearanceCurrentSkin()
			}
			return m.SettingsAppearancePresetLabel()
		}, func() {
			ui.Show(func() bool { return skinMemo.Get().hasSkin }, func() {
				ui.Text(func() string { return skinMemo.Get().skinName }).Style(s.FontSize(12.5), s.TextColor(ink))
			}, func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					for i := range theme.LightAppearancePresets {
						idx := i
						labelFn := func() string { return presetAt(darkMemo.Get(), idx).Label }
						primitive.ClickableBox(primitive.ClickableBoxSpec{
							Key:     fmt.Sprintf("color-preset-slot-%d", idx),
							Label:   labelFn,
							Tooltip: labelFn,
							Tone:    primitive.ToneBare,
							Radius:  primitive.RadiusSM,
							Width:   24,
							Height:  24,
							Justify: s.Center,
							Align:   s.Center,
							ExtraStyle: []s.Attr{
								s.Dynamic(func() s.Attr {
									dark := darkMemo.Get()
									_ = ss.ModeColors.Get()
									cur := r.Get()
									pr := presetAt(dark, idx)
									accentHex, bgHex, fgHex := a.readModeColors(r, dark, false)
									if accentHex == pr.Accent && bgHex == pr.Bg && fgHex == pr.Fg {
										return s.Of(s.BorderWidth(2), s.BorderColor(cur.Ink))
									}
									return s.BorderWidth(0)
								}),
							},
							OnClick: func() {
								dark := darkMemo.Peek()
								pr := presetAt(dark, idx)
								if dark {
									a.prefs.DarkAccentColor = pr.Accent
									a.prefs.DarkBackground = pr.Bg
									a.prefs.DarkForeground = pr.Fg
								} else {
									a.prefs.LightAccentColor = pr.Accent
									a.prefs.LightBackground = pr.Bg
									a.prefs.LightForeground = pr.Fg
								}
								a.saveAndNotify()
							},
							Children: func(_ primitive.InteractiveState) {
								ui.Box().Style(
									s.Width(16), s.Height(16), s.BorderWidth(1),
									s.Background(func() s.Color { return presetAt(darkMemo.Get(), idx).Preview }),
									theme.StyleOf(r, func(cur theme.Palette) s.Attr {
										return s.Of(s.Radius(cur.RXS), s.BorderColor(cur.Ink.Alpha(0.15)))
									}),
								)
							},
						})
					}
				})
			})
		})

		colorReader := func(slot int) func() string {
			return func() string {
				accent, bg, fg := a.readModeColors(r, darkMemo.Peek(), skinMemo.Peek().hasSkin)
				switch slot {
				case 0:
					return accent
				case 1:
					return bg
				default:
					return fg
				}
			}
		}
		buildColorRow := func(key, title string, slot int) {
			kit.SettingsRow(title, "", func() {
				ui.Show(func() bool { return skinMemo.Get().hasSkin }, func() {
					buildColorFieldWithPicker(a, key+"-ro", title, colorSyncMemo, colorReader(slot), true, nil)
				}, func() {
					buildColorFieldWithPicker(a, key, title, colorSyncMemo, colorReader(slot), false, func(hex string) {
						a.setModeColor(darkMemo.Peek(), slot, hex)
					})
				})
			})
		}
		buildColorRow("set-color-accent", m.SettingsAccentTitle(), 0)
		buildColorRow("set-color-bg", m.SettingsAppearanceBackground(), 1)
		buildColorRow("set-color-fg", m.SettingsAppearanceForeground(), 2)

		a.buildUIFontRow(m, darkMemo)

		kit.SettingsRow(m.SettingsContrastTitle(), m.SettingsContrastDetail(), func() {
			contrastSig := watchFineSignal(contrastSyncMemo, func() float64 {
				return a.prefs.ContrastValueFor(darkMemo.Peek())
			})
			ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
				ui.Show(func() bool { return !skinMemo.Get().hasSkin }, func() {
					form.Slider(form.SliderSpec{
						Key:   "set-contrast",
						Label: m.SettingsContrastTitle(),
						Value: contrastSig,
						Min:   0,
						Max:   1,
						OnChange: func(next float64) {
							rounded := math.Round(next*100) / 100
							if darkMemo.Peek() {
								a.prefs.DarkContrast = &rounded
							} else {
								a.prefs.LightContrast = &rounded
							}
							a.saveAndNotify()
						},
					})
				})
				ui.Text(func() string {
					return fmt.Sprintf("%d%%", int(math.Round(contrastSig.Get()*100)))
				}).Style(s.FontSize(12), s.TextColor(inkMuted), s.FontFeatures("tnum"), s.Width(34))
			})
		})

		if runtime.GOOS == "darwin" {
			kit.SettingsRow(m.SettingsVibrancyTitle(), m.SettingsVibrancyDetail(), func() {
				kit.SettingsSwitch("set-vibrancy", m.SettingsVibrancyTitle(), ss.Vibrancy, func(on bool) {
					if a.host.SetWindowVibrancy != nil {
						a.host.SetWindowVibrancy(on)
					}
					a.syncSettingsSignals()
					a.signals.Notify(kit.DomainSettings, kit.DomainTheme)
				})
			})
		}
	})
}

func (a *view) setModeColor(darkMode bool, slot int, hex string) {
	switch {
	case darkMode && slot == 0:
		a.prefs.DarkAccentColor = hex
	case darkMode && slot == 1:
		a.prefs.DarkBackground = hex
	case darkMode:
		a.prefs.DarkForeground = hex
	case slot == 0:
		a.prefs.LightAccentColor = hex
	case slot == 1:
		a.prefs.LightBackground = hex
	default:
		a.prefs.LightForeground = hex
	}
	a.saveAndNotify()
}

func (a *view) colorPickerAnchorFor(key string) *ui.Element {
	if a.settings.ColorPickerAnchors == nil {
		a.settings.ColorPickerAnchors = map[string]*ui.Element{}
	}
	h := a.settings.ColorPickerAnchors[key]
	if h == nil {
		h = &ui.Element{}
		a.settings.ColorPickerAnchors[key] = h
	}
	return h
}

func buildColorFieldWithPicker[S comparable](
	a *view,
	key, label string,
	watchSrc ui.Reader[S],
	readHex func() string,
	readOnly bool,
	onChange func(string),
) {
	ss := a.settingsSignals()
	anchor := a.colorPickerAnchorFor(key)
	hexSig := watchFineSignal(watchSrc, readHex)
	_, trigger := form.ColorField(form.ColorFieldSpec{
		Key:      key,
		Label:    label,
		Value:    hexSig,
		ReadOnly: readOnly,
		OnChange: onChange,
		OnPickClick: func() {
			if a.settings.ColorPickerKey == key {
				a.settings.ColorPickerKey = ""
			} else {
				a.settings.ColorPickerKey = key
			}
			a.syncSettingsSignals()
			a.signals.Notify(kit.DomainSettings)
		},
	})
	trigger.Ref(anchor)
	if readOnly {
		return
	}
	overlay.PopoverHost(func() bool { return ss.ColorPickerKey.Get() == key }, overlay.PopoverHostOptions{}, func() {
		a.renderColorPickerPopover(*anchor, key, label, hexSig, onChange)
	})
}

func (a *view) renderColorPickerPopover(anchor ui.Element, key, label string, hexSig *ui.Signal[string], onChange func(string)) {
	parseColor := func(raw string) s.Color {
		return theme.ParseHexOr(raw, theme.AccentBlue)
	}
	colSig := ui.NewSignal(parseColor(hexSig.Peek()))
	firstSync := true
	ui.Watch(hexSig.Get, func(nextHex, _ string) {
		if firstSync {
			firstSync = false
			return
		}
		if nextCol := parseColor(nextHex); colSig.Peek() != nextCol {
			colSig.Set(nextCol)
		}
	})
	overlay.Popover(overlay.PopoverSpec{
		Key:         "popover-" + key,
		Anchor:      anchor,
		Placement:   overlay.PlacementBottom,
		Align:       overlay.AlignEnd,
		Width:       248,
		Surface:     overlay.SurfacePanel,
		ClosePolicy: overlay.KeepOpen,
		Role:        ui.RoleDialog,
		Label:       func() string { return label },
		OnClose: func() {
			if a.settings.ColorPickerKey == key {
				a.settings.ColorPickerKey = ""
				a.syncSettingsSignals()
				a.signals.Notify(kit.DomainSettings)
			}
		},
		Body: func(ui.Element) {
			ui.Box().Style(s.Width(s.Fill), s.Padding(10)).Children(func() {
				ui.ColorPicker(colSig).Key("cp-" + key).OnChange(func() {
					col := colSig.Peek()
					col.A = 255
					if nextHex := form.ColorToHex(col); onChange != nil && nextHex != hexSig.Peek() {
						hexSig.Set(nextHex)
						onChange(nextHex)
					}
				})
			})
		},
	})
}
