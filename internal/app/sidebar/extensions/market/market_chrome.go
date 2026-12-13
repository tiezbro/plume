// market_chrome.go 实现 Electron 1:1 风格的「插件市场」窗口顶行面包屑、
// 大标题字分类页头（插件 / 技能 / 连接器）与每页签独立的响应式搜索框。
package market

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateext "plume/internal/app/state/extensions"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

// 插件市场字阶（主分类页签对齐全站独立页 FontH1=20，详情标题=21，正文=14，辅助=13，说明=12）。
const (
	marketFontDisplay float32 = theme.FontH1
	marketFontHeading float32 = 21
	marketFontLabel   float32 = theme.FontTitle
	marketFontDetail  float32 = theme.FontControl
	marketFontCaption float32 = theme.FontCaption
)

// KindHeaderSpec 配置「插件市场」页头的三类文案、右侧工具栏动作与响应式读源。
type KindHeaderSpec struct {
	TabPluginsLabel    func() string
	TabSkillsLabel     func() string
	TabConnectorsLabel func() string
	SearchPlaceholder  func() string
	ClearSearchLabel   func() string
	RefreshLabel       func() string
	AddSkillLabel      func() string
	AddConnectorLabel  func() string
	PersonalLabel      func() string
	ProjectsLabel      func() string
	WriteSkillLabel    func() string
	WriteSkillDetail   func() string
	OpenSkillDirLabel  func() string
	OpenSkillDirDetail func() string

	Projects       func() []stateext.ProjectOption
	LoadingCatalog bool
	ShowRefresh    func() bool
	ShowProject    func() bool
	ShowAddSkill   func() bool
	ShowAddConn    func() bool
	ShowNewPlugin  func() bool
	OutdatedCount  func() int

	OnSelectTab       func(tab stateext.HubTab)
	OnRefresh         func()
	OnSelectProject   func(path string)
	OnWriteSkill      func()
	OnOpenSkillDir    func()
	OnAddConnector    func()
	OnCreatePlugin    func()
	OnPickLocalPlugin func()
	OnUpdateAll       func()
}

// BuildBreadcrumbs 绘制窗口顶行（或无顶栏兜底）面包屑：「插件市场 › 分类 [› 名称]」。
func BuildBreadcrumbs(st *stateext.HubState, rootLabel, tabLabel, leafLabel string) {
	BuildBreadcrumbsDynamic(st,
		func() string { return rootLabel },
		func() string { return tabLabel },
		func() string { return leafLabel },
	)
}

// BuildBreadcrumbsDynamic 绘制响应式面包屑，在语言、页签、详情或合集状态变更时原地更新。
func BuildBreadcrumbsDynamic(
	st *stateext.HubState,
	rootLabelFn, tabLabelFn, leafLabelFn func() string,
) {
	if st == nil {
		return
	}
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	sig, _ := AcquireHubSignals(st)
	type crumbLabels struct{ root, tab, leaf string }
	readLabels := func() crumbLabels {
		var out crumbLabels
		if rootLabelFn != nil {
			out.root = rootLabelFn()
		}
		if tabLabelFn != nil {
			out.tab = tabLabelFn()
		}
		if leafLabelFn != nil {
			out.leaf = leafLabelFn()
		}
		return out
	}
	ui.Row().Key("market-breadcrumbs").Style(s.Align(s.Center), s.Gap(theme.Space4), s.MinWidth(0)).Children(func() {
		ui.DynamicOn(func() string {
			_ = sig.ActiveTab.Get()
			_ = sig.FocusedEntryID.Get()
			_ = sig.DrillCollectionID.Get()
			_ = sig.Rev.Get()
			lb := readLabels()
			crumbs := st.Breadcrumbs(lb.root, lb.tab, lb.leaf)
			var b strings.Builder
			for i, cr := range crumbs {
				if i > 0 {
					b.WriteByte('\x00')
				}
				b.WriteString(cr.ID)
				b.WriteByte(':')
				b.WriteString(cr.Label)
			}
			return b.String()
		}, func(_ string) {
			lb := ui.Untrack(readLabels)
			crumbs := st.Breadcrumbs(lb.root, lb.tab, lb.leaf)
			for i, crumb := range crumbs {
				if i > 0 {
					ui.Icon(icons.Chevron).Style(s.Width(13), s.Height(13), s.TextColor(inkFaint), s.NoShrink(true))
				}
				if i == len(crumbs)-1 {
					ui.Text(crumb.Label).Style(
						s.FontSize(marketFontLabel), s.FontWeight(s.Weight(theme.WeightRegular)),
						s.TextColor(ink), s.SingleLine(true), s.MaxWidth(320),
					)
					continue
				}
				item := crumb
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:     "market-crumb-" + item.ID,
					Label:   func() string { return item.Label },
					Tone:    primitive.ToneGhost,
					Radius:  primitive.RadiusBtn,
					Height:  theme.HeightCompact,
					Padding: s.Padding(0, theme.Space8),
					OnClick: func() {
						st.Market.CloseDetail()
						if item.ID == "root" {
							st.SetTab(stateext.TabPlugins)
							sig.SyncFromState()
							return
						}
						st.SetTab(item.TargetTab)
						if item.DrillCollectionID == "" {
							st.ExitCollection()
						}
						sig.SyncFromState()
					},
					Children: func(_ primitive.InteractiveState) {
						ui.Text(item.Label).Style(
							s.FontSize(marketFontLabel), s.FontWeight(s.Weight(theme.WeightRegular)),
							theme.StyleOf(r, func(cur theme.Palette) s.Attr {
								return s.Of(s.TextColor(cur.InkMuted), s.GroupHover(s.TextColor(cur.Ink)))
							}),
							s.SingleLine(true),
						)
					},
				})
			}
		})
	})
}

