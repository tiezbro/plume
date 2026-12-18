// unified_plan_lifecycle.go 实现统一计划的 Keep planning AI Review 合并、Approve 原地锁定、阶段切换与完成报告更新。
package workflow

import (
	"encoding/json"
	"slices"
	"strings"

	corewf "plume/internal/core/agent/workflow"
)

// BeginKeepPlanning 进入 PhaseReviewing 并构造发往 AI Review 的修订计划快照、结构化 Diff 与提示词。
func (m *UnifiedPlanManager) BeginKeepPlanning(sid, extraFeedback string) (*corewf.UnifiedPlan, corewf.PlanRevisionDiff, string, bool) {
	st := m.Get(sid)
	if st == nil || st.Plan == nil {
		return nil, corewf.PlanRevisionDiff{}, "", false
	}
	st.Plan.Phase = corewf.PhaseReviewing
	revised := st.Plan.Clone()
	diff := corewf.BuildPlanRevisionDiff(st.Baseline, revised)
	prompt := corewf.BuildUserRevisionPrompt(st.Baseline, revised, corewf.PlanDecisionKeepPlanning, extraFeedback)
	m.emit(st, PlanChangeReviewing, "")
	return revised, diff, prompt, true
}

// ApplyKeepPlanningResponse 合并 AI Review 返回的新增/优化步骤回到 PhaseDraft，并为新建议步骤标记 Suggested=true 及 SuggestedAtMs（驱动 1.8s 洗入动画）。
func (m *UnifiedPlanManager) ApplyKeepPlanningResponse(sid string, newSteps []corewf.PlanStep) ([]corewf.PlanStep, bool) {
	st := m.Get(sid)
	if st == nil || st.Plan == nil {
		return nil, false
	}
	nowMs := m.now().UnixMilli()
	curByID := make(map[string]corewf.PlanStep, len(st.Plan.Steps))
	reservedIDs := make(map[string]bool, len(st.Plan.Steps)+len(newSteps))
	for _, s := range st.Plan.Steps {
		curByID[s.ID] = s
		reservedIDs[s.ID] = true
	}

	// 先做基础清洗但不为缺省 ID 顺编 step-1..N，避免 AI 新增无 ID 步骤误撞已有用户编辑步。
	cleaned := make([]corewf.PlanStep, 0, len(newSteps))
	hasOverlap := false
	for _, raw := range newSteps {
		cp := corewf.ClonePlanStep(raw)
		cp.ID = strings.TrimSpace(cp.ID)
		cp.Title = strings.TrimSpace(cp.Title)
		if cp.Title == "" {
			continue
		}
		if cp.ID != "" {
			if _, ok := curByID[cp.ID]; ok {
				hasOverlap = true
			}
		}
		cleaned = append(cleaned, cp)
	}

	var merged, suggested []corewf.PlanStep
	usedIDs := make(map[string]bool, len(st.Plan.Steps)+len(cleaned))

	if hasOverlap {
		// 完整步骤列表回传模式：按 AI 复核顺序重组，保留用户编辑项与未提及的用户手写步，对新增步标 Suggested。
		for _, ns := range cleaned {
			if ns.ID != "" {
				if prev, exists := curByID[ns.ID]; exists && !usedIDs[ns.ID] {
					out := mergeReviewedExistingStep(prev, ns, nowMs)
					usedIDs[out.ID] = true
					merged = append(merged, out)
					if out.Suggested && out.SuggestedAtMs == nowMs {
						suggested = append(suggested, corewf.ClonePlanStep(out))
					}
					continue
				}
			}
			ns.Suggested = true
			ns.SuggestedAtMs = nowMs
			if ns.ID == "" || usedIDs[ns.ID] || reservedIDs[ns.ID] {
				ns.ID = nextUniqueStepIDExcluding(reservedIDs)
			}
			reservedIDs[ns.ID] = true
			usedIDs[ns.ID] = true
			merged = append(merged, ns)
			suggested = append(suggested, corewf.ClonePlanStep(ns))
		}
		for _, prev := range st.Plan.Steps {
			if !usedIDs[prev.ID] && prev.UserEdited {
				merged = append(merged, corewf.ClonePlanStep(prev))
			}
		}
	} else {
		// 纯增量建议步骤追加模式：完整保留当前全部步骤，将 AI 新建议步骤标 Suggested 并追加至尾部。
		merged = corewf.ClonePlanSteps(st.Plan.Steps)
		for _, s := range merged {
			usedIDs[s.ID] = true
		}
		for _, ns := range cleaned {
			if ns.ID == "" || usedIDs[ns.ID] || reservedIDs[ns.ID] {
				ns.ID = nextUniqueStepIDExcluding(reservedIDs)
			}
			ns.Suggested = true
			ns.SuggestedAtMs = nowMs
			reservedIDs[ns.ID] = true
			usedIDs[ns.ID] = true
			merged = append(merged, ns)
			suggested = append(suggested, corewf.ClonePlanStep(ns))
		}
	}

	// 将 AI 本轮新增的建议步并入 Baseline，避免下一轮 diff 把 AI 建议步误报为用户新增，同时保留用户此前相对初版的修改记录。
	if st.Baseline != nil && len(suggested) > 0 {
		baseIDs := make(map[string]bool, len(st.Baseline.Steps))
		for _, bs := range st.Baseline.Steps {
			baseIDs[bs.ID] = true
		}
		for _, sg := range suggested {
			if !baseIDs[sg.ID] {
				st.Baseline.Steps = append(st.Baseline.Steps, corewf.ClonePlanStep(sg))
				baseIDs[sg.ID] = true
			}
		}
	}

	st.Plan.Steps = merged
	st.Plan.Phase = corewf.PhaseDraft
	ensureValidSelection(st)
	m.emit(st, PlanChangeKeepPlanning, "")
	return suggested, true
}

