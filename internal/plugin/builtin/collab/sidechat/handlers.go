// handlers.go 实现 OnUIAction 与 OnUIRPC 入口路由、child_session.state 快照查询、
// 单实例 panel.beforeClose 校验、设置读写 RPC、划选提问与排队条转侧聊。
package sidechat

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

type uiInvocation struct {
	actionID     string
	slotID       string
	slotKind     string
	surfaceID    string
	sessionID    string
	gestureToken string
	values       map[string]json.RawMessage
	rawPayload   json.RawMessage
}

func (s *sideChatService) handleUIAction(ctx context.Context, req pluginapi.UIActionRequest, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	inv := parseUIActionReq(req)
	_, err := s.dispatchUIAction(ctx, inv, s.resolveHost(host))
	return err
}

func (s *sideChatService) handleUIRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	h := s.resolveHost(host)
	method := strings.TrimSpace(req.Method)

	switch method {
	case rpcMethodChildSessionState:
		return s.handleChildSessionStateRPC(ctx, req, h)
	case rpcMethodOpenSession:
		return s.handleOpenSessionRPC(ctx, req, h)
	case RPCOpenMainSession:
		return s.handleOpenMainSessionRPC(ctx, req, h)
	case RPCSessionTruncated:
		return s.handleSessionTruncatedRPC(ctx, req, h)
	case rpcMethodGetSettings:
		return s.handleGetSettingsRPC()
	case rpcMethodSetDefaultModel:
		return s.handleSetDefaultModelRPC(ctx, req, h)
	case rpcMethodSetSettings:
		return s.handleSetSettingsRPC(ctx, req, h)
	case rpcMethodDispatchAction:
		return s.handleDispatchActionRPC(ctx, req, h)
	case rpcMethodSlotInvoke:
		return s.handleSlotInvokeRPC(ctx, req, h)
	case rpcMethodPanelBeforeClose:
		return s.handlePanelBeforeCloseRPC(ctx, req, h)
	default:
		inv := parseRPCActionReq(method, req)
		res, err := s.dispatchUIAction(ctx, inv, h)
		if err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
		return encodeRPCJSON(res)
	}
}

// handleOpenMainSessionRPC 在校验手势令牌后经 HostActionOpenSession 切到目标主会话，
// 严禁调用 restoreOrSelectSideTab 或写入 s.bindings，杜绝将顶层目标会话误绑成侧聊子会话。
func (s *sideChatService) handleOpenMainSessionRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	var args struct {
		TargetSessionID string `json:"targetSessionId"`
		SessionID       string `json:"sessionId"`
		GestureToken    string `json:"gestureToken"`
	}
	if raw := bytes.TrimSpace(req.Args); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		if err := json.Unmarshal(raw, &args); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid sidechat.open_main_session args")
		}
	}
	targetSID := firstNonEmpty(args.TargetSessionID, args.SessionID)
	if targetSID == "" {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "sidechat.open_main_session requires sessionId")
	}
	tok := strings.TrimSpace(args.GestureToken)
	if tok == "" {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "sidechat.open_main_session requires non-empty gestureToken")
	}
	if host == nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	if err := host.HostAction(ctx, uischema.HostAction{
		Kind:         uischema.HostActionOpenSession,
		Target:       targetSID,
		GestureToken: tok,
	}); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	return encodeRPCJSON(map[string]any{
		"ok":        true,
		"sessionId": targetSID,
	})
}

func (s *sideChatService) handleGetSettingsRPC() (pluginapi.UIRPCResponse, error) {
	s.mu.Lock()
	cur := s.settings
	s.mu.Unlock()
	return encodeRPCJSON(map[string]any{
		"defaultModelId":  strings.TrimSpace(cur.DefaultModelID),
		"confirmCloseTab": cur.ConfirmCloseEnabled(),
		"settings":        cur,
	})
}

func (s *sideChatService) handleSetDefaultModelRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	var args struct {
		DefaultModelID *string `json:"defaultModelId"`
		ModelID        *string `json:"modelId"`
		Model          *string `json:"model"`
	}
	if raw := bytes.TrimSpace(req.Args); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		if err := json.Unmarshal(raw, &args); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid sidechat.set_default_model args")
		}
	}
	var nextModel string
	switch {
	case args.DefaultModelID != nil:
		nextModel = strings.TrimSpace(*args.DefaultModelID)
	case args.ModelID != nil:
		nextModel = strings.TrimSpace(*args.ModelID)
	case args.Model != nil:
		nextModel = strings.TrimSpace(*args.Model)
	default:
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "defaultModelId is required")
	}

	s.mu.Lock()
	s.settings.DefaultModelID = nextModel
	cur := s.settings
	s.mu.Unlock()

	if err := s.persistSettings(ctx, host); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	s.publishSettingsEvent(ctx, host)
	return encodeRPCJSON(map[string]any{
		"ok":              true,
		"defaultModelId":  cur.DefaultModelID,
		"confirmCloseTab": cur.ConfirmCloseEnabled(),
	})
}

