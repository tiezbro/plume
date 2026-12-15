// turn_engine.go 定义统一零特权执行引擎接口 TurnEngine、外部运行器后端契约以及内置 DefaultHarnessEngine 实装。
package engine

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/plugin/harness"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/extproviders"
)

// CompactRequest 描述通过 TurnEngine 执行会话上下文压缩的统一入参。
type CompactRequest struct {
	SessionID    string
	CWD          string
	ModelID      string
	Note         string
	Reason       string
	WindowTokens int
	Manual       bool
	IdleOnly     bool
	LastReqAt    time.Time
	AfterSeq     int
	RunID        string
	ProviderID   string
	Pricing      *llm.ModelPricing
	OnCompaction func(session.CompactionRun)
	OnProgress   func(agent.CompactionProgress)
}

// CompactResult 描述通过 TurnEngine 完成一次上下文压缩后的结构化产出。
type CompactResult struct {
	Compacted bool
	Run       session.CompactionRun
	Estimate  *session.ContextEstimate
}

// TurnEngine 是内置默认代理与外部插件执行引擎共同实现的统一零特权执行契约。
type TurnEngine interface {
	AgentID() string
	ModelMode() pluginapi.EngineModelMode
	Capabilities() pluginapi.EngineCapabilities
	RunTurn(ctx context.Context, k *agent.Kernel, req agent.TurnRequest, cb agent.TurnCallbacks) (agent.TurnResult, error)
	SteerTurn(ctx context.Context, sessionID, turnID, prompt string) error
	CancelTurn(ctx context.Context, sessionID, turnID string) error
	CompactSession(ctx context.Context, req CompactRequest) (CompactResult, error)
	GenerateTitle(ctx context.Context, sessionID, firstText string) (string, error)
	RunOneshotText(ctx context.Context, sessionID, cwd, modelID, systemPrompt, userPrompt string) (string, pluginapi.EngineTurnUsage, error)
	OnSessionTruncated(ctx context.Context, sessionID string, keptTurns int) error
	OnSessionForked(ctx context.Context, srcSessionID, dstSessionID string, keptTurns int) error
	OnSessionDeleted(ctx context.Context, sessionID string) error
}

// Runner 解耦 plugin/engine 与插件运行时，直接共享 pkg/pluginapi 零依赖值类型，杜绝中间镜像胶水。
type Runner interface {
	ResolveEngine(agentID string) (pluginID, engineID string, ok bool)
	BindTurnToolContext(turnID, pluginID, engineID string, instanceGen uint64, tc *agent.ToolContext)
	UnbindTurnToolContext(turnID string)
	RunEngineTurn(ctx context.Context, pluginID string, req pluginapi.EngineTurnRequest, onEvent func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error)
	SteerEngineTurn(ctx context.Context, pluginID string, req pluginapi.EngineTurnSteerRequest) (accepted bool, message string, err error)
	CancelEngineTurn(pluginID, turnID, sessionID, reason string) error
}

// MCPBridge 由支持按回合暴露宿主本地 HTTP MCP 工具桥的运行器可选实现。
type MCPBridge interface {
	BindTurnMCPBridge(
		sessionID, turnID, pluginID string,
		instanceGen uint64,
		isTopLevel, readOnly, planMode bool,
		nativeTools []string,
		tc *agent.ToolContext,
	) (pluginapi.EngineMCPServer, bool, error)
	UnbindTurnMCPBridge(sessionID, turnID string)
	DeleteSessionMCPBridge(sessionID string)
}

// SessionResetter 由支持按会话清理全部插件持久化 session_store 的运行器可选实现。
type SessionResetter interface {
	ClearPluginSessionStore(ctx context.Context, sessionID string) error
}

// PluginSessionResetter 由支持仅清理目标插件 session_store 绑定的运行器可选实现（混合历史截断复位专用）。
type PluginSessionResetter interface {
	ClearPluginSessionStoreForPlugin(ctx context.Context, pluginID, sessionID string) error
}

// InstanceGenProvider 由支持查询插件活跃实例单调代际号的运行器可选实现。
type InstanceGenProvider interface {
	InstanceGen(pluginID string) uint64
}

// AgentRegistryProvider 由持有已注册一等公民 AgentRegistry 的运行器可选实现。
type AgentRegistryProvider interface {
	AgentRegistry() *extproviders.AgentRegistry
}

// DefaultHarnessCapabilities 返回内置 plume.default-harness 的标准能力矩阵（复用 pkg/pluginapi 单一事实源）。
func DefaultHarnessCapabilities() pluginapi.EngineCapabilities {
	return pluginapi.DefaultHarnessCapabilities()
}

