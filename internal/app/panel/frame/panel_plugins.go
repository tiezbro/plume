// panel_plugins.go 接入 PanelTabContributor 动态插件面板目录、显式上下文渲染、Escape 派发、清理与热停用退场。
package frame

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
)

func (a *view) rememberPluginPanelMeta(spec stateplugins.PluginPanelSpec) {
	if a == nil || !a.bound || spec.Kind == "" {
		return
	}
	if a.panels.PluginMeta == nil {
		a.panels.PluginMeta = map[string]state.PluginPanelMeta{}
	}
	cur := a.panels.PluginMeta[spec.Kind]
	if strings.TrimSpace(spec.Title) != "" {
		cur.Title = strings.TrimSpace(spec.Title)
	}
	if spec.Icon != nil {
		cur.Icon = spec.Icon
	}
	a.panels.PluginMeta[spec.Kind] = cur
}

func (a *view) cachedPluginPanelMeta(kind string) (state.PluginPanelMeta, bool) {
	if a == nil || !a.bound || a.panels.PluginMeta == nil {
		return state.PluginPanelMeta{}, false
	}
	meta, ok := a.panels.PluginMeta[kind]
	return meta, ok
}

func (a *view) syncPanelPersistence() {
	if a != nil && a.bound && a.host != nil && a.host.SyncCurrentSessionPanelPersistence != nil {
		a.host.SyncCurrentSessionPanelPersistence()
	}
}

func isBuiltinPanelKind(kind state.PanelTabKind) bool {
	switch kind {
	case "", state.PanelStart, state.PanelTerminal, state.PanelFiles, state.PanelPreview,
		state.PanelGit, state.PanelReview, state.PanelPlan,
		state.PanelTasks, state.PanelTrace:
		return true
	default:
		return false
	}
}

func (a *view) fallbackPluginPanelLabel(tab *state.PanelTab) string {
	if tab == nil {
		return ""
	}
	if title := strings.TrimSpace(tab.Title); title != "" {
		return title
	}
	if meta, ok := a.cachedPluginPanelMeta(string(tab.Kind)); ok && meta.Title != "" {
		return meta.Title
	}
	return string(tab.Kind)
}

func (a *view) fallbackPluginPanelIcon(tab *state.PanelTab) *ui.SVG {
	if tab != nil {
		if meta, ok := a.cachedPluginPanelMeta(string(tab.Kind)); ok && meta.Icon != nil {
			return meta.Icon
		}
	}
	return icons.Puzzle
}

// formatPanelShortcutHint 规整面板快捷键提示，统一 macOS 符号快捷键为紧凑无空格样式（如 ⌘⇧B、⌥⌘S、⌃`）。
func formatPanelShortcutHint(hint string) string {
	trimmed := strings.TrimSpace(hint)
	if trimmed == "" {
		return ""
	}
	if strings.ContainsAny(trimmed, "⌘⇧⌥⌃") {
		return strings.Join(strings.Fields(trimmed), "")
	}
	return trimmed
}

// listedPanelCatalog 返回内建面板与已启用插件动态面板合并后的完整面板目录。
func (a *view) listedPanelCatalog(m locales.Messages) []panelCatalogEntry {
	entries := listedPanelCatalog(m)
	if a == nil || !a.bound || (a.rt == nil || a.rt.Ext == nil || a.rt.Ext.Plugins == nil) {
		return entries
	}
	seen := make(map[state.PanelTabKind]struct{}, len(entries))
	for _, e := range entries {
		seen[e.kind] = struct{}{}
	}
	for _, spec := range a.rt.Ext.Plugins.PanelSpecs(m) {
		kind := state.PanelTabKind(strings.TrimSpace(spec.Kind))
		if kind == "" {
			continue
		}
		if _, dup := seen[kind]; dup {
			continue
		}
		seen[kind] = struct{}{}
		a.rememberPluginPanelMeta(spec)
		icon := spec.Icon
		if icon == nil {
			icon = icons.Puzzle
		}
		title := strings.TrimSpace(spec.Title)
		if title == "" {
			title = string(kind)
		}
		entries = append(entries, panelCatalogEntry{
			kind:         kind,
			title:        title,
			description:  strings.TrimSpace(spec.Description),
			icon:         icon,
			shortcutHint: formatPanelShortcutHint(spec.ShortcutHint),
			tailKey:      spec.TailKey,
			multiple:     spec.Multiple,
			available:    spec.Available,
		})
	}
	return entries
}

func (a *view) findPluginPanel(kind string, m locales.Messages) (stateplugins.PanelTabContributor, stateplugins.PluginPanelSpec, bool) {
	if a == nil || !a.bound || (a.rt == nil || a.rt.Ext == nil || a.rt.Ext.Plugins == nil) || strings.TrimSpace(kind) == "" {
		return nil, stateplugins.PluginPanelSpec{}, false
	}
	for _, pc := range a.rt.Ext.Plugins.PanelTabContributors() {
		for _, spec := range pc.PanelSpecs(m) {
			if spec.Kind == kind {
				a.rememberPluginPanelMeta(spec)
				return pc, spec, true
			}
		}
	}
	return nil, stateplugins.PluginPanelSpec{}, false
}

