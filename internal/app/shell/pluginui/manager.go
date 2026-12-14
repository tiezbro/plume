// manager.go 实现隔离 HTML 插件 WebView 宿主管理器（Manager）、CallerPage 双向鉴权、
// window.plume 桥接路由与 HostAction 调度。
package pluginui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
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
	themeCSS, themeHash, bgColor                                                    string
	instances                                                                       map[string]*surfaceInstance
	boundPages                                                                      map[*mygo.Page]pageBinding
	heights                                                                         map[string]float32
	gestures                                                                        map[string]gestureRecord
	cmdGestures                                                                     map[uint64]cmdGestureGrant
	gestureRates                                                                    map[string][]time.Time
	slotMeta                                                                        map[string]SlotMeta
	nativeMounts                                                                    map[string]string
	nativeViews                                                                     map[NativeViewKey]NativeViewRenderer
	nativeInstances                                                                 map[string]*nativeViewInstance
	nativePayloads                                                                  map[string]nativeViewPayload
	termRelays                                                                      map[termRelayKey]*ptyRelay
}

func newManagerState() *managerState {
	initialPal := theme.Compute(false, s.Color{}, 0.5)
	initialCSS := BuildPaletteCSS(initialPal)
	nativeViews := map[NativeViewKey]NativeViewRenderer{}
	registerBuiltinNativeViews(nativeViews)
	return &managerState{
		themeCSS: initialCSS, themeHash: hashThemeCSS(initialCSS), bgColor: strings.ToLower(theme.ColorToHex(initialPal.Shell)),
		instances: map[string]*surfaceInstance{}, boundPages: map[*mygo.Page]pageBinding{}, heights: map[string]float32{},
		gestures: map[string]gestureRecord{}, gestureRates: map[string][]time.Time{}, slotMeta: map[string]SlotMeta{}, nativeMounts: map[string]string{},
		nativeViews: nativeViews, nativeInstances: map[string]*nativeViewInstance{}, nativePayloads: map[string]nativeViewPayload{},
		termRelays: map[termRelayKey]*ptyRelay{},
	}
}

// Manager 统一管理隔离 HTML 插件 WebView 生命周期、双向页面鉴权、手势令牌、动态槽位元数据、LRU 回收与 Bridge 路由。
// 内部状态表 st 仅在构造期单次初始化，由非导出 mu sync.RWMutex 保护；严禁持锁调用 WebView 方法、RPC、外部回调或 uiNotif.Notify。
type Manager struct {
	cfg            ManagerConfig
	lifeCtx        context.Context
	lifeCancel     context.CancelFunc
	nowFn          func() time.Time
	mu             sync.RWMutex
	st             *managerState
	uiNotif        uiNotifier
	slotMetaVer    atomic.Uint64
	nativeMountVer atomic.Uint64
}

// NewManager 构造隔离 HTML 插件 WebView 宿主管理器。
func NewManager(cfg ManagerConfig) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{
		cfg:        cfg,
		lifeCtx:    ctx,
		lifeCancel: cancel,
		nowFn:      time.Now,
		st:         newManagerState(),
	}
}

// BindProtocol 注册 plume-plugin-ui 自定义协议并将当前管理器绑定为活跃桥接接收者。
func (m *Manager) BindProtocol() {
	RegisterProtocol()
	SetBridgeReceiver(m)
}

// HasRuntime 报告管理器是否已注入外部插件运行时门面。
func (m *Manager) HasRuntime() bool { return m != nil && m.cfg.Runtime != nil }

