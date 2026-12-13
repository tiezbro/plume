// worktree_collab_scheduled.go 实现宿主侧持久化定时唤醒任务原子存储 ScheduledTaskStore
// 与后台可靠单飞调度器 ScheduledTaskScheduler（零 GUI 依赖，兼容 plugins/plume.scheduled/tasks.json）。
package capext

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/infra/storage/jsonstore"
)

// ScheduledTimerStopper 抽象可停止的延迟定时器句柄，便于单测注入虚拟时钟零等待触发。
type ScheduledTimerStopper interface{ Stop() bool }

// ScheduledTurnHost 抽象宿主执行定时唤醒任务、判断会话忙碌态与通知变更所需的最小契约。
type ScheduledTurnHost interface {
	IsSessionBusy(ctx context.Context, sessionID string) bool
	LaunchScheduledTask(ctx context.Context, task pluginapi.ScheduledTask) (sessionID, agentID string, err error)
	OnTasksChanged()
}

// ScheduledSchedulerOptions 配置 ScheduledTaskScheduler 的时钟、扫描周期、启动补跑延迟与测试钩子。
type ScheduledSchedulerOptions struct {
	Clock               func() time.Time
	TickInterval        time.Duration
	StartupCatchupDelay time.Duration
	AfterFunc           func(d time.Duration, fn func()) ScheduledTimerStopper
	TickCh              <-chan time.Time
	OnCheckDone         func(int)
}

// ScheduledTasksStorePath 返回持久化定时任务文件的规范路径（<dataDir>/plugins/plume.scheduled/tasks.json）。
func ScheduledTasksStorePath(dataDir string) string {
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		return ""
	}
	return filepath.Join(filepath.Clean(dir), "plugins", ScheduledPluginID, "tasks.json")
}

// ScheduledTaskStore 并发安全地管理持久化定时任务，经 jsonstore 原子落盘并在写盘失败时回滚内存。
type ScheduledTaskStore struct {
	mu    sync.RWMutex
	path  string
	clock func() time.Time
	tasks map[string]pluginapi.ScheduledTask
}

