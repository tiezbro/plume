// peer.go 实现插件端 v2 stdio 协议会话状态机、四通道并发配额控制、hello 握手协商与入站帧路由。
package pluginsdk

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// peer 表示一次 Serve 会话的协议传输、握手状态、四通道有界并发池与双向请求关联。
type peer struct {
	server *Server
	writer *boundedWriter
	host   *Host
	v21    *engineProcState

	sessionCtx    context.Context
	cancelSession context.CancelFunc

	// sendReqMu 串行化插件侧出站请求 ID 分配与单 FIFO 入队，确保线上 p:<seq> 严格递增不逆序。
	sendReqMu  sync.Mutex
	businessWG sync.WaitGroup

	mu              sync.Mutex
	handshaked      bool
	draining        bool
	closing         bool
	limits          [4]int
	inFlight        [4]int
	lastHostSeq     uint64
	nextPluginSeq   uint64
	activeInbound   map[string]context.CancelFunc
	pendingOutbound map[string]chan outboundResponse
	uiMountState    map[string]uiSurfaceSeqState
	uiSurfaceTail   map[string]chan struct{}
	tombstones      *tombstoneRing
	termErr         error
	shutdownDone    chan struct{}
	shutdownOnce    sync.Once
}

func newPeer(parent context.Context, server *Server, out io.Writer) *peer {
	sctx, rawCancel := context.WithCancel(parent)
	server.mu.RLock()
	toolLimit := server.toolConcurrency
	syncLimit := server.syncHookConcurrency
	uiLimit := server.uiEventConcurrency
	server.mu.RUnlock()

	p := &peer{
		server:          server,
		v21:             newEngineProcState(),
		sessionCtx:      sctx,
		activeInbound:   make(map[string]context.CancelFunc),
		pendingOutbound: make(map[string]chan outboundResponse),
		uiMountState:    make(map[string]uiSurfaceSeqState),
		uiSurfaceTail:   make(map[string]chan struct{}),
		tombstones:      newTombstoneRing(),
		shutdownDone:    make(chan struct{}),
	}
	// cancelSession 同步取消会话上下文并关闭 v21 异步事件分发，确保发生在 Serve 的 businessWG.Wait 之前且零竞态。
	p.cancelSession = func() {
		rawCancel()
		p.v21.close()
	}
	p.v21.bindLifecycle(sctx.Done(), &p.businessWG)
	p.limits[channelControl] = maxControlHandlers
	p.limits[channelTool] = toolLimit
	p.limits[channelSyncHook] = syncLimit
	p.limits[channelUIEvent] = uiLimit
	p.host = &Host{peer: p}
	p.writer = newBoundedWriter(out, func(err error) {
		p.failSession(err)
	})
	return p
}

func (p *peer) tryAddBusinessLocked() bool {
	if p.closing {
		return false
	}
	p.businessWG.Add(1)
	return true
}

func (p *peer) tryAddBusiness() bool {
	p.mu.Lock()
	ok := p.tryAddBusinessLocked()
	p.mu.Unlock()
	return ok
}

func (p *peer) failSession(err error) {
	p.mu.Lock()
	if p.termErr == nil {
		p.termErr = err
	}
	for id, ch := range p.pendingOutbound {
		delete(p.pendingOutbound, id)
		p.tombstones.add(id)
		ch <- outboundResponse{err: pluginapi.NewError(pluginapi.CodeProcessExited, "connection closed")}
	}
	for id, cancel := range p.activeInbound {
		delete(p.activeInbound, id)
		cancel()
	}
	p.mu.Unlock()
	p.cancelSession()
}

func (p *peer) finishGracefully() {
	p.mu.Lock()
	p.draining = true
	for id, cancel := range p.activeInbound {
		delete(p.activeInbound, id)
		cancel()
	}
	for id, ch := range p.pendingOutbound {
		delete(p.pendingOutbound, id)
		p.tombstones.add(id)
		ch <- outboundResponse{err: pluginapi.NewError(pluginapi.CodeCancelled, "plugin shutting down")}
	}
	p.mu.Unlock()
	p.shutdownOnce.Do(func() { close(p.shutdownDone) })
	p.cancelSession()
}

