// prompt_context.go 内聚私有 preparedStepContext、8 段提示词首轮冻结、跨轮 <system-update> 增量与上下文多段估算。
package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"plume/internal/core/agent"
	"plume/internal/core/agent/compaction"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

type preparedStepContext struct {
	System      string
	Messages    []llm.Message
	Tools       []llm.ToolDefinition
	ToolMetas   []prompt.ToolMeta
	Sections    []prompt.Section
	MemoryFiles []session.MemoryFileToken
}

// projectRequestMessages 按 sessions.context 投影有效窗口、清理空块并只读应用已持久化的剪枝视图与临时收起列表，
// 避免每步请求前变动历史内容破坏模型前缀缓存（剪枝与落盘统一收敛在压缩阶段执行）。
func (h *DefaultHarness) projectRequestMessages(ctx context.Context, sessionID string, raw []llm.Message) ([]llm.Message, session.ContextRecord) {
	store := h.kernel.Store()
	if store == nil || sessionID == "" {
		return raw, session.ContextRecord{}
	}
	rec, _ := store.Context(ctx, sessionID)
	eff := compaction.EffectiveMessages(raw, rec)
	eff = compaction.DropUneventful(eff)
	eff = compaction.ApplyViews(eff, rec.Views)
	eff = compaction.ApplyWithheld(eff, rec.Withheld)
	return eff, rec
}

func (h *DefaultHarness) saveStepContextEstimate(
	ctx context.Context,
	sessionID string,
	prepared preparedStepContext,
	toolDefs []llm.ToolDefinition,
	reply llm.Message,
	cb agent.TurnCallbacks,
) {
	store := h.kernel.Store()
	if store == nil || sessionID == "" {
		return
	}
	measured := 0
	if reply.Usage != nil && reply.Usage.Total > 0 {
		measured = reply.Usage.Total
	}
	est := compaction.EstimateContext(buildContextBreakdownInput(prepared, toolDefs, measured, time.Now()))
	// 上下文估算属展示元数据，落盘失败不影响已推送给前端的实时估算。
	_ = store.UpdateContext(context.WithoutCancel(ctx), sessionID, func(cur *session.ContextRecord) {
		cp := est
		cur.Estimate = &cp
	})
	if cb.OnContextEstimate != nil {
		cb.OnContextEstimate(est)
	}
}

func buildContextBreakdownInput(prepared preparedStepContext, toolDefs []llm.ToolDefinition, measured int, now time.Time) compaction.BreakdownInput {
	secs := make([]compaction.SectionInput, 0, len(prepared.Sections))
	for _, s := range prepared.Sections {
		secs = append(secs, compaction.SectionInput{ID: s.ID, Category: s.Category, Text: s.Text})
	}
	metaByName := make(map[string]prompt.ToolMeta, len(prepared.ToolMetas))
	for _, m := range prepared.ToolMetas {
		metaByName[m.Name] = m
	}
	var builtinTools, mcpTools, subagentTools, pluginTools []llm.ToolDefinition
	for _, def := range toolDefs {
		m := metaByName[def.Name]
		switch {
		case m.Category == "mcp" || m.Plugin == "plume.mcp" || strings.HasPrefix(def.Name, "mcp__"):
			mcpTools = append(mcpTools, def)
		case m.Plugin == "plume.subagents":
			subagentTools = append(subagentTools, def)
		case !m.Builtin && m.Plugin != "" && !strings.HasPrefix(m.Plugin, "plume."):
			pluginTools = append(pluginTools, def)
		default:
			builtinTools = append(builtinTools, def)
		}
	}
	return compaction.BreakdownInput{
		Sections:      secs,
		MemoryFiles:   prepared.MemoryFiles,
		BuiltinTools:  builtinTools,
		MCPTools:      mcpTools,
		SubagentTools: subagentTools,
		PluginTools:   pluginTools,
		Messages:      prepared.Messages,
		MeasuredTot:   measured,
		Now:           now,
	}
}

func repeatExcludedOriginIDs(rec session.ContextRecord) map[string]bool {
	if len(rec.Withheld) == 0 && len(rec.Views) == 0 {
		return nil
	}
	out := make(map[string]bool, len(rec.Withheld)+len(rec.Views))
	for _, id := range rec.Withheld {
		if id != "" {
			out[id] = true
		}
	}
	for id := range rec.Views {
		if id != "" {
			out[id] = true
		}
	}
	return out
}

func estimatedSystemTokens(rec session.ContextRecord) int {
	if rec.Estimate == nil {
		return 0
	}
	return rec.Estimate.SystemPrompt + rec.Estimate.Conventions + rec.Estimate.Memory + rec.Estimate.Skills
}

