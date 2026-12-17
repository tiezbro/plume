// 双层 UI 生命周期与 RPC（MountUI / UnmountUI / InvokeUIRPC / DispatchAction*）、独占 Steward 会话代管与定向会话观察投递。
package pluginhost

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
	"plume/internal/plugin/host/steward"
	"plume/internal/plugin/host/transport"
)

type mountUIResult struct {
	raw json.RawMessage
	gen string
}

// isAllowedStaticUnmountedUIRPC 判定允许在未挂载态（instanceGeneration=="" && mountSeq==0）执行的静态命令白名单。
func isAllowedStaticUnmountedUIRPC(method string) bool {
	switch strings.TrimSpace(method) {
	case "slot.invoke", "link.open", "session.deleteNote", "panel.beforeClose", "terminal.open", "terminal.run",
		"sidechat.set_default_model", "sidechat.open_session",
		"subagents.select_task", "subagents.stop_task":
		return true
	default:
		return false
	}
}

// MountUI 在界面与事件通道通知插件挂载 HTML 视图或原生轻槽位（按需冷启动）。
// 第二个返回值为实际挂载成功实例的 instanceGenTag；若请求过期、被更新序号抢占或提交前已卸载，
// 明确返回错误且第二项恒为 ""，绝不返回假成功。
func (h *Host) MountUI(ctx context.Context, pluginID string, req pluginapi.UIMountRequest) (json.RawMessage, string, error) {
	if strings.TrimSpace(req.SurfaceID) == "" {
		return nil, "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "surfaceId is required")
	}
	if req.MountSeq > uint64(pluginapi.MaxSafeInt) {
		return nil, "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "mountSeq exceeds MaxSafeInt")
	}
	res, err := dispatchChannelRPC(h, ctx, pluginID, slotUIEvent, defaultUIMountTimeoutMs, "uim", func(c context.Context, inst *runningInstance) (mountUIResult, error) {
		// 因为 UnmountUI 或新挂载可能先于本次 RPC 到达，所以先校验/分配单调序号；
		// 若 req.MountSeq 已落后于宿主记录则显式报错，绝不向调用方返回假成功。
		seq, ok := inst.beginSurfaceMount(req.SurfaceID, req.MountSeq)
		if !ok {
			return mountUIResult{}, pluginapi.NewError(pluginapi.CodeCancelled, "ui mount request is stale or superseded")
		}
		wireReq := req
		// 因为旧外部插件可能使用严格未知字段解码，所以仅在对端宣告 FeatureUIMountSeq 时序列化 mountSeq。
		if inst.supportsFeature(pluginapi.FeatureUIMountSeq) {
			wireReq.MountSeq = seq
		} else {
			wireReq.MountSeq = 0
		}
		resp, err := inst.transport.MountUI(c, wireReq)
		if err != nil {
			return mountUIResult{}, err
		}
		// 因为在途期间可能已被卸载或被更高序号抢占，所以提交被拒时返回明确错误且不返回实例代际。
		if !inst.commitSurfaceMount(req.SurfaceID, seq) {
			return mountUIResult{}, pluginapi.NewError(pluginapi.CodeCancelled, "ui mount superseded or unmounted before commit")
		}
		return mountUIResult{raw: resp, gen: inst.instanceGenTag}, nil
	})
	if err != nil {
		return nil, "", err
	}
	return res.raw, res.gen, nil
}

