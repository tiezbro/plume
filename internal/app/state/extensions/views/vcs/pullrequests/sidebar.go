// sidebar.go 提供「拉取请求」独立左侧主侧栏导出入口 BuildSidebar（V15b），
// 1:1 还原 c9e681b7 的顶部刷新/设置胶囊、常驻保焦搜索框、三态筛选条、多账号切换与可滚动分组壳层。
package pullrequests

import (
	"encoding/json"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/edgefade"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type prSideListSnap struct {
	hasAccts     bool
	loading      bool
	enabledAccts []prWSAccountView
	acctErrs     map[string]string
	firstErr     string
	visible      prWSGroupedItems
	totalVisible int
}

// BuildSidebar 在宿主左侧主侧栏主体区渲染拉取请求列表（V15b），彻底接管左侧栏以避免双侧边栏。
// 须在 MyGo UI 主线程调用，与同窗口 BuildPage 通过无锁 prWorkspaceState 共享选中与筛选状态。
func BuildSidebar(v pluginsurface.View) {
	BuildSidebarWithDeps(v, SidebarDeps{})
}

// BuildSidebarWithDeps 在宿主左侧主侧栏主体区渲染拉取请求列表，并接入窄屏抽屉自动收起回调。
func BuildSidebarWithDeps(v pluginsurface.View, deps SidebarDeps) {
	c := ui.Current()
	r := theme.Reader()
	ic := prWSParseInitContext(v.InitialContext)
	ws := acquirePRWorkspace(prWSWindowKey(v, ic), ic.Query)
	ws.hydrateCache(v.Cache)
	ws.applyInitFilters(ic)

	kp := ic.KeyPrefix
	if kp == "" && ic.Drawer {
		kp = "drawer-"
	}
	reducedFn := prWSReducedFn(r, ic.ReducedMotion)
	scroll := ui.NewScrollState()

	disposed := false
	isDisposed := func() bool { return disposed }
	ws.sidebarMountSeq++
	sidebarMountSeq := ws.sidebarMountSeq
	ws.sidebarCall = v.Call
	stopPeriodic := ws.registerPeriodicSource(c, v.Shown, v.Call, isDisposed)

	var unsub func()
	if v.Subscribe != nil {
		unsub = v.Subscribe(func(topic string, payload json.RawMessage) {
			if disposed {
				return
			}
			ws.handleSubscribeEvent(topic, payload, prWSWallNow(c), v.Call, isDisposed, false)
		})
	}
	ui.OnCleanup(func() {
		disposed = true
		stopPeriodic()
		if unsub != nil {
			unsub()
		}
		if ws.sidebarMountSeq == sidebarMountSeq {
			ws.sidebarCall = nil
		}
		releasePRWorkspace(ws)
	})

	if v.Shown != nil {
		firstShown := true
		ui.Watch(v.Shown.Get, func(shown, prev bool) {
			if firstShown {
				firstShown = false
				return
			}
			if disposed || !shown || prev {
				return
			}
			if !ws.maybeStaleOrOfflineRefresh(c, v.Call, isDisposed) {
				ws.loadAccounts(v.Call, isDisposed)
			}
		})
	}

	// 因为视图构建期同步 RPC 回调写 Signal 会触发 OwnedWrites，所以首屏查询统一经 c.Post 延后发起。
	if c != nil {
		c.Post(func() {
			if disposed {
				return
			}
			if q := strings.TrimSpace(ic.Query); q != "" && ws.filterQuerySig.Peek() == "" {
				ws.setFilterQuery(q)
			}
			if !ws.listLoaded && !ws.listLoading {
				ws.loadList(false, prWSWallNow(c), v.Call, isDisposed)
			} else if ws.listLoaded {
				ws.maybeStaleOrOfflineRefresh(c, v.Call, isDisposed)
			}
			if !ws.accountsLoading {
				ws.loadAccounts(v.Call, isDisposed)
			}
		})
	}

	hasAcctsMemo := ui.NewMemo(func() bool {
		_ = ws.revSig.Get()
		return ws.hasAccounts()
	})
	listSnapMemo := ui.NewMemo(func() *prSideListSnap {
		_ = ws.revSig.Get()
		q := ws.filterQuerySig.Get()
		return ws.sampleSideListSnap(q)
	})

	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })

	ui.Column().Key(kp+"pr-sidebar-root").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		isInitLoading := func() bool {
			_ = ws.revSig.Get()
			return ws.isInitialLoading(v.Call != nil)
		}
		// 1. 顶部固定区：未登录添加胶囊、刷新/设置行、常驻保焦搜索框、三态筛选条、多账号切换胶囊。
		ui.Column().Key(kp+"pr-sidebar-top").Style(
			s.Width(s.Fill), s.NoShrink(true), s.Padding(0, 10, 4, 10), s.Gap(6),
		).Children(func() {
			ui.Show(func() bool { return !isInitLoading() && !hasAcctsMemo.Get() }, func() {
				buildSidebarAddAccountCapsule(r, kp, v, ws, isDisposed)
			})
			ui.Show(hasAcctsMemo.Get, func() {
				buildSidebarTopActionRow(r, c, kp, v, ws, isDisposed)
				buildSidebarSearchBox(r, kp, ws)
				buildSidebarFilterBar(r, kp, ws)
			})
			ui.Show(func() bool { return len(listSnapMemo.Get().enabledAccts) > 1 }, func() {
				buildSidebarAccountPills(r, kp, ws, listSnapMemo)
			})
		})

		// 2. 中部可滚动区：纯 GPU 真 Alpha 上下边缘渐隐、吸顶分组底板与可折叠 PR 分组列表。
		var scrollEl ui.Element
		scrollTopY := func() float32 {
			if scrollEl.Valid() {
				return scrollEl.Bounds().Y
			}
			return 0
		}
		layout.NativeScroll(kp+"pr-list-scroll", scroll, layout.NativeScrollOptions{
			TopInset:    4,
			BottomInset: func() float32 { return 4 },
			OnScrollElement: func(sc ui.Element) {
				scrollEl = sc
				edgefade.AttachVerticalScroll(sc, scroll, 14, 22)
			},
		}, func() {
			ui.Column().Key(kp+"pr-list-body").Style(s.Width(s.Fill), s.Padding(6, 10, 8, 10)).Children(func() {
				feedback.SkeletonCrossFade(feedback.SkeletonCrossFadeSpec{
					Key:     kp + "pr-sidebar-cf",
					Reduced: reducedFn,
					Loading: func() bool {
						if isInitLoading() {
							return true
						}
						st := listSnapMemo.Get()
						return st.hasAccts && st.loading && !ws.listLoaded && st.totalVisible == 0
					},
					Skeleton: func() {
						buildPRSidebarSkeleton(kp + "pr-sidebar-sk")
					},
					Content: func() {
						ui.Show(func() bool { return !hasAcctsMemo.Get() }, func() {
							ui.Column().Key(kp+"pr-sidebar-signed-out").Style(
								s.Width(s.Fill), s.Padding(24, 8), s.Gap(6), s.Align(s.Center),
							).Children(func() {
								ui.Text(prWSLocFn(locales.Messages.PrEmptyNoAccountsTitle)).Style(
									s.FontSize(13), s.LineHeight(1.5), s.TextColor(inkFaint), s.TextAlign(s.Center),
								)
								ui.Text(prWSLocFn(locales.Messages.PrHostsSupported)).Style(
									s.FontSize(11.5), s.LineHeight(1.45), s.TextColor(inkFaint), s.TextAlign(s.Center),
								)
							})
						})
						ui.DynamicOn(func() string { return listSnapMemo.Get().firstErr }, func(errMsg string) {
							if errMsg == "" {
								return
							}
							ui.Box().Key(kp+"pr-acct-err-notice").Style(
								s.Width(s.Fill), s.Margin(0, 0, 8, 0), s.Padding(6, 10), s.BorderWidth(1),
								theme.StyleOf(r, func(cur theme.Palette) s.Attr {
									return s.Of(s.Radius(cur.RBtn), s.BorderColor(cur.Line))
								}),
							).Children(func() {
								ui.Text(errMsg).Style(s.FontSize(11.5), s.TextColor(danger), s.LineHeight(1.45))
							})
						})
						listEmptyFn := func() bool {
							st := listSnapMemo.Get()
							return st.hasAccts && st.totalVisible == 0 && !st.loading
						}
						ui.Show(listEmptyFn, func() {
							ui.Column().Key(kp+"pr-sidebar-empty").Style(
								s.Width(s.Fill), s.Padding(24, 8), s.Align(s.Center),
							).Children(func() {
								ui.Text(prWSLocFn(locales.Messages.PrEmptyListTitle)).Style(
									s.FontSize(13), s.LineHeight(1.625), s.TextColor(inkFaint), s.TextAlign(s.Center),
								)
							})
						})

						onRowSelected := func() {
							if ic.Drawer && deps.CloseDrawer != nil {
								deps.CloseDrawer()
							}
						}
						emitGroup := func(group prWSGroup, titleFn func() string, emphasize bool, isFirstFn func() bool) {
							ui.Show(func() bool { return len(listSnapMemo.Get().visible.itemsOf(group)) > 0 }, func() {
								buildPRGroupSection(
									r, c, kp, ws, v.Call, isDisposed, onRowSelected,
									group, titleFn, emphasize, isFirstFn,
									listSnapMemo, ic.VibrantOuter, scroll, scrollTopY, reducedFn,
								)
							})
						}
						emitGroup(prGroupWaitingReview, prWSLocFn(locales.Messages.PrGroupWaitingReview), true, func() bool {
							return true
						})
						emitGroup(prGroupAuthored, prWSLocFn(locales.Messages.PrGroupAuthored), false, func() bool {
							return len(listSnapMemo.Get().visible.waitingReview) == 0
						})
						emitGroup(prGroupReviewed, prWSLocFn(locales.Messages.PrGroupReviewed), false, func() bool {
							vis := listSnapMemo.Get().visible
							return len(vis.waitingReview) == 0 && len(vis.authored) == 0
						})
					},
				})
			})
		})
	})
}

