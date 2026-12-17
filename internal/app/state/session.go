// session.go 定义会话视图与转录项，按目标会话解析模型、引擎和思考档位。
package state

import (
	"context"
	"fmt"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
	"plume/internal/ui/engines/markdown"
	"strings"
	"time"
)

func (v *SessionView) IsGroupOpen(key string) bool {
	if v == nil || v.GroupExpanded == nil {
		return false
	}
	return v.GroupExpanded[key]
}

func (v *SessionView) SetGroupOpen(key string, open bool) {
	if v == nil {
		return
	}
	if v.GroupExpanded == nil {
		v.GroupExpanded = map[string]bool{}
	}
	v.GroupExpanded[key] = open
}

func (v *SessionView) RecordUnreadIfAway() {
	if v == nil {
		return
	}
	v.TranscriptViewport.RecordUnreadIfAway()
}

// TranscriptViewport 封装单视口列表滚动、跟底弹簧、问题导航与划词引用态，供主窗与独立窗隔离滚动。
type TranscriptViewport struct {
	ListEl             *ui.ListElement[TranscriptItem, string]
	ScrollState        *ui.ScrollState
	FollowFlow         TranscriptFollowFlow
	Returning          bool
	ReturnEndAt        time.Time
	ReturnGoal         float32
	HoldUntil          time.Time
	SlackHoldUntil     time.Time
	Slack              float32
	OnHold             func()
	UnreadWhileAway    int
	QnavHovered        int
	QnavCenter         int
	QnavEngaged        bool
	QnavDismissed      bool
	QnavKeyboard       bool
	QnavLastCount      int
	SelQuote           SelectionQuoteState
	Window             kit.TranscriptWindow
	WindowTotalTurns   int
	WindowLeftBottom   bool
	PendingJumpMsgID   int
	PendingAnchorKey   string
	PendingScrollToEnd bool
	LastFadeViewH      float32
	WindowCacheValid   bool
	WindowCacheSig     uint64
	WindowCacheCount   int
	WindowCacheStart   int
	WindowCacheEnd     int
	WindowCacheTotal   int
	WindowCacheItems   []TranscriptItem
}

type ChatMessage struct {
	Id          int
	Seq         int
	Mine        bool
	Text        string
	DisplayText string
	// thinking 存模型的思考过程；thinkingOpen 控制展开/折叠，默认收起（对齐旧 Plume ThinkingBlock）。
	Thinking           string
	ThinkingOpen       bool
	ThinkingStartedAt  time.Time
	ThinkingDurationMs int64
	ThinkingScroll     *ui.ScrollState
	ThinkingPinned     bool
	// bubbleExpanded 控制超长用户消息（>14 行）折叠展开状态；以下字段缓存测字高度避免每帧重测。
	BubbleExpanded     bool
	BubbleMeasureText  string
	BubbleMeasureWidth float32
	BubbleMeasureSize  float32
	BubbleMeasuredH    float32
	// inlineEditing 与 inlineEditDraft 承载用户气泡原地编辑状态（对齐旧 Plume MessageEditor）。
	InlineEditing    bool
	InlineEditDraft  string
	InlineEditHandle ui.Element
	InlineEditFocus  bool
	// Images 存用户消息附带的图片块；FileRefs 存本地文件附件来源路径。
	Images   []llm.Content
	FileRefs []llm.FileAttachment
	// ToolCalls 存这一步助手调用的工具和配对结果；ToolImages 存工具结果图片；ToolsExpanded 保留向后兼容。
	ToolCalls     []*ToolCallEntry
	ToolImages    []llm.Content
	ToolsExpanded bool
	// FileChanges 存本轮外部执行引擎观测到的回合级文件变更快照，独立于 ToolCalls。
	FileChanges *llm.FileChangeRef
	// done 为假时回复还在流，用 markdown.Stream 画；Stream 承载单条消息的高频流式信号。
	Done   bool
	Stream *StreamSignals
	// pace 是这条回复每个字的放出时间线（对齐旧 Plume stream-pace.ts），换会话、重挂后接着原时间线演。
	Pace *anim.StreamPace
	// streamed 标记流式输出；replyRevealedOnce 淡入完成后切为块级虚拟化行。
	Streamed          bool
	RevealedPrefix    int
	ReplyRevealedOnce bool
	ReplyChunksText   string
	ReplyChunks       *markdown.PreparedDocument
	// stopped、failed 说明回复怎么结束的，画在回复下面。
	Stopped        bool
	Failed         string
	FailedHint     string
	FailedExpanded bool
	// Steered 标记运行中步骤边界插话；PersistError 标记引擎已受理但本地落盘失败；ClientID 保存原队列项 ID。
	Steered      bool
	PersistError string
	ClientID     string
	ModelID      string
	// retry 在请求重试等待期间非空，retries 保留本步完整重试留痕（对齐旧 Plume HiccupRow）。
	Retry         *llm.RetryNotice
	RetryExpanded bool
	Retries       []*RetryEntry
	CreatedAt     time.Time
	// sentAt 非零时是刚发出的气泡，播一次入场动效；从会话库读出来的没有。
	SentAt time.Time
	// 这一轮的计时，驱动运行行和回复下面的耗时；写入会话库后重启依然保留。
	StartedAt    time.Time
	FirstWordAt  time.Time
	FinishedAt   time.Time
	OutputTokens int
	Usage        *llm.Usage
	CopiedUntil  time.Time
	// Feedback 记录用户对助手回答的轻量反馈（0=无，1=赞，-1=踩）。
	Feedback int

	// runStartedAt 供运行行按视图时钟 c.Now 计本轮耗时（历史与单测可直接预设）。
	RunStartedAt time.Time
	// progressAt 记录本条流式消息最近一次收到文本或思考增量的时间，供文件签 300ms 停等窗使用。
	ProgressAt time.Time
	// M2 协作扩展元数据（普通人类/助手消息均保持零值）。
	Origin     string
	FromPlugin string
	AnsweredBy string
	Delivery   *session.RecordDeliveryMeta
	Peer       *session.RecordPeerMeta
}

