// render_card_gallery.go 渲染 card_grid 的 84px 预览卡画廊项（缩略图、元信息行与防穿透角标按钮）以及 image/file_drop 原生原子节点。
package pluginsurface

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/wJiaaa/plume/pkg/uischema"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (st *State) renderCardGridCardItem(
	nKey string,
	ms *mountedSurface,
	nodeFn func() uischema.Node,
	itemID string,
) {
	pal := theme.Reader()
	itemMemo := ui.NewMemoFunc(func() uischema.CardGridItem {
		it, _ := findCardGridItem(nodeFn(), itemID)
		return it
	}, cardGridItemEqual)
	isSelected := ui.NewMemo(func() bool { return itemMemo.Get().Selected })
	disabledFn := func() bool { return ms.surf().Document.Disabled }

	card := ui.Box().Key(nKey+"-card-"+itemID).Group().Style(
		s.Grow(1), s.MinWidth(0), s.Overflow(s.Clip), s.BorderWidth(1),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			sel := isSelected.Get()
			borderCol := cur.Line
			if sel {
				borderCol = cur.Accent
			}
			attrs := []s.Attr{s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(borderCol), theme.HoverAttr(cur.Animating)}
			if !sel {
				attrs = append(attrs, s.Hover(s.BorderColor(cur.Accent)))
			}
			return s.Of(attrs...)
		}),
	)
	card.DrawOver(func(painter *ui.Painter, r ui.Rect) {
		if !isSelected.Peek() {
			return
		}
		cur := pal.Peek()
		inner := ui.Rect{X: r.X + 2, Y: r.Y + 2, W: max(float32(0), r.W-4), H: max(float32(0), r.H-4)}
		painter.Border(inner, cur.AccentDim, 2, max(float32(0), cur.RCard-2))
	})
	firstSel := true
	ui.Watch(isSelected.Get, func(_, _ bool) {
		if firstSel {
			firstSel = false
			return
		}
		card.Repaint()
	})
	theme.RepaintOn(card, pal)

	guard := newActionPressGuard()
	actionIDFn := func() string { return itemMemo.Peek().ActionID }

	card.Children(func() {
		clickEl := primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:       nKey + "-pick-" + itemID,
			Label:     func() string { return itemMemo.Get().Title },
			Tone:      primitive.ToneBare,
			FillWidth: true,
			Align:     s.Stretch,
			Disabled:  disabledFn,
			OnClick:   func() { guard.submitClick(ms, actionIDFn) },
			Children: func(primitive.InteractiveState) {
				ui.Column().Style(s.Width(s.Fill)).Children(func() {
					renderCardThumb(nKey+"-thumb-"+itemID, pal, nodeFn, itemMemo)
					renderCardMetaRow(nKey+"-meta-"+itemID, pal, itemMemo)
				})
			},
		})
		guard.attachPress(clickEl, ms, actionIDFn)

		ui.Show(isSelected, func() {
			ui.Box().Style(
				s.Position(s.Absolute), s.Top(6), s.Right(6), s.Width(18), s.Height(18), s.Radius(9),
				s.Background(theme.ColorOf(pal, colorAccent)), s.Align(s.Center), s.Justify(s.Center),
			).IgnoreInput(true).Children(func() {
				ui.Icon(icons.Check).Style(
					s.Width(12), s.Height(12),
					s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.OnAccent })),
				)
			})
		})

		st.renderCardCornerActions(nKey+"-corners-"+itemID, pal, ms, itemMemo, disabledFn)
	})
}

