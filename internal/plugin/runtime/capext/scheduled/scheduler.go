// scheduler.go 实现宿主常驻的持久化定时唤醒单飞调度器 Scheduler（独立于插件冷启动运行）。
package scheduled

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// Scheduler 是宿主常驻的持久化定时唤醒调度器（实现 Ops，独立于插件冷启动运行）。
type Scheduler struct {
	*Store
	host TurnHost
	opts SchedulerOptions

	mu        sync.Mutex
	running   bool
	cancel    context.CancelFunc
	done      chan struct{}
	launching map[string]*launchRecord
}

var _ Ops = (*Scheduler)(nil)

// NewScheduler 初始化位于 dataDir 的定时任务存储并构造宿主后台单飞调度器。
func NewScheduler(dataDir string, host TurnHost, opts SchedulerOptions) (*Scheduler, error) {
	store, err := NewStore(dataDir, opts.Clock)
	if err != nil {
		return nil, err
	}
	if opts.TickInterval <= 0 {
		opts.TickInterval = DefaultTickInterval
	}
	opts.StartupCatchupDelay = cmp.Or(opts.StartupCatchupDelay, DefaultStartupCatchupDelay)
	if opts.AfterFunc == nil {
		opts.AfterFunc = func(d time.Duration, fn func()) TimerStopper { return time.AfterFunc(d, fn) }
	}
	return &Scheduler{Store: store, host: host, opts: opts, launching: map[string]*launchRecord{}}, nil
}

// IsRunning 报告后台调度循环当前是否处于活跃状态。
func (s *Scheduler) IsRunning() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// Start 绑定传入上下文启动后台定时扫描循环（重复调用幂等，不依赖插件是否冷启动）。
func (s *Scheduler) Start(ctx context.Context) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(cmp.Or(ctx, context.Background()))
	done := make(chan struct{})
	s.running, s.cancel, s.done = true, cancel, done
	s.mu.Unlock()

	catchupCh := make(chan struct{})
	var startupTimer TimerStopper
	if s.opts.StartupCatchupDelay <= 0 {
		close(catchupCh)
	} else {
		var once sync.Once
		startupTimer = s.opts.AfterFunc(s.opts.StartupCatchupDelay, func() { once.Do(func() { close(catchupCh) }) })
	}
	var ticker *time.Ticker
	tickCh := s.opts.TickCh
	if tickCh == nil {
		ticker = time.NewTicker(s.opts.TickInterval)
		tickCh = ticker.C
	}
	go func() {
		defer func() {
			if startupTimer != nil {
				startupTimer.Stop()
			}
			if ticker != nil {
				ticker.Stop()
			}
			cancel()
			s.mu.Lock()
			if s.done == done {
				s.running, s.cancel = false, nil
			}
			s.mu.Unlock()
			close(done)
		}()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-catchupCh:
				catchupCh = nil
			case <-tickCh:
				if catchupCh != nil {
					continue
				}
			}
			if n := s.CheckDue(runCtx); s.opts.OnCheckDone != nil {
				s.opts.OnCheckDone(n)
			}
		}
	}()
}

// Stop 取消后台调度循环并阻塞等待其完全回收退出。
func (s *Scheduler) Stop() { s.StopContext(context.Background()) }

// StopContext 取消后台调度循环并在给定上下文截止前等待退出。
func (s *Scheduler) StopContext(ctx context.Context) {
	if s == nil {
		return
	}
	s.mu.Lock()
	cancel, done := s.cancel, s.done
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-cmp.Or(ctx, context.Background()).Done():
		}
	}
}

// SaveTask 执行新建/编辑、ToggleEnabled、MarkSeen 或 MarkAllSeen，新任务缺省环境字段时自动捕获宿主当前会话上下文。
func (s *Scheduler) SaveTask(req pluginapi.ScheduledTaskSaveRequest) (pluginapi.ScheduledTaskSaveResponse, error) {
	if s == nil || s.Store == nil {
		return pluginapi.ScheduledTaskSaveResponse{}, ErrHostUnavailable
	}
	if !req.MarkAllSeen && !req.MarkSeen && req.ToggleEnabled == nil && s.opts.CaptureNewTaskEnv != nil &&
		strings.TrimSpace(req.Task.ID+req.Task.ProjectID+req.Task.CWD+req.Task.AgentID) == "" {
		req.Task.ProjectID, req.Task.CWD, req.Task.AgentID = s.opts.CaptureNewTaskEnv()
	}
	res, changed, err := s.applySaveRequest(req, s.Now())
	if err == nil && changed {
		s.notifyChanged()
	}
	return res, err
}

