// app_overlays.go 统一挂载主窗口常驻浮层、弹出菜单、确认弹窗、灯箱与顶部提示条，保证退场动画完整播完。
package overlays

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	deskannotate "plume/internal/app/desktop/annotate"
	envreg "plume/internal/app/desktop/overlays/environment"
	"plume/internal/app/state"
	envview "plume/internal/app/state/environment"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/ui/molecules/overlay"
)

// BuildGlobalOverlaysLive 挂载主窗口常驻浮层，支持动态顶栏内边距读取函数（供 shell/view.go 选用）。
func BuildGlobalOverlaysLive(a *state.App, h *Host, drawerTopFn func() float32) {
	newView(a, h).buildGlobalOverlaysWithTop(0, drawerTopFn)
}

func callOverlay(fn func()) {
	if fn != nil {
		fn()
	}
}

func callOverlayAtLive(fn func(float32), fixed float32, liveFn func() float32) {
	if fn == nil {
		return
	}
	if liveFn == nil {
		fn(fixed)
		return
	}
	ui.DynamicOn(liveFn, func(top float32) {
		fn(top)
	})
}

func (a *view) showPopoverOverlay(fn func(), cond func() bool, domains ...kit.UIDomain) {
	if fn == nil {
		return
	}
	overlay.PopoverHost(func() bool {
		if len(domains) == 0 {
			a.app.Signals.Watch(kit.DomainOverlays)
		} else {
			for _, d := range domains {
				a.app.Signals.Watch(d)
			}
		}
		return cond()
	}, overlay.PopoverHostOptions{}, fn)
}

func (a *view) showOverlay(fn func(), cond func() bool, domains ...kit.UIDomain) {
	if fn == nil {
		return
	}
	ui.Show(func() bool {
		if len(domains) == 0 {
			a.app.Signals.Watch(kit.DomainOverlays)
		} else {
			for _, d := range domains {
				a.app.Signals.Watch(d)
			}
		}
		return cond()
	}, fn)
}

func (a *view) showPopoverByCond(fn func(), cond func() bool) {
	if fn == nil {
		return
	}
	overlay.PopoverHost(cond, overlay.PopoverHostOptions{}, fn)
}

func (a *view) showByCond(fn func(), cond func() bool) {
	if fn == nil {
		return
	}
	ui.Show(cond, fn)
}

func (a *view) buildGlobalOverlays(drawerTop float32) {
	a.buildGlobalOverlaysWithTop(drawerTop, nil)
}

func (a *view) buildPaneOverlays(win *state.WindowScope, ps *state.PaneScope, b *OverlayBuilders) {
	if win == nil || ps == nil {
		return
	}
	paneSig := ps.PaneSignals()
	if b.BuildPermissionMenu != nil {
		a.showPopoverOverlay(func() { b.BuildPermissionMenu(win, ps) }, func() bool {
			_ = paneSig.PermOpen.Get()
			return ps.PermOpen
		}, kit.DomainOverlays)
	}
	a.showPopoverByCond(func() { a.buildContextPopoverFor(win, ps) }, paneSig.ContextMenuOpen.Get)
	a.showPopoverOverlay(func() { a.buildQuotePreviewPopoverFor(win, ps) }, func() bool {
		return ps.Pane != nil && ps.Pane.EnsureComposer().QuotePreviewID != ""
	}, kit.DomainOverlays, kit.DomainComposer)
	if b.BuildComposerAutocompletePopover != nil {
		a.showPopoverOverlay(func() { b.BuildComposerAutocompletePopover(win, ps) }, func() bool {
			return ps.Pane != nil && ps.Pane.EnsureComposer().Ac.Open
		}, kit.DomainOverlays, kit.DomainComposer)
	}
	if b.BuildThinkingMenu != nil {
		a.showPopoverOverlay(func() { b.BuildThinkingMenu(win, ps) }, func() bool {
			_ = paneSig.ThinkingOpen.Get()
			return ps.ThinkingOpen
		}, kit.DomainOverlays)
	}
	if b.BuildModelMenu != nil {
		a.showPopoverByCond(func() { b.BuildModelMenu(win, ps) }, paneSig.ModelMenuOpen.Get)
	}
}

