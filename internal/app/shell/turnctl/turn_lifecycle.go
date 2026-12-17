// turn_lifecycle.go 负责首轮自动标题、草稿转正、回复收尾（续队/插发/重发/通知）与停止生成。
package turnctl

import (
	"cmp"
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	deskwin "plume/internal/app/desktop/windows"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

// StartAutoTitleAsync 启动首轮后台智能标题生成：正常首轮结束不取消它，但删除/弃置会话或退出应用时立即取消。
func (t *Controller) StartAutoTitleAsync(
	view *state.SessionView,
	turnAgent *agent.Kernel,
	titleModel agent.Model,
	sid, firstText, providerID, modelID string,
	pricing *llm.ModelPricing,
	updateAndNotify func(func()),
) {
	a := t.App
	parentCtx := a.RT.LifeCtx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	titleCtx, titleCancel := context.WithTimeout(parentCtx, 20*time.Second)
	updateAndNotify(func() {
		if view.Disposed || (view.Id != "" && a.Views[view.Id] != view) {
			titleCancel()
			return
		}
		view.TitleCancel = titleCancel
	})
	doneTurn := a.RT.TrackTurn()
	go func() {
		defer doneTurn()
		defer titleCancel()
		if titleCtx.Err() != nil {
			return
		}
		updated, ok, err := generateAutoTitle(titleCtx, a.RT.Data.Store, turnAgent, titleModel, sid, firstText, providerID, modelID, pricing)
		if err != nil && titleCtx.Err() == nil {
			log.Printf("plume: auto-title generation failed for session %q: %v", sid, err)
		}
		updateAndNotify(func() {
			if view.TitleCancel != nil {
				view.TitleCancel = nil
			}
			if err == nil && ok && !view.Disposed && a.Views[sid] == view {
				sidebarsess.ApplyAutoTitle(a, updated)
				a.Signals.Notify(kit.DomainSidebar, kit.DomainChat)
			}
		})
	}()
}

func (t *Controller) finishOrphanDeletionOnUI(sessionID string, delErr error) {
	if delErr == nil && t.App != nil {
		// 写队列可能已关闭，补偿成功后先摘除在途重读已经发布的空会话。
		t.App.RemoveSessionSummaries(map[string]bool{sessionID: true})
		t.App.Signals.Notify(kit.DomainSidebar)
	}
	if delErr != nil {
		log.Printf("plume: delete orphan draft session %q failed: %v", sessionID, delErr)
		if t.App != nil {
			t.App.ErrorText = delErr.Error()
			t.App.PushToast(ui.Toast{Title: locales.AppHistoryUpdateFailedToast(delErr.Error()), Type: "error"})
			t.App.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
		}
	}
	if t.Sessions != nil {
		t.Sessions.ReloadSessions()
	} else if t.App != nil && t.App.Host.ReloadSessions != nil {
		t.App.Host.ReloadSessions()
	}
}

func (t *Controller) recycleOrphanDraftSessionIfUnowned(sid string, expected *state.SessionView) {
	a := t.App
	if a == nil || sid == "" || a.RT == nil || a.RT.Data == nil || a.RT.Data.Store == nil {
		return
	}
	// 若该 ID 已归属其他存活会话视图，则严禁误删对方的持久记录。
	if existing := a.Views[sid]; existing != nil && existing != expected && !existing.Disposed {
		return
	}
	rt, store, update := a.RT, a.RT.Data.Store, a.RT.DispatchFn()
	baseCtx := cmp.Or(rt.LifeCtx, context.Background())
	doneTurn := rt.TrackTurn()
	go func() {
		defer doneTurn()
		delErr := store.DeleteOrphan(baseCtx, sid)
		if update != nil {
			update(func() {
				t.finishOrphanDeletionOnUI(sid, delErr)
			})
		} else if delErr != nil {
			log.Printf("plume: delete orphan draft session %q failed: %v", sid, delErr)
		}
	}()
}

// ActiveTurnID 返回指定会话当前正在执行的真实 turnId（并发安全，零锁）。
func (t *Controller) ActiveTurnID(sessionID string) string {
	sid := strings.TrimSpace(sessionID)
	if t == nil || sid == "" {
		return ""
	}
	if v, ok := t.activeTurnIDs.Load(sid); ok {
		s, _ := v.(string)
		return s
	}
	return ""
}

func (t *Controller) nextTurnID(sessionID string) string {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = "draft"
	}
	return fmt.Sprintf("turn-%s-%d-%d", sid, time.Now().UnixNano(), t.turnSeq.Add(1))
}

