// ext_hub_host.go 提供活动栏多页面导航项（BuildRailNavItems）、窗口顶行面包屑（BuildHubTopBar）
// 以及对齐 Electron 原版「插件市场」的主工作区入口（BuildHubPage）：居中 1040px 容器、
// 大标题字分类切换（插件 / 技能 / 连接器）、单行货架筛选条、三类独立搜索与详情页切换。
package extensions

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	extmarket "plume/internal/app/sidebar/extensions/market"
	stateext "plume/internal/app/state/extensions"
	"plume/internal/core/agent/runtime/mcp"
	"plume/internal/core/agent/runtime/mcp/store"
	coremarket "plume/internal/core/commands/market"
	"plume/internal/core/commands/skills"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/edgefade"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

// SyncHubState 转发自 market.SyncHubState，在外部宿主直接修改 HubState 后同步推送至 1.0 信号图。
var SyncHubState = extmarket.SyncHubState

// RailNavHost 描述活动栏多页面导航项所需的外部上下文与切换回调（零 *state.App 耦合）。
type RailNavHost struct {
	Revision        *ui.Signal[uint64]
	SettingsOpen    func() bool
	ExtensionsBadge func() int
	Icons           Icons
	OnSelectPage    func(page stateext.SidebarPage)
}

type railNavSignals struct {
	nav  *stateext.SidebarNavState
	page *ui.Signal[stateext.SidebarPage]
	rev  *ui.Signal[uint64]
}

var railNavBridge stateBridge[*stateext.SidebarNavState, *railNavSignals]

func (r *railNavSignals) sync() {
	if r == nil || r.nav == nil {
		return
	}
	r.page.Set(r.nav.Page())
	r.rev.Update(func(v uint64) uint64 { return v + 1 })
}

// SyncRailNavState 在外部宿主直接修改 SidebarNavState 后同步驱动已挂载的活动栏导航按钮。
func SyncRailNavState(nav *stateext.SidebarNavState) {
	if nav != nil {
		railNavBridge.forEach(nav, func(sig *railNavSignals) { sig.sync() })
	}
}

// BuildRailNavItems 在 48px 左侧活动栏主区域渲染「对话」与「插件市场」切换按钮，供 sidebar/rail 一行挂载。
func BuildRailNavItems(nav *stateext.SidebarNavState, host RailNavHost) {
	if nav == nil {
		return
	}
	r := theme.Reader()
	sig := railNavBridge.acquire(nav, func() *railNavSignals {
		return &railNavSignals{nav: nav, page: ui.NewSignal(nav.Page()), rev: ui.NewSignal[uint64](0)}
	})
	extmarket.WatchExternalRevision(host.Revision, sig.sync)
	ic := host.Icons.Resolve()
	chatLabel := locales.SidebarPageChats
	extLabel := locales.SidebarNavMarketplace
	selectPage := func(next stateext.SidebarPage) {
		nav.SwitchTo(next)
		sig.sync()
		if host.OnSelectPage != nil {
			host.OnSelectPage(next)
		}
	}
	isSettingsOpen := func() bool {
		if host.SettingsOpen != nil {
			return host.SettingsOpen()
		}
		return false
	}
	readBadge := func() int {
		_ = sig.rev.Get()
		if host.ExtensionsBadge != nil {
			return host.ExtensionsBadge()
		}
		return 0
	}
	isPageActive := func(target stateext.SidebarPage) func() bool {
		return extmarket.OnRev(sig.rev, func() bool {
			return !isSettingsOpen() && sig.page.Get() == target
		})
	}
	action.IconButton(action.IconSpec{
		Key:              "rail-nav-chats",
		Icon:             ic.Chat,
		Label:            chatLabel,
		Tooltip:          chatLabel,
		TooltipPlacement: theme.TooltipRight,
		Size:             theme.HeightForm,
		IconSize:         17,
		Radius:           r.Peek().RBtn,
		Tone:             action.IconToneMuted,
		Active:           isPageActive(stateext.PageChats),
		OnClick:          func() { selectPage(stateext.PageChats) },
	})
	action.IconButton(action.IconSpec{
		Key:              "rail-nav-extensions",
		Icon:             ic.Extensions,
		Label:            extLabel,
		Tooltip:          extLabel,
		TooltipPlacement: theme.TooltipRight,
		Size:             theme.HeightForm,
		IconSize:         17,
		Radius:           r.Peek().RBtn,
		Tone:             action.IconToneMuted,
		Active:           isPageActive(stateext.PageExtensions),
		Badge:            readBadge,
		OnClick:          func() { selectPage(stateext.PageExtensions) },
	})
}