func (a *view) buildGlobalOverlaysWithTop(drawerTop float32, drawerTopFn func() float32) {
	// 常驻 Overlay 节点以保证退场动画播完；同时挂载主窗专属粗→细差量桥接避免旧路径漏同步。
	ui.Overlay(func() {})
	win := a.app.MainWindow()
	ovSig := win.OverlaySignals()
	win.BindOverlaysDomainBridge()
	host := a.host.orEmpty()
	b := host.Builders
	if b == nil {
		b = &OverlayBuilders{}
	}
	anchorInPopout := func() bool { return a.app.IsPopoutPaneID(win.AnchorPaneID) }
	winOwnsShared := func(ownerWinID string) bool { return ownerWinID == "" || ownerWinID == win.WindowID }

	callOverlayAtLive(b.BuildSidebarDrawer, drawerTop, drawerTopFn)
	if b.BuildSessionMenu != nil {
		a.showPopoverOverlay(func() { b.BuildSessionMenu(win) }, func() bool {
			return a.app.SessionList.Menu != nil && winOwnsShared(a.app.SessionList.Menu.WindowID) && !(a.app.SessionList.Menu.BelowAnchor && anchorInPopout())
		}, kit.DomainOverlays, kit.DomainSidebar)
	}
	a.showPopoverOverlay(b.BuildProjectMenu, func() bool {
		return a.app.Workspace.ProjectMenu != nil
	}, kit.DomainOverlays, kit.DomainSidebar)
	a.showPopoverOverlay(b.BuildProjectSortMenu, func() bool {
		return a.app.SessionList.ProjectSortMenuOpen
	}, kit.DomainOverlays, kit.DomainSidebar)
	a.showPopoverOverlay(b.BuildSidebarShortcutsPicker, func() bool {
		return a.app.SessionList.Shortcuts.HasOverlay()
	}, kit.DomainOverlays, kit.DomainSidebar)
	if b.BuildProjectPickerPopover != nil {
		a.showPopoverOverlay(func() { b.BuildProjectPickerPopover(win) }, func() bool {
			return !anchorInPopout() && a.app.Workspace.ProjectPickerOpen && winOwnsShared(a.app.Workspace.ProjectPickerWindowID)
		}, kit.DomainOverlays, kit.DomainComposer)
	}
	if b.BuildBranchMenuPopover != nil {
		a.showPopoverOverlay(func() { b.BuildBranchMenuPopover(win) }, func() bool {
			return !anchorInPopout() && a.app.Workspace.BranchMenuOpen && winOwnsShared(a.app.Workspace.BranchMenuWindowID)
		}, kit.DomainOverlays, kit.DomainComposer)
	}
	a.buildNotifyMenu(win)
	callOverlay(b.BuildRailMeterPopover)

	// 按持久 PaneScope 分别挂载主/副分屏与可见子窗格的独立弹层宿主，彻底隔离左右分屏菜单与补全锚点。
	panesMemo := ui.NewMemoFunc(func() []string {
		a.app.Signals.Watch(kit.DomainLayout)
		a.app.Signals.Watch(kit.DomainOverlays)
		a.app.Signals.Watch(kit.DomainChat)
		return win.ActiveOverlayPaneIDs()
	}, slices.Equal)
	ui.For(panesMemo, func(id string) string { return id }, func(paneID string) {
		a.buildPaneOverlays(win, win.Pane(paneID), b)
	})

	a.showPopoverOverlay(b.BuildPanelAddMenu, func() bool {
		return a.host.IsPanelAddMenuOpen != nil && a.host.IsPanelAddMenuOpen()
	}, kit.DomainOverlays, kit.DomainPanel)
	a.showPopoverOverlay(b.BuildStartPaneOverlays, func() bool {
		return a.host.HasStartPaneMenuOpen != nil && a.host.HasStartPaneMenuOpen()
	}, kit.DomainOverlays, kit.DomainPanel)
	a.showPopoverByCond(func() { a.buildEnvironmentOverlays(win) }, func() bool {
		_ = win.EnvCard.Version()
		_ = win.EnvRuntime.Version()
		_ = ovSig.EnvCardOverlayOpen.Get()
		return win.EnvCard.HasOpenOverlay() || win.EnvRuntime.HasOpenMenu()
	})
	callOverlay(b.BuildDiagnosticsOverlays)
	a.showOverlay(b.BuildEnvCommitDialogOverlay, func() bool {
		return a.host.HasEnvCommitDialog != nil && a.host.HasEnvCommitDialog()
	}, kit.DomainOverlays)
	a.buildCmdKOverlay(win)
	callOverlay(b.BuildSettingsOverlay)
	callOverlay(b.BuildPluginNativeOverlays)
	ui.Show(func() bool {
		a.app.Signals.Watch(kit.DomainSettings)
		a.app.Signals.Watch(kit.DomainOverlays)
		return a.app.Settings.SettingsOpen
	}, func() {
		callOverlay(b.BuildSettingsModelsOverlays)
		callOverlay(b.BuildCommandsSettingsOverlays)
		callOverlay(b.BuildPersonalizationSettingsOverlays)
		callOverlay(b.BuildScriptsSettingsOverlays)
		callOverlay(b.BuildSettingsExtOverlays)
	})
	callOverlay(b.BuildExtensionsOverlays)
	a.showOverlay(b.BuildUpdateDialog, func() bool {
		return b.IsUpdateDialogOpen != nil && b.IsUpdateDialogOpen()
	}, kit.DomainOverlays)
	a.showPopoverOverlay(b.BuildHeaderUpdatePopover, func() bool {
		return b.IsHeaderUpdatePopoverOpen != nil && b.IsHeaderUpdatePopoverOpen()
	}, kit.DomainOverlays)
	if b.BuildSessionRenameDialog != nil {
		a.showOverlay(func() { b.BuildSessionRenameDialog(win) }, func() bool {
			return a.app.SessionList.Rename != nil && win.OwnsSharedConfirm(a.app.SessionList.Rename.WindowID)
		}, kit.DomainOverlays, kit.DomainSidebar)
	}
	if b.BuildSessionDeleteDialog != nil {
		a.showOverlay(func() { b.BuildSessionDeleteDialog(win) }, func() bool {
			return a.app.SessionList.ConfirmDelete != nil && win.OwnsSharedConfirm(a.app.SessionList.ConfirmDelete.WindowID)
		}, kit.DomainOverlays, kit.DomainSidebar)
	}
	a.showOverlay(b.BuildProjectFoldersDialog, func() bool {
		return a.app.Workspace.ProjectFoldersModal != ""
	}, kit.DomainOverlays, kit.DomainSidebar)
	a.showOverlay(b.BuildProjectRemoveDialog, func() bool {
		return a.app.Workspace.ProjectRemoveConfirm != nil
	}, kit.DomainOverlays, kit.DomainSidebar)
	a.showOverlay(b.BuildProjectCreateDialog, func() bool {
		return a.app.Workspace.ProjectCreate != nil
	}, kit.DomainOverlays, kit.DomainSidebar)
	if b.BuildFullAccessConfirmDialog != nil {
		a.showByCond(func() { b.BuildFullAccessConfirmDialog(win) }, ovSig.FullAccessConfirm.Get)
	}
	a.showByCond(func() { a.buildRevertConfirmDialog(win) }, func() bool {
		return ovSig.RevertConfirm.Get() != nil
	})
	a.showByCond(func() { a.buildRevertWithFilesDialog(win) }, ovSig.WorkflowRevertOpen.Get)
	a.showByCond(func() { a.buildDeliveryUndoConfirmDialog(win) }, ovSig.WorkflowUndoOpen.Get)
	a.showByCond(func() { a.buildRetryConfirmDialog(win) }, func() bool {
		return a.app.RetryConfirmationInWindow(ovSig.RetryConfirm.Get(), "")
	})
	a.showOverlay(a.buildArchivedClearDialog, func() bool {
		return a.app.Settings.ArchivedClearConfirm
	}, kit.DomainOverlays, kit.DomainSettings)
	if b.BuildStorageAndArchiveConfirmDialogs != nil {
		a.showByCond(func() { b.BuildStorageAndArchiveConfirmDialogs(win) }, func() bool {
			return ovSig.StorageConfirmOpen.Get()
		})
	}
	if b.BuildTerminalCloseConfirmDialog != nil {
		a.showByCond(func() { b.BuildTerminalCloseConfirmDialog(win) }, func() bool {
			return ovSig.TerminalCloseConfirm.Get() != nil
		})
	}
	if b.BuildTerminalRenameDialog != nil {
		a.showByCond(func() { b.BuildTerminalRenameDialog(win) }, func() bool {
			return ovSig.TerminalRename.Get() != nil
		})
	}
	if b.BuildFilesConfirmDialogs != nil {
		a.showByCond(func() { b.BuildFilesConfirmDialogs(win) }, func() bool {
			return ovSig.FilesConfirmOpen.Get()
		})
	}
	if b.BuildFileCandidatesPopover != nil {
		a.showOverlay(func() { b.BuildFileCandidatesPopover(win) }, func() bool {
			return win.FileCandidates != nil && len(win.FileCandidates.Candidates) > 0 && !a.app.IsPopoutPaneID(win.FileCandidates.PaneID)
		}, kit.DomainOverlays)
	}
	if b.BuildModelSwitchConfirmDialog != nil {
		a.showByCond(func() { b.BuildModelSwitchConfirmDialog(win) }, func() bool {
			return ovSig.ModelSwitchConfirm.Get() != nil
		})
	}
	a.buildImageLightboxFor(win, func(lb *state.ImageLightboxState) bool {
		return lb != nil && len(lb.Images) > 0 && !a.app.IsPopoutPaneID(lb.PaneID)
	})
	if host.Annotate != nil {
		deskannotate.BuildOverlay(host.Annotate)
	}
	callOverlayAtLive(b.BuildSidebarHoverCard, drawerTop, drawerTopFn)
	callOverlay(b.BuildSidebarCarriedPill)
	a.buildToastViewport()
}

