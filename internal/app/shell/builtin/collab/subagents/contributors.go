// contributors.go 实现 plume.subagents 的 MentionContributor（@<agent>）、EnvironmentSectionContributor（place=output, order=20）
// 与 CommandContributor（⌥⌘U + Cmd+K），以及子任务实时活跃状态、窗格隔离锚点与 0→>0 自动展开状态机。
package subagents

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/environment"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/commands"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/collab/subagents"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/primitive"
	agentstatus "plume/internal/ui/molecules/agentplan/status"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// MentionVersion 返回子智能体定义库版本号，确保形象或角色增删改后 @ 提及补全缓存即时刷新。
func (p *Plugin) MentionVersion() uint64 {
	if !p.enabled.Load() {
		return 0
	}
	return p.Registry().Definitions().DefinitionVersion()
}

// MentionItems 向输入框 @ 提及自动补全贡献所有启用中的子智能体角色（@general / @explore / @review 等）。
func (p *Plugin) MentionItems(req stateplugins.MentionQuery, m locales.Messages) []stateplugins.MentionItem {
	if !p.enabled.Load() {
		return nil
	}
	msg, roles, q := bundleFor(m), p.Registry().EnabledRolesFor(req.CWD), strings.ToLower(strings.TrimSpace(req.Query))
	avatars := p.avatarMapFor(req.CWD)
	out := make([]stateplugins.MentionItem, 0, len(roles))
	for i, role := range roles {
		desc := msg.roleDesc(role)
		if q != "" && !strings.Contains(strings.ToLower(role.Name), q) && !strings.Contains(strings.ToLower(role.Label), q) && !strings.Contains(strings.ToLower(desc), q) {
			continue
		}
		av := avatarFor(avatars, role.Name)
		out = append(out, stateplugins.MentionItem{
			ID:           "subagent-" + role.Name,
			InsertText:   "@" + role.Name + " ",
			Title:        "@" + role.Name,
			Subtitle:     desc,
			Category:     msg.MentionCategory,
			Icon:         roleIcon(role.Name),
			AvatarKey:    display.FormatAvatar(av),
			RenderAvatar: func(size float32) { display.AgentAvatar(av, size, display.AvatarMoodIdle) },
			Priority:     10 + i,
		})
	}
	return out
}

// EnvironmentSections 在顶层会话环境卡片的 output 区贡献 order=20 的子智能体分区（对齐 Electron SubagentsEnvironmentSection）。
func (p *Plugin) EnvironmentSections(req stateplugins.EnvironmentSectionReq, m locales.Messages) []environment.SectionSnapshot {
	if !p.enabled.Load() || req.IsChild || strings.TrimSpace(req.SessionID) == "" {
		return nil
	}
	tasks := p.Registry().Store().ListTasks(req.SessionID)
	msg := bundleFor(m)
	running, queued := 0, 0
	for _, t := range tasks {
		if t.State == domain.TaskRunning {
			running++
		} else if t.State == domain.TaskQueued {
			queued++
		}
	}
	avatars, sid, tasksSnap := p.avatarMapFor(req.CWD), req.SessionID, orderRosterTasks(tasks)
	return []environment.SectionSnapshot{{
		ID: environment.SectionID(domain.PanelKind), Place: environment.PlaceOutput, Order: 20,
		Label: msg.EnvSectionTitle, ShowCount: false, ItemCount: len(tasksSnap),
		HasContent: len(tasksSnap) > 0, Running: running > 0 || queued > 0, Attention: msg.envAttention(running, queued),
		Render: func() { p.renderEnvironmentSection(m, sid, tasksSnap, avatars, running > 0) },
	}}
}

type envRowSnap struct {
	agent, desc, rightText       string
	state                        domain.TaskState
	waiting, canStop, isStopping bool
}

