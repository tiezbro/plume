// sessions_ops.go 实现后台任务跟踪（bgjobs.track）、唤醒调度（wakeups.schedule）、父队列透传及协作队列/任务 DTO 辅助转换。
package capext

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/session"
	"plume/internal/plugin/host/capgate"
)

const (
	wakeupMaxPromptRunes  = 4000
	wakeupMaxReasonRunes  = 200
	wakeupMaxDelaySeconds = 86400
)

func (h *sessionHandler) decodeSessionAndRef(req capgate.Request, refName string) (SessionOps, string, string, error) {
	ops, err := h.requireOps()
	if err != nil {
		return nil, "", "", err
	}
	var in sessRefPayload
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, "", "", err
	}
	sid, err := resolveSessionID(in.SessionID, req.SessionID)
	if err != nil {
		return nil, "", "", err
	}
	rawRef := in.JobID
	if refName == "wakeupId" {
		rawRef = in.WakeupID
	}
	ref := strings.TrimSpace(rawRef)
	if !IsSafeID(ref) {
		return nil, "", "", pluginapi.NewError(pluginapi.CodeInvalidArgument, refName+" is required")
	}
	return ops, sid, ref, nil
}

func (h *sessionHandler) readJobOutput(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	ops, sid, jobID, err := h.decodeSessionAndRef(req, "jobId")
	if err != nil {
		return nil, err
	}
	out, err := ops.JobOutput(ctx, sid, jobID)
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	return MarshalJSON(map[string]any{"sessionId": sid, "jobId": jobID, "output": out})
}

func (h *sessionHandler) writeStopJob(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	ops, sid, jobID, err := h.decodeSessionAndRef(req, "jobId")
	if err != nil {
		return nil, err
	}
	if err := ops.StopJob(ctx, sid, jobID); err != nil {
		return nil, MapErr(ctx, err)
	}
	return MarshalJSON(map[string]any{"ok": true, "sessionId": sid, "jobId": jobID})
}

func (h *sessionHandler) writeCancelWakeup(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	ops, sid, wakeupID, err := h.decodeSessionAndRef(req, "wakeupId")
	if err != nil {
		return nil, err
	}
	if err := ops.CancelWakeup(ctx, sid, wakeupID); err != nil {
		return nil, MapErr(ctx, err)
	}
	return MarshalJSON(map[string]any{"ok": true, "sessionId": sid, "wakeupId": wakeupID})
}

func (h *sessionHandler) writeScheduleWakeup(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	ops, err := h.requireOps()
	if err != nil {
		return nil, err
	}
	var in struct {
		SessionID    *string `json:"sessionId,omitempty"`
		Prompt       string  `json:"prompt"`
		Text         string  `json:"text,omitempty"`
		Reason       string  `json:"reason,omitempty"`
		DelaySeconds int     `json:"delaySeconds,omitempty"`
		DelaySec     int     `json:"delay_seconds,omitempty"`
		DelayMs      int64   `json:"delayMs,omitempty"`
		Cron         string  `json:"cron,omitempty"`
		CronExpr     string  `json:"cronExpr,omitempty"`
		Recurring    bool    `json:"recurring,omitempty"`
	}
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	sid, err := resolveSessionID(in.SessionID, req.SessionID)
	if err != nil {
		return nil, err
	}
	prompt, err := validateText(pickFirst(in.Prompt, in.Text), "wakeups.schedule")
	if err != nil {
		return nil, err
	}
	if utf8.RuneCountInString(prompt) > wakeupMaxPromptRunes {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "wakeup prompt exceeds 4000 runes")
	}
	reason := strings.TrimSpace(in.Reason)
	if !utf8.ValidString(reason) || strings.ContainsRune(reason, 0) || utf8.RuneCountInString(reason) > wakeupMaxReasonRunes {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid wakeup reason")
	}
	if in.DelaySeconds < 0 || in.DelaySec < 0 || in.DelayMs < 0 {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "wakeup delay must be non-negative")
	}
	delaySec := in.DelaySeconds
	if delaySec == 0 {
		delaySec = in.DelaySec
	}
	if delaySec == 0 && in.DelayMs > 0 {
		delaySec = int((in.DelayMs + 999) / 1000)
	}
	cronExpr := pickFirst(in.Cron, in.CronExpr)
	if cronExpr != "" && delaySec > 0 {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "wakeups.schedule cannot specify both cron and delaySeconds")
	}
	if cronExpr == "" && delaySec == 0 {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "wakeups.schedule requires delaySeconds or cron")
	}
	if delaySec > wakeupMaxDelaySeconds {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "delaySeconds exceeds 86400s (24h) limit")
	}
	if cronExpr != "" && (strings.ContainsRune(cronExpr, 0) || len(strings.Fields(cronExpr)) != 5) {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "cron must be a valid 5-field expression")
	}

	info, err := ops.ScheduleWakeup(ctx, WakeupScheduleRequest{
		SessionID: sid, CallID: req.CallID, Prompt: prompt, Reason: reason,
		DelaySeconds: delaySec, CronExpr: cronExpr, Recurring: in.Recurring,
	})
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	if strings.TrimSpace(info.SessionID) == "" {
		info.SessionID = sid
	}
	return MarshalJSON(map[string]any{"ok": true, "sessionId": sid, "wakeupId": info.ID, "wakeup": info})
}

