// page_list.go 实现 plume.pull-requests 的 RailPageSidebarContributor：以与 Plume 左侧主侧边栏及 SSH 主机同源的
// 极简无框风格渲染顶部刷新/设置胶囊、轻量融底常驻搜索框、三态筛选条、多账号切换与吸顶可折叠 PR 分组列表。
package pullrequests

import (
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/anim"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/vcs/pullrequests"
	"plume/internal/plugin/builtin/vcs/pullrequests/forge"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/edgefade"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// HasRailPageSidebar 报告 plume.pull-requests 为其独立页提供自定义左侧主侧边栏。
func (p *Plugin) HasRailPageSidebar(pageID string) bool {
	return p.enabled.Load() && pageID == domain.RailPageID
}

// BuildRailPageSidebar 在宿主左侧主侧栏主体区渲染同风格拉取请求列表（搜索框与外层滚动容器常驻、PR 行走 ui.For）。
func (p *Plugin) BuildRailPageSidebar(_ locales.Messages, req stateplugins.PageSidebarReq) {
	if !p.enabled.Load() || req.PageID != domain.RailPageID {
		return
	}
	p.ensureSignals()
	c, r := ui.Current(), theme.Reader()
	kp, reducedFn := req.KeyPrefix, p.prReducedFn(r, req.ReducedMotion)
	scrollPtr := &p.listScroll
	if kp != "" {
		scrollPtr = &p.drawerScroll
	}
	scroll := kit.EnsureScroll(scrollPtr)

	hasAcctsMemo := ui.NewMemo(func() bool {
		_ = p.pageRevFn()
		svc := p.Service()
		return svc != nil && len(svc.Store().List()) > 0
	})
	listSnapMemo := ui.NewMemo(func() *prListSnap {
		_ = p.pageRevFn()
		return p.sampleListSnap(p.filterQuerySig.Get())
	})

	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })

	ui.Column().Key(kp+"pr-sidebar-root").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		// 1. 顶部固定区：动作胶囊、常驻搜索框、常驻三态筛选条、多账号切换胶囊。
		ui.Column().Key(kp+"pr-sidebar-top").Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(0, 10, 4, 10), s.Gap(6)).Children(func() {
			ui.Show(func() bool { return !hasAcctsMemo.Get() }, func() { p.buildAddAccountCapsule(r, kp, reducedFn) })
			ui.Show(hasAcctsMemo.Get, func() {
				p.buildSidebarTopActionRow(r, kp, reducedFn)
				p.buildSidebarSearchBox(r, kp)
				p.buildSidebarFilterBar(r, kp, reducedFn)
			})
			ui.Show(func() bool { return len(listSnapMemo.Get().enabledAccts) > 1 }, func() {
				p.buildSidebarAccountPills(r, kp, listSnapMemo, reducedFn)
			})
		})

		// 2. 中部可滚动区：复用主侧栏与 SSH 同款纯 GPU 真 Alpha 上下边缘渐隐、吸顶底板与可折叠分组（外层 NativeScroll 永久挂载）。
		var scrollEl ui.Element
		scrollTopY := func() float32 {
			if scrollEl.Valid() {
				return scrollEl.Bounds().Y
			}
			return 0
		}
		layout.NativeScroll(kp+"pr-list-scroll", scroll, layout.NativeScrollOptions{
			TopInset: 4, BottomInset: func() float32 { return 4 },
			OnScrollElement: func(sc ui.Element) {
				scrollEl = sc
				edgefade.AttachVerticalScroll(sc, scroll, 14, 22)
			},
		}, func() {
			ui.Column().Key(kp+"pr-list-body").Style(s.Width(s.Fill), s.Padding(6, 10, 8, 10)).Children(func() {
				ui.Show(func() bool { return !hasAcctsMemo.Get() }, func() {
					ui.Column().Key(kp+"pr-sidebar-signed-out").Style(s.Width(s.Fill), s.Padding(24, 8), s.Gap(6), s.Align(s.Center)).Children(func() {
						ui.Text(prLocFn(locales.Messages.PrEmptyNoAccountsTitle)).Style(s.FontSize(13), s.LineHeight(1.5), s.TextColor(inkFaint), s.TextAlign(s.Center))
						ui.Text(prLocFn(locales.Messages.PrHostsSupported)).Style(s.FontSize(11.5), s.LineHeight(1.45), s.TextColor(inkFaint), s.TextAlign(s.Center))
					})
				})
				ui.DynamicOn(func() string { return listSnapMemo.Get().firstErr }, func(errMsg string) {
					if errMsg == "" {
						return
					}
					ui.Box().Key(kp+"pr-acct-err-notice").Style(
						s.Width(s.Fill), s.Margin(0, 0, 8, 0), s.Padding(6, 10), s.BorderWidth(1),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Of(s.Radius(cur.RBtn), s.BorderColor(cur.Line)) }),
					).Children(func() { ui.Text(errMsg).Style(s.FontSize(11.5), s.TextColor(danger), s.LineHeight(1.45)) })
				})
				listEmptyFn := func() bool {
					st := listSnapMemo.Get()
					return st.hasAccts && st.totalVisible == 0
				}
				ui.Show(listEmptyFn, func() {
					ui.Column().Key(kp+"pr-sidebar-empty").Style(s.Width(s.Fill), s.Padding(24, 8), s.Align(s.Center)).Children(func() {
						ui.Text(prLocFn(locales.Messages.PrEmptyListTitle)).Style(s.FontSize(13), s.LineHeight(1.625), s.TextColor(inkFaint), s.TextAlign(s.Center))
					})
				})

				emit := func(group forge.PRGroup, titleFn func() string, emphasize bool, isFirstFn func() bool) {
					ui.Show(func() bool { return len(groupItemsOf(listSnapMemo.Get().visible, group)) > 0 }, func() {
						p.buildPRGroupSection(r, c, kp, group, titleFn, emphasize, isFirstFn, listSnapMemo, req, scroll, scrollTopY, reducedFn)
					})
				}
				emit(forge.GroupWaitingReview, prLocFn(locales.Messages.PrGroupWaitingReview), true, func() bool { return true })
				emit(forge.GroupAuthored, prLocFn(locales.Messages.PrGroupAuthored), false, func() bool { return len(listSnapMemo.Get().visible.WaitingReview) == 0 })
				emit(forge.GroupReviewed, prLocFn(locales.Messages.PrGroupReviewed), false, func() bool {
					vis := listSnapMemo.Get().visible
					return len(vis.WaitingReview) == 0 && len(vis.Authored) == 0
				})
			})
		})
	})
}

