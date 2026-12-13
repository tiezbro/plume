// manager_ops.go 实现后台任务增量输出读取（30s 退避）、软硬终止、查询统计与会话生命周期清理。
package bgjobs

import (
	"context"
	"fmt"
	"sort"
	"time"
)

func (m *Manager) onOutputChunk(entry *jobEntry, chunk []byte) {
	entry.mu.Lock()
	if entry.logFile != nil {
		_, _ = entry.logFile.Write(chunk)
	}
	_, _ = entry.allBuf.Write(chunk)
	_, _ = entry.unreadBuf.Write(chunk)
	becameStanding := false
	if entry.serving.Feed(string(chunk)) && !entry.standing {
		entry.standing = true
		becameStanding = true
	}
	mon := entry.monitor
	entry.mu.Unlock()

	if mon != nil {
		mon.Feed(string(chunk))
	}
	select {
	case entry.wakeCh <- struct{}{}:
	default:
	}
	if becameStanding {
		m.notifyChanged(entry.sessionID)
	}
}

// ReadOutput 实现 bash_output 增量读取：支持 kill、30s 轮询退避与未读游标推进。
func (m *Manager) ReadOutput(ctx context.Context, sessionID, jobID string, kill bool) (ReadResult, error) {
	m.mu.Lock()
	entry := m.jobs[jobID]
	pollWait := m.pollWaitInterval
	m.mu.Unlock()
	if entry == nil || (sessionID != "" && entry.sessionID != sessionID) {
		return ReadResult{}, fmt.Errorf("background job not found: %s", jobID)
	}
	if kill {
		entry.mu.Lock()
		entry.quiet = true
		entry.status = StatusStopped
		proc := entry.proc
		cancel := entry.cancel
		entry.mu.Unlock()
		if proc != nil {
			_ = proc.Kill(true)
		}
		if cancel != nil {
			cancel()
		}
		if entry.toolCallID != "" {
			m.markCallStopped(entry.sessionID, entry.toolCallID)
		}
		select {
		case <-entry.doneCh:
		case <-time.After(2 * time.Second):
		}
		m.retract(entry.sessionID, entry.id)
		m.notifyChanged(entry.sessionID)
		return ReadResult{Snapshot: entry.snapshot(), Killed: true}, nil
	}

	entry.mu.Lock()
	running := entry.finishedAt == nil
	lastRead := entry.lastReadAt
	unreadEmpty := entry.unreadBuf.TotalChars() == 0
	entry.mu.Unlock()

	if running && !lastRead.IsZero() && pollWait > 0 {
		remain := pollWait - time.Since(lastRead)
		if remain > 0 {
			timer := time.NewTimer(remain)
			select {
			case <-entry.doneCh:
				timer.Stop()
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return ReadResult{}, ctx.Err()
			}
		}
	} else if running && unreadEmpty && pollWait > 0 {
		wait := min(pollWait, 250*time.Millisecond)
		timer := time.NewTimer(wait)
		select {
		case <-entry.doneCh:
			timer.Stop()
		case <-entry.wakeCh:
			timer.Stop()
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ReadResult{}, ctx.Err()
		}
	}

	entry.mu.Lock()
	entry.lastReadAt = time.Now()
	text, trunc := entry.unreadBuf.Format(ModelOutputChars)
	nextOrigin := entry.unreadBuf.EndLine()
	entry.unreadBuf = NewOutputBuffer(nextOrigin)
	retractFinal := false
	if entry.finishedAt != nil {
		entry.readFinal = true
		retractFinal = true
	}
	if trunc && entry.logPath != "" {
		text += FullLogHint(entry.logPath)
	}
	snap := entry.snapshotLocked()
	sessID, id := entry.sessionID, entry.id
	entry.mu.Unlock()
	if retractFinal {
		m.retract(sessID, id)
	}
	return ReadResult{
		Snapshot:  snap,
		Output:    text,
		Truncated: trunc,
	}, nil
}

