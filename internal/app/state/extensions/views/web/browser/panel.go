// panel.go 实现内置浏览器主面板唯一导出入口 BuildPanel(v pluginsurface.View, deps Deps)（V23）：
// 1:1 还原 c9e681b7 会话多标签条（含休眠标识与异步唤醒）、常驻工具栏、2px 顶部加载进度条、
// 跨源审批与验证墙提示条、受控视口挂载与崩溃恢复态。
package browser

import (
	"fmt"
	"runtime"
	"slices"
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

type browserViewportKey struct {
	hasTab        bool
	crashed       bool
	loadingStage  bool
	shown         bool
	canMountLive  bool
	tabID         string
	fallbackTitle string
	fallbackURL   string
	vpPreset      string
	vpW, vpH      int
	mountSeq      uint64
}

type browserBarsKey struct {
	approvalSig string
	wallSig     string
	errText     string
}

// BuildPanel 渲染内置浏览器右侧主面板或独立弹出窗正文（V23）。
// 须在 MyGo UI 主线程调用；所有控制与状态同步均经 v.Call("web_surface.*", ...) 与 v.Subscribe 完成，
// 受控网页视口仅经 deps.BuildViewport(resourceID) 挂载，严禁接触底层 WebView 工厂或脚本句柄。
func BuildPanel(v pluginsurface.View, deps Deps) {
	c := ui.Current()
	r := theme.Reader()
	st := newBrowserPanelState(v, deps, c, r)

	var unsub func()
	if v.Subscribe != nil {
		unsub = v.Subscribe(st.handleEvent)
	}
	ui.OnCleanup(func() {
		st.disposed = true
		st.viewportMenuOpen = false
		st.moreMenuOpen = false
		if unsub != nil {
			unsub()
		}
		clear(st.reloadingTabs)
		// 因为 MyGo ui.Shortcut 卸载尾槽可能暂留最后一次闭包引用，所以清理时置空 view/deps 断开宿主引用链。
		st.view = pluginsurface.View{}
		st.deps = Deps{}
		st.ctx = nil
	})

	// 监听可见性与窗口焦点变化（首帧跳过），同步 web_surface.sync_mount 并在恢复可见时唤醒休眠标签。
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
		locked := stateMemo.Get().agentLock.Locked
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

	vpMemo := ui.NewMemo(func() browserViewportKey {
		snap := stateMemo.Get()
		shown := panelReadShown(v)
		if snap.activeTab == nil {
			return browserViewportKey{shown: shown}
		}
		wvAvail := deps.BuildViewport != nil && (deps.WebViewAvailable == nil || deps.WebViewAvailable())
		canMountLive := wvAvail && snap.loaded && shown && !snap.crashed
		loadingStage := wvAvail && !snap.crashed && !snap.loaded && (snap.loading || snap.creating || shown)
		vk := browserViewportKey{
			hasTab:       true,
			crashed:      snap.crashed,
			loadingStage: loadingStage,
			shown:        shown,
			canMountLive: canMountLive,
			tabID:        snap.activeTab.ID,
			vpPreset:     snap.curVP.Preset,
			vpW:          snap.curVP.Width,
			vpH:          snap.curVP.Height,
			mountSeq:     snap.mountSeq,
		}
		// 活视口已挂载时绝不把标题/URL 放入结构键，防止网页元数据变化触发 WebView 重建。
		if !canMountLive {
			vk.fallbackTitle = snap.activeTab.Title
			vk.fallbackURL = snap.activeTab.URL
		}
		return vk
	})

	ui.Column().Key(st.kp).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
		s.Background(panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
		s.Overflow(s.Clip),
	).Children(func() {
		st.buildInnerTabStrip(stateMemo)
		st.buildToolbar(stateMemo)
		// 跳转/建页/休眠懒重载中展示顶部 2px 细进度条。
		ui.Show(func() bool {
			snap := stateMemo.Get()
			wvAvail := deps.BuildViewport != nil && (deps.WebViewAvailable == nil || deps.WebViewAvailable())
			return wvAvail && snap.activeTab != nil && (snap.loading || snap.creating || (!snap.loaded && panelReadShown(v)))
		}, func() {
			ui.Row().Key(st.kp+"-loading").Style(
				s.Width(s.Fill), s.Height(2), s.NoShrink(true),
				s.Background(panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent.Alpha(0.75) })),
			)
		})
		st.buildApprovalAndNoticeBars(stateMemo)
		ui.DynamicOn(vpMemo.Get, func(vk browserViewportKey) {
			if !vk.hasTab {
				st.buildEmptyStartView()
				return
			}
			st.buildViewportStage(vk)
		})
		st.buildBottomActionDock(stateMemo)
	})
}

