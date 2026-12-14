// worktree_collab_subsessions.go 实现轨道一父子协作子会话网关的核心接口、配置与生命周期协调器
// （sessions.subsession 的原子 launch/LIFO 回滚、start、wait、report）。
package capext

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	wt "plume/internal/core/workspace/gitutil/worktree"
)

// CollabSubsessionOps 抽象宿主侧 sessions.subsession 能力网关的全部 10 个强类型协作子会话与任务账本动作。
type CollabSubsessionOps interface {
	Launch(ctx context.Context, req pluginapi.SubsessionLaunchRequest) (pluginapi.SubsessionLaunchResponse, error)
	Start(ctx context.Context, req pluginapi.SubsessionStartRequest) (pluginapi.SubsessionStartResponse, error)
	Wait(ctx context.Context, req pluginapi.SubsessionWaitRequest) (pluginapi.SubsessionWaitResponse, error)
	Report(ctx context.Context, req pluginapi.SubsessionReportRequest) (pluginapi.SubsessionReportResponse, error)
	RegisterTask(ctx context.Context, req pluginapi.SubsessionRegisterTaskRequest) (pluginapi.SubsessionRegisterTaskResponse, error)
	UpdateTask(ctx context.Context, req pluginapi.SubsessionUpdateTaskRequest) (pluginapi.SubsessionUpdateTaskResponse, error)
	GetTask(ctx context.Context, req pluginapi.SubsessionGetTaskRequest) (pluginapi.SubsessionGetTaskResponse, error)
	ListTasks(ctx context.Context, req pluginapi.SubsessionListTasksRequest) (pluginapi.SubsessionListTasksResponse, error)
	CancelTask(ctx context.Context, req pluginapi.SubsessionCancelTaskRequest) (pluginapi.SubsessionCancelTaskResponse, error)
	ListTools(ctx context.Context, req pluginapi.SubsessionListToolsRequest) (pluginapi.SubsessionListToolsResponse, error)
}

// WorktreeCreateRequest 描述原子派生会话事务创建隔离工作树所需的目录与分支参数。
type WorktreeCreateRequest struct {
	SessionID  string
	ProjectID  string
	SourceCWD  string
	BaseBranch string
	Branch     string
}

// WorktreeCreateResult 返回为新派生会话创建隔离工作树后的目录、仓库根与分支元信息。
type WorktreeCreateResult struct {
	CWD         string
	Root        string
	Branch      string
	Base        string
	ProjectRoot string
}

// RoleToolPolicy 描述子会话创建阶段向宿主登记的角色工具边界与附加系统提示词。
type RoleToolPolicy struct {
	SessionID          string
	Role               string
	ReadOnly           bool
	ToolAllowlist      []string
	ToolDenylist       []string
	SystemPromptAppend string
}

// SubsessionTurnRequest 描述子会话启动或续跑单轮对话的参数。
type SubsessionTurnRequest struct {
	SessionID       string
	ParentSessionID string
	Prompt          string
	Model           string
	ThinkingEffort  string
	IsContinue      bool
	TaskID          string
}

// CollabSubsessionConfig 配置 DefaultCollabSubsessionCoordinator 所需的会话库、任务账本、工作树与执行回调。
type CollabSubsessionConfig struct {
	Store            *session.Store
	TaskLedger       *delivery.TaskLedger
	SpawnedReports   *delivery.SpawnedReportTracker
	CollabHub        *delivery.CollabHub
	CauseTracker     *delivery.CauseTracker
	LetterLedger     *delivery.LetterLedger
	WorktreeCoord    *wt.Coordinator
	SessionOps       SessionOps
	ListTools        func(ctx context.Context, sessionID string) ([]pluginapi.SubsessionToolInfo, error)
	CreateWorktree   func(ctx context.Context, req WorktreeCreateRequest) (WorktreeCreateResult, error)
	RemoveWorktree   func(ctx context.Context, sessionID string) error
	RunWorktreeInit  func(ctx context.Context, sessionID, projectID, projectRoot, worktreePath string) error
	ApplyRolePolicy  func(ctx context.Context, policy RoleToolPolicy) error
	ClearRolePolicy  func(ctx context.Context, sessionID string) error
	StartTurn        func(ctx context.Context, req SubsessionTurnRequest) (turnID string, err error)
	StopSession      func(ctx context.Context, sessionID string) error
	OnSessionCreated func(ctx context.Context, sum session.Summary)
	OnSessionDeleted func(ctx context.Context, sessionID string)
	OnOfferPending   func(ctx context.Context, req SubsessionOfferPendingRequest) error
	OnOfferResolved  func(ctx context.Context, req SubsessionOfferResolvedRequest) error
	Clock            func() time.Time
}

