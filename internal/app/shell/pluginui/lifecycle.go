// lifecycle.go 管理隔离 HTML 插件 WebView 的安全挂载、单窗卡片上限（4）与全局面板上限（6）LRU 回收、
// 视口滚出卸载、活跃实例查询，以及插件停用/退出时的全量销毁与 UnmountUI 通知。
package pluginui

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// EnsureMounted 按隔离沙箱配置（Untrusted + EphemeralSession + DevToolsDisabled）挂载或复用插件 HTML 视图；
// 严格执行「先绑定 CallerPage → 执行硬上限 LRU 回收 → 加载 SurfaceURL → 异步通知 Runtime.MountUI」顺序。
func (m *Manager) EnsureMounted(win *mygo.Window, desc SurfaceDescriptor) (*surfaceInstance, error) {
	if m == nil || m.st == nil {
		return nil, ErrManagerClosed
	}
	norm, err := normalizeDescriptor(desc)
	if err != nil {
		return nil, err
	}
	if norm.Popout {
		win = nil // 副窗视图绝不误用主窗句柄创建。
	}
	var reused, staleOld *surfaceInstance
	var contextUpdated bool
	for {
		m.mu.RLock()
		if m.st.closed {
			m.mu.RUnlock()
			return nil, ErrManagerClosed
		}
		existing := m.st.instances[norm.SurfaceID]
		var existingHandle WebViewHandle
		if existing != nil {
			existingHandle = existing.handle
		}
		m.mu.RUnlock()
		if existing == nil {
			break
		}
		// 因为严禁持锁调用 WebView 句柄方法，所以在锁外探测 IsDestroyed，再拿写锁按对象指针校验复用或摘除。
		destroyed := existingHandle == nil || existingHandle.IsDestroyed()
		m.mu.Lock()
		if m.st.closed {
			m.mu.Unlock()
			return nil, ErrManagerClosed
		}
		cur := m.st.instances[norm.SurfaceID]
		if cur != existing {
			m.mu.Unlock()
			continue
		}
		reused, staleOld, contextUpdated = tryReuseMountedLocked(m.st, cur, destroyed, win, norm)
		m.mu.Unlock()
		break
	}
	if staleOld != nil {
		m.teardownInstance(staleOld, "replaced")
	}
	if reused != nil {
		if contextUpdated && len(norm.InitialContext) > 0 {
			var parsed any
			if json.Unmarshal(norm.InitialContext, &parsed) == nil {
				m.DispatchHTMLEvent(norm.PluginID, norm.SurfaceID, "context", parsed)
			}
		}
		return reused, nil
	}

	handle, err := m.createIsolatedWebView(win, norm)
	if err != nil {
		return nil, err
	}
	if handle == nil {
		return nil, ErrWebViewUnavailable
	}
	// 因为严禁持锁调用 handle.Page()，所以先在锁外提取页面句柄并派生实例级挂载上下文。
	pg := handle.Page()
	baseCtx := m.lifeCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	mountCtx, mountCancel := context.WithCancel(baseCtx)

	var mounted *surfaceInstance
	var evicted []*surfaceInstance
	m.mu.Lock()
	if m.st.closed {
		m.mu.Unlock()
		mountCancel()
		handle.Destroy()
		return nil, ErrManagerClosed
	}
	if prev := detachSurfaceLocked(m.st, norm.SurfaceID); prev != nil {
		evicted = append(evicted, prev)
	}
	m.st.seq++
	m.st.mountSeq++
	mountSeq := m.st.mountSeq
	height := m.st.heights[norm.SurfaceID]
	if height <= 0 && norm.PreferredHeight > 0 {
		height = clampSurfaceHeight(norm.PreferredHeight)
	}
	var mountDone chan struct{}
	if m.cfg.Runtime != nil {
		mountDone = make(chan struct{})
	}
	inst := &surfaceInstance{
		desc: norm, win: win, handle: handle, page: pg, mountCancel: mountCancel, mountDone: mountDone,
		mountSeq: mountSeq, visible: true, height: height, lastUsedSeq: m.st.seq,
	}
	m.st.instances[norm.SurfaceID] = inst
	if pg != nil {
		m.st.boundPages[pg] = pageBinding{pluginID: norm.PluginID, surfaceID: norm.SurfaceID}
	}
	evicted = append(evicted, collectLRUEvictions(m.st, norm.SurfaceID, norm.Slot, win, norm.WindowID)...)
	snap := *inst
	mounted = &snap
	m.mu.Unlock()

	m.teardownAll(evicted, "lru_evicted")
	m.attachSurfaceReadyGuard(mountCtx, handle.WebView(), norm.SurfaceID, mountSeq)
	if lErr := handle.LoadURL(SurfaceURL(norm.PluginID, norm.SurfaceID, norm.Entry)); lErr != nil {
		mountCancel()
		m.rollbackMounted(norm.SurfaceID, handle, lErr)
		m.reportError(norm.PluginID, lErr)
		return nil, lErr
	}
	m.notifyMountAsync(mountCtx, inst)
	return mounted, nil
}

