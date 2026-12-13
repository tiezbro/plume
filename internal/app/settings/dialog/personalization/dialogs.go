// dialogs.go 渲染个性化设置页的浮层：语气下拉菜单、640px 预设编辑模态框（含原地放弃确认）以及删除/恢复默认确认弹窗。
package personalization

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/core/agent/prompt"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

var allToneChoices = []prompt.Tone{
	prompt.ToneFriendly,
	prompt.ToneProfessional,
	prompt.ToneConcise,
	prompt.ToneCandid,
	prompt.ToneHumorous,
}

// BuildOverlays 挂载个性化设置页的全部响应式子浮层。
func BuildOverlays(m locales.Messages, st *State, host Host) {
	if st == nil {
		return
	}
	st.mount(host)

	overlay.PopoverHost(st.toneMenuOpenSig.Get, overlay.PopoverHostOptions{}, func() {
		buildTonePopover(m, st, host)
	})
	ui.Show(st.editorOpenSig, func() {
		ui.DynamicOn(st.editorRev.Get, func(uint64) {
			buildPresetEditorDialog(m, st, host)
		})
	})
	ui.Show(st.resetOpenSig, func() {
		ui.DynamicOn(st.resetRev.Get, func(uint64) {
			buildResetConfirmDialog(m, st, host)
		})
	})
	ui.Show(st.deleteOpenSig, func() {
		ui.DynamicOn(st.deleteRev.Get, func(uint64) {
			buildDeleteConfirmDialog(m, st, host)
		})
	})
}

func buildTonePopover(m locales.Messages, st *State, host Host) {
	cur := st.toneSig.Peek()
	if cur == "" {
		cur = prompt.ToneFriendly
	}
	overlay.Popover(overlay.PopoverSpec{
		Key:       "pers-tone-popover",
		Anchor:    st.ToneAnchor,
		Placement: overlay.PlacementBottom,
		Align:     overlay.AlignEnd,
		Width:     220,
		MaxHeight: overlay.PopoverMaxHeight,
		Surface:   overlay.SurfaceMenu,
		Role:      ui.RoleMenu,
		Label:     func() string { return m.PersonalizationToneTitle() },
		OnClose: func() {
			st.setToneMenuOpen(false)
		},
		Body: func(_ ui.Element) {
			for _, tc := range allToneChoices {
				tone := tc
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:              "pers-tone-opt-" + string(tone),
					Title:            toneLabel(tone, m),
					Selected:         func() bool { return cur == tone },
					ReserveCheckSlot: true,
					OnClick: func() {
						st.toneSig.Set(tone)
						st.setToneMenuOpen(false)
						if host.SelectTone != nil {
							host.SelectTone(tone)
						}
					},
				})
			}
		},
	})
}

func buildPresetEditorDialog(m locales.Messages, st *State, host Host) {
	ed := st.Editor
	if ed == nil {
		return
	}
	errSig := ui.NewSignal(ed.Error)
	confirmCancelSig := ui.NewSignal(ed.ConfirmCancel)

	closeKeepingDraft := func() {
		st.StashEditorDraft()
		st.closeEditor()
	}
	submit := func() {
		ed.Error = ""
		errSig.Set("")
		if host.SavePreset == nil {
			st.ClearDraft(ed.DraftKey)
			st.closeEditor()
			return
		}
		if _, err := host.SavePreset(prompt.SavePresetInput{
			ID:         ed.EditID,
			Name:       ed.Name,
			Identity:   ed.Identity,
			Guidelines: ed.Guidelines,
		}); err != nil {
			ed.Error = err.Error()
			errSig.Set(ed.Error)
			return
		}
		st.ClearDraft(ed.DraftKey)
		st.closeEditor()
		if host.LoadPresets != nil {
			st.PresetsView = host.LoadPresets()
		}
		st.notifyPresets()
	}

	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })

	overlay.ModalDialog(overlay.ModalDialogSpec{
		BackdropKey: "pers-editor-backdrop",
		DialogKey:   "pers-editor-dialog",
		Label:       func() string { return ed.Title },
		Width:       640,
		OnClose:     closeKeepingDraft,
		Body: func() {
			ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(theme.Space20), s.Gap(theme.Space16)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(4)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
						ui.Icon(icons.Sparkles).Style(s.Width(16), s.Height(16), s.TextColor(inkMuted), s.NoShrink(true))
						ui.Text(ed.Title).Style(s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold), s.TextColor(ink))
					})
					if ed.Builtin {
						ui.Text(m.PromptPresetBuiltinNote()).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(inkMuted))
					}
				})

				layout.NativeScroll("pers-ed-scroll", nil, layout.NativeScrollOptions{
					TopInset:    4,
					BottomInset: func() float32 { return 4 },
				}, func() {
					buildPresetEditorFields(r, m, ed, errSig, confirmCancelSig)
				})

				buildPresetEditorFooter(r, m, st, ed, confirmCancelSig, submit)
			})
		},
	})
}

