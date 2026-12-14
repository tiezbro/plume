// peer_dispatch_ui.go 实现资源、命名服务、双层 UI 请求以及全部异步通知（hook/session/state/ui）的派发。
package pluginsdk

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func (p *peer) execResourceOp(reqCtx context.Context, env pluginapi.Envelope) (json.RawMessage, *pluginapi.Error) {
	switch env.Op {
	case pluginapi.OpResourceList:
		var req pluginapi.ResourceListRequest
		if err := decodeStrictStruct(env.Body, &req); err != nil {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid resource.list request")
		}
		scope := &callScope{requestID: env.ID, sessionID: req.SessionID}
		scope.active.Store(true)
		defer scope.active.Store(false)
		ctx := withCallScope(reqCtx, scope)

		if req.Scheme != "" {
			p.server.mu.RLock()
			h, ok := p.server.resources[req.Scheme]
			p.server.mu.RUnlock()
			if !ok {
				return nil, pluginapi.NewError(pluginapi.CodeNotFound, "resource scheme not registered")
			}
			if h.List == nil {
				return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "resource list handler not registered")
			}
			entries, err := h.List(ctx, req, p.host)
			if err != nil {
				return nil, mapHandlerError(reqCtx, err)
			}
			if entries == nil {
				entries = []pluginapi.ResourceEntry{}
			}
			encoded, err := json.Marshal(pluginapi.ResourceListResponse{Resources: entries})
			if err != nil {
				return nil, pluginapi.NewError(pluginapi.CodeInvalidResult, "failed to encode resource list")
			}
			return encoded, nil
		}

		schemes := p.server.listResourceSchemes()
		if len(schemes) == 0 {
			return nil, pluginapi.NewError(pluginapi.CodeNotFound, "no resource schemes registered")
		}
		all := make([]pluginapi.ResourceEntry, 0)
		for _, sc := range schemes {
			p.server.mu.RLock()
			h := p.server.resources[sc]
			p.server.mu.RUnlock()
			if h.List == nil {
				continue
			}
			subReq := req
			subReq.Scheme = sc
			entries, err := h.List(ctx, subReq, p.host)
			if err != nil {
				return nil, mapHandlerError(reqCtx, err)
			}
			all = append(all, entries...)
		}
		encoded, err := json.Marshal(pluginapi.ResourceListResponse{Resources: all})
		if err != nil {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidResult, "failed to encode resource list")
		}
		return encoded, nil

	case pluginapi.OpResourceRead:
		var req pluginapi.ResourceReadRequest
		if err := decodeStrictStruct(env.Body, &req); err != nil || req.URI == "" {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid resource.read request")
		}
		scheme, _, ok := strings.Cut(req.URI, "://")
		if !ok || scheme == "" {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "resource URI must include scheme://")
		}
		p.server.mu.RLock()
		h, exists := p.server.resources[scheme]
		p.server.mu.RUnlock()
		if !exists {
			return nil, pluginapi.NewError(pluginapi.CodeNotFound, "resource scheme not registered")
		}
		if h.Read == nil {
			return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "resource read handler not registered")
		}
		scope := &callScope{requestID: env.ID, sessionID: req.SessionID}
		scope.active.Store(true)
		defer scope.active.Store(false)

		res, err := h.Read(withCallScope(reqCtx, scope), req, p.host)
		if err != nil {
			return nil, mapHandlerError(reqCtx, err)
		}
		if res.URI == "" {
			res.URI = req.URI
		}
		encoded, err := json.Marshal(res)
		if err != nil {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidResult, "failed to encode resource.read response")
		}
		return encoded, nil

	default:
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "unsupported resource operation")
	}
}

func (p *peer) execServiceCall(reqCtx context.Context, env pluginapi.Envelope) (json.RawMessage, *pluginapi.Error) {
	var req pluginapi.ServiceCallRequest
	if err := decodeStrictStruct(env.Body, &req); err != nil || req.Service == "" || req.Method == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid service.call request")
	}
	p.server.mu.RLock()
	fn := p.server.services[req.Service]
	p.server.mu.RUnlock()
	if fn == nil {
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "service handler not registered")
	}

	scope := &callScope{requestID: env.ID, sessionID: req.SessionID}
	scope.active.Store(true)
	defer scope.active.Store(false)

	res, err := fn(withCallScope(reqCtx, scope), req, p.host)
	if err != nil {
		return nil, mapHandlerError(reqCtx, err)
	}
	if len(res.Data) == 0 {
		res.Data = json.RawMessage(`{}`)
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidResult, "failed to encode service.call response")
	}
	return encoded, nil
}

type uiSurfaceSeqState struct {
	activeSeq    uint64
	unmountedSeq uint64
}

