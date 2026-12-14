// gesture.go 实现宿主管控的一次性短 TTL 手势令牌（16 字节加密随机 hex、30s TTL、单次消费、单表面限频防刷）、
// send 动作的顶层对话/请求卡槽位白名单校验、request.{answer,decline,allowAuto} 路由与静态槽位 ui.rpc 调用。
package pluginui

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

const (
	gestureTokenBytes         = 16
	gestureTokenHexLen        = gestureTokenBytes * 2
	gestureTokenTTL           = 30 * time.Second
	gestureRateWindow         = 10 * time.Second
	maxGesturesPerWindow      = 20
	maxLiveGesturesPerSurface = 16
	scheduledCmdPluginID      = "plume.scheduled"
	scheduledCmdName          = "scheduled"
	scheduledCmdToken         = "cmd:scheduled"
)

type cmdGestureGrant struct {
	pluginID string
	cmdName  string
	actionID string
}

type gestureRecord struct {
	pluginID, instanceGeneration, surfaceID string
	mountSeq                                uint64
	actionID, targetID, eventType           string
	staticSlot, declarative                 bool
	issuedAt, expiresAt                     time.Time
}

func isValidTrustedEventType(ev string) bool {
	switch strings.TrimSpace(ev) {
	case "click", "pointerdown", "pointerup", "keydown", "submit":
		return true
	default:
		return false
	}
}

func isHostGestureTokenHex(tok string) bool {
	if len(tok) != gestureTokenHexLen {
		return false
	}
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// isSendAllowedSlot 仅允许顶层对话/请求类卡片槽位发起 send 动作，阻断后台页、面板或设置页伪造发消息。
func isSendAllowedSlot(slot uischema.SlotKind) bool {
	switch slot {
	case uischema.SlotToolCard, uischema.SlotRequestCard, uischema.SlotConversationCard, uischema.SlotAgentDelivery:
		return true
	default:
		return false
	}
}

func generateHostGestureToken() (string, error) {
	var raw [gestureTokenBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", pluginapi.NewError(pluginapi.CodeHandlerError, "failed to generate gesture token")
	}
	return hex.EncodeToString(raw[:]), nil
}

// IssueGesture 在宿主单源一次性手势登记表中签发并绑定 (pluginID, instanceGeneration, surfaceID, mountSeq, actionID, targetID) 的短期随机令牌。
func (m *Manager) IssueGesture(pluginID, instanceGeneration, surfaceID string, mountSeq uint64, actionID, targetID string) (string, error) {
	return m.issueGestureInternal(pluginID, instanceGeneration, surfaceID, mountSeq, actionID, targetID, false, false)
}

// IssueDeclarativeGesture 为声明式原生轻槽位（pluginsurface）按钮/图标点击签发一次性宿主手势令牌；
// 显式标记 declarative=true，避免按钮 ID 恰与合法 HostActionKind 同名时被误拿 Document.ID 比对 HostAction.Target。
func (m *Manager) IssueDeclarativeGesture(pluginID, instanceGeneration, surfaceID, actionID, targetID string) (string, error) {
	return m.issueGestureInternal(pluginID, instanceGeneration, surfaceID, 0, actionID, targetID, false, true)
}

func (m *Manager) issueGestureInternal(
	pluginID, instanceGeneration, surfaceID string,
	mountSeq uint64,
	actionID, targetID string,
	staticSlot, declarative bool,
) (string, error) {
	pluginID = strings.TrimSpace(pluginID)
	instanceGeneration = strings.TrimSpace(instanceGeneration)
	surfaceID = strings.TrimSpace(surfaceID)
	actionID = strings.TrimSpace(actionID)
	targetID = strings.TrimSpace(targetID)
	if m == nil || m.st == nil {
		return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "plugin ui manager closed")
	}
	if pluginID == "" || actionID == "" {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "pluginId and actionId are required for gesture")
	}
	token, err := generateHostGestureToken()
	if err != nil {
		return "", err
	}
	now := m.now()
	m.mu.Lock()
	if m.st.closed {
		m.mu.Unlock()
		return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "plugin ui manager closed")
	}
	pruneExpiredGesturesLocked(m.st, now)
	evictExcessGesturesLocked(m.st, pluginID, surfaceID, maxLiveGesturesPerSurface-1)
	m.st.gestures[token] = gestureRecord{
		pluginID:           pluginID,
		instanceGeneration: instanceGeneration,
		surfaceID:          surfaceID,
		mountSeq:           mountSeq,
		actionID:           actionID,
		targetID:           targetID,
		staticSlot:         staticSlot,
		declarative:        declarative,
		issuedAt:           now,
		expiresAt:          now.Add(gestureTokenTTL),
	}
	m.mu.Unlock()
	return token, nil
}

