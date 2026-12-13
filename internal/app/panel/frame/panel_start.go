// panel_start.go 将右侧面板框架状态与宿主回调装配进 startpane 子包，驱动居中开始页及其浮层渲染。
package frame

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/panel/frame/startpane"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
)

// isCoreFlatPanelKind 判定平铺在开始页顶部的核心快捷面板，其余第三方/扩展面板自动收纳进「插件 >」子菜单。
func isCoreFlatPanelKind(kind state.PanelTabKind) bool {
	switch kind {
	case state.PanelGit, state.PanelFiles, state.PanelTerminal, state.PanelTasks, state.PanelTrace,
		state.PanelTabKind("browser"), state.PanelTabKind("side-chat"),
		state.PanelTabKind("subagents"), state.PanelTabKind("preview"):
		return true
	default:
		return false
	}
}

func (a *view) buildPanelStartPane(tab *state.PanelTab) {
	a.buildPanelStartPaneScoped(tab, a.currentPanelSessionID(), "", nil)
}

func (a *view) buildPanelStartPaneScoped(
	tab *state.PanelTab,
	sid, keyPrefix string,
	onLaunch func(state.PanelTabKind),
) {
	a.panels.StartPane.SyncSession(sid)
	// 不把整个开始页套进语言 DynamicOn，保证顶部搜索框在语言切换时零重建、不丢焦点与搜索词；
	// 快捷入口与动态分区通过 DataForLocale 按当前窗口语言实时求值。
	baseData, host := a.prepareStartPaneView(tab, sid, keyPrefix, onLaunch, locales.In(""))
	baseData.DataForLocale = func(locale string) startpane.ViewData {
		d, _ := a.prepareStartPaneView(tab, sid, keyPrefix, onLaunch, locales.In(locale))
		return d
	}
	startpane.Build(&a.panels.StartPane, baseData, host)
}

type startOverlayKey struct {
	open           bool
	customizeBtnID uint64
	pluginsBtnID   uint64
	locale         string
}

func (a *view) buildStartPaneOverlays() {
	ui.DynamicOn(func() startOverlayKey {
		_ = a.signals.Watch(kit.DomainOverlays)
		if !a.panels.StartPane.HasOpenMenu() || !a.panels.PanelOpen {
			return startOverlayKey{}
		}
		if tab := a.activePanelTab(); tab != nil && tab.Kind != state.PanelStart {
			return startOverlayKey{}
		}
		var custID, plugID uint64
		if a.panels.StartPane.CustomizeBtnHandle.Valid() {
			custID = a.panels.StartPane.CustomizeBtnHandle.ID()
		}
		if a.panels.StartPane.PluginsBtnHandle.Valid() {
			plugID = a.panels.StartPane.PluginsBtnHandle.ID()
		}
		return startOverlayKey{
			open:           true,
			customizeBtnID: custID,
			pluginsBtnID:   plugID,
			locale:         locales.ActiveLocale(),
		}
	}, func(k startOverlayKey) {
		if !k.open {
			return
		}
		tab := a.activePanelTab()
		sid := a.currentPanelSessionID()
		data, host := a.prepareStartPaneView(tab, sid, "", nil, locales.In(k.locale))
		startpane.BuildOverlays(&a.panels.StartPane, data, host)
	})
}

