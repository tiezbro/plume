// extensions_hub_state.go 定义「扩展 / 插件市场」中心页的壳层状态、分类页签切换、
// 面包屑下钻与三类独立搜索状态（带 FocusBind 句柄，互不串扰）。
package extensions

import (
	"context"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/core/agent/runtime/mcp"
	"plume/internal/core/commands/skills"
)

// HubTab 标识「扩展 / 插件市场」中心页的三个一级分类子页签。
type HubTab string

const (
	// TabSkills 表示「技能」管理页（开放）。
	TabSkills HubTab = "skills"
	// TabConnectors 表示「连接器（MCP）」管理页（开放）。
	TabConnectors HubTab = "connectors"
	// TabPlugins 表示「插件市场」管理页（支持市场安装、Agent 创建与本地上传的 v2 双轨插件）。
	TabPlugins HubTab = "plugins"
)

// NormalizeHubTab 归一化分类页签，缺省返回 TabPlugins。
func NormalizeHubTab(tab HubTab) HubTab {
	switch tab {
	case TabSkills:
		return TabSkills
	case TabConnectors:
		return TabConnectors
	default:
		return TabPlugins
	}
}

// BreadcrumbItem 描述扩展中心顶部面包屑中的单级路径节点。
type BreadcrumbItem struct {
	ID                string
	Label             string
	TargetTab         HubTab
	DrillCollectionID string
}

// LocalPluginCapPreview 描述本地插件 manifest.json 声明的单条宿主能力与网络域名白名单。
type LocalPluginCapPreview struct {
	Name    string
	Scope   string
	Domains []string
	Reason  string
}

// LocalPluginPreview 描述从本地插件目录预读并计算 SHA-256 指纹后的待审阅 v2 清单摘要。
type LocalPluginPreview struct {
	SrcDir          string
	ID              string
	Version         string
	DisplayName     string
	Description     string
	Runtime         string
	Execution       string
	ProtocolVersion int
	Capabilities    []LocalPluginCapPreview
	NetworkDomains  []string
	Engines         []string
	ProcessBinaries []string
	Observe         string
	Manage          string
	ManifestSHA256  string
	ArtifactPath    string
	ArtifactSHA256  string
	UIAssetsDigest  string
}

// LocalPluginUploadState 维护「从本地上传」插件的权限审阅与指纹确认弹窗状态（主线程独占，零锁）。
type LocalPluginUploadState struct {
	Open       bool
	Submitting bool
	Error      string
	Preview    LocalPluginPreview
}

// PluginServiceConflict 描述已安装插件在跨插件命名服务裁决中的冲突展示信息。
type PluginServiceConflict struct {
	Service        string
	WinnerPluginID string
	IsWinner       bool
	Others         []string
}

// InstalledPluginMeta 汇总已安装插件的运行时轨道、运行状态、会话观察/代管权限与配置能力元数据。
type InstalledPluginMeta struct {
	ID                string
	Dir               string
	Origin            string
	Runtime           string
	Status            string // "enabled" | "disabled" | "unavailable"
	DesiredEnabled    bool   // 用户持久启用意图，与运行阶段 Phase 严格分离
	Phase             string // 当前运行健康阶段："stopped" | "starting" | "ready" | "degraded" | "faulted"
	Reason            string
	Observe           string
	Manage            string
	Capabilities      []string
	HasSettings       bool
	HasInlineSettings bool
	LocalTrustPending bool
	ServiceConflicts  []PluginServiceConflict
}

// HubState 汇总「扩展 / 插件市场」中心页的全部交互与浮层状态。
type HubState struct {
	ActiveTab         HubTab
	DrillCollectionID string
	SelectedServerID  string

	// 三类各自独立搜索状态与 FocusBind 句柄，切页时互不覆盖、互不串扰。
	SkillsQuery            string
	SkillsSearchHandle     ui.Element
	SkillsFocusField       string
	ConnectorsQuery        string
	ConnectorsSearchHandle ui.Element
	ConnectorsFocusField   string
	PluginsQuery           string
	PluginsSearchHandle    ui.Element
	PluginsFocusField      string

	ExpandedCollections map[string]bool
	ExpandedServerTools map[string]bool
	OAuthInFlight       map[string]bool
	OAuthCancels        map[string]context.CancelFunc
	OAuthGen            map[string]uint64
	oauthGenSeq         uint64
	InlineEdits         map[string]*InlineConnectorDraft
	PluginVarEditors    map[string]*PluginVarsDraft

	DiffConflict       *SkillConflictDiffState
	TrashTarget        *skills.Skill
	SkillEditor        SkillEditorState
	ServerEditor       ServerEditorState
	DeleteServerTarget *mcp.ServerConfig

	NewPluginMenuAnchor    ui.Element
	LocalUpload            LocalPluginUploadState
	StewardConfirmPluginID string
	StewardConfirmName     string
	InlineSettingsOpen     map[string]bool

	ActionError  string
	ActionNotice string
	HubScroll    *ui.ScrollState
	Market       HubMarketState
}

