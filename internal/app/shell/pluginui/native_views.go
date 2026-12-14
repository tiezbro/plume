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

type nativeViewInstance struct {
	pluginID, generation, slotID, surfaceID, sessionID string
	slot                                               pluginapi.UISlotKind
	kind                                               pluginapi.NativeViewKind
	initialContext                                     json.RawMessage
	mountCancel                                        context.CancelFunc
	mountSeq                                           uint64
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
	initCtx := bytes.Clone(bytes.TrimSpace(nvCtx.InitialContext))

	baseCtx := m.lifeCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	var (
		mountSeq uint64
		staleOld *nativeViewInstance
		mountCtx context.Context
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
		mountSeq = existing.mountSeq
		m.mu.Unlock()
		return mountSeq, true
	}
	if existing := m.st.nativeInstances[surfaceID]; existing != nil {
		staleOld = existing
		delete(m.st.nativeInstances, surfaceID)
	}
	var mountCancel context.CancelFunc
	mountCtx, mountCancel = context.WithCancel(baseCtx)
	m.st.mountSeq++
	mountSeq = m.st.mountSeq
	m.st.nativeInstances[surfaceID] = &nativeViewInstance{
		pluginID:       pluginID,
		generation:     gen,
		slotID:         slotID,
		surfaceID:      surfaceID,
		sessionID:      sid,
		slot:           nvCtx.Slot,
		kind:           nvCtx.Kind,
		initialContext: initCtx,
		mountCancel:    mountCancel,
		mountSeq:       mountSeq,
	}
	m.mu.Unlock()

	if staleOld != nil {
		m.teardownNativeViewInstance(staleOld, "replaced")
	}
	if m.cfg.Runtime != nil {
		go func() {
			if mountCtx.Err() != nil {
				return
			}
			rpcCtx, cancel := context.WithTimeout(mountCtx, mountRPCTimeout)
			defer cancel()
			if _, err := m.cfg.Runtime.MountUI(rpcCtx, pluginID, pluginapi.UIMountRequest{
				SurfaceID: surfaceID,
				SlotID:    slotID,
				Kind:      nvCtx.Slot,
				SessionID: sid,
				Context:   initCtx,
				MountSeq:  mountSeq,
			}); err != nil {
				m.reportError(pluginID, err)
			}
		}()
	}
	return mountSeq, true
}

