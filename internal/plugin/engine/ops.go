// ops.go 提供外部引擎的一次性重置追踪、标题清洗、真实用量汇总、取消监听与 turn_only 单轮提权门控。
package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/plugin/runtime/extproviders"
)

const (
	// AutoTitleTimeout 是外部引擎自动生成会话标题的默认超时上限。
	AutoTitleTimeout = 20 * time.Second
	// MaxTitleInputRunes 是发送给外部引擎生成标题的首条消息最大字符数。
	MaxTitleInputRunes  = 4000
	maxEngineTitleRunes = 30
)

var turnSeq atomic.Uint64

// NextTurnID 生成带单调序号的唯一外部引擎回合/动作标识。
func NextTurnID(prefix, sessionID string) string {
	p := cmp.Or(strings.TrimSpace(prefix), "eng")
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = "anon"
	}
	return fmt.Sprintf("%s-%s-%d-%d", p, sid, time.Now().UnixNano(), turnSeq.Add(1))
}

// ResetTracker 线程安全地管理会话级一次性外部引擎 ResetSession 标记，支持按消费与首包前失败回补。
type ResetTracker struct {
	pending sync.Map
}

// Mark 标记指定会话下一次外部引擎回合需要携带 ResetSession=true。
func (r *ResetTracker) Mark(sessionID string) {
	if r == nil {
		return
	}
	if sid := strings.TrimSpace(sessionID); sid != "" {
		r.pending.Store(sid, true)
	}
}

// Clear 清除指定会话未消费的重置标记（如会话删除时）。
func (r *ResetTracker) Clear(sessionID string) {
	if r == nil {
		return
	}
	if sid := strings.TrimSpace(sessionID); sid != "" {
		r.pending.Delete(sid)
	}
}

// Take 原子消费指定会话的一次性重置标记；并发调用最多仅返回一次 true。
func (r *ResetTracker) Take(sessionID string) bool {
	if r == nil {
		return false
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return false
	}
	v, ok := r.pending.LoadAndDelete(sid)
	flag, _ := v.(bool)
	return ok && flag
}

// RestoreIfUnaccepted 在消费过重置标记但回合尚未产生任何事件或输出就启动失败时回补该标记。
func (r *ResetTracker) RestoreIfUnaccepted(sessionID string, consumed bool, accepted bool) {
	if r == nil || !consumed || accepted {
		return
	}
	r.Mark(sessionID)
}

// WatchCancel 在 ctx 取消时向外部引擎异步发送一次取消通知，并在回合收尾后立即停止监听。
func WatchCancel(ctx context.Context, runner Runner, pluginID, turnID, sessionID string) func() {
	if runner == nil {
		return func() {}
	}
	done := make(chan struct{})
	var sent atomic.Bool
	send := func() {
		if sent.CompareAndSwap(false, true) {
			// 取消通知属于尽力中止信号；传输错误不覆盖主流程返回。
			_ = runner.CancelEngineTurn(pluginID, turnID, sessionID, "cancelled")
		}
	}
	go func() {
		select {
		case <-ctx.Done():
			send()
		case <-done:
		}
	}()
	return func() {
		close(done)
		if ctx.Err() != nil {
			send()
		}
	}
}

// EnforceTurnOnlyPermission 在外部引擎声明 approvalGranularity == "turn_only" 且当前权限处于收紧态时，
// 禁止静默 --yolo（PermissionFull）或无审批自动放行，强制收口为按轮显式审批（PermissionAsk）。
func EnforceTurnOnlyPermission(caps pluginapi.EngineCapabilities, perm agent.PermissionMode, tightened bool) agent.PermissionMode {
	norm := agent.NormalizePermissionMode(perm)
	if caps.EffectiveApprovalGranularity() != pluginapi.EngineApprovalTurnOnly || !tightened {
		return norm
	}
	if norm == agent.PermissionFull || norm == agent.PermissionAuto {
		return agent.PermissionAsk
	}
	return norm
}

// ShouldDisableAlwaysAllow 报告本轮是否应在统一审批入口禁用永久授权复用与新增（turn_only 收紧态强制生效）。
func ShouldDisableAlwaysAllow(caps pluginapi.EngineCapabilities, tightened bool) bool {
	return tightened && caps.EffectiveApprovalGranularity() == pluginapi.EngineApprovalTurnOnly
}

