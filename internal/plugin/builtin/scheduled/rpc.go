// rpc.go 实现 plume.scheduled 独立页与静态槽位的完整 OnUIRPC 方法集
// （scheduled.list/save/remove/run_now/check_due/mark_seen/mark_all_seen/open_session 与 slot.invoke）。
package scheduled

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

const (
	rpcMethodList        = "scheduled.list"
	rpcMethodSave        = "scheduled.save"
	rpcMethodRemove      = "scheduled.remove"
	rpcMethodRunNow      = "scheduled.run_now"
	rpcMethodCheckDue    = "scheduled.check_due"
	rpcMethodMarkSeen    = "scheduled.mark_seen"
	rpcMethodMarkAllSeen = "scheduled.mark_all_seen"
	rpcMethodOpenSession = "scheduled.open_session"
	rpcMethodSlotInvoke  = "slot.invoke"
)

type sessionInfoSnapshot struct {
	Exists bool   `json:"exists"`
	Status string `json:"status,omitempty"`
}

type listRPCResponse struct {
	Locale             string                         `json:"locale"`
	Tasks              []pluginapi.ScheduledTask      `json:"tasks"`
	UnseenFailureCount int                            `json:"unseenFailureCount"`
	ServerNowUnixMs    int64                          `json:"serverNowUnixMs"`
	FocusTaskID        string                         `json:"focusTaskId,omitempty"`
	SessionStatus      map[string]sessionInfoSnapshot `json:"sessionStatus,omitempty"`
}

func (s *scheduledService) handleUIRPC(ctx context.Context, req pluginapi.UIRPCRequest, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	targetHost := s.bindHost(host)
	switch strings.TrimSpace(req.Method) {
	case rpcMethodList:
		return s.handleListRPC(ctx, targetHost)
	case rpcMethodSave:
		return s.handleSaveRPC(ctx, req.SurfaceID, req.Args, targetHost)
	case rpcMethodRemove:
		return s.handleRemoveRPC(ctx, req.Args, targetHost)
	case rpcMethodRunNow:
		return s.handleRunNowRPC(ctx, req.Args, targetHost)
	case rpcMethodCheckDue:
		return s.handleCheckDueRPC(ctx, req.Args, targetHost)
	case rpcMethodMarkSeen:
		return s.handleMarkSeenRPC(ctx, req.Args, targetHost)
	case rpcMethodMarkAllSeen:
		return s.handleMarkAllSeenRPC(ctx, req.SurfaceID, targetHost)
	case rpcMethodOpenSession:
		return s.handleOpenSessionRPC(ctx, req, targetHost)
	case rpcMethodSlotInvoke:
		return s.handleSlotInvokeRPC(ctx, req, targetHost)
	default:
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("unknown ui rpc method %q", req.Method))
	}
}

func (s *scheduledService) handleListRPC(ctx context.Context, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
	// 因为 scheduled.list 是纯读快照操作，所以绝不触发新一轮 scheduled.changed 通知以防刷新死循环。
	tasks, _, err := s.refreshAndSync(ctx, host, false)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	return s.encodeSnapshotResponse(ctx, host, tasks, true)
}

func (s *scheduledService) handleSaveRPC(ctx context.Context, surfaceID string, rawArgs json.RawMessage, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
	if host == nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	saveReq, err := parseSaveRPCArgs(rawArgs)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	if saveReq.MarkAllSeen {
		tasks, markedCount, err := s.markAllSeenAndSync(ctx, host, false, surfaceID)
		if err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
		return s.encodeMutationResponse(host, map[string]any{
			"markedCount": markedCount,
			"tasks":       nonNilTasks(tasks),
		})
	}
	if saveReq.MarkSeen && saveReq.ToggleEnabled == nil {
		res, tasks, err := s.markTaskSeenAndSync(ctx, host, saveReq.Task.ID, "")
		if err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
		return s.encodeMutationResponse(host, map[string]any{
			"task":        res.Task,
			"markedCount": res.MarkedCount,
			"tasks":       nonNilTasks(tasks),
		})
	}
	if !saveReq.MarkSeen && saveReq.ToggleEnabled == nil {
		if err := ValidateScheduledTask(&saveReq.Task); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
		}
	}
	res, err := host.Wakeups().SaveTask(ctx, saveReq)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	tasks, changed, err := s.refreshAndSync(ctx, host, false)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	if changed || !saveReq.MarkSeen || res.MarkedCount > 0 {
		s.notifyMountedPagesChanged(ctx, host, "")
	}
	return s.encodeMutationResponse(host, map[string]any{
		"task":        res.Task,
		"markedCount": res.MarkedCount,
		"tasks":       nonNilTasks(tasks),
	})
}

