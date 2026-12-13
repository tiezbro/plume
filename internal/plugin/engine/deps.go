// deps.go 定义外部执行引擎在 L1 零 GUI 层所需的纯后端依赖聚合 Deps、任务账本窄接口 TaskEventSink、
// 模型规格 ModelSpec、原生子智能体流式载荷 SubagentEvent，以及 MCP 工具名归一化与动态工具路由提示词纯函数。
package engine

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/agent/delivery"
	"plume/internal/core/session"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/core/workspace/scratch"
)

// TaskEventSink 定义外部执行引擎向宿主统一任务中心直写原生子任务流式事件与回合收敛的窄接口契约。
type TaskEventSink interface {
	ApplyEngineEvent(ev delivery.EngineTaskEvent) (delivery.TaskRecord, bool)
	FinishEngineTurn(parentID, turnID string, aborted bool) int
}

var _ TaskEventSink = (*delivery.TaskLedger)(nil)

// SubagentEvent 是外部执行引擎发出的原生子智能体流式观测载荷（纯值类型，可跨协程安全传递）。
type SubagentEvent struct {
	SessionID  string
	TurnID     string
	Kind       string
	ToolCallID string
	ToolInput  json.RawMessage
	ToolOutput string
	IsError    bool
}

// ModelSpec 描述执行引擎运行所需的纯后端模型标识、模型目录模式、能力矩阵与原生工具组声明。
type ModelSpec struct {
	ID           string
	ProviderID   string
	ModelID      string
	API          string
	BaseURL      string
	AgentID      string
	PluginID     string
	ModelMode    pluginapi.EngineModelMode
	Capabilities pluginapi.EngineCapabilities
	NativeTools  []string
}

// EngineMeta 将 ModelSpec 转换为 pkg/pluginapi 纯值元数据，复用统一引擎能力与绑定判定逻辑。
func (m ModelSpec) EngineMeta() pluginapi.EngineModelMeta {
	return pluginapi.EngineModelMeta{
		ID:           m.ID,
		ProviderID:   m.ProviderID,
		ModelID:      m.ModelID,
		API:          m.API,
		BaseURL:      m.BaseURL,
		AgentID:      m.AgentID,
		PluginID:     m.PluginID,
		ModelMode:    m.ModelMode,
		Capabilities: m.Capabilities,
		NativeTools:  m.NativeTools,
	}
}

// Deps 汇集外部执行引擎在 L1 零 GUI 层运行所需的纯后端存储、工作区底座与子智能体观测回调，
// 严禁持有桌面应用层状态对象或 GUI 运行时句柄。
type Deps struct {
	Store       *session.Store
	FileChanges *filechanges.Manager
	ScratchMgr  *scratch.Manager
	DataDir     string

	SessionAttachmentMediaNamespace string
	TaskSink                        TaskEventSink
	OnSubagentEvent                 func(SubagentEvent)
	OnFinishSubagents               func(sessionID, turnID string, aborted bool)
}

// NormalizePlumeMCPToolName 将 Plume 本地 MCP 桥接暴露的工具名前缀（mcp__plume__ / mcp__plume_direct__）
// 归一化为宿主原始工具名，以便对话流工具卡片与摘要格式化器无缝匹配。
func NormalizePlumeMCPToolName(name string) (string, bool) {
	trimmed := strings.TrimSpace(name)
	for _, prefix := range []string{"mcp__plume_direct__", "mcp__plume-direct__", "mcp__plume__"} {
		if strings.HasPrefix(trimmed, prefix) {
			if bare := strings.TrimSpace(strings.TrimPrefix(trimmed, prefix)); bare != "" {
				return bare, true
			}
		}
	}
	return trimmed, false
}

// ExternalEngineToolsPrompt 严格依据经差集过滤后实际暴露的宿主工具列表生成简洁路由指引，
// 不硬编码假设外部引擎必然具备或缺少任何原生工具组。
func ExternalEngineToolsPrompt(exposedTools []string) string {
	have := make(map[string]bool, len(exposedTools))
	names := make([]string, 0, len(exposedTools))
	for _, raw := range exposedTools {
		n := strings.TrimSpace(raw)
		if n == "" || have[n] {
			continue
		}
		have[n] = true
		names = append(names, n)
	}
	if len(names) == 0 {
		return ""
	}
	slices.Sort(names)

	lines := []string{
		"<plume_orchestration_routing>",
		"Plume host tools exposed over MCP for this session:",
	}
	handled := map[string]bool{}
	if have["task"] {
		line := "- Use Plume's `task` tool when delegating to Plume roles (such as `@explore`, `@review`, `@verify`, `@plan`, or custom `.plume/agents/` roles)."
		handled["task"] = true
		if have["stop_subagent"] {
			line += " Use `stop_subagent` to cancel a running Plume sub-agent."
			handled["stop_subagent"] = true
		}
		lines = append(lines, line)
	} else if have["stop_subagent"] {
		lines = append(lines, "- Use Plume's `stop_subagent` tool to cancel a running Plume sub-agent.")
		handled["stop_subagent"] = true
	}
	if have["yield"] {
		lines = append(lines, "- Use Plume's `yield` tool to return structured sub-agent output to the parent session.")
		handled["yield"] = true
	}
	if have["spawn_session"] {
		lines = append(lines, "- Use Plume's `spawn_session` tool to open an independent sibling Plume session or git worktree.")
		handled["spawn_session"] = true
	}
	if have["submit_plan"] {
		lines = append(lines, "- Use Plume's `submit_plan` tool to submit a structured implementation plan for user approval.")
		handled["submit_plan"] = true
	}
	var others []string
	for _, n := range names {
		if !handled[n] {
			others = append(others, n)
		}
	}
	if len(others) > 0 {
		lines = append(lines, "- Additional host tools: "+strings.Join(others, ", ")+".")
	}
	lines = append(lines, "</plume_orchestration_routing>")
	return strings.Join(lines, "\n")
}
