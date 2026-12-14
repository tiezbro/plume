// panel_skin_studio.go 渲染居中的「换肤工坊」模态弹窗壳层、配色皮肤标题工具条、系统外观分段器与异常提示。
package skinstudio

import (
	"math"
	"runtime"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	skinStudioThumbHeight   float32 = 84
	skinStudioNameHeight    float32 = 36
	skinStudioAddMinHeight  float32 = 122
	skinStudioGridGap       float32 = 12
	skinStudioCardMinWidth  float32 = 120
	skinStudioContentPadX   float32 = 16
	skinStudioModalMaxWidth float32 = 660
	skinStudioModalMaxH     float32 = 760
	skinStudioModalHeaderH  float32 = 48
)

// openSkinStudio 打开「换肤工坊」居中模态弹窗，并收起设置页、命令面板与瞬态弹层。
func (a *view) openSkinStudio() {
	if a == nil {
		return
	}
	if a.mainWin != nil {
		a.mainWin.CloseTransientPopovers()
	}
	if a.host != nil && a.host.ClosePanelAddMenu != nil {
		a.host.ClosePanelAddMenu()
	}
	if a.skinStudio != nil {
		a.skinStudio.DismissQuickPopover()
	}
	if a.mainWin != nil {
		a.mainWin.CmdK.Open = false
		a.mainWin.SyncCmdKSignals()
	}
	if a.closeSettings != nil {
		a.closeSettings()
	}
	if a.skinStudio != nil {
		a.skinStudio.DialogOpen = true
	}
	if a.signals != nil {
		a.signals.Notify(kit.DomainOverlays, kit.DomainSettings)
	}
}

// SkinStudioGridCols 按 Electron CSS `repeat(auto-fill, minmax(min(100%, 120px), 1fr))` 与 12px 间距推导列数。
func SkinStudioGridCols(scrollW float32) int {
	if scrollW <= 0 {
		return 2
	}
	avail := scrollW - skinStudioContentPadX*2
	if avail < skinStudioCardMinWidth {
		return 1
	}
	cols := int((avail + skinStudioGridGap) / (skinStudioCardMinWidth + skinStudioGridGap))
	if cols < 1 {
		return 1
	}
	return cols
}

func skinStudioModalSize(winW, winH float32) (width, height float32) {
	margin := float32(64)
	switch {
	case winW < 520:
		margin = 16
	case winW < 760:
		margin = 24
	}
	width = min(winW-margin, skinStudioModalMaxWidth)
	if minW := min(winW, float32(320)); width < minW {
		width = minW
	}
	maxAvailH := max(float32(0), winH-32)
	if maxAvailH <= 0 {
		maxAvailH = winH
	}
	height = min(winH*0.86, skinStudioModalMaxH)
	if height > maxAvailH {
		height = maxAvailH
	}
	if minH := min(maxAvailH, float32(300)); height < minH {
		height = minH
	}
	return width, height
}

