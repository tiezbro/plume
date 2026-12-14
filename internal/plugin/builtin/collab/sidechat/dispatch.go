// dispatch.go 实现 dispatch_task 确认卡与横幅动作（enqueue / steer / send / dismiss / withdraw / cancel / here / new / peer）
// 对应的 sidechat.dispatch_action UI RPC 与状态流转。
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

type dispatchExecOpts struct {
	action         string
	record         dispatchRecord
	target         string
	model          string
	thinkingEffort string
	reportBack     bool
}

func (s *sideChatService) handleDispatchActionRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	var args struct {
		Action          string `json:"action"`
		CallID          string `json:"callId"`
		TaskID          string `json:"taskId"`
		ParentSessionID string `json:"parentSessionId"`
		ParentID        string `json:"parentId"`
		ChildSessionID  string `json:"childSessionId"`
		ChildID         string `json:"childId"`
		Title           string `json:"title"`
		Instruction     string `json:"instruction"`
		Target          string `json:"target"`
		Model           string `json:"model"`
		ThinkingEffort  string `json:"thinkingEffort"`
		ReportBack      *bool  `json:"reportBack"`
	}
	if raw := bytes.TrimSpace(req.Args); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		if err := json.Unmarshal(raw, &args); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid sidechat.dispatch_action args")
		}
	}
	rec, found := s.findDispatch(args.TaskID, args.CallID)
	if !found {
		parentID := firstNonEmpty(args.ParentSessionID, args.ParentID, s.resolveTopParentID(ctx, host, req.SessionID))
		childID := firstNonEmpty(args.ChildSessionID, args.ChildID, req.SessionID)
		rec = dispatchRecord{
			CallID:      strings.TrimSpace(args.CallID),
			TaskID:      firstNonEmpty(args.TaskID, args.CallID, newRandomID("sctask")),
			ParentID:    parentID,
			ChildID:     childID,
			Title:       strings.TrimSpace(args.Title),
			Instruction: strings.TrimSpace(args.Instruction),
			Mode:        "card",
			Status:      "pending",
		}
	}
	if strings.TrimSpace(args.Title) != "" {
		rec.Title = strings.TrimSpace(args.Title)
	}
	if strings.TrimSpace(args.Instruction) != "" {
		rec.Instruction = strings.TrimSpace(args.Instruction)
	}
	if rec.ParentID == "" {
		rec.ParentID = s.resolveTopParentID(ctx, host, firstNonEmpty(args.ParentSessionID, args.ParentID, req.SessionID))
	}
	reportBack := true
	if args.ReportBack != nil {
		reportBack = *args.ReportBack
	}

	updated, err := s.executeDispatchAction(ctx, host, dispatchExecOpts{
		action:         strings.ToLower(strings.TrimSpace(args.Action)),
		record:         rec,
		target:         strings.TrimSpace(args.Target),
		model:          strings.TrimSpace(args.Model),
		thinkingEffort: strings.TrimSpace(args.ThinkingEffort),
		reportBack:     reportBack,
	})
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	res := map[string]any{
		"ok":              true,
		"action":          strings.ToLower(strings.TrimSpace(args.Action)),
		"taskId":          updated.TaskID,
		"queueItemId":     updated.QueueItemID,
		"status":          updated.Status,
		"destination":     updated.Destination,
		"targetSessionId": updated.TargetSessionID,
		"targetTitle":     updated.TargetTitle,
	}
	if strings.EqualFold(strings.TrimSpace(args.Action), "withdraw") {
		res["draft"] = firstNonEmpty(updated.Instruction, updated.Title)
	}
	return encodeRPCJSON(res)
}

