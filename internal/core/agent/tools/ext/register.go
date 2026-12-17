// register.go 负责 Phase 6 全部扩展工具注册、只读资源路由注册（skill:// 与 mcp://）、条件暴露与按会话动态工具装配。
package ext

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"plume/internal/core/agent"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/agent/runtime/mcp"
	"plume/internal/core/commands/market"
	"plume/internal/core/commands/memory"
	"plume/internal/core/commands/skills"
	"plume/internal/core/llm"
	"plume/internal/core/workspace/resources"
)

// RegisterTools 向 agent.Registry 注册全部 Phase 6 扩展工具：
// skill、web_search、web_fetch、mcp_search、mcp_call、learn、lsp、symbol，
// 并自动将当前已就绪的 MCP 工具注册为直曝工具包装器。
func RegisterTools(reg *agent.Registry, bundle *Bundle) {
	if reg == nil || bundle == nil {
		return
	}
	reg.RegisterTool(&skillTool{bundle: bundle})
	reg.RegisterTool(&webSearchTool{bundle: bundle})
	reg.RegisterTool(&webFetchTool{bundle: bundle})
	reg.RegisterTool(&mcpSearchTool{bundle: bundle})
	reg.RegisterTool(&mcpCallTool{bundle: bundle})
	reg.RegisterTool(&learnTool{bundle: bundle})
	reg.RegisterTool(&lspTool{bundle: bundle})
	reg.RegisterTool(&symbolTool{bundle: bundle})
	SyncMCPToolsToRegistry(reg, bundle)
}

// RegisterResources 向 router 同时注册 skill:// 与 mcp:// 两个只读资源协议处理器。
// sessionCWDLookup 为空时自动回落至 bundle.SessionCWD。
func RegisterResources(
	router *resources.Router,
	bundle *Bundle,
	defaultCWD string,
	sessionCWDLookup func(sessionID string) string,
) error {
	if router == nil {
		return errors.New("ext: resource router is nil")
	}
	if bundle == nil {
		return errors.New("ext: bundle is nil")
	}

	lookup := sessionCWDLookup
	if lookup == nil {
		lookup = bundle.SessionCWD
	}

	var errs []error
	if bundle.Skills != nil {
		skillHandler := skills.NewResourceHandler(bundle.Skills, defaultCWD, lookup)
		if err := router.Register(skillHandler); err != nil {
			errs = append(errs, fmt.Errorf("register skill:// resource: %w", err))
		}
	}
	if bundle.MCP != nil {
		if err := router.Register(bundle.MCP.ResourceHandler()); err != nil {
			errs = append(errs, fmt.Errorf("register mcp:// resource: %w", err))
		}
	}
	if strings.TrimSpace(bundle.DataDir) != "" {
		if err := router.Register(market.NewPluginResourceHandler(bundle.DataDir, nil)); err != nil {
			errs = append(errs, fmt.Errorf("register plugin:// resource: %w", err))
		}
	}
	return errors.Join(errs...)
}

// SessionResourceSummary 供上层在不直接依赖 internal/core/workspace/resources 的前提下注册 session:// 处理器。
type SessionResourceSummary struct {
	ID        string
	Title     string
	ParentID  string
	Archived  bool
	UpdatedAt int64
}

// RegisterSessionResources 向 Agent 的资源路由器注册内置只读 session:// 处理器，避免 L3 壳层直接引入 workspace/resources。
func RegisterSessionResources(
	a *agent.Kernel,
	listFn func(context.Context) ([]SessionResourceSummary, error),
	loadFn func(context.Context, string) ([]llm.Message, error),
) error {
	if a == nil || a.ResourceRouter() == nil {
		return nil
	}
	provider := &resources.SessionProviderFunc{
		ListSessionsFn: func(ctx context.Context) ([]resources.SessionSummary, error) {
			if listFn == nil {
				return nil, nil
			}
			list, err := listFn(ctx)
			if err != nil {
				return nil, err
			}
			out := make([]resources.SessionSummary, 0, len(list))
			for _, it := range list {
				out = append(out, resources.SessionSummary{
					ID: it.ID, Title: it.Title, ParentID: it.ParentID,
					Archived: it.Archived, UpdatedAt: it.UpdatedAt,
				})
			}
			return out, nil
		},
		LoadTranscriptFn: func(ctx context.Context, sessionID string) ([]resources.TranscriptMessage, error) {
			if loadFn == nil {
				return nil, resources.ErrNotFound
			}
			msgs, err := loadFn(ctx, sessionID)
			if err != nil {
				return nil, err
			}
			out := make([]resources.TranscriptMessage, 0, len(msgs))
			for _, m := range msgs {
				if m.IsToolResultOnly() {
					continue
				}
				tm := resources.TranscriptMessage{Text: m.Text(), Synthetic: m.Synthetic}
				switch m.Role {
				case llm.RoleUser:
					tm.Role = resources.RoleUser
				case llm.RoleAssistant:
					tm.Role = resources.RoleAssistant
					for _, c := range m.Content {
						if c.Type == "tool_use" && strings.TrimSpace(c.Name) != "" {
							tm.ToolNames = append(tm.ToolNames, c.Name)
						}
					}
				default:
					continue
				}
				out = append(out, tm)
			}
			return out, nil
		},
	}
	return resources.RegisterSessionProvider(a.ResourceRouter(), provider)
}

