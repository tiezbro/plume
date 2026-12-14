// native_views.go 实现按 (UISlotKind, NativeViewKind) 匹配的通用宿主原生视图渲染器注册表、
// 复用 Manager.mu 与 MountSeq 的零 WebView 挂载/事件推送/卸载生命周期，以及自动签发手势令牌的宿主动作执行入口。
package pluginui

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/egoist/mygo"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

// NativeViewKey 以 (Slot, Kind) 唯一标识一类通用宿主原生视图原型（严禁按 PluginID 硬编码分支）。
type NativeViewKey struct {
	Slot pluginapi.UISlotKind
	Kind pluginapi.NativeViewKind
}

// NativeViewContext 传递通用宿主原生视图渲染器所需的表面元信息、工具/卡片上下文与宿主交互句柄。
type NativeViewContext struct {
	Manager        *Manager
	PluginID       string
	DisplayName    string
	Generation     string
	SlotID         string
	SurfaceID      string
	Slot           pluginapi.UISlotKind
	Kind           pluginapi.NativeViewKind
	SessionID      string
	PaneID         string
	Title          string
	Icon           string
	InitialContext json.RawMessage
	Details        json.RawMessage
	Input          json.RawMessage
	Summary        string
	Result         string
	Pending        bool
	Done           bool
	IsError        bool
	Width          float32
	Height         float32
	TabID          int
	Shown          bool
	Popout         bool
	WindowID       string
	CWD            string
	PanelW         float32
	NewWebView     func(mygo.WebViewOptions) *mygo.WebView
	BuildFallback  func()
}

// NativeViewRenderer 是按 (Slot, Kind) 注册的通用宿主原生 MyGo 视图渲染函数。
type NativeViewRenderer func(ctx NativeViewContext)

const maxPendingNativeEvents = 64

type pendingNativeEvent struct {
	instanceGeneration string
	mountSeq           uint64
	topic              string
	raw                json.RawMessage
	trustedHost        bool
}

type nativeViewInstance struct {
	pluginID, generation, instanceGeneration, slotID, surfaceID, sessionID, windowID, paneID string
	slot                                                                                     pluginapi.UISlotKind
	kind                                                                                     pluginapi.NativeViewKind
	initialContext                                                                           json.RawMessage
	mountCancel                                                                              context.CancelFunc
	mountDone                                                                                chan struct{}
	mountErr                                                                                 error
	mountCommitted                                                                           bool
	mountSeq                                                                                 uint64
	pendingEvents                                                                            []pendingNativeEvent
}

type nativeViewPayload struct {
	pluginID string
	topic    string
	raw      json.RawMessage
	seq      uint64
}

func registerBuiltinNativeViews(dst map[NativeViewKey]NativeViewRenderer) {
	dst[NativeViewKey{
		Slot: pluginapi.UISlotToolCard,
		Kind: pluginapi.NativeViewSummaryCard,
	}] = renderNativeSummaryCard
	// 复用通用摘要卡片渲染器承接 host_native 审批/确认请求卡，零插件硬编码。
	dst[NativeViewKey{
		Slot: pluginapi.UISlotRequestCard,
		Kind: pluginapi.NativeViewSummaryCard,
	}] = renderNativeSummaryCard
}

// RegisterNativeView 在管理器受 Manager.mu 保护的状态表中注册或注销指定 (Slot, Kind) 的通用原生视图渲染器。
func (m *Manager) RegisterNativeView(key NativeViewKey, renderer NativeViewRenderer) {
	if m == nil || m.st == nil || key.Slot == "" || !pluginapi.ValidNativeViewKind(key.Kind) {
		return
	}
	m.mu.Lock()
	if !m.st.closed {
		if m.st.nativeViews == nil {
			m.st.nativeViews = map[NativeViewKey]NativeViewRenderer{}
		}
		if renderer == nil {
			delete(m.st.nativeViews, key)
		} else {
			m.st.nativeViews[key] = renderer
		}
	}
	m.mu.Unlock()
	m.invalidate()
}

