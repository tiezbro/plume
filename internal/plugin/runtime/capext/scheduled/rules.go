// rules.go 定义定时唤醒任务目录常量、哨兵错误、宿主契约接口（Ops/TurnHost/TimerStopper）、
// 调度配置及唯一权威的时间解析、校验、下周期计算与运行态转移规则。
package scheduled

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// PluginID、DefaultTickInterval 与 DefaultStartupCatchupDelay 定义定时任务目录与默认调度周期。
const (
	PluginID                   = "plume.scheduled"
	DefaultTickInterval        = 15 * time.Second
	DefaultStartupCatchupDelay = 5 * time.Second
)

// ErrEmptyName 等哨兵错误描述定时任务校验、查找、单飞互斥与宿主不可用失败原因。
var (
	ErrEmptyName          = errors.New("scheduled: task name is required")
	ErrEmptyPrompt        = errors.New("scheduled: task prompt is required")
	ErrInvalidKind        = errors.New("scheduled: invalid schedule kind")
	ErrInvalidDailyTime   = errors.New("scheduled: daily time must be HH:MM (00:00..23:59)")
	ErrInvalidInterval    = errors.New("scheduled: interval minutes must be >= 1")
	ErrTaskNotFound       = errors.New("scheduled: task not found")
	ErrTaskAlreadyRunning = errors.New("scheduled: previous run is still active")
	ErrHostUnavailable    = errors.New("scheduled: host unavailable")
)

// Ops 抽象宿主侧持久化定时唤醒任务管理能力（wakeups.schedule 任务作用域）。
type Ops interface {
	ListTasks() []pluginapi.ScheduledTask
	SaveTask(req pluginapi.ScheduledTaskSaveRequest) (pluginapi.ScheduledTaskSaveResponse, error)
	RemoveTask(taskID string) error
	RunNow(ctx context.Context, taskID string) (pluginapi.ScheduledTask, error)
	CheckDue(ctx context.Context) int
	UnseenFailures() []pluginapi.ScheduledTask
	Now() time.Time
}

// TimerStopper 抽象可停止的延迟定时器句柄，便于单测注入虚拟时钟零等待触发。
type TimerStopper interface{ Stop() bool }

// TurnHost 抽象宿主执行定时唤醒任务、判断会话忙碌态与通知变更所需的最小契约。
type TurnHost interface {
	IsSessionBusy(ctx context.Context, sessionID string) bool
	LaunchScheduledTask(ctx context.Context, task pluginapi.ScheduledTask) (sessionID, agentID string, err error)
	OnTasksChanged()
}

// SchedulerOptions 配置 Scheduler 的时钟、扫描周期、启动补跑延迟、新建环境捕获与实时会话态探测。
type SchedulerOptions struct {
	Clock               func() time.Time
	TickInterval        time.Duration
	StartupCatchupDelay time.Duration
	AfterFunc           func(d time.Duration, fn func()) TimerStopper
	TickCh              <-chan time.Time
	OnCheckDone         func(int)
	CaptureNewTaskEnv   func() (projectID, cwd, agentID string)
	InspectTaskSessions func(ctx context.Context, sessionIDs []string) map[string]pluginapi.ScheduledTaskSessionStatus
}

// StorePath 返回持久化定时任务文件的规范路径（<dataDir>/plugins/plume.scheduled/tasks.json）。
func StorePath(dataDir string) string {
	if dir := strings.TrimSpace(dataDir); dir != "" {
		return filepath.Join(filepath.Clean(dir), "plugins", PluginID, "tasks.json")
	}
	return ""
}

// ParseDailyTime 严格解析 24 小时制 HH:MM（00:00..23:59），返回时、分与规范化文本。
func ParseDailyTime(raw string) (hour, minute int, normalized string, err error) {
	s := strings.TrimSpace(raw)
	parsed, parseErr := time.Parse("15:04", s)
	if parseErr != nil || len(s) != 5 || parsed.Format("15:04") != s {
		return 0, 0, "", fmt.Errorf("%w: %q", ErrInvalidDailyTime, raw)
	}
	return parsed.Hour(), parsed.Minute(), s, nil
}