// SyncMCPToolsToRegistry 将当前 MCP 连接池中的全部活跃工具原子同步为直曝 agent.Tool，
// 先清除所有已禁用/删除/断连的旧 mcp__ 幽灵工具，再注册当前活跃工具，返回注册数。
func SyncMCPToolsToRegistry(reg *agent.Registry, bundle *Bundle) int {
	if reg == nil || bundle == nil || bundle.MCP == nil {
		return 0
	}
	entries := bundle.MCP.Tools()
	wrapped := make([]agent.Tool, 0, len(entries))
	for _, entry := range entries {
		wrapped = append(wrapped, WrapMCPTool(bundle, entry))
	}
	bundle.registeredMu.Lock()
	defer bundle.registeredMu.Unlock()
	reg.SyncPrefixedTools("mcp__", wrapped)
	return len(wrapped)
}

// ShouldExposeSkillTool 报告在 cwd 下是否存在至少一条已启用技能；无可用技能时返回 false（隐藏 skill 工具与目录）。
func ShouldExposeSkillTool(bundle *Bundle, cwd string) bool {
	if bundle == nil || bundle.Skills == nil {
		return false
	}
	enabled, err := bundle.Skills.EnabledFor(cwd)
	if err != nil {
		bundle.reportError(err)
		return false
	}
	return skills.BuildTurnPromptContext(enabled).ExposeTool
}

// ShouldExposeLearnTool 报告当前项目记忆开关开启且处于有效项目目录时返回 true；关闭项目记忆时隐藏 learn 工具。
func ShouldExposeLearnTool(bundle *Bundle, cwd string) bool {
	if bundle == nil || bundle.Memory == nil {
		return false
	}
	ok, err := bundle.Memory.ShouldExposeLearnTool(cwd)
	if err != nil {
		bundle.reportError(err)
		return false
	}
	return ok
}

// DynamicToolPlan 描述单会话当前轮次应向模型暴露的动态工具装配结果。
type DynamicToolPlan struct {
	ExposeSkill     bool
	ExposeLearn     bool
	MCPExposed      mcp.ExposedToolSet
	DirectMCPTools  []agent.Tool
	HiddenToolNames map[string]bool
}

// ResolveDynamicTools 计算指定会话与工作区在当前轮次的动态工具可见性与 MCP 直曝/按需切换策略。
func ResolveDynamicTools(bundle *Bundle, sessionID, cwd string) DynamicToolPlan {
	plan := DynamicToolPlan{
		HiddenToolNames: map[string]bool{},
	}
	if bundle == nil {
		return plan
	}
	isolated := sessionID != "" && bundle.IsSessionIsolated != nil && bundle.IsSessionIsolated(sessionID)

	plan.ExposeSkill = !isolated && ShouldExposeSkillTool(bundle, cwd)
	if !plan.ExposeSkill {
		plan.HiddenToolNames[skills.ToolName] = true
	}

	plan.ExposeLearn = !isolated && ShouldExposeLearnTool(bundle, cwd)
	if !plan.ExposeLearn {
		plan.HiddenToolNames[memory.LearnToolName] = true
	}

	if bundle.MCP != nil {
		exposed := bundle.MCP.ResolveExposedTools(sessionID)
		plan.MCPExposed = exposed
		for _, entry := range exposed.DirectTools {
			plan.DirectMCPTools = append(plan.DirectMCPTools, WrapMCPTool(bundle, entry))
		}
		if !exposed.Deferred {
			// 非按需模式（或尚无 MCP 工具）时不向模型暴露 mcp_search / mcp_call 代理工具。
			plan.HiddenToolNames[mcp.MCPToolSearch] = true
			plan.HiddenToolNames[mcp.MCPToolCall] = true
		} else {
			// 按需模式下隐藏非常驻直曝工具，仅保留常驻工具与 mcp_search/mcp_call。
			for _, hidden := range exposed.HiddenTools {
				plan.HiddenToolNames[hidden.Name] = true
			}
		}
	} else {
		plan.HiddenToolNames[mcp.MCPToolSearch] = true
		plan.HiddenToolNames[mcp.MCPToolCall] = true
	}

	return plan
}

