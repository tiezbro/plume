// engine_subagents.go 提供面向外部执行引擎的 Plume MCP 工具名归一化、动态协作工具提示词、
// AgentRegistry 显示元数据查询与原生子智能体观测转发。
package builtin

import (
	"cmp"
	"encoding/json"
	"strings"

	collabsubagents "plume/internal/app/shell/builtin/collab/subagents"
	"plume/internal/app/state"
	subnative "plume/internal/plugin/builtin/collab/subagents/native"
	pluginengine "plume/internal/plugin/engine"
	"plume/internal/plugin/runtime/extproviders"
)

// EngineSubagentEvent 是外部执行引擎发出的原生子智能体流式观测载荷（纯值类型，可跨协程传递）。
type EngineSubagentEvent struct {
	SessionID  string
	TurnID     string
	Kind       string
	ToolCallID string
	ToolInput  json.RawMessage
	ToolOutput string
	IsError    bool
}

// EngineDisplayMeta 描述从 AgentRegistry 动态查询到的外部引擎展示名称与图标标识。
type EngineDisplayMeta struct {
	AgentID     string
	PluginID    string
	EngineID    string
	DisplayName string
	Icon        string
}

// LookupEngineDisplayMeta 从 AgentRegistry 动态按 AgentID > EngineID > PluginID 查询引擎的 DisplayName 与 Icon，
// 不依赖任何硬编码品牌名映射。
func LookupEngineDisplayMeta(reg *extproviders.AgentRegistry, provider string) (EngineDisplayMeta, bool) {
	key := strings.TrimSpace(provider)
	if reg == nil || key == "" {
		return EngineDisplayMeta{}, false
	}
	if info, ok := reg.FindAgent(key); ok {
		return agentInfoToDisplayMeta(info), true
	}
	agents := reg.ListAgents()
	for _, info := range agents {
		if strings.EqualFold(strings.TrimSpace(info.ID), key) {
			return agentInfoToDisplayMeta(info), true
		}
	}
	for _, info := range agents {
		if strings.EqualFold(strings.TrimSpace(info.EngineID), key) {
			return agentInfoToDisplayMeta(info), true
		}
	}
	for _, info := range agents {
		if strings.EqualFold(strings.TrimSpace(info.PluginID), key) {
			return agentInfoToDisplayMeta(info), true
		}
	}
	return EngineDisplayMeta{}, false
}

// ListEngineDisplayMetas 返回 AgentRegistry 中全部已注册引擎的展示元数据快照，供界面动态解析名称与图标。
func ListEngineDisplayMetas(reg *extproviders.AgentRegistry) []EngineDisplayMeta {
	if reg == nil {
		return nil
	}
	agents := reg.ListAgents()
	out := make([]EngineDisplayMeta, 0, len(agents))
	for _, info := range agents {
		out = append(out, agentInfoToDisplayMeta(info))
	}
	return out
}

func agentInfoToDisplayMeta(info extproviders.AgentInfo) EngineDisplayMeta {
	return EngineDisplayMeta{
		AgentID:     strings.TrimSpace(info.ID),
		PluginID:    strings.TrimSpace(info.PluginID),
		EngineID:    strings.TrimSpace(info.EngineID),
		DisplayName: cmp.Or(strings.TrimSpace(info.DisplayName), strings.TrimSpace(info.EngineID), strings.TrimSpace(info.ID)),
		Icon:        strings.TrimSpace(info.Icon),
	}
}

// BindNativeSubagentMetaResolver 将子智能体 nativeview 展示元数据解析器绑定到动态 AgentRegistry，
// 使运行时原生子智能体卡片始终按 AgentRegistry 动态解析显示名与图标（传 nil 时复位为通用回退）。
func BindNativeSubagentMetaResolver(regFn func() *extproviders.AgentRegistry) {
	if regFn == nil {
		collabsubagents.SetEngineMetaResolver(nil)
		return
	}
	collabsubagents.SetEngineMetaResolver(func(provider string) (string, string, string, string, string, bool) {
		meta, ok := LookupEngineDisplayMeta(regFn(), provider)
		return meta.AgentID, meta.PluginID, meta.EngineID, meta.DisplayName, meta.Icon, ok
	})
}

// NormalizePlumeMCPToolName 将 Plume 本地 MCP 桥接暴露的工具名前缀（mcp__plume__ / mcp__plume_direct__）
// 归一化为宿主原始工具名，以便对话流工具卡片与摘要格式化器无缝匹配。
func NormalizePlumeMCPToolName(name string) (string, bool) {
	return pluginengine.NormalizePlumeMCPToolName(name)
}

// ExternalEngineToolsPrompt 严格依据经差集过滤后实际暴露的宿主工具列表生成简洁路由指引，
// 不硬编码假设外部引擎必然具备或缺少任何原生工具组。
func ExternalEngineToolsPrompt(exposedTools []string) string {
	return pluginengine.ExternalEngineToolsPrompt(exposedTools)
}

// ReportEngineSubagentEvent 线程安全地将外部引擎原生 subagent 事件投影写入已启用的 plume.subagents 插件。
func ReportEngineSubagentEvent(rt *state.Runtime, ev EngineSubagentEvent) {
	sp, ok := enabledSubagentsPlugin(rt)
	if !ok {
		return
	}
	subnative.ApplyEvent(sp.Registry(), subnative.Event{
		ParentID:   ev.SessionID,
		TurnID:     ev.TurnID,
		Kind:       ev.Kind,
		ToolCallID: ev.ToolCallID,
		ToolInput:  ev.ToolInput,
		ToolOutput: ev.ToolOutput,
		IsError:    ev.IsError,
	})
}

// FinishEngineSubagents 在外部引擎回合结束或中止后收敛本回合残留的原生子智能体活跃状态。
func FinishEngineSubagents(rt *state.Runtime, sessionID, turnID string, aborted bool) {
	sp, ok := enabledSubagentsPlugin(rt)
	if !ok {
		return
	}
	subnative.FinishForTurn(sp.Registry(), sessionID, turnID, aborted)
}

func enabledSubagentsPlugin(rt *state.Runtime) (*collabsubagents.Plugin, bool) {
	if rt == nil || rt.Ext == nil || rt.Ext.Plugins == nil || !rt.Ext.Plugins.IsEnabled(subnative.PluginID) {
		return nil, false
	}
	p, ok := rt.Ext.Plugins.Plugin(subnative.PluginID)
	if !ok {
		return nil, false
	}
	sp, ok := p.(*collabsubagents.Plugin)
	return sp, ok && sp != nil
}