func readLabel(fn func() string) string {
	if fn != nil {
		return fn()
	}
	return ""
}

func labelReader(fn func() string) func() string {
	if fn != nil {
		return fn
	}
	return func() string { return "" }
}

// BuildKindHeader 渲染 Electron KindTabs 大标题字页头（插件 / 技能 / 连接器）与右端工具条。
func BuildKindHeader(st *stateext.HubState, spec KindHeaderSpec) {
	if st == nil {
		return
	}
	r := theme.Reader()
	sig, _ := AcquireHubSignals(st)
	tabs := []struct {
		id    stateext.HubTab
		label func() string
	}{
		{stateext.TabPlugins, labelReader(spec.TabPluginsLabel)},
		{stateext.TabSkills, labelReader(spec.TabSkillsLabel)},
		{stateext.TabConnectors, labelReader(spec.TabConnectorsLabel)},
	}

	boolOf := func(fn func() bool) func() bool {
		return func() bool {
			_ = sig.ActiveTab.Get()
			_ = sig.Rev.Get()
			if fn != nil {
				return fn()
			}
			return false
		}
	}

	ui.Row().Key("market-kind-header").Style(
		s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(theme.Space16), s.Padding(theme.Space20, 0, theme.Space16, 0),
	).Children(func() {
		ui.Row().Key("market-kind-tabs").Style(s.Align(s.Center), s.Gap(theme.Space20), s.NoShrink(true)).Children(func() {
			for _, t := range tabs {
				tab := t
				activeFn := func() bool { return sig.ActiveTab.Get() == tab.id }
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:        "market-kind-tab-" + string(tab.id),
					Label:      tab.label,
					Tone:       primitive.ToneBare,
					Padding:    s.Padding(theme.Space2, 0),
					ExtraStyle: []s.Attr{theme.LivePressMotion()},
					OnClick: func() {
						st.SetTab(tab.id)
						sig.SyncFromState()
						if spec.OnSelectTab != nil {
							spec.OnSelectTab(tab.id)
						}
					},
					Children: func(_ primitive.InteractiveState) {
						ui.Text(tab.label).Style(
							s.FontSize(marketFontDisplay), s.FontWeight(s.Weight(theme.WeightSemibold)),
							theme.StyleOf(r, func(cur theme.Palette) s.Attr {
								return s.Of(
									s.TextColor(cur.InkFaint),
									s.GroupHover(s.TextColor(cur.InkMuted)),
									s.When(activeFn, s.TextColor(cur.Ink)),
									theme.HoverAttr(cur.Animating),
								)
							}),
							s.SingleLine(true),
						)
					},
				})
			}
		})

		ui.Spacer().Style(s.MinWidth(theme.Space8))

		ui.Row().Key("market-kind-trailing").Style(s.Align(s.Center), s.Gap(theme.Space8), s.NoShrink(true)).Children(func() {
			buildSearchField(st, sig, spec)
			ui.Show(boolOf(spec.ShowProject), func() {
				buildProjectScopeButton(st, sig, spec)
			})
			ui.Show(func() bool {
				return spec.OnRefresh != nil && boolOf(spec.ShowRefresh)()
			}, func() {
				action.IconButton(action.IconSpec{
					Key:      "market-refresh",
					Icon:     icons.RefreshCw,
					Label:    labelReader(spec.RefreshLabel),
					Tooltip:  labelReader(spec.RefreshLabel),
					Size:     theme.HeightForm,
					IconSize: 14,
					Radius:   r.Peek().RBtn,
					Tone:     action.IconToneMuted,
					OnClick: func() {
						st.ActionError = ""
						st.ActionNotice = ""
						sig.SyncFromState()
						spec.OnRefresh()
					},
				})
			})
			ui.Show(boolOf(spec.ShowAddSkill), func() {
				buildAddSkillButton(st, sig, spec)
			})
			ui.Show(func() bool {
				return spec.OnAddConnector != nil && boolOf(spec.ShowAddConn)()
			}, func() {
				action.Button(action.ButtonSpec{
					Key:   "market-add-connector",
					Label: labelReader(spec.AddConnectorLabel),
					Icon:  icons.Plus,
					Tone:  action.TonePrimary,
					Size:  action.SizeXL,
					OnClick: func() {
						st.Market.CloseMenu()
						sig.SyncFromState()
						spec.OnAddConnector()
					},
				})
			})
			ui.Show(func() bool {
				_ = sig.ActiveTab.Get()
				_ = sig.Rev.Get()
				if spec.OnUpdateAll == nil || spec.OutdatedCount == nil {
					return false
				}
				return spec.OutdatedCount() > 0
			}, func() {
				action.Button(action.ButtonSpec{
					Key:     "market-update-all",
					Label:   locales.ExtMarketUpdateAll,
					Icon:    icons.Download,
					Tone:    action.ToneAccent,
					Size:    action.SizeXL,
					OnClick: spec.OnUpdateAll,
				})
			})
			ui.Show(func() bool {
				return (spec.OnCreatePlugin != nil || spec.OnPickLocalPlugin != nil) &&
					boolOf(spec.ShowNewPlugin)()
			}, func() {
				buildNewPluginButton(st, sig, spec)
			})
		})
	})
}

