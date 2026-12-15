// panel.go 实现 plume.subagents 的 PanelTabContributor（右侧「子 Agent / Subagents」面板，快捷键 ⌥⌘U）：
// 彻底移除顶部筛选下拉菜单，重塑为搭载 #002 AI Mascot 的纯净单智能体详情头（常驻零重建）+
// 内嵌 SteerMode ChildPane 与流内简报/报告尾。
package subagents

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/shell/builtin/childchat"
	"plume/internal/app/shell/builtin/collab/subagents/nativeview"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/collab/subagents"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/mascot"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func panelPaneID(tabID int) string { return fmt.Sprintf("subagents-tab-%d", tabID) }

// PanelSpecs 声明右侧子智能体多标签面板规格（每个打开的子智能体拥有独立标签并以任务标题区分）。
func (p *Plugin) PanelSpecs(m locales.Messages) []stateplugins.PluginPanelSpec {
	if !p.enabled.Load() {
		return nil
	}
	msg := bundleFor(m)
	desc := msg.PanelDesc
	if p.app != nil {
		if waitTip := p.waitingApprovalSummary(p.app.ActiveSessionID(), msg); waitTip != "" {
			desc = waitTip
		}
	}
	return []stateplugins.PluginPanelSpec{{
		Kind: domain.PanelKind, Title: msg.PanelTitle, Description: desc, Icon: icons.Bot,
		ShortcutHint: panelShortcutHint(), TailKey: ui.KeyU, Multiple: true, Order: 30,
		Available: func(ctx stateplugins.PanelAvailabilityContext) bool { return ctx.Session },
	}}
}

// CleanupPanelTab 在关闭单个子智能体标签页时释放对应 ChildPane 与任务绑定；
// 仅当当前会话最后一个子智能体标签也被关闭时，才记录手动关闭抑制态。
func (p *Plugin) CleanupPanelTab(tabID int, kind string) {
	if kind != domain.PanelKind {
		return
	}
	sid := p.resolveSessionForPanelTab(tabID)
	delete(p.panelTabTasks, tabID)
	if p.childPane != nil {
		p.childPane.Release(panelPaneID(tabID))
	}
	if p.app == nil {
		return
	}
	if sid == "" {
		sid = strings.TrimSpace(p.app.ActiveSessionID())
	}
	if sid == "" {
		return
	}
	// 因为宿主先调用 CleanupPanelTab 再从 PanelTabs 移除元素，所以统计剩余标签时须排除当前 tabID。
	hasOther := false
	for _, cur := range p.app.Panels.PanelTabs {
		if cur != nil && cur.Id != tabID && cur.Kind == state.PanelTabKind(domain.PanelKind) {
			hasOther = true
			break
		}
	}
	if !hasOther {
		p.manualClosed[sid] = true
	}
}

// PanelConsumesEscape 子 Agent 面板无模态拦截，交由宿主默认 Escape 路由。
func (p *Plugin) PanelConsumesEscape(_ int, _ string) bool { return false }

type panelBodyKey struct {
	empty                    bool
	selectedID, selectedSess string
	selectedSt               domain.TaskState
}
type taskOutputKey struct {
	promptLen, resultLen, errLen, yieldCount, activityLen int
	state                                                 domain.TaskState
	reported                                              bool
}

func taskOutputKeyFor(t domain.TaskRecord) taskOutputKey {
	return taskOutputKey{len(t.Prompt), len(t.ResultText), len(t.Error), len(t.Yielded) + len(t.YieldWarnings), len(t.ActivityLog) + len(t.CurrentActivity), t.State, t.IsReported()}
}