// WrapTurnOnlyApprover 在 turn_only 审批粒度下（尤其收紧态）强制关闭会话级「始终允许」，
// 剥离请求上的 AllowAlways 并把任何返回给本轮的 DecisionAlwaysAllow 降级为 DecisionAllowOnce。
func WrapTurnOnlyApprover(caps pluginapi.EngineCapabilities, tightened bool, base agent.Approver) agent.Approver {
	if base == nil || caps.EffectiveApprovalGranularity() != pluginapi.EngineApprovalTurnOnly {
		return base
	}
	if !tightened {
		return base
	}
	return func(ctx context.Context, req agent.ApprovalRequest) (agent.ApprovalDecision, error) {
		req.AllowAlways = false
		dec, err := base(ctx, req)
		if dec == agent.DecisionAlwaysAllow {
			dec = agent.DecisionAllowOnce
		}
		return dec, err
	}
}

// ResolveStopOutcome 将外部引擎终态结果与传输错误归并为 Plume 标准停止原因与最终错误。
func ResolveStopOutcome(ctx context.Context, res pluginapi.EngineTurnResult, runErr error) (string, session.TurnStopReason, string, error) {
	switch {
	case ctx.Err() != nil && (runErr == nil || errors.Is(runErr, context.Canceled) || errors.Is(runErr, context.DeadlineExceeded)):
		if errors.Is(context.Cause(ctx), agent.ErrTurnInterrupted) {
			return llm.StopAborted, session.StopReasonInterrupted, "", nil
		}
		return llm.StopAborted, session.StopReasonAborted, "", nil
	case runErr != nil:
		return llm.StopError, session.StopReasonError, runErr.Error(), runErr
	case res.StopReason == "aborted":
		return llm.StopAborted, session.StopReasonAborted, "", nil
	case res.StopReason == "error":
		msg := cmp.Or(strings.TrimSpace(res.ErrorMessage), "plugin engine turn failed")
		return llm.StopError, session.StopReasonError, msg, errors.New(msg)
	case res.StopReason == "max_turns":
		return llm.StopLength, session.StopReasonMaxTurns, strings.TrimSpace(res.ErrorMessage), nil
	case res.StopReason == "stalled":
		return llm.StopDone, session.StopReasonStalled, strings.TrimSpace(res.ErrorMessage), nil
	default:
		return llm.StopDone, session.StopReasonDone, "", nil
	}
}

// BuildUsage 仅从外部引擎终态真实 Token 统计构造 llm.Usage；绝不拿 context_estimate 冒充 InputTokens。
func BuildUsage(res pluginapi.EngineTurnResult) *llm.Usage {
	inTok, outTok := max(0, res.InputTokens), max(0, res.OutputTokens)
	cacheR, cacheW := max(0, res.CacheReadTokens), max(0, res.CacheWriteTokens)
	total := inTok + outTok + cacheR + cacheW
	if total == 0 {
		return nil
	}
	return &llm.Usage{Input: inTok, Output: outTok, CacheRead: cacheR, CacheWrite: cacheW, Total: total}
}

// PersistTurnStop 将非正常终态停机原因写回会话元数据。
func PersistTurnStop(ctx context.Context, store *session.Store, sessionID string, reason session.TurnStopReason, errMsg string) session.TurnStop {
	return PersistTurnStopRecord(ctx, store, sessionID, session.TurnStop{Reason: reason, Error: errMsg})
}

// PersistTurnStopRecord 将完整的停机记录（含 PreStart 标志）写回会话元数据。
func PersistTurnStopRecord(ctx context.Context, store *session.Store, sessionID string, st session.TurnStop) session.TurnStop {
	if store != nil && sessionID != "" {
		// 停机标记落盘失败仍通过 TurnResult 返回给内存视图。
		_ = store.SetTurnStop(context.WithoutCancel(ctx), sessionID, &st)
	}
	return st
}

// MergeContextEstimate 合并外部引擎流式推送的上下文估算值，保留先前非零字段。
func MergeContextEstimate(prev *session.ContextEstimate, usedTokens, windowTokens int) session.ContextEstimate {
	est := session.ContextEstimate{Messages: usedTokens, WindowTokens: windowTokens, At: time.Now().UnixMilli()}
	if prev != nil {
		if est.Messages == 0 {
			est.Messages = prev.Messages
		}
		if est.WindowTokens == 0 {
			est.WindowTokens = prev.WindowTokens
		}
	}
	return est
}