func mergeReviewedExistingStep(prev, incoming corewf.PlanStep, nowMs int64) corewf.PlanStep {
	out := corewf.ClonePlanStep(prev)
	if !prev.UserEdited {
		if incoming.Title != "" {
			out.Title = incoming.Title
		}
		if incoming.DetailMarkdown != "" {
			out.DetailMarkdown = incoming.DetailMarkdown
		}
		if len(incoming.Files) > 0 {
			out.Files = slices.Clone(incoming.Files)
		}
	} else {
		if out.DetailMarkdown == "" && incoming.DetailMarkdown != "" {
			out.DetailMarkdown = incoming.DetailMarkdown
		}
		if len(out.Files) == 0 && len(incoming.Files) > 0 {
			out.Files = slices.Clone(incoming.Files)
		}
	}
	if incoming.Note != "" && out.Note == "" {
		out.Note = incoming.Note
	}
	if incoming.Suggested {
		out.Suggested = true
		out.SuggestedAtMs = nowMs
	}
	return out
}

// ApprovePlan 清理空标题行、锁定计划、原地切换 PhaseRunning（绝不重置 PlanID）并返回修订快照与结构化 Diff。
func (m *UnifiedPlanManager) ApprovePlan(sid string) (ApprovePlanResult, bool) {
	st := m.Get(sid)
	if st == nil || st.Plan == nil {
		return ApprovePlanResult{}, false
	}
	beforeCount := len(st.Plan.Steps)
	st.Plan.Steps = corewf.NormalizePlanSteps(st.Plan.Steps, true)
	removedEmpty := beforeCount - len(st.Plan.Steps)

	// 原地切换至 Running 态，严禁替换 PlanID 或重建 SessionPlanState 实例。
	st.Plan.Phase = corewf.PhaseRunning
	st.RequestID = ""
	st.UserPinnedStep = false
	ensureValidSelection(st)

	diff := corewf.BuildPlanRevisionDiff(st.Baseline, st.Plan)
	if diff.HasChanges() || strings.TrimSpace(st.Plan.MarkdownFallback) == "" {
		st.Plan.MarkdownFallback = st.Plan.RenderMarkdown()
	}
	prompt := corewf.BuildUserRevisionPrompt(st.Baseline, st.Plan, corewf.PlanDecisionApprove, "")

	// 因为批准执行后首条 todo_write 往往需要数秒才返回，所以若尚无进行中步骤，提前将首个待执行步骤置为 TodoInProgress，避免整卡全空心圆待机。
	if firstInProgressStepID(st.Plan.Steps) == "" {
		for i := range st.Plan.Steps {
			if st.Plan.Steps[i].State == corewf.TodoPending {
				st.Plan.Steps[i].State = corewf.TodoInProgress
				st.SelectedStepID = st.Plan.Steps[i].ID
				break
			}
		}
	}
	m.emit(st, PlanChangeApproved, st.SelectedStepID)
	return ApprovePlanResult{
		Plan:         st.Plan.Clone(),
		Diff:         diff,
		Prompt:       prompt,
		RemovedEmpty: removedEmpty,
	}, true
}

// SetPhase 原地切换运行阶段（如 Pause / Resume 切换 PhasePaused <-> PhaseRunning）。
func (m *UnifiedPlanManager) SetPhase(sid string, phase corewf.PlanPhase) bool {
	st := m.Get(sid)
	if st == nil || st.Plan == nil {
		return false
	}
	next := corewf.NormalizePlanPhase(phase, "")
	if next == "" || st.Plan.Phase == next {
		return false
	}
	st.Plan.Phase = next
	m.emit(st, PlanChangePhase, "")
	return true
}

