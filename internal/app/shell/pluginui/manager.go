// manager.go 实现隔离 HTML 插件 WebView 宿主管理器（Manager）、CallerPage 双向鉴权、
// window.plume 桥接路由与 HostAction 调度。
package pluginui

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/ui/tokens/theme"
)

const (
	minSurfaceHeight  float32 = 48
	maxSurfaceHeight  float32 = 2400
	defaultEntryPath          = "ui/index.html"
	mountRPCTimeout           = 5 * time.Second
	unmountRPCTimeout         = 2 * time.Second
	slotInvokeTimeout         = 5 * time.Second
)

var _ BridgeReceiver = (*Manager)(nil)

type managerState struct {
	closed, modalOccluded, mainModalOpen, settingsModalOpen, secondaryAboveSettings bool
	seq, mountSeq                                                                   uint64
	themeCSS, themeHash, bgColor, settingsBgColor                                   string
	instances                                                                       map[string]*surfaceInstance
	boundPages                                                                      map[*mygo.Page]pageBinding
	heights                                                                         map[string]float32
	gestures                                                                        map[string]gestureRecord
	gestureRates                                                                    map[string][]time.Time
	slotMeta                                                                        map[string]SlotMeta
	nativeMounts                                                                    map[string]nativeSlotMount
	mountBackoffs                                                                   map[string]mountRetryState
	nativeViews                                                                     map[NativeViewKey]NativeViewRenderer
	nativeInstances                                                                 map[string]*nativeViewInstance
	nativeClearSeq                                                                  map[string]uint64
	revokedInstanceGens                                                             map[string]map[string]uint64
	revokedGenSeq                                                                   uint64
	lastPanelMounts                                                                 map[string]panelMountIdentity
	termRelays                                                                      map[termRelayKey]*ptyRelay
	surfaceOverlays                                                                 map[string]surfaceOverlayState
	surfaceOverlayGuards                                                            map[string][]surfaceOverlayGuard
	viewCache                                                                       map[viewCacheKey]any
	flushWaiters                                                                    map[string]chan struct{}
	overlayGuardSeq                                                                 uint64
}

func newManagerState() *managerState {
	initialPal := theme.Compute(false, s.Color{}, 0.5)
	initialCSS := BuildPaletteCSS(initialPal)
	return &managerState{
		themeCSS: initialCSS, themeHash: hashThemeCSS(initialCSS),
		bgColor:         strings.ToLower(theme.ColorToHex(initialPal.Shell)),
		settingsBgColor: strings.ToLower(theme.ColorToHex(settingsCanvasColor(initialPal))),
		instances:       map[string]*surfaceInstance{}, boundPages: map[*mygo.Page]pageBinding{}, heights: map[string]float32{},
		gestures: map[string]gestureRecord{}, gestureRates: map[string][]time.Time{}, slotMeta: map[string]SlotMeta{},
		nativeMounts: map[string]nativeSlotMount{}, nativeViews: map[NativeViewKey]NativeViewRenderer{},
		nativeInstances: map[string]*nativeViewInstance{}, nativeClearSeq: map[string]uint64{},
		revokedInstanceGens: map[string]map[string]uint64{}, lastPanelMounts: map[string]panelMountIdentity{},
		termRelays: map[termRelayKey]*ptyRelay{}, surfaceOverlays: map[string]surfaceOverlayState{},
		surfaceOverlayGuards: map[string][]surfaceOverlayGuard{}, viewCache: map[viewCacheKey]any{},
	}
}

// Manager 统一管理隔离 HTML 插件 WebView 生命周期、双向页面鉴权、手势令牌、动态槽位元数据、LRU 回收与 Bridge 路由。
// 内部状态表 st 仅在构造期单次初始化，由非导出 mu sync.RWMutex 保护；严禁持锁调用 WebView 方法、RPC、外部回调或 uiNotif.Notify。
type Manager struct {
	cfg                   ManagerConfig
	lifeCtx               context.Context
	lifeCancel            context.CancelFunc
	nowFn                 func() time.Time
	nativeSlotGraceDur    time.Duration
	mu                    sync.RWMutex
	st                    *managerState
	uiNotif               uiNotifier
	slotMetaVer           atomic.Uint64
	nativeMountVer        atomic.Uint64
	mountSeqAtomic        atomic.Uint64
	onPanelMetaInvalidate atomic.Pointer[func()]
}

