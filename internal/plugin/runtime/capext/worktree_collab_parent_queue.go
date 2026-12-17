// worktree_collab_parent_queue.go 实现父会话安全派单队列（parent.enqueue 全部 5 动作）、
// 父会话截断/删除级联清理事务，以及协作任务账本五动作（register/update/get/list/cancel_task，含跨插件归属隔离）。
package capext

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/session"
)

const (
	// ParentDeliverModeSendNow 表示立刻中断/发出父会话中已排队的指定条目（走 SendQueueItemNow）。
	ParentDeliverModeSendNow = "send_now"
	// ParentDeliverModeTransferToChild 表示将父会话排队项（含完整附件与文件引用）原子转发到侧聊子会话并在受理后清除源项。
	ParentDeliverModeTransferToChild = "transfer_to_child"
)

// ParentQueueOps 抽象宿主侧 parent.enqueue 能力的全部 5 个父队列投递/管理动作与父/侧聊会话截断/删除级联清理事务。
type ParentQueueOps interface {
	Enqueue(ctx context.Context, fromPlugin string, req pluginapi.ParentEnqueueRequest) (pluginapi.ParentEnqueueResponse, error)
	Send(ctx context.Context, fromPlugin string, req pluginapi.ParentEnqueueRequest) (pluginapi.ParentEnqueueResponse, error)
	Steer(ctx context.Context, fromPlugin string, req pluginapi.ParentEnqueueRequest) (pluginapi.ParentEnqueueResponse, error)
	Clear(ctx context.Context, req pluginapi.ParentEnqueueClearRequest) (pluginapi.ParentEnqueueClearResponse, error)
	List(ctx context.Context, req pluginapi.ParentEnqueueListRequest) (pluginapi.ParentEnqueueListResponse, error)
	CascadeParentTruncated(ctx context.Context, parentID string) (ParentCascadeResult, error)
	CascadeSideChatTruncated(ctx context.Context, parentID, childID string, removedToolCallIDs []string) (ParentCascadeResult, error)
	CascadeParentDeleted(ctx context.Context, sessionID string) (ParentCascadeResult, error)
}

// ParentCascadeResult 汇总父会话截断或删除级联清理事务取消的任务、停跑的子会话与清空的队列条目 ID。
type ParentCascadeResult struct {
	SessionID         string
	CancelledTaskIDs  []string
	StoppedSessionIDs []string
	ClearedQueueIDs   []string
}

// ParentQueueConfig 配置 DefaultParentQueueOps 所需的会话库、任务账本、UI 队列同步与空转推泵回调。
type ParentQueueConfig struct {
	Store             *session.Store
	TaskLedger        *delivery.TaskLedger
	SessionOps        SessionOps
	SyncQueueAppend   func(ctx context.Context, parentID string, item session.QueueItem) error
	SyncQueueRemove   func(ctx context.Context, parentID string, removedIDs []string) error
	IsParentIdle      func(ctx context.Context, parentID string) bool
	PumpIdleQueueHead func(ctx context.Context, parentID string) (startedItemID string, pumped bool)
	SendSession       func(ctx context.Context, parentID, text string) (turnID string, err error)
	SendQueueItemNow  func(ctx context.Context, parentID, itemID string) error
	TransferQueueItem func(ctx context.Context, parentID, childID, itemID string) error
	SteerSession      func(ctx context.Context, parentID, text string) error
	StopSession       func(ctx context.Context, sessionID string) error
	Clock             func() time.Time
}

// DefaultParentQueueOps 是 ParentQueueOps 的宿主默认实现，串联 SQLite 排队落盘、UI 同步、空转推泵与级联清理。
type DefaultParentQueueOps struct {
	cfg ParentQueueConfig
}

var _ ParentQueueOps = (*DefaultParentQueueOps)(nil)

// NewDefaultParentQueueOps 构造默认父会话排队与级联清理事务实现。
func NewDefaultParentQueueOps(cfg ParentQueueConfig) *DefaultParentQueueOps {
	return &DefaultParentQueueOps{cfg: cfg}
}

func (p *DefaultParentQueueOps) now() time.Time {
	if p != nil && p.cfg.Clock != nil {
		return p.cfg.Clock()
	}
	return time.Now()
}

