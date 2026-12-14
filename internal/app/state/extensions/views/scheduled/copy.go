// copy.go 逐项对齐 c9e681b7 原生定时任务页的双语文案字典、响应式语言读取器、时间格式化与调度校验计算。
package scheduled

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const (
	defaultDailyTime       = "09:00"
	defaultIntervalMinutes = 60
	maxIntervalMinutes     = 60 * 24
	maxTaskNameRunes       = 120
)

type pageCopy struct {
	Title               string
	Intro               string
	NewBtn              string
	NewTaskName         string
	SamplePrompt        string
	Empty               string
	EmptyHint           string
	Paused              string
	RunNow              string
	DeleteDetail        string
	DeleteBtn           string
	CancelBtn           string
	PromptLabel         string
	Daily               string
	Every               string
	DailyTime           string
	IntervalMinutes     string
	Minutes             string
	NoWorkspace         string
	Never               string
	OpenLast            string
	Running             string
	Waiting             string
	NameAriaLabel       string
	EnabledAriaLabel    string
	ErrNameRequired     string
	ErrPromptRequired   string
	ErrDailyTime        string
	ErrInterval         string
	ErrSessionMissing   string
	ErrBridgeMissing    string
	ErrGestureMissing   string
	DismissErrorLabel   string
	ToastAlreadyRunning string
	ToastRunFailed      string
	English             bool
}

var zhCopy = pageCopy{
	Title:               "定时任务",
	Intro:               "定时自动发起新会话执行提示词。",
	NewBtn:              "新建",
	NewTaskName:         "新任务",
	SamplePrompt:        "检查一下未提交的改动，指出其中的问题。",
	Empty:               "还没有安排任务。",
	EmptyHint:           "常见用途：每天早上审一遍未提交改动、每小时跑一次测试并报告失败。",
	Paused:              "已停用",
	RunNow:              "立即运行一次",
	DeleteDetail:        "这条定时任务不会再运行，它的提示和时间设置一起删掉。已经跑出来的会话留着。",
	DeleteBtn:           "删除",
	CancelBtn:           "取消",
	PromptLabel:         "提示",
	Daily:               "每天",
	Every:               "每隔",
	DailyTime:           "每天运行时间",
	IntervalMinutes:     "间隔分钟数",
	Minutes:             "分钟",
	NoWorkspace:         "（未设置工作区）",
	Never:               "从未",
	OpenLast:            "打开上次会话",
	Running:             "正在执行",
	Waiting:             "等待你处理",
	NameAriaLabel:       "任务名称",
	EnabledAriaLabel:    "启用定时任务",
	ErrNameRequired:     "请填写任务名称。",
	ErrPromptRequired:   "请填写任务提示词。",
	ErrDailyTime:        "每日运行时间必须为 24 小时制 HH:MM（00:00–23:59）。",
	ErrInterval:         "间隔分钟数必须为 1 至 1440 的整数。",
	ErrSessionMissing:   "该执行会话已不存在或已被删除，无法跳转。",
	ErrBridgeMissing:    "定时任务插件通道未就绪，请稍后重试。",
	ErrGestureMissing:   "缺少有效用户交互凭据，无法打开执行会话。",
	DismissErrorLabel:   "关闭错误提示",
	ToastAlreadyRunning: "上次触发的会话仍在运行，已跳过重叠执行。",
	ToastRunFailed:      "定时任务启动失败：",
	English:             false,
}

var enCopy = pageCopy{
	Title:               "Scheduled",
	Intro:               "Start a conversation on a schedule and run a prompt in it.",
	NewBtn:              "New",
	NewTaskName:         "New task",
	SamplePrompt:        "Look over the uncommitted changes and tell me what is wrong with them.",
	Empty:               "Nothing scheduled yet.",
	EmptyHint:           "Common uses: review the uncommitted changes each morning, or run the tests hourly and report what failed.",
	Paused:              "Paused",
	RunNow:              "Run it now",
	DeleteDetail:        "It will not run again, and its prompt and timing go with it. The conversations it already produced stay.",
	DeleteBtn:           "Delete",
	CancelBtn:           "Cancel",
	PromptLabel:         "Prompt",
	Daily:               "Daily",
	Every:               "Every",
	DailyTime:           "Time of day",
	IntervalMinutes:     "Interval in minutes",
	Minutes:             "minutes",
	NoWorkspace:         "(no workspace set)",
	Never:               "Never",
	OpenLast:            "Open the last conversation",
	Running:             "Working",
	Waiting:             "Waiting on you",
	NameAriaLabel:       "Task name",
	EnabledAriaLabel:    "Enable scheduled task",
	ErrNameRequired:     "Task name is required.",
	ErrPromptRequired:   "Task prompt is required.",
	ErrDailyTime:        "Time of day must be 24-hour HH:MM (00:00–23:59).",
	ErrInterval:         "Interval minutes must be an integer between 1 and 1440.",
	ErrSessionMissing:   "The run session no longer exists and cannot be opened.",
	ErrBridgeMissing:    "Scheduled tasks bridge is unavailable.",
	ErrGestureMissing:   "A valid user gesture is required to open the session.",
	DismissErrorLabel:   "Dismiss error",
	ToastAlreadyRunning: "Previous run is still active; overlapping execution skipped.",
	ToastRunFailed:      "Failed to start scheduled task: ",
	English:             true,
}

func isEnglishLocale(tag string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(tag)), "en")
}

// makeCopyReader 返回零重建响应式语言读取器；严禁在视图构建体同步调用返回闭包，仅在文本闭包、Memo 或 Watch 中读取。
func makeCopyReader(c *ui.Context, backendLocale *ui.Signal[string]) func() pageCopy {
	return func() pageCopy {
		if c != nil {
			if loc := strings.TrimSpace(c.Locale()); loc != "" {
				if isEnglishLocale(loc) {
					return enCopy
				}
				return zhCopy
			}
		}
		if backendLocale != nil && isEnglishLocale(backendLocale.Get()) {
			return enCopy
		}
		return zhCopy
	}
}

