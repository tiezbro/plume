// stage_view.go 负责主窗口对话舞台宽度计算、多窗格分屏顶栏/内容渲染器、
// 对话流可见插件卡片视口同步与协作子会话无锁角色策略表。
package shell

import (
	"cmp"
	"math"
	"runtime"
	"slices"
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	chattranscript "plume/internal/app/chat/transcript"
	deskoverlays "plume/internal/app/desktop/overlays"
	deskstage "plume/internal/app/desktop/stage"
	panelframe "plume/internal/app/panel/frame"
	"plume/internal/app/shell/pluginui"
	sidebarrail "plume/internal/app/sidebar/rail"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/agent"
	"plume/internal/core/agent/prompt"
	collabsubagents "plume/internal/plugin/builtin/collab/subagents"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const collabRolePolicyHookName = "plume.collab.role-policy"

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
	narrowDrawer := winW < kit.CompactWindowWidth
	inlineOpen := a.SidebarOpen && !narrowDrawer
	sidebarW, _ := sidebarrail.SidebarWidthFor(&a.App, winW)
	inlineF := boolToFloat32(inlineOpen)
	curSidebarW := kit.SplitShellWidth(sidebarW, inlineF)
	leftInset := kit.CardInset * (1 - inlineF)
	panelW, _, _ := panelframe.PanelWidthFor(&a.App, &a.panels.frame, winW, sidebarW*inlineF)
	frameInnerW := max(float32(1), winW-curSidebarW-leftInset-kit.CardInset-2)
	stacked := false
	if a.ChatSplit.StageH > 0 {
		stacked = panelframe.ShouldStackSinglePanel(&a.App, frameInnerW+2, a.ChatSplit.StageH, false)
	}
	open := a.panelCtrl.IsPanelOpen()
	wantMax := open && a.panelCtrl.IsMaximized()
	slide := panelframe.PanelSlideLayout{
		Open:           open,
		WantMax:        wantMax,
		PanelProgress:  boolToFloat32(open),
		MaxProgress:    boolToFloat32(wantMax),
		FullyMaximized: wantMax,
		SingleStacked:  stacked && !wantMax,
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
		hasPlanDock := sv != nil && chattranscript.HasRightDockedPlan(&a.App, sv)
		if a.Prefs.EnvironmentCardPrefs().Open || hasPlanDock {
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
	base, mode, share := a.ChatMaxWidth(), float32(0), a.ChatSplit.Share
	if !stageActive && !a.Composer.Panes.IsSplit() {
		return base
	}
	if stageActive {
		mode += 10000
	}
	if a.Composer.Panes.IsSplit() {
		mode += 20000
	}
	if share <= 0 {
		share = 0.5
	}
	return base + mode + float32(math.Round(float64(share)*1000))
}
func (a *app) buildStageBodySlot(
	palRes ui.Reader[theme.Palette],
	baseStageW func() float32,
	freeze func() bool,
	maxProgress func() float32,
	content func(),
) {
	panelframe.BuildFrozenStageSlot(
		"main-stage-clip",
		"main-stage-inner",
		baseStageW,
		freeze,
		freeze,
		maxProgress,
		func() (s.Color, bool) { return palRes.Peek().Shell, freeze() },
		content,
	)
}

func (a *app) buildStageTopSlot(
	palRes ui.Reader[theme.Palette],
	baseTopW func() float32,
	freeze func() bool,
	maxProgress func() float32,
	vibrancy ui.Reader[bool],
	content func(),
) {
	panelframe.BuildFrozenStageSlot(
		"stage-top-clip",
		"stage-top-inner",
		baseTopW,
		freeze,
		func() bool { return freeze() || maxProgress() > 0 },
		maxProgress,
		func() (s.Color, bool) { return palRes.Peek().WindowOuterColor(false), !vibrancy.Peek() },
		content,
	)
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
				s.Height(kit.MainToolbarHeight), s.NoShrink(true), s.Width(s.Fill), s.Align(s.Center), s.Gap(6),
				s.Padding(func() s.Edges { return s.Pad(0, geomMemo.Get().chatPadRight, 0, 10) }),
				s.Dynamic(func() s.Attr {
					if titleMemo.Get().show {
						return s.Of(s.BorderWidth(0, 0, 1, 0), s.BorderColor(lineFloat()))
					}
					return s.Attr{}
				}),
			).Children(func() {
				ui.DynamicOn(titleMemo.Get, func(tk topTitleKey) {
					stageW := geomMemo.Peek().stageW
					if tk.show {
						mainWin := a.MainWindow()
						if _, changed := mainWin.EnvCard.SyncStageWidthQuiet(stageW); changed {
							ui.Current().Post(mainWin.EnvCard.Touch)
						}
						a.sessions.BuildChatTitleControl()
						ui.Spacer().Style(s.MinWidth(4))
						a.buildMainSessionToolbar(palRes, stageW)
					} else {
						ui.Spacer()
						sidebarrail.BuildTopRightMetersInline(&a.App, &a.sidebar.rail, stageW, false)
					}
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
			stageH := g.stageH
			if a.ChatSplit.StageH > 0 {
				stageH = a.ChatSplit.StageH
			}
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
	ui.Row().Key("shell-top-row").Style(
		s.Height(func() s.Length { return s.Px(vs.layoutMemo.Get().topInsetH) }), s.NoShrink(true), s.Width(s.Fill),
		s.Padding(0, kit.CardInset, 0, 0), s.Align(s.Stretch),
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
			splitTop := a.stage != nil && a.stage.IsSplitRendered(ls.winW, g.stageW)
			return topKey{singleStacked: g.slide.SingleStacked, splitTop: splitTop}
		})
		ui.DynamicOn(topMemo.Get, func(tk topKey) {
			if tk.standalone {
				pageToolbarFn := a.resolvePageToolbarFn(palRes)
				ui.Row().Key("ext-top-drag").Style(
					s.Grow(1),
					s.MinWidth(0),
					s.Height(s.Fill),
					s.Align(s.Center),
					s.Padding(func() s.Edges { return s.Pad(0, 14, 0, vs.geomMemo.Get().titlePadLeft) }),
				).DragWindow().Children(func() {
					if pageToolbarFn != nil {
						ui.Row().Key("page-toolbar-slot").Style(s.Height(28), s.Align(s.Center), s.Gap(4)).Children(pageToolbarFn)
					}
					ui.Spacer()
					sidebarrail.BuildTopRightMetersInline(&a.App, &a.sidebar.rail, vs.layoutMemo.Peek().winW, false)
				})
				return
			}
			baseTopW := func() float32 {
				g := vs.geomMemo.Get()
				if g.curSidebarW < 0.5 {
					return g.stageW + 1
				}
				return g.stageW
			}
			a.buildStageTopSlot(palRes, baseTopW, vs.stageFrozen, vs.stageVeilProgress, vs.vibrancy, func() {
				if tk.splitTop {
					ui.DynamicOn(func() [4]float32 {
						g := vs.geomMemo.Get()
						return [4]float32{g.stageW, g.stageH, g.titlePadLeft, g.chatPadRight}
					}, func(dims [4]float32) {
						if a.stage != nil {
							a.stage.BuildStageTopRow(dims[0], dims[1], dims[2], dims[3], a.makeStageTitleRenderer(palRes))
						}
					})
					return
				}
				ui.Row().Key("chat-top-row").Style(
					s.Grow(1),
					s.MinWidth(0),
					s.Height(s.Fill),
					s.Align(s.Center),
					s.Gap(6),
					s.Padding(func() s.Edges {
						g := vs.geomMemo.Get()
						return s.Pad(0, g.chatPadRight, 0, g.titlePadLeft)
					}),
				).DragWindow().Children(func() {
					ui.DynamicOn(a.topTitleKey, func(tk topTitleKey) {
						stageW := vs.geomMemo.Peek().stageW
						if tk.show {
							mainWin := a.MainWindow()
							if _, changed := mainWin.EnvCard.SyncStageWidthQuiet(stageW); changed {
								ui.Current().Post(mainWin.EnvCard.Touch)
							}
							a.sessions.BuildChatTitleControl()
							ui.Spacer().Style(s.MinWidth(4))
							a.buildMainSessionToolbar(palRes, stageW)
						} else {
							ui.Spacer()
							sidebarrail.BuildTopRightMetersInline(&a.App, &a.sidebar.rail, stageW, false)
						}
					})
				})
			})
			if !tk.singleStacked {
				panelframe.BuildPanelTopRowLive(&a.App, &a.panels.frame, panelframe.PanelTopRowLiveLayout{
					PanelW:        func() float32 { return 1 + vs.geomMemo.Get().geom.TargetInnerW },
					PanelProgress: vs.panelProgress,
					MaxProgress:   vs.maxProgress,
					LeftPad:       func() float32 { return vs.geomMemo.Get().panelTopLeftPad },
					RightPad:      func() float32 { return vs.layoutMemo.Get().panelTogglePad },
					Compact:       vs.narrowDrawer,
				})
			}
		})
	})
}

func (a *app) resolveStagePane(req deskstage.PaneRenderReq) *pane.ChatPane {
	m, id := a.EnsurePanes(), req.PaneID
	if id == "" || id == "left" {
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
	if req.Width > 0 {
		cp.StageW = req.Width
	}
	if req.Height > 0 {
		cp.StageH = req.Height
	}
	return cp
}
func (a *app) buildStagePaneTitleControls(palRes ui.Reader[theme.Palette], req deskstage.StagePaneTopRowReq) {
	cp, keySuffix := a.resolveStagePane(deskstage.PaneRenderReq{PaneID: req.PaneID, SessionID: req.SessionID}), req.PaneID
	if keySuffix == "" {
		keySuffix = req.Side
	}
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
			Key:        "split-close-" + keySuffix,
			Icon:       icons.Close,
			Label:      req.CloseTip,
			Tooltip:    req.CloseTip,
			Size:       28,
			IconSize:   13,
			Radius:     palRes.Peek().RBtn,
			ShrinkZero: true,
			OnClick:    req.OnClose,
		})
	}
}
func (a *app) makeStageTitleRenderer(palRes ui.Reader[theme.Palette]) func(deskstage.StagePaneTopRowReq) {
	return func(req deskstage.StagePaneTopRowReq) {
		ui.Row().Key("split-"+req.PaneID+"-top-full").Style(
			s.Grow(1),
			s.MinWidth(0),
			s.Height(s.Fill),
			s.Align(s.Center),
			s.Gap(6),
			s.Padding(0, req.PadRight, 0, req.PadLeft),
		).DragWindow().Children(func() {
			a.buildStagePaneTitleControls(palRes, req)
		})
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
				s.Height(kit.MainToolbarHeight),
				s.NoShrink(true),
				s.Width(s.Fill),
				s.Align(s.Center),
				s.Gap(6),
				s.Padding(0, padRight, 0, 10),
				s.BorderWidth(0, 0, 1, 0),
				s.BorderColor(lineFloat),
			}
			if !req.Focused {
				topAttrs = append(topAttrs, s.Opacity(0.6))
			}
			ui.Row().Key(keyPrefix + "card-top").Style(topAttrs...).Children(func() {
				a.buildStagePaneTitleControls(palRes, deskstage.StagePaneTopRowReq{
					PaneID:    cp.ID,
					SessionID: req.SessionID,
					Focused:   req.Focused,
					Split:     true,
					Width:     req.Width,
					Height:    req.Height,
					CloseTip:  req.HeaderSlot.CloseTip,
					OnClose:   req.HeaderSlot.OnClose,
					OnFocus:   req.OnFocus,
				})
			})
			ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
				chattranscript.BuildChatPaneFor(&a.App, &a.chat.transcript, cp)
			})
		})
	}
}

