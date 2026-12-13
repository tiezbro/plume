// sessions_ops.go 实现后台任务跟踪（bgjobs.track）、唤醒调度（wakeups.schedule 含 schedule/create/cancel）、投递与父队列透传。
package capext

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/wJiaaa/plume/pkg/pluginapi"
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

func (h *sessionHandler) handleParentEnqueue(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	if err := capgate.ContextError(ctx); err != nil {
		return nil, err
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
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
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
