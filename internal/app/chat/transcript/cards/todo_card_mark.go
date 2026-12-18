// todo_card_mark.go 负责统一计划与待办清单的步骤状态判定、合成续跑/跳过提示词、纯 1.0 响应式标签与钩子、
// agentplan 快照投影以及对话流按回合状态胶囊锚点拼接。
package cards

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/agentplan"
)

// todoStepState 刻画进行中待办项所处的真实轮次状态：
// 仅用户主动按停算 Paused；安全策略拦截算 Blocked；其余未运行且未出错态为 Idle。
type todoStepState struct {
	Running, Paused, Failed, Idle, Blocked bool
	StopReason                             session.TurnStopReason
}

func resolveTodoStepState(view *state.SessionView) todoStepState {
	if view == nil {
		return todoStepState{Idle: true}
	}
	running := view.Cancel != nil
	var lastAssistant *state.ChatMessage
	for i := len(view.Messages) - 1; i >= 0; i-- {
		if m := view.Messages[i]; m != nil && !m.Mine {
			lastAssistant = m
			break
		}
	}
	var stopReason session.TurnStopReason
	if view.LastStop != nil {
		stopReason = view.LastStop.Reason
	}
	blocked := lastAssistant != nil && lastAssistant.Failed != "" && lastAssistant.FailedHint == "blocked"
	lastFailed := lastAssistant != nil && lastAssistant.Failed != "" && !lastAssistant.Stopped
	paused := !running && stopReason == session.StopReasonAborted
	failed := !running && !paused && !blocked && (lastFailed || stopReason == session.StopReasonError)
	return todoStepState{Running: running, Paused: paused, Failed: failed, Idle: !running && !paused && !failed, Blocked: blocked, StopReason: stopReason}
}

func resolveTodoCarryOnPrompt(st todoStepState, unfinished int) string {
	return statewf.TodoCarryOnPrompt(st.Failed, string(st.StopReason), unfinished)
}
func triggerTodoCarryOn(a *state.App, h *Host, sessionID string, st todoStepState, unfinished int, customPrompt string) {
	host, prompt := h.orEmpty(), customPrompt
	if prompt == "" {
		prompt = resolveTodoCarryOnPrompt(st, unfinished)
	}
	if sessionID != "" && host.CarryOnSession != nil {
		host.CarryOnSession(sessionID, prompt)
		return
	}
	if st.Failed && customPrompt == "" && host.RetryTurnFromTodo != nil {
		host.RetryTurnFromTodo(a.WindowPopoutPaneID(), sessionID)
		return
	}
	if sessionID != "" && host.ContinueSession != nil {
		host.ContinueSession(sessionID)
	} else if host.ContinueCurrent != nil {
		host.ContinueCurrent()
	}
}
func triggerTodoSkipStep(a *state.App, h *Host, sessionID, stepID string) {
	triggerTodoCarryOn(a, h, sessionID, todoStepState{}, 1, statewf.TodoSkipStepPrompt(stepID))
}

func buildAgentPlanLabels(m locales.Messages) agentplan.Labels {
	return agentplan.Labels{
		PlanTitle:          m.TodoPlanTitle(),
		StepCount:          m.TodoStepCount,
		ProgressCount:      m.TodoProgressOf,
		AddedByAgent:       m.TodoAddedByAgent(),
		FailedBadge:        m.TodoFailed(),
		SkippedBadge:       m.TodoSkipped(),
		Retry:              m.TodoRetry(),
		RetryTip:           m.TodoRetryStep(),
		Skip:               m.TodoSkip(),
		Pause:              m.TodoPause(),
		PendingCount:       m.TodoPendingCount,
		SubstepCount:       m.TodoSubstepCount,
		SubstepShowAll:     m.TodoSubstepShowAll,
		SubstepShowLess:    m.TodoSubstepShowLess(),
		AddStep:            m.PlanDraftAddStep(),
		AddStepPlaceholder: m.PlanDraftAddStepPlaceholder(),
		CancelAddStep:      m.PlanDraftCancelAddStep(),
		KeepPlanning:       m.PlanDraftKeepPlanning(),
		ReviewingPlan:      m.PlanDraftReviewing(),
		ApprovePlan:        m.PlanDraftApprove(),
		SuggestedBadge:     m.PlanDraftSuggested(),
		DragToReorder:      m.PlanDraftDragToReorder(),
		DeleteStep:         m.PlanDraftDeleteStep(),
		StepTitleLabel:     m.PlanDraftStepTitleLabel(),
		InspectStep:        m.PlanDraftInspectStep(),
		OpenDetail:         m.TodoPlanDetailButton(),
		CollapsePlan:       m.PlanCollapseLabel(),
		ExpandPlan:         m.PlanExpandLabel(),
	}
}

