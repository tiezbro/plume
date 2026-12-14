// checkpoint.go 实现子智能体分段检查点续跑与讨交接（Salvage）护栏、父会话 AwaitWatch 防轮询提醒与同角色并发槽位计算。
package subagents

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

const (
	// StalledContinuations 是待办清单无新增完成项时允许宽限继续的最大连续段数。
	StalledContinuations = 1
	// MaxContinuations 是单个子智能体最多允许自动续段的次数，触达后转入讨交接（Salvage）。
	MaxContinuations = 10
	// AwaitPollNudgeSteps 是存在活跃子智能体时每隔多少次父会话轮询步触发防轮询提醒。
	AwaitPollNudgeSteps = 4
)

type checkpointAction string

const (
	checkpointContinue   checkpointAction = "continue"
	checkpointNudgeTodos checkpointAction = "nudge_todos"
	checkpointSalvage    checkpointAction = "salvage"
	checkpointStop       checkpointAction = "stop"
)

type todoProgress struct {
	HasList   bool `json:"hasList"`
	Total     int  `json:"total"`
	Completed int  `json:"completed"`
}

func (p todoProgress) allCompleted() bool {
	return p.HasList && p.Total > 0 && p.Completed >= p.Total
}

type checkpointDecision struct {
	Action        checkpointAction
	GrantSteps    int
	Continuations int
	StalledRuns   int
	Prompt        string
	Reason        string
}

type checkpointGuard struct {
	mu                   sync.Mutex
	segmentSteps         int
	continuations        int
	stalledRuns          int
	lastCompleted        int
	missingListGraceUsed bool
	salvageIssued        bool
}

func newCheckpointGuard(segmentSteps int) *checkpointGuard {
	return &checkpointGuard{segmentSteps: ClampTurnSteps(segmentSteps)}
}

