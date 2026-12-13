// settings_extensions.go 承载 Phase 6 设置子页（钩子、网页搜索、索引库与 LSP、长期记忆与插件详情/外部插件页）的宿主接线。
package dialog

import (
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
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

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
	switch a.settings.SettingsSection {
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
		return isPluginSettingsSection(a.settings.SettingsSection) && a.hasPluginSettingsChildOverlay()
	}
}

func (a *view) hooksSettingsHost() hooksset.Host {
	projects := make([]hooksset.ProjectChoice, 0, len(a.projects()))
	for _, pr := range a.projects() {
		projects = append(projects, hooksset.ProjectChoice{ID: pr.ID, Name: pr.Name, RootPath: pr.Path})
	}
	h := hooksset.Host{
		Projects: projects, Reduced: a.reduceMotion(),
		OnViewRecords: func() {
			if a.host.OpenHookRunsModal != nil {
				// 设置页为全局运行记录入口，传空 sessionID 展示全部会话记录。
				a.host.OpenHookRunsModal("")
			}
		},
		OnChanged: func() {
			if a.host.RefreshPendingHooks != nil {
				a.host.RefreshPendingHooks(a.currentSessionCWD())
			}
			a.signals.Notify(kit.DomainSettings)
		},
	}
	if a.rt != nil && a.rt.Ext != nil && a.rt.Ext.ExtBundle != nil {
		b := a.rt.Ext.ExtBundle
		h.Store = b.HooksStore
		if b.Hooks != nil && b.Hooks.Records() != nil {
			h.RecentRecordsCount = len(b.Hooks.Records().RecentAll())
		}
	}
	return h
}

func (a *view) webSearchSettingsHost() searchset.WebSearchHost {
	h := searchset.WebSearchHost{
		Reduced: a.reduceMotion(),
		OnOpenURL: func(rawURL string) {
			if err := mygo.Shell.OpenExternal(rawURL); err != nil {
				a.pushToast(ui.Toast{Title: err.Error(), Type: "error"})
			}
		},
	}
	if a.rt != nil && a.rt.Ext != nil && a.rt.Ext.ExtBundle != nil {
		h.Store = a.rt.Ext.ExtBundle.WebSearchStore
	}
	return h
}

func (a *view) indexSettingsHost() searchset.IndexHost {
	projects := make([]searchset.ProjectChoice, 0, len(a.projects()))
	for _, pr := range a.projects() {
		projects = append(projects, searchset.ProjectChoice{ID: pr.ID, Name: pr.Name, RootPath: pr.Path})
	}
	h := searchset.IndexHost{
		WorkspaceRoot: a.currentSessionCWD(), Projects: projects, Reduced: a.reduceMotion(),
		OnOpenFileAtLine: func(filePath string, line int) {
			a.closeSettings()
			a.agentRuntime.LeaveExtensions()
			a.signals.Notify(kit.DomainSettings, kit.DomainOverlays)
			if a.host.OpenFilePreviewAtLine != nil {
				a.host.OpenFilePreviewAtLine(filePath, line)
				return
			}
			a.openLocalPath(filePath)
		},
		OnCopyText: func(text, toastMsg string) {
			ui.Current().WriteClipboard(text)
			if toastMsg != "" {
				a.pushToast(ui.Toast{Title: toastMsg, Type: "success"})
			}
		},
	}
	if a.rt != nil {
		h.LifeCtx, h.Update = a.rt.LifeCtx, a.rt.DispatchFn()
		if b := a.rt.Ext.ExtBundle; b != nil {
			h.Indexer = b.Symbols
			if b.LSP != nil {
				h.ActiveLSPServers = b.LSP.ActiveServers
			}
		}
	}
	return h
}

