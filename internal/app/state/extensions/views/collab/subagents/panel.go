// panel.go 实现 V12 子智能体右侧面板原生视图入口 BuildPanel，负责消费 child_session.state 与
// child_session.updated、渲染单智能体 AI Mascot 详情头、轮次分组与任务筛选、本地子会话与只读活动流。
package subagents

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/edgefade"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/mascot"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	topicChildSessionState   = "child_session.state"
	topicChildSessionUpdated = "child_session.updated"
	rpcSubagentsSelectTask   = "subagents.select_task"
	rpcSubagentsStopTask     = "subagents.stop_task"
)

type panelEnvelope struct {
	ChildSession *pluginapi.ChildSessionViewState `json:"childSession,omitempty"`
	State        json.RawMessage                  `json:"state,omitempty"`
	Tasks        []pluginapi.CollabTaskSnapshot   `json:"tasks,omitempty"`
	Rounds       []RoundWindow                    `json:"rounds,omitempty"`
	Resumable    bool                             `json:"resumable,omitempty"`
	ResumedCount int                              `json:"resumedCount,omitempty"`
	StopReason   string                           `json:"stopReason,omitempty"`
	Incomplete   bool                             `json:"incomplete,omitempty"`
	FinishedAt   int64                            `json:"finishedAt,omitempty"`
}

type panelStateModel struct {
	View         pluginapi.ChildSessionViewState
	Tasks        []pluginapi.CollabTaskSnapshot
	Rounds       []RoundWindow
	Resumable    bool
	ResumedCount int
	StopReason   string
	Incomplete   bool
	FinishedAt   int64
}

type panelBodyKey struct {
	Empty, ReadOnly bool
	TaskID, ChildID string
	State           pluginapi.CollabTaskState
}

type panelHeaderSnap struct {
	TaskID, ParentID, Agent, Title, Badge string
	MetaText, LiveAct, ColorName          string
	Variant                               mascot.Variant
	State                                 pluginapi.CollabTaskState
	MascotSt                              mascot.State
	Waiting, CanStop, Stopping            bool
}

type panelController struct {
	v              pluginsurface.View
	deps           Deps
	r              ui.Reader[theme.Palette]
	c              *ui.Context
	alive          bool
	viewKey        string
	stateSig       *ui.Signal[*panelStateModel]
	stateMemo      *ui.Memo[*panelStateModel]
	stoppingSig    *ui.Signal[string]
	errorSig       *ui.Signal[string]
	scroll         *ui.ScrollState
	briefOpen      map[string]bool
	copiedUntil    map[string]time.Time
	wayBackDrafted map[string]bool
	autoOpen       *AutoOpenTracker
	lastSelected   string
}

// BuildPanel 渲染内置子智能体插件的右侧面板（V12）。
// 严格对齐 c9e681b7 纯净单智能体 AI Mascot 详情头（无顶部筛选下拉菜单与芯片条）+
// 经 deps.BuildChild 挂载的本地子对话流或只读简报/活动流/结构化回报与 WayBack 续跑行。
func BuildPanel(v pluginsurface.View, deps Deps) {
	initModel := decodePanelState(v.InitialContext, v.SessionID)
	ctrl := &panelController{
		v: v, deps: deps, r: theme.Reader(), c: currentUIContext(), alive: true,
		viewKey:        fmt.Sprintf("subagents-panel-%s-%d", sanitizeKeySeg(firstNonEmpty(v.SurfaceID, v.PaneID, "main")), v.TabID),
		stateSig:       ui.NewSignal(&initModel),
		stoppingSig:    ui.NewSignal(""),
		errorSig:       ui.NewSignal(""),
		scroll:         ui.NewScrollState(),
		briefOpen:      map[string]bool{},
		copiedUntil:    map[string]time.Time{},
		wayBackDrafted: map[string]bool{},
		autoOpen:       NewAutoOpenTracker(),
	}
	ctrl.stateMemo = ui.NewMemoFunc(func() *panelStateModel { return ctrl.stateSig.Get() }, func(a, b *panelStateModel) bool {
		return (a == nil && b == nil) || (a != nil && b != nil && panelStateEqual(*a, *b))
	})
	if pid := firstNonEmpty(initModel.View.ParentSessionID, v.SessionID); pid != "" {
		ctrl.autoOpen.ObserveBaseline(pid, panelTaskList(initModel))
	}
	ctrl.bindLifecycle()
	ctrl.buildRoot()
}

