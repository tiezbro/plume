// steward_ops.go 实现 Steward 独占代管能力（session.manage）、跨会话观察分发中心 ObservationHub、只读脱敏 engine.list 能力与统一审计日志包装。
package capext

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capimpl"
)

type stewardHandler struct {
	ops StewardOps
}

func registerStewardHandlers(r *capimpl.Router, deps Deps) {
	if r == nil {
		return
	}
	h := &stewardHandler{ops: deps.StewardOps}
	registerAudited(r, deps, pluginapi.CapSessionManage, h.handleManage)
}

func registerEngineListHandler(r *capimpl.Router, deps Deps) {
	if r == nil {
		return
	}
	registerAudited(r, deps, CapEngineList, func(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
		return handleEngineList(ctx, deps, req)
	})
}

func registerAudited(r *capimpl.Router, deps Deps, cap pluginapi.Capability, h capgate.Handler) {
	if r == nil {
		return
	}
	if deps.AuditLog == nil {
		r.RegisterExtra(cap, h)
		return
	}
	r.RegisterExtra(cap, wrapAudit(r, deps, cap, h))
}

func wrapAudit(r *capimpl.Router, deps Deps, cap pluginapi.Capability, h capgate.Handler) capgate.Handler {
	return func(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
		res, err := h(ctx, req)
		turnID := strings.TrimSpace(req.CallID)
		sessionID := strings.TrimSpace(req.SessionID)
		if tc, ok := r.LookupCall(req.CallID); ok && tc != nil {
			if strings.TrimSpace(tc.TurnID) != "" {
				turnID = strings.TrimSpace(tc.TurnID)
			}
			if strings.TrimSpace(tc.SessionID) != "" {
				sessionID = strings.TrimSpace(tc.SessionID)
			}
		}
		rootSessionID := sessionID
		if sessionID != "" && deps.Store != nil {
			if resolved, rerr := deps.Store.RootSessionID(ctx, sessionID); rerr == nil && strings.TrimSpace(resolved) != "" {
				rootSessionID = strings.TrimSpace(resolved)
			}
		}
		entry := AuditEntry{
			PluginID:      sanitizeAuditField(req.Caller.PluginID),
			Capability:    string(cap),
			Action:        sanitizeAuditField(req.Action),
			TurnID:        sanitizeAuditField(turnID),
			SessionID:     sanitizeAuditField(sessionID),
			RootSessionID: sanitizeAuditField(rootSessionID),
			OK:            err == nil,
		}
		if err != nil {
			var perr *pluginapi.Error
			if errors.As(err, &perr) && perr != nil {
				entry.ErrorCode = string(perr.Code)
				entry.ErrorSummary = sanitizeEngineText(perr.Message)
			} else {
				entry.ErrorSummary = sanitizeEngineText(err.Error())
			}
		}
		deps.AuditLog(entry)
		return res, err
	}
}

func handleEngineList(ctx context.Context, deps Deps, req capgate.Request) (json.RawMessage, error) {
	if err := capgate.ContextError(ctx); err != nil {
		return nil, err
	}
	pluginID := strings.TrimSpace(req.Caller.PluginID)
	if !IsSafeID(pluginID) {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "engine.list requires valid caller pluginId")
	}
	if !hasCapGrant(req.Caller.Capabilities, CapEngineList) {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, `capability "engine.list" is not granted`)
	}
	if a := strings.ToLower(strings.TrimSpace(req.Action)); a != "" && a != "list" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown engine.list action %q", req.Action))
	}
	var in struct {
		IncludeModels *bool  `json:"includeModels,omitempty"`
		AgentID       string `json:"agentId,omitempty"`
	}
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	filterAgentID := strings.TrimSpace(in.AgentID)
	if len(filterAgentID) > 128 || strings.ContainsRune(filterAgentID, 0) {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid engine.list agentId")
	}
	if deps.Agents == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "engine registry is not configured")
	}
	includeModels := in.IncludeModels == nil || *in.IncludeModels
	agents := deps.Agents.ListAgents()
	items := make([]EngineListItem, 0, len(agents))
	for _, a := range agents {
		if filterAgentID != "" && a.ID != filterAgentID {
			continue
		}
		cachedModels := deps.Agents.CachedModelsForAgent(a.ID)
		modelCount := max(a.ModelCount, len(cachedModels))
		var summaries []EngineModelSummary
		if includeModels && len(cachedModels) > 0 {
			summaries = make([]EngineModelSummary, 0, len(cachedModels))
			for _, m := range cachedModels {
				summaries = append(summaries, EngineModelSummary{
					ModelID:          strings.TrimSpace(m.Model.ModelID),
					Name:             sanitizeEngineText(m.Model.Name),
					ContextWindow:    m.Model.ContextWindow,
					MaxOutputTokens:  m.Model.MaxOutputTokens,
					SupportsThinking: m.Model.SupportsThinking,
					SupportsImages:   m.Model.SupportsImages,
					SupportsTools:    m.Model.SupportsTools,
				})
			}
		}
		items = append(items, EngineListItem{
			ID:           a.ID,
			PluginID:     a.PluginID,
			EngineID:     a.EngineID,
			Builtin:      a.Builtin,
			DisplayName:  sanitizeEngineText(a.DisplayName),
			Description:  sanitizeEngineText(a.Description),
			Icon:         sanitizeEngineText(a.Icon),
			ModelMode:    a.ModelMode,
			Capabilities: a.Capabilities,
			NativeTools:  slices.Clone(a.NativeTools),
			Status:       string(a.Status),
			ModelCount:   modelCount,
			Models:       summaries,
			ErrorSummary: sanitizeEngineText(a.LastError),
		})
	}
	return MarshalJSON(map[string]any{"agents": items, "total": len(items)})
}

