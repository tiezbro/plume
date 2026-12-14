// tools.go 实现 plume.side-chat 的 4 个仅侧聊子会话放行工具（read_main_chat / control_main / dispatch_task / send_to_session）。
package sidechat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

const (
	errSideChatOnlyTool    = "sidechat: tool is only available inside side-chat child sessions (owner must be plume.side-chat)"
	sideChatCancelPlanNote = "[Side-chat cancelled previous dispatched plan/tasks. Queued child-dispatched instructions were discarded; await fresh instructions before continuing prior tasks.]"
)

// resolveSideAndParent 严格校验调用方必须为 Owner 归属侧边聊天的真子会话，拒绝顶层与其他插件子会话。
func (s *sideChatService) resolveSideAndParent(ctx context.Context, run pluginsdk.ToolRun) (side, parent sessionMeta, errMsg string) {
	sid := strings.TrimSpace(run.Call.SessionID)
	if sid == "" {
		return sessionMeta{}, sessionMeta{}, "sidechat: missing session context"
	}
	meta, err := fetchSessionMeta(ctx, run.Host, sid)
	if err != nil {
		return sessionMeta{}, sessionMeta{}, fmt.Sprintf("sidechat: failed to inspect session %q: %v", sid, err)
	}
	if !meta.isSideChatChild(s.ownerID()) {
		return sessionMeta{}, sessionMeta{}, errSideChatOnlyTool
	}
	parentID := meta.resolvedParentID()
	parentMeta, pErr := fetchSessionMeta(ctx, run.Host, parentID)
	if pErr != nil {
		return sessionMeta{}, sessionMeta{}, fmt.Sprintf("sidechat: parent session %q not found: %v", parentID, pErr)
	}
	return meta, parentMeta, ""
}

// --- 1. read_main_chat ---

func (s *sideChatService) handleReadMainChat(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.ToolResult{}, err
	}
	_, parent, errMsg := s.resolveSideAndParent(ctx, run)
	if errMsg != "" {
		return pluginapi.ToolResult{Content: errMsg, IsError: true}, nil
	}

	var req ScanRequest
	if raw := bytes.TrimSpace(run.Call.Input); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		if err := json.Unmarshal(raw, &req); err != nil {
			return pluginapi.ToolResult{Content: "invalid input: " + err.Error(), IsError: true}, nil
		}
	}
	msgs, err := fetchSessionMessages(ctx, run.Host, parent.ID)
	if err != nil {
		return pluginapi.ToolResult{Content: "failed to read main-chat messages: " + err.Error(), IsError: true}, nil
	}
	page := scanMainChat(msgs, req)
	details, _ := json.Marshal(page)
	body := page.Content
	if body == "" {
		body = "(no matching main-chat entries)"
	}
	return pluginapi.ToolResult{
		Content: fmt.Sprintf("Main chat page (returned %d/%d, offset %d, hasMore=%t):\n\n%s",
			page.Returned, page.TotalMatches, page.Offset, page.HasMore, body),
		Summary: fmt.Sprintf("read %d/%d main-chat entries", page.Returned, page.TotalMatches),
		Details: details,
	}, nil
}

// --- 2. control_main ---

func (s *sideChatService) handleControlMain(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.ToolResult{}, err
	}
	_, parent, errMsg := s.resolveSideAndParent(ctx, run)
	if errMsg != "" {
		return pluginapi.ToolResult{Content: errMsg, IsError: true}, nil
	}
	var args struct {
		Action      string `json:"action"`
		DiscardPlan bool   `json:"discardPlan"`
	}
	if err := json.Unmarshal(run.Call.Input, &args); err != nil {
		return pluginapi.ToolResult{Content: "invalid input: " + err.Error(), IsError: true}, nil
	}

	switch strings.ToLower(strings.TrimSpace(args.Action)) {
	case "status":
		return s.execControlStatus(ctx, run, parent)
	case "pause":
		return s.execControlPause(ctx, run, parent, args.DiscardPlan)
	case "resume":
		return s.execControlResume(ctx, run, parent)
	case "clear_queue", "clear":
		return s.execControlClearQueue(ctx, run, parent)
	default:
		return pluginapi.ToolResult{
			Content: fmt.Sprintf("unsupported action %q: expected status, pause, resume, or clear_queue", args.Action),
			IsError: true,
		}, nil
	}
}

