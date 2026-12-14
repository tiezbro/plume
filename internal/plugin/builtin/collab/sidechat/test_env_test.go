// test_env_test.go 提供侧聊纯契约插件单测共用的假宿主能力环境（sessions.read/write/subsession/parent.enqueue/peer）与 UI 发布等待工具。
package sidechat

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

type sideChatTestEnv struct {
	mu                           sync.Mutex
	sessions                     map[string]sessionMeta
	messages                     map[string][]chatMessage
	models                       []map[string]any
	parentQueue                  map[string][]pluginapi.ParentEnqueueItem
	approvals                    map[string][]map[string]any
	tasks                        map[string]pluginapi.CollabTaskSnapshot
	launchReqs                   []pluginapi.SubsessionLaunchRequest
	startReqs                    []pluginapi.SubsessionStartRequest
	registerTaskReqs             []pluginapi.SubsessionRegisterTaskRequest
	updateTaskReqs               []pluginapi.SubsessionUpdateTaskRequest
	listTaskReqs                 []pluginapi.SubsessionListTasksRequest
	cancelReqs                   []pluginapi.SubsessionCancelTaskRequest
	enqueueReqs                  []pluginapi.ParentEnqueueRequest
	steerReqs                    []pluginapi.ParentEnqueueRequest
	sendParentReqs               []pluginapi.ParentEnqueueRequest
	clearQueueReqs               []pluginapi.ParentEnqueueClearRequest
	sentWrites                   []pluginsdk.SessionSendRequest
	draftWrites                  []pluginsdk.SessionSendRequest
	stoppedSessions              []string
	deletedSessions              []string
	peerSendReqs                 []recordedPeerSend
	failSendFor                  map[string]error
	failSendNow                  error
	failClearQueue               error
	transferUnsupported          bool
	reports                      map[string]map[string]any
	pumpOnEnqueue                bool
	ignoreOwnerFilterInListTasks bool
	nextSideSeq                  int
	nextQueueSeq                 int
}

type recordedPeerSend struct {
	SessionID string
	Req       pluginapi.PeerSendRequest
}

func newSideChatTestEnv() *sideChatTestEnv {
	return &sideChatTestEnv{
		sessions:    make(map[string]sessionMeta),
		messages:    make(map[string][]chatMessage),
		parentQueue: make(map[string][]pluginapi.ParentEnqueueItem),
		approvals:   make(map[string][]map[string]any),
		tasks:       make(map[string]pluginapi.CollabTaskSnapshot),
		failSendFor: make(map[string]error),
		reports:     make(map[string]map[string]any),
	}
}

func (e *sideChatTestEnv) harnessOpts(extra ...plugintest.Option) []plugintest.Option {
	opts := []plugintest.Option{
		plugintest.WithAllCapabilities(),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsRead, e.handleSessionsRead),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsWrite, e.handleSessionsWrite),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsSubsession, e.handleSubsessions),
		plugintest.WithCapabilityHandler(pluginapi.CapParentEnqueue, e.handleParentEnqueue),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionPeer, e.handlePeer),
	}
	return append(opts, extra...)
}

func (e *sideChatTestEnv) handleSessionsRead(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	switch req.Action {
	case "get":
		var in struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(req.Payload, &in)
		sid := firstNonEmpty(in.SessionID, req.SessionID)
		meta, ok := e.sessions[sid]
		if !ok {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "session not found: "+sid)
		}
		return mustCapJSON(map[string]any{"session": meta}), nil
	case "list":
		var in struct {
			ParentID string `json:"parentId"`
		}
		_ = json.Unmarshal(req.Payload, &in)
		var out []sessionMeta
		for _, meta := range e.sessions {
			if in.ParentID != "" && meta.resolvedParentID() != in.ParentID {
				continue
			}
			out = append(out, meta)
		}
		return mustCapJSON(map[string]any{"sessions": out, "total": len(out)}), nil
	case "messages":
		var in struct {
			SessionID string `json:"sessionId"`
			Offset    int    `json:"offset"`
			Limit     int    `json:"limit"`
		}
		_ = json.Unmarshal(req.Payload, &in)
		sid := firstNonEmpty(in.SessionID, req.SessionID)
		msgs := e.messages[sid]
		total := len(msgs)
		start := in.Offset
		if start < 0 {
			start = 0
		}
		if start > total {
			start = total
		}
		limit := in.Limit
		if limit <= 0 {
			limit = maxMessagesPerReq
		}
		end := start + limit
		if end > total {
			end = total
		}
		page := msgs[start:end]
		return mustCapJSON(map[string]any{
			"sessionId": sid,
			"messages":  page,
			"total":     total,
			"hasMore":   end < total,
		}), nil
	case "models":
		return mustCapJSON(map[string]any{"models": e.models}), nil
	case "approval":
		var in struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(req.Payload, &in)
		sid := firstNonEmpty(in.SessionID, req.SessionID)
		return mustCapJSON(map[string]any{"sessionId": sid, "approval": e.approvals[sid]}), nil
	default:
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unknown read action")
	}
}

