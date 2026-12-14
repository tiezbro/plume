// lifecycle.go 实现子会话原子派生/续跑执行、FIFO 并发队列推进、代际 epoch 防漂移与会话生命周期事件响应。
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

func (s *subagentsService) executeNewTask(ctx context.Context, host *pluginsdk.Host, item *queuedTask) (pluginapi.CollabTaskSnapshot, error) {
	if host == nil {
		return pluginapi.CollabTaskSnapshot{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	if !s.epochMatches(item.ParentSessionID, item.Epoch) {
		return pluginapi.CollabTaskSnapshot{}, pluginapi.NewError(pluginapi.CodeCancelled, "parent session epoch advanced before launch")
	}

	policy := resolveRoleToolPolicy(ctx, host, item.ParentSessionID, item.Role, false)
	launchReq := pluginapi.SubsessionLaunchRequest{
		ParentSessionID:    item.ParentSessionID,
		CWD:                item.CWD,
		Owner:              PluginID,
		Kind:               "subagent",
		Title:              item.Description,
		Name:               item.Role.Name,
		Prompt:             item.Prompt,
		StartTurn:          true,
		Model:              item.Model,
		ThinkingEffort:     item.Thinking,
		ReportBack:         false,
		Role:               item.Role.Name,
		ReadOnly:           policy.ReadOnly,
		ToolAllowlist:      policy.Allowlist,
		ToolDenylist:       policy.Denylist,
		SystemPromptAppend: buildLaunchSystemPromptAppend(item.Role),
		TaskID:             item.TaskID,
		ToolCallID:         item.ToolCallID,
		Description:        item.Description,
	}

	resp, err := host.Subsessions().Launch(ctx, launchReq)
	if err != nil {
		return pluginapi.CollabTaskSnapshot{}, err
	}

	taskID := firstNonEmpty(resp.TaskID, item.TaskID)
	childSID := strings.TrimSpace(resp.SessionID)

	// 二次检查代际：若 Launch 期间父会话已被停止或重置，立即回收刚创建的子会话，防止幽灵子任务泄漏。
	if !s.epochMatches(item.ParentSessionID, item.Epoch) {
		_, _ = host.Subsessions().CancelTask(ctx, pluginapi.SubsessionCancelTaskRequest{
			TaskID:          taskID,
			ParentSessionID: item.ParentSessionID,
			ChildSessionID:  childSID,
			StopSession:     true,
			Reason:          "parent_epoch_advanced",
		})
		return pluginapi.CollabTaskSnapshot{}, pluginapi.NewError(pluginapi.CodeCancelled, "parent session stopped while launching subagent")
	}

	nowMs := s.nowMs()
	var snap pluginapi.CollabTaskSnapshot
	if resp.Task != nil && strings.TrimSpace(resp.Task.ID) != "" {
		snap = *resp.Task
		snap.ChildSessionID = firstNonEmpty(snap.ChildSessionID, childSID)
		snap.ParentSessionID = firstNonEmpty(snap.ParentSessionID, item.ParentSessionID)
		snap.Agent = firstNonEmpty(snap.Agent, item.Role.Name)
		snap.Description = firstNonEmpty(snap.Description, item.Description)
		if snap.State == "" {
			snap.State = pluginapi.CollabTaskStateRunning
		}
	} else {
		snap = pluginapi.CollabTaskSnapshot{
			ID:              taskID,
			ParentSessionID: item.ParentSessionID,
			ChildSessionID:  childSID,
			ToolCallID:      item.ToolCallID,
			Owner:           PluginID,
			Origin:          pluginapi.CollabTaskOriginLocal,
			Agent:           item.Role.Name,
			Description:     item.Description,
			Prompt:          item.Prompt,
			CWD:             firstNonEmpty(resp.CWD, item.CWD),
			Model:           firstNonEmpty(resp.Model, item.Model),
			Thinking:        item.Thinking,
			State:           pluginapi.CollabTaskStateRunning,
			Resumable:       childSID != "",
			CreatedAt:       item.CreatedAt,
			StartedAt:       nowMs,
			UpdatedAt:       nowMs,
		}
		if regResp, rerr := host.Subsessions().RegisterTask(ctx, pluginapi.SubsessionRegisterTaskRequest{Task: snap}); rerr == nil && regResp.Task.ID != "" {
			snap = regResp.Task
		}
	}

	s.registerActiveRun(item, snap)
	return snap, nil
}

func (s *subagentsService) executeResumeTask(
	ctx context.Context,
	host *pluginsdk.Host,
	item *queuedTask,
	prev pluginapi.CollabTaskSnapshot,
) (pluginapi.CollabTaskSnapshot, error) {
	if host == nil {
		return pluginapi.CollabTaskSnapshot{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	if !s.epochMatches(item.ParentSessionID, item.Epoch) {
		return pluginapi.CollabTaskSnapshot{}, pluginapi.NewError(pluginapi.CodeCancelled, "parent session epoch advanced before resume")
	}

	_, err := host.Subsessions().Start(ctx, pluginapi.SubsessionStartRequest{
		SessionID:      item.ResumeSessionID,
		Prompt:         item.Prompt,
		Model:          item.Model,
		ThinkingEffort: item.Thinking,
		IsContinue:     true,
		TaskID:         item.TaskID,
	})
	if err != nil {
		return pluginapi.CollabTaskSnapshot{}, err
	}

	nowMs := s.nowMs()
	reported := false
	resumedCount := prev.ResumedCount + 1
	snap := prev
	snap.State = pluginapi.CollabTaskStateRunning
	snap.ResumedCount = resumedCount
	snap.Reported = &reported
	snap.UpdatedAt = nowMs
	if up, uerr := host.Subsessions().UpdateTask(ctx, pluginapi.SubsessionUpdateTaskRequest{
		TaskID:          item.TaskID,
		ParentSessionID: item.ParentSessionID,
		ChildSessionID:  item.ResumeSessionID,
		State:           pluginapi.CollabTaskStateRunning,
		Reported:        &reported,
		ResumedCount:    &resumedCount,
	}); uerr == nil && up.Task.ID != "" {
		snap = up.Task
	}

	s.registerActiveRun(item, snap)
	return snap, nil
}

func (s *subagentsService) registerActiveRun(item *queuedTask, snap pluginapi.CollabTaskSnapshot) {
	run := &activeRun{
		TaskID:          snap.ID,
		ParentSessionID: snap.ParentSessionID,
		ChildSessionID:  snap.ChildSessionID,
		ToolCallID:      firstNonEmpty(snap.ToolCallID, item.ToolCallID),
		Role:            item.Role.Clone(),
		Description:     firstNonEmpty(snap.Description, item.Description),
		Prompt:          firstNonEmpty(snap.Prompt, item.Prompt),
		CWD:             firstNonEmpty(snap.CWD, item.CWD),
		Model:           firstNonEmpty(snap.Model, item.Model),
		Thinking:        firstNonEmpty(snap.Thinking, item.Thinking),
		Epoch:           item.Epoch,
		CreatedAt:       snap.CreatedAt,
		Guard:           newCheckpointGuard(item.Role.EffectiveCheckpointTurns()),
	}

	s.mu.Lock()
	if snap.ID != item.TaskID {
		s.replaceRunningSlotLocked(item.ParentSessionID, item.TaskID, snap.ID)
	}
	s.runsByTask[snap.ID] = run
	if snap.ChildSessionID != "" {
		s.runBySession[snap.ChildSessionID] = run
	}
	s.taskSnapshot[snap.ID] = snap
	s.selectedTasks[snap.ParentSessionID] = snap.ID
	s.mu.Unlock()
}

func (s *subagentsService) stopTask(
	ctx context.Context,
	host *pluginsdk.Host,
	parentID string,
	task pluginapi.CollabTaskSnapshot,
	reason string,
) (pluginapi.CollabTaskSnapshot, error) {
	wasQueued := s.removeQueuedTask(parentID, task.ID)
	if !wasQueued {
		s.releaseRunningSlot(parentID, task.ID)
	}

	if host != nil {
		resp, err := host.Subsessions().CancelTask(ctx, pluginapi.SubsessionCancelTaskRequest{
			TaskID:          task.ID,
			ParentSessionID: parentID,
			ChildSessionID:  task.ChildSessionID,
			Reason:          reason,
			StopSession:     true,
		})
		if err != nil {
			return task, err
		}
		if resp.Task != nil && resp.Task.ID != "" {
			task = *resp.Task
		}
	}

	task.State = pluginapi.CollabTaskStateStopped
	task.StopReason = firstNonEmpty(task.StopReason, reason)
	task.UpdatedAt = s.nowMs()
	s.cacheTaskSnapshot(task)

	if !wasQueued {
		s.pumpParentQueue(ctx, host, parentID)
	}
	s.refreshSessionSurfaces(ctx, host, parentID)
	return task, nil
}

func (s *subagentsService) handleLifecycleHook(ctx context.Context, ev pluginapi.HookEvent) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	host := s.currentHost(nil)
	sid := strings.TrimSpace(ev.SessionID)
	if sid == "" {
		return nil
	}

	switch ev.Name {
	case pluginapi.EventTurnFinished:
		s.handleTurnFinished(ctx, host, ev)
	case pluginapi.EventSessionStopped:
		s.handleChildOrParentStopped(ctx, host, sid)
	case pluginapi.EventSessionDeleted, pluginapi.EventSessionArchived:
		s.cancelParentTasks(ctx, host, sid, string(ev.Name))
		s.clearSessionStartPaneItems(ctx, host, sid)
		s.mu.Lock()
		delete(s.selectedTasks, sid)
		delete(s.parentEpoch, sid)
		delete(s.sessionCWD, sid)
		delete(s.awaitWatches, sid)
		delete(s.mountedEnv, sid)
		s.mu.Unlock()
		s.refreshAllPanels(ctx, host)
	case pluginapi.EventContextReset:
		s.cancelParentTasks(ctx, host, sid, "context_reset")
		s.mu.Lock()
		delete(s.awaitWatches, sid)
		s.mu.Unlock()
	case pluginapi.EventSessionOpened:
		// 仅在切换到主会话时重绑单实例右侧面板的归属会话，排除子智能体与侧聊等子会话。
		if !s.isChildSession(ctx, host, sid) {
			s.selectTaskAndRebindPanels(sid, "")
			s.refreshSessionSurfaces(ctx, host, sid)
		}
	}
	return nil
}

func (s *subagentsService) handleTurnFinished(ctx context.Context, host *pluginsdk.Host, ev pluginapi.HookEvent) {
	sid := strings.TrimSpace(ev.SessionID)

	var payload struct {
		Text       string        `json:"text"`
		ResultText string        `json:"resultText"`
		Error      string        `json:"error"`
		StopReason string        `json:"stopReason"`
		Outcome    string        `json:"outcome"`
		Todos      *todoProgress `json:"todos"`
	}
	if len(bytes.TrimSpace(ev.Payload)) > 0 {
		_ = json.Unmarshal(ev.Payload, &payload)
	}

	handled, forcedStopReason := s.tryHandleCheckpointTurn(ctx, host, sid, ev.Outcome, payload.StopReason, payload.Outcome, payload.Todos)
	if handled {
		return
	}

	run, snap, isChild := s.detachRunForSession(ctx, host, sid)
	if !isChild {
		s.refreshSessionSurfaces(ctx, host, sid)
		return
	}
	// 防止 strict yield_rejected 或手动停止后的晚到 turn.finished 事件覆写既有终态。
	if run == nil && !snap.State.IsActive() {
		s.refreshSessionSurfaces(ctx, host, snap.ParentSessionID)
		return
	}

	resultText := firstNonEmpty(payload.ResultText, payload.Text, snap.ResultText)
	if resultText == "" && len(bytes.TrimSpace(snap.Yielded)) == 0 && host != nil {
		if rep, err := host.Subsessions().Report(ctx, pluginapi.SubsessionReportRequest{
			SessionID: sid,
			TaskID:    snap.ID,
		}); err == nil {
			resultText = firstNonEmpty(rep.ResultText, rep.Summary)
			if rep.Task != nil && len(bytes.TrimSpace(rep.Task.Yielded)) > 0 {
				snap.Yielded = rep.Task.Yielded
				snap.YieldWarnings = rep.Task.YieldWarnings
			}
		}
	}
	if run != nil && len(bytes.TrimSpace(run.Yielded)) > 0 && len(bytes.TrimSpace(snap.Yielded)) == 0 {
		snap.Yielded = run.Yielded
		snap.YieldWarnings = run.YieldWarnings
	}

	state := pluginapi.CollabTaskStateDone
	errText := strings.TrimSpace(payload.Error)
	stopReason := firstNonEmpty(forcedStopReason, payload.StopReason)
	switch ev.Outcome {
	case pluginapi.OutcomeCancelled:
		state = pluginapi.CollabTaskStateStopped
		stopReason = firstNonEmpty(stopReason, "cancelled")
	case pluginapi.OutcomeFailed:
		state = pluginapi.CollabTaskStateFailed
		errText = firstNonEmpty(errText, "subagent turn failed")
	default:
		if forcedStopReason != "" {
			state = pluginapi.CollabTaskStateStopped
		}
	}

	parentEpochValid := run == nil || s.epochMatches(snap.ParentSessionID, run.Epoch)
	if !parentEpochValid && state == pluginapi.CollabTaskStateDone {
		state = pluginapi.CollabTaskStateStopped
		stopReason = "parent_epoch_advanced"
	}

	resumable := snap.ChildSessionID != ""
	updateReq := pluginapi.SubsessionUpdateTaskRequest{
		TaskID:          snap.ID,
		ParentSessionID: snap.ParentSessionID,
		ChildSessionID:  snap.ChildSessionID,
		State:           state,
		StopReason:      stopReason,
		Resumable:       &resumable,
		Yielded:         snap.Yielded,
		YieldWarnings:   snap.YieldWarnings,
	}
	if resultText != "" {
		updateReq.ResultText = &resultText
	}
	if errText != "" {
		updateReq.Error = &errText
	}

	snap.State = state
	snap.StopReason = stopReason
	snap.Error = errText
	snap.ResultText = resultText
	snap.Resumable = resumable
	snap.UpdatedAt = s.nowMs()
	snap.FinishedAt = snap.UpdatedAt

	if host != nil {
		if up, err := host.Subsessions().UpdateTask(ctx, updateReq); err == nil && up.Task.ID != "" {
			snap = up.Task
		}
	}
	s.cacheTaskSnapshot(snap)

	alreadyReported := snap.Reported != nil && *snap.Reported
	if parentEpochValid && !alreadyReported && host != nil && snap.ParentSessionID != "" {
		_, enqErr := host.ParentQueue().Enqueue(ctx, pluginapi.ParentEnqueueRequest{
			ParentSessionID: snap.ParentSessionID,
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
				ParentSessionID: snap.ParentSessionID,
				Reported:        &reported,
			})
			s.cacheTaskSnapshot(snap)
		}
	}

	s.pumpParentQueue(ctx, host, snap.ParentSessionID)
	s.refreshSessionSurfaces(ctx, host, snap.ParentSessionID)
}

func (s *subagentsService) handleChildOrParentStopped(ctx context.Context, host *pluginsdk.Host, sid string) {
	if run, snap, isChild := s.detachRunForSession(ctx, host, sid); isChild {
		snap.State = pluginapi.CollabTaskStateStopped
		snap.StopReason = "stopped"
		snap.UpdatedAt = s.nowMs()
		if host != nil {
			if up, err := host.Subsessions().UpdateTask(ctx, pluginapi.SubsessionUpdateTaskRequest{
				TaskID:          snap.ID,
				ParentSessionID: snap.ParentSessionID,
				State:           pluginapi.CollabTaskStateStopped,
				StopReason:      "stopped",
			}); err == nil && up.Task.ID != "" {
				snap = up.Task
			}
		}
		s.cacheTaskSnapshot(snap)
		parentID := snap.ParentSessionID
		if parentID == "" && run != nil {
			parentID = run.ParentSessionID
		}
		s.pumpParentQueue(ctx, host, parentID)
		s.refreshSessionSurfaces(ctx, host, parentID)
	}
	s.cancelParentTasks(ctx, host, sid, "parent_stopped")
}

func (s *subagentsService) cancelParentTasks(ctx context.Context, host *pluginsdk.Host, parentID, reason string) {
	type cancelTarget struct {
		taskID  string
		childID string
	}
	seen := make(map[string]bool)
	var targets []cancelTarget
	addTarget := func(tid, cid string) {
		tid = strings.TrimSpace(tid)
		if tid == "" || seen[tid] {
			return
		}
		seen[tid] = true
		targets = append(targets, cancelTarget{taskID: tid, childID: strings.TrimSpace(cid)})
	}

	s.mu.Lock()
	s.parentEpoch[parentID]++
	queued := s.queueByPar[parentID]
	delete(s.queueByPar, parentID)
	runningIDs := slices.Clone(s.runningByPar[parentID])
	delete(s.runningByPar, parentID)
	nowMs := s.nowMs()
	for _, q := range queued {
		addTarget(q.TaskID, q.ResumeSessionID)
		if snap, ok := s.taskSnapshot[q.TaskID]; ok {
			snap.State = pluginapi.CollabTaskStateStopped
			snap.StopReason = reason
			snap.UpdatedAt = nowMs
			s.taskSnapshot[q.TaskID] = snap
		}
	}
	for _, tid := range runningIDs {
		var cid string
		if run := s.runsByTask[tid]; run != nil {
			cid = run.ChildSessionID
			delete(s.runBySession, run.ChildSessionID)
			delete(s.runsByTask, tid)
		}
		if snap, ok := s.taskSnapshot[tid]; ok {
			cid = firstNonEmpty(cid, snap.ChildSessionID)
			snap.State = pluginapi.CollabTaskStateStopped
			snap.StopReason = reason
			snap.UpdatedAt = nowMs
			s.taskSnapshot[tid] = snap
		}
		addTarget(tid, cid)
	}
	// 兜底覆盖重启恢复后仅存在于本地快照中的本插件活跃任务，绝不触碰 sidechat 等其他插件任务。
	for tid, snap := range s.taskSnapshot {
		if snap.ParentSessionID == parentID && snap.State.IsActive() && snap.Owner == PluginID {
			addTarget(tid, snap.ChildSessionID)
			snap.State = pluginapi.CollabTaskStateStopped
			snap.StopReason = reason
			snap.UpdatedAt = nowMs
			s.taskSnapshot[tid] = snap
		}
	}
	s.mu.Unlock()

	if host != nil {
		// 逐条按本插件 taskID 精准取消（不使用无范围 CancelAll），避免跨插件误杀 sidechat 等会话任务。
		for _, target := range targets {
			_, _ = host.Subsessions().CancelTask(ctx, pluginapi.SubsessionCancelTaskRequest{
				TaskID:          target.taskID,
				ParentSessionID: parentID,
				ChildSessionID:  target.childID,
				StopSession:     true,
				Reason:          reason,
			})
		}
	}
	s.refreshSessionSurfaces(ctx, host, parentID)
}

func (s *subagentsService) pumpParentQueue(ctx context.Context, host *pluginsdk.Host, parentID string) {
	if parentID == "" || host == nil {
		return
	}
	for {
		s.mu.Lock()
		if len(s.runningByPar[parentID]) >= defaultMaxRunningSlots || len(s.queueByPar[parentID]) == 0 {
			s.mu.Unlock()
			return
		}
		next := s.queueByPar[parentID][0]
		s.queueByPar[parentID] = s.queueByPar[parentID][1:]
		if len(s.queueByPar[parentID]) == 0 {
			delete(s.queueByPar, parentID)
		}
		if s.parentEpoch[parentID] != next.Epoch {
			s.mu.Unlock()
			continue
		}
		s.runningByPar[parentID] = append(s.runningByPar[parentID], next.TaskID)
		prevSnap := s.taskSnapshot[next.TaskID]
		s.mu.Unlock()

		var err error
		if next.ResumeSessionID != "" {
			_, err = s.executeResumeTask(ctx, host, next, prevSnap)
		} else {
			_, err = s.executeNewTask(ctx, host, next)
		}
		if err != nil {
			s.releaseRunningSlot(parentID, next.TaskID)
			errMsg := err.Error()
			_, _ = host.Subsessions().UpdateTask(ctx, pluginapi.SubsessionUpdateTaskRequest{
				TaskID:          next.TaskID,
				ParentSessionID: parentID,
				State:           pluginapi.CollabTaskStateFailed,
				Error:           &errMsg,
			})
		}
	}
}

func (s *subagentsService) detachRunForSession(ctx context.Context, host *pluginsdk.Host, childSID string) (*activeRun, pluginapi.CollabTaskSnapshot, bool) {
	s.mu.Lock()
	if run := s.runBySession[childSID]; run != nil {
		delete(s.runBySession, childSID)
		delete(s.runsByTask, run.TaskID)
		s.removeRunningSlotLocked(run.ParentSessionID, run.TaskID)
		snap, ok := s.taskSnapshot[run.TaskID]
		if !ok {
			snap = pluginapi.CollabTaskSnapshot{
				ID:              run.TaskID,
				ParentSessionID: run.ParentSessionID,
				ChildSessionID:  childSID,
				Agent:           run.Role.Name,
				Description:     run.Description,
				Prompt:          run.Prompt,
				Model:           run.Model,
				Thinking:        run.Thinking,
			}
		}
		s.mu.Unlock()
		return run, snap, true
	}
	s.mu.Unlock()

	if host != nil {
		if resp, err := host.Subsessions().GetTask(ctx, pluginapi.SubsessionGetTaskRequest{ChildSessionID: childSID}); err == nil && resp.Found && resp.Task != nil {
			s.releaseRunningSlot(resp.Task.ParentSessionID, resp.Task.ID)
			return nil, *resp.Task, true
		}
	}
	return nil, pluginapi.CollabTaskSnapshot{}, false
}

func (s *subagentsService) epochMatches(parentID string, want uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.parentEpoch[parentID] == want
}

func (s *subagentsService) releaseRunningSlot(parentID, taskID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeRunningSlotLocked(parentID, taskID)
	if run := s.runsByTask[taskID]; run != nil {
		delete(s.runBySession, run.ChildSessionID)
		delete(s.runsByTask, taskID)
	}
}

func (s *subagentsService) removeRunningSlotLocked(parentID, taskID string) {
	list := s.runningByPar[parentID]
	if idx := slices.Index(list, taskID); idx >= 0 {
		list = slices.Delete(list, idx, idx+1)
		if len(list) == 0 {
			delete(s.runningByPar, parentID)
		} else {
			s.runningByPar[parentID] = list
		}
	}
}

func (s *subagentsService) replaceRunningSlotLocked(parentID, oldID, newID string) {
	list := s.runningByPar[parentID]
	if idx := slices.Index(list, oldID); idx >= 0 {
		list[idx] = newID
	}
}

func (s *subagentsService) removeQueuedTask(parentID, taskID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.queueByPar[parentID]
	for i, item := range list {
		if item.TaskID == taskID {
			list = slices.Delete(list, i, i+1)
			if len(list) == 0 {
				delete(s.queueByPar, parentID)
			} else {
				s.queueByPar[parentID] = list
			}
			return true
		}
	}
	return false
}

func (s *subagentsService) selectTaskIfUnset(parentID, taskID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.selectedTasks[parentID] == "" {
		s.selectedTasks[parentID] = taskID
	}
}

func buildLaunchSystemPromptAppend(role RoleSpec) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Role: @%s", role.Name)
	if isReadOnlyRole(role) {
		b.WriteString(" (strict read-only)")
	}
	fmt.Fprintf(&b, "\nCheckpoint budget: %d steps per segment (hard cap %d). Maintain a concise `todo_write` checklist and mark completed items.",
		role.EffectiveCheckpointTurns(), HardCheckpointTurnsCap)
	if strings.TrimSpace(role.Prompt) != "" {
		b.WriteString("\n")
		b.WriteString(strings.TrimSpace(role.Prompt))
	}
	return b.String()
}
