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

func (rt *Runtime) syncSubsystems() {
	rt.syncSubsystemsWithDisabled("")
}

func (rt *Runtime) syncSubsystemsWithDisabled(explicitDisabledID string) {
	if rt == nil || rt.host == nil {
		return
	}
	cat := rt.host.List()
	servicePlan := rt.reconcileServices(cat)
	cat = rt.host.List()

	rt.mu.RLock()
	br := rt.agentBridge
	ha := rt.hookAdapter
	ph := rt.providerHub
	rt.mu.RUnlock()

	seenIDs := make(map[string]struct{}, len(cat.Plugins))
	nextActive := make(map[string]struct{}, len(cat.Plugins))
	for _, p := range cat.Plugins {
		if isUntrustedBuiltinNamespaceSpoof(p) {
			continue
		}
		seenIDs[p.ID] = struct{}{}
		active := p.Status == pluginhost.StatusEnabled && !p.UserDisabled
		if active {
			nextActive[p.ID] = struct{}{}
		}
		rt.syncPluginSubsystems(p, active, br, ha, ph)
	}
	rt.pruneRemovedSubsystems(seenIDs, br, ha, ph)
	rt.pruneRemovedToolLineOwners(seenIDs)
	rt.pruneRemovedSkinOwners(seenIDs)
	rt.pruneRemovedReplyTransformOwners(seenIDs)
	rt.syncManifestResources(cat)

	newlyDisabled, onDisabled, onChanged := rt.finishCatalogSyncState(seenIDs, nextActive, explicitDisabledID)
	// 先发布启用归属再启动 onStartup 处理器，防止其登记资源时看到旧的停用快照。
	rt.scheduleServiceLifecycle(servicePlan.RestartOrder, len(servicePlan.Ready) > 0)
	rt.catalogVersion.Add(1)
	for _, id := range newlyDisabled {
		rt.clearDynamicMCP(id)
		if onDisabled != nil {
			onDisabled(id)
		}
	}
	if onChanged != nil {
		onChanged()
	}
}

func (rt *Runtime) syncPluginSubsystems(
	p pluginhost.PluginEntry,
	active bool,
	br *agentbridge.Bridge,
	ha *agentbridge.HookAdapter,
	ph *extproviders.ProviderHub,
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
			if _, err := ph.RegisterPlugin(p.ID); err != nil {
				rt.reportError("provider register", err)
			} else {
				rt.notifyProvidersChanged(p.ID)
			}
		} else {
			rt.unregisterPluginProvider(ph, p.ID)
		}
	}
	if rt.obsHub != nil {
		if active && p.Observe == pluginapi.StewardObserveAll {
			rt.obsHub.Subscribe(p.ID, p.Observe, true)
		} else {
			rt.obsHub.Unsubscribe(p.ID)
		}
	}
	meta := extproviders.EnginePluginMetaFromCapabilities(p.Version, p.Generation, p.Capabilities)
	rt.syncPluginEngine(p.ID, active, p.Runtime, meta, p.Engines)
	rt.syncToolLineRules(p.ID, active, p.UISlots)
	rt.syncSkinManifests(p.ID, active, p.UISlots)
	rt.syncReplyTransformRules(p.ID, active, p.UISlots)
}

func (rt *Runtime) pruneRemovedSubsystems(
	seenIDs map[string]struct{},
	br *agentbridge.Bridge,
	ha *agentbridge.HookAdapter,
	ph *extproviders.ProviderHub,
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
			rt.unregisterPluginProvider(ph, id)
		}
		if rt.obsHub != nil {
			rt.obsHub.Unsubscribe(id)
		}
		rt.prunePluginEngine(id)
	}
}

func (rt *Runtime) unregisterPluginProvider(ph *extproviders.ProviderHub, pluginID string) {
	_, wasRegistered := ph.Source(pluginID)
	if err := ph.UnregisterPlugin(pluginID); err != nil {
		rt.reportError("provider unregister", err)
	} else if wasRegistered {
		rt.notifyProvidersChanged(pluginID)
	}
}

func (rt *Runtime) finishCatalogSyncState(
	seenIDs map[string]struct{},
	nextActive map[string]struct{},
	explicitDisabledID string,
) (newlyDisabled []string, onDisabled func(string), onChanged func()) {
	rt.mu.Lock()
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
	for id := range disabledSet {
		newlyDisabled = append(newlyDisabled, id)
	}
	slices.Sort(newlyDisabled)
	if rt.enabledOrder == nil {
		rt.enabledOrder = make(map[string]uint64, len(nextActive))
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
	}
	rt.activePlugins = nextActive
	rt.knownPlugins = seenIDs
	onDisabled = rt.onPluginDisabled
	onChanged = rt.onCatalogChanged
	rt.mu.Unlock()
	return newlyDisabled, onDisabled, onChanged
}

func hasMentionSlot(slots []pluginapi.UISlotDecl) bool {
	for _, s := range slots {
		if s.Kind == pluginapi.UISlotMentions || strings.EqualFold(strings.TrimSpace(string(s.Kind)), string(pluginapi.UISlotMentions)) {
			return true
		}
	}
	return false
}

func (rt *Runtime) reconcileServices(cat pluginhost.Catalog) services.TransitionPlan {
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
		rt.host.SetWaitingDeps(id, false, "")
	}
	for id, missing := range plan.WaitingDeps {
		rt.host.SetWaitingDeps(id, true, "missing services: "+strings.Join(missing, ", "))
	}
	for id, reason := range plan.CycleErrors {
		rt.host.SetWaitingDeps(id, true, reason)
	}

	// 同步服务冲突诊断：清除已消除的旧冲突，登记新冲突并经 runtime 错误通道记录。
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
		if prevConflicts[svc] != diag {
			rt.reportError("service-conflict", errors.New(diag))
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