func renderCardThumb(key string, pal ui.Reader[theme.Palette], nodeFn func() uischema.Node, itemMemo *ui.Memo[uischema.CardGridItem]) {
	pvMemo := ui.NewMemoFunc(func() uischema.SwatchPreview {
		pv, _ := swatchValue(itemMemo.Get().Preview)
		return pv
	}, swatchEquals)
	thumbHFn := func() s.Length { return s.Px(cardGridEffectiveThumbH(nodeFn().CardGrid)) }

	el := ui.Box().Key(key).Style(s.Width(s.Fill), s.Height(thumbHFn)).Draw(func(painter *ui.Painter, r ui.Rect) {
		cur := pal.Peek()
		pv := pvMemo.Peek()
		mainBg := theme.ParseHexOr(pv.Bg, cur.Shell)
		sideBg := theme.ParseHexOr(pv.Sidebar, cur.Sidebar)
		accent := theme.ParseHexOr(pv.Accent, cur.Accent)
		inkMuted := theme.ParseHexOr(pv.InkMuted, cur.InkMuted)
		inkFaint := theme.ParseHexOr(pv.InkFaint, cur.InkFaint)
		hasBD := pv.BackdropFrom != "" && pv.BackdropTo != ""
		var bdFrom, bdTo s.Color
		if hasBD {
			bdFrom = theme.ParseHexOr(pv.BackdropFrom, sideBg)
			bdTo = theme.ParseHexOr(pv.BackdropTo, mainBg)
		}

		painter.Fill(r, mainBg, 0)
		sideW := r.W * 0.30
		sideRect := ui.Rect{X: r.X, Y: r.Y, W: sideW, H: r.H}
		if hasBD {
			painter.FillGradient(sideRect, ui.LinearGradient{From: bdFrom, To: bdTo, Angle: 160, Oklab: true}, 0)
		} else {
			painter.Fill(sideRect, sideBg, 0)
		}
		mx := r.X + sideW + 8
		mw := max(float32(12), r.W-sideW-16)
		painter.Fill(ui.Rect{X: mx, Y: r.Y + 10, W: mw * 0.70, H: 5}, inkMuted.Alpha(0.55), 2.5)
		painter.Fill(ui.Rect{X: mx, Y: r.Y + 20, W: mw * 0.45, H: 5}, inkFaint.Alpha(0.55), 2.5)
		painter.Fill(ui.Rect{X: mx, Y: r.Y + 34, W: min(float32(26), mw), H: 8}, accent, 4)
	})
	first := true
	ui.Watch(pvMemo.Get, func(_, _ uischema.SwatchPreview) {
		if first {
			first = false
			return
		}
		el.Repaint()
	})
	theme.RepaintOnTheme(el)
}

func renderCardMetaRow(key string, pal ui.Reader[theme.Palette], itemMemo *ui.Memo[uischema.CardGridItem]) {
	badgeIconMemo := ui.NewMemo(func() string { return itemMemo.Get().BadgeIcon })
	ui.Row().Key(key).Style(
		s.Width(s.Fill), s.MinHeight(cardGridCardNameH),
		s.Gap(5), s.Align(s.Center),
		s.Dynamic(func() s.Attr {
			nCorners := len(itemMemo.Get().CornerActions)
			if nCorners == 0 {
				return s.Padding(6, 10, 6, 10)
			}
			revealRight := float32(10 + nCorners*20 + (nCorners-1)*4 + 6)
			return s.Of(
				s.Padding(6, 10, 6, 10),
				s.GroupHover(s.Padding(6, revealRight, 6, 10)),
				s.GroupFocusWithin(s.Padding(6, revealRight, 6, 10)),
			)
		}),
	).Children(func() {
		ui.DynamicOn(badgeIconMemo.Get, func(iconName string) {
			if iconName == "" {
				return
			}
			ui.Box().Style(s.NoShrink(true)).Tooltip(func() string { return itemMemo.Get().BadgeTooltip }).Children(func() {
				ui.Icon(resolveSurfaceIcon(iconName)).Style(
					s.Width(12), s.Height(12),
					s.TextColor(theme.ColorOf(pal, colorInkFaint)),
				)
			})
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(func() string { return itemMemo.Get().Title }).Style(
				s.FontSize(theme.FontControl), s.TextColor(theme.ColorOf(pal, colorInk)),
				s.SingleLine(true),
			)
			ui.Show(func() bool { return itemMemo.Get().Subtitle != "" }, func() {
				ui.Text(func() string { return itemMemo.Get().Subtitle }).Style(
					s.FontSize(theme.FontMicro), s.TextColor(theme.ColorOf(pal, colorInkFaint)),
					s.SingleLine(true),
				)
			})
		})
	})
}

