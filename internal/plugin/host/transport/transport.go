// transport.go 管理宿主侧 v2 四通道并发 stdio 传输连接、读写循环、生命周期关闭与观测指标。
package transport

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/host/uibatch"
)

const defaultEngineTurnIdleTimeout = 10 * time.Minute

// Child 抽象由隔离启动器返回的外部进程及其 stdio 管道与进程树回收接口。
type Child interface {
	PID() int
	Stdin() io.WriteCloser
	Stdout() io.ReadCloser
	Stderr() io.ReadCloser
	Kill() error
	Wait() error
}

type hostCallResult struct {
	body json.RawMessage
	err  *pluginapi.Error
}

type cancelGraceEntry struct {
	timer     uibatch.Stoppable
	onAck     func()
	onTimeout func()
}

type activeToolCall struct {
	reqID      string
	onProgress func(pluginapi.ToolProgress)
	renewCh    chan struct{}
}

type activeEngineTurn struct {
	reqID      string
	sessionID  string
	onEvent    func(pluginapi.EngineTurnEvent)
	renewCh    chan struct{}
	turnCtx    context.Context
	turnCancel context.CancelFunc
	activeCaps int
}

// Callbacks 配置宿主传输层在收到致命故障、能力请求、动态同步与双层 UI 通知时的回调。
type Callbacks struct {
	PluginID              string
	DisplayName           string
	Generation            string
	InstanceGen           uint64
	AllowUIPublish        bool
	UIBatch               *uibatch.UIBatch
	Clock                 uibatch.Clock
	CancelGrace           time.Duration
	EngineTurnIdleTimeout time.Duration
	EngineTurnHardTimeout time.Duration
	OnFatal               func(err error, protocolFault bool)
	OnCapabilityDeny      func()
	OnUIDrop              func()
	Caller                func() capgate.CallerIdentity
	CapabilityRouter      capgate.Router
	OnToolsSync           func(tools []pluginapi.ToolDef)
	OnUIHTMLPublish       func(body pluginapi.UIPublishBody)
	OnHostAction          func(ctx context.Context, req pluginapi.UIHostActionRequest) (json.RawMessage, error)
	OnServiceCall         func(ctx context.Context, caller capgate.CallerIdentity, req pluginapi.ServiceCallRequest) (pluginapi.ServiceCallResponse, error)
	OnProviderChanged     func(body pluginapi.ProviderChangedBody)
	OnStateSync           func(body pluginapi.StateSyncBody)
}

// HostTransport 实现宿主侧 v2 四通道并发 stdio 线协议的多路复用、能力网关派发、进度流与精准取消。
type HostTransport struct {
	cb                    Callbacks
	writer                *hostBoundedWriter
	stdout                io.ReadCloser
	stderr                io.ReadCloser
	toolIdleTimeout       time.Duration // 缺省为 DefaultToolTimeoutMs，单测可覆写以确定性验证 tool.progress 续期
	engineTurnIdleTimeout time.Duration // 缺省为 10 分钟（对齐内置流式空闲超时），单测可覆写以确定性验证回合续期与超时
	engineTurnHardTimeout time.Duration // 缺省为 pluginapi.MaxTimeoutMs（30 分钟），单测可覆写以确定性验证人工等待期暂停硬超时

	// sendReqMu 串行化请求 ID 分配、pending 登记与单 FIFO 入队，确保线上 h:<seq> 严格单调递增。
	sendReqMu sync.Mutex

	mu              sync.Mutex
	closed          bool
	closedCh        chan struct{}
	closeErr        error
	closeProtoFault bool
	nextHostSeq     uint64
	lastPluginSeq   uint64
	pending         map[string]chan hostCallResult
	toolCalls       map[string]*activeToolCall
	engineTurns     map[string]*activeEngineTurn
	tombstones      *hostTombstones
	cancelGraces    map[string]*cancelGraceEntry
	inboundCaps     map[string]context.CancelFunc

	stderrBytes atomic.Int64
	readDone    chan struct{}
	stderrDone  chan struct{}
}

