// panel_skin_studio_popover.go 渲染左侧栏「换肤工坊」按钮悬停触发的快捷切换浮层（纯 MyGo 1.0 Retained Mode）：
// 支持 120ms 移入延迟、200ms 移出跨隙保活、系统外观三态快切、全皮肤双色预览卡网格与一键打开完整弹窗，
// 通过 theme.Reader() 原地响应式更新样式，切换皮肤与明暗期间零销毁重建。
package skinstudio

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	skinStudioPopoverOpenDelay  = 120 * time.Millisecond
	skinStudioPopoverCloseDelay = 200 * time.Millisecond
)

type quickSelectionSnap struct {
	ready        bool
	hasActive    bool
	activeSkinID string
	prefTheme    string
}

type quickGridKey struct {
	loc     string
	ready   bool
	errText string
	skinSig string
}

func (a *view) hasQuickPopoverBlocker() bool {
	if a.SkinStudio.DialogOpen || a.hasSkinStudioChildDialog() {
		return true
	}
	if a.host != nil && a.host.HasModalBackdropOpen != nil && a.host.HasModalBackdropOpen() {
		return true
	}
	if a.Host.IsWindowFocused != nil && !a.Host.IsWindowFocused() {
		return true
	}
	return a.Settings.SettingsOpen || a.Overlays.CmdK.Open || a.Overlays.Lightbox.Active != nil ||
		a.Overlays.Popovers.NotifyOpen || a.SessionList.Menu != nil ||
		a.Workspace.ProjectMenu != nil || a.SessionList.ProjectSortMenuOpen || a.SessionList.Shortcuts.HasOverlay() ||
		a.Overlays.Popovers.PermOpen || a.Overlays.ModelMenu.Open ||
		a.Overlays.Popovers.ThinkingOpen || a.Overlays.Popovers.ContextOpen || a.Panels.PanelAddMenuOpen
}

func (a *view) ensureRailHoverSig() *ui.Signal[bool] {
	if a.SkinStudio.RailHoverSig == nil {
		a.SkinStudio.RailHoverSig = ui.NewSignal(a.SkinStudio.RailHovered)
	}
	return a.SkinStudio.RailHoverSig
}

func (a *view) bindQuickPopoverTrigger(btn ui.Element) {
	hoverSig := a.ensureRailHoverSig()
	btn.Ref(&a.SkinStudio.RailBtnHandle)
	btn.OnHover(func(in bool) {
		a.SkinStudio.RailHovered = in
		if !in {
			a.SkinStudio.QuickSuppressed = false
		}
		hoverSig.Set(in)
	})
	btn.OnPress(func(down bool) {
		if down {
			a.SkinStudio.RailHovered = false
			hoverSig.Set(false)
		}
	})
}

type skinQuickPopoverCtrl struct {
	a              *view
	c              *ui.Context
	pal            ui.Reader[theme.Palette]
	openSig        *ui.Signal[bool]
	disposed       bool
	openCancel     func()
	closeCancel    func()
	lastAnchorRect ui.Rect
}

func (ctrl *skinQuickPopoverCtrl) stopOpen() {
	if ctrl.openCancel != nil {
		ctrl.openCancel()
		ctrl.openCancel = nil
	}
}

func (ctrl *skinQuickPopoverCtrl) stopClose() {
	if ctrl.closeCancel != nil {
		ctrl.closeCancel()
		ctrl.closeCancel = nil
	}
}

func (ctrl *skinQuickPopoverCtrl) hasAnchor() bool {
	st := &ctrl.a.SkinStudio
	if st.RailBtnHandle.Valid() {
		if b := st.RailBtnHandle.Bounds(); b.W > 0 && b.H > 0 {
			ctrl.lastAnchorRect = b
		}
		return true
	}
	return st.QuickPopoverOpen && ctrl.pal.Peek().Animating && ctrl.lastAnchorRect.W > 0 && ctrl.lastAnchorRect.H > 0
}