func (s *scheduledService) handleRemoveRPC(ctx context.Context, rawArgs json.RawMessage, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
	if host == nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	taskID, err := parseTaskIDArg(rawArgs)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	res, err := host.Wakeups().RemoveTask(ctx, pluginapi.ScheduledTaskRemoveRequest{TaskID: taskID})
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	tasks, _, err := s.refreshAndSync(ctx, host, false)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	s.notifyMountedPagesChanged(ctx, host, "")
	return s.encodeMutationResponse(host, map[string]any{
		"ok":     res.OK,
		"taskId": res.TaskID,
		"tasks":  nonNilTasks(tasks),
	})
}

func (s *scheduledService) handleRunNowRPC(ctx context.Context, rawArgs json.RawMessage, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
	if host == nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	taskID, err := parseTaskIDArg(rawArgs)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	res, err := host.Wakeups().RunNow(ctx, pluginapi.ScheduledTaskRunNowRequest{TaskID: taskID})
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	tasks, _, err := s.refreshAndSync(ctx, host, false)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	s.notifyMountedPagesChanged(ctx, host, "")
	return s.encodeMutationResponse(host, map[string]any{
		"task":      res.Task,
		"sessionId": res.SessionID,
		"tasks":     nonNilTasks(tasks),
	})
}

func (s *scheduledService) handleCheckDueRPC(ctx context.Context, rawArgs json.RawMessage, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
	var args struct {
		Notify bool `json:"notify,omitempty"`
	}
	if trimmed := bytes.TrimSpace(rawArgs); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		if err := json.Unmarshal(trimmed, &args); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid scheduled.check_due args")
		}
	}
	res, err := s.runCheckDue(ctx, host, args.Notify)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	return s.encodeMutationResponse(host, map[string]any{
		"triggered": res.Triggered,
		"tasks":     nonNilTasks(res.Tasks),
	})
}

func (s *scheduledService) handleMarkSeenRPC(ctx context.Context, rawArgs json.RawMessage, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
	taskID, err := parseTaskIDArg(rawArgs)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	res, tasks, err := s.markTaskSeenAndSync(ctx, host, taskID, "")
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	return s.encodeMutationResponse(host, map[string]any{
		"task":        res.Task,
		"markedCount": res.MarkedCount,
		"tasks":       nonNilTasks(tasks),
	})
}

func (s *scheduledService) handleMarkAllSeenRPC(ctx context.Context, surfaceID string, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
	// 发起本次标已读的页面会直接消费返回体中的最新 tasks，排除该页面避免回弹触发二次 scheduled.list。
	tasks, markedCount, err := s.markAllSeenAndSync(ctx, host, false, surfaceID)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	return s.encodeMutationResponse(host, map[string]any{
		"markedCount": markedCount,
		"tasks":       nonNilTasks(tasks),
	})
}

