// toolbar_suggest.go 实现浏览器空起始页自适应搜索与书签芯片、地址栏书签/历史联想建议条，
// 以及窄面板「更多」工具浮层与视口预设/缩放弹层。
package browser

import (
	"fmt"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (st *browserPanelState) buildEmptyStartView() {
	r := st.r
	autoFocus := st.addrFocused
	if autoFocus {
		st.addrFocused = false
	}
	firstEmptyFocus := true
	ui.Watch(st.focusRev.Get, func(_, _ uint64) {
		if firstEmptyFocus {
			firstEmptyFocus = false
			return
		}
		if !st.addrFocused {
			return
		}
		st.addrFocused = false
		st.postUI(func() {
			if st.emptyAddrEl != nil && st.emptyAddrEl.Valid() {
				st.emptyAddrEl.Focus()
			}
		})
	})

	// 因为面板宽度可拖拽（窄至 260–280，宽可弹出独立窗）且高度受分窗压缩，
	// 外层承载原生滚动并在矮面板（可用高 < 210）切换顶对齐紧凑布局 + 隐藏次要副标题，
	// 保证即使收藏多条书签也不会把标题或搜索框双向裁切出视口。
	emptyHost := ui.Column().Key(st.kp+"-empty-host").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
	hostSize := emptyHost.Size()
	availHFn := func() float32 {
		if h := hostSize.Get().Height; h > 0 {
			return h
		}
		return max(float32(0), panelReadFloat(st.view.Height)-72)
	}
	shortMemo := ui.NewMemo(func() bool {
		h := availHFn()
		return h > 0 && h < 210
	})
	emptyHost.Children(func() {
		layout.NativeScroll(
			st.kp+"-empty-scroll",
			nil,
			layout.NativeScrollOptions{Grow: true, DisableBounce: true},
			func() {
				ui.Column().Key(st.kp+"-empty").Style(
					s.Width(s.Fill), s.Align(s.Center),
					s.MinHeight(func() s.Length { return s.Px(availHFn()) }),
					s.Dynamic(func() s.Attr {
						if shortMemo.Get() {
							return s.Of(s.Justify(s.Start), s.Padding(theme.Space10, theme.Space16), s.Gap(theme.Space8))
						}
						return s.Of(s.Justify(s.Center), s.Padding(theme.Space16), s.Gap(theme.Space12))
					}),
				).Children(func() {
					ui.Icon(icons.Compass).Style(
						s.Width(24), s.Height(24),
						s.TextColor(panelColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
					)
					ui.Text(panelLocFn(locales.Messages.BrowserEmptyTitle)).Style(
						s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold),
						s.TextColor(panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
					)
					ui.Show(func() bool { return !shortMemo.Get() }, func() {
						ui.Text(panelLocFn(locales.Messages.BrowserEmptySubtitle)).Style(
							s.FontSize(theme.FontCaption),
							s.TextColor(panelColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
							s.TextAlign(s.Center), s.MaxWidth(400),
						)
					})
					ui.Row().Key(st.kp+"-empty-search").Style(s.Width(s.Fill), s.MaxWidth(400), s.MinWidth(0)).Children(func() {
						_, _ = form.TextField(form.TextFieldSpec{
							BoxKey:      st.kp + "-empty-box",
							InputKey:    st.kp + "-empty-in",
							Value:       st.addrDraftSig,
							Label:       locales.BrowserAddressPlaceholder,
							Placeholder: locales.BrowserAddressPlaceholder,
							PrefixIcon:  icons.Search,
							Height:      theme.HeightLG,
							CardBg:      true,
							AutoFocus:   autoFocus,
							Ref:         st.emptyAddrEl,
							OnChange: func(_ string) {
								st.addrDirty = true
								st.awaitingNavSync = false
							},
							OnTextKey: func(k ui.TextKey) bool {
								if k.Key == ui.KeyEnter {
									st.consumePendingNewTab()
									st.navigateFromOmnibox(st.addrDraftSig.Peek(), true)
									return true
								}
								return false
							},
						})
					})

					type emptyBmKey struct {
						draft string
						rev   uint64
					}
					ui.DynamicOn(func() emptyBmKey {
						return emptyBmKey{draft: st.addrDraftSig.Get(), rev: st.bookmarkRev.Get()}
					}, func(k emptyBmKey) {
						bookmarks := panelMatchBookmarks(st.surfaceState.Settings, k.draft, 8)
						if len(bookmarks) == 0 {
							return
						}
						ui.Row().Key(st.kp+"-empty-bookmarks").Style(
							s.MaxWidth(400), s.Wrap(true), s.Justify(s.Center), s.Gap(theme.Space6),
						).Children(func() {
							for i, bm := range bookmarks {
								b := bm
								action.Button(action.ButtonSpec{
									Key:     st.kp + "-bm-chip-" + panelBookmarkKey(b, i),
									Label:   func() string { return panelFirstNonEmpty(b.Title, b.URL) },
									Icon:    icons.Globe,
									Tone:    action.ToneOutline,
									Size:    action.SizeXS,
									OnClick: func() { st.navigateFromOmnibox(b.URL, true) },
								})
							}
						})
					})
				})
			},
		)
	})
}

func (st *browserPanelState) buildAddressSuggestRow(stateMemo *ui.Memo[*browserPanelSnap]) {
	r := st.r
	type suggestKey struct {
		hasTab, locked bool
		draft, curURL  string
		bmRev          uint64
		histCount      int
	}
	ui.DynamicOn(func() suggestKey {
		snap := stateMemo.Get()
		return suggestKey{
			hasTab:    snap.activeTab != nil,
			locked:    snap.agentLock.Locked,
			draft:     st.addrDraftSig.Get(),
			curURL:    snap.curURL,
			bmRev:     st.bookmarkRev.Get(),
			histCount: len(st.history),
		}
	}, func(sk suggestKey) {
		if !sk.hasTab || sk.locked || sk.draft == "" || sk.draft == sk.curURL {
			return
		}
		bmHits := panelMatchBookmarks(st.surfaceState.Settings, sk.draft, 5)
		seenURLs := make(map[string]bool, len(bmHits))
		for _, bm := range bmHits {
			seenURLs[strings.ToLower(strings.TrimSpace(bm.URL))] = true
		}
		var histHits []panelHistoryEntry
		if remain := 5 - len(bmHits); remain > 0 {
			histHits = st.matchHistory(sk.draft, remain, seenURLs)
		}
		if len(bmHits) == 0 && len(histHits) == 0 {
			return
		}

		ui.Row().Key(st.kp+"-addr-suggest").Style(
			s.Width(s.Fill), s.Padding(theme.Space4, theme.Space8), s.Gap(theme.Space6),
			s.Align(s.Center), s.Wrap(true), s.BorderWidth(0, 0, 1, 0),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Background(cur.Sidebar), s.BorderColor(cur.LineSoft))
			}),
		).Children(func() {
			for i, bm := range bmHits {
				b := bm
				action.Button(action.ButtonSpec{
					Key:     st.kp + "-sug-bm-" + panelBookmarkKey(b, i),
					Label:   func() string { return panelFirstNonEmpty(b.Title, b.URL) },
					Icon:    icons.StarFilled,
					Tone:    action.ToneGhost,
					Size:    action.SizeXS,
					OnClick: func() { st.navigateFromOmnibox(b.URL, st.consumePendingNewTab()) },
				})
			}
			for i, item := range histHits {
				h := item
				action.Button(action.ButtonSpec{
					Key:     fmt.Sprintf("%s-sug-hist-%d-%s", st.kp, i, panelSanitizeKey(h.URL)),
					Label:   func() string { return panelFirstNonEmpty(h.Title, h.URL) },
					Icon:    icons.Clock,
					Tone:    action.ToneGhost,
					Size:    action.SizeXS,
					OnClick: func() { st.navigateFromOmnibox(h.URL, st.consumePendingNewTab()) },
				})
			}
		})
	})
}

