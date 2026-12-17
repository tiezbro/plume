// extensions_filters.go 定义连接器展示视图模型以及技能（内置常驻隐藏）、合集、连接器与插件预留条目的纯函数检索器。
package extensions

import (
	"strings"

	"plume/internal/core/agent/runtime/mcp"
	"plume/internal/core/agent/runtime/mcp/store"
	"plume/internal/core/commands/skills"
)

// ConnectorItem 汇总单台 MCP 服务器在连接器管理页展示所需的配置、实时状态、暴露工具、安全变量视图与 OAuth 摘要。
type ConnectorItem struct {
	Config        mcp.ServerConfig
	Status        mcp.ServerStatus
	Tools         []mcp.ToolEntry
	Vars          []mcp.VarView
	AlwaysAllowed map[string]bool // key 为 ToolApprovalMeta.Subject（即 QualifiedName）
	UsesOAuth     bool
	OAuthSignedIn bool
	ExternalLabel string // 托管来源标签（如 "Magpie"）
}

// ToolCount 返回该连接器当前暴露的工具数量（优先取详细 ToolEntry 切片，否则回退 Status.Tools）。
func (c ConnectorItem) ToolCount() int {
	if len(c.Tools) > 0 {
		return len(c.Tools)
	}
	return len(c.Status.Tools)
}

// IsPluginManaged 报告该连接器是否由插件 .mcp.json 声明托管。
func (c ConnectorItem) IsPluginManaged() bool {
	return c.Config.ManagedBy == mcp.ManagedByPlugin
}

// CanToggleEnabled 报告是否允许在 Plume 中启停该连接器（插件与自有允许，Magpie 外部托管锁定）。
func (c ConnectorItem) CanToggleEnabled() bool {
	return store.CanToggleEnabled(c.Config)
}

// CanFillVars 报告是否允许在 Plume 中填写/替换/清除 ${NAME} 变量（插件与自有允许，Magpie 外部托管锁定）。
func (c ConnectorItem) CanFillVars() bool {
	return store.CanFillVars(c.Config)
}

// CanEditConfig 报告是否允许编辑名称、启动命令/URL 与删除（仅用户/项目自有连接器允许）。
func (c ConnectorItem) CanEditConfig() bool {
	return store.CanEditConfig(c.Config)
}

// VisibleSkills 返回过滤掉内置技能（Builtin==true 常驻隐藏）并匹配查询词的技能列表。
func VisibleSkills(res skills.SkillLoadResult, query string) []skills.Skill {
	src := res.Visible
	if len(src) == 0 && len(res.Skills) > 0 {
		src = res.Skills
	}
	needle := strings.ToLower(strings.TrimSpace(query))
	out := make([]skills.Skill, 0, len(src))
	for _, s := range src {
		if s.Builtin || (s.Plugin != nil && s.Plugin.Builtin) {
			continue
		}
		if needle != "" && !skillMatchesQuery(s, needle) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// VisibleCollections 返回过滤掉内置插件合集并包含至少一条匹配技能（或名称匹配查询）的合集列表。
func VisibleCollections(res skills.SkillLoadResult, query string) []skills.CollectionSummary {
	needle := strings.ToLower(strings.TrimSpace(query))
	visibleSkills := VisibleSkills(res, query)
	byCol := make(map[string][]skills.Skill)
	for _, s := range visibleSkills {
		byCol[s.Collection] = append(byCol[s.Collection], s)
	}

	out := make([]skills.CollectionSummary, 0, len(res.Collections))
	for _, col := range res.Collections {
		if col.Builtin {
			continue
		}
		matchedSkills := byCol[col.ID]
		if needle != "" && len(matchedSkills) == 0 && !collectionMatchesQuery(col, needle) {
			continue
		}
		// 若有过滤结果则反映可见技能数，避免展示已被内置过滤掉的计数。
		if len(matchedSkills) == 0 && needle == "" && col.Total == 0 {
			continue
		}
		out = append(out, col)
	}
	return out
}

// SkillsInCollection 从已过滤的可见技能列表中筛选属于指定合集 ID 的条目（同样强制隐藏内置技能）。
func SkillsInCollection(visible []skills.Skill, collectionID string) []skills.Skill {
	out := make([]skills.Skill, 0)
	for _, s := range visible {
		if s.Builtin || (s.Plugin != nil && s.Plugin.Builtin) {
			continue
		}
		if s.Collection == collectionID {
			out = append(out, s)
		}
	}
	return out
}

// VisibleConflicts 返回过滤掉内置冲突并匹配当前搜索词的同名遮蔽冲突组。
func VisibleConflicts(conflicts []skills.ConflictGroup, query string) []skills.ConflictGroup {
	needle := strings.ToLower(strings.TrimSpace(query))
	out := make([]skills.ConflictGroup, 0, len(conflicts))
	for _, grp := range conflicts {
		if grp.Winner.Builtin {
			continue
		}
		var shadowed []skills.Skill
		for _, sh := range grp.Shadowed {
			if !sh.Builtin {
				shadowed = append(shadowed, sh)
			}
		}
		if len(shadowed) == 0 {
			continue
		}
		if needle != "" && !conflictMatchesQuery(grp.Name, grp.Winner, shadowed, needle) {
			continue
		}
		out = append(out, skills.ConflictGroup{
			Name:     grp.Name,
			Winner:   grp.Winner,
			Shadowed: shadowed,
		})
	}
	return out
}

// FilterConnectors 按连接器独立的搜索词过滤 MCP 服务器列表（匹配名称、ID、传输、命令/URL、工具名与托管来源）。
func FilterConnectors(items []ConnectorItem, query string) []ConnectorItem {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return append([]ConnectorItem(nil), items...)
	}
	out := make([]ConnectorItem, 0, len(items))
	for _, item := range items {
		if connectorMatchesQuery(item, needle) {
			out = append(out, item)
		}
	}
	return out
}

// FilterPlugins 按插件页独立的搜索词过滤 servers.json 预留的 `plugins` 配置段摘要条目。
func FilterPlugins(entries []PluginReserveEntry, query string) []PluginReserveEntry {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return append([]PluginReserveEntry(nil), entries...)
	}
	out := make([]PluginReserveEntry, 0, len(entries))
	for _, e := range entries {
		if strings.Contains(strings.ToLower(e.PluginID), needle) {
			out = append(out, e)
			continue
		}
		for _, ek := range e.ExtraKeys {
			if strings.Contains(strings.ToLower(ek), needle) {
				out = append(out, e)
				break
			}
		}
	}
	return out
}

