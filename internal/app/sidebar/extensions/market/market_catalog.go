// market_catalog.go 渲染 Electron 风格在线市场目录卡片（1/2/3 列网格、右上角 +/安装/已安装状态、
// 2 行截断说明与贴底作者/技能数/货架元信息）以及分货架与窗口化平铺网格视图。
package market

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateext "plume/internal/app/state/extensions"
	coremarket "plume/internal/core/commands/market"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// CatalogCallbacks 聚合市场目录列表卡片触发的打开详情、一键安装与 1.0 响应式读源。
type CatalogCallbacks struct {
	OnOpenDetail  func(entry coremarket.Entry)
	OnInstall     func(entry coremarket.Entry)
	OnBrowseAll   func()
	PluginSources func() []coremarket.ResolvedPluginSource
	PluginMeta    func() map[string]stateext.InstalledPluginMeta

	// 可选 1.0 响应式读源：非空时优先于参数使用。
	EntriesFunc    func() []coremarket.Entry
	ColsFunc       func() int
	QueryFunc      func() string
	CanLoadCatalog bool
}

// CountOutdatedEntries 统计目录快照中存在可用更新的已安装条目数量。
func CountOutdatedEntries(snap coremarket.CatalogSnapshot) int {
	return CountOutdatedEntriesForSources(snap, nil)
}

