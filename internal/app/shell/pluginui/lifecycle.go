// lifecycle.go 管理隔离 HTML 插件 WebView 的安全挂载、单窗卡片上限（4）与全局面板上限（6）LRU 回收、
// 视口滚出卸载、活跃实例查询，以及插件停用/退出时的全量销毁与 UnmountUI 通知。
package pluginui

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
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
	inst := &surfaceInstance{
		desc: norm, win: win, handle: handle, page: pg, mountCancel: mountCancel,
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
		m.rollbackMounted(norm.SurfaceID, handle)
		m.reportError(norm.PluginID, lErr)
		return nil, lErr
	}
	m.notifyMountAsync(mountCtx, norm, mountSeq)
	return mounted, nil
}

// IsSurfaceReady 报告指定隔离 HTML 视图是否已完成首帧就绪上报（就绪前由原生统一骨架屏覆盖防白框）。
func (m *Manager) IsSurfaceReady(surfaceID string) bool {
	if surfaceID = strings.TrimSpace(surfaceID); m == nil || m.st == nil || surfaceID == "" {
		return false
	}
	m.mu.RLock()
	inst := m.st.instances[surfaceID]
	ready := inst != nil && inst.ready
	m.mu.RUnlock()
	return ready
}

// MarkSurfaceReady 标记指定隔离 HTML 视图已完成首帧绘制，解锁后通知 Retained 视图撤除原生骨架遮罩。
func (m *Manager) MarkSurfaceReady(surfaceID string) {
	m.markSurfaceReadyForSeq(surfaceID, 0)
}

func (m *Manager) markSurfaceReadyForSeq(surfaceID string, mountSeq uint64) {
	if surfaceID = strings.TrimSpace(surfaceID); m == nil || m.st == nil || surfaceID == "" {
		return
	}
	changed := false
	m.mu.Lock()
	if !m.st.closed {
		if inst := m.st.instances[surfaceID]; inst != nil && !inst.ready && (mountSeq == 0 || inst.mountSeq == mountSeq) {
			inst.ready = true
			changed = true
		}
	}
	m.mu.Unlock()
	if changed {
		m.invalidate()
	}
}

// attachSurfaceReadyGuard 为真实 WebView 挂载安全兜底阀：若页面脚本异常或未主动调用 window.plume.ready()，
// 在加载完成后的短兜底延迟或硬超时到期后自动放行，严防永久停留在原生骨架屏；所有监听与计时器严格随 mountCtx 回收。
func (m *Manager) attachSurfaceReadyGuard(mountCtx context.Context, wv *mygo.WebView, surfaceID string, mountSeq uint64) {
	if wv == nil || mountCtx == nil {
		return
	}
	pg := wv.Page()
	if pg == nil {
		return
	}
	var offFinish, offFail atomic.Pointer[func()]
	cleanup := func() {
		if fn := offFinish.Swap(nil); fn != nil && *fn != nil {
			(*fn)()
		}
		if fn := offFail.Swap(nil); fn != nil && *fn != nil {
			(*fn)()
		}
	}
	scheduleFallback := func(delay time.Duration) {
		if delay <= 0 {
			m.markSurfaceReadyForSeq(surfaceID, mountSeq)
			return
		}
		go func() {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-mountCtx.Done():
			case <-timer.C:
				m.markSurfaceReadyForSeq(surfaceID, mountSeq)
			}
		}()
	}
	finishUnsub := pg.OnDidFinishLoad(func() {
		cleanup()
		scheduleFallback(surfaceReadyFallbackDelay)
	})
	offFinish.Store(&finishUnsub)
	failUnsub := pg.OnDidFailLoad(func(*mygo.LoadError) {
		cleanup()
		m.markSurfaceReadyForSeq(surfaceID, mountSeq)
	})
	offFail.Store(&failUnsub)
	go func() {
		timer := time.NewTimer(surfaceReadyHardTimeout)
		defer timer.Stop()
		select {
		case <-mountCtx.Done():
			cleanup()
		case <-timer.C:
			cleanup()
			m.markSurfaceReadyForSeq(surfaceID, mountSeq)
		}
	}()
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
		clearSurfaceSlotMetaLocked(m.st, surfaceID)
	}
	m.mu.Unlock()
	if removed != nil {
		m.teardownInstance(removed, firstNonEmptyStr(reason, "unmounted"))
		m.invalidate()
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
	m.mu.Lock()
	for _, c := range matched {
		if cur := m.st.instances[c.id]; cur == c.inst {
			removed = append(removed, detachSurfaceLocked(m.st, c.id))
			clearSurfaceGesturesLocked(m.st, c.id)
			clearSurfaceSlotMetaLocked(m.st, c.id)
		}
	}
	m.mu.Unlock()
	if len(removed) > 0 {
		m.teardownAll(removed, firstNonEmptyStr(reason, "unmounted"))
		m.invalidate()
	}
	return len(removed)
}

