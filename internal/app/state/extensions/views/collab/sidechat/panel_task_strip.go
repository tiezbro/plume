// panel_task_strip.go 实现侧边聊天面板的轻量化无边框任务条（TaskStrip）、
// 引用注入条、队列移交辅助与无 BuildChild 时的独立草稿/滚动回退窗格。
package sidechat

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// buildTaskStrip 渲染位于子会话内容下方的极简无边框任务回执行（对齐旧版 Electron TaskStrip）：
// 无卡片折叠头与外框线，按任务 ID 稳定复用行节点，悬停或键盘聚焦时显露排队/失败操作按钮。
func (c *panelController) buildTaskStrip() {
	bannerIDsMemo := ui.NewMemoFunc(func() []string {
		list := c.stateSig.Get().AboveComposerBanners
		if len(list) == 0 {
			return nil
		}
		ids := make([]string, len(list))
		for i, b := range list {
			ids[i] = firstNonEmpty(b.ID, b.Title)
		}
		return ids
	}, slices.Equal)

	ui.Show(func() bool { return len(bannerIDsMemo.Get()) > 0 }, func() {
		ui.Row().Key(c.viewKey+"-taskstrip-wrap").Style(
			s.Width(s.Fill), s.NoShrink(true), s.Justify(s.Center),
		).Children(func() {
			ui.Column().Key(c.viewKey+"-taskstrip").Style(
				s.Grow(1), s.MinWidth(0), s.MaxWidth(chatMaxWidth),
				s.Padding(0, theme.Space8, theme.Space4, theme.Space8), s.Gap(1),
			).Children(func() {
				ui.For(bannerIDsMemo, func(id string) string { return id }, func(bannerID string) {
					c.buildTaskStripRow(bannerID)
				})
			})
		})
	})
}

type taskBannerSnap struct {
	banner pluginapi.ChildSessionBanner
	status pluginapi.CollabTaskState
	found  bool
}

func (c *panelController) buildTaskStripRow(bannerID string) {
	rowKey := c.viewKey + "-task-" + sanitizeKey(bannerID)
	snapMemo := ui.NewMemoFunc(func() taskBannerSnap {
		for _, b := range c.stateSig.Get().AboveComposerBanners {
			if firstNonEmpty(b.ID, b.Title) == bannerID {
				return taskBannerSnap{
					banner: b,
					status: inferBannerTaskState(b),
					found:  true,
				}
			}
		}
		return taskBannerSnap{}
	}, func(a, b taskBannerSnap) bool {
		return reflect.DeepEqual(a, b)
	})

	titleFn := func() string {
		b := snapMemo.Get().banner
		return firstNonEmpty(b.Title, b.Text, b.ID)
	}
	tipFn := func() string {
		b := snapMemo.Get().banner
		t := firstNonEmpty(b.Title, b.ID)
		if txt := strings.TrimSpace(b.Text); txt != "" {
			return t + "\n\n" + txt
		}
		return t
	}

	row := ui.Row().Key(rowKey).Group().Style(
		s.Width(s.Fill), s.Align(s.Center),
		s.Padding(theme.Space4, theme.Space6), s.Gap(theme.Space6),
		s.Background(s.Transparent),
		theme.StyleOf(c.r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RSM), s.Hover(s.Background(cur.CardHover)))
		}),
		theme.HoverOf(c.r),
	).Tooltip(tipFn)

	row.Children(func() {
		ui.DynamicOn(func() pluginapi.CollabTaskState { return snapMemo.Get().status }, func(st pluginapi.CollabTaskState) {
			ui.Icon(taskStateIcon(st)).Style(
				s.Width(12), s.Height(12), s.NoShrink(true),
				s.TextColor(theme.ColorOf(c.r, func(cur theme.Palette) s.Color {
					return taskStateColor(cur, st)
				})),
			)
		})
		ui.Text(titleFn).Style(
			s.FontSize(theme.FontLabel), s.TextColor(theme.ColorOf(c.r, palMuted)),
			s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
		)

		actionsSigMemo := ui.NewMemo(func() string {
			b := snapMemo.Get().banner
			return string(marshalJSON(struct {
				Actions   []pluginapi.ChildSessionAction `json:"a"`
				DismissID string                         `json:"d"`
			}{Actions: b.Actions, DismissID: b.DismissID}))
		})
		ui.DynamicOn(actionsSigMemo.Get, func(_ string) {
			b := snapMemo.Peek().banner
			hasRemoveBtn := false
			for _, item := range b.Actions {
				act := item
				op := parseDispatchActionOp(act.ID)
				if op == "cancel" || op == "dismiss" {
					hasRemoveBtn = true
				}
				c.buildTaskHoverIconBtn(
					rowKey+"-"+sanitizeKey(act.ID),
					taskActionIcon(op, act.Icon),
					taskActionLabelFn(op, act.Label),
					func() { c.triggerTaskBannerAction(b, act.ID, op) },
				)
			}
			if disID := strings.TrimSpace(b.DismissID); disID != "" && !hasRemoveBtn {
				c.buildTaskHoverIconBtn(
					rowKey+"-dismiss",
					icons.Close,
					textRemoveTaskTip,
					func() { c.triggerTaskBannerAction(b, disID, "dismiss") },
				)
			}
		})
	})
}