func (ws *prWorkspaceState) sampleSideListSnap(query string) *prSideListSnap {
	hasAccts := ws.hasAccounts()
	if !hasAccts {
		return &prSideListSnap{loading: ws.listLoading, firstErr: ws.settingsErr}
	}
	firstErr := prWSFirstNonEmpty(ws.settingsErr, ws.listErr)
	enabled := ws.enabledAccounts()
	if firstErr == "" {
		if ws.filterAccount != "" {
			firstErr = strings.TrimSpace(ws.accountErrors[ws.filterAccount])
		}
		if firstErr == "" {
			for _, a := range enabled {
				if msg := strings.TrimSpace(ws.accountErrors[a.ID]); msg != "" {
					firstErr = msg
					break
				}
			}
		}
		if firstErr == "" {
			for _, msg := range ws.accountErrors {
				if msg != "" {
					firstErr = msg
					break
				}
			}
		}
	}
	vis := ws.visibleGrouped(query)
	return &prSideListSnap{
		hasAccts:     true,
		loading:      ws.listLoading,
		enabledAccts: enabled,
		acctErrs:     ws.accountErrors,
		firstErr:     firstErr,
		visible:      vis,
		totalVisible: vis.total(),
	}
}

func prSideCapsuleAttr(cur theme.Palette, disabled bool) s.Attr {
	parts := []s.Attr{
		s.Radius(cur.RBtn),
		s.Background(cur.Ink.Alpha(theme.Lerp(0.045, 0.06, cur.DarkMix))),
		theme.HoverAttr(cur.Animating),
	}
	if !disabled {
		parts = append(
			parts,
			s.Hover(s.Background(cur.Ink.Alpha(theme.Lerp(0.08, 0.11, cur.DarkMix)))),
			s.Pressed(s.Background(cur.Elevated)),
		)
	}
	return s.Of(parts...)
}