func buildAgentPlanHooks(sid string, readModel func() (string, string), readReduced func() bool) agentplan.Hooks {
	initReduced := func() bool { return readReduced != nil && ui.Untrack(readReduced) }
	return agentplan.Hooks{
		BrandMark: func(size float32, active func() bool, hovered *ui.Signal[bool]) {
			mid, mname := readModel()
			if active == nil && hovered == nil {
				kit.BuildModelBrandIcon(kit.BrandOfModel(mid, mname), size)
				return
			}
			key := fmt.Sprintf("todo-brand-%s-%.0f", sid, size)
			switch {
			case active != nil && hovered != nil:
				kit.DrawModelBrandMark(key, mid, mname, size, active, hovered, initReduced())
			case active != nil:
				kit.DrawModelBrandMark(key, mid, mname, size, active, false, initReduced())
			default:
				kit.DrawModelBrandMark(key, mid, mname, size, false, hovered, initReduced())
			}
		},
		Chevron: func(open *ui.Signal[bool], size float32, col func() s.Color) {
			kit.DropdownChevron("todo-chevron-"+sid, open, size, col)
		},
	}
}

var projectedStepStateMap = [...]agentplan.StepState{
	statewf.ProjectedStepPending: agentplan.StepPending, statewf.ProjectedStepActive: agentplan.StepActive,
	statewf.ProjectedStepPaused: agentplan.StepPaused, statewf.ProjectedStepDone: agentplan.StepDone,
	statewf.ProjectedStepFailed: agentplan.StepFailed, statewf.ProjectedStepSkipped: agentplan.StepSkipped,
}
var projectedPlanStatusMap = [...]agentplan.PlanStatus{
	statewf.ProjectedPlanIdle: agentplan.StatusIdle, statewf.ProjectedPlanRunning: agentplan.StatusRunning,
	statewf.ProjectedPlanPaused: agentplan.StatusPaused, statewf.ProjectedPlanFailed: agentplan.StatusFailed,
	statewf.ProjectedPlanCompleted: agentplan.StatusCompleted, statewf.ProjectedPlanDraft: agentplan.StatusDraft,
}

func buildAgentPlanSnapshot(
	a *state.App,
	view *state.SessionView,
	tl statewf.TodoTimelineSnap,
	st todoStepState,
	listMaxH float32,
	compactHint bool,
	m locales.Messages,
) agentplan.Snapshot {
	planKey := planSessionKey(view, "")
	var pendingPayload *statewf.PlanPayload
	if pa := FindPendingPlanForSession(a, planKey); pa != nil {
		pendingPayload = pa.PlanPayload
	}
	canActGlobal := !st.Blocked && (st.Running || st.Failed || !HasBlockingBackgroundWork(a, view.Id))
	var proj statewf.ProjectedPlan
	if up, planSt := statewf.ResolveActivePlanSnapshot(a.AgentRuntime.Workflow.Plans, planKey, pendingPayload); up != nil {
		_, fallbackModel := resolveTodoModelBrand(a, "")
		proj = statewf.ProjectUnifiedPlan(up, planSt, tl, fallbackModel, st.Running, st.Paused, st.Failed, canActGlobal)
		if up.Phase != workflow.PhaseDraft && up.Phase != workflow.PhaseReviewing && len(tl.Items) > 0 && len(proj.Steps) > 0 {
			reconcileCrossTurnPlanProjection(a, view, tl, &proj)
		}
	} else {
		proj = statewf.ProjectLegacyTodos(tl, st.Running, st.Paused, st.Failed, canActGlobal)
	}
	steps := make([]agentplan.Step, 0, len(proj.Steps))
	for _, ps := range proj.Steps {
		steps = append(steps, agentplan.Step{
			ID: ps.ID, Title: ps.Title, ActiveTitle: ps.ActiveTitle, State: projectedStepStateMap[ps.State],
			DurationSec: ps.DurationSec, AddedByAgent: ps.AddedByAgent, Suggested: ps.Suggested,
			Note: ps.Note, Substeps: mapSubstepsForStep(ps.TraceSubs, ps.RawSubs, ps.ID, m),
			Error: ps.Error, HasDetail: ps.HasDetail, CanAct: ps.CanAct,
		})
	}
	return agentplan.Snapshot{
		Goal:          proj.Goal,
		Status:        projectedPlanStatusMap[proj.Status],
		Steps:         steps,
		TotalDoneSec:  proj.TotalDoneSec,
		ListMaxHeight: listMaxH,
		CompactHint:   compactHint,
		ModelName:     proj.ModelName,
		Reviewing:     proj.Reviewing,
	}
}