func (t *Controller) setActiveTurnID(sessionID, turnID string) {
	sid, tid := strings.TrimSpace(sessionID), strings.TrimSpace(turnID)
	if t != nil && sid != "" && tid != "" {
		t.activeTurnIDs.Store(sid, tid)
	}
}

// AdoptDraft 是新对话在会话库里建好了：记到它的 id 下，人还停在新对话上的话就换成它；
// 返回 true 表示草稿视图已成功接纳，false 表示该草稿已被丢弃或存在 ID 冲突。
func (t *Controller) AdoptDraft(view *state.SessionView, summary session.Summary) bool {
	return t.adoptDraft(view, summary, false)
}

// adoptDraftForTurn 在 UI 主线程同步完成首轮草稿转正与面板过继，并按会话实际归属决定删库与唯一一次 FinishReply。
// 返回 true 表示正式会话与页面归属已就绪且本轮未取消，可安全进入工作区准备与模型工具调用。
func (t *Controller) adoptDraftForTurn(
	ctx context.Context,
	snap *turnLaunchSnapshot,
	summary session.Summary,
	curReply *state.ChatMessage,
) bool {
	rt := snap.rt
	store := rt.Data.Store
	wait := snap.draftAdoptTimeout
	if wait <= 0 {
		wait = defaultDraftAdoptTimeout
	}

	adoptCtx, cancelAdopt := context.WithTimeout(ctx, wait)
	adopted := false
	// 因为首轮工具调用必须命中过继后的正式会话面板与浏览器会话池，
	// 所以经 Runtime.CallUI 同步等待主线程完成 adoptDraft，并借其取消/超时原子守卫阻止失效闭包迟发。
	ranOnUI := rt.CallUI(adoptCtx, func() {
		adopted = t.adoptDraft(snap.view, summary, snap.planModeSnap)
		if adopted {
			if t.NotifyPopoutWindows != nil {
				t.NotifyPopoutWindows()
			} else {
				deskwin.NotifyPopoutWindows(t.App)
			}
		}
	})
	adoptErr := adoptCtx.Err()
	cancelAdopt()

	if !ranOnUI {
		// 因为 CallUI 拦截了接管闭包且永不迟发，新建会话尚未归属 UI，须经脱离超时上下文回收孤儿空会话。
		delErr := store.DeleteOrphan(ctx, summary.ID)
		if ctx.Err() != nil {
			snap.UpdateAndNotify(func() {
				t.FinishReply(snap.view, curReply, agent.TurnResult{Reply: llm.Message{StopReason: llm.StopAborted}}, nil)
				t.finishOrphanDeletionOnUI(summary.ID, delErr)
			})
			return false
		}
		if adoptErr == nil {
			adoptErr = context.Canceled
		}
		err := fmt.Errorf("bind draft session %s: %w", summary.ID, adoptErr)
		if delErr != nil {
			err = fmt.Errorf("%w (cleanup failed: %w)", err, delErr)
		}
		snap.UpdateAndNotify(func() {
			t.FinishReply(snap.view, curReply, agent.TurnResult{}, err)
			t.finishOrphanDeletionOnUI(summary.ID, delErr)
		})
		return false
	}

	if !adopted {
		// 因为草稿已弃置或存在 ID 冲突且 adoptDraft 内部已按归属决策回收孤儿，此处仅补唯一一次回复收尾并中止本轮。
		snap.UpdateAndNotify(func() {
			t.FinishReply(snap.view, curReply, agent.TurnResult{Reply: llm.Message{StopReason: llm.StopAborted}}, nil)
		})
		return false
	}

	if ctx.Err() != nil {
		// 因为停止发生在接管执行期间或刚接管完成后，会话、面板与队列已归属 UI，不得删库，仅做唯一一次取消收尾。
		snap.UpdateAndNotify(func() {
			t.FinishReply(snap.view, curReply, agent.TurnResult{Reply: llm.Message{StopReason: llm.StopAborted}}, nil)
			if t.Sessions != nil {
				t.Sessions.ReloadSessions()
			}
		})
		return false
	}

	return true
}

