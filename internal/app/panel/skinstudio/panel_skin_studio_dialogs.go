// panel_skin_studio_dialogs.go 渲染换肤工坊的「保存当前外观」「导入新作品」和「删除确认」模态弹窗。
package skinstudio

import (
	"strings"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/core/skinstudio"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/tokens/theme"
)

func (a *view) hasSkinStudioChildDialog() bool {
	return a.skinStudio.SaveDialogOpen || a.skinStudio.ImportDialogOpen || a.skinStudio.RemoveConfirm != nil
}

func (a *view) hasSkinStudioDialog() bool {
	return a.skinStudio.DialogOpen || a.hasSkinStudioChildDialog()
}

func (a *view) buildSkinStudioDialogs() {
	ui.Show(func() bool {
		_ = a.signals.Watch(kit.DomainOverlays)
		return a.skinStudio.SaveDialogOpen
	}, func() {
		a.buildSkinStudioSaveDialog()
	})
	ui.Show(func() bool {
		_ = a.signals.Watch(kit.DomainOverlays)
		return a.skinStudio.ImportDialogOpen
	}, func() {
		a.buildSkinStudioImportDialog()
	})
	ui.Show(func() bool {
		_ = a.signals.Watch(kit.DomainOverlays)
		return a.skinStudio.RemoveConfirm != nil
	}, func() {
		a.buildSkinStudioRemoveDialog()
	})
}

func (a *view) buildSkinStudioSaveDialog() {
	c := ui.Current()
	pal := theme.Reader()
	msgsFn := func() locales.Messages { return locales.In(c.Locale()) }
	ink := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })
	nameSig := ui.NewSignal(a.skinStudio.SaveName)
	firstName := true
	ui.Watch(func() string {
		_ = a.signals.Watch(kit.DomainOverlays)
		return a.skinStudio.SaveName
	}, func(v, _ string) {
		if firstName {
			firstName = false
			return
		}
		if nameSig.Peek() != v {
			nameSig.Set(v)
		}
	})

	isValid := func(raw string) bool {
		trimmed := strings.TrimSpace(raw)
		return trimmed != "" && utf8.RuneCountInString(trimmed) <= 80 && a.skinStudio.LoadErr == nil
	}
	saveDisabled := ui.NewMemo(func() bool {
		_ = a.signals.Watch(kit.DomainOverlays)
		return !isValid(nameSig.Get())
	})
	closeDialog := func() {
		a.skinStudio.SaveDialogOpen = false
		a.skinStudio.ActionErr = nil
		a.signals.Notify(kit.DomainOverlays)
	}
	submit := func() {
		trimmed := strings.TrimSpace(nameSig.Peek())
		a.skinStudio.SaveName = nameSig.Peek()
		if isValid(trimmed) {
			a.saveCurrentSkinStudio(trimmed)
		}
	}

	kit.ModalDialog(kit.ModalDialogSpec{
		BackdropKey: "skin-save-backdrop",
		DialogKey:   "skin-save-dialog",
		Label:       locales.SkinStudioSaveTitle,
		Width:       420,
		MinWidth:    320,
		EstHeight:   250,
		OnClose:     closeDialog,
		Body: func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(20), s.Gap(12)).Children(func() {
				ui.Text(locales.SkinStudioSaveTitle).Style(s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold), s.TextColor(ink))
				ui.Text(locales.SkinStudioSaveDetail).Style(s.FontSize(theme.FontControl), s.TextColor(inkMuted))

				ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
					ui.Text(locales.SkinStudioNameLabel).Style(s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
					inp := ui.TextInputBase(nameSig).
						Placeholder(locales.SkinStudioNamePlaceholder).
						OnChange(func() { a.skinStudio.SaveName = nameSig.Peek() }).
						OnSubmit(submit)
					inp.Key("skin-save-name-input").
						Style(
							s.Width(s.Fill), s.Height(theme.HeightForm), s.Padding(0, 10), s.BorderWidth(1),
							s.FontSize(theme.FontControl), s.TextColor(ink), s.CaretColor(ink), s.PlaceholderColor(inkFaint),
							theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
								return s.Of(s.Radius(cur.RBtn), s.Background(cur.Input), s.BorderColor(cur.Line), s.Focused(s.BorderColor(cur.Accent)))
							}),
						).
						Label(locales.SkinStudioNameLabel).
						Ref(&a.skinStudio.SaveInputHandle)
					if a.skinStudio.SaveFocusPending {
						a.skinStudio.SaveFocusPending = false
						inp.AutoFocus()
					}
					ui.Text(locales.SkinStudioNameHint).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint))
				})

				ui.Show(func() bool {
					_ = a.signals.Watch(kit.DomainOverlays)
					return a.skinStudio.ActionErr != nil
				}, func() {
					ui.Text(func() string {
						_ = a.signals.Watch(kit.DomainOverlays)
						return skinStudioErrorText(msgsFn(), a.skinStudio.ActionErr)
					}).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Danger })))
				})

				ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8), s.Padding(4, 0, 0, 0)).Children(func() {
					action.Button(action.ButtonSpec{
						Key:     "skin-save-cancel",
						Label:   locales.CommonCancel,
						Tone:    action.ToneSecondary,
						Size:    action.SizeXL,
						OnClick: closeDialog,
					})
					action.Button(action.ButtonSpec{
						Key:      "skin-save-submit",
						Label:    locales.SkinStudioSaveButton,
						Tone:     action.TonePrimary,
						Size:     action.SizeXL,
						Disabled: saveDisabled.Get,
						OnClick:  submit,
					})
				})
			})
		},
	})
}

