// render_controls.go 实现按钮、开关与文本输入表单控件节点的零重建 Retained 原生渲染、IME 预编辑绑定与按压守卫（选择器见 render_select.go）。
package pluginsurface

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/wJiaaa/plume/pkg/uischema"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

func (st *State) renderButtonNodeReactive(key string, ms *mountedSurface, initNode uischema.Node, nodeFn func() uischema.Node, compact bool) {
	size := action.SizeMD
	if compact {
		size = action.SizeSM
	}
	styleMemo := ui.NewMemo(func() uischema.ActionStyle { return nodeFn().EffectiveStyle() })
	var icon *ui.SVG
	if initNode.Icon != "" {
		icon = resolveSurfaceIcon(initNode.Icon)
	}
	ui.DynamicOn(styleMemo.Get, func(actStyle uischema.ActionStyle) {
		guard := newActionPressGuard()
		actionIDFn := func() string { return initNode.ID }
		btn := action.Button(action.ButtonSpec{
			Key:   key + "-btn-" + initNode.ID,
			Label: func() string { return nodeFn().Label },
			Icon:  icon,
			Tooltip: func() string {
				n := nodeFn()
				if n.Tooltip != "" {
					return n.Tooltip
				}
				return n.Href
			},
			Tone:     mapActionTone(actStyle),
			Size:     size,
			Disabled: func() bool { return ms.surf().Document.Disabled || nodeFn().Disabled },
			OnClick:  func() { guard.submitClick(ms, actionIDFn) },
		})
		guard.attachPress(btn, ms, actionIDFn)
	})
}

func (st *State) fieldChangeCommitter(ms *mountedSurface, fieldKey draftFieldKey, nodeFn func() uischema.Node) func() {
	return func() {
		if ms == nil {
			return
		}
		if ms.draft != nil {
			ms.draft.markFieldEdited(fieldKey)
		}
		if ms.st != nil && ui.Untrack(func() bool { return nodeFn().SubmitOnChange }) {
			_ = ms.st.SubmitActionForRevision(ms.displayed, ms.mountID, fieldKey.id)
		}
	}
}

func (st *State) renderToggleNodeReactive(key string, ms *mountedSurface, initNode uischema.Node, nodeFn func() uischema.Node, mode nodeRenderMode) {
	r := theme.Reader()
	fieldKey := draftFieldKey{id: initNode.ID, kind: uischema.NodeToggle}
	valSig := ms.draft.boolSignal(initNode)
	disabledFn := func() bool { return ms.surf().Document.Disabled || nodeFn().Disabled }
	labelFn := func() string { return nodeFn().Label }
	tooltipFn := func() string { return nodeFn().Tooltip }
	commitField := st.fieldChangeCommitter(ms, fieldKey, nodeFn)
	commit := func(on bool) {
		if ui.Untrack(disabledFn) || ms.draft == nil {
			return
		}
		if valSig.Peek() != on {
			valSig.Set(on)
		}
		commitField()
	}

	inline := mode.compact || mode.inRow
	rowAttrs := []s.Attr{
		s.Align(s.Center),
		s.Dynamic(func() s.Attr {
			if disabledFn() {
				return s.Opacity(0.45)
			}
			return s.Of()
		}),
	}
	if inline {
		rowAttrs = append(rowAttrs, s.Gap(theme.Space6), s.NoShrink(true))
	} else {
		rowAttrs = append(rowAttrs, s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Gap(theme.Space8), s.MinHeight(theme.HeightSM))
	}

	ui.Row().Key(key + "-tgl-" + initNode.ID).Style(rowAttrs...).Children(func() {
		var boxExtra []s.Attr
		fontSize := theme.FontControl
		if inline {
			fontSize = theme.FontCaption
		} else {
			boxExtra = []s.Attr{s.Grow(1), s.MinWidth(0)}
		}
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:        key + "-tgl-lbl-" + initNode.ID,
			Label:      labelFn,
			Tooltip:    tooltipFn,
			Tone:       primitive.ToneBare,
			Radius:     primitive.RadiusSM,
			Align:      s.Center,
			Justify:    s.Start,
			Disabled:   disabledFn,
			ExtraStyle: boxExtra,
			OnClick:    func() { commit(!valSig.Peek()) },
			Children: func(primitive.InteractiveState) {
				lblAttrs := []s.Attr{
					s.FontSize(fontSize),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
						if disabledFn() {
							return cur.InkFaint
						}
						return cur.Ink
					})),
				}
				if inline {
					lblAttrs = append(lblAttrs, s.SingleLine(true), s.NoShrink(true))
					ui.Text(labelFn).Style(lblAttrs...)
					return
				}
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
					ui.Text(labelFn).Style(lblAttrs...)
				})
			},
		})
		sw := form.Switch(key+"-tgl-sw-"+initNode.ID, labelFn, valSig, commit)
		sw.Disabled(disabledFn)
	})
}

