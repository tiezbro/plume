// session_nav.go 负责会话标题栏控件、双分屏焦点对调与收起、历史前后导航与 SQLite 会话异步加载。
package sessionctl

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/egoist/mygo/ui"

	chattools "plume/internal/app/chat/tools"
	deskwin "plume/internal/app/desktop/windows"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

// PrepareSessionSwitch 在切换会话前清理跨会话瞬态弹窗与审批上下文。
func (s *Controller) PrepareSessionSwitch(sessionID string) {
	sessionops.PrepareSessionSwitch(s.App, sessionID)
}

// ReloadSessions 按写队列顺序重读权威会话列表，复核请求代际、错误、选择修订与列表修订后发布。
func (s *Controller) ReloadSessions() {
	a := s.App
	if a == nil || a.RT == nil || a.RT.Data == nil || a.RT.Data.Store == nil {
		return
	}
	s.reloadGeneration++
	generation := s.reloadGeneration
	selectionRev := s.selectionRevision
	listRev := a.SessionListRevision()
	rt, store := a.RT, a.RT.Data.Store
	// 列表、选择与删除共用串行写队列，重读必须位于前序写操作之后并复核主线程快照修订号。
	if rt.Data.DBWriter == nil || !rt.Data.DBWriter.Submit(func() {
		deleteRev := store.DeleteRevision()
		list, err := store.List(context.Background())
		rt.Dispatch(func() {
			if generation != s.reloadGeneration {
				return
			}
			if err != nil {
				a.ErrorText = err.Error()
				a.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
				return
			}
			if selectionRev != s.selectionRevision || listRev != a.SessionListRevision() || deleteRev != store.DeleteRevision() {
				// 读取期间发生了选择、列表变更或后台删除，丢弃旧快照，重读最新列表。
				s.ReloadSessions()
				return
			}
			a.ReplaceSessionList(list)
			a.Signals.Notify(kit.DomainSidebar)
			if a.Host.RefreshTray != nil {
				a.Host.RefreshTray()
			}
			deskwin.NotifyPopoutWindowsWithHost(a, s.DeskWin)
		})
	}) {
		a.ErrorText = context.Canceled.Error()
		a.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
	}
}

func (s *Controller) publishSessionMetaEvent(kind, sessionID, paneID string) {
	if s == nil || sessionID == "" {
		return
	}
	s.PublishSessionLifecycle(kind, sessionID, paneID)
}

func (s *Controller) otherSplitPaneFor(sessionID string) *pane.ChatPane {
	a := s.App
	if !a.Composer.Panes.IsSplit() || sessionID == "" {
		return nil
	}
	other := a.Composer.Panes.PaneForSession(sessionID)
	active := a.Composer.Panes.Active()
	if other == nil || (active != nil && other.ID == active.ID) {
		return nil
	}
	return other
}

// FocusPane 在双分屏下将焦点原地切到已打开目标会话的另一窗格，同步面板状态并发布 pane.focus_changed 事件。
func (s *Controller) FocusPane(target *pane.ChatPane) {
	a := s.App
	if target == nil || !a.Composer.Panes.IsSplit() || a.IsActivePane(target) || a.Composer.Panes.PaneByID(target.ID) != target {
		return
	}
	sessionID := target.SessionID
	ps := a.ActivePaneScope()
	keepFocus := ps != nil && ps.ComposerFocusedLast
	prevPanelOpen := s.IsPanelOpen != nil && s.IsPanelOpen()
	s.SaveCurrentDraft()
	if s.PersistPanelScope != nil {
		s.PersistPanelScope(a.CurrentID)
	}
	// 因为会话焦点切换期间面板水合可能同步调用 Notify(DomainPanel)，所以通过 Batch 保证 CurrentID 与面板作用域原子提交。
	a.Signals.Batch(func() {
		a.Composer.Panes.SetActive(target.ID)
		a.CommitActiveSession(sessionID)
		if s.ActivatePanelScope != nil {
			s.ActivatePanelScope(sessionID)
		}
		if s.PreserveSplitPanelOpenState != nil {
			s.PreserveSplitPanelOpenState(prevPanelOpen, false)
		}
		if s.SyncStageGeometry != nil {
			s.SyncStageGeometry()
		}
		if s.SyncOpenPanels != nil {
			s.SyncOpenPanels(false)
		}
	})
	if keepFocus {
		target.Composer.PendingFocus = true
	}
	a.SyncSessionModelAndEffortOnSwitch()
	sidebarproj.OnWorkspaceChanged(a, s.SidebarProj)
	if s.OnSplitPaneFocusChanged != nil {
		s.OnSplitPaneFocusChanged(sessionID)
	} else {
		a.SyncSplitOnPaneFocusChanged(sessionID)
	}
	s.publishSessionMetaEvent("pane.focus_changed", sessionID, target.ID)
	a.Signals.Notify(kit.DomainChat, kit.DomainComposer, kit.DomainSidebar, kit.DomainLayout, kit.DomainPanel)
}

