// engine_proc.go 实现 v2.1 外部智能体引擎注册与派发及受控子进程 stdio 类型化能力客户端。
package pluginsdk

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// EngineHandler 汇总单个外部智能体引擎的生命周期回调（模型与斜杠命令发现、回合执行、运行中引导与中止通知）。
type EngineHandler struct {
	ListModels func(context.Context, pluginapi.EngineModelsRequest, *Host) (pluginapi.EngineModelsResponse, error)
	RunTurn    func(context.Context, EngineTurnRun) (pluginapi.EngineTurnResult, error)
	SteerTurn  func(context.Context, pluginapi.EngineTurnSteerRequest, *Host) (pluginapi.EngineTurnSteerResponse, error)
	CancelTurn func(context.Context, pluginapi.EngineTurnCancelBody, *Host) error
}

// EngineTurnRun 封装单次外部引擎回合执行请求与宿主通信客户端，自动绑定 turnId 与 sessionId。
type EngineTurnRun struct {
	Request pluginapi.EngineTurnRequest
	Host    *Host
}

// Emit 向宿主发送本回合的流式事件通知，并在 TurnID/SessionID 留空时自动补齐。
func (r EngineTurnRun) Emit(ctx context.Context, ev pluginapi.EngineTurnEvent) error {
	if ev.TurnID == "" {
		ev.TurnID = r.Request.TurnID
	}
	if ev.SessionID == "" {
		ev.SessionID = r.Request.SessionID
	}
	return r.Host.EngineTurnEvent(ctx, ev)
}

// Approve 经宿主统一审批卡（approval.request）发起结构化权限裁决或显式人工确认，自动绑定当前回合的 turnId 与 sessionId。
func (r EngineTurnRun) Approve(ctx context.Context, req ApproveRequest) (ApproveResult, error) {
	if r.Host == nil {
		return ApproveResult{}, pluginapi.NewError(pluginapi.CodeProcessExited, "engine turn run has nil host")
	}
	if err := pluginapi.ValidateApproveRequest(req); err != nil {
		return ApproveResult{}, err
	}
	var out ApproveResult
	err := r.Host.callCapabilityJSON(ctx, pluginapi.CapApprovalRequest, "request", r.Request.TurnID, r.Request.SessionID, req, &out)
	return out, err
}

// AskHuman 经宿主人工提问通道（human.request）收集用户输入，自动绑定当前回合的 turnId 与 sessionId。
func (r EngineTurnRun) AskHuman(ctx context.Context, req AskHumanRequest) (AskHumanResult, error) {
	if err := pluginapi.ValidateAskHumanAction(req.ActionURL, req.ActionLabel); err != nil {
		return AskHumanResult{}, err
	}
	var out AskHumanResult
	err := r.Host.callCapabilityJSON(ctx, pluginapi.CapHumanRequest, "ask", r.Request.TurnID, r.Request.SessionID, req, &out)
	return out, err
}

// SessionStore 返回绑定当前回合上下文的会话级 KV 存储客户端。
func (r EngineTurnRun) SessionStore() *SessionKVClient {
	return &SessionKVClient{host: r.Host, callID: r.Request.TurnID, sessionID: r.Request.SessionID}
}

// SessionStoreFor 返回绑定当前回合调用上下文但面向指定会话 ID 的 KV 客户端（如 action=="fork" 时读取 SourceSessionID）。
func (r EngineTurnRun) SessionStoreFor(sessionID string) *SessionKVClient {
	if sessionID == "" {
		sessionID = r.Request.SessionID
	}
	return &SessionKVClient{host: r.Host, callID: r.Request.TurnID, sessionID: sessionID}
}

// Store 返回绑定当前回合上下文的插件持久化 KV 存储客户端。
func (r EngineTurnRun) Store() *KVClient {
	return &KVClient{host: r.Host, callID: r.Request.TurnID, sessionID: r.Request.SessionID}
}

// Settings 返回绑定当前回合上下文的插件设置客户端。
func (r EngineTurnRun) Settings() *SettingsClient {
	return &SettingsClient{host: r.Host, callID: r.Request.TurnID, sessionID: r.Request.SessionID}
}

// Secrets 返回绑定当前回合上下文的密钥封装/解封客户端。
func (r EngineTurnRun) Secrets() *SecretsClient {
	return &SecretsClient{host: r.Host, callID: r.Request.TurnID, sessionID: r.Request.SessionID}
}

// ProcessStdio 返回绑定当前回合上下文的受控子进程 stdio 客户端。
func (r EngineTurnRun) ProcessStdio() *ProcessStdioClient {
	return &ProcessStdioClient{host: r.Host, callID: r.Request.TurnID, sessionID: r.Request.SessionID}
}