func (s *sideChatService) execControlStatus(
	ctx context.Context,
	run pluginsdk.ToolRun,
	parent sessionMeta,
) (pluginapi.ToolResult, error) {
	queuedCount := 0
	sideQueuedCount := 0
	if listResp, err := run.ParentQueue().List(ctx, pluginapi.ParentEnqueueListRequest{
		ParentSessionID: parent.ID,
		SessionID:       parent.ID,
	}); err == nil {
		queuedCount = max(listResp.QueueLen, len(listResp.Items))
		for _, it := range listResp.Items {
			if it.Origin == "child" || it.FromPlugin == s.ownerID() || it.FromPlugin == PluginID {
				sideQueuedCount++
			}
		}
	}
	pendingApprovals := fetchPendingApprovalsCount(ctx, run.Host, parent.ID)
	running := parent.Running || strings.EqualFold(parent.Status, "running") || strings.EqualFold(parent.Status, "working")
	planMode := parent.PlanMode
	statusStr := strings.TrimSpace(parent.Status)
	if !running || !planMode {
		if rep, ok := fetchParentReportMeta(ctx, run.Host, parent.ID); ok {
			if rep.Running {
				running = true
			}
			if rep.PlanMode {
				planMode = true
			}
			if statusStr == "" && rep.Status != "" {
				statusStr = rep.Status
			}
		}
	}
	if statusStr == "" {
		if running {
			statusStr = "running"
		} else {
			statusStr = "idle"
		}
	}

	seenTasks := make(map[string]bool)
	var pendingTitles []string
	ledgerTasks := 0
	if listResp, err := run.Subsessions().ListTasks(ctx, pluginapi.SubsessionListTasksRequest{
		ParentSessionID: parent.ID,
		ActiveOnly:      true,
	}); err == nil {
		for _, task := range listResp.Tasks {
			if !task.State.IsActive() {
				continue
			}
			ledgerTasks++
			if task.Owner == s.ownerID() && (task.Origin == "" || task.Origin == pluginapi.CollabTaskOriginSideChat) {
				tid := strings.TrimSpace(task.ID)
				if tid != "" && !seenTasks[tid] {
					seenTasks[tid] = true
					if desc := strings.TrimSpace(task.Description); desc != "" {
						pendingTitles = append(pendingTitles, desc)
					}
				}
			}
		}
	}

	s.mu.Lock()
	for _, k := range s.dispatchOrder {
		if rec, ok := s.dispatches[k]; ok && rec.ParentID == parent.ID && !rec.Dismissed && (rec.Status == "queued" || rec.Status == "running") {
			tid := firstNonEmpty(rec.TaskID, rec.CallID)
			if tid != "" && !seenTasks[tid] {
				seenTasks[tid] = true
				if rec.Title != "" {
					pendingTitles = append(pendingTitles, rec.Title)
				}
			}
		}
	}
	s.mu.Unlock()

	raw, _ := json.Marshal(map[string]any{
		"parentId":           parent.ID,
		"title":              parent.Title,
		"status":             statusStr,
		"running":            running,
		"planMode":           planMode,
		"queuedCount":        queuedCount,
		"sideChatQueued":     sideQueuedCount,
		"pendingApprovals":   pendingApprovals,
		"ledgerActiveTasks":  ledgerTasks,
		"pendingChildTasks":  len(seenTasks),
		"pendingChildTitles": strings.Join(pendingTitles, "; "),
	})
	return pluginapi.ToolResult{
		Content: string(raw),
		Summary: "inspected main session status",
		Details: raw,
	}, nil
}

