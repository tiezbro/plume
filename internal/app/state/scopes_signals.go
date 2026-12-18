// scopes_signals.go 承载 WindowScope 与 PaneScope 的窗口/窗格级瞬态关闭、细粒度响应式信号与域桥接逻辑。
package state

import (
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
)

// CloseAllModelMenus 关闭本窗口全部窗格的模型选择菜单并差量同步对应窗格信号。
func (w *WindowScope) CloseAllModelMenus() {
	if w == nil {
		return
	}
	for _, ps := range w.panes {
		if ps != nil && ps.ModelMenu.Open {
			ps.ModelMenu.Open = false
			ps.SyncModelMenuSignals()
		}
	}
	w.SyncAnyPanePopoverSignal()
}

// HasAnyPaneModelMenuOpen 报告本窗口内是否存在任一窗格打开了模型选择菜单。
func (w *WindowScope) HasAnyPaneModelMenuOpen() bool {
	if w == nil {
		return false
	}
	for _, ps := range w.panes {
		if ps != nil && ps.ModelMenu.Open {
			return true
		}
	}
	return false
}

// HasAnyPanePopoverOpen 报告本窗口内是否存在任一窗格打开了模型/思考/权限/上下文/补全/引用弹层。
func (w *WindowScope) HasAnyPanePopoverOpen() bool {
	if w == nil {
		return false
	}
	for _, ps := range w.panes {
		if ps != nil && ps.HasTransientPopoverOpen() {
			return true
		}
	}
	return false
}