// DefaultCollabSubsessionCoordinator 是 CollabSubsessionOps 的宿主默认实现，提供原子派生事务、LIFO 回滚与账本/工具治理。
type DefaultCollabSubsessionCoordinator struct {
	cfg CollabSubsessionConfig
}

var _ CollabSubsessionOps = (*DefaultCollabSubsessionCoordinator)(nil)

// NewDefaultCollabSubsessionCoordinator 基于注入的存储、账本、工作树与执行回调构造默认协作子会话协调器。
func NewDefaultCollabSubsessionCoordinator(cfg CollabSubsessionConfig) *DefaultCollabSubsessionCoordinator {
	return &DefaultCollabSubsessionCoordinator{cfg: cfg}
}

// Launch 原子串联建会话、上下文 Fork、可选工作树建树与初始化脚本、ReportBack 登记、角色边界/任务入账与可选 StartTurn；
// 任一步失败均立即按 LIFO 逆序回滚补偿，确保零孤儿会话与零孤儿工作树。
func (c *DefaultCollabSubsessionCoordinator) Launch(
	ctx context.Context,
	req pluginapi.SubsessionLaunchRequest,
) (pluginapi.SubsessionLaunchResponse, error) {
	if c == nil || c.cfg.Store == nil {
		return pluginapi.SubsessionLaunchResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "session store is not configured")
	}
	req, err := normalizeLaunchRequest(req)
	if err != nil {
		return pluginapi.SubsessionLaunchResponse{}, err
	}
	createOpts := c.buildCreateOptions(ctx, req)

	var rollbacks []func(context.Context)
	pushRollback := func(fn func(context.Context)) { rollbacks = append(rollbacks, fn) }
	fail := func(cause error) (pluginapi.SubsessionLaunchResponse, error) {
		// 因为原 ctx 可能已取消或临近超时，所以 LIFO 补偿必须剥离取消信号并施加独立有界超时，避免残留孤儿资源。
		cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		for i := len(rollbacks) - 1; i >= 0; i-- {
			rollbacks[i](cleanCtx)
		}
		return pluginapi.SubsessionLaunchResponse{}, MapErr(ctx, cause)
	}

	// 1. 原子建会话。
	created, err := c.cfg.Store.CreateWithOptions(ctx, createOpts)
	if err != nil {
		return pluginapi.SubsessionLaunchResponse{}, MapErr(ctx, err)
	}
	pushRollback(func(cleanCtx context.Context) {
		_ = c.cfg.Store.Delete(cleanCtx, created.ID) // 失败回滚清理新建会话，主错误由外层返回
		if c.cfg.OnSessionDeleted != nil {
			c.cfg.OnSessionDeleted(cleanCtx, created.ID)
		}
	})

	// 2. 可选从来源会话复制截至 ForkUpToSeq（或 ToolCallID 之前）的历史记录与上下文快照，并剥离末尾未配对 tool_use。
	if req.ForkFromSessionID != "" {
		if err := forkRecordsIntoSession(ctx, c.cfg.Store, req.ForkFromSessionID, created.ID, req.ForkUpToSeq, req.ToolCallID); err != nil {
			return fail(err)
		}
	}

	// 3. 可选创建隔离工作树并运行初始化脚本（建树成功后立即压入移除工作树回滚，覆盖 SetCWD 与 init 脚本失败）。
	var wtRes WorktreeCreateResult
	if req.UseWorktree {
		wtRes, err = c.createLaunchWorktree(ctx, created, req)
		if err != nil {
			return fail(err)
		}
		pushRollback(func(cleanCtx context.Context) {
			_ = c.removeLaunchWorktree(cleanCtx, created.ID) // 失败回滚清理隔离工作树，避免残留孤儿目录与分支
		})
		if wtRes.CWD != "" {
			if updated, sErr := c.cfg.Store.SetCWD(ctx, created.ID, wtRes.CWD); sErr != nil {
				return fail(sErr)
			} else {
				created = updated
			}
		}
		if req.RunWorktreeInit && c.cfg.RunWorktreeInit != nil {
			projRoot := cmp.Or(strings.TrimSpace(wtRes.ProjectRoot), strings.TrimSpace(req.CWD), strings.TrimSpace(createOpts.CWD))
			if initErr := c.cfg.RunWorktreeInit(ctx, created.ID, created.ProjectID, projRoot, cmp.Or(wtRes.CWD, wtRes.Root)); initErr != nil {
				return fail(initErr)
			}
		}
	}

	// 4. 可选 ReportBack 同源兄弟登记。
	if req.ReportBack && c.cfg.SpawnedReports != nil && req.ParentSessionID != "" {
		label := cmp.Or(req.OriginLabel, req.Name, req.Title, created.ID)
		c.cfg.SpawnedReports.RegisterSibling(req.ParentSessionID, created.ID, label)
		pushRollback(func(_ context.Context) {
			c.cfg.SpawnedReports.ForgetSession(created.ID)
		})
	}

	// 5. 可选角色工具边界与 TaskLedger 入账。
	if hasRoleToolPolicy(req) && c.cfg.ApplyRolePolicy != nil {
		policy := buildRoleToolPolicy(created.ID, req)
		if err := c.cfg.ApplyRolePolicy(ctx, policy); err != nil {
			return fail(err)
		}
		if c.cfg.ClearRolePolicy != nil {
			pushRollback(func(cleanCtx context.Context) {
				_ = c.cfg.ClearRolePolicy(cleanCtx, created.ID) // 失败回滚清理已登记的角色工具边界
			})
		}
	}
	var taskSnap *pluginapi.CollabTaskSnapshot
	if req.TaskID != "" && c.cfg.TaskLedger != nil {
		rec := buildLaunchTaskRecord(created, req)
		if err := c.cfg.TaskLedger.Upsert(rec); err != nil {
			return fail(err)
		}
		pushRollback(func(_ context.Context) {
			_, _ = c.cfg.TaskLedger.DeleteForSession(created.ID) // 失败回滚删除已入账协作任务
		})
		if saved, ok := c.cfg.TaskLedger.Get(rec.ID); ok {
			snap := taskRecordToSnapshot(saved)
			taskSnap = &snap
		}
	}

	// 6. 可选立即启动首轮。
	var turnID string
	if req.StartTurn {
		turnID, err = c.runStartTurn(ctx, SubsessionTurnRequest{
			SessionID: created.ID, ParentSessionID: req.ParentSessionID, Prompt: req.Prompt,
			Model: created.Model, ThinkingEffort: created.ThinkingEffort, TaskID: req.TaskID,
		})
		if err != nil {
			return fail(err)
		}
	}
	if c.cfg.OnSessionCreated != nil {
		c.cfg.OnSessionCreated(ctx, created)
	}
	return pluginapi.SubsessionLaunchResponse{
		OK: true, SessionID: created.ID, ParentSessionID: req.ParentSessionID, TaskID: req.TaskID,
		Title: created.Title, Name: req.Name, CWD: created.CWD, Model: created.Model,
		WorktreePath: wtRes.Root, WorktreeBranch: wtRes.Branch, WorktreeBase: wtRes.Base,
		TurnID: turnID, Task: taskSnap,
	}, nil
}