// buildSessionWindowOverlays 在独立会话窗口自身的 WindowScope/PaneScope 上挂载该窗独占弹层、确认框、Cmd+K 与灯箱。
func (a *view) buildSessionWindowOverlays(win *state.WindowScope, ps *state.PaneScope) {
	ui.Overlay(func() {})
	if win == nil || ps == nil || ps.Pane == nil {
		return
	}
	cp := ps.Pane
	ovSig := win.OverlaySignals()
	win.BindOverlaysDomainBridge()
	host := a.host.orEmpty()
	b := host.Builders
	if b == nil {
		b = &OverlayBuilders{}
	}
	isAnchor := func() bool { return win.AnchorPaneID == cp.ID }

	if b.BuildSessionMenu != nil {
		a.showPopoverOverlay(func() { b.BuildSessionMenu(win) }, func() bool {
			m := a.app.SessionList.Menu
			return m != nil && m.BelowAnchor && (m.WindowID == win.WindowID || (m.WindowID == "" && isAnchor()))
		}, kit.DomainOverlays, kit.DomainSidebar)
	}
	if b.BuildProjectPickerPopover != nil {
		a.showPopoverOverlay(func() { b.BuildProjectPickerPopover(win) }, func() bool {
			return a.app.Workspace.ProjectPickerOpen && (a.app.Workspace.ProjectPickerWindowID == win.WindowID || (a.app.Workspace.ProjectPickerWindowID == "" && isAnchor()))
		}, kit.DomainOverlays, kit.DomainComposer)
	}
	if b.BuildBranchMenuPopover != nil {
		a.showPopoverOverlay(func() { b.BuildBranchMenuPopover(win) }, func() bool {
			return a.app.Workspace.BranchMenuOpen && (a.app.Workspace.BranchMenuWindowID == win.WindowID || (a.app.Workspace.BranchMenuWindowID == "" && isAnchor()))
		}, kit.DomainOverlays, kit.DomainComposer)
	}
	a.buildPaneOverlays(win, ps, b)
	overlay.PopoverHost(func() bool {
		_ = win.EnvCard.Version()
		_ = win.EnvRuntime.Version()
		_ = ovSig.EnvCardOverlayOpen.Get()
		return win.EnvCard.HasOpenOverlay() || win.EnvRuntime.HasOpenMenu()
	}, overlay.PopoverHostOptions{}, func() {
		a.buildEnvironmentOverlaysFor(cp)
	})
	if b.BuildFileCandidatesPopover != nil {
		a.showPopoverOverlay(func() { b.BuildFileCandidatesPopover(win) }, func() bool {
			return win.FileCandidates != nil && len(win.FileCandidates.Candidates) > 0 && win.FileCandidates.PaneID == cp.ID
		}, kit.DomainOverlays)
	}
	a.buildCmdKOverlay(win)
	if b.BuildFullAccessConfirmDialog != nil {
		a.showByCond(func() { b.BuildFullAccessConfirmDialog(win) }, ovSig.FullAccessConfirm.Get)
	}
	a.showByCond(func() { a.buildRevertConfirmDialog(win) }, func() bool {
		return ovSig.RevertConfirm.Get() != nil
	})
	a.showByCond(func() { a.buildRevertWithFilesDialog(win) }, ovSig.WorkflowRevertOpen.Get)
	a.showByCond(func() { a.buildDeliveryUndoConfirmDialog(win) }, ovSig.WorkflowUndoOpen.Get)
	a.showByCond(func() { a.buildRetryConfirmDialog(win) }, func() bool {
		return a.app.RetryConfirmationInWindow(ovSig.RetryConfirm.Get(), cp.ID)
	})
	if b.BuildModelSwitchConfirmDialog != nil {
		a.showByCond(func() { b.BuildModelSwitchConfirmDialog(win) }, func() bool {
			return ovSig.ModelSwitchConfirm.Get() != nil
		})
	}
	if b.BuildSessionRenameDialog != nil {
		a.showOverlay(func() { b.BuildSessionRenameDialog(win) }, func() bool {
			return a.app.SessionList.Rename != nil && win.OwnsSharedConfirm(a.app.SessionList.Rename.WindowID)
		}, kit.DomainOverlays, kit.DomainSidebar)
	}
	if b.BuildSessionDeleteDialog != nil {
		a.showOverlay(func() { b.BuildSessionDeleteDialog(win) }, func() bool {
			return a.app.SessionList.ConfirmDelete != nil && win.OwnsSharedConfirm(a.app.SessionList.ConfirmDelete.WindowID)
		}, kit.DomainOverlays, kit.DomainSidebar)
	}
	a.buildImageLightboxFor(win, func(lb *state.ImageLightboxState) bool {
		return lb != nil && len(lb.Images) > 0 && lb.PaneID == cp.ID
	})
}

