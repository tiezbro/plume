// cards.go 实现 plume.subagents 的 ChatCardContributor（单行紧凑 TaskCard 与 24px 无框 FlowRow 投递行）
// 以及 TranscriptStatusContributor（对话流上下文尾部原地单容器 Agent status 状态胶囊与 0→>0 自动展开策略）。
package subagents

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/shell/builtin/collab/subagents/nativeview"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/collab/subagents"
	subnative "plume/internal/plugin/builtin/collab/subagents/native"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/primitive"
	agentstatus "plume/internal/ui/molecules/agentplan/status"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// MatchToolCard 接管 task（含 Plume MCP 别名）与外部引擎原生 subagent，在正文呈现极简无边框单行；stop_subagent 与 yield 走普通工具行。
func (p *Plugin) MatchToolCard(req stateplugins.ToolCardReq) bool {
	return p.enabled.Load() && nativeview.MatchesTaskCardTool(req.ToolName)
}

type toolCardSnap struct {
	mode                        uint8 // 0=hidden, 1=fallback, 2=card
	taskID, sessID, agent, desc string
	state                       domain.TaskState
	hasLive, waiting            bool
}

func (p *Plugin) sampleToolCard(req stateplugins.ToolCardReq) (toolCardSnap, domain.TaskRecord) {
	if !p.enabled.Load() {
		return toolCardSnap{}, domain.TaskRecord{}
	}
	meta, isNative := parseCardMeta(req), nativeview.IsNativeSubagentTool(req.ToolName)
	lookupID := meta.TaskID
	if lookupID == "" && isNative && (req.CallID != "" || meta.NativeID != "") {
		lookupID = subnative.TaskID(req.SessionID, req.CallID, meta.NativeID)
	}
	liveTask, hasLive := p.lookupTaskForCard(req.SessionID, req.CallID, lookupID)
	if hasLive {
		meta.TaskID = liveTask.ID
		meta.SessionID = liveTask.SessionID
		meta.Agent = liveTask.Agent
		meta.Description = liveTask.Description
		meta.State = string(liveTask.State)
	}
	if req.IsError && !hasLive && meta.TaskID == "" && !isNative && req.BuildFallback != nil {
		return toolCardSnap{mode: 1}, domain.TaskRecord{}
	}
	st := domain.TaskState(meta.State)
	if st == "" {
		st = domain.TaskState(chooseStr(req.IsError, string(domain.TaskFailed), chooseStr(req.Pending || !req.Done, string(domain.TaskRunning), string(domain.TaskDone))))
	}
	return toolCardSnap{
		mode: 2, taskID: meta.TaskID, sessID: meta.SessionID,
		agent: chooseStr(meta.Agent != "", meta.Agent, chooseStr(isNative, "subagent", "general")),
		desc:  chooseStr(meta.Description != "", meta.Description, strings.TrimSpace(req.Summary)),
		state: st, hasLive: hasLive, waiting: meta.SessionID != "" && p.hasPendingApproval(meta.SessionID),
	}, liveTask
}

// BuildToolCard 在对话流正文渲染极简无边框轻量单行：[小精灵 Logo] 智能体名字 · 做了啥（0 边框、0 卡片底盒、0 冗余状态挤压、点击直达右侧详情）。
func (p *Plugin) BuildToolCard(m locales.Messages, req stateplugins.ToolCardReq) {
	if !p.enabled.Load() {
		return
	}
	r, readMsg, revSig := theme.Reader(), readBundleForUI(currentUIContext(), m), p.mountUISignal()
	snapMemo := watchMemo(revSig, func() toolCardSnap {
		sn, _ := p.sampleToolCard(req)
		return sn
	})
	ui.DynamicOn(func() uint8 { return snapMemo.Get().mode }, func(mode uint8) {
		if mode == 1 && req.BuildFallback != nil {
			req.BuildFallback()
		} else if mode == 2 {
			p.buildToolCardContent(r, readMsg, req, snapMemo)
		}
	})
}

