// chat.go 负责对话主窗格装配、流式跟底平滑滚动状态机与回到底部控制。
package transcript

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

const (
	backToLatestThreshold    float32 = 160 // 距底超过 160px 才显回到底部按钮
	transcriptBottomInset    float32 = 60  // 32px 按钮 + 16px 底距 + 12px 呼吸净空，避免压住最末交付行
	timeSeparatorPause               = 30 * time.Minute
	questionNavLimit                 = 15
	bubbleFoldAt                     = 14
	bubbleFoldTo                     = 10
	SelectionDoubleClickWait         = 320 * time.Millisecond
	selectionQuoteGap        float32 = 6
	TranscriptHoldDuration           = 900 * time.Millisecond
	followFlowTauMs                  = 800.0
	followChaseLag                   = 36.0
	followChaseMax                   = 200.0
	followTauMinMs                   = 11.0
	followTauMaxMs                   = 60.0
	followBoost                      = 900.0
	FollowDurMin                     = 110 * time.Millisecond
	FollowDurMax                     = 440 * time.Millisecond
)

func updateSessionFollowAnimation(vp *state.TranscriptViewport, now time.Time) *ui.Animation {
	f := &vp.FollowFlow
	maxY, curY := kit.ScrollMaxY(vp.ScrollState), kit.ScrollY(vp.ScrollState)
	grew := float64(maxY - f.LastMaxY)
	if f.At.IsZero() {
		f.At, f.Since = now, now
	}
	dtMs := max(0.0, float64(now.Sub(f.At))/float64(time.Millisecond))
	kept, added := f.Amount*math.Exp(-dtMs/followFlowTauMs), 0.0
	if f.LastMaxY > 0 && grew >= 1 {
		added = min(grew, followChaseMax)
	}
	if added > 0 && kept < 1 {
		f.Since = now
	}
	f.Amount, f.At, f.LastMaxY = kept+added, now, maxY
	elapsedMs := max(150.0, float64(now.Sub(f.Since))/float64(time.Millisecond))
	rate, lag := f.Amount/(followFlowTauMs*(1-math.Exp(-elapsedMs/followFlowTauMs))), max(0.0, float64(maxY-curY))
	omega := min(1.0/followTauMinMs, max(1.0/followTauMaxMs, (3.0*rate)/followChaseLag, (lag-followChaseLag*0.5)/followBoost))
	dur := min(FollowDurMax, max(FollowDurMin, time.Duration(math.Round((2*math.Pi*1.15)/omega/10.0)*10.0)*time.Millisecond))
	f.Anim = ui.Animation{Spring: ui.SpringOptions{Duration: dur}}
	if !f.ChaseAt.IsZero() {
		if age := now.Sub(f.ChaseAt); age <= 300*time.Millisecond {
			wFlow := (2 * math.Pi) / dur.Seconds()
			w := max(wFlow, 2*f.ChaseOmega*1000)
			if age > 100*time.Millisecond {
				w += (wFlow - w) * float64(age-100*time.Millisecond) / float64(200*time.Millisecond)
			}
			f.Anim = ui.Animation{Spring: ui.SpringOptions{Stiffness: w * w, Damping: 2 * w}}
		}
	}
	return &f.Anim
}

type chatPaneStageKey struct {
	mode       uint8 // 0=loading, 1=empty, 2=chat
	sessionKey string
	hasView    bool
}

func (a *view) paneInitialWidth(cp *pane.ChatPane, fallback float32) float32 {
	if cp.StageW > 0 {
		return cp.StageW
	}
	if cp.IsPrimary() && !a.composer.Panes.IsSplit() && a.chatSplit.StageW > 0 {
		return a.chatSplit.StageW
	}
	if cp.PaneRect.W > 0 {
		return cp.PaneRect.W
	}
	return fallback
}

