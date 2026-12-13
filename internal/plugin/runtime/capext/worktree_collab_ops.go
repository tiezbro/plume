// worktree_collab_ops.go 注册并实现受管工作树能力（workspace.worktree）全部 9 个动作、
// 持久化定时唤醒能力（wakeups.schedule）5 个动作路由、调度时间校验以及基于 *wt.Coordinator 的默认适配器。
package capext

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/session"
	wt "plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capimpl"
)

// ScheduledPluginID、DefaultScheduledTickInterval 与 DefaultScheduledStartupCatchupDelay 定义定时任务目录与默认调度周期。
const (
	ScheduledPluginID                   = "plume.scheduled"
	DefaultScheduledTickInterval        = 15 * time.Second
	DefaultScheduledStartupCatchupDelay = 5 * time.Second
)

// ErrScheduledEmptyName 等哨兵错误描述定时任务校验、查找、单飞互斥与宿主不可用失败原因。
var (
	ErrScheduledEmptyName          = errors.New("scheduled: task name is required")
	ErrScheduledEmptyPrompt        = errors.New("scheduled: task prompt is required")
	ErrScheduledInvalidKind        = errors.New("scheduled: invalid schedule kind")
	ErrScheduledInvalidDailyTime   = errors.New("scheduled: daily time must be HH:MM (00:00..23:59)")
	ErrScheduledInvalidInterval    = errors.New("scheduled: interval minutes must be >= 1")
	ErrScheduledTaskNotFound       = errors.New("scheduled: task not found")
	ErrScheduledTaskAlreadyRunning = errors.New("scheduled: previous run is still active")
	ErrScheduledHostUnavailable    = errors.New("scheduled: host unavailable")
)

// WorktreeOps 抽象宿主侧受管工作树能力（workspace.worktree）的全部 9 个领域操作。
type WorktreeOps interface {
	Status(ctx context.Context, req pluginapi.WorktreeStatusRequest) (pluginapi.WorktreeStatusResponse, error)
	List(ctx context.Context, req pluginapi.WorktreeListRequest) (pluginapi.WorktreeListResponse, error)
	GetConfig(ctx context.Context) (pluginapi.WorktreeConfigResponse, error)
	SaveConfig(ctx context.Context, req pluginapi.WorktreeSaveConfigRequest) (pluginapi.WorktreeConfigResponse, error)
	SetProjectPick(ctx context.Context, req pluginapi.WorktreeSetProjectPickRequest) (pluginapi.WorktreeSetProjectPickResponse, error)
	Sync(ctx context.Context, req pluginapi.WorktreeSyncRequest) (pluginapi.WorktreeSyncResponse, error)
	Merge(ctx context.Context, req pluginapi.WorktreeMergeRequest) (pluginapi.WorktreeMergeResponse, error)
	Remove(ctx context.Context, req pluginapi.WorktreeRemoveRequest) (pluginapi.WorktreeRemoveResponse, error)
	Clean(ctx context.Context, req pluginapi.WorktreeCleanRequest) (pluginapi.WorktreeCleanResponse, error)
}

// ScheduledTaskOps 抽象宿主侧持久化定时唤醒任务管理能力（wakeups.schedule 任务作用域）。
type ScheduledTaskOps interface {
	ListTasks() []pluginapi.ScheduledTask
	SaveTask(req pluginapi.ScheduledTaskSaveRequest) (pluginapi.ScheduledTaskSaveResponse, error)
	RemoveTask(taskID string) error
	RunNow(ctx context.Context, taskID string) (pluginapi.ScheduledTask, error)
	CheckDue(ctx context.Context) int
	UnseenFailures() []pluginapi.ScheduledTask
	Now() time.Time
}

// CoordinatorWorktreeHooks 配置基于 *wt.Coordinator 的默认 WorktreeOps 适配器所需的运行态回调。
type CoordinatorWorktreeHooks struct {
	Store            *session.Store
	IsSessionRunning func(ctx context.Context, sessionID string) bool
	ActiveSessionIDs func(ctx context.Context) map[string]bool
	OnChanged        func(ctx context.Context, sessionID string)
}

