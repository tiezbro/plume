// host.go 实现 scheduled.Plugin 面向 domain.Scheduler 的 Host 宿主适配（运行态检测、会话启动与重绘回调）。
package scheduled

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"plume/internal/app/state"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/session"
	domain "plume/internal/plugin/builtin/scheduled"
)

type schedHost struct {
	p      *Plugin
	runCtx context.Context
}

func (h schedHost) IsSessionRunning(ctx context.Context, sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || h.p == nil {
		return false
	}
	if h.p.isSessionTrackedRunning(sid) {
		return true
	}
	a := h.p.app
	if a == nil {
		return false
	}
	// 优先使用传入 ctx 或调度器创建期 runCtx，避免 Deactivate 先清 p.schedCtx 再等 Stop 引发互等死锁。
	effectiveCtx := ctx
	if effectiveCtx == nil {
		effectiveCtx = h.runCtx
	}
	if effectiveCtx == nil {
		effectiveCtx = h.p.activeRunCtx()
	}
	var running bool
	if !a.RT.CallUI(effectiveCtx, func() {
		running = h.p.isSessionBusyOnUI(a, sid)
	}) {
		return false
	}
	return running
}

func (h schedHost) LaunchTask(ctx context.Context, task domain.Task) (string, error) {
	if h.p == nil || h.p.app == nil || h.p.app.RT == nil || h.p.app.RT.Data == nil || h.p.app.RT.Data.Store == nil {
		return "", domain.ErrHostUnavailable
	}
	a := h.p.app
	if ctx == nil {
		ctx = context.Background()
	}

	// 1. 若任务曾绑定过上一轮外部引擎会话，先读取其摘要用于严格校验，防止插件卸载后静默偷换收费模型。
	var (
		lastSum    session.Summary
		hasLastSum bool
	)
	if sid := strings.TrimSpace(task.LastSessionID); sid != "" {
		if got, err := a.RT.Data.Store.Get(ctx, sid); err == nil {
			lastSum, hasLastSum = got, true
		}
	}

	// 2. 在 UI 线程读取项目路径与可用模型（避免跨 goroutine 竞态读取 App 字段）。
	var (
		projectID string
		cwd       string
		model     state.ComposerModel
		modelErr  error
		hasTurnFn bool
	)
	if !a.RT.CallUI(ctx, func() {
		projectID, cwd = resolveTaskWorkspace(a, task.ProjectID, task.CWD)
		if !hasLastSum && strings.TrimSpace(task.LastSessionID) != "" {
			if got, ok := a.FindSession(task.LastSessionID); ok {
				lastSum, hasLastSum = got, true
			}
		}
		model, modelErr = resolveScheduledModelForTask(a, task, lastSum, hasLastSum)
		hasTurnFn = h.p.shellHost.StartTurn != nil
	}) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return "", domain.ErrHostUnavailable
	}
	if modelErr != nil && (hasTurnFn || errors.Is(modelErr, errBoundEngineMissing)) {
		return "", modelErr
	}

	// 3. 通过 Store.CreateWithOptions 在绑定项目/目录下创建全新顶层会话并持久化外部引擎 HarnessID。
	sum, err := a.RT.Data.Store.CreateWithOptions(ctx, session.CreateOptions{
		ProjectID:   projectID,
		CWD:         cwd,
		Title:       task.Name,
		TitleEdited: true,
		Model:       model.Id,
		HarnessID:   scheduledModelHarnessID(model),
	})
	if err != nil {
		return "", fmt.Errorf("create scheduled session: %w", err)
	}

	// 3. 记录本轮来源为 CauseRuntime，防止定时任务自发链式开会话提权。
	if a.RT.Collab.Causes() != nil {
		a.RT.Collab.Causes().SetCause(sum.ID, delivery.TurnCause{
			By:       delivery.CauseRuntime,
			SourceID: task.ID,
			PluginID: domain.PluginID,
		})
	}

	// 4. 启动 Turn 前先落盘 RecordRunStartedWithAgent（持久化任务自身 AgentID，独立于 LastSessionID 历史清理），失败则回收孤儿会话。
	if st := h.p.Store(); st != nil {
		if _, recErr := st.RecordRunStartedWithAgent(task.ID, sum.ID, scheduledModelHarnessID(model), h.p.now()); recErr != nil {
			_ = a.RT.Data.Store.Delete(context.WithoutCancel(ctx), sum.ID)
			return "", fmt.Errorf("record scheduled run start: %w", recErr)
		}
	}
	rollbackRun := func() {
		bg := context.WithoutCancel(ctx)
		_ = a.RT.Data.Store.Delete(bg, sum.ID)
		if st := h.p.Store(); st != nil {
			_, _ = st.ClearSessionRef(sum.ID)
		}
	}
	// CallUI 内置原子状态机（0=pending, 1=running, 2=canceled）：
	// 若返回 false 则回调永不执行，安全回滚孤儿会话；若返回 true 且无 startErr 则 StartTurn 已完成，绝不删库。
	var startErr error
	if !a.RT.CallUI(ctx, func() {
		if ctx.Err() != nil {
			startErr = ctx.Err()
			return
		}
		if a.Views == nil {
			a.Views = map[string]*state.SessionView{}
		}
		view := a.Views[sum.ID]
		if view == nil {
			view = &state.SessionView{Id: sum.ID, GroupExpanded: map[string]bool{}, QnavHovered: -1}
			a.Views[sum.ID] = view
		}
		upsertSessionSummary(a, sum)
		if h.p.shellHost.StartTurn != nil {
			h.p.shellHost.StartTurn(view, task.Prompt, nil, false, model)
		}
	}) {
		rollbackRun()
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return "", domain.ErrHostUnavailable
	}
	if startErr != nil {
		rollbackRun()
		return "", startErr
	}
	return sum.ID, nil
}