func (c *panelController) buildTaskHoverIconBtn(key string, icon *ui.SVG, labelFn func() string, onClick func()) {
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        key,
		Label:      labelFn,
		Tooltip:    labelFn,
		Tone:       primitive.ToneBare,
		Radius:     primitive.RadiusXS,
		Width:      18,
		Height:     18,
		Justify:    s.Center,
		ShrinkZero: true,
		ExtraStyle: []s.Attr{
			s.Opacity(0),
			s.GroupHover(s.Opacity(1)),
			s.GroupFocusWithin(s.Opacity(1)),
			theme.StyleOf(c.r, func(cur theme.Palette) s.Attr {
				return s.Of(
					s.Hover(s.Background(cur.Elevated), s.Opacity(1)),
					s.Focused(s.Background(cur.Elevated), s.Opacity(1)),
				)
			}),
			theme.HoverOf(c.r),
		},
		OnClick: onClick,
		Children: func(_ primitive.InteractiveState) {
			ui.Icon(icon).Style(
				s.Width(11), s.Height(11),
				s.TextColor(theme.ColorOf(c.r, palMuted)),
			)
		},
	})
}

func (c *panelController) triggerTaskBannerAction(b pluginapi.ChildSessionBanner, actionID, op string) {
	taskID := strings.TrimPrefix(strings.TrimSpace(b.ID), dispatchBannerPrefix)
	childID := c.boundChildID()
	payload := map[string]any{
		"parentSessionId": c.resolveParentSessionID(),
		"sessionId":       childID,
		"taskId":          taskID,
		"bannerId":        b.ID,
	}
	c.invokePanelAction(actionID, payload, func(res panelActionResult) {
		if op == "withdraw" {
			refill := firstNonEmpty(res.Draft, b.Title)
			if refill != "" && childID != "" {
				if cs := c.childLocal(childID); cs != nil {
					cs.draft.Set(refill)
				}
			}
		}
		if op == "dismiss" || op == "cancel" || op == "withdraw" {
			c.removeTaskBannerLocal(b.ID)
		}
	})
}

func (c *panelController) removeTaskBannerLocal(bannerID string) {
	cur := c.stateSig.Peek()
	kept := make([]pluginapi.ChildSessionBanner, 0, len(cur.AboveComposerBanners))
	for _, b := range cur.AboveComposerBanners {
		if b.ID != bannerID {
			kept = append(kept, b)
		}
	}
	cur.AboveComposerBanners = kept
	c.stateSig.Set(cur)
}