// Engine 注册一个外部智能体引擎处理器（需同时提供 ListModels 与 RunTurn）。
func (s *Server) Engine(engineID string, h EngineHandler) error {
	if len(engineID) == 0 || engineID[0] == '/' || engineID[0] == '$' || !isValidCommandKey(engineID) || h.ListModels == nil || h.RunTurn == nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("invalid engine id %q or missing required callbacks", engineID))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureMutableLocked("engine"); err != nil {
		return err
	}
	if _, exists := s.engines[engineID]; exists {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("duplicate engine handler %q", engineID))
	}
	if len(s.engines) >= pluginapi.MaxEnginesPerManifest {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("engines exceeds %d items", pluginapi.MaxEnginesPerManifest))
	}
	s.engines[engineID] = h
	return nil
}

func (s *Server) lookupEngine(engineID string) (EngineHandler, bool) {
	s.mu.RLock()
	h, ok := s.engines[engineID]
	s.mu.RUnlock()
	return h, ok
}

func (s *Server) listEngineIDs() []string {
	s.mu.RLock()
	ids := make([]string, 0, len(s.engines))
	for id := range s.engines {
		ids = append(ids, id)
	}
	s.mu.RUnlock()
	sort.Strings(ids)
	return ids
}

func (p *peer) execEngineOp(reqCtx context.Context, env pluginapi.Envelope) (json.RawMessage, *pluginapi.Error) {
	switch env.Op {
	case pluginapi.OpEngineModels:
		return p.execEngineModels(reqCtx, env)
	case pluginapi.OpEngineTurnStart:
		return p.execEngineTurnStart(reqCtx, env)
	case pluginapi.OpEngineTurnSteer:
		return p.execEngineTurnSteer(reqCtx, env)
	default:
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "unsupported engine operation")
	}
}

func encodeEngineResult(val any, validate func(json.RawMessage) error, op string) (json.RawMessage, *pluginapi.Error) {
	encoded, err := json.Marshal(val)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidResult, "failed to encode "+op+" response")
	}
	if err := validate(encoded); err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidResult, op+" response violates v2.1 schema")
	}
	return encoded, nil
}

func (p *peer) execEngineModels(reqCtx context.Context, env pluginapi.Envelope) (json.RawMessage, *pluginapi.Error) {
	req, err := pluginapi.DecodeEngineModelsRequest(env.Body)
	if err != nil {
		return nil, toPluginError(err, pluginapi.CodeInvalidArgument)
	}
	ids := p.server.listEngineIDs()
	if req.EngineID != "" {
		if _, ok := p.server.lookupEngine(req.EngineID); !ok {
			return nil, pluginapi.NewError(pluginapi.CodeNotFound, "engine not registered")
		}
		ids = []string{req.EngineID}
	}
	scope := &callScope{requestID: env.ID}
	scope.active.Store(true)
	defer scope.active.Store(false)
	ctx := withCallScope(reqCtx, scope)

	if req.EngineID != "" {
		h, ok := p.server.lookupEngine(req.EngineID)
		if !ok {
			return nil, pluginapi.NewError(pluginapi.CodeNotFound, "engine not registered")
		}
		resp, callErr := h.ListModels(ctx, req, p.host)
		if callErr != nil {
			return nil, mapHandlerError(reqCtx, callErr)
		}
		models, commands := collectEngineModelsResult(req.EngineID, resp)
		return encodeEngineModelsResult(models, commands)
	}

	models, commands, probeErr := p.probeAllEngineModels(reqCtx, ctx, req, ids)
	if probeErr != nil {
		return nil, probeErr
	}
	return encodeEngineModelsResult(models, commands)
}

