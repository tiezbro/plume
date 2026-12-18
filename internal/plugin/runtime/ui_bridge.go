// ui_bridge.go 桥接桌面壳层与插件运行时的零 IPC 工具行规则同步、HostAction 转换、供应商变更通知与跨会话观察投递。
package pluginruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	pluginhost "plume/internal/plugin/host"
	"plume/internal/ui/engines/pluginsurface"
)

type surfaceSlotKey struct{ pluginID, surfaceID string }

type uiBridgeCallbacks struct {
	toolLines               manifestRuleSyncer[uischema.ToolLineRule]
	skins                   manifestRuleSyncer[uischema.SkinManifest]
	replyTransforms         manifestRuleSyncer[uischema.ReplyTransformRule]
	mountedSlotKinds        map[surfaceSlotKey]pluginapi.UISlotKind
	onProvidersChanged      func(pluginID string)
	onEngineCommandsChanged func(pluginID string)
}

// InvokeUIRPC 将视图或静态命令发起的远端调用转发至目标插件后端。
func (rt *Runtime) InvokeUIRPC(ctx context.Context, pluginID, instanceGeneration string, mountSeq uint64, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
	if rt == nil || rt.host == nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "plugin runtime unavailable")
	}
	return rt.host.InvokeUIRPC(ctx, pluginID, instanceGeneration, mountSeq, req)
}

// MountUI 通知目标插件挂载 HTML 或原生视图槽位，返回初始响应与实际挂载成功实例的 instanceGenTag。
func (rt *Runtime) MountUI(ctx context.Context, pluginID string, req pluginapi.UIMountRequest) (json.RawMessage, string, error) {
	if rt == nil || rt.host == nil {
		return nil, "", pluginapi.NewError(pluginapi.CodeNotFound, "plugin runtime unavailable")
	}
	raw, gen, err := rt.host.MountUI(ctx, pluginID, req)
	if err == nil {
		rt.recordMountedSurfaceSlot(pluginID, req.SurfaceID, req.Kind)
	}
	return raw, gen, err
}

// InstanceGeneration 返回指定插件当前活跃运行实例的唯一实例代际标签（未运行或不存在时返回 "", false）。
func (rt *Runtime) InstanceGeneration(pluginID string) (string, bool) {
	if rt == nil || rt.host == nil {
		return "", false
	}
	return rt.host.InstanceGeneration(strings.TrimSpace(pluginID))
}

// UnmountUI 通知目标插件卸载指定实例代际的视图槽位。
func (rt *Runtime) UnmountUI(ctx context.Context, pluginID, instanceGeneration string, body pluginapi.UIUnmountBody) error {
	if rt == nil || rt.host == nil {
		return pluginapi.NewError(pluginapi.CodeNotFound, "plugin runtime unavailable")
	}
	return rt.host.UnmountUI(ctx, pluginID, instanceGeneration, body)
}

// StagedUIAssets 返回目标插件经校验的不可变 UI 静态资源暂存目录与清单摘要。
func (rt *Runtime) StagedUIAssets(pluginID string) (dir, generation string, assets []pluginapi.AssetDigest, ok bool) {
	if rt == nil || rt.host == nil {
		return "", "", nil, false
	}
	return rt.host.StagedUIAssets(pluginID)
}

// OnAction 异步在后台核对实例代际、表面与会话作用域并派发原生轻槽位 UI 动作，绝不在主 UI 线程阻塞等待 IPC。
func (rt *Runtime) OnAction(owner, generation, surfaceID, sessionID string, event uischema.ActionEvent) error {
	if rt == nil || rt.host == nil {
		return pluginapi.NewError(pluginapi.CodeNotFound, "plugin runtime unavailable")
	}
	parent := rt.workerBaseCtx()
	go func() {
		ctx, cancel := context.WithTimeout(parent, 5*time.Second)
		defer cancel()
		err := rt.host.DispatchActionForGeneration(ctx, owner, generation, surfaceID, sessionID, event)
		if err != nil {
			rt.reportError("action", err)
		}
		rt.notifyActionResult(owner, generation, surfaceID, sessionID, event.DocumentID, event.Revision, err == nil)
	}()
	return nil
}

