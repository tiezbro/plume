// host.go 定义暴露给插件处理器的类型化 Host 客户端，封装反向能力请求、UI 发布与宿主通知。
package pluginsdk

import (
	"context"
	"encoding/json"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

// Host 是 SDK 暴露给插件处理器的受控宿主通信客户端。
// 当 callID、sessionID 或 surfaceID 留空时，自动从当前活跃 handler context 补齐归属上下文。
type Host struct {
	peer *peer
}

// Locale 返回当前宿主解析后的界面语言（zh-Hans 或 en），供插件界面与错误文案按语言渲染。
func (h *Host) Locale() string {
	if h == nil || h.peer == nil || h.peer.server == nil {
		return pluginapi.LocaleZhHans
	}
	return h.peer.server.Locale()
}

// Capability 经 capability.request 向宿主 CapabilityRouter 发起受控能力请求。
func (h *Host) Capability(ctx context.Context, capability pluginapi.Capability, action, callID, sessionID string, payload json.RawMessage) (pluginapi.CapabilityResult, error) {
	if h == nil || h.peer == nil {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	if ctx == nil {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "nil context")
	}
	if !pluginapi.ValidCapability(capability) {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unknown capability")
	}
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	if len(payload) > pluginapi.MaxPayloadBytes {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "capability payload exceeds 256 KiB limit")
	}
	if scope := scopeFromContext(ctx); scope != nil && scope.active.Load() {
		if callID == "" {
			callID = scope.callID
		}
		if sessionID == "" {
			sessionID = scope.sessionID
		}
	}

	reqBody, err := json.Marshal(pluginapi.CapabilityRequest{
		Capability: capability,
		Action:     action,
		CallID:     callID,
		SessionID:  sessionID,
		Payload:    payload,
	})
	if err != nil {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode capability request")
	}
	budgetMs := defaultCapabilityBudget
	switch capability {
	case pluginapi.CapHumanRequest, pluginapi.CapScreenCapture:
		budgetMs = defaultHumanRequestBudget
	case pluginapi.CapApprovalRequest:
		budgetMs = defaultApprovalRequestBudget
	case pluginapi.CapSSH:
		// 因为 run 需等待人工审批，upload/download 可能传输大文件，所以分配长请求超时预算。
		switch action {
		case pluginapi.SSHActionRun, pluginapi.SSHActionUpload, pluginapi.SSHActionDownload:
			budgetMs = defaultApprovalRequestBudget
		}
	case pluginapi.CapWebPreview:
		// 因为 create 离屏预检与 capture 整页拼接截图需等待真实 WebView 渲染与闸门，所以分配 60 秒请求超时预算。
		switch action {
		case pluginapi.WebPreviewActionCreate, pluginapi.WebPreviewActionCapture:
			budgetMs = 60000
		}
	case pluginapi.CapBrowser:
		// 因为 open 与 act(eval) 需等待人工审批或长步骤导航，screenshot/settings 需等待截图或 Chrome 同步，所以分配长超时预算。
		switch action {
		case pluginapi.WebBrowserActionOpen, pluginapi.WebBrowserActionAct:
			budgetMs = defaultApprovalRequestBudget
		case pluginapi.WebBrowserActionScreenshot, pluginapi.WebBrowserActionSettings:
			budgetMs = 60000
		}
	}
	respBody, err := h.peer.sendRequest(ctx, pluginapi.OpCapabilityRequest, reqBody, budgetMs)
	if err != nil {
		return pluginapi.CapabilityResult{}, err
	}
	return pluginapi.DecodeCapabilityResult(respBody)
}

// ToolProgress 向宿主发送 tool.progress 流式进度通知并续期活跃工具超时计时器。
func (h *Host) ToolProgress(ctx context.Context, progress pluginapi.ToolProgress) error {
	if h == nil || h.peer == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	if progress.CallID == "" {
		if scope := scopeFromContext(ctx); scope != nil && scope.active.Load() {
			progress.CallID = scope.callID
		}
	}
	raw, err := json.Marshal(progress)
	if err != nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode tool.progress")
	}
	if _, err := pluginapi.DecodeToolProgress(raw); err != nil {
		return err
	}
	return h.peer.sendNotifyWait(ctx, pluginapi.OpToolProgress, raw)
}

