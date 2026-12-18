// panel_tabs.go 管理面板开关、最大化、快捷键切换、Escape 优先消费、顶栏新建开始页与「+」添加菜单。
package frame

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/panel/files"
	"plume/internal/app/panel/git"
	"plume/internal/app/panel/plan"
	"plume/internal/app/panel/preview"
	"plume/internal/app/panel/terminal"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/theme"
)

type addMenuOverlayKey struct {
	open     bool
	anchorID uint64
	locale   string
}

func (c *Controller) flushPendingPanelHeaderActions() {
	c.reconcileCatalog(true)
	if id := c.header.PendingCloseTabID; id != 0 {
		c.header.PendingCloseTabID = 0
		c.Close(id, false)
	}
}

// ResetHeaderTransient 重置面板顶栏的滚轮惯性、中键按压与延迟关闭瞬态，并复位标签条滚动位置。
func (c *Controller) ResetHeaderTransient() {
	if c == nil {
		return
	}
	c.header.RevealActiveTab = true
	c.header.WheelActive = false
	c.header.NativeSideways = false
	c.header.MiddleDownTabID = 0
	c.header.PendingCloseTabID = 0
	if c.tabScroll != nil {
		c.tabScroll.ScrollTo(0, 0)
	}
}

func (c *Controller) setPanelMaximized(maximized bool) {
	if c == nil || c.header.Maximized == maximized {
		return
	}
	c.CloseAddMenu()
	c.header.Maximized = maximized
	c.header.RevealActiveTab = true
	c.currentLayout().Maximized = maximized
	c.notifyPanelLayout()
}

func (c *Controller) togglePanelMaximized() {
	c.setPanelMaximized(!c.header.Maximized)
}

// ConsumesEscape 判断当前激活面板标签内是否有优先消费 Escape 的聚焦控件或瞬态浮层。
func (c *Controller) ConsumesEscape() bool {
	if c == nil {
		return false
	}
	tab, ok := c.ActiveTab()
	if !ok {
		return false
	}
	switch state.PanelTabKind(tab.Kind) {
	case state.PanelStart:
		return c.startPane.HasOpenMenu() || (c.startPane.Query != "" && isElementFocused(c.startPane.QueryHandle))
	case state.PanelTerminal:
		return terminal.ConsumesEscape(c.host.Terminal, tab.ID)
	case state.PanelFiles:
		return files.ConsumesEscape(c.host.Files, tab.ID, c.panelHandle)
	case state.PanelGit:
		return git.ConsumesEscape(c.host.Git, tab.ID)
	case state.PanelPlan:
		return plan.ConsumesEscape(c.host.Plan, tab.ID)
	case state.PanelPreview:
		return preview.HasOpenTreePopover(c.host.Preview, tab.ID)
	case state.PanelTrace:
		return isElementFocused(c.app.AgentRuntime.TracePanel.SearchHandle) || c.app.AgentRuntime.TracePanel.SelectedEntryID != ""
	default:
		if !isBuiltinPanelKind(state.PanelTabKind(tab.Kind)) && c.host != nil && c.host.PanelConsumesEscape != nil {
			return c.host.PanelConsumesEscape(tab.ID, tab.Kind)
		}
		return false
	}
}

func (c *Controller) openPanel() {
	if c == nil {
		return
	}
	c.flushClosingGhost()
	layout := c.ensureHydratedLayout(c.activeScope)
	layout.Open = true
	tab, ok := c.activeTabInLayout(layout)
	if !ok {
		tab = c.appendStartTab(layout)
	}
	c.setTabVisible(tab, true)
	c.PersistScope(c.activeScope.SessionID)
	c.app.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
	if tab.Kind == string(state.PanelTerminal) {
		c.focusTerminalByID(tab.ID)
	}
}

func (c *Controller) closePanel() {
	if c == nil {
		return
	}
	c.CloseAddMenu()
	layout := c.currentLayout()
	c.resetLayoutTransientInteractions(layout)
	if !layout.Open {
		return
	}
	wasFocused := c.PanelFocusWithin()
	c.pendingTermFocusID = 0
	layout.Open = false
	layout.DeferredOpen = false
	layout.Maximized = false
	c.header.Maximized = false
	if act, ok := c.activeTabInLayout(layout); ok {
		c.setTabVisible(act, false)
	}
	c.PersistScope(c.activeScope.SessionID)
	if wasFocused && !c.hasFocusBlocker() {
		c.focusActivePaneComposer()
	}
	c.notifyPanelLayout()
}

func (c *Controller) togglePanel() {
	if c.IsPanelOpen() {
		c.closePanel()
		return
	}
	c.openPanel()
}

func (c *Controller) newTerminalTab() (statewf.PanelTabRef, bool) {
	return c.Open(OpenRequest{
		Kind:      state.PanelTerminal,
		Multiple:  true,
		OpenPanel: true,
	})
}