func (p *peer) probeAllEngineModels(
	reqCtx, callCtx context.Context,
	req pluginapi.EngineModelsRequest,
	ids []string,
) ([]pluginapi.EngineModel, []pluginapi.EngineSlashCommand, *pluginapi.Error) {
	type probeTarget struct {
		id      string
		handler EngineHandler
	}
	targets := make([]probeTarget, 0, len(ids))
	for _, id := range ids {
		if h, ok := p.server.lookupEngine(id); ok {
			targets = append(targets, probeTarget{id: id, handler: h})
		}
	}
	if len(targets) == 0 {
		return make([]pluginapi.EngineModel, 0), nil, nil
	}

	type probeOutcome struct {
		resp pluginapi.EngineModelsResponse
		err  error
	}
	outcomes := make([]probeOutcome, len(targets))
	var wg sync.WaitGroup
	// 全量探测并发隔离各引擎，避免单个未安装或慢速引擎阻塞或拖垮其余可用槽位。
	for i, tgt := range targets {
		wg.Add(1)
		go func(idx int, target probeTarget) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					outcomes[idx].err = fmt.Errorf("engine %q list models panic: %v", target.id, r)
				}
			}()
			perReq := req
			perReq.EngineID = target.id
			outcomes[idx].resp, outcomes[idx].err = target.handler.ListModels(callCtx, perReq, p.host)
		}(i, tgt)
	}
	wg.Wait()

	models := make([]pluginapi.EngineModel, 0)
	var commands []pluginapi.EngineSlashCommand
	succeeded := 0
	var failedParts []string
	var firstMapped *pluginapi.Error
	mixedCodes := false
	for i, tgt := range targets {
		out := outcomes[i]
		if out.err != nil {
			// 先经 mapHandlerError 脱敏归一化，避免未分类普通 Go error 原文泄漏内部路径或堆栈。
			mapped := mapHandlerError(reqCtx, out.err)
			if firstMapped == nil {
				firstMapped = mapped
			} else if mapped.Code != firstMapped.Code {
				mixedCodes = true
			}
			failedParts = append(failedParts, fmt.Sprintf("%s: %s", tgt.id, mapped.Message))
			continue
		}
		succeeded++
		m, c := collectEngineModelsResult(tgt.id, out.resp)
		models = append(models, m...)
		commands = append(commands, c...)
	}
	if succeeded == 0 && len(failedParts) > 0 && len(models) == 0 && len(commands) == 0 {
		if reqCtx != nil && reqCtx.Err() != nil {
			return nil, nil, mapHandlerError(reqCtx, reqCtx.Err())
		}
		if len(targets) == 1 {
			return nil, nil, firstMapped
		}
		code := firstMapped.Code
		if mixedCodes {
			code = pluginapi.CodeHandlerError
		}
		return nil, nil, normalizeError(pluginapi.NewError(code, fmt.Sprintf("all engines failed to list models (%s)", strings.Join(failedParts, "; "))))
	}
	return models, commands, nil
}

func collectEngineModelsResult(id string, resp pluginapi.EngineModelsResponse) ([]pluginapi.EngineModel, []pluginapi.EngineSlashCommand) {
	models := make([]pluginapi.EngineModel, 0, len(resp.Models))
	for _, m := range resp.Models {
		if m.EngineID == "" {
			m.EngineID = id
		}
		models = append(models, m)
	}
	var commands []pluginapi.EngineSlashCommand
	if len(resp.Commands) > 0 {
		commands = make([]pluginapi.EngineSlashCommand, 0, len(resp.Commands))
		for _, cmd := range resp.Commands {
			if cmd.EngineID == "" {
				cmd.EngineID = id
			}
			commands = append(commands, cmd)
		}
	}
	return models, commands
}

func encodeEngineModelsResult(models []pluginapi.EngineModel, commands []pluginapi.EngineSlashCommand) (json.RawMessage, *pluginapi.Error) {
	return encodeEngineResult(pluginapi.EngineModelsResponse{Models: models, Commands: commands}, func(raw json.RawMessage) error {
		_, err := pluginapi.DecodeEngineModelsResponse(raw)
		return err
	}, "engine.models")
}

func (p *peer) execEngineTurnStart(reqCtx context.Context, env pluginapi.Envelope) (json.RawMessage, *pluginapi.Error) {
	req, err := pluginapi.DecodeEngineTurnRequest(env.Body)
	if err != nil {
		return nil, toPluginError(err, pluginapi.CodeInvalidArgument)
	}
	h, ok := p.server.lookupEngine(req.EngineID)
	if !ok {
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "engine not registered")
	}
	turnCtx, turnCancel := context.WithCancel(reqCtx)
	defer turnCancel()
	if !p.v21.registerTurn(req.TurnID, req.EngineID, turnCancel) {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "turnId is already active")
	}
	defer p.v21.unregisterTurn(req.TurnID)

	scope := &callScope{requestID: env.ID, callID: req.TurnID, sessionID: req.SessionID}
	scope.active.Store(true)
	defer scope.active.Store(false)

	res, err := h.RunTurn(withCallScope(turnCtx, scope), EngineTurnRun{Request: req, Host: p.host})
	if err != nil {
		return nil, mapHandlerError(turnCtx, err)
	}
	return encodeEngineResult(res, func(raw json.RawMessage) error {
		_, err := pluginapi.DecodeEngineTurnResult(raw)
		return err
	}, "engine.turn_start")
}