func (a *view) panelTabLabelFor(tab *state.PanelTab, m locales.Messages) string {
	if tab == nil {
		return ""
	}
	if isBuiltinPanelKind(tab.Kind) {
		return PanelTabLabelFor(tab, m)
	}
	if meta, ok := a.panelTabMeta(tab, m); ok && strings.TrimSpace(meta.Title) != "" {
		tab.Title = strings.TrimSpace(meta.Title)
		return tab.Title
	}
	if _, spec, ok := a.findPluginPanel(string(tab.Kind), m); ok && strings.TrimSpace(spec.Title) != "" {
		tab.Title = strings.TrimSpace(spec.Title)
		return tab.Title
	}
	return a.fallbackPluginPanelLabel(tab)
}

func (a *view) panelTabIcon(tab *state.PanelTab) *ui.SVG {
	if tab == nil {
		return icons.Puzzle
	}
	if isBuiltinPanelKind(tab.Kind) {
		return PanelTabIcon(tab)
	}
	if _, spec, ok := a.findPluginPanel(string(tab.Kind), locales.Messages{}); ok && spec.Icon != nil {
		tab.Icon = spec.Icon
		return spec.Icon
	}
	return a.fallbackPluginPanelIcon(tab)
}

func (a *view) panelTabTooltipFor(tab *state.PanelTab, m locales.Messages) string {
	if tab == nil {
		return ""
	}
	if isBuiltinPanelKind(tab.Kind) {
		return panelTabTooltip(tab, m)
	}
	if meta, ok := a.panelTabMeta(tab, m); ok {
		if tip := strings.TrimSpace(meta.Tooltip); tip != "" {
			return tip
		}
		if title := strings.TrimSpace(meta.Title); title != "" {
			return title
		}
	}
	if _, spec, ok := a.findPluginPanel(string(tab.Kind), m); ok {
		if desc := strings.TrimSpace(spec.Description); desc != "" {
			return desc
		}
		if title := strings.TrimSpace(spec.Title); title != "" {
			return title
		}
	}
	return a.fallbackPluginPanelLabel(tab)
}

func (a *view) launchPluginPanelKind(kind state.PanelTabKind) {
	m := locales.In(currentLocale())
	_, spec, ok := a.findPluginPanel(string(kind), m)
	if !ok {
		return
	}
	title := strings.TrimSpace(spec.Title)
	if title == "" {
		title = string(kind)
	}
	if !spec.Multiple {
		if existing := a.findPanelTabByKind(kind); existing != nil {
			a.dropActiveStartTab()
			a.panels.PanelOpen = true
			a.panels.ActivePanelTabID = existing.Id
			existing.Title = title
			if spec.Icon != nil {
				existing.Icon = spec.Icon
			}
			a.syncPanelPersistence()
			a.signals.Notify(kit.DomainPanel, kit.DomainLayout)
			return
		}
	}
	a.panels.NextPanelTabID++
	tab := &state.PanelTab{
		Id:    a.panels.NextPanelTabID,
		Kind:  kind,
		Title: title,
		Icon:  spec.Icon,
	}
	a.panels.PanelOpen = true
	a.insertPanelTab(tab)
	a.syncPanelPersistence()
	a.signals.Notify(kit.DomainPanel, kit.DomainLayout)
}

type liveSizePanelContributor interface {
	BuildPanelBodyWithSize(m locales.Messages, req stateplugins.PanelBodyReq, size ui.Reader[ui.Size])
}

