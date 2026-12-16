// plugin_engine.go 实现包装外部插件执行引擎的 PluginTurnEngine 与 3.A.2 严格三段前置执行序。
package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/core/workspace/scratch"
)

// ActiveRun 描述正在运行中的外部引擎回合句柄，供插话与协作投递定位。
type ActiveRun struct {
	TurnID         string
	PluginID       string
	EngineID       string
	SessionID      string
	PermissionMode string
	ReadOnly       bool
	Acc            *TurnAcc
}

// ActiveRunHooks 提供注册/反注册活跃外部引擎回合的回调。
type ActiveRunHooks struct {
	Register   func(ActiveRun)
	Unregister func(ActiveRun)
}

// PluginEngineConfig 描述构造外部插件执行引擎实例所需的上下文、纯后端依赖与窄回调。
type PluginEngineConfig struct {
	Runner        Runner
	Model         ModelSpec
	AgentID       string
	PluginID      string
	EngineID      string
	ModelMode     pluginapi.EngineModelMode
	Capabilities  pluginapi.EngineCapabilities
	NativeTools   []string
	Deps          Deps
	Resets        *ResetTracker
	Barrier       *SessionSyncBarrier
	ActiveHooks   ActiveRunHooks
	OnTitle       func(ctx context.Context, store *session.Store, sid, title string)
	RecomputePerm func(cwd string) (agent.PermissionMode, bool)
	StepSoftLimit int
	SteerTimeout  time.Duration
}

// PluginTurnEngine 将外部插件引擎包装为标准零特权 TurnEngine。
type PluginTurnEngine struct {
	cfg PluginEngineConfig
}

// NewPluginTurnEngine 构造外部插件执行引擎实例，自动补齐 AgentID、ModelMode 与能力矩阵默认值。
func NewPluginTurnEngine(cfg PluginEngineConfig) *PluginTurnEngine {
	if cfg.AgentID == "" {
		cfg.AgentID = cmp.Or(strings.TrimSpace(cfg.Model.AgentID), strings.TrimSpace(cfg.Model.ProviderID))
	}
	if cfg.ModelMode == "" {
		cfg.ModelMode = cfg.Model.EngineMeta().EffectiveModelMode()
	}
	if cfg.Capabilities == (pluginapi.EngineCapabilities{}) && cfg.Model.Capabilities != (pluginapi.EngineCapabilities{}) {
		cfg.Capabilities = cfg.Model.Capabilities
	}
	if cfg.NativeTools == nil && cfg.Model.NativeTools != nil {
		cfg.NativeTools = slices.Clone(cfg.Model.NativeTools)
	}
	if cfg.PluginID == "" || cfg.EngineID == "" {
		if cfg.Runner != nil {
			if pid, eid, ok := cfg.Runner.ResolveEngine(cmp.Or(cfg.AgentID, cfg.Model.ProviderID)); ok {
				cfg.PluginID, cfg.EngineID = pid, eid
			}
		}
	}
	if cfg.Runner != nil && (cfg.Capabilities == (pluginapi.EngineCapabilities{}) || cfg.ModelMode == "" || cfg.NativeTools == nil) {
		if regProv, ok := cfg.Runner.(AgentRegistryProvider); ok && regProv != nil && regProv.AgentRegistry() != nil {
			if info, found := regProv.AgentRegistry().FindAgent(cfg.AgentID); found {
				if cfg.Capabilities == (pluginapi.EngineCapabilities{}) {
					cfg.Capabilities = info.Capabilities
				}
				if cfg.ModelMode == "" {
					cfg.ModelMode = info.ModelMode
				}
				if cfg.NativeTools == nil && info.NativeTools != nil {
					cfg.NativeTools = slices.Clone(info.NativeTools)
				}
			}
		}
	}
	return &PluginTurnEngine{cfg: cfg}
}

var _ TurnEngine = (*PluginTurnEngine)(nil)

func (e *PluginTurnEngine) AgentID() string                            { return e.cfg.AgentID }
func (e *PluginTurnEngine) ModelMode() pluginapi.EngineModelMode       { return e.cfg.ModelMode }
func (e *PluginTurnEngine) Capabilities() pluginapi.EngineCapabilities { return e.cfg.Capabilities }

