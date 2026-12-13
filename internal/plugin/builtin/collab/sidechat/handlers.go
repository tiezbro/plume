// handlers.go 实现 OnUIAction 与 OnUIRPC 入口路由、设置读写 RPC、划选提问、排队条转侧聊与参数解析辅助。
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
	case rpcMethodOpenSession:
		return s.handleOpenSessionRPC(ctx, req, h)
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
	_ = s.publishSettings(ctx, host)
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
	_ = s.publishSettings(ctx, host)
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
	s.mu.Lock()
	confirmEnabled := s.settings.ConfirmCloseEnabled()
	panel := s.mountedPanels[req.SurfaceID]
	activeParent := s.activeParentID
	s.mu.Unlock()

	parentID := s.resolveTopParentID(ctx, host, firstNonEmpty(panel.ParentSessionID, req.SessionID, activeParent))
	var active tabBinding
	hasTab := false
	if parentID != "" {
		s.mu.Lock()
		active, hasTab = s.bindings.activeTab(parentID)
		s.mu.Unlock()
	}

	if !confirmEnabled || !hasTab || active.SideID == "" {
		return encodeRPCJSON(map[string]any{"preventClose": false, "allow": true})
	}
	if s.sideSessionHasMessages(ctx, host, active.SideID) {
		txt := textsForLocale(s.currentLocale(host))
		return encodeRPCJSON(map[string]any{
			"preventClose": true,
			"allow":        false,
			"message":      txt.closeConfirmDetail,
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

	case act == actionSaveSettings || act == ctrlConfirmCloseTab || act == ctrlDefaultModel:
		return s.execSettingsAction(ctx, inv, host)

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
		_ = s.publishPanelsForParent(ctx, host, pid)
		_ = s.publishStartPaneForParent(ctx, host, pid)
		return map[string]any{"ok": true, "parentSessionId": pid, "tabId": tab.TabID, "sessionId": tab.SideID}, nil

	case strings.HasPrefix(act, actionDispatchPrefix):
		return s.execBannerDispatchAction(ctx, inv, host)

	default:
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "unknown sidechat action "+act)
	}
}

func (s *sideChatService) execQuoteAction(ctx context.Context, inv uiInvocation, host *pluginsdk.Host) (any, error) {
	rawText, _, err := readStringValue(inv.values, "text", "selectedText", "quote")
	if err != nil {
		return nil, err
	}
	quote := strings.TrimSpace(rawText)
	if quote == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "quote action requires non-empty selected text")
	}
	quote = truncateRunes(quote, maxQuoteRunes)
	autoSend, _, _ := readBoolValue(inv.values, "autoSend")

	parentID := s.resolveTopParentID(ctx, host, inv.sessionID)
	if parentID == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "quote action requires an active parent session")
	}

	tab, err := s.activateOrCreateTab(ctx, host, activateTabOpts{
		parentID:     parentID,
		allowReuse:   true,
		preferActive: true,
	})
	if err != nil {
		return nil, err
	}

	draft := formatQuoteDraft(quote)
	if autoSend {
		if _, err := sendToSession(ctx, host, tab.SideID, draft); err != nil {
			return nil, err
		}
	} else {
		if _, err := draftToSession(ctx, host, tab.SideID, draft); err != nil {
			return nil, err
		}
	}

	_ = s.publishPanelsForParent(ctx, host, parentID)
	_ = s.publishStartPaneForParent(ctx, host, parentID)
	if inv.gestureToken != "" && host != nil {
		_ = host.HostAction(ctx, uischema.HostAction{
			Kind:         uischema.HostActionOpenPanel,
			Target:       PanelSlotID,
			Payload:      map[string]any{"parentSessionId": parentID, "sessionId": tab.SideID, "tabId": tab.TabID},
			GestureToken: inv.gestureToken,
		})
	}
	return map[string]any{
		"ok":              true,
		"parentSessionId": parentID,
		"tabId":           tab.TabID,
		"sessionId":       tab.SideID,
		"draft":           draft,
		"panelSlotId":     PanelSlotID,
	}, nil
}

func formatQuoteDraft(quote string) string {
	lines := strings.Split(strings.ReplaceAll(quote, "\r\n", "\n"), "\n")
	for i, line := range lines {
		lines[i] = "> " + line
	}
	return strings.Join(lines, "\n") + "\n\n"
}

