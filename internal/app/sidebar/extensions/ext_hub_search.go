// ext_hub_search.go 构造插件市场展开式搜索的实时匹配项、初始推荐列表与选中直达跳转逻辑。
package extensions

import (
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"

	extmarket "plume/internal/app/sidebar/extensions/market"
	stateext "plume/internal/app/state/extensions"
	"plume/internal/app/state/kit"
	coremarket "plume/internal/core/commands/market"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
)

const marketSearchSuggestionLimit = 4

func marketKindForTab(tab stateext.HubTab) coremarket.Kind {
	switch stateext.NormalizeHubTab(tab) {
	case stateext.TabSkills:
		return coremarket.KindSkill
	case stateext.TabConnectors:
		return coremarket.KindConnector
	default:
		return coremarket.KindPlugin
	}
}

func fallbackIconForTab(tab stateext.HubTab) *ui.SVG {
	switch stateext.NormalizeHubTab(tab) {
	case stateext.TabSkills:
		return icons.Sparkles
	case stateext.TabConnectors:
		return icons.Plug
	default:
		return icons.Layers
	}
}

func joinSearchMeta(parts ...string) string {
	var out []string
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, " · ")
}

func resolveSearchItemIcon(st *stateext.HubState, id, name, iconURL string, fallback *ui.SVG) (*ui.SVG, *ui.Bitmap) {
	if bmp := st.Market.IconForEntryOrID(id, "", iconURL); bmp != nil {
		return fallback, bmp
	}
	if svg := st.Market.IconSVGForEntryOrID(id, "", iconURL); svg != nil {
		return svg, nil
	}
	if brand := kit.BrandOfModel(id, name); brand != kit.BrandOther {
		if spec, ok := kit.BrandMarks[brand]; ok && spec.SVG != nil {
			// form.ExpandingSearchItem 仅提供单色 Icon 与位图 Bitmap，命中已知品牌时优先返回矢量 SVG 避免落回粗糙占位图。
			return spec.SVG, nil
		}
	}
	if bmp := extmarket.OfficialPluginBitmapFor(name); bmp != nil {
		return fallback, bmp
	}
	return fallback, nil
}

func buildHubSearchItems(st *stateext.HubState, host HubHost, tab stateext.HubTab) []form.ExpandingSearchItem {
	if st == nil {
		return nil
	}
	normTab := stateext.NormalizeHubTab(tab)
	fallbackIcon := fallbackIconForTab(normTab)
	entries := coremarket.EntriesByKind(st.Market.Catalog.Entries, marketKindForTab(normTab))
	if len(entries) > 0 {
		sorted := append([]coremarket.Entry(nil), entries...)
		sort.Slice(sorted, func(i, j int) bool {
			return strings.ToLower(sorted[i].Name) < strings.ToLower(sorted[j].Name)
		})
		items := make([]form.ExpandingSearchItem, 0, len(sorted))
		for _, e := range sorted {
			icon, bmp := resolveSearchItemIcon(st, e.ID, e.Name, e.IconURL, fallbackIcon)
			items = append(items, form.ExpandingSearchItem{
				ID:       e.ID,
				Title:    e.Name,
				Meta:     joinSearchMeta(e.Author, e.EffectiveCategory()),
				Icon:     icon,
				Bitmap:   bmp,
				Keywords: []string{e.ID, e.Description, e.Author, e.EffectiveCategory()},
			})
		}
		return items
	}

	// 市场目录未就绪或离线空态时，回退至当前页签已安装的本机项目，保证展开浮层始终有可搜索内容。
	switch normTab {
	case stateext.TabSkills:
		list := host.skillResult().Skills
		items := make([]form.ExpandingSearchItem, 0, len(list))
		for _, sk := range list {
			items = append(items, form.ExpandingSearchItem{
				ID:       "local-skill:" + sk.Name,
				Title:    sk.Name,
				Meta:     sk.Description,
				Icon:     fallbackIcon,
				Keywords: []string{sk.Collection, sk.Description},
			})
		}
		return items
	case stateext.TabConnectors:
		list := host.connectors()
		items := make([]form.ExpandingSearchItem, 0, len(list))
		for _, cn := range list {
			name := strings.TrimSpace(cn.Config.Name)
			if name == "" {
				name = cn.Config.ID
			}
			icon, bmp := resolveSearchItemIcon(st, cn.Config.Plugin, name, "", fallbackIcon)
			items = append(items, form.ExpandingSearchItem{
				ID:       "local-conn:" + cn.Config.ID,
				Title:    name,
				Meta:     joinSearchMeta(string(cn.Config.Transport), cn.Config.URL),
				Icon:     icon,
				Bitmap:   bmp,
				Keywords: []string{cn.Config.ID, cn.Config.URL, cn.ExternalLabel},
			})
		}
		return items
	default:
		items := make([]form.ExpandingSearchItem, 0, len(host.Plugins))
		for _, pl := range host.Plugins {
			icon, bmp := resolveSearchItemIcon(st, pl.PluginID, pl.PluginID, "", fallbackIcon)
			items = append(items, form.ExpandingSearchItem{
				ID:       pl.PluginID,
				Title:    pl.PluginID,
				Icon:     icon,
				Bitmap:   bmp,
				Keywords: append([]string{pl.PluginID}, pl.ExtraKeys...),
			})
		}
		return items
	}
}

func buildHubSearchSuggestions(st *stateext.HubState, host HubHost, tab stateext.HubTab) []form.ExpandingSearchItem {
	items := buildHubSearchItems(st, host, tab)
	if len(items) > marketSearchSuggestionLimit {
		return items[:marketSearchSuggestionLimit]
	}
	return items
}

func handleHubSearchSelect(st *stateext.HubState, sig *extmarket.HubSignals, host HubHost, tab stateext.HubTab, item form.ExpandingSearchItem) {
	if st == nil || strings.TrimSpace(item.ID) == "" {
		return
	}
	if entry, ok := resolveDetailEntry(st, host, item.ID); ok {
		st.Market.OpenDetail(entry.ID)
		sig.SyncFromState()
		if host.OnLoadMarketReadme != nil {
			host.OnLoadMarketReadme(entry)
		}
		return
	}
	normTab := stateext.NormalizeHubTab(tab)
	st.SetTab(normTab)
	st.Market.SetFilter(normTab, stateext.FilterInstalled)
	st.SetQuery(normTab, item.Title)
	sig.SyncFromState()
}