func (h *sessionHandler) handleBgJobsTrack(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	if err := capgate.ContextError(ctx); err != nil {
		return nil, err
	}
	if _, err := h.requireOps(); err != nil {
		return nil, err
	}
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "", "list":
		return h.readSessionOp(ctx, req, "jobs", func(ops SessionOps, sid string) (any, error) { return ops.ListJobs(ctx, sid) })
	case "output", "joboutput", "job_output":
		return h.readJobOutput(ctx, req)
	case "stop", "stopjob", "stop_job":
		return h.writeStopJob(ctx, req)
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown bgjobs.track action %q", req.Action))
	}
}

func (h *sessionHandler) handleWakeupsSchedule(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	if err := capgate.ContextError(ctx); err != nil {
		return nil, err
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case pluginapi.WakeupActionSave, pluginapi.WakeupActionRemove, pluginapi.WakeupActionRunNow, pluginapi.WakeupActionCheckDue:
		return handleScheduledWakeupAction(ctx, h.deps.ScheduledOps, action, req)
	case "", pluginapi.WakeupActionList:
		if isScheduledTasksListPayload(req.Payload) {
			return handleScheduledWakeupAction(ctx, h.deps.ScheduledOps, pluginapi.WakeupActionList, req)
		}
		if _, err := h.requireOps(); err != nil {
			return nil, err
		}
		return h.readSessionOp(ctx, req, "wakeups", func(ops SessionOps, sid string) (any, error) { return ops.ListWakeups(ctx, sid) })
	case "schedule", "create":
		if _, err := h.requireOps(); err != nil {
			return nil, err
		}
		return h.writeScheduleWakeup(ctx, req)
	case "cancel", "cancelwakeup", "cancel_wakeup":
		if _, err := h.requireOps(); err != nil {
			return nil, err
		}
		return h.writeCancelWakeup(ctx, req)
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown wakeups.schedule action %q", req.Action))
	}
}

func (h *sessionHandler) handleDeliverySend(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	if err := capgate.ContextError(ctx); err != nil {
		return nil, err
	}
	if _, err := h.requireOps(); err != nil {
		return nil, err
	}
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "", "send":
		return h.writeSend(ctx, req, false)
	case "report":
		return h.subReport(ctx, req)
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown delivery.send action %q", req.Action))
	}
}

func (h *sessionHandler) resolveParentQueueOps() ParentQueueOps {
	if h.deps.ParentQueueOps != nil {
		return h.deps.ParentQueueOps
	}
	if h.deps.Store == nil {
		return nil
	}
	return NewDefaultParentQueueOps(ParentQueueConfig{
		Store:      h.deps.Store,
		TaskLedger: h.deps.TaskLedger,
		SessionOps: h.deps.SessionOps,
	})
}

