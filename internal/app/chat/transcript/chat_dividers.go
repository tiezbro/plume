// chat_dividers.go 渲染对话流中的上下文压缩/模型切换分隔行以及 M2 协作来信/投递行与插件工具卡片派发。
package transcript

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	chattools "plume/internal/app/chat/tools"
	"plume/internal/app/chat/transcript/cards"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

func (a *view) buildCompactionRowFor(cp *pane.ChatPane, run *session.CompactionRun) {
	if run == nil {
		return
	}
	ui.DynamicOn(ui.Current().Locale, func(loc string) {
		cards.BuildCompactionRow(locales.In(loc), paneScopedKey(cp, "cmp-div-"+run.ID), run, ui.Untrack(a.reducedReader(theme.Reader())))
	})
}
func (a *view) buildModelSwitchRowFor(cp *pane.ChatPane, key, fromModel, toModel string) {
	display.DividerRow(display.DividerRowSpec{
		Key:  paneScopedKey(cp, "msw-div-"+key),
		Icon: icons.RefreshCw,
		Text: func() string { return locales.ModelSwitchDivider(fromModel, toModel) },
	})
}

func (a *view) buildPeerLetterMessageFor(cp *pane.ChatPane, msg *state.ChatMessage) {
	if msg == nil || msg.Peer == nil {
		return
	}
	body := strings.TrimSpace(msg.SpokenText())
	if body == "" {
		body = strings.TrimSpace(msg.Text)
	}
	ui.DynamicOn(ui.Current().Locale, func(loc string) {
		cards.BuildPeerLetterRow(locales.In(loc), cards.PeerLetterSpec{
			Key: paneScopedKey(cp, fmt.Sprintf("peer-msg-%d", msg.Id)), FromSessionID: msg.Peer.FromSessionID,
			FromLabel: msg.Peer.FromLabel, Body: body, SentAt: msg.CreatedAt,
			Reduced: ui.Untrack(a.reducedReader(theme.Reader())), OnOpenSource: a.host.OpenSession,
		})
	})
}