// Enqueue 一次完成父会话 SQLite 队列落盘、UI SessionView.Queue 同步回调以及空闲时 PumpIdleQueueHead 推泵。
func (p *DefaultParentQueueOps) Enqueue(ctx context.Context, fromPlugin string, req pluginapi.ParentEnqueueRequest) (pluginapi.ParentEnqueueResponse, error) {
	if p == nil {
		return pluginapi.ParentEnqueueResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "parent queue ops not configured")
	}
	parentID, text, err := validateParentEnqueueRequest(req, "enqueue")
	if err != nil {
		return pluginapi.ParentEnqueueResponse{}, err
	}
	if req.DeliverMode == pluginapi.ParentDeliverModeSend {
		return p.Send(ctx, fromPlugin, req)
	}
	if req.DeliverMode == pluginapi.ParentDeliverModeSteer || req.Steer {
		return p.Steer(ctx, fromPlugin, req)
	}
	if p.cfg.Store == nil {
		return pluginapi.ParentEnqueueResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "session store is not configured")
	}
	item := buildParentQueueItem(parentID, fromPlugin, text, req, p.now().UnixMilli())
	saved, err := p.cfg.Store.Enqueue(ctx, parentID, item)
	if err != nil {
		return pluginapi.ParentEnqueueResponse{}, MapErr(ctx, err)
	}
	if err := p.syncQueueAppendOrRollback(ctx, parentID, saved); err != nil {
		return pluginapi.ParentEnqueueResponse{}, err
	}
	pumped := false
	if req.PumpIfIdle && p.cfg.PumpIdleQueueHead != nil && (p.cfg.IsParentIdle == nil || p.cfg.IsParentIdle(ctx, parentID)) {
		_, pumped = p.cfg.PumpIdleQueueHead(ctx, parentID)
	}
	qLen := 0
	if items, lErr := p.cfg.Store.ListQueue(ctx, parentID); lErr == nil {
		qLen = len(items)
	}
	return pluginapi.ParentEnqueueResponse{
		OK: true, ParentSessionID: parentID, SessionID: parentID,
		QueueItemID: saved.ID, Queued: true, Pumped: pumped, QueueLen: qLen,
	}, nil
}

func (p *DefaultParentQueueOps) syncQueueAppendOrRollback(ctx context.Context, parentID string, saved session.QueueItem) error {
	if p.cfg.SyncQueueAppend == nil {
		return nil
	}
	if err := p.cfg.SyncQueueAppend(ctx, parentID, saved); err != nil {
		// UI 同步失败时立即回滚 SQLite 排队条目，防止磁盘与内存队列分裂。
		cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_ = p.cfg.Store.RemoveQueueItem(cleanCtx, parentID, saved.ID)
		cancel()
		return MapErr(ctx, err)
	}
	return nil
}

