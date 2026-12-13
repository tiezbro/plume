// slot.go 实现单台 MCP 服务的连接槽状态机：
// 指数退避重连（0.5s→30s 最多 8 次）、30s 稳定期清零重试计数、15s 重连宽限保留工具清单以及动态清单变更同步。
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"plume/internal/core/agent/runtime/mcp/content"
	"plume/internal/core/agent/runtime/mcp/oauth"
	"plume/internal/core/agent/runtime/mcp/store"
	"plume/internal/core/agent/runtime/mcp/transport"
)

type activeCall struct {
	sessionID  string
	callID     string
	ctx        context.Context
	overlapped bool
}

type slot struct {
	mu             sync.Mutex
	elicitMu       sync.Mutex
	server         ServerConfig
	launchKey      string
	shared         bool
	state          ServerState
	generation     uint64
	client         *transport.Client
	tools          []transport.RawTool
	prompts        []content.PromptTemplate
	toolsPreserved bool
	errMsg         string
	stderr         []string
	secrets        []string
	missing        []string
	loginReason    LoginReason
	attempt        int
	connectedAt    time.Time
	retryTimer     Timer
	graceTimer     Timer
	stateCh        chan struct{}
	activeCalls    map[*activeCall]struct{}
	danglingCalls  map[*activeCall]struct{}
	detached       bool
	connectCancel  context.CancelFunc
}

func newSlot(server ServerConfig, launchKey string, shared bool) *slot {
	return &slot{
		server:        server.Clone(),
		launchKey:     launchKey,
		shared:        shared,
		state:         StateConnecting,
		stateCh:       make(chan struct{}),
		activeCalls:   make(map[*activeCall]struct{}),
		danglingCalls: make(map[*activeCall]struct{}),
	}
}

// detach 将槽位标记为不可逆终态，阻止并发 startSlot/restartSlot/slotForCall 复活僵尸子进程。
// 可在持有 m.mu 时安全调用（严格遵守 m.mu -> sl.mu 单向锁序），仅执行纯内存状态标记不触发阻塞 IO。
func (s *slot) detach() {
	s.mu.Lock()
	s.detached = true
	s.generation++
	s.cancelTimersLocked()
	s.mu.Unlock()
}

func (s *slot) setStateLocked(next ServerState) {
	s.state = next
	if s.stateCh != nil {
		close(s.stateCh)
		s.stateCh = make(chan struct{})
	}
}

func (s *slot) cancelTimersLocked() {
	if s.retryTimer != nil {
		s.retryTimer.Stop()
		s.retryTimer = nil
	}
	if s.graceTimer != nil {
		s.graceTimer.Stop()
		s.graceTimer = nil
	}
}

func (m *Manager) stopSlot(sl *slot, next ServerState) {
	sl.mu.Lock()
	if sl.detached && next != StateDisabled {
		next = StateDisabled
	}
	sl.generation++
	sl.cancelTimersLocked()
	cancel := sl.connectCancel
	sl.connectCancel = nil
	client := sl.client
	sl.client = nil
	hadTools := len(sl.tools) > 0
	sl.tools = nil
	sl.prompts = nil
	sl.toolsPreserved = false
	sl.attempt = 0
	sl.danglingCalls = make(map[*activeCall]struct{})
	sl.setStateLocked(next)
	isShared := sl.shared
	sl.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if client != nil {
		_ = client.Close() // 停止槽位时关闭旧客户端释放子进程或网络连接，忽略重复关闭错误
	}
	if isShared && hadTools {
		m.rebuildTools()
	}
}

func (m *Manager) restartSlot(sl *slot) {
	sl.mu.Lock()
	detached := sl.detached
	sl.mu.Unlock()
	if detached {
		m.stopSlot(sl, StateDisabled)
		return
	}
	m.stopSlot(sl, StateConnecting)
	m.mu.RLock()
	closed := m.closed
	m.mu.RUnlock()
	if closed {
		return
	}
	sl.mu.Lock()
	detached = sl.detached
	sl.mu.Unlock()
	if detached {
		return
	}
	m.startSlot(sl)
}

