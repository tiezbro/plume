// model_menu_view.go 渲染模型选择弹层主面板、顶部搜索条与左侧厂商筛选轨（MyGo 1.0 Retained Mode）。
package modelmenu

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type modelMenuOpenMode struct {
	searchable bool
	railed     bool
	notice     string
}

func (a *view) buildModelMenuFor(win *state.WindowScope, ps *state.PaneScope) {
	if win == nil {
		win = a.app.MainWindow()
	}
	if ps == nil && win != nil {
		ps = win.ActivePaneScope()
	}
	if win == nil || ps == nil {
		return
	}
	paneSig := ps.PaneSignals()
	win.WatchOverlaysDomainBridge()
	overlay.PopoverHost(paneSig.ModelMenuOpen.Get, overlay.PopoverHostOptions{}, func() {
		a.buildModelMenuOpenFor(win, ps)
	})
}

func (a *view) effectiveStarredFor(targetSID string) []string {
	starred := a.app.Prefs.StarredModels
	if cwd := a.app.SessionCWD(targetSID); cwd != "" && a.app.ProjectModelOverrideFor != nil {
		if eff := a.app.ProjectModelOverrideFor(cwd); eff.HasFavoriteModels {
			return eff.FavoriteModels
		}
	}
	return starred
}

func resolveEffectiveRailPick(cur state.ModelRailPick, railed, hasStarred bool, houses []kit.ModelBrand) state.ModelRailPick {
	pick := cur
	if pick == "" || !railed {
		return state.RailPickAll
	}
	if pick == state.RailPickFavourites {
		if !hasStarred {
			return state.RailPickAll
		}
		return pick
	}
	if pick == state.RailPickAll {
		return pick
	}
	for _, h := range houses {
		if state.ModelRailPick(h) == pick {
			return pick
		}
	}
	return state.RailPickAll
}

func (a *view) buildModelMenuOpenFor(win *state.WindowScope, ps *state.PaneScope) {
	c := ui.Current()
	pal := theme.Reader()
	palRed := theme.ReducedOf(pal)
	readRed := func() bool { return a.app.ReduceMotion() || palRed() }
	readMsgs := func() locales.Messages { return locales.In(c.Locale()) }
	targetPane := ps.Pane
	if targetPane == nil {
		targetPane = win.AnchorPane()
	}
	targetSID := a.paneSessionID(targetPane)
	scroll := kit.EnsureScroll(&ps.ModelMenu.Scroll)

	paneSig := ps.PaneSignals()
	querySig := paneSig.ModelMenuQuery
	pickSig := paneSig.ModelMenuPick
	activeSig := paneSig.ModelMenuActive
	keyedSig := paneSig.ModelMenuKeyed
	collapseRev := ui.NewSignal(0)
	pointerGate := overlay.NewPointerHoverGate()

	type scopeBundle struct {
		scope   modelMenuScope
		cache   *state.ModelMenuCache
		lock    sessionEngineLock
		starred []string
	}
	bundleMemo := ui.NewMemoFunc(func() scopeBundle {
		_ = paneSig.ModelMenuCatalogRev.Get()
		_ = a.app.Signals.Watch(kit.DomainComposer)
		cache := a.ensureModelMenuCacheFor(ps)
		starred := a.effectiveStarredFor(targetSID)
		lock := a.sessionEngineLockFor(targetSID)
		return scopeBundle{
			scope:   a.scopeModelMenuForLock(cache, lock, starred),
			cache:   cache,
			lock:    lock,
			starred: starred,
		}
	}, nil)

	modeMemo := ui.NewMemo(func() modelMenuOpenMode {
		b := bundleMemo.Get()
		searchable := b.scope.allowedCount >= modelMenuSearchFrom
		railed := searchable && len(b.scope.houses) >= 2
		return modelMenuOpenMode{
			searchable: searchable,
			railed:     railed,
			notice:     modelMenuLockNotice(readMsgs(), b.lock, b.scope.hiddenCount),
		}
	})

	ui.DynamicOn(modeMemo.Get, func(mode modelMenuOpenMode) {
		a.buildModelMenuCard(
			ps, paneSig, pal, readRed, readMsgs, mode, targetPane, scroll,
			querySig, pickSig, activeSig, keyedSig, collapseRev, pointerGate,
			func() (modelMenuScope, *state.ModelMenuCache, []string) {
				b := bundleMemo.Get()
				return b.scope, b.cache, b.starred
			},
		)
	})
}

