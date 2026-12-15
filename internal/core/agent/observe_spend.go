// observe_spend.go 管理工具上下文运行时注入、通用脱敏轨迹上报以及零 preparedStepContext 耦合的纯数值费用账本写入。
package agent

import (
	"context"
	"fmt"
	"strings"
	"time"

	"plume/internal/core/agent/compaction"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/core/agent/runtime/diagnostics"
	"plume/internal/core/agent/runtime/wakeups"
	"plume/internal/core/llm"
	"plume/internal/core/llm/catalog"
	"plume/internal/core/session"
	"plume/internal/infra/redact"
)

type runtimeHandles struct {
	bgJobs      *bgjobs.Manager
	wakeups     *wakeups.Manager
	diagnostics *diagnostics.Store
	observer    diagnostics.Observer
	lifecycle   TurnLifecycle
}

// LookupToolFor 按工具上下文所属会话、过滤规则与顶层资格查找可执行工具。
func (k *Kernel) LookupToolFor(tc *ToolContext, name string) (Tool, bool) {
	if k == nil || k.registry == nil {
		return nil, false
	}
	if tc == nil {
		return k.registry.Lookup(name)
	}
	t, ok := k.registry.LookupFor(tc.SessionID, name, tc.toolFilter)
	if !ok {
		return nil, false
	}
	if !tc.IsTopLevel {
		if tl, isTL := t.(TopLevelOnlyTool); isTL && tl.TopLevelOnly() {
			return nil, false
		}
	}
	return t, true
}

// RejectTopLevelOnlyCall 在 BeforeTool 钩子与工具执行前于内核层强制拦截子会话调用 TopLevelOnlyTool。
func (k *Kernel) RejectTopLevelOnlyCall(tc *ToolContext, name string) (ToolOutput, bool) {
	if k == nil || k.registry == nil || tc == nil || tc.IsTopLevel {
		return ToolOutput{}, false
	}
	t, ok := k.registry.Lookup(name)
	if !ok {
		return ToolOutput{}, false
	}
	if tl, isTL := t.(TopLevelOnlyTool); isTL && tl.TopLevelOnly() {
		return ToolOutput{
			Content: fmt.Sprintf("Tool %s is only available in top-level sessions.", name),
			IsError: true, Status: "denied", Summary: fmt.Sprintf("%s: top-level only", name),
		}, true
	}
	return ToolOutput{}, false
}

// NewTurnToolContext 为默认推理循环构造带权限升级联动的工具执行上下文。
func (k *Kernel) NewTurnToolContext(ctx context.Context, req *TurnRequest, perm *PermissionMode, effReadOnly, isTopLevel bool) *ToolContext {
	tc := k.buildBaseToolContext(req, *perm, effReadOnly, isTopLevel)
	tc.OnPlanApproved = func(enableAuto bool) {
		tc.EffectiveReadOnly = false
		req.Prompt.ReadOnly = false
		if enableAuto && !req.PermissionTightened && tc.Permission == PermissionAsk {
			tc.Permission = PermissionAuto
			*perm = PermissionAuto
		}
		if k.store != nil && req.SessionID != "" {
			_ = k.store.UpdateContext(context.WithoutCancel(ctx), req.SessionID, func(cur *session.ContextRecord) {
				cur.PlanMode = false
			})
		}
		if req.OnPlanApproved != nil {
			req.OnPlanApproved(enableAuto)
		}
	}
	return tc
}