func buildSidebarAddAccountCapsule(
	r ui.Reader[theme.Palette],
	kp string,
	v pluginsurface.View,
	ws *prWorkspaceState,
	isDisposed func() bool,
) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	action.RowSurface(primitive.ClickableBoxSpec{
		Key:     kp + "pr-add-account-btn",
		Label:   prWSLocFn(locales.Messages.PrEmptyAddAccount),
		Tone:    primitive.ToneBare,
		Radius:  primitive.RadiusBtn,
		Height:  32,
		Padding: s.Padding(0, 10),
		ExtraStyle: []s.Attr{
			s.TextColor(ink),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr { return prSideCapsuleAttr(cur, false) }),
			theme.LivePressMotion(),
		},
		OnClick: func() { ws.openHostingSettings(v, isDisposed) },
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				action.AnimatedIconGroup(kp+"pr-add-account-ic", icons.UserPlus, 15, s.Color{})
				ui.Text(prWSLocFn(locales.Messages.PrEmptyAddAccount)).Style(
					s.FontSize(13.5), s.FontWeight(theme.WeightMedium), s.TextColor(ink), s.SingleLine(true),
				)
			})
		},
	})
}

func buildSidebarTopActionRow(
	r ui.Reader[theme.Palette],
	c *ui.Context,
	kp string,
	v pluginsurface.View,
	ws *prWorkspaceState,
	isDisposed func() bool,
) {
	refreshingMemo := ui.NewMemo(func() bool {
		_ = ws.revSig.Get()
		return ws.listLoading
	})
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
					return prSideCapsuleAttr(r.Get(), refreshingMemo.Get())
				}),
				theme.LivePressMotion(),
			},
			OnClick: func() {
				ws.loadList(true, prWSWallNow(c), v.Call, isDisposed)
				ws.loadAccounts(v.Call, isDisposed)
			},
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Show(refreshingMemo.Get, func() {
						ui.Icon(icons.RefreshCw).Style(
							s.Width(14.5), s.Height(14.5), s.TextColor(fgFn), s.NoShrink(true),
						)
					})
					ui.Show(func() bool { return !refreshingMemo.Get() }, func() {
						action.AnimatedIconGroup(kp+"pr-refresh-ic", icons.RefreshCw, 14.5, s.Color{})
					})
					ui.Text(refreshLabelFn).Style(
						s.FontSize(13.5), s.FontWeight(theme.WeightMedium), s.TextColor(fgFn),
						s.SingleLine(true), s.MinWidth(0),
					)
				})
			},
		})

		settingsLbl := prWSLocFn(locales.Messages.SettingsNavHosting)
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
				theme.StyleOf(r, func(cur theme.Palette) s.Attr { return prSideCapsuleAttr(cur, false) }),
				theme.LivePressMotion(),
			},
			OnClick: func() { ws.openHostingSettings(v, isDisposed) },
			Children: func(_ primitive.InteractiveState) {
				action.AnimatedIconGroup(kp+"pr-settings-ic", icons.Settings2, 14.5, s.Color{})
			},
		})
	})
}

