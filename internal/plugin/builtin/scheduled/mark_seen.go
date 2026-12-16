// mark_seen.go 收口 plume.scheduled 本地任务快照的标已读与未看失败索引同步，
// 避免在打开会话、mark_seen 与 mark_all_seen 路径上重复触发全量 ListTasks 读取。
package scheduled

import (
	"context"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

func (s *scheduledService) markTaskSeenAndSync(
	ctx context.Context,
	host *pluginsdk.Host,
	taskID, excludeSurfaceID string,
) (pluginapi.ScheduledTaskSaveResponse, []pluginapi.ScheduledTask, error) {
	if host == nil {
		return pluginapi.ScheduledTaskSaveResponse{}, nil, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	res, err := host.Wakeups().SaveTask(ctx, pluginapi.ScheduledTaskSaveRequest{
		Task:     pluginapi.ScheduledTask{ID: taskID},
		MarkSeen: true,
	})
	if err != nil {
		return pluginapi.ScheduledTaskSaveResponse{}, nil, err
	}
	tasks, changed, matched := s.applyMarkedSeenTasksLocally([]pluginapi.ScheduledTask{res.Task})
	if !matched {
		tasks, changed, err = s.refreshAndSync(ctx, host, false)
		if err != nil {
			return pluginapi.ScheduledTaskSaveResponse{}, nil, err
		}
	} else if res.MarkedCount > 0 || changed {
		if err := s.syncNativeUIAndBadge(ctx, host, false); err != nil {
			return pluginapi.ScheduledTaskSaveResponse{}, nil, err
		}
	}
	if res.MarkedCount > 0 || changed {
		s.notifyMountedPagesChanged(ctx, host, excludeSurfaceID)
	}
	return res, tasks, nil
}

func (s *scheduledService) markAllSeenAndSync(
	ctx context.Context,
	host *pluginsdk.Host,
	forceNotify bool,
	excludeSurfaceID string,
) ([]pluginapi.ScheduledTask, int, error) {
	if host == nil {
		return nil, 0, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	res, err := host.Wakeups().SaveTask(ctx, pluginapi.ScheduledTaskSaveRequest{MarkAllSeen: true})
	if err != nil {
		return nil, 0, err
	}
	tasks, changed, needRefresh := s.applyMarkAllSeenLocally(res.MarkedCount)
	if needRefresh {
		tasks, changed, err = s.refreshAndSync(ctx, host, false)
		if err != nil {
			return nil, 0, err
		}
	} else if forceNotify || res.MarkedCount > 0 || changed {
		if err := s.syncNativeUIAndBadge(ctx, host, false); err != nil {
			return nil, 0, err
		}
	}
	if forceNotify || res.MarkedCount > 0 || changed {
		s.notifyMountedPagesChanged(ctx, host, excludeSurfaceID)
	}
	return tasks, res.MarkedCount, nil
}

func (s *scheduledService) handleSessionOpenedMarkSeen(ctx context.Context, host *pluginsdk.Host, sessionID string) error {
	matchedIDs := s.unseenTaskIDsForSession(sessionID)
	if len(matchedIDs) == 0 {
		return nil
	}
	updated := make([]pluginapi.ScheduledTask, 0, len(matchedIDs))
	markedAny := false
	for _, taskID := range matchedIDs {
		res, err := host.Wakeups().SaveTask(ctx, pluginapi.ScheduledTaskSaveRequest{
			Task:     pluginapi.ScheduledTask{ID: taskID},
			MarkSeen: true,
		})
		if err != nil {
			continue
		}
		if res.Task.ID != "" {
			updated = append(updated, res.Task)
		}
		if res.MarkedCount > 0 {
			markedAny = true
		}
	}
	if len(updated) == 0 {
		return nil
	}
	_, changed, _ := s.applyMarkedSeenTasksLocally(updated)
	if err := s.syncNativeUIAndBadge(ctx, host, false); err != nil {
		return err
	}
	if markedAny || changed {
		s.notifyMountedPagesChanged(ctx, host, "")
	}
	return nil
}

func (s *scheduledService) unseenTaskIDsForSession(sessionID string) []string {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []string
	for _, item := range s.tasks {
		if item.UnseenFailure && strings.TrimSpace(item.LastSessionID) == sid {
			ids = append(ids, item.ID)
		}
	}
	return ids
}

func (s *scheduledService) shouldMarkTaskSeenLocally(taskID string) (needSave bool, known bool) {
	tid := strings.TrimSpace(taskID)
	if tid == "" {
		return false, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, item := range s.tasks {
		if item.ID == tid {
			return item.UnseenFailure, true
		}
	}
	return true, false
}

func (s *scheduledService) applyMarkedSeenTasksLocally(updated []pluginapi.ScheduledTask) (tasks []pluginapi.ScheduledTask, changed bool, matchedAll bool) {
	if len(updated) == 0 {
		s.mu.Lock()
		cp := append([]pluginapi.ScheduledTask(nil), s.tasks...)
		s.mu.Unlock()
		return cp, false, false
	}
	enriched := enrichTasksNextRun(updated, s.now())
	byID := make(map[string]pluginapi.ScheduledTask, len(enriched))
	for _, item := range enriched {
		if item.ID != "" {
			byID[item.ID] = item
		}
	}
	if len(byID) == 0 {
		s.mu.Lock()
		cp := append([]pluginapi.ScheduledTask(nil), s.tasks...)
		s.mu.Unlock()
		return cp, false, false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	matched := 0
	for i := range s.tasks {
		next, ok := byID[s.tasks[i].ID]
		if !ok {
			continue
		}
		matched++
		if s.tasks[i].UnseenFailure != next.UnseenFailure || s.tasks[i].UpdatedAt != next.UpdatedAt {
			changed = true
		}
		s.tasks[i] = next
	}
	if matched > 0 {
		s.recomputeUnseenLocked()
	}
	cp := append([]pluginapi.ScheduledTask(nil), s.tasks...)
	return cp, changed, matched == len(byID)
}

func (s *scheduledService) applyMarkAllSeenLocally(markedCount int) (tasks []pluginapi.ScheduledTask, changed bool, needRefresh bool) {
	nowMs := s.now().UnixMilli()
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.snapshotLoaded {
		return nil, false, true
	}
	localUnseen := 0
	for _, item := range s.tasks {
		if item.UnseenFailure {
			localUnseen++
		}
	}
	// 当后端标已读数超过本地快照已知未看数时，说明本地任务列表滞后，需要回退整批刷新。
	if markedCount > localUnseen {
		return nil, false, true
	}

	for i := range s.tasks {
		if s.tasks[i].UnseenFailure {
			s.tasks[i].UnseenFailure = false
			s.tasks[i].UpdatedAt = nowMs
			changed = true
		}
	}
	if s.unseenCount != 0 {
		changed = true
	}
	s.unseenCount = 0
	s.notifiedFailures = make(map[string]string)

	cp := append([]pluginapi.ScheduledTask(nil), s.tasks...)
	return cp, changed, false
}

func (s *scheduledService) recomputeUnseenLocked() {
	unseen := 0
	activeUnseen := make(map[string]string)
	for _, item := range s.tasks {
		if !item.UnseenFailure {
			continue
		}
		unseen++
		activeUnseen[item.ID] = fmt.Sprintf("%d|%s|%s", item.LastRunAt, item.LastSessionID, item.LastError)
	}
	s.unseenCount = unseen
	s.notifiedFailures = activeUnseen
}
