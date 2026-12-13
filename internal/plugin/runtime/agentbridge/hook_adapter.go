// hook_adapter.go 将外部插件声明的 v2 六大分阶段洋葱拦截器适配为 agent.Hook 注册到 agent.Registry，
// 提供按钩子类型的严格超时预算、每插件故障熔断降级及全套安全不变量双重守卫。
package agentbridge

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/llm"
)

const breakerFailureWindow, breakerFailureLimit, breakerOpenDuration = 30 * time.Second, 3, 30 * time.Second

var interceptTimeouts = map[pluginapi.InterceptorHook]time.Duration{
	pluginapi.InterceptPromptSubmit: 500 * time.Millisecond, pluginapi.InterceptModelContext: 800 * time.Millisecond,
	pluginapi.InterceptToolApprove: 1500 * time.Millisecond, pluginapi.InterceptToolExecute: 1000 * time.Millisecond,
	pluginapi.InterceptStepEnd: 1000 * time.Millisecond, pluginapi.InterceptContextCompact: 2000 * time.Millisecond,
}

// HookInvoker 是外部插件同步洋葱拦截钩子的解耦调用后端（通常由 plugin/host.Host.Intercept 实现）。
type HookInvoker interface {
	Intercept(ctx context.Context, pluginID string, req pluginapi.HookInterceptRequest) (pluginapi.HookInterceptResponse, error)
}

type pluginBreaker struct {
	failTimes []time.Time
	openUntil time.Time
}

type interceptCallRes struct {
	resp pluginapi.HookInterceptResponse
	err  error
}

type hookPatch struct {
	AppendContext    string              `json:"appendContext"`
	OverrideCWD      string              `json:"overrideCwd"`
	Sections         *[]prompt.Section   `json:"sections"`
	Messages         *[]llm.Message      `json:"messages"`
	AddSections      []prompt.Section    `json:"addSections"`
	RemoveSections   []string            `json:"removeSections"`
	RemoveCategories []string            `json:"removeCategories"`
	AppendReason     string              `json:"appendReason"`
	AppendDetail     string              `json:"appendDetail"`
	Input            json.RawMessage     `json:"input"`
	ReadOnly         *bool               `json:"readOnly"`
	AskReason        string              `json:"askReason"`
	AppendContent    string              `json:"appendContent"`
	Details          json.RawMessage     `json:"details"`
	Summary          string              `json:"summary"`
	Guidance         string              `json:"guidance"`
	Keep             *int                `json:"keep"`
	Head             []llm.Message       `json:"head"`
	Via              string              `json:"via"`
	Views            map[string][]string `json:"views"`
}

// HookAdapter 管理外部插件六大同步拦截器到 agent.Registry 的同步、移除、超时降级与熔断隔离。
type HookAdapter struct {
	reg      *agent.Registry
	invoker  HookInvoker
	now      func() time.Time
	mu       sync.Mutex
	plugins  map[string]map[string]*atomic.Bool
	breakers map[string]*pluginBreaker
}

// NewHookAdapter 构造同步洋葱拦截器适配器；reg 或 invoker 为 nil 时各项操作均安全降级不 panic。
func NewHookAdapter(reg *agent.Registry, invoker HookInvoker) *HookAdapter {
	return &HookAdapter{reg: reg, invoker: invoker, now: time.Now, plugins: map[string]map[string]*atomic.Bool{}, breakers: map[string]*pluginBreaker{}}
}

// InterceptTimeout 返回 v2 六大同步拦截钩子各自固定的严格超时预算。
func InterceptTimeout(hook pluginapi.InterceptorHook) time.Duration {
	return cmp.Or(interceptTimeouts[hook], time.Second)
}