// Start 向已创建的子会话发送首轮或续跑提示词，并在提供 TaskID 时同步将排队任务推进为运行中。
func (c *DefaultCollabSubsessionCoordinator) Start(
	ctx context.Context,
	req pluginapi.SubsessionStartRequest,
) (pluginapi.SubsessionStartResponse, error) {
	sid := strings.TrimSpace(req.SessionID)
	if !IsSafeID(sid) {
		return pluginapi.SubsessionStartResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "sessions.subsession start requires valid sessionId")
	}
	prompt := strings.TrimSpace(req.Prompt)
	if !req.IsContinue && prompt == "" {
		return pluginapi.SubsessionStartResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "sessions.subsession start requires non-empty prompt")
	}
	turnID, rawRes, err := c.startTurnWithRaw(ctx, SubsessionTurnRequest{
		SessionID: sid, Prompt: prompt, Model: strings.TrimSpace(req.Model),
		ThinkingEffort: strings.TrimSpace(req.ThinkingEffort), IsContinue: req.IsContinue, TaskID: strings.TrimSpace(req.TaskID),
	})
	if err != nil {
		return pluginapi.SubsessionStartResponse{}, MapErr(ctx, err)
	}
	if tid := strings.TrimSpace(req.TaskID); tid != "" && c.cfg.TaskLedger != nil {
		if rec, ok := c.cfg.TaskLedger.Get(tid); ok && rec.State == delivery.TaskQueued {
			rec.State = delivery.TaskRunning
			if rec.StartedAt == 0 {
				rec.StartedAt = c.now().UnixMilli()
			}
			_ = c.cfg.TaskLedger.Upsert(rec) // 启动成功后最佳努力同步任务运行态
		}
	}
	return pluginapi.SubsessionStartResponse{OK: true, SessionID: sid, TurnID: turnID, Result: rawRes}, nil
}