// LookupNativeView 按 (Slot, Kind) 查找已注册的通用宿主原生视图渲染器。
func (m *Manager) LookupNativeView(key NativeViewKey) (NativeViewRenderer, bool) {
	if m == nil || m.st == nil || key.Slot == "" || key.Kind == "" {
		return nil, false
	}
	m.mu.RLock()
	fn, ok := m.st.nativeViews[key]
	m.mu.RUnlock()
	return fn, ok && fn != nil
}

// EnsureNativeViewMounted 幂等挂载通用宿主原生视图实例（零 WebView），分配单调 MountSeq 并异步通知 Runtime.MountUI。
func (m *Manager) EnsureNativeViewMounted(nvCtx NativeViewContext) (uint64, bool) {
	if m == nil || m.st == nil {
		return 0, false
	}
	pluginID := strings.TrimSpace(nvCtx.PluginID)
	surfaceID := strings.TrimSpace(nvCtx.SurfaceID)
	if pluginID == "" || surfaceID == "" || !pluginapi.ValidNativeViewKind(nvCtx.Kind) {
		return 0, false
	}
	gen := firstNonEmptyStr(nvCtx.Generation, "gen0")
	slotID := firstNonEmptyStr(nvCtx.SlotID, string(nvCtx.Slot))
	sid := strings.TrimSpace(nvCtx.SessionID)
	if sid == "" && m.cfg.SessionIDFn != nil {
		sid = strings.TrimSpace(m.cfg.SessionIDFn())
	}
	winID, paneID := strings.TrimSpace(nvCtx.WindowID), strings.TrimSpace(nvCtx.PaneID)
	initCtx := bytes.Clone(bytes.TrimSpace(nvCtx.InitialContext))

	baseCtx := m.lifeCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	var (
		mountSeq uint64
		staleOld *nativeViewInstance
		mountCtx context.Context
		inst     *nativeViewInstance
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
		existing.slot == nvCtx.Slot && existing.kind == nvCtx.Kind {
		if len(initCtx) > 0 && !bytes.Equal(existing.initialContext, initCtx) {
			existing.initialContext = initCtx
		}
		if winID != "" {
			existing.windowID = winID
		}
		if paneID != "" {
			existing.paneID = paneID
		}
		mountSeq = existing.mountSeq
		m.mu.Unlock()
		return mountSeq, true
	}
	if existing := m.st.nativeInstances[surfaceID]; existing != nil {
		staleOld = existing
		existing.pendingEvents = nil
		delete(m.st.nativeInstances, surfaceID)
	}
	var mountCancel context.CancelFunc
	mountCtx, mountCancel = context.WithCancel(baseCtx)
	m.st.mountSeq++
	mountSeq = m.st.mountSeq
	var mountDone chan struct{}
	if m.cfg.Runtime != nil {
		mountDone = make(chan struct{})
	}
	inst = &nativeViewInstance{
		pluginID:       pluginID,
		generation:     gen,
		slotID:         slotID,
		surfaceID:      surfaceID,
		sessionID:      sid,
		windowID:       winID,
		paneID:         paneID,
		slot:           nvCtx.Slot,
		kind:           nvCtx.Kind,
		initialContext: initCtx,
		mountCancel:    mountCancel,
		mountDone:      mountDone,
		mountCommitted: m.cfg.Runtime == nil,
		mountSeq:       mountSeq,
	}
	m.st.nativeInstances[surfaceID] = inst
	m.mu.Unlock()

	if staleOld != nil {
		m.teardownNativeViewInstance(staleOld, "replaced")
	}
	if m.cfg.Runtime != nil {
		m.launchNativeMountAsync(inst, mountCtx)
	}
	return mountSeq, true
}

func (m *Manager) launchNativeMountAsync(inst *nativeViewInstance, mountCtx context.Context) {
	if m == nil || m.cfg.Runtime == nil || inst == nil {
		return
	}
	go func() {
		defer close(inst.mountDone)
		if mountCtx.Err() != nil {
			m.failPendingNativeMount(inst.surfaceID, inst, mountCtx.Err(), false)
			return
		}
		rpcCtx, cancel := context.WithTimeout(mountCtx, mountRPCTimeout)
		defer cancel()
		_, instGen, err := m.cfg.Runtime.MountUI(rpcCtx, inst.pluginID, pluginapi.UIMountRequest{
			SurfaceID: inst.surfaceID,
			SlotID:    inst.slotID,
			Kind:      inst.slot,
			SessionID: inst.sessionID,
			Context:   inst.initialContext,
			MountSeq:  inst.mountSeq,
		})
		if err != nil {
			m.failPendingNativeMount(inst.surfaceID, inst, err, true)
			return
		}
		m.commitPendingNativeMount(inst.surfaceID, inst, strings.TrimSpace(instGen))
	}()
}

func (m *Manager) failPendingNativeMount(surfaceID string, inst *nativeViewInstance, err error, report bool) {
	if m == nil || m.st == nil || inst == nil {
		return
	}
	cleaned := false
	m.mu.Lock()
	inst.mountErr = err
	inst.pendingEvents = nil
	if m.st.nativeInstances[surfaceID] == inst {
		delete(m.st.nativeInstances, surfaceID)
		clearSurfaceGesturesLocked(m.st, surfaceID)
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

func (m *Manager) commitPendingNativeMount(surfaceID string, inst *nativeViewInstance, instGen string) {
	if m == nil || m.st == nil || inst == nil {
		return
	}
	committed, delivered := false, false
	m.mu.Lock()
	if !m.st.closed && m.st.nativeInstances[surfaceID] == inst {
		inst.instanceGeneration = instGen
		inst.mountCommitted = true
		committed = true
		staged := inst.pendingEvents
		inst.pendingEvents = nil
		if len(staged) > 0 {
			if m.st.nativePayloads == nil {
				m.st.nativePayloads = map[string]nativeViewPayload{}
			}
			for _, ev := range staged {
				if ev.mountSeq != inst.mountSeq {
					continue
				}
				if !ev.trustedHost && (inst.instanceGeneration == "" || ev.instanceGeneration != inst.instanceGeneration) {
					continue
				}
				m.st.seq++
				m.st.nativePayloads[surfaceID] = nativeViewPayload{
					pluginID: inst.pluginID,
					topic:    ev.topic,
					raw:      ev.raw,
					seq:      m.st.seq,
				}
				delivered = true
			}
		}
	} else {
		inst.mountErr = context.Canceled
		inst.pendingEvents = nil
	}
	m.mu.Unlock()
	if committed || delivered {
		m.invalidate()
	}
}

// DispatchNativeViewEvent 按 (pluginID, instanceGeneration, SurfaceID, MountSeq) 精确核验并投递插件原生视图事件；
// 挂载尚在途时按 (instanceGeneration, mountSeq) 有界暂存并在提交成功后按序交付，严禁空 SurfaceID 广播或错代串投。
func (m *Manager) DispatchNativeViewEvent(pluginID, instanceGeneration string, body pluginapi.UIPublishBody) bool {
	pluginID = strings.TrimSpace(pluginID)
	instanceGeneration = strings.TrimSpace(instanceGeneration)
	surfaceID := strings.TrimSpace(body.SurfaceID)
	topic := strings.TrimSpace(body.Event)
	if m == nil || m.st == nil || pluginID == "" || instanceGeneration == "" || surfaceID == "" || body.MountSeq == 0 {
		return false
	}
	raw, ok := encodeNativeEventPayload(body.Payload)
	if !ok {
		return false
	}

	changed, accepted := false, false
	m.mu.Lock()
	if !m.st.closed {
		if inst := m.st.nativeInstances[surfaceID]; inst != nil && inst.pluginID == pluginID && body.MountSeq == inst.mountSeq {
			if !inst.mountCommitted {
				if len(inst.pendingEvents) >= maxPendingNativeEvents {
					inst.pendingEvents = inst.pendingEvents[1:]
				}
				inst.pendingEvents = append(inst.pendingEvents, pendingNativeEvent{
					instanceGeneration: instanceGeneration,
					mountSeq:           body.MountSeq,
					topic:              topic,
					raw:                raw,
				})
				accepted = true
			} else if inst.instanceGeneration != "" && inst.instanceGeneration == instanceGeneration {
				if m.st.nativePayloads == nil {
					m.st.nativePayloads = map[string]nativeViewPayload{}
				}
				m.st.seq++
				m.st.nativePayloads[surfaceID] = nativeViewPayload{
					pluginID: pluginID,
					topic:    topic,
					raw:      raw,
					seq:      m.st.seq,
				}
				changed, accepted = true, true
			}
		}
	}
	m.mu.Unlock()
	if changed {
		m.invalidate()
	}
	return accepted
}

// NotifyHostNativeViews 仅供受信任桌面宿主服务（如 sshhost/deskweb）按已挂载活跃实例的真实身份精准派发刷新通知，
// 绝不放宽插件事件入口 DispatchNativeViewEvent 的强校验边界。
func (m *Manager) NotifyHostNativeViews(pluginID, topic string, payload any) int {
	pluginID = strings.TrimSpace(pluginID)
	topic = strings.TrimSpace(topic)
	if m == nil || m.st == nil || pluginID == "" {
		return 0
	}
	raw, ok := encodeNativeEventPayload(payload)
	if !ok {
		return 0
	}
	delivered, changed := 0, false
	m.mu.Lock()
	if !m.st.closed {
		if m.st.nativePayloads == nil {
			m.st.nativePayloads = map[string]nativeViewPayload{}
		}
		for id, inst := range m.st.nativeInstances {
			if inst == nil || inst.pluginID != pluginID {
				continue
			}
			if !inst.mountCommitted {
				if len(inst.pendingEvents) >= maxPendingNativeEvents {
					inst.pendingEvents = inst.pendingEvents[1:]
				}
				inst.pendingEvents = append(inst.pendingEvents, pendingNativeEvent{
					mountSeq:    inst.mountSeq,
					topic:       topic,
					raw:         raw,
					trustedHost: true,
				})
				delivered++
				continue
			}
			m.st.seq++
			m.st.nativePayloads[id] = nativeViewPayload{
				pluginID: pluginID,
				topic:    topic,
				raw:      raw,
				seq:      m.st.seq,
			}
			delivered++
			changed = true
		}
	}
	m.mu.Unlock()
	if changed {
		m.invalidate()
	}
	return delivered
}

// NativeViewPayload 返回指定宿主原生视图最新一次经 ui.publish 推送的载荷副本与单调序号。
func (m *Manager) NativeViewPayload(surfaceID string) (json.RawMessage, uint64, bool) {
	surfaceID = strings.TrimSpace(surfaceID)
	if m == nil || m.st == nil || surfaceID == "" {
		return nil, 0, false
	}
	m.mu.RLock()
	ent, ok := m.st.nativePayloads[surfaceID]
	m.mu.RUnlock()
	if !ok || len(ent.raw) == 0 {
		return nil, 0, false
	}
	return bytes.Clone(ent.raw), ent.seq, true
}

// NativeViewPayloadSeq 零分配返回指定宿主原生视图最新实时载荷的单调序号，供高密度卡片订阅回调快速比对。
func (m *Manager) NativeViewPayloadSeq(surfaceID string) uint64 {
	surfaceID = strings.TrimSpace(surfaceID)
	if m == nil || m.st == nil || surfaceID == "" {
		return 0
	}
	m.mu.RLock()
	seq := m.st.nativePayloads[surfaceID].seq
	m.mu.RUnlock()
	return seq
}

// NativeViewMountSeq 返回指定宿主原生视图当前登记的单调 MountSeq，供宿主桥接与同步挂载对齐下界。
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

// SyncNativeViewMountSeq 将目标宿主原生视图的窗口归属与单调 MountSeq 同步推进至 max(cur, seq)；
// 序号前进时撤销旧暂存与旧手势，并异步重发新序号 MountUI 以同步宿主运行态与插件活跃序号。
func (m *Manager) SyncNativeViewMountSeq(surfaceID, windowID string, seq uint64) uint64 {
	surfaceID = strings.TrimSpace(surfaceID)
	windowID = strings.TrimSpace(windowID)
	if m == nil || m.st == nil || surfaceID == "" {
		return seq
	}
	var (
		cancelOld context.CancelFunc
		remount   *nativeViewInstance
		mountCtx  context.Context
	)
	m.mu.Lock()
	if inst := m.st.nativeInstances[surfaceID]; inst != nil {
		if windowID != "" {
			inst.windowID = windowID
		}
		if seq > inst.mountSeq {
			inst.pendingEvents = nil
			if m.cfg.Runtime != nil && !m.st.closed {
				baseCtx := m.lifeCtx
				if baseCtx == nil {
					baseCtx = context.Background()
				}
				var mountCancel context.CancelFunc
				mountCtx, mountCancel = context.WithCancel(baseCtx)
				cancelOld = inst.mountCancel
				next := *inst
				next.instanceGeneration = ""
				next.mountSeq = seq
				next.mountCancel = mountCancel
				next.mountDone = make(chan struct{})
				next.mountErr = nil
				next.mountCommitted = false
				m.st.nativeInstances[surfaceID] = &next
				remount = &next
			} else {
				inst.mountSeq = seq
			}
			clearSurfaceGesturesLocked(m.st, surfaceID)
		}
		seq = m.st.nativeInstances[surfaceID].mountSeq
	}
	if seq > m.st.mountSeq {
		m.st.mountSeq = seq
	}
	m.mu.Unlock()
	if cancelOld != nil {
		cancelOld()
	}
	if remount != nil {
		m.launchNativeMountAsync(remount, mountCtx)
	}
	return seq
}

// UnmountNativeView 按精确 (surfaceID, mountSeq) 拆除目标宿主原生视图实例、清理暂存/载荷/手势与元数据，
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
		inst.pendingEvents = nil
		delete(m.st.nativeInstances, surfaceID)
		delete(m.st.nativePayloads, surfaceID)
		clearSurfaceGesturesLocked(m.st, surfaceID)
		if clearSurfaceSlotMetaLocked(m.st, surfaceID) {
			m.slotMetaVer.Add(1)
		}
	}
	m.mu.Unlock()
	if removed == nil {
		return false
	}
	m.teardownNativeViewInstance(removed, firstNonEmptyStr(reason, "unmounted"))
	m.invalidate()
	return true
}

// UnmountNativeMatching 锁外执行断言并按精确 (surfaceID, mountSeq) 卸载匹配的宿主原生视图实例。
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

// ExecuteHostAction 执行来自宿主原生视图用户交互的受控宿主动作；
// 对需要手势令牌的敏感动作统一经宿主单源登记表签发并原子单次消费，拒绝任何未登记或伪造令牌。
func (m *Manager) ExecuteHostAction(ctx context.Context, pluginID, surfaceID string, act uischema.HostAction) (json.RawMessage, error) {
	pluginID = strings.TrimSpace(pluginID)
	surfaceID = strings.TrimSpace(surfaceID)
	if m == nil || m.st == nil || m.isClosed() {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "plugin ui manager closed")
	}
	if ctx == nil {
		ctx = m.lifeCtx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !act.Kind.Valid() {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unsupported host action")
	}
	if act.RequiresGesture() {
		instGen, mountSeq := m.nativeViewIdentitySnapshot(pluginID, surfaceID)
		target := strings.TrimSpace(act.Target)
		if strings.TrimSpace(act.GestureToken) == "" {
			tok, err := m.IssueGesture(pluginID, instGen, surfaceID, mountSeq, string(act.Kind), target)
			if err != nil {
				return nil, err
			}
			act.GestureToken = tok
		}
		if !m.ConsumeGesture(pluginID, instGen, surfaceID, mountSeq, string(act.Kind), target, act.GestureToken) {
			return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "invalid, expired, or already used gestureToken")
		}
	}
	if err := act.Validate(); err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
	}
	if metaRes, handled := m.applySlotMetaAction(pluginID, surfaceID, act); handled {
		if m.cfg.HostActionFn != nil {
			return m.cfg.HostActionFn(ctx, pluginID, act)
		}
		return marshalRaw(metaRes)
	}
	if m.cfg.HostActionFn == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "host action handler unavailable")
	}
	return m.cfg.HostActionFn(ctx, pluginID, act)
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
		}); err != nil {
			m.reportError(inst.pluginID, err)
		}
	}
}
