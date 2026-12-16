// 外部插件滑动窗口熔断器、半开探针状态机及 externalPlugin 故障记账与退休实例摘除。
package pluginhost

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/plugin/host/transport"
	"plume/internal/plugin/host/trust"
)

// circuitBreaker 跟踪单插件 30s 滑动窗口内基础设施失败次数，满 3 次开路 30s，到期后允许一次半开探针。
type circuitBreaker struct {
	window       time.Duration
	openDuration time.Duration
	threshold    int

	failures     []time.Time
	recordedToks map[string]struct{}
	openUntil    time.Time
	halfOpen     bool
	probeActive  bool
}

func newCircuitBreaker(window, openDur time.Duration, threshold int) circuitBreaker {
	return circuitBreaker{
		window:       window,
		openDuration: openDur,
		threshold:    threshold,
		recordedToks: make(map[string]struct{}),
	}
}

func (cb *circuitBreaker) isOpen(now time.Time) (bool, int) {
	if !cb.openUntil.IsZero() && now.Before(cb.openUntil) {
		rem := cb.openUntil.Sub(now)
		ms := int((rem + time.Millisecond - 1) / time.Millisecond)
		if ms < 1 {
			ms = 1
		}
		return true, ms
	}
	return false, 0
}

// tryAcquireProbe 检查是否允许本次显式调用通过熔断器；若刚到半开窗口则标记探针占位。
func (cb *circuitBreaker) tryAcquireProbe(now time.Time) (isProbe bool, err *pluginapi.Error) {
	if open, retryMs := cb.isOpen(now); open {
		return false, pluginapi.NewRetryableError(pluginapi.CodeCircuitOpen, "plugin circuit breaker is open", retryMs)
	}
	if !cb.openUntil.IsZero() {
		if cb.probeActive {
			return false, pluginapi.NewError(pluginapi.CodeBusy, "plugin half-open probe in progress")
		}
		cb.halfOpen = true
		cb.probeActive = true
		return true, nil
	}
	return false, nil
}

func (cb *circuitBreaker) recordSuccess(wasProbe bool) {
	if wasProbe {
		cb.probeActive = false
		cb.halfOpen = false
		cb.openUntil = time.Time{}
		cb.failures = nil
		cb.recordedToks = make(map[string]struct{})
	}
}

func (cb *circuitBreaker) releaseProbeNeutral(wasProbe bool) {
	if wasProbe {
		cb.probeActive = false
	}
}

// recordInfraFailure 计入一次基础设施失败（同 failureToken 仅计一次），达阈值或半开探针失败则开路 30s。
func (cb *circuitBreaker) recordInfraFailure(now time.Time, token string, wasProbe bool) (opened bool) {
	if token != "" {
		if _, dup := cb.recordedToks[token]; dup {
			if wasProbe {
				cb.probeActive = false
			}
			return false
		}
		if len(cb.recordedToks) > 64 {
			cb.recordedToks = make(map[string]struct{})
		}
		cb.recordedToks[token] = struct{}{}
	}
	if wasProbe || cb.halfOpen {
		cb.probeActive = false
		cb.halfOpen = false
		cb.openUntil = now.Add(cb.openDuration)
		return true
	}
	cutoff := now.Add(-cb.window)
	kept := cb.failures[:0]
	for _, ts := range cb.failures {
		if !ts.Before(cutoff) {
			kept = append(kept, ts)
		}
	}
	kept = append(kept, now)
	cb.failures = kept
	if len(cb.failures) >= cb.threshold {
		cb.openUntil = now.Add(cb.openDuration)
		return true
	}
	return false
}

// --- externalPlugin 状态机与熔断记账（绝不持 L2 取 L1） ---

func (p *externalPlugin) idleFallbackStateLocked() RuntimeState {
	if p.current == nil || p.current.Disabled() {
		return StateQuarantined
	}
	if p.userDisabled {
		return StateDisabledByUser
	}
	if p.waitingDeps {
		return StateWaitingDeps
	}
	return StateDiscovered
}

