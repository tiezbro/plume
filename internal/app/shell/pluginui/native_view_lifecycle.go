// native_view_lifecycle.go 实现内置原生视图的零 WebView 挂载/重挂/卸载生命周期、
// 按 (surfaceID, instanceGeneration, mountSeq) 精确隔离的插件与宿主独立版本订阅分发管道
// 以及活跃表面只读快照查询。
package pluginui

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const maxPendingNativeEvents = 64

type nativeEventItem struct {
	topic string
	raw   json.RawMessage
}

type nativeEventSubscriber struct {
	id           uint64
	uiCtx        *ui.Context
	receive      func(topic string, payload json.RawMessage)
	pending      []nativeEventItem
	scheduled    bool
	draining     bool
	closed       bool
	closedAtomic atomic.Bool
}

type pendingNativeEvent struct {
	instanceGeneration string
	mountSeq           uint64
	revision           uint64
	topic              string
	raw                json.RawMessage
	trustedHost        bool
}

type nativeViewInstance struct {
	pluginID           string
	generation         string
	instanceGeneration string
	slotID             string
	surfaceID          string
	sessionID          string
	ownerSessionID     string
	windowID           string
	paneID             string
	tabID              int
	slot               pluginapi.UISlotKind
	initialContext     json.RawMessage
	mountCtx           context.Context
	mountCancel        context.CancelFunc
	mountDone          chan struct{}
	mountErr           error
	mountCommitted     bool
	mountSeq           uint64
	uiRefs             int
	widthSig           *ui.Signal[float32]
	heightSig          *ui.Signal[float32]
	shownSig           *ui.Signal[bool]
	pendingEvents      []pendingNativeEvent
	readyEvents        []nativeEventItem
	subscribers        []*nativeEventSubscriber
	pluginTopicRev     map[string]uint64
	hostTopicRev       map[string]uint64
}

func closeNativeSubscribersLocked(inst *nativeViewInstance) {
	if inst == nil {
		return
	}
	for _, sub := range inst.subscribers {
		if sub != nil {
			sub.closed = true
			sub.pending = nil
			sub.closedAtomic.Store(true)
		}
	}
	inst.subscribers = nil
}

func appendBoundedPending(dst []pendingNativeEvent, ev pendingNativeEvent) []pendingNativeEvent {
	if len(dst) >= maxPendingNativeEvents {
		dst = dst[1:]
	}
	return append(dst, ev)
}

func appendBoundedReady(dst []nativeEventItem, items ...nativeEventItem) []nativeEventItem {
	dst = append(dst, items...)
	if len(dst) > maxPendingNativeEvents {
		dst = dst[len(dst)-maxPendingNativeEvents:]
	}
	return dst
}

func enqueueNativeEventsLocked(inst *nativeViewInstance, items ...nativeEventItem) []*nativeEventSubscriber {
	if inst == nil || len(items) == 0 {
		return nil
	}
	if len(inst.subscribers) == 0 {
		inst.readyEvents = appendBoundedReady(inst.readyEvents, items...)
		return nil
	}
	var toWake []*nativeEventSubscriber
	for _, sub := range inst.subscribers {
		if sub == nil || sub.closed {
			continue
		}
		sub.pending = appendBoundedReady(sub.pending, items...)
		if !sub.scheduled && !sub.draining {
			sub.scheduled = true
			toWake = append(toWake, sub)
		}
	}
	return toWake
}

func (m *Manager) wakeNativeSubscribers(subs []*nativeEventSubscriber) {
	for _, sub := range subs {
		if sub == nil || sub.closedAtomic.Load() {
			continue
		}
		target := sub
		drain := func() { m.drainNativeSubscriber(target) }
		if target.uiCtx != nil {
			target.uiCtx.Post(drain)
		} else {
			drain()
		}
	}
}

func (m *Manager) drainNativeSubscriber(sub *nativeEventSubscriber) {
	if m == nil || m.st == nil || sub == nil {
		return
	}
	m.mu.Lock()
	if m.st.closed || sub.closed || sub.draining || len(sub.pending) == 0 {
		sub.scheduled = false
		if sub.closed || m.st.closed {
			sub.pending = nil
		}
		m.mu.Unlock()
		return
	}
	sub.draining = true
	sub.scheduled = false
	for {
		if m.st.closed || sub.closed || len(sub.pending) == 0 {
			sub.draining = false
			if sub.closed || m.st.closed {
				sub.pending = nil
			}
			m.mu.Unlock()
			return
		}
		batch := sub.pending
		sub.pending = nil
		m.mu.Unlock()
		for _, ev := range batch {
			if sub.closedAtomic.Load() {
				m.mu.Lock()
				sub.draining = false
				sub.pending = nil
				m.mu.Unlock()
				return
			}
			sub.receive(ev.topic, bytes.Clone(ev.raw))
		}
		m.mu.Lock()
	}
}