func latestCompactedAt(rec session.ContextRecord) int64 {
	if len(rec.Compactions) == 0 {
		return 0
	}
	return rec.Compactions[len(rec.Compactions)-1].At
}

// prepareStepContext 在每一步模型请求前完成：读取冻结快照 -> 回放历史增量 -> 注入 <env> 日期 -> 跑 BeforeModel/model.context -> 结算首冻/跨轮增量并落盘。
func (h *DefaultHarness) prepareStepContext(
	ctx context.Context,
	req agent.TurnRequest,
	perm agent.PermissionMode,
	isRich bool,
	history []llm.Message,
	toolDefs []llm.ToolDefinition,
	toolMetas []prompt.ToolMeta,
	hooks []agent.Hook,
	promptAppendCtx string,
	now time.Time,
) preparedStepContext {
	k := h.kernel
	store := k.Store()
	lc := k.TurnLifecycle()
	if lc.FilterTools != nil && !req.DisableTools {
		toolDefs, toolMetas = lc.FilterTools(toolDefs, toolMetas, req.SessionID, req.Scope.CWD)
	}
	modelCtx := ctx
	if lc.PrepareModelCtx != nil {
		modelCtx = lc.PrepareModelCtx(ctx, req.SessionID)
	}
	// 仅面向支持 System/Tools 的 RichModel（全部生产模型）启用系统提示词冻结与 <env> 外置管线；
	// 极简基础 Model 接口不接收 System/Tools，且调用方显式指定 System 时仅跑 BeforeModel。
	if strings.TrimSpace(req.Options.System) != "" || !isRich {
		return h.prepareSimpleStepContext(modelCtx, req, perm, history, toolDefs, toolMetas, promptAppendCtx, hooks)
	}

	var stored *prompt.FrozenPrompt
	isolated := false
	if store != nil && req.SessionID != "" {
		if sum, sErr := store.Get(ctx, req.SessionID); sErr == nil && sum.IsolatedContext {
			isolated = true
		}
		if rec, err := store.Context(ctx, req.SessionID); err == nil && len(rec.Prompt) > 0 {
			var fp prompt.FrozenPrompt
			if uErr := json.Unmarshal(rec.Prompt, &fp); uErr == nil && fp.Head > 0 {
				stored = &fp
			}
		}
	}

	var persona prompt.Persona
	if presets := k.PresetStore(); presets != nil {
		persona = presets.ForRequest(req.SessionID, req.Prompt.ParentID, len(history) > 0)
	} else {
		persona, _ = prompt.BuiltinPersona("general")
	}

	sh := req.Prompt.Shell
	if sh == nil {
		def := prompt.DefaultShellInfo()
		sh = &def
	}
	modelName := strings.TrimSpace(req.Prompt.ModelName)
	if modelName == "" {
		modelName = strings.TrimSpace(req.ModelID)
	}
	var projInsts []prompt.ProjectInstruction
	if !isolated {
		projInsts = prompt.LoadProjectInstructions(req.Scope.CWD)
	}
	var memFiles []session.MemoryFileToken
	for _, pi := range projInsts {
		memFiles = append(memFiles, session.MemoryFileToken{
			Path:   pi.Path,
			Kind:   "conventions",
			Chars:  len([]rune(pi.Content)),
			Tokens: compaction.EstimateTextTokens(pi.Content),
		})
	}
	if !isolated && lc.MemoryFiles != nil {
		memFiles = append(memFiles, lc.MemoryFiles(req.SessionID, req.Scope.CWD)...)
	}
	var resourceSchemes []prompt.ResourceSchemeInfo
	if router := k.ResourceRouter(); router != nil {
		for _, info := range router.Schemes() {
			resourceSchemes = append(resourceSchemes, prompt.ResourceSchemeInfo{
				Scheme: info.Scheme, Description: info.Description, Writable: info.Writable,
			})
		}
	}
	freshSections := prompt.BuildSections(prompt.SystemPromptInput{
		CWD:                 req.Scope.CWD,
		ChatWorkspace:       req.Scope.ChatWorkspace,
		ProjectRoots:        req.Scope.ExtraRoots,
		DataDir:             req.Scope.DataDir,
		Shell:               sh,
		Tools:               toolMetas,
		ResourceSchemes:     resourceSchemes,
		ModelName:           modelName,
		PermissionMode:      string(perm),
		ReadOnly:            req.Prompt.ReadOnly,
		IsGitRepo:           prompt.FindRepoRoot(req.Scope.CWD) != "",
		IsolatedWorktree:    prompt.IsIsolatedWorktree(req.Scope.CWD),
		ProjectInstructions: projInsts,
		Tone:                req.Prompt.Tone,
		CustomInstructions:  req.Prompt.CustomInstructions,
		ScratchDir:          req.Prompt.ScratchDir,
		Persona:             persona,
	})
	pctx := buildPromptHookContext(req)
	freshSections = appendHookPromptSections(freshSections, req.Scope.CWD, req.Scope.ExtraRoots, hooks, isolated)
	freshSections = appendSessionPromptSections(freshSections, pctx, hooks, false)
	isTopLevel := !req.Prompt.IsSubsession && !req.Prompt.IsSidechat && !isolated
	if isTopLevel && !req.Prompt.IsStewarded {
		freshSections = append(freshSections, prompt.Section{ID: "choices", Text: workflow.ChoicesPrompt})
	}
	if req.Prompt.ReadOnly && isTopLevel {
		plansDir := ""
		if strings.TrimSpace(req.Prompt.ScratchDir) != "" {
			plansDir = req.Prompt.ScratchDir + "/plans"
		}
		freshSections = append(freshSections, prompt.Section{ID: "planMode", Text: prompt.PlanModePrompt(plansDir)})
	}
	freshSections = appendSessionPromptSections(freshSections, pctx, hooks, true)

	// 严格按序：先回放历史 <system-update> -> 再外置 <env> 日期 -> 再执行 BeforeModel/model.context 钩子 -> 最后结算首冻或新轮增量。
	prep, msgs := prompt.Prepare(stored, history)
	msgs = prompt.WithEnvironmentDate(msgs, now)
	freshSections, msgs, _ = h.applyStepModelHooks(modelCtx, req, perm, freshSections, msgs, promptAppendCtx, hooks)
	settled := prep.Settle(freshSections, msgs, toolDefs)

	if settled.Changed && settled.Next != nil && store != nil && req.SessionID != "" {
		if rawPrompt, err := json.Marshal(settled.Next); err == nil {
			// 冻结快照落盘失败时本轮已携带完整段，下轮会重新冻结。
			_ = store.UpdateContext(context.WithoutCancel(ctx), req.SessionID, func(cur *session.ContextRecord) {
				cur.Prompt = rawPrompt
			})
		}
	}

	return preparedStepContext{
		System:      prompt.JoinSections(settled.Sections),
		Messages:    settled.Messages,
		Tools:       settled.Tools,
		ToolMetas:   toolMetas,
		Sections:    settled.Sections,
		MemoryFiles: memFiles,
	}
}

