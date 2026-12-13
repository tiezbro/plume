// engine_meta.go 提供基于 extproviders.AgentRegistry 的外部执行引擎动态展示元数据查询，
// 供宿主任务视图与会话壳层按 AgentID > EngineID > PluginID 解析名称与图标，消除硬编码品牌映射。
package engine

import (
	"cmp"
	"strings"

	"plume/internal/plugin/runtime/extproviders"
)

// EngineDisplayMeta 描述从 AgentRegistry 动态查询到的外部引擎展示名称与图标标识。
type EngineDisplayMeta struct {
	AgentID     string
	PluginID    string
	EngineID    string
	DisplayName string
	Icon        string
}

// LookupEngineDisplayMeta 从 AgentRegistry 按 AgentID > EngineID > PluginID 优先级动态查询引擎的展示元数据。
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
