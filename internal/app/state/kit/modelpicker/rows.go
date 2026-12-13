// rows.go 渲染共享模型选择器的顶部搜索条、左侧品牌筛选轨、供应商折叠分组头及单条模型行。
package modelpicker

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type pickerRenderCtx struct {
	r             ui.Reader[theme.Palette]
	c             *ui.Context
	st            *State
	popKey        string
	rowGroupLabel func() string
	searchable    bool
	reduced       bool
	selectedMemo  *ui.Memo[string]
	layoutMemo    *ui.Memo[pickerSnapshot]
	activeSel     *ui.Selector[int]
	choose        func(optIdx int)
	moveActive    func(delta int)
	commitActive  func()
	closeMenu     func()
	pointerGate   *overlay.PointerHoverGate
	onRowHover    func(flatIdx int)
}

func (rc *pickerRenderCtx) msgs() locales.Messages {
	return locales.In(rc.c.Locale())
}

func buildSearchBar(rc *pickerRenderCtx) {
	st := rc.st
	querySig := st.QuerySignal()
	resetList := func() {
		st.PrevQuery = ""
		rc.pointerGate.LockKeyboard()
		st.SetActive(0, false)
		st.EnsureScroll().ScrollTo(0, 0)
	}
	kit.BuildPopoverSearchBarEx(kit.PopoverSearchBarSpec{
		BarKey:      rc.popKey + "-search-bar",
		InputKey:    rc.popKey + "-search-input",
		ClearKey:    rc.popKey + "-search-clear",
		Query:       querySig,
		Ref:         &st.SearchHandle,
		Placeholder: locales.ModelMenuSearchPlaceholder,
		ClearLabel:  func() string { return rc.msgs().ModelMenuClearSearch() },
		FontSize:    14,
		AutoFocus:   true,
		OnChange: func(q string) {
			if st.Query != q || st.PrevQuery != q {
				st.Query = q
				st.PrevQuery = q
				rc.pointerGate.LockKeyboard()
				st.SetActive(0, false)
				st.EnsureScroll().ScrollTo(0, 0)
			}
		},
		OnClear:  resetList,
		OnEscape: rc.closeMenu,
		OnKey: func(k ui.TextKey) bool {
			if k.Mods != 0 {
				return false
			}
			switch k.Key {
			case ui.KeyDown:
				rc.moveActive(1)
				return true
			case ui.KeyUp:
				rc.moveActive(-1)
				return true
			case ui.KeyEnter:
				rc.commitActive()
				return true
			case ui.KeyEscape:
				if k.Text() != "" || querySig.Peek() != "" {
					k.SetText("")
					st.SetQuery("")
					return true
				}
				return false
			}
			return false
		},
	})
}

func buildBrandRail(rc *pickerRenderCtx, housesMemo *ui.Memo[[]kit.ModelBrand], pickSel *ui.Selector[string]) {
	r, st := rc.r, rc.st
	ui.Column().Key(rc.popKey+"-rail").Style(
		s.Width(38), s.NoShrink(true), s.Height(s.Fill),
		s.BorderWidth(0, 1, 0, 0), s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineFloat })),
	).Children(func() {
		layout.NativeScroll(rc.popKey+"-rail-scroll", nil, layout.NativeScrollOptions{
			HideScrollbar: true,
			GuardNested:   true,
		}, func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(6), s.Gap(2), s.Align(s.Center)).Children(func() {
				allActive := func() bool { return pickSel.Is(railPickAll) }
				buildRailButton(st, rc.popKey+"-rail-all", func() string { return rc.msgs().ModelMenuAll() }, allActive, func() {
					ui.Icon(icons.Grid2x2).Style(
						s.Width(15), s.Height(15),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(s.TextColor(cur.InkFaint), s.GroupHover(s.TextColor(cur.Ink)), s.When(allActive, s.TextColor(cur.Ink)), theme.HoverAttr(cur.Animating))
						}),
					)
				}, func() {
					st.SetPick(railPickAll)
				})
				ui.Box().Style(s.Margin(4, 0), s.Width(20), s.Height(1), s.NoShrink(true), s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineFloat })))
				ui.For(housesMemo, func(h kit.ModelBrand) kit.ModelBrand { return h }, func(h kit.ModelBrand) {
					key := string(h)
					isActive := func() bool { return pickSel.Is(key) }
					buildRailButton(st, rc.popKey+"-rail-"+key, func() string { return kit.BrandDisplayName(rc.msgs(), h) }, isActive, func() {
						kit.BuildModelBrandIcon(h, 16)
					}, func() {
						st.SetPick(key)
					})
				})
			})
		})
	})
}

