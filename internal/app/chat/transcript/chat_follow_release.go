// chat_follow_release.go 协调流式回复增长、悬浮输入区占高与列表跟底，避免内容和底栏同时变化时跳滚。
package transcript

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	chattools "plume/internal/app/chat/tools"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/tokens/theme"
)

const (
	FollowReleaseMs, followReleaseFastRate, followReleaseTailMs = 40.0, 0.5, 80.0
	followGapMaxMs, followGapResetMs, followGapAlpha            = 300.0, 1500.0, 0.3
	followTail, followJumpMax                                   = time.Second, 600.0
)

type replyGrowth struct {
	natural, release, flow, gap          float64
	measured, seenLive, catching         bool
	ramp                                 display.Spring
	at, flowAt, since, lastGrow, endedAt time.Time
}

func followStiffness(rate float64) float64 {
	return min(1/followTauMinMs, max(1/followTauMaxMs, 3*rate/followChaseLag))
}

// followAnimStiffness 将跟底弹簧参数换算为等效刚度，避免首次从 Duration 切入较低 Stiffness 时误清 glideFor 触发跳追。
func followAnimStiffness(an ui.Animation) float64 {
	if an.Spring.Stiffness > 0 {
		return an.Spring.Stiffness
	}
	dur := an.Spring.Duration
	if dur <= 0 {
		dur = an.Duration
	}
	if dur <= 0 {
		return 0
	}
	w := 2 * math.Pi / dur.Seconds()
	return w * w
}

// shouldEscalateFollowAnim 判断活跃滑行期是否需要升级跟底弹簧：
// 因为 MyGo ListElement.FollowAnimation 会清零 glideFor 触发单帧跳追，
// 所以活跃滑行期仅在等效刚度显著提档（>1.8x）时放行，避免初始 Duration 切入刚度模式或速率小幅波动反复重置滑行。
func shouldEscalateFollowAnim(prev *ui.Animation, next ui.Animation) bool {
	if prev == nil {
		return true
	}
	if next.Spring.Stiffness <= 0 {
		return false
	}
	prevK := followAnimStiffness(*prev)
	if prevK <= 0 {
		return true
	}
	return next.Spring.Stiffness > prevK*1.8
}

// FollowReleaseSpeed 返回释放层此刻的放出速率（像素/毫秒）。
func FollowReleaseSpeed(rate, buffered, gap float64, live bool) float64 {
	if rate >= followReleaseFastRate {
		return rate + buffered/FollowReleaseMs
	}
	if !live {
		return rate + buffered/followReleaseTailMs
	}
	window := max(FollowReleaseMs, min(followGapMaxMs, gap))
	return max(rate, min(buffered, min(followChaseLag, rate*window))/window) + max(0.0, buffered-min(followChaseLag, rate*window))/FollowReleaseMs
}

// onGrowingReplyPinWrite 仅用于包内回归测试观测离底期间是否零 60fps 改写 pinnedHSig，生产环境恒为 nil。
var onGrowingReplyPinWrite func(key string, h float32)