func (s *Controller) commitSessionSwitch(prevID, sessionID string, keepFocus bool) {
	a := s.App
	prevPanelOpen := s.IsPanelOpen != nil && s.IsPanelOpen()
	inSplit := a.Composer.Panes.IsSplit()
	s.SaveCurrentDraft()
	if s.PersistPanelScope != nil {
		s.PersistPanelScope(prevID)
	}
	active := a.ActivePane()
	// 因为首次水合目标会话面板叶子时内部可能触发 Notify(DomainPanel)，所以仅包裹会话提交与面板作用域激活，避免 ui.Watch 在 layout.Open 就位前误判，同时不改变后续 RestoreDraft 与 DomainChat 的通知顺序。
	a.Signals.Batch(func() {
		active.SessionID = sessionID
		active.BumpSessionEpoch()
		a.CommitActiveSession(sessionID)
		if s.ActivatePanelScope != nil {
			s.ActivatePanelScope(sessionID)
		}
		if inSplit && s.PreserveSplitPanelOpenState != nil {
			s.PreserveSplitPanelOpenState(prevPanelOpen, false)
		}
		if s.SyncStageGeometry != nil {
			s.SyncStageGeometry()
		}
	})
	s.RestoreDraft()
	if keepFocus {
		active.EnsureComposer().PendingFocus = true
	}
	s.ShowSession(sessionID)
	a.SyncSessionModelAndEffortOnSwitch()
	sidebarproj.OnWorkspaceChanged(a, s.SidebarProj)
	if prevID != sessionID {
		s.publishSessionMetaEvent("session.closed", prevID, "")
		s.publishSessionMetaEvent("session.opened", sessionID, "")
		if s.OnSplitSessionOpened != nil {
			s.OnSplitSessionOpened(sessionID)
		} else {
			a.SyncSplitOnSessionOpened(sessionID)
		}
	}
	a.Signals.Notify(kit.DomainChat, kit.DomainComposer, kit.DomainSidebar, kit.DomainLayout, kit.DomainPanel)
}

// OpenLooseNewChat 清空当前项目选中态并进入无项目新对话，避免顶部「新对话」与 ⌘N 被先前项目或临时模型粘住。
func (s *Controller) OpenLooseNewChat() {
	a := s.App
	if a.Prefs.SelectedProjectID == "" {
		a.ResetDraftModelSelection()
		s.OpenSession("")
		return
	}
	a.SelectDraftProject("")
	a.SavePreferences()
	s.DiscardDraft()
	if a.CurrentID != "" {
		s.OpenSession("")
		return
	}
	s.PrepareSessionSwitch("")
	s.ShowSession("")
	sidebarproj.OnWorkspaceChanged(a, s.SidebarProj)
	a.Signals.Notify(kit.DomainChat, kit.DomainComposer, kit.DomainSidebar, kit.DomainLayout)
}