func (p *Plugin) renderEnvironmentSection(
	m locales.Messages, sid string,
	tasksSnap []domain.TaskRecord, avatars map[string]display.Avatar, anyRunning bool,
) {
	r, readMsg := theme.Reader(), readBundleForUI(currentUIContext(), m)
	revSig := p.mountUISignal()
	tickSig := ui.NewSignal[uint64](0)
	if anyRunning {
		tickSig = mountDynamicSecondTicker(nil)
	}
	ui.Column().Key("env-subagents-"+sid).Style(s.Width(s.Fill), s.Gap(theme.Space2)).Children(func() {
		ui.For(tasksSnap, func(t domain.TaskRecord) string { return t.ID }, func(item domain.TaskRecord) {
			tid := item.ID
			snapMemo := ui.NewMemo(func() envRowSnap {
				_, _ = revSig.Get(), tickSig.Get()
				t := item
				if cur, ok := p.Registry().Store().GetTask(tid); ok {
					t = cur
				}
				msg, waiting := readMsg(), p.hasPendingApproval(t.SessionID)
				rightText := chooseStr(waiting, msg.StatusWaitingApproval, msg.statusLabel(t.State))
				if t.State == domain.TaskRunning {
					if clock := msg.formatClockElapsed(p.taskMetrics(t, uiNow()).Elapsed); clock != "" {
						rightText += " · " + clock
					}
				}
				canStop := t.State.IsActive() && !t.IsProviderNative()
				if !canStop {
					delete(p.ui.stoppingTasks, tid)
				}
				desc := chooseStr(strings.TrimSpace(t.Description) != "", strings.TrimSpace(t.Description), msg.DefaultTaskTitle)
				return envRowSnap{
					agent:      t.Agent,
					desc:       desc,
					rightText:  rightText,
					state:      t.State,
					waiting:    waiting,
					canStop:    canStop,
					isStopping: p.ui.stoppingTasks[tid],
				}
			})
			ui.Row().Key("env-subagent-wrap-"+tid).Style(s.Width(s.Fill), s.Height(theme.HeightMD), s.Align(s.Center), s.Gap(theme.Space4)).Children(func() {
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key: "env-subagent-row-" + tid,
					Label: func() string {
						sn := snapMemo.Get()
						return "@" + sn.agent + " " + sn.desc
					},
					Tooltip: func() string {
						return "@" + snapMemo.Get().agent
					},
					Tone:    primitive.ToneGhost,
					Radius:  primitive.RadiusSM,
					Padding: s.Padding(0, theme.Space6),
					Align:   s.Center,
					ExtraStyle: []s.Attr{
						s.Grow(1),
						s.MinWidth(0),
						s.Height(s.Fill),
					},
					OnClick: func() { p.OpenPanelForTask(sid, tid) },
					Children: func(_ primitive.InteractiveState) {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
							avatarKeyFn := func() string {
								sn := snapMemo.Get()
								return fmt.Sprintf("%s|%s|%v", sn.agent, sn.state, sn.waiting)
							}
							ui.DynamicOn(avatarKeyFn, func(string) {
								sn := snapMemo.Peek()
								display.AgentAvatar(p.taskAvatar(sid, tid, sn.agent, avatars), 16, taskAvatarMood(sn.state, sn.waiting))
							})
							ui.Text(func() string { return snapMemo.Get().desc }).Style(s.FontSize(theme.FontLabel), s.TextColor(palInk(r)), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
							ui.Text(func() string { return snapMemo.Get().rightText }).Style(
								s.FontSize(theme.FontMicro), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true),
								s.TextColor(func() s.Color {
									cur, sn := r.Get(), snapMemo.Get()
									return chooseColor(sn.waiting, cur.Accent, chooseColor(sn.state == domain.TaskFailed, cur.Danger, cur.InkFaint))
								}),
							)
						})
					},
				})

				ui.Show(func() bool { return snapMemo.Get().canStop }, func() {
					stoppingFn := func() bool { return snapMemo.Get().isStopping }
					primitive.ClickableBox(primitive.ClickableBoxSpec{
						Key:        "env-subagent-stop-" + tid,
						Label:      func() string { return readMsg().StopBtn },
						Tooltip:    func() string { return readMsg().StopTaskTip },
						Tone:       primitive.ToneBare,
						Radius:     primitive.RadiusSM,
						Height:     theme.HeightXS,
						Padding:    s.Padding(0, theme.Space6),
						Align:      s.Center,
						ShrinkZero: true,
						Disabled:   stoppingFn,
						ExtraStyle: []s.Attr{
							theme.StyleOf(r, func(cur theme.Palette) s.Attr {
								if stoppingFn() {
									return s.Attr{}
								}
								return s.Hover(s.Background(cur.Danger.Alpha(0.10)))
							}),
							theme.HoverOf(r),
							s.Disabled(s.Opacity(0.42)),
						},
						OnClick: func() {
							p.ui.stoppingTasks[tid] = true
							_, _ = p.Registry().StopTask("", tid)
							p.bumpUI(kit.DomainPanel, kit.DomainPlugins)
						},
						Children: func(_ primitive.InteractiveState) {
							ui.Text(func() string { return readMsg().StopBtn }).Style(
								s.FontSize(theme.FontLabel), s.SingleLine(true),
								theme.StyleOf(r, func(cur theme.Palette) s.Attr {
									if stoppingFn() {
										return s.TextColor(cur.InkFaint)
									}
									return s.Of(s.TextColor(cur.InkFaint), s.GroupHover(s.TextColor(cur.Danger)))
								}),
							)
						},
					})
				})
			})
		})
	})
}