func (m *ChatMessage) ReplyPrefix(now time.Time, reduced bool) (int, time.Time) {
	return anim.AdvanceReplyPrefix(&m.Pace, m.Text, m.Done, now, reduced)
}

// retryEntry 记录一次请求波动的完整生命周期（对齐旧 Plume HiccupRow）。
type RetryEntry struct {
	Outcome  string // "waiting" | "recovered" | "stopped" | "gave_up"
	Attempt  int
	MaxTries int
	Reason   string
	Detail   string
	Hint     string // "check-key" | "check-model" | ""
	Repeated int
	Deadline time.Time
	Expanded bool
}

// ProjectModelOverride 是模型菜单所需的最小项目级模型配置投影，避免反向依赖 workspace/project。
type ProjectModelOverride struct {
	DefaultModel      string
	Thinking          string
	FavoriteModels    []string
	HasFavoriteModels bool
}

// ExplicitSessionModelIDFor 返回会话自身、子会话父链、空白页草稿或项目配置显式指定的模型 ID；未显式指定返回空串。
func (a *App) ExplicitSessionModelIDFor(sessionID string) string {
	return a.explicitSessionModelIDDepth(sessionID, 0)
}

func (a *App) explicitSessionModelIDDepth(sessionID string, depth int) string {
	if sessionID != "" {
		if s, ok := a.FindSession(sessionID); ok {
			if s.Model != "" {
				return s.Model
			}
			if pid := s.ParentID(); pid != "" && pid != sessionID && depth < 4 {
				if pm := a.explicitSessionModelIDDepth(pid, depth+1); pm != "" {
					return pm
				}
			}
		}
	} else if a.Composer.DraftModelID != "" {
		return a.Composer.DraftModelID
	}
	if a.ProjectModelOverrideFor != nil {
		if cwd := a.SessionCWD(sessionID); cwd != "" {
			if pm := strings.TrimSpace(a.ProjectModelOverrideFor(cwd).DefaultModel); pm != "" {
				return pm
			}
		}
	}
	return ""
}

func (a *App) sessionModelIDFor(sessionID string) string {
	if id := a.ExplicitSessionModelIDFor(sessionID); id != "" {
		return id
	}
	return a.Prefs.Model
}

// defaultModelIndexForSession 按「会话独立记忆 -> 项目默认 -> 全局偏好 -> 网关默认 -> 首项」确定性解析模型下标，绝不读取全局 a.ModelIdx。
func (a *App) defaultModelIndexForSession(sessionID string) int {
	if len(a.Models) == 0 {
		return -1
	}
	if idx := a.ModelIndexByID(a.sessionModelIDFor(sessionID)); idx >= 0 {
		return idx
	}
	if idx := a.ModelIndexByID(a.Prefs.Model); idx >= 0 {
		return idx
	}
	if idx := a.ModelIndexByID("magpie/" + a.Gateway.DefaultModel); idx >= 0 {
		return idx
	}
	return 0
}

