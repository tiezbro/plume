// services_reconcile.go 负责外部插件全量目录子系统同步、已移除插件清理、跨插件命名服务 DAG 拓扑收敛、
// 冲突诊断上报、逆拓扑顺序重启编排与依赖就绪后的常驻插件自启调度。
package pluginruntime

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	pluginhost "plume/internal/plugin/host"
	"plume/internal/plugin/host/services"
	"plume/internal/plugin/runtime/agentbridge"
	"plume/internal/plugin/runtime/extproviders"
)

const serviceRestartTimeout = 15 * time.Second

// isUntrustedBuiltinNamespaceSpoof 拦截未经官方保留域授权的外部来源伪造的 plume.* 命名空间，
// 同时放行经 RegisterBuiltinContractPlugin 注册的 OriginBuiltin 契约插件，
// 以及经官方 Ed25519 签名授权（ReservedPlumeAuthorized）接替内置的 OriginMarket plume.* 市场包进入完整运行时协调。
func isUntrustedBuiltinNamespaceSpoof(p pluginhost.PluginEntry) bool {
	if !pluginapi.IsBuiltinNamespace(p.ID) {
		return false
	}
	if p.Origin == pluginhost.OriginBuiltin {
		return false
	}
	return !(p.Origin == pluginhost.OriginMarket && p.ReservedPlumeAuthorized)
}

func isPluginEntryActive(p pluginhost.PluginEntry) bool {
	return !isUntrustedBuiltinNamespaceSpoof(p) && p.Status == pluginhost.StatusEnabled && !p.UserDisabled
}

// hasActiveCatalogDrift 比较宿主最新目录快照的活跃插件集合与 Runtime 已同步的 activePlugins 是否一致。
func (rt *Runtime) hasActiveCatalogDrift() bool {
	if rt == nil || rt.host == nil {
		return false
	}
	cat := rt.host.List()
	expectedActive := make(map[string]struct{}, len(cat.Plugins))
	for _, p := range cat.Plugins {
		if isPluginEntryActive(p) {
			expectedActive[p.ID] = struct{}{}
		}
	}
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	if len(expectedActive) != len(rt.activePlugins) {
		return true
	}
	for id := range expectedActive {
		if _, ok := rt.activePlugins[id]; !ok {
			return true
		}
	}
	return false
}

func (rt *Runtime) syncSubsystems() {
	rt.syncSubsystemsWithDisabled("")
}

type syncDeferredError struct {
	op  string
	err error
}

type syncProviderOp struct {
	pluginID    string
	register    bool
	expectedSrc *extproviders.PluginProviderSource
}

type syncDeferredWork struct {
	stops          []func()
	errors         []syncDeferredError
	ruleCallbacks  []func()
	engineChanged  []string
	providerOps    []syncProviderOp
	providerHubRef *extproviders.ProviderHub
	mcpChanged     func()
}

type syncDispatchPlan struct {
	deferred      syncDeferredWork
	newlyDisabled []PluginDisabledEvent
	onDisabled    func(PluginDisabledEvent)
	onChanged     func()
}

func (rt *Runtime) syncSubsystemsWithDisabled(explicitDisabledID string) {
	if rt == nil || rt.host == nil {
		return
	}
	plan, _, _ := rt.commitSubsystemsState(explicitDisabledID, "")
	rt.dispatchSyncPlan(plan)
}

