// handlers.go 实现 OnUIAction 与 OnUIRPC 入口、session.deleteNote / slot.invoke 协议适配、
// 动作统一路由及表单/JSON 载荷解析辅助。
package worktree

import (
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

type actionRequest struct {
	actionID     string
	sessionID    string
	slotID       string
	gestureToken string
	values       map[string]json.RawMessage
	rawPayload   json.RawMessage
}

func (s *worktreeService) handleUIAction(ctx context.Context, req pluginapi.UIActionRequest, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	ar := parseUIActionRequest(req)
	_, err := s.dispatchAction(ctx, ar, host)
	return err
}

func (s *worktreeService) handleUIRPC(ctx context.Context, req pluginapi.UIRPCRequest, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	method := strings.TrimSpace(req.Method)
	switch method {
	case rpcMethodDeleteNote:
		return s.handleDeleteNoteRPC(ctx, req, host)
	case rpcMethodSlotInvoke:
		return s.handleSlotInvokeRPC(ctx, req, host)
	default:
		ar := parseRPCActionRequest(method, req)
		res, err := s.dispatchAction(ctx, ar, host)
		if err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
		return encodeRPCResult(res)
	}
}

func (s *worktreeService) handleDeleteNoteRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	var args struct {
		SessionID string `json:"sessionId,omitempty"`
	}
	if len(bytes.TrimSpace(req.Args)) > 0 {
		if err := json.Unmarshal(req.Args, &args); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid session.deleteNote args")
		}
	}
	sid := firstNonEmpty(args.SessionID, req.SessionID)
	if sid == "" {
		return encodeRPCResult(deleteNoteRPCResult{Show: false})
	}
	h := s.resolveHost(host)
	if h == nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}

	st, err := h.Worktree().Status(ctx, pluginapi.WorktreeStatusRequest{
		SessionID: sid,
		Refresh:   true,
	})
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	if strings.TrimSpace(st.SessionID) == "" {
		st.SessionID = sid
	}
	s.mu.Lock()
	s.statuses[sid] = st
	s.mu.Unlock()

	res := buildDeleteNoteRPCResult(s.currentLocale(h), st)
	return encodeRPCResult(res)
}

func (s *worktreeService) handleSlotInvokeRPC(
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
	if len(bytes.TrimSpace(req.Args)) > 0 {
		if err := json.Unmarshal(req.Args, &args); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid slot.invoke args")
		}
	}
	slotID := firstNonEmpty(args.SlotID, req.SurfaceID)
	sid := firstNonEmpty(args.SessionID, req.SessionID)
	actID := strings.TrimSpace(args.ActionID)
	if actID == "" {
		switch slotID {
		case DeleteNoteSlotID:
			return s.handleDeleteNoteRPC(ctx, pluginapi.UIRPCRequest{
				SurfaceID: slotID,
				Method:    rpcMethodDeleteNote,
				SessionID: sid,
				Args:      args.Payload,
			}, host)
		case SettingsSlotID:
			actID = actionRefreshList
		case ComposerChipSlotID:
			actID = rpcMethodStatus
		default:
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "slot.invoke requires actionId")
		}
	}

	ar := actionRequest{
		actionID:     actID,
		sessionID:    sid,
		slotID:       slotID,
		gestureToken: strings.TrimSpace(args.GestureToken),
		values:       decodeFlatValues(args.Payload),
		rawPayload:   args.Payload,
	}
	if ar.gestureToken == "" {
		ar.gestureToken, _, _ = readStringValue(ar.values, "gestureToken")
	}
	res, err := s.dispatchAction(ctx, ar, host)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	return encodeRPCResult(res)
}

func (s *worktreeService) dispatchAction(ctx context.Context, ar actionRequest, host *pluginsdk.Host) (any, error) {
	actID := strings.TrimSpace(ar.actionID)
	switch {
	case actID == actionSaveConfig || actID == rpcMethodSaveConfig || actID == ctrlFetchFirst || actID == ctrlAutoClean:
		return s.execSaveConfig(ctx, ar, host)

	case actID == actionCleanNow || actID == rpcMethodClean:
		return s.execClean(ctx, ar, host)

	case actID == actionRefreshList || actID == rpcMethodList:
		return s.execRefreshList(ctx, ar, host)

	case actID == actionPagePrev:
		return s.execTurnPage(ctx, -1, host)

	case actID == actionPageNext:
		return s.execTurnPage(ctx, 1, host)

	case actID == actionSetProjectPick || actID == rpcMethodSetProjectPick:
		return s.execSetProjectPick(ctx, ar, host)

	case actID == actionMerge || actID == rpcMethodMerge || strings.HasPrefix(actID, itemActionMergePrefix):
		return s.execMerge(ctx, ar, host)

	case actID == actionSync || actID == rpcMethodSync || strings.HasPrefix(actID, itemActionSyncPrefix):
		return s.execSync(ctx, ar, false, host)

	case actID == actionAbortSync || actID == rpcMethodAbortSync || strings.HasPrefix(actID, itemActionAbortSyncPrefix):
		return s.execSync(ctx, ar, true, host)

	case actID == actionRemove || actID == rpcMethodRemove || strings.HasPrefix(actID, itemActionRemovePrefix):
		return s.execRemove(ctx, ar, false, host)

	case actID == actionClearError || actID == rpcMethodClearError || strings.HasPrefix(actID, itemActionClearErrorPrefix):
		return s.execRemove(ctx, ar, true, host)

	case actID == rpcMethodStatus:
		return s.execStatus(ctx, ar, host)

	case actID == rpcMethodGetConfig:
		return s.execGetConfig(ctx, host)

	case actID == actionOpenSettings:
		return s.execOpenSettings(ctx, ar, host)

	default:
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "unknown worktree action "+actID)
	}
}