func (st *State) renderCardCornerActions(
	key string,
	pal ui.Reader[theme.Palette],
	ms *mountedSurface,
	itemMemo *ui.Memo[uischema.CardGridItem],
	disabledFn func() bool,
) {
	cornerIDs := ui.NewMemoFunc(func() []string {
		cas := itemMemo.Get().CornerActions
		if len(cas) == 0 {
			return nil
		}
		out := make([]string, len(cas))
		for i := range cas {
			out[i] = cas[i].ID
		}
		return out
	}, slices.Equal)

	// 角标动作按钮作为 ClickableBox 的兄弟元素悬浮在右下角，避免点击角标穿透触发整卡选中。
	ui.Show(func() bool { return len(cornerIDs.Get()) > 0 }, func() {
		ui.Row().Key(key).Style(
			s.Position(s.Absolute), s.Right(10), s.Bottom(8),
			s.Height(20), s.Gap(4), s.Align(s.Center),
			s.Opacity(0),
			s.GroupHover(s.Opacity(1)),
			s.GroupFocusWithin(s.Opacity(1)),
			theme.HoverOf(pal),
		).Children(func() {
			ui.For(cornerIDs, func(id string) string { return id }, func(caID string) {
				caFn := func() uischema.CardCornerAction {
					for _, ca := range itemMemo.Get().CornerActions {
						if ca.ID == caID {
							return ca
						}
					}
					return uischema.CardCornerAction{ID: caID}
				}
				initCA := ui.Untrack(caFn)
				tone := action.IconToneSubtle
				if initCA.Danger {
					tone = action.IconToneDangerHover
				}
				guard := newActionPressGuard()
				actIDFn := func() string { return caID }
				btn := action.IconButton(action.IconSpec{
					Key:        key + "-" + caID,
					Icon:       resolveSurfaceIcon(initCA.Icon),
					Label:      func() string { return cornerActionLabel(caFn()) },
					Tooltip:    func() string { return caFn().Tooltip },
					Size:       20,
					IconSize:   11,
					Radius:     10,
					Tone:       tone,
					Disabled:   disabledFn,
					ShrinkZero: true,
					OnClick:    func() { guard.submitClick(ms, actIDFn) },
				})
				guard.attachPress(btn, ms, actIDFn)
			})
		})
	})
}

func cornerActionLabel(ca uischema.CardCornerAction) string {
	if strings.TrimSpace(ca.Tooltip) != "" {
		return ca.Tooltip
	}
	return ca.ID
}

type imageRenderKey struct {
	owner        string
	imageRef     string
	fit          string
	fallbackIcon string
	imgRev       uint64
}

func (st *State) renderImageNodeReactive(nKey string, ms *mountedSurface, nodeFn func() uischema.Node) {
	pal := theme.Reader()
	keyMemo := ui.NewMemo(func() imageRenderKey {
		var rev uint64
		if st != nil && st.imageRev != nil {
			rev = st.imageRev.Get()
		}
		im := nodeFn().Image
		if im == nil {
			return imageRenderKey{imgRev: rev}
		}
		return imageRenderKey{
			owner:        ms.surf().Owner,
			imageRef:     im.ImageRef,
			fit:          im.Fit,
			fallbackIcon: im.FallbackIcon,
			imgRev:       rev,
		}
	})

	box := ui.Box().Key(nKey+"-img-box").Style(
		s.Overflow(s.Clip), s.BorderWidth(1),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.Dynamic(func() s.Attr {
			w, h := float32(40), float32(26)
			if im := nodeFn().Image; im != nil {
				if im.Width > 0 {
					w = float32(im.Width)
				}
				if im.Height > 0 {
					h = float32(im.Height)
				}
			}
			return s.Of(s.Width(w), s.Height(h))
		}),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RBtn), s.Background(cur.Elevated), s.BorderColor(cur.LineSoft))
		}),
	)
	box.Tooltip(func() string { return nodeFn().Tooltip })
	box.Children(func() {
		ui.DynamicOn(keyMemo.Get, func(k imageRenderKey) {
			if st != nil && st.imageResolver != nil && k.imageRef != "" {
				if bmp, ready := st.imageResolver(k.owner, k.imageRef); ready && bmp != nil {
					fitMode := ui.Cover
					if k.fit == "contain" {
						fitMode = ui.Contain
					}
					ui.Image(bmp).Fit(fitMode).
						Key(nKey+"-bmp").
						Role(ui.RoleImage).
						Style(s.Width(s.Fill), s.Height(s.Fill))
					return
				}
			}
			fallback := icons.FileImage
			if k.fallbackIcon != "" {
				fallback = resolveSurfaceIcon(k.fallbackIcon)
			}
			ui.Icon(fallback).Style(s.Width(13), s.Height(13), s.TextColor(theme.ColorOf(pal, colorInkFaint)))
		})
	})
}

