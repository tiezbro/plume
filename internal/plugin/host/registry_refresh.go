// 插件目录扫描刷新、冷启停用态回放、预 staging 校验、热重载目录同步与常驻插件自动预热（Host.Refresh / Host.StartAutoPlugins）。
package pluginhost

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/plugin/host/trust"
)

type preStageResult struct {
	gen string
	img VerifiedImage
	err error
}

// Refresh 重新扫描插件目录并原子更新已验证索引；扫描超过 128 项或目录非法时保留上次良好索引。
// 替换已激活/已暂存插件代际时先在锁外暂存并逐字节核验新候选产物与 UIAssets 的 SHA-256，校验失败保留仍在服务且受信的旧映像，绝不提前撤旧。
// 绝不在扫描锁内阻塞启动外部进程；仅对声明 ActivationOnStartup 的就绪常驻插件在返回前异步受控预热。
func (h *Host) Refresh(_ context.Context) (Catalog, error) {
	if h.closed.Load() {
		return h.List(), pluginapi.NewError(pluginapi.CodeProcessExited, "host is closed")
	}

	discoveredDisk, err := trust.DiscoverPluginRoots(h.cfg.PluginRoots, h.verifier, h.cfg.TrustPolicy, h.cfg.HostAPI, h.cfg.Target)
	if err != nil {
		return h.List(), err
	}

	// 第一阶段（L1 -> L2 只读采集）：找出已激活或已暂存旧映像的外部插件及首次发现的插件 ID，便于在锁外完成 staging 与冷启禁用态判定。
	// 同 ID 的内置契约插件在第二阶段恒优先并跳过磁盘 staging。
	type preCheckItem struct {
		cand *trust.DiscoveredPlugin
	}
	var (
		toPreStage []preCheckItem
		newCandIDs []string
	)
	oldStagedToVerify := make(map[string]VerifiedImage)

	h.mu.RLock()
	if h.closed.Load() {
		cat := h.catalog
		h.mu.RUnlock()
		return cloneCatalog(cat), pluginapi.NewError(pluginapi.CodeProcessExited, "host is closed")
	}
	for _, cand := range discoveredDisk {
		if _, isBuiltin := h.builtinSpecs[cand.ID]; isBuiltin {
			continue
		}
		ep, ok := h.externals[cand.ID]
		if !ok {
			newCandIDs = append(newCandIDs, cand.ID)
			continue
		}
		ep.mu.Lock()
		oldCand := ep.current
		hasLiveOrStaged := ep.activeInst != nil || ep.stagedImage != nil || ep.startingImage != nil
		if ep.stagedImage != nil {
			oldStagedToVerify[cand.ID] = *ep.stagedImage
		} else if ep.startingImage != nil {
			oldStagedToVerify[cand.ID] = *ep.startingImage
		}
		if hasLiveOrStaged && oldCand != nil && !oldCand.Disabled() && !cand.Disabled() && candidateChanged(oldCand, cand) {
			toPreStage = append(toPreStage, preCheckItem{cand: cand})
		}
		ep.mu.Unlock()
	}
	h.mu.RUnlock()

	// 锁外执行冷启动持久化禁用态回放查询、新候选 staging 核验与旧 staging 完整性校验（绝不持锁回调或磁盘散列）。
	var initialDisabled map[string]bool
	if h.cfg.InitialEnabledFn != nil && len(newCandIDs) > 0 {
		initialDisabled = make(map[string]bool, len(newCandIDs))
		for _, id := range newCandIDs {
			if !h.cfg.InitialEnabledFn(id) {
				initialDisabled[id] = true
			}
		}
	}
	preStaged := make(map[string]preStageResult, len(toPreStage))
	for _, item := range toPreStage {
		img, serr := prepareStagedImage(h.cfg.StagingDir, item.cand)
		preStaged[item.cand.ID] = preStageResult{gen: item.cand.Generation, img: img, err: serr}
	}
	oldStagedValid := make(map[string]bool, len(oldStagedToVerify))
	for id, img := range oldStagedToVerify {
		oldStagedValid[id] = verifyStagedImage(img)
	}

	// 第二阶段（L1 -> L2 原子交接）：绝不违反锁序。
	var (
		toStop      []*runningInstance
		toForceKill []*runningInstance
		toCancels   []context.CancelFunc
	)

	h.mu.Lock()
	if h.closed.Load() {
		cat := h.catalog
		h.mu.Unlock()
		return cloneCatalog(cat), pluginapi.NewError(pluginapi.CodeProcessExited, "host is closed")
	}

	// 在持 L1 锁的原子交接阶段实时合并不可变 builtinSpecs，确保并发 RegisterInProcessPlugin 或连续 Refresh 绝不丢失内置契约插件。
	discovered := mergeDiscoveredWithBuiltins(discoveredDisk, h.builtinSpecs)

	seen := make(map[string]struct{}, len(discovered))
	for _, cand := range discovered {
		seen[cand.ID] = struct{}{}

		existing, ok := h.externals[cand.ID]
		if !ok {
			tools, aliases := toolMapsFromCand(cand)
			ep := &externalPlugin{
				id:           cand.ID,
				host:         h,
				userDisabled: initialDisabled[cand.ID],
				current:      cand,
				tools:        tools,
				toolAliases:  aliases,
				events:       eventMap(cand),
				breaker:      newCircuitBreaker(h.cfg.CircuitWindow, h.cfg.CircuitOpenDuration, h.cfg.CircuitThreshold),
			}
			ep.state = ep.idleFallbackStateLocked()
			h.externals[cand.ID] = ep
			continue
		}

		existing.mu.Lock()
		h.reconcileExistingPluginLocked(existing, cand, preStaged, oldStagedValid, &toStop, &toForceKill, &toCancels)
		existing.mu.Unlock()
	}

	// 已从磁盘删除的插件：立即停止接单、撤销在途启动并强杀含 ep.retired 在内的全部存活进程。
	for id, ep := range h.externals {
		if _, stillThere := seen[id]; stillThere {
			continue
		}
		ep.mu.Lock()
		collectAndClearRunningLocked(ep, &toCancels, &toForceKill)
		ep.stagedImage = nil
		ep.mu.Unlock()
		delete(h.externals, id)
		h.uiBatch.InvalidatePlugin(id, "")
	}

	scheduleAutoStart := !h.closed.Load() && h.hasAutoStartCandidatesLocked()
	if scheduleAutoStart {
		h.startWG.Add(1)
	}
	h.rebuildCatalogLocked()
	cat := h.catalog
	h.mu.Unlock()

	h.stopInstances(toCancels, toStop, toForceKill)
	h.reconcileStewardAfterRefresh()
	h.notifyCatalogChanged()
	if scheduleAutoStart {
		go func() {
			defer h.startWG.Done()
			h.StartAutoPlugins(h.lifeCtx)
		}()
	}
	return cloneCatalog(cat), nil
}