func mergeConfigFromAction(
	base pluginapi.WorktreeConfig,
	ar actionRequest,
	txt worktreeTexts,
) (pluginapi.WorktreeConfig, error) {
	next := base
	if next.KeepLimit <= 0 {
		next.KeepLimit = defaultKeepLimit
	}

	values := ar.values
	if rawCfg, ok := values["config"]; ok && len(bytes.TrimSpace(rawCfg)) > 0 {
		var nested pluginapi.WorktreeConfig
		if err := json.Unmarshal(rawCfg, &nested); err != nil {
			return pluginapi.WorktreeConfig{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid config object")
		}
		next = nested
		if next.KeepLimit < minKeepLimit || next.KeepLimit > maxKeepLimit {
			return pluginapi.WorktreeConfig{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, txt.invalidKeepLimit)
		}
		return next, nil
	}

	if rootDir, ok, err := readStringValue(values, ctrlRootDir, "rootDir"); err != nil {
		return pluginapi.WorktreeConfig{}, err
	} else if ok {
		next.RootDir = strings.TrimSpace(rootDir)
	}
	if fetchFirst, ok, err := readBoolValue(values, ctrlFetchFirst, "fetchFirst"); err != nil {
		return pluginapi.WorktreeConfig{}, err
	} else if ok {
		next.FetchFirst = fetchFirst
	}
	if autoClean, ok, err := readBoolValue(values, ctrlAutoClean, "autoClean"); err != nil {
		return pluginapi.WorktreeConfig{}, err
	} else if ok {
		next.AutoClean = autoClean
	}
	if keepVal, ok, err := readIntOrStringIntValue(values, ctrlKeepLimit, "keepLimit"); err != nil {
		return pluginapi.WorktreeConfig{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, txt.invalidKeepLimit)
	} else if ok {
		if keepVal < minKeepLimit || keepVal > maxKeepLimit {
			return pluginapi.WorktreeConfig{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, txt.invalidKeepLimit)
		}
		next.KeepLimit = keepVal
	}
	return next, nil
}

func parseUIActionRequest(req pluginapi.UIActionRequest) actionRequest {
	sid := strings.TrimSpace(req.SessionID)
	if sid == "" {
		sid = extractSessionIDFromSurface(req.SurfaceID)
	}
	ar := actionRequest{
		actionID:   strings.TrimSpace(req.ActionID),
		sessionID:  sid,
		slotID:     strings.TrimSpace(req.SlotID),
		rawPayload: req.Payload,
	}
	if len(bytes.TrimSpace(req.Payload)) > 0 {
		if ev, err := pluginsdk.DecodeUIActionEvent(req); err == nil {
			if strings.TrimSpace(ev.ActionID) != "" {
				ar.actionID = strings.TrimSpace(ev.ActionID)
			}
			ar.values = ev.Values
			ar.gestureToken = strings.TrimSpace(ev.GestureToken)
		} else {
			ar.values = decodeFlatValues(req.Payload)
			ar.gestureToken, _, _ = readStringValue(ar.values, "gestureToken")
		}
	}
	if ar.values == nil {
		ar.values = map[string]json.RawMessage{}
	}
	return ar
}

func parseRPCActionRequest(method string, req pluginapi.UIRPCRequest) actionRequest {
	vals := decodeFlatValues(req.Args)
	tok, _, _ := readStringValue(vals, "gestureToken")
	sid := strings.TrimSpace(req.SessionID)
	if sid == "" {
		sid = extractSessionIDFromSurface(req.SurfaceID)
	}
	return actionRequest{
		actionID:     strings.TrimSpace(method),
		sessionID:    sid,
		slotID:       strings.TrimSpace(req.SurfaceID),
		gestureToken: strings.TrimSpace(tok),
		values:       vals,
		rawPayload:   req.Args,
	}
}

func extractSessionIDFromSurface(surfaceID string) string {
	const prefix = "session:"
	if !strings.HasPrefix(surfaceID, prefix) {
		return ""
	}
	rest := surfaceID[len(prefix):]
	sid, tail, ok := strings.Cut(rest, ":")
	if !ok || sid == "" || tail == "" || strings.ContainsAny(sid, " \t\r\n") {
		return ""
	}
	return sid
}

func decodeFlatValues(raw json.RawMessage) map[string]json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return map[string]json.RawMessage{}
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &out); err != nil || out == nil {
		return map[string]json.RawMessage{}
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

func readIntOrStringIntValue(values map[string]json.RawMessage, keys ...string) (int, bool, error) {
	for _, k := range keys {
		raw, ok := values[k]
		if !ok || len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var n int
		if err := json.Unmarshal(raw, &n); err == nil {
			return n, true, nil
		}
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			parsed, err := strconv.Atoi(strings.TrimSpace(s))
			if err != nil {
				return 0, false, pluginapi.NewError(pluginapi.CodeInvalidArgument, k+" must be integer")
			}
			return parsed, true, nil
		}
		return 0, false, pluginapi.NewError(pluginapi.CodeInvalidArgument, k+" must be integer")
	}
	return 0, false, nil
}

func encodeRPCResult(v any) (pluginapi.UIRPCResponse, error) {
	encoded, err := json.Marshal(v)
	if err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidResult, "failed to encode ui rpc result")
	}
	return pluginapi.UIRPCResponse{Result: encoded}, nil
}