// buildSkinStudioOverlay 渲染「换肤工坊」模态弹窗：复用统一开关轨迹动效、半透明暗幕（保持底层换肤实时可见）与子弹窗关闭守卫。
func (a *view) buildSkinStudioOverlay() {
	c := ui.Current()
	pal := theme.Reader()
	reducedOfPal := theme.ReducedOf(pal)
	winSize := c.Size()
	reducedFn := func() bool { return a.reduceMotion() || reducedOfPal() }
	openReader := func() bool {
		_ = a.signals.Watch(kit.DomainOverlays)
		return a.skinStudio.DialogOpen
	}
	track := &a.host.dialogTrack
	dialog := overlay.BindDialogHost(track, openReader, reducedFn)
	mounted := dialog.Mounted
	firstOpen := true
	ui.Watch(openReader, func(open, _ bool) {
		if firstOpen {
			firstOpen = false
			if !open {
				return
			}
		}
		if open {
			sz := winSize.Peek()
			if sz.Width > 0 && sz.Width < kit.CompactWindowWidth && a.sidebarOpen != nil && *a.sidebarOpen {
				*a.sidebarOpen = false
				a.signals.Notify(kit.DomainLayout)
			}
		}
	})
	firstMounted := true
	ui.Watch(mounted.Get, func(isMounted, _ bool) {
		if firstMounted {
			firstMounted = false
			return
		}
		if !isMounted {
			a.skinStudio.SuppressBackdropPress = false
		}
	})

	ui.Show(mounted.Get, func() {

		dialog.Build(overlay.DialogHostSpec{
			BackdropKey: "skin-studio-backdrop", HostKey: "skin-studio-host",
			OnBackdropPress: func(down bool) {
				if !down {
					a.skinStudio.SuppressBackdropPress = false
					return
				}
				if !a.skinStudio.DialogOpen || a.hasSkinStudioChildDialog() {
					a.skinStudio.SuppressBackdropPress = true
					return
				}
				if !a.skinStudio.SuppressBackdropPress {
					a.skinStudio.DialogOpen = false
					a.signals.Notify(kit.DomainOverlays)
				}
			},
		}, func() {
			card := ui.Column().Key("skin-studio-dialog").Style(
				s.Position(s.Absolute),
				s.Left(func() s.Length {
					sz := winSize.Get()
					w, _ := skinStudioModalSize(sz.Width, sz.Height)
					return s.Px(float32(math.Round(float64((sz.Width - w) / 2))))
				}),
				s.Top(func() s.Length {
					sz := winSize.Get()
					_, h := skinStudioModalSize(sz.Width, sz.Height)
					return s.Px(float32(math.Round(float64((sz.Height - h) / 2))))
				}),
				s.Width(func() s.Length {
					sz := winSize.Get()
					w, _ := skinStudioModalSize(sz.Width, sz.Height)
					return s.Px(w)
				}),
				s.Height(func() s.Length {
					sz := winSize.Get()
					_, h := skinStudioModalSize(sz.Width, sz.Height)
					return s.Px(h)
				}),
				s.BorderWidth(1), s.Overflow(s.Clip),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RDialog), s.Background(cur.Shell), s.BorderColor(cur.LineSoft), theme.DialogShadowAttr(cur.DarkMix))
				}),
			).Role(ui.RoleDialog).Label(locales.SkinStudioTitle)
			dialog.BindCard(card)

			// backdrop 覆盖整屏拦截卡片外点击；不用 card.OnPressOutside，避免点击浮在更上层的 Toast 时误关弹窗。
			ui.Show(openReader, func() {
				card.OverlayShortcut(0, ui.KeyEscape, func() {
					if a.skinStudio.DialogOpen && !a.hasSkinStudioChildDialog() {
						a.skinStudio.DialogOpen = false
						a.signals.Notify(kit.DomainOverlays)
					}
				})
			})

			card.Children(func() {
				header := ui.Row().Key("skin-studio-modal-header").Style(
					s.Height(skinStudioModalHeaderH), s.NoShrink(true), s.Width(s.Fill),
					s.Align(s.Center), s.Padding(0, 10, 0, 16), s.Gap(8),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Line })),
				)
				if runtime.GOOS == "darwin" {
					header.DragWindow()
				}
				header.Children(func() {
					ui.Icon(icons.Palette).Style(s.Width(16), s.Height(16), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })), s.NoShrink(true))
					ui.Text(locales.SkinStudioTitle).Style(
						s.FontSize(theme.FontH3), s.FontWeight(theme.WeightSemibold),
						s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })), s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
					)
					ui.Spacer()
					closeTipFn := locales.SettingsCloseTooltip
					action.IconButton(action.IconSpec{
						Key:      "skin-studio-close",
						Icon:     icons.Close,
						Label:    closeTipFn,
						Tooltip:  closeTipFn,
						Size:     30,
						IconSize: 15,
						Tone:     action.IconToneMuted,
						OnClick: func() {
							if !a.skinStudio.DialogOpen {
								return
							}
							a.skinStudio.DialogOpen = false
							a.signals.Notify(kit.DomainOverlays)
						},
					})
				})
				a.buildSkinStudioBody(winSize)
			})
		})
	})
}

type skinStudioGridKey struct {
	cols    int
	ready   bool
	skinSig string
}