// Send 向目标父会话立即发送一条新消息，或按 DeliverMode 执行排队项立即发出（send_now）/原子转发至子会话（transfer_to_child）。
func (p *DefaultParentQueueOps) Send(ctx context.Context, _ string, req pluginapi.ParentEnqueueRequest) (pluginapi.ParentEnqueueResponse, error) {
	if p == nil {
		return pluginapi.ParentEnqueueResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "parent queue ops not configured")
	}
	origin := strings.ToLower(strings.TrimSpace(req.Origin))
	mode := strings.ToLower(strings.TrimSpace(req.DeliverMode))
	switch {
	case origin == ParentDeliverModeSendNow || mode == ParentDeliverModeSendNow:
		parentID, itemID := pickFirst(req.ParentSessionID, req.SessionID), pickFirst(req.TaskID, req.DisplayText)
		if !IsSafeID(parentID) || strings.TrimSpace(itemID) == "" {
			return pluginapi.ParentEnqueueResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "send_now requires valid parentSessionId and itemId")
		}
		if p.cfg.SendQueueItemNow == nil {
			return pluginapi.ParentEnqueueResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "send_now handler is not configured")
		}
		if err := p.cfg.SendQueueItemNow(ctx, parentID, itemID); err != nil {
			return pluginapi.ParentEnqueueResponse{}, MapErr(ctx, err)
		}
		return pluginapi.ParentEnqueueResponse{OK: true, ParentSessionID: parentID, SessionID: parentID, QueueItemID: itemID}, nil
	case origin == ParentDeliverModeTransferToChild || mode == ParentDeliverModeTransferToChild:
		parentID := pickFirst(req.ParentSessionID, req.SessionID)
		childID := strings.TrimSpace(req.ChildID)
		itemID := pickFirst(req.TaskID, req.DisplayText)
		if !IsSafeID(parentID) || !IsSafeID(childID) || strings.TrimSpace(itemID) == "" {
			return pluginapi.ParentEnqueueResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "transfer_to_child requires parentSessionId, childId, and itemId")
		}
		if p.cfg.TransferQueueItem == nil {
			return pluginapi.ParentEnqueueResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "transfer_to_child handler is not configured")
		}
		if err := p.cfg.TransferQueueItem(ctx, parentID, childID, itemID); err != nil {
			return pluginapi.ParentEnqueueResponse{}, MapErr(ctx, err)
		}
		return pluginapi.ParentEnqueueResponse{OK: true, ParentSessionID: parentID, SessionID: parentID, QueueItemID: itemID}, nil
	}
	parentID, text, err := validateParentEnqueueRequest(req, "send")
	if err != nil {
		return pluginapi.ParentEnqueueResponse{}, err
	}
	var turnID string
	switch {
	case p.cfg.SendSession != nil:
		turnID, err = p.cfg.SendSession(ctx, parentID, text)
	case p.cfg.SessionOps != nil:
		turnID, err = p.cfg.SessionOps.SendSession(ctx, parentID, text)
	default:
		return pluginapi.ParentEnqueueResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "parent send handler is not configured")
	}
	if err != nil {
		return pluginapi.ParentEnqueueResponse{}, MapErr(ctx, err)
	}
	return pluginapi.ParentEnqueueResponse{OK: true, ParentSessionID: parentID, SessionID: parentID, TurnID: turnID}, nil
}

// Steer 向运行中的父会话发起插话纠偏；未提供即时插话回调时回落写入 SQLite Steered 队列并同步 UI。
func (p *DefaultParentQueueOps) Steer(ctx context.Context, fromPlugin string, req pluginapi.ParentEnqueueRequest) (pluginapi.ParentEnqueueResponse, error) {
	if p == nil {
		return pluginapi.ParentEnqueueResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "parent queue ops not configured")
	}
	parentID, text, err := validateParentEnqueueRequest(req, "steer")
	if err != nil {
		return pluginapi.ParentEnqueueResponse{}, err
	}
	switch {
	case p.cfg.SteerSession != nil:
		if err := p.cfg.SteerSession(ctx, parentID, text); err != nil {
			return pluginapi.ParentEnqueueResponse{}, MapErr(ctx, err)
		}
		return pluginapi.ParentEnqueueResponse{OK: true, ParentSessionID: parentID, SessionID: parentID}, nil
	case p.cfg.SessionOps != nil:
		if err := p.cfg.SessionOps.SteerSession(ctx, parentID, text); err != nil {
			return pluginapi.ParentEnqueueResponse{}, MapErr(ctx, err)
		}
		return pluginapi.ParentEnqueueResponse{OK: true, ParentSessionID: parentID, SessionID: parentID}, nil
	case p.cfg.Store != nil:
		item := buildParentQueueItem(parentID, fromPlugin, text, req, p.now().UnixMilli())
		item.Steered = true
		saved, err := p.cfg.Store.PushSteered(ctx, parentID, item)
		if err != nil {
			return pluginapi.ParentEnqueueResponse{}, MapErr(ctx, err)
		}
		if err := p.syncQueueAppendOrRollback(ctx, parentID, saved); err != nil {
			return pluginapi.ParentEnqueueResponse{}, err
		}
		items, _ := p.cfg.Store.ListQueue(ctx, parentID)
		return pluginapi.ParentEnqueueResponse{
			OK: true, ParentSessionID: parentID, SessionID: parentID,
			QueueItemID: saved.ID, Queued: true, QueueLen: len(items),
		}, nil
	default:
		return pluginapi.ParentEnqueueResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "parent steer handler is not configured")
	}
}

