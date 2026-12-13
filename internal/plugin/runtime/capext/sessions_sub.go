// sessions_sub.go 实现子会话生命周期控制（sessions.subsession）与会话压缩、插话、发信/写草稿及停止能力。
package capext

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/session"
	"plume/internal/plugin/host/capgate"
)

const (
	sessDefaultWaitTimeout = 30 * time.Second
	sessMaxWaitTimeout     = 10 * time.Minute
	sessMaxWaitTimeoutMs   = int64(sessMaxWaitTimeout / time.Millisecond)
)

type sessRefPayload struct {
	SessionID    *string `json:"sessionId,omitempty"`
	JobID        string  `json:"jobId,omitempty"`
	WakeupID     string  `json:"wakeupId,omitempty"`
	Instructions string  `json:"instructions,omitempty"`
}

func (h *sessionHandler) handleSubsession(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	if err := capgate.ContextError(ctx); err != nil {
		return nil, err
	}
	if _, err := h.requireOps(); err != nil {
		return nil, err
	}
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "launch", "spawn":
		return h.subLaunch(ctx, req)
	case "start":
		return h.subStart(ctx, req)
	case "wait":
		return h.subWait(ctx, req)
	case "report":
		return h.subReport(ctx, req)
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown sessions.subsession action %q", req.Action))
	}
}

func (h *sessionHandler) subLaunch(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if err := DecodePayload(req.Payload, &obj); err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(req.Payload)
	if len(trimmed) == 0 {
		trimmed = []byte("{}")
	}
	cp := append(json.RawMessage(nil), trimmed...)
	var launch struct{ Steward string }
	if err := json.Unmarshal(cp, &launch); err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid launch params")
	}
	if launch.Steward != "" {
		if req.Caller.Manage != pluginapi.StewardManageSessions || !hasCapability(req.Caller, pluginapi.CapSessionManage) {
			return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "session stewardship requires session.manage and manage=sessions")
		}
		ctx = capgate.WithStewardPlugin(ctx, req.Caller.PluginID)
	}
	res, err := h.deps.SessionOps.LaunchSession(ctx, cp)
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	return sessMarshalLaunchResult(res)
}

func (h *sessionHandler) subStart(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	var in struct {
		SessionID *string `json:"sessionId,omitempty"`
		Prompt    string  `json:"prompt"`
		Text      string  `json:"text,omitempty"`
	}
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	sid, err := resolveSessionID(in.SessionID, req.SessionID)
	if err != nil {
		return nil, err
	}
	prompt, err := validateText(pickFirst(in.Prompt, in.Text), "subsession start")
	if err != nil {
		return nil, err
	}
	res, err := h.deps.SessionOps.StartSession(ctx, sid, prompt)
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	return MarshalJSON(map[string]any{"ok": true, "sessionId": sid, "result": res})
}

func (h *sessionHandler) subWait(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	var in struct {
		SessionID *string `json:"sessionId,omitempty"`
		TimeoutMs *int64  `json:"timeoutMs,omitempty"`
	}
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	sid, err := resolveSessionID(in.SessionID, req.SessionID)
	if err != nil {
		return nil, err
	}
	timeout := sessDefaultWaitTimeout
	if in.TimeoutMs != nil {
		if *in.TimeoutMs <= 0 || *in.TimeoutMs > sessMaxWaitTimeoutMs {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("timeoutMs must be in (0, %d]", sessMaxWaitTimeoutMs))
		}
		timeout = time.Duration(*in.TimeoutMs) * time.Millisecond
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, err := h.deps.SessionOps.WaitSession(waitCtx, sid, timeout)
	if err != nil {
		return nil, MapErr(waitCtx, err)
	}
	return MarshalJSON(map[string]any{"sessionId": sid, "result": res})
}

func (h *sessionHandler) subReport(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	sid, err := resolvePayloadSessionID(req.Payload, req.SessionID)
	if err != nil {
		return nil, err
	}
	rep, err := h.deps.SessionOps.ReportSession(ctx, sid)
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	return MarshalJSON(map[string]any{"sessionId": sid, "report": rep})
}