// CloseTransientPopovers 仅关闭本窗口及其下属窗格的全部临时浮层、菜单与划选浮条，绝不跨窗误关其他窗口状态。
func (w *WindowScope) CloseTransientPopovers() {
	if w == nil {
		return
	}
	a := w.app
	hadOther := w.NotifyOpen || w.FileCandidates != nil || w.EnvCard.HasOpenOverlay() || w.EnvRuntime.HasOpenMenu()
	if !w.Popout && a != nil {
		ownsMain := func(winID string) bool { return winID == "" || winID == MainWindowID }
		menuOwned := a.SessionList.Menu != nil && ownsMain(a.SessionList.Menu.WindowID)
		pickerOwned := a.Workspace.ProjectPickerOpen && ownsMain(a.Workspace.ProjectPickerWindowID)
		branchOwned := a.Workspace.BranchMenuOpen && ownsMain(a.Workspace.BranchMenuWindowID)
		hadOther = hadOther ||
			menuOwned || a.Workspace.ProjectMenu != nil ||
			a.SessionList.ProjectSortMenuOpen || pickerOwned || branchOwned ||
			a.SessionList.Shortcuts.HasOverlay() || a.HostRuntime.Upd.HeaderPopoverOpen ||
			(a.Host.IsPluginFooterPopoverOpen != nil && a.Host.IsPluginFooterPopoverOpen()) ||
			(a.Host.IsPanelAddMenuOpen != nil && a.Host.IsPanelAddMenuOpen()) || a.Composer.QuotePreviewID != "" || a.Composer.Ac.Open
		a.DismissSidebarHoverCard()
		if menuOwned {
			a.CloseSessionMenu()
		}
		a.Workspace.ProjectMenu, a.SessionList.ProjectSortMenuOpen = nil, false
		if pickerOwned {
			a.Workspace.ProjectPickerOpen, a.Workspace.ProjectPickerWindowID = false, ""
		}
		if branchOwned {
			a.Workspace.BranchMenuOpen, a.Workspace.BranchMenuWindowID = false, ""
		}
		a.SessionList.Shortcuts.CloseTransient()
		if a.HostRuntime.Upd.HeaderPopoverOpen {
			a.HostRuntime.Upd.HeaderPopoverOpen, a.HostRuntime.Upd.HeaderPopoverClosedAt = false, time.Now()
		}
		if a.Host.ClosePanelAddMenu != nil {
			a.Host.ClosePanelAddMenu()
		}
		if a.Host.ClosePluginFooterPopover != nil {
			a.Host.ClosePluginFooterPopover()
		}
		a.Composer.QuotePreviewID = ""
		a.Composer.Ac.Open = false
		a.AgentRuntime.Workflow.ClosePopovers()
		for _, cp := range a.VisiblePanes() {
			if cp == nil {
				continue
			}
			if cp.Composer != nil {
				cp.Composer.QuotePreviewID = ""
				cp.Composer.Ac.Open = false
			}
			if v := a.ViewForPane(cp); v != nil {
				v.SelQuote.Dismiss()
			}
		}
		if v := a.CurrentView(); v != nil {
			v.SelQuote.Dismiss()
		}
	} else if a != nil {
		if a.SessionList.Menu != nil && (a.SessionList.Menu.WindowID == w.WindowID ||
			(a.SessionList.Menu.WindowID == "" && a.SessionList.Menu.BelowAnchor && w.ownsPaneID(w.AnchorPaneID))) {
			a.CloseSessionMenu()
			hadOther = true
		}
		if a.Workspace.ProjectPickerOpen && (a.Workspace.ProjectPickerWindowID == w.WindowID ||
			(a.Workspace.ProjectPickerWindowID == "" && w.ownsPaneID(w.AnchorPaneID))) {
			a.Workspace.ProjectPickerOpen = false
			a.Workspace.ProjectPickerWindowID = ""
			hadOther = true
		}
		if a.Workspace.BranchMenuOpen && (a.Workspace.BranchMenuWindowID == w.WindowID ||
			(a.Workspace.BranchMenuWindowID == "" && w.ownsPaneID(w.AnchorPaneID))) {
			a.Workspace.BranchMenuOpen = false
			a.Workspace.BranchMenuWindowID = ""
			hadOther = true
		}
		if sw := a.PopoutWindowForPane(w.WindowID); sw != nil {
			sw.Viewport.SelQuote.Dismiss()
			if sw.Pane != nil && sw.Pane.Composer != nil {
				if sw.Pane.Composer.Ac.Open || sw.Pane.Composer.QuotePreviewID != "" {
					hadOther = true
				}
				sw.Pane.Composer.Ac.Open = false
				sw.Pane.Composer.QuotePreviewID = ""
			}
		}
	}

	w.NotifyOpen = false
	w.FileCandidates = nil
	w.EnvCard.CloseTransient()
	w.EnvRuntime.CloseMenus()
	for _, ps := range w.panes {
		if ps == nil {
			continue
		}
		if ps.HasTransientPopoverOpen() {
			hadOther = true
		}
		ps.CloseTransientPopovers()
	}
	w.ClearAnchorPane()
	w.SyncOverlaySignals()
	if a != nil && (hadOther || w.Reactive == nil) {
		a.Signals.Notify(kit.DomainOverlays)
	}
}

func (w *WindowScope) ownsPaneID(id string) bool {
	if w == nil || id == "" {
		return false
	}
	if w.WindowID == id {
		return true
	}
	_, ok := w.panes[id]
	return ok
}

// Window 返回本窗格所属的 WindowScope。
func (ps *PaneScope) Window() *WindowScope {
	if ps == nil {
		return nil
	}
	return ps.win
}

// ScopedOverlayKey 为窗格级浮层生成唯一键：主窗默认主槽沿用原基准键名以兼容测试，副分屏/副窗/子窗格自动加窗格前缀。
func (ps *PaneScope) ScopedOverlayKey(base string) string {
	if ps == nil || ps.PaneID == "" || ps.PaneID == pane.PrimaryID {
		return base
	}
	if ps.Pane != nil {
		return ps.Pane.ScopedKey(base)
	}
	return "pane:" + ps.PaneID + ":" + base
}

