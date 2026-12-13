// 存活插件实例的四通道并发信号量、心跳探活、空闲回收、异常退出清理、常驻插件预热与异步事件派发循环。
package pluginhost

import (
	"context"
	"sort"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func clampToolConcurrency(n int) int {
	if n <= 0 {
		return pluginapi.DefaultToolConcurrency
	}
	if n < pluginapi.MinToolConcurrency {
		return pluginapi.MinToolConcurrency
	}
	if n > pluginapi.MaxToolConcurrency {
		return pluginapi.MaxToolConcurrency
	}
	return n
}

// setToolConcurrency 仅在 hello 握手完成、实例发布为 Ready 之前调用以应用协商后的工具并发上限。
func (inst *runningInstance) setToolConcurrency(n int) {
	n = clampToolConcurrency(n)
	inst.toolLimit = n
	inst.toolSem = make(chan struct{}, n)
}

func (inst *runningInstance) tryAcquireTool() bool {
	select {
	case inst.toolSem <- struct{}{}:
		inst.mu.Lock()
		inst.inflightBusiness++
		inst.mu.Unlock()
		return true
	default:
		return false
	}
}

func (inst *runningInstance) releaseTool(touchActivity bool) {
	<-inst.toolSem
	inst.finishBusinessOp(touchActivity)
}

func (inst *runningInstance) acquireChannelSem(ctx context.Context, sem chan struct{}) error {
	select {
	case sem <- struct{}{}:
		inst.mu.Lock()
		inst.inflightBusiness++
		inst.mu.Unlock()
		return nil
	default:
	}
	select {
	case sem <- struct{}{}:
		inst.mu.Lock()
		inst.inflightBusiness++
		inst.mu.Unlock()
		return nil
	case <-inst.stopSupervisor:
		return pluginapi.NewError(pluginapi.CodeProcessExited, "plugin instance is stopping")
	case <-inst.waitDone:
		return pluginapi.NewError(pluginapi.CodeProcessExited, "plugin process exited")
	case <-ctx.Done():
		return mapContextErr(ctx)
	}
}

func (inst *runningInstance) acquireHook(ctx context.Context) error {
	return inst.acquireChannelSem(ctx, inst.hookSem)
}

func (inst *runningInstance) releaseHook(touchActivity bool) {
	<-inst.hookSem
	inst.finishBusinessOp(touchActivity)
}

func (inst *runningInstance) acquireUIEvent(ctx context.Context) error {
	return inst.acquireChannelSem(ctx, inst.uiEventSem)
}

func (inst *runningInstance) releaseUIEvent(touchActivity bool) {
	<-inst.uiEventSem
	inst.finishBusinessOp(touchActivity)
}

func (inst *runningInstance) finishBusinessOp(touchActivity bool) {
	now := inst.host.clock.Now()
	shouldRecycle := false
	inst.mu.Lock()
	if inst.inflightBusiness > 0 {
		inst.inflightBusiness--
	}
	if touchActivity {
		inst.lastBusinessAt = now
	}
	if inst.retired && !inst.stopping && inst.inflightBusiness == 0 {
		shouldRecycle = true
	}
	inst.mu.Unlock()
	if shouldRecycle {
		go inst.gracefulRecycle()
	}
}

func (inst *runningInstance) isBusyLocked() bool {
	return inst.inflightBusiness > 0
}

// beginSurfaceMount 为即将发起的 ui.mount 分配该 surfaceID 的单调递增序号，用于拦截迟到响应覆写卸载态。
func (inst *runningInstance) beginSurfaceMount(surfaceID string) uint64 {
	if surfaceID == "" {
		return 0
	}
	inst.mu.Lock()
	if inst.surfaceSeq == nil {
		inst.surfaceSeq = make(map[string]uint64)
	}
	inst.surfaceSeq[surfaceID]++
	seq := inst.surfaceSeq[surfaceID]
	inst.mu.Unlock()
	return seq
}

// commitSurfaceMount 仅当 surfaceID 仍停留在本次挂载序号 seq 时写入活跃挂载态；若期间已被卸载或新挂载覆盖则跳过并返回 false。
func (inst *runningInstance) commitSurfaceMount(surfaceID string, seq uint64) bool {
	if surfaceID == "" || seq == 0 {
		return false
	}
	var now time.Time
	if inst.host != nil && inst.host.clock != nil {
		now = inst.host.clock.Now()
	}
	inst.mu.Lock()
	defer inst.mu.Unlock()
	if inst.surfaceSeq[surfaceID] != seq {
		return false
	}
	if inst.mountedSurfaces == nil {
		inst.mountedSurfaces = make(map[string]uint64)
	}
	inst.mountedSurfaces[surfaceID] = seq
	if !now.IsZero() {
		inst.lastBusinessAt = now
	}
	return true
}

// markSurfaceUnmounted 推进 surfaceID 的单调序号并清除活跃挂载记录，使更早发出的在途 MountUI 迟到后无法回写。
func (inst *runningInstance) markSurfaceUnmounted(surfaceID string) {
	if surfaceID == "" {
		return
	}
	var now time.Time
	if inst.host != nil && inst.host.clock != nil {
		now = inst.host.clock.Now()
	}
	inst.mu.Lock()
	if inst.surfaceSeq == nil {
		inst.surfaceSeq = make(map[string]uint64)
	}
	inst.surfaceSeq[surfaceID]++
	delete(inst.mountedSurfaces, surfaceID)
	if !now.IsZero() {
		inst.lastBusinessAt = now
	}
	inst.mu.Unlock()
}

func (inst *runningInstance) handleTransportFatal(_ error, protocolFault bool) {
	inst.mu.Lock()
	stopping := inst.stopping
	inst.mu.Unlock()
	if stopping {
		return
	}
	go inst.crashAndCleanup(protocolFault, "")
}

func (inst *runningInstance) handleChildExited() {
	// 子进程已退出时，先有界等待 readStdoutLoop 读完管道并结算精确协议错误码。
	drainTimer := time.NewTimer(200 * time.Millisecond)
	select {
	case <-inst.transport.ReadDone():
	case <-inst.forceKillCh:
	case <-drainTimer.C:
	}
	drainTimer.Stop()

	inst.mu.Lock()
	stopping := inst.stopping
	inst.mu.Unlock()
	if stopping {
		return
	}
	go inst.crashAndCleanup(false, "")
}

func (inst *runningInstance) crashAndCleanup(protocolFault bool, explicitToken string) {
	tok := explicitToken
	if tok == "" {
		tok = inst.instanceFailToken
	}
	_ = inst.terminate(false, 0)
	if inst.failRecorded.CompareAndSwap(false, true) {
		inst.plugin.onInstanceFailure(inst, tok, protocolFault)
	} else {
		inst.plugin.detachInstance(inst)
	}
}

func (inst *runningInstance) superviseLoop() {
	defer close(inst.supervisorDone)
	hbInterval := inst.host.cfg.HeartbeatInterval
	idleTimeout := inst.host.cfg.IdleTimeout
	checkTick := hbInterval
	if idleTimeout < checkTick {
		checkTick = idleTimeout
	}
	if checkTick < 10*time.Millisecond {
		checkTick = 10 * time.Millisecond
	}

	ticker := time.NewTicker(checkTick)
	defer ticker.Stop()

	missedPings := 0
	lastPingAt := inst.host.clock.Now()
	isStartupResident := inst.manifest.Activation.EffectiveMode() == pluginapi.ActivationOnStartup

	for {
		select {
		case <-inst.stopSupervisor:
			return
		case <-inst.waitDone:
			return
		case <-ticker.C:
			now := inst.host.clock.Now()
			inst.mu.Lock()
			stopping := inst.stopping
			busy := inst.isBusyLocked()
			hasUI := len(inst.mountedSurfaces) > 0
			lastBiz := inst.lastBusinessAt
			retired := inst.retired
			inst.mu.Unlock()
			if stopping {
				return
			}

			// 若已被新代取代且无在途业务，优雅回收旧代。
			if retired && !busy {
				inst.gracefulRecycle()
				return
			}

			// onDemand 插件在无在途业务且无活跃挂载 UI 时按空闲超时优雅回收（心跳绝不刷新 lastBusinessAt）。
			if !isStartupResident && !busy && !hasUI && now.Sub(lastBiz) >= idleTimeout {
				inst.gracefulRecycle()
				return
			}

			// 控制通道空闲探活心跳：每 HeartbeatInterval 发一次 ping（HeartbeatTimeout 截止），连续 2 次失联即隔离回收。
			if now.Sub(lastPingAt) >= hbInterval {
				lastPingAt = now
				pctx, cancel := context.WithTimeout(context.Background(), inst.host.cfg.HeartbeatTimeout)
				err := inst.transport.Ping(pctx)
				cancel()
				if err != nil {
					inst.mu.Lock()
					stillStopping := inst.stopping
					inst.mu.Unlock()
					if stillStopping {
						return
					}
					missedPings++
					if missedPings >= 2 {
						inst.crashAndCleanup(false, "")
						return
					}
				} else {
					missedPings = 0
				}
			}
		}
	}
}

func (inst *runningInstance) gracefulRecycle() {
	_ = inst.terminate(true, inst.host.cfg.ShutdownGrace)
	inst.plugin.detachInstance(inst)
}

func (inst *runningInstance) enqueueHook(ev pluginapi.HookEvent) bool {
	select {
	case <-inst.stopSupervisor:
		return false
	default:
	}
	select {
	case inst.hookQueue <- ev:
		return true
	default:
		// 队列满时按有界策略丢弃最旧一条并写入最新事件，调用方计数。
		select {
		case <-inst.hookQueue:
		default:
		}
		select {
		case inst.hookQueue <- ev:
		default:
		}
		return false
	}
}

func (inst *runningInstance) hookDispatchLoop() {
	defer close(inst.hookLoopDone)
	for {
		select {
		case <-inst.stopSupervisor:
			return
		case <-inst.waitDone:
			return
		case ev := <-inst.hookQueue:
			hctx, cancel := context.WithTimeout(context.Background(), time.Duration(defaultHookTimeoutMs)*time.Millisecond)
			if err := inst.acquireUIEvent(hctx); err != nil {
				cancel()
				inst.host.droppedHooks.Add(1)
				continue
			}
			_ = inst.transport.SendHookEvent(hctx, ev)
			cancel()
			inst.releaseUIEvent(true)
		}
	}
}

func (inst *runningInstance) enqueueSessionEvent(ev pluginapi.SessionEventBody) bool {
	select {
	case <-inst.stopSupervisor:
		return false
	default:
	}
	select {
	case inst.sessionEventQueue <- ev:
		return true
	default:
		select {
		case <-inst.sessionEventQueue:
		default:
		}
		select {
		case inst.sessionEventQueue <- ev:
		default:
		}
		return false
	}
}

func (inst *runningInstance) sessionEventDispatchLoop() {
	defer close(inst.sessionLoopDone)
	for {
		select {
		case <-inst.stopSupervisor:
			return
		case <-inst.waitDone:
			return
		case ev := <-inst.sessionEventQueue:
			sctx, cancel := context.WithTimeout(context.Background(), time.Duration(defaultHookTimeoutMs)*time.Millisecond)
			if err := inst.acquireUIEvent(sctx); err != nil {
				cancel()
				inst.host.droppedHooks.Add(1)
				continue
			}
			_ = inst.transport.SendSessionEvent(sctx, ev)
			cancel()
			inst.releaseUIEvent(false)
		}
	}
}

// StartAutoPlugins 按插件 ID 确定性顺序预热拉起所有处于启用态、未等待依赖且声明 ActivationOnStartup 的未运行常驻插件，
// 严格受 MaxRunning 与熔断器约束，单插件失败仅记录诊断而不影响其余插件或阻塞宿主刷新。
func (h *Host) StartAutoPlugins(ctx context.Context) {
	if h == nil || h.closed.Load() || !h.launcher.Available() {
		return
	}
	if ctx == nil {
		ctx = h.lifeCtx
	}
	if ctx == nil {
		ctx = context.Background()
	}

	h.mu.RLock()
	if h.closed.Load() {
		h.mu.RUnlock()
		return
	}
	ids := make([]string, 0, len(h.externals))
	for id, ep := range h.externals {
		ep.mu.Lock()
		eligible := ep.isAutoStartCandidateLocked()
		ep.mu.Unlock()
		if eligible {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	targets := make([]*externalPlugin, 0, len(ids))
	for _, id := range ids {
		if ep := h.externals[id]; ep != nil {
			targets = append(targets, ep)
		}
	}
	h.mu.RUnlock()

	for _, ep := range targets {
		if ctx.Err() != nil || h.closed.Load() {
			return
		}
		if h.countRunningProcesses() >= h.cfg.MaxRunning {
			h.reportDiagnostic("auto_start", ep.id, pluginapi.NewError(pluginapi.CodeBusy, "maximum running plugin processes reached"))
			return
		}
		if err := h.startAutoPlugin(ctx, ep); err != nil {
			h.reportDiagnostic("auto_start", ep.id, err)
		}
	}
}