// Wait 阻塞等待目标协作任务或子会话收敛至终态或超时；有 TaskLedger 时基于事件订阅零轮询等待。
func (c *DefaultCollabSubsessionCoordinator) Wait(
	ctx context.Context,
	req pluginapi.SubsessionWaitRequest,
) (pluginapi.SubsessionWaitResponse, error) {
	sid, tid := strings.TrimSpace(req.SessionID), strings.TrimSpace(req.TaskID)
	if sid == "" && tid == "" {
		return pluginapi.SubsessionWaitResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "sessions.subsession wait requires sessionId or taskId")
	}
	if (sid != "" && !IsSafeID(sid)) || (tid != "" && !IsSafeID(tid)) {
		return pluginapi.SubsessionWaitResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid sessionId or taskId")
	}
	if req.TimeoutMs < 0 || req.TimeoutMs > sessMaxWaitTimeoutMs {
		return pluginapi.SubsessionWaitResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("timeoutMs must be in [0, %d]", sessMaxWaitTimeoutMs))
	}
	timeout := sessDefaultWaitTimeout
	if req.TimeoutMs > 0 {
		timeout = time.Duration(req.TimeoutMs) * time.Millisecond
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if c.cfg.TaskLedger != nil {
		if rec, found := c.lookupTask(tid, sid); found {
			return c.waitOnLedger(ctx, waitCtx, rec.ID)
		}
		if tid != "" {
			return pluginapi.SubsessionWaitResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "task not found")
		}
	}
	if sid != "" && c.cfg.SessionOps != nil {
		res, err := c.cfg.SessionOps.WaitSession(waitCtx, sid, timeout)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
				return pluginapi.SubsessionWaitResponse{SessionID: sid, TimedOut: true}, nil
			}
			return pluginapi.SubsessionWaitResponse{}, MapErr(waitCtx, err)
		}
		raw, mErr := MarshalJSON(res)
		if mErr != nil {
			return pluginapi.SubsessionWaitResponse{}, mErr
		}
		return pluginapi.SubsessionWaitResponse{SessionID: sid, Result: raw}, nil
	}
	return pluginapi.SubsessionWaitResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "subsession wait handler is not configured")
}

func (c *DefaultCollabSubsessionCoordinator) waitOnLedger(
	outerCtx, waitCtx context.Context,
	taskID string,
) (pluginapi.SubsessionWaitResponse, error) {
	notifyCh := make(chan struct{}, 1)
	unsub := c.cfg.TaskLedger.Subscribe(func(_ string) {
		select {
		case notifyCh <- struct{}{}:
		default:
		}
	})
	defer unsub()

	for {
		rec, ok := c.cfg.TaskLedger.Get(taskID)
		if !ok {
			return pluginapi.SubsessionWaitResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "task not found")
		}
		if rec.State.IsTerminal() {
			snap := taskRecordToSnapshot(rec)
			return pluginapi.SubsessionWaitResponse{
				SessionID: rec.ChildSessionID, TaskID: rec.ID, State: snap.State, Task: &snap,
			}, nil
		}
		select {
		case <-notifyCh:
		case <-waitCtx.Done():
			if outerCtx.Err() != nil {
				return pluginapi.SubsessionWaitResponse{}, MapErr(outerCtx, outerCtx.Err())
			}
			latest, _ := c.cfg.TaskLedger.Get(taskID)
			snap := taskRecordToSnapshot(latest)
			return pluginapi.SubsessionWaitResponse{
				SessionID: latest.ChildSessionID, TaskID: latest.ID, State: snap.State, TimedOut: true, Task: &snap,
			}, nil
		}
	}
}