func mapSubstepsForStep(traceSubs []statewf.TodoSubstepMeta, rawSubs []string, stepID string, m locales.Messages) []agentplan.Substep {
	if len(traceSubs) > 0 {
		texts := make([]string, len(traceSubs))
		counts := make(map[string]int, len(traceSubs))
		for i, sub := range traceSubs {
			texts[i] = localizeSubstepText(sub, m)
			counts[texts[i]]++
		}
		seen := make(map[string]int, len(counts))
		subs := make([]agentplan.Substep, 0, len(traceSubs))
		for i, sub := range traceSubs {
			txt := texts[i]
			seen[txt]++
			dur := ""
			if sub.State != statewf.TodoSubstepRunning && sub.DurationSec > 0 {
				dur = agentplan.FormatDuration(sub.DurationSec)
			}
			subMeta := dur
			if counts[txt] > 1 {
				if dur != "" {
					subMeta = fmt.Sprintf("#%d · %s", seen[txt], dur)
				} else {
					subMeta = fmt.Sprintf("#%d", seen[txt])
				}
			}
			subs = append(subs, agentplan.Substep{
				ID: sub.ID, Kind: mapSubstepKind(sub.Kind), Text: txt,
				State: mapSubstepState(sub.State), Meta: subMeta,
			})
		}
		return subs
	}
	if len(rawSubs) == 0 {
		return nil
	}
	subs := make([]agentplan.Substep, 0, len(rawSubs))
	for idx, raw := range rawSubs {
		if txt := strings.TrimSpace(raw); txt != "" {
			subs = append(subs, agentplan.Substep{
				ID:    fmt.Sprintf("lit-%s-%d", stepID, idx),
				Kind:  mapSubstepKind(statewf.InferSubstepKindFromText(txt)),
				Text:  txt,
				State: agentplan.SubstepDone,
			})
		}
	}
	return subs
}

var substepKindTable = map[string]agentplan.SubstepKind{
	"read": agentplan.SubstepRead, "create": agentplan.SubstepCreate, "edit": agentplan.SubstepEdit,
	"search": agentplan.SubstepSearch, "run": agentplan.SubstepRun, "test": agentplan.SubstepTest,
	"agent": agentplan.SubstepAgent, "web": agentplan.SubstepWeb,
}