func buildRailButton(st *State, key string, labelFn func() string, isActive func() bool, icon func(), onPress func()) {
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:              key,
		Label:            labelFn,
		Tooltip:          labelFn,
		TooltipPlacement: theme.TooltipRight,
		Tone:             primitive.ToneGhost,
		Radius:           primitive.RadiusBtn,
		Width:            26,
		Height:           26,
		Align:            s.Center,
		Justify:          s.Center,
		Active:           isActive,
		OnClick: func() {
			onPress()
			if st.SearchHandle.Valid() {
				st.SearchHandle.Focus()
			}
		},
		Children: func(primitive.InteractiveState) {
			icon()
		},
	})
}

func buildSectionHead(rc *pickerRenderCtx, row visibleRow) {
	r, st := rc.r, rc.st
	titleFn := func() string {
		if row.provider != "" {
			return row.provider
		}
		return rc.msgs().ModelBrandOther()
	}
	openFn := func() bool {
		_ = st.collapseRev.Get()
		return st.querySig.Get() != "" || !st.IsCollapsed(row.provider)
	}
	mutedText := theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		return s.Of(s.TextColor(cur.InkFaint), s.GroupHover(s.TextColor(cur.InkMuted)), theme.HoverAttr(cur.Animating))
	})
	action.RowSurface(primitive.ClickableBoxSpec{
		Key:        row.key,
		Tone:       primitive.ToneGhost,
		Height:     pickerSectionHeadH,
		Padding:    s.Padding(0, 8),
		Gap:        6,
		Expanded:   openFn,
		ExtraStyle: []s.Attr{s.Radius(overlay.PopoverRowRadius())},
		OnClick: func() {
			folded := st.querySig.Peek() == "" && st.IsCollapsed(row.provider)
			st.SetCollapsed(row.provider, !folded)
		},
		Children: func(primitive.InteractiveState) {
			anim.RotatingChevron(openFn, 11, theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint }), 0, rc.reduced).Style(
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(s.GroupHover(s.TextColor(cur.InkMuted)), theme.HoverAttr(cur.Animating))
				}),
			)
			ui.Text(titleFn).Style(s.FontSize(12), mutedText, s.SingleLine(true), s.Grow(1), s.MinWidth(0))
			ui.Text(fmt.Sprintf("%d", row.groupCount)).Style(s.FontSize(12), mutedText, s.FontFeatures("tnum"), s.NoShrink(true))
		},
	})
}

func rowBackground(p theme.Palette, selected, isActive, hovered, useActive bool) s.Color {
	if useActive {
		switch {
		case selected && isActive:
			return p.Accent.Alpha(0.20)
		case selected:
			return p.Accent.Alpha(0.12)
		case isActive:
			return p.CardHover
		}
		return s.Transparent
	}
	switch {
	case selected && hovered:
		return p.Accent.Alpha(0.20)
	case selected:
		return p.Accent.Alpha(0.12)
	case hovered:
		return p.CardHover
	}
	return s.Transparent
}

