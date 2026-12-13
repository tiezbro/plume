// tool_workflow.go 注册并实现内置工作流工具 todo_write、ask_user 与 submit_plan（全部走非审批交互通道）。
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"time"

	"plume/internal/core/agent"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
)

// todoWriteTool 维护会话统一执行计划与待办清单（支持 goal/detail_markdown/files/report 扩展与全部旧字段兼容）。
type todoWriteTool struct{}

// Definition 返回 todo_write 工具的 JSON Schema 定义。
func (todoWriteTool) Definition() llm.ToolDefinition {
	return llm.ToolDefinition{
		Name:        "todo_write",
		Description: "Create or update the active session plan/todo list to track multi-step execution progress and final completion report. At most one item may be in_progress at a time.",
		InputSchema: workflow.TodoWriteInputSchema(),
	}
}

// ReadOnly 返回 false，更新任务列表会修改会话工作流状态。
func (todoWriteTool) ReadOnly() bool { return false }

// Meta 返回 todo_write 工具的系统提示词元信息。
func (todoWriteTool) Meta() prompt.ToolMeta {
	return prompt.ToolMeta{Name: "todo_write", Kind: prompt.ToolKindWatch, Builtin: true}
}

// Execute 校验并全量替换当前会话的结构化待办任务列表。
func (todoWriteTool) Execute(_ context.Context, tc *agent.ToolContext, raw json.RawMessage) agent.ToolOutput {
	var in workflow.TodoWriteInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return agent.ToolOutput{Content: "Invalid todo_write arguments: " + err.Error(), IsError: true, Summary: "todo_write 参数无效"}
	}
	solo := tc != nil && tc.SoloToolCall
	det, content, summary, err := workflow.BuildTodoWriteOutcome(in, solo, time.Now())
	if err != nil {
		return agent.ToolOutput{Content: err.Error(), IsError: true, Summary: "待办清单校验失败"}
	}
	return agent.ToolOutput{Content: content, Summary: summary, Details: det}
}

// askUserTool 向用户发出单选/多选问题卡片（默认 5 分钟非审批通道，超时按推荐项继续，绕过权限模式与 alwaysAllow）。
type askUserTool struct{}

// Definition 返回 ask_user 工具的 JSON Schema 定义。
func (askUserTool) Definition() llm.ToolDefinition {
	return llm.ToolDefinition{
		Name:        "ask_user",
		Description: "Ask the user a structured single-select or multi-select clarification question and wait for their answer (default 5-minute timeout; if unanswered, automatically proceeds with the default/recommended option, so mark the best safe choice with recommended=true).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"question": map[string]any{"type": "string"},
				"options": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"label":       map[string]any{"type": "string"},
							"description": map[string]any{"type": "string"},
							"recommended": map[string]any{"type": "boolean"},
						},
						"required": []string{"label"},
					},
				},
				"selectionMode":      map[string]any{"type": "string", "enum": []string{"single", "multi"}},
				"allowCustomInput":   map[string]any{"type": "boolean"},
				"allowSkip":          map[string]any{"type": "boolean"},
				"defaultOptionIndex": map[string]any{"type": "integer"},
			},
			"required": []string{"question", "options"},
		},
	}
}

// ReadOnly 返回 false，向用户发起交互式提问会挂起当前推演等待人工回复。
func (askUserTool) ReadOnly() bool { return false }

// Meta 返回 ask_user 工具的系统提示词元信息。
func (askUserTool) Meta() prompt.ToolMeta {
	return prompt.ToolMeta{Name: "ask_user", Kind: prompt.ToolKindWatch, Builtin: true}
}

