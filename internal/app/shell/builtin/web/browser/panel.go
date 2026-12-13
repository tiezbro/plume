// panel.go 实现 plume.browser 的 PanelTabContributor 与 PanelTabMetaProvider：
// 会话多标签条、空页居中搜索+书签入口 vs 跳转顶部转圈、WebView 视口渲染、弹出/收回按原地址重载与崩溃恢复态。
package browser

import (
	"fmt"
	"runtime"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/web/browser"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

type browserViewportKey struct {
	hasTab, crashed, loadingStage, shown bool
	tabID, fallbackTitle, fallbackURL    string
	wv                                   *mygo.WebView
	vpPreset                             domain.ViewportPreset
	vpW, vpH                             int
}

// PanelSpecs 声明右侧多标签面板中的内置浏览器入口（无会话也可使用）。
func (p *Plugin) PanelSpecs(m locales.Messages) []stateplugins.PluginPanelSpec {
	if !p.enabled.Load() {
		return nil
	}
	hint := "⌘ ⇧ B"
	if runtime.GOOS != "darwin" {
		hint = "Ctrl+Shift+B"
	}
	return []stateplugins.PluginPanelSpec{{
		Kind: domain.PanelKind, Title: m.BrowserPanelTitle(), Description: m.BrowserPanelDesc(),
		Icon: icons.Compass, ShortcutHint: hint, TailKey: ui.KeyB, Multiple: false, Order: 20,
	}}
}

// PanelTabMeta 为右侧面板顶栏提供当前活跃网页标题。
func (p *Plugin) PanelTabMeta(_ int, kind string, m locales.Messages) (stateplugins.PanelTabMeta, bool) {
	if kind != domain.PanelKind || p.app == nil {
		return stateplugins.PanelTabMeta{}, false
	}
	for _, t := range p.mgr.ListTabs(p.app.ActiveSessionID()) {
		if t.ActiveForUser && strings.TrimSpace(t.Title) != "" {
			return stateplugins.PanelTabMeta{Title: t.Title}, true
		}
	}
	return stateplugins.PanelTabMeta{Title: m.BrowserPanelTitle()}, true
}

// CleanupPanelTab 在关闭浏览器面板标签时清理弹出状态跟踪（会话标签页随 LRU/删会话管理）。
func (p *Plugin) CleanupPanelTab(tabID int, kind string) {
	if kind != domain.PanelKind {
		return
	}
	delete(p.popoutState, tabID)
	p.viewportMenuOpen = false
	p.moreMenuOpen = false
	p.inspectActive = false
	p.stopInspectPoller()
	p.bumpOverlay()
	p.bumpInspect()
	p.bumpPanel()
}

// PanelConsumesEscape 优先响应 Esc 关闭视口/更多下拉菜单或退出元素检查模式。
func (p *Plugin) PanelConsumesEscape(_ int, kind string) bool {
	if kind != domain.PanelKind {
		return false
	}
	menuWas, inspWas := p.viewportMenuOpen || p.moreMenuOpen, p.inspectActive
	p.viewportMenuOpen, p.moreMenuOpen, p.inspectActive = false, false, false
	if menuWas {
		p.bumpOverlay()
	}
	if inspWas {
		p.stopInspectPoller()
		p.bumpInspect()
	}
	return menuWas || inspWas
}

// BuildPanelBody 渲染内置浏览器面板主体（常驻标签条/工具栏/地址栏/星标与按结构键切换的视口容器）。
func (p *Plugin) BuildPanelBody(_ locales.Messages, req stateplugins.PanelBodyReq) {
	if !p.enabled.Load() {
		return
	}
	p.ensureSignals()
	c, r := ui.Current(), theme.Reader()

	sid := firstNonEmptyString(req.SessionID, req.OwnerSessionID)
	if sid == "" && p.app != nil {
		sid = p.app.ActiveSessionID()
	}

	// 检测「弹出独立窗 / 收回主面板」或窗口工厂切换并销毁旧窗口句柄。
	factoryChanged := p.driver.BindSessionFactory(sid, req.Popout, req.WindowID, req.NewWebView)
	prevPopout, seenPopout := p.popoutState[req.TabID]
	p.popoutState[req.TabID] = req.Popout
	if (seenPopout && prevPopout != req.Popout) || factoryChanged {
		p.mgr.UnloadSessionHandles(sid)
	}

	if req.Shown {
		mod := ui.Cmd
		if runtime.GOOS != "darwin" {
			mod = ui.Ctrl
		}
		ui.Shortcut(mod, ui.KeyT, func() {
			if !p.enabled.Load() || !p.isBrowserPanelFocusedOrActive() {
				return
			}
			targetSID := sid
			if popSID := p.focusedBrowserPopoutSession(); popSID != "" {
				targetSID = popSID
			}
			if p.mgr.AgentLock(targetSID).Locked {
				return
			}
			p.startNewBlankTab(targetSID)
		})
	}

	notifVer := ui.NewSignal(p.uiNotif.Version())
	ui.OnCleanup(p.uiNotif.Watch(c, func() {
		p.drainPendingInspect()
		notifVer.Set(p.uiNotif.Version())
	}))

	stateMemo := ui.NewMemo(func() *browserPanelSnap {
		_ = p.panelRev.Get()
		_ = notifVer.Get()
		return p.samplePanelSnap(sid, req.Shown)
	})
	vpMemo := ui.NewMemo(func() browserViewportKey {
		st := stateMemo.Get()
		if st.activeTab == nil {
			return browserViewportKey{}
		}
		loadingStage := st.handle == nil && (st.activeTab.Creating || (!st.activeTab.Loaded && req.Shown))
		vk := browserViewportKey{
			hasTab: true, tabID: st.activeTab.ID, crashed: st.crashed, loadingStage: loadingStage,
			wv: st.wv, shown: req.Shown,
			vpPreset: st.activeTab.Viewport.Preset, vpW: st.activeTab.Viewport.Width, vpH: st.activeTab.Viewport.Height,
		}
		if st.wv == nil || !req.Shown {
			vk.fallbackTitle, vk.fallbackURL = st.activeTab.Title, st.activeTab.URL
		}
		return vk
	})

	ui.Column().Key(fmt.Sprintf("browser-panel-%d-%s", req.TabID, sid)).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })), s.Overflow(s.Clip),
	).Children(func() {
		p.buildInnerTabStrip(r, sid, stateMemo)
		p.buildToolbar(r, c, sid, req.CWD, req.PanelW, stateMemo)
		// 跳转/建页/懒重载中展示顶部细进度提示条。
		ui.Show(func() bool {
			st := stateMemo.Get()
			return st.activeTab != nil && (st.loading || st.activeTab.Creating || (!st.activeTab.Loaded && req.Shown))
		}, func() {
			ui.Row().Key("browser-loading-"+sid).Style(
				s.Width(s.Fill), s.Height(2), s.NoShrink(true),
				s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent.Alpha(0.75) })),
			)
		})
		ui.DynamicOn(vpMemo.Get, func(vk browserViewportKey) {
			if !vk.hasTab {
				p.buildEmptyStartView(r, c, sid, req.CWD, req.PanelH)
				return
			}
			p.buildWebViewViewport(r, sid, vk, stateMemo)
		})
		p.buildBottomActionDock(r, sid, stateMemo)
	})
}