// Clear 按父会话与可选条目/子会话/任务/来源维度的过滤条件清理 SQLite 队列条目并同步 UI。
func (p *DefaultParentQueueOps) Clear(ctx context.Context, req pluginapi.ParentEnqueueClearRequest) (pluginapi.ParentEnqueueClearResponse, error) {
	if p == nil || p.cfg.Store == nil {
		return pluginapi.ParentEnqueueClearResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "session store is not configured")
	}
	parentID := pickFirst(req.ParentSessionID, req.SessionID)
	if !IsSafeID(parentID) {
		return pluginapi.ParentEnqueueClearResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "parent.enqueue clear requires valid parentSessionId")
	}
	removed, remaining, err := p.removeMatchingQueueItems(ctx, parentID, func(it session.QueueItem) bool {
		return matchQueueClearFilter(it, req)
	})
	if err != nil {
		return pluginapi.ParentEnqueueClearResponse{}, MapErr(ctx, err)
	}
	return pluginapi.ParentEnqueueClearResponse{
		OK: true, ParentSessionID: parentID, SessionID: parentID,
		Cleared: len(removed), RemovedIDs: removed, QueueLen: remaining,
	}, nil
}

// List 列举父会话待执行队列条目并支持按 ChildID/Origin 过滤。
func (p *DefaultParentQueueOps) List(ctx context.Context, req pluginapi.ParentEnqueueListRequest) (pluginapi.ParentEnqueueListResponse, error) {
	if p == nil || p.cfg.Store == nil {
		return pluginapi.ParentEnqueueListResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "session store is not configured")
	}
	parentID := pickFirst(req.ParentSessionID, req.SessionID)
	if !IsSafeID(parentID) {
		return pluginapi.ParentEnqueueListResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "parent.enqueue list requires valid parentSessionId")
	}
	all, err := p.cfg.Store.ListQueue(ctx, parentID)
	if err != nil {
		return pluginapi.ParentEnqueueListResponse{}, MapErr(ctx, err)
	}
	childFilter, originFilter := strings.TrimSpace(req.ChildID), strings.TrimSpace(req.Origin)
	out := make([]pluginapi.ParentEnqueueItem, 0, len(all))
	for _, it := range all {
		if (childFilter != "" && it.ChildID != childFilter) || (originFilter != "" && it.Origin != originFilter) {
			continue
		}
		out = append(out, queueItemToAPI(it))
	}
	return pluginapi.ParentEnqueueListResponse{
		ParentSessionID: parentID, SessionID: parentID, Items: out, QueueLen: len(all),
	}, nil
}

// CascadeParentTruncated 在父会话撤回/编辑截断时联动取消 TaskLedger 活跃任务（并停跑子会话）+ 清空父会话关联协作排队项。
func (p *DefaultParentQueueOps) CascadeParentTruncated(ctx context.Context, parentID string) (ParentCascadeResult, error) {
	pid := strings.TrimSpace(parentID)
	res := ParentCascadeResult{SessionID: pid}
	if p == nil || pid == "" {
		return res, nil
	}
	if p.cfg.TaskLedger != nil {
		cancelled := p.cfg.TaskLedger.OnSessionTruncated(pid)
		res.CancelledTaskIDs, res.StoppedSessionIDs = p.stopTasksChildren(ctx, cancelled, "")
	}
	if p.cfg.Store != nil {
		removed, _, err := p.removeMatchingQueueItems(ctx, pid, isCollabQueueItem)
		if err != nil {
			return res, err
		}
		res.ClearedQueueIDs = removed
	}
	return res, nil
}

