// editor_dialog.go 渲染 480px 新建/编辑项目脚本模态弹窗：
// 全输入框使用 1.0 FocusBind 信号支持 Esc 真正失焦，使用 overlay.ModalDialog，
// 并维护 6 图标选择与 4 项行为开关的依赖联动。
package scripts

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	statediag "plume/internal/app/state/diagnostics"
	corescripts "plume/internal/core/workspace/project/scripts"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

func buildScriptEditorDialog(st *statediag.ScriptsSettingsState, sig *stateSignals, host Host, ic Icons) {
	ed := &st.Editor
	if !ed.Open {
		return
	}
	es := newEditorSignals(ed)
	sig.editorGen++
	myGen := sig.editorGen
	sig.syncEditor = func() { es.syncFrom(ed) }
	ui.OnCleanup(func() {
		if sig.editorGen == myGen {
			sig.syncEditor = nil
		}
	})

	ui.Watch(es.focus.Get, func(next, _ string) {
		ed.FocusField = next
	})

	editing := ed.EditingID != ""
	title := locales.ScriptsAddScript()
	if editing {
		title = locales.ScriptsEditScript()
	}
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })

	isInputFocused := func() bool {
		f := es.focus.Peek()
		return f == "name" || f == "command" || f == "preview" ||
			(ed.NameHandle.Valid() && ui.Untrack(ed.NameHandle.Focused)) ||
			(ed.CommandHandle.Valid() && ui.Untrack(ed.CommandHandle.Focused)) ||
			(ed.PreviewHandle.Valid() && ui.Untrack(ed.PreviewHandle.Focused))
	}

	type footerBtnState struct {
		saving  bool
		canSave bool
	}
	footerMemo := ui.NewMemo(func() footerBtnState {
		saving := es.saving.Get()
		canSave := strings.TrimSpace(es.name.Get()) != "" && strings.TrimSpace(es.cmd.Get()) != "" && !saving
		return footerBtnState{saving: saving, canSave: canSave}
	})

	overlay.ModalDialog(overlay.ModalDialogSpec{
		BackdropKey: "scripts-editor-backdrop",
		DialogKey:   "scripts-editor-dialog",
		Label:       func() string { return title },
		Width:       statediag.ScriptEditorWidth,
		BlockClose:  func() bool { return ed.Saving || st.DeleteTarget != nil },
		OnEscape: func() bool {
			if isInputFocused() {
				ed.FocusField = "dialog"
				es.focus.Set("dialog")
				return true
			}
			return false
		},
		OnClose: func() { closeEditor(st) },
		Body: func() {
			shell := ui.Column().Key("scripts-editor-shell").Style(
				s.Width(s.Fill), s.Grow(1), s.MinHeight(0),
				s.Padding(theme.Space20), s.Gap(theme.Space16),
			)

			shell.Children(func() {
				// 将 "dialog" 绑定到与输入框平级的标题栏（非祖先节点），确保 Esc 退焦时 FocusBind 将焦点真正移出输入框且仍留在 Modal 内。
				ui.Row().Key("scripts-editor-head").Style(s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Gap(theme.Space8)).FocusBind(es.focus, "dialog").Children(func() {
					ui.Icon(func() *ui.SVG { return ic.ForScript(es.icon.Get()) }).Style(s.Width(16), s.Height(16), s.TextColor(inkMuted), s.NoShrink(true))
					ui.Text(title).Style(s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold), s.TextColor(ink))
				})

				layout.NativeScroll("scripts-editor-scroll", nil, layout.NativeScrollOptions{
					TopInset:    4,
					BottomInset: func() float32 { return 4 },
				}, func() {
					buildEditorFormFields(r, ed, es, ic)
				})

				ui.Row().Key("scripts-editor-footer").Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
					ui.DynamicOn(footerMemo.Get, func(fs footerBtnState) {
						if editing {
							overlay.DialogActionButton("scripts-ed-delete", locales.ScriptsDeleteScript(), overlay.DialogToneDanger, fs.saving, func() {
								st.DeleteTarget = &corescripts.ProjectScript{
									ID:      ed.EditingID,
									Name:    ed.Name,
									Command: ed.Command,
								}
								setDeleteTarget(st, true)
							})
						}
						ui.Spacer()
						overlay.DialogActionButton("scripts-ed-cancel", locales.ScriptsCancel(), overlay.DialogToneSecondary, fs.saving, func() {
							closeEditor(st)
						})
						overlay.DialogActionButton("scripts-ed-save", locales.ScriptsSave(), overlay.DialogTonePrimary, !fs.canSave, func() {
							_ = SaveEditorScript(st, host) // 校验与落盘错误由 ed.Error 内联展示。
						})
					})
				})
			})
		},
	})
}