// buildBottomActionDock 在浏览器视口底部正中渲染统一克制的悬浮控制胶囊：
// Agent 独占操作期间展示极简红色「停止」胶囊，非锁定态按需展示轻盈「选取元素」或「已选元素」浮囊。
func (p *Plugin) buildBottomActionDock(
	r ui.Reader[theme.Palette],
	sessionID string, stateMemo *ui.Memo[*browserPanelSnap],
) {
	type bottomDockKey struct {
		locked        bool
		inspectActive bool
		card          *InspectCapture
	}
	dockMemo := ui.NewMemo(func() bottomDockKey {
		locked := stateMemo.Get().agentLock.Locked
		_ = p.inspectRev.Get()
		if locked {
			return bottomDockKey{locked: true}
		}
		return bottomDockKey{
			inspectActive: p.inspectActive,
			card:          p.inspectCard,
		}
	})

	ui.DynamicOn(dockMemo.Get, func(dk bottomDockKey) {
		if !dk.locked && !dk.inspectActive && dk.card == nil {
			return
		}
		ui.Row().Key("browser-bottom-dock-"+sessionID).Style(
			s.Width(s.Fill), s.NoShrink(true),
			s.Justify(s.Center), s.Align(s.Center),
			s.Padding(theme.Space8, theme.Space12, theme.Space16, theme.Space12),
			s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
		).Children(func() {
			if dk.locked {
				pillWrap := ui.Box().Key("browser-agent-stop-wrap-" + sessionID).Style(
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(s.Radius(cur.RPill), theme.DialogShadowAttr(cur.DarkMix))
					}),
				)
				theme.ApplyMotion(pillWrap, motion.ToastSpec())
				pillWrap.Children(func() {
					action.Button(action.ButtonSpec{
						Key:      "browser-agent-stop-" + sessionID,
						Label:    locFn(locales.Messages.CommonStop),
						Tooltip:  locFn(locales.Messages.BrowserAgentStopTakeover),
						Icon:     icons.Stop,
						IconSize: 13,
						Tone:     action.ToneDanger,
						Size:     action.SizeXL,
						Pill:     true,
						OnClick:  func() { p.stopAgentAndUnlock(sessionID) },
					})
				})
				return
			}
			p.buildInspectDockPill(r, sessionID, stateMemo, dk.inspectActive, dk.card)
		})
	})
}

