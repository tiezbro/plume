// settings_extensions.go 承载 Phase 6 设置子页（钩子、网页搜索、索引库与 LSP、长期记忆与插件详情/外部插件页）的宿主接线。
package dialog

import (
	"errors"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	hooksset "plume/internal/app/settings/dialog/hooks"
	memset "plume/internal/app/settings/dialog/memory"
	pluginsview "plume/internal/app/settings/dialog/plugins"
	searchset "plume/internal/app/settings/dialog/searchindex"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/table"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

var errPluginToggleUnavailable = errors.New("plugins: toggle unavailable")

func (a *view) pluginSlots() *PluginSlotsHost {
	if a == nil || a.host == nil {
		return nil
	}
	return a.host.Plugins
}

func (a *view) pluginCatalog(m locales.Messages) []stateplugins.PluginOverview {
	if p := a.pluginSlots(); p != nil && p.Catalog != nil {
		return p.Catalog(m)
	}
	return nil
}

func (a *view) hasPluginSettings(pluginID string) bool {
	if p := a.pluginSlots(); p != nil && p.HasSettings != nil && pluginID != "" {
		return p.HasSettings(pluginID)
	}
	return false
}

func (a *view) buildPluginSettingsBody(pluginID string, m locales.Messages) bool {
	p := a.pluginSlots()
	if p == nil || p.BuildSettings == nil || !a.hasPluginSettings(pluginID) {
		return false
	}
	p.BuildSettings(pluginID, m)
	return true
}

func (a *view) hooksState() *hooksset.State {
	return a.host.hooksState()
}

func (a *view) webSearchState() *searchset.WebSearchState {
	return a.host.webSearchState()
}

func (a *view) indexState() *searchset.IndexState {
	return a.host.indexState()
}

func (a *view) memorySettingsState() *memset.State {
	return a.host.memoryState()
}

func (a *view) deactivateExtSettings() {
	if a.host == nil {
		return
	}
	if a.host.hooks != nil {
		a.host.hooks.ResetOverlays()
	}
	if a.host.webSearch != nil {
		a.host.webSearch.ResetOverlays()
	}
	if a.host.index != nil {
		a.host.index.ResetOverlays()
	}
	if a.host.memory != nil {
		a.host.memory.ResetOverlays()
	}
}

func (a *view) hasExtSettingsChildOverlay() bool {
	switch a.app.Settings.SettingsSection {
	case state.SecDefaultModels:
		return a.host != nil && a.host.defaultModels != nil && a.host.defaultModels.HasChildOverlay()
	case state.SecHooks:
		return a.host != nil && a.host.hooks != nil && a.host.hooks.HasChildOverlay()
	case state.SecWebSearch:
		return a.host != nil && a.host.webSearch != nil && a.host.webSearch.HasChildOverlay()
	case state.SecIndex:
		return a.host != nil && a.host.index != nil && a.host.index.HasChildOverlay()
	case state.SecMemory:
		return a.host != nil && a.host.memory != nil && a.host.memory.HasChildOverlay()
	default:
		if pid, ok := pluginIDForSettingsSection(a.app.Settings.SettingsSection); ok {
			if p := a.pluginSlots(); p != nil && p.HasChildOverlay != nil && p.HasChildOverlay(pid) {
				return true
			}
		}
		return false
	}
}

func pluginIDForSettingsSection(sec state.SettingsSectionID) (string, bool) {
	switch sec {
	case state.SecAgents:
		return "plume.subagents", true
	case state.SecWorktree:
		return "plume.worktree", true
	case state.SecHosting:
		return "plume.pull-requests", true
	case state.SecBrowser:
		return "plume.browser", true
	case state.SecUsage:
		return "plume.usage", true
	case state.SecPlugins:
		return "", true
	default:
		if pid, ok := strings.CutPrefix(string(sec), externalSettingsSectionPrefix); ok && pid != "" {
			return pid, true
		}
		return "", false
	}
}

func (a *view) hooksSettingsHost() hooksset.Host {
	projects := make([]hooksset.ProjectChoice, 0, len(a.app.Projects))
	for _, pr := range a.app.Projects {
		projects = append(projects, hooksset.ProjectChoice{ID: pr.ID, Name: pr.Name, RootPath: pr.Path})
	}
	h := hooksset.Host{
		Projects: projects, Reduced: a.app.ReduceMotion(),
		OnChanged: func() {
			if a.host.RefreshPendingHooks != nil {
				a.host.RefreshPendingHooks(a.app.CurrentSessionCWD())
			}
			a.app.Signals.Notify(kit.DomainSettings)
		},
	}
	if a.app.RT != nil && a.app.RT.Ext != nil && a.app.RT.Ext.ExtBundle != nil {
		h.Store = a.app.RT.Ext.ExtBundle.HooksStore
	}
	return h
}

func (a *view) webSearchSettingsHost() searchset.WebSearchHost {
	h := searchset.WebSearchHost{
		Reduced: a.app.ReduceMotion(),
		OnOpenURL: func(rawURL string) {
			if err := mygo.Shell.OpenExternal(rawURL); err != nil {
				a.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
			}
		},
	}
	if a.app.RT != nil && a.app.RT.Ext != nil && a.app.RT.Ext.ExtBundle != nil {
		h.Store = a.app.RT.Ext.ExtBundle.WebSearchStore
	}
	return h
}

func (a *view) indexSettingsHost() searchset.IndexHost {
	projects := make([]searchset.ProjectChoice, 0, len(a.app.Projects))
	for _, pr := range a.app.Projects {
		projects = append(projects, searchset.ProjectChoice{ID: pr.ID, Name: pr.Name, RootPath: pr.Path})
	}
	h := searchset.IndexHost{
		WorkspaceRoot: a.app.CurrentSessionCWD(), Projects: projects, Reduced: a.app.ReduceMotion(),
		OnOpenFileAtLine: func(filePath string, line int) {
			a.app.CloseSettings()
			a.app.AgentRuntime.LeaveExtensions()
			a.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
			if a.host.OpenFilePreviewAtLine != nil {
				a.host.OpenFilePreviewAtLine(filePath, line)
				return
			}
			a.app.OpenLocalPath(filePath)
		},
		OnCopyTextWithToast: func(text, toastMsg string) {
			ui.Current().WriteClipboard(text)
			if toastMsg != "" {
				a.app.PushToast(ui.Toast{Title: toastMsg, Type: "success"})
			}
		},
	}
	if a.app.RT != nil {
		h.LifeCtx, h.Update = a.app.RT.LifeCtx, a.app.RT.DispatchFn()
		if b := a.app.RT.Ext.ExtBundle; b != nil {
			h.Indexer = b.Symbols
			if b.LSP != nil {
				h.ActiveLSPServers = b.LSP.ActiveServers
			}
		}
	}
	return h
}

func (a *view) memorySettingsHost() memset.Host {
	projects := make([]memset.ProjectChoice, 0, len(a.app.Projects))
	for _, pr := range a.app.Projects {
		projects = append(projects, memset.ProjectChoice{ID: pr.ID, Name: pr.Name, RootPath: pr.Path})
	}
	disabledReason := ""
	if a.host != nil && a.host.MemorySummarizeDisabledReason != nil {
		disabledReason = a.host.MemorySummarizeDisabledReason()
	} else if a.app.AgentRuntime.MemoryPreview.SummarizeCap.Tier != "" {
		disabledReason = a.app.AgentRuntime.MemoryPreview.SummarizeDisabledReason()
	}
	h := memset.Host{
		WorkspaceDir: a.app.CurrentSessionCWD(), Projects: projects, Reduced: a.app.ReduceMotion(),
		AutoSummarizeDisabledReason: disabledReason,
		OnOpenPath: func(path string) {
			a.app.OpenLocalPath(path)
		},
		OnChanged: func() {
			mst := a.memorySettingsState()
			a.app.SyncMemorySettingsSignal(mst.Settings.SummarizeModel, mst.Settings.ProjectEnabled && mst.Settings.AutoSummarizeEnabled)
			a.app.Signals.Notify(kit.DomainSettings)
		},
		RunAsync: func(work func() error, onDone func(error)) {
			if work == nil {
				return
			}
			// 无活跃 UI 调度器（如无头测试或 RT 未初始化）时同步内联；生产环境经 RT.Spawn 在后台执行磁盘清空并经 RT.Dispatch 回流主线程。
			if a.app.RT == nil || a.app.RT.DispatchFn() == nil {
				err := work()
				if onDone != nil {
					onDone(err)
				}
				return
			}
			rt := a.app.RT
			rt.Spawn(func() {
				err := work()
				if onDone != nil {
					rt.Dispatch(func() { onDone(err) })
				}
			})
		},
	}
	if a.app.RT != nil && a.app.RT.Ext != nil && a.app.RT.Ext.ExtBundle != nil {
		h.Store = a.app.RT.Ext.ExtBundle.Memory
	}
	return h
}

func (a *view) buildExtOrPluginSettingsSection(sec state.SettingsSectionID, m locales.Messages) {
	switch sec {
	case state.SecHooks:
		hooksset.BuildPage(a.hooksState(), a.hooksSettingsHost())
	case state.SecWebSearch:
		searchset.BuildWebSearchPage(a.webSearchState(), a.webSearchSettingsHost())
	case state.SecIndex:
		searchset.BuildIndexPage(a.indexState(), a.indexSettingsHost())
	case state.SecMemory:
		memset.BuildMemoryPage(a.memorySettingsState(), a.memorySettingsHost())
	case state.SecPlugins:
		a.buildPluginsSettingsPage(m)
	case state.SecAgents:
		a.buildPluginDrivenSettingsPage(m, "plume.subagents", m.SettingsNavAgents(), m.SettingsAgentsIntro(), m.SettingsAgentsPluginDisabled(), icons.Bot, true)
	case state.SecWorktree:
		a.buildPluginDrivenSettingsPage(m, "plume.worktree", m.SettingsNavWorktree(), m.SettingsWorktreeIntro(), m.SettingsPluginDisabledGeneric(), icons.GitFork, true)
	case state.SecHosting:
		a.buildPluginDrivenSettingsPage(m, "plume.pull-requests", m.SettingsNavHosting(), m.SettingsHostingIntro(), m.SettingsPluginDisabledGeneric(), icons.GitPullRequestArrow, true)
	case state.SecBrowser:
		a.buildPluginDrivenSettingsPage(m, "plume.browser", m.SettingsNavBrowser(), m.SettingsBrowserIntro(), m.SettingsPluginDisabledGeneric(), icons.Compass, true)
	case state.SecUsage:
		a.buildPluginDrivenSettingsPage(m, "plume.usage", m.SettingsNavUsage(), m.SettingsUsageIntro(), m.SettingsPluginDisabledGeneric(), icons.BarChart3, true)
	default:
		if pluginID, ok := strings.CutPrefix(string(sec), externalSettingsSectionPrefix); ok && pluginID != "" {
			title, intro, icon := pluginID, "", icons.Puzzle
			if entry, found := a.findExternalSettingsNavEntry(m, pluginID); found {
				title, intro = entry.Title, entry.Subtitle
				if entry.Icon != nil {
					icon = entry.Icon
				}
			}
			a.buildPluginDrivenSettingsPage(m, pluginID, title, intro, m.SettingsPluginDisabledGeneric(), icon, false)
		}
	}
}

func (a *view) buildExtSettingsOverlays() {
	c := ui.Current()
	ss := a.app.SettingsSignals()
	type overlayKey struct {
		open bool
		sec  state.SettingsSectionID
		loc  string
	}
	keyMemo := ui.NewMemo(func() overlayKey {
		return overlayKey{open: ss.Open.Get(), sec: ss.Section.Get(), loc: c.Locale()}
	})
	ui.DynamicOn(keyMemo.Get, func(k overlayKey) {
		if !k.open {
			return
		}
		switch k.sec {
		case state.SecDefaultModels:
			a.buildDefaultModelsSettingsOverlays()
		case state.SecHooks:
			hooksset.BuildOverlays(a.hooksState(), a.hooksSettingsHost())
		case state.SecWebSearch:
			searchset.BuildWebSearchOverlays(a.webSearchState(), a.webSearchSettingsHost())
		case state.SecIndex:
			searchset.BuildIndexOverlays(a.indexState(), a.indexSettingsHost())
		case state.SecMemory:
			memset.BuildMemoryOverlays(a.memorySettingsState(), a.memorySettingsHost())
		}
	})
}

func (a *view) pluginsState() *pluginsview.State {
	return a.host.pluginsState()
}

func (a *view) openPluginSettings(pluginID string) {
	kit.EnsureScroll(&a.app.Settings.SettingsScroll).ScrollTo(0, 0)
	a.app.AgentRuntime.SettingsPluginsActive = true
	st := a.pluginsState()
	st.ResetTransient()
	if id := strings.TrimSpace(pluginID); id != "" {
		st.OpenDetail(id)
	}
	st.Notify()
	a.app.OpenSettings(state.SecPlugins)
	a.app.NotifySettingsPluginDetail()
}

func (a *view) closePluginDetail() {
	a.pluginsState().CloseDetail()
	kit.EnsureScroll(&a.app.Settings.SettingsScroll).ScrollTo(0, 0)
	a.app.NotifySettingsPluginDetail()
	a.app.Signals.Notify(kit.DomainSettings)
}

func (a *view) deactivatePluginsSettings() {
	a.app.AgentRuntime.SettingsPluginsActive = false
	if a.host != nil && a.host.pluginsView != nil {
		a.host.pluginsView.ResetTransient()
	}
}

func (a *view) pluginsHost() pluginsview.Host {
	h := pluginsview.Host{
		Reduced: a.app.ReduceMotion(),
		Catalog: a.pluginCatalog,
		SetEnabled: func(pluginID string, enabled bool) error {
			p := a.pluginSlots()
			if p == nil || p.SetEnabled == nil {
				return errPluginToggleUnavailable
			}
			if err := p.SetEnabled(pluginID, enabled); err != nil {
				return err
			}
			if pluginID == "plume.side-chat" {
				modelID, _ := a.sideChatDefaultModelValue()
				a.app.SyncSideChatSettingsSignal(modelID, enabled)
			}
			a.app.Signals.Notify(kit.DomainSettings)
			return nil
		},
		CanRenderSettings: a.hasPluginSettings,
		BuildSettingsBody: a.buildPluginSettingsBody,
		OnOpenDetail: func(string) {
			kit.EnsureScroll(&a.app.Settings.SettingsScroll).ScrollTo(0, 0)
			a.app.NotifySettingsPluginDetail()
			a.app.Signals.Notify(kit.DomainSettings)
		},
		OnCloseDetail: a.closePluginDetail,
		MarketAutoUpdateEnabled: func() bool {
			return a.app.Prefs.MarketAutoUpdateEnabled()
		},
		OnToggleMarketAutoUpdate: func(enabled bool) {
			a.app.Prefs.MarketAutoUpdate = state.BoolPtr(enabled)
			a.app.SavePreferences()
			if a.app.RT != nil && a.app.RT.Ext != nil && a.app.RT.Ext.MarketAutoUpdater != nil {
				a.app.RT.Ext.MarketAutoUpdater.SetEnabled(enabled)
			}
			a.app.Signals.Notify(kit.DomainSettings)
		},
	}
	return h
}

func (a *view) buildPluginsSettingsPage(m locales.Messages) {
	st := a.pluginsState()
	if a.app.Settings.SettingsOpen && a.app.Settings.SettingsSection == state.SecPlugins && !a.app.AgentRuntime.SettingsPluginsActive {
		a.app.AgentRuntime.SettingsPluginsActive = true
		st.ResetTransient()
	}
	firstSync := true
	ui.Watch(func() uint64 { return a.app.Signals.Watch(kit.DomainPlugins) }, func(_, _ uint64) {
		if firstSync {
			firstSync = false
			return
		}
		st.Notify()
	})
	pluginsview.BuildPage(m, st, a.pluginsHost())
}

// isPluginEnabledForSettings 统一判定固定插件设置页的启用态：
// 优先经 Host.Plugins.IsEnabled 判定；未注入时回退扫描统一目录 Catalog(m)，仅 StatusEnabled 视为真实可渲染启用态。
func (a *view) isPluginEnabledForSettings(m locales.Messages, pluginID string) bool {
	if a == nil || pluginID == "" {
		return false
	}
	p := a.pluginSlots()
	if p == nil {
		return false
	}
	if p.IsEnabled != nil {
		return p.IsEnabled(pluginID)
	}
	for _, item := range a.pluginCatalog(m) {
		if item.ID == pluginID {
			// 因为契约目录仅在未停用且无缺失依赖/待授信等阻塞时将 Status 标为 StatusEnabled
			// （不可用状态下 DesiredEnabled 仍可能为 true），所以这里以 StatusEnabled 作为真实可渲染启用态。
			return item.Status == stateplugins.StatusEnabled
		}
	}
	return false
}

func (a *view) buildPluginDrivenSettingsPage(m locales.Messages, pluginID, title, intro, disabledMsg string, icon *ui.SVG, requireEnabled bool) {
	r := theme.Reader()
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	ui.Column().Key("plugin-settings-page-"+pluginID).Style(s.Width(s.Fill), s.Gap(22)).Children(func() {
		kit.SettingsPageHeader(table.PageHeaderSpec{
			Key:      "plugin-settings-header-" + pluginID,
			Icon:     icon,
			Title:    func() string { return title },
			Subtitle: func() string { return intro },
		})
		if (!requireEnabled || a.isPluginEnabledForSettings(m, pluginID)) && a.buildPluginSettingsBody(pluginID, m) {
			return
		}
		ui.Row().Key("plugin-settings-disabled-"+pluginID).Style(
			s.Width(s.Fill), s.Padding(theme.Space16), s.Gap(theme.Space12), s.BorderWidth(1), s.Align(s.Center),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
			}),
		).Children(func() {
			ui.Icon(icon).Style(s.Width(18), s.Height(18), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })), s.NoShrink(true))
			ui.Text(disabledMsg).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(inkMuted), s.Grow(1), s.MinWidth(0))
			action.Button(action.ButtonSpec{
				Key:   "plugin-open-plugins-" + pluginID,
				Label: func() string { return m.SettingsAgentsOpenPlugins() },
				Tone:  action.ToneOutline,
				Size:  action.SizeSM,
				OnClick: func() {
					a.switchSettingsSection(state.SecPlugins)
				},
			})
		})
	})
}
