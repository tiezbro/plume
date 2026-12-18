// services_wire.go 负责将托管 Node、跨插件服务 DAG、高阶能力 capext、capgate 统一门禁与命令/提及/供应商子系统总装进 Runtime。
package pluginruntime

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	mcpstore "plume/internal/core/agent/runtime/mcp/store"
	"plume/internal/core/providers"
	pluginhost "plume/internal/plugin/host"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/host/services"
	"plume/internal/plugin/runtime/agentbridge"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/plugin/runtime/extproviders"
	"plume/internal/plugin/runtime/noderuntime"
)

func (rt *Runtime) initSubsystems(cfg *pluginhost.Config) {
	if rt.dataDir != "" {
		rt.nodeRT = noderuntime.New(noderuntime.Config{
			DataDir:     rt.dataDir,
			BaseContext: rt.baseCtx,
		})
		if cfg.NodeBinaryResolver == nil {
			cfg.NodeBinaryResolver = rt.nodeRT.Resolver()
			rt.managedNodeActive = true
		}
	}
	rt.svcReg = services.NewRegistry()
	rt.obsHub = capext.NewObservationHub(func(pluginID string, body pluginapi.SessionEventBody) {
		if rt.host == nil {
			return
		}
		if err := rt.host.EmitSessionEventTo(pluginID, body); err != nil {
			var perr *pluginapi.Error
			if !errors.As(err, &perr) || (perr.Code != pluginapi.CodeNotFound && perr.Code != pluginapi.CodeProcessExited && perr.Code != pluginapi.CodePermissionDenied) {
				rt.reportError("observation:"+pluginID, err)
			}
		}
	})
	rt.initEngineAndProcSubsystems()
}

func (rt *Runtime) wireHostCallbacks() {
	if rt.host == nil {
		return
	}
	rt.svcRouter = services.NewRouter(rt.svcReg, rt.host)
	rt.svcRouter.RegisterHost("plume.plan", rt.callPlanService)
	rt.svcRouter.RegisterHost("plume.mcp", rt.callMCPService)
	rt.cmdHub = extproviders.NewCommandHub(rt.host)
	rt.mentionHub = extproviders.NewMentionHub(rt.host)
	rt.wireEngineHostCallbacks()

	rt.host.SetServiceCallCallback(func(ctx context.Context, caller capgate.CallerIdentity, req pluginapi.ServiceCallRequest) (pluginapi.ServiceCallResponse, error) {
		inject := rt.pluginInjectList(caller.PluginID)
		return rt.svcRouter.Route(ctx, caller, inject, req)
	})
	rt.host.SetProviderChangedCallback(func(pluginID string, body pluginapi.ProviderChangedBody) {
		if rt.baseCtx != nil && rt.baseCtx.Err() != nil {
			return
		}
		rt.mu.RLock()
		ph := rt.providerHub
		rt.mu.RUnlock()
		if ph != nil {
			ph.OnProviderChanged(pluginID, body)
		}
		if rt.agentReg != nil {
			rt.agentReg.OnProviderChanged(pluginID)
		}
		if rt.baseCtx == nil || rt.baseCtx.Err() == nil {
			rt.notifyProvidersChanged(pluginID)
		}
	})
	rt.host.SetStateSyncCallback(rt.handlePluginStateSync)
	rt.host.SetCatalogChangedCallback(rt.handleHostCatalogChanged)
	rt.host.SetDiagnosticCallback(func(op, pluginID string, err error) {
		if op == "service_conflict" {
			return // reconcileServices 已统一经 reportError("service-conflict", ...) 上报，避免重复触发。
		}
		label := "host"
		if op != "" {
			label = "host:" + op
		}
		if pluginID != "" {
			label += ":" + pluginID
		}
		rt.reportError(label, err)
	})
}

