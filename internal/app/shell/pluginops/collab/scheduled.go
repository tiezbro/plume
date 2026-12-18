// scheduled.go 承载持久化定时任务宿主 Scheduled（调度器生命周期、启用态、运行索引、防竞态发轮、实时忙碌判定与失败通知）。
package collab

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/sessionctl"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	scheduledplugin "plume/internal/plugin/builtin/scheduled"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/plugin/runtime/capext/scheduled"
	"plume/internal/ui/tokens/theme"
)

// ScheduledRailPageKey 是定时任务内置插件独立活动栏页的规范路由键。
const ScheduledRailPageKey = "ext:" + scheduledplugin.PluginID + ":" + scheduledplugin.RailPageID

// ScheduledDeps 汇集构造独立定时任务宿主所需的共享状态、发轮方法值与窄回调。
type ScheduledDeps struct {
	App              *state.App
	Runtime          *state.Runtime
	DataDir          string
	Sessions         *sessionctl.Controller
	ReloadSessions   func()
	PluginRuntime    func() *pluginruntime.Runtime
	StartTurn        StartTurnFunc
	SchedulerOptions scheduled.SchedulerOptions
	OpenRailPage     func(pageID string)
	NotifyPageChange func(payload json.RawMessage)
}

// Scheduled 唯一持有定时任务持久化调度器、启用态与运行中会话索引，实现 scheduled.TurnHost（零互斥锁）。
type Scheduled struct {
	app              *state.App
	rt               *state.Runtime
	sessions         *sessionctl.Controller
	reloadSessions   func()
	pluginRuntimeFn  func() *pluginruntime.Runtime
	startTurn        StartTurnFunc
	openRailPage     func(pageID string)
	notifyPageChange func(payload json.RawMessage)
	sched            *scheduled.Scheduler
	enabled          atomic.Bool
	running          sync.Map // sessionID(string) -> bool
}

var _ scheduled.TurnHost = (*Scheduled)(nil)

// NewScheduled 构造并按当前偏好启动持久化定时任务调度器；存储读取失败时返回明确错误。
func NewScheduled(deps ScheduledDeps) (*Scheduled, error) {
	s := newInactiveScheduled(deps)
	opts := deps.SchedulerOptions
	if opts.CaptureNewTaskEnv == nil {
		opts.CaptureNewTaskEnv = s.CaptureNewTaskEnv
	}
	if opts.InspectTaskSessions == nil {
		opts.InspectTaskSessions = s.InspectTaskSessions
	}
	dataDir := strings.TrimSpace(deps.DataDir)
	if dataDir == "" && deps.App != nil {
		dataDir = strings.TrimSpace(deps.App.DataDir)
	}
	if dataDir == "" && s.rt != nil && s.rt.Data != nil {
		dataDir = strings.TrimSpace(s.rt.Data.DataDir)
	}
	sched, err := scheduled.NewScheduler(dataDir, s, opts)
	if err != nil {
		return nil, err
	}
	s.sched = sched
	if s.enabled.Load() && s.rt != nil {
		s.sched.Start(s.rt.LifeCtx)
	}
	return s, nil
}

func newInactiveScheduled(deps ScheduledDeps) *Scheduled {
	rt := deps.Runtime
	if rt == nil && deps.App != nil {
		rt = deps.App.RT
	}
	reloadSessions := deps.ReloadSessions
	if reloadSessions == nil && deps.Sessions != nil {
		reloadSessions = deps.Sessions.ReloadSessions
	}
	s := &Scheduled{
		app:              deps.App,
		rt:               rt,
		sessions:         deps.Sessions,
		reloadSessions:   reloadSessions,
		pluginRuntimeFn:  deps.PluginRuntime,
		startTurn:        deps.StartTurn,
		openRailPage:     deps.OpenRailPage,
		notifyPageChange: deps.NotifyPageChange,
	}
	enabled := true
	if deps.App != nil {
		enabled = deps.App.Prefs.PluginEnabled(scheduled.PluginID, true)
	}
	s.enabled.Store(enabled)
	return s
}