// ConsumeGesture 原子核验并一次性消费登记表中的宿主手势令牌：
//   - 原生视图（mountSeq > 0）：严格精确匹配全部 6 项 (pluginID, instanceGeneration, surfaceID, mountSeq, actionID, targetID)；
//   - 声明式按钮（mountSeq == 0）：严格核验 pluginID、instanceGeneration、未过期与单次消费；双方 surfaceID 非空时必等；
//     当登记项绑定了具体 HostActionKind 或调用方非 HostActionKind 核验时，同步精确比对 actionID/targetID。
func (m *Manager) ConsumeGesture(pluginID, instanceGeneration, surfaceID string, mountSeq uint64, actionID, targetID, token string) bool {
	return m.consumeGestureInternal(pluginID, instanceGeneration, surfaceID, mountSeq, actionID, targetID, token, false)
}

// VerifyHostActionGesture 供 pluginruntime.SetHostActionGestureVerifier 消费插件经 ui.host_action 回传的手势令牌，
// 同时兼容声明式按钮（mountSeq == 0）、静态槽位（slot.invoke）与原生视图活跃挂载（mountSeq > 0 且仍在当前挂载序号）。
func (m *Manager) VerifyHostActionGesture(pluginID, instanceGeneration, surfaceID, actionID, targetID, token string) bool {
	return m.consumeGestureInternal(pluginID, instanceGeneration, surfaceID, 0, actionID, targetID, token, true)
}

func (m *Manager) consumeGestureInternal(
	pluginID, instanceGeneration, surfaceID string,
	mountSeq uint64,
	actionID, targetID, token string,
	forHostAction bool,
) bool {
	pluginID = strings.TrimSpace(pluginID)
	instanceGeneration = strings.TrimSpace(instanceGeneration)
	surfaceID = strings.TrimSpace(surfaceID)
	actionID = strings.TrimSpace(actionID)
	targetID = strings.TrimSpace(targetID)
	token = strings.TrimSpace(token)
	if m == nil || m.st == nil || pluginID == "" {
		return false
	}
	if forHostAction && token == scheduledCmdToken {
		// TODO(I20): Stage 2 定时任务迁移为原生命令响应后移除此命令执行期单次作用域放行。
		if pluginID != scheduledCmdPluginID || actionID != string(uischema.HostActionOpenPanel) {
			return false
		}
		m.mu.Lock()
		matchedID := uint64(0)
		if !m.st.closed {
			for id, grant := range m.st.cmdGestures {
				if grant.pluginID == pluginID && grant.cmdName == scheduledCmdName && grant.actionID == actionID {
					matchedID = id
					break
				}
			}
			if matchedID != 0 {
				delete(m.st.cmdGestures, matchedID)
			}
		}
		m.mu.Unlock()
		return matchedID != 0
	}
	if !isHostGestureTokenHex(token) {
		return false
	}
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.st.closed {
		return false
	}
	pruneExpiredGesturesLocked(m.st, now)
	rec, ok := m.st.gestures[token]
	if !ok {
		return false
	}
	if !now.Before(rec.expiresAt) {
		delete(m.st.gestures, token)
		return false
	}
	if rec.eventType != "" || rec.pluginID != pluginID {
		return false
	}
	if !forHostAction {
		if rec.mountSeq != mountSeq || rec.instanceGeneration != instanceGeneration {
			return false
		}
		if rec.mountSeq > 0 {
			if rec.surfaceID != surfaceID || rec.actionID != actionID || rec.targetID != targetID {
				return false
			}
		} else if rec.declarative && uischema.HostActionKind(actionID).Valid() {
			if rec.surfaceID != "" && surfaceID != "" && rec.surfaceID != surfaceID {
				return false
			}
		} else {
			if rec.surfaceID != surfaceID || rec.actionID != actionID || rec.targetID != targetID {
				return false
			}
		}
		delete(m.st.gestures, token)
		return true
	}
	// ui.host_action 校验路径：必须核验代际（静态槽位冷启动无代际签发除外）、表面与活跃挂载序号。
	if rec.staticSlot {
		if rec.surfaceID != "" && surfaceID != "" && rec.surfaceID != surfaceID {
			return false
		}
	} else {
		if rec.instanceGeneration == "" || rec.instanceGeneration != instanceGeneration {
			return false
		}
		if rec.surfaceID != "" && surfaceID != "" && rec.surfaceID != surfaceID {
			return false
		}
		if rec.mountSeq > 0 {
			inst := m.st.nativeInstances[rec.surfaceID]
			if inst == nil || inst.pluginID != pluginID || inst.mountSeq != rec.mountSeq {
				return false
			}
		}
	}
	if !rec.declarative && !rec.staticSlot && uischema.HostActionKind(rec.actionID).Valid() {
		if rec.actionID != actionID || (rec.targetID != "" && rec.targetID != targetID) {
			return false
		}
	}
	delete(m.st.gestures, token)
	return true
}