func (a *view) resolvedGitStatusForCWD(cwd string) *gitutil.Status {
	if a.app.Workspace.GitStatusPath == cwd && a.app.Workspace.GitStatus != nil {
		return a.app.Workspace.GitStatus
	}
	if cached, ok := a.app.Workspace.GitStatusCache[cwd]; ok {
		st := cached
		return &st
	}
	return nil
}

func mixGitStatusSig(h uint64, st *gitutil.Status) uint64 {
	if st == nil {
		return kit.FnvMixBool(h, false)
	}
	h = kit.FnvMixBool(kit.FnvMixBool(h, true), st.IsRepo)
	h = kit.FnvMixString(kit.FnvMixString(h, st.Branch), st.ErrReason)
	h = kit.FnvMixUint64(kit.FnvMixUint64(kit.FnvMixUint64(h, uint64(len(st.Changes))), uint64(st.Ahead)), uint64(st.Behind))
	return kit.FnvMixBool(h, st.Upstream != "")
}

func (a *view) watchEnvBandQuickSig(c *ui.Context, win *state.WindowScope, cwd string, envRt *envview.RuntimeState) uint64 {
	for _, d := range []kit.UIDomain{kit.DomainChat, kit.DomainComposer, kit.DomainSettings, kit.DomainSidebar, kit.DomainPanel, kit.DomainPlugins, kit.DomainOverlays} {
		_ = a.app.Signals.Watch(d)
	}
	_ = win.OverlaySignals().EnvCardRev.Get()
	_ = envRt.Version()
	prefs := a.app.Prefs.EnvironmentCardPrefs()
	h := kit.FnvMixString(kit.FnvMixString(14695981039346656037, cwd), c.Locale())
	h = kit.FnvMixBool(h, prefs.IsHidden(envreg.SectionQuickPanels))
	if st := a.resolvedGitStatusForCWD(cwd); st != nil && st.IsRepo {
		h = kit.FnvMixUint64(h, uint64(len(st.Changes)))
	}
	if a.host.PluginSnapshotVersion != nil {
		h = kit.FnvMixUint64(h, a.host.PluginSnapshotVersion())
	}
	return h
}

