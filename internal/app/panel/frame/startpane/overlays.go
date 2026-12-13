// overlays.go 渲染开始页的两类浮层菜单：「自定义分区」（Customize Sections）勾选菜单与「插件 >」扩展子菜单。
package startpane

import (
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	customizePopoverWidth float32 = 228
	customizePopoverMaxH  float32 = 420
	pluginsPopoverWidth   float32 = 236
	pluginsPopoverMaxH    float32 = 340
)

// BuildOverlays 在主窗口浮层树中按需渲染开始页打开的自定义分区菜单或插件子菜单。
func BuildOverlays(st *state.StartPaneState, data ViewData, host Host) {
	if st == nil {
		return
	}
	rev, notify := resolveStartPaneRev(host)

	// 两个菜单的文案以纯字符串 Labels 传入，语言作为 DynamicOn 键，避免构建体直接读语言。
	ui.DynamicOn(ui.Current().Locale, func(locale string) {
		lbl := LabelsFor(locale)
		ui.Show(func() bool {
			_ = rev.Get()
			return st.CustomizeMenuOpen
		}, func() {
			buildCustomizePopover(st, data, lbl, host, rev, notify)
		})

		ui.Show(func() bool {
			_ = rev.Get()
			return st.PluginsMenuOpen
		}, func() {
			buildPluginsPopover(st, data, lbl, host, notify)
		})
	})
}

func buildCustomizePopover(
	st *state.StartPaneState,
	data ViewData,
	lbl Labels,
	host Host,
	rev *ui.Signal[uint64],
	notify func(),
) {
	controlCursor := theme.ControlCursor()

	pal := theme.Reader()
	counts := make(map[SectionID]int, len(data.Sections))
	for _, sec := range data.Sections {
		if sec.ID != "" && len(sec.Items) > 0 {
			counts[sec.ID] = sec.Count()
		}
	}
	total := len(SectionCatalog)
	if st.CustomizeMenuIdx >= total {
		st.CustomizeMenuIdx = -1
	}
	if st.CustomizeMenuIdxSig == nil {
		st.CustomizeMenuIdxSig = ui.NewSignal(st.CustomizeMenuIdx)
	}
	idxSig := st.CustomizeMenuIdxSig
	setIdx := func(next int) {
		st.CustomizeMenuIdx = next
		idxSig.Set(next)
	}

	overlay.Popover(overlay.PopoverSpec{
		Key:             data.KeyPrefix + "panel-start-customize-menu",
		Anchor:          st.CustomizeBtnHandle,
		Placement:       overlay.PlacementBottom,
		Align:           overlay.AlignEnd,
		Width:           customizePopoverWidth,
		MaxHeight:       customizePopoverMaxH,
		Surface:         overlay.SurfaceMenu,
		Role:            ui.RoleMenu,
		Label:           func() string { return lbl.CustomizeSections },
		NoHeaderDivider: true,
		HandleEscape:    true,
		OnClose: func() {
			st.CustomizeMenuOpen = false
			setIdx(-1)
			notify()
		},
		OnCard: func(card ui.Element) {
			card.Focusable().FocusRing(false).Ref(&st.CustomizeMenuHandle)
			card.OverlayShortcut(0, ui.KeyEscape, func() {
				st.CustomizeMenuOpen = false
				setIdx(-1)
				notify()
				if st.CustomizeBtnHandle.Valid() {
					st.CustomizeBtnHandle.Focus()
				}
			})
			card.OverlayShortcut(0, ui.KeyDown, func() {
				if total > 0 {
					setIdx((st.CustomizeMenuIdx + 1) % total)
				}
			})
			card.OverlayShortcut(0, ui.KeyUp, func() {
				if total > 0 {
					if st.CustomizeMenuIdx <= 0 {
						setIdx(total - 1)
					} else {
						setIdx(st.CustomizeMenuIdx - 1)
					}
				}
			})
			card.OverlayShortcut(0, ui.KeyHome, func() {
				if total > 0 {
					setIdx(0)
				}
			})
			card.OverlayShortcut(0, ui.KeyEnd, func() {
				if total > 0 {
					setIdx(total - 1)
				}
			})
			confirm := func() {
				if st.CustomizeMenuIdx >= 0 && st.CustomizeMenuIdx < total && host.ToggleSectionHidden != nil {
					host.ToggleSectionHidden(SectionCatalog[st.CustomizeMenuIdx].ID)
					notify()
				}
			}
			card.OverlayShortcut(0, ui.KeyEnter, confirm)
			card.OverlayShortcut(0, ui.KeySpace, confirm)
		},
		Header: func() {
			ui.Row().Key(data.KeyPrefix+"panel-start-customize-hdr").Style(
				s.Width(s.Fill),
				s.Padding(theme.Space8, theme.Space10, theme.Space2, theme.Space10),
				s.Align(s.Center), s.Gap(theme.Space6),
			).Children(func() {
				ui.Text(lbl.CustomizeSections).Style(
					s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium),
					s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
				)
				ui.Show(func() bool {
					_ = rev.Get()
					return host.ShowAllSections != nil && host.HiddenCount != nil && host.HiddenCount() > 0
				}, func() {
					reset := ui.ButtonBase().Key(data.KeyPrefix+"panel-start-customize-reset").
						Label(lbl.ShowAllSections).Style(
						s.Height(20), s.Padding(0, theme.Space4), s.Cursor(controlCursor), s.Align(s.Center),
						theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RSM), s.Background(s.Transparent), s.Hover(s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating))
						}),
					)
					reset.Children(func() {
						ui.Text(lbl.ShowAllSections).Style(
							s.FontSize(11), s.FontWeight(theme.WeightMedium),
							s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Accent })), s.SingleLine(true),
						)
					})
					reset.OnClick(func() {
						host.ShowAllSections()
						notify()
					})
				})
			})
		},
		Body: func(_ ui.Element) {
			for i, spec := range SectionCatalog {
				itemSpec := spec
				badge := ""
				if cnt := counts[itemSpec.ID]; cnt > 0 {
					badge = strconv.Itoa(cnt)
				}
				idx := i
				title := lbl.SectionTitle(itemSpec.ID)
				el := overlay.MenuItem(overlay.MenuItemSpec{
					Key:       data.KeyPrefix + "panel-start-cust-item-" + string(itemSpec.ID),
					Title:     title,
					Label:     lbl.ToggleSectionAria(title),
					TitleSize: theme.FontBody,
					Badge:     badge,
					Selected: func() bool {
						_ = rev.Get()
						return host.IsSectionHidden == nil || !host.IsSectionHidden(itemSpec.ID)
					},
					OnHover: func() {
						setIdx(idx)
					},
					OnClick: func() {
						if host.ToggleSectionHidden != nil {
							host.ToggleSectionHidden(itemSpec.ID)
							notify()
						}
					},
				})
				el.Style(theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					if idxSig.Get() == idx {
						return s.Background(cur.CardHover)
					}
					return s.Attr{}
				}))
			}
		},
	})
}