func (s *scheduledService) handleOpenSessionRPC(ctx context.Context, req pluginapi.UIRPCRequest, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
	if host == nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	var args struct {
		SessionID       string `json:"sessionId,omitempty"`
		TargetSessionID string `json:"targetSessionId,omitempty"`
		Target          string `json:"target,omitempty"`
		TaskID          string `json:"taskId,omitempty"`
		GestureToken    string `json:"gestureToken,omitempty"`
	}
	if trimmed := bytes.TrimSpace(req.Args); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		if err := json.Unmarshal(trimmed, &args); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid scheduled.open_session args")
		}
	}
	sessionID := firstNonEmpty(args.SessionID, args.TargetSessionID, args.Target)
	if sessionID == "" {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "scheduled.open_session requires non-empty sessionId")
	}
	token := strings.TrimSpace(args.GestureToken)
	if token == "" {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "scheduled.open_session requires non-empty gestureToken")
	}

	// 打开关联会话前先执行宿主跳转；成功后再同步标为已看，避免失败时误消未读标记。
	if err := host.HostAction(ctx, uischema.HostAction{
		Kind:         uischema.HostActionOpenSession,
		Target:       sessionID,
		GestureToken: token,
	}); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}

	// 同时覆盖显式传入的 taskId 与共享同一 sessionID 的全部未看失败任务，保持契约对称。
	targetTaskIDs := s.unseenTaskIDsForSession(sessionID)
	if taskID := strings.TrimSpace(args.TaskID); taskID != "" {
		if needSave, _ := s.shouldMarkTaskSeenLocally(taskID); needSave {
			already := false
			for _, id := range targetTaskIDs {
				if id == taskID {
					already = true
					break
				}
			}
			if !already {
				targetTaskIDs = append(targetTaskIDs, taskID)
			}
		}
	}
	if len(targetTaskIDs) > 0 {
		updated := make([]pluginapi.ScheduledTask, 0, len(targetTaskIDs))
		markedAny := false
		for _, tid := range targetTaskIDs {
			res, err := host.Wakeups().SaveTask(ctx, pluginapi.ScheduledTaskSaveRequest{
				Task:     pluginapi.ScheduledTask{ID: tid},
				MarkSeen: true,
			})
			if err != nil {
				continue
			}
			if res.Task.ID != "" {
				updated = append(updated, res.Task)
			}
			if res.MarkedCount > 0 {
				markedAny = true
			}
		}
		if len(updated) > 0 {
			// 会话已成功打开且标已读落盘，原地更新本地快照同步提醒条与角标，不再触发全量 ListTasks。
			_, changed, matched := s.applyMarkedSeenTasksLocally(updated)
			if !matched {
				_, changed, _ = s.refreshAndSync(ctx, host, false)
			} else {
				_ = s.syncNativeUIAndBadge(ctx, host, false)
			}
			if markedAny || changed {
				s.notifyMountedPagesChanged(ctx, host, req.SurfaceID)
			}
		}
	}
	return encodeJSONResult(map[string]any{
		"ok":        true,
		"sessionId": sessionID,
	})
}

