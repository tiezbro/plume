// effort.go 渲染输入框推理强度触发按钮与 19×3 点阵滑杆弹层（含最高档紫色脉冲与可折叠档位说明）。
package running

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	chatmodelmenu "plume/internal/app/chat/modelmenu"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	effortSliderCols = 19
	effortSliderRows = 3
)

func (a *view) thinkingModelAndOptions(cp *state.ChatPane) ([]kit.ThinkingOption, int) {
	model, ok := chatmodelmenu.ModelForPane(a.app, a.host.ModelMenu, cp)
	if !ok {
		model = a.app.CurrentComposerModel(a.app.ModelIdx)
	}
	options := kit.ThinkingOptionsForModel(model.SupportsThinking, model.ThinkingOptions)
	idx := kit.ThinkingOptionIndex(chatmodelmenu.ThinkingEffortForPane(a.app, a.host.ModelMenu, cp), options)
	return options, idx
}

// buildThinkingTriggerFor 为指定 ChatPane 画输入框右侧与模型选择器成对的推理强度按钮。
func (a *view) buildThinkingTriggerFor(iconOnly bool, cp *state.ChatPane) {
	ui.Show(func() bool {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		return len(a.app.Models) > 0
	}, func() {
		c := ui.Current()
		pal := theme.Reader()
		palRed := theme.ReducedOf(pal)
		readRed := func() bool { return a.app.ReduceMotion() || palRed() }
		readMsgs := func() locales.Messages { return locales.In(c.Locale()) }
		hoveredSig := ui.NewSignal(false)
		type triggerSnap struct {
			optVal, optLabel, tip string
			menuOpen              bool
		}
		scopeMemo := ui.NewMemo(func() string {
			_ = a.app.Signals.Watch(kit.DomainOverlays)
			_ = a.app.Signals.Watch(kit.DomainComposer)
			_ = a.app.Signals.Watch(kit.DomainSettings)
			_ = a.app.Signals.Watch(kit.DomainChat)
			return a.paneSessionMotionScope(cp)
		})
		win := a.app.WindowForPane(cp)
		ps := win.EnsurePane(cp)
		paneSig := ps.PaneSignals()
		snapMemo := ui.NewMemo(func() triggerSnap {
			_ = a.app.Signals.Watch(kit.DomainOverlays)
			_ = a.app.Signals.Watch(kit.DomainComposer)
			_ = a.app.Signals.Watch(kit.DomainSettings)
			_ = a.app.Signals.Watch(kit.DomainChat)
			m := readMsgs()
			options, idx := a.thinkingModelAndOptions(cp)
			opt := options[idx]
			lbl := opt.Label(m)
			menuOpen := paneSig != nil && paneSig.ThinkingOpen.Get()
			return triggerSnap{optVal: string(opt.Value), optLabel: lbl, tip: m.EffortTriggerTooltip(lbl), menuOpen: menuOpen}
		})
		activeHover := ui.NewMemo(func() bool { return snapMemo.Get().menuOpen || hoveredSig.Get() })

		roll := anim.VerticalRollTransition()
		spec := primitive.ClickableBoxSpec{
			Key:        paneScopedKey(cp, "thinking-btn"),
			Label:      func() string { return snapMemo.Get().tip },
			Tooltip:    func() string { return snapMemo.Get().tip },
			Tone:       primitive.ToneBare,
			Radius:     primitive.RadiusBtn,
			Height:     28,
			ShrinkZero: true,
			OnHover:    hoveredSig.Set,
			ExtraStyle: []s.Attr{
				theme.HoverOf(pal),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					bg := s.Transparent
					if activeHover.Get() {
						bg = cur.CardHover
					}
					return s.Background(bg)
				}),
			},
			OnClick: func() {
				if ps == nil {
					return
				}
				open := !snapMemo.Peek().menuOpen
				// 因为左右分屏与独立副窗思考档位弹层互不干扰，所以仅关闭本窗格旧弹层，绝不误关兄弟窗格或他窗。
				ps.CloseTransientPopovers()
				if open {
					_, idx := a.thinkingModelAndOptions(cp)
					ps.ThinkingOpen = true
					ps.ThinkingHelpOpen = false
					win.SetAnchorPane(cp)
					ps.ThinkingSliderVal = float64(idx)
				} else if win != nil && win.AnchorPaneID == ps.PaneID {
					win.ClearAnchorPane()
				}
				ps.SyncThinkingSignals()
			},
			Children: func(_ primitive.InteractiveState) {
				textCol := func() s.Color {
					cur := pal.Get()
					if activeHover.Get() {
						return cur.Ink
					}
					return cur.InkMuted
				}
				iconCol := func() s.Color {
					cur := pal.Get()
					if activeHover.Get() {
						return cur.Ink
					}
					return cur.Icon
				}
				ui.Box().Style(s.TextColor(iconCol), s.NoShrink(true)).Children(func() {
					kit.AnimatedIcon(paneScopedKey(cp, "effort-brain"), icons.Brain, 14, s.Color{}, activeHover)
				})
				if !iconOnly {
					lastScope := ui.Untrack(scopeMemo.Get)
					lastOptLabel := ui.Untrack(snapMemo.Get).optLabel
					slotMounted := false
					ui.Watch(snapMemo.Get, func(sn, _ triggerSnap) {
						if scopeMemo.Peek() == lastScope {
							lastOptLabel = sn.optLabel
						}
					})
					fadeSpec := ui.Animation{Duration: 110 * time.Millisecond, Ease: anim.EasePlumeOut, NonMotion: true}
					ui.DynamicOn(scopeMemo.Get, func(scope string) {
						curLabel := ui.Untrack(snapMemo.Get).optLabel
						fadeCross := slotMounted && scope != lastScope && curLabel != lastOptLabel && !ui.Untrack(readRed)
						slotMounted, lastScope, lastOptLabel = true, scope, curLabel
						slot := ui.Box().Key(paneScopedKey(cp, "effort-trigger-slot:"+scope)).Style(
							s.Height(22), s.Justify(s.Center), s.Align(s.Center), s.Overflow(s.Clip),
						)
						if fadeCross {
							fadeAnim := ui.NewAnimated(float32(0.25), fadeSpec)
							fadeAnim.Animate(1, fadeSpec)
							slot.Style(ui.LiveOpacity(fadeAnim))
						}
						slot.Children(func() {
							ui.DynamicOn(func() string { return snapMemo.Get().optVal }, func(val string) {
								lblBox := ui.Box().Key(paneScopedKey(cp, "effort-trigger-label-"+val))
								if !ui.Untrack(readRed) {
									theme.ApplyMotion(lblBox, roll)
								}
								lblBox.Children(func() {
									ui.Text(func() string { return snapMemo.Get().optLabel }).Style(
										s.FontSize(theme.FontControl), s.FontWeight(theme.WeightRegular), s.TextColor(textCol), s.SingleLine(true),
									)
								})
							})
						})
					})
					kit.DropdownChevron(
						paneScopedKey(cp, "effort-chev"),
						func() bool { return snapMemo.Get().menuOpen },
						12,
						theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.IconMuted }),
					)
				}
			},
		}
		if iconOnly {
			spec.Width = 28
			spec.Justify = s.Center
		} else {
			spec.Padding = s.Padding(0, 6)
			spec.Gap = 3
		}
		btn := primitive.ClickableBox(spec)
		if cp != nil {
			cp.ThinkingBtnHandle = btn
		}
	})
}

