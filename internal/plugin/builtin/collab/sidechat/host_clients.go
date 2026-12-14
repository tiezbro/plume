// host_clients.go 封装面向宿主受控能力（sessions.read/write、sessions.peer、store KV）的纯标准库类型化调用辅助。
package sidechat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

const (
	hostQueryTimeout  = 5 * time.Second
	maxMessagesPerReq = 500
)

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

// listAllSessions 按 HasMore 翻页拉取全部可见会话摘要，供启动对账与派单去向筛选使用。
func listAllSessions(ctx context.Context, host *pluginsdk.Host) ([]sessionMeta, error) {
	var all []sessionMeta
	offset := 0
	for {
		var resp struct {
			Sessions []sessionMeta `json:"sessions"`
			Total    int           `json:"total,omitempty"`
			HasMore  bool          `json:"hasMore"`
		}
		err := callHostJSON(ctx, host, pluginapi.CapSessionsRead, "list", "", "", map[string]any{
			"limit":  200,
			"offset": offset,
		}, &resp)
		if err != nil {
			return nil, err
		}
		all = append(all, resp.Sessions...)
		if !resp.HasMore || len(resp.Sessions) == 0 {
			break
		}
		nextOffset := offset + len(resp.Sessions)
		if nextOffset <= offset || (resp.Total > 0 && nextOffset >= resp.Total) {
			break
		}
		offset = nextOffset
	}
	return all, nil
}

type hostModelEntry struct {
	ID         string `json:"id"`
	ModelID    string `json:"modelId,omitempty"`
	ProviderID string `json:"providerId,omitempty"`
	Provider   string `json:"provider,omitempty"`
	AgentID    string `json:"agentId,omitempty"`
	PluginID   string `json:"pluginId,omitempty"`
	HarnessID  string `json:"harnessId,omitempty"`
	Name       string `json:"name,omitempty"`
}

func (m hostModelEntry) resolvedHarnessID() string {
	return firstNonEmpty(m.HarnessID, m.AgentID, m.PluginID, m.ProviderID)
}

func fetchAvailableModels(ctx context.Context, host *pluginsdk.Host) ([]hostModelEntry, error) {
	var resp struct {
		Models []hostModelEntry `json:"models"`
	}
	if err := callHostJSON(ctx, host, pluginapi.CapSessionsRead, "models", "", "", nil, &resp); err != nil {
		return nil, err
	}
	return resp.Models, nil
}

type parentReportMeta struct {
	Status   string `json:"status,omitempty"`
	Running  bool   `json:"running,omitempty"`
	PlanMode bool   `json:"planMode,omitempty"`
}

func fetchParentReportMeta(ctx context.Context, host *pluginsdk.Host, parentID string) (parentReportMeta, bool) {
	pid := strings.TrimSpace(parentID)
	if host == nil || pid == "" {
		return parentReportMeta{}, false
	}
	rep, err := host.Subsessions().Report(ctx, pluginapi.SubsessionReportRequest{SessionID: pid})
	if err != nil {
		return parentReportMeta{}, false
	}
	var out parentReportMeta
	if raw := bytes.TrimSpace(rep.Report); len(raw) > 0 && raw[0] == '{' {
		_ = json.Unmarshal(raw, &out)
	}
	if out.Status == "" && rep.State != "" {
		out.Status = string(rep.State)
	}
	if !out.Running && (rep.State == pluginapi.CollabTaskStateRunning ||
		strings.EqualFold(out.Status, "running") || strings.EqualFold(out.Status, "working")) {
		out.Running = true
	}
	return out, true
}