// UnmountUI 向当前运行中的插件发送视图销毁通知（绝不冷启动未运行的插件）。
// 传入非空 instanceGeneration 时仅匹配当前活跃实例代际才推进 unmountedSeq 并下发 ui.unmount；
// 若实例已重启换代或已停止则直接安全返回 nil，绝不误伤新一代际同 SurfaceID。
func (h *Host) UnmountUI(ctx context.Context, pluginID, instanceGeneration string, body pluginapi.UIUnmountBody) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if body.SurfaceID == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "surfaceId is required")
	}
	if body.MountSeq > uint64(pluginapi.MaxSafeInt) {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "mountSeq exceeds MaxSafeInt")
	}
	ep, err := h.lookupExternal(pluginID)
	if err != nil {
		return err
	}
	gen := strings.TrimSpace(instanceGeneration)
	ep.mu.Lock()
	inst := ep.activeInst
	ready := ep.state == StateReady
	ep.mu.Unlock()
	if inst == nil || !ready {
		return nil
	}
	if gen != "" && inst.instanceGenTag != gen {
		return nil
	}
	stale := inst.markSurfaceUnmounted(body.SurfaceID, body.MountSeq)
	supportsMountSeq := inst.supportsFeature(pluginapi.FeatureUIMountSeq)
	// 因为旧客户端无法按 mountSeq 过滤，所以过期卸载绝不下发无序号 ui.unmount，避免误卸新表面。
	if !supportsMountSeq && stale {
		return nil
	}
	wireBody := body
	if !supportsMountSeq {
		wireBody.MountSeq = 0
	}
	return inst.transport.UnmountUI(ctx, wireBody)
}

// InvokeUIRPC 在界面与事件通道将视图或静态命令 RPC 转发至插件后端（ui.rpc，绝不被慢工具阻塞）。
// 挂载态调用（instanceGeneration != "" && mountSeq > 0）严禁冷启动新代际，必须精确命中当前活跃实例及已挂载序号；
// 非挂载态静态命令调用（两者皆空/零）仅放行白名单静态命令，半填写直接返回 CodeInvalidArgument。
func (h *Host) InvokeUIRPC(
	ctx context.Context,
	pluginID, instanceGeneration string,
	mountSeq uint64,
	req pluginapi.UIRPCRequest,
) (pluginapi.UIRPCResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	gen := strings.TrimSpace(instanceGeneration)
	if mountSeq > uint64(pluginapi.MaxSafeInt) {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "mountSeq exceeds MaxSafeInt")
	}
	if (gen != "") != (mountSeq > 0) {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "instanceGeneration and mountSeq must both be set or both be empty")
	}
	if strings.TrimSpace(req.Method) == "" {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "ui.rpc method is required")
	}
	if gen == "" {
		if !isAllowedStaticUnmountedUIRPC(req.Method) {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "mounted ui.rpc requires instanceGeneration and mountSeq")
		}
		return dispatchChannelRPC(h, ctx, pluginID, slotUIEvent, defaultUIRPCTimeoutMs, "uirpc", func(c context.Context, inst *runningInstance) (pluginapi.UIRPCResponse, error) {
			return inst.transport.InvokeUIRPC(c, req)
		})
	}
	if strings.TrimSpace(req.SurfaceID) == "" {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "surfaceId is required for mounted ui.rpc")
	}
	if err := checkPreAbortedContext(ctx); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	ep, err := h.lookupExternal(pluginID)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	isProbe, cbErr := ep.acquireBreakerProbe()
	if cbErr != nil {
		return pluginapi.UIRPCResponse{}, cbErr
	}
	ep.mu.Lock()
	if _, cerr := ep.checkCallableLocked(); cerr != nil {
		ep.mu.Unlock()
		ep.finishNeutralProbe(isProbe)
		return pluginapi.UIRPCResponse{}, cerr
	}
	inst := ep.activeInst
	if inst == nil || ep.state != StateReady || inst.instanceGenTag != gen {
		ep.mu.Unlock()
		ep.finishNeutralProbe(isProbe)
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "plugin instance generation is no longer active")
	}
	ep.mu.Unlock()

	if !inst.isSurfaceMounted(req.SurfaceID, mountSeq) {
		ep.finishNeutralProbe(isProbe)
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "target ui surface mount is not active")
	}
	budgetMs := transport.EffectiveBudgetMs(ctx, defaultUIRPCTimeoutMs)
	if budgetMs <= 0 {
		ep.finishNeutralProbe(isProbe)
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "request deadline already exceeded")
	}
	callCtx, cancel := context.WithTimeout(ctx, time.Duration(budgetMs)*time.Millisecond)
	defer cancel()

	if err := inst.acquireUIEvent(callCtx); err != nil {
		ep.finishNeutralProbe(isProbe)
		return pluginapi.UIRPCResponse{}, err
	}
	// 拿到通道槽位后再次核对挂载态，防止排队期间已完成卸载或被更高序号覆盖。
	if !inst.isSurfaceMounted(req.SurfaceID, mountSeq) {
		inst.releaseUIEvent(false)
		ep.finishNeutralProbe(isProbe)
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "target ui surface mount is no longer active")
	}
	res, callErr := inst.transport.InvokeUIRPC(callCtx, req)
	if callErr != nil {
		inst.releaseUIEvent(false)
		h.handleCallError(ctx, callCtx, ep, inst, isProbe, callErr, fmt.Sprintf("uirpc:%s:%d", ep.id, h.clock.Now().UnixNano()), false)
		return pluginapi.UIRPCResponse{}, transport.ToHostPluginErr(callErr, pluginapi.CodeHandlerError)
	}
	ep.recordCallSuccess(isProbe)
	inst.releaseUIEvent(true)
	return res, nil
}