func (rt *Runtime) commitSubsystemsState(explicitDisabledID, togglePID string) (syncDispatchPlan, uint64, func(string, bool)) {
	if rt == nil || rt.host == nil {
		return syncDispatchPlan{}, 0, nil
	}
	// 串行化全量子系统对账，并在派发任何宿主 RPC、实例停止或外部回调前释放 syncMu，彻底杜绝回调重入自锁。
	rt.syncMu.Lock()
	defer rt.syncMu.Unlock()

	var deferred syncDeferredWork
	cat := rt.host.List()
	servicePlan := rt.reconcileServices(cat, &deferred)
	cat = rt.host.List()

	rt.mu.RLock()
	br := rt.agentBridge
	ha := rt.hookAdapter
	ph := rt.providerHub
	rt.mu.RUnlock()
	deferred.providerHubRef = ph

	seenIDs := make(map[string]struct{}, len(cat.Plugins))
	nextActive := make(map[string]struct{}, len(cat.Plugins))
	for _, p := range cat.Plugins {
		if isUntrustedBuiltinNamespaceSpoof(p) {
			continue
		}
		seenIDs[p.ID] = struct{}{}
		active := isPluginEntryActive(p)
		if active {
			nextActive[p.ID] = struct{}{}
		}
		rt.syncPluginSubsystems(p, active, br, ha, ph, &deferred)
	}
	rt.pruneRemovedSubsystems(seenIDs, br, ha, ph, &deferred)
	rt.pruneRemovedToolLineOwners(seenIDs, &deferred)
	rt.pruneRemovedSkinOwners(seenIDs, &deferred)
	rt.pruneRemovedReplyTransformOwners(seenIDs, &deferred)
	deferred.errors = append(deferred.errors, rt.syncManifestResources(cat)...)

	newlyDisabled, onDisabled, onChanged, toggleSeq, onStateChanged := rt.finishCatalogSyncState(seenIDs, nextActive, explicitDisabledID, togglePID)
	// 先发布启用归属再启动 onStartup 处理器，防止其登记资源时看到旧的停用快照。
	rt.scheduleServiceLifecycle(servicePlan.RestartOrder, len(servicePlan.Ready) > 0)
	rt.catalogVersion.Add(1)
	for _, ev := range newlyDisabled {
		if cb := rt.clearDynamicMCP(ev.PluginID); cb != nil {
			deferred.mcpChanged = cb
		}
	}
	return syncDispatchPlan{
		deferred:      deferred,
		newlyDisabled: newlyDisabled,
		onDisabled:    onDisabled,
		onChanged:     onChanged,
	}, toggleSeq, onStateChanged
}

func (rt *Runtime) dispatchSyncPlan(plan syncDispatchPlan) {
	rt.flushSyncDeferredWork(plan.deferred)
	for _, ev := range plan.newlyDisabled {
		if plan.onDisabled != nil && rt.PluginStateEpoch(ev.PluginID) == ev.StateEpoch && !rt.IsPluginEnabled(ev.PluginID) {
			plan.onDisabled(ev)
		}
	}
	if plan.onChanged != nil {
		plan.onChanged()
	}
}

func (rt *Runtime) flushSyncDeferredWork(deferred syncDeferredWork) {
	for _, stopFn := range deferred.stops {
		if stopFn != nil {
			stopFn()
		}
	}
	if deferred.mcpChanged != nil {
		deferred.mcpChanged()
	}
	for _, item := range deferred.errors {
		rt.reportError(item.op, item.err)
	}
	for _, cb := range deferred.ruleCallbacks {
		if cb != nil {
			cb()
		}
	}
	for _, pid := range deferred.engineChanged {
		rt.notifyProvidersChanged(pid)
	}
	ph := deferred.providerHubRef
	if ph == nil {
		return
	}
	for _, op := range deferred.providerOps {
		if op.register {
			if !rt.isProviderPluginActive(op.pluginID) {
				continue
			}
			src, err := ph.RegisterPlugin(op.pluginID)
			if err != nil {
				rt.reportError("provider register", err)
				continue
			}
			// RegisterPlugin 期间会冷启动插件 RPC，若并发已被停用或撤销供应商声明则按精确指针条件注销。
			if !rt.isProviderPluginActive(op.pluginID) {
				rt.unregisterPluginProviderIfSource(ph, op.pluginID, src)
				continue
			}
			rt.notifyProvidersChanged(op.pluginID)
			continue
		}
		if rt.isProviderPluginActive(op.pluginID) {
			continue
		}
		rt.unregisterPluginProviderIfSource(ph, op.pluginID, op.expectedSrc)
		// 若在注销窗口内插件被并发重新启用，立即补回注册避免新启用源丢失。
		if rt.isProviderPluginActive(op.pluginID) {
			if _, err := ph.RegisterPlugin(op.pluginID); err != nil {
				rt.reportError("provider register", err)
			} else {
				rt.notifyProvidersChanged(op.pluginID)
			}
		}
	}
}

