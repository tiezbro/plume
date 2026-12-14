// settings_editor.go 渲染 640px 子智能体角色新建/编辑/复制模态表单（形象选择、只读策略与工具白名单网格、高级定义折叠与原地放弃确认）。
package subagents

import (
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

func (st *settingsState) buildAgentEditorDialog(
	r ui.Reader[theme.Palette],
	readSM func() settingsTextSet,
	ed *settingsEditorState,
) {
	if ed == nil {
		return
	}
	readReduced := theme.ReducedOf(r)
	editing := ed.role != nil && !ed.copy
	tools := st.availableTools()

	titleFn := func() string {
		sm := readSM()
		if editing && ed.role != nil {
			return fmt.Sprintf(sm.editTitle, ed.role.Name)
		}
		return sm.addTitle
	}
	subtitleFn := func() string {
		sm := readSM()
		if editing && ed.role != nil && (ed.role.Source == settingsSourceBuiltin || ed.role.isCustomized()) {
			return sm.saveAsCustom
		}
		return sm.editorIntro
	}
	submit := func() { st.saveRole(ed, readSM()) }

	overlay.ModalDialog(overlay.ModalDialogSpec{
		BackdropKey: "subagents-editor-backdrop",
		DialogKey:   "subagents-editor-dialog",
		Label:       titleFn,
		Width:       640,
		BlockClose: func() bool {
			return ed.avatarPickerOpenSig.Get() || ed.scopeOpenSig.Get() || st.deleteTarget != nil
		},
		OnClose: func() {
			st.stashEditorDraft()
			st.editor = nil
			st.bumpOverlay()
		},
		Body: func() {
			ui.Column().Style(
				s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(theme.Space20), s.Gap(theme.Space16),
			).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(theme.Space4)).Children(func() {
					ui.Text(titleFn).Style(
						s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold), s.TextColor(settingsInk(r)),
					)
					ui.Text(subtitleFn).Style(
						s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(settingsMuted(r)),
					)
				})
				layout.NativeScroll(
					"subagents-ed-scroll", ed.ensureScroll(),
					layout.NativeScrollOptions{TopInset: 4, BottomInset: func() float32 { return 4 }},
					func() { st.buildEditorFields(r, readSM, readReduced, ed, editing, tools) },
				)
				st.buildEditorFooter(r, readSM, ed, editing, submit)
			})
		},
	})
}

