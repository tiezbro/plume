// settings_editor.go 渲染 640px 子智能体新建/编辑/复制模态表单（形象选择、字段校验、工具网格、高级定义折叠与原地放弃确认）。
package subagents

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/core/agent/guard"
	domain "plume/internal/plugin/builtin/collab/subagents"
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

func (p *Plugin) buildAgentEditorDialog(r ui.Reader[theme.Palette], readSM func() settingsMsg, ed *agentEditorState) {
	if ed == nil {
		return
	}
	st, readReduced := p.settings, p.reducedReader(r)
	editing, tools := ed.record != nil && !ed.copy, p.availableToolOptions()
	titleFn := func() string {
		sm := readSM()
		return chooseStr(editing, fmt.Sprintf(sm.editTitle, func() string {
			if ed.record != nil {
				return ed.record.Definition.Name
			}
			return ""
		}()), sm.addTitle)
	}
	subtitleFn := func() string {
		sm := readSM()
		return chooseStr(editing && ed.record.Scope == domain.AgentScopeBuiltin, sm.saveAsCustom, sm.editorIntro)
	}
	submit := func() {
		sm := ui.Untrack(readSM)
		ed.setErr("")
		saveReq := domain.AgentSave{Scope: ed.scope, Draft: cloneAgentDraft(ed.draft)}
		if ed.record != nil {
			if ed.copy {
				saveReq.CopyFrom = ed.record.ID
			} else {
				saveReq.ID, saveReq.Revision = ed.record.ID, ed.record.Revision
			}
		}
		saved, err := p.Registry().Definitions().Save(ed.project, saveReq, tools)
		if err != nil {
			ed.setErr(defErrorText(err, sm.en))
			return
		}
		st.clearEditorDraft(ed.draftKey)
		st.highlightName = saved.Definition.Name
		st.notice = sm.savedForNext
		st.errText = ""
		st.editor = nil
		p.bumpUI(kit.DomainSettings, kit.DomainOverlays, kit.DomainPlugins, kit.DomainComposer)
	}

	overlay.ModalDialog(overlay.ModalDialogSpec{
		BackdropKey: "subagents-editor-backdrop",
		DialogKey:   "subagents-editor-dialog",
		Label:       func() string { return ui.Untrack(titleFn) },
		Width:       640,
		BlockClose:  func() bool { return ed.avatarPickerOpenSig.Get() || ed.scopeOpenSig.Get() || st.deleteTarget != nil },
		OnClose: func() {
			st.stashEditorDraft()
			st.editor = nil
			p.bumpOverlay()
		},
		Body: func() {
			ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(theme.Space20), s.Gap(theme.Space16)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(theme.Space4)).Children(func() {
					ui.Text(titleFn).Style(s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold), s.TextColor(palInk(r)))
					ui.Text(subtitleFn).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(palMuted(r)))
				})
				layout.NativeScroll("subagents-ed-scroll", ed.ensureScroll(), layout.NativeScrollOptions{TopInset: 4, BottomInset: func() float32 { return 4 }}, func() {
					p.buildEditorFields(r, readSM, readReduced, ed, editing, tools)
				})
				p.buildEditorFooter(r, readSM, ed, editing, submit)
			})
		},
	})
}

