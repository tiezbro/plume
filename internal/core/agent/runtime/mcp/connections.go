// connections.go 实现 MCP Manager 连接总控：管理常驻/共享与每会话独立连接生命周期、配置同步、
// OAuth 登录协调、嵌入文档预览挂接以及 Magpie 外部托管注册表。
package mcp

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"plume/internal/core/agent/runtime/mcp/content"
	"plume/internal/core/agent/runtime/mcp/oauth"
	"plume/internal/core/agent/runtime/mcp/store"
	"plume/internal/core/agent/runtime/mcp/transport"
	"plume/internal/core/workspace/scratch"
)

// Manager 是 Plume MCP 连接器全栈运行时总控，并发安全，支持多服务独立连接与每会话隔离进程。
type Manager struct {
	opts                   ManagerOptions
	pluginTransportFactory TransportFactory
	policy                 ReconnectPolicy
	clock                  Clock
	connectTimeout         time.Duration
	callTimeout            time.Duration
	deferThreshold         int

	oauthStore *oauth.Store
	oauthLogin *oauth.Coordinator
	refresher  *oauth.Refresher
	documents  *content.DocumentStore
	deferred   *store.DeferredSessions
	external   *store.ExternalRegistry
	scratchMgr *scratch.Manager

	elicitMu      sync.RWMutex
	elicitHandler ElicitHandler

	openerMu sync.RWMutex
	opener   DocumentPreviewOpener

	mu         sync.RWMutex
	closed     bool
	order      []string
	slots      map[string]*slot
	perSession map[string]map[string]*slot
	registered []ToolEntry

	bgWG sync.WaitGroup
}

// NewManager 创建并初始化 MCP 运行时管理器。
func NewManager(opts ManagerOptions) *Manager {
	clk := opts.Clock
	if clk == nil {
		clk = realClock{}
	}
	connectTimeout := opts.ConnectTimeout
	if connectTimeout <= 0 {
		connectTimeout = transport.DefaultConnectTimeout
	}
	callTimeout := opts.CallTimeout
	if callTimeout <= 0 {
		callTimeout = transport.DefaultCallTimeout
	}
	deferTok := opts.DeferTokens
	if deferTok <= 0 {
		deferTok = DefaultDeferTokens
	}

	oauthStore := oauth.NewStore(opts.DataDir, opts.Vault)
	docRoot := ""
	deferredFile := ""
	if strings.TrimSpace(opts.DataDir) != "" {
		docRoot = filepath.Join(opts.DataDir, "documents")
		deferredFile = filepath.Join(opts.DataDir, "deferred-sessions.json")
	}

	return &Manager{
		opts:           opts,
		policy:         normalizeReconnectPolicy(opts.Reconnect),
		clock:          clk,
		connectTimeout: connectTimeout,
		callTimeout:    callTimeout,
		deferThreshold: deferTok,
		oauthStore:     oauthStore,
		oauthLogin:     oauth.NewCoordinator(oauthStore),
		refresher:      oauth.NewRefresher(),
		documents:      content.NewDocumentStore(docRoot),
		deferred:       store.NewDeferredSessions(deferredFile),
		external:       store.NewExternalRegistry(),
		scratchMgr:     opts.Scratch,
		elicitHandler:  opts.ElicitHandler,
		opener:         opts.DocumentOpener,
		slots:          make(map[string]*slot),
		perSession:     make(map[string]map[string]*slot),
	}
}

// OAuthStore 返回底层加密 OAuth 凭据存储实例。
func (m *Manager) OAuthStore() *oauth.Store { return m.oauthStore }

// Documents 返回嵌入文档按会话隔离只读快照存储。
func (m *Manager) Documents() *content.DocumentStore { return m.documents }

// DeferredSessions 返回按需工具搜索会话持久化存储。
func (m *Manager) DeferredSessions() *store.DeferredSessions { return m.deferred }

// ExternalRegistry 返回外部应用（含 Magpie 资源库）接管注册表。
func (m *Manager) ExternalRegistry() *store.ExternalRegistry { return m.external }

