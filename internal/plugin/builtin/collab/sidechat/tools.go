// tools.go 实现 plume.side-chat 的 4 个仅侧聊子会话放行工具（read_main_chat / control_main / dispatch_task / send_to_session）
// 及 InterceptModelContext 提示词注入（旁路身份、主会话 12,000 字增量与主会话 <side-chat-changes> 净改动提醒）。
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

const errSideChatOnlyTool = "sidechat: tool is only available inside side-chat child sessions (owner must be plume.side-chat)"

type promptSection struct {
	ID       string `json:"id"`
	Category string `json:"category,omitempty"`
	Text     string `json:"text"`
}

type modelContextPatch struct {
	RemoveSections []string        `json:"removeSections,omitempty"`
	AddSections    []promptSection `json:"addSections,omitempty"`
}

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
	running := strings.EqualFold(parent.Status, "running") || strings.EqualFold(parent.Status, "working")

	s.mu.Lock()
	pendingTasks := 0
	var pendingTitles []string
	for _, k := range s.dispatchOrder {
		if rec, ok := s.dispatches[k]; ok && rec.ParentID == parent.ID && !rec.Dismissed && (rec.Status == "queued" || rec.Status == "running") {
			pendingTasks++
			if rec.Title != "" {
				pendingTitles = append(pendingTitles, rec.Title)
			}
		}
	}
	s.mu.Unlock()

	raw, _ := json.Marshal(map[string]any{
		"parentId":           parent.ID,
		"title":              parent.Title,
		"status":             firstNonEmpty(parent.Status, "idle"),
		"running":            running,
		"queuedCount":        queuedCount,
		"sideChatQueued":     sideQueuedCount,
		"pendingApprovals":   pendingApprovals,
		"pendingChildTasks":  pendingTasks,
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
		s.cancelOwnedParentTasks(ctx, run.Subsessions(), parent.ID, "", stoppedIDs, "sidechat_pause_discard")
		_ = s.publishPanelsForParent(ctx, run.Host, parent.ID)
	}
	raw, _ := json.Marshal(map[string]any{
		"action":       "pause",
		"parentId":     parent.ID,
		"discardPlan":  discardPlan,
		"clearedQueue": clearedQueue,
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
) {
	if sub == nil || strings.TrimSpace(parentID) == "" {
		return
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
	for _, taskID := range targetIDs {
		_, _ = sub.CancelTask(ctx, pluginapi.SubsessionCancelTaskRequest{
			TaskID:          taskID,
			ParentSessionID: parentID,
			Reason:          reason,
			StopSession:     false,
			CancelAll:       false,
		})
	}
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
		if regResp, regErr := run.Subsessions().RegisterTask(ctx, pluginapi.SubsessionRegisterTaskRequest{
			Task: pluginapi.CollabTaskSnapshot{
				ID:              rec.TaskID,
				ParentSessionID: parent.ID,
				ChildSessionID:  side.ID,
				ToolCallID:      run.Call.CallID,
				Owner:           s.ownerID(),
				Origin:          pluginapi.CollabTaskOriginSideChat,
				Description:     title,
				Prompt:          inst,
				State:           taskState,
			},
		}); regErr == nil {
			rec.LedgerRegistered = true
			if id := strings.TrimSpace(regResp.Task.ID); id != "" {
				rec.TaskID = id
			}
		}
	}

	s.recordDispatch(rec)
	_ = s.publishPanelsForParent(ctx, run.Host, parent.ID)

	det := buildDispatchCardDetails(s.currentLocale(run.Host), rec)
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
	fate := firstNonEmpty(resp.Fate, "queued")
	raw, _ := json.Marshal(map[string]any{
		"letterId":  resp.LetterID,
		"from":      firstNonEmpty(resp.FromSession, parent.ID),
		"to":        targetID,
		"toLabel":   targetLabel,
		"toAddress": resp.ToAddress,
		"fate":      fate,
		"reason":    resp.Reason,
	})
	return pluginapi.ToolResult{
		Content: fmt.Sprintf("Sent one-way letter %s to session %s (%s).", resp.LetterID, targetLabel, fate),
		Summary: fmt.Sprintf("sent letter to %s", targetLabel),
		Details: raw,
	}, nil
}

// --- InterceptModelContext ---

func (s *sideChatService) handleModelContextIntercept(
	ctx context.Context,
	req pluginapi.HookInterceptRequest,
	host *pluginsdk.Host,
) (pluginapi.HookInterceptResponse, error) {
	if host == nil || strings.TrimSpace(req.SessionID) == "" {
		return pluginapi.HookInterceptResponse{}, nil
	}
	meta, err := fetchSessionMeta(ctx, host, req.SessionID)
	if err != nil {
		return pluginapi.HookInterceptResponse{}, nil
	}

	if meta.isSideChatChild(s.ownerID()) {
		return s.buildSideChildContextPatch(ctx, host, meta)
	}
	if meta.isTopLevelSession() {
		return s.buildParentChangesPatch(ctx, host, meta)
	}
	return pluginapi.HookInterceptResponse{}, nil
}

func (s *sideChatService) buildSideChildContextPatch(
	ctx context.Context,
	host *pluginsdk.Host,
	side sessionMeta,
) (pluginapi.HookInterceptResponse, error) {
	parentID := side.resolvedParentID()
	sections := []promptSection{{
		ID:       sectionIdentityID,
		Category: "identity",
		Text: "Side Chat Role:\n" +
			"You are a side-chat assistant attached alongside the user's main conversation without polluting the main transcript or interrupting its flow.\n" +
			"- Main-chat updates since your last turn are automatically supplied in <main-chat-delta>; call `read_main_chat` when you need older main-chat context.\n" +
			"- Call `control_main` only when the user asks to inspect, pause (optionally discarding side-chat queued tasks), clear the side-chat parent queue, or resume the main session.\n" +
			"- Call `dispatch_task` to hand off work: pass `direct: true` only when the user explicitly asks to queue straight to the main chat; otherwise omit `direct` so the user can choose enqueue, steer, send now, or dismiss.\n" +
			"- Call `send_to_session` to send a one-way peer letter to another visible top-level session.",
	}}

	if msgs, err := fetchSessionMessages(ctx, host, parentID); err == nil {
		s.mu.Lock()
		mark, ok := s.marks[side.ID]
		if !ok {
			mark = ReadMark{ParentID: parentID, LastSeq: -1}
		}
		s.mu.Unlock()

		delta := extractMainDelta(msgs, mark, MaxDeltaChars)
		s.mu.Lock()
		s.marks[side.ID] = delta.NextMark
		s.mu.Unlock()
		// 水位持久化失败仅导致下轮重注同一段增量，绝不阻断推理。
		_ = s.persistMarks(ctx, host)

		if delta.HasDelta {
			sections = append(sections, promptSection{
				ID:   sectionDeltaID,
				Text: "<main-chat-delta>\n" + delta.Text + "\n</main-chat-delta>",
			})
		}
	}

	raw, err := json.Marshal(modelContextPatch{
		RemoveSections: []string{sectionIdentityID, sectionDeltaID},
		AddSections:    sections,
	})
	if err != nil {
		return pluginapi.HookInterceptResponse{}, pluginapi.NewError(pluginapi.CodeHandlerError, "marshal sidechat model.context patch failed")
	}
	return pluginapi.HookInterceptResponse{Patch: raw}, nil
}

func (s *sideChatService) buildParentChangesPatch(
	ctx context.Context,
	host *pluginsdk.Host,
	parent sessionMeta,
) (pluginapi.HookInterceptResponse, error) {
	s.mu.Lock()
	tabs := s.bindings.tabsForParent(parent.ID)
	s.mu.Unlock()
	if len(tabs) == 0 {
		return pluginapi.HookInterceptResponse{}, nil
	}

	current := make(map[string]sideChangeState, len(tabs))
	for _, tab := range tabs {
		if tab.SideID == "" {
			continue
		}
		msgs, err := fetchSessionMessages(ctx, host, tab.SideID)
		if err != nil {
			continue
		}
		current[tab.SideID] = collectSideFileChanges(msgs)
	}

	s.mu.Lock()
	notice := s.changes.buildNotice(parent.ID, current)
	s.mu.Unlock()
	if notice == "" {
		return pluginapi.HookInterceptResponse{}, nil
	}

	raw, err := json.Marshal(modelContextPatch{
		RemoveSections: []string{sectionChangesID},
		AddSections: []promptSection{{
			ID:   sectionChangesID,
			Text: notice,
		}},
	})
	if err != nil {
		return pluginapi.HookInterceptResponse{}, pluginapi.NewError(pluginapi.CodeHandlerError, "marshal sidechat changes patch failed")
	}
	return pluginapi.HookInterceptResponse{Patch: raw}, nil
}
