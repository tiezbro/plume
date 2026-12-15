// toolbar.go 实现内置浏览器常驻顶部工具栏：前进/后退/刷新、地址与书签搜索联想框、收藏星标、
// 视口预设与缩放菜单、DevTools、检查元素按钮与系统浏览器打开按钮（零整页重建、Tooltip 身份稳定）。
package browser

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/web/browser"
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

func (p *Plugin) buildToolbar(
	r ui.Reader[theme.Palette], c *ui.Context,
	panelKey string, sidMemo *ui.Memo[string], cwd string, initPanelW float32, shown bool, stateMemo *ui.Memo[*browserPanelSnap],
) {
	initSID := sidMemo.Peek()
	initSnap := stateMemo.Peek()
	draftSig := p.addrDraftSig(initSID, initSnap.curURL)
	autoFocus := p.addrFocused[initSID] && initSnap.activeTab != nil
	if autoFocus {
		p.addrFocused[initSID] = false
	}
	addrEl := p.addrEls[initSID]
	if addrEl == nil {
		addrEl = new(ui.Element)
		p.addrEls[initSID] = addrEl
	}
	// 若切会话/重挂载时缓存草稿滞留旧网址且用户未在待建空白页输入，异步与当前激活页真实 URL 对齐（避开 build 期写信号）。
	if initSnap.curURL != "" && !p.pendingNewTab[initSID] && draftSig.Peek() != initSnap.curURL {
		targetURL := initSnap.curURL
		c.Post(func() {
			curSID := sidMemo.Peek()
			focused := addrEl.Valid() && ui.Untrack(addrEl.Focused)
			if !focused && !p.pendingNewTab[curSID] && stateMemo.Peek().curURL == targetURL {
				p.setAddrDraft(curSID, targetURL)
			}
		})
	}
	ui.Watch(p.focusRev.Get, func(_, _ uint64) {
		curSID := sidMemo.Peek()
		if !p.addrFocused[curSID] || stateMemo.Peek().activeTab == nil {
			return
		}
		p.addrFocused[curSID] = false
		c.Post(func() {
			if addrEl.Valid() {
				addrEl.Focus()
			}
		})
	})

	loadingMemo := ui.NewMemo(func() bool { return stateMemo.Get().loading })
	// 锁态按当前正在查看的标签页精确生效：自由标签保持完全可用，被 Agent 操控的标签进入保护态。
	lockedMemo := ui.NewMemo(func() bool {
		st := stateMemo.Get()
		return st.activeTabLock.Locked || (st.activeTab == nil && st.agentLock.Locked)
	})
	noTabFn := func() bool { return stateMemo.Get().activeTab == nil }
	noURLFn := func() bool { return stateMemo.Get().curURL == "" }
	navDisabledFn := func() bool { return noTabFn() || lockedMemo.Get() }
	urlActionDisabledFn := func() bool { return noURLFn() || lockedMemo.Get() }
	bookmarkedMemo := ui.NewMemo(func() bool {
		_ = p.bookmarkRev.Get()
		u := stateMemo.Get().curURL
		return u != "" && p.settings.HasBookmark(u)
	})
	vpOpenMemo := ui.NewMemo(func() bool {
		_ = p.overlayRev.Get()
		return p.viewportMenuOpen && stateMemo.Get().activeTab != nil && !lockedMemo.Get()
	})
	inspectActiveMemo := ui.NewMemo(func() bool {
		_ = p.inspectRev.Get()
		return p.inspectActive && !lockedMemo.Get()
	})
	// 当前激活标签切换或页面发生导航时，只要用户未在地址栏聚焦编辑，就自动同步最新 URL 防旧址滞留。
	type addrSyncKey struct {
		tabID string
		url   string
	}
	firstAddrSync := true
	ui.Watch(func() addrSyncKey {
		st := stateMemo.Get()
		tid := ""
		if st.activeTab != nil {
			tid = st.activeTab.ID
		}
		return addrSyncKey{tabID: tid, url: st.curURL}
	}, func(next, _ addrSyncKey) {
		if firstAddrSync {
			firstAddrSync = false
			return
		}
		focused := addrEl != nil && addrEl.Valid() && ui.Untrack(addrEl.Focused)
		if !focused && next.url != "" {
			p.setAddrDraft(sidMemo.Peek(), next.url)
		}
	})

	// 当前查看标签处于 Agent 锁定态时，自动把地址栏同步为当前操作页地址并收起冲突浮层。
	firstLockSync := true
	ui.Watch(func() string {
		st := stateMemo.Get()
		if !st.activeTabLock.Locked {
			return ""
		}
		return st.curURL
	}, func(cur, _ string) {
		if firstLockSync {
			firstLockSync = false
			return
		}
		if cur != "" {
			p.setAddrDraft(sidMemo.Peek(), cur)
		}
		if p.viewportMenuOpen || p.moreMenuOpen {
			p.viewportMenuOpen = false
			p.moreMenuOpen = false
			p.bumpOverlay()
		}
		if p.inspectActive {
			p.inspectActive = false
			p.stopInspectPoller()
			p.bumpInspect()
		}
	})

	// Chrome Modern 极简工具栏：与顶部标签区自然过渡、去掉多余横分隔线，仅用干净留白与柔雾胶囊区分层次。
	tb := ui.Row().Key("browser-toolbar-"+panelKey).Style(
		s.Width(s.Fill), s.Height(38), s.NoShrink(true),
		s.Padding(0, theme.Space8), s.Gap(theme.Space4), s.Align(s.Center),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
	)
	tbSize := tb.Size()
	compactMemo := ui.NewMemo(func() bool {
		w := tbSize.Get().Width
		if w <= 0 {
			w = initPanelW
		}
		return w > 0 && w < browserToolbarCompactThreshold
	})
	moreOpenMemo := ui.NewMemo(func() bool {
		_ = p.overlayRev.Get()
		return p.moreMenuOpen && compactMemo.Get() && stateMemo.Get().activeTab != nil && !lockedMemo.Get()
	})
	pillBtnRadius := theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Radius(cur.RPill) })

	tb.Children(func() {
		action.IconButton(action.IconSpec{
			Key:        "browser-back-" + panelKey,
			Icon:       icons.ArrowLeft,
			Label:      locFn(locales.Messages.BrowserBack),
			Tooltip:    func() string { return lockAwareTip(lockedMemo.Get(), locales.BrowserBack()) },
			Size:       26,
			IconSize:   14,
			ShrinkZero: true,
			Disabled:   func() bool { return !stateMemo.Get().canBack || lockedMemo.Get() },
			OnClick: func() {
				if lockedMemo.Peek() {
					return
				}
				p.runToolbarNavAction(stateMemo.Peek().handle, "back")
				p.bumpPanel()
			},
		}).Style(pillBtnRadius)
		action.IconButton(action.IconSpec{
			Key:        "browser-fwd-" + panelKey,
			Icon:       icons.ArrowRight,
			Label:      locFn(locales.Messages.BrowserForward),
			Tooltip:    func() string { return lockAwareTip(lockedMemo.Get(), locales.BrowserForward()) },
			Size:       26,
			IconSize:   14,
			ShrinkZero: true,
			Disabled:   func() bool { return !stateMemo.Get().canFwd || lockedMemo.Get() },
			OnClick: func() {
				if lockedMemo.Peek() {
					return
				}
				p.runToolbarNavAction(stateMemo.Peek().handle, "forward")
				p.bumpPanel()
			},
		}).Style(pillBtnRadius)
		buildReactiveToggleIconBtn(
			r, "browser-reload-"+panelKey, func() string {
				if loadingMemo.Get() {
					return lockAwareTip(lockedMemo.Get(), locales.BrowserStopLoading())
				}
				return lockAwareTip(lockedMemo.Get(), locales.BrowserReload())
			},
			loadingMemo.Get, func() bool { return false }, navDisabledFn, icons.RefreshCw, icons.Close,
			func() {
				if lockedMemo.Peek() {
					return
				}
				if loadingMemo.Peek() {
					p.runToolbarNavAction(stateMemo.Peek().handle, "stop")
				} else {
					p.runToolbarNavAction(stateMemo.Peek().handle, "reload")
				}
				p.bumpPanel()
			},
		)

		// Chrome Modern 全胶囊无硬边框地址栏（常驻零重建，内嵌 Agent 状态点/站点图标与右侧收藏星标）。
		ui.Row().Key("browser-addr-wrap-"+panelKey).Style(
			s.Grow(1), s.Align(s.Center),
			s.Dynamic(func() s.Attr {
				if compactMemo.Get() {
					return s.MinWidth(56)
				}
				return s.MinWidth(120)
			}),
		).Children(func() {
			p.buildChromeOmnibox(r, panelKey, sidMemo, cwd, draftSig, addrEl, autoFocus, stateMemo, lockedMemo, bookmarkedMemo, urlActionDisabledFn)
		})

		// 窄面板收纳次级开发工具进「更多」浮层，宽面板清爽展开圆形图标按钮（零冗余下拉箭头或计数胶囊）。
		ui.Show(compactMemo.Get, func() {
			action.IconButton(action.IconSpec{
				Key:        "browser-more-btn-" + panelKey,
				Icon:       icons.MoreHorizontal,
				Label:      locFn(locales.Messages.CommonMore),
				Tooltip:    func() string { return lockAwareTip(lockedMemo.Get(), locales.CommonMore()) },
				Size:       26,
				IconSize:   14,
				ShrinkZero: true,
				Ref:        &p.moreAnchor,
				Active:     func() bool { return moreOpenMemo.Get() || vpOpenMemo.Get() || inspectActiveMemo.Get() },
				Disabled:   navDisabledFn,
				OnClick: func() {
					if lockedMemo.Peek() {
						return
					}
					p.viewportMenuOpen = false
					p.moreMenuOpen = !p.moreMenuOpen
					p.bumpOverlay()
				},
			}).Style(pillBtnRadius)
		}, func() {
			action.IconButton(action.IconSpec{
				Key:        "browser-vp-btn-" + panelKey,
				Icon:       icons.Monitor,
				Label:      locFn(locales.Messages.BrowserViewportLabel),
				Tooltip:    func() string { return lockAwareTip(lockedMemo.Get(), locales.BrowserViewportLabel()) },
				Size:       26,
				IconSize:   14,
				ShrinkZero: true,
				Ref:        &p.viewportAnchor,
				Active:     func() bool { return vpOpenMemo.Get() || stateMemo.Get().curVP.Preset != domain.ViewportResponsive },
				Disabled:   navDisabledFn,
				OnClick: func() {
					if lockedMemo.Peek() {
						return
					}
					st := stateMemo.Peek()
					p.viewportMenuOpen = !p.viewportMenuOpen
					if p.viewportMenuOpen {
						p.syncCustomViewportDraft(st.curVP)
					}
					p.bumpOverlay()
				},
			}).Style(pillBtnRadius)
			action.IconButton(action.IconSpec{
				Key:        "browser-inspect-btn-" + panelKey,
				Icon:       icons.Telescope,
				Label:      locFn(locales.Messages.BrowserInspect),
				Tooltip:    func() string { return lockAwareTip(lockedMemo.Get(), locales.BrowserInspect()) },
				Size:       26,
				IconSize:   14,
				ShrinkZero: true,
				Active:     inspectActiveMemo.Get,
				Disabled:   navDisabledFn,
				OnClick: func() {
					if lockedMemo.Peek() {
						return
					}
					p.toggleInspectMode(sidMemo.Peek(), stateMemo.Peek().handle)
				},
			}).Style(pillBtnRadius)
			action.IconButton(action.IconSpec{
				Key:        "browser-devtools-" + panelKey,
				Icon:       icons.Code2,
				Label:      locFn(locales.Messages.BrowserDevTools),
				Tooltip:    func() string { return lockAwareTip(lockedMemo.Get(), locales.BrowserDevTools()) },
				Size:       26,
				IconSize:   14,
				ShrinkZero: true,
				Disabled:   navDisabledFn,
				OnClick: func() {
					if lockedMemo.Peek() {
						return
					}
					if mp, ok := stateMemo.Peek().handle.(*mygoPage); ok {
						mp.ToggleDevTools()
					}
				},
			}).Style(pillBtnRadius)
			action.IconButton(action.IconSpec{
				Key:        "browser-ext-open-" + panelKey,
				Icon:       icons.ExternalLink,
				Label:      locFn(locales.Messages.BrowserOpenExternal),
				Tooltip:    func() string { return lockAwareTip(lockedMemo.Get(), locales.BrowserOpenExternal()) },
				Size:       26,
				IconSize:   14,
				ShrinkZero: true,
				Disabled:   urlActionDisabledFn,
				OnClick:    func() { p.openExternalFromToolbar(stateMemo.Peek()) },
			}).Style(pillBtnRadius)
		})
		// 2dp 加载进度条锚定于工具栏底部内缘（零文档流占位，且 100% 位于原生 WKWebView 上方永不被遮挡）。
		p.buildToolbarLoadingBar(r, c, panelKey, shown, stateMemo)
	})

	ui.Show(moreOpenMemo.Get, func() { p.buildMoreToolsPopover(sidMemo, stateMemo, inspectActiveMemo) })
	ui.Show(vpOpenMemo.Get, func() { p.buildViewportPopover(r, sidMemo, compactMemo, stateMemo) })

	// 地址栏输入与当前 URL 不同且命中书签时，展示轻量书签联想快捷行（锁定期间隐藏）。
	type suggestKey struct {
		hasTab, locked bool
		draft, curURL  string
		bmRev          uint64
	}
	ui.DynamicOn(func() suggestKey {
		st := stateMemo.Get()
		return suggestKey{st.activeTab != nil, lockedMemo.Get(), draftSig.Get(), st.curURL, p.bookmarkRev.Get()}
	}, func(sk suggestKey) {
		if !sk.hasTab || sk.locked || sk.draft == "" || sk.draft == sk.curURL {
			return
		}
		hits := p.settings.MatchBookmarks(sk.draft, 5)
		if len(hits) == 0 {
			return
		}
		ui.Row().Key("browser-addr-suggest-"+panelKey).Style(
			s.Width(s.Fill), s.Padding(theme.Space4, theme.Space8), s.Gap(theme.Space6),
			s.Align(s.Center), s.Wrap(true), s.BorderWidth(0, 0, 0.5, 0),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Background(cur.Shell), s.BorderColor(cur.LineFloat.Alpha(0.55)))
			}),
		).Children(func() {
			for _, bm := range hits {
				b := bm
				action.Button(action.ButtonSpec{
					Key:   "browser-sug-" + b.ID,
					Label: func() string { return b.Title },
					Icon:  icons.StarFilled,
					Tone:  action.ToneGhost,
					Size:  action.SizeXS,
					OnClick: func() {
						curSID := sidMemo.Peek()
						p.navigateFromOmnibox(locNow(), curSID, cwd, b.URL, p.consumePendingNewTab(curSID))
					},
				})
			}
		})
	})
}

