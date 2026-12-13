// Package modelpicker 提供与会话窗模型菜单视觉与交互一致的可复用模型选择弹层，
// 支持搜索过滤、左侧厂商筛选轨、按供应商折叠分组、彩色品牌图标与上下文窗口展示，
// 供设置页（记忆整理模型、自动标题模型等）统一复用，零 *state.App 与会话状态耦合。
//
// modelpicker.go 定义核心数据结构、1.0 信号状态机与展示名称辅助函数。
package modelpicker

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/ui/molecules/overlay"
)

const (
	pickerWideWidth        = overlay.PopoverWidthWide // 272px
	pickerRailWidth        = float32(380)             // 带左侧厂商轨宽度，对齐会话窗
	pickerMaxHeight        = float32(420)             // 固定高度防搜索时卡片跳动
	pickerSearchFrom       = 8                        // 模型数 >= 8 时启用顶部搜索条
	pickerRowHeight        = overlay.PopoverMenuRowH  // 28px
	pickerSectionHeadH     = float32(24)
	pickerRowGap           = float32(2)
	pickerSeparatorH       = float32(9)
	pickerOverscan         = float32(56)
	railPickAll            = "all"
	followDefaultOptionIdx = -1
	orphanSelectedIdx      = -2
)

// Option 描述模型选择器中的单个候选模型。
type Option struct {
	ID       string // 规范模型 ID（如 "<providerID>/<modelID>"）
	ModelID  string // 原始模型 ID（用于品牌识别与搜索匹配）
	Name     string // 展示名称
	Provider string // 供应商名称（用于分组与搜索匹配）
	Window   string // 可选上下文窗口标签（如 "400K"）
}

// State 维护单个模型选择弹层的展开态、检索词、厂商筛选、折叠分组与滚动位置。
// 内部以 MyGo 1.0 信号驱动视图增量刷新；若外部直接改写导出字段，请调用 Notify() 同步信号。
type State struct {
	Open         bool
	Query        string
	PrevQuery    string
	Pick         string
	Active       int
	Keyed        bool
	PtrInit      bool
	LastPtr      ui.Point
	Collapsed    map[string]bool
	Scroll       *ui.ScrollState
	Anchor       ui.Element
	SearchHandle ui.Element

	openSig     *ui.Signal[bool]
	querySig    *ui.Signal[string]
	pickSig     *ui.Signal[string]
	activeSig   *ui.Signal[int]
	keyedSig    *ui.Signal[bool]
	collapseRev *ui.Signal[uint64]
}

func (s *State) ensureSignals() {
	if s == nil {
		return
	}
	if s.openSig == nil {
		s.openSig = ui.NewSignal(s.Open)
	}
	if s.querySig == nil {
		s.querySig = ui.NewSignal(s.Query)
	}
	if s.pickSig == nil {
		pick := s.Pick
		if pick == "" {
			pick = railPickAll
		}
		s.pickSig = ui.NewSignal(pick)
	}
	if s.activeSig == nil {
		s.activeSig = ui.NewSignal(s.Active)
	}
	if s.keyedSig == nil {
		s.keyedSig = ui.NewSignal(s.Keyed)
	}
	if s.collapseRev == nil {
		s.collapseRev = ui.NewSignal(uint64(0))
	}
}

// EnsureScroll 惰性初始化并返回模型选择弹层滚动状态，避免 1.0 零值 ScrollState。
func (s *State) EnsureScroll() *ui.ScrollState {
	if s == nil {
		return nil
	}
	if s.Scroll == nil {
		s.Scroll = ui.NewScrollState()
	}
	return s.Scroll
}

// OpenSignal 返回与 Open 字段同步的展开态信号（惰性初始化）。
func (s *State) OpenSignal() *ui.Signal[bool] {
	if s == nil {
		return nil
	}
	s.ensureSignals()
	return s.openSig
}

// QuerySignal 返回与 Query 字段同步的搜索词信号（惰性初始化）。
func (s *State) QuerySignal() *ui.Signal[string] {
	if s == nil {
		return nil
	}
	s.ensureSignals()
	return s.querySig
}

// SetOpen 设置弹层展开态；打开时重置当次检索词、厂商筛选与滚动位置。
func (s *State) SetOpen(open bool) {
	if s == nil {
		return
	}
	if !open {
		s.Close()
		return
	}
	s.ensureSignals()
	s.Open = true
	s.Query = ""
	s.PrevQuery = ""
	s.Pick = railPickAll
	s.Active = 0
	s.Keyed = false
	s.PtrInit = false
	if s.Scroll != nil {
		s.Scroll.ScrollTo(0, 0)
	}
	s.querySig.Set("")
	s.pickSig.Set(railPickAll)
	s.activeSig.Set(0)
	s.keyedSig.Set(false)
	s.openSig.Set(true)
}

// Toggle 切换弹层开关；打开时重置当次检索词、厂商筛选与滚动位置。
func (s *State) Toggle() {
	if s == nil {
		return
	}
	s.SetOpen(!s.Open)
}

// Close 关闭弹层并清理本次打开的瞬态交互状态。
func (s *State) Close() {
	if s == nil {
		return
	}
	s.Open = false
	s.Query = ""
	s.PrevQuery = ""
	s.Pick = railPickAll
	s.Active = 0
	s.Keyed = false
	s.PtrInit = false
	if s.Scroll != nil {
		s.Scroll.ScrollTo(0, 0)
	}
	if s.openSig != nil {
		s.querySig.Set("")
		s.pickSig.Set(railPickAll)
		s.activeSig.Set(0)
		s.keyedSig.Set(false)
		s.openSig.Set(false)
	}
}