// CmdKEntries 向 Cmd+K 快速命令面板注册开关子 Agent 面板与停止全部运行中子任务动作。
func (p *Plugin) CmdKEntries(sessionID string, m locales.Messages) []stateplugins.PluginCmdKEntry {
	if !p.enabled.Load() || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	msg := bundleFor(m)
	entries := []stateplugins.PluginCmdKEntry{{
		ID: "subagents-toggle-panel", Group: m.CmdKGroupAction(),
		Title: msg.CmdOpenPanel, Subtitle: panelShortcutHint(),
		Keywords: []string{"subagents", "agents", "panel", "子 Agent", "子智能体", "面板"},
		Icon:     icons.Bot, Run: func() { p.TogglePanel() },
	}}
	if cnt, _ := p.Registry().PendingSummary(sessionID); cnt > 0 {
		sid := sessionID
		entries = append(entries, stateplugins.PluginCmdKEntry{
			ID: "subagents-stop-all", Group: m.CmdKGroupAction(),
			Title: msg.CmdStopAll, Subtitle: fmt.Sprintf("%d", cnt),
			Keywords: []string{"subagents", "stop", "cancel", "停止", "子 Agent"},
			Icon:     icons.CircleStop, Run: func() { p.Registry().OnParentStopped(sid) },
		})
	}
	return entries
}

// SlashCommands 子智能体使用 @<agent> 提及与 ⌥⌘U 面板，不注册额外斜杠命令。
func (p *Plugin) SlashCommands(_ locales.Messages) []commands.Entry { return nil }

// HandleGlobalShortcut 挂载 ⌥⌘U（Windows/Linux 为 Ctrl+Alt+U）声明式全局快捷键，返回 false 以便后续插件继续挂载。
func (p *Plugin) HandleGlobalShortcut(activeSessionID string) bool {
	if !p.enabled.Load() || currentUIContext() == nil {
		return false
	}
	fallbackSID := strings.TrimSpace(activeSessionID)
	ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyU, func() {
		if !p.enabled.Load() {
			return
		}
		cur := ""
		if p.app != nil {
			cur = strings.TrimSpace(p.app.ActiveSessionID())
		}
		if cur == "" {
			cur = fallbackSID
		}
		if cur == "" && (p.app == nil || p.app.FindPanelTabByKind(domain.PanelKind) == nil) {
			return
		}
		p.TogglePanel()
	})
	return false
}