func (s *sideChatService) execQueueAction(ctx context.Context, inv uiInvocation, host *pluginsdk.Host) (any, error) {
	parentID := s.resolveTopParentID(ctx, host, inv.sessionID)
	if parentID == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "queue action requires an active parent session")
	}
	itemID, _, _ := readStringValue(inv.values, "itemId", "queueItemId", "id")
	text, _, _ := readStringValue(inv.values, "text", "displayText")
	itemID = strings.TrimSpace(itemID)
	text = strings.TrimSpace(text)

	if text == "" && itemID != "" && host != nil {
		if listResp, err := host.ParentQueue().List(ctx, pluginapi.ParentEnqueueListRequest{
			ParentSessionID: parentID,
			SessionID:       parentID,
		}); err == nil {
			for _, it := range listResp.Items {
				if it.QueueItemID == itemID {
					text = firstNonEmpty(it.DisplayText, it.Text)
					break
				}
			}
		}
	}
	if text == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "queue action requires non-empty queue item text")
	}

	// 对齐旧版语义：排队条转侧聊优先复用最早打开的侧聊标签，无标签时新建。
	tab, err := s.activateOrCreateTab(ctx, host, activateTabOpts{
		parentID:     parentID,
		allowReuse:   true,
		preferActive: false,
	})
	if err != nil {
		return nil, err
	}

	// 因为只有目标侧聊成功受理后才可删除源队列项，防止目标拒发时永久丢消息，所以先发后清。
	if _, err := sendToSession(ctx, host, tab.SideID, text); err != nil {
		return nil, err
	}
	removed := 0
	if itemID != "" && host != nil {
		if clearResp, cErr := host.ParentQueue().Clear(ctx, pluginapi.ParentEnqueueClearRequest{
			ParentSessionID: parentID,
			SessionID:       parentID,
			QueueItemID:     itemID,
		}); cErr == nil {
			removed = clearResp.Cleared
		}
	}

	_ = s.publishPanelsForParent(ctx, host, parentID)
	_ = s.publishStartPaneForParent(ctx, host, parentID)
	if inv.gestureToken != "" && host != nil {
		_ = host.HostAction(ctx, uischema.HostAction{
			Kind:         uischema.HostActionOpenPanel,
			Target:       PanelSlotID,
			Payload:      map[string]any{"parentSessionId": parentID, "sessionId": tab.SideID, "tabId": tab.TabID},
			GestureToken: inv.gestureToken,
		})
	}
	return map[string]any{
		"ok":              true,
		"parentSessionId": parentID,
		"tabId":           tab.TabID,
		"sessionId":       tab.SideID,
		"removedItemId":   itemID,
		"cleared":         removed,
	}, nil
}

func (s *sideChatService) execSettingsAction(ctx context.Context, inv uiInvocation, host *pluginsdk.Host) (any, error) {
	s.mu.Lock()
	next := s.settings
	optMap := make(map[string]string, len(s.modelOptionMap))
	for k, v := range s.modelOptionMap {
		optMap[k] = v
	}
	s.mu.Unlock()

	if rawModel, ok, err := readStringValue(inv.values, ctrlDefaultModel, "defaultModelId"); err != nil {
		return nil, err
	} else if ok {
		rawModel = strings.TrimSpace(rawModel)
		if mapped, exists := optMap[rawModel]; exists {
			next.DefaultModelID = mapped
		} else if rawModel == modelOptionFollowMainID {
			next.DefaultModelID = ""
		} else {
			next.DefaultModelID = rawModel
		}
	}
	if confirmVal, ok, err := readBoolValue(inv.values, ctrlConfirmCloseTab, "confirmCloseTab"); err != nil {
		return nil, err
	} else if ok {
		v := confirmVal
		next.ConfirmCloseTab = &v
	}

	s.mu.Lock()
	s.settings = next
	s.mu.Unlock()

	if err := s.persistSettings(ctx, host); err != nil {
		return nil, err
	}
	if err := s.publishSettings(ctx, host); err != nil {
		return nil, err
	}
	s.refreshAllMountedPanels(ctx, host)

	if inv.actionID == actionSaveSettings && host != nil {
		txt := textsForLocale(s.currentLocale(host))
		_ = host.HostAction(ctx, uischema.HostAction{
			Kind:    uischema.HostActionNotify,
			Payload: map[string]any{"title": txt.settingsSavedToast, "level": "success"},
		})
	}
	return map[string]any{
		"ok":              true,
		"defaultModelId":  next.DefaultModelID,
		"confirmCloseTab": next.ConfirmCloseEnabled(),
	}, nil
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
	_ = s.publishSettings(ctx, host)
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