// BeginCommandGesture 仅在用户主动触发 plume.scheduled 的 scheduled 命令期间登记一次唯一 ID 作用域手势放行（仅限 openPanel），
// 消费或撤销均按本条唯一 ID 精确删除，杜绝并发双减与其他插件/高危动作绕过。
func (m *Manager) BeginCommandGesture(pluginID, commandName string) func() {
	pid := strings.TrimSpace(pluginID)
	cmd := strings.TrimSpace(commandName)
	if m == nil || m.st == nil || pid != scheduledCmdPluginID || cmd != scheduledCmdName {
		return func() {}
	}
	m.mu.Lock()
	if m.st.closed {
		m.mu.Unlock()
		return func() {}
	}
	if m.st.cmdGestures == nil {
		m.st.cmdGestures = map[uint64]cmdGestureGrant{}
	}
	m.st.seq++
	id := m.st.seq
	m.st.cmdGestures[id] = cmdGestureGrant{
		pluginID: pid,
		cmdName:  cmd,
		actionID: string(uischema.HostActionOpenPanel),
	}
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		delete(m.st.cmdGestures, id)
		m.mu.Unlock()
	}
}

func (m *Manager) issueNativeGesture(pluginID, surfaceID string, mountSeq uint64, actionID, targetID string) (string, error) {
	if m == nil {
		return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "plugin ui manager closed")
	}
	instGen, curSeq := m.nativeViewIdentitySnapshot(pluginID, surfaceID)
	if mountSeq == 0 {
		mountSeq = curSeq
	}
	return m.IssueGesture(pluginID, instGen, surfaceID, mountSeq, actionID, targetID)
}

func (m *Manager) nativeViewIdentitySnapshot(pluginID, surfaceID string) (instanceGeneration string, mountSeq uint64) {
	if m == nil || m.st == nil {
		return "", 0
	}
	pid, sid := strings.TrimSpace(pluginID), strings.TrimSpace(surfaceID)
	m.mu.RLock()
	if inst := m.st.nativeInstances[sid]; inst != nil && (pid == "" || inst.pluginID == pid) {
		instanceGeneration, mountSeq = inst.instanceGeneration, inst.mountSeq
	}
	m.mu.RUnlock()
	return instanceGeneration, mountSeq
}

