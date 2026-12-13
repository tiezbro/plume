// task_status_capsule.go 实现面向对话流按回合锚定的 120fps 任务状态胶囊：
// 每回合独立以 taskCapsuleSliceEqual 门控 ui.NewMemoFunc，直接复用 L2 agentstatus.StatusIsland 渲染，
// 确保 1,000+ 历史任务中流式刷新最新回合时仅局部更新目标回合，历史回合零重建且停钟 0fps。
package transcript

import (
	"cmp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/mascot"
	agentstatus "plume/internal/ui/molecules/agentplan/status"
	"plume/internal/ui/tokens/icons"
)

// testTaskCapsuleObserver 仅用于同包无头单测观测各回合胶囊的挂载与快照计算次数，生产路径恒为 nil。
var testTaskCapsuleObserver func(event, groupKey string)

// mountTaskProjectionSignal 订阅父会话的窄只读任务投影变更，并将后台通知经 c.Post 安全切回 UI 主线程。
func mountTaskProjectionSignal(c *ui.Context, prov TaskProjectionProvider, sid string) *ui.Signal[uint64] {
	cleanSID := strings.TrimSpace(sid)
	if c == nil || prov == nil || cleanSID == "" {
		return nil
	}
	verSig := ui.NewSignal(prov.Version(cleanSID))
	var unmounted atomic.Bool
	unsub := prov.Subscribe(func(changedParentID string) {
		if unmounted.Load() {
			return
		}
		if changedParentID != "" && changedParentID != cleanSID {
			return
		}
		// 因为 Subscribe 回调可能在后台协程触发，所以必须经 c.Post 回到主线程修改 UI 信号。
		c.Post(func() {
			if unmounted.Load() {
				return
			}
			nextVer := prov.Version(cleanSID)
			if nextVer != verSig.Peek() {
				verSig.Set(nextVer)
			} else {
				verSig.Set(verSig.Peek() + 1)
			}
		})
	})
	ui.OnCleanup(func() {
		unmounted.Store(true)
		if unsub != nil {
			unsub()
		}
	})
	return verSig
}

// mountTaskCapsuleTicker 仅在本回合存在运行中任务时按虚拟时钟每秒推进一次，历史终态回合严格 0fps 停钟。
func mountTaskCapsuleTicker(c *ui.Context, activeFn func() bool) *ui.Signal[uint64] {
	tickSig := ui.NewSignal[uint64](0)
	if c == nil || activeFn == nil {
		return tickSig
	}
	var cancel func()
	stop := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	var schedule func()
	schedule = func() {
		stop()
		cancel = c.After(time.Second, func() {
			cancel = nil
			if !ui.Untrack(activeFn) {
				return
			}
			tickSig.Set(tickSig.Peek() + 1)
			schedule()
		})
	}
	ui.OnCleanup(stop)
	ui.Watch(activeFn, func(active, _ bool) {
		if active && cancel == nil {
			schedule()
		} else if !active {
			stop()
		}
	})
	return tickSig
}

