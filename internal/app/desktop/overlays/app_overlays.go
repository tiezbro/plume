// app_overlays.go 统一挂载主窗口常驻浮层、弹出菜单、确认弹窗、灯箱与顶部提示条，保证退场动画完整播完。
package overlays

import (
	"path/filepath"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	deskannotate "plume/internal/app/desktop/annotate"
	envreg "plume/internal/app/desktop/overlays/environment"
	"plume/internal/app/state"
	envview "plume/internal/app/state/environment"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/theme"
)

// BuildGlobalOverlaysLive 挂载主窗口常驻浮层，支持动态顶栏内边距读取函数（供 shell/view.go 选用）。
func BuildGlobalOverlaysLive(a *state.App, h *Host, drawerTopFn func() float32) {
	(&view{App: a, host: h.orEmpty()}).buildGlobalOverlaysWithTop(0, drawerTopFn)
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
			a.Signals.Watch(kit.DomainOverlays)
		} else {
			for _, d := range domains {
				a.Signals.Watch(d)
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
			a.Signals.Watch(kit.DomainOverlays)
		} else {
			for _, d := range domains {
				a.Signals.Watch(d)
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

func (a *view) buildGlobalOverlaysWithTop(drawerTop float32, drawerTopFn func() float32) {
	// 常驻 Overlay 节点以保证退场动画播完；同时挂载唯一粗→细差量桥接避免旧路径漏同步。
	ui.Overlay(func() {})
	ovSig := a.OverlaySignals()
	a.BindOverlaysDomainBridge()
	host := a.host.orEmpty()
	b := host.Builders
	if b == nil {
		b = &OverlayBuilders{}
	}
	anchorInPopout := func() bool { return a.IsPopoutPaneID(a.Overlays.Popovers.AnchorPaneID) }
	targetInPopoutSig := func() bool { return a.IsPopoutPaneID(ovSig.ConfirmTargetPane.Get()) }

	callOverlayAtLive(b.BuildSidebarDrawer, drawerTop, drawerTopFn)
	a.showPopoverOverlay(b.BuildSessionMenu, func() bool {
		return a.SessionList.Menu != nil && !(a.SessionList.Menu.BelowAnchor && anchorInPopout())
	}, kit.DomainOverlays, kit.DomainSidebar)
	a.showPopoverOverlay(b.BuildProjectMenu, func() bool {
		return a.Workspace.ProjectMenu != nil
	}, kit.DomainOverlays, kit.DomainSidebar)
	a.showPopoverOverlay(b.BuildProjectSortMenu, func() bool {
		return a.SessionList.ProjectSortMenuOpen
	}, kit.DomainOverlays, kit.DomainSidebar)
	a.showPopoverOverlay(b.BuildSidebarShortcutsPicker, func() bool {
		return a.SessionList.Shortcuts.HasOverlay()
	}, kit.DomainOverlays, kit.DomainSidebar)
	a.showPopoverOverlay(b.BuildProjectPickerPopover, func() bool {
		return !anchorInPopout() && a.Workspace.ProjectPickerOpen
	}, kit.DomainOverlays, kit.DomainComposer)
	a.showPopoverOverlay(b.BuildBranchMenuPopover, func() bool {
		return !anchorInPopout() && a.Workspace.BranchMenuOpen
	}, kit.DomainOverlays, kit.DomainComposer)
	a.showPopoverOverlay(b.BuildPermissionMenu, func() bool {
		return !anchorInPopout() && a.Overlays.Popovers.PermOpen
	}, kit.DomainOverlays)
	a.buildNotifyMenu()
	callOverlay(b.BuildRailMeterPopover)
	a.showPopoverByCond(a.buildContextPopover, func() bool {
		return !a.IsPopoutPaneID(ovSig.ContextAnchorPane.Get()) && ovSig.ContextMenuOpen.Get()
	})
	a.showPopoverOverlay(a.buildQuotePreviewPopover, func() bool {
		if anchorInPopout() {
			return false
		}
		anchorPane := state.AnchorPane(a.App)
		return a.Composer.QuotePreviewID != "" || (anchorPane != nil && anchorPane.Composer.QuotePreviewID != "")
	}, kit.DomainOverlays, kit.DomainComposer)
	a.showPopoverOverlay(b.BuildComposerAutocompletePopover, func() bool {
		if anchorInPopout() {
			return false
		}
		anchorPane := state.AnchorPane(a.App)
		return a.Composer.Ac.Open || (anchorPane != nil && anchorPane.Composer.Ac.Open)
	}, kit.DomainOverlays, kit.DomainComposer)
	a.showPopoverOverlay(b.BuildThinkingMenu, func() bool {
		return !anchorInPopout() && a.Overlays.Popovers.ThinkingOpen
	}, kit.DomainOverlays)
	a.showPopoverOverlay(b.BuildPanelAddMenu, func() bool {
		return a.Panels.PanelAddMenuOpen
	}, kit.DomainOverlays, kit.DomainPanel)
	a.showPopoverOverlay(b.BuildStartPaneOverlays, func() bool {
		return a.Panels.StartPane.HasOpenMenu()
	}, kit.DomainOverlays, kit.DomainPanel)
	a.showPopoverByCond(b.BuildModelMenu, func() bool {
		return !a.IsPopoutPaneID(ovSig.ModelMenuAnchorPane.Get()) && ovSig.ModelMenuOpen.Get()
	})
	a.showPopoverByCond(a.buildEnvironmentOverlays, func() bool {
		_ = a.Overlays.EnvCard.Version()
		_ = a.AgentRuntime.EnvRuntime.Version()
		_ = ovSig.EnvCardOverlayOpen.Get()
		return a.Overlays.EnvCard.HasOpenOverlay() || a.AgentRuntime.EnvRuntime.HasOpenMenu()
	})
	callOverlay(b.BuildDiagnosticsOverlays)
	a.showOverlay(b.BuildEnvCommitDialogOverlay, func() bool {
		return a.Workspace.EnvCommitState != nil && a.Workspace.EnvCommitState.CommitDialogOpen
	}, kit.DomainOverlays)
	a.buildCmdKOverlay()
	callOverlay(b.BuildSettingsOverlay)
	callOverlay(b.BuildSkinStudioOverlay)
	ui.Show(func() bool {
		a.Signals.Watch(kit.DomainSettings)
		a.Signals.Watch(kit.DomainOverlays)
		return a.Settings.SettingsOpen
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
	a.showOverlay(b.BuildSessionRenameDialog, func() bool {
		return a.SessionList.Rename != nil && !a.IsPopoutPaneID(a.Overlays.Confirms.TargetPaneID)
	}, kit.DomainOverlays, kit.DomainSidebar)
	a.showOverlay(b.BuildSessionDeleteDialog, func() bool {
		return a.SessionList.ConfirmDelete != nil && !a.IsPopoutPaneID(a.Overlays.Confirms.TargetPaneID)
	}, kit.DomainOverlays, kit.DomainSidebar)
	a.showOverlay(b.BuildProjectFoldersDialog, func() bool {
		return a.Workspace.ProjectFoldersModal != ""
	}, kit.DomainOverlays, kit.DomainSidebar)
	a.showOverlay(b.BuildProjectRemoveDialog, func() bool {
		return a.Workspace.ProjectRemoveConfirm != nil
	}, kit.DomainOverlays, kit.DomainSidebar)
	a.showOverlay(b.BuildProjectCreateDialog, func() bool {
		return a.Workspace.ProjectCreate != nil
	}, kit.DomainOverlays, kit.DomainSidebar)
	a.showByCond(b.BuildFullAccessConfirmDialog, func() bool {
		return ovSig.FullAccessConfirm.Get() && !targetInPopoutSig()
	})
	a.showByCond(a.buildRevertConfirmDialog, func() bool {
		return ovSig.RevertConfirm.Get() != nil && !targetInPopoutSig()
	})
	a.showByCond(a.buildRevertWithFilesDialog, func() bool {
		return ovSig.WorkflowRevertOpen.Get() && !targetInPopoutSig()
	})
	a.showByCond(a.buildDeliveryUndoConfirmDialog, func() bool {
		return ovSig.WorkflowUndoOpen.Get() && !targetInPopoutSig()
	})
	a.showByCond(a.buildRetryConfirmDialog, func() bool {
		return a.RetryConfirmationInWindow(ovSig.RetryConfirm.Get(), "")
	})
	a.showOverlay(a.buildArchivedClearDialog, func() bool {
		return a.Settings.ArchivedClearConfirm
	}, kit.DomainOverlays, kit.DomainSettings)
	a.showByCond(b.BuildStorageAndArchiveConfirmDialogs, func() bool {
		return ovSig.StorageConfirmOpen.Get()
	})
	a.showByCond(b.BuildTerminalCloseConfirmDialog, func() bool {
		return ovSig.TerminalCloseConfirm.Get() != nil
	})
	a.showByCond(b.BuildTerminalRenameDialog, func() bool {
		return ovSig.TerminalRename.Get() != nil
	})
	a.showByCond(b.BuildFilesConfirmDialogs, func() bool {
		return ovSig.FilesConfirmOpen.Get()
	})
	a.showOverlay(b.BuildFileCandidatesPopover, func() bool {
		return a.Overlays.Popovers.FileCandidates != nil && len(a.Overlays.Popovers.FileCandidates.Candidates) > 0 && !a.IsPopoutPaneID(a.Overlays.Popovers.FileCandidates.PaneID)
	}, kit.DomainOverlays)
	a.showByCond(b.BuildModelSwitchConfirmDialog, func() bool {
		return ovSig.ModelSwitchConfirm.Get() != nil
	})
	a.showOverlay(b.BuildSkinStudioDialogs, func() bool {
		return a.SkinStudio.SaveDialogOpen || a.SkinStudio.ImportDialogOpen || a.SkinStudio.RemoveConfirm != nil
	}, kit.DomainOverlays)
	a.buildImageLightboxFor(func(lb *state.ImageLightboxState) bool {
		return lb != nil && len(lb.Images) > 0 && !a.IsPopoutPaneID(lb.PaneID)
	})
	if host.Annotate != nil {
		deskannotate.BuildOverlay(a.App, host.Annotate)
	}
	callOverlayAtLive(b.BuildSidebarHoverCard, drawerTop, drawerTopFn)
	callOverlay(b.BuildSidebarCarriedPill)
	a.buildToastViewport()
}

// buildSessionWindowOverlays 在独立会话窗口自身的 ui.Context 中按窗格归属挂载输入框相关弹层与确认框。
func (a *view) buildSessionWindowOverlays(cp *state.ChatPane) {
	ui.Overlay(func() {})
	if cp == nil {
		return
	}
	ovSig := a.OverlaySignals()
	a.BindOverlaysDomainBridge()
	host := a.host.orEmpty()
	b := host.Builders
	if b == nil {
		b = &OverlayBuilders{}
	}
	isAnchor := func() bool { return a.Overlays.Popovers.AnchorPaneID == cp.ID }
	isTarget := func() bool { return a.Overlays.Confirms.TargetPaneID == cp.ID }
	isTargetSig := func() bool { return ovSig.ConfirmTargetPane.Get() == cp.ID }

	a.showPopoverOverlay(b.BuildSessionMenu, func() bool {
		return isAnchor() && a.SessionList.Menu != nil && a.SessionList.Menu.BelowAnchor
	}, kit.DomainOverlays, kit.DomainSidebar)
	a.showPopoverOverlay(b.BuildProjectPickerPopover, func() bool {
		return isAnchor() && a.Workspace.ProjectPickerOpen
	}, kit.DomainOverlays, kit.DomainComposer)
	a.showPopoverOverlay(b.BuildBranchMenuPopover, func() bool {
		return isAnchor() && a.Workspace.BranchMenuOpen
	}, kit.DomainOverlays, kit.DomainComposer)
	a.showPopoverOverlay(b.BuildPermissionMenu, func() bool {
		return isAnchor() && a.Overlays.Popovers.PermOpen
	}, kit.DomainOverlays)
	a.showPopoverByCond(a.buildContextPopover, func() bool {
		return ovSig.ContextAnchorPane.Get() == cp.ID && ovSig.ContextMenuOpen.Get()
	})
	a.showPopoverOverlay(a.buildQuotePreviewPopover, func() bool {
		return isAnchor() && cp.Composer.QuotePreviewID != ""
	}, kit.DomainOverlays, kit.DomainComposer)
	a.showPopoverOverlay(b.BuildComposerAutocompletePopover, func() bool {
		return isAnchor() && cp.Composer.Ac.Open
	}, kit.DomainOverlays, kit.DomainComposer)
	a.showPopoverOverlay(b.BuildThinkingMenu, func() bool {
		return isAnchor() && a.Overlays.Popovers.ThinkingOpen
	}, kit.DomainOverlays)
	a.showPopoverByCond(b.BuildModelMenu, func() bool {
		return ovSig.ModelMenuAnchorPane.Get() == cp.ID && ovSig.ModelMenuOpen.Get()
	})
	overlay.PopoverHost(func() bool {
		sw := a.PopoutWindowForPane(cp.ID)
		if sw == nil {
			return false
		}
		_ = sw.EnvCard.Version()
		_ = sw.EnvRuntime.Version()
		return sw.EnvCard.HasOpenOverlay() || sw.EnvRuntime.HasOpenMenu()
	}, overlay.PopoverHostOptions{}, func() {
		a.buildEnvironmentOverlaysFor(cp)
	})
	a.showPopoverOverlay(b.BuildFileCandidatesPopover, func() bool {
		return a.Overlays.Popovers.FileCandidates != nil && len(a.Overlays.Popovers.FileCandidates.Candidates) > 0 && a.Overlays.Popovers.FileCandidates.PaneID == cp.ID
	}, kit.DomainOverlays)
	a.showByCond(b.BuildFullAccessConfirmDialog, func() bool {
		return isTargetSig() && ovSig.FullAccessConfirm.Get()
	})
	a.showByCond(a.buildRevertConfirmDialog, func() bool {
		return isTargetSig() && ovSig.RevertConfirm.Get() != nil
	})
	a.showByCond(a.buildRevertWithFilesDialog, func() bool {
		return isTargetSig() && ovSig.WorkflowRevertOpen.Get()
	})
	a.showByCond(a.buildDeliveryUndoConfirmDialog, func() bool {
		return isTargetSig() && ovSig.WorkflowUndoOpen.Get()
	})
	a.showByCond(a.buildRetryConfirmDialog, func() bool {
		return a.RetryConfirmationInWindow(ovSig.RetryConfirm.Get(), cp.ID)
	})
	a.showOverlay(b.BuildSessionRenameDialog, func() bool {
		return isTarget() && a.SessionList.Rename != nil
	}, kit.DomainOverlays, kit.DomainSidebar)
	a.showOverlay(b.BuildSessionDeleteDialog, func() bool {
		return isTarget() && a.SessionList.ConfirmDelete != nil
	}, kit.DomainOverlays, kit.DomainSidebar)
	a.buildImageLightboxFor(func(lb *state.ImageLightboxState) bool {
		return lb != nil && len(lb.Images) > 0 && lb.PaneID == cp.ID
	})
}

func (v *ctxPopoverView) renderMemoryFilesSegment(tokensFn, totalFn func() int) {
	controlCursor := theme.ControlCursor()

	hasFiles := func() bool { return len(v.usage.Get().info.MemoryFiles) > 0 }
	row := v.renderMetricRowEl("ctx-seg-memoryFiles", ctxSwatchSquare,
		func(cur theme.Palette) s.Color { return kit.ContextSegmentColor("memoryFiles", cur) },
		func(m locales.Messages) string { return popoverSegmentLabel(m, "memoryFiles") },
		tokensFn, totalFn, v.activeMain, "memoryFiles", hasFiles)
	row.OnClick(func() {
		if len(v.usage.Peek().info.MemoryFiles) > 0 {
			v.memoryFilesOpen.Set(!v.memoryFilesOpen.Peek())
		}
	})
	pathsMemo := ui.NewMemoFunc(func() []string {
		files := v.usage.Get().info.MemoryFiles
		out := make([]string, len(files))
		for i, f := range files {
			out[i] = f.Path
		}
		return out
	}, slices.Equal)
	inkMutedCol := theme.ColorOf(v.r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaintCol := theme.ColorOf(v.r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	ui.Show(func() bool { return v.memoryFilesOpen.Get() && hasFiles() }, func() {
		ui.Column().Key("ctx-mem-files").Style(s.Width(s.Fill), s.Padding(2, 2, 4, 22), s.Gap(2)).Children(func() {
			ui.For(pathsMemo, func(p string) string { return p }, func(filePath string) {
				fRow := ui.Row().Key("ctx-mf-"+filePath).Style(
					s.Width(s.Fill), s.Padding(3, 6), s.Align(s.Center), s.Gap(theme.Space6), s.Cursor(controlCursor),
					theme.StyleOf(v.r, func(cur theme.Palette) s.Attr {
						return s.Of(s.Radius(cur.RSM), s.Hover(s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating))
					}),
				)
				theme.AttachTooltip(fRow, filePath, theme.TooltipTop)
				fRow.OnClick(func() {
					if v.onOpenFile != nil {
						v.onOpenFile(filePath, filepath.Base(filePath))
					}
				})
				fRow.Children(func() {
					ui.Text(kit.ShortenHomePath(filePath)).Style(
						s.FontSize(theme.FontMicro), s.TextColor(inkMutedCol),
						s.Grow(1), s.MinWidth(0), s.SingleLine(true),
					).TruncateStart()
					ui.Text(func() string {
						for _, f := range v.usage.Get().info.MemoryFiles {
							if f.Path == filePath {
								return kit.FormatTokens(f.Tokens)
							}
						}
						return "0"
					}).Style(s.FontSize(theme.FontMicro), s.TextColor(inkFaintCol), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
				})
			})
		})
	})
}

func (v *ctxPopoverView) buildReactiveSegmentedBar(
	key string, h, gap float32, totalFn func() float32,
	segsFn func(theme.Palette) []display.BarSegment,
	trackColorFn func(theme.Palette, string) s.Color, activeSig *ui.Signal[string],
) {
	bar := ui.Box().Key(key).Style(
		s.Width(s.Fill), s.Height(h), s.Radius(h/2), s.Overflow(s.Clip),
		s.Background(func() s.Color { return trackColorFn(v.r.Get(), activeSig.Get()) }),
	)
	bar.Draw(func(painter *ui.Painter, rect ui.Rect) {
		cur := v.r.Peek()
		segs := dimBarSegments(segsFn(cur), activeSig.Peek())
		paintSegmentedBarRects(painter, rect, gap, totalFn(), segs, cur.Accent)
	})
	theme.RepaintOn(bar, v.r)
	ui.Watch(activeSig.Get, func(_, _ string) {
		if bar.Valid() {
			bar.Repaint()
		}
	})
	ui.Effect(func() {
		_ = v.usage.Get()
		if bar.Valid() {
			bar.Repaint()
		}
	})
}

func (a *view) resolvedGitStatusForCWD(cwd string) *gitutil.Status {
	if a.Workspace.GitStatusPath == cwd && a.Workspace.GitStatus != nil {
		return a.Workspace.GitStatus
	}
	if cached, ok := a.Workspace.GitStatusCache[cwd]; ok {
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

func (a *view) watchEnvBandQuickSig(c *ui.Context, cwd string, envRt *envview.RuntimeState) uint64 {
	for _, d := range []kit.UIDomain{kit.DomainChat, kit.DomainComposer, kit.DomainSettings, kit.DomainSidebar, kit.DomainPanel, kit.DomainPlugins, kit.DomainOverlays} {
		_ = a.Signals.Watch(d)
	}
	_ = a.OverlaySignals().EnvCardRev.Get()
	_ = envRt.Version()
	prefs := a.Prefs.EnvironmentCardPrefs()
	h := kit.FnvMixString(kit.FnvMixString(14695981039346656037, cwd), c.Locale())
	h = kit.FnvMixBool(h, prefs.IsHidden(envreg.SectionQuickPanels))
	if st := a.resolvedGitStatusForCWD(cwd); st != nil && st.IsRepo {
		h = kit.FnvMixUint64(h, uint64(len(st.Changes)))
	}
	if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Plugins != nil {
		h = kit.FnvMixUint64(h, uint64(len(a.RT.Ext.Plugins.EnabledPlugins())))
	}
	return h
}

func (a *view) watchEnvBandHeadSig(c *ui.Context, sid, cwd string, envState *envview.State, envRt *envview.RuntimeState) uint64 {
	for _, d := range []kit.UIDomain{kit.DomainSettings, kit.DomainSidebar, kit.DomainChat, kit.DomainOverlays} {
		_ = a.Signals.Watch(d)
	}
	_ = a.OverlaySignals().EnvCardRev.Get()
	_, _ = envState.Version(), envRt.Version()
	prefs := a.Prefs.EnvironmentCardPrefs()
	projID, projectRoot := "", cwd
	if proj := a.ProjectForSession(sid); proj != nil {
		projID = proj.ID
		if strings.TrimSpace(proj.Path) != "" {
			projectRoot = proj.Path
		}
	}
	h := kit.FnvMixString(kit.FnvMixString(kit.FnvMixString(14695981039346656037, cwd), projID), c.Locale())
	h = kit.FnvMixString(h, a.Prefs.PreferredEditor)
	h = kit.FnvMixUint64(h, a.Signals.Watch(kit.DomainEditors))
	h = kit.FnvMixBool(kit.FnvMixBool(h, prefs.IsHidden(envview.SectionOpenIn)), prefs.IsHidden(envreg.SectionScripts))
	h = kit.FnvMixString(h, envRt.BusyScriptID)
	if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Scripts != nil && projID != "" {
		scList, _ := a.RT.Ext.Scripts.EffectiveForProject(projID)
		for _, sc := range scList {
			h = kit.FnvMixString(kit.FnvMixString(kit.FnvMixString(h, sc.ID), sc.Name), sc.Command)
		}
		if p, ok := a.RT.Ext.Scripts.PrimaryForProject(projID); ok {
			h = kit.FnvMixString(h, p.ID)
		}
	}
	if a.AgentRuntime.RunningScripts != nil && sid != "" {
		if rs := a.AgentRuntime.RunningScripts[sid]; rs != nil {
			h = kit.FnvMixString(kit.FnvMixUint64(kit.FnvMixString(h, rs.JobID), uint64(rs.Port)), rs.URL)
		}
	}
	if a.AgentRuntime.RepoScriptsCache.Root == strings.TrimSpace(projectRoot) {
		h = kit.FnvMixUint64(h, uint64(len(a.AgentRuntime.RepoScriptsCache.Scripts)))
	}
	return h
}

// watchEnvBandVCSSig 仅订阅目录与 Git 仓库真实状态，刻意剔除易抖的 GitStatusBusy、会话 ID 与消息条数，
// 确保同项目切会话命中 GitStatusCache 时 VCS 分区零重建、零闪烁。
func (a *view) watchEnvBandVCSSig(c *ui.Context, cwd string, envState *envview.State) uint64 {
	for _, d := range []kit.UIDomain{kit.DomainChat, kit.DomainComposer, kit.DomainSettings, kit.DomainSidebar, kit.DomainPanel, kit.DomainOverlays} {
		_ = a.Signals.Watch(d)
	}
	_ = a.OverlaySignals().EnvCardRev.Get()
	_ = envState.Version()
	prefs := a.Prefs.EnvironmentCardPrefs()
	h := kit.FnvMixString(kit.FnvMixString(14695981039346656037, cwd), c.Locale())
	h = kit.FnvMixBool(kit.FnvMixBool(h, prefs.IsHidden(envview.SectionGitBranch)), prefs.IsHidden(envview.SectionGitActions))
	h = kit.FnvMixBool(h, a.Workspace.BranchSwitching)
	gw := envState.GitWork
	h = kit.FnvMixBool(kit.FnvMixBool(kit.FnvMixBool(h, gw.Initializing), gw.Switching), gw.Committing)
	h = kit.FnvMixString(kit.FnvMixString(h, gw.ProgressLabel), gw.InlineSuccess)
	return mixGitStatusSig(h, a.resolvedGitStatusForCWD(cwd))
}

// watchEnvBandBodySig 仅聚合影响动态业务区的会话事实（子代理、侧边提问、后台任务、定时唤醒、引用、技能、计划与插件节），
// 绝不使用裸 len(sv.Messages)，避免普通对话流式输出时反复整区重建。
func (a *view) watchEnvBandBodySig(c *ui.Context, sid string, sv *state.SessionView, envState *envview.State, envRt *envview.RuntimeState) uint64 {
	for _, d := range []kit.UIDomain{kit.DomainChat, kit.DomainSettings, kit.DomainSidebar, kit.DomainPlugins, kit.DomainOverlays} {
		_ = a.Signals.Watch(d)
	}
	_ = a.OverlaySignals().EnvCardRev.Get()
	_, _ = envState.Version(), envRt.Version()
	prefs := a.Prefs.EnvironmentCardPrefs()
	h := kit.FnvMixString(kit.FnvMixString(14695981039346656037, c.Locale()), strings.Join(prefs.Hidden, "\x00"))
	h = kit.FnvMixBool(kit.FnvMixString(kit.FnvMixString(h, envRt.BusyJobID), envRt.BusyWakeupID), envState.AllReferences)
	if sid != "" {
		for _, s := range a.Sessions {
			if s.Archived || s.ParentID() != sid {
				continue
			}
			owner := strings.TrimSpace(s.Owner)
			if owner == "plume.subagents" || owner == "plume.side-chat" {
				running := a.Views != nil && a.Views[s.ID] != nil && a.Views[s.ID].Loading
				h = kit.FnvMixBool(kit.FnvMixString(kit.FnvMixString(kit.FnvMixString(h, owner), s.ID), s.Title), running)
			}
		}
		if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.BgJobs != nil {
			for _, j := range a.RT.Ext.BgJobs.List(sid) {
				h = kit.FnvMixString(kit.FnvMixString(h, j.ID), string(j.Status))
			}
			h = kit.FnvMixUint64(h, uint64(len(a.AgentRuntime.JobsPanel.Endpoints)))
		}
		if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Wakeups != nil {
			for _, w := range a.RT.Ext.Wakeups.List(sid) {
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
	if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Plugins != nil {
		h = kit.FnvMixUint64(h, uint64(len(a.RT.Ext.Plugins.EnabledPlugins())))
	}
	return h
}

func (a *view) watchEnvBandFootSig(c *ui.Context, sv *state.SessionView) uint64 {
	_ = a.Signals.Watch(kit.DomainChat)
	_ = a.Signals.Watch(kit.DomainSettings)
	_ = a.OverlaySignals().EnvCardRev.Get()
	prefs := a.Prefs.EnvironmentCardPrefs()
	compCount := 0
	if sv != nil {
		compCount = len(sv.CompactionRuns)
	}
	h := kit.FnvMixString(14695981039346656037, c.Locale())
	return kit.FnvMixUint64(kit.FnvMixBool(h, prefs.IsHidden(envreg.SectionCompactions)), uint64(compCount))
}

// watchEnvCardSig 订阅窄屏悬浮环境卡片主体结构变化的渲染域并返回内容签名（不含折叠/隐藏偏好），
// 宽屏模式拒绝在悬浮槽位重复渲染，确保 Git 探测与引用变更实时刷新且不打断分组折叠动画。
func (a *view) watchEnvCardSig(c *ui.Context, sid string, sv *state.SessionView, envState *envview.State, envRt *envview.RuntimeState, dockSlot, hasPaneHost bool) uint64 {
	for _, d := range []kit.UIDomain{kit.DomainComposer, kit.DomainChat, kit.DomainSettings, kit.DomainSidebar, kit.DomainPanel, kit.DomainPlugins} {
		_ = a.Signals.Watch(d)
	}
	_ = a.OverlaySignals().EnvCardRev.Get()
	_, _ = envState.Version(), envRt.Version()
	mode := envview.ResolveCardMode(envState.LastStageWidth)
	if !dockSlot && hasPaneHost && mode == envview.ModeDocked {
		return 0
	}
	open := envState.IsEffectiveOpen(mode, a.Prefs.EnvironmentCardPrefs())
	if !dockSlot && !open {
		if prog, moving, _ := envState.Motion.Sample(c.Now()); !moving && prog <= 0.001 {
			return 0
		}
	}
	cwd := a.SessionCWD(sid)
	h := kit.FnvMixBool(kit.FnvMixBool(kit.FnvMixUint64(kit.FnvMixString(kit.FnvMixString(14695981039346656037, sid), cwd), uint64(mode)), envState.DockedActive), open)
	h = kit.FnvMixUint64(h, a.watchEnvBandQuickSig(c, cwd, envRt))
	h = kit.FnvMixUint64(h, a.watchEnvBandHeadSig(c, sid, cwd, envState, envRt))
	h = kit.FnvMixUint64(h, a.watchEnvBandVCSSig(c, cwd, envState))
	h = kit.FnvMixUint64(h, a.watchEnvBandBodySig(c, sid, sv, envState, envRt))
	return kit.FnvMixUint64(h, a.watchEnvBandFootSig(c, sv))
}
