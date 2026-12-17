// toolbar.go 实现 Chrome Modern 风格内置浏览器常驻顶部工具栏：
// 38px 极简无底线容器、圆形导航按钮、无硬边框柔雾胶囊地址栏（内嵌 Favicon/edgefade/收藏星标）、
// 2dp 底部内缘零遮挡加载进度条与窄面板「更多」收纳入口（零整页重建、Tooltip 身份稳定）。
package browser

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/edgefade"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

// browserToolbarCompactThreshold 低于该宽度的窄面板自动收纳次级开发按钮到「更多」菜单，避免工具栏裁切。
const browserToolbarCompactThreshold float32 = 380

// browserOmniboxBg 返回 Chrome Modern 风格无硬边框柔和胶囊地址栏底色（明暗主题自适应）。
func browserOmniboxBg(cur theme.Palette) s.Color {
	if cur.DarkMix > 0.5 {
		return cur.CardHover
	}
	return cur.Shell.MixOklab(cur.Ink, 0.048)
}

func (st *browserPanelState) buildToolbar(stateMemo *ui.Memo[*browserPanelSnap]) {
	r := st.r
	initSnap := stateMemo.Peek()
	autoFocus := st.addrFocused && initSnap.activeTab != nil
	if autoFocus {
		st.addrFocused = false
	}
	// 若切会话/重挂载时缓存草稿滞留旧网址且用户未在待建空白页输入，异步与当前激活页真实 URL 对齐（避开 build 期写信号）。
	if initSnap.curURL != "" && !st.pendingNewTab && st.addrDraftSig.Peek() != initSnap.curURL {
		targetURL := initSnap.curURL
		st.postUI(func() {
			focused := st.addrEl != nil && st.addrEl.Valid() && ui.Untrack(st.addrEl.Focused)
			if !focused && !st.pendingNewTab && !st.addrDirty && stateMemo.Peek().curURL == targetURL {
				st.lastSyncedURL = targetURL
				st.addrDraftSig.Set(targetURL)
			}
		})
	}

	// 新建空白标签（+ / ⌘T）通过 focusRev + c.Post 异步聚焦常驻地址栏，避免同步重建或踢焦。
	firstFocus := true
	ui.Watch(st.focusRev.Get, func(_, _ uint64) {
		if firstFocus {
			firstFocus = false
			return
		}
		if !st.addrFocused || stateMemo.Peek().activeTab == nil {
			return
		}
		st.addrFocused = false
		st.postUI(func() {
			if st.addrEl != nil && st.addrEl.Valid() {
				st.addrEl.Focus()
			}
		})
	})

	loadingMemo := ui.NewMemo(func() bool { return stateMemo.Get().loading })
	// 锁态按当前正在查看的标签页精确生效：自由标签保持完全可用，被 Agent 操控的标签进入保护态。
	lockedMemo := ui.NewMemo(func() bool {
		snap := stateMemo.Get()
		return snap.activeTabLock.Locked || (snap.activeTab == nil && snap.agentLock.Locked)
	})
	noTabFn := func() bool { return stateMemo.Get().activeTab == nil }
	noURLFn := func() bool { return stateMemo.Get().curURL == "" }
	navDisabledFn := func() bool { return noTabFn() || lockedMemo.Get() }
	urlActionDisabledFn := func() bool { return noURLFn() || lockedMemo.Get() }
	bookmarkedMemo := ui.NewMemo(func() bool {
		_ = st.bookmarkRev.Get()
		u := stateMemo.Get().curURL
		return u != "" && panelHasBookmark(st.bookmarks, u)
	})
	vpOpenMemo := ui.NewMemo(func() bool {
		_ = st.overlayRev.Get()
		return st.viewportMenuOpen && stateMemo.Get().activeTab != nil && !lockedMemo.Get()
	})
	inspectActiveMemo := ui.NewMemo(func() bool {
		_ = st.inspectRev.Get()
		return st.surfaceState.InspectActive && !lockedMemo.Get()
	})

	// 当前激活标签切换或页面发生导航时，只要用户未在地址栏聚焦编辑，就自动同步最新 URL 防旧址滞留。
	type addrSyncKey struct {
		tabID string
		url   string
	}
	firstAddrSync := true
	ui.Watch(func() addrSyncKey {
		snap := stateMemo.Get()
		tid := ""
		if snap.activeTab != nil {
			tid = snap.activeTab.ID
		}
		return addrSyncKey{tabID: tid, url: snap.curURL}
	}, func(next, prev addrSyncKey) {
		if firstAddrSync {
			firstAddrSync = false
			return
		}
		tabChanged := next.tabID != prev.tabID
		if tabChanged && !st.pendingNewTab {
			st.addrDirty = false
			st.awaitingNavSync = false
		}
		focused := st.addrEl != nil && st.addrEl.Valid() && ui.Untrack(st.addrEl.Focused)
		allowNavSync := st.awaitingNavSync && !st.addrDirty && !st.pendingNewTab &&
			(next.tabID != st.lastSyncedTabID || next.url != st.lastSyncedURL)
		if (!focused || allowNavSync) && !st.addrDirty && !st.pendingNewTab && next.url != "" {
			st.lastSyncedTabID = next.tabID
			st.lastSyncedURL = next.url
			st.awaitingNavSync = false
			if st.addrDraftSig.Peek() != next.url {
				st.addrDraftSig.Set(next.url)
			}
		}
	})

	// 当前查看标签处于 Agent 锁定态时，自动把地址栏同步为当前操作页地址并收起冲突浮层。
	firstLockSync := true
	ui.Watch(func() string {
		snap := stateMemo.Get()
		if !snap.activeTabLock.Locked {
			return ""
		}
		return snap.curURL
	}, func(cur, _ string) {
		if firstLockSync {
			firstLockSync = false
			return
		}
		if cur != "" {
			st.addrDirty = false
			st.pendingNewTab = false
			st.lastSyncedURL = cur
			if st.addrDraftSig.Peek() != cur {
				st.addrDraftSig.Set(cur)
			}
		}
		if !stateMemo.Peek().activeTabLock.Locked {
			return
		}
		if st.viewportMenuOpen || st.moreMenuOpen {
			st.viewportMenuOpen = false
			st.moreMenuOpen = false
			st.bumpOverlay()
		}
		if st.surfaceState.InspectActive || st.surfaceState.Inspect != nil {
			st.surfaceState.InspectActive = false
			st.surfaceState.Inspect = nil
			st.bumpInspect()
			st.sendAction("toggle_inspect", "", "", map[string]string{"active": "false"}, false, nil)
		}
	})

	// Chrome Modern 极简工具栏：与顶部标签区自然过渡、去掉多余横分隔线，仅用干净留白与柔雾胶囊区分层次。
	tb := ui.Row().Key(st.kp+"-toolbar").Style(
		s.Width(s.Fill), s.Height(38), s.NoShrink(true),
		s.Padding(0, theme.Space8), s.Gap(theme.Space4), s.Align(s.Center),
		s.Background(panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
	)
	tbSize := tb.Size()
	compactMemo := ui.NewMemo(func() bool {
		w := tbSize.Get().Width
		if w <= 0 {
			w = panelReadFloat(st.view.Width)
		}
		return w > 0 && w < browserToolbarCompactThreshold
	})
	moreOpenMemo := ui.NewMemo(func() bool {
		_ = st.overlayRev.Get()
		return st.moreMenuOpen && compactMemo.Get() && stateMemo.Get().activeTab != nil && !lockedMemo.Get()
	})
	// 面板从窄栏拉宽时自动清零「更多」开关，避免再次拉窄时残留旧态意外弹出。
	firstCompactSync := true
	ui.Watch(compactMemo.Get, func(compact, _ bool) {
		if firstCompactSync {
			firstCompactSync = false
			return
		}
		if !compact && st.moreMenuOpen {
			st.moreMenuOpen = false
			st.bumpOverlay()
		}
	})
	pillBtnRadius := theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Radius(cur.RPill) })

	tb.Children(func() {
		action.IconButton(action.IconSpec{
			Key:        st.kp + "-back",
			Icon:       icons.ArrowLeft,
			Label:      panelLocFn(locales.Messages.BrowserBack),
			Tooltip:    func() string { return panelLockAwareTip(lockedMemo.Get(), locales.BrowserBack()) },
			Size:       26,
			IconSize:   14,
			ShrinkZero: true,
			Disabled:   func() bool { return !stateMemo.Get().canBack || lockedMemo.Get() },
			OnClick: func() {
				if lockedMemo.Peek() {
					return
				}
				st.navigate("back", "")
			},
		}).Style(pillBtnRadius)
		action.IconButton(action.IconSpec{
			Key:        st.kp + "-fwd",
			Icon:       icons.ArrowRight,
			Label:      panelLocFn(locales.Messages.BrowserForward),
			Tooltip:    func() string { return panelLockAwareTip(lockedMemo.Get(), locales.BrowserForward()) },
			Size:       26,
			IconSize:   14,
			ShrinkZero: true,
			Disabled:   func() bool { return !stateMemo.Get().canFwd || lockedMemo.Get() },
			OnClick: func() {
				if lockedMemo.Peek() {
					return
				}
				st.navigate("forward", "")
			},
		}).Style(pillBtnRadius)
		panelBuildReactiveToggleIconBtn(
			st.kp+"-reload",
			func() string {
				if loadingMemo.Get() {
					return panelLockAwareTip(lockedMemo.Get(), locales.BrowserStopLoading())
				}
				return panelLockAwareTip(lockedMemo.Get(), locales.BrowserReload())
			},
			loadingMemo.Get,
			func() bool { return false },
			navDisabledFn,
			icons.RefreshCw,
			icons.Close,
			func() {
				if lockedMemo.Peek() {
					return
				}
				if loadingMemo.Peek() {
					st.navigate("stop", "")
				} else {
					st.navigate("reload", "")
				}
			},
		)

		// Chrome Modern 全胶囊无硬边框地址栏（常驻零重建，内嵌站点图标与右侧收藏星标）。
		ui.Row().Key(st.kp+"-addr-wrap").Style(
			s.Grow(1), s.Align(s.Center),
			s.Dynamic(func() s.Attr {
				if compactMemo.Get() {
					return s.MinWidth(56)
				}
				return s.MinWidth(120)
			}),
		).Children(func() {
			st.buildChromeOmnibox(autoFocus, stateMemo, lockedMemo, bookmarkedMemo, urlActionDisabledFn)
		})

		// 窄面板收纳次级开发工具进「更多」浮层，宽面板清爽展开圆形图标按钮。
		ui.Show(compactMemo.Get, func() {
			action.IconButton(action.IconSpec{
				Key:        st.kp + "-more-btn",
				Icon:       icons.MoreHorizontal,
				Label:      panelLocFn(locales.Messages.CommonMore),
				Tooltip:    func() string { return panelLockAwareTip(lockedMemo.Get(), locales.CommonMore()) },
				Size:       26,
				IconSize:   14,
				ShrinkZero: true,
				Ref:        &st.moreAnchor,
				Active:     func() bool { return moreOpenMemo.Get() || vpOpenMemo.Get() || inspectActiveMemo.Get() },
				Disabled:   navDisabledFn,
				OnClick: func() {
					if lockedMemo.Peek() {
						return
					}
					st.viewportMenuOpen = false
					st.moreMenuOpen = !st.moreMenuOpen
					st.bumpOverlay()
				},
			}).Style(pillBtnRadius)
		}, func() {
			action.IconButton(action.IconSpec{
				Key:        st.kp + "-vp-btn",
				Icon:       icons.Monitor,
				Label:      panelLocFn(locales.Messages.BrowserViewportLabel),
				Tooltip:    func() string { return panelLockAwareTip(lockedMemo.Get(), locales.BrowserViewportLabel()) },
				Size:       26,
				IconSize:   14,
				ShrinkZero: true,
				Ref:        &st.viewportAnchor,
				Active:     func() bool { return vpOpenMemo.Get() || stateMemo.Get().curVP.Preset != panelViewportResponsive },
				Disabled:   navDisabledFn,
				OnClick: func() {
					if lockedMemo.Peek() {
						return
					}
					snap := stateMemo.Peek()
					st.moreMenuOpen = false
					st.viewportMenuOpen = !st.viewportMenuOpen
					if st.viewportMenuOpen {
						st.syncCustomViewportDraft(snap.curVP)
					}
					st.bumpOverlay()
				},
			}).Style(pillBtnRadius)
			action.IconButton(action.IconSpec{
				Key:        st.kp + "-inspect-btn",
				Icon:       icons.Telescope,
				Label:      panelLocFn(locales.Messages.BrowserInspect),
				Tooltip:    func() string { return panelLockAwareTip(lockedMemo.Get(), locales.BrowserInspect()) },
				Size:       26,
				IconSize:   14,
				ShrinkZero: true,
				Active:     inspectActiveMemo.Get,
				Disabled:   navDisabledFn,
				OnClick: func() {
					if lockedMemo.Peek() {
						return
					}
					st.toggleInspect("")
				},
			}).Style(pillBtnRadius)
			action.IconButton(action.IconSpec{
				Key:        st.kp + "-devtools",
				Icon:       icons.Code2,
				Label:      panelLocFn(locales.Messages.BrowserDevTools),
				Tooltip:    func() string { return panelLockAwareTip(lockedMemo.Get(), locales.BrowserDevTools()) },
				Size:       26,
				IconSize:   14,
				ShrinkZero: true,
				Disabled:   navDisabledFn,
				OnClick: func() {
					if lockedMemo.Peek() {
						return
					}
					st.sendAction("open_devtools", "", "", nil, false, nil)
				},
			}).Style(pillBtnRadius)
			action.IconButton(action.IconSpec{
				Key:        st.kp + "-ext-open",
				Icon:       icons.ExternalLink,
				Label:      panelLocFn(locales.Messages.BrowserOpenExternal),
				Tooltip:    func() string { return panelLockAwareTip(lockedMemo.Get(), locales.BrowserOpenExternal()) },
				Size:       26,
				IconSize:   14,
				ShrinkZero: true,
				Disabled:   urlActionDisabledFn,
				OnClick:    func() { st.openExternal() },
			}).Style(pillBtnRadius)
		})
		// 2dp 加载进度条锚定于工具栏底部内缘（零文档流占位，且 100% 位于原生 WKWebView 上方永不被遮挡）。
		st.buildToolbarLoadingBar(stateMemo)
	})

	ui.Show(moreOpenMemo.Get, func() { st.buildMoreToolsPopover(stateMemo, inspectActiveMemo) })
	ui.Show(vpOpenMemo.Get, func() { st.buildViewportPopover(compactMemo, stateMemo) })
	st.buildAddressSuggestRow(stateMemo, lockedMemo)
}