func (s *sideChatService) execControlPause(
	ctx context.Context,
	run pluginsdk.ToolRun,
	parent sessionMeta,
	discardPlan bool,
) (pluginapi.ToolResult, error) {
	if err := stopSession(ctx, run.Host, parent.ID); err != nil {
		return pluginapi.ToolResult{Content: "failed to pause main session: " + err.Error(), IsError: true}, nil
	}
	clearedQueue := 0
	cancelledTasks := 0
	if discardPlan {
		clearResp, cErr := run.ParentQueue().Clear(ctx, pluginapi.ParentEnqueueClearRequest{
			ParentSessionID: parent.ID,
			SessionID:       parent.ID,
			Origin:          "child",
		})
		if cErr != nil {
			return pluginapi.ToolResult{Content: "paused main session, but failed to clear side-chat queue: " + cErr.Error(), IsError: true}, nil
		}
		clearedQueue = clearResp.Cleared
		stoppedIDs := s.markParentDispatchesStopped(parent.ID, "queued", "running", "steered")
		cancelledTasks = s.cancelOwnedParentTasks(ctx, run.Subsessions(), parent.ID, "", stoppedIDs, "sidechat_pause_discard")
		if len(stoppedIDs) > cancelledTasks {
			cancelledTasks = len(stoppedIDs)
		}
		// 登记一次性取消说明，在父会话下轮推理前的 InterceptModelContext 注入，提醒其勿沿用旧计划。
		s.mu.Lock()
		s.parentCancelNotes[parent.ID] = sideChatCancelPlanNote
		s.mu.Unlock()
		_ = s.publishPanelsForParent(ctx, run.Host, parent.ID)
	}
	raw, _ := json.Marshal(map[string]any{
		"action":         "pause",
		"parentId":       parent.ID,
		"discardPlan":    discardPlan,
		"clearedQueue":   clearedQueue,
		"cancelledTasks": cancelledTasks,
	})
	return pluginapi.ToolResult{
		Content: string(raw),
		Summary: fmt.Sprintf("paused main session (discardPlan=%t)", discardPlan),
		Details: raw,
	}, nil
}

func (s *sideChatService) execControlResume(
	ctx context.Context,
	run pluginsdk.ToolRun,
	parent sessionMeta,
) (pluginapi.ToolResult, error) {
	res, err := run.Subsessions().Start(ctx, pluginapi.SubsessionStartRequest{
		SessionID:  parent.ID,
		IsContinue: true,
	})
	if err != nil {
		return pluginapi.ToolResult{Content: "failed to resume main session: " + err.Error(), IsError: true}, nil
	}
	raw, _ := json.Marshal(map[string]any{
		"action":   "resume",
		"parentId": parent.ID,
		"turnId":   res.TurnID,
		"status":   "resumed",
	})
	return pluginapi.ToolResult{
		Content: string(raw),
		Summary: "resumed main session",
		Details: raw,
	}, nil
}

func (s *sideChatService) execControlClearQueue(
	ctx context.Context,
	run pluginsdk.ToolRun,
	parent sessionMeta,
) (pluginapi.ToolResult, error) {
	clearResp, err := run.ParentQueue().Clear(ctx, pluginapi.ParentEnqueueClearRequest{
		ParentSessionID: parent.ID,
		SessionID:       parent.ID,
		Origin:          "child",
	})
	if err != nil {
		return pluginapi.ToolResult{Content: "failed to clear side-chat parent queue: " + err.Error(), IsError: true}, nil
	}
	stoppedIDs := s.markParentDispatchesStopped(parent.ID, "queued")
	s.cancelOwnedParentTasks(ctx, run.Subsessions(), parent.ID, pluginapi.CollabTaskStateQueued, stoppedIDs, "sidechat_clear_queue")
	_ = s.publishPanelsForParent(ctx, run.Host, parent.ID)

	raw, _ := json.Marshal(map[string]any{
		"action":     "clear_queue",
		"parentId":   parent.ID,
		"cleared":    clearResp.Cleared,
		"removedIds": clearResp.RemovedIDs,
		"queueLen":   clearResp.QueueLen,
	})
	return pluginapi.ToolResult{
		Content: string(raw),
		Summary: fmt.Sprintf("cleared %d side-chat queued items", clearResp.Cleared),
		Details: raw,
	}, nil
}