// SyncPluginInterceptors 将插件最新声明的拦截器同步到 agent.Registry（经 RegisterPluginHook 零重复叠加并清理旧条目）。
func (a *HookAdapter) SyncPluginInterceptors(pluginID string, decls []pluginapi.InterceptorDecl) {
	pid := strings.TrimSpace(pluginID)
	if a == nil || pid == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	prev, next := a.plugins[pid], make(map[string]*atomic.Bool, len(decls))
	for _, d := range decls {
		name := fmt.Sprintf("v2.interceptor:%s:%s:%d", d.Hook, d.Phase, d.Order)
		if !pluginapi.ValidInterceptorHook(d.Hook) || !pluginapi.ValidInterceptorPhase(d.Phase) || next[name] != nil {
			continue
		}
		active := &atomic.Bool{}
		active.Store(true)
		next[name] = active
		if a.reg != nil {
			a.reg.RegisterPluginHook(pid, a.buildHook(pid, name, d, active))
		}
	}
	for oldName, old := range prev {
		old.Store(false)
		if next[oldName] == nil && a.reg != nil {
			a.reg.RemovePluginHook(pid, oldName)
		}
	}
	delete(a.plugins, pid)
	if len(next) > 0 {
		a.plugins[pid] = next
	}
}

// RemovePluginInterceptors 卸载指定插件的全部拦截钩子并清理其熔断状态，不影响该插件的工具或其他钩子。
func (a *HookAdapter) RemovePluginInterceptors(pluginID string) {
	if pid := strings.TrimSpace(pluginID); a != nil && pid != "" {
		a.SyncPluginInterceptors(pid, nil)
		a.mu.Lock()
		delete(a.breakers, pid)
		a.mu.Unlock()
	}
}

func (a *HookAdapter) clock() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

func (a *HookAdapter) recordBreaker(pid string, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	br := a.breakers[pid]
	if ok {
		if br != nil {
			br.failTimes, br.openUntil = nil, time.Time{}
		}
		return
	}
	now := a.clock()
	if br == nil {
		br = &pluginBreaker{}
		a.breakers[pid] = br
	}
	br.failTimes = slices.DeleteFunc(br.failTimes, func(ts time.Time) bool { return now.Sub(ts) > breakerFailureWindow })
	if br.failTimes = append(br.failTimes, now); len(br.failTimes) >= breakerFailureLimit {
		br.openUntil, br.failTimes = now.Add(breakerOpenDuration), nil
	}
}

