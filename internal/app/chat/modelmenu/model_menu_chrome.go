// model_menu_chrome.go 渲染模型菜单顶部的搜索栏与左侧厂商筛选轨（MyGo 1.0 Retained Mode）。
package modelmenu

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) buildModelMenuSearch(
	pal ui.Reader[theme.Palette], readMsgs func() locales.Messages, querySig *ui.Signal[string],
	resetList func(), moveActive func(int), commitActive func(),
) {
	m := ui.Untrack(readMsgs)
	kit.BuildPopoverSearchBarEx(kit.PopoverSearchBarSpec{
		BarKey:      "model-menu-search-bar",
		InputKey:    "model-menu-search-input",
		ClearKey:    "model-search-clear",
		Query:       querySig,
		Ref:         &a.Overlays.ModelMenu.SearchHandle,
		Placeholder: func() string { return m.ModelMenuSearchPlaceholder() },
		ClearLabel:  func() string { return m.ModelMenuClearSearch() },
		FontSize:    14,
		AutoFocus:   true,
		OnChange: func(q string) {
			if a.Overlays.ModelMenu.Query != q || a.Overlays.ModelMenu.PrevQuery != q {
				a.Overlays.ModelMenu.Query = q
				resetList()
			}
		},
		OnClear: func() {
			a.Overlays.ModelMenu.Query = ""
			resetList()
		},
		OnEscape: a.closeModelMenu,
		OnKey: func(k ui.TextKey) bool {
			if k.Mods != 0 {
				return false
			}
			switch k.Key {
			case ui.KeyDown:
				moveActive(1)
				return true
			case ui.KeyUp:
				moveActive(-1)
				return true
			case ui.KeyEnter:
				commitActive()
				return true
			case ui.KeyEscape:
				if k.Text() != "" || querySig.Peek() != "" {
					k.SetText("")
					a.Overlays.ModelMenu.Query = ""
					querySig.Set("")
					resetList()
					return true
				}
				return false
			}
			return false
		},
	})
}

func (a *view) buildModelRail(
	pal ui.Reader[theme.Palette], readMsgs func() locales.Messages, housesMemo *ui.Memo[[]kit.ModelBrand],
	hasStarredMemo *ui.Memo[bool], pickSel *ui.Selector[state.ModelRailPick],
	pickSig *ui.Signal[state.ModelRailPick], resetList func(),
) {
	selectPick := func(next state.ModelRailPick) {
		a.Overlays.ModelMenu.Pick = next
		pickSig.Set(next)
		resetList()
		if a.Overlays.ModelMenu.SearchHandle.Valid() {
			a.Overlays.ModelMenu.SearchHandle.Focus()
		}
	}
	railIconStyle := func(active func() bool) s.Attr {
		return theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.TextColor(cur.InkFaint),
				s.GroupHover(s.TextColor(cur.Ink)),
				s.When(active, s.TextColor(cur.Ink)),
			)
		})
	}
	ui.Box().Key("model-rail-aside").Style(
		s.Width(39), s.NoShrink(true), s.Height(s.Fill),
		s.BorderWidth(0, 1, 0, 0), s.BorderColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineFloat })),
	).Children(func() {
		layout.NativeScroll("model-rail-scroll", nil, layout.NativeScrollOptions{
			HideScrollbar: true,
		}, func() {
			ui.Column().Style(s.Padding(6), s.Gap(2), s.Align(s.Center)).Children(func() {
				allAct := func() bool { return pickSel.Is(state.RailPickAll) }
				buildModelRailButton(pal, "rail-all", func() string { return readMsgs().ModelMenuAll() }, allAct, func() {
					ui.Icon(icons.Grid2x2).Style(
						s.Width(15), s.Height(15), railIconStyle(allAct), theme.HoverOf(pal),
					)
				}, func() { selectPick(state.RailPickAll) })

				ui.Show(hasStarredMemo, func() {
					favAct := func() bool { return pickSel.Is(state.RailPickFavourites) }
					buildModelRailButton(pal, "rail-fav", func() string { return readMsgs().ModelMenuFavorites() }, favAct, func() {
						ui.Icon(icons.Star).Style(
							s.Width(15), s.Height(15), railIconStyle(favAct), theme.HoverOf(pal),
						)
					}, func() { selectPick(state.RailPickFavourites) })
				})

				ui.Box().Style(s.Margin(4, 0), s.Width(20), s.Height(1), s.NoShrink(true), s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineFloat })))
				ui.For(housesMemo, func(h kit.ModelBrand) kit.ModelBrand { return h }, func(h kit.ModelBrand) {
					pick := state.ModelRailPick(h)
					act := func() bool { return pickSel.Is(pick) }
					buildModelRailButton(pal, "rail-"+string(h), func() string { return kit.BrandDisplayName(readMsgs(), h) }, act, func() {
						kit.BuildModelBrandIcon(h, 16)
					}, func() { selectPick(pick) })
				})
			})
		})
	})
}

func buildModelRailButton(pal ui.Reader[theme.Palette], key string, label func() string, active func() bool, icon func(), onPress func()) {
	btn := ui.ButtonBase().Key(key).Group().Style(
		s.Width(26), s.Height(26), s.Align(s.Center), s.Justify(s.Center),
		s.Cursor(theme.ControlCursor()), s.Background(s.Transparent),
		theme.HoverOf(pal),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Radius(cur.RBtn),
				s.Hover(s.Background(cur.CardHover)),
				s.When(active, s.Background(cur.CardHover)),
			)
		}),
	).Label(label).Tooltip(label)
	btn.Children(icon)
	btn.OnClick(onPress)
}