// CascadeSideChatTruncated 在侧聊子会话撤回/编辑截断时仅精准取消关联工具调用的任务与父队列项，不误伤其他子会话或无关任务。
func (p *DefaultParentQueueOps) CascadeSideChatTruncated(ctx context.Context, parentID, childID string, removedToolCallIDs []string) (ParentCascadeResult, error) {
	pid, cid := strings.TrimSpace(parentID), strings.TrimSpace(childID)
	res := ParentCascadeResult{SessionID: cid}
	if p == nil || pid == "" || cid == "" || len(removedToolCallIDs) == 0 {
		return res, nil
	}
	cancelledTaskIDs := map[string]bool{}
	if p.cfg.TaskLedger != nil {
		for _, rec := range p.cfg.TaskLedger.ListForParent(pid) {
			if rec.ChildSessionID != cid || !slices.Contains(removedToolCallIDs, rec.ToolCallID) {
				continue
			}
			if _, changed := p.cfg.TaskLedger.Cancel(rec.ID, delivery.TaskStopParentTruncated); changed {
				res.CancelledTaskIDs = append(res.CancelledTaskIDs, rec.ID)
			}
			cancelledTaskIDs[rec.ID] = true
		}
	}
	if p.cfg.Store != nil {
		removed, _, err := p.removeMatchingQueueItems(ctx, pid, func(it session.QueueItem) bool {
			tid := queueItemTaskID(it)
			return it.ChildID == cid && (cancelledTaskIDs[tid] || cancelledTaskIDs[it.ID] || slices.Contains(removedToolCallIDs, tid))
		})
		if err != nil {
			return res, err
		}
		res.ClearedQueueIDs = removed
	}
	return res, nil
}

// CascadeParentDeleted 在会话永久删除时联动取消并清除 TaskLedger 关联任务（并停跑活跃子会话）+ 清空其关联排队项。
func (p *DefaultParentQueueOps) CascadeParentDeleted(ctx context.Context, sessionID string) (ParentCascadeResult, error) {
	sid := strings.TrimSpace(sessionID)
	res := ParentCascadeResult{SessionID: sid}
	if p == nil || sid == "" {
		return res, nil
	}
	parentOfDeleted := ""
	if p.cfg.Store != nil {
		if sum, err := p.cfg.Store.Get(ctx, sid); err == nil {
			parentOfDeleted = strings.TrimSpace(sum.ParentSessionID)
		}
	}
	if p.cfg.TaskLedger != nil {
		removed := p.cfg.TaskLedger.OnSessionDeleted(sid)
		var stopped []delivery.TaskRecord
		for _, rec := range removed {
			if rec.StopReason == delivery.TaskStopParentDeleted {
				stopped = append(stopped, rec)
			}
		}
		res.CancelledTaskIDs, res.StoppedSessionIDs = p.stopTasksChildren(ctx, stopped, sid)
	}
	if p.cfg.Store != nil {
		ownRemoved, _, err := p.removeMatchingQueueItems(ctx, sid, func(session.QueueItem) bool { return true })
		if err != nil {
			return res, err
		}
		res.ClearedQueueIDs = append(res.ClearedQueueIDs, ownRemoved...)
		if parentOfDeleted != "" && parentOfDeleted != sid {
			parentRemoved, _, pErr := p.removeMatchingQueueItems(ctx, parentOfDeleted, func(it session.QueueItem) bool {
				return it.ChildID == sid
			})
			if pErr != nil {
				return res, pErr
			}
			res.ClearedQueueIDs = append(res.ClearedQueueIDs, parentRemoved...)
		}
	}
	return res, nil
}

func (p *DefaultParentQueueOps) removeMatchingQueueItems(ctx context.Context, parentID string, match func(session.QueueItem) bool) ([]string, int, error) {
	items, err := p.cfg.Store.ListQueue(ctx, parentID)
	if err != nil {
		return nil, 0, err
	}
	var removed []string
	remaining := 0
	for _, it := range items {
		if !match(it) {
			remaining++
			continue
		}
		if err := p.cfg.Store.RemoveQueueItem(ctx, parentID, it.ID); err != nil {
			return removed, remaining, err
		}
		removed = append(removed, it.ID)
	}
	if len(removed) > 0 && p.cfg.SyncQueueRemove != nil {
		if err := p.cfg.SyncQueueRemove(ctx, parentID, removed); err != nil {
			return removed, remaining, err
		}
	}
	return removed, remaining, nil
}