func (ctrl *skinQuickPopoverCtrl) dismiss() {
	st := &ctrl.a.SkinStudio
	ctrl.stopOpen()
	ctrl.stopClose()
	ctrl.a.host.quickCardHovered = false
	st.DismissQuickPopover()
	if st.RailHovered {
		st.QuickSuppressed = true
	}
	ctrl.openSig.Set(false)
	ctrl.a.Signals.Notify(kit.DomainOverlays)
}

func (ctrl *skinQuickPopoverCtrl) reconcile() {
	if ctrl.disposed {
		return
	}
	st := &ctrl.a.SkinStudio
	if !st.RailHovered {
		st.QuickSuppressed = false
	}
	if ctrl.a.hasQuickPopoverBlocker() || !ctrl.hasAnchor() {
		ctrl.stopOpen()
		ctrl.stopClose()
		ctrl.a.host.quickCardHovered = false
		st.DismissQuickPopover()
		ctrl.openSig.Set(false)
		return
	}
	now := ctrl.c.Now()
	if st.QuickPopoverOpen {
		ctrl.reconcileOpen(now)
		return
	}
	ctrl.reconcileClosed(now)
}

func (ctrl *skinQuickPopoverCtrl) reconcileOpen(now time.Time) {
	st := &ctrl.a.SkinStudio
	ctrl.stopOpen()
	if st.RailHovered || ctrl.a.host.quickCardHovered {
		ctrl.stopClose()
		st.QuickLeaveSince = time.Time{}
		ctrl.openSig.Set(true)
		return
	}
	if ctrl.closeCancel != nil {
		return
	}
	rem := skinStudioPopoverCloseDelay
	if st.QuickLeaveSince.IsZero() {
		st.QuickLeaveSince = now
	} else if elapsed := now.Sub(st.QuickLeaveSince); elapsed >= skinStudioPopoverCloseDelay {
		ctrl.a.host.quickCardHovered = false
		st.DismissQuickPopover()
		ctrl.openSig.Set(false)
		return
	} else {
		rem = skinStudioPopoverCloseDelay - elapsed
	}
	expectedLeave := st.QuickLeaveSince
	ctrl.closeCancel = ctrl.c.After(rem, func() {
		ctrl.closeCancel = nil
		if ctrl.disposed || !st.QuickPopoverOpen || st.RailHovered || ctrl.a.host.quickCardHovered || !st.QuickLeaveSince.Equal(expectedLeave) {
			return
		}
		ctrl.a.host.quickCardHovered = false
		st.DismissQuickPopover()
		ctrl.openSig.Set(false)
		ctrl.a.Signals.Notify(kit.DomainOverlays)
	})
}

func (ctrl *skinQuickPopoverCtrl) reconcileClosed(now time.Time) {
	st := &ctrl.a.SkinStudio
	ctrl.stopClose()
	ctrl.openSig.Set(false)
	if !st.RailHovered || st.QuickSuppressed {
		ctrl.stopOpen()
		st.QuickHoverSince = time.Time{}
		return
	}
	if ctrl.openCancel != nil {
		return
	}
	rem := skinStudioPopoverOpenDelay
	if st.QuickHoverSince.IsZero() {
		st.QuickHoverSince = now
	} else if elapsed := now.Sub(st.QuickHoverSince); elapsed >= skinStudioPopoverOpenDelay {
		rem = 0
	} else {
		rem = skinStudioPopoverOpenDelay - elapsed
	}
	if rem <= 0 {
		st.QuickPopoverOpen = true
		st.QuickLeaveSince = time.Time{}
		ctrl.openSig.Set(true)
		return
	}
	expectedHover := st.QuickHoverSince
	ctrl.openCancel = ctrl.c.After(rem, func() {
		ctrl.openCancel = nil
		if ctrl.disposed || !st.RailHovered || st.QuickSuppressed || !st.QuickHoverSince.Equal(expectedHover) || ctrl.a.hasQuickPopoverBlocker() || !ctrl.hasAnchor() {
			return
		}
		ctrl.a.CloseTransientPopovers()
		st.QuickPopoverOpen = true
		st.QuickLeaveSince = time.Time{}
		ctrl.openSig.Set(true)
		ctrl.a.Signals.Notify(kit.DomainOverlays)
	})
}