// ClearNativeMounts 在插件实例意外退出或空闲回收后清理其原生槽位与宿主原生视图挂载去重标记，使可见槽位自动重新触发 MountUI。
func (m *Manager) ClearNativeMounts(pluginID string) {
	if m == nil || m.st == nil || pluginID == "" {
		return
	}
	var cancelled []context.CancelFunc
	var stoppedRelays []*ptyRelay
	m.mu.Lock()
	clearedMounts := clearPluginNativeMountsLocked(m.st, pluginID)
	changed := clearedMounts
	if clearedMounts {
		m.nativeMountVer.Add(1)
	}
	for id, inst := range m.st.nativeInstances {
		if inst != nil && inst.pluginID == pluginID {
			if inst.mountCancel != nil {
				cancelled = append(cancelled, inst.mountCancel)
			}
			inst.pendingEvents = nil
			delete(m.st.nativeInstances, id)
			clearSurfaceGesturesLocked(m.st, id)
			changed = true
		}
	}
	for rk, rl := range m.st.termRelays {
		if rk.pluginID == pluginID {
			stoppedRelays = append(stoppedRelays, rl)
			delete(m.st.termRelays, rk)
		}
	}
	m.mu.Unlock()
	for _, rl := range stoppedRelays {
		rl.stop()
	}
	for _, cancel := range cancelled {
		cancel()
	}
	if changed {
		m.invalidate()
	}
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

func (m *Manager) invalidate() {
	if m == nil {
		return
	}
	m.uiNotif.Notify()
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

// HandleBridgeCall 处理隔离页面发往 /__plume_bridge 的结构化桥接请求，先强校验页面归属再按动作路由。
func (m *Manager) HandleBridgeCall(ctx context.Context, pluginID, surfaceID string, caller *mygo.Page, req BridgeRequest) (json.RawMessage, error) {
	pluginID, surfaceID = strings.TrimSpace(pluginID), strings.TrimSpace(surfaceID)
	if !m.AuthorizeCallerPage(pluginID, surfaceID, caller) {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "unauthorized caller page")
	}
	if ctx == nil {
		ctx = m.lifeCtx
	}
	sid := m.resolveSessionID(surfaceID, req.SessionID)
	switch strings.TrimSpace(req.Kind) {
	case "remote.call":
		return m.handleRemoteCall(ctx, pluginID, surfaceID, sid, req)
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

func (m *Manager) handleRemoteCall(ctx context.Context, pluginID, surfaceID, sid string, req BridgeRequest) (json.RawMessage, error) {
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
	instGen, mountSeq, _, err := m.WaitSurfaceIdentity(ctx, pluginID, surfaceID)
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
	if metaRes, handled := m.applySlotMetaAction(pluginID, surfaceID, act); handled {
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

type termRelayKey struct {
	pluginID string
	connID   string
}

type relayConn struct {
	TerminalConn
	*io.PipeReader
}

func (c relayConn) Read(p []byte) (int, error) { return c.PipeReader.Read(p) }
func (c relayConn) Close() error               { return c.PipeReader.Close() }

type ptyRelay struct {
	attachCh chan *io.PipeWriter
	stopCh   chan struct{}
	stopOnce sync.Once
	exited   chan struct{}
}

func (r *ptyRelay) stop() {
	if r != nil {
		r.stopOnce.Do(func() { close(r.stopCh) })
	}
}

func (r *ptyRelay) isDead() bool {
	if r == nil {
		return true
	}
	select {
	case <-r.stopCh:
		return true
	case <-r.exited:
		return true
	default:
		return false
	}
}

// borrowTermRelay 在 Manager 级为活跃 (pluginID, connectionID) 复用唯一 PTY 读泵并交接新管道，
// 避免视图卸载重挂载或显隐切换重复起读协程抢读丢字节，且关闭视图端绝不误关底层 SSH PTY。
func (m *Manager) borrowTermRelay(pluginID, connID string, pty TerminalConn) TerminalConn {
	if m == nil || m.st == nil || pty == nil {
		return pty
	}
	key := termRelayKey{pluginID: strings.TrimSpace(pluginID), connID: strings.TrimSpace(connID)}
	pr, pw := io.Pipe()
	var stalePW *io.PipeWriter
	var started *ptyRelay

	m.mu.Lock()
	if m.st.closed {
		m.mu.Unlock()
		// 管理器已关闭时立即关闭新管道两端，防止调用方悬空等待。
		_ = pw.Close()
		_ = pr.Close()
		return relayConn{TerminalConn: pty, PipeReader: pr}
	}
	if m.st.termRelays == nil {
		m.st.termRelays = map[termRelayKey]*ptyRelay{}
	}
	r := m.st.termRelays[key]
	if r.isDead() {
		r = &ptyRelay{
			attachCh: make(chan *io.PipeWriter, 1),
			stopCh:   make(chan struct{}),
			exited:   make(chan struct{}),
		}
		m.st.termRelays[key] = r
		started = r
	}
	select {
	case stalePW = <-r.attachCh:
	default:
	}
	r.attachCh <- pw
	m.mu.Unlock()

	if stalePW != nil {
		// 回收尚未被读泵接管的旧写入端，避免悬空管道。
		_ = stalePW.Close()
	}
	if started != nil {
		go m.runPTYRelay(key, started, pty)
	}
	return relayConn{TerminalConn: pty, PipeReader: pr}
}

// releaseTermRelay 在连接断开、租约撤销或主动断连时注销指定连接的 PTY 读泵并唤醒退出。
func (m *Manager) releaseTermRelay(pluginID, connID string) {
	if m == nil || m.st == nil {
		return
	}
	key := termRelayKey{pluginID: strings.TrimSpace(pluginID), connID: strings.TrimSpace(connID)}
	m.mu.Lock()
	r := m.st.termRelays[key]
	delete(m.st.termRelays, key)
	m.mu.Unlock()
	r.stop()
}

func (m *Manager) runPTYRelay(key termRelayKey, r *ptyRelay, src TerminalConn) {
	var pw *io.PipeWriter
	defer func() {
		// 先在锁内关闭 exited 并摘表，阻止并发 borrowTermRelay 继续向 attachCh 投递新写入端，再彻底排空关闭管道。
		m.mu.Lock()
		close(r.exited)
		if m.st != nil && m.st.termRelays[key] == r {
			delete(m.st.termRelays, key)
		}
		m.mu.Unlock()
		if pw != nil {
			// 退出清理阶段关闭幂等，忽略重复关闭错误。
			_ = pw.Close()
		}
		select {
		case next := <-r.attachCh:
			if next != nil {
				// 排空尚未交接的写入端，确保对端终端读协程立即收到 EOF 退出。
				_ = next.Close()
			}
		default:
		}
	}()
	for buf := make([]byte, 4096); ; {
		n, err := src.Read(buf)
		for off := 0; off < n; {
			if pw == nil {
				select {
				case pw = <-r.attachCh:
				case <-r.stopCh:
					return
				case <-m.lifeCtx.Done():
					return
				}
			}
			w, werr := pw.Write(buf[off:n])
			if off += w; werr != nil {
				// 对端视图已解绑关闭读取端，丢弃旧写入端并保序等待下一次视图重附着。
				_ = pw.Close()
				pw = nil
			}
		}
		if err != nil {
			return
		}
	}
}