func (st *settingsState) buildEditorFields(
	r ui.Reader[theme.Palette],
	readSM func() settingsTextSet,
	readReduced func() bool,
	ed *settingsEditorState,
	editing bool,
	tools []settingsToolOpt,
) {
	scopeLabel := func(sc string) string {
		sm := readSM()
		if sc == settingsSourceWorkspace {
			return settingsChooseStr(ed.projectName != "", ed.projectName, sm.currentProject)
		}
		return sm.allProjects
	}
	fieldCol := func(key string, labelFn func() string, colAttrs []s.Attr, body func()) {
		ui.Column().Key(key).Style(append(colAttrs, s.Gap(theme.Space6))...).Children(func() {
			ui.Text(labelFn).Style(
				s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.TextColor(settingsInk(r)),
			)
			body()
		})
	}

	ui.Column().Key("subagents-ed-fields").Style(s.Width(s.Fill), s.Gap(theme.Space12)).Children(func() {
		ui.Row().Key("subagents-ed-head").Style(s.Width(s.Fill), s.Align(s.End), s.Gap(theme.Space12)).Children(func() {
			st.buildEditorAvatarBox(r, readSM, ed)

			fieldCol("subagents-ed-name", func() string { return readSM().nameLabel }, []s.Attr{s.Grow(1), s.MinWidth(0)}, func() {
				form.TextField(form.TextFieldSpec{
					BoxKey: "subagents-ed-name-box", InputKey: "subagents-ed-name-in",
					Value: ed.nameSig, Label: func() string { return readSM().nameLabel },
					Placeholder: func() string { return "code-reviewer" },
					Height:      theme.HeightForm, Disabled: editing, AutoFocus: ed.focusName, Ref: &ed.nameHandle,
					OnChange: func(v string) {
						ed.draft.Name = v
						ed.clearErrAndLeaving()
					},
				})
				ed.focusName = false
			})

			fieldCol("subagents-ed-scope", func() string { return readSM().scopeLabel }, []s.Attr{s.Width(176), s.NoShrink(true)}, func() {
				if editing {
					ui.Row().Key("subagents-ed-scope-fixed").Style(
						s.Width(s.Fill), s.Height(theme.HeightForm), s.Padding(0, theme.Space10),
						s.BorderWidth(1), s.Align(s.Center),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RBtn), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
						}),
					).Tooltip(func() string { return readSM().scopeFixed }).Children(func() {
						ui.Text(func() string { return scopeLabel(ed.scope) }).Style(
							s.FontSize(theme.FontControl), s.TextColor(settingsMuted(r)), s.SingleLine(true),
						)
					})
				} else {
					ui.DynamicOn(st.localeTag, func(loc string) {
						smLoc := settingsTextFor(locales.In(loc))
						form.Select(form.SelectSpec{
							Key: "subagents-ed-scope-sel", Label: smLoc.scopeLabel,
							Value:     func() string { return scopeLabel(ed.scopeSig.Get()) },
							FillWidth: true, Height: theme.HeightForm, Open: ed.scopeOpenSig.Get, Ref: &ed.scopeBtn,
							OnClick: func() {
								ed.setScopeOpen(!ed.scopeOpenSig.Peek())
								ed.setAvatarPickerOpen(false)
							},
						})
					})
				}
			})
		})

		fieldCol("subagents-ed-desc", func() string { return readSM().purposeLabel }, []s.Attr{s.Width(s.Fill)}, func() {
			form.TextField(form.TextFieldSpec{
				BoxKey: "subagents-ed-desc-box", InputKey: "subagents-ed-desc-in",
				Value: ed.descSig, Label: func() string { return readSM().purposeLabel },
				Placeholder: func() string { return readSM().purposePH },
				Height:      theme.HeightForm, Ref: &ed.descHandle,
				OnChange: func(v string) {
					ed.draft.Description = v
					ed.clearErrAndLeaving()
				},
			})
		})

		fieldCol("subagents-ed-prompt", func() string { return readSM().instructionsLbl }, []s.Attr{s.Width(s.Fill)}, func() {
			ui.Box().Key("subagents-ed-prompt-box").Style(
				s.Width(s.Fill), s.Padding(theme.Space8, theme.Space10), s.BorderWidth(1),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(
						s.Radius(cur.RBtn), s.Background(cur.Input), s.BorderColor(cur.Line),
						s.Hover(s.BorderColor(cur.InkFaint.Alpha(0.55))),
						s.FocusWithin(s.BorderColor(cur.Accent.Alpha(0.55))),
						theme.HoverWithAttr(motion.FieldFocusSpec(), cur.Animating),
					)
				}),
			).Children(func() {
				ui.TextAreaBase(ed.promptSig).
					Placeholder(func() string { return readSM().instructionsPH }).
					OnChange(func() {
						ed.draft.Prompt = ed.promptSig.Peek()
						ed.clearErrAndLeaving()
					}).
					Key("subagents-ed-prompt-in").
					Style(
						s.Width(s.Fill), s.MinHeight(132), s.MaxHeight(220), s.Font("monospace"),
						s.FontSize(theme.FontControl), s.LineHeight(1.45),
						s.TextColor(settingsInk(r)), s.PlaceholderColor(settingsFaint(r)),
					).
					Label(func() string { return readSM().instructionsLbl }).
					ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
			})
		})

		st.buildEditorToolsField(r, readSM, ed, editing, tools)
		if ed.role != nil && settingsHasAdvancedDef(*ed.role) {
			st.buildEditorAdvancedDisclosure(r, readSM, readReduced, ed)
		}

		ui.Text(func() string { return readSM().draftNote }).Style(
			s.FontSize(theme.FontLabel), s.LineHeight(1.45), s.TextColor(settingsFaint(r)),
		)
		ui.Show(func() bool { return ed.errSig.Get() != "" }, func() {
			ui.Text(ed.errSig).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(settingsDanger(r)))
		})
	})
}

