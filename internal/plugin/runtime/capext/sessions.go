// sessions.go 注册并实现 SessionAccess 读写能力（sessions.read / sessions.write）及处理器总装入口。
package capext

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capimpl"
)

const (
	sessDefaultListLimit  = 200
	sessMaxListLimit      = 500
	sessDefaultMsgLimit   = 200
	sessMaxMsgLimit       = 500
	sessMaxTitleRunes     = 256
	sessMaxCompactBytes   = 64 * 1024
	sessMaxUtterancesKept = 12
	sessMaxUtteranceRunes = 800
	sessMaxTotalUttRunes  = 6000
)

type sessionHandler struct {
	deps Deps
}

func registerSessionHandlers(r *capimpl.Router, deps Deps) {
	if r == nil {
		return
	}
	h := &sessionHandler{deps: deps}
	registerAudited(r, deps, pluginapi.CapSessionsRead, h.handleRead)
	registerAudited(r, deps, pluginapi.CapSessionsWrite, h.handleWrite)
	registerAudited(r, deps, pluginapi.CapSessionsSubsession, h.handleSubsession)
	registerAudited(r, deps, pluginapi.CapBgJobsTrack, h.handleBgJobsTrack)
	registerAudited(r, deps, pluginapi.CapWakeupsSchedule, h.handleWakeupsSchedule)
	registerAudited(r, deps, pluginapi.CapDeliverySend, h.handleDeliverySend)
	registerAudited(r, deps, pluginapi.CapParentEnqueue, h.handleParentEnqueue)
	registerAudited(r, deps, pluginapi.CapToolsList, h.handleToolsList)
}

func (h *sessionHandler) requireStore() (*session.Store, error) {
	if h.deps.Store == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "session store is not configured")
	}
	return h.deps.Store, nil
}

func (h *sessionHandler) requireOps() (SessionOps, error) {
	if h.deps.SessionOps == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "session operations are not configured")
	}
	return h.deps.SessionOps, nil
}

func (h *sessionHandler) handleRead(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	if err := capgate.ContextError(ctx); err != nil {
		return nil, err
	}
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "list":
		return h.readList(ctx, req)
	case "get":
		return h.readGet(ctx, req)
	case "messages":
		return h.readMessages(ctx, req)
	case "approval":
		return h.readSessionOp(ctx, req, "approval", func(ops SessionOps, sid string) (any, error) { return ops.PendingApproval(ctx, sid) })
	case "jobs":
		return h.readSessionOp(ctx, req, "jobs", func(ops SessionOps, sid string) (any, error) { return ops.ListJobs(ctx, sid) })
	case "joboutput", "job_output":
		return h.readJobOutput(ctx, req)
	case "scratchdir", "scratch_dir":
		return h.readSessionOp(ctx, req, "scratchDir", func(ops SessionOps, sid string) (any, error) { return ops.ScratchDir(ctx, sid) })
	case "wakeups":
		return h.readSessionOp(ctx, req, "wakeups", func(ops SessionOps, sid string) (any, error) { return ops.ListWakeups(ctx, sid) })
	case "models":
		return h.readGlobalOp(ctx, req, "models", func(ops SessionOps) (any, error) { return ops.ListModels(ctx) })
	case "projects":
		return h.readGlobalOp(ctx, req, "projects", func(ops SessionOps) (any, error) { return ops.ListProjects(ctx) })
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown sessions.read action %q", req.Action))
	}
}

func (h *sessionHandler) readList(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	store, err := h.requireStore()
	if err != nil {
		return nil, err
	}
	var in struct {
		Limit           int    `json:"limit,omitempty"`
		Offset          int    `json:"offset,omitempty"`
		ProjectID       string `json:"projectId,omitempty"`
		ParentID        string `json:"parentId,omitempty"`
		IncludeArchived *bool  `json:"includeArchived,omitempty"`
	}
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	limit, offset, err := clampPage(in.Limit, in.Offset, sessDefaultListLimit, sessMaxListLimit)
	if err != nil {
		return nil, err
	}

	var all []session.Summary
	if pid := strings.TrimSpace(in.ParentID); pid != "" {
		if !IsSafeID(pid) {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid parentId")
		}
		all, err = store.ListChildren(ctx, pid)
	} else {
		all, err = store.List(ctx)
	}
	if err != nil {
		return nil, MapErr(ctx, err)
	}

	projectID := strings.TrimSpace(in.ProjectID)
	hideArchived := in.IncludeArchived != nil && !*in.IncludeArchived
	filtered := make([]session.Summary, 0, len(all))
	for _, s := range all {
		if (hideArchived && s.Archived) || (projectID != "" && s.ProjectID != projectID) {
			continue
		}
		filtered = append(filtered, s)
	}
	total := len(filtered)
	page := slicePage(filtered, offset, limit)
	return MarshalJSON(map[string]any{
		"sessions": page,
		"total":    total,
		"limit":    limit,
		"offset":   offset,
		"hasMore":  offset+len(page) < total,
	})
}