func (a *app) recordVisiblePluginCodeBlock(paneID, blockID string) {
	if a == nil || blockID == "" {
		return
	}
	paneKey := cmp.Or(paneID, "primary")
	if a.frameVisibleCodeBlocks == nil {
		a.frameVisibleCodeBlocks = map[string]map[string]struct{}{}
	}
	set := a.frameVisibleCodeBlocks[paneKey]
	if set == nil {
		set = map[string]struct{}{}
		a.frameVisibleCodeBlocks[paneKey] = set
	}
	set[blockID] = struct{}{}
}

// syncVisiblePluginCards 根据本帧对话流虚拟列表实际渲染的调用、投递、对话富卡与代码块集合同步卡片 WebView 视口可见态，驱动离屏回收。
func (a *app) syncVisiblePluginCards(paneID, sessionID string, visible chattranscript.VisiblePluginCards) {
	if a.pluginUIMgr == nil {
		return
	}
	paneKey := cmp.Or(paneID, "primary")
	var codeBlocks map[string]struct{}
	if a.frameVisibleCodeBlocks != nil {
		codeBlocks = a.frameVisibleCodeBlocks[paneKey]
		delete(a.frameVisibleCodeBlocks, paneKey)
	}
	cur := map[string]struct{}{}
	if rt := a.pluginRT.Load(); rt != nil && (len(visible.CallIDs) > 0 || len(visible.DeliverySeqs) > 0 || len(visible.ConversationCardIDs) > 0 || len(codeBlocks) > 0) {
		for _, e := range rt.CatalogSnapshot() {
			if e.Status == "enabled" {
				pluginui.CollectVisibleCardSurfaceIDs(e.ID, e.UISlots, sessionID, visible.CallIDs, visible.DeliverySeqs, visible.ConversationCardIDs, codeBlocks, cur)
			}
		}
	}
	for sid := range cur {
		a.pluginUIMgr.MarkCardVisible(sid, true)
	}
	if a.visiblePluginCards == nil && len(cur) == 0 {
		return
	}
	if a.visiblePluginCards == nil {
		a.visiblePluginCards = map[string]map[string]struct{}{}
	}
	prev := a.visiblePluginCards[paneKey]
	if len(cur) == 0 {
		delete(a.visiblePluginCards, paneKey)
	} else {
		a.visiblePluginCards[paneKey] = cur
	}
	for oldID := range prev {
		if _, still := cur[oldID]; still {
			continue
		}
		visibleElsewhere := false
		for otherPane, set := range a.visiblePluginCards {
			if _, ok := set[oldID]; otherPane != paneKey && ok {
				visibleElsewhere = true
				break
			}
		}
		if !visibleElsewhere {
			a.pluginUIMgr.MarkCardVisible(oldID, false)
		}
	}
}