// NewScheduledTaskStore 打开或初始化位于 <dataDir>/plugins/plume.scheduled/tasks.json 的任务存储。
// dataDir 为空时以纯内存模式运行；加载时忽略损坏条目而不崩溃。
func NewScheduledTaskStore(dataDir string, clock func() time.Time) (*ScheduledTaskStore, error) {
	if clock == nil {
		clock = time.Now
	}
	s := &ScheduledTaskStore{path: ScheduledTasksStorePath(dataDir), clock: clock, tasks: map[string]pluginapi.ScheduledTask{}}
	if s.path != "" {
		if err := s.loadLocked(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// Path 返回当前存储绑定的磁盘文件路径（纯内存模式下为空串）。
func (s *ScheduledTaskStore) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

// Now 返回存储当前使用的时钟时刻。
func (s *ScheduledTaskStore) Now() time.Time {
	if s == nil || s.clock == nil {
		return time.Now()
	}
	return s.clock()
}

// ListTasks 返回按创建时间升序、ID 升序稳定排列的任务快照列表（附带 NextRunAt）。
func (s *ScheduledTaskStore) ListTasks() []pluginapi.ScheduledTask {
	if s == nil {
		return []pluginapi.ScheduledTask{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	now, raw := s.clock(), s.orderedLocked()
	for i := range raw {
		raw[i] = withScheduledNextRunAt(raw[i], now)
	}
	return raw
}

// Get 按 ID 查询单个持久化任务快照。
func (s *ScheduledTaskStore) Get(id string) (pluginapi.ScheduledTask, bool) {
	key := strings.TrimSpace(id)
	if s == nil || key == "" {
		return pluginapi.ScheduledTask{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, ok := s.tasks[key]
	return t, ok
}

// UnseenFailures 返回所有存在未查看失败的任务（按最近运行时间倒序、ID 升序排列）。
func (s *ScheduledTaskStore) UnseenFailures() []pluginapi.ScheduledTask {
	var out []pluginapi.ScheduledTask
	for _, t := range s.ListTasks() {
		if t.UnseenFailure {
			out = append(out, t)
		}
	}
	slices.SortStableFunc(out, func(a, b pluginapi.ScheduledTask) int {
		return cmp.Or(cmp.Compare(b.LastRunAt, a.LastRunAt), cmp.Compare(a.ID, b.ID))
	})
	return out
}

// Save 创建新任务或更新既有任务的可编辑配置，保留权威运行态与创建时间，写盘失败自动回滚内存。
func (s *ScheduledTaskStore) Save(task pluginapi.ScheduledTask) (pluginapi.ScheduledTask, error) {
	res, _, err := s.applySaveRequest(pluginapi.ScheduledTaskSaveRequest{Task: task}, s.Now())
	return res.Task, err
}

// Delete 删除指定 ID 的定时任务并原子落盘，写盘失败自动回滚内存。
func (s *ScheduledTaskStore) Delete(id string) error {
	key := strings.TrimSpace(id)
	return s.transact(time.Time{}, func(tasks map[string]pluginapi.ScheduledTask, _ int64) (bool, error) {
		if _, exists := tasks[key]; key == "" || !exists {
			return false, fmt.Errorf("%w: %s", ErrScheduledTaskNotFound, key)
		}
		delete(tasks, key)
		return true, nil
	})
}

func (s *ScheduledTaskStore) applySaveRequest(req pluginapi.ScheduledTaskSaveRequest, now time.Time) (pluginapi.ScheduledTaskSaveResponse, bool, error) {
	if req.MarkAllSeen {
		_, marked, err := s.mutateMatching(now, false, func(t *pluginapi.ScheduledTask) bool {
			changed := t.UnseenFailure
			t.UnseenFailure = false
			return changed
		})
		return pluginapi.ScheduledTaskSaveResponse{MarkedCount: marked}, marked > 0, err
	}
	if req.MarkSeen || req.ToggleEnabled != nil {
		marked := 0
		updated, changed, err := s.updateOne(req.Task.ID, now, func(t *pluginapi.ScheduledTask, _ int64) bool {
			dirty := false
			if req.MarkSeen && t.UnseenFailure {
				t.UnseenFailure, marked, dirty = false, 1, true
			}
			if req.ToggleEnabled != nil && t.Enabled != *req.ToggleEnabled {
				t.Enabled, dirty = *req.ToggleEnabled, true
			}
			return dirty
		})
		if err != nil {
			return pluginapi.ScheduledTaskSaveResponse{}, false, err
		}
		return pluginapi.ScheduledTaskSaveResponse{Task: withScheduledNextRunAt(updated, now), MarkedCount: marked}, changed, nil
	}
	task := req.Task
	if err := ValidateScheduledTask(&task); err != nil {
		return pluginapi.ScheduledTaskSaveResponse{}, false, err
	}
	err := s.transact(now, func(tasks map[string]pluginapi.ScheduledTask, nowMs int64) (bool, error) {
		if prev, exists := tasks[task.ID]; task.ID != "" && exists {
			task.CreatedAt, task.LastRunAt = prev.CreatedAt, prev.LastRunAt
			task.LastSessionID, task.LastStatus = prev.LastSessionID, prev.LastStatus
			task.LastError, task.UnseenFailure = prev.LastError, prev.UnseenFailure
			if task.AgentID == "" {
				task.AgentID = prev.AgentID
			}
			if task.ProjectID == "" && task.CWD == prev.CWD {
				task.ProjectID = prev.ProjectID
			}
		} else if task.ID == "" {
			task.ID = s.newUniqueIDLocked()
		}
		if task.CreatedAt <= 0 {
			task.CreatedAt = nowMs
		}
		task.UpdatedAt, task.NextRunAt = nowMs, 0
		tasks[task.ID] = task
		return true, nil
	})
	if err != nil {
		return pluginapi.ScheduledTaskSaveResponse{}, false, err
	}
	return pluginapi.ScheduledTaskSaveResponse{Task: withScheduledNextRunAt(task, now)}, true, nil
}

func (s *ScheduledTaskStore) updateOne(id string, at time.Time, fn func(*pluginapi.ScheduledTask, int64) bool) (pluginapi.ScheduledTask, bool, error) {
	key, changed := strings.TrimSpace(id), false
	var res pluginapi.ScheduledTask
	err := s.transact(at, func(tasks map[string]pluginapi.ScheduledTask, ts int64) (bool, error) {
		cur, ok := tasks[key]
		if key == "" || !ok {
			return false, fmt.Errorf("%w: %s", ErrScheduledTaskNotFound, key)
		}
		if fn(&cur, ts) {
			cur.UpdatedAt, cur.NextRunAt = ts, 0
			tasks[key], changed = cur, true
		}
		res = cur
		return changed, nil
	})
	return res, changed, err
}

func (s *ScheduledTaskStore) mutateMatching(at time.Time, firstOnly bool, fn func(*pluginapi.ScheduledTask) bool) (pluginapi.ScheduledTask, int, error) {
	var last pluginapi.ScheduledTask
	count := 0
	err := s.transact(at, func(tasks map[string]pluginapi.ScheduledTask, ts int64) (bool, error) {
		for id, t := range tasks {
			if !fn(&t) {
				continue
			}
			t.UpdatedAt, t.NextRunAt = ts, 0
			tasks[id], last = t, t
			count++
			if firstOnly {
				break
			}
		}
		return count > 0, nil
	})
	return last, count, err
}

func (s *ScheduledTaskStore) transact(at time.Time, fn func(map[string]pluginapi.ScheduledTask, int64) (bool, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	backup := maps.Clone(s.tasks)
	if at.IsZero() {
		at = s.clock()
	}
	changed, err := fn(s.tasks, at.UnixMilli())
	if err == nil && changed {
		err = s.saveLocked()
	}
	if err != nil {
		s.tasks = backup
	}
	return err
}

func (s *ScheduledTaskStore) orderedLocked() []pluginapi.ScheduledTask {
	out := make([]pluginapi.ScheduledTask, 0, len(s.tasks))
	for _, t := range s.tasks {
		t.NextRunAt = 0
		out = append(out, t)
	}
	slices.SortStableFunc(out, func(a, b pluginapi.ScheduledTask) int {
		return cmp.Or(cmp.Compare(a.CreatedAt, b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	return out
}

func (s *ScheduledTaskStore) loadLocked() error {
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) || (err == nil && strings.TrimSpace(string(raw)) == "") {
		return nil
	}
	if err != nil {
		return fmt.Errorf("scheduled: read tasks store: %w", err)
	}
	var payload struct {
		Tasks []json.RawMessage `json:"tasks"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return fmt.Errorf("scheduled: decode tasks store: %w", err)
	}
	loaded := make(map[string]pluginapi.ScheduledTask, len(payload.Tasks))
	for _, rawTask := range payload.Tasks {
		var t pluginapi.ScheduledTask
		// 逐条宽容解码与校验，确保单条损坏记录不影响其余任务加载。
		if json.Unmarshal(rawTask, &t) == nil && ValidateScheduledTask(&t) == nil && t.ID != "" {
			t.NextRunAt = 0
			loaded[t.ID] = t
		}
	}
	s.tasks = loaded
	return nil
}

func (s *ScheduledTaskStore) saveLocked() error {
	if s.path == "" {
		return nil
	}
	type diskPayload struct {
		Version int                       `json:"version"`
		Tasks   []pluginapi.ScheduledTask `json:"tasks"`
	}
	if err := jsonstore.New(jsonstore.Options[diskPayload]{Path: s.path, Indent: true}).Save(diskPayload{Version: 1, Tasks: s.orderedLocked()}); err != nil {
		return fmt.Errorf("scheduled: save tasks store: %w", err)
	}
	return nil
}

func (s *ScheduledTaskStore) newUniqueIDLocked() string {
	var buf [8]byte
	for {
		_, _ = rand.Read(buf[:]) // Go 1.24+ crypto/rand.Read 永不返回错误
		id := "sched-" + hex.EncodeToString(buf[:])
		if _, exists := s.tasks[id]; !exists {
			return id
		}
	}
}

// ScheduledTaskScheduler 是宿主常驻的持久化定时唤醒调度器（实现 ScheduledTaskOps），
// 内嵌 *ScheduledTaskStore 并独立于插件冷启动运行，保证同 TaskID 单飞互斥与零泄漏退出。
type ScheduledTaskScheduler struct {
	*ScheduledTaskStore
	host ScheduledTurnHost
	opts ScheduledSchedulerOptions

	mu        sync.Mutex
	running   bool
	cancel    context.CancelFunc
	done      chan struct{}
	launching map[string]bool
}

var _ ScheduledTaskOps = (*ScheduledTaskScheduler)(nil)

// NewScheduledTaskScheduler 初始化位于 dataDir 的定时任务存储并构造宿主后台单飞调度器。
func NewScheduledTaskScheduler(dataDir string, host ScheduledTurnHost, opts ScheduledSchedulerOptions) (*ScheduledTaskScheduler, error) {
	store, err := NewScheduledTaskStore(dataDir, opts.Clock)
	if err != nil {
		return nil, err
	}
	if opts.TickInterval <= 0 {
		opts.TickInterval = DefaultScheduledTickInterval
	}
	if opts.StartupCatchupDelay == 0 {
		opts.StartupCatchupDelay = DefaultScheduledStartupCatchupDelay
	}
	if opts.AfterFunc == nil {
		opts.AfterFunc = func(d time.Duration, fn func()) ScheduledTimerStopper { return time.AfterFunc(d, fn) }
	}
	return &ScheduledTaskScheduler{ScheduledTaskStore: store, host: host, opts: opts, launching: map[string]bool{}}, nil
}

// IsRunning 报告后台调度循环当前是否处于活跃状态。
func (s *ScheduledTaskScheduler) IsRunning() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// Start 绑定传入上下文启动后台定时扫描循环（重复调用幂等，不依赖插件是否冷启动）。
func (s *ScheduledTaskScheduler) Start(ctx context.Context) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(nonNilContext(ctx))
	done := make(chan struct{})
	s.running, s.cancel, s.done = true, cancel, done
	s.mu.Unlock()

	catchupCh := make(chan struct{})
	var startupTimer ScheduledTimerStopper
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
func (s *ScheduledTaskScheduler) Stop() { s.StopContext(context.Background()) }

// StopContext 取消后台调度循环并在给定上下文截止前等待退出。
func (s *ScheduledTaskScheduler) StopContext(ctx context.Context) {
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
		case <-nonNilContext(ctx).Done():
		}
	}
}

// SaveTask 执行新建/编辑、ToggleEnabled、MarkSeen 或 MarkAllSeen，并在变更后通知宿主。
func (s *ScheduledTaskScheduler) SaveTask(req pluginapi.ScheduledTaskSaveRequest) (pluginapi.ScheduledTaskSaveResponse, error) {
	if s == nil || s.ScheduledTaskStore == nil {
		return pluginapi.ScheduledTaskSaveResponse{}, ErrScheduledHostUnavailable
	}
	res, changed, err := s.applySaveRequest(req, s.Now())
	if err == nil && changed {
		s.notifyChanged()
	}
	return res, err
}

// RemoveTask 删除指定 ID 的定时任务并在成功后通知宿主刷新。
func (s *ScheduledTaskScheduler) RemoveTask(taskID string) error {
	if s == nil || s.ScheduledTaskStore == nil {
		return ErrScheduledHostUnavailable
	}
	err := s.Delete(taskID)
	if err == nil {
		s.notifyChanged()
	}
	return err
}

// CheckDue 扫描所有已启用任务，对到期或错过周期且空闲的任务各触发一次（同 TaskID 严格单飞互斥）。
func (s *ScheduledTaskScheduler) CheckDue(ctx context.Context) int {
	if s == nil || s.ScheduledTaskStore == nil || s.host == nil {
		return 0
	}
	ctx, now, triggered := nonNilContext(ctx), s.Now(), 0
	for _, task := range s.ListTasks() {
		if ctx.Err() != nil {
			break
		}
		if ScheduledWasMissedSince(task, now) {
			if _, err := s.triggerTask(ctx, task.ID, now, true); err == nil {
				triggered++
			}
		}
	}
	return triggered
}

// RunNow 立即手动触发指定 ID 的定时任务，与 CheckDue 共用同 TaskID 单飞锁与忙碌守卫。
func (s *ScheduledTaskScheduler) RunNow(ctx context.Context, taskID string) (pluginapi.ScheduledTask, error) {
	if s == nil || s.ScheduledTaskStore == nil || s.host == nil {
		return pluginapi.ScheduledTask{}, ErrScheduledHostUnavailable
	}
	return s.triggerTask(nonNilContext(ctx), taskID, s.Now(), false)
}

// RecordRunStarted 允许宿主在启动 Turn 前原子预登记本次运行会话与引擎 ID，防止快失败回写竞态。
func (s *ScheduledTaskScheduler) RecordRunStarted(taskID, sessionID, agentID string) (pluginapi.ScheduledTask, error) {
	if s == nil || s.ScheduledTaskStore == nil {
		return pluginapi.ScheduledTask{}, ErrScheduledHostUnavailable
	}
	return s.commitRunStarted(taskID, sessionID, agentID, false, s.Now())
}

// OnTurnFinished 在会话轮次结束时更新关联定时任务状态与未查看失败标记。
func (s *ScheduledTaskScheduler) OnTurnFinished(sessionID string, failed bool, errMsg string) (pluginapi.ScheduledTask, bool, error) {
	sid := strings.TrimSpace(sessionID)
	if s == nil || s.ScheduledTaskStore == nil || sid == "" {
		return pluginapi.ScheduledTask{}, false, nil
	}
	now := s.Now()
	updated, count, err := s.mutateMatching(now, true, func(t *pluginapi.ScheduledTask) bool {
		if t.LastSessionID != sid {
			return false
		}
		t.LastStatus, t.LastError = pluginapi.ScheduledTaskStatusDone, ""
		t.UnseenFailure = failed
		if failed {
			t.LastStatus, t.LastError = pluginapi.ScheduledTaskStatusFailed, strings.TrimSpace(errMsg)
		}
		return true
	})
	if count > 0 && err == nil {
		s.notifyChanged()
		return withScheduledNextRunAt(updated, now), true, nil
	}
	return pluginapi.ScheduledTask{}, count > 0, err
}

// OnSessionDeleted 在会话被删除时清理引用该会话的 LastSessionID（独立保留任务绑定 AgentID）。
func (s *ScheduledTaskScheduler) OnSessionDeleted(sessionID string) (int, error) {
	sid := strings.TrimSpace(sessionID)
	if s == nil || s.ScheduledTaskStore == nil || sid == "" {
		return 0, nil
	}
	_, count, err := s.mutateMatching(s.Now(), false, func(t *pluginapi.ScheduledTask) bool {
		if t.LastSessionID != sid {
			return false
		}
		t.LastSessionID = ""
		if t.LastStatus == pluginapi.ScheduledTaskStatusRunning {
			t.LastStatus = pluginapi.ScheduledTaskStatusIdle
		}
		return true
	})
	if count > 0 && err == nil {
		s.notifyChanged()
	}
	return count, err
}

func (s *ScheduledTaskScheduler) commitRunStarted(taskID, sessionID, agentID string, keepPreRecorded bool, at time.Time) (pluginapi.ScheduledTask, error) {
	sid, aid := strings.TrimSpace(sessionID), strings.TrimSpace(agentID)
	updated, _, err := s.updateOne(taskID, at, func(t *pluginapi.ScheduledTask, ts int64) bool {
		// 若宿主已在启动 Turn 前预登记本轮新会话，避免覆写快失败已结算的状态，仅补齐新增 AgentID。
		if keepPreRecorded && sid != "" && t.LastSessionID == sid {
			if aid != "" && t.AgentID != aid {
				t.AgentID = aid
				return true
			}
			return false
		}
		t.LastRunAt, t.LastSessionID = ts, sid
		if aid != "" {
			t.AgentID = aid
		}
		t.LastStatus, t.LastError = pluginapi.ScheduledTaskStatusRunning, ""
		return true
	})
	if err != nil {
		return pluginapi.ScheduledTask{}, err
	}
	return withScheduledNextRunAt(updated, at), nil
}

func (s *ScheduledTaskScheduler) triggerTask(ctx context.Context, id string, now time.Time, requireDue bool) (pluginapi.ScheduledTask, error) {
	taskID := strings.TrimSpace(id)
	if taskID == "" {
		return pluginapi.ScheduledTask{}, ErrScheduledTaskNotFound
	}
	s.mu.Lock()
	if s.launching[taskID] {
		s.mu.Unlock()
		return pluginapi.ScheduledTask{}, ErrScheduledTaskAlreadyRunning
	}
	s.launching[taskID] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.launching, taskID)
		s.mu.Unlock()
	}()

	task, ok := s.Get(taskID)
	if !ok {
		return pluginapi.ScheduledTask{}, fmt.Errorf("%w: %s", ErrScheduledTaskNotFound, taskID)
	}
	// 单飞锁内按最新持久化状态复核到期与启用态，防止并发 CheckDue/RunNow 或中途停用引发 TOCTOU 误触发。
	if requireDue && !ScheduledWasMissedSince(task, now) {
		return pluginapi.ScheduledTask{}, errors.New("scheduled: task not due")
	}
	// 上次触发会话仍在运行或等待审批时严格拒绝叠跑。
	if task.LastSessionID != "" && s.host.IsSessionBusy(ctx, task.LastSessionID) {
		return pluginapi.ScheduledTask{}, ErrScheduledTaskAlreadyRunning
	}
	sessionID, agentID, err := s.host.LaunchScheduledTask(ctx, withScheduledNextRunAt(task, now))
	if err != nil {
		if ctx.Err() != nil {
			return pluginapi.ScheduledTask{}, err
		}
		failedSnap, _, recErr := s.updateOne(task.ID, now, func(t *pluginapi.ScheduledTask, ts int64) bool {
			t.LastRunAt, t.LastStatus = ts, pluginapi.ScheduledTaskStatusFailed
			t.LastError, t.UnseenFailure = strings.TrimSpace(err.Error()), true
			return true
		})
		if recErr == nil {
			s.notifyChanged()
		}
		return withScheduledNextRunAt(failedSnap, now), err
	}
	updated, recErr := s.commitRunStarted(task.ID, sessionID, agentID, strings.TrimSpace(sessionID) != task.LastSessionID, now)
	if recErr == nil {
		s.notifyChanged()
	}
	return updated, recErr
}

func (s *ScheduledTaskScheduler) notifyChanged() {
	if s != nil && s.host != nil {
		s.host.OnTasksChanged()
	}
}

func nonNilContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}