// BuildPanelBody 渲染右侧子 Agent 显微镜面板：顶部为纯净单智能体 AI Mascot 详情头（无筛选下拉菜单），
// 正文 ChildPane 仅随选中任务或结构状态变化重建，杜绝每秒闪白抖动与无效重挂载。
func (p *Plugin) BuildPanelBody(m locales.Messages, req stateplugins.PanelBodyReq) {
	if !p.enabled.Load() {
		return
	}
	r, readMsg, revSig := theme.Reader(), readBundleForUI(currentUIContext(), m), p.mountUISignal()
	hdrKey := fmt.Sprintf("subagents-hdr-%d-%s", req.TabID, req.SessionID)

	watchRev := func() [3]uint64 {
		var pRev, plRev uint64
		if p.app != nil {
			pRev, plRev = p.app.Signals.Watch(kit.DomainPanel), p.app.Signals.Watch(kit.DomainPlugins)
		}
		return [3]uint64{revSig.Get(), pRev, plRev}
	}
	listTasks := func() []domain.TaskRecord {
		if !p.enabled.Load() || strings.TrimSpace(req.SessionID) == "" {
			return nil
		}
		return p.Registry().Store().ListTasks(req.SessionID)
	}
	hasTasksMemo := ui.NewMemo(func() bool {
		_ = watchRev()
		return len(listTasks()) > 0
	})

	lastSelectedID := ""
	ui.Column().Key(fmt.Sprintf("subagents-panel-%d-%s", req.TabID, req.SessionID)).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Background(palShell(r)), s.Overflow(s.Clip),
	).Children(func() {
		ui.Show(hasTasksMemo, func() {
			p.buildSingleAgentDetailHeader(r, readMsg, req, hdrKey, watchRev, listTasks)
		})
		ui.DynamicOn(func() panelBodyKey {
			_ = watchRev()
			if tasks := listTasks(); len(tasks) > 0 {
				if sel, ok := p.resolveTaskForPanelTab(req.TabID, req.SessionID, tasks); ok {
					return panelBodyKey{selectedID: sel.ID, selectedSess: sel.SessionID, selectedSt: sel.State}
				}
			}
			return panelBodyKey{empty: true}
		}, func(bk panelBodyKey) {
			if p.enabled.Load() {
				p.buildPanelBodyFlow(r, readMsg, req, bk, watchRev, listTasks, lastSelectedID != "" && lastSelectedID != bk.selectedID)
				lastSelectedID = bk.selectedID
			}
		})
	})
}

// buildCenteredEmptyState 在子 Agent 面板正文居中渲染统一规格空态。
func buildCenteredEmptyState(key, title, subtitle string) {
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		feedback.EmptyState(feedback.EmptySpec{
			Key:      key,
			Icon:     icons.Bot,
			Title:    func() string { return title },
			Subtitle: func() string { return subtitle },
		})
	})
}