// NewManager 构造隔离 HTML 插件 WebView 宿主管理器。
func NewManager(cfg ManagerConfig) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{cfg: cfg, lifeCtx: ctx, lifeCancel: cancel, nowFn: time.Now, st: newManagerState()}
}

// BindProtocol 注册 plume-plugin-ui 自定义协议并将当前管理器绑定为活跃桥接接收者。
func (m *Manager) BindProtocol() {
	RegisterProtocol()
	SetBridgeReceiver(m)
}

// HasRuntime 报告管理器是否已注入外部插件运行时门面。
func (m *Manager) HasRuntime() bool { return m != nil && m.cfg.Runtime != nil }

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

func (m *Manager) now() time.Time {
	if m != nil && m.nowFn != nil {
		return m.nowFn()
	}
	return time.Now()
}

func (m *Manager) reportError(pluginID string, err error) {
	if err != nil && !errors.Is(err, context.Canceled) && m != nil && m.cfg.OnError != nil {
		m.cfg.OnError(pluginID, err)
	}
}

func (m *Manager) notifyErrorToast(label string, err error) {
	if err == nil || errors.Is(err, context.Canceled) || m == nil || m.cfg.OnErrorToast == nil {
		return
	}
	if prefix := strings.TrimSpace(label); prefix != "" {
		m.cfg.OnErrorToast(fmt.Sprintf("%s: %v", prefix, err))
		return
	}
	m.cfg.OnErrorToast(err.Error())
}

// UIVersion 返回管理器视觉相关状态（遮挡、尺寸、卸载、动态元数据）的递增版本号，供 1.0 Retained 视图订阅。
func (m *Manager) UIVersion() uint64 {
	if m == nil {
		return 0
	}
	return m.uiNotif.Version()
}

func (m *Manager) watchUI(c *ui.Context, fn func()) func() {
	if m == nil {
		return func() {}
	}
	return m.uiNotif.Watch(c, fn)
}

// SetOnPanelMetaInvalidate 注册仅驱动面板域刷新的窄回调，避免 SetSlotTitle 误广播插件全局域。
func (m *Manager) SetOnPanelMetaInvalidate(fn func()) {
	if m != nil {
		m.onPanelMetaInvalidate.Store(&fn)
	}
}

func (m *Manager) invalidate() { m.invalidateMeta(false) }

func (m *Manager) invalidateMeta(panelOnly bool) {
	if m == nil {
		return
	}
	m.uiNotif.Notify()
	if fn := m.onPanelMetaInvalidate.Load(); panelOnly && fn != nil && *fn != nil {
		(*fn)()
		return
	}
	if m.cfg.OnInvalidate != nil {
		m.cfg.OnInvalidate()
	}
}

// AuthorizeCallerPage 严格双向核验请求来源 *mygo.Page 是否归属指定 (pluginID, surfaceID) 的活跃隔离实例。
func (m *Manager) AuthorizeCallerPage(pluginID, surfaceID string, caller *mygo.Page) bool {
	pluginID, surfaceID = strings.TrimSpace(pluginID), strings.TrimSpace(surfaceID)
	if m == nil || m.st == nil || caller == nil || pluginID == "" || surfaceID == "" {
		return false
	}
	m.mu.RLock()
	if m.st.closed {
		m.mu.RUnlock()
		return false
	}
	bind, ok := m.st.boundPages[caller]
	if !ok || bind.pluginID != pluginID || bind.surfaceID != surfaceID {
		m.mu.RUnlock()
		return false
	}
	inst := m.st.instances[surfaceID]
	if inst == nil || inst.desc.PluginID != pluginID || inst.page != caller || inst.handle == nil {
		m.mu.RUnlock()
		return false
	}
	handle := inst.handle
	m.mu.RUnlock()
	// 因为严禁持锁调用 WebView 句柄方法，所以在解锁后再核验 IsDestroyed。
	return !handle.IsDestroyed()
}

