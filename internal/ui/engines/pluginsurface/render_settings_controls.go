// render_settings_controls.go 实现 native_settings 专用的 Satin 零重建表单行控件、诊断键值对、模型目录行与脏态保存栏。
package pluginsurface

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/wJiaaa/plume/pkg/uischema"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/theme"
)

func (st *State) renderSettingsNodeRowReactive(
	key, stableKey string,
	ms *mountedSurface,
	initNode uischema.Node,
	nodeFn func() uischema.Node,
) {
	switch initNode.Kind {
	case uischema.NodeToggle:
		st.renderSettingsToggleRowReactive(key, ms, initNode, nodeFn)
	case uischema.NodeSelect:
		st.renderSettingsSelectRowReactive(key, stableKey, ms, initNode, nodeFn)
	case uischema.NodeInput:
		renderSettingsInputRowReactive(key, ms, initNode, nodeFn)
	case uischema.NodeShortcut:
		st.renderSettingsShortcutRowReactive(key, stableKey, ms, initNode, nodeFn)
	case uischema.NodeRow:
		if initNode.Align == "between" {
			st.renderSettingsActionRowReactive(key, ms, nodeFn)
			return
		}
		ui.Column().Key(key+"-wrap").Style(s.Width(s.Fill), s.Padding(theme.Space10, theme.Space16), s.Gap(theme.Space6)).Children(func() {
			st.renderKeyedNode(key, ms, initNode, nodeFn, nodeRenderMode{})
		})
	case uischema.NodeKV:
		if _, _, ok := splitModelKV(initNode); ok {
			renderSettingsModelRowReactive(key, nodeFn)
		} else {
			renderSettingsKVRowReactive(key, nodeFn)
		}
	case uischema.NodeCallout:
		ui.Box().Style(s.Width(s.Fill), s.Padding(theme.Space10, theme.Space16)).Children(func() {
			st.renderSettingsCalloutReactive(key, ms, nodeFn, false)
		})
	default:
		ui.Column().Key(key+"-wrap").Style(s.Width(s.Fill), s.Padding(theme.Space10, theme.Space16), s.Gap(theme.Space6)).Children(func() {
			st.renderKeyedNode(key, ms, initNode, nodeFn, nodeRenderMode{})
		})
	}
}

func (st *State) renderSettingsToggleRowReactive(
	key string,
	ms *mountedSurface,
	initNode uischema.Node,
	nodeFn func() uischema.Node,
) {
	r := theme.Reader()
	fieldKey := draftFieldKey{id: initNode.ID, kind: uischema.NodeToggle}
	valSig := ms.draft.boolSignal(initNode)
	disabledFn := func() bool { return ms.surf().Document.Disabled || nodeFn().Disabled }
	labelFn := func() string { return nodeFn().Label }
	commitField := st.fieldChangeCommitter(ms, fieldKey, nodeFn)

	commit := func(on bool) {
		if ui.Untrack(disabledFn) || ms.draft == nil {
			return
		}
		valSig.Set(on)
		commitField()
	}

	ui.Row().Key(key+"-tgl-row-"+initNode.ID).Style(
		s.Width(s.Fill), s.Padding(13, theme.Space16), s.Align(s.Center), s.Gap(theme.Space12),
		s.Dynamic(func() s.Attr {
			if disabledFn() {
				return s.Opacity(0.50)
			}
			return s.Of()
		}),
	).Children(func() {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:        key + "-tgl-lbl-" + initNode.ID,
			Label:      labelFn,
			Tone:       primitive.ToneBare,
			Radius:     primitive.RadiusSM,
			Disabled:   disabledFn,
			ExtraStyle: []s.Attr{s.Grow(1), s.MinWidth(0)},
			OnClick:    func() { commit(!valSig.Peek()) },
			Children: func(primitive.InteractiveState) {
				ui.Column().Style(s.Width(s.Fill), s.Gap(theme.Space2)).Children(func() {
					ui.Text(labelFn).Style(
						s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(theme.ColorOf(r, colorInk)),
					)
					ui.Show(func() bool { return strings.TrimSpace(nodeFn().Tooltip) != "" }, func() {
						ui.Text(func() string { return strings.TrimSpace(nodeFn().Tooltip) }).Style(
							s.FontSize(theme.FontCaption), s.LineHeight(1.4), s.TextColor(theme.ColorOf(r, colorInkMuted)),
						)
					})
				})
			},
		})
		sw := form.Switch(key+"-tgl-sw-"+initNode.ID, labelFn, valSig, commit)
		sw.Disabled(disabledFn)
	})
}