func (p *Plugin) buildInnerTabStrip(
	r ui.Reader[theme.Palette],
	sessionID string, stateMemo *ui.Memo[*browserPanelSnap],
) {
	controlCursor := theme.ControlCursor()
	lockedMemo := ui.NewMemo(func() bool { return stateMemo.Get().agentLock.Locked })
	tabIDsMemo := ui.NewMemoFunc(func() []string {
		tabs := stateMemo.Get().tabs
		ids := make([]string, len(tabs))
		for i, t := range tabs {
			ids[i] = t.ID
		}
		return ids
	}, slices.Equal)
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })

	ui.Row().Key("browser-tabs-"+sessionID).Style(
		s.Width(s.Fill), s.Height(32), s.NoShrink(true),
		s.Padding(0, theme.Space8), s.Gap(theme.Space4), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Of(s.BorderColor(cur.LineSoft), s.Background(cur.Sidebar)) }),
	).Children(func() {
		ui.For(tabIDsMemo, func(id string) string { return id }, func(tabID string) {
			findTab := func(tabs []domain.TabInfo) (domain.TabInfo, bool) {
				for _, t := range tabs {
					if t.ID == tabID {
						return t, true
					}
				}
				return domain.TabInfo{}, false
			}
			isActiveMemo := ui.NewMemo(func() bool {
				st := stateMemo.Get()
				return st.activeTab != nil && st.activeTab.ID == tabID
			})
			pill := ui.Row().Key("browser-tab-"+tabID).Style(
				s.Height(24), s.MaxWidth(160), s.Padding(0, theme.Space6), s.Gap(theme.Space4),
				s.Align(s.Center), s.BorderWidth(1),
				s.Dynamic(func() s.Attr {
					cur, active, locked := r.Get(), isActiveMemo.Get(), lockedMemo.Get()
					bg, border := s.Transparent, s.Transparent
					if active {
						bg, border = cur.Card, cur.LineSoft
					}
					cursor := controlCursor()
					if locked {
						cursor = s.CursorDefault
					}
					parts := []s.Attr{s.Radius(cur.RBtn), s.BorderColor(border), s.Background(bg), s.Cursor(cursor), theme.HoverAttr(cur.Animating)}
					if !active && !locked {
						parts = append(parts, s.Hover(s.Background(cur.CardHover)))
					}
					return s.Of(parts...)
				}),
			)
			pill.Children(func() {
				ui.Text(func() string {
					if t, ok := findTab(stateMemo.Get().tabs); ok {
						if lbl := strings.TrimSpace(t.Title); lbl != "" {
							return lbl
						}
						return t.URL
					}
					return ""
				}).Style(s.FontSize(theme.FontLabel), s.TextColor(ink), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
				action.IconButton(action.IconSpec{
					Key:        "browser-tab-close-" + tabID,
					Icon:       icons.Close,
					Label:      locFn(locales.Messages.BrowserCloseTab),
					Size:       16,
					IconSize:   10,
					NoTooltip:  true,
					ShrinkZero: true,
					Disabled:   lockedMemo.Get,
					OnClick: func() {
						if stateMemo.Peek().agentLock.Locked {
							return
						}
						_ = p.mgr.CloseTab(sessionID, tabID)
						p.bumpPanel()
					},
				})
			})
			pill.OnClick(func() {
				if stateMemo.Peek().agentLock.Locked {
					return
				}
				t, _ := findTab(stateMemo.Peek().tabs)
				_, _ = p.mgr.SwitchTab(sessionID, tabID, false)
				p.setAddrDraft(sessionID, t.URL)
				delete(p.pendingNewTab, sessionID)
				p.bumpPanel()
			})
		})
		action.IconButton(action.IconSpec{
			Key:        "browser-new-tab-" + sessionID,
			Icon:       icons.Plus,
			Label:      locFn(locales.Messages.BrowserNewTab),
			Tooltip:    locFn(locales.Messages.BrowserNewTab),
			Size:       24,
			IconSize:   13,
			ShrinkZero: true,
			Disabled:   lockedMemo.Get,
			OnClick:    func() { p.startNewBlankTab(sessionID) },
		})
	})
}

