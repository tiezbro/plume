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
	switch a.Settings.SettingsSection {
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
		return isPluginSettingsSection(a.Settings.SettingsSection) && a.hasPluginSettingsChildOverlay()
	}
}

func (a *view) hooksSettingsHost() hooksset.Host {
	projects := make([]hooksset.ProjectChoice, 0, len(a.Projects))
	for _, pr := range a.Projects {
		projects = append(projects, hooksset.ProjectChoice{ID: pr.ID, Name: pr.Name, RootPath: pr.Path})
	}
	h := hooksset.Host{
		Projects: projects, Reduced: a.ReduceMotion(),
		OnViewRecords: func() {
			if a.host.OpenHookRunsModal != nil {
				// 设置页为全局运行记录入口，传空 sessionID 展示全部会话记录。
				a.host.OpenHookRunsModal("")
			}
		},
		OnChanged: func() {
			if a.host.RefreshPendingHooks != nil {
				a.host.RefreshPendingHooks(a.CurrentSessionCWD())
			}
			a.Signals.Notify(kit.DomainSettings)
		},
	}
	if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.ExtBundle != nil {
		b := a.RT.Ext.ExtBundle
		h.Store = b.HooksStore
		if b.Hooks != nil && b.Hooks.Records() != nil {
			h.RecentRecordsCount = len(b.Hooks.Records().RecentAll())
		}
	}
	return h
}

func (a *view) webSearchSettingsHost() searchset.WebSearchHost {
	h := searchset.WebSearchHost{
		Reduced: a.ReduceMotion(),
		OnOpenURL: func(rawURL string) {
			if err := mygo.Shell.OpenExternal(rawURL); err != nil {
				a.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
			}
		},
	}
	if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.ExtBundle != nil {
		h.Store = a.RT.Ext.ExtBundle.WebSearchStore
	}
	return h
}

func (a *view) indexSettingsHost() searchset.IndexHost {
	projects := make([]searchset.ProjectChoice, 0, len(a.Projects))
	for _, pr := range a.Projects {
		projects = append(projects, searchset.ProjectChoice{ID: pr.ID, Name: pr.Name, RootPath: pr.Path})
	}
	h := searchset.IndexHost{
		WorkspaceRoot: a.CurrentSessionCWD(), Projects: projects, Reduced: a.ReduceMotion(),
		OnOpenFileAtLine: func(filePath string, line int) {
			a.CloseSettings()
			a.AgentRuntime.LeaveExtensions()
			a.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
			if a.host.OpenFilePreviewAtLine != nil {
				a.host.OpenFilePreviewAtLine(filePath, line)
				return
			}
			a.OpenLocalPath(filePath)
		},
		OnCopyText: func(text, toastMsg string) {
			ui.Current().WriteClipboard(text)
			if toastMsg != "" {
				a.PushToast(ui.Toast{Title: toastMsg, Type: "success"})
			}
		},
	}
	if a.RT != nil {
		h.LifeCtx, h.Update = a.RT.LifeCtx, a.RT.DispatchFn()
		if b := a.RT.Ext.ExtBundle; b != nil {
			h.Indexer = b.Symbols
			if b.LSP != nil {
				h.ActiveLSPServers = b.LSP.ActiveServers
			}
		}
	}
	return h
}