func buildSpecialRow(rc *pickerRenderCtx, row visibleRow) {
	r, st := rc.r, rc.st
	accessLabel := func() string {
		if grp := rc.rowGroupLabel(); grp != "" {
			return grp + " · " + row.title
		}
		return row.title
	}
	isSelected := func() bool {
		if row.kind == itemOrphanSaved {
			return true
		}
		return rc.selectedMemo.Get() == ""
	}
	hovered := ui.NewSignal(false)
	extra := []s.Attr{
		s.Radius(overlay.PopoverRowRadius()),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			useAct := rc.searchable || st.keyedSig.Get()
			return s.Of(
				s.Background(rowBackground(cur, isSelected(), useAct && rc.activeSel.Is(row.flatIdx), hovered.Get(), useAct)),
				theme.HoverAttr(cur.Animating),
			)
		}),
	}
	if row.topGap > 0 {
		extra = append(extra, s.Margin(row.topGap, 0, 0, 0))
	}
	btn := action.RowSurface(primitive.ClickableBoxSpec{
		Key:        row.key,
		Role:       ui.RoleMenuItem,
		Label:      accessLabel,
		Tone:       primitive.ToneBare,
		Height:     pickerRowHeight,
		Padding:    s.Padding(0, 10, 0, 8),
		ExtraStyle: extra,
		OnHover: func(in bool) {
			hovered.Set(in)
			if in && rc.pointerGate.CanHoverSelect() {
				rc.onRowHover(row.flatIdx)
			}
		},
		OnClick: func() {
			rc.choose(row.optionIdx)
		},
		Children: func(primitive.InteractiveState) {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.MinWidth(0)).Children(func() {
				ui.Box().Style(s.Width(18), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Icon(icons.Sparkles).Style(s.Width(13.5), s.Height(13.5), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })))
				})
				ui.Text(row.title).Style(
					s.FontSize(14),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
					s.SingleLine(true),
					s.Ellipsis("…"),
					s.Grow(1),
					s.MinWidth(0),
				)
				if h := strings.TrimSpace(row.hint); h != "" {
					ui.Text(h).Style(
						s.FontSize(12),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
						s.SingleLine(true),
						s.Ellipsis("…"),
						s.MaxWidth(130),
						s.Shrink(1),
					)
				}
				ui.Show(isSelected, func() {
					ui.Icon(icons.Check).Style(s.Width(13), s.Height(13), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })), s.NoShrink(true))
				})
			})
		},
	})
	btn.OnPointerMove(func(lx, ly float32) {
		if rc.pointerGate.OnPointerMove(btn, lx, ly) {
			rc.onRowHover(row.flatIdx)
		}
	})
}

func buildModelRow(rc *pickerRenderCtx, row visibleRow) {
	r, st := rc.r, rc.st
	accessLabel := func() string {
		if grp := rc.rowGroupLabel(); grp != "" {
			return grp + " · " + row.title
		}
		return row.title
	}
	isSelected := func() bool {
		return rc.selectedMemo.Get() == row.optionID
	}
	hovered := ui.NewSignal(false)
	extra := []s.Attr{
		s.Radius(overlay.PopoverRowRadius()),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			useAct := rc.searchable || st.keyedSig.Get()
			return s.Of(
				s.Background(rowBackground(cur, isSelected(), useAct && rc.activeSel.Is(row.flatIdx), hovered.Get(), useAct)),
				theme.HoverAttr(cur.Animating),
			)
		}),
	}
	if row.topGap > 0 {
		extra = append(extra, s.Margin(row.topGap, 0, 0, 0))
	}
	btn := action.RowSurface(primitive.ClickableBoxSpec{
		Key:        row.key,
		Role:       ui.RoleMenuItem,
		Label:      accessLabel,
		Tone:       primitive.ToneBare,
		Height:     pickerRowHeight,
		ExtraStyle: extra,
		OnHover: func(in bool) {
			hovered.Set(in)
			if in && rc.pointerGate.CanHoverSelect() {
				rc.onRowHover(row.flatIdx)
			}
		},
		OnClick: func() {
			rc.choose(row.optionIdx)
		},
		Children: func(primitive.InteractiveState) {
			ui.Row().Style(
				s.Grow(1), s.MinWidth(0), s.Height(s.Fill),
				s.Padding(0, 4, 0, 8), s.Gap(8), s.Align(s.Center),
			).Children(func() {
				ui.Box().Style(s.Width(18), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					kit.BuildModelBrandIcon(row.brand, 14)
				})
				anim.PlumeScrollText(row.key+"-name", func() string {
					_ = st.openSig.Get()
					return row.displayLabel
				}, 14, 400, theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink }), hovered, rc.reduced)
			})
			ui.Show(func() bool { return row.window != "" || isSelected() }, func() {
				ui.Row().Style(
					s.Height(s.Fill), s.NoShrink(true),
					s.Padding(0, 10, 0, 8), s.Gap(6), s.Align(s.Center),
				).Children(func() {
					if row.window != "" {
						ui.Text(row.window).Style(s.Font("monospace"), s.FontSize(12), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })))
					}
					ui.Show(isSelected, func() {
						ui.Icon(icons.Check).Style(s.Width(13), s.Height(13), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })), s.NoShrink(true))
					})
				})
			})
		},
	})
	btn.OnPointerMove(func(lx, ly float32) {
		if rc.pointerGate.OnPointerMove(btn, lx, ly) {
			rc.onRowHover(row.flatIdx)
		}
	})
}