func (s *sideChatService) execBannerDispatchAction(ctx context.Context, inv uiInvocation, host *pluginsdk.Host) (any, error) {
	rest := strings.TrimPrefix(inv.actionID, actionDispatchPrefix)
	op, taskID, ok := strings.Cut(rest, ":")
	if !ok {
		op = rest
		taskID, _, _ = readStringValue(inv.values, "taskId", "id")
	}
	rec, found := s.findDispatch(taskID, "")
	if !found {
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "dispatched task not found")
	}
	normOp := strings.ToLower(strings.TrimSpace(op))
	updated, err := s.executeDispatchAction(ctx, host, dispatchExecOpts{
		action:     normOp,
		record:     rec,
		reportBack: true,
	})
	if err != nil {
		return nil, err
	}
	res := map[string]any{"ok": true, "taskId": updated.TaskID, "status": updated.Status}
	if normOp == "withdraw" {
		res["draft"] = firstNonEmpty(updated.Instruction, updated.Title)
	}
	return res, nil
}

func (s *sideChatService) executeDispatchAction(
	ctx context.Context,
	host *pluginsdk.Host,
	opts dispatchExecOpts,
) (dispatchRecord, error) {
	rec := opts.record
	if host == nil {
		return rec, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	text := firstNonEmpty(rec.Instruction, rec.Title)

	switch opts.action {
	case "enqueue", "queue", "main", "retry":
		if rec.ParentID == "" || text == "" {
			return rec, pluginapi.NewError(pluginapi.CodeInvalidArgument, "enqueue requires parentSessionId and instruction")
		}
		resp, err := host.ParentQueue().Enqueue(ctx, pluginapi.ParentEnqueueRequest{
			ParentSessionID: rec.ParentID,
			SessionID:       rec.ParentID,
			ChildID:         rec.ChildID,
			TaskID:          rec.TaskID,
			Origin:          "child",
			Title:           rec.Title,
			Text:            text,
			DisplayText:     text,
			DeliverMode:     pluginapi.ParentDeliverModeEnqueue,
			PumpIfIdle:      true,
		})
		if err != nil {
			return rec, err
		}
		if resp.QueueItemID != "" {
			rec.QueueItemID = resp.QueueItemID
			if !rec.LedgerRegistered {
				rec.TaskID = resp.QueueItemID
			}
		}
		rec.Destination = "main"
		rec.TargetSessionID = rec.ParentID
		rec.Dismissed = false
		rec.Status = "queued"
		taskState := pluginapi.CollabTaskStateQueued
		if resp.Pumped {
			rec.Status = "running"
			taskState = pluginapi.CollabTaskStateRunning
		}
		if !rec.LedgerRegistered {
			s.registerDispatchTask(ctx, host.Subsessions(), &rec, taskState)
		}

	case "steer":
		if rec.ParentID == "" || text == "" {
			return rec, pluginapi.NewError(pluginapi.CodeInvalidArgument, "steer requires parentSessionId and instruction")
		}
		resp, err := host.ParentQueue().Steer(ctx, pluginapi.ParentEnqueueRequest{
			ParentSessionID: rec.ParentID,
			SessionID:       rec.ParentID,
			ChildID:         rec.ChildID,
			TaskID:          rec.TaskID,
			Origin:          "child",
			Title:           rec.Title,
			Text:            text,
			DisplayText:     text,
			Steer:           true,
			DeliverMode:     pluginapi.ParentDeliverModeSteer,
		})
		if err != nil {
			return rec, err
		}
		if resp.QueueItemID != "" {
			rec.QueueItemID = resp.QueueItemID
		}
		rec.Destination = "main"
		rec.TargetSessionID = rec.ParentID
		rec.Status = "steered"
		if !rec.LedgerRegistered {
			s.registerDispatchTask(ctx, host.Subsessions(), &rec, pluginapi.CollabTaskStateRunning)
		}

	case "send", "send_now", "immediate", "run_now":
		if rec.ParentID == "" || text == "" {
			return rec, pluginapi.NewError(pluginapi.CodeInvalidArgument, "send requires parentSessionId and instruction")
		}
		qid := firstNonEmpty(rec.QueueItemID, rec.TaskID)
		isRunNow := opts.action != "send" || (rec.Status == "queued" && qid != "")
		sendReq := pluginapi.ParentEnqueueRequest{
			ParentSessionID: rec.ParentID,
			SessionID:       rec.ParentID,
			ChildID:         rec.ChildID,
			TaskID:          firstNonEmpty(qid, rec.TaskID),
			Origin:          "child",
			Title:           rec.Title,
			Text:            firstNonEmpty(text, qid),
			DisplayText:     text,
			DeliverMode:     pluginapi.ParentDeliverModeSend,
		}
		if isRunNow {
			// 立即执行通过 Origin="send_now" + TaskID 委托宿主原子发走并移除排队项，失败时原排队项完好保留，绝不先清再发。
			sendReq.Origin = parentOriginSendNow
		}
		if _, err := host.ParentQueue().Send(ctx, sendReq); err != nil {
			return rec, err
		}
		rec.Destination = "main"
		rec.TargetSessionID = rec.ParentID
		if isRunNow {
			rec.Status = "running"
		} else {
			rec.Status = "sent"
		}
		if !rec.LedgerRegistered {
			s.registerDispatchTask(ctx, host.Subsessions(), &rec, pluginapi.CollabTaskStateRunning)
		}

	case "dismiss", "ignore":
		rec.Dismissed = true
		rec.Status = "dismissed"

	case "cancel":
		if rec.ParentID != "" {
			// 清理父队列失败时必须返回错误并保留原记录，避免内存态与父队列脱节。
			if _, err := host.ParentQueue().Clear(ctx, pluginapi.ParentEnqueueClearRequest{
				ParentSessionID: rec.ParentID,
				SessionID:       rec.ParentID,
				QueueItemID:     firstNonEmpty(rec.QueueItemID, rec.TaskID),
			}); err != nil {
				return rec, err
			}
		}
		rec.Status = "stopped"
		rec.Dismissed = true

	case "withdraw":
		if rec.ParentID != "" {
			if _, err := host.ParentQueue().Clear(ctx, pluginapi.ParentEnqueueClearRequest{
				ParentSessionID: rec.ParentID,
				SessionID:       rec.ParentID,
				QueueItemID:     firstNonEmpty(rec.QueueItemID, rec.TaskID),
			}); err != nil {
				return rec, err
			}
		}
		if rec.ChildID != "" && text != "" {
			_, _ = draftToSession(ctx, host, rec.ChildID, text)
		}
		rec.Status = "stopped"
		rec.Dismissed = true

	case "here", "do_here":
		if rec.ChildID == "" || text == "" {
			return rec, pluginapi.NewError(pluginapi.CodeInvalidArgument, "do_here requires childSessionId and instruction")
		}
		if _, err := sendToSession(ctx, host, rec.ChildID, text); err != nil {
			return rec, err
		}
		rec.Destination = "here"
		rec.TargetSessionID = rec.ChildID
		rec.Status = "running"
		if !rec.LedgerRegistered {
			s.registerDispatchTask(ctx, host.Subsessions(), &rec, pluginapi.CollabTaskStateRunning)
		}

	case "new", "new_session":
		if text == "" {
			return rec, pluginapi.NewError(pluginapi.CodeInvalidArgument, "new_session requires instruction")
		}
		parentMeta, _ := fetchSessionMeta(ctx, host, rec.ParentID)
		resolvedModel, mErr := s.resolveModelForLaunch(ctx, host, opts.model, parentMeta)
		if mErr != nil {
			return rec, mErr
		}
		effort := firstNonEmpty(opts.thinkingEffort, parentMeta.ThinkingEffort)
		launchResp, err := host.Subsessions().Launch(ctx, pluginapi.SubsessionLaunchRequest{
			ParentSessionID: rec.ParentID,
			ProjectID:       parentMeta.ProjectID,
			CWD:             parentMeta.CWD,
			Title:           rec.Title,
			Prompt:          text,
			StartTurn:       true,
			Model:           resolvedModel,
			ThinkingEffort:  effort,
			ReportBack:      opts.reportBack,
			CallIn:          rec.ChildID,
			ToolCallID:      rec.CallID,
		})
		if err != nil {
			return rec, err
		}
		rec.Destination = "new"
		rec.TargetSessionID = launchResp.SessionID
		rec.TargetTitle = firstNonEmpty(launchResp.Title, rec.Title)
		rec.Status = "running"
		s.recordSpawnedForSide(rec.ChildID, launchResp.SessionID)
		if !rec.LedgerRegistered {
			s.registerDispatchTask(ctx, host.Subsessions(), &rec, pluginapi.CollabTaskStateRunning)
		}

	case "peer", "existing":
		if opts.target == "" || rec.ParentID == "" || text == "" {
			return rec, pluginapi.NewError(pluginapi.CodeInvalidArgument, "peer dispatch requires target, parentSessionId, and instruction")
		}
		resp, err := sendPeerLetterFromParent(ctx, host, rec.CallID, rec.ParentID, opts.target, text)
		if err != nil {
			return rec, err
		}
		rec.Destination = "existing"
		rec.TargetSessionID = firstNonEmpty(resp.ToSession, opts.target)
		rec.TargetTitle = firstNonEmpty(resp.ToLabel, resp.ToName, rec.TargetSessionID)
		rec.Status = "sent"

	default:
		return rec, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unsupported dispatch action %q", opts.action))
	}

	s.recordDispatch(rec)
	s.syncDispatchToLedger(ctx, host, rec, opts.action)
	_ = s.publishPanelsForParent(ctx, host, rec.ParentID)
	s.refreshMountedCardsForDispatch(ctx, host, rec)
	return rec, nil
}

func (s *sideChatService) registerDispatchTask(
	ctx context.Context,
	sub *pluginsdk.SubsessionsClient,
	rec *dispatchRecord,
	state pluginapi.CollabTaskState,
) {
	if sub == nil || rec == nil || strings.TrimSpace(rec.TaskID) == "" || strings.TrimSpace(rec.ParentID) == "" {
		return
	}
	regResp, regErr := sub.RegisterTask(ctx, pluginapi.SubsessionRegisterTaskRequest{
		Task: pluginapi.CollabTaskSnapshot{
			ID:              rec.TaskID,
			ParentSessionID: rec.ParentID,
			ChildSessionID:  rec.ChildID,
			ToolCallID:      rec.CallID,
			Owner:           s.ownerID(),
			Origin:          pluginapi.CollabTaskOriginSideChat,
			Description:     rec.Title,
			Prompt:          firstNonEmpty(rec.Instruction, rec.Title),
			State:           state,
		},
	})
	if regErr == nil {
		rec.LedgerRegistered = true
		if id := strings.TrimSpace(regResp.Task.ID); id != "" {
			rec.TaskID = id
		}
	}
}

func (s *sideChatService) recordSpawnedForSide(childID, spawnedID string) {
	cid := strings.TrimSpace(childID)
	sid := strings.TrimSpace(spawnedID)
	if cid == "" || sid == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.spawnedBySide[cid] {
		if existing == sid {
			return
		}
	}
	s.spawnedBySide[cid] = append(s.spawnedBySide[cid], sid)
}

func (s *sideChatService) syncDispatchToLedger(
	ctx context.Context,
	host *pluginsdk.Host,
	rec dispatchRecord,
	action string,
) {
	if host == nil || (!rec.LedgerRegistered && rec.Mode != "direct") || strings.TrimSpace(rec.TaskID) == "" {
		return
	}
	switch rec.Status {
	case "queued":
		_, _ = host.Subsessions().UpdateTask(ctx, pluginapi.SubsessionUpdateTaskRequest{
			TaskID:          rec.TaskID,
			ParentSessionID: rec.ParentID,
			ChildSessionID:  rec.ChildID,
			State:           pluginapi.CollabTaskStateQueued,
		})
	case "running", "steered", "sent":
		_, _ = host.Subsessions().UpdateTask(ctx, pluginapi.SubsessionUpdateTaskRequest{
			TaskID:          rec.TaskID,
			ParentSessionID: rec.ParentID,
			ChildSessionID:  rec.ChildID,
			State:           pluginapi.CollabTaskStateRunning,
		})
	case "stopped", "dismissed":
		_, _ = host.Subsessions().CancelTask(ctx, pluginapi.SubsessionCancelTaskRequest{
			TaskID:          rec.TaskID,
			ParentSessionID: rec.ParentID,
			Reason:          "sidechat_" + action,
			StopSession:     false,
			CancelAll:       false,
		})
	}
}