// Sync 将当前连接池增量对齐到最新服务器配置列表（异步在后台建立连接，不阻塞调用方）。
// retry=true 时对上次处于 failed/needs-login/missing 状态的服务重新发起连接尝试。
func (m *Manager) Sync(servers []ServerConfig, retry bool) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}

	wanted := make(map[string]ServerConfig, len(servers))
	nextOrder := make([]string, 0, len(servers))
	for _, s := range servers {
		if !s.Enabled {
			continue
		}
		cp := s.Clone()
		wanted[cp.ID] = cp
		nextOrder = append(nextOrder, cp.ID)
	}
	m.order = nextOrder

	var toStop []*slot
	for id, sl := range m.slots {
		if _, ok := wanted[id]; !ok {
			delete(m.slots, id)
			sl.detach()
			toStop = append(toStop, sl)
		}
	}
	for id, sessMap := range m.perSession {
		srv, ok := wanted[id]
		for sid, sl := range sessMap {
			if !ok || !srv.PerSession || sl.launchKey != store.LaunchKey(srv) {
				delete(sessMap, sid)
				sl.detach()
				toStop = append(toStop, sl)
			}
		}
		if len(sessMap) == 0 {
			delete(m.perSession, id)
		}
	}

	var toStart []*slot
	var toRestart []*slot
	reregister := len(toStop) > 0

	for _, id := range nextOrder {
		srv := wanted[id]
		lkey := store.LaunchKey(srv)
		sl, exists := m.slots[id]
		if !exists {
			fresh := newSlot(srv, lkey, true)
			m.slots[id] = fresh
			toStart = append(toStart, fresh)
			continue
		}
		sl.mu.Lock()
		relabeled := sl.server.Name != srv.Name || sl.server.TrustReadOnly != srv.TrustReadOnly || sl.server.Pinned != srv.Pinned
		needRestart := sl.launchKey != lkey || (retry && (sl.state == StateFailed || sl.state == StateNeedsLogin || sl.state == StateMissing))
		sl.server = srv
		if needRestart {
			sl.launchKey = lkey
		}
		sl.mu.Unlock()
		if needRestart {
			toRestart = append(toRestart, sl)
		} else if relabeled {
			reregister = true
		}
	}
	m.mu.Unlock()

	for _, sl := range toStop {
		m.stopSlot(sl, StateDisabled)
	}
	for _, sl := range toStart {
		s := sl
		m.goBackground(func() { m.startSlot(s) })
	}
	for _, sl := range toRestart {
		s := sl
		m.goBackground(func() { m.restartSlot(s) })
	}
	if reregister {
		m.rebuildTools()
	}
}

// Reconnect 强制断开并立即重连指定服务器（同时关闭该服务器的全部 per-session 子进程）。
func (m *Manager) Reconnect(ctx context.Context, serverID string) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return errors.New("mcp: manager is closed")
	}
	m.bgWG.Add(1)
	sl := m.slots[serverID]
	sessSlots := m.detachPerSessionLocked(serverID, "")
	m.mu.Unlock()
	defer m.bgWG.Done()

	for _, s := range sessSlots {
		m.stopSlot(s, StateDisabled)
	}
	if sl == nil {
		return nil
	}
	m.restartSlot(sl)
	return m.waitSlotReady(ctx, sl, m.policy.WaitTimeout)
}

// Status 返回单台服务器当前的连接状态、暴露工具、脱敏 stderr 与重连进度。
func (m *Manager) Status(server ServerConfig) ServerStatus {
	if !server.Enabled {
		return ServerStatus{State: StateDisabled}
	}
	m.mu.RLock()
	sl := m.slots[server.ID]
	m.mu.RUnlock()
	if sl == nil {
		return ServerStatus{State: StateDisabled}
	}

	sl.mu.Lock()
	defer sl.mu.Unlock()

	st := ServerStatus{State: sl.state}
	if sl.state == StateConnected || (sl.state == StateReconnecting && sl.toolsPreserved) {
		st.Tools = make([]ToolBrief, len(sl.tools))
		for i, raw := range sl.tools {
			st.Tools[i] = ToolBrief{Name: raw.Name, Description: raw.Description}
		}
	}
	if sl.errMsg != "" && sl.state != StateConnected {
		st.Error = sl.errMsg
	}
	if (sl.state == StateFailed || sl.state == StateReconnecting) && len(sl.stderr) > 0 {
		st.Stderr = strings.Join(sl.stderr, "\n")
	}
	if sl.state == StateReconnecting {
		st.Attempt = &AttemptStatus{At: sl.attempt, Of: m.policy.MaxAttempts}
	}
	if sl.state == StateMissing && len(sl.missing) > 0 {
		st.Missing = append([]string(nil), sl.missing...)
	}
	if sl.state == StateNeedsLogin {
		st.LoginReason = sl.loginReason
	}
	return st
}

