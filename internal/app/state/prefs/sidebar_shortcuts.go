// sidebar_shortcuts.go 定义侧栏双自定义导航入口（顶部横向胶囊栏 + 新对话下方快捷列表）ID 常量、默认值、全局互斥与排序逻辑。
package prefs

import (
	"slices"
	"strings"
)

const (
	// SidebarTopNavHome 是顶部横向胶囊导航栏常驻置首的「对话主页」固定标识（不可移出）。
	SidebarTopNavHome = "home"
	// SidebarShortcutExtensions 是侧栏「插件市场 / 扩展」快捷入口的固定标识。
	SidebarShortcutExtensions = "extensions"
	// SidebarShortcutScheduled 是内置定时任务独立页的规范快捷标识。
	SidebarShortcutScheduled = "ext:plume.scheduled:scheduled"
	// SidebarShortcutGallery 是内置画廊独立页的规范快捷标识。
	SidebarShortcutGallery = "ext:plume.image:gallery"
	// SidebarShortcutSSH 是内置 SSH 主机独立页的规范快捷标识。
	SidebarShortcutSSH = "ext:plume.ssh:ssh"
	// SidebarShortcutPullRequests 是内置拉取请求独立页的规范快捷标识。
	SidebarShortcutPullRequests = "ext:plume.pull-requests:pull-requests"

	// SidebarNavSlotTopBar 表示第一自定义导航入口（新对话上方横向胶囊导航栏）。
	SidebarNavSlotTopBar = "top_bar"
	// SidebarNavSlotShortcutList 表示第二自定义导航入口（新对话下方纵向快捷列表）。
	SidebarNavSlotShortcutList = "shortcut_list"

	// SidebarTopNavMaxVisible 是顶部横向胶囊导航栏默认直出最大项数（同时受实时侧栏宽度动态约束）。
	SidebarTopNavMaxVisible = 5
	// SidebarShortcutMaxVisible 是新对话下方快捷列表非编辑态最大直出项数，超出项自动收纳至「更多」菜单。
	SidebarShortcutMaxVisible = 4
)

// DefaultSidebarTopNav 返回未自定义时「新对话」上方横向胶囊导航栏默认展示的 3 个高频入口。
func DefaultSidebarTopNav() []string {
	return []string{
		SidebarTopNavHome,
		SidebarShortcutScheduled,
		SidebarShortcutSSH,
	}
}

// DefaultSidebarShortcuts 返回未自定义时「新对话」下方快捷列表默认展示的入口顺序（与顶部导航零重复）。
func DefaultSidebarShortcuts() []string {
	return []string{
		SidebarShortcutExtensions,
		SidebarShortcutGallery,
	}
}

// canonicalizeSidebarNavID 在加载归一化边界将历史持久化到 preferences.json 的 4 个裸 ID 一次性映射为规范 ext:<pluginID>:<slotID>。
func canonicalizeSidebarNavID(raw string) string {
	id := strings.TrimSpace(raw)
	switch id {
	case "scheduled":
		return SidebarShortcutScheduled
	case "gallery":
		return SidebarShortcutGallery
	case "ssh":
		return SidebarShortcutSSH
	case "pull-requests":
		return SidebarShortcutPullRequests
	default:
		return id
	}
}

