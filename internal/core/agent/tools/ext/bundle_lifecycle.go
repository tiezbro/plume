// bundle_lifecycle.go 实现 Bundle 的 Close 优雅回收以及会话删除、压缩、工作区切换事件统一分发。
package ext

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"plume/internal/core/agent"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/agent/runtime/hooks"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
)

// HooksBridge 返回与本 Bundle 共享状态的 9 事件钩子桥接控制器。
func (b *Bundle) HooksBridge() *HooksBridge {
	if b == nil {
		return nil
	}
	return b.hooksBridge
}

// Close 幂等优雅释放全部扩展子系统：
// 1. 先派发 SessionEnd(reason="quit")（硬上限 ≤ 2s）；
// 2. 随后关闭空闲总结循环、MCPManager、LSPManager 与 HooksEngine，确保零协程与子进程泄漏。
func (b *Bundle) Close(ctx context.Context) error {
	if b == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	b.closeOnce.Do(func() {
		b.mu.Lock()
		b.closed = true
		sessions := make(map[string]string, len(b.sessionCWD))
		for sid, cwd := range b.sessionCWD {
			sessions[sid] = cwd
		}
		fallbackCWD := b.defaultCWD
		b.mu.Unlock()

		var errs []error

		// 1. 先触发 SessionEnd(reason="quit")，整体硬上限 ≤ 2s。
		if b.Hooks != nil {
			errs = append(errs, b.dispatchQuitHooks(ctx, sessions, fallbackCWD)...)
		}

		// 2. 停止空闲自动总结器后台协程。
		if b.idleCancel != nil {
			b.idleCancel()
			if b.idleDone != nil {
				<-b.idleDone
			}
		}

		// 3. 释放 MCP 连接与重连协程。
		if b.MCP != nil {
			if err := b.MCP.CloseAll(); err != nil {
				errs = append(errs, fmt.Errorf("close mcp: %w", err))
			}
		}

		// 4. 释放 LSP 进程池与空闲巡检协程。
		if b.LSP != nil {
			if err := b.LSP.CloseAll(ctx); err != nil {
				errs = append(errs, fmt.Errorf("close lsp: %w", err))
			}
		}

		// 5. 关闭 HooksEngine 后台异步钩子。
		if b.Hooks != nil {
			closeCtx := ctx
			var cancel context.CancelFunc
			if _, hasDeadline := ctx.Deadline(); !hasDeadline {
				closeCtx, cancel = context.WithTimeout(ctx, b.quitTimeout)
			}
			if err := b.Hooks.Close(closeCtx); err != nil {
				errs = append(errs, fmt.Errorf("close hooks: %w", err))
			}
			if cancel != nil {
				cancel()
			}
		}

		b.closeErr = errors.Join(errs...)
	})
	return b.closeErr
}

func (b *Bundle) dispatchQuitHooks(ctx context.Context, sessions map[string]string, fallbackCWD string) []error {
	quitCtx, quitCancel := context.WithTimeout(ctx, b.quitTimeout)
	defer quitCancel()

	var errs []error
	if len(sessions) == 0 {
		if _, err := b.Hooks.Dispatch(quitCtx, hooks.DispatchInput{
			Event:        hooks.EventSessionEnd,
			WorkspaceDir: fallbackCWD,
			Reason:       hooks.SessionEndQuit,
		}); err != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
			errs = append(errs, fmt.Errorf("session end hook: %w", err))
		}
		return errs
	}
	for sid, cwd := range sessions {
		if quitCtx.Err() != nil {
			break
		}
		if _, err := b.Hooks.Dispatch(quitCtx, hooks.DispatchInput{
			Event:        hooks.EventSessionEnd,
			SessionID:    sid,
			WorkspaceDir: cwd,
			Reason:       hooks.SessionEndQuit,
		}); err != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
			errs = append(errs, fmt.Errorf("session end hook (%s): %w", sid, err))
		}
	}
	return errs
}

// OnSessionDeleted 在会话被删除时统一清理 MCP、LSP、Memory、SkillTools 与 HooksEngine 状态。
func (b *Bundle) OnSessionDeleted(sessionID string) {
	if b == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	sid := strings.TrimSpace(sessionID)
	oldCWD := b.forgetSessionCWD(sid)

	if b.Hooks != nil {
		if !b.isClosed() {
			ctx, cancel := context.WithTimeout(context.Background(), b.quitTimeout)
			_, err := b.Hooks.Dispatch(ctx, hooks.DispatchInput{
				Event:        hooks.EventSessionEnd,
				SessionID:    sid,
				WorkspaceDir: oldCWD,
				Reason:       hooks.SessionEndDeleted,
			})
			cancel()
			if err != nil {
				b.reportError(fmt.Errorf("ext: session deleted hook (%s): %w", sid, err))
			}
		}
		b.Hooks.ClearSession(sid)
	}
	if b.hooksBridge != nil {
		b.hooksBridge.ClearSession(sid)
	}
	if b.MCP != nil {
		b.MCP.CloseSession(sid)
	}
	if b.LSP != nil {
		b.LSP.DetachSession(sid)
	}
	if b.Memory != nil {
		b.Memory.DeleteSession(sid)
	}
	if b.SkillTools != nil {
		b.SkillTools.OnSessionDeleted(sid)
	}
	if b.IdleSummarizer != nil {
		b.IdleSummarizer.DeleteSession(sid)
	}
}

