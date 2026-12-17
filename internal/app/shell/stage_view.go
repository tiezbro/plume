// stage_view.go 负责主窗口对话舞台宽度计算与多窗格分屏顶栏/内容渲染器。
package shell

import (
	"cmp"
	"math"
	"runtime"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	chattranscript "plume/internal/app/chat/transcript"
	deskoverlays "plume/internal/app/desktop/overlays"
	deskstage "plume/internal/app/desktop/stage"
	deskupdater "plume/internal/app/desktop/updater"
	panelframe "plume/internal/app/panel/frame"
	sidebarrail "plume/internal/app/sidebar/rail"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func snapSplitProgress(raw float32, open bool) (float32, bool) {
	return panelframe.SnapSplitProgress(raw, open)
}

func (a *app) computeStageWidth(winW, curSidebarW, curPanelW, leftInset float32) float32 {
	if winW <= 0 {
		return 1
	}
	if curSidebarW < 0.5 {
		curSidebarW = 0
	}
	if curPanelW < 0.5 && !a.panelCtrl.IsPanelOpen() {
		curPanelW = 0
	}
	return max(float32(1), max(float32(0), winW-curSidebarW-leftInset-kit.CardInset-2)-curPanelW)
}

// syncStageGeometryForCurrentSession 在切会话恢复右侧面板状态后同步算出目标会话终态舞台宽度与主对话列宽，
// 确保第 1 帧渲染时中栏消息流、悬浮输入框与右侧面板一步到位对齐，无次帧水平跳动。
func (a *app) syncStageGeometryForCurrentSession() {
	mainWin := a.MainWindow()
	winW := mainWin.LastWinW
	if winW <= 0 || a.Composer.Panes.IsSplit() {
		return
	}
	inlineF := boolToFloat32(a.SidebarOpen && winW >= kit.CompactWindowWidth)
	sidebarW, _ := sidebarrail.SidebarWidthFor(&a.App, winW)
	curSidebarW, leftInset := kit.SplitShellWidth(sidebarW, inlineF), kit.CardInset*(1-inlineF)
	panelW, _, _ := panelframe.PanelWidthFor(&a.App, &a.panels.frame, winW, sidebarW*inlineF)
	frameInnerW := max(float32(1), winW-curSidebarW-leftInset-kit.CardInset-2)
	stacked := a.ChatSplit.StageH > 0 && panelframe.ShouldStackSinglePanel(&a.App, frameInnerW+2, a.ChatSplit.StageH, false)
	open := a.panelCtrl.IsPanelOpen()
	wantMax := open && a.panelCtrl.IsMaximized()
	slide := panelframe.PanelSlideLayout{
		Open: open, WantMax: wantMax, PanelProgress: boolToFloat32(open),
		MaxProgress: boolToFloat32(wantMax), FullyMaximized: wantMax, SingleStacked: stacked && !wantMax,
	}
	geom := slide.HorizontalGeometry(frameInnerW, 0, panelW)
	if slide.FullyMaximized {
		return
	}
	stageW := a.computeStageWidth(winW, curSidebarW, geom.BasePanelW, leftInset)
	a.ChatSplit.StageW = stageW
	cp := a.PrimaryPane()
	if cp == nil {
		return
	}
	cp.SetStageW(stageW)
	mainWin.EnvCard.SyncStageWidth(stageW)
	dockW := float32(0)
	if mainWin.EnvCard.CanDockWidth(stageW) {
		sv := a.ViewForPane(cp)
		if a.Prefs.EnvironmentCardPrefs().Open || (sv != nil && chattranscript.HasRightDockedPlan(&a.App, sv)) {
			dockW = kit.SplitShellWidth(mainWin.EnvCard.DockLaneWidth(), 1)
		}
	}
	cp.SetMainColWidth(max(float32(0), stageW-dockW))
}

type topTitleKey struct {
	show, hasStage, isWS                bool
	sid, title, projID, projName, wsCWD string
	plugs                               uint64
}

func (a *app) topTitleKey() topTitleKey {
	a.watchDomains(kit.DomainChat, kit.DomainSidebar, kit.DomainLayout, kit.DomainPlugins)
	hasStage := a.IsSplitStageActive()
	var plugs uint64
	if a.extUI != nil {
		plugs = a.extUI.SlotSnapshotVersion()
	}
	if !a.sessions.HasActiveChatTitle() {
		return topTitleKey{hasStage: hasStage, plugs: plugs}
	}
	sid, title, projID, projName, wsCWD, isWS := a.CurrentID, "", "", "", "", false
	if sid != "" {
		title = a.sessions.SessionTitleByID(sid)
	}
	if pr := a.ProjectForSession(sid); pr != nil {
		projID, projName = pr.ID, pr.Name
	} else if sid != "" {
		if chatCWD := a.CurrentSessionCWD(); a.IsChatWorkspacePath(chatCWD) {
			wsCWD, isWS = chatCWD, true
		}
	}
	return topTitleKey{true, hasStage, isWS, sid, title, projID, projName, wsCWD, plugs}
}

func (a *app) stageColumnSigSlot(stageActive bool) float32 {
	base, split := a.ChatMaxWidth(), a.Composer.Panes.IsSplit()
	if !stageActive && !split {
		return base
	}
	mode := boolToFloat32(stageActive)*10000 + boolToFloat32(split)*20000
	share := cmp.Or(a.ChatSplit.Share, float32(0.5))
	return base + mode + float32(math.Round(float64(share)*1000))
}

func (a *app) buildStageBodySlot(palRes ui.Reader[theme.Palette], baseStageW func() float32, freeze func() bool, maxProgress func() float32, content func()) {
	panelframe.BuildFrozenStageSlot(
		"main-stage-clip", "main-stage-inner", baseStageW, freeze, freeze, maxProgress,
		func() (s.Color, bool) { return palRes.Peek().Shell, freeze() }, content,
	)
}

func (a *app) buildStageTopSlot(
	palRes ui.Reader[theme.Palette], baseTopW func() float32, freeze func() bool,
	maxProgress func() float32, vibrancy ui.Reader[bool], content func(),
) {
	panelframe.BuildFrozenStageSlot(
		"stage-top-clip", "stage-top-inner", baseTopW, freeze,
		func() bool { return freeze() || maxProgress() > 0 }, maxProgress,
		func() (s.Color, bool) { return palRes.Peek().WindowOuterColor(false), !vibrancy.Peek() }, content,
	)
}

func (a *app) buildTopTitleContent(palRes ui.Reader[theme.Palette], tk topTitleKey, stageW, targetStageW float32) {
	judgeW := cmp.Or(targetStageW, stageW)
	if tk.show {
		mainWin := a.MainWindow()
		if _, changed := mainWin.EnvCard.SyncStageWidthQuiet(judgeW); changed {
			ui.Current().Post(mainWin.EnvCard.Touch)
		}
		a.sessions.BuildChatTitleControl()
		ui.Spacer().Style(s.MinWidth(4))
		a.buildMainSessionToolbar(palRes, judgeW)
		return
	}
	ui.Spacer()
	sidebarrail.BuildTopRightMetersInline(&a.App, &a.sidebar.rail, stageW, false)
}

func (a *app) buildChatStageContent(palRes ui.Reader[theme.Palette], inCardChatTop bool, geomMemo *ui.Memo[shellFrameGeom]) {
	lineFloat := theme.ColorOf(palRes, func(cur theme.Palette) s.Color { return cur.LineFloat })
	singleChat := func() {
		if !inCardChatTop {
			chattranscript.BuildChatPane(&a.App, &a.chat.transcript)
			return
		}
		ui.Column().Key("chat-col").Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
			titleMemo := ui.NewMemo(a.topTitleKey)
			ui.Row().Key("chat-top-row").Style(
				s.Height(kit.MainToolbarHeight), s.NoShrink(true), s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Overflow(s.Clip),
				s.Padding(func() s.Edges { return s.Pad(0, geomMemo.Get().chatPadRight, 0, 10) }),
				s.Dynamic(func() s.Attr {
					if titleMemo.Get().show {
						return s.Of(s.BorderWidth(0, 0, 1, 0), s.BorderColor(lineFloat()))
					}
					return s.Attr{}
				}),
			).Children(func() {
				ui.DynamicOn(titleMemo.Get, func(tk topTitleKey) {
					g := geomMemo.Peek()
					a.buildTopTitleContent(palRes, tk, g.stageW, g.targetStageW)
				})
			})
			ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
				prevH := a.ChatSplit.StageH
				a.ChatSplit.StageH = max(float32(0), prevH-kit.MainToolbarHeight)
				chattranscript.BuildChatPane(&a.App, &a.chat.transcript)
				a.ChatSplit.StageH = prevH
			})
		})
	}
	stageActiveMemo := ui.NewMemo(func() bool {
		a.watchDomains(kit.DomainLayout)
		return a.stage != nil && a.stage.IsStageActive()
	})
	ui.DynamicOn(stageActiveMemo.Get, func(active bool) {
		if active && a.stage != nil {
			g := geomMemo.Peek()
			stageH := cmp.Or(a.ChatSplit.StageH, g.stageH)
			prevStageW := a.ChatSplit.StageW
			a.ChatSplit.StageW = g.stageW
			ok := a.stage.BuildStageBody(g.stageW, stageH, a.makeStagePaneRenderer(palRes, g.chatPadRight))
			a.ChatSplit.StageW = prevStageW
			if ok {
				return
			}
		}
		singleChat()
	})
}

