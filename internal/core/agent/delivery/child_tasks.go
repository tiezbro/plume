// child_tasks.go 追踪父会话派发给子智能体/子会话的任务队列与生命周期状态。
// 核心入口：ChildTaskTracker（Enqueue、MarkRunning、Complete、Fail、Cancel、CancelByParentStop、ListForChild、ListForParent、ForgetSession）。
package delivery

import (
	"strings"
	"sync"
	"time"
)

// ChildTaskStatus 表示子任务的五态生命周期。
type ChildTaskStatus string

const (
	// ChildTaskQueued 表示任务已派发入队，等待子会话承接执行。
	ChildTaskQueued ChildTaskStatus = "queued"
	// ChildTaskRunning 表示子会话正在执行该任务。
	ChildTaskRunning ChildTaskStatus = "running"
	// ChildTaskDone 表示任务已成功完成。
	ChildTaskDone ChildTaskStatus = "done"
	// ChildTaskFailed 表示任务执行失败。
	ChildTaskFailed ChildTaskStatus = "failed"
	// ChildTaskCancelled 表示任务被人工、系统或父会话停机取消。
	ChildTaskCancelled ChildTaskStatus = "cancelled"
)

// IsTerminal 报告该子任务状态是否已处于终态。
func (s ChildTaskStatus) IsTerminal() bool {
	return s == ChildTaskDone || s == ChildTaskFailed || s == ChildTaskCancelled
}

// ChildTask 描述单条由父会话派发给子会话执行的协作任务记录。
type ChildTask struct {
	ID          string          `json:"id"`
	ParentID    string          `json:"parentId"`
	ChildID     string          `json:"childId"`
	Title       string          `json:"title"`
	Instruction string          `json:"instruction"`
	Status      ChildTaskStatus `json:"status"`
	CancelledBy string          `json:"cancelledBy,omitempty"`
	Error       string          `json:"error,omitempty"`
	UpdatedAt   time.Time       `json:"updatedAt"`
}

// ChildTaskTracker 线程安全地维护父子协作任务状态，并实现 PendingSummary 供防空转等待守护查询。
type ChildTaskTracker struct {
	mu       sync.RWMutex
	clock    func() time.Time
	onChange func(ChildTask)
	byID     map[string]ChildTask
	order    []string
}

// NewChildTaskTracker 创建新的子任务追踪器。
func NewChildTaskTracker() *ChildTaskTracker {
	return &ChildTaskTracker{
		clock: time.Now,
		byID:  map[string]ChildTask{},
	}
}

// SetClock 注入自定义时钟（用于确定性测试）。
func (t *ChildTaskTracker) SetClock(fn func() time.Time) {
	if t == nil {
		return
	}
	t.mu.Lock()
	if fn == nil {
		t.clock = time.Now
	} else {
		t.clock = fn
	}
	t.mu.Unlock()
}

// SetOnChange 注册子任务状态变更回调（始终在解锁后调用）。
func (t *ChildTaskTracker) SetOnChange(fn func(ChildTask)) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.onChange = fn
	t.mu.Unlock()
}

func (t *ChildTaskTracker) nowLocked() time.Time {
	if t.clock != nil {
		return t.clock()
	}
	return time.Now()
}

// Enqueue 登记一条新子任务（缺省状态归一化为 ChildTaskQueued）。
func (t *ChildTaskTracker) Enqueue(task ChildTask) ChildTask {
	if t == nil || strings.TrimSpace(task.ID) == "" {
		return ChildTask{}
	}
	if task.Status == "" {
		task.Status = ChildTaskQueued
	}
	t.mu.Lock()
	if task.UpdatedAt.IsZero() {
		task.UpdatedAt = t.nowLocked()
	}
	if _, exists := t.byID[task.ID]; !exists {
		t.order = append(t.order, task.ID)
	}
	t.byID[task.ID] = task
	cb := t.onChange
	t.mu.Unlock()

	if cb != nil {
		cb(task)
	}
	return task
}