func (h schedHost) OnStateChanged() {
	if h.p != nil {
		h.p.requestRepaint()
	}
}

func (p *Plugin) lastSessionExists(sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return false
	}
	if p.app == nil {
		return true
	}
	if _, ok := p.app.FindSession(sid); ok {
		return true
	}
	return p.app.Views != nil && p.app.Views[sid] != nil
}

// isSessionBusyOnUI 判断定时任务目标会话是否仍未闲置（用于不叠跑守卫）：
// 纳入主会话自身在跑、该会话未结束的子智能体以及运行中的一次性后台命令（排除 monitor、dev server 与 schedule_wakeup）。
func (p *Plugin) isSessionBusyOnUI(a *state.App, sid string) bool {
	cleanID := strings.TrimSpace(sid)
	if a == nil || cleanID == "" {
		return false
	}
	if a.IsRunning(cleanID) {
		return true
	}
	if a.RT.Collab.ChildTasks() != nil {
		if cnt, _ := a.RT.Collab.ChildTasks().PendingSummary(cleanID); cnt > 0 {
			return true
		}
	}
	if a.RT.Collab.Waiters != nil {
		if cnt, _ := a.RT.Collab.Waiters.PendingSummary(cleanID); cnt > 0 {
			return true
		}
	}
	for _, s := range a.Sessions {
		if s.ParentSessionID == cleanID && strings.TrimSpace(s.Owner) == "plume.subagents" {
			if a.IsRunning(s.ID) || p.isSessionTrackedRunning(s.ID) {
				return true
			}
		}
	}
	if a.RT.Ext.BgJobs != nil {
		for _, job := range a.RT.Ext.BgJobs.List(cleanID) {
			if job.FinishedAt != nil {
				continue
			}
			st := strings.ToLower(strings.TrimSpace(string(job.Status)))
			if st != "running" && st != "stopping" {
				continue
			}
			if job.Standing || strings.EqualFold(strings.TrimSpace(string(job.Kind)), "monitor") || len(job.Advertised) > 0 {
				continue
			}
			if strings.Contains(strings.ToLower(job.Command), "schedule_wakeup") {
				continue
			}
			return true
		}
	}
	return false
}

// sessionHasPendingApproval 报告目标会话（或其直属子智能体）当前是否存在待处理的审批或问答请求。
func (p *Plugin) sessionHasPendingApproval(sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if p == nil || p.app == nil || sid == "" {
		return false
	}
	a := p.app
	matches := func(target string) bool {
		if target == "" {
			return false
		}
		if p.shellHost.HasPendingApprovalForSession != nil && p.shellHost.HasPendingApprovalForSession(target) {
			return true
		}
		for _, pa := range a.AgentRuntime.Approvals {
			if pa == nil {
				continue
			}
			if pa.Req.SessionID == target || (pa.HumanReq != nil && pa.HumanReq.SessionID == target) {
				return true
			}
		}
		return false
	}
	if matches(sid) {
		return true
	}
	for _, s := range a.Sessions {
		if s.ParentSessionID == sid && strings.TrimSpace(s.Owner) == "plume.subagents" && matches(s.ID) {
			return true
		}
	}
	return false
}
