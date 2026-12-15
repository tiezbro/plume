// state.go 定义「设置 › 插件」页面的独立 UI 状态、MyGo 1.0 响应式信号与解耦 *state.App 的宿主契约。
package plugins

import (
	"strings"

	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
)

// State 维护「设置 › 插件」页当前打开的插件二级详情标识、最近一次切换错误提示及内部 1.0 细粒度响应式信号。
// 外部直接修改导出字段或目录源更新后可调用 Notify() 驱动界面增量刷新。
type State struct {
	SelectedPluginID string
	Error            string

	// 内部 MyGo 1.0 响应式信号、同修订目录快照缓存与外部引擎探测瞬态（惰性初始化，仅在主 UI 线程读写）。
	pageRev           *ui.Signal[uint64]
	errSig            *ui.Signal[string]
	selectedSig       *ui.Signal[string]
	probingAgents     map[string]bool
	probeErrors       map[string]string
	catalogCacheRev   uint64
	catalogCacheValid bool
	catalogCacheItems []stateplugins.PluginOverview
	catalogCacheByID  map[string]stateplugins.PluginOverview
}

// Host 由 settings/dialog 注入的宿主能力契约，使本包保持零 *state.App 依赖并支持纯无头测试。
type Host struct {
	Reduced                  bool
	Catalog                  func(m locales.Messages) []stateplugins.PluginOverview
	SetEnabled               func(pluginID string, enabled bool) error
	BuildSettingsBody        func(pluginID string, m locales.Messages) bool
	OnOpenDetail             func(pluginID string)
	OnCloseDetail            func()
	MarketAutoUpdateEnabled  func() bool
	OnToggleMarketAutoUpdate func(enabled bool)
	ApproveLocalDirect       func(pluginID string) error
	RevokeLocalTrust         func(pluginID string) error
}

// NewState 创建「设置 › 插件」页的强类型状态实例。
func NewState() *State {
	return &State{}
}

func (s *State) ensureSignals() {
	if s == nil {
		return
	}
	if s.pageRev == nil {
		s.pageRev = ui.NewSignal(uint64(0))
		s.errSig = ui.NewSignal(s.Error)
		s.selectedSig = ui.NewSignal(s.SelectedPluginID)
	}
}

// Notify 将导出字段（SelectedPluginID/Error）与最新插件目录变更同步到内部响应式信号并触发页面增量刷新。
func (s *State) Notify() {
	if s == nil || s.pageRev == nil {
		return
	}
	s.catalogCacheValid = false
	if s.errSig.Peek() != s.Error {
		s.errSig.Set(s.Error)
	}
	if s.selectedSig.Peek() != s.SelectedPluginID {
		s.selectedSig.Set(s.SelectedPluginID)
	}
	s.pageRev.Set(s.pageRev.Peek() + 1)
}

func (s *State) notifyPage() {
	if s == nil || s.pageRev == nil {
		return
	}
	s.catalogCacheValid = false
	s.pageRev.Set(s.pageRev.Peek() + 1)
}

func (s *State) invalidateCatalogCache() {
	if s == nil {
		return
	}
	s.catalogCacheValid = false
	s.catalogCacheItems = nil
	s.catalogCacheByID = nil
}

func (s *State) catalogSnapshot(host Host, m locales.Messages) ([]stateplugins.PluginOverview, map[string]stateplugins.PluginOverview) {
	if host.Catalog == nil {
		return nil, nil
	}
	if s == nil || s.pageRev == nil {
		items := host.Catalog(m)
		return items, indexPluginsByID(items)
	}
	// 用 Peek 读取当前 pageRev 以免在非响应式路径产生 untracked 依赖；各响应式闭包已显式订阅 st.pageRev.Get()。
	rev := s.pageRev.Peek()
	if s.catalogCacheValid && s.catalogCacheRev == rev {
		return s.catalogCacheItems, s.catalogCacheByID
	}
	items := host.Catalog(m)
	byID := indexPluginsByID(items)
	s.catalogCacheRev = rev
	s.catalogCacheValid = true
	s.catalogCacheItems = items
	s.catalogCacheByID = byID
	return items, byID
}

func indexPluginsByID(items []stateplugins.PluginOverview) map[string]stateplugins.PluginOverview {
	if len(items) == 0 {
		return nil
	}
	byID := make(map[string]stateplugins.PluginOverview, len(items))
	for _, item := range items {
		byID[item.ID] = item
	}
	return byID
}

func (s *State) setError(msg string) {
	if s == nil {
		return
	}
	s.Error = msg
	if s.errSig != nil && s.errSig.Peek() != msg {
		s.errSig.Set(msg)
	}
}

func (s *State) setSelected(id string) {
	if s == nil {
		return
	}
	s.SelectedPluginID = id
	if s.selectedSig != nil && s.selectedSig.Peek() != id {
		s.selectedSig.Set(id)
	}
}

// SelectedID 返回当前进入二级配置详情页的插件 ID；处于列表页时返回空串。
func (s *State) SelectedID() string {
	if s == nil {
		return ""
	}
	return s.SelectedPluginID
}

// InDetail 报告当前是否处于单个插件的二级配置详情页。
func (s *State) InDetail() bool {
	return s.SelectedID() != ""
}

// OpenDetail 进入指定插件的二级配置详情页，并清理上一视图遗留的一次性错误提示。
func (s *State) OpenDetail(id string) {
	if s == nil {
		return
	}
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return
	}
	s.setSelected(trimmed)
	s.setError("")
	s.notifyPage()
}

// CloseDetail 退出插件二级配置详情页返回列表，并清理一次性错误提示。
func (s *State) CloseDetail() {
	if s == nil {
		return
	}
	s.setSelected("")
	s.setError("")
	s.notifyPage()
}

// ResetTransient 在切离插件设置页或关闭设置弹窗时清理详情选中态与一次性错误提示。
func (s *State) ResetTransient() {
	if s == nil {
		return
	}
	s.setSelected("")
	s.setError("")
	s.probeErrors = nil
	s.invalidateCatalogCache()
}

func (s *State) isProbing(agentID string) bool {
	return s != nil && s.probingAgents[agentID]
}

func (s *State) setProbing(agentID string, on bool) {
	if s == nil || agentID == "" {
		return
	}
	if on {
		if s.probingAgents == nil {
			s.probingAgents = make(map[string]bool)
		}
		s.probingAgents[agentID] = true
		return
	}
	delete(s.probingAgents, agentID)
}

func (s *State) probeError(agentID string) string {
	if s == nil {
		return ""
	}
	return s.probeErrors[agentID]
}

func (s *State) setProbeError(agentID, msg string) {
	if s == nil || agentID == "" {
		return
	}
	trimmed := strings.TrimSpace(msg)
	if trimmed == "" {
		delete(s.probeErrors, agentID)
		return
	}
	if s.probeErrors == nil {
		s.probeErrors = make(map[string]string)
	}
	s.probeErrors[agentID] = trimmed
}