func (h *Host) hasAutoStartCandidatesLocked() bool {
	launcherOK := h.launcher.Available()
	for _, ep := range h.externals {
		ep.mu.Lock()
		eligible := ep.isAutoStartCandidateLocked() && (launcherOK || ep.current.Origin == OriginBuiltin)
		ep.mu.Unlock()
		if eligible {
			return true
		}
	}
	return false
}

func candidateChanged(oldCand, cand *trust.DiscoveredPlugin) bool {
	return oldCand.Generation != cand.Generation ||
		oldCand.KeyID != cand.KeyID ||
		oldCand.Unsigned != cand.Unsigned ||
		oldCand.LocalTrusted != cand.LocalTrusted ||
		oldCand.LocalDevMode != cand.LocalDevMode
}

func (h *Host) reconcileExistingPluginLocked(
	existing *externalPlugin,
	cand *trust.DiscoveredPlugin,
	preStaged map[string]preStageResult,
	oldStagedValid map[string]bool,
	toStop *[]*runningInstance,
	toForceKill *[]*runningInstance,
	toCancels *[]context.CancelFunc,
) {
	// 1. 按各代自身签名/本地指纹身份独立重核：已撤销/不再受信的退役、活跃与在途实例必须立即强杀并清理回合映射。
	if len(existing.retired) > 0 {
		keptRetired := existing.retired[:0]
		for _, ri := range existing.retired {
			if !h.isInstanceStillTrustedLocked(existing.id, ri) {
				existing.clearTurnsForInstanceLocked(ri)
				*toForceKill = append(*toForceKill, ri)
			} else {
				keptRetired = append(keptRetired, ri)
			}
		}
		existing.retired = keptRetired
	}
	if existing.startCancel != nil && !existing.isStartingStillTrustedLocked(h) {
		*toCancels = append(*toCancels, existing.startCancel)
		existing.clearStartingLocked()
	}
	if existing.activeInst != nil && !h.isInstanceStillTrustedLocked(existing.id, existing.activeInst) {
		existing.clearTurnsForInstanceLocked(existing.activeInst)
		*toForceKill = append(*toForceKill, existing.activeInst)
		existing.activeInst = nil
		if existing.state == StateReady {
			existing.state = existing.idleFallbackStateLocked()
		}
	}

	oldCand := existing.current
	oldTrustOK := oldCand != nil && !oldCand.Disabled() && h.isCandidateStillTrustedLocked(oldCand)
	if !oldTrustOK {
		existing.stagedImage = nil
	}
	inFlightVerified := oldTrustOK &&
		existing.startCancel != nil &&
		existing.startingImage != nil &&
		existing.startingImage.Generation == oldCand.Generation &&
		existing.isStartingStillTrustedLocked(h)
	oldUsable := oldTrustOK && (existing.activeInst != nil || oldStagedValid[cand.ID] || inFlightVerified)

	// 2. 独立评估磁盘新候选 cand：本地信任内容被改或签名被篡改验签失败时立即隔离并强杀全代际实例。
	if cand.Disabled() {
		localCompromised := oldCand != nil && oldCand.LocalTrusted && oldCand.DirPath == cand.DirPath
		sigTampered := cand.DisabledCode == pluginapi.CodeUntrusted && isSignatureTamperReason(cand.DisabledReason)
		if !oldUsable || localCompromised || sigTampered {
			quarantineExistingLocked(existing, cand, toForceKill, toCancels)
		}
		return
	}

	// 3. 新候选清单与双轨信任均合法。
	if oldCand == nil || oldCand.Disabled() || !oldTrustOK || candidateChanged(oldCand, cand) {
		if cand.Origin == OriginBuiltin {
			// 内置契约插件在进程内运行，不经磁盘 staging。
			existing.stagedImage = nil
		} else if ps, checked := preStaged[cand.ID]; checked && ps.gen == cand.Generation {
			if ps.err != nil {
				if oldUsable {
					// 新候选产物或 UI 资产不完整/摘要不符：保留仍受信的旧版映像与存活 PID，绝不撤旧。
					return
				}
				bad := *cand
				bad.DisabledCode = trust.CodeFromErr(ps.err, pluginapi.CodeUntrusted)
				bad.DisabledReason = ps.err.Error()
				quarantineExistingLocked(existing, &bad, toForceKill, toCancels)
				return
			}
			imgCopy := ps.img
			existing.stagedImage = &imgCopy
		} else if existing.activeInst != nil || existing.stagedImage != nil || existing.startingImage != nil {
			if oldUsable {
				return
			}
			existing.stagedImage = nil
		} else {
			// 从未激活的插件保持懒暂存。
			existing.stagedImage = nil
		}

		// 原子交接新版本：撤销过时代际的在途启动并退休旧实例。
		if existing.startCancel != nil {
			*toCancels = append(*toCancels, existing.startCancel)
			existing.clearStartingLocked()
		}
		if existing.activeInst != nil {
			oldInst := existing.activeInst
			oldInst.mu.Lock()
			oldInst.retired = true
			busy := oldInst.isBusyLocked()
			oldInst.mu.Unlock()
			existing.activeInst = nil
			if !busy {
				*toStop = append(*toStop, oldInst)
			} else {
				existing.retired = append(existing.retired, oldInst)
			}
		}
		existing.current = cand
		existing.lastStartErr = nil
		existing.hasDynamicTools = false
		existing.dynamicTools = nil
		existing.tools, existing.toolAliases = toolMapsFromCand(cand)
		existing.events = eventMap(cand)
		if existing.state == StateQuarantined || existing.state == StateReady {
			existing.state = existing.idleFallbackStateLocked()
		}
		return
	}

	if oldCand.Origin != cand.Origin || oldCand.DirPath != cand.DirPath || !slices.Equal(oldCand.Shadows, cand.Shadows) {
		existing.current = cand
	}
}