// ValidateTask 归一化并严格校验持久化定时任务的必填字段与调度参数。
func ValidateTask(task *pluginapi.ScheduledTask) error {
	if task == nil {
		return ErrEmptyName
	}
	for _, f := range []*string{
		&task.ID, &task.Name, &task.Prompt, &task.ProjectID, &task.CWD,
		&task.AgentID, &task.Kind, &task.DailyTime, &task.LastSessionID, &task.LastStatus, &task.LastError,
	} {
		*f = strings.TrimSpace(*f)
	}
	if task.Name == "" {
		return ErrEmptyName
	}
	if task.Prompt == "" {
		return ErrEmptyPrompt
	}
	switch task.Kind {
	case pluginapi.ScheduledTaskKindDaily:
		_, _, norm, err := ParseDailyTime(task.DailyTime)
		if err != nil {
			return err
		}
		task.DailyTime = norm
	case pluginapi.ScheduledTaskKindInterval:
		if task.IntervalMinutes < 1 {
			return fmt.Errorf("%w: %d", ErrInvalidInterval, task.IntervalMinutes)
		}
	default:
		return fmt.Errorf("%w: %q", ErrInvalidKind, task.Kind)
	}
	switch task.LastStatus {
	case pluginapi.ScheduledTaskStatusIdle, pluginapi.ScheduledTaskStatusRunning, pluginapi.ScheduledTaskStatusDone, pluginapi.ScheduledTaskStatusFailed:
	default:
		task.LastStatus = pluginapi.ScheduledTaskStatusIdle
	}
	return nil
}

// NextRunAt 计算任务在参考时刻 from 之后严格到来的下一次触发时间。
func NextRunAt(task pluginapi.ScheduledTask, from time.Time) (time.Time, bool) {
	if from.IsZero() {
		return time.Time{}, false
	}
	switch task.Kind {
	case pluginapi.ScheduledTaskKindDaily:
		hour, minute, _, err := ParseDailyTime(task.DailyTime)
		if err != nil {
			return time.Time{}, false
		}
		cand := time.Date(from.Year(), from.Month(), from.Day(), hour, minute, 0, 0, from.Location())
		if !cand.After(from) {
			cand = time.Date(from.Year(), from.Month(), from.Day()+1, hour, minute, 0, 0, from.Location())
		}
		return cand, true
	case pluginapi.ScheduledTaskKindInterval:
		if task.IntervalMinutes >= 1 {
			return from.Add(time.Duration(task.IntervalMinutes) * time.Minute), true
		}
	}
	return time.Time{}, false
}

// WasMissedSince 判断启用中的任务在当前时刻 now 是否已到达或错过触发周期。
func WasMissedSince(task pluginapi.ScheduledTask, now time.Time) bool {
	return wasMissedWithAnchor(task, 0, now)
}

// ComputeNextRunAt 返回启用任务相对当前时刻 now 的下一次计划运行时间。
func ComputeNextRunAt(task pluginapi.ScheduledTask, now time.Time) (time.Time, bool) {
	return computeNextRunWithAnchor(task, 0, now)
}

// NonNilTasks 将空切片规范化为非 nil 切片，保证 JSON 响应始终序列化为 [] 而非 null。
func NonNilTasks(tasks []pluginapi.ScheduledTask) []pluginapi.ScheduledTask {
	if tasks == nil {
		return []pluginapi.ScheduledTask{}
	}
	return tasks
}

// CountUnseenFailures 统计任务列表中存在未查看失败标记的条目数量。
func CountUnseenFailures(tasks []pluginapi.ScheduledTask) int {
	unseen := 0
	for _, t := range tasks {
		if t.UnseenFailure {
			unseen++
		}
	}
	return unseen
}

// storedTask 在持久化任务配置上附带宿主私有周期起算锚点 AnchorAt 与仅内存态的未结算执行代次 activeRunSeq。
// activeRunSeq 不落盘，重启归零，用于确保只有本进程当前调度发起且仍在运行中的那一轮能结算任务状态。
type storedTask struct {
	pluginapi.ScheduledTask
	AnchorAt     int64 `json:"anchorAt,omitempty"`
	activeRunSeq uint64
}

// launchRecord 追踪单次 triggerTask 飞行中是否已通过 RecordRunStarted 预登记本轮会话。
type launchRecord struct {
	preRecorded bool
	sessionID   string
}