// buildTaskStatusCapsuleFor 为单个对话回合的 ItemAgentStatus 独立建立带等值比较的回合级 Memo 并渲染 StatusIsland。
func (a *view) buildTaskStatusCapsuleFor(
	view *state.SessionView,
	cp *pane.ChatPane,
	it state.TranscriptItem,
	readSnap func() transcriptSnap,
) {
	if a == nil || a.host.TaskProjection == nil || (cp != nil && cp.IsChild()) {
		return
	}
	c := ui.Current()
	sid := paneSessionID(cp, view)
	if sid == "" {
		return
	}
	rowKey := it.Key
	groupKey := it.GroupKey
	islandKey := paneScopedKey(cp, "task-status-island-"+rowKey)

	// 每个回合独立对本轮任务子集建立带 taskCapsuleSliceEqual 等值拦截的 Memo，
	// 使最新轮次高频流式更新时历史轮次在 Memo 边界短路，零快照重建、零重排。
	roundTasksMemo := ui.NewMemoFunc(func() []TaskCapsuleItem {
		return readSnap().taskGroups[rowKey]
	}, taskCapsuleSliceEqual)

	hasTasksMemo := ui.NewMemo(func() bool {
		return len(roundTasksMemo.Get()) > 0
	})
	hasRunningMemo := ui.NewMemo(func() bool {
		for _, t := range roundTasksMemo.Get() {
			if t.State == TaskCapsuleRunning {
				return true
			}
		}
		return false
	})

	readSelected := func() string { return "" }
	if a.host.SelectedTaskID != nil {
		selectedInRoundMemo := ui.NewMemo(func() string {
			a.watchDomains(kit.DomainPanel, kit.DomainOverlays)
			sel := strings.TrimSpace(a.host.SelectedTaskID(sid))
			if sel == "" {
				return ""
			}
			for _, t := range roundTasksMemo.Get() {
				if t.ID == sel {
					return sel
				}
			}
			return ""
		})
		readSelected = selectedInRoundMemo.Get
	}

	openSig := ui.NewSignal(false)
	scrollSt := ui.NewScrollState()
	stopping := map[string]bool{}
	stoppingTick := ui.NewSignal[uint64](0)

	// 因为 ui.Watch 挂载首帧会同步触发一次回调，所以用 first 守卫跳过首帧，避免视图构建期内写 Signal。
	firstHasTasks := true
	ui.Watch(hasTasksMemo.Get, func(has, _ bool) {
		if firstHasTasks {
			firstHasTasks = false
			return
		}
		if !has && openSig.Peek() {
			openSig.Set(false)
		}
	})

	tickSig := mountTaskCapsuleTicker(c, hasRunningMemo.Get)
	onAction := func(actionID string) {
		if a.host.OnOpenTask == nil {
			return
		}
		targetID := pickTaskCapsuleActionTarget(ui.Untrack(roundTasksMemo.Get), actionID)
		openSig.Set(false)
		if targetID != "" {
			a.host.OnOpenTask(sid, targetID)
		}
	}

	ui.Show(hasTasksMemo, func() {
		if obs := testTaskCapsuleObserver; obs != nil {
			obs("mount", groupKey)
		}
		agentstatus.StatusIsland(agentstatus.Options{
			Key:         islandKey,
			Open:        openSig,
			ScrollState: scrollSt,
			Labels: func() agentstatus.Labels {
				return buildTaskCapsuleLabels(locales.In(c.Locale()))
			},
			Snapshot: func() agentstatus.Snapshot {
				tasks := roundTasksMemo.Get()
				if hasRunningMemo.Get() {
					_ = tickSig.Get()
				}
				selID := readSelected()
				_ = stoppingTick.Get()
				if obs := testTaskCapsuleObserver; obs != nil {
					obs("snapshot", groupKey)
				}
				return buildTaskCapsuleSnapshot(locales.In(c.Locale()), tasks, selID, stopping, a.host.OnStopTask != nil, c.Now())
			},
			Callbacks: agentstatus.Callbacks{
				OnSelectAgent: func(tid string) {
					openSig.Set(false)
					if a.host.OnOpenTask != nil {
						a.host.OnOpenTask(sid, tid)
					}
				},
				OnStopAgent: func(tid string) {
					if a.host.OnStopTask == nil {
						return
					}
					stopping[tid] = true
					stoppingTick.Set(stoppingTick.Peek() + 1)
					a.host.OnStopTask(sid, tid)
				},
				OnQuickAction:  onAction,
				OnFooterAction: onAction,
			},
		})
	})
}

func buildTaskCapsuleLabels(m locales.Messages) agentstatus.Labels {
	return agentstatus.Labels{
		HeaderTitle:  m.AgentStatusHeaderTitle(),
		ExpandTip:    m.AgentStatusExpandTip(),
		CollapseTip:  m.AgentStatusCollapseTip(),
		StopTip:      m.CommonStop(),
		InspectTip:   m.AgentStatusInspectTip(),
		RunningLabel: m.NotifyStatusRunning(),
	}
}