// Scheduler 返回底层持久化单飞调度器实例，供能力绑定与调用方读写任务状态。
func (s *Scheduled) Scheduler() *scheduled.Scheduler {
	if s == nil {
		return nil
	}
	return s.sched
}

// Enabled 报告定时任务插件当前是否处于启用态。
func (s *Scheduled) Enabled() bool {
	return s != nil && s.enabled.Load()
}

// BindCapextDeps 将持久化定时任务调度器绑定到 capext.Deps.ScheduledOps。
func (s *Scheduled) BindCapextDeps(deps *capext.Deps) {
	if s != nil && deps != nil && s.sched != nil {
		deps.ScheduledOps = s.sched
	}
}

// AttachRuntime 同步定时任务调度器的运行期启停状态，返回幂等反注册闭包。
func (s *Scheduled) AttachRuntime(pluginRT *pluginruntime.Runtime) func() {
	if s != nil && s.rt != nil {
		s.SyncEnabledState(pluginRT)
	}
	return func() {}
}

// Close 幂等停止后台调度循环并限时等待退出，可安全重复调用。
func (s *Scheduled) Close() {
	if s == nil || s.sched == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	s.sched.StopContext(ctx)
}

// IsSessionTracked 报告指定会话当前是否被标记为运行中（后台线程安全）。
func (s *Scheduled) IsSessionTracked(sid string) bool {
	if s == nil || sid == "" {
		return false
	}
	_, tracked := s.running.Load(sid)
	return tracked
}

// InspectTaskSessions 批量查询定时任务最近运行会话的存在性、实时忙碌态与待审批状态。
func (s *Scheduled) InspectTaskSessions(ctx context.Context, sessionIDs []string) map[string]pluginapi.ScheduledTaskSessionStatus {
	if s == nil || s.app == nil {
		return nil
	}
	return sessionctl.InspectScheduledSessions(ctx, s.app, s.IsSessionTracked, sessionIDs, func(err error) {
		logCollabErr("scheduled inspect sessions", "", err)
	})
}

// EvalSessionLive 在 CallUI 之外聚合线程安全运行事实，仅在 CallUI 内读取无锁 UI 状态并交由纯函数判定。
func (s *Scheduled) EvalSessionLive(ctx context.Context, sid string) (running, waiting bool) {
	sid = strings.TrimSpace(sid)
	if s == nil || s.rt == nil || sid == "" {
		return false, false
	}
	facts := state.SessionLiveFacts{TrackedRunning: s.IsSessionTracked(sid)}
	if collab := s.rt.Collab; collab != nil {
		if collab.Waiters != nil {
			if cnt, _ := collab.Waiters.PendingSummary(sid); cnt > 0 {
				facts.PendingCollab = true
			}
		}
		if !facts.PendingCollab && collab.Coordinator != nil && collab.Waiters != collab.Coordinator {
			if cnt, _ := collab.Coordinator.PendingSummary(sid); cnt > 0 {
				facts.PendingCollab = true
			}
		}
	}
	if s.rt.Ext != nil && s.rt.Ext.BgJobs != nil {
		for _, job := range s.rt.Ext.BgJobs.List(sid) {
			facts.BgJobs = append(facts.BgJobs, state.ScheduledBgJobFact{
				Status:        string(job.Status),
				Finished:      job.FinishedAt != nil,
				Standing:      job.Standing,
				Kind:          string(job.Kind),
				HasAdvertised: len(job.Advertised) > 0,
				Command:       job.Command,
			})
		}
	}
	// CallUI 仅采集主线程独占的运行态、审批与子智能体会话；上下文已取消时沿用后台事实继续纯函数判定。
	_ = s.rt.CallUI(ctx, func() {
		if s.app == nil {
			return
		}
		facts.SelfRunning = s.app.IsRunning(sid)
		facts.SelfWaitingApproval = state.HasPendingApproval(s.app.AgentRuntime.Approvals, sid)
		for _, item := range s.app.Sessions {
			if item.ParentSessionID == sid && strings.TrimSpace(item.Owner) == "plume.subagents" {
				facts.AnySubagentWaiting = facts.AnySubagentWaiting || state.HasPendingApproval(s.app.AgentRuntime.Approvals, item.ID)
				facts.AnySubagentRunning = facts.AnySubagentRunning || s.app.IsRunning(item.ID) || s.IsSessionTracked(item.ID)
			}
		}
	})
	return state.EvalSessionLiveState(facts)
}