func buildEditorFormFields(r ui.Reader[theme.Palette], ed *statediag.ScriptEditorForm, es *editorSignals, ic Icons) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })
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
	clearErr := func() {
		if ed.Error != "" {
			ed.Error = ""
			es.errText.Set("")
		}
	}

	ui.Column().Key("scripts-ed-fields").Style(s.Width(s.Fill), s.Gap(theme.Space12)).Children(func() {
		// 1. 名称输入（FocusBind）
		ui.Column().Key("scripts-ed-name-sec").Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
			ui.Text(locales.ScriptsNameLabel).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
			buildFocusBindInput(
				r, fieldBoxAttr, "scripts-ed-name", es.name, &ed.Name, &ed.NameHandle,
				es.focus, "name", locales.ScriptsNameLabel(), locales.ScriptsNamePlaceholder(), false, ed, clearErr,
			)
		})

		// 2. 6 枚举图标选择条
		ui.Column().Key("scripts-ed-icon-sec").Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
			ui.Text(locales.ScriptsChooseIcon).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
			ui.Row().Key("scripts-ed-icon-grid").Style(s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space6)).Children(func() {
				for _, rawIcon := range corescripts.AllIcons {
					kind := rawIcon
					name := scriptIconName(kind)
					if name == "" {
						name = string(kind)
					}
					isActive := func() bool { return es.icon.Get() == kind }
					// 因为 scriptIconName 返回携带 MyGo i18n.Say 印记的 string，须直接传给 .Label(...) 保留切语言原地更新。
					btn := primitive.ClickableBox(primitive.ClickableBoxSpec{
						Key:     "scripts-ed-icon-" + string(kind),
						Tone:    primitive.ToneBare,
						Radius:  primitive.RadiusBtn,
						Height:  theme.HeightMD,
						Padding: s.Padding(0, theme.Space10),
						Active:  isActive,
						ExtraStyle: []s.Attr{
							s.BorderWidth(1),
							theme.StyleOf(r, func(cur theme.Palette) s.Attr {
								return s.Of(
									s.Background(cur.Card), s.BorderColor(cur.LineSoft), s.TextColor(cur.InkMuted),
									s.Hover(s.Background(cur.CardHover), s.TextColor(cur.Ink)),
									s.When(isActive,
										s.Background(cur.AccentDim), s.BorderColor(cur.Accent), s.TextColor(cur.Accent),
										s.Hover(s.Background(cur.AccentDim), s.BorderColor(cur.Accent), s.TextColor(cur.Accent)),
									),
									theme.HoverAttr(cur.Animating),
								)
							}),
						},
						OnClick: func() {
							ed.Icon = kind
							es.icon.Set(kind)
						},
						Children: func(_ primitive.InteractiveState) {
							ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
								ui.Icon(ic.ForScript(kind)).Style(s.Width(14), s.Height(14), s.NoShrink(true))
								ui.Text(name).Style(s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.SingleLine(true))
							})
						},
					})
					btn.Label(name)
				}
			})
		})

		// 3. 命令多行输入（FocusBind）
		ui.Column().Key("scripts-ed-cmd-sec").Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
			ui.Text(locales.ScriptsCommandLabel).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
			ui.Box().Key("scripts-ed-cmd-box").Style(fieldBoxAttr, s.Padding(theme.Space8, theme.Space10)).Children(func() {
				ta := ui.TextAreaBase(es.cmd).
					Placeholder(locales.ScriptsCommandPlaceholder).
					OnChange(func() {
						ed.Command = es.cmd.Peek()
						clearErr()
					}).
					OnTextKey(func(k ui.TextKey) bool {
						if k.Mods == 0 && k.Key == ui.KeyEscape {
							ed.FocusField = "dialog"
							es.focus.Set("dialog")
							return true
						}
						return false
					})
				ta.Key("scripts-ed-cmd-in").
					Ref(&ed.CommandHandle).
					FocusBind(es.focus, "command").
					Style(
						s.Width(s.Fill), s.MinHeight(72), s.MaxHeight(140),
						s.Font("monospace"), s.FontSize(theme.FontControl), s.LineHeight(1.45),
						s.TextColor(ink), s.PlaceholderColor(inkFaint),
					).
					Label(locales.ScriptsCommandLabel).
					ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
			})
		})

		// 4. 预览地址输入（FocusBind）
		ui.Column().Key("scripts-ed-preview-sec").Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
			ui.Text(locales.ScriptsPreviewURLLabel).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
			buildFocusBindInput(
				r, fieldBoxAttr, "scripts-ed-preview", es.preview,
				&ed.PreviewURL, &ed.PreviewHandle, es.focus, "preview",
				locales.ScriptsPreviewURLLabel(), locales.ScriptsPreviewURLHolder(), true, ed, func() {
					clearErr()
					if strings.TrimSpace(es.preview.Peek()) == "" {
						ed.AutoOpenPreview = false
						es.autoOpen.Set(false)
					}
				},
			)
			ui.Text(locales.ScriptsPreviewURLHint).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint))
		})

		// 5. 四个联动开关卡片
		hasPreview := func() bool { return strings.TrimSpace(es.preview.Get()) != "" }
		ui.Column().Key("scripts-ed-switches").Style(
			s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
			}),
		).Children(func() {
			buildSwitchOptionRow(r, "scripts-sw-preview", locales.ScriptsAutoOpenPreview(), "", es.autoOpen, func() bool { return !hasPreview() }, false, func(on bool) {
				if strings.TrimSpace(es.preview.Peek()) != "" {
					ed.AutoOpenPreview = on
				} else {
					ed.AutoOpenPreview = false
					es.autoOpen.Set(false)
				}
			})
			buildSwitchOptionRow(r, "scripts-sw-worktree", locales.ScriptsRunOnWorktree(), locales.ScriptsRunOnWorktreeDetail(), es.runWT, nil, true, func(on bool) {
				ed.RunOnWorktreeCreate = on
				if !on {
					ed.WaitForSetup = false
					es.waitSetup.Set(false)
				}
			})
			waitDisabled := func() bool { return !es.runWT.Get() }
			buildSwitchOptionRow(
				r, "scripts-sw-wait", locales.ScriptsWaitForSetup(), locales.ScriptsWaitForSetupDetail(),
				es.waitSetup, waitDisabled, true, func(on bool) {
					if ed.RunOnWorktreeCreate {
						ed.WaitForSetup = on
					} else {
						ed.WaitForSetup = false
						es.waitSetup.Set(false)
					}
				})
			buildSwitchOptionRow(r, "scripts-sw-stop", locales.ScriptsStopOnArchive(), locales.ScriptsStopOnArchiveDetail(), es.stopArchive, nil, true, func(on bool) {
				ed.StopOnArchive = on
			})
		})

		ui.Show(func() bool { return es.errText.Get() != "" }, func() {
			ui.Text(es.errText).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(danger))
		})
	})
}

