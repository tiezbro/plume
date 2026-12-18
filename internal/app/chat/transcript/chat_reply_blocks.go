// chat_reply_blocks.go 渲染助手 Markdown 正文段、可折叠思考过程块与自动重试状态行。
package transcript

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	chatmd "plume/internal/app/chat/markdown"
	chatrun "plume/internal/app/chat/running"
	"plume/internal/app/chat/transcript/cards"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/engines/nativeui"
	"plume/internal/ui/tokens/theme"
)

func (a *view) transformReplyText(view *state.SessionView, cp *pane.ChatPane, m *state.ChatMessage, raw string, streaming, hideFollowup bool) string {
	out := raw
	if hideFollowup {
		if streaming {
			out = nativeui.StripStreamingFollowup(out)
		} else {
			out = nativeui.StripFollowup(out)
		}
	}
	if ps := a.getPluginSurfaces(); ps != nil {
		out = ps.ApplyReplyTransforms(out)
	}
	if !streaming && cp != nil && cp.Child.FilterReplyText != nil {
		out = cp.Child.FilterReplyText(m.Id, isLastAssistantMsg(view, m.Id), out)
	}
	return out
}

// buildReplySegmentFor 渲染一段回复正文与操作栏：历史已完成回复直走静态 markdown.View；流式回复消费 msg.EnsureStream() 走 markdown.Stream + 释放层追高。
func (a *view) buildReplySegmentFor(
	view *state.SessionView,
	cp *pane.ChatPane,
	mdOpts *markdown.Options,
	m *state.ChatMessage,
	userSeq int,
	isLastRound, showActions bool,
	stats *state.TurnFooterStats,
	sessionRunning bool,
	readSnap func() transcriptSnap,
	readFollow func() bool,
	onReveal func(bool),
) {
	a.buildReplySegmentWithHandoffFor(view, cp, mdOpts, m, userSeq, isLastRound, showActions, stats, sessionRunning, readSnap, readFollow, onReveal, nil)
}

