// transport_ops.go 实现 v2 四通道全部强类型出站 RPC 与通知方法（钩子、命令、提及、供应商、资源、服务与双层 UI）。
package transport

import (
	"context"
	"encoding/json"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// SendHookEvent 在界面与事件通道向插件异步推送只读生命周期事件通知。
func (t *HostTransport) SendHookEvent(ctx context.Context, ev pluginapi.HookEvent) error {
	if err := ev.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode hook.event")
	}
	return t.sendNotify(ctx, pluginapi.OpHookEvent, raw, false)
}

// SendSessionEvent 在界面与事件通道向观察者插件推送会话观察事件（含节流草稿）。
func (t *HostTransport) SendSessionEvent(ctx context.Context, body pluginapi.SessionEventBody) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode session.event")
	}
	if _, err := pluginapi.DecodeSessionEventBody(raw); err != nil {
		return err
	}
	return t.sendNotify(ctx, pluginapi.OpSessionEvent, raw, false)
}

// SendStateSync 在控制通道向插件推送 settings / store / sessionStore 状态同步通知。
func (t *HostTransport) SendStateSync(ctx context.Context, body pluginapi.StateSyncBody) error {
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
	return t.sendNotify(ctx, pluginapi.OpStateSync, raw, true)
}

// Intercept 在同步钩子通道发起分阶段洋葱拦截请求（hook.intercept）。
func (t *HostTransport) Intercept(ctx context.Context, req pluginapi.HookInterceptRequest) (pluginapi.HookInterceptResponse, error) {
	if len(req.Payload) == 0 {
		req.Payload = json.RawMessage(`{}`)
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return pluginapi.HookInterceptResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode hook.intercept")
	}
	if _, err := pluginapi.DecodeHookInterceptRequest(raw); err != nil {
		return pluginapi.HookInterceptResponse{}, err
	}
	budget := EffectiveBudgetMs(ctx, defaultSyncHookBudgetMs)
	if budget <= 0 {
		return pluginapi.HookInterceptResponse{}, pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "hook.intercept deadline exceeded")
	}
	respBody, _, err := t.Request(ctx, pluginapi.OpHookIntercept, raw, budget, false, nil, nil)
	if err != nil {
		return pluginapi.HookInterceptResponse{}, err
	}
	return pluginapi.DecodeHookInterceptResponse(respBody)
}

// ListCommands 在同步钩子通道查询插件暴露的动态斜杠命令列表。
func (t *HostTransport) ListCommands(ctx context.Context) (pluginapi.CommandListResponse, error) {
	budget := EffectiveBudgetMs(ctx, defaultSyncHookBudgetMs)
	if budget <= 0 {
		return pluginapi.CommandListResponse{}, pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "command.list deadline exceeded")
	}
	respBody, _, err := t.Request(ctx, pluginapi.OpCommandList, json.RawMessage(`{}`), budget, false, nil, nil)
	if err != nil {
		return pluginapi.CommandListResponse{}, err
	}
	var resp pluginapi.CommandListResponse
	if err := decodeStrictBody(respBody, &resp, pluginapi.CodeInvalidResult); err != nil {
		return pluginapi.CommandListResponse{}, err
	}
	return resp, nil
}

// ExecCommand 在工具通道执行插件注册的 / 或 $ 命令。
func (t *HostTransport) ExecCommand(ctx context.Context, req pluginapi.CommandExecRequest) (pluginapi.CommandExecResponse, error) {
	if req.Command == "" {
		return pluginapi.CommandExecResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "command is required")
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return pluginapi.CommandExecResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode command.exec")
	}
	budget := EffectiveBudgetMs(ctx, pluginapi.DefaultToolTimeoutMs)
	if budget <= 0 {
		return pluginapi.CommandExecResponse{}, pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "command.exec deadline exceeded")
	}
	respBody, _, err := t.Request(ctx, pluginapi.OpCommandExec, raw, budget, false, nil, nil)
	if err != nil {
		return pluginapi.CommandExecResponse{}, err
	}
	var resp pluginapi.CommandExecResponse
	if err := decodeStrictBody(respBody, &resp, pluginapi.CodeInvalidResult); err != nil {
		return pluginapi.CommandExecResponse{}, err
	}
	return resp, nil
}

// QueryMention 在同步钩子通道查询输入框 @ 提及候选项。
func (t *HostTransport) QueryMention(ctx context.Context, req pluginapi.MentionQueryRequest) (pluginapi.MentionQueryResponse, error) {
	raw, err := json.Marshal(req)
	if err != nil {
		return pluginapi.MentionQueryResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode mention.query")
	}
	budget := EffectiveBudgetMs(ctx, defaultSyncHookBudgetMs)
	if budget <= 0 {
		return pluginapi.MentionQueryResponse{}, pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "mention.query deadline exceeded")
	}
	respBody, _, err := t.Request(ctx, pluginapi.OpMentionQuery, raw, budget, false, nil, nil)
	if err != nil {
		return pluginapi.MentionQueryResponse{}, err
	}
	var resp pluginapi.MentionQueryResponse
	if err := decodeStrictBody(respBody, &resp, pluginapi.CodeInvalidResult); err != nil {
		return pluginapi.MentionQueryResponse{}, err
	}
	return resp, nil
}