func (a *view) watchEnvBandHeadSig(c *ui.Context, win *state.WindowScope, sid, cwd string, envState *envview.State, envRt *envview.RuntimeState) uint64 {
	for _, d := range []kit.UIDomain{kit.DomainSettings, kit.DomainSidebar, kit.DomainChat, kit.DomainOverlays} {
		_ = a.app.Signals.Watch(d)
	}
	_ = win.OverlaySignals().EnvCardRev.Get()
	_, _ = envState.Version(), envRt.Version()
	prefs := a.app.Prefs.EnvironmentCardPrefs()
	projID, projectRoot := "", cwd
	if proj := a.app.ProjectForSession(sid); proj != nil {
		projID = proj.ID
		if strings.TrimSpace(proj.Path) != "" {
			projectRoot = proj.Path
		}
	}
	h := kit.FnvMixString(kit.FnvMixString(kit.FnvMixString(14695981039346656037, cwd), projID), c.Locale())
	h = kit.FnvMixString(h, a.app.Prefs.PreferredEditor)
	h = kit.FnvMixUint64(h, a.app.Signals.Watch(kit.DomainEditors))
	h = kit.FnvMixBool(kit.FnvMixBool(h, prefs.IsHidden(envview.SectionOpenIn)), prefs.IsHidden(envreg.SectionScripts))
	h = kit.FnvMixString(h, envRt.BusyScriptID)
	if a.app.RT != nil && a.app.RT.Ext != nil && a.app.RT.Ext.Scripts != nil && projID != "" {
		scList, _ := a.app.RT.Ext.Scripts.EffectiveForProject(projID)
		for _, sc := range scList {
			h = kit.FnvMixString(kit.FnvMixString(kit.FnvMixString(h, sc.ID), sc.Name), sc.Command)
		}
		if p, ok := a.app.RT.Ext.Scripts.PrimaryForProject(projID); ok {
			h = kit.FnvMixString(h, p.ID)
		}
	}
	if a.app.AgentRuntime.RunningScripts != nil && sid != "" {
		if rs := a.app.AgentRuntime.RunningScripts[sid]; rs != nil {
			h = kit.FnvMixString(kit.FnvMixUint64(kit.FnvMixString(h, rs.JobID), uint64(rs.Port)), rs.URL)
		}
	}
	if a.app.AgentRuntime.RepoScriptsCache.Root == strings.TrimSpace(projectRoot) {
		h = kit.FnvMixUint64(h, uint64(len(a.app.AgentRuntime.RepoScriptsCache.Scripts)))
	}
	return h
}