func (a *view) memorySettingsHost() memset.Host {
	projects := make([]memset.ProjectChoice, 0, len(a.projects()))
	for _, pr := range a.projects() {
		projects = append(projects, memset.ProjectChoice{ID: pr.ID, Name: pr.Name, RootPath: pr.Path})
	}
	disabledReason := ""
	if a.host != nil && a.host.MemorySummarizeDisabledReason != nil {
		disabledReason = a.host.MemorySummarizeDisabledReason()
	} else if a.agentRuntime.MemoryPreview.SummarizeCap.Tier != "" {
		disabledReason = a.agentRuntime.MemoryPreview.SummarizeDisabledReason()
	}
	h := memset.Host{
		WorkspaceDir: a.currentSessionCWD(), Projects: projects, Reduced: a.reduceMotion(),
		AutoSummarizeDisabledReason: disabledReason,
		OnOpenPath: func(path string) {
			a.openLocalPath(path)
		},
		OnChanged: func() {
			mst := a.memorySettingsState()
			a.syncMemorySettingsSignal(mst.Settings.SummarizeModel, mst.Settings.ProjectEnabled && mst.Settings.AutoSummarizeEnabled)
			a.signals.Notify(kit.DomainSettings)
		},
		RunAsync: func(work func() error, onDone func(error)) {
			if work == nil {
				return
			}
			// 无活跃 UI 调度器（如无头测试或 RT 未初始化）时同步内联；生产环境经 RT.Spawn 在后台执行磁盘清空并经 RT.Dispatch 回流主线程。
			if a.rt == nil || a.rt.DispatchFn() == nil {
				err := work()
				if onDone != nil {
					onDone(err)
				}
				return
			}
			rt := a.rt
			rt.Spawn(func() {
				err := work()
				if onDone != nil {
					rt.Dispatch(func() { onDone(err) })
				}
			})
		},
	}
	if a.rt != nil && a.rt.Ext != nil && a.rt.Ext.ExtBundle != nil {
		h.Store = a.rt.Ext.ExtBundle.Memory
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
	ss := a.settingsSignals()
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
		default:
			if isPluginSettingsSection(k.sec) && a.rt != nil && a.rt.Ext != nil && a.rt.Ext.Plugins != nil {
				m := locales.In(k.loc)
				ui.DynamicOn(func() uint64 {
					_ = a.signals.Watch(kit.DomainSettings)
					_ = a.signals.Watch(kit.DomainOverlays)
					_ = a.signals.Watch(kit.DomainPlugins)
					var activeSig uint64
					for idx, soc := range a.rt.Ext.Plugins.AllSettingsOverlayContributors() {
						if soc.HasSettingsOverlay() {
							activeSig = kit.FnvMixUint64(activeSig, uint64(idx+1))
						}
					}
					return activeSig
				}, func(activeSig uint64) {
					if activeSig == 0 {
						return
					}
					for _, soc := range a.rt.Ext.Plugins.AllSettingsOverlayContributors() {
						if soc.HasSettingsOverlay() {
							soc.BuildSettingsOverlays(m)
						}
					}
				})
			}
		}
	})
}

func (a *view) pluginsState() *pluginsview.State {
	return a.host.pluginsState()
}

func (a *view) openPluginSettings(pluginID string) {
	kit.EnsureScroll(&a.settings.SettingsScroll).ScrollTo(0, 0)
	a.agentRuntime.SettingsPluginsActive = true
	st := a.pluginsState()
	st.ResetTransient()
	a.resetPluginSettingsOverlays()
	if id := strings.TrimSpace(pluginID); id != "" {
		st.OpenDetail(id)
	}
	st.Notify()
	a.openSettings(state.SecPlugins)
	a.notifySettingsPluginDetail()
}

func (a *view) closePluginDetail() {
	a.pluginsState().CloseDetail()
	kit.EnsureScroll(&a.settings.SettingsScroll).ScrollTo(0, 0)
	a.resetPluginSettingsOverlays()
	a.notifySettingsPluginDetail()
	a.signals.Notify(kit.DomainSettings)
}

func (a *view) deactivatePluginsSettings() {
	wasActive := a.agentRuntime.SettingsPluginsActive
	a.agentRuntime.SettingsPluginsActive = false
	if a.host != nil && a.host.plugins != nil {
		a.host.plugins.ResetTransient()
	}
	if !wasActive && !a.hasPluginSettingsChildOverlay() {
		return
	}
	if c := ui.Current(); c != nil {
		c.Post(a.resetPluginSettingsOverlays)
		return
	}
	a.resetPluginSettingsOverlays()
}

