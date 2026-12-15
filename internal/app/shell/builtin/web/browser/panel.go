// panel.go 实现 plume.browser 的 PanelTabContributor 与 PanelTabMetaProvider：
// 会话多标签条、空页居中搜索+书签入口 vs 跳转顶部转圈、WebView 视口渲染、弹出/收回按原地址重载与崩溃恢复态。
package browser

import (
	"fmt"
	"runtime"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/web/browser"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

type browserViewportOverlayKey struct {
	mode                 string // "" | "empty" | "crashed" | "loaderr" | "loading" | "fallback"
	tabID, fallbackTitle string
	fallbackURL          string
	loadErr, loadErrURL  string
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

// PanelTabMeta 为右侧面板顶栏与独立弹出窗顶栏提供平级内联网页标签投影、真实标题、Favicon/站点徽章与局部监听。
func (p *Plugin) PanelTabMeta(tabID int, kind string, m locales.Messages) (stateplugins.PanelTabMeta, bool) {
	if kind != domain.PanelKind || p.app == nil {
		return stateplugins.PanelTabMeta{}, false
	}
	sid := p.resolveSessionForPanelTab(tabID)
	return p.buildInlineTabsMeta(tabID, sid, m), true
}

// CleanupPanelTab 在关闭浏览器面板标签或关闭独立浏览器弹出窗时彻底静音并卸载该会话全部 WebView 句柄，
// 防止视频/音频在后台继续发声，同时记录本轮用户主动关闭抑制态避免 Agent 立即强弹。
func (p *Plugin) CleanupPanelTab(tabID int, kind string) {
	if kind != domain.PanelKind {
		return
	}
	delete(p.popoutState, tabID)
	sid := strings.TrimSpace(p.panelTabSessions[tabID])
	delete(p.panelTabSessions, tabID)
	if sid == "" && p.app != nil {
		sid = strings.TrimSpace(p.app.ActiveSessionID())
	}
	if sid != "" && p.mgr != nil {
		poolSID, _ := p.mgr.ResolveActor(sid, "", "")
		p.userDismissedPanel[poolSID] = true
		if !p.hasOtherLiveBrowserPanel(poolSID, tabID) {
			p.mgr.SilenceSessionMedia(poolSID)
			p.mgr.UnloadSessionHandles(poolSID)
		}
	}
	p.viewportMenuOpen = false
	p.moreMenuOpen = false
	p.inspectActive = false
	if p.startPage != nil {
		p.startPage.resetTransient()
	}
	p.stopInspectPoller()
	p.bumpOverlay()
	p.bumpInspect()
	p.bumpPanel()
}

// PanelConsumesEscape 优先响应 Esc 关闭起始页弹窗/编辑态、视口/更多下拉菜单或退出元素检查模式。
func (p *Plugin) PanelConsumesEscape(_ int, kind string) bool {
	if kind != domain.PanelKind {
		return false
	}
	if p.startPage != nil && p.startPage.consumeEscape() {
		return true
	}
	menuWas := p.viewportMenuOpen || p.moreMenuOpen
	inspWas := p.inspectActive
	p.viewportMenuOpen = false
	p.moreMenuOpen = false
	p.inspectActive = false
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

	initSID := firstNonEmptyString(req.SessionID, req.OwnerSessionID)
	if initSID == "" && p.app != nil {
		initSID = p.app.ActiveSessionID()
	}
	initPoolSID, _ := p.mgr.ResolveActor(initSID, "", "")
	if req.TabID > 0 {
		p.panelTabSessions[req.TabID] = initPoolSID
	}
	panelKey := initPoolSID
	if req.TabID > 0 {
		panelKey = fmt.Sprintf("tab-%d", req.TabID)
	}

	notifVer := ui.NewSignal(p.uiNotif.Version())
	ui.OnCleanup(p.uiNotif.Watch(c, func() {
		p.drainPendingInspect()
		notifVer.Set(p.uiNotif.Version())
	}))

	// 动态解析当前面板标签归属的会话池 ID：草稿转正过继为新正式会话时原地平滑切换，
	// 彻底消除静态闭包绑定旧 "_default" 导致的 Agent 不可见或原生 WebView 销毁重建。
	sidMemo := ui.NewMemo(func() string {
		_ = p.panelRev.Get()
		_ = notifVer.Get()
		cur := ""
		if req.TabID > 0 {
			cur = p.resolveSessionForPanelTab(req.TabID)
		}
		if cur == "" {
			cur = firstNonEmptyString(req.SessionID, req.OwnerSessionID)
		}
		if cur == "" && p.app != nil {
			cur = p.app.ActiveSessionID()
		}
		if cur == "" {
			cur = initPoolSID
		}
		poolSID, _ := p.mgr.ResolveActor(cur, "", "")
		return poolSID
	})

	// 面板可见时恢复非用户手动静音页面的音频输出；隐藏/折叠/切走标签或切会话卸载视图时立即静音并暂停全部音视频。
	if req.Shown {
		p.mgr.RestoreSessionMediaMute(initPoolSID)
	} else {
		p.mgr.SilenceSessionMedia(initPoolSID)
	}
	ui.OnCleanup(func() {
		if !p.enabled.Load() || p.mgr == nil {
			return
		}
		poolSID := ui.Untrack(sidMemo.Get)
		// 若用户手动折叠了右侧面板，记录本轮抑制态避免正在运行的 Agent 立即反复强弹。
		if p.app != nil && !p.app.Panels.PanelOpen && len(p.mgr.ActiveAgentSessions(poolSID)) > 0 {
			p.userDismissedPanel[poolSID] = true
		}
		if !p.hasOtherVisibleBrowserSurface(poolSID, req.TabID) {
			p.mgr.SilenceSessionMedia(poolSID)
		}
	})

	// 检测「弹出独立窗 / 收回主面板」或窗口工厂切换并销毁旧窗口句柄。
	factoryChanged := p.driver.BindSessionFactory(initPoolSID, req.Popout, req.WindowID, req.NewWebView)
	prevPopout, seenPopout := p.popoutState[req.TabID]
	p.popoutState[req.TabID] = req.Popout
	if (seenPopout && prevPopout != req.Popout) || factoryChanged {
		p.mgr.UnloadSessionHandles(initPoolSID)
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
			targetSID := sidMemo.Peek()
			if popSID := p.focusedBrowserPopoutSession(); popSID != "" {
				targetSID = popSID
			}
			p.startNewBlankTab(targetSID)
		})
	}

	stateMemo := ui.NewMemo(func() *browserPanelSnap {
		_ = p.panelRev.Get()
		_ = notifVer.Get()
		return p.samplePanelSnap(sidMemo.Get(), req.Shown)
	})
	overlayMemo := ui.NewMemo(func() browserViewportOverlayKey {
		st := stateMemo.Get()
		if st.activeTab == nil {
			return browserViewportOverlayKey{mode: "empty"}
		}
		if st.crashed {
			return browserViewportOverlayKey{mode: "crashed", tabID: st.activeTab.ID}
		}
		if st.loadErr != "" {
			return browserViewportOverlayKey{
				mode: "loaderr", tabID: st.activeTab.ID,
				loadErr: st.loadErr, loadErrURL: st.loadErrURL,
			}
		}
		if st.wv != nil && !st.wv.IsDestroyed() && req.Shown {
			// 已加载且可见的正常网页由底层单一持久 WebView 栈直接承载，零状态覆层重建。
			return browserViewportOverlayKey{}
		}
		mode := "fallback"
		if st.handle == nil && (st.activeTab.Creating || (!st.activeTab.Loaded && req.Shown)) {
			mode = "loading"
		}
		return browserViewportOverlayKey{
			mode:          mode,
			tabID:         st.activeTab.ID,
			fallbackTitle: st.activeTab.Title,
			fallbackURL:   st.activeTab.URL,
		}
	})

	ui.Column().Key("browser-panel-"+panelKey).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })), s.Overflow(s.Clip),
	).Children(func() {
		p.buildToolbar(r, c, panelKey, sidMemo, req.CWD, req.PanelW, req.Shown, stateMemo)
		// 重定向循环熔断提示条置于工具栏与原生视口之间（零重叠，绝不被 WKWebView 盖住；熔断态已停载不会引起加载闪白）。
		ui.Show(func() bool { return stateMemo.Get().redirectLoopBlocked }, func() {
			ui.Row().Key("browser-loop-banner-"+panelKey).Style(
				s.Width(s.Fill), s.NoShrink(true),
				s.Margin(theme.Space4, theme.Space10, theme.Space4, theme.Space10),
				s.Padding(theme.Space6, theme.Space10), s.Gap(theme.Space8), s.Align(s.Center),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(
						s.Radius(cur.RSM), s.BorderWidth(0.5),
						s.Background(cur.Card), s.BorderColor(cur.Warning.Alpha(0.45)),
					)
				}),
			).Children(func() {
				ui.Icon(icons.TriangleAlert).Style(s.Width(14), s.Height(14), s.NoShrink(true),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning })))
				ui.Text(locFn(locales.Messages.BrowserRedirectLoopNotice)).Style(
					s.FontSize(theme.FontCaption), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				)
				action.Button(action.ButtonSpec{
					Key:   "browser-loop-retry-" + panelKey,
					Label: locFn(locales.Messages.BrowserRedirectLoopRetry),
					Tone:  action.ToneOutline,
					Size:  action.SizeXS,
					OnClick: func() {
						p.runToolbarNavAction(stateMemo.Peek().handle, "reload")
						p.bumpPanel()
					},
				})
			})
		})
		// 视口容器：承载单一持久 WebView 栈（ZIndex 0/1/2）与非网页占位态（ZIndex 3），
		// 切标签仅翻转持久槽位层序，彻底消除原生 WKWebView 拔插重建与 100ms 放大跳缩感。
		viewportHost := ui.Box().Key("browser-viewport-host-"+panelKey).Style(
			s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip),
		)
		stageSize := viewportHost.Size()
		viewportHost.Children(func() {
			p.buildPersistentWebViewStack(r, panelKey, sidMemo, req.Shown, stageSize, stateMemo)
			ui.DynamicOn(overlayMemo.Get, func(ok browserViewportOverlayKey) {
				if ok.mode == "" {
					return
				}
				ui.Column().Key("browser-viewport-overlay-"+panelKey+"-"+ok.mode).Style(
					s.Position(s.Absolute), s.Top(0), s.Left(0), s.Width(s.Fill), s.Height(s.Fill), s.ZIndex(3),
					s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
				).Children(func() {
					if ok.mode == "empty" {
						p.buildEmptyStartView(r, c, panelKey, sidMemo, req.CWD, req.PanelH)
						return
					}
					p.buildViewportStateOverlay(r, panelKey, ok, stateMemo)
				})
			})
		})
		p.buildBottomActionDock(r, panelKey, sidMemo, stateMemo)
	})
}