// BuildCatalogView 根据当前分类（插件按货架分节；技能/连接器窗口化平铺网格）响应式渲染市场目录。
func BuildCatalogView(
	st *stateext.HubState,
	tab stateext.HubTab, cols int, entries []coremarket.Entry, query string,
	otherLabel string, cb CatalogCallbacks,
) {
	if st == nil {
		return
	}
	r := theme.Reader()
	sig, _ := AcquireHubSignals(st)
	filterSig := sig.FilterSignal(tab)
	querySig := sig.QuerySignal(tab)

	readCols := func() int {
		if cb.ColsFunc != nil {
			if c := cb.ColsFunc(); c > 0 {
				return c
			}
		}
		if cols > 0 {
			return cols
		}
		return GridColsForWidth(sig.ViewWidth.Get() - 48)
	}
	readEntries := func() []coremarket.Entry {
		if cb.EntriesFunc != nil {
			return cb.EntriesFunc()
		}
		return entries
	}
	readQuery := func() string {
		if cb.QueryFunc != nil {
			return cb.QueryFunc()
		}
		if q := querySig.Get(); q != "" || query == "" {
			return q
		}
		return query
	}

	isCatalogLoading := func() bool {
		_ = sig.Rev.Get()
		snap := st.Market.Catalog
		allEntries := readEntries()
		if snap.Loaded || len(allEntries) > 0 {
			return false
		}
		return st.Market.CatalogLoading || (cb.CanLoadCatalog && strings.TrimSpace(snap.CatalogError) == "")
	}

	type catalogLayoutKey struct {
		mode       uint8 // 1=empty, 2=shelves, 3=flat
		cols       int
		filter     string
		query      string
		entriesKey string
	}
	var cachedFiltered []coremarket.Entry
	layoutMemo := ui.NewMemo(func() catalogLayoutKey {
		_ = sig.Rev.Get()
		filter := filterSig.Get()
		q := readQuery()
		curCols := readCols()
		allEntries := readEntries()
		filtered := filterCatalogEntries(allEntries, filter, q)
		cachedFiltered = filtered
		if len(filtered) == 0 {
			return catalogLayoutKey{mode: 1, query: strings.TrimSpace(q)}
		}
		var b strings.Builder
		for i, e := range filtered {
			if i > 0 {
				b.WriteByte('\x00')
			}
			b.WriteString(e.ID)
			b.WriteByte('@')
			b.WriteString(e.Version)
		}
		mode := uint8(3)
		if tab == stateext.TabPlugins && filter == stateext.FilterAll {
			// 仅当单分类或各货架平均至少 2 张卡时按货架分节；稀疏多货架单卡自动平铺画廊网格，消除右半屏大面积空洞。
			shelves := coremarket.Shelves(filtered)
			if len(shelves) == 1 || len(filtered) >= len(shelves)*2 {
				mode = 2
			}
		}
		return catalogLayoutKey{mode: mode, cols: curCols, filter: filter, entriesKey: b.String()}
	})

	ui.Column().Key("market-catalog-root-" + string(tab)).Style(s.Width(s.Fill)).Children(func() {
		ui.DynamicOn(func() string {
			_ = sig.Rev.Get()
			return strings.TrimSpace(st.Market.Catalog.CatalogError)
		}, func(errMsg string) {
			if errMsg == "" {
				return
			}
			ui.Box().Key("market-catalog-err-wrap").Style(s.Width(s.Fill), s.Padding(theme.Space12, 0, 0, 0)).Children(func() {
				feedback.Banner(feedback.BannerSpec{
					Key:    "market-catalog-err",
					Tone:   feedback.BannerWarning,
					Icon:   icons.TriangleAlert,
					Detail: func() string { return locales.ExtMarketOfflineCached(errMsg) },
				})
			})
		})

		feedback.SkeletonCrossFade(feedback.SkeletonCrossFadeSpec{
			Key:     "market-catalog-cf-" + string(tab),
			Loading: isCatalogLoading,
			Skeleton: func() {
				ui.Box().Key("market-catalog-loading").Style(s.Width(s.Fill), s.Padding(theme.Space20, 0, 0, 0)).Children(func() {
					ui.DynamicOn(readCols, func(skCols int) {
						BuildGallerySkeletonGrid("market-catalog-sk-"+string(tab), skCols, 6)
					})
				})
			},
			Content: func() {
				ui.DynamicOn(layoutMemo.Get, func(lk catalogLayoutKey) {
					if lk.mode == 1 {
						titleFn := locales.ExtMarketEmptyCategoryTitle
						subFn := locales.ExtMarketEmptyCategorySubtitle
						if lk.query != "" {
							q := lk.query
							titleFn = locales.ExtMarketNoMatchTitle
							subFn = func() string { return locales.ExtMarketNoMatchQuery(q) }
						}
						ui.Box().Key("market-catalog-empty-wrap").Style(s.Width(s.Fill), s.Padding(theme.Space20, 0, 0, 0)).Children(func() {
							feedback.EmptyState(feedback.EmptySpec{
								Key:      "market-catalog-empty",
								Icon:     icons.Store,
								Title:    titleFn,
								Subtitle: subFn,
							})
						})
						return
					}

					filtered := append([]coremarket.Entry(nil), cachedFiltered...)
					renderCard := func(item coremarket.Entry) {
						buildCatalogCardLive(r, st, sig, item, otherLabel, cb)
					}
					if lk.mode == 2 {
						shelves := coremarket.Shelves(filtered)
						ui.Column().Key("market-plugin-shelves").Style(s.Width(s.Fill), s.Gap(theme.Space24), s.Padding(theme.Space20, 0, 0, 0)).Children(func() {
							for _, shelf := range shelves {
								shelfCat := shelf.Category
								titleFn := func() string {
									if shelfCat == coremarket.UnfiledCategory {
										if otherLabel != "" {
											return otherLabel
										}
										return locales.ExtFilterOther()
									}
									return shelfCat
								}
								items := shelf.Entries
								ui.Column().Key("market-shelf-" + shelfCat).Style(s.Width(s.Fill)).Children(func() {
									BuildShelfHeader("market-shelf-hd-"+shelfCat, titleFn, len(items), "", false, nil)
									BuildCardGrid("market-shelf-grid-"+shelfCat, lk.cols, len(items), func(idx int) {
										renderCard(items[idx])
									})
								})
							}
						})
						return
					}

					ui.Box().Key("market-flat-grid-wrap").Style(s.Width(s.Fill), s.Padding(theme.Space20, 0, 0, 0)).Children(func() {
						colsVal, countVal := lk.cols, len(filtered)
						rowH := defaultMarketGridRowH
						if tab != stateext.TabSkills {
							rowH = ArcGalleryCardH
						}
						BuildCardGridWindowed(CardGridWindowSpec{
							Key:            "market-flat-grid-" + string(tab) + "-" + lk.filter,
							Cols:           func() int { return colsVal },
							Count:          func() int { return countVal },
							ScrollState:    st.HubScrollState(),
							ViewHeight:     func() float32 { return sig.ScrollViewH.Get() },
							ContentTopFunc: func() (float32, bool) { return sig.ScrollContentTop.Get(), sig.ScrollContentReady.Get() },
							RowHeight:      rowH,
							Render:         func(idx int) { renderCard(filtered[idx]) },
						})
					})
				})
			},
		})
	})
}

func filterCatalogEntries(entries []coremarket.Entry, filter, query string) []coremarket.Entry {
	filtered := make([]coremarket.Entry, 0, len(entries))
	for _, e := range entries {
		if filter != stateext.FilterAll && filter != stateext.FilterInstalled && e.EffectiveCategory() != filter {
			continue
		}
		if !coremarket.MatchesQuery(e, query) {
			continue
		}
		filtered = append(filtered, e)
	}
	return filtered
}