// LocalUploadApproval 转发自 market.LocalUploadApproval，便于宿主接线层直接引用。
type LocalUploadApproval = extmarket.LocalUploadApproval

// PluginDetailInfo 描述已发现本地/开发/市场插件的展示与权限元数据，
// 供未收录于在线目录的纯本地插件合成详情页 coremarket.Entry（无磁盘 I/O）。
type PluginDetailInfo struct {
	ID, Name, Description, Version, Author, Homepage, License string
	Runtime, Observe, Manage, Dir                             string
	ProtocolVersion                                           int
	Permissions                                               []string
	HasSettings, HasInlineSettings                            bool
}

// WorkspaceContextHost 描述插件市场中心的窗口环境、项目切换与通用外部动作上下文（11 字段）。
type WorkspaceContextHost struct {
	Revision           *ui.Signal[uint64]
	WorkspaceDir       string
	HasTopWindowHeader bool
	Reduced            bool
	Icons              Icons
	Projects           func() []stateext.ProjectOption
	OnRefresh          func()
	OnSelectProject    func(string)
	OnOpenURL          func(string)
	OnCopyText         func(string)
	OnOpenPath         func(path string) error
}

// MarketOpsHost 描述在线插件市场目录、安装卸载、详情文档与本地上传创建操作（12 字段）。
type MarketOpsHost struct {
	PluginSources          func() []coremarket.ResolvedPluginSource
	PluginMeta             func() map[string]stateext.InstalledPluginMeta
	PluginDetailMeta       func(pluginID string) (PluginDetailInfo, bool)
	OnEnsureMarketCatalog  func(force bool)
	OnInstallMarketEntry   func(entry coremarket.Entry)
	OnUninstallMarketEntry func(entry coremarket.Entry)
	OnLoadMarketReadme     func(entry coremarket.Entry)
	OnUpdateAllMarket      func()
	OnTryMarketPrompt      func(string)
	OnCreatePluginWithAI   func()
	OnPickLocalPluginDir   func(onPicked func(dir string))
	OnConfirmLocalUpload   func(approval LocalUploadApproval) error
}

// SkillsOpsHost 描述自定义技能目录、加载结果与开关/编辑/对比/删除操作（11 字段）。
type SkillsOpsHost struct {
	PersonalSkillsDir       string
	SkillResult             func() skills.SkillLoadResult
	OnWriteSkillWithAgent   func()
	OnOpenPersonalSkillsDir func()
	OnToggleSkill           func(skillPath string, enabled bool) error
	OnToggleCollection      func(collectionID string, enabled bool) error
	OnSetPreferred          func(skillName, chosenPath string) error
	OnDiffSkills            func(winnerPath, shadowedPath string) ([]skills.DiffLine, error)
	OnReadSkillFile         func(skillPath string) (string, error)
	OnSaveSkillFile         func(skillPath, content string) error
	OnTrashSkill            func(skillPath string) error
}