func sidebarCapsuleAttr(cur theme.Palette, disabled bool) s.Attr {
	parts := []s.Attr{s.Radius(cur.RBtn), s.Background(cur.Ink.Alpha(theme.Lerp(0.045, 0.06, cur.DarkMix))), theme.HoverAttr(cur.Animating)}
	if !disabled {
		parts = append(parts, s.Hover(s.Background(cur.Ink.Alpha(theme.Lerp(0.08, 0.11, cur.DarkMix)))), s.Pressed(s.Background(cur.Elevated)))
	}
	return s.Of(parts...)
}

func (p *Plugin) buildAddAccountCapsule(r ui.Reader[theme.Palette], kp string, reducedFn func() bool) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	action.RowSurface(primitive.ClickableBoxSpec{
		Key:     kp + "pr-add-account-btn",
		Label:   prLocFn(locales.Messages.PrEmptyAddAccount),
		Tone:    primitive.ToneBare,
		Radius:  primitive.RadiusBtn,
		Height:  32,
		Padding: s.Padding(0, 10),
		ExtraStyle: []s.Attr{
			s.TextColor(ink),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr { return sidebarCapsuleAttr(cur, false) }),
			prPressAttr(r, reducedFn),
		},
		OnClick: func() { p.openHostingSettings() },
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				kit.AnimatedIconGroup(kp+"pr-add-account-ic", icons.UserPlus, 15, s.Color{})
				ui.Text(prLocFn(locales.Messages.PrEmptyAddAccount)).Style(s.FontSize(13.5), s.FontWeight(theme.WeightMedium), s.TextColor(ink), s.SingleLine(true))
			})
		},
	})
}

