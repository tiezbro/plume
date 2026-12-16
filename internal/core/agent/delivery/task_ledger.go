// task_ledger.go 实现宿主级统一任务中心账本 TaskLedger、核心数据模型（TaskOrigin/TaskState/TaskRecord）、
// 按父会话隔离的版本号与不可变快照缓存、atomicfile 原子写盘、ResolveTask 查询以及锁外订阅注册。
package delivery

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"plume/internal/infra/storage/atomicfile"
)

const taskLedgerSchemaVersion = 1

// TaskOrigin 标识统一任务中心中单条任务的创建来源。
type TaskOrigin string

const (
	// TaskOriginLocal 表示 Plume 宿主本地托管派发的子智能体任务。
	TaskOriginLocal TaskOrigin = "local"
	// TaskOriginProviderNative 表示外部执行引擎原生运行、无 Plume 子会话的只读观测子任务。
	TaskOriginProviderNative TaskOrigin = "provider_native"
	// TaskOriginSidechat 表示侧栏/伴随子对话衍生的任务。
	TaskOriginSidechat TaskOrigin = "sidechat"
	// TaskOriginSpawn 表示独立派生兄弟会话（spawn_session）关联的任务。
	TaskOriginSpawn TaskOrigin = "spawn"
)

// TaskState 表示任务中心内单条任务的五态生命周期。
type TaskState string

const (
	// TaskQueued 表示任务已登记入队，等待执行。
	TaskQueued TaskState = "queued"
	// TaskRunning 表示任务正在运行中。
	TaskRunning TaskState = "running"
	// TaskDone 表示任务已成功完成。
	TaskDone TaskState = "done"
	// TaskFailed 表示任务执行失败。
	TaskFailed TaskState = "failed"
	// TaskStopped 表示任务被中止、中断或随父会话生命周期停止。
	TaskStopped TaskState = "stopped"
)

// IsActive 报告该任务状态是否仍处于排队或运行中的活跃态。
func (s TaskState) IsActive() bool {
	return s == TaskQueued || s == TaskRunning
}

// IsTerminal 报告该任务状态是否已落定为终态。
func (s TaskState) IsTerminal() bool {
	return s == TaskDone || s == TaskFailed || s == TaskStopped
}

// 常用任务终止/停止原因常量，字段本身保持 string 类型以便各执行域按需扩展。
const (
	TaskStopDone            = "done"
	TaskStopAborted         = "aborted"
	TaskStopInterrupted     = "interrupted"
	TaskStopError           = "error"
	TaskStopParentTruncated = "parent_truncated"
	TaskStopParentStopped   = "parent_stopped"
	TaskStopParentDeleted   = "parent_deleted"
)

// TaskRecord 是宿主统一任务中心的一等公民任务快照；ChildSessionID 为可选字段，外部引擎原生子任务可为空。
type TaskRecord struct {
	ID              string          `json:"id"`
	ParentSessionID string          `json:"parentSessionId"`
	ChildSessionID  string          `json:"childSessionId,omitempty"`
	ToolCallID      string          `json:"toolCallId,omitempty"`
	Owner           string          `json:"owner,omitempty"`
	Origin          TaskOrigin      `json:"origin,omitempty"`
	Agent           string          `json:"agent,omitempty"`
	Description     string          `json:"description,omitempty"`
	Prompt          string          `json:"prompt,omitempty"`
	CWD             string          `json:"cwd,omitempty"`
	Model           string          `json:"model,omitempty"`
	Thinking        string          `json:"thinking,omitempty"`
	PinModel        bool            `json:"pinModel,omitempty"`
	State           TaskState       `json:"state"`
	StopReason      string          `json:"stopReason,omitempty"`
	Error           string          `json:"error,omitempty"`
	ResultText      string          `json:"resultText,omitempty"`
	Yielded         json.RawMessage `json:"yielded,omitempty"`
	YieldWarnings   []string        `json:"yieldWarnings,omitempty"`
	Resumable       bool            `json:"resumable"`
	Reported        *bool           `json:"reported,omitempty"`
	ResumedCount    int             `json:"resumedCount,omitempty"`
	Provider        string          `json:"provider,omitempty"`
	NativeID        string          `json:"nativeId,omitempty"`
	NativeTurnID    string          `json:"nativeTurnId,omitempty"`
	CurrentActivity string          `json:"currentActivity,omitempty"`
	ToolCallCount   int             `json:"toolCallCount,omitempty"`
	ActivityLog     []string        `json:"activityLog,omitempty"`
	CreatedAt       int64           `json:"createdAt"`
	StartedAt       int64           `json:"startedAt,omitempty"`
	UpdatedAt       int64           `json:"updatedAt"`
	FinishedAt      int64           `json:"finishedAt,omitempty"`
}