func (t *Controller) adoptDraft(view *state.SessionView, summary session.Summary, planMode bool) bool {
	a := t.App
	sid := strings.TrimSpace(summary.ID)
	if a == nil || sid == "" {
		return false
	}
	if view == nil || view.Disposed {
		t.recycleOrphanDraftSessionIfUnowned(sid, view)
		return false
	}
	// 同一活指针已接管该正式 ID 时幂等返回，绝不重复写盘队列、重复过继面板或重复广播开窗。
	if a.Views != nil && a.Views[sid] == view && view.Id == sid {
		return true
	}
	// 同一主线程回调内先核对视图，再受理队列。拒收时原草稿继续持有完整待发项。
	if !a.CanAttachSessionView(sid, view) || !t.submitDraftQueue(view, sid) {
		t.recycleOrphanDraftSessionIfUnowned(sid, view)
		return false
	}
	if !a.AttachSessionView(sid, view) {
		t.recycleOrphanDraftSessionIfUnowned(sid, view)
		return false
	}
	a.InsertSessionSummary(summary, 0)
	if planMode {
		a.AgentRuntime.Workflow.EnsureInit()
		a.AgentRuntime.Workflow.PlanModeBySess[sid] = true
	}
	if a.RT != nil && a.RT.Agent != nil {
		for _, item := range view.Queue {
			if item.Steered {
				a.RT.Agent.DeliveryBus().PushSteered(sid, item)
			}
		}
	}
	if !a.DetachDraftView(view) {
		return true
	}
	a.Composer.DraftModelID = ""
	a.Composer.DraftThinkingEffort = ""
	if planMode {
		a.AgentRuntime.Workflow.PlanDraftMode = false
	}
	// 因为当前草稿面板与浏览器草稿池归属正在转正的 view，即便建库期间主窗已切去其他会话也须同步过继，
	// 且下层 panelCtrl.AdoptDraft 与 MigrateDraftBrowserSession 不会抢夺非空主窗焦点。
	if t.AdoptDraftPanel != nil {
		t.AdoptDraftPanel(sid)
	}
	if a.CurrentID == "" {
		a.ActivePane().SessionID = sid
		a.ReplaceCurrentHistory("", sid)
		a.CommitActiveSession(sid)
	}
	if t.OnSessionOpened != nil {
		t.OnSessionOpened(sid)
	}
	if t.Sessions != nil && t.Sessions.OnSplitSessionOpened != nil {
		t.Sessions.OnSplitSessionOpened(sid)
	} else {
		a.SyncSplitOnSessionOpened(sid)
	}
	a.Signals.Notify(kit.DomainChat, kit.DomainSidebar, kit.DomainLayout)
	if a.Host.RefreshTray != nil {
		a.Host.RefreshTray()
	}
	return true
}

func (t *Controller) refreshPopoutAndTray() {
	if t.NotifyPopoutWindows != nil {
		t.NotifyPopoutWindows()
	} else {
		deskwin.NotifyPopoutWindows(t.App)
	}
	if t.App.Host.RefreshTray != nil {
		t.App.Host.RefreshTray()
	}
}