// UpdateStepState 更新单个步骤的执行态与可选错误信息（支持失败后 Retry 重置或 Skip 跳过）。
func (m *UnifiedPlanManager) UpdateStepState(sid, stepID string, state corewf.TodoStatus, errMsg string) bool {
	st := m.Get(sid)
	if st == nil || st.Plan == nil {
		return false
	}
	idx := findStepIndex(st.Plan.Steps, stepID)
	if idx < 0 {
		return false
	}
	cur := &st.Plan.Steps[idx]
	trimmedErr := strings.TrimSpace(errMsg)
	if cur.State == state && cur.Error == trimmedErr {
		return false
	}
	cur.State = state
	cur.Error = trimmedErr
	if corewf.AllCompleted(corewf.PlanStepsToTodos(st.Plan.Steps)) {
		st.Plan.Phase = corewf.PhaseDone
	} else if state == corewf.TodoInProgress || state == corewf.TodoPending {
		if st.Plan.Phase == corewf.PhasePaused || st.Plan.Phase == corewf.PhaseDone {
			st.Plan.Phase = corewf.PhaseRunning
		}
		if state == corewf.TodoInProgress && !st.UserPinnedStep {
			st.SelectedStepID = cur.ID
		}
	}
	m.emit(st, PlanChangeStepState, cur.ID)
	return true
}

// BuildPlanReplyForApprove 锁定计划并生成供 submit_plan 审批通道回传的 PlanReply；
// 若 handoff=true（交接至新会话执行），则在生成修订快照后清理源会话草案而不将其锁入 PhaseRunning。
func (m *UnifiedPlanManager) BuildPlanReplyForApprove(sid string, enableAuto, handoff bool, handoffModel, note string) (PlanReply, ApprovePlanResult, bool) {
	res, ok := m.ApprovePlan(sid)
	if !ok {
		return PlanReply{}, ApprovePlanResult{}, false
	}
	if handoff {
		m.CleanupSession(sid, "")
	}
	var diffPtr *corewf.PlanRevisionDiff
	if res.Diff.HasChanges() {
		d := res.Diff
		diffPtr = &d
	}
	reply := PlanReply{
		Accept:       true,
		Action:       corewf.PlanDecisionApprove,
		EnableAuto:   enableAuto,
		Handoff:      handoff,
		HandoffModel: strings.TrimSpace(handoffModel),
		Note:         strings.TrimSpace(note),
		RevisedPlan:  res.Plan.Clone(),
		RevisionDiff: diffPtr,
	}
	return reply, res, true
}

// BuildPlanReplyForKeepPlanning 进入 Review 态并生成供 submit_plan 通道回传 AI Review 的 PlanReply。
func (m *UnifiedPlanManager) BuildPlanReplyForKeepPlanning(sid, feedback string) (PlanReply, bool) {
	revised, diff, _, ok := m.BeginKeepPlanning(sid, feedback)
	if !ok {
		return PlanReply{}, false
	}
	var diffPtr *corewf.PlanRevisionDiff
	if diff.HasChanges() {
		d := diff
		diffPtr = &d
	}
	return PlanReply{
		Accept:       false,
		Action:       corewf.PlanDecisionKeepPlanning,
		Feedback:     strings.TrimSpace(feedback),
		RevisedPlan:  revised,
		RevisionDiff: diffPtr,
	}, true
}

// LoadDraftFromPayload 将 submit_plan 载荷转换为统一草案并装载（若正处于 PhaseReviewing 则自动合并保留用户编辑并标 Suggested）。
func (m *UnifiedPlanManager) LoadDraftFromPayload(sid, requestID, modelName, providerID string, pp *PlanPayload) *SessionPlanState {
	if m == nil || pp == nil {
		return nil
	}
	draft := pp.ToUnifiedPlan(sid)
	if draft == nil {
		return nil
	}
	if strings.TrimSpace(draft.ModelName) == "" {
		draft.ModelName = strings.TrimSpace(modelName)
	}
	if strings.TrimSpace(draft.ProviderID) == "" {
		draft.ProviderID = strings.TrimSpace(providerID)
	}
	return m.LoadDraft(sid, requestID, draft)
}