func (p *externalPlugin) checkCallableLocked() (*trust.DiscoveredPlugin, *pluginapi.Error) {
	cand := p.current
	if cand == nil {
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "plugin unavailable")
	}
	if cand.Disabled() {
		return nil, pluginapi.NewError(cand.DisabledCode, cand.DisabledReason)
	}
	if p.userDisabled {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "plugin is disabled by user")
	}
	if p.waitingDeps {
		msg := p.waitingDepsWhy
		if msg == "" {
			msg = "plugin is waiting for required dependencies"
		}
		return nil, pluginapi.NewError(pluginapi.CodeDependencyMissing, msg)
	}
	if p.state == StateQuarantined {
		if p.lastStartErr != nil {
			return nil, p.lastStartErr
		}
		return nil, pluginapi.NewError(pluginapi.CodeUntrusted, "plugin is quarantined")
	}
	return cand, nil
}

func (p *externalPlugin) acquireBreakerProbe() (bool, *pluginapi.Error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.breaker.tryAcquireProbe(p.host.clock.Now())
}

func (p *externalPlugin) finishStartNeutral(isProbe bool) {
	p.mu.Lock()
	p.breaker.releaseProbeNeutral(isProbe)
	if p.state == StateStarting {
		p.state = p.idleFallbackStateLocked()
	}
	p.mu.Unlock()
}

func (p *externalPlugin) stopCooldownTimerLocked() {
	p.cooldownTimerSeq++
	if p.cooldownTimer != nil {
		p.cooldownTimer.Stop()
		p.cooldownTimer = nil
	}
}

func (p *externalPlugin) openCircuitLocked(now time.Time) {
	rem := p.breaker.openUntil.Sub(now)
	if rem <= 0 {
		// 冷却窗口在本次采样瞬间已过期，严禁进入无定时器的 StateOpenCircuit，直接恢复就绪/空闲回退态。
		p.stopCooldownTimerLocked()
		if p.activeInst != nil {
			p.state = StateReady
		} else {
			p.state = p.idleFallbackStateLocked()
		}
		return
	}
	p.state = StateOpenCircuit
	p.stopCooldownTimerLocked()
	if p.host == nil || p.host.clock == nil || p.host.closed.Load() {
		return
	}
	timerSeq := p.cooldownTimerSeq
	h := p.host
	// 因为熔断期间目录已隐藏该插件工具，所以开路到期后自动刷新目录并触发运行时恢复工具可见性。
	p.cooldownTimer = h.clock.AfterFunc(rem, func() {
		if h.closed.Load() {
			return
		}
		p.mu.Lock()
		if p.cooldownTimerSeq != timerSeq {
			p.mu.Unlock()
			return
		}
		p.cooldownTimer = nil
		open, _ := p.breaker.isOpen(h.clock.Now())
		recovered := !open && p.state == StateOpenCircuit
		if recovered {
			if p.activeInst != nil {
				p.state = StateReady
			} else {
				p.state = p.idleFallbackStateLocked()
			}
			p.lastStartErr = nil
		}
		p.mu.Unlock()
		if recovered {
			h.refreshCatalogAfterStateChange()
		}
	})
}

func (p *externalPlugin) finishStartInfraFailure(isProbe bool, token string) {
	now := p.host.clock.Now()
	p.mu.Lock()
	opened := p.breaker.recordInfraFailure(now, token, isProbe)
	if opened {
		p.openCircuitLocked(now)
	} else if p.state == StateStarting {
		p.state = p.idleFallbackStateLocked()
	}
	p.mu.Unlock()
}

func (p *externalPlugin) finishNeutralProbe(isProbe bool) {
	if !isProbe {
		return
	}
	p.mu.Lock()
	p.breaker.releaseProbeNeutral(true)
	p.mu.Unlock()
}

func (p *externalPlugin) recordCallSuccess(isProbe bool) {
	p.mu.Lock()
	p.breaker.recordSuccess(isProbe)
	if isProbe {
		p.stopCooldownTimerLocked()
	}
	p.mu.Unlock()
}