// EngineTurnEvent 向宿主发送 v2.1 engine.turn_event 外部引擎回合流式事件通知。
func (h *Host) EngineTurnEvent(ctx context.Context, ev pluginapi.EngineTurnEvent) error {
	if h == nil || h.peer == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	if scope := scopeFromContext(ctx); scope != nil && scope.active.Load() {
		if ev.TurnID == "" {
			ev.TurnID = scope.callID
		}
		if ev.SessionID == "" {
			ev.SessionID = scope.sessionID
		}
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode engine.turn_event")
	}
	if _, err := pluginapi.DecodeEngineTurnEvent(raw); err != nil {
		return err
	}
	return h.peer.sendNotifyWait(ctx, pluginapi.OpEngineTurnEvent, raw)
}

// PublishUI 向宿主发送 ui.publish 通知（原生轻槽位文档快照或 HTML/原生视图增量事件）。
// 当 MountSeq 为 0 时，优先回填当前 ui.mount 上下文序号，其次在事件发布且目标 surface 存在活跃挂载时回填 activeSeq；
// 显式传入的非零 MountSeq 始终优先透传。
func (h *Host) PublishUI(ctx context.Context, body pluginapi.UIPublishBody) error {
	if h == nil || h.peer == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	if scope := scopeFromContext(ctx); scope != nil && scope.active.Load() {
		if body.SurfaceID == "" {
			body.SurfaceID = scope.surfaceID
		}
		if body.SlotID == "" {
			body.SlotID = scope.slotID
		}
		if body.MountSeq == 0 && scope.mountSeq > 0 && body.SurfaceID == scope.surfaceID {
			body.MountSeq = scope.mountSeq
		}
	}
	if body.MountSeq == 0 && body.SurfaceID != "" && body.Event != "" {
		if activeSeq := h.peer.activeUIMountSeq(body.SurfaceID); activeSeq > 0 {
			body.MountSeq = activeSeq
		}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode ui.publish body")
	}
	if _, err := pluginapi.DecodeUIPublishBody(raw); err != nil {
		return err
	}
	return h.peer.sendNotifyWait(ctx, pluginapi.OpUIPublish, raw)
}

// PublishDocument 校验并发布一份 v2 原生轻槽位声明式文档快照。
func (h *Host) PublishDocument(ctx context.Context, revision uint64, doc uischema.Document) error {
	surfaceID := doc.ID
	slotID := string(doc.Slot)
	if scope := scopeFromContext(ctx); scope != nil && scope.active.Load() {
		if scope.surfaceID != "" {
			surfaceID = scope.surfaceID
		}
		if scope.slotID != "" {
			slotID = scope.slotID
		}
	}
	return h.PublishDocumentForSurface(ctx, surfaceID, slotID, revision, doc)
}

// PublishDocumentForSurface 向指定已挂载表面定向校验并发布原生轻槽位文档快照（支持从工具处理器等跨表面协程刷新 UI）。
func (h *Host) PublishDocumentForSurface(ctx context.Context, surfaceID, slotID string, revision uint64, doc uischema.Document) error {
	if revision < 1 || revision > uischema.MaxRevision {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "revision must be in 1..2^53-1")
	}
	if err := doc.Validate(); err != nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
	}
	rawDoc, err := json.Marshal(doc)
	if err != nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to marshal ui document")
	}
	maxBytes := uischema.MaxDocumentBytesForSlot(doc.Slot)
	if len(rawDoc) > maxBytes {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "ui document exceeds slot size limit")
	}
	if surfaceID == "" {
		surfaceID = doc.ID
	}
	if slotID == "" {
		slotID = string(doc.Slot)
	}
	return h.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: surfaceID,
		SlotID:    slotID,
		Revision:  revision,
		Document:  rawDoc,
	})
}

