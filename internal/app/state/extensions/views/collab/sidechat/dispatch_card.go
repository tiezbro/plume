// dispatch_card.go 实现侧边聊天任务交办确认卡原生视图 V10（BuildDispatch）入口与核心状态机：
// 直接消费 DispatchCardDetails 与按 TaskID 精确过滤的 card.updated 事件（零 SummaryCard 依赖），
// 渲染流式准备态、待确认交办卡与落定单行流（含运行扫光、失败恢复与目标会话跳转）。
package sidechat

import (
	"encoding/json"
	"reflect"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type dispatchAttempt struct {
	destKey     string
	action      string
	target      string
	targetTitle string
	model       string
	effort      string
	reportBack  bool
}

type dispatchController struct {
	view          pluginsurface.View
	deps          Deps
	cardKey       string
	r             ui.Reader[theme.Palette]
	mounted       bool
	pendingStream bool
	toolIsError   bool
	toolResult    string

	detailsSig      *ui.Signal[dispatchDetails]
	busyDestSig     *ui.Signal[string]
	reportBackSig   *ui.Signal[bool]
	modelIDSig      *ui.Signal[string]
	effortSig       *ui.Signal[string]
	effortOpenSig   *ui.Signal[bool]
	effortAnchor    ui.Element
	errTextSig      *ui.Signal[string]
	lastAttempt     *dispatchAttempt
	lastOverlayOpen bool
}

// BuildDispatch 渲染侧边聊天 dispatch_task 工具调用卡片的原生视图（V10）。
// 直接消费 DispatchCardDetails 与 card.updated（按 TaskID 精确过滤），零 SummaryCard 依赖。
func BuildDispatch(v pluginsurface.View, deps Deps) {
	det, toolCtx := decodeInitialDispatch(v)
	cardKey := scopedViewKey("sidechat-dispatch", v)
	if suffix := firstNonEmpty(det.CallID, det.TaskID); suffix != "" {
		cardKey = cardKey + "-" + sanitizeKey(suffix)
	}

	ctrl := &dispatchController{
		view:          v,
		deps:          deps,
		cardKey:       cardKey,
		r:             theme.Reader(),
		mounted:       true,
		pendingStream: toolCtx.Pending && !toolCtx.Done && det.Title == "" && det.Instruction == "",
		toolIsError:   toolCtx.IsError,
		toolResult:    strings.TrimSpace(toolCtx.Result),
		detailsSig: ui.NewSignalFunc(det, func(a, b dispatchDetails) bool {
			return reflect.DeepEqual(a, b)
		}),
		busyDestSig:   ui.NewSignal(""),
		reportBackSig: ui.NewSignal(true),
		modelIDSig:    ui.NewSignal(""),
		effortSig:     ui.NewSignal(""),
		effortOpenSig: ui.NewSignal(false),
		errTextSig:    ui.NewSignal(""),
	}

	unsub := func() {}
	if v.Subscribe != nil {
		unsub = v.Subscribe(ctrl.handleEvent)
	}
	ui.OnCleanup(func() {
		ctrl.mounted = false
		ctrl.syncOverlayState(false)
		unsub()
	})

	ctrl.buildRoot()
}

func (c *dispatchController) setEffortOpen(open bool) {
	c.effortOpenSig.Set(open)
	c.syncOverlayState(open)
}

func (c *dispatchController) syncOverlayState(open bool) {
	if open == c.lastOverlayOpen {
		return
	}
	c.lastOverlayOpen = open
	notifyHostOverlayState(c.view, open)
}

func (c *dispatchController) handleEvent(topic string, payload json.RawMessage) {
	if !c.mounted || strings.TrimSpace(topic) != topicCardUpdated {
		return
	}
	var incoming dispatchDetails
	if !decodeJSON(payload, &incoming) {
		return
	}
	incoming.normalize()
	if incoming.TaskID == "" {
		return
	}

	cur := c.detailsSig.Peek()
	// 严格按 TaskID（首次缺失时按 CallID）精确过滤事件，防止其他交办卡片推送串改本卡状态。
	if cur.TaskID != "" && incoming.TaskID != cur.TaskID {
		return
	}
	if cur.TaskID == "" && cur.CallID != "" && incoming.CallID != "" && incoming.CallID != cur.CallID {
		return
	}
	if cur.TaskID == "" && cur.CallID != "" && incoming.CallID == "" {
		return
	}
	if cur.CallID != "" && incoming.CallID != "" && incoming.CallID != cur.CallID {
		return
	}

	merged := mergeDispatchDetails(cur, incoming)
	c.detailsSig.Set(merged)
	if merged.ErrorText == "" {
		c.errTextSig.Set("")
	}
}

type dispatchRenderMode struct {
	mode     uint8 // 0=streaming, 1=tool-error, 2=pending, 3=resolved-jump, 4=resolved-static
	targetID string
	dest     string
}

func (c *dispatchController) buildRoot() {
	modeMemo := ui.NewMemo(func() dispatchRenderMode {
		det := c.detailsSig.Get()
		if c.toolIsError && det.Destination == "" && det.Status == "" {
			return dispatchRenderMode{mode: 1}
		}
		if c.pendingStream && det.Title == "" && det.Instruction == "" && det.Destination == "" {
			return dispatchRenderMode{mode: 0}
		}
		if det.Destination == "" && det.Status != "dismissed" && det.Status != "stopped" && det.Status != "cancelled" {
			return dispatchRenderMode{mode: 2}
		}
		if det.TargetSessionID != "" && (det.Destination == "new" || det.Destination == "existing") {
			return dispatchRenderMode{mode: 3, targetID: det.TargetSessionID, dest: det.Destination}
		}
		return dispatchRenderMode{mode: 4, dest: det.Destination}
	})

	ui.Column().Key(c.cardKey+"-root").Style(s.Width(s.Fill), s.Gap(theme.Space4)).Children(func() {
		ui.DynamicOn(modeMemo.Get, func(rm dispatchRenderMode) {
			switch rm.mode {
			case 0:
				c.buildStreamingRow()
			case 1:
				c.buildToolErrorCard()
			case 2:
				c.buildPendingCard()
			case 3:
				c.buildResolvedRow(rm.targetID, rm.dest, true)
			case 4:
				c.buildResolvedRow("", rm.dest, false)
			}
		})
	})
}

func (c *dispatchController) buildStreamingRow() {
	reducedFn := theme.ReducedOf(c.r)
	ui.Row().Key(c.cardKey+"-streaming").Style(s.Align(s.Center), s.Gap(theme.Space6), s.Height(24)).Children(func() {
		ui.Icon(icons.Forward).Style(
			s.Width(13), s.Height(13), s.TextColor(theme.ColorOf(c.r, palFaint)), s.NoShrink(true),
		)
		primitive.Text(primitive.TextSpec{
			Value:         textDispatchPreparing,
			FontSize:      13,
			Color:         theme.ColorOf(c.r, palFaint),
			GlideLitColor: theme.ColorOf(c.r, palInk),
			SingleLine:    true,
			Glide:         func() bool { return !reducedFn() },
		})
	})
}

func (c *dispatchController) buildToolErrorCard() {
	feedback.Banner(feedback.BannerSpec{
		Key:    c.cardKey + "-tool-error",
		Tone:   feedback.BannerDanger,
		Icon:   icons.TriangleAlert,
		Title:  textDispatchBadge,
		Detail: func() string { return firstNonEmpty(c.detailsSig.Get().ErrorText, c.toolResult) },
	})
}

func (c *dispatchController) buildPendingCard() {
	titleFn := func() string {
		if t := c.detailsSig.Get().Title; t != "" {
			return t
		}
		return textDispatchBadge()
	}
	instFn := func() string {
		return c.detailsSig.Get().Instruction
	}

	ui.Column().Key(c.cardKey).Style(
		s.Width(s.Fill), s.MaxWidth(420), s.BorderWidth(1), s.Padding(10, 12),
		theme.StyleOf(c.r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card.Alpha(0.30)), s.BorderColor(cur.Line))
		}),
	).Children(func() {
		ui.Row().Key(c.cardKey+"-hdr").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
			ui.Icon(icons.Forward).Style(
				s.Width(14), s.Height(14), s.TextColor(theme.ColorOf(c.r, palMuted)), s.NoShrink(true),
			)
			ui.Text(titleFn).Style(
				s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium),
				s.TextColor(theme.ColorOf(c.r, palInk)), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
			)
		})

		ui.Show(func() bool { return instFn() != "" }, func() {
			ui.Text(instFn).Style(
				s.Margin(2, 0, 0, 0), s.FontSize(theme.FontCaption),
				s.LineHeight(1.45), s.TextColor(theme.ColorOf(c.r, palMuted)), s.MaxLines(3),
			).Tooltip(instFn)
		})

		c.buildDestinationRows()
		c.buildPendingErrorNotice()
	})

	c.buildEffortPopover()
}