func (p *DefaultParentQueueOps) stopTasksChildren(ctx context.Context, tasks []delivery.TaskRecord, skipSessionID string) ([]string, []string) {
	var taskIDs, stopped []string
	seen := map[string]bool{}
	for _, rec := range tasks {
		taskIDs = append(taskIDs, rec.ID)
		cid := strings.TrimSpace(rec.ChildSessionID)
		if cid == "" || cid == skipSessionID || seen[cid] {
			continue
		}
		seen[cid] = true
		if p.cfg.StopSession != nil {
			_ = p.cfg.StopSession(ctx, cid) // 级联停跑子会话，单个失败不阻断其余清理
			stopped = append(stopped, cid)
		} else if p.cfg.SessionOps != nil {
			_ = p.cfg.SessionOps.StopSession(ctx, cid) // 经 SessionOps 停跑子会话
			stopped = append(stopped, cid)
		}
	}
	return taskIDs, stopped
}

// RegisterTask 向宿主 TaskLedger 登记一条协作任务（允许 ChildSessionID 为空以兼容 provider_native 任务）。
func (c *DefaultCollabSubsessionCoordinator) RegisterTask(ctx context.Context, req pluginapi.SubsessionRegisterTaskRequest) (pluginapi.SubsessionRegisterTaskResponse, error) {
	if c == nil || c.cfg.TaskLedger == nil {
		return pluginapi.SubsessionRegisterTaskResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "task ledger is not configured")
	}
	t := req.Task
	if !IsSafeID(strings.TrimSpace(t.ID)) || !IsSafeID(strings.TrimSpace(t.ParentSessionID)) {
		return pluginapi.SubsessionRegisterTaskResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "register_task requires valid task.id and task.parentSessionId")
	}
	if cid := strings.TrimSpace(t.ChildSessionID); cid != "" && !IsSafeID(cid) {
		return pluginapi.SubsessionRegisterTaskResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid childSessionId")
	}
	if t.State != "" && !pluginapi.ValidCollabTaskState(t.State) {
		return pluginapi.SubsessionRegisterTaskResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid task.state")
	}
	if t.Origin != "" && !pluginapi.ValidCollabTaskOrigin(t.Origin) {
		return pluginapi.SubsessionRegisterTaskResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid task.origin")
	}
	rec := snapshotToTaskRecord(t)
	if err := c.cfg.TaskLedger.Upsert(rec); err != nil {
		return pluginapi.SubsessionRegisterTaskResponse{}, MapErr(ctx, err)
	}
	saved, _ := c.cfg.TaskLedger.Get(rec.ID)
	return pluginapi.SubsessionRegisterTaskResponse{
		Task: taskRecordToSnapshot(saved), Version: c.cfg.TaskLedger.ParentVersion(saved.ParentSessionID),
	}, nil
}

// UpdateTask 增量更新已登记协作任务的状态、活动日志、结构化产出或终态摘要（支持 MemoryOnly 高频流式增量写）。
func (c *DefaultCollabSubsessionCoordinator) UpdateTask(ctx context.Context, req pluginapi.SubsessionUpdateTaskRequest) (pluginapi.SubsessionUpdateTaskResponse, error) {
	if c == nil || c.cfg.TaskLedger == nil {
		return pluginapi.SubsessionUpdateTaskResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "task ledger is not configured")
	}
	tid := strings.TrimSpace(req.TaskID)
	if !IsSafeID(tid) {
		return pluginapi.SubsessionUpdateTaskResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "update_task requires valid taskId")
	}
	if req.State != "" && !pluginapi.ValidCollabTaskState(req.State) {
		return pluginapi.SubsessionUpdateTaskResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid task state")
	}
	rec, ok := c.cfg.TaskLedger.Get(tid)
	if !ok {
		return pluginapi.SubsessionUpdateTaskResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "task not found")
	}
	applyTaskUpdate(&rec, req, c.now().UnixMilli())
	var err error
	if req.MemoryOnly {
		err = c.cfg.TaskLedger.UpsertMemory(rec)
	} else {
		err = c.cfg.TaskLedger.Upsert(rec)
	}
	if err != nil {
		return pluginapi.SubsessionUpdateTaskResponse{}, MapErr(ctx, err)
	}
	saved, _ := c.cfg.TaskLedger.Get(tid)
	return pluginapi.SubsessionUpdateTaskResponse{
		Task: taskRecordToSnapshot(saved), Version: c.cfg.TaskLedger.ParentVersion(saved.ParentSessionID),
	}, nil
}

