// Package marketops 承载插件市场目录/README/安装卸载/自动更新与 PNG 图标异步解码流水线，供 turnhost 复用。
package marketops

import (
	"context"
	"log"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateext "plume/internal/app/state/extensions"
	"plume/internal/core/agent/runtime/mcp/store"
	coremarket "plume/internal/core/commands/market"
	"plume/internal/infra/locales"
)

// Deps 封装市场操作对 turnhost 缓存失效、导航、自动补全失效、MCP 同步与插件宿主刷新的反向回调，避免包循环依赖。
type Deps struct {
	InvalidateCache              func(*state.App)
	InvalidateAutocompleteCaches func()
	OpenSession                  func(string)
	UpsertMCPServers             func(*state.App, []store.ServerConfig) error
	DeleteMCPServer              func(*state.App, string) error
	RefreshPlugins               func(context.Context) error
	InspectLocalDir              func(dir string) (LocalInspectInfo, error)
	OnPluginUninstalled          func(pluginID string)
	SyncHubState                 func()
}

func notifyAppSignals(s *state.App) {
	if s != nil {
		s.Signals.Notify()
	}
}

func notifyMarketUI(s *state.App, deps Deps) {
	if deps.SyncHubState != nil {
		deps.SyncHubState()
	}
	notifyAppSignals(s)
}

func postUI(s *state.App, fn func()) {
	if s != nil && s.RT != nil {
		s.RT.PostUI(fn)
		return
	}
	fn()
}

func lifeCtxOrBg(s *state.App) context.Context {
	if s != nil && s.RT != nil && s.RT.LifeCtx != nil {
		return s.RT.LifeCtx
	}
	return context.Background()
}