// Report 读取目标子会话或协作任务的最新汇报摘要、结果文本与完整任务快照（同时支持无子会话的 provider_native 任务）。
func (c *DefaultCollabSubsessionCoordinator) Report(
	ctx context.Context,
	req pluginapi.SubsessionReportRequest,
) (pluginapi.SubsessionReportResponse, error) {
	sid, tid := strings.TrimSpace(req.SessionID), strings.TrimSpace(req.TaskID)
	if sid == "" && tid == "" {
		return pluginapi.SubsessionReportResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "sessions.subsession report requires sessionId or taskId")
	}
	if (sid != "" && !IsSafeID(sid)) || (tid != "" && !IsSafeID(tid)) {
		return pluginapi.SubsessionReportResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid sessionId or taskId")
	}
	resp := pluginapi.SubsessionReportResponse{SessionID: sid, TaskID: tid}
	if rec, ok := c.lookupTask(tid, sid); ok {
		snap := taskRecordToSnapshot(rec)
		resp.Task = &snap
		resp.TaskID = rec.ID
		resp.State = snap.State
		resp.ResultText = rec.ResultText
		if sid == "" {
			sid = rec.ChildSessionID
			resp.SessionID = sid
		}
	}
	if sid != "" && c.cfg.SessionOps != nil {
		if rep, err := c.cfg.SessionOps.ReportSession(ctx, sid); err == nil && rep != nil {
			if raw, mErr := MarshalJSON(rep); mErr == nil {
				resp.Report = raw
			}
		} else if err != nil && resp.Task == nil {
			return pluginapi.SubsessionReportResponse{}, MapErr(ctx, err)
		}
	}
	if resp.ResultText == "" && sid != "" && c.cfg.Store != nil {
		if msgs, err := c.cfg.Store.Messages(ctx, sid); err == nil {
			resp.ResultText = latestAssistantText(msgs)
		}
	}
	if resp.Summary == "" && resp.ResultText != "" {
		title := ""
		if resp.Task != nil {
			title = cmp.Or(resp.Task.Description, resp.Task.Agent)
		}
		resp.Summary = delivery.FormatReport(title, resp.ResultText)
	}
	if resp.Task == nil && len(resp.Report) == 0 && resp.ResultText == "" && c.cfg.SessionOps == nil && c.cfg.Store == nil {
		return pluginapi.SubsessionReportResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "subsession report handler is not configured")
	}
	return resp, nil
}

func (c *DefaultCollabSubsessionCoordinator) now() time.Time {
	if c != nil && c.cfg.Clock != nil {
		return c.cfg.Clock()
	}
	return time.Now()
}