// buildBottomActionDock 在浏览器视口底部正中渲染统一克制的悬浮控制胶囊：
// Agent 独占操作期间展示极简红色「停止」胶囊，非锁定态按需展示轻盈「选取元素」或「已选元素」浮囊。
func (p *Plugin) buildBottomActionDock(
	r ui.Reader[theme.Palette],
	panelKey string, sidMemo *ui.Memo[string], stateMemo *ui.Memo[*browserPanelSnap],
) {
	type bottomDockKey struct {
		locked        bool
		inspectActive bool
		card          *InspectCapture
	}
	dockMemo := ui.NewMemo(func() bottomDockKey {
		st := stateMemo.Get()
		locked := st.activeTabLock.Locked || (st.activeTab == nil && st.agentLock.Locked)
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
		ui.Row().Key("browser-bottom-dock-"+panelKey).Style(
			s.Width(s.Fill), s.NoShrink(true),
			s.Justify(s.Center), s.Align(s.Center),
			s.Padding(theme.Space8, theme.Space12, theme.Space16, theme.Space12),
			s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
		).Children(func() {
			if dk.locked {
				pillWrap := ui.Box().Key("browser-agent-stop-wrap-" + panelKey).Style(
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(s.Radius(cur.RPill), theme.DialogShadowAttr(cur.DarkMix))
					}),
				)
				theme.ApplyMotion(pillWrap, motion.ToastSpec())
				pillWrap.Children(func() {
					action.Button(action.ButtonSpec{
						Key:      "browser-agent-stop-" + panelKey,
						Label:    locFn(locales.Messages.CommonStop),
						Tooltip:  locFn(locales.Messages.BrowserAgentStopTakeover),
						Icon:     icons.Stop,
						IconSize: 15,
						Tone:     action.ToneDanger,
						Size:     action.SizeLG,
						Pill:     true,
						OnClick:  func() { p.stopAgentAndUnlock(sidMemo.Peek()) },
					})
				})
				return
			}
			p.buildInspectDockPill(r, sidMemo.Peek(), stateMemo, dk.inspectActive, dk.card)
		})
	})
}