// CaptureNewTaskEnv 经受控 UI 同步捕获新建定时任务时的缺省项目、工作目录与外部引擎 ID。
func (s *Scheduled) CaptureNewTaskEnv() (projectID, cwd, agentID string) {
	if s == nil || s.rt == nil {
		return "", "", ""
	}
	ctx, cancel := context.WithTimeout(cmp.Or(s.rt.LifeCtx, context.Background()), 2*time.Second)
	defer cancel()
	_ = s.rt.CallUI(ctx, func() {
		if s.app == nil {
			return
		}
		sid := s.app.ActiveSessionID()
		if proj := s.app.ProjectForSession(sid); proj != nil {
			projectID, cwd = proj.ID, proj.Path
		} else if sid != "" {
			cwd = strings.TrimSpace(s.app.SessionCWD(sid))
		}
		if active, ok := s.app.ActiveModel(); ok {
			agentID = active.EngineMeta().HarnessID()
		}
	})
	return projectID, cwd, agentID
}

// OnPluginDisabled 在定时任务插件被停用时立即停止后台调度循环并退出独立活动栏页。
func (s *Scheduled) OnPluginDisabled(pluginID string) {
	if s != nil && strings.TrimSpace(pluginID) == scheduled.PluginID {
		s.ApplyEnabledState(false)
	}
}

// SyncEnabledState 根据插件运行时最新目录状态同步定时任务调度器的启停态。
func (s *Scheduled) SyncEnabledState(pluginRT *pluginruntime.Runtime) {
	if s == nil {
		return
	}
	enabled := s.enabled.Load()
	if entry, ok := pluginCatalogEntry(pluginRT, scheduled.PluginID); ok {
		enabled = entry.Status == "enabled"
	}
	s.ApplyEnabledState(enabled)
}

// ApplyEnabledState 切换定时任务启用态：启用时启动后台循环，停用时阻断新调度并等待调度循环退出。
func (s *Scheduled) ApplyEnabledState(enabled bool) {
	if s == nil {
		return
	}
	prev := s.enabled.Swap(enabled)
	if s.sched == nil || (prev == enabled && s.sched.IsRunning() == enabled) {
		return
	}
	if enabled && s.rt != nil {
		s.sched.Start(s.rt.LifeCtx)
	} else if !enabled {
		s.sched.Stop()
	}
	if s.rt != nil {
		s.rt.Dispatch(func() {
			if s.app == nil {
				return
			}
			if !s.enabled.Load() && s.app.MainWindow().ActivePluginRailPage == ScheduledRailPageKey {
				s.app.LeavePluginRailPage()
			}
			s.app.Signals.Notify(kit.DomainPlugins, kit.DomainSidebar, kit.DomainOverlays)
		})
	}
}

// OnTurnStarted 在会话开始发轮时登记运行索引（可在后台安全调用，不访问 UI 状态）。
func (s *Scheduled) OnTurnStarted(sid string) {
	if trimmed := strings.TrimSpace(sid); s != nil && trimmed != "" {
		s.running.Store(trimmed, true)
	}
}