// CollectInstalledPluginMeta 从宿主插件目录快照与设置槽位查询汇总元数据，避免重复读盘 manifest.json。
func CollectInstalledPluginMeta(
	base map[string]stateext.InstalledPluginMeta,
	sources []coremarket.ResolvedPluginSource,
	hasSettings func(string) bool,
) map[string]stateext.InstalledPluginMeta {
	out := map[string]stateext.InstalledPluginMeta{}
	for id, meta := range base {
		out[id] = meta
	}
	for _, src := range sources {
		meta := out[src.ID]
		meta.ID = src.ID
		if meta.Dir == "" {
			meta.Dir = src.Dir
		}
		if meta.Origin == "" {
			meta.Origin = string(src.Origin)
		}
		out[src.ID] = meta
	}
	if hasSettings != nil {
		for id, meta := range out {
			if hasSettings(id) {
				meta.HasSettings, meta.HasInlineSettings = true, true
				out[id] = meta
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func spawnBG(s *state.App, fn func()) {
	if s != nil && s.RT != nil {
		s.RT.Spawn(fn)
		return
	}
	go fn()
}

// CollectProjectOptions 汇总项目列表供插件市场页按项目作用域筛选。
func CollectProjectOptions(s *state.App) []stateext.ProjectOption {
	if s == nil || len(s.Projects) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(s.Projects))
	out := make([]stateext.ProjectOption, 0, len(s.Projects))
	for _, pr := range s.Projects {
		if len(pr.Folders) == 0 {
			continue
		}
		dir := filepath.Clean(strings.TrimSpace(pr.Folders[0]))
		if dir == "" || seen[dir] {
			continue
		}
		seen[dir] = true
		name := strings.TrimSpace(pr.Name)
		if name == "" {
			name = filepath.Base(dir)
		}
		out = append(out, stateext.ProjectOption{ID: pr.ID, Name: name, Path: dir})
	}
	return out
}

// StartPromptInNewChat 切回对话流并把提示词预填到新会话输入框。
func StartPromptInNewChat(s *state.App, deps Deps, promptText string) {
	if s == nil {
		return
	}
	s.AgentRuntime.LeaveExtensions()
	if deps.OpenSession != nil {
		deps.OpenSession("")
	}
	s.Composer.PendingDraft = promptText
	s.Composer.PendingDraftSet = true
	s.Composer.PendingFocus = true
	s.Composer.PendingFocusEnd = true
	notifyMarketUI(s, deps)
}

// ClearIconNegativeCache 清理图标加载失败负缓存，并按需清除本地 file: 图标缓存。
func ClearIconNegativeCache(s *state.App, clearLocalFiles bool) {
	if s == nil {
		return
	}
	mkt := &s.AgentRuntime.ExtensionsHub.Market
	if mkt.IconsFailed != nil {
		clear(mkt.IconsFailed)
	}
	if clearLocalFiles && mkt.Icons != nil {
		for k := range mkt.Icons {
			if strings.HasPrefix(k, "file:") {
				delete(mkt.Icons, k)
			}
		}
	}
	if clearLocalFiles && mkt.IconSVGs != nil {
		for k := range mkt.IconSVGs {
			if strings.HasPrefix(k, "file:") {
				delete(mkt.IconSVGs, k)
			}
		}
	}
	notifyAppSignals(s)
}

func refreshAfterMutation(s *state.App, deps Deps, toast string) {
	if deps.InvalidateCache != nil {
		deps.InvalidateCache(s)
	}
	if deps.InvalidateAutocompleteCaches != nil {
		deps.InvalidateAutocompleteCaches()
	}
	notifyMarketUI(s, deps)
	s.PushToast(ui.Toast{Title: toast, Type: "info"})
}

// SyncAutoUpdateResult 在主线程同步后台/手动批量市场更新结果（包含连接器 MCP 配置同步与缓存失效）。
func SyncAutoUpdateResult(s *state.App, deps Deps, sum coremarket.UpdateAllSummary) {
	if s == nil {
		return
	}
	if s.RT != nil && s.RT.Ext != nil && s.RT.Ext.MarketStore != nil {
		s.AgentRuntime.ExtensionsHub.Market.Catalog.Installed = s.RT.Ext.MarketStore.ListInstalled()
	}
	if len(sum.MCPServers) > 0 && deps.UpsertMCPServers != nil {
		if err := deps.UpsertMCPServers(s, sum.MCPServers); err != nil {
			s.AgentRuntime.ExtensionsHub.ActionError = err.Error()
		}
	}
	if len(sum.Updated) > 0 {
		refreshAfterMutation(s, deps, locales.ExtMarketUpdatedToast(len(sum.Updated)))
		return
	}
	notifyMarketUI(s, deps)
}

// RunUpdateAllAsync 异步触发市场全量扩展更新检查与安装。
func RunUpdateAllAsync(s *state.App, deps Deps) {
	if s == nil || s.RT == nil || s.RT.Ext == nil || s.RT.Ext.MarketClient == nil || s.RT.Ext.MarketStore == nil {
		return
	}
	if s.RT.Ext.MarketAutoUpdater == nil {
		s.RT.Ext.MarketAutoUpdater = coremarket.NewAutoUpdater(coremarket.AutoUpdaterConfig{
			Client: s.RT.Ext.MarketClient,
			Store:  s.RT.Ext.MarketStore,
		})
	}
	upd, pctx := s.RT.Ext.MarketAutoUpdater, lifeCtxOrBg(s)
	spawnBG(s, func() {
		sum := upd.RunOnce(pctx, true)
		postUI(s, func() { SyncAutoUpdateResult(s, deps, sum) })
	})
}

// EnsureCatalogAsync 异步拉取或静默增量校验市场目录，并补全缺失条目图标。
// 冷启动未加载时置 CatalogLoading=true 呈现 1:1 骨架屏；已加载状态下非强制重进则走后台 ETag/SHA-256 增量校验，
// 绝不闪回骨架屏，仅当远端条目或本机已安装映射发生实质变化时才刷新界面并拉取新增图标。
func EnsureCatalogAsync(s *state.App, force bool, syncHub func()) {
	if s == nil || s.RT == nil || s.RT.Ext == nil || s.RT.Ext.MarketClient == nil || s.AgentRuntime.ExtensionsHub.Market.CatalogLoading {
		return
	}
	client, mktStore, pctx := s.RT.Ext.MarketClient, s.RT.Ext.MarketStore, lifeCtxOrBg(s)
	alreadyLoaded := s.AgentRuntime.ExtensionsHub.Market.Catalog.Loaded
	if !force && alreadyLoaded {
		spawnBG(s, func() {
			snap, changed, err := client.RevalidateCatalog(pctx, false)
			if err != nil {
				return
			}
			var installed map[string]coremarket.InstalledItem
			if mktStore != nil {
				installed = mktStore.ListInstalled()
			}
			postUI(s, func() {
				cur := s.AgentRuntime.ExtensionsHub.Market.Catalog
				installedChanged := !maps.EqualFunc(cur.Installed, installed, func(a, b coremarket.InstalledItem) bool {
					return a.ID == b.ID && a.Kind == b.Kind && a.Version == b.Version &&
						a.Dir == b.Dir && a.InstalledAt == b.InstalledAt && slices.Equal(a.ServerIDs, b.ServerIDs)
				})
				if !changed && !installedChanged {
					return
				}
				snap.Installed = installed
				s.AgentRuntime.ExtensionsHub.Market.Catalog = snap
				notifyAppSignals(s)
				EnsureMissingIconsAsync(s, snap.Entries, syncHub)
			})
		})
		return
	}
	if !force && !client.NeedsRefresh() {
		snap := client.Cached()
		if mktStore != nil {
			snap.Installed = mktStore.ListInstalled()
		}
		s.AgentRuntime.ExtensionsHub.Market.Catalog = snap
		notifyAppSignals(s)
		EnsureMissingIconsAsync(s, snap.Entries, syncHub)
		return
	}
	if force {
		ClearIconNegativeCache(s, true)
	}
	s.AgentRuntime.ExtensionsHub.Market.CatalogLoading = true
	notifyAppSignals(s)
	spawnBG(s, func() {
		snap, _ := client.FetchCatalog(pctx, force)
		if mktStore != nil {
			snap.Installed = mktStore.ListInstalled()
		}
		postUI(s, func() {
			s.AgentRuntime.ExtensionsHub.Market.CatalogLoading = false
			s.AgentRuntime.ExtensionsHub.Market.Catalog = snap
			notifyAppSignals(s)
			EnsureMissingIconsAsync(s, snap.Entries, syncHub)
		})
	})
}

// LoadReadmeAsync 异步加载指定市场条目的 README 详情并写入缓存。
func LoadReadmeAsync(s *state.App, entry coremarket.Entry) {
	if s == nil || s.RT == nil || s.RT.Ext == nil || s.RT.Ext.MarketClient == nil || strings.TrimSpace(entry.ReadmeURL) == "" {
		return
	}
	key := entry.ID + "@" + entry.Version
	if _, ok := s.AgentRuntime.ExtensionsHub.Market.Readmes[key]; ok {
		return
	}
	s.AgentRuntime.ExtensionsHub.Market.ReadmeLoading = entry.ID
	s.AgentRuntime.ExtensionsHub.Market.ReadmeError = ""
	notifyAppSignals(s)
	client, pctx := s.RT.Ext.MarketClient, lifeCtxOrBg(s)
	spawnBG(s, func() {
		text, err := client.FetchReadme(pctx, entry)
		postUI(s, func() {
			if s.AgentRuntime.ExtensionsHub.Market.ReadmeLoading == entry.ID {
				s.AgentRuntime.ExtensionsHub.Market.ReadmeLoading = ""
			}
			if err != nil {
				s.AgentRuntime.ExtensionsHub.Market.ReadmeError = err.Error()
				notifyAppSignals(s)
				return
			}
			s.AgentRuntime.ExtensionsHub.Market.EnsureInit()
			s.AgentRuntime.ExtensionsHub.Market.Readmes[key] = text
			notifyAppSignals(s)
		})
	})
}

// InstallEntryAsync 异步安装市场条目并在连接器/插件类目下同步 MCP 配置与插件宿主。
func InstallEntryAsync(s *state.App, deps Deps, entry coremarket.Entry) {
	if s == nil || s.RT == nil || s.RT.Ext == nil || s.RT.Ext.MarketClient == nil || s.RT.Ext.MarketStore == nil || s.AgentRuntime.ExtensionsHub.Market.BusyEntryID != "" {
		return
	}
	s.AgentRuntime.ExtensionsHub.Market.BusyEntryID = entry.ID
	s.AgentRuntime.ExtensionsHub.ActionError = ""
	notifyMarketUI(s, deps)
	client, mktStore, pctx := s.RT.Ext.MarketClient, s.RT.Ext.MarketStore, lifeCtxOrBg(s)
	spawnBG(s, func() {
		res, err := mktStore.Install(pctx, client, entry)
		if err == nil && entry.Kind == coremarket.KindPlugin && deps.RefreshPlugins != nil {
			if rErr := deps.RefreshPlugins(pctx); rErr != nil {
				log.Printf("plume: refresh plugins after market install %q failed: %v", entry.ID, rErr)
			}
		}
		installed := mktStore.ListInstalled()
		postUI(s, func() {
			s.AgentRuntime.ExtensionsHub.Market.BusyEntryID = ""
			s.AgentRuntime.ExtensionsHub.Market.Catalog.Installed = installed
			if err != nil {
				s.AgentRuntime.ExtensionsHub.ActionError = err.Error()
				notifyMarketUI(s, deps)
				return
			}
			if entry.Kind == coremarket.KindConnector && len(res.MCPServers) > 0 && deps.UpsertMCPServers != nil {
				if err := deps.UpsertMCPServers(s, res.MCPServers); err != nil {
					s.AgentRuntime.ExtensionsHub.ActionError = err.Error()
					notifyMarketUI(s, deps)
					return
				}
			}
			refreshAfterMutation(s, deps, "已安装："+entry.Name)
		})
	})
}

// UninstallEntry 卸载市场条目并回收其注册的 MCP 服务器配置，插件类目同步刷新外部宿主。
func UninstallEntry(s *state.App, deps Deps, entry coremarket.Entry) {
	if s == nil || s.RT == nil || s.RT.Ext == nil || s.RT.Ext.MarketStore == nil {
		return
	}
	it, err := s.RT.Ext.MarketStore.Uninstall(entry.ID)
	if err != nil {
		s.AgentRuntime.ExtensionsHub.ActionError = err.Error()
		notifyMarketUI(s, deps)
		return
	}
	if it.Kind == coremarket.KindConnector && deps.DeleteMCPServer != nil {
		for _, sid := range it.ServerIDs {
			if delErr := deps.DeleteMCPServer(s, sid); delErr != nil {
				log.Printf("plume: uninstall market connector %q failed: %v", sid, delErr)
			}
		}
	}
	if it.Kind == coremarket.KindPlugin {
		if deps.RefreshPlugins != nil {
			pctx := lifeCtxOrBg(s)
			spawnBG(s, func() {
				if rErr := deps.RefreshPlugins(pctx); rErr != nil {
					log.Printf("plume: refresh plugins after market uninstall %q failed: %v", entry.ID, rErr)
					if deps.OnPluginUninstalled != nil {
						deps.OnPluginUninstalled(entry.ID)
					}
				}
			})
		} else if deps.OnPluginUninstalled != nil {
			deps.OnPluginUninstalled(entry.ID)
		}
	}
	s.AgentRuntime.ExtensionsHub.Market.Catalog.Installed = s.RT.Ext.MarketStore.ListInstalled()
	refreshAfterMutation(s, deps, "已卸载："+entry.Name)
}
