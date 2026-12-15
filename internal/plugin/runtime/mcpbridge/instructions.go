// instructions.go 按活跃回合实际经差集过滤后暴露的工具与只读资源协议动态生成 MCP initialize 说明，
// 不硬编码假定外部引擎必然具备或缺少任何原生工具组。
package mcpbridge

import (
	"slices"
	"strings"

	"plume/internal/core/llm"
)

const minimalBridgeInstructions = "Plume host MCP bridge for the active session."

func buildInitializeInstructions(rc requestContext) string {
	if custom := strings.TrimSpace(rc.instructions); custom != "" {
		return custom
	}
	if rc.active == nil {
		return minimalBridgeInstructions
	}
	var defs []llm.ToolDefinition
	if rc.reg != nil {
		opts := rc.active.filterOptions(resolveBaseFilter(rc.filterFn), rc.active.effectiveReadOnly())
		defs = CollectAllowedToolsWithOptions(rc.reg, rc.sessionID, opts)
	}
	return BuildTurnInstructions(defs, activeResourceSchemes(rc))
}

// ToolRoutingNames 为 MCP 初始化说明和外部引擎提示词提供编排工具的实际 wire 名及排序后的其他工具名。
func ToolRoutingNames(defs []llm.ToolDefinition) (map[string]string, []string) {
	codec := llm.NewToolNameCodec(defs, nil)
	routes := make(map[string]string)
	seen := make(map[string]bool, len(defs))
	var others []string
	for _, def := range defs {
		if def.Name == "" || seen[def.Name] {
			continue
		}
		seen[def.Name] = true
		wire := codec.Encode(def.Name)
		route := orchestrationName(def.Name)
		switch route {
		case "task", "stop_subagent", "yield", "spawn_session", "submit_plan":
			if routes[route] == "" {
				routes[route] = wire
				continue
			}
		}
		others = append(others, wire)
	}
	slices.Sort(others)
	return routes, others
}

// BuildTurnInstructions 依据实际通过差集过滤后暴露的工具定义与只读资源协议动态生成简洁说明。
func BuildTurnInstructions(defs []llm.ToolDefinition, resourceSchemes []string) string {
	routes, others := ToolRoutingNames(defs)
	var cleanSchemes []string
	seenScheme := make(map[string]bool, len(resourceSchemes))
	for _, raw := range resourceSchemes {
		sch := strings.TrimSpace(raw)
		if sch == "" || seenScheme[sch] {
			continue
		}
		seenScheme[sch] = true
		cleanSchemes = append(cleanSchemes, sch)
	}
	slices.Sort(cleanSchemes)

	hasTools := len(routes) > 0 || len(others) > 0
	if !hasTools && len(cleanSchemes) == 0 {
		return minimalBridgeInstructions
	}

	var lines []string
	if hasTools {
		lines = append(lines, "Plume host tools exposed in this session:")
		stop := routes["stop_subagent"]
		if task := routes["task"]; task != "" {
			line := "- " + task + ": dispatch Plume role-based sub-agents."
			if stop != "" {
				line += " Use " + stop + " to cancel a running Plume sub-agent."
			}
			lines = append(lines, line)
		} else if stop != "" {
			lines = append(lines, "- "+stop+": cancel a running Plume sub-agent.")
		}
		if yield := routes["yield"]; yield != "" {
			lines = append(lines, "- "+yield+": submit structured sub-agent output back to the parent session.")
		}
		if spawn := routes["spawn_session"]; spawn != "" {
			lines = append(lines, "- "+spawn+": open an independent sibling Plume session.")
		}
		if submit := routes["submit_plan"]; submit != "" {
			lines = append(lines, "- "+submit+": submit a structured implementation plan for user approval.")
		}
		if len(others) > 0 {
			lines = append(lines, "- Additional host tools: "+strings.Join(others, ", ")+".")
		}
	}
	if len(cleanSchemes) > 0 {
		lines = append(lines, "Plume host resources readable via resources/list and resources/read: "+strings.Join(cleanSchemes, ", ")+".")
	}
	return strings.Join(lines, "\n")
}
