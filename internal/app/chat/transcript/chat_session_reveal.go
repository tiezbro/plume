// chat_session_reveal.go 编排跨会话切换 ContentReveal、面板滑行列宽锁定、发送上顶错峰显影、边缘 GPU 羽化与插入跟底结算。
package transcript

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/chat/composer"
	chatrun "plume/internal/app/chat/running"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/session"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

// sessionSwitchDir 按侧栏会话列表顺位计算切换方向：下切（含欢迎页进历史会话）返回 +1，上切（含切回新对话）返回 -1，同会话返回 0。
func sessionSwitchDir(sessions []session.Summary, prevID, nextID string) int {
	if prevID == nextID {
		return 0
	}
	if prevID == "" {
		return 1
	}
	if nextID == "" {
		return -1
	}
	prevIdx, nextIdx := -1, -1
	for i := range sessions {
		switch sessions[i].ID {
		case prevID:
			prevIdx = i
		case nextID:
			nextIdx = i
		}
		if prevIdx >= 0 && nextIdx >= 0 {
			break
		}
	}
	if prevIdx >= 0 && nextIdx >= 0 && prevIdx != nextIdx {
		if nextIdx < prevIdx {
			return -1
		}
		return 1
	}
	return 1
}

// setupTranscriptReveal 在跨会话切换时为中栏新内容施加统一 Arc UI 动效（210ms EaseEnter 0.28→1.0 + 280ms 零过冲 ±6px 微移），
// 按侧栏会话顺位感知上下方向；旧内容已同步卸载零叠字，Draft→Persisted 晋升与 ReduceMotion 不触发闪烁。
func setupTranscriptReveal(
	cp *pane.ChatPane,
	enterOnMount bool,
	readSession func() (string, *state.SessionView),
	readSessions func() []session.Summary,
	readRed func() bool,
) *motion.ContentReveal {
	var reveal *motion.ContentReveal
	if enterOnMount {
		reveal = motion.NewContentRevealEntering(motion.RevealContent, 1, ui.Untrack(readRed))
	} else {
		reveal = motion.NewContentReveal(motion.RevealContent)
	}
	if cp != nil {
		cp.TranscriptRevealAlpha = reveal.Alpha
	}
	type sessPair struct {
		sid string
		sv  *state.SessionView
	}
	initPair := ui.Untrack(func() sessPair {
		sid, sv := readSession()
		return sessPair{sid: sid, sv: sv}
	})
	lastSID, lastSV := initPair.sid, initPair.sv
	first := true
	ui.Watch(func() sessPair {
		sid, sv := readSession()
		return sessPair{sid: sid, sv: sv}
	}, func(cur, _ sessPair) {
		if first {
			first = false
			return
		}
		switched := cur.sv != nil && lastSV != nil && cur.sv != lastSV && cur.sid != lastSID
		prevSID := lastSID
		lastSID, lastSV = cur.sid, cur.sv
		if !switched {
			return
		}
		dir := 1
		if readSessions != nil {
			dir = sessionSwitchDir(readSessions(), prevSID, cur.sid)
		}
		reveal.Trigger(dir, ui.Untrack(readRed))
	})
	return reveal
}