// PaneHandle 返回本窗格列容器元素，未绑定时在主窗平滑回退至 App.ChatPaneHandle。
func (ps *PaneScope) PaneHandle() ui.Element {
	if ps == nil {
		return ui.Element{}
	}
	if ps.Pane != nil && ps.Pane.PaneHandle != (ui.Element{}) {
		return ps.Pane.PaneHandle
	}
	if ps.win != nil && !ps.win.Popout && ps.win.app != nil {
		return ps.win.app.ChatPaneHandle
	}
	return ui.Element{}
}

// AnchorButtonHandle 返回本窗格触发按钮句柄（唯一真实所有者为持久 ChatPane）；
// 主窗内未渲染独立触发器的合成子窗格兜底回落至主窗格同类按钮句柄，独立副窗绝不跨窗回落。
func (ps *PaneScope) AnchorButtonHandle(pick func(*ChatPane) ui.Element) ui.Element {
	if ps != nil && ps.Pane != nil && pick != nil {
		if h := pick(ps.Pane); h.Valid() {
			return h
		}
	}
	if ps != nil && ps.win != nil && !ps.win.Popout && ps.win.app != nil && pick != nil {
		if primary := ps.win.app.PrimaryPane(); primary != nil && primary != ps.Pane {
			if h := pick(primary); h.Valid() {
				return h
			}
		}
	}
	return ui.Element{}
}

// HasTransientPopoverOpen 报告本窗格是否有任意窗格级瞬态弹层处于打开状态。
func (ps *PaneScope) HasTransientPopoverOpen() bool {
	if ps == nil {
		return false
	}
	if ps.ModelMenu.Open || ps.ThinkingOpen || ps.ThinkingHelpOpen || ps.PermOpen || ps.ContextOpen {
		return true
	}
	if ps.Pane != nil && ps.Pane.Composer != nil {
		return ps.Pane.Composer.Ac.Open || ps.Pane.Composer.QuotePreviewID != ""
	}
	return false
}

// CloseTransientPopovers 仅关闭本窗格自身的全部窗格级瞬态弹层与补全，不干扰同窗兄弟分屏或其他窗口。
func (ps *PaneScope) CloseTransientPopovers() {
	if ps == nil {
		return
	}
	ps.ModelMenu.Open = false
	ps.ThinkingOpen = false
	ps.ThinkingHelpOpen = false
	ps.PermOpen = false
	ps.ContextOpen = false
	if ps.Pane != nil && ps.Pane.Composer != nil {
		ps.Pane.Composer.Ac.Open = false
		ps.Pane.Composer.QuotePreviewID = ""
	}
	if ps.win != nil && ps.win.app != nil && ps.Pane != nil {
		if ps.Pane.IsPopout() {
			if sw := ps.win.app.PopoutWindowForPane(ps.Pane.ID); sw != nil {
				sw.Viewport.SelQuote.Dismiss()
			}
		} else if v := ps.win.app.ViewForPane(ps.Pane); v != nil {
			v.SelQuote.Dismiss()
		}
	}
	if ps.win != nil && ps.win.AnchorPaneID == ps.PaneID {
		ps.win.ClearAnchorPane()
	}
	ps.SyncSignals()
}

// PaneSignals 惰性创建并返回本窗格专属的细粒度响应式信号集合（构建期纯新建，零 Set 写入）。
func (ps *PaneScope) PaneSignals() *PaneReactiveSignals {
	if ps == nil {
		return nil
	}
	if ps.Reactive != nil {
		return ps.Reactive
	}
	mm := &ps.ModelMenu
	s := &PaneReactiveSignals{
		ModelMenuOpen:       ui.NewSignal(mm.Open),
		ModelMenuQuery:      ui.NewSignal(mm.Query),
		ModelMenuPick:       ui.NewSignal(mm.Pick),
		ModelMenuActive:     ui.NewSignal(mm.Active),
		ModelMenuKeyed:      ui.NewSignal(mm.Keyed),
		ModelMenuCatalogRev: ui.NewSignal(uint64(0)),
		ContextMenuOpen:     ui.NewSignal(ps.ContextOpen),
		ThinkingOpen:        ui.NewSignal(ps.ThinkingOpen),
		PermOpen:            ui.NewSignal(ps.PermOpen),
		modelCatalogHash:    ps.modelMenuCatalogHash(),
	}
	ps.Reactive = s
	return s
}