func buildSidebarSearchBox(r ui.Reader[theme.Palette], kp string, ws *prWorkspaceState) {
	box := ui.Row().Key(kp+"pr-search-box").Style(
		s.Width(s.Fill), s.Height(30), s.Padding(0, 8), s.Gap(6), s.Align(s.Center),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Radius(cur.RBtn),
				s.Background(cur.Ink.Alpha(theme.Lerp(0.035, 0.08, cur.DarkMix))),
				s.Hover(s.Background(cur.Ink.Alpha(theme.Lerp(0.05, 0.105, cur.DarkMix)))),
				s.FocusWithin(
					s.Background(cur.Ink.Alpha(theme.Lerp(0.06, 0.12, cur.DarkMix))),
					s.BorderWidth(1),
					s.BorderColor(cur.Accent.Alpha(theme.Lerp(0.45, 0.55, cur.DarkMix))),
				),
				theme.HoverAttr(cur.Animating),
			)
		}),
	)
	box.Children(func() {
		ui.Icon(icons.Search).Style(
			s.Width(13.5), s.Height(13.5),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
			s.NoShrink(true),
		)
		inp := ui.TextInputBase(ws.filterQuerySig).
			Placeholder(locales.PrSearchPlaceholder).
			OnTextKey(func(key ui.TextKey) bool {
				if key.Key == ui.KeyEscape && key.Mods == 0 && ws.filterQuerySig.Peek() != "" {
					ws.setFilterQuery("")
					return true
				}
				return false
			})
		inp.Key(kp+"pr-search-input").Label(prWSLocFn(locales.Messages.PrSearchPlaceholder)).Style(
			s.FontSize(12.5), s.Grow(1), s.MinWidth(0),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.TextColor(cur.Ink), s.PlaceholderColor(cur.InkFaint))
			}),
		).ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
		ui.Show(func() bool { return ws.filterQuerySig.Get() != "" }, func() {
			action.IconButton(action.IconSpec{
				Key:        kp + "pr-search-clear",
				Icon:       icons.Close,
				Label:      prWSLocFn(locales.Messages.CommonCancel),
				Tooltip:    prWSLocFn(locales.Messages.CommonCancel),
				Size:       22,
				IconSize:   13,
				ShrinkZero: true,
				OnClick:    func() { ws.setFilterQuery("") },
			})
		})
	})
}