func (p *panelController) bindLifecycle() {
	var unsub func()
	if p.v.Subscribe != nil {
		unsub = p.v.Subscribe(func(topic string, payload json.RawMessage) {
			if topic != topicChildSessionState && topic != topicChildSessionUpdated {
				return
			}
			if next, ok := parsePanelPayload(payload, p.v.SessionID); ok {
				postToUI(p.c, &p.alive, func() { p.applyIncomingState(next) })
			}
		})
	}
	if p.v.Shown != nil {
		first := true
		// ui.Watch 挂载期同步触发一次，用 first 守卫跳过首帧并仅在面板从可见切为隐藏时登记手动关闭。
		ui.Watch(p.v.Shown.Get, func(cur, prev bool) {
			if first {
				first = false
				return
			}
			if prev && !cur {
				if pid := firstNonEmpty(p.stateSig.Peek().View.ParentSessionID, p.v.SessionID); pid != "" {
					p.autoOpen.MarkManualClosed(pid)
				}
			}
		})
	}
	ui.OnCleanup(func() {
		p.alive = false
		if unsub != nil {
			unsub()
		}
	})
	if isPanelModelEmpty(*p.stateSig.Peek()) && p.v.Call != nil {
		// 经 postToUI 延后到挂载帧外发起首帧拉取，避免 StaticEffects 与同步回调引起的 OwnedWrites。
		postToUI(p.c, &p.alive, func() {
			args := marshalJSON(map[string]any{"surfaceId": p.v.SurfaceID, "sessionId": p.v.SessionID})
			p.v.Call(topicChildSessionState, args, func(res json.RawMessage, err error) {
				if err == nil && len(bytes.TrimSpace(res)) > 0 {
					if next, ok := parsePanelPayload(res, p.v.SessionID); ok {
						postToUI(p.c, &p.alive, func() { p.applyIncomingState(next) })
					}
				}
			})
		})
	}
}

func (p *panelController) applyIncomingState(next panelStateModel) {
	prevParent := firstNonEmpty(p.stateSig.Peek().View.ParentSessionID, p.v.SessionID)
	nextParent := firstNonEmpty(next.View.ParentSessionID, p.v.SessionID)
	if prevParent != "" && nextParent != "" && prevParent != nextParent {
		p.errorSig.Set("")
		p.autoOpen.ObserveBaseline(nextParent, panelTaskList(next))
	} else if nextParent != "" {
		_, _ = p.autoOpen.Evaluate(nextParent, panelTaskList(next))
	}
	if stopID := p.stoppingSig.Peek(); stopID != "" && !isTaskActiveInModel(next, stopID) {
		p.stoppingSig.Set("")
	}
	copyVal := next
	p.stateSig.Set(&copyVal)
}

func dynamicDimAttr(rd ui.Reader[float32], apply func(float32) s.Attr) s.Attr {
	return s.Dynamic(func() s.Attr {
		if v := rd.Get(); v > 0 {
			return apply(v)
		}
		return s.Attr{}
	})
}

func (p *panelController) buildRoot() {
	rootAttrs := []s.Attr{s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Background(palShell(p.r)), s.Overflow(s.Clip)}
	if p.v.Width != nil {
		rootAttrs = append(rootAttrs, dynamicDimAttr(p.v.Width, func(v float32) s.Attr { return s.Width(v) }))
	}
	if p.v.Height != nil {
		rootAttrs = append(rootAttrs, dynamicDimAttr(p.v.Height, func(v float32) s.Attr { return s.Height(v) }))
	}
	hasTasksMemo := ui.NewMemo(func() bool { return !isPanelModelEmpty(*p.stateMemo.Get()) })

	ui.Column().Key(p.viewKey).Style(rootAttrs...).Children(func() {
		ui.Show(hasTasksMemo, func() {
			p.buildSingleAgentHeader()
		})
		p.buildErrorBanner()
		p.buildTopBanners()
		p.buildBodyRegion()
	})
}

