// engines_models.go 实现 AgentRegistry 的模型目录查询、磁盘指纹缓存水合、单飞探测与 Force:true 强刷逻辑。
package extproviders

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// ModelsForAgent 返回指定 Agent 的可用模型列表；内置代理与 host_models 引擎返回 nil。
// 优先命中内存缓存，其次校验本地磁盘指纹缓存（零子进程），仅未命中时触发单飞 engine.models 探测。
func (r *AgentRegistry) ModelsForAgent(agentID string) []AgentModel {
	if r == nil {
		return nil
	}
	pid, decl, ok := r.lookupExternalEngineDecl(agentID)
	if !ok || decl.EffectiveModelMode() == pluginapi.EngineModelModeHostModels {
		return nil
	}
	aid := AgentID(pid, decl.ID)
	if !r.isAgentLoaded(aid) {
		_ = r.ensurePluginCatalog(r.baseContext(), pid, aid)
	}
	return r.snapshotAgentModels(pid, decl)
}

// HasPendingModelLoad 报告当前是否仍有尚未完成本代际目录探测且未处于错误终态的外部 own_models 插件。
// 多引擎插件只要已完成本代际全量探测（catalogGen == gen），其未安装 CLI 的 0 模型空槽位不再视作未加载。
func (r *AgentRegistry) HasPendingModelLoad() bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, pid := range r.order {
		plug := r.plugins[pid]
		if plug == nil || !r.pluginNeedsModelLoadLocked(pid, plug.decls) {
			continue
		}
		for _, d := range plug.decls {
			if d.EffectiveModelMode() != pluginapi.EngineModelModeOwnModels {
				continue
			}
			aid := AgentID(pid, d.ID)
			if !r.loadedAgents[aid] && r.statusByAgent[aid].status != AgentStatusError {
				return true
			}
		}
	}
	return false
}

// CachedModelsForAgent 仅从内存或本地磁盘指纹缓存返回指定 Agent 的模型快照，绝不触发插件子进程 RPC。
func (r *AgentRegistry) CachedModelsForAgent(agentID string) []AgentModel {
	if r == nil {
		return nil
	}
	pid, decl, ok := r.lookupExternalEngineDecl(agentID)
	if !ok || decl.EffectiveModelMode() == pluginapi.EngineModelModeHostModels {
		return nil
	}
	aid := AgentID(pid, decl.ID)
	if !r.isAgentLoaded(aid) {
		r.tryHydratePluginFromDisk(pid, aid)
	}
	return r.snapshotAgentModels(pid, decl)
}

// AllEngineModels 并发汇总全部已注册外部 own_models 引擎的可用模型，单插件失败或超时自动隔离。
func (r *AgentRegistry) AllEngineModels() []AgentModel {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	var pending []string
	for _, pid := range r.order {
		if r.pluginNeedsModelLoadLocked(pid, r.plugins[pid].decls) {
			pending = append(pending, pid)
		}
	}
	r.mu.RUnlock()

	if len(pending) > 0 {
		baseCtx := r.baseContext()
		var wg sync.WaitGroup
		for _, pid := range pending {
			wg.Go(func() { _ = r.ensurePluginCatalog(baseCtx, pid, "") })
		}
		wg.Wait()
	}

	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []AgentModel
	seen := make(map[string]struct{})
	for _, pid := range r.order {
		plug := r.plugins[pid]
		for _, decl := range plug.decls {
			if decl.EffectiveModelMode() == pluginapi.EngineModelModeHostModels {
				continue
			}
			aid := AgentID(pid, decl.ID)
			for _, pm := range r.modelsByAgent[aid] {
				key := aid + "\x00" + pm.ModelID
				if _, dup := seen[key]; dup {
					continue
				}
				seen[key] = struct{}{}
				out = append(out, buildAgentModel(pid, decl, pm))
			}
		}
	}
	return out
}