type coordinatorWorktreeOps struct {
	coord *wt.Coordinator
	hooks CoordinatorWorktreeHooks
}

// NewCoordinatorWorktreeOps 基于宿主 *wt.Coordinator 与可选运行态回调构造默认 WorktreeOps 实现。
func NewCoordinatorWorktreeOps(coord *wt.Coordinator, hooks CoordinatorWorktreeHooks) WorktreeOps {
	if coord == nil {
		return nil
	}
	return &coordinatorWorktreeOps{coord: coord, hooks: hooks}
}

func registerWorktreeCollabHandlers(r *capimpl.Router, deps Deps) {
	if r == nil {
		return
	}
	ops := deps.WorktreeOps
	registerAudited(r, deps, pluginapi.CapWorktree, func(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
		return handleWorktreeAction(ctx, ops, req)
	})
}

func invokeWorktreeOp[Req any, Resp any](
	ctx context.Context,
	raw json.RawMessage,
	fn func(context.Context, Req) (Resp, error),
) (json.RawMessage, error) {
	var in Req
	if err := DecodePayload(raw, &in); err != nil {
		return nil, err
	}
	res, err := fn(ctx, in)
	return marshalWorktreeCollabResult(ctx, res, err)
}

func handleWorktreeAction(ctx context.Context, ops WorktreeOps, req capgate.Request) (json.RawMessage, error) {
	if err := capgate.ContextError(ctx); err != nil {
		return nil, err
	}
	if ops == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "workspace.worktree capability is not configured")
	}
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case pluginapi.WorktreeActionStatus:
		return invokeWorktreeOp(ctx, req.Payload, func(c context.Context, in pluginapi.WorktreeStatusRequest) (pluginapi.WorktreeStatusResponse, error) {
			in.SessionID, in.ProjectID = strings.TrimSpace(in.SessionID), strings.TrimSpace(in.ProjectID)
			if in.SessionID == "" && in.ProjectID == "" {
				in.SessionID = strings.TrimSpace(req.SessionID)
			}
			if in.SessionID != "" && !IsSafeID(in.SessionID) {
				return pluginapi.WorktreeStatusResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid sessionId")
			}
			if in.ProjectID != "" && !IsSafeID(in.ProjectID) {
				return pluginapi.WorktreeStatusResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid projectId")
			}
			return ops.Status(c, in)
		})
	case pluginapi.WorktreeActionList:
		return invokeWorktreeOp(ctx, req.Payload, ops.List)
	case pluginapi.WorktreeActionGetConfig:
		return invokeWorktreeOp(ctx, req.Payload, func(c context.Context, _ pluginapi.WorktreeGetConfigRequest) (pluginapi.WorktreeConfigResponse, error) {
			return ops.GetConfig(c)
		})
	case pluginapi.WorktreeActionSaveConfig:
		return invokeWorktreeOp(ctx, req.Payload, ops.SaveConfig)
	case pluginapi.WorktreeActionSetProjectPick:
		return invokeWorktreeOp(ctx, req.Payload, func(c context.Context, in pluginapi.WorktreeSetProjectPickRequest) (pluginapi.WorktreeSetProjectPickResponse, error) {
			in.ProjectID = strings.TrimSpace(in.ProjectID)
			if !IsSafeID(in.ProjectID) {
				return pluginapi.WorktreeSetProjectPickResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "workspace.worktree set_project_pick requires valid projectId")
			}
			return ops.SetProjectPick(c, in)
		})
	case pluginapi.WorktreeActionSync:
		return invokeWorktreeSessionOp(ctx, req, "sync", func(in *pluginapi.WorktreeSyncRequest, sid string) string {
			prev := in.SessionID
			in.SessionID = sid
			return prev
		}, ops.Sync)
	case pluginapi.WorktreeActionMerge:
		return invokeWorktreeSessionOp(ctx, req, "merge", func(in *pluginapi.WorktreeMergeRequest, sid string) string {
			prev := in.SessionID
			in.SessionID = sid
			return prev
		}, ops.Merge)
	case pluginapi.WorktreeActionRemove:
		return invokeWorktreeSessionOp(ctx, req, "remove", func(in *pluginapi.WorktreeRemoveRequest, sid string) string {
			prev := in.SessionID
			in.SessionID = sid
			return prev
		}, ops.Remove)
	case pluginapi.WorktreeActionClean:
		return invokeWorktreeOp(ctx, req.Payload, ops.Clean)
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown workspace.worktree action %q", req.Action))
	}
}

