// todo_card.go 实现统一计划与待办清单的严格互斥落位装配层，委托 L2 agentplan.Card 常驻渲染、
// 同实例原地无缝变形（Draft ↔ Reviewing ↔ Running ↔ Paused），全部完成后自动平滑退场消失且不联动右侧计划栏。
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
	"plume/internal/core/agent/workflow"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/agentplan"
	"plume/internal/ui/tokens/theme"
)

const (
	// TodoFloatMinColumnWidth 对话列宽达到 772px（320+32+420）时旧待办卡片右上角悬浮，窄于此宽度回落至输入框上方。
	TodoFloatMinColumnWidth float32 = 772
	todoCardTranscriptMaxH  float32 = 420
	todoEnterOffsetY        float32 = 8
)

// attachTodoEnterEffect 仅在同一会话从无待办变为有待办时播放纯 GPU Y(+8→0) + Opacity(0→1) 入场，零 Scale、零离屏 clipMasker。
func attachTodoEnterEffect(card ui.Element, mst *todoCardMotionState, reduced bool) {
	if mst == nil || !mst.pendingAppear || reduced {
		if mst != nil {
			mst.pendingAppear = false
		}
		return
	}
	mst.pendingAppear = false
	enterSpec := ui.Animation{Duration: theme.CardEnterDuration, Ease: theme.EasePlumeOut}
	prog := ui.NewAnimated(0, enterSpec)
	prog.Animate(1, enterSpec)
	card.Style(ui.LiveOpacity(prog), ui.LivePose(func() s.Transform {
		if k := prog.Get(); k < 0.999 {
			return s.Transform{Y: todoEnterOffsetY * (1 - k)}
		}
		return s.Transform{}
	}))
}

func BuildFloatingTodoCardLive(a *state.App, h *Host, view *state.SessionView, colWidthFn, colHeightFn func() float32) {
	if a == nil {
		return
	}
	pal, renderPane, mst := theme.Reader(), a.CurrentWindow().RenderPane, &todoCardMotionState{}
	readRed := reducedReader(a, pal, false)
	a.AgentRuntime.Workflow.EnsureInit()
	planSig := a.AgentRuntime.Workflow.Plans.SessionSignal(planSessionKey(view, ""))
	snapMemo := ui.NewMemo(func() statewf.TodoFloatGeom {
		watchAppDomains(a, kit.DomainSettings, kit.DomainChat, kit.DomainOverlays, kit.DomainLayout)
		_ = planSig.Get()
		envState, cw, ch := a.EnvCardStateFor(renderPane), float32(0), float32(0)
		if colWidthFn != nil {
			cw = colWidthFn()
		}
		if colHeightFn != nil {
			ch = colHeightFn()
		}
		if HasActiveUnifiedPlan(a, view, "") || ResolveTodoPlacement(a, envState != nil && envState.DockedActive, cw) != TodoPlacementFloating {
			return statewf.TodoFloatGeom{}
		}
		sid := ""
		if view != nil {
			sid = view.UiKey()
		}
		if !workflow.HasOpenTodos(ExtractSessionTodosCached(a, view)) {
			mst.recordEmpty(sid)
			return statewf.TodoFloatGeom{}
		}
		mst.recordVisible(sid)
		if envState != nil {
			return statewf.ComputeFloatingTodoGeom(envState.OverlayVisible, envState.LastCardHeight, sid, ch)
		}
		return statewf.ComputeFloatingTodoGeom(false, 0, sid, ch)
	})
	ui.Box().Key("todo-float-slot").Style(s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0), s.ZIndex(24)).PassThrough(true).Children(func() {
		ui.Show(func() bool { return snapMemo.Get().Visible }, func() {
			posAnim := ui.Animation{Duration: theme.CardEnterDuration, Ease: anim.EasePlumeOut}
			curTop := anim.AnimateToOrJump(func() float32 { return snapMemo.Get().Top }, posAnim, readRed)
			curRight := anim.AnimateToOrJump(func() float32 { return snapMemo.Get().Right }, posAnim, readRed)
			curW := anim.AnimateToOrJump(func() float32 { return snapMemo.Get().Width }, posAnim, readRed)
			ui.Box().Key("todo-float-anchor").Style(
				s.Position(s.Absolute), s.ZIndex(24),
				s.Top(func() s.Length { return s.Px(curTop.Get()) }),
				s.Right(func() s.Length { return s.Px(curRight.Get()) }),
				s.Width(func() s.Length { return s.Px(curW.Get()) }),
			).Children(func() {
				buildTodoCardShell(a, h.orEmpty(), view, mst, nil, nil, true, true, func() float32 { return snapMemo.Get().ListMaxH })
			})
		})
	})
}

