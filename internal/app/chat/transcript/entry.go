// entry.go 定义 transcript 原子业务包的控制器视图壳、窗格参数化入口与键作用域辅助。
package transcript

import (
	"math"
	"strings"
	"time"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/chat/composer"
	chatmd "plume/internal/app/chat/markdown"
	chatrun "plume/internal/app/chat/running"
	chattools "plume/internal/app/chat/tools"
	"plume/internal/app/chat/transcript/cards"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/theme"
)

// CardsHost 复用 cards.Host 契约（经 transcript 转发，满足 shell 导入白名单）。
type CardsHost = cards.Host

// VisiblePluginCards 汇总单帧虚拟列表视口内可见的外部插件卡片标识，供壳层驱动离屏 WebView 回收。
type VisiblePluginCards struct {
	CallIDs             map[string]struct{}
	DeliverySeqs        map[int]struct{}
	ConversationCardIDs map[string]struct{}
}

// PluginSlotsHost 封装对话流工具卡、投递行、回合页脚、回复动作、对话富卡片、状态胶囊与划词动作的插件窄回调契约。
type PluginSlotsHost struct {
	MatchToolCard          func(stateplugins.ToolCardReq) bool
	BuildToolCard          func(locales.Messages, stateplugins.ToolCardReq)
	MatchDeliveryRow       func(stateplugins.DeliveryRowReq) bool
	BuildDeliveryRow       func(locales.Messages, stateplugins.DeliveryRowReq)
	HasTurnFooter          func(sessionID string) bool
	BuildTurnFooter        func(sessionID string) bool
	BuildReplyActions      func(sessionID string) bool
	HasConversationCards   func(sessionID string) bool
	BuildConversationCards func(stateplugins.ConversationCardReq) bool
	TranscriptStatusGroups func(sessionID string, isChild bool, rounds []stateplugins.TranscriptRoundRef) []stateplugins.TranscriptStatusGroup
	BuildTranscriptStatus  func(locales.Messages, stateplugins.TranscriptStatusReq)
	SelectionActions       func(stateplugins.SelectionActionReq, locales.Messages) []stateplugins.SelectionActionItem
}