func (a *view) buildReplySegmentWithHandoffFor(
	view *state.SessionView,
	cp *pane.ChatPane,
	mdOpts *markdown.Options,
	m *state.ChatMessage,
	userSeq int,
	isLastRound, showActions bool,
	stats *state.TurnFooterStats,
	sessionRunning bool,
	readSnap func() transcriptSnap,
	readFollow func() bool,
	onReveal func(bool),
	handoff *chatrun.HandoffSnapshot,
) {
	col := ui.Column().Key(paneScopedKey(cp, fmt.Sprintf("msg-%d", m.Id))).Style(s.Width(s.Fill), s.Gap(4))
	colHovered := ui.NewSignal(false)
	col.OnHover(colHovered.Set)
	cwd, hideFollowup := a.paneCWD(cp, view), a.shouldHideFollowupFor(view, cp, m)
	rowKey := fmt.Sprintf("reply-%d", m.Id)
	readMeta := func() replyRowMeta {
		if readSnap == nil {
			return replyRowMeta{showActions, isLastRound, false, sessionRunning, userSeq, stats}
		}
		return snapReplyMeta(readSnap(), rowKey)
	}
	// 若无有效文本或被过滤则无需挂操作栏。
	if m.Done && m.Pace == nil {
		m.RevealedPrefix = max(m.RevealedPrefix, len(m.Text))
		c := ui.Current()
		m.SetLiveRevealSettled(true, c.Post)
		if onReveal != nil {
			c.Post(func() { onReveal(true) })
		}
		if m.Streamed && !m.ReplyRevealedOnce && len(m.Text) >= state.ReplyChunkMinBytes {
			if vp := a.app.TranscriptViewportFor(cp, view); vp == nil || transcriptAtEnd(vp) {
				m.ReplyRevealedOnce = true
				c.Post(func() { a.app.Signals.Notify(kit.DomainChat) })
			}
		}
		suppressed := cp != nil && cp.Child.FilterReplyText != nil && strings.TrimSpace(cp.Child.FilterReplyText(m.Id, isLastAssistantMsg(view, m.Id), m.Text)) == ""
		col.Children(func() {
			if m.Text != "" && !suppressed {
				msgOpts := chatmd.OptionsForPane(a.app, a.host.Markdown, cp, theme.Peek(), cwd, m.Id, chatmd.KindReply)
				markdown.View(a.transformReplyText(view, cp, m, m.Text, false, hideFollowup), msgOpts).Key(paneScopedKey(cp, fmt.Sprintf("md-%d", m.Id)))
			}
			ui.DynamicOn(func() replyActionSig { return replyActionSigOf(readMeta()) }, func(ak replyActionSig) {
				if ak.show && !suppressed && strings.TrimSpace(m.Text) != "" {
					rm := ui.Untrack(readMeta)
					a.buildReplyActionsFor(view, cp, m, col, colHovered.Get, rm.userSeq, rm.isLastRound, nil, rm.stats, rm.running)
				}
			})
		})
		return
	}
	c, pal := ui.Current(), theme.Reader()
	isReduced := a.reducedReader(pal)
	m.Streamed = true
	m.AcquireLiveRevealMount()
	ss, vp := m.EnsureStream(), a.app.TranscriptViewportFor(cp, view)
	var wakeCancel func()
	var advancePace func(time.Time)
	needNextFrame := false
	wakeLoop := ui.OnFrame(func(f ui.Frame) bool {
		needNextFrame = false
		if advancePace != nil {
			advancePace(f.Now)
		}
		return needNextFrame
	})
	wakeLoop.Stop()
	stopWake := func() {
		if wakeCancel != nil {
			wakeCancel()
			wakeCancel = nil
		}
		needNextFrame = false
		wakeLoop.Stop()
	}
	ui.OnCleanup(func() {
		stopWake()
		m.ReleaseLiveRevealMount(c.Post)
	})
	evalPace := func(now time.Time) (rendered string, streamDone, liveGrowth, suppressed bool, wake time.Time) {
		raw := m.Text
		if ss != nil {
			if st := ss.Text.Peek(); (len(st) > len(raw) || m.Done) && (st != "" || m.Text == "") {
				raw = st
			}
		}
		// 当消息已开始发起工具调用时，前面的引导旁白已结束输出，立即可进入快速清尾而不必等到整步工具完成。
		done := m.Done || (ss != nil && ss.Done.Peek()) || len(m.ToolCalls) > 0
		if done && cp != nil && cp.Child.FilterReplyText != nil && strings.TrimSpace(cp.Child.FilterReplyText(m.Id, isLastAssistantMsg(view, m.Id), raw)) == "" {
			return "", true, false, true, time.Time{}
		}
		cfg := a.app.Prefs.ResolvedStreamText()
		if m.RevealGate.FastTail && m.Pace != nil {
			m.Pace.EnableFastTail()
		}
		shown, nextWake := anim.AdvanceReplyPrefixFor(&m.Pace, raw, done, now, ui.Untrack(isReduced), string(cfg.ActiveUnit()), cfg.ActiveSpeed())
		isStreaming, prefix := !done || shown < len(raw), raw
		if shown < len(raw) {
			prefix = raw[:shown]
		}
		return a.transformReplyText(view, cp, m, prefix, isStreaming, hideFollowup), !isStreaming, isStreaming, false, nextWake
	}
	prevShown := max(m.RevealedPrefix, m.Pace.MaxShown())
	initText, initDone, initLive, initSup, initWake := evalPace(c.Now())
	initSeed := min(len(initText), prevShown)
	if !initSup && len(initText) > m.RevealedPrefix {
		m.RevealedPrefix = len(initText)
	}
	renderedSig := ui.NewSignal(initText)
	streamDoneSig := ui.NewSignal(initDone)
	liveGrowthSig := ui.NewSignal(initLive)
	suppressedSig := ui.NewSignal(initSup)
	scheduleWake := func(now, wake time.Time) {
		if wake.IsZero() {
			return
		}
		if wait := wake.Sub(now); wait <= 25*time.Millisecond {
			needNextFrame = true
			wakeLoop.Start()
			return
		}
		wakeCancel = c.After(wake.Sub(now), func() {
			wakeCancel = nil
			advancePace(c.Now())
		})
	}
	advancePace = func(now time.Time) {
		stopWake()
		txt, done, live, sup, wake := evalPace(now)
		kit.SetSignalIfChanged(suppressedSig, sup)
		if sup {
			kit.SetSignalIfChanged(renderedSig, "")
		} else {
			m.RevealedPrefix = max(m.RevealedPrefix, len(txt))
			kit.SetSignalIfChanged(renderedSig, txt)
		}
		kit.SetSignalIfChanged(streamDoneSig, done)
		kit.SetSignalIfChanged(liveGrowthSig, live)
		scheduleWake(now, wake)
	}
	scheduleWake(c.Now(), initWake)
	ui.Watch(func() uint64 {
		a.watchDomains(kit.DomainChat, kit.DomainSettings)
		flags := kit.FnvMixBool(kit.FnvMixBool(kit.FnvMixBool(0, m.Done), m.RevealGate.FastTail), isReduced())
		h := kit.FnvMixUint64(kit.FnvMixUint64(flags, uint64(len(m.Text))), uint64(len(m.ToolCalls)))
		if cp != nil && cp.Child.FilterReplyText != nil {
			h = kit.FnvMixUint64(h, a.app.Signals.Watch(kit.DomainPlugins))
		}
		if ss == nil {
			return h
		}
		return kit.FnvMixUint64(kit.FnvMixBool(kit.FnvMixString(h, ss.Text.Get()), ss.Done.Get()), ss.Progress.Get())
	}, func(_, _ uint64) { advancePace(c.Now()) })
	col.Children(func() {
		msgOpts := chatmd.OptionsForPane(a.app, a.host.Markdown, cp, pal.Peek(), cwd, m.Id, chatmd.KindReply)
		if mdOpts != nil {
			msgOpts.Reveal = mdOpts.Reveal
		}
		ui.Watch(suppressedSig.Get, func(sup, _ bool) {
			if sup {
				m.SetLiveRevealSettled(true, c.Post)
				if onReveal != nil {
					c.Post(func() { onReveal(true) })
				}
			}
		})
		ui.Show(func() bool { return !suppressedSig.Get() }, func() {
			var mdEl *markdown.ViewElement
			var caughtUp ui.Reader[bool]
			renderReply := func() {
				caughtUp = a.buildGrowingReply(vp, paneScopedKey(cp, fmt.Sprintf("grow-%d", m.Id)), liveGrowthSig.Get, readFollow, func() ui.Element {
					mdEl = markdown.StreamFrom(renderedSig, streamDoneSig, initSeed, msgOpts)
					mdEl.Key(paneScopedKey(cp, fmt.Sprintf("md-%d", m.Id)))
					return mdEl.Element
				})
			}
			if handoff != nil {
				hasVisibleReply := ui.NewMemo(func() bool {
					return streamDoneSig.Get() || markdown.HasVisibleStreamText(renderedSig.Get())
				})
				var hm chatrun.HandoffMotion
				hostBox := ui.Box().Key(paneScopedKey(cp, fmt.Sprintf("reply-handoff-host-%d", m.Id))).Style(s.Width(s.Fill))
				var replyWrap ui.Element
				hostBox.Children(func() {
					replyWrap = ui.Box().Key(paneScopedKey(cp, fmt.Sprintf("reply-handoff-body-%d", m.Id))).Style(s.Width(s.Fill))
					replyWrap.Children(renderReply)
					hm = chatrun.BuildHandoffOverlay(cp, m.Id, *handoff, hasVisibleReply.Get, isReduced)
				})
				// 必须在 Children 创建 hm 之后绑定动态样式与纯 GPU 淡入通道，确保首帧即订阅。
				replyWrap.Style(ui.LiveOpacity(hm.ReplyAlpha.Get), ui.LivePose(hm.ReplyPose.Get))
				hostBox.Style(s.Dynamic(func() s.Attr {
					if hm.OverlayAlive != nil && hm.OverlayAlive.Get() && !hasVisibleReply.Get() {
						return s.MinHeight(28)
					}
					return s.Attr{}
				}))
			} else {
				renderReply()
			}
			type revealState struct {
				rev bool
				act replyActionSig
			}
			revealedMemo := ui.NewMemo(func() revealState {
				act := replyActionSigOf(readMeta())
				return revealState{
					streamDoneSig.Get() && (mdEl == nil || mdEl.Revealed() == nil || mdEl.Revealed().Get()) && (caughtUp == nil || caughtUp.Get()),
					act,
				}
			})
			type promoteKey struct {
				rs    revealState
				atEnd bool
			}
			readPromote := func() promoteKey { return promoteKey{revealedMemo.Get(), transcriptAtEnd(vp)} }
			maybePromote := func(pk promoteKey) {
				if pk.rs.rev && pk.atEnd && m.Streamed && !m.ReplyRevealedOnce && len(m.Text) >= state.ReplyChunkMinBytes {
					c.Post(func() {
						if !m.ReplyRevealedOnce && ui.Untrack(readPromote).atEnd && (readFollow == nil || ui.Untrack(readFollow)) {
							m.ReplyRevealedOnce = true
							a.app.Signals.Notify(kit.DomainChat)
						}
					})
				}
			}
			initPK := ui.Untrack(readPromote)
			if onReveal != nil {
				c.Post(func() { onReveal(initPK.rs.rev) })
			}
			maybePromote(initPK)
			ui.Watch(readPromote, func(pk, _ promoteKey) {
				m.SetLiveRevealSettled(pk.rs.rev, c.Post)
				if onReveal != nil {
					onReveal(pk.rs.rev)
				}
				maybePromote(pk)
			})
			ui.DynamicOn(revealedMemo.Get, func(rs revealState) {
				if !rs.act.show || strings.TrimSpace(m.Text) == "" {
					return
				}
				if rs.rev {
					rm := ui.Untrack(readMeta)
					a.buildReplyActionsFor(view, cp, m, col, colHovered.Get, rm.userSeq, rm.isLastRound, nil, rm.stats, rm.running)
				} else {
					ui.Box().Key(paneScopedKey(cp, fmt.Sprintf("actions-slot-%d", m.Id))).Style(s.Height(30))
				}
			})
		})
	})
}

