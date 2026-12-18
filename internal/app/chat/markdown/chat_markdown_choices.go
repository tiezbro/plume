// chat_markdown_choices.go 拦截并渲染回复末尾的 ```choices 决策选择卡（1:1 对齐 Electron ChoiceCard 的布局、按钮样式、即时已选态、队列感知与持久化关闭）。
package markdown

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent/workflow"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const choiceSettleMS int64 = 1000

// tryBuildChoicesBlock 尝试将顶层助手正文中的 ```choices 围栏块渲染为交互决策选择卡；
// 返回 true 表示已接管（含流式隐藏、已关闭隐藏、已打字取代移除或正常渲染），返回 false 表示非顶层助手正文。
func (a *view) tryBuildChoicesBlock(b *markdown.CodeBlockView, msgID int, sessionID, paneID string) bool {
	if !strings.EqualFold(strings.TrimSpace(b.Language), "choices") {
		return false
	}
	// 仅在聊天流助手正文消息中启用，文件预览、计划面板（msgID<=0）与用户气泡或子会话均按普通代码块展示。
	if msgID <= 0 {
		return false
	}
	view := a.resolveSessionView(sessionID)
	if view == nil {
		return false
	}
	resolvedSID := view.Id
	if resolvedSID == "" {
		resolvedSID = sessionID
	}
	if resolvedSID != "" {
		if sum, ok := a.app.FindSession(resolvedSID); ok && sum.IsSubsession() {
			return false
		}
	}
	ownerMsg := findOwnerMessage(view, msgID)
	if ownerMsg == nil || ownerMsg.Mine {
		return false
	}

	c := ui.Current()
	pal := theme.Reader()
	srcLine := b.SourceLine()
	var cancelSettle func()
	stopSettle := func() {
		if cancelSettle != nil {
			cancelSettle()
			cancelSettle = nil
		}
	}
	ui.OnCleanup(stopSettle)

	type choiceRenderKey struct {
		code, pickedLabel, errMsg, persistKey, cardKey, locale string
		valid, done, dismissed, stewarded, canSend             bool
		outcome                                                workflow.ChoiceOutcome
	}
	settleRev := ui.NewSignal(uint64(0))

	// 先由 DynamicOn(b.Open) 门控流式未闭合态（零读 b.Code、零订 DomainChat），闭合后再按精细快照键渲染，
	// 确保后续新消息流式吐字不会销毁重建旧消息的决策选择卡。
	ui.DynamicOn(b.Open, func(open bool) {
		if open {
			return
		}
		targetSessionID := resolvedSID
		renderKey := fmt.Sprintf("choice-%s-%d-%d", view.UiKey(), msgID, srcLine)
		if paneID != "" {
			renderKey = fmt.Sprintf("choice-%s-%s-%d-%d", paneID, view.UiKey(), msgID, srcLine)
		}

		snapMemo := ui.NewMemo(func() choiceRenderKey {
			_ = a.app.Signals.Watch(kit.DomainChat)
			_ = a.app.Signals.Watch(kit.DomainPlugins)
			_ = settleRev.Get()
			code := b.Code()
			block, ok := workflow.ParseChoicesBlock(code)
			done := ownerMsg.Done
			persistKey := fmt.Sprintf("msg:%d:idx:%d", msgID, srcLine)
			if ownerMsg.Seq >= 0 {
				persistKey = fmt.Sprintf("seq:%d:idx:%d", ownerMsg.Seq, srcLine)
			}
			cardKey := fmt.Sprintf("%s:%s", targetSessionID, persistKey)
			locale := ""
			if cur := activeUICtx(c); cur != nil {
				locale = cur.Locale()
			}
			if !ok {
				return choiceRenderKey{code: code, done: done, persistKey: persistKey, cardKey: cardKey, locale: locale}
			}
			// 零 DB IO 读取主线程 Steward 快照，插件代管会话下响应隐藏选择卡、解除代管后自动恢复。
			stewarded := a.app.AgentRuntime.Steward.Active
			if !stewarded && targetSessionID != "" {
				if sum, exists := a.app.FindSession(targetSessionID); exists && sum.Steward != "" {
					stewarded = true
				}
			}
			dismissed := isChoiceCardDismissed(a.app.AgentRuntime.Workflow.ChoiceDismissed[targetSessionID], persistKey, cardKey)
			outcome, pickedIdx := workflow.ChoicePending, -1
			if done {
				outcome, pickedIdx = workflow.OutcomeOf(block, collectLaterUserTexts(view, msgID))
			}
			pickedLabel := ""
			if outcome == workflow.ChoicePicked && pickedIdx >= 0 && pickedIdx < len(block.Items) {
				pickedLabel = block.Items[pickedIdx].Label
			} else if outcome == workflow.ChoicePending {
				if pick, exists := a.app.AgentRuntime.Workflow.ChoicePicking[cardKey]; exists && pick.StartedAt > 0 {
					pickedLabel = pick.Label
				}
			}
			canSend := done && !stewarded && a.host.SendChoiceCardMessage != nil
			return choiceRenderKey{
				code: code, valid: true, done: done, dismissed: dismissed, stewarded: stewarded, outcome: outcome,
				pickedLabel: pickedLabel, errMsg: a.app.AgentRuntime.Workflow.ChoiceError[cardKey],
				canSend: canSend, persistKey: persistKey, cardKey: cardKey, locale: locale,
			}
		})

		type settleWatchKey struct {
			cardKey                  string
			outcome                  workflow.ChoiceOutcome
			hasPick, running, queued bool
			rev                      uint64
		}
		ui.Watch(func() settleWatchKey {
			_ = a.app.Signals.Watch(kit.DomainChat)
			rev := settleRev.Get()
			sk := snapMemo.Get()
			pick, hasPick := a.app.AgentRuntime.Workflow.ChoicePicking[sk.cardKey]
			return settleWatchKey{
				cardKey: sk.cardKey, outcome: sk.outcome,
				hasPick: hasPick && pick.StartedAt > 0, running: view.Cancel != nil, queued: len(view.Queue) > 0, rev: rev,
			}
		}, func(w, _ settleWatchKey) {
			if w.cardKey == "" {
				return
			}
			a.app.AgentRuntime.Workflow.EnsureInit()
			if w.outcome == workflow.ChoiceSuperseded || w.outcome == workflow.ChoicePicked {
				stopSettle()
				delete(a.app.AgentRuntime.Workflow.ChoicePicking, w.cardKey)
				return
			}
			if !w.hasPick {
				stopSettle()
				return
			}
			before := a.app.AgentRuntime.Workflow.ChoicePicking[w.cardKey]
			if lbl := a.resolveChoicePicking(c, view, w.cardKey, &cancelSettle, func() { settleRev.Set(settleRev.Peek() + 1) }); lbl == "" && before.StartedAt > 0 {
				settleRev.Set(settleRev.Peek() + 1)
			}
		})

		ui.DynamicOn(snapMemo.Get, func(sk choiceRenderKey) {
			if !sk.valid {
				if sk.done {
					a.renderPlainCodeBlock(b, msgID, sessionID, paneID)
				}
				return
			}
			if sk.dismissed || sk.stewarded || sk.outcome == workflow.ChoiceSuperseded {
				return
			}
			block, ok := workflow.ParseChoicesBlock(sk.code)
			if !ok {
				return
			}
			m := locales.In(sk.locale)
			inkCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })
			mutedCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })

			// 外框与 Electron .plume-choice 一致：max-width 480px、14×16 内边距、gap 12px、30% card 浅底、选完前后同宽。
			card := ui.Column().Key("choice-card-"+renderKey).Style(
				s.Width(s.Fill), s.MaxWidth(480), s.Margin(14, 0, 0, 0), s.Padding(14, 16), s.Gap(12), s.BorderWidth(1),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RCard), s.Background(cur.Card.Alpha(0.30)), s.BorderColor(cur.Line))
				}),
			)
			card.Children(func() {
				if block.Summary != "" {
					ui.Text(block.Summary).Style(s.FontSize(theme.FontControl), s.LineHeight(1.5), s.TextColor(mutedCol), s.Padding(0, 32, 0, 0))
				}
				qStyle := []s.Attr{s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightMedium), s.LineHeight(1.5), s.TextColor(inkCol)}
				if block.Summary == "" {
					qStyle = append(qStyle, s.Padding(0, 32, 0, 0))
				}
				if sk.pickedLabel != "" {
					ui.Column().Style(s.Width(s.Fill), s.Gap(theme.Space4)).Children(func() {
						ui.Text(block.Question).Style(qStyle...)
						ui.Text(sk.pickedLabel).Style(s.FontSize(theme.FontTitle), s.LineHeight(1.5), s.TextColor(mutedCol))
					})
					return
				}
				ui.Text(block.Question).Style(qStyle...)
				ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
					for idx, item := range block.Items {
						a.renderChoiceOptionButton(pal, renderKey, idx, targetSessionID, sk.cardKey, item, sk.canSend)
					}
				})
				if sk.errMsg != "" {
					ui.Text(sk.errMsg).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.4), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Danger })))
				}
				if sk.canSend && a.host.DismissChoiceCard != nil {
					dismissTip := func() string { return m.ChoiceCardDismissTip() }
					primitive.ClickableBox(primitive.ClickableBoxSpec{
						Key:     "choice-close-" + renderKey,
						Label:   dismissTip,
						Tooltip: dismissTip,
						Tone:    primitive.ToneBare,
						Radius:  primitive.RadiusBtn,
						Width:   theme.HeightMD,
						Height:  theme.HeightMD,
						Justify: s.Center,
						ExtraStyle: []s.Attr{
							s.Position(s.Absolute), s.Top(8), s.Right(8),
							theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
								return s.Of(
									s.TextColor(cur.InkFaint),
									s.Hover(s.Background(cur.CardHover), s.TextColor(cur.Ink)),
									s.Pressed(s.Background(cur.Elevated), s.TextColor(cur.Ink)),
									theme.HoverAttr(cur.Animating),
								)
							}),
						},
						OnClick: func() {
							a.host.DismissChoiceCard(targetSessionID, sk.persistKey)
							a.app.Signals.Notify(kit.DomainChat)
						},
						Children: func(_ primitive.InteractiveState) {
							kit.AnimatedIconGroup("choice-close-ico-"+renderKey, icons.Close, 16, s.Color{})
						},
					})
				}
			})
		})
	})
	return true
}