// newTranscriptColMetricsMemo 计算对话流列宽与左右内边距；在右侧面板普通开合滑行期间（0 < PanelProgress < 1）
// 锁定正文折行宽为 min(当前宽, 终态宽) 并保持水平居中跟随，消除每帧重排换行与上下剧跳，仅在真正变宽/收窄那 1 帧轻呼吸淡入。
func (a *view) newTranscriptColMetricsMemo(
	cp *pane.ChatPane,
	stageWSig, listW *ui.Signal[float32],
	readDockW func() float32,
	maxWMemo *ui.Memo[float32],
	isChild bool,
	readRed func() bool,
) (*ui.Memo[transcriptColMetrics], *ui.Animated) {
	var handoverSig *ui.Signal[pane.PanelHandoverState]
	if cp != nil && !isChild && !cp.IsPopout() && !a.app.Composer.Panes.IsSplit() {
		handoverSig = cp.EnsurePanelHandover()
	}
	var (
		wasSliding     bool
		lockedColW     float32
		lastSteadyColW float32
	)
	colMetrics := ui.NewMemo(func() transcriptColMetrics {
		a.watchDomains(kit.DomainLayout, kit.DomainPanel)
		_ = stageWSig.Get()
		w := a.paneInitialWidth(cp, 0)
		if w <= 0 {
			w = listW.Get()
		}
		dockW := safeDockWidth(readDockW)
		maxW := maxWMemo.Get()
		pl, pr, bw := kit.ComputeTranscriptColumnMetrics(w, dockW, maxW, isChild)
		availW := max(float32(0), w-dockW)
		minColW := float32(240)
		curColW := min(maxW, max(minColW, availW-pl-(pr-dockW)))
		if handoverSig == nil || w <= 0 {
			return transcriptColMetrics{padLeft: pl, padRight: pr, bubbleMaxW: bw, colMaxW: maxW}
		}
		ho := handoverSig.Get()
		sliding := ho.Active && ho.PanelProgress > 0.001 && ho.PanelProgress < 0.999
		if !sliding {
			wasSliding = false
			lockedColW = 0
			lastSteadyColW = curColW
			return transcriptColMetrics{padLeft: pl, padRight: pr, bubbleMaxW: bw, colMaxW: maxW}
		}
		if !wasSliding {
			wasSliding = true
			// 使用滑行前最后稳态列宽 lastSteadyColW，避免首帧因 stageW 已推进一小步导致列宽突增 +1 帧跳行。
			startColW := curColW
			if lastSteadyColW > 0 {
				startColW = lastSteadyColW
			}
			lockedColW = startColW
			if ho.PanelOpen && ho.TargetStageW > 0 {
				tPL, tPR, _ := kit.ComputeTranscriptColumnMetrics(ho.TargetStageW, 0, maxW, isChild)
				tColW := min(maxW, max(minColW, ho.TargetStageW-tPL-tPR))
				lockedColW = min(startColW, tColW)
			}
		}
		if lockedColW <= 0 || lockedColW >= maxW-0.5 {
			return transcriptColMetrics{padLeft: pl, padRight: pr, bubbleMaxW: bw, colMaxW: maxW, sliding: true}
		}
		useColW := min(lockedColW, max(minColW, availW-32))
		side := max(float32(16), (availW-useColW)*0.5)
		return transcriptColMetrics{
			padLeft:    side,
			padRight:   side + dockW,
			bubbleMaxW: useColW,
			colMaxW:    useColW,
			sliding:    true,
		}
	})

	reflowAlpha := ui.NewAnimated(float32(1), ui.Animation{Duration: 160 * time.Millisecond, Ease: motion.EaseOut})
	first := true
	ui.Watch(func() [2]float32 {
		cm := colMetrics.Get()
		sFlag := float32(0)
		if cm.sliding {
			sFlag = 1
		}
		return [2]float32{cm.bubbleMaxW, sFlag}
	}, func(cur, prev [2]float32) {
		if first {
			first = false
			return
		}
		if (cur[1] > 0.5 || prev[1] > 0.5) && math.Abs(float64(cur[0]-prev[0])) > 12 && !ui.Untrack(readRed) {
			reflowAlpha.Jump(0.76)
			reflowAlpha.Animate(1, ui.Animation{Duration: 160 * time.Millisecond, Ease: motion.EaseOut})
		}
	})
	return colMetrics, reflowAlpha
}

func (a *view) buildWelcomeWithReveal(cp *pane.ChatPane, animate bool, pal ui.Reader[theme.Palette]) {
	var revealAttr s.Attr
	if animate {
		// 欢迎页内部 welcome-hero 已自带微升缩放动效，而居中输入框要求首帧垂直位置零跳变，
		// 因此外层仅施加纯 GPU Opacity 显影，既柔和过渡又保持输入框稳落靶心。
		reveal := motion.NewContentRevealEntering(motion.RevealContent, -1, ui.Untrack(a.reducedReader(pal)))
		revealAttr = reveal.OpacityAttr()
	}
	ui.Column().Key(paneScopedKey(cp, "welcome-reveal-clip")).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip),
	).Children(func() {
		ui.Column().Key(paneScopedKey(cp, "welcome-reveal-host")).Style(
			s.Grow(1), s.MinHeight(0), s.Width(s.Fill), revealAttr,
		).Children(func() {
			chatrun.BuildWelcomeFor(a.app, a.host.Running, cp, func() { composer.BuildComposerCenteredFor(a.app, a.host.Composer, true, cp) })
		})
	})
}