func (h *DefaultHarness) prepareSimpleStepContext(
	ctx context.Context, req agent.TurnRequest, perm agent.PermissionMode,
	history []llm.Message, toolDefs []llm.ToolDefinition, toolMetas []prompt.ToolMeta,
	promptAppendCtx string, hooks []agent.Hook,
) preparedStepContext {
	var baseSecs []prompt.Section
	if strings.TrimSpace(req.Options.System) != "" {
		baseSecs = []prompt.Section{{ID: "system", Text: req.Options.System}}
	}
	secs, msgs, secsChanged := h.applyStepModelHooks(ctx, req, perm, baseSecs, history, promptAppendCtx, hooks)
	sys := req.Options.System
	if secsChanged {
		sys = prompt.JoinSections(secs)
	}
	return preparedStepContext{System: sys, Messages: msgs, Tools: toolDefs, ToolMetas: toolMetas, Sections: secs}
}

// appendPanelContextToLastUserMsg 将主线程拍齐的 <workspace_panel_state> 仅附加到发往模型的
// 最新一条非 tool_result 用户消息副本末尾：不污染静态 SystemPrompt（守住前缀缓存），不落盘 SQLite，
// 且在同一轮多步工具调用期间位置稳定，避免步骤间反复击穿前缀缓存。
func appendPanelContextToLastUserMsg(msgs []llm.Message, panelCtx string) []llm.Message {
	panelCtx = strings.TrimSpace(panelCtx)
	if panelCtx == "" {
		return msgs
	}
	target := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != llm.RoleUser {
			continue
		}
		hasToolResult := false
		for _, blk := range msgs[i].Content {
			if blk.Type == "tool_result" {
				hasToolResult = true
				break
			}
		}
		if !hasToolResult {
			target = i
			break
		}
	}
	out := slices.Clone(msgs)
	if target < 0 {
		return append(out, syntheticMidTurnMessage(panelCtx))
	}
	msgCopy := out[target]
	msgCopy.Content = append(slices.Clone(msgCopy.Content), llm.Content{Type: "text", Text: panelCtx})
	out[target] = msgCopy
	return out
}