// RunTurn 严格按 3.A.2 三段前置顺序执行外部引擎回合：
// ① 入口分配唯一 turnID；
// ② 执行 Kernel.RunBeforePromptSubmit（允许阻断或动态改写 req.Scope.CWD）；
// ③ 按最终确定的 finalCWD 复算收紧权限与 turn_only 门控、获取 BeginPromptFor(finalCWD) 变更锁并绑定 mcpbridge。
func (e *PluginTurnEngine) RunTurn(ctx context.Context, k *agent.Kernel, req agent.TurnRequest, cb agent.TurnCallbacks) (result agent.TurnResult, runErr error) {
	result = agent.TurnResult{UserSeq: -1, ReplySeq: -1}
	store := e.resolveStore(k)
	turnID := strings.TrimSpace(req.TurnID)
	if turnID == "" {
		turnID = NextTurnID("eng", req.SessionID)
	}
	req.TurnID = turnID
	defer func() {
		if result.Stop.Reason == "" && runErr != nil {
			_, reason, detail, _ := ResolveStopOutcome(ctx, pluginapi.EngineTurnResult{}, runErr)
			result.Stop = PersistTurnStop(ctx, store, req.SessionID, reason, detail)
		}
		if k == nil || result.Stop.Reason == "" || result.Stop.Reason == session.StopReasonDone {
			return
		}
		if notify := k.TurnLifecycle().OnStopFailure; notify != nil {
			const stopFailureNotifyTimeout = 10 * time.Second
			notifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopFailureNotifyTimeout)
			defer cancel()
			notify(notifyCtx, req.SessionID, req.TurnID, req.Scope.CWD, string(agent.NormalizePermissionMode(req.Permission)), string(result.Stop.Reason))
		}
	}()
	fail := func(err error) (agent.TurnResult, error) {
		result.Stop = PersistTurnStop(ctx, store, req.SessionID, session.StopReasonError, err.Error())
		return result, err
	}
	if e == nil || e.cfg.Runner == nil {
		return fail(errors.New("plugin engine runner unavailable"))
	}
	pluginID, engineID, ok := e.resolveTarget()
	if !ok {
		return fail(fmt.Errorf("plugin engine provider %q not found", cmp.Or(e.cfg.AgentID, e.cfg.Model.ProviderID)))
	}

	// ② 执行 Kernel.RunBeforePromptSubmit（允许阻断或改写 req.Scope.CWD）。
	origCWD := strings.TrimSpace(req.Scope.CWD)
	initPerm := agent.NormalizePermissionMode(req.Permission)
	var promptAppendCtx string
	if k != nil {
		extraCtx, blockReason, blocked := k.RunBeforePromptSubmit(ctx, &req, initPerm)
		if blocked {
			result.Stop = k.FinishTurnStop(ctx, req.SessionID, session.StopReasonError, blockReason)
			return result, nil
		}
		promptAppendCtx = extraCtx
	}

	// ③ 按最终确定的 finalCWD 计算收紧权限、turn_only 提权门控，随后执行外部引擎回合；
	// 若在 Plan 只读回合中同会话批准了计划，回合收束后自动衔接至多 1 次可写续跑回合以恢复 FileObserver 并解锁外部引擎。
	finalCWD := strings.TrimSpace(req.Scope.CWD)
	effPerm := initPerm
	if e.cfg.RecomputePerm != nil && finalCWD != "" && finalCWD != origCWD {
		rePerm, reTight := e.cfg.RecomputePerm(finalCWD)
		if rePerm != "" {
			effPerm = rePerm
		}
		if reTight || effPerm != initPerm {
			req.PermissionTightened = true
		}
	}
	effPerm = EnforceTurnOnlyPermission(e.cfg.Capabilities, effPerm, req.PermissionTightened)
	req.Permission = effPerm
	req.Approver = WrapTurnOnlyApprover(e.cfg.Capabilities, req.PermissionTightened, req.Approver)

	if req.Scope.ChatWorkspace {
		if mkErr := workspace.EnsureScopeWorkspace(req.Scope); mkErr != nil {
			return fail(mkErr)
		}
	}

	const maxPlanContinuations = 1
	curReq := req
	curResult := result
	for attempt := 0; attempt <= maxPlanContinuations; attempt++ {
		roundRes, planApproved, enableAuto, err := e.runSingleTurnRound(
			ctx, k, store, pluginID, engineID, finalCWD, promptAppendCtx, curReq, cb, curResult,
		)
		if attempt == 0 {
			result = roundRes
		} else {
			result.Steps += roundRes.Steps
			result.Stop = roundRes.Stop
			if roundRes.ReplySeq >= 0 || result.ReplySeq < 0 {
				result.Reply = roundRes.Reply
				result.ReplySeq = roundRes.ReplySeq
			}
		}
		runErr = err
		if runErr != nil || ctx.Err() != nil || !planApproved || attempt >= maxPlanContinuations || roundRes.Stop.Reason != session.StopReasonDone {
			return result, runErr
		}

		// 原规划回合已正常收束且同会话 Plan 获批：开启新气泡并自动衔接唯一一次可写续跑回合。
		if roundRes.ReplySeq >= 0 && cb.OnStepStart != nil {
			cb.OnStepStart(result.Steps, -1)
		}
		curReq = buildPlanContinuationRequest(req, e.cfg.Capabilities, enableAuto)
		req.TurnID = curReq.TurnID
		curResult = agent.TurnResult{UserSeq: result.UserSeq, ReplySeq: -1}
	}
	return result, runErr
}