func buildSearchField(st *stateext.HubState, sig *HubSignals, spec KindHeaderSpec) {
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	ui.DynamicOn(sig.ActiveTab.Get, func(tab stateext.HubTab) {
		queryPtr := st.QueryPtr(tab)
		focusPtr := st.FocusFieldPtr(tab)
		handlePtr := st.SearchHandleFor(tab)
		focusTag := stateext.SearchFocusTag(tab)
		querySig := sig.QuerySignal(tab)
		focusSig := sig.FocusSignal(tab)
		ui.Watch(focusSig.Get, func(cur, _ string) {
			*focusPtr = cur
		})
		placeholder := labelReader(spec.SearchPlaceholder)

		box := ui.Row().Key("ext-search-box-"+string(tab)).Style(
			s.Width(220), s.Height(theme.HeightLG), s.Padding(0, theme.Space12), s.Gap(theme.Space6),
			s.BorderWidth(1), s.Align(s.Center),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(
					s.Radius(cur.RBtn),
					s.Background(cur.Card.Alpha(theme.Lerp(0.7, 0.55, cur.DarkMix))),
					s.BorderColor(cur.LineSoft),
					s.Hover(s.BorderColor(cur.Line)),
					s.FocusWithin(s.BorderColor(cur.Accent.Alpha(0.55))),
					theme.HoverWithAttr(motion.FieldFocusSpec(), cur.Animating),
				)
			}),
		)
		box.Children(func() {
			ui.Icon(icons.Search).Style(s.Width(13), s.Height(13), s.TextColor(inkFaint), s.NoShrink(true))
			ui.TextInputBase(querySig).
				Placeholder(placeholder).
				OnChange(func() {
					*queryPtr = querySig.Peek()
					sig.Bump()
				}).
				OnTextKey(func(k ui.TextKey) bool {
					if k.Mods == 0 && k.Key == ui.KeyEscape {
						*focusPtr = ""
						focusSig.Set("")
						return true
					}
					return false
				}).
				Key("ext-search-input-"+string(tab)).
				Ref(handlePtr).
				FocusBind(focusSig, focusTag).
				Label(placeholder).
				Style(s.PlaceholderColor(inkFaint), s.FontSize(marketFontLabel), s.TextColor(ink), s.Grow(1), s.MinWidth(0)).
				ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
			ui.Show(func() bool { return querySig.Get() != "" }, func() {
				action.IconButton(action.IconSpec{
					Key:      "ext-search-clear-" + string(tab),
					Icon:     icons.Close,
					Label:    labelReader(spec.ClearSearchLabel),
					Size:     18,
					IconSize: 11,
					Radius:   r.Peek().RSM,
					OnClick: func() {
						*queryPtr = ""
						*focusPtr = focusTag
						querySig.Set("")
						focusSig.Set(focusTag)
						sig.Bump()
					},
				})
			})
		})
	})
}