func (h *sessionHandler) handleParentEnqueue(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	if err := capgate.ContextError(ctx); err != nil {
		return nil, err
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if pq := h.resolveParentQueueOps(); pq != nil {
		switch action {
		case "", pluginapi.ParentEnqueueActionEnqueue:
			return invokeWorktreeOp(ctx, req.Payload, func(c context.Context, in pluginapi.ParentEnqueueRequest) (pluginapi.ParentEnqueueResponse, error) {
				if strings.TrimSpace(in.ParentSessionID) == "" && strings.TrimSpace(in.SessionID) == "" {
					in.ParentSessionID = strings.TrimSpace(req.SessionID)
				}
				return pq.Enqueue(c, req.Caller.PluginID, in)
			})
		case pluginapi.ParentEnqueueActionSend:
			return invokeWorktreeOp(ctx, req.Payload, func(c context.Context, in pluginapi.ParentEnqueueRequest) (pluginapi.ParentEnqueueResponse, error) {
				if strings.TrimSpace(in.ParentSessionID) == "" && strings.TrimSpace(in.SessionID) == "" {
					in.ParentSessionID = strings.TrimSpace(req.SessionID)
				}
				return pq.Send(c, req.Caller.PluginID, in)
			})
		case pluginapi.ParentEnqueueActionSteer:
			return invokeWorktreeOp(ctx, req.Payload, func(c context.Context, in pluginapi.ParentEnqueueRequest) (pluginapi.ParentEnqueueResponse, error) {
				if strings.TrimSpace(in.ParentSessionID) == "" && strings.TrimSpace(in.SessionID) == "" {
					in.ParentSessionID = strings.TrimSpace(req.SessionID)
				}
				return pq.Steer(c, req.Caller.PluginID, in)
			})
		case pluginapi.ParentEnqueueActionClear:
			return invokeWorktreeOp(ctx, req.Payload, func(c context.Context, in pluginapi.ParentEnqueueClearRequest) (pluginapi.ParentEnqueueClearResponse, error) {
				if strings.TrimSpace(in.ParentSessionID) == "" && strings.TrimSpace(in.SessionID) == "" {
					in.ParentSessionID = strings.TrimSpace(req.SessionID)
				}
				return pq.Clear(c, in)
			})
		case pluginapi.ParentEnqueueActionList:
			return invokeWorktreeOp(ctx, req.Payload, func(c context.Context, in pluginapi.ParentEnqueueListRequest) (pluginapi.ParentEnqueueListResponse, error) {
				if strings.TrimSpace(in.ParentSessionID) == "" && strings.TrimSpace(in.SessionID) == "" {
					in.ParentSessionID = strings.TrimSpace(req.SessionID)
				}
				return pq.List(c, in)
			})
		default:
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown parent.enqueue action %q", req.Action))
		}
	}
	if action == pluginapi.ParentEnqueueActionClear || action == pluginapi.ParentEnqueueActionList {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "parent queue store is not configured")
	}
	ops, err := h.requireOps()
	if err != nil {
		return nil, err
	}
	var in struct {
		SessionID       *string `json:"sessionId,omitempty"`
		ParentSessionID *string `json:"parentSessionId,omitempty"`
		Text            string  `json:"text"`
	}
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	target := in.SessionID
	if target == nil {
		target = in.ParentSessionID
	}
	sid, err := resolveSessionID(target, req.SessionID)
	if err != nil {
		return nil, err
	}
	text, err := validateText(in.Text, "parent.enqueue")
	if err != nil {
		return nil, err
	}
	var turnID string
	switch action {
	case "", "enqueue", "steer":
		err = ops.SteerSession(ctx, sid, text)
	case "send":
		turnID, err = ops.SendSession(ctx, sid, text)
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown parent.enqueue action %q", req.Action))
	}
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	res := map[string]any{"ok": true, "sessionId": sid}
	if turnID != "" {
		res["turnId"] = turnID
	}
	return MarshalJSON(res)
}

func validateParentEnqueueRequest(req pluginapi.ParentEnqueueRequest, action string) (string, string, error) {
	parentID := pickFirst(req.ParentSessionID, req.SessionID)
	if !IsSafeID(parentID) {
		return "", "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "parent.enqueue "+action+" requires valid parentSessionId")
	}
	text, err := validateText(req.Text, "parent.enqueue")
	if err != nil {
		return "", "", err
	}
	if req.DeliverMode != "" && !pluginapi.ValidParentDeliverMode(req.DeliverMode) {
		return "", "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "parent.enqueue "+action+" has invalid deliverMode")
	}
	return parentID, text, nil
}