func BuildDockedTodoCard(a *state.App, h *Host, view *state.SessionView, stageHeight float32) {
	BuildDockedTodoCardLive(a, h, view, func() float32 { return stageHeight }, func() bool { return true })
}

// BuildDockedTodoCardLive 在宽屏右侧独立栏（环境卡片正下方）渲染执行/暂停态统一计划或旧待办清单，
// 支持实时响应环境卡展开/收起高度协调并可一键收起成紧凑摘要条。
func BuildDockedTodoCardLive(a *state.App, h *Host, view *state.SessionView, stageHeightFn func() float32, envOpenFn func() bool) {
	if a == nil {
		return
	}
	allow := func() bool { return HasRightDockedPlan(a, view, "") }
	buildTodoSlot(a, h, view, &todoCardMotionState{}, "todo-dock-slot", true, true, true, allow, func() float32 {
		sh := float32(0)
		if stageHeightFn != nil {
			sh = stageHeightFn()
		}
		frac := statewf.TodoCardListVHFraction
		if envOpenFn != nil && !envOpenFn() {
			frac = 0.56
		}
		return statewf.ClampTodoListMaxH(sh, sh*frac-statewf.TodoCardChromeHeight)
	})
}

func BuildInlineTodoCardLive(a *state.App, h *Host, view *state.SessionView, colWidthFn func() float32, suppressedFn func() bool) {
	if a == nil {
		return
	}
	renderPane, winSize := a.CurrentWindow().RenderPane, ui.Current().Size()
	buildTodoSlot(a, h, view, &todoCardMotionState{}, "todo-inline-slot", false, false, false, func() bool {
		_, _ = a.Signals.Watch(kit.DomainLayout), a.Signals.Watch(kit.DomainOverlays)
		envState := a.EnvCardStateFor(renderPane)
		if envState != nil {
			_ = envState.Version()
			if envState.IsRightPlanDocked() || envState.IsRightPlanAlive() {
				return false
			}
		}
		if HasActiveUnifiedPlan(a, view, "") || (suppressedFn != nil && suppressedFn()) {
			return false
		}
		cw := float32(0)
		if colWidthFn != nil {
			cw = colWidthFn()
		}
		return ResolveTodoPlacement(a, envState != nil && envState.DockedActive, cw) == TodoPlacementInline
	}, func() float32 { return statewf.ClampTodoListMaxH(winSize.Get().Height, statewf.TodoCardListMaxHeight) })
}

// BuildDockedComposerPlanLive 在底部输入框正上方专属停靠区常驻渲染执行/暂停/收起态统一计划卡片（完成后自动平滑消失）。
// 宽屏右侧独立栏承接计划卡或审批/提问浮卡占用输入区上方槽位时单帧让位，关闭或缩窄后无缝回落至此停靠区。
func BuildDockedComposerPlanLive(a *state.App, h *Host, view *state.SessionView, suppressedFn func() bool) {
	if a == nil || view == nil {
		return
	}
	renderPane, winSize := a.CurrentWindow().RenderPane, ui.Current().Size()
	buildTodoSlot(a, h, view, &todoCardMotionState{}, "todo-composer-dock-slot", false, false, true, func() bool {
		_, _ = a.Signals.Watch(kit.DomainLayout), a.Signals.Watch(kit.DomainOverlays)
		if suppressedFn != nil && suppressedFn() {
			return false
		}
		envState := a.EnvCardStateFor(renderPane)
		if envState != nil {
			_ = envState.Version()
			if envState.IsRightPlanDocked() || envState.IsRightPlanAlive() {
				return false
			}
		}
		curWin := a.CurrentWindow()
		prev := curWin.RenderPane
		curWin.RenderPane = renderPane
		ok := HasDockedComposerPlan(a, view, planSessionKey(view, ""))
		curWin.RenderPane = prev
		return ok
	}, func() float32 { return statewf.ClampTodoListMaxH(winSize.Get().Height, statewf.TodoCardListMaxHeight) })
}