func settingsSelectLayoutKey(n uischema.Node) string {
	if !shouldUseSegmentedSelect(n) {
		return "chips"
	}
	var b strings.Builder
	b.WriteString("seg:")
	for i, opt := range n.Options {
		if i > 0 {
			b.WriteByte('\x00')
		}
		b.WriteString(opt.ID)
		b.WriteByte('=')
		b.WriteString(opt.Label)
	}
	return b.String()
}

func (st *State) renderSettingsSelectRowReactive(
	key, stableKey string,
	ms *mountedSurface,
	initNode uischema.Node,
	nodeFn func() uischema.Node,
) {
	fieldKey := draftFieldKey{id: initNode.ID, kind: uischema.NodeSelect}
	valSig := ms.draft.selectSignal(initNode)
	errSig := ms.draft.errorSignal(fieldKey)
	disabledFn := func() bool { return ms.surf().Document.Disabled || nodeFn().Disabled }
	layoutKey := ui.NewMemo(func() string { return settingsSelectLayoutKey(nodeFn()) })

	ui.DynamicOn(layoutKey.Get, func(modeKey string) {
		if strings.HasPrefix(modeKey, "seg:") {
			st.renderSettingsSegmentedSelectReactive(key, stableKey, ms, initNode, nodeFn, valSig, errSig, disabledFn)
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
		commitField := st.fieldChangeCommitter(ms, fieldKey, nodeFn)

		ui.Column().Key(key+"-sel-col-"+initNode.ID).Style(
			s.Width(s.Fill), s.Padding(13, theme.Space16), s.Gap(theme.Space8),
			s.Dynamic(func() s.Attr {
				if disabledFn() {
					return s.Opacity(0.50)
				}
				return s.Of()
			}),
		).Children(func() {
			renderSettingsFieldHeaderReactive(
				func() string { return nodeFn().Label },
				func() string { return nodeFn().Tooltip },
				func() bool { return nodeFn().Required },
			)
			ui.Row().Key(key+"-sel-chips-"+initNode.ID).Style(s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space6)).Children(func() {
				ui.For(optIDs, func(id string) string { return id }, func(optID string) {
					renderReactiveOptionChip(
						key+"-opt-"+initNode.ID+"-"+optID,
						func() string { return findOptionLabel(nodeFn().Options, optID) },
						func() bool { return valSig.Get() == optID },
						disabledFn,
						func() {
							if ui.Untrack(disabledFn) || ms.draft == nil {
								return
							}
							valSig.Set(optID)
							commitField()
						},
					)
				})
			})
			renderInlineFieldError(errSig)
		})
	})
}