func (s *sideChatService) handleSetSettingsRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	var args struct {
		DefaultModelID  *string `json:"defaultModelId"`
		ConfirmCloseTab *bool   `json:"confirmCloseTab"`
	}
	if raw := bytes.TrimSpace(req.Args); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		if err := json.Unmarshal(raw, &args); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid sidechat.set_settings args")
		}
	}
	s.mu.Lock()
	if args.DefaultModelID != nil {
		s.settings.DefaultModelID = strings.TrimSpace(*args.DefaultModelID)
	}
	if args.ConfirmCloseTab != nil {
		v := *args.ConfirmCloseTab
		s.settings.ConfirmCloseTab = &v
	}
	cur := s.settings
	s.mu.Unlock()

	if err := s.persistSettings(ctx, host); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	s.publishSettingsEvent(ctx, host)
	s.refreshAllMountedPanels(ctx, host)
	return encodeRPCJSON(map[string]any{
		"ok":              true,
		"defaultModelId":  cur.DefaultModelID,
		"confirmCloseTab": cur.ConfirmCloseEnabled(),
	})
}

func (s *sideChatService) handleSlotInvokeRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	var args struct {
		SlotID       string          `json:"slotId,omitempty"`
		SlotKind     string          `json:"slotKind,omitempty"`
		ActionID     string          `json:"actionId,omitempty"`
		SessionID    string          `json:"sessionId,omitempty"`
		GestureToken string          `json:"gestureToken,omitempty"`
		Payload      json.RawMessage `json:"payload,omitempty"`
	}
	if raw := bytes.TrimSpace(req.Args); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		if err := json.Unmarshal(raw, &args); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid slot.invoke args")
		}
	}
	inv := uiInvocation{
		actionID:     strings.TrimSpace(args.ActionID),
		slotID:       firstNonEmpty(args.SlotID, req.SurfaceID),
		slotKind:     strings.TrimSpace(args.SlotKind),
		surfaceID:    strings.TrimSpace(req.SurfaceID),
		sessionID:    firstNonEmpty(args.SessionID, req.SessionID),
		gestureToken: strings.TrimSpace(args.GestureToken),
		values:       decodeFlatValues(args.Payload),
		rawPayload:   args.Payload,
	}
	if inv.gestureToken == "" {
		inv.gestureToken, _, _ = readStringValue(inv.values, "gestureToken")
	}
	res, err := s.dispatchUIAction(ctx, inv, host)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	return encodeRPCJSON(res)
}