// OnSessionCompacted 在会话上下文压缩完成后通知技能去重引擎与记忆冻结快照，允许后续重新加载。
func (b *Bundle) OnSessionCompacted(sessionID string) {
	if b == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if b.SkillTools != nil {
		b.SkillTools.NotifyCompacted(sid)
	}
	if b.Memory != nil {
		b.Memory.InvalidateSession(sid)
	}
}

// OnSessionWorkspaceChanged 在会话绑定工作目录建立或切换时同步通知 LSP、Memory、SkillTools、IdleSummarizer 与 Hooks。
func (b *Bundle) OnSessionWorkspaceChanged(sessionID, cwd string) {
	if b == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	sid := strings.TrimSpace(sessionID)
	cleanCWD := strings.TrimSpace(cwd)
	if cleanCWD != "" {
		cleanCWD = workspace.Canonical(cleanCWD)
	}

	b.mu.Lock()
	oldCWD := b.sessionCWD[sid]
	if cleanCWD != "" {
		b.sessionCWD[sid] = cleanCWD
		b.cwdSession[cleanCWD] = sid
		if b.defaultCWD == "" {
			b.defaultCWD = cleanCWD
		}
	} else {
		delete(b.sessionCWD, sid)
	}
	closed := b.closed
	b.mu.Unlock()

	changed := oldCWD != "" && cleanCWD != "" && !workspace.SameFilePath(oldCWD, cleanCWD)
	if changed && !closed && b.Hooks != nil {
		ctx, cancel := context.WithTimeout(context.Background(), b.quitTimeout)
		_, err := b.Hooks.Dispatch(ctx, hooks.DispatchInput{
			Event:        hooks.EventSessionEnd,
			SessionID:    sid,
			WorkspaceDir: oldCWD,
			Reason:       hooks.SessionEndMoved,
		})
		cancel()
		if err != nil {
			b.reportError(fmt.Errorf("ext: workspace moved hook (%s): %w", sid, err))
		}
	}

	if b.LSP != nil {
		if cleanCWD != "" {
			b.LSP.AttachSession(sid, cleanCWD)
		} else {
			b.LSP.DetachSession(sid)
		}
	}
	if b.Memory != nil && (changed || (oldCWD != "" && cleanCWD == "")) {
		b.Memory.InvalidateSession(sid)
	}
	if b.SkillTools != nil && changed {
		b.SkillTools.NotifyCompacted(sid)
	}
	if b.IdleSummarizer != nil && changed {
		b.IdleSummarizer.MarkSessionIdle(sid, oldCWD)
	}
}

// SessionCWD 返回当前记录的指定会话工作目录（未记录返回空串）。
func (b *Bundle) SessionCWD(sessionID string) string {
	if b == nil || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.sessionCWD[strings.TrimSpace(sessionID)]
}

// TrackSessionContext 轻量记录会话与工作目录的最近关联，供系统提示词钩子与资源路由查询。
func (b *Bundle) TrackSessionContext(sessionID, cwd string) {
	if b == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	cleanCWD := strings.TrimSpace(cwd)
	if cleanCWD != "" {
		cleanCWD = workspace.Canonical(cleanCWD)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if sid != "" && cleanCWD != "" {
		b.sessionCWD[sid] = cleanCWD
		b.cwdSession[cleanCWD] = sid
	}
	if cleanCWD != "" && b.defaultCWD == "" {
		b.defaultCWD = cleanCWD
	}
}

// SessionForWorkspace 返回最近绑定到 cwd 的会话 ID（用于未显式传 sessionID 的 SystemPrompt 钩子）。
func (b *Bundle) SessionForWorkspace(cwd string) string {
	if b == nil || strings.TrimSpace(cwd) == "" {
		return ""
	}
	canon := workspace.Canonical(cwd)
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.cwdSession[canon]
}

// ShouldExposeSkillTool 报告在 cwd 下是否存在至少一条已启用技能，决定是否暴露 skill 工具与目录。
func (b *Bundle) ShouldExposeSkillTool(cwd string) bool {
	return ShouldExposeSkillTool(b, cwd)
}

// ShouldExposeLearnTool 报告在当前记忆开关与项目目录下是否应暴露 learn 工具。
func (b *Bundle) ShouldExposeLearnTool(cwd string) bool {
	return ShouldExposeLearnTool(b, cwd)
}

func (b *Bundle) isClosed() bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.closed
}

func (b *Bundle) forgetSessionCWD(sessionID string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	old := b.sessionCWD[sessionID]
	delete(b.sessionCWD, sessionID)
	if old != "" && b.cwdSession[old] == sessionID {
		delete(b.cwdSession, old)
	}
	return old
}