// SyncFromTodoTool 将一次成功的 todo_write 工具结果/入参直接同步入统一计划运行态（普通自动模式跳过草案直进 Running）。
func (m *UnifiedPlanManager) SyncFromTodoTool(sid, modelName string, details, input json.RawMessage) *SessionPlanState {
	if m == nil || strings.TrimSpace(sid) == "" {
		return nil
	}
	var det corewf.TodoDetails
	if len(details) > 0 && json.Unmarshal(details, &det) == nil && det.Todos != nil {
		// decoded details directly
	} else if len(input) > 0 {
		var in corewf.TodoWriteInput
		if json.Unmarshal(input, &in) == nil && in.Todos != nil {
			det = corewf.TodoDetails{PlanID: in.PlanID, Goal: in.Goal, Phase: in.Phase, Todos: in.Todos}
		}
	}
	if len(det.Todos) == 0 {
		return nil
	}
	up := corewf.UpgradeLegacyTodoDetails(det, det.PlanID, sid)
	if strings.TrimSpace(up.ModelName) == "" {
		up.ModelName = strings.TrimSpace(modelName)
	}
	return m.SyncExecutionPlan(sid, up)
}

// SyncFromApprovedPlanTool 在 submit_plan 返回已批准结果时兜底同步至统一计划运行态（不替换既有 PlanID）。
func (m *UnifiedPlanManager) SyncFromApprovedPlanTool(sid, modelName string, details json.RawMessage) *SessionPlanState {
	if m == nil || strings.TrimSpace(sid) == "" || len(details) == 0 {
		return nil
	}
	var det corewf.PlanDetails
	if json.Unmarshal(details, &det) != nil || det.Status != "approved" || det.Handoff {
		return nil
	}
	if cur := m.Get(sid); cur != nil && cur.Plan != nil &&
		cur.Plan.Phase != corewf.PhaseDraft && cur.Plan.Phase != corewf.PhaseReviewing && cur.Plan.Phase != corewf.PhaseDone {
		return cur
	}
	up := corewf.UpgradeLegacyPlanDetails(det, det.PlanID, sid)
	up.Phase = corewf.PhaseRunning
	if strings.TrimSpace(up.ModelName) == "" {
		up.ModelName = strings.TrimSpace(modelName)
	}
	return m.SyncExecutionPlan(sid, up)
}

// SyncFromToolDone 在工具调用无错完成时统一同步 todo_write 或 submit_plan 结果至计划运行态。
func (m *UnifiedPlanManager) SyncFromToolDone(sid, modelName, toolName string, details, input json.RawMessage) *SessionPlanState {
	switch toolName {
	case "todo_write":
		return m.SyncFromTodoTool(sid, modelName, details, input)
	case "submit_plan":
		return m.SyncFromApprovedPlanTool(sid, modelName, details)
	default:
		return nil
	}
}

// ApproveIfDraft 若指定会话当前处于 Draft/Reviewing 态，则原地锁定切入 Running 态（供非 UI 路径批准兜底）。
func (m *UnifiedPlanManager) ApproveIfDraft(sid string) {
	if st := m.Get(sid); st != nil && st.Plan != nil && (st.Plan.Phase == corewf.PhaseDraft || st.Plan.Phase == corewf.PhaseReviewing) {
		m.ApprovePlan(sid)
	}
}

// ConsumeRequestID 在 Keep planning 结算已消费的审批请求 ID 时解绑 RequestID，保持 PhaseReviewing 等待 AI 复核回传。
func (m *UnifiedPlanManager) ConsumeRequestID(sid, reqID string) {
	st := m.Get(sid)
	if st == nil || (reqID != "" && st.RequestID != reqID) {
		return
	}
	st.RequestID = ""
}

// DismissDraft 在用户拒绝计划、审批过期或 Handoff 移交新会话时清理源会话尚未锁定的草案，防止对话流残留僵尸草案卡。
func (m *UnifiedPlanManager) DismissDraft(sid, reqID string) {
	st := m.Get(sid)
	if st == nil || st.Plan == nil {
		return
	}
	if reqID != "" && st.RequestID != "" && st.RequestID != reqID {
		return
	}
	if st.Plan.Phase != corewf.PhaseDraft && st.Plan.Phase != corewf.PhaseReviewing {
		return
	}
	sid = st.SessionID
	delete(m.sessions, sid)
	if sig, ok := m.signals[sid]; ok && sig != nil {
		sig.Set(sig.Peek() + 1)
	}
	if m.onChange != nil {
		m.onChange(PlanChangeEvent{SessionID: sid, PlanID: st.Plan.PlanID, Kind: PlanChangeCleared, Revision: st.Revision + 1})
	}
}

// ClearRequestID 在计划请求超时或取消时解绑待批请求 ID，若仍处于 Reviewing 则恢复 Draft 防止界面卡死。
func (m *UnifiedPlanManager) ClearRequestID(sid, reqID string) {
	st := m.Get(sid)
	if st == nil || (reqID != "" && st.RequestID != reqID) {
		return
	}
	st.RequestID = ""
	if st.Plan != nil && st.Plan.Phase == corewf.PhaseReviewing {
		st.Plan.Phase = corewf.PhaseDraft
		m.emit(st, PlanChangePhase, "")
	}
}
