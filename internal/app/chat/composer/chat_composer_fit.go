// chat_composer_fit.go 对齐旧 Plume composer/fit.ts，按卡片宽度与实测文案宽度计算底部工具栏分级退让并构建工具栏。
package composer

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/chat/modelmenu"
	chatrun "plume/internal/app/chat/running"
	chattools "plume/internal/app/chat/tools"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	// ComposerFitAll 全量显示工具栏全部控件。
	ComposerFitAll = 0
	// composerFitNoPermLabel 权限签收起文字与下拉箭头，仅保留图标与完整悬停提示。
	ComposerFitNoPermLabel = 1
	// composerFitNoMeter 在 Level 1 基础上进一步收起上下文圆环与外部插件按钮。
	ComposerFitNoMeter = 2
	// composerFitNoThinkLabel 在极窄三栏下收起推理强度文字，仅保留 28×28 大脑图标并收紧模型按钮内边距，确保发送按钮留在卡片内。
	ComposerFitNoThinkLabel = 3
	composerFitMax          = ComposerFitNoThinkLabel

	ComposerMinModelNameWidth       float32 = 88
	ComposerBarButtonSize           float32 = 28
	ComposerSendButtonSize          float32 = 28
	composerBarGap                  float32 = 4
	ComposerModelChromeWidth        float32 = 48
	ComposerModelCompactChromeWidth float32 = 40
)

type ComposerFitMetrics struct {
	InnerW, PermFullW, PermIconW, ExternalLeftW   float32
	HasMeter, HasModel                            bool
	ModelNameW, ModelChromeW, ModelCompactChromeW float32
	ThinkingW, ThinkingIconW, ConnectMagpieW      float32
}

// composerFitSettle 从全量展示开始逐级试探，停在第一个不再紧迫或不再溢出的级别（纯函数，对齐 fit.ts settle）。
func ComposerFitSettle(m ComposerFitMetrics) int {
	if m.InnerW <= 0 {
		return ComposerFitAll
	}
	for level := ComposerFitAll; level < composerFitMax; level++ {
		if !composerFitTightAt(m, level) {
			return level
		}
	}
	return composerFitMax
}

func composerFitTightAt(m ComposerFitMetrics, level int) bool {
	avail := m.InnerW - composerFitFixedWidthAt(m, level)
	if avail < 0 {
		return true
	}
	if !m.HasModel {
		return false
	}
	// 与 Electron fit.ts 一致：模型名既被截断（留 1px 小数余量防抖）又窄于 88px 时才触发下一级退让。
	truncated := m.ModelNameW > avail+1
	return truncated && avail < ComposerMinModelNameWidth
}