func (st *settingsState) buildEditorAvatarBox(
	r ui.Reader[theme.Palette],
	readSM func() settingsTextSet,
	ed *settingsEditorState,
) {
	pickTip := func() string { return readSM().pickAvatar }
	shuffleTip := func() string { return readSM().shuffleAvatar }

	ui.Row().Key("subagents-ed-avatar-wrap").Style(s.Align(s.End), s.Gap(theme.Space4), s.NoShrink(true)).Children(func() {
		avHover := ui.NewSignal(false)
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key: "subagents-ed-avatar-btn", Label: pickTip, Tooltip: pickTip,
			Tone: primitive.ToneBare, Radius: primitive.RadiusCard, Width: 44, Height: 44,
			Justify: s.Center, Expanded: ed.avatarPickerOpenSig.Get, Ref: &ed.avatarBtn,
			ExtraStyle: []s.Attr{
				s.BorderWidth(1),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(
						s.Background(cur.Card), s.BorderColor(cur.Line), s.Hover(s.Background(cur.CardHover)),
						s.When(ed.avatarPickerOpenSig, s.Background(cur.CardHover), s.BorderColor(cur.Accent.Alpha(0.55))),
					)
				}),
				theme.HoverOf(r),
			},
			OnHover: avHover.Set,
			OnClick: func() {
				ed.setAvatarPickerOpen(!ed.avatarPickerOpenSig.Peek())
				ed.setScopeOpen(false)
			},
			Children: func(_ primitive.InteractiveState) {
				avKeyFn := func() [2]string { return [2]string{ed.avatarSig.Get(), st.localeTag()} }
				ui.DynamicOn(avKeyFn, func(k [2]string) {
					smLoc := settingsTextFor(locales.In(k[1]))
					display.AgentMascotStatic("subagents-ed-av-face", settingsEditorFace(ed), 36, func() display.AvatarMood {
						if avHover.Get() || ed.avatarPickerOpenSig.Get() {
							return display.AvatarMoodListening
						}
						return display.AvatarMoodIdle
					}, avHover, smLoc.pickAvatar)
				})
			},
		})
		action.IconButton(action.IconSpec{
			Key: "subagents-ed-avatar-shuffle", Icon: icons.Shuffle, Label: shuffleTip, Tooltip: shuffleTip,
			Size: 22, IconSize: 12, Tone: action.IconToneMuted,
			OnClick: func() {
				next := display.FreshMascotAvatar(append(slices.Clone(ed.taken), settingsEditorFace(ed)))
				ed.setAvatar(display.FormatAvatar(next))
				ed.setLeaving(false)
			},
		})
	})
}

