// 宿主外部插件目录查询、四通道并发工具/钩子/命令/提及/供应商/资源/服务派发与异步事件广播。
package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/plugin/host/transport"
	"plume/internal/plugin/host/trust"
)

type channelSlot int

const (
	slotTool channelSlot = iota
	slotHook
	slotUIEvent
)

// List 返回当前已验证目录的不可变只读快照，绝不触发磁盘扫描或进程启动。
func (h *Host) List() Catalog {
	h.mu.RLock()
	cat := h.catalog
	h.mu.RUnlock()
	return cloneCatalog(cat)
}

// SnapshotSeq 返回宿主目录快照单调递增版本号（零锁原子读，用于与运行时槽位缓存保持实时同步）。
func (h *Host) SnapshotSeq() uint64 {
	if h == nil {
		return 0
	}
	return h.snapshotSeqAtomic.Load()
}

// Call 按 pluginID/localName 调用外部插件工具，是 CallToolWithContext 的便捷包装。
func (h *Host) Call(ctx context.Context, qualifiedTool string, input json.RawMessage) (pluginapi.ToolResult, error) {
	return h.CallToolWithContext(ctx, qualifiedTool, pluginapi.ToolCall{Input: input}, nil)
}

// CallToolWithContext 携带完整 v2 调用上下文与可选进度流回调执行外部插件工具，
// 覆盖 JSON Schema 校验、有界工具并发信号量（满槽返回可重试 busy）、按需单飞冷启动、隔离边界与熔断。
func (h *Host) CallToolWithContext(
	ctx context.Context,
	qualifiedTool string,
	call pluginapi.ToolCall,
	onProgress func(pluginapi.ToolProgress),
) (pluginapi.ToolResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	pluginID, localName, ok := splitQualifiedTool(qualifiedTool)
	if !ok {
		return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "invalid qualified tool name")
	}
	if len(call.Input) == 0 {
		call.Input = json.RawMessage(`{}`)
	}

	ep, err := h.lookupExternal(pluginID)
	if err != nil {
		return pluginapi.ToolResult{}, err
	}

	ep.mu.Lock()
	cand, cerr := ep.checkCallableLocked()
	if cerr != nil {
		ep.mu.Unlock()
		return pluginapi.ToolResult{}, cerr
	}
	candSnap := *cand
	canonical := localName
	if mapped, isAlias := ep.toolAliases[localName]; isAlias {
		canonical = mapped
	}
	td, toolExists := ep.tools[canonical]
	ep.mu.Unlock()
	if !toolExists {
		return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("tool %q not found", localName))
	}
	if _, lerr := h.selectLauncherFor(&candSnap); lerr != nil {
		return pluginapi.ToolResult{}, lerr
	}
	if err := pluginapi.ValidateJSONValue(td.InputSchema, call.Input); err != nil {
		return pluginapi.ToolResult{}, err
	}
	if err := checkPreAbortedContext(ctx); err != nil {
		return pluginapi.ToolResult{}, err
	}

	capMs := td.TimeoutMs
	if capMs == 0 {
		capMs = pluginapi.DefaultToolTimeoutMs
	}
	if onProgress != nil && capMs < pluginapi.MaxTimeoutMs {
		capMs = pluginapi.MaxTimeoutMs
	}
	totalBudgetMs := transport.EffectiveBudgetMs(ctx, capMs)
	if totalBudgetMs <= 0 {
		return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "call deadline already exceeded")
	}
	callCtx, cancelCall := context.WithTimeout(ctx, time.Duration(totalBudgetMs)*time.Millisecond)
	defer cancelCall()

	isProbe, cbErr := ep.acquireBreakerProbe()
	if cbErr != nil {
		return pluginapi.ToolResult{}, cbErr
	}
	inst, startErr := ep.ensureReadyInstance(ctx, callCtx, isProbe)
	if startErr != nil {
		return pluginapi.ToolResult{}, startErr
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		ep.finishNeutralProbe(isProbe)
		return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeCancelled, "call cancelled before dispatch")
	}
	if !inst.tryAcquireTool() {
		ep.finishNeutralProbe(isProbe)
		return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeBusy, "plugin tool concurrency limit reached")
	}

	call.Tool = canonical
	callToken := fmt.Sprintf("call:%s:%d:%d", ep.id, inst.pid, h.clock.Now().UnixNano())
	res, callErr := inst.transport.CallTool(callCtx, call, onProgress)
	if callErr != nil {
		inst.releaseTool(false)
		h.handleCallError(ctx, callCtx, ep, inst, isProbe, callErr, callToken, true)
		return pluginapi.ToolResult{}, transport.ToHostPluginErr(callErr, pluginapi.CodeHandlerError)
	}
	ep.recordCallSuccess(isProbe)
	inst.releaseTool(true)
	return res, nil
}