func (c *DefaultCollabSubsessionCoordinator) buildCreateOptions(ctx context.Context, req pluginapi.SubsessionLaunchRequest) session.CreateOptions {
	projID, cwd := req.ProjectID, req.CWD
	if (projID == "" || cwd == "") && c.cfg.Store != nil {
		if srcID := cmp.Or(req.ParentSessionID, req.ForkFromSessionID); srcID != "" {
			if sum, err := c.cfg.Store.Get(ctx, srcID); err == nil {
				projID = cmp.Or(projID, sum.ProjectID)
				cwd = cmp.Or(cwd, sum.CWD)
			}
		}
	}
	opts := session.CreateOptions{
		ProjectID: projID, CWD: cwd, ForkedFrom: req.ForkFromSessionID,
		Title: req.Title, TitleEdited: req.Title != "", Model: req.Model,
		ThinkingEffort: req.ThinkingEffort, PinModel: req.PinModel, Steward: req.Steward,
	}
	if req.ParentSessionID == "" {
		opts.Owner = req.Owner
		return opts
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	// subagent/sidechat/child 以及非显式 spawn/top 且声明了 Owner 的有父会话请求均归属子会话，避免误落顶层 SpawnedFrom。
	isChild := kind == "child" || kind == "subagent" || kind == "sidechat" ||
		(kind != "spawn" && kind != "top" && req.Owner != "")
	isSpawn := !isChild && (kind == "spawn" || kind == "top" ||
		req.Name != "" || req.ReportBack || req.CallIn != "" || req.Owner == "")
	if isSpawn {
		opts.SpawnedFrom = &session.SpawnedFromInfo{
			SessionID: req.ParentSessionID, ToolCallID: req.ToolCallID,
			CallIn: req.CallIn, Name: req.Name, ReportBack: req.ReportBack,
		}
		opts.AllowReportWithoutToolCall = req.ToolCallID == ""
		return opts
	}
	opts.ParentID = req.ParentSessionID
	opts.Owner = req.Owner
	return opts
}

func (c *DefaultCollabSubsessionCoordinator) createLaunchWorktree(
	ctx context.Context,
	created session.Summary,
	req pluginapi.SubsessionLaunchRequest,
) (WorktreeCreateResult, error) {
	srcCWD := cmp.Or(strings.TrimSpace(created.CWD), strings.TrimSpace(req.CWD))
	if srcCWD == "" {
		return WorktreeCreateResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "useWorktree requires non-empty cwd")
	}
	wtReq := WorktreeCreateRequest{
		SessionID: created.ID, ProjectID: created.ProjectID, SourceCWD: srcCWD,
		BaseBranch: req.WorktreeBase, Branch: req.WorktreeBranch,
	}
	if c.cfg.CreateWorktree != nil {
		return c.cfg.CreateWorktree(ctx, wtReq)
	}
	if c.cfg.WorktreeCoord != nil && c.cfg.WorktreeCoord.Engine() != nil {
		rec, err := c.cfg.WorktreeCoord.Engine().Create(ctx, wt.CreateOptions{
			SessionID: wtReq.SessionID, ProjectID: wtReq.ProjectID,
			SourceCWD: wtReq.SourceCWD, BaseBranch: wtReq.BaseBranch,
		})
		if err != nil {
			return WorktreeCreateResult{}, err
		}
		st := wt.ProbeSession(ctx, rec)
		c.cfg.WorktreeCoord.SetRecordSnapshot(created.ID, rec, &st)
		return WorktreeCreateResult{
			CWD: rec.CWD, Root: rec.Root, Branch: rec.Branch, Base: rec.Base, ProjectRoot: rec.RepoRoot,
		}, nil
	}
	return WorktreeCreateResult{}, pluginapi.NewError(pluginapi.CodeUnsupported, "worktree creation handler is not configured")
}

func (c *DefaultCollabSubsessionCoordinator) removeLaunchWorktree(ctx context.Context, sessionID string) error {
	if c.cfg.RemoveWorktree != nil {
		return c.cfg.RemoveWorktree(ctx, sessionID)
	}
	if c.cfg.WorktreeCoord != nil {
		return c.cfg.WorktreeCoord.RemoveOnDelete(ctx, sessionID)
	}
	return nil
}

func (c *DefaultCollabSubsessionCoordinator) runStartTurn(ctx context.Context, req SubsessionTurnRequest) (string, error) {
	turnID, _, err := c.startTurnWithRaw(ctx, req)
	return turnID, err
}

func (c *DefaultCollabSubsessionCoordinator) startTurnWithRaw(ctx context.Context, req SubsessionTurnRequest) (string, json.RawMessage, error) {
	if c.cfg.StartTurn != nil {
		turnID, err := c.cfg.StartTurn(ctx, req)
		return turnID, nil, err
	}
	if c.cfg.SessionOps != nil {
		res, err := c.cfg.SessionOps.StartSession(ctx, req.SessionID, req.Prompt)
		if err != nil {
			return "", nil, err
		}
		raw, _ := MarshalJSON(res)
		return "", raw, nil
	}
	return "", nil, pluginapi.NewError(pluginapi.CodeUnsupported, "subsession start handler is not configured")
}

func normalizeLaunchRequest(req pluginapi.SubsessionLaunchRequest) (pluginapi.SubsessionLaunchRequest, error) {
	for _, f := range []*string{
		&req.ParentSessionID, &req.ProjectID, &req.CWD, &req.Owner, &req.Kind, &req.Title, &req.Name,
		&req.Prompt, &req.Model, &req.ThinkingEffort, &req.ForkFromSessionID, &req.WorktreeBranch,
		&req.WorktreeBase, &req.OriginLabel, &req.CallIn, &req.Role, &req.SystemPromptAppend,
		&req.TaskID, &req.ToolCallID, &req.Description, &req.Steward,
	} {
		*f = strings.TrimSpace(*f)
	}
	for _, pair := range [][2]string{
		{"parentSessionId", req.ParentSessionID}, {"projectId", req.ProjectID},
		{"forkFromSessionId", req.ForkFromSessionID}, {"callIn", req.CallIn},
		{"taskId", req.TaskID}, {"toolCallId", req.ToolCallID},
	} {
		if pair[1] != "" && !IsSafeID(pair[1]) {
			return req, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid "+pair[0])
		}
	}
	if req.ForkUpToSeq < 0 {
		return req, pluginapi.NewError(pluginapi.CodeInvalidArgument, "forkUpToSeq must be non-negative")
	}
	if req.StartTurn && req.Prompt == "" {
		return req, pluginapi.NewError(pluginapi.CodeInvalidArgument, "launch with startTurn requires non-empty prompt")
	}
	return req, nil
}