func (m *Manager) subscribeNativeInstance(
	inst *nativeViewInstance,
	uiCtx *ui.Context,
	receive func(topic string, payload json.RawMessage),
) func() {
	if m == nil || m.st == nil || inst == nil || receive == nil {
		return func() {}
	}
	var sub *nativeEventSubscriber
	var wake bool
	m.mu.Lock()
	if !m.st.closed && m.st.nativeInstances[inst.surfaceID] == inst {
		m.st.seq++
		sub = &nativeEventSubscriber{
			id:      m.st.seq,
			uiCtx:   uiCtx,
			receive: receive,
		}
		if len(inst.readyEvents) > 0 {
			sub.pending = append([]nativeEventItem(nil), inst.readyEvents...)
			inst.readyEvents = nil
			sub.scheduled = true
			wake = true
		}
		inst.subscribers = append(inst.subscribers, sub)
	}
	m.mu.Unlock()
	if sub == nil {
		return func() {}
	}
	if wake {
		m.wakeNativeSubscribers([]*nativeEventSubscriber{sub})
	}
	return func() {
		sub.closedAtomic.Store(true)
		m.mu.Lock()
		sub.closed = true
		sub.pending = nil
		if len(inst.subscribers) > 0 {
			inst.subscribers = slices.DeleteFunc(inst.subscribers, func(cur *nativeEventSubscriber) bool {
				return cur == nil || cur.id == sub.id
			})
		}
		m.mu.Unlock()
	}
}

// EnsureNativeViewMounted 幂等挂载内置原生视图实例（零 WebView），分配单调 MountSeq 并异步通知 Runtime.MountUI。
func (m *Manager) EnsureNativeViewMounted(nvCtx NativeViewContext) (uint64, bool) {
	if m == nil || m.st == nil {
		return 0, false
	}
	pluginID := strings.TrimSpace(nvCtx.PluginID)
	surfaceID := strings.TrimSpace(nvCtx.SurfaceID)
	slotID := firstNonEmptyStr(nvCtx.SlotID, string(nvCtx.Slot))
	if pluginID == "" || surfaceID == "" || slotID == "" || !pluginapi.ValidUISlotKind(nvCtx.Slot) {
		return 0, false
	}
	gen := firstNonEmptyStr(nvCtx.Generation, "gen0")
	sid := strings.TrimSpace(nvCtx.SessionID)
	ownerSID := strings.TrimSpace(nvCtx.OwnerSessionID)
	winID, paneID := strings.TrimSpace(nvCtx.WindowID), strings.TrimSpace(nvCtx.PaneID)
	initCtx := bytes.Clone(bytes.TrimSpace(nvCtx.InitialContext))

	baseCtx := m.lifeCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	var (
		mountSeq uint64
		staleOld *nativeViewInstance
	)
	m.mu.Lock()
	if m.st.closed {
		m.mu.Unlock()
		return 0, false
	}
	if m.st.nativeInstances == nil {
		m.st.nativeInstances = map[string]*nativeViewInstance{}
	}
	if existing := m.st.nativeInstances[surfaceID]; existing != nil &&
		existing.pluginID == pluginID && existing.generation == gen &&
		existing.slot == nvCtx.Slot && existing.slotID == slotID {
		if len(initCtx) > 0 && !bytes.Equal(existing.initialContext, initCtx) {
			existing.initialContext = initCtx
		}
		if winID != "" {
			existing.windowID = winID
		}
		if paneID != "" {
			existing.paneID = paneID
		}
		if sid != "" {
			existing.sessionID = sid
		}
		if ownerSID != "" {
			existing.ownerSessionID = ownerSID
		}
		if nvCtx.TabID != 0 {
			existing.tabID = nvCtx.TabID
		}
		existing.uiRefs++
		wSig, hSig, sSig := existing.widthSig, existing.heightSig, existing.shownSig
		mountSeq = existing.mountSeq
		m.mu.Unlock()
		syncNativeViewSignals(wSig, hSig, sSig, nvCtx.Width, nvCtx.Height, nvCtx.Shown)
		return mountSeq, true
	}
	if existing := m.st.nativeInstances[surfaceID]; existing != nil {
		staleOld = existing
		closeNativeSubscribersLocked(existing)
		existing.pendingEvents = nil
		existing.readyEvents = nil
		delete(m.st.nativeInstances, surfaceID)
	}
	if !m.canAttemptMountLocked(surfaceID, gen, m.now()) {
		m.mu.Unlock()
		if staleOld != nil {
			m.teardownNativeViewInstance(staleOld, "replaced")
		}
		return 0, false
	}
	mountCtx, mountCancel := context.WithCancel(baseCtx)
	mountSeq = m.nextMountSeqLocked()
	var mountDone chan struct{}
	if m.cfg.Runtime != nil {
		mountDone = make(chan struct{})
	}
	inst := &nativeViewInstance{
		pluginID:       pluginID,
		generation:     gen,
		slotID:         slotID,
		surfaceID:      surfaceID,
		sessionID:      sid,
		ownerSessionID: ownerSID,
		windowID:       winID,
		paneID:         paneID,
		tabID:          nvCtx.TabID,
		slot:           nvCtx.Slot,
		initialContext: initCtx,
		mountCtx:       mountCtx,
		mountCancel:    mountCancel,
		mountDone:      mountDone,
		mountCommitted: m.cfg.Runtime == nil,
		mountSeq:       mountSeq,
		uiRefs:         1,
		widthSig:       ui.NewSignal(nvCtx.Width),
		heightSig:      ui.NewSignal(nvCtx.Height),
		shownSig:       ui.NewSignal(nvCtx.Shown),
	}
	m.st.nativeInstances[surfaceID] = inst
	req := inst.mountRequestLocked()
	m.mu.Unlock()

	if staleOld != nil {
		m.teardownNativeViewInstance(staleOld, "replaced")
	}
	if m.cfg.Runtime != nil {
		m.launchNativeMountAsync(inst, req)
	}
	return mountSeq, true
}