func (p *Plugin) buildEmptyStartView(r ui.Reader[theme.Palette], c *ui.Context, panelKey string, sidMemo *ui.Memo[string], cwd string, initPanelH float32) {
	initSID := sidMemo.Peek()
	autoFocus := p.addrFocused[initSID]
	if autoFocus {
		p.addrFocused[initSID] = false
	}
	emptyEl := p.emptyAddrEls[initSID]
	if emptyEl == nil {
		emptyEl = new(ui.Element)
		p.emptyAddrEls[initSID] = emptyEl
	}
	ui.Watch(p.focusRev.Get, func(_, _ uint64) {
		curSID := sidMemo.Peek()
		if !p.addrFocused[curSID] {
			return
		}
		p.addrFocused[curSID] = false
		c.Post(func() {
			if emptyEl.Valid() {
				emptyEl.Focus()
			}
		})
	})

	p.startPage.build(r, c, startPageBuildParams{
		PanelKey:    panelKey,
		SessionID:   initSID,
		CWD:         cwd,
		InitPanelH:  initPanelH,
		BookmarkRev: p.bookmarkRev,
		InputEl:     emptyEl,
		AutoFocus:   autoFocus,
		OnSubmit: func(query string) {
			curSID := sidMemo.Peek()
			p.consumePendingNewTab(curSID)
			p.navigateFromOmnibox(locNow(), curSID, cwd, query, true)
		},
	})
}

