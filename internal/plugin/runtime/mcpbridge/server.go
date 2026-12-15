// server.go 实现本地回环 MCP 工具桥服务器的懒启动、按会话稳定路由与 Bearer 认证、回合槽绑定及优雅关闭。
package mcpbridge

import (
	"cmp"
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"plume/internal/core/agent"
)

const (
	mcpPathPrefix         = "/mcp/"
	routeIDRandomBytes    = 16
	bearerTokenBytes      = 32
	defaultReadHeaderWait = 10 * time.Second
	defaultMaxHeaderBytes = 64 * 1024
	defaultCloseTimeout   = 2 * time.Second
)

type requestContext struct {
	sessionID      string
	routeID        string
	active         *activeTurn
	reg            *agent.Registry
	filterFn       func() agent.SessionToolFilter
	execFn         ToolExecutor
	onTurnActivity func(pluginID, turnID string) func()
	serverName     string
	serverVersion  string
	instructions   string
}

// Server 管理本地回环 Streamable HTTP MCP 监听、会话路由令牌与各会话当前活跃回合槽。
type Server struct {
	mu             sync.RWMutex
	reg            *agent.Registry
	filterFn       func() agent.SessionToolFilter
	execFn         ToolExecutor
	onTurnActivity func(pluginID, turnID string) func()
	serverName     string
	serverVersion  string
	instructions   string

	listener net.Listener
	httpSrv  *http.Server
	baseURL  string
	closed   bool

	bySession map[string]*sessionRoute
	byRouteID map[string]*sessionRoute
	callSeq   atomic.Uint64
}

// NewServer 创建尚未启动监听的 MCP 工具桥服务器；监听会在首次有效 BindTurn 时懒启动。
func NewServer(cfg ServerConfig) *Server {
	return &Server{
		reg:            cfg.Registry,
		filterFn:       cfg.SessionToolFilter,
		execFn:         cfg.ToolExecutor,
		onTurnActivity: cfg.OnTurnActivity,
		serverName:     cmp.Or(strings.TrimSpace(cfg.ServerName), DefaultServerName),
		serverVersion:  cmp.Or(strings.TrimSpace(cfg.ServerVersion), DefaultServerVersion),
		instructions:   strings.TrimSpace(cfg.Instructions),
		bySession:      make(map[string]*sessionRoute),
		byRouteID:      make(map[string]*sessionRoute),
	}
}

// SetAgent 并发安全地更新工具注册表与会话过滤器来源，支持宿主启动后延迟装配。
func (s *Server) SetAgent(reg *agent.Registry, filterFn func() agent.SessionToolFilter) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.reg, s.filterFn = reg, filterFn
	s.mu.Unlock()
}

// SetRegistry 并发安全地仅更新工具注册表，不覆盖已绑定的会话过滤器与执行管线。
func (s *Server) SetRegistry(reg *agent.Registry) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.reg = reg
	s.mu.Unlock()
}

// SetExecutor 并发安全地注入宿主单工具执行管线。
func (s *Server) SetExecutor(execFn ToolExecutor) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.execFn = execFn
	s.mu.Unlock()
}