// IssueGestureToken 为经过 CallerPage 归属校验的真实用户交互签发加密随机一次性手势令牌（30s TTL，单表面限频）。
func (m *Manager) IssueGestureToken(pluginID, surfaceID string, caller *mygo.Page, eventType string) (string, error) {
	pluginID, surfaceID, ev := strings.TrimSpace(pluginID), strings.TrimSpace(surfaceID), strings.TrimSpace(eventType)
	if !m.AuthorizeCallerPage(pluginID, surfaceID, caller) {
		return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "unauthorized caller page")
	}
	if !isValidTrustedEventType(ev) {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "unsupported trusted gesture event type")
	}
	token, err := generateHostGestureToken()
	if err != nil {
		return "", err
	}
	now := m.now()
	m.mu.Lock()
	if m.st.closed {
		m.mu.Unlock()
		return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "plugin ui manager closed")
	}
	inst := m.st.instances[surfaceID]
	if inst == nil || inst.desc.PluginID != pluginID || inst.page != caller || inst.handle == nil {
		m.mu.Unlock()
		return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "unauthorized caller page")
	}
	pruneExpiredGesturesLocked(m.st, now)
	recent := filterRecentTimes(m.st.gestureRates[surfaceID], now.Add(-gestureRateWindow))
	if len(recent) >= maxGesturesPerWindow {
		m.mu.Unlock()
		return "", pluginapi.NewRetryableError(pluginapi.CodeQuotaExceeded, "gesture token rate limit exceeded", int(gestureRateWindow/time.Millisecond))
	}
	m.st.gestureRates[surfaceID] = append(recent, now)
	evictExcessGesturesLocked(m.st, pluginID, surfaceID, maxLiveGesturesPerSurface-1)
	m.st.gestures[token] = gestureRecord{
		pluginID: pluginID, instanceGeneration: inst.instanceGeneration, surfaceID: surfaceID,
		mountSeq: inst.mountSeq, eventType: ev, issuedAt: now, expiresAt: now.Add(gestureTokenTTL),
	}
	m.mu.Unlock()
	return token, nil
}

// consumeGestureToken 严格核验并一次性原子消费由宿主签发的短期手势令牌；
// 拒绝任何未签发、前端伪造（如 "gt:..."）、过期、跨表面、跨挂载序号或重复提交的令牌。
func (m *Manager) consumeGestureToken(pluginID, surfaceID, token string) error {
	pluginID, surfaceID, token = strings.TrimSpace(pluginID), strings.TrimSpace(surfaceID), strings.TrimSpace(token)
	if token == "" {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "action requires host-issued gestureToken")
	}
	if !isHostGestureTokenHex(token) {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "invalid or forged gestureToken")
	}
	if m == nil || m.st == nil {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "plugin ui manager closed")
	}
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.st.closed {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "plugin ui manager closed")
	}
	pruneExpiredGesturesLocked(m.st, now)
	rec, ok := m.st.gestures[token]
	if !ok {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "unrecognized, expired, or already used gestureToken")
	}
	if rec.pluginID != pluginID || rec.surfaceID != surfaceID || rec.actionID != "" || rec.targetID != "" {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "gestureToken does not belong to caller surface")
	}
	if inst := m.st.instances[surfaceID]; inst != nil && rec.mountSeq != 0 && inst.mountSeq != rec.mountSeq {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "gestureToken mountSeq mismatch")
	}
	delete(m.st.gestures, token)
	if !now.Before(rec.expiresAt) {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "gestureToken expired")
	}
	return nil
}