func (rt *Runtime) deliverSnapshot(docs []pluginhost.PublishedDocument) {
	rt.mu.RLock()
	setter := rt.setSurfaces
	rt.mu.RUnlock()
	if setter == nil {
		return
	}
	if len(docs) == 0 {
		setter(nil)
		return
	}
	surfaces := make([]pluginsurface.Surface, len(docs))
	for i, d := range docs {
		surfaces[i] = pluginsurface.Surface{
			Owner:      d.PluginID,
			OwnerName:  d.DisplayName,
			Generation: d.Generation,
			SurfaceID:  d.SurfaceID,
			SlotID:     d.SlotID,
			SessionID:  d.SessionID,
			Revision:   d.Revision,
			Document:   d.Document,
		}
	}
	setter(surfaces)
}

func (rt *Runtime) verifyHostActionGesture(ctx context.Context, pluginID string, req pluginapi.UIHostActionRequest, act uischema.HostAction) error {
	rt.mu.RLock()
	verifier := rt.hostActionGestureVerifier
	rt.mu.RUnlock()
	if verifier == nil {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("host action %q gesture verifier not configured", act.Kind))
	}
	generation := pluginhost.HostActionGeneration(ctx)
	surfaceID := strings.TrimSpace(req.SurfaceID)
	token := strings.TrimSpace(act.GestureToken)
	if token == "" || !verifier(pluginID, generation, surfaceID, string(act.Kind), strings.TrimSpace(act.Target), token) {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("host action %q gesture verification failed", act.Kind))
	}
	return nil
}

// AttachToolLineRules 绑定零 IPC 工具行摘要规则同步目标（通常接入 pluginsurface.State.SetToolLineRules）。
// 传入非 nil 回调时立即同步一次当前已验证目录的全部 tool_line 规则。
func (rt *Runtime) AttachToolLineRules(fn func(owner string, rules []uischema.ToolLineRule)) {
	attachManifestRules(rt, &rt.uiBridge.toolLines, fn, rt.extractToolLineRules)
}

// SetHostActionBridge 以 uischema.HostAction 契约桥接外部插件 ui.host_action 请求，执行严格解码与校验后转发至桌面壳层。
func (rt *Runtime) SetHostActionBridge(fn func(ctx context.Context, pluginID string, act uischema.HostAction) (json.RawMessage, error)) {
	if rt == nil {
		return
	}
	if fn == nil {
		rt.SetHostActionCallback(nil)
		return
	}
	rt.SetHostActionCallback(func(ctx context.Context, pluginID string, req pluginapi.UIHostActionRequest) (json.RawMessage, error) {
		act, err := decodeHostActionRequest(req)
		if err != nil {
			return nil, err
		}
		if act.Kind == uischema.HostActionSend {
			if err := rt.verifySendHostActionSlot(pluginID, req.SurfaceID); err != nil {
				return nil, err
			}
		}
		if act.RequiresGesture() {
			if err := rt.verifyHostActionGesture(ctx, pluginID, req, act); err != nil {
				return nil, err
			}
		}
		return fn(ctx, pluginID, act)
	})
}

// SetProvidersChangedCallback 绑定外部插件供应商源注册、注销或推送 provider.changed 通知后的宿主刷新回调。
func (rt *Runtime) SetProvidersChangedCallback(fn func(pluginID string)) {
	if rt == nil {
		return
	}
	rt.mu.Lock()
	rt.uiBridge.onProvidersChanged = fn
	rt.mu.Unlock()
}

// SetEngineCommandsChangedCallback 绑定外部引擎按工作目录斜杠命令缓存就绪后的轻量刷新回调。
func (rt *Runtime) SetEngineCommandsChangedCallback(fn func(pluginID string)) {
	if rt == nil {
		return
	}
	rt.mu.Lock()
	rt.uiBridge.onEngineCommandsChanged = fn
	rt.mu.Unlock()
}

// SessionLifecyclePayload 是宿主转发会话与回合生命周期事件给 observe="all" 就绪插件的结构化 JSON 载荷。
// 保留 Text 字段以兼容既往按 {"text":...} 读取终态文案的观察者插件。
type SessionLifecyclePayload struct {
	Outcome     string `json:"outcome,omitempty"`
	Text        string `json:"text,omitempty"`
	TurnID      string `json:"turnId,omitempty"`
	ParentID    string `json:"parentId,omitempty"`
	TimestampMs int64  `json:"timestampMs"`
	Deleted     bool   `json:"deleted,omitempty"`
	Archived    *bool  `json:"archived,omitempty"`
}

