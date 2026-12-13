// task_ledger_lifecycle.go 实现 TaskLedger 的任务取消、会话级联清理（截断/停止/删除）与纯值三层轮次归属函数 GroupTasksByRound。
package delivery

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// Cancel 将处于活跃态的单条任务置为 TaskStopped 并落盘，随后在锁外触发 onCancel 与订阅者回调。
func (l *TaskLedger) Cancel(taskID, reason string) (TaskRecord, bool) {
	id := strings.TrimSpace(taskID)
	if l == nil || id == "" {
		return TaskRecord{}, false
	}
	stopReason := cmp.Or(strings.TrimSpace(reason), TaskStopAborted)

	l.mu.Lock()
	rec, ok := l.tasks[id]
	if !ok || !rec.State.IsActive() {
		l.mu.Unlock()
		if ok {
			return rec.Clone(), false
		}
		return TaskRecord{}, false
	}
	now := l.nowMsLocked()
	markTaskStopped(&rec, stopReason, now)
	l.tasks[id] = rec.Clone()
	l.invalidateParentsLocked(rec.ParentSessionID)
	l.flushBestEffortLocked("cancel")
	onCancel := l.onCancel
	subs := l.snapshotSubsLocked()
	result := rec.Clone()
	l.mu.Unlock()

	if onCancel != nil {
		onCancel(result.Clone())
	}
	notifySubscribers(subs, []string{result.ParentSessionID})
	return result, true
}

// CancelForParent 批量取消指定父会话下全部活跃任务，单次原子落盘后在锁外依次触发 onCancel 与订阅通知。
func (l *TaskLedger) CancelForParent(parentID, reason string) []TaskRecord {
	pid := strings.TrimSpace(parentID)
	if l == nil || pid == "" {
		return nil
	}
	stopReason := cmp.Or(strings.TrimSpace(reason), TaskStopAborted)

	l.mu.Lock()
	now := l.nowMsLocked()
	var cancelled []TaskRecord
	for _, id := range l.order {
		rec, ok := l.tasks[id]
		if !ok || rec.ParentSessionID != pid || !rec.State.IsActive() {
			continue
		}
		markTaskStopped(&rec, stopReason, now)
		l.tasks[id] = rec.Clone()
		cancelled = append(cancelled, rec.Clone())
	}
	if len(cancelled) == 0 {
		l.mu.Unlock()
		return nil
	}
	l.invalidateParentsLocked(pid)
	l.flushBestEffortLocked("cancel_for_parent")
	onCancel := l.onCancel
	subs := l.snapshotSubsLocked()
	l.mu.Unlock()

	if onCancel != nil {
		for _, rec := range cancelled {
			onCancel(rec.Clone())
		}
	}
	notifySubscribers(subs, []string{pid})
	return cancelled
}

// DeleteForSession 清除指定会话（作为父会话或子会话）关联的全部任务并原子落盘，锁外通知受影响父会话。
func (l *TaskLedger) DeleteForSession(sessionID string) ([]TaskRecord, error) {
	sid := strings.TrimSpace(sessionID)
	if l == nil || sid == "" {
		return nil, nil
	}

	l.mu.Lock()
	var removed []TaskRecord
	var keptIDs []string
	var affectedParents []string
	seenParent := make(map[string]bool)
	for _, id := range l.order {
		rec, ok := l.tasks[id]
		if !ok {
			continue
		}
		if rec.ParentSessionID == sid || (rec.ChildSessionID != "" && rec.ChildSessionID == sid) {
			removed = append(removed, rec.Clone())
			if !seenParent[rec.ParentSessionID] {
				seenParent[rec.ParentSessionID] = true
				affectedParents = append(affectedParents, rec.ParentSessionID)
			}
			continue
		}
		keptIDs = append(keptIDs, id)
	}
	if len(removed) == 0 {
		l.mu.Unlock()
		return nil, nil
	}
	// 先按删除后的剩余列表原子落盘，失败时保持原内存完整不变。
	if l.path != "" {
		remaining := make([]TaskRecord, 0, len(keptIDs))
		for _, id := range keptIDs {
			if rec, ok := l.tasks[id]; ok {
				remaining = append(remaining, rec.Clone())
			}
		}
		if err := writeTaskLedgerFile(l.path, remaining); err != nil {
			l.mu.Unlock()
			return nil, err
		}
	}
	for _, rec := range removed {
		delete(l.tasks, rec.ID)
	}
	l.order = keptIDs
	l.invalidateParentsLocked(affectedParents...)
	subs := l.snapshotSubsLocked()
	l.mu.Unlock()

	notifySubscribers(subs, affectedParents)
	return removed, nil
}

// OnSessionTruncated 在父会话撤回或编辑截断时，取消该父会话下全部活跃任务（StopReason="parent_truncated"）并触发 onCancel。
func (l *TaskLedger) OnSessionTruncated(parentID string) []TaskRecord {
	return l.CancelForParent(parentID, TaskStopParentTruncated)
}

// OnSessionStopped 在父会话停止时，取消该父会话下全部活跃任务（StopReason="parent_stopped"）并触发 onCancel。
func (l *TaskLedger) OnSessionStopped(parentID string) []TaskRecord {
	return l.CancelForParent(parentID, TaskStopParentStopped)
}