func composerFitFixedWidthAt(m ComposerFitMetrics, level int) float32 {
	leftW, rightW := ComposerBarButtonSize, float32(0)
	addLeft := func(w float32) {
		if w > 0 {
			leftW += composerBarGap + w
		}
	}
	addRight := func(w float32) {
		if w > 0 {
			if rightW > 0 {
				rightW += composerBarGap
			}
			rightW += w
		}
	}
	if level < ComposerFitNoMeter {
		addLeft(m.ExternalLeftW)
	}
	if m.HasModel {
		chromeW, thinkW := m.ModelChromeW, m.ThinkingW
		if level >= ComposerFitNoThinkLabel {
			if m.ModelCompactChromeW > 0 {
				chromeW = m.ModelCompactChromeW
			}
			thinkW = max(ComposerBarButtonSize, m.ThinkingIconW)
		}
		addLeft(chromeW)
		addLeft(thinkW)
	} else {
		addLeft(m.ConnectMagpieW)
	}
	permW := m.PermFullW
	if level >= ComposerFitNoPermLabel {
		permW = m.PermIconW
	}
	addRight(permW)
	if m.HasMeter && level < ComposerFitNoMeter {
		addRight(ComposerBarButtonSize)
	}
	addRight(ComposerSendButtonSize)
	return leftW + composerBarGap + rightW
}
func (a *view) measureComposerFitMetricsFor(c *ui.Context, m locales.Messages, pc paneComposer, hasCtx, hasModel bool, extLeftW float32) ComposerFitMetrics {
	if c == nil {
		return ComposerFitMetrics{}
	}
	measureW := func(str string) float32 { return c.ShapeText(str, s.FontSize(theme.FontControl), 0).Width }
	permLabel := chattools.PermissionModeLabelFor(m, a.app.Prefs.ResolvedPermissionMode())
	if a.host.EffectivePermissionLabelFor != nil {
		permLabel = a.host.EffectivePermissionLabelFor(m, pc.cwd())
	}
	metrics := ComposerFitMetrics{
		PermFullW:           48 + measureW(permLabel),
		PermIconW:           ComposerBarButtonSize,
		ExternalLeftW:       extLeftW,
		HasMeter:            hasCtx,
		HasModel:            hasModel,
		ModelChromeW:        ComposerModelChromeWidth,
		ModelCompactChromeW: ComposerModelCompactChromeWidth,
		ThinkingIconW:       ComposerBarButtonSize,
	}
	if hasModel {
		model, modelLabel := modelmenu.ComposerModelTriggerLabelFor(a.app, a.host.ModelMenu, pc.cp)
		metrics.ModelNameW = measureW(modelLabel)
		options := kit.ThinkingOptionsForModel(model.SupportsThinking, model.ThinkingOptions)
		metrics.ThinkingW = 44 + measureW(options[kit.ThinkingOptionIndex(modelmenu.ThinkingEffortForPane(a.app, a.host.ModelMenu, pc.cp), options)].Label(m))
	} else {
		metrics.ConnectMagpieW = 34 + measureW(m.ChatConnectMagpie())
	}
	return metrics
}
func bindPressState(el ui.Element, active func() bool, dst *ui.Signal[bool]) {
	el.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress && ev.Button == 0 && (active == nil || active()) {
			dst.Set(true)
		} else if ev.Kind == ui.PointerRelease || ev.Kind == ui.PointerCancel {
			dst.Set(false)
		}
	})
}
func centerScalePose(sc *ui.Animated) s.Attr {
	return ui.LivePose(func() s.Transform {
		if v := sc.Get(); v != 1 {
			return s.Transform{Scale: v, OriginX: s.Frac(0.5), OriginY: s.Frac(0.5)}
		}
		return s.Transform{}
	})
}

type composerBarCtx struct {
	pal         ui.Reader[theme.Palette]
	pc          paneComposer
	readMsgs    func() locales.Messages
	readRed     func() bool
	microSpring ui.Animation
	steer       bool
	disabled    bool
}

func (a *view) buildComposerAttachBtn(bc composerBarCtx) {
	pal, pc, readMsgs := bc.pal, bc.pc, bc.readMsgs
	attHovered, attPressed := ui.NewSignal(false), ui.NewSignal(false)
	var extra []s.Attr
	if bc.disabled {
		extra = append(extra, s.Opacity(0.45))
	} else {
		attScale := anim.AnimateToOrJump(func() float32 {
			if attPressed.Get() {
				return theme.PressScaleDown
			}
			if attHovered.Get() {
				return 1.04
			}
			return 1
		}, bc.microSpring, bc.readRed)
		extra = append(extra, centerScalePose(attScale), theme.HoverOf(pal), theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			if attPressed.Get() {
				return s.Background(cur.Elevated)
			}
			if attHovered.Get() {
				return s.Background(cur.CardHover)
			}
			return s.Background(s.Transparent)
		}))
	}
	spec := primitive.ClickableBoxSpec{
		Key:          pc.scoped("composer-attach"),
		Label:        func() string { return readMsgs().AppAttachDialogTitle() },
		Tooltip:      func() string { return readMsgs().ChatAttachTooltip() },
		Tone:         primitive.ToneBare,
		Width:        28,
		Height:       28,
		CustomRadius: 14,
		Justify:      s.Center,
		ShrinkZero:   true,
		Disabled:     func() bool { return bc.disabled },
		ExtraStyle:   extra,
		Children: func(_ primitive.InteractiveState) {
			ui.Box().Style(s.TextColor(palIcon(pal)), s.NoShrink(true)).Children(func() {
				kit.AnimatedIcon(
					pc.scoped("composer-attach-plus"), icons.Plus, 15, s.Color{},
					func() bool { return !bc.disabled && attHovered.Get() },
				)
			})
		},
	}
	if !bc.disabled {
		spec.OnHover = attHovered.Set
		spec.OnClick = func() { a.openAttachmentsDialogFor(pc) }
	}
	btn := primitive.ClickableBox(spec)
	if !bc.disabled {
		bindPressState(btn, nil, attPressed)
	}
}