func (p *Plugin) buildPanelBodyFlow(
	r ui.Reader[theme.Palette], readMsg func() msgBundle, req stateplugins.PanelBodyReq,
	bk panelBodyKey, watchRev func() [3]uint64, listTasks func() []domain.TaskRecord, animateSelection bool,
) {
	msg := ui.Untrack(readMsg)
	if bk.empty {
		noSess := strings.TrimSpace(req.SessionID) == ""
		emptyView := func() {
			buildCenteredEmptyState(
				fmt.Sprintf("subagents-panel-empty-%d", req.TabID),
				chooseStr(noSess, msg.NoSessionTitle, msg.EmptyTitle),
				chooseStr(noSess, "", msg.EmptySubtitle),
			)
		}
		if p.app != nil && p.childPane != nil {
			p.childPane.Build(p.app, childchat.Options{
				PaneID:           panelPaneID(req.TabID),
				Width:            req.PanelW,
				Popout:           req.Popout,
				SteerMode:        true,
				ComposerDisabled: true,
				Placeholder:      msg.SteerPlaceholderEmpty,
				EmptySlot:        emptyView,
			})
			return
		}
		emptyView()
		return
	}
	tasks := listTasks()
	if len(tasks) == 0 {
		return
	}
	selected, ok := p.resolveTaskForPanelTab(req.TabID, req.SessionID, tasks)
	if !ok {
		return
	}
	selID, isNative := selected.ID, selected.IsProviderNative()
	liveSelected := func() domain.TaskRecord {
		if t, ok := p.Registry().Store().GetTask(selID); ok {
			return t
		}
		return selected
	}
	watchOutputKey := func() taskOutputKey {
		_ = watchRev()
		return taskOutputKeyFor(liveSelected())
	}
	steerHint := chooseStr(selected.State == domain.TaskQueued, msg.SteerPlaceholderQueued, msg.SteerPlaceholderFinished)
	placeholder := chooseStr(isNative, nativeview.ComposerPlaceholder(msg.en, selected.Provider),
		chooseStr(selected.State == domain.TaskRunning, msg.SteerPlaceholderRunning, steerHint))
	emptyKey := fmt.Sprintf("subagents-empty-flow-%d-%s", req.TabID, selID)
	emptySlot := func() {
		ui.Column().Key(emptyKey+"-wrap").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			layout.NativeScroll(emptyKey+"-scroll", p.ui.emptyScrollFor(emptyKey), layout.NativeScrollOptions{}, func() {
				ui.DynamicOn(watchOutputKey, func(taskOutputKey) {
					cur := liveSelected()
					metrics := p.taskMetrics(cur, uiNow())
					hasOut := strings.TrimSpace(cur.ResultText) != "" || len(cur.Yielded) > 0 || len(cur.YieldWarnings) > 0 || strings.TrimSpace(cur.Error) != ""
					needWB := !cur.IsProviderNative() && !cur.State.IsActive() && (metrics.Incomplete || cur.State == domain.TaskFailed || cur.State == domain.TaskStopped)
					if strings.TrimSpace(cur.Prompt) == "" && !cur.State.IsActive() && !hasOut && !needWB && !nativeview.HasBodyContent(cur) {
						buildCenteredEmptyState(emptyKey+"-noout", ui.Untrack(readMsg).NoOutputTitle, "")
						return
					}
					ui.Column().Key(emptyKey).Style(s.Width(s.Fill), s.Padding(theme.Space12, theme.Space16), s.Gap(theme.Space10)).Children(func() {
						if strings.TrimSpace(cur.Prompt) != "" {
							p.buildTaskBrief(ui.Untrack(readMsg), fmt.Sprintf("%d-%s-empty", req.TabID, cur.ID), cur.Prompt)
						}
						if isNative {
							nativeview.BuildActivityCard(emptyKey+"-act", cur, ui.Untrack(readMsg).en)
						}
						if hasOut || needWB {
							p.buildTurnReportAndWayBack(r, readMsg, req.TabID, req.SessionID, cur, metrics)
						}
					})
				})
			})
		})
	}

	// 与顶栏 AI Mascot 420ms 融合节奏统一：切换智能体时正文以 140ms 轻柔淡入（ReduceMotion 瞬切），零硬切割裂感。
	reduced := ui.Untrack(p.reducedReader(r))
	flowWrap := ui.Column().Key(fmt.Sprintf("subagents-body-%d-%s", req.TabID, selected.ID)).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
	if animateSelection && !reduced {
		fadeSpec := ui.Animation{Duration: 140 * time.Millisecond, Ease: theme.EasePlumeOut}
		op := ui.NewAnimated(0, fadeSpec)
		op.Animate(1, fadeSpec)
		flowWrap.Style(ui.LiveOpacity(op))
	}
	flowWrap.Children(func() {
		if p.app != nil && p.childPane != nil && (selected.SessionID != "" || isNative) {
			p.childPane.Build(p.app, childchat.Options{
				PaneID: panelPaneID(req.TabID), SessionID: selected.SessionID, Width: req.PanelW, Popout: req.Popout,
				SteerMode: true, ComposerDisabled: selected.State != domain.TaskRunning || isNative, ReadOnlyModelBadge: !isNative, ModelBadgeTip: msg.ModelBadgeTip,
				Placeholder: placeholder, EmptySlot: emptySlot,
				RenderFirstUserMsg: func(prompt string, msgID int, _ float32) bool {
					text := chooseStr(strings.TrimSpace(prompt) != "", strings.TrimSpace(prompt), strings.TrimSpace(liveSelected().Prompt))
					if text == "" {
						return false
					}
					p.buildTaskBrief(ui.Untrack(readMsg), fmt.Sprintf("%d-%s-%d", req.TabID, selID, msgID), text)
					return true
				},
				RenderTurnFooter: func(_ float32) {
					ui.DynamicOn(watchOutputKey, func(taskOutputKey) {
						cur := liveSelected()
						p.buildTurnReportAndWayBack(r, readMsg, req.TabID, req.SessionID, cur, p.taskMetrics(cur, uiNow()))
					})
				},
				FilterReplyText: func(_ int, isLastReply bool, text string) string {
					return chooseStr(isLastReply && domain.ReportMatchesProse(liveSelected(), text), "", text)
				},
			})
			return
		}
		emptySlot()
	})
}

type detailHeaderSnap struct {
	id, agent, desc, badge, statusText, liveAct, colorName string
	state                                                  domain.TaskState
	variant                                                mascot.Variant
	mascotSt                                               mascot.State
	waiting, canStop                                       bool
}