func (p *Plugin) buildEmptyStartView(r ui.Reader[theme.Palette], c *ui.Context, sessionID, cwd string, initPanelH float32) {
	draftSig := p.addrDraftSig(sessionID, "")
	autoFocus := p.addrFocused[sessionID]
	if autoFocus {
		p.addrFocused[sessionID] = false
	}
	emptyEl := p.emptyAddrEls[sessionID]
	if emptyEl == nil {
		emptyEl = new(ui.Element)
		p.emptyAddrEls[sessionID] = emptyEl
	}
	ui.Watch(p.focusRev.Get, func(_, _ uint64) {
		if !p.addrFocused[sessionID] {
			return
		}
		p.addrFocused[sessionID] = false
		c.Post(func() {
			if emptyEl.Valid() {
				emptyEl.Focus()
			}
		})
	})

	// 因为面板宽度可拖拽（窄至 260–280，宽可弹出独立窗）且高度受分窗压缩，
	// 外层承载原生滚动并在矮面板（可用高 < 210）切换顶对齐紧凑布局 + 隐藏次要副标题，
	// 保证即使收藏多条书签也不会把标题或搜索框双向裁切出视口。
	emptyHost := ui.Column().Key("browser-empty-host-"+sessionID).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
	hostSize := emptyHost.Size()
	availHFn := func() float32 {
		if h := hostSize.Get().Height; h > 0 {
			return h
		}
		return max(float32(0), initPanelH-72)
	}
	shortMemo := ui.NewMemo(func() bool {
		h := availHFn()
		return h > 0 && h < 210
	})
	emptyHost.Children(func() {
		layout.NativeScroll("browser-empty-scroll-"+sessionID, nil, layout.NativeScrollOptions{Grow: true, DisableBounce: true}, func() {
			ui.Column().Key("browser-empty-"+sessionID).Style(
				s.Width(s.Fill), s.Align(s.Center),
				s.MinHeight(func() s.Length { return s.Px(availHFn()) }),
				s.Dynamic(func() s.Attr {
					if shortMemo.Get() {
						return s.Of(s.Justify(s.Start), s.Padding(theme.Space10, theme.Space16), s.Gap(theme.Space8))
					}
					return s.Of(s.Justify(s.Center), s.Padding(theme.Space16), s.Gap(theme.Space12))
				}),
			).Children(func() {
				ui.Icon(icons.Compass).Style(s.Width(24), s.Height(24), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })))
				ui.Text(locFn(locales.Messages.BrowserEmptyTitle)).Style(
					s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				)
				ui.Show(func() bool { return !shortMemo.Get() }, func() {
					ui.Text(locFn(locales.Messages.BrowserEmptySubtitle)).Style(
						s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
						s.TextAlign(s.Center), s.MaxWidth(400),
					)
				})
				ui.Row().Key("browser-empty-search-"+sessionID).Style(s.Width(s.Fill), s.MaxWidth(400), s.MinWidth(0)).Children(func() {
					_, _ = form.TextField(form.TextFieldSpec{
						BoxKey:      "browser-empty-box-" + sessionID,
						InputKey:    "browser-empty-in-" + sessionID,
						Value:       draftSig,
						Label:       locales.BrowserAddressPlaceholder,
						Placeholder: locales.BrowserAddressPlaceholder,
						PrefixIcon:  icons.Search,
						Height:      theme.HeightLG,
						CardBg:      true,
						AutoFocus:   autoFocus,
						Ref:         emptyEl,
						OnChange:    func(v string) { p.addrDrafts[sessionID] = v },
						OnTextKey: func(k ui.TextKey) bool {
							if k.Key == ui.KeyEnter {
								p.consumePendingNewTab(sessionID)
								p.navigateFromOmnibox(locNow(), sessionID, cwd, draftSig.Peek(), true)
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
				ui.DynamicOn(func() emptyBmKey { return emptyBmKey{draftSig.Get(), p.bookmarkRev.Get()} }, func(k emptyBmKey) {
					bookmarks := p.settings.MatchBookmarks(k.draft, 8)
					if len(bookmarks) == 0 {
						return
					}
					ui.Row().Key("browser-empty-bookmarks-"+sessionID).Style(
						s.MaxWidth(400), s.Wrap(true), s.Justify(s.Center), s.Gap(theme.Space6),
					).Children(func() {
						for _, bm := range bookmarks {
							b := bm
							action.Button(action.ButtonSpec{
								Key:     "browser-bm-chip-" + b.ID,
								Label:   func() string { return b.Title },
								Icon:    icons.Globe,
								Tone:    action.ToneOutline,
								Size:    action.SizeXS,
								OnClick: func() { p.navigateFromOmnibox(locNow(), sessionID, cwd, b.URL, true) },
							})
						}
					})
				})
			})
		})
	})
}

func (p *Plugin) buildWebViewViewport(
	r ui.Reader[theme.Palette],
	sessionID string, vk browserViewportKey, stateMemo *ui.Memo[*browserPanelSnap],
) {
	if vk.crashed {
		ui.Column().Key("browser-crash-"+vk.tabID).Style(
			s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Justify(s.Center), s.Align(s.Center), s.Gap(theme.Space12), s.Padding(theme.Space24),
		).Children(func() {
			ui.Icon(icons.TriangleAlert).Style(s.Width(24), s.Height(24), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })))
			ui.Text(locFn(locales.Messages.BrowserCrashTitle)).Style(
				s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
			)
			action.Button(action.ButtonSpec{
				Key:   "browser-crash-reload-" + vk.tabID,
				Label: locFn(locales.Messages.BrowserCrashReload),
				Icon:  icons.RefreshCw,
				Tone:  action.TonePrimary,
				Size:  action.SizeSM,
				OnClick: func() {
					if mp, ok := stateMemo.Peek().handle.(*mygoPage); ok {
						mp.RecoverCrash()
					}
				},
			})
		})
		return
	}
	if vk.wv != nil && !vk.wv.IsDestroyed() && vk.shown {
		if mp, ok := stateMemo.Peek().handle.(*mygoPage); ok && mp.WebView() == vk.wv {
			mp.SetMounted(true)
			ui.OnCleanup(func() { mp.SetMounted(false) })
		}
		ui.Column().Key("browser-wv-stage-"+vk.tabID).Style(
			s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Center),
			s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Sidebar })),
		).Children(func() {
			el := ui.WebView(vk.wv).Key("browser-wv-" + vk.tabID)
			if vk.vpPreset != domain.ViewportResponsive && vk.vpW > 0 && vk.vpH > 0 {
				el.Style(
					s.Width(float32(vk.vpW)), s.Height(float32(vk.vpH)), s.BorderWidth(1),
					s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
				)
			} else {
				el.Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
			}
		})
		return
	}
	// 后台建页中或休眠懒重载中展示加载占位，无原生 WebView 或隐藏时优雅降级占位（零 panic）。
	colKey, spec := "browser-fallback-"+vk.tabID, feedback.EmptySpec{
		Key:      "browser-fallback-empty-" + sessionID,
		Icon:     icons.Compass,
		Title:    func() string { return vk.fallbackTitle },
		Subtitle: func() string { return vk.fallbackURL + "\n" + locales.BrowserWebViewUnavailable() },
	}
	if vk.loadingStage {
		colKey = "browser-loading-stage-" + vk.tabID
		spec = feedback.EmptySpec{
			Key:      "browser-loading-empty-" + vk.tabID,
			Icon:     icons.Compass,
			Title:    func() string { return firstNonEmptyString(vk.fallbackTitle, vk.fallbackURL) },
			Subtitle: locales.CommonLoading,
		}
	}
	ui.Column().Key(colKey).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Justify(s.Center), s.Align(s.Center), s.Padding(theme.Space24),
	).Children(func() { feedback.EmptyState(spec) })
}

