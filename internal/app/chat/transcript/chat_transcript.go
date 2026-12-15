// chat_transcript.go 负责面向指定 ChatPane 的虚拟化对话流列表渲染、浮层键隔离与子会话布局裁剪。
package transcript

import (
	"fmt"
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	chatmd "plume/internal/app/chat/markdown"
	chatrun "plume/internal/app/chat/running"
	"plume/internal/app/chat/transcript/cards"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/theme"
)

type transcriptColMetrics struct{ padLeft, padRight, bubbleMaxW float32 }

type transcriptRowCtx struct {
	view              *state.SessionView
	cp                *pane.ChatPane
	vp                *state.TranscriptViewport
	mdOpts            *markdown.Options
	readSnap          func() transcriptSnap
	readCols          func() transcriptColMetrics
	readHoveredTurn   func() int
	readFollow        func() bool
	lastReplyRevealed *ui.Signal[bool]
	initialMsgIDs     map[int]bool
	arriveTracker     *anim.UserBubbleArriveTracker
	tailHandoff       *chatrun.HandoffState
	chipCopyMap       map[ui.Element]map[int]string
	bumpWindow        func()
}

func (a *view) buildTranscriptMarkdownOpts(cp *pane.ChatPane, pal ui.Reader[theme.Palette], cwd string, initRed bool) *markdown.Options {
	mdOpts := a.markdownOptionsForPane(cp, pal.Peek(), cwd, 0, chatmd.KindReply)
	revealFade := anim.PaceFade
	if initRed {
		revealFade = -1
	}
	mdOpts.Reveal = &markdown.Reveal{
		Unit:         markdown.ByCharacter,
		Fade:         revealFade,
		Phrase:       32 * time.Millisecond,
		Rush:         120 * time.Millisecond,
		Direct:       true,
		CompleteTail: true,
		StreamEffect: func() markdown.StreamTextConfig {
			if a.prefs == nil {
				return markdown.DefaultStreamTextConfig()
			}
			return a.prefs.ResolvedStreamText()
		},
	}
	syncPaneMarkdownOptions(&cp.EnsureComposer().Md, mdOpts)
	return mdOpts
}