// PublishStartPaneItem 校验并将单条 StartPaneItem 封装为 start_pane_item 原生轻槽位文档经 ui.publish 推送给宿主。
// 当 item.SessionID 非空时自动采用 session:<sessionId>:<itemId> 作用域标识，确保按会话隔离合批。
func (h *Host) PublishStartPaneItem(ctx context.Context, revision uint64, item uischema.StartPaneItem) error {
	if h == nil || h.peer == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	if revision < 1 || revision > uischema.MaxRevision {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "revision must be in 1..2^53-1")
	}
	if err := item.Validate(); err != nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
	}
	cp := item.Clone()
	doc := uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotStartPaneItem,
		ID:            cp.ID,
		Title:         cp.Title,
		Subtitle:      cp.Subtitle,
		Priority:      cp.Order,
		Badge:         cp.Badge,
		Icon:          cp.Icon,
		StartPaneItem: cp,
	}
	if err := doc.Validate(); err != nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
	}
	rawDoc, err := json.Marshal(doc)
	if err != nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to marshal start_pane_item document")
	}
	if len(rawDoc) > uischema.MaxDocumentBytes {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "ui document exceeds 64 KiB limit")
	}
	surfaceID := cp.ID
	if cp.SessionID != "" {
		surfaceID = "session:" + cp.SessionID + ":" + cp.ID
	}
	return h.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: surfaceID,
		SlotID:    string(uischema.SlotStartPaneItem),
		Revision:  revision,
		Document:  rawDoc,
	})
}

// HostAction 校验并经 ui.host_action 请求宿主执行通知、导航或尺寸调整动作。
func (h *Host) HostAction(ctx context.Context, action uischema.HostAction) error {
	_, err := h.HostActionWithResult(ctx, action)
	return err
}

// HostActionWithResult 校验并经 ui.host_action 请求宿主执行动作，同时返回宿主响应 JSON 载荷（如 pickDirectory 的路径结果）。
func (h *Host) HostActionWithResult(ctx context.Context, action uischema.HostAction) (json.RawMessage, error) {
	if h == nil || h.peer == nil {
		return nil, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	if err := action.Validate(); err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
	}
	rawAction, err := json.Marshal(action)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to marshal host action")
	}
	req := pluginapi.UIHostActionRequest{
		Action:       string(action.Kind),
		GestureToken: action.GestureToken,
		Payload:      rawAction,
	}
	if scope := scopeFromContext(ctx); scope != nil && scope.active.Load() {
		req.SurfaceID = scope.surfaceID
		req.SessionID = scope.sessionID
	}
	reqBody, err := json.Marshal(req)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode ui.host_action request")
	}
	budgetMs := defaultCapabilityBudget
	if action.Kind == uischema.HostActionPickDirectory {
		budgetMs = defaultHumanRequestBudget
	}
	return h.peer.sendRequest(ctx, pluginapi.OpUIHostAction, reqBody, budgetMs)
}

// SyncTools 经 tools.sync 向宿主运行期动态同步工具列表。
func (h *Host) SyncTools(_ context.Context, tools []pluginapi.ToolDef) error {
	if h == nil || h.peer == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	if tools == nil {
		tools = []pluginapi.ToolDef{}
	}
	raw, err := json.Marshal(pluginapi.ToolsSyncBody{Tools: tools})
	if err != nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode tools.sync")
	}
	if _, err := pluginapi.DecodeToolsSync(raw); err != nil {
		return err
	}
	return h.peer.sendNotify(pluginapi.OpToolsSync, raw, false)
}

// NotifyProviderChanged 经 provider.changed 通知宿主刷新插件模型供应商列表。
func (h *Host) NotifyProviderChanged(_ context.Context, reason string) error {
	if h == nil || h.peer == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	raw, err := json.Marshal(pluginapi.ProviderChangedBody{Reason: reason})
	if err != nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode provider.changed")
	}
	return h.peer.sendNotify(pluginapi.OpProviderChanged, raw, false)
}

// CallService 经 service.call 调用另一插件暴露的命名服务。
func (h *Host) CallService(ctx context.Context, req pluginapi.ServiceCallRequest) (pluginapi.ServiceCallResponse, error) {
	if h == nil || h.peer == nil {
		return pluginapi.ServiceCallResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	if req.Service == "" || req.Method == "" {
		return pluginapi.ServiceCallResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "service and method are required")
	}
	if req.SessionID == "" {
		if scope := scopeFromContext(ctx); scope != nil && scope.active.Load() {
			req.SessionID = scope.sessionID
		}
	}
	if len(req.Payload) == 0 {
		req.Payload = json.RawMessage(`{}`)
	}
	reqBody, err := json.Marshal(req)
	if err != nil {
		return pluginapi.ServiceCallResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode service.call request")
	}
	respBody, err := h.peer.sendRequest(ctx, pluginapi.OpServiceCall, reqBody, defaultCapabilityBudget)
	if err != nil {
		return pluginapi.ServiceCallResponse{}, err
	}
	var resp pluginapi.ServiceCallResponse
	if err := decodeStrictStruct(respBody, &resp); err != nil {
		return pluginapi.ServiceCallResponse{}, pluginapi.NewError(pluginapi.CodeProtocolError, "invalid service.call response")
	}
	return resp, nil
}

