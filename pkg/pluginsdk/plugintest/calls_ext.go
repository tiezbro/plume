// calls_ext.go 提供 Harness 面向供应商源、自定义资源、双层 UI 与异步事件通知的测试调用方法。
package plugintest

import (
	"encoding/json"
	"fmt"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// ListProviders 调用插件 provider.list。
func (h *Harness) ListProviders() (pluginapi.ProviderListResponse, error) {
	ctx, cancel := h.defaultTimeoutCtx()
	defer cancel()
	respBody, err := h.sendRequest(ctx, pluginapi.OpProviderList, json.RawMessage(`{}`))
	if err != nil {
		return pluginapi.ProviderListResponse{}, err
	}
	var out pluginapi.ProviderListResponse
	return out, json.Unmarshal(respBody, &out)
}

// SaveProvider 调用插件 provider.save。
func (h *Harness) SaveProvider(req pluginapi.ProviderSaveRequest) error {
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	ctx, cancel := h.defaultTimeoutCtx()
	defer cancel()
	_, err = h.sendRequest(ctx, pluginapi.OpProviderSave, body)
	return err
}

// RemoveProvider 调用插件 provider.remove。
func (h *Harness) RemoveProvider(req pluginapi.ProviderRemoveRequest) error {
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	ctx, cancel := h.defaultTimeoutCtx()
	defer cancel()
	_, err = h.sendRequest(ctx, pluginapi.OpProviderRemove, body)
	return err
}

// FailProvider 调用插件 provider.failed。
func (h *Harness) FailProvider(req pluginapi.ProviderFailedRequest) error {
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	ctx, cancel := h.defaultTimeoutCtx()
	defer cancel()
	_, err = h.sendRequest(ctx, pluginapi.OpProviderFailed, body)
	return err
}

// FetchProviderToken 调用插件 provider.token 按需获取动态认证令牌。
func (h *Harness) FetchProviderToken(req pluginapi.ProviderTokenRequest) (pluginapi.ProviderTokenResponse, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return pluginapi.ProviderTokenResponse{}, err
	}
	ctx, cancel := h.defaultTimeoutCtx()
	defer cancel()
	respBody, err := h.sendRequest(ctx, pluginapi.OpProviderToken, body)
	if err != nil {
		return pluginapi.ProviderTokenResponse{}, err
	}
	var out pluginapi.ProviderTokenResponse
	return out, json.Unmarshal(respBody, &out)
}

// ListResources 调用插件 resource.list。
func (h *Harness) ListResources(req pluginapi.ResourceListRequest) (pluginapi.ResourceListResponse, error) {
	if req.SessionID == "" {
		req.SessionID = h.sessionID
	}
	body, err := json.Marshal(req)
	if err != nil {
		return pluginapi.ResourceListResponse{}, err
	}
	ctx, cancel := h.defaultTimeoutCtx()
	defer cancel()
	respBody, err := h.sendRequest(ctx, pluginapi.OpResourceList, body)
	if err != nil {
		return pluginapi.ResourceListResponse{}, err
	}
	var out pluginapi.ResourceListResponse
	return out, json.Unmarshal(respBody, &out)
}

// ReadResource 调用插件 resource.read。
func (h *Harness) ReadResource(req pluginapi.ResourceReadRequest) (pluginapi.ResourceReadResponse, error) {
	if req.SessionID == "" {
		req.SessionID = h.sessionID
	}
	body, err := json.Marshal(req)
	if err != nil {
		return pluginapi.ResourceReadResponse{}, err
	}
	ctx, cancel := h.defaultTimeoutCtx()
	defer cancel()
	respBody, err := h.sendRequest(ctx, pluginapi.OpResourceRead, body)
	if err != nil {
		return pluginapi.ResourceReadResponse{}, err
	}
	var out pluginapi.ResourceReadResponse
	return out, json.Unmarshal(respBody, &out)
}

// MountUI 向插件发送 ui.mount 视图挂载请求。
func (h *Harness) MountUI(req pluginapi.UIMountRequest) error {
	if req.SessionID == "" {
		req.SessionID = h.sessionID
	}
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	ctx, cancel := h.defaultTimeoutCtx()
	defer cancel()
	_, err = h.sendRequest(ctx, pluginapi.OpUIMount, body)
	return err
}

// UnmountUI 向插件发送 ui.unmount 视图卸载请求。
func (h *Harness) UnmountUI(body pluginapi.UIUnmountBody) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	ctx, cancel := h.defaultTimeoutCtx()
	defer cancel()
	_, err = h.sendRequest(ctx, pluginapi.OpUIUnmount, raw)
	return err
}

// CallUIRPC 模拟 HTML 前端经 Bridge 发起的 ui.rpc 后端调用。
func (h *Harness) CallUIRPC(req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
	if req.SessionID == "" {
		req.SessionID = h.sessionID
	}
	body, err := json.Marshal(req)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	ctx, cancel := h.defaultTimeoutCtx()
	defer cancel()
	respBody, err := h.sendRequest(ctx, pluginapi.OpUIRPC, body)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	var out pluginapi.UIRPCResponse
	return out, json.Unmarshal(respBody, &out)
}

// TriggerUIAction 模拟原生轻槽位交互或菜单动作触发（ui.action）。
func (h *Harness) TriggerUIAction(req pluginapi.UIActionRequest) error {
	if req.SessionID == "" {
		req.SessionID = h.sessionID
	}
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	ctx, cancel := h.defaultTimeoutCtx()
	defer cancel()
	_, err = h.sendRequest(ctx, pluginapi.OpUIAction, body)
	return err
}