func (a *view) bindTranscriptScrollAndMenu(
	c *ui.Context, view *state.SessionView, cp *pane.ChatPane, vp *state.TranscriptViewport,
	wrap, selectHost ui.Element, listEl *ui.ListElement[state.TranscriptItem, string], scrollSt *ui.ScrollState,
	snapMemo *ui.Memo[transcriptSnap], resizeAnchor *anim.ResizeScrollAnchor,
	userDragging, followReleasedSig *ui.Signal[bool], focusedFrom *ui.Signal[string], quoteTick *ui.Signal[uint64],
	chipCopyMap map[ui.Element]map[int]string, readRed func() bool, readMsgs func() locales.Messages,
	bumpWindow func(), stopHoldTimer func(), setHoldTimer func(time.Duration),
	setFollowAnim func(ui.Animation), sid, sessionKey string, bottomInset func() float32,
) {
	bindTranscriptHoldGuard(c, vp, listEl, readRed, bumpWindow, stopHoldTimer, setHoldTimer)
	followReleaseGen := uint64(0)
	ui.WatchFunc(snapMemo.Get, func(sn, _ transcriptSnap) {
		if sn.holding {
			stopHoldTimer()
			if rem := vp.HoldUntil.Sub(c.Now()); rem > 0 {
				setHoldTimer(rem)
			}
		}
		if !vp.PendingScrollToEnd && (sn.holding || sn.slack > 0 || sn.hasLater) {
			listEl.HoldPlace()
		}
		if vp.PendingScrollToEnd {
			kit.SetSignalIfChanged(followReleasedSig, false)
		}
		applyTranscriptWindowPendingScroll(vp, sn.items, func() uint64 { return followReleaseGen })
		a.syncVisiblePluginCardsForSnap(cp, sid, view, listEl, sn.items)
	}, nil)
	listEl.DrawOver(func(_ *ui.Painter, r ui.Rect) { vp.SelQuote.ListRect = r }).ObserveInput(func(ev ui.InputEvent) {
		if vp.SelQuote.ObserveListInput(ev, scrollSt.Y()) {
			quoteTick.Set(quoteTick.Peek() + 1)
		}
	})
	kit.AttachFollowListPhysics(paneScopedKey(cp, "transcript-thumb-"+sessionKey), wrap, listEl.Element, scrollSt, userDragging, 6, bottomInset, resizeAnchor.ClearLock, func() {
		resizeAnchor.ClearLock()
		followReleaseGen++
		vp.PendingScrollToEnd = false
		kit.SetSignalIfChanged(followReleasedSig, true)
		listEl.ScrollTo(-1, 0)
		listEl.HoldPlace()
		if vp.Returning {
			vp.Returning = false
			bumpWindow()
		}
	})
	selectHost.CopyData(func(parts []ui.SelectedText) transfer.Data {
		return display.CopyDataForSelection(parts, chipCopyMap)
	}).ContextMenu(func(menu *ui.Menu) {
		if selQuote := display.FormatSelectedTexts(selectHost.SelectedTexts(), chipCopyMap); selQuote != "" {
			menu.Item(ui.Untrack(readMsgs).ChatQuoteToComposer()).OnClick(func() {
				a.addQuoteForPane(cp, selQuote, focusedFrom.Peek())
				vp.SelQuote.Dismiss()
				quoteTick.Set(quoteTick.Peek() + 1)
			})
			menu.Separator()
		}
		menu.EditItems()
	})
	ui.Watch(func() [3]float32 { return [3]float32{scrollSt.Y(), scrollSt.MaxY(), boolFloat(scrollSt.Scrolling())} }, func(cur, prev [3]float32) {
		if userDragging.Peek() {
			listEl.HoldPlace()
			return
		}
		if cur[2] != 0 {
			resizeAnchor.ClearLock()
		}
		dist := cur[1] - cur[0]
		if !vp.Returning && cur[2] == 0 && cur[0] == prev[0] && dist > 1 && !ui.Untrack(listEl.AtEnd) {
			vp.WindowLeftBottom = vp.WindowLeftBottom || dist > listEl.Bounds().H
			if vp.Slack > 0 && !c.Now().Before(vp.SlackHoldUntil) {
				c.Post(bumpWindow)
			}
			return
		}
		now, sn, wasRet := c.Now(), ui.Untrack(snapMemo.Get), vp.Returning
		a.syncReturnToBottom(vp, now)
		if wasRet && !vp.Returning {
			c.Post(bumpWindow)
		}
		if now.Before(vp.HoldUntil) || vp.Slack > 0 || sn.hasLater {
			listEl.HoldPlace()
			if !now.Before(vp.SlackHoldUntil) && vp.Slack > 0 && dist > 0.5 {
				c.Post(bumpWindow)
			}
		}
		if followReleasedSig.Peek() && !sn.holding && sn.slack == 0 && !sn.hasLater && dist <= 0.5 && cur[0] >= prev[0] && ui.Untrack(listEl.AtEnd) {
			followReleasedSig.Set(false)
		}
		if !ui.Untrack(readRed) && !sn.holding && sn.slack == 0 && !sn.hasLater && !followReleasedSig.Peek() && (dist <= 0.5 || ui.Untrack(listEl.AtEnd)) {
			if animPtr := updateSessionFollowAnimation(vp, now); animPtr != nil {
				setFollowAnim(*animPtr)
			}
		}
		if !sn.hasLater && (listEl.AtEnd() || dist <= 8) {
			vp.UnreadWhileAway = 0
		}
		if syncTranscriptWindowTrim(vp, sn.items, sn.startRound, sn.endRound, sn.totalRounds, sn.roundWeights, listEl.Bounds().H, dist, sn.holding) {
			c.Post(bumpWindow)
		}
	})
}

