// tools.go 实现 task、stop_subagent 与 yield 三个工具处理器，负责派发、续跑、结构化回报校验与单父并发控制。
package subagents

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

type taskToolInput struct {
	Agent        string `json:"agent"`
	SubagentType string `json:"subagent_type"`
	Description  string `json:"description"`
	Prompt       string `json:"prompt"`
	Resume       string `json:"resume"`
	Model        string `json:"model"`
	Thinking     string `json:"thinking"`
}

type stopSubagentInput struct {
	ID string `json:"id"`
}

func (s *subagentsService) handleTaskTool(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.ToolResult{}, err
	}
	var in taskToolInput
	if err := json.Unmarshal(run.Call.Input, &in); err != nil {
		return errorToolResult("invalid task input: " + err.Error()), nil
	}
	if strings.TrimSpace(in.Prompt) == "" {
		return errorToolResult("task requires a non-empty prompt"), nil
	}
	parentID := strings.TrimSpace(run.Call.SessionID)
	if parentID == "" {
		return errorToolResult("task requires an active parent session"), nil
	}
	cwd := strings.TrimSpace(run.Call.CWD)
	if cwd != "" {
		s.recordSessionCWD(parentID, cwd)
	} else {
		cwd = s.lookupSessionCWD(parentID)
	}
	host := s.currentHost(run.Host)

	if resumeRef := strings.TrimSpace(in.Resume); resumeRef != "" {
		return s.handleTaskResume(ctx, host, run, parentID, cwd, resumeRef, in)
	}
	return s.handleTaskDispatch(ctx, host, run, parentID, cwd, in)
}

func (s *subagentsService) handleTaskDispatch(
	ctx context.Context,
	host *pluginsdk.Host,
	run pluginsdk.ToolRun,
	parentID, cwd string,
	in taskToolInput,
) (pluginapi.ToolResult, error) {
	rawAgent := firstNonEmpty(in.Agent, in.SubagentType)
	roleName := normalizeRoleName(firstNonEmpty(rawAgent, "general"))
	if s.isRoleDisabled(roleName) {
		return errorToolResult(fmt.Sprintf("subagent role @%s is currently disabled", roleName)), nil
	}
	role, found := s.resolveRole(ctx, host, run.Call.CallID, parentID, cwd, roleName)
	if !found {
		return errorToolResult(fmt.Sprintf("unknown subagent role %q; inspect agent://roles for available roles", rawAgent)), nil
	}

	taskID := "sa-" + randomHex(6)
	desc := firstNonEmpty(in.Description, firstSummaryLine(in.Prompt, 72), "@"+role.Name)
	model, thinking := s.effectiveModelAndThinking(role, in.Model, in.Thinking)
	nowMs := s.nowMs()

	s.mu.Lock()
	epoch := s.parentEpoch[parentID]
	atCapacity := len(s.runningByPar[parentID]) >= defaultMaxRunningSlots
	item := &queuedTask{
		TaskID:          taskID,
		ParentSessionID: parentID,
		ToolCallID:      strings.TrimSpace(run.Call.CallID),
		Role:            role.Clone(),
		Description:     desc,
		Prompt:          strings.TrimSpace(in.Prompt),
		CWD:             cwd,
		Model:           model,
		Thinking:        thinking,
		Epoch:           epoch,
		CreatedAt:       nowMs,
	}
	if atCapacity {
		s.queueByPar[parentID] = append(s.queueByPar[parentID], item)
		queuePos := len(s.queueByPar[parentID])
		s.mu.Unlock()

		snap := pluginapi.CollabTaskSnapshot{
			ID:              taskID,
			ParentSessionID: parentID,
			ToolCallID:      item.ToolCallID,
			Owner:           PluginID,
			Origin:          pluginapi.CollabTaskOriginLocal,
			Agent:           role.Name,
			Description:     desc,
			Prompt:          item.Prompt,
			CWD:             cwd,
			Model:           model,
			Thinking:        thinking,
			State:           pluginapi.CollabTaskStateQueued,
			CreatedAt:       nowMs,
			UpdatedAt:       nowMs,
		}
		if host != nil {
			if regResp, err := host.Subsessions().RegisterTask(ctx, pluginapi.SubsessionRegisterTaskRequest{Task: snap}); err == nil && regResp.Task.ID != "" {
				snap = regResp.Task
			}
		}
		s.cacheTaskSnapshot(snap)
		s.selectTaskIfUnset(parentID, snap.ID)
		s.refreshSessionSurfaces(ctx, host, parentID)
		msg := fmt.Sprintf("Queued subagent @%s (%s, position #%d behind %d running tasks). Read results later via agent://%s.", role.Name, snap.ID, queuePos, defaultMaxRunningSlots, snap.ID)
		return s.buildTaskToolResult(host, snap, msg), nil
	}

	// 立即占位以防同一父会话并行发起第 5 次 task 调用击穿 MaxRunning 上限。
	s.runningByPar[parentID] = append(s.runningByPar[parentID], taskID)
	s.mu.Unlock()

	snap, err := s.executeNewTask(ctx, host, item)
	if err != nil {
		s.releaseRunningSlot(parentID, taskID)
		s.pumpParentQueue(ctx, host, parentID)
		return errorToolResult("failed to launch subagent: " + err.Error()), nil
	}
	s.refreshSessionSurfaces(ctx, host, parentID)
	msg := fmt.Sprintf("Dispatched subagent @%s (%s, session %s). Results will arrive automatically in <subagent_result>; inspect structured output via agent://%s.", role.Name, snap.ID, snap.ChildSessionID, snap.ID)
	return s.buildTaskToolResult(host, snap, msg), nil
}

