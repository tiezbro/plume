// types.go 定义代理模型、轮次请求/回调/结果、权限档位、审批请求、工具接口与 ToolContext 核心契约。
package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"plume/internal/core/agent/compaction"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/guard"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/core/agent/runtime/diagnostics"
	"plume/internal/core/agent/runtime/wakeups"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/core/workspace/resources"
	"plume/internal/core/workspace/scratch"
)

// ErrTurnInterrupted 标记应用生命周期结束导致的停轮，区别于用户主动停止。
var ErrTurnInterrupted = errors.New("application interrupted the turn")

// Model 是一轮用到的基础模型调用，`llm.Anthropic` 实现它，测试里换成假的。
type Model interface {
	Stream(ctx context.Context, history []llm.Message, onText func(string)) (llm.Message, error)
}

// RichModel 是支持思考块、图片、工具定义、系统提示词和重试通知的模型接口，`llm.Anthropic` 实现它。
type RichModel interface {
	StreamWithOptions(ctx context.Context, history []llm.Message, opts llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error)
}

// PromptConfig 承载单轮对话所需的个性化、预设继承、临时目录与环境信息。
type PromptConfig struct {
	Tone               prompt.Tone
	CustomInstructions string
	ScratchDir         string
	ModelName          string
	ReadOnly           bool
	Shell              *prompt.ShellInfo
	ParentID           string
	IsSubsession       bool
	IsSidechat         bool
	IsStewarded        bool // 插件代管会话时禁止向模型注入 choices 交互选择卡提示词
}

// TurnRequest 描述一轮对话的输入、工作区边界、权限档、审批与人工交互入口。
type TurnRequest struct {
	SessionID           string
	TurnID              string
	Text                string
	DisplayText         string
	Attachments         []llm.Content
	FileRefs            []llm.FileAttachment
	Delivery            *session.RecordDeliveryMeta
	Origin              string // 消息来源（如 "child" / "background"），独立于 Delivery 避免误标 Synthetic
	FromPlugin          string // 来源插件 ID（如 "plume.side-chat"），独立于 Delivery 透传给气泡与落盘
	InterruptedPrev     bool   // 本轮是否由用户主动打断上一轮（「现在就发」）触发
	PanelContext        string // 主线程发轮前拍齐的右侧面板动态状态快照（<workspace_panel_state>），仅随本轮消息副本注入，不写入静态 SystemPrompt
	Continue            bool
	Options             llm.StreamOptions
	Scope               workspace.Scope
	Permission          PermissionMode
	PermissionTightened bool // 项目配置已收紧权限时禁止在计划批准时自动提权至 auto
	RecomputePermission func(cwd string) (PermissionMode, bool)
	Approver            Approver
	HumanRequester      workflow.HumanRequester
	LaunchPlanSession   workflow.PlanSessionLauncher
	OnPlanApproved      func(enableAuto bool)
	MaxSteps            int
	DisableTools        bool
	ToolFilter          SessionToolFilter
	ProviderID          string
	ModelID             string
	Pricing             *llm.ModelPricing
	Prompt              PromptConfig
	WindowTokens        int
	Waiters             guard.PendingWaiters
	ConsumeSteered      func() (session.QueueItem, func(), bool)
	RemoveQueueItem     func(itemID string)
}

// CompactionProgress 透出压缩阶段进度事件，便于上层直接订阅而无需额外引入 compaction 子包。
type CompactionProgress = compaction.ProgressEvent

// InterruptedTurnNotice 透出用户主动打断上一轮时的标准上下文说明，供外部执行引擎统一复用。
const InterruptedTurnNotice = delivery.InterruptedBeforeNoteText

// ShouldScheduleIdleCompaction 按窗口大小与阶梯定价分档判断是否达到空闲热缓存预压水位（≥75% 分档有效输入）。
func ShouldScheduleIdleCompaction(windowTokens, usedTokens int, pricing *llm.ModelPricing) bool {
	budget := compaction.ComputeBudgetWithTiers(windowTokens, compaction.PricingTiers(pricing))
	return compaction.ShouldIdleCompact(usedTokens, budget)
}

// TurnCallbacks 接收一轮多步对话中的流式增量、工具起止、插话与上下文压缩通知。
type TurnCallbacks struct {
	OnStepStart          func(step int, replySeq int)
	OnStepSaved          func(step int, replySeq int)
	OnSteered            func(item session.QueueItem, seq int)
	OnDelivery           func(text string, meta *session.RecordDeliveryMeta, seq int)
	OnCompaction         func(run session.CompactionRun)
	OnCompactionProgress func(ev compaction.ProgressEvent)
	OnContextEstimate    func(est session.ContextEstimate)
	OnText               func(string)
	OnThinking           func(string)
	OnReset              func()
	OnToolUseStart       func(id, name string)
	OnToolUseDelta       func(id, partialJSON string)
	OnToolUse            func(llm.Content)
	OnToolStart          func(call llm.Content)
	OnToolOutputDelta    func(id, chunk string)
	OnToolDone           func(call llm.Content, result llm.Content)
	OnRetry              func(llm.RetryNotice)
	OnWarning            func(string)
}