// Kill 终止指定后台任务：首次 force=false 温和停机并进入 StatusStopping（超时自动升级 SIGKILL），二次或 force=true 强杀进程树。
func (m *Manager) Kill(jobID string, force bool) error {
	m.mu.Lock()
	entry := m.jobs[jobID]
	grace := m.softStopGrace
	m.mu.Unlock()
	if entry == nil {
		return fmt.Errorf("background job not found: %s", jobID)
	}
	entry.mu.Lock()
	sessID := entry.sessionID
	if entry.finishedAt != nil {
		entry.mu.Unlock()
		m.retract(sessID, jobID)
		return nil
	}
	entry.quiet = true
	if force || entry.status == StatusStopping {
		force = true
		entry.status = StatusStopped
	} else {
		entry.status = StatusStopping
	}
	proc := entry.proc
	cancel := entry.cancel
	callID := entry.toolCallID
	entry.mu.Unlock()

	if callID != "" {
		m.markCallStopped(sessID, callID)
	}
	if proc != nil {
		_ = proc.Kill(force)
	}
	if force && cancel != nil {
		cancel()
	}
	if !force && grace > 0 {
		go func(e *jobEntry, d time.Duration) {
			timer := time.NewTimer(d)
			defer timer.Stop()
			select {
			case <-e.doneCh:
			case <-timer.C:
				_ = m.Kill(e.id, true)
			}
		}(entry, grace)
	}
	m.retract(sessID, jobID)
	m.notifyChanged(sessID)
	return nil
}

// List 返回指定会话（为空则全量）的任务快照列表，按 StartedAt 降序排列。
func (m *Manager) List(sessionID string) []JobSnapshot {
	m.mu.Lock()
	var list []*jobEntry
	for _, e := range m.jobs {
		if sessionID == "" || e.sessionID == sessionID {
			list = append(list, e)
		}
	}
	m.mu.Unlock()

	out := make([]JobSnapshot, 0, len(list))
	for _, e := range list {
		out = append(out, e.snapshot())
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].StartedAt.After(out[j].StartedAt)
	})
	return out
}

// ListRunning 返回全局所有仍处于运行或停止中状态的独立后台任务快照（含后台 bash 与 monitor）。
func (m *Manager) ListRunning() []JobSnapshot {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	var list []*jobEntry
	for _, e := range m.jobs {
		e.mu.Lock()
		active := e.finishedAt == nil && (e.status == StatusRunning || e.status == StatusStopping)
		e.mu.Unlock()
		if active {
			list = append(list, e)
		}
	}
	m.mu.Unlock()
	if len(list) == 0 {
		return nil
	}
	out := make([]JobSnapshot, 0, len(list))
	for _, e := range list {
		out = append(out, e.snapshot())
	}
	return out
}

// HasAnyRunning 快速报告全局是否存在仍在运行的独立后台任务（供防休眠策略与撤销锁核验复用）。
func (m *Manager) HasAnyRunning() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.jobs {
		e.mu.Lock()
		active := e.finishedAt == nil && (e.status == StatusRunning || e.status == StatusStopping)
		e.mu.Unlock()
		if active {
			return true
		}
	}
	return false
}

// PendingCount 返回会阻塞会话进入 idle 的非 standing 运行中后台任务数（dev server 与 monitor 不计数）。
func (m *Manager) PendingCount(sessionID string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, e := range m.jobs {
		if e.sessionID != sessionID {
			continue
		}
		e.mu.Lock()
		if e.finishedAt == nil && !e.standing && e.channelAlive && !e.quiet {
			n++
		}
		e.mu.Unlock()
	}
	return n
}

// RunningMonitorsCount 返回指定会话仍在运行的 monitor 数（供环境卡片 attention 点亮，普通服务不计）。
func (m *Manager) RunningMonitorsCount(sessionID string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, e := range m.jobs {
		if e.sessionID != sessionID || e.kind != KindMonitor {
			continue
		}
		e.mu.Lock()
		if e.finishedAt == nil {
			n++
		}
		e.mu.Unlock()
	}
	return n
}

