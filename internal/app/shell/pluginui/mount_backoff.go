// mount_backoff.go 管理原生轻槽位与内置原生视图的按代际挂载去重及失败指数退避冷却，防止限流或启动失败触发零退避重试风暴。
package pluginui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const (
	mountBackoffBase     = 2 * time.Second
	mountBackoffMax      = 30 * time.Second
	mountBackoffMaxShift = 4
)

type nativeSlotMount struct {
	genKey       string
	instanceGen  string
	mountSeq     uint64
	pending      bool
	graceExpired bool
}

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

func clearPluginNativeMountsBeforeLocked(next *managerState, pluginID string, maxMountSeq uint64) (deleted, remaining, metaChanged bool) {
	prefix := externalSlotPrefix + pluginID + ":"
	for k, rec := range next.nativeMounts {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		if rec.mountSeq > maxMountSeq {
			remaining = true
			continue
		}
		delete(next.nativeMounts, k)
		deleted = true
		if clearSurfaceSlotMetaLocked(next, k) {
			metaChanged = true
		}
	}
	return deleted, remaining, metaChanged
}

func (m *Manager) nextMountSeqLocked() uint64 {
	m.st.mountSeq++
	m.mountSeqAtomic.Store(m.st.mountSeq)
	return m.st.mountSeq
}

func (m *Manager) bumpMountSeqLocked(seq uint64) {
	if seq > m.st.mountSeq {
		m.st.mountSeq = seq
		m.mountSeqAtomic.Store(seq)
	}
}

