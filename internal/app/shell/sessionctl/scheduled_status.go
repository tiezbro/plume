// scheduled_status.go 聚合定时任务关联会话的存在性、运行态、子会话忙碌态与待审批状态（零新增锁）。
// 批量入口将只读 SQLite 存在性核验与线程安全协作/后台任务聚合留在 CallUI 之外，主线程仅执行单遍扫描。
package sessionctl

import (
	"context"
	"errors"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/filechanges"
)

const scheduledSubagentOwner = "plume.subagents"

// 只回滚本次写入后未再变更的字段，保留启动期间的用户修改。
func restoreScheduledField[T comparable](field *T, applied, previous T) {
	if *field == applied {
		*field = previous
	}
}

// StartScheduledSessionOnUI 在 UI 主线程挂载定时任务关联会话并启动首轮执行；
// 若启动被前置守卫拒绝（如文件撤销锁定中），按本次新建或修改的资源精确回滚并返回拒绝原因。
func StartScheduledSessionOnUI(
	a *state.App,
	sum session.Summary,
	prompt string,
	model state.ComposerModel,
	startTurn func(view *state.SessionView, text string, images []llm.Content, isContinue bool, model state.ComposerModel, fileRefs ...llm.FileAttachment) bool,
) error {
	if a == nil || startTurn == nil {
		return errors.New("scheduled: turn starter unavailable")
	}
	view, createdView := a.EnsureSessionView(sum.ID)
	if view == nil {
		return errors.New("scheduled: session view unavailable")
	}
	prevSum, hadPrev := a.FindSession(sum.ID)
	var applied session.Summary
	inserted := false
	if !hadPrev {
		inserted = a.InsertSessionSummary(sum, 0)
	} else {
		a.PatchSessionSummary(sum.ID, func(row *session.Summary) {
			if sum.Title != "" {
				row.Title = sum.Title
			}
			row.TitleEdited = row.TitleEdited || sum.TitleEdited
			if sum.ProjectID != "" {
				row.ProjectID = sum.ProjectID
			}
			if sum.CWD != "" {
				row.CWD = sum.CWD
			}
			if sum.Model != "" {
				row.Model = sum.Model
			}
			if sum.Model != "" || sum.HarnessID != "" {
				row.HarnessID = sum.HarnessID
			}
			if sum.ThinkingEffort != "" {
				row.ThinkingEffort = sum.ThinkingEffort
			}
			row.UpdatedAt = max(row.UpdatedAt, sum.UpdatedAt)
			applied = *row
		})
	}
	if startTurn(view, prompt, nil, false, model) {
		a.Signals.Notify(kit.DomainSidebar)
		return nil
	}
	// 因为首轮被拒绝启动，所以仅按本次新建视图与本次实际改动的字段精确回滚，不覆盖并发新写入。
	if createdView {
		view.Disposed = true
		a.DetachSessionView(sum.ID, view)
	}
	if inserted {
		a.RemoveSessionSummaries(map[string]bool{sum.ID: true})
	} else if hadPrev {
		a.PatchSessionSummary(sum.ID, func(row *session.Summary) {
			restoreScheduledField(&row.Title, applied.Title, prevSum.Title)
			restoreScheduledField(&row.TitleEdited, applied.TitleEdited, prevSum.TitleEdited)
			restoreScheduledField(&row.ProjectID, applied.ProjectID, prevSum.ProjectID)
			restoreScheduledField(&row.CWD, applied.CWD, prevSum.CWD)
			restoreScheduledField(&row.Model, applied.Model, prevSum.Model)
			restoreScheduledField(&row.HarnessID, applied.HarnessID, prevSum.HarnessID)
			restoreScheduledField(&row.ThinkingEffort, applied.ThinkingEffort, prevSum.ThinkingEffort)
			restoreScheduledField(&row.UpdatedAt, applied.UpdatedAt, prevSum.UpdatedAt)
		})
	}
	a.Signals.Notify(kit.DomainSidebar, kit.DomainChat)
	if fc := a.AgentRuntime.Workflow.FileChanges; fc != nil && fc.Lock.IsUndoing() {
		return filechanges.ErrUndoBusy
	}
	return errors.New("scheduled: failed to start turn")
}

