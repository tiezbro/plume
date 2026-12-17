// hook_lsp_context.go 实现 plume.lsp 写后 ≤2s 诊断钩子、plume.context 四源动态上下文聚合钩子与 BuildAgentHooks 总装入口。
package ext

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"plume/internal/core/agent"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/agent/runtime/mcp"
	"plume/internal/core/commands/memory"
	"plume/internal/core/commands/skills"
	"plume/internal/core/llm"
)

// TurnContextResult 汇总单轮聚合生成的动态系统上下文段落、工具可见性及记忆文件元数据。
type TurnContextResult struct {
	CombinedText      string
	Sections          []prompt.Section
	ExposeSkillTool   bool
	ExposeLearnTool   bool
	ExposedMCP        mcp.ExposedToolSet
	MemoryFiles       []memory.MemoryFileRef
	MagpieInstruction *skills.MagpieGlobalInstruction
}

// BuildAgentHooks 按确定性顺序构造并组装 Phase 6 全部 3 个 Agent 生命周期钩子：
// 1. plume.hooks（9 事件 Claude 兼容钩子与安全护栏）
// 2. plume.lsp（write/edit 成功后追加 ≤2s、≤10 条 Error 级 LSP 诊断）
// 3. plume.context（Magpie 全局指令 + 技能目录 + 会话级冻结 <memory> + MCP 按需目录）
func BuildAgentHooks(bundle *Bundle) []agent.Hook {
	if bundle == nil {
		return nil
	}
	return []agent.Hook{
		bundle.HooksBridge().AgentHook(),
		buildLSPHook(bundle),
		buildContextHook(bundle),
	}
}

// RegisterHooks 将 BuildAgentHooks 生成的全部 Phase 6 生命周期钩子一次性注册进 agent.Registry。
func RegisterHooks(reg *agent.Registry, bundle *Bundle) {
	if reg == nil || bundle == nil {
		return
	}
	for _, h := range BuildAgentHooks(bundle) {
		reg.RegisterHook(h)
	}
}

// BuildTurnContext 为指定会话与工作区聚合生成本轮动态上下文：
// 1. Magpie 全局指令（只读，存在且非空时注入）
// 2. 技能目录（无可用技能时同时隐藏目录与 skill 工具）
// 3. 会话级冻结长期记忆 <memory>（首轮冻结并更新 LastPromptedAt）
// 4. MCP 按需目录提示词（>3000 token 或锁定按需模式时生成）
func BuildTurnContext(bundle *Bundle, sessionID, cwd string) TurnContextResult {
	res := TurnContextResult{}
	if bundle == nil {
		return res
	}
	sid := strings.TrimSpace(sessionID)
	if sid != "" && bundle.IsSessionIsolated != nil && bundle.IsSessionIsolated(sid) {
		return res
	}
	if sid == "" && cwd != "" {
		sid = bundle.SessionForWorkspace(cwd)
	}

	// 1. Magpie 全局指令。
	if bundle.MagpieRoot != "" {
		inst, err := skills.LoadMagpieGlobalInstruction(bundle.MagpieRoot, false)
		if err != nil {
			bundle.reportError(err)
		} else if inst != nil && strings.TrimSpace(inst.Content) != "" {
			res.MagpieInstruction = inst
			res.Sections = append(res.Sections, prompt.Section{
				ID:       "magpie_instructions",
				Category: "conventions",
				Text:     fmt.Sprintf("<magpie_instructions path=%q>\n%s\n</magpie_instructions>", inst.Path, inst.Content),
				Files:    []prompt.SectionFile{{Path: inst.Path, Chars: len([]rune(inst.Content))}},
			})
		}
	}

	// 2. 技能目录（无可用技能时隐藏目录与工具）。
	if bundle.Skills != nil {
		enabled, err := bundle.Skills.EnabledFor(cwd)
		if err != nil {
			bundle.reportError(err)
		} else {
			turnSkills := skills.BuildTurnPromptContext(enabled)
			res.ExposeSkillTool = turnSkills.ExposeTool
			if turnSkills.ExposeTool && strings.TrimSpace(turnSkills.Catalogue) != "" {
				res.Sections = append(res.Sections, prompt.Section{
					ID:       "skills",
					Category: "skills",
					Text:     turnSkills.Catalogue,
				})
			}
		}
	}

	// 3. 会话级冻结长期记忆 <memory> 并记录 LastPromptedAt。
	if bundle.Memory != nil {
		res.ExposeLearnTool = ShouldExposeLearnTool(bundle, cwd)
		snap, err := bundle.Memory.SnapshotForSession(sid, cwd)
		if err != nil {
			bundle.reportError(err)
		} else if sec := memory.FormatPromptSection(snap); sec.Text != "" {
			res.MemoryFiles = sec.Files
			secFiles := make([]prompt.SectionFile, 0, len(sec.Files))
			for _, f := range sec.Files {
				secFiles = append(secFiles, prompt.SectionFile{Path: f.Path, Chars: f.Chars})
			}
			res.Sections = append(res.Sections, prompt.Section{
				ID:       sec.ID,
				Category: "memory",
				Text:     sec.Text,
				Files:    secFiles,
			})
		}
	}

	// 4. MCP 按需目录提示词。
	if bundle.MCP != nil {
		exposed := bundle.MCP.ResolveExposedTools(sid)
		res.ExposedMCP = exposed
		if exposed.Deferred && strings.TrimSpace(exposed.SystemSection) != "" {
			res.Sections = append(res.Sections, prompt.Section{
				ID:       "mcp_deferred",
				Category: "mcp",
				Text:     exposed.SystemSection,
			})
		}
	}

	parts := make([]string, 0, len(res.Sections))
	for _, s := range res.Sections {
		if t := strings.TrimSpace(s.Text); t != "" {
			parts = append(parts, t)
		}
	}
	res.CombinedText = strings.Join(parts, "\n\n")
	return res
}