func (a *view) buildDeliveryMessageFor(view *state.SessionView, cp *pane.ChatPane, msg *state.ChatMessage, width float32) {
	if msg == nil {
		return
	}
	rawBody := strings.TrimSpace(msg.SpokenText())
	if rawBody == "" {
		rawBody = strings.TrimSpace(msg.Text)
	}
	parsedTitle, cleanBody, parsedReport := cards.StripSpawnedReportEnvelope(rawBody)
	if msg.Delivery == nil && !parsedReport {
		return
	}
	body := rawBody
	if parsedReport {
		body = cleanBody
	}
	sid := paneSessionID(cp, view)
	spec := cards.DeliveryRowSpec{
		Key: paneScopedKey(cp, fmt.Sprintf("deliv-msg-%d", msg.Id)), PaneID: paneID(cp), SessionID: sid, MessageSeq: msg.Seq,
		Body: body, Width: width, Reduced: ui.Untrack(a.reducedReader(theme.Reader())), OnOpenSource: a.host.OpenSession,
	}
	if msg.Delivery != nil {
		d := msg.Delivery
		spec.DeliveryKind = d.Kind
		spec.SourceSession = d.SourceSession
		spec.TargetSession = d.TargetSession
		spec.ToolCallID = d.ToolCallID
		spec.Status = d.Status
		spec.Summary = d.Summary
		spec.Details = d.Details
	} else {
		spec.DeliveryKind = "spawned_report"
		spec.Status = "done"
		spec.Summary = parsedTitle
		spec.Title = parsedTitle
	}
	if spec.Summary == "" {
		spec.Summary = parsedTitle
	}
	if spec.Title == "" {
		spec.Title = parsedTitle
	}
	specs := cards.ExtractSpawnedReportSpecs(spec, rawBody)
	for i := range specs {
		if specs[i].SourceSession == "" {
			matchTitle := strings.TrimSpace(specs[i].Title)
			if matchTitle == "" {
				matchTitle = strings.TrimSpace(specs[i].Summary)
			}
			for _, sum := range a.app.Sessions {
				if matchTitle == "" || sum.SpawnOriginID() != sid {
					continue
				}
				matchedMeta := sum.SpawnedFromMeta != nil && strings.EqualFold(strings.TrimSpace(sum.SpawnedFromMeta.Name), matchTitle)
				matchedTitle := strings.EqualFold(strings.TrimSpace(sum.Title), matchTitle)
				if matchedMeta || matchedTitle {
					specs[i].SourceSession = sum.ID
					break
				}
			}
		}
	}
	ui.DynamicOn(ui.Current().Locale, func(loc string) {
		if len(specs) == 1 {
			cards.BuildDeliveryRow(a.app, effectiveCardsHost(a.host), locales.In(loc), specs[0])
			return
		}
		ui.Column().Key(spec.Key+"-multi").Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
			for _, sp := range specs {
				cards.BuildDeliveryRow(a.app, effectiveCardsHost(a.host), locales.In(loc), sp)
			}
		})
	})
}
func (a *view) buildToolCardReqFor(cp *pane.ChatPane, sid string, tc *state.ToolCallEntry, width float32) stateplugins.ToolCardReq {
	popout, windowID, newWebView := state.ResolveSessionWebViewTarget(a.app, cp)
	return stateplugins.ToolCardReq{
		PaneID: paneID(cp), SessionID: sid, CallID: tc.Id, ToolName: tc.Name,
		Input: tc.EffectiveInput(), Partial: tc.PartialInput, LiveOutput: tc.LiveOutput,
		Result: tc.Result, Details: tc.Details, Summary: tc.Summary, Status: tc.Status,
		Pending: tc.Pending, Done: tc.Done, IsError: tc.IsError, DurationMs: tc.DurationMs, StartedAt: tc.StartedAt,
		Width: width, Popout: popout, WindowID: windowID, NewWebView: newWebView,
	}
}
func (a *view) hasSpecialToolGroupMembers(cp *pane.ChatPane, sid string, members []state.ToolGroupMember, width float32) (hasPlugin, hasAnsweredBy bool) {
	for _, mb := range members {
		if mb.Call == nil {
			continue
		}
		hasAnsweredBy = hasAnsweredBy || strings.TrimSpace(mb.Call.AnsweredBy) != ""
		if !hasPlugin && a.matchToolCard(a.buildToolCardReqFor(cp, sid, mb.Call, width)) {
			hasPlugin = true
		}
	}
	return hasPlugin, hasAnsweredBy
}

// buildToolGroupOrPluginCardsFor 以静态快照渲染工具组或插件工具卡（供非虚拟列表测试或局部复用）。
func (a *view) buildToolGroupOrPluginCardsFor(view *state.SessionView, cp *pane.ChatPane, groupKey string, members []state.ToolGroupMember, tailLive bool, width float32) {
	a.buildToolGroupOrPluginCardsLiveFor(
		view,
		cp,
		groupKey,
		func() []state.ToolGroupMember { return members },
		func() bool { return tailLive },
		func() float32 { return width },
	)
}

