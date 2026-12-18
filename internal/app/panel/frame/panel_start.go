// panel_start.go 将右侧面板框架状态与宿主回调装配进 startpane 子包，驱动居中开始页及其浮层渲染。
package frame

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/panel/frame/startpane"
	"plume/internal/app/panel/git"
	"plume/internal/app/panel/plan"
	"plume/internal/app/panel/preview"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	stateprefs "plume/internal/app/state/prefs"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/infra/locales"
)

// isCoreFlatPanelKind 判定平铺在开始页顶部的核心快捷面板，其余第三方/扩展面板自动收纳进「插件 >」子菜单。
func isCoreFlatPanelKind(kind state.PanelTabKind) bool {
	switch kind {
	case state.PanelGit, state.PanelFiles, state.PanelTerminal, state.PanelTasks, state.PanelTrace,
		state.PanelTabKind("browser"), state.PanelTabKind("side-chat"),
		state.PanelTabKind("subagents"), state.PanelTabKind("preview"),
		state.PanelTabKind(stateprefs.CanonicalPanelKindSideChat),
		state.PanelTabKind(stateprefs.CanonicalPanelKindSubagents),
		state.PanelTabKind("ext:plume.browser:browser-panel"),
		state.PanelTabKind("ext:plume.preview:preview-panel"):
		return true
	default:
		return false
	}
}

func (c *Controller) buildPanelStartPane(ref statewf.PanelTabRef) {
	c.buildPanelStartPaneScoped(ref, c.currentPanelSessionID(), "", nil)
}

func (c *Controller) buildPanelStartPaneScoped(
	ref statewf.PanelTabRef,
	sid, keyPrefix string,
	onLaunch func(state.PanelTabKind),
) {
	c.startPane.SyncSession(sid)
	// 不把整个开始页套进语言 DynamicOn，保证顶部搜索框在语言切换时零重建、不丢焦点与搜索词；
	// 快捷入口与动态分区通过 DataForLocale 按当前窗口语言实时求值。
	baseData, host := c.prepareStartPaneView(ref, sid, keyPrefix, onLaunch, locales.In(""))
	baseData.DataForLocale = func(locale string) startpane.ViewData {
		d, _ := c.prepareStartPaneView(ref, sid, keyPrefix, onLaunch, locales.In(locale))
		return d
	}
	startpane.Build(&c.startPane, baseData, host)
}

type startOverlayKey struct {
	open           bool
	customizeBtnID uint64
	pluginsBtnID   uint64
	locale         string
}