// buildSingleAgentDetailHeader 渲染右侧边栏纯净「单智能体详情头」：
// 26px 高辨识活体 #002 AI Mascot + 角色标题与语义状态徽标 + tnum 耗时/调用数 + 停止钮；
// 彻底移除筛选/切换下拉菜单与多任务叠堆触发器，顶栏常驻局部响应式刷新零整块重建。
func (p *Plugin) buildSingleAgentDetailHeader(
	r ui.Reader[theme.Palette], readMsg func() msgBundle, req stateplugins.PanelBodyReq, hdrKey string,
	watchRev func() [3]uint64, listTasks func() []domain.TaskRecord,
) {
	hdrHover := ui.NewSignal(false)
	runningMemo := ui.NewMemo(func() bool {
		_ = watchRev()
		if tasks := listTasks(); len(tasks) > 0 {
			if sel, ok := p.resolveTaskForPanelTab(req.TabID, req.SessionID, tasks); ok {
				return sel.State == domain.TaskRunning
			}
		}
		return false
	})
	tickSig := mountDynamicSecondTicker(runningMemo.Get)

	snapMemo := ui.NewMemo(func() detailHeaderSnap {
		_ = watchRev()
		if runningMemo.Get() {
			_ = tickSig.Get()
		}
		tasks := listTasks()
		if len(tasks) == 0 {
			return detailHeaderSnap{}
		}
		msg := readMsg()
		sel, ok := p.resolveTaskForPanelTab(req.TabID, req.SessionID, tasks)
		if !ok {
			return detailHeaderSnap{}
		}
		waiting := sel.State.IsActive() && p.hasPendingApproval(sel.SessionID)
		metrics := p.taskMetrics(sel, uiNow())
		act := ""
		if sel.State == domain.TaskRunning && !waiting && !metrics.Reconnecting {
			act = p.liveTaskActivity(sel, msg)
		}
		av := p.taskAvatar(req.SessionID, sel.ID, sel.Agent, p.avatarMapFor(req.CWD))
		colName := chooseStr(av.Color != "", string(av.Color), "blue")
		desc := taskDisplayTitle(sel, msg)
		badge := chooseStr(waiting, msg.StatusWaitingApproval, chooseStr(metrics.Reconnecting, msg.ReconnectingLabel, msg.statusLabel(sel.State)))
		return detailHeaderSnap{
			id: sel.ID, agent: sel.Agent, desc: desc, badge: badge, statusText: msg.headerMetaLine(sel.State, metrics),
			liveAct: act, colorName: colName, variant: display.MascotVariantForAvatar(av), state: sel.State,
			mascotSt: p.mascotStateForTask(sel, waiting, act), waiting: waiting, canStop: sel.State.IsActive() && !sel.IsProviderNative(),
		}
	})

	row := ui.Row().Key(hdrKey).Style(
		s.Width(s.Fill), s.Padding(theme.Space8, theme.Space10), s.Gap(theme.Space10), s.Align(s.Center),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(palLine(r)),
	)
	row.OnHover(hdrHover.Set)
	row.Children(func() {
		ui.DynamicOn(func() [2]string {
			sn := snapMemo.Get()
			return [2]string{sn.colorName, string(sn.variant)}
		}, func(mk [2]string) {
			if mk[0] == "" {
				return
			}
			mascot.View(func() mascot.State { return snapMemo.Get().mascotSt }, mascot.Options{
				Key:         hdrKey + "-mascot-" + mk[1] + "-" + mk[0],
				Variant:     mascot.Variant(mk[1]),
				Size:        26,
				ColorName:   mk[0],
				HostHovered: hdrHover.Get,
				Label: func() string {
					sn := snapMemo.Get()
					return "@" + sn.agent + " " + sn.desc
				},
			})
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
				ui.Text(func() string { return snapMemo.Get().desc }).Key(hdrKey+"-title").Style(
					s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightSemibold),
					s.TextColor(palInk(r)), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
				)
				ui.Box().Key(hdrKey+"-badge").Style(
					s.NoShrink(true), s.Padding(1, theme.Space6),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						bg, _ := headerBadgeColors(snapMemo.Get(), cur)
						return s.Of(s.Radius(cur.RSM), s.Background(bg))
					}),
				).Children(func() {
					ui.Text(func() string { return snapMemo.Get().badge }).Style(
						s.FontSize(theme.FontMicro), s.FontWeight(theme.WeightMedium), s.SingleLine(true),
						s.TextColor(func() s.Color {
							_, fg := headerBadgeColors(snapMemo.Get(), r.Get())
							return fg
						}),
					)
				})
			})
			ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center), s.Gap(theme.Space6), s.Overflow(s.Clip)).Children(func() {
				ui.Text(func() string { return "@" + snapMemo.Get().agent }).Style(
					s.Font("monospace"), s.FontSize(theme.FontLabel), s.TextColor(palFaint(r)), s.SingleLine(true), s.NoShrink(true),
				)
				ui.Show(func() bool { return snapMemo.Get().statusText != "" }, func() {
					ui.Text(func() string { return snapMemo.Get().statusText }).Style(
						s.FontSize(theme.FontLabel), s.FontFeatures("tnum"), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
						s.TextColor(func() s.Color {
							cur, sn := r.Get(), snapMemo.Get()
							return chooseColor(sn.state == domain.TaskFailed, cur.Danger, chooseColor(sn.waiting, cur.Accent, cur.InkFaint))
						}),
					)
				})
				ui.Show(func() bool { return snapMemo.Get().liveAct != "" }, func() {
					ui.Text(func() string { return snapMemo.Get().liveAct }).Style(
						s.FontSize(theme.FontLabel), s.TextColor(palFaint(r)), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(2), s.MinWidth(0),
					)
				})
			})
		})
		ui.Show(func() bool { return snapMemo.Get().canStop }, func() {
			action.IconButton(action.IconSpec{
				Key:        hdrKey + "-stop",
				Icon:       icons.CircleStop,
				Size:       theme.HeightSM,
				IconSize:   15,
				Tone:       action.IconToneDangerHover,
				ShrinkZero: true,
				Label:      func() string { return readMsg().StopBtn },
				Tooltip:    func() string { return readMsg().StopTaskTip },
				OnClick: func() {
					if tid := snapMemo.Peek().id; tid != "" {
						_, _ = p.Registry().StopTask("", tid)
						p.bumpUI(kit.DomainPanel, kit.DomainPlugins)
					}
				},
			})
		})
	})
}