// buildThinkingBlockFor 消费 msg.EnsureStream() 绘制可折叠思考过程块。
func (a *view) buildThinkingBlockFor(view *state.SessionView, cp *pane.ChatPane, m *state.ChatMessage, live bool) {
	a.buildThinkingBlockLiveFor(view, cp, m, func() bool { return live })
}
func (a *view) buildThinkingBlockLiveFor(view *state.SessionView, cp *pane.ChatPane, m *state.ChatMessage, readLive func() bool) {
	c, pal, cwd := ui.Current(), theme.Reader(), a.paneCWD(cp, view)
	readRed := a.reducedReader(pal)
	readMsgs := localeMsgsReader(c)
	stateKey, ss := fmt.Sprintf("think-%d", m.Id), m.EnsureStream()
	liveMemo := ui.NewMemo(func() bool { return readLive != nil && readLive() })
	openSig, nowSig := ui.NewSignal(view.IsGroupOpen(stateKey) || m.ThinkingOpen), ui.NewSignal(c.Now())
	timerActiveMemo := ui.NewMemo(func() bool {
		a.watchDomains(kit.DomainChat)
		return liveMemo.Get() && !m.Done && !m.ThinkingStartedAt.IsZero()
	})
	cards.WatchIntervalTicker(c, 250*time.Millisecond, timerActiveMemo.Get, func() bool { return liveMemo.Peek() && !m.Done && !m.ThinkingStartedAt.IsZero() }, nowSig.Set)
	summaryMemo := ui.NewMemo(func() [2]string {
		a.watchDomains(kit.DomainChat)
		msgs := readMsgs()
		if !liveMemo.Get() {
			return [2]string{thoughtDurationLabelFor(msgs, m.ThinkingDurationMs), ""}
		}
		if m.ThinkingStartedAt.IsZero() {
			return [2]string{kit.LiveThinkingWordFor(msgs, 0), ""}
		}
		elapsed := max(time.Duration(0), nowSig.Get().Sub(m.ThinkingStartedAt))
		return [2]string{kit.LiveThinkingWordFor(msgs, elapsed), kit.FormatElapsed(elapsed)}
	})
	headHovered, hdrHovered := ui.NewSignal(false), ui.NewSignal(false)
	fgAnim := anim.ChevronHoverColor(
		pal,
		hdrHovered,
		func(pl theme.Palette) s.Color { return pl.InkMuted },
		func(pl theme.Palette) s.Color { return pl.Ink },
	)
	renderThinkWord := func(tag string, shimmer bool) {
		anim.PlumeSwapText(
			paneScopedKey(cp, "think-word-"+tag+"-"+stateKey),
			func() string { return tag + ":" + summaryMemo.Get()[0] },
			func() string { return summaryMemo.Get()[0] },
			13,
			palMuted(pal),
			palInk(pal),
			shimmer,
			ui.Untrack(readRed),
		)
	}
	var bodyShown ui.Reader[float32]
	var bodyBoxEl ui.Element
	ui.Column().Key(paneScopedKey(cp, "think-wrap-"+stateKey)).Style(s.Width(s.Fill)).Children(func() {
		ui.Row().Key(paneScopedKey(cp, "think-head-"+stateKey)).Style(
			s.AlignSelf(s.Start),
			s.MaxWidth(s.Percent(100)),
			s.MinHeight(26),
			s.Gap(4),
			s.Align(s.Center),
		).OnHover(headHovered.Set).Children(func() {
			modelID, modelName := a.app.ResolveMessageModel(cp, view, m)
			kit.DrawModelBrandMark(paneScopedKey(cp, "think-brand-"+stateKey), modelID, modelName, 20, liveMemo, headHovered, ui.Untrack(readRed))
			hdr := primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:      paneScopedKey(cp, "think-hdr-"+stateKey),
				Label:    func() string { return readMsgs().ChatThinkingLabel(summaryMemo.Get()[0]) },
				Tone:     primitive.ToneBare,
				Radius:   primitive.RadiusPill,
				Height:   26,
				Padding:  s.Padding(0, 8, 0, 2),
				Expanded: openSig.Get,
				OnHover:  hdrHovered.Set,
				ExtraStyle: []s.Attr{
					s.AlignSelf(s.Start), s.MaxWidth(s.Percent(100)), theme.HoverOf(pal),
					theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
						bg := s.Transparent
						if hdrHovered.Get() {
							bg = cur.CardHover
						}
						return s.Background(bg)
					}),
				},
				OnClick: func() {
					next, shrinking := !openSig.Peek(), float32(0)
					if !next {
						if bodyShown != nil {
							shrinking = ui.Untrack(bodyShown.Get)
						}
						if bodyBoxEl.Valid() {
							shrinking = max(shrinking, bodyBoxEl.Bounds().H)
						}
					}
					a.app.HoldTranscriptFor(cp, view, c.Now(), shrinking)
					view.SetGroupOpen(stateKey, next)
					m.ThinkingOpen = next
					if next && liveMemo.Peek() {
						m.ThinkingPinned = true
					}
					openSig.Set(next)
				},
				Children: func(_ primitive.InteractiveState) {
					ui.Row().Style(s.Gap(4), s.Align(s.Center), s.MaxWidth(s.Percent(100))).Children(func() {
						ui.Show(liveMemo.Get, func() {
							renderThinkWord("live", true)
							ui.Show(func() bool { return summaryMemo.Get()[1] != "" }, func() {
								ui.Box().Style(s.Width(2), s.Height(2), s.Radius(1), s.Background(func() s.Color { return fgAnim.Get().Alpha(0.45) }), s.NoShrink(true))
								ui.Text(func() string { return summaryMemo.Get()[1] }).Style(s.FontSize(12.5), s.TextColor(fgAnim.Get), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
							})
						}, func() {
							renderThinkWord("done", false)
							anim.RotatingChevron(openSig, 12, func() s.Color { return pal.Get().InkMuted.Alpha(0.75) }, 0.25, ui.Untrack(readRed))
						})
					})
				},
			})
			theme.ApplyPressMotion(hdr)
		})
		bodyShown = anim.PlumeCollapseDynamic(paneScopedKey(cp, "think-body-"+stateKey), openSig, readRed, func() {
			bodyBoxEl = ui.Box().Style(
				s.Width(s.Fill),
				s.Margin(4, 0, 2, 0),
				s.BorderWidth(0, 0, 0, 1.5),
				s.BorderColor(palLine(pal)),
				s.Padding(2, 0, 2, 12),
			)
			bodyBoxEl.Children(func() {
				ui.Show(liveMemo.Get, func() {
					tailMemo := ui.NewMemo(func() struct {
						shown   string
						omitted int
					} {
						a.watchDomains(kit.DomainChat)
						raw := m.Thinking
						if ss != nil {
							if st := ss.Thinking.Get(); len(st) > len(raw) {
								raw = st
							}
						}
						sh, om := liveThinkingTail(raw, 16000, 4000)
						return struct {
							shown   string
							omitted int
						}{sh, om}
					})
					ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
						ui.Show(func() bool { return tailMemo.Get().omitted > 0 }, func() {
							ui.Text(func() string { return readMsgs().ChatThinkingOmitted(tailMemo.Get().omitted) }).Style(s.FontSize(12), s.Italic(true), s.TextColor(palFaint(pal)))
						})
						ui.Text(func() string { return tailMemo.Get().shown }).Style(
							s.FontSize(max(float32(12), a.app.Prefs.FontSizeValue()-1)),
							s.LineHeight(1.5),
							s.TextColor(palFaint(pal)),
						).Selectable()
					})
				}, func() {
					markdown.View(m.Thinking, chatmd.OptionsForPane(a.app, a.host.Markdown, cp, pal.Peek(), cwd, m.Id, chatmd.KindThinking)).Key(paneScopedKey(cp, "think-md-"+stateKey))
				})
			})
		})
	})
}
func transcriptAtEnd(vp *state.TranscriptViewport) bool {
	if vp == nil {
		return false
	}
	sy, sm := kit.ScrollY(vp.ScrollState), kit.ScrollMaxY(vp.ScrollState)
	return (vp.ListEl != nil && vp.ListEl.AtEnd()) || sy <= 1 || (sm > 0 && sm-sy <= 2)
}
func thoughtDurationLabelFor(m locales.Messages, durationMs int64) string {
	if durationMs < 1000 {
		return m.ChatThinkingDurationBrief()
	}
	if secs := int(durationMs / 1000); secs < 60 {
		return m.ChatThinkingDurationSec(secs)
	}
	secs := int(durationMs / 1000)
	return m.ChatThinkingDurationMinSec(secs/60, secs%60)
}
func liveThinkingTail(text string, keepRunes, stepRunes int) (tail string, omitted int) {
	runes := []rune(text)
	if len(runes) <= keepRunes {
		return text, 0
	}
	cut := min(len(runes)-keepRunes, ((len(runes)-keepRunes+stepRunes-1)/stepRunes)*stepRunes)
	for i := cut; i < min(len(runes), cut+200); i++ {
		if runes[i] == '\n' {
			cut = i + 1
			break
		}
	}
	return string(runes[cut:]), cut
}
func (a *view) buildRetryRowFor(view *state.SessionView, cp *pane.ChatPane, m *state.ChatMessage) {
	cards.BuildRetryRowForLive(
		a.app,
		func(k string) string { return paneScopedKey(cp, k) },
		ui.Untrack(a.reducedReader(theme.Reader())),
		m,
		func(now time.Time, shrinking float32) { a.app.HoldTranscriptFor(cp, view, now, shrinking) },
	)
}