func (p *panelController) buildSingleAgentHeader() {
	hdrKey, hdrHover := p.viewKey+"-hdr", ui.NewSignal(false)
	runningMemo := ui.NewMemo(func() bool { return selectedTaskDetail(*p.stateMemo.Get()).State == pluginapi.CollabTaskStateRunning })
	tickSig := mountSecondTicker(runningMemo.Get)
	snapMemo := ui.NewMemo(func() panelHeaderSnap {
		m := *p.stateMemo.Get()
		if runningMemo.Get() {
			_ = tickSig.Get()
		}
		return p.computeHeaderSnap(m, p.stoppingSig.Get(), uiNow())
	})

	row := ui.Row().Key(hdrKey).Style(
		s.Width(s.Fill), s.NoShrink(true), s.Padding(theme.Space8, theme.Space10),
		s.Gap(theme.Space10), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0), s.BorderColor(palLine(p.r)),
	)
	row.OnHover(hdrHover.Set)
	row.Children(func() {
		ui.DynamicOn(func() [2]string {
			sn := snapMemo.Get()
			return [2]string{sn.ColorName, string(sn.Variant)}
		}, func(mk [2]string) {
			if mk[0] == "" {
				return
			}
			mascot.View(func() mascot.State { return snapMemo.Get().MascotSt }, mascot.Options{
				Key: hdrKey + "-mascot-" + mk[1] + "-" + mk[0], Variant: mascot.Variant(mk[1]),
				Size: 26, ColorName: mk[0], HostHovered: hdrHover.Get,
				Label: func() string {
					sn := snapMemo.Get()
					return "@" + sn.Agent + " " + sn.Title
				},
			})
		})

		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
				ui.Text(func() string { return snapMemo.Get().Title }).Key(hdrKey+"-title").Style(
					s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightSemibold),
					s.TextColor(palInk(p.r)), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
				)
				buildTintedPill(p.r, hdrKey+"-badge", nil, theme.FontMicro, func() string { return snapMemo.Get().Badge },
					func(cur theme.Palette) (s.Color, s.Color) {
						sn := snapMemo.Get()
						return headerBadgeColors(sn.State, sn.Waiting, cur)
					})
			})
			p.buildHeaderSubline(snapMemo)
		})

		ui.Show(func() bool { return snapMemo.Get().CanStop }, func() {
			action.IconButton(action.IconSpec{
				Key: hdrKey + "-stop", Icon: icons.CircleStop, Size: theme.HeightSM, IconSize: 15,
				Tone: action.IconToneDangerHover, ShrinkZero: true, Disabled: func() bool { return snapMemo.Get().Stopping },
				Label: locales.CommonStop,
				Tooltip: func() string {
					return localeText("停止这个子 Agent（不会影响主对话）", "Stop this sub-agent (main chat continues)")
				},
				OnClick: func() {
					if sn := snapMemo.Peek(); sn.TaskID != "" && sn.CanStop && !sn.Stopping {
						p.stopTask(sn.TaskID, sn.ParentID)
					}
				},
			})
		})
	})
}

func (p *panelController) buildHeaderSubline(snapMemo *ui.Memo[panelHeaderSnap]) {
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center), s.Gap(theme.Space6), s.Overflow(s.Clip)).Children(func() {
		buildFaintLabel(p.r, func() string { return "@" + snapMemo.Get().Agent }, s.Font("monospace"), s.NoShrink(true))
		ui.Show(func() bool { return snapMemo.Get().MetaText != "" }, func() {
			ui.Text(func() string { return snapMemo.Get().MetaText }).Style(
				s.FontSize(theme.FontLabel), s.FontFeatures("tnum"), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
				s.TextColor(func() s.Color {
					cur, sn := p.r.Get(), snapMemo.Get()
					if sn.State == pluginapi.CollabTaskStateFailed {
						return cur.Danger
					}
					if sn.Waiting {
						return cur.Accent
					}
					return cur.InkFaint
				}),
			)
		})
		ui.Show(func() bool { return snapMemo.Get().LiveAct != "" }, func() {
			buildFaintLabel(p.r, func() string { return snapMemo.Get().LiveAct }, s.Ellipsis("…"), s.Shrink(2), s.MinWidth(0))
		})
	})
}