func hasCapGrant(grants []pluginapi.CapabilityGrant, want pluginapi.Capability) bool {
	for _, g := range grants {
		if g.Name == want {
			return true
		}
	}
	return false
}

func (h *stewardHandler) handleManage(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	if err := capgate.ContextError(ctx); err != nil {
		return nil, err
	}
	// 双重安全门禁：即使绕过上层 capgate 直调 Router，也强制复核 manage=sessions 与实时 StewardActive。
	if req.Caller.Manage != pluginapi.StewardManageSessions || !req.Caller.StewardActive {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "session.manage requires active steward with manage=sessions scope")
	}
	pluginID := strings.TrimSpace(req.Caller.PluginID)
	if !IsSafeID(pluginID) {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "session.manage requires valid caller pluginId")
	}
	if h.ops == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "steward operations are not configured")
	}

	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "post":
		return h.handlePost(ctx, pluginID, req)
	case "respond":
		return h.handleRespond(ctx, pluginID, req)
	case "answer":
		return h.handleAnswer(ctx, pluginID, req)
	case "stop":
		return h.handleStop(ctx, pluginID, req)
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown session.manage action %q", req.Action))
	}
}

func (h *stewardHandler) handlePost(ctx context.Context, pluginID string, req capgate.Request) (json.RawMessage, error) {
	var in struct {
		SessionID *string `json:"sessionId,omitempty"`
		Text      string  `json:"text"`
		// SourceNotice 刻意解析但永不采信，防止插件隐藏或篡改宿主强制标注的未核实转话来源。
		SourceNotice string `json:"sourceNotice,omitempty"`
	}
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	sid, err := resolveSessionID(in.SessionID, req.SessionID)
	if err != nil {
		return nil, err
	}
	text, err := validateText(in.Text, "steward post")
	if err != nil {
		return nil, err
	}
	sourceNotice := stewardRelayNotice(pluginID)
	res, err := h.ops.PostMessage(ctx, pluginID, sid, text, sourceNotice)
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	return MarshalJSON(map[string]any{
		"ok":           true,
		"sessionId":    sid,
		"sourceNotice": sourceNotice,
		"result":       res,
	})
}

func (h *stewardHandler) handleRespond(ctx context.Context, pluginID string, req capgate.Request) (json.RawMessage, error) {
	var in struct {
		SessionID  *string `json:"sessionId,omitempty"`
		ApprovalID string  `json:"approvalId"`
		Decision   string  `json:"decision"`
	}
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	sid, err := resolveSessionID(in.SessionID, req.SessionID)
	if err != nil {
		return nil, err
	}
	approvalID := strings.TrimSpace(in.ApprovalID)
	if !IsSafeID(approvalID) {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "approvalId is required")
	}
	decision, err := stewardNormalizeDecision(in.Decision)
	if err != nil {
		return nil, err
	}
	if err := h.ops.RespondApproval(ctx, pluginID, sid, approvalID, decision); err != nil {
		return nil, MapErr(ctx, err)
	}
	return MarshalJSON(map[string]any{
		"ok":         true,
		"sessionId":  sid,
		"approvalId": approvalID,
		"decision":   decision,
	})
}