// DispatchActionForGeneration 按绘制时捕获的 (owner, expectedGeneration, surfaceID, sessionID, documentId, revision) 精确校验并派发 UI 动作。
// 若原实例代际已退出或已被新版本替代（即使新版本发布相同 documentId/revision），一律拒绝，绝不串投至新代 handler；
// 派发时向插件回填真实 cur.SurfaceID、cur.SlotID 与 cur.SessionID。
func (h *Host) DispatchActionForGeneration(
	ctx context.Context,
	owner, expectedGeneration, surfaceID, sessionID string,
	event uischema.ActionEvent,
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if owner == "" || expectedGeneration == "" {
		return pluginapi.NewError(pluginapi.CodeNotFound, "action owner or generation is empty")
	}
	if err := checkPreAbortedContext(ctx); err != nil {
		return err
	}

	cur, ok := h.uiBatch.Lookup(owner, expectedGeneration, surfaceID, sessionID, event.DocumentID)
	if !ok {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "target ui document generation is no longer active")
	}
	if cur.Revision != event.Revision {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "stale ui document revision")
	}
	if err := uischema.ValidateAction(cur.Document, event); err != nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
	}

	ext, err := h.lookupExternal(owner)
	if err != nil {
		return err
	}

	isProbe, cbErr := ext.acquireBreakerProbe()
	if cbErr != nil {
		return cbErr
	}

	ext.mu.Lock()
	inst := ext.activeInst
	if inst == nil || inst.instanceGenTag != expectedGeneration || ext.state != StateReady {
		ext.mu.Unlock()
		ext.finishNeutralProbe(isProbe)
		return pluginapi.NewError(pluginapi.CodeProcessExited, "plugin instance generation is no longer active")
	}
	ext.mu.Unlock()

	budgetMs := transport.EffectiveBudgetMs(ctx, defaultUIActionTimeoutMs)
	if budgetMs <= 0 {
		ext.finishNeutralProbe(isProbe)
		return pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "action deadline exceeded")
	}
	actCtx, cancel := context.WithTimeout(ctx, time.Duration(budgetMs)*time.Millisecond)
	defer cancel()

	if err := inst.acquireUIEvent(actCtx); err != nil {
		ext.finishNeutralProbe(isProbe)
		return err
	}

	payload, merr := json.Marshal(event)
	if merr != nil {
		inst.releaseUIEvent(false)
		ext.finishNeutralProbe(isProbe)
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode action event")
	}

	callToken := fmt.Sprintf("act:%s:%d:%d", ext.id, inst.pid, h.clock.Now().UnixNano())
	callErr := inst.transport.SendUIAction(actCtx, pluginapi.UIActionRequest{
		SurfaceID: cur.SurfaceID,
		SlotID:    cur.SlotID,
		ActionID:  event.ActionID,
		SessionID: cur.SessionID,
		Payload:   payload,
	})
	if callErr != nil {
		inst.releaseUIEvent(false)
		h.handleCallError(ctx, actCtx, ext, inst, isProbe, callErr, callToken, true)
		return transport.ToHostPluginErr(callErr, pluginapi.CodeHandlerError)
	}
	ext.recordCallSuccess(isProbe)
	inst.releaseUIEvent(true)
	return nil
}