// collabRolePolicyStore 以纯 string 键 sync.Map 维护子会话角色工具边界与附加系统提示词（零互斥锁、无 UI 指针键）。
type collabRolePolicyStore struct {
	policies sync.Map // sessionID(string) -> capext.RoleToolPolicy
}

func (s *collabRolePolicyStore) Apply(policy capext.RoleToolPolicy) {
	if sid := strings.TrimSpace(policy.SessionID); s != nil && sid != "" {
		policy.SessionID = sid
		s.policies.Store(sid, policy)
	}
}

func (s *collabRolePolicyStore) Clear(sessionID string) {
	if sid := strings.TrimSpace(sessionID); s != nil && sid != "" {
		s.policies.Delete(sid)
	}
}

func (s *collabRolePolicyStore) Lookup(sessionID string) (capext.RoleToolPolicy, bool) {
	if sid := strings.TrimSpace(sessionID); s != nil && sid != "" {
		if raw, ok := s.policies.Load(sid); ok {
			pol, valid := raw.(capext.RoleToolPolicy)
			return pol, valid
		}
	}
	return capext.RoleToolPolicy{}, false
}

func (s *collabRolePolicyStore) WrapToolFilter(base agent.SessionToolFilter) agent.SessionToolFilter {
	return func(sessionID string, t agent.Tool) bool {
		if base != nil && !base(sessionID, t) {
			return false
		}
		pol, ok := s.Lookup(sessionID)
		if t == nil || !ok {
			return true
		}
		name := strings.ToLower(strings.TrimSpace(t.Definition().Name))
		shortName := name[strings.LastIndex(name, "/")+1:]
		if matchesPolicyToolList(pol.ToolDenylist, name, shortName) {
			return false
		}
		if len(pol.ToolAllowlist) > 0 && !matchesPolicyToolList(pol.ToolAllowlist, name, shortName) {
			return false
		}
		return !pol.ReadOnly || t.ReadOnly() || shortName == collabsubagents.ToolYield || shortName == "todo_write"
	}
}

