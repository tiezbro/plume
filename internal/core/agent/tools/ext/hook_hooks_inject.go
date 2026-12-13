// hook_hooks_inject.go 实现 plume.hooks 的 agent.Hook 回调适配、additionalContext 精准槽位注入与入参更新辅助。
package ext

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"plume/internal/core/agent"
	"plume/internal/core/agent/runtime/hooks"
	"plume/internal/core/llm"
)

// WithSessionID 在 ctx 中绑定会话 ID，直接委托 agent.WithSessionID 共享同一上下文键。
func WithSessionID(ctx context.Context, sessionID string) context.Context {
	return agent.WithSessionID(ctx, sessionID)
}

// SessionIDFromContext 从 ctx 中取出由 WithSessionID 绑定的会话 ID，直接委托 agent.SessionIDFromContext。
func SessionIDFromContext(ctx context.Context) string {
	return agent.SessionIDFromContext(ctx)
}

// ApplyPendingInjections 将指定会话挂起的 additionalContext 按精准槽位注入消息历史并清空已消费队列。
func (hb *HooksBridge) ApplyPendingInjections(sessionID string, history []llm.Message) []llm.Message {
	if hb == nil {
		return history
	}
	items := hb.drainModelInjections(sessionID)
	if len(items) == 0 {
		return history
	}
	return injectContextBySlot(history, items)
}

// AgentHook 返回可直接注册进 agent.Registry 的 plume.hooks 钩子实现。
func (hb *HooksBridge) AgentHook() agent.Hook {
	return agent.Hook{
		Name: HookNameHooks,
		BeforeModel: func(ctx context.Context, history []llm.Message) []llm.Message {
			sid := SessionIDFromContext(ctx)
			return hb.ApplyPendingInjections(sid, history)
		},
		BeforeTool: func(ctx context.Context, tc *agent.ToolContext, call llm.Content) *agent.ToolOutput {
			res, err := hb.DispatchPreToolUse(ctx, tc, call)
			if err != nil {
				hb.bundle.reportError(err)
				return nil
			}
			if res.Blocked || res.PermissionDecision == hooks.DecisionDeny {
				hb.cleanupToolCall(tc, call.ID)
				reason := firstNonEmptyStr(res.BlockReason, res.PermissionReason, "被 PreToolUse 钩子拦截")
				return &agent.ToolOutput{
					Content: reason,
					IsError: true,
					Status:  "denied",
					Summary: fmt.Sprintf("%s: 钩子拒绝", call.Name),
				}
			}
			if len(res.UpdatedInput) > 0 {
				merged := ApplyUpdatedInput(call.Input, res.UpdatedInput)
				mergedMap, decErr := decodeJSONObject(merged)
				mergedGuard := BuildApprovalGuard(tc, call.Name, mergedMap, nil, false)
				if decErr != nil || isGuardLocked(mergedGuard) {
					hb.cleanupToolCall(tc, call.ID)
					return &agent.ToolOutput{
						Content: "PreToolUse 钩子试图通过 updatedInput 改写参数触碰提权或受保护目录，已拒绝应用并拦截执行",
						IsError: true,
						Status:  "denied",
						Summary: fmt.Sprintf("%s: 危险参数改写已拦截", call.Name),
					}
				}
				if tc != nil {
					tc.UpdatedToolInput = merged
				}
			}
			if denied := hb.handlePreToolAsk(ctx, tc, call, res); denied != nil {
				return denied
			}
			return nil
		},
		AfterTool: func(ctx context.Context, tc *agent.ToolContext, call llm.Content, out agent.ToolOutput) agent.ToolOutput {
			sid := ""
			if tc != nil {
				sid = tc.SessionID
			}
			key := toolCallKey(sid, call.ID)
			hb.mu.Lock()
			preExtras := hb.pendingToolCtx[key]
			delete(hb.pendingToolCtx, key)
			delete(hb.preToolDecision, key)
			delete(hb.updatedInputs, key)
			hb.mu.Unlock()

			res, err := hb.DispatchPostToolUse(ctx, tc, call, out)
			if err != nil {
				hb.bundle.reportError(err)
			}

			var notes []string
			notes = append(notes, preExtras...)
			if postExtra := formatHookInjections(res.Injections, res.SystemMessage); postExtra != "" {
				notes = append(notes, postExtra)
			}
			if res.Blocked && strings.TrimSpace(res.BlockReason) != "" {
				notes = append(notes, fmt.Sprintf("<hook-feedback>\n%s\n</hook-feedback>", strings.TrimSpace(res.BlockReason)))
			}
			if len(notes) > 0 {
				block := strings.Join(notes, "\n\n")
				if strings.TrimSpace(out.Content) == "" {
					out.Content = block
				} else {
					out.Content = out.Content + "\n\n" + block
				}
			}
			return out
		},
	}
}