// buildComposerToolbarFor 为目标 ChatPane 渲染 Retained 响应式底部工具栏（零输入框重建与失焦）。
func (a *view) buildComposerToolbarFor(pc paneComposer, cardW func() float32, hasModelFn, runningFn, canSendFn func() bool, submit func()) {
	c, pal := ui.Current(), theme.Reader()
	readRed, readMsgs := a.reducedReader(pal), func() locales.Messages { return locales.In(c.Locale()) }
	steer, disabled := pc.cp.Child.SteerMode, pc.cp.Child.ComposerDisabled
	barCtx := composerBarCtx{
		pal:         pal,
		pc:          pc,
		readMsgs:    readMsgs,
		readRed:     readRed,
		microSpring: ui.Animation{Spring: ui.SpringOptions{Duration: 170 * time.Millisecond, Bounce: 0.22}},
		steer:       steer,
		disabled:    disabled,
	}
	extItemsW := ui.NewSignal(float32(0))
	metricsMemo := ui.NewMemo(func() ComposerFitMetrics {
		a.watchDomains(kit.DomainComposer, kit.DomainChat, kit.DomainSettings, kit.DomainPlugins)
		_, hasCtx := a.contextUsageForPane(pc)
		return a.measureComposerFitMetricsFor(c, readMsgs(), pc, hasCtx, hasModelFn(), extItemsW.Get())
	})
	fitMemo := ui.NewMemo(func() int {
		a.watchDomains(kit.DomainLayout)
		mt := metricsMemo.Get()
		mt.InnerW = cardW() - 30 // 内卡片左右各 1px 边框 + 工具栏 Padding(2, 16, 10, 12) 左右共 28px。
		return ComposerFitSettle(mt)
	})
	ps := a.app.PaneScopeFor(pc.cp)
	ui.Watch(fitMemo.Get, func(level, _ int) {
		if level >= ComposerFitNoMeter && ps != nil && ps.ContextOpen {
			ps.ContextOpen = false
			ps.SyncContextPopoverSignals()
		}
	})
	ui.Row().Key(pc.scoped("composer-bar")).Style(s.Width(s.Fill), s.Padding(2, 16, 10, 12), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(composerBarGap)).Children(func() {
		ui.Row().Key(pc.scoped("composer-bar-left")).Style(s.Shrink(1), s.MinWidth(0), s.Overflow(s.Clip), s.Align(s.Center), s.Gap(composerBarGap)).Children(func() {
			a.buildComposerAttachBtn(barCtx)
			if !steer {
				ui.Show(func() bool { return fitMemo.Get() < ComposerFitNoMeter }, func() {
					a.buildExternalComposerItemsFor(pc, func(w float32) {
						if extItemsW.Peek() != w {
							extItemsW.Set(w)
						}
					})
				})
			}
			type modelSlotKey struct{ hasModel, thinkIconOnly bool }
			modelSlotMemo := ui.NewMemo(func() modelSlotKey { return modelSlotKey{hasModelFn(), fitMemo.Get() >= ComposerFitNoThinkLabel} })
			ui.DynamicOn(modelSlotMemo.Get, func(mk modelSlotKey) {
				if mk.hasModel && pc.cp.Child.ReadOnlyModelBadge {
					if pc.sid() != "" {
						modelmenu.BuildReadOnlyModelBadgeFor(a.app, a.host.ModelMenu, pc.cp, pc.cp.Child.ModelBadgeTip)
					}
				} else if mk.hasModel && !steer {
					modelmenu.BuildModelTriggerFor(a.app, a.host.ModelMenu, mk.thinkIconOnly, pc.cp)
					chatrun.BuildThinkingTriggerFor(a.app, a.host.Running, mk.thinkIconOnly, pc.cp)
				} else if !steer {
					a.buildConnectMagpieButtonFor(pc)
				}
			})
		})
		ui.Row().Key(pc.scoped("composer-bar-right")).Style(s.NoShrink(true), s.Align(s.Center), s.Gap(composerBarGap)).Children(func() {
			if !steer {
				permMemo := ui.NewMemo(func() bool { return fitMemo.Get() >= ComposerFitNoPermLabel })
				ui.DynamicOn(permMemo.Get, func(iconOnly bool) {
					chattools.BuildPermissionTriggerFor(a.app, a.host.Tools, iconOnly, pc.cp)
				})
			}
			ctxRingMemo := ui.NewMemo(func() ctxRingSnap {
				a.watchDomains(kit.DomainChat, kit.DomainComposer)
				info, hasCtx := a.contextUsageForPane(pc)
				if !hasCtx || disabled || !(fitMemo.Get() < ComposerFitNoMeter || (steer && pc.sid() != "")) {
					return ctxRingSnap{}
				}
				r := float32(min(max(info.Ratio, 0), 1))
				return ctxRingSnap{show: true, warn: info.Ratio >= 0.80, ratio: r, usedTok: info.UsedTokens, winTok: info.WindowTotal, pct: int(math.Round(float64(r) * 100))}
			})
			ui.Show(func() bool { return ctxRingMemo.Get().show }, func() { a.buildContextRingTriggerFor(pc, ctxRingMemo, pal, readMsgs) })
			a.buildComposerSendBtn(barCtx, runningFn, canSendFn, submit)
		})
	})
}