func buildParentQueueItem(parentID, fromPlugin, text string, req pluginapi.ParentEnqueueRequest, createdAtMs int64) session.QueueItem {
	item := session.QueueItem{
		ID: newCollabQueueID(), Text: text, Preview: strings.TrimSpace(req.Title),
		DisplayText: cmp.Or(strings.TrimSpace(req.DisplayText), text),
		Origin:      cmp.Or(strings.TrimSpace(req.Origin), "child"),
		ChildID:     strings.TrimSpace(req.ChildID), FromPlugin: strings.TrimSpace(fromPlugin),
		Steered: req.Steer, CreatedAt: createdAtMs,
	}
	if tid := strings.TrimSpace(req.TaskID); tid != "" || item.ChildID != "" || item.FromPlugin != "" {
		kind := ""
		if strings.EqualFold(item.Origin, "subagent") || item.FromPlugin == "plume.subagents" {
			kind = "subagent"
		}
		item.Delivery = &session.RecordDeliveryMeta{
			Kind:          kind,
			FromPlugin:    item.FromPlugin,
			SourceSession: item.ChildID,
			TargetSession: parentID,
			ToolCallID:    tid,
			Summary:       item.Preview,
		}
	}
	return item
}

func queueItemTaskID(it session.QueueItem) string {
	if it.Delivery == nil {
		return ""
	}
	return strings.TrimSpace(it.Delivery.ToolCallID)
}

func queueItemToAPI(it session.QueueItem) pluginapi.ParentEnqueueItem {
	return pluginapi.ParentEnqueueItem{
		QueueItemID: it.ID, Text: it.Text, Title: it.Preview, DisplayText: it.DisplayText,
		Origin: it.Origin, ChildID: it.ChildID, TaskID: queueItemTaskID(it),
		FromPlugin: it.FromPlugin, Steered: it.Steered, CreatedAt: it.CreatedAt,
	}
}

func matchQueueClearFilter(it session.QueueItem, req pluginapi.ParentEnqueueClearRequest) bool {
	qid, cid := strings.TrimSpace(req.QueueItemID), strings.TrimSpace(req.ChildID)
	tid, origin := strings.TrimSpace(req.TaskID), strings.TrimSpace(req.Origin)
	if qid == "" && cid == "" && tid == "" && origin == "" {
		return true
	}
	if qid != "" && it.ID != qid {
		return false
	}
	if cid != "" && it.ChildID != cid {
		return false
	}
	if tid != "" && queueItemTaskID(it) != tid {
		return false
	}
	if origin != "" && it.Origin != origin {
		return false
	}
	return true
}

func isCollabQueueItem(it session.QueueItem) bool {
	if strings.TrimSpace(it.ChildID) != "" || strings.TrimSpace(it.FromPlugin) != "" {
		return true
	}
	orig := strings.ToLower(strings.TrimSpace(it.Origin))
	return orig != "" && orig != "user"
}

func newCollabQueueID() string {
	var b [6]byte
	_, _ = rand.Read(b[:]) // crypto/rand 失败仅在 OS 熵源异常时发生，全零回退仍由 Store 保证行唯一
	return "pq-" + hex.EncodeToString(b[:])
}

