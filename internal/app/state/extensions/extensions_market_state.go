// extensions_market_state.go 定义「插件市场」页的货架筛选器、项目作用域切换、
// 诊断与遮蔽列表折叠态、详情页焦点与在线目录/README 状态机。
package extensions

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/core/commands/market"
)

const (
	// FilterInstalled 表示仅展示本机已安装的条目（对齐 Electron INSTALLED 筛选签）。
	FilterInstalled = "__installed__"
	// FilterAll 表示展示市场全部货架条目。
	FilterAll = ""
)

// ProjectOption 描述技能页「查看项目」下拉菜单中的单个项目选项。
type ProjectOption struct {
	ID   string
	Name string
	Path string
}

// HubMarketState 承载「插件市场」页的筛选条、项目作用域、折叠态、详情焦点与目录缓存状态。
type HubMarketState struct {
	SkillsFilter     string
	ConnectorsFilter string
	PluginsFilter    string
	FiltersReady     bool

	SelectedProjectPath string
	DiagFailedOpen      bool
	DiagWarnOpen        bool
	ConflictsOpen       bool

	FocusedEntryID     string
	OpenMenu           string
	ProjectMenuAnchor  ui.Element
	AddSkillMenuAnchor ui.Element
	MoreShelvesAnchor  ui.Element

	Catalog            market.CatalogSnapshot
	CatalogLoading     bool
	BusyEntryID        string
	Readmes            map[string]string
	Icons              map[string]*ui.Bitmap
	IconSVGs           map[string]*ui.SVG
	IconsLoading       map[string]bool
	IconsFailed        map[string]bool
	ReadmeLoading      string
	ReadmeError        string
	LastWidth          float32
	ScrollContentTop   float32
	ScrollContentReady bool
	ScrollViewH        float32
}

// EnsureInit 惰性初始化默认筛选器（技能/连接器默认落「已安装」，插件默认落「全部分类」）与缓存映射。
func (m *HubMarketState) EnsureInit() {
	if m == nil {
		return
	}
	if !m.FiltersReady {
		m.SkillsFilter = FilterInstalled
		m.ConnectorsFilter = FilterInstalled
		m.PluginsFilter = FilterAll
		m.FiltersReady = true
	}
	if m.Readmes == nil {
		m.Readmes = map[string]string{}
	}
	if m.Icons == nil {
		m.Icons = map[string]*ui.Bitmap{}
	}
	if m.IconSVGs == nil {
		m.IconSVGs = map[string]*ui.SVG{}
	}
	if m.IconsLoading == nil {
		m.IconsLoading = map[string]bool{}
	}
	if m.IconsFailed == nil {
		m.IconsFailed = map[string]bool{}
	}
}

// FilterFor 返回指定一级分类当前激活的货架筛选值（FilterInstalled / FilterAll / 货架名）。
func (m *HubMarketState) FilterFor(tab HubTab) string {
	if m == nil {
		return FilterInstalled
	}
	m.EnsureInit()
	switch NormalizeHubTab(tab) {
	case TabSkills:
		return m.SkillsFilter
	case TabConnectors:
		return m.ConnectorsFilter
	default:
		return m.PluginsFilter
	}
}

// SetFilter 更新指定一级分类的货架筛选值，并关闭临时菜单与详情页。
func (m *HubMarketState) SetFilter(tab HubTab, value string) {
	if m == nil {
		return
	}
	m.EnsureInit()
	switch NormalizeHubTab(tab) {
	case TabSkills:
		m.SkillsFilter = value
	case TabConnectors:
		m.ConnectorsFilter = value
	default:
		m.PluginsFilter = value
	}
	m.FocusedEntryID = ""
	m.OpenMenu = ""
}

// ToggleFilter 若再次点击当前已选筛选签（非 FilterAll）则回退到 FilterAll（对齐 Electron 筛选条行为）。
func (m *HubMarketState) ToggleFilter(tab HubTab, value string) {
	if m == nil {
		return
	}
	if m.FilterFor(tab) == value && value != FilterAll {
		m.SetFilter(tab, FilterAll)
		return
	}
	m.SetFilter(tab, value)
}

// OpenDetail 进入指定市场条目的详情页视图。
func (m *HubMarketState) OpenDetail(entryID string) {
	if m == nil {
		return
	}
	m.EnsureInit()
	m.FocusedEntryID = strings.TrimSpace(entryID)
	m.OpenMenu = ""
	m.ReadmeError = ""
}

// CloseDetail 退出详情页并返回当前分类网格。
func (m *HubMarketState) CloseDetail() {
	if m == nil {
		return
	}
	m.FocusedEntryID = ""
	m.OpenMenu = ""
}

// ToggleMenu 切换页头轻量弹出菜单（如 "project" / "add-skill" / "more-shelves"）。
func (m *HubMarketState) ToggleMenu(name string) {
	if m == nil {
		return
	}
	if m.OpenMenu == name {
		m.OpenMenu = ""
		return
	}
	m.OpenMenu = name
}

// CloseMenu 关闭任意当前打开的页头弹出菜单。
func (m *HubMarketState) CloseMenu() {
	if m == nil {
		return
	}
	m.OpenMenu = ""
}

// ResolveProject 校验已选项目路径是否仍在有效项目列表中；若已移除则自动回退个人技能视角（空串）。
func (m *HubMarketState) ResolveProject(options []ProjectOption) *ProjectOption {
	if m == nil || strings.TrimSpace(m.SelectedProjectPath) == "" {
		return nil
	}
	for i := range options {
		if options[i].Path == m.SelectedProjectPath {
			cp := options[i]
			return &cp
		}
	}
	m.SelectedProjectPath = ""
	return nil
}

// IconForEntryOrID 优先按本地目录或图标 URL 查找已解码位图，未命中时再按市场目录中同名条目的图标 URL 兜底。
func (m *HubMarketState) IconForEntryOrID(id, root, iconURL string) *ui.Bitmap {
	if m == nil || len(m.Icons) == 0 {
		return nil
	}
	if r := strings.TrimSpace(root); r != "" {
		if bmp := m.Icons["file:"+r]; bmp != nil {
			return bmp
		}
	}
	if u := strings.TrimSpace(iconURL); u != "" {
		if bmp := m.Icons[u]; bmp != nil {
			return bmp
		}
	}
	cleanID := strings.TrimPrefix(strings.TrimSpace(id), "market:")
	if cleanID != "" {
		if e, ok := m.Catalog.FindEntry(cleanID); ok && e.IconURL != "" {
			if bmp := m.Icons[e.IconURL]; bmp != nil {
				return bmp
			}
		}
	}
	return nil
}

// IconSVGForEntryOrID 按本地目录、图标 URL 与市场目录同名条目的顺序查找已解析 SVG 图标。
func (m *HubMarketState) IconSVGForEntryOrID(id, root, iconURL string) *ui.SVG {
	if m == nil || len(m.IconSVGs) == 0 {
		return nil
	}
	if r := strings.TrimSpace(root); r != "" {
		if svg := m.IconSVGs["file:"+r]; svg != nil {
			return svg
		}
	}
	if u := strings.TrimSpace(iconURL); u != "" {
		if svg := m.IconSVGs[u]; svg != nil {
			return svg
		}
	}
	cleanID := strings.TrimPrefix(strings.TrimSpace(id), "market:")
	if cleanID != "" {
		if e, ok := m.Catalog.FindEntry(cleanID); ok && e.IconURL != "" {
			if svg := m.IconSVGs[e.IconURL]; svg != nil {
				return svg
			}
		}
	}
	return nil
}