// BindTurn 为指定会话回合绑定工具桥路由与活跃回合槽；若既无允许暴露的工具也无可读资源协议，
// 返回 (Endpoint{}, false, nil) 且不分配路由、不启动 HTTP 监听。
func (s *Server) BindTurn(b TurnBinding) (Endpoint, bool, error) {
	if s == nil {
		return Endpoint{}, false, nil
	}
	sessionID, turnID := strings.TrimSpace(b.SessionID), strings.TrimSpace(b.TurnID)
	if sessionID == "" || turnID == "" {
		return Endpoint{}, false, nil
	}
	pluginID := strings.TrimSpace(b.PluginID)
	nativeTools := cloneNativeToolsSlice(b.NativeTools)
	hasResources := hasReadableResources(b.ToolCtx)

	s.mu.RLock()
	closed, reg, filterFn := s.closed, s.reg, s.filterFn
	s.mu.RUnlock()
	if closed {
		return Endpoint{}, false, errors.New("mcpbridge: server is closed")
	}
	if reg == nil && !hasResources {
		return Endpoint{}, false, nil
	}

	effectiveReadOnly := b.ReadOnly || (b.ToolCtx != nil && b.ToolCtx.EffectiveReadOnly)
	defs := CollectAllowedToolsWithOptions(reg, sessionID, ToolFilterOptions{
		Base:        resolveBaseFilter(filterFn),
		IsTopLevel:  b.IsTopLevel,
		ReadOnly:    effectiveReadOnly,
		PlanMode:    b.PlanMode,
		NativeTools: nativeTools,
	})
	if len(defs) == 0 && !hasResources {
		return Endpoint{}, false, nil
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return Endpoint{}, false, errors.New("mcpbridge: server is closed")
	}
	if s.reg == nil && !hasResources {
		s.mu.Unlock()
		return Endpoint{}, false, nil
	}
	if err := s.ensureStartedLocked(); err != nil {
		s.mu.Unlock()
		return Endpoint{}, false, err
	}
	route, err := s.getOrCreateRouteLocked(sessionID, pluginID, b.InstanceGen)
	if err != nil {
		s.mu.Unlock()
		return Endpoint{}, false, err
	}
	turnCtx, turnCancel := context.WithCancel(context.Background())
	prev := route.active
	// 冻结只读 activeTurn 与内部 ToolContext 模板副本；同会话批准 Plan 时仅通过 atomic.Bool 切换解锁态，
	// 彻底消除并发 HTTP 请求及 capimpl 共享 *agent.ToolContext 的数据竞态。
	nextActive := &activeTurn{
		turnID:             turnID,
		pluginID:           pluginID,
		isTopLevel:         b.IsTopLevel,
		readOnly:           b.ReadOnly,
		initialEffReadOnly: effectiveReadOnly,
		planMode:           b.PlanMode,
		nativeTools:        nativeTools,
		turnCtx:            turnCtx,
		turnCancel:         turnCancel,
	}
	if b.ToolCtx != nil {
		tcSnap := *b.ToolCtx
		if b.ReadOnly {
			tcSnap.EffectiveReadOnly = true
		}
		prevApproved := tcSnap.OnPlanApproved
		allowAutoUpgrade := !tcSnap.PermissionTightened && !tcSnap.DisableAlwaysAllow
		tcSnap.OnPlanApproved = func(enableAuto bool) {
			nextActive.planUnlocked.Store(true)
			if enableAuto && allowAutoUpgrade {
				nextActive.planAutoPerm.Store(true)
			}
			if prevApproved != nil {
				prevApproved(enableAuto)
			}
		}
		nextActive.toolCtx = &tcSnap
	}
	route.active = nextActive
	ep := Endpoint{
		Name:      s.serverName,
		URL:       s.baseURL + mcpPathPrefix + route.routeID,
		Headers:   map[string]string{"Authorization": "Bearer " + route.bearerToken},
		ToolCount: len(defs),
	}
	s.mu.Unlock()
	prev.cancel()
	return ep, true, nil
}

// UnbindTurn 在活跃回合槽的 turnID 匹配时清空槽位并取消该回合所有在途工具调用。
func (s *Server) UnbindTurn(sessionID, turnID string) {
	if s == nil {
		return
	}
	sid, tid := strings.TrimSpace(sessionID), strings.TrimSpace(turnID)
	if sid == "" || tid == "" {
		return
	}
	var prev *activeTurn
	s.mu.Lock()
	if route := s.bySession[sid]; route != nil && route.active != nil && route.active.turnID == tid {
		prev, route.active = route.active, nil
	}
	s.mu.Unlock()
	prev.cancel()
}

// HasActiveTurnRoute 并发安全地核验目标 (pluginID, instanceGen, sessionID, turnID)
// 当前是否持有活跃 MCP 工具桥回合槽，供宿主零信任审批网关核实 MCP-over-ACP 归属。
func (s *Server) HasActiveTurnRoute(pluginID string, instanceGen uint64, sessionID, turnID string) bool {
	if s == nil {
		return false
	}
	pid := strings.TrimSpace(pluginID)
	sid := strings.TrimSpace(sessionID)
	tid := strings.TrimSpace(turnID)
	if pid == "" || sid == "" || tid == "" || instanceGen == 0 {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return false
	}
	route := s.bySession[sid]
	if route == nil || route.active == nil {
		return false
	}
	if route.pluginID != pid || route.active.pluginID != pid || route.active.turnID != tid {
		return false
	}
	// 当路由已绑定具体运行实例代际时严格核对一致；冷启动（route.instanceGen == 0）按同插件同会话活跃 turnID 匹配。
	if route.instanceGen != 0 && route.instanceGen != instanceGen {
		return false
	}
	return true
}