// Host 声明 transcript 包对跨业务域与外层控制器的显式回调依赖，取代隐式 state.Bus 访问。
type Host struct {
	Composer *composer.Host
	Markdown *chatmd.Host
	Running  *chatrun.Host
	Tools    *chattools.Host
	Cards    *cards.Host
	PluginSlotsHost

	AddQuote                                             func(rawText, from string)
	OpenMemoryPreview                                    func(path, title string)
	SyncSessionWindowDraft, OpenSession, ContinueSession func(string)
	RetryLastTurnFor, OpenHookRunsModal                  func(string)
	HasModalBackdropOpen, HasAnyOverlayOpen              func() bool
	StopSessionSteward                                   func(string)
	ContinueCurrent, StopSteward                         func()
	FocusPane                                            func(target *state.ChatPane)
	AttachFilePaths                                      func(cp *pane.ChatPane, paths []string)
	BuildBackdropLayer                                   func(scope string)
	BuildEnvironmentCard                                 func(sv *state.SessionView, width float32)
	RequestRevertMessage                                 func(cp *pane.ChatPane, m *state.ChatMessage, isLastUser bool)
	BeginInlineEdit, ForkAtMessage, SubmitInlineEdit     func(cp *pane.ChatPane, m *state.ChatMessage)
	CancelInlineEdit                                     func(m *state.ChatMessage)
	MediaThumbBitmapState                                func(path string, maxSide int) (*ui.Bitmap, bool)
	SyncVisiblePluginCards                               func(paneID, sessionID string, visible VisiblePluginCards)
	TaskProjection                                       TaskProjectionProvider
	OnOpenTask                                           func(sessionID, taskID string)
	OnStopTask                                           func(sessionID, taskID string)
	SelectedTaskID                                       func(sessionID string) string
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

// BuildChatPane 为当前激活窗格渲染主对话区（等价于 BuildChatPaneFor(a, h, a.ActivePane())）。
func BuildChatPane(a *state.App, h *Host) {
	newView(a, h).buildChatPaneFor(a.ActivePane())
}

// BuildChatPaneFor 为指定 ChatPane 渲染会话与键完全隔离的对话主窗格（供单屏、M1 双分屏与 M2 子会话复用）。
func BuildChatPaneFor(a *state.App, h *Host, cp *pane.ChatPane) {
	newView(a, h).buildChatPaneFor(cp)
}

// BuildThinkingBlock 为当前渲染窗格（优先当前窗口 RenderPane，回落 ActivePane）绘制思考过程块。
func BuildThinkingBlock(a *state.App, h *Host, sv *state.SessionView, m *state.ChatMessage, live bool) {
	cp := a.CurrentWindow().RenderPane
	if cp == nil {
		cp = a.ActivePane()
	}
	newView(a, h).buildThinkingBlockFor(sv, cp, m, live)
}

// BuildThinkingBlockFor 为指定 ChatPane 绘制可折叠思考过程块。
func BuildThinkingBlockFor(a *state.App, h *Host, sv *state.SessionView, cp *pane.ChatPane, m *state.ChatMessage, live bool) {
	newView(a, h).buildThinkingBlockFor(sv, cp, m, live)
}

// BuildTranscript 为当前激活窗格渲染消息流列表。
func BuildTranscript(a *state.App, h *Host, sv *state.SessionView) {
	newView(a, h).buildTranscriptForWithDock(sv, a.ActivePane(), nil, false)
}

// BuildTranscriptFor 为指定 ChatPane 渲染会话与键隔离的消息流列表。
func BuildTranscriptFor(a *state.App, h *Host, sv *state.SessionView, cp *pane.ChatPane) {
	newView(a, h).buildTranscriptForWithDock(sv, cp, nil, false)
}

// ObserveSelectionQuoteRootInput 将根指针事件分发到所有可见窗格的划词引用状态机。
func ObserveSelectionQuoteRootInput(a *state.App, ev ui.InputEvent) {
	newView(a, nil).observeSelectionQuoteRootInput(ev)
}

// ObserveSelectionQuotePopoutInput 将独立会话窗口的根指针事件分发到该窗口的划词引用状态机。
func ObserveSelectionQuotePopoutInput(a *state.App, sw *state.SessionPopoutWindow, ev ui.InputEvent) {
	newView(a, nil).observeSelectionQuotePopoutInput(sw, ev)
}

// ApplyCompactionProgressToView 将压缩阶段进度事件实时合入 SessionView.CompactionRuns（经 transcript 转发，满足 shell 导入白名单）。
func ApplyCompactionProgressToView(
	sv *state.SessionView,
	stage string,
	manual bool,
	via, reason string,
	attempt int,
	errText string,
	beforeMsgs, afterMsgs int,
	run *session.CompactionRun,
) {
	cards.ApplyCompactionProgressToView(sv, stage, manual, via, reason, attempt, errText, beforeMsgs, afterMsgs, run)
}

// HasRightDockedPlan 报告目标会话在宽屏下是否存在可停靠至右侧独立栏的活跃计划（经 transcript 转发，满足 shell 导入白名单）。
func HasRightDockedPlan(a *state.App, sv *state.SessionView) bool {
	return cards.HasRightDockedPlan(a, sv, "")
}
func paneID(cp *pane.ChatPane) string {
	if cp != nil {
		return cp.ID
	}
	return ""
}
func paneScopedKey(cp *pane.ChatPane, name string) string {
	if cp != nil {
		return cp.ScopedKey(name)
	}
	return name
}
func paneSessionID(cp *pane.ChatPane, sv *state.SessionView) string {
	if cp != nil && cp.SessionID != "" {
		return cp.SessionID
	}
	if sv != nil && sv.Id != "" {
		return sv.Id
	}
	return ""
}
func palInk(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Ink })
}
func palMuted(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.InkMuted })
}
func palFaint(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.InkFaint })
}
func palAccent(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Accent })
}
func palDanger(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Danger })
}
func palShell(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Shell })
}
func palLine(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Line })
}
func localeMsgsReader(c *ui.Context) func() locales.Messages {
	return func() locales.Messages { return locales.In(c.Locale()) }
}
func absFillStyles(extra ...s.Attr) []s.Attr {
	attrs := make([]s.Attr, 0, 5+len(extra))
	attrs = append(attrs, s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0))
	return append(attrs, extra...)
}