// Intercept 在同步钩子通道向指定插件发送分阶段洋葱拦截请求（hook.intercept）。
func (h *Host) Intercept(ctx context.Context, pluginID string, req pluginapi.HookInterceptRequest) (pluginapi.HookInterceptResponse, error) {
	budgetMs := defaultInterceptTimeoutMs
	if req.Hook == pluginapi.InterceptPromptSubmit {
		budgetMs = defaultPromptSubTimeoutMs
	}
	return dispatchChannelRPC(h, ctx, pluginID, slotHook, budgetMs, "ic", func(c context.Context, inst *runningInstance) (pluginapi.HookInterceptResponse, error) {
		return inst.transport.Intercept(c, req)
	})
}

// ListCommands 在同步钩子通道查询指定插件动态注册的命令列表（command.list）。
func (h *Host) ListCommands(ctx context.Context, pluginID string) (pluginapi.CommandListResponse, error) {
	return dispatchChannelRPC(h, ctx, pluginID, slotHook, defaultInterceptTimeoutMs, "cmdl", func(c context.Context, inst *runningInstance) (pluginapi.CommandListResponse, error) {
		return inst.transport.ListCommands(c)
	})
}

// ExecCommand 在工具通道执行指定插件注册的 / 或 $ 命令（command.exec）。
func (h *Host) ExecCommand(ctx context.Context, pluginID string, req pluginapi.CommandExecRequest) (pluginapi.CommandExecResponse, error) {
	return dispatchChannelRPC(h, ctx, pluginID, slotTool, defaultCommandTimeoutMs, "cmdx", func(c context.Context, inst *runningInstance) (pluginapi.CommandExecResponse, error) {
		return inst.transport.ExecCommand(c, req)
	})
}

// QueryMention 在同步钩子通道向指定插件查询 @ 提及候选列表（mention.query，200ms 预算）。
func (h *Host) QueryMention(ctx context.Context, pluginID string, req pluginapi.MentionQueryRequest) (pluginapi.MentionQueryResponse, error) {
	return dispatchChannelRPC(h, ctx, pluginID, slotHook, defaultMentionTimeoutMs, "ment", func(c context.Context, inst *runningInstance) (pluginapi.MentionQueryResponse, error) {
		return inst.transport.QueryMention(c, req)
	})
}

// ListProviders 在同步钩子通道拉取指定插件提供的模型供应商列表（provider.list）。
func (h *Host) ListProviders(ctx context.Context, pluginID string) (pluginapi.ProviderListResponse, error) {
	return dispatchChannelRPC(h, ctx, pluginID, slotHook, defaultProviderTimeoutMs, "prvl", func(c context.Context, inst *runningInstance) (pluginapi.ProviderListResponse, error) {
		return inst.transport.ListProviders(c)
	})
}

// SaveProvider 在同步钩子通道向指定插件保存模型供应商配置（provider.save）。
func (h *Host) SaveProvider(ctx context.Context, pluginID string, req pluginapi.ProviderSaveRequest) (json.RawMessage, error) {
	return dispatchChannelRPC(h, ctx, pluginID, slotHook, defaultProviderTimeoutMs, "prvs", func(c context.Context, inst *runningInstance) (json.RawMessage, error) {
		return inst.transport.SaveProvider(c, req)
	})
}

// RemoveProvider 在同步钩子通道请求指定插件移除模型供应商（provider.remove，含远端令牌吊销重试预算）。
func (h *Host) RemoveProvider(ctx context.Context, pluginID string, req pluginapi.ProviderRemoveRequest) error {
	_, err := dispatchChannelRPC(h, ctx, pluginID, slotHook, defaultProviderRemoveTimeoutMs, "prvr", func(c context.Context, inst *runningInstance) (struct{}, error) {
		return struct{}{}, inst.transport.RemoveProvider(c, req)
	})
	return err
}

// NotifyProviderFailed 在同步钩子通道向指定插件通报模型供应商终局失败（provider.failed）。
func (h *Host) NotifyProviderFailed(ctx context.Context, pluginID string, req pluginapi.ProviderFailedRequest) error {
	_, err := dispatchChannelRPC(h, ctx, pluginID, slotHook, defaultProviderTimeoutMs, "prvf", func(c context.Context, inst *runningInstance) (struct{}, error) {
		return struct{}{}, inst.transport.NotifyProviderFailed(c, req)
	})
	return err
}

