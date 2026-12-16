// schedule.go 定义定时任务插件保留常量、未查看失败排序与任务快照查找辅助。
// 定时计划校验、下次执行时间计算与到期补跑由宿主常驻调度器统一裁决，插件不重复推算。
package scheduled

import (
	"cmp"
	"slices"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const (
	// PluginID 是定时任务内置插件的默认保留标识。
	PluginID = "plume.scheduled"
	// DefaultVersion 是未显式指定发行版本时的默认插件版本号。
	DefaultVersion = "1.0.0"
	// RailPageID 是定时任务在左侧活动栏注册的独立页面槽位标识。
	RailPageID = "scheduled"
	// SettingsSlotID 是定时任务在「设置 › 插件」声明的原生设置槽位标识。
	SettingsSlotID = "settings"
	// AlertSlotID 是定时任务在输入框上方声明的状态提醒原生轻槽位标识。
	AlertSlotID = "alert"

	// pageOrder 是定时任务在左侧活动栏与原生槽位中的默认排序权重。
	pageOrder = 30
)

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

// pickSyncedTask 在最新宿主列表中对齐返回的单条任务快照，保证单次响应中的 task 与 tasks 完全一致。
func pickSyncedTask(tasks []pluginapi.ScheduledTask, fallback pluginapi.ScheduledTask) pluginapi.ScheduledTask {
	if fallback.ID == "" {
		return fallback
	}
	for _, item := range tasks {
		if item.ID == fallback.ID {
			return item
		}
	}
	return fallback
}