func (c *dispatchController) buildResolvedRow(targetID, dest string, canJump bool) {
	reducedFn := theme.ReducedOf(c.r)
	ic := resolveDestIcon(dest, c.detailsSig.Peek().Status)
	chosenLabelFn := func() string {
		det := c.detailsSig.Get()
		switch det.Destination {
		case "existing":
			return textDispatchDoneExisting(firstNonEmpty(det.TargetTitle, det.TargetSessionID))
		case "new":
			return textDispatchDoneNew()
		case "here":
			return textDispatchDoneHere()
		case "main":
			return textDispatchDoneMain()
		default:
			if det.Status == "dismissed" {
				return textDispatchDoneDismissed()
			}
			if det.Status == "stopped" || det.Status == "cancelled" {
				return textDispatchDoneStopped()
			}
			return textDispatchDoneMain()
		}
	}
	titleFn := func() string {
		if t := c.detailsSig.Get().Title; t != "" {
			return t
		}
		return textDispatchBadge()
	}
	isRunning := func() bool { return c.detailsSig.Get().Status == "running" }
	isFailed := func() bool {
		det := c.detailsSig.Get()
		return det.Status == "failed" || strings.TrimSpace(det.ErrorText) != ""
	}
	tipFn := func() string {
		return firstNonEmpty(c.detailsSig.Get().ErrorText, c.errTextSig.Get())
	}

	renderInner := func(interactive bool) {
		fgAttr := func(base, hover func(theme.Palette) s.Color) s.Attr {
			if !interactive {
				return s.TextColor(theme.ColorOf(c.r, base))
			}
			return s.Of(
				theme.StyleOf(c.r, func(cur theme.Palette) s.Attr {
					hc := hover(cur)
					return s.Of(s.TextColor(base(cur)), s.GroupHover(s.TextColor(hc)), s.GroupFocusWithin(s.TextColor(hc)))
				}),
				theme.HoverOf(c.r),
			)
		}
		ui.Row().Style(s.Align(s.Center), s.Gap(6), s.MaxWidth(s.Percent(100))).Children(func() {
			ui.Icon(ic).Style(s.Width(13), s.Height(13), fgAttr(palFaint, palMuted), s.NoShrink(true))
			ui.Text(chosenLabelFn).Style(
				s.FontSize(13), fgAttr(palFaint, palMuted), s.SingleLine(true), s.NoShrink(true),
			)
			ui.Box().Style(
				s.Width(2), s.Height(2), s.Radius(1), s.NoShrink(true),
				theme.StyleOf(c.r, func(cur theme.Palette) s.Attr {
					if interactive {
						return s.Of(
							s.Background(cur.InkFaint.Alpha(0.45)),
							s.GroupHover(s.Background(cur.InkMuted.Alpha(0.45))),
						)
					}
					return s.Background(cur.InkFaint.Alpha(0.45))
				}),
			)
			ui.Show(isRunning, func() {
				ui.Box().Style(s.Shrink(1), s.MinWidth(0), s.Overflow(s.Clip)).Children(func() {
					primitive.Text(primitive.TextSpec{
						Value:         titleFn,
						FontSize:      13,
						Color:         theme.ColorOf(c.r, palFaint),
						GlideLitColor: theme.ColorOf(c.r, palInk),
						TabularNums:   true,
						SingleLine:    true,
						Glide:         func() bool { return !reducedFn() },
					})
				})
			}, func() {
				ui.Text(titleFn).Style(
					s.FontSize(13), fgAttr(palFaint, palMuted),
					s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
				)
			})
			ui.Show(isFailed, func() {
				ui.Text(textDispatchStatusFailed).Style(
					s.FontSize(13), s.TextColor(theme.ColorOf(c.r, palDanger)),
					s.Margin(0, 0, 0, 2), s.SingleLine(true), s.NoShrink(true),
				)
			})
			if canJump {
				ui.Icon(icons.Chevron).Style(
					s.Width(12), s.Height(12),
					fgAttr(
						func(cur theme.Palette) s.Color { return cur.InkFaint.Alpha(0.80) },
						func(cur theme.Palette) s.Color { return cur.InkMuted.Alpha(0.80) },
					),
					s.NoShrink(true),
				)
			}
		})
	}

	if canJump {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key: c.cardKey + "-jump-" + sanitizeKey(targetID),
			Label: func() string {
				det := c.detailsSig.Get()
				lbl := firstNonEmpty(det.TargetTitle, det.Title, textDispatchBadge())
				return textDispatchOpenSession() + ": " + lbl
			},
			Tooltip: tipFn,
			Tone:    primitive.ToneBare,
			Radius:  primitive.RadiusSM,
			Height:  24,
			Align:   s.Center,
			ExtraStyle: []s.Attr{
				s.AlignSelf(s.Start),
				s.MaxWidth(s.Percent(100)),
				theme.HoverOf(c.r),
			},
			OnClick: func() { c.openTargetSession(targetID) },
			Children: func(_ primitive.InteractiveState) {
				renderInner(true)
			},
		})
		c.buildResolvedErrorNotice()
		return
	}

	ui.Row().Key(c.cardKey+"-done").Style(
		s.AlignSelf(s.Start), s.MaxWidth(s.Percent(100)), s.Height(24), s.Align(s.Center), s.Gap(theme.Space4),
	).Tooltip(tipFn).Children(func() {
		renderInner(false)
		ui.Show(isFailed, func() {
			action.IconButton(action.IconSpec{
				Key:        c.cardKey + "-done-retry",
				Icon:       icons.RotateCcw,
				Label:      locales.CommonRetry,
				Tooltip:    locales.CommonRetry,
				Size:       20,
				IconSize:   11,
				ShrinkZero: true,
				OnClick:    c.recoverFailedDispatch,
			})
		})
	})
	c.buildResolvedErrorNotice()
}

func (c *dispatchController) recoverFailedDispatch() {
	if c.lastAttempt != nil {
		c.submitDispatch(*c.lastAttempt)
		return
	}
	cur := c.detailsSig.Peek()
	cur.Destination = ""
	cur.Status = "pending"
	cur.ErrorText = ""
	c.detailsSig.Set(cur)
}

func (c *dispatchController) buildResolvedErrorNotice() {
	ui.Show(func() bool { return strings.TrimSpace(c.errTextSig.Get()) != "" }, func() {
		ui.Text(c.errTextSig.Get).Key(c.cardKey+"-jump-err").Style(
			s.FontSize(theme.FontLabel), s.TextColor(theme.ColorOf(c.r, palDanger)),
		)
	})
}
