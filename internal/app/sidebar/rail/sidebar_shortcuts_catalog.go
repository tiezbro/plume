// sidebar_shortcuts_catalog.go 汇总侧栏可自定义功能目录、有序进退场槽位同步算法及圆角虚线/落点线/蓄力条矢量绘制。
package rail

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const dashedRectBezierControl = float32(0.55228475)

// sidebarShortcutItem 描述一个可被挂载到双自定义导航入口（顶部胶囊栏 / 快捷列表）的顶层功能入口。
type sidebarShortcutItem struct {
	ID             string
	Title          string
	Description    string
	Tooltip        string
	Icon           *ui.SVG
	BadgeCount     int
	BadgeDanger    bool
	IsBuiltin      bool
	Locked         bool
	NavPlacement   state.RailNavPlacement
	DefaultNavSlot state.RailNavSlot
}

// buildShortcutCatalog 汇总当前全部导航入口：常驻「主页」+ 内置「插件市场」+ 已启用插件注册的动态 RailPages。
func (a *view) buildShortcutCatalog(m locales.Messages) []sidebarShortcutItem {
	extBadge := a.agentRuntime.PendingHooks.PendingCount()
	marketTitle := m.SidebarNavMarketplace()
	items := []sidebarShortcutItem{
		{
			ID:             state.SidebarTopNavHome,
			Title:          m.SidebarNavHome(),
			Description:    m.SidebarNavHomeDesc(),
			Tooltip:        m.SidebarNavHomeTooltip(),
			Icon:           icons.House,
			IsBuiltin:      true,
			Locked:         true,
			NavPlacement:   state.RailNavPlacementTopBar,
			DefaultNavSlot: state.RailNavSlotTopBar,
		},
		{
			ID:           state.SidebarShortcutExtensions,
			Title:        marketTitle,
			Description:  m.SidebarNavMarketplaceDesc(),
			Tooltip:      marketTitle,
			Icon:         icons.Puzzle,
			BadgeCount:   extBadge,
			BadgeDanger:  true,
			IsBuiltin:    true,
			NavPlacement: state.RailNavPlacementAny,
		},
	}
	if a.host.RailPages == nil {
		return items
	}
	seen := map[string]struct{}{
		state.SidebarTopNavHome:         {},
		state.SidebarShortcutExtensions: {},
	}
	for _, spec := range a.host.RailPages(m) {
		id := strings.TrimSpace(spec.ID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		title, tip := shortcutTitleFor(m, id, spec.Title, spec.Tooltip)
		ic := spec.Icon
		if ic == nil {
			ic = icons.Layers
		}
		items = append(items, sidebarShortcutItem{
			ID:             id,
			Title:          title,
			Description:    shortcutDescriptionFor(m, id, title, tip),
			Tooltip:        tip,
			Icon:           ic,
			BadgeCount:     spec.BadgeCount,
			BadgeDanger:    true,
			NavPlacement:   state.NormalizedRailNavPlacement(spec.NavPlacement),
			DefaultNavSlot: spec.DefaultNavSlot,
		})
	}
	return items
}

func isEnglishMessages(m locales.Messages) bool {
	return strings.HasPrefix(m.MenuAboutApp(), "About")
}

func shortcutTitleFor(m locales.Messages, id, rawTitle, rawTip string) (title, tip string) {
	title = strings.TrimSpace(rawTitle)
	tip = strings.TrimSpace(rawTip)
	tipSameAsTitle := tip == "" || tip == title
	switch id {
	case state.SidebarShortcutScheduled:
		title = m.EnvSectionWakeups()
	case state.SidebarShortcutGallery:
		title = m.GalleryPageTitle()
	case state.SidebarShortcutPullRequests:
		title = m.PrPageTitle()
	case state.SidebarShortcutSSH:
		// 英文态统一映射为 locales.SshRailTitle，中文态保留清单原有标题（如 "SSH"）以免破坏既有侧栏断言。
		if isEnglishMessages(m) || title == "" {
			title = m.SshRailTitle()
		}
	}
	if title == "" {
		title = id
	}
	if tipSameAsTitle {
		tip = title
	}
	return title, tip
}

func shortcutDescriptionFor(m locales.Messages, id, title, tip string) string {
	switch id {
	case state.SidebarShortcutScheduled:
		return m.SidebarNavScheduledDesc()
	case state.SidebarShortcutGallery:
		return m.SidebarNavGalleryDesc()
	case state.SidebarShortcutPullRequests:
		return m.SidebarNavPullRequestsDesc()
	case state.SidebarShortcutSSH:
		return m.SidebarNavSSHDesc()
	default:
		if tip != "" && tip != title {
			return tip
		}
		return m.SidebarNavPluginDesc()
	}
}

// resolveDualNavPinned 解析双自定义导航入口（入口一顶部胶囊栏 + 入口二快捷列表）的最终可见条目，
// 严格落实插件声明的唯一入口位置约束（NavPlacement）、默认落点（DefaultNavSlot）与双入口全局互斥去重。
func (a *view) resolveDualNavPinned(catalog []sidebarShortcutItem) (topNav, shortcuts []sidebarShortcutItem) {
	byID := make(map[string]sidebarShortcutItem, len(catalog))
	for _, item := range catalog {
		byID[item.ID] = item
	}

	topIDs := a.prefs.ResolvedSidebarTopNav()
	listIDs := a.prefs.ResolvedSidebarShortcuts()
	listExplicit := make(map[string]struct{}, len(listIDs))
	for _, id := range listIDs {
		listExplicit[id] = struct{}{}
	}

	topSeen := make(map[string]struct{}, len(topIDs)+2)
	if home, ok := byID[state.SidebarTopNavHome]; ok {
		topNav = append(topNav, home)
		topSeen[home.ID] = struct{}{}
	}
	for _, id := range topIDs {
		if _, dup := topSeen[id]; dup {
			continue
		}
		item, ok := byID[id]
		if !ok || !item.NavPlacement.AllowsSlot(state.RailNavSlotTopBar) {
			continue
		}
		topSeen[id] = struct{}{}
		topNav = append(topNav, item)
	}
	if a.prefs.SidebarTopNav == nil {
		for _, item := range catalog {
			if _, dup := topSeen[item.ID]; dup {
				continue
			}
			if _, inList := listExplicit[item.ID]; inList && item.NavPlacement != state.RailNavPlacementTopBar {
				continue
			}
			if state.EffectiveRailNavDefaultSlot(item.NavPlacement, item.DefaultNavSlot) == state.RailNavSlotTopBar {
				topSeen[item.ID] = struct{}{}
				topNav = append(topNav, item)
			}
		}
	}

	listSeen := make(map[string]struct{}, len(listIDs)+2)
	for _, id := range listIDs {
		if _, inTop := topSeen[id]; inTop {
			continue
		}
		if _, dup := listSeen[id]; dup {
			continue
		}
		item, ok := byID[id]
		if !ok || !item.NavPlacement.AllowsSlot(state.RailNavSlotShortcutList) {
			continue
		}
		listSeen[id] = struct{}{}
		shortcuts = append(shortcuts, item)
	}
	if a.prefs.SidebarShortcuts == nil {
		for _, item := range catalog {
			if _, inTop := topSeen[item.ID]; inTop {
				continue
			}
			if _, dup := listSeen[item.ID]; dup {
				continue
			}
			if state.EffectiveRailNavDefaultSlot(item.NavPlacement, item.DefaultNavSlot) == state.RailNavSlotShortcutList {
				listSeen[item.ID] = struct{}{}
				shortcuts = append(shortcuts, item)
			}
		}
	}
	return topNav, shortcuts
}

func (a *view) resolvedPinnedShortcuts(catalog []sidebarShortcutItem) []sidebarShortcutItem {
	_, shortcuts := a.resolveDualNavPinned(catalog)
	return shortcuts
}

func (a *view) isHomeActive() bool {
	return a.mainWin.ActivePluginRailPage == "" && !a.agentRuntime.SidebarNav.IsExtensions()
}

func (a *view) isShortcutActive(id string) bool {
	if a.settings.SettingsOpen {
		return false
	}
	page := a.mainWin.ActivePluginRailPage
	if id == state.SidebarShortcutExtensions {
		return page == "" && a.agentRuntime.SidebarNav.IsExtensions()
	}
	return page == id
}

func (a *view) isTopNavItemActive(id string) bool {
	if id == state.SidebarTopNavHome {
		return a.isHomeActive()
	}
	return a.isShortcutActive(id)
}

func (a *view) activeTopNavID() string {
	page := a.mainWin.ActivePluginRailPage
	switch {
	case a.isHomeActive():
		return state.SidebarTopNavHome
	case page != "":
		return page
	case a.agentRuntime.SidebarNav.IsExtensions():
		return state.SidebarShortcutExtensions
	default:
		return ""
	}
}

// drawTopNavVerticalDropLine 绘制顶部横向胶囊导航拖拽重排时的竖向落点指示线。
func drawTopNavVerticalDropLine(key string, r ui.Reader[theme.Palette]) {
	box := ui.Box().Key(key).Style(s.Width(6), s.Height(30), s.NoShrink(true)).IgnoreInput(true)
	box.Draw(func(painter *ui.Painter, rect ui.Rect) {
		if rect.H <= 8 {
			return
		}
		col := r.Peek().Accent
		cx := rect.X + rect.W/2
		painter.Fill(ui.Rect{X: cx - 1, Y: rect.Y + 4, W: 2, H: rect.H - 8}, col, 1)
		painter.Fill(ui.Rect{X: cx - 2.5, Y: rect.Y + 2, W: 5, H: 5}, col, 2.5)
		painter.Fill(ui.Rect{X: cx - 2.5, Y: rect.Y + rect.H - 7, W: 5, H: 5}, col, 2.5)
	})
	theme.RepaintOn(box, r)
}

// syncShortcutOrderTrack 计算兼顾「新增从 0 展开」「移出原地收拢」「拖拽即时重排」的稳定渲染序列。
// 所有 catalog 项均常驻其 Collapse 槽位（收起时 0px 零渲染开销），确保新增项能从 grow=0 平滑展开，
// 刚移出项在退场动画结束前留在原位原地收拢，而不会先跳到末尾再消失。
func syncShortcutOrderTrack(prev []string, pinnedIDs []string, catalog []sidebarShortcutItem, leaving map[string]bool) []string {
	catSet := make(map[string]struct{}, len(catalog))
	for _, it := range catalog {
		if it.ID == state.SidebarTopNavHome {
			continue
		}
		catSet[it.ID] = struct{}{}
	}
	pinnedSet := make(map[string]struct{}, len(pinnedIDs))
	for _, id := range pinnedIDs {
		if id == state.SidebarTopNavHome {
			continue
		}
		pinnedSet[id] = struct{}{}
	}
	if len(prev) == 0 {
		out := make([]string, 0, len(catalog))
		out = append(out, pinnedIDs...)
		for _, it := range catalog {
			if it.ID == state.SidebarTopNavHome {
				continue
			}
			if _, ok := pinnedSet[it.ID]; !ok {
				out = append(out, it.ID)
			}
		}
		return out
	}

	// 将活跃 pinned 项按最新 pinnedIDs 顺序填入，同时保留仍在退场动画中的原位离开项，
	// 已经完全收起（不在 pinned 且不在 leaving）的隐身项归入末尾待命。
	out := make([]string, 0, len(catalog))
	seen := make(map[string]struct{}, len(catalog))
	pinIdx := 0
	for _, id := range prev {
		if _, exists := catSet[id]; !exists {
			continue
		}
		if _, isPinned := pinnedSet[id]; isPinned {
			if pinIdx < len(pinnedIDs) {
				nextID := pinnedIDs[pinIdx]
				pinIdx++
				if _, dup := seen[nextID]; !dup {
					seen[nextID] = struct{}{}
					out = append(out, nextID)
				}
			}
			continue
		}
		if leaving[id] {
			if _, dup := seen[id]; !dup {
				seen[id] = struct{}{}
				out = append(out, id)
			}
		}
	}
	for pinIdx < len(pinnedIDs) {
		id := pinnedIDs[pinIdx]
		pinIdx++
		if _, dup := seen[id]; !dup {
			seen[id] = struct{}{}
			out = append(out, id)
		}
	}
	for _, it := range catalog {
		if it.ID == state.SidebarTopNavHome {
			continue
		}
		if _, dup := seen[it.ID]; !dup {
			seen[it.ID] = struct{}{}
			out = append(out, it.ID)
		}
	}
	if slices.Equal(prev, out) {
		return prev
	}
	return out
}

// roundedRectPath 构造内缩 0.75px 的平滑圆角闭合路径，严格贴合胶囊与圆角按钮轮廓。
func roundedRectPath(r ui.Rect, radius float32) *ui.Path {
	x, y := r.X+0.75, r.Y+0.75
	w, h := max(float32(1), r.W-1.5), max(float32(1), r.H-1.5)
	rad := min(radius, min(w, h)/2)
	k, x1, y1 := rad*dashedRectBezierControl, x+w, y+h
	p := &ui.Path{}
	p.MoveTo(x+rad, y)
	p.LineTo(x1-rad, y)
	p.CubeTo(x1-rad+k, y, x1, y+rad-k, x1, y+rad)
	p.LineTo(x1, y1-rad)
	p.CubeTo(x1, y1-rad+k, x1-rad+k, y1, x1-rad, y1)
	p.LineTo(x+rad, y1)
	p.CubeTo(x+rad-k, y1, x, y1-rad+k, x, y1-rad)
	p.LineTo(x, y+rad)
	p.CubeTo(x, y+rad-k, x+rad-k, y, x+rad, y)
	p.Close()
	return p
}

// drawShortcutDropLine 绘制带两端细圆锚点的拖拽插入线，提升排序落点的清晰度与精致感。
func drawShortcutDropLine(key string, r ui.Reader[theme.Palette]) {
	box := ui.Box().Key(key).Style(s.Width(s.Fill), s.Height(6), s.NoShrink(true)).IgnoreInput(true)
	box.Draw(func(painter *ui.Painter, rect ui.Rect) {
		if rect.W <= 8 {
			return
		}
		col := r.Peek().Accent
		cy := rect.Y + rect.H/2
		painter.Fill(ui.Rect{X: rect.X + 4, Y: cy - 1, W: rect.W - 8, H: 2}, col, 1)
		painter.Fill(ui.Rect{X: rect.X + 2, Y: cy - 2.5, W: 5, H: 5}, col, 2.5)
		painter.Fill(ui.Rect{X: rect.X + rect.W - 7, Y: cy - 2.5, W: 5, H: 5}, col, 2.5)
	})
	theme.RepaintOn(box, r)
}

// drawLongPressRingOverlay 在长按蓄力超过 100ms 时绘制严格贴合按钮圆角轮廓的柔和微描边与极轻内晕，彻底取代突兀底部黑杠。
func drawLongPressRingOverlay(painter *ui.Painter, r ui.Rect, radius, progress float32, col s.Color) {
	if progress <= 0.01 || r.W <= 6 || r.H <= 6 {
		return
	}
	prog := min(float32(1), progress)
	rad := min(radius, min(r.W, r.H)/2)
	painter.Fill(r, col.Alpha(0.06*prog), rad)
	painter.StrokePath(roundedRectPath(r, rad), 1.25, col.Alpha(0.16+0.26*prog))
}