func (s *sideChatService) markParentDispatchesStopped(parentID string, matchStatuses ...string) []string {
	match := make(map[string]bool, len(matchStatuses))
	for _, st := range matchStatuses {
		match[st] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var stoppedTaskIDs []string
	for k, rec := range s.dispatches {
		if rec.ParentID == parentID && match[rec.Status] {
			rec.Status = "stopped"
			s.dispatches[k] = rec
			if (rec.LedgerRegistered || rec.Mode == "direct") && strings.TrimSpace(rec.TaskID) != "" {
				stoppedTaskIDs = append(stoppedTaskIDs, strings.TrimSpace(rec.TaskID))
			}
		}
	}
	return stoppedTaskIDs
}

// cancelOwnedParentTasks 仅按显式 TaskID 取消归属本插件（Owner==s.ownerID()）的父会话任务，
// 严禁下发无范围 CancelAll，防止跨插件误杀 plume.subagents 等其他协作插件的任务或会话。
func (s *sideChatService) cancelOwnedParentTasks(
	ctx context.Context,
	sub *pluginsdk.SubsessionsClient,
	parentID string,
	stateFilter pluginapi.CollabTaskState,
	knownTaskIDs []string,
	reason string,
) int {
	if sub == nil || strings.TrimSpace(parentID) == "" {
		return 0
	}
	owner := s.ownerID()
	seen := make(map[string]bool, len(knownTaskIDs))
	targetIDs := make([]string, 0, len(knownTaskIDs))
	addID := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		targetIDs = append(targetIDs, id)
	}

	listReq := pluginapi.SubsessionListTasksRequest{
		ParentSessionID: parentID,
		Owner:           owner,
		Origin:          pluginapi.CollabTaskOriginSideChat,
		State:           stateFilter,
		ActiveOnly:      stateFilter == "",
	}
	if listResp, err := sub.ListTasks(ctx, listReq); err == nil {
		for _, task := range listResp.Tasks {
			// 二次核验 Owner 与 Origin，即使极简/旧版宿主忽略查询过滤也绝不跨插件取消。
			if strings.TrimSpace(task.Owner) != owner {
				continue
			}
			if task.Origin != "" && task.Origin != pluginapi.CollabTaskOriginSideChat {
				continue
			}
			if stateFilter != "" && task.State != stateFilter {
				continue
			}
			addID(task.ID)
		}
	}
	for _, id := range knownTaskIDs {
		addID(id)
	}
	cancelled := 0
	for _, taskID := range targetIDs {
		if resp, err := sub.CancelTask(ctx, pluginapi.SubsessionCancelTaskRequest{
			TaskID:          taskID,
			ParentSessionID: parentID,
			Reason:          reason,
			StopSession:     false,
			CancelAll:       false,
		}); err == nil {
			cancelled += max(resp.Cancelled, 1)
		}
	}
	return cancelled
}

// --- 3. dispatch_task ---

