// host_clients.go 封装面向宿主受控能力（sessions.read/write、sessions.peer、store KV）的纯标准库类型化调用辅助。
package sidechat

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

const (
	hostQueryTimeout  = 5 * time.Second
	maxMessagesPerReq = 500
)

type modelOption struct {
	ID       string
	Label    string
	Provider string
}

func detachedGlobalContext(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	qCtx, cancel := context.WithTimeout(context.Background(), timeout)
	if parent == nil {
		return qCtx, cancel
	}
	if parent.Err() != nil {
		cancel()
		return qCtx, cancel
	}
	stop := context.AfterFunc(parent, cancel)
	return qCtx, func() {
		stop()
		cancel()
	}
}

func callHostJSON(
	ctx context.Context,
	host *pluginsdk.Host,
	cap pluginapi.Capability,
	action, callID, sessionID string,
	reqVal, respDst any,
) error {
	if host == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	rawReq := json.RawMessage(`{}`)
	if reqVal != nil {
		b, err := json.Marshal(reqVal)
		if err != nil {
			return pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode capability payload")
		}
		rawReq = b
	}
	res, err := host.Capability(ctx, cap, action, callID, sessionID, rawReq)
	if err != nil {
		return err
	}
	if respDst == nil || len(bytes.TrimSpace(res.Data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(res.Data, respDst); err != nil {
		return pluginapi.NewError(pluginapi.CodeProtocolError, "failed to decode capability result")
	}
	return nil
}

func fetchSessionMeta(ctx context.Context, host *pluginsdk.Host, sessionID string) (sessionMeta, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return sessionMeta{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "sessionId is required")
	}
	var resp struct {
		Session sessionMeta `json:"session"`
	}
	err := callHostJSON(ctx, host, pluginapi.CapSessionsRead, "get", "", sid, map[string]string{
		"sessionId": sid,
	}, &resp)
	if err != nil {
		return sessionMeta{}, err
	}
	if strings.TrimSpace(resp.Session.ID) == "" {
		resp.Session.ID = sid
	}
	return resp.Session, nil
}

func listChildSessions(ctx context.Context, host *pluginsdk.Host, parentID string) ([]sessionMeta, error) {
	payload := map[string]any{
		"limit": 200,
	}
	if pid := strings.TrimSpace(parentID); pid != "" {
		payload["parentId"] = pid
	}
	var resp struct {
		Sessions []sessionMeta `json:"sessions"`
	}
	if err := callHostJSON(ctx, host, pluginapi.CapSessionsRead, "list", "", parentID, payload, &resp); err != nil {
		return nil, err
	}
	return resp.Sessions, nil
}

func fetchSessionMessages(ctx context.Context, host *pluginsdk.Host, sessionID string) ([]chatMessage, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "sessionId is required")
	}
	var all []chatMessage
	offset := 0
	for pageIdx := 0; pageIdx < 10; pageIdx++ {
		var resp struct {
			Messages []chatMessage `json:"messages"`
			HasMore  bool          `json:"hasMore"`
		}
		err := callHostJSON(ctx, host, pluginapi.CapSessionsRead, "messages", "", sid, map[string]any{
			"sessionId": sid,
			"offset":    offset,
			"limit":     maxMessagesPerReq,
		}, &resp)
		if err != nil {
			return nil, err
		}
		all = append(all, resp.Messages...)
		if !resp.HasMore || len(resp.Messages) == 0 {
			break
		}
		offset += len(resp.Messages)
	}
	return all, nil
}

func fetchPendingApprovalsCount(ctx context.Context, host *pluginsdk.Host, sessionID string) int {
	sid := strings.TrimSpace(sessionID)
	if host == nil || sid == "" {
		return 0
	}
	var resp struct {
		Approval json.RawMessage `json:"approval"`
	}
	if err := callHostJSON(ctx, host, pluginapi.CapSessionsRead, "approval", "", sid, map[string]string{
		"sessionId": sid,
	}, &resp); err != nil {
		return 0
	}
	raw := bytes.TrimSpace(resp.Approval)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return 0
	}
	if raw[0] == '[' {
		var arr []json.RawMessage
		if json.Unmarshal(raw, &arr) == nil {
			return len(arr)
		}
		return 0
	}
	if raw[0] == '{' && !bytes.Equal(raw, []byte("{}")) {
		return 1
	}
	return 0
}