// handleRequestDecision 强校验表面归属与一次性宿主手势令牌后，将 request.{answer,decline,allowAuto} 路由至 ResolveRequestFn。
func (m *Manager) handleRequestDecision(ctx context.Context, pluginID, surfaceID string, req BridgeRequest) (json.RawMessage, error) {
	var handle WebViewHandle
	if m != nil && m.st != nil {
		m.mu.RLock()
		if inst := m.st.instances[surfaceID]; inst != nil && inst.desc.PluginID == pluginID {
			handle = inst.handle
		}
		m.mu.RUnlock()
	}
	if handle == nil || handle.IsDestroyed() {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "unauthorized request decision surface")
	}
	reqID := strings.TrimSpace(req.RequestID)
	if reqID == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, req.Kind+" requires requestId")
	}
	action := strings.TrimPrefix(strings.TrimSpace(req.Kind), "request.")
	decision := firstNonEmptyStr(req.Decision, action)
	if (action != "answer" && action != "decline" && action != "allowAuto") || decision != action {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "mismatched or unsupported request decision")
	}
	var payload json.RawMessage
	if val := bytes.TrimSpace(req.Value); len(val) > 0 {
		if !json.Valid(val) {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, req.Kind+" value must be valid JSON")
		}
		payload = json.RawMessage(val)
	}
	if err := m.consumeGestureToken(pluginID, surfaceID, req.GestureToken); err != nil {
		return nil, err
	}
	if m.cfg.ResolveRequestFn == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "human request resolver unavailable")
	}
	res, err := m.cfg.ResolveRequestFn(ctx, pluginID, surfaceID, reqID, decision, payload)
	if err != nil {
		m.reportError(pluginID, err)
		return nil, err
	}
	if len(bytes.TrimSpace(res)) == 0 {
		return json.RawMessage(`{"ok":true}`), nil
	}
	return res, nil
}

// InvokeUIRPCSync 同步调用目标外部插件的 ui.rpc 端点；挂载态调用须携带真实 (instanceGeneration, mountSeq)，非挂载静态命令传 ("", 0)。
func (m *Manager) InvokeUIRPCSync(
	ctx context.Context,
	pluginID, instanceGeneration string,
	mountSeq uint64,
	req pluginapi.UIRPCRequest,
) (pluginapi.UIRPCResponse, error) {
	if m == nil || m.cfg.Runtime == nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "plugin runtime unavailable")
	}
	if ctx == nil {
		ctx = m.lifeCtx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return m.cfg.Runtime.InvokeUIRPC(ctx, strings.TrimSpace(pluginID), strings.TrimSpace(instanceGeneration), mountSeq, req)
}

func isSurfaceNotFoundErr(err error) bool {
	var pe *pluginapi.Error
	return errors.As(err, &pe) && pe.Code == pluginapi.CodeNotFound
}

// WaitSurfaceMounted 等待目标表面登记并完成首次挂载提交，返回真实 (instanceGeneration, mountSeq)；
// 用于打开面板后首个动作绑定本次挂载回执，避免早于挂载提交发起 RPC。
func (m *Manager) WaitSurfaceMounted(ctx context.Context, pluginID, surfaceID string) (string, uint64, error) {
	if m == nil {
		return "", 0, ErrManagerClosed
	}
	if ctx == nil {
		ctx = m.lifeCtx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if gen, seq, _, err := m.WaitSurfaceIdentity(ctx, pluginID, surfaceID); err == nil {
		return gen, seq, nil
	} else if !isSurfaceNotFoundErr(err) {
		return "", 0, err
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", 0, ctx.Err()
		case <-ticker.C:
			if gen, seq, _, err := m.WaitSurfaceIdentity(ctx, pluginID, surfaceID); err == nil {
				return gen, seq, nil
			} else if !isSurfaceNotFoundErr(err) {
				return "", 0, err
			}
		}
	}
}

func isTodoI30MediaGalleryCompat(err error, method string) bool {
	switch strings.TrimSpace(method) {
	case pluginapi.MediaGalleryRPCList, pluginapi.MediaGalleryRPCDetail, pluginapi.MediaGalleryRPCAction:
	default:
		return false
	}
	var pe *pluginapi.Error
	return errors.As(err, &pe) && (pe.Code == pluginapi.CodeNotFound || pe.Code == pluginapi.CodeUnsupported)
}