// buildTranscriptEdgeFades 用 GPU 渐变代替整层遮罩；输入框下方补实底避免消息从圆角底缝漏出，
// 且仅在滚离底部（away）时开启底部渐隐，避免停留在底端时腰斩状态行与工具胶囊。
func buildTranscriptEdgeFades(
	keyPrefix string,
	vp *state.TranscriptViewport,
	list *ui.ListElement[state.TranscriptItem, string],
	scroll *ui.ScrollState,
	floating bool,
	dock *ui.Signal[float32],
) {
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
		suppressAway := vp != nil && (vp.TurnAnchor.Gliding || vp.TurnAnchor.PendingScroll)
		away := !list.AtEnd() && distance > 1 && !suppressAway
		var edge bottomEdge
		if floating && dock.Get() > 24 {
			edge.solid = float32(math.Round(float64(dock.Get() - 6)))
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

const (
	// EasePlumeOut(0.61) 已完成 95.7% 位移；距 GlideEndAt 剩余 85ms 进入最后缓停尾段时即放行气泡弹出，
	// 让滚动到顶与原生微弹自然衔接，避免画面已停在顶部却干等 ~85ms 才露脸。
	turnAnchorBubbleLead                 = 85 * time.Millisecond
	turnAnchorBubbleMaxWait              = turnAnchorGlideDuration - turnAnchorBubbleLead
	turnAnchorTailPostGlideDelay         = 60 * time.Millisecond
	turnAnchorTailDuration               = 170 * time.Millisecond
	turnAnchorTailLiftY          float32 = 5
)

type turnAnchorTracker struct {
	arrivedBubbles       map[int]bool
	arrivedTails         map[int]bool
	skipBubbleDelayMsgID int
	glideGoal            float32
}

func newTurnAnchorTracker() *turnAnchorTracker {
	return &turnAnchorTracker{
		arrivedBubbles: map[int]bool{},
		arrivedTails:   map[int]bool{},
		glideGoal:      -1,
	}
}

// turnAnchorWaitingForGlide 判断当前帧是否仍在等待视口快速上推至目标区域；
// 滑行进入顶部最后 85ms 缓停尾段、用户中断滚动或短会话未溢出时立即放行，消除停稳后干等感且绝不卡死在透明态。
func turnAnchorWaitingForGlide(vp *state.TranscriptViewport, now, mountAt time.Time) bool {
	if vp == nil || now.Sub(mountAt) >= turnAnchorBubbleMaxWait {
		return false
	}
	if vp.TurnAnchor.PendingScroll {
		return true
	}
	if vp.TurnAnchor.Gliding {
		if vp.TurnAnchor.GlideEndAt.IsZero() {
			return true
		}
		return vp.TurnAnchor.GlideEndAt.Sub(now) > turnAnchorBubbleLead
	}
	return false
}

// turnAnchorTailReveal 计算视口上推到位后运行尾槽（Thinking...）的接力淡入进度，略晚于用户气泡原位弹出。
func turnAnchorTailReveal(elapsed time.Duration) (alpha, y float32, done bool) {
	if elapsed <= turnAnchorTailPostGlideDelay {
		return 0, turnAnchorTailLiftY, false
	}
	t := elapsed - turnAnchorTailPostGlideDelay
	if t >= turnAnchorTailDuration {
		return 1, 0, true
	}
	p := anim.EasePlumeOut(float32(t) / float32(turnAnchorTailDuration))
	return p, turnAnchorTailLiftY * (1 - p), false
}

// applyTurnAnchorBubbleArrive 编排上顶发送时的用户气泡出现时机：
// 视口仍在平滑上推期间先保持完全隐藏，待视口滚到位落稳后直接在目标中上位置播放 Plume 原生 UserBubbleArriveTransform 微弹；
// 若无需平滑上推（如首轮、历史分窗或远距离直跳），返回 false 直接复用标准 ApplyUserBubbleArrive。
func applyTurnAnchorBubbleArrive(
	tracker *turnAnchorTracker,
	vp *state.TranscriptViewport,
	row ui.Element,
	msgID int,
	sentAt time.Time,
	freshMount, reduced bool,
) bool {
	if tracker != nil && msgID > 0 && tracker.arrivedBubbles[msgID] {
		return true
	}
	if tracker == nil || vp == nil || vp.TurnAnchor.MsgID != msgID || msgID <= 0 {
		return false
	}
	if reduced || theme.Peek().Reduced || freshMount || sentAt.IsZero() {
		tracker.arrivedBubbles[msgID] = true
		return true
	}
	if (!vp.TurnAnchor.PendingScroll && !vp.TurnAnchor.Gliding) || tracker.skipBubbleDelayMsgID == msgID {
		return false
	}
	tracker.arrivedBubbles[msgID] = true
	mountAt := ui.Current().Now()
	y0, s0, _ := anim.UserBubbleArriveTransform(0)
	alphaSig := ui.NewSignal(float32(0))
	poseSig := ui.NewSignal(s.Transform{Y: y0, Scale: s0, OriginX: s.Frac(1), OriginY: s.Frac(0.5)})
	row.Style(ui.LiveOpacity(alphaSig), ui.LivePose(poseSig))
	popped := false
	var popStartAt time.Time
	loop := ui.OnFrame(func(f ui.Frame) bool {
		if theme.Peek().Reduced {
			alphaSig.Set(1)
			poseSig.Set(s.Transform{})
			return false
		}
		if !popped {
			if turnAnchorWaitingForGlide(vp, f.Now, mountAt) {
				return true
			}
			popped, popStartAt = true, f.Now
			alphaSig.Set(1)
		}
		y, sc, done := anim.UserBubbleArriveTransform(f.Now.Sub(popStartAt))
		if done {
			poseSig.Set(s.Transform{})
			return false
		}
		poseSig.Set(s.Transform{Y: y, Scale: sc, OriginX: s.Frac(1), OriginY: s.Frac(0.5)})
		return true
	})
	ui.OnCleanup(func() {
		loop.Stop()
		if !popped {
			delete(tracker.arrivedBubbles, msgID)
		}
	})
	return true
}

// applyTurnAnchorTailReveal 在视口平滑上推期间隐藏末尾运行指示行，待视口滚到位且气泡弹出后接力柔和淡入。
func applyTurnAnchorTailReveal(
	tracker *turnAnchorTracker,
	vp *state.TranscriptViewport,
	row ui.Element,
	reduced bool,
) {
	if tracker == nil || vp == nil || (!vp.TurnAnchor.Gliding && !vp.TurnAnchor.PendingScroll) || vp.TurnAnchor.MsgID <= 0 {
		return
	}
	msgID := vp.TurnAnchor.MsgID
	if tracker.skipBubbleDelayMsgID == msgID || tracker.arrivedTails[msgID] {
		return
	}
	tracker.arrivedTails[msgID] = true
	if reduced || theme.Peek().Reduced {
		return
	}
	mountAt := ui.Current().Now()
	a0, y0, _ := turnAnchorTailReveal(0)
	alphaSig := ui.NewSignal(a0)
	poseSig := ui.NewSignal(s.Transform{Y: y0})
	row.Style(ui.LiveOpacity(alphaSig), ui.LivePose(poseSig))
	released := false
	var revealStartAt time.Time
	loop := ui.OnFrame(func(f ui.Frame) bool {
		if theme.Peek().Reduced {
			alphaSig.Set(1)
			poseSig.Set(s.Transform{})
			return false
		}
		if !released {
			if turnAnchorWaitingForGlide(vp, f.Now, mountAt) {
				return true
			}
			released, revealStartAt = true, f.Now
		}
		a, y, done := turnAnchorTailReveal(f.Now.Sub(revealStartAt))
		alphaSig.Set(a)
		if done {
			poseSig.Set(s.Transform{})
			return false
		}
		poseSig.Set(s.Transform{Y: y})
		return true
	})
	ui.OnCleanup(loop.Stop)
}

func snapHasKind(items []state.TranscriptItem, kind state.TranscriptItemKind) bool {
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Kind == kind {
			return true
		}
	}
	return false
}

// visibleTranscriptListItems 在末段流式回复尚未完全显现时过滤 ItemDelivery，
// 避免交付卡提前占位或与仍在追高的正文重叠穿模。
func visibleTranscriptListItems(items []state.TranscriptItem, lastReplyRevealed bool) []state.TranscriptItem {
	if lastReplyRevealed || !snapHasKind(items, state.ItemDelivery) {
		return items
	}
	out := make([]state.TranscriptItem, 0, len(items))
	for _, it := range items {
		if it.Kind != state.ItemDelivery {
			out = append(out, it)
		}
	}
	return out
}

// shouldTrimSlackOnSettle 判断回合刚结算或交付卡刚出现时是否应清理已过期的末尾垫底 Slack，
// 同时保留读者主动收起折叠块后的静置防突坠窗口。
func shouldTrimSlackOnSettle(vp *state.TranscriptViewport, now time.Time, prev, sn transcriptSnap) bool {
	if vp == nil || vp.Slack <= 0 || sn.holding || now.Before(vp.SlackHoldUntil) {
		return false
	}
	settled := prev.tail.running && !sn.tail.running
	deliveryAppeared := len(prev.items) > 0 && !snapHasKind(prev.items, state.ItemDelivery) && snapHasKind(sn.items, state.ItemDelivery)
	return settled || deliveryAppeared
}

// shouldSnapFollowOnInsert 在非置顶锚定的底端跟底态且列表新插入工具组/尾槽/交付卡时立即贴底，
// 避免新增行被 180ms 弹簧滞后推入底部输入区背面吞没多帧。
func shouldSnapFollowOnInsert(
	vp *state.TranscriptViewport,
	listEl *ui.ListElement[state.TranscriptItem, string],
	scrollSt *ui.ScrollState,
	prev, sn transcriptSnap,
	userDragging, followReleased bool,
) bool {
	if len(prev.listItems) == 0 || len(sn.listItems) <= len(prev.listItems) {
		return false
	}
	if vp == nil || vp.PendingScrollToEnd || vp.Returning || sn.holding || sn.slack > 0 || sn.hasLater {
		return false
	}
	if vp.TurnAnchor.PendingScroll || vp.TurnAnchor.Gliding || vp.TurnAnchor.Frozen || sn.turnAnchorIdx >= 0 {
		return false
	}
	if userDragging || followReleased || listEl == nil || !listEl.AtEnd() || (scrollSt != nil && scrollSt.Scrolling()) {
		return false
	}
	last := sn.listItems[len(sn.listItems)-1]
	return sn.tail.running && last.Kind != state.ItemSlack ||
		last.Kind == state.ItemToolGroup || last.Kind == state.ItemTail || last.Kind == state.ItemDelivery
}

func canSnapInsertedTranscript(
	c *ui.Context,
	vp *state.TranscriptViewport,
	listEl *ui.ListElement[state.TranscriptItem, string],
	scrollSt *ui.ScrollState,
	snapMemo *ui.Memo[transcriptSnap],
	sameGen, userDragging, followReleased bool,
) bool {
	if !sameGen || userDragging || followReleased || listEl == nil || !listEl.Valid() || vp == nil {
		return false
	}
	sn := ui.Untrack(snapMemo.Get)
	if vp.Returning || c.Now().Before(vp.HoldUntil) || vp.Slack > 0 || sn.hasLater {
		return false
	}
	if vp.TurnAnchor.PendingScroll || vp.TurnAnchor.Gliding || vp.TurnAnchor.Frozen || sn.turnAnchorIdx >= 0 {
		return false
	}
	return scrollSt == nil || !scrollSt.Scrolling()
}

func watchTranscriptRevealSettle(
	c *ui.Context,
	vp *state.TranscriptViewport,
	listEl *ui.ListElement[state.TranscriptItem, string],
	scrollSt *ui.ScrollState,
	revealed *ui.Signal[bool],
	snapMemo *ui.Memo[transcriptSnap],
	bumpWindow func(),
	blocked func() bool,
) {
	first := true
	ui.Watch(revealed.Get, func(rev, prev bool) {
		if first {
			first = false
			return
		}
		if !rev || prev {
			return
		}
		sn := ui.Untrack(snapMemo.Get)
		if vp != nil && !sn.holding && vp.Slack > 0 && !c.Now().Before(vp.SlackHoldUntil) {
			vp.Slack = 0
			c.Post(bumpWindow)
		}
		if !blocked() && (scrollSt == nil || !scrollSt.Scrolling()) && listEl.AtEnd() && snapHasKind(sn.items, state.ItemDelivery) {
			c.Post(func() {
				if listEl.Valid() && !blocked() && listEl.AtEnd() {
					listEl.ScrollToEnd()
				}
			})
		}
	})
}