// buildThinkingMenuFor 为指定窗口与窗格作用域画点开推理强度按钮后的点阵滑杆弹层。
func (a *view) buildThinkingMenuFor(win *state.WindowScope, ps *state.PaneScope) {
	if win == nil {
		win = a.app.MainWindow()
	}
	if ps == nil && win != nil {
		ps = win.ActivePaneScope()
	}
	if win == nil || ps == nil {
		return
	}
	paneSig := ps.PaneSignals()
	win.WatchOverlaysDomainBridge()
	overlay.PopoverHost(func() bool {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		return paneSig.ThinkingOpen.Get()
	}, overlay.PopoverHostOptions{}, func() {
		if len(a.app.Models) == 0 {
			// 因为此处于构建期，不可写信号触发 OwnedWrites，所以仅归零窗格字段并早退。
			ps.ThinkingOpen = false
			return
		}
		c := ui.Current()
		pal := theme.Reader()
		palRed := theme.ReducedOf(pal)
		readRed := func() bool { return a.app.ReduceMotion() || palRed() }
		readMsgs := func() locales.Messages { return locales.In(c.Locale()) }
		inkMutedCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })
		inkFaintCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })
		targetPane := ps.Pane
		if targetPane == nil {
			targetPane = win.AnchorPane()
		}
		options, _ := a.thinkingModelAndOptions(targetPane)
		maxIdx := len(options) - 1

		roll := anim.VerticalRollTransition()
		const contentW float32 = overlay.PopoverWidthDefault - 2 - 24
		singleLineH := c.ShapeText("Ag", s.FontSize(13), 0).Height
		if singleLineH <= 0 {
			singleLineH = 13
		}
		const detailLineH float32 = 13 * 1.5
		detailMinH := detailLineH
		initMsgs := ui.Untrack(readMsgs)
		for _, opt := range options {
			h := c.ShapeText(opt.Detail(initMsgs), s.FontSize(13), contentW).Height
			lines := max(1, int(math.Ceil(float64(h)/float64(singleLineH)-0.1)))
			detailMinH = max(detailMinH, float32(lines)*detailLineH)
		}

		previewIdxSig := ui.NewSignal(-1)
		curIdxMemo := ui.NewMemo(func() int {
			_ = a.app.Signals.Watch(kit.DomainOverlays)
			_ = a.app.Signals.Watch(kit.DomainSettings)
			_ = a.app.Signals.Watch(kit.DomainChat)
			if pIdx := previewIdxSig.Get(); pIdx >= 0 {
				return min(max(0, pIdx), maxIdx)
			}
			_, idx := a.thinkingModelAndOptions(targetPane)
			return min(max(0, idx), maxIdx)
		})
		helpOpenSig := ui.NewSignal(ps.ThinkingHelpOpen)
		helpOpenMemo := ui.NewMemo(func() bool {
			_ = a.app.Signals.Watch(kit.DomainOverlays)
			_ = helpOpenSig.Get()
			return ps.ThinkingHelpOpen
		})

		anchorBtn := ps.AnchorButtonHandle(func(cp *state.ChatPane) ui.Element { return cp.ThinkingBtnHandle })
		overlay.Popover(overlay.PopoverSpec{
			Key:         ps.ScopedOverlayKey("thinking-menu"),
			Anchor:      anchorBtn,
			Column:      ps.PaneHandle(),
			Placement:   overlay.PlacementTop,
			Align:       overlay.AlignCenter,
			Width:       overlay.PopoverWidthDefault,
			Surface:     overlay.SurfacePanel,
			ClosePolicy: overlay.KeepOpen,
			Role:        ui.RoleGroup,
			Label:       func() string { return initMsgs.EffortTitle() },
			OnClose: func() {
				ps.ThinkingOpen = false
				ps.ThinkingHelpOpen = false
				helpOpenSig.Set(false)
				if win.AnchorPaneID == ps.PaneID {
					win.ClearAnchorPane()
				}
				ps.SyncThinkingSignals()
			},
			Body: func(_ ui.Element) {
				ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12)).Children(func() {
					// 标题行：推理强度 + 当前档位（普通蓝 / 最高档紫）+ 右侧「?」帮助按钮。
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Text(locales.EffortTitle).Style(s.FontSize(14), s.TextColor(inkMutedCol), s.SingleLine(true))
						ui.DynamicOn(curIdxMemo.Get, func(idx int) {
							opt, atMax := options[idx], len(options) > 1 && idx == maxIdx
							valCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color {
								if atMax {
									return cur.Violet
								}
								return cur.Accent
							})
							box := ui.Box().Key("effort-menu-val-" + string(opt.Value))
							if !ui.Untrack(readRed) {
								theme.ApplyMotion(box, roll)
							}
							box.Children(func() {
								ui.Text(func() string { return opt.Label(readMsgs()) }).Style(s.FontSize(14), s.FontWeight(500), s.TextColor(valCol), s.SingleLine(true))
							})
						})
						ui.Spacer()
						action.IconButton(action.IconSpec{
							Key:      "effort-help-btn",
							Icon:     icons.CircleHelp,
							Label:    locales.EffortHelpButton,
							Size:     22,
							IconSize: 13,
							Radius:   pal.Peek().RBtn,
							Active:   helpOpenMemo.Get,
							OnClick: func() {
								ps.ThinkingHelpOpen = !ps.ThinkingHelpOpen
								helpOpenSig.Set(ps.ThinkingHelpOpen)
							},
						})
					})

					// 方向标注：更快 ↔ 更聪明。
					ui.Row().Style(s.Width(s.Fill), s.Margin(8, 0, 6, 0), s.Justify(s.SpaceBetween), s.Align(s.Center)).Children(func() {
						ui.Text(locales.EffortFaster).Style(s.FontSize(13), s.TextColor(inkFaintCol), s.SingleLine(true))
						ui.Text(locales.EffortSmarter).Style(s.FontSize(13), s.TextColor(inkFaintCol), s.SingleLine(true))
					})

					// 点阵分档滑杆（19 列 × 3 行，支持点击、连续拖拽与方向键切档）。
					a.buildEffortDotSlider(ps, readMsgs, targetPane, curIdxMemo, previewIdxSig, maxIdx, options, readRed, pal)

					// 当前档位说明，固定为最大说明高度避免换档抖动。
					ui.Box().Style(s.Width(s.Fill), s.Margin(8, 0, 0, 0), s.MinHeight(detailMinH)).Children(func() {
						ui.DynamicOn(curIdxMemo.Get, func(idx int) {
							opt := options[idx]
							box := ui.Box().Key("effort-detail-" + string(opt.Value)).Style(s.Width(s.Fill))
							if !ui.Untrack(readRed) {
								theme.ApplyMotion(box, roll)
							}
							box.Children(func() {
								ui.Text(func() string { return opt.Detail(readMsgs()) }).Style(s.FontSize(13), s.LineHeight(1.5), s.TextColor(inkFaintCol))
							})
						})
					})

					// 可折叠的各档位说明（点击右上角「?」展开/收起）。
					anim.PlumeCollapseDynamic("effort-help", helpOpenMemo, readRed, func() {
						ui.Column().Style(
							s.Width(s.Fill), s.Margin(10, 0, 0, 0), s.Padding(10, 0, 0, 0),
							s.BorderWidth(1, 0, 0, 0), s.BorderColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineSoft })), s.Gap(4),
						).Children(func() {
							for idx, entry := range options {
								eIdx, eOpt := idx, entry
								ui.Row().Key("effort-help-"+string(eOpt.Value)).Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Start)).Children(func() {
									ui.Text(func() string { return eOpt.Label(readMsgs()) }).Style(
										s.MinWidth(28), s.NoShrink(true), s.FontSize(12), s.LineHeight(1.5),
										s.TextColor(func() s.Color {
											cur := pal.Get()
											if curIdxMemo.Get() == eIdx {
												return cur.Ink
											}
											return cur.InkFaint
										}),
									)
									ui.Text(func() string { return eOpt.Detail(readMsgs()) }).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.LineHeight(1.5), s.TextColor(inkFaintCol))
								})
							}
							ui.Text(locales.EffortProviderNote).Style(s.Padding(4, 0, 0, 0), s.FontSize(12), s.LineHeight(1.5), s.TextColor(inkFaintCol))
						})
					})
				})
			},
		})
	})
}