// buildChromeOmnibox 渲染 Chrome Modern 风格无硬边框全胶囊地址栏：
// 常驻稳定输入框（零锁态销毁重建）、平时无边框柔雾底色、聚焦柔亮主题光环，右侧内置收藏星标节省工具栏空间。
func (st *browserPanelState) buildChromeOmnibox(
	autoFocus bool,
	stateMemo *ui.Memo[*browserPanelSnap],
	lockedMemo *ui.Memo[bool],
	bookmarkedMemo *ui.Memo[bool],
	urlActionDisabledFn func() bool,
) {
	r := st.r
	box := ui.Row().Key(st.kp+"-addr-box").Style(
		s.Width(s.Fill), s.Height(theme.HeightMD), s.Align(s.Center),
		s.Padding(0, theme.Space4, 0, theme.Space10), s.Gap(theme.Space6), s.BorderWidth(1),
		s.Dynamic(func() s.Attr {
			cur, locked := r.Get(), lockedMemo.Get()
			bg := browserOmniboxBg(cur)
			attrs := []s.Attr{
				s.Radius(cur.RPill),
				s.Background(bg),
				s.BorderColor(s.Transparent),
				theme.HoverWithAttr(motion.FieldFocusSpec(), cur.Animating),
			}
			if locked {
				attrs = append(attrs, s.Opacity(0.72))
			} else {
				attrs = append(attrs,
					s.Hover(s.Background(cur.CardHover)),
					s.FocusWithin(s.Background(cur.Shell), s.BorderColor(cur.Accent.Alpha(0.68))),
				)
			}
			return s.Of(attrs...)
		}),
	)

	box.Children(func() {
		// 左侧站点 Favicon / 默认地球图标（锁定态同样保留清爽站点标识，严禁用状态小圆点替代 Logo）。
		ui.DynamicOn(func() *ui.Bitmap {
			snap := stateMemo.Get()
			if st.deps.Favicon != nil && snap.activeTab != nil {
				return st.deps.Favicon(snap.activeTab.ID)
			}
			return nil
		}, func(fav *ui.Bitmap) {
			if fav != nil {
				ui.Image(fav).Key(st.kp+"-addr-fav").Style(
					s.Width(14), s.Height(14), s.Radius(3), s.NoShrink(true),
				)
				return
			}
			ui.Icon(icons.Globe).Key(st.kp+"-addr-ico").Style(
				s.Width(13), s.Height(13), s.NoShrink(true),
				s.TextColor(panelColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
			)
		})

		// 非聚焦态下右侧挂载纯 GPU 14px 柔和淡出，消除长 URL 右端半字符硬劈锯齿。
		inWrap := ui.Row().Key(st.kp+"-addr-in-wrap").Style(
			s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Align(s.Center), s.Overflow(s.Clip),
		)
		inWrap.Children(func() {
			ti := ui.TextInputBase(st.addrDraftSig).
				Placeholder(locales.BrowserAddressPlaceholder).
				OnChange(func() {
					if !lockedMemo.Peek() {
						st.addrDirty = true
						st.awaitingNavSync = false
					}
				}).
				OnTextKey(func(k ui.TextKey) bool {
					if lockedMemo.Peek() {
						return true
					}
					if k.Key == ui.KeyEnter {
						st.navigateFromOmnibox(st.addrDraftSig.Peek(), st.consumePendingNewTab())
						return true
					}
					return false
				})
			input := ti.Key(st.kp+"-addr-in").
				Label(locales.BrowserAddressPlaceholder).
				Disabled(lockedMemo.Get).
				ContextMenu(func(menu *ui.Menu) { menu.EditItems() }).
				Style(
					s.FontSize(theme.FontCaption), s.Width(s.Fill), s.MinWidth(0),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(s.PlaceholderColor(cur.InkFaint), s.TextColor(cur.Ink))
					}),
				)
			if st.addrEl != nil {
				input.Ref(st.addrEl)
			}
			if autoFocus && !lockedMemo.Peek() {
				input.AutoFocus()
			}
		})
		edgefade.Attach(inWrap, func() edgefade.Spec {
			if st.addrEl != nil && st.addrEl.Valid() && st.addrEl.Focused() {
				return edgefade.Spec{}
			}
			if st.addrDraftSig.Get() == "" {
				return edgefade.Spec{}
			}
			return edgefade.Spec{RightFade: 14}
		})

		// 右侧内嵌收藏星标按钮（与 Chrome Omnibox 一致，收进胶囊内部减少工具栏拥挤感）。
		starTip := func() string {
			if lockedMemo.Get() {
				return locales.BrowserAgentLockTooltip()
			}
			if bookmarkedMemo.Get() {
				return locales.BrowserBookmarkRemove()
			}
			return locales.BrowserBookmarkAdd()
		}
		panelBuildReactiveToggleIconBtn(
			st.kp+"-star",
			starTip,
			bookmarkedMemo.Get,
			bookmarkedMemo.Get,
			urlActionDisabledFn,
			icons.Star,
			icons.StarFilled,
			func() { st.toggleBookmark() },
		)
	})
}