func (rt *Runtime) isProviderPluginActive(pluginID string) bool {
	if !rt.IsPluginEnabled(pluginID) || rt.host == nil {
		return false
	}
	cat := rt.host.List()
	for _, p := range cat.Plugins {
		if p.ID == pluginID {
			return isPluginEntryActive(p) && p.Providers
		}
	}
	return false
}

func (rt *Runtime) syncPluginSubsystems(
	p pluginhost.PluginEntry,
	active bool,
	br *agentbridge.Bridge,
	ha *agentbridge.HookAdapter,
	ph *extproviders.ProviderHub,
	deferred *syncDeferredWork,
) {
	rt.syncPluginBridgeTools(p, active, br)
	if ha != nil {
		if active && len(p.Interceptors) > 0 {
			ha.SyncPluginInterceptors(p.ID, p.Interceptors)
		} else {
			ha.RemovePluginInterceptors(p.ID)
		}
	}
	if rt.cmdHub != nil {
		if active && len(p.Commands) > 0 {
			rt.cmdHub.SyncPluginCommands(p.ID, p.Commands)
		} else {
			rt.cmdHub.RemovePlugin(p.ID)
		}
	}
	if rt.mentionHub != nil {
		if active && hasMentionSlot(p.UISlots) {
			rt.mentionHub.RegisterPlugin(p.ID)
		} else {
			rt.mentionHub.UnregisterPlugin(p.ID)
		}
	}
	if ph != nil {
		if active && p.Providers {
			deferred.providerOps = append(deferred.providerOps, syncProviderOp{pluginID: p.ID, register: true})
		} else if src, registered := ph.Source(p.ID); registered {
			deferred.providerOps = append(deferred.providerOps, syncProviderOp{pluginID: p.ID, register: false, expectedSrc: src})
		}
	}
	if rt.obsHub != nil {
		if active && (p.Observe == pluginapi.StewardObserveAll || p.Observe == pluginapi.StewardObserveOwned) {
			rt.obsHub.Subscribe(p.ID, p.Observe, true)
		} else {
			rt.obsHub.Unsubscribe(p.ID)
		}
	}
	meta := extproviders.EnginePluginMeta{Version: p.Version, ManifestSHA256: p.Generation}
	if changed, err := rt.syncPluginEngine(p.ID, active, p.Runtime, meta, p.Engines); err != nil {
		op := "engine unregister"
		if active && len(p.Engines) > 0 {
			op = "engine register"
		}
		deferred.errors = append(deferred.errors, syncDeferredError{op: op, err: err})
	} else if changed {
		deferred.engineChanged = append(deferred.engineChanged, p.ID)
	}
	rt.syncToolLineRules(p.ID, active, p.UISlots, deferred)
	rt.syncSkinManifests(p.ID, active, p.UISlots, deferred)
	rt.syncReplyTransformRules(p.ID, active, p.UISlots, deferred)
}

