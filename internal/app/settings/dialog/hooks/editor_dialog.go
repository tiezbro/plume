// editor_dialog.go 渲染新建/编辑钩子模态弹窗（全输入框 FocusBind 支持 Esc 真失焦、9 事件选择与 Shell/进程模式联动）。
package hooks

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	corehooks "plume/internal/core/agent/runtime/hooks"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

type hookEditorSignals struct {
	event   *ui.Signal[corehooks.Event]
	name    *ui.Signal[string]
	matcher *ui.Signal[string]
	modeSeg *ui.Signal[int]
	cmd     *ui.Signal[string]
	args    *ui.Signal[string]
	timeout *ui.Signal[string]
	async   *ui.Signal[bool]
	enabled *ui.Signal[bool]
	focus   *ui.Signal[string]
	errText *ui.Signal[string]
	saving  *ui.Signal[bool]
}

func modeSegValue(m corehooks.ExecMode) int {
	if m == corehooks.ModeProcess {
		return 1
	}
	return 0
}

func newHookEditorSignals(ed *EditorState) *hookEditorSignals {
	return &hookEditorSignals{
		event:   ui.NewSignal(ed.Event),
		name:    ui.NewSignal(ed.Name),
		matcher: ui.NewSignal(ed.Matcher),
		modeSeg: ui.NewSignal(modeSegValue(ed.Mode)),
		cmd:     ui.NewSignal(ed.Command),
		args:    ui.NewSignal(ed.ArgsText),
		timeout: ui.NewSignal(ed.TimeoutText),
		async:   ui.NewSignal(ed.Async),
		enabled: ui.NewSignal(ed.Enabled),
		focus:   ui.NewSignal(ed.FocusField),
		errText: ui.NewSignal(ed.Error),
		saving:  ui.NewSignal(ed.Saving),
	}
}

func (es *hookEditorSignals) syncFrom(ed *EditorState) {
	if es.event.Peek() != ed.Event {
		es.event.Set(ed.Event)
	}
	if es.name.Peek() != ed.Name {
		es.name.Set(ed.Name)
	}
	if es.matcher.Peek() != ed.Matcher {
		es.matcher.Set(ed.Matcher)
	}
	if wantMode := modeSegValue(ed.Mode); es.modeSeg.Peek() != wantMode {
		es.modeSeg.Set(wantMode)
	}
	if ed.Mode != corehooks.ModeProcess && ed.FocusField == "args" {
		ed.FocusField = "dialog"
	}
	if es.cmd.Peek() != ed.Command {
		es.cmd.Set(ed.Command)
	}
	if es.args.Peek() != ed.ArgsText {
		es.args.Set(ed.ArgsText)
	}
	if es.timeout.Peek() != ed.TimeoutText {
		es.timeout.Set(ed.TimeoutText)
	}
	if es.async.Peek() != ed.Async {
		es.async.Set(ed.Async)
	}
	if es.enabled.Peek() != ed.Enabled {
		es.enabled.Set(ed.Enabled)
	}
	if es.focus.Peek() != ed.FocusField {
		es.focus.Set(ed.FocusField)
	}
	if es.errText.Peek() != ed.Error {
		es.errText.Set(ed.Error)
	}
	if es.saving.Peek() != ed.Saving {
		es.saving.Set(ed.Saving)
	}
}