func (cp pageCopy) deleteOne(name string) string {
	if cp.English {
		return fmt.Sprintf("Delete the scheduled task “%s”", name)
	}
	return fmt.Sprintf("删除定时任务「%s」", name)
}

func (cp pageCopy) deleteConfirm(name string) string {
	if cp.English {
		return fmt.Sprintf("Delete “%s”?", name)
	}
	return fmt.Sprintf("删除「%s」？", name)
}

func (cp pageCopy) hoursAria() string {
	if cp.English {
		return fmt.Sprintf("%s: hours", cp.DailyTime)
	}
	return fmt.Sprintf("%s：小时", cp.DailyTime)
}

func (cp pageCopy) minutesAria() string {
	if cp.English {
		return fmt.Sprintf("%s: minutes", cp.DailyTime)
	}
	return fmt.Sprintf("%s：分钟", cp.DailyTime)
}

func (cp pageCopy) lastRunText(when string) string {
	if cp.English {
		return fmt.Sprintf("Last run: %s", when)
	}
	return fmt.Sprintf("上次运行：%s", when)
}

func (cp pageCopy) nextRunText(when string) string {
	if cp.English {
		return fmt.Sprintf("Next run: %s", when)
	}
	return fmt.Sprintf("下次运行：%s", when)
}

func (cp pageCopy) failedBecause(reason string) string {
	if cp.English {
		return fmt.Sprintf("Failed: %s", reason)
	}
	return fmt.Sprintf("失败：%s", reason)
}

func formatLocaleTime(ts time.Time, cp pageCopy) string {
	if ts.IsZero() {
		return ""
	}
	if cp.English {
		return ts.Format("1/2/2006, 3:04:05 PM")
	}
	return ts.Format("2006/1/2 15:04:05")
}

func formatTimestampLocale(ms int64, now time.Time, cp pageCopy) string {
	if ms <= 0 {
		return cp.Never
	}
	loc := now.Location()
	if loc == nil {
		loc = time.Local
	}
	return formatLocaleTime(time.UnixMilli(ms).In(loc), cp)
}

func describeNextRun(task pluginapi.ScheduledTask, now time.Time, cp pageCopy) (string, bool) {
	if !task.Enabled {
		return cp.Paused, true
	}
	loc := now.Location()
	if loc == nil {
		loc = time.Local
	}
	if task.NextRunAt > 0 {
		return formatLocaleTime(time.UnixMilli(task.NextRunAt).In(loc), cp), true
	}
	next, ok := computeNextRunAt(task, now)
	if !ok || next.IsZero() {
		return "", false
	}
	return formatLocaleTime(next.In(loc), cp), true
}

// parseDailyTime 严格校验 24 小时制 HH:MM（00:00..23:59），返回小时、分钟与规范化文本。
func parseDailyTime(raw string) (hour, minute int, normalized string, ok bool) {
	s := strings.TrimSpace(raw)
	if len(s) != 5 || s[2] != ':' {
		return 0, 0, "", false
	}
	for _, idx := range []int{0, 1, 3, 4} {
		if s[idx] < '0' || s[idx] > '9' {
			return 0, 0, "", false
		}
	}
	h, err := strconv.Atoi(s[:2])
	if err != nil || h < 0 || h > 23 {
		return 0, 0, "", false
	}
	m, err := strconv.Atoi(s[3:])
	if err != nil || m < 0 || m > 59 {
		return 0, 0, "", false
	}
	return h, m, fmt.Sprintf("%02d:%02d", h, m), true
}

func splitDailyTime(raw string) (hour, minute string) {
	h, m, _, ok := parseDailyTime(raw)
	if !ok {
		return "00", "00"
	}
	return fmt.Sprintf("%02d", h), fmt.Sprintf("%02d", m)
}

func computeNextRunAt(task pluginapi.ScheduledTask, from time.Time) (time.Time, bool) {
	if from.IsZero() {
		return time.Time{}, false
	}
	switch task.Kind {
	case pluginapi.ScheduledTaskKindDaily:
		h, m, _, ok := parseDailyTime(task.DailyTime)
		if !ok {
			return time.Time{}, false
		}
		loc := from.Location()
		cand := time.Date(from.Year(), from.Month(), from.Day(), h, m, 0, 0, loc)
		if !cand.After(from) {
			cand = time.Date(from.Year(), from.Month(), from.Day()+1, h, m, 0, 0, loc)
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

func clampIntervalMinutes(mins int) int {
	if mins < 1 {
		return defaultIntervalMinutes
	}
	if mins > maxIntervalMinutes {
		return maxIntervalMinutes
	}
	return mins
}

// validateTaskFields 执行四项客户端提交前校验（名称、提示词、每日时刻、间隔分钟）。
func validateTaskFields(name, prompt, kind, dailyTime string, intervalMinutes int, cp pageCopy) string {
	if strings.TrimSpace(name) == "" {
		return cp.ErrNameRequired
	}
	if strings.TrimSpace(prompt) == "" {
		return cp.ErrPromptRequired
	}
	switch kind {
	case pluginapi.ScheduledTaskKindDaily:
		if _, _, _, ok := parseDailyTime(dailyTime); !ok {
			return cp.ErrDailyTime
		}
	case pluginapi.ScheduledTaskKindInterval:
		if intervalMinutes < 1 || intervalMinutes > maxIntervalMinutes {
			return cp.ErrInterval
		}
	default:
		return cp.ErrDailyTime
	}
	return ""
}