func (c *Controller) addTerminalTab() {
	c.CloseAddMenu()
	fallback := func() {
		_, _ = c.newTerminalTab()
	}
	if c.host != nil && c.host.OpenTerminal != nil {
		if c.host.OpenTerminal(
			stateplugins.TerminalOpenReq{
				SessionID: c.app.CurrentID,
				CWD:       c.app.CurrentSessionCWD(),
			},
			fallback,
			func(err error) {
				c.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
				c.notifyPanelLayout()
			},
		) {
			c.notifyPanelLayout()
			return
		}
	}
	fallback()
}

// launchPanelKind 从开始页或「+」添加面板菜单打开指定类型的面板：
// 可多开面板新开一个标签；单实例面板已打开则切过去；当前停在开始页时原地替换它。
func (c *Controller) launchPanelKind(kind state.PanelTabKind) {
	c.CloseAddMenu()
	if !c.canOpenPanelKind(kind) {
		c.notifyPanelOverlay()
		return
	}
	switch kind {
	case state.PanelFiles:
		files.OpenFilesPanel(c.app, c.host.Files)
	case state.PanelGit:
		git.OpenGitPanel(c.app, c.host.Git)
	case state.PanelTerminal:
		c.addTerminalTab()
	case state.PanelTasks:
		c.openTasksPanel("")
	case state.PanelTrace:
		c.openTracePanel(c.activeScope.SessionID)
	default:
		if !isBuiltinPanelKind(kind) {
			c.launchPluginPanelKind(kind)
		}
	}
}

// togglePanelKindShortcut 响应面板专属快捷键（⌃` / ⌘P / ⇧⌘R）：
// 面板区正打开且当前就在该面板时收起面板区，否则打开或切到对应面板。
func (c *Controller) togglePanelKindShortcut(kind state.PanelTabKind) {
	c.CloseAddMenu()
	if c.IsPanelOpen() {
		if cur, ok := c.ActiveTab(); ok && cur.Kind == string(kind) {
			// 终端快捷键 ⌃` 仅在焦点正位于终端内时收起，否则优先聚焦终端输入。
			if kind == state.PanelTerminal && terminal.HasLiveTerminal(c.host.Terminal, cur.ID) {
				if h := terminal.TabHandle(c.host.Terminal, cur.ID); h != nil && h.Valid() && !isElementFocused(*h) {
					h.Focus()
					c.app.Signals.Notify(kit.DomainPanel)
					return
				}
			}
			c.closePanel()
			return
		}
	}
	if !c.canOpenPanelKind(kind) {
		return
	}
	switch kind {
	case state.PanelFiles:
		files.OpenFilesPanel(c.app, c.host.Files)
	case state.PanelGit:
		git.OpenGitPanel(c.app, c.host.Git)
	case state.PanelTasks:
		c.openTasksPanel("")
	case state.PanelTrace:
		c.openTracePanel(c.activeScope.SessionID)
	case state.PanelTerminal:
		layout := c.ensureHydratedLayout(c.activeScope)
		for i := len(layout.Tabs) - 1; i >= 0; i-- {
			if layout.Tabs[i].Kind == string(state.PanelTerminal) {
				c.openAndSelectTab(layout.Tabs[i].ID, true)
				return
			}
		}
		c.addTerminalTab()
	default:
		if !isBuiltinPanelKind(kind) {
			c.launchPluginPanelKind(kind)
		}
	}
}

// openNewStartTab 响应右侧面板顶栏「+」按钮：像浏览器新标签页一样打开/切入居中「开始」新标签页并自动聚焦搜索框。
func (c *Controller) openNewStartTab() {
	if mainWin := c.app.MainWindow(); mainWin != nil {
		mainWin.CloseTransientPopovers()
	}
	layout := c.ensureHydratedLayout(c.activeScope)
	layout.Open = true
	c.startPane.Query = ""
	c.startPane.CloseMenus()

	if cur, ok := c.activeTabInLayout(layout); !ok || cur.Kind != string(state.PanelStart) {
		if ok {
			c.setTabVisible(cur, false)
		}
		// 清理既有非激活空开始页并在最右侧新建激活一个全新的开始新标签页，避免堆积重复「开始」页。
		kept := layout.Tabs[:0]
		for _, ref := range layout.Tabs {
			if ref.Kind == string(state.PanelStart) {
				delete(c.tabShell, ref.ID)
				continue
			}
			kept = append(kept, ref)
		}
		layout.Tabs = kept
		c.appendStartTab(layout)
	}
	c.header.RevealActiveTab = true
	c.PersistScope(c.activeScope.SessionID)
	c.notifyPanelLayout()
	focusElementDeferred(&c.startPane.QueryHandle)
}

