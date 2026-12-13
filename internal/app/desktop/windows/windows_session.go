// windows_session.go 负责独立会话弹出窗口的打开、关闭、消息发送与完整视图渲染。
package windows

import (
	"runtime"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/desktop/bridge"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type sessionToolbarContributor interface {
	BuildSessionToolbar(m locales.Messages, sessionID string)
}

func (a *view) resolvedWindowThemeTarget(watchPrefs bool) kit.ThemeTarget {
	dark := a.prefs.Theme == string(mygo.ThemeDark)
	if a.host.ResolvedDarkTarget != nil {
		dark = a.host.ResolvedDarkTarget()
	}
	var skinOv *theme.SkinOverride
	if a.host.ActiveSkinOverride != nil {
		skinOv = a.host.ActiveSkinOverride()
	}
	fontDark := dark
	if a.host.EffectiveDarkTarget != nil {
		fontDark = a.host.EffectiveDarkTarget()
	}
	reduced := a.reduceMotion()
	if watchPrefs {
		reduced = a.watchReduceMotion()
	}
	return kit.ThemeTarget{
		Dark:     dark,
		Accent:   a.prefs.ResolvedAccentColorFor(dark),
		Contrast: a.prefs.ContrastValueFor(dark),
		Base:     a.prefs.CustomBaseColors(),
		Skin:     skinOv,
		Reduced:  reduced,
		UIFont:   a.prefs.UiFontStackFor(fontDark),
	}
}

// resolvedWindowPaletteAndFont 消费浅/深独立外观访问器（强调色、对比度与 UI 字体栈），同时兼容仅注入 ResolvedThemePalette 的单测。
func (a *view) resolvedWindowPaletteAndFont() (theme.Palette, string) {
	if a.host.ResolvedDarkTarget != nil {
		t := a.resolvedWindowThemeTarget(false)
		var out theme.Palette
		if t.Skin != nil {
			acc := t.Skin.Accent
			if !acc.IsSet() || acc.A == 0 {
				acc = t.Accent
			}
			out = theme.ApplySkin(theme.Compute(t.Skin.Dark, acc, t.Contrast), *t.Skin)
		} else {
			out = kit.PlumePaletteWithColors(t.Dark, t.Accent, t.Contrast, t.Base)
		}
		out.Reduced = t.Reduced
		return out, t.UIFont
	}
	if a.host.ResolvedThemePalette != nil {
		out := a.host.ResolvedThemePalette()
		return out, a.prefs.UiFontStackFor(out.DarkMix >= 0.5)
	}
	t := a.resolvedWindowThemeTarget(false)
	out := kit.PlumePaletteWithColors(t.Dark, t.Accent, t.Contrast, t.Base)
	out.Reduced = t.Reduced
	return out, t.UIFont
}

// windowPaletteReader 为独立弹出窗口构造响应式主题读取器，自动同步原生 ui.Theme 与 UI 字体栈。
func (a *view) windowPaletteReader() ui.Reader[theme.Palette] {
	theme.BindPointerCursor(ui.NewMemo(func() bool {
		a.signals.Watch(kit.DomainSettings)
		return a.prefs.UsePointerCursorEnabled()
	}))
	if a.host.ResolvedDarkTarget == nil && a.host.ResolvedThemePalette != nil {
		memo := ui.NewMemo(func() theme.Palette {
			a.signals.Watch(kit.DomainTheme)
			return a.host.ResolvedThemePalette()
		})
		ui.Effect(func() {
			p := memo.Get()
			anim.ApplyPlumeThemeContextWithFont(p, a.prefs.UiFontStackFor(p.DarkMix >= 0.5))
		})
		return memo
	}
	return kit.NewThemeResolver(func() kit.ThemeTarget {
		a.signals.Watch(kit.DomainTheme)
		return a.resolvedWindowThemeTarget(true)
	})
}

func (a *view) buildSessionPluginToolbar(m locales.Messages, sessionID string) {
	if (a.rt == nil || a.rt.Ext == nil || a.rt.Ext.Plugins == nil) || sessionID == "" {
		return
	}
	for _, plug := range a.rt.Ext.Plugins.EnabledPlugins() {
		if tc, ok := plug.(sessionToolbarContributor); ok {
			tc.BuildSessionToolbar(m, sessionID)
		}
	}
}

// --- 独立会话窗口（在新窗口中打开）---