func buildPresetEditorFields(r ui.Reader[theme.Palette], m locales.Messages, ed *EditorSession, errSig *ui.Signal[string], confirmCancelSig *ui.Signal[bool]) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })
	nameSig := ui.NewSignal(ed.Name)
	idSig := ui.NewSignal(ed.Identity)
	guideSig := ui.NewSignal(ed.Guidelines)

	clearTransient := func() {
		if ed.Error != "" {
			ed.Error = ""
			errSig.Set("")
		}
		if ed.ConfirmCancel {
			ed.ConfirmCancel = false
			confirmCancelSig.Set(false)
		}
	}

	fieldBoxAttr := s.Of(
		s.Width(s.Fill), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Radius(cur.RBtn), s.Background(cur.Input), s.BorderColor(cur.Line),
				s.Hover(s.BorderColor(cur.InkFaint.Alpha(0.55))),
				s.FocusWithin(s.BorderColor(cur.Accent.Alpha(0.55))),
				theme.HoverWithAttr(motion.FieldFocusSpec(), cur.Animating),
			)
		}),
	)

	ui.Column().Style(s.Width(s.Fill), s.Gap(theme.Space16)).Children(func() {
		if !ed.Builtin {
			ui.Column().Key("pers-ed-name-wrap").Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
				ui.Text(m.PromptPresetNameLabel()).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
				ui.Row().Key("pers-ed-name-box").Style(fieldBoxAttr, s.Height(theme.HeightForm), s.Padding(0, theme.Space10), s.Align(s.Center)).Children(func() {
					in := ui.TextInputBase(nameSig).
						OnChange(func() {
							ed.Name = nameSig.Peek()
							clearTransient()
						}).
						Key("pers-ed-name-in").
						Label(m.PromptPresetNameLabel()).
						Style(s.FontSize(theme.FontControl), s.TextColor(ink), s.Grow(1), s.MinWidth(0)).
						ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
					if ed.FocusField {
						ed.FocusField = false
						in.AutoFocus()
					}
				})
			})
		}

		ui.Column().Key("pers-ed-id-wrap").Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
			ui.Text(m.PromptPresetIdentityLabel()).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
			ui.Box().Key("pers-ed-id-box").Style(fieldBoxAttr, s.Padding(theme.Space8, theme.Space10)).Children(func() {
				ta := ui.TextAreaBase(idSig).
					Placeholder(m.PromptPresetIdentityHint()).
					OnChange(func() {
						ed.Identity = idSig.Peek()
						clearTransient()
					}).
					Key("pers-ed-id-in").
					Style(
						s.Width(s.Fill), s.MinHeight(68), s.MaxHeight(120),
						s.Font("monospace"), s.FontSize(theme.FontControl), s.LineHeight(1.45),
						s.TextColor(ink),
					).
					ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
				if ed.Builtin && ed.FocusField {
					ed.FocusField = false
					ta.AutoFocus()
				}
			})
		})

		ui.Column().Key("pers-ed-guide-wrap").Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
			ui.Text(m.PromptPresetGuidelinesLabel()).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
			ui.Box().Key("pers-ed-guide-box").Style(fieldBoxAttr, s.Padding(theme.Space8, theme.Space10)).Children(func() {
				ui.TextAreaBase(guideSig).
					Placeholder(m.PromptPresetGuidelinesHint()).
					OnChange(func() {
						ed.Guidelines = guideSig.Peek()
						clearTransient()
					}).
					Key("pers-ed-guide-in").
					Style(
						s.Width(s.Fill), s.MinHeight(180), s.MaxHeight(260),
						s.Font("monospace"), s.FontSize(theme.FontControl), s.LineHeight(1.45),
						s.TextColor(ink),
					).
					ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
			})
		})

		ui.Show(func() bool { return errSig.Get() != "" }, func() {
			ui.Text(errSig).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(danger))
		})
	})
}