// MCPConnectorsHost 描述 MCP 连接器列表、配置开关、工具授权、重连与 OAuth 生命周期操作（12 字段）。
type MCPConnectorsHost struct {
	Connectors              func() []stateext.ConnectorItem
	OnToggleServer          func(serverID string, enabled bool) error
	OnTogglePinned          func(serverID string, pinned bool) error
	OnTogglePerSession      func(serverID string, perSession bool) error
	OnToggleTrustReadOnly   func(serverID string, trust bool) error
	OnToggleToolAlwaysAllow func(serverID, subject string, allow bool) error
	OnReconnectServer       func(serverID string) error
	OnSaveServer            func(scope store.ConfigScope, editingID string, draft mcp.ServerDraft) error
	OnDeleteServer          func(serverID string) error
	OnOAuthLogin            func(serverID string) error
	OnCancelOAuth           func(serverID string) error
	OnOAuthLogout           func(serverID string) error
}

// PluginsOpsHost 描述已安装/本地插件、代管态、启停、内联设置、Magpie 汇总与插件级变量配置操作（12 字段）。
type PluginsOpsHost struct {
	Magpie                    stateext.MagpieSummary
	Plugins                   []stateext.PluginReserveEntry
	StewardActivePluginID     func() string
	StewardDisplayName        func() string
	OnClaimSteward            func(pluginID string) error
	OnStopSteward             func()
	OnInspectLocalDir         func(dir string)
	OnOpenPluginSettings      func(pluginID string)
	OnUninstallLocalPlugin    func(pluginID string) error
	OnTogglePlugin            func(pluginID string, enabled bool) error
	BuildPluginInlineSettings func(pluginID string) bool
	OnSavePluginVars          func(serverID string, vars []mcp.VarDraft) error
}

// HubHost 通过 5 个 ≤12 字段正交子契约组合，向「插件市场」中心页注入响应式数据源与业务回调，完全解耦 *state.App。
type HubHost struct {
	WorkspaceContextHost
	MarketOpsHost
	SkillsOpsHost
	MCPConnectorsHost
	PluginsOpsHost
}

// BuildHubTopBar 在窗口顶行（红绿灯右侧）绘制 Electron 风格面包屑「插件市场 › 分类 [› 详情名]」。
func BuildHubTopBar(st *stateext.HubState, host HubHost) {
	if st == nil {
		return
	}
	st.EnsureInit()
	sig, _ := extmarket.AcquireHubSignals(st)
	extmarket.WatchExternalRevision(host.Revision, sig.SyncFromState)
	extmarket.BuildBreadcrumbsDynamic(
		st, locales.SidebarNavMarketplace,
		func() string { return hubTabLabel(sig.ActiveTab.Get()) },
		func() string { return resolveBreadcrumbLeaf(st, host) },
	)
}

