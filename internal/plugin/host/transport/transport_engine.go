// transport_engine.go 实现 v2.1 外部智能体引擎 RPC/流式回合续期传输与 process.stdio_event 宿主通知派发。
package transport

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const (
	defaultEngineModelsBudgetMs = 30000
	defaultEngineSteerBudgetMs  = 5000
)

// ListEngineModels 查询外部引擎插件暴露的可用模型列表（engine.models）。
func (t *HostTransport) ListEngineModels(ctx context.Context, req pluginapi.EngineModelsRequest) (pluginapi.EngineModelsResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return pluginapi.EngineModelsResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode engine.models")
	}
	if _, err := pluginapi.DecodeEngineModelsRequest(raw); err != nil {
		return pluginapi.EngineModelsResponse{}, err
	}
	budget := EffectiveBudgetMs(ctx, defaultEngineModelsBudgetMs)
	if budget <= 0 {
		return pluginapi.EngineModelsResponse{}, pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "engine.models deadline exceeded")
	}
	respBody, _, err := t.Request(ctx, pluginapi.OpEngineModels, raw, budget, false, nil, nil)
	if err != nil {
		return pluginapi.EngineModelsResponse{}, err
	}
	return pluginapi.DecodeEngineModelsResponse(respBody)
}

// StartEngineTurn 发起外部引擎流式回合（engine.turn_start），按 turnId 路由 engine.turn_event 并滑动续期活动计时器。
func (t *HostTransport) StartEngineTurn(ctx context.Context, req pluginapi.EngineTurnRequest, onEvent func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := checkContextErr(ctx); err != nil {
		return pluginapi.EngineTurnResult{}, err
	}
	if req.TurnID == "" || req.SessionID == "" || req.EngineID == "" {
		return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "turnId, sessionId and engineId are required")
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode engine.turn_start")
	}
	if _, err := pluginapi.DecodeEngineTurnRequest(raw); err != nil {
		return pluginapi.EngineTurnResult{}, err
	}

	hardMs := t.engineTurnHardBudgetMs(ctx)
	if hardMs <= 0 {
		return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "engine turn deadline exceeded")
	}
	hardDur := time.Duration(hardMs) * time.Millisecond
	idleDur := t.engineTurnIdleBudget()
	if hardDur < idleDur {
		idleDur = hardDur
	}

	t.sendReqMu.Lock()
	t.mu.Lock()
	if t.closed {
		termErr := t.terminalErrLocked()
		t.mu.Unlock()
		t.sendReqMu.Unlock()
		return pluginapi.EngineTurnResult{}, termErr
	}
	if _, dup := t.engineTurns[req.TurnID]; dup {
		t.mu.Unlock()
		t.sendReqMu.Unlock()
		return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "duplicate active engine turnId")
	}
	t.nextHostSeq++
	reqID := pluginapi.FormatRequestID('h', t.nextHostSeq)
	respCh := make(chan hostCallResult, 1)
	turnCtx, turnCancel := context.WithCancel(ctx)
	entry := &activeEngineTurn{
		reqID:      reqID,
		sessionID:  req.SessionID,
		onEvent:    onEvent,
		renewCh:    make(chan struct{}, 1),
		turnCtx:    turnCtx,
		turnCancel: turnCancel,
	}
	t.pending[reqID] = respCh
	t.engineTurns[req.TurnID] = entry
	t.mu.Unlock()

	env := pluginapi.Envelope{
		V:         pluginapi.ProtocolVersion,
		Kind:      pluginapi.KindRequest,
		ID:        reqID,
		Op:        pluginapi.OpEngineTurnStart,
		TimeoutMs: hardMs,
		Body:      raw,
	}
	if enqErr := t.writer.enqueue(env, false); enqErr != nil {
		turnCancel()
		closedNow, termErr := t.cleanupFailedEngineTurnSend(reqID, req.TurnID, entry)
		t.sendReqMu.Unlock()
		if closedNow {
			return pluginapi.EngineTurnResult{}, termErr
		}
		return pluginapi.EngineTurnResult{}, ToHostPluginErr(enqErr, pluginapi.CodeBusy)
	}
	t.sendReqMu.Unlock()

	defer func() {
		turnCancel()
		t.mu.Lock()
		if t.engineTurns[req.TurnID] == entry {
			delete(t.engineTurns, req.TurnID)
		}
		t.mu.Unlock()
	}()

	return t.awaitEngineTurnResult(ctx, reqID, req.TurnID, req.SessionID, respCh, entry.renewCh, turnCancel, idleDur, hardDur)
}