// DefaultHarnessEngine 将内置 plume.default-harness 适配为统一 TurnEngine 实现。
// 费用统计完全由 DefaultHarness 内部按步调用 Kernel.RecordSpend 完成，本适配器绝不重复计费。
type DefaultHarnessEngine struct {
	kernel        *agent.Kernel
	model         agent.Model
	providerID    string
	modelID       string
	pricing       *llm.ModelPricing
	recomputePerm func(cwd string) (agent.PermissionMode, bool)
}

// NewDefaultHarnessEngine 构造内置默认代理执行引擎。
func NewDefaultHarnessEngine(k *agent.Kernel, model agent.Model, providerID, modelID string, pricing *llm.ModelPricing) *DefaultHarnessEngine {
	return &DefaultHarnessEngine{
		kernel:     k,
		model:      model,
		providerID: strings.TrimSpace(providerID),
		modelID:    strings.TrimSpace(modelID),
		pricing:    pricing,
	}
}

// WithRecomputePerm 绑定 OverrideCWD 后的项目权限重算回调，确保内置引擎与外部引擎保持一致的目录级权限收紧。
func (e *DefaultHarnessEngine) WithRecomputePerm(fn func(cwd string) (agent.PermissionMode, bool)) *DefaultHarnessEngine {
	if e != nil {
		e.recomputePerm = fn
	}
	return e
}

var _ TurnEngine = (*DefaultHarnessEngine)(nil)

func (e *DefaultHarnessEngine) AgentID() string { return extproviders.DefaultHarnessID }
func (e *DefaultHarnessEngine) ModelMode() pluginapi.EngineModelMode {
	return pluginapi.EngineModelModeHostModels
}
func (e *DefaultHarnessEngine) Capabilities() pluginapi.EngineCapabilities {
	return DefaultHarnessCapabilities()
}

// RunTurn 委托给内置 DefaultHarness 执行多步推理循环（由其内部按步计费与落盘）。
func (e *DefaultHarnessEngine) RunTurn(ctx context.Context, k *agent.Kernel, req agent.TurnRequest, cb agent.TurnCallbacks) (agent.TurnResult, error) {
	if e == nil {
		return agent.TurnResult{UserSeq: -1, ReplySeq: -1}, errors.New("default harness engine unavailable")
	}
	target := k
	if target == nil {
		target = e.kernel
	}
	if req.RecomputePermission == nil && e.recomputePerm != nil {
		req.RecomputePermission = e.recomputePerm
	}
	return harness.NewDefaultHarness(target).RunTurn(ctx, e.model, req, cb)
}

// SteerTurn 将运行中插话推送到内核 DeliveryBus，由 DefaultHarness 在下个步骤边界消费。
func (e *DefaultHarnessEngine) SteerTurn(_ context.Context, sessionID, _ string, prompt string) error {
	if e == nil || e.kernel == nil {
		return errors.New("default harness kernel unavailable")
	}
	sid, text := strings.TrimSpace(sessionID), strings.TrimSpace(prompt)
	if sid == "" || text == "" {
		return errors.New("sessionId and prompt are required")
	}
	e.kernel.DeliveryBus().PushSteered(sid, session.QueueItem{
		ID:        NextTurnID("steer", sid),
		Text:      text,
		Steered:   true,
		CreatedAt: time.Now().UnixMilli(),
	})
	return nil
}

// CancelTurn 为内置引擎的取消入口（实际取消由调用方取消 RunTurn 的 context 驱动）。
func (e *DefaultHarnessEngine) CancelTurn(_ context.Context, _, _ string) error { return nil }

// CompactSession 委托内置 DefaultHarness 执行会话上下文压缩。
func (e *DefaultHarnessEngine) CompactSession(ctx context.Context, req CompactRequest) (CompactResult, error) {
	if e == nil || e.kernel == nil {
		return CompactResult{}, errors.New("default harness kernel unavailable")
	}
	pricing := req.Pricing
	if pricing == nil {
		pricing = e.pricing
	}
	res, err := harness.NewDefaultHarness(e.kernel).Compact(ctx, e.model, harness.CompactOptions{
		SessionID:    req.SessionID,
		WindowTokens: req.WindowTokens,
		Manual:       req.Manual,
		IdleOnly:     req.IdleOnly,
		Note:         req.Note,
		Reason:       req.Reason,
		LastReqAt:    req.LastReqAt,
		ProviderID:   cmp.Or(strings.TrimSpace(req.ProviderID), e.providerID),
		ModelID:      cmp.Or(strings.TrimSpace(req.ModelID), e.modelID),
		Pricing:      pricing,
		OnCompaction: req.OnCompaction,
		OnProgress:   req.OnProgress,
	})
	if err != nil {
		return CompactResult{}, err
	}
	return CompactResult{Compacted: res.Compacted, Run: res.Run, Estimate: res.Record.Estimate}, nil
}

