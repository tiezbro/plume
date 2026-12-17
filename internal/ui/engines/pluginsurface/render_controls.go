// render_controls.go 实现 4 类交互表单控件节点（button/toggle/input/select）的零重建 Retained 原生渲染、IME 预编辑绑定与按压守卫。
package pluginsurface

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/wJiaaa/plume/pkg/uischema"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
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

func (st *State) renderToggleNodeReactive(key string, ms *mountedSurface, initNode uischema.Node, nodeFn func() uischema.Node, compact bool) {
	r := theme.Reader()
	fieldKey := draftFieldKey{id: initNode.ID, kind: uischema.NodeToggle}
	valSig := ms.draft.boolSignal(initNode)
	disabledFn := func() bool { return ms.surf().Document.Disabled || nodeFn().Disabled }
	height := theme.HeightDefault
	if compact {
		height = theme.HeightSM
	}
	commitField := st.fieldChangeCommitter(ms, fieldKey, nodeFn)

	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:       key + "-tgl-" + initNode.ID,
		Label:     func() string { return nodeFn().Label },
		Tooltip:   func() string { return nodeFn().Tooltip },
		Tone:      primitive.ToneGhost,
		Radius:    primitive.RadiusBtn,
		Height:    height,
		FillWidth: !compact,
		Padding:   s.Padding(0, theme.Space8),
		Disabled:  disabledFn,
		ExtraStyle: []s.Attr{
			s.Dynamic(func() s.Attr {
				if disabledFn() {
					return s.Opacity(0.45)
				}
				return s.Of()
			}),
		},
		OnClick: func() {
			if disabledFn() || ms.draft == nil {
				return
			}
			valSig.Set(!valSig.Peek())
			commitField()
		},
		Children: func(primitive.InteractiveState) {
			innerAttrs := []s.Attr{s.Align(s.Center), s.Gap(theme.Space8)}
			if !compact {
				innerAttrs = append(innerAttrs, s.Width(s.Fill))
			}
			ui.Row().Style(innerAttrs...).Children(func() {
				lblAttrs := []s.Attr{
					s.FontSize(theme.FontControl),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
						if disabledFn() {
							return cur.InkFaint
						}
						return cur.Ink
					})),
				}
				if !compact {
					lblAttrs = append(lblAttrs, s.Grow(1), s.MinWidth(0))
				}
				ui.Text(func() string { return nodeFn().Label }).Style(lblAttrs...)
				ui.Show(valSig, func() {
					display.Badge(display.BadgeSpec{Text: func() string { return "开" }, Tone: display.BadgeInfo})
				}, func() {
					display.Badge(display.BadgeSpec{Text: func() string { return "关" }, Tone: display.BadgeNeutral})
				})
			})
		},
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

func (st *State) renderSelectNodeReactive(key string, ms *mountedSurface, initNode uischema.Node, nodeFn func() uischema.Node) {
	fieldKey := draftFieldKey{id: initNode.ID, kind: uischema.NodeSelect}
	valSig := ms.draft.selectSignal(initNode)
	errSig := ms.draft.errorSignal(fieldKey)
	disabledFn := func() bool { return ms.surf().Document.Disabled || nodeFn().Disabled }
	var errFn func() string
	if errSig != nil {
		errFn = errSig.Get
	}

	commitField := st.fieldChangeCommitter(ms, fieldKey, nodeFn)
	if initNode.Presentation == "segmented" {
		st.renderSegmentedSelectNode(key, ms, initNode, nodeFn, valSig, errFn, disabledFn, commitField)
		return
	}

	optIDs := ui.NewMemoFunc(func() []string {
		opts := nodeFn().Options
		if len(opts) == 0 {
			return nil
		}
		out := make([]string, len(opts))
		for i, opt := range opts {
			out[i] = opt.ID
		}
		return out
	}, slices.Equal)

	renderReactiveField(
		key+"-fld-"+initNode.ID,
		func() string { return nodeFn().Label },
		func() bool { return nodeFn().Required },
		func() string { return nodeFn().Tooltip },
		errFn,
		func() {
			ui.Row().Key(key+"-opts-"+initNode.ID).Style(s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space6)).Children(func() {
				ui.For(optIDs, func(id string) string { return id }, func(optID string) {
					labelFn := func() string { return findOptionLabel(nodeFn().Options, optID) }
					renderReactiveOptionChip(
						key+"-opt-"+initNode.ID+"-"+optID,
						labelFn,
						func() bool { return valSig.Get() == optID },
						disabledFn,
						func() {
							if disabledFn() || ms.draft == nil {
								return
							}
							valSig.Set(optID)
							commitField()
						},
					)
				})
			})
		},
	)
}

