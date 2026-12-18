// todo_card_dock.go 实现宽屏右侧独立栏（概览卡正下方）跨会话复用的常驻计划卡片槽 BuildDockedTodoCardForPane。
package cards

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/agentplan"
	"plume/internal/ui/tokens/theme"
)

const (
	rightPlanEnterDur             = 160 * time.Millisecond
	rightPlanEnterOffsetY float32 = 6
	rightPlanFadeOutDur           = 90 * time.Millisecond
)

// BuildDockedTodoCardForPane 在宽屏右侧独立栏（概览卡正下方）常驻挂载跨会话复用的计划卡片槽：
// - 随上方概览卡 180ms 弹簧高度自然协同上下移位；
// - 同有计划会话间切换外框稳定不卸载，仅内部 agentplan.Card 响应式刷新快照；
// - 跨会话无→有新现播放 160ms 轻浮显影（Opacity 0→1 + Y:+6px→0，零 Scale）；
// - 同会话全完成时先短暂展示 StatusCompleted 快照与 N/N 进度再经 EaseIn 淡出；
// - 跨会话有→无切无立即 IgnoreInput(true) 并播放 90ms 原地净淡出（Opacity 1→0）后卸载不占位。
func BuildDockedTodoCardForPane(
	a *state.App,
	h *Host,
	cp *state.ChatPane,
	readView func() *state.SessionView,
	stageHeightFn func() float32,
	envOpenFn func() bool,
) {
	if a == nil || readView == nil {
		return
	}
	c := ui.Current()
	pal := theme.Reader()
	readRed := reducedReader(a, pal, false)
	readMsgs := localeMsgsReader(c, locales.Messages{})
	a.AgentRuntime.Workflow.EnsureInit()
	plans := a.AgentRuntime.Workflow.Plans
	envState := a.EnvCardStateFor(cp)

	type rightPlanState struct {
		sv      *state.SessionView
		sid     string
		planKey string
		visible bool
	}
	stateMemo := ui.NewMemo(func() rightPlanState {
		watchAppDomains(a, kit.DomainSettings, kit.DomainChat, kit.DomainOverlays, kit.DomainLayout)
		sv := readView()
		if sv == nil {
			return rightPlanState{}
		}
		sid := sv.UiKey()
		pk := planSessionKey(sv, "")
		_ = plans.SessionSignal(pk).Get()
		return rightPlanState{
			sv:      sv,
			sid:     sid,
			planKey: pk,
			visible: (envState == nil || !envState.IsComposerPlanAlive()) && HasRightDockedPlan(a, sv, ""),
		}
	})

	enterSpec := ui.Animation{Duration: rightPlanEnterDur, Ease: anim.EasePlumeOut, NonMotion: true}
	fadeOutEase := ui.Easing(func(t float32) float32 { return t * t })
	exitSpec := ui.Animation{Duration: rightPlanFadeOutDur, Ease: fadeOutEase, NonMotion: true}
	doneExitSpec := todoDoneExitAnimation()
	hold := newTodoDoneHold()
	ui.OnCleanup(hold.stop)

	initSt := ui.Untrack(stateMemo.Get)
	initAlpha := float32(0)
	if initSt.visible {
		initAlpha = 1
	}
	alphaAnim := ui.NewAnimated(initAlpha, enterSpec)
	offsetYAnim := ui.NewAnimated(float32(0), enterSpec)

	listMaxH := func() float32 {
		sh := float32(0)
		if stageHeightFn != nil {
			sh = stageHeightFn()
		}
		frac := statewf.TodoCardListVHFraction
		if envOpenFn != nil && !envOpenFn() {
			frac = 0.56
		}
		return statewf.ClampTodoListMaxH(sh, sh*frac-statewf.TodoCardChromeHeight)
	}

	firstVisWatch := true
	ui.Watch(stateMemo.Get, func(cur, prev rightPlanState) {
		if firstVisWatch {
			firstVisWatch = false
			return
		}
		sameSess := prev.sv != nil && cur.sv != nil && (cur.sv == prev.sv || (cur.sid != "" && cur.sid == prev.sid))
		if cur.visible {
			hold.stop()
			hold.clearSnap()
			if !prev.visible {
				if ui.Untrack(readRed) {
					alphaAnim.Jump(1)
					offsetYAnim.Jump(0)
				} else {
					alphaAnim.Jump(0)
					offsetYAnim.Jump(rightPlanEnterOffsetY)
					alphaAnim.Animate(1, enterSpec)
					offsetYAnim.Animate(0, enterSpec)
				}
			} else if alphaAnim.Peek() < 0.99 {
				alphaAnim.Jump(1)
				offsetYAnim.Jump(0)
			}
			return
		}
		if !prev.visible {
			if !sameSess && hold.holding.Peek() {
				hold.stop()
				hold.clearSnap()
				alphaAnim.Jump(0)
				offsetYAnim.Jump(0)
			}
			return
		}
		// 因为隐藏后 Snapshot 将短路返回冻结快照，所以必须先刷新时间线缓存，确保最后一步耗时写入 TodoCache。
		var tl statewf.TodoTimelineSnap
		if prev.sv != nil {
			tl = ExtractSessionTodoTimelineCached(a, prev.sv)
		}
		completed := sameSess && isSessionPlanCompleted(a, prev.planKey, tl) &&
			ui.Untrack(func() bool { return !HasVisiblePlanCard(a, prev.sv, prev.planKey) && !HasOpenSessionTodos(a, prev.sv) })
		if completed && !ui.Untrack(readRed) && prev.sv != nil {
			doneSnap := ui.Untrack(func() agentplan.Snapshot {
				return buildAgentPlanSnapshot(a, prev.sv, tl, resolveTodoStepState(prev.sv), listMaxH(), true, readMsgs())
			})
			alphaAnim.Jump(1)
			offsetYAnim.Jump(0)
			hold.start(c, doneSnap, func() {
				offsetYAnim.Jump(0)
				if ui.Untrack(readRed) {
					alphaAnim.Jump(0)
					return
				}
				alphaAnim.Animate(0, doneExitSpec)
			})
			return
		}
		hold.stop()
		hold.clearSnap()
		if ui.Untrack(readRed) {
			alphaAnim.Jump(0)
			offsetYAnim.Jump(0)
			return
		}
		offsetYAnim.Jump(0)
		alphaAnim.Animate(0, exitSpec)
	})

	mountedMemo := ui.NewMemo(func() bool {
		return stateMemo.Get().visible || hold.holding.Get() || alphaAnim.Get() > 0.005
	})

	var lastActiveSnap agentplan.Snapshot
	hasLastActiveSnap := false
	if envState != nil {
		firstRightMount := true
		ui.Watch(mountedMemo.Get, func(on, _ bool) {
			if firstRightMount {
				firstRightMount = false
				if on {
					c.Post(func() { envState.SetRightPlanAlive(ui.Untrack(mountedMemo.Get)) })
				}
				return
			}
			envState.SetRightPlanAlive(on)
			if !on {
				envState.RightPlanHeight = 0
			}
		})
		ui.OnCleanup(func() {
			envState.SetRightPlanAlive(false)
			envState.RightPlanHeight = 0
		})
	}

	ui.Show(mountedMemo, func() {
		slot := ui.Box().Key("todo-dock-slot").Style(
			s.Width(s.Fill), s.Shrink(0),
			ui.LiveOpacity(alphaAnim),
			ui.LivePose(func() s.Transform {
				if y := offsetYAnim.Get(); y > 0.05 || y < -0.05 {
					return s.Transform{Y: y}
				}
				return s.Transform{}
			}),
		).IgnoreInput(func() bool { return !stateMemo.Get().visible })
		if cp != nil {
			slot.Ref(&cp.RightPlanHandle)
		}
		slotSize := slot.Size()
		ui.Watch(slotSize.Get, func(sz, _ ui.Size) {
			if envState != nil {
				envState.RightPlanHeight = sz.Height
			}
		})
		ui.OnCleanup(func() {
			if envState != nil {
				envState.RightPlanHeight = 0
			}
		})

		slot.Children(func() {
			curInit := ui.Untrack(stateMemo.Get)
			initialOpen, exists := a.AgentRuntime.Workflow.TodoOpen[curInit.sid]
			if !exists {
				initialOpen = true
			}
			openSig := ui.NewSignal(initialOpen)
			scrollSt := ui.NewScrollState()
			firstSIDWatch := true
			ui.Watch(func() string { return stateMemo.Get().sid }, func(nextSID, _ string) {
				if firstSIDWatch {
					firstSIDWatch = false
					return
				}
				if nextSID == "" {
					return
				}
				nextOpen, ok := a.AgentRuntime.Workflow.TodoOpen[nextSID]
				if !ok {
					nextOpen = true
				}
				openSig.Set(nextOpen)
				scrollSt.ScrollTo(0, 0)
			})
			readCur := func() (*state.SessionView, string, string) {
				st := ui.Untrack(stateMemo.Get)
				return st.sv, st.sid, st.planKey
			}
			readModel := func() (string, string) {
				sv, _, pk := readCur()
				if st := plans.Get(pk); st != nil && st.Plan != nil && strings.TrimSpace(st.Plan.ModelName) != "" {
					return st.Plan.ProviderID, st.Plan.ModelName
				}
				tl := ExtractSessionTodoTimelineCached(a, sv)
				return tl.ModelID, tl.ModelName
			}
			agentplan.Card(agentplan.Options{
				Key:           "todo-dock-card",
				Floating:      true,
				HoldCompleted: true,
				Open:          openSig,
				ScrollState:   scrollSt,
				Labels:        func() agentplan.Labels { return buildAgentPlanLabels(readMsgs()) },
				Hooks:         buildAgentPlanHooks("dock", readModel, readRed),
				HideFooterActions: func() bool {
					return a.AgentRuntime.Workflow.IsPlanPanelDraftOpen(stateMemo.Get().planKey)
				},
				Snapshot: func() agentplan.Snapshot {
					st := stateMemo.Get()
					_ = hold.rev.Get()
					if !st.visible {
						if hold.hasSnap {
							return hold.snap
						}
						if hasLastActiveSnap {
							return lastActiveSnap
						}
					}
					if st.sv == nil {
						return lastActiveSnap
					}
					// stateMemo 仅返回 4 个标量字段且会被 ui.NewMemo 等值去重，同会话推进期间 visible 恒为 true，
					// 必须显式订阅对话/浮层与计划信号，避免右侧待办卡冻结在初始进度直到全完成才瞬跳。
					watchAppDomains(a, kit.DomainSettings, kit.DomainChat, kit.DomainOverlays)
					if st.planKey != "" {
						_ = plans.SessionSignal(st.planKey).Get()
					}
					sn := buildAgentPlanSnapshot(a, st.sv, ExtractSessionTodoTimelineCached(a, st.sv), resolveTodoStepState(st.sv), listMaxH(), true, readMsgs())
					lastActiveSnap = sn
					hasLastActiveSnap = true
					return sn
				},
				Callbacks: buildDynamicUnifiedPlanCallbacks(a, h.orEmpty(), readCur),
			})
		})
	})
}