// GetTask 按 TaskID > ChildSessionID > ToolCallID > Query 优先级查询单条协作任务快照。
func (c *DefaultCollabSubsessionCoordinator) GetTask(_ context.Context, req pluginapi.SubsessionGetTaskRequest) (pluginapi.SubsessionGetTaskResponse, error) {
	if c == nil || c.cfg.TaskLedger == nil {
		return pluginapi.SubsessionGetTaskResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "task ledger is not configured")
	}
	tid := strings.TrimSpace(req.TaskID)
	pid := strings.TrimSpace(req.ParentSessionID)
	cid := strings.TrimSpace(req.ChildSessionID)
	callID := strings.TrimSpace(req.ToolCallID)
	query := strings.TrimSpace(req.Query)
	if tid == "" && cid == "" && callID == "" && query == "" {
		return pluginapi.SubsessionGetTaskResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "get_task requires taskId, childSessionId, toolCallId, or query")
	}
	var rec delivery.TaskRecord
	var ok bool
	switch {
	case tid != "":
		rec, ok = c.cfg.TaskLedger.Get(tid)
		if ok && pid != "" && rec.ParentSessionID != pid {
			ok = false
		}
	case cid != "":
		rec, ok = c.cfg.TaskLedger.FindBySession(cid)
		if ok && pid != "" && rec.ParentSessionID != pid {
			ok = false
		}
	case callID != "":
		rec, ok = c.cfg.TaskLedger.FindByToolCall(pid, callID)
	default:
		rec, ok = c.cfg.TaskLedger.ResolveTask(pid, query)
	}
	if !ok {
		return pluginapi.SubsessionGetTaskResponse{Found: false}, nil
	}
	snap := taskRecordToSnapshot(rec)
	return pluginapi.SubsessionGetTaskResponse{Found: true, Task: &snap}, nil
}

// ListTasks 按父会话、归属插件、来源与状态筛选协作任务列表并返回账本版本号。
func (c *DefaultCollabSubsessionCoordinator) ListTasks(_ context.Context, req pluginapi.SubsessionListTasksRequest) (pluginapi.SubsessionListTasksResponse, error) {
	if c == nil || c.cfg.TaskLedger == nil {
		return pluginapi.SubsessionListTasksResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "task ledger is not configured")
	}
	if req.State != "" && !pluginapi.ValidCollabTaskState(req.State) {
		return pluginapi.SubsessionListTasksResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid state filter")
	}
	if req.Origin != "" && !pluginapi.ValidCollabTaskOrigin(req.Origin) {
		return pluginapi.SubsessionListTasksResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid origin filter")
	}
	pid := strings.TrimSpace(req.ParentSessionID)
	var raw []delivery.TaskRecord
	var ver uint64
	if req.IncludeAll || pid == "" {
		raw, ver = c.cfg.TaskLedger.ListAll(), c.cfg.TaskLedger.Version()
	} else {
		raw, ver = c.cfg.TaskLedger.ListForParent(pid), c.cfg.TaskLedger.ParentVersion(pid)
	}
	owner := strings.TrimSpace(req.Owner)
	out := make([]pluginapi.CollabTaskSnapshot, 0, len(raw))
	for _, r := range raw {
		if (owner != "" && r.Owner != owner) || (req.Origin != "" && string(r.Origin) != string(req.Origin)) ||
			(req.State != "" && string(r.State) != string(req.State)) || (req.ActiveOnly && !r.State.IsActive()) {
			continue
		}
		out = append(out, taskRecordToSnapshot(r))
	}
	return pluginapi.SubsessionListTasksResponse{ParentSessionID: pid, Tasks: out, Version: ver}, nil
}