const planApprovedContinuationPrompt = "The plan has been approved for this session. Proceed to implement the approved plan now."

func buildPlanContinuationRequest(orig agent.TurnRequest, caps pluginapi.EngineCapabilities, enableAuto bool) agent.TurnRequest {
	cont := orig
	cont.TurnID = NextTurnID("eng", orig.SessionID)
	cont.Continue = true
	cont.Text = planApprovedContinuationPrompt
	cont.DisplayText = ""
	cont.Attachments = nil
	cont.FileRefs = nil
	cont.InterruptedPrev = false
	cont.Prompt.ReadOnly = false
	if enableAuto && !cont.PermissionTightened && agent.NormalizePermissionMode(cont.Permission) == agent.PermissionAsk {
		cont.Permission = EnforceTurnOnlyPermission(caps, agent.PermissionAuto, cont.PermissionTightened)
	}
	return cont
}

func (e *PluginTurnEngine) runSingleTurnRound(
	ctx context.Context,
	k *agent.Kernel,
	store *session.Store,
	pluginID, engineID, finalCWD, promptAppendCtx string,
	req agent.TurnRequest,
	cb agent.TurnCallbacks,
	result agent.TurnResult,
) (roundRes agent.TurnResult, planApproved bool, planEnableAuto bool, runErr error) {
	fail := func(err error) (agent.TurnResult, bool, bool, error) {
		result.Stop = PersistTurnStopRecord(ctx, store, req.SessionID, session.TurnStop{
			Reason:   session.StopReasonError,
			Error:    err.Error(),
			PreStart: true,
		})
		return result, false, false, err
	}

	turnID := req.TurnID
	effPerm := agent.NormalizePermissionMode(req.Permission)
	isTopLevel := !req.Prompt.IsSubsession && !req.Prompt.IsSidechat
	planMode := isTopLevel && ResolveSessionPlanMode(ctx, store, req.SessionID, req.Prompt.ReadOnly)
	effReadOnly := ResolveEffectiveTurnReadOnly(ctx, store, k, req.SessionID, req.Prompt.ReadOnly)
	fcMgr := e.resolveFileChanges(k)
	dataDir := cmp.Or(strings.TrimSpace(req.Scope.DataDir), strings.TrimSpace(e.cfg.Deps.DataDir))
	fileObs, obsErr := BeginFileObservation(ctx, fcMgr, req, effReadOnly, dataDir)
	if obsErr != nil {
		return result, false, false, obsErr
	}
	defer fileObs.Close()

	var (
		priorMsgs []llm.Message
		prevStop  *session.TurnStop
	)
	if store != nil && req.SessionID != "" {
		if msgs, mErr := store.Messages(ctx, req.SessionID); mErr == nil && len(msgs) > 0 {
			priorMsgs = msgs
		}
		if st, stErr := store.TurnStop(ctx, req.SessionID); stErr == nil {
			prevStop = st
		}
		// 清除旧停机标记失败不阻断本轮启动，由轮末终态覆盖。
		_ = store.SetTurnStop(context.WithoutCancel(ctx), req.SessionID, nil)
		if !req.Continue {
			if seq, err := appendEngineUserMessage(ctx, store, req); err != nil {
				return fail(err)
			} else {
				result.UserSeq = seq
			}
		}
	}

	runner := e.cfg.Runner
	tc := BuildToolContext(ctx, turnID, store, k, e.cfg.Deps.ScratchMgr, req, effReadOnly)
	tc.DisableAlwaysAllow = ShouldDisableAlwaysAllow(e.cfg.Capabilities, req.PermissionTightened)
	var approvedFlag, enableAutoFlag atomic.Bool
	if effReadOnly && planMode {
		prevApproved := tc.OnPlanApproved
		tc.OnPlanApproved = func(enableAuto bool) {
			approvedFlag.Store(true)
			if enableAuto {
				enableAutoFlag.Store(true)
			}
			// 因为 tc 被 mcpbridge 与 capimpl 并发读取，所以绝不在运行期原地修改 tc 字段；
			// 仅同步持久化退出 PlanMode（兼容无 Kernel 单测场景）并转发上层回调。
			if k == nil && store != nil && req.SessionID != "" {
				_ = store.UpdateContext(context.WithoutCancel(ctx), req.SessionID, func(cur *session.ContextRecord) {
					cur.PlanMode = false
				})
			}
			if prevApproved != nil {
				prevApproved(enableAuto)
			}
		}
	}
	var instGen uint64
	if gp, ok := runner.(InstanceGenProvider); ok && gp != nil {
		instGen = gp.InstanceGen(pluginID)
	}
	runner.BindTurnToolContext(turnID, pluginID, engineID, instGen, tc)
	defer runner.UnbindTurnToolContext(turnID)
	var mcpServers []pluginapi.EngineMCPServer
	unbindMCP := func() {}
	if e.Capabilities().MCPBridge {
		mcpServers, unbindMCP = BindTurnMCP(runner, pluginID, e.cfg.NativeTools, req, turnID, effReadOnly, planMode, tc)
	}
	defer unbindMCP()

	var dirtySnap workspace.DirtySnapshot
	if e.cfg.Barrier != nil && finalCWD != "" {
		dirtySnap = e.cfg.Barrier.PeekDirtyForSession(finalCWD, req.SessionID)
	}
	sysAppend := BuildSystemPromptAppend(k, req, effReadOnly)
	sysAppend = AppendSystemPromptBlock(sysAppend, req.PanelContext)
	sysAppend = AppendSystemPromptBlock(sysAppend, promptAppendCtx)
	if req.InterruptedPrev {
		sysAppend = AppendSystemPromptBlock(sysAppend, agent.InterruptedTurnNotice)
	}
	sysAppend = AppendSystemPromptBlock(sysAppend, BuildWorkspaceRevertedNotice(dirtySnap.Paths))
	sysAppend = AppendMCPToolsPrompt(sysAppend, k, req, effReadOnly, planMode, len(mcpServers) > 0, e.cfg.NativeTools)
	effectiveText := req.Text
	effectiveDisplayText := req.DisplayText
	effectiveAttachments := req.Attachments
	effectiveFileRefs := req.FileRefs
	briefingPrior := TrimContinueDuplicateUserMsg(priorMsgs, req)
	if req.Continue && strings.TrimSpace(req.Text) == "" && len(req.Attachments) == 0 && len(req.FileRefs) == 0 {
		// 因为上轮用户消息可能在外部引擎尚未受理前即报错，所以仅在确认未受理（PreStart）或首轮空错时补发原文与附件；
		// 已送达后中止/停滞/重试耗尽的场景保持空文本 Continue=true，交由外部引擎注入核查续跑指令且不重复落盘用户气泡。
		if payload, found := ResolveUndeliveredContinuePayload(priorMsgs, prevStop); found {
			effectiveText = payload.Text
			effectiveDisplayText = payload.DisplayText
			effectiveAttachments = payload.Attachments
			effectiveFileRefs = payload.FileRefs
			briefingPrior = payload.PriorBefore
		}
	}
	briefing := BuildBriefing(briefingPrior, MaxBriefingBytes)

	watcher := NewBudgetWatcher(BudgetWatcherConfig{
		ParentCtx:    ctx,
		SoftLimit:    e.resolveStepSoftLimit(k, req),
		SteerTimeout: e.cfg.SteerTimeout,
		SteerFn: func(sctx context.Context, prompt string) error {
			return e.SteerTurn(sctx, req.SessionID, turnID, prompt)
		},
	})
	defer watcher.Close()

	initialLastSeq, hasInitialLastSeq := result.UserSeq, result.UserSeq >= 0
	if !hasInitialLastSeq && store != nil && req.SessionID != "" {
		if latest, lErr := store.LatestRecordSeq(ctx, req.SessionID); lErr == nil {
			initialLastSeq, hasInitialLastSeq = latest, true
		}
	}
	acc := NewTurnAcc(TurnAccConfig{
		Deps:              e.cfg.Deps,
		Kernel:            k,
		Store:             store,
		TurnID:            turnID,
		SessionID:         req.SessionID,
		AgentID:           e.cfg.AgentID,
		HasMCPBridge:      len(mcpServers) > 0,
		Model:             e.cfg.Model,
		Pricing:           req.Pricing,
		Callbacks:         cb,
		FileObs:           fileObs,
		Budget:            watcher,
		OnTitle:           e.cfg.OnTitle,
		InitialLastSeq:    initialLastSeq,
		HasInitialLastSeq: hasInitialLastSeq,
	})
	permMode := string(effPerm)
	activeRun := ActiveRun{
		TurnID: turnID, PluginID: pluginID, EngineID: engineID,
		SessionID: req.SessionID, PermissionMode: permMode, ReadOnly: effReadOnly, Acc: acc,
	}
	if e.cfg.ActiveHooks.Register != nil {
		e.cfg.ActiveHooks.Register(activeRun)
	}
	if e.cfg.ActiveHooks.Unregister != nil {
		defer e.cfg.ActiveHooks.Unregister(activeRun)
	}

	stopCancelWatch := WatchCancel(ctx, runner, pluginID, turnID, req.SessionID)
	resetSession := e.cfg.Resets.Take(req.SessionID)
	engRes, runErr := runner.RunEngineTurn(ctx, pluginID, pluginapi.EngineTurnRequest{
		TurnID: turnID, SessionID: req.SessionID, EngineID: engineID, ModelID: cmp.Or(req.ModelID, e.cfg.Model.ModelID),
		Text: effectiveText, DisplayText: effectiveDisplayText, CWD: finalCWD, ExtraRoots: slices.Clone(req.Scope.ExtraRoots),
		PermissionMode: permMode, ThinkingEffort: string(req.Options.Thinking),
		ReadOnly: effReadOnly, Continue: req.Continue, ResetSession: resetSession,
		Attachments:        ResolveMediaRefsWithNamespace(req.Options.MediaDir, e.cfg.Deps.SessionAttachmentMediaNamespace, effectiveAttachments, effectiveFileRefs),
		SystemPromptAppend: sysAppend, Briefing: briefing, MCPServers: mcpServers,
	}, func(ev pluginapi.EngineTurnEvent) { acc.HandleEvent(ctx, ev) })
	stopCancelWatch()
	watcher.Close()

	hasProgress := acc.SawAnyEvent() || engRes.Text != "" || engRes.Thinking != ""
	preStartErr := (runErr != nil || engRes.StopReason == "error") && !hasProgress && ctx.Err() == nil
	accepted := (runErr == nil && !preStartErr) || hasProgress
	e.cfg.Resets.RestoreIfUnaccepted(req.SessionID, resetSession, accepted)
	if accepted && dirtySnap.Version > 0 && e.cfg.Barrier != nil {
		e.cfg.Barrier.ConsumeDirtyIfAcceptedForSession(finalCWD, req.SessionID, dirtySnap)
	}
	finalRes, finalErr := acc.Finalize(ctx, result, engRes, runErr)
	if finalRes.Stop.Reason == session.StopReasonError && preStartErr {
		finalRes.Stop.PreStart = true
		finalRes.Stop = PersistTurnStopRecord(ctx, store, req.SessionID, finalRes.Stop)
	}
	return finalRes, approvedFlag.Load(), enableAutoFlag.Load(), finalErr
}