// MarkCardVisible 更新对话流卡片的视口可见性；可见时刷新 LRU 序号，滚出视口时立即卸载释放 WebView。
func (m *Manager) MarkCardVisible(surfaceID string, visible bool) {
	if surfaceID = strings.TrimSpace(surfaceID); m == nil || m.st == nil || surfaceID == "" {
		return
	}
	var removed *surfaceInstance
	m.mu.Lock()
	if inst := m.st.instances[surfaceID]; inst != nil && isCardSlot(inst.desc.Slot) {
		if visible {
			m.st.seq++
			inst.visible, inst.lastUsedSeq = true, m.st.seq
		} else {
			removed = detachSurfaceLocked(m.st, surfaceID)
			clearSurfaceGesturesLocked(m.st, surfaceID)
		}
	}
	m.mu.Unlock()
	if removed != nil {
		m.teardownInstance(removed, "out_of_viewport")
		m.invalidate()
	}
}

// UnmountSurface 主动卸载单个已挂载视图并清理页面绑定、一次性手势令牌、动态元数据与后端挂载态。
func (m *Manager) UnmountSurface(surfaceID, reason string) {
	if surfaceID = strings.TrimSpace(surfaceID); m == nil || m.st == nil || surfaceID == "" {
		return
	}
	m.mu.Lock()
	removed := detachSurfaceLocked(m.st, surfaceID)
	if removed != nil {
		clearSurfaceGesturesLocked(m.st, surfaceID)
		clearSurfaceOverlaysLocked(m.st, surfaceID)
		if clearSurfaceSlotMetaLocked(m.st, surfaceID) {
			m.slotMetaVer.Add(1)
		}
	}
	m.mu.Unlock()
	if removed != nil {
		m.teardownInstance(removed, firstNonEmptyStr(reason, "unmounted"))
		m.invalidate()
		return
	}
	if seq := m.NativeViewMountSeq(surfaceID); seq > 0 {
		m.UnmountNativeView(surfaceID, seq, reason)
	}
}