// buildToolGroupOrPluginCardsLiveFor 优先将常规工具组直连 tools.BuildToolGroupForLive 以保持流式跨步动画零重建，
// 仅在命中插件工具卡片或协作 AnsweredBy 注脚时按段落派发插件卡与媒体预览条。
func (a *view) buildToolGroupOrPluginCardsLiveFor(
	view *state.SessionView,
	cp *pane.ChatPane,
	groupKey string,
	readMembers func() []state.ToolGroupMember,
	readTailLive func() bool,
	readWidth func() float32,
) {
	c, sid := ui.Current(), paneSessionID(cp, view)
	specialMemo := ui.NewMemo(func() bool {
		a.watchDomains(kit.DomainChat, kit.DomainPlugins)
		hp, ha := a.hasSpecialToolGroupMembers(cp, sid, readMembers(), readWidth())
		return hp || ha
	})
	ui.DynamicOn(specialMemo.Get, func(isSpecial bool) {
		if !isSpecial {
			chattools.BuildToolGroupForLive(a.app, a.host.Tools, view, cp, groupKey, readMembers, readTailLive)
			mediaSig := ui.NewMemo(func() string {
				a.watchDomains(kit.DomainChat)
				return cards.ToolMediaStripSignature(view, readMembers(), nil)
			})
			ui.DynamicOn(mediaSig.Get, func(sig string) {
				if sig != "" {
					cards.BuildToolMediaStripForGroup(a.app, a.host.Cards, view, cp, sid, groupKey, ui.Untrack(readMembers))
				}
			})
			return
		}
		specialSig := ui.NewMemo(func() uint64 {
			a.watchDomains(kit.DomainChat, kit.DomainPlugins)
			return a.specialToolGroupSig(cp, sid, view, readMembers(), readTailLive != nil && readTailLive(), readWidth())
		})
		ui.DynamicOn(specialSig.Get, func(uint64) {
			members, width := ui.Untrack(readMembers), ui.Untrack(readWidth)
			tailLive := readTailLive != nil && ui.Untrack(readTailLive)
			hasPlugin, _ := a.hasSpecialToolGroupMembers(cp, sid, members, width)
			ui.Column().Key(paneScopedKey(cp, "tgrp-collab-"+groupKey)).Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
				var pending, nonPluginMembers, pluginMembers []state.ToolGroupMember
				segIdx := 0
				flushPending := func(isTail bool) {
					if len(pending) == 0 {
						return
					}
					subKey := groupKey
					if hasPlugin || segIdx > 0 {
						subKey = fmt.Sprintf("%s-seg-%d", groupKey, segIdx)
					}
					segIdx++
					chattools.BuildToolGroupFor(a.app, a.host.Tools, view, cp, subKey, pending, isTail)
					for _, pmb := range pending {
						if pmb.Call != nil && strings.TrimSpace(pmb.Call.AnsweredBy) != "" {
							ui.DynamicOn(c.Locale, func(loc string) { cards.BuildAnsweredBy(locales.In(loc), pmb.Call.AnsweredBy) })
						}
					}
					pending = nil
				}
				for idx, mb := range members {
					if mb.Call != nil {
						req := a.buildToolCardReqFor(cp, sid, mb.Call, width)
						if a.matchToolCard(req) {
							flushPending(false)
							pluginMembers = append(pluginMembers, mb)
							singleMember := []state.ToolGroupMember{mb}
							fbKey := fmt.Sprintf("%s-fb-%d", groupKey, idx)
							req.BuildFallback = func() {
								chattools.BuildToolGroupFor(a.app, a.host.Tools, view, cp, fbKey, singleMember, false)
							}
							cardKey := fmt.Sprintf("tcard-%s-%d-%s", groupKey, idx, mb.Call.Id)
							ui.Column().Key(paneScopedKey(cp, cardKey)).Style(s.Width(s.Fill)).Children(func() {
								ui.DynamicOn(c.Locale, func(loc string) {
									cards.TryBuildPluginToolCard(effectiveCardsHost(a.host), locales.In(loc), req)
									if strings.TrimSpace(mb.Call.AnsweredBy) != "" {
										cards.BuildAnsweredBy(locales.In(loc), mb.Call.AnsweredBy)
									}
								})
							})
							continue
						}
					}
					pending = append(pending, mb)
					nonPluginMembers = append(nonPluginMembers, mb)
				}
				flushPending(tailLive)
				if len(nonPluginMembers) > 0 {
					cards.BuildToolMediaStripForGroupExcluding(a.app, a.host.Cards, view, cp, sid, groupKey, nonPluginMembers, pluginMembers)
				}
			})
		})
	})
}

// thinkingStillWriting 对齐旧 Plume turn-blocks.ts thinkingLive：推理还在写，后面什么都还没有。
func thinkingStillWriting(m *state.ChatMessage) bool {
	return !m.Done && strings.TrimSpace(m.Text) == "" && len(m.ToolCalls) == 0
}

