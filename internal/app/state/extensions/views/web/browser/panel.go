// panel.go 实现内置浏览器主面板唯一导出入口 BuildPanel(v pluginsurface.View, deps Deps)（V23）：
// 1:1 还原 origin/main 单行一体化顶栏模式、Chrome Modern 工具栏、重定向熔断横幅、
// 持久 WebView 栈、Apple Safari / iTab 起始页、崩溃与加载错误恢复态及跨源审批/验证墙提示条。
package browser

import (
	"fmt"
	"runtime"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type browserViewportOverlayKey struct {
	mode                 string // "" | "empty" | "crashed" | "loaderr" | "loading" | "fallback"
	tabID, fallbackTitle string
	fallbackURL          string
	loadErr, loadErrURL  string
	vpPreset             string
	vpW, vpH             int
	mountSeq             uint64
}

type browserBarsKey struct {
	approvalSig string
	wallSig     string
	errText     string
}

// BuildPanel 渲染内置浏览器右侧主面板或独立弹出窗正文（V23）。
// 须在 MyGo UI 主线程调用；所有控制与状态同步均经 v.Call("web_surface.*", ...) 与 v.Subscribe 完成，
// 受控网页视口仅经 deps.BuildViewportStack / deps.BuildViewport 挂载，严禁接触底层 WebView 工厂或脚本句柄。
func BuildPanel(v pluginsurface.View, deps Deps) {
	c := ui.Current()
	r := theme.Reader()
	st := newBrowserPanelState(v, deps, c, r)

	var unsub func()
	if v.Subscribe != nil {
		unsub = v.Subscribe(st.handleEvent)
	}
	var unsubLocal func()
	if deps.WatchLocal != nil && c != nil {
		unsubLocal = deps.WatchLocal(c, st.bumpLocal)
	}
	if deps.OnVisibilityChange != nil {
		deps.OnVisibilityChange(panelPeekShown(v))
	}

	ui.OnCleanup(func() {
		st.disposed = true
		st.viewportMenuOpen = false
		st.moreMenuOpen = false
		if st.startPage != nil {
			st.startPage.resetTransient()
		}
		if unsub != nil {
			unsub()
		}
		if unsubLocal != nil {
			unsubLocal()
		}
		if st.deps.OnVisibilityChange != nil {
			st.deps.OnVisibilityChange(false)
		}
		clear(st.reloadingTabs)
		// 因为 MyGo ui.Shortcut 卸载尾槽可能暂留最后一次闭包引用，所以清理时置空 view/deps 断开宿主引用链。
		st.view = pluginsurface.View{}
		st.deps = Deps{}
		st.ctx = nil
	})

	// 监听可见性与窗口焦点变化（首帧跳过），同步 web_surface.sync_mount、媒体静音并在恢复可见时唤醒休眠标签。
	firstVisSync := true
	ui.Watch(func() [2]bool {
		vis := panelReadShown(v)
		winActive := true
		if c != nil {
			if c.WindowHidden().Get() {
				vis = false
			}
			winActive = c.WindowActive().Get()
		}
		return [2]bool{vis, vis && winActive}
	}, func(cur, prev [2]bool) {
		if firstVisSync {
			firstVisSync = false
			return
		}
		if st.disposed {
			return
		}
		if cur[0] != prev[0] && st.deps.OnVisibilityChange != nil {
			st.deps.OnVisibilityChange(cur[0])
		}
		st.syncMount(cur[0], cur[1] && st.isFocused())
		if cur[0] && !prev[0] {
			st.ensureDormantActiveTabWakeup()
		}
	})

	// 因为视图构建期内直接写 Signal 会触发 OwnedWrites，所以挂载后经 c.Post 发起 sync_mount 与首屏拉取。
	st.postUI(func() {
		vis := panelPeekShown(v)
		if st.view.Call != nil {
			st.syncMount(vis, vis && st.isFocused())
			st.loadState()
		}
		st.ensureDormantActiveTabWakeup()
	})

	stateMemo := ui.NewMemo(func() *browserPanelSnap {
		_ = st.panelRev.Get()
		_ = st.localRev.Get()
		return st.samplePanelSnap()
	})

	mod := ui.Cmd
	if runtime.GOOS != "darwin" {
		mod = ui.Ctrl
	}
	onNewTabShortcut := func() {
		if st.disposed || !st.isFocused() || st.isLocked() {
			return
		}
		st.startNewBlankTab()
	}
	if v.Shown != nil {
		ui.Show(v.Shown.Get, func() {
			ui.Shortcut(mod, ui.KeyT, onNewTabShortcut)
		})
	} else {
		ui.Shortcut(mod, ui.KeyT, onNewTabShortcut)
	}

	// 元素检视激活且视口/更多弹层未打开时，由 ui.Show 门控的 Esc 快捷键负责退出检视模式。
	inspectEscMemo := ui.NewMemo(func() bool {
		_ = st.inspectRev.Get()
		_ = st.overlayRev.Get()
		snap := stateMemo.Get()
		locked := snap.activeTabLock.Locked || (snap.activeTab == nil && snap.agentLock.Locked)
		return !locked && !st.viewportMenuOpen && !st.moreMenuOpen && st.surfaceState.InspectActive && panelReadShown(v)
	})
	ui.Show(inspectEscMemo.Get, func() {
		ui.Shortcut(0, ui.KeyEscape, func() {
			if st.disposed || st.isLocked() {
				return
			}
			st.toggleInspect("false")
		})
	})

	overlayMemo := ui.NewMemo(func() browserViewportOverlayKey {
		snap := stateMemo.Get()
		shown := panelReadShown(v)
		if snap.activeTab == nil {
			return browserViewportOverlayKey{mode: "empty"}
		}
		if snap.crashed {
			return browserViewportOverlayKey{mode: "crashed", tabID: snap.activeTab.ID}
		}
		if snap.loadErr != "" {
			return browserViewportOverlayKey{
				mode: "loaderr", tabID: snap.activeTab.ID,
				loadErr: snap.loadErr, loadErrURL: snap.loadErrURL,
			}
		}
		wvAvail := (deps.BuildViewportStack != nil || deps.BuildViewport != nil) &&
			(deps.WebViewAvailable == nil || deps.WebViewAvailable())
		if deps.BuildViewportStack != nil {
			if wvAvail && snap.hasLiveWebView && shown {
				// 已加载且可见的正常网页由底层单一持久 WebView 栈直接承载，零状态覆层重建。
				return browserViewportOverlayKey{}
			}
		} else if wvAvail && snap.loaded && shown {
			return browserViewportOverlayKey{
				mode:     "live",
				tabID:    snap.activeTab.ID,
				vpPreset: snap.curVP.Preset,
				vpW:      snap.curVP.Width,
				vpH:      snap.curVP.Height,
				mountSeq: snap.mountSeq,
			}
		}
		mode := "fallback"
		if wvAvail && (snap.creating || (!snap.loaded && shown)) {
			mode = "loading"
		}
		return browserViewportOverlayKey{
			mode:          mode,
			tabID:         snap.activeTab.ID,
			fallbackTitle: snap.activeTab.Title,
			fallbackURL:   snap.activeTab.URL,
		}
	})

	activeTabIDMemo := ui.NewMemo(func() string {
		snap := stateMemo.Get()
		if snap.activeTab == nil {
			return ""
		}
		return snap.activeTab.ID
	})
	stackSuppressedMemo := ui.NewMemo(func() bool {
		snap := stateMemo.Get()
		return !panelReadShown(v) || snap.activeTab == nil || snap.crashed || snap.loadErr != ""
	})

	ui.Column().Key(st.kp).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
		s.Background(panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
		s.Overflow(s.Clip),
	).Children(func() {
		if !st.deps.InlineHeaderTabs {
			st.buildInnerTabStrip(stateMemo)
		}
		st.buildToolbar(stateMemo)
		// 重定向循环熔断提示条置于工具栏与原生视口之间（零重叠，绝不被 WKWebView 盖住）。
		ui.Show(func() bool { return stateMemo.Get().redirectLoopBlocked }, func() {
			ui.Row().Key(st.kp+"-loop-banner").Style(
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
				ui.Icon(icons.TriangleAlert).Style(
					s.Width(14), s.Height(14), s.NoShrink(true),
					s.TextColor(panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning })),
				)
				ui.Text(panelLocFn(locales.Messages.BrowserRedirectLoopNotice)).Style(
					s.FontSize(theme.FontCaption), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"),
					s.TextColor(panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				)
				action.Button(action.ButtonSpec{
					Key:     st.kp + "-loop-retry",
					Label:   panelLocFn(locales.Messages.BrowserRedirectLoopRetry),
					Tone:    action.ToneOutline,
					Size:    action.SizeXS,
					OnClick: func() { st.navigate("reload", "") },
				})
			})
		})
		st.buildApprovalAndNoticeBars(stateMemo)

		// 视口容器：宿主提供 BuildViewportStack 时承载单一持久 WebView 栈（ZIndex 0/1/2）与非网页状态覆层（ZIndex 3）。
		viewportHost := ui.Box().Key(st.kp+"-viewport-host").Style(
			s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip),
		)
		stageSize := viewportHost.Size()
		viewportHost.Children(func() {
			if st.deps.BuildViewportStack != nil {
				st.deps.BuildViewportStack(stageSize, activeTabIDMemo, stackSuppressedMemo)
			}
			ui.DynamicOn(overlayMemo.Get, func(ok browserViewportOverlayKey) {
				if ok.mode == "" {
					return
				}
				if ok.mode == "live" {
					st.buildFallbackSingleViewport(ok)
					return
				}
				ui.Column().Key(st.kp+"-viewport-overlay-"+ok.mode).Style(
					s.Position(s.Absolute), s.Top(0), s.Left(0), s.Width(s.Fill), s.Height(s.Fill), s.ZIndex(3),
					s.Background(panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
				).Children(func() {
					if ok.mode == "empty" {
						st.buildEmptyStartView()
						return
					}
					st.buildViewportStateOverlay(ok)
				})
			})
		})
		st.buildBottomActionDock(stateMemo)
	})
}