func headerBadgeColors(sn detailHeaderSnap, pal theme.Palette) (bg, fg s.Color) {
	switch {
	case sn.state == domain.TaskFailed:
		return pal.Danger.Alpha(0.14), pal.Danger
	case sn.waiting:
		return pal.Accent.Alpha(0.14), pal.Accent
	case sn.state == domain.TaskDone:
		return pal.Ok.Alpha(0.14), pal.Ok
	case sn.state == domain.TaskRunning:
		return pal.Ink.Alpha(0.08), pal.InkMuted
	default:
		return pal.Ink.Alpha(0.06), pal.InkFaint
	}
}

func (p *Plugin) buildWayBackRow(readMsg func() msgBundle, key, parentID string, t domain.TaskRecord) {
	draftKey := fmt.Sprintf("%s:%d:%d", t.ID, t.ResumedCount, t.FinishedAt)
	draftedSig, baseIcon := ui.NewSignal(p.ui.wayBackDrafted[draftKey]), icons.RotateCcw
	if t.Resumable {
		baseIcon = icons.Play
	}
	ui.Row().Key(key).Style(s.Width(s.Fill), s.Justify(s.Start)).Children(func() {
		ui.DynamicOn(draftedSig.Get, func(drafted bool) {
			ic := baseIcon
			if drafted {
				ic = icons.Check
			}
			theme.AttachTooltip(action.Button(action.ButtonSpec{
				Key:      key + "-btn",
				Icon:     ic,
				Tone:     action.ToneSecondary,
				Size:     action.SizeSM,
				Disabled: func() bool { return drafted },
				Label: func() string {
					msg := readMsg()
					return chooseStr(drafted, msg.DraftedBtn, chooseStr(t.Resumable, msg.ContinueBtn, msg.RedispatchBtn))
				},
				OnClick: func() {
					msg := ui.Untrack(readMsg)
					p.ui.wayBackDrafted[draftKey] = true
					draftedSig.Set(true)
					p.DraftInParentComposer(parentID, chooseStr(t.Resumable, msg.continueDraft(t), msg.redispatchDraft(t)), msg.DraftFilledToast)
				},
			}), func() string { return readMsg().WayBackTip }, theme.TooltipTop)
		})
	})
}