func (a *view) buildComposerSendBtn(bc composerBarCtx, runningFn, canSendFn func() bool, submit func()) {
	pal, pc, readMsgs := bc.pal, bc.pc, bc.readMsgs
	steer, disabled := bc.steer, bc.disabled
	readRed, microSpring := bc.readRed, bc.microSpring
	actHovered, actPressed := ui.NewSignal(false), ui.NewSignal(false)
	actMode := ui.NewMemo(func() uint8 {
		// 可发送优先：执行态下用户已输入文字、附件或引用时立即切回发送按钮（一键插话/追问），提交清空后自然回落到停止方块。
		if canSendFn() && !disabled {
			return 2
		}
		if runningFn() && !steer {
			return 1
		}
		return 0
	})
	sendScale := anim.AnimateToOrJump(func() float32 {
		switch {
		case actMode.Get() == 0:
			return 1
		case actPressed.Get():
			return 0.92
		case actHovered.Get():
			return 1.06
		default:
			return 1
		}
	}, microSpring, readRed)
	actLabel := func() string {
		if actMode.Get() == 1 {
			return readMsgs().CommonStop()
		}
		return readMsgs().CommonSend()
	}
	isStopMemo := ui.NewMemo(func() bool { return actMode.Get() == 1 })
	sendBtn := primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:          pc.scoped("send-stop"),
		Label:        actLabel,
		Tooltip:      actLabel,
		Tone:         primitive.ToneBare,
		Width:        ComposerSendButtonSize,
		Height:       ComposerSendButtonSize,
		CustomRadius: ComposerSendButtonSize / 2,
		Justify:      s.Center,
		ShrinkZero:   true,
		Disabled:     func() bool { return actMode.Get() == 0 },
		OnHover:      actHovered.Set,
		ExtraStyle: []s.Attr{
			theme.HoverOf(pal),
			centerScalePose(sendScale),
			theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
				if actMode.Get() == 0 {
					return s.Background(cur.Ink.Alpha(0.14))
				}
				// 深色模式下略微柔化主按钮白度，避免暗画布右下角出现刺眼亮白圆点。
				baseInk := cur.Ink.MixOklab(cur.Shell, 0.16*cur.DarkMix)
				bg := baseInk
				if actPressed.Get() {
					bg = baseInk.Alpha(0.76)
				} else if actHovered.Get() {
					bg = cur.Ink.Alpha(0.92)
				}
				return s.Background(bg)
			}),
		},
		OnClick: func() {
			if actMode.Peek() == 1 {
				if sid := pc.sid(); sid != "" && a.host.StopSession != nil {
					a.host.StopSession(sid)
				} else if a.host.StopCurrent != nil {
					a.host.StopCurrent()
				}
			} else if actMode.Peek() == 2 {
				submit()
			}
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Box().Style(s.TextColor(func() s.Color {
				cur := pal.Get()
				if actMode.Get() == 0 {
					return cur.Icon.Alpha(0.62)
				}
				return cur.Float
			}), s.NoShrink(true)).Children(func() {
				ui.DynamicOn(isStopMemo.Get, func(isStop bool) {
					icon, iconSize := icons.Send, float32(15)
					if isStop {
						icon, iconSize = icons.Stop, 15.5
					}
					kit.AnimatedIcon(pc.scoped("send-stop-ico"), icon, iconSize, s.Color{}, func() bool { return actMode.Get() != 0 && actHovered.Get() })
				})
			})
		},
	})
	// 因为空输入禁用态依赖 MyGo 原生禁用透明度降暗，所以此处恢复 DimDisabled(true) 以保持与既有视觉一致。
	sendBtn.DimDisabled(true)
	bindPressState(sendBtn, func() bool { return actMode.Peek() != 0 }, actPressed)
}