// FinishReply 完成单轮回复主线程收尾，按优先级驱动模型重发、立即插发、顺序出队、空闲压缩与完成通知。
func (t *Controller) FinishReply(view *state.SessionView, reply *state.ChatMessage, res agent.TurnResult, err error) {
	a := t.App
	stored := res.Reply
	if res.ReplySeq >= 0 {
		reply.Seq = res.ReplySeq
	}
	reply.Done = true
	reply.SyncStream(true)
	reply.Retry = nil
	if stored.FinishedAt > 0 {
		reply.FinishedAt = time.UnixMilli(stored.FinishedAt)
	} else {
		reply.FinishedAt = time.Now()
	}
	reply.Stopped = stored.StopReason == llm.StopAborted || res.Stop.Reason == session.StopReasonAborted
	if res.Stop.Reason != "" && res.Stop.Reason != session.StopReasonDone {
		cp := res.Stop
		view.LastStop = &cp
	} else if err != nil {
		view.LastStop = &session.TurnStop{Reason: session.StopReasonError, Error: err.Error()}
	} else if reply.Stopped {
		view.LastStop = &session.TurnStop{Reason: session.StopReasonAborted}
	} else {
		view.LastStop = nil
	}
	if err != nil {
		reply.Failed = err.Error()
		reply.FailedHint = sessionops.ClassifyFailureHint(reply.Failed)
		sessionops.MarkWaitingRetries(reply, "gave_up")
	} else if reply.Stopped {
		sessionops.MarkWaitingRetries(reply, "stopped")
	} else {
		sessionops.MarkWaitingRetries(reply, "recovered")
	}
	if stored.Usage != nil {
		u := *stored.Usage
		reply.Usage = &u
		reply.OutputTokens = stored.Usage.Output
	}
	if stored.FileChanges != nil {
		fc := *stored.FileChanges
		reply.FileChanges = &fc
		a.AgentRuntime.Workflow.EnsureInit()
		a.AgentRuntime.Workflow.Delivery.Bump()
		if len(fc.IDs) > 0 && view.Id != "" {
			turnhost.RefreshWorkspaceAfterDiskChange(a, t.TurnHost, a.SessionCWD(view.Id), "")
		}
	}
	if reply.Thinking != "" {
		reply.ThinkingOpen = false
	}
	if view.Cancel != nil {
		view.Cancel()
		view.Cancel = nil
	}
	view.ActiveToolStep = ""
	view.LastToolName = ""
	view.LastToolSummary = ""
	a.SyncKeepAwake()
	if view.Id != "" {
		outcome := "completed"
		switch {
		case reply.Stopped || res.Stop.Reason == session.StopReasonAborted:
			outcome = "cancelled"
		case err != nil || stored.StopReason == llm.StopError || res.Stop.Reason == session.StopReasonError:
			outcome = "failed"
		case res.Stop.Reason == session.StopReasonMaxTurns:
			outcome = "max_turns"
		case res.Stop.Reason == session.StopReasonStalled:
			outcome = "stalled"
		}
		if t.OnTurnFinished != nil {
			t.OnTurnFinished(view.Id, outcome)
		}
		t.activeTurnIDs.Delete(strings.TrimSpace(view.Id))
	}

	// 停轮与删库并行。提交前保留待发项，删除失败时由原视图继续持有。
	if a.SessionList.PendingDeletes[view.Id] {
		return
	}
	orphaned := view.Disposed ||
		(view.Id != "" && a.Views[view.Id] != view) ||
		(view.Id == "" && a.Draft != view)
	if orphaned {
		view.PendingResend = nil
		view.PendingSendNow = nil
		view.Queue = nil
		view.QueueOpGen++
		t.refreshPopoutAndTray()
		return
	}

	if view.PendingResend != nil {
		if view.PendingSendNow != nil {
			pending := view.PendingSendNow
			view.PendingSendNow = nil
			t.PrependToQueue(view, *pending)
		}
		t.UnsteerSessionQueue(view, false)
		req := view.PendingResend
		view.PendingResend = nil
		t.ExecuteModelResend(view, req)
		return
	}

	if view.PendingSendNow != nil {
		next := view.PendingSendNow
		view.PendingSendNow = nil
		t.UnsteerSessionQueue(view, false)
		if model, ok := a.ModelForSession(view.Id); ok {
			meta := queuedTurnMeta(*next)
			meta.interruptedPrev = true
			if t.startTurnCore(view, next.Text, next.Attachments, false, model, next.Delivery, meta, next.FileRefs...) && view.Cancel != nil {
				return
			}
		}
		// 因为旧轮已结束，拒启退回的 PendingSendNow 项应作为普通队首保留在首位，避免后续降级逻辑误挪至队尾。
		next.Steered = false
		t.PrependToQueue(view, *next)
	} else if !reply.Stopped && err == nil && len(view.Queue) > 0 {
		if _, started := t.PumpIdleQueueHead(view); started {
			return
		}
	}
	t.UnsteerSessionQueue(view, !reply.Stopped && err == nil)
	if !reply.Stopped && err == nil && len(view.Queue) == 0 {
		if view.Id != "" && a.RT != nil && a.RT.Collab != nil && a.RT.Collab.Hub() != nil && a.RT.Collab.Hub().ReadyCount(view.Id) > 0 && t.WakeCollabSession != nil {
			t.WakeCollabSession(view.Id)
			if view.Cancel != nil {
				return
			}
		}
		if view.Id != "" && a.RT != nil && a.RT.Agent != nil && a.RT.Agent.DeliveryBus().PendingBackgroundNoticeCount(view.Id) > 0 {
			t.OnBackgroundNoticesReady(view.Id)
			if view.Cancel != nil {
				return
			}
		}
		t.ScheduleIdleCompactionForView(view)
	}

	pendingBg := view.Id != "" && a.RT != nil && a.RT.Ext != nil && a.RT.Ext.BgJobs != nil && a.RT.Ext.BgJobs.PendingCount(view.Id) > 0
	if pendingBg {
		bgJobs, sid, lifeCtx := a.RT.Ext.BgJobs, view.Id, a.RT.LifeCtx
		a.RT.Spawn(func() {
			bgJobs.ProbeStanding(lifeCtx, sid)
		})
	}

	if view.Id != "" && !reply.Stopped {
		sessionID := view.Id
		failed := err != nil || stored.StopReason == llm.StopError
		summary, found := a.FindSession(sessionID)
		hiddenSub := found && sessionops.IsHiddenSubsession(summary)
		if !hiddenSub && !deskwin.IsSessionVisible(a, sessionID) {
			title := t.Sessions.SessionTitleByID(sessionID)
			activity := state.ActivityDone
			toastTitle := locales.AppSessionDoneToast(title)
			toastType := "success"
			if failed {
				activity = state.ActivityFailed
				toastTitle = locales.AppSessionFailedToast(title)
				toastType = "error"
			}
			sidebarsess.SetSessionActivity(a, sessionID, activity)
			a.PushToast(ui.Toast{
				ID:       "session-done-" + sessionID,
				Title:    toastTitle,
				Type:     toastType,
				Action:   locales.AppToastJump(),
				OnAction: func() { t.Sessions.OpenSession(sessionID) },
			})
		} else if !hiddenSub {
			sidebarsess.SetSessionActivity(a, sessionID, state.ActivityNone)
		}
		// 若本轮正常收束但仍有会触发跟进轮的活跃后台任务在运行，暂扣「回复已完成」桌面通知，待后台任务最终收尾再通知。
		if !failed && pendingBg {
			a.MarkPendingDoneNotify(sessionID)
		} else {
			a.ClearPendingDoneNotify(sessionID)
			if a.Prefs.NotificationsEnabled() && a.Host.NotifyDesktop != nil {
				if target, ok := sessionops.ResolveDesktopNotifyTarget(a, sessionID); ok {
					body := locales.AppNotifyReplyDone()
					if failed {
						body = locales.NotifyStatusFailed()
					}
					a.Host.NotifyDesktop(target.ID, t.Sessions.SessionTitleByID(target.ID), body)
				}
			}
		}
	}
	a.Signals.Notify(kit.DomainChat, kit.DomainComposer, kit.DomainSidebar)
	t.refreshPopoutAndTray()
}