// InspectScheduledSessions 批量探测定时任务最近运行会话的存在性、实时忙碌态与待审批状态。
// SQLite 主键存在性核验、协作子任务与一次性后台命令在 CallUI 之外一次性聚合，
// CallUI 主线程内仅做单遍无锁扫描（Approvals 与 Sessions），消除逐项查库与反复全表遍历。
func InspectScheduledSessions(
	ctx context.Context,
	a *state.App,
	isTracked func(string) bool,
	sessionIDs []string,
	onStoreErr func(error),
) map[string]pluginapi.ScheduledTaskSessionStatus {
	if a == nil || a.RT == nil || len(sessionIDs) == 0 {
		return nil
	}

	uniqueIDs := make([]string, 0, len(sessionIDs))
	targetSet := make(map[string]struct{}, len(sessionIDs))
	for _, raw := range sessionIDs {
		sid := strings.TrimSpace(raw)
		if sid == "" {
			continue
		}
		if _, dup := targetSet[sid]; dup {
			continue
		}
		targetSet[sid] = struct{}{}
		uniqueIDs = append(uniqueIDs, sid)
	}
	if len(uniqueIDs) == 0 {
		return nil
	}

	rt := a.RT
	var existing map[string]struct{}
	if rt.Data != nil && rt.Data.Store != nil {
		var err error
		existing, err = rt.Data.Store.ExistingIDs(ctx, uniqueIDs)
		if err != nil && onStoreErr != nil {
			onStoreErr(err)
		}
	}

	// 线程安全运行态（Collab 子任务/等待器、一次性 BgJobs 与调度器追踪态）留在 CallUI 之外批量聚合，避免阻塞主线程。
	collabBusy := collectCollabBusyParents(rt.Collab, uniqueIDs)
	var bgBusy map[string]struct{}
	if rt.Ext != nil {
		bgBusy = collectBlockingBgJobSessions(rt.Ext.BgJobs)
	}

	out := make(map[string]pluginapi.ScheduledTaskSessionStatus, len(uniqueIDs))
	for _, sid := range uniqueIDs {
		_, exists := existing[sid]
		_, cBusy := collabBusy[sid]
		_, bBusy := bgBusy[sid]
		tracked := isTracked != nil && isTracked(sid)
		out[sid] = pluginapi.ScheduledTaskSessionStatus{
			Exists:  exists,
			Running: tracked || cBusy || bBusy,
		}
	}

	if ctx != nil && ctx.Err() != nil {
		return out
	}

	// 主线程仅触碰无锁 UI 状态（Approvals / Sessions / Views），单遍整理后供整批任务复用。
	_ = rt.CallUI(ctx, func() {
		approvals := collectPendingApprovalSessions(a.AgentRuntime.Approvals)
		inMem := make(map[string]struct{}, len(uniqueIDs))
		var subagentsByParent map[string][]string

		for _, s := range a.Sessions {
			if _, ok := targetSet[s.ID]; ok {
				inMem[s.ID] = struct{}{}
			}
			if isScheduledSubagentSession(s) {
				if _, ok := targetSet[s.ParentSessionID]; ok {
					if subagentsByParent == nil {
						subagentsByParent = make(map[string][]string)
					}
					subagentsByParent[s.ParentSessionID] = append(subagentsByParent[s.ParentSessionID], s.ID)
				}
			}
		}

		for _, sid := range uniqueIDs {
			st := out[sid]
			_, foundInMem := inMem[sid]
			st.Exists = st.Exists || foundInMem || (a.Views != nil && a.Views[sid] != nil)
			running := st.Running || a.IsRunning(sid)
			_, waiting := approvals[sid]

			for _, childID := range subagentsByParent[sid] {
				if !running && (a.IsRunning(childID) || (isTracked != nil && isTracked(childID))) {
					running = true
				}
				if !waiting {
					_, waiting = approvals[childID]
				}
				if running && waiting {
					break
				}
			}

			st.Running = running
			st.WaitingApproval = waiting
			out[sid] = st
		}
	})
	return out
}