// OpenSessionChecked 校验目标会话可落入主舞台后再切换，对无顶层祖先的隐藏独立会话返回明确错误。
func (s *Controller) OpenSessionChecked(sessionID string) error {
	if s == nil || s.App == nil {
		return fmt.Errorf("session controller unavailable: %w", os.ErrInvalid)
	}
	if sessionID != "" {
		if _, ok := sessionops.ResolveMainStageSessionID(s.App, sessionID); !ok {
			return fmt.Errorf("session %q is hidden and cannot be opened on main stage: %w", sessionID, os.ErrNotExist)
		}
	}
	s.OpenSession(sessionID)
	return nil
}

// OpenSession 换到 sessionID 这个会话，"" 是新对话；隐藏子会话自动折回顶层父会话，后退、前进、草稿、双分屏焦点与面板状态跟着走。
func (s *Controller) OpenSession(sessionID string) {
	a := s.App
	sessionID, ok := sessionops.ResolveMainStageSessionID(a, sessionID)
	if !ok || a.SessionList.PendingDeletes[sessionID] {
		return
	}
	s.PrepareSessionSwitch(sessionID)
	if sessionID != "" {
		sidebarsess.ExpandParentForSession(a, sessionID)
		sidebarsess.MarkSessionViewed(a, s.SidebarSess, sessionID)
	}
	if a.CurrentID == sessionID {
		if sessionID == "" {
			a.ActivePane().EnsureComposer().PendingFocus = true
		}
		return
	}
	if other := s.otherSplitPaneFor(sessionID); other != nil {
		s.FocusPane(other)
		return
	}
	// 当前激活分屏为空白页且切往两屏之外的会话时，先保存当前空白草稿再自动收起分屏回到单屏打开。
	if a.Composer.Panes.IsSplit() && a.CurrentID == "" {
		s.SaveCurrentDraft()
		a.Composer.Panes.ClosePane(a.Composer.Panes.OtherPaneID(a.Composer.Panes.ActiveID))
		a.MainWindow().DisposePane(pane.SecondaryID)
	}
	prevID := a.CurrentID
	ps := a.ActivePaneScope()
	keepFocus := sessionID == "" || (ps != nil && ps.ComposerFocusedLast)
	a.PushHistory(sessionID)
	s.commitSessionSwitch(prevID, sessionID, keepFocus)
}

// StepHistory 沿浏览历史前进或后退一步。
func (s *Controller) StepHistory(delta int) {
	a := s.App
	targetID, ok := a.StepHistory(delta)
	if !ok {
		return
	}
	s.PrepareSessionSwitch(targetID)
	if targetID != "" {
		sidebarsess.ExpandParentForSession(a, targetID)
		sidebarsess.MarkSessionViewed(a, s.SidebarSess, targetID)
	}
	if other := s.otherSplitPaneFor(targetID); other != nil {
		s.FocusPane(other)
		return
	}
	ps := a.ActivePaneScope()
	s.commitSessionSwitch(a.CurrentID, targetID, targetID == "" || (ps != nil && ps.ComposerFocusedLast))
}