func (st *browserPanelState) buildEmptyStartView() {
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

	st.startPage.build(st.r, st.ctx, startPageBuildParams{
		PanelKey:    st.kp,
		InitPanelH:  float32(panelPeekFloat(st.view.Height)),
		BookmarkRev: st.bookmarkRev,
		MatchBookmarks: func(query string, limit int) []pluginapi.BrowserBookmarkView {
			if st.surfaceState.Settings != nil && len(st.surfaceState.Settings.Bookmarks) > 0 {
				return panelMatchBookmarks(st.surfaceState.Settings, query, limit)
			}
			if st.deps.StartPage != nil && st.deps.StartPage.Snapshot != nil {
				bms := st.deps.StartPage.Snapshot().Bookmarks
				if len(bms) > 0 {
					return panelMatchBookmarks(&pluginapi.BrowserSettingsView{Bookmarks: bms}, query, limit)
				}
			}
			return nil
		},
		InputEl:   st.emptyAddrEl,
		AutoFocus: autoFocus,
		OnSubmit: func(query string) {
			st.consumePendingNewTab()
			st.navigateFromOmnibox(query, true)
		},
	})
}

func (st *browserPanelState) buildFallbackSingleViewport(ok browserViewportOverlayKey) {
	if st.deps.BuildViewport == nil {
		return
	}
	r := st.r
	seg := panelSanitizeKey(ok.tabID)
	ui.Column().Key(st.kp+"-wv-stage-"+seg).Style(
		s.Position(s.Absolute), s.Top(0), s.Left(0), s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center),
		s.Background(panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Sidebar })),
	).Children(func() {
		frame := ui.Column().Key(st.kp + "-wv-frame-" + seg)
		if ok.vpPreset != "" && ok.vpPreset != panelViewportResponsive && ok.vpW > 0 && ok.vpH > 0 {
			frame.Style(
				s.Width(float32(ok.vpW)), s.Height(float32(ok.vpH)), s.BorderWidth(0.5),
				s.BorderColor(panelColorOf(r, func(cur theme.Palette) s.Color { return cur.LineFloat.Alpha(0.75) })),
				s.Overflow(s.Clip),
			)
		} else {
			frame.Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
		}
		frame.Children(func() {
			st.deps.BuildViewport(ok.tabID)
		})
	})
}