func (t *HostTransport) cleanupFailedEngineTurnSend(reqID, turnID string, entry *activeEngineTurn) (bool, *pluginapi.Error) {
	t.mu.Lock()
	delete(t.pending, reqID)
	t.tombstones.add(reqID)
	if t.engineTurns[turnID] == entry {
		delete(t.engineTurns, turnID)
	}
	closedNow := t.closed
	termErr := t.terminalErrLocked()
	t.mu.Unlock()
	return closedNow, termErr
}

func (t *HostTransport) engineTurnHardBudgetMs(ctx context.Context) int {
	fallbackMs := pluginapi.MaxTimeoutMs
	if t != nil && t.engineTurnHardTimeout > 0 {
		if customMs := int(t.engineTurnHardTimeout / time.Millisecond); customMs > 0 && customMs < fallbackMs {
			fallbackMs = customMs
		}
	}
	return EffectiveBudgetMs(ctx, fallbackMs)
}

func stopAndDrainTimer(tm *time.Timer) {
	if tm == nil {
		return
	}
	if !tm.Stop() {
		select {
		case <-tm.C:
		default:
		}
	}
}

func (t *HostTransport) awaitEngineTurnResult(
	ctx context.Context,
	reqID string,
	turnID string,
	sessionID string,
	respCh <-chan hostCallResult,
	renewCh <-chan struct{},
	turnCancel context.CancelFunc,
	idleDur time.Duration,
	hardDur time.Duration,
) (pluginapi.EngineTurnResult, error) {
	idleTimer := time.NewTimer(idleDur)
	defer idleTimer.Stop()
	hardTimer := time.NewTimer(hardDur)
	defer hardTimer.Stop()
	hardCh := hardTimer.C
	hardRemaining := hardDur
	hardStartedAt := time.Now()
	hardPaused := false

	// 人工审批、提问或宿主带外工具挂起期间同步暂停 hardTimer，并在结束后按剩余预算恢复，
	// 防止用户长时间审阅 Plan/Diff 时 30 分钟硬超时误杀活跃回合。
	syncHardTimer := func() {
		hasCap := t.engineTurnHasActiveCap(turnID)
		if hasCap && !hardPaused {
			elapsed := time.Since(hardStartedAt)
			hardRemaining -= elapsed
			if hardRemaining < 0 {
				hardRemaining = 0
			}
			stopAndDrainTimer(hardTimer)
			hardCh = nil
			hardPaused = true
			return
		}
		if !hasCap && hardPaused {
			hardStartedAt = time.Now()
			hardTimer.Reset(hardRemaining)
			hardCh = hardTimer.C
			hardPaused = false
		}
	}

	abortTurn := func(reason string) {
		if turnCancel != nil {
			turnCancel()
		}
		// 尽力通知插件取消当前回合；连接已断开或队列满时忽略发送错误，外层随即返回错误。
		_ = t.CancelEngineTurn(pluginapi.EngineTurnCancelBody{
			TurnID:    turnID,
			SessionID: sessionID,
			Reason:    reason,
		})
		// 未注册取消宽限回调，仅移入 tombstone 并发送 cancel，返回值恒为 false。
		_ = t.handleLocalAbort(reqID, nil, nil)
	}

	for {
		select {
		case resp := <-respCh:
			if resp.err != nil {
				return pluginapi.EngineTurnResult{}, resp.err
			}
			return pluginapi.DecodeEngineTurnResult(resp.body)
		case <-renewCh:
			stopAndDrainTimer(idleTimer)
			idleTimer.Reset(idleDur)
			syncHardTimer()
		case <-t.closedCh:
			select {
			case resp := <-respCh:
				if resp.err != nil {
					return pluginapi.EngineTurnResult{}, resp.err
				}
				return pluginapi.DecodeEngineTurnResult(resp.body)
			default:
				return pluginapi.EngineTurnResult{}, t.terminalErr()
			}
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				abortTurn("deadline_exceeded")
				return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "engine turn deadline exceeded")
			}
			abortTurn("cancelled")
			return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeCancelled, "engine turn cancelled")
		case <-idleTimer.C:
			if t.engineTurnHasActiveCap(turnID) {
				idleTimer.Reset(idleDur)
				syncHardTimer()
				continue
			}
			abortTurn("idle_timeout")
			return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "engine turn idle timeout exceeded")
		case <-hardCh:
			if t.engineTurnHasActiveCap(turnID) {
				hardRemaining = 0
				hardCh = nil
				hardPaused = true
				continue
			}
			abortTurn("max_duration")
			return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "engine turn maximum duration exceeded")
		}
	}
}