func invokeWorktreeSessionOp[Req any, Resp any](
	ctx context.Context,
	req capgate.Request,
	action string,
	bindSID func(*Req, string) string,
	fn func(context.Context, Req) (Resp, error),
) (json.RawMessage, error) {
	return invokeWorktreeOp(ctx, req.Payload, func(c context.Context, in Req) (Resp, error) {
		var zero Resp
		explicit := bindSID(&in, "")
		sid := pickFirst(explicit, req.SessionID)
		if !IsSafeID(sid) {
			return zero, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("workspace.worktree %s requires valid sessionId", action))
		}
		bindSID(&in, sid)
		return fn(c, in)
	})
}

func isScheduledTasksListPayload(raw json.RawMessage) bool {
	var probe struct {
		Scope string `json:"scope"`
	}
	return DecodePayload(raw, &probe) == nil && strings.EqualFold(strings.TrimSpace(probe.Scope), pluginapi.WakeupScopeTasks)
}

func handleScheduledWakeupAction(ctx context.Context, ops ScheduledTaskOps, action string, req capgate.Request) (json.RawMessage, error) {
	if err := capgate.ContextError(ctx); err != nil {
		return nil, err
	}
	if ops == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "scheduled tasks capability is not configured")
	}
	switch action {
	case pluginapi.WakeupActionList:
		return invokeWorktreeOp(ctx, req.Payload, func(_ context.Context, in pluginapi.ScheduledTaskListRequest) (pluginapi.ScheduledTaskListResponse, error) {
			if !strings.EqualFold(strings.TrimSpace(in.Scope), pluginapi.WakeupScopeTasks) {
				return pluginapi.ScheduledTaskListResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, `wakeups.schedule tasks list requires scope "tasks"`)
			}
			tasks := nonNilScheduledTasks(ops.ListTasks())
			return pluginapi.ScheduledTaskListResponse{
				Tasks:              tasks,
				UnseenFailureCount: len(ops.UnseenFailures()),
				ServerNowUnixMs:    ops.Now().UnixMilli(),
			}, nil
		})
	case pluginapi.WakeupActionSave:
		return invokeWorktreeOp(ctx, req.Payload, func(_ context.Context, in pluginapi.ScheduledTaskSaveRequest) (pluginapi.ScheduledTaskSaveResponse, error) {
			if tid := strings.TrimSpace(in.Task.ID); tid != "" && !IsSafeID(tid) {
				return pluginapi.ScheduledTaskSaveResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid scheduled task id")
			}
			if !in.MarkAllSeen && (in.MarkSeen || in.ToggleEnabled != nil) && strings.TrimSpace(in.Task.ID) == "" {
				return pluginapi.ScheduledTaskSaveResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "wakeups.schedule save requires non-empty task.id")
			}
			return ops.SaveTask(in)
		})
	case pluginapi.WakeupActionRemove:
		return invokeWorktreeOp(ctx, req.Payload, func(_ context.Context, in pluginapi.ScheduledTaskRemoveRequest) (pluginapi.ScheduledTaskRemoveResponse, error) {
			tid := strings.TrimSpace(in.TaskID)
			if !IsSafeID(tid) {
				return pluginapi.ScheduledTaskRemoveResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "wakeups.schedule remove requires valid taskId")
			}
			if err := ops.RemoveTask(tid); err != nil {
				return pluginapi.ScheduledTaskRemoveResponse{}, err
			}
			return pluginapi.ScheduledTaskRemoveResponse{OK: true, TaskID: tid}, nil
		})
	case pluginapi.WakeupActionRunNow:
		return invokeWorktreeOp(ctx, req.Payload, func(c context.Context, in pluginapi.ScheduledTaskRunNowRequest) (pluginapi.ScheduledTaskRunNowResponse, error) {
			tid := strings.TrimSpace(in.TaskID)
			if !IsSafeID(tid) {
				return pluginapi.ScheduledTaskRunNowResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "wakeups.schedule run_now requires valid taskId")
			}
			task, err := ops.RunNow(c, tid)
			if err != nil {
				return pluginapi.ScheduledTaskRunNowResponse{}, err
			}
			return pluginapi.ScheduledTaskRunNowResponse{Task: task, SessionID: task.LastSessionID}, nil
		})
	case pluginapi.WakeupActionCheckDue:
		return invokeWorktreeOp(ctx, req.Payload, func(c context.Context, _ pluginapi.ScheduledTaskCheckDueRequest) (pluginapi.ScheduledTaskCheckDueResponse, error) {
			triggered := ops.CheckDue(c)
			return pluginapi.ScheduledTaskCheckDueResponse{
				Triggered:          triggered,
				Tasks:              nonNilScheduledTasks(ops.ListTasks()),
				UnseenFailureCount: len(ops.UnseenFailures()),
			}, nil
		})
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown wakeups.schedule action %q", action))
	}
}