func (p *peer) execEngineTurnSteer(reqCtx context.Context, env pluginapi.Envelope) (json.RawMessage, *pluginapi.Error) {
	req, err := pluginapi.DecodeEngineTurnSteerRequest(env.Body)
	if err != nil {
		return nil, toPluginError(err, pluginapi.CodeInvalidArgument)
	}
	h, ok := p.server.lookupEngine(req.EngineID)
	if !ok {
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "engine not registered")
	}
	res := pluginapi.EngineTurnSteerResponse{Accepted: false, Message: "engine does not support steering"}
	if h.SteerTurn != nil {
		scope := &callScope{requestID: env.ID, callID: req.TurnID, sessionID: req.SessionID}
		scope.active.Store(true)
		defer scope.active.Store(false)
		res, err = h.SteerTurn(withCallScope(reqCtx, scope), req, p.host)
		if err != nil {
			return nil, mapHandlerError(reqCtx, err)
		}
	}
	return encodeEngineResult(res, func(raw json.RawMessage) error {
		_, err := pluginapi.DecodeEngineTurnSteerResponse(raw)
		return err
	}, "engine.turn_steer")
}

func (p *peer) handleEngineTurnCancel(env pluginapi.Envelope, draining bool) error {
	body, err := pluginapi.DecodeEngineTurnCancelBody(env.Body)
	if err != nil {
		return err
	}
	engineID, ok := p.v21.cancelTurn(body.TurnID)
	if draining {
		return nil
	}
	ids := []string{engineID}
	if !ok {
		ids = p.server.listEngineIDs()
	}
	var handlers []func(context.Context, pluginapi.EngineTurnCancelBody, *Host) error
	for _, id := range ids {
		if h, exists := p.server.lookupEngine(id); exists && h.CancelTurn != nil {
			handlers = append(handlers, h.CancelTurn)
		}
	}
	if len(handlers) == 0 {
		return nil
	}
	p.businessWG.Add(1)
	go func() {
		defer p.businessWG.Done()
		scope := &callScope{callID: body.TurnID, sessionID: body.SessionID}
		scope.active.Store(true)
		defer scope.active.Store(false)
		ctx := withCallScope(p.sessionCtx, scope)
		for _, fn := range handlers {
			func() {
				defer func() { _ = recover() }()
				// engine.turn_cancel 为单向通知无响应帧，取消回调错误无需回传宿主。
				_ = fn(ctx, body, p.host)
			}()
		}
	}()
	return nil
}

type activeTurnEntry struct {
	engineID string
	cancel   context.CancelFunc
}

type engineProcState struct {
	mu           sync.Mutex
	activeTurns  map[string]activeTurnEntry
	nextListener uint64
	procBuckets  map[string]*procEventBucket
	earlyOrder   []string
	closed       bool
	stopCh       <-chan struct{}
	wg           *sync.WaitGroup
}

func newEngineProcState() *engineProcState {
	return &engineProcState{
		activeTurns: make(map[string]activeTurnEntry),
		procBuckets: make(map[string]*procEventBucket),
	}
}

func (st *engineProcState) bindLifecycle(stopCh <-chan struct{}, wg *sync.WaitGroup) {
	st.mu.Lock()
	st.stopCh = stopCh
	st.wg = wg
	st.mu.Unlock()
}

func (st *engineProcState) isStopped() bool {
	if st.stopCh == nil {
		return false
	}
	select {
	case <-st.stopCh:
		return true
	default:
		return false
	}
}

func (st *engineProcState) close() {
	st.mu.Lock()
	st.closed = true
	st.earlyOrder = nil
	for procID, bucket := range st.procBuckets {
		bucket.clearPending()
		if !bucket.draining {
			delete(st.procBuckets, procID)
		}
	}
	st.mu.Unlock()
}

func (st *engineProcState) registerTurn(turnID, engineID string, cancel context.CancelFunc) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	if _, exists := st.activeTurns[turnID]; exists {
		return false
	}
	st.activeTurns[turnID] = activeTurnEntry{engineID: engineID, cancel: cancel}
	return true
}

func (st *engineProcState) unregisterTurn(turnID string) {
	st.mu.Lock()
	delete(st.activeTurns, turnID)
	st.mu.Unlock()
}

func (st *engineProcState) cancelTurn(turnID string) (string, bool) {
	st.mu.Lock()
	entry, ok := st.activeTurns[turnID]
	st.mu.Unlock()
	if ok && entry.cancel != nil {
		entry.cancel()
	}
	return entry.engineID, ok
}