// HandleBridgeCall 处理隔离页面发往 /__plume_bridge 的结构化桥接请求，先强校验页面归属并锁定精确挂载实例再路由。
func (m *Manager) HandleBridgeCall(ctx context.Context, pluginID, surfaceID string, caller *mygo.Page, req BridgeRequest) (json.RawMessage, error) {
	pluginID, surfaceID = strings.TrimSpace(pluginID), strings.TrimSpace(surfaceID)
	authInst, ok := m.authorizeCallerInstance(pluginID, surfaceID, caller)
	if !ok {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "unauthorized caller page")
	}
	if ctx == nil {
		ctx = m.lifeCtx
	}
	sid := m.resolveSessionID(surfaceID, req.SessionID)
	switch strings.TrimSpace(req.Kind) {
	case "remote.call":
		return m.handleRemoteCall(ctx, pluginID, surfaceID, sid, caller, authInst, req)
	case "settings.get":
		return m.handleKVBridge(ctx, pluginID, pluginapi.CapSettingsRead, "all", sid, req.Key, nil)
	case "settings.set":
		res, err := m.handleKVBridge(ctx, pluginID, pluginapi.CapSettingsWrite, "set", sid, req.Key, req.Value)
		if err != nil {
			return nil, err
		}
		var parsedVal any
		if val := bytes.TrimSpace(req.Value); len(val) > 0 && json.Valid(val) {
			_ = json.Unmarshal(val, &parsedVal)
		}
		m.DispatchHTMLEvent(pluginID, "", "settings", map[string]any{
			"key": strings.TrimSpace(req.Key), "value": parsedVal, "surfaceId": surfaceID,
		})
		return res, nil
	case "store.get":
		return m.handleKVBridge(ctx, pluginID, pluginapi.CapStoreRead, "list", sid, req.Key, nil)
	case "sessionStore.get":
		if sid == "" {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "sessionStore.get requires active sessionId")
		}
		return m.handleKVBridge(ctx, pluginID, pluginapi.CapSessionStoreRead, "list", sid, req.Key, nil)
	case "session.current":
		return marshalRaw(map[string]string{"sessionId": sid})
	case "resize":
		return m.handleResize(surfaceID, req.Height)
	case "surface.ready", "surface.flush_ack":
		return m.handleSurfaceLifecycleSignal(req.Kind, surfaceID, req.Target)
	case "host_action":
		return m.handleHostAction(ctx, pluginID, surfaceID, req)
	case "send":
		text := strings.TrimSpace(req.Text)
		if text == "" {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "send requires non-empty text")
		}
		return m.handleHostAction(ctx, pluginID, surfaceID, BridgeRequest{
			Action: string(uischema.HostActionSend), Target: sid, GestureToken: req.GestureToken,
			Payload: map[string]any{"text": text, "surfaceId": surfaceID, "sessionId": sid},
		})
	case "request.answer", "request.decline", "request.allowAuto":
		return m.handleRequestDecision(ctx, pluginID, surfaceID, req)
	default:
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, fmt.Sprintf("unsupported bridge kind %q", req.Kind))
	}
}

func (m *Manager) resolveSessionID(surfaceID, reqSessionID string) string {
	if s := strings.TrimSpace(reqSessionID); s != "" {
		return s
	}
	if m != nil && m.st != nil {
		m.mu.RLock()
		var descSessionID string
		if inst := m.st.instances[surfaceID]; inst != nil {
			descSessionID = inst.desc.SessionID
		}
		m.mu.RUnlock()
		if s := strings.TrimSpace(descSessionID); s != "" {
			return s
		}
	}
	if m != nil && m.cfg.SessionIDFn != nil {
		return strings.TrimSpace(m.cfg.SessionIDFn())
	}
	return ""
}

