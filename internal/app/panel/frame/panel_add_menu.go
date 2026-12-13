// panel_add_menu.go 渲染右侧面板顶栏“+”号新建面板弹出菜单。
package frame

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/theme"
)

type addMenuOverlayKey struct {
	open     bool
	anchorID uint64
	locale   string
}

// openNewStartTab 响应右侧面板顶栏「+」按钮：像浏览器新标签页一样打开/切入居中「开始」新标签页并自动聚焦搜索框。
func (a *view) openNewStartTab() {
	a.mainWin.CloseTransientPopovers()
	a.panels.PanelOpen = true
	a.panels.StartPane.Query = ""
	a.panels.StartPane.CloseMenus()
	if cur := a.activePanelTab(); cur == nil || cur.Kind != state.PanelStart {
		// 清理既有非激活空开始页并在最右侧新建激活一个全新的开始新标签页，避免堆积重复「开始」页。
		kept := a.panels.PanelTabs[:0]
		for _, tab := range a.panels.PanelTabs {
			if tab.Kind == state.PanelStart {
				continue
			}
			kept = append(kept, tab)
		}
		a.panels.PanelTabs = kept
		a.newStartTab()
	}
	a.panels.PanelHeader.RevealActiveTab = true
	a.syncPanelPersistence()
	a.signals.Notify(kit.DomainPanel, kit.DomainLayout, kit.DomainOverlays)
	focusElementDeferred(&a.panels.StartPane.QueryHandle)
}

// buildPanelAddMenu 画添加面板弹出菜单（保留兼容入口供快捷键/显式打开场景使用）。
// 展示图标、名称与右侧快捷键，已打开的单实例面板置灰不可重复添加；支持方向键/Home/End/Enter/Esc 与快捷键尾键直达。
func (a *view) buildPanelAddMenu() {
	ui.DynamicOn(func() addMenuOverlayKey {
		_ = a.signals.Watch(kit.DomainOverlays)
		if !a.panels.PanelAddMenuOpen || !a.panels.PanelOpen {
			return addMenuOverlayKey{}
		}
		var anchorID uint64
		if a.panels.PanelAddBtnHandle.Valid() {
			anchorID = a.panels.PanelAddBtnHandle.ID()
		}
		return addMenuOverlayKey{open: true, anchorID: anchorID, locale: locales.ActiveLocale()}
	}, func(k addMenuOverlayKey) {
		if !k.open {
			return
		}
		a.buildPanelAddMenuPopover(locales.In(k.locale))
	})
}

// buildPanelAddMenuPopover 的菜单项标题由 m 拼成纯字符串，语言经外层 DynamicOn 键传入，避免构建体直接读语言。
func (a *view) buildPanelAddMenuPopover(m locales.Messages) {
	entries := a.availablePanelCatalog(a.currentPanelSessionID(), m)
	enabled := make([]bool, len(entries))
	enabledIdx := make([]int, 0, len(entries))
	for i, entry := range entries {
		ok := entry.multiple || a.findPanelTabByKind(entry.kind) == nil
		enabled[i] = ok
		if ok {
			enabledIdx = append(enabledIdx, i)
		}
	}
	if len(enabledIdx) == 0 {
		return
	}
	if a.panels.PanelAddMenuIdx >= len(entries) || (a.panels.PanelAddMenuIdx >= 0 && !enabled[a.panels.PanelAddMenuIdx]) {
		a.panels.PanelAddMenuIdx = -1
	}
	idxSig := ui.NewSignal(a.panels.PanelAddMenuIdx)

	posInEnabled := func(idx int) int {
		for pos, entryIdx := range enabledIdx {
			if entryIdx == idx {
				return pos
			}
		}
		return -1
	}
	setIdx := func(next int) {
		a.panels.PanelAddMenuIdx = next
		idxSig.Set(next)
	}
	closeMenu := func(restoreFocus bool) {
		a.closePanelAddMenu()
		a.signals.Notify(kit.DomainPanel, kit.DomainOverlays)
		if restoreFocus && a.panels.PanelAddBtnHandle.Valid() {
			a.panels.PanelAddBtnHandle.Focus()
		}
	}

	pal := theme.Reader()
	overlay.Popover(overlay.PopoverSpec{
		Key:          "panel-add-menu",
		Anchor:       a.panels.PanelAddBtnHandle,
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
			card.Focusable().FocusRing(false).Ref(&a.panels.PanelAddMenuHandle)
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
					a.launchPanelKind(entries[cur].kind)
				}
			}
			card.OverlayShortcut(0, ui.KeyEnter, confirm)
			card.OverlayShortcut(0, ui.KeySpace, confirm)
			for i, raw := range entries {
				entry := raw
				if enabled[i] && entry.tailKey != 0 {
					card.OverlayShortcut(0, entry.tailKey, func() {
						a.launchPanelKind(entry.kind)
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
					OnClick: func() { a.launchPanelKind(entry.kind) },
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