func (s *sideChatService) handlePanelBeforeCloseRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	var args struct {
		Phase         string          `json:"phase,omitempty"`
		Confirmed     bool            `json:"confirmed,omitempty"`
		Delete        bool            `json:"delete,omitempty"`
		DontAskAgain  bool            `json:"dontAskAgain,omitempty"`
		SurfaceID     string          `json:"surfaceId,omitempty"`
		SideSessionID string          `json:"sideSessionId,omitempty"`
		SessionID     string          `json:"sessionId,omitempty"`
		TabID         json.RawMessage `json:"tabId,omitempty"`
	}
	if raw := bytes.TrimSpace(req.Args); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		_ = json.Unmarshal(raw, &args)
	}

	surfID := firstNonEmpty(args.SurfaceID, req.SurfaceID)
	s.mu.Lock()
	confirmEnabled := s.settings.ConfirmCloseEnabled()
	panel, isMounted := s.mountedPanels[surfID]
	activeParent := s.activeParentID
	var sideID, bindingTabID string
	if isMounted {
		sideID = strings.TrimSpace(panel.SideSessionID)
		bindingTabID = strings.TrimSpace(panel.BindingTabID)
		if sideID == "" && bindingTabID != "" {
			if ent, ok := s.bindings.get(bindingTabID); ok {
				sideID = ent.SideID
			}
		}
	} else {
		// 后台未挂载的顶层侧聊标签点击 × 关闭时，按最近登记的 surfaceId 精确反查绑定子会话。
		for sid, lastSurf := range s.sideSurfaceBySide {
			if surfID != "" && lastSurf == surfID {
				sideID = sid
				if ent, ok := s.bindings.tabForSide(sid); ok {
					bindingTabID = ent.TabID
				}
				break
			}
		}
		rawTabID, _ := decodeFlexibleTabID(args.TabID)
		if sideID == "" {
			switch {
			case strings.TrimSpace(args.SideSessionID) != "":
				sideID = strings.TrimSpace(args.SideSessionID)
			case rawTabID != "":
				if ent, ok := s.bindings.get(rawTabID); ok {
					sideID = ent.SideID
					bindingTabID = ent.TabID
				}
			case strings.TrimSpace(args.SessionID) != "":
				if ent, ok := s.bindings.tabForSide(args.SessionID); ok {
					sideID = ent.SideID
					bindingTabID = ent.TabID
				}
			}
		}
	}
	if bindingTabID == "" && sideID != "" {
		if ent, ok := s.bindings.tabForSide(sideID); ok {
			bindingTabID = ent.TabID
		}
	}
	s.mu.Unlock()

	if sideID == "" && !isMounted {
		parentID := s.resolveTopParentID(ctx, host, firstNonEmpty(req.SessionID, activeParent))
		if parentID != "" {
			s.mu.Lock()
			if active, ok := s.bindings.activeTab(parentID); ok {
				sideID = active.SideID
				bindingTabID = active.TabID
			}
			s.mu.Unlock()
		}
	}

	// 第二阶段（宿主确认框点确认后回调）：持久化「不再询问」并按需删除侧聊子会话，放行宿主关页。
	if strings.EqualFold(strings.TrimSpace(args.Phase), "confirm") || args.Confirmed {
		if args.DontAskAgain {
			s.mu.Lock()
			f := false
			s.settings.ConfirmCloseTab = &f
			s.mu.Unlock()
			_ = s.persistSettings(ctx, host)
			s.publishSettingsEvent(ctx, host)
			s.refreshAllMountedPanels(ctx, host)
		}
		if args.Delete {
			if bindingTabID != "" {
				_, _ = s.finalizeCloseTab(ctx, host, bindingTabID, closePanelOpts{sendClosePanel: false})
			} else if sideID != "" {
				_ = deleteSessionTree(ctx, host, s.ownerID(), sideID)
			}
		}
		return encodeRPCJSON(map[string]any{"ok": true, "preventClose": false, "allow": true})
	}

	if !confirmEnabled || sideID == "" {
		return encodeRPCJSON(map[string]any{"preventClose": false, "allow": true})
	}
	if s.sideSessionHasMessages(ctx, host, sideID) {
		txt := textsForLocale(s.currentLocale(host))
		return encodeRPCJSON(map[string]any{
			"preventClose":     true,
			"allow":            false,
			"title":            txt.closeConfirmTitle,
			"message":          txt.closeConfirmDetail,
			"confirmLabel":     txt.closeConfirmButton,
			"dontAskLabel":     txt.closeDontAskButton,
			"showDontAskAgain": true,
		})
	}
	return encodeRPCJSON(map[string]any{"preventClose": false, "allow": true})
}

func (s *sideChatService) dispatchUIAction(ctx context.Context, inv uiInvocation, host *pluginsdk.Host) (any, error) {
	act := strings.TrimSpace(inv.actionID)
	slotID := strings.TrimSpace(inv.slotID)
	slotKind := strings.TrimSpace(inv.slotKind)

	switch {
	case slotKind == string(pluginapi.UISlotQuoteAction) || slotID == QuoteActionSlotID || act == actionQuote || act == QuoteActionSlotID || act == "selection_action":
		return s.execQuoteAction(ctx, inv, host)

	case slotKind == string(pluginapi.UISlotQueueAction) || slotID == QueueActionSlotID || act == actionQueue || act == QueueActionSlotID || act == "queue_action":
		return s.execQueueAction(ctx, inv, host)

	case act == actionToggleConfirm:
		return s.execToggleConfirmClose(ctx, host)

	case act == actionTabNew || act == "add_tab":
		return s.execNewTabAction(ctx, inv, host)

	case act == actionTabSelect || act == "select_tab":
		return s.execSelectTabAction(ctx, inv, host)

	case act == actionTabClose || act == "close_tab":
		return s.execCloseTabAction(ctx, inv, host)

	case act == actionTabCloseConfirm:
		return s.execPendingCloseDecision(ctx, inv, host, closeDecisionConfirm)

	case act == actionTabCloseDontAsk:
		return s.execPendingCloseDecision(ctx, inv, host, closeDecisionDontAsk)

	case act == actionTabCloseCancel:
		return s.execPendingCloseDecision(ctx, inv, host, closeDecisionCancel)

	case act == actionOpenSideSession:
		parentID := s.resolveTopParentID(ctx, host, inv.sessionID)
		sideID, _, _ := readStringValue(inv.values, "sideSessionId", "sideId", "sessionId")
		tabID, _, _ := readStringValue(inv.values, "tabId")
		tab, pid, err := s.restoreOrSelectSideTab(ctx, host, parentID, sideID, tabID, inv.sessionID)
		if err != nil {
			return nil, err
		}
		s.bindTabToMountedPanel(inv.surfaceID, tab, true)
		_ = s.publishPanelsForParent(ctx, host, pid)
		_ = s.publishStartPaneForParent(ctx, host, pid)
		return map[string]any{"ok": true, "parentSessionId": pid, "tabId": tab.TabID, "sessionId": tab.SideID}, nil

	case strings.HasPrefix(act, actionDispatchPrefix):
		return s.execBannerDispatchAction(ctx, inv, host)

	default:
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "unknown sidechat action "+act)
	}
}