func (m *Manager) startSlot(sl *slot) {
	// 严格遵循 m.mu -> sl.mu 单向锁序，杜绝与 Sync/slotForCall 的 AB-BA 死锁。
	m.mu.RLock()
	if m.closed {
		m.mu.RUnlock()
		return
	}
	sl.mu.Lock()
	if sl.detached {
		sl.mu.Unlock()
		m.mu.RUnlock()
		return
	}
	sl.generation++
	gen := sl.generation
	declared := sl.server.Clone()
	isShared := sl.shared
	if sl.attempt > 0 {
		sl.setStateLocked(StateReconnecting)
	} else {
		sl.errMsg = ""
		sl.setStateLocked(StateConnecting)
	}
	sl.stderr = nil
	sl.missing = nil
	sl.loginReason = ""
	connectCtx, connectCancel := context.WithTimeout(context.Background(), m.connectTimeout)
	sl.connectCancel = connectCancel
	sl.mu.Unlock()
	m.mu.RUnlock()

	defer connectCancel()

	isStale := func() bool {
		m.mu.RLock()
		c := m.closed
		m.mu.RUnlock()
		if c {
			return true
		}
		sl.mu.Lock()
		stale := sl.detached || sl.generation != gen
		sl.mu.Unlock()
		return stale
	}

	var baseEnv []string
	var envMap map[string]string
	if declared.Transport == TransportStdio || len(store.PlaceholdersOf(declared)) > 0 {
		baseEnv = m.baseEnvSlice()
		envMap = store.EnvSliceToMap(baseEnv)
	}
	missing := store.MissingFor(declared, envMap)
	if len(missing) > 0 {
		sl.mu.Lock()
		if !sl.detached && sl.generation == gen {
			sl.missing = missing
			sl.attempt = 0
			sl.tools = nil
			sl.toolsPreserved = false
			sl.setStateLocked(StateMissing)
		}
		sl.mu.Unlock()
		if isShared {
			m.rebuildTools()
		}
		return
	}

	resolved := store.ResolveServer(declared, envMap)
	secrets := store.SecretValues(declared, envMap)

	sl.mu.Lock()
	if !sl.detached && sl.generation == gen {
		sl.secrets = append([]string(nil), secrets...)
	}
	sl.mu.Unlock()

	var auth *oauth.Authorizer
	target := oauthTarget(resolved)
	if oauth.UsesOAuth(target.Transport, target.Headers) {
		auth = oauth.NewAuthorizer(m.oauthStore, target, nil, m.refresher, m.clock.Now)
		auth.SetWarn(m.warnf)
	}

	onStderr := func(line string) {
		sl.mu.Lock()
		if !sl.detached && sl.generation == gen {
			sl.stderr = append(sl.stderr, line)
			if len(sl.stderr) > transport.MaxStderrLines {
				sl.stderr = append([]string(nil), sl.stderr[len(sl.stderr)-transport.MaxStderrLines:]...)
			}
		}
		sl.mu.Unlock()
	}

	factory := m.opts.TransportFactory
	if resolved.ManagedBy == store.ManagedByPlugin {
		m.mu.RLock()
		factory = m.pluginTransportFactory
		m.mu.RUnlock()
		if factory == nil {
			m.handleConnectFailure(sl, gen, isShared, errors.New("plugin MCP transport is unavailable"))
			return
		}
	}
	if factory == nil {
		factory = defaultTransportFor
	}
	tr, err := factory(resolved, baseEnv, secrets, onStderr, auth)
	if err != nil {
		m.handleConnectFailure(sl, gen, isShared, err)
		return
	}
	if isStale() {
		_ = tr.Close() // 连接世代已过期，关闭未挂接的传输释放资源
		return
	}

	var connClosed atomic.Bool
	var closeErrMu sync.Mutex
	var firstCloseErr error

	client := transport.NewClient(tr)
	client.Session().OnRequestArrive(func(method string, ctx context.Context) context.Context {
		if method != "elicitation/create" {
			return ctx
		}
		return captureElicitArrivalOwner(ctx, sl)
	})
	client.Session().OnRequest("elicitation/create", func(ctx context.Context, raw json.RawMessage) (any, error) {
		return m.handleElicitation(ctx, sl, declared, raw)
	})
	client.Session().OnClose(func(closeErr error) {
		closeErrMu.Lock()
		if !connClosed.Load() {
			firstCloseErr = closeErr
			connClosed.Store(true)
		}
		closeErrMu.Unlock()
		m.handleUnexpectedClose(sl, gen, isShared, closeErr)
	})

	if err := client.Connect(connectCtx, transport.ClientInfo{Name: "plume", Version: "0.1.0"}, m.connectTimeout); err != nil {
		_ = client.Close() // 握手失败时回收底层传输，主错误已交由 handleConnectFailure 处理
		m.handleConnectFailure(sl, gen, isShared, err)
		return
	}
	if isStale() {
		_ = client.Close() // 握手期间槽位已变更，关闭过期客户端
		return
	}

	tools, err := client.ListTools(connectCtx, m.connectTimeout)
	if err != nil {
		_ = client.Close() // 拉取工具清单失败时关闭客户端
		m.handleConnectFailure(sl, gen, isShared, err)
		return
	}
	prompts, _ := m.fetchPrompts(connectCtx, client) // 服务端未支持或拉取提示词失败时降级为空列表，不阻断工具连接
	if isStale() {
		_ = client.Close() // 拉取清单期间槽位已过期，关闭客户端
		return
	}

	caps := client.Capabilities()
	if caps.Tools != nil && caps.Tools.ListChanged {
		client.Session().OnNotification("notifications/tools/list_changed", func(json.RawMessage) {
			m.goBackground(func() {
				lctx, lcancel := context.WithTimeout(context.Background(), m.connectTimeout)
				defer lcancel()
				updated, lerr := client.ListTools(lctx, m.connectTimeout)
				if lerr != nil {
					m.warnf(fmt.Sprintf("%s 的工具表变了，重新列出时出错：%s", declared.Name, sanitizeSlotText(sl, lerr.Error())))
					return
				}
				sl.mu.Lock()
				if sl.detached || sl.generation != gen || sl.state != StateConnected {
					sl.mu.Unlock()
					return
				}
				sl.tools = updated
				sl.mu.Unlock()
				if isShared {
					m.rebuildTools()
				}
			})
		})
	}
	if caps.Prompts != nil && caps.Prompts.ListChanged {
		client.Session().OnNotification("notifications/prompts/list_changed", func(json.RawMessage) {
			m.goBackground(func() {
				pctx, pcancel := context.WithTimeout(context.Background(), m.connectTimeout)
				defer pcancel()
				if updated, perr := m.fetchPrompts(pctx, client); perr == nil {
					sl.mu.Lock()
					if !sl.detached && sl.generation == gen && sl.state == StateConnected {
						sl.prompts = updated
					}
					sl.mu.Unlock()
				}
			})
		})
	}

	// 严格遵循 m.mu -> sl.mu 锁序，并复检 detached/connClosed 杜绝启动末期复活僵尸进程或丢失断连。
	m.mu.RLock()
	if m.closed {
		m.mu.RUnlock()
		_ = client.Close() // 管理器已关闭，回收刚就绪的客户端
		return
	}
	sl.mu.Lock()
	if sl.detached || sl.generation != gen {
		sl.mu.Unlock()
		m.mu.RUnlock()
		_ = client.Close() // 槽位已摘除或世代已变更，关闭过期客户端
		return
	}
	if connClosed.Load() {
		sl.mu.Unlock()
		m.mu.RUnlock()
		_ = client.Close() // 启动末期连接已断开，释放客户端并转入失败/重连流程
		closeErrMu.Lock()
		cerr := firstCloseErr
		closeErrMu.Unlock()
		if cerr == nil {
			cerr = errors.New("connection closed during startup")
		}
		m.handleConnectFailure(sl, gen, isShared, cerr)
		return
	}
	sl.cancelTimersLocked()
	sl.client = client
	sl.tools = tools
	sl.prompts = prompts
	sl.toolsPreserved = true
	sl.errMsg = ""
	sl.connectedAt = m.clock.Now()
	sl.setStateLocked(StateConnected)
	sl.mu.Unlock()
	m.mu.RUnlock()

	if isShared {
		m.rebuildTools()
	}
}