// syncPaneMarkdownOptions 将新分配的 Markdown 选项公开字段同步到窗格级槽位，
// 刻意跳过内部 sync.Mutex / sync.Map / atomic 字段以避免复制锁状态。
func syncPaneMarkdownOptions(dst, src *markdown.Options) {
	if dst == nil || src == nil || dst == src {
		return
	}
	dst.Theme = src.Theme
	dst.Extensions = src.Extensions
	dst.Reveal = src.Reveal
	dst.WrapCode = src.WrapCode
	dst.ShareSelection = src.ShareSelection
	dst.StripEmoji = src.StripEmoji
	dst.HardBreaks = src.HardBreaks

	dst.OnLink = src.OnLink
	dst.LinkMenu = src.LinkMenu
	dst.Preview = src.Preview
	dst.LinkIcon = src.LinkIcon
	dst.LinkIconRevision = src.LinkIconRevision
	dst.LinkColor = src.LinkColor
	dst.LinkTransition = src.LinkTransition

	dst.Anchor = src.Anchor
	dst.AnchorBlock = src.AnchorBlock
	dst.OnTask = src.OnTask
	dst.Resolve = src.Resolve
	dst.CodeLink = src.CodeLink
	dst.FileLink = src.FileLink
	dst.FileActionBar = src.FileActionBar

	dst.LoadImage = src.LoadImage
	dst.OnImageClick = src.OnImageClick
	dst.OpenImage = src.OpenImage
	dst.ImageScope = src.ImageScope
	dst.ResolveRevision = src.ResolveRevision
	dst.ResolveScope = src.ResolveScope

	dst.CodeBlock = src.CodeBlock
	dst.Code = src.Code
	dst.Math = src.Math
	dst.InlineMath = src.InlineMath
	dst.HTML = src.HTML
	dst.Block = src.Block
	dst.BlockKinds = src.BlockKinds
}

const userBubbleBudgetCapRunes = 600

// transcriptRoundWeightsCached 按轻量整型签名缓存每回合字符权重，避免滚动/切窗热路径全量重复 utf8.RuneCountInString 扫描。
func transcriptRoundWeightsCached(v *state.SessionView) []int {
	if v == nil || len(v.Messages) == 0 {
		return nil
	}
	sig := uint64(14695981039346656037)
	for _, m := range v.Messages {
		if m == nil {
			sig = kit.FnvMixUint64(sig, 0)
			continue
		}
		sig = kit.FnvMixBool(sig, m.Mine)
		sig = kit.FnvMixBool(sig, m.BubbleExpanded)
		sig = kit.FnvMixUint64(sig, uint64(m.Id))
		sig = kit.FnvMixUint64(sig, uint64(len(m.Text)))
		sig = kit.FnvMixUint64(sig, uint64(len(m.DisplayText)))
	}
	if v.RoundWeights.Valid && v.RoundWeights.Count == len(v.Messages) && v.RoundWeights.Sig == sig {
		return v.RoundWeights.Values
	}
	w := transcriptRoundWeights(v.Messages)
	v.RoundWeights.Valid = true
	v.RoundWeights.Sig = sig
	v.RoundWeights.Count = len(v.Messages)
	v.RoundWeights.Values = w
	return w
}

// transcriptRoundWeights 计算每个回合的有效展示字符权重，供双上限动态窗口在长文会话里自动收紧默认轮数。
func transcriptRoundWeights(messages []*state.ChatMessage) []int {
	if len(messages) == 0 {
		return nil
	}
	var weights []int
	for roundStart := 0; roundStart < len(messages); {
		roundEnd := roundStart + 1
		for roundEnd < len(messages) && !isRegularUserMsg(messages[roundEnd]) {
			roundEnd++
		}
		w := 0
		for k := roundStart; k < roundEnd; k++ {
			if m := messages[k]; m == nil {
				continue
			} else if m.Mine {
				r := utf8.RuneCountInString(m.SpokenText())
				if !m.BubbleExpanded && r > userBubbleBudgetCapRunes {
					r = userBubbleBudgetCapRunes
				}
				w += r
			} else {
				w += utf8.RuneCountInString(m.Text)
			}
		}
		weights, roundStart = append(weights, w), roundEnd
	}
	return weights
}

func isRegularUserMsg(m *state.ChatMessage) bool {
	return m != nil && m.Mine && !m.Steered && m.Delivery == nil && !cards.IsBackgroundCommandDelivery(m) && !cards.IsSpawnedReportDelivery(m)
}
func isHumanUserMsg(m *state.ChatMessage) bool {
	return isRegularUserMsg(m) && m.Delivery == nil && m.Peer == nil
}