func (b *Bundle) reportError(err error) {
	if err != nil && b != nil && b.onError != nil {
		b.onError(err)
	}
}

// BindAgentLifecycle 将 Phase 6 动态工具过滤、会话上下文绑定、长期记忆文件令牌与 9 事件生命周期挂载到 Agent。
func BindAgentLifecycle(ag *agent.Kernel, b *Bundle) {
	if ag == nil || b == nil {
		return
	}
	hb := b.HooksBridge()
	ag.SetTurnLifecycle(agent.TurnLifecycle{
		FilterTools: func(defs []llm.ToolDefinition, metas []prompt.ToolMeta, sessionID, cwd string) ([]llm.ToolDefinition, []prompt.ToolMeta) {
			filteredDefs, filteredMetas, _ := FilterTurnTools(defs, metas, b, sessionID, cwd)
			return filteredDefs, filteredMetas
		},
		PrepareModelCtx: func(ctx context.Context, sessionID string) context.Context {
			return WithSessionID(ctx, sessionID)
		},
		MemoryFiles: func(sessionID, cwd string) []session.MemoryFileToken {
			if b.Memory == nil || (sessionID != "" && b.IsSessionIsolated != nil && b.IsSessionIsolated(sessionID)) {
				return nil
			}
			snap, err := b.Memory.SnapshotForSession(sessionID, cwd)
			if err != nil || len(snap.Files) == 0 {
				return nil
			}
			out := make([]session.MemoryFileToken, 0, len(snap.Files))
			for _, f := range snap.Files {
				kind, tokens := "project_memory", 0
				if f.Kind == "user" {
					kind = "user_memory"
				}
				if f.Chars > 0 {
					tokens = max(1, (f.Chars+3)/4)
				}
				out = append(out, session.MemoryFileToken{Path: f.Path, Kind: kind, Chars: f.Chars, Tokens: tokens})
			}
			return out
		},
		OnSessionStart: func(ctx context.Context, sessionID, cwd, permMode string, resumed bool) {
			if hb == nil {
				return
			}
			src := hooks.SessionStartStartup
			if resumed {
				src = hooks.SessionStartResume
			}
			if _, err := hb.DispatchSessionStart(ctx, sessionID, cwd, permMode, src); err != nil {
				b.reportError(fmt.Errorf("SessionStart hook (%s): %w", sessionID, err))
			}
		},
		BeforeUserPrompt: func(ctx context.Context, sessionID, turnID, cwd, permMode, text string) (bool, string) {
			if hb == nil {
				return false, ""
			}
			res, err := hb.DispatchUserPromptSubmit(ctx, sessionID, turnID, cwd, permMode, text)
			if err != nil {
				b.reportError(fmt.Errorf("UserPromptSubmit hook (%s): %w", sessionID, err))
				return false, ""
			}
			return res.Blocked, res.BlockReason
		},
		OnStop: func(ctx context.Context, sessionID, turnID, cwd, permMode string) (bool, string) {
			if hb == nil {
				return false, ""
			}
			res, err := hb.DispatchStop(ctx, sessionID, turnID, cwd, permMode)
			if err != nil {
				b.reportError(fmt.Errorf("Stop hook (%s): %w", sessionID, err))
				return false, ""
			}
			return res.ShouldContinue, strings.TrimSpace(res.BlockReason)
		},
		OnStopFailure: func(ctx context.Context, sessionID, turnID, cwd, permMode, reason string) {
			if hb != nil {
				if _, err := hb.DispatchStopFailure(ctx, sessionID, turnID, cwd, permMode, reason); err != nil {
					b.reportError(fmt.Errorf("StopFailure hook (%s): %w", sessionID, err))
				}
			}
		},
		OnCompacted: b.OnSessionCompacted,
		OnStepRetry: hb.RestoreLastDrained,
	})
	if ag.Store() != nil && hb != nil {
		const (
			recoveredClaimTimeout  = 5 * time.Second
			recoveredNotifyTimeout = 10 * time.Second
		)
		// 在扩展装配完成后认领通知，恢复事件无需等待用户打开对应会话。
		claimCtx, cancelClaim := context.WithTimeout(context.Background(), recoveredClaimTimeout)
		failures, err := ag.Store().TakeRecoveredStopFailures(claimCtx)
		cancelClaim()
		if err != nil {
			b.reportError(fmt.Errorf("claim recovered StopFailure: %w", err))
			return
		}
		for _, failure := range failures {
			ctx, cancel := context.WithTimeout(context.Background(), recoveredNotifyTimeout)
			if _, err := hb.DispatchStopFailure(ctx, failure.SessionID, failure.TurnID, failure.CWD, failure.Permission, hooks.StopFailureInterrupted); err != nil {
				b.reportError(fmt.Errorf("recovered StopFailure (%s): %w", failure.SessionID, err))
			}
			cancel()
		}
	}
}
