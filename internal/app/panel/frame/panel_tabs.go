// panel_tabs.go 管理面板开关、快捷键切换、顶栏全屏/瞬态状态以及多标签页的创建、激活与清理。
package frame

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/panel/files"
	"plume/internal/app/panel/git"
	panelpreview "plume/internal/app/panel/preview"
	"plume/internal/app/panel/terminal"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
)

func (a *view) flushPendingPanelHeaderActions() {
	a.pruneDisabledPluginTabs(true)
	if id := a.Panels.PanelHeader.PendingCloseTabID; id != 0 {
		a.Panels.PanelHeader.PendingCloseTabID = 0
		a.closePanelTab(id)
	}
}

func (a *view) resetPanelHeaderTransient() {
	a.Panels.PanelHeader.RevealActiveTab = true
	a.Panels.PanelHeader.WheelActive = false
	a.Panels.PanelHeader.NativeSideways = false
	a.Panels.PanelHeader.MiddleDownTabID = 0
	a.Panels.PanelHeader.PendingCloseTabID = 0
	if a.Panels.PanelTabScroll != nil {
		a.Panels.PanelTabScroll.ScrollTo(0, 0)
	}
}

func (a *view) setPanelMaximized(maximized bool) {
	if a.Panels.PanelHeader.Maximized == maximized {
		return
	}
	a.ClosePanelAddMenu()
	a.Panels.PanelHeader.Maximized = maximized
	a.Panels.PanelHeader.RevealActiveTab = true
	if a.Panels.SessionPanels != nil {
		if st := a.Panels.SessionPanels[a.CurrentID]; st != nil {
			st.Maximized = maximized
		}
	}
	a.Signals.Notify(kit.DomainPanel, kit.DomainLayout, kit.DomainOverlays)
}

func (a *view) togglePanelMaximized() {
	a.setPanelMaximized(!a.Panels.PanelHeader.Maximized)
}