// ModelIndexForSession 解析目标会话应使用的模型下标：
// 显式指定了会话/草稿/项目模型时严格命中；非激活会话走确定性默认链防止跨屏串台；未显式指定模型的激活会话尊重当前 a.ModelIdx。
func (a *App) ModelIndexForSession(sessionID string) int {
	if len(a.Models) == 0 {
		return -1
	}
	if idx := a.ModelIndexByID(a.ExplicitSessionModelIDFor(sessionID)); idx >= 0 {
		return idx
	}
	if sessionID == a.ActiveSessionID() && a.ModelIdx >= 0 && a.ModelIdx < len(a.Models) {
		return a.ModelIdx
	}
	return a.defaultModelIndexForSession(sessionID)
}

// ThinkingEffortForSession 按目标会话、父级、项目与偏好解析思考档位。
func (a *App) ThinkingEffortForSession(sessionID string) llm.ThinkingEffort {
	return a.thinkingEffortForSessionDepth(sessionID, 0)
}

func (a *App) thinkingEffortForSessionDepth(sessionID string, depth int) llm.ThinkingEffort {
	if sessionID != "" {
		if s, ok := a.FindSession(sessionID); ok {
			if s.ThinkingEffort != "" {
				return parseThinkingEffort(s.ThinkingEffort, a.Prefs.ResolvedThinkingEffort())
			}
			if pid := s.ParentID(); pid != "" && pid != sessionID && depth < 4 {
				return a.thinkingEffortForSessionDepth(pid, depth+1)
			}
		}
	} else if raw := a.Composer.DraftThinkingEffort; raw != "" { // 草稿临时档位优先
		return parseThinkingEffort(raw, a.Prefs.ResolvedThinkingEffort())
	}
	if a.ProjectModelOverrideFor != nil {
		if cwd := a.SessionCWD(sessionID); cwd != "" {
			if pt := strings.TrimSpace(a.ProjectModelOverrideFor(cwd).Thinking); pt != "" {
				return parseThinkingEffort(pt, a.Prefs.ResolvedThinkingEffort())
			}
		}
	}
	if sessionID == "" && a.LastChosenThinkingEffort != "" { // 无项目覆写时，新会话继承最近一次显式选择的档位
		return parseThinkingEffort(a.LastChosenThinkingEffort, a.Prefs.ResolvedThinkingEffort())
	}
	return a.Prefs.ResolvedThinkingEffort()
}

func parseThinkingEffort(raw string, fallback llm.ThinkingEffort) llm.ThinkingEffort {
	if normalized := llm.NormalizeThinkingEffort(llm.ThinkingEffort(raw)); normalized != "" {
		return normalized
	}
	return fallback
}

// SyncSessionModelAndEffortOnSwitch 在切换会话或刷新网关后同步激活会话的模型下标与思考滑杆，不污染全局默认偏好。
func (a *App) SyncSessionModelAndEffortOnSwitch() {
	if idx := a.defaultModelIndexForSession(a.CurrentID); idx >= 0 {
		a.ModelIdx = idx
	}
	curEffort := a.ThinkingEffortForSession(a.CurrentID)
	options := kit.ThinkingOptions
	if len(a.Models) > 0 {
		m := a.CurrentComposerModel(a.ModelIdx)
		options = kit.ThinkingOptionsForModel(m.SupportsThinking, m.ThinkingOptions)
	}
	if ps := a.ActivePaneScope(); ps != nil {
		ps.ThinkingSliderVal = float64(kit.ThinkingOptionIndex(curEffort, options))
	}
	a.Signals.Notify(kit.DomainComposer, kit.DomainOverlays)
}

// ResetDraftModelSelection 清空空白页临时所选模型与思考档位；停留在空白页时立刻按项目/全局默认链重同步。
func (a *App) ResetDraftModelSelection() {
	changed := a.Composer.DraftModelID != "" || a.Composer.DraftThinkingEffort != ""
	a.Composer.DraftModelID = ""
	a.Composer.DraftThinkingEffort = ""
	if a.CurrentID == "" {
		a.SyncSessionModelAndEffortOnSwitch()
	} else if changed {
		a.Signals.Notify(kit.DomainComposer, kit.DomainOverlays)
	}
}