// buildGrowingReply 画一条回复正文：live（还在写、或写完后 followTail 内）且处于底部跟随时按释放层和第一级弹簧追向真实高度；
// 用户一旦滚离底部或拖拽滚动条立即释放自然高度并停掉 60fps 帧循环，回底后无缝恢复。
func (a *view) buildGrowingReply(vp *state.TranscriptViewport, key string, readLive, readFollow func() bool, body func() ui.Element) ui.Reader[bool] {
	initLive := readLive != nil && ui.Untrack(readLive)
	settledSig, pinnedHSig := ui.NewSignal(!initLive), ui.NewSignal(float32(-1))
	setPinnedH := func(v float32) {
		if pinnedHSig.Peek() != v {
			pinnedHSig.Set(v)
			if onGrowingReplyPinWrite != nil {
				onGrowingReplyPinWrite(key, v)
			}
		}
	}
	isFollowing := func() bool { return readFollow == nil || ui.Untrack(readFollow) }
	wrap := ui.Column().Key(key).Style(s.Width(s.Fill), s.Dynamic(func() s.Attr {
		if h := pinnedHSig.Get(); h >= 0 {
			return s.Height(s.Px(h))
		}
		return s.Attr{}
	}))
	var host ui.Element
	wrap.Children(func() {
		host = ui.Column().Key(key+"-body").Style(s.Width(s.Fill), s.NoShrink(true))
		host.Children(func() { body().Style(s.NoShrink(true)) })
	})
	if !initLive {
		return settledSig
	}
	c, st := ui.Current(), &replyGrowth{seenLive: true}
	resetGrowth := func(clearSeen bool) {
		st.ramp, st.release, st.catching = display.Spring{At: st.natural}, st.natural, false
		st.seenLive = st.seenLive && !clearSeen
	}
	var step func(time.Time) bool
	loop := ui.OnFrame(func(f ui.Frame) bool { return step != nil && step(f.Now) })
	loop.Stop()
	step = func(now time.Time) bool {
		live := readLive != nil && ui.Untrack(readLive)
		if live {
			st.seenLive, st.endedAt = true, time.Time{}
		} else if st.seenLive && st.endedAt.IsZero() {
			st.endedAt = now
		}
		output := live || (st.seenLive && now.Sub(st.endedAt) < followTail)
		if host.Valid() && host.LayoutBounds().H > 0 {
			measured := float64(host.LayoutBounds().H)
			if st.measured {
				st.addFlow(now, measured-st.natural)
			} else {
				st.ramp, st.release = display.Spring{At: measured}, measured
			}
			st.natural, st.measured = measured, true
		}
		natural, dt := st.natural, 16.0
		if !st.at.IsZero() {
			dt = min(50, max(0, float64(now.Sub(st.at))/float64(time.Millisecond)))
		}
		st.at = now
		if !isFollowing() {
			resetGrowth(!output)
			setPinnedH(-1)
			kit.SetSignalIfChanged(settledSig, !live)
			return false
		}
		settled, pinned, pending := true, false, natural-st.ramp.At
		active := output || (st.catching && pending >= 0.5 && pending <= followJumpMax)
		// 流式输出期间 Markdown 临时块重排导致高度小幅回缩（<=48px）时维持单调高水位防整屏下坠抖动，待输出结束再贴合真实高。
		if st.measured && live && !a.app.ReduceMotion() && pending < 0 && -pending <= 48 {
			pinned = true
		} else if !st.measured || !active || a.app.ReduceMotion() || pending < 0 || pending > followJumpMax {
			resetGrowth(!output)
		} else {
			rate := st.outputRate(now)
			omega := followStiffness(rate)
			if natural > st.release {
				buffered, adv := natural-st.release, 0.0
				switch {
				case rate >= followReleaseFastRate:
					adv = (buffered + rate*FollowReleaseMs) * (1 - math.Exp(-dt/FollowReleaseMs))
				case !live:
					adv = (buffered + rate*followReleaseTailMs) * (1 - math.Exp(-dt/followReleaseTailMs))
				default:
					adv = FollowReleaseSpeed(rate, buffered, st.gap, live) * dt
				}
				st.release += min(buffered, adv)
			} else {
				st.release = natural
			}
			if st.release > st.ramp.At {
				display.AdvanceSpring(&st.ramp, st.release, omega, dt)
			}
			if st.ramp.At > natural {
				st.ramp = display.Spring{At: natural}
			}
			if vp != nil {
				vp.FollowFlow.ChaseOmega, vp.FollowFlow.ChaseAt = omega, now
			}
			pinned = true
			if natural-st.ramp.At >= 0.5 {
				settled, st.catching = false, true
			} else {
				resetGrowth(!output)
				pinned = live
			}
		}
		nextPin := float32(-1)
		if pinned {
			nextPin = float32(math.Round(st.ramp.At))
		}
		setPinnedH(nextPin)
		kit.SetSignalIfChanged(settledSig, settled)
		return !settled || live
	}
	ensureLoop := func() {
		if host.Valid() && !loop.Running() && isFollowing() {
			loop.Start()
		}
	}
	ensureLoop()
	host.DrawOver(func(_ *ui.Painter, r ui.Rect) {
		if isFollowing() && st.seenLive && !loop.Running() && r.H > 0 && math.Abs(float64(r.H)-st.natural) >= 0.5 {
			c.Post(ensureLoop)
		}
	})
	ui.Watch(readLive, func(_, _ bool) { ensureLoop() })
	if readFollow != nil {
		ui.Watch(readFollow, func(follow, _ bool) {
			if !follow {
				loop.Stop()
				resetGrowth(false)
				setPinnedH(-1)
				if readLive == nil || !ui.Untrack(readLive) {
					kit.SetSignalIfChanged(settledSig, true)
				}
				return
			}
			if host.Valid() && host.LayoutBounds().H > 0 {
				st.natural, st.measured = float64(host.LayoutBounds().H), true
			}
			resetGrowth(false)
			st.at = time.Time{}
			if st.seenLive || (readLive != nil && ui.Untrack(readLive)) {
				ensureLoop()
			}
		})
	}
	ui.OnCleanup(loop.Stop)
	return settledSig
}
func (st *replyGrowth) addFlow(now time.Time, grew float64) {
	kept, added := 0.0, 0.0
	if !st.flowAt.IsZero() {
		kept = st.flow * math.Exp(-float64(now.Sub(st.flowAt))/float64(time.Millisecond)/followFlowTauMs)
	}
	if grew >= 1 {
		added = min(grew, followChaseMax)
	}
	if added > 0 {
		if kept < 1 {
			st.since, st.gap, st.lastGrow = now, 0, time.Time{}
		}
		if !st.lastGrow.IsZero() {
			if iv := float64(now.Sub(st.lastGrow)) / float64(time.Millisecond); iv > followGapResetMs {
				st.gap = 0
			} else if iv > 0 && st.gap == 0 {
				st.gap = min(followGapMaxMs, iv)
			} else if iv > 0 {
				st.gap += followGapAlpha * (min(followGapMaxMs, iv) - st.gap)
			}
		}
		st.lastGrow = now
	}
	st.flow, st.flowAt = kept+added, now
}
func (st *replyGrowth) outputRate(now time.Time) float64 {
	if st.flowAt.IsZero() {
		return 0
	}
	elapsed := max(150, float64(now.Sub(st.since))/float64(time.Millisecond))
	return st.flow * math.Exp(-float64(now.Sub(st.flowAt))/float64(time.Millisecond)/followFlowTauMs) / (followFlowTauMs * (1 - math.Exp(-elapsed/followFlowTauMs)))
}
func firstVisibleTranscriptRound(items []state.TranscriptItem, firstVis int) int {
	for i := max(0, firstVis); i < len(items); i++ {
		if items[i].RoundIdx >= 0 {
			return items[i].RoundIdx
		}
	}
	for i := min(max(0, firstVis)-1, len(items)-1); i >= 0; i-- {
		if items[i].RoundIdx >= 0 {
			return items[i].RoundIdx
		}
	}
	return -1
}
func applyTranscriptWindowPendingScroll(vp *state.TranscriptViewport, items []state.TranscriptItem, readReleaseGen ...func() uint64) {
	if vp == nil {
		return
	}
	jumpTo := func(idx int) {
		if vp.ListEl != nil {
			vp.ListEl.HoldPlace()
			vp.ListEl.ScrollTo(idx, s.Start)
		}
	}
	if targetID := vp.PendingJumpMsgID; targetID != 0 {
		vp.PendingJumpMsgID, vp.PendingScrollToEnd = 0, false
		for idx, it := range items {
			if it.Kind == state.ItemUser && it.Msg != nil && it.Msg.Id == targetID {
				vp.PendingAnchorKey, vp.Returning = "", false
				jumpTo(idx)
				return
			}
		}
	}
	if targetKey := vp.PendingAnchorKey; targetKey != "" {
		vp.PendingAnchorKey, vp.PendingScrollToEnd = "", false
		for idx, it := range items {
			if it.Key == targetKey {
				jumpTo(idx)
				return
			}
		}
	}
	if !vp.PendingScrollToEnd {
		return
	}
	vp.PendingScrollToEnd = false
	if listEl := vp.ListEl; listEl != nil {
		var getGen func() uint64
		var startGen uint64
		if len(readReleaseGen) > 0 && readReleaseGen[0] != nil {
			getGen, startGen = readReleaseGen[0], readReleaseGen[0]()
		}
		listEl.ScrollToEnd()
		if c := ui.Current(); c != nil {
			c.Post(func() {
				canScroll := (getGen == nil || getGen() == startGen) &&
					vp.ListEl == listEl &&
					vp.PendingJumpMsgID == 0 &&
					vp.PendingAnchorKey == "" &&
					!vp.Returning &&
					vp.HoldUntil.IsZero() &&
					(vp.ScrollState == nil || !vp.ScrollState.Scrolling())
				if canScroll {
					listEl.ScrollToEnd()
				}
			})
		}
	}
}
func syncTranscriptWindowTrim(
	vp *state.TranscriptViewport,
	items []state.TranscriptItem,
	startRound, endRound, totalRounds int,
	roundWeights []int,
	viewH, distanceToBottom float32,
	holding bool,
) bool {
	if vp == nil {
		return false
	}
	hasLater := endRound < totalRounds
	atEnd := vp.ListEl != nil && vp.ListEl.AtEnd()
	scrolling := vp.ScrollState != nil && vp.ScrollState.Scrolling()
	if hasLater || (!atEnd && viewH > 0 && distanceToBottom > viewH) {
		vp.WindowLeftBottom = true
	}
	if !vp.WindowLeftBottom || !(!hasLater && (atEnd || distanceToBottom <= 2)) || holding || vp.Returning || scrolling {
		return false
	}
	minTurns, firstVis := kit.DefaultTranscriptWindowTurns, 0
	if len(roundWeights) > 0 {
		minTurns = kit.DefaultWindowSizeForWeights(roundWeights)
	}
	if endRound-startRound <= minTurns {
		vp.WindowLeftBottom = false
		return false
	}
	if vp.ListEl != nil {
		firstVis, _ = vp.ListEl.Visible()
	}
	if visRound := firstVisibleTranscriptRound(items, firstVis); visRound < 0 || visRound <= startRound+1 {
		return false
	} else if keepCount := max(minTurns, totalRounds-max(startRound, visRound-1)); keepCount < endRound-startRound {
		vp.Window.KeepLastWithMin(keepCount, minTurns)
		vp.WindowLeftBottom = false
		return true
	}
	return false
}