func buildTaskCapsuleSnapshot(
	m locales.Messages,
	tasks []TaskCapsuleItem,
	selectedID string,
	stopping map[string]bool,
	canInvokeStop bool,
	now time.Time,
) agentstatus.Snapshot {
	if len(tasks) == 0 {
		return agentstatus.Snapshot{}
	}
	var running, queued, done, failed, stopped, waitingCnt int
	var leadRun, leadWait, leadFail TaskCapsuleItem
	items := make([]agentstatus.AgentItem, 0, len(tasks))

	for _, t := range tasks {
		waiting := t.State.IsActive() && t.WaitingApproval
		act := strings.TrimSpace(t.CurrentActivity)
		title := taskCapsuleDisplayTitle(t, m)
		switch t.State {
		case TaskCapsuleRunning:
			if running == 0 {
				leadRun = t
			}
			running++
		case TaskCapsuleQueued:
			queued++
		case TaskCapsuleDone:
			done++
		case TaskCapsuleFailed:
			if failed == 0 {
				leadFail = t
			}
			failed++
		default:
			stopped++
		}
		if waiting {
			if waitingCnt == 0 {
				leadWait = t
			}
			waitingCnt++
		}

		badge := taskCapsuleStatusBadge(t, waiting, m)
		elapsed, callsText := "", ""
		if t.State != TaskCapsuleQueued {
			elapsed = formatTaskCapsuleElapsed(computeTaskCapsuleElapsed(t, now))
			if t.ToolCallCount > 0 {
				callsText = m.WindowToolCallsSummary(t.ToolCallCount)
			}
		}
		rowAct := cmp.Or(act, badge)
		if act == "" && t.State == TaskCapsuleFailed && strings.TrimSpace(t.Error) != "" {
			rowAct = strings.TrimSpace(t.Error)
		} else if act == "" && (t.State == TaskCapsuleDone || t.State == TaskCapsuleStopped) && callsText != "" {
			rowAct = badge + " · " + callsText
		}

		st := taskCapsuleIslandState(t.State, waiting)
		av := taskCapsuleAvatar(t)
		canStop := canInvokeStop && t.State.IsActive() && (t.CanStop || (!t.IsProviderNative() && strings.TrimSpace(t.ChildSessionID) != ""))
		isStopping := t.State.IsActive() && stopping[t.ID]

		items = append(items, agentstatus.AgentItem{
			ID:           t.ID,
			Title:        title,
			Role:         strings.TrimSpace(t.Agent),
			Variant:      string(display.MascotVariantForAvatar(av)),
			Avatar:       av,
			MascotState:  taskCapsuleMascotState(t, waiting, act),
			State:        st,
			Activity:     rowAct,
			ActivityKind: agentstatus.InferActivityKind(st, act),
			StatusBadge:  badge,
			Elapsed:      elapsed,
			CallsText:    callsText,
			CanStop:      canStop,
			Stopping:     isStopping,
			Selected:     selectedID != "" && selectedID == t.ID,
			NeedsInput:   waiting,
		})
	}

	aggState, headline, activity := summarizeTaskCapsuleHeadline(
		m, tasks, running, queued, done, failed, stopped, waitingCnt, leadRun, leadWait, leadFail,
	)
	aggElapsed, prog := computeTaskGroupStats(tasks, running, queued, done, failed, stopped, now)
	var quickAct *agentstatus.QuickAction
	footerText := m.AgentStatusFooterHint()
	footerAct := &agentstatus.QuickAction{
		ID:    "open",
		Label: m.AgentStatusActionOpenPanel(),
		Icon:  icons.SquareArrowOutUpRight,
		Tone:  agentstatus.QuickToneNeutral,
	}
	if waitingCnt > 0 {
		quickAct = &agentstatus.QuickAction{
			ID:      "approve",
			Label:   m.AgentStatusActionApprove(),
			Tooltip: m.AgentStatusNeedsApproval(waitingCnt),
			Icon:    icons.ShieldAlert,
			Tone:    agentstatus.QuickToneAccent,
		}
		footerAct = quickAct
		footerText = m.AgentStatusNeedsApproval(waitingCnt)
	}
	return agentstatus.Snapshot{
		State:         aggState,
		Headline:      headline,
		Activity:      activity,
		Elapsed:       aggElapsed,
		Progress:      prog,
		HeaderSummary: buildTaskCapsuleHeaderSummary(m, len(tasks), running, queued, done, failed),
		FooterText:    footerText,
		QuickAction:   quickAct,
		FooterAction:  footerAct,
		Items:         items,
	}
}