func (st *settingsState) buildEditorToolsField(
	r ui.Reader[theme.Palette],
	readSM func() settingsTextSet,
	ed *settingsEditorState,
	editing bool,
	tools []settingsToolOpt,
) {
	risky := make(map[string]bool, len(tools))
	seen := make(map[string]bool, len(tools)+len(ed.draft.Tools))
	names := make([]string, 0, len(tools)+len(ed.draft.Tools))
	addName := func(n string) {
		if n != "" && !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	for _, t := range tools {
		if settingsIsRiskyTool(t) {
			risky[t.Name] = true
		}
		addName(t.Name)
	}
	for _, t := range ed.draft.Tools {
		if settingsIsRiskyTool(settingsToolOpt{Name: t}) {
			risky[t] = true
		}
		addName(t)
	}

	lockedReadOnly := editing && ed.role != nil && settingsIsBuiltinReadOnlyRole(ed.role.Name)

	ui.Column().Key("subagents-ed-tools").Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(theme.Space6)).Children(func() {
		ui.Text(func() string { return readSM().allowedTools }).Style(
			s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.TextColor(settingsInk(r)),
		)

		form.SegmentedOptions("subagents-ed-tools-seg", ed.toolsSegSig, []form.SegmentedOption{
			{Label: func() string { return readSM().allToolsOption }},
			{Label: func() string { return readSM().customTools }},
		}, false, func(segIdx int) {
			if segIdx == 0 && lockedReadOnly {
				// 内置只读角色保持只读工具白名单，禁止切回全部工具。
				ed.toolsSegSig.Set(1)
				return
			}
			ed.draft.AllTools = segIdx == 0
			if !ed.draft.AllTools && len(ed.draft.Tools) == 0 {
				ed.draft.Tools = settingsStarterTools(tools)
			}
			ed.clearErrAndLeaving()
			ed.bump()
		})

		ui.Text(func() string { return readSM().toolsNote }).Style(s.FontSize(theme.FontLabel), s.TextColor(settingsFaint(r)))

		ui.Show(func() bool { return ed.toolsSegSig.Get() != 0 }, func() {
			ui.Row().Key("subagents-ed-tools-grid").Style(
				s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space6), s.Padding(theme.Space4, 0, 0, 0),
			).Children(func() {
				for _, tName := range names {
					name := tName
					isRisky := risky[name]
					checkedFn := func() bool {
						_ = ed.rev.Get()
						return slices.Contains(ed.draft.Tools, name)
					}
					disabledFn := func() bool { return isRisky && lockedReadOnly }
					settingsBuildToolChip(r, name, checkedFn, disabledFn, isRisky, func() {
						if disabledFn() {
							return
						}
						if slices.Contains(ed.draft.Tools, name) {
							ed.draft.Tools = slices.DeleteFunc(ed.draft.Tools, func(item string) bool { return item == name })
						} else {
							ed.draft.Tools = append(ed.draft.Tools, name)
						}
						ed.clearErrAndLeaving()
						ed.bump()
					})
				}
			})
		})
	})
}

func settingsBuildToolChip(
	r ui.Reader[theme.Palette],
	name string,
	checkedFn func() bool,
	disabledFn func() bool,
	risky bool,
	onToggle func(),
) {
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key: "subagents-tool-" + name, Label: func() string { return name },
		Tone: primitive.ToneBare, Radius: primitive.RadiusBtn,
		Width: 134, Height: theme.HeightMD, Padding: s.Padding(0, theme.Space8),
		Align: s.Center, Disabled: disabledFn,
		ExtraStyle: []s.Attr{
			s.BorderWidth(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				attrs := []s.Attr{s.Background(cur.Card), s.BorderColor(cur.LineSoft), s.Hover(s.Background(cur.CardHover))}
				if disabledFn() {
					attrs = append(attrs, s.Opacity(0.45))
				}
				return s.Of(attrs...)
			}),
			theme.HoverOf(r),
		},
		OnClick: onToggle,
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6), s.MinWidth(0)).Children(func() {
				ui.Box().Style(
					s.Width(15), s.Height(15), s.Radius(4), s.BorderWidth(1),
					s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						if checkedFn() {
							return s.Of(s.Background(cur.Ink), s.BorderColor(cur.Ink))
						}
						return s.Of(s.Background(s.Transparent), s.BorderColor(cur.Line))
					}),
				).Children(func() {
					ui.Show(checkedFn, func() {
						ui.Icon(icons.Check).Style(s.Width(11), s.Height(11), s.TextColor(settingsShell(r)))
					})
				})
				ui.Text(name).Style(
					s.Font("monospace"), s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium),
					s.TextColor(settingsInk(r)), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
				)
				if risky {
					ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(settingsDanger(r)), s.NoShrink(true))
				}
			})
		},
	})
}