// Clone 返回任务记录的深拷贝副本，确保调用方与账本内部不共享可变指针或切片。
func (t TaskRecord) Clone() TaskRecord {
	cp := t
	if t.Reported != nil {
		v := *t.Reported
		cp.Reported = &v
	}
	cp.Yielded = slices.Clone(t.Yielded)
	cp.YieldWarnings = slices.Clone(t.YieldWarnings)
	cp.ActivityLog = slices.Clone(t.ActivityLog)
	return cp
}

// IsProviderNative 报告该任务是否由外部执行引擎原生运行（非 Plume 自托管子会话）。
func (t TaskRecord) IsProviderNative() bool {
	return t.Origin == TaskOriginProviderNative
}

// IsReported 报告该任务结果是否已送达父会话；未显式标记时按非中止/中断/父级清理停机推断。
func (t TaskRecord) IsReported() bool {
	if t.Reported != nil {
		return *t.Reported
	}
	switch t.StopReason {
	case TaskStopAborted, TaskStopInterrupted, TaskStopParentTruncated, TaskStopParentStopped, TaskStopParentDeleted:
		return false
	default:
		return true
	}
}

type taskLedgerSnapshot struct {
	Version int          `json:"version"`
	Tasks   []TaskRecord `json:"tasks"`
}

// TaskLedger 是线程安全的宿主统一任务中心账本，支持全局与按父会话隔离的版本号、
// 按父会话不可变快照缓存、可选 atomicfile 原子写盘以及严格锁外触发的订阅与取消回调。
type TaskLedger struct {
	mu           sync.RWMutex
	path         string
	clock        func() time.Time
	version      atomic.Uint64
	parentVers   map[string]uint64
	tasks        map[string]TaskRecord
	order        []string
	parentSnaps  map[string][]TaskRecord
	allSnap      []TaskRecord
	allSnapValid bool
	nextSubID    uint64
	subs         map[uint64]func(parentID string)
	onCancel     func(TaskRecord)
}

// NewTaskLedger 创建纯内存模式的任务中心账本（不落盘）。
func NewTaskLedger() *TaskLedger {
	return &TaskLedger{
		clock:       time.Now,
		parentVers:  make(map[string]uint64),
		tasks:       make(map[string]TaskRecord),
		parentSnaps: make(map[string][]TaskRecord),
		subs:        make(map[uint64]func(parentID string)),
	}
}

// OpenTaskLedger 打开并加载持久化任务账本文件；path 为空退回纯内存模式，文件不存在则初始化空账本。
func OpenTaskLedger(path string) (*TaskLedger, error) {
	l := NewTaskLedger()
	cleanPath := strings.TrimSpace(path)
	if cleanPath == "" {
		return l, nil
	}
	l.path = cleanPath
	raw, err := os.ReadFile(cleanPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return l, nil
		}
		return nil, fmt.Errorf("task ledger read %q: %w", cleanPath, err)
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return l, nil
	}
	var snap taskLedgerSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return nil, fmt.Errorf("task ledger parse %q: %w", cleanPath, err)
	}
	for _, rec := range snap.Tasks {
		rec = normalizeTaskRecord(rec)
		if rec.ID == "" {
			continue
		}
		if _, exists := l.tasks[rec.ID]; !exists {
			l.order = append(l.order, rec.ID)
		}
		l.tasks[rec.ID] = rec.Clone()
	}
	return l, nil
}