func (e *sideChatTestEnv) handleSessionsWrite(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	switch req.Action {
	case "send":
		var in pluginsdk.SessionSendRequest
		_ = json.Unmarshal(req.Payload, &in)
		if err := e.failSendFor[in.SessionID]; err != nil {
			return pluginapi.CapabilityResult{}, err
		}
		e.sentWrites = append(e.sentWrites, in)
		e.messages[in.SessionID] = append(e.messages[in.SessionID], chatMessage{Role: "user", TextField: in.Text})
		if m, ok := e.sessions[in.SessionID]; ok {
			m.MessageCount = len(e.messages[in.SessionID])
			e.sessions[in.SessionID] = m
		}
		return mustCapJSON(pluginsdk.SessionSendResult{OK: true, TurnID: "turn-send"}), nil
	case "draft":
		var in pluginsdk.SessionSendRequest
		_ = json.Unmarshal(req.Payload, &in)
		e.draftWrites = append(e.draftWrites, in)
		return mustCapJSON(pluginsdk.SessionSendResult{OK: true, Drafted: true}), nil
	case "stop":
		var in struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(req.Payload, &in)
		sid := firstNonEmpty(in.SessionID, req.SessionID)
		e.stoppedSessions = append(e.stoppedSessions, sid)
		return mustCapJSON(map[string]any{"ok": true, "sessionId": sid}), nil
	case "delete":
		var in struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(req.Payload, &in)
		sid := firstNonEmpty(in.SessionID, req.SessionID)
		e.deletedSessions = append(e.deletedSessions, sid)
		delete(e.sessions, sid)
		delete(e.messages, sid)
		return mustCapJSON(map[string]any{"ok": true, "deleted": true, "sessionId": sid}), nil
	default:
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unknown write action")
	}
}