func (a *view) buildTranscriptFloatEnvCard(view *state.SessionView, cp *pane.ChatPane, floatingComposer bool, dockHSig, listW *ui.Signal[float32]) {
	envState := a.envCardStateFor(cp)
	ui.Box().Key(paneScopedKey(cp, "transcript-float-cards")).Style(
		s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0),
		floatingDockBottom(floatingComposer, dockHSig, 0, 0), s.ZIndex(25),
	).PassThrough(true).Children(func() {
		ui.DynamicOn(func() [3]bool {
			a.watchDomains(kit.DomainLayout, kit.DomainOverlays)
			if envState != nil {
				_ = envState.Version()
			}
			ap := a.activePane()
			owns := envState != nil && (cp.IsPopout() || !a.composer.Panes.IsSplit() || ap == nil || ap.ID == cp.ID)
			return [3]bool{owns, owns && envState.DockedActive, owns && envState.OverlayOpen}
		}, func(st [3]bool) {
			if st[1] {
				return
			}
			curWin := a.currentWindow()
			prev := curWin.RenderPane
			curWin.RenderPane = cp
			if st[0] && a.host.BuildEnvironmentCard != nil {
				w := a.paneInitialWidth(cp, 0)
				if w <= 0 {
					w = listW.Peek()
				}
				a.host.BuildEnvironmentCard(view, w)
			}
			curWin.RenderPane = prev
		})
	})
}

