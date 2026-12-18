// chat_transcript_items.go 将原始会话消息编排为扁平化的对话流渲染项（消息、思考块、工具组与日期分割线）。
package transcript

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	chattools "plume/internal/app/chat/tools"
	"plume/internal/app/chat/transcript/cards"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/ui/tokens/theme"
)

// SessionTranscriptItemsCached 返回按签名缓存的对话流虚拟化条目列表。
func SessionTranscriptItemsCached(v *state.SessionView, running, showThinking bool) []state.TranscriptItem {
	return sessionTranscriptItemsCachedWithBg(v, running, showThinking, transcriptAppFlags{})
}

// 只比较列表结构，避免无关信号重置 ui.List 的离屏行高估算。
func transcriptItemsEqual(left, right []state.TranscriptItem) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		first, second := &left[index], &right[index]
		if first.Kind != second.Kind || first.Key != second.Key || first.TopGap != second.TopGap ||
			first.Turn != second.Turn || first.RoundIdx != second.RoundIdx ||
			first.WindowHiddenCount != second.WindowHiddenCount || first.WindowStepCount != second.WindowStepCount ||
			first.Msg != second.Msg || first.ReplyDoc != second.ReplyDoc || first.ReplyChunkIdx != second.ReplyChunkIdx ||
			first.ShowTimeSep != second.ShowTimeSep || first.GroupKey != second.GroupKey ||
			first.Compaction != second.Compaction || first.FromModel != second.FromModel || first.ToModel != second.ToModel ||
			!slices.Equal(first.TurnMessages, second.TurnMessages) {
			return false
		}
	}
	return true
}

type transcriptBuildOpts struct {
	Running, ShowThinking, HasStopTail, BlockingBg, HasIncompleteTodos, HideIncompleteTodos, StripFollowup bool
	ReplyTransform                                                                                         func(string) string
	WinStart, WinEnd                                                                                       int
	RoundWeights                                                                                           []int
}

func buildTranscriptItemsForViewEx(view *state.SessionView, opts transcriptBuildOpts) []state.TranscriptItem {
	if view == nil {
		return nil
	}
	opts.HasStopTail = view.LastStop != nil && view.LastStop.Reason != "" && view.LastStop.Reason != "done"
	opts.HasIncompleteTodos = !opts.Running && !opts.HideIncompleteTodos && cards.CountIncompleteTodos(view) > 0
	return buildTranscriptItemsInternal(view.Messages, view.CompactionRuns, opts)
}

type transcriptItemBuilder struct {
	messages           []*state.ChatMessage
	compactionRuns     []session.CompactionRun
	opts               transcriptBuildOpts
	jobDescs           map[string]string
	lastUserIdx        int
	items              []state.TranscriptItem
	prevMsgTime        time.Time
	emittedRun         []bool
	lastCompletedModel string
}

type assistantSegEmitCtx struct {
	turn         int
	userSeq      int
	isTailSeg    bool
	isLastRound  bool
	stats        *state.TurnFooterStats
	footerTarget *state.ChatMessage
	trailer      bool
}

func (b *transcriptItemBuilder) gapBefore(gap float32) float32 {
	if len(b.items) == 0 {
		return 0
	}
	return gap
}

func (b *transcriptItemBuilder) hasPendingRunBefore(maxSeq int) bool {
	if maxSeq < 0 {
		return false
	}
	for rIdx := range b.compactionRuns {
		if !b.emittedRun[rIdx] && b.compactionRuns[rIdx].AfterSeq >= 0 && b.compactionRuns[rIdx].AfterSeq <= maxSeq {
			return true
		}
	}
	return false
}

func (b *transcriptItemBuilder) emitRunsUpTo(maxSeq int) {
	for rIdx := range b.compactionRuns {
		if b.emittedRun[rIdx] {
			continue
		}
		run := b.compactionRuns[rIdx]
		if run.AfterSeq >= 0 && run.AfterSeq <= maxSeq {
			b.emittedRun[rIdx] = true
			cp := run
			b.items = append(b.items, state.TranscriptItem{
				Kind: state.ItemCompaction, Key: "cmp-" + cp.ID, TopGap: 12, Compaction: &cp,
			})
		}
	}
}

