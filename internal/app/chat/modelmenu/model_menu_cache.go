// model_menu_cache.go 提供模型目录衍生元数据缓存与模型菜单列表虚拟化布局计算。
package modelmenu

import (
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/ui/atoms/layout/viewport"
)

const (
	modelMenuFavHeadHeight     float32 = 26
	modelMenuSectionHeadHeight float32 = 24
	modelMenuRowGap            float32 = 2
	modelMenuOverscan          float32 = 56
)

// ensureModelMenuCache 校验并在主窗激活窗格的模型目录变化时重建派生元数据。
func (a *view) ensureModelMenuCache() *state.ModelMenuCache {
	return a.ensureModelMenuCacheFor(a.app.ActivePaneScope())
}

// ensureModelMenuCacheFor 校验并在模型目录变化时重建指定窗格的派生元数据，由索引持有品牌与搜索词。
// 除综合世代号（含窗格 Gen 与跨窗 ModelCatalogGen）外还核对切片首址、长度与首尾 id，确保单测直接改写 a.Models 时也会自动失效重建。
func (a *view) ensureModelMenuCacheFor(ps *state.PaneScope) *state.ModelMenuCache {
	if ps == nil {
		ps = a.app.ActivePaneScope()
	}
	models := a.app.Models
	var ptr *state.ComposerModel
	var firstID, lastID string
	n := len(models)
	if n > 0 {
		ptr = &models[0]
		firstID = models[0].Id
		lastID = models[n-1].Id
	}
	// 因为模型目录刷新仅递增 App.ModelCatalogGen，所以必须与窗格 Gen 混合校验，保证所有窗格缓存立即失效。
	gen := kit.FnvMixUint64(ps.ModelMenu.Gen, a.app.ModelCatalogGen)
	c := &ps.ModelMenu.Cache
	if c.Valid && c.Gen == gen && c.Count == n && c.Ptr == ptr && c.FirstID == firstID && c.LastID == lastID {
		return c
	}

	c.Valid = true
	c.Gen = gen
	c.Ptr = ptr
	c.Count = n
	c.FirstID = firstID
	c.LastID = lastID

	groups := make([]state.ModelGroup, 0, 8)
	byProvider := make(map[string]int, 8)
	seenName := make(map[string]string, n)
	clashes := make(map[string]bool)
	seenHouse := make(map[kit.ModelBrand]bool, 8)
	houses := make([]kit.ModelBrand, 0, 8)
	hasOther := false
	indexMap := make(map[string]int, n)

	c.Search = make([]state.ModelSearchEntry, n)
	for i, m := range models {
		brand := kit.BrandOfModel(m.ModelID, m.Name)
		c.Search[i] = state.ModelSearchEntry{
			Brand:       brand,
			LowerName:   kit.TrackModelName(seenName, clashes, m.Name, m.Provider),
			NormName:    kit.NormalizeModelSearch(m.Name),
			NormModelID: kit.NormalizeModelSearch(m.ModelID),
		}
		indexMap[m.Id] = i

		if gi, ok := byProvider[m.Provider]; ok {
			groups[gi].Models = append(groups[gi].Models, i)
		} else {
			byProvider[m.Provider] = len(groups)
			groups = append(groups, state.ModelGroup{
				Provider:     m.Provider,
				NormProvider: kit.NormalizeModelSearch(m.Provider),
				Models:       []int{i},
			})
		}

		if !seenHouse[brand] {
			seenHouse[brand] = true
			if brand == kit.BrandOther {
				hasOther = true
			} else {
				houses = append(houses, brand)
			}
		}
	}
	if hasOther {
		houses = append(houses, kit.BrandOther)
	}

	byHouse := make(map[kit.ModelBrand][]state.ModelGroup, len(houses))
	for _, h := range houses {
		var filtered []state.ModelGroup
		for _, g := range groups {
			var matched []int
			for _, idx := range g.Models {
				if c.Search[idx].Brand == h {
					matched = append(matched, idx)
				}
			}
			if len(matched) > 0 {
				filtered = append(filtered, state.ModelGroup{
					Provider:     g.Provider,
					NormProvider: g.NormProvider,
					Models:       matched,
				})
			}
		}
		byHouse[h] = filtered
	}

	c.Groups = groups
	c.Clashes = clashes
	c.Houses = houses
	c.ByHouse = byHouse
	c.IndexMap = indexMap
	return c
}