// ShowSession 准备好要显示的会话：新对话重播欢迎页，没打开过的会话去会话库里读记录与排队消息。
func (s *Controller) ShowSession(sessionID string) {
	a := s.App
	if sessionID == "" {
		a.Composer.WelcomeShown++
		a.Composer.WelcomeScroll = nil
		a.ActivePane().EnsureComposer().PendingFocus = true
		a.Signals.Notify(kit.DomainChat, kit.DomainComposer)
		return
	}
	if a.RT == nil || a.RT.Data == nil || a.RT.Data.Store == nil {
		return
	}
	view, created := a.EnsureSessionView(sessionID)
	if !created || view == nil {
		return
	}
	view.Loading = true
	a.AgentRuntime.Workflow.EnsureInit()
	startPlanRev := a.AgentRuntime.Workflow.PlanModeRev[sessionID]
	rt, store := a.RT, a.RT.Data.Store
	rt.Spawn(func() {
		// 重开会话前先执行幂等对账：清理已落盘的残留队列项，并将引擎已受理但未落盘的插话按原锚点补存回 records。
		reconcileRes, recErr := store.ReconcileAcceptedQueue(context.Background(), sessionID)
		if recErr != nil {
			log.Printf("plume: 对账恢复会话 %s 已受理插话失败: %v", sessionID, recErr)
		}
		records, err := store.Records(context.Background(), sessionID)
		var queue []session.QueueItem
		var ctxRec session.ContextRecord
		if err == nil {
			var qErr, cErr error
			queue, qErr = store.ListQueue(context.Background(), sessionID)
			if qErr != nil {
				log.Printf("plume: 读取会话 %s 排队记录失败: %v", sessionID, qErr)
			}
			queue = filterPersistedQueueItems(records, queue)
			ctxRec, cErr = store.Context(context.Background(), sessionID)
			if cErr != nil {
				log.Printf("plume: 读取会话 %s 上下文记录失败: %v", sessionID, cErr)
			}
		}
		rt.Dispatch(func() {
			if view.Disposed || a.Views[sessionID] != view {
				return
			}
			if recErr != nil && reconcileRes.Pending > 0 {
				a.PushToast(ui.Toast{Title: locales.AppSteerPersistFailedToast(recErr.Error()), Type: "error"})
			}
			s.applyLoadedSession(sessionID, view, startPlanRev, records, queue, ctxRec, err)
		})
	})
}

func (s *Controller) applyLoadedSession(
	sessionID string,
	view *state.SessionView,
	startPlanRev uint64,
	records []session.Record,
	queue []session.QueueItem,
	ctxRec session.ContextRecord,
	err error,
) {
	a := s.App
	// 先校验当前映射仍指向发起加载的同一视图指针，防止过期回包改动加载态、误弹错误或误摘新视图。
	if view == nil || a.Views[sessionID] != view {
		return
	}
	view.Loading = false
	if view.Disposed {
		return
	}
	if err != nil {
		view.Disposed = true
		a.DetachSessionView(sessionID, view)
		a.ErrorText = err.Error()
		a.Signals.Notify(kit.DomainChat, kit.DomainOverlays)
		return
	}
	view.CompactionRuns = ctxRec.Runs
	view.ContextEstimate = ctxRec.Estimate
	a.AgentRuntime.Workflow.EnsureInit()
	if a.AgentRuntime.Workflow.PlanModeRev[sessionID] == startPlanRev {
		a.AgentRuntime.Workflow.PlanModeBySess[sessionID] = ctxRec.PlanMode
	}
	if ctxRec.DismissedChoiceCard != "" {
		a.AgentRuntime.Workflow.ChoiceDismissed[sessionID] = ctxRec.DismissedChoiceCard
	}
	if ctxRec.Stop != nil && ctxRec.Stop.Reason != "" && ctxRec.Stop.Reason != session.StopReasonDone {
		cp := *ctxRec.Stop
		view.LastStop = &cp
	} else {
		view.LastStop = nil
	}
	for i := 0; i < len(records); i++ {
		rec := records[i]
		if rec.Message.Synthetic && rec.Delivery == nil && rec.Peer == nil {
			continue
		}
		if rec.Message.IsToolResultOnly() {
			if n := len(view.Messages); n > 0 {
				for _, rb := range rec.Message.ToolResults() {
					if len(rb.Images) > 0 {
						view.Messages[n-1].ToolImages = append(view.Messages[n-1].ToolImages, rb.Images...)
					}
				}
			}
			continue
		}
		m := sessionops.StoredMessage(a, rec)
		if len(m.ToolCalls) > 0 && i+1 < len(records) && records[i+1].Message.IsToolResultOnly() {
			resByID := map[string]llm.Content{}
			for _, rb := range records[i+1].Message.ToolResults() {
				resByID[rb.ToolUseID] = rb
				if len(rb.Images) > 0 {
					m.ToolImages = append(m.ToolImages, rb.Images...)
				}
			}
			for _, tc := range m.ToolCalls {
				if rb, ok := resByID[tc.Id]; ok {
					tc.Summary = rb.Summary
					tc.Result = rb.Result
					tc.IsError = rb.IsError
					tc.Status = rb.Status
					tc.DurationMs = rb.DurationMs
					tc.DiffPath = rb.DiffPath
					tc.DiffOld = rb.DiffOld
					tc.DiffNew = rb.DiffNew
					tc.Changes = rb.Changes
					tc.Details = rb.Details
					tc.AnsweredBy = rb.AnsweredBy
					if records[i+1].AnsweredBy != "" {
						tc.AnsweredBy = records[i+1].AnsweredBy
					}
					if rb.DiffPath != "" && (rb.DiffOld != "" || rb.DiffNew != "") {
						tc.DiffAdded, tc.DiffRemoved = chattools.ComputeDiffCounts(rb.DiffOld, rb.DiffNew)
					}
				}
				sessionops.RecordTouchedFile(view, a.SessionCWD(sessionID), tc.Name, tc.Input, tc.DiffPath)
			}
			i++
		}
		view.Messages = append(view.Messages, m)
	}
	view.Queue = mergeLoadedQueue(queue, view.Queue)
	// 因为磁盘队列已合并覆盖到视图内存队列，所以递增 QueueOpGen 防止加载期间的旧写败回读覆写合并结果。
	view.QueueOpGen++
	if view.LastStop == nil && len(view.Messages) > 0 {
		last := view.Messages[len(view.Messages)-1]
		if !last.Mine && !last.Stopped && last.Failed == "" {
			for _, tc := range last.ToolCalls {
				if tc.Summary == "" && tc.Result == "" && !tc.IsError && tc.Status == "" {
					view.LastStop = &session.TurnStop{Reason: session.StopReasonInterrupted}
					break
				}
			}
		}
	}
	if len(a.SessionWindows) > 0 {
		deskwin.NotifyPopoutWindowsWithHost(a, s.DeskWin)
	}
	a.Signals.Notify(kit.DomainChat, kit.DomainComposer, kit.DomainSidebar, kit.DomainPanel)
	if s.OnSessionLoaded != nil {
		s.OnSessionLoaded(sessionID)
	}
}