func renderInputNodeReactive(key string, ms *mountedSurface, initNode uischema.Node, nodeFn func() uischema.Node) {
	fieldKey := draftFieldKey{id: initNode.ID, kind: uischema.NodeInput}
	field := ms.draft.fieldFor(initNode)
	valSig := field.textSig
	errSig := field.errSig
	disabledFn := func() bool { return ms.surf().Document.Disabled || nodeFn().Disabled }
	labelFn := func() string { return nodeFn().Label }
	placeholderFn := func() string { return nodeFn().Placeholder }
	var errFn func() string
	var hasErr func() bool
	if errSig != nil {
		errFn = errSig.Get
		hasErr = func() bool { return errSig.Get() != "" }
	}
	onEdit := func() {
		if !ui.Untrack(disabledFn) && ms.draft != nil {
			ms.draft.markFieldEdited(fieldKey)
		}
	}

	inPrefix := key + "-in-" + initNode.ID
	renderReactiveField(
		key+"-fld-"+initNode.ID,
		labelFn,
		func() bool { return nodeFn().Required },
		func() string { return nodeFn().Tooltip },
		errFn,
		func() {
			if initNode.Multiline && !initNode.Secret {
				renderMultilineInput(inPrefix, labelFn, placeholderFn, disabledFn, valSig, hasErr, field, onEdit)
				return
			}
			renderSingleLineInput(inPrefix, labelFn, placeholderFn, disabledFn, valSig, hasErr, initNode.Secret, field, onEdit)
		},
	)
}

func renderReactiveField(
	key string,
	labelFn func() string,
	requiredFn func() bool,
	hintFn func() string,
	errFn func() string,
	control func(),
) {
	r := theme.Reader()
	inkFaint := theme.ColorOf(r, colorInkFaint)
	ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(theme.Space4)).Children(func() {
		ui.Show(func() bool { return labelFn() != "" }, func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space4), s.Align(s.Center)).Children(func() {
				ui.Text(labelFn).Style(s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.TextColor(s.Palette.TextMuted))
				ui.Show(requiredFn, func() {
					ui.Text("*").Style(s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.TextColor(s.Palette.Danger))
				})
			})
		})
		if control != nil {
			control()
		}
		if errFn != nil {
			ui.Show(func() bool { return errFn() != "" }, func() {
				ui.Text(errFn).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.4), s.TextColor(s.Palette.Danger))
			}, func() {
				ui.Show(func() bool { return hintFn() != "" }, func() {
					ui.Text(hintFn).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.4), s.TextColor(inkFaint))
				})
			})
			return
		}
		ui.Show(func() bool { return hintFn() != "" }, func() {
			ui.Text(hintFn).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.4), s.TextColor(inkFaint))
		})
	})
}

func renderSingleLineInput(
	inPrefix string,
	labelFn, placeholderFn func() string,
	disabledFn func() bool,
	valSig *ui.Signal[string],
	hasErr func() bool,
	secret bool,
	field *draftField,
	onChange func(),
) {
	r := theme.Reader()
	ui.Row().Key(inPrefix+"-box").Style(
		s.Width(s.Fill),
		s.Height(theme.HeightDefault),
		s.Padding(0, theme.Space8),
		s.BorderWidth(1),
		s.Align(s.Center),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			disabled := disabledFn()
			base := []s.Attr{
				s.Radius(cur.RBtn),
				s.Background(cur.Input),
				s.BorderColor(cur.Line),
				theme.HoverWithAttr(motion.FieldFocusSpec(), cur.Animating),
			}
			if disabled {
				base = append(base, s.Opacity(0.50))
			} else {
				base = append(base,
					s.Hover(s.BorderColor(cur.InkFaint.Alpha(0.55))),
					s.FocusWithin(s.BorderColor(cur.InkFaint.Alpha(0.55))),
				)
			}
			if hasErr != nil {
				base = append(base, s.When(hasErr, s.BorderColor(cur.Danger)))
			}
			return s.Of(base...)
		}),
	).Children(func() {
		ti := ui.TextInputBase(valSig).Placeholder(placeholderFn)
		if secret {
			ti.Password(true)
		}
		ti.OnChange(onChange)
		ti.Key(inPrefix+"-ed").
			Label(labelFn).
			Disabled(disabledFn).
			Style(
				s.PlaceholderColor(theme.ColorOf(r, colorInkFaint)),
				s.FontSize(theme.FontControl),
				s.TextColor(theme.ColorOf(r, colorInk)),
				s.Grow(1), s.MinWidth(0),
			).
			ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
		// 绑定真实输入法预编辑探针，在 syncDraft 协调发布值时避免打断进行中的 IME 组合文本。
		field.bindComposing(func() bool { return ui.Untrack(ti.Composing) })
		ui.OnCleanup(func() { field.unbindComposing() })
	})
}