// specialToolGroupSig 计算含插件工具卡/AnsweredBy 成员组的无分配结构签名，避免后台子代理广播导致插件卡片重建。
func (a *view) specialToolGroupSig(cp *pane.ChatPane, sid string, view *state.SessionView, members []state.ToolGroupMember, tailLive bool, width float32) uint64 {
	h := kit.FnvMixBool(kit.FnvMixUint64(14695981039346656037, uint64(len(members))<<32|uint64(uint32(int32(width)))), tailLive)
	for _, mb := range members {
		if mb.ThinkingMsg != nil {
			h = kit.FnvMixBool(kit.FnvMixUint64(h, uint64(mb.ThinkingMsg.Id)<<32|uint64(len(mb.ThinkingMsg.Thinking))), mb.ThinkingLive)
		}
		tc := mb.Call
		if tc == nil {
			continue
		}
		for _, sv := range [5]string{tc.Id, tc.Name, tc.Status, tc.Summary, tc.AnsweredBy} {
			h = kit.FnvMixString(h, sv)
		}
		hasPluginCard := a.matchToolCard(a.buildToolCardReqFor(cp, sid, tc, width))
		h = kit.FnvMixBool(kit.FnvMixBool(kit.FnvMixBool(kit.FnvMixBool(h, tc.Pending), tc.Done), tc.IsError), hasPluginCard)
		h = kit.FnvMixUint64(h, uint64(len(tc.Input))<<32|uint64(len(tc.PartialInput)))
		h = kit.FnvMixUint64(h, uint64(len(tc.Result))<<32|uint64(len(tc.LiveOutput)))
		h = kit.FnvMixUint64(h, uint64(len(tc.Details)))
	}
	return kit.FnvMixString(h, cards.ToolMediaStripSignature(view, members, nil))
}