func uiLifecycleSurfaceID(op pluginapi.Op, body json.RawMessage) string {
	switch op {
	case pluginapi.OpUIMount:
		if req, err := pluginapi.DecodeUIMountRequest(body); err == nil {
			return "ui:" + req.SurfaceID
		}
	case pluginapi.OpUIUnmount:
		if u, err := pluginapi.DecodeUIUnmountBody(body); err == nil {
			return "ui:" + u.SurfaceID
		}
	case pluginapi.OpSessionEvent:
		// 因为同一会话的连续观察事件（如 turn.started -> turn.finished -> session.opened）
		// 在并发派发下可能乱序覆写状态，所以按 sessionId 复用单键 FIFO 保序通道，同时保持跨会话并行。
		if ev, err := pluginapi.DecodeSessionEventBody(body); err == nil && ev.SessionID != "" {
			return "session:" + ev.SessionID
		}
	}
	return ""
}

func (p *peer) acquireUISurfaceTurnLocked(surfaceID string) (prevDone, myDone chan struct{}) {
	if p.uiSurfaceTail == nil {
		p.uiSurfaceTail = make(map[string]chan struct{})
	}
	prevDone = p.uiSurfaceTail[surfaceID]
	myDone = make(chan struct{})
	p.uiSurfaceTail[surfaceID] = myDone
	return prevDone, myDone
}

func (p *peer) releaseUISurfaceTurn(surfaceID string, myDone chan struct{}) {
	if myDone == nil {
		return
	}
	p.mu.Lock()
	if p.uiSurfaceTail[surfaceID] == myDone {
		delete(p.uiSurfaceTail, surfaceID)
	}
	p.mu.Unlock()
	close(myDone)
}

func (p *peer) waitUISurfaceTurn(ctx context.Context, prevDone chan struct{}) bool {
	if prevDone == nil {
		return ctx.Err() == nil
	}
	select {
	case <-prevDone:
		return ctx.Err() == nil
	case <-ctx.Done():
		return false
	}
}

func (p *peer) abortQueuedRequest(reqCtx context.Context, env pluginapi.Envelope, ch channelKind, reqCancel context.CancelFunc) {
	callErr := mapHandlerError(reqCtx, reqCtx.Err())
	reqCancel()
	p.mu.Lock()
	p.sendResponseError(env.ID, callErr)
	delete(p.activeInbound, env.ID)
	if p.inFlight[ch] > 0 {
		p.inFlight[ch]--
	}
	p.mu.Unlock()
}

func (p *peer) releaseNotifySlot(ch channelKind) {
	p.mu.Lock()
	if p.inFlight[ch] > 0 {
		p.inFlight[ch]--
	}
	p.mu.Unlock()
}

func (p *peer) acceptUIMount(surfaceID string, mountSeq uint64) bool {
	if mountSeq == 0 {
		return true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	state := p.uiMountState[surfaceID]
	if mountSeq < state.activeSeq || mountSeq <= state.unmountedSeq {
		return false
	}
	if p.uiMountState == nil {
		p.uiMountState = make(map[string]uiSurfaceSeqState)
	}
	state.activeSeq = mountSeq
	p.uiMountState[surfaceID] = state
	return true
}

func (p *peer) acceptUIUnmount(surfaceID string, mountSeq uint64) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	state := p.uiMountState[surfaceID]
	if mountSeq == 0 {
		// 因为无序号兼容卸载后仍可能到达旧序号的延迟挂载/卸载，所以先按当前 activeSeq 抬高 unmountedSeq 再清零 activeSeq。
		if state.activeSeq > state.unmountedSeq {
			state.unmountedSeq = state.activeSeq
		}
		state.activeSeq = 0
		if state.unmountedSeq > 0 {
			if p.uiMountState == nil {
				p.uiMountState = make(map[string]uiSurfaceSeqState)
			}
			p.uiMountState[surfaceID] = state
		}
		return true
	}
	stale := mountSeq < state.activeSeq || mountSeq <= state.unmountedSeq
	if mountSeq > state.unmountedSeq {
		state.unmountedSeq = mountSeq
	}
	if p.uiMountState == nil {
		p.uiMountState = make(map[string]uiSurfaceSeqState)
	}
	if stale {
		p.uiMountState[surfaceID] = state
		return false
	}
	state.activeSeq = 0
	p.uiMountState[surfaceID] = state
	return true
}

func (p *peer) activeUIMountSeq(surfaceID string) uint64 {
	if p == nil || surfaceID == "" {
		return 0
	}
	p.mu.Lock()
	seq := p.uiMountState[surfaceID].activeSeq
	p.mu.Unlock()
	return seq
}