// ScheduledSessionLiveStateOnUI 在主线程判定单个定时任务关联会话的实时运行态与待审批状态。
// 与批量探测共用同一组子会话、待审批、协作任务与后台命令判定语义，须在 UI 主线程调用。
func ScheduledSessionLiveStateOnUI(a *state.App, isTracked func(string) bool, sid string) (running, waiting bool) {
	if a == nil || sid == "" {
		return false, false
	}

	waiting = hasPendingApprovalOnUI(a.AgentRuntime.Approvals, sid)
	running = a.IsRunning(sid)
	for _, s := range a.Sessions {
		if s.ParentSessionID == sid && isScheduledSubagentSession(s) {
			tracked := isTracked != nil && isTracked(s.ID)
			waiting = waiting || hasPendingApprovalOnUI(a.AgentRuntime.Approvals, s.ID)
			running = running || a.IsRunning(s.ID) || tracked
		}
	}
	if running {
		return true, waiting
	}

	if a.RT != nil && a.RT.Collab != nil && hasPendingCollabForParent(a.RT.Collab, sid) {
		return true, waiting
	}
	if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.BgJobs != nil {
		for _, job := range a.RT.Ext.BgJobs.List(sid) {
			if isBlockingScheduledBgJob(job) {
				return true, waiting
			}
		}
	}
	return false, waiting
}

func isScheduledSubagentSession(s session.Summary) bool {
	return strings.TrimSpace(s.Owner) == scheduledSubagentOwner
}

func isBlockingScheduledBgJob(job bgjobs.JobSnapshot) bool {
	st := strings.ToLower(strings.TrimSpace(string(job.Status)))
	return job.FinishedAt == nil &&
		(st == "running" || st == "stopping") &&
		!job.Standing &&
		!strings.EqualFold(strings.TrimSpace(string(job.Kind)), "monitor") &&
		len(job.Advertised) == 0 &&
		!strings.Contains(strings.ToLower(job.Command), "schedule_wakeup")
}

func collectPendingApprovalSessions(approvals []*state.PendingApproval) map[string]struct{} {
	if len(approvals) == 0 {
		return nil
	}
	var set map[string]struct{}
	for _, pa := range approvals {
		if pa == nil {
			continue
		}
		if pa.Req.SessionID != "" {
			if set == nil {
				set = make(map[string]struct{}, len(approvals))
			}
			set[pa.Req.SessionID] = struct{}{}
		}
		if pa.HumanReq != nil && pa.HumanReq.SessionID != "" {
			if set == nil {
				set = make(map[string]struct{}, len(approvals))
			}
			set[pa.HumanReq.SessionID] = struct{}{}
		}
	}
	return set
}

func hasPendingApprovalOnUI(approvals []*state.PendingApproval, sid string) bool {
	for _, pa := range approvals {
		if pa == nil {
			continue
		}
		if pa.Req.SessionID == sid || (pa.HumanReq != nil && pa.HumanReq.SessionID == sid) {
			return true
		}
	}
	return false
}

func collectCollabBusyParents(collab *state.CollabHub, targetIDs []string) map[string]struct{} {
	if collab == nil {
		return nil
	}
	busy := collab.Coordinator.ActiveParentIDs()
	// 默认 Waiters 即内嵌的 Coordinator，已包含 ChildTasks 与 TaskLedger；仅在外部替换为自定义实现时补查。
	if collab.Waiters != nil && collab.Waiters != collab.Coordinator {
		for _, sid := range targetIDs {
			if _, already := busy[sid]; already {
				continue
			}
			if cnt, _ := collab.Waiters.PendingSummary(sid); cnt > 0 {
				if busy == nil {
					busy = make(map[string]struct{})
				}
				busy[sid] = struct{}{}
			}
		}
	}
	return busy
}

func hasPendingCollabForParent(collab *state.CollabHub, sid string) bool {
	if collab == nil || sid == "" {
		return false
	}
	if collab.Waiters != nil {
		if cnt, _ := collab.Waiters.PendingSummary(sid); cnt > 0 {
			return true
		}
		if collab.Waiters == collab.Coordinator {
			return false
		}
	}
	if collab.Coordinator != nil {
		if cnt, _ := collab.Coordinator.PendingSummary(sid); cnt > 0 {
			return true
		}
	}
	return false
}

func collectBlockingBgJobSessions(mgr *bgjobs.Manager) map[string]struct{} {
	if mgr == nil {
		return nil
	}
	var busy map[string]struct{}
	for _, job := range mgr.ListRunning() {
		if job.SessionID == "" || !isBlockingScheduledBgJob(job) {
			continue
		}
		if busy == nil {
			busy = make(map[string]struct{})
		}
		busy[job.SessionID] = struct{}{}
	}
	return busy
}