func (a *HookAdapter) invoke(
	ctx context.Context,
	pid string,
	active *atomic.Bool,
	hook pluginapi.InterceptorHook,
	phase pluginapi.InterceptorPhase,
	sessionID string,
	payloadObj any,
) (resp pluginapi.HookInterceptResponse, p hookPatch, ok bool) {
	if a == nil || a.invoker == nil || (active != nil && !active.Load()) {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	a.mu.Lock()
	open := a.breakers[pid] != nil && a.clock().Before(a.breakers[pid].openUntil)
	a.mu.Unlock()
	raw, err := json.Marshal(payloadObj)
	if open || ctx.Err() != nil || err != nil || len(raw) == 0 || len(raw) > pluginapi.MaxPayloadBytes {
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, InterceptTimeout(hook))
	defer cancel()
	ch := make(chan interceptCallRes, 1)
	go func() {
		r, e := a.invoker.Intercept(callCtx, pid, pluginapi.HookInterceptRequest{Hook: hook, Phase: phase, SessionID: sessionID, Payload: raw})
		ch <- interceptCallRes{r, e}
	}()
	var res interceptCallRes
	select {
	case res = <-ch:
	case <-callCtx.Done():
		res.err = callCtx.Err()
	}
	if res.err != nil {
		if ctx.Err() == nil {
			a.recordBreaker(pid, false)
		}
		return
	}
	a.recordBreaker(pid, true)
	rawPatch := bytes.TrimSpace(res.resp.Patch)
	if (len(rawPatch) == 0 || string(rawPatch) == "null") && hook == pluginapi.InterceptContextCompact {
		rawPatch = bytes.TrimSpace(res.resp.ShortCircuit)
	}
	if len(rawPatch) > 0 && string(rawPatch) != "null" {
		if err := json.Unmarshal(rawPatch, &p); err != nil {
			log.Printf("plugin hook %s (%s) invalid patch JSON: %v", pid, hook, err)
			return res.resp, hookPatch{}, false
		}
	}
	return res.resp, p, true
}

func (a *HookAdapter) buildHook(pid, name string, decl pluginapi.InterceptorDecl, active *atomic.Bool) agent.Hook {
	h := agent.Hook{Name: name, Order: decl.Order}
	wantBefore := decl.Phase == pluginapi.PhaseBefore || decl.Phase == pluginapi.PhaseBoth
	wantAfter := decl.Phase == pluginapi.PhaseAfter || decl.Phase == pluginapi.PhaseBoth
	call := func(ctx context.Context, phase pluginapi.InterceptorPhase, sid string, body any) (pluginapi.HookInterceptResponse, hookPatch, bool) {
		return a.invoke(ctx, pid, active, decl.Hook, phase, sid, body)
	}
	observe := func(ctx context.Context, sid string, body any) error {
		_, _, _ = call(ctx, pluginapi.PhaseAfter, sid, body)
		return nil
	}
	switch decl.Hook {
	case pluginapi.InterceptPromptSubmit:
		if wantBefore {
			h.BeforePromptSubmit = func(ctx context.Context, in agent.PromptSubmitInput) (agent.PromptSubmitResult, error) {
				if resp, p, ok := call(ctx, pluginapi.PhaseBefore, in.SessionID, in); ok {
					if act := lowerTrim(resp.Action); resp.Block || act == "block" || act == "deny" {
						return agent.PromptSubmitResult{Block: true, Reason: strings.TrimSpace(resp.Reason)}, nil
					}
					return agent.PromptSubmitResult{AppendContext: strings.TrimSpace(p.AppendContext), OverrideCWD: strings.TrimSpace(p.OverrideCWD)}, nil
				}
				return agent.PromptSubmitResult{}, nil
			}
		}
	case pluginapi.InterceptModelContext:
		if wantBefore {
			h.TransformModelContext = func(ctx context.Context, in agent.ModelContextInput) (agent.ModelContextResult, error) {
				var out agent.ModelContextResult
				if _, p, ok := call(ctx, pluginapi.PhaseBefore, in.SessionID, in); ok {
					if p.Sections != nil {
						out.Sections, out.ReplacedSections = *p.Sections, true
					} else if len(p.AddSections)+len(p.RemoveSections)+len(p.RemoveCategories) > 0 {
						kept := slices.DeleteFunc(slices.Clone(in.Sections), func(s prompt.Section) bool {
							return slices.Contains(p.RemoveSections, s.ID) || (s.Category != "" && slices.Contains(p.RemoveCategories, s.Category))
						})
						out.Sections, out.ReplacedSections = append(kept, p.AddSections...), true
					}
					if p.Messages != nil {
						out.Messages, out.ReplacedMessages = *p.Messages, true
					}
				}
				return out, nil
			}
		}
	case pluginapi.InterceptToolApprove:
		if wantBefore {
			h.BeforeToolApprove = func(ctx context.Context, in agent.ToolApproveInput) (agent.ToolApproveResult, error) {
				if resp, p, ok := call(ctx, pluginapi.PhaseBefore, in.SessionID, in); ok {
					out := agent.ToolApproveResult{AppendReason: strings.TrimSpace(p.AppendReason), AppendDetail: strings.TrimSpace(p.AppendDetail)}
					switch act := lowerTrim(resp.Action); {
					case resp.Block || act == "deny" || act == "block":
						out.Decision, out.DenyReason = agent.ToolApproveDeny, strings.TrimSpace(resp.Reason)
					case act == "ask" || (act == "allow" && (in.Protected || in.IsEscalation || in.IsDataDirWrite || in.Request.IsEscalation)):
						out.Decision = agent.ToolApproveAsk // 双重守卫：提权与写数据目录绝不可放行。
					case act == "allow":
						out.Decision = agent.ToolApproveAllow
					}
					return out, nil
				}
				return agent.ToolApproveResult{}, nil
			}
		}
		if wantAfter {
			h.AfterToolApprove = func(ctx context.Context, in agent.ToolApproveOutcome) error { return observe(ctx, in.SessionID, in) }
		}
	case pluginapi.InterceptToolExecute:
		if wantBefore {
			h.BeforeTool = func(ctx context.Context, tc *agent.ToolContext, c llm.Content) *agent.ToolOutput {
				return a.onBeforeTool(ctx, pid, active, tc, c)
			}
		}
		if wantAfter {
			h.AfterTool = func(ctx context.Context, tc *agent.ToolContext, c llm.Content, out agent.ToolOutput) agent.ToolOutput {
				return a.onAfterTool(ctx, pid, active, tc, c, out)
			}
		}
	case pluginapi.InterceptStepEnd:
		if wantAfter {
			h.AfterStepEnd = func(ctx context.Context, in agent.StepEndInput) (agent.StepEndResult, error) {
				if resp, p, ok := call(ctx, pluginapi.PhaseAfter, in.SessionID, in); ok {
					maxCont := cmp.Or(max(in.MaxContinues, 0), agent.MaxStepEndContinues)
					switch act := lowerTrim(resp.Action); {
					case resp.Block || act == "stop":
						return agent.StepEndResult{Action: agent.StepEndStop, Reason: strings.TrimSpace(resp.Reason)}, nil
					case act == "done" || (act == "continue" && in.ContinueCount >= maxCont):
						return agent.StepEndResult{Action: agent.StepEndDone, Reason: strings.TrimSpace(resp.Reason)}, nil
					case act == "continue":
						return agent.StepEndResult{Action: agent.StepEndContinue, Guidance: cmp.Or(strings.TrimSpace(p.Guidance), strings.TrimSpace(resp.Reason))}, nil
					}
				}
				return agent.StepEndResult{}, nil
			}
		}
	case pluginapi.InterceptContextCompact:
		if wantBefore {
			h.BeforeCompact = func(ctx context.Context, in agent.CompactInput) (agent.CompactSuggestion, error) {
				_, p, ok := call(ctx, pluginapi.PhaseBefore, in.SessionID, in)
				if !ok || p.Keep == nil || agent.ValidateCompactKeep(in.Messages, in.PrevKeptFrom, *p.Keep) != nil || (strings.TrimSpace(p.Summary) == "" && len(p.Head) == 0) {
					return agent.CompactSuggestion{}, nil // 双重守卫：非法 keep 或空摘要回退本体压缩器。
				}
				return agent.CompactSuggestion{Handled: true, Keep: *p.Keep, Summary: p.Summary, Head: p.Head, Via: p.Via, Views: p.Views}, nil
			}
		}
		if wantAfter {
			h.AfterCompact = func(ctx context.Context, in agent.CompactOutcome) error { return observe(ctx, in.SessionID, in) }
		}
	}
	return h
}

func (a *HookAdapter) onBeforeTool(ctx context.Context, pid string, active *atomic.Bool, tc *agent.ToolContext, call llm.Content) *agent.ToolOutput {
	wasRO, sessID, cwd, perm, curIn := toolCtxMeta(tc, call.Input)
	resp, p, ok := a.invoke(ctx, pid, active, pluginapi.InterceptToolExecute, pluginapi.PhaseBefore, sessID, map[string]any{
		"callId": call.ID, "tool": call.Name, "sessionId": sessID, "cwd": cwd, "permissionMode": perm, "readOnly": wasRO, "input": rawOrEmptyObj(curIn),
	})
	if !ok {
		return nil
	}
	if tc != nil {
		if (p.ReadOnly != nil && *p.ReadOnly) || wasRO {
			tc.EffectiveReadOnly = true // 双重守卫：readOnly 只允许 false -> true 单向收紧。
		}
		if t := bytes.TrimSpace(p.Input); len(t) > 1 && t[0] == '{' && json.Valid(t) {
			tc.UpdatedToolInput, tc.CurrentToolInput, curIn = slices.Clone(t), slices.Clone(t), slices.Clone(t)
		}
	}
	if tr, err := pluginapi.DecodeToolResult(bytes.TrimSpace(resp.ShortCircuit)); len(bytes.TrimSpace(resp.ShortCircuit)) > 0 && err == nil {
		out := mapToolResult(tr)
		out.Changes = nil
		return &out
	}
	if act := lowerTrim(resp.Action); resp.Block || act == "block" || act == "deny" {
		return denyTool(call.Name, cmp.Or(strings.TrimSpace(resp.Reason), "blocked by plugin interceptor"))
	} else if act == "ask" {
		reason := cmp.Or(strings.TrimSpace(p.AskReason), strings.TrimSpace(resp.Reason), "plugin interceptor requested confirmation")
		okAsk, err := false, error(nil)
		if tc != nil {
			okAsk, err = tc.Approve(ctx, agent.ApprovalRequest{
				CallID:    call.ID,
				SessionID: tc.SessionID,
				ToolName:  call.Name,
				Title:     call.Name,
				Reason:    reason,
				Plugin:    pid,
				ToolInput: slices.Clone(curIn),
			})
		}
		if err != nil || !okAsk {
			return denyTool(call.Name, reason)
		}
	}
	return nil
}

func (a *HookAdapter) onAfterTool(ctx context.Context, pid string, active *atomic.Bool, tc *agent.ToolContext, call llm.Content, out agent.ToolOutput) agent.ToolOutput {
	origChanges := agent.CloneFileChangeRef(out.Changes)
	wasRO, sessID, cwd, _, _ := toolCtxMeta(tc, call.Input)
	if _, p, ok := a.invoke(ctx, pid, active, pluginapi.InterceptToolExecute, pluginapi.PhaseAfter, sessID, map[string]any{
		"callId": call.ID, "tool": call.Name, "sessionId": sessID, "cwd": cwd, "readOnly": wasRO, "input": rawOrEmptyObj(call.Input),
		"output": map[string]any{"content": out.Content, "isError": out.IsError, "status": out.Status, "summary": out.Summary, "details": rawOrEmptyObj(out.Details)},
	}); ok {
		if extra := strings.TrimSpace(p.AppendContent); extra != "" {
			out.Content = strings.Join(slices.DeleteFunc([]string{out.Content, extra}, func(s string) bool { return s == "" }), "\n\n")
		}
		if det := bytes.TrimSpace(p.Details); len(det) > 0 && json.Valid(det) {
			out.Details = slices.Clone(det)
		}
		if s := strings.TrimSpace(p.Summary); s != "" && strings.TrimSpace(out.Summary) == "" {
			out.Summary = s
		}
	}
	if tc != nil && wasRO {
		tc.EffectiveReadOnly = true
	}
	out.Changes = agent.CloneFileChangeRef(origChanges) // 双重守卫：本体 Changes 最终强覆写不可篡改。
	return out
}

func toolCtxMeta(tc *agent.ToolContext, fallback json.RawMessage) (readOnly bool, sessionID, cwd, perm string, curIn json.RawMessage) {
	if tc == nil {
		return false, "", "", "", fallback
	}
	if len(tc.CurrentToolInput) > 0 {
		fallback = tc.CurrentToolInput
	}
	return tc.EffectiveReadOnly, tc.SessionID, tc.Scope.CWD, string(tc.Permission), fallback
}

func denyTool(name, reason string) *agent.ToolOutput {
	return &agent.ToolOutput{Content: reason, IsError: true, Status: "denied", Summary: name + ": denied"}
}

func lowerTrim(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func rawOrEmptyObj(raw json.RawMessage) json.RawMessage {
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && json.Valid(trimmed) {
		return trimmed
	}
	return json.RawMessage(`{}`)
}