func (p *peer) rollbackUIMount(surfaceID string, mountSeq uint64) {
	if p == nil || surfaceID == "" || mountSeq == 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	state := p.uiMountState[surfaceID]
	if state.activeSeq != mountSeq {
		return
	}
	state.activeSeq = 0
	if mountSeq > state.unmountedSeq {
		state.unmountedSeq = mountSeq
	}
	p.uiMountState[surfaceID] = state
}

func (p *peer) execUIMount(reqCtx context.Context, env pluginapi.Envelope) (json.RawMessage, *pluginapi.Error) {
	req, err := pluginapi.DecodeUIMountRequest(env.Body)
	if err != nil {
		return nil, toPluginError(err, pluginapi.CodeInvalidArgument)
	}
	p.server.mu.RLock()
	fn := p.server.onUIMount
	p.server.mu.RUnlock()
	if fn == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "ui.mount handler not registered")
	}
	// 因为异步替换可能使旧实例挂载晚于新实例到达，所以落后于当前活跃 mountSeq 的挂载直接忽略。
	if !p.acceptUIMount(req.SurfaceID, req.MountSeq) {
		return json.RawMessage(`{}`), nil
	}
	mounted := false
	defer func() {
		// 因为挂载回调失败或 panic 后宿主不会保留该次挂载，所以回滚活跃序号避免后续事件误填失效 mountSeq。
		if !mounted {
			p.rollbackUIMount(req.SurfaceID, req.MountSeq)
		}
	}()

	scope := &callScope{
		requestID: env.ID,
		sessionID: req.SessionID,
		surfaceID: req.SurfaceID,
		slotID:    req.SlotID,
		mountSeq:  req.MountSeq,
	}
	scope.active.Store(true)
	defer scope.active.Store(false)

	if err := fn(withCallScope(reqCtx, scope), req, p.host); err != nil {
		return nil, mapHandlerError(reqCtx, err)
	}
	mounted = true
	return json.RawMessage(`{}`), nil
}

func (p *peer) execUIUnmount(reqCtx context.Context, env pluginapi.Envelope) (json.RawMessage, *pluginapi.Error) {
	body, err := pluginapi.DecodeUIUnmountBody(env.Body)
	if err != nil {
		return nil, toPluginError(err, pluginapi.CodeInvalidArgument)
	}
	p.server.mu.RLock()
	fn := p.server.onUIUnmount
	p.server.mu.RUnlock()
	if fn == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "ui.unmount handler not registered")
	}
	// 因为旧表面异步卸载可能晚于新表面挂载到达，所以 mountSeq 落后于当前活跃表面时不得误卸。
	if !p.acceptUIUnmount(body.SurfaceID, body.MountSeq) {
		return json.RawMessage(`{}`), nil
	}

	scope := &callScope{requestID: env.ID, surfaceID: body.SurfaceID}
	scope.active.Store(true)
	defer scope.active.Store(false)

	if err := fn(withCallScope(reqCtx, scope), body, p.host); err != nil {
		return nil, mapHandlerError(reqCtx, err)
	}
	return json.RawMessage(`{}`), nil
}

func (p *peer) execUIRPC(reqCtx context.Context, env pluginapi.Envelope) (json.RawMessage, *pluginapi.Error) {
	var req pluginapi.UIRPCRequest
	if err := decodeStrictStruct(env.Body, &req); err != nil || req.SurfaceID == "" || req.Method == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid ui.rpc request")
	}
	p.server.mu.RLock()
	fn := p.server.onUIRPC
	p.server.mu.RUnlock()
	if fn == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "ui.rpc handler not registered")
	}

	scope := &callScope{requestID: env.ID, sessionID: req.SessionID, surfaceID: req.SurfaceID}
	scope.active.Store(true)
	defer scope.active.Store(false)

	res, err := fn(withCallScope(reqCtx, scope), req, p.host)
	if err != nil {
		return nil, mapHandlerError(reqCtx, err)
	}
	if len(res.Result) == 0 {
		res.Result = json.RawMessage(`{}`)
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidResult, "failed to encode ui.rpc response")
	}
	return encoded, nil
}

func (p *peer) execUIAction(reqCtx context.Context, env pluginapi.Envelope) (json.RawMessage, *pluginapi.Error) {
	req, err := decodeUIActionWireBody(env.Body)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid ui.action request")
	}
	p.server.mu.RLock()
	fn := p.server.onUIAction
	p.server.mu.RUnlock()
	if fn == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "ui.action handler not registered")
	}

	scope := &callScope{
		requestID: env.ID,
		sessionID: req.SessionID,
		surfaceID: req.SurfaceID,
		slotID:    req.SlotID,
	}
	scope.active.Store(true)
	defer scope.active.Store(false)

	if err := fn(withCallScope(reqCtx, scope), req, p.host); err != nil {
		return nil, mapHandlerError(reqCtx, err)
	}
	return json.RawMessage(`{}`), nil
}