func (a *app) buildMacTopRow(palRes ui.Reader[theme.Palette], vs *shellViewState) {
	a.watchHeaderUpdatePopoverAnchor(vs)
	pillSlot := func(key string, show func() bool, padFn func() s.Edges) {
		ui.Show(func() bool {
			a.watchDomains(kit.DomainOverlays)
			return show() && deskupdater.HasHeaderUpdatePill(&a.App)
		}, func() {
			ui.Row().Key(key).Style(s.NoShrink(true), s.Height(s.Fill), s.Align(s.Center), s.Padding(padFn)).DragWindow().Children(func() {
				deskupdater.BuildHeaderUpdatePill(&a.App, &a.desktop.updater, 0)
			})
		})
	}
	notCorner := func() bool { return !vs.pillInCorner() }
	ui.Row().Key("shell-top-row").Style(
		s.Height(func() s.Length { return s.Px(vs.layoutMemo.Get().topInsetH) }), s.NoShrink(true), s.Width(s.Fill),
		s.Padding(0, kit.CardInset, 0, 0), s.Align(s.Stretch), s.Overflow(s.Clip),
	).Children(func() {
		type topKey struct {
			standalone, singleStacked, splitTop bool
			railID                              string
		}
		topMemo := ui.NewMemo(func() topKey {
			a.watchDomains(kit.DomainLayout)
			ls, g := vs.layoutMemo.Get(), vs.geomMemo.Get()
			if ls.inStandalonePage {
				return topKey{standalone: true, railID: ls.railPageID}
			}
			return topKey{singleStacked: g.slide.SingleStacked, splitTop: a.stage != nil && a.stage.IsSplitRendered(ls.winW, g.stageW)}
		})
		ui.DynamicOn(topMemo.Get, func(tk topKey) {
			if tk.standalone {
				pageToolbarFn := a.resolvePageToolbarFn(palRes)
				ui.Row().Key("ext-top-drag").Style(
					s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Align(s.Center), s.Overflow(s.Clip),
					s.Padding(func() s.Edges { return s.Pad(0, 8, 0, vs.geomMemo.Get().titlePadLeft) }),
				).DragWindow().Children(func() {
					if pageToolbarFn != nil {
						ui.Row().Key("page-toolbar-slot").Style(s.Height(28), s.Align(s.Center), s.Gap(4)).Children(pageToolbarFn)
					}
					ui.Spacer()
					sidebarrail.BuildTopRightMetersInline(&a.App, &a.sidebar.rail, vs.layoutMemo.Peek().winW, false)
				})
				pillSlot("ext-top-pill", func() bool { return true }, func() s.Edges {
					return s.Pad(0, max(float32(0), vs.layoutMemo.Get().panelToggleRight-kit.CardInset), 0, 0)
				})
				return
			}
			baseTopW := func() float32 { return vs.geomMemo.Get().stageW + boolToFloat32(vs.geomMemo.Get().curSidebarW < 0.5) }
			ui.Row().Key("stage-top-host").Style(
				s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Align(s.Stretch), s.Overflow(s.Clip),
				s.Padding(func() s.Edges {
					ls, g := vs.layoutMemo.Get(), vs.geomMemo.Get()
					if g.slide.MaxProgress > 0 {
						return s.Edges{}
					}
					room, pw := max(ls.panelTogglePad, ls.panelToggleRight-kit.CardInset+36), float32(0)
					if iw := kit.SplitShellWidth(max(float32(0), g.geom.TargetInnerW), g.slide.PanelProgress); !g.slide.SingleStacked && (ls.panelOpen || iw >= 0.5) {
						pw = 1 + iw
					}
					return s.Pad(0, max(float32(10), room-pw), 0, 0)
				}),
			).Hidden(func() bool { return vs.maxProgress() >= 1 }).Children(func() {
				a.buildStageTopSlot(palRes, baseTopW, vs.stageFrozen, vs.stageVeilProgress, vs.vibrancy, func() {
					if tk.splitTop {
						ui.DynamicOn(func() [3]float32 {
							g := vs.geomMemo.Get()
							return [3]float32{g.stageW, g.stageH, g.titlePadLeft}
						}, func(d [3]float32) {
							if a.stage != nil {
								a.stage.BuildStageTopRow(d[0], d[1], d[2], 0, a.makeStageTitleRenderer(palRes))
							}
						})
						return
					}
					ui.Row().Key("chat-top-row").Style(
						s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Align(s.Center), s.Gap(6), s.Overflow(s.Clip),
						s.Padding(func() s.Edges { return s.Pad(0, 0, 0, vs.geomMemo.Get().titlePadLeft) }),
					).DragWindow().Children(func() {
						ui.DynamicOn(a.topTitleKey, func(tk topTitleKey) {
							a.buildTopTitleContent(palRes, tk, vs.geomMemo.Peek().stageW, vs.geomMemo.Peek().targetStageW)
						})
					})
				})
				pillSlot("stage-top-pill", notCorner, func() s.Edges { return s.Pad(0, 0, 0, 8) })
			})
			if !tk.singleStacked {
				panelframe.BuildPanelTopRowLive(&a.App, &a.panels.frame, panelframe.PanelTopRowLiveLayout{
					PanelW: func() float32 { return 1 + vs.geomMemo.Get().geom.TargetInnerW }, PanelProgress: vs.panelProgress,
					MaxProgress: vs.maxProgress, LeftPad: func() float32 { return vs.geomMemo.Get().panelTopLeftPad },
					RightPad: func() float32 { return vs.layoutMemo.Get().panelTogglePad }, Compact: vs.narrowDrawer,
					Trailing: func() {
						pillSlot("panel-corner-pill", vs.pillInCorner, func() s.Edges {
							ls := vs.layoutMemo.Get()
							return s.Pad(0, max(float32(0), ls.panelToggleRight-kit.CardInset+36-ls.panelTogglePad), 0, 8)
						})
					},
				})
			}
		})
	})
}