func panelLockAwareTip(locked bool, normal string) string {
	if locked {
		return locales.BrowserAgentLockTooltip()
	}
	return normal
}

// panelBuildReactiveToggleIconBtn 保持外层 ClickableBox 常驻（稳定 nodeID 与 Tooltip），仅按状态切换内部图标。
func panelBuildReactiveToggleIconBtn(
	key string, tipFn func() string,
	onFn, activeFn, disabledFn func() bool,
	offIcon, onIcon *ui.SVG, onClick func(),
) ui.Element {
	return primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:              key,
		Label:            tipFn,
		Tooltip:          tipFn,
		TooltipPlacement: theme.TooltipTop,
		Tone:             primitive.ToneGhost,
		Radius:           primitive.RadiusPill,
		Width:            24,
		Height:           24,
		Align:            s.Center,
		Justify:          s.Center,
		ShrinkZero:       true,
		PressScale:       theme.PressScaleDown,
		Active:           activeFn,
		Disabled:         disabledFn,
		OnClick:          onClick,
		Children: func(ist primitive.InteractiveState) {
			ui.DynamicOn(onFn, func(on bool) {
				ic := offIcon
				if on {
					ic = onIcon
				}
				ui.Icon(ic).Style(s.Width(13.5), s.Height(13.5), s.TextColor(ist.IconColor), s.NoShrink(true))
			})
		},
	})
}