func (st *State) renderSettingsSegmentedSelectReactive(
	key, stableKey string,
	ms *mountedSurface,
	initNode uischema.Node,
	nodeFn func() uischema.Node,
	valSig, errSig *ui.Signal[string],
	disabledFn func() bool,
) {
	opts := ui.Untrack(nodeFn).Options
	labels := make([]string, len(opts))
	findIdx := func(id string) int {
		for i, opt := range opts {
			if opt.ID == id {
				return i
			}
		}
		return -1
	}
	for i, opt := range opts {
		labels[i] = opt.Label
	}
	segSig := ui.NewSignal(findIdx(valSig.Peek()))
	ui.Watch(valSig.Get, func(next, _ string) {
		if want := findIdx(next); segSig.Peek() != want {
			segSig.Set(want)
		}
	})

	r := theme.Reader()
	fieldKey := draftFieldKey{id: initNode.ID, kind: uischema.NodeSelect}
	commitField := st.fieldChangeCommitter(ms, fieldKey, nodeFn)

	ui.Column().Key(key+"-sel-row-"+initNode.ID).Style(
		s.Width(s.Fill), s.Padding(13, theme.Space16), s.Gap(theme.Space8),
		s.Dynamic(func() s.Attr {
			if disabledFn() {
				return s.Opacity(0.50)
			}
			return s.Of()
		}),
	).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(theme.Space2)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6), s.Wrap(true)).Children(func() {
				ui.Text(func() string { return nodeFn().Label }).Style(
					s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(theme.ColorOf(r, colorInk)),
				)
				ui.Show(func() bool { return nodeFn().Required }, func() {
					ui.Text("*").Style(s.FontSize(theme.FontControl), s.TextColor(theme.ColorOf(r, colorDanger)))
				})
				ui.Show(func() bool { return findIdx(valSig.Get()) >= 0 }, func() {
					display.Badge(display.BadgeSpec{
						Key: stableKey + "-seg-cur-" + initNode.ID,
						Text: func() string {
							if i := findIdx(valSig.Get()); i >= 0 {
								return opts[i].Label
							}
							return ""
						},
						Tone:     display.BadgeNeutral,
						FontSize: theme.FontMicro,
					})
				})
			})
			ui.Show(func() bool { return strings.TrimSpace(nodeFn().Tooltip) != "" }, func() {
				ui.Text(func() string { return strings.TrimSpace(nodeFn().Tooltip) }).Style(
					s.FontSize(theme.FontCaption), s.LineHeight(1.4), s.TextColor(theme.ColorOf(r, colorInkMuted)),
				)
			})
			renderInlineFieldError(errSig)
		})

		seg := form.Segmented(stableKey+"-seg-"+initNode.ID, segSig, labels, false, func(next int) {
			if ui.Untrack(disabledFn) || ms.draft == nil || next < 0 || next >= len(opts) {
				if prev := findIdx(valSig.Peek()); segSig.Peek() != prev {
					segSig.Set(prev)
				}
				return
			}
			valSig.Set(opts[next].ID)
			commitField()
		})
		seg.Style(s.Width(s.Fill), s.Justify(s.SpaceBetween))
	})
}

func renderSettingsInputRowReactive(
	key string,
	ms *mountedSurface,
	initNode uischema.Node,
	nodeFn func() uischema.Node,
) {
	fieldKey := draftFieldKey{id: initNode.ID, kind: uischema.NodeInput}
	field := ms.draft.fieldFor(initNode)
	valSig := field.textSig
	errSig := field.errSig
	disabledFn := func() bool { return ms.surf().Document.Disabled || nodeFn().Disabled }
	labelFn := func() string { return nodeFn().Label }
	placeholderFn := func() string { return nodeFn().Placeholder }
	var hasErr func() bool
	if errSig != nil {
		hasErr = func() bool { return errSig.Get() != "" }
	}
	onEdit := func() {
		if !ui.Untrack(disabledFn) && ms.draft != nil {
			ms.draft.markFieldEdited(fieldKey)
		}
	}
	inPrefix := key + "-in-" + initNode.ID

	ui.Column().Key(key+"-in-col-"+initNode.ID).Style(
		s.Width(s.Fill), s.Padding(13, theme.Space16), s.Gap(theme.Space6),
	).Children(func() {
		renderSettingsFieldHeaderReactive(labelFn, func() string { return nodeFn().Tooltip }, func() bool { return nodeFn().Required })
		if initNode.Multiline && !initNode.Secret {
			renderMultilineInput(inPrefix, labelFn, placeholderFn, disabledFn, valSig, hasErr, field, onEdit)
		} else {
			renderSingleLineInput(inPrefix, labelFn, placeholderFn, disabledFn, valSig, hasErr, initNode.Secret, field, onEdit)
		}
		renderInlineFieldError(errSig)
	})
}