func (st *settingsState) buildEditorAdvancedDisclosure(
	r ui.Reader[theme.Palette],
	readSM func() settingsTextSet,
	readReduced func() bool,
	ed *settingsEditorState,
) {
	def := *ed.role
	ui.Column().Key("subagents-ed-adv").Style(
		s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RBtn), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key: "subagents-ed-adv-btn", Label: func() string { return readSM().advancedTitle },
			Tone: primitive.ToneGhost, Radius: primitive.RadiusNone, FillWidth: true,
			Height: theme.HeightMD, Padding: s.Padding(0, theme.Space10), Align: s.Center,
			Expanded: ed.advancedOpenSig.Get,
			OnClick:  func() { ed.setAdvancedOpen(!ed.advancedOpenSig.Peek()) },
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
					rot := theme.AnimateToOrJump(func() float32 {
						if ed.advancedOpenSig.Get() {
							return 90
						}
						return 0
					}, ui.Animation{Duration: motion.DurationSmall, Ease: motion.EaseOutStrong}, readReduced)
					ui.Icon(icons.Chevron).Style(
						s.Width(12), s.Height(12), s.TextColor(settingsMuted(r)), s.NoShrink(true),
						ui.LivePose(func() s.Transform { return s.Transform{Rotate: rot.Get()} }),
					)
					ui.Text(func() string { return readSM().advancedTitle }).Style(
						s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium),
						s.TextColor(settingsInk(r)), s.SingleLine(true),
					)
				})
			},
		})
		display.CollapseDynamic("subagents-ed-adv-body", ed.advancedOpenSig.Get, readReduced, func() {
			ui.Column().Style(
				s.Width(s.Fill), s.Padding(theme.Space10), s.Gap(theme.Space6),
				s.BorderWidth(1, 0, 0, 0), s.BorderColor(settingsLineSoft(r)),
			).Children(func() {
				ui.Text(func() string { return readSM().advancedNote }).Style(
					s.FontSize(theme.FontLabel), s.LineHeight(1.4), s.TextColor(settingsMuted(r)),
				)
				ui.Text(settingsFormatAdvancedJSON(def)).Style(
					s.Font("monospace"), s.FontSize(theme.FontLabel), s.LineHeight(1.4), s.TextColor(settingsMuted(r)),
				).Selectable()
			})
		})
	})
}

func (st *settingsState) buildEditorFooter(
	r ui.Reader[theme.Palette],
	readSM func() settingsTextSet,
	ed *settingsEditorState,
	editing bool,
	submit func(),
) {
	discard := func() {
		st.clearEditorDraft(ed.draftKey)
		st.editor = nil
		st.bumpOverlay()
	}

	ui.Row().Key("subagents-ed-footer").Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
		ui.Show(ed.leavingSig.Get, func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
				ui.Text(func() string { return readSM().unsaved }).Style(
					s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(settingsInk(r)),
				)
				ui.Spacer()
				overlay.DialogActionButton("subagents-ed-keep", func() string { return readSM().keepEditing }, overlay.DialogToneSecondary, false, func() {
					ed.setLeaving(false)
				})
				overlay.DialogActionButton("subagents-ed-discard", func() string { return readSM().discard }, overlay.DialogToneDanger, false, discard)
			})
		})
		ui.Show(func() bool { return !ed.leavingSig.Get() }, func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
				if editing && ed.role != nil && ed.role.Source != settingsSourceBuiltin && !ed.role.isCustomized() {
					overlay.DialogActionButton("subagents-ed-delete", func() string { return readSM().deleteBtn }, overlay.DialogToneDanger, false, func() {
						cp := ed.role.clone()
						st.deleteTarget = &cp
						st.deleteFromEditor = true
						st.bumpOverlay()
					})
				}
				ui.Spacer()
				overlay.DialogActionButton("subagents-ed-cancel", func() string { return readSM().cancel }, overlay.DialogToneSecondary, false, func() {
					if ed.isDirty() {
						ed.setLeaving(true)
						return
					}
					discard()
				})
				ui.DynamicOn(ed.savingSig.Get, func(saving bool) {
					labelFn := func() string {
						if saving {
							return readSM().saving
						}
						return readSM().save
					}
					overlay.DialogActionButton("subagents-ed-save", labelFn, overlay.DialogTonePrimary, saving, submit)
				})
			})
		})
	})
}

func settingsEditorFace(ed *settingsEditorState) display.Avatar {
	if face, ok := display.ParseAvatar(ed.draft.Avatar); ok {
		return face
	}
	if face, ok := display.ParseAvatar(ed.initialDraft.Avatar); ok {
		return face
	}
	return display.FreshMascotAvatar(ed.taken)
}
