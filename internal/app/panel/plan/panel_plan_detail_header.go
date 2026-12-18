// panel_plan_detail_header.go 实现极简计划面板常驻单行顶栏（零三 Tab 监控后台：
// 仅呈现计划标题/返回入口、上下节点步进与查看原文按钮）与纯 GPU 4px 微位移淡切内容过渡包装器。
package plan

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	corewf "plume/internal/core/agent/workflow"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type planContentViewKey struct {
	sessionID string
	stepID    string
	isDraft   bool
}

type planHeaderSnap struct {
	sessionID  string
	title      string
	phase      corewf.PlanPhase
	isDraft    bool
	stepIdx    int
	totalSteps int
	prevStepID string
	nextStepID string
	hasRawDoc  bool
}

func (a *view) buildUnifiedPlanPane(
	tabID int,
	sidMemo *ui.Memo[string],
	planRev func() uint64,
	onOpenRawDoc func(),
) {
	pal := theme.Reader()
	palReduced := theme.ReducedOf(pal)
	plans := a.app.AgentRuntime.Workflow.Plans
	detailScroll := ui.NewScrollState()

	headerSnapMemo := ui.NewMemo(func() planHeaderSnap {
		sid := sidMemo.Get()
		_ = planRev()
		if plans == nil || sid == "" {
			return planHeaderSnap{}
		}
		st := plans.Get(sid)
		if st == nil || st.Plan == nil {
			return planHeaderSnap{}
		}
		up := st.Plan
		stepIdx := -1
		for i, step := range up.Steps {
			if step.ID == st.SelectedStepID {
				stepIdx = i
				break
			}
		}
		if stepIdx < 0 && len(up.Steps) > 0 {
			stepIdx = 0
		}
		var prevID, nextID string
		if stepIdx > 0 {
			prevID = up.Steps[stepIdx-1].ID
		}
		if stepIdx >= 0 && stepIdx+1 < len(up.Steps) {
			nextID = up.Steps[stepIdx+1].ID
		}
		tabSt := a.host.tabState(tabID)
		hasRaw := strings.TrimSpace(up.PlanFile) != "" ||
			strings.TrimSpace(up.MarkdownFallback) != "" ||
			len(up.Steps) > 0 ||
			(tabSt != nil && (strings.TrimSpace(tabSt.FilePath) != "" || strings.TrimSpace(tabSt.Markdown) != ""))
		title := strings.TrimSpace(up.DisplayGoal())
		if title == "" {
			title = strings.TrimSpace(a.lookupTodoTimeline(sid).FullGoal)
		}
		isDraft := up.Phase == corewf.PhaseDraft || up.Phase == corewf.PhaseReviewing
		return planHeaderSnap{
			sessionID:  sid,
			title:      title,
			phase:      up.Phase,
			isDraft:    isDraft,
			stepIdx:    stepIdx,
			totalSteps: len(up.Steps),
			prevStepID: prevID,
			nextStepID: nextID,
			hasRawDoc:  hasRaw,
		}
	})

	viewKeyMemo := ui.NewMemo(func() planContentViewKey {
		sid := sidMemo.Get()
		_ = planRev()
		if plans == nil || sid == "" {
			return planContentViewKey{}
		}
		st := plans.Get(sid)
		if st == nil || st.Plan == nil {
			return planContentViewKey{sessionID: sid}
		}
		stepID := st.SelectedStepID
		foundSel := false
		for _, step := range st.Plan.Steps {
			if step.ID == stepID {
				foundSel = true
				break
			}
		}
		if !foundSel && len(st.Plan.Steps) > 0 {
			stepID = st.Plan.Steps[0].ID
		}
		isDraft := st.Plan.Phase == corewf.PhaseDraft || st.Plan.Phase == corewf.PhaseReviewing
		return planContentViewKey{
			sessionID: sid,
			stepID:    stepID,
			isDraft:   isDraft,
		}
	})

	// 当右侧计划面板展示同会话 Draft 操作栏时登记引用计数，使左侧草案卡平滑收起重复的继续规划/批准执行按钮。
	if a.host.OnKeepPlanning != nil || a.host.OnApprovePlan != nil {
		c := ui.Current()
		trackedDraftSID := ""
		updateDraftOwner := func(nextSID string) {
			if trackedDraftSID == nextSID {
				return
			}
			if trackedDraftSID != "" {
				a.app.AgentRuntime.Workflow.AddPlanPanelDraftOpen(trackedDraftSID, -1)
			}
			trackedDraftSID = nextSID
			if trackedDraftSID != "" {
				a.app.AgentRuntime.Workflow.AddPlanPanelDraftOpen(trackedDraftSID, 1)
			}
		}
		firstDraftOwner := true
		ui.Watch(func() string {
			k := viewKeyMemo.Get()
			if k.isDraft && k.sessionID != "" && k.stepID != "" {
				return k.sessionID
			}
			return ""
		}, func(nextSID, _ string) {
			if firstDraftOwner {
				firstDraftOwner = false
				if nextSID != "" && c != nil {
					c.Post(func() { updateDraftOwner(nextSID) })
				}
				return
			}
			updateDraftOwner(nextSID)
		})
		ui.OnCleanup(func() { updateDraftOwner("") })
	}

	// 极简常驻顶栏：纯净文档标题/阶段微标 + 步骤步进 + 原文入口（零三 Tab 监控后台与完成总报告）。
	a.buildUnifiedPlanHeader(tabID, headerSnapMemo, onOpenRawDoc)

	enterSpec := ui.Animation{
		Duration:  planDetailContentFadeDur,
		Ease:      theme.EasePlumeOut,
		NonMotion: true,
	}
	enterProg := ui.NewAnimated(float32(1), enterSpec)
	var slideDir float32 = 1
	lastIdx := ui.Untrack(func() int { return headerSnapMemo.Get().stepIdx })

	firstView := true
	ui.Watch(viewKeyMemo.Get, func(next, prev planContentViewKey) {
		if firstView {
			firstView = false
			return
		}
		curIdx := ui.Untrack(func() int { return headerSnapMemo.Get().stepIdx })
		if next.sessionID == prev.sessionID && curIdx >= 0 && lastIdx >= 0 && curIdx != lastIdx {
			if curIdx > lastIdx {
				slideDir = 1
			} else {
				slideDir = -1
			}
		} else {
			slideDir = 1
		}
		lastIdx = curIdx
		detailScroll.ScrollTo(0, 0)
		if a.app.ReduceMotion() || ui.Untrack(palReduced) {
			enterProg.Jump(1)
			return
		}
		enterProg.Jump(0)
		enterProg.Animate(1, enterSpec)
	})

	ui.Column().Key(fmt.Sprintf("plan-detail-stage-%d", tabID)).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
		s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Shell })),
		ui.LiveOpacity(func() float32 { return 0.30 + 0.70*enterProg.Get() }),
		ui.LivePose(func() s.Transform {
			k := enterProg.Get()
			if k >= 0.999 {
				return s.Transform{}
			}
			return s.Transform{Y: slideDir * planDetailContentSlidePx * (1 - k)}
		}),
	).Children(func() {
		ui.DynamicOn(viewKeyMemo.Get, func(k planContentViewKey) {
			if k.sessionID == "" {
				return
			}
			if k.isDraft {
				a.buildDraftNodeDetail(tabID, k.sessionID, k.stepID, planRev, detailScroll)
				return
			}
			a.buildExecNodeDetail(tabID, k.sessionID, k.stepID, planRev, detailScroll)
		})
	})
}