func (p *peer) runReadLoop(in io.Reader) {
	br := bufio.NewReaderSize(in, 64*1024)
	for {
		env, err := pluginapi.ReadFrame(br)
		if err != nil {
			if errors.Is(err, io.EOF) {
				p.finishGracefully()
				return
			}
			p.failSession(err)
			return
		}
		if err := p.handleFrame(env); err != nil {
			p.failSession(err)
			return
		}
		select {
		case <-p.sessionCtx.Done():
			return
		default:
		}
	}
}

func (p *peer) handleFrame(env pluginapi.Envelope) error {
	switch env.Kind {
	case pluginapi.KindRequest:
		return p.handleInboundRequest(env)
	case pluginapi.KindResponse:
		return p.handleInboundResponse(env)
	case pluginapi.KindNotify:
		return p.handleInboundNotify(env)
	default:
		return pluginapi.NewError(pluginapi.CodeProtocolError, "unexpected frame kind")
	}
}

func (p *peer) handleInboundRequest(env pluginapi.Envelope) error {
	prefix, seq, ok := pluginapi.ParseRequestID(env.ID)
	if !ok || prefix != 'h' {
		return pluginapi.NewError(pluginapi.CodeProtocolError, "host request id must have h: prefix")
	}

	p.mu.Lock()
	if seq <= p.lastHostSeq {
		p.mu.Unlock()
		return pluginapi.NewError(pluginapi.CodeProtocolError, "host request id must strictly increase")
	}
	p.lastHostSeq = seq
	handshaked := p.handshaked
	draining := p.draining
	p.mu.Unlock()

	if !handshaked {
		if env.Op != pluginapi.OpHello {
			_ = p.sendError(env.ID, pluginapi.NewError(pluginapi.CodeProtocolError, "hello must be the first request"), true)
			return pluginapi.NewError(pluginapi.CodeProtocolError, "received non-hello request before handshake")
		}
		return p.handleHello(env)
	}

	if env.Op == pluginapi.OpHello {
		_ = p.sendError(env.ID, pluginapi.NewError(pluginapi.CodeProtocolError, "duplicate hello request"), true)
		return pluginapi.NewError(pluginapi.CodeProtocolError, "duplicate hello request")
	}

	if env.Op == pluginapi.OpPing {
		if err := pluginapi.DecodeEmptyObject(env.Body); err != nil {
			_ = p.sendError(env.ID, pluginapi.NewError(pluginapi.CodeProtocolError, "ping body must be {}"), true)
			return pluginapi.NewError(pluginapi.CodeProtocolError, "invalid ping body")
		}
		_ = p.sendOK(env.ID, json.RawMessage(`{}`), true, nil)
		return nil
	}

	if env.Op == pluginapi.OpShutdown {
		if err := pluginapi.DecodeEmptyObject(env.Body); err != nil {
			_ = p.sendError(env.ID, pluginapi.NewError(pluginapi.CodeProtocolError, "shutdown body must be {}"), true)
			return pluginapi.NewError(pluginapi.CodeProtocolError, "invalid shutdown body")
		}
		p.mu.Lock()
		p.draining = true
		p.mu.Unlock()
		flushed := make(chan struct{})
		if err := p.sendOK(env.ID, json.RawMessage(`{}`), true, flushed); err == nil {
			select {
			case <-flushed:
			case <-time.After(250 * time.Millisecond):
			}
		}
		p.finishGracefully()
		return nil
	}

	if draining {
		_ = p.sendError(env.ID, pluginapi.NewError(pluginapi.CodeProcessExited, "plugin is shutting down"), true)
		return nil
	}

	ch, supported := requestChannel(env.Op)
	if !supported {
		_ = p.sendError(env.ID, pluginapi.NewError(pluginapi.CodeUnsupported, "unsupported operation"), true)
		return nil
	}

	surfaceID := uiLifecycleSurfaceID(env.Op, env.Body)
	p.mu.Lock()
	if !p.closing && p.inFlight[ch] >= p.limits[ch] {
		p.mu.Unlock()
		p.sendResponseError(env.ID, pluginapi.NewError(pluginapi.CodeBusy, ch.busyMessage()))
		return nil
	}
	// 因为 Serve 停机阶段会先持 p.mu 置 closing=true 再 Wait，所以在同锁内登记 businessWG 避免竞态与槽位泄漏。
	if !p.tryAddBusinessLocked() {
		p.mu.Unlock()
		return nil
	}
	p.inFlight[ch]++
	var reqCtx context.Context
	var reqCancel context.CancelFunc
	if env.Op == pluginapi.OpEngineTurnStart {
		// 外部引擎流式回合的空闲与硬超时统一由宿主维护（支持人工审批/提问与带外 MCP 挂起期暂停硬超时），
		// 插件侧仅绑定会话级可取消上下文，由宿主经 OpEngineTurnCancel / OpCancel 或断连驱动取消，
		// 避免墙钟到达 env.TimeoutMs 时提前自杀导致宿主暂停硬超时失效。
		reqCtx, reqCancel = context.WithCancel(p.sessionCtx)
	} else {
		reqCtx, reqCancel = context.WithTimeout(p.sessionCtx, time.Duration(env.TimeoutMs)*time.Millisecond)
	}
	p.activeInbound[env.ID] = reqCancel
	// 因为同一 surfaceId 的 ui.mount / ui.unmount 必须严格按线序执行且不能阻塞 runReadLoop，
	// 所以在单线程读环派生协程前原子获取该 surfaceId 的 FIFO 通道接力令牌。
	var prevDone, myDone chan struct{}
	if surfaceID != "" {
		prevDone, myDone = p.acquireUISurfaceTurnLocked(surfaceID)
	}
	p.mu.Unlock()

	go func() {
		defer p.businessWG.Done()
		if myDone != nil {
			defer p.releaseUISurfaceTurn(surfaceID, myDone)
			if !p.waitUISurfaceTurn(reqCtx, prevDone) {
				p.abortQueuedRequest(reqCtx, env, ch, reqCancel)
				// 因为前驱可能仍在执行同 surfaceId 回调，所以必须等前驱完成后再关闭 myDone，避免后继与前驱交错。
				if prevDone != nil {
					<-prevDone
				}
				return
			}
		}
		p.dispatchRequest(reqCtx, env, ch, reqCancel)
	}()
	return nil
}

