// market_chrome.go 实现 Electron 1:1 风格的「插件市场」窗口顶行面包屑、
// 大标题字分类页头（插件 / 技能 / 连接器）与每页签独立的响应式搜索框。
package market

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateext "plume/internal/app/state/extensions"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// 插件市场字阶（主分类页签对齐全站独立页 FontH1=20，详情标题=21，正文=14，辅助=13，说明=12）。
const (
	marketFontDisplay       float32 = theme.FontH1
	marketFontHeading       float32 = 21
	marketFontLabel         float32 = theme.FontTitle
	marketFontDetail        float32 = theme.FontControl
	marketFontCaption       float32 = theme.FontCaption
	marketPrimaryActionMinW float32 = 132
)

// KindHeaderSpec 配置「插件市场」页头的三类文案、展开式搜索索引、浅色胶囊连体按钮组动作与响应式读源。
type KindHeaderSpec struct {
	TabPluginsLabel    func() string
	TabSkillsLabel     func() string
	TabConnectorsLabel func() string
	SearchPlaceholder  func() string
	ClearSearchLabel   func() string
	AddSkillLabel      func() string
	AddConnectorLabel  func() string
	PersonalLabel      func() string
	ProjectsLabel      func() string
	WriteSkillLabel    func() string
	WriteSkillDetail   func() string
	OpenSkillDirLabel  func() string
	OpenSkillDirDetail func() string

	Projects          func() []stateext.ProjectOption
	LoadingCatalog    bool
	ShowProject       func() bool
	ShowAddSkill      func() bool
	ShowAddConn       func() bool
	ShowNewPlugin     func() bool
	OutdatedCount     func() int
	SearchItems       func(tab stateext.HubTab) []form.ExpandingSearchItem
	SearchSuggestions func(tab stateext.HubTab) []form.ExpandingSearchItem

	OnSelectTab             func(tab stateext.HubTab)
	OnSelectSearchItem      func(tab stateext.HubTab, item form.ExpandingSearchItem)
	OnSelectProject         func(path string)
	OnWriteSkill            func()
	OnOpenSkillDir          func()
	OnAddConnector          func()
	OnToggleConnectorFilter func()
	OnCreatePlugin          func()
	OnPickLocalPlugin       func()
	OnUpdateAll             func()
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

// BuildKindHeader 渲染一级大标题滑动 Tabs（插件 / 技能 / 连接器）与右端零跳动 Arc 两件套（展开式搜索正圆 + 浅色全圆角胶囊连体按钮组）。
func BuildKindHeader(st *stateext.HubState, spec KindHeaderSpec) {
	if st == nil {
		return
	}
	sig, _ := AcquireHubSignals(st)
	tabItems := []form.TabItem{
		{ID: string(stateext.TabPlugins), Key: "market-kind-tab-" + string(stateext.TabPlugins), Label: labelReader(spec.TabPluginsLabel)},
		{ID: string(stateext.TabSkills), Key: "market-kind-tab-" + string(stateext.TabSkills), Label: labelReader(spec.TabSkillsLabel)},
		{ID: string(stateext.TabConnectors), Key: "market-kind-tab-" + string(stateext.TabConnectors), Label: labelReader(spec.TabConnectorsLabel)},
	}

	ui.Row().Key("market-kind-header").Style(
		s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space16), s.Padding(theme.Space20, 0, theme.Space16, 0),
	).Children(func() {
		form.TabStrip(form.TabStripSpec{
			Key:        "market-kind-tabs",
			Variant:    form.TabVariantUnderline,
			Items:      tabItems,
			FontSize:   marketFontDisplay,
			FontWeight: theme.WeightSemibold,
			Gap:        theme.Space20,
			ActiveID:   func() string { return string(sig.ActiveTab.Get()) },
			OnSelect: func(id string) {
				next := stateext.NormalizeHubTab(stateext.HubTab(id))
				st.SetTab(next)
				sig.SyncFromState()
				if spec.OnSelectTab != nil {
					spec.OnSelectTab(next)
				}
			},
		})

		ui.Spacer().Style(s.MinWidth(theme.Space8))

		// 右侧工具条采用两件套右端锚定布局（ExpandingSearch 向左生长至 Spacer 留白区 + 固定宽浅色胶囊 ButtonGroup），
		// 任意页签、筛选态切换与搜索框展开/收起下按钮组几何坐标与高度零漂移；刷新改由重进页面静默增量校验承担。
		ui.Row().Key("market-kind-trailing").Style(s.Align(s.Center), s.Gap(theme.Space8), s.NoShrink(true)).Children(func() {
			buildExpandingSearchField(st, sig, spec)
			buildKindActionButtonGroup(st, sig, spec)
		})
	})
}

const marketExpandingSearchFocusTag = "market-expanding-search"