// WithTimestamp 补齐毫秒时间戳（零值回退当前时间）并兼容填充 Text 字段。
func (p SessionLifecyclePayload) WithTimestamp(ts time.Time) SessionLifecyclePayload {
	if ts.IsZero() {
		ts = time.Now()
	}
	p.TimestampMs = ts.UnixMilli()
	if p.Text == "" {
		p.Text = p.Outcome
	}
	return p
}

// SessionStatusSnapshot 是宿主推送 "session.status" 会话状态摘要观察事件的结构化 JSON 载荷。
type SessionStatusSnapshot struct {
	Running      bool  `json:"running"`
	WaitingCount int   `json:"waitingCount"`
	Done         bool  `json:"done"`
	Active       bool  `json:"active"`
	StartedAtMs  int64 `json:"startedAtMs"`
	FinishedAtMs int64 `json:"finishedAtMs"`
	ObservedAtMs int64 `json:"observedAtMs"`
}

// PublishObservationEvent 向跨会话观察中心投递会话事件或草稿流快照；草稿流自动经 50ms 节流合批窗口投递。
func (rt *Runtime) PublishObservationEvent(kind, sessionID, text string, isDraft bool) {
	if rt == nil || rt.obsHub == nil {
		return
	}
	eventKind := strings.TrimSpace(kind)
	sid := strings.TrimSpace(sessionID)
	if eventKind == "" || sid == "" {
		return
	}
	body := pluginapi.SessionEventBody{
		Event:     eventKind,
		SessionID: sid,
	}
	if isDraft {
		lower := strings.ToLower(eventKind)
		if lower != "draft" && !strings.HasPrefix(lower, "draft.") {
			body.Event = "draft." + eventKind
		}
		body.Draft = text
	} else if text != "" {
		raw, err := json.Marshal(map[string]any{"text": text})
		if err != nil {
			rt.reportError("observation encode", err)
			return
		}
		body.Payload = raw
	}
	rt.obsHub.Publish(body)
}

// PublishObservationPayload 向所有已启用且声明 observe="all" 的就绪插件推送带结构化 JSON 载荷的会话观察事件。
// 绝不冷启动未运行的插件，也绝不把结构化载荷退化包裹为 {"text":...}。
func (rt *Runtime) PublishObservationPayload(kind, sessionID string, payload any) {
	if rt == nil || rt.obsHub == nil {
		return
	}
	body, ok, err := buildObservationPayloadBody(kind, sessionID, payload)
	if err != nil {
		rt.reportError("observation encode", err)
		return
	}
	if !ok {
		return
	}
	rt.obsHub.Publish(body)
}

// EmitObservationPayloadTo 仅向指定已就绪且声明 observe="all" 的单个插件定向补发结构化观察事件（如初始会话状态快照）。
// 目标未运行或未声明 observe="all" 时直接忽略，绝不冷启未运行插件，也绝不向其他订阅者重复广播。
func (rt *Runtime) EmitObservationPayloadTo(pluginID, kind, sessionID string, payload any) {
	if rt == nil || rt.host == nil {
		return
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return
	}
	body, ok, err := buildObservationPayloadBody(kind, sessionID, payload)
	if err != nil {
		rt.reportError("observation encode", err)
		return
	}
	if !ok {
		return
	}
	if err := rt.host.EmitSessionEventTo(pid, body); err != nil {
		var perr *pluginapi.Error
		if !errors.As(err, &perr) || (perr.Code != pluginapi.CodeNotFound && perr.Code != pluginapi.CodeProcessExited && perr.Code != pluginapi.CodePermissionDenied) {
			rt.reportError("observation:"+pid, err)
		}
	}
}

// DiffReadyObservers 对比当前目录中声明 observe="all" 且处于 PhaseReady 的插件代际表，
// 返回最新就绪映射与本次新进入就绪态（含热重启换代）的有序插件 ID 列表，供壳层定向补发初始状态快照。
func (rt *Runtime) DiffReadyObservers(prev map[string]uint64) (next map[string]uint64, newlyReady []string) {
	next = map[string]uint64{}
	if rt == nil || rt.host == nil {
		return next, nil
	}
	for _, e := range rt.CatalogSnapshot() {
		if e.Status != "enabled" || e.Observe != string(pluginapi.StewardObserveAll) || e.Phase != string(pluginhost.PhaseReady) {
			continue
		}
		gen := max(uint64(1), rt.InstanceGen(e.ID))
		next[e.ID] = gen
		if prev[e.ID] != gen {
			newlyReady = append(newlyReady, e.ID)
		}
	}
	slices.Sort(newlyReady)
	return next, newlyReady
}