func (p *peer) execHookEventRequest(reqCtx context.Context, env pluginapi.Envelope) (json.RawMessage, *pluginapi.Error) {
	ev, err := pluginapi.DecodeHookEvent(env.Body)
	if err != nil {
		return nil, toPluginError(err, pluginapi.CodeInvalidArgument)
	}
	fn := p.server.lookupHook(ev.Name)
	if fn == nil {
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "hook handler not registered")
	}
	if err := fn(reqCtx, ev); err != nil {
		return nil, mapHandlerError(reqCtx, err)
	}
	return json.RawMessage(`{}`), nil
}

func (p *peer) dispatchNotify(env pluginapi.Envelope, ch channelKind) {
	defer func() {
		_ = recover()
		p.mu.Lock()
		if p.inFlight[ch] > 0 {
			p.inFlight[ch]--
		}
		p.mu.Unlock()
	}()

	switch env.Op {
	case pluginapi.OpHookEvent:
		ev, err := pluginapi.DecodeHookEvent(env.Body)
		if err != nil {
			return
		}
		if fn := p.server.lookupHook(ev.Name); fn != nil {
			_ = fn(p.sessionCtx, ev)
		}
	case pluginapi.OpSessionEvent:
		ev, err := pluginapi.DecodeSessionEventBody(env.Body)
		if err != nil {
			return
		}
		p.server.mu.RLock()
		fn := p.server.onSessionEvent
		p.server.mu.RUnlock()
		if fn != nil {
			_ = fn(p.sessionCtx, ev)
		}
	case pluginapi.OpStateSync:
		body, err := pluginapi.DecodeStateSyncBody(env.Body)
		if err != nil {
			return
		}
		p.dispatchStateSync(body)
	case pluginapi.OpUIMount:
		req, err := pluginapi.DecodeUIMountRequest(env.Body)
		if err != nil {
			return
		}
		if !p.acceptUIMount(req.SurfaceID, req.MountSeq) {
			return
		}
		p.server.mu.RLock()
		fn := p.server.onUIMount
		p.server.mu.RUnlock()
		if fn != nil {
			mounted := false
			defer func() {
				if !mounted {
					p.rollbackUIMount(req.SurfaceID, req.MountSeq)
				}
			}()
			scope := &callScope{
				sessionID: req.SessionID,
				surfaceID: req.SurfaceID,
				slotID:    req.SlotID,
				mountSeq:  req.MountSeq,
			}
			scope.active.Store(true)
			defer scope.active.Store(false)
			if err := fn(withCallScope(p.sessionCtx, scope), req, p.host); err != nil {
				return
			}
			mounted = true
		}
	case pluginapi.OpUIUnmount:
		body, err := pluginapi.DecodeUIUnmountBody(env.Body)
		if err != nil {
			return
		}
		if !p.acceptUIUnmount(body.SurfaceID, body.MountSeq) {
			return
		}
		p.server.mu.RLock()
		fn := p.server.onUIUnmount
		p.server.mu.RUnlock()
		if fn != nil {
			scope := &callScope{surfaceID: body.SurfaceID}
			scope.active.Store(true)
			defer scope.active.Store(false)
			_ = fn(withCallScope(p.sessionCtx, scope), body, p.host)
		}
	}
}

// DecodeUIActionEvent 从 UIActionRequest.Payload 解码原生轻槽位 ActionEvent。
func DecodeUIActionEvent(req pluginapi.UIActionRequest) (uischema.ActionEvent, error) {
	if len(req.Payload) == 0 {
		return uischema.ActionEvent{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "ui.action payload is empty")
	}
	ev, err := uischema.DecodeActionEvent(req.Payload)
	if err != nil {
		return uischema.ActionEvent{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
	}
	return ev, nil
}

func decodeUIActionWireBody(raw json.RawMessage) (pluginapi.UIActionRequest, error) {
	var req pluginapi.UIActionRequest
	if err := decodeStrictStruct(raw, &req); err == nil && req.SurfaceID != "" && req.ActionID != "" {
		return req, nil
	}
	// 兼容直接发送原生轻槽位 uischema.ActionEvent 的 ui.action 载荷。
	ev, err := uischema.DecodeActionEvent(raw)
	if err != nil {
		return pluginapi.UIActionRequest{}, err
	}
	return pluginapi.UIActionRequest{
		SurfaceID: ev.DocumentID,
		SlotID:    string(ev.Slot),
		ActionID:  ev.ActionID,
		Payload:   cloneRaw(raw),
	}, nil
}

func decodeStrictStruct(raw json.RawMessage, dst any) error {
	if len(raw) == 0 || len(raw) > pluginapi.MaxFrameBytes {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid json body size")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "trailing json data")
	}
	return nil
}