// filterPersistedQueueItems 过滤已落盘到 records 的残留队列项，防止删队列持续失败时在重开会话后复活重发。
func filterPersistedQueueItems(records []session.Record, queue []session.QueueItem) []session.QueueItem {
	if len(records) == 0 || len(queue) == 0 {
		return queue
	}
	persistedIDs := make(map[string]bool, len(records))
	for _, r := range records {
		if r.ClientID != "" {
			persistedIDs[r.ClientID] = true
		}
	}
	if len(persistedIDs) == 0 {
		return queue
	}
	out := make([]session.QueueItem, 0, len(queue))
	for _, it := range queue {
		if it.ID != "" && persistedIDs[it.ID] {
			continue
		}
		out = append(out, it)
	}
	return out
}

// mergeLoadedQueue 合并磁盘队列快照与加载期间主线程新追加的队列项（按 ID 去重保序），避免旧快照擦掉或重复并发入队项。
func mergeLoadedQueue(diskQueue, liveQueue []session.QueueItem) []session.QueueItem {
	if len(liveQueue) == 0 {
		return diskQueue
	}
	seen := make(map[string]bool, len(diskQueue)+len(liveQueue))
	merged := make([]session.QueueItem, 0, len(diskQueue)+len(liveQueue))
	for _, it := range diskQueue {
		if it.ID != "" {
			if seen[it.ID] {
				continue
			}
			seen[it.ID] = true
		}
		merged = append(merged, it)
	}
	for _, it := range liveQueue {
		if it.ID != "" && seen[it.ID] {
			continue
		}
		if it.ID != "" {
			seen[it.ID] = true
		}
		merged = append(merged, it)
	}
	return merged
}