// ensureFooterAfterAgentStatus 若状态胶囊紧前的回复/工具/思考行内嵌了 ShowActions 或 HasTail，
// 分别拆为紧跟胶囊下方的独立 ItemFooter 与 ItemTail，保证胶囊位于运行/思考状态行与操作栏正上方。
func ensureFooterAfterAgentStatus(items []state.TranscriptItem) []state.TranscriptItem {
	out := make([]state.TranscriptItem, 0, len(items)+2)
	for i := 0; i < len(items); {
		if items[i].Kind == state.ItemAgentStatus && len(out) > 0 {
			prev := &out[len(out)-1]
			var footer, tail state.TranscriptItem
			hasFooter := false
			hasTail := false
			if prev.Kind == state.ItemReply && prev.ShowActions && prev.Msg != nil {
				footer = state.TranscriptItem{
					Kind:        state.ItemFooter,
					Key:         fmt.Sprintf("footer-%d", prev.Msg.Id),
					TopGap:      6,
					Turn:        prev.Turn,
					RoundIdx:    prev.RoundIdx,
					UserSeq:     prev.UserSeq,
					IsLastRound: prev.IsLastRound,
					Msg:         prev.Msg,
					TurnStats:   prev.TurnStats,
				}
				prev.ShowActions = false
				prev.TurnStats = nil
				hasFooter = true
			}
			if detached, ok := detachEmbeddedTail(prev); ok {
				tail = detached
				hasTail = true
			}
			for i < len(items) && items[i].Kind == state.ItemAgentStatus {
				out = append(out, items[i])
				i++
			}
			if hasFooter {
				out = append(out, footer)
			}
			if hasTail {
				out = append(out, tail)
			}
			if i < len(items) && items[i].Kind == state.ItemTail && items[i].TopGap != tailDefaultTopGap {
				// 状态胶囊插在原独立等待行前时，尾槽不再紧跟用户消息，恢复紧凑 6pt 间距。
				normalized := items[i]
				normalized.TopGap = tailDefaultTopGap
				out = append(out, normalized)
				i++
			}
			continue
		}
		out = append(out, items[i])
		i++
	}
	return out
}

// spliceTranscriptBeforeTail 将单张末尾流式卡片插入消息流末尾并置于运行行（ItemTail）之前。
func spliceTranscriptBeforeTail(items []state.TranscriptItem, card state.TranscriptItem) []state.TranscriptItem {
	out := make([]state.TranscriptItem, 0, len(items)+2)
	out = append(out, items...)
	if len(out) > 0 {
		last := &out[len(out)-1]
		if last.Kind == state.ItemTail {
			tail := *last
			tail.TopGap = tailDefaultTopGap
			out[len(out)-1] = card
			return append(out, tail)
		}
		if tail, ok := detachEmbeddedTail(last); ok {
			return append(out, card, tail)
		}
	}
	return append(out, card)
}