func summarizeTaskCapsuleHeadline(
	m locales.Messages,
	tasks []TaskCapsuleItem,
	running, queued, done, failed, stopped, waitingCnt int,
	leadRun, leadWait, leadFail TaskCapsuleItem,
) (agentstatus.State, string, string) {
	switch {
	case waitingCnt > 0:
		return agentstatus.StateNeedsInput, m.AgentStatusNeedsApproval(waitingCnt), strings.TrimSpace(leadWait.CurrentActivity)
	case running > 0:
		if running == 1 && len(tasks) == 1 {
			return agentstatus.StateWorking, taskCapsuleDisplayTitle(leadRun, m), strings.TrimSpace(leadRun.CurrentActivity)
		}
		act := strings.TrimSpace(leadRun.CurrentActivity)
		if act == "" && queued > 0 {
			act = m.AgentStatusSummaryQueued(queued)
		}
		return agentstatus.StateWorking, m.AgentStatusWorkingMany(running), act
	case queued > 0:
		return agentstatus.StatePaused, m.AgentStatusPausedMany(queued), ""
	case failed > 0:
		headline := m.AgentStatusFailedOne()
		if failed > 1 {
			headline = m.AgentStatusFailedMany(failed)
		}
		return agentstatus.StateFailed, headline, strings.TrimSpace(leadFail.Description)
	case done == 0 && stopped > 0:
		return agentstatus.StatePaused, m.AgentStatusStoppedMany(stopped), ""
	case len(tasks) == 1:
		return agentstatus.StateDone, m.AgentStatusDoneOne(), taskCapsuleDisplayTitle(tasks[0], m)
	default:
		return agentstatus.StateDone, m.AgentStatusDoneMany(len(tasks)), ""
	}
}

func buildTaskCapsuleHeaderSummary(m locales.Messages, total, running, queued, done, failed int) string {
	parts := []string{m.AgentStatusSummaryTotal(total)}
	if running > 0 {
		parts = append(parts, m.AgentStatusSummaryRunning(running))
	}
	if queued > 0 {
		parts = append(parts, m.AgentStatusSummaryQueued(queued))
	}
	if done > 0 {
		parts = append(parts, m.AgentStatusSummaryDone(done))
	}
	if failed > 0 {
		parts = append(parts, m.AgentStatusSummaryFailed(failed))
	}
	return strings.Join(parts, " · ")
}

func taskCapsuleDisplayTitle(t TaskCapsuleItem, m locales.Messages) string {
	return cmp.Or(strings.TrimSpace(t.Description), strings.TrimSpace(t.Agent), m.DiagSubagent())
}

func taskCapsuleStatusBadge(t TaskCapsuleItem, waiting bool, m locales.Messages) string {
	if waiting {
		return m.ApprovalWaitingTag()
	}
	if t.Reconnecting && t.State.IsActive() {
		return m.ExtStateReconnecting()
	}
	switch t.State {
	case TaskCapsuleQueued:
		return m.PlanNodeStatePending()
	case TaskCapsuleRunning:
		return m.NotifyStatusRunning()
	case TaskCapsuleDone:
		return m.NotifyStatusDone()
	case TaskCapsuleFailed:
		return m.NotifyStatusFailed()
	default:
		return m.ToolStatusStopped()
	}
}

func taskCapsuleIslandState(st TaskCapsuleState, waiting bool) agentstatus.State {
	if waiting {
		return agentstatus.StateNeedsInput
	}
	switch st {
	case TaskCapsuleRunning:
		return agentstatus.StateWorking
	case TaskCapsuleDone:
		return agentstatus.StateDone
	case TaskCapsuleFailed:
		return agentstatus.StateFailed
	default:
		return agentstatus.StatePaused
	}
}

func taskCapsuleMascotState(t TaskCapsuleItem, waiting bool, activity string) mascot.State {
	if waiting {
		return mascot.StateListening
	}
	switch t.State {
	case TaskCapsuleRunning:
		if strings.TrimSpace(activity) != "" {
			return mascot.StateWriting
		}
		return mascot.StateThinking
	case TaskCapsuleDone:
		return mascot.StateDone
	case TaskCapsuleFailed:
		return mascot.StateError
	case TaskCapsuleStopped:
		return mascot.StateStopped
	default:
		return mascot.StateIdle
	}
}

func taskCapsuleAvatar(t TaskCapsuleItem) display.Avatar {
	if t.Avatar != (display.Avatar{}) {
		return t.Avatar
	}
	seed := cmp.Or(strings.TrimSpace(t.Agent), strings.TrimSpace(t.ID), "subagent")
	return display.HashedAvatar(seed, nil)
}

func pickTaskCapsuleActionTarget(tasks []TaskCapsuleItem, actionID string) string {
	if len(tasks) == 0 {
		return ""
	}
	if actionID == "approve" {
		for _, t := range tasks {
			if t.State.IsActive() && t.WaitingApproval {
				return t.ID
			}
		}
	}
	for _, t := range tasks {
		if t.State.IsActive() {
			return t.ID
		}
	}
	for _, t := range tasks {
		if t.State == TaskCapsuleFailed {
			return t.ID
		}
	}
	return tasks[0].ID
}