func (c *panelController) buildLocalQuoteBar(childSessionID string, cs *childSessionLocal) {
	if cs == nil {
		return
	}
	ui.Show(func() bool { return len(cs.quotes.Get()) > 0 }, func() {
		quoteSig := ui.NewMemo(func() string {
			return string(marshalJSON(cs.quotes.Get()))
		})
		ui.DynamicOn(quoteSig.Get, func(_ string) {
			quotes := cs.quotes.Peek()
			if len(quotes) == 0 {
				return
			}
			ui.Column().Key(c.viewKey+"-quotes-"+sanitizeKey(childSessionID)).Style(
				s.Width(s.Fill), s.NoShrink(true),
				s.Padding(theme.Space4, theme.Space8), s.Gap(theme.Space4),
			).Children(func() {
				for idx, raw := range quotes {
					q := raw
					qIdx := idx
					qKey := fmt.Sprintf("%s-quote-%s-%d", c.viewKey, sanitizeKey(childSessionID), qIdx)
					ui.Row().Key(qKey).Style(
						s.Width(s.Fill), s.Align(s.Center), s.Padding(theme.Space4, theme.Space8), s.Gap(theme.Space6),
						s.BorderWidth(1),
						theme.StyleOf(c.r, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RSM), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
						}),
					).Children(func() {
						ui.Icon(icons.Quote).Style(s.Width(12), s.Height(12), s.TextColor(theme.ColorOf(c.r, palFaint)), s.NoShrink(true))
						ui.Text(q).Style(
							s.FontSize(theme.FontLabel), s.TextColor(theme.ColorOf(c.r, palMuted)),
							s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
						)
						action.IconButton(action.IconSpec{
							Key:        qKey + "-rm",
							Icon:       icons.Close,
							Label:      textRemoveTaskTip,
							Size:       18,
							IconSize:   10,
							ShrinkZero: true,
							OnClick: func() {
								cur := slices.Clone(cs.quotes.Peek())
								if qIdx >= 0 && qIdx < len(cur) {
									cur = append(cur[:qIdx], cur[qIdx+1:]...)
									cs.quotes.Set(cur)
								}
							},
						})
					})
				}
			})
		})
	})
}

// buildFallbackChildPane 在未注入 deps.BuildChild（如独立无头视图测试）时提供带独立滚动锚点与草稿输入框的回退子会话视图。
func (c *panelController) buildFallbackChildPane(childSessionID string, cs *childSessionLocal) {
	paneKey := c.viewKey + "-fallback-" + sanitizeKey(childSessionID)
	placeholderFn := func() string {
		if ph := strings.TrimSpace(c.stateSig.Get().Placeholder); ph != "" {
			return ph
		}
		return textComposerPlaceholder()
	}

	ui.Column().Key(paneKey).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip)).Children(func() {
		layout.NativeScroll(paneKey+"-scroll", cs.scroll, layout.NativeScrollOptions{}, func() {
			logSig := ui.NewMemo(func() string {
				return string(marshalJSON(c.stateSig.Get().ActivityLog))
			})
			ui.DynamicOn(logSig.Get, func(_ string) {
				lines := c.stateSig.Peek().ActivityLog
				if len(lines) == 0 {
					ui.Column().Key(paneKey+"-content").Style(
						s.Width(s.Fill), s.Grow(1), s.Padding(theme.Space12), s.Gap(theme.Space8),
					).Children(func() {
						feedback.EmptyState(feedback.EmptySpec{
							Key:       paneKey + "-empty",
							Icon:      icons.MessagesSquare,
							IconSize:  30,
							Title:     textPanelTitle,
							Subtitle:  textEmptySubtitle,
							SubSize:   theme.FontLabel,
							Gap:       theme.Space8,
							PadBottom: 24,
						})
					})
					return
				}
				ui.Column().Key(paneKey+"-lines").Style(
					s.Width(s.Fill), s.Padding(theme.Space12), s.Gap(theme.Space6),
				).Children(func() {
					for idx, line := range lines {
						txt := line
						ui.Text(txt).Key(fmt.Sprintf("%s-line-%d", paneKey, idx)).Style(
							s.FontSize(theme.FontSmall), s.LineHeight(1.5),
							s.TextColor(theme.ColorOf(c.r, palInk)),
						)
					}
				})
			})
		})

		c.buildLocalQuoteBar(childSessionID, cs)
		c.buildTaskStrip()

		ui.Row().Key(paneKey+"-composer").Style(
			s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center),
			s.Padding(theme.Space6, theme.Space8), s.Gap(theme.Space6),
			s.BorderWidth(1, 0, 0, 0), s.BorderColor(theme.ColorOf(c.r, palLineSoft)),
		).Children(func() {
			submitDraft := func() {
				text := strings.TrimSpace(cs.draft.Peek())
				if text == "" {
					return
				}
				quotes := cs.quotes.Peek()
				if len(quotes) > 0 {
					c.invokeSlotHandoff(quoteSlotID, string(pluginapi.UISlotQuoteAction), defaultActionQuote, map[string]any{
						"text":      strings.Join(quotes, "\n") + "\n\n" + text,
						"sessionId": childSessionID,
						"autoSend":  true,
					}, func() {
						cs.draft.Set("")
						cs.quotes.Set(nil)
					})
					return
				}
				c.invokeSlotHandoff(queueSlotID, string(pluginapi.UISlotQueueAction), defaultActionQueue, map[string]any{
					"text":      text,
					"sessionId": childSessionID,
				}, func() {
					cs.draft.Set("")
				})
			}
			ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
				form.TextField(form.TextFieldSpec{
					BoxKey:      paneKey + "-input-box",
					InputKey:    paneKey + "-input",
					Value:       cs.draft,
					Placeholder: placeholderFn,
					Height:      theme.HeightDefault,
					OnSubmit:    submitDraft,
				})
			})
			action.Button(action.ButtonSpec{
				Key:      paneKey + "-send",
				Icon:     icons.Send,
				Label:    textSendLabel,
				Tone:     action.TonePrimary,
				Size:     action.SizeMD,
				Disabled: func() bool { return strings.TrimSpace(cs.draft.Get()) == "" || c.busyActionSig.Get() != "" },
				OnClick:  submitDraft,
			})
		})
	})
}