// NewHostTransport 构造宿主侧 v2 并发 stdio 传输层并启动 stdout/stderr 后台读循环。
func NewHostTransport(child Child, cb Callbacks) *HostTransport {
	if cb.Clock == nil {
		cb.Clock = uibatch.RealClock{}
	}
	if cb.CancelGrace <= 0 {
		cb.CancelGrace = 250 * time.Millisecond
	}
	idleTimeout := cb.EngineTurnIdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = defaultEngineTurnIdleTimeout
	}
	t := &HostTransport{
		cb:                    cb,
		stdout:                child.Stdout(),
		stderr:                child.Stderr(),
		toolIdleTimeout:       time.Duration(pluginapi.DefaultToolTimeoutMs) * time.Millisecond,
		engineTurnIdleTimeout: idleTimeout,
		engineTurnHardTimeout: cb.EngineTurnHardTimeout,
		closedCh:              make(chan struct{}),
		pending:               make(map[string]chan hostCallResult),
		toolCalls:             make(map[string]*activeToolCall),
		engineTurns:           make(map[string]*activeEngineTurn),
		tombstones:            newHostTombstones(),
		cancelGraces:          make(map[string]*cancelGraceEntry),
		inboundCaps:           make(map[string]context.CancelFunc),
		readDone:              make(chan struct{}),
		stderrDone:            make(chan struct{}),
	}
	t.writer = newHostBoundedWriter(child.Stdin(), func(err error) {
		// 子进程写完坏帧后立刻退出时 stdin 写端可能先遇到 EPIPE；
		// 先有界等待 readStdoutLoop 排空 stdout 并结算精确协议错，避免提前覆盖为 process_exited。
		go func() {
			drainTimer := time.NewTimer(200 * time.Millisecond)
			select {
			case <-t.readDone:
			case <-t.closedCh:
			case <-drainTimer.C:
			}
			drainTimer.Stop()
			t.fail(err, false)
		}()
	})
	go t.readStdoutLoop()
	go t.drainStderrLoop()
	return t
}

func (t *HostTransport) drainStderrLoop() {
	defer close(t.stderrDone)
	if t.stderr == nil {
		return
	}
	// 持续排空 stderr，防止子进程写满 OS 管道阻塞主协议，绝不将原始 stderr 泄漏到业务结果或公共日志。
	buf := make([]byte, 4096)
	for {
		n, err := t.stderr.Read(buf)
		if n > 0 {
			t.stderrBytes.Add(int64(n))
		}
		if err != nil {
			return
		}
	}
}

func (t *HostTransport) readStdoutLoop() {
	defer close(t.readDone)
	if t.stdout == nil {
		t.fail(io.EOF, false)
		return
	}
	br := bufio.NewReaderSize(t.stdout, 64*1024)
	for {
		env, err := pluginapi.ReadFrame(br)
		if err != nil {
			if errors.Is(err, io.EOF) {
				t.fail(io.EOF, false)
				return
			}
			var perr *pluginapi.Error
			isProto := errors.As(err, &perr) && perr.Code == pluginapi.CodeProtocolError
			t.fail(err, isProto)
			return
		}
		if err := t.handleFrame(env); err != nil {
			t.fail(err, true)
			return
		}
	}
}

func (t *HostTransport) terminalErrLocked() *pluginapi.Error {
	if t.closeProtoFault {
		return pluginapi.NewError(pluginapi.CodeProtocolError, "plugin protocol violation")
	}
	if t.closeErr != nil {
		var perr *pluginapi.Error
		if errors.As(t.closeErr, &perr) {
			return normalizeHostPluginErr(perr)
		}
	}
	return pluginapi.NewError(pluginapi.CodeProcessExited, "plugin process exited")
}

func (t *HostTransport) terminalErr() *pluginapi.Error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.terminalErrLocked()
}

func (t *HostTransport) fail(err error, protocolFault bool) {
	t.closeInternal(err, protocolFault, true)
}