func reconcileCrossTurnPlanProjection(a *state.App, view *state.SessionView, tl statewf.TodoTimelineSnap, proj *statewf.ProjectedPlan) {
	allAdded := true
	for _, ps := range proj.Steps {
		if !ps.AddedByAgent {
			allAdded = false
			break
		}
	}
	_, reset := buildTodoTimelineSnapEx(a, view, tl.Signature)
	if !allAdded && !(reset && len(proj.Steps) == len(tl.Items)) {
		return
	}
	if (strings.TrimSpace(proj.Goal) == "" || reset) && strings.TrimSpace(tl.PlanTitle) != "" {
		proj.Goal = tl.PlanTitle
	}
	for i := range proj.Steps {
		proj.Steps[i].AddedByAgent = tl.StepMeta[proj.Steps[i].ID].AddedByAgent
	}
}
func mapSubstepKind(kind string) agentplan.SubstepKind {
	if k, ok := substepKindTable[kind]; ok {
		return k
	}
	return agentplan.SubstepOther
}
func mapSubstepState(st statewf.TodoSubstepState) agentplan.SubstepState {
	if st == statewf.TodoSubstepRunning {
		return agentplan.SubstepRunning
	}
	if st == statewf.TodoSubstepFailed {
		return agentplan.SubstepFailed
	}
	return agentplan.SubstepDone
}
func localizeSubstepText(sub statewf.TodoSubstepMeta, m locales.Messages) string {
	if sub.Literal != "" {
		return sub.Literal
	}
	tgt := strings.TrimSpace(sub.Target)
	if statewf.HasSubstepVerbPrefix(sub.Kind, tgt) {
		return tgt
	}
	if sub.Kind == "agent" && tgt == "" {
		return m.TodoSubstepAgentDefault()
	}
	fns := map[string]func(string) string{
		"agent": m.TodoSubstepAgent, "test": m.TodoSubstepTest, "web": m.TodoSubstepWeb,
		"read": m.TodoSubstepRead, "create": m.TodoSubstepCreate, "edit": m.TodoSubstepEdit,
		"search": m.TodoSubstepSearch, "run": m.TodoSubstepRun,
	}
	if fn := fns[sub.Kind]; fn != nil {
		return fn(tgt)
	}
	return tgt
}
func buildSubstepFromToolCall(tc *state.ToolCallEntry, fallbackID string) (statewf.TodoSubstepMeta, bool) {
	if tc == nil {
		return statewf.TodoSubstepMeta{}, false
	}
	pa, id, durSec := tc.EnsureParsedArgs(), strings.TrimSpace(tc.Id), 0
	if id == "" {
		id = fallbackID
	}
	if tc.DurationMs > 0 {
		durSec = statewf.RoundTodoDurationSec(time.Duration(tc.DurationMs) * time.Millisecond)
	} else if !tc.StartedAt.IsZero() && !tc.FinishedAt.IsZero() && tc.FinishedAt.After(tc.StartedAt) {
		durSec = statewf.RoundTodoDurationSec(tc.FinishedAt.Sub(tc.StartedAt))
	}
	return statewf.BuildSubstepFromToolInput(statewf.TodoToolInputSnapshot{
		ID: id, Name: tc.Name, Summary: tc.Summary, Description: pa.Description, Path: pa.Path, StreamedPath: tc.StreamedPath,
		Command: pa.Command, BashSummary: pa.BashSummary, Pattern: pa.Pattern, Query: pa.Query, URL: pa.URL,
		Input: pa.Effective, PartialInput: tc.PartialInput, Done: tc.Done, Failed: tc.IsRealFailure(), DurationSec: durSec,
	})
}
func resolveTodoFullGoal(a *state.App, view *state.SessionView, approvedTitle string, firstTodoMsgIdx int) string {
	if t := strings.TrimSpace(approvedTitle); t != "" {
		return t
	}
	limit := len(view.Messages)
	if firstTodoMsgIdx >= 0 && firstTodoMsgIdx < limit {
		limit = firstTodoMsgIdx
	}
	for i := limit - 1; i >= 0; i-- {
		if m := view.Messages[i]; m != nil && m.Mine && !m.Steered {
			if txt := statewf.TodoFirstNonEmptyLine(m.Text); txt != "" {
				return strings.TrimSpace(txt)
			}
		}
	}
	if a != nil && view.Id != "" {
		for _, sess := range a.Sessions {
			if sess.ID == view.Id {
				return strings.TrimSpace(sess.Title)
			}
		}
	}
	return ""
}
func resolveTodoModelBrand(a *state.App, msgModelID string) (string, string) {
	modelID := strings.TrimSpace(msgModelID)
	if a == nil {
		return modelID, ""
	}
	if modelID != "" {
		for _, m := range a.Models {
			if m.ModelID == modelID || m.Id == modelID {
				return modelID, m.Name
			}
		}
		return modelID, ""
	}
	if a.ModelIdx >= 0 && a.ModelIdx < len(a.Models) {
		return a.Models[a.ModelIdx].ModelID, a.Models[a.ModelIdx].Name
	}
	return "", ""
}

// isPlanDraftPhase 报告当前会话计划是否处于需要用户审核编辑的 Draft/Reviewing 态（仅该态默认展开）。
func isPlanDraftPhase(a *state.App, view *state.SessionView, planKey string) bool {
	if a == nil {
		return false
	}
	var pendingPayload *statewf.PlanPayload
	if pa := FindPendingPlanForSession(a, planKey); pa != nil {
		pendingPayload = pa.PlanPayload
	}
	up, _ := statewf.ResolveActivePlanSnapshot(a.AgentRuntime.Workflow.Plans, planKey, pendingPayload)
	return up != nil && (up.Phase == workflow.PhaseDraft || up.Phase == workflow.PhaseReviewing)
}