func (p *peer) handleHello(env pluginapi.Envelope) error {
	req, err := pluginapi.DecodeHelloRequest(env.Body)
	if err != nil {
		_ = p.sendError(env.ID, toPluginError(err, pluginapi.CodeProtocolError), true)
		return err
	}
	id := p.server.identity
	if req.PluginID != id.ID || req.PluginVersion != id.Version {
		perr := pluginapi.NewError(pluginapi.CodeIncompatible, "plugin identity mismatch")
		p.flushAndFailHello(env.ID, perr)
		return perr
	}
	selected, err := pluginapi.Negotiate(req.API, id.API)
	if err != nil {
		perr := toPluginError(err, pluginapi.CodeIncompatible)
		p.flushAndFailHello(env.ID, perr)
		return perr
	}

	negotiated := p.server.ToolConcurrency()
	if req.Concurrency > 0 && req.Concurrency < negotiated {
		negotiated = req.Concurrency
	}
	if negotiated < pluginapi.MinToolConcurrency {
		negotiated = pluginapi.MinToolConcurrency
	}
	if negotiated > pluginapi.MaxToolConcurrency {
		negotiated = pluginapi.MaxToolConcurrency
	}

	respBody, err := json.Marshal(pluginapi.HelloResponse{
		PluginID:       id.ID,
		PluginVersion:  id.Version,
		ManifestSHA256: req.ManifestSHA256,
		Selected:       selected,
		Nonce:          req.Nonce,
		Concurrency:    negotiated,
		Features:       p.server.copyFeatures(),
	})
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.limits[channelTool] = negotiated
	p.handshaked = true
	p.mu.Unlock()
	if err := p.sendOK(env.ID, respBody, true, nil); err != nil {
		return err
	}
	p.server.mu.RLock()
	onStarted := p.server.onStarted
	p.server.mu.RUnlock()
	if onStarted != nil {
		if !p.tryAddBusiness() {
			return nil
		}
		go func() {
			defer p.businessWG.Done()
			defer func() { _ = recover() }()
			onStarted(p.sessionCtx, p.host)
		}()
	}
	return nil
}