func (p *Plugin) buildViewportStateOverlay(
	r ui.Reader[theme.Palette],
	sessionID string, ok browserViewportOverlayKey, stateMemo *ui.Memo[*browserPanelSnap],
) {
	if ok.mode == "crashed" {
		ui.Column().Key("browser-crash-"+ok.tabID).Style(
			s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Justify(s.Center), s.Align(s.Center), s.Gap(theme.Space12), s.Padding(theme.Space24),
		).Children(func() {
			ui.Icon(icons.TriangleAlert).Style(s.Width(24), s.Height(24), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })))
			ui.Text(locFn(locales.Messages.BrowserCrashTitle)).Style(
				s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
			)
			action.Button(action.ButtonSpec{
				Key:   "browser-crash-reload-" + ok.tabID,
				Label: locFn(locales.Messages.BrowserCrashReload),
				Icon:  icons.RefreshCw,
				Tone:  action.TonePrimary,
				Size:  action.SizeSM,
				OnClick: func() {
					if mp, isMP := stateMemo.Peek().handle.(*mygoPage); isMP {
						mp.RecoverCrash()
					}
				},
			})
		})
		return
	}
	if ok.mode == "loaderr" {
		ui.Column().Key("browser-loaderr-"+ok.tabID).Style(
			s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Justify(s.Center), s.Align(s.Center), s.Gap(theme.Space8), s.Padding(theme.Space24),
		).Children(func() {
			ui.Icon(icons.TriangleAlert).Style(s.Width(24), s.Height(24), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning })))
			ui.Text(locFn(locales.Messages.BrowserLoadErrorTitle)).Style(
				s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
			)
			detail := ok.loadErr
			if ok.loadErrURL != "" {
				detail = ok.loadErrURL + "\n" + ok.loadErr
			}
			ui.Text(detail).Style(
				s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
			)
			action.Button(action.ButtonSpec{
				Key:   "browser-loaderr-reload-" + ok.tabID,
				Label: locFn(locales.Messages.BrowserCrashReload),
				Icon:  icons.RefreshCw,
				Tone:  action.TonePrimary,
				Size:  action.SizeSM,
				OnClick: func() {
					p.runToolbarNavAction(stateMemo.Peek().handle, "reload")
					p.bumpPanel()
				},
			})
		})
		return
	}
	// 后台建页中或休眠懒重载中展示加载占位，无原生 WebView 或隐藏时优雅降级占位（零 panic）。
	colKey, spec := "browser-fallback-"+ok.tabID, feedback.EmptySpec{
		Key:      "browser-fallback-empty-" + sessionID,
		Icon:     icons.Compass,
		Title:    func() string { return ok.fallbackTitle },
		Subtitle: func() string { return ok.fallbackURL + "\n" + locales.BrowserWebViewUnavailable() },
	}
	if ok.mode == "loading" {
		colKey = "browser-loading-stage-" + ok.tabID
		spec = feedback.EmptySpec{
			Key:      "browser-loading-empty-" + ok.tabID,
			Icon:     icons.Compass,
			Title:    func() string { return firstNonEmptyString(ok.fallbackTitle, ok.fallbackURL) },
			Subtitle: locales.CommonLoading,
		}
	}
	ui.Column().Key(colKey).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Justify(s.Center), s.Align(s.Center), s.Padding(theme.Space24),
	).Children(func() { feedback.EmptyState(spec) })
}

func (p *Plugin) buildMoreToolsPopover(
	sidMemo *ui.Memo[string], stateMemo *ui.Memo[*browserPanelSnap], inspectActiveMemo *ui.Memo[bool],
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
					p.toggleInspectMode(sidMemo.Peek(), stateMemo.Peek().handle)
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