func (a *view) buildEffortDotSlider(
	ps *state.PaneScope,
	readMsgs func() locales.Messages,
	targetPane *state.ChatPane,
	curIdxMemo *ui.Memo[int],
	previewIdxSig *ui.Signal[int],
	maxIdx int,
	options []kit.ThinkingOption,
	readRed func() bool,
	pal ui.Reader[theme.Palette],
) {
	sliderSig := ui.NewSignal(float64(ui.Untrack(curIdxMemo.Get)))
	slider := ui.SliderBase(sliderSig, 0.0, float64(maxIdx), ui.SliderOptions{Step: 1}).Key("effort-slider").Style(
		s.Width(s.Fill), s.Height(24), s.Padding(0, 8), s.Cursor(theme.ControlCursor()),
	).Label(func() string { return readMsgs().EffortSliderLabel() })

	paneSessionID := func() string {
		if targetPane != nil {
			return targetPane.SessionID
		}
		if ap := a.app.ActivePane(); ap != nil {
			return ap.SessionID
		}
		return ""
	}
	startSessID := paneSessionID()

	ctrl := form.AttachSliderInteraction(slider, form.SliderInteractionConfig{
		Value:        sliderSig,
		Min:          0,
		Max:          float64(maxIdx),
		Step:         1,
		InsetLeft:    8,
		InsetRight:   8,
		CancelPolicy: form.SliderCancelRevert,
		OnDragState: func(dragging bool) {
			if dragging {
				startSessID = paneSessionID()
				return
			}
			previewIdxSig.Set(-1)
		},
		OnPreview: func(v float64) {
			nextIdx := min(max(0, int(math.Round(v))), maxIdx)
			ps.ThinkingSliderVal = float64(nextIdx)
			previewIdxSig.Set(nextIdx)
		},
		OnCommit: func(v float64) {
			previewIdxSig.Set(-1)
			nextIdx := min(max(0, int(math.Round(v))), maxIdx)
			ps.ThinkingSliderVal = float64(nextIdx)
			// 防止拖拽中途跨会话切换后把旧会话的思考档位写入新会话。
			if paneSessionID() != startSessID {
				return
			}
			nextEffort := options[nextIdx].Value
			if chatmodelmenu.ThinkingEffortForPane(a.app, a.host.ModelMenu, targetPane) != nextEffort {
				chatmodelmenu.ChooseThinkingEffortForPane(a.app, a.host.ModelMenu, targetPane, nextEffort)
			}
			a.app.Signals.Notify(kit.DomainOverlays, kit.DomainSettings, kit.DomainChat)
		},
	})

	ui.Watch(curIdxMemo.Get, func(idx, _ int) {
		if ctrl.Dragging() {
			return
		}
		if float64(idx) != sliderSig.Peek() {
			sliderSig.Set(float64(idx))
		}
	})

	animRatio := anim.AnimateToOrJump(func() float32 {
		if maxIdx <= 0 {
			return 0
		}
		return float32(curIdxMemo.Get()) / float32(maxIdx)
	}, ui.Animation{Duration: anim.PlumeDurationBase, Ease: anim.EasePlumeOut}, readRed)
	atMaxMemo := ui.NewMemo(func() bool { return len(options) > 1 && curIdxMemo.Get() == maxIdx })

	ui.Watch(animRatio.Get, func(_, _ float32) { slider.Repaint() })
	ui.Watch(atMaxMemo.Get, func(_, _ bool) { slider.Repaint() })
	theme.RepaintOn(slider, pal)

	slider.Draw(func(painter *ui.Painter, r ui.Rect) {
		cur := pal.Peek()
		ratio := animRatio.Peek()
		if ctrl.Dragging() {
			ratio = ctrl.VisualRatio()
		}
		atMax := atMaxMemo.Peek()
		litCols := int(math.Round(float64(ratio) * effortSliderCols))
		painter.Fill(r, cur.Card, cur.RSM)

		const (
			insetX  float32 = 6
			colGap  float32 = 1
			dotSize float32 = 3
			rowGap  float32 = 3
		)
		innerW := max(float32(1), r.W-insetX*2)
		colW := (innerW - float32(effortSliderCols-1)*colGap) / float32(effortSliderCols)
		gridH := float32(effortSliderRows)*dotSize + float32(effortSliderRows-1)*rowGap
		topY := r.Y + (r.H-gridH)/2

		litColor := cur.Accent
		if atMax {
			litColor = cur.Violet
		}
		dimColor := cur.InkFaint.Alpha(0.30)
		animateThrust := atMax && litCols > 0 && !ui.Untrack(readRed)
		var nowMs float64
		if animateThrust {
			painter.AnimationFrameRate(anim.DecorativeFrameRate)
			nowMs = float64(painter.Now().UnixMilli())
		}

		for col := range effortSliderCols {
			lit := col < litCols
			cx := r.X + insetX + float32(col)*(colW+colGap) + colW/2
			intensity := float32(0.32) + (float32(col)/float32(effortSliderCols-1))*0.68
			for row := range effortSliderRows {
				cy := topY + float32(row)*(dotSize+rowGap) + dotSize/2
				sz, colPaint := dotSize, dimColor
				if lit {
					alpha := intensity
					if animateThrust {
						var scale float32
						alpha, scale = effortThrustPulse(nowMs, col, row, intensity)
						sz = dotSize * scale
					}
					colPaint = litColor.Alpha(alpha)
				}
				painter.Fill(ui.Rect{X: cx - sz/2, Y: cy - sz/2, W: sz, H: sz}, colPaint, 0)
			}
		}

		knobCX, knobCY := r.X+8+ratio*max(float32(0), r.W-16), r.Y+r.H/2
		kit.DrawWhiteKnob(painter, ui.Rect{X: knobCX - 7.5, Y: knobCY - 7.5, W: 15, H: 15}, cur.RXS, cur.DarkMix)
	})
}