func mergeSavedEntry(
	prev storedTask,
	exists bool,
	task pluginapi.ScheduledTask,
	newID func() string,
	nowMs int64,
) storedTask {
	entry := storedTask{ScheduledTask: task}
	if entry.ID != "" && exists {
		scheduleChanged := prev.Kind != entry.Kind || prev.DailyTime != entry.DailyTime || prev.IntervalMinutes != entry.IntervalMinutes
		entry.CreatedAt, entry.LastRunAt, entry.LastSessionID = prev.CreatedAt, prev.LastRunAt, prev.LastSessionID
		entry.LastStatus, entry.LastError, entry.UnseenFailure = prev.LastStatus, prev.LastError, prev.UnseenFailure
		entry.activeRunSeq = prev.activeRunSeq
		entry.AgentID = cmp.Or(entry.AgentID, prev.AgentID)
		if entry.ProjectID == "" && entry.CWD == prev.CWD {
			entry.ProjectID = prev.ProjectID
		}
		switch {
		case !entry.Enabled:
			entry.AnchorAt = 0
		case !prev.Enabled || scheduleChanged:
			// 停用转启用或修改调度周期后从当前时刻重新起算下一周期，消除展示与执行分裂。
			entry.AnchorAt = nowMs
		default:
			entry.AnchorAt = prev.AnchorAt
		}
	} else {
		if entry.ID == "" {
			entry.ID = newID()
		}
		entry.CreatedAt = cmp.Or(entry.CreatedAt, nowMs)
		if entry.Enabled {
			entry.AnchorAt = cmp.Or(entry.LastRunAt, entry.CreatedAt)
		}
	}
	entry.CreatedAt, entry.UpdatedAt, entry.NextRunAt = cmp.Or(entry.CreatedAt, nowMs), nowMs, 0
	return entry
}

func wasMissedWithAnchor(task pluginapi.ScheduledTask, anchorMs int64, now time.Time) bool {
	if !task.Enabled || now.IsZero() {
		return false
	}
	anchor, ok := taskAnchor(task, anchorMs, now.Location())
	if !ok {
		return false
	}
	due, ok := NextRunAt(task, anchor)
	return ok && !now.Before(due)
}

func computeNextRunWithAnchor(task pluginapi.ScheduledTask, anchorMs int64, now time.Time) (time.Time, bool) {
	if !task.Enabled || now.IsZero() {
		return time.Time{}, false
	}
	if anchor, ok := taskAnchor(task, anchorMs, now.Location()); ok {
		if due, ok := NextRunAt(task, anchor); ok && due.After(now) {
			return due, true
		}
	}
	return NextRunAt(task, now)
}

func taskAnchor(task pluginapi.ScheduledTask, anchorMs int64, loc *time.Location) (time.Time, bool) {
	ts := anchorMs
	if ts <= 0 {
		ts = cmp.Or(task.LastRunAt, task.CreatedAt)
	}
	if ts <= 0 {
		return time.Time{}, false
	}
	if loc == nil {
		loc = time.Local
	}
	return time.UnixMilli(ts).In(loc), true
}

func withNextRunAt(entry storedTask, now time.Time) pluginapi.ScheduledTask {
	task := entry.ScheduledTask
	task.NextRunAt = 0
	if next, ok := computeNextRunWithAnchor(task, entry.AnchorAt, now); ok {
		task.NextRunAt = next.UnixMilli()
	}
	return task
}

func applyRunStart(e *storedTask, sid, aid string, ts int64, keepPreRecorded bool, runSeq uint64) bool {
	// 因为宿主已在启动 Turn 前预登记本轮会话，所以保留分支只补齐新增 AgentID，
	// 严禁把快失败已结算的状态覆写回 running 或重新激活 activeRunSeq。
	if keepPreRecorded {
		if aid != "" && e.AgentID != aid {
			e.AgentID = aid
			return true
		}
		return false
	}
	e.LastRunAt = ts
	e.AnchorAt = ts
	e.LastSessionID = sid
	e.LastStatus = pluginapi.ScheduledTaskStatusRunning
	e.LastError = ""
	e.activeRunSeq = runSeq
	e.AgentID = cmp.Or(aid, e.AgentID)
	return true
}

func applyTurnFinish(e *storedTask, sid string, failed bool, errMsg string) bool {
	// 仅允许当前调度绑定且仍在运行中的未结算代次完成单次结算，
	// 拦截同会话普通追问、重复通知、旧轮迟到结果与重启残留 running 态。
	if e.LastSessionID != sid || e.activeRunSeq == 0 || e.LastStatus != pluginapi.ScheduledTaskStatusRunning {
		return false
	}
	e.activeRunSeq = 0
	e.LastStatus = pluginapi.ScheduledTaskStatusDone
	e.LastError = ""
	e.UnseenFailure = failed
	if failed {
		e.LastStatus = pluginapi.ScheduledTaskStatusFailed
		e.LastError = strings.TrimSpace(errMsg)
	}
	return true
}

func applySessionDelete(e *storedTask, sid string) bool {
	if e.LastSessionID != sid {
		return false
	}
	e.LastSessionID = ""
	e.activeRunSeq = 0
	if e.LastStatus == pluginapi.ScheduledTaskStatusRunning {
		e.LastStatus = pluginapi.ScheduledTaskStatusIdle
	}
	return true
}