// SessionStatusEmitter 维护会话状态观察快照的增量比对与就绪 observe="all" 插件的定向初态补发。
// 本类型零锁，由调用方（桌面壳层 UI 主线程）单线程驱动。
type SessionStatusEmitter struct {
	rt       *Runtime
	prev     map[string]SessionStatusSnapshot
	readyGen map[string]uint64
}

// NewSessionStatusEmitter 创建绑定到运行时的会话状态观察发射器，并以 initial 播种初始基线快照。
func NewSessionStatusEmitter(rt *Runtime, initial map[string]SessionStatusSnapshot) *SessionStatusEmitter {
	seed := make(map[string]SessionStatusSnapshot, len(initial))
	for sid, snap := range initial {
		seed[sid] = snap
	}
	return &SessionStatusEmitter{
		rt:       rt,
		prev:     seed,
		readyGen: map[string]uint64{},
	}
}

// SyncDiff 将最新会话状态快照与上次基线做精确差量比对，仅对变化会话向就绪 observe="all" 插件广播 "session.status"。
// 对回落至空闲而离开 cur 的会话，通过 fallbackTimes 补充起止时间戳并推送清零状态。
func (e *SessionStatusEmitter) SyncDiff(
	cur map[string]SessionStatusSnapshot,
	fallbackTimes func(sessionID string) (startedAtMs, finishedAtMs int64),
) {
	if e == nil || e.rt == nil {
		return
	}
	var changed []string
	for sid, st := range cur {
		if prev, ok := e.prev[sid]; !ok || prev != st {
			changed = append(changed, sid)
		}
	}
	for sid := range e.prev {
		if _, ok := cur[sid]; !ok {
			changed = append(changed, sid)
		}
	}
	e.prev = cur
	if len(changed) == 0 {
		return
	}
	slices.Sort(changed)
	nowMs := time.Now().UnixMilli()
	for _, sid := range changed {
		st, ok := cur[sid]
		if !ok && fallbackTimes != nil {
			st.StartedAtMs, st.FinishedAtMs = fallbackTimes(sid)
		}
		st.ObservedAtMs = nowMs
		e.rt.PublishObservationPayload("session.status", sid, st)
	}
}

// SyncReady 检测目录中新进入 PhaseReady（含热启停换代）的 observe="all" 插件，
// 仅向这些新就绪插件定向补发当前所有活跃/待审批/已完成会话的 "session.status" 初始快照。
func (e *SessionStatusEmitter) SyncReady(snapshotFn func() map[string]SessionStatusSnapshot) {
	if e == nil || e.rt == nil || snapshotFn == nil {
		return
	}
	nextReady, newlyReady := e.rt.DiffReadyObservers(e.readyGen)
	e.readyGen = nextReady
	if len(newlyReady) == 0 {
		return
	}
	cur := snapshotFn()
	if len(cur) == 0 {
		return
	}
	sids := make([]string, 0, len(cur))
	for sid := range cur {
		sids = append(sids, sid)
	}
	slices.Sort(sids)
	nowMs := time.Now().UnixMilli()
	for _, pid := range newlyReady {
		for _, sid := range sids {
			snap := cur[sid]
			snap.ObservedAtMs = nowMs
			e.rt.EmitObservationPayloadTo(pid, "session.status", sid, snap)
		}
	}
}

func buildObservationPayloadBody(kind, sessionID string, payload any) (pluginapi.SessionEventBody, bool, error) {
	eventKind := strings.TrimSpace(kind)
	sid := strings.TrimSpace(sessionID)
	if eventKind == "" || sid == "" {
		return pluginapi.SessionEventBody{}, false, nil
	}
	body := pluginapi.SessionEventBody{
		Event:     eventKind,
		SessionID: sid,
	}
	if payload != nil {
		switch v := payload.(type) {
		case json.RawMessage:
			trimmed := bytes.TrimSpace(v)
			if len(trimmed) > 0 {
				if !json.Valid(trimmed) {
					return pluginapi.SessionEventBody{}, false, errors.New("invalid observation JSON payload")
				}
				cp := make(json.RawMessage, len(trimmed))
				copy(cp, trimmed)
				body.Payload = cp
			}
		default:
			raw, err := json.Marshal(v)
			if err != nil {
				return pluginapi.SessionEventBody{}, false, err
			}
			body.Payload = raw
		}
	}
	return body, true, nil
}