func renderInlineFieldError(errSig *ui.Signal[string]) {
	if errSig == nil {
		return
	}
	r := theme.Reader()
	ui.Show(func() bool { return errSig.Get() != "" }, func() {
		ui.Text(errSig).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, colorDanger)))
	})
}

func renderSettingsFieldHeaderReactive(labelFn, tooltipFn func() string, requiredFn func() bool) {
	r := theme.Reader()
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(theme.Space8), s.Wrap(true)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space2)).Children(func() {
			ui.Text(labelFn).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(theme.ColorOf(r, colorInk)))
			ui.Show(requiredFn, func() {
				ui.Text("*").Style(s.FontSize(theme.FontControl), s.TextColor(theme.ColorOf(r, colorDanger)))
			})
		})
		ui.Show(func() bool { return strings.TrimSpace(tooltipFn()) != "" }, func() {
			ui.Text(func() string { return strings.TrimSpace(tooltipFn()) }).Style(
				s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, colorInkFaint)),
			)
		})
	})
}

func renderSettingsModelRowReactive(key string, nodeFn func() uischema.Node) {
	r := theme.Reader()
	tagsMemo := ui.NewMemoFunc(func() []string {
		_, tags, _ := splitModelKV(nodeFn())
		return tags
	}, slices.Equal)

	row := ui.Row().Key(key).Style(
		s.Width(s.Fill), s.Padding(theme.Space10, theme.Space16), s.Align(s.Center),
		s.Justify(s.SpaceBetween), s.Gap(theme.Space12), s.Wrap(true),
	)
	row.Tooltip(func() string { return strings.TrimSpace(nodeFn().Tooltip) })
	row.Children(func() {
		ui.Column().Style(s.Grow(1), s.Basis(180), s.MinWidth(0), s.Gap(theme.Space2)).Children(func() {
			ui.Text(func() string { return nodeFn().Key }).Style(
				s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(theme.ColorOf(r, colorInk)),
				s.SingleLine(true), s.Ellipsis("…"),
			)
			ui.Text(func() string {
				id, _, _ := splitModelKV(nodeFn())
				return id
			}).Style(
				s.Font("monospace"), s.FontSize(theme.FontLabel), s.TextColor(theme.ColorOf(r, colorInkFaint)),
				s.SingleLine(true), s.Ellipsis("…"),
			)
		})
		ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.Wrap(true), s.NoShrink(true)).Children(func() {
			ui.For(tagsMemo, func(t string) string { return t }, func(tag string) {
				display.Badge(display.BadgeSpec{
					Key:      key + "-t-" + tag,
					Text:     func() string { return tag },
					Tone:     display.BadgeNeutral,
					Outlined: true,
					FontSize: theme.FontMicro,
				})
			})
		})
	})
}

func renderSettingsKVRowReactive(key string, nodeFn func() uischema.Node) {
	r := theme.Reader()
	row := ui.Row().Key(key).Style(s.Width(s.Fill), s.Padding(theme.Space10, theme.Space16), s.Align(s.Center), s.Gap(theme.Space12))
	row.Tooltip(func() string {
		n := nodeFn()
		if tip := strings.TrimSpace(n.Tooltip); tip != "" {
			return tip
		}
		val, _ := n.StringValue()
		return val
	})
	row.Children(func() {
		ui.Text(func() string { return nodeFn().Key }).Style(
			s.Width(132), s.NoShrink(true), s.FontSize(theme.FontCaption),
			s.TextColor(theme.ColorOf(r, colorInkFaint)), s.SingleLine(true), s.Ellipsis("…"),
		)
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Justify(s.End), s.Align(s.Center)).Children(func() {
			ui.Text(func() string {
				val, _ := nodeFn().StringValue()
				return val
			}).Style(
				s.FontSize(theme.FontCaption), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					n := nodeFn()
					col := nodeTextColor(cur, n.Tone, false)
					if n.Mono {
						return s.Of(s.TextColor(col), s.Font("monospace"))
					}
					return s.TextColor(col)
				}),
			)
		})
	})
}