// UnmountPlugin 在插件停用或卸载时立即销毁其全部关联 WebView、解绑页面、清零手势与元数据并通知后端 UnmountUI。
func (m *Manager) UnmountPlugin(pluginID string) {
	if pluginID = strings.TrimSpace(pluginID); m == nil || m.st == nil || pluginID == "" {
		return
	}
	var removed []*surfaceInstance
	m.mu.Lock()
	for id, inst := range m.st.instances {
		if inst != nil && inst.desc.PluginID == pluginID {
			removed = append(removed, detachSurfaceLocked(m.st, id))
			delete(m.st.heights, id)
			clearSurfaceGesturesLocked(m.st, id)
		}
	}
	for pg, bind := range m.st.boundPages {
		if bind.pluginID == pluginID {
			delete(m.st.boundPages, pg)
		}
	}
	clearPluginGesturesLocked(m.st, pluginID)
	clearPluginSlotMetaLocked(m.st, pluginID)
	clearPluginNativeMountsLocked(m.st, pluginID)
	m.mu.Unlock()
	if len(removed) > 0 {
		m.teardownAll(removed, "plugin_disabled")
		m.invalidate()
	}
}

// Close 在应用退出时停止后台挂载通知、按身份解绑全局协议接收者，并立即销毁全部活跃插件 WebView、页面绑定、手势令牌与元数据。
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
	if m.st != nil {
		m.mu.Lock()
		if !m.st.closed || len(m.st.instances) > 0 || len(m.st.boundPages) > 0 {
			m.st.closed = true
			for _, inst := range m.st.instances {
				if inst != nil {
					removed = append(removed, inst)
				}
			}
			m.st.instances, m.st.boundPages = map[string]*surfaceInstance{}, map[*mygo.Page]pageBinding{}
			m.st.heights, m.st.slotMeta, m.st.nativeMounts = map[string]float32{}, map[string]SlotMeta{}, map[string]string{}
			m.st.gestures, m.st.gestureRates = map[string]gestureRecord{}, map[string][]time.Time{}
		}
		m.mu.Unlock()
	}
	m.teardownAll(removed, "host_closed")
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

// SurfaceHeight 返回视图经 resize 记录的高度，未设置时返回 fallback。
func (m *Manager) SurfaceHeight(surfaceID string, fallback float32) float32 {
	if m == nil || m.st == nil {
		return fallback
	}
	id := strings.TrimSpace(surfaceID)
	m.mu.RLock()
	defer m.mu.RUnlock()
	if h := m.st.heights[id]; h > 0 {
		return h
	}
	if inst := m.st.instances[id]; inst != nil && inst.height > 0 {
		return inst.height
	}
	return fallback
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

func (m *Manager) rollbackMounted(surfaceID string, handle WebViewHandle) {
	var removed *surfaceInstance
	if m != nil && m.st != nil {
		m.mu.Lock()
		if inst := m.st.instances[surfaceID]; inst != nil && inst.handle == handle {
			removed = detachSurfaceLocked(m.st, surfaceID)
			clearSurfaceGesturesLocked(m.st, surfaceID)
		}
		m.mu.Unlock()
	}
	if removed != nil && removed.mountCancel != nil {
		removed.mountCancel()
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
		// 因为卸载可能晚于同表面新实例挂载到达，所以必须携带该被卸载实例原本的 mountSeq。
		if err := m.cfg.Runtime.UnmountUI(ctx, inst.desc.PluginID, pluginapi.UIUnmountBody{
			SurfaceID: inst.desc.SurfaceID, Reason: reason, MountSeq: inst.mountSeq,
		}); err != nil {
			m.reportError(inst.desc.PluginID, err)
		}
	}
}

func (m *Manager) notifyMountAsync(mountCtx context.Context, desc SurfaceDescriptor, mountSeq uint64) {
	if m.cfg.Runtime == nil {
		return
	}
	if mountCtx == nil {
		mountCtx = m.lifeCtx
	}
	if mountCtx == nil {
		mountCtx = context.Background()
	}
	sid := desc.SessionID
	if sid == "" && m.cfg.SessionIDFn != nil {
		sid = strings.TrimSpace(m.cfg.SessionIDFn())
	}
	slotID, initCtx := firstNonEmptyStr(desc.SlotID, string(desc.Slot)), bytes.Clone(bytes.TrimSpace(desc.InitialContext))
	go func() {
		if mountCtx.Err() != nil {
			return
		}
		ctx, cancel := context.WithTimeout(mountCtx, mountRPCTimeout)
		defer cancel()
		if _, err := m.cfg.Runtime.MountUI(ctx, desc.PluginID, pluginapi.UIMountRequest{
			SurfaceID: desc.SurfaceID, SlotID: slotID, Kind: pluginapi.UISlotKind(desc.Slot),
			SessionID: sid, Context: initCtx, MountSeq: mountSeq,
		}); err != nil {
			m.reportError(desc.PluginID, err)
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