func (a *app) resolveStagePane(req deskstage.PaneRenderReq) *pane.ChatPane {
	m, id := a.EnsurePanes(), cmp.Or(req.PaneID, pane.PrimaryID)
	if id == "left" {
		id = pane.PrimaryID
	} else if id == "right" {
		id = pane.SecondaryID
	}
	cp := m.PaneByID(id)
	if cp == nil {
		cp = pane.NewChatPane(id, pane.ModeFull)
		if id == pane.SecondaryID {
			m.Secondary = cp
		}
	}
	cp.Mode, cp.SessionID = pane.ModeFull, req.SessionID
	if req.IsChild {
		cp.Mode = pane.ModeChild
	}
	cp.StageW, cp.StageH = cmp.Or(req.Width, cp.StageW), cmp.Or(req.Height, cp.StageH)
	return cp
}

func (a *app) buildStagePaneTitleControls(palRes ui.Reader[theme.Palette], req deskstage.StagePaneTopRowReq) {
	cp, keySuffix := a.resolveStagePane(deskstage.PaneRenderReq{PaneID: req.PaneID, SessionID: req.SessionID}), cmp.Or(req.PaneID, req.Side)
	a.sessions.BuildChatTitleControlForPane(req.SessionID, cp)
	ui.Spacer().Style(s.MinWidth(4))
	if req.SessionID != "" {
		if req.Focused && cp.StageW > 0 {
			mainWin := a.MainWindow()
			if _, changed := mainWin.EnvCard.SyncStageWidthQuiet(cp.StageW); changed {
				ui.Current().Post(mainWin.EnvCard.Touch)
			}
		}
		deskoverlays.BuildEnvironmentToggleFor(&a.App, &a.desktop.overlays, req.SessionID, "split-"+keySuffix+"-", req.Focused)
	}
	if req.Split && req.OnClose != nil {
		action.IconButton(action.IconSpec{
			Key: "split-close-" + keySuffix, Icon: icons.Close, Label: req.CloseTip, Tooltip: req.CloseTip,
			Size: 28, IconSize: 13, Radius: palRes.Peek().RBtn, ShrinkZero: true, OnClick: req.OnClose,
		})
	}
}