func (b *transcriptItemBuilder) emitAssistantSeg(seg []*state.ChatMessage, ec assistantSegEmitCtx) {
	if len(seg) == 0 {
		return
	}
	var pendingMembers []state.ToolGroupMember
	var pendingCat, pendingKey string
	flushTools := func() {
		if len(pendingMembers) == 0 {
			return
		}
		merged := cards.MergeConsecutiveBashOutputs(pendingMembers, b.jobDescs)
		b.items = append(b.items, state.TranscriptItem{
			Kind: state.ItemToolGroup, Key: "tgrp-" + pendingKey, TopGap: b.gapBefore(10),
			Turn: ec.turn, GroupKey: pendingKey, GroupMembers: merged,
		})
		pendingMembers, pendingCat, pendingKey = nil, "", ""
	}
	var thoughts []*state.ChatMessage
	settleThoughts := func() {
		for _, tm := range thoughts {
			b.items = append(b.items, state.TranscriptItem{
				Kind: state.ItemThinking, Key: fmt.Sprintf("think-%d", tm.Id), TopGap: b.gapBefore(10),
				Turn: ec.turn, Msg: tm, ThinkingLive: thinkingStillWriting(tm),
			})
		}
		thoughts = nil
	}
	appendToolCalls := func(msgID int, calls []*state.ToolCallEntry) {
		for idx, tc := range calls {
			if chattools.IsUnclassifiedPendingTool(tc) {
				continue
			}
			cat := chattools.ToolCategory(tc)
			if len(pendingMembers) > 0 && pendingCat != cat && !(chattools.ToolCategoryMerges(pendingCat) && chattools.ToolCategoryMerges(cat)) {
				flushTools()
			}
			if len(pendingMembers) == 0 {
				// 对齐 Arc AI Chat：工具调用之前的思考行始终独立呈现在顶部（带 Plume 品牌微动效 Logo），
				// 工具胶囊 Pill 紧随其下，不再被合并吞进工具折叠标题里。
				settleThoughts()
				pendingCat = cat
				if tc.Id != "" {
					pendingKey = fmt.Sprintf("%d-%s-%d", msgID, tc.Id, idx)
				} else {
					pendingKey = fmt.Sprintf("%d-%s-%d", msgID, tc.Name, idx)
				}
			} else if chattools.ToolCategoryMerges(cat) {
				pendingCat = cat
			}
			pendingMembers = append(pendingMembers, state.ToolGroupMember{Call: tc})
		}
	}

	for i := 0; i < len(seg); i++ {
		m := seg[i]
		if cards.IsBackgroundCommandDelivery(m) {
			bgBatch := []*state.ChatMessage{m}
			for i+1 < len(seg) && cards.IsBackgroundCommandDelivery(seg[i+1]) {
				i++
				bgBatch = append(bgBatch, seg[i])
			}
			if bgCall := cards.BuildBackgroundDeliveryToolCall(bgBatch); bgCall != nil {
				appendToolCalls(bgBatch[0].Id, []*state.ToolCallEntry{bgCall})
			}
			continue
		}
		isNewest := ec.isTailSeg && i == len(seg)-1
		if hasVisibleRetryRows(m) {
			settleThoughts()
			flushTools()
			b.items = append(b.items, state.TranscriptItem{
				Kind: state.ItemRetry, Key: fmt.Sprintf("retry-%d", m.Id), TopGap: b.gapBefore(8), Turn: ec.turn, Msg: m,
			})
		}
		if b.opts.ShowThinking && m.Thinking != "" {
			if len(pendingMembers) > 0 {
				pendingMembers = append(pendingMembers, state.ToolGroupMember{ThinkingMsg: m, ThinkingLive: thinkingStillWriting(m)})
			} else {
				thoughts = append(thoughts, m)
			}
		}
		if strings.TrimSpace(m.Text) != "" {
			settleThoughts()
			flushTools()
			var itemStats *state.TurnFooterStats
			isFooter := m == ec.footerTarget
			if isFooter {
				itemStats = ec.stats
			}
			b.items = appendReplyTranscriptItems(b.items, m, replyItemOpts{
				TopGap: b.gapBefore(12), Turn: ec.turn, UserSeq: ec.userSeq, IsLastRound: ec.isLastRound,
				ShowActions: isFooter && !ec.trailer, IsTurnTail: isNewest,
				StripFollowup: b.opts.StripFollowup, ReplyTransform: b.opts.ReplyTransform, Stats: itemStats,
			})
		}
		if len(m.ToolCalls) > 0 {
			appendToolCalls(m.Id, m.ToolCalls)
		}
	}
	settleThoughts()
	flushTools()
}