func (a *view) memorySettingsHost() memset.Host {
	projects := make([]memset.ProjectChoice, 0, len(a.Projects))
	for _, pr := range a.Projects {
		projects = append(projects, memset.ProjectChoice{ID: pr.ID, Name: pr.Name, RootPath: pr.Path})
	}
	disabledReason := ""
	if a.host != nil && a.host.MemorySummarizeDisabledReason != nil {
		disabledReason = a.host.MemorySummarizeDisabledReason()
	} else if a.AgentRuntime.MemoryPreview.SummarizeCap.Tier != "" {
		disabledReason = a.AgentRuntime.MemoryPreview.SummarizeDisabledReason()
	}
	h := memset.Host{
		WorkspaceDir: a.CurrentSessionCWD(), Projects: projects, Reduced: a.ReduceMotion(),
		AutoSummarizeDisabledReason: disabledReason,
		OnOpenPath: func(path string) {
			a.OpenLocalPath(path)
		},
		OnChanged: func() {
			mst := a.memorySettingsState()
			a.SyncMemorySettingsSignal(mst.Settings.SummarizeModel, mst.Settings.ProjectEnabled && mst.Settings.AutoSummarizeEnabled)
			a.Signals.Notify(kit.DomainSettings)
		},
		RunAsync: func(work func() error, onDone func(error)) {
			if work == nil {
				return
			}
			// 无活跃 UI 调度器（如无头测试或 RT 未初始化）时同步内联；生产环境经 RT.Spawn 在后台执行磁盘清空并经 RT.Dispatch 回流主线程。
			if a.RT == nil || a.RT.DispatchFn() == nil {
				err := work()
				if onDone != nil {
					onDone(err)
				}
				return
			}
			rt := a.RT
			rt.Spawn(func() {
				err := work()
				if onDone != nil {
					rt.Dispatch(func() { onDone(err) })
				}
			})
		},
	}
	if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.ExtBundle != nil {
		h.Store = a.RT.Ext.ExtBundle.Memory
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
	ss := a.SettingsSignals()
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
			if isPluginSettingsSection(k.sec) && a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Plugins != nil {
				m := locales.In(k.loc)
				ui.DynamicOn(func() uint64 {
					_ = a.Signals.Watch(kit.DomainSettings)
					_ = a.Signals.Watch(kit.DomainOverlays)
					_ = a.Signals.Watch(kit.DomainPlugins)
					var activeSig uint64
					for idx, soc := range a.RT.Ext.Plugins.AllSettingsOverlayContributors() {
						if soc.HasSettingsOverlay() {
							activeSig = kit.FnvMixUint64(activeSig, uint64(idx+1))
						}
					}
					return activeSig
				}, func(activeSig uint64) {
					if activeSig == 0 {
						return
					}
					for _, soc := range a.RT.Ext.Plugins.AllSettingsOverlayContributors() {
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
	kit.EnsureScroll(&a.Settings.SettingsScroll).ScrollTo(0, 0)
	a.AgentRuntime.SettingsPluginsActive = true
	st := a.pluginsState()
	st.ResetTransient()
	a.resetPluginSettingsOverlays()
	if id := strings.TrimSpace(pluginID); id != "" {
		st.OpenDetail(id)
	}
	st.Notify()
	a.OpenSettings(state.SecPlugins)
	a.NotifySettingsPluginDetail()
}

func (a *view) closePluginDetail() {
	a.pluginsState().CloseDetail()
	kit.EnsureScroll(&a.Settings.SettingsScroll).ScrollTo(0, 0)
	a.resetPluginSettingsOverlays()
	a.NotifySettingsPluginDetail()
	a.Signals.Notify(kit.DomainSettings)
}

func (a *view) deactivatePluginsSettings() {
	wasActive := a.AgentRuntime.SettingsPluginsActive
	a.AgentRuntime.SettingsPluginsActive = false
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
		Reduced: a.ReduceMotion(),
		Catalog: func(m locales.Messages) []stateplugins.PluginOverview {
			if a.RT == nil || a.RT.Ext == nil || a.RT.Ext.Plugins == nil {
				return nil
			}
			return a.RT.Ext.Plugins.Catalog(m)
		},
		SetEnabled: func(pluginID string, enabled bool) error {
			if a.AgentRuntime.PluginToggleFn != nil {
				return a.AgentRuntime.PluginToggleFn(pluginID, enabled)
			}
			if a.RT == nil || a.RT.Ext == nil || a.RT.Ext.Plugins == nil {
				return stateplugins.ErrPluginNotFound
			}
			if err := a.RT.Ext.Plugins.SetEnabled(pluginID, enabled, nil); err != nil {
				return err
			}
			a.Prefs.SetPluginEnabled(pluginID, enabled)
			a.SavePreferences()
			if pluginID == "plume.side-chat" {
				modelID, _ := a.sideChatDefaultModelValue()
				a.SyncSideChatSettingsSignal(modelID, enabled)
			}
			a.Signals.Notify(kit.DomainSettings)
			return nil
		},
		BuildSettingsBody: func(pluginID string, m locales.Messages) bool {
			if a.RT == nil || a.RT.Ext == nil || a.RT.Ext.Plugins == nil {
				return false
			}
			if sc := a.RT.Ext.Plugins.SettingsContributorFor(pluginID); sc != nil {
				sc.BuildSettingsBody(m)
				return true
			}
			return false
		},
		OnOpenDetail: func(string) {
			kit.EnsureScroll(&a.Settings.SettingsScroll).ScrollTo(0, 0)
			a.resetPluginSettingsOverlays()
			a.NotifySettingsPluginDetail()
			a.Signals.Notify(kit.DomainSettings)
		},
		OnCloseDetail: a.closePluginDetail,
		MarketAutoUpdateEnabled: func() bool {
			return a.Prefs.MarketAutoUpdateEnabled()
		},
		OnToggleMarketAutoUpdate: func(enabled bool) {
			a.Prefs.MarketAutoUpdate = state.BoolPtr(enabled)
			a.SavePreferences()
			if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.MarketAutoUpdater != nil {
				a.RT.Ext.MarketAutoUpdater.SetEnabled(enabled)
			}
			a.Signals.Notify(kit.DomainSettings)
		},
	}
}

func (a *view) buildPluginsSettingsPage(m locales.Messages) {
	st := a.pluginsState()
	if a.Settings.SettingsOpen && a.Settings.SettingsSection == state.SecPlugins && !a.AgentRuntime.SettingsPluginsActive {
		a.AgentRuntime.SettingsPluginsActive = true
		st.ResetTransient()
	}
	firstSync := true
	ui.Watch(func() uint64 { return a.Signals.Watch(kit.DomainPlugins) }, func(_, _ uint64) {
		if firstSync {
			firstSync = false
			return
		}
		st.Notify()
	})
	pluginsview.BuildPage(m, st, a.pluginsHost())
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
		if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Plugins != nil && (!requireEnabled || a.RT.Ext.Plugins.IsEnabled(pluginID)) {
			if sc := a.RT.Ext.Plugins.SettingsContributorFor(pluginID); sc != nil {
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