// panelConsumesEscape 判断当前面板内是否有优先处理 Escape 的聚焦控件（终端 PTY、文件筛选/新建输入框、Git 提交框）。
func (a *view) panelConsumesEscape() bool {
	tab := a.ActivePanelTab()
	if tab == nil {
		return false
	}
	switch tab.Kind {
	case state.PanelStart:
		return a.Panels.StartPane.HasOpenMenu() || (a.Panels.StartPane.Query != "" && isElementFocused(a.Panels.StartPane.QueryHandle))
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
			if tab.Files.Query != "" && isElementFocusWithin(a.Panels.PanelHandle) {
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
		if isElementFocused(a.AgentRuntime.TracePanel.SearchHandle) || a.AgentRuntime.TracePanel.SelectedEntryID != "" {
			return true
		}
	default:
		if !isBuiltinPanelKind(tab.Kind) && a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Plugins != nil {
			return a.RT.Ext.Plugins.PanelConsumesEscape(tab.Id, string(tab.Kind))
		}
	}
	return false
}

func (a *view) newStartTab() *state.PanelTab {
	a.Panels.NextPanelTabID++
	tab := &state.PanelTab{
		Id:   a.Panels.NextPanelTabID,
		Kind: state.PanelStart,
	}
	a.Panels.PanelTabs = append(a.Panels.PanelTabs, tab)
	a.Panels.ActivePanelTabID = tab.Id
	return tab
}

func (a *view) openPanel() {
	a.Panels.PanelOpen = true
	tab := a.ActivePanelTab()
	if tab == nil {
		tab = a.newStartTab()
	}
	a.syncPanelPersistence()
	a.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
	if tab != nil && tab.Kind == state.PanelTerminal && tab.Term != nil {
		a.focusTerminalTab(tab)
	}
}

func (a *view) resetAllFilesDragStates() {
	for _, tab := range a.Panels.PanelTabs {
		if tab.Kind == state.PanelFiles && tab.Files != nil && tab.Files.DragActivePath != "" {
			files.ResetFilesDragState(tab.Files)
		}
		if tab.Kind == state.PanelPreview && tab.Preview != nil {
			tab.Preview.ImgView.Dragging = false
			tab.Preview.ImgView.Gliding = false
		}
	}
}

func (a *view) closePanel() {
	a.ClosePanelAddMenu()
	a.resetAllFilesDragStates()
	if !a.Panels.PanelOpen {
		return
	}
	wasFocused := a.panelFocusWithin()
	a.host.pendingTermFocusID = 0
	a.Panels.PanelOpen = false
	a.Panels.PanelHeader.Maximized = false
	a.syncPanelPersistence()
	if wasFocused && !a.Settings.SettingsOpen && !a.Overlays.ModelMenu.Open && !a.HasSessionDialog() && !a.HasProjectDialog() {
		a.focusActivePaneComposer()
	}
	a.Signals.Notify(kit.DomainPanel, kit.DomainLayout, kit.DomainOverlays)
}

func (a *view) togglePanel() {
	if a.Panels.PanelOpen {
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
	a.Panels.NextPanelTabID++
	a.Panels.NextTerminalNum++
	tab := &state.PanelTab{
		Id:     a.Panels.NextPanelTabID,
		Kind:   state.PanelTerminal,
		Number: a.Panels.NextTerminalNum,
	}
	a.InsertPanelTab(tab)
	terminal.StartTerminal(a.App, a.host.Terminal, tab)
	return tab
}

func (a *view) addTerminalTab() {
	a.ClosePanelAddMenu()
	if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Plugins != nil {
		if handled, err := a.RT.Ext.Plugins.OpenTerminal(stateplugins.TerminalOpenReq{SessionID: a.CurrentID, CWD: a.CurrentSessionCWD()}); handled {
			if err != nil {
				a.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
			}
			a.Signals.Notify(kit.DomainPanel, kit.DomainLayout, kit.DomainOverlays)
			return
		}
	}
	a.Panels.PanelOpen = true
	tab := a.newTerminalTab()
	a.syncPanelPersistence()
	a.Signals.Notify(kit.DomainPanel, kit.DomainLayout, kit.DomainOverlays)
	if tab.Term != nil {
		a.focusTerminalTab(tab)
	}
}

// launchPanelKind 从开始页或「+」添加面板菜单打开指定类型的面板：
// 可多开面板新开一个标签；单实例面板已打开则切过去；当前停在开始页时原地替换它。
func (a *view) launchPanelKind(kind state.PanelTabKind) {
	a.ClosePanelAddMenu()
	if !a.canOpenPanelKind(kind) {
		a.Signals.Notify(kit.DomainPanel, kit.DomainOverlays)
		return
	}
	switch kind {
	case state.PanelFiles:
		files.OpenFilesPanel(a.App, a.host.Files)
	case state.PanelGit:
		git.OpenGitPanel(a.App, a.host.Git)
	case state.PanelTerminal:
		a.addTerminalTab()
	case state.PanelTasks:
		a.openTasksPanel("")
	case state.PanelTrace:
		a.openTracePanel(a.CurrentID)
	default:
		if !isBuiltinPanelKind(kind) {
			a.launchPluginPanelKind(kind)
		}
	}
}

// togglePanelKindShortcut 响应面板专属快捷键（⌃` / ⌘P / ⇧⌘R）：
// 面板区正打开且当前就在该面板时收起面板区，否则打开或切到对应面板（对齐旧 Plume app.tsx）。
func (a *view) togglePanelKindShortcut(kind state.PanelTabKind) {
	a.ClosePanelAddMenu()
	if a.Panels.PanelOpen {
		if cur := a.ActivePanelTab(); cur != nil && cur.Kind == kind {
			// 终端快捷键 ⌃` 仅在焦点正位于终端内时收起，否则优先聚焦终端输入（对齐 terminal-and-ssh.md）。
			if kind == state.PanelTerminal && cur.Term != nil && cur.Handle.Valid() && !isElementFocused(cur.Handle) {
				cur.Handle.Focus()
				a.Signals.Notify(kit.DomainPanel)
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
		files.OpenFilesPanel(a.App, a.host.Files)
	case state.PanelGit:
		git.OpenGitPanel(a.App, a.host.Git)
	case state.PanelTasks:
		a.openTasksPanel("")
	case state.PanelTrace:
		a.openTracePanel(a.CurrentID)
	case state.PanelTerminal:
		for i := len(a.Panels.PanelTabs) - 1; i >= 0; i-- {
			if a.Panels.PanelTabs[i].Kind == state.PanelTerminal {
				existing := a.Panels.PanelTabs[i]
				a.DropActiveStartTab()
				a.Panels.PanelOpen = true
				a.Panels.ActivePanelTabID = existing.Id
				a.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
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
	a.ClosePanelAddMenu()
	a.resetAllFilesDragStates()
	if a.Panels.ActivePanelTabID == id {
		a.Panels.PanelHeader.RevealActiveTab = true
		a.Signals.Notify(kit.DomainPanel, kit.DomainOverlays)
		if tab := a.ActivePanelTab(); tab != nil && tab.Kind == state.PanelTerminal && tab.Term != nil {
			a.focusTerminalTab(tab)
		}
		return
	}
	for _, tab := range a.Panels.PanelTabs {
		if tab.Id == id {
			a.Panels.ActivePanelTabID = id
			a.syncPanelPersistence()
			a.Signals.Notify(kit.DomainPanel, kit.DomainLayout, kit.DomainOverlays)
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
	a.ClosePanelAddMenu()
	for _, tab := range a.Panels.PanelTabs {
		if tab.Id != id {
			continue
		}
		if terminal.PanelTabNeedsCloseConfirm(a.App, tab) {
			a.Overlays.Confirms.TerminalClose = &state.TerminalCloseConfirmState{
				TabID: tab.Id,
				Title: PanelTabLabel(tab),
			}
			a.Signals.Notify(kit.DomainPanel, kit.DomainOverlays)
			return
		}
		if a.interceptPluginPanelClose(tab) {
			a.Signals.Notify(kit.DomainPanel, kit.DomainOverlays)
			return
		}
	}
	a.forceClosePanelTab(id)
}

func (a *view) forceClosePanelTab(id int) {
	a.ClosePanelAddMenu()
	idx := -1
	for i, tab := range a.Panels.PanelTabs {
		if tab.Id == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	wasFocused := a.panelFocusWithin()
	tab := a.Panels.PanelTabs[idx]
	tab.Handle = ui.Element{}
	a.cleanupPanelTab(tab)
	a.Panels.PanelTabs = append(a.Panels.PanelTabs[:idx], a.Panels.PanelTabs[idx+1:]...)

	if len(a.Panels.PanelTabs) == 0 {
		a.Panels.ActivePanelTabID, a.Panels.PanelOpen, a.Panels.PanelHeader.Maximized = 0, false, false
		a.syncPanelPersistence()
		if wasFocused && !a.Settings.SettingsOpen && !a.Overlays.ModelMenu.Open && !a.HasSessionDialog() && !a.HasProjectDialog() {
			a.focusActivePaneComposer()
		}
		a.Signals.Notify(kit.DomainPanel, kit.DomainLayout, kit.DomainOverlays)
		return
	}
	if a.Panels.ActivePanelTabID == id {
		nextIdx := min(idx, len(a.Panels.PanelTabs)-1)
		next := a.Panels.PanelTabs[nextIdx]
		a.Panels.ActivePanelTabID = next.Id
		if a.Panels.PanelOpen && next.Kind == state.PanelTerminal && next.Term != nil {
			focusElementDeferred(&next.Handle)
		}
	}
	a.syncPanelPersistence()
	a.Signals.Notify(kit.DomainPanel, kit.DomainLayout, kit.DomainOverlays)
}

func (a *view) cleanupPanelTab(tab *state.PanelTab) {
	if tab == nil {
		return
	}
	switch tab.Kind {
	case state.PanelTerminal:
		terminal.StopTerminal(a.App, tab)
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
		if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Plugins != nil {
			a.RT.Ext.Plugins.CleanupDocumentViewer(fmt.Sprintf("tab-%d", tab.Id))
		}
	default:
		if !isBuiltinPanelKind(tab.Kind) && a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Plugins != nil {
			a.RT.Ext.Plugins.CleanupPanelTab(tab.Id, string(tab.Kind))
		}
	}
}