func nonNilScheduledTasks(tasks []pluginapi.ScheduledTask) []pluginapi.ScheduledTask {
	if tasks == nil {
		return []pluginapi.ScheduledTask{}
	}
	return tasks
}

func marshalWorktreeCollabResult(ctx context.Context, res any, err error) (json.RawMessage, error) {
	if err != nil {
		return nil, mapWorktreeCollabErr(ctx, err)
	}
	return MarshalJSON(res)
}

func mapWorktreeCollabErr(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, ErrScheduledEmptyName), errors.Is(err, ErrScheduledEmptyPrompt),
		errors.Is(err, ErrScheduledInvalidKind), errors.Is(err, ErrScheduledInvalidDailyTime),
		errors.Is(err, ErrScheduledInvalidInterval):
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
	case errors.Is(err, ErrScheduledTaskNotFound), errors.Is(err, wt.ErrWorktreeMissing), errors.Is(err, wt.ErrBaseMissing):
		return pluginapi.NewError(pluginapi.CodeNotFound, err.Error())
	case errors.Is(err, ErrScheduledTaskAlreadyRunning), errors.Is(err, wt.ErrSessionRunning), errors.Is(err, wt.ErrMainRepoBusy):
		return pluginapi.NewError(pluginapi.CodeBusy, err.Error())
	case errors.Is(err, ErrScheduledHostUnavailable), errors.Is(err, wt.ErrGitTooOldForMergeTree):
		return pluginapi.NewError(pluginapi.CodeUnsupported, err.Error())
	default:
		return MapErr(ctx, err)
	}
}

