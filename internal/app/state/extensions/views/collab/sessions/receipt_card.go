// receipt_card.go 实现 V05 发信回执状态行原生工具卡片 BuildReceipt：
// 1:1 还原 c9e681b7 五态实时追踪（排队/暂存/送达/已回复/未送达）、展开查正文与原因及行尾单个 ArrowUpRight 跳转目标会话。
package sessions

import (
	"encoding/json"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const sentRowChevronAnimDur = 150 * time.Millisecond

type openErrState struct {
	msg         string
	unavailable bool
}

func (e openErrState) hasError() bool {
	return e.unavailable || e.msg != ""
}

func (e openErrState) text(en bool) string {
	if e.unavailable {
		return receiptText(en, "当前环境无法打开目标会话", "Unable to open target session")
	}
	return e.msg
}

// BuildReceipt 渲染 plume.sessions 的 send_message 原生发信回执卡片（V05）。
// 从 v.InitialContext 直接解析 SendMessageDetails（不依赖旧摘要卡片字段），经 v.Subscribe 按 LetterID
// 过滤 card.updated 实时流转五态，并通过 deps.OpenSession 或受控 open_session RPC 跳转/分屏打开目标会话。
func BuildReceipt(v pluginsurface.View, deps Deps) {
	r := theme.Reader()
	readReduced := theme.ReducedOf(r)
	uiCtx := currentUIContext()
	readEn := func() bool { return isEnglishLocale(uiCtx) }

	fallbackSID := firstNonEmpty(v.SessionID, v.OwnerSessionID)
	initState := parseInitialReceiptState(v.InitialContext, fallbackSID)
	stateSig := ui.NewSignal(&initState)
	openSig := ui.NewSignal(false)
	actionErrSig := ui.NewSignal(openErrState{})

	// 因为异步 RPC 回调可能在卡片卸载后才到达 UI 线程，所以用卸载标记阻断过期的信号写入。
	alive := true
	ui.OnCleanup(func() {
		alive = false
	})

	if v.Subscribe != nil {
		unsub := v.Subscribe(func(topic string, payload json.RawMessage) {
			if !alive || topic != cardUpdatedTopic {
				return
			}
			cur := *stateSig.Peek()
			if next, ok := applyReceiptUpdate(cur, v.SurfaceID, payload); ok {
				stateSig.Set(&next)
			}
		})
		if unsub != nil {
			ui.OnCleanup(unsub)
		}
	}

	rowKey := buildReceiptRowKey(v, initState)
	openTarget := func(split bool) {
		targetID := strings.TrimSpace(stateSig.Peek().toSession)
		if targetID == "" {
			return
		}
		if deps.OpenSession != nil {
			if err := deps.OpenSession(targetID, split); err != nil {
				setOpenErr(actionErrSig, err)
				return
			}
			actionErrSig.Set(openErrState{})
			return
		}
		if v.Call == nil || v.Gesture == nil {
			actionErrSig.Set(openErrState{unavailable: true})
			return
		}
		tok, err := v.Gesture(rpcMethodOpenSession, targetID)
		if err != nil {
			setOpenErr(actionErrSig, err)
			return
		}
		tok = strings.TrimSpace(tok)
		if tok == "" {
			actionErrSig.Set(openErrState{unavailable: true})
			return
		}
		args, err := json.Marshal(struct {
			SessionID    string `json:"sessionId"`
			Split        bool   `json:"split,omitempty"`
			GestureToken string `json:"gestureToken"`
		}{
			SessionID:    targetID,
			Split:        split,
			GestureToken: tok,
		})
		if err != nil {
			setOpenErr(actionErrSig, err)
			return
		}
		v.Call(rpcMethodOpenSession, args, func(_ json.RawMessage, callErr error) {
			if !alive {
				return
			}
			if callErr != nil {
				setOpenErr(actionErrSig, callErr)
				return
			}
			actionErrSig.Set(openErrState{})
		})
	}

	ui.Column().Key(rowKey).Style(
		s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		buildReceiptHeader(r, rowKey, stateSig, openSig, readReduced, readEn, openTarget)
		buildReceiptBody(r, rowKey, stateSig, openSig, actionErrSig, readReduced, readEn)
	})
}

func setOpenErr(sig *ui.Signal[openErrState], err error) {
	if err == nil {
		sig.Set(openErrState{})
		return
	}
	msg := strings.TrimSpace(err.Error())
	if msg == "" {
		sig.Set(openErrState{unavailable: true})
		return
	}
	sig.Set(openErrState{msg: msg})
}

func buildReceiptRowKey(v pluginsurface.View, st receiptCardState) string {
	idSeg := firstNonEmpty(v.SurfaceID, st.callID, st.letterID, st.toSession, "receipt")
	rowKey := "sent-row-" + idSeg
	if pid := strings.TrimSpace(v.PaneID); pid != "" {
		rowKey = pid + ":" + rowKey
	}
	return rowKey
}