// StewardState 返回宿主当前的独占代管会话状态快照（线程安全）。
func (h *Host) StewardState() pluginapi.StewardControlState {
	if h == nil || h.steward == nil {
		return pluginapi.StewardControlState{}
	}
	return h.steward.State()
}

// IsStewardActive 报告当前是否处于插件代管会话状态（激活期间强制禁用「以后不再问」）。
func (h *Host) IsStewardActive() bool {
	return h.StewardState().Active
}

// SetStewardCallback 注册代管状态变更回调（例如向 UI 主线程推送横幅状态与开关同步）。
func (h *Host) SetStewardCallback(fn func(pluginapi.StewardControlState)) {
	if h == nil || h.steward == nil {
		return
	}
	h.steward.SetCallback(fn)
}

// ClaimSteward 独占授权指定插件接管会话管理（manage: "sessions"）。
// 仅允许当前已发现、处于 StatusEnabled 且声明了 CapSessionManage 的插件接管；
// 若宿主正在由另一插件代管，本次调用将原子撤销原插件的代管权并切换为新插件。
func (h *Host) ClaimSteward(pluginID string) (pluginapi.StewardControlState, error) {
	if h == nil || h.steward == nil {
		return pluginapi.StewardControlState{}, pluginapi.NewError(pluginapi.CodeProcessExited, "plugin host unavailable")
	}
	id := strings.TrimSpace(pluginID)
	if id == "" {
		return pluginapi.StewardControlState{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "plugin id is required")
	}
	return h.steward.Claim(func(commit func(pluginapi.StewardControlState)) error {
		h.mu.RLock()
		defer h.mu.RUnlock()
		if h.closed.Load() {
			return pluginapi.NewError(pluginapi.CodeProcessExited, "plugin host unavailable")
		}
		entry, ok := h.findCatalogPluginLocked(id)
		if !ok {
			return pluginapi.NewError(pluginapi.CodeNotFound, "plugin not found in catalog")
		}
		if entry.Status != StatusEnabled {
			return pluginapi.NewError(pluginapi.CodePermissionDenied, "disabled or untrusted plugin cannot manage sessions")
		}
		if !hasCapabilityGrant(entry.Capabilities, pluginapi.CapSessionManage) {
			return pluginapi.NewError(pluginapi.CodePermissionDenied, "plugin does not declare session.manage capability")
		}
		observe := entry.Observe
		if observe == pluginapi.StewardObserveNone && hasCapabilityGrant(entry.Capabilities, pluginapi.CapSessionObserveAll) {
			observe = pluginapi.StewardObserveAll
		}
		commit(steward.NewActiveState(entry.ID, entry.DisplayName, observe, h.clock.Now().Unix()))
		return nil
	})
}

// StopSteward 立即收回当前所有插件的会话代管权。
func (h *Host) StopSteward() pluginapi.StewardControlState {
	if h == nil || h.steward == nil {
		return pluginapi.StewardControlState{}
	}
	return h.steward.Clear()
}

func (h *Host) findCatalogPluginLocked(id string) (PluginEntry, bool) {
	for _, p := range h.catalog.Plugins {
		if p.ID == id {
			return p, true
		}
	}
	return PluginEntry{}, false
}

// reconcileStewardAfterRefresh 在目录刷新或停用后核验当前代管插件是否仍然启用且保有 session.manage 权限，
// 否则按原插件 ID 做 CAS 收回，绝不误清并发刚切换上的新代管插件。
func (h *Host) reconcileStewardAfterRefresh() {
	cur := h.StewardState()
	if !cur.Active {
		return
	}
	h.mu.RLock()
	entry, ok := h.findCatalogPluginLocked(cur.PluginID)
	valid := ok && entry.Status == StatusEnabled && hasCapabilityGrant(entry.Capabilities, pluginapi.CapSessionManage)
	h.mu.RUnlock()
	if !valid {
		h.steward.ClearIfPlugin(cur.PluginID)
	}
}