// StopCurrent 停止当前活跃会话的流式生成。
func (t *Controller) StopCurrent() {
	t.StopSession(t.App.CurrentID)
}

// StopSession 停止指定会话的流式生成、洗白未消费插话项并取消待唤醒项。
func (t *Controller) StopSession(sessionID string) {
	a := t.App
	view := sessionops.ResolveSessionView(a, sessionID)
	if view == nil || view.Cancel == nil {
		return
	}
	view.PendingSendNow = nil
	view.PendingResend = nil
	t.UnsteerSessionQueue(view, false)
	if a.RT != nil && a.RT.Agent != nil && view.Id != "" {
		a.RT.Agent.DeliveryBus().ClearBackgroundNotices(view.Id)
	}
	view.Cancel()
	if canceled := turnhost.StopSessionRuntime(a, view.Id); canceled > 0 {
		turnhost.NotifyStoppedWithWakeups(a, canceled)
	}
	a.Signals.Notify(kit.DomainChat, kit.DomainComposer, kit.DomainSidebar)
	if t.NotifyPopoutWindows != nil {
		t.NotifyPopoutWindows()
	} else {
		deskwin.NotifyPopoutWindows(a)
	}
	if a.RT != nil && a.RT.HasDispatch() {
		a.RT.Dispatch(func() {})
	}
}
