// market_filters.go 渲染 Electron 1:1 风格单行货架筛选条（「已安装」｜「全部分类」+ 各货架 + 溢出「更多」弹层）。
package market

import (
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateext "plume/internal/app/state/extensions"
	coremarket "plume/internal/core/commands/market"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type filterBarKey struct {
	tab        stateext.HubTab
	maxInline  int
	shelvesKey string
}

func computeFilterBarKey(st *stateext.HubState, sig *HubSignals, tab stateext.HubTab) filterBarKey {
	normTab := stateext.NormalizeHubTab(tab)
	vw := sig.ViewWidth.Get()
	_ = sig.Rev.Get()
	kind := coremarket.KindPlugin
	switch normTab {
	case stateext.TabSkills:
		kind = coremarket.KindSkill
	case stateext.TabConnectors:
		kind = coremarket.KindConnector
	}
	shelves := coremarket.Shelves(coremarket.EntriesByKind(st.Market.Catalog.Entries, kind))
	names := make([]string, 0, len(shelves))
	for _, sh := range shelves {
		names = append(names, sh.Category)
	}
	maxInline := 5
	if vw > 0 && vw < 760 {
		maxInline = 2
	} else if vw > 0 && vw < 960 {
		maxInline = 4
	}
	return filterBarKey{tab: normTab, maxInline: maxInline, shelvesKey: strings.Join(names, "\x00")}
}

// BuildTabFilterBar 按当前一级分类提取货架名并根据视口宽度自适应计算内联货架数后渲染筛选条。
func BuildTabFilterBar(st *stateext.HubState, installedLabel, allLabel, moreLabel, otherLabel func() string) {
	if st == nil {
		return
	}
	sig, _ := AcquireHubSignals(st)
	ui.DynamicOn(func() filterBarKey {
		return computeFilterBarKey(st, sig, sig.ActiveTab.Get())
	}, func(k filterBarKey) {
		var names []string
		if k.shelvesKey != "" {
			names = strings.Split(k.shelvesKey, "\x00")
		}
		buildFilterBarWithSignals(st, sig, k.tab, names, installedLabel, allLabel, moreLabel, otherLabel, k.maxInline, true)
	})
}

// BuildTabFilterBarFor 为指定一级分类渲染筛选条；interactive 为 false（滑轨退场层）时跳过共享句柄绑定与弹层渲染。
func BuildTabFilterBarFor(st *stateext.HubState, tab stateext.HubTab, interactive bool, installedLabel, allLabel, moreLabel, otherLabel func() string) {
	if st == nil {
		return
	}
	sig, _ := AcquireHubSignals(st)
	normTab := stateext.NormalizeHubTab(tab)
	ui.DynamicOn(func() filterBarKey {
		return computeFilterBarKey(st, sig, normTab)
	}, func(k filterBarKey) {
		var names []string
		if k.shelvesKey != "" {
			names = strings.Split(k.shelvesKey, "\x00")
		}
		buildFilterBarWithSignals(st, sig, k.tab, names, installedLabel, allLabel, moreLabel, otherLabel, k.maxInline, interactive)
	})
}

// BuildFilterBar 渲染单行筛选条：「已安装」（Blocks 图标）｜「全部分类」（LayoutGrid 图标）+ 货架签（超出收进「更多」）。
func BuildFilterBar(
	st *stateext.HubState, tab stateext.HubTab,
	shelves []string, installedLabel, allLabel, moreLabel, otherLabel func() string, maxInline int,
) {
	if st == nil {
		return
	}
	sig, _ := AcquireHubSignals(st)
	buildFilterBarWithSignals(st, sig, tab, shelves, installedLabel, allLabel, moreLabel, otherLabel, maxInline, true)
}

func buildFilterBarWithSignals(
	st *stateext.HubState, sig *HubSignals, tab stateext.HubTab,
	shelves []string, installedLabel, allLabel, moreLabel, otherLabel func() string, maxInline int, interactive bool,
) {
	r := theme.Reader()
	filterSig := sig.FilterSignal(tab)
	shown := shelves
	if len(shown) <= 1 {
		shown = nil
	}
	if maxInline < 1 {
		maxInline = 5
	}
	visible := shown
	var overflow []string
	if len(shown) > maxInline {
		visible = shown[:maxInline]
		overflow = shown[maxInline:]
	}
	nameOf := func(cat string) string {
		if cat == coremarket.UnfiledCategory {
			return readLabel(otherLabel)
		}
		return cat
	}

	ui.Row().Key("market-filters-"+string(tab)).Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(theme.Space4)).Children(func() {
		buildFilterChip("market-f-installed-"+string(tab), labelReader(installedLabel), icons.Blocks,
			func() bool { return filterSig.Get() == stateext.FilterInstalled },
			func() {
				if interactive {
					st.Market.ToggleFilter(tab, stateext.FilterInstalled)
					sig.SyncFromState()
				}
			},
		)
		ui.Box().Style(
			style.Width(1), style.Height(16),
			style.Background(theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.Line })),
			style.Margin(0, theme.Space6), style.NoShrink(true),
		)
		buildFilterChip("market-f-all-"+string(tab), labelReader(allLabel), icons.LayoutGrid,
			func() bool { return filterSig.Get() == stateext.FilterAll },
			func() {
				if interactive {
					st.Market.SetFilter(tab, stateext.FilterAll)
					sig.SyncFromState()
				}
			},
		)
		for _, cat := range visible {
			shelf := cat
			buildFilterChip("market-f-shelf-"+string(tab)+"-"+shelf, func() string { return nameOf(shelf) }, shelfIconFor(shelf),
				func() bool { return filterSig.Get() == shelf },
				func() {
					if interactive {
						st.Market.ToggleFilter(tab, shelf)
						sig.SyncFromState()
					}
				},
			)
		}
		if len(overflow) > 0 {
			buildOverflowShelvesButton(st, sig, tab, filterSig, overflow, labelReader(moreLabel), nameOf, interactive)
		}
	})
}