// OnTurnFinished 须在 UI 主线程调用：清除运行索引并仅对匹配的首轮调度执行一次结算。
func (s *Scheduled) OnTurnFinished(pluginRT *pluginruntime.Runtime, sid, outcome string) {
	trimmed := strings.TrimSpace(sid)
	if s == nil || trimmed == "" {
		return
	}
	s.running.Delete(trimmed)
	if s.sched == nil {
		return
	}
	out := strings.ToLower(strings.TrimSpace(outcome))
	failed := out == "failed" || out == "error" || out == "max_turns" || out == "stalled"
	errMsg := ""
	if failed {
		errMsg = cmp.Or(strings.TrimSpace(outcome), "failed")
		if s.app != nil {
			if view := s.app.Views[trimmed]; view != nil {
				for _, m := range slices.Backward(view.Messages) {
					if m != nil && strings.TrimSpace(m.Failed) != "" {
						errMsg = strings.TrimSpace(m.Failed)
						break
					}
				}
			}
		}
	}
	_, matched, err := s.sched.OnTurnFinished(trimmed, failed, errMsg)
	logCollabErr("scheduled turn finished", trimmed, err)
	if matched {
		s.NotifyAndSync(pluginRT, "")
	}
}

// OnSessionOpened 须在 UI 主线程调用：打开对应会话时仅将匹配该会话的未读失败任务标为已读。
func (s *Scheduled) OnSessionOpened(sid string) {
	trimmed := strings.TrimSpace(sid)
	if s == nil || s.sched == nil || trimmed == "" {
		return
	}
	marked := false
	for _, task := range s.sched.UnseenFailures() {
		if strings.TrimSpace(task.LastSessionID) == trimmed {
			_, err := s.sched.SaveTask(pluginapi.ScheduledTaskSaveRequest{
				Task:     pluginapi.ScheduledTask{ID: task.ID},
				MarkSeen: true,
			})
			logCollabErr("scheduled open mark seen", task.ID, err)
			marked = marked || err == nil
		}
	}
	if marked && s.app != nil {
		s.app.Signals.Notify(kit.DomainPlugins, kit.DomainOverlays, kit.DomainSidebar)
	}
}

// OnSessionDeleted 须在 UI 主线程调用：在会话被删除时清理定时任务对其 LastSessionID 的引用并同步界面。
func (s *Scheduled) OnSessionDeleted(pluginRT *pluginruntime.Runtime, sid string) {
	trimmed := strings.TrimSpace(sid)
	if s == nil || s.sched == nil || trimmed == "" {
		return
	}
	s.running.Delete(trimmed)
	count, err := s.sched.OnSessionDeleted(trimmed)
	logCollabErr("scheduled session deleted", trimmed, err)
	if count > 0 {
		s.NotifyAndSync(pluginRT, "")
	}
}

// NotifyAndSync 刷新定时任务 UI 信号、按需向声明式提醒槽派发 refresh/focus，并经注入回调通知原生独立页。
func (s *Scheduled) NotifyAndSync(pluginRT *pluginruntime.Runtime, focusTaskID string) {
	if s == nil {
		return
	}
	if s.app != nil {
		s.app.Signals.Notify(kit.DomainPlugins, kit.DomainOverlays, kit.DomainSidebar)
	}
	actionID := "refresh"
	payload := json.RawMessage(`{}`)
	if fid := strings.TrimSpace(focusTaskID); fid != "" {
		actionID = "focus"
		payload = json.RawMessage(fmt.Sprintf(`{"focusTaskId":%q}`, fid))
	}
	if entry, ok := pluginCatalogEntry(pluginRT, scheduled.PluginID); ok && entry.Status == "enabled" && (entry.Phase == "ready" || actionID == "focus") {
		args, _ := json.Marshal(map[string]any{
			"slotId":   "alert",
			"slotKind": "composer_above",
			"actionId": actionID,
			"payload":  json.RawMessage(payload),
		})
		if rt := s.rt; rt != nil {
			rt.Spawn(func() {
				ctx, cancel := context.WithTimeout(cmp.Or(rt.LifeCtx, context.Background()), 5*time.Second)
				defer cancel()
				// 通过静态 slot.invoke(refresh/focus) 同步声明式提醒与聚焦目标，不再借重复 MountUI 刷新（D38）。
				_, err := pluginRT.InvokeUIRPC(ctx, scheduled.PluginID, "", 0, pluginapi.UIRPCRequest{
					SurfaceID: scheduledplugin.AlertSlotID,
					Method:    "slot.invoke",
					Args:      args,
				})
				logCollabErr("scheduled alert sync", scheduled.PluginID, err)
			})
		}
	}
	if s.notifyPageChange != nil {
		s.notifyPageChange(payload)
	}
}