// Tools 返回当前所有活跃（含 15s 重连宽限期内保留）工具的副本切片。
func (m *Manager) Tools() []ToolEntry {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.registered) == 0 {
		return nil
	}
	out := make([]ToolEntry, len(m.registered))
	copy(out, m.registered)
	return out
}

// CloseSession 清理指定会话绑定的全部 per-session 独立连接、按需状态记录与嵌入文档快照。
func (m *Manager) CloseSession(sessionID string) {
	if sessionID == "" {
		return
	}
	m.mu.Lock()
	var toStop []*slot
	for id := range m.perSession {
		toStop = append(toStop, m.detachPerSessionLocked(id, sessionID)...)
	}
	m.mu.Unlock()

	for _, sl := range toStop {
		m.stopSlot(sl, StateDisabled)
	}
	if err := m.deferred.Delete(sessionID); err != nil {
		m.warnf(fmt.Sprintf("清理会话 %s 按需工具状态失败：%s", sessionID, transport.RedactText(err.Error())))
	}
	if err := m.documents.Remove(sessionID); err != nil {
		m.warnf(fmt.Sprintf("清理会话 %s 嵌入文档快照失败：%s", sessionID, transport.RedactText(err.Error())))
	}
}

// CloseAll 优雅停止全部连接与后台重连协程并等待完全退出，确保零进程与协程泄漏。
func (m *Manager) CloseAll() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		m.bgWG.Wait()
		return nil
	}
	m.closed = true
	var all []*slot
	for _, sl := range m.slots {
		sl.detach()
		all = append(all, sl)
	}
	for _, sessMap := range m.perSession {
		for _, sl := range sessMap {
			sl.detach()
			all = append(all, sl)
		}
	}
	m.slots = make(map[string]*slot)
	m.perSession = make(map[string]map[string]*slot)
	m.registered = nil
	m.mu.Unlock()

	for _, sl := range all {
		m.stopSlot(sl, StateDisabled)
	}
	m.bgWG.Wait()
	return nil
}

func (m *Manager) detachPerSessionLocked(serverID, sessionID string) []*slot {
	sessMap := m.perSession[serverID]
	if len(sessMap) == 0 {
		return nil
	}
	var out []*slot
	for sid, sl := range sessMap {
		if sessionID == "" || sid == sessionID {
			sl.detach()
			out = append(out, sl)
			delete(sessMap, sid)
		}
	}
	if len(sessMap) == 0 {
		delete(m.perSession, serverID)
	}
	return out
}

// goBackground 在 m.mu.RLock() 内原子校验 m.closed 后登记 bgWG，彻底避免与 CloseAll 的 bgWG.Wait 竞态 panic。
func (m *Manager) goBackground(fn func()) bool {
	m.mu.RLock()
	if m.closed {
		m.mu.RUnlock()
		return false
	}
	m.bgWG.Add(1)
	m.mu.RUnlock()
	go func() {
		defer m.bgWG.Done()
		fn()
	}()
	return true
}

func (m *Manager) warnf(msg string) {
	if m.opts.Warn != nil && msg != "" {
		m.opts.Warn(msg)
	}
}

// SetPluginTransportFactory 绑定插件托管连接器的受控传输工厂，生产插件配置禁止回落到用户裸进程路径。
func (m *Manager) SetPluginTransportFactory(factory TransportFactory) {
	m.mu.Lock()
	m.pluginTransportFactory = factory
	m.mu.Unlock()
}