func (p *Plugin) buildToolCardContent(r ui.Reader[theme.Palette], readMsg func() msgBundle, req stateplugins.ToolCardReq, snapMemo *ui.Memo[toolCardSnap]) {
	cardKey := "subagents-toolcard-" + strings.TrimSpace(req.PaneID) + "-" + chooseStr(req.CallID != "", req.CallID, snapMemo.Peek().taskID)
	cardHover := ui.NewSignal(false)
	labelFn := func() string {
		sn := snapMemo.Get()
		return sn.agent + " · " + chooseStr(sn.desc != "", sn.desc, readMsg().DefaultTaskTitle)
	}
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:     cardKey,
		Label:   labelFn,
		Tooltip: func() string { return readMsg().OpenPanelTip },
		Tone:    primitive.ToneBare,
		Radius:  primitive.RadiusSM,
		Height:  24,
		Padding: s.Padding(0, theme.Space4, 0, 0),
		Align:   s.Center,
		ExtraStyle: []s.Attr{
			s.AlignSelf(s.Start),
			s.MaxWidth(s.Percent(100)),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Hover(s.Background(cur.CardHover.Alpha(0.6)))
			}),
			theme.HoverOf(r),
		},
		OnHover: cardHover.Set,
		OnClick: func() {
			p.OpenPanelForTask(req.SessionID, snapMemo.Peek().taskID)
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.MaxWidth(s.Percent(100))).Children(func() {
				avatarKeyFn := func() string {
					sn := snapMemo.Get()
					return sn.taskID + "|" + sn.agent
				}
				ui.DynamicOn(avatarKeyFn, func(string) {
					sn := snapMemo.Peek()
					av := p.taskAvatar(req.SessionID, sn.taskID, sn.agent, p.avatarMapFor(p.sessionCWD(req.SessionID)))
					display.AgentAvatarAnimated(
						cardKey+"-av", av, 16,
						func() display.AvatarMood {
							cur := snapMemo.Get()
							return taskAvatarMood(cur.state, cur.waiting)
						},
						cardHover,
					)
				})
				ui.Text(func() string { return snapMemo.Get().agent }).Style(
					s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.SingleLine(true), s.NoShrink(true),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(s.TextColor(cur.InkMuted), s.GroupHover(s.TextColor(cur.Ink)))
					}),
				)
				ui.Box().Style(
					s.Width(2), s.Height(2), s.Radius(1), s.NoShrink(true),
					s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint.Alpha(0.55) })),
				)
				ui.Text(func() string {
					sn := snapMemo.Get()
					return chooseStr(sn.desc != "", sn.desc, readMsg().DefaultTaskTitle)
				}).Style(
					s.FontSize(theme.FontCaption), s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
					s.TextColor(func() s.Color {
						cur, sn := r.Get(), snapMemo.Get()
						return chooseColor(sn.state == domain.TaskFailed, cur.Danger, cur.Ink)
					}),
				)
			})
		},
	})
}

// MatchDeliveryRow 声明接管来自 plume.subagents 的后台回报投递行渲染。
func (p *Plugin) MatchDeliveryRow(req stateplugins.DeliveryRowReq) bool {
	kind := strings.ToLower(strings.TrimSpace(req.DeliveryKind))
	return p.enabled.Load() && (kind == domain.PluginID || kind == "subagent" || strings.HasPrefix(kind, "plume.subagents"))
}