type sessionGetDetail struct {
	session.Summary
	UpdatedAtUnix     int64    `json:"updatedAtUnix,omitempty"`
	UserUtterances    []string `json:"userUtterances,omitempty"`
	ApprovedPlanTitle string   `json:"approvedPlanTitle,omitempty"`
	ApprovedPlanFile  string   `json:"approvedPlanFile,omitempty"`
	IsTopLevel        bool     `json:"isTopLevel"`
}

func (h *sessionHandler) readGet(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	store, err := h.requireStore()
	if err != nil {
		return nil, err
	}
	sid, err := resolvePayloadSessionID(req.Payload, req.SessionID)
	if err != nil {
		return nil, err
	}
	sum, err := store.Get(ctx, sid)
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	detail := sessionGetDetail{
		Summary:    sum,
		IsTopLevel: !sum.IsChild() && !sum.IsSubsession() && sum.SessionKind() == session.SessionKindTop,
	}
	if sum.UpdatedAt > 0 {
		detail.UpdatedAtUnix = sum.UpdatedAt / 1000
	}
	if msgs, mErr := store.Messages(ctx, sid); mErr == nil && len(msgs) > 0 {
		detail.UserUtterances = extractSessionUserUtterances(msgs)
		if plan, ok := workflow.ExtractLastApprovedPlan(msgs); ok {
			detail.ApprovedPlanTitle = strings.TrimSpace(plan.Title)
			detail.ApprovedPlanFile = filepath.ToSlash(strings.TrimSpace(plan.File))
		}
	}
	return MarshalJSON(map[string]any{"session": detail})
}

func (h *sessionHandler) handleToolsList(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	if err := capgate.ContextError(ctx); err != nil {
		return nil, err
	}
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "", "list":
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown tools.list action %q", req.Action))
	}
	var in struct {
		SessionID *string `json:"sessionId,omitempty"`
	}
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	sid := strings.TrimSpace(req.SessionID)
	if in.SessionID != nil {
		sid = strings.TrimSpace(*in.SessionID)
		if sid != "" && !IsSafeID(sid) {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid sessionId")
		}
	}
	if h.deps.ListTools == nil {
		return MarshalJSON(map[string]any{"tools": []ToolMetaSummary{}})
	}
	tools, err := h.deps.ListTools(ctx, sid)
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	if tools == nil {
		tools = []ToolMetaSummary{}
	}
	return MarshalJSON(map[string]any{"tools": tools})
}

func extractSessionUserUtterances(msgs []llm.Message) []string {
	var all []string
	for _, m := range msgs {
		if m.Role != llm.RoleUser || m.Synthetic || m.IsToolResultOnly() {
			continue
		}
		text := strings.TrimSpace(m.SpokenText())
		if text == "" {
			continue
		}
		all = append(all, clipUtteranceRunes(text, sessMaxUtteranceRunes))
	}
	if len(all) > sessMaxUtterancesKept {
		all = all[len(all)-sessMaxUtterancesKept:]
	}
	total := 0
	bounded := make([]string, 0, len(all))
	for i := len(all) - 1; i >= 0; i-- {
		rLen := len([]rune(all[i]))
		if total+rLen > sessMaxTotalUttRunes && len(bounded) > 0 {
			break
		}
		total += rLen
		bounded = append(bounded, all[i])
	}
	for i, j := 0, len(bounded)-1; i < j; i, j = i+1, j-1 {
		bounded[i], bounded[j] = bounded[j], bounded[i]
	}
	return bounded
}

func clipUtteranceRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	if maxRunes <= 1 {
		return "…"
	}
	return strings.TrimSpace(string(r[:maxRunes-1])) + "…"
}

func (h *sessionHandler) readMessages(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	store, err := h.requireStore()
	if err != nil {
		return nil, err
	}
	var in struct {
		SessionID *string `json:"sessionId,omitempty"`
		Limit     int     `json:"limit,omitempty"`
		Offset    int     `json:"offset,omitempty"`
	}
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	sid, err := resolveSessionID(in.SessionID, req.SessionID)
	if err != nil {
		return nil, err
	}
	limit, offset, err := clampPage(in.Limit, in.Offset, sessDefaultMsgLimit, sessMaxMsgLimit)
	if err != nil {
		return nil, err
	}
	// 先校验会话存在性，避免对不存在会话返回假空消息列表。
	if _, err := store.Get(ctx, sid); err != nil {
		return nil, MapErr(ctx, err)
	}
	msgs, err := store.Messages(ctx, sid)
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	total := len(msgs)
	page := slicePage(msgs, offset, limit)
	return MarshalJSON(map[string]any{
		"sessionId": sid,
		"messages":  page,
		"total":     total,
		"limit":     limit,
		"offset":    offset,
		"hasMore":   offset+len(page) < total,
	})
}