// NewExternalToolContext 为外部执行引擎构造并发只读不可变的工具执行上下文（含注册表、永久授权、产物库与计划审批联动）。
// 因为该 *ToolContext 会被 mcpbridge HTTP 协程与 capimpl 能力协程并发拷贝读取，
// 所以 OnPlanApproved 绝不原地改写 tc 字段，动态解锁由 mcpbridge 原子状态与引擎续跑回合承载。
func (k *Kernel) NewExternalToolContext(ctx context.Context, req TurnRequest, effReadOnly, isTopLevel bool) *ToolContext {
	if k == nil {
		return nil
	}
	tc := k.buildBaseToolContext(&req, NormalizePermissionMode(req.Permission), effReadOnly, isTopLevel)
	onPlanApproved := req.OnPlanApproved
	sessionID := req.SessionID
	tc.OnPlanApproved = func(enableAuto bool) {
		if k.store != nil && sessionID != "" {
			_ = k.store.UpdateContext(context.WithoutCancel(ctx), sessionID, func(cur *session.ContextRecord) {
				cur.PlanMode = false
			})
		}
		if onPlanApproved != nil {
			onPlanApproved(enableAuto)
		}
	}
	return tc
}

func (k *Kernel) buildBaseToolContext(req *TurnRequest, perm PermissionMode, effReadOnly, isTopLevel bool) *ToolContext {
	k.alwaysMu.Lock()
	alwaysStore := k.alwaysStore
	k.alwaysMu.Unlock()
	tc := &ToolContext{
		SessionID:           req.SessionID,
		Scope:               req.Scope,
		Permission:          perm,
		PermissionTightened: req.PermissionTightened,
		EffectiveReadOnly:   effReadOnly,
		Store:               k.store,
		Artifacts:           k.ArtifactStore(),
		Resources:           k.ResourceRouter(),
		FileChanges:         k.FileChangesManager(),
		HumanRequester:      req.HumanRequester,
		LaunchPlanSession:   req.LaunchPlanSession,
		approver:            req.Approver,
		alwaysStore:         alwaysStore,
		alwaysMu:            &k.alwaysMu,
		alwaysAllow:         k.sessionAlwaysMap(req.SessionID),
		toolFilter:          k.EffectiveToolFilter(req.ToolFilter),
		registry:            k.registry,
	}
	k.populateRuntimeToolContext(tc, req, isTopLevel)
	return tc
}

func (k *Kernel) populateRuntimeToolContext(tc *ToolContext, req *TurnRequest, isTopLevel bool) {
	k.alwaysMu.Lock()
	tc.Scratch = k.scratchMgr
	tc.BgJobs = k.rt.bgJobs
	tc.Wakeups = k.rt.wakeups
	tc.Diagnostics = k.rt.diagnostics
	tc.observer = k.rt.observer
	if tc.observer == nil && k.rt.diagnostics != nil {
		tc.observer = k.rt.diagnostics
	}
	k.alwaysMu.Unlock()

	tc.TurnID = req.TurnID
	tc.IsTopLevel = isTopLevel
	if k.registry != nil {
		reg := k.registry
		tc.HasTool = func(name string) bool {
			t, ok := reg.LookupFor(tc.SessionID, name, tc.toolFilter)
			if !ok {
				return false
			}
			if !isTopLevel {
				if tl, isTL := t.(TopLevelOnlyTool); isTL && tl.TopLevelOnly() {
					return false
				}
			}
			return true
		}
	}
}

// RecordBackgroundDelivery 将后台命令完工、monitor 批次或定时唤醒送达事件脱敏记入诊断轨迹。
func (k *Kernel) RecordBackgroundDelivery(sessionID, jobID, summary, detail string) {
	diagnostics.RecordNotice(k.Observer(), sessionID, jobID, summary, detail)
}

// ObserveToolStart 记录工具开始执行事件。
func (k *Kernel) ObserveToolStart(tc *ToolContext, call llm.Content, start time.Time) {
	if tc == nil {
		return
	}
	diagnostics.RecordToolCall(k.Observer(), tc.SessionID, call.Name, call.ID, string(call.Input), start.UnixMilli())
}

// ObserveToolDone 记录工具完成结果事件。
func (k *Kernel) ObserveToolDone(tc *ToolContext, call, res llm.Content, start time.Time) {
	if tc == nil {
		return
	}
	diagnostics.RecordToolResult(
		k.Observer(),
		tc.SessionID,
		call.Name,
		call.ID,
		res.Status,
		res.IsError,
		res.Summary,
		string(call.Input),
		res.Result,
		start.UnixMilli(),
		res.DurationMs,
	)
}