// DeleteSession 立即移除指定会话的稳定路由与令牌，并取消该会话所有在途工具调用。
func (s *Server) DeleteSession(sessionID string) {
	if s == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	var prev *activeTurn
	s.mu.Lock()
	if route := s.bySession[sid]; route != nil {
		prev, route.active = route.active, nil
		delete(s.bySession, sid)
		delete(s.byRouteID, route.routeID)
	}
	s.mu.Unlock()
	prev.cancel()
}

// CloseInstance 按 (pluginID, instanceGen) 精确撤销该插件运行实例代际绑定的活跃 MCP 会话路由与回合槽，
// 取消在途工具调用并作废旧 Bearer 令牌，绝不误伤目录级（instanceGen==0）或更新代际的路由。
func (s *Server) CloseInstance(pluginID string, instanceGen uint64) int {
	if s == nil || instanceGen == 0 {
		return 0
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return 0
	}
	var stale []*activeTurn
	removed := 0
	s.mu.Lock()
	for sid, route := range s.bySession {
		if route == nil || route.pluginID != pid || route.instanceGen != instanceGen {
			continue
		}
		if route.active != nil {
			stale = append(stale, route.active)
			route.active = nil
		}
		delete(s.bySession, sid)
		delete(s.byRouteID, route.routeID)
		removed++
	}
	s.mu.Unlock()
	for _, turn := range stale {
		turn.cancel()
	}
	return removed
}

// Close 优雅关闭回环 HTTP 服务器、取消全部在途回合调用并清空会话路由；重复调用幂等安全。
func (s *Server) Close(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	srv := s.httpSrv
	s.httpSrv, s.listener, s.baseURL = nil, nil, ""
	stale := make([]*activeTurn, 0, len(s.bySession))
	for _, route := range s.bySession {
		if route.active != nil {
			stale = append(stale, route.active)
			route.active = nil
		}
	}
	clear(s.bySession)
	clear(s.byRouteID)
	s.mu.Unlock()

	for _, turn := range stale {
		turn.cancel()
	}

	if srv == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultCloseTimeout)
		defer cancel()
	}
	if err := srv.Shutdown(ctx); err != nil {
		// 优雅关闭超时或中断时强制关闭残留连接，防止监听端口泄漏。
		_ = srv.Close()
		return err
	}
	return nil
}

func (s *Server) ensureStartedLocked() error {
	if s.httpSrv != nil && s.listener != nil {
		return nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("mcpbridge: listen loopback: %w", err)
	}
	baseURL := "http://" + ln.Addr().String()
	if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok {
		baseURL = fmt.Sprintf("http://127.0.0.1:%d", tcpAddr.Port)
	}
	srv := &http.Server{
		Handler:           http.HandlerFunc(s.serveHTTP),
		ReadHeaderTimeout: defaultReadHeaderWait,
		MaxHeaderBytes:    defaultMaxHeaderBytes,
	}
	s.listener, s.httpSrv, s.baseURL = ln, srv, baseURL
	go func() {
		if serveErr := srv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			// 监听异常退出时无需额外 panic，后续请求会自动返回连接错误。
			_ = serveErr
		}
	}()
	return nil
}

func (s *Server) nextCallID() string {
	return fmt.Sprintf("mcp-call-%d", s.callSeq.Add(1))
}

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRemoteAddr(r.RemoteAddr) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	routeID, ok := parseMCPRouteID(r.URL.Path)
	if !ok {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	s.mu.RLock()
	var route *sessionRoute
	if !s.closed {
		route = s.byRouteID[routeID]
	}
	if route == nil {
		s.mu.RUnlock()
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	expectedToken := route.bearerToken
	rc := requestContext{
		sessionID:      route.sessionID,
		routeID:        route.routeID,
		active:         route.active,
		reg:            s.reg,
		filterFn:       s.filterFn,
		execFn:         s.execFn,
		onTurnActivity: s.onTurnActivity,
		serverName:     s.serverName,
		serverVersion:  s.serverVersion,
		instructions:   s.instructions,
	}
	s.mu.RUnlock()

	token, hasBearer := extractBearerToken(r.Header.Get("Authorization"))
	if !hasBearer || subtle.ConstantTimeCompare([]byte(token), []byte(expectedToken)) != 1 {
		w.Header().Set("WWW-Authenticate", `Bearer realm="mcp"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	switch r.Method {
	case http.MethodDelete:
		w.Header().Set(headerMCPSessionID, rc.routeID)
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodPost:
		// 继续解析并分发 JSON-RPC 2.0 请求。
	default:
		w.Header().Set("Allow", "POST, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "failed to read request body", http.StatusBadRequest)
		return
	}
	s.handleJSONRPC(w, r, rc, body)
}