func (a *view) openSessionWindow(sessionID string) {
	if sessionID == "" {
		return
	}
	a.mainWindow().CloseTransientPopovers()
	if a.panels.SessionWindows == nil {
		a.panels.SessionWindows = map[string]*state.SessionPopoutWindow{}
	}
	if existing := a.panels.SessionWindows[sessionID]; existing != nil && existing.Win != nil {
		existing.Win.Focus()
		return
	}
	a.host.ShowSession(sessionID)
	if target := a.mainDraftPane(sessionID); target != nil {
		a.savePaneDraft(target)
	}
	sw := &state.SessionPopoutWindow{
		SessionID: sessionID,
		Viewport:  state.TranscriptViewport{QnavHovered: -1},
	}
	cp := sw.EnsurePane()
	swScope := a.ensureSessionScope(sw)
	swScope.EnsurePane(cp)
	cp.Composer.PendingFocus = true
	a.restorePaneDraft(cp)

	opts := mygo.WindowOptions{
		Title:          a.host.SessionTitleByID(sessionID) + " — Plume",
		Width:          780,
		Height:         640,
		MinWidth:       460,
		MinHeight:      420,
		TitleBarStyle:  mygo.TitleBarHidden,
		TitleBarHeight: 32,
		Content:        ui.View(func() { a.buildSessionWindowView(sw) }),
	}
	if runtime.GOOS == "darwin" {
		opts.TitleBarStyle = mygo.TitleBarHiddenInset
		opts.TitleBarHeight = 44
		opts.TrafficLightPosition = &mygo.Point{X: 16, Y: 14}
	} else if runtime.GOOS == "windows" {
		opts.HideWindowButtons = true
	}
	if a.appHost.MainWindowBounds != nil {
		if mb := a.appHost.MainWindowBounds(); mb.Width > 0 && mb.Height > 0 {
			opts.X = mb.X + 52
			opts.Y = mb.Y + 52
		}
	}

	factory := a.appHost.NewPopoutWindow
	if factory == nil {
		factory = DefaultPopoutWindowFactory
	}
	win := factory(opts)
	if runtime.GOOS == "windows" {
		if mw, ok := win.(interface{ SetAutoHideMenuBar(bool) }); ok {
			mw.SetAutoHideMenuBar(true)
		}
	}
	sw.Win = win
	swScope.Win = win
	a.panels.SessionWindows[sessionID] = sw
	a.attachSessionPopoutFocus(sw, win)
	rt := a.rt
	win.OnClosed(func() {
		a.setPopoutWindowFocused(sw, false)
		rt.PostUI(func() {
			alreadyClosing := sw.Closing
			if !alreadyClosing && sw.InputDirty {
				a.syncSessionWindowDraft(sw)
			}
			sw.Closing = true
			if !alreadyClosing {
				a.cleanupSessionWindowOverlays(sw)
				a.drainPopoutToasts(sw, &sw.PendingToasts)
			}
			if cur := a.panels.SessionWindows[sessionID]; cur == sw {
				delete(a.panels.SessionWindows, sessionID)
			}
			a.disposeWindowIf(state.SessionWindowID(sessionID), sw.Scope)
			a.signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
		})
	})
}