func (p *Plugin) buildEditorFields(r ui.Reader[theme.Palette], readSM func() settingsMsg, readReduced func() bool, ed *agentEditorState, editing bool, tools []domain.ToolOption) {
	smInit := ui.Untrack(readSM)
	scopeLabel := func(sc domain.AgentScope) string {
		sm := readSM()
		if sc == domain.AgentScopeProject {
			return chooseStr(ed.projectName != "", ed.projectName, sm.currentProject)
		}
		return sm.allProjects
	}
	fieldCol := func(key string, labelFn func() string, colAttrs []s.Attr, body func()) {
		ui.Column().Key(key).Style(append(colAttrs, s.Gap(theme.Space6))...).Children(func() {
			ui.Text(labelFn).Style(s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.TextColor(palInk(r)))
			body()
		})
	}
	ui.Column().Key("subagents-ed-fields").Style(s.Width(s.Fill), s.Gap(theme.Space12)).Children(func() {
		ui.Row().Key("subagents-ed-head").Style(s.Width(s.Fill), s.Align(s.End), s.Gap(theme.Space12)).Children(func() {
			p.buildEditorAvatarBox(r, readSM, ed)
			fieldCol("subagents-ed-name", func() string { return readSM().nameLabel }, []s.Attr{s.Grow(1), s.MinWidth(0)}, func() {
				form.TextField(form.TextFieldSpec{
					BoxKey:      "subagents-ed-name-box",
					InputKey:    "subagents-ed-name-in",
					Value:       ed.nameSig,
					Label:       func() string { return smInit.nameLabel },
					Placeholder: func() string { return "code-reviewer" },
					Height:      theme.HeightForm,
					Disabled:    editing,
					AutoFocus:   ed.focusName,
					Ref:         &ed.nameHandle,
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
						s.Width(s.Fill), s.Height(theme.HeightForm), s.Padding(0, theme.Space10), s.BorderWidth(1), s.Align(s.Center),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RBtn), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
						}),
					).Tooltip(func() string { return readSM().scopeFixed }).Children(func() {
						ui.Text(func() string { return scopeLabel(ed.scope) }).Style(s.FontSize(theme.FontControl), s.TextColor(palMuted(r)), s.SingleLine(true))
					})
				} else {
					form.Select(form.SelectSpec{
						Key:       "subagents-ed-scope-sel",
						Label:     smInit.scopeLabel,
						Value:     func() string { return scopeLabel(ed.scopeSig.Get()) },
						FillWidth: true,
						Height:    theme.HeightForm,
						Open:      ed.scopeOpenSig.Get,
						Ref:       &ed.scopeBtn,
						OnClick: func() {
							ed.setScopeOpen(!ed.scopeOpenSig.Peek())
							ed.setAvatarPickerOpen(false)
						},
					})
				}
			})
		})
		fieldCol("subagents-ed-desc", func() string { return readSM().purposeLabel }, []s.Attr{s.Width(s.Fill)}, func() {
			form.TextField(form.TextFieldSpec{
				BoxKey:      "subagents-ed-desc-box",
				InputKey:    "subagents-ed-desc-in",
				Value:       ed.descSig,
				Label:       func() string { return smInit.purposeLabel },
				Placeholder: func() string { return smInit.purposePlaceholder },
				Height:      theme.HeightForm,
				Ref:         &ed.descHandle,
				OnChange: func(v string) {
					ed.draft.Description = v
					ed.clearErrAndLeaving()
				},
			})
		})
		fieldCol("subagents-ed-prompt", func() string { return readSM().instructionsLabel }, []s.Attr{s.Width(s.Fill)}, func() {
			ui.Box().Key("subagents-ed-prompt-box").Style(s.Width(s.Fill), s.Padding(theme.Space8, theme.Space10), s.BorderWidth(1),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RBtn), s.Background(cur.Input), s.BorderColor(cur.Line), s.Hover(s.BorderColor(cur.InkFaint.Alpha(0.55))),
						s.FocusWithin(s.BorderColor(cur.Accent.Alpha(0.55))), theme.HoverWithAttr(motion.FieldFocusSpec(), cur.Animating))
				})).Children(func() {
				ui.TextAreaBase(ed.promptSig).
					Placeholder(smInit.instructionsPlaceholder).
					OnChange(func() {
						ed.draft.Prompt = ed.promptSig.Peek()
						ed.clearErrAndLeaving()
					}).
					Key("subagents-ed-prompt-in").
					Style(
						s.Width(s.Fill),
						s.MinHeight(132),
						s.MaxHeight(220),
						s.Font("monospace"),
						s.FontSize(theme.FontControl),
						s.LineHeight(1.45),
						s.TextColor(palInk(r)),
						s.PlaceholderColor(palFaint(r)),
					).
					Label(func() string { return readSM().instructionsLabel }).
					ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
			})
		})
		p.buildEditorToolsField(r, readSM, ed, tools)
		if ed.record != nil && hasAdvancedDefinition(ed.record.Definition) {
			p.buildEditorAdvancedDisclosure(r, readSM, readReduced, ed)
		}
		ui.Text(func() string { return readSM().draftNote }).Style(s.FontSize(theme.FontLabel), s.LineHeight(1.45), s.TextColor(palFaint(r)))
		ui.Show(func() bool { return ed.errSig.Get() != "" }, func() {
			ui.Text(ed.errSig).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(palDanger(r)))
		})
	})
}