// FetchProviderToken 在工具通道向指定插件按需获取模型供应商的运行期认证令牌（provider.token）。
func (h *Host) FetchProviderToken(ctx context.Context, pluginID string, req pluginapi.ProviderTokenRequest) (pluginapi.ProviderTokenResponse, error) {
	return dispatchChannelRPC(
		h, ctx, pluginID, slotTool, defaultProviderTokenTimeoutMs, "prvt",
		func(c context.Context, inst *runningInstance) (pluginapi.ProviderTokenResponse, error) {
			return inst.transport.FetchProviderToken(c, req)
		},
	)
}

// ListResources 在界面与事件通道枚举指定插件暴露的只读自定义资源（resource.list）。
func (h *Host) ListResources(ctx context.Context, pluginID string, req pluginapi.ResourceListRequest) (pluginapi.ResourceListResponse, error) {
	return dispatchChannelRPC(
		h, ctx, pluginID, slotUIEvent, defaultResourceTimeoutMs, "resl",
		func(c context.Context, inst *runningInstance) (pluginapi.ResourceListResponse, error) {
			return inst.transport.ListResources(c, req)
		},
	)
}

// ReadResource 在界面与事件通道读取指定插件提供的只读自定义资源内容（resource.read）。
func (h *Host) ReadResource(ctx context.Context, pluginID string, req pluginapi.ResourceReadRequest) (pluginapi.ResourceReadResponse, error) {
	return dispatchChannelRPC(
		h, ctx, pluginID, slotUIEvent, defaultResourceTimeoutMs, "resr",
		func(c context.Context, inst *runningInstance) (pluginapi.ResourceReadResponse, error) {
			return inst.transport.ReadResource(c, req)
		},
	)
}

// CallService 在界面与事件通道调用指定插件暴露的命名服务（service.call）。
func (h *Host) CallService(ctx context.Context, pluginID string, req pluginapi.ServiceCallRequest) (pluginapi.ServiceCallResponse, error) {
	return dispatchChannelRPC(h, ctx, pluginID, slotUIEvent, defaultServiceTimeoutMs, "svc", func(c context.Context, inst *runningInstance) (pluginapi.ServiceCallResponse, error) {
		return inst.transport.CallService(c, req)
	})
}

// Emit 向当前已 Ready 且订阅该事件的外部实例异步广播只读生命周期事件（hook.event）。
// 绝不冷启动未运行的外部子进程，绝不阻塞广播者。
func (h *Host) Emit(ev pluginapi.HookEvent) {
	if err := ev.Validate(); err != nil {
		return
	}
	h.mu.RLock()
	if h.closed.Load() {
		h.mu.RUnlock()
		return
	}
	var readyInsts []*runningInstance
	for _, ep := range h.externals {
		ep.mu.Lock()
		if ep.current != nil && !ep.current.Disabled() && !ep.userDisabled && !ep.waitingDeps && ep.state == StateReady && ep.activeInst != nil {
			if _, ok := ep.events[ev.Name]; ok {
				readyInsts = append(readyInsts, ep.activeInst)
			}
		}
		ep.mu.Unlock()
	}
	h.mu.RUnlock()

	for _, inst := range readyInsts {
		if !inst.enqueueHook(ev) {
			h.droppedHooks.Add(1)
		}
	}
}

// EmitSessionEvent 向当前已 Ready 且声明 observe="all" 或 session.observe.all 的外部实例异步推送会话观察事件（session.event）。
// 绝不冷启动未运行的外部子进程，绝不阻塞调用者。
func (h *Host) EmitSessionEvent(ev pluginapi.SessionEventBody) {
	if ev.Event == "" || ev.SessionID == "" {
		return
	}
	h.mu.RLock()
	if h.closed.Load() {
		h.mu.RUnlock()
		return
	}
	var readyInsts []*runningInstance
	for _, ep := range h.externals {
		ep.mu.Lock()
		if ep.current != nil && !ep.current.Disabled() && !ep.userDisabled && !ep.waitingDeps && ep.state == StateReady && ep.activeInst != nil {
			m := ep.current.Manifest
			if m.Observe == pluginapi.StewardObserveAll || hasCapabilityGrant(m.Capabilities, pluginapi.CapSessionObserveAll) {
				readyInsts = append(readyInsts, ep.activeInst)
			}
		}
		ep.mu.Unlock()
	}
	h.mu.RUnlock()

	for _, inst := range readyInsts {
		if !inst.enqueueSessionEvent(ev) {
			h.droppedHooks.Add(1)
		}
	}
}