func (a *view) buildTranscriptForWithDock(view *state.SessionView, cp *pane.ChatPane, readDockW func() float32, floatingComposer bool) {
	if cp == nil {
		if cp = a.activePane(); cp == nil {
			cp = pane.NewChatPane(pane.PrimaryID, pane.ModeFull)
		}
	}
	c := ui.Current()
	pal := theme.Reader()
	inScope := theme.CaptureScope()
	isChild := cp.Mode == pane.ModeChild

	readRed := a.reducedReader(pal)
	readMsgs := localeMsgsReader(c)
	sid := paneSessionID(cp, view)
	sessionKey := view.UiKey()
	initRed := ui.Untrack(readRed)

	maxWMemo := ui.NewMemo(func() float32 {
		a.watchDomains(kit.DomainSettings, kit.DomainLayout)
		return a.chatMaxWidth()
	})
	mdOpts := a.buildTranscriptMarkdownOpts(cp, pal, a.paneCWD(cp, view), initRed)
	vp := a.transcriptViewportFor(cp, view)
	scrollSt := kit.EnsureScroll(&vp.ScrollState)
	vpTick := ui.NewSignal[uint64](0)
	quoteTick := ui.NewSignal[uint64](0)
	bumpWindow := func() { vpTick.Set(vpTick.Peek() + 1) }
	hoveredTurn := ui.NewSignal(-1)
	lastReplyRevealed := ui.NewSignal(true)
	focusedFrom := ui.NewSignal("assistant")
	focusedRowRect := ui.NewSignal(ui.Rect{})
	slackMeasured := float32(0)

	var holdCancel func()
	stopHoldTimer := func() {
		if holdCancel != nil {
			holdCancel()
			holdCancel = nil
		}
	}
	setHoldTimer := func(rem time.Duration) {
		holdCancel = c.After(rem, func() {
			holdCancel = nil
			bumpWindow()
		})
	}
	ui.OnCleanup(stopHoldTimer)

	a.agentRuntime.Workflow.EnsureInit()
	planKey := sid
	if planKey == "" && view != nil {
		if view.Id != "" {
			planKey = view.Id
		} else {
			planKey = view.UiKey()
		}
	}
	planSig := a.agentRuntime.Workflow.Plans.SessionSignal(planKey)
	var taskGroupCache *TaskCapsuleGroupCache
	var taskProjVerSig *ui.Signal[uint64]
	if !isChild && a.host.TaskProjection != nil {
		taskGroupCache = &TaskCapsuleGroupCache{}
		taskProjVerSig = mountTaskProjectionSignal(c, a.host.TaskProjection, sid)
	}
	snapMemo := ui.NewMemoFunc(func() transcriptSnap {
		a.watchDomains(kit.DomainChat, kit.DomainSettings, kit.DomainOverlays, kit.DomainPlugins)
		_, _ = vpTick.Get(), planSig.Get()
		if taskProjVerSig != nil {
			_ = taskProjVerSig.Get()
		}
		return a.computeTranscriptSnapWithCache(view, cp, vp, scrollSt, sid, sessionKey, isChild, c.Now(), slackMeasured, taskGroupCache)
	}, nil)
	watchStreamBootstrap(a, view, bumpWindow)
	listW := ui.NewSignal(a.paneInitialWidth(cp, c.Size().Peek().Width))
	stageWSig := cp.EnsureStageW()
	dockHSig := cp.EnsureComposerDockH()
	effDockH := smoothDockHeight(cp, floatingComposer, readRed)
	initEff := ui.Untrack(effDockH.Get)
	if cp.EffDockHSig == nil {
		cp.EffDockHSig = ui.NewSignal(initEff)
	}
	firstEffWatch := true
	ui.Watch(effDockH.Get, func(v, _ float32) {
		if firstEffWatch {
			firstEffWatch = false
			if v-cp.EnsureEffDockH().Peek() > 0.5 || cp.EnsureEffDockH().Peek()-v > 0.5 {
				c.Post(func() { cp.SetEffDockH(ui.Untrack(effDockH.Get)) })
			}
			return
		}
		cp.SetEffDockH(v)
	})
	colMetrics := ui.NewMemo(func() transcriptColMetrics {
		a.watchDomains(kit.DomainLayout, kit.DomainPanel)
		_ = stageWSig.Get()
		w := a.paneInitialWidth(cp, 0)
		if w <= 0 {
			w = listW.Get()
		}
		pl, pr, bw := kit.ComputeTranscriptColumnMetrics(w, safeDockWidth(readDockW), maxWMemo.Get(), isChild)
		return transcriptColMetrics{pl, pr, bw}
	})
	wrap := ui.Box().Key(paneScopedKey(cp, "transcript-wrap")).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
	initialMsgIDs := make(map[int]bool, len(view.Messages))
	seenToolGroups := make(map[string]bool)
	for gk := range ui.Untrack(snapMemo.Get).groups {
		seenToolGroups[gk] = true
	}
	mountedAtInit := true
	c.Post(func() { mountedAtInit = false })
	wrapSize := wrap.Size()
	arriveTracker := anim.NewUserBubbleArriveTracker()
	tailHandoff := chatrun.NewHandoffState()
	chipCopyMap := map[ui.Element]map[int]string{}
	for _, msg := range view.Messages {
		if msg != nil {
			initialMsgIDs[msg.Id] = true
		}
	}
	wrap.Children(func() {
		sessionHost := ui.Box().Key(paneScopedKey(cp, "transcript-session-"+sessionKey)).Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip))
		sessionHost.Children(func() {
			var listEl *ui.ListElement[state.TranscriptItem, string]
			followReleasedSig := ui.NewSignal(false)
			resizeAnchor := anim.NewResizeScrollAnchor()
			userDragging := ui.NewSignal(false)
			overflowMemo := ui.NewMemo(func() bool { return scrollSt.MaxY() > 1 })
			followMemo := ui.NewMemo(func() bool {
				return !userDragging.Get() && !followReleasedSig.Get() && (listEl == nil || listEl.AtEnd() || !overflowMemo.Get())
			})
			rowCtx := &transcriptRowCtx{
				view: view, cp: cp, vp: vp, mdOpts: mdOpts, readSnap: snapMemo.Get, readCols: colMetrics.Get,
				readHoveredTurn: hoveredTurn.Get, readFollow: followMemo.Get, lastReplyRevealed: lastReplyRevealed,
				initialMsgIDs: initialMsgIDs, arriveTracker: arriveTracker, tailHandoff: tailHandoff, chipCopyMap: chipCopyMap, bumpWindow: bumpWindow,
			}
			selectHost := ui.Box().Key(paneScopedKey(cp, "transcript-sel-"+sessionKey)).Style(s.Width(s.Fill), s.Height(s.Fill)).Selectable()
			listItemsMemo := ui.NewMemoFunc(func() []state.TranscriptItem { return snapMemo.Get().listItems }, transcriptItemsEqual)
			selectHost.Children(func() {
				listEl = ui.List(listItemsMemo.Get, func(it state.TranscriptItem) string { return it.Key }, func(it state.TranscriptItem, r ui.ListRow) {
					resizeAnchor.TrackRow(r.Index, r.Element())
					if it.Kind == state.ItemSlack {
						slackBox := ui.Box().Style(s.Width(s.Fill), s.Height(func() s.Length { return s.Px(snapMemo.Get().slack) }))
						slackSz := slackBox.Size()
						ui.Watch(func() float32 { return slackSz.Get().Height }, func(h, _ float32) {
							slackMeasured = h
						})
						return
					}
					topGap, rowTopGap, enterToolGroup := it.TopGap, it.TopGap, false
					if it.Kind == state.ItemReply && it.ReplyDoc != nil && it.ReplyChunkIdx > 0 {
						var mdTheme *markdown.Theme
						if mdOpts.Theme != nil {
							mdTheme = ui.Untrack(mdOpts.Theme)
						}
						topGap = it.ReplyDoc.ChunkTopGap(it.ReplyChunkIdx, mdTheme)
						rowTopGap = topGap
					} else if it.Kind == state.ItemToolGroup {
						firstSeen := !seenToolGroups[it.GroupKey]
						seenToolGroups[it.GroupKey] = true
						// 因为 ui.List 虚拟化在滚动离开 overscan 后会卸载再重建行，
						// 所以仅对首次在流式跟底期间出现的新活跃工具组播放一次入场缓释，避免滚回底端重播触发 FollowEnd 慢滑。
						if firstSeen && !mountedAtInit && !ui.Untrack(readRed) && view.Cancel != nil && ui.Untrack(followMemo.Get) && ui.Untrack(snapMemo.Get).groups[it.GroupKey].tailLive {
							enterToolGroup, rowTopGap = true, 0
						}
					}
					rowEl := ui.Row().Style(
						s.Width(s.Fill), s.Justify(s.Center),
						s.Padding(func() s.Edges {
							cm := colMetrics.Get()
							return s.Pad(rowTopGap, cm.padRight, 0, cm.padLeft)
						}),
					)
					bindTranscriptRowFocusHover(rowEl, it, hoveredTurn, focusedFrom, focusedRowRect)
					rowEl.Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MaxWidth(func() s.Length { return s.Px(maxWMemo.Get()) })).Children(func() {
							inScope(func() { a.renderTranscriptRow(rowCtx, it, topGap, enterToolGroup) })
						})
					})
				}).RowStyle(s.Of(s.Radius(0), s.Padding(0))).Overscan(2).FollowEnd().OnWidth(func(w float32) {
					if w > 0 {
						resizeAnchor.OnWidth(w)
						kit.SetSignalIfChanged(listW, w)
					}
				}).Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(func() s.Edges {
					inset := transcriptBottomPadding(floatingComposer, effDockH.Get(), dockHSig.Get(), wrapSize.Get().Height)
					return s.Pad(20, 0, inset, 0)
				}))
			})
			listEl.HoldRow(func() (int, float32, bool) {
				return resizeAnchor.Resolve(
					listEl.Bounds,
					listEl.Visible,
					func() float32 { return ui.Untrack(scrollSt.Y) },
					func() bool { return !listEl.AtEnd() && !vp.Returning },
				)
			})
			prevY, prevMaxY := ui.Untrack(scrollSt.Y), ui.Untrack(scrollSt.MaxY)
			listEl.TrackScroll(scrollSt).Scrollbars(false)
			if vp.PendingScrollToEnd {
				listEl.ScrollToEnd()
			} else if prevMaxY > 1 && prevMaxY-prevY > 8 && !vp.Returning {
				listEl.HoldPlace()
				if prevY > 0 {
					listEl.Element.ScrollTo(0, prevY)
				}
			}
			var lastFollow *ui.Animation
			setFollowAnim := func(an ui.Animation) {
				if ui.Untrack(scrollSt.MaxY)-ui.Untrack(scrollSt.Y) > 0.5 && !shouldEscalateFollowAnim(lastFollow, an) {
					return
				}
				if lastFollow == nil || kit.ShouldUpdateFollowAnim(true, *lastFollow, an) {
					listEl.FollowAnimation(an)
					lastFollow = &an
				}
			}
			if !initRed {
				setFollowAnim(ui.Animation{Spring: ui.SpringOptions{Duration: 180 * time.Millisecond}})
			}
			vp.ListEl = listEl
			ui.OnCleanup(func() {
				if vp.ListEl == listEl {
					vp.ListEl = nil
					vp.OnHold = nil
				}
			})
			a.bindTranscriptScrollAndMenu(
				c, view, cp, vp, wrap, selectHost, listEl, scrollSt, snapMemo, resizeAnchor,
				userDragging, followReleasedSig, focusedFrom, quoteTick, chipCopyMap, readRed, readMsgs,
				bumpWindow, stopHoldTimer, setHoldTimer, setFollowAnim, sid, sessionKey,
				func() float32 { return transcriptScrollbarBottomInset(floatingComposer, dockHSig.Get()) },
			)
			watchTranscriptDockGrowth(effDockH, listEl, scrollSt, func() bool {
				return followReleasedSig.Peek() || vp.Returning || userDragging.Peek() || c.Now().Before(vp.HoldUntil) || vp.Slack > 0 || ui.Untrack(snapMemo.Get).hasLater
			})
			buildTranscriptEdgeFades(paneScopedKey(cp, "transcript"), listEl, scrollSt, floatingComposer, dockHSig)
			a.buildSelectionQuoteHostFor(view, cp, selectHost, listEl, scrollSt, focusedRowRect, focusedFrom, quoteTick, chipCopyMap, pal)
			a.buildQuestionNavFor(view, cp, snapMemo.Get, listW.Get, scrollSt, bumpWindow,
				func() float32 { return transcriptScrollbarBottomInset(floatingComposer, dockHSig.Get()) + 2 })
			bottom := floatingDockBottom(floatingComposer, dockHSig, 12, 16)
			a.buildBackToLatestButton(cp, vp, listEl, scrollSt, snapMemo.Get, bumpWindow, readRed, readMsgs, pal, readDockW, bottom)
			if !isChild {
				a.buildTranscriptFloatEnvCard(view, cp, floatingComposer, dockHSig, listW)
			}
		})
	})
}