// RefreshAgent 强制跳过内存与磁盘缓存，向插件发送 EngineModelsRequest{EngineID, CWD, Force: true} 重新拉取模型与命令。
// 插件报错时绝不吞错且不写入正缓存，直接将真实错误返回给调用方展示。
func (r *AgentRegistry) RefreshAgent(ctx context.Context, agentID, cwd string) ([]AgentModel, error) {
	if r == nil {
		return nil, pluginapi.NewError(pluginapi.CodeProcessExited, "agent registry unavailable")
	}
	id := strings.TrimSpace(agentID)
	if id == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "agentId is required")
	}
	if id == DefaultHarnessID {
		return nil, nil
	}
	pid, decl, ok := r.lookupExternalEngineDecl(id)
	if !ok {
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "agent not found: "+id)
	}
	callBase, normPID, err := r.prepareCall(ctx, pid)
	if err != nil {
		return nil, err
	}

	r.mu.RLock()
	plug := r.plugins[normPID]
	if plug == nil {
		r.mu.RUnlock()
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "agent not found: "+id)
	}
	decls := slices.Clone(plug.decls)
	meta := plug.meta
	timeout := r.listTimeout
	r.mu.RUnlock()

	cleanCWD, normCWDKey := "", ""
	if strings.TrimSpace(cwd) != "" {
		cleanCWD, normCWDKey = normalizeCWDKey(cwd)
	}
	callCtx, cancel := context.WithTimeout(callBase, timeout)
	defer cancel()
	resp, err := r.invoker.ListEngineModels(callCtx, normPID, pluginapi.EngineModelsRequest{
		EngineID: decl.ID,
		CWD:      cleanCWD,
		Force:    true,
	})
	if err != nil {
		r.recordAgentError(normPID, decl.ID, err)
		return nil, err
	}

	rawByEngine, provByEngine, cmdsByEngine := normalizePluginCatalogResponse(decls, resp)
	fp := r.pluginFingerprint(normPID, meta)
	targetAID := AgentID(normPID, decl.ID)

	r.mu.Lock()
	curPlug := r.plugins[normPID]
	if curPlug == nil || !hasEngineDecl(curPlug.decls, decl.ID) {
		r.mu.Unlock()
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "agent removed during refresh: "+id)
	}
	if models := provByEngine[decl.ID]; len(models) > 0 {
		r.modelsByAgent[targetAID] = models
		r.rawModelsByAgent[targetAID] = rawByEngine[decl.ID]
		r.statusByAgent[targetAID] = agentRuntimeStatus{status: AgentStatusReady}
		r.loadedAgents[targetAID] = true
	} else {
		delete(r.modelsByAgent, targetAID)
		delete(r.rawModelsByAgent, targetAID)
		delete(r.loadedAgents, targetAID)
		r.statusByAgent[targetAID] = agentRuntimeStatus{status: AgentStatusIdle}
	}
	if cleanCWD == "" {
		if cmds := cmdsByEngine[decl.ID]; len(cmds) > 0 {
			r.commandsByAgent[targetAID] = cmds
		} else {
			delete(r.commandsByAgent, targetAID)
		}
	}
	diskModels, diskCmds := r.collectPluginDiskPayloadLocked(normPID, curPlug.decls)
	if len(diskModels) == 0 {
		// 整插件最后一个正缓存槽位也变为空时清零 catalogGen，确保后续查询可穿透重探。
		curPlug.catalogGen = 0
	} else if !r.pluginNeedsModelLoadLocked(normPID, curPlug.decls) {
		curPlug.catalogGen = curPlug.gen
	}
	// 仅在整插件已完成目录探测或全部 own_models 槽位均已加载时写盘，避免冷启动单槽强刷将不完整快照固化到磁盘缓存。
	shouldSaveDisk := len(diskModels) > 0 && !r.pluginNeedsModelLoadLocked(normPID, curPlug.decls)
	cache, store := r.cwdCache, r.diskStore
	result := r.snapshotAgentModelsLocked(normPID, decl)
	r.mu.Unlock()

	if cleanCWD != "" {
		cache.storeEntry(targetAID+"\x00"+normCWDKey, cmdsByEngine[decl.ID])
	} else {
		cache.invalidatePrefixes([]string{targetAID + "\x00"})
	}
	if len(diskModels) == 0 {
		store.DeletePlugin(normPID)
	} else if shouldSaveDisk {
		_ = store.Save(fp, diskModels, diskCmds) // 磁盘缓存写入失败不影响本次内存强刷结果
	}
	r.emit(normPID)
	return result, nil
}

func (r *AgentRegistry) ensurePluginCatalog(ctx context.Context, pluginID, wantAgentID string) error {
	if r.tryHydratePluginFromDisk(pluginID, wantAgentID) {
		return nil
	}
	r.fetchMu.Lock()
	if call, exists := r.inflightFetch[pluginID]; exists {
		r.fetchMu.Unlock()
		<-call.done
		return call.err
	}
	call := &pluginFetchCall{done: make(chan struct{})}
	r.inflightFetch[pluginID] = call
	r.fetchMu.Unlock()

	defer func() {
		r.fetchMu.Lock()
		delete(r.inflightFetch, pluginID)
		r.fetchMu.Unlock()
		close(call.done)
	}()

	// 单飞窗口前再次检查内存/磁盘，防止前一个并发请求刚落盘。
	if (wantAgentID != "" && r.isAgentLoaded(wantAgentID)) || r.tryHydratePluginFromDisk(pluginID, wantAgentID) {
		return nil
	}
	call.err = r.fetchPluginCatalogRPC(ctx, pluginID)
	return call.err
}