func renderMultilineInput(
	inPrefix string,
	labelFn, placeholderFn func() string,
	disabledFn func() bool,
	valSig *ui.Signal[string],
	hasErr func() bool,
	field *draftField,
	onChange func(),
) {
	r := theme.Reader()
	ui.Box().Key(inPrefix+"-box").Style(
		s.Width(s.Fill),
		s.Padding(theme.Space6, theme.Space8),
		s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			base := []s.Attr{s.Radius(cur.RBtn), s.Background(cur.Input), s.BorderColor(cur.Line)}
			if disabledFn() {
				base = append(base, s.Opacity(0.50))
			}
			if hasErr != nil {
				base = append(base, s.When(hasErr, s.BorderColor(cur.Danger)))
			}
			return s.Of(base...)
		}),
	).Children(func() {
		ta := ui.TextAreaBase(valSig).Placeholder(placeholderFn)
		ta.OnChange(onChange)
		ta.Key(inPrefix+"-ta").
			Label(labelFn).
			Disabled(disabledFn).
			Style(
				s.Width(s.Fill), s.MinHeight(64), s.MaxHeight(140),
				s.FontSize(theme.FontControl), s.LineHeight(1.45),
				s.TextColor(theme.ColorOf(r, colorInk)), s.PlaceholderColor(theme.ColorOf(r, colorInkFaint)),
			).
			ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
		field.bindComposing(func() bool { return ui.Untrack(ta.Composing) })
		ui.OnCleanup(func() { field.unbindComposing() })
	})
}

func mapActionTone(st uischema.ActionStyle) action.ButtonTone {
	switch st {
	case uischema.StylePrimary:
		return action.ToneAccent
	case uischema.StyleGhost:
		return action.ToneGhost
	case uischema.StyleDanger:
		return action.ToneDanger
	default:
		return action.ToneSecondary
	}
}

func colorInk(cur theme.Palette) s.Color      { return cur.Ink }
func colorInkMuted(cur theme.Palette) s.Color { return cur.InkMuted }
func colorInkFaint(cur theme.Palette) s.Color { return cur.InkFaint }
func colorDanger(cur theme.Palette) s.Color   { return cur.Danger }
func colorAccent(cur theme.Palette) s.Color   { return cur.Accent }
func colorCard(cur theme.Palette) s.Color     { return cur.Card }
func colorLine(cur theme.Palette) s.Color     { return cur.Line }
func colorLineSoft(cur theme.Palette) s.Color { return cur.LineSoft }

func settingsCardStyle(r ui.Reader[theme.Palette]) s.Attr {
	return theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
	})
}

func settingsDivider(r ui.Reader[theme.Palette]) {
	ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(theme.ColorOf(r, colorLineSoft)))
}

func calloutBoxStyle(r ui.Reader[theme.Palette], tone uischema.Tone, cardRadius bool) s.Attr {
	return theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		_, bg, border := calloutColors(cur, tone)
		rad := cur.RBtn
		if cardRadius {
			rad = cur.RCard
		}
		return s.Of(s.Radius(rad), s.Background(bg), s.BorderColor(border))
	})
}

func calloutAccentOf(r ui.Reader[theme.Palette], tone uischema.Tone) func() s.Color {
	return theme.ColorOf(r, func(cur theme.Palette) s.Color {
		accent, _, _ := calloutColors(cur, tone)
		return accent
	})
}