func (rt *Runtime) notifyProvidersChanged(pluginID string) {
	if rt == nil {
		return
	}
	rt.mu.RLock()
	fn := rt.uiBridge.onProvidersChanged
	rt.mu.RUnlock()
	if fn != nil {
		fn(pluginID)
	}
}

func (rt *Runtime) notifyEngineCommandsChanged(pluginID string) {
	if rt == nil {
		return
	}
	rt.mu.RLock()
	fn := rt.uiBridge.onEngineCommandsChanged
	rt.mu.RUnlock()
	if fn != nil {
		fn(pluginID)
	}
}

func (rt *Runtime) syncToolLineRules(pluginID string, active bool, slots []pluginapi.UISlotDecl, deferred *syncDeferredWork) {
	if !active {
		if pid := strings.TrimSpace(pluginID); pid != "" {
			rt.deleteMountedSurfaceSlots(func(k surfaceSlotKey) bool { return k.pluginID == pid })
		}
	}
	cb, errs := collectManifestRuleSync(rt, &rt.uiBridge.toolLines, pluginID, active, slots, rt.extractToolLineRules)
	appendManifestRuleSync(deferred, cb, errs)
}

func (rt *Runtime) extractToolLineRules(slots []pluginapi.UISlotDecl) ([]uischema.ToolLineRule, []syncDeferredError) {
	var rules []uischema.ToolLineRule
	var errs []syncDeferredError
	for _, slot := range slots {
		if slot.Kind != pluginapi.UISlotToolLine {
			continue
		}
		if raw := bytes.TrimSpace(slot.ToolLine); len(raw) > 0 && string(raw) != "null" {
			var rule uischema.ToolLineRule
			if err := json.Unmarshal(raw, &rule); err != nil {
				errs = append(errs, syncDeferredError{op: "tool_line decode", err: err})
				continue
			}
			if err := rule.Validate(); err != nil {
				errs = append(errs, syncDeferredError{op: "tool_line validate", err: err})
				continue
			}
			rules = append(rules, rule)
			continue
		}
		title := strings.TrimSpace(slot.Title)
		if title == "" || len(slot.Tools) == 0 {
			continue
		}
		for _, tool := range slot.Tools {
			rule := uischema.ToolLineRule{
				Tool: strings.TrimSpace(tool),
				Verb: title,
			}
			if err := rule.Validate(); err != nil {
				errs = append(errs, syncDeferredError{op: "tool_line validate", err: err})
				continue
			}
			rules = append(rules, rule)
		}
	}
	return rules, errs
}

func (rt *Runtime) pruneRemovedToolLineOwners(seenIDs map[string]struct{}, deferred *syncDeferredWork) {
	rt.deleteMountedSurfaceSlots(func(k surfaceSlotKey) bool {
		_, ok := seenIDs[k.pluginID]
		return !ok
	})
	appendManifestRuleSync(deferred, collectManifestRulePrune(rt, &rt.uiBridge.toolLines, seenIDs), nil)
}

func (rt *Runtime) deleteMountedSurfaceSlots(match func(surfaceSlotKey) bool) {
	if rt == nil {
		return
	}
	rt.mu.Lock()
	for k := range rt.uiBridge.mountedSlotKinds {
		if match(k) {
			delete(rt.uiBridge.mountedSlotKinds, k)
		}
	}
	rt.mu.Unlock()
}

func (rt *Runtime) recordMountedSurfaceSlot(pluginID, surfaceID string, kind pluginapi.UISlotKind) {
	pid, sid := strings.TrimSpace(pluginID), strings.TrimSpace(surfaceID)
	if rt == nil || pid == "" || sid == "" || kind == "" {
		return
	}
	rt.mu.Lock()
	if rt.uiBridge.mountedSlotKinds == nil {
		rt.uiBridge.mountedSlotKinds = map[surfaceSlotKey]pluginapi.UISlotKind{}
	}
	rt.uiBridge.mountedSlotKinds[surfaceSlotKey{pid, sid}] = kind
	rt.mu.Unlock()
}

