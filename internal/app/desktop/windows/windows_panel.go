// windows_panel.go 负责独立工具面板弹出窗口的身份模型、脱离、回停靠、关闭、Toast 路由与视图渲染。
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
	statewf "plume/internal/app/state/workflow"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type panelToastTicket struct {
	id        string
	gen       int
	origClose func()
	closed    bool
}

// PanelPopoutWindow 表示从主窗口面板区弹出的独立面板窗口，仅持有窗口标识、纯身份标签引用与原生 OS 窗口句柄。
type PanelPopoutWindow struct {
	ID            int
	WindowID      string
	TabRef        statewf.PanelTabRef
	Win           state.PopoutWindow
	Scope         *state.WindowScope
	AlwaysOnTop   bool
	Docking       bool
	Closing       bool
	PendingToasts []ui.Toast

	pendingToastTickets []*panelToastTicket
	toastUnmounted      bool
}

func (pw *PanelPopoutWindow) windowID() string {
	if pw == nil {
		return ""
	}
	if pw.WindowID != "" {
		return pw.WindowID
	}
	return state.PanelWindowID(pw.ID)
}

// EnsureScope 惰性关联并返回本独立面板窗口专属的 WindowScope（当 a 非空时登记到 App 窗口表并绑定 Win 句柄）。
func (pw *PanelPopoutWindow) EnsureScope(a *state.App) *state.WindowScope {
	if pw == nil {
		return nil
	}
	winID := pw.windowID()
	if pw.WindowID == "" {
		pw.WindowID = winID
	}
	if a != nil {
		pw.Scope = a.EnsureWindow(winID, true)
	} else if pw.Scope == nil {
		pw.Scope = &state.WindowScope{
			WindowID: winID,
			Popout:   true,
		}
	}
	if pw.Win != nil {
		pw.Scope.Win = pw.Win
	}
	return pw.Scope
}

func (a *view) disposePanelScope(pw *PanelPopoutWindow) {
	if a == nil || !a.ready || pw == nil {
		return
	}
	winID := pw.windowID()
	if pw.Scope != nil {
		a.disposeWindowIf(winID, pw.Scope)
		return
	}
	a.disposeWindow(winID)
}