const (
	initialDockHeight = 128
	approvalDockGap   = 8
)

func safeDockWidth(readWidth func() float32) float32 {
	if readWidth == nil {
		return 0
	}
	return max(0, readWidth())
}

func floatingDockBottom(floating bool, height *ui.Signal[float32], extra, fallback float32) s.Attr {
	if !floating {
		return s.Bottom(fallback)
	}
	return s.Bottom(func() s.Length { return s.Px(max(0, height.Get()) + extra) })
}

func transcriptScrollbarBottomInset(floating bool, measured float32) float32 {
	if !floating {
		return 10
	}
	if measured <= 0.5 {
		measured = initialDockHeight
	}
	return measured
}

func transcriptBottomPadding(floating bool, effective, measured, viewport float32) float32 {
	inset := transcriptBottomInset
	if floating {
		height := max(effective, measured)
		if height <= 0.5 {
			height = initialDockHeight
		}
		inset = height + 34
	}
	if viewport > 0 && inset > viewport-72 {
		return float32(math.Round(float64(max(measured, viewport-72))))
	}
	return float32(math.Round(float64(inset)))
}

func watchTranscriptDockGrowth(height ui.Reader[float32], list *ui.ListElement[state.TranscriptItem, string], scroll *ui.ScrollState, blocked func() bool) {
	first := true
	ui.Watch(height.Get, func(next, prev float32) {
		if first {
			first = false
			return
		}
		grew := (prev > 0.5 && next > prev+0.5) || (prev <= 0.5 && next > initialDockHeight+0.5)
		if !grew || blocked() || (scroll != nil && scroll.Scrolling()) {
			return
		}
		if list.AtEnd() || (scroll.MaxY() > 0 && scroll.MaxY()-scroll.Y() <= max(next-prev, next-initialDockHeight)+16) {
			list.ScrollToEnd()
		}
	})
}