// CancelTask 取消单条协作任务或批量取消父会话下活跃任务，并在 StopSession 为真时停跑关联子会话。
// 当上下文携带调用方插件身份时严格按 Owner 隔离，禁止跨插件取消其他插件任务或误停其子会话。
func (c *DefaultCollabSubsessionCoordinator) CancelTask(ctx context.Context, req pluginapi.SubsessionCancelTaskRequest) (pluginapi.SubsessionCancelTaskResponse, error) {
	if c == nil || c.cfg.TaskLedger == nil {
		return pluginapi.SubsessionCancelTaskResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "task ledger is not configured")
	}
	pid := strings.TrimSpace(req.ParentSessionID)
	tid := strings.TrimSpace(req.TaskID)
	cid := strings.TrimSpace(req.ChildSessionID)
	reason := strings.TrimSpace(req.Reason)
	callerOwner := collabCallerPluginFromContext(ctx)
	if req.CancelAll {
		if !IsSafeID(pid) {
			return pluginapi.SubsessionCancelTaskResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "cancel_task with cancelAll requires valid parentSessionId")
		}
		var cancelled []delivery.TaskRecord
		if callerOwner != "" {
			// 插件侧批量取消仅作用于本插件归属的活跃任务，防止跨插件误杀其他协作插件的任务与子会话。
			for _, rec := range c.cfg.TaskLedger.ListForParent(pid) {
				if !rec.State.IsActive() || strings.TrimSpace(rec.Owner) != callerOwner {
					continue
				}
				if updated, changed := c.cfg.TaskLedger.Cancel(rec.ID, reason); changed {
					cancelled = append(cancelled, updated)
				}
			}
		} else {
			cancelled = c.cfg.TaskLedger.CancelForParent(pid, reason)
		}
		ids := make([]string, 0, len(cancelled))
		var stopErrs map[string]string
		for _, rec := range cancelled {
			ids = append(ids, rec.ID)
			if req.StopSession && rec.ChildSessionID != "" {
				stopErrs = recordChildStopError(stopErrs, rec.ChildSessionID, c.stopChildSession(ctx, rec.ChildSessionID))
			}
		}
		return pluginapi.SubsessionCancelTaskResponse{
			OK: true, Cancelled: len(ids), CancelledIDs: ids, StopErrors: stopErrs, Version: c.cfg.TaskLedger.ParentVersion(pid),
		}, nil
	}
	if tid == "" && cid == "" {
		return pluginapi.SubsessionCancelTaskResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "cancel_task requires taskId, childSessionId, or cancelAll")
	}
	existing, found := c.lookupTask(tid, cid)
	if !found {
		return pluginapi.SubsessionCancelTaskResponse{OK: true, Cancelled: 0}, nil
	}
	if callerOwner != "" && strings.TrimSpace(existing.Owner) != "" && strings.TrimSpace(existing.Owner) != callerOwner {
		return pluginapi.SubsessionCancelTaskResponse{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "cannot cancel task owned by another plugin")
	}
	rec, changed := c.cfg.TaskLedger.Cancel(existing.ID, reason)
	if rec.ID == "" {
		return pluginapi.SubsessionCancelTaskResponse{OK: true, Cancelled: 0}, nil
	}
	var stopErrs map[string]string
	if req.StopSession && rec.ChildSessionID != "" {
		stopErrs = recordChildStopError(stopErrs, rec.ChildSessionID, c.stopChildSession(ctx, rec.ChildSessionID))
	}
	snap := taskRecordToSnapshot(rec)
	resp := pluginapi.SubsessionCancelTaskResponse{
		OK: true, Task: &snap, StopErrors: stopErrs, Version: c.cfg.TaskLedger.ParentVersion(rec.ParentSessionID),
	}
	if changed {
		resp.Cancelled, resp.CancelledIDs = 1, []string{rec.ID}
	}
	return resp, nil
}

func (c *DefaultCollabSubsessionCoordinator) stopChildSession(ctx context.Context, sessionID string) error {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil
	}
	if c.cfg.StopSession != nil {
		return c.cfg.StopSession(ctx, sid)
	}
	if c.cfg.SessionOps != nil {
		return c.cfg.SessionOps.StopSession(ctx, sid)
	}
	return nil
}

func (c *DefaultCollabSubsessionCoordinator) lookupTask(taskID, sessionID string) (delivery.TaskRecord, bool) {
	if c == nil || c.cfg.TaskLedger == nil {
		return delivery.TaskRecord{}, false
	}
	if taskID != "" {
		if rec, ok := c.cfg.TaskLedger.Get(taskID); ok {
			return rec, true
		}
	}
	if sessionID != "" {
		return c.cfg.TaskLedger.FindBySession(sessionID)
	}
	return delivery.TaskRecord{}, false
}