func (st *browserPanelState) buildViewportStateOverlay(ok browserViewportOverlayKey) {
	r := st.r
	seg := panelSanitizeKey(ok.tabID)
	if ok.mode == "crashed" {
		ui.Column().Key(st.kp+"-crash-"+seg).Style(
			s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
			s.Justify(s.Center), s.Align(s.Center), s.Gap(theme.Space12), s.Padding(theme.Space24),
		).Children(func() {
			ui.Icon(icons.TriangleAlert).Style(
				s.Width(24), s.Height(24),
				s.TextColor(panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })),
			)
			ui.Text(panelLocFn(locales.Messages.BrowserCrashTitle)).Style(
				s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium),
				s.TextColor(panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
			)
			action.Button(action.ButtonSpec{
				Key:     st.kp + "-crash-reload-" + seg,
				Label:   panelLocFn(locales.Messages.BrowserCrashReload),
				Icon:    icons.RefreshCw,
				Tone:    action.TonePrimary,
				Size:    action.SizeSM,
				OnClick: func() { st.recoverCrash() },
			})
		})
		return
	}
	if ok.mode == "loaderr" {
		ui.Column().Key(st.kp+"-loaderr-"+seg).Style(
			s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
			s.Justify(s.Center), s.Align(s.Center), s.Gap(theme.Space8), s.Padding(theme.Space24),
		).Children(func() {
			ui.Icon(icons.TriangleAlert).Style(
				s.Width(24), s.Height(24),
				s.TextColor(panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning })),
			)
			ui.Text(panelLocFn(locales.Messages.BrowserLoadErrorTitle)).Style(
				s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium),
				s.TextColor(panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
			)
			detail := ok.loadErr
			if ok.loadErrURL != "" {
				detail = ok.loadErrURL + "\n" + ok.loadErr
			}
			ui.Text(detail).Style(
				s.FontSize(theme.FontCaption),
				s.TextColor(panelColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
			)
			action.Button(action.ButtonSpec{
				Key:     st.kp + "-loaderr-reload-" + seg,
				Label:   panelLocFn(locales.Messages.BrowserCrashReload),
				Icon:    icons.RefreshCw,
				Tone:    action.TonePrimary,
				Size:    action.SizeSM,
				OnClick: func() { st.navigate("reload", "") },
			})
		})
		return
	}

	// 后台建页中或休眠懒重载中展示加载占位，无受控视口或隐藏态优雅降级占位（零阻塞、零 panic）。
	colKey := st.kp + "-fallback-" + seg
	spec := feedback.EmptySpec{
		Key:      st.kp + "-fallback-empty-" + seg,
		Icon:     icons.Compass,
		Title:    func() string { return ok.fallbackTitle },
		Subtitle: func() string { return ok.fallbackURL + "\n" + locales.BrowserWebViewUnavailable() },
	}
	if ok.mode == "loading" {
		colKey = st.kp + "-loading-stage-" + seg
		spec = feedback.EmptySpec{
			Key:      st.kp + "-loading-empty-" + seg,
			Icon:     icons.Compass,
			Title:    func() string { return panelFirstNonEmpty(ok.fallbackTitle, ok.fallbackURL) },
			Subtitle: locales.CommonLoading,
		}
	}
	ui.Column().Key(colKey).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
		s.Justify(s.Center), s.Align(s.Center), s.Padding(theme.Space24),
	).Children(func() { feedback.EmptyState(spec) })
}