// TurnResult 返回本轮写入数据库的首条用户序号、最后一条助手序号、停下原因与最终回复。
type TurnResult struct {
	UserSeq  int
	ReplySeq int
	Steps    int
	Stop     session.TurnStop
	Reply    llm.Message
}

// TurnLifecycle 由扩展层注入，承载每轮动态工具过滤、上下文绑定、记忆令牌列表与 9 事件生命周期钩子。
type TurnLifecycle struct {
	FilterTools      func(defs []llm.ToolDefinition, metas []prompt.ToolMeta, sessionID, cwd string) ([]llm.ToolDefinition, []prompt.ToolMeta)
	PrepareModelCtx  func(ctx context.Context, sessionID string) context.Context
	MemoryFiles      func(sessionID, cwd string) []session.MemoryFileToken
	OnSessionStart   func(ctx context.Context, sessionID, cwd, permMode string, resumed bool)
	BeforeUserPrompt func(ctx context.Context, sessionID, turnID, cwd, permMode, text string) (blocked bool, reason string)
	OnStop           func(ctx context.Context, sessionID, turnID, cwd, permMode string) (shouldContinue bool, note string)
	OnStopFailure    func(ctx context.Context, sessionID, turnID, cwd, permMode, reason string)
	OnCompacted      func(sessionID string)
	OnStepRetry      func(sessionID string)
}

// PermissionMode 控制工具执行与命令沙箱的审批档位。
type PermissionMode string

const (
	PermissionAsk  PermissionMode = "ask"  // 请求批准：改文件与非只读命令均询问，命令跑只读沙箱
	PermissionAuto PermissionMode = "auto" // 帮我批准：风险操作与越界/提权询问，命令跑工作区写沙箱
	PermissionFull PermissionMode = "full" // 完全访问：不进沙箱，仅保护 Plume 数据目录与密钥
)

// NormalizePermissionMode 把未知取值回落到默认档「帮我批准」。
func NormalizePermissionMode(mode PermissionMode) PermissionMode {
	switch mode {
	case PermissionAsk, PermissionAuto, PermissionFull:
		return mode
	default:
		return PermissionAuto
	}
}

// ApprovalDecision 是人在审批卡上的回应。
type ApprovalDecision string

// DecisionDeny、DecisionAllowOnce 与 DecisionAlwaysAllow 定义用户对工具审批请求的三种裁决结果。
const (
	DecisionDeny        ApprovalDecision = "deny"
	DecisionAllowOnce   ApprovalDecision = "allow_once"
	DecisionAlwaysAllow ApprovalDecision = "always_allow"
)

// ApprovalRequest 描述一张需要人工确认的审批卡内容。
type ApprovalRequest struct {
	RecordAnswerer func(string)    `json:"-"`
	ID             string          `json:"id,omitempty"`
	CallID         string          `json:"callId,omitempty"`
	SessionID      string          `json:"sessionId,omitempty"`
	ToolName       string          `json:"toolName,omitempty"`
	Title          string          `json:"title,omitempty"`
	Summary        string          `json:"summary,omitempty"`
	Reason         string          `json:"reason,omitempty"`
	Detail         string          `json:"detail,omitempty"`
	DiffPath       string          `json:"diffPath,omitempty"`
	DiffOld        string          `json:"diffOld,omitempty"`
	DiffNew        string          `json:"diffNew,omitempty"`
	Subject        string          `json:"subject,omitempty"`
	Plugin         string          `json:"plugin,omitempty"`    // 提出方命名空间：空表示核心，非空表示对应插件/内置工具集
	ToolInput      json.RawMessage `json:"toolInput,omitempty"` // 当前工具调用原始/改写后入参，供外层审批护栏与 PermissionRequest 钩子核验
	AllowAlways    bool            `json:"allowAlways,omitempty"`
	IsEscalation   bool            `json:"isEscalation,omitempty"` // 显式标记提权审批，任何外层 tool.approve 钩子均不可改为放行
	MustAskHuman   bool            `json:"mustAskHuman,omitempty"` // 显式标记强制人工确认（如凭据红线、持久化写入、高危警示），独立于提权语义且不可被钩子或永久授权绕过
}

