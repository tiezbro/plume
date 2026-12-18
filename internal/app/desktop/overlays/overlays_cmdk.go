// overlays_cmdk.go 渲染 Cmd+K 快速命令面板，动效与交互对齐旧版 Plume CommandPalette（Overlay 原地微缩放、退场卸 Modal、AutoFocus 与 ui.For 零重建列表）。
package overlays

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) buildCmdKOverlay(win *state.WindowScope) {
	if win == nil {
		win = a.app.MainWindow()
	}
	r := theme.Reader()
	ovSig := win.OverlaySignals()
	win.WatchOverlaysDomainBridge()
	reducedOf := theme.ReducedOf(r)
	reducedFn := func() bool { return a.app.WatchReduceMotion() || reducedOf() }
	openReader := ovSig.CmdKOpen.Get
	var localTrack theme.DialogMotionTrack
	track := &localTrack
	if !win.Popout {
		track = &a.host.cmdKTrack
	}
	dialog := overlay.BindDialogHost(track, openReader, reducedFn)
	ui.Show(dialog.Mounted.Get, func() {
		a.buildCmdKOverlayBody(win, r, dialog)
	})
}

func (a *view) buildCmdKOverlayBody(
	win *state.WindowScope, r ui.Reader[theme.Palette], dialog *overlay.DialogHost,
) {
	c := ui.Current()
	openReader := dialog.Open
	animating := dialog.Animating
	winSize := c.Size()
	ovSig := win.OverlaySignals()
	leavingReader := func() bool { return !openReader() }
	inkCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaintCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })

	querySig := ovSig.CmdKQuery
	activeSig := ovSig.CmdKActive
	scrollSt := kit.EnsureScroll(&win.CmdK.Scroll)

	closeCmdK := func() {
		if !win.CmdK.Open {
			return
		}
		win.CmdK.Open = false
		win.SyncCmdKSignals()
	}

	snapMemo := ui.NewMemoFunc(func() cmdKViewSnap {
		a.app.Signals.Watch(kit.DomainSidebar)
		a.app.Signals.Watch(kit.DomainPanel)
		a.app.Signals.Watch(kit.DomainSettings)
		a.app.Signals.Watch(kit.DomainPlugins)
		return a.buildCmdKSnap(locales.In(c.Locale()), querySig.Get())
	}, nil)
	keysMemo := ui.NewMemoFunc(func() []string { return snapMemo.Get().keys }, slices.Equal)

	execEntry := func(e CmdKEntry) {
		if !win.CmdK.Open {
			return
		}
		win.CmdK.Open = false
		win.SyncCmdKSignals()
		if e.Run != nil {
			e.Run()
		}
	}

	panelWFn := func() s.Length { return s.Px(min(float32(560), max(float32(320), winSize.Get().Width-40))) }
	maxCardHFn := func() s.Length { return s.Px(max(float32(220), winSize.Get().Height-32)) }
	maxListHVal := func() float32 { return min(float32(420), max(float32(180), winSize.Peek().Height*0.55)) }
	maxListHFn := func() s.Length { return s.Px(min(float32(420), max(float32(180), winSize.Get().Height*0.55))) }

	scrollActiveIntoView := func(idx int) {
		const estRowH float32 = 38
		listH := maxListHVal()
		top := float32(idx) * estRowH
		bot := top + estRowH
		curY := scrollSt.Y()
		if top < curY {
			scrollSt.ScrollTo(0, top)
		} else if bot > curY+listH-16 {
			scrollSt.ScrollTo(0, max(float32(0), bot-(listH-16)))
		}
	}

	var searchInput *ui.TextInputElement
	pointerGate := overlay.NewPointerHoverGate()
	firstOpenWatch := true
	ui.Watch(openReader, func(nextOpen, _ bool) {
		if firstOpenWatch {
			firstOpenWatch = false
			if nextOpen {
				c.Post(func() {
					if win.CmdK.Open && searchInput != nil && searchInput.Valid() {
						searchInput.Focus()
					}
				})
			}
			return
		}
		if !nextOpen {
			return
		}
		pointerGate.Reset()
		c.Post(func() {
			if win.CmdK.Open && searchInput != nil && searchInput.Valid() {
				searchInput.Focus()
			}
		})
	})

	dialog.Build(overlay.DialogHostSpec{
		BackdropKey: "cmdk-backdrop", HostKey: "cmdk-host",
		OnBackdropPress: func(down bool) {
			if down && win.CmdK.Open {
				closeCmdK()
			}
		},
	}, func() {
		card := ui.Column().Key("cmdk-card").Style(
			s.Width(panelWFn), s.MaxHeight(maxCardHFn), s.BorderWidth(1), s.Overflow(s.Clip),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(
					s.Radius(cur.RDialog), s.Background(cur.Float),
					s.BorderColor(cur.LineFloat), theme.DialogShadowAttr(cur.DarkMix),
				)
			}),
		).Role(ui.RoleDialog).Label(locales.MenuCommandPalette)

		dialog.BindCard(card)
		ui.Show(openReader, func() {
			card.OverlayShortcut(0, ui.KeyEscape, closeCmdK)
			card.OverlayShortcut(ui.Cmd, ui.KeyK, closeCmdK)
		})
		card.OnPointerMove(func(px, py float32) {
			if !win.CmdK.Open || animating.Peek() {
				return
			}
			pointerGate.ObserveMove(card, px, py)
		})

		card.Children(func() {
			ui.Row().Key("cmdk-search-row").Style(
				s.Width(s.Fill), s.Height(46), s.Padding(0, 14), s.Gap(10), s.Align(s.Center),
				s.BorderWidth(0, 0, 1, 0),
				s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
			).Children(func() {
				ui.Icon(icons.Search).Style(s.Width(15), s.Height(15), s.TextColor(inkFaintCol), s.NoShrink(true))
				searchInput = ui.TextInputBase(querySig)
				searchInput.Placeholder(locales.CmdKSearchPlaceholder)
				searchInput.Key("cmdk-input").
					Label(locales.CmdKSearchLabel).
					Ref(&win.CmdK.InputHandle).
					AutoFocus().
					Style(s.FontSize(14), s.TextColor(inkCol), s.PlaceholderColor(inkFaintCol), s.Grow(1), s.MinWidth(0))
				searchInput.OnChange(func() {
					q := querySig.Peek()
					win.CmdK.Query = q
					if q != win.CmdK.PrevQuery {
						win.CmdK.PrevQuery = q
						win.CmdK.Active = 0
						activeSig.Set(0)
						pointerGate.LockKeyboard()
						scrollSt.ScrollTo(0, 0)
					}
				})
				moveActive := func(entries []CmdKEntry, delta int) {
					if len(entries) == 0 {
						return
					}
					next := (activeSig.Peek() + delta + len(entries)) % len(entries)
					win.CmdK.Active = next
					activeSig.Set(next)
					pointerGate.LockKeyboard()
					scrollActiveIntoView(next)
				}
				searchInput.OnTextKey(func(k ui.TextKey) bool {
					if !win.CmdK.Open {
						return false
					}
					entries := snapMemo.Peek().entries
					switch k.Key {
					case ui.KeyDown:
						moveActive(entries, 1)
						return true
					case ui.KeyUp:
						moveActive(entries, -1)
						return true
					case ui.KeyEnter:
						if idx := activeSig.Peek(); idx >= 0 && idx < len(entries) {
							execEntry(entries[idx])
						}
						return true
					case ui.KeyEscape:
						closeCmdK()
						return true
					}
					return false
				})
				ui.Text("Esc").Style(
					s.FontSize(11), s.TextColor(inkFaintCol), s.Padding(2, 5), s.BorderWidth(1), s.NoShrink(true),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(s.Radius(cur.RXS), s.BorderColor(cur.LineSoft))
					}),
				)
			})

			ui.Column().Key("cmdk-list-wrap").Style(s.Width(s.Fill), s.Height(maxListHFn)).Children(func() {
				layout.NativeScroll("cmdk-scroll", scrollSt, layout.NativeScrollOptions{
					TopInset: 4, BottomInset: func() float32 { return 4 },
				}, func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(6, 6, 14, 6), s.Gap(2)).Children(func() {
						ui.Show(func() bool { return len(keysMemo.Get()) == 0 }, func() {
							ui.Box().Style(s.Width(s.Fill), s.Padding(24, 12), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
								ui.Text(locales.CmdKEmpty).Style(s.FontSize(13), s.TextColor(inkFaintCol))
							})
						})
						ui.For(keysMemo, func(k string) string { return k }, func(rowKey string) {
							a.buildCmdKRow(win, rowKey, snapMemo, activeSig, r, inkCol, inkFaintCol, leavingReader, animating, pointerGate, execEntry)
						})
					})
				})
				ui.Show(func() bool { return scrollSt.MaxY() > 2 && scrollSt.Y() < scrollSt.MaxY()-2 }, func() {
					fade := ui.Box().Key("cmdk-fade-bottom").Style(
						s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(0), s.Height(22),
					).PassThrough(true).Draw(func(painter *ui.Painter, rect ui.Rect) {
						curFloat := r.Peek().Float
						painter.FillGradient(rect, ui.LinearGradient{From: curFloat.Alpha(0), To: curFloat, Angle: 180}, 0)
					})
					theme.RepaintOn(fade, r)
				})
			})
		})
	})
}

