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
	// DefaultDraftThrottleInterval 是草稿流按 (pluginID, sessionID, turnID, event) 节流合批的默认时间窗口（50ms）。
	DefaultDraftThrottleInterval = 50 * time.Millisecond
	maxDraftChunkBytes           = 48 * 1024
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
	turnID    string
	event     string
}

type obsPendingDraft struct {
	latest pluginapi.SessionEventBody
	timer  obsTimer
}

// ObservationHub 管理跨会话观察订阅并分发 session.event；支持 observe="all" 与 "owned"，
// 草稿快照按最新值覆盖，.delta 草稿按 (plugin, session, turn, event) 保序拼合并在非草稿终态前冲刷。
type ObservationHub struct {
	emit     func(pluginID string, body pluginapi.SessionEventBody)
	interval time.Duration
	clock    obsClock

	mu          sync.Mutex
	closed      bool
	ownerLookup func(ctx context.Context, sessionID string) string
	subs        map[string]obsSubscriber
	pending     map[obsDraftKey]*obsPendingDraft
}

// SetSessionOwnerLookup 绑定可信会话归属插件查询，用于过滤 observe="owned" 订阅者。
func (h *ObservationHub) SetSessionOwnerLookup(fn func(ctx context.Context, sessionID string) string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.ownerLookup = fn
	h.mu.Unlock()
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
	if scope != pluginapi.StewardObserveAll && scope != pluginapi.StewardObserveOwned {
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
	owner := h.resolveSessionOwner(cloned.SessionID)
	if obsIsDraftEvent(cloned) {
		h.publishDraft(cloned, owner)
		return
	}

	h.mu.Lock()
	if h.closed || len(h.subs) == 0 {
		h.mu.Unlock()
		return
	}
	flushed := h.drainSessionDraftsLocked(cloned.SessionID, owner)
	targets := make([]string, 0, len(h.subs))
	for id, sub := range h.subs {
		if obsCanReceive(id, sub, owner) {
			targets = append(targets, id)
		}
	}
	emit := h.emit
	h.mu.Unlock()

	for _, item := range flushed {
		emitDraftChunked(emit, item.pluginID, item.body)
	}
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

func (h *ObservationHub) publishDraft(ev pluginapi.SessionEventBody, owner string) {
	turnID := extractEventTurnID(ev.Payload)
	isDelta := strings.HasSuffix(strings.ToLower(ev.Event), ".delta") && turnID != ""
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || len(h.subs) == 0 {
		return
	}
	for id, sub := range h.subs {
		if !sub.includeDrafts || !obsCanReceive(id, sub, owner) {
			continue
		}
		key := obsDraftKey{pluginID: id, sessionID: ev.SessionID}
		if isDelta {
			key.turnID, key.event = turnID, ev.Event
		}
		if slot, exists := h.pending[key]; exists {
			if isDelta {
				// 增量流式事件（如 draft.assistant.delta）在 50ms 窗口内保序拼合，避免覆盖丢字。
				slot.latest.Draft += ev.Draft
				if len(ev.Payload) > 0 {
					slot.latest.Payload = obsCloneEvent(ev).Payload
				}
			} else {
				slot.latest = obsCloneEvent(ev)
			}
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
	owner := h.resolveSessionOwner(key.sessionID)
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

	if !subOK || !sub.includeDrafts || !obsCanReceive(key.pluginID, sub, owner) || emit == nil {
		return
	}
	emitDraftChunked(emit, key.pluginID, ev)
}

type obsFlushedItem struct {
	pluginID string
	body     pluginapi.SessionEventBody
}

func (h *ObservationHub) drainSessionDraftsLocked(sessionID, owner string) []obsFlushedItem {
	var out []obsFlushedItem
	for k, slot := range h.pending {
		if k.sessionID != sessionID {
			continue
		}
		if slot.timer != nil {
			slot.timer.Stop()
			slot.timer = nil
		}
		delete(h.pending, k)
		if sub, ok := h.subs[k.pluginID]; ok && sub.includeDrafts && obsCanReceive(k.pluginID, sub, owner) {
			out = append(out, obsFlushedItem{pluginID: k.pluginID, body: slot.latest})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].pluginID < out[j].pluginID })
	return out
}

func (h *ObservationHub) resolveSessionOwner(sessionID string) string {
	h.mu.Lock()
	fn := h.ownerLookup
	hasOwned := false
	for _, sub := range h.subs {
		if sub.scope == pluginapi.StewardObserveOwned {
			hasOwned = true
			break
		}
	}
	h.mu.Unlock()
	if !hasOwned || fn == nil || sessionID == "" {
		return ""
	}
	return strings.TrimSpace(fn(context.Background(), sessionID))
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