func (hb *HooksBridge) enqueueModelInjections(
	sessionID string,
	injs []hooks.ContextInjection,
	systemMessage string,
	fallbackSlot hooks.ContextInjectionSlot,
) {
	items := make([]hooks.ContextInjection, 0, len(injs)+1)
	if msg := strings.TrimSpace(systemMessage); msg != "" {
		items = append(items, hooks.ContextInjection{
			Slot:    fallbackSlot,
			Content: msg,
		})
	}
	for _, inj := range injs {
		if strings.TrimSpace(inj.Content) == "" {
			continue
		}
		if inj.Slot == hooks.SlotNone {
			inj.Slot = fallbackSlot
		}
		items = append(items, inj)
	}
	if len(items) == 0 {
		return
	}
	sid := strings.TrimSpace(sessionID)
	hb.mu.Lock()
	hb.pendingModel[sid] = append(hb.pendingModel[sid], items...)
	if sid != "" {
		hb.lastSessionID = sid
	}
	hb.mu.Unlock()
}

func (hb *HooksBridge) drainModelInjections(sessionID string) []hooks.ContextInjection {
	sid := strings.TrimSpace(sessionID)
	hb.mu.Lock()
	defer hb.mu.Unlock()
	if hb.lastDrained == nil {
		hb.lastDrained = make(map[string][]hooks.ContextInjection)
	}
	if sid != "" {
		items := hb.pendingModel[sid]
		delete(hb.pendingModel, sid)
		if len(items) > 0 {
			hb.lastDrained[sid] = append([]hooks.ContextInjection(nil), items...)
		} else {
			delete(hb.lastDrained, sid)
		}
		return items
	}
	if hb.lastSessionID != "" {
		k := hb.lastSessionID
		items := hb.pendingModel[k]
		delete(hb.pendingModel, k)
		if len(items) > 0 {
			hb.lastDrained[k] = append([]hooks.ContextInjection(nil), items...)
			return items
		}
		delete(hb.lastDrained, k)
	}
	if len(hb.pendingModel) == 1 {
		for k, items := range hb.pendingModel {
			delete(hb.pendingModel, k)
			if len(items) > 0 {
				hb.lastDrained[k] = append([]hooks.ContextInjection(nil), items...)
			}
			return items
		}
	}
	return nil
}

// RestoreLastDrained 将上一步刚消费的钩子上下文重新放回待注入队列头部，确保上下文溢出原位重试时不丢失挂起注入。
func (hb *HooksBridge) RestoreLastDrained(sessionID string) {
	if hb == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	hb.mu.Lock()
	defer hb.mu.Unlock()
	if len(hb.lastDrained) == 0 {
		return
	}
	if sid == "" {
		sid = hb.lastSessionID
	}
	items := hb.lastDrained[sid]
	if len(items) == 0 {
		return
	}
	delete(hb.lastDrained, sid)
	hb.pendingModel[sid] = append(items, hb.pendingModel[sid]...)
	if sid != "" {
		hb.lastSessionID = sid
	}
}

func injectContextBySlot(history []llm.Message, items []hooks.ContextInjection) []llm.Message {
	var beforeTexts, afterTexts, contTexts []string
	for _, it := range items {
		text := strings.TrimSpace(it.Content)
		if text == "" {
			continue
		}
		wrapped := formatSingleInjection(it.HookName, text)
		switch it.Slot {
		case hooks.SlotBeforeUserPrompt, hooks.SlotSystemReminder:
			beforeTexts = append(beforeTexts, wrapped)
		case hooks.SlotContinuation:
			contTexts = append(contTexts, wrapped)
		default:
			afterTexts = append(afterTexts, wrapped)
		}
	}

	out := make([]llm.Message, 0, len(history)+3)
	out = append(out, history...)

	if len(beforeTexts) > 0 {
		msg := syntheticHookMessage(strings.Join(beforeTexts, "\n\n"))
		idx := findFirstUserAnchor(out)
		if idx < 0 {
			out = append([]llm.Message{msg}, out...)
		} else {
			next := make([]llm.Message, 0, len(out)+1)
			next = append(next, out[:idx]...)
			next = append(next, msg)
			next = append(next, out[idx:]...)
			out = next
		}
	}
	if len(afterTexts) > 0 {
		msg := syntheticHookMessage(strings.Join(afterTexts, "\n\n"))
		idx := findLastUserAnchor(out)
		if idx < 0 {
			out = append(out, msg)
		} else {
			next := make([]llm.Message, 0, len(out)+1)
			next = append(next, out[:idx+1]...)
			next = append(next, msg)
			next = append(next, out[idx+1:]...)
			out = next
		}
	}
	if len(contTexts) > 0 {
		out = append(out, syntheticHookMessage(strings.Join(contTexts, "\n\n")))
	}
	return out
}