// isRelayUserBubble 判断携带 Delivery 的用户侧消息是否应以用户气泡而非后台投递行呈现：
// 因为侧边聊天派单与 Steward 外部代管转话本质上是发往主会话的用户指令，需要保留气泡样式与来源标注；
// 而子智能体回报（plume.subagents）等后台交付走 BuildDeliveryRow 紧凑投递行。
func isRelayUserBubble(m *state.ChatMessage) bool {
	if m == nil {
		return false
	}
	if strings.TrimSpace(m.FromPlugin) == "plume.side-chat" {
		return true
	}
	return m.Delivery != nil && strings.EqualFold(strings.TrimSpace(m.Delivery.Kind), "steward")
}

// countTranscriptRounds 按与 buildTranscriptItemsInternal 一致的切轮规则统计会话总回合数。
func countTranscriptRounds(messages []*state.ChatMessage) (rounds int) {
	for i, m := range messages {
		if i == 0 || isRegularUserMsg(m) {
			rounds++
		}
	}
	return rounds
}

// skipTranscriptRound 在跳过窗外前置回合时轻量同步时间分隔、模型切换基准与已消费压缩行，不触发 Markdown 拆块解析。
func skipTranscriptRound(roundMsgs []*state.ChatMessage, compactionRuns []session.CompactionRun, emittedRun []bool, prevMsgTime *time.Time, lastCompletedModel *string) {
	maxSeq := -1
	for _, m := range roundMsgs {
		if m == nil {
			continue
		}
		if !m.CreatedAt.IsZero() {
			*prevMsgTime = m.CreatedAt
		}
		if !m.Mine && m.Done && m.ModelID != "" {
			*lastCompletedModel = m.ModelID
		}
		if m.Seq < 0 {
			maxSeq = math.MaxInt
		} else if m.Seq > maxSeq {
			maxSeq = m.Seq
		}
	}
	if maxSeq < 0 {
		return
	}
	for rIdx := range compactionRuns {
		if !emittedRun[rIdx] && compactionRuns[rIdx].AfterSeq >= 0 && compactionRuns[rIdx].AfterSeq <= maxSeq {
			emittedRun[rIdx] = true
		}
	}
}

// appendTranscriptTailIfNeeded 仅在窗口触及末尾时挂载运行行或停机/失败续写槽。
func appendTranscriptTailIfNeeded(items []state.TranscriptItem, messages []*state.ChatMessage, running, hasStopTail, hasIncompleteTodos bool) []state.TranscriptItem {
	var lastTurn []*state.ChatMessage
	for j := len(messages) - 1; j >= 0; j-- {
		if messages[j].Mine {
			if isRegularUserMsg(messages[j]) {
				break
			}
			continue
		}
		lastTurn = append([]*state.ChatMessage{messages[j]}, lastTurn...)
	}
	var lastReply *state.ChatMessage
	if len(lastTurn) > 0 {
		lastReply = lastTurn[len(lastTurn)-1]
	}
	needTail := running || hasStopTail || hasIncompleteTodos || (lastReply != nil && (!lastReply.Done || lastReply.Stopped || lastReply.Failed != ""))
	if !needTail {
		return items
	}
	return appendOrEmbedTranscriptTail(items, lastTurn, lastReply, running)
}

const (
	// tailDefaultTopGap 是尾槽紧跟在助手正文、工具组或状态卡片下方时的紧凑上间距，与 embedded-tail 一致。
	tailDefaultTopGap float32 = 6
	// tailAfterUserTopGap 是等待态运行指示行直接紧跟用户消息时的上间距，与首段 ItemReply 的 TopGap=12 对齐以消除切正文下坠。
	tailAfterUserTopGap float32 = 12
)

func newTranscriptTailItem(lastTurn []*state.ChatMessage, lastReply *state.ChatMessage, running bool) state.TranscriptItem {
	return newTranscriptTailItemWithGap(lastTurn, lastReply, running, tailDefaultTopGap)
}

func newTranscriptTailItemWithGap(lastTurn []*state.ChatMessage, lastReply *state.ChatMessage, running bool, topGap float32) state.TranscriptItem {
	return state.TranscriptItem{
		Kind:          state.ItemTail,
		Key:           "transcript-tail",
		TopGap:        topGap,
		RoundIdx:      -1,
		TurnMessages:  lastTurn,
		LastReplyMsg:  lastReply,
		SessionActive: running,
	}
}