// EmitSessionEventTo 仅向目标已 Ready 且声明 observe="all" 的单个外部插件异步推送会话观察事件（session.event）。
// 绝不冷启动未运行的外部子进程，绝不阻塞调用者。
func (h *Host) EmitSessionEventTo(pluginID string, body pluginapi.SessionEventBody) error {
	if h == nil || h.closed.Load() {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host is closed")
	}
	id := strings.TrimSpace(pluginID)
	if id == "" || strings.TrimSpace(body.Event) == "" || strings.TrimSpace(body.SessionID) == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "pluginId, event and sessionId are required")
	}

	h.mu.RLock()
	if h.closed.Load() {
		h.mu.RUnlock()
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host is closed")
	}
	ep := h.externals[id]
	if ep == nil {
		h.mu.RUnlock()
		return pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("plugin %q not found", id))
	}
	ep.mu.Lock()
	cand, cerr := ep.checkCallableLocked()
	if cerr != nil {
		ep.mu.Unlock()
		h.mu.RUnlock()
		return cerr
	}
	obs := cand.Manifest.Observe
	if obs != pluginapi.StewardObserveAll && obs != pluginapi.StewardObserveOwned {
		ep.mu.Unlock()
		h.mu.RUnlock()
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "plugin does not declare observe=all or observe=owned")
	}
	var inst *runningInstance
	if ep.state == StateReady && ep.activeInst != nil {
		inst = ep.activeInst
	}
	ep.mu.Unlock()
	h.mu.RUnlock()

	if obs == pluginapi.StewardObserveOwned {
		lookup := loadCallback(&h.cbMu, &h.sessionOwnerLookup)
		if lookup == nil || !strings.EqualFold(strings.TrimSpace(lookup(context.Background(), body.SessionID)), id) {
			return pluginapi.NewError(pluginapi.CodePermissionDenied, "session is not owned by plugin")
		}
	}
	if inst == nil {
		return nil
	}
	if !inst.enqueueSessionEvent(body) {
		h.droppedHooks.Add(1)
		return pluginapi.NewError(pluginapi.CodeBusy, "session event queue full")
	}
	return nil
}

func (h *Host) resolveTurnInst(pluginID, turnID, engineID string, checkEngine, requireRunning bool) (*runningInstance, error) {
	ep, err := h.lookupExternal(pluginID)
	if err != nil {
		return nil, err
	}
	ep.mu.Lock()
	defer ep.mu.Unlock()
	if turnID != "" {
		if inst := ep.turnInst[turnID]; inst != nil && inst.transport != nil {
			if checkEngine {
				if cerr := checkEngineDecl(inst.manifest.Engines, engineID); cerr != nil {
					return nil, cerr
				}
			}
			return inst, nil
		}
	}
	if checkEngine {
		if cand, cerr := ep.checkCallableLocked(); cerr != nil {
			return nil, cerr
		} else if cerr = checkEngineDecl(cand.Manifest.Engines, engineID); cerr != nil {
			return nil, cerr
		}
	}
	if ep.state == StateReady && ep.activeInst != nil && ep.activeInst.transport != nil {
		return ep.activeInst, nil
	}
	if requireRunning {
		return nil, pluginapi.NewError(pluginapi.CodeProcessExited, "plugin instance is not running")
	}
	return nil, nil
}

// ListEngineModels 在同步钩子通道按需拉起插件并查询外部引擎模型列表（engine.models）。
func (h *Host) ListEngineModels(ctx context.Context, pluginID string, req pluginapi.EngineModelsRequest) (pluginapi.EngineModelsResponse, error) {
	if _, err := h.resolveTurnInst(pluginID, "", req.EngineID, true, false); err != nil {
		return pluginapi.EngineModelsResponse{}, err
	}
	return dispatchChannelRPC(
		h, ctx, pluginID, slotHook, defaultEngineModelsTimeoutMs, "engm",
		func(c context.Context, inst *runningInstance) (pluginapi.EngineModelsResponse, error) {
			return inst.transport.ListEngineModels(c, req)
		},
	)
}