func (p *Plugin) buildSidebarTopActionRow(r ui.Reader[theme.Palette], kp string, reducedFn func() bool) {
	refreshingMemo := p.pageRevBoolMemo(func() bool { return p.refreshing.Load() })
	fgFn := func() s.Color {
		cur := r.Get()
		if refreshingMemo.Get() {
			return cur.InkMuted
		}
		return cur.Ink
	}
	refreshLabelFn := func() string {
		if refreshingMemo.Get() {
			return locales.PrRefreshing()
		}
		return locales.PrRefresh()
	}

	ui.Row().Key(kp+"pr-sidebar-top-row").Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:      kp + "pr-refresh-btn",
			Label:    refreshLabelFn,
			Tone:     primitive.ToneBare,
			Radius:   primitive.RadiusBtn,
			Height:   32,
			Padding:  s.Padding(0, 10),
			Disabled: refreshingMemo.Get,
			ExtraStyle: []s.Attr{
				s.Grow(1), s.MinWidth(0), s.TextColor(fgFn),
				s.Dynamic(func() s.Attr {
					return sidebarCapsuleAttr(r.Get(), refreshingMemo.Get())
				}),
				prPressAttr(r, reducedFn),
			},
			OnClick: func() {
				p.triggerRefreshAsync(true)
				p.bumpPage()
			},
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Show(refreshingMemo.Get, func() {
						ui.Icon(icons.RefreshCw).Style(s.Width(14.5), s.Height(14.5), s.TextColor(fgFn), s.NoShrink(true))
					})
					ui.Show(func() bool { return !refreshingMemo.Get() }, func() {
						kit.AnimatedIconGroup(kp+"pr-refresh-ic", icons.RefreshCw, 14.5, s.Color{})
					})
					ui.Text(refreshLabelFn).Style(s.FontSize(13.5), s.FontWeight(theme.WeightMedium), s.TextColor(fgFn), s.SingleLine(true), s.MinWidth(0))
				})
			},
		})

		settingsLbl := prLocFn(locales.Messages.SettingsNavHosting)
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:              kp + "pr-settings-btn",
			Label:            settingsLbl,
			Tooltip:          settingsLbl,
			TooltipPlacement: theme.TooltipBottom,
			Tone:             primitive.ToneBare,
			Radius:           primitive.RadiusBtn,
			Width:            32,
			Height:           32,
			Align:            s.Center,
			Justify:          s.Center,
			ShrinkZero:       true,
			ExtraStyle: []s.Attr{
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Icon })),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr { return sidebarCapsuleAttr(cur, false) }),
				prPressAttr(r, reducedFn),
			},
			OnClick: func() { p.openHostingSettings() },
			Children: func(_ primitive.InteractiveState) {
				kit.AnimatedIconGroup(kp+"pr-settings-ic", icons.Settings2, 14.5, s.Color{})
			},
		})
	})
}

func (p *Plugin) buildSidebarSearchBox(r ui.Reader[theme.Palette], kp string) {
	box := ui.Row().Key(kp+"pr-search-box").Style(
		s.Width(s.Fill), s.Height(30), s.Padding(0, 8), s.Gap(6), s.Align(s.Center),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Radius(cur.RBtn), s.Background(cur.Ink.Alpha(theme.Lerp(0.035, 0.08, cur.DarkMix))),
				s.Hover(s.Background(cur.Ink.Alpha(theme.Lerp(0.05, 0.105, cur.DarkMix)))),
				s.FocusWithin(
					s.Background(cur.Ink.Alpha(theme.Lerp(0.06, 0.12, cur.DarkMix))),
					s.BorderWidth(1), s.BorderColor(cur.Accent.Alpha(theme.Lerp(0.45, 0.55, cur.DarkMix))),
				),
				theme.HoverAttr(cur.Animating),
			)
		}),
	)
	box.Children(func() {
		ui.Icon(icons.Search).Style(s.Width(13.5), s.Height(13.5), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })), s.NoShrink(true))
		inp := ui.TextInputBase(p.filterQuerySig).
			Placeholder(locales.PrSearchPlaceholder).
			OnChange(func() { p.filterQuery = p.filterQuerySig.Peek() }).
			OnTextKey(func(key ui.TextKey) bool {
				if key.Key == ui.KeyEscape && key.Mods == 0 && p.filterQuerySig.Peek() != "" {
					p.setFilterQuery("")
					return true
				}
				return false
			})
		inp.Key(kp+"pr-search-input").Label(prLocFn(locales.Messages.PrSearchPlaceholder)).Style(
			s.FontSize(12.5), s.Grow(1), s.MinWidth(0),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Of(s.TextColor(cur.Ink), s.PlaceholderColor(cur.InkFaint)) }),
		).ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
		if kp == "" {
			inp.Ref(&p.searchEl)
		}
		ui.Show(func() bool { return p.filterQuerySig.Get() != "" }, func() {
			action.IconButton(action.IconSpec{
				Key:        kp + "pr-search-clear",
				Icon:       icons.Close,
				Label:      prLocFn(locales.Messages.CommonCancel),
				Tooltip:    prLocFn(locales.Messages.CommonCancel),
				Size:       22,
				IconSize:   13,
				ShrinkZero: true,
				OnClick:    func() { p.setFilterQuery("") },
			})
		})
	})
}