func (st *browserPanelState) buildMoreToolsPopover(
	stateMemo *ui.Memo[*browserPanelSnap],
	inspectActiveMemo *ui.Memo[bool],
) {
	// 因为原生视图架构已移除旧壳 PanelConsumesEscape，此处保持 HandleEscape=false，
	// 交由 overlay.Popover 默认注册 OverlayShortcut(KeyEscape) 消费 Esc 并与 OnPressOutside 共享 closeOnce。
	overlay.Popover(overlay.PopoverSpec{
		Key:       st.kp + "-more-popover",
		Anchor:    st.moreAnchor,
		Placement: overlay.PlacementBottom,
		Align:     overlay.AlignEnd,
		Width:     204,
		Label:     locales.CommonMore,
		OnClose: func() {
			st.moreMenuOpen = false
			st.bumpOverlay()
		},
		Body: func(_ ui.Element) {
			curM := panelLocNow()
			snap := stateMemo.Peek()
			overlay.MenuItem(overlay.MenuItemSpec{
				Key:   st.kp + "-more-vp",
				Title: curM.BrowserViewportLabel(),
				Icon:  icons.Monitor,
				OnClick: func() {
					st.moreMenuOpen = false
					st.viewportMenuOpen = true
					st.syncCustomViewportDraft(stateMemo.Peek().curVP)
					st.bumpOverlay()
				},
			})
			overlay.MenuItem(overlay.MenuItemSpec{
				Key:      st.kp + "-more-inspect",
				Title:    curM.BrowserInspect(),
				Icon:     icons.Telescope,
				Selected: inspectActiveMemo.Get,
				OnClick: func() {
					st.moreMenuOpen = false
					st.bumpOverlay()
					st.toggleInspect("")
				},
			})
			overlay.MenuItem(overlay.MenuItemSpec{
				Key:   st.kp + "-more-devtools",
				Title: curM.BrowserDevTools(),
				Icon:  icons.Code2,
				OnClick: func() {
					st.moreMenuOpen = false
					st.bumpOverlay()
					if !stateMemo.Peek().agentLock.Locked {
						st.sendAction("open_devtools", "", "", nil, false, nil)
					}
				},
			})
			overlay.MenuSeparator()
			overlay.MenuItem(overlay.MenuItemSpec{
				Key:      st.kp + "-more-ext-open",
				Title:    curM.BrowserOpenExternal(),
				Icon:     icons.ExternalLink,
				Disabled: snap.curURL == "",
				OnClick: func() {
					st.moreMenuOpen = false
					st.bumpOverlay()
					st.openExternal()
				},
			})
		},
	})
}