func (st *State) renderSegmentedSelectNode(
	key string,
	ms *mountedSurface,
	initNode uischema.Node,
	nodeFn func() uischema.Node,
	valSig *ui.Signal[string],
	errFn func() string,
	disabledFn func() bool,
	commitField func(),
) {
	initOpts := ui.Untrack(nodeFn).Options
	findIdx := func(id string) int {
		opts := ui.Untrack(nodeFn).Options
		for i, opt := range opts {
			if opt.ID == id {
				return i
			}
		}
		return -1
	}
	segSig := ui.NewSignal(findIdx(valSig.Peek()))
	firstWatch := true
	ui.Watch(valSig.Get, func(next, _ string) {
		if firstWatch {
			firstWatch = false
			return
		}
		if want := findIdx(next); segSig.Peek() != want {
			segSig.Set(want)
		}
	})
	segOpts := make([]form.SegmentedOption, len(initOpts))
	for i := range initOpts {
		idx := i
		segOpts[i] = form.SegmentedOption{
			Label: func() string {
				opts := nodeFn().Options
				if idx < len(opts) {
					return opts[idx].Label
				}
				return ""
			},
		}
	}
	renderReactiveField(
		key+"-fld-"+initNode.ID,
		func() string { return nodeFn().Label },
		func() bool { return nodeFn().Required },
		func() string { return nodeFn().Tooltip },
		errFn,
		func() {
			form.SegmentedOptions(key+"-seg-"+initNode.ID, segSig, segOpts, false, func(idx int) {
				if ui.Untrack(disabledFn) || ms.draft == nil {
					return
				}
				opts := ui.Untrack(nodeFn).Options
				if idx < 0 || idx >= len(opts) {
					return
				}
				valSig.Set(opts[idx].ID)
				commitField()
			})
		},
	)
}

func findOptionLabel(opts []uischema.Option, id string) string {
	for _, opt := range opts {
		if opt.ID == id {
			return opt.Label
		}
	}
	return id
}

func renderReactiveOptionChip(
	key string,
	labelFn func() string,
	selectedFn func() bool,
	disabledFn func() bool,
	onClick func(),
) {
	r := theme.Reader()
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:      key,
		Label:    labelFn,
		Tone:     primitive.ToneActiveAccent,
		Radius:   primitive.RadiusSM,
		Height:   theme.HeightCompact,
		Padding:  s.Padding(0, 9),
		Justify:  s.Center,
		Selected: selectedFn,
		Disabled: disabledFn,
		ExtraStyle: []s.Attr{
			s.BorderWidth(1),
			s.Dynamic(func() s.Attr {
				cur := r.Get()
				var attrs []s.Attr
				if selectedFn() {
					attrs = []s.Attr{s.BorderColor(cur.Accent), s.FontWeight(theme.WeightMedium)}
				} else {
					attrs = []s.Attr{s.Background(cur.Input), s.BorderColor(cur.LineSoft), s.TextColor(cur.InkMuted), s.FontWeight(theme.WeightRegular)}
				}
				if disabledFn() {
					attrs = append(attrs, s.Opacity(0.45))
				}
				return s.Of(attrs...)
			}),
		},
		OnClick: onClick,
		Children: func(_ primitive.InteractiveState) {
			ui.Text(labelFn).Style(s.FontSize(theme.FontCaption), s.SingleLine(true))
		},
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