func buildExpandingSearchField(st *stateext.HubState, sig *HubSignals, spec KindHeaderSpec) {
	placeholder := func() string {
		_ = sig.ActiveTab.Get()
		return readLabel(spec.SearchPlaceholder)
	}
	initTab := sig.ActiveTab.Peek()
	activeQuerySig := ui.NewSignal(sig.QuerySignal(initTab).Peek())
	initFocus := ""
	if sig.FocusSignal(initTab).Peek() == stateext.SearchFocusTag(initTab) {
		initFocus = marketExpandingSearchFocusTag
	}
	activeFocusSig := ui.NewSignal(initFocus)
	var (
		activeInputEl ui.Element
		syncing       bool
	)

	syncTabHandle := func(tab stateext.HubTab, el ui.Element) {
		if h := st.SearchHandleFor(tab); h != nil {
			*h = el
		}
	}

	// 跨页签切换时外壳不重建，将目标页签的独立查询词与焦点平滑同步到桥接信号，三类搜索互不串扰。
	firstTabWatch := true
	ui.Watch(sig.ActiveTab.Get, func(tab, prev stateext.HubTab) {
		if firstTabWatch {
			firstTabWatch = false
			return
		}
		syncing = true
		if prev != "" && prev != tab {
			syncTabHandle(prev, ui.Element{})
		}
		syncTabHandle(tab, activeInputEl)
		activeQuerySig.Set(sig.QuerySignal(tab).Peek())
		if sig.FocusSignal(tab).Peek() == stateext.SearchFocusTag(tab) {
			activeFocusSig.Set(marketExpandingSearchFocusTag)
		} else {
			activeFocusSig.Set("")
		}
		syncing = false
	})

	// 同步外部代码（如状态恢复、快捷键或测试）写入当前页签查询词与焦点信号的变更。
	firstExtQ := true
	ui.Watch(func() string {
		return sig.QuerySignal(sig.ActiveTab.Get()).Get()
	}, func(q, _ string) {
		if firstExtQ {
			firstExtQ = false
			return
		}
		if syncing || activeQuerySig.Peek() == q {
			return
		}
		syncing = true
		activeQuerySig.Set(q)
		syncing = false
	})

	firstExtF := true
	ui.Watch(func() string {
		tab := sig.ActiveTab.Get()
		return sig.FocusSignal(tab).Get()
	}, func(tag, _ string) {
		if firstExtF {
			firstExtF = false
			return
		}
		if syncing {
			return
		}
		tab := sig.ActiveTab.Peek()
		want := ""
		if tag == stateext.SearchFocusTag(tab) {
			want = marketExpandingSearchFocusTag
		}
		if activeFocusSig.Peek() == want {
			return
		}
		syncing = true
		activeFocusSig.Set(want)
		syncing = false
	})

	firstLocalF := true
	ui.Watch(activeFocusSig.Get, func(tag, _ string) {
		if firstLocalF {
			firstLocalF = false
			return
		}
		if syncing {
			return
		}
		tab := sig.ActiveTab.Peek()
		mapped := ""
		if tag == marketExpandingSearchFocusTag {
			mapped = stateext.SearchFocusTag(tab)
		}
		syncing = true
		*st.FocusFieldPtr(tab) = mapped
		sig.FocusSignal(tab).Set(mapped)
		syncing = false
	})

	form.ExpandingSearch(form.ExpandingSearchSpec{
		Key:                   "ext-search-box",
		InputKey:              "ext-search-input",
		ClearKey:              "ext-search-clear",
		Query:                 activeQuerySig,
		Label:                 placeholder,
		Placeholder:           placeholder,
		ClearLabel:            labelReader(spec.ClearSearchLabel),
		SuggestionsTitle:      locales.AskUserRecommendedBadge,
		EmptyTitle:            locales.ExtMarketNoMatchTitle,
		Height:                theme.HeightLG,
		ExpandedWidth:         256,
		MaxResults:            5,
		FocusSignal:           activeFocusSig,
		FocusTag:              marketExpandingSearchFocusTag,
		PreserveQueryOnEscape: true,
		Items: func() []form.ExpandingSearchItem {
			tab := sig.ActiveTab.Get()
			_ = sig.Rev.Get()
			if spec.SearchItems != nil {
				return spec.SearchItems(tab)
			}
			return nil
		},
		Suggestions: func() []form.ExpandingSearchItem {
			tab := sig.ActiveTab.Get()
			_ = sig.Rev.Get()
			if spec.SearchSuggestions != nil {
				return spec.SearchSuggestions(tab)
			}
			return nil
		},
		OnInputElement: func(el ui.Element) {
			activeInputEl = el
			syncTabHandle(sig.ActiveTab.Peek(), el)
		},
		OnChange: func(v string) {
			if syncing {
				return
			}
			tab := sig.ActiveTab.Peek()
			syncing = true
			*st.QueryPtr(tab) = v
			sig.QuerySignal(tab).Set(v)
			sig.Bump()
			syncing = false
		},
		OnSelect: func(item form.ExpandingSearchItem) {
			tab := sig.ActiveTab.Peek()
			if spec.OnSelectSearchItem != nil {
				spec.OnSelectSearchItem(tab, item)
			}
		},
	})
}