func observeApproval(tc *ToolContext, req ApprovalRequest, granted bool, err error) {
	if tc == nil {
		return
	}
	diagnostics.RecordApproval(tc.observer, tc.SessionID, req.ToolName, req.CallID, req.Summary, granted, err)
}

// ObserveTurnEnd 记录本轮停机终态到脱敏诊断轨迹。
func (k *Kernel) ObserveTurnEnd(sessionID string, reason session.TurnStopReason, errMsg string) {
	obs := k.Observer()
	if obs == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	status := diagnostics.StatusDone
	switch reason {
	case session.StopReasonError, session.StopReasonStalled, session.StopReasonMaxTurns:
		status = diagnostics.StatusError
	case session.StopReasonAborted:
		status = diagnostics.StatusInterrupted
	}
	obs.RecordObservation(diagnostics.Observation{
		SessionID: sessionID, At: time.Now().UnixMilli(), Source: diagnostics.SourceLifecycle,
		Status: status, Summary: redact.Text("turn end: " + string(reason)),
		Detail: redact.Text(diagnostics.ClipText(errMsg, diagnostics.MaxSnippetRunes)),
	})
}

// FinishTurnStop 持久化本轮停机原因并上报生命周期结束轨迹。
func (k *Kernel) FinishTurnStop(ctx context.Context, sessionID string, reason session.TurnStopReason, errMsg string) session.TurnStop {
	st := session.TurnStop{Reason: reason, Error: errMsg}
	if k != nil && k.store != nil && sessionID != "" {
		// 停机标记持久化失败时仍将结果通过 TurnResult 返回给内存视图。
		_ = k.store.SetTurnStop(context.WithoutCancel(ctx), sessionID, &st)
	}
	if k != nil {
		k.ObserveTurnEnd(sessionID, reason, errMsg)
	}
	return st
}

// TurnSpendInput 是 Kernel.RecordSpend 的统一单轨入参，直接复用 session.SpendRecord 核心账本字段，
// 仅附带流式时间戳、可选定价与 HasParts 标记，彻底消除双结构体逐字段拷贝。
type TurnSpendInput struct {
	Record      session.SpendRecord
	StartedAt   int64
	FirstWordAt int64
	FinishedAt  int64
	Pricing     *llm.ModelPricing
	HasParts    bool
}

// ComputeSpendCost 按模型基础/阶梯定价计算单次调用费用。
func ComputeSpendCost(u llm.Usage, pricing *llm.ModelPricing) (float64, bool) {
	return compaction.ComputeSpendCost(u, pricing)
}

// ResolveEffectivePricing 解析生效定价（优先显式定价，否则按 chatgpt 零费率或内置目录回退）。
func ResolveEffectivePricing(provider, modelID string, pricing *llm.ModelPricing) *llm.ModelPricing {
	if pricing != nil {
		return pricing
	}
	if strings.TrimSpace(provider) == "chatgpt" {
		return llm.ZeroPricing()
	}
	if entry, ok := catalog.CatalogModelFor("", strings.TrimSpace(modelID)); ok {
		return catalog.CatalogPricing(entry.Model)
	}
	return nil
}

// SpendRecordFromReply 从一次普通/辅助模型回复（标题、提交信息、压缩摘要等）构造单轨 TurnSpendInput。
func SpendRecordFromReply(sessionID, fallbackProvider, fallbackModel string, pricing *llm.ModelPricing, reply llm.Message) TurnSpendInput {
	if reply.Usage == nil {
		return TurnSpendInput{Record: session.SpendRecord{SessionID: sessionID}}
	}
	provider := strings.TrimSpace(reply.Provider)
	if provider == "" {
		provider = strings.TrimSpace(fallbackProvider)
	}
	modelID := strings.TrimSpace(reply.Model)
	if modelID == "" {
		modelID = strings.TrimSpace(fallbackModel)
	}
	ts := reply.FinishedAt
	if ts == 0 {
		ts = reply.Timestamp
	}
	return TurnSpendInput{
		Record: session.SpendRecord{
			SessionID:  sessionID,
			Timestamp:  ts,
			Provider:   provider,
			Model:      modelID,
			Input:      reply.Usage.Input,
			Output:     reply.Usage.Output,
			CacheRead:  reply.Usage.CacheRead,
			CacheWrite: reply.Usage.CacheWrite,
		},
		StartedAt:   reply.StartedAt,
		FirstWordAt: reply.FirstWordAt,
		FinishedAt:  reply.FinishedAt,
		Pricing:     pricing,
	}
}

