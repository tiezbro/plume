// gesture.go 实现宿主管控的一次性短 TTL 手势令牌（16 字节加密随机 hex、30s TTL、单次消费、单表面限频防刷）、
// send 动作的顶层对话/请求卡槽位白名单校验、request.{answer,decline,allowAuto} 路由与静态槽位 ui.rpc 调用。
package pluginui

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/ui/tokens/theme"
)

const (
	gestureTokenBytes         = 16
	gestureTokenHexLen        = gestureTokenBytes * 2
	gestureTokenTTL           = 30 * time.Second
	gestureRateWindow         = 10 * time.Second
	maxGesturesPerWindow      = 20
	maxLiveGesturesPerSurface = 16
)

type gestureRecord struct {
	pluginID, surfaceID, eventType string
	issuedAt, expiresAt            time.Time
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
	evictExcessSurfaceGesturesLocked(m.st, surfaceID, maxLiveGesturesPerSurface-1)
	m.st.gestures[token] = gestureRecord{
		pluginID: pluginID, surfaceID: surfaceID, eventType: ev,
		issuedAt: now, expiresAt: now.Add(gestureTokenTTL),
	}
	m.mu.Unlock()
	return token, nil
}

// consumeGestureToken 严格核验并一次性原子消费由宿主签发的短期手势令牌；
// 拒绝任何未签发、前端伪造（如 "gt:..."）、过期、跨表面或重复提交的令牌。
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
	if rec.pluginID != pluginID || rec.surfaceID != surfaceID {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "gestureToken does not belong to caller surface")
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

// InvokeUIRPCSync 同步调用目标外部插件的 ui.rpc 端点，供链接打开器、关闭守卫及静态槽位调用复用。
func (m *Manager) InvokeUIRPCSync(ctx context.Context, pluginID string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
	if m == nil || m.cfg.Runtime == nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "plugin runtime unavailable")
	}
	if ctx == nil {
		ctx = m.lifeCtx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return m.cfg.Runtime.InvokeUIRPC(ctx, strings.TrimSpace(pluginID), req)
}

// InvokeStaticSlotSync 以标准 ui.rpc 方法 "slot.invoke" 同步触发静态 manifest 槽位动作，失败时通过 OnErrorToast 暴露错误。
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
	argsBody := map[string]any{
		"slotId": strings.TrimSpace(slotID), "slotKind": string(slotKind),
		"actionId": strings.TrimSpace(actionID), "sessionId": strings.TrimSpace(sessionID),
	}
	if len(payload) > 0 {
		argsBody["payload"] = payload
	}
	rawArgs, err := marshalRaw(argsBody)
	if err != nil {
		m.notifyErrorToast(label, err)
		return nil, err
	}
	resp, err := m.InvokeUIRPCSync(ctx, pluginID, pluginapi.UIRPCRequest{
		SurfaceID: strings.TrimSpace(slotID), Method: "slot.invoke", SessionID: strings.TrimSpace(sessionID), Args: rawArgs,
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

func pruneExpiredGesturesLocked(next *managerState, now time.Time) bool {
	changed := false
	for tok, rec := range next.gestures {
		if !now.Before(rec.expiresAt) {
			delete(next.gestures, tok)
			changed = true
		}
	}
	cutoff := now.Add(-gestureRateWindow)
	for sid, times := range next.gestureRates {
		filtered := filterRecentTimes(times, cutoff)
		if len(filtered) == 0 {
			delete(next.gestureRates, sid)
			changed = true
		} else if len(filtered) != len(times) {
			next.gestureRates[sid] = filtered
			changed = true
		}
	}
	return changed
}

func evictExcessSurfaceGesturesLocked(next *managerState, surfaceID string, maxKeep int) {
	maxKeep = max(0, maxKeep)
	for {
		count, oldestTok := 0, ""
		var oldestAt time.Time
		for tok, rec := range next.gestures {
			if rec.surfaceID != surfaceID {
				continue
			}
			count++
			if oldestTok == "" || rec.issuedAt.Before(oldestAt) {
				oldestTok, oldestAt = tok, rec.issuedAt
			}
		}
		if count <= maxKeep || oldestTok == "" {
			return
		}
		delete(next.gestures, oldestTok)
	}
}

func clearSurfaceGesturesLocked(next *managerState, surfaceID string) {
	for tok, rec := range next.gestures {
		if rec.surfaceID == surfaceID {
			delete(next.gestures, tok)
		}
	}
	delete(next.gestureRates, surfaceID)
}

func clearPluginGesturesLocked(next *managerState, pluginID string) {
	for tok, rec := range next.gestures {
		if rec.pluginID == pluginID {
			delete(next.gestures, tok)
		}
	}
}

func filterRecentTimes(src []time.Time, cutoff time.Time) []time.Time {
	if len(src) == 0 {
		return nil
	}
	out := make([]time.Time, 0, len(src))
	for _, ts := range src {
		if !ts.Before(cutoff) {
			out = append(out, ts)
		}
	}
	return out
}

func firstNodeSummaryText(nodes []uischema.Node) string {
	for _, n := range nodes {
		if t := firstNonEmptyStr(n.Text, n.Title, n.Label); t != "" {
			return t
		}
		if sub := firstNodeSummaryText(n.Children); sub != "" {
			return sub
		}
	}
	return ""
}

func buildExternalSidebarRowDecoration(doc uischema.Document) stateplugins.SidebarRowDecoration {
	p := theme.Reader().Peek()
	col := p.Accent
	if len(doc.Nodes) > 0 {
		col = map[uischema.Tone]s.Color{uischema.ToneSuccess: p.Ok, uischema.ToneWarning: p.Warning, uischema.ToneDanger: p.Danger}[doc.Nodes[0].EffectiveTone()]
		if col == (s.Color{}) {
			col = p.Accent
		}
	}
	var pill *stateplugins.SidebarRowPill
	if lbl := firstNonEmptyStr(doc.Badge, doc.Title); lbl != "" {
		pill = &stateplugins.SidebarRowPill{
			Text: lbl, Tooltip: doc.Tooltip, Icon: resolveSlotIcon(doc.Icon), TextColor: col,
			BgColor: col.Alpha(theme.Lerp(0.10, 0.16, p.DarkMix)), BorderColor: col.Alpha(theme.Lerp(0.36, 0.48, p.DarkMix)), Mono: true,
		}
	}
	return stateplugins.SidebarRowDecoration{
		Active: true, HasBackground: true, Background: col.Alpha(theme.Lerp(0.08, 0.14, p.DarkMix)),
		BorderColor: col.Alpha(theme.Lerp(0.30, 0.42, p.DarkMix)), BorderWidth: 1, Radius: p.RBtn, HideLeadingStatus: true, HideUpdatedAt: true, Pill: pill,
	}
}