func (a *view) buildUnifiedPlanHeader(
	tabID int,
	snapMemo *ui.Memo[planHeaderSnap],
	onOpenRawDoc func(),
) {
	c := ui.Current()
	pal := theme.Reader()
	msgsFn := func() locales.Messages { return locales.In(c.Locale()) }
	plans := a.app.AgentRuntime.Workflow.Plans
	btnRadius := theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Radius(cur.RSM) })
	ink := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })

	ui.Row().Key(fmt.Sprintf("plan-detail-header-%d", tabID)).Style(
		s.NoShrink(true), s.Width(s.Fill), s.Height(36),
		s.Padding(0, 10, 0, 12), s.Gap(6), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
		s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Shell })),
		s.BorderColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineSoft })),
	).Children(func() {
		ui.Icon(icons.FileText).Style(s.Width(13), s.Height(13), s.TextColor(inkMuted), s.NoShrink(true))

		ui.Show(func() bool { return snapMemo.Get().isDraft }, func() {
			ui.Text(func() string {
				if t := strings.TrimSpace(snapMemo.Get().title); t != "" {
					return t
				}
				return msgsFn().PlanPanelTab()
			}).Style(
				s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium),
				s.TextColor(ink), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
			)
		}, func() {
			// 执行态主视图顶部的 buildPlanProgressBanner 已完整展示多行计划标题，次顶栏仅保留简洁标签与阶段微标避免重复两遍。
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Text(func() string { return msgsFn().PlanPanelTab() }).Style(
					s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium),
					s.TextColor(ink), s.SingleLine(true), s.NoShrink(true),
				)
				planPillBadge(
					fmt.Sprintf("plan-header-phase-%d", tabID),
					func() string { return planPhaseLabel(snapMemo.Get().phase, msgsFn()) },
					true,
					func(cur theme.Palette) planBadgeColors { return planPhaseColors(snapMemo.Get().phase, cur) },
				)
			})
		})

		// 右侧：步骤步进（< 1 / 3 >）+ 查看计划原文入口。
		ui.Show(func() bool {
			return snapMemo.Get().totalSteps > 0
		}, func() {
			prevLabel := func() string { return msgsFn().PlanDetailPrevStep() }
			nextLabel := func() string { return msgsFn().PlanDetailNextStep() }
			ui.Row().Key(fmt.Sprintf("plan-step-nav-%d", tabID)).Style(
				s.Align(s.Center), s.Gap(2), s.NoShrink(true),
			).Children(func() {
				ui.Text(func() string {
					h := snapMemo.Get()
					return fmt.Sprintf("%d / %d", h.stepIdx+1, h.totalSteps)
				}).Style(
					s.FontSize(theme.FontLabel), s.FontFeatures("tnum"),
					s.TextColor(inkMuted), s.Padding(0, 4), s.SingleLine(true),
				)
				action.IconButton(action.IconSpec{
					Key:        fmt.Sprintf("plan-step-prev-%d", tabID),
					Icon:       icons.ChevronLeft,
					Label:      prevLabel,
					Tooltip:    prevLabel,
					Size:       24,
					IconSize:   13,
					ShrinkZero: true,
					Disabled:   func() bool { return snapMemo.Get().prevStepID == "" },
					OnClick: func() {
						if h := snapMemo.Peek(); h.prevStepID != "" && plans != nil {
							plans.SelectStep(h.sessionID, h.prevStepID)
						}
					},
				}).Style(btnRadius)
				action.IconButton(action.IconSpec{
					Key:        fmt.Sprintf("plan-step-next-%d", tabID),
					Icon:       icons.Chevron,
					Label:      nextLabel,
					Tooltip:    nextLabel,
					Size:       24,
					IconSize:   13,
					ShrinkZero: true,
					Disabled:   func() bool { return snapMemo.Get().nextStepID == "" },
					OnClick: func() {
						if h := snapMemo.Peek(); h.nextStepID != "" && plans != nil {
							plans.SelectStep(h.sessionID, h.nextStepID)
						}
					},
				}).Style(btnRadius)
			})
		})

		if onOpenRawDoc != nil {
			ui.Show(func() bool { return snapMemo.Get().hasRawDoc }, func() {
				rawLabel := func() string { return msgsFn().PlanDetailOpenRawMarkdown() }
				action.IconButton(action.IconSpec{
					Key:        fmt.Sprintf("plan-raw-doc-%d", tabID),
					Icon:       icons.FileCode,
					Label:      rawLabel,
					Tooltip:    rawLabel,
					Size:       24,
					IconSize:   12.5,
					ShrinkZero: true,
					OnClick:    onOpenRawDoc,
				}).Style(btnRadius)
			})
		}
	})
}

func (a *view) buildPlanDetailScrollBody(
	key string,
	scrollSt *ui.ScrollState,
	content func(),
) {
	layout.NativeScroll(key, scrollSt, layout.NativeScrollOptions{
		TopInset:    6,
		BottomInset: func() float32 { return 6 },
	}, func() {
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center)).Children(func() {
			ui.Column().Style(
				s.Grow(1), s.MinWidth(0), s.MaxWidth(planDetailMaxContentW),
				s.Padding(14, 18, 36, 18), s.Gap(11),
			).Children(content)
		})
	})
}