func (st *browserPanelState) buildInnerTabStrip(stateMemo *ui.Memo[*browserPanelSnap]) {
	r := st.r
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
	ink := panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := panelColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := panelColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })

	ui.Row().Key(st.kp+"-tabs").Style(
		s.Width(s.Fill), s.Height(32), s.NoShrink(true),
		s.Padding(0, theme.Space8), s.Gap(theme.Space4), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.BorderColor(cur.LineSoft), s.Background(cur.Sidebar))
		}),
	).Children(func() {
		ui.For(tabIDsMemo, func(id string) string { return id }, func(tabID string) {
			findTab := func(tabs []pluginapi.BrowserTabView) (pluginapi.BrowserTabView, bool) {
				for _, t := range tabs {
					if t.ID == tabID {
						return t, true
					}
				}
				return pluginapi.BrowserTabView{}, false
			}
			isActiveMemo := ui.NewMemo(func() bool {
				snap := stateMemo.Get()
				return snap.activeTab != nil && snap.activeTab.ID == tabID
			})
			isDormantMemo := ui.NewMemo(func() bool {
				if t, ok := findTab(stateMemo.Get().tabs); ok {
					return !t.Loaded && !t.Loading && !t.Creating
				}
				return false
			})
			seg := panelSanitizeKey(tabID)
			pill := ui.Row().Key(st.kp+"-tab-"+seg).Style(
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
					parts := []s.Attr{
						s.Radius(cur.RBtn), s.BorderColor(border), s.Background(bg),
						s.Cursor(cursor), theme.HoverAttr(cur.Animating),
					}
					if !active && !locked {
						parts = append(parts, s.Hover(s.Background(cur.CardHover)))
					}
					return s.Of(parts...)
				}),
			)
			pill.Children(func() {
				// 休眠（LRU 淘汰未加载）标签显示微弱圆点标识，保持 24px 胶囊精简几何。
				ui.Show(isDormantMemo.Get, func() {
					ui.Box().Key(st.kp+"-tab-dormant-"+seg).Style(
						s.Width(5), s.Height(5), s.Radius(999), s.NoShrink(true), s.Background(inkFaint),
					)
				})
				ui.Text(func() string {
					if t, ok := findTab(stateMemo.Get().tabs); ok {
						return panelTabTitle(t)
					}
					return ""
				}).Style(
					s.FontSize(theme.FontLabel),
					s.TextColor(func() s.Color {
						if isDormantMemo.Get() && !isActiveMemo.Get() {
							return inkMuted()
						}
						return ink()
					}),
					s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
				)
				action.IconButton(action.IconSpec{
					Key:        st.kp + "-tab-close-" + seg,
					Icon:       icons.Close,
					Label:      panelLocFn(locales.Messages.BrowserCloseTab),
					Size:       16,
					IconSize:   10,
					NoTooltip:  true,
					ShrinkZero: true,
					Disabled:   lockedMemo.Get,
					OnClick: func() {
						st.closeTab(tabID)
					},
				})
			})
			pill.OnClick(func() {
				if stateMemo.Peek().agentLock.Locked {
					return
				}
				if t, ok := findTab(stateMemo.Peek().tabs); ok {
					st.switchTab(t)
				}
			})
		})
		action.IconButton(action.IconSpec{
			Key:        st.kp + "-new-tab",
			Icon:       icons.Plus,
			Label:      panelLocFn(locales.Messages.BrowserNewTab),
			Tooltip:    panelLocFn(locales.Messages.BrowserNewTab),
			Size:       24,
			IconSize:   13,
			ShrinkZero: true,
			Disabled:   lockedMemo.Get,
			OnClick:    func() { st.startNewBlankTab() },
		})
	})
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

func (st *browserPanelState) buildViewportStage(vk browserViewportKey) {
	r := st.r
	seg := panelSanitizeKey(vk.tabID)
	if vk.crashed {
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

	if vk.canMountLive && st.deps.BuildViewport != nil {
		ui.Column().Key(st.kp+"-wv-stage-"+seg).Style(
			s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Center),
			s.Background(panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Sidebar })),
		).Children(func() {
			frame := ui.Column().Key(st.kp + "-wv-frame-" + seg)
			if vk.vpPreset != "" && vk.vpPreset != panelViewportResponsive && vk.vpW > 0 && vk.vpH > 0 {
				frame.Style(
					s.Width(float32(vk.vpW)), s.Height(float32(vk.vpH)), s.BorderWidth(1),
					s.BorderColor(panelColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
					s.Overflow(s.Clip),
				)
			} else {
				frame.Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
			}
			frame.Children(func() {
				st.deps.BuildViewport(vk.tabID)
			})
		})
		return
	}

	// 后台建页中或休眠懒重载中展示加载占位，无受控视口或隐藏态优雅降级占位（零阻塞、零 panic）。
	colKey := st.kp + "-fallback-" + seg
	spec := feedback.EmptySpec{
		Key:      st.kp + "-fallback-empty-" + seg,
		Icon:     icons.Compass,
		Title:    func() string { return vk.fallbackTitle },
		Subtitle: func() string { return vk.fallbackURL + "\n" + locales.BrowserWebViewUnavailable() },
	}
	if vk.loadingStage {
		colKey = st.kp + "-loading-stage-" + seg
		spec = feedback.EmptySpec{
			Key:      st.kp + "-loading-empty-" + seg,
			Icon:     icons.Compass,
			Title:    func() string { return panelFirstNonEmpty(vk.fallbackTitle, vk.fallbackURL) },
			Subtitle: locales.CommonLoading,
		}
	}
	ui.Column().Key(colKey).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
		s.Justify(s.Center), s.Align(s.Center), s.Padding(theme.Space24),
	).Children(func() { feedback.EmptyState(spec) })
}