func (p *panelController) computeHeaderSnap(m panelStateModel, stopID string, now time.Time) panelHeaderSnap {
	detail := selectedTaskDetail(m)
	agent := normalizeAgentName(detail.Agent)
	av := TaskAvatarFor(panelTaskList(m), detail.ID, agent, nil)
	badge := taskStateLabel(detail.State)
	if detail.WaitingApproval {
		badge = locales.NotifyStatusApproval()
	}
	liveAct := ""
	if detail.State == pluginapi.CollabTaskStateRunning && !detail.WaitingApproval {
		liveAct = strings.TrimSpace(detail.CurrentActivity)
	}
	return panelHeaderSnap{
		TaskID: detail.ID, ParentID: firstNonEmpty(detail.ParentSessionID, m.View.ParentSessionID, p.v.SessionID),
		Agent: agent, Title: firstNonEmpty(detail.Description, "@"+agent, localeText("子任务", "Subtask")),
		Badge: badge, MetaText: headerMetaText(detail.CollabTaskSnapshot, now), LiveAct: liveAct,
		ColorName: firstNonEmpty(string(av.Color), "blue"), Variant: display.MascotVariantForAvatar(av),
		State:    detail.State,
		MascotSt: MascotStateForTask(detail.State, detail.MascotHint, detail.WaitingApproval, liveAct),
		Waiting:  detail.WaitingApproval, CanStop: detail.canStop(), Stopping: stopID != "" && stopID == detail.ID,
	}
}

func (p *panelController) buildErrorBanner() {
	ui.Show(func() bool { return strings.TrimSpace(p.errorSig.Get()) != "" }, func() {
		ui.Row().Key(p.viewKey+"-err-banner").Style(
			s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Padding(theme.Space6, theme.Space10),
			s.Gap(theme.Space6), s.BorderWidth(0, 0, 1, 0),
			theme.StyleOf(p.r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Background(cur.Danger.Alpha(0.10)), s.BorderColor(cur.Danger.Alpha(0.35)))
			}),
		).Children(func() {
			buildSmallIcon(icons.TriangleAlert, 13, palDanger(p.r))
			ui.Text(func() string { return p.errorSig.Get() }).Style(s.FontSize(theme.FontLabel), s.TextColor(palDanger(p.r)), s.Grow(1), s.MinWidth(0))
			action.IconButton(action.IconSpec{
				Key: p.viewKey + "-err-dismiss", Icon: icons.Close, Size: 20, IconSize: 11, ShrinkZero: true,
				Label: locales.CommonDismissToast, Tooltip: locales.CommonDismissToast, OnClick: func() { p.errorSig.Set("") },
			})
		})
	})
}

func (p *panelController) buildTopBanners() {
	ui.DynamicOn(func() string {
		if banners := p.stateMemo.Get().View.TopBanners; len(banners) > 0 {
			return string(marshalJSON(banners))
		}
		return ""
	}, func(sig string) {
		if sig == "" {
			return
		}
		ui.Column().Key(p.viewKey+"-top-banners").Style(
			s.Width(s.Fill), s.NoShrink(true), s.Padding(theme.Space6, theme.Space10), s.Gap(theme.Space6),
		).Children(func() {
			for idx, b := range p.stateMemo.Peek().View.TopBanners {
				bTone := parseBadgeTone(b.Tone)
				ui.Row().Key(fmt.Sprintf("%s-banner-%d", p.viewKey, idx)).Style(
					s.Width(s.Fill), s.BorderWidth(1), s.Align(s.Center), s.Padding(theme.Space6, theme.Space8),
					s.Gap(theme.Space8), cardSurfaceAttr(p.r, bTone == display.BadgeDanger),
				).Children(func() {
					if ic := IconForName(b.Icon); ic != nil {
						buildSmallIcon(ic, 13, theme.ColorOf(p.r, func(cur theme.Palette) s.Color { return toneColorForPalette(cur, bTone) }))
					}
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						if title := strings.TrimSpace(b.Title); title != "" {
							ui.Text(title).Style(s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.TextColor(palInk(p.r)))
						}
						if txt := strings.TrimSpace(b.Text); txt != "" {
							ui.Text(txt).Style(s.FontSize(theme.FontLabel), s.LineHeight(1.4), s.TextColor(palMuted(p.r)))
						}
					})
				})
			}
		})
	})
}