func (p *Plugin) buildEditorAvatarBox(r ui.Reader[theme.Palette], readSM func() settingsMsg, ed *agentEditorState) {
	pickTip, shuffleTip := func() string { return readSM().pickAvatar }, func() string { return readSM().shuffleAvatar }
	ui.Row().Key("subagents-ed-avatar-wrap").Style(s.Align(s.End), s.Gap(theme.Space4), s.NoShrink(true)).Children(func() {
		avHover := ui.NewSignal(false)
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:      "subagents-ed-avatar-btn",
			Label:    pickTip,
			Tooltip:  pickTip,
			Tone:     primitive.ToneBare,
			Radius:   primitive.RadiusCard,
			Width:    44,
			Height:   44,
			Justify:  s.Center,
			Expanded: ed.avatarPickerOpenSig.Get,
			Ref:      &ed.avatarBtn,
			ExtraStyle: []s.Attr{
				s.BorderWidth(1),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(
						s.Background(cur.Card),
						s.BorderColor(cur.Line),
						s.Hover(s.Background(cur.CardHover)),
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
				ui.DynamicOn(ed.avatarSig.Get, func(string) {
					display.AgentMascotStatic("subagents-ed-av-face", editorFace(ed), 36, func() display.AvatarMood {
						if avHover.Get() || ed.avatarPickerOpenSig.Get() {
							return display.AvatarMoodListening
						}
						return display.AvatarMoodIdle
					}, avHover, ui.Untrack(readSM).pickAvatar)
				})
			},
		})
		action.IconButton(action.IconSpec{
			Key:      "subagents-ed-avatar-shuffle",
			Icon:     icons.Shuffle,
			Label:    shuffleTip,
			Tooltip:  shuffleTip,
			Size:     22,
			IconSize: 12,
			Tone:     action.IconToneMuted,
			OnClick: func() {
				ed.setAvatar(display.FormatAvatar(display.FreshMascotAvatar(append(slices.Clone(ed.taken), editorFace(ed)))))
				ed.setLeaving(false)
			},
		})
	})
}