// GenerateTitle 经统一 workflow.GenerateTitleTextWithMeta 生成并清洗会话标题，同时按真实用量记账。
func (e *DefaultHarnessEngine) GenerateTitle(ctx context.Context, sessionID, firstText string) (string, error) {
	if e == nil || e.model == nil {
		return "", errors.New("default harness model unavailable")
	}
	ctx = cmp.Or(ctx, context.Background())
	var recordSpend workflow.TitleSpendRecorder
	if e.kernel != nil {
		recordSpend = func(rctx context.Context, rsid, rprov, rmdl string, rpr *llm.ModelPricing, reply llm.Message) {
			// 单次标题生成记账失败不覆盖标题文本返回。
			_ = e.kernel.RecordSpend(rctx, agent.SpendRecordFromReply(rsid, rprov, rmdl, rpr, reply))
		}
	}
	return workflow.GenerateTitleTextWithMeta(ctx, e.model, sessionID, firstText, e.providerID, e.modelID, e.pricing, recordSpend)
}

// RunOneshotText 直连宿主 LLM 完成单轮无历史纯文本生成（不写对话消息），并在返回用量时单次记账。
func (e *DefaultHarnessEngine) RunOneshotText(ctx context.Context, sessionID, _, modelID, systemPrompt, userPrompt string) (string, pluginapi.EngineTurnUsage, error) {
	if e == nil || e.model == nil {
		return "", pluginapi.EngineTurnUsage{}, errors.New("default harness model unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	msgs := []llm.Message{{
		Role:      llm.RoleUser,
		Content:   []llm.Content{{Type: "text", Text: userPrompt}},
		Timestamp: time.Now().UnixMilli(),
	}}
	var (
		reply llm.Message
		err   error
	)
	if rich, ok := e.model.(agent.RichModel); ok {
		noRetry := llm.NoRetryPolicy()
		reply, err = rich.StreamWithOptions(ctx, msgs, llm.StreamOptions{
			System:    systemPrompt,
			Thinking:  llm.ThinkingOff,
			Retry:     &noRetry,
			SessionID: strings.TrimSpace(sessionID),
		}, llm.StreamCallbacks{})
	} else {
		reply, err = e.model.Stream(ctx, msgs, func(string) {})
	}
	var usage pluginapi.EngineTurnUsage
	if reply.Usage != nil {
		usage = pluginapi.EngineTurnUsage{
			InputTokens:      max(0, reply.Usage.Input),
			OutputTokens:     max(0, reply.Usage.Output),
			CacheReadTokens:  max(0, reply.Usage.CacheRead),
			CacheWriteTokens: max(0, reply.Usage.CacheWrite),
		}
		if e.kernel != nil && strings.TrimSpace(sessionID) != "" {
			// 单次文本生成失败也按实际已产生 token 记账；落盘错误不覆盖主返回。
			_ = e.kernel.RecordSpend(ctx, agent.SpendRecordFromReply(sessionID, e.providerID, cmp.Or(strings.TrimSpace(modelID), e.modelID), e.pricing, reply))
		}
	}
	if err != nil {
		return "", usage, err
	}
	return strings.TrimSpace(reply.Text()), usage, nil
}

// OnSessionTruncated 为内置无状态代理的空操作钩子（SQLite 已同步截断）。
func (e *DefaultHarnessEngine) OnSessionTruncated(_ context.Context, _ string, _ int) error {
	return nil
}

// OnSessionForked 为内置无状态代理的空操作钩子（SQLite 已同步复制记录）。
func (e *DefaultHarnessEngine) OnSessionForked(_ context.Context, _, _ string, _ int) error {
	return nil
}

// OnSessionDeleted 为内置无状态代理的空操作钩子。
func (e *DefaultHarnessEngine) OnSessionDeleted(_ context.Context, _ string) error { return nil }