// favouriteIndicesFromMap 利用缓存的 id→下标映射提取收藏列表，避免未过滤场景每帧新建临时 map。
func favouriteIndicesFromMap(indexMap map[string]int, starred []string) []int {
	if len(starred) == 0 || len(indexMap) == 0 {
		return nil
	}
	rows := make([]int, 0, len(starred))
	for _, id := range starred {
		if idx, ok := indexMap[id]; ok {
			rows = append(rows, idx)
		}
	}
	return rows
}

func clampModelMenuActive(active, count int) int {
	if count <= 0 {
		return -1
	}
	if active < 0 {
		return 0
	}
	if active >= count {
		return count - 1
	}
	return active
}

// modelMenuFlatItem 描述模型菜单虚拟列表中的一条可绘制项（分组头或模型行）及其确定几何位置。
type modelMenuFlatItem struct {
	isHead     bool
	sectionIdx int
	folded     bool
	modelIndex int
	flatIdx    int
	top        float32
	height     float32
	topGap     float32
}

// modelMenuLayout 保存当前模型菜单扁平化后的虚拟列表几何与可达模型索引。
type modelMenuLayout struct {
	items        []modelMenuFlatItem
	reachable    []int
	activeToItem []int // flatIdx -> items 下标
	totalH       float32
}

func buildModelMenuLayout(sections []modelMenuSection, opened func(modelMenuSection) bool) modelMenuLayout {
	capItems := len(sections)
	capRows := 0
	for _, s := range sections {
		if opened(s) {
			capItems += len(s.models)
			capRows += len(s.models)
		}
	}
	out := modelMenuLayout{
		items:        make([]modelMenuFlatItem, 0, capItems),
		reachable:    make([]int, 0, capRows),
		activeToItem: make([]int, 0, capRows),
	}
	var y float32
	for si, section := range sections {
		folded := !opened(section)
		headH := modelMenuSectionHeadHeight
		if !section.foldable {
			headH = modelMenuFavHeadHeight
		}
		out.items = append(out.items, modelMenuFlatItem{
			isHead:     true,
			sectionIdx: si,
			folded:     folded,
			flatIdx:    -1,
			top:        y,
			height:     headH,
		})
		y += headH
		if folded {
			continue
		}
		for offset, modelIndex := range section.models {
			gap := float32(0)
			if offset > 0 {
				gap = modelMenuRowGap
				y += gap
			}
			flatIdx := len(out.reachable)
			itemIdx := len(out.items)
			out.reachable = append(out.reachable, modelIndex)
			out.activeToItem = append(out.activeToItem, itemIdx)
			out.items = append(out.items, modelMenuFlatItem{
				sectionIdx: si,
				modelIndex: modelIndex,
				flatIdx:    flatIdx,
				top:        y,
				height:     modelMenuRowHeight,
				topGap:     gap,
			})
			y += modelMenuRowHeight
		}
	}
	out.totalH = y
	return out
}

func modelMenuViewportHeight(cardH float32, searchable bool) float32 {
	if cardH > 60 {
		overhead := float32(14)
		if searchable {
			// 卡片上下边框 2 + 搜索头 34 + 搜索底线 1 + 滚动区上下外边距 12 = 49。
			overhead = 49
		}
		if h := cardH - overhead; h > 20 {
			return h
		}
	}
	if searchable {
		return modelMenuMaxHeight - 49
	}
	return modelMenuMaxHeight - 14
}

// scrollModelMenuActiveIntoView 按虚拟列表几何直接把键盘高亮行滚入视口，使离屏行无需先挂载也能精确滚动。
func (a *view) scrollModelMenuActiveIntoView(ps *state.PaneScope, layout modelMenuLayout, viewH float32) {
	if ps == nil || !ps.ModelMenu.Keyed || len(layout.reachable) == 0 {
		return
	}
	active := clampModelMenuActive(ps.ModelMenu.Active, len(layout.reachable))
	if active < 0 || active >= len(layout.activeToItem) {
		return
	}
	scroll := kit.EnsureScroll(&ps.ModelMenu.Scroll)
	item := layout.items[layout.activeToItem[active]]
	targetY := viewport.ScrollOffsetForRow(item.top, item.top+item.height, scroll.Y(), viewH, layout.totalH)
	scroll.ScrollTo(0, targetY)
}
