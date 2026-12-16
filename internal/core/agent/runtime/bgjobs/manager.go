// manager.go 实现会话级后台任务与 monitor 的生命周期启动、120s 接管与流式日志/送达收尾编排。
package bgjobs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"plume/internal/core/workspace/sandbox"
	"plume/internal/core/workspace/scratch"
	"plume/internal/infra/redact"
)

// JobKind 区分普通后台命令与流式分批监视器。
type JobKind string

// KindCommand 与 KindMonitor 区分后台作业是一次性命令还是持续流式监视器。
const (
	KindCommand JobKind = "command"
	KindMonitor JobKind = "monitor"
)

// JobStatus 标识后台任务当前生命周期状态。
type JobStatus string

// StatusRunning 等常量枚举后台作业从运行、停止中到终态的完整生命周期。
const (
	StatusRunning  JobStatus = "running"
	StatusStopping JobStatus = "stopping"
	StatusExited   JobStatus = "exited"
	StatusFailed   JobStatus = "failed"
	StatusStopped  JobStatus = "stopped"
)

// DefaultPollWaitInterval 与 DefaultSoftStopGrace 定义后台作业默认轮询等待与软停止宽限时长。
const (
	DefaultPollWaitInterval = 30 * time.Second
	DefaultSoftStopGrace    = 3 * time.Second
	closeAllWaitGrace       = 2 * time.Second
)

// JobSnapshot 是供 UI 面板、环境卡片与测试读取的只读任务快照。
type JobSnapshot struct {
	ID          string
	SessionID   string
	ToolCallID  string
	Kind        JobKind
	Command     string
	Description string
	CWD         string
	Status      JobStatus
	PID         int
	ExitCode    *int
	ErrText     string
	LogPath     string
	LogAddress  string
	Standing    bool // Dev Server 或 monitor 不挡会话闲置
	StartedAt   time.Time
	FinishedAt  *time.Time
	Advertised  []AdvertisedURL
}

// LaunchRequest 描述启动或接管一条后台命令/监视任务的参数。
type LaunchRequest struct {
	SessionID       string
	ToolCallID      string
	Kind            JobKind
	Command         string
	Description     string
	CWD             string
	Policy          sandbox.Policy
	TopLevelDeliver bool // 仅顶层会话允许后台完成/批次自动送达
	MaxEvents       int
	IdleTimeout     time.Duration
	GatherDelay     time.Duration
	MinInterval     time.Duration
}

// ReadResult 返回一次 bash_output 增量读取结果。
type ReadResult struct {
	Snapshot  JobSnapshot
	Output    string
	Truncated bool
	Killed    bool
}

// DeliverFunc 接收后台任务完成或 monitor 分批送达文本（通常接线到 delivery.BackgroundCoalescer）。
type DeliverFunc func(sessionID, jobID, payload string)

// Manager 统一管理所有会话的后台命令与监视器。
type Manager struct {
	scratch           *scratch.Manager
	deliver           DeliverFunc
	onChanged         func(sessionID string)
	onRetract         func(sessionID, jobID string)
	snapshotListeners func(context.Context) (map[int]int, []tcpListener, error)
	listenProbeDelays []time.Duration
	pollWaitInterval  time.Duration
	softStopGrace     time.Duration

	mu      sync.Mutex
	seq     atomic.Uint64
	jobs    map[string]*jobEntry
	stopped map[string]map[string]bool // sessionID -> dropped toolCallIDs
}

type jobEntry struct {
	mu           sync.Mutex
	id           string
	sessionID    string
	toolCallID   string
	kind         JobKind
	command      string
	description  string
	cwd          string
	status       JobStatus
	pid          int
	exitCode     *int
	errText      string
	logPath      string
	logAddress   string
	logFile      *os.File
	standing     bool
	channelAlive bool
	quiet        bool
	readFinal    bool
	startedAt    time.Time
	finishedAt   *time.Time
	lastReadAt   time.Time
	proc         *sandbox.RunningProc
	allBuf       *OutputBuffer
	unreadBuf    *OutputBuffer
	serving      ServingDetector
	monitor      *monitorRunner
	doneCh       chan struct{}
	wakeCh       chan struct{}
	cancel       context.CancelFunc
}

// NewManager 创建后台任务管理器；deliver 与 onChanged 均可为 nil。
func NewManager(scratchMgr *scratch.Manager, deliver DeliverFunc, onChanged func(sessionID string)) *Manager {
	return &Manager{
		scratch:           scratchMgr,
		deliver:           deliver,
		onChanged:         onChanged,
		snapshotListeners: snapshotOSListeners,
		listenProbeDelays: []time.Duration{
			250 * time.Millisecond,
			750 * time.Millisecond,
			2 * time.Second,
			5 * time.Second,
		},
		pollWaitInterval: DefaultPollWaitInterval,
		softStopGrace:    DefaultSoftStopGrace,
		jobs:             map[string]*jobEntry{},
		stopped:          map[string]map[string]bool{},
	}
}