// Get 按任务 ID 查询子任务快照。
func (t *ChildTaskTracker) Get(taskID string) (ChildTask, bool) {
	if t == nil || taskID == "" {
		return ChildTask{}, false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	task, ok := t.byID[taskID]
	return task, ok
}

// MarkRunning 将未终结的子任务推进为运行态；若任务已取消或已终结则拒绝复活并返回 false。
func (t *ChildTaskTracker) MarkRunning(taskID string) (ChildTask, bool) {
	return t.transition(taskID, func(task *ChildTask) {
		task.Status = ChildTaskRunning
		task.Error = ""
		task.CancelledBy = ""
	})
}

// Complete 将未终结的子任务标记为完成态。
func (t *ChildTaskTracker) Complete(taskID string) (ChildTask, bool) {
	return t.transition(taskID, func(task *ChildTask) {
		task.Status = ChildTaskDone
		task.Error = ""
	})
}

// Fail 将未终结的子任务标记为失败态并记录错误摘要。
func (t *ChildTaskTracker) Fail(taskID, errMsg string) (ChildTask, bool) {
	return t.transition(taskID, func(task *ChildTask) {
		task.Status = ChildTaskFailed
		task.Error = errMsg
	})
}

// Cancel 将未终结的子任务标记为已取消并记录取消来源。
func (t *ChildTaskTracker) Cancel(taskID, cancelledBy string) (ChildTask, bool) {
	return t.transition(taskID, func(task *ChildTask) {
		task.Status = ChildTaskCancelled
		task.CancelledBy = cancelledBy
	})
}

func (t *ChildTaskTracker) transition(taskID string, mutate func(*ChildTask)) (ChildTask, bool) {
	if t == nil || taskID == "" {
		return ChildTask{}, false
	}
	t.mu.Lock()
	task, ok := t.byID[taskID]
	if !ok || task.Status.IsTerminal() {
		t.mu.Unlock()
		return task, false
	}
	mutate(&task)
	task.UpdatedAt = t.nowLocked()
	t.byID[taskID] = task
	cb := t.onChange
	t.mu.Unlock()

	if cb != nil {
		cb(task)
	}
	return task, true
}

// CancelByParentStop 在父会话主动停止时，批量取消该父会话下全部尚未终结的子任务（queued/running）。
func (t *ChildTaskTracker) CancelByParentStop(parentID string) []ChildTask {
	return t.CancelForParent(parentID, "parent_stop")
}

// CancelForParent 按指定原因批量取消某父会话下全部尚未终结的子任务，并在释放锁后逐条触发 onChange。
func (t *ChildTaskTracker) CancelForParent(parentID, cancelledBy string) []ChildTask {
	pid := strings.TrimSpace(parentID)
	if t == nil || pid == "" {
		return nil
	}
	reason := strings.TrimSpace(cancelledBy)
	if reason == "" {
		reason = "parent_stop"
	}
	t.mu.Lock()
	now := t.nowLocked()
	var cancelled []ChildTask
	for _, id := range t.order {
		task, ok := t.byID[id]
		if !ok || task.ParentID != pid || task.Status.IsTerminal() {
			continue
		}
		task.Status = ChildTaskCancelled
		task.CancelledBy = reason
		task.UpdatedAt = now
		t.byID[id] = task
		cancelled = append(cancelled, task)
	}
	cb := t.onChange
	t.mu.Unlock()

	if cb != nil {
		for _, task := range cancelled {
			cb(task)
		}
	}
	return cancelled
}

// ListForChild 按入队顺序返回指派给指定子会话的全部任务副本。
func (t *ChildTaskTracker) ListForChild(childID string) []ChildTask {
	if t == nil || childID == "" {
		return nil
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	var out []ChildTask
	for _, id := range t.order {
		if task, ok := t.byID[id]; ok && task.ChildID == childID {
			out = append(out, task)
		}
	}
	return out
}

// ListForParent 按入队顺序返回由指定父会话派发的全部任务副本。
func (t *ChildTaskTracker) ListForParent(parentID string) []ChildTask {
	if t == nil || parentID == "" {
		return nil
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	var out []ChildTask
	for _, id := range t.order {
		if task, ok := t.byID[id]; ok && task.ParentID == parentID {
			out = append(out, task)
		}
	}
	return out
}

// PendingSummary 统计父会话当前仍在排队或运行中的子任务数量与简要标题列表，直接兼容 guard.PendingWaiters 契约。
func (t *ChildTaskTracker) PendingSummary(parentID string) (int, string) {
	if t == nil || parentID == "" {
		return 0, ""
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	var titles []string
	count := 0
	for _, id := range t.order {
		task, ok := t.byID[id]
		if !ok || task.ParentID != parentID || task.Status.IsTerminal() {
			continue
		}
		count++
		label := strings.TrimSpace(task.Title)
		if label == "" {
			label = task.ID
		}
		if len(titles) < 3 {
			titles = append(titles, label)
		}
	}
	if count == 0 {
		return 0, ""
	}
	return count, strings.Join(titles, ", ")
}

// ActiveParentIDs 单次加锁返回当前存在排队或运行中子任务的父会话 ID 集合；无活跃项时返回 nil。
func (t *ChildTaskTracker) ActiveParentIDs() map[string]struct{} {
	if t == nil {
		return nil
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	var parents map[string]struct{}
	for _, task := range t.byID {
		if task.ParentID == "" || task.Status.IsTerminal() {
			continue
		}
		if parents == nil {
			parents = make(map[string]struct{})
		}
		parents[task.ParentID] = struct{}{}
	}
	return parents
}

// ForgetSession 清理与指定会话（作为父会话或子会话）关联的全部子任务记录。
func (t *ChildTaskTracker) ForgetSession(sessionID string) {
	if t == nil || sessionID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	kept := t.order[:0]
	for _, id := range t.order {
		task, ok := t.byID[id]
		if !ok {
			continue
		}
		if task.ParentID == sessionID || task.ChildID == sessionID {
			delete(t.byID, id)
			continue
		}
		kept = append(kept, id)
	}
	t.order = kept
}