func (rt *Runtime) handleHostCatalogChanged() {
	if rt == nil || (rt.baseCtx != nil && rt.baseCtx.Err() != nil) {
		return
	}
	rt.suppressMu.Lock()
	if rt.suppressHostCatalog > 0 {
		rt.suppressedCatalogDirty = true
		rt.suppressMu.Unlock()
		return
	}
	rt.suppressMu.Unlock()
	// 因为宿主侧异步状态跃迁（如启动失败熔断/隔离、冷却恢复、依赖缺失或外部启停）不经过 SetPluginEnabled，
	// 所以检测到活跃集漂移时立即走统一子系统对账，确保目录、设置页与对话工具完全一致。
	if rt.hasActiveCatalogDrift() {
		rt.syncSubsystems()
		return
	}
	rt.notifyCatalogChanged()
}

func (rt *Runtime) pluginInjectList(pluginID string) []string {
	if rt == nil || rt.host == nil {
		return nil
	}
	for _, p := range rt.host.List().Plugins {
		if p.ID == pluginID {
			return append([]string(nil), p.Inject...)
		}
	}
	return nil
}

// BindProviderRegistry 将外部插件模型供应商源与本体 providers.Registry 绑定。
func (rt *Runtime) BindProviderRegistry(reg *providers.Registry) {
	if rt == nil || reg == nil || rt.host == nil {
		return
	}
	ph := extproviders.NewProviderHub(reg, rt.host)
	rt.mu.Lock()
	rt.providerHub = ph
	rt.mu.Unlock()
	rt.syncSubsystems()
}

// BindExtendedCapabilities 向能力网关路由器注册 SessionAccess、Steward 代管及模型/媒体/资源/Git/回收站处理器。
// 当 deps.ResourceBridge 未显式提供时默认装配委托至 Host.ListResources/ReadResource 的真实桥接，并立即同步清单声明资源。
func (rt *Runtime) BindExtendedCapabilities(deps capext.Deps) {
	if rt == nil || rt.capRouter == nil {
		return
	}
	if deps.DataDir == "" {
		deps.DataDir = rt.dataDir
	}
	if deps.ResourceBridge == nil && rt.host != nil {
		deps.ResourceBridge = hostResourceBridge{host: rt.host}
	}
	if deps.Agents == nil && rt.agentReg != nil {
		deps.Agents = rt.agentReg
	}
	if deps.RegisterInstanceCleanup == nil {
		deps.RegisterInstanceCleanup = rt.registerLeaseCleanupUnique
	}
	if deps.Appearance != nil {
		if deps.Appearance.DataDir == "" {
			deps.Appearance.DataDir = deps.DataDir
		}
		if deps.Appearance.VerifyGesture == nil {
			deps.Appearance.VerifyGesture = rt.VerifyGesture
		}
		if deps.Appearance.ReadStagedAsset == nil {
			deps.Appearance.ReadStagedAsset = rt.readStagedAppearanceAsset
		}
	}
	if deps.Store != nil {
		store := deps.Store
		lookup := func(ctx context.Context, pluginID, sid string) bool {
			summary, err := store.Get(ctx, sid)
			return err == nil && summary.Steward != "" && summary.Steward == pluginID
		}
		ownerLookup := func(ctx context.Context, sid string) string {
			summary, err := store.Get(ctx, sid)
			if err != nil {
				return ""
			}
			return strings.TrimSpace(summary.Owner)
		}
		rt.capGate.SetSessionSteward(lookup)
		if rt.obsHub != nil {
			rt.obsHub.SetSessionOwnerLookup(ownerLookup)
		}
		if rt.host != nil {
			rt.host.SetSessionStewardLookup(lookup)
			rt.host.SetSessionOwnerLookup(ownerLookup)
		}
	} else {
		if rt.obsHub != nil {
			rt.obsHub.SetSessionOwnerLookup(nil)
		}
		if rt.host != nil {
			rt.host.SetSessionOwnerLookup(nil)
		}
	}
	rt.manifestResMu.Lock()
	capext.RegisterAll(rt.capRouter, deps)
	rt.mu.Lock()
	rt.resourceRouterBound = deps.Resources != nil
	rt.manifestResources = nil
	rt.mu.Unlock()
	rt.manifestResMu.Unlock()
	if deps.Resources != nil && rt.host != nil {
		for _, item := range rt.syncManifestResources(rt.host.List()) {
			rt.reportError(item.op, item.err)
		}
	}
}