func buildReceiptHeader(
	r ui.Reader[theme.Palette],
	rowKey string,
	stateSig *ui.Signal[*receiptCardState],
	openSig *ui.Signal[bool],
	readReduced func() bool,
	readEn func() bool,
	openTarget func(split bool),
) {
	canExpand := func() bool { return stateSig.Get().hasExpandable(readEn()) }
	ui.Row().Key(rowKey+"-hdr").Style(
		s.Width(s.Fill), s.MinHeight(32), s.Padding(0, theme.Space6, 0, theme.Space4),
		s.Align(s.Center), s.Gap(theme.Space4),
	).Children(func() {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:       rowKey + "-toggle",
			Label:     func() string { return stateSig.Get().headline(readEn()) },
			Tone:      primitive.ToneGhost,
			Radius:    primitive.RadiusSM,
			MinHeight: theme.HeightDefault,
			Padding:   s.Padding(theme.Space4, theme.Space6),
			Align:     s.Center,
			Expanded:  openSig.Get,
			Disabled:  func() bool { return !canExpand() },
			ExtraStyle: []s.Attr{
				s.Grow(1),
				s.MinWidth(0),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.When(canExpand, s.Focused(s.Background(cur.CardHover)))
				}),
			},
			OnClick: func() {
				if stateSig.Peek().bodyText != "" || stateSig.Peek().reason != "" {
					openSig.Update(func(open bool) bool { return !open })
				}
			},
			Children: func(_ primitive.InteractiveState) {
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

					ui.Icon(icons.Send).Style(
						s.Width(12.5), s.Height(12.5), s.NoShrink(true),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
					)

					ui.Text(func() string { return stateSig.Get().headline(readEn()) }).Style(
						s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
						s.SingleLine(true), s.NoShrink(true),
					)

					ui.Show(func() bool {
						return !openSig.Get() && stateSig.Get().preview != ""
					}, func() {
						ui.Text(func() string { return stateSig.Get().preview }).Style(
							s.FontSize(theme.FontCaption),
							s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
							s.SingleLine(true), s.Grow(1), s.MinWidth(0),
						)
					}, func() {
						ui.Spacer().Style(s.MinWidth(theme.Space4))
					})

					ui.DynamicOn(func() display.BadgeTone {
						return statusBadgeTone(stateSig.Get().status)
					}, func(tone display.BadgeTone) {
						display.Badge(display.BadgeSpec{
							Key:      rowKey + "-status",
							Text:     func() string { return statusLabel(readEn(), stateSig.Get().status) },
							Tone:     tone,
							Dot:      true,
							FontSize: theme.FontMicro,
						})
					})
				})
			},
		})

		ui.Show(func() bool { return stateSig.Get().toSession != "" }, func() {
			action.IconButton(action.IconSpec{
				Key:        rowKey + "-jump",
				Icon:       icons.ArrowUpRight,
				Label:      func() string { return receiptText(readEn(), "前往目标会话", "Open target session") },
				Tooltip:    func() string { return receiptText(readEn(), "前往目标会话", "Open target session") },
				Size:       theme.HeightXS,
				IconSize:   12.5,
				ShrinkZero: true,
				OnClick: func() {
					openTarget(false)
				},
			})
		})
	})
}

func buildReceiptBody(
	r ui.Reader[theme.Palette],
	rowKey string,
	stateSig *ui.Signal[*receiptCardState],
	openSig *ui.Signal[bool],
	actionErrSig *ui.Signal[openErrState],
	readReduced func() bool,
	readEn func() bool,
) {
	ui.Show(func() bool { return stateSig.Get().hasExpandable(readEn()) }, func() {
		display.CollapseDynamic(rowKey+"-body", openSig, readReduced, func() {
			ui.Column().Key(rowKey+"-body-inner").Style(
				s.Width(s.Fill), s.Gap(theme.Space6),
				s.Padding(theme.Space8, theme.Space12, theme.Space10, theme.Space24),
				s.BorderWidth(1, 0, 0, 0),
				s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
			).Children(func() {
				ui.Show(func() bool { return stateSig.Get().bodyText != "" }, func() {
					ui.Text(func() string { return stateSig.Get().bodyText }).Style(
						s.FontSize(theme.FontSmall), s.LineHeight(1.5),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
					).Selectable()
				})
				ui.Show(func() bool { return stateSig.Get().reasonDisplay(readEn()) != "" }, func() {
					ui.Text(func() string { return stateSig.Get().reasonDisplay(readEn()) }).Style(
						s.FontSize(theme.FontCaption), s.LineHeight(1.4),
						s.TextColor(func() s.Color {
							cur := r.Get()
							switch stateSig.Get().status {
							case sentHeld:
								return cur.Warning
							case sentUndelivered:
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

	// 会话跳转或分屏打开失败时在卡片底部显式展示局部错误，避免折叠状态下静默丢错。
	ui.Show(func() bool { return actionErrSig.Get().hasError() }, func() {
		ui.Row().Key(rowKey+"-open-err").Style(
			s.Width(s.Fill), s.Padding(theme.Space6, theme.Space12), s.Align(s.Center), s.Gap(theme.Space6),
			s.BorderWidth(1, 0, 0, 0),
			s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
		).Children(func() {
			ui.Icon(icons.CircleAlert).Style(
				s.Width(12), s.Height(12), s.NoShrink(true),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })),
			)
			ui.Text(func() string { return actionErrSig.Get().text(readEn()) }).Style(
				s.FontSize(theme.FontCaption), s.LineHeight(1.4), s.Grow(1), s.MinWidth(0),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })),
			)
		})
	})
}