// CleanSessionTitle 清洗外部引擎返回的原始会话标题，剥离思考标签、代码块与冗余前后缀。
func CleanSessionTitle(raw string) string {
	text := raw
	for {
		lower := strings.ToLower(text)
		start := strings.Index(lower, "<think>")
		if start < 0 {
			break
		}
		end := strings.Index(lower[start+7:], "</think>")
		if end < 0 {
			text = text[:start]
			break
		}
		text = text[:start] + text[start+7+end+8:]
	}
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "```") {
		if nl := strings.IndexByte(text, '\n'); nl >= 0 {
			text = text[nl+1:]
		} else {
			text = strings.TrimPrefix(text, "```")
		}
		if idx := strings.LastIndex(text, "```"); idx >= 0 {
			text = text[:idx]
		}
	}
	var line string
	for _, part := range strings.Split(strings.TrimSpace(text), "\n") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			line = trimmed
			break
		}
	}
	prefixes := []string{"对话标题：", "对话标题:", "标题：", "标题:", "title:", "Title:", "TITLE:"}
	for range 3 {
		prev := line
		for _, p := range prefixes {
			if strings.HasPrefix(line, p) {
				line = strings.TrimSpace(strings.TrimPrefix(line, p))
				break
			}
		}
		line = strings.TrimLeft(line, "#*-•> ")
		line = strings.Trim(line, `"'“”‘’《》「」『』*_`+"`")
		line = strings.TrimRight(line, "。.!！?？:：;；")
		line = strings.Join(strings.Fields(line), " ")
		if line == prev {
			break
		}
	}
	runes := []rune(line)
	if len(runes) < 2 {
		return ""
	}
	if len(runes) > maxEngineTitleRunes {
		return strings.TrimSpace(string(runes[:maxEngineTitleRunes]))
	}
	return line
}

// PersistSteeredUserMessage 将运行中受理的外部引擎插话写入 SQLite（保留原 QueueItem.ID 作为 ClientID 供幂等对账），并返回序号与写入错误。
func PersistSteeredUserMessage(ctx context.Context, store *session.Store, sessionID string, item session.QueueItem) (int, error) {
	if store == nil || sessionID == "" {
		return -1, errors.New("session store unavailable")
	}
	msg := llm.Message{
		Role:        llm.RoleUser,
		Content:     []llm.Content{{Type: "text", Text: item.Text}},
		DisplayText: item.DisplayText,
		Timestamp:   time.Now().UnixMilli(),
		Steered:     true,
	}
	seq, err := store.AppendRecord(context.WithoutCancel(ctx), sessionID, session.Record{
		ClientID:   item.ID,
		Origin:     item.Origin,
		FromPlugin: item.FromPlugin,
		Message:    msg,
	})
	if err != nil {
		log.Printf("plume: persist steered engine message for %q failed: %v", sessionID, err)
		return -1, err
	}
	return seq, nil
}

// PersistMidTurnDeliveryMessage 将运行中受理的协作回报作为合成用户消息写入 SQLite。
func PersistMidTurnDeliveryMessage(ctx context.Context, store *session.Store, sessionID, text string, meta *session.RecordDeliveryMeta) int {
	if store == nil || sessionID == "" {
		return -1
	}
	msg := llm.Message{
		Role:      llm.RoleUser,
		Content:   []llm.Content{{Type: "text", Text: text}},
		Synthetic: true,
		MidTurn:   true,
		Timestamp: time.Now().UnixMilli(),
	}
	record := session.Record{Message: msg, Delivery: meta}
	if meta != nil {
		record.FromPlugin = meta.FromPlugin
	}
	seq, err := store.AppendRecord(context.WithoutCancel(ctx), sessionID, record)
	if err != nil {
		log.Printf("plume: persist mid-turn engine delivery for %q failed: %v", sessionID, err)
		return -1
	}
	return seq
}

func callIf[T any](fn func(T), v T) {
	if fn != nil {
		fn(v)
	}
}

func callIfText(fn func(string), s string) {
	if fn != nil && s != "" {
		fn(s)
	}
}

func callIf2[A, B any](fn func(A, B), a A, b B) {
	if fn != nil {
		fn(a, b)
	}
}

func (b *SessionSyncBarrier) collectResetTargetPluginIDs(runner Runner, cont RetainedAgentContinuity, sum session.Summary) []string {
	var out []string
	seen := map[string]struct{}{}
	add := func(pid string) {
		if pid = strings.TrimSpace(pid); pid != "" {
			if _, dup := seen[pid]; !dup {
				seen[pid], out = struct{}{}, append(out, pid)
			}
		}
	}
	for _, pid := range cont.ExternalPlugins {
		add(pid)
	}
	modelPrefix, _, _ := strings.Cut(sum.Model, "/")
	for _, candidate := range []string{strings.TrimSpace(sum.HarnessID), modelPrefix} {
		if candidate != "" && candidate != extproviders.DefaultHarnessID {
			if pid, _, ok := runner.ResolveEngine(candidate); ok {
				add(pid)
			}
		}
	}
	if regProv, ok := runner.(AgentRegistryProvider); ok && regProv != nil && regProv.AgentRegistry() != nil {
		for _, info := range regProv.AgentRegistry().ListAgents() {
			if !info.Builtin {
				add(info.PluginID)
			}
		}
	}
	return out
}