// detachEmbeddedTail 将宿主行上内嵌的运行/续写尾槽拆出为独立 ItemTail，
// 同时清空宿主行的 TurnMessages/LastReplyMsg 防触发 ui.List 误判重建，保留 SessionActive 供工具组读取 tailLive。
func detachEmbeddedTail(item *state.TranscriptItem) (state.TranscriptItem, bool) {
	if item == nil || !item.HasTail {
		return state.TranscriptItem{}, false
	}
	tail := newTranscriptTailItem(item.TurnMessages, item.LastReplyMsg, item.SessionActive)
	item.HasTail = false
	item.TurnMessages = nil
	item.LastReplyMsg = nil
	return tail, true
}

func appendOrEmbedTranscriptTail(items []state.TranscriptItem, lastTurn []*state.ChatMessage, lastReply *state.ChatMessage, running bool) []state.TranscriptItem {
	topGap := tailDefaultTopGap
	if len(items) > 0 {
		switch items[len(items)-1].Kind {
		case state.ItemReply, state.ItemToolGroup, state.ItemThinking, state.ItemRetry:
			last := &items[len(items)-1]
			last.HasTail = true
			last.TurnMessages = lastTurn
			last.LastReplyMsg = lastReply
			last.SessionActive = running
			return items
		case state.ItemUser:
			topGap = tailAfterUserTopGap
		}
	}
	return append(items, newTranscriptTailItemWithGap(lastTurn, lastReply, running, topGap))
}

func snapPrecededByUser(sn transcriptSnap, key string) bool {
	for i := 1; i < len(sn.items); i++ {
		if sn.items[i].Key == key {
			return sn.items[i-1].Kind == state.ItemUser
		}
	}
	return false
}

func (rc *transcriptRowCtx) consumeReplyHandoff(m *state.ChatMessage, rowKey string) *chatrun.HandoffSnapshot {
	// tailHandoff 归属当前 transcript 实例且仅在渲染过活跃等待行后记录，因此首轮发送（即使 m.Id 在首帧已入 initialMsgIDs）也能平滑交接。
	if rc == nil || rc.tailHandoff == nil || m == nil || m.Done {
		return nil
	}
	if !snapPrecededByUser(ui.Untrack(rc.readSnap), rowKey) {
		return nil
	}
	snap, ok := rc.tailHandoff.Consume(m.Id)
	if !ok {
		return nil
	}
	return &snap
}

func recordVisiblePluginCardItem(it state.TranscriptItem, sessionID string, sv *state.SessionView, out *VisiblePluginCards) {
	switch it.Kind {
	case state.ItemToolGroup:
		for _, tc := range it.GroupMembers {
			if tc.Call != nil && tc.Call.Id != "" {
				out.CallIDs[tc.Call.Id] = struct{}{}
			}
		}
	case state.ItemUser:
		if it.Msg != nil && (it.Msg.Delivery != nil || cards.IsSpawnedReportDelivery(it.Msg)) && !isRelayUserBubble(it.Msg) && it.Msg.Seq >= 0 {
			out.DeliverySeqs[it.Msg.Seq] = struct{}{}
		}
	case state.ItemReply:
		if it.ReplyChunkIdx == 0 && it.Msg != nil && it.Msg.Delivery != nil && it.Msg.Seq >= 0 {
			out.DeliverySeqs[it.Msg.Seq] = struct{}{}
		}
	case state.ItemConversationCard:
		cardID := sessionID
		if cardID == "" && sv != nil {
			cardID = sv.UiKey()
		}
		if cardID != "" {
			out.ConversationCardIDs[cardID] = struct{}{}
		}
	}
}

func (a *view) syncVisiblePluginCardsForSnap(
	cp *pane.ChatPane,
	sid string,
	view *state.SessionView,
	listEl *ui.ListElement[state.TranscriptItem, string],
	items []state.TranscriptItem,
) {
	if a.host.SyncVisiblePluginCards == nil {
		return
	}
	vis := VisiblePluginCards{CallIDs: map[string]struct{}{}, DeliverySeqs: map[int]struct{}{}, ConversationCardIDs: map[string]struct{}{}}
	first, last := listEl.Visible()
	if last <= first {
		first, last = 0, len(items)
	}
	for i := max(0, first); i < min(len(items), last); i++ {
		recordVisiblePluginCardItem(items[i], sid, view, &vis)
	}
	a.host.SyncVisiblePluginCards(paneID(cp), sid, vis)
}
func boolFloat(b bool) float32 {
	if b {
		return 1
	}
	return 0
}