func skillMatchesQuery(s skills.Skill, needle string) bool {
	if strings.Contains(strings.ToLower(s.Name), needle) ||
		strings.Contains(strings.ToLower(s.Description), needle) ||
		strings.Contains(strings.ToLower(s.Collection), needle) ||
		strings.Contains(strings.ToLower(s.Path), needle) {
		return true
	}
	if s.Plugin != nil && strings.Contains(strings.ToLower(s.Plugin.Label), needle) {
		return true
	}
	return false
}

func collectionMatchesQuery(c skills.CollectionSummary, needle string) bool {
	return strings.Contains(strings.ToLower(c.Label), needle) ||
		strings.Contains(strings.ToLower(c.ID), needle) ||
		strings.Contains(strings.ToLower(c.Description), needle) ||
		strings.Contains(strings.ToLower(c.Root), needle)
}

func conflictMatchesQuery(name string, winner skills.Skill, shadowed []skills.Skill, needle string) bool {
	if strings.Contains(strings.ToLower(name), needle) || skillMatchesQuery(winner, needle) {
		return true
	}
	for _, sh := range shadowed {
		if skillMatchesQuery(sh, needle) {
			return true
		}
	}
	return false
}

func connectorMatchesQuery(item ConnectorItem, needle string) bool {
	cfg := item.Config
	if strings.Contains(strings.ToLower(cfg.Name), needle) ||
		strings.Contains(strings.ToLower(cfg.ID), needle) ||
		strings.Contains(strings.ToLower(string(cfg.Transport)), needle) ||
		strings.Contains(strings.ToLower(cfg.Command), needle) ||
		strings.Contains(strings.ToLower(cfg.URL), needle) ||
		strings.Contains(strings.ToLower(cfg.Plugin), needle) ||
		strings.Contains(strings.ToLower(item.ExternalLabel), needle) {
		return true
	}
	for _, t := range item.Tools {
		if strings.Contains(strings.ToLower(t.RawName), needle) ||
			strings.Contains(strings.ToLower(t.Name), needle) ||
			strings.Contains(strings.ToLower(t.Description), needle) {
			return true
		}
	}
	for _, t := range item.Status.Tools {
		if strings.Contains(strings.ToLower(t.Name), needle) ||
			strings.Contains(strings.ToLower(t.Description), needle) {
			return true
		}
	}
	return false
}
