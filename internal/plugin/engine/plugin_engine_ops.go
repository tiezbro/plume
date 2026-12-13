// plugin_engine_ops.go 实现 PluginTurnEngine 的插话、取消、压缩、单次文本生成、会话生命周期同步以及 MCP 桥接线辅助。
package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/agent"
	"plume/internal/core/session"
	"plume/internal/plugin/runtime/mcpbridge"
)

// SteerTurn 向运行中的外部引擎回合发送插话指令。
func (e *PluginTurnEngine) SteerTurn(ctx context.Context, sessionID, turnID, prompt string) error {
	if e == nil || e.cfg.Runner == nil {
		return errors.New("plugin engine runner unavailable")
	}
	pluginID, engineID, ok := e.resolveTarget()
	if !ok {
		return fmt.Errorf("plugin engine provider %q not found", e.cfg.AgentID)
	}
	accepted, msg, err := e.cfg.Runner.SteerEngineTurn(cmp.Or(ctx, context.Background()), pluginID, pluginapi.EngineTurnSteerRequest{
		TurnID:    strings.TrimSpace(turnID),
		SessionID: strings.TrimSpace(sessionID),
		EngineID:  engineID,
		Text:      prompt,
	})
	if err != nil {
		return err
	}
	if !accepted {
		return errors.New(cmp.Or(strings.TrimSpace(msg), "engine rejected steer"))
	}
	return nil
}

// CancelTurn 向外部引擎发送中止指定回合的通知。
func (e *PluginTurnEngine) CancelTurn(_ context.Context, sessionID, turnID string) error {
	if e == nil || e.cfg.Runner == nil {
		return errors.New("plugin engine runner unavailable")
	}
	pluginID, _, ok := e.resolveTarget()
	if !ok {
		return fmt.Errorf("plugin engine provider %q not found", e.cfg.AgentID)
	}
	return e.cfg.Runner.CancelEngineTurn(pluginID, strings.TrimSpace(turnID), strings.TrimSpace(sessionID), "cancelled")
}

// CompactSession 通过外部引擎 action="compact" 发起原生上下文压缩。
func (e *PluginTurnEngine) CompactSession(ctx context.Context, req CompactRequest) (CompactResult, error) {
	if e == nil || e.cfg.Runner == nil {
		return CompactResult{}, errors.New("plugin engine runner unavailable")
	}
	sid := strings.TrimSpace(req.SessionID)
	if sid == "" {
		return CompactResult{}, errors.New("session id is empty")
	}
	pluginID, engineID, ok := e.resolveTarget()
	if !ok {
		return CompactResult{}, fmt.Errorf("plugin engine provider %q not found", cmp.Or(e.cfg.AgentID, e.cfg.Model.ProviderID))
	}
	ctx = cmp.Or(ctx, context.Background())
	store := e.resolveStore(nil)
	cwd := strings.TrimSpace(req.CWD)
	if cwd == "" && store != nil {
		if sum, err := store.Get(ctx, sid); err == nil {
			cwd = sum.CWD
		}
	}
	trimmedNote := strings.TrimSpace(req.Note)
	promptText := "/compact"
	if trimmedNote != "" {
		promptText = "/compact " + trimmedNote
	}
	turnID := NextTurnID("eng-cmp", sid)
	turnReq := pluginapi.EngineTurnRequest{
		TurnID: turnID, SessionID: sid, EngineID: engineID,
		ModelID: cmp.Or(strings.TrimSpace(req.ModelID), e.cfg.Model.ModelID),
		Text:    promptText, CWD: cwd, Continue: true, Action: "compact",
	}
	sem := make(chan struct{}, 1)
	var usedTokens, windowTokens int
	var compactErr string
	stopCancelWatch := WatchCancel(ctx, e.cfg.Runner, pluginID, turnID, sid)
	res, runErr := e.cfg.Runner.RunEngineTurn(ctx, pluginID, turnReq, func(ev pluginapi.EngineTurnEvent) {
		sem <- struct{}{}
		defer func() { <-sem }()
		if ev.Kind == "compaction" && ev.IsError {
			compactErr = cmp.Or(strings.TrimSpace(ev.Text), "plugin engine compaction failed")
		} else if ev.Kind == "compaction" || ev.Kind == "context_estimate" {
			if ev.UsedTokens > 0 {
				usedTokens = ev.UsedTokens
			}
			if ev.WindowTokens > 0 {
				windowTokens = ev.WindowTokens
			}
		}
	})
	stopCancelWatch()
	switch {
	case runErr != nil:
		return CompactResult{}, runErr
	case ctx.Err() != nil:
		return CompactResult{}, ctx.Err()
	case res.StopReason == "aborted":
		return CompactResult{}, context.Canceled
	case res.StopReason == "error":
		return CompactResult{}, errors.New(cmp.Or(strings.TrimSpace(res.ErrorMessage), "plugin engine compaction failed"))
	case compactErr != "":
		return CompactResult{}, errors.New(compactErr)
	}
	if usedTokens == 0 && res.InputTokens > 0 {
		usedTokens = res.InputTokens
	}
	nowMs := time.Now().UnixMilli()
	run := session.CompactionRun{
		ID: cmp.Or(strings.TrimSpace(req.RunID), fmt.Sprintf("cmp-engine-%d", time.Now().UnixNano())), At: nowMs, AfterSeq: req.AfterSeq,
		Manual: req.Manual, Note: trimmedNote, Status: "done", Via: "engine",
	}
	est := &session.ContextEstimate{Messages: usedTokens, WindowTokens: windowTokens, At: nowMs, Compacted: true}
	if store != nil {
		if saveErr := store.UpdateContext(context.WithoutCancel(ctx), sid, func(cur *session.ContextRecord) {
			cur.Runs = append(cur.Runs, run)
			if est.WindowTokens == 0 && cur.Estimate != nil && cur.Estimate.WindowTokens > 0 {
				est.WindowTokens = cur.Estimate.WindowTokens
			}
			cp := *est
			cur.Estimate = &cp
		}); saveErr != nil {
			return CompactResult{}, saveErr
		}
	}
	return CompactResult{Compacted: true, Run: run, Estimate: est}, nil
}