func (m *Manager) invokeMountedUIRPC(ctx context.Context, pluginID string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
	instGen, mountSeq, _, err := m.WaitSurfaceIdentity(ctx, pluginID, req.SurfaceID)
	if err != nil {
		// TODO(I30): Stage 2 补齐 ops/image OnUIMount 后于 Stage 3.1 移除临时兼容分支。
		if isTodoI30MediaGalleryCompat(err, req.Method) {
			return m.InvokeUIRPCSync(ctx, pluginID, "", 0, req)
		}
		return pluginapi.UIRPCResponse{}, err
	}
	return m.InvokeUIRPCSync(ctx, pluginID, instGen, mountSeq, req)
}

func stripPayloadGestureToken(payload map[string]any) map[string]any {
	if len(payload) == 0 {
		return nil
	}
	if _, has := payload["gestureToken"]; !has {
		return payload
	}
	clean := make(map[string]any, len(payload)-1)
	for k, v := range payload {
		if k != "gestureToken" {
			clean[k] = v
		}
	}
	return clean
}

// InvokeStaticSlotSync 以标准 ui.rpc 方法 "slot.invoke" 同步触发静态 manifest 槽位动作；
// 强制经宿主单源登记表签发一次性手势令牌（严禁接受载荷自带 gestureToken），失败时通过 OnErrorToast 暴露错误。
func (m *Manager) InvokeStaticSlotSync(
	ctx context.Context,
	pluginID, displayName, slotID string,
	slotKind pluginapi.UISlotKind,
	actionID, sessionID string,
	payload map[string]any,
) (json.RawMessage, error) {
	label := firstNonEmptyStr(displayName, pluginID)
	if m == nil || m.cfg.Runtime == nil {
		err := pluginapi.NewError(pluginapi.CodeUnsupported, "plugin runtime unavailable")
		m.notifyErrorToast(label, err)
		return nil, err
	}
	cleanSlotID := strings.TrimSpace(slotID)
	cleanActionID := strings.TrimSpace(actionID)
	cleanSID := strings.TrimSpace(sessionID)
	gestureTok, err := m.issueGestureInternal(pluginID, "", cleanSlotID, 0, cleanActionID, cleanSID, true, false)
	if err != nil {
		m.notifyErrorToast(label, err)
		return nil, err
	}
	argsBody := map[string]any{
		"slotId":       cleanSlotID,
		"slotKind":     string(slotKind),
		"actionId":     cleanActionID,
		"sessionId":    cleanSID,
		"gestureToken": gestureTok,
	}
	if cleanPayload := stripPayloadGestureToken(payload); len(cleanPayload) > 0 {
		argsBody["payload"] = cleanPayload
	}
	rawArgs, err := marshalRaw(argsBody)
	if err != nil {
		m.notifyErrorToast(label, err)
		return nil, err
	}
	resp, err := m.InvokeUIRPCSync(ctx, pluginID, "", 0, pluginapi.UIRPCRequest{
		SurfaceID: cleanSlotID, Method: "slot.invoke", SessionID: cleanSID, Args: rawArgs,
	})
	if err != nil {
		m.reportError(pluginID, err)
		m.notifyErrorToast(label, err)
		return nil, err
	}
	if len(bytes.TrimSpace(resp.Result)) == 0 {
		return json.RawMessage(`{}`), nil
	}
	return resp.Result, nil
}

// InvokeStaticSlot 在受生命周期上下文约束的后台协程中调用静态 manifest 槽位动作（ui.rpc "slot.invoke"），避免阻塞主 UI 线程。
func (m *Manager) InvokeStaticSlot(pluginID, displayName, slotID string, slotKind pluginapi.UISlotKind, actionID, sessionID string, payload map[string]any) {
	if m == nil {
		return
	}
	base := m.lifeCtx
	if base == nil {
		base = context.Background()
	}
	go func() {
		if base.Err() != nil {
			return
		}
		ctx, cancel := context.WithTimeout(base, slotInvokeTimeout)
		defer cancel()
		_, _ = m.InvokeStaticSlotSync(ctx, pluginID, displayName, slotID, slotKind, actionID, sessionID, payload)
	}()
}