func (rt *Runtime) pruneRemovedSubsystems(
	seenIDs map[string]struct{},
	br *agentbridge.Bridge,
	ha *agentbridge.HookAdapter,
	ph *extproviders.ProviderHub,
	deferred *syncDeferredWork,
) {
	rt.mu.RLock()
	var removed []string
	for id := range rt.knownPlugins {
		if _, ok := seenIDs[id]; !ok {
			removed = append(removed, id)
		}
	}
	rt.mu.RUnlock()
	slices.Sort(removed)
	for _, id := range removed {
		rt.prunePluginBridgeTools(id, br)
		if ha != nil {
			ha.RemovePluginInterceptors(id)
		}
		if rt.cmdHub != nil {
			rt.cmdHub.RemovePlugin(id)
		}
		if rt.mentionHub != nil {
			rt.mentionHub.UnregisterPlugin(id)
		}
		if ph != nil {
			if src, registered := ph.Source(id); registered {
				deferred.providerOps = append(deferred.providerOps, syncProviderOp{pluginID: id, register: false, expectedSrc: src})
			}
		}
		if rt.obsHub != nil {
			rt.obsHub.Unsubscribe(id)
		}
		if changed, err := rt.prunePluginEngine(id); err != nil {
			deferred.errors = append(deferred.errors, syncDeferredError{op: "engine unregister", err: err})
		} else if changed {
			deferred.engineChanged = append(deferred.engineChanged, id)
		}
	}
}

func (rt *Runtime) unregisterPluginProviderIfSource(ph *extproviders.ProviderHub, pluginID string, expected *extproviders.PluginProviderSource) {
	if expected == nil {
		return
	}
	removed, err := ph.UnregisterPluginIfSource(pluginID, expected)
	if err != nil {
		rt.reportError("provider unregister", err)
	} else if removed {
		rt.notifyProvidersChanged(pluginID)
	}
}

func (rt *Runtime) finishCatalogSyncState(
	seenIDs map[string]struct{},
	nextActive map[string]struct{},
	explicitDisabledID string,
	togglePID string,
) (newlyDisabled []PluginDisabledEvent, onDisabled func(PluginDisabledEvent), onChanged func(), myToggleSeq uint64, onStateChanged func(string, bool)) {
	cutoffGen := uint64(0)
	if rt.host != nil {
		cutoffGen = rt.host.CurrentInstanceGenSeq()
	}
	rt.mu.Lock()
	mountSeqFn := rt.mountSeqFn
	disabledSet := make(map[string]struct{})
	for id := range rt.activePlugins {
		if _, stillActive := nextActive[id]; !stillActive {
			disabledSet[id] = struct{}{}
		}
	}
	if explicitDisabledID != "" {
		if _, stillActive := nextActive[explicitDisabledID]; !stillActive {
			disabledSet[explicitDisabledID] = struct{}{}
		}
	}
	disabledIDs := make([]string, 0, len(disabledSet))
	for id := range disabledSet {
		disabledIDs = append(disabledIDs, id)
	}
	slices.Sort(disabledIDs)
	if rt.enabledOrder == nil {
		rt.enabledOrder = make(map[string]uint64, len(nextActive))
	}
	if rt.stateEpoch == nil {
		rt.stateEpoch = make(map[string]uint64, len(nextActive)+len(disabledIDs))
	}
	for id := range rt.enabledOrder {
		if _, stillActive := nextActive[id]; !stillActive {
			delete(rt.enabledOrder, id)
		}
	}
	var newlyEnabled []string
	for id := range nextActive {
		if _, wasActive := rt.activePlugins[id]; !wasActive {
			newlyEnabled = append(newlyEnabled, id)
		}
	}
	slices.Sort(newlyEnabled)
	for _, id := range newlyEnabled {
		rt.enableSeq++
		rt.enabledOrder[id] = rt.enableSeq
		rt.stateEpoch[id]++
	}
	var cutoffMountSeq uint64
	if len(disabledIDs) > 0 && mountSeqFn != nil {
		cutoffMountSeq = mountSeqFn()
	}
	newlyDisabled = make([]PluginDisabledEvent, 0, len(disabledIDs))
	for _, id := range disabledIDs {
		rt.stateEpoch[id]++
		newlyDisabled = append(newlyDisabled, PluginDisabledEvent{
			PluginID:          id,
			CutoffMountSeq:    cutoffMountSeq,
			CutoffInstanceGen: cutoffGen,
			StateEpoch:        rt.stateEpoch[id],
		})
	}
	if togglePID != "" {
		if rt.toggleSeq == nil {
			rt.toggleSeq = make(map[string]uint64)
		}
		rt.toggleSeq[togglePID]++
		myToggleSeq = rt.toggleSeq[togglePID]
	}
	rt.activePlugins = nextActive
	rt.knownPlugins = seenIDs
	onDisabled = rt.onPluginDisabled
	onChanged = rt.onCatalogChanged
	onStateChanged = rt.onPluginStateChanged
	rt.mu.Unlock()
	return newlyDisabled, onDisabled, onChanged, myToggleSeq, onStateChanged
}