// UnmountMatching 按断言批量主动卸载匹配的已挂载视图，用于审批结算或预览切页时立即回收 WebView 配额。
func (m *Manager) UnmountMatching(pred func(SurfaceDescriptor) bool, reason string) int {
	if m == nil || m.st == nil || pred == nil {
		return 0
	}
	type candidate struct {
		id   string
		inst *surfaceInstance
		desc SurfaceDescriptor
	}
	// 因为 pred 是外部回调，所以先在读锁内采集描述快照，锁外执行 pred，再拿写锁按对象指针校验摘除。
	m.mu.RLock()
	candidates := make([]candidate, 0, len(m.st.instances))
	for id, inst := range m.st.instances {
		if inst != nil {
			candidates = append(candidates, candidate{id: id, inst: inst, desc: inst.desc})
		}
	}
	m.mu.RUnlock()

	var matched []candidate
	for _, c := range candidates {
		if pred(c.desc) {
			matched = append(matched, c)
		}
	}
	if len(matched) == 0 {
		return 0
	}

	var removed []*surfaceInstance
	metaChanged := false
	m.mu.Lock()
	for _, c := range matched {
		if cur := m.st.instances[c.id]; cur == c.inst {
			removed = append(removed, detachSurfaceLocked(m.st, c.id))
			clearSurfaceGesturesLocked(m.st, c.id)
			clearSurfaceOverlaysLocked(m.st, c.id)
			if clearSurfaceSlotMetaLocked(m.st, c.id) {
				metaChanged = true
			}
		}
	}
	if metaChanged {
		m.slotMetaVer.Add(1)
	}
	m.mu.Unlock()
	if len(removed) > 0 {
		m.teardownAll(removed, firstNonEmptyStr(reason, "unmounted"))
		m.invalidate()
	}
	return len(removed)
}

// UnmountPlugin 在插件停用或卸载时立即销毁其全部关联 WebView 与宿主原生视图、解绑页面、清零手势与元数据并通知后端 UnmountUI。
func (m *Manager) UnmountPlugin(pluginID string) {
	if pluginID = strings.TrimSpace(pluginID); m == nil || m.st == nil || pluginID == "" {
		return
	}
	var removed []*surfaceInstance
	var removedNative []*nativeViewInstance
	var stoppedRelays []*ptyRelay
	m.mu.Lock()
	for id, inst := range m.st.instances {
		if inst != nil && inst.desc.PluginID == pluginID {
			removed = append(removed, detachSurfaceLocked(m.st, id))
			delete(m.st.heights, id)
			clearSurfaceGesturesLocked(m.st, id)
		}
	}
	for id, inst := range m.st.nativeInstances {
		if inst != nil && inst.pluginID == pluginID {
			closeNativeSubscribersLocked(inst)
			inst.pendingEvents = nil
			inst.readyEvents = nil
			removedNative = append(removedNative, inst)
			delete(m.st.nativeInstances, id)
			clearSurfaceGesturesLocked(m.st, id)
		}
	}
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
		m.slotMetaVer.Add(1)
	}
	if clearPluginNativeMountsLocked(m.st, pluginID) {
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
}

// Close 在应用退出时停止后台挂载通知、按身份解绑全局协议接收者，并立即销毁全部活跃插件 WebView、宿主原生视图、页面绑定、手势令牌与元数据。
func (m *Manager) Close() {
	if m == nil {
		return
	}
	// 仅当全局 BridgeReceiver 仍指向当前管理器时才清空，避免旧实例 Close 误清已接管的新实例。
	ClearBridgeReceiver(m)
	if m.lifeCancel != nil {
		m.lifeCancel()
	}
	m.uiNotif.Clear()
	var removed []*surfaceInstance
	var removedNative []*nativeViewInstance
	var stoppedRelays []*ptyRelay
	if m.st != nil {
		m.mu.Lock()
		if !m.st.closed || len(m.st.instances) > 0 || len(m.st.boundPages) > 0 || len(m.st.nativeInstances) > 0 || len(m.st.termRelays) > 0 {
			m.st.closed = true
			for _, inst := range m.st.instances {
				if inst != nil {
					removed = append(removed, inst)
				}
			}
			for _, inst := range m.st.nativeInstances {
				if inst != nil {
					closeNativeSubscribersLocked(inst)
					inst.pendingEvents = nil
					inst.readyEvents = nil
					removedNative = append(removedNative, inst)
				}
			}
			stoppedRelays = detachAllTermRelaysLocked(m.st)
			if len(m.st.slotMeta) > 0 {
				m.slotMetaVer.Add(1)
			}
			if len(m.st.nativeMounts) > 0 {
				m.nativeMountVer.Add(1)
			}
			m.st.instances, m.st.boundPages = map[string]*surfaceInstance{}, map[*mygo.Page]pageBinding{}
			m.st.heights, m.st.slotMeta, m.st.nativeMounts = map[string]float32{}, map[string]SlotMeta{}, map[string]string{}
			m.st.gestures, m.st.gestureRates = map[string]gestureRecord{}, map[string][]time.Time{}
			clear(m.st.mountBackoffs)
			m.st.nativeInstances = map[string]*nativeViewInstance{}
			m.st.surfaceOverlays, m.st.surfaceOverlayGuards = map[string]surfaceOverlayState{}, map[string][]surfaceOverlayGuard{}
			clear(m.st.viewCache)
		}
		m.mu.Unlock()
	}
	for _, rl := range stoppedRelays {
		rl.stop()
	}
	m.teardownAll(removed, "host_closed")
	m.teardownNativeViewAll(removedNative, "host_closed")
}