// Path 返回底层持久化文件路径；纯内存模式返回空字符串。
func (l *TaskLedger) Path() string {
	if l == nil {
		return ""
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.path
}

// SetClock 注入自定义时钟供确定性测试使用；传 nil 时恢复为 time.Now。
func (l *TaskLedger) SetClock(fn func() time.Time) {
	if l == nil {
		return
	}
	l.mu.Lock()
	if fn == nil {
		l.clock = time.Now
	} else {
		l.clock = fn
	}
	l.mu.Unlock()
}

// Version 返回账本全局单调递增版本号（每次任务新增、变更或删除时递增）。
func (l *TaskLedger) Version() uint64 {
	if l == nil {
		return 0
	}
	return l.version.Load()
}

// ParentVersion 返回指定父会话的隔离单调版本号；无关父会话变更不会使该版本号抖动。
func (l *TaskLedger) ParentVersion(parentID string) uint64 {
	if l == nil {
		return 0
	}
	pid := strings.TrimSpace(parentID)
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.parentVers[pid]
}

// Subscribe 注册任务变更监听器，返回幂等退订函数；回调严格在释放内部锁后执行，避免重入死锁。
func (l *TaskLedger) Subscribe(fn func(parentID string)) func() {
	if l == nil || fn == nil {
		return func() {}
	}
	l.mu.Lock()
	l.nextSubID++
	id := l.nextSubID
	l.subs[id] = fn
	l.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			delete(l.subs, id)
			l.mu.Unlock()
		})
	}
}

// SetOnCancel 注册任务取消回调（严格在释放内部锁后触发，便于宿主执行器安全停跑子会话）。
func (l *TaskLedger) SetOnCancel(fn func(TaskRecord)) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.onCancel = fn
	l.mu.Unlock()
}

// Upsert 新增或更新单条任务记录，并在配置持久化路径时通过 atomicfile 原子落盘。
func (l *TaskLedger) Upsert(rec TaskRecord) error {
	return l.upsert(rec, true)
}

// UpsertMemory 仅更新内存任务记录与版本号，不触发磁盘落盘，专供高频流式 delta 更新使用。
func (l *TaskLedger) UpsertMemory(rec TaskRecord) error {
	return l.upsert(rec, false)
}

func (l *TaskLedger) upsert(rec TaskRecord, flush bool) error {
	if l == nil {
		return errors.New("task ledger: nil ledger")
	}
	rec = normalizeTaskRecord(rec)
	if rec.ID == "" {
		return errors.New("task ledger: empty task id")
	}

	l.mu.Lock()
	now := l.nowMsLocked()
	old, exists := l.tasks[rec.ID]
	if rec.CreatedAt == 0 {
		if exists && old.CreatedAt > 0 {
			rec.CreatedAt = old.CreatedAt
		} else {
			rec.CreatedAt = now
		}
	}
	rec.UpdatedAt = now
	stored := rec.Clone()

	// 因为需要保证写盘失败时不污染内存与版本号，所以配置持久化路径时先基于待提交视图原子落盘再提交内存。
	if flush && l.path != "" {
		pending := l.buildSnapshotWithUpsertLocked(stored, exists)
		if err := writeTaskLedgerFile(l.path, pending); err != nil {
			l.mu.Unlock()
			return err
		}
	}

	if !exists {
		l.order = append(l.order, stored.ID)
	}
	l.tasks[stored.ID] = stored
	parents := collectDistinctParents(old.ParentSessionID, stored.ParentSessionID)
	l.invalidateParentsLocked(parents...)
	subs := l.snapshotSubsLocked()
	l.mu.Unlock()

	notifySubscribers(subs, parents)
	return nil
}

// Get 按任务 ID 返回任务记录的深拷贝副本。
func (l *TaskLedger) Get(taskID string) (TaskRecord, bool) {
	id := strings.TrimSpace(taskID)
	if l == nil || id == "" {
		return TaskRecord{}, false
	}
	l.mu.RLock()
	rec, ok := l.tasks[id]
	l.mu.RUnlock()
	if !ok {
		return TaskRecord{}, false
	}
	return rec.Clone(), true
}