// buildChatPaneFor 为目标 ChatPane 渲染对话卡片：单/双屏空态进欢迎页，子会话模式跳过欢迎大卡直接进对话与输入框。
func (a *view) buildChatPaneFor(cp *pane.ChatPane) {
	if cp == nil {
		if cp = a.activePane(); cp == nil {
			cp = pane.NewChatPane(pane.PrimaryID, pane.ModeFull)
		}
	}
	c, pal := ui.Current(), theme.Reader()
	readMsgs := localeMsgsReader(c)
	isChild := cp.Mode == pane.ModeChild
	isPopout := cp.IsPopout()
	isModalOpen := func() bool {
		if isPopout {
			return a.hasPopoutModalOpen(cp.ID)
		}
		return a.host.HasModalBackdropOpen != nil && a.host.HasModalBackdropOpen()
	}
	paneW := ui.NewSignal(a.paneInitialWidth(cp, 0))
	paneH := ui.NewSignal(cp.PaneRect.H)
	dragOver := ui.NewSignal(false)
	paneEl := ui.Column().Key(paneScopedKey(cp, "chat-pane")).Style(
		s.Grow(1),
		s.MinWidth(0),
		s.Height(s.Fill),
		s.Background(palShell(pal)),
	)
	cp.PaneHandle = paneEl
	if cp.IsPrimary() && !a.composer.Panes.IsSplit() {
		a.setChatPaneHandle(paneEl)
	}
	paneEl.DrawOver(func(_ *ui.Painter, r ui.Rect) {
		cp.PaneRect = r
		if r.W > 0 && cp.StageW <= 0 && math.Abs(float64(r.W-paneW.Peek())) > 0.5 {
			c.Post(func() { paneW.Set(r.W) })
		}
		if r.H > 0 && math.Abs(float64(r.H-paneH.Peek())) > 0.5 {
			c.Post(func() { paneH.Set(r.H) })
		}
	}).OnFileDragOver(func(over bool) { dragOver.Set(over && !isModalOpen()) }).OnFileDrop(func(files []string) {
		if dragOver.Set(false); isModalOpen() || len(files) == 0 {
			return
		}
		if !isChild && !isPopout {
			if win := a.windowForPane(cp); win != nil {
				win.SetConfirmTarget(cp.ID, cp.SessionID)
			}
			if a.host.FocusPane != nil {
				a.host.FocusPane(cp)
			}
			a.signals.Notify(kit.DomainComposer, kit.DomainOverlays)
		}
		if a.host.AttachFilePaths != nil {
			a.host.AttachFilePaths(cp, files)
		}
	})
	stageMemo := ui.NewMemo(func() chatPaneStageKey {
		a.watchDomains(kit.DomainChat, kit.DomainLayout)
		if cp.IsPrimary() && !a.composer.Panes.IsSplit() {
			a.ensurePanes()
		}
		sv, key := a.viewForPane(cp), ""
		if sv != nil {
			key = sv.UiKey()
		}
		switch {
		case (sv != nil && sv.Loading) || (isPopout && sv == nil):
			return chatPaneStageKey{mode: 0, sessionKey: key, hasView: sv != nil}
		case sv == nil || len(sv.Messages) == 0:
			return chatPaneStageKey{mode: 1, sessionKey: key, hasView: sv != nil}
		default:
			// mode==2 普通对话态跨会话复用舞台与底部输入框外壳，仅在内部按会话切换消息流与停靠槽，
			// 消除整棵 composer-card / richinput 销毁重建引发的闪烁、焦点重绑与首帧测量跳变。
			return chatPaneStageKey{mode: 2, hasView: true}
		}
	})

	paneEl.Children(func() {
		if !isChild && a.host.BuildBackdropLayer != nil {
			ui.DynamicOn(func() bool {
				return stageMemo.Get().mode == 2
			}, func(inChat bool) {
				scope := "new_chat"
				if inChat {
					scope = "in_chat"
				}
				ui.Box().Key(paneScopedKey(cp, "backdrop-host-"+scope)).Style(
					absFillStyles(s.ZIndex(-1))...,
				).IgnoreInput(true).Children(func() {
					a.host.BuildBackdropLayer(scope)
				})
			})
		}
		if !isChild {
			a.buildChatPaneBanners(cp, readMsgs, pal)
		}
		hasStageInit := false
		prevStageMode := uint8(0)
		prevStageKey := ""
		ui.DynamicOn(stageMemo.Get, func(sk chatPaneStageKey) {
			prevMode, prevKey := prevStageMode, prevStageKey
			wasInit := hasStageInit
			hasStageInit, prevStageMode, prevStageKey = true, sk.mode, sk.sessionKey
			switch sk.mode {
			case 0:
				a.buildEmptyPanePlaceholder(cp, isPopout, locales.WindowLoadingSession, pal)
				a.buildComposerFor(cp)
			case 1:
				if isChild || isPopout {
					a.buildEmptyPanePlaceholder(cp, isPopout, locales.WindowNoMessages, pal)
					a.buildComposerFor(cp)
				} else {
					animateWelcome := wasInit && (prevMode == 2 || (prevMode == 1 && sk.sessionKey != prevKey))
					a.buildWelcomeWithReveal(cp, animateWelcome, pal)
				}
			default:
				// 仅从欢迎页切入已有历史会话（paneSessionID 非空）时触发入场微升；
				// 欢迎页直接发送首条消息时草稿尚无正式 ID，保持气泡与布局零位移直出。
				curSID := paneSessionID(cp, a.viewForPane(cp))
				a.buildChatStageWithDock(cp, stageBuildOpts{
					isChild:      isChild,
					isPopout:     isPopout,
					enterOnMount: wasInit && prevMode == 1 && curSID != "",
				}, paneW, paneH, pal)
			}
		})
		ui.Show(dragOver, func() { BuildFileDropOverlay(paneScopedKey(cp, "chat-drop-overlay")) })
	})
}
func (a *view) buildEmptyPanePlaceholder(cp *pane.ChatPane, isPopout bool, textFn func() string, pal ui.Reader[theme.Palette]) {
	ui.Box().Key(paneScopedKey(cp, "transcript-wrap")).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		if isPopout {
			ui.Box().Style(s.Padding(16, 20)).Children(func() { ui.Text(textFn).Style(s.FontSize(13), s.TextColor(palFaint(pal))) })
		}
	})
}