func (e *PluginTurnEngine) resolveTarget() (string, string, bool) {
	if e.cfg.PluginID != "" && e.cfg.EngineID != "" {
		return e.cfg.PluginID, e.cfg.EngineID, true
	}
	if e.cfg.Runner == nil {
		return "", "", false
	}
	return e.cfg.Runner.ResolveEngine(cmp.Or(e.cfg.AgentID, e.cfg.Model.ProviderID))
}

func (e *PluginTurnEngine) resolveStore(k *agent.Kernel) *session.Store {
	if e.cfg.Deps.Store != nil {
		return e.cfg.Deps.Store
	}
	if k != nil && k.Store() != nil {
		return k.Store()
	}
	return nil
}

func (e *PluginTurnEngine) resolveFileChanges(k *agent.Kernel) *filechanges.Manager {
	if e.cfg.Deps.FileChanges != nil {
		return e.cfg.Deps.FileChanges
	}
	if k != nil && k.FileChangesManager() != nil {
		return k.FileChangesManager()
	}
	return nil
}

func (e *PluginTurnEngine) resolveStepSoftLimit(k *agent.Kernel, req agent.TurnRequest) int {
	if e.cfg.StepSoftLimit > 0 {
		return e.cfg.StepSoftLimit
	}
	maxSteps := req.MaxSteps
	if maxSteps <= 0 && k != nil && req.SessionID != "" {
		for _, h := range k.EnabledHooks() {
			if h.SessionMaxSteps != nil {
				if lim := h.SessionMaxSteps(req.SessionID); lim > 0 && (maxSteps <= 0 || lim < maxSteps) {
					maxSteps = lim
				}
			}
		}
	}
	if maxSteps <= 0 {
		return 0
	}
	return max(1, (maxSteps*4)/5)
}