func (st *State) renderSettingsToolbarButtonReactive(
	key string,
	ms *mountedSurface,
	initNode uischema.Node,
	nodeFn func() uischema.Node,
) {
	styleMemo := ui.NewMemo(func() uischema.ActionStyle { return nodeFn().EffectiveStyle() })
	ui.DynamicOn(styleMemo.Get, func(actStyle uischema.ActionStyle) {
		tone := action.ToneOutline
		switch actStyle {
		case uischema.StyleGhost:
			tone = action.ToneGhost
		case uischema.StyleDanger:
			tone = action.ToneDangerOutline
		case uischema.StylePrimary:
			tone = action.ToneAccent
		}
		guard := newActionPressGuard()
		actionIDFn := func() string { return initNode.ID }
		btn := action.Button(action.ButtonSpec{
			Key:   key + "-tbtn-" + initNode.ID,
			Label: func() string { return nodeFn().Label },
			Tooltip: func() string {
				n := nodeFn()
				if n.Tooltip != "" {
					return n.Tooltip
				}
				return n.Href
			},
			Tone:     tone,
			Size:     action.SizeSM,
			Disabled: func() bool { return ms.surf().Document.Disabled || nodeFn().Disabled },
			OnClick:  func() { guard.submitClick(ms, actionIDFn) },
		})
		guard.attachPress(btn, ms, actionIDFn)
	})
}

func (st *State) buildSettingsSaveBarReactive(key string, ms *mountedSurface, btnFn func() (uischema.Node, bool)) {
	r := theme.Reader()
	renderSubmitBtn := func(suffix string) {
		guard := newActionPressGuard()
		actionIDFn := func() string {
			return ui.Untrack(func() string {
				btn, _ := btnFn()
				return btn.ID
			})
		}
		btn := action.Button(action.ButtonSpec{
			Key: key + "-submit-" + suffix,
			Label: func() string {
				b, _ := btnFn()
				return b.Label
			},
			Tooltip: func() string {
				b, _ := btnFn()
				if b.Tooltip != "" {
					return b.Tooltip
				}
				return b.Href
			},
			Tone: action.ToneAccent,
			Size: action.SizeMD,
			Disabled: func() bool {
				b, ok := btnFn()
				return !ok || ms.surf().Document.Disabled || b.Disabled
			},
			OnClick: func() { guard.submitClick(ms, actionIDFn) },
		})
		guard.attachPress(btn, ms, actionIDFn)
	}

	ui.Show(func() bool {
		return draftIsDirty(ms.surf().Document.Nodes, ms.draft)
	}, func() {
		ui.Row().Key(key+"-save-dirty").Style(
			s.Width(s.Fill), s.Padding(theme.Space10, theme.Space16), s.BorderWidth(1),
			s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(theme.Space12), s.Wrap(true),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RCard), s.Background(cur.Float), s.BorderColor(cur.Accent.Alpha(0.35)))
			}),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
				ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(theme.ColorOf(r, colorAccent)), s.NoShrink(true))
				ui.Text("有未保存的更改").Style(s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.TextColor(theme.ColorOf(r, colorInk)))
			})
			ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space8), s.NoShrink(true)).Children(func() {
				action.Button(action.ButtonSpec{
					Key:      key + "-revert",
					Label:    func() string { return "还原" },
					Tone:     action.ToneGhost,
					Size:     action.SizeMD,
					Disabled: func() bool { return ms.surf().Document.Disabled },
					OnClick:  func() { resetDraftToDoc(ms.surfPeek().Document.Nodes, ms.draft) },
				})
				renderSubmitBtn("dirty")
			})
		})
	}, func() {
		ui.Row().Key(key+"-save-clean").Style(
			s.Width(s.Fill), s.Padding(theme.Space4, theme.Space2), s.Align(s.Center), s.Justify(s.End), s.Gap(theme.Space8),
		).Children(func() {
			renderSubmitBtn("clean")
		})
	})
}