// StartEngineTurn 在工具通道按需拉起插件并发起外部引擎流式回合执行（engine.turn_start），
// 期间将 turnID 绑定到执行实例以支持热重载后经 ep.retired 精准排空路由。
func (h *Host) StartEngineTurn(
	ctx context.Context,
	pluginID string,
	req pluginapi.EngineTurnRequest,
	onEvent func(pluginapi.EngineTurnEvent),
) (pluginapi.EngineTurnResult, error) {
	if req.TurnID == "" || req.SessionID == "" || req.EngineID == "" {
		return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "turnId, sessionId and engineId are required")
	}
	if _, err := h.resolveTurnInst(pluginID, "", req.EngineID, true, false); err != nil {
		return pluginapi.EngineTurnResult{}, err
	}
	return dispatchChannelRPC(h, ctx, pluginID, slotTool, pluginapi.MaxTimeoutMs, "engt", func(c context.Context, inst *runningInstance) (pluginapi.EngineTurnResult, error) {
		if berr := inst.plugin.bindTurn(req.TurnID, inst); berr != nil {
			return pluginapi.EngineTurnResult{}, berr
		}
		defer inst.plugin.unbindTurn(req.TurnID, inst)
		return inst.transport.StartEngineTurn(c, req, onEvent)
	})
}

// SteerEngineTurn 优先按 turnInst[turnID]（含已退居 ep.retired 的旧代际实例）向运行中回合追加指令。
func (h *Host) SteerEngineTurn(ctx context.Context, pluginID string, req pluginapi.EngineTurnSteerRequest) (pluginapi.EngineTurnSteerResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if req.TurnID == "" || req.SessionID == "" || req.EngineID == "" || req.Text == "" {
		return pluginapi.EngineTurnSteerResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "turnId, sessionId, engineId and text are required")
	}
	inst, err := h.resolveTurnInst(pluginID, req.TurnID, req.EngineID, true, true)
	if err != nil {
		return pluginapi.EngineTurnSteerResponse{}, err
	}
	callCtx, cancel := context.WithTimeout(ctx, time.Duration(defaultEngineSteerTimeoutMs)*time.Millisecond)
	defer cancel()
	if err := inst.acquireHook(callCtx); err != nil {
		return pluginapi.EngineTurnSteerResponse{}, err
	}
	resp, callErr := inst.transport.SteerEngineTurn(callCtx, req)
	inst.releaseHook(callErr == nil)
	return resp, callErr
}

// CancelEngineTurn 优先按 turnInst[turnID]（含 ep.retired）精准投递回合取消通知；插件未运行时静默返回 nil。
func (h *Host) CancelEngineTurn(pluginID string, body pluginapi.EngineTurnCancelBody) error {
	if h == nil || h.closed.Load() {
		return nil
	}
	inst, err := h.resolveTurnInst(pluginID, body.TurnID, "", false, false)
	if err != nil || inst == nil {
		return err
	}
	if err := checkEngineDecl(inst.manifest.Engines, ""); err != nil {
		return err
	}
	return inst.transport.CancelEngineTurn(body)
}

// HoldEngineTurnActivity 在宿主带外工具（如 mcpbridge）执行期间暂停对应外部引擎回合的空闲计时并续期。
func (h *Host) HoldEngineTurnActivity(pluginID, turnID string) func() {
	if h == nil || h.closed.Load() || turnID == "" {
		return func() {}
	}
	inst, err := h.resolveTurnInst(pluginID, turnID, "", false, false)
	if err != nil || inst == nil || inst.transport == nil {
		return func() {}
	}
	return inst.transport.HoldEngineTurnActivity(turnID)
}