func (st *browserPanelState) buildViewportPopover(
	compactMemo *ui.Memo[bool],
	stateMemo *ui.Memo[*browserPanelSnap],
) {
	r := st.r
	ink := panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := panelColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := panelColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	anchor := st.viewportAnchor
	if compactMemo != nil && compactMemo.Peek() && st.moreAnchor.Valid() {
		anchor = st.moreAnchor
	}

	// 同上：保持 HandleEscape=false，交由 overlay.Popover 默认注册 OverlayShortcut(KeyEscape) 消费 Esc。
	overlay.Popover(overlay.PopoverSpec{
		Key:       st.kp + "-vp-popover",
		Anchor:    anchor,
		Placement: overlay.PlacementBottom,
		Align:     overlay.AlignEnd,
		Width:     244,
		Label:     locales.BrowserViewportLabel,
		OnClose: func() {
			st.viewportMenuOpen = false
			st.bumpOverlay()
		},
		Body: func(_ ui.Element) {
			curM := panelLocNow()
			presets := []struct {
				preset string
				label  string
			}{
				{panelViewportResponsive, curM.BrowserViewportResponsive()},
				{panelViewportDesktop, curM.BrowserViewportDesktop()},
				{panelViewportTablet, curM.BrowserViewportTablet()},
				{panelViewportMobile, curM.BrowserViewportMobile()},
			}
			for _, item := range presets {
				pr := item.preset
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:      st.kp + "-vp-" + pr,
					Title:    item.label,
					Selected: func() bool { return stateMemo.Get().curVP.Preset == pr },
					OnClick: func() {
						if snap := stateMemo.Peek(); snap.activeTab != nil {
							st.applyViewport(pluginapi.BrowserViewportSpec{
								Preset: pr,
								Zoom:   snap.curVP.Zoom,
							})
						}
						st.viewportMenuOpen = false
						st.bumpOverlay()
					},
				})
			}
			overlay.MenuSeparator()
			applyCustom := func() {
				w, wErr := strconv.Atoi(strings.TrimSpace(st.vpCustomWSig.Peek()))
				h, hErr := strconv.Atoi(strings.TrimSpace(st.vpCustomHSig.Peek()))
				if wErr != nil || hErr != nil || w <= 0 || h <= 0 {
					return
				}
				snap := stateMemo.Peek()
				if snap.activeTab == nil {
					return
				}
				norm := panelNormalizeViewport(pluginapi.BrowserViewportSpec{
					Preset: panelViewportCustom,
					Width:  w,
					Height: h,
					Zoom:   snap.curVP.Zoom,
				})
				st.vpCustomWSig.Set(strconv.Itoa(norm.Width))
				st.vpCustomHSig.Set(strconv.Itoa(norm.Height))
				st.applyViewport(norm)
				st.viewportMenuOpen = false
				st.bumpOverlay()
			}

			ui.Column().Key(st.kp+"-vp-custom-box").Style(
				s.Width(s.Fill), s.Padding(theme.Space6, theme.Space8), s.Gap(theme.Space6),
			).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
					ui.Text(panelLocFn(locales.Messages.BrowserViewportCustom)).Style(
						s.FontSize(theme.FontCaption), s.TextColor(inkMuted), s.Grow(1),
					)
					ui.Text(func() string {
						vp := stateMemo.Get().curVP
						if vp.Preset == panelViewportCustom && vp.Width > 0 && vp.Height > 0 {
							return fmt.Sprintf("%d×%d", vp.Width, vp.Height)
						}
						return ""
					}).Style(s.FontSize(theme.FontLabel), s.TextColor(inkFaint))
				})
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space4)).Children(func() {
					ui.Box().Style(s.Width(68)).Children(func() {
						_, _ = form.TextField(form.TextFieldSpec{
							BoxKey:      st.kp + "-vp-w-box",
							InputKey:    st.kp + "-vp-w-in",
							Value:       st.vpCustomWSig,
							Label:       func() string { return "W" },
							Placeholder: func() string { return "1280" },
							Height:      theme.HeightXS,
							FontSize:    theme.FontCaption,
							CardBg:      true,
							OnTextKey: func(k ui.TextKey) bool {
								if k.Key == ui.KeyEnter {
									applyCustom()
									return true
								}
								return false
							},
						})
					})
					ui.Text("×").Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.NoShrink(true))
					ui.Box().Style(s.Width(68)).Children(func() {
						_, _ = form.TextField(form.TextFieldSpec{
							BoxKey:      st.kp + "-vp-h-box",
							InputKey:    st.kp + "-vp-h-in",
							Value:       st.vpCustomHSig,
							Label:       func() string { return "H" },
							Placeholder: func() string { return "800" },
							Height:      theme.HeightXS,
							FontSize:    theme.FontCaption,
							CardBg:      true,
							OnTextKey: func(k ui.TextKey) bool {
								if k.Key == ui.KeyEnter {
									applyCustom()
									return true
								}
								return false
							},
						})
					})
					action.Button(action.ButtonSpec{
						Key:     st.kp + "-vp-apply",
						Label:   panelLocFn(locales.Messages.BrowserViewportApply),
						Tone:    action.ToneOutline,
						Size:    action.SizeXS,
						OnClick: applyCustom,
					})
				})
			})
			overlay.MenuSeparator()
			ui.Row().Key(st.kp+"-zoom-row").Style(
				s.Width(s.Fill), s.Padding(theme.Space6, theme.Space8), s.Align(s.Center), s.Gap(theme.Space6),
			).Children(func() {
				ui.Text(panelLocFn(locales.Messages.BrowserZoomLabel)).Style(
					s.FontSize(theme.FontCaption), s.TextColor(inkMuted), s.Grow(1),
				)
				updateZoom := func(delta float64) {
					if snap := stateMemo.Peek(); snap.activeTab != nil {
						st.applyViewport(pluginapi.BrowserViewportSpec{
							Preset: snap.curVP.Preset,
							Width:  snap.curVP.Width,
							Height: snap.curVP.Height,
							Zoom:   snap.curVP.Zoom + delta,
						})
					}
				}
				action.IconButton(action.IconSpec{
					Key:      st.kp + "-zoom-out",
					Icon:     icons.Minus,
					Label:    func() string { return "-" },
					Size:     theme.HeightXS,
					IconSize: 12,
					OnClick:  func() { updateZoom(-0.1) },
				})
				ui.Text(func() string { return panelZoomPercent(stateMemo.Get().curVP) }).Style(
					s.FontSize(theme.FontCaption), s.TextColor(ink),
				)
				action.IconButton(action.IconSpec{
					Key:      st.kp + "-zoom-in",
					Icon:     icons.Plus,
					Label:    func() string { return "+" },
					Size:     theme.HeightXS,
					IconSize: 12,
					OnClick:  func() { updateZoom(0.1) },
				})
			})
		},
	})
}
