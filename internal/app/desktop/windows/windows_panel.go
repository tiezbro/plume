// windows_panel.go 负责独立工具面板弹出窗口的脱离、停靠回主窗、关闭与批量刷新。
package windows

import (
	"fmt"
	"runtime"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/desktop/bridge"
	"plume/internal/app/desktop/overlays"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// --- 面板独立窗口（弹出 / 收回主窗口）---
func (a *view) popoutPanelTab(tabID int) {
	idx := -1
	for i, tab := range a.Panels.PanelTabs {
		if tab.Id == tabID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	tab := a.Panels.PanelTabs[idx]
	if tab.Kind == state.PanelStart {
		return
	}
	a.ClosePanelAddMenu()
	a.Panels.PanelTabs = append(a.Panels.PanelTabs[:idx], a.Panels.PanelTabs[idx+1:]...)
	if len(a.Panels.PanelTabs) == 0 {
		a.Panels.ActivePanelTabID = 0
		a.Panels.PanelOpen = false
		a.Panels.PanelHeader.Maximized = false
	} else if a.Panels.ActivePanelTabID == tabID {
		a.Panels.ActivePanelTabID = a.Panels.PanelTabs[min(idx, len(a.Panels.PanelTabs)-1)].Id
	}
	a.syncCurrentSessionPanelPersistence()

	a.Panels.NextPanelWinID++
	pw := &state.PanelPopoutWindow{
		Id:             a.Panels.NextPanelWinID,
		OwnerSessionID: a.CurrentID,
		Tab:            tab,
	}

	tabLabel := ""
	if a.host.PanelTabLabel != nil {
		tabLabel = a.host.PanelTabLabel(tab, locales.In(locales.ActiveLocale()))
	}
	opts := mygo.WindowOptions{
		Title:          tabLabel + " — Plume",
		Width:          720,
		Height:         560,
		MinWidth:       360,
		MinHeight:      300,
		TitleBarStyle:  mygo.TitleBarHidden,
		TitleBarHeight: 32,
		Content:        ui.View(func() { a.buildPanelWindowView(pw) }),
	}
	if runtime.GOOS == "darwin" {
		opts.TitleBarStyle = mygo.TitleBarHiddenInset
		opts.TitleBarHeight = 40
		opts.TrafficLightPosition = &mygo.Point{X: 14, Y: 12}
	} else if runtime.GOOS == "windows" {
		opts.HideWindowButtons = true
	}
	if a.Host.MainWindowBounds != nil {
		if mb := a.Host.MainWindowBounds(); mb.Width > 0 && mb.Height > 0 {
			opts.X = mb.X + 72
			opts.Y = mb.Y + 72
		}
	}

	factory := a.Host.NewPopoutWindow
	if factory == nil {
		factory = DefaultPopoutWindowFactory
	}
	win := factory(opts)
	if runtime.GOOS == "windows" {
		if mw, ok := win.(interface{ SetAutoHideMenuBar(bool) }); ok {
			mw.SetAutoHideMenuBar(true)
		}
	}
	// PDF 预览在独立面板窗中使用该窗体自身 WebView 工厂，先销毁原主窗句柄避免跨窗残留；同时关闭预览下拉树并重置交互瞬态。
	if pw.Tab.Preview != nil {
		resetPreviewPopoutState(pw.Tab.Preview)
		if wv, ok := win.(interface {
			NewWebView(mygo.WebViewOptions) (*mygo.WebView, error)
		}); ok {
			pw.Tab.Preview.NewWebView = wv.NewWebView
		}
	}
	pw.Win = win
	a.Panels.PanelWindows = append(a.Panels.PanelWindows, pw)
	win.OnClose(func(e *mygo.CloseEvent) {
		if pw.Closing || pw.Docking {
			return
		}
		if a.host.PanelTabNeedsCloseConfirm(pw.Tab) {
			e.PreventDefault()
			a.RT.Dispatch(func() {
				closeTitle := ""
				if a.host.PanelTabLabel != nil {
					closeTitle = a.host.PanelTabLabel(pw.Tab, locales.In(locales.ActiveLocale()))
				}
				a.Overlays.Confirms.TerminalClose = &state.TerminalCloseConfirmState{
					Title:  closeTitle,
					Popout: pw,
				}
				a.Signals.Notify(kit.DomainOverlays, kit.DomainPanel)
				if a.Host.FocusMainWindow != nil {
					a.Host.FocusMainWindow()
				}
			})
		}
	})
	a.attachPanelPopoutFocus(pw, win)
	rt := a.RT
	win.OnClosed(func() {
		a.SetPopoutWindowFocused(pw, false)
		rt.PostUI(func() {
			alreadyClosing := pw.Closing
			pw.Closing = true
			a.cleanupPanelWindowOverlays(pw)
			a.drainPopoutToasts(pw, &pw.PendingToasts)
			a.removePanelWindow(pw)
			// 因为 closePanelWindow(pw, true) 会先设 Closing=true 并已执行清理，此处仅在原生关闭路径补调一次。
			if !alreadyClosing && !pw.Docking && a.host.CleanupPanelTab != nil {
				a.host.CleanupPanelTab(pw.Tab)
			}
			a.Signals.Notify(kit.DomainPanel, kit.DomainOverlays)
		})
	})
	a.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
}

func (a *view) removePanelWindow(target *state.PanelPopoutWindow) {
	a.SetPopoutWindowFocused(target, false)
	next := a.Panels.PanelWindows[:0]
	for _, pw := range a.Panels.PanelWindows {
		if pw != target {
			next = append(next, pw)
		}
	}
	a.Panels.PanelWindows = next
}

func (a *view) closePanelWindow(pw *state.PanelPopoutWindow, cleanup bool) {
	if pw == nil || pw.Closing {
		return
	}
	pw.Closing = true
	a.SetPopoutWindowFocused(pw, false)
	a.cleanupPanelWindowOverlays(pw)
	a.drainPopoutToasts(pw, &pw.PendingToasts)
	if !cleanup {
		pw.Docking = true
	}
	a.removePanelWindow(pw)
	if pw.Win != nil {
		pw.Win.Close()
	}
	if cleanup && a.host.CleanupPanelTab != nil {
		a.host.CleanupPanelTab(pw.Tab)
	}
	a.Signals.Notify(kit.DomainPanel, kit.DomainOverlays)
}

func (a *view) dockPanelWindow(pw *state.PanelPopoutWindow) {
	if pw == nil || pw.Tab == nil || pw.Docking {
		return
	}
	if bridge.HasBlockingNavModal(a.App, a.host.Bridge, true, true) {
		if a.Host.FocusMainWindow != nil {
			a.Host.FocusMainWindow()
		}
		return
	}
	a.CloseSettings()
	a.Overlays.CmdK.Open = false
	a.CloseTransientPopovers()
	pw.Docking = true
	ownerID := pw.OwnerSessionID
	tab := pw.Tab
	if tab.Preview != nil {
		resetPreviewPopoutState(tab.Preview)
	}
	a.closePanelWindow(pw, false)

	// 无归属草稿面板在主窗已切至正式会话时放回草稿会话槽位，避免强并进其它会话的面板列表。
	if ownerID == "" && a.CurrentID != "" {
		// 面板即将进入隐藏草稿槽位，先暂停其中的音视频播放防止后台持续解码发声。
		if tab.Preview != nil {
			if tab.Preview.VideoPlayer != nil {
				tab.Preview.VideoPlayer.Pause()
			}
			if tab.Preview.AudioPlayer != nil {
				tab.Preview.AudioPlayer.Pause()
			}
		}
		st := a.EnsureSessionPanel("")
		st.Open = true
		st.Tabs = a.dedupeSingletonPanelTabs(st.Tabs, tab)
		replacedStart := false
		for i, existing := range st.Tabs {
			if existing != nil && existing.Kind == state.PanelStart {
				st.Tabs[i], replacedStart = tab, true
				break
			}
		}
		if !replacedStart {
			st.Tabs = append(st.Tabs, tab)
		}
		st.ActiveTabID = tab.Id
		if a.Prefs.PanelSessions == nil {
			a.Prefs.PanelSessions = map[string]state.SavedPanelState{}
		}
		a.Prefs.PanelSessions[""] = a.panelStateForSave(st.Open, st.Width, st.Tabs, st.ActiveTabID)
		a.SavePreferences()
		a.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
		a.notifyAndFocusMainWindow()
		return
	}

	if ownerID != "" && ownerID != a.CurrentID {
		if _, ok := a.FindSession(ownerID); ok {
			a.host.OpenSession(ownerID)
		}
	}
	a.Panels.PanelOpen = true
	// 收回单实例面板（含内建单实例与插件 Multiple==false 非多实例面板）前清理主窗已有同类旧标签，杜绝停靠后残留重复标签。
	a.Panels.PanelTabs = a.dedupeSingletonPanelTabs(a.Panels.PanelTabs, tab)
	a.InsertPanelTab(tab)
	a.Panels.ActivePanelTabID = tab.Id
	a.syncCurrentSessionPanelPersistence()
	a.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
	a.notifyAndFocusMainWindow()
}

func (a *view) notifyAndFocusMainWindow() {
	if a.RT.HasDispatch() {
		a.RT.Dispatch(func() {})
	}
	if a.Host.FocusMainWindow != nil {
		a.Host.FocusMainWindow()
	}
}

func isSingletonPanelKind(kind state.PanelTabKind) bool {
	return kind == state.PanelFiles || kind == state.PanelGit ||
		kind == state.PanelPlan || kind == state.PanelReview
}

func (a *view) buildPanelWindowView(pw *state.PanelPopoutWindow) {
	c := ui.Current()
	anim.BindWindowScrollClaim(c)
	anim.BindWindowLightboxOwnership(c)
	paneID := panelPopoutPaneID(pw)
	overlays.BindPanelPopoutPaneID(paneID)

	palReader := a.windowPaletteReader()
	theme.Bind(palReader)
	c.Root().Style(s.Background(func() s.Color { return palReader.Get().Shell })).ObserveInput(func(ev ui.InputEvent) {
		a.Overlays.ShiftHeld = ev.Mods&ui.Shift != 0
	})
	a.dispatchPanelWindowShortcuts(pw)
	a.watchPopoutPendingToasts(c, pw, &pw.PendingToasts, func() bool { return !pw.Closing })

	headerH, leftPad, rightPad := float32(32), float32(12), float32(10)
	barReader := c.TitleBar()
	if runtime.GOOS == "darwin" {
		headerH = 40
	} else if runtime.GOOS == "windows" {
		rightPad = 0
	}
	leftPadAttr := s.PaddingLeft(leftPad)
	if runtime.GOOS == "darwin" {
		leftPadAttr = s.PaddingLeft(func() float32 {
			return max(barReader.Get().Left+10, float32(76))
		})
	}

	pinnedSig := ui.NewSignal(pw.AlwaysOnTop)
	ui.Column().Key(fmt.Sprintf("pw-root-%d", pw.Id)).Style(
		s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background),
	).Children(func() {
		ui.Row().Key(fmt.Sprintf("pw-hdr-%d", pw.Id)).Style(
			s.Height(headerH), s.NoShrink(true), s.Width(s.Fill),
			s.Padding(0, rightPad, 0, leftPad), leftPadAttr, s.Gap(8), s.Align(s.Center),
			s.BorderWidth(0, 0, 1, 0),
			s.BorderColor(theme.ColorOf(palReader, func(cur theme.Palette) s.Color { return cur.LineSoft })),
		).DragWindow().Children(func() {
			ui.Icon(func() *ui.SVG {
				a.Signals.Watch(kit.DomainPanel)
				if a.host.PanelTabIcon != nil {
					return a.host.PanelTabIcon(pw.Tab)
				}
				return icons.Folder
			}).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text(func() string {
				a.Signals.Watch(kit.DomainPanel)
				m := locales.In(c.Locale())
				if a.host.PanelTabLabel != nil {
					return a.host.PanelTabLabel(pw.Tab, m)
				}
				return ""
			}).Style(
				s.FontSize(13.5), s.FontWeight(600), s.TextColor(s.Palette.Text),
				s.SingleLine(true), s.Grow(1), s.MinWidth(0),
			)

			a.popoutPinButton(fmt.Sprintf("pw-pin-%d", pw.Id), pinnedSig, palReader, func() {
				pw.AlwaysOnTop = !pw.AlwaysOnTop
				pinnedSig.Set(pw.AlwaysOnTop)
				if pw.Win != nil {
					pw.Win.SetAlwaysOnTop(pw.AlwaysOnTop)
				}
			})

			a.popoutHeaderButton(fmt.Sprintf("pw-dock-%d", pw.Id), locales.WindowDockToMain, icons.CornerDownLeft, palReader, func() {
				a.dockPanelWindow(pw)
			})
			if runtime.GOOS == "windows" {
				onMin, onMax, onClose := bridge.BindPopoutWindowCaptionActions(pw.Win)
				bridge.BuildWindowsCaptionButtonsForLive(a.App, headerH, fmt.Sprintf("pw-%d", pw.Id), func() bool {
					a.Signals.Watch(kit.DomainPanel)
					a.Signals.Watch(kit.DomainOverlays)
					return a.host.PanelTabHasGitDialog != nil && a.host.PanelTabHasGitDialog(pw.Tab)
				}, onMin, onMax, onClose)
			}
		})

		ui.Column().Key(fmt.Sprintf("pw-body-%d", pw.Id)).Style(
			s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
		).Children(func() {
			if a.host.BuildSinglePanelTabContent != nil {
				a.host.BuildSinglePanelTabContent(pw.Tab, 0)
			}
		})
	})
	a.buildPanelWindowExtras(pw, locales.In(ui.Untrack(c.Locale)))
	overlays.BuildPanelWindowLightbox(a.App, a.host.Overlays, paneID)
	overlays.BuildToastViewportAt(a.App, headerH+8)
}

func (a *view) notifyPopoutWindows() {
	for _, sw := range a.Panels.SessionWindows {
		if sw != nil && sw.Win != nil {
			sw.Win.Update(func() {})
		}
	}
	for _, pw := range a.Panels.PanelWindows {
		if pw != nil && pw.Win != nil {
			pw.Win.Update(func() {})
		}
	}
}

func (a *view) closeAllPopoutWindows() {
	for sid := range a.Panels.SessionWindows {
		a.closeSessionWindow(sid)
	}
	for len(a.Panels.PanelWindows) > 0 {
		a.closePanelWindow(a.Panels.PanelWindows[0], true)
	}
}