// 首次 Watch 回调只报告挂载时的计数；切换会话后两条动效都要等新窗格完成测量才能恢复插值。
func watchDockMeasurement(cp *pane.ChatPane, reset, complete func()) {
	firstEpoch, firstDone := true, true
	ui.Watch(cp.EnsureSessionEpoch().Get, func(_, _ uint64) {
		if firstEpoch {
			firstEpoch = false
			return
		}
		reset()
	})
	ui.Watch(cp.EnsureDockSnapDone().Get, func(_, _ uint64) {
		if firstDone {
			firstDone = false
			return
		}
		complete()
	})
}

// smoothDockHeight 平滑追踪底部输入区占高，供对话流预留底部留白；
// 浮动审批/提问卡作为纯浮层叠在输入区上方，不计入对话流底边距，避免弹窗/折叠/关闭带动消息流跳动。
func smoothDockHeight(cp *pane.ChatPane, floating bool, reduced func() bool) ui.Reader[float32] {
	if !floating {
		return ui.NewSignal(float32(0))
	}
	dock := cp.EnsureComposerDockH()
	readHeight := func() float32 { return max(0, dock.Peek()) }
	shrink := ui.Animation{Duration: 180 * time.Millisecond, Ease: anim.EasePlumeOut, NonMotion: true}
	smooth := ui.NewAnimated(readHeight(), shrink)
	snapping, measured := true, false
	watchDockMeasurement(cp, func() {
		snapping, measured = true, false
	}, func() {
		if snapping {
			snapping = false
			if height := readHeight(); height > 0 {
				measured = true
				smooth.Jump(height)
			}
		}
	})
	context := ui.Current()
	pending, alive := false, true
	ui.OnCleanup(func() { alive = false })
	schedule := func() {
		if pending {
			return
		}
		pending = true
		context.Post(func() {
			pending = false
			if !alive {
				return
			}
			target := readHeight()
			instant := snapping || !measured || target >= smooth.Peek()-0.5 || reduced()
			if !snapping && target > 0 {
				measured = true
			}
			anim.JumpOrAnimate(smooth, target, shrink, instant)
		})
	}
	first := true
	ui.Watch(dock.Get, func(_, _ float32) {
		if first {
			first = false
			return
		}
		if snapping {
			if height := readHeight(); height > 0 {
				smooth.Jump(height)
			}
			return
		}
		schedule()
	})
	return smooth
}