// BuildHubPage 渲染对齐 Electron 原版的「插件市场」主工作区。
func BuildHubPage(st *stateext.HubState, host HubHost) {
	if st == nil {
		return
	}
	st.EnsureInit()
	r := theme.Reader()
	themeReduced := theme.ReducedOf(r)
	reducedFn := func() bool { return host.Reduced || themeReduced() }
	sig, _ := extmarket.AcquireHubSignals(st)
	extmarket.WatchExternalRevision(host.Revision, sig.SyncFromState)
	ic := host.Icons.Resolve()
	if host.OnEnsureMarketCatalog != nil && !st.Market.CatalogLoading {
		if !st.Market.Catalog.Loaded && st.Market.Catalog.CatalogError == "" {
			// 首次冷启动：离开保留视图反应体后触发拉取并呈现 1:1 骨架屏。
			ui.Current().Post(func() {
				if !st.Market.Catalog.Loaded && !st.Market.CatalogLoading && st.Market.Catalog.CatalogError == "" {
					host.OnEnsureMarketCatalog(false)
				}
			})
		} else if st.Market.Catalog.Loaded {
			// 重新打开页面：后台静默发起 HTTP 304 / SHA-256 增量校验（受 30s 防抖保护，不闪回骨架屏）。
			ui.Current().Post(func() {
				if st.Market.Catalog.Loaded && !st.Market.CatalogLoading {
					host.OnEnsureMarketCatalog(false)
				}
			})
		}
	}

	page := ui.Column().Key("ext-hub-page").Style(
		s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
	)
	pageSize := page.Size()
	ui.Watch(pageSize.Get, func(sz, _ ui.Size) {
		if sz.Width > 0 {
			st.Market.LastWidth = sz.Width
			sig.ViewWidth.Set(sz.Width)
		}
	})
	colsFn := func() int {
		w := sig.ViewWidth.Get()
		if w <= 0 {
			w = st.Market.LastWidth
		}
		return extmarket.GridColsForWidth(w - 48)
	}

	page.Children(func() {
		if !host.HasTopWindowHeader {
			ui.Row().Key("ext-hub-inline-crumbs").Style(
				s.Width(s.Fill), s.NoShrink(true), s.Padding(theme.Space10, theme.Space24, theme.Space8, theme.Space24),
				s.Align(s.Center), s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })), s.BorderWidth(0, 0, 1, 0),
			).Children(func() { BuildHubTopBar(st, host) })
		}
		scroll := st.HubScrollState()
		layout.NativeScroll("ext-hub-scroll", scroll, layout.NativeScrollOptions{
			TopInset: 6, BottomInset: func() float32 { return 6 },
			OnScrollElement: func(sc ui.Element) {
				scSize := sc.Size()
				ui.Watch(scSize.Get, func(sz, _ ui.Size) {
					if sz.Height > 0 {
						st.Market.ScrollViewH = sz.Height
						sig.ScrollViewH.Set(sz.Height)
					}
				})
				if host.HasTopWindowHeader && scroll != nil {
					// 顶栏无底边框时，在滚离顶部后用纯 GPU 真 Alpha 渐隐消除卡片顶/底圆角线硬切残影。
					edgefade.Attach(sc, func() edgefade.Spec {
						viewH, maxY, curY := scSize.Get().Height, scroll.MaxY(), scroll.Y()
						if viewH <= 1 || maxY <= 1 || curY <= 0.5 {
							return edgefade.Spec{}
						}
						return edgefade.Spec{TopFade: min(float32(18), min(viewH*0.4, curY))}
					})
				}
			},
		}, func() {
			center := ui.Column().Key("ext-hub-center").Style(s.Width(s.Fill), s.Align(s.Center))
			cSize := center.Size()
			ui.Watch(cSize.Get, func(sz, _ ui.Size) {
				if sz.Height > 0 {
					y := center.LayoutBounds().Y
					st.Market.ScrollContentTop, st.Market.ScrollContentReady = y, true
					sig.ScrollContentTop.Set(y)
					sig.ScrollContentReady.Set(true)
					return
				}
				st.Market.ScrollContentReady = false
				sig.ScrollContentReady.Set(false)
			})
			center.Children(func() {
				ui.DynamicOn(func() string { return strings.TrimSpace(sig.FocusedEntryID.Get()) }, func(focusedID string) {
					if focusedID != "" {
						if entry, ok := resolveDetailEntry(st, host, focusedID); ok {
							ui.Column().Key("ext-hub-detail-wrap").Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(0, theme.Space24, theme.Space32+theme.Space16, theme.Space24)).Children(func() {
								buildHubNotices(st, sig, ic)
								extmarket.BuildDetailView(
									st, entry, lookupDetailReadme(st, entry),
									st.Market.ReadmeLoading == entry.ID, st.Market.ReadmeError,
									"", detailCallbacksFor(st, sig, host, entry),
								)
							})
							return
						}
					}
					buildHubMainContainer(st, sig, host, colsFn, ic, reducedFn)
				})
			})
		})
	})
}