func (a *view) buildModelMenuCard(
	ps *state.PaneScope,
	paneSig *state.PaneReactiveSignals,
	pal ui.Reader[theme.Palette],
	readRed func() bool,
	readMsgs func() locales.Messages,
	mode modelMenuOpenMode,
	targetPane *state.ChatPane,
	scroll *ui.ScrollState,
	querySig *ui.Signal[string],
	pickSig *ui.Signal[state.ModelRailPick],
	activeSig *ui.Signal[int],
	keyedSig *ui.Signal[bool],
	collapseRev *ui.Signal[int],
	pointerGate *overlay.PointerHoverGate,
	readBundle func() (modelMenuScope, *state.ModelMenuCache, []string),
) {
	effectivePickMemo := ui.NewMemo(func() state.ModelRailPick {
		scope, _, _ := readBundle()
		return resolveEffectiveRailPick(pickSig.Get(), mode.railed, len(scope.allFavs) > 0, scope.houses)
	})
	pickSel := ui.NewSelector(effectivePickMemo)

	housesMemo := ui.NewMemoFunc(func() []kit.ModelBrand {
		scope, _, _ := readBundle()
		return scope.houses
	}, slices.Equal)
	hasStarredMemo := ui.NewMemo(func() bool {
		scope, _, _ := readBundle()
		return len(scope.allFavs) > 0
	})

	snapMemo := ui.NewMemoFunc(func() menuSnapshot {
		m := readMsgs()
		scope, cache, starred := readBundle()
		pick := effectivePickMemo.Get()
		query := querySig.Get()
		_ = collapseRev.Get()

		baseGroups := scope.groups
		if pick != state.RailPickAll && pick != state.RailPickFavourites {
			baseGroups = scope.byHouse[kit.ModelBrand(pick)]
		}
		shown := a.filterModelGroupsFor(ps, baseGroups, query)
		var sections []modelMenuSection
		if pick == state.RailPickFavourites {
			favs := scope.allFavs
			if query != "" {
				favs = a.favouriteIndices(shown, starred)
			}
			if len(favs) > 0 {
				sections = append(sections, modelMenuSection{key: "__favourites__", title: m.ModelMenuFavorites(), models: favs, foldable: false})
			}
		} else {
			if query == "" && pick == state.RailPickAll && len(scope.allFavs) > 0 {
				sections = append(sections, modelMenuSection{key: "__favourites__", title: m.ModelMenuFavorites(), models: scope.allFavs, foldable: false})
			}
			for _, g := range shown {
				sections = append(sections, modelMenuSection{key: g.Provider, title: g.Provider, models: g.Models, foldable: true})
			}
		}
		opened := func(sec modelMenuSection) bool {
			return !sec.foldable || query != "" || !ps.ModelMenu.Collapsed[sec.key]
		}
		return menuSnapshot{
			sections:    sections,
			layout:      buildModelMenuLayout(sections, opened),
			selectedIdx: a.modelIndexForPane(targetPane),
			clashes:     cache.Clashes,
			query:       query,
		}
	}, nil)

	activeMemo := ui.NewMemo(func() int {
		return clampModelMenuActive(activeSig.Get(), len(snapMemo.Get().layout.reachable))
	})
	activeSel := ui.NewSelector(activeMemo)

	var cardEl ui.Element
	currentViewH := func() float32 {
		if cardEl.Valid() {
			return modelMenuViewportHeight(cardEl.Bounds().H, mode.searchable)
		}
		return modelMenuViewportHeight(0, mode.searchable)
	}

	setActive := func(next int, keyed bool) {
		ps.ModelMenu.Active = next
		ps.ModelMenu.Keyed = keyed
		activeSig.Set(next)
		keyedSig.Set(keyed)
	}
	resetList := func() {
		ps.ModelMenu.PrevQuery = ps.ModelMenu.Query
		pointerGate.LockKeyboard()
		setActive(0, false)
		scroll.ScrollTo(0, 0)
	}
	moveActive := func(delta int) {
		snap := snapMemo.Peek()
		n := len(snap.layout.reachable)
		if n == 0 {
			return
		}
		cur := clampModelMenuActive(activeSig.Peek(), n)
		next := (cur + delta + n) % n
		pointerGate.LockKeyboard()
		setActive(next, true)
		a.scrollModelMenuActiveIntoView(ps, snap.layout, currentViewH())
	}
	chooseModel := func(modelIndex int) {
		a.chooseModelForPane(targetPane, modelIndex)
		a.closeModelMenuFor(ps)
	}
	commitActive := func() {
		snap := snapMemo.Peek()
		cur := clampModelMenuActive(activeSig.Peek(), len(snap.layout.reachable))
		if cur >= 0 && cur < len(snap.layout.reachable) {
			chooseModel(snap.layout.reachable[cur])
		}
	}

	menuW := modelMenuWideWidth
	if mode.railed {
		menuW = modelMenuRailWidth
	}
	rc := &menuRenderCtx{
		a: a, ps: ps, paneSig: paneSig, pal: pal, readRed: readRed, readMsgs: readMsgs, targetPane: targetPane,
		searchable: mode.searchable,
		querySig:   querySig, keyedSig: keyedSig, collapseRev: collapseRev,
		snapMemo: snapMemo, activeSel: activeSel,
		pointerGate: pointerGate,
		onRowHover: func(flatIdx int) {
			if activeSig.Peek() != flatIdx || keyedSig.Peek() {
				setActive(flatIdx, false)
			}
		},
		chooseModel: chooseModel,
	}

	initMsgs := ui.Untrack(readMsgs)
	anchorBtn := ps.AnchorButtonHandle(func(cp *state.ChatPane) ui.Element { return cp.ModelBtnHandle })
	spec := overlay.PopoverSpec{
		Key:          ps.ScopedOverlayKey("model-menu"),
		Anchor:       anchorBtn,
		Column:       ps.PaneHandle(),
		Placement:    overlay.PlacementTop,
		Align:        overlay.AlignStart,
		Width:        menuW,
		Role:         ui.RoleMenu,
		Label:        func() string { return initMsgs.ModelMenuTitle() },
		ScrollState:  scroll,
		HandleEscape: true,
		OnClose:      func() { a.closeModelMenuFor(ps) },
	}
	if ui.Untrack(readRed) {
		spec.MotionPreset = overlay.MotionInstant
	}
	if mode.searchable {
		spec.Height = modelMenuMaxHeight
		spec.Header = func() {
			a.buildModelMenuSearch(ps, pal, readMsgs, querySig, resetList, moveActive, commitActive)
		}
	} else {
		spec.MaxHeight = modelMenuMaxHeight
	}
	if mode.railed {
		spec.Aside = func() {
			a.buildModelRail(ps, pal, readMsgs, housesMemo, hasStarredMemo, pickSel, pickSig, resetList)
		}
	}
	if mode.notice != "" {
		spec.Footer = func() { buildModelMenuLockFooter(pal, mode.notice) }
	}

	spec.OnCard = func(card ui.Element) {
		cardEl = card
		card.OnPointerMove(func(px, py float32) {
			pointerGate.ObserveMove(card, px, py)
		})
		card.OverlayShortcut(0, ui.KeyEscape, func() {
			if querySig.Peek() != "" {
				ps.ModelMenu.Query = ""
				querySig.Set("")
				resetList()
				return
			}
			a.closeModelMenuFor(ps)
		})
		card.OverlayShortcut(0, ui.KeyDown, func() { moveActive(1) })
		card.OverlayShortcut(0, ui.KeyUp, func() { moveActive(-1) })
		card.OverlayShortcut(0, ui.KeyEnter, commitActive)
		if !mode.searchable {
			digitKeys := [...]ui.Key{ui.Key1, ui.Key2, ui.Key3, ui.Key4}
			for idx, dk := range digitKeys {
				slot := idx
				card.OverlayShortcut(0, dk, func() {
					if querySig.Peek() != "" {
						return
					}
					reach := snapMemo.Peek().layout.reachable
					if slot < len(reach) {
						chooseModel(reach[slot])
					}
				})
			}
		}
	}

	spec.Body = func(card ui.Element) {
		cardSize := card.Size()
		windowMemo := ui.NewMemoFunc(func() visibleMenuWindow {
			snap := snapMemo.Get()
			viewH := modelMenuViewportHeight(cardSize.Get().Height, mode.searchable)
			return buildVisibleMenuWindow(a, ps, snap, mode.searchable, scroll.Y(), viewH)
		}, sameVisibleMenuWindow)
		rc.windowMemo = windowMemo
		rowRefsMemo := ui.NewMemoFunc(func() []visibleRowRef {
			return windowMemo.Get().refs
		}, slices.Equal)

		ui.Show(func() bool {
			_ = paneSig.ModelMenuCatalogRev.Get()
			return len(a.app.Models) == 0
		}, func() {
			overlay.MenuItem(overlay.MenuItemSpec{
				Key: "model-menu-add-provider", Icon: icons.Plus, Title: ui.Untrack(readMsgs).ModelSettingsAddProvider(),
				OnClick: func() {
					a.closeModelMenuFor(ps)
					a.host.OpenProviderSettings()
				},
			})
		}, func() {
			ui.Show(func() bool { return len(snapMemo.Get().sections) == 0 }, func() {
				overlay.MenuEmpty(func() string { return readMsgs().ModelMenuEmpty() })
			}, func() {
				ui.Box().Key("model-vspacer-top").Style(
					s.Width(s.Fill),
					s.Height(func() s.Length { return s.Px(windowMemo.Get().topSpacer) }),
				)
				ui.For(rowRefsMemo, func(ref visibleRowRef) string { return ref.key }, func(ref visibleRowRef) {
					if ref.isHead {
						buildModelSectionHead(rc, ref)
					} else {
						buildModelMenuRow(rc, ref)
					}
				})
				ui.Box().Key("model-vspacer-bot").Style(
					s.Width(s.Fill),
					s.Height(func() s.Length { return s.Px(windowMemo.Get().bottomSpacer) }),
				)
			})
		})
	}
	overlay.Popover(spec)
}