// BuildCatalogCard 绘制单张市场目录卡片（40×40 真实 PNG Logo 或官方高清图、单行标题、动作按钮、2 行截断说明与贴底元信息）。
func BuildCatalogCard(
	entry coremarket.Entry,
	snap coremarket.CatalogSnapshot, logo *ui.Bitmap, busyID string, otherLabel string, cb CatalogCallbacks,
) {
	r := theme.Reader()
	var sources []coremarket.ResolvedPluginSource
	if cb.PluginSources != nil {
		sources = cb.PluginSources()
	}
	var meta map[string]stateext.InstalledPluginMeta
	if cb.PluginMeta != nil {
		meta = cb.PluginMeta()
	}
	itemState := ResolveCatalogItemState(snap, entry, sources, meta)
	if entry.Kind != coremarket.KindSkill {
		isBusy := busyID == entry.ID
		buildArcGalleryCatalogCard(r, entry, func() {
			BuildGalleryIcon(entry.ID, entry.Name, logo, nil, nil)
		}, otherLabel, cb, func() (CatalogItemState, bool) {
			return itemState, isBusy
		})
		return
	}
	buildCatalogCardFrame(r, entry, func() {
		BuildEntryIcon(entry.ID, entry.Name, logo, nil, 40, r.Peek().RBtn, false)
	}, otherLabel, cb, func() {
		buildCatalogCardAction(r, entry, itemState, busyID == entry.ID, cb.OnInstall, cb.OnOpenDetail)
	})
}

func buildCatalogCardLive(
	r ui.Reader[theme.Palette], st *stateext.HubState, sig *HubSignals,
	entry coremarket.Entry, otherLabel string, cb CatalogCallbacks,
) {
	readState := func() (CatalogItemState, bool) {
		_ = sig.Rev.Get()
		var sources []coremarket.ResolvedPluginSource
		if cb.PluginSources != nil {
			sources = cb.PluginSources()
		}
		var meta map[string]stateext.InstalledPluginMeta
		if cb.PluginMeta != nil {
			meta = cb.PluginMeta()
		}
		return ResolveCatalogItemState(st.Market.Catalog, entry, sources, meta), st.Market.BusyEntryID == entry.ID
	}
	if entry.Kind != coremarket.KindSkill {
		buildArcGalleryCatalogCard(r, entry, func() {
			BuildLiveGalleryIcon(st, sig, entry.ID, entry.Name, "", entry.IconURL, nil)
		}, otherLabel, cb, readState)
		return
	}
	type cardActionKey struct {
		st   CatalogItemState
		busy bool
	}
	buildCatalogCardFrame(r, entry, func() {
		BuildLiveEntryIcon(st, sig, entry.ID, entry.Name, "", entry.IconURL, 40, r.Peek().RBtn, nil)
	}, otherLabel, cb, func() {
		ui.DynamicOn(func() cardActionKey {
			itemSt, busy := readState()
			return cardActionKey{st: itemSt, busy: busy}
		}, func(ak cardActionKey) {
			buildCatalogCardAction(r, entry, ak.st, ak.busy, cb.OnInstall, cb.OnOpenDetail)
		})
	})
}

func buildCatalogCardFrame(
	r ui.Reader[theme.Palette], item coremarket.Entry,
	renderIcon func(), otherLabel string, cb CatalogCallbacks, renderAction func(),
) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	card := ui.Row().Key("market-card-"+item.ID).Style(
		s.Width(s.Fill), s.Height(defaultMarketGridRowH),
		s.Padding(theme.Space12, theme.Space12+2), s.Gap(theme.Space12),
		s.Radius(func() float32 { return r.Get().RCard }), s.Align(s.Start),
		CardInteractiveStyle(false),
	)
	card.Children(func() {
		if renderIcon != nil {
			renderIcon()
		}
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Gap(theme.Space4)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8), s.MinHeight(26)).Children(func() {
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:        "market-card-open-" + item.ID,
					Label:      func() string { return item.Name },
					Tone:       primitive.ToneBare,
					ExtraStyle: []s.Attr{s.Grow(1), s.MinWidth(0)},
					OnClick: func() {
						if cb.OnOpenDetail != nil {
							cb.OnOpenDetail(item)
						}
					},
					Children: func(_ primitive.InteractiveState) {
						ui.Text(item.Name).Style(s.FontSize(marketFontLabel), s.FontWeight(theme.WeightMedium), s.TextColor(ink), s.SingleLine(true), s.Width(s.Fill))
					},
				})
				renderAction()
			})
			rawDesc := strings.TrimSpace(item.Description)
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:       "market-card-desc-" + item.ID,
				Label:     func() string { return item.Name },
				Tone:      primitive.ToneBare,
				FillWidth: true,
				Align:     s.Stretch,
				OnClick: func() {
					if cb.OnOpenDetail != nil {
						cb.OnOpenDetail(item)
					}
				},
				Children: func(_ primitive.InteractiveState) {
					descStyle := []s.Attr{s.FontSize(marketFontDetail), s.LineHeight(1.48), s.TextColor(inkMuted), s.MaxLines(2), s.Width(s.Fill)}
					if rawDesc != "" {
						ui.Text(rawDesc).Style(descStyle...)
					} else {
						ui.Text(locales.ExtMarketNoDescription).Style(descStyle...)
					}
				},
			})
			ui.Spacer().Style(s.MinHeight(theme.Space4))
			buildCatalogCardFooter(r, item, otherLabel)
		})
	})
}