func (h *DefaultHarness) applyStepModelHooks(
	ctx context.Context, req agent.TurnRequest, perm agent.PermissionMode,
	sections []prompt.Section, msgs []llm.Message, promptAppendCtx string, hooks []agent.Hook,
) ([]prompt.Section, []llm.Message, bool) {
	if strings.TrimSpace(req.PanelContext) != "" {
		msgs = appendPanelContextToLastUserMsg(msgs, req.PanelContext)
	}
	if strings.TrimSpace(promptAppendCtx) != "" {
		msgs = append(slices.Clone(msgs), syntheticMidTurnMessage(promptAppendCtx))
	}
	msgs = applyBeforeModelHooks(ctx, msgs, hooks)
	active := hooks
	if len(active) == 0 {
		active = h.kernel.EnabledHooks()
	}
	curSecs := agent.ClonePromptSections(sections)
	curMsgs := agent.CloneLLMMessages(msgs)
	secsChanged := false
	for _, hk := range agent.SortHooksStable(active) {
		if hk.TransformModelContext == nil {
			continue
		}
		res, err := hk.TransformModelContext(ctx, agent.ModelContextInput{
			SessionID: req.SessionID, TurnID: req.TurnID, CWD: req.Scope.CWD,
			PermissionMode: perm, ReadOnly: req.Prompt.ReadOnly,
			Sections: agent.ClonePromptSections(curSecs), Messages: agent.CloneLLMMessages(curMsgs),
		})
		if err != nil {
			continue
		}
		if res.ReplacedSections {
			curSecs = agent.ClonePromptSections(res.Sections)
			secsChanged = true
		}
		if res.ReplacedMessages {
			curMsgs = agent.CloneLLMMessages(res.Messages)
		}
	}
	return curSecs, curMsgs, secsChanged
}

func applyBeforeModelHooks(ctx context.Context, history []llm.Message, hooks []agent.Hook) []llm.Message {
	msgs := history
	for _, hk := range hooks {
		if hk.BeforeModel != nil {
			msgs = hk.BeforeModel(ctx, msgs)
		}
	}
	return msgs
}

func appendHookPromptSections(sections []prompt.Section, cwd string, extraRoots []string, hooks []agent.Hook, isolated bool) []prompt.Section {
	for i, hk := range hooks {
		if hk.SystemPrompt == nil {
			continue
		}
		if isolated && strings.TrimSpace(hk.Name) == "plume.context" {
			// 聚合 plume.context 钩子无 sessionID 参数，隔离会话必须跳过以防串入同工作区主会话记忆与隐式技能。
			continue
		}
		if extra := strings.TrimSpace(hk.SystemPrompt(cwd, extraRoots)); extra != "" {
			id := strings.TrimSpace(hk.Name)
			if id == "" {
				id = fmt.Sprintf("hook_%d", i)
			}
			sections = append(sections, prompt.Section{ID: "hook:" + id, Text: extra})
		}
	}
	return sections
}

func buildPromptHookContext(req agent.TurnRequest) agent.PromptHookContext {
	return agent.PromptHookContext{
		SessionID:  req.SessionID,
		CWD:        req.Scope.CWD,
		ParentID:   req.Prompt.ParentID,
		IsChild:    req.Prompt.IsSubsession || strings.TrimSpace(req.Prompt.ParentID) != "",
		ExtraRoots: slices.Clone(req.Scope.ExtraRoots),
	}
}

func appendSessionPromptSections(sections []prompt.Section, pctx agent.PromptHookContext, hooks []agent.Hook, dynamic bool) []prompt.Section {
	kind := "static"
	if dynamic {
		kind = "dynamic"
	}
	for i, hk := range hooks {
		if hk.PromptHook == nil {
			continue
		}
		var extras []prompt.Section
		if dynamic {
			extras = hk.PromptHook.DynamicPromptSections(pctx)
		} else {
			extras = hk.PromptHook.StaticPromptSections(pctx)
		}
		hookName := strings.TrimSpace(hk.Name)
		if hookName == "" {
			hookName = fmt.Sprintf("hook_%d", i)
		}
		for j, sec := range extras {
			text := strings.TrimSpace(sec.Text)
			if text == "" {
				continue
			}
			sec.Text = text
			if strings.TrimSpace(sec.ID) == "" {
				sec.ID = fmt.Sprintf("hook:%s:%s_%d", hookName, kind, j)
			}
			sections = append(sections, sec)
		}
	}
	return sections
}
