// lifecycle.go 处理 session.opened、session.deleted、session.archived 与 turn.finished 生命周期钩子，
// 同步维护侧聊 1:1 面板绑定清理、未读圆点、顶层标签标题刷新与父会话交办任务终态收敛。
package sidechat

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

func (s *sideChatService) handleLifecycleHook(ctx context.Context, ev pluginapi.HookEvent) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	h := s.resolveHost(nil)
	sid := strings.TrimSpace(ev.SessionID)
	if sid == "" {
		return nil
	}

	switch ev.Name {
	case pluginapi.EventSessionOpened:
		return s.onSessionOpened(ctx, h, sid)
	case pluginapi.EventSessionDeleted:
		return s.onSessionDeleted(ctx, h, sid)
	case pluginapi.EventSessionArchived:
		var payload struct {
			Archived *bool `json:"archived"`
		}
		if len(bytes.TrimSpace(ev.Payload)) > 0 {
			_ = json.Unmarshal(ev.Payload, &payload)
		}
		if payload.Archived == nil || *payload.Archived {
			return s.onSessionDeleted(ctx, h, sid)
		}
		return nil
	case pluginapi.EventTurnFinished:
		return s.onTurnFinished(ctx, h, ev)
	default:
		return nil
	}
}

func (s *sideChatService) onSessionOpened(ctx context.Context, host *pluginsdk.Host, sessionID string) error {
	s.mu.Lock()
	tab, isBoundSide := s.bindings.tabForSide(sessionID)
	s.mu.Unlock()

	if isBoundSide {
		s.mu.Lock()
		delete(s.bindings.unreadBySide, sessionID)
		s.bindings.setActiveTab(tab.ParentID, tab.TabID)
		s.mu.Unlock()
		_ = s.publishPanelsForParent(ctx, host, tab.ParentID)
		_ = s.publishStartPaneForParent(ctx, host, tab.ParentID)
		return nil
	}

	parentID := s.resolveTopParentID(ctx, host, sessionID)
	if parentID == "" {
		return nil
	}
	s.mu.Lock()
	s.activeParentID = parentID
	surfIDs := make([]string, 0, len(s.mountedPanels))
	for surfID := range s.mountedPanels {
		surfIDs = append(surfIDs, surfID)
	}
	slices.Sort(surfIDs)

	// 切换主会话时，将跟随其他父会话的面板重新按 1:1 绑定到新父会话的可用侧聊标签。
	usedTabs := make(map[string]bool)
	for _, surfID := range surfIDs {
		p := s.mountedPanels[surfID]
		if p.ParentSessionID == parentID && p.BindingTabID != "" {
			if _, ok := s.bindings.get(p.BindingTabID); ok {
				usedTabs[p.BindingTabID] = true
			}
		}
	}
	parentTabs := s.bindings.tabsForParent(parentID)
	for _, surfID := range surfIDs {
		p := s.mountedPanels[surfID]
		if p.ParentSessionID == parentID {
			continue
		}
		p.ParentSessionID = parentID
		p.BindingTabID = ""
		p.SideSessionID = ""
		for _, cand := range parentTabs {
			if !usedTabs[cand.TabID] {
				p.BindingTabID = cand.TabID
				p.SideSessionID = cand.SideID
				usedTabs[cand.TabID] = true
				break
			}
		}
		s.mountedPanels[surfID] = p
	}
	if active, ok := s.bindings.activeTab(parentID); ok && active.SideID != "" && len(s.mountedPanels) > 0 {
		delete(s.bindings.unreadBySide, active.SideID)
	}
	s.mu.Unlock()

	_ = s.publishPanelsForParent(ctx, host, parentID)
	_ = s.publishStartPaneForParent(ctx, host, parentID)
	return nil
}

