// view.go 负责主窗口根视图一次挂载装配，协调活动栏、侧栏、对话主区、插件舞台布局、右侧面板与全局浮层。
package shell

import (
	"runtime"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	chattools "plume/internal/app/chat/tools"
	chattranscript "plume/internal/app/chat/transcript"
	deskbridge "plume/internal/app/desktop/bridge"
	deskonboarding "plume/internal/app/desktop/onboarding"
	deskoverlays "plume/internal/app/desktop/overlays"
	deskupdater "plume/internal/app/desktop/updater"
	panelframe "plume/internal/app/panel/frame"
	panelskinstudio "plume/internal/app/panel/skinstudio"
	"plume/internal/app/shell/turnctl"
	"plume/internal/app/shell/turnhost"
	sidebarrail "plume/internal/app/sidebar/rail"
	"plume/internal/app/state/anim"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/app/state/prefs"
	"plume/internal/infra/locales"
	collabsubagents "plume/internal/plugin/builtin/collab/subagents"
	webbrowser "plume/internal/plugin/builtin/web/browser"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

type shellLayoutSnap struct {
	winW, winH, sidebarW, maxSidebarW, panelW, minPanelW, maxPanelW float32
	panelToggleRight, panelTogglePad                                float32
	topInsetH, headerStart, headerEnd, navStartX, collapsedPad      float32
	bar                                                             ui.TitleBar
	narrowDrawer, inlineSidebarOpen, panelOpen, wantPanelMax        bool
	inExtensions, inStandalonePage                                  bool
	railPageID, sessionID                                           string
}

type shellFrameGeom struct {
	openProgress, inlineOpen, leftInset, curSidebarW float32
	frameInnerW, stageW, targetStageW, fullPanelW    float32
	stageH, chatPadRight, titlePadLeft               float32
	panelTopLeftPad                                  float32
	slide                                            panelframe.PanelSlideLayout
	geom                                             panelframe.PanelHorizontalGeometry
}

type shellViewState struct {
	hasHeaderBar                     bool
	vibrancy                         ui.Reader[bool]
	layoutMemo                       *ui.Memo[shellLayoutSnap]
	geomMemo                         *ui.Memo[shellFrameGeom]
	sidebarDragW, panelDragW         *ui.Signal[float32]
	sidebarEdge, panelEdge           *ui.Signal[bool]
	sidebarEdgeAlpha, panelEdgeAlpha ui.Reader[float32]
}

func (vs *shellViewState) stageFrozen() bool {
	g := vs.geomMemo.Get()
	return !g.slide.SingleStacked && g.slide.MaxProgress > 0
}

func (vs *shellViewState) stageW() float32        { return vs.geomMemo.Get().stageW }
func (vs *shellViewState) stageH() float32        { return vs.geomMemo.Get().stageH }
func (vs *shellViewState) panelProgress() float32 { return vs.geomMemo.Get().slide.PanelProgress }
func (vs *shellViewState) maxProgress() float32   { return vs.geomMemo.Get().slide.MaxProgress }

func (vs *shellViewState) stageVeilProgress() float32 {
	if !vs.layoutMemo.Get().panelOpen || vs.singleStacked() {
		return 0
	}
	return vs.maxProgress()
}
func (vs *shellViewState) singleStacked() bool { return vs.geomMemo.Get().slide.SingleStacked }
func (vs *shellViewState) narrowDrawer() bool  { return vs.layoutMemo.Get().narrowDrawer }

func (a *app) view() {
	c := ui.Current()
	mainWin := a.MainWindow()
	mainWin.BindOverlaysDomainBridge()
	anim.BindWindowScrollClaim(c)
	anim.BindWindowLightboxOwnership(c)
	palRes := panelskinstudio.NewThemeResolver(&a.App, &a.panels.skinstudio)
	a.BindWindowAppearance(palRes)
	theme.BindPointerCursor(ui.NewMemo(func() bool {
		a.Signals.Watch(kit.DomainSettings)
		return a.Prefs.UsePointerCursorEnabled()
	}))

	a.MountPendingToastConsumer(c, nil, &a.PendingToasts, func() bool { return !mainWin.OnboardingOpen })
	firstFlushPanel := true
	ui.Watch(func() [2]uint64 {
		return [2]uint64{a.Signals.Watch(kit.DomainPanel), a.Signals.Watch(kit.DomainPlugins)}
	}, func(_, _ [2]uint64) {
		if firstFlushPanel {
			firstFlushPanel = false
			return
		}
		panelframe.FlushPendingPanelHeaderActions(&a.App, &a.panels.frame)
	})
	ui.Effect(func() {
		a.watchDomains(kit.DomainOverlays, kit.DomainSettings, kit.DomainPlugins, kit.DomainLayout)
		mainWin.OverlaySignals().WatchAllOverlaySignals()
		a.syncPluginUIFrame()
	})
	a.registerGlobalShortcuts()

	vibrancy := c.Vibrancy()
	rootEl := c.Root().Style(s.Background(func() s.Color { return palRes.Get().WindowOuterColor(vibrancy.Get()) })).ObserveInput(func(ev ui.InputEvent) {
		mainWin.ShiftHeld = ev.Mods&ui.Shift != 0
		chattranscript.ObserveSelectionQuoteRootInput(&a.App, ev)
	})
	rootEl.Draw(func(painter *ui.Painter, r ui.Rect) {
		if p := palRes.Peek(); p.BackdropAlpha > kit.ThemeTransitionSnapEpsilon {
			p.DrawWindowBackdrop(painter, r)
		}
	})
	ui.Watch(func() float32 { return palRes.Get().BackdropAlpha }, func(_, _ float32) { rootEl.Repaint() })

	vs := a.initShellViewState(c, palRes, vibrancy)
	a.buildShellBody(palRes, vs)
	deskoverlays.BuildGlobalOverlaysLive(&a.App, &a.desktop.overlays, func() float32 { return vs.layoutMemo.Get().topInsetH })
	deskonboarding.BuildOnboardingLayer(&a.App, &a.desktop.onboarding, &a.onboarding)
	panelskinstudio.BuildSkinStudioQuickPopover(&a.App, &a.panels.skinstudio)
}

func (a *app) initShellViewState(c *ui.Context, palRes *theme.Resolver, vibrancy ui.Reader[bool]) *shellViewState {
	mainWin := a.MainWindow()
	sidebarDragW, panelDragW := ui.NewSignal(float32(0)), ui.NewSignal(float32(0))
	sidebarEdge, panelEdge := ui.NewSignal(false), ui.NewSignal(false)
	winSize, barSig, hasHeaderBar := c.Size(), c.TitleBar(), runtime.GOOS != "darwin"
	inlineMetrics := func(ls shellLayoutSnap, openP float32) (inlineOpen, curSideW, leftInset float32) {
		if !ls.narrowDrawer {
			inlineOpen = openP
		}
		return inlineOpen, kit.SplitShellWidth(ls.sidebarW, inlineOpen), kit.CardInset * (1 - inlineOpen)
	}

	layoutMemo := ui.NewMemo(func() shellLayoutSnap {
		a.watchDomains(kit.DomainLayout, kit.DomainSidebar, kit.DomainPanel, kit.DomainPlugins, kit.DomainOverlays)
		_, _ = sidebarDragW.Get(), panelDragW.Get()
		sz, bar := winSize.Get(), barSig.Get()
		winW, winH := sz.Width, sz.Height
		narrowDrawer := winW > 0 && winW < kit.CompactWindowWidth
		inlineOpen := a.SidebarOpen && !narrowDrawer
		sidebarW, maxSidebarW := sidebarrail.SidebarWidthFor(&a.App, winW)
		panelW, minPanelW, maxPanelW := panelframe.PanelWidthFor(&a.App, &a.panels.frame, winW, sidebarW*boolToFloat32(inlineOpen))
		inExtensions, railPageID := a.AgentRuntime.SidebarNav.IsExtensions(), a.resolveActiveRailPageID()
		topBase, navStartX := kit.MainToolbarHeight, float32(86)
		if hasHeaderBar {
			topBase = kit.NativeHeaderHeight
		}
		if bar.Left > 0 {
			navStartX = bar.Left + 10
		}
		var updPad float32
		if !hasHeaderBar {
			updPad = deskupdater.HeaderUpdatePillReservedWidthFor(&a.App, c.Locale())
		}
		return shellLayoutSnap{
			winW: winW, winH: winH, bar: bar, narrowDrawer: narrowDrawer, inlineSidebarOpen: inlineOpen,
			sidebarW: sidebarW, maxSidebarW: maxSidebarW, panelW: panelW, minPanelW: minPanelW, maxPanelW: maxPanelW,
			panelOpen: a.panelCtrl.IsPanelOpen(), wantPanelMax: a.panelCtrl.IsPanelOpen() && a.panelCtrl.IsMaximized(),
			inExtensions: inExtensions, railPageID: railPageID, sessionID: a.CurrentID, inStandalonePage: inExtensions || railPageID != "",
			panelToggleRight: max(kit.CardInset+8, bar.Right+8), panelTogglePad: max(kit.PanelToggleRoom, bar.Right+8+28+6-kit.CardInset) + updPad,
			topInsetH: max(bar.Height, topBase), headerStart: max(bar.Left, float32(12)), headerEnd: bar.Right,
			navStartX: navStartX, collapsedPad: max(float32(10), navStartX+sidebarrail.TopToolbarWidth+10),
		}
	})

	var prevStandalone, prevNarrow bool
	ui.Watch(func() [3]float32 {
		ls := layoutMemo.Get()
		return [3]float32{ls.winW, boolToFloat32(ls.inStandalonePage), boolToFloat32(ls.narrowDrawer)}
	}, func(cur, _ [3]float32) {
		mainWin.LastWinW = cur[0]
		inStandalone, narrow := cur[1] > 0.5, cur[2] > 0.5
		if inStandalone && narrow && (!prevStandalone || !prevNarrow) && a.SidebarOpen {
			a.SidebarOpen = false
			c.Post(func() { a.Signals.Notify(kit.DomainSidebar, kit.DomainLayout) })
		}
		prevStandalone, prevNarrow = inStandalone, narrow
	})

	reducedFn := func() bool { return a.ReduceMotion() || palRes.Get().Reduced }
	// 临界阻尼弹簧（Bounce=0）确保面板开合滑行全程单调零过冲，与右侧停靠栏交接严格平滑无回弹。
	slideAnim := ui.Animation{Spring: ui.SpringOptions{Duration: 300 * time.Millisecond, Bounce: 0}}
	sidebarOpenAnim := theme.AnimateToOrJump(func() float32 { return boolToFloat32(layoutMemo.Get().inlineSidebarOpen) }, slideAnim, reducedFn)
	initLS := ui.Untrack(layoutMemo.Get)
	panelOpenAnim := ui.NewAnimated(boolToFloat32(initLS.panelOpen), slideAnim)
	type panelOpenWatchKey struct {
		sid  string
		open bool
	}
	lastPanelOpenSID, firstPanelOpenWatch := initLS.sessionID, true
	ui.Watch(func() panelOpenWatchKey {
		ls := layoutMemo.Get()
		return panelOpenWatchKey{sid: ls.sessionID, open: ls.panelOpen}
	}, func(cur, _ panelOpenWatchKey) {
		if firstPanelOpenWatch {
			firstPanelOpenWatch = false
			return
		}
		switched := cur.sid != lastPanelOpenSID
		lastPanelOpenSID = cur.sid
		anim.JumpOrAnimate(panelOpenAnim, boolToFloat32(cur.open), slideAnim, switched || ui.Untrack(reducedFn))
	})
	baseStackedAt := func(ls shellLayoutSnap, openP float32) bool {
		if ls.inStandalonePage || ls.winW <= 0 {
			return false
		}
		_, curSideW, leftInset := inlineMetrics(ls, openP)
		return panelframe.ShouldStackSinglePanel(&a.App, max(float32(0), ls.winW-curSideW-leftInset-kit.CardInset), max(float32(0), ls.winH-ls.topInsetH-kit.CardInset-2), false)
	}
	wasMax, panelMaxAnim := initLS.wantPanelMax, ui.NewAnimated(boolToFloat32(initLS.wantPanelMax), slideAnim)
	type panelMaxWatchKey struct {
		sid                        string
		wantMax, panelOpen, moving bool
	}
	lastPanelMaxSID, firstPanelMaxWatch := initLS.sessionID, true
	ui.Watch(func() panelMaxWatchKey {
		ls := layoutMemo.Get()
		return panelMaxWatchKey{ls.sessionID, ls.wantPanelMax, ls.panelOpen, !ls.panelOpen && panelOpenAnim.Get() > panelframe.SplitProgressSnapEps}
	}, func(cur, _ panelMaxWatchKey) {
		if firstPanelMaxWatch {
			firstPanelMaxWatch = false
			return
		}
		switched := cur.sid != lastPanelMaxSID
		lastPanelMaxSID = cur.sid
		if switched {
			wasMax = cur.wantMax
			panelMaxAnim.Jump(boolToFloat32(cur.wantMax))
			return
		}
		ls := layoutMemo.Peek()
		openP, _ := snapSplitProgress(sidebarOpenAnim.Peek(), ls.inlineSidebarOpen)
		stacked := baseStackedAt(ls, openP)
		var target float32
		if cur.wantMax {
			wasMax, target = true, 1
		} else if !cur.panelOpen && wasMax && !stacked && cur.moving {
			target = 1
		} else {
			wasMax, target = false, 0
		}
		instant := ui.Untrack(reducedFn) || (!cur.panelOpen && (stacked || panelOpenAnim.Peek() <= panelframe.SplitProgressSnapEps))
		anim.JumpOrAnimate(panelMaxAnim, target, slideAnim, instant)
	})

	geomMemo := ui.NewMemo(func() shellFrameGeom {
		ls := layoutMemo.Get()
		openP, _ := snapSplitProgress(sidebarOpenAnim.Get(), ls.inlineSidebarOpen)
		panelP, _ := snapSplitProgress(panelOpenAnim.Get(), ls.panelOpen)
		maxP, maxMoving := snapSplitProgress(panelMaxAnim.Get(), ls.wantPanelMax)
		fullyMax, stacked := ls.wantPanelMax && maxP >= 1 && panelP >= 1, baseStackedAt(ls, openP)
		slide := panelframe.PanelSlideLayout{
			Open: ls.panelOpen, WantMax: ls.wantPanelMax, PanelProgress: panelP,
			MaxProgress: maxP, MaxMoving: maxMoving, FullyMaximized: fullyMax, SingleStacked: stacked,
		}
		inlineOpen, curSidebarW, leftInset := inlineMetrics(ls, openP)
		var frameInnerW, stageW, targetStageW, fullPanelW, stageH float32
		if ls.winW > 0 {
			frameInnerW = max(float32(1), ls.winW-curSidebarW-leftInset-kit.CardInset-2)
		}
		geom := slide.HorizontalGeometry(frameInnerW, 0, ls.panelW)
		if ls.winW > 0 {
			stageW = a.computeStageWidth(ls.winW, curSidebarW, geom.BasePanelW, leftInset)
			// 终态目标舞台宽仅由目标开关态与窗宽/拖拽宽决定，不随 panelOpenAnim/sidebarOpenAnim 中间帧波动，
			// 使右侧停靠栏资格（canDock）在点击 ◧ 首帧即锁定终态，彻底消除滑行半路翻阈值与双弹簧对撞。
			_, targetSideW, targetLeftInset := inlineMetrics(ls, boolToFloat32(ls.inlineSidebarOpen))
			targetFrameInnerW := max(float32(1), ls.winW-targetSideW-targetLeftInset-kit.CardInset-2)
			targetStacked := baseStackedAt(ls, boolToFloat32(ls.inlineSidebarOpen))
			targetSlide := panelframe.PanelSlideLayout{
				Open:           ls.panelOpen,
				WantMax:        ls.wantPanelMax,
				PanelProgress:  boolToFloat32(ls.panelOpen),
				MaxProgress:    boolToFloat32(ls.wantPanelMax),
				FullyMaximized: ls.wantPanelMax,
				SingleStacked:  targetStacked,
			}
			targetGeom := targetSlide.HorizontalGeometry(targetFrameInnerW, 0, ls.panelW)
			targetStageW = a.computeStageWidth(ls.winW, targetSideW, targetGeom.BasePanelW, targetLeftInset)
			openRefSlide := panelframe.PanelSlideLayout{Open: true, PanelProgress: 1, SingleStacked: stacked}
			fullPanelW = openRefSlide.HorizontalGeometry(frameInnerW, 0, ls.panelW).BasePanelW
		}
		if ls.winH > 0 {
			stageH = max(float32(1), ls.winH-ls.topInsetH-kit.CardInset-2)
		}
		chatPadRight := 14 + (1-panelP)*(ls.panelTogglePad-14)
		titlePadLeft, panelTopLeftPad := 10+(1-inlineOpen)*(ls.collapsedPad-10), float32(10)
		if stacked {
			chatPadRight = ls.panelTogglePad
		}
		if fullyMax {
			panelTopLeftPad = titlePadLeft
		} else if maxP > 0 {
			panelTopLeftPad = max(float32(10), titlePadLeft-geom.ChatRemainingW)
		}
		return shellFrameGeom{
			openProgress: openP, inlineOpen: inlineOpen, leftInset: leftInset, curSidebarW: curSidebarW,
			frameInnerW: frameInnerW, stageW: stageW, targetStageW: targetStageW, fullPanelW: fullPanelW, stageH: stageH, slide: slide, geom: geom,
			chatPadRight: chatPadRight, titlePadLeft: titlePadLeft, panelTopLeftPad: panelTopLeftPad,
		}
	})
	firstGeomSync := true
	type geomSyncKey struct {
		colSig        [6]float32
		stageW        float32
		targetStageW  float32
		basePanelW    float32
		fullPanelW    float32
		panelProgress float32
		stageH        float32
		panelOpen     bool
		handoverOn    bool
	}
	ui.Watch(func() geomSyncKey {
		a.watchDomains(kit.DomainLayout, kit.DomainPlugins)
		ls, g := layoutMemo.Get(), geomMemo.Get()
		stageActive := a.IsSplitStageActive()
		return geomSyncKey{
			colSig:        [6]float32{ls.winW, ls.sidebarW, g.curSidebarW, ls.panelW, g.geom.CurPanelW, a.stageColumnSigSlot(stageActive)},
			stageW:        g.stageW,
			targetStageW:  g.targetStageW,
			basePanelW:    g.geom.BasePanelW,
			fullPanelW:    g.fullPanelW,
			panelProgress: g.slide.PanelProgress,
			stageH:        g.stageH,
			panelOpen:     ls.panelOpen,
			handoverOn:    !g.slide.SingleStacked && !g.slide.FullyMaximized && !ls.inStandalonePage,
		}
	}, func(cur, _ geomSyncKey) {
		a.ChatSplit.ColumnSig = cur.colSig
		if cur.stageW > 0 && !a.Composer.Panes.IsSplit() {
			a.ChatSplit.StageW = cur.stageW
			if cur.stageH > 0 {
				a.ChatSplit.StageH = cur.stageH
			}
			judgeW := cur.targetStageW
			if judgeW <= 0 {
				judgeW = cur.stageW
			}
			ho := pane.PanelHandoverState{
				TargetStageW:  judgeW,
				CurPanelW:     cur.basePanelW,
				TargetPanelW:  cur.fullPanelW,
				PanelProgress: cur.panelProgress,
				PanelOpen:     cur.panelOpen,
				Active:        cur.handoverOn,
			}
			prevDocked, prevOverlay := mainWin.EnvCard.DockedActive, mainWin.EnvCard.OverlayOpen
			if firstGeomSync {
				if p := a.Composer.Panes.Primary; p != nil {
					p.StageW = cur.stageW
					if cur.stageH > 0 {
						p.StageH = cur.stageH
					}
					if p.PanelHandoverSig == nil {
						p.PanelHandoverSig = ui.NewSignal(ho)
					} else {
						p.SetPanelHandover(ho)
					}
				}
				if _, changed := mainWin.EnvCard.SyncStageWidthQuiet(judgeW); changed {
					c.Post(mainWin.EnvCard.Touch)
				}
			} else {
				if p := a.PrimaryPane(); p != nil {
					p.SetStageW(cur.stageW)
					p.SetPanelHandover(ho)
					if cur.stageH > 0 {
						p.StageH = cur.stageH
					}
				}
				mainWin.EnvCard.SyncStageWidth(judgeW)
			}
			if mainWin.EnvCard.DockedActive != prevDocked || mainWin.EnvCard.OverlayOpen != prevOverlay {
				c.Post(func() { a.Signals.Notify(kit.DomainOverlays) })
			}
		}
		firstGeomSync = false
	})
	return &shellViewState{
		hasHeaderBar: hasHeaderBar, vibrancy: vibrancy, layoutMemo: layoutMemo, geomMemo: geomMemo,
		sidebarDragW: sidebarDragW, sidebarEdge: sidebarEdge, panelDragW: panelDragW, panelEdge: panelEdge,
		sidebarEdgeAlpha: theme.AnimateToOrJump(func() float32 { return boolToFloat32(sidebarEdge.Get()) }, anim.HoverFadeAnimation(), reducedFn),
		panelEdgeAlpha: theme.AnimateToOrJump(func() float32 {
			g := geomMemo.Get()
			return boolToFloat32(panelEdge.Get() && !g.slide.WantMax && g.slide.MaxProgress <= 0.01 && !g.slide.SingleStacked)
		}, anim.HoverFadeAnimation(), reducedFn),
	}
}

func (a *app) buildShellBody(palRes ui.Reader[theme.Palette], vs *shellViewState) {
	buildResizersAndSidebar := func(topInset float32) {
		ui.Show(func() bool {
			ls, g := vs.layoutMemo.Get(), vs.geomMemo.Get()
			return !ls.narrowDrawer && a.SidebarOpen && g.openProgress >= 0.99
		}, func() {
			ls, g := vs.layoutMemo.Peek(), vs.geomMemo.Peek()
			sidebarrail.BuildSidebarResizer(&a.App, ls.winW, ls.sidebarW, ls.maxSidebarW, g.openProgress, topInset, vs.sidebarDragW, vs.sidebarEdge)
		})
		ui.Show(func() bool {
			ls, g := vs.layoutMemo.Get(), vs.geomMemo.Get()
			return !ls.inStandalonePage && !g.slide.SingleStacked &&
				a.panelCtrl.IsPanelOpen() && !a.panelCtrl.IsMaximized() &&
				g.slide.PanelProgress >= 0.99 && g.slide.MaxProgress <= 0.01 &&
				ls.panelW >= 1 && ls.maxPanelW > ls.minPanelW
		}, func() {
			ls, g := vs.layoutMemo.Peek(), vs.geomMemo.Peek()
			panelframe.BuildPanelResizer(
				&a.App, &a.panels.frame, ls.winW, ls.sidebarW*boolToFloat32(ls.inlineSidebarOpen),
				ls.panelW, ls.minPanelW, ls.maxPanelW, g.slide.PanelProgress, g.slide.MaxProgress,
				topInset, vs.panelDragW, vs.panelEdge,
			)
		})
		ui.Show(func() bool { return !vs.layoutMemo.Get().narrowDrawer }, func() {
			sidebarrail.BuildSidebarLive(&a.App, &a.sidebar.rail, sidebarrail.SidebarLiveLayout{
				SidebarW:     func() float32 { return vs.layoutMemo.Get().sidebarW },
				OpenProgress: func() float32 { return vs.geomMemo.Get().inlineOpen }, TopSpacerH: topInset,
			})
		})
	}
	outerBackdrop := func() {
		if a.buildBackdropLayer != nil {
			ui.Box().Key("backdrop-host-outer").Style(s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0), s.ZIndex(-1)).IgnoreInput(true).Children(func() {
				a.buildBackdropLayer("outer")
			})
		}
	}
	framePad := s.Padding(func() s.Edges { return s.Pad(0, kit.CardInset, kit.CardInset, vs.geomMemo.Get().leftInset) })
	buildPanelToggle := func() {
		ui.Show(func() bool { return !vs.layoutMemo.Get().inStandalonePage }, func() {
			ui.DynamicOn(func() [2]float32 {
				ls := vs.layoutMemo.Get()
				if vs.hasHeaderBar {
					return [2]float32{ls.topInsetH + (kit.MainToolbarHeight-28)/2, kit.CardInset + 8}
				}
				return [2]float32{(ls.topInsetH - 28) / 2, ls.panelToggleRight}
			}, func(pos [2]float32) { panelframe.BuildPanelToggle(&a.App, &a.panels.frame, pos[0], pos[1]) })
		})
	}
	if vs.hasHeaderBar {
		ui.Column().Key("app-root").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			outerBackdrop()
			type headerKey struct {
				topH, start, end float32
				railID           string
				inExt            bool
			}
			ui.DynamicOn(func() headerKey {
				ls := vs.layoutMemo.Get()
				return headerKey{ls.topInsetH, ls.headerStart, ls.headerEnd, ls.railPageID, ls.inExtensions}
			}, func(hk headerKey) {
				ui.Row().Key("window-header").Style(
					s.Height(hk.topH), s.NoShrink(true), s.Width(s.Fill), s.Align(s.Center), s.Gap(2),
					s.Padding(0, hk.end, 0, hk.start), s.Overflow(s.Clip),
				).DragWindow().Children(func() {
					ui.Row().Key("window-header-leading").Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(2), s.Overflow(s.Clip)).Children(func() {
						sidebarrail.BuildTopToolbarControlsForPage(&a.App, &a.sidebar.rail, true, a.resolvePageToolbarFn(palRes))
						ui.Spacer()
					})
					var pillRight float32
					if runtime.GOOS == "windows" {
						pillRight = 8
					}
					deskupdater.BuildHeaderUpdatePill(&a.App, &a.desktop.updater, pillRight)
					if runtime.GOOS == "windows" {
						deskbridge.BuildWindowsCaptionButtons(&a.App, &a.desktop.bridge, hk.topH)
					}
				})
			})
			ui.Row().Key("shell-body").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Stretch)).Children(func() {
				buildResizersAndSidebar(0)
				ui.Column().Key("workspace-col").Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), framePad).Children(func() { a.buildMainFrame(palRes, vs, true) })
			})
			buildPanelToggle()
		})
		return
	}
	ui.Row().Key("app-root").Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
		outerBackdrop()
		buildResizersAndSidebar(vs.layoutMemo.Peek().topInsetH)
		ui.Column().Key("workspace-col").Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
			a.buildMacTopRow(palRes, vs)
			ui.Column().Key("frame-wrap").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), framePad).Children(func() { a.buildMainFrame(palRes, vs, false) })
		})
		ui.DynamicOn(func() [2]float32 {
			ls := vs.layoutMemo.Get()
			return [2]float32{ls.navStartX, ls.topInsetH}
		}, func(pos [2]float32) {
			sidebarrail.BuildTopToolbarForPage(&a.App, &a.sidebar.rail, pos[0], pos[1], true, nil)
		})
		buildPanelToggle()
	})
}