func applyTaskUpdate(rec *delivery.TaskRecord, req pluginapi.SubsessionUpdateTaskRequest, nowMs int64) {
	if pid := strings.TrimSpace(req.ParentSessionID); pid != "" {
		rec.ParentSessionID = pid
	}
	if cid := strings.TrimSpace(req.ChildSessionID); cid != "" {
		rec.ChildSessionID = cid
	}
	if req.State != "" {
		rec.State = delivery.TaskState(req.State)
		if rec.State == delivery.TaskRunning && rec.StartedAt == 0 {
			rec.StartedAt = nowMs
		}
		if rec.State.IsTerminal() && rec.FinishedAt == 0 {
			rec.FinishedAt = nowMs
		}
	}
	if r := strings.TrimSpace(req.StopReason); r != "" {
		rec.StopReason = r
	}
	if req.Error != nil {
		rec.Error = *req.Error
	}
	if req.ResultText != nil {
		rec.ResultText = *req.ResultText
	}
	if len(req.Yielded) > 0 {
		rec.Yielded = slices.Clone(req.Yielded)
	}
	if req.YieldWarnings != nil {
		rec.YieldWarnings = slices.Clone(req.YieldWarnings)
	}
	if req.Resumable != nil {
		rec.Resumable = *req.Resumable
	}
	if req.Reported != nil {
		v := *req.Reported
		rec.Reported = &v
	}
	if req.ResumedCount != nil {
		rec.ResumedCount = *req.ResumedCount
	}
	if req.CurrentActivity != nil {
		rec.CurrentActivity = *req.CurrentActivity
	}
	if req.ToolCallCount != nil {
		rec.ToolCallCount = *req.ToolCallCount
	}
	if req.ActivityLog != nil {
		rec.ActivityLog = slices.Clone(req.ActivityLog)
	}
	if len(req.AppendActivity) > 0 {
		rec.ActivityLog = append(rec.ActivityLog, req.AppendActivity...)
	}
}

func taskRecordToSnapshot(r delivery.TaskRecord) pluginapi.CollabTaskSnapshot {
	cp := r.Clone()
	return pluginapi.CollabTaskSnapshot{
		ID: cp.ID, ParentSessionID: cp.ParentSessionID, ChildSessionID: cp.ChildSessionID,
		ToolCallID: cp.ToolCallID, Owner: cp.Owner, Origin: pluginapi.CollabTaskOrigin(cp.Origin),
		Agent: cp.Agent, Description: cp.Description, Prompt: cp.Prompt, CWD: cp.CWD,
		Model: cp.Model, Thinking: cp.Thinking, PinModel: cp.PinModel, State: pluginapi.CollabTaskState(cp.State),
		StopReason: cp.StopReason, Error: cp.Error, ResultText: cp.ResultText, Yielded: cp.Yielded,
		YieldWarnings: cp.YieldWarnings, Resumable: cp.Resumable, Reported: cp.Reported,
		ResumedCount: cp.ResumedCount, Provider: cp.Provider, NativeID: cp.NativeID,
		NativeTurnID: cp.NativeTurnID, CurrentActivity: cp.CurrentActivity, ToolCallCount: cp.ToolCallCount,
		ActivityLog: cp.ActivityLog, CreatedAt: cp.CreatedAt, StartedAt: cp.StartedAt,
		UpdatedAt: cp.UpdatedAt, FinishedAt: cp.FinishedAt,
	}
}

func snapshotToTaskRecord(s pluginapi.CollabTaskSnapshot) delivery.TaskRecord {
	var rep *bool
	if s.Reported != nil {
		v := *s.Reported
		rep = &v
	}
	return delivery.TaskRecord{
		ID: s.ID, ParentSessionID: s.ParentSessionID, ChildSessionID: s.ChildSessionID,
		ToolCallID: s.ToolCallID, Owner: s.Owner, Origin: delivery.TaskOrigin(s.Origin),
		Agent: s.Agent, Description: s.Description, Prompt: s.Prompt, CWD: s.CWD,
		Model: s.Model, Thinking: s.Thinking, PinModel: s.PinModel, State: delivery.TaskState(s.State),
		StopReason: s.StopReason, Error: s.Error, ResultText: s.ResultText,
		Yielded: slices.Clone(s.Yielded), YieldWarnings: slices.Clone(s.YieldWarnings),
		Resumable: s.Resumable, Reported: rep, ResumedCount: s.ResumedCount, Provider: s.Provider,
		NativeID: s.NativeID, NativeTurnID: s.NativeTurnID, CurrentActivity: s.CurrentActivity,
		ToolCallCount: s.ToolCallCount, ActivityLog: slices.Clone(s.ActivityLog),
		CreatedAt: s.CreatedAt, StartedAt: s.StartedAt, UpdatedAt: s.UpdatedAt, FinishedAt: s.FinishedAt,
	}
}