func (s *subagentsService) handleTaskResume(
	ctx context.Context,
	host *pluginsdk.Host,
	run pluginsdk.ToolRun,
	parentID, cwd, resumeRef string,
	in taskToolInput,
) (pluginapi.ToolResult, error) {
	task, found := s.lookupTaskByRef(ctx, host, parentID, resumeRef)
	if !found {
		return errorToolResult(fmt.Sprintf("cannot resume subagent task %q: not found", resumeRef)), nil
	}
	if task.ParentSessionID != "" && task.ParentSessionID != parentID {
		return errorToolResult("cannot resume a subagent task belonging to another parent session"), nil
	}
	if task.IsProviderNative() || strings.TrimSpace(task.ChildSessionID) == "" {
		return errorToolResult(fmt.Sprintf("subagent task %q has no resumable local child session", task.ID)), nil
	}
	if task.State.IsActive() {
		return errorToolResult(fmt.Sprintf("subagent task %q is still %s", task.ID, task.State)), nil
	}

	role, ok := s.resolveRole(ctx, host, run.Call.CallID, parentID, firstNonEmpty(cwd, task.CWD), task.Agent)
	if !ok {
		role = fallbackReadOnlyRole(task.Agent)
	}
	model, thinking := s.effectiveModelAndThinking(role, firstNonEmpty(in.Model, task.Model), firstNonEmpty(in.Thinking, task.Thinking))
	nowMs := s.nowMs()
	desc := firstNonEmpty(in.Description, task.Description, "@"+role.Name)

	s.mu.Lock()
	epoch := s.parentEpoch[parentID]
	atCapacity := len(s.runningByPar[parentID]) >= defaultMaxRunningSlots
	item := &queuedTask{
		TaskID:          task.ID,
		ParentSessionID: parentID,
		ToolCallID:      strings.TrimSpace(run.Call.CallID),
		ResumeSessionID: task.ChildSessionID,
		Role:            role.Clone(),
		Description:     desc,
		Prompt:          strings.TrimSpace(in.Prompt),
		CWD:             firstNonEmpty(cwd, task.CWD),
		Model:           model,
		Thinking:        thinking,
		Epoch:           epoch,
		CreatedAt:       nowMs,
	}
	if atCapacity {
		s.queueByPar[parentID] = append(s.queueByPar[parentID], item)
		queuePos := len(s.queueByPar[parentID])
		s.mu.Unlock()

		reported := false
		if host != nil {
			if up, err := host.Subsessions().UpdateTask(ctx, pluginapi.SubsessionUpdateTaskRequest{
				TaskID:          task.ID,
				ParentSessionID: parentID,
				State:           pluginapi.CollabTaskStateQueued,
				Reported:        &reported,
			}); err == nil && up.Task.ID != "" {
				task = up.Task
			}
		}
		task.State = pluginapi.CollabTaskStateQueued
		task.UpdatedAt = nowMs
		s.cacheTaskSnapshot(task)
		s.refreshSessionSurfaces(ctx, host, parentID)
		return s.buildTaskToolResult(host, task, fmt.Sprintf("Queued resume for subagent @%s (%s, position #%d).", role.Name, task.ID, queuePos)), nil
	}

	s.runningByPar[parentID] = append(s.runningByPar[parentID], task.ID)
	s.mu.Unlock()

	snap, err := s.executeResumeTask(ctx, host, item, task)
	if err != nil {
		s.releaseRunningSlot(parentID, task.ID)
		s.pumpParentQueue(ctx, host, parentID)
		return errorToolResult("failed to resume subagent: " + err.Error()), nil
	}
	s.refreshSessionSurfaces(ctx, host, parentID)
	return s.buildTaskToolResult(host, snap, fmt.Sprintf("Resumed subagent @%s (%s, session %s).", role.Name, snap.ID, snap.ChildSessionID)), nil
}