func buildOverflowShelvesButton(
	st *stateext.HubState, sig *HubSignals, tab stateext.HubTab,
	filterSig *ui.Signal[string], overflow []string, moreLabel func() string, nameOf func(string) string, interactive bool,
) {
	r := theme.Reader()
	activeCat := func() (string, bool) {
		cur := filterSig.Get()
		for _, cat := range overflow {
			if cur == cat {
				return cat, true
			}
		}
		return "", false
	}
	moreActiveFn := func() bool {
		_, ok := activeCat()
		return ok
	}
	menuOpenFn := func() bool { return sig.OpenMenu.Get() == "more-shelves" }
	hoveredSig := ui.NewSignal(false)
	moreHovFn := func() bool { return interactive && (hoveredSig.Get() || menuOpenFn()) }

	moreSpec := primitive.ClickableBoxSpec{
		Key:          "market-f-more-" + string(tab),
		Label:        moreLabel,
		Tone:         primitive.ToneBare,
		CustomRadius: 16,
		Height:       theme.HeightForm,
		Padding:      style.Padding(0, 14),
		ExtraStyle: []style.Attr{
			theme.StyleOf(r, func(cur theme.Palette) style.Attr {
				return style.Of(
					style.Hover(style.Background(cur.CardHover.Alpha(0.6))),
					style.When(moreActiveFn, style.Background(cur.CardHover)),
					theme.HoverAttr(cur.Animating),
				)
			}),
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(style.Align(style.Center), style.Gap(theme.Space6)).Children(func() {
				ui.Box().Style(theme.StyleOf(r, func(cur theme.Palette) style.Attr {
					return style.Of(
						style.TextColor(cur.Icon),
						style.GroupHover(style.TextColor(cur.Ink)),
						style.When(moreActiveFn, style.TextColor(cur.Ink)),
					)
				})).Children(func() {
					ui.DynamicOn(func() string {
						if cat, ok := activeCat(); ok {
							return cat
						}
						return ""
					}, func(cat string) {
						moreIcon := icons.MoreHorizontal
						if cat != "" {
							moreIcon = shelfIconFor(cat)
						}
						action.AnimatedIcon("market-f-more-ico-"+string(tab), moreIcon, 15, style.Color{}, moreHovFn)
					})
				})
				ui.Text(func() string {
					if cat, ok := activeCat(); ok {
						return nameOf(cat)
					}
					return moreLabel()
				}).Style(
					style.FontSize(marketFontLabel),
					style.FontWeight(style.Weight(theme.WeightRegular)),
					style.When(moreActiveFn, style.FontWeight(style.Weight(theme.WeightMedium))),
					theme.StyleOf(r, func(cur theme.Palette) style.Attr {
						return style.Of(
							style.TextColor(cur.InkMuted),
							style.GroupHover(style.TextColor(cur.Ink)),
							style.When(moreActiveFn, style.TextColor(cur.Ink)),
						)
					}),
					style.SingleLine(true),
				)
				iconMuted := theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.IconMuted })
				action.DropdownChevron("market-f-more-chev-"+string(tab), menuOpenFn, 13, iconMuted)
			})
		},
	}
	if interactive {
		moreSpec.Ref = &st.Market.MoreShelvesAnchor
		moreSpec.OnHover = hoveredSig.Set
		moreSpec.OnClick = func() {
			st.Market.ToggleMenu("more-shelves")
			sig.SyncFromState()
		}
	}
	primitive.ClickableBox(moreSpec)

	if !interactive {
		return
	}
	overlay.PopoverHost(menuOpenFn, overlay.PopoverHostOptions{}, func() {
		cur := filterSig.Peek()
		overlay.Popover(overlay.PopoverSpec{
			Key: "market-more-shelves-pop", Anchor: st.Market.MoreShelvesAnchor,
			Placement: overlay.PlacementBottom, Align: overlay.AlignStart,
			Width: overlay.PopoverWidthCompact, MaxHeight: overlay.PopoverMaxHeight,
			HandleEscape: true,
			OnClose:      WithSync(st.Market.CloseMenu, sig.SyncFromState),
			Body: func(_ ui.Element) {
				ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
					for _, cat := range overflow {
						shelf := cat
						overlay.MenuItem(overlay.MenuItemSpec{
							Key:              "market-more-" + shelf,
							Title:            nameOf(shelf),
							Icon:             shelfIconFor(shelf),
							Selected:         func() bool { return cur == shelf },
							ReserveCheckSlot: true,
							OnClick: func() {
								st.Market.ToggleFilter(tab, shelf)
								sig.SyncFromState()
							},
						})
					}
				})
			},
		})
	})
}