// BuildDeliveryRow 渲染对齐 Electron FlowRow 的 24px 无框紧凑送回行（单条 14px 头像或同批 14px 叠堆，左对齐思考/工具行）。
func (p *Plugin) BuildDeliveryRow(m locales.Messages, req stateplugins.DeliveryRowReq) {
	if !p.enabled.Load() {
		return
	}
	r, readMsg, entries := theme.Reader(), readBundleForUI(currentUIContext(), m), p.resolveDeliveryEntries(req)
	if len(entries) == 0 {
		return
	}
	avatars, first, failedCount := p.avatarMapFor(p.sessionCWD(req.SessionID)), entries[0], 0
	for _, e := range entries {
		if _, _, isFail := deliveryEntryMoodAndOutcome(e, msgBundle{}); isFail {
			failedCount++
		}
	}
	tooltipFn := func() string {
		msg, lines := readMsg(), make([]string, 0, len(entries))
		for _, e := range entries {
			_, outcome, _ := deliveryEntryMoodAndOutcome(e, msg)
			lines = append(lines, msg.deliveryTooltipLine(e, outcome))
		}
		return strings.Join(lines, "\n")
	}

	rowKey := fmt.Sprintf("subagents-deliv-%s-%s-%d-%s", strings.TrimSpace(req.PaneID), req.SessionID, req.MessageSeq, first.TaskID)
	flowDot := func() {
		ui.Box().Style(s.Width(2), s.Height(2), s.Radius(1), s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint.Alpha(0.45) })), s.NoShrink(true))
	}
	labelAttr := []s.Attr{s.FontSize(theme.FontCaption), s.SingleLine(true), s.NoShrink(true), theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		return s.Of(s.TextColor(cur.InkMuted), s.GroupHover(s.TextColor(cur.Ink)))
	})}
	failAttr := []s.Attr{s.FontSize(theme.FontLabel), s.TextColor(palDanger(r)), s.SingleLine(true), s.NoShrink(true)}
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:     rowKey,
		Label:   tooltipFn,
		Tooltip: tooltipFn,
		Tone:    primitive.ToneBare,
		Radius:  primitive.RadiusSM,
		Height:  24,
		Align:   s.Center,
		ExtraStyle: []s.Attr{
			s.AlignSelf(s.Start),
			s.MaxWidth(s.Percent(100)),
			theme.HoverOf(r),
		},
		OnClick: func() {
			targetID := first.TaskID
			if targetID == "" && first.SessionID != "" {
				if t, ok := p.Registry().Store().FindBySession(first.SessionID); ok {
					targetID = t.ID
				}
			}
			p.OpenPanelForTask(req.SessionID, targetID)
		},
		Children: func(st primitive.InteractiveState) {
			ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.MaxWidth(s.Percent(100))).Children(func() {
				if len(entries) == 1 {
					mood, _, isFail := deliveryEntryMoodAndOutcome(first, msgBundle{})
					display.AgentAvatar(p.taskAvatar(req.SessionID, first.TaskID, first.Agent, avatars), 14, mood)
					ui.Text(func() string { return fmt.Sprintf(readMsg().DeliveryFromOne, first.Agent) }).Style(labelAttr...)
					if first.Description != "" {
						flowDot()
						ui.Text(first.Description).Style(s.FontSize(theme.FontCaption), s.TextColor(palFaint(r)), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
					}
					if isFail {
						outcomeFn := func() string {
							_, out, _ := deliveryEntryMoodAndOutcome(first, readMsg())
							return out
						}
						ui.Text(outcomeFn).Style(failAttr...)
					}
				} else {
					pileItems, names := make([]display.AvatarPileItem, 0, len(entries)), make([]string, 0, len(entries))
					for _, e := range entries {
						mood, _, _ := deliveryEntryMoodAndOutcome(e, msgBundle{})
						pileItems = append(pileItems, display.AvatarPileItem{ID: e.TaskID + ":" + e.Agent, Avatar: p.taskAvatar(req.SessionID, e.TaskID, e.Agent, avatars), Mood: mood})
						names = append(names, "@"+e.Agent)
					}
					display.AvatarPile(display.AvatarPileOptions{
						Key:      rowKey + "-pile",
						Items:    pileItems,
						Size:     14,
						Max:      4,
						Expanded: st.Hovered,
					})
					ui.Text(func() string { return fmt.Sprintf(readMsg().DeliveryFromMany, len(entries)) }).Style(labelAttr...)
					flowDot()
					ui.Text(strings.Join(names, " · ")).Style(s.Font("monospace"), s.FontSize(theme.FontLabel), s.TextColor(palFaint(r)), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
					if failedCount > 0 {
						ui.Text(func() string { return fmt.Sprintf(readMsg().DeliveryFailedMany, failedCount) }).Style(failAttr...)
					}
				}
				ui.Icon(icons.Chevron).Style(s.Width(12), s.Height(12), s.TextColor(palFaint(r)), s.NoShrink(true))
			})
		},
	})
}

func (p *Plugin) transcriptTasks(sessionID string, isChild bool) []domain.TaskRecord {
	if !p.enabled.Load() || isChild || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	tasks := p.Registry().Store().ListTasks(sessionID)
	p.observeSessionBaseline(sessionID, tasks)
	return tasks
}

// HasTranscriptStatus 报告顶层会话是否需要在对话流中挂载子智能体状态行，并无副作用记录首次观测基线。
func (p *Plugin) HasTranscriptStatus(sessionID string, isChild bool) bool {
	return len(p.transcriptTasks(sessionID, isChild)) > 0
}

// TranscriptStatusGroups 按对话回合精确分组子智能体状态胶囊，确保历史回合留在原回合下方且按回合独立计时。
func (p *Plugin) TranscriptStatusGroups(sessionID string, isChild bool, rounds []stateplugins.TranscriptRoundRef) []stateplugins.TranscriptStatusGroup {
	tasks := p.transcriptTasks(sessionID, isChild)
	if len(tasks) == 0 {
		return nil
	}
	wins := make([]nativeview.RoundWindow, len(rounds))
	for i, r := range rounds {
		wins[i] = nativeview.RoundWindow{RoundIdx: r.RoundIdx, ToolCallIDs: r.ToolCallIDs, StartMs: r.StartMs, EndMs: r.EndMs}
	}
	grouped := nativeview.GroupTasksByRound(tasks, wins)
	out := make([]stateplugins.TranscriptStatusGroup, len(grouped))
	for i, g := range grouped {
		out[i] = stateplugins.TranscriptStatusGroup{RoundIdx: g.RoundIdx, GroupKey: g.GroupKey, TaskIDs: g.TaskIDs}
	}
	return out
}