func (a *view) buildChatPaneBanners(cp *pane.ChatPane, readMsgs func() locales.Messages, pal ui.Reader[theme.Palette]) {
	errMemo := ui.NewMemo(func() string {
		a.watchDomains(kit.DomainChat, kit.DomainOverlays)
		return a.getErrorText()
	})
	ui.Show(func() bool { return errMemo.Get() != "" }, func() {
		ui.Row().Key(paneScopedKey(cp, "error-banner")).Style(
			s.Width(s.Fill), s.Padding(8, 16), s.Gap(8), s.Align(s.Center),
			s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Danger.Alpha(0.10) })),
			theme.MotionAttr(motion.CollapseSpec()),
		).Children(func() {
			ui.Text(errMemo.Get).Style(s.FontSize(12.5), s.TextColor(palDanger(pal)), s.Grow(1), s.MinWidth(0)).Selectable()
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key: paneScopedKey(cp, "error-dismiss"), Tone: primitive.ToneBare,
				Radius: primitive.RadiusSM, Width: 22, Height: 22, Justify: s.Center,
				Label: func() string { return readMsgs().CommonDismissToast() },
				OnClick: func() {
					a.clearErrorText()
					a.signals.Notify(kit.DomainChat, kit.DomainOverlays)
				},
				Children: func(_ primitive.InteractiveState) {
					ui.Icon(icons.Close).Style(s.Width(12), s.Height(12), s.TextColor(palDanger(pal)))
				},
			})
		})
	})
	stewardMemo := ui.NewMemo(func() string {
		a.watchDomains(kit.DomainChat, kit.DomainPlugins)
		if st := a.agentRuntime.Steward; st.Active {
			if st.RelayNotice != "" {
				return st.RelayNotice
			}
			return readMsgs().StewardActiveNotice(st.DisplayName)
		}
		if summary, ok := a.findSession(paneSessionID(cp, a.currentView())); ok && summary.Steward != "" {
			return readMsgs().SessionStewardActiveNotice(summary.Steward)
		}
		return ""
	})
	ui.Show(func() bool { return stewardMemo.Get() != "" }, func() {
		ui.Row().Key(paneScopedKey(cp, "steward-active-banner")).Style(
			s.Width(s.Fill), s.Padding(8, 16), s.Gap(8), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
			theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
				return s.Of(s.Background(cur.Accent.Alpha(0.11)), s.BorderColor(cur.Accent.Alpha(0.28)))
			}),
			theme.MotionAttr(motion.CollapseSpec()),
		).Children(func() {
			ui.Icon(icons.ShieldCheck).Style(s.Width(14), s.Height(14), s.TextColor(palAccent(pal)), s.NoShrink(true))
			ui.Text(stewardMemo.Get).Style(s.FontSize(12.5), s.TextColor(palInk(pal)), s.Grow(1), s.MinWidth(0))
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key: paneScopedKey(cp, "steward-stop-btn"), Tone: primitive.ToneCard,
				Radius: primitive.RadiusSM, Height: 24, Padding: s.Padding(0, 10), Justify: s.Center,
				Label: func() string { return readMsgs().StewardStopButton() },
				OnClick: func() {
					if a.agentRuntime.Steward.Active && a.host.StopSteward != nil {
						a.host.StopSteward()
					} else if summary, ok := a.findSession(paneSessionID(cp, a.currentView())); ok && summary.Steward != "" && a.host.StopSessionSteward != nil {
						a.host.StopSessionSteward(summary.ID)
					}
				},
				Children: func(_ primitive.InteractiveState) {
					ui.Text(func() string { return readMsgs().StewardStopButton() }).Style(s.FontSize(12), s.FontWeight(theme.WeightMedium), s.TextColor(palInk(pal)))
				},
			})
		})
	})
	a.buildMemoryUpdateHintBanner(cp, readMsgs)
}