// Approver 由宿主界面实现：阻塞等待人在审批卡上作答或 ctx 取消。
type Approver func(ctx context.Context, req ApprovalRequest) (ApprovalDecision, error)

// ToolOutput 是单个工具执行完返回给循环的结果与展示元数据。
type ToolOutput struct {
	Content        string
	Images         []llm.Content
	IsError        bool
	Status         string // "stopped" | "denied" | ""
	Summary        string
	DiffPath       string
	DiffOld        string
	DiffNew        string
	Changes        *llm.FileChangeRef
	Details        json.RawMessage
	Terminate      string // "done" 表示工具要求立即静默结束本轮不再生成新正文
	SkipRepetition bool   // 参数缺失或 JSON 畸形导致跳过执行时置真，不计入重复死循环统计。
}

// ToolContext 为一次工具调用提供工作区边界、权限档、审批、资源路由与只读会话库访问。
type ToolContext struct {
	AnsweredBy          string
	SessionID           string
	TurnID              string
	CallID              string
	IsTopLevel          bool
	Scope               workspace.Scope
	Permission          PermissionMode
	PermissionTightened bool // 为 true 表示本轮权限曾被未信任工作区或策略收紧，严禁因 Plan 批准静默提权至 PermissionAuto
	EffectiveReadOnly   bool // 计划模式开启或继承自父会话时为 true，本体强拒写工具并锁死只读沙箱
	DisableAlwaysAllow  bool // 为 true 时本轮禁止命中已有永久授权，也禁止新增永久授权（如 turn_only 收紧态）
	OnOutput            func(chunk string)
	Store               *session.Store
	Scratch             *scratch.Manager
	Artifacts           *scratch.ArtifactStore
	Resources           *resources.Router
	FileChanges         *filechanges.Manager
	BgJobs              *bgjobs.Manager
	Wakeups             *wakeups.Manager
	Diagnostics         *diagnostics.Store
	HasTool             func(name string) bool
	HumanRequester      workflow.HumanRequester
	LaunchPlanSession   workflow.PlanSessionLauncher
	OnPlanApproved      func(enableAuto bool)
	SoloToolCall        bool
	CurrentToolInput    json.RawMessage // 当前正在执行的工具入参（含应用 UpdatedToolInput 后的最新值）
	UpdatedToolInput    json.RawMessage // PreToolUse 钩子改写后的工具入参（可选）
	approver            Approver
	alwaysStore         *AlwaysAllowStore
	alwaysMu            *sync.Mutex
	alwaysAllow         map[string]bool
	toolFilter          SessionToolFilter
	observer            diagnostics.Observer
	registry            *Registry
	hooks               []Hook
}

// AskHuman 通过 30 分钟非审批通道向用户发问或提交计划，不经权限模式、alwaysAllow 与审批钩子。
func (tc *ToolContext) AskHuman(ctx context.Context, req workflow.HumanRequest) (workflow.HumanResponse, error) {
	if tc == nil || tc.HumanRequester == nil {
		return workflow.HumanResponse{}, fmt.Errorf("human request channel unavailable")
	}
	if req.ID == "" {
		req.ID = newApprovalID()
	}
	if req.SessionID == "" {
		req.SessionID = tc.SessionID
	}
	if req.CallID == "" {
		req.CallID = tc.CallID
	}
	resp, err := tc.HumanRequester(ctx, req)
	tc.AnsweredBy = resp.AnsweredBy
	return resp, err
}

// EmitOutput 向界面推送工具执行期间的增量输出。
func (tc *ToolContext) EmitOutput(chunk string) {
	if tc != nil && tc.OnOutput != nil && chunk != "" {
		tc.OnOutput(chunk)
	}
}

// Approve 请求人工审批；按 Order 执行 tool.approve 洋葱链（plume.approval 默认 order=1000），
// 并强校验提权、显式 MustAskHuman 与写 Plume 数据目录硬不变量、原 Reason/Detail 不可隐藏不变量及永久授权名单。
func (tc *ToolContext) Approve(ctx context.Context, req ApprovalRequest) (bool, error) {
	dec, err := tc.ApproveDecision(ctx, req)
	return dec == DecisionAllowOnce || dec == DecisionAlwaysAllow, err
}

// ApproveDecision 请求人工审批并返回最终裁决（deny / allow_once / always_allow），完整保留洋葱钩子与安全不变量。
func (tc *ToolContext) ApproveDecision(ctx context.Context, req ApprovalRequest) (ApprovalDecision, error) {
	answerers := make(chan string, 1)
	req.RecordAnswerer = func(pluginID string) {
		select {
		case answerers <- pluginID:
		default:
		}
	}
	decision, err := tc.approveDecisionWithHooks(ctx, req)
	select {
	case tc.AnsweredBy = <-answerers:
	default:
	}
	return decision, err
}