// watchEnvBandVCSSig 仅订阅目录与 Git 仓库真实状态，刻意剔除易抖的 GitStatusBusy、会话 ID 与消息条数，
// 确保同项目切会话命中 GitStatusCache 时 VCS 分区零重建、零闪烁。
func (a *view) watchEnvBandVCSSig(c *ui.Context, win *state.WindowScope, cwd string, envState *envview.State) uint64 {
	for _, d := range []kit.UIDomain{kit.DomainChat, kit.DomainComposer, kit.DomainSettings, kit.DomainSidebar, kit.DomainPanel, kit.DomainOverlays} {
		_ = a.app.Signals.Watch(d)
	}
	_ = win.OverlaySignals().EnvCardRev.Get()
	_ = envState.Version()
	prefs := a.app.Prefs.EnvironmentCardPrefs()
	h := kit.FnvMixString(kit.FnvMixString(14695981039346656037, cwd), c.Locale())
	h = kit.FnvMixBool(kit.FnvMixBool(h, prefs.IsHidden(envview.SectionGitBranch)), prefs.IsHidden(envview.SectionGitActions))
	h = kit.FnvMixBool(h, a.app.Workspace.BranchSwitching)
	gw := envState.GitWork
	h = kit.FnvMixBool(kit.FnvMixBool(kit.FnvMixBool(h, gw.Initializing), gw.Switching), gw.Committing)
	h = kit.FnvMixString(kit.FnvMixString(h, gw.ProgressLabel), gw.InlineSuccess)
	return mixGitStatusSig(h, a.resolvedGitStatusForCWD(cwd))
}