func (a *view) renderChoiceOptionButton(pal ui.Reader[theme.Palette], renderKey string, idx int, targetSessionID, cardKey string, it workflow.ChoiceItem, canSend bool) {
	weight := theme.WeightRegular
	if it.Recommended {
		weight = theme.WeightMedium
	}
	spec := primitive.ClickableBoxSpec{
		Key:       fmt.Sprintf("choice-opt-%s-%d", renderKey, idx),
		Label:     func() string { return it.Label },
		Tone:      primitive.ToneBare,
		Radius:    primitive.RadiusBtn,
		MinHeight: 32,
		Padding:   s.Padding(4, 12),
		Justify:   s.Start,
		Disabled:  func() bool { return !canSend },
		ExtraStyle: []s.Attr{
			s.MaxWidth(s.Percent(100)), s.MinWidth(0),
			theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
				parts := []s.Attr{theme.HoverAttr(cur.Animating)}
				if it.Recommended {
					parts = append(parts, s.Background(cur.Ink))
					if !canSend {
						parts = append(parts, s.Opacity(0.40))
					} else {
						parts = append(parts, s.Hover(s.Background(cur.Ink.Mix(cur.Shell, 0.10))), s.Pressed(s.Background(cur.Ink.Mix(cur.Shell, 0.18))))
					}
				} else {
					parts = append(parts, s.Background(cur.Ink.Alpha(0.05)))
					if !canSend {
						parts = append(parts, s.Opacity(0.45))
					} else {
						parts = append(parts, s.Hover(s.Background(cur.Ink.Alpha(0.10))), s.Pressed(s.Background(cur.Ink.Alpha(0.14))))
					}
				}
				return s.Of(parts...)
			}),
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Text(it.Label).Style(
				s.FontSize(theme.FontTitle), s.FontWeight(weight), s.LineHeight(1.5), s.TextAlign(s.Start), s.MinWidth(0), s.Shrink(1),
				s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color {
					if it.Recommended {
						return cur.Shell
					}
					return cur.Ink
				})),
			)
		},
	}
	if canSend {
		spec.OnClick = func() {
			a.app.AgentRuntime.Workflow.PrimeChoicePickLabel(cardKey, it.Label)
			if a.host.SendChoiceCardMessage != nil {
				a.host.SendChoiceCardMessage(targetSessionID, cardKey, it.Send)
			}
			a.app.Signals.Notify(kit.DomainChat)
		}
	}
	primitive.ClickableBox(spec)
}