// InspectTaskSessions 批量查询任务最近运行会话的存在性、实时忙碌态与待审批状态（不受 200 条分页截断）。
func (s *Scheduler) InspectTaskSessions(ctx context.Context, tasks []pluginapi.ScheduledTask) map[string]pluginapi.ScheduledTaskSessionStatus {
	if s == nil || s.opts.InspectTaskSessions == nil || len(tasks) == 0 {
		return nil
	}
	ids, seen := make([]string, 0, len(tasks)), make(map[string]struct{}, len(tasks))
	for _, t := range tasks {
		if sid := strings.TrimSpace(t.LastSessionID); sid != "" {
			if _, dup := seen[sid]; !dup {
				seen[sid] = struct{}{}
				ids = append(ids, sid)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return s.opts.InspectTaskSessions(cmp.Or(ctx, context.Background()), ids)
}

// RemoveTask 删除指定 ID 的定时任务并在成功后通知宿主刷新。
func (s *Scheduler) RemoveTask(taskID string) error {
	if s == nil || s.Store == nil {
		return ErrHostUnavailable
	}
	err := s.Delete(taskID)
	if err == nil {
		s.notifyChanged()
	}
	return err
}

// CheckDue 扫描所有已启用任务，对到期或错过周期且空闲的任务各触发一次（同 TaskID 严格单飞互斥）。
func (s *Scheduler) CheckDue(ctx context.Context) int {
	if s == nil || s.Store == nil || s.host == nil {
		return 0
	}
	ctx, now, triggered := cmp.Or(ctx, context.Background()), s.Now(), 0
	for _, entry := range s.listEntries() {
		if ctx.Err() != nil {
			break
		}
		if wasMissedWithAnchor(entry.ScheduledTask, entry.AnchorAt, now) {
			if _, err := s.triggerTask(ctx, entry.ID, now, true); err == nil {
				triggered++
			}
		}
	}
	return triggered
}

// RunNow 立即手动触发指定 ID 的定时任务，与 CheckDue 共用同 TaskID 单飞锁与忙碌守卫。
func (s *Scheduler) RunNow(ctx context.Context, taskID string) (pluginapi.ScheduledTask, error) {
	if s == nil || s.Store == nil || s.host == nil {
		return pluginapi.ScheduledTask{}, ErrHostUnavailable
	}
	return s.triggerTask(cmp.Or(ctx, context.Background()), taskID, s.Now(), false)
}

// RecordRunStarted 允许宿主在启动 Turn 前原子预登记本次运行会话与引擎 ID，防止快失败回写竞态。
func (s *Scheduler) RecordRunStarted(taskID, sessionID, agentID string) (pluginapi.ScheduledTask, error) {
	if s == nil || s.Store == nil {
		return pluginapi.ScheduledTask{}, ErrHostUnavailable
	}
	task, err := s.commitRunStarted(taskID, sessionID, agentID, false, s.Now())
	if err == nil {
		key, sid := strings.TrimSpace(taskID), strings.TrimSpace(sessionID)
		if key != "" && sid != "" {
			// 在存储事务提交后再标记本次启动已预登记，避免持有双锁且保证失败回滚时不误标。
			s.mu.Lock()
			if launch := s.launching[key]; launch != nil {
				launch.preRecorded = true
				launch.sessionID = sid
			}
			s.mu.Unlock()
		}
	}
	return task, err
}

// OnTurnFinished 在会话轮次结束时仅对当前调度仍在运行中的未结算执行做单次结算。
func (s *Scheduler) OnTurnFinished(sessionID string, failed bool, errMsg string) (pluginapi.ScheduledTask, bool, error) {
	sid := strings.TrimSpace(sessionID)
	if s == nil || s.Store == nil || sid == "" {
		return pluginapi.ScheduledTask{}, false, nil
	}
	now := s.Now()
	updated, count, err := s.mutateMatching(now, true, func(e *storedTask) bool {
		return applyTurnFinish(e, sid, failed, errMsg)
	})
	if count > 0 && err == nil {
		s.notifyChanged()
		return withNextRunAt(updated, now), true, nil
	}
	return pluginapi.ScheduledTask{}, count > 0, err
}

// OnSessionDeleted 在会话被删除时清理引用该会话的 LastSessionID 与未结算运行代次（独立保留任务绑定 AgentID）。
func (s *Scheduler) OnSessionDeleted(sessionID string) (int, error) {
	sid := strings.TrimSpace(sessionID)
	if s == nil || s.Store == nil || sid == "" {
		return 0, nil
	}
	_, count, err := s.mutateMatching(s.Now(), false, func(e *storedTask) bool {
		return applySessionDelete(e, sid)
	})
	if count > 0 && err == nil {
		s.notifyChanged()
	}
	return count, err
}

func (s *Scheduler) commitRunStarted(taskID, sessionID, agentID string, keepPreRecorded bool, at time.Time) (pluginapi.ScheduledTask, error) {
	sid, aid := strings.TrimSpace(sessionID), strings.TrimSpace(agentID)
	updated, _, err := s.updateOne(taskID, at, func(e *storedTask, ts int64) bool {
		var runSeq uint64
		if !keepPreRecorded {
			s.Store.nextRunSeq++
			if s.Store.nextRunSeq == 0 {
				s.Store.nextRunSeq = 1
			}
			runSeq = s.Store.nextRunSeq
		}
		return applyRunStart(e, sid, aid, ts, keepPreRecorded, runSeq)
	})
	if err != nil {
		return pluginapi.ScheduledTask{}, err
	}
	return withNextRunAt(updated, at), nil
}

func (s *Scheduler) triggerTask(ctx context.Context, id string, now time.Time, requireDue bool) (pluginapi.ScheduledTask, error) {
	taskID := strings.TrimSpace(id)
	if taskID == "" {
		return pluginapi.ScheduledTask{}, ErrTaskNotFound
	}
	launch := &launchRecord{}
	s.mu.Lock()
	if s.launching[taskID] != nil {
		s.mu.Unlock()
		return pluginapi.ScheduledTask{}, ErrTaskAlreadyRunning
	}
	s.launching[taskID] = launch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.launching[taskID] == launch {
			delete(s.launching, taskID)
		}
		s.mu.Unlock()
	}()

	entry, ok := s.getEntry(taskID)
	if !ok {
		return pluginapi.ScheduledTask{}, fmt.Errorf("%w: %s", ErrTaskNotFound, taskID)
	}
	// 单飞锁内按最新持久化状态与周期锚点复核到期与启用态，防止 TOCTOU 误触发。
	if requireDue && !wasMissedWithAnchor(entry.ScheduledTask, entry.AnchorAt, now) {
		return pluginapi.ScheduledTask{}, errors.New("scheduled: task not due")
	}
	// 上次触发会话仍在运行或等待审批时严格拒绝叠跑。
	if entry.LastSessionID != "" && s.host.IsSessionBusy(ctx, entry.LastSessionID) {
		return pluginapi.ScheduledTask{}, ErrTaskAlreadyRunning
	}
	sessionID, agentID, err := s.host.LaunchScheduledTask(ctx, withNextRunAt(entry, now))
	if err != nil {
		if ctx.Err() != nil {
			return pluginapi.ScheduledTask{}, err
		}
		failedSnap, _, recErr := s.updateOne(entry.ID, now, func(e *storedTask, ts int64) bool {
			e.LastRunAt, e.AnchorAt, e.LastStatus = ts, ts, pluginapi.ScheduledTaskStatusFailed
			e.LastError, e.UnseenFailure, e.activeRunSeq = strings.TrimSpace(err.Error()), true, 0
			return true
		})
		if recErr == nil {
			s.notifyChanged()
		}
		return withNextRunAt(failedSnap, now), err
	}
	s.mu.Lock()
	preRecorded := launch.preRecorded && launch.sessionID == strings.TrimSpace(sessionID)
	s.mu.Unlock()
	updated, recErr := s.commitRunStarted(entry.ID, sessionID, agentID, preRecorded, now)
	if recErr == nil {
		s.notifyChanged()
	}
	return updated, recErr
}

func (s *Scheduler) notifyChanged() {
	if s != nil && s.host != nil {
		s.host.OnTasksChanged()
	}
}