// applyComposerDockFlight 通过 FLIP 几何记录追踪欢迎页发送首条消息后的过渡，以 LivePose + OnFrame 飞落至底部停靠位。
func (a *view) applyComposerDockFlight(outer ui.Element, pc paneComposer, centered, skip bool) {
	if skip {
		pc.draft.ComposerFlightActive, pc.draft.ComposerFlightPending = false, false
		return
	}
	c, reduced := ui.Current(), a.app.ReduceMotion()
	if !pc.draft.ComposerFlightActive && pc.compEl != nil && pc.compEl.Valid() {
		if prev := pc.compEl.Bounds(); prev.H > 0 {
			pc.draft.ComposerLastCardY, pc.draft.ComposerLastCardH = prev.Y, prev.H
		}
	}
	if centered != pc.draft.ComposerLastCentered {
		prevY, pending := pc.draft.ComposerLastCardY, pc.draft.ComposerFlightPending
		pc.draft.ComposerLastCentered, pc.draft.ComposerFlightPending = centered, false
		if !centered && pending && !reduced && prevY > 0 {
			paneTop, paneH := kit.MainToolbarHeight, max(float32(200), c.Size().Peek().Height-kit.MainToolbarHeight-kit.CardInset-2)
			if pc.paneEl != nil && pc.paneEl.Valid() {
				if pr := pc.paneEl.Bounds(); pr.H > 0 {
					paneTop, paneH = pr.Y, pr.H
				}
			}
			estH := float32(86)
			if (len(pc.draft.Attachments) > 0 || len(pc.draft.Quotes) > 0) && pc.draft.ComposerLastCardH > estH {
				estH = min(pc.draft.ComposerLastCardH, 168)
			}
			pc.draft.ComposerFlightStart, pc.draft.ComposerFlightActive = c.Now(), true
			pc.draft.ComposerFlightDeltaY = min(max(prevY-(paneTop+paneH-19-estH), float32(-540)), float32(-44))
		} else {
			pc.draft.ComposerFlightActive = false
		}
	} else if !centered {
		pc.draft.ComposerFlightPending = false
	}
	if !pc.draft.ComposerFlightActive || reduced {
		pc.draft.ComposerFlightActive = false
		return
	}
	y0, _, _, done0 := anim.ComposerDockFlightTransform(c.Now().Sub(pc.draft.ComposerFlightStart), pc.draft.ComposerFlightDeltaY)
	if done0 {
		pc.draft.ComposerFlightActive = false
		return
	}
	// 仅施整数像素纯 Y 平移，避免 ScaleX/ScaleY 对含 editor.View 裁剪子树触发 c.moved=true 多核 CPU ClipMask。
	mkPose := func(y float32) s.Transform { return s.Transform{Y: float32(math.Round(float64(y)))} }
	poseSig := ui.NewSignal(mkPose(y0))
	outer.Style(ui.LivePose(poseSig))
	loop := ui.OnFrame(func(f ui.Frame) bool {
		y, _, _, done := anim.ComposerDockFlightTransform(f.Now.Sub(pc.draft.ComposerFlightStart), pc.draft.ComposerFlightDeltaY)
		if done {
			pc.draft.ComposerFlightActive = false
			poseSig.Set(s.Transform{})
			return false
		}
		poseSig.Set(mkPose(y))
		return true
	})
	ui.OnCleanup(func() {
		loop.Stop()
		pc.draft.ComposerFlightActive = false
	})
}
