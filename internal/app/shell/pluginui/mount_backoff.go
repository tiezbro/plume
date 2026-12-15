// mount_backoff.go 管理原生轻槽位与内置原生视图的按代际挂载去重及失败指数退避冷却，防止限流或启动失败触发零退避重试风暴。
package pluginui

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const (
	mountBackoffBase     = 2 * time.Second
	mountBackoffMax      = 30 * time.Second
	mountBackoffMaxShift = 4
)

type mountRetryState struct {
	pluginID  string
	genKey    string
	failures  int
	nextRetry time.Time
}

func mountBackoffDelay(failures int) time.Duration {
	if failures <= 1 {
		return mountBackoffBase
	}
	shift := min(failures-1, mountBackoffMaxShift)
	delay := mountBackoffBase << shift
	if delay > mountBackoffMax || delay <= 0 {
		return mountBackoffMax
	}
	return delay
}

func (m *Manager) canAttemptMountLocked(surfaceID, genKey string, now time.Time) bool {
	if m == nil || m.st == nil || len(m.st.mountBackoffs) == 0 {
		return true
	}
	rec, ok := m.st.mountBackoffs[surfaceID]
	if !ok || rec.genKey != genKey {
		return true
	}
	return !now.Before(rec.nextRetry)
}

func isMountBusyErr(err error) bool {
	var perr *pluginapi.Error
	return errors.As(err, &perr) && perr.Code == pluginapi.CodeBusy
}

func (m *Manager) recordMountFailureLocked(pluginID, surfaceID, genKey string, now time.Time, immediateBackoff bool) {
	if m == nil || m.st == nil || surfaceID == "" {
		return
	}
	if m.st.mountBackoffs == nil {
		m.st.mountBackoffs = map[string]mountRetryState{}
	}
	prev := m.st.mountBackoffs[surfaceID]
	failures := 1
	if prev.genKey == genKey && prev.failures > 0 {
		failures = prev.failures + 1
	}
	var nextRetry time.Time
	// 原生轻槽位与限流错误首次失败立即进入退避；内置原生视图的非限流瞬态错误保留 1 次即时重试机会，自第 2 次连续失败起退避。
	if immediateBackoff || failures >= 2 {
		delayStep := failures
		if !immediateBackoff {
			delayStep = failures - 1
		}
		nextRetry = now.Add(mountBackoffDelay(delayStep))
	}
	m.st.mountBackoffs[surfaceID] = mountRetryState{
		pluginID:  pluginID,
		genKey:    genKey,
		failures:  failures,
		nextRetry: nextRetry,
	}
}

func (m *Manager) clearMountBackoffLocked(surfaceID string) {
	if m == nil || m.st == nil || len(m.st.mountBackoffs) == 0 {
		return
	}
	delete(m.st.mountBackoffs, surfaceID)
}

func clearPluginNativeMountsLocked(next *managerState, pluginID string) bool {
	deleted := false
	prefix := externalSlotPrefix + pluginID + ":"
	for k := range next.nativeMounts {
		if strings.HasPrefix(k, prefix) {
			delete(next.nativeMounts, k)
			deleted = true
		}
	}
	for k, rec := range next.mountBackoffs {
		if rec.pluginID == pluginID || strings.HasPrefix(k, prefix) {
			delete(next.mountBackoffs, k)
			deleted = true
		}
	}
	return deleted
}

// EnsureNativeSlotMounted 按 (surfaceID, generation) 去重异步触发一次 MountUI，唤醒 onDemand 原生轻槽位插件。
// 失败时记录指数退避冷却（2s → 30s），避免与宿主目录刷新形成零退避重试循环；换代或清理挂载时立即清零冷却。
func (m *Manager) EnsureNativeSlotMounted(pluginID, generation, slotID, surfaceID string, kind pluginapi.UISlotKind) {
	if m == nil || m.st == nil || m.cfg.Runtime == nil || pluginID == "" || surfaceID == "" {
		return
	}
	genKey, shouldMount := firstNonEmptyStr(generation, "gen0"), false
	now := m.now()
	m.mu.Lock()
	if !m.st.closed && m.st.nativeMounts[surfaceID] != genKey && m.canAttemptMountLocked(surfaceID, genKey, now) {
		if m.st.nativeMounts == nil {
			m.st.nativeMounts = map[string]string{}
		}
		m.st.nativeMounts[surfaceID], shouldMount = genKey, true
	}
	m.mu.Unlock()
	if !shouldMount {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(m.lifeCtx, mountRPCTimeout)
		defer cancel()
		if _, _, err := m.cfg.Runtime.MountUI(ctx, pluginID, pluginapi.UIMountRequest{SurfaceID: surfaceID, SlotID: slotID, Kind: kind}); err != nil {
			now := m.now()
			m.mu.Lock()
			if m.st.nativeMounts[surfaceID] == genKey {
				delete(m.st.nativeMounts, surfaceID)
				// 因为生命周期取消不是插件运行失败，所以仅对真实失败登记退避窗口，阻断 DomainPlugins 驱动的即刻重入。
				if m.lifeCtx.Err() == nil && !errors.Is(err, context.Canceled) {
					m.recordMountFailureLocked(pluginID, surfaceID, genKey, now, true)
				}
				m.nativeMountVer.Add(1)
			}
			m.mu.Unlock()
			m.reportError(pluginID, err)
			return
		}
		m.mu.Lock()
		m.clearMountBackoffLocked(surfaceID)
		m.mu.Unlock()
		m.invalidate()
	}()
}

func (m *Manager) failPendingNativeMount(surfaceID string, inst *nativeViewInstance, err error, report bool) {
	if m == nil || m.st == nil || inst == nil {
		return
	}
	cleaned := false
	now := m.now()
	m.mu.Lock()
	inst.mountErr = err
	inst.pendingEvents = nil
	inst.readyEvents = nil
	closeNativeSubscribersLocked(inst)
	if m.st.nativeInstances[surfaceID] == inst {
		delete(m.st.nativeInstances, surfaceID)
		clearSurfaceGesturesLocked(m.st, surfaceID)
		if report && m.lifeCtx.Err() == nil && !errors.Is(err, context.Canceled) {
			m.recordMountFailureLocked(inst.pluginID, surfaceID, inst.generation, now, isMountBusyErr(err))
		}
		cleaned = true
	}
	m.mu.Unlock()
	if report {
		m.reportError(inst.pluginID, err)
	}
	if cleaned {
		m.invalidate()
	}
}
