// cards.go 实现 plume.sessions 的 ChatCardContributor，渲染发信回执状态行 SentRow（五态实时追踪 + ArrowUpRight 跳转目标会话）。
package sessions

import (
	"encoding/json"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/agent/delivery"
	"plume/internal/infra/locales"
	sessionsdomain "plume/internal/plugin/builtin/collab/sessions"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const sentRowChevronAnimDur = 150 * time.Millisecond

// SentStatus 表示 SentRow 发信回执状态行面向用户的五档实时状态。
type SentStatus string

const (
	SentQueued      SentStatus = "queued"
	SentHeld        SentStatus = "held"
	SentDelivered   SentStatus = "delivered"
	SentReplied     SentStatus = "replied"
	SentUndelivered SentStatus = "undelivered"
)

// MatchToolCard 声明在插件启用时接管 send_message 工具调用卡片的原生 SentRow 渲染。
func (p *Plugin) MatchToolCard(req stateplugins.ToolCardReq) bool {
	return p.enabled.Load() && req.ToolName == sessionsdomain.ToolSendMessage
}

// MatchDeliveryRow 保持收件方来信行交由宿主通用 PeerLetterRow 渲染，不接管投递行。
func (p *Plugin) MatchDeliveryRow(_ stateplugins.DeliveryRowReq) bool {
	return false
}

// BuildDeliveryRow 是未匹配投递行时的空实现。
func (p *Plugin) BuildDeliveryRow(_ locales.Messages, _ stateplugins.DeliveryRowReq) {
}

// ResolveSentStatus 结合实时 LetterLedger 回执与工具调用状态解析 SentRow 的五态与附加原因。
func ResolveSentStatus(req stateplugins.ToolCardReq, receipt *delivery.LetterReceipt, det sessionsdomain.SendMessageDetails) (SentStatus, string) {
	if receipt != nil {
		return mapFateToSentStatus(receipt.Fate), strings.TrimSpace(receipt.Reason)
	}
	if req.IsError {
		reason := strings.TrimSpace(req.Result)
		if reason == "" {
			reason = strings.TrimSpace(req.Summary)
		}
		return SentUndelivered, reason
	}
	if det.Fate != "" {
		return mapFateToSentStatus(det.Fate), strings.TrimSpace(det.Reason)
	}
	if req.Pending || !req.Done {
		return SentQueued, ""
	}
	return SentQueued, ""
}

func mapFateToSentStatus(fate delivery.LetterFate) SentStatus {
	switch fate {
	case delivery.LetterReplied:
		return SentReplied
	case delivery.LetterRead:
		return SentDelivered
	case delivery.LetterHeld:
		return SentHeld
	case delivery.LetterDropped, delivery.LetterClosed:
		return SentUndelivered
	default:
		return SentQueued
	}
}

type sentRowSnapshot struct {
	enabled       bool
	status        SentStatus
	statusText    string
	statusTone    display.BadgeTone
	targetID      string
	headline      string
	bodyText      string
	preview       string
	reasonDisplay string
	hasExpandable bool
}

func (p *Plugin) sampleSentRow(msg uiMessages, req stateplugins.ToolCardReq, det sessionsdomain.SendMessageDetails, inputTo, inputBody string) sentRowSnapshot {
	if !p.enabled.Load() {
		return sentRowSnapshot{}
	}
	var receipt *delivery.LetterReceipt
	if ledger := p.ledger(); ledger != nil && det.LetterID != "" {
		if r, ok := ledger.Get(det.LetterID); ok {
			receipt = &r
		}
	}

	status, reason := ResolveSentStatus(req, receipt, det)
	statusText, statusTone := sentStatusAppearance(status, msg)

	targetID := strings.TrimSpace(det.ToSession)
	if targetID == "" && receipt != nil {
		targetID = strings.TrimSpace(receipt.Letter.ToSessionID)
	}
	targetLabel := p.resolveTargetLabel(targetID, det.ToLabel, inputTo, msg.TargetFallback)

	bodyText := strings.TrimSpace(inputBody)
	if bodyText == "" && receipt != nil {
		bodyText = strings.TrimSpace(receipt.Letter.Text)
	}
	if bodyText == "" {
		bodyText = strings.TrimSpace(det.Preview)
	}
	preview := strings.TrimSpace(det.Preview)
	if preview == "" {
		preview = firstNonEmptyLine(bodyText)
	}
	reasonDisplay := msg.reasonLabel(reason)
	return sentRowSnapshot{
		enabled:       true,
		status:        status,
		statusText:    statusText,
		statusTone:    statusTone,
		targetID:      targetID,
		headline:      msg.SentToPrefix + targetLabel,
		bodyText:      bodyText,
		preview:       preview,
		reasonDisplay: reasonDisplay,
		hasExpandable: bodyText != "" || reasonDisplay != "",
	}
}

// BuildToolCard 渲染发信回执状态行 SentRow：
// 实时读取 LetterLedger 显示「排队中 / 等对方开口 / 已送达 / 已回复 / 未送达」，行尾提供 ArrowUpRight 跳转目标会话。
func (p *Plugin) BuildToolCard(m locales.Messages, req stateplugins.ToolCardReq) {
	controlCursor := theme.ControlCursor()

	if !p.enabled.Load() {
		return
	}
	r := theme.Reader()
	readMsg := readMessagesForUI(currentUIContext(), m)
	palRed := theme.ReducedOf(r)
	readReduced := func() bool {
		if theme.IsBound() {
			return palRed()
		}
		return palRed() || (p.app != nil && p.app.ReduceMotion())
	}
	det, inputTo, inputBody := parseSendMessageCardData(req)
	revSig := p.mountUISignal()
	openSig := ui.NewSignal(false)

	snapMemo := ui.NewMemo(func() sentRowSnapshot {
		_ = revSig.Get()
		return p.sampleSentRow(readMsg(), req, det, inputTo, inputBody)
	})

	rowKey := "sent-row-" + req.CallID
	if strings.TrimSpace(req.CallID) == "" {
		rowKey = "sent-row-" + det.LetterID + "-" + strings.TrimSpace(det.ToSession)
	}
	if req.PaneID != "" {
		rowKey = req.PaneID + ":" + rowKey
	}

	ui.Show(func() bool { return snapMemo.Get().enabled }, func() {
		card := ui.Column().Key(rowKey).Style(
			s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
			}),
		)
		card.Children(func() {
			ui.Row().Key(rowKey+"-hdr").Style(
				s.Width(s.Fill), s.MinHeight(32), s.Padding(0, theme.Space6, 0, theme.Space4),
				s.Align(s.Center), s.Gap(theme.Space4),
			).Children(func() {
				canExpand := func() bool { return snapMemo.Get().hasExpandable }
				toggle := ui.ButtonBase().Key(rowKey+"-toggle").Group().Style(
					s.Grow(1), s.MinWidth(0), s.MinHeight(theme.HeightDefault),
					s.Padding(theme.Space4, theme.Space6), s.Align(s.Center),
					s.Background(s.Transparent),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(
							s.Radius(cur.RSM),
							s.When(canExpand,
								s.Cursor(controlCursor()),
								s.Hover(s.Background(cur.CardHover)),
								s.Focused(s.Background(cur.CardHover)),
								s.Pressed(s.Background(cur.Elevated)),
							),
						)
					}),
					theme.HoverOf(r),
				).Label(func() string { return snapMemo.Get().headline }).
					Expanded(openSig.Get).
					Disabled(func() bool { return !snapMemo.Get().hasExpandable }).
					DimDisabled(false)

				toggle.Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
						ui.Show(canExpand, func() {
							rot := theme.AnimateToOrJump(func() float32 {
								if openSig.Get() {
									return 90
								}
								return 0
							}, ui.Animation{
								Duration: sentRowChevronAnimDur,
								Ease:     theme.EasePlumeOut,
							}, readReduced)
							ui.Icon(icons.Chevron).Key(rowKey+"-chev").Style(
								s.Width(12), s.Height(12), s.NoShrink(true),
								theme.StyleOf(r, func(cur theme.Palette) s.Attr {
									return s.Of(
										s.TextColor(cur.InkFaint),
										s.GroupHover(s.TextColor(cur.InkMuted)),
										s.GroupFocusWithin(s.TextColor(cur.InkMuted)),
										s.When(openSig.Get, s.TextColor(cur.InkMuted)),
									)
								}),
								theme.HoverOf(r),
								ui.LivePose(ui.AnimatedPose{Rotate: rot}),
							)
						})
						ui.Icon(icons.Send).Style(s.Width(12.5), s.Height(12.5), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })), s.NoShrink(true))
						ui.Text(func() string { return snapMemo.Get().headline }).Style(
							s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium),
							s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })), s.SingleLine(true), s.NoShrink(true),
						)
						ui.Show(func() bool {
							return !openSig.Get() && snapMemo.Get().preview != ""
						}, func() {
							ui.Text(func() string { return snapMemo.Get().preview }).Style(
								s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
								s.SingleLine(true), s.Grow(1), s.MinWidth(0),
							)
						}, func() {
							ui.Spacer().Style(s.MinWidth(theme.Space4))
						})
						buildReactiveBadge(
							r,
							rowKey+"-status",
							func() string { return snapMemo.Get().statusText },
							func() display.BadgeTone { return snapMemo.Get().statusTone },
							true,
							false,
							theme.FontMicro,
						)
					})
				})
				toggle.OnClick(func() {
					if snapMemo.Peek().hasExpandable {
						openSig.Update(func(v bool) bool { return !v })
					}
				})

				ui.Show(func() bool { return snapMemo.Get().targetID != "" }, func() {
					action.IconButton(action.IconSpec{
						Key:        rowKey + "-jump",
						Icon:       icons.ArrowUpRight,
						Label:      func() string { return readMsg().OpenTargetSession },
						Tooltip:    func() string { return readMsg().OpenTargetSession },
						Size:       theme.HeightXS,
						IconSize:   12.5,
						ShrinkZero: true,
						OnClick: func() {
							if tid := snapMemo.Peek().targetID; tid != "" {
								p.openTargetSession(tid)
							}
						},
					})
				})
			})

			ui.Show(func() bool { return snapMemo.Get().hasExpandable }, func() {
				display.CollapseDynamic(rowKey+"-body", openSig, readReduced, func() {
					ui.Column().Key(rowKey+"-body-inner").Style(
						s.Width(s.Fill), s.Gap(theme.Space6),
						s.Padding(theme.Space8, theme.Space12, theme.Space10, theme.Space24),
						s.BorderWidth(1, 0, 0, 0), s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
					).Children(func() {
						ui.Show(func() bool { return snapMemo.Get().bodyText != "" }, func() {
							ui.Text(func() string { return snapMemo.Get().bodyText }).Style(
								s.FontSize(theme.FontSmall), s.LineHeight(1.5),
								s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
							).Selectable()
						})
						ui.Show(func() bool { return snapMemo.Get().reasonDisplay != "" }, func() {
							ui.Text(func() string { return snapMemo.Get().reasonDisplay }).Style(
								s.FontSize(theme.FontCaption), s.LineHeight(1.4),
								s.TextColor(func() s.Color {
									cur := r.Get()
									switch snapMemo.Get().status {
									case SentHeld:
										return cur.Warning
									case SentUndelivered:
										return cur.Danger
									default:
										return cur.InkMuted
									}
								}),
							)
						})
					})
				})
			})
		})
	})
}