func (ps *PaneScope) modelMenuCatalogHash() uint64 {
	if ps == nil {
		return 0
	}
	var appGen uint64
	var modelsLen int
	var starred []string
	if ps.win != nil && ps.win.app != nil {
		appGen = ps.win.app.ModelCatalogGen
		modelsLen = len(ps.win.app.Models)
		starred = ps.win.app.Prefs.StarredModels
	}
	h := kit.FnvMixUint64(14695981039346656037, ps.ModelMenu.Gen)
	h = kit.FnvMixUint64(h, appGen)
	h = kit.FnvMixUint64(h, uint64(modelsLen))
	h = kit.FnvMixUint64(h, uint64(len(starred)))
	for _, id := range starred {
		h = kit.FnvMixString(h, id)
	}
	return h
}

// SyncSignals 差量同步本窗格的全部细粒度信号并同步所属窗口的聚合遮挡信号。
func (ps *PaneScope) SyncSignals() {
	if ps == nil {
		return
	}
	ps.SyncModelMenuSignals()
	ps.SyncContextPopoverSignals()
	ps.SyncThinkingSignals()
	ps.SyncPermSignals()
}

// SyncModelMenuSignals 仅差量同步本窗格的模型菜单细粒度信号，不惊动兄弟窗格或其他浮层。
func (ps *PaneScope) SyncModelMenuSignals() {
	if ps == nil {
		return
	}
	if s := ps.Reactive; s != nil {
		mm := &ps.ModelMenu
		if !mm.Open {
			syncOverlaySignal(s.ModelMenuOpen, false)
		}
		syncOverlaySignal(s.ModelMenuQuery, mm.Query)
		syncOverlaySignal(s.ModelMenuPick, mm.Pick)
		syncOverlaySignal(s.ModelMenuActive, mm.Active)
		syncOverlaySignal(s.ModelMenuKeyed, mm.Keyed)
		if nextH := ps.modelMenuCatalogHash(); nextH != s.modelCatalogHash {
			s.modelCatalogHash = nextH
			bumpOverlayRev(s.ModelMenuCatalogRev)
		}
		if mm.Open {
			syncOverlaySignal(s.ModelMenuOpen, true)
		}
	}
	if ps.win != nil {
		ps.win.SyncAnyPanePopoverSignal()
	}
}

// SyncContextPopoverSignals 仅差量同步本窗格的上下文用量弹层开关信号。
func (ps *PaneScope) SyncContextPopoverSignals() {
	if ps == nil {
		return
	}
	if s := ps.Reactive; s != nil {
		syncOverlaySignal(s.ContextMenuOpen, ps.ContextOpen)
	}
	if ps.win != nil {
		ps.win.SyncAnyPanePopoverSignal()
	}
}

// SyncThinkingSignals 仅差量同步本窗格的思考档位弹层开关信号。
func (ps *PaneScope) SyncThinkingSignals() {
	if ps == nil {
		return
	}
	if s := ps.Reactive; s != nil {
		syncOverlaySignal(s.ThinkingOpen, ps.ThinkingOpen)
	}
	if ps.win != nil {
		ps.win.SyncAnyPanePopoverSignal()
	}
}

// SyncPermSignals 仅差量同步本窗格的权限菜单开关信号。
func (ps *PaneScope) SyncPermSignals() {
	if ps == nil {
		return
	}
	if s := ps.Reactive; s != nil {
		syncOverlaySignal(s.PermOpen, ps.PermOpen)
	}
	if ps.win != nil {
		ps.win.SyncAnyPanePopoverSignal()
	}
}