func (p *Plugin) buildEditorToolsField(r ui.Reader[theme.Palette], readSM func() settingsMsg, ed *agentEditorState, tools []domain.ToolOption) {
	smInit, risky, seen := ui.Untrack(readSM), map[string]bool{}, map[string]bool{}
	names := make([]string, 0, len(tools)+len(ed.draft.Tools))
	addName := func(n string) {
		if !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	for _, t := range tools {
		if isRiskyToolKind(t.Kind) {
			risky[t.Name] = true
		}
		addName(t.Name)
	}
	for _, t := range ed.draft.Tools {
		addName(t)
	}

	ui.Column().Key("subagents-ed-tools").Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(theme.Space6)).Children(func() {
		ui.Text(func() string { return readSM().allowedTools }).Style(s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.TextColor(palInk(r)))
		form.Segmented("subagents-ed-tools-seg", ed.toolsSegSig, []string{smInit.allToolsOption, smInit.customTools}, false, func(segIdx int) {
			ed.draft.AllTools = segIdx == 0
			if !ed.draft.AllTools && len(ed.draft.Tools) == 0 {
				ed.draft.Tools = starterToolNames(tools)
			}
			ed.clearErrAndLeaving()
			ed.bump()
		})
		ui.Text(func() string { return readSM().toolsNote }).Style(s.FontSize(theme.FontLabel), s.TextColor(palFaint(r)))
		ui.Show(func() bool { return ed.toolsSegSig.Get() != 0 }, func() {
			ui.Row().Key("subagents-ed-tools-grid").Style(s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space6), s.Padding(theme.Space4, 0, 0, 0)).Children(func() {
				for _, tName := range names {
					name := tName
					checkedFn := func() bool {
						_ = ed.rev.Get()
						return slices.Contains(ed.draft.Tools, name)
					}
					p.buildToolChip(r, name, checkedFn, risky[name], func() {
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

func (p *Plugin) buildToolChip(r ui.Reader[theme.Palette], name string, checkedFn func() bool, risky bool, onToggle func()) {
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:     "subagents-tool-" + name,
		Label:   func() string { return name },
		Tone:    primitive.ToneBare,
		Radius:  primitive.RadiusBtn,
		Width:   134,
		Height:  theme.HeightMD,
		Padding: s.Padding(0, theme.Space8),
		Align:   s.Center,
		ExtraStyle: []s.Attr{
			s.BorderWidth(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Background(cur.Card), s.BorderColor(cur.LineSoft), s.Hover(s.Background(cur.CardHover)))
			}),
			theme.HoverOf(r),
		},
		OnClick: onToggle,
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6), s.MinWidth(0)).Children(func() {
				ui.Box().Style(
					s.Width(15), s.Height(15), s.Radius(4), s.BorderWidth(1), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						if checkedFn() {
							return s.Of(s.Background(cur.Ink), s.BorderColor(cur.Ink))
						}
						return s.Of(s.Background(s.Transparent), s.BorderColor(cur.Line))
					}),
				).Children(func() {
					ui.Show(checkedFn, func() { ui.Icon(icons.Check).Style(s.Width(11), s.Height(11), s.TextColor(palShell(r))) })
				})
				ui.Text(name).Style(s.Font("monospace"), s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.TextColor(palInk(r)), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				if risky {
					ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(palDanger(r)), s.NoShrink(true))
				}
			})
		},
	})
}

func (p *Plugin) buildEditorAdvancedDisclosure(r ui.Reader[theme.Palette], readSM func() settingsMsg, readReduced func() bool, ed *agentEditorState) {
	def := ed.record.Definition
	ui.Column().Key("subagents-ed-adv").Style(s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RBtn), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		})).Children(func() {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:       "subagents-ed-adv-btn",
			Label:     func() string { return readSM().advancedTitle },
			Tone:      primitive.ToneGhost,
			Radius:    primitive.RadiusNone,
			FillWidth: true,
			Height:    theme.HeightMD,
			Padding:   s.Padding(0, theme.Space10),
			Align:     s.Center,
			Expanded:  ed.advancedOpenSig.Get,
			OnClick:   func() { ed.setAdvancedOpen(!ed.advancedOpenSig.Peek()) },
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
					rot := theme.AnimateToOrJump(func() float32 {
						if ed.advancedOpenSig.Get() {
							return 90
						}
						return 0
					}, ui.Animation{Duration: motion.DurationSmall, Ease: motion.EaseOutStrong}, readReduced)
					ui.Icon(icons.Chevron).Style(s.Width(12), s.Height(12), s.TextColor(palMuted(r)), s.NoShrink(true), ui.LivePose(func() s.Transform { return s.Transform{Rotate: rot.Get()} }))
					ui.Text(func() string { return readSM().advancedTitle }).Style(s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.TextColor(palInk(r)), s.SingleLine(true))
				})
			},
		})
		display.CollapseDynamic("subagents-ed-adv-body", ed.advancedOpenSig.Get, readReduced, func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(theme.Space10), s.Gap(theme.Space6), s.BorderWidth(1, 0, 0, 0), s.BorderColor(palLineSoft(r))).Children(func() {
				ui.Text(func() string { return readSM().advancedNote }).Style(s.FontSize(theme.FontLabel), s.LineHeight(1.4), s.TextColor(palMuted(r)))
				ui.Text(formatAdvancedJSON(def)).Style(s.Font("monospace"), s.FontSize(theme.FontLabel), s.LineHeight(1.4), s.TextColor(palMuted(r))).Selectable()
			})
		})
	})
}