func (h *stewardHandler) handleAnswer(ctx context.Context, pluginID string, req capgate.Request) (json.RawMessage, error) {
	var in struct {
		SessionID *string         `json:"sessionId,omitempty"`
		RequestID string          `json:"requestId"`
		Answer    json.RawMessage `json:"answer"`
	}
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	sid, err := resolveSessionID(in.SessionID, req.SessionID)
	if err != nil {
		return nil, err
	}
	requestID := strings.TrimSpace(in.RequestID)
	if !IsSafeID(requestID) {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "requestId is required")
	}
	answer := bytes.TrimSpace(in.Answer)
	if len(answer) == 0 || !json.Valid(answer) {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "answer must be valid JSON")
	}
	cp := make(json.RawMessage, len(answer))
	copy(cp, answer)
	if err := h.ops.AnswerHuman(ctx, pluginID, sid, requestID, cp); err != nil {
		return nil, MapErr(ctx, err)
	}
	return MarshalJSON(map[string]any{
		"ok":        true,
		"sessionId": sid,
		"requestId": requestID,
	})
}

func (h *stewardHandler) handleStop(ctx context.Context, pluginID string, req capgate.Request) (json.RawMessage, error) {
	sid, err := resolvePayloadSessionID(req.Payload, req.SessionID)
	if err != nil {
		return nil, err
	}
	if err := h.ops.StopSession(ctx, pluginID, sid); err != nil {
		return nil, MapErr(ctx, err)
	}
	return MarshalJSON(map[string]any{"ok": true, "sessionId": sid})
}

func stewardRelayNotice(pluginID string) string {
	return "由「" + pluginID + "」代管转话（来源未经本机用户核实）"
}

func stewardNormalizeDecision(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "decision is required")
	case "once", "allow_once":
		return "once", nil
	case "reject", "deny":
		return "reject", nil
	default:
		// 硬拦截 always_allow / always 及任何非 once/reject 决策，杜绝 Steward 授予「以后不再问」。
		return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "steward cannot grant always_allow")
	}
}

const (
	// DefaultDraftThrottleInterval 是草稿流按 (pluginID, sessionID) 节流合批的默认时间窗口（50ms）。
	DefaultDraftThrottleInterval = 50 * time.Millisecond
)

type obsTimer interface {
	Stop() bool
}

type obsClock interface {
	AfterFunc(d time.Duration, fn func()) obsTimer
}

type realObsClock struct{}

func (realObsClock) AfterFunc(d time.Duration, fn func()) obsTimer {
	return time.AfterFunc(d, fn)
}

type obsSubscriber struct {
	scope         pluginapi.StewardObserveScope
	includeDrafts bool
}

type obsDraftKey struct {
	pluginID  string
	sessionID string
}

type obsPendingDraft struct {
	latest pluginapi.SessionEventBody
	timer  obsTimer
}

// ObservationHub 管理跨会话观察订阅并分发 session.event；草稿流按每 (pluginID, sessionID) 50ms 节流合批且仅保留最新快照。
type ObservationHub struct {
	emit     func(pluginID string, body pluginapi.SessionEventBody)
	interval time.Duration
	clock    obsClock

	mu      sync.Mutex
	closed  bool
	subs    map[string]obsSubscriber
	pending map[obsDraftKey]*obsPendingDraft
}

// NewObservationHub 构造带默认 50ms 草稿节流合批能力的跨会话观察分发中心。
// emit 必须按目标 pluginID 执行单插件定向投递，严禁在回调内再次向全部插件广播（否则会导致多订阅者重复收件）。
func NewObservationHub(emit func(pluginID string, body pluginapi.SessionEventBody)) *ObservationHub {
	return newObservationHubWithClock(emit, DefaultDraftThrottleInterval, realObsClock{})
}

func newObservationHubWithClock(
	emit func(pluginID string, body pluginapi.SessionEventBody),
	interval time.Duration,
	clock obsClock,
) *ObservationHub {
	if interval <= 0 {
		interval = DefaultDraftThrottleInterval
	}
	if clock == nil {
		clock = realObsClock{}
	}
	return &ObservationHub{
		emit:     emit,
		interval: interval,
		clock:    clock,
		subs:     make(map[string]obsSubscriber),
		pending:  make(map[obsDraftKey]*obsPendingDraft),
	}
}