func (e *sideChatTestEnv) handleSubsessions(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	switch req.Action {
	case pluginapi.SubsessionActionLaunch:
		var in pluginapi.SubsessionLaunchRequest
		_ = json.Unmarshal(req.Payload, &in)
		e.launchReqs = append(e.launchReqs, in)
		var sid string
		for {
			e.nextSideSeq++
			sid = fmt.Sprintf("side-%d", e.nextSideSeq)
			if _, exists := e.sessions[sid]; !exists {
				break
			}
		}
		e.sessions[sid] = sessionMeta{
			ID:        sid,
			Title:     firstNonEmpty(in.Title, "Side "+sid),
			ParentID:  in.ParentSessionID,
			Owner:     in.Owner,
			ProjectID: in.ProjectID,
			CWD:       in.CWD,
			Model:     in.Model,
		}
		if in.StartTurn && in.Prompt != "" {
			e.messages[sid] = append(e.messages[sid], chatMessage{Role: "user", TextField: in.Prompt})
			m := e.sessions[sid]
			m.MessageCount = 1
			e.sessions[sid] = m
		}
		return mustCapJSON(pluginapi.SubsessionLaunchResponse{
			OK:              true,
			SessionID:       sid,
			ParentSessionID: in.ParentSessionID,
			Title:           e.sessions[sid].Title,
			Model:           in.Model,
		}), nil
	case pluginapi.SubsessionActionStart:
		var in pluginapi.SubsessionStartRequest
		_ = json.Unmarshal(req.Payload, &in)
		e.startReqs = append(e.startReqs, in)
		return mustCapJSON(pluginapi.SubsessionStartResponse{OK: true, SessionID: in.SessionID, TurnID: "turn-resume"}), nil
	case pluginapi.SubsessionActionRegisterTask:
		var in pluginapi.SubsessionRegisterTaskRequest
		_ = json.Unmarshal(req.Payload, &in)
		e.registerTaskReqs = append(e.registerTaskReqs, in)
		e.tasks[in.Task.ID] = in.Task
		return mustCapJSON(pluginapi.SubsessionRegisterTaskResponse{Task: in.Task, Version: 1}), nil
	case pluginapi.SubsessionActionUpdateTask:
		var in pluginapi.SubsessionUpdateTaskRequest
		_ = json.Unmarshal(req.Payload, &in)
		e.updateTaskReqs = append(e.updateTaskReqs, in)
		task, ok := e.tasks[in.TaskID]
		if !ok {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "task not found: "+in.TaskID)
		}
		if in.State != "" {
			task.State = in.State
		}
		if in.StopReason != "" {
			task.StopReason = in.StopReason
		}
		if in.Error != nil {
			task.Error = *in.Error
		}
		e.tasks[in.TaskID] = task
		return mustCapJSON(pluginapi.SubsessionUpdateTaskResponse{Task: task, Version: 2}), nil
	case pluginapi.SubsessionActionListTasks:
		var in pluginapi.SubsessionListTasksRequest
		_ = json.Unmarshal(req.Payload, &in)
		e.listTaskReqs = append(e.listTaskReqs, in)
		var out []pluginapi.CollabTaskSnapshot
		for _, task := range e.tasks {
			if in.ParentSessionID != "" && task.ParentSessionID != in.ParentSessionID {
				continue
			}
			if !e.ignoreOwnerFilterInListTasks && in.Owner != "" && task.Owner != in.Owner {
				continue
			}
			if !e.ignoreOwnerFilterInListTasks && in.Origin != "" && task.Origin != in.Origin {
				continue
			}
			if in.State != "" && task.State != in.State {
				continue
			}
			if in.ActiveOnly && !task.State.IsActive() {
				continue
			}
			out = append(out, task)
		}
		return mustCapJSON(pluginapi.SubsessionListTasksResponse{
			ParentSessionID: in.ParentSessionID,
			Tasks:           out,
			Version:         1,
		}), nil
	case pluginapi.SubsessionActionCancelTask:
		var in pluginapi.SubsessionCancelTaskRequest
		_ = json.Unmarshal(req.Payload, &in)
		e.cancelReqs = append(e.cancelReqs, in)
		var cancelledIDs []string
		var lastTask *pluginapi.CollabTaskSnapshot
		if in.CancelAll {
			for id, task := range e.tasks {
				if in.ParentSessionID != "" && task.ParentSessionID != in.ParentSessionID {
					continue
				}
				if task.State.IsActive() {
					task.State = pluginapi.CollabTaskStateStopped
					task.StopReason = in.Reason
					e.tasks[id] = task
					cancelledIDs = append(cancelledIDs, id)
				}
			}
		} else if task, ok := e.tasks[in.TaskID]; ok {
			task.State = pluginapi.CollabTaskStateStopped
			task.StopReason = in.Reason
			e.tasks[in.TaskID] = task
			cp := task
			lastTask = &cp
			cancelledIDs = append(cancelledIDs, task.ID)
		}
		return mustCapJSON(pluginapi.SubsessionCancelTaskResponse{
			OK:           true,
			Cancelled:    len(cancelledIDs),
			Task:         lastTask,
			CancelledIDs: cancelledIDs,
		}), nil
	case pluginapi.SubsessionActionReport:
		var in pluginapi.SubsessionReportRequest
		_ = json.Unmarshal(req.Payload, &in)
		sid := firstNonEmpty(in.SessionID, req.SessionID)
		repMap := e.reports[sid]
		if repMap == nil {
			if m, ok := e.sessions[sid]; ok {
				repMap = map[string]any{
					"status":   m.Status,
					"running":  m.Running || m.Status == "running",
					"planMode": m.PlanMode,
				}
			}
		}
		rawRep, _ := json.Marshal(repMap)
		st := pluginapi.CollabTaskStateDone
		if m, ok := e.sessions[sid]; ok && (m.Running || m.Status == "running") {
			st = pluginapi.CollabTaskStateRunning
		}
		return mustCapJSON(pluginapi.SubsessionReportResponse{
			SessionID: sid,
			State:     st,
			Report:    rawRep,
		}), nil
	default:
		return mustCapJSON(map[string]any{"ok": true}), nil
	}
}