func buildHubMainContainer(st *stateext.HubState, sig *extmarket.HubSignals, host HubHost, colsFn func() int, ic Icons, reducedFn func() bool) {
	initReduced := ui.Untrack(reducedFn)
	headerSpec := buildMarketKindHeaderSpec(st, sig, host)
	extmarket.BuildTabSlideLayout(
		sig.ActiveTab,
		func() float32 {
			if w := sig.ViewWidth.Peek(); w > 0 {
				return w
			}
			return st.Market.LastWidth
		},
		func() float32 {
			if h := sig.ScrollViewH.Get(); h > 0 {
				return h
			}
			return st.Market.ScrollViewH
		},
		initReduced,
		func() { extmarket.BuildKindHeader(st, headerSpec) },
		func(tab stateext.HubTab, interactive bool) {
			extmarket.BuildTabFilterBarFor(
				st, tab, interactive,
				locales.ExtFilterInstalled, locales.ExtFilterAll, locales.ExtFilterMore, locales.ExtFilterOther,
				func() {
					extmarket.BuildSecondaryFilterActions(st, tab, interactive, headerSpec)
				},
			)
			if interactive {
				buildHubNotices(st, sig, ic)
			}
			filterSig := sig.FilterSignal(tab)
			filterReveal := motion.NewContentReveal(motion.RevealContent)
			if interactive {
				lastFilter := ui.Untrack(filterSig.Get)
				firstFilter := true
				ui.Watch(filterSig.Get, func(next, _ string) {
					if firstFilter {
						firstFilter = false
						lastFilter = next
						return
					}
					if next == lastFilter {
						return
					}
					dir := 1
					if next == stateext.FilterInstalled {
						dir = -1
					}
					lastFilter = next
					filterReveal.Trigger(dir, ui.Untrack(reducedFn))
				})
			}
			ui.Column().Key("ext-hub-filter-stage-"+string(tab)).Style(
				s.Width(s.Fill),
				filterReveal.Attr(),
			).Children(func() {
				ui.DynamicOn(func() bool { return filterSig.Get() == stateext.FilterInstalled }, func(installed bool) {
					switch tab {
					case stateext.TabConnectors:
						if installed {
							buildConnectorsTab(st, sig, host, colsFn, ic)
							return
						}
						extmarket.BuildCatalogView(st, stateext.TabConnectors, 0, nil, "", "", catalogCallbacksForTab(st, sig, host, coremarket.KindConnector, colsFn))
					case stateext.TabPlugins:
						if installed {
							buildPluginsReserveTab(st, sig, host, colsFn, ic)
							return
						}
						ui.DynamicOn(func() bool {
							_ = sig.Rev.Get()
							// 首次拉取尚未完成前（含首帧 c.Post 窗口）不得误退回预留页，交由市场视图展示 1:1 骨架屏。
							if host.OnEnsureMarketCatalog != nil && !st.Market.Catalog.Loaded && st.Market.Catalog.CatalogError == "" {
								return false
							}
							return len(coremarket.EntriesByKind(st.Market.Catalog.Entries, coremarket.KindPlugin)) == 0 && !st.Market.CatalogLoading
						}, func(useReserve bool) {
							if useReserve {
								buildPluginsReserveTab(st, sig, host, colsFn, ic)
								return
							}
							extmarket.BuildCatalogView(st, stateext.TabPlugins, 0, nil, "", "", catalogCallbacksForTab(st, sig, host, coremarket.KindPlugin, colsFn))
						})
					default:
						if installed {
							buildSkillsTab(st, sig, host, colsFn, ic)
							return
						}
						extmarket.BuildCatalogView(st, stateext.TabSkills, 0, nil, "", "", catalogCallbacksForTab(st, sig, host, coremarket.KindSkill, colsFn))
					}
				})
			})
		},
	)
}