func (a *app) makeStageTitleRenderer(palRes ui.Reader[theme.Palette]) func(deskstage.StagePaneTopRowReq) {
	return func(req deskstage.StagePaneTopRowReq) {
		ui.Row().Key("split-"+req.PaneID+"-top-full").Style(
			s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Align(s.Center), s.Gap(6), s.Overflow(s.Clip),
			s.Padding(0, req.PadRight, 0, req.PadLeft),
		).DragWindow().Children(func() { a.buildStagePaneTitleControls(palRes, req) })
	}
}

func (a *app) makeStagePaneRenderer(palRes ui.Reader[theme.Palette], rightPad float32) func(deskstage.PaneRenderReq) {
	lineFloat := theme.ColorOf(palRes, func(cur theme.Palette) s.Color { return cur.LineFloat })
	return func(req deskstage.PaneRenderReq) {
		cp := a.resolveStagePane(req)
		if req.SessionID != "" && a.Views[req.SessionID] == nil && a.RT != nil && a.RT.Data != nil && a.RT.Data.Store != nil {
			a.sessions.ShowSession(req.SessionID)
		}
		mainWin := a.MainWindow()
		prevRender, prevStageW, prevStageH := mainWin.RenderPane, a.ChatSplit.StageW, a.ChatSplit.StageH
		mainWin.RenderPane = cp
		defer func() {
			mainWin.RenderPane, a.ChatSplit.StageW, a.ChatSplit.StageH = prevRender, prevStageW, prevStageH
		}()
		if req.Width > 0 {
			cp.StageW, a.ChatSplit.StageW = req.Width, req.Width
		}
		if req.Height > 0 {
			cp.StageH, a.ChatSplit.StageH = req.Height, req.Height
		}
		if !req.Split || runtime.GOOS == "darwin" {
			chattranscript.BuildChatPaneFor(&a.App, &a.chat.transcript, cp)
			return
		}
		keyPrefix, padRight := "split-"+cp.ID+"-", float32(8)
		if cp.ID == pane.SecondaryID && rightPad > padRight {
			padRight = rightPad
		}
		ui.Column().Key(keyPrefix+"card-col").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			topAttrs := []s.Attr{
				s.Height(kit.MainToolbarHeight), s.NoShrink(true), s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Overflow(s.Clip),
				s.Padding(0, padRight, 0, 10), s.BorderWidth(0, 0, 1, 0), s.BorderColor(lineFloat),
			}
			if !req.Focused {
				topAttrs = append(topAttrs, s.Opacity(0.6))
			}
			ui.Row().Key(keyPrefix + "card-top").Style(topAttrs...).Children(func() {
				a.buildStagePaneTitleControls(palRes, deskstage.StagePaneTopRowReq{
					PaneID: cp.ID, SessionID: req.SessionID, Focused: req.Focused, Split: true,
					Width: req.Width, Height: req.Height, CloseTip: req.HeaderSlot.CloseTip,
					OnClose: req.HeaderSlot.OnClose, OnFocus: req.OnFocus,
				})
			})
			ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
				chattranscript.BuildChatPaneFor(&a.App, &a.chat.transcript, cp)
			})
		})
	}
}
