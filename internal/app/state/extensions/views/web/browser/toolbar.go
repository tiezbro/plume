// toolbar.go 实现内置浏览器常驻顶部工具栏：前进/后退/刷新停止、受保焦保护的地址与书签联想输入框、
// 收藏星标、窄面板「更多」收纳入口，以及宽面板视口缩放/元素检视/DevTools/外部浏览器打开（零重建、Tooltip 身份稳定）。
package browser

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// browserToolbarCompactThreshold 低于该宽度的窄面板自动收纳次级开发按钮到「更多」菜单，避免工具栏裁切。
const browserToolbarCompactThreshold float32 = 380

func (st *browserPanelState) buildToolbar(stateMemo *ui.Memo[*browserPanelSnap]) {
	r := st.r
	initSnap := stateMemo.Peek()
	autoFocus := st.addrFocused && initSnap.activeTab != nil
	if autoFocus {
		st.addrFocused = false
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
	lockedMemo := ui.NewMemo(func() bool { return stateMemo.Get().agentLock.Locked })
	noTabFn := func() bool { return stateMemo.Get().activeTab == nil }
	noURLFn := func() bool { return stateMemo.Get().curURL == "" }
	navDisabledFn := func() bool { return noTabFn() || lockedMemo.Get() }
	urlActionDisabledFn := func() bool { return noURLFn() || lockedMemo.Get() }
	bookmarkedMemo := ui.NewMemo(func() bool {
		_ = st.bookmarkRev.Get()
		u := stateMemo.Get().curURL
		return u != "" && panelHasBookmark(st.surfaceState.Settings, u)
	})
	vpOpenMemo := ui.NewMemo(func() bool {
		_ = st.overlayRev.Get()
		return st.viewportMenuOpen && stateMemo.Get().activeTab != nil && !lockedMemo.Get()
	})
	inspectActiveMemo := ui.NewMemo(func() bool {
		_ = st.inspectRev.Get()
		return st.surfaceState.InspectActive && !lockedMemo.Get()
	})

	// Agent 进入独占锁定态时同步当前操作页 URL 并收起冲突的视口/更多/元素检视浮层。
	firstLockSync := true
	ui.Watch(func() string {
		snap := stateMemo.Get()
		if !snap.agentLock.Locked {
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
		if !stateMemo.Peek().agentLock.Locked {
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

	tb := ui.Row().Key(st.kp+"-toolbar").Style(
		s.Width(s.Fill), s.Height(40), s.NoShrink(true),
		s.Padding(0, theme.Space8), s.Gap(theme.Space4), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.BorderColor(cur.LineSoft), s.Background(cur.Shell))
		}),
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
	tb.Children(func() {
		action.IconButton(action.IconSpec{
			Key:        st.kp + "-back",
			Icon:       icons.ArrowLeft,
			Label:      panelLocFn(locales.Messages.BrowserBack),
			Tooltip:    func() string { return panelLockAwareTip(lockedMemo.Get(), locales.BrowserBack()) },
			Size:       theme.HeightSM,
			IconSize:   13.5,
			ShrinkZero: true,
			Disabled:   func() bool { return !stateMemo.Get().canBack || lockedMemo.Get() },
			OnClick: func() {
				st.navigate("back", "")
			},
		})
		action.IconButton(action.IconSpec{
			Key:        st.kp + "-fwd",
			Icon:       icons.ArrowRight,
			Label:      panelLocFn(locales.Messages.BrowserForward),
			Tooltip:    func() string { return panelLockAwareTip(lockedMemo.Get(), locales.BrowserForward()) },
			Size:       theme.HeightSM,
			IconSize:   13.5,
			ShrinkZero: true,
			Disabled:   func() bool { return !stateMemo.Get().canFwd || lockedMemo.Get() },
			OnClick: func() {
				st.navigate("forward", "")
			},
		})
		panelBuildReactiveToggleIconBtn(
			st.kp+"-reload",
			func() string { return panelLockAwareTip(lockedMemo.Get(), locales.BrowserReload()) },
			loadingMemo.Get,
			func() bool { return false },
			navDisabledFn,
			icons.RefreshCw,
			icons.Close,
			func() { st.navigate("reload", "") },
		)

		// 地址栏仅随 Agent 锁定态切换禁用态，脱离 panelRev/bookmarkRev，确保网页加载、标题或书签变化绝不重建或抢焦；
		// 窄面板自动收窄最小宽度避免挤压右侧操作。
		ui.Row().Key(st.kp+"-addr-wrap").Style(
			s.Grow(1), s.Align(s.Center),
			s.Dynamic(func() s.Attr {
				if compactMemo.Get() {
					return s.MinWidth(56)
				}
				return s.MinWidth(120)
			}),
		).Children(func() {
			ui.DynamicOn(lockedMemo.Get, func(locked bool) {
				_, _ = form.TextField(form.TextFieldSpec{
					BoxKey:      st.kp + "-addr-box",
					InputKey:    st.kp + "-addr-in",
					Value:       st.addrDraftSig,
					Label:       locales.BrowserAddressPlaceholder,
					Placeholder: locales.BrowserAddressPlaceholder,
					PrefixIcon:  icons.Globe,
					Height:      theme.HeightSM,
					FontSize:    theme.FontCaption,
					CardBg:      true,
					Disabled:    locked,
					AutoFocus:   autoFocus && !locked,
					Ref:         st.addrEl,
					OnChange: func(_ string) {
						if !stateMemo.Peek().agentLock.Locked {
							st.addrDirty = true
							st.awaitingNavSync = false
						}
					},
					OnTextKey: func(k ui.TextKey) bool {
						if stateMemo.Peek().agentLock.Locked {
							return true
						}
						if k.Key == ui.KeyEnter {
							st.navigateFromOmnibox(st.addrDraftSig.Peek(), st.consumePendingNewTab())
							return true
						}
						return false
					},
				})
			})
		})

		// 收藏星标保持常驻 ClickableBox（稳定 nodeID 与响应式 Tooltip），点击收藏/取消绝不重建工具栏或地址栏。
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

		// 窄面板收纳 4 个次级开发工具进「更多」浮层，宽面板保持直接展开。
		ui.Show(compactMemo.Get, func() {
			action.IconButton(action.IconSpec{
				Key:        st.kp + "-more-btn",
				Icon:       icons.MoreHorizontal,
				Label:      panelLocFn(locales.Messages.CommonMore),
				Tooltip:    func() string { return panelLockAwareTip(lockedMemo.Get(), locales.CommonMore()) },
				Size:       theme.HeightSM,
				IconSize:   13.5,
				ShrinkZero: true,
				Ref:        &st.moreAnchor,
				Active:     func() bool { return moreOpenMemo.Get() || vpOpenMemo.Get() || inspectActiveMemo.Get() },
				Disabled:   navDisabledFn,
				OnClick: func() {
					if stateMemo.Peek().agentLock.Locked {
						return
					}
					st.viewportMenuOpen = false
					st.moreMenuOpen = !st.moreMenuOpen
					st.bumpOverlay()
				},
			})
		}, func() {
			action.IconButton(action.IconSpec{
				Key:        st.kp + "-vp-btn",
				Icon:       icons.Monitor,
				Label:      panelLocFn(locales.Messages.BrowserViewportLabel),
				Tooltip:    func() string { return panelLockAwareTip(lockedMemo.Get(), locales.BrowserViewportLabel()) },
				Size:       theme.HeightSM,
				IconSize:   13.5,
				ShrinkZero: true,
				Ref:        &st.viewportAnchor,
				Active:     vpOpenMemo.Get,
				Disabled:   navDisabledFn,
				OnClick: func() {
					snap := stateMemo.Peek()
					if snap.agentLock.Locked {
						return
					}
					st.moreMenuOpen = false
					st.viewportMenuOpen = !st.viewportMenuOpen
					if st.viewportMenuOpen {
						st.syncCustomViewportDraft(snap.curVP)
					}
					st.bumpOverlay()
				},
			})
			action.IconButton(action.IconSpec{
				Key:        st.kp + "-inspect-btn",
				Icon:       icons.Telescope,
				Label:      panelLocFn(locales.Messages.BrowserInspect),
				Tooltip:    func() string { return panelLockAwareTip(lockedMemo.Get(), locales.BrowserInspect()) },
				Size:       theme.HeightSM,
				IconSize:   13.5,
				ShrinkZero: true,
				Active:     inspectActiveMemo.Get,
				Disabled:   navDisabledFn,
				OnClick: func() {
					st.toggleInspect("")
				},
			})
			action.IconButton(action.IconSpec{
				Key:        st.kp + "-devtools",
				Icon:       icons.Code2,
				Label:      panelLocFn(locales.Messages.BrowserDevTools),
				Tooltip:    func() string { return panelLockAwareTip(lockedMemo.Get(), locales.BrowserDevTools()) },
				Size:       theme.HeightSM,
				IconSize:   13.5,
				ShrinkZero: true,
				Disabled:   navDisabledFn,
				OnClick: func() {
					if stateMemo.Peek().agentLock.Locked {
						return
					}
					st.sendAction("open_devtools", "", "", nil, false, nil)
				},
			})
			action.IconButton(action.IconSpec{
				Key:        st.kp + "-ext-open",
				Icon:       icons.ExternalLink,
				Label:      panelLocFn(locales.Messages.BrowserOpenExternal),
				Tooltip:    func() string { return panelLockAwareTip(lockedMemo.Get(), locales.BrowserOpenExternal()) },
				Size:       theme.HeightSM,
				IconSize:   13.5,
				ShrinkZero: true,
				Disabled:   urlActionDisabledFn,
				OnClick: func() {
					st.openExternal()
				},
			})
		})
	})

	ui.Show(moreOpenMemo.Get, func() { st.buildMoreToolsPopover(stateMemo, inspectActiveMemo) })
	ui.Show(vpOpenMemo.Get, func() { st.buildViewportPopover(compactMemo, stateMemo) })
	st.buildAddressSuggestRow(stateMemo)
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
		Radius:           primitive.RadiusBtn,
		Width:            theme.HeightSM,
		Height:           theme.HeightSM,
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