// IsSessionBusy 实现 scheduled.TurnHost：判断目标会话当前是否正在运行或等待审批。
func (s *Scheduled) IsSessionBusy(ctx context.Context, sessionID string) bool {
	if s == nil {
		return false
	}
	running, waiting := s.EvalSessionLive(ctx, sessionID)
	return running || waiting
}

// LaunchScheduledTask 实现 scheduled.TurnHost：解析绑定引擎与工作区、建会话、预登记运行态并在主线程启动首轮。
// 若发轮已在主线程成功启动，即使并发收到迟到取消信号也绝不回滚误删已启动会话（A010）；
// 未启动前拒启或取消则回滚新建空会话与引用，并独立暴露清理失败错误。
func (s *Scheduled) LaunchScheduledTask(ctx context.Context, task pluginapi.ScheduledTask) (string, string, error) {
	if s == nil || s.app == nil || s.rt == nil || s.rt.Data == nil || s.rt.Data.Store == nil {
		return "", "", scheduled.ErrHostUnavailable
	}
	store := s.rt.Data.Store
	ctx = cmp.Or(ctx, context.Background())
	var (
		lastSum    session.Summary
		hasLastSum bool
	)
	if lastSID := strings.TrimSpace(task.LastSessionID); lastSID != "" {
		if got, err := store.Get(ctx, lastSID); err == nil {
			lastSum, hasLastSum = got, true
		}
	}
	var (
		projectID string
		cwd       string
		model     state.ComposerModel
		modelErr  error
	)
	hasTurnFn := s.startTurn != nil
	if !s.rt.CallUI(ctx, func() {
		projectID, cwd = state.ResolveScheduledWorkspace(s.app.Projects, task.ProjectID, task.CWD)
		if !hasLastSum && strings.TrimSpace(task.LastSessionID) != "" {
			lastSum, hasLastSum = s.app.FindSession(task.LastSessionID)
		}
		modelIn := state.ScheduledModelInput{
			TaskAgentID:      task.AgentID,
			PreferredModelID: s.app.Prefs.Model,
			ActiveModelIndex: s.app.ModelIdx,
		}
		if hasLastSum {
			modelIn.LastHarnessID = lastSum.HarnessID
			modelIn.LastModelID = lastSum.Model
		}
		model, modelErr = state.ResolveScheduledModel(s.app.Models, modelIn)
	}) {
		return "", "", cmp.Or(ctx.Err(), scheduled.ErrHostUnavailable)
	}
	if modelErr != nil && (hasTurnFn || errors.Is(modelErr, state.ErrScheduledBoundEngineMissing)) {
		return "", "", modelErr
	}
	harnessID := model.EngineMeta().HarnessID()
	sum, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ProjectID:   projectID,
		CWD:         cwd,
		Title:       task.Name,
		TitleEdited: true,
		Model:       model.Id,
		HarnessID:   harnessID,
	})
	if err != nil {
		return "", "", fmt.Errorf("create scheduled session: %w", err)
	}
	if s.rt.Collab != nil && s.rt.Collab.Causes() != nil {
		s.rt.Collab.Causes().SetCause(sum.ID, delivery.TurnCause{
			By:       delivery.CauseRuntime,
			SourceID: task.ID,
			PluginID: scheduled.PluginID,
		})
	}
	rollback := func() error {
		delErr := store.DeleteOrphan(ctx, sum.ID)
		s.rt.Dispatch(func() {
			if s.reloadSessions != nil {
				s.reloadSessions()
			}
		})
		if delErr != nil {
			return delErr
		}
		s.rt.OnSessionDeleted(sum.ID)
		var refErr error
		if s.sched != nil {
			_, refErr = s.sched.OnSessionDeleted(sum.ID)
			logCollabErr("scheduled rollback clear ref", sum.ID, refErr)
		}
		return errors.Join(delErr, refErr)
	}
	if s.sched != nil {
		if _, recErr := s.sched.RecordRunStarted(task.ID, sum.ID, harnessID); recErr != nil {
			primaryErr := fmt.Errorf("record scheduled run start: %w", recErr)
			if cleanErr := rollback(); cleanErr != nil {
				return "", "", errors.Join(primaryErr, fmt.Errorf("scheduled rollback cleanup: %w", cleanErr))
			}
			return "", "", primaryErr
		}
	}

	var (
		started  atomic.Bool
		startErr error
	)
	called := s.rt.CallUI(ctx, func() {
		if err := ctx.Err(); err != nil {
			startErr = err
			return
		}
		startErr = sessionctl.StartScheduledSessionOnUI(s.app, sum, task.Prompt, model, s.startTurn)
		if startErr == nil {
			started.Store(true)
		}
	})
	// 因为主线程一旦成功启动首轮便已产生真实运行会话，所以绝不能因并发迟到的 ctx 取消执行 rollback 误删会话（A010）。
	if started.Load() {
		return sum.ID, harnessID, nil
	}
	if !called || startErr != nil {
		primaryErr := cmp.Or(startErr, ctx.Err(), scheduled.ErrHostUnavailable)
		if cleanErr := rollback(); cleanErr != nil {
			return "", "", errors.Join(primaryErr, fmt.Errorf("scheduled rollback cleanup: %w", cleanErr))
		}
		return "", "", primaryErr
	}
	return sum.ID, harnessID, nil
}

