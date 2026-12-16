// 宿主幂等关停回收、插件优雅重启（RestartPlugin）、常驻预热启动、清理错误汇总与运行时状态观测。
package pluginhost

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// Close 拒绝所有新请求，取消全部在途启动，关闭 UI 合批器；
// 所有首次、并发或重复调用均共享等待同一后台全量清理（涵盖活跃实例、在途启动、退役实例及 Refresh 摘表收尾中的实例），
// 仅当全部进程名额归零且清理完成后才返回 nil；调用方 ctx 或 CloseBudget 先耗尽时必须返回错误，绝不提前返回 nil。
func (h *Host) Close(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	waitCtx, cancel := context.WithTimeout(ctx, h.cfg.CloseBudget)
	defer cancel()

	doneCh := h.startCloseOnce()

	select {
	case <-doneCh:
		return h.verifyCloseSettled()
	default:
	}

	select {
	case <-doneCh:
		return h.verifyCloseSettled()
	case <-waitCtx.Done():
		return fmt.Errorf("plugin host close exceeded budget: %w", waitCtx.Err())
	}
}

func (h *Host) verifyCloseSettled() error {
	h.mu.RLock()
	remProcs := h.reservedProcs
	remInsts := len(h.allInsts)
	closeErr := h.closeErr
	h.mu.RUnlock()
	if remProcs != 0 || remInsts != 0 {
		remErr := fmt.Errorf("plugin host close finished with %d outstanding process reservations and %d active instances", remProcs, remInsts)
		if closeErr != nil {
			return errors.Join(closeErr, remErr)
		}
		return remErr
	}
	return closeErr
}

func (h *Host) recordCloseCleanupErr(err error) {
	if err == nil {
		return
	}
	h.mu.Lock()
	h.closeErrs = append(h.closeErrs, err)
	h.mu.Unlock()
}

func (h *Host) startCloseOnce() <-chan struct{} {
	h.mu.Lock()
	if h.closeStarted {
		doneCh := h.closeDone
		h.mu.Unlock()
		return doneCh
	}
	h.closed.Store(true)
	h.closeStarted = true
	doneCh := make(chan struct{})
	h.closeDone = doneCh

	instSet := make(map[*runningInstance]struct{}, len(h.allInsts))
	var startCancels []context.CancelFunc
	for _, ps := range h.pendingStarts {
		startCancels = append(startCancels, ps.cancel)
	}
	for inst := range h.allInsts {
		instSet[inst] = struct{}{}
	}
	for _, ep := range h.externals {
		ep.mu.Lock()
		ep.stopCooldownTimerLocked()
		if ep.startCancel != nil {
			startCancels = append(startCancels, ep.startCancel)
			ep.clearStartingLocked()
		}
		if ep.activeInst != nil {
			instSet[ep.activeInst] = struct{}{}
			ep.activeInst = nil
		}
		for _, ri := range ep.retired {
			instSet[ri] = struct{}{}
		}
		ep.retired = nil
		clear(ep.turnInst)
		ep.state = StateStopping
		ep.mu.Unlock()
	}
	insts := make([]*runningInstance, 0, len(instSet))
	for inst := range instSet {
		insts = append(insts, inst)
	}
	lifeCancel := h.lifeCancel
	h.mu.Unlock()

	if lifeCancel != nil {
		lifeCancel()
	}
	// 在释放 L1 锁 h.mu 之后再清零并派发 Steward 回调，彻底杜绝回调重入 Host 方法引发自锁或 ABBA 死锁。
	if h.steward != nil {
		h.steward.Clear()
	}

	go h.runCloseOnce(doneCh, insts, startCancels)
	return doneCh
}