// Subscribe 注册或更新插件的跨会话观察订阅；非 observe="all" 作用域将自动撤销订阅并清理待发草稿定时器。
func (h *ObservationHub) Subscribe(pluginID string, scope pluginapi.StewardObserveScope, includeDrafts bool) {
	if h == nil {
		return
	}
	id := strings.TrimSpace(pluginID)
	if id == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	if scope != pluginapi.StewardObserveAll {
		delete(h.subs, id)
		h.cancelPluginDraftsLocked(id)
		return
	}
	h.subs[id] = obsSubscriber{
		scope:         scope,
		includeDrafts: includeDrafts,
	}
	if !includeDrafts {
		h.cancelPluginDraftsLocked(id)
	}
}

// Unsubscribe 取消指定插件的观察订阅，并立即停止与清理该插件名下全部待发草稿节流定时器。
func (h *ObservationHub) Unsubscribe(pluginID string) {
	if h == nil {
		return
	}
	id := strings.TrimSpace(pluginID)
	if id == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.subs, id)
	h.cancelPluginDraftsLocked(id)
}

// Publish 向所有符合条件的观察订阅者投递会话事件。
// 普通事件立即同步投递；草稿流（Event 为 "draft" 或 "draft.*"）仅投递给 includeDrafts=true 的订阅者，
// 并按 (pluginID, sessionID) 在 50ms 窗口内仅保留最新快照合批投递。
func (h *ObservationHub) Publish(ev pluginapi.SessionEventBody) {
	if h == nil || h.emit == nil {
		return
	}
	ev.Event = strings.TrimSpace(ev.Event)
	ev.SessionID = strings.TrimSpace(ev.SessionID)
	if ev.Event == "" || ev.SessionID == "" {
		return
	}
	cloned := obsCloneEvent(ev)
	if obsIsDraftEvent(cloned) {
		h.publishDraft(cloned)
		return
	}

	h.mu.Lock()
	if h.closed || len(h.subs) == 0 {
		h.mu.Unlock()
		return
	}
	targets := make([]string, 0, len(h.subs))
	for id, sub := range h.subs {
		if sub.scope == pluginapi.StewardObserveAll {
			targets = append(targets, id)
		}
	}
	emit := h.emit
	h.mu.Unlock()

	sort.Strings(targets)
	for _, id := range targets {
		emit(id, obsCloneEvent(cloned))
	}
}

// Close 关闭分发中心，停止并回收全部节流定时器与订阅状态，之后所有操作均为安全 no-op。
func (h *ObservationHub) Close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.closed = true
	for k, slot := range h.pending {
		if slot.timer != nil {
			slot.timer.Stop()
			slot.timer = nil
		}
		delete(h.pending, k)
	}
	clear(h.subs)
	h.mu.Unlock()
}

func (h *ObservationHub) publishDraft(ev pluginapi.SessionEventBody) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || len(h.subs) == 0 {
		return
	}
	for id, sub := range h.subs {
		if sub.scope != pluginapi.StewardObserveAll || !sub.includeDrafts {
			continue
		}
		key := obsDraftKey{pluginID: id, sessionID: ev.SessionID}
		if slot, exists := h.pending[key]; exists {
			// 在当前 50ms 窗口内仅覆盖最新快照，不重建定时器也不积压额外协程。
			slot.latest = obsCloneEvent(ev)
			continue
		}
		slot := &obsPendingDraft{latest: obsCloneEvent(ev)}
		h.pending[key] = slot
		slot.timer = h.clock.AfterFunc(h.interval, func() {
			h.flushDraft(key, slot)
		})
	}
}

func (h *ObservationHub) flushDraft(key obsDraftKey, slot *obsPendingDraft) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	cur, ok := h.pending[key]
	if !ok || cur != slot {
		h.mu.Unlock()
		return
	}
	sub, subOK := h.subs[key.pluginID]
	delete(h.pending, key)
	emit := h.emit
	ev := cur.latest
	h.mu.Unlock()

	if !subOK || sub.scope != pluginapi.StewardObserveAll || !sub.includeDrafts || emit == nil {
		return
	}
	emit(key.pluginID, ev)
}

func (h *ObservationHub) cancelPluginDraftsLocked(pluginID string) {
	for k, slot := range h.pending {
		if k.pluginID != pluginID {
			continue
		}
		if slot.timer != nil {
			slot.timer.Stop()
			slot.timer = nil
		}
		delete(h.pending, k)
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