func (p *Plugin) buildSidebarFilterBar(r ui.Reader[theme.Palette], kp string, reducedFn func() bool) {
	items := []struct {
		id  string
		lbl func(locales.Messages) string
	}{
		{"all", locales.Messages.PrFilterAll},
		{"reviewing", locales.Messages.PrFilterReviewing},
		{"authored", locales.Messages.PrGroupAuthored},
	}
	ui.Row().Key(kp+"pr-filter-bar").Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center)).Children(func() {
		for _, it := range items {
			f := it
			activeMemo := ui.NewMemo(func() bool {
				_ = p.pageRevFn()
				cur := p.listFilter
				if cur == "" {
					cur = "all"
				}
				return cur == f.id
			})
			labelFn := prLocFn(f.lbl)
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:     kp + "pr-filter-" + f.id,
				Label:   labelFn,
				Tone:    primitive.ToneBare,
				Radius:  primitive.RadiusBtn,
				Height:  28,
				Padding: s.Padding(0, 6),
				Align:   s.Center,
				Justify: s.Center,
				ExtraStyle: []s.Attr{
					s.Grow(1), s.MinWidth(0),
					s.Dynamic(func() s.Attr {
						cur, act := r.Get(), activeMemo.Get()
						bg := cur.Ink.Alpha(theme.Lerp(0.025, 0.065, cur.DarkMix))
						if act {
							bg = cur.Ink.Alpha(theme.Lerp(0.08, 0.13, cur.DarkMix))
						}
						return s.Of(s.Background(bg), s.Hover(s.Background(cur.CardHover)), s.Pressed(s.Background(cur.Elevated)), theme.HoverAttr(cur.Animating))
					}),
					prPressAttr(r, reducedFn),
				},
				OnClick: func() {
					p.listFilter = f.id
					p.bumpPage()
				},
				Children: func(_ primitive.InteractiveState) {
					ui.Text(labelFn).Style(
						s.FontSize(12), s.SingleLine(true), s.MinWidth(0),
						s.Dynamic(func() s.Attr {
							cur, act := r.Get(), activeMemo.Get()
							fg, w := cur.InkMuted, theme.WeightRegular
							if act {
								fg, w = cur.Ink, theme.WeightMedium
							}
							return s.Of(s.FontWeight(w), s.TextColor(fg), s.GroupHover(s.TextColor(cur.Ink)))
						}),
					)
				},
			})
		}
	})
}