func (a *view) prepareStartPaneView(
	tab *state.PanelTab,
	sid, keyPrefix string,
	onLaunch func(state.PanelTabKind),
	m locales.Messages,
) (startpane.ViewData, startpane.Host) {
	cwd := strings.TrimSpace(a.sessionCWD(sid))
	var pluginSnap state.StartPanePluginSnapshot
	if a.host.CollectStartPanePlugins != nil {
		pluginSnap = a.host.CollectStartPanePlugins(sid, cwd, m)
	}

	entries := a.availablePanelCatalog(sid, m)
	quick := make([]startpane.QuickEntry, 0, len(entries))
	plugins := make([]startpane.PluginMenuItem, 0, len(pluginSnap.RailPages)+2)
	for _, raw := range entries {
		entry := raw
		run := func() {
			if onLaunch != nil {
				onLaunch(entry.kind)
				return
			}
			a.launchPanelKind(entry.kind)
		}
		if isCoreFlatPanelKind(entry.kind) {
			quick = append(quick, startpane.QuickEntry{
				Key:          string(entry.kind),
				Title:        entry.title,
				Description:  entry.description,
				Icon:         entry.icon,
				ShortcutHint: entry.shortcutHint,
				OnClick:      run,
			})
		} else {
			plugins = append(plugins, startpane.PluginMenuItem{
				Key:          string(entry.kind),
				Title:        entry.title,
				Description:  entry.description,
				Icon:         entry.icon,
				ShortcutHint: entry.shortcutHint,
				Group:        "panel",
				OnClick:      run,
			})
		}
	}
	for _, rawPage := range pluginSnap.RailPages {
		pg := rawPage
		plugins = append(plugins, startpane.PluginMenuItem{
			Key:   "page-" + pg.ID,
			Title: pg.Title,
			Icon:  pg.Icon,
			Group: "page",
			OnClick: func() {
				if a.host.OpenRailPage != nil {
					a.host.OpenRailPage(pg.ID)
				}
			},
		})
	}

	scrollKey := keyPrefix + "panel-start-scroll"
	var startScroll *ui.ScrollState
	if tab != nil {
		scrollKey = fmt.Sprintf("%spanel-start-scroll-%d", keyPrefix, tab.Id)
		startScroll = kit.EnsureScroll(&tab.StartScroll)
	}
	openFile := func(path string) {
		if a.host.OpenFilePreview != nil {
			a.host.OpenFilePreview(path)
			return
		}
		a.openFilePreview(path)
	}
	openPlan := func(targetSID, reqID, title, filePath, md string) {
		if a.host.OpenPlanPanel != nil {
			a.host.OpenPlanPanel(targetSID, reqID, title, filePath, md)
			return
		}
		a.openPlanPanel(targetSID, reqID, title, filePath, md)
	}
	var harvestCache *startpane.HarvestCache
	if a.host != nil {
		harvestCache = &a.host.startHarvest
	}
	launchKind := func(kind state.PanelTabKind) {
		if onLaunch != nil {
			onLaunch(kind)
			return
		}
		a.launchPanelKind(kind)
	}
	openPluginSlot := func(pluginID, slotID string) {
		pid := strings.TrimSpace(pluginID)
		slot := strings.TrimSpace(slotID)
		if slot == "" {
			return
		}
		if a.host.OpenPluginSlot != nil {
			a.host.OpenPluginSlot(pid, slot)
			return
		}
		extKey := slot
		if pid != "" && !strings.HasPrefix(slot, "ext:") {
			extKey = "ext:" + pid + ":" + slot
		}
		if a.rt != nil && a.rt.Ext != nil && a.rt.Ext.Plugins != nil {
			reg := a.rt.Ext.Plugins
			if reg.PanelTabContributorFor(extKey, m) != nil {
				launchKind(state.PanelTabKind(extKey))
				return
			}
			if reg.PanelTabContributorFor(slot, m) != nil {
				launchKind(state.PanelTabKind(slot))
				return
			}
			if a.host.OpenRailPage != nil {
				if reg.RailPageContributorFor(extKey, m) != nil {
					a.host.OpenRailPage(extKey)
					return
				}
				if reg.RailPageContributorFor(slot, m) != nil {
					a.host.OpenRailPage(slot)
					return
				}
			}
		}
		launchKind(state.PanelTabKind(extKey))
	}
	sections := a.collectStartSections(harvestCache, sid, cwd, pluginSnap, startpane.CollectCallbacks{
		LaunchKind:          launchKind,
		OpenTasksPanel:      a.openTasksPanel,
		OpenGitPanel:        func() { a.openGitPanel() },
		OpenFilePreview:     openFile,
		OpenPlanPanel:       openPlan,
		OpenImagesLightbox:  a.host.OpenImagesLightbox,
		OpenURL:             a.host.OpenURL,
		OpenBrowserOmnibox:  a.host.OpenBrowserOmnibox,
		OpenPullRequest:     a.host.OpenPullRequest,
		OpenSubagentTask:    a.host.OpenSubagentTask,
		OpenSideChatSession: a.host.OpenSideChatSession,
		OpenPreviewArtifact: a.host.OpenPreviewArtifact,
		OpenSession:         a.host.OpenSession,
		OpenPluginSlot:      openPluginSlot,
		CanOpenGitPanel:     cwd != "" && !a.isChatWorkspaceWithoutGit(cwd),
	})

	data := startpane.ViewData{
		KeyPrefix:   keyPrefix,
		ScrollKey:   scrollKey,
		Scroll:      startScroll,
		Quick:       quick,
		PluginItems: plugins,
		Sections:    sections,
		Reduced:     a.reduceMotion(),
	}
	host := startpane.Host{
		Revision: a.signals.Signal(kit.DomainPanel),
		OnNotify: func() {
			a.signals.Notify(kit.DomainPanel)
			// 延后到同帧 Post 通知浮层域，确保 startpane 内按钮因 active 态重建写回新 Ref 后再挂载 Popover 锚点。
			if c := currentUIContext(); c != nil {
				c.Post(func() { a.signals.Notify(kit.DomainOverlays) })
			} else {
				a.signals.Notify(kit.DomainOverlays)
			}
		},
		IsSectionHidden: func(id startpane.SectionID) bool {
			return a.prefs.StartPanePrefs().IsSectionHidden(string(id))
		},
		ToggleSectionHidden: func(id startpane.SectionID) {
			next := a.prefs.StartPanePrefs().ToggleSectionHidden(string(id))
			a.prefs.StartPane = &next
			a.savePreferences()
			a.signals.Notify(kit.DomainPanel)
		},
		ShowAllSections: func() {
			next := a.prefs.StartPanePrefs().ShowAllSections()
			a.prefs.StartPane = &next
			a.savePreferences()
			a.signals.Notify(kit.DomainPanel)
		},
		HiddenCount: func() int {
			return a.prefs.StartPanePrefs().HiddenCount()
		},
		OpenBrowserOmnibox: func(raw string) {
			if a.host.OpenBrowserOmnibox != nil {
				a.host.OpenBrowserOmnibox(sid, cwd, raw)
				return
			}
			a.launchPanelKind(state.PanelTabKind("browser"))
		},
		OpenPluginMarket: a.host.OpenPluginMarket,
	}
	return data, host
}