func buildPluginsPopover(
	st *state.StartPaneState,
	data ViewData,
	lbl Labels,
	host Host,
	notify func(),
) {
	pal := theme.Reader()
	var panels, pages []PluginMenuItem
	for _, it := range data.PluginItems {
		if it.Group == "page" {
			pages = append(pages, it)
		} else {
			panels = append(panels, it)
		}
	}
	actions := make([]func(), 0, len(panels)+len(pages)+1)
	for _, raw := range panels {
		item := raw
		actions = append(actions, func() {
			st.PluginsMenuOpen = false
			notify()
			if item.OnClick != nil {
				item.OnClick()
			}
		})
	}
	for _, raw := range pages {
		item := raw
		actions = append(actions, func() {
			st.PluginsMenuOpen = false
			notify()
			if item.OnClick != nil {
				item.OnClick()
			}
		})
	}
	if host.OpenPluginMarket != nil {
		actions = append(actions, func() {
			st.PluginsMenuOpen = false
			notify()
			host.OpenPluginMarket()
		})
	}
	total := len(actions)
	if st.PluginsMenuIdx >= total {
		st.PluginsMenuIdx = -1
	}
	if st.PluginsMenuIdxSig == nil {
		st.PluginsMenuIdxSig = ui.NewSignal(st.PluginsMenuIdx)
	}
	idxSig := st.PluginsMenuIdxSig
	setIdx := func(next int) {
		st.PluginsMenuIdx = next
		idxSig.Set(next)
	}

	overlay.Popover(overlay.PopoverSpec{
		Key:          data.KeyPrefix + "panel-start-plugins-menu",
		Anchor:       st.PluginsBtnHandle,
		Placement:    overlay.PlacementBottom,
		Align:        overlay.AlignEnd,
		Width:        pluginsPopoverWidth,
		MaxHeight:    pluginsPopoverMaxH,
		Surface:      overlay.SurfaceMenu,
		Role:         ui.RoleMenu,
		Label:        func() string { return lbl.PluginsEntry },
		HandleEscape: true,
		OnClose: func() {
			st.PluginsMenuOpen = false
			setIdx(-1)
			notify()
		},
		OnCard: func(card ui.Element) {
			card.Focusable().FocusRing(false).Ref(&st.PluginsMenuHandle)
			card.OverlayShortcut(0, ui.KeyEscape, func() {
				st.PluginsMenuOpen = false
				setIdx(-1)
				notify()
				if st.PluginsBtnHandle.Valid() {
					st.PluginsBtnHandle.Focus()
				}
			})
			card.OverlayShortcut(0, ui.KeyDown, func() {
				if total > 0 {
					setIdx((st.PluginsMenuIdx + 1) % total)
				}
			})
			card.OverlayShortcut(0, ui.KeyUp, func() {
				if total > 0 {
					if st.PluginsMenuIdx <= 0 {
						setIdx(total - 1)
					} else {
						setIdx(st.PluginsMenuIdx - 1)
					}
				}
			})
			card.OverlayShortcut(0, ui.KeyHome, func() {
				if total > 0 {
					setIdx(0)
				}
			})
			card.OverlayShortcut(0, ui.KeyEnd, func() {
				if total > 0 {
					setIdx(total - 1)
				}
			})
			confirm := func() {
				if st.PluginsMenuIdx >= 0 && st.PluginsMenuIdx < total {
					act := actions[st.PluginsMenuIdx]
					setIdx(-1)
					act()
				}
			}
			card.OverlayShortcut(0, ui.KeyEnter, confirm)
			card.OverlayShortcut(0, ui.KeySpace, confirm)
		},
		Body: func(_ ui.Element) {
			hasItems := len(panels) > 0 || len(pages) > 0
			itemIdx := 0
			bindRow := func(el ui.Element, idx int) {
				el.Style(theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					if idxSig.Get() == idx {
						return s.Background(cur.CardHover)
					}
					return s.Attr{}
				}))
			}
			if len(panels) > 0 {
				overlay.MenuSection(data.KeyPrefix+"start-plug-panels-hdr", lbl.PluginsGroupPanels, theme.Space2)
				for _, raw := range panels {
					item, idx := raw, itemIdx
					itemIdx++
					el := overlay.MenuItem(overlay.MenuItemSpec{
						Key: data.KeyPrefix + "start-plug-panel-" + item.Key, Title: item.Title,
						Tooltip: item.Description, Icon: item.Icon, TrailingText: item.ShortcutHint,
						OnHover: func() { setIdx(idx) },
						OnClick: actions[idx],
					})
					bindRow(el, idx)
				}
			}
			if len(pages) > 0 {
				topPad := float32(theme.Space2)
				if len(panels) > 0 {
					topPad = theme.Space6
				}
				overlay.MenuSection(data.KeyPrefix+"start-plug-pages-hdr", lbl.PluginsGroupPages, topPad)
				for _, raw := range pages {
					item, idx := raw, itemIdx
					itemIdx++
					el := overlay.MenuItem(overlay.MenuItemSpec{
						Key: data.KeyPrefix + "start-plug-page-" + item.Key, Title: item.Title,
						Tooltip: item.Description, Icon: item.Icon, TrailingText: item.ShortcutHint,
						OnHover: func() { setIdx(idx) },
						OnClick: actions[idx],
					})
					bindRow(el, idx)
				}
			}
			if !hasItems {
				ui.Box().Key(data.KeyPrefix+"start-plug-empty").Style(
					s.Width(s.Fill), s.Padding(theme.Space8, theme.Space10),
				).Children(func() {
					ui.Text(lbl.PluginsEmpty).Style(s.FontSize(theme.FontLabel), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })))
				})
			}
			if host.OpenPluginMarket != nil {
				idx := itemIdx
				ui.Box().Style(s.Width(s.Fill), s.Padding(theme.Space4, theme.Space6)).Children(func() {
					ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineFloat })))
				})
				el := overlay.MenuItem(overlay.MenuItemSpec{
					Key: data.KeyPrefix + "start-plug-market", Title: lbl.OpenPluginMarket, Icon: icons.Store,
					OnHover: func() { setIdx(idx) },
					OnClick: actions[idx],
				})
				bindRow(el, idx)
			}
		},
	})
}