// isSendAllowedHostActionSlot 与 pluginui.isSendAllowedSlot 保持一致，仅允许顶层对话/请求卡片槽位发起 send。
func isSendAllowedHostActionSlot(slot uischema.SlotKind) bool {
	switch slot {
	case uischema.SlotToolCard, uischema.SlotRequestCard, uischema.SlotConversationCard, uischema.SlotAgentDelivery:
		return true
	}
	return false
}

func (rt *Runtime) verifySendHostActionSlot(pluginID, surfaceID string) error {
	if slot, ok := rt.resolveHostActionSlotKind(pluginID, surfaceID); ok && isSendAllowedHostActionSlot(slot) {
		return nil
	}
	return pluginapi.NewError(pluginapi.CodePermissionDenied, "send action is only allowed from top-level conversation or request cards")
}

func (rt *Runtime) resolveHostActionSlotKind(pluginID, surfaceID string) (uischema.SlotKind, bool) {
	pid, sid := strings.TrimSpace(pluginID), strings.TrimSpace(surfaceID)
	if rt == nil || pid == "" || sid == "" {
		return "", false
	}
	rt.mu.RLock()
	mountedKind := rt.uiBridge.mountedSlotKinds[surfaceSlotKey{pid, sid}]
	rt.mu.RUnlock()
	if mountedKind != "" {
		return uischema.SlotKind(mountedKind), true
	}
	if rt.host == nil {
		return "", false
	}
	for _, entry := range rt.host.List().Plugins {
		if entry.ID != pid {
			continue
		}
		var prefixKind uischema.SlotKind
		for _, slot := range entry.UISlots {
			slotID := strings.TrimSpace(slot.ID)
			if slotID == "" {
				continue
			}
			extKey := "ext:" + pid + ":" + slotID
			if sid == slotID || sid == extKey {
				return uischema.SlotKind(slot.Kind), true
			}
			if prefixKind == "" && strings.HasPrefix(sid, extKey+":") {
				prefixKind = uischema.SlotKind(slot.Kind)
			}
		}
		return prefixKind, prefixKind != ""
	}
	return "", false
}

func decodeHostActionRequest(req pluginapi.UIHostActionRequest) (uischema.HostAction, error) {
	actionKind := uischema.HostActionKind(strings.TrimSpace(req.Action))
	gestureToken := strings.TrimSpace(req.GestureToken)

	var act uischema.HostAction
	raw := bytes.TrimSpace(req.Payload)
	if len(raw) > 0 && string(raw) != "null" {
		var obj map[string]any
		if err := json.Unmarshal(raw, &obj); err != nil {
			return uischema.HostAction{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("invalid host action payload JSON: %v", err))
		}
		if _, hasKind := obj["kind"]; hasKind {
			decoded, err := uischema.DecodeHostAction(raw)
			if err != nil {
				return uischema.HostAction{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
			}
			if actionKind != "" && decoded.Kind != actionKind {
				return uischema.HostAction{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "host action kind mismatch")
			}
			act = decoded
			if act.GestureToken == "" {
				act.GestureToken = gestureToken
			}
		} else {
			act = uischema.HostAction{Kind: actionKind, Payload: obj, GestureToken: gestureToken}
			if t, ok := obj["target"].(string); ok {
				act.Target = strings.TrimSpace(t)
			}
		}
	} else {
		act = uischema.HostAction{Kind: actionKind, GestureToken: gestureToken}
	}

	if act.Target == "" {
		switch act.Kind {
		case uischema.HostActionOpenSession, uischema.HostActionDraftInSession, uischema.HostActionSend:
			act.Target = strings.TrimSpace(req.SessionID)
		case uischema.HostActionOpenPanel, uischema.HostActionClosePanel, uischema.HostActionResize:
			act.Target = strings.TrimSpace(req.SurfaceID)
		}
	}
	if act.RequiresGesture() && act.GestureToken == "" {
		return uischema.HostAction{}, pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("host action %q requires gestureToken", act.Kind))
	}
	if err := act.Validate(); err != nil {
		return uischema.HostAction{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
	}
	return act, nil
}