func (p *Plugin) buildEditorFooter(r ui.Reader[theme.Palette], readSM func() settingsMsg, ed *agentEditorState, editing bool, submit func()) {
	st, smInit := p.settings, ui.Untrack(readSM)
	discard := func() {
		st.clearEditorDraft(ed.draftKey)
		st.editor = nil
		p.bumpOverlay()
	}
	ui.Row().Key("subagents-ed-footer").Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
		ui.Show(ed.leavingSig.Get, func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
				ui.Text(func() string { return readSM().unsaved }).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(palInk(r)))
				ui.Spacer()
				overlay.DialogActionButton("subagents-ed-keep", smInit.keepEditing, overlay.DialogToneSecondary, false, func() { ed.setLeaving(false) })
				overlay.DialogActionButton("subagents-ed-discard", smInit.discard, overlay.DialogToneDanger, false, discard)
			})
		})
		ui.Show(func() bool { return !ed.leavingSig.Get() }, func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
				if editing && ed.record.Scope != domain.AgentScopeBuiltin && !ed.record.Customized {
					overlay.DialogActionButton("subagents-ed-delete", smInit.deleteBtn, overlay.DialogToneDanger, false, func() {
						cp := *ed.record
						st.deleteTarget, st.deleteFromEditor = &cp, true
						p.bumpOverlay()
					})
				}
				ui.Spacer()
				overlay.DialogActionButton("subagents-ed-cancel", smInit.cancel, overlay.DialogToneSecondary, false, func() {
					if ed.isDirty() {
						ed.setLeaving(true)
						return
					}
					discard()
				})
				overlay.DialogActionButton("subagents-ed-save", smInit.save, overlay.DialogTonePrimary, false, submit)
			})
		})
	})
}

func editorFace(ed *agentEditorState) display.Avatar {
	if face, ok := display.ParseAvatar(ed.draft.Avatar); ok {
		return face
	}
	if face, ok := display.ParseAvatar(ed.initialDraft.Avatar); ok {
		return face
	}
	return display.FreshMascotAvatar(ed.taken)
}

func hasAdvancedDefinition(def domain.RoleSpec) bool {
	return strings.TrimSpace(def.Model) != "" || def.HasOutputSchema() || def.YieldMode == guard.YieldStrict
}

func formatAdvancedJSON(def domain.RoleSpec) string {
	b, err := json.MarshalIndent(struct {
		Model      string          `json:"model,omitempty"`
		Output     json.RawMessage `json:"output,omitempty"`
		SchemaMode guard.YieldMode `json:"schemaMode,omitempty"`
	}{Model: def.Model, Output: def.OutputSchema, SchemaMode: def.YieldMode}, "", "  ")
	if err != nil {
		return "{}"
	}
	return string(b)
}

func (p *Plugin) appReducedStatic() bool {
	return !theme.IsBound() && p.app != nil && p.app.ReduceMotion()
}

func (p *Plugin) reducedReader(r ui.Reader[theme.Palette]) func() bool {
	palRed := theme.ReducedOf(r)
	return func() bool {
		if theme.IsBound() {
			return palRed()
		}
		return palRed() || (p.app != nil && p.app.ReduceMotion())
	}
}

func cardSurfaceStyle(r ui.Reader[theme.Palette], danger bool) s.Attr {
	return theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(chooseColor(danger, cur.Danger.Alpha(0.45), cur.LineSoft)))
	})
}

func (p *Plugin) handleStatusIslandAction(sessionID, islandKey, actionID string, tasks []domain.TaskRecord) {
	p.ui.setIslandOpen(islandKey, false)
	if actionID == "approve" {
		for _, t := range tasks {
			if t.State.IsActive() && p.hasPendingApproval(t.SessionID) {
				p.OpenPanelForTask(sessionID, t.ID)
				return
			}
		}
	}
	if len(tasks) > 0 {
		p.OpenPanelForTask(sessionID, p.resolveSelectedTask(sessionID, tasks).ID)
	}
}