func (h *Host) runCloseOnce(
	doneCh chan struct{},
	insts []*runningInstance,
	startCancels []context.CancelFunc,
) {
	defer close(doneCh)

	for _, cfn := range startCancels {
		cfn()
	}
	if h.uiBatch != nil {
		h.uiBatch.Close()
	}

	grace := h.cfg.ShutdownGrace
	if half := h.cfg.CloseBudget / 2; half < grace {
		grace = half
	}
	if grace < 0 {
		grace = 0
	}

	seenInsts := make(map[*runningInstance]struct{}, len(insts))
	var wg sync.WaitGroup
	for _, inst := range insts {
		seenInsts[inst] = struct{}{}
		wg.Add(1)
		go func(ri *runningInstance) {
			defer wg.Done()
			var timer *time.Timer
			if grace > 0 {
				timer = time.AfterFunc(grace, func() {
					ri.forceKill()
				})
			} else {
				ri.forceKill()
			}
			_ = ri.terminate(grace > 0, grace)
			if timer != nil {
				timer.Stop()
			}
			ri.reportCloseCleanupErr()
		}(inst)
	}

	wg.Wait()
	h.startWG.Wait()

	// 兜底强杀在途启动尾声新登记的实例，并严格等待全部外部进程名额与全部受管实例（含进程内内置协程）归零。
	for {
		h.mu.Lock()
		remProcs := h.reservedProcs
		zeroProcsCh := h.zeroProcsCh
		remInsts := len(h.allInsts)
		zeroInstsCh := h.zeroInstsCh
		var leftover []*runningInstance
		for inst := range h.allInsts {
			leftover = append(leftover, inst)
		}
		h.mu.Unlock()

		for _, ri := range leftover {
			seenInsts[ri] = struct{}{}
			ri.forceKill()
			_ = ri.terminate(false, 0)
			ri.reportCloseCleanupErr()
		}
		if remProcs == 0 && remInsts == 0 {
			break
		}
		if remProcs > 0 && zeroProcsCh != nil {
			<-zeroProcsCh
		}
		if remInsts > 0 && zeroInstsCh != nil {
			<-zeroInstsCh
		}
	}

	// 在发布 doneCh 前再次汇总所有涉及实例的实际清理错误，确保首次、并发与重复 Close 看到同一共享结果。
	for ri := range seenInsts {
		ri.reportCloseCleanupErr()
	}
	h.mu.Lock()
	h.closeErr = errors.Join(h.closeErrs...)
	h.mu.Unlock()
}

// Stats 返回宿主非敏感观测统计。
func (h *Host) Stats() HostStats {
	return HostStats{
		LaunchAttempts: h.launchAttempts.Load(),
		RunningProcs:   h.countRunningProcesses(),
		DroppedHooks:   h.droppedHooks.Load(),
		DeniedCaps:     h.deniedCaps.Load(),
		DroppedUI:      h.droppedUI.Load(),
		Restarts:       h.totalRestarts.Load(),
	}
}

// RunningPID 返回指定外部插件当前存活子进程的 PID（无运行实例时返回 0, false）。
func (h *Host) RunningPID(pluginID string) (int, bool) {
	h.mu.RLock()
	ep := h.externals[pluginID]
	h.mu.RUnlock()
	if ep == nil {
		return 0, false
	}
	ep.mu.Lock()
	defer ep.mu.Unlock()
	if ep.activeInst == nil {
		return 0, false
	}
	return ep.activeInst.pid, true
}

// InstanceGeneration 返回指定插件当前活跃运行实例的唯一实例代际（无运行实例时返回 "", false）。
func (h *Host) InstanceGeneration(pluginID string) (string, bool) {
	h.mu.RLock()
	ep := h.externals[pluginID]
	h.mu.RUnlock()
	if ep == nil {
		return "", false
	}
	ep.mu.Lock()
	defer ep.mu.Unlock()
	if ep.activeInst == nil {
		return "", false
	}
	return ep.activeInst.instanceGenTag, true
}

// InstanceGen 返回指定插件当前活跃运行实例的单调数值代际（无运行实例时返回 0, false）。
func (h *Host) InstanceGen(pluginID string) (uint64, bool) {
	h.mu.RLock()
	ep := h.externals[pluginID]
	h.mu.RUnlock()
	if ep == nil {
		return 0, false
	}
	ep.mu.Lock()
	defer ep.mu.Unlock()
	if ep.activeInst == nil {
		return 0, false
	}
	return ep.activeInst.instanceGen, true
}

// State 返回指定外部插件当前所处状态机节点。
func (h *Host) State(pluginID string) (RuntimeState, bool) {
	h.mu.RLock()
	ep := h.externals[pluginID]
	h.mu.RUnlock()
	if ep == nil {
		return "", false
	}
	ep.mu.Lock()
	defer ep.mu.Unlock()
	if ep.state == StateDisabledByUser || ep.state == StateWaitingDeps || ep.state == StateQuarantined || ep.state == StateStopping {
		return ep.state, true
	}
	if open, _ := ep.breaker.isOpen(h.clock.Now()); open {
		return StateOpenCircuit, true
	}
	return ep.state, true
}

