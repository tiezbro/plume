// panel_tabs.go 管理面板开关、快捷键切换、顶栏全屏/瞬态状态以及多标签页的创建、激活与清理。
package frame

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/panel/files"
	"plume/internal/app/panel/git"
	panelpreview "plume/internal/app/panel/preview"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
)

func (a *view) flushPendingPanelHeaderActions() {
	a.pruneDisabledPluginTabs(true)
	if id := a.panels.PanelHeader.PendingCloseTabID; id != 0 {
		a.panels.PanelHeader.PendingCloseTabID = 0
		a.closePanelTab(id)
	}
}

func (a *view) resetPanelHeaderTransient() {
	a.panels.PanelHeader.RevealActiveTab = true
	a.panels.PanelHeader.WheelActive = false
	a.panels.PanelHeader.NativeSideways = false
	a.panels.PanelHeader.MiddleDownTabID = 0
	a.panels.PanelHeader.PendingCloseTabID = 0
	if a.panels.PanelTabScroll != nil {
		a.panels.PanelTabScroll.ScrollTo(0, 0)
	}
}

func (a *view) setPanelMaximized(maximized bool) {
	if a.panels.PanelHeader.Maximized == maximized {
		return
	}
	a.closePanelAddMenu()
	a.panels.PanelHeader.Maximized = maximized
	a.panels.PanelHeader.RevealActiveTab = true
	if a.panels.SessionPanels != nil {
		if st := a.panels.SessionPanels[a.currentID()]; st != nil {
			st.Maximized = maximized
		}
	}
	a.signals.Notify(kit.DomainPanel, kit.DomainLayout, kit.DomainOverlays)
}

func (a *view) togglePanelMaximized() {
	a.setPanelMaximized(!a.panels.PanelHeader.Maximized)
}

// panelConsumesEscape 判断当前面板内是否有优先处理 Escape 的聚焦控件（终端 PTY、文件筛选/新建输入框、Git 提交框）。
func (a *view) panelConsumesEscape() bool {
	tab := a.activePanelTab()
	if tab == nil {
		return false
	}
	switch tab.Kind {
	case state.PanelStart:
		return a.panels.StartPane.HasOpenMenu() || (a.panels.StartPane.Query != "" && isElementFocused(a.panels.StartPane.QueryHandle))
	case state.PanelTerminal:
		return isElementFocused(tab.Handle) || (tab.SearchOpen && isElementFocused(tab.SearchHandle))
	case state.PanelFiles:
		if tab.Files != nil {
			if tab.Files.RenamingPath != "" && isElementFocused(tab.Files.RenameInput) {
				return true
			}
			if tab.Files.CreatingFile && isElementFocused(tab.Files.NewFileInput) {
				return true
			}
			if tab.Files.Query != "" && isElementFocusWithin(a.panels.PanelHandle) {
				return true
			}
		}
	case state.PanelGit:
		if tab.Git != nil && isElementFocused(tab.Git.CommitInput) {
			return true
		}
	case state.PanelPlan:
		if tab.Plan != nil && (tab.Plan.PickerOpen || isElementFocused(tab.Plan.CommentInputHandle)) {
			return true
		}
	case state.PanelTrace:
		if isElementFocused(a.agentRuntime.TracePanel.SearchHandle) || a.agentRuntime.TracePanel.SelectedEntryID != "" {
			return true
		}
	default:
		if !isBuiltinPanelKind(tab.Kind) && a.rt != nil && a.rt.Ext != nil && a.rt.Ext.Plugins != nil {
			return a.rt.Ext.Plugins.PanelConsumesEscape(tab.Id, string(tab.Kind))
		}
	}
	return false
}

func (a *view) newStartTab() *state.PanelTab {
	a.panels.NextPanelTabID++
	tab := &state.PanelTab{
		Id:   a.panels.NextPanelTabID,
		Kind: state.PanelStart,
	}
	a.panels.PanelTabs = append(a.panels.PanelTabs, tab)
	a.panels.ActivePanelTabID = tab.Id
	return tab
}