type stageSessionKey struct {
	sv         *state.SessionView
	sid        string
	sessionKey string
}

type stageBuildOpts struct {
	isChild      bool
	isPopout     bool
	enterOnMount bool
}

func (a *view) buildChatStageWithDock(cp *pane.ChatPane, opts stageBuildOpts, paneW, paneH *ui.Signal[float32], pal ui.Reader[theme.Palette]) {
	isChild, isPopout := opts.isChild, opts.isPopout
	c := ui.Current()
	readRed := a.reducedReader(pal)
	stageWSig := cp.EnsureStageW()
	epochSig := cp.EnsureSessionEpoch()
	sessionMemo := ui.NewMemo(func() stageSessionKey {
		a.watchDomains(kit.DomainChat, kit.DomainLayout)
		sv := a.viewForPane(cp)
		sk := ""
		if sv != nil {
			sk = sv.UiKey()
		}
		return stageSessionKey{sv: sv, sid: paneSessionID(cp, sv), sessionKey: sk}
	})
	initSess := ui.Untrack(sessionMemo.Get)
	lastStageSID := initSess.sid
	lastSeenEpoch := epochSig.Peek()
	firstSessWatch := true
	ui.Watch(sessionMemo.Get, func(cur, _ stageSessionKey) {
		if firstSessWatch {
			firstSessWatch = false
			return
		}
		if cur.sid != lastStageSID {
			lastStageSID = cur.sid
			if epochSig.Peek() == lastSeenEpoch {
				cp.BumpSessionEpoch()
			}
			lastSeenEpoch = epochSig.Peek()
		}
	})
	readRawW := func() float32 {
		a.watchDomains(kit.DomainLayout, kit.DomainPanel)
		_ = stageWSig.Get()
		if cp.StageW > 0 {
			return cp.StageW
		}
		useSplitStageW := cp.IsPrimary() && !a.composer.Panes.IsSplit()
		if useSplitStageW && a.chatSplit.StageW > 0 {
			return a.chatSplit.StageW
		}
		if w := paneW.Get(); w > 0 {
			return w
		}
		return a.paneInitialWidth(cp, 0)
	}
	envState := a.envCardStateFor(cp)
	panelHandoverSig := cp.EnsurePanelHandover()
	readDockJudgeW := func() float32 {
		if !isChild && !isPopout && !a.composer.Panes.IsSplit() && panelHandoverSig != nil {
			if ho := panelHandoverSig.Get(); ho.Active && ho.TargetStageW > 0 {
				return ho.TargetStageW
			}
		}
		return readRawW()
	}
	ownsEnvMemo := ui.NewMemo(func() bool {
		a.watchDomains(kit.DomainLayout, kit.DomainPanel)
		ap := a.activePane()
		return !isChild && envState != nil && (isPopout || !a.composer.Panes.IsSplit() || ap == nil || ap.ID == cp.ID)
	})
	canDockMemo := ui.NewMemo(func() bool { return ownsEnvMemo.Get() && envState.CanDockWidth(readDockJudgeW()) })
	firstWidthSync := true
	ui.Watch(readDockJudgeW, func(w, _ float32) {
		if ui.Untrack(ownsEnvMemo.Get) {
			if firstWidthSync {
				if _, changed := envState.SyncStageWidthQuiet(w); changed {
					if cur := ui.Current(); cur != nil {
						cur.Post(envState.Touch)
					}
				}
			} else {
				envState.SyncStageWidth(w)
			}
		}
		firstWidthSync = false
	})
	a.agentRuntime.Workflow.EnsureInit()
	envOpenMemo := ui.NewMemo(func() bool {
		a.watchDomains(kit.DomainSettings, kit.DomainOverlays, kit.DomainLayout)
		return canDockMemo.Get() && a.prefs.EnvironmentCardPrefs().Open
	})
	planDockWantMemo := ui.NewMemo(func() bool {
		a.watchDomains(kit.DomainSettings, kit.DomainChat, kit.DomainOverlays, kit.DomainLayout)
		sk := sessionMemo.Get()
		_ = a.agentRuntime.Workflow.Plans.SessionSignal(sk.sid).Get()
		return canDockMemo.Get() && sk.sv != nil && a.hasRightDockedPlan(sk.sv, "")
	})
	dockWantMemo := ui.NewMemo(func() bool {
		return envOpenMemo.Get() || planDockWantMemo.Get()
	})
	dockAnim := ui.Animation{Spring: ui.SpringOptions{Duration: 280 * time.Millisecond, Bounce: 0.04}}
	dockLayoutMemo := bindDockHandoverController(
		initSess.sid,
		func() string { return sessionMemo.Get().sid },
		ownsEnvMemo, canDockMemo, dockWantMemo,
		panelHandoverSig, envState, readRed, dockAnim,
	)
	curDockWMemo := ui.NewMemo(func() float32 { return dockLayoutMemo.Get().width })
	dockShownMemo := ui.NewMemo(func() bool { return ownsEnvMemo.Get() && dockLayoutMemo.Get().shellShown })
	dockContentShownMemo := ui.NewMemo(func() bool { return ownsEnvMemo.Get() && dockLayoutMemo.Get().contentShown })
	dockRevealMemo := ui.NewMemo(func() float32 { return dockLayoutMemo.Get().reveal })
	envDockedShownMemo := ui.NewMemo(func() bool {
		return ownsEnvMemo.Get() && (envOpenMemo.Get() || (!planDockWantMemo.Get() && dockContentShownMemo.Get()))
	})
	planDockedShownMemo := ui.NewMemo(func() bool { return ownsEnvMemo.Get() && planDockWantMemo.Get() })
	type dockFlagKey struct {
		sid   string
		shown bool
	}
	if envState != nil && ui.Untrack(ownsEnvMemo.Get) {
		if initSess.sid != "" {
			envState.ResetForSession(initSess.sid, a.paneCWD(cp, initSess.sv))
		}
		envState.InitRightPlanDocked(ui.Untrack(planDockedShownMemo.Get))
		envState.BindRightPlanDocked(planDockedShownMemo.Get)
		ui.OnCleanup(func() { envState.BindRightPlanDocked(nil) })
	}
	ui.Watch(func() dockFlagKey {
		return dockFlagKey{sid: sessionMemo.Get().sid, shown: envDockedShownMemo.Get()}
	}, func(cur, _ dockFlagKey) {
		if envState != nil && ui.Untrack(ownsEnvMemo.Get) {
			if cur.sid != "" {
				envState.ResetForSession(cur.sid, a.paneCWD(cp, sessionMemo.Peek().sv))
			}
			envState.DockedActive = cur.shown
		}
	})
	firstRightPlanWatch := true
	ui.Watch(func() dockFlagKey {
		return dockFlagKey{sid: sessionMemo.Get().sid, shown: planDockedShownMemo.Get()}
	}, func(cur, _ dockFlagKey) {
		if firstRightPlanWatch {
			firstRightPlanWatch = false
			if envState != nil && ui.Untrack(ownsEnvMemo.Get) {
				envState.RightPlanDocked = cur.shown
			}
			return
		}
		if envState != nil && ui.Untrack(ownsEnvMemo.Get) {
			if cur.sid != "" {
				envState.ResetForSession(cur.sid, a.paneCWD(cp, sessionMemo.Peek().sv))
			}
			// 同步推送响应式信号（非 Post 延后 1 帧），杜绝底部与右侧计划卡同帧双影。
			envState.SetRightPlanDocked(cur.shown)
		}
	})
	stage := ui.Box().Key(paneScopedKey(cp, "chat-stage-row")).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Height(s.Fill))
	stageSize := stage.Size()
	cp.FloatingApprovalHost = true
	_, _ = cp.EnsureComposerDockH(), cp.EnsureApprovalFloatH()
	ui.OnCleanup(func() { cp.FloatingApprovalHost = false })
	mainColTargetMemo := ui.NewMemo(func() float32 {
		rawW := readRawW()
		if rawW <= 0 {
			rawW = stageSize.Get().Width
		}
		if rawW <= 0 {
			return 0
		}
		return max(float32(0), rawW-curDockWMemo.Get())
	})
	initMainW := ui.Untrack(mainColTargetMemo.Get)
	if cp.MainColWidthSig == nil && initMainW > 0 {
		cp.MainColWidthSig = ui.NewSignal(initMainW)
	} else {
		cp.EnsureMainColWidth()
	}
	firstMainColWatch := true
	ui.Watch(mainColTargetMemo.Get, func(w, _ float32) {
		if firstMainColWatch {
			firstMainColWatch = false
			if w > 0 && math.Abs(float64(w-cp.EnsureMainColWidth().Peek())) > 0.5 {
				c.Post(func() {
					if next := ui.Untrack(mainColTargetMemo.Get); next > 0 {
						cp.SetMainColWidth(next)
					}
				})
			}
			return
		}
		if w > 0 {
			cp.SetMainColWidth(w)
		}
	})
	reveal := setupTranscriptReveal(cp, opts.enterOnMount, func() (string, *state.SessionView) {
		sk := sessionMemo.Get()
		return sk.sid, sk.sv
	}, a.sessions, readRed)
	stage.Children(func() {
		ui.Box().Key(paneScopedKey(cp, "transcript-reveal-clip")).Style(
			s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip),
		).Children(func() {
			ui.Box().Key(paneScopedKey(cp, "transcript-reveal-host")).Style(
				s.Width(s.Fill), s.Height(s.Fill),
				reveal.Attr(),
			).Children(func() {
				ui.DynamicOn(sessionMemo.Get, func(sk stageSessionKey) {
					if sk.sv != nil {
						a.buildTranscriptForWithDock(sk.sv, cp, curDockWMemo.Get, true)
					}
				})
			})
		})
		ui.Show(dockShownMemo.Get, func() {
			ui.Row().Key(paneScopedKey(cp, "env-dock-shell")).Style(
				s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.ZIndex(25),
				s.Width(func() s.Length { return s.Px(curDockWMemo.Get()) }), s.NoShrink(true), s.Align(s.Stretch),
				s.Dynamic(func() s.Attr {
					if dockRevealMemo.Get() < 0.999 {
						return s.Overflow(s.Clip)
					}
					return s.Attr{}
				}),
			).PassThrough(true).Children(func() {
				ui.Show(dockContentShownMemo.Get, func() {
					ui.Column().Key(paneScopedKey(cp, "env-dock-col")).Style(
						s.Width(envState.DockLaneWidth()), s.NoShrink(true), s.Height(s.Fill), s.Padding(12, 14, 12, 0), s.Gap(12),
						ui.LiveOpacity(dockRevealMemo),
						ui.LivePose(func() s.Transform {
							rev := dockRevealMemo.Get()
							if rev >= 0.999 {
								return s.Transform{}
							}
							return s.Transform{X: 8 * (1 - rev)}
						}),
					).PassThrough(true).IgnoreInput(func() bool { return !dockWantMemo.Get() }).Children(func() {
						ui.Show(envDockedShownMemo.Get, func() {
							if a.host.BuildEnvironmentCard != nil {
								curWin := a.currentWindow()
								pPrev := curWin.RenderPane
								curWin.RenderPane = cp
								a.host.BuildEnvironmentCard(ui.Untrack(sessionMemo.Get).sv, ui.Untrack(readDockJudgeW))
								curWin.RenderPane = pPrev
							}
						})
						curWin := a.currentWindow()
						pPrev := curWin.RenderPane
						curWin.RenderPane = cp
						a.buildDockedTodoCardForPane(cp, func() *state.SessionView {
							return sessionMemo.Get().sv
						}, func() float32 {
							return max(paneH.Get(), cp.PaneRect.H)
						}, envOpenMemo.Get)
						curWin.RenderPane = pPrev
					})
				})
			})
		})
		ui.Box().Key(paneScopedKey(cp, "composer-float-host")).Style(
			s.Position(s.Absolute),
			s.Left(0),
			s.Bottom(0),
			s.ZIndex(28),
			s.Right(func() s.Length { return s.Px(curDockWMemo.Get()) }),
		).PassThrough(true).Children(func() {
			curWin := a.currentWindow()
			prev := curWin.RenderPane
			curWin.RenderPane = cp
			a.buildComposerFor(cp)
			curWin.RenderPane = prev
		})
		a.buildFloatingApprovalOverlay(cp, curDockWMemo.Get)
	})
}

