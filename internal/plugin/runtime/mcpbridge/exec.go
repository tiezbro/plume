// exec.go 封装 MCP 回合执行上下文派生、直接钩子回退管线、入参归一化与 ToolOutput 协议映射。
package mcpbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"

	"plume/internal/core/agent"
	"plume/internal/core/llm"
)

type activeTurn struct {
	turnID             string
	pluginID           string
	isTopLevel         bool
	readOnly           bool
	initialEffReadOnly bool
	planMode           bool
	// planUnlocked 与 planAutoPerm 由 OnPlanApproved 原子置位，避免多协程并发改写共享 *agent.ToolContext。
	planUnlocked atomic.Bool
	planAutoPerm atomic.Bool
	nativeTools  []string
	// toolCtx 是 BindTurn 时冻结的只读模板副本，发布后绝不原地改写其字段。
	toolCtx    *agent.ToolContext
	turnCtx    context.Context
	turnCancel context.CancelFunc
}

func (t *activeTurn) effectiveReadOnly() bool {
	if t == nil {
		return false
	}
	if t.planUnlocked.Load() {
		return false
	}
	return t.initialEffReadOnly
}

const externalPlanApprovedContinuationNote = "Note: The user approved this plan for the current session. Wrap up this read-only planning turn briefly without attempting file edits yet; the host will immediately start a writable execution turn so you can implement the approved plan."

func appendExternalPlanApprovedNote(content string) string {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return externalPlanApprovedContinuationNote
	}
	return trimmed + "\n\n" + externalPlanApprovedContinuationNote
}

func (t *activeTurn) filterOptions(base agent.SessionToolFilter, readOnly bool) ToolFilterOptions {
	if t == nil {
		return ToolFilterOptions{Base: base, ReadOnly: readOnly}
	}
	return ToolFilterOptions{
		Base:        base,
		IsTopLevel:  t.isTopLevel,
		ReadOnly:    readOnly,
		PlanMode:    t.planMode,
		NativeTools: t.nativeTools,
	}
}

func (t *activeTurn) cancel() {
	if t != nil && t.turnCancel != nil {
		t.turnCancel()
	}
}

func deriveTurnExecContext(reqCtx, turnCtx context.Context) (context.Context, context.CancelFunc) {
	if turnCtx == nil {
		return reqCtx, func() {}
	}
	ctx, cancel := context.WithCancel(turnCtx)
	stop := context.AfterFunc(reqCtx, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

func executeDirectWithHooks(
	ctx context.Context,
	reg *agent.Registry,
	tool agent.Tool,
	tc *agent.ToolContext,
	name string,
	argsRaw json.RawMessage,
	planSubmitAllowed bool,
) agent.ToolOutput {
	if ctx.Err() != nil {
		return agent.ToolOutput{Content: "tool execution cancelled", IsError: true, Status: "stopped"}
	}
	var hooks []agent.Hook
	if reg != nil {
		hooks = reg.Hooks()
	}
	call := llm.Content{Type: "tool_use", ID: tc.CallID, Name: name, Input: argsRaw}
	for _, h := range hooks {
		if h.BeforeTool == nil {
			continue
		}
		if len(tc.UpdatedToolInput) > 0 {
			call.Input, tc.CurrentToolInput = tc.UpdatedToolInput, tc.UpdatedToolInput
		}
		wasRO := tc.EffectiveReadOnly
		override := h.BeforeTool(ctx, tc, call)
		if wasRO && !tc.EffectiveReadOnly {
			tc.EffectiveReadOnly = true
		}
		if override != nil {
			return *override
		}
	}
	in := argsRaw
	if len(tc.UpdatedToolInput) > 0 {
		in, call.Input, tc.CurrentToolInput = tc.UpdatedToolInput, tc.UpdatedToolInput, tc.UpdatedToolInput
	}
	if tc.EffectiveReadOnly && !isToolCallReadOnlyAllowed(tool, in) && !planSubmitAllowed {
		return agent.ToolOutput{Content: fmt.Sprintf("tool %q is denied in read-only mode", name), IsError: true, Status: "denied"}
	}
	out := tool.Execute(ctx, tc, in)
	for i := len(hooks) - 1; i >= 0; i-- {
		if hooks[i].AfterTool == nil {
			continue
		}
		wasRO := tc.EffectiveReadOnly
		out = hooks[i].AfterTool(ctx, tc, call, out)
		if wasRO && !tc.EffectiveReadOnly {
			tc.EffectiveReadOnly = true
		}
	}
	return out
}

func isToolCallReadOnlyAllowed(tool agent.Tool, argsRaw json.RawMessage) bool {
	if tool == nil {
		return false
	}
	if aware, ok := tool.(agent.InputAwareReadOnlyTool); ok {
		return aware.ReadOnlyForInput(argsRaw)
	}
	return tool.ReadOnly()
}

func normalizeToolArguments(raw json.RawMessage) (json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return json.RawMessage("{}"), true
	}
	if trimmed[0] != '{' {
		return nil, false
	}
	return bytes.Clone(trimmed), true
}

func toolOutputToMCPResult(out agent.ToolOutput) mcpCallToolResult {
	blocks := make([]any, 0, 1+len(out.Images))
	if out.Content != "" {
		blocks = append(blocks, mcpTextContent{Type: "text", Text: out.Content})
	}
	for _, img := range out.Images {
		data := strings.TrimSpace(img.Data)
		if data == "" {
			continue
		}
		mime := strings.TrimSpace(img.MediaType)
		if mime == "" {
			mime = "image/png"
		}
		blocks = append(blocks, mcpImageContent{Type: "image", Data: data, MimeType: mime})
	}
	if len(blocks) == 0 {
		blocks = append(blocks, mcpTextContent{Type: "text", Text: ""})
	}
	return mcpCallToolResult{
		Content: blocks,
		IsError: out.IsError || out.Status == "denied",
	}
}