// RuntimeBackend 抽象 *pluginruntime.Runtime 暴露的外部引擎底层能力，零中间结构体直接复用 pkg/pluginapi 值类型。
type RuntimeBackend interface {
	ResolveEngineProvider(agentID string) (string, string, bool)
	BindTurnToolContext(turnID, pluginID, engineID string, instanceGen uint64, tc *agent.ToolContext)
	UnbindTurnToolContext(turnID string)
	RunEngineTurn(ctx context.Context, pluginID string, req pluginapi.EngineTurnRequest, onEvent func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error)
	SteerEngineTurn(ctx context.Context, pluginID string, req pluginapi.EngineTurnSteerRequest) (bool, string, error)
	CancelEngineTurn(pluginID, turnID, sessionID, reason string) error
	BindTurnMCPBridge(
		sessionID, turnID, pluginID string,
		instanceGen uint64,
		isTopLevel, readOnly, planMode bool,
		nativeTools []string,
		tc *agent.ToolContext,
	) (pluginapi.EngineMCPServer, bool, error)
	UnbindTurnMCPBridge(sessionID, turnID string)
	DeleteSessionMCPBridge(sessionID string)
	ClearPluginSessionStore(ctx context.Context, sessionID string) error
	ClearPluginSessionStoreForPlugin(ctx context.Context, pluginID, sessionID string) error
	InstanceGen(pluginID string) uint64
	AgentRegistry() *extproviders.AgentRegistry
}

var (
	_ RuntimeBackend        = (*pluginruntime.Runtime)(nil)
	_ Runner                = (*RuntimeRunner)(nil)
	_ MCPBridge             = (*RuntimeRunner)(nil)
	_ SessionResetter       = (*RuntimeRunner)(nil)
	_ PluginSessionResetter = (*RuntimeRunner)(nil)
	_ InstanceGenProvider   = (*RuntimeRunner)(nil)
	_ AgentRegistryProvider = (*RuntimeRunner)(nil)
)

// RuntimeRunner 直接零拷贝包装 pluginruntime.Runtime，满足 Runner 及全部扩展契约。
type RuntimeRunner struct{ rt RuntimeBackend }

// NewRuntimeRunner 将 *pluginruntime.Runtime 包装为标准零拷贝 Runner；rt 为 nil 时返回 nil。
func NewRuntimeRunner(rt *pluginruntime.Runtime) Runner {
	if rt == nil {
		return nil
	}
	return &RuntimeRunner{rt: rt}
}

// NewRuntimeRunnerFromBackend 供无头测试通过自定义 RuntimeBackend 构造零拷贝 Runner。
func NewRuntimeRunnerFromBackend(b RuntimeBackend) Runner {
	if b == nil {
		return nil
	}
	return &RuntimeRunner{rt: b}
}

func (r *RuntimeRunner) ResolveEngine(agentID string) (string, string, bool) {
	return r.rt.ResolveEngineProvider(agentID)
}
func (r *RuntimeRunner) BindTurnToolContext(id, pluginID, engineID string, instanceGen uint64, tc *agent.ToolContext) {
	r.rt.BindTurnToolContext(id, pluginID, engineID, instanceGen, tc)
}
func (r *RuntimeRunner) UnbindTurnToolContext(id string) { r.rt.UnbindTurnToolContext(id) }
func (r *RuntimeRunner) ClearPluginSessionStore(ctx context.Context, sid string) error {
	return r.rt.ClearPluginSessionStore(ctx, sid)
}
func (r *RuntimeRunner) ClearPluginSessionStoreForPlugin(ctx context.Context, pid, sid string) error {
	return r.rt.ClearPluginSessionStoreForPlugin(ctx, pid, sid)
}
func (r *RuntimeRunner) SteerEngineTurn(ctx context.Context, pid string, req pluginapi.EngineTurnSteerRequest) (bool, string, error) {
	return r.rt.SteerEngineTurn(ctx, pid, req)
}
func (r *RuntimeRunner) CancelEngineTurn(pid, tid, sid, reason string) error {
	return r.rt.CancelEngineTurn(pid, tid, sid, reason)
}
func (r *RuntimeRunner) BindTurnMCPBridge(sid, tid, pid string, gen uint64, top, ro, plan bool, tools []string, tc *agent.ToolContext) (pluginapi.EngineMCPServer, bool, error) {
	return r.rt.BindTurnMCPBridge(sid, tid, pid, gen, top, ro, plan, tools, tc)
}
func (r *RuntimeRunner) UnbindTurnMCPBridge(sid, tid string) { r.rt.UnbindTurnMCPBridge(sid, tid) }
func (r *RuntimeRunner) DeleteSessionMCPBridge(sid string)   { r.rt.DeleteSessionMCPBridge(sid) }
func (r *RuntimeRunner) InstanceGen(pid string) uint64       { return r.rt.InstanceGen(pid) }
func (r *RuntimeRunner) AgentRegistry() *extproviders.AgentRegistry {
	return r.rt.AgentRegistry()
}
func (r *RuntimeRunner) RunEngineTurn(ctx context.Context, pid string, req pluginapi.EngineTurnRequest, onEv func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
	return r.rt.RunEngineTurn(ctx, pid, req, onEv)
}