func (a *view) buildQuickPopoverHeader(pal ui.Reader[theme.Palette]) {
	controlCursor := theme.ControlCursor()

	ui.Row().Key("skin-quick-header").Style(
		s.Width(s.Fill), s.Padding(8, 8, 8, 12), s.Align(s.Center), s.Gap(6),
	).Children(func() {
		ui.Icon(icons.Palette).Style(
			s.Width(14), s.Height(14),
			s.TextColor(func() s.Color { return pal.Get().InkMuted }), s.NoShrink(true),
		)
		ui.Text(locales.SkinStudioTitle).Style(
			s.FontSize(theme.FontControl), s.FontWeight(theme.WeightSemibold),
			s.TextColor(func() s.Color { return pal.Get().Ink }),
			s.SingleLine(true), s.Grow(1), s.MinWidth(0),
		)
		moreBtn := ui.ButtonBase().Key("skin-quick-open-modal").Group().Style(
			s.Height(24), s.Padding(0, 6), s.Radius(func() float32 { return pal.Get().RSM }),
			s.Align(s.Center), s.Justify(s.Center), s.Cursor(controlCursor),
			s.Background(s.Transparent),
			s.Dynamic(func() s.Attr {
				cur := pal.Get()
				return s.Of(s.Hover(s.Background(cur.CardHover)), s.Pressed(s.Background(cur.Elevated)), theme.HoverAttr(cur.Animating))
			}),
		).Label(ui.Untrack(locales.SkinStudioOpenPanel))
		moreBtn.Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(2)).Children(func() {
				fgDyn := s.Dynamic(func() s.Attr {
					cur := pal.Get()
					return s.Of(s.TextColor(cur.InkMuted), s.GroupHover(s.TextColor(cur.Ink)), s.GroupPressed(s.TextColor(cur.Ink)))
				})
				ui.Text(locales.CommonMore).Style(s.FontSize(theme.FontCaption), s.SingleLine(true), fgDyn)
				ui.Icon(icons.Chevron).Style(s.Width(12), s.Height(12), s.NoShrink(true), fgDyn)
			})
		})
		moreBtn.OnClick(func() { a.openSkinStudio() })
	})
}

func (a *view) buildQuickPopoverBody(pal ui.Reader[theme.Palette], scrollMaxH float32) {
	c := ui.Current()
	st := &a.SkinStudio
	selMemo := ui.NewMemo(func() quickSelectionSnap {
		_ = a.Signals.Watch(kit.DomainTheme)
		_ = a.Signals.Watch(kit.DomainOverlays)
		activeSkin, hasActive := a.activeStudioSkin()
		return quickSelectionSnap{
			ready: st.LoadErr == nil, hasActive: hasActive,
			activeSkinID: activeSkin.ID, prefTheme: a.Prefs.Theme,
		}
	})
	gridKeyMemo := ui.NewMemo(func() quickGridKey {
		_ = a.Signals.Watch(kit.DomainTheme)
		_ = a.Signals.Watch(kit.DomainOverlays)
		loc := c.Locale()
		errText := ""
		if st.LoadErr != nil {
			errText = skinStudioErrorText(locales.In(loc), st.LoadErr)
		}
		var sig strings.Builder
		for _, sk := range st.View.Skins {
			sig.WriteString(sk.ID)
			sig.WriteByte('|')
			sig.WriteString(sk.Name)
			sig.WriteByte('\n')
		}
		return quickGridKey{loc: loc, ready: st.LoadErr == nil, errText: errText, skinSig: sig.String()}
	})

	ui.DynamicOn(gridKeyMemo.Get, func(gk quickGridKey) {
		m := locales.In(gk.loc)
		ui.Column().Key("skin-quick-body").Style(s.Width(s.Fill), s.Padding(10), s.Gap(10)).Children(func() {
			a.buildQuickSystemThemeSeg(pal, m, gk.ready, selMemo)
			if !gk.ready {
				ui.Text(gk.errText).Style(s.FontSize(theme.FontCaption), s.TextColor(func() s.Color { return pal.Get().Danger }))
				return
			}
			layout.NativeScroll("skin-quick-scroll", kit.EnsureScroll(&st.QuickScroll), layout.NativeScrollOptions{
				MaxHeight: scrollMaxH, Shrink: true, DisableBounce: true,
				TopInset: 2, BottomInset: func() float32 { return 2 },
			}, func() {
				skins := st.View.Skins
				ui.Column().Key("skin-quick-grid").Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
					for start := 0; start < len(skins); start += 2 {
						ui.Row().Key(fmt.Sprintf("skin-quick-row-%d", start)).Style(
							s.Width(s.Fill), s.Gap(6), s.Align(s.Stretch),
						).Children(func() {
							for col := 0; col < 2; col++ {
								if idx := start + col; idx < len(skins) {
									a.buildQuickSkinChip(pal, m, skins[idx], selMemo)
								} else {
									ui.Box().Style(s.Grow(1), s.MinWidth(0))
								}
							}
						})
					}
				})
			})
		})
	})
}

