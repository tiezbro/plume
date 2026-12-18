// store.go 实现持久化定时唤醒任务原子存储 Store（零 GUI 依赖，兼容 plugins/plume.scheduled/tasks.json）。
package scheduled

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/infra/storage/jsonstore"
)

// Store 并发安全地管理持久化定时任务，经 jsonstore 原子落盘并在写盘失败时回滚内存。
type Store struct {
	mu         sync.RWMutex
	path       string
	clock      func() time.Time
	tasks      map[string]storedTask
	nextRunSeq uint64
}

// NewStore 打开或初始化 <dataDir>/plugins/plume.scheduled/tasks.json（空目录为纯内存，忽略损坏条目）。
func NewStore(dataDir string, clock func() time.Time) (*Store, error) {
	if clock == nil {
		clock = time.Now
	}
	s := &Store{path: StorePath(dataDir), clock: clock, tasks: map[string]storedTask{}}
	if s.path != "" {
		if err := s.loadLocked(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// Path 返回当前存储绑定的磁盘文件路径（纯内存模式下为空串）。
func (s *Store) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

// Now 返回存储当前使用的时钟时刻。
func (s *Store) Now() time.Time {
	if s == nil || s.clock == nil {
		return time.Now()
	}
	return s.clock()
}

// ListTasks 返回按创建时间升序、ID 升序稳定排列的任务快照列表（附带 NextRunAt）。
func (s *Store) ListTasks() []pluginapi.ScheduledTask {
	if s == nil {
		return []pluginapi.ScheduledTask{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	now, entries := s.clock(), s.orderedLocked()
	out := make([]pluginapi.ScheduledTask, len(entries))
	for i, e := range entries {
		out[i] = withNextRunAt(e, now)
	}
	return out
}

func (s *Store) listEntries() []storedTask {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.orderedLocked()
}

func (s *Store) getEntry(id string) (storedTask, bool) {
	key := strings.TrimSpace(id)
	if s == nil || key == "" {
		return storedTask{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.tasks[key]
	return e, ok
}

// Get 按 ID 查询单个持久化任务快照（附带当前时钟计算出的 NextRunAt）。
func (s *Store) Get(id string) (pluginapi.ScheduledTask, bool) {
	e, ok := s.getEntry(id)
	if !ok {
		return pluginapi.ScheduledTask{}, false
	}
	return withNextRunAt(e, s.Now()), true
}

// UnseenFailures 返回所有存在未查看失败的任务（按最近运行时间倒序、ID 升序排列）。
func (s *Store) UnseenFailures() []pluginapi.ScheduledTask {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	now := s.clock()
	var out []pluginapi.ScheduledTask
	for _, t := range s.tasks {
		if t.UnseenFailure {
			out = append(out, withNextRunAt(t, now))
		}
	}
	s.mu.RUnlock()
	if len(out) > 1 {
		slices.SortStableFunc(out, func(a, b pluginapi.ScheduledTask) int {
			return cmp.Or(cmp.Compare(b.LastRunAt, a.LastRunAt), cmp.Compare(a.ID, b.ID))
		})
	}
	return out
}

// Save 创建新任务或更新既有任务的可编辑配置，保留权威运行态与创建时间，写盘失败自动回滚内存。
func (s *Store) Save(task pluginapi.ScheduledTask) (pluginapi.ScheduledTask, error) {
	res, _, err := s.applySaveRequest(pluginapi.ScheduledTaskSaveRequest{Task: task}, s.Now())
	return res.Task, err
}

// Delete 删除指定 ID 的定时任务并原子落盘，写盘失败自动回滚内存。
func (s *Store) Delete(id string) error {
	key := strings.TrimSpace(id)
	return s.transact(time.Time{}, func(tasks map[string]storedTask, _ int64) (bool, error) {
		if _, exists := tasks[key]; key == "" || !exists {
			return false, fmt.Errorf("%w: %s", ErrTaskNotFound, key)
		}
		delete(tasks, key)
		return true, nil
	})
}

func (s *Store) applySaveRequest(req pluginapi.ScheduledTaskSaveRequest, now time.Time) (pluginapi.ScheduledTaskSaveResponse, bool, error) {
	if req.MarkAllSeen {
		_, marked, err := s.mutateMatching(now, false, func(e *storedTask) bool {
			changed := e.UnseenFailure
			e.UnseenFailure = false
			return changed
		})
		return pluginapi.ScheduledTaskSaveResponse{MarkedCount: marked}, marked > 0, err
	}
	if req.MarkSeen || req.ToggleEnabled != nil {
		marked := 0
		updated, changed, err := s.updateOne(req.Task.ID, now, func(e *storedTask, ts int64) bool {
			dirty := false
			if req.MarkSeen && e.UnseenFailure {
				e.UnseenFailure, marked, dirty = false, 1, true
			}
			if req.ToggleEnabled != nil && e.Enabled != *req.ToggleEnabled {
				e.Enabled, dirty = *req.ToggleEnabled, true
				if e.Enabled {
					// 停用期间不积累错过周期，重新启用从当前时刻重新起算下一周期。
					e.AnchorAt = ts
				} else {
					e.AnchorAt = 0
				}
			}
			return dirty
		})
		if err != nil {
			return pluginapi.ScheduledTaskSaveResponse{}, false, err
		}
		return pluginapi.ScheduledTaskSaveResponse{Task: withNextRunAt(updated, now), MarkedCount: marked}, changed, nil
	}
	task := req.Task
	if err := ValidateTask(&task); err != nil {
		return pluginapi.ScheduledTaskSaveResponse{}, false, err
	}
	var entry storedTask
	if err := s.transact(now, func(tasks map[string]storedTask, nowMs int64) (bool, error) {
		prev, exists := tasks[task.ID]
		entry = mergeSavedEntry(prev, exists, task, s.newUniqueIDLocked, nowMs)
		tasks[entry.ID] = entry
		return true, nil
	}); err != nil {
		return pluginapi.ScheduledTaskSaveResponse{}, false, err
	}
	return pluginapi.ScheduledTaskSaveResponse{Task: withNextRunAt(entry, now)}, true, nil
}

func (s *Store) updateOne(id string, at time.Time, fn func(*storedTask, int64) bool) (storedTask, bool, error) {
	key, changed, res := strings.TrimSpace(id), false, storedTask{}
	err := s.transact(at, func(tasks map[string]storedTask, ts int64) (bool, error) {
		cur, ok := tasks[key]
		if key == "" || !ok {
			return false, fmt.Errorf("%w: %s", ErrTaskNotFound, key)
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

func (s *Store) mutateMatching(at time.Time, firstOnly bool, fn func(*storedTask) bool) (storedTask, int, error) {
	last, count := storedTask{}, 0
	err := s.transact(at, func(tasks map[string]storedTask, ts int64) (bool, error) {
		for id, e := range tasks {
			if !fn(&e) {
				continue
			}
			e.UpdatedAt, e.NextRunAt = ts, 0
			tasks[id], last, count = e, e, count+1
			if firstOnly {
				break
			}
		}
		return count > 0, nil
	})
	return last, count, err
}

func (s *Store) transact(at time.Time, fn func(map[string]storedTask, int64) (bool, error)) error {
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

func (s *Store) orderedLocked() []storedTask {
	out := make([]storedTask, 0, len(s.tasks))
	for _, e := range s.tasks {
		e.NextRunAt = 0
		out = append(out, e)
	}
	slices.SortStableFunc(out, func(a, b storedTask) int {
		return cmp.Or(cmp.Compare(a.CreatedAt, b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	return out
}

func (s *Store) loadLocked() error {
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
	loaded := make(map[string]storedTask, len(payload.Tasks))
	for _, rawTask := range payload.Tasks {
		var e storedTask
		// 逐条宽容解码与校验，确保单条损坏记录不影响其余任务加载。
		if json.Unmarshal(rawTask, &e) == nil && ValidateTask(&e.ScheduledTask) == nil && e.ID != "" {
			e.NextRunAt = 0
			if !e.Enabled {
				e.AnchorAt = 0
			}
			loaded[e.ID] = e
		}
	}
	s.tasks = loaded
	return nil
}

func (s *Store) saveLocked() error {
	if s.path == "" {
		return nil
	}
	type diskPayload struct {
		Version int          `json:"version"`
		Tasks   []storedTask `json:"tasks"`
	}
	if err := jsonstore.New(jsonstore.Options[diskPayload]{Path: s.path, Indent: true}).Save(diskPayload{Version: 1, Tasks: s.orderedLocked()}); err != nil {
		return fmt.Errorf("scheduled: save tasks store: %w", err)
	}
	return nil
}

func (s *Store) newUniqueIDLocked() string {
	var buf [8]byte
	for {
		// Go 1.24+ crypto/rand.Read 永不返回错误。
		_, _ = rand.Read(buf[:])
		id := "sched-" + hex.EncodeToString(buf[:])
		if _, exists := s.tasks[id]; !exists {
			return id
		}
	}
}