// InvokeCapability 允许受信桌面 UI 桥接层（如 pluginui）以对应已启用外部插件身份经 capgate.Gate
// 走统一鉴权与滑动窗口限流读写 settings/store/human 等受控能力。
func (rt *Runtime) InvokeCapability(ctx context.Context, pluginID string, cap pluginapi.Capability, action, sessionID string, payload json.RawMessage) (json.RawMessage, error) {
	if rt == nil || rt.capGate == nil || rt.host == nil {
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "plugin runtime unavailable")
	}
	pid := strings.TrimSpace(pluginID)
	var entry *pluginhost.PluginEntry
	for _, p := range rt.host.List().Plugins {
		if p.ID == pid {
			cp := p
			entry = &cp
			break
		}
	}
	if entry == nil {
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "plugin not found")
	}
	if entry.Status != pluginhost.StatusEnabled || entry.UserDisabled {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "plugin is disabled or unavailable")
	}
	st := rt.host.StewardState()
	caller := capgate.CallerIdentity{
		PluginID:      entry.ID,
		Generation:    entry.Generation,
		Origin:        string(entry.Origin),
		DirPath:       entry.Dir,
		Capabilities:  effectiveBridgeCapabilities(*entry, cap),
		Observe:       entry.Observe,
		Manage:        entry.Manage,
		StewardActive: st.Active && st.PluginID == entry.ID,
	}
	req := capgate.Request{
		Caller:     caller,
		Capability: cap,
		Action:     action,
		SessionID:  sessionID,
		Payload:    payload,
	}
	return rt.capGate.Invoke(ctx, req)
}

func effectiveBridgeCapabilities(entry pluginhost.PluginEntry, cap pluginapi.Capability) []pluginapi.CapabilityGrant {
	grants := make([]pluginapi.CapabilityGrant, len(entry.Capabilities))
	hasCap := false
	for i, g := range entry.Capabilities {
		cp := g
		cp.Domains = slices.Clone(g.Domains)
		cp.Binaries = slices.Clone(g.Binaries)
		grants[i] = cp
		if g.Name == cap {
			hasCap = true
		}
	}
	// 若插件声明了 settings 界面槽位，前端设置页通过受信 UI Bridge 读写自身 settings.json 仍受 capgate 限流保护。
	if !hasCap && entry.HasSettings && (cap == pluginapi.CapSettingsRead || cap == pluginapi.CapSettingsWrite) {
		grants = append(grants, pluginapi.CapabilityGrant{Name: cap})
	}
	return grants
}

// SetUIHTMLPublishCallback 绑定接收外部插件视图增量事件推送的宿主回调（附带宿主真实实例代际标签）。
func (rt *Runtime) SetUIHTMLPublishCallback(fn func(pluginID, instanceGeneration string, body pluginapi.UIPublishBody)) {
	if rt == nil || rt.host == nil {
		return
	}
	rt.host.SetUIHTMLPublishCallback(fn)
}

// SetHTMLStateSyncCallback 绑定外置 HTML 视图专用的 state.sync 状态同步回调，不与原生视图事件通道混流。
func (rt *Runtime) SetHTMLStateSyncCallback(fn func(pluginID, topic string, payload any)) {
	if rt == nil {
		return
	}
	rt.mu.Lock()
	rt.htmlStateSyncCb = fn
	rt.mu.Unlock()
}

// SetHostActionGestureVerifier 注入敏感 ui.host_action 的一次性宿主手势令牌校验器；
// 未注入或校验失败时 SetHostActionBridge 一律拒绝执行 RequiresGesture 动作。
func (rt *Runtime) SetHostActionGestureVerifier(
	fn func(pluginID, generation, surfaceID, actionID, targetID, token string) bool,
) {
	if rt == nil {
		return
	}
	rt.mu.Lock()
	rt.hostActionGestureVerifier = fn
	rt.mu.Unlock()
}