// EnsureNativeSlotMounted 按 (surfaceID, generation) 去重异步触发一次 MountUI，唤醒 onDemand 原生轻槽位插件。
// 失败时记录指数退避冷却（2s → 30s），避免与宿主目录刷新形成零退避重试循环；换代或清理挂载时立即清零冷却。
func (m *Manager) EnsureNativeSlotMounted(pluginID, generation, slotID, surfaceID string, kind pluginapi.UISlotKind) {
	if m == nil || m.st == nil || m.cfg.Runtime == nil || pluginID == "" || surfaceID == "" {
		return
	}
	genKey, shouldMount := firstNonEmptyStr(generation, "gen0"), false
	var mountSeq uint64
	now := m.now()
	m.mu.Lock()
	if !m.st.closed && m.st.nativeMounts[surfaceID].genKey != genKey && m.canAttemptMountLocked(surfaceID, genKey, now) {
		if m.st.nativeMounts == nil {
			m.st.nativeMounts = map[string]nativeSlotMount{}
		}
		mountSeq = m.nextMountSeqLocked()
		m.st.nativeMounts[surfaceID] = nativeSlotMount{genKey: genKey, mountSeq: mountSeq, pending: true}
		shouldMount = true
	}
	m.mu.Unlock()
	if !shouldMount {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(m.lifeCtx, mountRPCTimeout)
		defer cancel()
		_, instGen, err := m.cfg.Runtime.MountUI(ctx, pluginID, pluginapi.UIMountRequest{
			SurfaceID: surfaceID, SlotID: slotID, Kind: kind, MountSeq: mountSeq,
		})
		if err != nil {
			now := m.now()
			changed := false
			m.mu.Lock()
			if m.st.nativeMounts[surfaceID].mountSeq == mountSeq {
				delete(m.st.nativeMounts, surfaceID)
				// 因为生命周期取消不是插件运行失败，所以仅对真实失败登记退避窗口，阻断 DomainPlugins 驱动的即刻重入。
				if m.lifeCtx.Err() == nil && !errors.Is(err, context.Canceled) {
					m.recordMountFailureLocked(pluginID, surfaceID, genKey, now, true)
				}
				m.nativeMountVer.Add(1)
				changed = true
			}
			m.mu.Unlock()
			m.reportError(pluginID, err)
			// 因为挂载失败后配置区须立刻撤除加载骨架并隐藏不可用区块，所以解锁后主动通知视图刷新。
			if changed && m.lifeCtx.Err() == nil {
				m.invalidate()
			}
			return
		}
		cleanGen := strings.TrimSpace(instGen)
		shouldInvalidate := false
		scheduleGrace := false
		m.mu.Lock()
		if cleanGen != "" && isInstanceGenRevokedLocked(m.st, pluginID, cleanGen) {
			if m.st.nativeMounts[surfaceID].mountSeq == mountSeq {
				delete(m.st.nativeMounts, surfaceID)
				m.nativeMountVer.Add(1)
				shouldInvalidate = true
			}
		} else {
			if cur := m.st.nativeMounts[surfaceID]; cur.mountSeq == mountSeq {
				cur.instanceGen = cleanGen
				cur.pending = false
				cur.graceExpired = false
				m.st.nativeMounts[surfaceID] = cur
				scheduleGrace = kind == pluginapi.UISlotNativeSettings
			}
			m.clearMountBackoffLocked(surfaceID)
			shouldInvalidate = true
		}
		m.mu.Unlock()
		if scheduleGrace {
			m.scheduleNativeSlotGrace(surfaceID, mountSeq)
		}
		if shouldInvalidate && m.lifeCtx.Err() == nil {
			m.invalidate()
		}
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

// CurrentMountSeq 无锁返回管理器当前已分配的最新单调 MountSeq，供停用与卸载回调同步采样清理水位。
func (m *Manager) CurrentMountSeq() uint64 {
	if m == nil {
		return 0
	}
	return m.mountSeqAtomic.Load()
}

// NativeSurfaceClearEpoch 返回指定原生表面因实例停止清理而被重置的单调世代号，供已打开原生视图按页精准重挂。
func (m *Manager) NativeSurfaceClearEpoch(surfaceID string) uint64 {
	sid := strings.TrimSpace(surfaceID)
	if m == nil || m.st == nil || sid == "" {
		return 0
	}
	m.mu.RLock()
	epoch := m.st.nativeClearSeq[sid]
	m.mu.RUnlock()
	return epoch
}

// ClearNativeMounts 在插件实例停止或空闲回收后按精确实例代际清理原生槽位、宿主原生视图与隔离 HTML 视图挂载状态。
// stoppedGen > 0 时登记已停代际拦截在途旧代提交，且仅回收归属该已停代际的实例，绝不误伤更新代际实例或 PTY 终端中继。
func (m *Manager) ClearNativeMounts(pluginID string, stoppedGen, activeGen uint64) {
	pid := strings.TrimSpace(pluginID)
	if m == nil || m.st == nil || pid == "" {
		return
	}
	stoppedTag := ""
	if stoppedGen > 0 {
		stoppedTag = fmt.Sprintf("inst:%s:%d", pid, stoppedGen)
	}
	var cancelled []context.CancelFunc
	var removedHTML []*surfaceInstance
	changed := false
	m.mu.Lock()
	if stoppedTag != "" {
		markInstanceGenRevokedLocked(m.st, pid, stoppedTag)
		clearPluginLastPanelMountsLocked(m.st, pid, stoppedTag, UnmountAllMountSeq)
	} else if activeGen == 0 {
		clearPluginLastPanelMountsLocked(m.st, pid, "", UnmountAllMountSeq)
	}
	hasSurvivingNative := false
	for id, inst := range m.st.nativeInstances {
		if inst == nil || inst.pluginID != pid {
			continue
		}
		shouldRemove := false
		if stoppedGen > 0 {
			// 因为新代际可能已抢先发起或提交挂载，所以仅清理明确归属已停代际的实例；在途旧挂载由 commitPendingNativeMount 按已停代际表拦截。
			shouldRemove = inst.mountCommitted && inst.instanceGeneration == stoppedTag
		} else if activeGen == 0 {
			shouldRemove = true
		}
		if !shouldRemove {
			hasSurvivingNative = true
			continue
		}
		if inst.mountCancel != nil {
			cancelled = append(cancelled, inst.mountCancel)
		}
		closeNativeSubscribersLocked(inst)
		inst.pendingEvents = nil
		inst.readyEvents = nil
		delete(m.st.nativeInstances, id)
		if m.st.nativeClearSeq == nil {
			m.st.nativeClearSeq = map[string]uint64{}
		}
		m.st.nativeClearSeq[id]++
		clearSurfaceGesturesLocked(m.st, id)
		clearSurfaceOverlaysLocked(m.st, id)
		changed = true
	}
	for id, inst := range m.st.instances {
		if inst == nil || inst.desc.PluginID != pid {
			continue
		}
		shouldRemove := false
		if stoppedGen > 0 {
			shouldRemove = inst.instanceGeneration == stoppedTag
		} else if activeGen == 0 {
			shouldRemove = true
		}
		if !shouldRemove {
			continue
		}
		if stale := detachSurfaceLocked(m.st, id); stale != nil {
			removedHTML = append(removedHTML, stale)
		}
		clearSurfaceGesturesLocked(m.st, id)
		clearSurfaceOverlaysLocked(m.st, id)
		changed = true
	}
	// 按精确已停代际清理绑定该代际的原生轻槽位去重记录，即使新代际已活跃也不阻塞轻槽位重挂。
	if stoppedTag != "" {
		prefix := externalSlotPrefix + pid + ":"
		nmRemoved := false
		for k, rec := range m.st.nativeMounts {
			if strings.HasPrefix(k, prefix) && rec.instanceGen == stoppedTag {
				delete(m.st.nativeMounts, k)
				nmRemoved = true
			}
		}
		if nmRemoved {
			m.nativeMountVer.Add(1)
			changed = true
		}
	}
	// 仅当不存在更新活跃实例且无残留新代际原生挂载时，才清理目录级去重标记、退避与快照缓存。
	if !hasSurvivingNative && (activeGen == 0 || (stoppedGen > 0 && activeGen == stoppedGen)) {
		if clearPluginNativeMountsLocked(m.st, pid) {
			m.nativeMountVer.Add(1)
			changed = true
		}
		if clearPluginOverlaysLocked(m.st, pid) {
			changed = true
		}
		clearPluginViewCacheLocked(m.st, pid)
	}
	m.mu.Unlock()
	for _, cancel := range cancelled {
		cancel()
	}
	if len(removedHTML) > 0 {
		m.teardownAll(removedHTML, "instance_stopped")
	}
	if changed {
		m.invalidate()
	}
}

func dropRevokedNativeMountLocked(st *managerState, surfaceID string, inst *nativeViewInstance) {
	inst.mountErr = context.Canceled
	inst.pendingEvents = nil
	inst.readyEvents = nil
	closeNativeSubscribersLocked(inst)
	delete(st.nativeInstances, surfaceID)
	if st.nativeClearSeq == nil {
		st.nativeClearSeq = map[string]uint64{}
	}
	st.nativeClearSeq[surfaceID]++
	clearSurfaceGesturesLocked(st, surfaceID)
	clearSurfaceOverlaysLocked(st, surfaceID)
}

func (m *Manager) unmountPluginTracked(pluginID string, maxMountSeq uint64) (clearedAll bool, removedSurfaces map[string]struct{}) {
	if pluginID = strings.TrimSpace(pluginID); m == nil || m.st == nil || pluginID == "" {
		return false, nil
	}
	var removed []*surfaceInstance
	var removedNative []*nativeViewInstance
	var stoppedRelays []*ptyRelay
	clearedAll = true
	metaChanged, nativeMountDeleted := false, false
	removedSurfaces = map[string]struct{}{}
	m.mu.Lock()
	for id, inst := range m.st.instances {
		if inst == nil || inst.desc.PluginID != pluginID {
			continue
		}
		if inst.mountSeq > maxMountSeq {
			clearedAll = false
			continue
		}
		removed = append(removed, detachSurfaceLocked(m.st, id))
		delete(m.st.heights, id)
		clearSurfaceGesturesLocked(m.st, id)
		clearSurfaceOverlaysLocked(m.st, id)
		delete(m.st.lastPanelMounts, id)
		removedSurfaces[id] = struct{}{}
		if clearSurfaceSlotMetaLocked(m.st, id) {
			metaChanged = true
		}
	}
	for id, inst := range m.st.nativeInstances {
		if inst == nil || inst.pluginID != pluginID {
			continue
		}
		if inst.mountSeq > maxMountSeq {
			clearedAll = false
			continue
		}
		closeNativeSubscribersLocked(inst)
		inst.pendingEvents = nil
		inst.readyEvents = nil
		removedNative = append(removedNative, inst)
		delete(m.st.nativeInstances, id)
		clearSurfaceGesturesLocked(m.st, id)
		clearSurfaceOverlaysLocked(m.st, id)
		delete(m.st.lastPanelMounts, id)
		removedSurfaces[id] = struct{}{}
		if clearSurfaceSlotMetaLocked(m.st, id) {
			metaChanged = true
		}
	}
	nmDeleted, nmRemaining, nmMetaChanged := clearPluginNativeMountsBeforeLocked(m.st, pluginID, maxMountSeq)
	if nmDeleted {
		nativeMountDeleted = true
	}
	if nmRemaining {
		clearedAll = false
	}
	if nmMetaChanged {
		metaChanged = true
	}
	clearPluginLastPanelMountsLocked(m.st, pluginID, "", maxMountSeq)
	if clearPluginSlotMetaBeforeLocked(m.st, pluginID, maxMountSeq) {
		metaChanged = true
	}
	if clearedAll {
		stoppedRelays = detachPluginTermRelaysLocked(m.st, pluginID)
		for pg, bind := range m.st.boundPages {
			if bind.pluginID == pluginID {
				delete(m.st.boundPages, pg)
			}
		}
		clearPluginGesturesLocked(m.st, pluginID)
		clearPluginOverlaysLocked(m.st, pluginID)
		clearPluginViewCacheLocked(m.st, pluginID)
		if clearPluginSlotMetaLocked(m.st, pluginID) {
			metaChanged = true
		}
		if clearPluginNativeMountsLocked(m.st, pluginID) {
			nativeMountDeleted = true
		}
	}
	if metaChanged {
		m.slotMetaVer.Add(1)
	}
	if nativeMountDeleted {
		m.nativeMountVer.Add(1)
	}
	m.mu.Unlock()
	for _, rl := range stoppedRelays {
		rl.stop()
	}
	if len(removed) > 0 {
		m.teardownAll(removed, "plugin_disabled")
	}
	if len(removedNative) > 0 {
		m.teardownNativeViewAll(removedNative, "plugin_disabled")
	}
	if len(removed) > 0 || len(removedNative) > 0 || len(stoppedRelays) > 0 {
		m.invalidate()
	}
	return clearedAll, removedSurfaces
}

func shouldReportUnmountErr(reason string, err error) bool {
	if err == nil || reason == "instance_stopped" || reason == "mount_failed" {
		return false
	}
	if reason == "host_closed" {
		var perr *pluginapi.Error
		if errors.As(err, &perr) && perr.Code == pluginapi.CodeProcessExited {
			return false
		}
	}
	return true
}

func (m *Manager) authorizeCallerInstance(pluginID, surfaceID string, caller *mygo.Page) (*surfaceInstance, bool) {
	if m == nil || m.st == nil || caller == nil || pluginID == "" || surfaceID == "" {
		return nil, false
	}
	m.mu.RLock()
	if m.st.closed {
		m.mu.RUnlock()
		return nil, false
	}
	bind, bound := m.st.boundPages[caller]
	if !bound || bind.pluginID != pluginID || bind.surfaceID != surfaceID {
		m.mu.RUnlock()
		return nil, false
	}
	inst := m.st.instances[surfaceID]
	if inst == nil || inst.desc.PluginID != pluginID || inst.page != caller || inst.handle == nil {
		flushing := m.st.flushingPages[caller]
		if flushing == nil || flushing.desc.PluginID != pluginID || flushing.desc.SurfaceID != surfaceID || flushing.handle == nil {
			m.mu.RUnlock()
			return nil, false
		}
		inst = flushing
	}
	handle := inst.handle
	m.mu.RUnlock()
	if handle.IsDestroyed() {
		return nil, false
	}
	return inst, true
}

func (m *Manager) waitAuthorizedInstanceIdentity(
	ctx context.Context, pluginID, surfaceID string, caller *mygo.Page, authInst *surfaceInstance,
) (string, uint64, error) {
	if m == nil || m.st == nil || authInst == nil {
		return "", 0, pluginapi.NewError(pluginapi.CodePermissionDenied, "unauthorized caller page")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if authInst.mountDone != nil {
		select {
		case <-authInst.mountDone:
		case <-ctx.Done():
			return "", 0, ctx.Err()
		}
	}
	m.mu.RLock()
	valid := !m.st.closed && m.st.instances[surfaceID] == authInst &&
		authInst.desc.PluginID == pluginID && authInst.page == caller && authInst.handle != nil
	gen, seq := authInst.instanceGeneration, authInst.mountSeq
	mountErr, handle := authInst.mountErr, authInst.handle
	m.mu.RUnlock()
	if !valid || handle.IsDestroyed() {
		return "", 0, pluginapi.NewError(pluginapi.CodePermissionDenied, "caller surface replaced or unmounted")
	}
	if mountErr != nil {
		return "", 0, mountErr
	}
	if gen == "" || seq == 0 {
		return "", 0, pluginapi.NewError(pluginapi.CodeProcessExited, "plugin surface mount incomplete")
	}
	return gen, seq, nil
}

func (m *Manager) failPendingHTMLMount(surfaceID string, inst *surfaceInstance, mountSeq uint64, err error) {
	if m == nil || m.st == nil || inst == nil {
		return
	}
	var stale *surfaceInstance
	m.mu.Lock()
	inst.mountErr = err
	if !m.st.closed && m.st.instances[surfaceID] == inst && inst.mountSeq == mountSeq {
		stale = detachSurfaceLocked(m.st, surfaceID)
		clearSurfaceGesturesLocked(m.st, surfaceID)
		clearSurfaceOverlaysLocked(m.st, surfaceID)
	}
	m.mu.Unlock()
	m.reportError(inst.desc.PluginID, err)
	if stale != nil {
		m.teardownInstance(stale, "mount_failed")
		m.invalidate()
	}
}

func (m *Manager) verifyPanelCloseIdentity(pluginID, surfaceID, wantGen string, wantSeq uint64, hadActive bool) (instGen string, mountSeq uint64, ok bool) {
	if m == nil || m.st == nil || pluginID == "" || surfaceID == "" {
		return "", 0, false
	}
	curPID, curGen, curSeq, _, active := m.ActiveSurfaceIdentity(surfaceID)
	if active {
		if curPID != pluginID {
			return "", 0, false
		}
		if wantSeq > 0 && curSeq != wantSeq {
			return "", 0, false
		}
		if wantGen != "" && curGen != "" && curGen != wantGen {
			return "", 0, false
		}
		return firstNonEmptyStr(curGen, wantGen), cmp.Or(curSeq, wantSeq), true
	}
	if hadActive {
		return "", 0, false
	}
	activeGen := m.activePluginGeneration(pluginID)
	if wantGen != "" && activeGen != "" && activeGen != wantGen {
		return "", 0, false
	}
	return wantGen, wantSeq, true
}