func (a *view) buildSkinStudioBody(winSize ui.Reader[ui.Size]) {
	c := ui.Current()
	pal := theme.Reader()
	msgsFn := func() locales.Messages { return locales.In(c.Locale()) }

	var scrollSize ui.Reader[ui.Size]
	layout.NativeScroll("skin-studio-scroll", kit.EnsureScroll(&a.skinStudio.Scroll), layout.NativeScrollOptions{
		TopInset: 6, BottomInset: func() float32 { return 6 },
		OnScrollElement: func(sc ui.Element) { scrollSize = sc.Size() },
	}, func() {
		colsMemo := ui.NewMemo(func() int {
			var w float32
			if scrollSize != nil {
				w = scrollSize.Get().Width
			}
			if w <= 0 {
				sz := winSize.Get()
				dw, _ := skinStudioModalSize(sz.Width, sz.Height)
				w = max(float32(0), dw-2)
			}
			return SkinStudioGridCols(w)
		})
		selMemo := ui.NewMemo(func() quickSelectionSnap {
			_ = a.signals.Watch(kit.DomainOverlays)
			_ = a.signals.Watch(kit.DomainTheme)
			activeSkin, hasActive := a.activeStudioSkin()
			return quickSelectionSnap{
				ready: a.skinStudio.LoadErr == nil, hasActive: hasActive,
				activeSkinID: activeSkin.ID, prefTheme: a.prefs.Theme,
			}
		})
		gridKeyMemo := ui.NewMemo(func() skinStudioGridKey {
			_ = a.signals.Watch(kit.DomainOverlays)
			_ = a.signals.Watch(kit.DomainTheme)
			var sb strings.Builder
			for _, sk := range a.skinStudio.View.Skins {
				sb.WriteString(sk.ID)
				sb.WriteByte('|')
				sb.WriteString(sk.Name)
				sb.WriteByte('\n')
			}
			return skinStudioGridKey{cols: colsMemo.Get(), ready: a.skinStudio.LoadErr == nil, skinSig: sb.String()}
		})

		ui.Column().Key("skin-studio-content").Style(
			s.Width(s.Fill), s.Padding(14, skinStudioContentPadX, 24, skinStudioContentPadX), s.Gap(14),
		).Children(func() {
			a.buildSkinStudioBackdropCard()
			ui.Column().Key("skin-studio-skins").Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
				a.buildSkinStudioHead(msgsFn, selMemo)
				a.buildSkinStudioSystemThemeRow(msgsFn, selMemo)
				ui.Show(func() bool {
					_ = a.signals.Watch(kit.DomainOverlays)
					_ = a.signals.Watch(kit.DomainTheme)
					return a.skinStudio.LoadErr != nil
				}, func() { a.buildSkinStudioProblemBanner(msgsFn) })
				ui.Show(func() bool {
					_ = a.signals.Watch(kit.DomainOverlays)
					return a.skinStudio.ActionErr != nil && !a.hasSkinStudioChildDialog()
				}, func() {
					ui.Text(func() string {
						_ = a.signals.Watch(kit.DomainOverlays)
						return skinStudioErrorText(msgsFn(), a.skinStudio.ActionErr)
					}).Style(s.FontSize(theme.FontControl), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Danger })))
				})
				ui.DynamicOn(gridKeyMemo.Get, func(gk skinStudioGridKey) {
					if gk.ready {
						a.buildSkinStudioGrid(msgsFn, gk.cols, selMemo)
					}
				})
			})
		})
	})
}

func (a *view) buildSkinStudioHead(msgsFn func() locales.Messages, selMemo *ui.Memo[quickSelectionSnap]) {
	pal := theme.Reader()
	ui.Row().Key("skin-studio-head").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Text(func() string { return msgsFn().SkinStudioSkinsTitle() }).Style(
			s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightSemibold),
			s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })),
		)
		ui.Spacer()
		ui.Row().Style(s.Align(s.Center), s.Gap(2), s.NoShrink(true)).Children(func() {
			cardRadius := theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Radius(cur.RCard) })
			aiTip := func() string { return msgsFn().SkinStudioAi() }
			action.IconButton(action.IconSpec{
				Key:      "skin-act-ai",
				Icon:     icons.Paintbrush,
				Label:    aiTip,
				Tooltip:  aiTip,
				Size:     theme.HeightMD,
				IconSize: 15,
				Tone:     action.IconToneAccent,
				OnClick:  func() { a.draftAISkinDesign(msgsFn()) },
			}).Style(cardRadius)
			impTip := func() string { return msgsFn().SkinStudioImport() }
			action.IconButton(action.IconSpec{
				Key:      "skin-act-import",
				Icon:     icons.ClipboardPaste,
				Label:    impTip,
				Tooltip:  impTip,
				Size:     theme.HeightMD,
				IconSize: 15,
				Tone:     action.IconToneAccent,
				Disabled: func() bool { return !selMemo.Get().ready },
				OnClick: func() {
					a.skinStudio.ActionErr = nil
					a.skinStudio.ImportSource = ""
					a.skinStudio.ImportDialogOpen = true
					a.skinStudio.ImportFocusPend = true
					a.signals.Notify(kit.DomainOverlays)
				},
			}).Style(cardRadius)
			restTip := func() string { return msgsFn().SkinStudioRestore() }
			action.IconButton(action.IconSpec{
				Key:      "skin-act-restore",
				Icon:     icons.RotateCcw,
				Label:    restTip,
				Tooltip:  restTip,
				Size:     theme.HeightMD,
				IconSize: 15,
				Tone:     action.IconToneAccent,
				Disabled: func() bool {
					sel := selMemo.Get()
					return !sel.ready || !sel.hasActive
				},
				OnClick: func() { a.applySkinStudioID(nil) },
			}).Style(cardRadius)
		})
	})
}