func (b *transcriptItemBuilder) emitUserMessage(m *state.ChatMessage, msgIdx, turn int) {
	// 先挂载落在隐藏 tool_result 等前序 seq 上的压缩行；若本条是在途新消息（Seq < 0），先发射全部历史已落盘压缩行防掉底闪跳。
	if m.Seq < 0 {
		b.emitRunsUpTo(math.MaxInt)
	} else if m.Seq > 0 {
		b.emitRunsUpTo(m.Seq - 1)
	}
	showTime := !m.Steered && m.Delivery == nil && m.Peer == nil && !m.CreatedAt.IsZero() && (b.prevMsgTime.IsZero() ||
		m.CreatedAt.Sub(b.prevMsgTime) >= timeSeparatorPause ||
		!kit.SameCalendarDay(b.prevMsgTime, m.CreatedAt))
	gap := float32(24)
	if m.Steered || m.Delivery != nil || cards.IsSpawnedReportDelivery(m) {
		gap = 10
	}
	if len(b.items) == 0 {
		gap = 0
	}
	b.items = append(b.items, state.TranscriptItem{
		Kind: state.ItemUser, Key: fmt.Sprintf("user-%d", m.Id), TopGap: gap,
		Turn: turn, Msg: m, IsLastUser: msgIdx == b.lastUserIdx, ShowTimeSep: showTime,
	})
	if !m.CreatedAt.IsZero() {
		b.prevMsgTime = m.CreatedAt
	}
	if m.Seq >= 0 {
		b.emitRunsUpTo(m.Seq)
	}
}

func (b *transcriptItemBuilder) emitAssistantSpan(
	seg []*state.ChatMessage, isFinalSegOfRound bool,
	turn, roundUserSeq int, isLastRound bool,
	roundStats *state.TurnFooterStats, footerTarget *state.ChatMessage, roundTrailer bool,
) int {
	subStart, maxSegSeq := 0, -1
	baseCtx := assistantSegEmitCtx{
		turn: turn, userSeq: roundUserSeq, isLastRound: isLastRound,
		stats: roundStats, footerTarget: footerTarget, trailer: roundTrailer,
	}
	for idx, tm := range seg {
		if tm.Seq > maxSegSeq {
			maxSegSeq = tm.Seq
		}
		cutSeq := -1
		if tm.Seq < 0 {
			cutSeq = math.MaxInt
		} else if tm.Seq > 0 {
			cutSeq = tm.Seq - 1
		}
		needRunCut := cutSeq >= 0 && b.hasPendingRunBefore(cutSeq)
		modelChanged := tm.Done && tm.ModelID != "" && b.lastCompletedModel != "" && b.lastCompletedModel != tm.ModelID
		if (needRunCut || modelChanged) && idx > subStart {
			b.emitAssistantSeg(seg[subStart:idx], baseCtx)
			subStart = idx
		}
		if needRunCut {
			b.emitRunsUpTo(cutSeq)
		}
		if modelChanged {
			b.items = append(b.items, state.TranscriptItem{
				Kind: state.ItemModelSwitch, Key: fmt.Sprintf("msw-%d-%s", tm.Id, tm.ModelID),
				TopGap: 10, Turn: turn, FromModel: b.lastCompletedModel, ToModel: tm.ModelID,
			})
		}
		if tm.Done && tm.ModelID != "" {
			b.lastCompletedModel = tm.ModelID
		}
	}
	if subStart < len(seg) {
		tailCtx := baseCtx
		tailCtx.isTailSeg = isLastRound && isFinalSegOfRound
		b.emitAssistantSeg(seg[subStart:], tailCtx)
	}
	if maxSegSeq >= 0 {
		if isFinalSegOfRound && roundTrailer && footerTarget != nil {
			return maxSegSeq
		}
		b.emitRunsUpTo(maxSegSeq)
	}
	return -1
}