func (st *State) buildGeneralSettingsSurfaceReactive(ms *mountedSurface) {
	initSurf := ms.surfPeek()
	keyPrefix := surfaceKeyPrefix(initSurf)
	root := ui.Column().Key(keyPrefix).Style(
		s.Width(s.Fill),
		s.Gap(theme.Space2),
		s.Dynamic(func() s.Attr {
			if ms.surf().Document.Disabled {
				return s.Opacity(0.55)
			}
			return s.Of()
		}),
	).Tooltip(func() string { return strings.TrimSpace(ms.surf().Document.Tooltip) })
	root.Children(func() {
		forKeyedNodes(func() []uischema.Node {
			return ms.surf().Document.Nodes
		}, func(nk string, initNode uischema.Node, nodeFn func() uischema.Node, _ func() bool) {
			rowKey := keyPrefix + "-g-" + nk
			if initNode.Kind == uischema.NodeToggle {
				st.renderGeneralSettingsToggleRowReactive(rowKey, ms, initNode, nodeFn)
				return
			}
			st.renderSettingsNodeRowReactive(rowKey, keyPrefix, ms, initNode, nodeFn)
		})
		st.buildValidationSummary(ms)
	})
	bindDisplayedSurface(root, ms)
}

func (st *State) renderGeneralSettingsToggleRowReactive(
	key string,
	ms *mountedSurface,
	initNode uischema.Node,
	nodeFn func() uischema.Node,
) {
	r := theme.Reader()
	fieldKey := draftFieldKey{id: initNode.ID, kind: uischema.NodeToggle}
	valSig := ms.draft.boolSignal(initNode)
	disabledFn := func() bool { return ms.surf().Document.Disabled || nodeFn().Disabled }
	labelFn := func() string { return nodeFn().Label }
	commitField := st.fieldChangeCommitter(ms, fieldKey, nodeFn)
	commit := func(on bool) {
		if ui.Untrack(disabledFn) || ms.draft == nil {
			return
		}
		valSig.Set(on)
		commitField()
	}
	iconNameFn := func() string {
		if ic := strings.TrimSpace(nodeFn().Icon); ic != "" {
			return ic
		}
		return strings.TrimSpace(ms.surf().Document.Icon)
	}
	ui.Row().Key(key+"-tgl-row-"+initNode.ID).Style(
		s.Width(s.Fill), s.Wrap(true), s.Padding(12, theme.Space16),
		s.GapX(theme.Space16), s.GapY(theme.Space8), s.Align(s.Center),
		s.Dynamic(func() s.Attr {
			if disabledFn() {
				return s.Opacity(0.50)
			}
			return s.Of()
		}),
	).Children(func() {
		ui.Row().Style(
			s.Grow(1), s.Basis(180), s.MinWidth(0), s.MaxWidth(s.Percent(100)),
			s.Align(s.Start), s.Gap(theme.Space12),
		).Children(func() {
			ui.DynamicOn(iconNameFn, func(iconName string) {
				if iconName == "" {
					return
				}
				ui.Box().Style(
					s.Width(18), s.Height(18), s.Margin(2, 0, 0, 0),
					s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				).Children(func() {
					ui.Icon(resolveSurfaceIcon(iconName)).Style(
						s.Width(16), s.Height(16),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.IconMuted })),
					)
				})
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
				ui.Text(labelFn).Style(
					s.FontSize(theme.FontBody), s.FontWeight(theme.WeightMedium),
					s.LineHeight(1.35), s.TextColor(s.Palette.Text),
				)
				ui.Show(func() bool { return strings.TrimSpace(nodeFn().Tooltip) != "" }, func() {
					ui.Text(func() string { return strings.TrimSpace(nodeFn().Tooltip) }).Style(
						s.FontSize(theme.FontCaption), s.LineHeight(1.48), s.TextColor(theme.ColorOf(r, colorInkMuted)),
					).Selectable()
				})
			})
		})
		ui.Box().Style(s.NoShrink(true), s.MaxWidth(s.Percent(100))).Children(func() {
			sw := form.Switch(key+"-tgl-sw-"+initNode.ID, labelFn, valSig, commit)
			sw.Disabled(disabledFn)
		})
	})
}
