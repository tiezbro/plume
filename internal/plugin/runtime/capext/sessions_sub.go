// sessions_sub.go 实现子会话生命周期控制（sessions.subsession 含只读工具清单过滤）与会话压缩、插话、发信/写草稿及停止能力。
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

func (h *sessionHandler) resolveCollabSubsessionOps() CollabSubsessionOps {
	if h.deps.CollabSubsessionOps != nil {
		return h.deps.CollabSubsessionOps
	}
	if h.deps.TaskLedger == nil && h.deps.ListTools == nil {
		return nil
	}
	var listFn func(context.Context, string) ([]pluginapi.SubsessionToolInfo, error)
	if h.deps.ListTools != nil {
		rawList := h.deps.ListTools
		listFn = func(ctx context.Context, sid string) ([]pluginapi.SubsessionToolInfo, error) {
			metas, err := rawList(ctx, sid)
			if err != nil {
				return nil, err
			}
			return ToolMetasToSubsessionTools(metas), nil
		}
	}
	return NewDefaultCollabSubsessionCoordinator(CollabSubsessionConfig{
		Store:          h.deps.Store,
		TaskLedger:     h.deps.TaskLedger,
		SpawnedReports: h.deps.SpawnedReports,
		CollabHub:      h.deps.CollabHub,
		CauseTracker:   h.deps.CauseTracker,
		LetterLedger:   h.deps.LetterLedger,
		SessionOps:     h.deps.SessionOps,
		ListTools:      listFn,
	})
}

func (h *sessionHandler) handleSubsession(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	if err := capgate.ContextError(ctx); err != nil {
		return nil, err
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if err := h.enforceOwnedSubsessionAction(ctx, req, action); err != nil {
		return nil, err
	}
	switch action {
	case "launch", "spawn":
		if h.deps.CollabSubsessionOps != nil {
			return h.collabSubLaunch(ctx, h.deps.CollabSubsessionOps, req)
		}
		if _, err := h.requireOps(); err != nil {
			return nil, err
		}
		return h.subLaunch(ctx, req)
	case "start":
		if h.deps.CollabSubsessionOps != nil {
			return invokeWorktreeOp(ctx, req.Payload, func(c context.Context, in pluginapi.SubsessionStartRequest) (pluginapi.SubsessionStartResponse, error) {
				in.SessionID = pickFirst(in.SessionID, req.SessionID)
				return h.deps.CollabSubsessionOps.Start(c, in)
			})
		}
		if _, err := h.requireOps(); err != nil {
			return nil, err
		}
		return h.subStart(ctx, req)
	case "wait":
		if h.deps.CollabSubsessionOps != nil {
			return invokeWorktreeOp(ctx, req.Payload, func(c context.Context, in pluginapi.SubsessionWaitRequest) (pluginapi.SubsessionWaitResponse, error) {
				if strings.TrimSpace(in.SessionID) == "" && strings.TrimSpace(in.TaskID) == "" {
					in.SessionID = strings.TrimSpace(req.SessionID)
				}
				return h.deps.CollabSubsessionOps.Wait(c, in)
			})
		}
		if _, err := h.requireOps(); err != nil {
			return nil, err
		}
		return h.subWait(ctx, req)
	case "report":
		if h.deps.CollabSubsessionOps != nil {
			return invokeWorktreeOp(ctx, req.Payload, func(c context.Context, in pluginapi.SubsessionReportRequest) (pluginapi.SubsessionReportResponse, error) {
				if strings.TrimSpace(in.SessionID) == "" && strings.TrimSpace(in.TaskID) == "" {
					in.SessionID = strings.TrimSpace(req.SessionID)
				}
				return h.deps.CollabSubsessionOps.Report(c, in)
			})
		}
		if _, err := h.requireOps(); err != nil {
			return nil, err
		}
		return h.subReport(ctx, req)
	case pluginapi.SubsessionActionRegisterTask,
		pluginapi.SubsessionActionUpdateTask,
		pluginapi.SubsessionActionGetTask,
		pluginapi.SubsessionActionListTasks,
		pluginapi.SubsessionActionCancelTask,
		pluginapi.SubsessionActionListTools:
		ops := h.resolveCollabSubsessionOps()
		if ops == nil {
			return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "collab subsession operations are not configured")
		}
		return h.handleCollabSubsessionTaskOrTool(ctx, ops, action, req)
	case SubsessionActionReportBack:
		return h.handleCollabSubsessionReportBack(ctx, req)
	case SubsessionActionOfferPending:
		return h.handleCollabSubsessionOfferPending(ctx, req)
	case SubsessionActionOfferResolved:
		return h.handleCollabSubsessionOfferResolved(ctx, req)
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown sessions.subsession action %q", req.Action))
	}
}