// ResolveSessionModel 解析可执行模型，已绑定的外部引擎不得静默回退到其他供应商。
func (a *App) ResolveSessionModel(id string) (ComposerModel, error) {
	idx := a.ModelIndexForSession(id)
	if id != "" {
		if summary, ok := a.FindSession(id); ok {
			return pluginapi.ResolveBoundModel(a.Models, idx, summary.HarnessID, summary.Model, summary.Owner)
		}
	}
	if idx < 0 {
		return ComposerModel{}, nil
	}
	return a.Models[idx], nil
}

// ModelForSession 供队列、续跑与重试在消费输入前检查目标模型。
func (a *App) ModelForSession(id string) (ComposerModel, bool) {
	model, err := a.ResolveSessionModel(id)
	return model, err == nil && model.Id != ""
}

// CanSubmitToSession 在输入框清空草稿前核对目标，用户主动发送时提示失效的引擎绑定。
func (a *App) CanSubmitToSession(id string) bool {
	model, err := a.ResolveSessionModel(id)
	if err != nil {
		a.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
		return false
	}
	return model.Id != "" && !a.SessionList.PendingDeletes[id]
}

// pendingModelResend 保存连接中/重试期间确认切换模型后的原位截断重发载荷，避免误入队列或丢失图片附件。
type PendingModelResend struct {
	MsgID   int
	Seq     int
	Text    string
	Images  []llm.Content
	ModelID string
}

// sessionView 是一个打开过的会话：消息、队列、在不在跑、滚到哪里。
type SessionView struct {
	// id 为空时是还没存进会话库的新对话。
	Id string
	// viewKey 是稳定的界面节点 key，避免新对话 adoptDraft 拿到正式 id 时重建整棵转录树。
	ViewKey  string
	Messages []*ChatMessage
	Queue    []session.QueueItem
	// QueueOpGen 在主线程每次乐观修改 Queue 时单调递增，防止后台写败回读快照覆盖后续新状态。
	QueueOpGen uint64
	// QueueNeedsResync 标记曾有旧世代写败或回读失败未能即时回滚，需在最新写胜收敛时按 SQLite 权威快照对账清零。
	QueueNeedsResync bool
	Loading          bool
	Truncating       bool
	// disposed 为真表示该会话视图已被删除或被切项目弃置，禁止在途回调再次重启新轮或复活会话。
	Disposed bool
	// cancel 不为 nil 时有一轮在跑，调用它停下这一轮。
	Cancel context.CancelFunc
	// titleCancel 在删除或弃置会话时取消后台自动标题请求，正常首轮收尾时不取消它。
	TitleCancel context.CancelFunc
	// pendingSendNow 在用户点「现在就发」打断当前轮后立刻接着发出。
	PendingSendNow *session.QueueItem
	// pendingResend 在连接/等重试期间确认切换模型后，等待旧轮收尾并原位截断重发。
	PendingResend *PendingModelResend
	// LastStop 记录本会话最近一轮非正常结束的原因，供转录尾部 ResumeRow 精确呈现。
	LastStop *session.TurnStop
	// CompactionRuns 记录展示在转录流中的压缩状态行；Compacting 防止并发重复压缩或压缩期间启动新轮。
	CompactionRuns     []session.CompactionRun
	Compacting         bool
	ContextEstimate    *session.ContextEstimate
	ContextMemExpanded bool

	TranscriptViewport
	GroupExpanded      map[string]bool
	QueueDragID        string
	QueueDragFrom      int
	QueueDragTo        int
	QueueDragStartY    float32
	QueueDragDeltaY    float32
	QueueDragging      bool
	ActiveToolStep     string
	LastToolName       string
	LastToolSummary    string
	LastToolFinishedAt time.Time
	TurnRun            TurnRunMetrics
	PermOverride       agent.PermissionMode
	TouchedFiles       map[string]bool
	// transcriptCache / RoundWeights 按轻量签名缓存虚拟列表与回合权重，避免每帧全量扫描。
	TranscriptCacheValid bool
	TranscriptCacheSig   uint64
	TranscriptCacheCount int
	TranscriptCacheItems []TranscriptItem
	RoundWeights         struct {
		Valid  bool
		Sig    uint64
		Count  int
		Values []int
	}
	NativeUI     SessionNativeUIStates
	TurnVersions map[int]*TurnVersionHistory
}