// FindBySession 按可选 ChildSessionID 逆序查找最近一条关联任务；空 ID 直接返回未命中。
func (l *TaskLedger) FindBySession(childSessionID string) (TaskRecord, bool) {
	sid := strings.TrimSpace(childSessionID)
	if l == nil || sid == "" {
		return TaskRecord{}, false
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	for i := len(l.order) - 1; i >= 0; i-- {
		if rec, ok := l.tasks[l.order[i]]; ok && rec.ChildSessionID == sid {
			return rec.Clone(), true
		}
	}
	return TaskRecord{}, false
}

// FindByToolCall 按 ToolCallID 逆序查找最近一条关联任务；parentID 非空时限定同一父会话。
func (l *TaskLedger) FindByToolCall(parentID, toolCallID string) (TaskRecord, bool) {
	cid := strings.TrimSpace(toolCallID)
	if l == nil || cid == "" {
		return TaskRecord{}, false
	}
	pid := strings.TrimSpace(parentID)
	l.mu.RLock()
	defer l.mu.RUnlock()
	for i := len(l.order) - 1; i >= 0; i-- {
		rec, ok := l.tasks[l.order[i]]
		if !ok || rec.ToolCallID != cid {
			continue
		}
		if pid != "" && rec.ParentSessionID != pid {
			continue
		}
		return rec.Clone(), true
	}
	return TaskRecord{}, false
}

// ResolveTask 按确定优先级（TaskID > ChildSessionID > ToolCallID > Agent）解析任务记录；
// parentID 非空时严格限定在该父会话范围内，Agent 匹配忽略前导 @ 且活跃任务优先于历史终态任务。
func (l *TaskLedger) ResolveTask(parentID, query string) (TaskRecord, bool) {
	q := strings.TrimSpace(query)
	if l == nil || q == "" {
		return TaskRecord{}, false
	}
	pid := strings.TrimSpace(parentID)

	l.mu.RLock()
	defer l.mu.RUnlock()

	if rec, ok := l.tasks[q]; ok && (pid == "" || rec.ParentSessionID == pid) {
		return rec.Clone(), true
	}
	if rec, ok := l.findReverseLocked(pid, func(r TaskRecord) bool {
		return r.ChildSessionID != "" && r.ChildSessionID == q
	}); ok {
		return rec.Clone(), true
	}
	if rec, ok := l.findReverseLocked(pid, func(r TaskRecord) bool {
		return r.ToolCallID != "" && r.ToolCallID == q
	}); ok {
		return rec.Clone(), true
	}

	wantAgent := strings.TrimPrefix(q, "@")
	if wantAgent == "" {
		return TaskRecord{}, false
	}
	if rec, ok := l.findReverseLocked(pid, func(r TaskRecord) bool {
		return r.State.IsActive() && strings.EqualFold(strings.TrimPrefix(r.Agent, "@"), wantAgent)
	}); ok {
		return rec.Clone(), true
	}
	if rec, ok := l.findReverseLocked(pid, func(r TaskRecord) bool {
		return strings.EqualFold(strings.TrimPrefix(r.Agent, "@"), wantAgent)
	}); ok {
		return rec.Clone(), true
	}
	return TaskRecord{}, false
}

func (l *TaskLedger) findReverseLocked(pid string, match func(TaskRecord) bool) (TaskRecord, bool) {
	for i := len(l.order) - 1; i >= 0; i-- {
		rec, ok := l.tasks[l.order[i]]
		if !ok {
			continue
		}
		if pid != "" && rec.ParentSessionID != pid {
			continue
		}
		if match(rec) {
			return rec, true
		}
	}
	return TaskRecord{}, false
}

// ListForParent 按创建顺序返回指定父会话的不可变只读快照切片；无该父会话写入期间直接复用缓存切片。
func (l *TaskLedger) ListForParent(parentID string) []TaskRecord {
	pid := strings.TrimSpace(parentID)
	if l == nil || pid == "" {
		return nil
	}
	l.mu.RLock()
	snap, ok := l.parentSnaps[pid]
	l.mu.RUnlock()
	if ok {
		return snap
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if snap, ok = l.parentSnaps[pid]; ok {
		return snap
	}
	out := make([]TaskRecord, 0)
	for _, id := range l.order {
		if rec, exists := l.tasks[id]; exists && rec.ParentSessionID == pid {
			out = append(out, rec.Clone())
		}
	}
	out = out[:len(out):len(out)]
	l.parentSnaps[pid] = out
	return out
}

// ActiveManagedParentIDs 单次读锁返回存在活跃且非外部原生任务的父会话 ID 集合；无活跃项时返回 nil。
func (l *TaskLedger) ActiveManagedParentIDs() map[string]struct{} {
	if l == nil {
		return nil
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	var parents map[string]struct{}
	for _, rec := range l.tasks {
		if rec.ParentSessionID == "" || !rec.State.IsActive() || rec.IsProviderNative() {
			continue
		}
		if parents == nil {
			parents = make(map[string]struct{})
		}
		parents[rec.ParentSessionID] = struct{}{}
	}
	return parents
}

// ListAll 按创建顺序返回全账本任务的不可变只读快照切片；无写入期间直接复用缓存切片。
func (l *TaskLedger) ListAll() []TaskRecord {
	if l == nil {
		return nil
	}
	l.mu.RLock()
	if l.allSnapValid {
		snap := l.allSnap
		l.mu.RUnlock()
		return snap
	}
	l.mu.RUnlock()

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.allSnapValid {
		return l.allSnap
	}
	out := make([]TaskRecord, 0, len(l.order))
	for _, id := range l.order {
		if rec, exists := l.tasks[id]; exists {
			out = append(out, rec.Clone())
		}
	}
	out = out[:len(out):len(out)]
	l.allSnap = out
	l.allSnapValid = true
	return out
}

func (l *TaskLedger) nowMsLocked() int64 {
	if l.clock != nil {
		return l.clock().UnixMilli()
	}
	return time.Now().UnixMilli()
}

func (l *TaskLedger) invalidateParentsLocked(parentIDs ...string) {
	l.version.Add(1)
	l.allSnap = nil
	l.allSnapValid = false
	for _, pid := range parentIDs {
		l.parentVers[pid]++
		delete(l.parentSnaps, pid)
	}
}

func (l *TaskLedger) snapshotSubsLocked() []func(parentID string) {
	if len(l.subs) == 0 {
		return nil
	}
	out := make([]func(parentID string), 0, len(l.subs))
	for _, fn := range l.subs {
		out = append(out, fn)
	}
	return out
}

func (l *TaskLedger) buildSnapshotWithUpsertLocked(rec TaskRecord, exists bool) []TaskRecord {
	out := make([]TaskRecord, 0, len(l.order)+1)
	for _, id := range l.order {
		if id == rec.ID {
			out = append(out, rec.Clone())
			continue
		}
		if cur, ok := l.tasks[id]; ok {
			out = append(out, cur.Clone())
		}
	}
	if !exists {
		out = append(out, rec.Clone())
	}
	return out
}

func (l *TaskLedger) flushBestEffortLocked(op string) {
	if l.path == "" {
		return
	}
	tasks := make([]TaskRecord, 0, len(l.order))
	for _, id := range l.order {
		if rec, ok := l.tasks[id]; ok {
			tasks = append(tasks, rec.Clone())
		}
	}
	if err := writeTaskLedgerFile(l.path, tasks); err != nil {
		// 因为取消/事件收敛不返回 error 且不得阻断内存状态推进，所以落盘失败时记录诊断日志而非静默吞错。
		log.Printf("plume: task ledger flush (%s) failed: %v", op, err)
	}
}

func writeTaskLedgerFile(dst string, tasks []TaskRecord) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("task ledger mkdir %q: %w", dir, err)
	}
	body, err := json.MarshalIndent(taskLedgerSnapshot{
		Version: taskLedgerSchemaVersion,
		Tasks:   tasks,
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("task ledger marshal: %w", err)
	}
	if err := atomicfile.WritePrivate(dst, append(body, '\n')); err != nil {
		return fmt.Errorf("task ledger write %q: %w", dst, err)
	}
	return nil
}

func normalizeTaskRecord(rec TaskRecord) TaskRecord {
	rec.ID = strings.TrimSpace(rec.ID)
	rec.ParentSessionID = strings.TrimSpace(rec.ParentSessionID)
	rec.ChildSessionID = strings.TrimSpace(rec.ChildSessionID)
	rec.ToolCallID = strings.TrimSpace(rec.ToolCallID)
	if rec.State == "" {
		rec.State = TaskQueued
	}
	if rec.Origin == "" {
		rec.Origin = TaskOriginLocal
	}
	return rec
}

func collectDistinctParents(oldParent, newParent string) []string {
	if oldParent == "" || oldParent == newParent {
		return []string{newParent}
	}
	return []string{oldParent, newParent}
}

func notifySubscribers(subs []func(parentID string), parentIDs []string) {
	if len(subs) == 0 || len(parentIDs) == 0 {
		return
	}
	for _, pid := range parentIDs {
		for _, fn := range subs {
			fn(pid)
		}
	}
}