// buildChromeOmnibox 渲染 Chrome Modern 风格无硬边框全胶囊地址栏：
// 常驻稳定输入框（零锁态销毁重建）、平时无边框柔雾底色、聚焦柔亮主题光环，右侧内置收藏星标节省工具栏空间。
func (p *Plugin) buildChromeOmnibox(
	r ui.Reader[theme.Palette],
	panelKey string,
	sidMemo *ui.Memo[string],
	cwd string,
	draftSig *ui.Signal[string],
	addrEl *ui.Element,
	autoFocus bool,
	stateMemo *ui.Memo[*browserPanelSnap],
	lockedMemo *ui.Memo[bool],
	bookmarkedMemo *ui.Memo[bool],
	urlActionDisabledFn func() bool,
) {
	box := ui.Row().Key("browser-addr-box-"+panelKey).Style(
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
			st := stateMemo.Get()
			if mp, ok := st.handle.(*mygoPage); ok {
				return mp.Favicon()
			}
			return nil
		}, func(fav *ui.Bitmap) {
			if fav != nil {
				ui.Image(fav).Key("browser-addr-fav-"+panelKey).Style(
					s.Width(14), s.Height(14), s.Radius(3), s.NoShrink(true),
				)
				return
			}
			ui.Icon(icons.Globe).Key("browser-addr-ico-"+panelKey).Style(
				s.Width(13), s.Height(13), s.NoShrink(true),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
			)
		})

		// 非聚焦态下右侧挂载纯 GPU 14px 柔和淡出，消除长 URL 右端半字符硬劈锯齿（Row + Align(Center) 确保与左右图标严格垂直居中）。
		inWrap := ui.Row().Key("browser-addr-in-wrap-"+panelKey).Style(
			s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Align(s.Center), s.Overflow(s.Clip),
		)
		inWrap.Children(func() {
			ti := ui.TextInputBase(draftSig).
				Placeholder(locales.BrowserAddressPlaceholder).
				OnChange(func() {
					if !lockedMemo.Peek() {
						p.addrDrafts[sidMemo.Peek()] = draftSig.Peek()
					}
				}).
				OnTextKey(func(k ui.TextKey) bool {
					if lockedMemo.Peek() {
						return true
					}
					if k.Key == ui.KeyEnter {
						curSID := sidMemo.Peek()
						p.navigateFromOmnibox(locNow(), curSID, cwd, draftSig.Peek(), p.consumePendingNewTab(curSID))
						return true
					}
					return false
				})
			input := ti.Key("browser-addr-in-"+panelKey).
				Label(locales.BrowserAddressPlaceholder).
				Disabled(lockedMemo.Get).
				ContextMenu(func(menu *ui.Menu) { menu.EditItems() }).
				Style(
					s.FontSize(theme.FontCaption), s.Width(s.Fill), s.MinWidth(0),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(s.PlaceholderColor(cur.InkFaint), s.TextColor(cur.Ink))
					}),
				)
			if addrEl != nil {
				input.Ref(addrEl)
			}
			if autoFocus && !lockedMemo.Peek() {
				input.AutoFocus()
			}
		})
		edgefade.Attach(inWrap, func() edgefade.Spec {
			if addrEl != nil && addrEl.Valid() && addrEl.Focused() {
				return edgefade.Spec{}
			}
			if draftSig.Get() == "" {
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
		buildReactiveToggleIconBtn(
			r, "browser-star-"+panelKey, starTip, bookmarkedMemo.Get, bookmarkedMemo.Get, urlActionDisabledFn,
			icons.Star, icons.StarFilled,
			func() {
				st := stateMemo.Peek()
				if st.curURL == "" || lockedMemo.Peek() {
					return
				}
				if p.settings.HasBookmark(st.curURL) {
					_, _ = p.settings.RemoveBookmark(st.curURL)
				} else {
					_, _ = p.settings.AddBookmark(st.curTitle, st.curURL)
				}
				p.bumpBookmark()
			},
		)
	})
}

func lockAwareTip(locked bool, normal string) string {
	if locked {
		return locales.BrowserAgentLockTooltip()
	}
	return normal
}

// buildReactiveToggleIconBtn 保持外层 ClickableBox 常驻（稳定 nodeID 与 Tooltip），仅按状态切换内部图标与样式。
func buildReactiveToggleIconBtn(
	_ ui.Reader[theme.Palette], key string, tipFn func() string,
	onFn, activeFn, disabledFn func() bool, offIcon, onIcon *ui.SVG, onClick func(),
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
		Children: func(st primitive.InteractiveState) {
			ui.DynamicOn(onFn, func(on bool) {
				ic := offIcon
				if on {
					ic = onIcon
				}
				ui.Icon(ic).Style(s.Width(13.5), s.Height(13.5), s.TextColor(st.IconColor), s.NoShrink(true))
			})
		},
	})
}