func buildFilterChip(key string, label func() string, icon *ui.SVG, activeFn func() bool, onClick func()) {
	r := theme.Reader()
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:          key,
		Label:        label,
		Tone:         primitive.ToneBare,
		CustomRadius: 16,
		Height:       theme.HeightForm,
		Padding:      style.Padding(0, 14),
		ExtraStyle: []style.Attr{
			theme.StyleOf(r, func(cur theme.Palette) style.Attr {
				return style.Of(
					style.Hover(style.Background(cur.CardHover.Alpha(0.6))),
					style.When(activeFn, style.Background(cur.CardHover)),
					theme.HoverAttr(cur.Animating),
				)
			}),
		},
		OnClick: onClick,
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(style.Align(style.Center), style.Gap(theme.Space6)).Children(func() {
				if icon != nil {
					ui.Box().Style(theme.StyleOf(r, func(cur theme.Palette) style.Attr {
						return style.Of(
							style.TextColor(cur.Icon),
							style.GroupHover(style.TextColor(cur.Ink)),
							style.When(activeFn, style.TextColor(cur.Ink)),
						)
					})).Children(func() {
						action.AnimatedIconGroup(key+"-ico", icon, 15, style.Color{})
					})
				}
				ui.Text(label).Style(
					style.FontSize(marketFontLabel), style.FontWeight(style.Weight(theme.WeightRegular)),
					theme.StyleOf(r, func(cur theme.Palette) style.Attr {
						return style.Of(
							style.TextColor(cur.InkMuted),
							style.GroupHover(style.TextColor(cur.Ink)),
							style.When(activeFn, style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(cur.Ink)),
						)
					}),
					style.SingleLine(true),
				)
			})
		},
	})
}

// shelfIconFor 按货架名返回与 Electron SHELF_ICONS 一致的矢量图标，未匹配时回退 Shapes。
func shelfIconFor(name string) *ui.SVG {
	switch name {
	case "开发":
		return icons.Code2
	case "工作流":
		return icons.Workflow
	case "工具":
		return icons.Wrench
	case "连接":
		return icons.Cable
	case "外观":
		return icons.Paintbrush
	case "游戏":
		return icons.Gamepad2
	case "浏览器":
		return icons.Globe
	case "搜索":
		return icons.Search
	case "文档":
		return icons.FileText
	case "数据":
		return icons.Database
	case "设计":
		return icons.Palette
	case "办公":
		return icons.Briefcase
	case "协作":
		return icons.Users
	case "思考":
		return icons.Lightbulb
	case "科研":
		return icons.FlaskConical
	case "云与运维":
		return icons.Cloud
	case "安全":
		return icons.Shield
	case "媒体":
		return icons.Image
	case "本机":
		return icons.Monitor
	default:
		return icons.Shapes
	}
}