// 复用视图时会替换会话和上下文，因此在分配挂载序号时持锁保存同一份快照。
func (inst *nativeViewInstance) mountRequestLocked() pluginapi.UIMountRequest {
	return pluginapi.UIMountRequest{
		SurfaceID: inst.surfaceID,
		SlotID:    inst.slotID,
		Kind:      inst.slot,
		SessionID: firstNonEmptyStr(inst.sessionID, inst.ownerSessionID),
		Context:   inst.initialContext,
		MountSeq:  inst.mountSeq,
	}
}

func (m *Manager) launchNativeMountAsync(inst *nativeViewInstance, req pluginapi.UIMountRequest) {
	if m == nil || m.cfg.Runtime == nil || inst == nil {
		return
	}
	go func() {
		defer close(inst.mountDone)
		mountCtx := inst.mountCtx
		if mountCtx.Err() != nil {
			m.failPendingNativeMount(inst.surfaceID, inst, mountCtx.Err(), false)
			return
		}
		rpcCtx, cancel := context.WithTimeout(mountCtx, mountRPCTimeout)
		defer cancel()
		_, instGen, err := m.cfg.Runtime.MountUI(rpcCtx, inst.pluginID, req)
		if err != nil {
			m.failPendingNativeMount(inst.surfaceID, inst, err, true)
			return
		}
		cleanGen := strings.TrimSpace(instGen)
		if cleanGen == "" {
			m.failPendingNativeMount(inst.surfaceID, inst, pluginapi.NewError(pluginapi.CodeProcessExited, "empty plugin instance generation"), true)
			return
		}
		m.commitPendingNativeMount(inst.surfaceID, inst, cleanGen)
	}()
}