// BuildTranscriptTodoCard 在对话流上下文区常驻渲染 Draft/Reviewing 草案或用户偏好嵌入的未完成计划卡片（完成后自动平滑消失）。
func BuildTranscriptTodoCard(a *state.App, h *Host, view *state.SessionView) {
	if a == nil || view == nil {
		return
	}
	buildTodoSlot(a, h, view, &todoCardMotionState{}, "todo-transcript-slot", false, false, true, func() bool {
		return ShouldEmbedPlanInTranscript(a, view, planSessionKey(view, ""))
	}, func() float32 { return todoCardTranscriptMaxH })
}

func buildTodoSlot(
	a *state.App, h *Host, view *state.SessionView, mst *todoCardMotionState,
	slotKey string, floating, compactHint, unified bool, allowed func() bool, listMaxH func() float32,
) {
	c, pal, renderPane := ui.Current(), theme.Reader(), a.CurrentWindow().RenderPane
	readRed, readMsgs := reducedReader(a, pal, false), localeMsgsReader(c, locales.Messages{})
	readPaneSID := func() string {
		if renderPane != nil {
			if renderPane.SessionID != "" {
				return renderPane.SessionID
			}
			if !renderPane.IsPrimary() || a.Composer.Panes.IsSplit() {
				return ""
			}
		}
		return a.CurrentID
	}
	readPaneView := func() *state.SessionView {
		if renderPane != nil {
			return a.ViewForPane(renderPane)
		}
		return a.CurrentView()
	}
	initPaneSID := readPaneSID()
	trackByView := view != nil && readPaneView() == view
	sessionSwitched := func() bool {
		if trackByView {
			return readPaneView() != view
		}
		return readPaneSID() != initPaneSID
	}
	a.AgentRuntime.Workflow.EnsureInit()
	plans := a.AgentRuntime.Workflow.Plans
	visibleMemo := ui.NewMemo(func() bool {
		watchAppDomains(a, kit.DomainSettings, kit.DomainChat)
		_ = plans.SessionSignal(planSessionKey(view, "")).Get()
		if unified {
			_ = a.Signals.Watch(kit.DomainOverlays)
		}
		if sessionSwitched() {
			return false
		}
		sid := ""
		if view != nil {
			sid = view.UiKey()
		}
		if !allowed() || (!unified && !workflow.HasOpenTodos(ExtractSessionTodosCached(a, view))) {
			mst.recordEmpty(sid)
			return false
		}
		mst.recordVisible(sid)
		return true
	})

	exitSpec := todoSlotExitAnimation()
	hold := newTodoDoneHold()
	ui.OnCleanup(hold.stop)
	initVis := float32(0)
	if ui.Untrack(visibleMemo.Get) {
		initVis = 1
	}
	exitProg := ui.NewAnimated(initVis, exitSpec)
	isComposerSlot, isTranscriptSlot := slotKey == "todo-composer-dock-slot", slotKey == "todo-transcript-slot"
	envState := a.EnvCardStateFor(renderPane)
	firstVis := true
	ui.Watch(visibleMemo.Get, func(nowVis, _ bool) {
		if firstVis {
			firstVis = false
			return
		}
		if nowVis {
			hold.stop()
			hold.clearSnap()
			if isComposerSlot && !sessionSwitched() && !ui.Untrack(readRed) && renderPane != nil {
				if ho := renderPane.EnsurePanelHandover().Peek(); ho.Active && ho.PanelOpen {
					exitProg.Animate(1, ui.Animation{Duration: 160 * time.Millisecond, Ease: anim.EasePlumeOut, NonMotion: true})
					return
				}
			}
			exitProg.Jump(1)
			return
		}
		// 同会话离开活跃态时先刷新时间线缓存，确保最后一步 doneAt 与 DurationSec 落入 TodoCache。
		var tl statewf.TodoTimelineSnap
		switched := sessionSwitched()
		if !switched && view != nil {
			tl = ExtractSessionTodoTimelineCached(a, view)
		}
		if isComposerSlot && !switched && !ui.Untrack(readRed) && envState != nil && envState.RightPlanDocked && renderPane != nil {
			if ho := renderPane.EnsurePanelHandover().Peek(); ho.Active && ho.CurPanelW > 0.5 {
				hold.stop()
				hold.clearSnap()
				exitProg.Animate(0, ui.Animation{Duration: 120 * time.Millisecond, Ease: anim.EasePlumeOut, NonMotion: true})
				return
			}
		}
		if switched || ui.Untrack(readRed) || ui.Untrack(func() bool { return HasVisiblePlanCard(a, view, "") || HasOpenSessionTodos(a, view) }) {
			hold.stop()
			hold.clearSnap()
			exitProg.Jump(0)
			return
		}
		doneSnap := ui.Untrack(func() agentplan.Snapshot {
			maxH := float32(0)
			if listMaxH != nil {
				maxH = listMaxH()
			}
			return buildAgentPlanSnapshot(a, view, tl, resolveTodoStepState(view), maxH, compactHint, readMsgs())
		})
		exitProg.Jump(1)
		hold.start(c, doneSnap, func() {
			if sessionSwitched() || ui.Untrack(readRed) {
				exitProg.Jump(0)
				return
			}
			exitProg.Animate(0, exitSpec)
		})
	})
	mountedMemo := ui.NewMemo(func() bool {
		watchAppDomains(a, kit.DomainChat)
		return !sessionSwitched() && (visibleMemo.Get() || hold.holding.Get() || exitProg.Get() > 0.005)
	})
	watchMount := func(set func(bool)) {
		first := true
		ui.Watch(mountedMemo.Get, func(on, _ bool) {
			if !on {
				hold.stop()
			}
			if first {
				first = false
				if on && c != nil {
					c.Post(func() { set(ui.Untrack(mountedMemo.Get)) })
				}
				return
			}
			set(on)
		})
		ui.OnCleanup(func() { set(false) })
	}
	if isComposerSlot && envState != nil {
		watchMount(envState.SetComposerPlanAlive)
	} else if isTranscriptSlot && view != nil {
		uk := view.UiKey()
		watchMount(func(on bool) { a.AgentRuntime.Workflow.SetTranscriptPlanAlive(uk, on) })
	} else {
		watchMount(func(bool) {})
	}
	ui.Show(mountedMemo, func() {
		clip := ui.Box().Key(slotKey).Style(
			s.Width(s.Fill), s.Shrink(0),
			ui.LiveOpacity(func() float32 { return todoExitOpacity(exitProg.Get()) }),
			ui.LivePose(func() s.Transform { return s.Transform{Y: todoExitOffsetY(exitProg.Get())} }),
		)
		var innerSize ui.Reader[ui.Size]
		var lastInnerH float32
		clip.Children(func() {
			inner := ui.Box().Key(slotKey+"-inner").Style(
				s.Width(s.Fill), s.Shrink(0),
				s.When(func() bool { return exitProg.Get() < todoExitFadeFloor },
					s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0),
				),
			).IgnoreInput(func() bool { return !visibleMemo.Get() })
			innerSize = inner.Size()
			inner.Children(func() {
				buildTodoCardShell(a, h.orEmpty(), view, mst, visibleMemo, hold, floating, compactHint, listMaxH)
			})
		})
		clip.Style(s.Dynamic(func() s.Attr {
			g := exitProg.Get()
			if g >= todoExitFadeFloor {
				if h := innerSize.Peek().Height; h > 0 {
					lastInnerH = h
				}
				return s.Attr{}
			}
			baseH := max(innerSize.Get().Height, lastInnerH)
			return s.Of(
				s.Overflow(s.ClipY),
				s.Height(max(float32(0), todoExitHeightFrac(g)*baseH)),
			)
		}))
	})
}