func buildCatalogCardAction(
	r ui.Reader[theme.Palette], item coremarket.Entry,
	st CatalogItemState, busy bool,
	onInstall func(coremarket.Entry), onOpen func(coremarket.Entry),
) {
	if !st.Installed {
		if !item.CanDirectInstall() {
			action.Button(action.ButtonSpec{
				Key:   "market-card-view-" + item.ID,
				Label: locales.ExtMarketActionView,
				Tone:  action.ToneOutline,
				Size:  action.SizeSM,
				OnClick: func() {
					if onOpen != nil {
						onOpen(item)
					}
				},
			})
			return
		}
		if item.Kind == coremarket.KindSkill {
			itemName := item.Name
			action.IconButton(action.IconSpec{
				Key:      "market-card-plus-" + item.ID,
				Icon:     icons.Plus,
				Label:    func() string { return locales.ExtMarketInstallNamed(itemName) },
				Tooltip:  locales.ExtMarketActionInstall,
				Size:     theme.HeightSM,
				IconSize: 13.5,
				Radius:   r.Peek().RSM,
				Tone:     action.IconToneSubtle,
				Disabled: func() bool { return busy },
				OnClick: func() {
					if onInstall != nil {
						onInstall(item)
					}
				},
			})
			return
		}
		lblFn := locales.ExtMarketActionInstall
		if busy {
			lblFn = locales.ExtMarketInstalling
		}
		action.Button(action.ButtonSpec{
			Key:      "market-card-install-" + item.ID,
			Label:    lblFn,
			Tone:     action.ToneOutline,
			Size:     action.SizeSM,
			Disabled: func() bool { return busy },
			OnClick: func() {
				if onInstall != nil {
					onInstall(item)
				}
			},
		})
		return
	}

	if st.CanUpdate {
		lblFn := locales.ExtMarketActionUpdate
		if busy {
			lblFn = locales.ExtMarketUpdating
		}
		action.Button(action.ButtonSpec{
			Key:      "market-card-update-" + item.ID,
			Label:    lblFn,
			Tone:     action.ToneAccent,
			Size:     action.SizeSM,
			Disabled: func() bool { return busy },
			OnClick: func() {
				if onInstall != nil {
					onInstall(item)
				}
			},
		})
		return
	}
	statusText := func(txtFn func() string, colFn func(theme.Palette) s.Color) {
		ui.Row().Style(s.Align(s.Center), s.NoShrink(true), s.Height(theme.HeightSM)).Children(func() {
			ui.Text(txtFn).Style(s.FontSize(marketFontCaption), s.TextColor(theme.ColorOf(r, colFn)), s.SingleLine(true))
		})
	}
	if st.Failed {
		statusText(locales.ExtMarketStatusLoadFailed, func(cur theme.Palette) s.Color { return cur.Danger })
		return
	}
	if st.Disabled {
		statusText(locales.ExtMarketStatusDisabled, func(cur theme.Palette) s.Color { return cur.InkFaint })
		return
	}
	if hasCatalogOriginBadge(st.Origin) {
		origin := st.Origin
		tone, outlined := display.BadgeInfo, false
		if origin == coremarket.OriginBuiltin {
			tone, outlined = display.BadgeNeutral, true
		}
		ui.Row().Style(s.Align(s.Center), s.NoShrink(true), s.Height(theme.HeightSM)).Children(func() {
			display.Badge(display.BadgeSpec{
				Text:     func() string { return CatalogOriginLabel(origin) },
				Tone:     tone,
				Outlined: outlined,
				FontSize: theme.FontCaption,
			})
		})
		return
	}
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space4), s.NoShrink(true), s.Height(theme.HeightSM)).Children(func() {
		ui.Icon(icons.Check).Style(s.Width(11), s.Height(11), s.TextColor(inkFaint), s.NoShrink(true))
		ui.Text(locales.ExtFilterInstalled).Style(s.FontSize(marketFontCaption), s.TextColor(inkFaint), s.SingleLine(true))
	})
}