// Instance 查询指定 surfaceID 当前活跃的实例快照。
func (m *Manager) Instance(surfaceID string) (*surfaceInstance, bool) {
	if m == nil || m.st == nil {
		return nil, false
	}
	id := strings.TrimSpace(surfaceID)
	m.mu.RLock()
	inst := m.st.instances[id]
	if inst == nil || inst.handle == nil {
		m.mu.RUnlock()
		return nil, false
	}
	snap := *inst
	m.mu.RUnlock()
	if snap.handle.IsDestroyed() {
		return nil, false
	}
	return &snap, true
}

// ActiveSurfaceIdentity 返回指定表面当前活跃挂载（HTML 或宿主原生实例）的身份快照。
func (m *Manager) ActiveSurfaceIdentity(surfaceID string) (pluginID, instanceGeneration string, mountSeq uint64, isNative, ok bool) {
	sid := strings.TrimSpace(surfaceID)
	if m == nil || m.st == nil || sid == "" {
		return "", "", 0, false, false
	}
	m.mu.RLock()
	if !m.st.closed {
		if inst := m.st.instances[sid]; inst != nil && inst.handle != nil {
			h := inst.handle
			pid, gen, seq := inst.desc.PluginID, inst.instanceGeneration, inst.mountSeq
			m.mu.RUnlock()
			if h.IsDestroyed() {
				return "", "", 0, false, false
			}
			return pid, gen, seq, false, true
		}
		if inst := m.st.nativeInstances[sid]; inst != nil {
			pid, gen, seq := inst.pluginID, inst.instanceGeneration, inst.mountSeq
			m.mu.RUnlock()
			return pid, gen, seq, true, true
		}
	}
	m.mu.RUnlock()
	return "", "", 0, false, false
}

// WaitSurfaceIdentity 等待目标表面（HTML 或宿主原生实例）在途挂载提交完成并返回其真实 (instanceGeneration, mountSeq)。
func (m *Manager) WaitSurfaceIdentity(ctx context.Context, pluginID, surfaceID string) (instanceGeneration string, mountSeq uint64, isNative bool, err error) {
	pid, sid := strings.TrimSpace(pluginID), strings.TrimSpace(surfaceID)
	if m == nil || m.st == nil || sid == "" {
		return "", 0, false, pluginapi.NewError(pluginapi.CodeNotFound, "surface not mounted")
	}
	if ctx == nil {
		ctx = m.lifeCtx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		m.mu.RLock()
		if m.st.closed {
			m.mu.RUnlock()
			return "", 0, false, ErrManagerClosed
		}
		if inst := m.st.instances[sid]; inst != nil && (pid == "" || inst.desc.PluginID == pid) {
			done := inst.mountDone
			gen, seq, mountErr := inst.instanceGeneration, inst.mountSeq, inst.mountErr
			m.mu.RUnlock()
			if done == nil {
				if mountErr != nil {
					return "", 0, false, mountErr
				}
				if gen == "" {
					return "", 0, false, pluginapi.NewError(pluginapi.CodeNotFound, "surface mount identity unavailable")
				}
				return gen, seq, false, nil
			}
			select {
			case <-done:
				m.mu.RLock()
				stillActive := !m.st.closed && m.st.instances[sid] == inst
				gen, seq, mountErr = inst.instanceGeneration, inst.mountSeq, inst.mountErr
				m.mu.RUnlock()
				if mountErr != nil {
					return "", 0, false, mountErr
				}
				if !stillActive {
					return "", 0, false, context.Canceled
				}
				if gen == "" {
					return "", 0, false, pluginapi.NewError(pluginapi.CodeNotFound, "surface mount identity unavailable")
				}
				return gen, seq, false, nil
			case <-ctx.Done():
				return "", 0, false, ctx.Err()
			}
		}
		if inst := m.st.nativeInstances[sid]; inst != nil && (pid == "" || inst.pluginID == pid) {
			done := inst.mountDone
			committed, gen, seq := inst.mountCommitted, inst.instanceGeneration, inst.mountSeq
			m.mu.RUnlock()
			if committed || done == nil {
				return gen, seq, true, nil
			}
			select {
			case <-done:
				if inst.mountErr != nil {
					return "", 0, true, inst.mountErr
				}
				continue
			case <-ctx.Done():
				return "", 0, true, ctx.Err()
			}
		}
		m.mu.RUnlock()
		return "", 0, false, pluginapi.NewError(pluginapi.CodeNotFound, "surface not mounted")
	}
}