func fetchSessionMessages(ctx context.Context, host *pluginsdk.Host, sessionID string) ([]chatMessage, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "sessionId is required")
	}
	var all []chatMessage
	offset := 0
	for {
		var resp struct {
			Messages []chatMessage `json:"messages"`
			Total    int           `json:"total,omitempty"`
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
		nextOffset := offset + len(resp.Messages)
		// 仅当 offset 实际推进且未触及声明总数时继续翻页，突破固定页数上限并防止异常宿主死循环。
		if nextOffset <= offset || (resp.Total > 0 && nextOffset >= resp.Total) {
			break
		}
		offset = nextOffset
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

// pluginErrorCode 从插件协议结构化错误中提取稳定错误码；非协议错误返回空码。
func pluginErrorCode(err error) pluginapi.Code {
	if err == nil {
		return ""
	}
	var pe *pluginapi.Error
	if errors.As(err, &pe) && pe != nil {
		return pe.Code
	}
	return ""
}

// deleteSessionTree 在删除前强制核验目标会话必须是归属 ownerID 的真侧聊子会话，
// 绝不误删顶层会话或其他插件子会话。
func deleteSessionTree(ctx context.Context, host *pluginsdk.Host, ownerID, sessionID string) error {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil
	}
	meta, err := fetchSessionMeta(ctx, host, sid)
	if err != nil {
		if pluginErrorCode(err) == pluginapi.CodeNotFound {
			return nil
		}
		return err
	}
	if !meta.isSideChatChild(ownerID) {
		return pluginapi.NewError(
			pluginapi.CodePermissionDenied,
			"sidechat: refusing to delete non-sidechat session "+sid,
		)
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

// resolveModelForLaunch 校验并解析新建侧聊或「开新会话」派单的目标模型：
// 当宿主返回非空可用模型目录时，严格核验显式模型、默认模型或父会话绑定引擎仍可用，拒绝静默回退到其他收费模型。
func (s *sideChatService) resolveModelForLaunch(
	ctx context.Context,
	host *pluginsdk.Host,
	chosenModel string,
	parentMeta sessionMeta,
) (string, error) {
	chosen := strings.TrimSpace(chosenModel)
	s.mu.Lock()
	defaultModel := strings.TrimSpace(s.settings.DefaultModelID)
	s.mu.Unlock()

	models, mErr := fetchAvailableModels(ctx, host)
	hasCatalog := mErr == nil && len(models) > 0

	matchByID := func(want string) (string, bool) {
		for _, m := range models {
			if strings.TrimSpace(m.ID) == want || strings.TrimSpace(m.ModelID) == want {
				return firstNonEmpty(m.ID, m.ModelID), true
			}
		}
		return "", false
	}
	matchByHarness := func(wantHarness, wantModel string) (string, bool) {
		if wantModel != "" {
			for _, m := range models {
				if m.resolvedHarnessID() == wantHarness && (strings.TrimSpace(m.ID) == wantModel || strings.TrimSpace(m.ModelID) == wantModel) {
					return firstNonEmpty(m.ID, m.ModelID), true
				}
			}
		}
		for _, m := range models {
			if m.resolvedHarnessID() == wantHarness {
				return firstNonEmpty(m.ID, m.ModelID), true
			}
		}
		return "", false
	}

	if chosen != "" {
		if !hasCatalog {
			return chosen, nil
		}
		if id, ok := matchByID(chosen); ok {
			return id, nil
		}
		return "", pluginapi.NewError(
			pluginapi.CodeDependencyMissing,
			fmt.Sprintf("sidechat: selected model/engine %q is unavailable; refusing silent fallback", chosen),
		)
	}
	if defaultModel != "" {
		if !hasCatalog {
			return defaultModel, nil
		}
		if id, ok := matchByID(defaultModel); ok {
			return id, nil
		}
		return "", pluginapi.NewError(
			pluginapi.CodeDependencyMissing,
			fmt.Sprintf("sidechat: default model/engine %q is unavailable; refusing silent fallback", defaultModel),
		)
	}

	wantModel := strings.TrimSpace(parentMeta.Model)
	wantHarness := strings.TrimSpace(parentMeta.HarnessID)
	if wantHarness != "" || wantModel != "" {
		if !hasCatalog {
			return wantModel, nil
		}
		if wantHarness != "" {
			if id, ok := matchByHarness(wantHarness, wantModel); ok {
				return id, nil
			}
		} else if id, ok := matchByID(wantModel); ok {
			return id, nil
		}
		return "", pluginapi.NewError(
			pluginapi.CodeDependencyMissing,
			fmt.Sprintf("sidechat: bound engine/model (harness=%q model=%q) is unavailable; refusing silent fallback", wantHarness, wantModel),
		)
	}
	return "", nil
}
