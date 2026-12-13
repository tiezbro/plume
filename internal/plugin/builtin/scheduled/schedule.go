// schedule.go 定义定时任务插件保留常量、校验错误，以及面向 pluginapi.ScheduledTask 的纯标准库时间解析与调度计算函数。
package scheduled

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const (
	// PluginID 是定时任务内置插件的默认保留标识。
	PluginID = "plume.scheduled"
	// DefaultVersion 是未显式指定发行版本时的默认插件版本号。
	DefaultVersion = "1.0.0"
	// RailPageID 是定时任务在左侧活动栏注册的独立页面槽位标识。
	RailPageID = "scheduled"
	// PageSlotEntry 是嵌入只读静态资源中的定时任务管理页 HTML 入口路径。
	PageSlotEntry = "ui/index.html"
	// SettingsSlotID 是定时任务在「设置 › 插件」声明的原生设置槽位标识。
	SettingsSlotID = "settings"
	// AlertSlotID 是定时任务在输入框上方声明的状态提醒原生轻槽位标识。
	AlertSlotID = "alert"

	// DefaultDailyTime 是新建每日定时任务时的默认 24 小时制时刻。
	DefaultDailyTime = "09:00"
	// DefaultIntervalMinutes 是新建间隔定时任务时的默认间隔分钟数。
	DefaultIntervalMinutes = 60
	// MaxIntervalMinutes 是界面表单允许的最大间隔分钟数（24 小时）。
	MaxIntervalMinutes = 60 * 24

	// pageOrder 是定时任务在左侧活动栏与原生槽位中的默认排序权重。
	pageOrder = 30
)

var (
	// ErrEmptyName 表示任务名称为空。
	ErrEmptyName = errors.New("scheduled: task name is required")
	// ErrEmptyPrompt 表示任务提示词为空。
	ErrEmptyPrompt = errors.New("scheduled: task prompt is required")
	// ErrInvalidKind 表示调度类型既不是 daily 也不是 interval。
	ErrInvalidKind = errors.New("scheduled: invalid schedule kind")
	// ErrInvalidDailyTime 表示每日时刻未满足合法的 24 小时制 HH:MM（00:00..23:59）。
	ErrInvalidDailyTime = errors.New("scheduled: daily time must be HH:MM (00:00..23:59)")
	// ErrInvalidInterval 表示间隔分钟数小于 1。
	ErrInvalidInterval = errors.New("scheduled: interval minutes must be >= 1")
	// ErrTaskNotFound 表示目标任务 ID 不存在或为空。
	ErrTaskNotFound = errors.New("scheduled: task not found")
)

// ParseDailyTime 严格解析 24 小时制 HH:MM（00:00..23:59），返回小时、分钟与规范化文本。
func ParseDailyTime(raw string) (hour, minute int, normalized string, err error) {
	s := strings.TrimSpace(raw)
	if len(s) != 5 || s[2] != ':' {
		return 0, 0, "", fmt.Errorf("%w: %q", ErrInvalidDailyTime, raw)
	}
	for _, idx := range []int{0, 1, 3, 4} {
		if s[idx] < '0' || s[idx] > '9' {
			return 0, 0, "", fmt.Errorf("%w: %q", ErrInvalidDailyTime, raw)
		}
	}
	h, err := strconv.Atoi(s[:2])
	if err != nil || h < 0 || h > 23 {
		return 0, 0, "", fmt.Errorf("%w: %q", ErrInvalidDailyTime, raw)
	}
	m, err := strconv.Atoi(s[3:])
	if err != nil || m < 0 || m > 59 {
		return 0, 0, "", fmt.Errorf("%w: %q", ErrInvalidDailyTime, raw)
	}
	return h, m, fmt.Sprintf("%02d:%02d", h, m), nil
}

// ValidateScheduledTask 归一化并严格校验定时任务的必填字段与调度周期参数。
func ValidateScheduledTask(task *pluginapi.ScheduledTask) error {
	if task == nil {
		return ErrEmptyName
	}
	task.ID = strings.TrimSpace(task.ID)
	task.Name = strings.TrimSpace(task.Name)
	task.Prompt = strings.TrimSpace(task.Prompt)
	task.ProjectID = strings.TrimSpace(task.ProjectID)
	task.CWD = strings.TrimSpace(task.CWD)
	task.AgentID = strings.TrimSpace(task.AgentID)
	task.Kind = strings.TrimSpace(task.Kind)
	task.DailyTime = strings.TrimSpace(task.DailyTime)
	task.LastSessionID = strings.TrimSpace(task.LastSessionID)
	task.LastStatus = strings.TrimSpace(task.LastStatus)
	task.LastError = strings.TrimSpace(task.LastError)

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
	if !isValidTaskStatus(task.LastStatus) {
		task.LastStatus = pluginapi.ScheduledTaskStatusIdle
	}
	return nil
}