// EmitStateSync 经控制通道 state.sync 向宿主推送插件状态同步通知。
func (h *Host) EmitStateSync(_ context.Context, body pluginapi.StateSyncBody) error {
	if h == nil || h.peer == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	if len(body.Data) == 0 {
		body.Data = json.RawMessage(`{}`)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode state.sync")
	}
	if _, err := pluginapi.DecodeStateSyncBody(raw); err != nil {
		return err
	}
	return h.peer.sendNotify(pluginapi.OpStateSync, raw, true)
}

// Secrets 返回绑定到当前 Host 的密钥加解密客户端。
func (h *Host) Secrets() *SecretsClient { return &SecretsClient{host: h} }

// Settings 返回绑定到当前 Host 的插件设置客户端。
func (h *Host) Settings() *SettingsClient { return &SettingsClient{host: h} }

// Store 返回绑定到当前 Host 的插件持久化 KV 客户端。
func (h *Host) Store() *KVClient { return &KVClient{host: h} }

// SessionStore 返回绑定到指定会话的会话级 KV 客户端。
func (h *Host) SessionStore(sessionID string) *SessionKVClient {
	return &SessionKVClient{host: h, sessionID: sessionID}
}

// Workspace 返回绑定到当前 Host 的工作区读写与 CAS 提交客户端。
func (h *Host) Workspace() *WorkspaceClient { return &WorkspaceClient{host: h} }

// Sessions 返回绑定到当前 Host 的会话查询与子会话客户端。
func (h *Host) Sessions() *SessionsClient { return &SessionsClient{host: h} }

// PeerSessions 返回绑定到当前 Host 的同伴会话互通客户端（sessions.peer）。
func (h *Host) PeerSessions() *PeerSessionsClient { return &PeerSessionsClient{host: h} }

// Model 返回绑定到当前 Host 的宿主模型与花销管线客户端。
func (h *Host) Model() *ModelClient { return &ModelClient{host: h} }

// Media 返回绑定到当前 Host 的会话媒体读写客户端。
func (h *Host) Media() *MediaClient { return &MediaClient{host: h} }

// ProcessStdio 返回绑定到当前 Host 的受控子进程 stdio 能力客户端（process.stdio）。
func (h *Host) ProcessStdio() *ProcessStdioClient { return &ProcessStdioClient{host: h} }

// Shortcuts 返回绑定到当前 Host 的全局快捷键能力客户端（global.shortcut）。
func (h *Host) Shortcuts() *ShortcutsClient { return &ShortcutsClient{host: h} }

// Screen 返回绑定到当前 Host 的原生截屏与贴图窗口能力客户端（screen.capture / screen.pin）。
func (h *Host) Screen() *ScreenClient { return &ScreenClient{host: h} }

// Clipboard 返回绑定到当前 Host 的受控剪贴板写入客户端（clipboard.write）。
func (h *Host) Clipboard() *ClipboardClient { return &ClipboardClient{host: h} }

// FilesExport 返回绑定到当前 Host 的用户授权目录受控导出客户端（files.export）。
func (h *Host) FilesExport() *FilesExportClient { return &FilesExportClient{host: h} }

// Appearance 返回绑定到当前 Host 的运行期外观读写客户端（appearance.read / appearance.write）。
func (h *Host) Appearance() *AppearanceClient { return &AppearanceClient{host: h} }

func (h *Host) callCapabilityJSON(ctx context.Context, cap pluginapi.Capability, action, callID, sessionID string, reqVal any, respDst any) error {
	var rawReq json.RawMessage
	if reqVal == nil {
		rawReq = json.RawMessage(`{}`)
	} else {
		b, err := json.Marshal(reqVal)
		if err != nil {
			return pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode capability payload")
		}
		rawReq = b
	}
	res, err := h.Capability(ctx, cap, action, callID, sessionID, rawReq)
	if err != nil {
		return err
	}
	if respDst == nil {
		return nil
	}
	if err := json.Unmarshal(res.Data, respDst); err != nil {
		return pluginapi.NewError(pluginapi.CodeProtocolError, "failed to decode capability result")
	}
	return nil
}