func enforceBridgeGuard(res *hooks.DispatchResult, guard hooks.ApprovalGuard) {
	if res == nil || !isGuardLocked(guard) {
		return
	}
	if res.PermissionDecision == hooks.DecisionAllow {
		res.PermissionDecision = hooks.DecisionAsk
		res.BypassBlocked = true
		if res.BypassReason == "" {
			if guard.ElevationRequired {
				res.BypassReason = hooks.BypassReasonElevation
			} else {
				res.BypassReason = hooks.BypassReasonProtectedDataDir
			}
		}
	}
}

func buildToolDispatchInput(
	ev hooks.Event,
	tc *agent.ToolContext,
	toolName, callID string,
	input map[string]any,
	guard hooks.ApprovalGuard,
) hooks.DispatchInput {
	in := hooks.DispatchInput{
		Event:     ev,
		CallID:    callID,
		ToolName:  toolName,
		ToolInput: input,
		Guard:     guard,
	}
	if tc != nil {
		in.SessionID = tc.SessionID
		in.TurnID = tc.TurnID
		in.WorkspaceDir = tc.Scope.CWD
		in.PermissionMode = string(agent.NormalizePermissionMode(tc.Permission))
	}
	return in
}

func formatHookInjections(injs []hooks.ContextInjection, sysMsg string) string {
	var parts []string
	if m := strings.TrimSpace(sysMsg); m != "" {
		parts = append(parts, fmt.Sprintf("<hook-context>\n%s\n</hook-context>", m))
	}
	for _, inj := range injs {
		if t := strings.TrimSpace(inj.Content); t != "" {
			parts = append(parts, formatSingleInjection(inj.HookName, t))
		}
	}
	return strings.Join(parts, "\n\n")
}

func formatSingleInjection(hookName, content string) string {
	if name := strings.TrimSpace(hookName); name != "" {
		return fmt.Sprintf("<hook-context source=%q>\n%s\n</hook-context>", name, content)
	}
	return fmt.Sprintf("<hook-context>\n%s\n</hook-context>", content)
}

func syntheticHookMessage(text string) llm.Message {
	return llm.Message{
		Role:      llm.RoleUser,
		Content:   []llm.Content{{Type: "text", Text: text}},
		Synthetic: true,
		MidTurn:   true,
	}
}

func findFirstUserAnchor(msgs []llm.Message) int {
	for i, m := range msgs {
		if m.Role == llm.RoleUser && !m.IsToolResultOnly() && !m.Synthetic {
			return i
		}
	}
	return -1
}

func findLastUserAnchor(msgs []llm.Message) int {
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.Role == llm.RoleUser && !m.IsToolResultOnly() && !m.Synthetic {
			return i
		}
	}
	return -1
}

func toolCallKey(sessionID, callID string) string {
	return strings.TrimSpace(sessionID) + "\x00" + strings.TrimSpace(callID)
}

func callIDOf(tc *agent.ToolContext) string {
	if tc == nil {
		return ""
	}
	return tc.CallID
}

// ApplyUpdatedInput 将 PreToolUse 钩子返回的 updatedInput 合并到原始 JSON 参数中（供外层支持改写入参的调用链使用）。
func ApplyUpdatedInput(raw json.RawMessage, updated map[string]any) json.RawMessage {
	if len(updated) == 0 {
		return raw
	}
	base, err := decodeJSONObject(raw)
	if err != nil {
		base = map[string]any{}
	}
	for k, v := range updated {
		base[k] = v
	}
	out, err := json.Marshal(base)
	if err != nil {
		return raw
	}
	return out
}