func (s *scheduledService) handleSlotInvokeRPC(ctx context.Context, req pluginapi.UIRPCRequest, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
	var args struct {
		SlotID       string         `json:"slotId,omitempty"`
		SlotKind     string         `json:"slotKind,omitempty"`
		ActionID     string         `json:"actionId,omitempty"`
		SessionID    string         `json:"sessionId,omitempty"`
		GestureToken string         `json:"gestureToken,omitempty"`
		Payload      map[string]any `json:"payload,omitempty"`
	}
	if trimmed := bytes.TrimSpace(req.Args); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		if err := json.Unmarshal(trimmed, &args); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid slot.invoke args")
		}
	}
	actionID := strings.TrimSpace(args.ActionID)
	token := firstNonEmpty(args.GestureToken, payloadString(args.Payload, "gestureToken"))
	taskID := payloadString(args.Payload, "taskId", "id")

	switch actionID {
	case actionAlertLook:
		if err := s.handleAlertLookAction(ctx, host, token); err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
		return encodeJSONResult(map[string]any{"ok": true, "actionId": actionID, "pageId": RailPageID})
	case actionAlertDismiss, "mark_all_seen":
		if err := s.handleMarkAllSeenAction(ctx, host); err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
		return encodeJSONResult(map[string]any{"ok": true, "actionId": actionID})
	case "mark_seen":
		if taskID == "" {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "slot.invoke mark_seen requires payload.taskId")
		}
		rawTaskID, _ := json.Marshal(map[string]string{"taskId": taskID})
		return s.handleMarkSeenRPC(ctx, rawTaskID, host)
	case actionOpenPage, "open", "cmdk":
		if token != "" {
			if err := s.openScheduledPage(ctx, host, token, taskID); err != nil {
				return pluginapi.UIRPCResponse{}, err
			}
		} else {
			_, _, _ = s.refreshAndSync(ctx, host, false)
		}
		return encodeJSONResult(map[string]any{"ok": true, "actionId": actionID, "pageId": RailPageID})
	case actionCheckDue, "check":
		res, err := s.runCheckDue(ctx, host, true)
		if err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
		return encodeJSONResult(map[string]any{"ok": true, "actionId": actionID, "triggered": res.Triggered})
	case "run_now":
		if taskID == "" {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "slot.invoke run_now requires payload.taskId")
		}
		rawTaskID, _ := json.Marshal(map[string]string{"taskId": taskID})
		return s.handleRunNowRPC(ctx, rawTaskID, host)
	case "focus":
		focusID := firstNonEmpty(payloadString(args.Payload, "focusTaskId", "taskId", "id"), taskID)
		if focusID != "" {
			s.mu.Lock()
			s.focusTaskID = focusID
			s.mu.Unlock()
			s.notifyMountedPagesChanged(ctx, host, "")
		}
		return encodeJSONResult(map[string]any{"ok": true, "actionId": actionID, "focusTaskId": focusID})
	case "refresh", "":
		if focusID := payloadString(args.Payload, "focusTaskId"); focusID != "" {
			s.mu.Lock()
			s.focusTaskID = focusID
			s.mu.Unlock()
		}
		tasks, _, err := s.refreshAndSync(ctx, host, false)
		if err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
		return s.encodeSnapshotResponse(ctx, host, tasks, false)
	default:
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown slot.invoke actionId %q", actionID))
	}
}

func (s *scheduledService) encodeSnapshotResponse(
	ctx context.Context,
	host *pluginsdk.Host,
	tasks []pluginapi.ScheduledTask,
	consumeFocus bool,
) (pluginapi.UIRPCResponse, error) {
	s.mu.Lock()
	unseen := s.unseenCount
	nowMs := s.serverNowMs
	focusID := s.focusTaskID
	if consumeFocus {
		s.focusTaskID = ""
	}
	var hostStatuses map[string]pluginapi.ScheduledTaskSessionStatus
	if len(s.hostSessionStatuses) > 0 {
		hostStatuses = make(map[string]pluginapi.ScheduledTaskSessionStatus, len(s.hostSessionStatuses))
		for k, v := range s.hostSessionStatuses {
			hostStatuses[k] = v
		}
	}
	s.mu.Unlock()

	resp := listRPCResponse{
		Locale:             s.currentLocale(host),
		Tasks:              nonNilTasks(tasks),
		UnseenFailureCount: unseen,
		ServerNowUnixMs:    nowMs,
		FocusTaskID:        focusID,
		SessionStatus:      fetchTaskSessionStatus(ctx, host, tasks, hostStatuses),
	}
	return encodeJSONResult(resp)
}

func (s *scheduledService) encodeMutationResponse(host *pluginsdk.Host, payload map[string]any) (pluginapi.UIRPCResponse, error) {
	s.mu.Lock()
	payload["unseenFailureCount"] = s.unseenCount
	payload["serverNowUnixMs"] = s.serverNowMs
	s.mu.Unlock()
	payload["locale"] = s.currentLocale(host)
	return encodeJSONResult(payload)
}

func encodeJSONResult(v any) (pluginapi.UIRPCResponse, error) {
	encoded, err := json.Marshal(v)
	if err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeHandlerError, "encode ui rpc response failed")
	}
	return pluginapi.UIRPCResponse{Result: encoded}, nil
}