func buildHookEditorDialog(st *State, host Host, ic Icons) {
	ed := &st.Editor
	if !ed.Open {
		return
	}
	es := newHookEditorSignals(ed)
	st.editorGen++
	myGen := st.editorGen
	st.syncEditor = func() { es.syncFrom(ed) }
	ui.OnCleanup(func() {
		if st.editorGen == myGen {
			st.syncEditor = nil
		}
	})

	ui.Watch(es.focus.Get, func(next, _ string) {
		ed.FocusField = next
	})

	title := locales.HooksAddHook()
	if ed.Editing {
		title = locales.HooksEditHook()
	}
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })

	isInputFocused := func() bool {
		f := es.focus.Peek()
		argsFocused := es.modeSeg.Peek() == 1 && (f == "args" || (ed.ArgsHandle.Valid() && ui.Untrack(ed.ArgsHandle.Focused)))
		return f == "name" || f == "matcher" || f == "command" || f == "timeout" || argsFocused ||
			(ed.NameHandle.Valid() && ui.Untrack(ed.NameHandle.Focused)) ||
			(ed.MatcherHandle.Valid() && ui.Untrack(ed.MatcherHandle.Focused)) ||
			(ed.CommandHandle.Valid() && ui.Untrack(ed.CommandHandle.Focused)) ||
			(ed.TimeoutHandle.Valid() && ui.Untrack(ed.TimeoutHandle.Focused))
	}

	type footerBtnState struct {
		saving  bool
		canSave bool
	}
	footerMemo := ui.NewMemo(func() footerBtnState {
		saving := es.saving.Get()
		canSave := strings.TrimSpace(es.cmd.Get()) != "" && !saving
		return footerBtnState{saving: saving, canSave: canSave}
	})

	overlay.ModalDialog(overlay.ModalDialogSpec{
		BackdropKey: "hooks-editor-backdrop",
		DialogKey:   "hooks-editor-dialog",
		Label:       func() string { return title },
		Width:       EditorWidth,
		BlockClose:  func() bool { return ed.Saving || st.DeleteTarget != nil },
		OnEscape: func() bool {
			if isInputFocused() {
				ed.FocusField = "dialog"
				es.focus.Set("dialog")
				return true
			}
			return false
		},
		OnClose: st.closeEditor,
		Body: func() {
			ui.Column().Key("hooks-editor-shell").Style(
				s.Width(s.Fill), s.Grow(1), s.MinHeight(0),
				s.Padding(theme.Space20), s.Gap(theme.Space16),
			).Children(func() {
				// 将 "dialog" 绑定到与输入框平级的标题栏（非祖先节点），确保 Esc 退焦时 FocusBind 将焦点移出输入框。
				ui.Row().Key("hooks-editor-head").Style(s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Gap(theme.Space8)).FocusBind(es.focus, "dialog").Children(func() {
					ui.Icon(ic.Hook).Style(s.Width(16), s.Height(16), s.TextColor(inkMuted), s.NoShrink(true))
					ui.Text(title).Style(s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold), s.TextColor(ink))
				})

				layout.NativeScroll("hooks-editor-scroll", nil, layout.NativeScrollOptions{
					TopInset:    4,
					BottomInset: func() float32 { return 4 },
				}, func() {
					buildEditorFields(r, st.Scope == ScopeProject, ed, es, ic)
				})

				ui.Row().Key("hooks-editor-footer").Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
					ui.Spacer()
					ui.DynamicOn(footerMemo.Get, func(fs footerBtnState) {
						overlay.DialogActionButton("hooks-ed-cancel", locales.HooksCancel(), overlay.DialogToneSecondary, fs.saving, st.closeEditor)
						overlay.DialogActionButton("hooks-ed-save", locales.HooksSave(), overlay.DialogTonePrimary, !fs.canSave, func() {
							_ = SaveEditorHook(st, host) // 校验与落盘错误由 ed.Error 内联展示。
						})
					})
				})
			})
		},
	})
}