// buildTranscriptWindowButtonFor 渲染消息流顶部「显示更早」与底部「显示后面」窗口翻页按钮。
func (a *view) buildTranscriptWindowButtonFor(cp *pane.ChatPane, vp *state.TranscriptViewport, it state.TranscriptItem, readSnap func() transcriptSnap, bumpWindow func()) {
	if vp == nil || it.WindowHiddenCount <= 0 {
		return
	}
	step := it.WindowStepCount
	if step <= 0 {
		step = kit.DefaultTranscriptWindowTurns
	}
	switch it.Kind {
	case state.ItemShowEarlier:
		labelFn := func() string { return locales.ChatShowEarlierRest(it.WindowHiddenCount) }
		if it.WindowHiddenCount > step {
			labelFn = func() string { return locales.ChatShowEarlier(step, it.WindowHiddenCount) }
		}
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center), s.Padding(0, 0, 4, 0)).Children(func() {
			action.Button(action.ButtonSpec{
				Key:      paneScopedKey(cp, "transcript-show-earlier"),
				Label:    labelFn,
				Icon:     icons.ChevronUp,
				IconSize: 14,
				Tone:     action.ToneGhost,
				Size:     action.SizeSM,
				OnClick: func() {
					sn := ui.Untrack(readSnap)
					if vp.Window.HasLater(sn.totalRounds) || vp.ListEl == nil || !vp.ListEl.AtEnd() {
						for _, row := range sn.items {
							if row.Kind != state.ItemShowEarlier && row.Kind != state.ItemShowLater && row.Kind != state.ItemSlack {
								vp.PendingAnchorKey = row.Key
								break
							}
						}
					}
					if len(sn.roundWeights) > 0 {
						vp.Window.EarlierWithStep(sn.roundWeights, step)
					} else {
						vp.Window.Earlier(sn.totalRounds)
					}
					vp.Returning = false
					if bumpWindow != nil {
						bumpWindow()
					}
				},
			})
		})
	case state.ItemShowLater:
		step = min(step, it.WindowHiddenCount)
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center), s.Padding(4, 0, 4, 0)).Children(func() {
			action.Button(action.ButtonSpec{
				Key:      paneScopedKey(cp, "transcript-show-later"),
				Label:    func() string { return locales.ChatShowLater(step) },
				Icon:     icons.ChevronDown,
				IconSize: 14,
				Tone:     action.ToneGhost,
				Size:     action.SizeSM,
				OnClick: func() {
					sn := ui.Untrack(readSnap)
					vp.Returning = false
					if vp.ListEl != nil {
						vp.ListEl.HoldPlace()
					}
					if len(sn.roundWeights) > 0 {
						vp.Window.LaterWithStep(sn.roundWeights, step)
					} else {
						vp.Window.Later(sn.totalRounds)
					}
					if bumpWindow != nil {
						bumpWindow()
					}
				},
			})
		})
	}
}
func (a *view) buildExternalTurnFooterFor(cp *pane.ChatPane, sid string, msgID int) {
	if a == nil || a.host.HasTurnFooter == nil || a.host.BuildTurnFooter == nil || !a.host.HasTurnFooter(sid) {
		return
	}
	ui.Row().Key(paneScopedKey(cp, fmt.Sprintf("ext-turn-footer-%d", msgID))).Style(s.Width(s.Fill), s.Padding(2, 0, 0, 0)).Children(func() {
		a.host.BuildTurnFooter(sid)
	})
}

func (a *view) buildConversationCardsFor(view *state.SessionView, cp *pane.ChatPane, width float32) {
	if cp != nil && cp.IsChild() && cp.Child.RenderTurnFooter != nil {
		cp.Child.RenderTurnFooter(width)
		return
	}
	if a == nil || a.host.BuildConversationCards == nil {
		return
	}
	sid := paneSessionID(cp, view)
	popout, windowID, newWebView := state.ResolveSessionWebViewTarget(a.app, cp)
	cardID := sid
	if cardID == "" && view != nil {
		cardID = view.UiKey()
	}
	ui.Column().Key(paneScopedKey(cp, "plugin-conv-cards-"+cardID)).Style(s.Width(s.Fill), s.Padding(8, 0, 6, 0)).Children(func() {
		a.host.BuildConversationCards(stateplugins.ConversationCardReq{
			SessionID:     sid,
			CardID:        cardID,
			Width:         width,
			Popout:        popout,
			WindowID:      windowID,
			NewWebView:    newWebView,
			BuildFallback: func() {},
		})
	})
}

// buildTranscriptAgentStatusFor 在对话流归属回合的独立稳定行渲染任务状态胶囊（优先消费 TaskProjection，未接入时回落插件状态槽）。
func (a *view) buildTranscriptAgentStatusFor(view *state.SessionView, cp *pane.ChatPane, it state.TranscriptItem, readSnap func() transcriptSnap) {
	if a == nil {
		return
	}
	rowKey := it.Key
	if a.host.TaskProjection != nil {
		ui.Column().Key(paneScopedKey(cp, "agent-status-row-"+rowKey)).Style(s.Width(s.Fill), s.Padding(2, 0, 4, 0)).Children(func() {
			a.buildTaskStatusCapsuleFor(view, cp, it, readSnap)
		})
		return
	}
	if a.host.BuildTranscriptStatus == nil {
		return
	}
	c := ui.Current()
	sid := paneSessionID(cp, view)
	cwd := a.paneCWD(cp, view)
	isChild := cp != nil && cp.IsChild()
	readTaskIDs := func() []string { return readSnap().statusGroups[rowKey] }
	ui.Column().Key(paneScopedKey(cp, "agent-status-row-"+rowKey)).Style(s.Width(s.Fill), s.Padding(2, 0, 4, 0)).Children(func() {
		ui.DynamicOn(c.Locale, func(loc string) {
			a.host.BuildTranscriptStatus(locales.In(loc), stateplugins.TranscriptStatusReq{
				PaneID: paneID(cp), SessionID: sid, CWD: cwd, IsChild: isChild,
				RoundIdx: it.RoundIdx, GroupKey: it.GroupKey, ReadTaskIDs: readTaskIDs,
			})
		})
	})
}