func (m *Manager) commitPendingNativeMount(surfaceID string, inst *nativeViewInstance, instGen string) {
	if m == nil || m.st == nil || inst == nil {
		return
	}
	var toWake []*nativeEventSubscriber
	var revokedCancel context.CancelFunc
	committed, revokedDrop := false, false
	m.mu.Lock()
	if !m.st.closed && m.st.nativeInstances[surfaceID] == inst {
		if isInstanceGenRevokedLocked(m.st, inst.pluginID, instGen) {
			// 在途挂载返回已停实例代际时拒绝提交、取消挂载上下文并推进 nativeClearSeq 驱动重挂。
			revokedCancel = inst.mountCancel
			dropRevokedNativeMountLocked(m.st, surfaceID, inst)
			revokedDrop = true
		} else {
			inst.instanceGeneration = instGen
			inst.mountCommitted = true
			if inst.slot == pluginapi.UISlotPanel {
				recordLastPanelMountLocked(m.st, surfaceID, inst.pluginID, instGen, inst.mountSeq)
			}
			m.clearMountBackoffLocked(surfaceID)
			committed = true
			staged := inst.pendingEvents
			inst.pendingEvents = nil
			if len(staged) > 0 {
				var ready []nativeEventItem
				for _, ev := range staged {
					if ev.mountSeq != inst.mountSeq {
						continue
					}
					if !ev.trustedHost {
						if inst.instanceGeneration == "" || ev.instanceGeneration != inst.instanceGeneration {
							continue
						}
						if ev.revision > 0 {
							if inst.pluginTopicRev == nil {
								inst.pluginTopicRev = map[string]uint64{}
							}
							if ev.revision <= inst.pluginTopicRev[ev.topic] {
								continue
							}
							inst.pluginTopicRev[ev.topic] = ev.revision
						}
					}
					ready = append(ready, nativeEventItem{topic: ev.topic, raw: ev.raw})
				}
				if len(ready) > 0 {
					toWake = enqueueNativeEventsLocked(inst, ready...)
				}
			}
		}
	} else {
		inst.mountErr = context.Canceled
		inst.pendingEvents = nil
		inst.readyEvents = nil
		closeNativeSubscribersLocked(inst)
	}
	m.mu.Unlock()
	if revokedCancel != nil {
		revokedCancel()
	}
	m.wakeNativeSubscribers(toWake)
	if committed || revokedDrop {
		m.invalidate()
	}
}

// NativeViewMountSeq 返回指定原生视图当前登记的单调 MountSeq，供宿主桥接与同步挂载对齐下界。
func (m *Manager) NativeViewMountSeq(surfaceID string) uint64 {
	surfaceID = strings.TrimSpace(surfaceID)
	if m == nil || m.st == nil || surfaceID == "" {
		return 0
	}
	m.mu.RLock()
	var seq uint64
	if inst := m.st.nativeInstances[surfaceID]; inst != nil {
		seq = inst.mountSeq
	}
	m.mu.RUnlock()
	return seq
}

// SyncNativeViewMountSeq 将目标原生视图的窗口归属与单调 MountSeq 同步推进至 max(cur, seq)；
// 序号前进时撤销旧暂存、旧订阅与旧手势，先为活跃旧序号触发 UnmountUI，再异步重发新序号 MountUI。
func (m *Manager) SyncNativeViewMountSeq(surfaceID, windowID string, seq uint64) uint64 {
	surfaceID = strings.TrimSpace(surfaceID)
	windowID = strings.TrimSpace(windowID)
	if m == nil || m.st == nil || surfaceID == "" {
		return seq
	}
	var (
		staleOld *nativeViewInstance
		remount  *nativeViewInstance
		req      pluginapi.UIMountRequest
	)
	m.mu.Lock()
	if inst := m.st.nativeInstances[surfaceID]; inst != nil {
		if seq > inst.mountSeq {
			closeNativeSubscribersLocked(inst)
			inst.pendingEvents = nil
			inst.readyEvents = nil
			if m.cfg.Runtime != nil && !m.st.closed {
				baseCtx := m.lifeCtx
				if baseCtx == nil {
					baseCtx = context.Background()
				}
				staleOld = inst
				next := *inst
				if windowID != "" {
					next.windowID = windowID
				}
				next.instanceGeneration = ""
				next.mountSeq = seq
				// 旧窗口作用域的 OnCleanup 携带已淘汰的旧 mountSeq，不会递减新实例的 uiRefs；归零后由新作用域挂载重新计数。
				next.uiRefs = 0
				next.mountCtx, next.mountCancel = context.WithCancel(baseCtx)
				next.mountDone = make(chan struct{})
				next.mountErr = nil
				next.mountCommitted = false
				next.pendingEvents = nil
				next.readyEvents = nil
				next.subscribers = nil
				next.pluginTopicRev = nil
				next.hostTopicRev = nil
				m.st.nativeInstances[surfaceID] = &next
				remount = &next
				req = next.mountRequestLocked()
			} else {
				if windowID != "" {
					inst.windowID = windowID
				}
				inst.mountSeq = seq
				inst.uiRefs = 0
				inst.pluginTopicRev = nil
				inst.hostTopicRev = nil
			}
			clearSurfaceGesturesLocked(m.st, surfaceID)
		} else if windowID != "" {
			inst.windowID = windowID
		}
		seq = m.st.nativeInstances[surfaceID].mountSeq
	}
	m.bumpMountSeqLocked(seq)
	m.mu.Unlock()
	if staleOld != nil && staleOld.mountSeq > 0 {
		// 先取消并卸载活跃旧挂载序号，再发起新序号 MountUI，避免插件后端残留旧序号状态。
		m.teardownNativeViewInstance(staleOld, "mount_seq_superseded")
	}
	if remount != nil {
		m.launchNativeMountAsync(remount, req)
	}
	return seq
}