func (o *coordinatorWorktreeOps) Status(ctx context.Context, req pluginapi.WorktreeStatusRequest) (pluginapi.WorktreeStatusResponse, error) {
	resp := pluginapi.WorktreeStatusResponse{SessionID: req.SessionID, ProjectID: req.ProjectID}
	if req.ProjectID != "" {
		resp.ProjectPicked = o.coord.PickForProject(req.ProjectID)
	}
	if req.SessionID == "" {
		return resp, nil
	}
	var snap wt.WorktreeRiskSnapshot
	var ok bool
	var err error
	if req.Refresh {
		snap, ok, err = o.coord.ProbeAndCache(ctx, req.SessionID)
		if err != nil {
			return pluginapi.WorktreeStatusResponse{}, err
		}
		// 建树失败记录没有活跃工作树，ProbeAndCache 会写入快照但返回 ok=false，补读快照保留错误详情。
		if !ok {
			snap, ok = o.coord.SnapshotOf(req.SessionID)
		}
	} else {
		snap, ok = o.coord.SnapshotOf(req.SessionID)
		if !ok && o.coord.Engine() != nil {
			if rec, exists, gErr := o.coord.Engine().Store().GetSession(req.SessionID); gErr == nil && exists {
				o.coord.SetRecordSnapshot(req.SessionID, rec, nil)
				snap, ok = o.coord.SnapshotOf(req.SessionID)
			}
		}
	}
	if !ok {
		return resp, nil
	}
	rec, st := snap.Record, snap.Probe
	projID, picked := resp.ProjectID, resp.ProjectPicked
	if projID == "" && rec.Project != "" {
		projID, picked = rec.Project, o.coord.PickForProject(rec.Project)
	}
	return pluginapi.WorktreeStatusResponse{
		SessionID: req.SessionID, ProjectID: projID, ProjectPicked: picked,
		HasActiveWorktree: rec.HasActiveWorktree(), Branch: rec.Branch, Base: rec.Base,
		Root: rec.Root, CWD: rec.CWD, RepoRoot: rec.RepoRoot, SubDir: rec.SubDir,
		Detached: snap.Detached, Error: rec.Error, Exists: st.Exists, Dirty: snap.Dirty,
		Uncommitted: append([]string(nil), snap.Uncommitted...), UnmergedCount: snap.UnmergedCount,
		BehindCount: snap.BehindCount, Conflicted: snap.Conflicted,
		ConflictFiles: append([]string(nil), st.ConflictFiles...), CurrentBranch: st.CurrentBranch,
		BranchExists: st.BranchExists, BaseExists: st.BaseExists,
		CreatedAt: rec.CreatedAt, UpdatedAt: rec.UpdatedAt,
	}, nil
}

func (o *coordinatorWorktreeOps) List(ctx context.Context, req pluginapi.WorktreeListRequest) (pluginapi.WorktreeListResponse, error) {
	cfg, err := o.coord.Config()
	if err != nil {
		return pluginapi.WorktreeListResponse{}, err
	}
	list := o.coord.CachedManaged()
	if req.Refresh || list == nil {
		list, err = o.coord.RefreshManaged(ctx, o.activeSessionIDs(ctx))
		if err != nil {
			return pluginapi.WorktreeListResponse{}, err
		}
	}
	items := make([]pluginapi.WorktreeManagedItem, 0, len(list))
	for _, it := range list {
		rec, st := it.Record, it.Probe
		items = append(items, pluginapi.WorktreeManagedItem{
			SessionID: it.SessionID, ProjectID: rec.Project, HasActiveWorktree: rec.HasActiveWorktree(),
			Branch: rec.Branch, Base: rec.Base, Root: rec.Root, CWD: rec.CWD, RepoRoot: rec.RepoRoot,
			SubDir: rec.SubDir, Detached: rec.Detached, Error: rec.Error, Exists: st.Exists, Dirty: st.Dirty,
			Uncommitted: append([]string(nil), st.Uncommitted...), UnmergedCount: st.UnmergedCount,
			BehindCount: st.BehindCount, Conflicted: st.Conflicted, ConflictFiles: append([]string(nil), st.ConflictFiles...),
			CurrentBranch: st.CurrentBranch, BranchExists: st.BranchExists, BaseExists: st.BaseExists,
			CreatedAt: rec.CreatedAt, UpdatedAt: rec.UpdatedAt, Active: it.Active,
		})
	}
	return pluginapi.WorktreeListResponse{
		Items:           items,
		Config:          pluginapi.WorktreeConfig(cfg),
		ResolvedRootDir: o.coord.ResolvedRootDir(cfg),
	}, nil
}

func (o *coordinatorWorktreeOps) GetConfig(_ context.Context) (pluginapi.WorktreeConfigResponse, error) {
	cfg, err := o.coord.Config()
	if err != nil {
		return pluginapi.WorktreeConfigResponse{}, err
	}
	return pluginapi.WorktreeConfigResponse{Config: pluginapi.WorktreeConfig(cfg), ResolvedRootDir: o.coord.ResolvedRootDir(cfg)}, nil
}