func (w *WindowScope) workflowRevertModalHash() uint64 {
	if w == nil || w.app == nil {
		return 0
	}
	st := w.app.AgentRuntime.Workflow.RevertModal
	if st == nil || !w.OwnsSharedConfirm(st.WindowID) {
		return 0
	}
	allSafe := !st.Checking && len(st.Plan.Files) > 0 && st.Plan.AllSafe()
	h := uint64(14695981039346656037)
	h = kit.FnvMixBool(h, st.Checking)
	h = kit.FnvMixBool(h, st.Submitting)
	h = kit.FnvMixBool(h, st.IsEditResend)
	h = kit.FnvMixBool(h, allSafe)
	h = kit.FnvMixBool(h, st.Plan.Unrecorded)
	h = kit.FnvMixUint64(h, uint64(len(st.Plan.Files)))
	h = kit.FnvMixUint64(h, uint64(len(st.Plan.Warnings)))
	return h
}

func (w *WindowScope) envCardMetaHash() uint64 {
	if w == nil || w.app == nil {
		return 0
	}
	p := w.app.Prefs.EnvironmentCardPrefs()
	h := uint64(14695981039346656037)
	h = kit.FnvMixBool(h, p.Open)
	h = kit.FnvMixUint64(h, uint64(len(p.Collapsed)))
	h = kit.FnvMixUint64(h, uint64(len(p.Hidden)))
	h = kit.FnvMixUint64(h, w.app.AgentRuntime.RepoScriptsCache.Gen)
	h = kit.FnvMixBool(h, w.app.AgentRuntime.RepoScriptsCache.Loading)
	h = kit.FnvMixUint64(h, uint64(len(w.app.AgentRuntime.RepoScriptsCache.Scripts)))
	return h
}

func (w *WindowScope) storageConfirmOpen() bool {
	return w != nil && (w.Confirms.StoragePurge != nil || len(w.Confirms.ArchivedBatchDeleteIDs) > 0)
}

func (w *WindowScope) filesConfirmOpen() bool {
	return w != nil && ((w.Confirms.FileDelete != nil && len(w.Confirms.FileDelete.Paths) > 0) ||
		w.Confirms.FileConflict != nil)
}

func (w *WindowScope) envCardOverlayOpen() bool {
	return w != nil && (w.EnvCard.HasOpenOverlay() || w.EnvRuntime.HasOpenMenu())
}

// OverlaySignals 惰性创建并返回本窗口专属的窗口级细粒度响应式信号集合（构建期零 Set 写入）。
func (w *WindowScope) OverlaySignals() *OverlayReactiveSignals {
	if w == nil {
		return nil
	}
	if w.Reactive != nil {
		return w.Reactive
	}
	ck := &w.CmdK
	cf := &w.Confirms
	var hc SidebarHoverCardState
	var wfRevert, wfUndo bool
	if w.app != nil {
		hc = w.app.SessionList.HoverCard
		if rm := w.app.AgentRuntime.Workflow.RevertModal; rm != nil && w.OwnsSharedConfirm(rm.WindowID) {
			wfRevert = true
		}
		if uc := w.app.AgentRuntime.Workflow.UndoConfirm; uc != nil && w.OwnsSharedConfirm(uc.WindowID) {
			wfUndo = true
		}
	}
	s := &OverlayReactiveSignals{
		CmdKOpen:             ui.NewSignal(ck.Open),
		CmdKQuery:            ui.NewSignal(ck.Query),
		CmdKActive:           ui.NewSignal(ck.Active),
		ConfirmTargetPane:    ui.NewSignal(cf.TargetPaneID),
		FullAccessConfirm:    ui.NewSignal(cf.FullAccess),
		RevertConfirm:        ui.NewSignal(cf.Revert),
		RetryConfirm:         ui.NewSignal(cf.Retry),
		StorageConfirmOpen:   ui.NewSignal(w.storageConfirmOpen()),
		TerminalCloseConfirm: ui.NewSignal(cf.TerminalClose),
		TerminalRename:       ui.NewSignal(cf.TerminalRename),
		FilesConfirmOpen:     ui.NewSignal(w.filesConfirmOpen()),
		ModelSwitchConfirm:   ui.NewSignal(cf.ModelSwitch),
		WorkflowRevertOpen:   ui.NewSignal(wfRevert),
		WorkflowRevertKey:    ui.NewSignal(w.workflowRevertModalHash()),
		WorkflowUndoOpen:     ui.NewSignal(wfUndo),
		EnvCardOverlayOpen:   ui.NewSignal(w.envCardOverlayOpen()),
		EnvCardRev:           ui.NewSignal(uint64(0)),
		HoverCardKind:        ui.NewSignal(hc.ShownKind),
		HoverCardID:          ui.NewSignal(hc.ShownID),
		HoverCardRect:        ui.NewSignal(hc.ShownRect),
		HoverCardStatsRev:    ui.NewSignal(uint64(0)),
		AnyPanePopoverOpen:   ui.NewSignal(w.HasAnyPanePopoverOpen()),
		envCardHash:          w.envCardMetaHash(),
	}
	w.Reactive = s
	return s
}