// SetActionResultCallback 注册原生轻槽位 UI 动作派发完成后的结果回执回调（成功与失败均触发），
// 供应用壳层调度回 UI 主线程调用 pluginsurface.State.AckActionResult 收口草稿脏态与安全凭据清零。
func (rt *Runtime) SetActionResultCallback(
	fn func(owner, generation, surfaceID, sessionID, docID string, revision uint64, success bool),
) {
	if rt == nil {
		return
	}
	rt.mu.Lock()
	rt.onActionResult = fn
	rt.mu.Unlock()
}

func (rt *Runtime) notifyActionResult(owner, generation, surfaceID, sessionID, docID string, revision uint64, success bool) {
	if rt == nil {
		return
	}
	rt.mu.RLock()
	fn := rt.onActionResult
	rt.mu.RUnlock()
	if fn != nil {
		fn(owner, generation, surfaceID, sessionID, docID, revision, success)
	}
}

// SetHostActionCallback 绑定接收外部插件 ui.host_action 请求的宿主回调。
func (rt *Runtime) SetHostActionCallback(fn func(ctx context.Context, pluginID string, req pluginapi.UIHostActionRequest) (json.RawMessage, error)) {
	if rt == nil || rt.host == nil {
		return
	}
	rt.host.SetHostActionCallback(fn)
}

// NodeRuntime 返回托管单一版本 Node 运行时管理器。
func (rt *Runtime) NodeRuntime() *noderuntime.Manager {
	if rt == nil {
		return nil
	}
	return rt.nodeRT
}

// ServiceRegistry 返回跨插件命名服务依赖图注册表。
func (rt *Runtime) ServiceRegistry() *services.Registry {
	if rt == nil {
		return nil
	}
	return rt.svcReg
}

// CommandHub 返回外部插件 `/` 与 `$` 动态命令聚合中心。
func (rt *Runtime) CommandHub() *extproviders.CommandHub {
	if rt == nil {
		return nil
	}
	return rt.cmdHub
}

// MentionHub 返回外部插件 200ms 硬超时 `@` 提及聚合中心。
func (rt *Runtime) MentionHub() *extproviders.MentionHub {
	if rt == nil {
		return nil
	}
	return rt.mentionHub
}

// ProviderHub 返回外部插件模型供应商源中心。
func (rt *Runtime) ProviderHub() *extproviders.ProviderHub {
	if rt == nil {
		return nil
	}
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	return rt.providerHub
}

// ObservationHub 返回带 50ms 草稿节流的跨会话观察推送中心。
func (rt *Runtime) ObservationHub() *capext.ObservationHub {
	if rt == nil {
		return nil
	}
	return rt.obsHub
}

// HookAdapter 返回外部插件六大洋葱拦截钩子适配器。
func (rt *Runtime) HookAdapter() *agentbridge.HookAdapter {
	if rt == nil {
		return nil
	}
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	return rt.hookAdapter
}

func (rt *Runtime) closeSubsystems() {
	if rt.obsHub != nil {
		rt.obsHub.Close()
	}
	rt.closeEngineAndProcSubsystems()
	rt.clearServiceLifecycleQueue()
}

type dynamicMCPEntry struct {
	config      mcpstore.ServerConfig
	instanceGen uint64 // 0 表示目录/内置静态归属；>0 表示绑定单个运行实例代际
}

// HostServices 定义宿主计划服务与动态 MCP 服务的生产适配依赖。
type HostServices struct {
	Plan    func(context.Context, string, string, bool) (json.RawMessage, error)
	Changed func()
}

// BindHostServices 将计划查询/打开与动态连接器资源接入宿主服务路由。
func (rt *Runtime) BindHostServices(hostServices HostServices) {
	rt.mu.Lock()
	rt.hostServices = hostServices
	rt.mu.Unlock()
}