func (o *coordinatorWorktreeOps) SaveConfig(ctx context.Context, req pluginapi.WorktreeSaveConfigRequest) (pluginapi.WorktreeConfigResponse, error) {
	norm := wt.Config(req.Config).Normalize()
	if err := o.coord.SaveConfig(norm); err != nil {
		return pluginapi.WorktreeConfigResponse{}, err
	}
	o.notifyChanged(ctx, "")
	return pluginapi.WorktreeConfigResponse{Config: pluginapi.WorktreeConfig(norm), ResolvedRootDir: o.coord.ResolvedRootDir(norm)}, nil
}

func (o *coordinatorWorktreeOps) SetProjectPick(ctx context.Context, req pluginapi.WorktreeSetProjectPickRequest) (pluginapi.WorktreeSetProjectPickResponse, error) {
	o.coord.SetPickForProject(req.ProjectID, req.Enabled)
	o.notifyChanged(ctx, "")
	return pluginapi.WorktreeSetProjectPickResponse{ProjectID: req.ProjectID, Enabled: o.coord.PickForProject(req.ProjectID)}, nil
}

func (o *coordinatorWorktreeOps) Sync(ctx context.Context, req pluginapi.WorktreeSyncRequest) (pluginapi.WorktreeSyncResponse, error) {
	running := o.isSessionRunning(ctx, req.SessionID)
	if req.Abort {
		if running {
			return pluginapi.WorktreeSyncResponse{}, wt.ErrSessionRunning
		}
		base := ""
		if snap, ok := o.coord.SnapshotOf(req.SessionID); ok {
			base = snap.Record.Base
		}
		if err := o.coord.AbortSync(ctx, req.SessionID); err != nil {
			return pluginapi.WorktreeSyncResponse{}, err
		}
		o.notifyChanged(ctx, req.SessionID)
		return pluginapi.WorktreeSyncResponse{Aborted: true, BaseBranch: base}, nil
	}
	res, err := o.coord.SyncFromBase(ctx, req.SessionID, running)
	o.notifyChanged(ctx, req.SessionID)
	if err != nil {
		if errors.Is(err, wt.ErrWorktreeDirty) && res.UncommittedCount > 0 {
			return pluginapi.WorktreeSyncResponse{}, fmt.Errorf("%w (%d uncommitted files)", err, res.UncommittedCount)
		}
		return pluginapi.WorktreeSyncResponse{}, err
	}
	return pluginapi.WorktreeSyncResponse{
		AlreadyUpToDate: res.AlreadyUpToDate, Commits: res.Commits, UncommittedCount: res.UncommittedCount,
		Conflicted: res.Conflicted, ConflictFiles: append([]string(nil), res.ConflictFiles...), BaseBranch: res.BaseBranch,
	}, nil
}

func (o *coordinatorWorktreeOps) Merge(ctx context.Context, req pluginapi.WorktreeMergeRequest) (pluginapi.WorktreeMergeResponse, error) {
	res, err := o.coord.MergeToBase(ctx, req.SessionID, o.isSessionRunning(ctx, req.SessionID))
	o.notifyChanged(ctx, req.SessionID)
	if err != nil {
		switch {
		case errors.Is(err, wt.ErrWorktreeDirty) && res.UncommittedCount > 0:
			return pluginapi.WorktreeMergeResponse{}, fmt.Errorf("%w (%d uncommitted files)", err, res.UncommittedCount)
		case errors.Is(err, wt.ErrMergeConflict) && len(res.ConflictFiles) > 0 && !strings.Contains(err.Error(), res.ConflictFiles[0]):
			return pluginapi.WorktreeMergeResponse{}, fmt.Errorf("%w (%s)", err, strings.Join(res.ConflictFiles, ", "))
		default:
			return pluginapi.WorktreeMergeResponse{}, err
		}
	}
	return pluginapi.WorktreeMergeResponse{
		AlreadyUpToDate: res.AlreadyUpToDate, Commits: res.Commits, UncommittedCount: res.UncommittedCount,
		ConflictFiles: append([]string(nil), res.ConflictFiles...), ElsewherePath: res.ElsewherePath,
		MergedCommit: res.MergedCommit, Method: res.Method, BaseBranch: res.BaseBranch, SourceBranch: res.SourceBranch,
	}, nil
}