// RecordSpend 按单轨 TurnSpendInput 补全费率、耗时与基础分摊并落盘到会话 spend 账本；无 token 消耗时安全空操作。
func (k *Kernel) RecordSpend(ctx context.Context, entry TurnSpendInput) error {
	if k == nil || k.store == nil {
		return nil
	}
	rec := entry.Record
	inTok := max(0, rec.Input)
	outTok := max(0, rec.Output)
	crTok := max(0, rec.CacheRead)
	cwTok := max(0, rec.CacheWrite)
	if inTok+outTok+crTok+cwTok == 0 {
		return nil
	}
	rec.Provider = strings.TrimSpace(rec.Provider)
	rec.Model = strings.TrimSpace(rec.Model)
	rec.Input, rec.Output, rec.CacheRead, rec.CacheWrite = inTok, outTok, crTok, cwTok
	rec.AttemptOutput = max(outTok, rec.AttemptOutput)
	if !rec.Priced {
		effPricing := ResolveEffectivePricing(rec.Provider, rec.Model, entry.Pricing)
		rec.Cost, rec.Priced = ComputeSpendCost(llm.Usage{Input: inTok, Output: outTok, CacheRead: crTok, CacheWrite: cwTok}, effPricing)
	}
	if rec.Timestamp == 0 {
		rec.Timestamp = entry.FinishedAt
	}
	if rec.Timestamp == 0 {
		rec.Timestamp = time.Now().UnixMilli()
	}
	if rec.DurationMS == nil && entry.StartedAt > 0 && entry.FinishedAt >= entry.StartedAt {
		dur := entry.FinishedAt - entry.StartedAt
		rec.DurationMS = &dur
	}
	if entry.StartedAt > 0 && entry.FirstWordAt >= entry.StartedAt {
		if rec.FirstTokenMS == nil {
			ttft := entry.FirstWordAt - entry.StartedAt
			rec.FirstTokenMS = &ttft
		}
		if rec.StreamMS == nil && entry.FinishedAt >= entry.FirstWordAt {
			if streamMS := entry.FinishedAt - entry.FirstWordAt; streamMS >= session.MinStreamMS {
				rec.StreamMS = &streamMS
			}
		}
	}
	promptTotal := inTok + crTok + cwTok
	if rec.Prompt == nil && promptTotal > 0 {
		p := promptTotal
		rec.Prompt = &p
	}
	if !entry.HasParts {
		if promptTotal > 0 {
			fillFallbackPromptParts(&rec.Parts, float64(promptTotal))
		}
		if outTok > 0 {
			rec.Parts.OutputThinking, rec.Parts.OutputReply = floatPtr(0), floatPtr(float64(outTok))
		}
	}
	_, err := k.store.RecordSpend(context.WithoutCancel(ctx), rec)
	return err
}

func fillFallbackPromptParts(parts *session.SpendParts, promptTotal float64) {
	parts.System = floatPtr(0)
	parts.Instructions = floatPtr(0)
	parts.Skills = floatPtr(0)
	parts.ToolDefs = floatPtr(0)
	parts.User = floatPtr(promptTotal)
	parts.Injected = floatPtr(0)
	parts.Assistant = floatPtr(0)
	parts.ToolResults = floatPtr(0)
}

func floatPtr(v float64) *float64 { return &v }