func (s *subagentsService) handleStopSubagentTool(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.ToolResult{}, err
	}
	var in stopSubagentInput
	if err := json.Unmarshal(run.Call.Input, &in); err != nil {
		return errorToolResult("invalid stop_subagent input: " + err.Error()), nil
	}
	ref := strings.TrimSpace(in.ID)
	if ref == "" {
		return errorToolResult("stop_subagent requires non-empty id"), nil
	}
	parentID := strings.TrimSpace(run.Call.SessionID)
	host := s.currentHost(run.Host)

	task, found := s.lookupTaskByRef(ctx, host, parentID, ref)
	if !found {
		return errorToolResult(fmt.Sprintf("subagent task %q not found", ref)), nil
	}
	if parentID != "" && task.ParentSessionID != "" && task.ParentSessionID != parentID {
		return errorToolResult("cannot stop a subagent task belonging to another parent session"), nil
	}
	targetParent := firstNonEmpty(task.ParentSessionID, parentID)
	stopped, err := s.stopTask(ctx, host, targetParent, task, "stopped_by_parent")
	if err != nil {
		return errorToolResult("failed to stop subagent: " + err.Error()), nil
	}
	return pluginapi.ToolResult{
		Content: fmt.Sprintf("Stopped subagent @%s (%s).", firstNonEmpty(stopped.Agent, "agent"), stopped.ID),
		Summary: fmt.Sprintf("stop_subagent %s", stopped.ID),
	}, nil
}

func (s *subagentsService) handleYieldTool(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.ToolResult{}, err
	}
	sid := strings.TrimSpace(run.Call.SessionID)
	host := s.currentHost(run.Host)

	active, snap, found := s.resolveYieldTarget(ctx, host, run.Call.CallID, sid)
	if !found {
		return errorToolResult("yield can only be called inside an active subagent session"), nil
	}

	role := active.Role
	schema := role.OutputSchema
	if active.Salvage && !role.HasOutputSchema() {
		schema = HandoffSchemaJSON
	}

	s.mu.Lock()
	retries := active.YieldRetries
	s.mu.Unlock()

	verdict, nextRetries := EvaluateYield(schema, run.Call.Input, role.EffectiveYieldMode(), retries)
	if !verdict.Accepted {
		s.mu.Lock()
		active.YieldRetries = nextRetries
		s.mu.Unlock()

		var b strings.Builder
		if verdict.Exhausted {
			fmt.Fprintf(&b, "Strict yield schema validation failed after %d/%d attempts and task was terminated. Errors:\n", verdict.RetryNum, YieldMaxRetries)
		} else {
			fmt.Fprintf(&b, "Yield payload failed schema validation (attempt %d/%d). Fix the following errors and call `yield` again:\n", verdict.RetryNum, YieldMaxRetries)
		}
		for _, msg := range verdict.Errors {
			b.WriteString("- ")
			b.WriteString(msg)
			b.WriteByte('\n')
		}
		errMsg := strings.TrimSpace(b.String())
		if verdict.Exhausted && role.EffectiveYieldMode() == YieldStrict {
			s.finalizeYieldRejected(ctx, host, active, snap, errMsg)
			return pluginapi.ToolResult{
				Content:   errMsg,
				Summary:   firstSummaryLine(errMsg, 80),
				IsError:   true,
				Terminate: "stop",
			}, nil
		}
		return errorToolResult(errMsg), nil
	}

	var compacted bytes.Buffer
	payload := append(json.RawMessage(nil), bytes.TrimSpace(run.Call.Input)...)
	if json.Compact(&compacted, payload) == nil {
		payload = compacted.Bytes()
	}

	snap.Yielded = payload
	snap.YieldWarnings = slices.Clone(verdict.Warnings)
	summaryText := BuildReportCopyText(snap)
	if summaryText != "" {
		snap.ResultText = summaryText
	}

	s.mu.Lock()
	active.YieldAccepted = true
	active.YieldRetries = 0
	active.Yielded = payload
	active.YieldWarnings = slices.Clone(verdict.Warnings)
	s.taskSnapshot[snap.ID] = snap
	s.mu.Unlock()

	if host != nil {
		updateReq := pluginapi.SubsessionUpdateTaskRequest{
			TaskID:          snap.ID,
			ParentSessionID: snap.ParentSessionID,
			ChildSessionID:  snap.ChildSessionID,
			Yielded:         payload,
			YieldWarnings:   verdict.Warnings,
		}
		if summaryText != "" {
			updateReq.ResultText = &summaryText
		}
		if up, err := host.Subsessions().UpdateTask(ctx, updateReq); err == nil && up.Task.ID != "" {
			s.cacheTaskSnapshot(up.Task)
		}
	}

	s.refreshSessionSurfaces(ctx, host, snap.ParentSessionID)

	content := "Structured yield accepted."
	if len(verdict.Warnings) > 0 {
		content = fmt.Sprintf("Structured yield accepted in permissive mode after %d retries with warnings: %s", verdict.RetryNum, strings.Join(verdict.Warnings, "; "))
	}
	return pluginapi.ToolResult{
		Content:   content,
		Output:    payload,
		Summary:   fmt.Sprintf("yield @%s (%s)", role.Name, snap.ID),
		Terminate: "done",
	}, nil
}