func (a *view) buildSkinStudioQuickPopover() {
	c := ui.Current()
	pal := theme.Reader()
	st := &a.SkinStudio
	ctrl := &skinQuickPopoverCtrl{
		a:       a,
		c:       c,
		pal:     pal,
		openSig: ui.NewSignal(st.QuickPopoverOpen && !a.hasQuickPopoverBlocker() && st.RailBtnHandle.Valid()),
	}
	ui.OnCleanup(func() {
		ctrl.disposed = true
		ctrl.stopOpen()
		ctrl.stopClose()
	})

	hoverSig := a.ensureRailHoverSig()
	type quickWatchKey struct {
		ovRev uint64
		hover bool
	}
	firstWatch := true
	ui.Watch(func() quickWatchKey {
		return quickWatchKey{ovRev: a.Signals.Watch(kit.DomainOverlays), hover: hoverSig.Get()}
	}, func(_, _ quickWatchKey) {
		if firstWatch {
			firstWatch = false
			return
		}
		ctrl.reconcile()
	})
	if st.QuickPopoverOpen || (st.RailHovered && !st.QuickSuppressed) {
		c.Post(ctrl.reconcile)
	}

	winSize := c.Size()
	readAnchorRect := func() ui.Rect {
		_ = winSize.Get()
		_ = a.Signals.Watch(kit.DomainLayout)
		_ = a.Signals.Watch(kit.DomainSidebar)
		_ = a.Signals.Watch(kit.DomainOverlays)
		_ = pal.Get()
		if st.RailBtnHandle.Valid() {
			if b := st.RailBtnHandle.Bounds(); b.W > 0 && b.H > 0 {
				ctrl.lastAnchorRect = b
				return b
			}
		}
		return ctrl.lastAnchorRect
	}

	overlay.PopoverHost(ctrl.openSig.Get, overlay.PopoverHostOptions{}, func() {
		winH := winSize.Peek().Height
		scrollMaxH := float32(268)
		if winH > 0 {
			scrollMaxH = min(scrollMaxH, max(float32(120), winH-180))
		}
		overlay.Popover(overlay.PopoverSpec{
			Key: "skin-studio-quick-popover", AnchorRect: readAnchorRect,
			Placement: overlay.PlacementRight, Align: overlay.AlignEnd,
			Width: overlay.PopoverWidthPanel, MaxHeight: 420,
			Surface: overlay.SurfacePanel, NoScroll: true, Role: ui.RoleDialog,
			Label:   func() string { return ui.Untrack(locales.SkinStudioTitle) },
			OnClose: ctrl.dismiss,
			OnCard: func(card ui.Element) {
				card.OnHover(func(in bool) {
					if ctrl.disposed {
						return
					}
					a.host.quickCardHovered = in
					ctrl.reconcile()
				})
			},
			Header: func() { a.buildQuickPopoverHeader(pal) },
			Body:   func(_ ui.Element) { a.buildQuickPopoverBody(pal, scrollMaxH) },
		})
	})
}