// SyncAnyPanePopoverSignal 差量更新本窗口的窗格弹层汇总信号，驱动插件遮挡与主窗状态同步而不惊动无关浮层。
func (w *WindowScope) SyncAnyPanePopoverSignal() {
	if w == nil || w.Reactive == nil {
		return
	}
	syncOverlaySignal(w.Reactive.AnyPanePopoverOpen, w.HasAnyPanePopoverOpen())
}

// SyncOverlaySignals 差量同步本窗口的全部窗口级信号与本窗口下属窗格信号，绝不惊动其他窗口。
func (w *WindowScope) SyncOverlaySignals() {
	if w == nil {
		return
	}
	if w.Reactive != nil {
		w.SyncCmdKSignals()
		w.SyncConfirmDialogSignals()
		w.SyncEnvCardSignals()
		w.SyncHoverCardSignals()
		w.SyncAnyPanePopoverSignal()
	}
	for _, ps := range w.panes {
		if ps != nil {
			ps.SyncSignals()
		}
	}
}

// SyncCmdKSignals 仅差量同步本窗口的 Cmd+K 快速命令面板细粒度信号。
func (w *WindowScope) SyncCmdKSignals() {
	if w == nil || w.Reactive == nil {
		return
	}
	s, ck := w.Reactive, &w.CmdK
	if !ck.Open {
		syncOverlaySignal(s.CmdKOpen, false)
	}
	syncOverlaySignal(s.CmdKQuery, ck.Query)
	syncOverlaySignal(s.CmdKActive, ck.Active)
	if ck.Open {
		syncOverlaySignal(s.CmdKOpen, true)
	}
}

// SyncConfirmDialogSignals 仅差量同步本窗口的各类二次确认弹窗信号。
func (w *WindowScope) SyncConfirmDialogSignals() {
	if w == nil || w.Reactive == nil {
		return
	}
	s, cf := w.Reactive, &w.Confirms
	syncOverlaySignal(s.ConfirmTargetPane, cf.TargetPaneID)
	syncOverlaySignal(s.FullAccessConfirm, cf.FullAccess)
	syncOverlaySignal(s.RevertConfirm, cf.Revert)
	syncOverlaySignal(s.RetryConfirm, cf.Retry)
	syncOverlaySignal(s.StorageConfirmOpen, w.storageConfirmOpen())
	syncOverlaySignal(s.TerminalCloseConfirm, cf.TerminalClose)
	syncOverlaySignal(s.TerminalRename, cf.TerminalRename)
	syncOverlaySignal(s.FilesConfirmOpen, w.filesConfirmOpen())
	syncOverlaySignal(s.ModelSwitchConfirm, cf.ModelSwitch)
	syncOverlaySignal(s.WorkflowRevertKey, w.workflowRevertModalHash())
	if w.app != nil {
		rm := w.app.AgentRuntime.Workflow.RevertModal
		uc := w.app.AgentRuntime.Workflow.UndoConfirm
		syncOverlaySignal(s.WorkflowRevertOpen, rm != nil && w.OwnsSharedConfirm(rm.WindowID))
		syncOverlaySignal(s.WorkflowUndoOpen, uc != nil && w.OwnsSharedConfirm(uc.WindowID))
	}
}