// GenerateTitle 通过外部引擎 action="title"（ReadOnly=true）生成并清洗会话标题。
func (e *PluginTurnEngine) GenerateTitle(ctx context.Context, sessionID, firstText string) (string, error) {
	if e == nil || e.cfg.Runner == nil {
		return "", errors.New("plugin engine runner unavailable")
	}
	sid, trimmed := strings.TrimSpace(sessionID), strings.TrimSpace(firstText)
	if sid == "" || trimmed == "" {
		return "", nil
	}
	if runes := []rune(trimmed); len(runes) > MaxTitleInputRunes {
		trimmed = string(runes[:MaxTitleInputRunes])
	}
	pluginID, engineID, ok := e.resolveTarget()
	if !ok {
		return "", fmt.Errorf("plugin engine provider %q not found", cmp.Or(e.cfg.AgentID, e.cfg.Model.ProviderID))
	}
	ctx = cmp.Or(ctx, context.Background())
	turnID := NextTurnID("eng-title", sid)
	sem := make(chan struct{}, 1)
	var eventTitle string
	var textBuf strings.Builder
	stopCancelWatch := WatchCancel(ctx, e.cfg.Runner, pluginID, turnID, sid)
	res, runErr := e.cfg.Runner.RunEngineTurn(ctx, pluginID, pluginapi.EngineTurnRequest{
		TurnID: turnID, SessionID: sid, EngineID: engineID,
		ModelID: e.cfg.Model.ModelID, Text: trimmed, ReadOnly: true, Action: "title",
	}, func(ev pluginapi.EngineTurnEvent) {
		sem <- struct{}{}
		defer func() { <-sem }()
		if ev.Kind == "session_title" {
			eventTitle = cmp.Or(strings.TrimSpace(ev.Text), eventTitle)
		} else if ev.Kind == "text" && ev.Text != "" {
			textBuf.WriteString(ev.Text)
		}
	})
	stopCancelWatch()
	if runErr != nil {
		return "", runErr
	}
	if ctx.Err() != nil || res.StopReason == "aborted" {
		return "", ctx.Err()
	}
	if res.StopReason == "error" {
		return "", errors.New(cmp.Or(strings.TrimSpace(res.ErrorMessage), "plugin engine auto-title failed"))
	}
	return CleanSessionTitle(cmp.Or(eventTitle, textBuf.String(), res.Text)), nil
}