// SteerEngineTurn 向运行中的外部引擎回合追加指令（engine.turn_steer）。
func (t *HostTransport) SteerEngineTurn(ctx context.Context, req pluginapi.EngineTurnSteerRequest) (pluginapi.EngineTurnSteerResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if req.TurnID == "" || req.SessionID == "" || req.EngineID == "" || req.Text == "" {
		return pluginapi.EngineTurnSteerResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "turnId, sessionId, engineId and text are required")
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return pluginapi.EngineTurnSteerResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode engine.turn_steer")
	}
	if _, err := pluginapi.DecodeEngineTurnSteerRequest(raw); err != nil {
		return pluginapi.EngineTurnSteerResponse{}, err
	}
	budget := EffectiveBudgetMs(ctx, defaultEngineSteerBudgetMs)
	if budget <= 0 {
		return pluginapi.EngineTurnSteerResponse{}, pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "engine.turn_steer deadline exceeded")
	}
	respBody, _, err := t.Request(ctx, pluginapi.OpEngineTurnSteer, raw, budget, false, nil, nil)
	if err != nil {
		return pluginapi.EngineTurnSteerResponse{}, err
	}
	return pluginapi.DecodeEngineTurnSteerResponse(respBody)
}

// CancelEngineTurn 经控制通道发送引擎回合取消通知（engine.turn_cancel，control: true）。
func (t *HostTransport) CancelEngineTurn(body pluginapi.EngineTurnCancelBody) error {
	if body.TurnID == "" || body.SessionID == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "turnId and sessionId are required")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode engine.turn_cancel")
	}
	if _, err := pluginapi.DecodeEngineTurnCancelBody(raw); err != nil {
		return err
	}
	return t.sendNotify(nil, pluginapi.OpEngineTurnCancel, raw, true)
}

// SendProcessStdioEvent 编码并经普通业务通道发送受控子进程 stdio 流式通知（process.stdio_event）。
func (t *HostTransport) SendProcessStdioEvent(ev pluginapi.ProcessStdioEvent) error {
	if ev.ProcID == "" || ev.Kind == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "procId and kind are required")
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode process.stdio_event")
	}
	if _, err := pluginapi.DecodeProcessStdioEvent(raw); err != nil {
		return err
	}
	if len(raw) > pluginapi.MaxFrameBytes {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "process.stdio_event exceeds frame size limit")
	}
	return t.sendNotify(nil, pluginapi.OpProcessStdioEvent, raw, false)
}

func (t *HostTransport) handleEngineTurnEvent(raw json.RawMessage) {
	ev, err := pluginapi.DecodeEngineTurnEvent(raw)
	if err != nil {
		return
	}
	t.mu.Lock()
	entry := t.engineTurns[ev.TurnID]
	var (
		onEvent func(pluginapi.EngineTurnEvent)
		renewCh chan struct{}
	)
	if entry != nil && (entry.sessionID == "" || entry.sessionID == ev.SessionID) {
		onEvent = entry.onEvent
		renewCh = entry.renewCh
	}
	t.mu.Unlock()

	if renewCh != nil {
		select {
		case renewCh <- struct{}{}:
		default:
		}
	}
	if onEvent != nil {
		onEvent(ev)
	}
}

// HoldEngineTurnActivity 在宿主带外工具（如 mcpbridge）执行期间暂停对应外部引擎回合的空闲计时并在结束时续期。
func (t *HostTransport) HoldEngineTurnActivity(turnID string) func() {
	entry := t.beginEngineTurnCap(turnID)
	if entry == nil {
		return func() {}
	}
	var once sync.Once
	return func() {
		once.Do(func() { t.endEngineTurnCap(entry) })
	}
}

func (t *HostTransport) beginEngineTurnCap(turnID string) *activeEngineTurn {
	if turnID == "" {
		return nil
	}
	t.mu.Lock()
	entry := t.engineTurns[turnID]
	var renewCh chan struct{}
	if entry != nil {
		entry.activeCaps++
		renewCh = entry.renewCh
	}
	t.mu.Unlock()
	if renewCh != nil {
		select {
		case renewCh <- struct{}{}:
		default:
		}
	}
	return entry
}

func (t *HostTransport) endEngineTurnCap(entry *activeEngineTurn) {
	if entry == nil {
		return
	}
	t.mu.Lock()
	if entry.activeCaps > 0 {
		entry.activeCaps--
	}
	renewCh := entry.renewCh
	t.mu.Unlock()
	if renewCh != nil {
		select {
		case renewCh <- struct{}{}:
		default:
		}
	}
}

func (t *HostTransport) engineTurnHasActiveCap(turnID string) bool {
	if turnID == "" {
		return false
	}
	t.mu.Lock()
	entry := t.engineTurns[turnID]
	active := entry != nil && entry.activeCaps > 0
	t.mu.Unlock()
	return active
}