func (s *subagentsService) resolveYieldTarget(ctx context.Context, host *pluginsdk.Host, callID, childSessionID string) (*activeRun, pluginapi.CollabTaskSnapshot, bool) {
	if childSessionID == "" {
		return nil, pluginapi.CollabTaskSnapshot{}, false
	}
	s.mu.Lock()
	if run := s.runBySession[childSessionID]; run != nil {
		snap, ok := s.taskSnapshot[run.TaskID]
		if !ok {
			snap = pluginapi.CollabTaskSnapshot{
				ID:              run.TaskID,
				ParentSessionID: run.ParentSessionID,
				ChildSessionID:  run.ChildSessionID,
				Agent:           run.Role.Name,
				Description:     run.Description,
				State:           pluginapi.CollabTaskStateRunning,
			}
		}
		s.mu.Unlock()
		return run, snap, true
	}
	s.mu.Unlock()

	if host != nil {
		if resp, err := host.Subsessions().GetTask(ctx, pluginapi.SubsessionGetTaskRequest{ChildSessionID: childSessionID}); err == nil && resp.Found && resp.Task != nil {
			role, found := s.resolveRole(ctx, host, callID, resp.Task.ParentSessionID, resp.Task.CWD, resp.Task.Agent)
			if !found {
				role = fallbackReadOnlyRole(resp.Task.Agent)
			}
			run := &activeRun{
				TaskID:          resp.Task.ID,
				ParentSessionID: resp.Task.ParentSessionID,
				ChildSessionID:  childSessionID,
				Role:            role,
				Description:     resp.Task.Description,
			}
			s.mu.Lock()
			s.runsByTask[run.TaskID] = run
			s.runBySession[childSessionID] = run
			s.taskSnapshot[resp.Task.ID] = *resp.Task
			s.mu.Unlock()
			return run, *resp.Task, true
		}
	}
	return nil, pluginapi.CollabTaskSnapshot{}, false
}

func errorToolResult(msg string) pluginapi.ToolResult {
	return pluginapi.ToolResult{
		Content: msg,
		Summary: firstSummaryLine(msg, 80),
		IsError: true,
	}
}

func firstSummaryLine(text string, maxRunes int) string {
	line := strings.TrimSpace(strings.Split(text, "\n")[0])
	if runes := []rune(line); len(runes) > maxRunes {
		return string(runes[:maxRunes]) + "…"
	}
	return line
}