// RunOneshotText 通过外部引擎 action="oneshot"（ReadOnly=true）执行隔离单轮文本生成并返回真实 Token 用量。
func (e *PluginTurnEngine) RunOneshotText(ctx context.Context, sessionID, cwd, modelID, systemPrompt, userPrompt string) (string, pluginapi.EngineTurnUsage, error) {
	if e == nil || e.cfg.Runner == nil {
		return "", pluginapi.EngineTurnUsage{}, errors.New("plugin engine runner unavailable")
	}
	pluginID, engineID, ok := e.resolveTarget()
	if !ok {
		return "", pluginapi.EngineTurnUsage{}, fmt.Errorf("plugin engine provider %q not found", cmp.Or(e.cfg.AgentID, e.cfg.Model.ProviderID))
	}
	ctx = cmp.Or(ctx, context.Background())
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		// 脱离会话场景（如从项目菜单直接打开 Git 生成提交说明）分配临时隔离协议 ID，绝不写入会话库。
		sid = NextTurnID("oneshot", "ephemeral")
	}
	turnID := NextTurnID("eng-oneshot", sid)
	sem := make(chan struct{}, 1)
	var textBuf strings.Builder
	stopCancelWatch := WatchCancel(ctx, e.cfg.Runner, pluginID, turnID, sid)
	res, runErr := e.cfg.Runner.RunEngineTurn(ctx, pluginID, pluginapi.EngineTurnRequest{
		TurnID: turnID, SessionID: sid, EngineID: engineID,
		ModelID: cmp.Or(strings.TrimSpace(modelID), e.cfg.Model.ModelID),
		Text:    userPrompt, CWD: strings.TrimSpace(cwd),
		ReadOnly: true, Action: "oneshot", SystemPromptAppend: systemPrompt,
	}, func(ev pluginapi.EngineTurnEvent) {
		if ev.Kind == "text" && ev.Text != "" {
			sem <- struct{}{}
			textBuf.WriteString(ev.Text)
			<-sem
		}
	})
	stopCancelWatch()
	usage := res.Usage()
	if runErr != nil {
		return "", usage, runErr
	}
	if ctx.Err() != nil || res.StopReason == "aborted" {
		return "", usage, cmp.Or(ctx.Err(), context.Canceled)
	}
	if res.StopReason != "done" {
		msg := cmp.Or(strings.TrimSpace(res.ErrorMessage), fmt.Sprintf("plugin engine oneshot did not complete (stopReason=%q)", res.StopReason))
		return "", usage, errors.New(msg)
	}
	return strings.TrimSpace(cmp.Or(textBuf.String(), res.Text)), usage, nil
}

// OnSessionTruncated 向外部引擎发起原生 action="revert" 截断同步。
func (e *PluginTurnEngine) OnSessionTruncated(ctx context.Context, sessionID string, keptTurns int) error {
	return e.runLifecycleAction(ctx, sessionID, "", "revert", keptTurns, 5*time.Second)
}

// OnSessionForked 向外部引擎发起原生 action="fork" 分叉同步。
func (e *PluginTurnEngine) OnSessionForked(ctx context.Context, srcSessionID, dstSessionID string, keptTurns int) error {
	return e.runLifecycleAction(ctx, dstSessionID, srcSessionID, "fork", keptTurns, 2*time.Second)
}

// OnSessionDeleted 清理本引擎关联插件的会话持久化存储并撤销一次性重置标记。
func (e *PluginTurnEngine) OnSessionDeleted(ctx context.Context, sessionID string) error {
	if e == nil {
		return nil
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil
	}
	e.cfg.Resets.Clear(sid)
	if e.cfg.Runner == nil {
		return nil
	}
	pluginID, _, ok := e.resolveTarget()
	if ok {
		if scoped, hasScoped := e.cfg.Runner.(PluginSessionResetter); hasScoped && scoped != nil {
			return scoped.ClearPluginSessionStoreForPlugin(cmp.Or(ctx, context.Background()), pluginID, sid)
		}
	}
	if resetter, hasReset := e.cfg.Runner.(SessionResetter); hasReset && resetter != nil {
		return resetter.ClearPluginSessionStore(cmp.Or(ctx, context.Background()), sid)
	}
	return nil
}