func dispatchChannelRPC[T any](
	h *Host,
	ctx context.Context,
	pluginID string,
	slot channelSlot,
	budgetMs int,
	tokenPrefix string,
	fn func(callCtx context.Context, inst *runningInstance) (T, error),
) (T, error) {
	var zero T
	ep, inst, callCtx, cancel, isProbe, err := h.prepareReadyPluginCall(ctx, pluginID, budgetMs)
	if err != nil {
		return zero, err
	}
	defer cancel()

	var release func(bool)
	switch slot {
	case slotTool:
		if !inst.tryAcquireTool() {
			ep.finishNeutralProbe(isProbe)
			return zero, pluginapi.NewError(pluginapi.CodeBusy, "plugin tool concurrency limit reached")
		}
		release = inst.releaseTool
	case slotHook:
		if err := inst.acquireHook(callCtx); err != nil {
			ep.finishNeutralProbe(isProbe)
			return zero, err
		}
		release = inst.releaseHook
	case slotUIEvent:
		if err := inst.acquireUIEvent(callCtx); err != nil {
			ep.finishNeutralProbe(isProbe)
			return zero, err
		}
		release = inst.releaseUIEvent
	}

	res, callErr := fn(callCtx, inst)
	if callErr != nil {
		release(false)
		h.handleCallError(ctx, callCtx, ep, inst, isProbe, callErr, fmt.Sprintf("%s:%s:%d", tokenPrefix, ep.id, h.clock.Now().UnixNano()), false)
		return zero, transport.ToHostPluginErr(callErr, pluginapi.CodeHandlerError)
	}
	ep.recordCallSuccess(isProbe)
	release(true)
	return res, nil
}

func (h *Host) lookupExternal(pluginID string) (*externalPlugin, *pluginapi.Error) {
	h.mu.RLock()
	if h.closed.Load() {
		h.mu.RUnlock()
		return nil, pluginapi.NewError(pluginapi.CodeProcessExited, "host is closed")
	}
	ep := h.externals[pluginID]
	h.mu.RUnlock()
	if ep == nil {
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("plugin %q not found", pluginID))
	}
	return ep, nil
}

func (h *Host) prepareReadyPluginCall(ctx context.Context, pluginID string, defaultBudgetMs int) (
	*externalPlugin, *runningInstance, context.Context, context.CancelFunc, bool, *pluginapi.Error,
) {
	if ctx == nil {
		ctx = context.Background()
	}
	ep, err := h.lookupExternal(pluginID)
	if err != nil {
		return nil, nil, nil, nil, false, err
	}
	ep.mu.Lock()
	cand, cerr := ep.checkCallableLocked()
	var candSnap trust.DiscoveredPlugin
	if cerr == nil {
		candSnap = *cand
	}
	ep.mu.Unlock()
	if cerr != nil {
		return nil, nil, nil, nil, false, cerr
	}
	if _, lerr := h.selectLauncherFor(&candSnap); lerr != nil {
		return nil, nil, nil, nil, false, lerr
	}
	if perr := checkPreAbortedContext(ctx); perr != nil {
		return nil, nil, nil, nil, false, transport.ToHostPluginErr(perr, pluginapi.CodeCancelled)
	}
	budgetMs := transport.EffectiveBudgetMs(ctx, defaultBudgetMs)
	if budgetMs <= 0 {
		return nil, nil, nil, nil, false, pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "request deadline already exceeded")
	}
	callCtx, cancel := context.WithTimeout(ctx, time.Duration(budgetMs)*time.Millisecond)
	isProbe, cbErr := ep.acquireBreakerProbe()
	if cbErr != nil {
		cancel()
		return nil, nil, nil, nil, false, cbErr
	}
	inst, startErr := ep.ensureReadyInstance(ctx, callCtx, isProbe)
	if startErr != nil {
		cancel()
		return nil, nil, nil, nil, false, startErr
	}
	return ep, inst, callCtx, cancel, isProbe, nil
}

// SendStateSync 向已运行的外部插件单向推送 state.sync 通知；未运行插件静默跳过，绝不因状态变更冷启动进程。
func (h *Host) SendStateSync(ctx context.Context, pluginID string, body pluginapi.StateSyncBody) error {
	if h == nil || h.closed.Load() {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host is closed")
	}
	ep, err := h.lookupExternal(pluginID)
	if err != nil {
		return err
	}
	ep.mu.Lock()
	var inst *runningInstance
	if ep.state == StateReady && ep.activeInst != nil {
		inst = ep.activeInst
	}
	ep.mu.Unlock()
	if inst == nil || inst.transport == nil {
		return nil
	}
	return inst.transport.SendStateSync(ctx, body)
}