// BuildTranscriptStatus 在主会话对话流对应回合（ItemAgentStatus 独立稳定行）渲染原地单容器 Agent status 状态胶囊。
func (p *Plugin) BuildTranscriptStatus(m locales.Messages, req stateplugins.TranscriptStatusReq) {
	if !p.enabled.Load() || req.IsChild || strings.TrimSpace(req.SessionID) == "" {
		return
	}
	c := currentUIContext()
	readM, readMsg, revSig := kit.ReadLocalesForUI(c, m), readBundleForUI(c, m), p.mountUISignal()
	islandKey := "subagents-status-island-" + strings.TrimSpace(req.PaneID) + "-" + req.SessionID + chooseStr(req.GroupKey != "", "-"+req.GroupKey, "")
	roundScoped := strings.TrimSpace(req.GroupKey) != ""
	openSig, listAll := p.ui.islandOpenSigFor(islandKey), func() []domain.TaskRecord {
		if !p.enabled.Load() {
			return nil
		}
		allowed := req.TaskIDs
		if req.ReadTaskIDs != nil {
			allowed = req.ReadTaskIDs()
		}
		if roundScoped && len(allowed) == 0 {
			return nil
		}
		return orderRosterTasks(nativeview.FilterTasksByIDs(p.Registry().Store().ListTasks(req.SessionID), allowed))
	}
	syncMeta := func(allowAutoOpen bool) {
		all := listAll()
		// 自动展开面板按整会话活跃任务基线判定，避免历史已完成回合(active=0)清空 manualClosed 导致与运行中回合互相触发抢弹。
		sessionTasks := p.Registry().Store().ListTasks(req.SessionID)
		if allowAutoOpen {
			active := slices.DeleteFunc(slices.Clone(sessionTasks), func(t domain.TaskRecord) bool { return !t.State.IsActive() })
			p.maybeAutoOpenPanel(req.SessionID, active)
		} else {
			p.observeSessionBaseline(req.SessionID, sessionTasks)
		}
		if len(all) == 0 && (p.ui.islandOpen[islandKey] || openSig.Peek()) {
			p.ui.setIslandOpen(islandKey, false)
		}
	}
	firstSync := true
	ui.Watch(revSig.Get, func(_, _ uint64) {
		if firstSync {
			firstSync = false
			syncMeta(false)
			return
		}
		syncMeta(true)
	})
	hasTasksMemo := watchMemo(revSig, func() bool { return len(listAll()) > 0 })
	hasRunningMemo := ui.NewMemo(func() bool {
		_ = revSig.Get()
		return slices.ContainsFunc(listAll(), func(t domain.TaskRecord) bool { return t.State == domain.TaskRunning })
	})
	tickSig, onAction := mountDynamicSecondTicker(hasRunningMemo.Get), func(aid string) { p.handleStatusIslandAction(req.SessionID, islandKey, aid, listAll()) }
	ui.Show(hasTasksMemo, func() {
		agentstatus.StatusIsland(agentstatus.Options{
			Key:         islandKey,
			Open:        openSig,
			ScrollState: p.ui.islandScrollFor(islandKey),
			Labels: func() agentstatus.Labels {
				curM, curMsg := readM(), readMsg()
				return agentstatus.Labels{
					HeaderTitle:  curM.AgentStatusHeaderTitle(),
					ExpandTip:    curM.AgentStatusExpandTip(),
					CollapseTip:  curM.AgentStatusCollapseTip(),
					StopTip:      curMsg.StopBtn,
					InspectTip:   curM.AgentStatusInspectTip(),
					RunningLabel: curMsg.StatusRunning,
				}
			},
			Snapshot: func() agentstatus.Snapshot {
				_ = revSig.Get()
				if hasRunningMemo.Get() {
					_ = tickSig.Get()
				}
				if p.app != nil {
					_, _ = p.app.Signals.Watch(kit.DomainPanel), p.app.Signals.Watch(kit.DomainOverlays)
				}
				return p.buildStatusIslandSnapshot(readM(), readMsg(), req, listAll(), uiNow())
			},
			Callbacks: agentstatus.Callbacks{
				OnToggleOpen: func(open bool) { p.ui.setIslandOpen(islandKey, open) },
				OnSelectAgent: func(tid string) {
					p.ui.setIslandOpen(islandKey, false)
					p.OpenPanelForTask(req.SessionID, tid)
				},
				OnStopAgent: func(tid string) {
					p.ui.stoppingTasks[tid] = true
					_, _ = p.Registry().StopTask("", tid)
					p.bumpUI(kit.DomainPanel, kit.DomainPlugins)
				},
				OnQuickAction: onAction, OnFooterAction: onAction,
			},
		})
	})
}