// ListProviders 在同步钩子通道拉取插件提供的模型供应商列表。
func (t *HostTransport) ListProviders(ctx context.Context) (pluginapi.ProviderListResponse, error) {
	budget := EffectiveBudgetMs(ctx, defaultProviderBudgetMs)
	if budget <= 0 {
		return pluginapi.ProviderListResponse{}, pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "provider.list deadline exceeded")
	}
	respBody, _, err := t.Request(ctx, pluginapi.OpProviderList, json.RawMessage(`{}`), budget, false, nil, nil)
	if err != nil {
		return pluginapi.ProviderListResponse{}, err
	}
	var resp pluginapi.ProviderListResponse
	if err := decodeStrictBody(respBody, &resp, pluginapi.CodeInvalidResult); err != nil {
		return pluginapi.ProviderListResponse{}, err
	}
	return resp, nil
}

// SaveProvider 在同步钩子通道向插件保存模型供应商配置，返回对端响应体。
func (t *HostTransport) SaveProvider(ctx context.Context, req pluginapi.ProviderSaveRequest) (json.RawMessage, error) {
	if req.Provider.ID == "" || req.Provider.Name == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "provider id and name are required")
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode provider.save")
	}
	budget := EffectiveBudgetMs(ctx, defaultProviderBudgetMs)
	if budget <= 0 {
		return nil, pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "provider.save deadline exceeded")
	}
	respBody, _, err := t.Request(ctx, pluginapi.OpProviderSave, raw, budget, false, nil, nil)
	if err != nil {
		return nil, err
	}
	return respBody, nil
}

// RemoveProvider 在同步钩子通道请求插件移除指定模型供应商。
func (t *HostTransport) RemoveProvider(ctx context.Context, req pluginapi.ProviderRemoveRequest) error {
	if req.ProviderID == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "providerId is required")
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode provider.remove")
	}
	budget := EffectiveBudgetMs(ctx, defaultProviderRemoveBudgetMs)
	if budget <= 0 {
		return pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "provider.remove deadline exceeded")
	}
	respBody, _, err := t.Request(ctx, pluginapi.OpProviderRemove, raw, budget, false, nil, nil)
	if err != nil {
		return err
	}
	return pluginapi.DecodeEmptyObject(respBody)
}

// NotifyProviderFailed 在同步钩子通道向插件通报模型供应商专用通道终局失败。
func (t *HostTransport) NotifyProviderFailed(ctx context.Context, req pluginapi.ProviderFailedRequest) error {
	if req.ProviderID == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "providerId is required")
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode provider.failed")
	}
	budget := EffectiveBudgetMs(ctx, defaultProviderBudgetMs)
	if budget <= 0 {
		return pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "provider.failed deadline exceeded")
	}
	respBody, _, err := t.Request(ctx, pluginapi.OpProviderFailed, raw, budget, false, nil, nil)
	if err != nil {
		return err
	}
	return pluginapi.DecodeEmptyObject(respBody)
}

// FetchProviderToken 在工具通道按需向插件请求指定模型供应商的有效认证令牌（provider.token）。
func (t *HostTransport) FetchProviderToken(ctx context.Context, req pluginapi.ProviderTokenRequest) (pluginapi.ProviderTokenResponse, error) {
	if req.ProviderID == "" {
		return pluginapi.ProviderTokenResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "providerId is required")
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return pluginapi.ProviderTokenResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode provider.token")
	}
	budget := EffectiveBudgetMs(ctx, defaultProviderTokenBudgetMs)
	if budget <= 0 {
		return pluginapi.ProviderTokenResponse{}, pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "provider.token deadline exceeded")
	}
	respBody, _, err := t.Request(ctx, pluginapi.OpProviderToken, raw, budget, false, nil, nil)
	if err != nil {
		return pluginapi.ProviderTokenResponse{}, err
	}
	var resp pluginapi.ProviderTokenResponse
	if err := decodeStrictBody(respBody, &resp, pluginapi.CodeInvalidResult); err != nil {
		return pluginapi.ProviderTokenResponse{}, err
	}
	if resp.Token == "" {
		return pluginapi.ProviderTokenResponse{}, pluginapi.NewError(pluginapi.CodeInvalidResult, "provider.token returned empty token")
	}
	return resp, nil
}

// ListResources 在界面与事件通道枚举插件注册的只读自定义 scheme:// 资源。
func (t *HostTransport) ListResources(ctx context.Context, req pluginapi.ResourceListRequest) (pluginapi.ResourceListResponse, error) {
	raw, err := json.Marshal(req)
	if err != nil {
		return pluginapi.ResourceListResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode resource.list")
	}
	budget := EffectiveBudgetMs(ctx, defaultResourceBudgetMs)
	if budget <= 0 {
		return pluginapi.ResourceListResponse{}, pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "resource.list deadline exceeded")
	}
	respBody, _, err := t.Request(ctx, pluginapi.OpResourceList, raw, budget, false, nil, nil)
	if err != nil {
		return pluginapi.ResourceListResponse{}, err
	}
	var resp pluginapi.ResourceListResponse
	if err := decodeStrictBody(respBody, &resp, pluginapi.CodeInvalidResult); err != nil {
		return pluginapi.ResourceListResponse{}, err
	}
	return resp, nil
}