// TurnVersionHistory 保存单回合通过重新生成产生的多版本助手回复快照与当前激活版本下标。
type TurnVersionHistory struct {
	Versions [][]*ChatMessage
	Active   int
}

// uiKey 返回当前 sessionView 在转录列表与滚动条上的稳定 key：
// 同一新对话从草稿落盘拿到正式 id 时保持不变，切换不同 sessionView 时变化。
func (v *SessionView) UiKey() string {
	if v == nil {
		return ""
	}
	if v.ViewKey == "" {
		if v.Id != "" {
			v.ViewKey = v.Id
		} else {
			v.ViewKey = fmt.Sprintf("draft-%p", v)
		}
	}
	return v.ViewKey
}

type RevertConfirmState struct {
	SessionID string
	Seq       int
	Preview   string
	Restore   string
}

// modelFactory 按网关和模型 id 给出一轮用的模型，测试里换成假的。
type ModelFactory func(gateway magpie.Gateway, modelID string) agent.Model

// transcriptFollowFlow 跟踪转录内容长高速率，对齐 Electron useFollowBottom.ts 的自适应刚度公式
// （FLOW_TAU=800ms、CHASE_LAG=36px、TAU_MIN=12ms、TAU_MAX=60ms、BOOST=1400）：
// 慢速逐行输出时给更柔和的长周期（~430ms）把每行台阶连成平缓上移；高速突发输出时自动收紧周期（最低 120ms）不落后。
type TranscriptFollowFlow struct {
	LastMaxY float32
	Amount   float64
	At       time.Time
	Since    time.Time
	Anim     ui.Animation
	// chaseOmega 是正在输出的回复这一帧第一级弹簧的刚度（1/ms，见 buildGrowingReply），chaseAt 是它记下的时刻：
	// 有它时列表跟底弹簧就是第二级，刚度 2·chaseOmega，和 Electron 的两级弹簧一致。
	ChaseOmega float64
	ChaseAt    time.Time
}

type RateSample struct {
	At    time.Time
	Chars int
}

type TranscriptItemKind int

const (
	ItemUser TranscriptItemKind = iota
	ItemThinking
	ItemToolGroup
	ItemRetry
	ItemReply
	// ItemFooter 为收尾句后仍有本轮工作时单独成行的页脚。
	ItemFooter
	// ItemDelivery 为最末已完成回合的文件交付卡。
	ItemDelivery
	ItemPlanApproval
	ItemTodoCard
	ItemConversationCard
	ItemTail
	// ItemAgentStatus 为主会话对话流上下文尾部的独立稳定状态行（Key 仅绑定 sessionKey）。
	ItemAgentStatus
	ItemCompaction
	ItemModelSwitch
	// ItemSlack 为贴底收起时的虚拟垫底行，避免把 List 最小高度撑破视口。
	ItemSlack
	ItemShowEarlier
	ItemShowLater
)

// turnFooterStats 汇总一轮对话的墙钟耗时、纯出字耗时、请求数与输出 token（对齐旧 Plume turns.ts TurnStats）。
type TurnFooterStats struct {
	TotalDuration  time.Duration
	ModelDuration  time.Duration
	DecodeDuration time.Duration
	OutputTokens   int
	RequestCount   int
}

type TranscriptItem struct {
	Kind              TranscriptItemKind
	Key               string
	TopGap            float32
	Turn              int
	RoundIdx          int
	WindowHiddenCount int
	WindowStepCount   int
	Msg               *ChatMessage
	ReplyDoc          *markdown.PreparedDocument
	ReplyChunkIdx     int
	IsLastUser        bool
	ShowTimeSep       bool
	GroupKey          string
	GroupMembers      []ToolGroupMember
	ShowActions       bool
	IsTurnTail        bool
	IsLastRound       bool
	UserSeq           int
	TurnStats         *TurnFooterStats
	ThinkingLive      bool
	HasTail           bool           // 将运行行/续写槽直接嵌在当前末尾内容行底部，确保 ui.List.glideToEnd 跟踪本行增长
	TurnMessages      []*ChatMessage // 供末尾状态槽计算运行行与暂停/失败续写状态
	LastReplyMsg      *ChatMessage   // 供末尾状态槽追踪流式进度与失败/停止状态
	SessionActive     bool
	Compaction        *session.CompactionRun
	FromModel         string
	ToModel           string
}

type ModelSwitchConfirmState struct {
	SessionID string
	ModelIdx  int
	ModelID   string
	ModelName string
}