func (p *externalPlugin) recordCallOutcome(inst *runningInstance, isProbe bool, callErr error, userCancelled, localAborted bool, token string) {
	perr := transport.ToHostPluginErr(callErr, pluginapi.CodeHandlerError)
	if userCancelled {
		p.finishNeutralProbe(isProbe)
		return
	}
	isInfra := false
	switch perr.Code {
	case pluginapi.CodeProcessExited, pluginapi.CodeProtocolError:
		isInfra = true
	case pluginapi.CodeDeadlineExceeded:
		isInfra = localAborted
	}
	if !isInfra {
		p.finishNeutralProbe(isProbe)
		return
	}
	if perr.Code == pluginapi.CodeProcessExited && inst != nil {
		token = inst.instanceFailToken
	}

	now := p.host.clock.Now()
	p.mu.Lock()
	// 因为热重载退役或已摘除的旧实例不再代表当前活跃实例健康度，所以仅当其仍为活跃实例（或无实例阶段失败）时才计入熔断。
	isStaleInst := inst != nil && p.activeInst != inst
	var stateChanged bool
	var retireOnCircuit *runningInstance
	if isStaleInst {
		p.breaker.releaseProbeNeutral(isProbe)
	} else {
		opened := p.breaker.recordInfraFailure(now, token, isProbe)
		if opened && p.state != StateQuarantined && p.state != StateDisabledByUser && p.state != StateWaitingDeps && p.state != StateStopping {
			if p.activeInst != nil {
				// 熔断停用会永久吊销当前实例代际的设备租约，必须同步退役并终止该实例，使冷却恢复后启新代际。
				retireOnCircuit = p.activeInst
				p.activeInst = nil
				p.resetDynamicToolsLocked()
				p.removeRetiredLocked(retireOnCircuit)
				p.clearTurnsForInstanceLocked(retireOnCircuit)
			}
			p.openCircuitLocked(now)
			stateChanged = true
		}
	}
	p.mu.Unlock()
	if retireOnCircuit != nil {
		retireOnCircuit.failRecorded.Store(true)
		go retireOnCircuit.terminate(false, 0)
	} else if perr.Code == pluginapi.CodeProcessExited && inst != nil {
		inst.failRecorded.Store(true)
		go inst.terminate(false, 0)
		p.detachInstance(inst)
	}
	if stateChanged {
		p.host.refreshCatalogAfterStateChange()
	}
}

func (p *externalPlugin) onInstanceFailure(inst *runningInstance, token string, _ bool) {
	now := p.host.clock.Now()
	p.mu.Lock()
	wasActive := p.activeInst == inst
	if wasActive {
		p.activeInst = nil
		p.resetDynamicToolsLocked()
	}
	p.removeRetiredLocked(inst)
	p.clearTurnsForInstanceLocked(inst)
	if !wasActive {
		// 退役旧实例的迟到崩溃仅回收自身记录，绝不污染当前活跃代际的熔断器或状态机。
		p.mu.Unlock()
		return
	}
	opened := p.breaker.recordInfraFailure(now, token, false)
	terminal := p.state == StateQuarantined || p.state == StateDisabledByUser || p.state == StateWaitingDeps || p.state == StateStopping
	if opened && !terminal {
		p.openCircuitLocked(now)
	} else if open, _ := p.breaker.isOpen(now); open && !terminal {
		p.openCircuitLocked(now)
	} else if p.activeInst == nil && !terminal {
		p.state = p.idleFallbackStateLocked()
	}
	p.mu.Unlock()
	p.host.refreshCatalogAfterStateChange()
}

func (p *externalPlugin) detachInstance(inst *runningInstance) {
	p.mu.Lock()
	detachedActive := false
	if p.activeInst == inst {
		detachedActive = true
		p.activeInst = nil
		p.resetDynamicToolsLocked()
		now := p.host.clock.Now()
		if open, _ := p.breaker.isOpen(now); open {
			p.openCircuitLocked(now)
		} else if p.state != StateQuarantined && p.state != StateDisabledByUser && p.state != StateWaitingDeps {
			p.state = p.idleFallbackStateLocked()
		}
	}
	p.removeRetiredLocked(inst)
	p.clearTurnsForInstanceLocked(inst)
	p.mu.Unlock()
	if detachedActive {
		p.host.refreshCatalogAfterStateChange()
	}
}

func (p *externalPlugin) resetDynamicToolsLocked() {
	if !p.hasDynamicTools {
		return
	}
	p.hasDynamicTools = false
	p.dynamicTools = nil
	p.tools, p.toolAliases = toolMapsFromCand(p.current)
}

func (p *externalPlugin) removeRetiredLocked(inst *runningInstance) {
	for i, r := range p.retired {
		if r == inst {
			p.retired = append(p.retired[:i], p.retired[i+1:]...)
			return
		}
	}
}