func (r *AgentRegistry) tryHydratePluginFromDisk(pluginID, wantAgentID string) bool {
	if r == nil || r.diskStore == nil {
		return false
	}
	storeRev := r.diskStore.revision()
	r.mu.RLock()
	plug := r.plugins[pluginID]
	if plug == nil || len(plug.decls) == 0 {
		r.mu.RUnlock()
		return false
	}
	if wantAgentID != "" && r.isAgentCatalogReadyLocked(wantAgentID) {
		r.mu.RUnlock()
		return true
	}
	if wantAgentID == "" && !r.pluginNeedsModelLoadLocked(pluginID, plug.decls) {
		r.mu.RUnlock()
		return true
	}
	// 同代际且磁盘缓存未发生写操作时直接跳过重复未命中探盘，防止主线程渲染高频触发 stat/读盘。
	if plug.gen > 0 && plug.diskMissGen == plug.gen && plug.diskMissRev == storeRev {
		r.mu.RUnlock()
		return false
	}
	decls := slices.Clone(plug.decls)
	meta := plug.meta
	startGen := plug.gen
	r.mu.RUnlock()

	markDiskMiss := func() {
		r.mu.Lock()
		if cur := r.plugins[pluginID]; cur != nil && cur.gen == startGen && !r.pluginCatalogLoadedLocked(pluginID) {
			cur.diskMissGen = startGen
			cur.diskMissRev = storeRev
		}
		r.mu.Unlock()
	}

	fp := r.pluginFingerprint(pluginID, meta)
	entry, hit := r.diskStore.Load(fp)
	if !hit {
		markDiskMiss()
		return false
	}
	resp := flattenCacheEntryToResponse(entry)
	rawByEngine, provByEngine, cmdsByEngine := normalizePluginCatalogResponse(decls, resp)
	if len(provByEngine) == 0 {
		markDiskMiss()
		return false
	}

	r.mu.Lock()
	cur := r.plugins[pluginID]
	if cur == nil || cur.gen != startGen {
		r.mu.Unlock()
		return false
	}
	r.applyCatalogLocked(pluginID, cur.decls, rawByEngine, provByEngine, cmdsByEngine, true)
	hydrated := !r.pluginNeedsModelLoadLocked(pluginID, cur.decls)
	if wantAgentID != "" {
		hydrated = r.isAgentCatalogReadyLocked(wantAgentID)
	}
	r.mu.Unlock()
	return hydrated
}

func (r *AgentRegistry) fetchPluginCatalogRPC(ctx context.Context, pluginID string) error {
	callBase, pid, err := r.prepareCall(ctx, pluginID)
	if err != nil {
		return err
	}
	r.mu.RLock()
	plug := r.plugins[pid]
	if plug == nil || len(plug.decls) == 0 {
		r.mu.RUnlock()
		return nil
	}
	decls := slices.Clone(plug.decls)
	meta := plug.meta
	startGen := plug.gen
	timeout := r.listTimeout
	r.mu.RUnlock()

	callCtx, cancel := context.WithTimeout(callBase, timeout)
	defer cancel()
	resp, err := r.invoker.ListEngineModels(callCtx, pid, pluginapi.EngineModelsRequest{})
	if err != nil {
		r.recordPluginError(pid, startGen, err)
		return err
	}

	rawByEngine, provByEngine, cmdsByEngine := normalizePluginCatalogResponse(decls, resp)
	// 硬约束：空模型列表绝不写入正缓存（内存不置 loaded、磁盘不写正缓存）。
	if len(provByEngine) == 0 {
		r.mu.Lock()
		if cur := r.plugins[pid]; cur != nil && cur.gen == startGen {
			for _, d := range cur.decls {
				aid := AgentID(pid, d.ID)
				if cmds := cmdsByEngine[d.ID]; len(cmds) > 0 {
					r.commandsByAgent[aid] = cmds
				}
				r.statusByAgent[aid] = agentRuntimeStatus{status: AgentStatusIdle}
			}
		}
		r.mu.Unlock()
		return nil
	}

	fp := r.pluginFingerprint(pid, meta)
	r.mu.Lock()
	cur := r.plugins[pid]
	if cur == nil || cur.gen != startGen {
		r.mu.Unlock()
		return nil
	}
	r.applyCatalogLocked(pid, cur.decls, rawByEngine, provByEngine, cmdsByEngine, false)
	store := r.diskStore
	r.mu.Unlock()

	_ = store.Save(fp, rawByEngine, cmdsByEngine) // 磁盘缓存写入失败不影响已加载的内存态
	return nil
}