func (a *view) openPanel() {
	a.panels.PanelOpen = true
	tab := a.activePanelTab()
	if tab == nil {
		tab = a.newStartTab()
	}
	a.syncPanelPersistence()
	a.signals.Notify(kit.DomainPanel, kit.DomainLayout)
	if tab != nil && tab.Kind == state.PanelTerminal && tab.Term != nil {
		a.focusTerminalTab(tab)
	}
}

func (a *view) resetAllFilesDragStates() {
	for _, tab := range a.panels.PanelTabs {
		if tab.Kind == state.PanelFiles && tab.Files != nil && tab.Files.DragActivePath != "" {
			files.ResetFilesDragState(tab.Files)
		}
		if tab.Kind == state.PanelPreview && tab.Preview != nil {
			tab.Preview.ImgView.Dragging = false
			tab.Preview.ImgView.Gliding = false
		}
	}
}

func pausePanelPreviewMedia(tabs ...*state.PanelTab) {
	for _, tab := range tabs {
		if tab == nil || tab.Kind != state.PanelPreview || tab.Preview == nil {
			continue
		}
		if tab.Preview.VideoPlayer != nil {
			tab.Preview.VideoPlayer.Pause()
		}
		if tab.Preview.AudioPlayer != nil {
			tab.Preview.AudioPlayer.Pause()
		}
	}
}

func (a *view) closePanel() {
	a.closePanelAddMenu()
	a.resetAllFilesDragStates()
	pausePanelPreviewMedia(a.panels.PanelTabs...)
	if !a.panels.PanelOpen {
		return
	}
	wasFocused := a.panelFocusWithin()
	a.host.pendingTermFocusID = 0
	a.panels.PanelOpen = false
	a.panels.PanelHeader.Maximized = false
	a.syncPanelPersistence()
	if wasFocused && !a.settings.SettingsOpen && !a.mainWin.HasAnyPaneModelMenuOpen() && !a.mainWin.HasSessionDialog() && !a.hasProjectDialog() {
		a.focusActivePaneComposer()
	}
	a.signals.Notify(kit.DomainPanel, kit.DomainLayout, kit.DomainOverlays)
}

func (a *view) togglePanel() {
	if a.panels.PanelOpen {
		a.closePanel()
		return
	}
	a.openPanel()
}

func (a *view) focusTerminalTab(tab *state.PanelTab) {
	if tab == nil || tab.Term == nil {
		return
	}
	a.host.pendingTermFocusID = tab.Id
	focusElementDeferred(&tab.Handle)
}

func (a *view) ensureTerminalToggleWiring() {
	if a.host.Terminal != nil && a.host.Terminal.ToggleTerminalPanel == nil {
		a.host.Terminal.ToggleTerminalPanel = func() {
			a.togglePanelKindShortcut(state.PanelTerminal)
		}
	}
}

func (a *view) newTerminalTab() *state.PanelTab {
	a.ensureTerminalToggleWiring()
	a.panels.NextPanelTabID++
	a.panels.NextTerminalNum++
	tab := &state.PanelTab{
		Id:     a.panels.NextPanelTabID,
		Kind:   state.PanelTerminal,
		Number: a.panels.NextTerminalNum,
	}
	a.insertPanelTab(tab)
	a.startTerminal(tab)
	return tab
}

func (a *view) addTerminalTab() {
	a.closePanelAddMenu()
	if a.rt != nil && a.rt.Ext != nil && a.rt.Ext.Plugins != nil {
		if handled, err := a.rt.Ext.Plugins.OpenTerminal(stateplugins.TerminalOpenReq{SessionID: a.currentID(), CWD: a.currentSessionCWD()}); handled {
			if err != nil {
				a.pushToast(ui.Toast{Title: err.Error(), Type: "error"})
			}
			a.signals.Notify(kit.DomainPanel, kit.DomainLayout, kit.DomainOverlays)
			return
		}
	}
	a.panels.PanelOpen = true
	tab := a.newTerminalTab()
	a.syncPanelPersistence()
	a.signals.Notify(kit.DomainPanel, kit.DomainLayout, kit.DomainOverlays)
	if tab.Term != nil {
		a.focusTerminalTab(tab)
	}
}