func (m *Manager) handleRemoteCall(
	ctx context.Context, pluginID, surfaceID, sid string, caller *mygo.Page, authInst *surfaceInstance, req BridgeRequest,
) (json.RawMessage, error) {
	if m.cfg.Runtime == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "plugin runtime unavailable")
	}
	method, args := strings.TrimSpace(req.Method), bytes.TrimSpace(req.Args)
	if method == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "remote.call requires non-empty method")
	}
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	} else if !json.Valid(args) {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "remote.call args must be valid JSON")
	}
	instGen, mountSeq, err := m.waitAuthorizedInstanceIdentity(ctx, pluginID, surfaceID, caller, authInst)
	if err != nil {
		return nil, err
	}
	resp, err := m.cfg.Runtime.InvokeUIRPC(ctx, pluginID, instGen, mountSeq, pluginapi.UIRPCRequest{
		SurfaceID: surfaceID, Method: method, SessionID: sid, Args: args,
	})
	if err != nil {
		m.reportError(pluginID, err)
		return nil, err
	}
	if len(bytes.TrimSpace(resp.Result)) == 0 {
		return json.RawMessage(`{}`), nil
	}
	return resp.Result, nil
}

func (m *Manager) handleKVBridge(ctx context.Context, pluginID string, cap pluginapi.Capability, defAction, sid, key string, value json.RawMessage) (json.RawMessage, error) {
	if m.cfg.Runtime == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "plugin runtime unavailable")
	}
	action, body, k := defAction, map[string]any{}, strings.TrimSpace(key)
	if defAction == "set" {
		val := bytes.TrimSpace(value)
		if k == "" || len(val) == 0 || !json.Valid(val) {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "settings.set requires key and valid JSON value")
		}
		body["key"], body["value"] = k, json.RawMessage(val)
	} else if k != "" {
		action, body["key"] = "get", k
	}
	if cap == pluginapi.CapSessionStoreRead {
		body["sessionId"] = sid
	}
	raw, err := marshalRaw(body)
	if err != nil {
		return nil, err
	}
	return m.cfg.Runtime.InvokeCapability(ctx, pluginID, cap, action, sid, raw)
}

func (m *Manager) handleResize(surfaceID string, rawHeight float64) (json.RawMessage, error) {
	if math.IsNaN(rawHeight) || math.IsInf(rawHeight, 0) || rawHeight <= 0 {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "resize requires positive finite height")
	}
	clamped := clampSurfaceHeight(float32(rawHeight))
	if m != nil && m.st != nil {
		m.mu.Lock()
		if !m.st.closed {
			m.st.heights[surfaceID] = clamped
			if inst := m.st.instances[surfaceID]; inst != nil {
				inst.height = clamped
			}
		}
		m.mu.Unlock()
	}
	if m.cfg.OnResize != nil {
		m.cfg.OnResize(surfaceID, clamped)
	}
	m.invalidate()
	return marshalRaw(map[string]any{"height": clamped})
}

func (m *Manager) handleHostAction(ctx context.Context, pluginID, surfaceID string, req BridgeRequest) (json.RawMessage, error) {
	act := uischema.HostAction{
		Kind: uischema.HostActionKind(strings.TrimSpace(req.Action)), Target: req.Target,
		Payload: req.Payload, GestureToken: strings.TrimSpace(req.GestureToken),
	}
	if !act.Kind.Valid() {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unsupported host action %q", act.Kind))
	}
	if act.Kind == uischema.HostActionSend {
		m.mu.RLock()
		inst := m.st.instances[surfaceID]
		allowed := inst != nil && inst.desc.PluginID == pluginID && isSendAllowedSlot(inst.desc.Slot)
		m.mu.RUnlock()
		if !allowed {
			return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "send action is only allowed from top-level conversation or request cards")
		}
	}
	if act.RequiresGesture() && act.GestureToken == "" {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("host action %q requires gestureToken", act.Kind))
	}
	if err := act.Validate(); err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
	}
	if act.RequiresGesture() {
		if err := m.consumeGestureToken(pluginID, surfaceID, act.GestureToken); err != nil {
			return nil, err
		}
	}
	if metaRes, handled, err := m.applySlotMetaAction(pluginID, surfaceID, act); handled {
		if err != nil {
			return nil, err
		}
		if m.cfg.HostActionFn != nil {
			return m.cfg.HostActionFn(ctx, pluginID, act)
		}
		return marshalRaw(metaRes)
	}
	if act.Kind == uischema.HostActionResize && act.Payload != nil {
		if h, ok := act.Payload["height"].(float64); ok {
			if res, err := m.handleResize(surfaceID, h); err != nil || m.cfg.HostActionFn == nil {
				return res, err
			}
		}
	}
	if m.cfg.HostActionFn == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "host action handler unavailable")
	}
	return m.cfg.HostActionFn(ctx, pluginID, act)
}