func (rt *Runtime) callPlanService(ctx context.Context, caller capgate.CallerIdentity, req pluginapi.ServiceCallRequest) (pluginapi.ServiceCallResponse, error) {
	if req.Method != "query" && req.Method != "open" {
		return pluginapi.ServiceCallResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "plan method must be query or open")
	}
	if err := capgate.CheckAccess(caller, pluginapi.CapSessionsRead, "get", nil); err != nil {
		return pluginapi.ServiceCallResponse{}, err
	}
	if req.SessionID != "" && !capext.IsSafeID(req.SessionID) {
		return pluginapi.ServiceCallResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "sessionId is required")
	}
	var payload struct{}
	if err := capext.DecodePayload(req.Payload, &payload); err != nil {
		return pluginapi.ServiceCallResponse{}, err
	}
	rt.mu.RLock()
	handler := rt.hostServices.Plan
	rt.mu.RUnlock()
	if handler == nil {
		return pluginapi.ServiceCallResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "plan service is unavailable")
	}
	raw, err := handler(ctx, caller.PluginID, req.SessionID, req.Method == "open")
	return pluginapi.ServiceCallResponse{Data: raw}, err
}

func (rt *Runtime) callMCPService(ctx context.Context, caller capgate.CallerIdentity, req pluginapi.ServiceCallRequest) (pluginapi.ServiceCallResponse, error) {
	var payload struct {
		Name   string                `json:"name"`
		Config mcpstore.ServerConfig `json:"config"`
	}
	if err := capext.DecodePayload(req.Payload, &payload); err != nil {
		return pluginapi.ServiceCallResponse{}, err
	}
	if !capext.IsSafeID(payload.Name) {
		return pluginapi.ServiceCallResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "connector name is required")
	}
	if req.Method != "register" && req.Method != "remove" {
		return pluginapi.ServiceCallResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "mcp method must be register or remove")
	}
	config := payload.Config.Clone()
	if req.Method == "register" {
		if config.Transport == mcpstore.TransportStdio {
			body, _ := json.Marshal(map[string]string{"binary": filepath.Base(config.Command)})
			if err := capgate.CheckAccess(caller, pluginapi.CapProcessStdio, "spawn", body); err != nil {
				return pluginapi.ServiceCallResponse{}, err
			}
		} else {
			body, _ := json.Marshal(map[string]string{"url": config.URL})
			if err := capgate.CheckAccess(caller, pluginapi.CapNetFetch, "fetch", body); err != nil {
				return pluginapi.ServiceCallResponse{}, err
			}
		}
		if code := mcpstore.ValidateDraft(mcpstore.ServerDraft{Name: payload.Name, Transport: config.Transport, Command: config.Command, URL: config.URL}); code != "" {
			return pluginapi.ServiceCallResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid connector config: "+code)
		}
	}
	pid, name, gen := caller.PluginID, payload.Name, caller.InstanceGen
	id := "dynamic__" + pid + "__" + name
	config.ID = id
	config.Name = name
	config.ManagedBy = mcpstore.ManagedByPlugin
	config.Plugin = pid

	if req.Method == "register" && gen > 0 {
		rt.mu.RLock()
		_, enabled := rt.activePlugins[pid]
		existing, hasExisting := rt.dynamicMCP[pid][name]
		rt.mu.RUnlock()
		if !enabled {
			return pluginapi.ServiceCallResponse{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "connector owner is disabled")
		}
		if hasExisting && existing.instanceGen > gen {
			return pluginapi.ServiceCallResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "plugin instance superseded")
		}
		// 必须先校验并绑定运行实例租约再写入 dynamicMCP，防止已撤销或旧代际实例覆写新代连接器。
		if !rt.registerLeaseCleanupUnique(pid, gen, "dynamic_mcp:"+name, func() {
			rt.clearDynamicMCPForInstanceEntry(pid, gen, name)
		}) {
			return pluginapi.ServiceCallResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "plugin instance already stopped")
		}
	}

	lockedLease := req.Method == "register" && gen > 0
	if lockedLease {
		// 遵循单向锁序 leaseMu -> rt.mu，确认租约未撤销的同时原子提交写入，避免停止回调与写入交错泄漏。
		rt.leaseMu.Lock()
		if rt.isLeaseRevokedLocked(pid, gen) {
			rt.leaseMu.Unlock()
			return pluginapi.ServiceCallResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "plugin instance already stopped")
		}
	}
	rt.mu.Lock()
	_, enabled := rt.activePlugins[pid]
	if !enabled {
		rt.mu.Unlock()
		if lockedLease {
			rt.leaseMu.Unlock()
		}
		return pluginapi.ServiceCallResponse{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "connector owner is disabled")
	}
	if gen > 0 {
		if existing, ok := rt.dynamicMCP[pid][name]; ok && existing.instanceGen > gen {
			rt.mu.Unlock()
			if lockedLease {
				rt.leaseMu.Unlock()
			}
			return pluginapi.ServiceCallResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "plugin instance superseded")
		}
	}
	if req.Method == "register" {
		if rt.dynamicMCP == nil {
			rt.dynamicMCP = make(map[string]map[string]dynamicMCPEntry)
		}
		if rt.dynamicMCP[pid] == nil {
			rt.dynamicMCP[pid] = make(map[string]dynamicMCPEntry)
		}
		rt.dynamicMCP[pid][name] = dynamicMCPEntry{
			config:      config,
			instanceGen: gen,
		}
	} else {
		delete(rt.dynamicMCP[pid], name)
		if len(rt.dynamicMCP[pid]) == 0 {
			delete(rt.dynamicMCP, pid)
		}
	}
	changed := rt.hostServices.Changed
	rt.mu.Unlock()
	if lockedLease {
		rt.leaseMu.Unlock()
	}
	if changed != nil {
		changed()
	}
	raw, err := json.Marshal(map[string]any{"ok": true, "id": id})
	return pluginapi.ServiceCallResponse{Data: raw}, err
}