// FilterTurnTools 基于 Registry 导出的基础工具定义与元数据，应用条件隐藏与 MCP 按需/直曝动态装配，
// 并经 prompt.SortTools 保持 4 组确定性排序，保护模型前缀缓存。
func FilterTurnTools(
	baseDefs []llm.ToolDefinition,
	baseMetas []prompt.ToolMeta,
	bundle *Bundle,
	sessionID string,
	cwd string,
) ([]llm.ToolDefinition, []prompt.ToolMeta, mcp.ExposedToolSet) {
	plan := ResolveDynamicTools(bundle, sessionID, cwd)

	metaByName := make(map[string]prompt.ToolMeta, len(baseMetas)+len(plan.DirectMCPTools))
	for _, m := range baseMetas {
		if m.Name != "" {
			metaByName[m.Name] = m
		}
	}

	allowedDirectMCP := make(map[string]bool, len(plan.MCPExposed.DirectTools))
	for _, entry := range plan.MCPExposed.DirectTools {
		allowedDirectMCP[entry.Name] = true
	}

	defs := make([]llm.ToolDefinition, 0, len(baseDefs)+len(plan.DirectMCPTools))
	seen := make(map[string]bool, len(baseDefs)+len(plan.DirectMCPTools))

	for _, d := range baseDefs {
		if strings.HasPrefix(d.Name, "mcp__") && !allowedDirectMCP[d.Name] {
			continue
		}
		if plan.HiddenToolNames[d.Name] || seen[d.Name] {
			continue
		}
		seen[d.Name] = true
		defs = append(defs, d)
		if _, ok := metaByName[d.Name]; !ok {
			metaByName[d.Name] = prompt.ToolMeta{Name: d.Name}
		}
	}

	// 补齐按需代理定义（即使外层未静态注册 mcp_search/mcp_call 也能确保完整暴露）。
	if plan.MCPExposed.Deferred {
		for _, proxy := range plan.MCPExposed.ProxyDefinitions {
			if seen[proxy.Name] {
				continue
			}
			seen[proxy.Name] = true
			defs = append(defs, proxy)
			kind := prompt.ToolKind("")
			if proxy.Name == mcp.MCPToolSearch {
				kind = prompt.ToolKindSearch
			}
			metaByName[proxy.Name] = prompt.ToolMeta{
				Name:     proxy.Name,
				Kind:     kind,
				Plugin:   PluginMCP,
				Builtin:  true,
				Category: "mcp",
			}
		}
	}

	// 补齐本轮应直曝的 MCP 工具（非按需模式为全部工具，按需模式为全部 Pinned 常驻工具）。
	for _, t := range plan.DirectMCPTools {
		def := t.Definition()
		if seen[def.Name] {
			continue
		}
		seen[def.Name] = true
		defs = append(defs, def)
		if mp, ok := t.(agent.ToolMetadataProvider); ok {
			metaByName[def.Name] = mp.Meta()
		} else {
			metaByName[def.Name] = prompt.ToolMeta{Name: def.Name, Plugin: PluginMCP, Category: "mcp"}
		}
	}

	sortedDefs := prompt.SortTools(defs, metaByName)
	sortedMetas := make([]prompt.ToolMeta, 0, len(sortedDefs))
	for _, d := range sortedDefs {
		sortedMetas = append(sortedMetas, metaByName[d.Name])
	}
	return sortedDefs, sortedMetas, plan.MCPExposed
}

// remapJSONAliases 将入参 JSON 中的常见别名键无损归一化到规范键名（已有规范键时不覆盖）。
func remapJSONAliases(raw json.RawMessage, aliases map[string]string) json.RawMessage {
	if len(raw) == 0 || len(aliases) == 0 {
		return raw
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || len(m) == 0 {
		return raw
	}
	changed := false
	for alias, canon := range aliases {
		if _, exists := m[canon]; !exists {
			if v, ok := m[alias]; ok {
				m[canon] = v
				changed = true
			}
		}
	}
	if !changed {
		return raw
	}
	out, err := json.Marshal(m)
	if err != nil {
		return raw
	}
	return out
}

func marshalDetails(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return raw
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