func (g *checkpointGuard) segmentBudget() int {
	if g == nil {
		return DefaultCheckpointTurns
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.segmentSteps
}

// evaluateCheckpoint 在子智能体单段步数耗尽（max_turns/max_steps）且尚未提交 yield 时，
// 按 todo 完成进展决定继续下一段、催促建清单、转入 Salvage 抢救阶段或强制停跑。
func (g *checkpointGuard) evaluateCheckpoint(todo todoProgress) checkpointDecision {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.salvageIssued {
		return checkpointDecision{
			Action:        checkpointStop,
			GrantSteps:    0,
			Continuations: g.continuations,
			StalledRuns:   g.stalledRuns,
			Reason:        "salvage_exhausted",
		}
	}

	if todo.allCompleted() {
		g.salvageIssued = true
		return checkpointDecision{
			Action:        checkpointSalvage,
			GrantSteps:    SalvageSteps,
			Continuations: g.continuations,
			StalledRuns:   g.stalledRuns,
			Reason:        "todos_completed_not_stopped",
			Prompt:        "All todo items are already marked completed. Stop doing extra work and immediately call `yield` with your final handoff within the remaining salvage steps.",
		}
	}

	if g.continuations >= MaxContinuations {
		g.salvageIssued = true
		return checkpointDecision{
			Action:        checkpointSalvage,
			GrantSteps:    SalvageSteps,
			Continuations: g.continuations,
			StalledRuns:   g.stalledRuns,
			Reason:        "max_continuations",
			Prompt:        fmt.Sprintf("You reached the maximum continuation limit (%d segments). Wrap up now and call `yield` with your best handoff summary within the remaining %d steps.", MaxContinuations, SalvageSteps),
		}
	}

	if !todo.HasList || todo.Total <= 0 {
		if !g.missingListGraceUsed {
			g.missingListGraceUsed = true
			g.continuations++
			return checkpointDecision{
				Action:        checkpointNudgeTodos,
				GrantSteps:    g.segmentSteps,
				Continuations: g.continuations,
				StalledRuns:   g.stalledRuns,
				Reason:        "missing_todo_list",
				Prompt:        "Create a concise `todo_write` checklist tracking your remaining work and mark items completed as you finish them so progress can be verified at the next checkpoint.",
			}
		}
		g.salvageIssued = true
		return checkpointDecision{
			Action:        checkpointSalvage,
			GrantSteps:    SalvageSteps,
			Continuations: g.continuations,
			StalledRuns:   g.stalledRuns,
			Reason:        "no_todo_list_after_nudge",
			Prompt:        fmt.Sprintf("No todo list was created after the previous reminder. Stop exploring and call `yield` immediately with your current findings within the remaining %d steps.", SalvageSteps),
		}
	}

	if todo.Completed > g.lastCompleted {
		g.lastCompleted = todo.Completed
		g.stalledRuns = 0
		g.continuations++
		return checkpointDecision{
			Action:        checkpointContinue,
			GrantSteps:    g.segmentSteps,
			Continuations: g.continuations,
			StalledRuns:   0,
			Reason:        "progress",
			Prompt:        fmt.Sprintf("Checkpoint continuation granted (%d steps). Continue working through your remaining todo items and conclude cleanly once done.", g.segmentSteps),
		}
	}

	g.stalledRuns++
	if g.stalledRuns <= StalledContinuations {
		g.continuations++
		return checkpointDecision{
			Action:        checkpointContinue,
			GrantSteps:    g.segmentSteps,
			Continuations: g.continuations,
			StalledRuns:   g.stalledRuns,
			Reason:        "stalled_grace",
			Prompt:        "No additional todo items were completed in the last segment. Focus on completing concrete pending items before the next checkpoint or wrap up if blocked.",
		}
	}

	g.salvageIssued = true
	return checkpointDecision{
		Action:        checkpointSalvage,
		GrantSteps:    SalvageSteps,
		Continuations: g.continuations,
		StalledRuns:   g.stalledRuns,
		Reason:        "stalled_limit",
		Prompt:        fmt.Sprintf("No todo progress was made across %d consecutive segments. Stop exploring and call `yield` with your current progress and blockers within the remaining %d steps.", g.stalledRuns, SalvageSteps),
	}
}

// awaitWatch 追踪单个父会话在存在活跃子智能体期间的连续步数，每满 AwaitPollNudgeSteps 步生成防轮询提醒。
type awaitWatch struct {
	steps int
}

func (w *awaitWatch) reset() {
	if w != nil {
		w.steps = 0
	}
}

func (w *awaitWatch) bump() {
	if w != nil {
		w.steps++
	}
}

func (w *awaitWatch) observe(activeCount int, summary string) string {
	if w == nil || activeCount <= 0 {
		w.reset()
		return ""
	}
	w.steps++
	if w.steps < AwaitPollNudgeSteps || w.steps%AwaitPollNudgeSteps != 0 {
		return ""
	}
	if summary != "" {
		return fmt.Sprintf(
			"Reminder: you are still waiting on %d background subagent(s): %s. Stop polling in a loop — conclude this turn so `<subagent_result>` can be delivered automatically when ready.",
			activeCount, summary,
		)
	}
	return fmt.Sprintf(
		"Reminder: you are still waiting on %d background subagent(s). Stop polling in a loop — conclude this turn so `<subagent_result>` can be delivered automatically when ready.",
		activeCount,
	)
}

func (s *subagentsService) observeParentAwait(parentID string, activeCount int, summary string) string {
	pid := strings.TrimSpace(parentID)
	if pid == "" {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if activeCount <= 0 {
		delete(s.awaitWatches, pid)
		return ""
	}
	w := s.awaitWatches[pid]
	if w == nil {
		w = &awaitWatch{}
		s.awaitWatches[pid] = w
	}
	return w.observe(activeCount, summary)
}

func (s *subagentsService) noteParentToolStepWhileActive(parentID string) {
	pid := strings.TrimSpace(parentID)
	if pid == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.runningByPar[pid]) == 0 && len(s.queueByPar[pid]) == 0 {
		delete(s.awaitWatches, pid)
		return
	}
	w := s.awaitWatches[pid]
	if w == nil {
		w = &awaitWatch{}
		s.awaitWatches[pid] = w
	}
	w.bump()
}

func (s *subagentsService) extractChildTodoProgress(
	ctx context.Context,
	host *pluginsdk.Host,
	childSID string,
	payloadTodos *todoProgress,
) todoProgress {
	if payloadTodos != nil && (payloadTodos.HasList || payloadTodos.Total > 0 || payloadTodos.Completed > 0) {
		p := *payloadTodos
		if p.Total > 0 {
			p.HasList = true
		}
		return p
	}
	if host == nil || strings.TrimSpace(childSID) == "" {
		return todoProgress{}
	}
	rawReq, _ := json.Marshal(map[string]any{"sessionId": childSID, "limit": 64})
	res, err := host.Capability(ctx, pluginapi.CapSessionsRead, "messages", "", childSID, rawReq)
	if err != nil || len(bytes.TrimSpace(res.Data)) == 0 {
		return todoProgress{}
	}
	var env struct {
		Messages []struct {
			Content []struct {
				Type  string          `json:"type"`
				Name  string          `json:"name"`
				Input json.RawMessage `json:"input"`
			} `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(res.Data, &env) != nil {
		return todoProgress{}
	}
	for i := len(env.Messages) - 1; i >= 0; i-- {
		blocks := env.Messages[i].Content
		for j := len(blocks) - 1; j >= 0; j-- {
			blk := blocks[j]
			if strings.ToLower(strings.TrimSpace(blk.Name)) != "todo_write" || len(bytes.TrimSpace(blk.Input)) == 0 {
				continue
			}
			var in struct {
				Todos []struct {
					Status string `json:"status"`
				} `json:"todos"`
			}
			if json.Unmarshal(blk.Input, &in) == nil && len(in.Todos) > 0 {
				done := 0
				for _, item := range in.Todos {
					st := strings.ToLower(strings.TrimSpace(item.Status))
					if st == "completed" || st == "done" {
						done++
					}
				}
				return todoProgress{HasList: true, Total: len(in.Todos), Completed: done}
			}
		}
	}
	return todoProgress{}
}

// computeTaskRoleSlot 计算指定任务在同父会话同角色任务中的稳定序号（0 表示首个，供并行多任务头像色偏移）。
func computeTaskRoleSlot(tasks []pluginapi.CollabTaskSnapshot, taskID, agent string) int {
	role := normalizeRoleName(agent)
	tid := strings.TrimSpace(taskID)
	if role == "" || tid == "" || len(tasks) == 0 {
		return 0
	}
	slot := 0
	for _, t := range tasks {
		if normalizeRoleName(t.Agent) != role {
			continue
		}
		if t.ID == tid {
			break
		}
		slot++
	}
	return slot
}

func isCheckpointStopReason(stopReason, payloadOutcome string) bool {
	for _, raw := range []string{stopReason, payloadOutcome} {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "max_turns", "max_steps":
			return true
		}
	}
	return false
}

// tryHandleCheckpointTurn 在子智能体触发 max_turns/max_steps 时评估 todo 进展，
// 若允许自动续跑或进入 Salvage 抢救阶段则立即续发子会话回合并返回 handled=true。
func (s *subagentsService) tryHandleCheckpointTurn(
	ctx context.Context,
	host *pluginsdk.Host,
	childSID string,
	outcome pluginapi.HookOutcome,
	stopReason, payloadOutcome string,
	payloadTodos *todoProgress,
) (handled bool, forcedStopReason string) {
	if host == nil || outcome == pluginapi.OutcomeCancelled || outcome == pluginapi.OutcomeFailed {
		return false, ""
	}
	if !isCheckpointStopReason(stopReason, payloadOutcome) {
		return false, ""
	}

	s.mu.Lock()
	run := s.runBySession[childSID]
	if run == nil || run.YieldAccepted || run.Guard == nil {
		s.mu.Unlock()
		return false, ""
	}
	guard := run.Guard
	parentID := run.ParentSessionID
	epoch := run.Epoch
	taskID := run.TaskID
	snap := s.taskSnapshot[taskID]
	model := firstNonEmpty(snap.Model, run.Model)
	thinking := firstNonEmpty(snap.Thinking, run.Thinking)
	s.mu.Unlock()

	if !s.epochMatches(parentID, epoch) {
		return false, ""
	}

	todos := s.extractChildTodoProgress(ctx, host, childSID, payloadTodos)
	dec := guard.evaluateCheckpoint(todos)
	if dec.Action == checkpointStop {
		return false, firstNonEmpty(dec.Reason, "salvage_exhausted")
	}

	if dec.Action == checkpointSalvage {
		s.mu.Lock()
		if cur := s.runBySession[childSID]; cur == run {
			cur.Salvage = true
		}
		s.mu.Unlock()
	}

	_, err := host.Subsessions().Start(ctx, pluginapi.SubsessionStartRequest{
		SessionID:      childSID,
		Prompt:         dec.Prompt,
		Model:          model,
		ThinkingEffort: thinking,
		IsContinue:     true,
		TaskID:         taskID,
	})
	if err != nil {
		return false, firstNonEmpty(dec.Reason, "max_turns")
	}
	s.refreshSessionSurfaces(ctx, host, parentID)
	return true, ""
}

// finalizeYieldRejected 在 strict 模式 yield 耗尽重试后立即将任务置为 failed(yield_rejected)、
// 释放并发槽位、向父会话回报失败结果并推进排队队列。
func (s *subagentsService) finalizeYieldRejected(
	ctx context.Context,
	host *pluginsdk.Host,
	active *activeRun,
	snap pluginapi.CollabTaskSnapshot,
	errMsg string,
) {
	parentID := firstNonEmpty(snap.ParentSessionID, active.ParentSessionID)
	s.releaseRunningSlot(parentID, snap.ID)

	nowMs := s.nowMs()
	resumable := snap.ChildSessionID != ""
	snap.ParentSessionID = parentID
	snap.State = pluginapi.CollabTaskStateFailed
	snap.StopReason = "yield_rejected"
	snap.Error = strings.TrimSpace(errMsg)
	snap.Resumable = resumable
	snap.UpdatedAt = nowMs
	snap.FinishedAt = nowMs

	if host != nil {
		if up, err := host.Subsessions().UpdateTask(ctx, pluginapi.SubsessionUpdateTaskRequest{
			TaskID:          snap.ID,
			ParentSessionID: parentID,
			ChildSessionID:  snap.ChildSessionID,
			State:           pluginapi.CollabTaskStateFailed,
			StopReason:      "yield_rejected",
			Error:           &snap.Error,
			Resumable:       &resumable,
		}); err == nil && up.Task.ID != "" {
			snap = up.Task
		}
	}
	s.cacheTaskSnapshot(snap)

	alreadyReported := snap.Reported != nil && *snap.Reported
	parentEpochValid := active == nil || s.epochMatches(parentID, active.Epoch)
	if parentEpochValid && !alreadyReported && host != nil && parentID != "" {
		_, enqErr := host.ParentQueue().Enqueue(ctx, pluginapi.ParentEnqueueRequest{
			ParentSessionID: parentID,
			ChildID:         snap.ChildSessionID,
			TaskID:          snap.ID,
			Origin:          "subagent",
			Title:           firstNonEmpty(snap.Description, "@"+snap.Agent),
			Text:            FormatSubagentResult(snap),
			PumpIfIdle:      true,
		})
		if enqErr == nil {
			reported := true
			snap.Reported = &reported
			_, _ = host.Subsessions().UpdateTask(ctx, pluginapi.SubsessionUpdateTaskRequest{
				TaskID:          snap.ID,
				ParentSessionID: parentID,
				Reported:        &reported,
			})
			s.cacheTaskSnapshot(snap)
		}
	}

	s.pumpParentQueue(ctx, host, parentID)
	s.refreshSessionSurfaces(ctx, host, parentID)
}