// shouldDefaultOpenPlan 仅在 Draft/Reviewing 草案审核态返回 true，驱动外层默认展开。
func shouldDefaultOpenPlan(a *state.App, view *state.SessionView, planKey string) bool {
	return isPlanDraftPhase(a, view, planKey)
}

// buildTodoCardShell 挂载常驻 agentplan.Card，内部响应 Runtime.Plans 与会话信号局部增量更新，彻底消除整卡销毁重建。
func buildTodoCardShell(
	a *state.App, h *Host, view *state.SessionView, mst *todoCardMotionState,
	visibleMemo *ui.Memo[bool], hold *todoDoneHold, floating, compactHint bool, listMaxHFn func() float32,
) {
	if view == nil {
		return
	}
	c, pal, sid := ui.Current(), theme.Reader(), view.UiKey()
	readRed, readMsgs := reducedReader(a, pal, false), localeMsgsReader(c, locales.Messages{})
	a.AgentRuntime.Workflow.EnsureInit()
	plans := a.AgentRuntime.Workflow.Plans
	initialOpen, exists := a.AgentRuntime.Workflow.TodoOpen[sid]
	if !exists {
		initialOpen = true
	}
	openSig, scrollSt := ui.NewSignal(initialOpen), ui.NewScrollState()
	firstOpenWatch := true
	ui.Watch(openSig.Get, func(nowOpen, wasOpen bool) {
		if firstOpenWatch {
			firstOpenWatch = false
			return
		}
		if nowOpen && !wasOpen {
			scrollSt.ScrollTo(0, 0)
		}
	})
	firstDraftWatch := true
	ui.Watch(func() bool {
		pk := planSessionKey(view, "")
		_, _ = a.Signals.Watch(kit.DomainOverlays), plans.SessionSignal(pk).Get()
		return shouldDefaultOpenPlan(a, view, pk)
	}, func(nowOpen, wasOpen bool) {
		if firstDraftWatch {
			firstDraftWatch = false
			return
		}
		if nowOpen && !wasOpen {
			if _, userSet := a.AgentRuntime.Workflow.TodoOpen[sid]; !userSet {
				openSig.Set(true)
			}
		}
	})
	readModel := func() (string, string) {
		if st := plans.Get(planSessionKey(view, "")); st != nil && st.Plan != nil && strings.TrimSpace(st.Plan.ModelName) != "" {
			return st.Plan.ProviderID, st.Plan.ModelName
		}
		tl := ExtractSessionTodoTimelineCached(a, view)
		return tl.ModelID, tl.ModelName
	}
	var lastActiveSnap agentplan.Snapshot
	hasLastActiveSnap := false
	card := agentplan.Card(agentplan.Options{
		Key:           "todo-card-" + sid,
		Floating:      floating,
		HoldCompleted: hold != nil,
		Open:          openSig,
		ScrollState:   scrollSt,
		Labels:        func() agentplan.Labels { return buildAgentPlanLabels(readMsgs()) },
		Hooks:         buildAgentPlanHooks(sid, readModel, readRed),
		HideFooterActions: func() bool {
			return a.AgentRuntime.Workflow.IsPlanPanelDraftOpen(planSessionKey(view, ""))
		},
		Snapshot: func() agentplan.Snapshot {
			watchAppDomains(a, kit.DomainChat, kit.DomainOverlays)
			_ = plans.SessionSignal(planSessionKey(view, "")).Get()
			if hold != nil {
				_ = hold.rev.Get()
			}
			if visibleMemo != nil && !visibleMemo.Get() {
				if hold != nil && hold.hasSnap {
					return hold.snap
				}
				if hasLastActiveSnap {
					return lastActiveSnap
				}
			}
			maxH := float32(0)
			if listMaxHFn != nil {
				maxH = listMaxHFn()
			}
			sn := buildAgentPlanSnapshot(a, view, ExtractSessionTodoTimelineCached(a, view), resolveTodoStepState(view), maxH, compactHint, readMsgs())
			lastActiveSnap = sn
			hasLastActiveSnap = true
			return sn
		},
		Callbacks: buildDynamicUnifiedPlanCallbacks(a, h, func() (*state.SessionView, string, string) {
			return view, sid, planSessionKey(view, "")
		}),
	})
	attachTodoEnterEffect(card, mst, ui.Untrack(readRed))
}