func (p *panelController) buildBodyRegion() {
	reducedFn := theme.ReducedOf(p.r)
	ui.DynamicOn(func() panelBodyKey {
		m := *p.stateMemo.Get()
		if isPanelModelEmpty(m) {
			return panelBodyKey{Empty: true}
		}
		det := selectedTaskDetail(m)
		return panelBodyKey{ReadOnly: det.isReadOnlyTask(), TaskID: det.ID, ChildID: strings.TrimSpace(det.ChildSessionID), State: det.State}
	}, func(bk panelBodyKey) {
		if bk.Empty {
			p.buildEmptyState()
			return
		}
		animate := p.lastSelected != "" && p.lastSelected != bk.TaskID
		p.lastSelected = bk.TaskID
		wrap := ui.Column().Key(fmt.Sprintf("%s-body-%s", p.viewKey, sanitizeKeySeg(bk.TaskID))).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
		if animate && !ui.Untrack(reducedFn) {
			fadeSpec := ui.Animation{Duration: 140 * time.Millisecond, Ease: theme.EasePlumeOut}
			op := ui.NewAnimated(0, fadeSpec)
			wrap.Style(ui.LiveOpacity(op))
			postToUI(p.c, &p.alive, func() { op.Animate(1, fadeSpec) })
		}
		wrap.Children(func() {
			if !bk.ReadOnly && bk.ChildID != "" && p.deps.BuildChild != nil {
				p.deps.BuildChild(bk.ChildID)
				p.buildChildFooterWayBack(bk.TaskID)
				return
			}
			p.buildScrollableDetail(bk.TaskID)
		})
	})
}

func (p *panelController) buildChildFooterWayBack(taskID string) {
	wbKey := fmt.Sprintf("%s-child-wb-%s", p.viewKey, sanitizeKeySeg(taskID))
	ui.DynamicOn(func() string {
		det := selectedTaskDetail(*p.stateMemo.Get())
		if !det.showWayBack() {
			return ""
		}
		return fmt.Sprintf("%s|%s|%t|%d|%d", det.ID, det.State, det.Resumable, det.ResumedCount, det.FinishedAt)
	}, func(sig string) {
		if sig == "" {
			return
		}
		m := *p.stateMemo.Peek()
		det := selectedTaskDetail(m)
		parentID := firstNonEmpty(det.ParentSessionID, m.View.ParentSessionID, p.v.SessionID)
		ui.Box().Key(wbKey+"-wrap").Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(theme.Space6, theme.Space16, theme.Space10, theme.Space16)).Children(func() {
			buildWayBackRow(p.r, p.deps, wbKey, parentID, det, p.wayBackDrafted)
		})
	})
}

// buildWayBackRow 1:1 还原 c9e681b7 在失败/停止/可续跑未完成任务底部的续跑或重派按钮；
// 点击通过 deps.DraftInParent 填入父会话草稿（不自动发送）并原地切为禁用「已放入输入框」。
func buildWayBackRow(
	r ui.Reader[theme.Palette], deps Deps, key, parentID string, detail panelTaskDetail, draftedMap map[string]bool,
) {
	draftKey := fmt.Sprintf("%s:%d:%d", detail.ID, detail.ResumedCount, detail.FinishedAt)
	draftedSig, baseIcon := ui.NewSignal(draftedMap[draftKey]), icons.RotateCcw
	if detail.Resumable {
		baseIcon = icons.Play
	}
	labelFn := func() string {
		if draftedSig.Get() {
			return localeText("已放入输入框", "Placed in composer")
		}
		if detail.Resumable {
			return localeText("接着跑", "Continue")
		}
		return localeText("重新派发", "Re-dispatch")
	}
	tipFn := func() string {
		return localeText("填入主对话输入框，你可以修改后再发", "Places draft in main composer so you can edit before sending")
	}
	ui.Row().Key(key).Style(s.Width(s.Fill), s.Justify(s.Start)).Children(func() {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key: key + "-btn", Label: labelFn, Tooltip: tipFn, Tone: primitive.ToneSecondary,
			Radius: primitive.RadiusSM, Height: theme.HeightSM, Padding: s.Padding(0, theme.Space8),
			Justify: s.Center, Disabled: draftedSig.Get, ExtraStyle: []s.Attr{s.Disabled(s.Opacity(0.42))},
			OnClick: func() {
				if draftedSig.Peek() {
					return
				}
				draftedMap[draftKey] = true
				draftedSig.Set(true)
				if deps.DraftInParent != nil {
					deps.DraftInParent(strings.TrimSpace(parentID), wayBackDraftText(detail),
						localeText("已放入父会话输入框，确认后手动发送", "Draft placed in parent composer (press Enter to send)"))
				}
			},
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space4)).Children(func() {
					ui.Show(draftedSig.Get, func() { buildSmallIcon(icons.Check, 12, palInk(r)) })
					ui.Show(func() bool { return !draftedSig.Get() }, func() { buildSmallIcon(baseIcon, 12, palInk(r)) })
					ui.Text(labelFn).Style(s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightRegular), s.SingleLine(true))
				})
			},
		})
	})
}