// launchPanelKind 从开始页或「+」添加面板菜单打开指定类型的面板：
// 可多开面板新开一个标签；单实例面板已打开则切过去；当前停在开始页时原地替换它。
func (a *view) launchPanelKind(kind state.PanelTabKind) {
	a.closePanelAddMenu()
	if !a.canOpenPanelKind(kind) {
		a.signals.Notify(kit.DomainPanel, kit.DomainOverlays)
		return
	}
	switch kind {
	case state.PanelFiles:
		a.openFilesPanel()
	case state.PanelGit:
		a.openGitPanel()
	case state.PanelTerminal:
		a.addTerminalTab()
	case state.PanelTasks:
		a.openTasksPanel("")
	case state.PanelTrace:
		a.openTracePanel(a.currentID())
	default:
		if !isBuiltinPanelKind(kind) {
			a.launchPluginPanelKind(kind)
		}
	}
}

// togglePanelKindShortcut 响应面板专属快捷键（⌃` / ⌘P / ⇧⌘R）：
// 面板区正打开且当前就在该面板时收起面板区，否则打开或切到对应面板（对齐旧 Plume app.tsx）。
func (a *view) togglePanelKindShortcut(kind state.PanelTabKind) {
	a.closePanelAddMenu()
	if a.panels.PanelOpen {
		if cur := a.activePanelTab(); cur != nil && cur.Kind == kind {
			// 终端快捷键 ⌃` 仅在焦点正位于终端内时收起，否则优先聚焦终端输入（对齐 terminal-and-ssh.md）。
			if kind == state.PanelTerminal && cur.Term != nil && cur.Handle.Valid() && !isElementFocused(cur.Handle) {
				cur.Handle.Focus()
				a.signals.Notify(kit.DomainPanel)
				return
			}
			a.closePanel()
			return
		}
	}
	if !a.canOpenPanelKind(kind) {
		return
	}
	switch kind {
	case state.PanelFiles:
		a.openFilesPanel()
	case state.PanelGit:
		a.openGitPanel()
	case state.PanelTasks:
		a.openTasksPanel("")
	case state.PanelTrace:
		a.openTracePanel(a.currentID())
	case state.PanelTerminal:
		for i := len(a.panels.PanelTabs) - 1; i >= 0; i-- {
			if a.panels.PanelTabs[i].Kind == state.PanelTerminal {
				existing := a.panels.PanelTabs[i]
				a.dropActiveStartTab()
				a.panels.PanelOpen = true
				a.panels.ActivePanelTabID = existing.Id
				a.signals.Notify(kit.DomainPanel, kit.DomainLayout)
				if existing.Term != nil {
					a.focusTerminalTab(existing)
				}
				return
			}
		}
		a.addTerminalTab()
	default:
		if !isBuiltinPanelKind(kind) {
			a.launchPluginPanelKind(kind)
		}
	}
}

func (a *view) selectPanelTab(id int) {
	a.closePanelAddMenu()
	a.resetAllFilesDragStates()
	if a.panels.ActivePanelTabID == id {
		a.panels.PanelHeader.RevealActiveTab = true
		a.signals.Notify(kit.DomainPanel, kit.DomainOverlays)
		if tab := a.activePanelTab(); tab != nil && tab.Kind == state.PanelTerminal && tab.Term != nil {
			a.focusTerminalTab(tab)
		}
		return
	}
	for _, tab := range a.panels.PanelTabs {
		if tab.Id == id {
			if prev := a.activePanelTab(); prev != nil && prev.Id != id {
				pausePanelPreviewMedia(prev)
			}
			a.panels.ActivePanelTabID = id
			a.syncPanelPersistence()
			a.signals.Notify(kit.DomainPanel, kit.DomainLayout, kit.DomainOverlays)
			if tab.Kind == state.PanelTerminal && tab.Term != nil {
				a.focusTerminalTab(tab)
			} else {
				a.host.pendingTermFocusID = 0
			}
			return
		}
	}
}