func (a *view) popoutPanelTab(tabID int) {
	if a == nil || !a.ready || tabID <= 0 || a.host.DetachPanelTab == nil {
		return
	}
	id := a.host.nextPanelWinID + 1
	winID := state.PanelWindowID(id)
	ref, ok := a.host.DetachPanelTab(tabID, winID)
	if !ok || !ref.Valid() {
		return
	}
	a.host.nextPanelWinID = id
	if ref.Owner.WindowID == "" {
		ref = ref.WithWindow(winID)
	}
	if a.host.ClosePanelAddMenu != nil {
		a.host.ClosePanelAddMenu()
	}

	pw := &PanelPopoutWindow{
		ID:       id,
		WindowID: winID,
		TabRef:   ref,
	}
	pwScope := a.ensurePanelScope(pw)

	tabLabel := ""
	if a.host.PanelTabLabel != nil {
		tabLabel = a.host.PanelTabLabel(ref, locales.In(locales.ActiveLocale()))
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
	if a.appHost.MainWindowBounds != nil {
		if mb := a.appHost.MainWindowBounds(); mb.Width > 0 && mb.Height > 0 {
			opts.X = mb.X + 72
			opts.Y = mb.Y + 72
		}
	}

	factory := a.appHost.NewPopoutWindow
	if factory == nil {
		factory = DefaultPopoutWindowFactory
	}
	win := factory(opts)
	if win == nil {
		// 因为窗口工厂可能返回 nil，所以先清理临时 WindowScope，并优先将已脱离标签回停靠（失败则释放）以避免标签孤立。
		a.disposePanelScope(pw)
		recovered := false
		if a.host.DockPanelTab != nil {
			_, recovered = a.host.DockPanelTab(ref.ID, statewf.PanelOwnerKey{
				WindowID:  state.MainWindowID,
				SessionID: ref.Owner.SessionID,
			})
		}
		if !recovered && a.host.ClosePanelTab != nil {
			a.host.ClosePanelTab(ref.ID, true)
		}
		a.signals.Notify(kit.DomainPanel, kit.DomainLayout)
		return
	}
	if runtime.GOOS == "windows" {
		if mw, ok := win.(interface{ SetAutoHideMenuBar(bool) }); ok {
			mw.SetAutoHideMenuBar(true)
		}
	}
	if a.host.BindPopoutWebViewFactory != nil {
		if wv, ok := win.(interface {
			NewWebView(mygo.WebViewOptions) (*mygo.WebView, error)
		}); ok {
			a.host.BindPopoutWebViewFactory(ref.ID, wv.NewWebView)
		}
	}
	pw.Win = win
	pwScope.Win = win
	a.host.panelWindows = append(a.host.panelWindows, pw)

	rt := a.rt
	host := a.host.orEmpty()
	win.OnClose(func(e *mygo.CloseEvent) {
		if pw.Closing || pw.Docking {
			return
		}
		if host.PanelTabNeedsCloseConfirm != nil && host.PanelTabNeedsCloseConfirm(pw.TabRef.ID) {
			e.PreventDefault()
			rt.PostUI(func() {
				// 因为异步投递期间窗口可能已关闭或回停靠，所以再次守卫避免写入过期确认框。
				if pw.Closing || pw.Docking {
					return
				}
				closeTitle := ""
				if host.PanelTabLabel != nil {
					closeTitle = host.PanelTabLabel(pw.TabRef, locales.In(locales.ActiveLocale()))
				}
				mainWin := a.mainWindow()
				mainWin.Confirms.TerminalClose = &state.TerminalCloseConfirmState{
					TabID: pw.TabRef.ID,
					Title: closeTitle,
				}
				mainWin.SyncConfirmDialogSignals()
				a.signals.Notify(kit.DomainOverlays, kit.DomainPanel)
				if a.appHost.FocusMainWindow != nil {
					a.appHost.FocusMainWindow()
				}
			})
		}
	})
	a.attachPanelPopoutFocus(pw, win)
	win.OnClosed(func() {
		a.setPopoutWindowFocused(pw, false)
		rt.PostUI(func() {
			alreadyClosing := pw.Closing
			pw.Closing = true
			a.cleanupPanelWindowOverlays(pw)
			a.drainPanelPopoutToasts(pw)
			a.removePanelWindow(pw)
			a.disposePanelScope(pw)
			// 因为 closePanelWindow(pw, true) 会先置 Closing=true 并完成解绑与释放，所以仅在原生关窗路径补调一次。
			if !alreadyClosing && !pw.Docking {
				if host.BindPopoutWebViewFactory != nil {
					host.BindPopoutWebViewFactory(pw.TabRef.ID, nil)
				}
				if host.ClosePanelTab != nil {
					host.ClosePanelTab(pw.TabRef.ID, true)
				}
			}
			a.signals.Notify(kit.DomainPanel, kit.DomainOverlays)
		})
	})
	a.signals.Notify(kit.DomainPanel, kit.DomainLayout)
}

func (a *view) removePanelWindow(target *PanelPopoutWindow) {
	a.setPopoutWindowFocused(target, false)
	next := a.host.panelWindows[:0]
	for _, pw := range a.host.panelWindows {
		if pw != target {
			next = append(next, pw)
		}
	}
	a.host.panelWindows = next
}

func (a *view) closePanelWindow(pw *PanelPopoutWindow, disposeTab bool) {
	if a == nil || !a.ready || pw == nil || pw.Closing {
		return
	}
	wasDocking := pw.Docking
	pw.Closing = true
	a.setPopoutWindowFocused(pw, false)
	a.cleanupPanelWindowOverlays(pw)
	a.drainPanelPopoutToasts(pw)
	if !disposeTab {
		pw.Docking = true
	}
	a.removePanelWindow(pw)
	a.disposePanelScope(pw)
	// 因为原生子 WebView 须在宿主 OS 窗口关闭前解绑，所以非回停靠路径在此先传 nil 解绑一次。
	if !wasDocking && a.host.BindPopoutWebViewFactory != nil {
		a.host.BindPopoutWebViewFactory(pw.TabRef.ID, nil)
	}
	if pw.Win != nil {
		pw.Win.Close()
	}
	if disposeTab && a.host.ClosePanelTab != nil {
		a.host.ClosePanelTab(pw.TabRef.ID, true)
	}
	a.signals.Notify(kit.DomainPanel, kit.DomainOverlays)
}

func (a *view) dockPanelWindow(pw *PanelPopoutWindow) {
	if a == nil || !a.ready || pw == nil || !pw.TabRef.Valid() || pw.Docking || pw.Closing {
		return
	}
	if a.hasBlockingNavModal(true, true) {
		if a.appHost.FocusMainWindow != nil {
			a.appHost.FocusMainWindow()
		}
		return
	}
	a.closeSettings()
	mainWin := a.mainWindow()
	mainWin.CmdK.Open = false
	mainWin.SyncCmdKSignals()
	mainWin.CloseTransientPopovers()

	pw.Docking = true
	ref := pw.TabRef
	if a.host.BindPopoutWebViewFactory != nil {
		a.host.BindPopoutWebViewFactory(ref.ID, nil)
	}
	a.closePanelWindow(pw, false)

	ownerSID := ref.Owner.SessionID
	if ownerSID != "" && ownerSID != a.currentID() {
		if _, ok := a.findSession(ownerSID); ok && a.host.OpenSession != nil {
			a.host.OpenSession(ownerSID)
		}
	}
	if a.host.DockPanelTab != nil {
		a.host.DockPanelTab(ref.ID, statewf.PanelOwnerKey{
			WindowID:  state.MainWindowID,
			SessionID: ownerSID,
		})
	}
	a.signals.Notify(kit.DomainPanel, kit.DomainLayout)
	a.notifyAndFocusMainWindow()
}

func (a *view) notifyAndFocusMainWindow() {
	if dispatch := a.rt.DispatchFn(); dispatch != nil {
		dispatch(func() {})
	}
	if a.appHost.FocusMainWindow != nil {
		a.appHost.FocusMainWindow()
	}
}

func (a *view) pushToastToFocusedPanelWindow(t ui.Toast) bool {
	if a == nil || !a.ready || a.host == nil {
		return false
	}
	for _, pw := range a.host.panelWindows {
		if pw != nil && !pw.Closing && pw.Win != nil && pw.Win.IsFocused() {
			a.enqueuePanelWindowToast(pw, t)
			return true
		}
	}
	return false
}

func (a *view) enqueuePanelWindowToast(pw *PanelPopoutWindow, t ui.Toast) {
	if a == nil || !a.ready {
		return
	}
	if pw == nil || pw.Closing {
		a.enqueueToast(t)
		return
	}
	if len(pw.PendingToasts) == 0 {
		pw.pendingToastTickets = nil
	} else if len(pw.pendingToastTickets) != len(pw.PendingToasts) {
		pw.pendingToastTickets = make([]*panelToastTicket, len(pw.PendingToasts))
	}

	countsRef := a.toastCountsRef()
	genRef := a.toastCountGenRef()
	tk := &panelToastTicket{id: t.ID, origClose: t.OnClose}
	if t.ID != "" {
		if *countsRef == nil {
			*countsRef = map[string]int{}
		}
		if *genRef == nil {
			*genRef = map[string]int{}
		}
		(*countsRef)[t.ID]++
		(*genRef)[t.ID]++
		tk.gen = (*genRef)[t.ID]
	}
	t.OnClose = func() {
		if tk.closed {
			return
		}
		tk.closed = true
		if tk.id != "" && (*genRef)[tk.id] == tk.gen {
			delete(*countsRef, tk.id)
		}
		// 窗口已关闭或卸载后到达的过期 OnClose 不再触发旧窗口业务清理回调。
		if pw.Closing || pw.toastUnmounted {
			return
		}
		if tk.origClose != nil {
			tk.origClose()
		}
	}

	replaced := false
	if t.ID != "" {
		for i := range pw.PendingToasts {
			if pw.PendingToasts[i].ID == t.ID {
				pw.PendingToasts[i] = t
				pw.pendingToastTickets[i] = tk
				replaced = true
				break
			}
		}
	}
	if !replaced {
		pw.PendingToasts = append(pw.PendingToasts, t)
		pw.pendingToastTickets = append(pw.pendingToastTickets, tk)
	}
	a.signals.Notify(kit.DomainOverlays)
	if pw.Win != nil {
		pw.Win.Update(func() {})
	}
}

func (a *view) drainPanelPopoutToasts(pw *PanelPopoutWindow) {
	if a == nil || !a.ready || pw == nil {
		return
	}
	// 先通过 state.App 标记该面板窗 Toast 所有者已进入关闭态，阻断残余帧消费并允许卸载后 GC。
	a.drainPopoutToasts(pw, nil)
	if len(pw.PendingToasts) == 0 {
		pw.pendingToastTickets = nil
		return
	}
	items := append([]ui.Toast(nil), pw.PendingToasts...)
	tickets := pw.pendingToastTickets
	pw.PendingToasts = pw.PendingToasts[:0]
	pw.pendingToastTickets = nil

	countsRef := a.toastCountsRef()
	for i, item := range items {
		if i < len(tickets) && tickets[i] != nil {
			item.OnClose = tickets[i].origClose
			// 因为 EnqueueToast 会对同 ID 计数 +1，所以迁回主窗前先抵消一次以保持累计次数不变。
			if item.ID != "" && *countsRef != nil && (*countsRef)[item.ID] > 0 {
				(*countsRef)[item.ID]--
			}
		}
		a.enqueueToast(item)
	}
}

func (a *view) buildPanelWindowView(pw *PanelPopoutWindow) {
	if a == nil || !a.ready || pw == nil {
		return
	}
	c := ui.Current()
	winScope := a.ensurePanelScope(pw)
	winScope.BindOverlaysDomainBridge()
	anim.BindWindowScrollClaim(c)
	anim.BindWindowLightboxOwnership(c)
	paneID := panelPopoutPaneID(pw)
	overlays.BindPanelPopoutPaneID(paneID)

	palReader := a.windowPaletteReader()
	theme.Bind(palReader)
	c.Root().Style(s.Background(func() s.Color { return palReader.Get().Shell })).ObserveInput(func(ev ui.InputEvent) {
		winScope.ShiftHeld = ev.Mods&ui.Shift != 0
	})
	winSize := c.Size()
	ui.Watch(func() float32 { return winSize.Get().Width }, func(winW, _ float32) {
		if winW > 0 {
			winScope.LastWinW = winW
		}
	})
	a.dispatchPanelWindowShortcuts(pw)
	pw.toastUnmounted = false
	ui.OnCleanup(func() { pw.toastUnmounted = true })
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
	ui.Column().Key(fmt.Sprintf("pw-root-%d", pw.ID)).Style(
		s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background),
	).Children(func() {
		ui.Row().Key(fmt.Sprintf("pw-hdr-%d", pw.ID)).Style(
			s.Height(headerH), s.NoShrink(true), s.Width(s.Fill),
			s.Padding(0, rightPad, 0, leftPad), leftPadAttr, s.Gap(8), s.Align(s.Center),
			s.BorderWidth(0, 0, 1, 0),
			s.BorderColor(theme.ColorOf(palReader, func(cur theme.Palette) s.Color { return cur.LineSoft })),
		).DragWindow().Children(func() {
			ui.Icon(func() *ui.SVG {
				a.signals.Watch(kit.DomainPanel)
				if a.host.PanelTabIcon != nil {
					return a.host.PanelTabIcon(pw.TabRef)
				}
				return icons.Folder
			}).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text(func() string {
				a.signals.Watch(kit.DomainPanel)
				m := locales.In(c.Locale())
				if a.host.PanelTabLabel != nil {
					return a.host.PanelTabLabel(pw.TabRef, m)
				}
				return ""
			}).Style(
				s.FontSize(13.5), s.FontWeight(600), s.TextColor(s.Palette.Text),
				s.SingleLine(true), s.Grow(1), s.MinWidth(0),
			)

			a.popoutPinButton(fmt.Sprintf("pw-pin-%d", pw.ID), pinnedSig, palReader, func() {
				pw.AlwaysOnTop = !pw.AlwaysOnTop
				pinnedSig.Set(pw.AlwaysOnTop)
				if pw.Win != nil {
					pw.Win.SetAlwaysOnTop(pw.AlwaysOnTop)
				}
			})

			a.popoutHeaderButton(fmt.Sprintf("pw-dock-%d", pw.ID), locales.WindowDockToMain, icons.CornerDownLeft, palReader, func() {
				a.dockPanelWindow(pw)
			})
			if runtime.GOOS == "windows" {
				onMin, onMax, onClose := bridge.BindPopoutWindowCaptionActions(pw.Win)
				a.buildWinCaptionButtonsForLive(headerH, fmt.Sprintf("pw-%d", pw.ID), func() bool {
					a.signals.Watch(kit.DomainPanel)
					a.signals.Watch(kit.DomainOverlays)
					return a.host.PanelTabHasGitDialog != nil && a.host.PanelTabHasGitDialog(pw.TabRef.ID)
				}, onMin, onMax, onClose)
			}
		})

		ui.Column().Key(fmt.Sprintf("pw-body-%d", pw.ID)).Style(
			s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
		).Children(func() {
			if a.host.BuildSinglePanelTabContent != nil {
				a.host.BuildSinglePanelTabContent(winScope, pw.TabRef, 0)
			}
		})
	})
	a.buildPanelWindowExtras(pw, locales.In(ui.Untrack(c.Locale)))
	a.buildPanelWindowLightbox(winScope, paneID)
	a.buildToastViewportAt(headerH + 8)
}

func (a *view) notifyPopoutWindows() {
	if a == nil || !a.ready {
		return
	}
	for _, sw := range a.sessionWindows() {
		if sw != nil && sw.Win != nil {
			sw.Win.Update(func() {})
		}
	}
	for _, pw := range a.host.panelWindows {
		if pw != nil && pw.Win != nil {
			pw.Win.Update(func() {})
		}
	}
}

func (a *view) closeAllPopoutWindows(disposeTabs bool) {
	if a == nil || !a.ready {
		return
	}
	for sid := range a.sessionWindows() {
		a.closeSessionWindow(sid)
	}
	for len(a.host.panelWindows) > 0 {
		a.closePanelWindow(a.host.panelWindows[0], disposeTabs)
	}
}