func matchesPolicyToolList(list []string, fullName, shortName string) bool {
	return slices.ContainsFunc(list, func(item string) bool {
		n := strings.ToLower(strings.TrimSpace(item))
		return n != "" && (n == fullName || n == shortName)
	})
}

type rolePolicyPromptHook struct{ store *collabRolePolicyStore }

func (h rolePolicyPromptHook) StaticPromptSections(ctx agent.PromptHookContext) []prompt.Section {
	pol, ok := h.store.Lookup(ctx.SessionID)
	if !ok || strings.TrimSpace(pol.SystemPromptAppend) == "" {
		return nil
	}
	return []prompt.Section{{
		ID:       "collab:role-policy:" + cmp.Or(strings.TrimSpace(pol.Role), "subagent"),
		Category: "role",
		Text:     strings.TrimSpace(pol.SystemPromptAppend),
	}}
}

func (rolePolicyPromptHook) DynamicPromptSections(agent.PromptHookContext) []prompt.Section {
	return nil
}

func (s *collabRolePolicyStore) AgentHook() agent.Hook {
	return agent.Hook{
		Name:       collabRolePolicyHookName,
		Order:      15,
		PromptHook: rolePolicyPromptHook{store: s},
		SessionReadOnly: func(sessionID string) bool {
			pol, ok := s.Lookup(sessionID)
			return ok && pol.ReadOnly
		},
	}
}