// Execute 向前端弹出问答表单并阻塞等待用户作答或取消。
func (askUserTool) Execute(ctx context.Context, tc *agent.ToolContext, raw json.RawMessage) agent.ToolOutput {
	var in workflow.AskUserInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return agent.ToolOutput{Content: "Invalid ask_user arguments: " + err.Error(), IsError: true, Summary: "ask_user 参数无效"}
	}
	norm, err := workflow.ValidateAskUserInput(in)
	if err != nil {
		return agent.ToolOutput{Content: err.Error(), IsError: true, Summary: "问题参数无效"}
	}
	payload, _ := json.Marshal(norm)
	resp, err := tc.AskHuman(ctx, workflow.HumanRequest{
		Kind:    workflow.HumanKindQuestion,
		Title:   norm.Question,
		Payload: payload,
	})
	if err != nil {
		if ctx.Err() != nil {
			return agent.ToolOutput{Content: "已停止等待回答。", IsError: true, Status: "stopped", Summary: "已停止"}
		}
		return agent.ToolOutput{Content: "ask_user failed: " + err.Error(), IsError: true, Summary: "提问通道不可用"}
	}
	var reply workflow.AskUserReply
	if len(resp.Payload) > 0 {
		_ = json.Unmarshal(resp.Payload, &reply)
	}
	if resp.Declined {
		reply.Declined = true
	}
	if resp.Expired {
		reply.Expired = true
	}
	summary, text, status, cerr := workflow.CheckAskReply(norm, reply)
	if cerr != nil {
		return agent.ToolOutput{Content: cerr.Error(), IsError: true, Summary: "回答校验失败"}
	}
	detMap := map[string]any{
		"question": norm.Question,
		"reply":    reply,
		"status":   status,
	}
	if reply.Expired {
		if def, ok := workflow.ResolveAskUserDefaultOption(norm); ok {
			detMap["defaultOption"] = def.Label
		}
	}
	det, _ := json.Marshal(detMap)
	return agent.ToolOutput{
		Content: text,
		Status:  status,
		Summary: summary,
		Details: det,
	}
}

// submitPlanTool 将结构化计划落盘至 <scratchDir>/plans/ 并走 30 分钟非审批通道交由用户审核、Keep planning 复核或批准执行。
type submitPlanTool struct{}

// Definition 返回 submit_plan 工具的 JSON Schema 定义。
func (submitPlanTool) Definition() llm.ToolDefinition {
	return llm.ToolDefinition{
		Name:        "submit_plan",
		Description: "Submit a structured implementation plan (prefer goal + steps with detail_markdown and files; legacy title + plan Markdown also supported), save it to disk, and wait for user approval or Keep planning review.",
		InputSchema: workflow.SubmitPlanInputSchema(),
	}
}

// ReadOnly 返回 false，提交计划会触发人工审批与执行模式流转。
func (submitPlanTool) ReadOnly() bool { return false }

// Meta 返回 submit_plan 工具的系统提示词元信息。
func (submitPlanTool) Meta() prompt.ToolMeta {
	return prompt.ToolMeta{Name: "submit_plan", Kind: prompt.ToolKindWatch, Builtin: true}
}

// Execute 提交执行计划草案供用户审阅确认并阻塞等待审批结果。
func (submitPlanTool) Execute(ctx context.Context, tc *agent.ToolContext, raw json.RawMessage) agent.ToolOutput {
	var in workflow.PlanInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return agent.ToolOutput{Content: "Invalid submit_plan arguments: " + err.Error(), IsError: true, Summary: "submit_plan 参数无效"}
	}
	sessID, callID := "", ""
	if tc != nil {
		sessID, callID = tc.SessionID, tc.CallID
	}
	norm, baseline, err := workflow.NormalizePlanInput(in, sessID, callID)
	if err != nil {
		return agent.ToolOutput{Content: err.Error(), IsError: true, Summary: "计划内容为空"}
	}
	scratchDir := ""
	if tc != nil && len(tc.Scope.ScratchDirs) > 0 {
		scratchDir = tc.Scope.ScratchDirs[0]
	}
	planFile, err := workflow.WritePlanFile(scratchDir, "", norm.Title, norm.Plan, "", time.Now())
	if err != nil {
		return agent.ToolOutput{Content: "Failed to save plan file: " + err.Error(), IsError: true, Summary: "保存计划文件失败"}
	}
	baseline.PlanFile = planFile
	reqPayload, _ := json.Marshal(workflow.PlanRequestPayload{
		Title:  norm.Title,
		Plan:   norm.Plan,
		File:   planFile,
		PlanID: baseline.PlanID,
		Goal:   baseline.Goal,
		Steps:  workflow.ClonePlanSteps(baseline.Steps),
		Draft:  baseline.Clone(),
	})
	resp, err := tc.AskHuman(ctx, workflow.HumanRequest{
		Kind:    workflow.HumanKindPlan,
		Title:   norm.Title,
		Payload: reqPayload,
	})
	if err != nil {
		if ctx.Err() != nil {
			return agent.ToolOutput{Content: "已停止等待计划审批。", IsError: true, Status: "stopped", Summary: "已停止"}
		}
		return agent.ToolOutput{Content: "submit_plan failed: " + err.Error(), IsError: true, Summary: "计划审批通道不可用"}
	}

	var reply workflow.PlanReply
	if len(resp.Payload) > 0 {
		_ = json.Unmarshal(resp.Payload, &reply)
	}
	if resp.Declined {
		reply.Declined = true
	}
	if resp.Expired {
		reply.Expired = true
	}
	return settlePlanReply(ctx, tc, norm, baseline, planFile, reply)
}