// EnsureInit 惰性初始化默认页签与内部映射表，避免空 map 写入。
func (s *HubState) EnsureInit() {
	if s == nil {
		return
	}
	s.ActiveTab = NormalizeHubTab(s.ActiveTab)
	s.Market.EnsureInit()
	if s.ExpandedCollections == nil {
		s.ExpandedCollections = map[string]bool{}
	}
	if s.ExpandedServerTools == nil {
		s.ExpandedServerTools = map[string]bool{}
	}
	if s.OAuthInFlight == nil {
		s.OAuthInFlight = map[string]bool{}
	}
	if s.OAuthCancels == nil {
		s.OAuthCancels = map[string]context.CancelFunc{}
	}
	if s.OAuthGen == nil {
		s.OAuthGen = map[string]uint64{}
	}
	if s.InlineEdits == nil {
		s.InlineEdits = map[string]*InlineConnectorDraft{}
	}
	if s.PluginVarEditors == nil {
		s.PluginVarEditors = map[string]*PluginVarsDraft{}
	}
	if s.InlineSettingsOpen == nil {
		s.InlineSettingsOpen = map[string]bool{}
	}
	ensureScroll(&s.HubScroll)
}

// SetTab 切换扩展中心分类页签；离开技能页时退出合集下钻，退出详情页并保留三类各自独立搜索词与筛选态。
func (s *HubState) SetTab(tab HubTab) {
	if s == nil {
		return
	}
	s.EnsureInit()
	next := NormalizeHubTab(tab)
	s.Market.CloseMenu()
	s.Market.FocusedEntryID = ""
	s.CloseStewardConfirm()
	if s.ActiveTab == next {
		return
	}
	s.BlurAllSearches()
	s.ActiveTab = next
	if next != TabSkills {
		s.DrillCollectionID = ""
	}
	resetScroll(&s.HubScroll)
}

// QueryPtr 返回指定分类页签对应的独立搜索字符串指针。
func (s *HubState) QueryPtr(tab HubTab) *string {
	switch NormalizeHubTab(tab) {
	case TabSkills:
		return &s.SkillsQuery
	case TabConnectors:
		return &s.ConnectorsQuery
	default:
		return &s.PluginsQuery
	}
}

// QueryFor 返回指定分类页签当前的独立搜索词。
func (s *HubState) QueryFor(tab HubTab) string {
	if s == nil {
		return ""
	}
	return *s.QueryPtr(tab)
}

// SetQuery 更新指定分类页签的独立搜索词，不影响另外两类的搜索词。
func (s *HubState) SetQuery(tab HubTab, query string) {
	if s == nil {
		return
	}
	*s.QueryPtr(tab) = query
}

// SearchHandleFor 返回指定分类页签对应的搜索输入框 ui.Element 引用。
func (s *HubState) SearchHandleFor(tab HubTab) *ui.Element {
	switch NormalizeHubTab(tab) {
	case TabSkills:
		return &s.SkillsSearchHandle
	case TabConnectors:
		return &s.ConnectorsSearchHandle
	default:
		return &s.PluginsSearchHandle
	}
}

// FocusFieldPtr 返回指定分类页签对应的 FocusBind 字符串指针。
func (s *HubState) FocusFieldPtr(tab HubTab) *string {
	switch NormalizeHubTab(tab) {
	case TabSkills:
		return &s.SkillsFocusField
	case TabConnectors:
		return &s.ConnectorsFocusField
	default:
		return &s.PluginsFocusField
	}
}

// SearchFocusTag 返回指定分类页签搜索框在 FocusBind 中使用的稳定焦点标识。
func SearchFocusTag(tab HubTab) string {
	switch NormalizeHubTab(tab) {
	case TabSkills:
		return "hub-search-skills"
	case TabConnectors:
		return "hub-search-connectors"
	default:
		return "hub-search-plugins"
	}
}