func forkRecordsIntoSession(ctx context.Context, store *session.Store, srcID, dstID string, upToSeq int, excludeToolCallID string) error {
	if _, err := store.Get(ctx, srcID); err != nil {
		return err
	}
	recs, err := store.Records(ctx, srcID)
	if err != nil {
		return err
	}
	copied := make([]session.Record, 0, len(recs))
	if upToSeq > 0 {
		for _, r := range recs {
			if r.Seq > upToSeq {
				break
			}
			copied = append(copied, r)
		}
	} else {
		limit := len(recs)
		if excludeToolCallID != "" {
			for i, r := range recs {
				if messageHasToolUseID(r.Message, excludeToolCallID) {
					limit = i
					break
				}
			}
		}
		copied = append(copied, recs[:limit]...)
	}
	// 剥离末尾悬空的 assistant tool_use，避免新会话缺少配对 tool_result 触发模型 API 校验失败。
	for len(copied) > 0 && hasUnmatchedToolUse(copied) {
		copied = copied[:len(copied)-1]
	}
	if len(copied) > 0 {
		if _, err := store.AppendRecords(ctx, dstID, copied); err != nil {
			return err
		}
	}
	if srcCtx, err := store.Context(ctx, srcID); err == nil && !srcCtx.IsEmpty() {
		kept := session.KeptContextRecordForRecords(srcCtx, copied, true)
		kept.Views = nil
		kept.ViewsAt = 0
		if !kept.IsEmpty() {
			if err := store.SaveContext(ctx, dstID, kept); err != nil {
				return err
			}
		}
	}
	return nil
}

func hasRoleToolPolicy(req pluginapi.SubsessionLaunchRequest) bool {
	return req.Role != "" || req.ReadOnly || len(req.ToolAllowlist) > 0 || len(req.ToolDenylist) > 0 || req.SystemPromptAppend != ""
}

func buildRoleToolPolicy(sessionID string, req pluginapi.SubsessionLaunchRequest) RoleToolPolicy {
	allow := slices.Clone(req.ToolAllowlist)
	if req.ReadOnly && len(allow) > 0 {
		filtered := make([]string, 0, len(allow))
		for _, name := range allow {
			if !isWriteOrExecToolName(name, "") {
				filtered = append(filtered, name)
			}
		}
		allow = filtered
	}
	return RoleToolPolicy{
		SessionID: sessionID, Role: req.Role, ReadOnly: req.ReadOnly,
		ToolAllowlist: allow, ToolDenylist: slices.Clone(req.ToolDenylist),
		SystemPromptAppend: req.SystemPromptAppend,
	}
}

func buildLaunchTaskRecord(created session.Summary, req pluginapi.SubsessionLaunchRequest) delivery.TaskRecord {
	origin := delivery.TaskOriginLocal
	switch {
	case strings.EqualFold(req.Kind, "spawn") || created.SpawnedFromMeta != nil:
		origin = delivery.TaskOriginSpawn
	case strings.Contains(strings.ToLower(req.Owner), "side-chat") || strings.EqualFold(req.Kind, "sidechat"):
		origin = delivery.TaskOriginSidechat
	}
	st := delivery.TaskQueued
	if req.StartTurn {
		st = delivery.TaskRunning
	}
	return delivery.TaskRecord{
		ID: req.TaskID, ParentSessionID: req.ParentSessionID, ChildSessionID: created.ID,
		ToolCallID: req.ToolCallID, Owner: req.Owner, Origin: origin, Agent: req.Role,
		Description: cmp.Or(req.Description, req.Title), Prompt: req.Prompt, CWD: created.CWD,
		Model: created.Model, Thinking: created.ThinkingEffort, PinModel: created.PinModel,
		State: st, Resumable: true,
	}
}

func latestAssistantText(msgs []llm.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == llm.RoleAssistant {
			if txt := strings.TrimSpace(msgs[i].Text()); txt != "" {
				return txt
			}
		}
	}
	return ""
}