func (a *view) buildPluginPanelTabContent(tab *state.PanelTab, bodyW func() float32) {
	sessionID, ownerSessionID, popout, windowID, newWebView := a.resolvePanelSessionContext(tab)
	cwd := a.sessionCWD(sessionID)

	host := ui.Column().Key(fmt.Sprintf("panel-plugin-host-%d", tab.Id)).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.MinWidth(0),
	)
	hostSize := host.Size()
	c := currentUIContext()
	fallbackSize := func() (float32, float32) {
		var winW, winH float32
		if c != nil {
			sz := c.Size().Get()
			winW, winH = sz.Width, sz.Height
		}
		var panelW, panelH float32
		if bodyW != nil && !popout {
			panelW = bodyW()
		}
		if panelW <= 0 {
			if popout {
				panelW = winW
			} else if a.panels.PanelLastBodyW > 0 {
				panelW = a.panels.PanelLastBodyW
			} else if a.panels.PanelHandle.Valid() && a.panels.PanelHandle.Bounds().W > 0 {
				panelW = max(float32(0), a.panels.PanelHandle.Bounds().W-1)
			} else {
				panelW = state.NormalizePanelWidth(a.prefs.PanelWidth)
			}
		}
		if popout {
			panelH = max(float32(0), winH-40)
		} else if a.panels.PanelHandle.Valid() && a.panels.PanelHandle.Bounds().H > kit.MainToolbarHeight {
			panelH = a.panels.PanelHandle.Bounds().H - kit.MainToolbarHeight
		} else if winH > kit.MainToolbarHeight+kit.CardInset*2 {
			panelH = winH - kit.MainToolbarHeight - kit.CardInset*2
		}
		return panelW, panelH
	}
	liveSize := ui.NewMemo(func() ui.Size {
		sz := hostSize.Get()
		fw, fh := fallbackSize()
		if sz.Width <= 0 {
			sz.Width = fw
		}
		if sz.Height <= 0 {
			sz.Height = fh
		}
		return sz
	})
	host.Children(func() {
		// 插件面板体接口接收 locales.Messages，语言作为 DynamicOn 键传入，避免构建体直接读语言。
		ui.DynamicOn(locales.ActiveLocale, func(locale string) {
			m := locales.In(locale)
			contrib, spec, ok := a.findPluginPanel(string(tab.Kind), m)
			initSize := liveSize.Peek()
			if !ok || contrib == nil {
				ui.Box().Key(fmt.Sprintf("panel-plugin-disabled-%d", tab.Id)).Style(
					s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
				)
				return
			}
			if strings.TrimSpace(tab.Title) == "" {
				if title := strings.TrimSpace(spec.Title); title != "" {
					tab.Title = title
				}
			}
			curWin := a.currentWindow()
			req := stateplugins.PanelBodyReq{
				TabID:          tab.Id,
				Kind:           string(tab.Kind),
				SessionID:      sessionID,
				OwnerSessionID: ownerSessionID,
				CWD:            cwd,
				PanelW:         initSize.Width,
				PanelH:         initSize.Height,
				Popout:         popout,
				Shown:          popout || a.panels.PanelOpen || (curWin != nil && curWin.RenderPane != nil),
				WindowID:       windowID,
				NewWebView:     newWebView,
			}
			if live, ok := contrib.(liveSizePanelContributor); ok {
				live.BuildPanelBodyWithSize(m, req, liveSize)
				return
			}
			contrib.BuildPanelBody(m, req)
		})
	})
}

// pruneDisabledPluginTabs 在插件热停用后平滑退场对应动态标签页与独立弹出窗，避免残余空标签、孤儿窗口或错误回落终端。
// notify=false 用于渲染构建路径中防御性清理，避免在 Retained 构建期写信号触发 OwnedWrites。
func (a *view) pruneDisabledPluginTabs(notify bool) bool {
	if a == nil || !a.bound {
		return false
	}
	a.pruneDisabledSessionPanelTabs()
	closedPopout := a.pruneDisabledPopoutPanelWindows()
	if len(a.panels.PanelTabs) == 0 {
		if closedPopout && notify {
			a.signals.Notify(kit.DomainPanel, kit.DomainLayout)
		}
		return closedPopout
	}
	var kept []*state.PanelTab
	removedActive := false
	removedAny := false
	for _, tab := range a.panels.PanelTabs {
		if tab == nil || isBuiltinPanelKind(tab.Kind) {
			kept = append(kept, tab)
			continue
		}
		if a.rt != nil && a.rt.Ext != nil && a.rt.Ext.Plugins != nil && a.rt.Ext.Plugins.PanelTabContributorFor(string(tab.Kind), locales.Messages{}) != nil {
			kept = append(kept, tab)
			continue
		}
		removedAny = true
		if tab.Id == a.panels.ActivePanelTabID {
			removedActive = true
		}
		tab.Handle = ui.Element{}
	}
	if !removedAny {
		if closedPopout && notify {
			a.signals.Notify(kit.DomainPanel, kit.DomainLayout)
		}
		return closedPopout
	}
	wasFocused := a.panelFocusWithin()
	a.panels.PanelTabs = kept
	if len(a.panels.PanelTabs) == 0 {
		a.panels.ActivePanelTabID = 0
		a.panels.PanelOpen = false
		a.panels.PanelHeader.Maximized = false
		a.syncPanelPersistence()
		if wasFocused && !a.settings.SettingsOpen && !a.mainWin.HasAnyPaneModelMenuOpen() && !a.mainWin.HasSessionDialog() && !a.hasProjectDialog() {
			a.focusActivePaneComposer()
		}
		if notify {
			a.signals.Notify(kit.DomainPanel, kit.DomainLayout, kit.DomainOverlays)
		}
		return true
	}
	if removedActive {
		a.panels.ActivePanelTabID = a.panels.PanelTabs[0].Id
	}
	a.syncPanelPersistence()
	if notify {
		a.signals.Notify(kit.DomainPanel, kit.DomainLayout, kit.DomainOverlays)
	}
	return true
}