func (a *app) buildMacTopTrailingSlot(vs *shellViewState) {
	ui.Row().Key("shell-top-trailing").Style(
		s.NoShrink(true), s.Height(s.Fill), s.Align(s.Center), s.Gap(6),
		s.Padding(func() s.Edges { return s.Pad(0, vs.layoutMemo.Get().panelToggleRight, 0, 0) }),
	).DragWindow().Children(func() {
		deskupdater.BuildHeaderUpdatePill(&a.App, &a.desktop.updater, 0)
		ui.Show(func() bool { return !vs.layoutMemo.Get().inStandalonePage }, func() {
			ui.Box().Key("panel-toggle-spacer").Style(s.Width(28), s.Height(28), s.NoShrink(true)).IgnoreInput(true)
		})
	})
}

func (a *app) buildMainFrame(palRes ui.Reader[theme.Palette], vs *shellViewState, inCardChatTop bool) {
	mainFrame := ui.Row().Key("main-frame").Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Stretch), s.BorderWidth(0.5), s.Overflow(s.Clip),
		theme.StyleOf(palRes, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.BorderColor(cur.LineFloat.Alpha(0.75)), s.Background(cur.Shell))
		}),
	)
	mainFrame.DrawOver(func(painter *ui.Painter, r ui.Rect) {
		g, sAlpha, pAlpha := vs.geomMemo.Peek(), vs.sidebarEdgeAlpha.Peek(), vs.panelEdgeAlpha.Peek()
		showSide := sAlpha > 0.005 && g.curSidebarW >= 1
		showPanel := !g.slide.WantMax && g.slide.MaxProgress <= 0.01 && !g.slide.SingleStacked && pAlpha > 0.005 && g.geom.CurPanelW >= 1
		if !showSide && !showPanel {
			return
		}
		cur := palRes.Peek()
		maxAlpha := kit.LerpFloat32(0.14, 0.16, cur.DarkMix)
		painter.Clip(r, cur.RCard, func() {
			if showSide {
				painter.Fill(ui.Rect{X: r.X + 1, Y: r.Y + 1, W: 2, H: r.H - 2}, cur.Ink.Alpha(maxAlpha*sAlpha), 0)
			}
			if showPanel {
				painter.Fill(ui.Rect{X: r.X + r.W - 2 - g.geom.CurPanelW, Y: r.Y + 1, W: 2, H: r.H - 2}, cur.Ink.Alpha(maxAlpha*pAlpha), 0)
			}
		})
	})
	theme.RepaintOn(mainFrame, palRes)
	ui.Watch(func() [4]float32 {
		sA, pA, g := vs.sidebarEdgeAlpha.Get(), vs.panelEdgeAlpha.Get(), vs.geomMemo.Get()
		return [4]float32{sA, pA, g.curSidebarW * boolToFloat32(sA > 0.005), g.geom.CurPanelW * boolToFloat32(pA > 0.005)}
	}, func(_, _ [4]float32) { mainFrame.Repaint() })

	type pageKey struct{ mode, railID string }
	pageMemo := ui.NewMemo(func() pageKey {
		ls := vs.layoutMemo.Get()
		if ls.inExtensions {
			return pageKey{mode: "ext"}
		}
		if ls.railPageID != "" {
			return pageKey{mode: "rail", railID: ls.railPageID}
		}
		return pageKey{mode: "chat"}
	})
	pageReveal := motion.NewContentReveal(motion.RevealContent)
	firstPage := true
	ui.Watch(pageMemo.Get, func(next, prev pageKey) {
		if firstPage || next == prev {
			firstPage = false
			return
		}
		// 仅对原生插件独立页（如拉取请求/定时任务/SSH）触发柔和入场微升；
		// 切回对话/欢迎页严守首帧输入框零垂直跳变契约，插件市场与 WebView 页各自托管过渡，均直接归零。
		if next.mode != "rail" || a.extUI == nil || !a.extUI.IsNativeRailPage(next.railID) {
			pageReveal.Reset()
			return
		}
		pageReveal.Trigger(1, a.ReduceMotion())
	})
	mainFrame.Children(func() {
		ui.Row().Key("main-stage-reveal-host").Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0), pageReveal.Attr()).Children(func() {
			ui.DynamicOn(pageMemo.Get, func(pk pageKey) {
				switch pk.mode {
				case "ext":
					turnhost.BuildExtensionsHubPage(&a.App, &a.turnHost)
				case "rail":
					m := locales.In(ui.Untrack(ui.Current().Locale))
					if a.extUI != nil && a.extUI.HasRailPage(pk.railID) {
						// 因为内置原生页经 mountNativeView.box.Size() 响应式更新宽高、外置 HTML 页经 Fill/Grow 弹性铺满，
						// 所以不再按 frameInnerW/stageH 重建子树，防止拖窗或开关侧栏时反复重建页面。
						ui.Box().Key("plugin-rail-page-"+pk.railID).Style(
							s.Grow(1), s.MinWidth(0), s.Height(s.Fill),
							s.Background(theme.ColorOf(palRes, func(cur theme.Palette) s.Color { return cur.Shell })),
						).Children(func() { a.extUI.BuildRailPage(m, pk.railID, 0, 0) })
					}
				default:
					a.buildStageBodySlot(palRes, vs.stageW, vs.stageFrozen, vs.stageVeilProgress, func() {
						panelframe.BuildMainStageLayout(&a.App, &a.panels.frame, panelframe.MainStageLayout{
							StageH: vs.stageH, PanelProgress: vs.panelProgress, MaxProgress: vs.maxProgress,
							Stacked: vs.singleStacked, Compact: vs.narrowDrawer,
						}, func() { a.buildChatStageContent(palRes, inCardChatTop, vs.geomMemo) })
					})
					ui.Show(func() bool { return !vs.singleStacked() }, func() {
						panelframe.BuildPanelLive(&a.App, &a.panels.frame, panelframe.PanelLiveLayout{
							InnerPanelW:   func() float32 { return vs.geomMemo.Get().geom.TargetInnerW },
							PanelProgress: vs.panelProgress, MaxProgress: vs.maxProgress,
							InCardHeader: vs.hasHeaderBar, Compact: vs.narrowDrawer,
							ToggleRightPad: func() float32 { return vs.layoutMemo.Get().panelTogglePad },
						})
					})
				}
			})
		})
		ui.Show(func() bool { return pageMemo.Get().mode != "chat" }, func() {
			ui.Row().Key("non-chat-approval-float").Style(
				s.Position(s.Absolute), s.Left(16), s.Right(16), s.Bottom(16), s.ZIndex(35), s.Justify(s.Center),
			).PassThrough(true).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MaxWidth(680)).PassThrough(true).Children(func() {
					chattools.BuildNonChatApprovalBanner(&a.App, &a.chat.tools)
				})
			})
		})
	})
}

