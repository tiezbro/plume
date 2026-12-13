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
	return encodeRPCJSON(map[string]any{
		"ok":              true,
		"action":          strings.ToLower(strings.TrimSpace(args.Action)),
		"taskId":          updated.TaskID,
		"queueItemId":     updated.QueueItemID,
		"status":          updated.Status,
		"destination":     updated.Destination,
		"targetSessionId": updated.TargetSessionID,
	})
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
	updated, err := s.executeDispatchAction(ctx, host, dispatchExecOpts{
		action:     strings.ToLower(strings.TrimSpace(op)),
		record:     rec,
		reportBack: true,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "taskId": updated.TaskID, "status": updated.Status}, nil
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
		}
		rec.Destination = "main"
		rec.TargetSessionID = rec.ParentID
		rec.Dismissed = false
		rec.Status = "queued"
		if resp.Pumped {
			rec.Status = "running"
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

	case "send", "send_now", "immediate", "run_now":
		if rec.ParentID == "" || text == "" {
			return rec, pluginapi.NewError(pluginapi.CodeInvalidArgument, "send requires parentSessionId and instruction")
		}
		if qid := firstNonEmpty(rec.QueueItemID, rec.TaskID); rec.Status == "queued" && qid != "" {
			_, _ = host.ParentQueue().Clear(ctx, pluginapi.ParentEnqueueClearRequest{
				ParentSessionID: rec.ParentID,
				SessionID:       rec.ParentID,
				QueueItemID:     qid,
			})
		}
		_, err := host.ParentQueue().Send(ctx, pluginapi.ParentEnqueueRequest{
			ParentSessionID: rec.ParentID,
			SessionID:       rec.ParentID,
			ChildID:         rec.ChildID,
			TaskID:          rec.TaskID,
			Origin:          "child",
			Title:           rec.Title,
			Text:            text,
			DisplayText:     text,
			DeliverMode:     pluginapi.ParentDeliverModeSend,
		})
		if err != nil {
			return rec, err
		}
		rec.Destination = "main"
		rec.TargetSessionID = rec.ParentID
		rec.Status = "sent"

	case "dismiss", "ignore":
		rec.Dismissed = true
		rec.Status = "dismissed"

	case "cancel":
		if rec.ParentID != "" {
			_, _ = host.ParentQueue().Clear(ctx, pluginapi.ParentEnqueueClearRequest{
				ParentSessionID: rec.ParentID,
				SessionID:       rec.ParentID,
				QueueItemID:     firstNonEmpty(rec.QueueItemID, rec.TaskID),
			})
		}
		rec.Status = "stopped"
		rec.Dismissed = true

	case "withdraw":
		if rec.ParentID != "" {
			_, _ = host.ParentQueue().Clear(ctx, pluginapi.ParentEnqueueClearRequest{
				ParentSessionID: rec.ParentID,
				SessionID:       rec.ParentID,
				QueueItemID:     firstNonEmpty(rec.QueueItemID, rec.TaskID),
			})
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

	case "new", "new_session":
		if text == "" {
			return rec, pluginapi.NewError(pluginapi.CodeInvalidArgument, "new_session requires instruction")
		}
		launchResp, err := host.Subsessions().Launch(ctx, pluginapi.SubsessionLaunchRequest{
			ParentSessionID: rec.ParentID,
			Title:           rec.Title,
			Prompt:          text,
			StartTurn:       true,
			Model:           opts.model,
			ThinkingEffort:  opts.thinkingEffort,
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