func (p *peer) flushAndFailHello(reqID string, perr *pluginapi.Error) {
	flushed := make(chan struct{})
	_ = p.sendErrorWithFlush(reqID, perr, true, flushed)
	select {
	case <-flushed:
	case <-time.After(100 * time.Millisecond):
	}
}

func (p *peer) handleInboundResponse(env pluginapi.Envelope) error {
	prefix, _, ok := pluginapi.ParseRequestID(env.ID)
	if !ok || prefix != 'p' {
		return pluginapi.NewError(pluginapi.CodeProtocolError, "response id must match plugin-initiated p: request")
	}
	p.mu.Lock()
	ch, active := p.pendingOutbound[env.ID]
	if active {
		delete(p.pendingOutbound, env.ID)
		p.tombstones.add(env.ID)
		p.mu.Unlock()
		if env.OK != nil && *env.OK {
			ch <- outboundResponse{body: env.Body}
		} else {
			ch <- outboundResponse{err: env.Error}
		}
		return nil
	}
	if p.tombstones.has(env.ID) {
		p.mu.Unlock()
		// 已终结或已取消请求的晚回包静默吸收。
		return nil
	}
	p.mu.Unlock()
	return pluginapi.NewError(pluginapi.CodeProtocolError, "response for unknown request id")
}

func (p *peer) handleInboundNotify(env pluginapi.Envelope) error {
	p.mu.Lock()
	handshaked := p.handshaked
	draining := p.draining
	p.mu.Unlock()
	if !handshaked {
		return pluginapi.NewError(pluginapi.CodeProtocolError, "received notify before handshake")
	}

	if env.Op == pluginapi.OpCancel {
		body, err := pluginapi.DecodeCancelBody(env.Body)
		if err != nil {
			return err
		}
		prefix, _, ok := pluginapi.ParseRequestID(body.RequestID)
		if !ok || prefix != 'h' {
			return pluginapi.NewError(pluginapi.CodeProtocolError, "host cancel notify may only cancel h: requests")
		}
		p.mu.Lock()
		cancel := p.activeInbound[body.RequestID]
		p.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return nil
	}
	if env.Op == pluginapi.OpEngineTurnCancel {
		// 因为 handleEngineTurnCancel 内部会异步派生回调并递增 businessWG，
		// 所以先经 tryAddBusiness 占住非零计数或在停机封口后按 draining=true 短路，避免与 Serve Wait 并发竞争。
		if !p.tryAddBusiness() {
			return p.handleEngineTurnCancel(env, true)
		}
		defer p.businessWG.Done()
		return p.handleEngineTurnCancel(env, draining)
	}
	if env.Op == pluginapi.OpProcessStdioEvent {
		return p.handleProcessStdioEvent(env, draining)
	}

	ch, ok := inboundNotifyChannel(env.Op)
	if !ok {
		return pluginapi.NewError(pluginapi.CodeProtocolError, "invalid host-to-plugin notify op")
	}
	if draining {
		return nil
	}

	surfaceID := uiLifecycleSurfaceID(env.Op, env.Body)
	p.mu.Lock()
	if !p.closing && p.inFlight[ch] >= p.limits[ch] {
		p.mu.Unlock()
		p.server.droppedEvents.Add(1)
		return nil
	}
	if !p.tryAddBusinessLocked() {
		p.mu.Unlock()
		return nil
	}
	p.inFlight[ch]++
	var prevDone, myDone chan struct{}
	if surfaceID != "" {
		prevDone, myDone = p.acquireUISurfaceTurnLocked(surfaceID)
	}
	p.mu.Unlock()

	go func() {
		defer p.businessWG.Done()
		if myDone != nil {
			defer p.releaseUISurfaceTurn(surfaceID, myDone)
			if !p.waitUISurfaceTurn(p.sessionCtx, prevDone) {
				p.releaseNotifySlot(ch)
				if prevDone != nil {
					<-prevDone
				}
				return
			}
		}
		p.dispatchNotify(env, ch)
	}()
	return nil
}