func (a *view) buildSkinStudioImportDialog() {
	c := ui.Current()
	pal := theme.Reader()
	msgsFn := func() locales.Messages { return locales.In(c.Locale()) }
	ink := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })
	srcSig := ui.NewSignal(a.skinStudio.ImportSource)
	firstSrc := true
	ui.Watch(func() string {
		_ = a.signals.Watch(kit.DomainOverlays)
		return a.skinStudio.ImportSource
	}, func(v, _ string) {
		if firstSrc {
			firstSrc = false
			return
		}
		if srcSig.Peek() != v {
			srcSig.Set(v)
		}
	})

	type importParseSnap struct {
		skin     *skinstudio.Skin
		parseErr string
		canApply bool
	}
	parseMemo := ui.NewMemo(func() importParseSnap {
		_ = a.signals.Watch(kit.DomainOverlays)
		src := strings.TrimSpace(srcSig.Get())
		if src == "" {
			return importParseSnap{}
		}
		sk, err := parseSkinStudioJSON(src)
		if err != nil {
			return importParseSnap{parseErr: skinStudioErrorText(msgsFn(), err)}
		}
		return importParseSnap{skin: &sk, canApply: a.skinStudio.LoadErr == nil}
	})
	importDisabled := ui.NewMemo(func() bool { return !parseMemo.Get().canApply })

	closeDialog := func() {
		a.skinStudio.ImportDialogOpen = false
		a.skinStudio.ImportSource = ""
		a.skinStudio.ActionErr = nil
		a.signals.Notify(kit.DomainOverlays)
	}
	submit := func() {
		raw := strings.TrimSpace(srcSig.Peek())
		a.skinStudio.ImportSource = srcSig.Peek()
		if raw == "" || a.skinStudio.LoadErr != nil {
			return
		}
		if _, err := parseSkinStudioJSON(raw); err == nil {
			a.importSkinStudioJSON(raw)
		}
	}

	kit.ModalDialog(kit.ModalDialogSpec{
		BackdropKey: "skin-import-backdrop",
		DialogKey:   "skin-import-dialog",
		Label:       locales.SkinStudioImportTitle,
		Width:       520,
		MinWidth:    340,
		EstHeight:   460,
		OnClose:     closeDialog,
		Body: func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(20), s.Gap(12)).Children(func() {
				ui.Text(locales.SkinStudioImportTitle).Style(s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold), s.TextColor(ink))
				ui.Text(locales.SkinStudioImportDetail).Style(s.FontSize(theme.FontControl), s.LineHeight(1.45), s.TextColor(inkMuted))

				ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
					ui.Text(locales.SkinStudioJsonLabel).Style(s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
					area := ui.TextAreaBase(srcSig).
						Lines(5, 8).
						Placeholder(locales.SkinStudioJsonPlaceholder).
						OnChange(func() { a.skinStudio.ImportSource = srcSig.Peek() })
					area.Key("skin-import-json-input").
						Style(
							s.Width(s.Fill), s.Padding(10, 12), s.BorderWidth(1),
							s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(ink), s.CaretColor(ink), s.PlaceholderColor(inkFaint),
							theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
								return s.Of(s.Radius(cur.RBtn), s.Background(cur.Input), s.BorderColor(cur.Line), s.Focused(s.BorderColor(cur.Accent)))
							}),
						).
						Label(locales.SkinStudioJsonLabel).
						Ref(&a.skinStudio.ImportInputHandle)
					if a.skinStudio.ImportFocusPend {
						a.skinStudio.ImportFocusPend = false
						area.AutoFocus()
					}
					ui.Text(locales.SkinStudioJsonHint).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint))
				})

				ui.Show(func() bool { return parseMemo.Get().parseErr != "" }, func() {
					ui.Text(func() string { return parseMemo.Get().parseErr }).Style(
						s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Danger })),
					)
				})
				ui.DynamicOn(func() *skinstudio.Skin {
					return parseMemo.Get().skin
				}, func(parsedSkin *skinstudio.Skin) {
					if parsedSkin == nil {
						return
					}
					modeLabel := func() string {
						if parsedSkin.Base == "dark" {
							return locales.SettingsThemeDark()
						}
						return locales.SettingsThemeLight()
					}
					ui.Column().Key("skin-import-preview").Style(
						s.Width(200), s.BorderWidth(1), s.Overflow(s.Clip),
						theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RCard), s.BorderColor(cur.Line), s.Background(cur.Card))
						}),
					).Children(func() {
						buildSkinThumb("skin-import-thumb", *parsedSkin, skinStudioThumbHeight)
						ui.Row().Style(
							s.Width(s.Fill), s.MinHeight(skinStudioNameHeight), s.Padding(6, 10),
							s.Align(s.Center), s.Gap(6),
						).Children(func() {
							ui.Text(parsedSkin.Name).Style(s.FontSize(theme.FontControl), s.TextColor(ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
							ui.Text(modeLabel).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.SingleLine(true), s.NoShrink(true))
						})
					})
				})
				ui.Show(func() bool {
					_ = a.signals.Watch(kit.DomainOverlays)
					return a.skinStudio.ActionErr != nil
				}, func() {
					ui.Text(func() string {
						_ = a.signals.Watch(kit.DomainOverlays)
						return skinStudioErrorText(msgsFn(), a.skinStudio.ActionErr)
					}).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Danger })))
				})

				ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8), s.Padding(4, 0, 0, 0)).Children(func() {
					action.Button(action.ButtonSpec{
						Key:     "skin-import-cancel",
						Label:   locales.CommonCancel,
						Tone:    action.ToneSecondary,
						Size:    action.SizeXL,
						OnClick: closeDialog,
					})
					action.Button(action.ButtonSpec{
						Key:      "skin-import-submit",
						Label:    locales.SkinStudioImportApply,
						Tone:     action.TonePrimary,
						Size:     action.SizeXL,
						Disabled: importDisabled.Get,
						OnClick:  submit,
					})
				})
			})
		},
	})
}