func (e *PluginTurnEngine) runLifecycleAction(ctx context.Context, targetSessionID, sourceSessionID, action string, keptTurns int, timeout time.Duration) error {
	if e == nil || e.cfg.Runner == nil {
		return errors.New("plugin engine runner unavailable")
	}
	pluginID, engineID, ok := e.resolveTarget()
	if !ok {
		return fmt.Errorf("plugin engine provider %q not found", e.cfg.AgentID)
	}
	ctx = cmp.Or(ctx, context.Background())
	cwd := ""
	if store := e.resolveStore(nil); store != nil {
		if sum, err := store.Get(ctx, targetSessionID); err == nil {
			cwd = strings.TrimSpace(sum.CWD)
		}
	}
	actCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, err := e.cfg.Runner.RunEngineTurn(actCtx, pluginID, pluginapi.EngineTurnRequest{
		TurnID: NextTurnID("eng-"+action, targetSessionID), SessionID: targetSessionID, EngineID: engineID,
		CWD: cwd, Action: action, KeepTurns: keptTurns, SourceSessionID: strings.TrimSpace(sourceSessionID),
	}, nil)
	if err != nil {
		return err
	}
	if res.StopReason != "done" {
		return errors.New(cmp.Or(strings.TrimSpace(res.ErrorMessage), "engine "+action+" rejected"))
	}
	return nil
}

// ResolveSessionPlanMode 判断当前会话自身是否处于 Plan 计划模式（含显式标记与持久化会话上下文）。
func ResolveSessionPlanMode(ctx context.Context, store *session.Store, sessionID string, selfPlanMode bool) bool {
	if selfPlanMode {
		return true
	}
	if store == nil || strings.TrimSpace(sessionID) == "" {
		return false
	}
	rec, err := store.Context(ctx, sessionID)
	return err == nil && rec.PlanMode
}

// BindTurnMCP 为活跃外部引擎回合绑定宿主本地 HTTP MCP 工具桥，透传插件代际、PlanMode 与原生工具组声明。
func BindTurnMCP(
	runner Runner,
	pluginID string,
	nativeTools []string,
	req agent.TurnRequest,
	turnID string,
	effReadOnly, planMode bool,
	tc *agent.ToolContext,
) ([]pluginapi.EngineMCPServer, func()) {
	noop := func() {}
	bridge, ok := runner.(MCPBridge)
	if !ok || strings.TrimSpace(req.SessionID) == "" {
		return nil, noop
	}
	var instGen uint64
	if gp, ok := runner.(InstanceGenProvider); ok && gp != nil {
		instGen = gp.InstanceGen(pluginID)
	}
	isTopLevel := !req.Prompt.IsSubsession && !req.Prompt.IsSidechat
	srv, hasTools, err := bridge.BindTurnMCPBridge(req.SessionID, turnID, pluginID, instGen, isTopLevel, effReadOnly, planMode, nativeTools, tc)
	if err != nil || !hasTools || strings.TrimSpace(srv.URL) == "" {
		return nil, noop
	}
	return []pluginapi.EngineMCPServer{srv}, func() { bridge.UnbindTurnMCPBridge(req.SessionID, turnID) }
}

// AppendMCPToolsPrompt 严格按 mcpbridge 8 组 NativeTools 差集、顶层/子会话作用域、只读与 PlanMode 门控
// 收集本轮实际通过 MCP 暴露给外部引擎的宿主工具列表，动态追加零硬编码假定的路由指引。
func AppendMCPToolsPrompt(
	base string,
	turnAgent *agent.Kernel,
	req agent.TurnRequest,
	effReadOnly, planMode, hasMCPBridge bool,
	nativeTools []string,
) string {
	if !hasMCPBridge || turnAgent == nil || turnAgent.Registry() == nil {
		return base
	}
	isTopLevel := !req.Prompt.IsSubsession && !req.Prompt.IsSidechat
	defs := mcpbridge.CollectAllowedToolsWithOptions(turnAgent.Registry(), req.SessionID, mcpbridge.ToolFilterOptions{
		Base:        turnAgent.SessionToolFilter(),
		IsTopLevel:  isTopLevel,
		ReadOnly:    effReadOnly,
		PlanMode:    planMode,
		NativeTools: nativeTools,
	})
	if len(defs) == 0 {
		return base
	}
	names := make([]string, 0, len(defs))
	for _, def := range defs {
		if name := strings.TrimSpace(def.Name); name != "" {
			names = append(names, name)
		}
	}
	note := strings.TrimSpace(ExternalEngineToolsPrompt(names))
	if note == "" {
		return base
	}
	return AppendSystemPromptBlock(base, note)
}