func (s *sideChatService) onSessionDeleted(ctx context.Context, host *pluginsdk.Host, sessionID string) error {
	s.mu.Lock()
	affectedParents, removed := s.bindings.forgetSession(sessionID)
	delete(s.marks, sessionID)
	for sideID, mk := range s.marks {
		if mk.ParentID == sessionID {
			delete(s.marks, sideID)
		}
	}
	s.changes.forgetSession(sessionID)
	delete(s.pendingClose, sessionID)
	for k, rec := range s.dispatches {
		if rec.ParentID == sessionID || rec.ChildID == sessionID {
			delete(s.dispatches, k)
		}
	}
	for surfID, p := range s.mountedPanels {
		if p.SideSessionID == sessionID || p.ParentSessionID == sessionID {
			p.BindingTabID = ""
			p.SideSessionID = ""
			s.mountedPanels[surfID] = p
		}
	}
	if s.activeParentID == sessionID {
		s.activeParentID = ""
	}
	s.mu.Unlock()

	if len(removed) > 0 {
		_ = s.persistBindings(ctx, host)
	}
	_ = s.persistMarks(ctx, host)

	seen := map[string]bool{sessionID: true}
	_ = s.publishPanelsForParent(ctx, host, sessionID)
	_ = s.publishStartPaneForParent(ctx, host, sessionID)
	for _, pid := range affectedParents {
		if pid == "" || seen[pid] {
			continue
		}
		seen[pid] = true
		_ = s.publishPanelsForParent(ctx, host, pid)
		_ = s.publishStartPaneForParent(ctx, host, pid)
	}
	return nil
}