// CloseThinkingTimer 在思考阶段结束时固化耗时毫秒数，防止后续阶段继续累加。
func CloseThinkingTimer(msg *ChatMessage) {
	if msg != nil && !msg.ThinkingStartedAt.IsZero() && msg.ThinkingDurationMs == 0 {
		msg.ThinkingDurationMs = max(int64(1), time.Since(msg.ThinkingStartedAt).Milliseconds())
	}
}

// IsSessionStewardActive 同时查询全局与目标会话的可信代管归属，以只读查询避免未落库会话触发本地化错误污染语言依赖。
func (a *App) IsSessionStewardActive(sessionID string) bool {
	if a.IsStewardActiveNow() {
		return true
	}
	if a == nil || a.RT == nil || a.RT.Data == nil || a.RT.Data.Store == nil || sessionID == "" {
		return false
	}
	rows, err := a.RT.Data.Store.ListWithChildren(context.Background(), sessionID)
	return err == nil && len(rows) > 0 && rows[0].ID == sessionID && rows[0].Steward != ""
}

// NotifyApprovalDesktop 按单次调用/请求标识去重发送桌面审批或人工请求通知，防止同一调用重入重复刷屏。
func (a *App) NotifyApprovalDesktop(sessionID, dedupKey, title, body string) {
	if a == nil || a.Host.NotifyDesktop == nil {
		return
	}
	targetID, ok := a.ResolveDesktopNotifySessionID(sessionID)
	if !ok {
		return
	}
	key := strings.TrimSpace(dedupKey)
	if key != "" {
		scopedKey := targetID + "\x00" + key
		if a.Host.NotifiedApprovalKeys == nil {
			a.Host.NotifiedApprovalKeys = map[string]bool{}
		}
		if a.Host.NotifiedApprovalKeys[scopedKey] {
			return
		}
		if len(a.Host.NotifiedApprovalOrder) >= 256 {
			for _, old := range a.Host.NotifiedApprovalOrder[:64] {
				delete(a.Host.NotifiedApprovalKeys, old)
			}
			a.Host.NotifiedApprovalOrder = append([]string(nil), a.Host.NotifiedApprovalOrder[64:]...)
		}
		a.Host.NotifiedApprovalKeys[scopedKey] = true
		a.Host.NotifiedApprovalOrder = append(a.Host.NotifiedApprovalOrder, scopedKey)
	}
	a.Host.NotifyDesktop(targetID, title, body)
}

// AnyRunning 返回是否存在任意正在执行模型轮次的会话或草稿。
func (a *App) AnyRunning() bool {
	if a.Draft != nil && a.Draft.Cancel != nil {
		return true
	}
	for _, view := range a.Views {
		if view != nil && view.Cancel != nil {
			return true
		}
	}
	return false
}

// NeedsKeepAwake 返回当前是否存在正在执行的对话轮次、运行中的独立后台任务或托管项目脚本。
func (a *App) NeedsKeepAwake() bool {
	if a == nil {
		return false
	}
	if a.AnyRunning() {
		return true
	}
	if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.BgJobs != nil && a.RT.Ext.BgJobs.HasAnyRunning() {
		return true
	}
	return len(a.AgentRuntime.RunningScripts) > 0
}

// HasActiveUpdateTasks 返回是否存在正在运行的 AI 对话、独立后台任务、托管脚本或活跃终端会话，
// 用于在「重启后更新」二次确认弹窗中决定是否提示用户重启将中断进行中的任务。
func (a *App) HasActiveUpdateTasks() bool {
	if a == nil {
		return false
	}
	if a.NeedsKeepAwake() {
		return true
	}
	return a.Host.HasActiveTerminals != nil && a.Host.HasActiveTerminals()
}

// SyncKeepAwake 根据防休眠策略档位与运行态（含主对话与活跃后台任务）同步系统保活锁。
func (a *App) SyncKeepAwake() {
	want := a.Prefs.KeepAwakeEnabled() && a.NeedsKeepAwake()
	wantDisplay := want && a.Prefs.KeepAwakeDisplayEnabled()
	if want == a.Host.KeepAwakeActive && wantDisplay == a.Host.KeepAwakeDisplayActive {
		return
	}
	a.Host.KeepAwakeActive = want
	a.Host.KeepAwakeDisplayActive = wantDisplay
	if a.Host.SetKeepAwake != nil {
		a.Host.SetKeepAwake(want, wantDisplay)
	}
}