func isSignatureTamperReason(reason string) bool {
	return strings.Contains(reason, "Ed25519 signature") ||
		strings.Contains(reason, "manifest.sig") ||
		strings.Contains(reason, "signature file") ||
		strings.Contains(reason, "signature JSON") ||
		strings.Contains(reason, "signature field") ||
		strings.Contains(reason, "signature algorithm")
}

func quarantineExistingLocked(
	existing *externalPlugin,
	cand *trust.DiscoveredPlugin,
	toForceKill *[]*runningInstance,
	toCancels *[]context.CancelFunc,
) {
	collectAndClearRunningLocked(existing, toCancels, toForceKill)
	existing.current = cand
	existing.stagedImage = nil
	existing.hasDynamicTools = false
	existing.dynamicTools = nil
	existing.tools = nil
	existing.toolAliases = nil
	existing.events = nil
	existing.state = StateQuarantined
}

func (h *Host) stopInstances(toCancels []context.CancelFunc, toGraceful, toForceKill []*runningInstance) {
	for _, cancel := range toCancels {
		cancel()
	}
	total := len(toGraceful) + len(toForceKill)
	if total == 0 {
		return
	}
	var stopWG sync.WaitGroup
	stopOne := func(inst *runningInstance, graceful bool) {
		if total == 1 {
			_ = inst.terminate(graceful, h.cfg.ShutdownGrace)
			return
		}
		stopWG.Add(1)
		go func() {
			defer stopWG.Done()
			_ = inst.terminate(graceful, h.cfg.ShutdownGrace)
		}()
	}
	for _, inst := range toGraceful {
		stopOne(inst, true)
	}
	for _, inst := range toForceKill {
		stopOne(inst, false)
	}
	stopWG.Wait()
}