func fetchAvailableModels(ctx context.Context, host *pluginsdk.Host) []modelOption {
	if host == nil {
		return nil
	}
	qCtx, cancel := detachedGlobalContext(ctx, hostQueryTimeout)
	defer cancel()

	var resp struct {
		Models json.RawMessage `json:"models"`
	}
	if err := callHostJSON(qCtx, host, pluginapi.CapSessionsRead, "models", "", "", nil, &resp); err != nil {
		return nil
	}
	raw := bytes.TrimSpace(resp.Models)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil
	}

	var objList []struct {
		ID       string `json:"id"`
		ModelID  string `json:"modelId"`
		Name     string `json:"name"`
		Provider string `json:"provider"`
	}
	if json.Unmarshal(raw, &objList) == nil && len(objList) > 0 {
		out := make([]modelOption, 0, len(objList))
		seen := make(map[string]bool, len(objList))
		for _, item := range objList {
			id := firstNonEmpty(item.ID, item.ModelID)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			label := firstNonEmpty(item.Name, id)
			if p := strings.TrimSpace(item.Provider); p != "" && !strings.Contains(label, p) {
				label = label + " (" + p + ")"
			}
			out = append(out, modelOption{ID: id, Label: label, Provider: strings.TrimSpace(item.Provider)})
		}
		return out
	}

	var strList []string
	if json.Unmarshal(raw, &strList) == nil && len(strList) > 0 {
		out := make([]modelOption, 0, len(strList))
		seen := make(map[string]bool, len(strList))
		for _, id := range strList {
			id = strings.TrimSpace(id)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, modelOption{ID: id, Label: id})
		}
		return out
	}
	return nil
}

func sendToSession(ctx context.Context, host *pluginsdk.Host, sessionID, text string) (pluginsdk.SessionSendResult, error) {
	var out pluginsdk.SessionSendResult
	err := callHostJSON(ctx, host, pluginapi.CapSessionsWrite, "send", "", strings.TrimSpace(sessionID), pluginsdk.SessionSendRequest{
		SessionID: strings.TrimSpace(sessionID),
		Text:      text,
	}, &out)
	return out, err
}

func draftToSession(ctx context.Context, host *pluginsdk.Host, sessionID, text string) (pluginsdk.SessionSendResult, error) {
	var out pluginsdk.SessionSendResult
	err := callHostJSON(ctx, host, pluginapi.CapSessionsWrite, "draft", "", strings.TrimSpace(sessionID), pluginsdk.SessionSendRequest{
		SessionID: strings.TrimSpace(sessionID),
		Text:      text,
		Draft:     true,
	}, &out)
	return out, err
}

func stopSession(ctx context.Context, host *pluginsdk.Host, sessionID string) error {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "sessionId is required")
	}
	return callHostJSON(ctx, host, pluginapi.CapSessionsWrite, "stop", "", sid, map[string]string{
		"sessionId": sid,
	}, nil)
}

func deleteSessionTree(ctx context.Context, host *pluginsdk.Host, sessionID string) error {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil
	}
	return callHostJSON(ctx, host, pluginapi.CapSessionsWrite, "delete", "", sid, map[string]any{
		"sessionId": sid,
		"tree":      true,
	}, nil)
}

// sendPeerLetterFromParent 以父顶层会话身份经 sessions.peer/send 寄送跨会话单向信。
// 因为宿主 capext/peer_sessions.go 严格要求 sessions.peer 的 req.SessionID 为未归档顶层会话，
// 所以侧聊子会话调用 send_to_session 时必须显式传入父会话 ID 作为请求会话归属。
func sendPeerLetterFromParent(
	ctx context.Context,
	host *pluginsdk.Host,
	callID, parentID, to, message string,
) (pluginapi.PeerSendResponse, error) {
	var out pluginapi.PeerSendResponse
	err := callHostJSON(ctx, host, pluginapi.CapSessionPeer, "send", callID, strings.TrimSpace(parentID), pluginapi.PeerSendRequest{
		To:      strings.TrimSpace(to),
		Message: message,
	}, &out)
	return out, err
}

func loadKVJSON(ctx context.Context, host *pluginsdk.Host, key string, dst any) (bool, error) {
	if host == nil {
		return false, nil
	}
	raw, found, err := host.Store().Get(ctx, key)
	if err != nil || !found || len(bytes.TrimSpace(raw)) == 0 {
		return false, err
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return false, err
	}
	return true, nil
}

func saveKVJSON(ctx context.Context, host *pluginsdk.Host, key string, val any) error {
	if host == nil {
		return nil
	}
	return host.Store().Set(ctx, key, val)
}