func watchStreamBootstrap(a *view, sv *state.SessionView, bump func()) {
	ui.Watch(func() [2]uint64 {
		a.watchDomains(kit.DomainChat)
		var h, n uint64
		for _, msg := range sv.Messages {
			if msg == nil || msg.Done {
				continue
			}
			ss, bits := msg.EnsureStream(), uint64(0)
			if strings.TrimSpace(ss.Text.Get()) != "" {
				bits |= 1
			}
			if ss.Thinking.Get() != "" {
				bits |= 2
			}
			if ss.Done.Get() {
				bits |= 4
			}
			h, n = kit.FnvMixUint64(h, uint64(msg.Id)<<4|bits), n+1
		}
		return [2]uint64{h, n}
	}, func(_, _ [2]uint64) { bump() })
}

// buildMemoryUpdateHintBanner 在最近被后台整理进项目记忆的顶层会话顶部渲染可一键预览、可关闭的轻提示条。
func (a *view) buildMemoryUpdateHintBanner(cp *pane.ChatPane, readMsgs func() locales.Messages) {
	if cp != nil && cp.IsChild() {
		return
	}
	type memHintSnap struct {
		sid, summaryPath, fileName string
		ok                         bool
	}
	hintMemo := ui.NewMemo(func() memHintSnap {
		a.watchDomains(kit.DomainChat, kit.DomainPlugins)
		sid := paneSessionID(cp, a.app.CurrentView())
		if sid == "" {
			return memHintSnap{}
		}
		hint, ok := a.app.AgentRuntime.MemoryPreview.SessionHint(sid)
		return memHintSnap{sid: sid, summaryPath: hint.SummaryPath, fileName: hint.FileName, ok: ok}
	})
	ui.Show(func() bool { return hintMemo.Get().ok }, func() {
		pal := theme.Reader()
		ui.Box().Key(paneScopedKey(cp, "memory-updated-banner")).Style(
			s.Width(s.Fill),
			s.Padding(8, 16, 0, 16),
			theme.MotionAttr(motion.CollapseSpec()),
		).Children(func() {
			feedback.NoticeBar(feedback.NoticeBarSpec{
				Key:     paneScopedKey(cp, "memory-updated-notice"),
				Tone:    feedback.NoticeInfo,
				Icon:    icons.Brain,
				Compact: true,
				Text: func() string {
					sn := hintMemo.Get()
					return readMsgs().MemoryUpdatedBanner(sn.fileName)
				},
				Actions: func() {
					curP := pal.Peek()
					ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space4), s.NoShrink(true)).Children(func() {
						if a.host.OpenMemoryPreview != nil {
							action.Button(action.ButtonSpec{
								Key:   paneScopedKey(cp, "memory-updated-view"),
								Label: func() string { return readMsgs().MemoryUpdatedViewAction() },
								Tone:  action.ToneSecondary,
								Size:  action.SizeSM,
								OnClick: func() {
									sn := hintMemo.Peek()
									if sn.ok && a.host.OpenMemoryPreview != nil {
										a.host.OpenMemoryPreview(sn.summaryPath, sn.fileName)
									}
								},
							})
						}
						action.IconButton(action.IconSpec{
							Key:      paneScopedKey(cp, "memory-updated-dismiss"),
							Icon:     icons.Close,
							Label:    func() string { return readMsgs().CommonDismissToast() },
							Size:     24,
							IconSize: 12,
							Radius:   curP.RSM,
							OnClick: func() {
								sn := hintMemo.Peek()
								if sn.sid != "" {
									a.app.AgentRuntime.MemoryPreview.DismissSessionHint(sn.sid)
									a.app.Signals.Notify(kit.DomainChat, kit.DomainPlugins)
								}
							},
						})
					})
				},
			})
		})
	})
}