func normalizeShortcutIDs(ids []string) []string {
	if len(ids) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, raw := range ids {
		id := canonicalizeSidebarNavID(raw)
		if id == "" || id == SidebarTopNavHome {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func normalizeTopNavIDs(ids []string) []string {
	out := make([]string, 0, len(ids)+1)
	out = append(out, SidebarTopNavHome)
	seen := map[string]struct{}{SidebarTopNavHome: {}}
	for _, raw := range ids {
		id := canonicalizeSidebarNavID(raw)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func filterOutIDs(ids, exclude []string) []string {
	if len(ids) == 0 || len(exclude) == 0 {
		return ids
	}
	ban := make(map[string]struct{}, len(exclude))
	for _, id := range exclude {
		ban[id] = struct{}{}
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if _, skip := ban[id]; !skip {
			out = append(out, id)
		}
	}
	return out
}

// ResolvedSidebarTopNav 返回生效的顶部横向胶囊导航栏 ID 顺序（永远保证 home 位于首位且与自定义快捷列表互斥去重）。
func (p Preferences) ResolvedSidebarTopNav() []string {
	if p.SidebarTopNav != nil {
		return normalizeTopNavIDs(*p.SidebarTopNav)
	}
	base := DefaultSidebarTopNav()
	if p.SidebarShortcuts != nil {
		// 兼容旧版偏好迁移：用户此前已手动放到快捷列表的条目不再重复出现在默认顶部导航中。
		base = normalizeTopNavIDs(filterOutIDs(base, normalizeShortcutIDs(*p.SidebarShortcuts)))
	}
	return base
}

// ResolvedSidebarShortcuts 返回生效的新对话下方快捷入口 ID 顺序：
// nil 表示从未自定义（自动采用默认集合并剔除顶部导航已有项），非 nil 空切片表示用户主动全部移出。
func (p Preferences) ResolvedSidebarShortcuts() []string {
	topNav := p.ResolvedSidebarTopNav()
	if p.SidebarShortcuts == nil {
		return filterOutIDs(DefaultSidebarShortcuts(), topNav)
	}
	return filterOutIDs(normalizeShortcutIDs(*p.SidebarShortcuts), topNav)
}

// HasCustomSidebarTopNav 报告顶部横向胶囊导航栏是否偏离默认集合。
func (p Preferences) HasCustomSidebarTopNav() bool {
	if p.SidebarTopNav == nil {
		return false
	}
	return !slices.Equal(normalizeTopNavIDs(*p.SidebarTopNav), DefaultSidebarTopNav())
}

// HasCustomSidebarShortcuts 报告新对话下方快捷列表是否偏离默认集合（用于决定是否展示「恢复默认」）。
func (p Preferences) HasCustomSidebarShortcuts() bool {
	if p.SidebarShortcuts == nil {
		return false
	}
	return !slices.Equal(normalizeShortcutIDs(*p.SidebarShortcuts), DefaultSidebarShortcuts())
}

// HasCustomSidebarNav 报告双自定义导航入口中是否存在任一自定义改动。
func (p Preferences) HasCustomSidebarNav() bool {
	return p.HasCustomSidebarTopNav() || p.HasCustomSidebarShortcuts()
}

// IsSidebarTopNavPinned 返回指定功能 ID 当前是否已固定在顶部横向胶囊导航栏。
func (p Preferences) IsSidebarTopNavPinned(id string) bool {
	target := strings.TrimSpace(id)
	if target == "" {
		return false
	}
	return slices.Contains(p.ResolvedSidebarTopNav(), target)
}

// IsSidebarShortcutPinned 返回指定功能 ID 当前是否已固定在新对话下方快捷列表。
func (p Preferences) IsSidebarShortcutPinned(id string) bool {
	target := strings.TrimSpace(id)
	if target == "" {
		return false
	}
	return slices.Contains(p.ResolvedSidebarShortcuts(), target)
}

// SetSidebarTopNav 显式保存顶部横向胶囊导航栏 ID 顺序（自动保证 home 置首并与快捷列表全局互斥）。
func (p *Preferences) SetSidebarTopNav(ids []string) {
	if p == nil {
		return
	}
	next := normalizeTopNavIDs(ids)
	p.SidebarTopNav = &next
	if p.SidebarShortcuts != nil {
		cleaned := filterOutIDs(normalizeShortcutIDs(*p.SidebarShortcuts), next)
		p.SidebarShortcuts = &cleaned
	}
}

// SetSidebarShortcuts 显式保存新对话下方快捷入口 ID 顺序（空切片会持久化为空，并与顶部导航全局互斥）。
func (p *Preferences) SetSidebarShortcuts(ids []string) {
	if p == nil {
		return
	}
	next := normalizeShortcutIDs(ids)
	p.SidebarShortcuts = &next
	if p.SidebarTopNav != nil {
		cleaned := normalizeTopNavIDs(filterOutIDs(normalizeTopNavIDs(*p.SidebarTopNav), next))
		p.SidebarTopNav = &cleaned
	}
}

// ToggleSidebarTopNav 切换指定功能在顶部横向胶囊导航栏的固定状态（home 不可移出；加入时自动从快捷列表迁出实现互斥）。
func (p *Preferences) ToggleSidebarTopNav(id string) bool {
	if p == nil {
		return false
	}
	target := strings.TrimSpace(id)
	if target == "" {
		return false
	}
	if target == SidebarTopNavHome {
		return true
	}
	cur := p.ResolvedSidebarTopNav()
	if idx := slices.Index(cur, target); idx >= 0 {
		next := append(cur[:idx:idx], cur[idx+1:]...)
		p.SetSidebarTopNav(next)
		return false
	}
	// 全局互斥：若当前正位于快捷列表（含默认集合），先固化迁出再加入顶部导航。
	if p.IsSidebarShortcutPinned(target) {
		curList := p.ResolvedSidebarShortcuts()
		if li := slices.Index(curList, target); li >= 0 {
			nextList := append(curList[:li:li], curList[li+1:]...)
			p.SidebarShortcuts = &nextList
		}
	}
	next := append(cur, target)
	p.SetSidebarTopNav(next)
	return true
}

// ToggleSidebarShortcut 切换指定功能在快捷列表的固定状态（home 不可加入；加入时自动从顶部导航迁出实现互斥）。
func (p *Preferences) ToggleSidebarShortcut(id string) bool {
	if p == nil {
		return false
	}
	target := strings.TrimSpace(id)
	if target == "" || target == SidebarTopNavHome {
		return false
	}
	cur := p.ResolvedSidebarShortcuts()
	if idx := slices.Index(cur, target); idx >= 0 {
		next := append(cur[:idx:idx], cur[idx+1:]...)
		p.SetSidebarShortcuts(next)
		return false
	}
	// 全局互斥：若当前正位于顶部导航（含默认集合），先固化迁出再加入快捷列表。
	if p.IsSidebarTopNavPinned(target) {
		curTop := p.ResolvedSidebarTopNav()
		if ti := slices.Index(curTop, target); ti >= 0 {
			nextTop := normalizeTopNavIDs(append(curTop[:ti:ti], curTop[ti+1:]...))
			p.SidebarTopNav = &nextTop
		}
	}
	next := append(cur, target)
	p.SetSidebarShortcuts(next)
	return true
}

// MoveSidebarTopNav 将顶部导航可见有序列表中下标 from 的非 home 条目拖动至下标 to，并保留暂不可见的已固定项。
func (p *Preferences) MoveSidebarTopNav(visibleIDs []string, from, to int) bool {
	if p == nil || from == to || from < 0 || to < 0 || from >= len(visibleIDs) || to >= len(visibleIDs) {
		return false
	}
	if visibleIDs[from] == SidebarTopNavHome {
		return false
	}
	if to == 0 && len(visibleIDs) > 0 && visibleIDs[0] == SidebarTopNavHome {
		to = 1
		if from == to {
			return false
		}
	}
	reordered := make([]string, len(visibleIDs))
	copy(reordered, visibleIDs)
	moved := reordered[from]
	reordered = append(reordered[:from], reordered[from+1:]...)
	reordered = append(reordered[:to], append([]string{moved}, reordered[to:]...)...)

	cur := p.ResolvedSidebarTopNav()
	inVisible := make(map[string]struct{}, len(reordered))
	for _, id := range reordered {
		inVisible[id] = struct{}{}
	}
	for _, id := range cur {
		if _, ok := inVisible[id]; !ok {
			reordered = append(reordered, id)
		}
	}
	p.SetSidebarTopNav(reordered)
	return true
}

// MoveSidebarShortcut 将可见有序快捷入口列表中下标 from 处的条目拖动至下标 to，并同步写回偏好顺序。
func (p *Preferences) MoveSidebarShortcut(visibleIDs []string, from, to int) bool {
	if p == nil || from == to || from < 0 || to < 0 || from >= len(visibleIDs) || to >= len(visibleIDs) {
		return false
	}
	reordered := make([]string, len(visibleIDs))
	copy(reordered, visibleIDs)
	moved := reordered[from]
	reordered = append(reordered[:from], reordered[from+1:]...)
	reordered = append(reordered[:to], append([]string{moved}, reordered[to:]...)...)

	// 保留当前被停用而暂不可见的已固定项，使重新启用插件时仍记得原固定状态。
	cur := p.ResolvedSidebarShortcuts()
	inVisible := make(map[string]struct{}, len(reordered))
	for _, id := range reordered {
		inVisible[id] = struct{}{}
	}
	for _, id := range cur {
		if _, ok := inVisible[id]; !ok {
			reordered = append(reordered, id)
		}
	}
	p.SetSidebarShortcuts(reordered)
	return true
}

// PlaceSidebarTopNavAt 将指定功能条目（支持同区重排、从快捷列表跨区迁入或从未固定区加入）精确落位到顶部导航可见序列的 insertIdx 处；
// 永远保护 home 位于首位、维护与快捷列表全局互斥，并保留暂不可见的已固定隐藏插件顺序。
func (p *Preferences) PlaceSidebarTopNavAt(visibleTopIDs []string, id string, insertIdx int) bool {
	if p == nil {
		return false
	}
	target := canonicalizeSidebarNavID(id)
	if target == "" || target == SidebarTopNavHome {
		return false
	}

	// 从可见序列中构造去重基线并记录原索引，修正同区向下拖动时的下标偏移。
	base := make([]string, 0, len(visibleTopIDs))
	oldIdx := -1
	for i, raw := range visibleTopIDs {
		cid := canonicalizeSidebarNavID(raw)
		if cid == "" {
			continue
		}
		if cid == target {
			oldIdx = i
			continue
		}
		base = append(base, cid)
	}
	idx := insertIdx
	if oldIdx >= 0 && oldIdx < idx {
		idx--
	}
	minIdx := 0
	if len(base) > 0 && base[0] == SidebarTopNavHome {
		minIdx = 1
	}
	if idx < minIdx {
		idx = minIdx
	}
	if idx > len(base) {
		idx = len(base)
	}
	if oldIdx >= 0 && oldIdx == idx {
		return false
	}

	reordered := make([]string, 0, len(base)+1)
	reordered = append(reordered, base[:idx]...)
	reordered = append(reordered, target)
	reordered = append(reordered, base[idx:]...)

	// 保留暂不可见（如插件被停用）的已固定顶部导航项。
	curTop := p.ResolvedSidebarTopNav()
	inVisible := make(map[string]struct{}, len(reordered))
	for _, item := range reordered {
		inVisible[item] = struct{}{}
	}
	for _, item := range curTop {
		if _, ok := inVisible[item]; !ok {
			reordered = append(reordered, item)
		}
	}

	// 全局互斥：若目标原位于快捷列表（含出厂默认集合），先固化迁出再写入顶部导航。
	if p.IsSidebarShortcutPinned(target) {
		curList := p.ResolvedSidebarShortcuts()
		if li := slices.Index(curList, target); li >= 0 {
			nextList := append(curList[:li:li], curList[li+1:]...)
			p.SidebarShortcuts = &nextList
		}
	}
	p.SetSidebarTopNav(reordered)
	return true
}

// PlaceSidebarShortcutAt 将指定功能条目（支持同区重排、从顶部导航跨区迁入或从未固定区加入）精确落位到快捷列表可见序列的 insertIdx 处；
// 维护与顶部导航全局互斥，并保留暂不可见的已固定隐藏插件顺序。
func (p *Preferences) PlaceSidebarShortcutAt(visibleListIDs []string, id string, insertIdx int) bool {
	if p == nil {
		return false
	}
	target := canonicalizeSidebarNavID(id)
	if target == "" || target == SidebarTopNavHome {
		return false
	}

	base := make([]string, 0, len(visibleListIDs))
	oldIdx := -1
	for i, raw := range visibleListIDs {
		cid := canonicalizeSidebarNavID(raw)
		if cid == "" || cid == SidebarTopNavHome {
			continue
		}
		if cid == target {
			oldIdx = i
			continue
		}
		base = append(base, cid)
	}
	idx := insertIdx
	if oldIdx >= 0 && oldIdx < idx {
		idx--
	}
	if idx < 0 {
		idx = 0
	}
	if idx > len(base) {
		idx = len(base)
	}
	if oldIdx >= 0 && oldIdx == idx {
		return false
	}

	reordered := make([]string, 0, len(base)+1)
	reordered = append(reordered, base[:idx]...)
	reordered = append(reordered, target)
	reordered = append(reordered, base[idx:]...)

	curList := p.ResolvedSidebarShortcuts()
	inVisible := make(map[string]struct{}, len(reordered))
	for _, item := range reordered {
		inVisible[item] = struct{}{}
	}
	for _, item := range curList {
		if _, ok := inVisible[item]; !ok {
			reordered = append(reordered, item)
		}
	}

	// 全局互斥：若目标原位于顶部导航（含出厂默认集合），先固化迁出再写入快捷列表。
	if p.IsSidebarTopNavPinned(target) {
		curTop := p.ResolvedSidebarTopNav()
		if ti := slices.Index(curTop, target); ti >= 0 {
			nextTop := normalizeTopNavIDs(append(curTop[:ti:ti], curTop[ti+1:]...))
			p.SidebarTopNav = &nextTop
		}
	}
	p.SetSidebarShortcuts(reordered)
	return true
}

// ResetSidebarTopNav 恢复顶部横向胶囊导航栏默认集合，并与自定义快捷列表保持互斥。
func (p *Preferences) ResetSidebarTopNav() {
	if p == nil {
		return
	}
	p.SidebarTopNav = nil
	if p.SidebarShortcuts != nil {
		cleaned := filterOutIDs(normalizeShortcutIDs(*p.SidebarShortcuts), DefaultSidebarTopNav())
		p.SidebarShortcuts = &cleaned
	}
}

// ResetSidebarShortcuts 恢复新对话下方快捷列表默认集合，并与自定义顶部导航保持互斥。
func (p *Preferences) ResetSidebarShortcuts() {
	if p == nil {
		return
	}
	p.SidebarShortcuts = nil
	if p.SidebarTopNav != nil {
		cleaned := normalizeTopNavIDs(filterOutIDs(normalizeTopNavIDs(*p.SidebarTopNav), DefaultSidebarShortcuts()))
		p.SidebarTopNav = &cleaned
	}
}

// ResetAllSidebarNav 同时恢复双自定义导航入口至出厂默认配置。
func (p *Preferences) ResetAllSidebarNav() {
	if p == nil {
		return
	}
	p.SidebarTopNav = nil
	p.SidebarShortcuts = nil
}