// JobByToolCall 查找与指定 toolCallID 关联的后台任务状态（供工具组行叠加运行/已停态）。
func (m *Manager) JobByToolCall(sessionID, toolCallID string) (JobSnapshot, bool) {
	if toolCallID == "" {
		return JobSnapshot{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.jobs {
		if e.sessionID == sessionID && e.toolCallID == toolCallID {
			return e.snapshot(), true
		}
	}
	return JobSnapshot{}, false
}

// StopSession 在用户按停时调用：强停该会话所有 monitor，普通后台命令仅断开送达通道继续运行。
func (m *Manager) StopSession(sessionID string) {
	m.stopMatchingJobs(sessionID, nil)
}

// CancelCalls 在撤回/编辑重发截断消息时，仅断开并清理被截断 toolCallIDs 对应的后台通道与 monitor。
func (m *Manager) CancelCalls(sessionID string, callIDs map[string]bool) {
	if len(callIDs) == 0 {
		return
	}
	m.stopMatchingJobs(sessionID, callIDs)
}

func (m *Manager) stopMatchingJobs(sessionID string, callIDs map[string]bool) {
	var monitors []string
	var retractIDs []string
	changed := false
	m.mu.Lock()
	for id, e := range m.jobs {
		if e.sessionID != sessionID || (callIDs != nil && !callIDs[e.toolCallID]) {
			continue
		}
		retractIDs = append(retractIDs, id)
		e.mu.Lock()
		if e.channelAlive {
			e.channelAlive = false
			changed = true
		}
		if e.kind == KindMonitor && e.finishedAt == nil {
			monitors = append(monitors, id)
			changed = true
		}
		e.mu.Unlock()
	}
	if callIDs != nil {
		if dropped := m.stopped[sessionID]; dropped != nil {
			for cid := range callIDs {
				delete(dropped, cid)
			}
		}
	}
	m.mu.Unlock()
	for _, id := range retractIDs {
		m.retract(sessionID, id)
	}
	for _, id := range monitors {
		_ = m.Kill(id, true)
	}
	if changed {
		m.notifyChanged(sessionID)
	}
}

// TerminateSession 在归档或删除会话时强杀该会话全部运行中后台任务并移除记录。
func (m *Manager) TerminateSession(sessionID string) {
	var ids []string
	m.mu.Lock()
	for id, e := range m.jobs {
		if e.sessionID == sessionID {
			ids = append(ids, id)
		}
	}
	delete(m.stopped, sessionID)
	m.mu.Unlock()
	if len(ids) == 0 {
		return
	}
	for _, id := range ids {
		_ = m.Kill(id, true)
	}
	m.mu.Lock()
	for _, id := range ids {
		delete(m.jobs, id)
	}
	m.mu.Unlock()
	m.notifyChanged(sessionID)
}

// CloseAll 在应用退出时强杀所有会话的全部运行中后台任务并等待有限宽限回收子进程。
func (m *Manager) CloseAll() {
	m.mu.Lock()
	entries := make([]*jobEntry, 0, len(m.jobs))
	for _, e := range m.jobs {
		entries = append(entries, e)
	}
	m.mu.Unlock()
	for _, e := range entries {
		_ = m.Kill(e.id, true)
	}
	timer := time.NewTimer(closeAllWaitGrace)
	defer timer.Stop()
	for _, e := range entries {
		select {
		case <-e.doneCh:
		case <-timer.C:
			return
		}
	}
}

func (m *Manager) markCallStopped(sessionID, callID string) {
	m.mu.Lock()
	if m.stopped[sessionID] == nil {
		m.stopped[sessionID] = map[string]bool{}
	}
	m.stopped[sessionID][callID] = true
	m.mu.Unlock()
}

func (m *Manager) notifyChanged(sessionID string) {
	if m.onChanged != nil {
		m.onChanged(sessionID)
	}
}

func (m *Manager) retract(sessionID, jobID string) {
	if sessionID == "" || jobID == "" {
		return
	}
	m.mu.Lock()
	fn := m.onRetract
	m.mu.Unlock()
	if fn != nil {
		fn(sessionID, jobID)
	}
}

// ProbeStanding 对指定会话（为空则全量）的运行中非 standing 后台命令执行一次共享 OS TCP 监听扫描，
// 将实测正在 LISTEN 本机 TCP 端口的进程自动晋升为 standing=true 并回调 notifyChanged，返回本次新晋升数量。
func (m *Manager) ProbeStanding(ctx context.Context, sessionID string) int {
	if m == nil {
		return 0
	}
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	snapFn := m.snapshotListeners
	var targets []*jobEntry
	for _, e := range m.jobs {
		if sessionID != "" && e.sessionID != sessionID {
			continue
		}
		targets = append(targets, e)
	}
	m.mu.Unlock()

	var candidates []JobSnapshot
	entryByID := make(map[string]*jobEntry, len(targets))
	for _, e := range targets {
		e.mu.Lock()
		eligible := e.finishedAt == nil && e.kind == KindCommand && !e.standing && e.pid > 0
		var snap JobSnapshot
		if eligible {
			snap = e.snapshotLocked()
		}
		e.mu.Unlock()
		if eligible {
			candidates = append(candidates, snap)
			entryByID[snap.ID] = e
		}
	}
	if len(candidates) == 0 {
		return 0
	}

	byJob := discoverLocalTCPListeners(ctx, snapFn, candidates)
	if len(byJob) == 0 {
		return 0
	}
	promoted := 0
	changedSessions := map[string]bool{}
	for jobID, listeners := range byJob {
		e := entryByID[jobID]
		if e == nil || len(listeners) == 0 {
			continue
		}
		e.mu.Lock()
		if e.finishedAt == nil && !e.standing {
			for _, l := range listeners {
				e.serving.RecordLocalPort(l.Host, l.Port)
			}
			e.standing = true
			promoted++
			changedSessions[e.sessionID] = true
		}
		e.mu.Unlock()
	}
	for sid := range changedSessions {
		m.notifyChanged(sid)
	}
	return promoted
}

func (m *Manager) watchStandingPorts(ctx context.Context, entry *jobEntry) {
	m.mu.Lock()
	delays := append([]time.Duration(nil), m.listenProbeDelays...)
	m.mu.Unlock()
	if len(delays) == 0 {
		return
	}
	const steadyInterval = 10 * time.Second
	for i := 0; ; i++ {
		wait := steadyInterval
		if i < len(delays) {
			wait = delays[i]
		}
		if wait <= 0 {
			return
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-entry.doneCh:
			timer.Stop()
			return
		case <-timer.C:
		}
		entry.mu.Lock()
		done := entry.finishedAt != nil || entry.standing
		sessID := entry.sessionID
		entry.mu.Unlock()
		if done {
			return
		}
		m.ProbeStanding(ctx, sessID)
		entry.mu.Lock()
		done = entry.finishedAt != nil || entry.standing
		entry.mu.Unlock()
		if done {
			return
		}
	}
}

func (e *jobEntry) snapshot() JobSnapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.snapshotLocked()
}

func (e *jobEntry) snapshotLocked() JobSnapshot {
	var exitCopy *int
	if e.exitCode != nil {
		v := *e.exitCode
		exitCopy = &v
	}
	var finCopy *time.Time
	if e.finishedAt != nil {
		t := *e.finishedAt
		finCopy = &t
	}
	return JobSnapshot{
		ID:          e.id,
		SessionID:   e.sessionID,
		ToolCallID:  e.toolCallID,
		Kind:        e.kind,
		Command:     e.command,
		Description: e.description,
		CWD:         e.cwd,
		Status:      e.status,
		PID:         e.pid,
		ExitCode:    exitCopy,
		ErrText:     e.errText,
		LogPath:     e.logPath,
		LogAddress:  e.logAddress,
		Standing:    e.standing,
		StartedAt:   e.startedAt,
		FinishedAt:  finCopy,
		Advertised:  e.serving.URLs(),
	}
}