func (b *transcriptItemBuilder) emitRound(roundStart, roundEnd, roundIdx, turn, roundUserSeq int) {
	roundItemsStart := len(b.items)
	var roundAssts []*state.ChatMessage
	for k := roundStart; k < roundEnd; k++ {
		if !b.messages[k].Mine {
			roundAssts = append(roundAssts, b.messages[k])
		}
	}
	roundStats := computeTurnStats(roundAssts)
	isLastRound := roundEnd == len(b.messages)
	footerTarget, roundTrailer := planRoundFooter(roundAssts, b.opts.Running, isLastRound)
	deferredRoundSeq := -1

	for k := roundStart; k < roundEnd; {
		m := b.messages[k]
		if m.Mine && !cards.IsBackgroundCommandDelivery(m) {
			b.emitUserMessage(m, k, turn)
			k++
			continue
		}
		segStart := k
		for k < roundEnd && (!b.messages[k].Mine || cards.IsBackgroundCommandDelivery(b.messages[k])) {
			if !b.messages[k].CreatedAt.IsZero() {
				b.prevMsgTime = b.messages[k].CreatedAt
			}
			k++
		}
		if def := b.emitAssistantSpan(b.messages[segStart:k], k == roundEnd, turn, roundUserSeq, isLastRound, roundStats, footerTarget, roundTrailer); def >= 0 {
			deferredRoundSeq = def
		}
	}
	if roundTrailer && footerTarget != nil {
		b.items = append(b.items, state.TranscriptItem{
			Kind: state.ItemFooter, Key: fmt.Sprintf("footer-%d", footerTarget.Id),
			TopGap: 6, Turn: turn, UserSeq: roundUserSeq, IsLastRound: isLastRound, Msg: footerTarget, TurnStats: roundStats,
		})
	}
	// 仅在最末已结算回合存在净文件变更时挂出唯一交付卡；运行中、停在未结算工具步或存在未返回子 Agent / 运行中一次性后台命令时不挂出。
	if isLastRound && !b.opts.Running && !b.opts.BlockingBg && len(roundAssts) > 0 && hasTurnFileChanges(roundAssts) {
		if settledMsg, ok := roundSettledForDelivery(b.messages[roundStart:roundEnd]); ok {
			b.items = append(b.items, state.TranscriptItem{
				Kind: state.ItemDelivery, Key: fmt.Sprintf("delivery-t%d-%d", turn, settledMsg.Id),
				TopGap: 8, Turn: turn, TurnMessages: roundAssts,
			})
		}
	}
	if deferredRoundSeq >= 0 {
		b.emitRunsUpTo(deferredRoundSeq)
	}
	for i := roundItemsStart; i < len(b.items); i++ {
		b.items[i].RoundIdx = roundIdx
	}
}

func buildTranscriptItemsInternal(messages []*state.ChatMessage, compactionRuns []session.CompactionRun, opts transcriptBuildOpts) []state.TranscriptItem {
	windowed := opts.WinEnd >= 0
	totalRounds := len(opts.RoundWeights)
	if windowed && totalRounds == 0 {
		totalRounds = countTranscriptRounds(messages)
	}
	lastUserIdx := -1
	for i := len(messages) - 1; i >= 0; i-- {
		if isHumanUserMsg(messages[i]) {
			lastUserIdx = i
			break
		}
	}
	b := &transcriptItemBuilder{
		messages:       messages,
		compactionRuns: compactionRuns,
		opts:           opts,
		jobDescs:       cards.CollectJobDescriptions(messages),
		lastUserIdx:    lastUserIdx,
		emittedRun:     make([]bool, len(compactionRuns)),
	}
	if windowed && opts.WinStart > 0 {
		step := kit.EarlierStepForWeights(opts.RoundWeights, opts.WinStart)
		if step <= 0 {
			step = min(opts.WinStart, kit.DefaultTranscriptWindowTurns)
		}
		b.items = append(b.items, state.TranscriptItem{
			Kind: state.ItemShowEarlier, Key: fmt.Sprintf("transcript-show-earlier-%d", opts.WinStart),
			Turn: -1, RoundIdx: -1, WindowHiddenCount: opts.WinStart, WindowStepCount: step,
		})
	}

	// 按非插话的用户消息切分完整回合；Steered 插话留在当前回合内不递增 turn、不切碎回合统计与唯一页脚。
	// 同时在相邻已完成助手回复切换模型时插入 ModelSwitchRow，并按 AfterSeq 挂载 CompactionRow。
	turn := 0
	for roundStart, roundIdx := 0, 0; roundStart < len(messages); roundIdx++ {
		roundEnd := roundStart + 1
		for roundEnd < len(messages) && !isRegularUserMsg(messages[roundEnd]) {
			roundEnd++
		}
		roundUserSeq := -1
		if isRegularUserMsg(messages[roundStart]) {
			turn++
			if messages[roundStart].Seq >= 0 {
				roundUserSeq = messages[roundStart].Seq
			} else {
				roundUserSeq = messages[roundStart].Id
			}
		}
		if windowed && roundIdx < opts.WinStart {
			skipTranscriptRound(messages[roundStart:roundEnd], compactionRuns, b.emittedRun, &b.prevMsgTime, &b.lastCompletedModel)
			roundStart = roundEnd
			continue
		}
		if windowed && roundIdx >= opts.WinEnd {
			break
		}
		b.emitRound(roundStart, roundEnd, roundIdx, turn, roundUserSeq)
		roundStart = roundEnd
	}
	if windowed && opts.WinEnd < totalRounds {
		step := kit.LaterStepForWeights(opts.RoundWeights, opts.WinEnd)
		if step <= 0 {
			step = min(totalRounds-opts.WinEnd, kit.DefaultTranscriptWindowTurns)
		}
		b.items = append(b.items, state.TranscriptItem{
			Kind: state.ItemShowLater, Key: fmt.Sprintf("transcript-show-later-%d", opts.WinEnd),
			TopGap: 12, Turn: -1, RoundIdx: -1, WindowHiddenCount: totalRounds - opts.WinEnd, WindowStepCount: step,
		})
		return b.items
	}
	for rIdx := range compactionRuns {
		if !b.emittedRun[rIdx] {
			cp := compactionRuns[rIdx]
			b.items = append(b.items, state.TranscriptItem{
				Kind: state.ItemCompaction, Key: "cmp-" + cp.ID, TopGap: 12, RoundIdx: -1, Compaction: &cp,
			})
		}
	}
	return appendTranscriptTailIfNeeded(b.items, messages, opts.Running, opts.HasStopTail, opts.HasIncompleteTodos)
}