// SetOnRetract 注册通知撤回回调：当任务终态已被 bash_output 读取或任务被 Kill/StopSession 时调用，
// 供投递总线撤回尚未被模型消费的同 jobID 完工通知。
func (m *Manager) SetOnRetract(fn func(sessionID, jobID string)) {
	m.mu.Lock()
	m.onRetract = fn
	m.mu.Unlock()
}

// SetListenProbeSchedule 供测试调整后台进程 OS 监听端口晋升探测的退避间隔列表。
func (m *Manager) SetListenProbeSchedule(delays ...time.Duration) {
	m.mu.Lock()
	m.listenProbeDelays = append([]time.Duration(nil), delays...)
	m.mu.Unlock()
}

// SetPollWaitInterval 供测试调整 bash_output 连续轮询退避时长（默认 30s）。
func (m *Manager) SetPollWaitInterval(d time.Duration) {
	m.mu.Lock()
	m.pollWaitInterval = d
	m.mu.Unlock()
}

// SetSoftStopGrace 供测试调整软停超时后自动升级强杀的宽限时长（默认 3s）。
func (m *Manager) SetSoftStopGrace(d time.Duration) {
	m.mu.Lock()
	m.softStopGrace = d
	m.mu.Unlock()
}

// Launch 立即在后台启动一条命令或 monitor 监视任务。
func (m *Manager) Launch(req LaunchRequest) (JobSnapshot, error) {
	if req.Kind == "" {
		req.Kind = KindCommand
	}
	// 提前物化当前会话 scratch 目录并创建日志，避免 Windows 沙箱准备阶段对尚不存在的 ScratchDir 授权失败。
	var logPath, logAddr string
	var logFile *os.File
	if m.scratch != nil && req.SessionID != "" {
		if p, f, lerr := m.scratch.CreateToolOutputLog(req.SessionID); lerr == nil {
			logPath, logFile = p, f
			logAddr = "scratch://tool-output/" + filepath.Base(p)
		}
	}

	runCtx, cancel := context.WithCancel(context.Background())
	prep, err := sandbox.PrepareCommand(runCtx, req.Policy, req.Command, req.CWD)
	if err != nil {
		if logFile != nil {
			_ = logFile.Close()
		}
		cancel()
		return JobSnapshot{}, err
	}

	prefix := "job"
	if req.Kind == KindMonitor {
		prefix = "mon"
	}
	id := fmt.Sprintf("%s-%d", prefix, m.seq.Add(1))
	entry := &jobEntry{
		id:           id,
		sessionID:    req.SessionID,
		toolCallID:   req.ToolCallID,
		kind:         req.Kind,
		command:      req.Command,
		description:  req.Description,
		cwd:          req.CWD,
		status:       StatusRunning,
		logPath:      logPath,
		logAddress:   logAddr,
		logFile:      logFile,
		standing:     req.Kind == KindMonitor,
		channelAlive: req.TopLevelDeliver,
		startedAt:    time.Now(),
		allBuf:       NewOutputBuffer(1),
		unreadBuf:    NewOutputBuffer(1),
		doneCh:       make(chan struct{}),
		wakeCh:       make(chan struct{}, 1),
		cancel:       cancel,
	}

	if req.Kind == KindMonitor {
		entry.monitor = newMonitorRunner(MonitorConfig{
			JobID:       id,
			Command:     req.Command,
			LogPath:     logPath,
			MaxEvents:   req.MaxEvents,
			IdleTimeout: req.IdleTimeout,
			GatherDelay: req.GatherDelay,
			MinInterval: req.MinInterval,
			OnBatch: func(payload string) {
				entry.mu.Lock()
				alive := entry.channelAlive && !entry.quiet
				entry.mu.Unlock()
				if alive && m.deliver != nil {
					m.deliver(req.SessionID, id, payload)
				}
			},
			OnSelfStop: func(_ string) {
				_ = m.Kill(id, true)
			},
		})
	}

	pr, pw := io.Pipe()
	prep.Cmd.Stdout = pw
	prep.Cmd.Stderr = pw

	rp, err := prep.Start()
	if err != nil {
		_ = pw.Close()
		_ = pr.Close()
		if logFile != nil {
			_ = logFile.Close()
		}
		if entry.monitor != nil {
			entry.monitor.Close()
		}
		cancel()
		return JobSnapshot{}, err
	}
	entry.proc = rp
	entry.pid = rp.PID()

	m.mu.Lock()
	m.jobs[id] = entry
	m.mu.Unlock()
	m.notifyChanged(req.SessionID)

	go m.streamAndWait(entry, pr, pw, rp)
	return entry.snapshot(), nil
}