func (p *panelController) buildEmptyState() {
	hasSess := func() bool {
		return strings.TrimSpace(firstNonEmpty(p.stateMemo.Get().View.ParentSessionID, p.v.SessionID)) != ""
	}
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		feedback.EmptyState(feedback.EmptySpec{
			Key: p.viewKey + "-empty", Icon: icons.Bot,
			Title: func() string {
				if !hasSess() {
					return localeText("先打开一个对话", "Open a conversation first")
				}
				return firstNonEmpty(p.stateMemo.Get().View.EmptyTitle, localeText("还没有派出子 Agent", "No sub-agents yet"))
			},
			Subtitle: func() string {
				if !hasSess() {
					return ""
				}
				return firstNonEmpty(p.stateMemo.Get().View.EmptyDescription,
					localeText("可在输入框输入 @explore / @review 提及角色，或让助手并行派发后台子任务。",
						"Mention @explore, @review, or ask the assistant to delegate tasks in parallel."))
			},
		})
	})
}

func (p *panelController) buildScrollableDetail(taskID string) {
	detailKey := fmt.Sprintf("%s-detail-%s", p.viewKey, sanitizeKeySeg(taskID))
	ui.Column().Key(detailKey).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		layout.NativeScroll(detailKey+"-scroll", p.scroll, layout.NativeScrollOptions{
			OnScrollElement: func(sc ui.Element) { edgefade.AttachVerticalScroll(sc, p.scroll, 14, 24) },
		}, func() {
			ui.DynamicOn(func() string {
				det := selectedTaskDetail(*p.stateMemo.Get())
				return fmt.Sprintf("%s|%s|%s|%d|%d|%d|%d|%d|%d|%d|%t|%d|%s|%t",
					det.ID, det.State, det.Provider, len(det.Prompt), len(det.CurrentActivity),
					len(det.ActivityLog), len(det.ResultText), len(det.Error), len(det.Yielded), len(det.YieldWarnings),
					det.Resumable, det.ResumedCount, det.StopReason, det.Incomplete)
			}, func(_ string) {
				m := *p.stateMemo.Peek()
				det := selectedTaskDetail(m)
				showWB := det.showWayBack()
				if strings.TrimSpace(det.Prompt) == "" && !det.State.IsActive() && !det.hasReportOutput() && !det.hasNativeActivity() && !showWB {
					ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						feedback.EmptyState(feedback.EmptySpec{
							Key: detailKey + "-noout", Icon: icons.Bot,
							Title: func() string { return localeText("没有最终回报", "No final output") },
						})
					})
					return
				}
				ui.Column().Key(detailKey+"-content").Style(s.Width(s.Fill), s.Padding(theme.Space12, theme.Space16), s.Gap(theme.Space10)).Children(func() {
					if strings.TrimSpace(det.Prompt) != "" {
						buildTaskBrief(p.r, detailKey, det.Prompt, p.briefOpen)
					}
					if det.hasNativeActivity() {
						buildNativeActivityCard(p.r, detailKey+"-activity", det, p.deps)
					}
					if det.hasReportOutput() {
						buildReportSection(p.r, detailKey+"-report", det, p.copiedUntil)
					}
					if showWB {
						parentID := firstNonEmpty(det.ParentSessionID, m.View.ParentSessionID, p.v.SessionID)
						buildWayBackRow(p.r, p.deps, detailKey+"-wb", parentID, det, p.wayBackDrafted)
					}
				})
			})
		})
		ui.Show(func() bool { return selectedTaskDetail(*p.stateMemo.Get()).isReadOnlyTask() }, func() {
			ui.DynamicOn(func() string { return selectedTaskDetail(*p.stateMemo.Get()).Provider }, func(prov string) {
				buildReadOnlyFooterNotice(p.r, detailKey+"-ro-footer", p.deps, prov)
			})
		})
	})
}