// BlurAllSearches 将三类搜索框的 FocusBind 字段统一置空，用于页签切换与按 Esc 真失焦。
func (s *HubState) BlurAllSearches() {
	if s == nil {
		return
	}
	s.SkillsFocusField = ""
	s.ConnectorsFocusField = ""
	s.PluginsFocusField = ""
}

// Breadcrumbs 生成扩展中心顶部面包屑路径（插件市场 › 分类 [› 详情/合集名称]）。
func (s *HubState) Breadcrumbs(rootLabel, tabLabel, leafLabel string) []BreadcrumbItem {
	tab := TabPlugins
	drill := ""
	focused := ""
	if s != nil {
		tab = NormalizeHubTab(s.ActiveTab)
		drill = strings.TrimSpace(s.DrillCollectionID)
		focused = strings.TrimSpace(s.Market.FocusedEntryID)
	}
	out := []BreadcrumbItem{
		{ID: "root", Label: rootLabel, TargetTab: TabPlugins},
		{ID: "tab-" + string(tab), Label: tabLabel, TargetTab: tab},
	}
	if focused != "" {
		lbl := strings.TrimSpace(leafLabel)
		if lbl == "" {
			lbl = focused
		}
		out = append(out, BreadcrumbItem{
			ID:        "detail-" + focused,
			Label:     lbl,
			TargetTab: tab,
		})
		return out
	}
	if tab == TabSkills && drill != "" {
		lbl := strings.TrimSpace(leafLabel)
		if lbl == "" {
			lbl = drill
		}
		out = append(out, BreadcrumbItem{
			ID:                "col-" + drill,
			Label:             lbl,
			TargetTab:         TabSkills,
			DrillCollectionID: drill,
		})
	}
	return out
}

// EnterCollection 下钻到指定技能合集详情视图。
func (s *HubState) EnterCollection(collectionID string) {
	if s == nil {
		return
	}
	s.EnsureInit()
	s.ActiveTab = TabSkills
	s.DrillCollectionID = strings.TrimSpace(collectionID)
	resetScroll(&s.HubScroll)
}

// ExitCollection 退出技能合集下钻视图，回到技能全览。
func (s *HubState) ExitCollection() {
	if s == nil {
		return
	}
	s.DrillCollectionID = ""
	resetScroll(&s.HubScroll)
}

// OpenLocalUploadReview 打开本地插件权限审阅与 SHA-256 指纹确认弹窗。
func (s *HubState) OpenLocalUploadReview(preview LocalPluginPreview) {
	if s == nil {
		return
	}
	s.LocalUpload = LocalPluginUploadState{
		Open:    true,
		Preview: preview,
	}
}

// OpenLocalUploadError 打开本地插件审阅弹窗并展示目录或清单校验失败原因。
func (s *HubState) OpenLocalUploadError(srcDir, errMsg string) {
	if s == nil {
		return
	}
	s.LocalUpload = LocalPluginUploadState{
		Open:    true,
		Error:   strings.TrimSpace(errMsg),
		Preview: LocalPluginPreview{SrcDir: strings.TrimSpace(srcDir)},
	}
}

// CloseLocalUploadReview 关闭本地插件权限审阅弹窗并重置临时状态。
func (s *HubState) CloseLocalUploadReview() {
	if s == nil {
		return
	}
	s.LocalUpload = LocalPluginUploadState{}
}

// OpenStewardConfirm 打开指定插件的 Steward 独占代管二次确认弹窗。
func (s *HubState) OpenStewardConfirm(pluginID, name string) {
	if s == nil {
		return
	}
	s.StewardConfirmPluginID = strings.TrimSpace(pluginID)
	s.StewardConfirmName = strings.TrimSpace(name)
}

// CloseStewardConfirm 关闭 Steward 独占代管二次确认弹窗。
func (s *HubState) CloseStewardConfirm() {
	if s == nil {
		return
	}
	s.StewardConfirmPluginID = ""
	s.StewardConfirmName = ""
}

// ToggleInlineSettings 切换详情页指定插件内联配置区的展开/收起状态。
func (s *HubState) ToggleInlineSettings(pluginID string) {
	if s == nil || strings.TrimSpace(pluginID) == "" {
		return
	}
	s.EnsureInit()
	s.InlineSettingsOpen[pluginID] = !s.InlineSettingsOpen[pluginID]
}