// DynamicMCPServers 返回按插件归属隔离的动态连接器快照。
func (rt *Runtime) DynamicMCPServers() []mcpstore.ServerConfig {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	var out []mcpstore.ServerConfig
	for _, entries := range rt.dynamicMCP {
		for _, entry := range entries {
			out = append(out, entry.config.Clone())
		}
	}
	slices.SortFunc(out, func(a, b mcpstore.ServerConfig) int { return strings.Compare(a.ID, b.ID) })
	return out
}

func (rt *Runtime) clearDynamicMCP(pluginID string) func() {
	rt.mu.Lock()
	had := len(rt.dynamicMCP[pluginID]) > 0
	delete(rt.dynamicMCP, pluginID)
	changed := rt.hostServices.Changed
	rt.mu.Unlock()
	if had {
		return changed
	}
	return nil
}

func (rt *Runtime) clearDynamicMCPForInstanceEntry(pluginID string, instanceGen uint64, name string) {
	if rt == nil || instanceGen == 0 {
		return
	}
	rt.mu.Lock()
	entries := rt.dynamicMCP[pluginID]
	entry, ok := entries[name]
	removed := false
	if ok && entry.instanceGen == instanceGen {
		delete(entries, name)
		if len(entries) == 0 {
			delete(rt.dynamicMCP, pluginID)
		}
		removed = true
	}
	changed := rt.hostServices.Changed
	rt.mu.Unlock()
	if removed && changed != nil {
		changed()
	}
}

func (rt *Runtime) clearDynamicMCPForInstance(pluginID string, instanceGen uint64) {
	if rt == nil || instanceGen == 0 {
		return
	}
	rt.mu.Lock()
	entries := rt.dynamicMCP[pluginID]
	removed := false
	for name, entry := range entries {
		if entry.instanceGen == instanceGen {
			delete(entries, name)
			removed = true
		}
	}
	if removed && len(entries) == 0 {
		delete(rt.dynamicMCP, pluginID)
	}
	changed := rt.hostServices.Changed
	rt.mu.Unlock()
	if removed && changed != nil {
		changed()
	}
}

// ClearPluginServiceResources 回收指定插件动态登记的全部连接器。
func (rt *Runtime) ClearPluginServiceResources(pluginID string) {
	if rt == nil {
		return
	}
	if cb := rt.clearDynamicMCP(pluginID); cb != nil {
		cb()
	}
}