func buildPresetEditorFooter(r ui.Reader[theme.Palette], m locales.Messages, st *State, ed *EditorSession, confirmCancelSig *ui.Signal[bool], submit func()) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	ui.Row().Key("pers-ed-footer").Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
		ui.Show(confirmCancelSig, func() {
			ui.Text(m.PromptPresetDiscardTitle()).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
			ui.Spacer()
			overlay.DialogActionButton("pers-ed-keep", m.PromptPresetKeepEditing(), overlay.DialogToneSecondary, false, func() {
				ed.ConfirmCancel = false
				confirmCancelSig.Set(false)
			})
			overlay.DialogActionButton("pers-ed-discard", m.PromptPresetDiscard(), overlay.DialogToneDanger, false, func() {
				st.ClearDraft(ed.DraftKey)
				st.closeEditor()
			})
		}, func() {
			ui.Spacer()
			overlay.DialogActionButton("pers-ed-cancel", m.CommonCancel(), overlay.DialogToneSecondary, false, func() {
				if ed.IsDirty() {
					ed.ConfirmCancel = true
					confirmCancelSig.Set(true)
					return
				}
				st.ClearDraft(ed.DraftKey)
				st.closeEditor()
			})
			overlay.DialogActionButton("pers-ed-save", m.CommonSave(), overlay.DialogTonePrimary, false, submit)
		})
	})
}

func buildResetConfirmDialog(m locales.Messages, st *State, host Host) {
	target := st.ResetTarget
	if target == nil {
		return
	}
	overlay.ConfirmDialog(overlay.ConfirmDialogSpec{
		BackdropKey:  "pers-reset-backdrop",
		DialogKey:    "pers-reset-confirm",
		Title:        m.PromptPresetResetTitle(presetDisplayName(*target, m)),
		Detail:       m.PromptPresetResetDetail(),
		CancelKey:    "pers-reset-cancel",
		CancelLabel:  func() string { return m.CommonCancel() },
		ConfirmKey:   "pers-reset-ok",
		ConfirmLabel: m.PromptPresetReset(),
		ConfirmTone:  overlay.DialogTonePrimary,
		OnCancel:     func() { st.setResetTarget(nil) },
		OnConfirm: func() {
			id := target.ID
			st.setResetTarget(nil)
			st.PresetsError = ""
			if host.ResetPreset != nil {
				if err := host.ResetPreset(id); err != nil {
					st.PresetsError = m.PromptPresetActionFailed(err.Error())
					st.notifyPresets()
					return
				}
			}
			st.ClearDraft(id)
			if host.LoadPresets != nil {
				st.PresetsView = host.LoadPresets()
			}
			st.notifyPresets()
		},
	})
}

func buildDeleteConfirmDialog(m locales.Messages, st *State, host Host) {
	target := st.DeleteTarget
	if target == nil {
		return
	}
	overlay.ConfirmDialog(overlay.ConfirmDialogSpec{
		BackdropKey:  "pers-del-backdrop",
		DialogKey:    "pers-del-confirm",
		Title:        m.PromptPresetRemoveTitle(presetDisplayName(*target, m)),
		Detail:       m.PromptPresetRemoveDetail(),
		CancelKey:    "pers-del-cancel",
		CancelLabel:  func() string { return m.CommonCancel() },
		ConfirmKey:   "pers-del-ok",
		ConfirmLabel: m.PromptPresetRemove(),
		ConfirmTone:  overlay.DialogToneDanger,
		OnCancel:     func() { st.setDeleteTarget(nil) },
		OnConfirm: func() {
			id := target.ID
			st.setDeleteTarget(nil)
			st.PresetsError = ""
			if host.RemovePreset != nil {
				if err := host.RemovePreset(id); err != nil {
					st.PresetsError = m.PromptPresetActionFailed(err.Error())
					st.notifyPresets()
					return
				}
			}
			st.ClearDraft(id)
			st.ClearDraft("copy:" + id)
			if host.LoadPresets != nil {
				st.PresetsView = host.LoadPresets()
			}
			st.notifyPresets()
		},
	})
}