// TodoPlacement 枚举旧待办清单卡的唯一合法落位，架构层保证同屏严格互斥（至多显示 1 张）。
type TodoPlacement uint8

const (
	TodoPlacementNone TodoPlacement = iota
	TodoPlacementTranscript
	TodoPlacementDocked
	TodoPlacementFloating
	TodoPlacementInline
)

// ResolveTodoPlacement 按偏好设置、环境停靠态与实时主列宽唯一判定待办卡归属位。
// 非会话末尾且非右侧环境并排停靠时，宽屏与窄屏统一收口至底部输入框正上方停靠区（不再漂浮右上角压盖正文）。
func ResolveTodoPlacement(a *state.App, envDocked bool, colWidth float32) TodoPlacement {
	switch {
	case a == nil:
		return TodoPlacementNone
	case a.Prefs.TodoInTranscript():
		return TodoPlacementTranscript
	case envDocked:
		return TodoPlacementDocked
	case colWidth > 0:
		return TodoPlacementInline
	}
	return TodoPlacementNone
}

func buildDynamicUnifiedPlanCallbacks(
	a *state.App,
	h *Host,
	readCur func() (*state.SessionView, string, string),
) agentplan.Callbacks {
	plans := a.AgentRuntime.Workflow.Plans
	ensurePlanLoaded := func(view *state.SessionView, planKey string) {
		if planKey == "" || plans.Get(planKey) != nil {
			return
		}
		if pa := FindPendingPlanForSession(a, planKey); pa != nil && pa.PlanPayload != nil {
			_, mName := resolveTodoModelBrand(a, "")
			plans.LoadDraftFromPayload(planKey, pa.Req.ID, mName, "", pa.PlanPayload)
			return
		}
		if tl := ExtractSessionTodoTimelineCached(a, view); len(tl.Items) > 0 {
			plans.SyncTodos(planKey, tl.PlanTitle, tl.Items)
		}
	}
	resolvePendingReqID := func(planKey string) string {
		if st := plans.Get(planKey); st != nil && strings.TrimSpace(st.RequestID) != "" {
			return st.RequestID
		}
		if pa := FindPendingPlanForSession(a, planKey); pa != nil {
			return pa.Req.ID
		}
		return ""
	}
	readUnfinished := func(view *state.SessionView, planKey string) (todoStepState, int) {
		if st := plans.Get(planKey); st != nil && st.Plan != nil {
			unfinished := 0
			for _, sp := range st.Plan.Steps {
				if !workflow.IsTodoSettled(sp.State) {
					unfinished++
				}
			}
			return resolveTodoStepState(view), unfinished
		}
		return resolveTodoStepState(view), CountIncompleteTodos(view)
	}
	openDetail := func(stepID string) {
		view, _, planKey := readCur()
		if view == nil {
			return
		}
		tl := ExtractSessionTodoTimelineCached(a, view)
		ensurePlanLoaded(view, planKey)
		explicitStep := stepID != ""
		if !explicitStep {
			if st := plans.Get(planKey); st != nil && st.Plan != nil {
				stepID = pickDefaultDetailStepID(st.Plan.Steps)
			} else if len(tl.Items) > 0 {
				stepID = pickDefaultDetailTodoID(tl.Items)
			}
		}
		if stepID != "" {
			if explicitStep {
				plans.SelectStep(planKey, stepID)
			} else {
				plans.SelectStepAuto(planKey, stepID)
			}
		}
		if h.OpenPlanPanel == nil {
			return
		}
		reqID := resolvePendingReqID(planKey)
		title, md := "", ""
		if st := plans.Get(planKey); st != nil && st.Plan != nil {
			title = strings.TrimSpace(st.Plan.DisplayGoal())
			md = st.Plan.RenderMarkdown()
		}
		h.OpenPlanPanel(planKey, reqID, title, "", md)
	}
	return agentplan.Callbacks{
		OnToggleOpen: func(open bool) {
			if _, sid, _ := readCur(); sid != "" {
				a.AgentRuntime.Workflow.TodoOpen[sid] = open
			}
		},
		OnSelectStep: func(stepID string) {
			view, _, planKey := readCur()
			if view == nil {
				return
			}
			ensurePlanLoaded(view, planKey)
			if stepID != "" {
				plans.SelectStep(planKey, stepID)
			}
			// Draft 草案态点击步骤标题用于原地编辑改名，不自动抢焦弹出右侧面板（可点顶栏「详情」打开）；
			// 非 Draft 执行态无原地编辑，主动点击任意步骤直接打开右侧 panel/plan 定位该步骤详情。
			if !isPlanDraftPhase(a, view, planKey) {
				openDetail(stepID)
			}
		},
		OnOpenDetail: func() { openDetail("") },
		OnEditStep: func(stepID, newTitle string) {
			view, _, planKey := readCur()
			ensurePlanLoaded(view, planKey)
			plans.RenameStep(planKey, stepID, newTitle)
		},
		OnReorderStep: func(fromIdx, toIdx int) {
			view, _, planKey := readCur()
			ensurePlanLoaded(view, planKey)
			plans.ReorderStep(planKey, fromIdx, toIdx)
		},
		OnAddStep: func(title string) {
			view, _, planKey := readCur()
			ensurePlanLoaded(view, planKey)
			plans.AddStep(planKey, title)
		},
		OnDeleteStep: func(stepID string) {
			view, _, planKey := readCur()
			ensurePlanLoaded(view, planKey)
			plans.DeleteStep(planKey, stepID)
		},
		OnKeepPlanning: func() {
			view, _, planKey := readCur()
			ensurePlanLoaded(view, planKey)
			reqID, feedback := resolvePendingReqID(planKey), ""
			if rev := a.AgentRuntime.Workflow.PlanReviews[reqID]; rev != nil {
				feedback = rev.CombineNotes()
			}
			if reply, ok := plans.BuildPlanReplyForKeepPlanning(planKey, feedback); ok && reqID != "" && h.ResolvePlanApproval != nil {
				h.ResolvePlanApproval(reqID, reply)
			}
		},
		OnApprove: func() {
			view, _, planKey := readCur()
			ensurePlanLoaded(view, planKey)
			reqID, note := resolvePendingReqID(planKey), ""
			if rev := a.AgentRuntime.Workflow.PlanReviews[reqID]; rev != nil {
				note = rev.CommentNotes()
			}
			if reply, _, ok := plans.BuildPlanReplyForApprove(planKey, false, false, "", note); ok && reqID != "" && h.ResolvePlanApproval != nil {
				h.ResolvePlanApproval(reqID, reply)
			}
		},
		OnRetryStep: func(stepID string) {
			view, _, planKey := readCur()
			if view == nil {
				return
			}
			plans.UpdateStepState(planKey, stepID, workflow.TodoInProgress, "")
			st, n := readUnfinished(view, planKey)
			st.Failed = true
			triggerTodoCarryOn(a, h, view.Id, st, n, "")
		},
		OnSkipStep: func(stepID string) {
			view, _, planKey := readCur()
			if view == nil {
				return
			}
			plans.UpdateStepState(planKey, stepID, workflow.TodoSkipped, "")
			triggerTodoSkipStep(a, h, view.Id, stepID)
		},
	}
}

func pickDefaultDetailStepID(steps []workflow.PlanStep) string {
	var firstFailed, lastDone string
	for _, sp := range steps {
		switch sp.State {
		case workflow.TodoInProgress:
			return sp.ID
		case workflow.TodoFailed:
			if firstFailed == "" {
				firstFailed = sp.ID
			}
		case workflow.TodoCompleted:
			lastDone = sp.ID
		}
	}
	if firstFailed != "" {
		return firstFailed
	}
	if lastDone != "" {
		return lastDone
	}
	if len(steps) > 0 {
		return steps[0].ID
	}
	return ""
}

func pickDefaultDetailTodoID(items []workflow.TodoItem) string {
	var firstFailed, lastDone string
	for _, it := range items {
		switch it.Status {
		case workflow.TodoInProgress:
			return it.ID
		case workflow.TodoFailed:
			if firstFailed == "" {
				firstFailed = it.ID
			}
		case workflow.TodoCompleted:
			lastDone = it.ID
		}
	}
	if firstFailed != "" {
		return firstFailed
	}
	if lastDone != "" {
		return lastDone
	}
	if len(items) > 0 {
		return items[0].ID
	}
	return ""
}