func (h *sessionHandler) readSessionOp(
	ctx context.Context,
	req capgate.Request,
	field string,
	call func(SessionOps, string) (any, error),
) (json.RawMessage, error) {
	ops, err := h.requireOps()
	if err != nil {
		return nil, err
	}
	sid, err := resolvePayloadSessionID(req.Payload, req.SessionID)
	if err != nil {
		return nil, err
	}
	val, err := call(ops, sid)
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	return MarshalJSON(map[string]any{"sessionId": sid, field: val})
}

func (h *sessionHandler) readGlobalOp(
	ctx context.Context,
	req capgate.Request,
	field string,
	call func(SessionOps) (any, error),
) (json.RawMessage, error) {
	ops, err := h.requireOps()
	if err != nil {
		return nil, err
	}
	var unused struct{}
	if err := DecodePayload(req.Payload, &unused); err != nil {
		return nil, err
	}
	val, err := call(ops)
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	return MarshalJSON(map[string]any{field: val})
}

func (h *sessionHandler) handleWrite(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	if err := capgate.ContextError(ctx); err != nil {
		return nil, err
	}
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "create":
		return h.writeCreate(ctx, req)
	case "settitle", "set_title":
		return h.writeSetTitle(ctx, req)
	case "archive":
		return h.writeArchive(ctx, req)
	case "delete":
		return h.writeDelete(ctx, req)
	case "compact":
		return h.writeCompact(ctx, req)
	case "stopjob", "stop_job":
		return h.writeStopJob(ctx, req)
	case "cancelwakeup", "cancel_wakeup":
		return h.writeCancelWakeup(ctx, req)
	case "steer":
		return h.writeSteer(ctx, req)
	case "send":
		return h.writeSend(ctx, req, false)
	case "draft":
		return h.writeSend(ctx, req, true)
	case "stop":
		return h.writeStop(ctx, req)
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown sessions.write action %q", req.Action))
	}
}

type sessMutatePayload struct {
	SessionID *string `json:"sessionId,omitempty"`
	Title     string  `json:"title,omitempty"`
	Archived  *bool   `json:"archived,omitempty"`
	Tree      bool    `json:"tree,omitempty"`
}

func (h *sessionHandler) writeCreate(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	store, err := h.requireStore()
	if err != nil {
		return nil, err
	}
	var in struct {
		Title          string `json:"title,omitempty"`
		ProjectID      string `json:"projectId,omitempty"`
		CWD            string `json:"cwd,omitempty"`
		Model          string `json:"model,omitempty"`
		ThinkingEffort string `json:"thinkingEffort,omitempty"`
		PinModel       bool   `json:"pinModel,omitempty"`
	}
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	title := strings.TrimSpace(in.Title)
	if title != "" {
		if err := validateTitle(title); err != nil {
			return nil, err
		}
	}
	sum, err := store.CreateWithOptions(ctx, session.CreateOptions{
		Title:          title,
		TitleEdited:    title != "",
		ProjectID:      strings.TrimSpace(in.ProjectID),
		CWD:            strings.TrimSpace(in.CWD),
		Model:          strings.TrimSpace(in.Model),
		ThinkingEffort: strings.TrimSpace(in.ThinkingEffort),
		PinModel:       in.PinModel,
	})
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	return MarshalJSON(map[string]any{"session": sum})
}

func (h *sessionHandler) writeSetTitle(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	store, err := h.requireStore()
	if err != nil {
		return nil, err
	}
	var in sessMutatePayload
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	sid, err := resolveSessionID(in.SessionID, req.SessionID)
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(in.Title)
	if err := validateTitle(title); err != nil {
		return nil, err
	}
	sum, err := store.Rename(ctx, sid, title)
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	return MarshalJSON(map[string]any{"session": sum})
}

func (h *sessionHandler) writeArchive(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	store, err := h.requireStore()
	if err != nil {
		return nil, err
	}
	var in sessMutatePayload
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	sid, err := resolveSessionID(in.SessionID, req.SessionID)
	if err != nil {
		return nil, err
	}
	archived := in.Archived == nil || *in.Archived
	sum, err := store.SetArchived(ctx, sid, archived)
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	return MarshalJSON(map[string]any{"session": sum})
}

func (h *sessionHandler) writeDelete(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	store, err := h.requireStore()
	if err != nil {
		return nil, err
	}
	var in sessMutatePayload
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	sid, err := resolveSessionID(in.SessionID, req.SessionID)
	if err != nil {
		return nil, err
	}
	if _, err := store.Get(ctx, sid); err != nil {
		return nil, MapErr(ctx, err)
	}
	if in.Tree {
		deletedIDs, dErr := store.DeleteTree(ctx, sid)
		if dErr != nil {
			return nil, MapErr(ctx, dErr)
		}
		return MarshalJSON(map[string]any{"ok": true, "deleted": true, "sessionId": sid, "deletedIds": deletedIDs})
	}
	if err := store.Delete(ctx, sid); err != nil {
		return nil, MapErr(ctx, err)
	}
	return MarshalJSON(map[string]any{"ok": true, "deleted": true, "sessionId": sid})
}