// SetQuery 更新搜索词并同步内部信号；搜索词变更时重置高亮项与滚动位置。
func (s *State) SetQuery(query string) {
	if s == nil {
		return
	}
	s.ensureSignals()
	changed := s.Query != query || s.PrevQuery != query
	s.Query = query
	s.PrevQuery = query
	if s.querySig.Peek() != query {
		s.querySig.Set(query)
	}
	if changed {
		s.Active = 0
		s.Keyed = false
		s.activeSig.Set(0)
		s.keyedSig.Set(false)
		if s.Scroll != nil {
			s.Scroll.ScrollTo(0, 0)
		}
	}
}

// SetPick 更新左侧品牌筛选轨选项并重置高亮项与滚动位置。
func (s *State) SetPick(pick string) {
	if s == nil {
		return
	}
	if pick == "" {
		pick = railPickAll
	}
	s.ensureSignals()
	s.Pick = pick
	s.Active = 0
	s.Keyed = false
	s.pickSig.Set(pick)
	s.activeSig.Set(0)
	s.keyedSig.Set(false)
	if s.Scroll != nil {
		s.Scroll.ScrollTo(0, 0)
	}
}

// SetActive 更新当前键盘或鼠标高亮项索引与键盘驱动标记。
func (s *State) SetActive(active int, keyed bool) {
	if s == nil {
		return
	}
	s.ensureSignals()
	s.Active = active
	s.Keyed = keyed
	s.activeSig.Set(active)
	s.keyedSig.Set(keyed)
}

// IsCollapsed 报告指定供应商分组当前是否处于折叠状态。
func (s *State) IsCollapsed(provider string) bool {
	return s != nil && s.Collapsed != nil && s.Collapsed[provider]
}

// SetCollapsed 设置指定供应商分组的折叠状态并通知列表重算布局。
func (s *State) SetCollapsed(provider string, collapsed bool) {
	if s == nil {
		return
	}
	s.ensureSignals()
	if s.Collapsed == nil {
		s.Collapsed = map[string]bool{}
	}
	s.Collapsed[provider] = collapsed
	s.collapseRev.Set(s.collapseRev.Peek() + 1)
}

// Notify 将导出字段的最新变更同步到内部 1.0 信号，兼容直接修改 State 字段的宿主或测试。
func (s *State) Notify() {
	if s == nil {
		return
	}
	s.ensureSignals()
	pick := s.Pick
	if pick == "" {
		pick = railPickAll
	}
	s.openSig.Set(s.Open)
	if s.querySig.Peek() != s.Query {
		s.querySig.Set(s.Query)
	}
	s.pickSig.Set(pick)
	s.activeSig.Set(s.Active)
	s.keyedSig.Set(s.Keyed)
	s.collapseRev.Set(s.collapseRev.Peek() + 1)
}

// Spec 描述模型选择弹层的配置与回调。
// 所有函数型输入字段均支持静态闭包或 MyGo 1.0 响应式读取器；nil 视为空串或空选项列表。
type Spec struct {
	Key                string
	Label              func() string   // 弹层与菜单行无障碍前缀文案读取器（nil 视为空串）
	PlainRowLabel      bool            // 为 true 时菜单行无障碍标签直接使用模型名（不加 Label 前缀）
	AnchorOverride     *ui.Element     // 可选：多行共用同一 State 时覆写当次弹层锚点元素
	ColumnHandle       ui.Element      // 可选：限制弹层对齐在指定窗格列边界内
	SelectedID         func() string   // 当前选中模型 ID 读取器（nil 视为空串，即跟随默认）
	Options            func() []Option // 候选模型列表读取器（nil 视为空列表）
	FollowDefaultLabel func() string   // 可选：跟随默认项展示文案读取器（nil 或空串时不展示该项）
	FollowDefaultHint  func() string   // 可选：跟随默认项右侧附带的实际继承模型名提示读取器
	Placement          overlay.PopoverPlacement
	Align              overlay.PopoverAlign
	Reduced            bool
	OnSelect           func(modelID string)
	OnClose            func()
}

// TriggerSpec 描述模型选择触发按钮的展示配置。
// 所有函数型输入字段均支持静态闭包或 MyGo 1.0 响应式读取器；nil 分别按空串、空列表或 false 处理。
type TriggerSpec struct {
	Key                string
	Label              func() string   // 可选无障碍标签读取器；nil 或返回空串时回退至当前展示模型名
	SelectedID         func() string   // 当前选中模型 ID 读取器（nil 视为空串）
	Options            func() []Option // 候选模型列表读取器（nil 视为空列表）
	FollowDefaultLabel func() string   // 跟随默认态下按钮展示文案读取器（nil 视为空串）
	Width              float32
	Disabled           func() bool // 可选禁用态读取器（nil 表示始终可交互）
	OnClick            func()
}

// DisplayLabel 返回触发器应显示的模型名称（空值返回默认跟随文案）。
func DisplayLabel(selectedID string, options []Option, defaultLabel string) string {
	id := strings.TrimSpace(selectedID)
	if id == "" {
		return defaultLabel
	}
	for _, opt := range options {
		if strings.TrimSpace(opt.ID) == id {
			if name := strings.TrimSpace(opt.Name); name != "" {
				return name
			}
			return id
		}
	}
	return id
}

// SelectedBrand 返回当前选中具体模型对应的厂商键；若为跟随默认或无匹配则返回 false。
func SelectedBrand(selectedID string, options []Option) (kit.ModelBrand, bool) {
	id := strings.TrimSpace(selectedID)
	if id == "" {
		return "", false
	}
	for _, opt := range options {
		if strings.TrimSpace(opt.ID) == id {
			return optionBrand(opt), true
		}
	}
	return kit.BrandOfModel(id, id), true
}