func (a *view) pluginsHost() pluginsview.Host {
	return pluginsview.Host{
		Reduced: a.reduceMotion(),
		Catalog: func(m locales.Messages) []stateplugins.PluginOverview {
			if a.rt == nil || a.rt.Ext == nil || a.rt.Ext.Plugins == nil {
				return nil
			}
			return a.rt.Ext.Plugins.Catalog(m)
		},
		SetEnabled: func(pluginID string, enabled bool) error {
			if a.agentRuntime.PluginToggleFn != nil {
				return a.agentRuntime.PluginToggleFn(pluginID, enabled)
			}
			if a.rt == nil || a.rt.Ext == nil || a.rt.Ext.Plugins == nil {
				return stateplugins.ErrPluginNotFound
			}
			if err := a.rt.Ext.Plugins.SetEnabled(pluginID, enabled, nil); err != nil {
				return err
			}
			a.prefs.SetPluginEnabled(pluginID, enabled)
			a.savePreferences()
			if pluginID == "plume.side-chat" {
				modelID, _ := a.sideChatDefaultModelValue()
				a.syncSideChatSettingsSignal(modelID, enabled)
			}
			a.signals.Notify(kit.DomainSettings)
			return nil
		},
		BuildSettingsBody: func(pluginID string, m locales.Messages) bool {
			if a.rt == nil || a.rt.Ext == nil || a.rt.Ext.Plugins == nil {
				return false
			}
			if sc := a.rt.Ext.Plugins.SettingsContributorFor(pluginID); sc != nil {
				sc.BuildSettingsBody(m)
				return true
			}
			return false
		},
		OnOpenDetail: func(string) {
			kit.EnsureScroll(&a.settings.SettingsScroll).ScrollTo(0, 0)
			a.resetPluginSettingsOverlays()
			a.notifySettingsPluginDetail()
			a.signals.Notify(kit.DomainSettings)
		},
		OnCloseDetail: a.closePluginDetail,
		MarketAutoUpdateEnabled: func() bool {
			return a.prefs.MarketAutoUpdateEnabled()
		},
		OnToggleMarketAutoUpdate: func(enabled bool) {
			a.prefs.MarketAutoUpdate = state.BoolPtr(enabled)
			a.savePreferences()
			if a.rt != nil && a.rt.Ext != nil && a.rt.Ext.MarketAutoUpdater != nil {
				a.rt.Ext.MarketAutoUpdater.SetEnabled(enabled)
			}
			a.signals.Notify(kit.DomainSettings)
		},
	}
}

func (a *view) buildPluginsSettingsPage(m locales.Messages) {
	st := a.pluginsState()
	if a.settings.SettingsOpen && a.settings.SettingsSection == state.SecPlugins && !a.agentRuntime.SettingsPluginsActive {
		a.agentRuntime.SettingsPluginsActive = true
		st.ResetTransient()
	}
	firstSync := true
	ui.Watch(func() uint64 { return a.signals.Watch(kit.DomainPlugins) }, func(_, _ uint64) {
		if firstSync {
			firstSync = false
			return
		}
		st.Notify()
	})
	pluginsview.BuildPage(m, st, a.pluginsHost())
}

// isPluginEnabledForSettings 统一判定固定插件设置页的启用态：
// 先查旧内置注册表 IsEnabled，未命中时再查合并目录 Catalog(m)，以兼容已迁入契约运行时的内置与外部插件。
func (a *view) isPluginEnabledForSettings(m locales.Messages, pluginID string) bool {
	if a == nil || a.rt == nil || a.rt.Ext == nil || a.rt.Ext.Plugins == nil || pluginID == "" {
		return false
	}
	if a.rt.Ext.Plugins.IsEnabled(pluginID) {
		return true
	}
	for _, item := range a.rt.Ext.Plugins.Catalog(m) {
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
	ui.Column().Key("plugin-settings-page-"+pluginID).Style(s.Width(s.Fill), s.Gap(theme.Space24)).Children(func() {
		ui.Column().Key("plugin-settings-header-"+pluginID).Style(s.Width(s.Fill), s.Gap(theme.Space4)).Children(func() {
			ui.Text(title).Style(s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })))
			if intro != "" {
				ui.Text(intro).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(inkMuted))
			}
		})
		if a.rt != nil && a.rt.Ext != nil && a.rt.Ext.Plugins != nil && (!requireEnabled || a.isPluginEnabledForSettings(m, pluginID)) {
			if sc := a.rt.Ext.Plugins.SettingsContributorFor(pluginID); sc != nil {
				sc.BuildSettingsBody(m)
				return
			}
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