func obsCanReceive(pluginID string, sub obsSubscriber, owner string) bool {
	if sub.scope == pluginapi.StewardObserveAll {
		return true
	}
	return sub.scope == pluginapi.StewardObserveOwned && owner != "" && strings.EqualFold(owner, pluginID)
}

func extractEventTurnID(payload json.RawMessage) string {
	if len(payload) == 0 {
		return ""
	}
	var m struct {
		TurnID string `json:"turnId"`
	}
	if json.Unmarshal(payload, &m) != nil {
		return ""
	}
	return strings.TrimSpace(m.TurnID)
}

func emitDraftChunked(emit func(string, pluginapi.SessionEventBody), pluginID string, ev pluginapi.SessionEventBody) {
	if emit == nil {
		return
	}
	if len(ev.Draft) <= maxDraftChunkBytes {
		emit(pluginID, ev)
		return
	}
	rem := ev.Draft
	for len(rem) > maxDraftChunkBytes {
		cut := maxDraftChunkBytes
		for cut > 0 && !utf8.RuneStart(rem[cut]) {
			cut--
		}
		if cut == 0 {
			_, cut = utf8.DecodeRuneInString(rem)
		}
		part := obsCloneEvent(ev)
		part.Draft = rem[:cut]
		emit(pluginID, part)
		rem = rem[cut:]
	}
	if len(rem) > 0 {
		part := obsCloneEvent(ev)
		part.Draft = rem
		emit(pluginID, part)
	}
}

func obsIsDraftEvent(ev pluginapi.SessionEventBody) bool {
	kind := strings.ToLower(strings.TrimSpace(ev.Event))
	return kind == "draft" || strings.HasPrefix(kind, "draft.") || ev.Draft != ""
}

func obsCloneEvent(ev pluginapi.SessionEventBody) pluginapi.SessionEventBody {
	if len(ev.Payload) > 0 {
		cp := make(json.RawMessage, len(ev.Payload))
		copy(cp, ev.Payload)
		ev.Payload = cp
	}
	return ev
}

func (h *sessionHandler) requireOwnedSession(ctx context.Context, caller capgate.CallerIdentity, sessionID string) error {
	callerID := strings.TrimSpace(caller.PluginID)
	sid := strings.TrimSpace(sessionID)
	if callerID == "" || sid == "" || h == nil || h.deps.Store == nil {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "owned scope requires valid caller and sessionId")
	}
	sum, err := h.deps.Store.Get(ctx, sid)
	if err != nil || !strings.EqualFold(strings.TrimSpace(sum.Owner), callerID) {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "session does not belong to calling plugin")
	}
	return nil
}

func (h *sessionHandler) enforceOwnedRead(ctx context.Context, req capgate.Request, action string) error {
	if capgate.CapabilityScope(req.Caller, pluginapi.CapSessionsRead) != "owned" {
		return nil
	}
	switch action {
	case "models", "projects":
		return nil
	case "get", "messages", "approval":
		sid, err := resolvePayloadSessionID(req.Payload, req.SessionID)
		if err != nil {
			return err
		}
		return h.requireOwnedSession(ctx, req.Caller, sid)
	default:
		return pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("sessions.read action %q denied under owned scope", action))
	}
}

func (h *sessionHandler) enforceOwnedWrite(ctx context.Context, req capgate.Request, action string) error {
	if capgate.CapabilityScope(req.Caller, pluginapi.CapSessionsWrite) != "owned-lifecycle" {
		return nil
	}
	if action != "stop" && action != "archive" {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("sessions.write action %q denied under owned-lifecycle scope", action))
	}
	sid, err := resolvePayloadSessionID(req.Payload, req.SessionID)
	if err != nil {
		return err
	}
	return h.requireOwnedSession(ctx, req.Caller, sid)
}

func recordChildStopError(errs map[string]string, sessionID string, err error) map[string]string {
	if err == nil {
		return errs
	}
	if errs == nil {
		errs = map[string]string{}
	}
	errs[sessionID] = err.Error()
	return errs
}