func (a *view) buildSkinStudioRemoveDialog() {
	target := a.skinStudio.RemoveConfirm
	if target == nil {
		return
	}
	id := target.ID
	// ConfirmDialog 的标题/说明/按钮文案在浮层 body 内才使用、只收 string，语言作为 DynamicOn 键传入。
	ui.DynamicOn(ui.Current().Locale, func(locale string) {
		m := locales.In(locale)
		name := SkinStudioDisplayName(m, *target)
		detail := m.SkinStudioRemoveDetail()
		if cur, ok := a.activeStudioSkin(); ok && cur.ID == target.ID {
			detail = m.SkinStudioRemoveActiveDetail()
		}
		title := m.SkinStudioRemoveTitle(name)
		kit.ConfirmDialog(kit.ConfirmDialogSpec{
			BackdropKey:  "skin-remove-backdrop",
			DialogKey:    "skin-remove-dialog",
			Label:        title,
			Width:        380,
			MinWidth:     300,
			EstHeight:    190,
			Title:        title,
			Detail:       detail,
			CancelKey:    "skin-remove-cancel",
			ConfirmKey:   "skin-remove-confirm",
			ConfirmLabel: m.SkinStudioRemove(),
			ConfirmTone:  kit.DialogToneDanger,
			OnCancel: func() {
				a.skinStudio.RemoveConfirm = nil
				a.signals.Notify(kit.DomainOverlays)
			},
			OnConfirm: func() { a.removeSkinStudioID(id) },
		})
	})
}