// OnSessionDeleted 在会话永久删除时，取消其作为父/子会话关联的全部活跃任务（触发 onCancel）并彻底清除全部关联记录。
func (l *TaskLedger) OnSessionDeleted(sessionID string) []TaskRecord {
	sid := strings.TrimSpace(sessionID)
	if l == nil || sid == "" {
		return nil
	}

	l.mu.Lock()
	now := l.nowMsLocked()
	var removed []TaskRecord
	var cancelled []TaskRecord
	var keptIDs []string
	var affectedParents []string
	seenParent := make(map[string]bool)

	for _, id := range l.order {
		rec, ok := l.tasks[id]
		if !ok {
			continue
		}
		if rec.ParentSessionID == sid || (rec.ChildSessionID != "" && rec.ChildSessionID == sid) {
			if rec.State.IsActive() {
				markTaskStopped(&rec, TaskStopParentDeleted, now)
				cancelled = append(cancelled, rec.Clone())
			}
			removed = append(removed, rec.Clone())
			delete(l.tasks, id)
			if !seenParent[rec.ParentSessionID] {
				seenParent[rec.ParentSessionID] = true
				affectedParents = append(affectedParents, rec.ParentSessionID)
			}
			continue
		}
		keptIDs = append(keptIDs, id)
	}
	if len(removed) == 0 {
		l.mu.Unlock()
		return nil
	}
	l.order = keptIDs
	l.invalidateParentsLocked(affectedParents...)
	l.flushBestEffortLocked("on_session_deleted")
	onCancel := l.onCancel
	subs := l.snapshotSubsLocked()
	l.mu.Unlock()

	if onCancel != nil {
		for _, rec := range cancelled {
			onCancel(rec.Clone())
		}
	}
	notifySubscribers(subs, affectedParents)
	return removed
}

func markTaskStopped(rec *TaskRecord, reason string, now int64) {
	reported := false
	rec.State = TaskStopped
	rec.StopReason = reason
	rec.CurrentActivity = ""
	rec.Reported = &reported
	rec.FinishedAt = now
	rec.UpdatedAt = now
}

// TaskRoundWindow 描述对话流中单个回合的索引、工具调用集合与毫秒时间起止窗口。
type TaskRoundWindow struct {
	RoundIdx    int
	ToolCallIDs []string
	StartMs     int64
	EndMs       int64
}

// RoundTaskGroup 表示归属于某个对话回合的一组任务（RoundIdx < 0 表示未提供回合窗口时的尾区聚合）。
type RoundTaskGroup struct {
	RoundIdx int
	GroupKey string
	TaskIDs  []string
}

// GroupTasksByRound 按确定性三层规则将任务列表纯值归属到各对话回合：
//  1. 优先通过 ToolCallID 精准命中对应回合；
//  2. 缺失或未命中 ToolCallID 时，按 CreatedAt（回退 StartedAt）落入的回合时间窗归属；
//  3. 仍无法匹配的孤立记录：活跃任务落入最新回合，已终结历史任务落入首回合（绝不漂移到后续新回合）。
func GroupTasksByRound(tasks []TaskRecord, rounds []TaskRoundWindow) []RoundTaskGroup {
	if len(tasks) == 0 {
		return nil
	}
	if len(rounds) == 0 {
		ids := make([]string, 0, len(tasks))
		for _, t := range tasks {
			ids = append(ids, t.ID)
		}
		return []RoundTaskGroup{{RoundIdx: -1, TaskIDs: ids}}
	}

	callToRound := make(map[string]int, len(rounds)*2)
	hasTiming := false
	for _, r := range rounds {
		if r.StartMs > 0 {
			hasTiming = true
		}
		for _, cid := range r.ToolCallIDs {
			if id := strings.TrimSpace(cid); id != "" {
				callToRound[id] = r.RoundIdx
			}
		}
	}

	firstRoundIdx := rounds[0].RoundIdx
	lastRoundIdx := rounds[len(rounds)-1].RoundIdx
	byRound := make(map[int][]string, len(rounds))

	for _, t := range tasks {
		roundIdx, matched := matchTaskToRound(t, rounds, callToRound, hasTiming)
		if !matched {
			if t.State.IsActive() {
				roundIdx = lastRoundIdx
			} else {
				roundIdx = firstRoundIdx
			}
		}
		byRound[roundIdx] = append(byRound[roundIdx], t.ID)
	}

	roundOrder := make([]int, 0, len(byRound))
	for rIdx := range byRound {
		roundOrder = append(roundOrder, rIdx)
	}
	slices.Sort(roundOrder)

	out := make([]RoundTaskGroup, 0, len(roundOrder))
	for _, rIdx := range roundOrder {
		ids := byRound[rIdx]
		if len(ids) == 0 {
			continue
		}
		out = append(out, RoundTaskGroup{
			RoundIdx: rIdx,
			GroupKey: fmt.Sprintf("r%d", rIdx),
			TaskIDs:  ids,
		})
	}
	return out
}

func matchTaskToRound(t TaskRecord, rounds []TaskRoundWindow, callToRound map[string]int, hasTiming bool) (int, bool) {
	if cid := strings.TrimSpace(t.ToolCallID); cid != "" {
		if rIdx, ok := callToRound[cid]; ok {
			return rIdx, true
		}
	}
	if !hasTiming {
		return -1, false
	}
	ts := t.CreatedAt
	if ts <= 0 {
		ts = t.StartedAt
	}
	if ts <= 0 {
		return -1, false
	}
	matchedIdx := -1
	for _, r := range rounds {
		if r.StartMs <= 0 {
			continue
		}
		if ts >= r.StartMs && (r.EndMs <= 0 || ts < r.EndMs) {
			matchedIdx = r.RoundIdx
		}
	}
	if matchedIdx >= 0 {
		return matchedIdx, true
	}
	// 早于首轮带时间戳的消息时按时间先后归入首轮，防止历史任务向后漂移。
	if rounds[0].StartMs > 0 && ts < rounds[0].StartMs {
		return rounds[0].RoundIdx, true
	}
	return -1, false
}