func (p *Plugin) buildStatusIslandSnapshot(
	m locales.Messages,
	msg msgBundle,
	req stateplugins.TranscriptStatusReq,
	tasks []domain.TaskRecord,
	now time.Time,
) agentstatus.Snapshot {
	if len(tasks) == 0 {
		return agentstatus.Snapshot{MaxWidth: req.Width}
	}
	avatars, selectedID := p.avatarMapFor(req.CWD), ""
	if p.app != nil && p.app.Panels.PanelOpen {
		selectedID = p.resolveSelectedTask(req.SessionID, tasks).ID
	}
	var running, queued, done, failed, stopped, waitingCnt int
	var leadRun, leadWait, leadFail domain.TaskRecord
	items := make([]agentstatus.AgentItem, 0, len(tasks))
	for _, t := range tasks {
		waiting := t.State.IsActive() && p.hasPendingApproval(t.SessionID)
		metrics := p.taskMetrics(t, now)
		act := p.liveTaskActivity(t, msg)
		desc := cmp.Or(strings.TrimSpace(t.Description), msg.DefaultTaskTitle)
		switch t.State {
		case domain.TaskRunning:
			if running == 0 {
				leadRun = t
			}
			running++
		case domain.TaskQueued:
			queued++
		case domain.TaskDone:
			done++
		case domain.TaskFailed:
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
		badge := chooseStr(waiting, msg.StatusWaitingApproval,
			chooseStr(metrics.Reconnecting, msg.ReconnectingLabel, msg.statusLabel(t.State)))
		elapsed, callsText := "", ""
		if t.State != domain.TaskQueued {
			elapsed = domain.FormatElapsed(metrics.Elapsed)
			if metrics.ToolCalls > 0 || !t.State.IsActive() {
				callsText = chooseStr(msg.en && metrics.ToolCalls == 1, "1 call", msg.countPhrase(metrics.ToolCalls, "calls", "次调用"))
			}
		}
		rowAct := cmp.Or(act, badge)
		if act == "" && t.State == domain.TaskFailed && strings.TrimSpace(t.Error) != "" {
			rowAct = strings.TrimSpace(t.Error)
		} else if act == "" && (t.State == domain.TaskDone || t.State == domain.TaskStopped) && callsText != "" {
			rowAct = badge + " · " + callsText
		}
		if !t.State.IsActive() {
			delete(p.ui.stoppingTasks, t.ID)
		}
		st, av := taskIslandState(t.State, waiting), p.taskAvatar(req.SessionID, t.ID, t.Agent, avatars)
		items = append(items, agentstatus.AgentItem{
			ID: t.ID, Title: desc, Role: t.Agent, Variant: string(display.MascotVariantForAvatar(av)), Avatar: av,
			MascotState: p.mascotStateForTask(t, waiting, act), State: st, Activity: rowAct, ActivityKind: agentstatus.InferActivityKind(st, act),
			StatusBadge: badge, Elapsed: elapsed, CallsText: callsText, CanStop: t.State.IsActive() && !t.IsProviderNative(),
			Stopping: p.ui.stoppingTasks[t.ID], Selected: selectedID != "" && selectedID == t.ID, NeedsInput: waiting,
		})
	}

	aggState, headline, activity := p.summarizeIslandHeadline(m, msg, islandHeadlineInput{
		tasks:      tasks,
		running:    running,
		queued:     queued,
		done:       done,
		failed:     failed,
		stopped:    stopped,
		waitingCnt: waitingCnt,
		leadRun:    leadRun,
		leadWait:   leadWait,
		leadFail:   leadFail,
	})
	aggElapsed, prog := nativeview.ComputeGroupStats(tasks, running, queued, done, failed, stopped, now)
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
		footerAct, footerText = quickAct, m.AgentStatusNeedsApproval(waitingCnt)
	}
	return agentstatus.Snapshot{
		State: aggState, Headline: headline, Activity: activity, Elapsed: aggElapsed, Progress: prog,
		HeaderSummary: buildIslandHeaderSummary(m, len(tasks), running, queued, done, failed),
		FooterText:    footerText, QuickAction: quickAct, FooterAction: footerAct, Items: items, MaxWidth: req.Width,
	}
}