// UnmountNativeView 按精确 (surfaceID, mountSeq) 拆除目标原生视图实例、关闭订阅并清理暂存/手势与元数据，
// 并携带真实 instanceGeneration 与原 MountSeq 通知后端 UnmountUI；序号不匹配时安全返回 false 不误伤新挂载。
func (m *Manager) UnmountNativeView(surfaceID string, mountSeq uint64, reason string) bool {
	surfaceID = strings.TrimSpace(surfaceID)
	if m == nil || m.st == nil || surfaceID == "" || mountSeq == 0 {
		return false
	}
	var removed *nativeViewInstance
	m.mu.Lock()
	if inst := m.st.nativeInstances[surfaceID]; inst != nil && inst.mountSeq == mountSeq {
		removed = inst
		inst.uiRefs = 0
		detachNativeViewLocked(m.st, surfaceID, inst, &m.slotMetaVer, true)
	}
	m.mu.Unlock()
	if removed == nil {
		return false
	}
	m.teardownNativeViewInstance(removed, firstNonEmptyStr(reason, "unmounted"))
	m.invalidate()
	return true
}

// UnmountNativeMatching 锁外执行断言并按精确 (surfaceID, mountSeq) 卸载匹配的原生视图实例。
func (m *Manager) UnmountNativeMatching(pred func(slot pluginapi.UISlotKind, surfaceID string) bool, reason string) int {
	if m == nil || m.st == nil || pred == nil {
		return 0
	}
	type candidate struct {
		slot      pluginapi.UISlotKind
		surfaceID string
		mountSeq  uint64
	}
	m.mu.RLock()
	candidates := make([]candidate, 0, len(m.st.nativeInstances))
	for id, inst := range m.st.nativeInstances {
		if inst != nil && inst.mountSeq > 0 {
			candidates = append(candidates, candidate{slot: inst.slot, surfaceID: id, mountSeq: inst.mountSeq})
		}
	}
	m.mu.RUnlock()
	removed := 0
	for _, c := range candidates {
		if pred(c.slot, c.surfaceID) && m.UnmountNativeView(c.surfaceID, c.mountSeq, reason) {
			removed++
		}
	}
	return removed
}

func (m *Manager) teardownNativeViewAll(list []*nativeViewInstance, reason string) {
	for _, inst := range list {
		m.teardownNativeViewInstance(inst, reason)
	}
}

func (m *Manager) teardownNativeViewInstance(inst *nativeViewInstance, reason string) {
	if inst == nil {
		return
	}
	if inst.mountCancel != nil {
		inst.mountCancel()
	}
	if m.cfg.Runtime != nil {
		ctx, cancel := context.WithTimeout(context.Background(), unmountRPCTimeout)
		defer cancel()
		if err := m.cfg.Runtime.UnmountUI(ctx, inst.pluginID, inst.instanceGeneration, pluginapi.UIUnmountBody{
			SurfaceID: inst.surfaceID,
			Reason:    reason,
			MountSeq:  inst.mountSeq,
		}); shouldReportUnmountErr(reason, err) {
			m.reportError(inst.pluginID, err)
		}
	}
}

func safeCurrentUIContext() (c *ui.Context) {
	defer func() { _ = recover() }()
	return ui.Current()
}

// syncNativeViewSignals 在复入挂载时同步更新原生视图单轨尺寸/显隐信号；
// 位于 UI 构建期内时通过 c.Post 延迟写入，严格避免触发 MyGo OwnedWrites。
func syncNativeViewSignals(wSig, hSig *ui.Signal[float32], sSig *ui.Signal[bool], w, h float32, shown bool) {
	wChanged := wSig != nil && w > 0 && wSig.Peek() != w
	hChanged := hSig != nil && h > 0 && hSig.Peek() != h
	sChanged := sSig != nil && sSig.Peek() != shown
	if !wChanged && !hChanged && !sChanged {
		return
	}
	apply := func() {
		if wChanged {
			wSig.Set(w)
		}
		if hChanged {
			hSig.Set(h)
		}
		if sChanged {
			sSig.Set(shown)
		}
	}
	if uiCtx := safeCurrentUIContext(); uiCtx != nil {
		uiCtx.Post(apply)
		return
	}
	apply()
}