func appendEngineUserMessage(ctx context.Context, store *session.Store, req agent.TurnRequest) (int, error) {
	content := append([]llm.Content(nil), req.Attachments...)
	if req.Text != "" || len(content) == 0 {
		content = append(content, llm.Content{Type: "text", Text: req.Text})
	}
	user := llm.Message{
		Role: llm.RoleUser, Content: content, DisplayText: req.DisplayText,
		Synthetic: req.Delivery != nil, Timestamp: time.Now().UnixMilli(),
		Attachments: append([]llm.FileAttachment(nil), req.FileRefs...),
	}
	record := session.Record{
		Message:    user,
		Delivery:   req.Delivery,
		Origin:     req.Origin,
		FromPlugin: req.FromPlugin,
	}
	if record.FromPlugin == "" && req.Delivery != nil {
		record.FromPlugin = req.Delivery.FromPlugin
	}
	return store.AppendRecord(ctx, req.SessionID, record)
}

// BuildToolContext 为外部执行引擎回合构造工具执行上下文。
func BuildToolContext(
	ctx context.Context,
	turnID string,
	store *session.Store,
	turnAgent *agent.Kernel,
	scratchMgr *scratch.Manager,
	req agent.TurnRequest,
	effReadOnly bool,
) *agent.ToolContext {
	isTopLevel := !req.Prompt.IsSubsession && !req.Prompt.IsSidechat
	req.TurnID = turnID
	if turnAgent != nil {
		tc := turnAgent.NewExternalToolContext(ctx, req, effReadOnly, isTopLevel)
		tc.CallID = turnID
		if tc.Store == nil {
			tc.Store = store
		}
		if tc.Scratch == nil && scratchMgr != nil {
			tc.Scratch = scratchMgr
		}
		return tc
	}
	tc := &agent.ToolContext{
		SessionID: req.SessionID, TurnID: turnID, CallID: turnID, IsTopLevel: isTopLevel,
		Scope: req.Scope, Permission: agent.NormalizePermissionMode(req.Permission),
		PermissionTightened: req.PermissionTightened, EffectiveReadOnly: effReadOnly,
		Store: store, Scratch: scratchMgr, HumanRequester: req.HumanRequester,
		LaunchPlanSession: req.LaunchPlanSession, OnPlanApproved: req.OnPlanApproved,
	}
	tc.SetApprover(req.Approver)
	return tc
}