func smoothApprovalBottom(cp *pane.ChatPane, reduced func() bool) ui.Reader[float32] {
	dock, card := cp.EnsureComposerDockH(), cp.EnsureApprovalFloatH()
	exiting := cp.EnsureApprovalExiting()
	move := ui.Animation{Duration: anim.PlumeDurationBase, Ease: anim.EasePlumeOut, NonMotion: true}
	smooth := ui.NewAnimated(max(0, dock.Peek()), move)
	snapping, measured := true, false
	watchDockMeasurement(cp, func() {
		snapping, measured = true, false
	}, func() {
		if snapping {
			snapping = false
			if height := dock.Peek(); height > 0 {
				measured = true
				smooth.Jump(height)
			}
		}
	})
	ui.Watch(exiting.Get, func(active, wasActive bool) {
		if active {
			smooth.Jump(smooth.Peek())
		} else if wasActive {
			height := max(0, dock.Peek())
			measured = measured || height > 0
			smooth.Jump(height)
		}
	})
	ui.Watch(dock.Get, func(next, _ float32) {
		if exiting.Peek() {
			return
		}
		target := max(0, next)
		instant := snapping || !measured || target <= 0 || card.Peek() <= 0.5 || reduced()
		if target > 0 && !snapping {
			measured = true
		}
		anim.JumpOrAnimate(smooth, target, move, instant)
	})
	return ui.NewMemo(func() float32 { return max(0, smooth.Get()) + approvalDockGap })
}