func buildEditorFields(r ui.Reader[theme.Palette], isProject bool, ed *EditorState, es *hookEditorSignals, ic Icons) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })
	fieldBoxAttr := s.Of(
		s.Width(s.Fill), s.Height(theme.HeightForm), s.Padding(0, theme.Space10),
		s.Align(s.Center), s.BorderWidth(1),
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

	ui.Column().Key("hooks-ed-fields").Style(s.Width(s.Fill), s.Gap(theme.Space12)).Children(func() {
		// 1. 生命周期事件选择网格（9 大事件直接展示，避免模态嵌套 Popover）
		ui.Column().Key("hooks-ed-event-sec").Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
			ui.Text(locales.HooksEventFieldLabel).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
			ui.Row().Key("hooks-ed-event-grid").Style(s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space6)).Children(func() {
				for _, rawEv := range corehooks.AllEvents {
					ev := rawEv
					isActive := func() bool { return es.event.Get() == ev }
					primitive.ClickableBox(primitive.ClickableBoxSpec{
						Key:     "hooks-ed-ev-" + string(ev),
						Label:   func() string { return string(ev) },
						Tone:    primitive.ToneBare,
						Radius:  primitive.RadiusSM,
						Height:  theme.HeightCompact,
						Padding: s.Padding(0, theme.Space8),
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
							ed.Event = ev
							es.event.Set(ev)
						},
						Children: func(_ primitive.InteractiveState) {
							ui.Text(string(ev)).Style(s.Font("monospace"), s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium), s.SingleLine(true))
						},
					})
				}
			})
			ui.Show(func() bool { return eventDescriptionText(es.event.Get()) != "" }, func() {
				ui.Text(func() string { return eventDescriptionText(es.event.Get()) }).Style(s.FontSize(theme.FontLabel), s.TextColor(inkFaint))
			})
		})

		// 2. 匹配词输入
		ui.Column().Key("hooks-ed-matcher-sec").Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
			ui.Text(locales.HooksMatcherFieldLabel).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
			buildFocusInput(r, fieldBoxAttr, "hooks-ed-matcher", es.matcher, &ed.Matcher, &ed.MatcherHandle, es.focus, "matcher",
				locales.HooksMatcherFieldLabel(), func() string { return matcherPlaceholder(es.event.Get()) }, true, ed, clearErr)
		})

		// 3. 名称（可选）
		ui.Column().Key("hooks-ed-name-sec").Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
			ui.Text(locales.HooksNameFieldLabel).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
			buildFocusInput(r, fieldBoxAttr, "hooks-ed-name", es.name, &ed.Name, &ed.NameHandle, es.focus, "name",
				locales.HooksNameFieldLabel(), locales.HooksNamePlaceholder(), false, ed, clearErr)
		})

		// 4. 执行模式切换（Shell / 进程）
		ui.Column().Key("hooks-ed-mode-sec").Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
			ui.Text(locales.HooksModeFieldLabel).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
			form.SegmentedOptions("hooks-ed-mode-seg", es.modeSeg, []form.SegmentedOption{
				{Label: locales.HooksModeShell},
				{Label: locales.HooksModeProcess},
			}, false, func(modeIdx int) {
				if modeIdx == 1 {
					ed.Mode = corehooks.ModeProcess
				} else {
					ed.Mode = corehooks.ModeShell
					if es.focus.Peek() == "args" || ed.FocusField == "args" || es.focus.Peek() == "" {
						ed.FocusField = "dialog"
						es.focus.Set("dialog")
					}
				}
				clearErr()
			})
		})

		// 5. 命令与参数
		ui.Column().Key("hooks-ed-cmd-sec").Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
			ui.Text(locales.HooksCommandFieldLabel).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
			buildFocusInput(r, fieldBoxAttr, "hooks-ed-cmd", es.cmd, &ed.Command, &ed.CommandHandle, es.focus, "command",
				locales.HooksCommandFieldLabel(), func() string {
					if es.modeSeg.Get() == 1 {
						return locales.HooksCommandPlaceholderBin()
					}
					return locales.HooksCommandPlaceholderSh()
				}, true, ed, clearErr)
		})

		ui.Show(func() bool { return es.modeSeg.Get() == 1 }, func() {
			ui.Column().Key("hooks-ed-args-sec").Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
				ui.Text(locales.HooksArgsFieldLabel).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
				buildFocusInput(r, fieldBoxAttr, "hooks-ed-args", es.args, &ed.ArgsText, &ed.ArgsHandle, es.focus, "args",
					locales.HooksArgsFieldLabel(), locales.HooksArgsPlaceholder(), true, ed, clearErr)
				ui.Text(locales.HooksArgsHint).Style(s.FontSize(theme.FontLabel), s.TextColor(inkFaint))
			})
		})

		// 6. 超时时间（秒）
		ui.Column().Key("hooks-ed-timeout-sec").Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
			ui.Text(locales.HooksTimeoutFieldLabel).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
			buildFocusInput(r, fieldBoxAttr, "hooks-ed-timeout", es.timeout, &ed.TimeoutText, &ed.TimeoutHandle, es.focus, "timeout",
				locales.HooksTimeoutFieldLabel(), locales.HooksTimeoutPlaceholder(), true, ed, clearErr)
		})

		// 7. 后台异步与启用开关
		ui.Column().Key("hooks-ed-switches").Style(
			s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
			}),
		).Children(func() {
			buildSwitchRow(r, "hooks-ed-async", locales.HooksAsyncFieldLabel(), locales.HooksAsyncFieldDetail(), es.async, false, func(on bool) {
				ed.Async = on
			})
			buildSwitchRow(r, "hooks-ed-enabled", locales.HooksEnabledFieldLabel(), locales.HooksEnabledFieldDetail(), es.enabled, true, func(on bool) {
				ed.Enabled = on
			})
		})

		if isProject {
			feedback.Banner(feedback.BannerSpec{
				Key:    "hooks-ed-autotrust-banner",
				Tone:   feedback.BannerInfo,
				Icon:   ic.Approve,
				Detail: locales.HooksAutoTrustNotice,
			})
		}

		ui.Show(func() bool { return es.errText.Get() != "" }, func() {
			ui.Text(es.errText).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(danger))
		})
	})
}