func (e *sideChatTestEnv) handleParentEnqueue(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	switch req.Action {
	case pluginapi.ParentEnqueueActionEnqueue:
		var in pluginapi.ParentEnqueueRequest
		_ = json.Unmarshal(req.Payload, &in)
		e.enqueueReqs = append(e.enqueueReqs, in)
		pid := firstNonEmpty(in.ParentSessionID, in.SessionID)
		e.nextQueueSeq++
		qid := fmt.Sprintf("q-%d", e.nextQueueSeq)
		pumped := e.pumpOnEnqueue && in.PumpIfIdle
		if !pumped {
			e.parentQueue[pid] = append(e.parentQueue[pid], pluginapi.ParentEnqueueItem{
				QueueItemID: qid,
				Text:        in.Text,
				Title:       in.Title,
				DisplayText: in.DisplayText,
				Origin:      in.Origin,
				ChildID:     in.ChildID,
				TaskID:      in.TaskID,
				FromPlugin:  PluginID,
			})
		}
		return mustCapJSON(pluginapi.ParentEnqueueResponse{
			OK:              true,
			ParentSessionID: pid,
			SessionID:       pid,
			QueueItemID:     qid,
			Queued:          true,
			Pumped:          pumped,
			QueueLen:        len(e.parentQueue[pid]),
		}), nil
	case pluginapi.ParentEnqueueActionSteer:
		var in pluginapi.ParentEnqueueRequest
		_ = json.Unmarshal(req.Payload, &in)
		e.steerReqs = append(e.steerReqs, in)
		pid := firstNonEmpty(in.ParentSessionID, in.SessionID)
		return mustCapJSON(pluginapi.ParentEnqueueResponse{OK: true, ParentSessionID: pid, SessionID: pid, TurnID: "turn-steer"}), nil
	case pluginapi.ParentEnqueueActionSend:
		var in pluginapi.ParentEnqueueRequest
		_ = json.Unmarshal(req.Payload, &in)
		e.sendParentReqs = append(e.sendParentReqs, in)
		pid := firstNonEmpty(in.ParentSessionID, in.SessionID)
		switch in.Origin {
		case parentOriginTransferToChild:
			if e.transferUnsupported {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeUnsupported, "transfer_to_child unsupported")
			}
			if err := e.failSendFor[in.ChildID]; err != nil {
				return pluginapi.CapabilityResult{}, err
			}
			var movedText string
			var kept []pluginapi.ParentEnqueueItem
			found := false
			for _, it := range e.parentQueue[pid] {
				if !found && it.QueueItemID == in.TaskID {
					found = true
					movedText = firstNonEmpty(it.DisplayText, it.Text, in.DisplayText, in.Text)
					continue
				}
				kept = append(kept, it)
			}
			if !found {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "queue item not found: "+in.TaskID)
			}
			e.parentQueue[pid] = kept
			e.sentWrites = append(e.sentWrites, pluginsdk.SessionSendRequest{
				SessionID: in.ChildID,
				Text:      movedText,
			})
			e.messages[in.ChildID] = append(e.messages[in.ChildID], chatMessage{Role: "user", TextField: movedText})
			return mustCapJSON(pluginapi.ParentEnqueueResponse{OK: true, ParentSessionID: pid, SessionID: pid, QueueItemID: in.TaskID, TurnID: "turn-transfer"}), nil
		case parentOriginSendNow:
			if e.failSendNow != nil {
				return pluginapi.CapabilityResult{}, e.failSendNow
			}
			var kept []pluginapi.ParentEnqueueItem
			for _, it := range e.parentQueue[pid] {
				if it.QueueItemID == in.TaskID {
					continue
				}
				kept = append(kept, it)
			}
			e.parentQueue[pid] = kept
			return mustCapJSON(pluginapi.ParentEnqueueResponse{OK: true, ParentSessionID: pid, SessionID: pid, QueueItemID: in.TaskID, TurnID: "turn-send-now"}), nil
		default:
			return mustCapJSON(pluginapi.ParentEnqueueResponse{OK: true, ParentSessionID: pid, SessionID: pid, TurnID: "turn-now"}), nil
		}
	case pluginapi.ParentEnqueueActionList:
		var in pluginapi.ParentEnqueueListRequest
		_ = json.Unmarshal(req.Payload, &in)
		pid := firstNonEmpty(in.ParentSessionID, in.SessionID)
		items := append([]pluginapi.ParentEnqueueItem(nil), e.parentQueue[pid]...)
		return mustCapJSON(pluginapi.ParentEnqueueListResponse{ParentSessionID: pid, SessionID: pid, Items: items, QueueLen: len(items)}), nil
	case pluginapi.ParentEnqueueActionClear:
		if e.failClearQueue != nil {
			return pluginapi.CapabilityResult{}, e.failClearQueue
		}
		var in pluginapi.ParentEnqueueClearRequest
		_ = json.Unmarshal(req.Payload, &in)
		e.clearQueueReqs = append(e.clearQueueReqs, in)
		pid := firstNonEmpty(in.ParentSessionID, in.SessionID)
		var kept []pluginapi.ParentEnqueueItem
		var removed []string
		for _, it := range e.parentQueue[pid] {
			matchID := in.QueueItemID != "" && it.QueueItemID == in.QueueItemID
			matchOrigin := in.QueueItemID == "" && (in.Origin == "" || it.Origin == in.Origin)
			if matchID || matchOrigin {
				removed = append(removed, it.QueueItemID)
				continue
			}
			kept = append(kept, it)
		}
		e.parentQueue[pid] = kept
		return mustCapJSON(pluginapi.ParentEnqueueClearResponse{
			OK:              true,
			ParentSessionID: pid,
			SessionID:       pid,
			Cleared:         len(removed),
			RemovedIDs:      removed,
			QueueLen:        len(kept),
		}), nil
	default:
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unknown parent.enqueue action")
	}
}