func (o *coordinatorWorktreeOps) Remove(ctx context.Context, req pluginapi.WorktreeRemoveRequest) (pluginapi.WorktreeRemoveResponse, error) {
	branch := ""
	if snap, ok := o.coord.SnapshotOf(req.SessionID); ok {
		branch = snap.Record.Branch
	} else if o.coord.Engine() != nil {
		if rec, exists, gErr := o.coord.Engine().Store().GetSession(req.SessionID); gErr == nil && exists {
			branch = rec.Branch
		}
	}
	if !req.ClearErrorOnly && o.isSessionRunning(ctx, req.SessionID) {
		return pluginapi.WorktreeRemoveResponse{}, wt.ErrSessionRunning
	}
	var err error
	switch {
	case req.ClearErrorOnly:
		err = o.coord.ClearError(req.SessionID)
	case req.Force:
		err = o.coord.RemoveOnDelete(ctx, req.SessionID)
	default:
		err = o.coord.RemoveSafe(ctx, req.SessionID)
	}
	if err != nil {
		return pluginapi.WorktreeRemoveResponse{}, err
	}
	o.notifyChanged(ctx, req.SessionID)
	return pluginapi.WorktreeRemoveResponse{OK: true, SessionID: req.SessionID, Branch: branch}, nil
}

func (o *coordinatorWorktreeOps) Clean(ctx context.Context, req pluginapi.WorktreeCleanRequest) (pluginapi.WorktreeCleanResponse, error) {
	res, err := o.coord.AutoClean(ctx, o.activeSessionIDs(ctx), req.IgnoreAutoCleanFlag)
	if err != nil {
		return pluginapi.WorktreeCleanResponse{}, err
	}
	o.notifyChanged(ctx, "")
	return pluginapi.WorktreeCleanResponse{
		CleanedSessionIDs: append([]string(nil), res.CleanedSessionIDs...),
		SkippedDirty:      res.SkippedDirty,
		SkippedActive:     res.SkippedActive,
	}, nil
}

func (o *coordinatorWorktreeOps) isSessionRunning(ctx context.Context, sessionID string) bool {
	return o.hooks.IsSessionRunning != nil && o.hooks.IsSessionRunning(ctx, sessionID)
}

func (o *coordinatorWorktreeOps) activeSessionIDs(ctx context.Context) map[string]bool {
	if o.hooks.ActiveSessionIDs != nil {
		return o.hooks.ActiveSessionIDs(ctx)
	}
	out := map[string]bool{}
	if o.hooks.Store != nil {
		if list, err := o.hooks.Store.List(ctx); err == nil {
			for _, s := range list {
				if !s.Archived {
					out[s.ID] = true
				}
			}
		}
	}
	return out
}

func (o *coordinatorWorktreeOps) notifyChanged(ctx context.Context, sessionID string) {
	if o.hooks.OnChanged != nil {
		o.hooks.OnChanged(ctx, sessionID)
	}
}

// ParseScheduledDailyTime 严格解析 24 小时制 HH:MM（00:00..23:59），返回时、分与规范化文本。
func ParseScheduledDailyTime(raw string) (hour, minute int, normalized string, err error) {
	s := strings.TrimSpace(raw)
	parsed, parseErr := time.Parse("15:04", s)
	if parseErr != nil || len(s) != 5 || parsed.Format("15:04") != s {
		return 0, 0, "", fmt.Errorf("%w: %q", ErrScheduledInvalidDailyTime, raw)
	}
	return parsed.Hour(), parsed.Minute(), s, nil
}