// SyncEnvCardSignals 仅差量同步本窗口的环境卡片浮层开关与元数据修订信号。
func (w *WindowScope) SyncEnvCardSignals() {
	if w == nil || w.Reactive == nil {
		return
	}
	s := w.Reactive
	syncOverlaySignal(s.EnvCardOverlayOpen, w.envCardOverlayOpen())
	if nextH := w.envCardMetaHash(); nextH != s.envCardHash {
		s.envCardHash = nextH
		bumpOverlayRev(s.EnvCardRev)
	}
}

// SyncHoverCardSignals 仅差量同步侧栏会话/项目悬停卡片的展示身份与锚点矩形信号（主窗使用）。
func (w *WindowScope) SyncHoverCardSignals() {
	if w == nil || w.Reactive == nil || w.app == nil {
		return
	}
	s, hc := w.Reactive, &w.app.SessionList.HoverCard
	if hc.ShownKind == HoverCardNone {
		syncOverlaySignal(s.HoverCardKind, HoverCardNone)
	}
	syncOverlaySignal(s.HoverCardID, hc.ShownID)
	syncOverlaySignal(s.HoverCardRect, hc.ShownRect)
	if hc.ShownKind != HoverCardNone {
		syncOverlaySignal(s.HoverCardKind, hc.ShownKind)
	}
}

// NotifyHoverCardStats 递增本窗口悬停卡统计修订号，仅唤醒已挂载悬停卡内容区。
func (w *WindowScope) NotifyHoverCardStats() {
	if w != nil && w.Reactive != nil {
		bumpOverlayRev(w.Reactive.HoverCardStatsRev)
	}
}

// NotifyEnvCardChanged 递增本窗口环境卡局部修订号并同步浮层开关，不广播粗粒度 DomainOverlays。
func (w *WindowScope) NotifyEnvCardChanged() {
	if w == nil || w.Reactive == nil {
		return
	}
	w.SyncEnvCardSignals()
	bumpOverlayRev(w.Reactive.EnvCardRev)
}

// BindOverlaysDomainBridge 在本窗口常驻根作用域绑定专属粗→细差量桥接，并在卸载时自动释放。
func (w *WindowScope) BindOverlaysDomainBridge() {
	if w == nil || w.app == nil {
		return
	}
	c := ui.Current()
	w.BindContext(c)
	if w.domainBridgeOwner == c {
		return
	}
	w.domainBridgeOwner = c
	ui.OnCleanup(func() {
		if w.domainBridgeOwner == c {
			w.domainBridgeOwner = nil
		}
	})
	w.watchOverlaysDomainBridge()
}

// WatchOverlaysDomainBridge 在独立挂载测试/子视图未走窗口根桥接时，为本窗口建立随组件释放的差量桥。
func (w *WindowScope) WatchOverlaysDomainBridge() {
	if w == nil || w.app == nil {
		return
	}
	if w.domainBridgeOwner != ui.Current() {
		w.watchOverlaysDomainBridge()
	}
}

func (w *WindowScope) watchOverlaysDomainBridge() {
	_ = w.OverlaySignals()
	a := w.app
	firstSync := true
	ui.Watch(func() [3]uint64 {
		return [3]uint64{
			a.Signals.Watch(kit.DomainOverlays),
			a.Signals.Watch(kit.DomainSettings),
			a.Signals.Watch(kit.DomainPanel),
		}
	}, func(_, _ [3]uint64) {
		// 因为 ui.Watch 挂载时同步执行 apply，初值已由 OverlaySignals 创建，所以跳过首帧写入。
		if firstSync {
			firstSync = false
			return
		}
		w.SyncOverlaySignals()
	})
}