func findDescendantFileDrop(nodes []uischema.Node) (*uischema.FileDropSpec, bool) {
	for i := range nodes {
		if nodes[i].Kind == uischema.NodeFileDrop && nodes[i].FileDrop != nil && !nodes[i].Disabled {
			return nodes[i].FileDrop, true
		}
		if len(nodes[i].Children) > 0 {
			if fd, ok := findDescendantFileDrop(nodes[i].Children); ok {
				return fd, true
			}
		}
	}
	return nil, false
}

func (st *State) renderNeutralSectionCardReactive(key string, ms *mountedSurface, nodeFn func() uischema.Node, mode nodeRenderMode) {
	pal := theme.Reader()
	dragOverSig := ui.NewSignal(false)
	disabledFn := func() bool { return ms.surf().Document.Disabled }
	iconMemo := ui.NewMemo(func() string { return strings.TrimSpace(nodeFn().Icon) })
	titleFn := func() string { return strings.TrimSpace(nodeFn().Title) }
	hasTrailingHeaderRow := ui.NewMemo(func() bool {
		n := nodeFn()
		return strings.TrimSpace(n.Title) != "" &&
			len(n.Children) > 0 &&
			n.Children[0].Kind == uischema.NodeRow &&
			n.Children[0].Align == "end"
	})

	card := ui.Column().Key(key).Style(
		s.Width(s.Fill),
		s.Padding(theme.Space8, theme.Space12),
		s.Gap(theme.Space8),
		s.BorderWidth(1),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			if dragOverSig.Get() {
				return s.Of(s.Radius(cur.RCard), s.Background(cur.AccentDim), s.BorderColor(cur.Accent))
			}
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.Line))
		}),
	).OnFileDragOver(func(over bool) {
		if ui.Untrack(disabledFn) {
			dragOverSig.Set(false)
			return
		}
		if _, ok := findDescendantFileDrop(ui.Untrack(nodeFn).Children); !ok {
			dragOverSig.Set(false)
			return
		}
		dragOverSig.Set(over)
	}).OnFileDrop(func(files []string) {
		dragOverSig.Set(false)
		if len(files) == 0 || st == nil || st.fileImportTrigger == nil || ui.Untrack(disabledFn) {
			return
		}
		fd, ok := findDescendantFileDrop(ui.Untrack(nodeFn).Children)
		if !ok {
			return
		}
		st.fileImportTrigger(ms.displayed, ms.mountID, fd.ID, fd.ActionID, files)
	})

	card.Children(func() {
		ui.Show(func() bool { return titleFn() != "" }, func() {
			ui.Row().Key(key+"-card-hd").Style(
				s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(theme.Space8),
			).Children(func() {
				ui.DynamicOn(iconMemo.Get, func(iconName string) {
					if iconName == "" {
						return
					}
					ui.Icon(resolveSurfaceIcon(iconName)).Style(
						s.Width(14), s.Height(14),
						s.TextColor(theme.ColorOf(pal, colorInkMuted)),
						s.NoShrink(true),
					)
				})
				ui.Text(titleFn).Style(
					s.FontSize(theme.FontControl),
					s.FontWeight(theme.WeightSemibold),
					s.TextColor(theme.ColorOf(pal, colorInk)),
					s.NoShrink(true),
				)
				ui.Spacer()
				ui.Show(hasTrailingHeaderRow.Get, func() {
					hdrMode := mode
					hdrMode.inRow = true
					st.buildNodesReactive(key+"-hdr", ms, func() []uischema.Node {
						n := nodeFn()
						if len(n.Children) > 0 && n.Children[0].Kind == uischema.NodeRow && n.Children[0].Align == "end" {
							return n.Children[0].Children
						}
						return nil
					}, hdrMode)
				})
			})
		})

		ui.Show(dragOverSig.Get, func() {
			ui.Row().Key(key+"-drop-hint").Style(
				s.Width(s.Fill), s.Padding(theme.Space6, theme.Space10), s.Gap(theme.Space6),
				s.Align(s.Center), s.Justify(s.Center),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RBtn), s.Background(cur.Card.Alpha(0.75)))
				}),
			).Children(func() {
				accentFn := theme.ColorOf(pal, colorAccent)
				ui.Icon(icons.FileImage).Style(s.Width(13), s.Height(13), s.TextColor(accentFn), s.NoShrink(true))
				ui.Text(func() string {
					if fd, ok := findDescendantFileDrop(nodeFn().Children); ok && fd.DropHint != "" {
						return fd.DropHint
					}
					return ""
				}).Style(s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.TextColor(accentFn))
			})
		})

		bodyMode := mode
		bodyMode.inRow = false
		st.buildNodesReactive(key+"-body", ms, func() []uischema.Node {
			n := nodeFn()
			if hasTrailingHeaderRow.Get() && len(n.Children) > 0 {
				return n.Children[1:]
			}
			return n.Children
		}, bodyMode)
	})
}