// ReadResource 在界面与事件通道读取插件提供的只读自定义资源内容。
func (t *HostTransport) ReadResource(ctx context.Context, req pluginapi.ResourceReadRequest) (pluginapi.ResourceReadResponse, error) {
	if req.URI == "" {
		return pluginapi.ResourceReadResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "resource uri is required")
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return pluginapi.ResourceReadResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode resource.read")
	}
	budget := EffectiveBudgetMs(ctx, defaultResourceBudgetMs)
	if budget <= 0 {
		return pluginapi.ResourceReadResponse{}, pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "resource.read deadline exceeded")
	}
	respBody, _, err := t.Request(ctx, pluginapi.OpResourceRead, raw, budget, false, nil, nil)
	if err != nil {
		return pluginapi.ResourceReadResponse{}, err
	}
	var resp pluginapi.ResourceReadResponse
	if err := decodeStrictBody(respBody, &resp, pluginapi.CodeInvalidResult); err != nil {
		return pluginapi.ResourceReadResponse{}, err
	}
	return resp, nil
}

// CallService 在界面与事件通道调用目标插件暴露的命名服务（service.call）。
func (t *HostTransport) CallService(ctx context.Context, req pluginapi.ServiceCallRequest) (pluginapi.ServiceCallResponse, error) {
	if req.Service == "" || req.Method == "" {
		return pluginapi.ServiceCallResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "service and method are required")
	}
	if len(req.Payload) == 0 {
		req.Payload = json.RawMessage(`{}`)
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return pluginapi.ServiceCallResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode service.call")
	}
	budget := EffectiveBudgetMs(ctx, defaultServiceBudgetMs)
	if budget <= 0 {
		return pluginapi.ServiceCallResponse{}, pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "service.call deadline exceeded")
	}
	respBody, _, err := t.Request(ctx, pluginapi.OpServiceCall, raw, budget, false, nil, nil)
	if err != nil {
		return pluginapi.ServiceCallResponse{}, err
	}
	var resp pluginapi.ServiceCallResponse
	if err := decodeStrictBody(respBody, &resp, pluginapi.CodeInvalidResult); err != nil {
		return pluginapi.ServiceCallResponse{}, err
	}
	return resp, nil
}

// MountUI 在界面与事件通道通知插件挂载指定 HTML 视图或原生轻槽位。
func (t *HostTransport) MountUI(ctx context.Context, req pluginapi.UIMountRequest) (json.RawMessage, error) {
	if req.SurfaceID == "" || req.SlotID == "" || !pluginapi.ValidUISlotKind(req.Kind) {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid ui.mount request")
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode ui.mount")
	}
	budget := EffectiveBudgetMs(ctx, defaultUIBudgetMs)
	if budget <= 0 {
		return nil, pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "ui.mount deadline exceeded")
	}
	respBody, _, err := t.Request(ctx, pluginapi.OpUIMount, raw, budget, false, nil, nil)
	if err != nil {
		return nil, err
	}
	return respBody, nil
}

// UnmountUI 在界面与事件通道发送视图销毁通知（ui.unmount）。
func (t *HostTransport) UnmountUI(ctx context.Context, body pluginapi.UIUnmountBody) error {
	if body.SurfaceID == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "surfaceId is required")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode ui.unmount")
	}
	return t.sendNotify(ctx, pluginapi.OpUIUnmount, raw, false)
}

// InvokeUIRPC 在界面与事件通道将 HTML 前端 Bridge RPC 转发至插件后端（ui.rpc）。
func (t *HostTransport) InvokeUIRPC(ctx context.Context, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
	if req.SurfaceID == "" || req.Method == "" {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "surfaceId and method are required")
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode ui.rpc")
	}
	budget := EffectiveBudgetMs(ctx, defaultUIRPCBudgetMs)
	if budget <= 0 {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "ui.rpc deadline exceeded")
	}
	respBody, _, err := t.Request(ctx, pluginapi.OpUIRPC, raw, budget, false, nil, nil)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	var resp pluginapi.UIRPCResponse
	if err := decodeStrictBody(respBody, &resp, pluginapi.CodeInvalidResult); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	return resp, nil
}

// SendUIAction 在界面与事件通道派发原生轻槽位交互、菜单项点击或关闭守卫请求（ui.action）。
func (t *HostTransport) SendUIAction(ctx context.Context, req pluginapi.UIActionRequest) error {
	if req.SurfaceID == "" || req.ActionID == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "surfaceId and actionId are required")
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode ui.action")
	}
	budget := EffectiveBudgetMs(ctx, defaultUIBudgetMs)
	if budget <= 0 {
		return pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "ui.action deadline exceeded")
	}
	respBody, _, err := t.Request(ctx, pluginapi.OpUIAction, raw, budget, false, nil, nil)
	if err != nil {
		return err
	}
	return pluginapi.DecodeEmptyObject(respBody)
}