func (a *view) renderTranscriptRow(rc *transcriptRowCtx, it state.TranscriptItem, topGap float32, enterToolGroup bool) {
	view := rc.view
	cp := rc.cp
	vp := rc.vp
	mdOpts := rc.mdOpts
	readSnap := rc.readSnap
	readCols := rc.readCols
	readHoveredTurn := rc.readHoveredTurn
	readFollow := rc.readFollow
	lastReplyRevealed := rc.lastReplyRevealed
	freshMount := it.Msg != nil && rc.initialMsgIDs[it.Msg.Id]
	arriveTracker := rc.arriveTracker
	chipCopyMap := rc.chipCopyMap
	bumpWindow := rc.bumpWindow

	rowKey := it.Key
	readBubbleW := func() float32 { return readCols().bubbleMaxW }
	buildTail := func(handoff *chatrun.HandoffState) {
		a.buildTranscriptTailLiveWithHandoffFor(
			view,
			cp,
			func() []*state.ChatMessage { return readSnap().tail.turnMsgs },
			func() *state.ChatMessage { return readSnap().tail.lastReply },
			func() bool { return readSnap().tail.running },
			lastReplyRevealed.Get,
			handoff,
		)
	}
	if it.Kind == state.ItemThinking || it.Kind == state.ItemToolGroup || it.Kind == state.ItemRetry {
		rc.tailHandoff.Clear()
	}
	switch it.Kind {
	case state.ItemShowEarlier, state.ItemShowLater:
		a.buildTranscriptWindowButtonFor(cp, vp, it, readSnap, bumpWindow)
	case state.ItemUser:
		if it.ShowTimeSep && !isChildFirstUserMsg(view, cp, it.Msg) {
			a.buildConversationTime(it.Msg.CreatedAt, kit.WallNow(ui.Current()))
		}
		if it.Msg != nil && it.Msg.Peer != nil {
			a.buildPeerLetterMessageFor(cp, it.Msg)
		} else if it.Msg != nil && (it.Msg.Delivery != nil || cards.IsSpawnedReportDelivery(it.Msg)) && !isRelayUserBubble(it.Msg) {
			a.buildDeliveryMessageFor(view, cp, it.Msg, ui.Untrack(readBubbleW))
		} else if isChildFirstUserMsg(view, cp, it.Msg) && cp.Child.RenderFirstUserMsg(it.Msg.SpokenText(), it.Msg.Id, ui.Untrack(readBubbleW)) {
		} else {
			a.buildUserBubbleFor(
				view,
				cp,
				it.Msg,
				func() bool { return snapItemIsLastUser(readSnap(), rowKey) },
				func() bool { return readSnap().tail.running },
				freshMount,
				arriveTracker,
				readBubbleW,
				chipCopyMap,
			)
		}
	case state.ItemThinking:
		a.buildThinkingBlockLiveFor(view, cp, it.Msg, func() bool { return snapItemThinkingLive(readSnap(), rowKey) })
	case state.ItemToolGroup:
		gk := it.GroupKey
		drawGroup := func() {
			a.buildToolGroupOrPluginCardsLiveFor(
				view,
				cp,
				gk,
				func() []state.ToolGroupMember { return readSnap().groups[gk].members },
				func() bool { return readSnap().groups[gk].tailLive },
				readBubbleW,
			)
		}
		if enterToolGroup {
			reduced := ui.Untrack(a.reducedReader(theme.Reader()))
			display.RevealEntrance(
				paneScopedKey(cp, "tgrp-enter-"+gk),
				true,
				reduced,
				func() {
					col := ui.Column().Style(s.Width(s.Fill), s.Padding(topGap, 0, 0, 0))
					anim.AnimateArrivalFade(col, anim.PlumeDurationSlow, anim.EasePlumeOut, reduced)
					col.Children(drawGroup)
				},
			)
		} else {
			drawGroup()
		}
	case state.ItemCompaction:
		a.buildCompactionRowFor(cp, it.Compaction)
	case state.ItemModelSwitch:
		a.buildModelSwitchRowFor(cp, it.Key, it.FromModel, it.ToModel)
	case state.ItemRetry:
		a.buildRetryRowFor(view, cp, it.Msg)
	case state.ItemReply:
		if it.Msg != nil && it.ReplyChunkIdx == 0 && it.Msg.Peer != nil {
			a.buildPeerLetterMessageFor(cp, it.Msg)
		} else if it.Msg != nil && it.ReplyChunkIdx == 0 && it.Msg.Delivery != nil {
			a.buildDeliveryMessageFor(view, cp, it.Msg, ui.Untrack(readBubbleW))
		} else if it.ReplyDoc != nil {
			turn := it.Turn
			a.buildReplyChunkSegmentFor(view, cp, mdOpts, it.Msg, it.ReplyDoc, it.ReplyChunkIdx, rowKey, readSnap, func() bool { return readHoveredTurn() == turn })
		} else {
			handoff := rc.consumeReplyHandoff(it.Msg, rowKey)
			onReveal := makeReplyRevealCallback(readSnap, rowKey, it.Msg, lastReplyRevealed)
			a.buildReplySegmentWithHandoffFor(view, cp, mdOpts, it.Msg, 0, false, false, nil, false, readSnap, readFollow, onReveal, handoff)
		}
	case state.ItemFooter:
		if !isChildSuppressedReply(view, cp, it.Msg) {
			turn, footerHovered := it.Turn, ui.NewSignal(false)
			footer := ui.Column().Key(paneScopedKey(cp, fmt.Sprintf("footer-wrap-%d", it.Msg.Id))).Style(s.Width(s.Fill)).OnHover(footerHovered.Set)
			footer.Children(func() {
				ui.DynamicOn(func() replyActionSig { return replyActionSigOf(snapReplyMeta(readSnap(), rowKey)) }, func(_ replyActionSig) {
					rm := ui.Untrack(func() replyRowMeta { return snapReplyMeta(readSnap(), rowKey) })
					a.buildReplyActionsFor(view, cp, it.Msg, footer, footerHovered.Get, rm.userSeq, rm.isLastRound, func() bool { return readHoveredTurn() == turn }, rm.stats, rm.running)
				})
			})
		}
	case state.ItemDelivery:
		a.buildDeliveryCard(view, it.Key, it.TurnMessages)
	case state.ItemTodoCard:
		ui.Column().Key(paneScopedKey(cp, "unified-plan-wrap-"+view.UiKey())).Style(
			s.Width(s.Fill),
			s.Padding(10, 0, 6, 0),
		).Children(func() {
			a.buildTranscriptTodoCard(view)
		})
	case state.ItemConversationCard:
		a.buildConversationCardsFor(view, cp, ui.Untrack(readBubbleW))
	case state.ItemTail:
		var handoff *chatrun.HandoffState
		if it.TopGap == tailAfterUserTopGap {
			handoff = rc.tailHandoff
		}
		buildTail(handoff)
	case state.ItemAgentStatus:
		a.buildTranscriptAgentStatusFor(view, cp, it, readSnap)
	}
	ui.Show(func() bool { return snapItemHasTail(readSnap(), rowKey) }, func() {
		ui.Column().Key(paneScopedKey(cp, "embedded-tail")).Style(s.Width(s.Fill), s.Padding(6, 0, 0, 0)).Children(func() { buildTail(nil) })
	})
}

