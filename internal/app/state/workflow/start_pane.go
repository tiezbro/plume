// start_pane.go 定义右侧面板「开始」页的瞬态交互状态、浮层句柄与跨插件纯数据摘要 DTO。
package workflow

import "github.com/egoist/mygo/ui"

// StartPaneState 维护右侧面板「开始」页的全部瞬态交互状态与轻量签名缓存（主线程独占，零锁）。
type StartPaneState struct {
	SessionID           string
	Query               string
	QueryHandle         ui.Element
	ExpandedSections    map[string]bool
	CustomizeMenuOpen   bool
	CustomizeMenuIdx    int
	CustomizeMenuIdxSig *ui.Signal[int]
	CustomizeBtnHandle  ui.Element
	CustomizeMenuHandle ui.Element
	PluginsMenuOpen     bool
	PluginsMenuIdx      int
	PluginsMenuIdxSig   *ui.Signal[int]
	PluginsBtnHandle    ui.Element
	PluginsMenuHandle   ui.Element

	CacheSessionID string
	CacheSignature string
	CacheGen       uint64
}

// HasOpenMenu 报告开始页自定义分区浮层或插件扩展子菜单是否处于展开态。
func (s *StartPaneState) HasOpenMenu() bool {
	if s == nil {
		return false
	}
	return s.CustomizeMenuOpen || s.PluginsMenuOpen
}

// CloseMenus 关闭开始页上的全部浮层菜单。
func (s *StartPaneState) CloseMenus() {
	if s == nil {
		return
	}
	s.CustomizeMenuOpen = false
	s.CustomizeMenuIdx = -1
	if s.CustomizeMenuIdxSig != nil {
		s.CustomizeMenuIdxSig.Set(-1)
	}
	s.PluginsMenuOpen = false
	s.PluginsMenuIdx = -1
	if s.PluginsMenuIdxSig != nil {
		s.PluginsMenuIdxSig.Set(-1)
	}
}

// SyncSession 在切换会话时自动清理上一会话的搜索筛选词、局部展开态与旧浮层，并递增缓存世代号保留持久显隐偏好。
func (s *StartPaneState) SyncSession(sid string) {
	if s == nil || s.SessionID == sid {
		return
	}
	s.SessionID = sid
	s.Query = ""
	s.ExpandedSections = nil
	s.CloseMenus()
	s.CacheSessionID = ""
	s.CacheSignature = ""
	s.CacheGen++
}

// IsExpanded 返回指定动态分区是否处于「查看全部」展开态。
func (s *StartPaneState) IsExpanded(sectionID string) bool {
	if s == nil || len(s.ExpandedSections) == 0 {
		return false
	}
	return s.ExpandedSections[sectionID]
}

// ToggleExpanded 切换指定动态分区的「查看全部」展开态。
func (s *StartPaneState) ToggleExpanded(sectionID string) {
	if s == nil || sectionID == "" {
		return
	}
	if s.ExpandedSections == nil {
		s.ExpandedSections = map[string]bool{}
	}
	if s.ExpandedSections[sectionID] {
		delete(s.ExpandedSections, sectionID)
		return
	}
	s.ExpandedSections[sectionID] = true
}

// StartPanePRItem 描述开始页「拉取请求」动态分区中的单条 PR 摘要。
type StartPanePRItem struct {
	Key        string
	Number     int
	Title      string
	Repo       string
	State      string
	CheckState string
	SameRepo   bool
}

// StartPaneSubagentItem 描述开始页「子代理」动态分区中的单条子智能体任务摘要。
type StartPaneSubagentItem struct {
	TaskID    string
	SessionID string
	Agent     string
	Title     string
	Running   bool
	Status    string
	Elapsed   string
}

// StartPanePreviewItem 描述开始页「产物」动态分区中的单条交互预览快照摘要。
type StartPanePreviewItem struct {
	ID        string
	SessionID string
	Title     string
	Draft     bool
}

// StartPaneImageItem 描述开始页「产物」动态分区中的单条 AI 生成图片摘要。
type StartPaneImageItem struct {
	ID        string
	Title     string
	FullPath  string
	SizeLabel string
}

// StartPaneLinkItem 描述开始页「链接」动态分区中的单条网页链接摘要。
type StartPaneLinkItem struct {
	Title string
	URL   string
}

// StartPaneRailPageItem 描述开始页「插件 >」子菜单中的已启用扩展工作区页入口。
type StartPaneRailPageItem struct {
	ID    string
	Title string
	Icon  *ui.SVG
}

// StartPanePluginSnapshot 汇总所有已启用内置/外部插件向右侧面板「开始」页贡献的只读快照。
type StartPanePluginSnapshot struct {
	PullRequests     []StartPanePRItem
	Subagents        []StartPaneSubagentItem
	PreviewArtifacts []StartPanePreviewItem
	ImageArtifacts   []StartPaneImageItem
	BrowserLinks     []StartPaneLinkItem
	RailPages        []StartPaneRailPageItem
}