// buildFloatingApprovalOverlay 常驻挂载审批/问答浮动宿主，退场期冻结 Bottom 与槽高防下坠和反向拽飞。
func (a *view) buildFloatingApprovalOverlay(cp *pane.ChatPane, readDockW func() float32) {
	floatHSig := cp.EnsureApprovalFloatH()
	exitingSig := cp.EnsureApprovalExiting()
	toolsHost := a.host.Tools
	colWFn := cp.MainColWidthReader(nil)
	maxWMemo := ui.NewMemo(func() float32 {
		a.watchDomains(kit.DomainSettings, kit.DomainLayout)
		return a.app.ChatMaxWidth()
	})
	isCompactPad := cp.Mode == pane.ModeChild || cp.IsPopout()
	if toolsHost == nil && a.host.Composer != nil {
		toolsHost = a.host.Composer.Tools
	}
	bottomReader := smoothApprovalBottom(cp, a.reducedReader(theme.Reader()))
	ui.Row().Key(paneScopedKey(cp, "approval-float-slot")).Style(
		s.Position(s.Absolute), s.Left(0), s.ZIndex(35), s.Justify(s.Center),
		s.Right(func() s.Length { return s.Px(safeDockWidth(readDockW)) }),
		s.Bottom(func() s.Length { return s.Px(bottomReader.Get()) }),
		s.Dynamic(func() s.Attr {
			a.watchDomains(kit.DomainLayout)
			if isCompactPad {
				return s.Padding(0, 16)
			}
			pl, pr := kit.ChatColumnInsets(colWFn(), maxWMemo.Get())
			return s.Padding(0, pr, 0, pl)
		}),
	).PassThrough(true).Children(func() {
		cardCol := ui.Column().Key(paneScopedKey(cp, "approval-float-col")).Style(
			s.Grow(1),
			s.MinWidth(0),
			s.MaxWidth(func() s.Length { return s.Px(maxWMemo.Get()) }),
		).PassThrough(true)
		colSize := cardCol.Size()
		minH := ui.NewSignal(float32(0))
		ui.Watch(exitingSig.Get, func(exiting, _ bool) {
			if exiting {
				minH.Set(max(0, floatHSig.Peek(), colSize.Peek().Height))
			} else {
				minH.Set(0)
			}
		})
		cardCol.Style(s.MinHeight(func() s.Length { return s.Px(minH.Get()) })).Children(func() { chattools.BuildApprovalBannerFor(a.app, toolsHost, cp) })
		ui.Watch(colSize.Get, func(sz, _ ui.Size) { cp.SetApprovalFloatH(sz.Height) })
		ui.OnCleanup(func() {
			cp.SetApprovalFloatH(0)
			cp.SetApprovalExiting(false)
		})
	})
}

// bindTranscriptHoldGuard 在折叠块展开/收起微动效期间于每帧布局前调用 HoldPlace，
// 防止首帧高度为 0 或跨一屏临界帧时 MyGo 将 v.following 复活为 true 导致被点标题向上飘走；
// 动效收敛、主动回底或发新消息时立即停钟，严格维持稳态 0fps。
func bindTranscriptHoldGuard(
	c *ui.Context,
	vp *state.TranscriptViewport,
	listEl *ui.ListElement[state.TranscriptItem, string],
	readRed func() bool,
	bumpWindow func(),
	stopHoldTimer func(),
	setHoldTimer func(time.Duration),
) {
	var animUntil time.Time
	holdLoop := ui.OnFrame(func(f ui.Frame) bool {
		if !listEl.Valid() || vp.PendingScrollToEnd || vp.Returning || vp.HoldUntil.IsZero() || !f.Now.Before(vp.HoldUntil) || !f.Now.Before(animUntil) {
			return false
		}
		listEl.HoldPlace()
		return true
	})
	holdLoop.Stop()
	vp.OnHold = func() {
		now := c.Now()
		dur := state.TranscriptHoldAnimDuration
		if ui.Untrack(readRed) {
			dur = 48 * time.Millisecond
		}
		animUntil = now.Add(dur)
		if !vp.PendingScrollToEnd && !vp.Returning {
			holdLoop.Start()
		}
		stopHoldTimer()
		if rem := vp.HoldUntil.Sub(now); rem > 0 {
			setHoldTimer(rem)
		}
		if vp.Slack > 0 && bumpWindow != nil {
			bumpWindow()
		}
	}
	ui.OnCleanup(holdLoop.Stop)
}