func (s *sideChatService) handleDispatchTask(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.ToolResult{}, err
	}
	side, parent, errMsg := s.resolveSideAndParent(ctx, run)
	if errMsg != "" {
		return pluginapi.ToolResult{Content: errMsg, IsError: true}, nil
	}
	var args struct {
		Title       string `json:"title"`
		Instruction string `json:"instruction"`
		Direct      bool   `json:"direct"`
	}
	if err := json.Unmarshal(run.Call.Input, &args); err != nil {
		return pluginapi.ToolResult{Content: "invalid input: " + err.Error(), IsError: true}, nil
	}
	title := strings.TrimSpace(args.Title)
	inst := strings.TrimSpace(args.Instruction)
	if title == "" || inst == "" {
		return pluginapi.ToolResult{Content: "title and instruction are required", IsError: true}, nil
	}

	taskID := newRandomID("sctask")
	rec := dispatchRecord{
		CallID:          run.Call.CallID,
		TaskID:          taskID,
		ParentID:        parent.ID,
		ChildID:         side.ID,
		Title:           title,
		Instruction:     inst,
		Mode:            "card",
		Status:          "pending",
		TargetSessionID: parent.ID,
		TargetTitle:     parent.Title,
	}

	if args.Direct {
		enqResp, err := run.ParentQueue().Enqueue(ctx, pluginapi.ParentEnqueueRequest{
			ParentSessionID: parent.ID,
			SessionID:       parent.ID,
			ChildID:         side.ID,
			TaskID:          taskID,
			Origin:          "child",
			Title:           title,
			Text:            inst,
			DisplayText:     inst,
			DeliverMode:     pluginapi.ParentDeliverModeEnqueue,
			PumpIfIdle:      true,
		})
		if err != nil {
			return pluginapi.ToolResult{Content: "failed to enqueue task to main session: " + err.Error(), IsError: true}, nil
		}
		if qid := strings.TrimSpace(enqResp.QueueItemID); qid != "" {
			rec.QueueItemID = qid
			rec.TaskID = qid
		}
		rec.Mode = "direct"
		rec.Destination = "main"
		rec.Status = "queued"
		taskState := pluginapi.CollabTaskStateQueued
		if enqResp.Pumped {
			rec.Status = "running"
			taskState = pluginapi.CollabTaskStateRunning
		}
		// 将直排任务登记到宿主协作账本，显式绑定 Owner=s.ownerID() 供后续隔离取消与终态同步；
		// 若最小测试宿主未挂载账本能力则不阻断主链路。
		s.registerDispatchTask(ctx, run.Subsessions(), &rec, taskState)
	}

	s.recordDispatch(rec)
	_ = s.publishPanelsForParent(ctx, run.Host, parent.ID)

	det := s.buildDispatchCardDetailsWithPeers(ctx, run.Host, rec)
	rawDetails, _ := json.Marshal(det)
	content := fmt.Sprintf("Dispatch card prepared for %q (taskId=%s); awaiting user action (enqueue/steer/send/dismiss).", title, rec.TaskID)
	if args.Direct {
		content = fmt.Sprintf("Synthetic receipt: queued task %q (taskId=%s, status=%s) into parent session %s.", title, rec.TaskID, rec.Status, parent.ID)
	}
	return pluginapi.ToolResult{
		Content: content,
		Summary: title,
		Details: rawDetails,
	}, nil
}

// --- 4. send_to_session ---

func (s *sideChatService) handleSendToSession(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.ToolResult{}, err
	}
	_, parent, errMsg := s.resolveSideAndParent(ctx, run)
	if errMsg != "" {
		return pluginapi.ToolResult{Content: errMsg, IsError: true}, nil
	}
	if parent.Archived {
		return pluginapi.ToolResult{Content: "sidechat: archived parent session cannot send peer messages", IsError: true}, nil
	}

	var args struct {
		To      string `json:"to"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(run.Call.Input, &args); err != nil {
		return pluginapi.ToolResult{Content: "invalid input: " + err.Error(), IsError: true}, nil
	}
	to := strings.TrimSpace(args.To)
	msg := strings.TrimSpace(args.Message)
	if to == "" || msg == "" {
		return pluginapi.ToolResult{Content: "to and message are required", IsError: true}, nil
	}

	resp, err := sendPeerLetterFromParent(ctx, run.Host, run.Call.CallID, parent.ID, to, msg)
	if err != nil {
		return pluginapi.ToolResult{Content: err.Error(), IsError: true}, nil
	}

	targetID := firstNonEmpty(resp.ToSession, to)
	targetLabel := firstNonEmpty(resp.ToLabel, resp.ToName, targetID)
	fromLabel := FormatSideChatSenderLabel(parent.Title, parent.ID)
	fate := firstNonEmpty(resp.Fate, "queued")
	raw, _ := json.Marshal(map[string]any{
		"letterId":  resp.LetterID,
		"from":      firstNonEmpty(resp.FromSession, parent.ID),
		"fromLabel": fromLabel,
		"to":        targetID,
		"toLabel":   targetLabel,
		"toAddress": resp.ToAddress,
		"fate":      fate,
		"reason":    resp.Reason,
	})
	return pluginapi.ToolResult{
		Content: fmt.Sprintf("Sent one-way letter %s from %s to session %s (%s).", resp.LetterID, fromLabel, targetLabel, fate),
		Summary: fmt.Sprintf("sent letter to %s", targetLabel),
		Details: raw,
	}, nil
}