// BuildFileDropOverlay 绘制文件拖放悬停时的柔和蒙版与居中提示胶囊（供主对话窗格与子会话窗格复用）。
func BuildFileDropOverlay(key string) {
	pal := theme.Reader()
	ui.Box().Key(key).Style(
		absFillStyles(
			s.ZIndex(50),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color {
				return s.RGBA(0, 0, 0, 0.36).Mix(cur.Accent.Alpha(0.28), 0.22)
			})),
			theme.MotionAttr(motion.BackdropFadeSpec()),
		)...,
	).IgnoreInput(true).Children(func() {
		ui.Box().Style(s.Padding(7, 16), s.BorderWidth(1), s.Shadow(s.BoxShadow{Y: 8, Blur: 32, Color: s.RGBA(0, 0, 0, 0.35)}), theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RBtn), s.Background(cur.Accent.Mix(s.RGB(0, 0, 0), 0.28)), s.BorderColor(cur.Accent.Alpha(0.60)))
		})).Children(func() {
			ui.Text(locales.ChatDropToAttach).Style(s.FontSize(14), s.FontWeight(theme.WeightMedium), s.TextColor(s.RGB(255, 255, 255)))
		})
	})
}
func (a *view) returnToBottom(vp *state.TranscriptViewport, now time.Time, reduced bool) {
	if vp == nil {
		return
	}
	scrollSt := kit.EnsureScroll(&vp.ScrollState)
	vp.Slack, vp.HoldUntil, vp.SlackHoldUntil = 0, time.Time{}, time.Time{}
	vp.ClearTurnAnchor()
	if reduced || (vp.ListEl != nil && vp.ListEl.AtEnd()) || scrollSt.MaxY()-scrollSt.Y() <= 1 {
		vp.Returning = false
		if vp.ListEl != nil {
			vp.ListEl.ScrollToEnd()
		}
		return
	}
	vp.Returning, vp.ReturnEndAt, vp.ReturnGoal = true, now.Add(anim.ReturnGlideDuration), scrollSt.MaxY()
	scrollSt.ScrollTo(0, math.MaxFloat32, ui.Animation{Duration: anim.ReturnGlideDuration, Ease: anim.EaseOutCubic})
}
func (a *view) syncReturnToBottom(vp *state.TranscriptViewport, now time.Time) {
	if vp == nil || !vp.Returning {
		return
	}
	scrollSt := kit.EnsureScroll(&vp.ScrollState)
	if !scrollSt.Scrolling() {
		if vp.ListEl != nil && (!now.Before(vp.ReturnEndAt) || vp.ListEl.AtEnd()) {
			vp.ListEl.ScrollToEnd()
		}
		vp.Returning = false
		return
	}
	if maxY := scrollSt.MaxY(); math.Abs(float64(maxY-vp.ReturnGoal)) > 1 {
		if rem := vp.ReturnEndAt.Sub(now); rem > 16*time.Millisecond {
			vp.ReturnGoal = maxY
			scrollSt.ScrollTo(0, math.MaxFloat32, ui.Animation{Duration: rem, Ease: anim.EaseOutCubic})
		}
	}
}

// BuildTranscriptItems 按回合规则组织消息流（时间分隔、连续工作归并、重试留痕、收尾页脚、最末已结算回合交付卡与末尾状态槽）。
func BuildTranscriptItems(messages []*state.ChatMessage, running, showThinking bool) []state.TranscriptItem {
	return buildTranscriptItemsInternal(messages, nil, transcriptBuildOpts{Running: running, ShowThinking: showThinking, WinEnd: -1})
}

// BuildTranscriptItemsForView 在保留原分组规则的同时感知会话持久化的停机状态与压缩分隔行。
func BuildTranscriptItemsForView(view *state.SessionView, running, showThinking bool) []state.TranscriptItem {
	return BuildTranscriptItemsForViewWithOptions(view, running, showThinking, false)
}

// BuildTranscriptItemsForViewWithOptions 额外感知阻塞性后台任务以控制末轮交付卡延后挂出。
func BuildTranscriptItemsForViewWithOptions(view *state.SessionView, running, showThinking, blockingBg bool) []state.TranscriptItem {
	return buildTranscriptItemsForViewEx(view, transcriptBuildOpts{Running: running, ShowThinking: showThinking, BlockingBg: blockingBg, WinEnd: -1})
}