func (e *sideChatTestEnv) handlePeer(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if req.Action != "send" {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unexpected peer action")
	}
	var in pluginapi.PeerSendRequest
	_ = json.Unmarshal(req.Payload, &in)
	e.peerSendReqs = append(e.peerSendReqs, recordedPeerSend{SessionID: req.SessionID, Req: in})
	return mustCapJSON(pluginapi.PeerSendResponse{
		LetterID:    "ltr-1",
		FromSession: req.SessionID,
		ToSession:   in.To,
		ToLabel:     "Peer " + in.To,
		Fate:        "queued",
	}), nil
}

func mustCapJSON(v any) pluginapi.CapabilityResult {
	b, _ := json.Marshal(v)
	return pluginapi.CapabilityResult{Data: b}
}

func boolPtr(v bool) *bool { return &v }

func waitForCondition(t *testing.T, desc string, pred func() bool) {
	t.Helper()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for {
		if pred() {
			return
		}
		select {
		case <-timer.C:
			t.Fatalf("timed out waiting for condition: %s", desc)
		case <-ticker.C:
		}
	}
}

func waitForPublishedUI(
	t *testing.T,
	h *plugintest.Harness,
	desc string,
	pred func(pluginapi.UIPublishBody) bool,
) pluginapi.UIPublishBody {
	t.Helper()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for {
		pubs := h.PublishedUIs()
		for i := len(pubs) - 1; i >= 0; i-- {
			if pred(pubs[i]) {
				return pubs[i]
			}
		}
		select {
		case <-timer.C:
			t.Fatalf("timed out waiting for ui.publish: %s (got %d publishes)", desc, len(h.PublishedUIs()))
		case <-ticker.C:
		}
	}
}