// watchEnvBandBodySig 仅聚合影响动态业务区的会话事实（子代理、侧边提问、后台任务、定时唤醒、引用、技能、计划与插件节），
// 绝不使用裸 len(sv.Messages)，避免普通对话流式输出时反复整区重建。
func (a *view) watchEnvBandBodySig(c *ui.Context, win *state.WindowScope, sid string, sv *state.SessionView, envState *envview.State, envRt *envview.RuntimeState) uint64 {
	for _, d := range []kit.UIDomain{kit.DomainChat, kit.DomainSettings, kit.DomainSidebar, kit.DomainPlugins, kit.DomainOverlays} {
		_ = a.app.Signals.Watch(d)
	}
	_ = win.OverlaySignals().EnvCardRev.Get()
	_, _ = envState.Version(), envRt.Version()
	prefs := a.app.Prefs.EnvironmentCardPrefs()
	h := kit.FnvMixString(kit.FnvMixString(14695981039346656037, c.Locale()), strings.Join(prefs.Hidden, "\x00"))
	h = kit.FnvMixBool(kit.FnvMixString(kit.FnvMixString(h, envRt.BusyJobID), envRt.BusyWakeupID), envState.AllReferences)
	if sid != "" {
		for _, s := range a.app.Sessions {
			if s.Archived || s.ParentID() != sid {
				continue
			}
			owner := strings.TrimSpace(s.Owner)
			if owner == "plume.subagents" || owner == "plume.side-chat" {
				svChild := a.app.Views[s.ID]
				running := svChild != nil && svChild.Loading
				h = kit.FnvMixBool(kit.FnvMixString(kit.FnvMixString(kit.FnvMixString(h, owner), s.ID), s.Title), running)
			}
		}
		if a.app.RT != nil && a.app.RT.Ext != nil && a.app.RT.Ext.BgJobs != nil {
			for _, j := range a.app.RT.Ext.BgJobs.List(sid) {
				h = kit.FnvMixString(kit.FnvMixString(h, j.ID), string(j.Status))
			}
			h = kit.FnvMixUint64(h, uint64(len(a.app.AgentRuntime.JobsPanel.Endpoints)))
		}
		if a.app.RT != nil && a.app.RT.Ext != nil && a.app.RT.Ext.Wakeups != nil {
			for _, w := range a.app.RT.Ext.Wakeups.List(sid) {
				h = kit.FnvMixBool(kit.FnvMixString(kit.FnvMixString(h, w.ID), string(w.Kind)), w.Running)
			}
		}
	}
	if sv != nil {
		for _, msg := range sv.Messages {
			if msg == nil {
				continue
			}
			if msg.Mine {
				for _, f := range msg.FileRefs {
					h = kit.FnvMixString(h, f.Path)
				}
				for _, img := range msg.Images {
					h = kit.FnvMixString(kit.FnvMixString(h, img.Path), img.Name)
				}
				for _, sk := range extractEnvDollarSkills(msg.Text) {
					h = kit.FnvMixString(h, sk)
				}
			}
			for _, img := range msg.ToolImages {
				h = kit.FnvMixString(kit.FnvMixString(h, img.Path), img.Name)
			}
			for _, tc := range msg.ToolCalls {
				if tc == nil {
					continue
				}
				if tc.Name == "submit_plan" && !tc.IsError && len(tc.Details) > 0 {
					h = kit.FnvMixUint64(kit.FnvMixString(h, tc.Id), uint64(len(tc.Details)))
				}
				low := strings.ToLower(strings.TrimSpace(tc.Name))
				if low == "skill" || low == "load_skill" || low == "use_skill" || strings.Contains(string(tc.Input), "SKILL.md") {
					h = kit.FnvMixUint64(kit.FnvMixString(h, tc.Id), uint64(len(tc.Input)))
				}
			}
		}
	}
	if a.host.PluginSnapshotVersion != nil {
		h = kit.FnvMixUint64(h, a.host.PluginSnapshotVersion())
	}
	return h
}