func parseSaveRPCArgs(raw json.RawMessage) (pluginapi.ScheduledTaskSaveRequest, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return pluginapi.ScheduledTaskSaveRequest{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "scheduled.save requires request args")
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &probe); err != nil {
		return pluginapi.ScheduledTaskSaveRequest{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid scheduled.save args")
	}
	if _, hasTask := probe["task"]; hasTask || probe["markAllSeen"] != nil || probe["markSeen"] != nil || probe["toggleEnabled"] != nil {
		var req pluginapi.ScheduledTaskSaveRequest
		if err := json.Unmarshal(trimmed, &req); err != nil {
			return pluginapi.ScheduledTaskSaveRequest{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid scheduled.save payload")
		}
		return req, nil
	}
	var direct pluginapi.ScheduledTask
	if err := json.Unmarshal(trimmed, &direct); err != nil {
		return pluginapi.ScheduledTaskSaveRequest{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid scheduled.save task payload")
	}
	return pluginapi.ScheduledTaskSaveRequest{Task: direct}, nil
}

func parseTaskIDArg(raw json.RawMessage) (string, error) {
	var in struct {
		TaskID string `json:"taskId,omitempty"`
		ID     string `json:"id,omitempty"`
	}
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		if err := json.Unmarshal(trimmed, &in); err != nil {
			return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid taskId argument")
		}
	}
	id := firstNonEmpty(in.TaskID, in.ID)
	if id == "" {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "taskId is required")
	}
	return id, nil
}

func fetchTaskSessionStatus(
	ctx context.Context,
	host *pluginsdk.Host,
	tasks []pluginapi.ScheduledTask,
	hostStatuses map[string]pluginapi.ScheduledTaskSessionStatus,
) map[string]sessionInfoSnapshot {
	if len(tasks) == 0 {
		return nil
	}
	needed := make(map[string]struct{})
	for _, item := range tasks {
		if sid := strings.TrimSpace(item.LastSessionID); sid != "" {
			needed[sid] = struct{}{}
		}
	}
	if len(needed) == 0 {
		return nil
	}

	out := make(map[string]sessionInfoSnapshot, len(needed))
	missing := make(map[string]struct{})
	for sid := range needed {
		if hs, ok := hostStatuses[sid]; ok {
			status := ""
			switch {
			case hs.WaitingApproval:
				status = "waiting_approval"
			case hs.Running:
				status = pluginapi.ScheduledTaskStatusRunning
			}
			out[sid] = sessionInfoSnapshot{Exists: hs.Exists, Status: status}
		} else {
			missing[sid] = struct{}{}
		}
	}
	if len(missing) == 0 || host == nil {
		if len(out) == 0 {
			return nil
		}
		return out
	}

	// 兼容未回传 SessionStatuses 的轻量测试桩，仅对未命中宿主精确投影的会话回退查询 sessions.read。
	list, err := host.Sessions().List(ctx)
	if err != nil {
		var apiErr *pluginapi.Error
		if errors.As(err, &apiErr) && (apiErr.Code == pluginapi.CodeUnsupported || apiErr.Code == pluginapi.CodePermissionDenied) {
			if len(out) > 0 {
				return out
			}
			return nil
		}
		if len(out) > 0 {
			return out
		}
		return nil
	}
	byID := make(map[string]pluginsdk.SessionSummary, len(list))
	for _, sess := range list {
		byID[sess.ID] = sess
	}
	for sid := range missing {
		if sess, ok := byID[sid]; ok {
			out[sid] = sessionInfoSnapshot{Exists: true, Status: strings.TrimSpace(sess.Status)}
		} else {
			out[sid] = sessionInfoSnapshot{Exists: false}
		}
	}
	return out
}

func nonNilTasks(tasks []pluginapi.ScheduledTask) []pluginapi.ScheduledTask {
	if tasks == nil {
		return []pluginapi.ScheduledTask{}
	}
	return tasks
}

func payloadString(payload map[string]any, keys ...string) string {
	if len(payload) == 0 {
		return ""
	}
	for _, k := range keys {
		if v, ok := payload[k].(string); ok {
			if s := strings.TrimSpace(v); s != "" {
				return s
			}
		}
	}
	return ""
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