// StagedUIAssets 返回指定插件私有不可变 staging 下的前端 ui/ 目录、安装代际与经核验的资产列表。
// 若插件已启用且声明了 uiAssets 但尚未暂存，将在锁外按需完成逐字节校验与 staging 后缓存返回。
func (h *Host) StagedUIAssets(pluginID string) (dir string, generation string, assets []pluginapi.AssetDigest, ok bool) {
	if h == nil || h.closed.Load() || pluginID == "" {
		return "", "", nil, false
	}
	h.mu.RLock()
	ep := h.externals[pluginID]
	h.mu.RUnlock()
	if ep == nil {
		return "", "", nil, false
	}

	ep.mu.Lock()
	cand := ep.current
	if cand == nil || cand.Disabled() || cand.Origin == OriginBuiltin || ep.userDisabled || ep.waitingDeps || len(cand.Manifest.UIAssets) == 0 {
		ep.mu.Unlock()
		return "", "", nil, false
	}
	if ep.stagedImage != nil && ep.stagedImage.Generation == cand.Generation && ep.stagedImage.StagedUIDir != "" {
		img := *ep.stagedImage
		ep.mu.Unlock()
		return img.StagedUIDir, img.Generation, cloneAssetDigests(img.UIAssets), true
	}
	snap := *cand
	ep.mu.Unlock()

	if h.cfg.StagingDir == "" {
		return "", "", nil, false
	}
	img, err := prepareStagedImage(h.cfg.StagingDir, &snap)
	if err != nil || img.StagedUIDir == "" {
		return "", "", nil, false
	}

	h.mu.Lock()
	ep.mu.Lock()
	stillValid := !h.closed.Load() &&
		h.externals[pluginID] == ep &&
		ep.current != nil &&
		!ep.current.Disabled() &&
		!ep.userDisabled &&
		!ep.waitingDeps &&
		ep.current.Generation == snap.Generation &&
		h.isCandidateStillTrustedLocked(&snap)
	if stillValid {
		cp := img
		ep.stagedImage = &cp
	}
	ep.mu.Unlock()
	if stillValid {
		h.rebuildCatalogLocked()
	}
	h.mu.Unlock()
	if !stillValid {
		return "", "", nil, false
	}
	return img.StagedUIDir, img.Generation, cloneAssetDigests(img.UIAssets), true
}

func (h *Host) countRunningProcesses() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.reservedProcs
}

// RestartPlugin 优雅停止目标插件当前运行中的旧实例（若正在运行）；
// 若该插件处于启用态、未等待依赖且声明 ActivationOnStartup，则在旧实例回收完毕后立即按需重新拉起，否则待下次调用懒启动。
func (h *Host) RestartPlugin(ctx context.Context, pluginID string) error {
	if h == nil || h.closed.Load() {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host is closed")
	}
	id := strings.TrimSpace(pluginID)
	if id == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "plugin id is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := checkPreAbortedContext(ctx); err != nil {
		return err
	}

	var (
		toCancels       []context.CancelFunc
		toStop          []*runningInstance
		ep              *externalPlugin
		shouldAutoStart bool
	)

	h.mu.Lock()
	if h.closed.Load() {
		h.mu.Unlock()
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host is closed")
	}
	ep = h.externals[id]
	if ep == nil {
		h.mu.Unlock()
		return pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("plugin %q not found", id))
	}
	ep.mu.Lock()
	ep.lastStartErr = nil
	collectAndClearRunningLocked(ep, &toCancels, &toStop)
	ep.resetDynamicToolsLocked()
	if ep.state == StateReady || ep.state == StateStarting || ep.state == StateStopping {
		ep.state = ep.idleFallbackStateLocked()
	}
	shouldAutoStart = ep.isAutoStartCandidateLocked() && h.launcherAvailableFor(ep.current)
	ep.mu.Unlock()
	h.rebuildCatalogLocked()
	h.mu.Unlock()

	h.stopInstances(toCancels, toStop, nil)
	h.notifyCatalogChanged()
	if !shouldAutoStart {
		return nil
	}
	return h.startAutoPlugin(ctx, ep)
}