func (st *browserPanelState) buildApprovalAndNoticeBars(stateMemo *ui.Memo[*browserPanelSnap]) {
	r := st.r
	barsMemo := ui.NewMemo(func() browserBarsKey {
		snap := stateMemo.Get()
		var ab strings.Builder
		for _, apr := range snap.approvals {
			fmt.Fprintf(&ab, "%s|%s|%s|%t;", apr.ApprovalID, apr.Kind, apr.Title, apr.AllowAlways)
		}
		wallSig := ""
		if snap.wall != nil {
			wallSig = snap.wall.Kind + "|" + snap.wall.Provider + "|" + snap.wall.Reason + "|" + snap.wall.Hint
		}
		return browserBarsKey{
			approvalSig: ab.String(),
			wallSig:     wallSig,
			errText:     snap.lastErr,
		}
	})

	ink := panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := panelColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	danger := panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })
	lineSoft := panelColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })

	ui.DynamicOn(barsMemo.Get, func(bk browserBarsKey) {
		if bk.approvalSig == "" && bk.wallSig == "" && bk.errText == "" {
			return
		}
		snap := stateMemo.Peek()
		for _, apr := range snap.approvals {
			item := apr
			seg := panelSanitizeKey(item.ApprovalID)
			ui.Row().Key(st.kp+"-apr-"+seg).Style(
				s.Width(s.Fill), s.MinHeight(38), s.NoShrink(true),
				s.Padding(theme.Space6, theme.Space10), s.Gap(theme.Space8), s.Align(s.Center),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(lineSoft),
				s.Background(panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning.Alpha(0.10) })),
			).Children(func() {
				ui.Icon(icons.TriangleAlert).Style(
					s.Width(14), s.Height(14), s.NoShrink(true),
					s.TextColor(panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning })),
				)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Text(panelFirstNonEmpty(item.Title, item.Origin)).Style(
						s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.TextColor(ink),
						s.SingleLine(true), s.Ellipsis("…"),
					)
					if sub := panelFirstNonEmpty(item.Summary, item.Origin); sub != "" && sub != item.Title {
						ui.Text(sub).Style(
							s.FontSize(theme.FontLabel), s.TextColor(inkMuted),
							s.SingleLine(true), s.Ellipsis("…"),
						)
					}
				})
				action.Button(action.ButtonSpec{
					Key:     st.kp + "-apr-allow-" + seg,
					Label:   panelLocFn(locales.Messages.ApprovalAllowOnce),
					Tone:    action.TonePrimary,
					Size:    action.SizeXS,
					OnClick: func() { st.resolveApproval(item, true, false) },
				})
				if item.AllowAlways {
					action.Button(action.ButtonSpec{
						Key:     st.kp + "-apr-always-" + seg,
						Label:   panelLocFn(locales.Messages.ApprovalAllowAlways),
						Tone:    action.ToneOutline,
						Size:    action.SizeXS,
						OnClick: func() { st.resolveApproval(item, true, true) },
					})
				}
				action.Button(action.ButtonSpec{
					Key:     st.kp + "-apr-deny-" + seg,
					Label:   panelLocFn(locales.Messages.ApprovalDeny),
					Tone:    action.ToneGhost,
					Size:    action.SizeXS,
					OnClick: func() { st.resolveApproval(item, false, false) },
				})
			})
		}

		if snap.wall != nil {
			wallMsg := panelFirstNonEmpty(snap.wall.Hint, snap.wall.Reason, snap.wall.Provider)
			if wallMsg != "" {
				ui.Row().Key(st.kp+"-wall").Style(
					s.Width(s.Fill), s.MinHeight(30), s.NoShrink(true),
					s.Padding(theme.Space4, theme.Space10), s.Gap(theme.Space6), s.Align(s.Center),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(lineSoft),
					s.Background(panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Sidebar })),
				).Children(func() {
					ui.Icon(icons.Compass).Style(s.Width(13), s.Height(13), s.TextColor(inkMuted), s.NoShrink(true))
					ui.Text(wallMsg).Style(
						s.FontSize(theme.FontCaption), s.TextColor(inkMuted),
						s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
					)
				})
			}
		}

		if bk.errText != "" {
			ui.Row().Key(st.kp+"-err").Style(
				s.Width(s.Fill), s.MinHeight(28), s.NoShrink(true),
				s.Padding(theme.Space4, theme.Space10), s.Gap(theme.Space6), s.Align(s.Center),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(lineSoft),
				s.Background(panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger.Alpha(0.10) })),
			).Children(func() {
				ui.Text(bk.errText).Style(
					s.FontSize(theme.FontCaption), s.TextColor(danger),
					s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
				)
				action.IconButton(action.IconSpec{
					Key:        st.kp + "-err-dismiss",
					Icon:       icons.Close,
					Label:      panelLocFn(locales.Messages.CommonDismissToast),
					Size:       20,
					IconSize:   11,
					NoTooltip:  true,
					ShrinkZero: true,
					OnClick: func() {
						st.lastErr = ""
						st.bumpPanel()
					},
				})
			})
		}
	})
}