// CurrentLocale 返回宿主当前解析后的界面语言（zh-Hans 或 en），供新启动插件注入 PLUME_LOCALE。
func (h *Host) CurrentLocale() string {
	if h != nil {
		if v, ok := h.locale.Load().(string); ok && v != "" {
			return v
		}
	}
	return pluginapi.LocaleZhHans
}

// SetLocale 更新宿主当前界面语言，并向全部已运行的外部插件单向广播 state.sync(scope="locale")，绝不冷启未运行插件。
func (h *Host) SetLocale(ctx context.Context, locale string) {
	if h == nil || h.closed.Load() {
		return
	}
	norm := pluginapi.NormalizeLocale(locale)
	h.locale.Store(norm)
	raw, err := json.Marshal(struct {
		Locale string `json:"locale"`
	}{Locale: norm})
	if err != nil {
		return
	}
	body := pluginapi.StateSyncBody{Scope: pluginapi.StateScopeLocale, Data: raw}
	h.mu.RLock()
	insts := make([]*runningInstance, 0, len(h.externals))
	for _, ep := range h.externals {
		ep.mu.Lock()
		if ep.state == StateReady && ep.activeInst != nil {
			insts = append(insts, ep.activeInst)
		}
		ep.mu.Unlock()
	}
	h.mu.RUnlock()
	for _, inst := range insts {
		if inst.transport != nil {
			_ = inst.transport.SendStateSync(ctx, body)
		}
	}
}