func settlePlanReply(
	ctx context.Context,
	tc *agent.ToolContext,
	in workflow.PlanInput,
	baseline *workflow.UnifiedPlan,
	planFile string,
	reply workflow.PlanReply,
) agent.ToolOutput {
	settled := workflow.SettlePlanDecision(in, baseline, planFile, reply, time.Now())
	if settled.Expired || settled.Declined || settled.Action != workflow.PlanDecisionApprove {
		return agent.ToolOutput{
			Content: settled.Content,
			Status:  settled.Status,
			Summary: settled.Summary,
			Details: settled.DetailsJSON,
		}
	}

	if settled.NeedRewriteFile {
		if rewritten, err := workflow.WritePlanFile("", planFile, settled.FinalTitle, settled.FinalPlanBody, settled.Notes, time.Now()); err == nil {
			planFile = rewritten
			settled.Details.File = rewritten
			settled.DetailsJSON, _ = json.Marshal(settled.Details)
		}
	}

	if reply.Handoff {
		// 新会话执行：成功与否均必须 Terminate="done"，绝不在原会话续跑。
		if tc == nil || tc.LaunchPlanSession == nil {
			return agent.ToolOutput{
				Content:   "Failed to start handoff session for approved plan: launcher unavailable.",
				IsError:   true,
				Summary:   "新会话启动失败",
				Details:   settled.DetailsJSON,
				Terminate: "done",
			}
		}
		handoffPrompt := workflow.BuildHandoffPrompt(settled.FinalTitle, settled.FinalPlanBody, planFile, settled.Notes)
		newID, err := tc.LaunchPlanSession(ctx, workflow.PlanHandoffRequest{
			SourceSessionID: tc.SessionID,
			ToolCallID:      tc.CallID,
			Title:           settled.FinalTitle,
			Plan:            settled.FinalPlanBody,
			File:            planFile,
			Notes:           settled.Notes,
			ModelID:         reply.HandoffModel,
			Prompt:          handoffPrompt,
		})
		if err != nil {
			return agent.ToolOutput{
				Content:   "Approved plan handoff to new session failed: " + err.Error(),
				IsError:   true,
				Summary:   "新会话启动失败",
				Details:   settled.DetailsJSON,
				Terminate: "done",
			}
		}
		return agent.ToolOutput{
			Content:   fmt.Sprintf("Plan approved and handed off to new session %s (%s).", newID, filepath.ToSlash(planFile)),
			Summary:   "已转交新会话执行",
			Details:   settled.DetailsJSON,
			Terminate: "done",
		}
	}

	if tc != nil && tc.OnPlanApproved != nil {
		tc.OnPlanApproved(reply.EnableAuto)
	}
	return agent.ToolOutput{
		Content: settled.Content,
		Summary: settled.Summary,
		Details: settled.DetailsJSON,
	}
}