type (
	replyRowMeta struct {
		showActions, isLastRound, isTurnTail, running bool
		userSeq                                       int
		stats                                         *state.TurnFooterStats
	}
	replyActionSig struct {
		show, last, run, hasStats bool
		userSeq                   int
		stats                     state.TurnFooterStats
	}
)

func replyActionSigOf(rm replyRowMeta) replyActionSig {
	sig := replyActionSig{show: rm.showActions, last: rm.isLastRound, run: rm.running, userSeq: rm.userSeq}
	if rm.stats != nil {
		sig.hasStats, sig.stats = true, *rm.stats
	}
	return sig
}

func snapReplyMeta(sn transcriptSnap, key string) replyRowMeta {
	item, _ := snapItemByKey(sn, key)
	return replyRowMeta{item.ShowActions, item.IsLastRound, item.IsTurnTail, sn.tail.running, item.UserSeq, item.TurnStats}
}

func snapItemByKey(sn transcriptSnap, key string) (state.TranscriptItem, bool) {
	for index := len(sn.items) - 1; index >= 0; index-- {
		if sn.items[index].Key == key {
			return sn.items[index], true
		}
	}
	return state.TranscriptItem{}, false
}

func makeReplyRevealCallback(readSnap func() transcriptSnap, rowKey string, msg *state.ChatMessage, lastReplyRevealed *ui.Signal[bool]) func(bool) {
	heldRev := false
	return func(rev bool) {
		sn := ui.Untrack(readSnap)
		isTail := snapReplyMeta(sn, rowKey).isTurnTail || (msg != nil && !msg.Done)
		if !rev {
			if isTail {
				heldRev = true
				kit.SetSignalIfChanged(lastReplyRevealed, false)
			}
			return
		}
		if isTail || (heldRev && !snapHasOtherTurnTailReply(sn, rowKey)) {
			heldRev = false
			kit.SetSignalIfChanged(lastReplyRevealed, true)
		}
	}
}
func snapItemHasTail(sn transcriptSnap, key string) bool {
	it, ok := snapItemByKey(sn, key)
	return ok && it.HasTail
}
func snapItemThinkingLive(sn transcriptSnap, key string) bool {
	it, ok := snapItemByKey(sn, key)
	return ok && it.ThinkingLive
}
func snapItemIsLastUser(sn transcriptSnap, key string) bool {
	it, ok := snapItemByKey(sn, key)
	return ok && it.IsLastUser
}
func snapHasOtherTurnTailReply(sn transcriptSnap, excludeKey string) bool {
	for i := len(sn.items) - 1; i >= 0; i-- {
		if it := sn.items[i]; it.Kind == state.ItemReply && it.IsTurnTail && it.Key != excludeKey {
			return true
		}
	}
	return false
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

// shouldSnapFollowOnInsert 在用户处于底端跟底态且列表新插入工具组/尾槽/交付卡时立即贴底，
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
	if vp.Returning || c.Now().Before(vp.HoldUntil) || vp.Slack > 0 || ui.Untrack(snapMemo.Get).hasLater {
		return false
	}
	return scrollSt == nil || !scrollSt.Scrolling()
}

// 用 GPU 渐变代替整层遮罩；输入框下方补实底避免消息从圆角底缝漏出，
// 且仅在滚离底部（away）时开启底部渐隐，避免停留在底端时腰斩状态行与工具胶囊。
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