func (a *view) buildCmdKRow(
	win *state.WindowScope,
	rowKey string, snapMemo ui.Reader[cmdKViewSnap], activeSig *ui.Signal[int],
	r ui.Reader[theme.Palette], inkCol, inkFaintCol func() s.Color,
	leavingReader func() bool, animating ui.Reader[bool], pointerGate *overlay.PointerHoverGate,
	execEntry func(CmdKEntry),
) {
	initEntry, _, _ := snapMemo.Peek().lookup(rowKey)
	hoveredSig := ui.NewSignal(false)
	curEntry := func() CmdKEntry {
		e, _, _ := snapMemo.Get().lookup(rowKey)
		return e
	}
	isSelected := func() bool {
		snap := snapMemo.Get()
		_, idx, ok := snap.lookup(rowKey)
		if !ok || len(snap.entries) == 0 {
			return false
		}
		return idx == min(max(0, activeSig.Get()), len(snap.entries)-1)
	}

	ui.Column().Key("cmdk-item-"+rowKey).Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
		ui.Show(func() bool {
			snap := snapMemo.Get()
			e, idx, ok := snap.lookup(rowKey)
			return ok && e.Group != "" && (idx == 0 || snap.entries[idx-1].Group != e.Group)
		}, func() {
			ui.Text(func() string { return curEntry().Group }).Style(
				s.FontSize(11.5), s.FontWeight(500), s.TextColor(inkFaintCol),
				s.Dynamic(func() s.Attr {
					_, idx, _ := snapMemo.Get().lookup(rowKey)
					topPad := float32(6)
					if idx == 0 {
						topPad = 2
					}
					return s.Padding(topPad, 8, 2, 8)
				}),
			)
		})

		var row ui.Element
		row = action.RowSurface(primitive.ClickableBoxSpec{
			Key:      "cmdk-row-" + rowKey,
			Label:    func() string { return curEntry().Title },
			Tone:     primitive.ToneBare,
			Radius:   primitive.RadiusBtn,
			Height:   34,
			Padding:  s.Padding(0, 10),
			Selected: isSelected,
			ExtraStyle: []s.Attr{
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					bg, fg := s.Transparent, cur.Icon
					if isSelected() {
						bg, fg = cur.CardHover, cur.Ink
					}
					return s.Of(s.Background(bg), s.TextColor(fg), theme.HoverAttr(cur.Animating))
				}),
			},
			OnHover: func(in bool) {
				hoveredSig.Set(in)
				if !in || !win.CmdK.Open || animating.Peek() || !pointerGate.CanHoverSelect() {
					return
				}
				if _, idx, ok := snapMemo.Peek().lookup(rowKey); ok && activeSig.Peek() != idx {
					win.CmdK.Active = idx
					activeSig.Set(idx)
				}
			},
			OnClick: func() {
				if e, _, ok := snapMemo.Peek().lookup(rowKey); ok {
					execEntry(e)
				}
			},
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
					kit.AnimatedIcon("cmdk-ic-"+rowKey, initEntry.Icon, 15, s.Color{}, func() bool {
						return isSelected() || hoveredSig.Get()
					})
					ui.Text(func() string { return curEntry().Title }).Style(
						s.FontSize(13.5), s.TextColor(inkCol), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
					)
					ui.Show(func() bool { return curEntry().Subtitle != "" }, func() {
						ui.Text(func() string { return curEntry().Subtitle }).Style(
							s.FontSize(12), s.TextColor(inkFaintCol), s.SingleLine(true), s.NoShrink(true),
						)
					})
				})
			},
		})
		row.OnPointerMove(func(lx, ly float32) {
			if !win.CmdK.Open || animating.Peek() {
				return
			}
			if pointerGate.OnPointerMove(row, lx, ly) {
				if _, idx, ok := snapMemo.Peek().lookup(rowKey); ok && activeSig.Peek() != idx {
					win.CmdK.Active = idx
					activeSig.Set(idx)
				}
			}
		})
	})
}