// PanelTabMeta 按标签页归属的子智能体任务返回自动生成的区分标题、悬停详情与该任务的等待审批圆点。
func (p *Plugin) PanelTabMeta(tabID int, kind string, m locales.Messages) (stateplugins.PanelTabMeta, bool) {
	if !p.enabled.Load() || kind != domain.PanelKind {
		return stateplugins.PanelTabMeta{}, false
	}
	msg := bundleFor(m)
	parentID := p.resolveSessionForPanelTab(tabID)
	tasks := p.listTasksForSession(parentID)
	if task, ok := p.resolveTaskForPanelTab(tabID, parentID, tasks); ok {
		title := formatTaskTabTitle(task, tasks, msg)
		waiting, detail := false, ""
		if task.State.IsActive() {
			waiting, detail = p.pendingApprovalDetail(task.SessionID)
		}
		return stateplugins.PanelTabMeta{
			Title:   title,
			Tooltip: formatTaskTabTooltip(task, title, waiting, detail, msg),
			Unread:  waiting,
		}, true
	}
	return stateplugins.PanelTabMeta{
		Title:  msg.PanelTitle,
		Unread: p.waitingApprovalSummary(parentID, msg) != "",
	}, true
}

func (p *Plugin) pendingApprovalDetail(sessionID string) (bool, string) {
	sid := strings.TrimSpace(sessionID)
	if p.app == nil || sid == "" {
		return false, ""
	}
	for _, pa := range p.app.AgentRuntime.Approvals {
		if pa != nil && pa.Req.SessionID == sid {
			return true, chooseStr(strings.TrimSpace(pa.Req.Title) != "", strings.TrimSpace(pa.Req.Title), strings.TrimSpace(pa.Req.ToolName))
		}
	}
	return p.hasPendingApproval(sid), ""
}

func (p *Plugin) waitingApprovalSummary(parentID string, msg msgBundle) string {
	reg := p.Registry()
	if reg == nil || strings.TrimSpace(parentID) == "" {
		return ""
	}
	var items []string
	for _, t := range reg.Store().ListTasks(parentID) {
		if !t.State.IsActive() {
			continue
		}
		if waiting, detail := p.pendingApprovalDetail(t.SessionID); waiting {
			items = append(items, "@"+t.Agent+chooseStr(detail != "", " ("+detail+")", ""))
		}
	}
	if len(items) == 0 {
		return ""
	}
	return msg.StatusWaitingApproval + ": " + strings.Join(items, ", ")
}

// liveTaskActivity 提取子会话当前正在执行的工具摘要、待审批或重连提示（供 AgentsBar 与 Header 实时展示）。
func (p *Plugin) liveTaskActivity(t domain.TaskRecord, msg msgBundle) string {
	if t.IsProviderNative() {
		return strings.TrimSpace(t.CurrentActivity)
	}
	if p.app == nil || t.SessionID == "" {
		return ""
	}
	if waiting, detail := p.pendingApprovalDetail(t.SessionID); waiting {
		return chooseStr(detail != "", msg.StatusWaitingApproval+" · "+detail, msg.StatusWaitingApproval)
	}
	v := p.app.Views[t.SessionID]
	if v == nil {
		return ""
	}
	for i := len(v.Messages) - 1; i >= 0; i-- {
		m := v.Messages[i]
		if m == nil {
			continue
		}
		if m.Retry != nil {
			return msg.ReconnectingLabel
		}
		for j := len(m.ToolCalls) - 1; j >= 0; j-- {
			if tc := m.ToolCalls[j]; tc != nil && !tc.Done {
				desc := strings.TrimSpace(tc.EnsureParsedArgs().Description)
				return chooseStr(desc != "", desc, chooseStr(strings.TrimSpace(tc.Summary) != "", strings.TrimSpace(tc.Summary), tc.Name))
			}
		}
	}
	return ""
}