// EmitHook 向插件推送异步只读生命周期事件通知（hook.event）。
func (h *Harness) EmitHook(ev pluginapi.HookEvent) error {
	if ev.SessionID == "" {
		ev.SessionID = h.sessionID
	}
	if ev.EventID == "" {
		ev.EventID = "ev:1"
	}
	body, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	return h.sendNotify(pluginapi.OpHookEvent, body)
}

// EmitSessionEvent 向插件推送会话观察通知（session.event）。
func (h *Harness) EmitSessionEvent(ev pluginapi.SessionEventBody) error {
	if ev.SessionID == "" {
		ev.SessionID = h.sessionID
	}
	body, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	return h.sendNotify(pluginapi.OpSessionEvent, body)
}

// EmitStateSync 向插件推送控制通道状态同步通知（state.sync）。
func (h *Harness) EmitStateSync(body pluginapi.StateSyncBody) error {
	if len(body.Data) == 0 {
		body.Data = json.RawMessage(`{}`)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return h.sendNotify(pluginapi.OpStateSync, raw)
}

// ListEngineModels 调用插件 engine.models 查询外部引擎模型列表（engineID 为空时汇总全部已注册引擎）。
func (h *Harness) ListEngineModels(engineID string) (pluginapi.EngineModelsResponse, error) {
	body, err := json.Marshal(pluginapi.EngineModelsRequest{EngineID: engineID})
	if err != nil {
		return pluginapi.EngineModelsResponse{}, err
	}
	ctx, cancel := h.defaultTimeoutCtx()
	defer cancel()
	respBody, err := h.sendRequest(ctx, pluginapi.OpEngineModels, body)
	if err != nil {
		return pluginapi.EngineModelsResponse{}, err
	}
	return pluginapi.DecodeEngineModelsResponse(respBody)
}

// RunEngineTurn 调用插件 engine.turn_start 执行外部引擎单回合推理，并收集期间收到的全部流式事件。
func (h *Harness) RunEngineTurn(req pluginapi.EngineTurnRequest) (pluginapi.EngineTurnResult, []pluginapi.EngineTurnEvent, error) {
	if req.TurnID == "" {
		h.mu.Lock()
		h.nextCallSeq++
		req.TurnID = fmt.Sprintf("turn:%d", h.nextCallSeq)
		h.mu.Unlock()
	}
	if req.SessionID == "" {
		req.SessionID = h.sessionID
	}
	if req.CWD == "" {
		req.CWD = h.cwd
	}
	h.mu.Lock()
	h.engineEventsByTurn[req.TurnID] = nil
	h.mu.Unlock()

	body, err := json.Marshal(req)
	if err != nil {
		return pluginapi.EngineTurnResult{}, nil, err
	}
	ctx, cancel := h.defaultTimeoutCtx()
	defer cancel()
	respBody, err := h.sendRequest(ctx, pluginapi.OpEngineTurnStart, body)
	events := h.EngineTurnEvents(req.TurnID)
	if err != nil {
		return pluginapi.EngineTurnResult{}, events, err
	}
	res, err := pluginapi.DecodeEngineTurnResult(respBody)
	if err != nil {
		return pluginapi.EngineTurnResult{}, events, err
	}
	return res, events, nil
}

// SteerEngineTurn 向运行中的外部引擎回合发送 engine.turn_steer 追加引导请求。
func (h *Harness) SteerEngineTurn(req pluginapi.EngineTurnSteerRequest) (pluginapi.EngineTurnSteerResponse, error) {
	if req.SessionID == "" {
		req.SessionID = h.sessionID
	}
	body, err := json.Marshal(req)
	if err != nil {
		return pluginapi.EngineTurnSteerResponse{}, err
	}
	ctx, cancel := h.defaultTimeoutCtx()
	defer cancel()
	respBody, err := h.sendRequest(ctx, pluginapi.OpEngineTurnSteer, body)
	if err != nil {
		return pluginapi.EngineTurnSteerResponse{}, err
	}
	return pluginapi.DecodeEngineTurnSteerResponse(respBody)
}

// CancelEngineTurn 向插件推送 engine.turn_cancel 通知以中止运行中的外部引擎回合。
func (h *Harness) CancelEngineTurn(body pluginapi.EngineTurnCancelBody) error {
	if body.SessionID == "" {
		body.SessionID = h.sessionID
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return h.sendNotify(pluginapi.OpEngineTurnCancel, raw)
}

// EmitProcessStdioEvent 向插件推送 process.stdio_event 受控子进程流式事件通知。
func (h *Harness) EmitProcessStdioEvent(ev pluginapi.ProcessStdioEvent) error {
	raw, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	if _, err := pluginapi.DecodeProcessStdioEvent(raw); err != nil {
		return err
	}
	return h.sendNotify(pluginapi.OpProcessStdioEvent, raw)
}

// EmitShortcutTriggered 向插件推送全局快捷键触发通知（state.sync scope="shortcut"）。
func (h *Harness) EmitShortcutTriggered(ev pluginapi.ShortcutTriggeredEvent) error {
	raw, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	return h.EmitStateSync(pluginapi.StateSyncBody{
		Scope: pluginapi.StateScopeShortcut,
		Data:  raw,
	})
}