func buildMarketKindHeaderSpec(st *stateext.HubState, sig *extmarket.HubSignals, host HubHost) extmarket.KindHeaderSpec {
	return extmarket.KindHeaderSpec{
		TabPluginsLabel:    locales.ExtTabPlugins,
		TabSkillsLabel:     locales.ExtTabSkills,
		TabConnectorsLabel: locales.ExtTabConnectors,
		SearchPlaceholder: func() string {
			if t := sig.ActiveTab.Peek(); t == stateext.TabConnectors {
				return locales.ExtSearchConnector()
			} else if t == stateext.TabSkills {
				return locales.ExtSearchSkills()
			}
			return locales.ExtSearchPlugins()
		},
		ClearSearchLabel:   locales.ExtClearSearch,
		AddSkillLabel:      locales.ExtAddSkillLabel,
		AddConnectorLabel:  locales.ExtAddConnector,
		PersonalLabel:      locales.ExtPersonalSkillsLabel,
		ProjectsLabel:      locales.ExtProjectsLabel,
		WriteSkillLabel:    locales.ExtWriteSkillLabel,
		WriteSkillDetail:   locales.ExtWriteSkillDetail,
		OpenSkillDirLabel:  locales.ExtOpenSkillDirLabel,
		OpenSkillDirDetail: locales.ExtOpenSkillDirDetail,
		Projects:           host.projects,
		ShowProject: func() bool {
			return sig.ActiveTab.Get() == stateext.TabSkills && sig.SkillsFilter.Get() == stateext.FilterInstalled
		},
		ShowAddSkill: func() bool {
			return sig.ActiveTab.Get() == stateext.TabSkills && (host.OnWriteSkillWithAgent != nil || host.OnOpenPersonalSkillsDir != nil)
		},
		ShowAddConn: func() bool { return sig.ActiveTab.Get() == stateext.TabConnectors },
		ShowNewPlugin: func() bool {
			return sig.ActiveTab.Get() == stateext.TabPlugins && (host.OnCreatePluginWithAI != nil || host.OnPickLocalPluginDir != nil)
		},
		OutdatedCount: func() int {
			_ = sig.Rev.Get()
			return extmarket.CountOutdatedEntriesForSources(st.Market.Catalog, host.pluginSources())
		},
		SearchItems: func(tab stateext.HubTab) []form.ExpandingSearchItem {
			return buildHubSearchItems(st, host, tab)
		},
		SearchSuggestions: func(tab stateext.HubTab) []form.ExpandingSearchItem {
			return buildHubSearchSuggestions(st, host, tab)
		},
		OnSelectSearchItem: func(tab stateext.HubTab, item form.ExpandingSearchItem) {
			handleHubSearchSelect(st, sig, host, tab, item)
		},
		OnSelectProject: host.OnSelectProject, OnWriteSkill: host.OnWriteSkillWithAgent,
		OnOpenSkillDir: host.OnOpenPersonalSkillsDir, OnCreatePlugin: host.OnCreatePluginWithAI,
		OnPickLocalPlugin: func() {
			if host.OnPickLocalPluginDir != nil {
				host.OnPickLocalPluginDir(func(dir string) { extmarket.StartLocalPluginReview(st, dir, host.OnInspectLocalDir) })
			}
		},
		OnUpdateAll: host.OnUpdateAllMarket,
		OnAddConnector: func() {
			st.ActionError = ""
			st.Market.SetFilter(stateext.TabConnectors, stateext.FilterInstalled)
			st.ServerEditor.OpenNew(store.ScopeUser)
			sig.SyncFromState()
		},
		OnToggleConnectorFilter: func() {
			if st.Market.FilterFor(stateext.TabConnectors) == stateext.FilterInstalled {
				st.Market.SetFilter(stateext.TabConnectors, stateext.FilterAll)
			} else {
				st.Market.SetFilter(stateext.TabConnectors, stateext.FilterInstalled)
			}
			sig.SyncFromState()
		},
	}
}

// Icons 聚合扩展中心与对话区扩展组件引用的线形 SVG 图标（全部复用 internal/ui/tokens/icons）。
type Icons struct {
	Chat         *ui.SVG
	Extensions   *ui.SVG
	Skills       *ui.SVG
	Connectors   *ui.SVG
	Plugins      *ui.SVG
	Search       *ui.SVG
	Refresh      *ui.SVG
	Plus         *ui.SVG
	Close        *ui.SVG
	Chevron      *ui.SVG
	ChevronLeft  *ui.SVG
	Edit         *ui.SVG
	Trash        *ui.SVG
	Pin          *ui.SVG
	Globe        *ui.SVG
	Terminal     *ui.SVG
	Webhook      *ui.SVG
	History      *ui.SVG
	Brain        *ui.SVG
	BookOpen     *ui.SVG
	Alert        *ui.SVG
	Warning      *ui.SVG
	Check        *ui.SVG
	ShieldCheck  *ui.SVG
	ShieldAlert  *ui.SVG
	Lock         *ui.SVG
	Copy         *ui.SVG
	ExternalLink *ui.SVG
	CheckSquare  *ui.SVG
	Square       *ui.SVG
	Compare      *ui.SVG
	Code         *ui.SVG
	Layers       *ui.SVG
}