func buildSidebarFilterBar(r ui.Reader[theme.Palette], kp string, ws *prWorkspaceState) {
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
				_ = ws.revSig.Get()
				cur := ws.listFilter
				if cur == "" {
					cur = "all"
				}
				return cur == f.id
			})
			labelFn := prWSLocFn(f.lbl)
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
						cur := r.Get()
						act := activeMemo.Get()
						bg := cur.Ink.Alpha(theme.Lerp(0.025, 0.065, cur.DarkMix))
						if act {
							bg = cur.Ink.Alpha(theme.Lerp(0.08, 0.13, cur.DarkMix))
						}
						return s.Of(
							s.Background(bg),
							s.Hover(s.Background(cur.CardHover)),
							s.Pressed(s.Background(cur.Elevated)),
							theme.HoverAttr(cur.Animating),
						)
					}),
					theme.LivePressMotion(),
				},
				OnClick: func() {
					ws.listFilter = f.id
					ws.bump()
				},
				Children: func(_ primitive.InteractiveState) {
					ui.Text(labelFn).Style(
						s.FontSize(12), s.SingleLine(true), s.MinWidth(0),
						s.Dynamic(func() s.Attr {
							cur := r.Get()
							act := activeMemo.Get()
							fg := cur.InkMuted
							w := theme.WeightRegular
							if act {
								fg = cur.Ink
								w = theme.WeightMedium
							}
							return s.Of(s.FontWeight(w), s.TextColor(fg), s.GroupHover(s.TextColor(cur.Ink)))
						}),
					)
				},
			})
		}
	})
}

func (ws *prWorkspaceState) hasAccounts() bool {
	if ws.accountsKnown {
		return len(ws.accounts) > 0
	}
	if len(ws.items) > 0 {
		return true
	}
	return !prWSIsNoAccountsHint(ws.emptyHint)
}

func (ws *prWorkspaceState) enabledAccounts() []prWSAccountView {
	if ws.accountsKnown {
		out := make([]prWSAccountView, 0, len(ws.accounts))
		for _, a := range ws.accounts {
			if a.Enabled {
				out = append(out, a)
			}
		}
		return out
	}
	seen := map[string]bool{}
	var out []prWSAccountView
	for _, it := range ws.items {
		aid := strings.TrimSpace(it.Meta["accountId"])
		if aid == "" || seen[aid] {
			continue
		}
		seen[aid] = true
		out = append(out, prWSAccountView{
			ID:       aid,
			Platform: strings.TrimSpace(it.Meta["platform"]),
			Label:    strings.TrimSpace(it.Meta["accountLabel"]),
			Enabled:  true,
		})
	}
	return out
}

func (ws *prWorkspaceState) visibleGrouped(query string) prWSGroupedItems {
	grouped := prWSFilterAndGroup(ws.items, prWSFilterOpts{
		accountID: ws.filterAccount,
		platform:  ws.filterPlatform,
		repo:      ws.filterRepo,
		state:     ws.filterState,
		query:     query,
	})
	return prWSFilterGroupedByTab(grouped, ws.listFilter)
}

func (ws *prWorkspaceState) firstVisibleID(query string) string {
	g := ws.visibleGrouped(query)
	if len(g.waitingReview) > 0 {
		return g.waitingReview[0].ID
	}
	if len(g.authored) > 0 {
		return g.authored[0].ID
	}
	if len(g.reviewed) > 0 {
		return g.reviewed[0].ID
	}
	return ""
}