func (p *panelController) stopTask(taskID, parentID string) {
	if p.v.Call == nil || strings.TrimSpace(taskID) == "" {
		return
	}
	p.errorSig.Set("")
	p.stoppingSig.Set(taskID)
	args := marshalJSON(map[string]any{"taskId": taskID, "parentSessionId": firstNonEmpty(parentID, p.v.SessionID)})
	p.v.Call(rpcSubagentsStopTask, args, func(_ json.RawMessage, err error) {
		if err != nil {
			postToUI(p.c, &p.alive, func() {
				if p.stoppingSig.Peek() == taskID {
					p.stoppingSig.Set("")
				}
				p.errorSig.Set(err.Error())
			})
		}
	})
}

func isTaskActiveInModel(m panelStateModel, taskID string) bool {
	for _, t := range panelTaskList(m) {
		if t.ID == taskID {
			return t.State.IsActive()
		}
	}
	return false
}

func decodePanelState(raw json.RawMessage, fallbackSessionID string) panelStateModel {
	if parsed, ok := parsePanelPayload(raw, fallbackSessionID); ok {
		return parsed
	}
	return panelStateModel{View: pluginapi.ChildSessionViewState{ParentSessionID: strings.TrimSpace(fallbackSessionID)}}
}

func parsePanelPayload(raw json.RawMessage, fallbackSessionID string) (panelStateModel, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return panelStateModel{}, false
	}
	var env panelEnvelope
	if !decodeJSON(trimmed, &env) {
		return panelStateModel{}, false
	}
	var st pluginapi.ChildSessionViewState
	if env.ChildSession != nil {
		st = *env.ChildSession
	} else if rawSt := bytes.TrimSpace(env.State); len(rawSt) > 0 && rawSt[0] == '{' {
		_ = decodeJSON(rawSt, &st)
	} else {
		_ = decodeJSON(trimmed, &st)
	}
	st.ParentSessionID = firstNonEmpty(st.ParentSessionID, fallbackSessionID)
	if len(st.Tabs) > 0 && strings.TrimSpace(st.ActiveTabID) == "" {
		st.ActiveTabID = st.Tabs[0].ID
	}
	st.TaskID = firstNonEmpty(st.TaskID, st.ActiveTabID)
	return panelStateModel{
		View: st, Tasks: env.Tasks, Rounds: env.Rounds,
		Resumable: env.Resumable, ResumedCount: env.ResumedCount,
		StopReason: env.StopReason, Incomplete: env.Incomplete, FinishedAt: env.FinishedAt,
	}, true
}

func isPanelModelEmpty(m panelStateModel) bool {
	st := m.View
	return len(m.Tasks) == 0 && len(st.Tabs) == 0 && strings.TrimSpace(st.SessionID) == "" &&
		strings.TrimSpace(st.TaskID) == "" && strings.TrimSpace(st.Prompt) == "" &&
		strings.TrimSpace(st.CurrentActivity) == "" && len(st.ActivityLog) == 0 &&
		strings.TrimSpace(st.ResultText) == "" && strings.TrimSpace(st.ErrorText) == "" &&
		len(bytes.TrimSpace(st.Yielded)) == 0 && len(st.YieldWarnings) == 0
}

func panelStateEqual(a, b panelStateModel) bool {
	return a.Resumable == b.Resumable && a.ResumedCount == b.ResumedCount &&
		a.StopReason == b.StopReason && a.Incomplete == b.Incomplete && a.FinishedAt == b.FinishedAt &&
		reflect.DeepEqual(a.View, b.View) &&
		slices.EqualFunc(a.Tasks, b.Tasks, func(x, y pluginapi.CollabTaskSnapshot) bool { return reflect.DeepEqual(x, y) }) &&
		slices.EqualFunc(a.Rounds, b.Rounds, func(x, y RoundWindow) bool {
			return x.RoundIdx == y.RoundIdx && x.StartMs == y.StartMs &&
				x.EndMs == y.EndMs && slices.Equal(x.ToolCallIDs, y.ToolCallIDs)
		})
}