func isValidTaskStatus(st string) bool {
	switch st {
	case pluginapi.ScheduledTaskStatusIdle,
		pluginapi.ScheduledTaskStatusRunning,
		pluginapi.ScheduledTaskStatusDone,
		pluginapi.ScheduledTaskStatusFailed:
		return true
	default:
		return false
	}
}

// NextRunAt 计算任务在参考时刻 from 之后严格到来的下一次触发时间（沿用 from 的时区）。
// 当参考时刻为零值或任务调度配置非法时返回零值时间与 false。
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
		loc := from.Location()
		cand := time.Date(from.Year(), from.Month(), from.Day(), hour, minute, 0, 0, loc)
		if !cand.After(from) {
			cand = time.Date(from.Year(), from.Month(), from.Day()+1, hour, minute, 0, 0, loc)
		}
		return cand, true
	case pluginapi.ScheduledTaskKindInterval:
		if task.IntervalMinutes < 1 {
			return time.Time{}, false
		}
		return from.Add(time.Duration(task.IntervalMinutes) * time.Minute), true
	default:
		return time.Time{}, false
	}
}

// WasMissedSince 判断启用中的任务在当前时刻 now 是否已到达或错过了应触发周期。
// 基准时刻优先取 LastRunAt（从未运行时取 CreatedAt）；停用或缺少基准时刻的任务始终返回 false。
func WasMissedSince(task pluginapi.ScheduledTask, now time.Time) bool {
	if !task.Enabled || now.IsZero() {
		return false
	}
	anchor, ok := taskScheduleAnchor(task, now.Location())
	if !ok {
		return false
	}
	due, ok := NextRunAt(task, anchor)
	if !ok {
		return false
	}
	return !now.Before(due)
}

// ScheduledNextRunAt 返回启用任务相对当前时刻 now 的下一次计划运行时间，供管理页与提醒条展示。
func ScheduledNextRunAt(task pluginapi.ScheduledTask, now time.Time) (time.Time, bool) {
	if !task.Enabled || now.IsZero() {
		return time.Time{}, false
	}
	if anchor, ok := taskScheduleAnchor(task, now.Location()); ok {
		if due, ok := NextRunAt(task, anchor); ok && due.After(now) {
			return due, true
		}
	}
	return NextRunAt(task, now)
}

func taskScheduleAnchor(task pluginapi.ScheduledTask, loc *time.Location) (time.Time, bool) {
	if loc == nil {
		loc = time.Local
	}
	if task.LastRunAt > 0 {
		return time.UnixMilli(task.LastRunAt).In(loc), true
	}
	if task.CreatedAt > 0 {
		return time.UnixMilli(task.CreatedAt).In(loc), true
	}
	return time.Time{}, false
}

// sortUnseenFailures 提取全部存在未查看失败的任务，并按最近运行时间倒序、ID 升序稳定排序。
func sortUnseenFailures(tasks []pluginapi.ScheduledTask) []pluginapi.ScheduledTask {
	var out []pluginapi.ScheduledTask
	for _, t := range tasks {
		if t.UnseenFailure {
			out = append(out, t)
		}
	}
	slices.SortStableFunc(out, func(a, b pluginapi.ScheduledTask) int {
		if c := cmp.Compare(b.LastRunAt, a.LastRunAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}

// enrichTasksNextRun 为列表中缺失 NextRunAt 的启用任务按参考时刻补齐下一次计划运行时间戳（毫秒）。
func enrichTasksNextRun(tasks []pluginapi.ScheduledTask, now time.Time) []pluginapi.ScheduledTask {
	out := make([]pluginapi.ScheduledTask, len(tasks))
	for i, item := range tasks {
		if item.Enabled && item.NextRunAt <= 0 {
			if next, ok := ScheduledNextRunAt(item, now); ok {
				item.NextRunAt = next.UnixMilli()
			}
		} else if !item.Enabled {
			item.NextRunAt = 0
		}
		out[i] = item
	}
	return out
}