func buildFocusBindInput(
	r ui.Reader[theme.Palette],
	boxAttr s.Attr,
	key string,
	valSig *ui.Signal[string],
	dst *string,
	ref *ui.Element,
	focusSig *ui.Signal[string],
	focusValue string,
	label, placeholder string,
	mono bool,
	ed *statediag.ScriptEditorForm,
	onChange func(),
) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	ui.Row().Key(key+"-box").Style(boxAttr, s.Height(theme.HeightForm), s.Padding(0, theme.Space10), s.Align(s.Center)).Children(func() {
		inAttrs := []s.Attr{s.PlaceholderColor(inkFaint), s.FontSize(theme.FontControl), s.TextColor(ink), s.Grow(1), s.MinWidth(0)}
		if mono {
			inAttrs = append(inAttrs, s.Font("monospace"))
		}
		ti := ui.TextInputBase(valSig).
			Placeholder(placeholder).
			OnChange(func() {
				if dst != nil {
					*dst = valSig.Peek()
				}
				if onChange != nil {
					onChange()
				}
			}).
			OnTextKey(func(k ui.TextKey) bool {
				if k.Mods == 0 && k.Key == ui.KeyEscape {
					if ed != nil {
						ed.FocusField = "dialog"
					}
					focusSig.Set("dialog")
					return true
				}
				return false
			})
		ti.Key(key+"-in").
			Ref(ref).
			FocusBind(focusSig, focusValue).
			Label(label).
			Style(inAttrs...).
			ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
	})
}

func buildSwitchOptionRow(
	r ui.Reader[theme.Palette],
	key, title, detail string,
	checked *ui.Signal[bool],
	disabledFn func() bool,
	topDivider bool,
	onChange func(bool),
) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	rowAttrs := []s.Attr{s.Width(s.Fill), s.Padding(theme.Space10, theme.Space12), s.Align(s.Center), s.Gap(theme.Space12)}
	if topDivider {
		rowAttrs = append(rowAttrs, s.BorderWidth(1, 0, 0, 0), s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })))
	}
	if disabledFn != nil {
		rowAttrs = append(rowAttrs, s.When(disabledFn, s.Opacity(0.50)))
	}
	ui.Row().Key(key + "-row").Style(rowAttrs...).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(title).Style(s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
			if detail != "" {
				ui.Text(detail).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.4), s.TextColor(inkFaint))
			}
		})
		sw := form.Switch(key, title, checked, func(next bool) {
			if disabledFn != nil && ui.Untrack(disabledFn) {
				return
			}
			if onChange != nil {
				onChange(next)
			}
		})
		if disabledFn != nil {
			sw.Disabled(disabledFn)
		}
	})
}