// OnTasksChanged 实现 scheduled.TurnHost：任务存储变化后异步通知主线程刷新相关信号域。
func (s *Scheduled) OnTasksChanged() {
	if s != nil && s.rt != nil {
		s.rt.Dispatch(func() {
			if s.app != nil {
				s.app.Signals.Notify(kit.DomainPlugins, kit.DomainOverlays, kit.DomainSidebar)
			}
		})
	}
}

// NotificationItems 须在 UI 主线程调用：汇总当前未查看的定时任务失败通知条目及点击跳转动作。
func (s *Scheduled) NotificationItems(m locales.Messages) []stateplugins.NotificationItem {
	if s == nil || s.sched == nil || !s.enabled.Load() {
		return nil
	}
	unseen := s.sched.UnseenFailures()
	items := make([]stateplugins.NotificationItem, 0, len(unseen))
	for _, task := range unseen {
		taskID := task.ID
		targetSID := strings.TrimSpace(task.LastSessionID)
		items = append(items, stateplugins.NotificationItem{
			ID:        "scheduled-fail-" + taskID,
			SessionID: task.LastSessionID,
			Title:     task.Name,
			Status:    m.NotifyStatusFailed(),
			Color:     theme.Peek().Danger,
			Unread:    true,
			Priority:  1,
			OnClick: func() {
				_, err := s.sched.SaveTask(pluginapi.ScheduledTaskSaveRequest{
					Task:     pluginapi.ScheduledTask{ID: taskID},
					MarkSeen: true,
				})
				logCollabErr("scheduled notify mark seen", taskID, err)
				if s.app != nil {
					s.app.MainWindow().NotifyOpen = false
				}
				if targetSID != "" {
					if s.sessions != nil {
						s.sessions.OpenSession(targetSID)
					}
					if s.app != nil {
						s.app.Signals.Notify(kit.DomainPlugins, kit.DomainOverlays, kit.DomainSidebar)
					}
					return
				}
				if s.app != nil {
					s.app.CloseSettings()
					mainWin := s.app.MainWindow()
					mainWin.CmdK.Open = false
					mainWin.CloseTransientPopovers()
				}
				if s.openRailPage != nil {
					s.openRailPage(ScheduledRailPageKey)
				}
				var pRT *pluginruntime.Runtime
				if s.pluginRuntimeFn != nil {
					pRT = s.pluginRuntimeFn()
				}
				s.NotifyAndSync(pRT, taskID)
			},
		})
	}
	return items
}