func (p *Plugin) buildPRGroupSection(
	r ui.Reader[theme.Palette], c *ui.Context, kp string,
	group forge.PRGroup, titleFn func() string, emphasize bool, isFirstFn func() bool,
	listSnapMemo *ui.Memo[*prListSnap], req stateplugins.PageSidebarReq,
	scroll *ui.ScrollState, scrollTopY func() float32, reducedFn func() bool,
) {
	searchingMemo := ui.NewMemo(func() bool { return strings.TrimSpace(p.filterQuerySig.Get()) != "" })
	openMemo := p.pageRevBoolMemo(func() bool { return searchingMemo.Get() || !p.groupCollapsed[group] })
	keysMemo := ui.NewMemoFunc(func() []string {
		items := groupItemsOf(listSnapMemo.Get().visible, group)
		keys := make([]string, len(items))
		for i, it := range items {
			keys[i] = it.Key()
		}
		return keys
	}, slices.Equal)
	lookupItem := func(k string) (forge.PRSummary, bool) {
		for _, it := range groupItemsOf(listSnapMemo.Get().visible, group) {
			if it.Key() == k {
				return it, true
			}
		}
		return forge.PRSummary{}, false
	}

	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	accent := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })
	groupLabelColor := theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		return s.Of(s.TextColor(cur.InkFaint), s.GroupHover(s.TextColor(cur.InkMuted)))
	})
	appReduced := p.app != nil && p.app.ReduceMotion()

	ui.Column().Key(kp+"pr-sec-wrap-"+string(group)).Style(
		s.Width(s.Fill),
		s.Dynamic(func() s.Attr {
			if !isFirstFn() {
				return s.Padding(14, 0, 0, 0)
			}
			return s.Attr{}
		}),
	).Children(func() {
		secKey, hdrHoverSig := kp+"pr-grp-hd-"+string(group), ui.NewSignal(false)
		var hdrBox ui.Element
		hdrAttrs := []s.Attr{s.Width(s.Fill), s.Position(s.Sticky), s.Top(0), s.ZIndex(20)}
		if !req.VibrantOuter {
			hdrAttrs = append(hdrAttrs, s.Background(req.StickyBg))
		} else {
			pinnedAlpha := theme.AnimateToOrJump(func() float32 {
				if scroll != nil && scroll.Y() > 1 && hdrBox.Valid() && hdrBox.Bounds().H > 0 && hdrBox.Bounds().Y <= scrollTopY()+14 {
					return 1
				}
				return 0
			}, anim.HoverFadeAnimation(), reducedFn)
			hdrAttrs = append(hdrAttrs, s.Dynamic(func() s.Attr {
				cur := r.Get()
				bg := s.Transparent
				if a := pinnedAlpha.Get(); a > 0.005 {
					bg = cur.WindowBg.Alpha(theme.Lerp(0.84, 0.86, cur.DarkMix) * a)
				}
				return s.Of(s.Radius(cur.RBtn), s.Background(bg))
			}))
		}
		hdrBox = ui.Box().Key("box-" + secKey).Ref(&hdrBox).Style(hdrAttrs...).OnHover(hdrHoverSig.Set)
		hdrBox.Children(func() {
			action.RowSurface(primitive.ClickableBoxSpec{
				Key:      secKey,
				Label:    titleFn,
				Tone:     primitive.ToneBare,
				Radius:   primitive.RadiusBtn,
				Height:   28,
				Padding:  s.Padding(0, 8),
				Expanded: openMemo.Get,
				OnClick: func() {
					if !searchingMemo.Peek() {
						p.groupCollapsed[group] = !p.groupCollapsed[group]
						p.bumpPage()
					}
				},
				Children: func(_ primitive.InteractiveState) {
					ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center)).Children(func() {
						ui.Text(titleFn).Style(s.FontSize(13), s.FontWeight(500), groupLabelColor, s.SingleLine(true), s.MinWidth(0))
						ui.Show(func() bool { return !searchingMemo.Get() }, func() {
							anim.RotatingChevronReveal(openMemo, hdrHoverSig, 12, inkFaint, appReduced)
						})
						ui.Spacer()
						ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
							if emphasize {
								ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(accent), s.NoShrink(true))
							}
							ui.Text(func() string { return strconv.Itoa(len(keysMemo.Get())) }).Style(
								s.FontSize(11.5), s.FontFeatures("tnum"), groupLabelColor, s.SingleLine(true),
							)
						})
					})
				},
			})
		})
		anim.PlumeCollapseDynamic(kp+"pr-col-"+string(group), openMemo, reducedFn, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				ui.For(keysMemo, func(k string) string { return k }, func(itemKey string) {
					p.buildSidebarPRRow(r, c, kp, group, itemKey, lookupItem, emphasize, reducedFn)
				})
			})
		})
	})
}