// ActiveCounts 返回当前总活跃数、卡片池活跃数与面板池活跃数。
func (m *Manager) ActiveCounts() (total, cards, panels int) {
	if m == nil || m.st == nil {
		return 0, 0, 0
	}
	type activeEntry struct {
		handle WebViewHandle
		isCard bool
	}
	m.mu.RLock()
	entries := make([]activeEntry, 0, len(m.st.instances))
	for _, inst := range m.st.instances {
		if inst != nil && inst.handle != nil {
			entries = append(entries, activeEntry{handle: inst.handle, isCard: isCardSlot(inst.desc.Slot)})
		}
	}
	m.mu.RUnlock()
	for _, e := range entries {
		if e.handle.IsDestroyed() {
			continue
		}
		total++
		if e.isCard {
			cards++
		} else {
			panels++
		}
	}
	return total, cards, panels
}

// UnbindPage 显式解除指定 *mygo.Page 的身份绑定，防止已销毁页面残留映射。
func (m *Manager) UnbindPage(pg *mygo.Page) {
	if m == nil || m.st == nil || pg == nil {
		return
	}
	m.mu.Lock()
	delete(m.st.boundPages, pg)
	m.mu.Unlock()
}

func (m *Manager) rollbackMounted(surfaceID string, handle WebViewHandle, loadErr error) {
	var removed *surfaceInstance
	if m != nil && m.st != nil {
		m.mu.Lock()
		if inst := m.st.instances[surfaceID]; inst != nil && inst.handle == handle {
			removed = detachSurfaceLocked(m.st, surfaceID)
			removed.mountErr = loadErr
			clearSurfaceGesturesLocked(m.st, surfaceID)
		}
		m.mu.Unlock()
	}
	if removed != nil {
		if removed.mountDone != nil {
			close(removed.mountDone)
		}
		if removed.mountCancel != nil {
			removed.mountCancel()
		}
	}
	if handle != nil && !handle.IsDestroyed() {
		handle.Destroy()
	}
}

func (m *Manager) teardownAll(list []*surfaceInstance, reason string) {
	for _, inst := range list {
		m.teardownInstance(inst, reason)
	}
}