// ValidateScheduledTask 归一化并严格校验持久化定时任务的必填字段与调度参数。
func ValidateScheduledTask(task *pluginapi.ScheduledTask) error {
	if task == nil {
		return ErrScheduledEmptyName
	}
	for _, f := range []*string{
		&task.ID, &task.Name, &task.Prompt, &task.ProjectID, &task.CWD,
		&task.AgentID, &task.Kind, &task.DailyTime, &task.LastSessionID, &task.LastError,
	} {
		*f = strings.TrimSpace(*f)
	}
	if task.Name == "" {
		return ErrScheduledEmptyName
	}
	if task.Prompt == "" {
		return ErrScheduledEmptyPrompt
	}
	switch task.Kind {
	case pluginapi.ScheduledTaskKindDaily:
		_, _, norm, err := ParseScheduledDailyTime(task.DailyTime)
		if err != nil {
			return err
		}
		task.DailyTime = norm
	case pluginapi.ScheduledTaskKindInterval:
		if task.IntervalMinutes < 1 {
			return fmt.Errorf("%w: %d", ErrScheduledInvalidInterval, task.IntervalMinutes)
		}
	default:
		return fmt.Errorf("%w: %q", ErrScheduledInvalidKind, task.Kind)
	}
	switch task.LastStatus {
	case pluginapi.ScheduledTaskStatusIdle, pluginapi.ScheduledTaskStatusRunning,
		pluginapi.ScheduledTaskStatusDone, pluginapi.ScheduledTaskStatusFailed:
	default:
		task.LastStatus = pluginapi.ScheduledTaskStatusIdle
	}
	return nil
}

// ScheduledNextRunAt 计算任务在参考时刻 from 之后严格到来的下一次触发时间。
func ScheduledNextRunAt(task pluginapi.ScheduledTask, from time.Time) (time.Time, bool) {
	if from.IsZero() {
		return time.Time{}, false
	}
	switch task.Kind {
	case pluginapi.ScheduledTaskKindDaily:
		hour, minute, _, err := ParseScheduledDailyTime(task.DailyTime)
		if err != nil {
			return time.Time{}, false
		}
		cand := time.Date(from.Year(), from.Month(), from.Day(), hour, minute, 0, 0, from.Location())
		if !cand.After(from) {
			cand = time.Date(from.Year(), from.Month(), from.Day()+1, hour, minute, 0, 0, from.Location())
		}
		return cand, true
	case pluginapi.ScheduledTaskKindInterval:
		if task.IntervalMinutes < 1 {
			return time.Time{}, false
		}
		return from.Add(time.Duration(task.IntervalMinutes) * time.Minute), true
	default:
		return time.Time{}, false
	}
}

// ScheduledWasMissedSince 判断启用中的任务在当前时刻 now 是否已到达或错过触发周期。
func ScheduledWasMissedSince(task pluginapi.ScheduledTask, now time.Time) bool {
	if !task.Enabled || now.IsZero() {
		return false
	}
	anchor, ok := scheduledTaskAnchor(task, now.Location())
	if !ok {
		return false
	}
	due, ok := ScheduledNextRunAt(task, anchor)
	return ok && !now.Before(due)
}

// ComputeScheduledNextRunAt 返回启用任务相对当前时刻 now 的下一次计划运行时间。
func ComputeScheduledNextRunAt(task pluginapi.ScheduledTask, now time.Time) (time.Time, bool) {
	if !task.Enabled || now.IsZero() {
		return time.Time{}, false
	}
	if anchor, ok := scheduledTaskAnchor(task, now.Location()); ok {
		if due, ok := ScheduledNextRunAt(task, anchor); ok && due.After(now) {
			return due, true
		}
	}
	return ScheduledNextRunAt(task, now)
}

func scheduledTaskAnchor(task pluginapi.ScheduledTask, loc *time.Location) (time.Time, bool) {
	if loc == nil {
		loc = time.Local
	}
	if task.LastRunAt > 0 {
		return time.UnixMilli(task.LastRunAt).In(loc), true
	}
	if task.CreatedAt > 0 {
		return time.UnixMilli(task.CreatedAt).In(loc), true
	}
	return time.Time{}, false
}

func withScheduledNextRunAt(task pluginapi.ScheduledTask, now time.Time) pluginapi.ScheduledTask {
	task.NextRunAt = 0
	if next, ok := ComputeScheduledNextRunAt(task, now); ok {
		task.NextRunAt = next.UnixMilli()
	}
	return task
}