// SetApprover 注入审批回调，供脱离默认主循环的受控调用与跨包单测配置人工审批卡。
func (tc *ToolContext) SetApprover(fn Approver) {
	if tc != nil {
		tc.approver = fn
	}
}

// SetRegistry 绑定工具与钩子注册表，供独立调用 ToolContext.Approve 时感知实时生效的 tool.approve 钩子链。
func (tc *ToolContext) SetRegistry(reg *Registry) {
	if tc != nil {
		tc.registry = reg
	}
}

// SetHooks 显式注入审批阶段使用的钩子快照（用于脱离主循环的单测或受控调用）。
func (tc *ToolContext) SetHooks(hooks []Hook) {
	if tc != nil {
		tc.hooks = append([]Hook(nil), hooks...)
	}
}

func (tc *ToolContext) effectiveHooks() []Hook {
	if tc == nil {
		return nil
	}
	if tc.registry != nil {
		return SortHooksStable(tc.registry.Hooks())
	}
	return SortHooksStable(tc.hooks)
}

// ToolMetadataProvider 由工具按需实现，声明所属插件、内置身份与行为类别，用于确定性工具排序与提示词点名。
type ToolMetadataProvider interface {
	Meta() prompt.ToolMeta
}

// TopLevelOnlyTool 由仅允许顶层会话（非子会话、非侧聊独立会话）暴露的工具实现。
type TopLevelOnlyTool interface {
	TopLevelOnly() bool
}

// InputAwareReadOnlyTool 由只读性取决于具体调用入参的工具按需实现（例如 lsp 区分查询与 rename、mcp_call 区分只读与写工具）。
type InputAwareReadOnlyTool interface {
	ReadOnlyForInput(input json.RawMessage) bool
}

// Tool 是内置或外部扩展工具统一实现的 Go 接口。
type Tool interface {
	Definition() llm.ToolDefinition
	// ReadOnly 为真时，相邻的只读工具调用会在循环中自动并发执行。
	ReadOnly() bool
	Execute(ctx context.Context, tc *ToolContext, input json.RawMessage) ToolOutput
}

// CompactInput 承载 context.compact before 阶段只读快照，供外部策略提供自定义压缩建议。
type CompactInput struct {
	SessionID    string                `json:"sessionId,omitempty"`
	Manual       bool                  `json:"manual,omitempty"`
	IdleOnly     bool                  `json:"idleOnly,omitempty"`
	Note         string                `json:"note,omitempty"`
	Reason       string                `json:"reason,omitempty"`
	WindowTokens int                   `json:"windowTokens,omitempty"`
	Messages     []llm.Message         `json:"messages,omitempty"`
	Effective    []llm.Message         `json:"effective,omitempty"`
	PrevKeptFrom int                   `json:"prevKeptFrom,omitempty"`
	PrevHeadLen  int                   `json:"prevHeadLen,omitempty"`
	Record       session.ContextRecord `json:"record"`
}

// CompactSuggestion 描述 context.compact before 钩子的自定义压缩建议；Handled=false 表示交由本体压缩器执行。
type CompactSuggestion struct {
	Handled bool
	Keep    int
	Summary string
	Head    []llm.Message
	Via     string
	Views   map[string][]string
}

// CompactOutcome 承载 context.compact after 阶段可观察的最终压缩结论。
type CompactOutcome struct {
	SessionID string `json:"sessionId,omitempty"`
	Manual    bool   `json:"manual,omitempty"`
	IdleOnly  bool   `json:"idleOnly,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Compacted bool   `json:"compacted"`
	Via       string `json:"via,omitempty"`
	KeptFrom  int    `json:"keptFrom,omitempty"`
	Before    int    `json:"before,omitempty"`
	After     int    `json:"after,omitempty"`
	FromHook  bool   `json:"fromHook,omitempty"`
	Error     string `json:"error,omitempty"`
}

func newApprovalID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "apr-" + hex.EncodeToString(b[:])
}

type sessionIDContextKey struct{}

// WithSessionID 在 ctx 中绑定会话 ID，使 BeforeModel 等钩子在多会话并发时精准匹配所属会话。
func WithSessionID(ctx context.Context, sessionID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, sessionIDContextKey{}, strings.TrimSpace(sessionID))
}

// SessionIDFromContext 从 ctx 中取出由 WithSessionID 绑定的会话 ID。
func SessionIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(sessionIDContextKey{}).(string)
	return strings.TrimSpace(v)
}