func (c *panelController) invokeSlotHandoff(slotID, slotKind, actionID string, payload map[string]any, onOK func()) {
	if c.view.Call == nil {
		return
	}
	tok := ""
	if c.view.Gesture != nil {
		if issued, err := c.view.Gesture("openPanel", "side-chat"); err == nil {
			tok = issued
		}
	}
	args := marshalJSON(map[string]any{
		"slotId":       slotID,
		"slotKind":     slotKind,
		"actionId":     actionID,
		"sessionId":    c.resolveParentSessionID(),
		"gestureToken": tok,
		"payload":      payload,
	})
	c.busyActionSig.Set(actionID)
	c.view.Call(rpcSlotInvoke, args, func(_ json.RawMessage, err error) {
		if !c.mounted {
			return
		}
		if c.busyActionSig.Peek() == actionID {
			c.busyActionSig.Set("")
		}
		if err != nil {
			c.errTextSig.Set(err.Error())
			return
		}
		c.errTextSig.Set("")
		if onOK != nil {
			onOK()
		}
	})
}

func inferBannerTaskState(b pluginapi.ChildSessionBanner) pluginapi.CollabTaskState {
	for _, act := range b.Actions {
		op := parseDispatchActionOp(act.ID)
		if op == "run_now" || op == "withdraw" {
			return pluginapi.CollabTaskStateQueued
		}
	}
	switch parseBadgeTone(b.Tone) {
	case display.BadgeSuccess:
		return pluginapi.CollabTaskStateDone
	case display.BadgeDanger:
		return pluginapi.CollabTaskStateFailed
	case display.BadgeWarning:
		return pluginapi.CollabTaskStateStopped
	case display.BadgeInfo:
		return pluginapi.CollabTaskStateRunning
	default:
		return pluginapi.CollabTaskStateQueued
	}
}

func parseDispatchActionOp(actionID string) string {
	trimmed := strings.TrimSpace(actionID)
	if strings.HasPrefix(trimmed, defaultActionDispatchPrefix) {
		rest := strings.TrimPrefix(trimmed, defaultActionDispatchPrefix)
		if op, _, ok := strings.Cut(rest, ":"); ok {
			return strings.ToLower(strings.TrimSpace(op))
		}
		return strings.ToLower(strings.TrimSpace(rest))
	}
	return strings.ToLower(trimmed)
}

func taskActionIcon(op, iconName string) *ui.SVG {
	switch op {
	case "run_now", "send", "immediate":
		return icons.Play
	case "withdraw":
		return icons.Undo
	case "retry":
		return icons.RotateCcw
	case "cancel", "dismiss":
		return icons.Close
	default:
		if strings.TrimSpace(iconName) != "" {
			return resolveIcon(iconName)
		}
		return icons.Play
	}
}

func taskActionLabelFn(op, fallback string) func() string {
	switch op {
	case "run_now", "send", "immediate":
		return textRunNowTip
	case "withdraw":
		return textWithdrawTip
	case "retry":
		return textRetryTaskTip
	case "cancel", "dismiss":
		return textRemoveTaskTip
	default:
		lbl := strings.TrimSpace(fallback)
		if lbl != "" {
			return func() string { return lbl }
		}
		return textRunNowTip
	}
}