func (h *sessionHandler) writeCompact(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	ops, err := h.requireOps()
	if err != nil {
		return nil, err
	}
	var in sessRefPayload
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	sid, err := resolveSessionID(in.SessionID, req.SessionID)
	if err != nil {
		return nil, err
	}
	instr := strings.TrimSpace(in.Instructions)
	if len(instr) > sessMaxCompactBytes || strings.ContainsRune(instr, 0) {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid compact instructions")
	}
	res, err := ops.CompactSession(ctx, sid, instr)
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	return MarshalJSON(map[string]any{"ok": true, "sessionId": sid, "result": res})
}

func (h *sessionHandler) writeSteer(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	ops, err := h.requireOps()
	if err != nil {
		return nil, err
	}
	var in struct {
		SessionID *string `json:"sessionId,omitempty"`
		Text      string  `json:"text"`
	}
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	sid, err := resolveSessionID(in.SessionID, req.SessionID)
	if err != nil {
		return nil, err
	}
	text, err := validateText(in.Text, "steer")
	if err != nil {
		return nil, err
	}
	if err := ops.SteerSession(ctx, sid, text); err != nil {
		return nil, MapErr(ctx, err)
	}
	return MarshalJSON(map[string]any{"ok": true, "sessionId": sid})
}

func (h *sessionHandler) writeSend(ctx context.Context, req capgate.Request, forceDraft bool) (json.RawMessage, error) {
	ops, err := h.requireOps()
	if err != nil {
		return nil, err
	}
	var in struct {
		SessionID *string `json:"sessionId,omitempty"`
		Text      string  `json:"text"`
		Draft     bool    `json:"draft,omitempty"`
	}
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	sid, err := resolveSessionID(in.SessionID, req.SessionID)
	if err != nil {
		return nil, err
	}
	text, err := validateText(in.Text, "send")
	if err != nil {
		return nil, err
	}
	if forceDraft || in.Draft {
		if err := ops.DraftSession(ctx, sid, text); err != nil {
			return nil, MapErr(ctx, err)
		}
		return MarshalJSON(map[string]any{"ok": true, "sessionId": sid, "turnId": "", "drafted": true})
	}
	turnID, err := ops.SendSession(ctx, sid, text)
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	return MarshalJSON(map[string]any{"ok": true, "sessionId": sid, "turnId": turnID, "drafted": false})
}

func (h *sessionHandler) writeStop(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	ops, err := h.requireOps()
	if err != nil {
		return nil, err
	}
	sid, err := resolvePayloadSessionID(req.Payload, req.SessionID)
	if err != nil {
		return nil, err
	}
	if err := ops.StopSession(ctx, sid); err != nil {
		return nil, MapErr(ctx, err)
	}
	return MarshalJSON(map[string]any{"ok": true, "sessionId": sid})
}

func sessMarshalLaunchResult(res any) (json.RawMessage, error) {
	if res == nil {
		return MarshalJSON(map[string]any{"ok": true})
	}
	switch v := res.(type) {
	case string:
		return MarshalJSON(map[string]any{"sessionId": v})
	case session.Summary:
		return MarshalJSON(map[string]any{"sessionId": v.ID, "session": v})
	case *session.Summary:
		if v == nil {
			return MarshalJSON(map[string]any{"ok": true})
		}
		return MarshalJSON(map[string]any{"sessionId": v.ID, "session": v})
	}
	raw, err := MarshalJSON(res)
	if err != nil {
		return nil, err
	}
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && trimmed[0] == '{' {
		return raw, nil
	}
	return MarshalJSON(map[string]any{"result": res})
}

func hasCapability(caller capgate.CallerIdentity, capability pluginapi.Capability) bool {
	for _, grant := range caller.Capabilities {
		if grant.Name == capability {
			return true
		}
	}
	return false
}

// SessionStewardFromContext 暴露可信能力路由确认的单会话代管归属，供桌面适配器落盘。
func SessionStewardFromContext(ctx context.Context) string {
	return capgate.StewardPluginFromContext(ctx)
}