// DispatchNativeViewEvent 将插件经 ui.publish 推送的实时载荷写入目标原生视图状态并触发 uiNotif.Notify 增量刷新。
// 当 surfaceID 为空时广播给该插件全部已挂载的宿主原生视图实例。
func (m *Manager) DispatchNativeViewEvent(pluginID, surfaceID, topic string, payload any) bool {
	pluginID = strings.TrimSpace(pluginID)
	surfaceID = strings.TrimSpace(surfaceID)
	topic = strings.TrimSpace(topic)
	if m == nil || m.st == nil || pluginID == "" {
		return false
	}
	raw, ok := encodeNativeEventPayload(payload)
	if !ok {
		return false
	}

	changed := false
	m.mu.Lock()
	if !m.st.closed {
		if m.st.nativePayloads == nil {
			m.st.nativePayloads = map[string]nativeViewPayload{}
		}
		if surfaceID != "" {
			// EnsureNativeViewMounted 在发起 MountUI 前已同步登记原生实例；严格拒绝未挂载或已卸载视图的迟到事件，防止载荷表泄漏。
			if inst := m.st.nativeInstances[surfaceID]; inst != nil && inst.pluginID == pluginID {
				m.st.seq++
				m.st.nativePayloads[surfaceID] = nativeViewPayload{
					pluginID: pluginID,
					topic:    topic,
					raw:      raw,
					seq:      m.st.seq,
				}
				changed = true
			}
		} else {
			for id, inst := range m.st.nativeInstances {
				if inst != nil && inst.pluginID == pluginID {
					m.st.seq++
					m.st.nativePayloads[id] = nativeViewPayload{
						pluginID: pluginID,
						topic:    topic,
						raw:      raw,
						seq:      m.st.seq,
					}
					changed = true
				}
			}
		}
	}
	m.mu.Unlock()
	if changed {
		m.invalidate()
	}
	return changed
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

// SyncNativeViewMountSeq 将目标宿主原生视图与 Manager 的单调 MountSeq 推进至 max(cur, seq)，
// 确保移窗/弹出递增后 CleanupPanelTab -> UnmountNativeView -> UnmountUI 携带最新 MountSeq 不被插件侧旧围栏拒收。
func (m *Manager) SyncNativeViewMountSeq(surfaceID string, seq uint64) uint64 {
	surfaceID = strings.TrimSpace(surfaceID)
	if m == nil || m.st == nil || surfaceID == "" {
		return seq
	}
	m.mu.Lock()
	if inst := m.st.nativeInstances[surfaceID]; inst != nil {
		if seq > inst.mountSeq {
			inst.mountSeq = seq
		}
		seq = inst.mountSeq
	}
	if seq > m.st.mountSeq {
		m.st.mountSeq = seq
	}
	m.mu.Unlock()
	return seq
}

// UnmountNativeView 主动卸载单个宿主原生视图实例、清理实时载荷与元数据并携带原 MountSeq 通知后端 UnmountUI。
func (m *Manager) UnmountNativeView(surfaceID, reason string) bool {
	surfaceID = strings.TrimSpace(surfaceID)
	if m == nil || m.st == nil || surfaceID == "" {
		return false
	}
	var removed *nativeViewInstance
	var hadPayload bool
	m.mu.Lock()
	if inst := m.st.nativeInstances[surfaceID]; inst != nil {
		removed = inst
		delete(m.st.nativeInstances, surfaceID)
	}
	if _, ok := m.st.nativePayloads[surfaceID]; ok {
		hadPayload = true
		delete(m.st.nativePayloads, surfaceID)
	}
	if removed != nil {
		clearSurfaceGesturesLocked(m.st, surfaceID)
		if clearSurfaceSlotMetaLocked(m.st, surfaceID) {
			m.slotMetaVer.Add(1)
		}
	}
	m.mu.Unlock()
	if removed != nil {
		m.teardownNativeViewInstance(removed, firstNonEmptyStr(reason, "unmounted"))
	}
	if removed != nil || hadPayload {
		m.invalidate()
		return true
	}
	return false
}

// ExecuteHostAction 执行来自宿主原生视图用户交互的受控宿主动作；
// 对需要手势令牌的敏感动作自动签发加密随机一次性令牌并通过完整 uischema 校验后转发 HostActionFn。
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
	if act.RequiresGesture() && strings.TrimSpace(act.GestureToken) == "" {
		// 因为点击直接来自宿主原生 MyGo 控件（非隔离 WebView 脚本），所以由宿主当场签发合规加密手势令牌。
		tok, err := generateHostGestureToken()
		if err != nil {
			return nil, err
		}
		act.GestureToken = tok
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
		if err := m.cfg.Runtime.UnmountUI(ctx, inst.pluginID, pluginapi.UIUnmountBody{
			SurfaceID: inst.surfaceID,
			Reason:    reason,
			MountSeq:  inst.mountSeq,
		}); err != nil {
			m.reportError(inst.pluginID, err)
		}
	}
}

func encodeNativeEventPayload(payload any) (json.RawMessage, bool) {
	if payload == nil {
		return json.RawMessage(`{}`), true
	}
	switch v := payload.(type) {
	case json.RawMessage:
		trimmed := bytes.TrimSpace(v)
		if len(trimmed) == 0 {
			return json.RawMessage(`{}`), true
		}
		if !json.Valid(trimmed) {
			return nil, false
		}
		return bytes.Clone(trimmed), true
	case []byte:
		trimmed := bytes.TrimSpace(v)
		if len(trimmed) == 0 {
			return json.RawMessage(`{}`), true
		}
		if !json.Valid(trimmed) {
			return nil, false
		}
		return bytes.Clone(trimmed), true
	default:
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, false
		}
		return json.RawMessage(raw), true
	}
}