func (p *Plugin) resolveTargetLabel(targetID, detLabel, inputTo, fallback string) string {
	if targetID != "" && p.app != nil {
		if sum, ok := p.app.FindSession(targetID); ok {
			if label := sessionsdomain.SessionLabel(sum); label != "" {
				return label
			}
		}
	}
	if s := strings.TrimSpace(detLabel); s != "" {
		return s
	}
	if s := strings.TrimSpace(inputTo); s != "" {
		return s
	}
	if targetID != "" {
		return targetID
	}
	return fallback
}

func parseSendMessageCardData(req stateplugins.ToolCardReq) (det sessionsdomain.SendMessageDetails, inputTo, inputBody string) {
	if len(req.Details) > 0 {
		_ = json.Unmarshal(req.Details, &det)
	}
	if len(req.Input) > 0 {
		var in struct {
			To      string `json:"to"`
			Message string `json:"message"`
		}
		if json.Unmarshal(req.Input, &in) == nil {
			inputTo = strings.TrimSpace(in.To)
			inputBody = strings.TrimSpace(in.Message)
		}
	}
	return det, inputTo, inputBody
}

func sentStatusAppearance(status SentStatus, msg uiMessages) (string, display.BadgeTone) {
	switch status {
	case SentQueued:
		return msg.StateQueued, display.BadgeInfo
	case SentHeld:
		return msg.StateHeld, display.BadgeWarning
	case SentDelivered:
		return msg.StateDelivered, display.BadgeSuccess
	case SentReplied:
		return msg.StateReplied, display.BadgeSuccess
	default:
		return msg.StateUndelivered, display.BadgeDanger
	}
}

func firstNonEmptyLine(raw string) string {
	for _, line := range strings.Split(raw, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
