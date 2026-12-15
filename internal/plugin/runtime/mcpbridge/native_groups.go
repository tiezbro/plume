// native_groups.go 定义与 pkg/pluginapi 严格对齐的 8 组原生工具映射表及差集分组判定辅助。
package mcpbridge

import (
	"slices"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// 8 组与 pkg/pluginapi 白名单严格一致的外部引擎原生工具组名常量。
const (
	GroupFS          = "fs"
	GroupShell       = "shell"
	GroupSearch      = "search"
	GroupMonitor     = "monitor"
	GroupSubagents   = "subagents"
	GroupWeb         = "web"
	GroupInteraction = "interaction"
	GroupSchedule    = "schedule"
)

var canonicalNativeToolGroups = []string{
	GroupFS,
	GroupShell,
	GroupSearch,
	GroupMonitor,
	GroupSubagents,
	GroupWeb,
	GroupInteraction,
	GroupSchedule,
}

// AllNativeToolGroups 按协议固定顺序返回 8 组原生工具白名单副本。
func AllNativeToolGroups() []string {
	return slices.Clone(canonicalNativeToolGroups)
}

// 仅官方插件的指定工具复用裸名路由，第三方同名工具仍按完整规范名处理。
func orchestrationName(name string) string {
	switch name {
	case "plume.subagents/task", "plume.subagents/stop_subagent", "plume.subagents/yield", "plume.spawn-session/spawn_session":
		_, local, _ := strings.Cut(name, "/")
		return local
	default:
		return name
	}
}

// ToolGroup 返回工具名归属的 8 组原生工具组名（忽略首尾空白与大小写）；
// 不属于这 8 组的宿主/插件/外部 MCP 工具返回 ("", false)。
func ToolGroup(toolName string) (string, bool) {
	name := strings.ToLower(strings.TrimSpace(toolName))
	switch orchestrationName(name) {
	case "read", "write", "edit", "ls":
		return GroupFS, true
	case "bash", "bash_output":
		return GroupShell, true
	case "glob", "grep":
		return GroupSearch, true
	case "monitor":
		return GroupMonitor, true
	case "task", "stop_subagent", "yield":
		return GroupSubagents, true
	case "web_search", "web_fetch":
		return GroupWeb, true
	case "ask_user", "todo_write":
		return GroupInteraction, true
	case "schedule_wakeup":
		return GroupSchedule, true
	default:
		if strings.HasPrefix(name, "cron_") {
			return GroupSchedule, true
		}
		return "", false
	}
}

// ExcludedGroupsSet 将外部引擎声明的 NativeTools 规范化为待排除的工具组集合。
// nil 与空切片统一表示未声明任何原生工具，返回空集合以通过 MCP 桥补齐全部 8 组。
func ExcludedGroupsSet(nativeTools []string) map[string]bool {
	out := make(map[string]bool, len(nativeTools))
	for _, raw := range nativeTools {
		g := strings.ToLower(strings.TrimSpace(raw))
		if g != "" && pluginapi.ValidEngineNativeToolGroup(g) {
			out[g] = true
		}
	}
	return out
}

func cloneNativeToolsSlice(src []string) []string {
	if src == nil {
		return nil
	}
	if len(src) == 0 {
		return []string{}
	}
	return slices.Clone(src)
}