// taskMetrics 聚合单个子任务的耗时、工具调用数、重连态与未完成回报标记。
func (p *Plugin) taskMetrics(t domain.TaskRecord, now time.Time) domain.TaskMetrics {
	toolCalls, reconnecting, reconnectNote := 0, false, ""
	if t.IsProviderNative() {
		toolCalls = t.ToolCallCount
	} else if p.app != nil && t.SessionID != "" {
		if v := p.app.Views[t.SessionID]; v != nil {
			for _, msg := range v.Messages {
				if msg == nil {
					continue
				}
				toolCalls += len(msg.ToolCalls)
				if msg.Retry != nil {
					reconnecting = true
					if msg.Retry.Attempt > 0 {
						reconnectNote = fmt.Sprintf("重试 #%d", msg.Retry.Attempt)
					}
				}
			}
		}
	}
	if now.IsZero() {
		now = time.Now()
	}
	return domain.ComputeTaskMetrics(t, now, toolCalls, reconnecting, reconnectNote)
}

type panelUIState struct {
	islandOpen                    map[string]bool
	islandOpenSigs                map[string]*ui.Signal[bool]
	islandScrolls                 map[string]*ui.ScrollState
	briefExpanded, wayBackDrafted map[string]bool
	stoppingTasks, observedParent map[string]bool
	copiedUntil                   map[string]time.Time
	lastActiveCount               map[string]int
	emptyScrolls                  map[string]*ui.ScrollState
	avatarCacheCWD                string
	avatarCacheVer                uint64
	avatarCacheAt                 time.Time
	avatarCache                   map[string]display.Avatar
}

func newPanelUIState() *panelUIState {
	return &panelUIState{
		islandOpen: map[string]bool{}, islandOpenSigs: map[string]*ui.Signal[bool]{}, islandScrolls: map[string]*ui.ScrollState{},
		briefExpanded: map[string]bool{}, wayBackDrafted: map[string]bool{}, stoppingTasks: map[string]bool{}, copiedUntil: map[string]time.Time{},
		observedParent: map[string]bool{}, lastActiveCount: map[string]int{}, emptyScrolls: map[string]*ui.ScrollState{},
	}
}

// observeSessionBaseline 在首次询问某会话是否存在尾部状态胶囊时无副作用记下活跃基线，不触发 UI 信号写。
func (p *Plugin) observeSessionBaseline(parentID string, tasks []domain.TaskRecord) {
	if p == nil || p.ui == nil || parentID == "" || p.ui.observedParent[parentID] {
		return
	}
	active := 0
	for _, t := range tasks {
		if t.State.IsActive() {
			active++
		}
	}
	p.ui.observedParent[parentID], p.ui.lastActiveCount[parentID] = true, active
}

// maybeAutoOpenPanel 严格对齐 Electron ui.tsx observed：仅停留在当前会话期间活跃数由 0 → >0 才自动展开一次，
// 首次切入已有活跃子任务的会话绝不抢弹；活跃数归零后允许未来新批次再次自动展开。
func (p *Plugin) maybeAutoOpenPanel(parentID string, active []domain.TaskRecord) {
	if p == nil || p.ui == nil || parentID == "" {
		return
	}
	cur := len(active)
	if !p.ui.observedParent[parentID] {
		p.ui.observedParent[parentID], p.ui.lastActiveCount[parentID] = true, cur
		return
	}
	prev := p.ui.lastActiveCount[parentID]
	p.ui.lastActiveCount[parentID] = cur
	if cur == 0 {
		delete(p.manualClosed, parentID)
		return
	}
	if prev == 0 && cur > 0 && !p.manualClosed[parentID] && p.app != nil && p.app.ActiveSessionID() == parentID {
		p.openPanelForTask(parentID, active[0].ID, true)
	}
}

var islandStateByTask = map[domain.TaskState]agentstatus.State{
	domain.TaskRunning: agentstatus.StateWorking,
	domain.TaskDone:    agentstatus.StateDone,
	domain.TaskFailed:  agentstatus.StateFailed,
}

func taskIslandState(st domain.TaskState, waiting bool) agentstatus.State {
	if waiting {
		return agentstatus.StateNeedsInput
	}
	if mapped, ok := islandStateByTask[st]; ok {
		return mapped
	}
	return agentstatus.StatePaused
}