func (a *app) panelTabMeta(tabID int, kind string, m locales.Messages) (stateplugins.PanelTabMeta, bool) {
	if a == nil {
		return stateplugins.PanelTabMeta{}, false
	}
	if kind == prefs.CanonicalPanelKindSubagents && a.isPluginEnabled(collabsubagents.PluginID) {
		return turnhost.SubagentPanelTabMeta(&a.App, a.panelCtrl, a.panels.subagentTabs, tabID, m), true
	}
	if kind == a.webPanelSurfaceID(webbrowser.PluginID, webbrowser.PanelSlotID) && a.isPluginEnabled(webbrowser.PluginID) {
		meta := turnhost.BrowserPanelTabMeta(&a.App, a.panelCtrl, a.panels.browserCtrl, a.webHost.Load(), tabID, m, a.startBrowserNewBlankTab)
		if len(meta.InlineTabs) == 0 && a.extUI != nil {
			if extMeta, ok := a.extUI.PanelTabMeta(tabID, kind, m); ok && strings.TrimSpace(extMeta.Title) != "" {
				meta.Title = strings.TrimSpace(extMeta.Title)
			}
		}
		return meta, true
	}
	if a.extUI != nil {
		return a.extUI.PanelTabMeta(tabID, kind, m)
	}
	return stateplugins.PanelTabMeta{}, false
}

func (a *app) snapshotWorkspacePanelState(sessionID string) turnctl.WorkspacePanelStateSnapshot {
	if a == nil {
		return turnctl.WorkspacePanelStateSnapshot{}
	}
	return turnhost.SnapshotWorkspacePanelState(sessionID, turnhost.PanelSnapshotHosts{
		Frame: a.panelCtrl, Files: &a.panels.files, Git: &a.panels.git, Preview: &a.panels.preview, Terminal: &a.panels.terminal, Windows: &a.desktop.windows,
	})
}