func (st *State) renderFileDropNodeReactive(nKey string, ms *mountedSurface, initNode uischema.Node, nodeFn func() uischema.Node, mode nodeRenderMode) {
	pal := theme.Reader()
	dragOverSig := ui.NewSignal(false)
	disabledFn := func() bool { return ms.surf().Document.Disabled || nodeFn().Disabled }

	trigger := func(paths []string) {
		if st == nil || st.fileImportTrigger == nil || ui.Untrack(disabledFn) {
			return
		}
		fd := ui.Untrack(nodeFn).FileDrop
		if fd == nil {
			return
		}
		st.fileImportTrigger(ms.displayed, ms.mountID, fd.ID, fd.ActionID, paths)
	}

	dropKey := nKey + "-drop"
	if initNode.FileDrop != nil {
		dropKey = nKey + "-drop-" + initNode.FileDrop.ID
	}

	if mode.inRow {
		size := action.SizeMD
		if mode.compact {
			size = action.SizeSM
		}
		btn := action.Button(action.ButtonSpec{
			Key: dropKey + "-upload",
			Label: func() string {
				if fd := nodeFn().FileDrop; fd != nil {
					return fd.UploadLabel
				}
				return ""
			},
			Tooltip: func() string {
				n := nodeFn()
				if n.Tooltip != "" {
					return n.Tooltip
				}
				if n.FileDrop != nil {
					return n.FileDrop.DropHint
				}
				return ""
			},
			Tone:     action.ToneCard,
			Size:     size,
			Disabled: disabledFn,
			OnClick:  func() { trigger(nil) },
		})
		btn.OnFileDrop(func(files []string) {
			if len(files) > 0 {
				trigger(files)
			}
		})
		return
	}

	zone := ui.Column().Key(dropKey).Style(
		s.Width(s.Fill), s.Padding(theme.Space8, theme.Space10), s.Gap(theme.Space6),
		s.BorderWidth(1),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			if dragOverSig.Get() {
				return s.Of(s.Radius(cur.RCard), s.BorderStyle(s.Dashed), s.Background(cur.AccentDim), s.BorderColor(cur.Accent))
			}
			attrs := []s.Attr{s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.Line)}
			if disabledFn() {
				attrs = append(attrs, s.Opacity(0.50))
			}
			return s.Of(attrs...)
		}),
	).OnFileDragOver(func(over bool) {
		if ui.Untrack(disabledFn) {
			dragOverSig.Set(false)
			return
		}
		dragOverSig.Set(over)
	}).OnFileDrop(func(files []string) {
		dragOverSig.Set(false)
		if len(files) == 0 {
			return
		}
		trigger(files)
	})
	zone.Tooltip(func() string { return nodeFn().Tooltip })

	zone.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(theme.Space8)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Icon(icons.FileImage).Style(
					s.Width(14), s.Height(14), s.NoShrink(true),
					s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color {
						if dragOverSig.Get() {
							return cur.Accent
						}
						return cur.InkMuted
					})),
				)
				ui.Text(func() string {
					if fd := nodeFn().FileDrop; fd != nil && fd.DropHint != "" {
						return fd.DropHint
					}
					return ""
				}).Style(
					s.FontSize(theme.FontCaption), s.Grow(1), s.MinWidth(0),
					s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color {
						if dragOverSig.Get() {
							return cur.Accent
						}
						return cur.InkMuted
					})),
				)
			})
			action.Button(action.ButtonSpec{
				Key: dropKey + "-upload",
				Label: func() string {
					if fd := nodeFn().FileDrop; fd != nil {
						return fd.UploadLabel
					}
					return ""
				},
				Tone:     action.ToneCard,
				Size:     action.SizeSM,
				Disabled: disabledFn,
				OnClick:  func() { trigger(nil) },
			})
		})
	})
}