// Adopt 将运行满 120s 仍未结束的前台命令无缝接管为后台任务（继续写原日志与共享缓冲）。
func (m *Manager) Adopt(
	req LaunchRequest,
	proc *sandbox.RunningProc,
	cancel context.CancelFunc,
	logPath string,
	logFile *os.File,
	seen *OutputBuffer,
	pr *io.PipeReader,
	pw *io.PipeWriter,
) JobSnapshot {
	if seen == nil {
		seen = NewOutputBuffer(1)
	}
	id := fmt.Sprintf("job-%d", m.seq.Add(1))
	logAddr := ""
	if logPath != "" {
		logAddr = "scratch://tool-output/" + filepath.Base(logPath)
	}
	entry := &jobEntry{
		id:           id,
		sessionID:    req.SessionID,
		toolCallID:   req.ToolCallID,
		kind:         KindCommand,
		command:      req.Command,
		description:  req.Description,
		cwd:          req.CWD,
		status:       StatusRunning,
		pid:          proc.PID(),
		logPath:      logPath,
		logAddress:   logAddr,
		logFile:      logFile,
		channelAlive: req.TopLevelDeliver,
		startedAt:    time.Now(),
		proc:         proc,
		allBuf:       seen,
		unreadBuf:    NewOutputBuffer(seen.EndLine()),
		doneCh:       make(chan struct{}),
		wakeCh:       make(chan struct{}, 1),
		cancel:       cancel,
	}
	m.mu.Lock()
	m.jobs[id] = entry
	m.mu.Unlock()
	m.notifyChanged(req.SessionID)

	go m.streamAndWait(entry, pr, pw, proc)
	return entry.snapshot()
}

func (m *Manager) streamAndWait(entry *jobEntry, pr *io.PipeReader, pw *io.PipeWriter, proc *sandbox.RunningProc) {
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		buf := make([]byte, 8192)
		for {
			n, err := pr.Read(buf)
			if n > 0 {
				chunk := append([]byte(nil), buf[:n]...)
				m.onOutputChunk(entry, chunk)
			}
			if err != nil {
				return
			}
		}
	}()

	var stopProbe context.CancelFunc
	if entry.kind == KindCommand {
		probeCtx, probeCancel := context.WithCancel(context.Background())
		stopProbe = probeCancel
		go m.watchStandingPorts(probeCtx, entry)
	}

	waitErr := proc.Wait()
	if stopProbe != nil {
		stopProbe()
	}
	_ = pw.Close()
	<-readDone
	_ = pr.Close()

	now := time.Now()
	var monSelfStopped bool
	if entry.monitor != nil {
		monSelfStopped = entry.monitor.SelfStopped()
		entry.monitor.Close()
	}

	entry.mu.Lock()
	if entry.logFile != nil {
		_ = entry.logFile.Close()
		entry.logFile = nil
	}
	code := 0
	hasCode := true
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			hasCode = false
			entry.errText = waitErr.Error()
		}
	}
	if hasCode {
		c := code
		entry.exitCode = &c
	}
	if entry.status != StatusStopped {
		if entry.status == StatusStopping || (waitErr != nil && entry.quiet) {
			entry.status = StatusStopped
		} else if waitErr != nil {
			interp := InterpretExitStatus(entry.command, code, entry.allBuf.TotalChars() > 0)
			if hasCode && !interp.Failed {
				entry.status = StatusExited
			} else {
				entry.status = StatusFailed
			}
		} else {
			entry.status = StatusExited
		}
	}
	entry.finishedAt = &now
	shouldDeliver := entry.channelAlive && !entry.quiet && !entry.readFinal && !monSelfStopped
	snap := entry.snapshotLocked()
	var body string
	if shouldDeliver {
		if entry.kind == KindMonitor {
			raw, _ := entry.unreadBuf.Format(MonitorDeliveryMaxChars * 2)
			body = CleanMonitorTail(raw)
		} else {
			txt, trunc := entry.unreadBuf.Format(MaxJobOutputChars)
			if txt == "" {
				txt, trunc = entry.allBuf.Format(MaxJobOutputChars)
			}
			body = redact.Text(txt)
			if trunc && entry.logPath != "" {
				body += FullLogHint(entry.logPath)
			}
		}
	}
	close(entry.doneCh)
	entry.mu.Unlock()

	m.notifyChanged(entry.sessionID)
	if shouldDeliver && m.deliver != nil {
		payload := fmt.Sprintf("<background_job id=%q command=%q status=%q>\n%s\n</background_job>",
			snap.ID, redact.Text(snap.Command), string(snap.Status), body)
		m.deliver(entry.sessionID, snap.ID, payload)
	}
}