func (s *sideChatService) onTurnFinished(ctx context.Context, host *pluginsdk.Host, ev pluginapi.HookEvent) error {
	sid := strings.TrimSpace(ev.SessionID)
	s.mu.Lock()
	tab, isBoundSide := s.bindings.tabForSide(sid)
	s.mu.Unlock()

	if isBoundSide {
		if meta, err := fetchSessionMeta(ctx, host, sid); err == nil && strings.TrimSpace(meta.Title) != "" {
			s.mu.Lock()
			_, titleChanged := s.bindings.updateSideTitle(sid, meta.Title)
			s.mu.Unlock()
			if titleChanged {
				_ = s.persistBindings(ctx, host)
			}
		}

		s.mu.Lock()
		visible := s.isSideVisibleLocked(tab.ParentID, sid)
		if !visible {
			s.bindings.unreadBySide[sid] = true
		}
		s.mu.Unlock()

		_ = s.publishPanelsForParent(ctx, host, tab.ParentID)
		_ = s.publishStartPaneForParent(ctx, host, tab.ParentID)
		return nil
	}

	// 父会话回合结束时，将本插件登记的直排/交办任务收敛到对应终态并同步写回宿主 TaskLedger。
	nextStatus := "done"
	nextLedgerState := pluginapi.CollabTaskStateDone
	stopReason := "completed"
	switch ev.Outcome {
	case pluginapi.OutcomeFailed:
		nextStatus = "failed"
		nextLedgerState = pluginapi.CollabTaskStateFailed
		stopReason = "parent_turn_failed"
	case pluginapi.OutcomeCancelled:
		nextStatus = "stopped"
		nextLedgerState = pluginapi.CollabTaskStateStopped
		stopReason = "parent_turn_cancelled"
	}

	// 先在无锁状态下探测父队列现状，用于判断 queued 直排项是否已被推泵进入运行或随取消被清空。
	s.mu.Lock()
	hasQueued := false
	for _, rec := range s.dispatches {
		if rec.ParentID == sid && rec.Status == "queued" {
			hasQueued = true
			break
		}
	}
	s.mu.Unlock()

	queueListed := false
	stillQueued := make(map[string]bool)
	if hasQueued && host != nil {
		if listResp, err := host.ParentQueue().List(ctx, pluginapi.ParentEnqueueListRequest{
			ParentSessionID: sid,
			SessionID:       sid,
		}); err == nil {
			queueListed = true
			for _, it := range listResp.Items {
				if id := strings.TrimSpace(it.QueueItemID); id != "" {
					stillQueued[id] = true
				}
				if tid := strings.TrimSpace(it.TaskID); tid != "" {
					stillQueued[tid] = true
				}
			}
		}
	}

	type ledgerSyncItem struct {
		taskID     string
		childID    string
		state      pluginapi.CollabTaskState
		stopReason string
	}
	var updatedRecs []dispatchRecord
	var syncItems []ledgerSyncItem
	syncedTaskIDs := make(map[string]bool)

	s.mu.Lock()
	for k, rec := range s.dispatches {
		if rec.ParentID != sid {
			continue
		}
		switch rec.Status {
		case "running", "steered", "sent":
			rec.Status = nextStatus
			s.dispatches[k] = rec
			updatedRecs = append(updatedRecs, rec)
			if (rec.LedgerRegistered || rec.Mode == "direct") && strings.TrimSpace(rec.TaskID) != "" {
				tid := strings.TrimSpace(rec.TaskID)
				if !syncedTaskIDs[tid] {
					syncedTaskIDs[tid] = true
					syncItems = append(syncItems, ledgerSyncItem{
						taskID:     tid,
						childID:    rec.ChildID,
						state:      nextLedgerState,
						stopReason: stopReason,
					})
				}
			}
		case "queued":
			if !queueListed {
				continue
			}
			qid := firstNonEmpty(rec.QueueItemID, rec.TaskID)
			if qid == "" || stillQueued[qid] {
				continue
			}
			targetState := pluginapi.CollabTaskStateRunning
			targetReason := ""
			if ev.Outcome == pluginapi.OutcomeCancelled {
				rec.Status = "stopped"
				targetState = pluginapi.CollabTaskStateStopped
				targetReason = stopReason
			} else {
				rec.Status = "running"
			}
			s.dispatches[k] = rec
			updatedRecs = append(updatedRecs, rec)
			if (rec.LedgerRegistered || rec.Mode == "direct") && strings.TrimSpace(rec.TaskID) != "" {
				tid := strings.TrimSpace(rec.TaskID)
				if !syncedTaskIDs[tid] {
					syncedTaskIDs[tid] = true
					syncItems = append(syncItems, ledgerSyncItem{
						taskID:     tid,
						childID:    rec.ChildID,
						state:      targetState,
						stopReason: targetReason,
					})
				}
			}
		}
	}
	s.mu.Unlock()

	// 兜底覆盖进程重启后内存中已无记录、但宿主 TaskLedger 中仍处于 running 的本插件直排任务（严禁越权更新他插件任务）。
	if host != nil {
		owner := s.ownerID()
		if listResp, err := host.Subsessions().ListTasks(ctx, pluginapi.SubsessionListTasksRequest{
			ParentSessionID: sid,
			Owner:           owner,
			Origin:          pluginapi.CollabTaskOriginSideChat,
			State:           pluginapi.CollabTaskStateRunning,
		}); err == nil {
			for _, task := range listResp.Tasks {
				if strings.TrimSpace(task.Owner) != owner {
					continue
				}
				if task.Origin != "" && task.Origin != pluginapi.CollabTaskOriginSideChat {
					continue
				}
				tid := strings.TrimSpace(task.ID)
				if tid == "" || syncedTaskIDs[tid] {
					continue
				}
				syncedTaskIDs[tid] = true
				syncItems = append(syncItems, ledgerSyncItem{
					taskID:     tid,
					childID:    task.ChildSessionID,
					state:      nextLedgerState,
					stopReason: stopReason,
				})
			}
		}
		for _, item := range syncItems {
			_, _ = host.Subsessions().UpdateTask(ctx, pluginapi.SubsessionUpdateTaskRequest{
				TaskID:          item.taskID,
				ParentSessionID: sid,
				ChildSessionID:  item.childID,
				State:           item.state,
				StopReason:      item.stopReason,
			})
		}
	}

	if len(updatedRecs) > 0 {
		_ = s.publishPanelsForParent(ctx, host, sid)
		for _, rec := range updatedRecs {
			s.refreshMountedCardsForDispatch(ctx, host, rec)
		}
	}
	return nil
}

func (s *sideChatService) isSideVisibleLocked(parentID, sideID string) bool {
	if len(s.mountedPanels) == 0 {
		return false
	}
	active, ok := s.bindings.activeTab(parentID)
	if !ok || active.SideID != sideID {
		return false
	}
	for _, p := range s.mountedPanels {
		if p.ParentSessionID == parentID && p.SideSessionID == sideID {
			return true
		}
	}
	return false
}