func (m *Manager) teardownInstance(inst *surfaceInstance, reason string) {
	if inst == nil {
		return
	}
	// 先取消该实例在途的异步 MountUI，避免卸载后旧挂载请求继续占用通道或晚到生效。
	if inst.mountCancel != nil {
		inst.mountCancel()
	}
	if inst.page != nil {
		m.UnbindPage(inst.page)
	}
	if inst.handle != nil && !inst.handle.IsDestroyed() {
		inst.handle.Destroy()
	}
	if m.cfg.Runtime != nil {
		ctx, cancel := context.WithTimeout(context.Background(), unmountRPCTimeout)
		defer cancel()
		// 因为卸载可能晚于同表面新实例挂载到达，所以必须携带该被卸载实例原本的代际与 mountSeq。
		if err := m.cfg.Runtime.UnmountUI(ctx, inst.desc.PluginID, inst.instanceGeneration, pluginapi.UIUnmountBody{
			SurfaceID: inst.desc.SurfaceID, Reason: reason, MountSeq: inst.mountSeq,
		}); err != nil {
			m.reportError(inst.desc.PluginID, err)
		}
	}
}

func (m *Manager) notifyMountAsync(mountCtx context.Context, inst *surfaceInstance) {
	if inst == nil || m.cfg.Runtime == nil {
		return
	}
	if mountCtx == nil {
		mountCtx = m.lifeCtx
	}
	if mountCtx == nil {
		mountCtx = context.Background()
	}
	desc, mountSeq := inst.desc, inst.mountSeq
	sid := desc.SessionID
	if sid == "" && m.cfg.SessionIDFn != nil {
		sid = strings.TrimSpace(m.cfg.SessionIDFn())
	}
	slotID, initCtx := firstNonEmptyStr(desc.SlotID, string(desc.Slot)), bytes.Clone(bytes.TrimSpace(desc.InitialContext))
	go func() {
		defer func() {
			if inst.mountDone != nil {
				close(inst.mountDone)
			}
		}()
		if mountCtx.Err() != nil {
			m.mu.Lock()
			inst.mountErr = mountCtx.Err()
			m.mu.Unlock()
			return
		}
		ctx, cancel := context.WithTimeout(mountCtx, mountRPCTimeout)
		defer cancel()
		_, instGen, err := m.cfg.Runtime.MountUI(ctx, desc.PluginID, pluginapi.UIMountRequest{
			SurfaceID: desc.SurfaceID, SlotID: slotID, Kind: pluginapi.UISlotKind(desc.Slot),
			SessionID: sid, Context: initCtx, MountSeq: mountSeq,
		})
		if err != nil {
			m.mu.Lock()
			inst.mountErr = err
			m.mu.Unlock()
			m.reportError(desc.PluginID, err)
			return
		}
		cleanGen := strings.TrimSpace(instGen)
		if m.st != nil {
			m.mu.Lock()
			if !m.st.closed && m.st.instances[desc.SurfaceID] == inst && inst.mountSeq == mountSeq {
				if cleanGen != "" {
					inst.instanceGeneration = cleanGen
				} else {
					inst.mountErr = pluginapi.NewError(pluginapi.CodeProcessExited, "empty plugin instance generation")
				}
			} else {
				inst.mountErr = context.Canceled
			}
			m.mu.Unlock()
		}
	}()
}

func tryReuseMountedLocked(
	st *managerState,
	existing *surfaceInstance,
	destroyed bool,
	win *mygo.Window,
	norm SurfaceDescriptor,
) (reused, stale *surfaceInstance, ctxChanged bool) {
	if existing == nil {
		return nil, nil, false
	}
	if !destroyed &&
		existing.desc.PluginID == norm.PluginID && existing.desc.Generation == norm.Generation &&
		existing.desc.Entry == norm.Entry && existing.desc.Slot == norm.Slot &&
		existing.desc.Popout == norm.Popout && existing.desc.WindowID == norm.WindowID && existing.win == win {
		st.seq++
		ctxChanged = len(norm.InitialContext) > 0 && !bytes.Equal(existing.desc.InitialContext, norm.InitialContext)
		existing.desc, existing.visible, existing.lastUsedSeq = norm, true, st.seq
		if h := st.heights[norm.SurfaceID]; h > 0 {
			existing.height = h
		}
		snap := *existing
		return &snap, nil, ctxChanged
	}
	return nil, detachSurfaceLocked(st, norm.SurfaceID), false
}