func hasMentionSlot(slots []pluginapi.UISlotDecl) bool {
	for _, s := range slots {
		if s.Kind == pluginapi.UISlotMentions || strings.EqualFold(strings.TrimSpace(string(s.Kind)), string(pluginapi.UISlotMentions)) {
			return true
		}
	}
	return false
}

func (rt *Runtime) reconcileServices(cat pluginhost.Catalog, deferred *syncDeferredWork) services.TransitionPlan {
	if rt.svcReg == nil || rt.host == nil {
		return services.TransitionPlan{}
	}
	specs := []services.PluginSpec{{
		PluginID: "plume.host", Generation: "1", Enabled: true,
		Provides: []pluginapi.ServiceDecl{
			{Name: "plume.plan", Version: "1"},
			{Name: "plume.mcp", Version: "1"},
		},
	}}
	for _, p := range cat.Plugins {
		if isUntrustedBuiltinNamespaceSpoof(p) {
			continue
		}
		enabled := (p.Status == pluginhost.StatusEnabled || p.DisabledCode == pluginapi.CodeDependencyMissing) && !p.UserDisabled
		gen := strings.TrimSpace(p.Generation)
		if gen == "" {
			gen = strings.TrimSpace(p.Version)
		}
		specs = append(specs, services.PluginSpec{
			PluginID:   p.ID,
			Generation: gen,
			Enabled:    enabled,
			Provides:   externalServiceDecls(p.Provides),
			Inject:     p.Inject,
		})
	}
	plan := rt.svcReg.Reconcile(specs)
	for _, id := range plan.Ready {
		if _, stopFn := rt.host.SetWaitingDepsQuiet(id, false, ""); stopFn != nil && deferred != nil {
			deferred.stops = append(deferred.stops, stopFn)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(plan.WaitingDeps)) {
		missing := plan.WaitingDeps[id]
		if diag, stopFn := rt.host.SetWaitingDepsQuiet(id, true, "missing services: "+strings.Join(missing, ", ")); deferred != nil {
			if stopFn != nil {
				deferred.stops = append(deferred.stops, stopFn)
			}
			if diag != "" {
				deferred.errors = append(deferred.errors, syncDeferredError{
					op:  "host:waiting_deps:" + id,
					err: errors.New(diag),
				})
			}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(plan.CycleErrors)) {
		reason := plan.CycleErrors[id]
		if diag, stopFn := rt.host.SetWaitingDepsQuiet(id, true, reason); deferred != nil {
			if stopFn != nil {
				deferred.stops = append(deferred.stops, stopFn)
			}
			if diag != "" {
				deferred.errors = append(deferred.errors, syncDeferredError{
					op:  "host:waiting_deps:" + id,
					err: errors.New(diag),
				})
			}
		}
	}

	// 同步服务冲突诊断：清除已消除的旧冲突，登记新冲突并延后至 syncMu 锁外统一通过 runtime 错误通道记录。
	prevConflicts := rt.host.ServiceConflicts()
	for svc := range prevConflicts {
		if _, stillConflicted := plan.Conflicts[svc]; !stillConflicted {
			rt.host.SetServiceConflict(svc, "")
		}
	}
	for _, svc := range slices.Sorted(maps.Keys(plan.Conflicts)) {
		diag := strings.TrimSpace(plan.Conflicts[svc])
		if diag == "" {
			continue
		}
		rt.host.SetServiceConflict(svc, diag)
		if prevConflicts[svc] != diag && deferred != nil {
			deferred.errors = append(deferred.errors, syncDeferredError{
				op:  "service-conflict",
				err: errors.New(diag),
			})
		}
	}

	return plan
}

func (rt *Runtime) scheduleServiceLifecycle(restartOrder []string, triggerAutoStart bool) {
	if rt == nil || rt.host == nil || (len(restartOrder) == 0 && !triggerAutoStart) {
		return
	}
	if rt.baseCtx != nil && rt.baseCtx.Err() != nil {
		return
	}
	rt.mu.Lock()
	if len(restartOrder) > 0 {
		if rt.restartPending == nil {
			rt.restartPending = make(map[string]struct{}, len(restartOrder))
		}
		for _, raw := range restartOrder {
			pid := strings.TrimSpace(raw)
			if pid == "" {
				continue
			}
			if _, dup := rt.restartPending[pid]; dup {
				continue
			}
			rt.restartPending[pid] = struct{}{}
			rt.restartQueue = append(rt.restartQueue, pid)
		}
	}
	if triggerAutoStart {
		rt.needAutoStart = true
	}
	shouldStartWorker := !rt.restartRunning && (len(rt.restartQueue) > 0 || rt.needAutoStart)
	if shouldStartWorker {
		rt.restartRunning = true
	}
	rt.mu.Unlock()

	if shouldStartWorker {
		go rt.runServiceLifecycleWorker()
	}
}

func (rt *Runtime) runServiceLifecycleWorker() {
	for {
		rt.mu.Lock()
		if len(rt.restartQueue) > 0 {
			pid := rt.restartQueue[0]
			rt.restartQueue = rt.restartQueue[1:]
			delete(rt.restartPending, pid)
			rt.mu.Unlock()

			parent := rt.workerBaseCtx()
			if parent.Err() != nil {
				rt.clearServiceLifecycleQueue()
				return
			}
			rctx, cancel := context.WithTimeout(parent, serviceRestartTimeout)
			err := rt.host.RestartPlugin(rctx, pid)
			cancel()
			if err != nil {
				var perr *pluginapi.Error
				if !errors.As(err, &perr) || (perr.Code != pluginapi.CodeNotFound && perr.Code != pluginapi.CodeProcessExited) {
					rt.reportError("service-restart:"+pid, err)
				}
			}
			continue
		}
		if rt.needAutoStart {
			rt.needAutoStart = false
			rt.mu.Unlock()
			parent := rt.workerBaseCtx()
			if parent.Err() != nil {
				rt.clearServiceLifecycleQueue()
				return
			}
			rt.host.StartAutoPlugins(parent)
			continue
		}
		rt.restartRunning = false
		rt.mu.Unlock()
		return
	}
}

func (rt *Runtime) workerBaseCtx() context.Context {
	if rt != nil && rt.baseCtx != nil {
		return rt.baseCtx
	}
	return context.Background()
}

func (rt *Runtime) clearServiceLifecycleQueue() {
	rt.mu.Lock()
	rt.restartQueue = nil
	clear(rt.restartPending)
	rt.needAutoStart = false
	rt.restartRunning = false
	rt.mu.Unlock()
}

func externalServiceDecls(decls []pluginapi.ServiceDecl) []pluginapi.ServiceDecl {
	var out []pluginapi.ServiceDecl
	for _, decl := range decls {
		if decl.Name != "plume.plan" && decl.Name != "plume.mcp" {
			out = append(out, decl)
		}
	}
	return out
}