// 用 GPU 渐变代替整层遮罩；输入框下方补实底，避免消息从圆角底缝漏出。
func buildTranscriptEdgeFades(keyPrefix string, list *ui.ListElement[state.TranscriptItem, string], scroll *ui.ScrollState, floating bool, dock *ui.Signal[float32]) {
	pal := theme.Reader()
	topHeight := ui.NewMemo(func() float32 {
		offset := scroll.Y()
		if offset <= 0.5 {
			return 0
		}
		return float32(math.Round(float64(min(20, offset))))
	})
	ui.Show(func() bool { return topHeight.Get() > 0.5 }, func() {
		topBox := ui.Box().Key(keyPrefix+"-edge-fade-top").Style(
			s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.ZIndex(10),
			s.Height(func() s.Length { return s.Px(topHeight.Get()) }),
		).IgnoreInput(true)
		topBox.Draw(func(painter *ui.Painter, rect ui.Rect) {
			painter.FillGradient(rect, anim.PlumeEdgeFadeGradient(pal.Peek().Shell, 180), 0)
		})
		theme.RepaintOn(topBox, pal)
	})

	type bottomEdge struct{ fade, solid float32 }
	bottom := ui.NewMemo(func() bottomEdge {
		distance := max(0, scroll.MaxY()-scroll.Y())
		away := !list.AtEnd() && distance > 1
		var edge bottomEdge
		if floating && dock.Get() > 24 {
			edge.solid = float32(math.Round(float64(dock.Get() - 6)))
			edge.fade = 12
			if away {
				edge.fade = float32(math.Round(float64(min(72, 24+distance*0.75))))
			}
		} else if away {
			edge.fade = float32(math.Round(float64(min(26, distance))))
		}
		return edge
	})
	bottomHeight := func() float32 {
		edge := bottom.Get()
		return edge.fade + edge.solid
	}
	ui.Show(func() bool { return bottomHeight() > 0.5 }, func() {
		bottomBox := ui.Box().Key(keyPrefix+"-edge-fade-bot").Style(
			s.Position(s.Absolute), s.Bottom(0), s.Left(0), s.Right(0), s.ZIndex(10),
			s.Height(func() s.Length { return s.Px(bottomHeight()) }),
		).IgnoreInput(true)
		bottomBox.Draw(func(painter *ui.Painter, rect ui.Rect) {
			shell := pal.Peek().Shell
			fadeHeight := min(rect.H, bottom.Peek().fade)
			if fadeHeight > 0.5 {
				painter.FillGradient(ui.Rect{X: rect.X, Y: rect.Y, W: rect.W, H: fadeHeight}, anim.PlumeEdgeFadeGradient(shell, 0), 0)
			}
			if solidHeight := rect.H - fadeHeight; solidHeight > 0.5 {
				painter.Fill(ui.Rect{X: rect.X, Y: rect.Y + fadeHeight, W: rect.W, H: solidHeight}, shell, 0)
			}
		})
		ui.Watch(bottom.Get, func(_, _ bottomEdge) { bottomBox.Repaint() })
		theme.RepaintOn(bottomBox, pal)
	})
}