func clampSurfaceHeight(h float32) float32 { return min(maxSurfaceHeight, max(minSurfaceHeight, h)) }

func marshalRaw(v any) (json.RawMessage, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeHandlerError, err.Error())
	}
	return json.RawMessage(raw), nil
}

// NativeSurfaceSnapshot 是活跃内置原生视图挂载实例的只读身份快照，
// 供桌面宿主服务（如 sshhost、deskweb）按插件、槽位、会话或窗口精确查找目标表面。
type NativeSurfaceSnapshot struct {
	PluginID           string
	Slot               pluginapi.UISlotKind
	SlotID             string
	SurfaceID          string
	InstanceGeneration string
	SessionID          string
	OwnerSessionID     string
	PaneID             string
	WindowID           string
	MountSeq           uint64
	TabID              int
	MountCommitted     bool
}

// ActiveNativeSurfaces 返回指定插件当前全部活跃挂载原生视图的只读快照；pluginID 为空时返回全部活跃原生视图。
func (m *Manager) ActiveNativeSurfaces(pluginID string) []NativeSurfaceSnapshot {
	if m == nil || m.st == nil {
		return nil
	}
	pid := strings.TrimSpace(pluginID)
	m.mu.RLock()
	if m.st.closed || len(m.st.nativeInstances) == 0 {
		m.mu.RUnlock()
		return nil
	}
	out := make([]NativeSurfaceSnapshot, 0, len(m.st.nativeInstances))
	for _, inst := range m.st.nativeInstances {
		if inst == nil || (pid != "" && inst.pluginID != pid) {
			continue
		}
		out = append(out, NativeSurfaceSnapshot{
			PluginID:           inst.pluginID,
			Slot:               inst.slot,
			SlotID:             inst.slotID,
			SurfaceID:          inst.surfaceID,
			InstanceGeneration: inst.instanceGeneration,
			SessionID:          inst.sessionID,
			OwnerSessionID:     inst.ownerSessionID,
			PaneID:             inst.paneID,
			WindowID:           inst.windowID,
			MountSeq:           inst.mountSeq,
			TabID:              inst.tabID,
			MountCommitted:     inst.mountCommitted,
		})
	}
	m.mu.RUnlock()
	slices.SortFunc(out, func(a, b NativeSurfaceSnapshot) int {
		return cmp.Or(
			cmp.Compare(a.PluginID, b.PluginID),
			cmp.Compare(a.SurfaceID, b.SurfaceID),
			cmp.Compare(a.MountSeq, b.MountSeq),
		)
	})
	return out
}

// DispatchNativeViewEvent 按 (pluginID, instanceGeneration, SurfaceID, MountSeq, Revision) 精确核验并投递插件原生视图事件；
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

	var toWake []*nativeEventSubscriber
	accepted := false
	m.mu.Lock()
	if !m.st.closed {
		if inst := m.st.nativeInstances[surfaceID]; inst != nil && inst.pluginID == pluginID && body.MountSeq == inst.mountSeq {
			if !inst.mountCommitted {
				inst.pendingEvents = appendBoundedPending(inst.pendingEvents, pendingNativeEvent{
					instanceGeneration: instanceGeneration,
					mountSeq:           body.MountSeq,
					revision:           body.Revision,
					topic:              topic,
					raw:                raw,
				})
				accepted = true
			} else if inst.instanceGeneration != "" && inst.instanceGeneration == instanceGeneration {
				staleRev := false
				if body.Revision > 0 {
					if inst.pluginTopicRev == nil {
						inst.pluginTopicRev = map[string]uint64{}
					}
					if body.Revision <= inst.pluginTopicRev[topic] {
						staleRev = true
					} else {
						inst.pluginTopicRev[topic] = body.Revision
					}
				}
				if !staleRev {
					toWake = enqueueNativeEventsLocked(inst, nativeEventItem{topic: topic, raw: raw})
					accepted = true
				}
			}
		}
	}
	m.mu.Unlock()
	m.wakeNativeSubscribers(toWake)
	return accepted
}