func (h *sessionHandler) collabSubLaunch(ctx context.Context, ops CollabSubsessionOps, req capgate.Request) (json.RawMessage, error) {
	var in pluginapi.SubsessionLaunchRequest
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	var scopeErr error
	ctx, in, scopeErr = prepareScopedLaunch(ctx, req.Caller, in)
	if scopeErr != nil {
		return nil, scopeErr
	}
	if strings.TrimSpace(in.Steward) != "" {
		if req.Caller.Manage != pluginapi.StewardManageSessions || !hasCapability(req.Caller, pluginapi.CapSessionManage) {
			return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "session stewardship requires session.manage and manage=sessions")
		}
		ctx = capgate.WithStewardPlugin(ctx, req.Caller.PluginID)
		in.Steward = req.Caller.PluginID
	}
	res, err := ops.Launch(ctx, in)
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	return MarshalJSON(res)
}

func (h *sessionHandler) handleCollabSubsessionTaskOrTool(
	ctx context.Context,
	ops CollabSubsessionOps,
	action string,
	req capgate.Request,
) (json.RawMessage, error) {
	switch action {
	case pluginapi.SubsessionActionRegisterTask:
		return invokeWorktreeOp(ctx, req.Payload, func(c context.Context, in pluginapi.SubsessionRegisterTaskRequest) (pluginapi.SubsessionRegisterTaskResponse, error) {
			if strings.TrimSpace(in.Task.Owner) == "" && strings.TrimSpace(req.Caller.PluginID) != "" {
				in.Task.Owner = strings.TrimSpace(req.Caller.PluginID)
			}
			return ops.RegisterTask(WithCollabCallerPlugin(c, req.Caller.PluginID), in)
		})
	case pluginapi.SubsessionActionUpdateTask:
		return invokeWorktreeOp(ctx, req.Payload, ops.UpdateTask)
	case pluginapi.SubsessionActionGetTask:
		return invokeWorktreeOp(ctx, req.Payload, ops.GetTask)
	case pluginapi.SubsessionActionListTasks:
		return invokeWorktreeOp(ctx, req.Payload, func(c context.Context, in pluginapi.SubsessionListTasksRequest) (pluginapi.SubsessionListTasksResponse, error) {
			if !in.IncludeAll && strings.TrimSpace(in.ParentSessionID) == "" {
				in.ParentSessionID = strings.TrimSpace(req.SessionID)
			}
			return ops.ListTasks(c, in)
		})
	case pluginapi.SubsessionActionCancelTask:
		return invokeWorktreeOp(ctx, req.Payload, func(c context.Context, in pluginapi.SubsessionCancelTaskRequest) (pluginapi.SubsessionCancelTaskResponse, error) {
			if in.CancelAll && strings.TrimSpace(in.ParentSessionID) == "" {
				in.ParentSessionID = strings.TrimSpace(req.SessionID)
			}
			return ops.CancelTask(WithCollabCallerPlugin(c, req.Caller.PluginID), in)
		})
	case pluginapi.SubsessionActionListTools:
		return invokeWorktreeOp(ctx, req.Payload, func(c context.Context, in pluginapi.SubsessionListToolsRequest) (pluginapi.SubsessionListToolsResponse, error) {
			in.SessionID = pickFirst(in.SessionID, req.SessionID)
			return ops.ListTools(c, in)
		})
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown sessions.subsession action %q", action))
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

type collabCallerPluginCtxKey struct{}

// WithCollabCallerPlugin 将可信能力路由鉴权后的调用方插件 ID 写入上下文，用于协作任务跨插件归属隔离。
func WithCollabCallerPlugin(ctx context.Context, pluginID string) context.Context {
	id := strings.TrimSpace(pluginID)
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, collabCallerPluginCtxKey{}, id)
}

func collabCallerPluginFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(collabCallerPluginCtxKey{}).(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

// ListTools 按只读硬收紧（ReadOnly 始终优先于 Allowlist）与黑白名单过滤会话可用工具清单。
func (c *DefaultCollabSubsessionCoordinator) ListTools(
	ctx context.Context,
	req pluginapi.SubsessionListToolsRequest,
) (pluginapi.SubsessionListToolsResponse, error) {
	sid := strings.TrimSpace(req.SessionID)
	if sid != "" && !IsSafeID(sid) {
		return pluginapi.SubsessionListToolsResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid sessionId")
	}
	if c == nil || c.cfg.ListTools == nil {
		return pluginapi.SubsessionListToolsResponse{Tools: []pluginapi.SubsessionToolInfo{}}, nil
	}
	all, err := c.cfg.ListTools(ctx, sid)
	if err != nil {
		return pluginapi.SubsessionListToolsResponse{}, MapErr(ctx, err)
	}
	allow := makeToolNameSet(req.Allowlist)
	deny := makeToolNameSet(req.Denylist)
	filtered := make([]pluginapi.SubsessionToolInfo, 0, len(all))
	for _, tool := range all {
		if !req.IncludeMCP && isMCPTool(tool) {
			continue
		}
		if req.ReadOnly && !isToolSafeReadOnly(tool) {
			continue
		}
		if len(allow) > 0 && !matchesToolSet(tool.Name, allow) {
			continue
		}
		if len(deny) > 0 && matchesToolSet(tool.Name, deny) {
			continue
		}
		filtered = append(filtered, tool)
	}
	return pluginapi.SubsessionListToolsResponse{Tools: filtered}, nil
}

// ToolMetasToSubsessionTools 将宿主通用工具元数据列表转换为带读写/变更分类的 SubsessionToolInfo 列表。
func ToolMetasToSubsessionTools(metas []ToolMetaSummary) []pluginapi.SubsessionToolInfo {
	out := make([]pluginapi.SubsessionToolInfo, 0, len(metas))
	for _, m := range metas {
		mut := isWriteOrExecToolName(m.Name, m.Category)
		ro := !mut && isKnownReadOnlyToolName(m.Name)
		out = append(out, pluginapi.SubsessionToolInfo{
			Name: m.Name, Source: m.Kind, PluginID: m.Plugin,
			Category: m.Category, ReadOnly: ro, Mutating: mut,
		})
	}
	return out
}

var writeOrExecToolNames = map[string]bool{
	"write": true, "write_file": true, "edit": true, "edit_file": true, "multi_edit": true,
	"patch": true, "apply_patch": true, "bash": true, "bash_output": true, "shell": true,
	"exec": true, "run_command": true, "terminal": true, "delete": true, "delete_file": true,
	"rm": true, "remove": true, "remove_file": true, "mkdir": true, "mv": true, "move": true,
	"rename": true, "cp": true, "copy": true, "todo_write": true, "ask_user": true,
	"submit_plan": true, "learn": true, "schedule_wakeup": true, "cron_create": true,
	"cron_delete": true, "monitor": true, "mcp_call": true, "spawn_session": true,
	"hand_off_to_session": true, "archive_session": true, "task": true, "stop_subagent": true,
	"dispatch_task": true, "control_main": true, "send_to_session": true,
}

var writeOrExecToolPrefixes = []string{
	"write_", "edit_", "delete_", "remove_", "create_", "update_", "set_", "put_", "post_",
	"patch_", "exec_", "run_", "bash_", "shell_", "kill_", "stop_", "cancel_", "send_",
	"dispatch_", "spawn_", "archive_", "git_commit", "git_push", "git_reset", "git_merge",
}

var knownReadOnlyToolNames = map[string]bool{
	"read": true, "read_file": true, "glob": true, "grep": true, "ls": true, "list_dir": true,
	"recall": true, "symbol": true, "lsp": true, "web_search": true, "web_fetch": true,
	"skill": true, "mcp_search": true, "cron_list": true, "native_ui_help": true,
	"read_main_chat": true, "yield": true, "list_sessions": true, "read_session": true,
}

func localToolName(name string) string {
	low := strings.ToLower(strings.TrimSpace(name))
	if _, after, ok := strings.Cut(low, "/"); ok && after != "" {
		low = after
	}
	if strings.HasPrefix(low, "mcp__") {
		if idx := strings.LastIndex(low, "__"); idx >= 0 && idx+2 < len(low) {
			low = low[idx+2:]
		}
	}
	return low
}

func isWriteOrExecToolName(name, category string) bool {
	loc := localToolName(name)
	if writeOrExecToolNames[loc] {
		return true
	}
	for _, pref := range writeOrExecToolPrefixes {
		if strings.HasPrefix(loc, pref) {
			return true
		}
	}
	cat := strings.ToLower(strings.TrimSpace(category))
	return cat == "write" || cat == "exec" || cat == "shell" || cat == "mutating" || cat == "mutation"
}

func isKnownReadOnlyToolName(name string) bool {
	return knownReadOnlyToolNames[localToolName(name)]
}

func isToolSafeReadOnly(t pluginapi.SubsessionToolInfo) bool {
	if t.Mutating || isWriteOrExecToolName(t.Name, t.Category) {
		return false
	}
	// 只读角色采取默认拒绝策略：必须显式声明 ReadOnly 或命中已知只读工具集合。
	return t.ReadOnly || isKnownReadOnlyToolName(t.Name)
}

func isMCPTool(t pluginapi.SubsessionToolInfo) bool {
	return strings.EqualFold(strings.TrimSpace(t.Source), "mcp") ||
		strings.HasPrefix(strings.ToLower(strings.TrimSpace(t.Name)), "mcp__")
}

func makeToolNameSet(names []string) map[string]bool {
	if len(names) == 0 {
		return nil
	}
	out := make(map[string]bool, len(names))
	for _, n := range names {
		if s := strings.ToLower(strings.TrimSpace(n)); s != "" {
			out[s] = true
		}
	}
	return out
}

func matchesToolSet(name string, set map[string]bool) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	return set[low] || set[localToolName(low)]
}