func (p *Plugin) buildMoreToolsPopover(
	sessionID string, stateMemo *ui.Memo[*browserPanelSnap], inspectActiveMemo *ui.Memo[bool],
) {
	overlay.Popover(overlay.PopoverSpec{
		Key:          "browser-more-popover",
		Anchor:       p.moreAnchor,
		Placement:    overlay.PlacementBottom,
		Align:        overlay.AlignEnd,
		Width:        204,
		HandleEscape: true,
		Label:        func() string { return locNow().CommonMore() },
		OnClose: func() {
			p.moreMenuOpen = false
			p.bumpOverlay()
		},
		Body: func(_ ui.Element) {
			curM := locNow()
			st := stateMemo.Peek()
			overlay.MenuItem(overlay.MenuItemSpec{
				Key:   "browser-more-vp",
				Title: curM.BrowserViewportLabel(),
				Icon:  icons.Monitor,
				OnClick: func() {
					p.moreMenuOpen = false
					p.viewportMenuOpen = true
					p.syncCustomViewportDraft(stateMemo.Peek().curVP)
					p.bumpOverlay()
				},
			})
			overlay.MenuItem(overlay.MenuItemSpec{
				Key:      "browser-more-inspect",
				Title:    curM.BrowserInspect(),
				Icon:     icons.Telescope,
				Selected: inspectActiveMemo.Get,
				OnClick: func() {
					p.moreMenuOpen = false
					p.bumpOverlay()
					p.toggleInspectMode(sessionID, stateMemo.Peek().handle)
				},
			})
			overlay.MenuItem(overlay.MenuItemSpec{
				Key:   "browser-more-devtools",
				Title: curM.BrowserDevTools(),
				Icon:  icons.Code2,
				OnClick: func() {
					p.moreMenuOpen = false
					p.bumpOverlay()
					if mp, ok := stateMemo.Peek().handle.(*mygoPage); ok {
						mp.ToggleDevTools()
					}
				},
			})
			overlay.MenuSeparator()
			overlay.MenuItem(overlay.MenuItemSpec{
				Key:      "browser-more-ext-open",
				Title:    curM.BrowserOpenExternal(),
				Icon:     icons.ExternalLink,
				Disabled: st.curURL == "",
				OnClick: func() {
					p.moreMenuOpen = false
					p.bumpOverlay()
					p.openExternalFromToolbar(stateMemo.Peek())
				},
			})
		},
	})
}