// DispatchHostNativeViewEvent 供受信任桌面宿主服务（如 sshhost/deskweb）按精确 (surfaceID, slotID)
// 投递定向刷新通知；宿主版本计数独立于插件发布，且表面未挂载时绝不缓存待执行指令。
func (m *Manager) DispatchHostNativeViewEvent(surfaceID, slotID, event string, payload json.RawMessage) bool {
	surfaceID = strings.TrimSpace(surfaceID)
	slotID = strings.TrimSpace(slotID)
	event = strings.TrimSpace(event)
	if m == nil || m.st == nil || surfaceID == "" || event == "" {
		return false
	}
	raw, ok := encodeNativeEventPayload(payload)
	if !ok {
		return false
	}

	var toWake []*nativeEventSubscriber
	accepted := false
	m.mu.Lock()
	if !m.st.closed {
		if inst := m.st.nativeInstances[surfaceID]; inst != nil && (slotID == "" || inst.slotID == slotID) {
			if inst.hostTopicRev == nil {
				inst.hostTopicRev = map[string]uint64{}
			}
			rev := inst.hostTopicRev[event] + 1
			inst.hostTopicRev[event] = rev
			if !inst.mountCommitted {
				inst.pendingEvents = appendBoundedPending(inst.pendingEvents, pendingNativeEvent{
					mountSeq:    inst.mountSeq,
					revision:    rev,
					topic:       event,
					raw:         raw,
					trustedHost: true,
				})
			} else {
				toWake = enqueueNativeEventsLocked(inst, nativeEventItem{topic: event, raw: raw})
			}
			accepted = true
		}
	}
	m.mu.Unlock()
	m.wakeNativeSubscribers(toWake)
	return accepted
}

func detachNativeViewLocked(st *managerState, surfaceID string, inst *nativeViewInstance, slotMetaVer *atomic.Uint64, clearSlotMeta bool) {
	closeNativeSubscribersLocked(inst)
	inst.pendingEvents = nil
	inst.readyEvents = nil
	delete(st.nativeInstances, surfaceID)
	clearSurfaceGesturesLocked(st, surfaceID)
	clearSurfaceOverlaysLocked(st, surfaceID)
	if clearSlotMeta && clearSurfaceSlotMetaLocked(st, surfaceID) {
		slotMetaVer.Add(1)
	}
}

// ReleaseNativeViewMount 递减指定 (surfaceID, mountSeq) 原生视图的 UI 作用域引用计数；
// 当父级 DynamicOn 先建新域再清旧域复用同一实例时仅减计数保持存活，仅在引用归零时拆除实例并发送 UnmountUI。
// 普通切标签卸载不清理 SlotMeta，以保留后台侧聊/预览/浏览器的动态标题与未读圆点。
func (m *Manager) ReleaseNativeViewMount(surfaceID string, mountSeq uint64, reason string) bool {
	surfaceID = strings.TrimSpace(surfaceID)
	if m == nil || m.st == nil || surfaceID == "" || mountSeq == 0 {
		return false
	}
	var removed *nativeViewInstance
	var matched bool
	m.mu.Lock()
	if inst := m.st.nativeInstances[surfaceID]; inst != nil && inst.mountSeq == mountSeq {
		matched = true
		if inst.uiRefs > 1 {
			inst.uiRefs--
		} else {
			inst.uiRefs = 0
			removed = inst
			detachNativeViewLocked(m.st, surfaceID, inst, &m.slotMetaVer, false)
		}
	}
	m.mu.Unlock()
	if removed == nil {
		return matched
	}
	m.teardownNativeViewInstance(removed, firstNonEmptyStr(reason, "unmounted"))
	m.invalidate()
	return true
}