// buildPanelAddMenu 画添加面板弹出菜单（保留兼容入口供快捷键/显式打开场景使用）。
func (c *Controller) buildPanelAddMenu() {
	ui.DynamicOn(func() addMenuOverlayKey {
		_ = c.app.Signals.Watch(kit.DomainOverlays)
		if !c.addMenuOpen || !c.IsPanelOpen() {
			return addMenuOverlayKey{}
		}
		var anchorID uint64
		if c.addBtnHandle.Valid() {
			anchorID = c.addBtnHandle.ID()
		}
		return addMenuOverlayKey{open: true, anchorID: anchorID, locale: locales.ActiveLocale()}
	}, func(k addMenuOverlayKey) {
		if !k.open {
			return
		}
		c.buildPanelAddMenuPopover(locales.In(k.locale))
	})
}

func (c *Controller) buildPanelAddMenuPopover(m locales.Messages) {
	entries := c.availablePanelCatalog(c.currentPanelSessionID(), m)
	enabled := make([]bool, len(entries))
	enabledIdx := make([]int, 0, len(entries))
	for i, entry := range entries {
		ok := entry.multiple || !c.hasDockedTabOfKind(entry.kind)
		enabled[i] = ok
		if ok {
			enabledIdx = append(enabledIdx, i)
		}
	}
	if len(enabledIdx) == 0 {
		return
	}
	if c.addMenuIdx >= len(entries) || (c.addMenuIdx >= 0 && !enabled[c.addMenuIdx]) {
		c.addMenuIdx = -1
	}
	idxSig := ui.NewSignal(c.addMenuIdx)

	posInEnabled := func(idx int) int {
		for pos, entryIdx := range enabledIdx {
			if entryIdx == idx {
				return pos
			}
		}
		return -1
	}
	setIdx := func(next int) {
		c.addMenuIdx = next
		idxSig.Set(next)
	}
	closeMenu := func(restoreFocus bool) {
		c.CloseAddMenu()
		c.notifyPanelOverlay()
		if restoreFocus && c.addBtnHandle.Valid() {
			c.addBtnHandle.Focus()
		}
	}

	pal := theme.Reader()
	overlay.Popover(overlay.PopoverSpec{
		Key:          "panel-add-menu",
		Anchor:       c.addBtnHandle,
		Placement:    overlay.PlacementBottom,
		Align:        overlay.AlignStart,
		Width:        overlay.PopoverWidthDefault,
		MaxHeight:    overlay.PopoverMaxHeight,
		Surface:      overlay.SurfaceMenu,
		Role:         ui.RoleMenu,
		Label:        func() string { return m.PanelAddMenuLabel() },
		HandleEscape: true,
		OnClose:      func() { closeMenu(false) },
		OnCard: func(card ui.Element) {
			card.Focusable().FocusRing(false).Ref(&c.addMenuHandle)
			card.OverlayShortcut(0, ui.KeyEscape, func() { closeMenu(true) })
			card.OverlayShortcut(0, ui.KeyHome, func() { setIdx(enabledIdx[0]) })
			card.OverlayShortcut(0, ui.KeyEnd, func() { setIdx(enabledIdx[len(enabledIdx)-1]) })
			card.OverlayShortcut(0, ui.KeyDown, func() {
				pos := posInEnabled(idxSig.Peek())
				setIdx(enabledIdx[(pos+1)%len(enabledIdx)])
			})
			card.OverlayShortcut(0, ui.KeyUp, func() {
				pos := posInEnabled(idxSig.Peek())
				if pos <= 0 {
					setIdx(enabledIdx[len(enabledIdx)-1])
				} else {
					setIdx(enabledIdx[pos-1])
				}
			})
			confirm := func() {
				cur := idxSig.Peek()
				if cur >= 0 && cur < len(entries) && enabled[cur] {
					c.launchPanelKind(entries[cur].kind)
				}
			}
			card.OverlayShortcut(0, ui.KeyEnter, confirm)
			card.OverlayShortcut(0, ui.KeySpace, confirm)
			for i, raw := range entries {
				entry := raw
				if enabled[i] && entry.tailKey != 0 {
					card.OverlayShortcut(0, entry.tailKey, func() {
						c.launchPanelKind(entry.kind)
					})
				}
			}
		},
		Body: func(_ ui.Element) {
			for i, item := range entries {
				entry := item
				idx := i
				isEnabled := enabled[i]
				el := overlay.MenuItem(overlay.MenuItemSpec{
					Key:          "panel-add-item-" + string(entry.kind),
					Icon:         entry.icon,
					Title:        entry.title,
					Tooltip:      entry.description,
					Disabled:     !isEnabled,
					TrailingText: entry.shortcutHint,
					OnHover: func() {
						if isEnabled {
							setIdx(idx)
						}
					},
					OnClick: func() { c.launchPanelKind(entry.kind) },
				})
				if isEnabled {
					el.Style(theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
						if idxSig.Get() == idx {
							return s.Background(cur.CardHover)
						}
						return s.Attr{}
					}))
				}
			}
		},
	})
}

func (c *Controller) hasDockedTabOfKind(kind state.PanelTabKind) bool {
	if c == nil {
		return false
	}
	layout := c.layouts[c.activeScope.SessionID]
	if layout == nil {
		return false
	}
	_, ok := findRefByKind(layout.Tabs, string(kind))
	return ok
}