func (c *Controller) buildStartPaneOverlays() {
	ui.DynamicOn(func() startOverlayKey {
		_ = c.app.Signals.Watch(kit.DomainOverlays)
		if !c.startPane.HasOpenMenu() || !c.IsPanelOpen() {
			return startOverlayKey{}
		}
		if tab, ok := c.ActiveTab(); ok && tab.Kind != string(state.PanelStart) {
			return startOverlayKey{}
		}
		var custID, plugID uint64
		if c.startPane.CustomizeBtnHandle.Valid() {
			custID = c.startPane.CustomizeBtnHandle.ID()
		}
		if c.startPane.PluginsBtnHandle.Valid() {
			plugID = c.startPane.PluginsBtnHandle.ID()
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
		tab, _ := c.ActiveTab()
		sid := c.currentPanelSessionID()
		data, host := c.prepareStartPaneView(tab, sid, "", nil, locales.In(k.locale))
		startpane.BuildOverlays(&c.startPane, data, host)
	})
}

func (c *Controller) prepareStartPaneView(
	ref statewf.PanelTabRef,
	sid, keyPrefix string,
	onLaunch func(state.PanelTabKind),
	m locales.Messages,
) (startpane.ViewData, startpane.Host) {
	cwd := strings.TrimSpace(c.app.SessionCWD(sid))
	var pluginSnap state.StartPanePluginSnapshot
	if c.host != nil && c.host.CollectStartPanePlugins != nil {
		pluginSnap = c.host.CollectStartPanePlugins(sid, cwd, m)
	}

	entries := c.availablePanelCatalog(sid, m)
	quick := make([]startpane.QuickEntry, 0, len(entries))
	plugins := make([]startpane.PluginMenuItem, 0, len(pluginSnap.RailPages)+2)
	for _, raw := range entries {
		entry := raw
		run := func() {
			if onLaunch != nil {
				onLaunch(entry.kind)
				return
			}
			c.launchPanelKind(entry.kind)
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
				if c.host != nil && c.host.OpenRailPage != nil {
					c.host.OpenRailPage(pg.ID)
				}
			},
		})
	}

	scrollKey := keyPrefix + "panel-start-scroll"
	var startScroll *ui.ScrollState
	if ref.ID > 0 {
		scrollKey = fmt.Sprintf("%spanel-start-scroll-%d", keyPrefix, ref.ID)
		startScroll = c.tabStartScroll(ref.ID)
	}
	openFile := func(path string) {
		if c.host != nil && c.host.OpenFilePreview != nil {
			c.host.OpenFilePreview(path)
			return
		}
		preview.OpenFilePreview(c.app, c.host.Preview, path)
	}
	openPlan := func(targetSID, reqID, title, filePath, md string) {
		if c.host != nil && c.host.OpenPlanPanel != nil {
			c.host.OpenPlanPanel(targetSID, reqID, title, filePath, md)
			return
		}
		plan.OpenPlanPanel(c.app, c.host.Plan, targetSID, reqID, title, filePath, md)
	}
	launchKind := func(kind state.PanelTabKind) {
		if onLaunch != nil {
			onLaunch(kind)
			return
		}
		c.launchPanelKind(kind)
	}
	openPluginSlot := func(pluginID, slotID string) {
		pid := strings.TrimSpace(pluginID)
		slot := strings.TrimSpace(slotID)
		if slot == "" {
			return
		}
		if c.host != nil && c.host.OpenPluginSlot != nil {
			c.host.OpenPluginSlot(pid, slot)
			return
		}
		extKey := slot
		if pid != "" && !strings.HasPrefix(slot, externalPluginPanelPrefix) {
			extKey = externalPluginPanelPrefix + pid + ":" + slot
		}
		if c.hasPluginPanelKind(extKey) {
			launchKind(state.PanelTabKind(extKey))
			return
		}
		if c.hasPluginPanelKind(slot) {
			launchKind(state.PanelTabKind(slot))
			return
		}
		if c.host != nil && c.host.OpenRailPage != nil && c.host.HasRailPage != nil {
			if c.host.HasRailPage(extKey) {
				c.host.OpenRailPage(extKey)
				return
			}
			if c.host.HasRailPage(slot) {
				c.host.OpenRailPage(slot)
				return
			}
		}
		launchKind(state.PanelTabKind(extKey))
	}

	sections := startpane.CollectAllSections(c.app, &c.startPane, &c.startHarvest, sid, cwd, pluginSnap, startpane.CollectCallbacks{
		LaunchKind:          launchKind,
		OpenTasksPanel:      c.openTasksPanel,
		OpenGitPanel:        func() { git.OpenGitPanel(c.app, c.host.Git) },
		OpenFilePreview:     openFile,
		OpenPlanPanel:       openPlan,
		OpenImagesLightbox:  c.host.OpenImagesLightbox,
		OpenURL:             c.host.OpenURL,
		OpenBrowserOmnibox:  c.host.OpenBrowserOmnibox,
		OpenPullRequest:     c.host.OpenPullRequest,
		OpenSubagentTask:    c.host.OpenSubagentTask,
		OpenSideChatSession: c.host.OpenSideChatSession,
		OpenPreviewArtifact: c.host.OpenPreviewArtifact,
		OpenSession:         c.host.OpenSession,
		OpenPluginSlot:      openPluginSlot,
		CanOpenGitPanel:     cwd != "" && !c.isChatWorkspaceWithoutGit(cwd),
	})

	data := startpane.ViewData{
		KeyPrefix:   keyPrefix,
		ScrollKey:   scrollKey,
		Scroll:      startScroll,
		Quick:       quick,
		PluginItems: plugins,
		Sections:    sections,
		Reduced:     c.app.ReduceMotion(),
	}
	host := startpane.Host{
		Revision: c.app.Signals.Signal(kit.DomainPanel),
		OnNotify: func() {
			c.app.Signals.Notify(kit.DomainPanel)
			// 延后到同帧 Post 通知浮层域，确保 startpane 内按钮因 active 态重建写回新 Ref 后再挂载 Popover 锚点。
			if uiCtx := currentUIContext(); uiCtx != nil {
				uiCtx.Post(func() { c.app.Signals.Notify(kit.DomainOverlays) })
			} else {
				c.app.Signals.Notify(kit.DomainOverlays)
			}
		},
		IsSectionHidden: func(id startpane.SectionID) bool {
			return c.app.Prefs.StartPanePrefs().IsSectionHidden(string(id))
		},
		ToggleSectionHidden: func(id startpane.SectionID) {
			next := c.app.Prefs.StartPanePrefs().ToggleSectionHidden(string(id))
			c.app.Prefs.StartPane = &next
			c.app.SavePreferences()
			c.app.Signals.Notify(kit.DomainPanel)
		},
		ShowAllSections: func() {
			next := c.app.Prefs.StartPanePrefs().ShowAllSections()
			c.app.Prefs.StartPane = &next
			c.app.SavePreferences()
			c.app.Signals.Notify(kit.DomainPanel)
		},
		HiddenCount: func() int {
			return c.app.Prefs.StartPanePrefs().HiddenCount()
		},
		OpenBrowserOmnibox: func(raw string) {
			if c.host != nil && c.host.OpenBrowserOmnibox != nil {
				c.host.OpenBrowserOmnibox(sid, cwd, raw)
				return
			}
			c.launchPanelKind(state.PanelTabKind("browser"))
		},
		OpenPluginMarket: c.host.OpenPluginMarket,
	}
	return data, host
}