// resolveChoicePicking 维护点击后的瞬时已选过渡态，对齐 Electron SETTLE_MS(1000ms) 结算释放逻辑。
func (a *view) resolveChoicePicking(c *ui.Context, view *state.SessionView, cardKey string, cancelSettle *func(), onExpire func()) string {
	pick, ok := a.app.AgentRuntime.Workflow.ChoicePicking[cardKey]
	if !ok || pick.StartedAt <= 0 {
		return ""
	}
	now := time.Now()
	if cur := activeUICtx(c); cur != nil {
		now = cur.Now()
	}
	nowMs := now.UnixMilli()
	running := view.Cancel != nil
	queued := len(view.Queue) > 0
	if running {
		if !pick.SeenRun || pick.SettleAt != 0 {
			pick.SeenRun = true
			pick.SettleAt = 0
			a.app.AgentRuntime.Workflow.ChoicePicking[cardKey] = pick
		}
		return pick.Label
	}
	if queued {
		if pick.SettleAt != 0 {
			pick.SettleAt = 0
			a.app.AgentRuntime.Workflow.ChoicePicking[cardKey] = pick
		}
		return pick.Label
	}
	// 会话既未运行也无排队：自观察到停稳起满 1000ms 仍未进入会话则放开重选。
	if pick.SettleAt == 0 {
		pick.SettleAt = nowMs
		a.app.AgentRuntime.Workflow.ChoicePicking[cardKey] = pick
	}
	elapsed := nowMs - pick.SettleAt
	if elapsed >= choiceSettleMS {
		delete(a.app.AgentRuntime.Workflow.ChoicePicking, cardKey)
		return ""
	}
	if cur := activeUICtx(c); cur != nil {
		if *cancelSettle != nil {
			(*cancelSettle)()
		}
		wait := time.Duration(choiceSettleMS-elapsed) * time.Millisecond
		*cancelSettle = cur.After(wait, func() {
			*cancelSettle = nil
			if onExpire != nil {
				onExpire()
			}
			a.app.Signals.Notify(kit.DomainChat)
		})
	}
	return pick.Label
}

func isChoiceCardDismissed(stored, persistKey, cardKey string) bool {
	if stored == "" {
		return false
	}
	for _, part := range strings.Split(stored, ",") {
		p := strings.TrimSpace(part)
		if p != "" && (p == persistKey || p == cardKey) {
			return true
		}
	}
	return false
}

// collectLaterUserTexts 收集该助手消息之后的人类消息文本，并在末尾拼接排队中的人类消息（对齐 Electron outcomeOf）。
func collectLaterUserTexts(view *state.SessionView, msgID int) []string {
	if view == nil {
		return nil
	}
	seen := false
	var out []string
	for _, m := range view.Messages {
		if m == nil {
			continue
		}
		if !seen {
			if m.Id == msgID {
				seen = true
			}
			continue
		}
		if m.Mine {
			if spoken := strings.TrimSpace(m.SpokenText()); spoken != "" {
				out = append(out, spoken)
			}
		}
	}
	if seen {
		for _, q := range view.Queue {
			if q.Origin == "background" || q.Origin == "subagent" {
				continue
			}
			if spoken := strings.TrimSpace(kit.UserSpokenText(q.Text, q.DisplayText)); spoken != "" {
				out = append(out, spoken)
			}
		}
	}
	return out
}