func (a *view) closePanelTab(id int) {
	a.closePanelAddMenu()
	for _, tab := range a.panels.PanelTabs {
		if tab.Id != id {
			continue
		}
		if a.panelTabNeedsCloseConfirm(tab) {
			win := a.mainWin
			win.Confirms.TerminalClose = &state.TerminalCloseConfirmState{
				TabID: tab.Id,
				Title: PanelTabLabel(tab),
			}
			win.SyncConfirmDialogSignals()
			a.signals.Notify(kit.DomainPanel, kit.DomainOverlays)
			return
		}
		if a.interceptPluginPanelClose(tab) {
			a.signals.Notify(kit.DomainPanel, kit.DomainOverlays)
			return
		}
	}
	a.forceClosePanelTab(id)
}

func (a *view) forceClosePanelTab(id int) {
	a.closePanelAddMenu()
	idx := -1
	for i, tab := range a.panels.PanelTabs {
		if tab.Id == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	wasFocused := a.panelFocusWithin()
	tab := a.panels.PanelTabs[idx]
	tab.Handle = ui.Element{}
	a.cleanupPanelTab(tab)
	a.panels.PanelTabs = append(a.panels.PanelTabs[:idx], a.panels.PanelTabs[idx+1:]...)

	if len(a.panels.PanelTabs) == 0 {
		a.panels.ActivePanelTabID, a.panels.PanelOpen, a.panels.PanelHeader.Maximized = 0, false, false
		a.syncPanelPersistence()
		if wasFocused && !a.settings.SettingsOpen && !a.mainWin.HasAnyPaneModelMenuOpen() && !a.mainWin.HasSessionDialog() && !a.hasProjectDialog() {
			a.focusActivePaneComposer()
		}
		a.signals.Notify(kit.DomainPanel, kit.DomainLayout, kit.DomainOverlays)
		return
	}
	if a.panels.ActivePanelTabID == id {
		nextIdx := min(idx, len(a.panels.PanelTabs)-1)
		next := a.panels.PanelTabs[nextIdx]
		a.panels.ActivePanelTabID = next.Id
		if a.panels.PanelOpen && next.Kind == state.PanelTerminal && next.Term != nil {
			focusElementDeferred(&next.Handle)
		}
	}
	a.syncPanelPersistence()
	a.signals.Notify(kit.DomainPanel, kit.DomainLayout, kit.DomainOverlays)
}

func (a *view) cleanupPanelTab(tab *state.PanelTab) {
	if tab == nil {
		return
	}
	switch tab.Kind {
	case state.PanelTerminal:
		a.stopTerminal(tab)
	case state.PanelFiles:
		if tab.Files != nil {
			tab.Files.StopWatchers()
		}
	case state.PanelGit:
		if a.host != nil {
			git.DisposeTabCache(a.host.Git, tab.Id)
		}
	case state.PanelPreview:
		if tab.Preview != nil {
			tab.Preview.StopLoad()
			tab.Preview.CleanupMedia()
		}
		if a.host != nil {
			panelpreview.DisposeTabDocState(a.host.Preview, tab.Id)
		}
		if a.rt != nil && a.rt.Ext != nil && a.rt.Ext.Plugins != nil {
			a.rt.Ext.Plugins.CleanupDocumentViewer(fmt.Sprintf("tab-%d", tab.Id))
		}
	default:
		if !isBuiltinPanelKind(tab.Kind) && a.rt != nil && a.rt.Ext != nil && a.rt.Ext.Plugins != nil {
			a.rt.Ext.Plugins.CleanupPanelTab(tab.Id, string(tab.Kind))
		}
	}
}