func (a *view) watchEnvBandFootSig(c *ui.Context, win *state.WindowScope, sv *state.SessionView) uint64 {
	_ = a.app.Signals.Watch(kit.DomainChat)
	_ = a.app.Signals.Watch(kit.DomainSettings)
	_ = win.OverlaySignals().EnvCardRev.Get()
	prefs := a.app.Prefs.EnvironmentCardPrefs()
	compCount := 0
	if sv != nil {
		compCount = len(sv.CompactionRuns)
	}
	h := kit.FnvMixString(14695981039346656037, c.Locale())
	return kit.FnvMixUint64(kit.FnvMixBool(h, prefs.IsHidden(envreg.SectionCompactions)), uint64(compCount))
}

// watchEnvCardSig 订阅窄屏悬浮环境卡片主体结构变化的渲染域并返回内容签名（不含折叠/隐藏偏好），
// 宽屏模式拒绝在悬浮槽位重复渲染，确保 Git 探测与引用变更实时刷新且不打断分组折叠动画。
func (a *view) watchEnvCardSig(
	c *ui.Context,
	win *state.WindowScope,
	sid string,
	sv *state.SessionView,
	envState *envview.State,
	envRt *envview.RuntimeState,
	dockSlot, hasPaneHost bool,
) uint64 {
	for _, d := range []kit.UIDomain{kit.DomainComposer, kit.DomainChat, kit.DomainSettings, kit.DomainSidebar, kit.DomainPanel, kit.DomainPlugins} {
		_ = a.app.Signals.Watch(d)
	}
	_ = win.OverlaySignals().EnvCardRev.Get()
	_, _ = envState.Version(), envRt.Version()
	mode := envview.ResolveCardMode(envState.LastStageWidth)
	if !dockSlot && hasPaneHost && mode == envview.ModeDocked {
		return 0
	}
	open := envState.IsEffectiveOpen(mode, a.app.Prefs.EnvironmentCardPrefs())
	if !dockSlot && !open {
		if prog, moving, _ := envState.Motion.Sample(c.Now()); !moving && prog <= 0.001 {
			return 0
		}
	}
	cwd := a.app.SessionCWD(sid)
	h := kit.FnvMixBool(kit.FnvMixBool(kit.FnvMixUint64(kit.FnvMixString(kit.FnvMixString(14695981039346656037, sid), cwd), uint64(mode)), envState.DockedActive), open)
	h = kit.FnvMixUint64(h, a.watchEnvBandQuickSig(c, win, cwd, envRt))
	h = kit.FnvMixUint64(h, a.watchEnvBandHeadSig(c, win, sid, cwd, envState, envRt))
	h = kit.FnvMixUint64(h, a.watchEnvBandVCSSig(c, win, cwd, envState))
	h = kit.FnvMixUint64(h, a.watchEnvBandBodySig(c, win, sid, sv, envState, envRt))
	return kit.FnvMixUint64(h, a.watchEnvBandFootSig(c, win, sv))
}
