// handlers.go 实现 OnUIRPC 入口、session.deleteNote / slot.invoke 协议适配、
// I24 强类型动作路由及严格 JSON 字段解码辅助（零同义键与表单分页分支）。
package worktree

import (
	"bytes"
	"context"
	"encoding/json"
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
	switch strings.TrimSpace(ar.actionID) {
	case actionSaveConfig, rpcMethodSaveConfig:
		return s.execSaveConfig(ctx, ar, host)

	case actionCleanNow, rpcMethodClean:
		return s.execClean(ctx, ar, host)

	case actionRefreshList, rpcMethodList:
		return s.execRefreshList(ctx, ar, host)

	case actionSetProjectPick, rpcMethodSetProjectPick:
		return s.execSetProjectPick(ctx, ar, host)

	case actionMerge, rpcMethodMerge:
		return s.execMerge(ctx, ar, host)

	case actionSync, rpcMethodSync:
		return s.execSync(ctx, ar, false, host)

	case actionAbortSync, rpcMethodAbortSync:
		return s.execSync(ctx, ar, true, host)

	case actionRemove, rpcMethodRemove:
		return s.execRemove(ctx, ar, false, host)

	case actionClearError, rpcMethodClearError:
		return s.execRemove(ctx, ar, true, host)

	case rpcMethodStatus:
		return s.execStatus(ctx, ar, host)

	case rpcMethodGetConfig:
		return s.execGetConfig(ctx, host)

	case actionOpenSettings:
		return s.execOpenSettings(ctx, ar, host)

	default:
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "unknown worktree action "+strings.TrimSpace(ar.actionID))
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

	if rootDir, ok, err := readStringValue(values, "rootDir"); err != nil {
		return pluginapi.WorktreeConfig{}, err
	} else if ok {
		next.RootDir = strings.TrimSpace(rootDir)
	}
	if fetchFirst, ok, err := readBoolValue(values, "fetchFirst"); err != nil {
		return pluginapi.WorktreeConfig{}, err
	} else if ok {
		next.FetchFirst = fetchFirst
	}
	if autoClean, ok, err := readBoolValue(values, "autoClean"); err != nil {
		return pluginapi.WorktreeConfig{}, err
	} else if ok {
		next.AutoClean = autoClean
	}
	if keepVal, ok, err := readIntValue(values, "keepLimit"); err != nil {
		return pluginapi.WorktreeConfig{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, txt.invalidKeepLimit)
	} else if ok {
		if keepVal < minKeepLimit || keepVal > maxKeepLimit {
			return pluginapi.WorktreeConfig{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, txt.invalidKeepLimit)
		}
		next.KeepLimit = keepVal
	}
	return next, nil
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

func readStringValue(values map[string]json.RawMessage, key string) (string, bool, error) {
	raw, ok := values[key]
	if !ok || len(bytes.TrimSpace(raw)) == 0 {
		return "", false, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false, pluginapi.NewError(pluginapi.CodeInvalidArgument, key+" must be string")
	}
	return s, true, nil
}

func readBoolValue(values map[string]json.RawMessage, key string) (bool, bool, error) {
	raw, ok := values[key]
	if !ok || len(bytes.TrimSpace(raw)) == 0 {
		return false, false, nil
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err != nil {
		return false, false, pluginapi.NewError(pluginapi.CodeInvalidArgument, key+" must be boolean")
	}
	return b, true, nil
}

func readIntValue(values map[string]json.RawMessage, key string) (int, bool, error) {
	raw, ok := values[key]
	if !ok || len(bytes.TrimSpace(raw)) == 0 {
		return 0, false, nil
	}
	var n int
	if err := json.Unmarshal(raw, &n); err != nil {
		return 0, false, pluginapi.NewError(pluginapi.CodeInvalidArgument, key+" must be integer")
	}
	return n, true, nil
}

func encodeRPCResult(v any) (pluginapi.UIRPCResponse, error) {
	encoded, err := json.Marshal(v)
	if err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidResult, "failed to encode ui rpc result")
	}
	return pluginapi.UIRPCResponse{Result: encoded}, nil
}
