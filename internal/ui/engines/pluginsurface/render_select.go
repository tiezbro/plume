// render_select.go 实现声明式 NodeSelect 节点的芯片组（chips）与边框连通分段条（segmented）零重建原生渲染。
package pluginsurface

import (
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/wJiaaa/plume/pkg/uischema"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/theme"
)

func (st *State) renderSelectNodeReactive(key string, ms *mountedSurface, initNode uischema.Node, nodeFn func() uischema.Node, mode nodeRenderMode) {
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
		st.renderSegmentedSelectNode(key, ms, initNode, nodeFn, valSig, errFn, disabledFn, commitField, mode)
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

	renderChips := func(inline bool) {
		attrs := []s.Attr{s.Wrap(true), s.Align(s.Center)}
		if inline {
			attrs = append(attrs, s.Gap(theme.Space4))
		} else {
			attrs = append(attrs, s.Width(s.Fill), s.Gap(theme.Space6))
		}
		ui.Row().Key(key + "-opts-" + initNode.ID).Style(attrs...).Children(func() {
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
	}

	if mode.inRow && ui.Untrack(func() bool { return nodeFn().Label == "" }) {
		if errFn == nil {
			renderChips(true)
			return
		}
		ui.Column().Key(key+"-fld-"+initNode.ID).Style(s.Gap(theme.Space4), s.Shrink(1), s.MinWidth(0)).Children(func() {
			renderChips(true)
			ui.Show(func() bool { return errFn() != "" }, func() {
				ui.Text(errFn).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.4), s.TextColor(s.Palette.Danger))
			})
		})
		return
	}

	renderReactiveField(
		key+"-fld-"+initNode.ID,
		func() string { return nodeFn().Label },
		func() bool { return nodeFn().Required },
		func() string { return nodeFn().Tooltip },
		errFn,
		func() { renderChips(false) },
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
	mode nodeRenderMode,
) {
	pal := theme.Reader()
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

	renderBar := func() {
		parts := ui.SegmentedBase(segSig)
		groupAttrs := []s.Attr{
			s.Align(s.Center),
			s.BorderWidth(1),
			s.Overflow(s.Clip),
			theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RBtn), s.BorderColor(cur.Line))
			}),
		}
		if mode.popover {
			groupAttrs = append(groupAttrs, s.Width(s.Fill))
		} else {
			groupAttrs = append(groupAttrs, s.NoShrink(true))
		}
		group := parts.Group.Key(key + "-seg-" + initNode.ID).Style(groupAttrs...)
		group.OnChange(func() {
			idx := segSig.Peek()
			if ui.Untrack(disabledFn) || ms.draft == nil {
				if prev := findIdx(valSig.Peek()); segSig.Peek() != prev {
					segSig.Set(prev)
				}
				return
			}
			opts := ui.Untrack(nodeFn).Options
			if idx < 0 || idx >= len(opts) {
				return
			}
			valSig.Set(opts[idx].ID)
			commitField()
		})

		segH := theme.HeightDefault
		padX := float32(12)
		fontSize := theme.FontTitle
		if mode.popover {
			segH = theme.HeightMD
			padX = 6
			fontSize = theme.FontCaption
		}
		controlCursor := theme.ControlCursor()
		group.Children(func() {
			for i := range initOpts {
				idx := i
				labelFn := func() string {
					opts := nodeFn().Options
					if idx < len(opts) {
						return opts[idx].Label
					}
					return ""
				}
				segAttrs := []s.Attr{
					s.Height(segH),
					s.Padding(0, padX),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Cursor(controlCursor),
				}
				if mode.popover {
					segAttrs = append(segAttrs, s.Grow(1), s.Basis(0), s.MinWidth(0))
				}
				segAttrs = append(segAttrs, theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					disabled := disabledFn()
					selected := segSig.Get() == idx
					attrs := []s.Attr{theme.HoverAttr(cur.Animating)}
					if idx > 0 {
						attrs = append(attrs, s.BorderWidth(0, 0, 0, 1), s.BorderColor(cur.Line))
					}
					switch {
					case disabled:
						attrs = append(attrs, s.Background(s.Transparent), s.Opacity(0.45))
					case selected:
						attrs = append(attrs, s.Background(cur.AccentDim))
					default:
						attrs = append(attrs,
							s.Background(s.Transparent),
							s.Hover(s.Background(cur.CardHover)),
							s.Pressed(s.Background(cur.Elevated)),
						)
					}
					return s.Of(attrs...)
				}))
				seg := parts.Segment().Key(fmt.Sprintf("%s-seg-%s-%d", key, initNode.ID, idx)).Group().Style(segAttrs...)
				primitive.ApplyFocusRing(seg, primitive.FocusRingSpec{})
				seg.Label(labelFn).Disabled(disabledFn)
				seg.Children(func() {
					ui.Text(labelFn).Style(
						s.FontSize(fontSize),
						s.SingleLine(true),
						theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
							disabled := disabledFn()
							selected := segSig.Get() == idx
							if !disabled && selected {
								return s.Of(s.FontWeight(theme.WeightSemibold), s.TextColor(cur.Accent))
							}
							if disabled {
								return s.Of(s.FontWeight(theme.WeightRegular), s.TextColor(cur.InkMuted))
							}
							if mode.popover {
								return s.Of(
									s.FontWeight(theme.WeightRegular),
									s.TextColor(cur.InkMuted),
									s.GroupHover(s.TextColor(cur.Ink)),
									s.GroupPressed(s.TextColor(cur.Ink)),
								)
							}
							return s.Of(s.FontWeight(theme.WeightRegular), s.TextColor(cur.Ink))
						}),
					)
				})
			}
		})
	}

	if mode.inRow && ui.Untrack(func() bool { return nodeFn().Label == "" }) {
		if errFn == nil {
			renderBar()
			return
		}
		ui.Column().Key(key+"-fld-"+initNode.ID).Style(s.Gap(theme.Space4), s.NoShrink(true)).Children(func() {
			renderBar()
			ui.Show(func() bool { return errFn() != "" }, func() {
				ui.Text(errFn).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.4), s.TextColor(s.Palette.Danger))
			})
		})
		return
	}

	renderReactiveField(
		key+"-fld-"+initNode.ID,
		func() string { return nodeFn().Label },
		func() bool { return nodeFn().Required },
		func() string { return nodeFn().Tooltip },
		errFn,
		func() {
			if mode.popover {
				renderBar()
				return
			}
			// 非浮层独立展示时包一层满宽 Row，使分段条沿主轴按内容贴合宽度，不向右拉出大片空白。
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(renderBar)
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
		Tone:     primitive.ToneBare,
		Radius:   primitive.RadiusBtn,
		Height:   theme.HeightCompact,
		Padding:  s.Padding(0, 9),
		Align:    s.Center,
		Justify:  s.Center,
		Selected: selectedFn,
		Disabled: disabledFn,
		ExtraStyle: []s.Attr{
			s.BorderWidth(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				var attrs []s.Attr
				if selectedFn() {
					attrs = []s.Attr{
						s.Radius(cur.RBtn),
						s.Background(cur.AccentDim),
						s.BorderColor(cur.Accent),
						theme.HoverAttr(cur.Animating),
					}
				} else {
					attrs = []s.Attr{
						s.Radius(cur.RBtn),
						s.Background(s.Transparent),
						s.BorderColor(cur.Line),
						s.Hover(s.Background(cur.CardHover)),
						theme.HoverAttr(cur.Animating),
					}
				}
				if disabledFn() {
					attrs = append(attrs, s.Opacity(0.45))
				}
				return s.Of(attrs...)
			}),
		},
		OnClick: onClick,
		Children: func(_ primitive.InteractiveState) {
			ui.Text(labelFn).Style(
				s.FontSize(theme.FontCaption),
				s.SingleLine(true),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					if selectedFn() {
						return s.Of(s.FontWeight(theme.WeightSemibold), s.TextColor(cur.Accent))
					}
					return s.Of(
						s.FontWeight(theme.WeightRegular),
						s.TextColor(cur.InkMuted),
						s.GroupHover(s.TextColor(cur.Ink)),
					)
				}),
			)
		},
	})
}