func buildLSPHook(bundle *Bundle) agent.Hook {
	return agent.Hook{
		Name: HookNameLSP,
		AfterTool: func(ctx context.Context, tc *agent.ToolContext, call llm.Content, out agent.ToolOutput) agent.ToolOutput {
			if bundle == nil || bundle.LSP == nil || tc == nil || out.IsError {
				return out
			}
			if call.Name != "write" && call.Name != "edit" {
				return out
			}
			targetPath := resolveWrittenTargetPath(tc, call.Input, out.DiffPath)
			if targetPath == "" || strings.TrimSpace(tc.Scope.CWD) == "" {
				return out
			}
			diagRes, err := bundle.LSP.CollectPostWriteDiagnostics(ctx, tc.Scope.CWD, targetPath)
			if err != nil {
				if ctx.Err() == nil {
					bundle.reportError(err)
				}
				return out
			}
			if strings.TrimSpace(diagRes.Formatted) == "" {
				return out
			}
			if strings.TrimSpace(out.Content) == "" {
				out.Content = diagRes.Formatted
			} else {
				out.Content = out.Content + "\n\n" + diagRes.Formatted
			}
			return out
		},
	}
}

func buildContextHook(bundle *Bundle) agent.Hook {
	return agent.Hook{
		Name: HookNameContext,
		SystemPrompt: func(cwd string, _ []string) string {
			sid := bundle.SessionForWorkspace(cwd)
			return BuildTurnContext(bundle, sid, cwd).CombinedText
		},
		BeforeModel: func(ctx context.Context, history []llm.Message) []llm.Message {
			if bundle == nil || bundle.Skills == nil {
				return history
			}
			sid := SessionIDFromContext(ctx)
			if sid != "" && bundle.IsSessionIsolated != nil && bundle.IsSessionIsolated(sid) {
				return history
			}
			cwd := bundle.SessionCWD(sid)
			if sid == "" {
				bundle.mu.RLock()
				cwd = bundle.defaultCWD
				if cwd != "" {
					sid = bundle.cwdSession[cwd]
				}
				bundle.mu.RUnlock()
			}
			enabled, err := bundle.Skills.EnabledFor(cwd)
			if err != nil {
				bundle.reportError(err)
				return history
			}

			// 同步实际送入模型的历史 skill 工具结果，使压缩剔除旧结果后自动允许重新加载技能正文。
			if bundle.SkillTools != nil && sid != "" {
				var skillResults []string
				for _, m := range history {
					for _, part := range m.Content {
						if part.Type == "tool_result" && part.Name == skills.ToolName && !part.IsError {
							skillResults = append(skillResults, part.Result)
						}
					}
				}
				bundle.SkillTools.SyncFromHistory(sid, enabled, skillResults)
			}

			// 句中出现 `$技能名` 且尚未展开时，追加轻量合成提示引导模型先调用 skill 工具。
			lastIdx := findLastUserAnchor(history)
			if lastIdx >= 0 {
				if mentionNote := skills.BuildMentionPromptContext(history[lastIdx].SpokenText(), enabled); mentionNote != "" {
					if !historyContainsText(history[lastIdx+1:], mentionNote) {
						out := make([]llm.Message, 0, len(history)+1)
						out = append(out, history...)
						out = append(out, syntheticHookMessage(mentionNote))
						return out
					}
				}
			}
			return history
		},
	}
}

func resolveWrittenTargetPath(tc *agent.ToolContext, input json.RawMessage, diffPath string) string {
	raw := ""
	if m, err := decodeJSONObject(input); err == nil {
		raw = extractStringArg(m, "path", "file", "filePath", "file_path")
	}
	if raw == "" {
		raw = strings.TrimSpace(diffPath)
	}
	if raw == "" {
		return ""
	}
	if tc != nil {
		resolved, escaped := resolveGuardPath(tc.Scope, raw)
		if !escaped {
			return resolved
		}
	}
	return raw
}

func historyContainsText(msgs []llm.Message, needle string) bool {
	for _, m := range msgs {
		if strings.Contains(m.Text(), needle) {
			return true
		}
	}
	return false
}