func (t *HostTransport) closeInternal(err error, protocolFault bool, notifyFatal bool) {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	t.closeErr = err
	t.closeProtoFault = protocolFault
	close(t.closedCh)

	exitErr := t.terminalErrLocked()
	for id, ch := range t.pending {
		delete(t.pending, id)
		t.tombstones.add(id)
		ch <- hostCallResult{err: exitErr}
	}
	var acks []func()
	for id, entry := range t.cancelGraces {
		if entry.timer != nil {
			entry.timer.Stop()
		}
		delete(t.cancelGraces, id)
		if entry.onAck != nil {
			acks = append(acks, entry.onAck)
		}
	}
	for id, cancel := range t.inboundCaps {
		delete(t.inboundCaps, id)
		cancel()
	}
	for _, entry := range t.engineTurns {
		if entry.turnCancel != nil {
			entry.turnCancel()
		}
	}
	clear(t.toolCalls)
	clear(t.engineTurns)
	t.mu.Unlock()

	// 在释放 transport.mu (L4) 后再触发取消确认回调，严格遵守 L1->L2->L3->L4 锁序防 ABBA 死锁。
	for _, ack := range acks {
		ack()
	}

	t.writer.close()
	if t.stdout != nil {
		// 管道可能已被对端或进程退出关闭，忽略关闭错误。
		_ = t.stdout.Close()
	}
	if t.stderr != nil {
		// 管道可能已被对端或进程退出关闭，忽略关闭错误。
		_ = t.stderr.Close()
	}
	if notifyFatal && t.cb.OnFatal != nil {
		t.cb.OnFatal(err, protocolFault)
	}
}

// CloseWithErr 以指定错误关闭传输层，唤醒所有在途请求并取消全部活跃入站处理器。
func (t *HostTransport) CloseWithErr(err error) {
	if err == nil {
		t.CloseClean()
		return
	}
	var perr *pluginapi.Error
	isProto := errors.As(err, &perr) && perr.Code == pluginapi.CodeProtocolError
	t.closeInternal(err, isProto, true)
}

// CloseClean 优雅关闭传输连接，不触发 OnFatal 回调。
func (t *HostTransport) CloseClean() {
	t.closeInternal(io.EOF, false, false)
}

// Done 返回传输连接关闭时的只读通知通道。
func (t *HostTransport) Done() <-chan struct{} { return t.closedCh }

// ReadDone 返回 stdout 读循环退出信号通道。
func (t *HostTransport) ReadDone() <-chan struct{} { return t.readDone }

// StderrDone 返回 stderr 读循环退出信号通道。
func (t *HostTransport) StderrDone() <-chan struct{} { return t.stderrDone }

// StderrBytes 返回连接生命周期内从插件 stderr 排空的总字节数。
func (t *HostTransport) StderrBytes() int64 { return t.stderrBytes.Load() }

func (t *HostTransport) callerIdentity() capgate.CallerIdentity {
	if t.cb.Caller != nil {
		id := t.cb.Caller()
		if id.PluginID == "" {
			id.PluginID = t.cb.PluginID
		}
		if id.Generation == "" {
			id.Generation = t.cb.Generation
		}
		if id.InstanceGen == 0 {
			id.InstanceGen = t.cb.InstanceGen
		}
		return id
	}
	return capgate.CallerIdentity{
		PluginID:    t.cb.PluginID,
		Generation:  t.cb.Generation,
		InstanceGen: t.cb.InstanceGen,
	}
}

func (t *HostTransport) toolIdleBudget() time.Duration {
	if t.toolIdleTimeout > 0 {
		return t.toolIdleTimeout
	}
	return time.Duration(pluginapi.DefaultToolTimeoutMs) * time.Millisecond
}

func (t *HostTransport) engineTurnIdleBudget() time.Duration {
	if t.engineTurnIdleTimeout > 0 {
		return t.engineTurnIdleTimeout
	}
	return defaultEngineTurnIdleTimeout
}