func (s *sideChatService) execToggleConfirmClose(ctx context.Context, host *pluginsdk.Host) (any, error) {
	s.mu.Lock()
	nextVal := !s.settings.ConfirmCloseEnabled()
	s.settings.ConfirmCloseTab = &nextVal
	cur := s.settings
	s.mu.Unlock()

	if err := s.persistSettings(ctx, host); err != nil {
		return nil, err
	}
	s.publishSettingsEvent(ctx, host)
	s.refreshAllMountedPanels(ctx, host)
	return map[string]any{"ok": true, "confirmCloseTab": cur.ConfirmCloseEnabled()}, nil
}

// --- Request Parsing Helpers ---

func parseUIActionReq(req pluginapi.UIActionRequest) uiInvocation {
	inv := uiInvocation{
		actionID:   strings.TrimSpace(req.ActionID),
		slotID:     strings.TrimSpace(req.SlotID),
		surfaceID:  strings.TrimSpace(req.SurfaceID),
		sessionID:  strings.TrimSpace(req.SessionID),
		rawPayload: req.Payload,
	}
	if len(bytes.TrimSpace(req.Payload)) > 0 {
		if ev, err := pluginsdk.DecodeUIActionEvent(req); err == nil {
			if strings.TrimSpace(ev.ActionID) != "" {
				inv.actionID = strings.TrimSpace(ev.ActionID)
			}
			inv.values = ev.Values
			inv.gestureToken = strings.TrimSpace(ev.GestureToken)
		} else {
			inv.values = decodeFlatValues(req.Payload)
			inv.gestureToken, _, _ = readStringValue(inv.values, "gestureToken")
		}
	}
	if inv.values == nil {
		inv.values = make(map[string]json.RawMessage)
	}
	return inv
}

func parseRPCActionReq(method string, req pluginapi.UIRPCRequest) uiInvocation {
	vals := decodeFlatValues(req.Args)
	tok, _, _ := readStringValue(vals, "gestureToken")
	return uiInvocation{
		actionID:     strings.TrimSpace(method),
		slotID:       strings.TrimSpace(req.SurfaceID),
		surfaceID:    strings.TrimSpace(req.SurfaceID),
		sessionID:    strings.TrimSpace(req.SessionID),
		gestureToken: strings.TrimSpace(tok),
		values:       vals,
		rawPayload:   req.Args,
	}
}

func decodeFlatValues(raw json.RawMessage) map[string]json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return make(map[string]json.RawMessage)
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &out); err != nil || out == nil {
		return make(map[string]json.RawMessage)
	}
	return out
}

func readStringValue(values map[string]json.RawMessage, keys ...string) (string, bool, error) {
	for _, k := range keys {
		raw, ok := values[k]
		if !ok || len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", false, pluginapi.NewError(pluginapi.CodeInvalidArgument, k+" must be string")
		}
		return s, true, nil
	}
	return "", false, nil
}

func readBoolValue(values map[string]json.RawMessage, keys ...string) (bool, bool, error) {
	for _, k := range keys {
		raw, ok := values[k]
		if !ok || len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var b bool
		if err := json.Unmarshal(raw, &b); err != nil {
			return false, false, pluginapi.NewError(pluginapi.CodeInvalidArgument, k+" must be boolean")
		}
		return b, true, nil
	}
	return false, false, nil
}

func encodeRPCJSON(v any) (pluginapi.UIRPCResponse, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidResult, "failed to encode ui rpc result")
	}
	return pluginapi.UIRPCResponse{Result: raw}, nil
}
