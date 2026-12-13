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

	// 内部 MyGo 1.0 响应式信号与外部引擎探测瞬态（惰性初始化，仅在主 UI 线程读写）。
	pageRev       *ui.Signal[uint64]
	errSig        *ui.Signal[string]
	selectedSig   *ui.Signal[string]
	probingAgents map[string]bool
	probeErrors   map[string]string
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
}

// StateFor 惰性初始化并从 *any 槽位取回强类型 *State，避免 state 包反向依赖本包。
func StateFor(slot *any) *State {
	if slot == nil {
		return &State{}
	}
	if existing, ok := (*slot).(*State); ok && existing != nil {
		return existing
	}
	st := &State{}
	*slot = st
	return st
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
	s.pageRev.Set(s.pageRev.Peek() + 1)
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