// Resolve 补齐未覆盖的默认图标，确保零空指针渲染。
func (ic Icons) Resolve() Icons {
	pick := func(v, def *ui.SVG) *ui.SVG {
		if v != nil {
			return v
		}
		return def
	}
	return Icons{
		Chat:         pick(ic.Chat, icons.MessagesSquare),
		Extensions:   pick(ic.Extensions, icons.Store),
		Skills:       pick(ic.Skills, icons.Sparkles),
		Connectors:   pick(ic.Connectors, icons.Plug),
		Plugins:      pick(ic.Plugins, icons.Layers),
		Search:       pick(ic.Search, icons.Search),
		Refresh:      pick(ic.Refresh, icons.RefreshCw),
		Plus:         pick(ic.Plus, icons.Plus),
		Close:        pick(ic.Close, icons.Close),
		Chevron:      pick(ic.Chevron, icons.Chevron),
		ChevronLeft:  pick(ic.ChevronLeft, icons.ChevronLeft),
		Edit:         pick(ic.Edit, icons.Pencil),
		Trash:        pick(ic.Trash, icons.Trash2),
		Pin:          pick(ic.Pin, icons.Pin),
		Globe:        pick(ic.Globe, icons.Globe),
		Terminal:     pick(ic.Terminal, icons.SquareTerminal),
		Webhook:      pick(ic.Webhook, icons.Webhook),
		History:      pick(ic.History, icons.History),
		Brain:        pick(ic.Brain, icons.Brain),
		BookOpen:     pick(ic.BookOpen, icons.BookOpen),
		Alert:        pick(ic.Alert, icons.CircleAlert),
		Warning:      pick(ic.Warning, icons.TriangleAlert),
		Check:        pick(ic.Check, icons.CheckCircle),
		ShieldCheck:  pick(ic.ShieldCheck, icons.ShieldCheck),
		ShieldAlert:  pick(ic.ShieldAlert, icons.ShieldAlert),
		Lock:         pick(ic.Lock, icons.Lock),
		Copy:         pick(ic.Copy, icons.Copy),
		ExternalLink: pick(ic.ExternalLink, icons.ExternalLink),
		CheckSquare:  pick(ic.CheckSquare, icons.CheckSquare),
		Square:       pick(ic.Square, icons.Square),
		Compare:      pick(ic.Compare, icons.GitCompare),
		Code:         pick(ic.Code, icons.Code2),
		Layers:       pick(ic.Layers, icons.Layers),
	}
}

func readOrZero[T any](fn func() T) T {
	if fn != nil {
		return fn()
	}
	var zero T
	return zero
}

func (h HubHost) projects() []stateext.ProjectOption  { return readOrZero(h.Projects) }
func (h HubHost) skillResult() skills.SkillLoadResult { return readOrZero(h.SkillResult) }
func (h HubHost) connectors() []stateext.ConnectorItem {
	return readOrZero(h.Connectors)
}
func (h HubHost) pluginSources() []coremarket.ResolvedPluginSource {
	return readOrZero(h.PluginSources)
}
func (h HubHost) pluginMeta() map[string]stateext.InstalledPluginMeta {
	return readOrZero(h.PluginMeta)
}
func (h HubHost) stewardActiveID() string {
	return readOrZero(h.StewardActivePluginID)
}
func (h HubHost) stewardDisplayName() string {
	return readOrZero(h.StewardDisplayName)
}