func (a *view) buildSessionWindowView(sw *state.SessionPopoutWindow) {
	swScope := a.ensureSessionScope(sw)
	cp := sw.EnsurePane()
	ps := swScope.EnsurePane(cp)
	a.bindWindowPopout(sw)
	swScope.BindOverlaysDomainBridge()
	c := ui.Current()
	anim.BindWindowScrollClaim(c)
	anim.BindWindowLightboxOwnership(c)

	palReader := a.windowPaletteReader()
	theme.Bind(palReader)
	c.Root().Style(s.Background(func() s.Color { return palReader.Get().Shell })).ObserveInput(func(ev ui.InputEvent) {
		swScope.ShiftHeld = ev.Mods&ui.Shift != 0
		if a.host.ObserveSelectionQuotePopoutInput != nil {
			a.host.ObserveSelectionQuotePopoutInput(sw, ev)
		}
	})
	winSize := c.Size()
	firstWinSync := true
	ui.Watch(func() float32 { return winSize.Get().Width }, func(winW, _ float32) {
		if winW > 0 {
			swScope.LastWinW = winW
			cp.StageW = winW
			if firstWinSync {
				if _, changed := swScope.EnvCard.SyncStageWidthQuiet(winW); changed {
					c.Post(swScope.EnvCard.Touch)
				}
			} else {
				swScope.EnvCard.SyncStageWidth(winW)
			}
		}
		firstWinSync = false
	})
	a.watchPopoutPendingToasts(c, sw, &sw.PendingToasts, func() bool { return !sw.Closing })

	headerH, leftPad, rightPad := float32(32), float32(12), float32(12)
	barReader := c.TitleBar()
	if runtime.GOOS == "darwin" {
		headerH = 44
	} else if runtime.GOOS == "windows" {
		rightPad = 0
	}
	leftPadAttr := s.PaddingLeft(leftPad)
	if runtime.GOOS == "darwin" {
		leftPadAttr = s.PaddingLeft(func() float32 {
			return max(barReader.Get().Left+10, float32(78))
		})
	}

	pinnedSig := ui.NewSignal(sw.AlwaysOnTop)
	ui.Column().Key("sw-root-"+sw.SessionID).Style(
		s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background),
	).Children(func() {
		if a.host.BuildBackdropLayer != nil {
			ui.Box().Key("sw-backdrop-host-outer-"+sw.SessionID).Style(
				s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0), s.ZIndex(-1),
			).IgnoreInput(true).Children(func() {
				a.host.BuildBackdropLayer("outer")
			})
		}
		ui.Row().Key("sw-header-"+sw.SessionID).Style(
			s.Height(headerH), s.NoShrink(true), s.Width(s.Fill),
			s.Padding(0, rightPad, 0, leftPad), leftPadAttr, s.Gap(6), s.Align(s.Center),
			s.BorderWidth(0, 0, 1, 0),
			s.BorderColor(theme.ColorOf(palReader, func(cur theme.Palette) s.Color { return cur.LineSoft })),
		).DragWindow().Children(func() {
			if a.host.BuildChatTitleControlFor != nil {
				a.host.BuildChatTitleControlFor(swScope, sw.SessionID, ps)
			} else {
				ui.Icon(icons.Folder).Style(
					s.Width(15), s.Height(15),
					s.TextColor(theme.ColorOf(palReader, func(cur theme.Palette) s.Color { return cur.InkFaint })),
					s.NoShrink(true),
				)
				ui.Text(func() string {
					a.signals.Watch(kit.DomainSidebar)
					_ = c.Locale()
					if a.host.SessionTitleByID != nil {
						return a.host.SessionTitleByID(sw.SessionID)
					}
					return ""
				}).Style(
					s.FontSize(func() float32 {
						a.signals.Watch(kit.DomainSettings)
						return a.prefs.FontSizeValue()
					}),
					s.FontWeight(400), s.TextColor(s.Palette.Text),
					s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
				)
			}
			ui.Spacer().Style(s.MinWidth(4))
			ui.Row().Key("sw-session-toolbar-"+sw.SessionID).Style(
				s.NoShrink(true), s.Align(s.Center), s.Gap(4),
			).Children(func() {
				a.buildSessionPluginToolbar(locales.In(ui.Untrack(c.Locale)), sw.SessionID)
				a.buildEnvironmentToggleForPane(cp)
			})

			a.popoutPinButton("sw-pin-"+sw.SessionID, pinnedSig, palReader, func() {
				sw.AlwaysOnTop = !sw.AlwaysOnTop
				pinnedSig.Set(sw.AlwaysOnTop)
				if sw.Win != nil {
					sw.Win.SetAlwaysOnTop(sw.AlwaysOnTop)
				}
			})

			a.popoutHeaderButton("sw-dock-"+sw.SessionID, locales.WindowOpenInMain, icons.ArrowUpRight, palReader, func() {
				if a.hasBlockingNavModal(true, true) {
					if a.appHost.FocusMainWindow != nil {
						a.appHost.FocusMainWindow()
					}
					return
				}
				sid := sw.SessionID
				a.closeSettings()
				mainWin := a.mainWindow()
				mainWin.CmdK.Open = false
				mainWin.SyncCmdKSignals()
				mainWin.CloseTransientPopovers()
				a.closeSessionWindow(sid)
				a.host.OpenSession(sid)
				if a.appHost.FocusMainWindow != nil {
					a.appHost.FocusMainWindow()
				}
			})
			if runtime.GOOS == "windows" {
				onMin, onMax, onClose := bridge.BindPopoutWindowCaptionActions(sw.Win)
				a.buildWinCaptionButtonsFor(headerH, "sw-"+sw.SessionID, false, onMin, onMax, onClose)
			}
		})

		ui.Row().Key("sw-body-"+sw.SessionID).Style(
			s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
		).Children(func() {
			if a.host.BuildChatPaneFor != nil {
				a.host.BuildChatPaneFor(swScope, ps)
			} else if a.host.BuildComposerFor != nil {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
					if a.host.BuildBackdropLayer != nil {
						hasMsgs := ui.NewMemo(func() bool {
							a.signals.Watch(kit.DomainChat)
							sv := a.viewForPane(cp)
							return sv != nil && len(sv.Messages) > 0
						})
						mountBackdrop := func(scope string) {
							ui.Box().Key("sw-backdrop-host-"+scope+"-"+sw.SessionID).Style(
								s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0), s.ZIndex(-1),
							).IgnoreInput(true).Children(func() {
								a.host.BuildBackdropLayer(scope)
							})
						}
						ui.Show(hasMsgs.Get, func() { mountBackdrop("in_chat") }, func() { mountBackdrop("new_chat") })
					}
					ui.Spacer()
					a.host.BuildComposerFor(swScope, ps)
				})
			}
		})
	})
	a.buildSessionWindowOverlays(swScope, ps)
	a.buildToastViewportAt(headerH + 8)
}