func (h *Host) handleCallError(
	callerCtx, callCtx context.Context,
	ep *externalPlugin,
	inst *runningInstance,
	isProbe bool,
	callErr error,
	callToken string,
	killOnLocalDeadline bool,
) {
	perr := transport.ToHostPluginErr(callErr, pluginapi.CodeHandlerError)
	userCancelled := errors.Is(callerCtx.Err(), context.Canceled) && perr.Code == pluginapi.CodeCancelled
	localDeadline := errors.Is(callCtx.Err(), context.DeadlineExceeded) ||
		(perr.Code == pluginapi.CodeDeadlineExceeded && (strings.Contains(perr.Message, "idle timeout") || strings.Contains(perr.Message, "maximum duration")))
	localAborted := userCancelled || localDeadline

	ep.recordCallOutcome(inst, isProbe, callErr, userCancelled, localAborted, callToken)
	if killOnLocalDeadline && localDeadline && inst != nil {
		grace := h.cfg.CancelGrace
		if grace <= 0 {
			grace = defaultCancelGrace
		}
		time.AfterFunc(grace, func() {
			inst.crashAndCleanup(false, callToken)
		})
	}
}

func mapContextErr(ctx context.Context) *pluginapi.Error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "request deadline exceeded")
	}
	return pluginapi.NewError(pluginapi.CodeCancelled, "request cancelled")
}

func collectAndClearRunningLocked(ep *externalPlugin, toCancels *[]context.CancelFunc, toStop *[]*runningInstance) {
	if ep.startCancel != nil {
		*toCancels = append(*toCancels, ep.startCancel)
		ep.clearStartingLocked()
	}
	if ep.activeInst != nil {
		*toStop = append(*toStop, ep.activeInst)
		ep.activeInst = nil
	}
	if len(ep.retired) > 0 {
		*toStop = append(*toStop, ep.retired...)
		ep.retired = nil
	}
	clear(ep.turnInst)
}

func (p *externalPlugin) isAutoStartCandidateLocked() bool {
	open, _ := p.breaker.isOpen(p.host.clock.Now())
	return p.current != nil &&
		!p.current.Disabled() &&
		!p.userDisabled &&
		!p.waitingDeps &&
		p.activeInst == nil &&
		p.state != StateReady &&
		p.state != StateStarting &&
		p.state != StateQuarantined &&
		p.state != StateOpenCircuit &&
		!open &&
		p.current.Manifest.Activation.EffectiveMode() == pluginapi.ActivationOnStartup
}

func (h *Host) startAutoPlugin(ctx context.Context, ep *externalPlugin) error {
	if h == nil || ep == nil || h.closed.Load() {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host is closed")
	}
	ep.mu.Lock()
	var candSnap *trust.DiscoveredPlugin
	if ep.current != nil {
		cp := *ep.current
		candSnap = &cp
	}
	ep.mu.Unlock()
	if candSnap == nil {
		return pluginapi.NewError(pluginapi.CodeNotFound, "plugin candidate is unavailable")
	}
	if _, lerr := h.selectLauncherFor(candSnap); lerr != nil {
		return lerr
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if h.lifeCtx != nil && ctx != h.lifeCtx {
		stop := context.AfterFunc(h.lifeCtx, cancel)
		defer stop()
	}
	if err := checkPreAbortedContext(runCtx); err != nil {
		return err
	}
	isProbe, cbErr := ep.acquireBreakerProbe()
	if cbErr != nil {
		return cbErr
	}
	startCtx, cancelStart := context.WithTimeout(runCtx, defaultAutoStartTimeout)
	defer cancelStart()
	_, startErr := ep.ensureReadyInstance(runCtx, startCtx, isProbe)
	if startErr != nil {
		return startErr
	}
	ep.recordCallSuccess(isProbe)
	return nil
}

// PluginHasFeature 查询指定外部插件最近一次（当前代际）hello 握手是否宣告某项特性；尚未握手或已升级换代时 known 返回 false。
func (h *Host) PluginHasFeature(pluginID, feature string) (supported, known bool) {
	if h == nil || strings.TrimSpace(pluginID) == "" || strings.TrimSpace(feature) == "" {
		return false, false
	}
	h.mu.Lock()
	ep := h.externals[strings.TrimSpace(pluginID)]
	h.mu.Unlock()
	if ep == nil {
		return false, false
	}
	ep.mu.Lock()
	defer ep.mu.Unlock()
	if ep.current == nil || ep.helloFeatureGen == "" || ep.helloFeatureGen != ep.current.Generation {
		return false, false
	}
	_, ok := ep.helloFeatures[feature]
	return ok, true
}
