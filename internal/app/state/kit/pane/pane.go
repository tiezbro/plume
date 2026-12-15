// pane.go 定义聊天窗格模式 PaneMode、单窗格状态容器 ChatPane 与双分屏互斥窗格管理器 Manager。
package pane

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

// PaneMode 区分主舞台完整聊天窗格、子会话精简窗格与独立会话弹出窗口。
type PaneMode uint8

const (
	// ModeFull 表示主舞台完整聊天窗格（支持双分屏、会话历史导航与工作区切换）。
	ModeFull PaneMode = iota
	// ModeChild 表示子会话精简聊天窗格（侧边聊天/子智能体面板复用，精简顶栏与工作区控件）。
	ModeChild
	// ModePopout 表示独立会话弹出窗口窗格（复用完整输入框与工具栏，但保持独立窗口上下文与浮层路由）。
	ModePopout
)

// PaneKind 显式标识窗格在全局多窗格拓扑中的角色，彻底取代 nil/旧单屏回退假设。
type PaneKind uint8

const (
	// PanePrimary 表示主窗口主会话槽（单屏唯一槽或双分屏左槽）。
	PanePrimary PaneKind = iota
	// PaneSplit 表示主窗口右分屏槽。
	PaneSplit
	// PanePopout 表示独立会话弹出窗口槽。
	PanePopout
	// PaneChild 表示侧边聊天或子智能体精简子窗格。
	PaneChild
)

const (
	// PrimaryID 是主窗口主聊天窗格（单屏或双分屏左侧）的稳定标识。
	PrimaryID = "primary"
	// SecondaryID 是主窗口副聊天窗格（双分屏右侧）的稳定标识。
	SecondaryID = "secondary"
	// PopoutPrefix 是独立会话弹出窗口窗格 ID 的统一前缀。
	PopoutPrefix = "popout:"
)

// ChatPane 封装单个聊天窗格的会话绑定、导航历史、输入框状态与全部窗格级 UI 锚点元素引用。
type ChatPane struct {
	ID                     string
	Kind                   PaneKind
	Mode                   PaneMode
	SessionID              string
	History                []string
	HistoryIdx             int
	StageW                 float32
	StageH                 float32
	PaneHandle             ui.Element
	PaneRect               ui.Rect
	TitleMenuHandle        ui.Element
	Composer               *ComposerUIState
	Child                  ChildHooks
	CollapsedApprovalID    string
	ModelBtnHandle         ui.Element
	ThinkingBtnHandle      ui.Element
	PermBtnHandle          ui.Element
	ContextBtnHandle       ui.Element
	ProjectPickerHandle    ui.Element
	BranchChipHandle       ui.Element
	MainColWidthSig        *ui.Signal[float32]
	StageWSig              *ui.Signal[float32]
	PanelHandoverSig       *ui.Signal[PanelHandoverState]
	ComposerDockHSig       *ui.Signal[float32]
	EffDockHSig            *ui.Signal[float32]
	ApprovalFloatHSig      *ui.Signal[float32]
	ApprovalExpandFloorSig *ui.Signal[float32]
	ApprovalExitingSig     *ui.Signal[bool]
	SessionEpochSig        *ui.Signal[uint64]
	DockSnapDoneSig        *ui.Signal[uint64]
	DockSnapPending        bool
	FloatingApprovalHost   bool
	RightPlanHandle        ui.Element
	TranscriptRevealAlpha  func() float32
	AuxSlotAnimating       bool
}

func inferPaneKind(id string, mode PaneMode) PaneKind {
	switch mode {
	case ModePopout:
		return PanePopout
	case ModeChild:
		return PaneChild
	default:
		if id == SecondaryID {
			return PaneSplit
		}
		return PanePrimary
	}
}

// NewChatPane 创建带有稳定标识、显式 PaneKind 与非空输入框状态的聊天窗格。
func NewChatPane(id string, mode PaneMode) *ChatPane {
	if id == "" {
		id = PrimaryID
	}
	return NewChatPaneWithComposer(id, mode, inferPaneKind(id, mode), nil)
}

// NewChatPaneWithComposer 创建绑定指定输入框状态容器的聊天窗格（comp 为 nil 时自动分配独立实例）。
func NewChatPaneWithComposer(id string, mode PaneMode, kind PaneKind, comp *ComposerUIState) *ChatPane {
	if id == "" {
		id = PrimaryID
	}
	if comp == nil {
		comp = NewComposerUIState()
	}
	return &ChatPane{
		ID:         id,
		Kind:       kind,
		Mode:       mode,
		HistoryIdx: -1,
		Composer:   comp,
	}
}

// EnsureComposer 保障窗格持有非空 ComposerUIState（兼容手写零值 ChatPane 字面量的测试边界）。
func (p *ChatPane) EnsureComposer() *ComposerUIState {
	if p == nil {
		return nil
	}
	if p.Composer == nil {
		p.Composer = NewComposerUIState()
	}
	return p.Composer
}

// IsPrimary 报告当前窗格是否为主窗口主会话槽（PanePrimary）。
func (p *ChatPane) IsPrimary() bool {
	return p != nil && p.Kind == PanePrimary && p.Mode == ModeFull
}

// IsSplitSlot 报告当前窗格是否为主窗口右分屏槽（PaneSplit）。
func (p *ChatPane) IsSplitSlot() bool {
	return p != nil && p.Kind == PaneSplit && p.Mode == ModeFull
}

// IsChild 报告当前窗格是否处于子会话精简模式。
func (p *ChatPane) IsChild() bool {
	return p != nil && (p.Mode == ModeChild || p.Kind == PaneChild)
}

// IsPopout 报告当前窗格是否属于独立会话弹出窗口。
func (p *ChatPane) IsPopout() bool {
	return p != nil && (p.Mode == ModePopout || p.Kind == PanePopout)
}

// IsPopoutID 判断给定窗格 ID 是否属于独立会话弹出窗口。
func IsPopoutID(id string) bool {
	return strings.HasPrefix(id, PopoutPrefix)
}

// ScopedKey 生成带窗格 ID 前缀的稳定标识字符串，确保双分屏与子窗格的控件/浮层键互不碰撞。
func (p *ChatPane) ScopedKey(name string) string {
	id := PrimaryID
	if p != nil && p.ID != "" {
		id = p.ID
	}
	return "pane:" + id + ":" + name
}

// Manager 管理同一主窗口内的 Primary/Secondary 聊天窗格、激活焦点与同窗口会话互斥规则。
type Manager struct {
	Primary         *ChatPane
	Secondary       *ChatPane
	ActiveID        string
	primaryComposer *ComposerUIState
}

// BindPrimaryComposer 将主窗口唯一的主槽输入框事实源绑定到 Manager，使 Primary 始终零拷贝复用该容器。
func (m *Manager) BindPrimaryComposer(comp *ComposerUIState) {
	if m == nil || comp == nil {
		return
	}
	m.primaryComposer = comp
	if m.Primary != nil {
		m.Primary.Kind = PanePrimary
		if m.Primary.Composer == nil {
			m.Primary.Composer = comp
		}
	}
}

// EnsureInit 保证 Primary 窗格已就绪且 ActiveID 指向一个真实存在的非空窗格。
func (m *Manager) EnsureInit() {
	if m == nil {
		return
	}
	if m.Primary == nil {
		m.Primary = NewChatPaneWithComposer(PrimaryID, ModeFull, PanePrimary, m.primaryComposer)
	} else {
		if m.Primary.ID == "" {
			m.Primary.ID = PrimaryID
		}
		m.Primary.Kind = PanePrimary
		if m.Primary.Composer == nil {
			if m.primaryComposer != nil {
				m.Primary.Composer = m.primaryComposer
			} else {
				m.Primary.EnsureComposer()
			}
		}
	}
	if m.Secondary != nil {
		if m.Secondary.ID == "" {
			m.Secondary.ID = SecondaryID
		}
		m.Secondary.Kind = PaneSplit
		m.Secondary.EnsureComposer()
	}
	if m.PaneByID(m.ActiveID) == nil {
		m.ActiveID = m.Primary.ID
	}
}

// IsSplit 报告当前窗口是否处于双会话分屏状态。
func (m *Manager) IsSplit() bool {
	return m != nil && m.Secondary != nil
}

// PaneByID 按窗格标识查找对应的 ChatPane。
func (m *Manager) PaneByID(id string) *ChatPane {
	if m == nil || id == "" {
		return nil
	}
	if m.Primary != nil && m.Primary.ID == id {
		return m.Primary
	}
	if m.Secondary != nil && m.Secondary.ID == id {
		return m.Secondary
	}
	return nil
}

// Active 返回当前获得焦点的 ChatPane；若未初始化或 ActiveID 失效则回落 Primary。
func (m *Manager) Active() *ChatPane {
	if m == nil {
		return nil
	}
	if p := m.PaneByID(m.ActiveID); p != nil {
		return p
	}
	return m.Primary
}

// OtherPaneID 在双分屏状态下返回与 id 相对的另一窗格标识；单屏或未知 id 返回空串。
func (m *Manager) OtherPaneID(id string) string {
	if m == nil || m.Primary == nil || m.Secondary == nil {
		return ""
	}
	switch id {
	case m.Primary.ID:
		return m.Secondary.ID
	case m.Secondary.ID:
		return m.Primary.ID
	default:
		return ""
	}
}

// OtherPane 在双分屏状态下返回与 id 相对的另一 ChatPane。
func (m *Manager) OtherPane(id string) *ChatPane {
	return m.PaneByID(m.OtherPaneID(id))
}

// PaneForSession 返回正在展示指定非空会话 ID 的窗格；未打开或 sid 为空时返回 nil。
func (m *Manager) PaneForSession(sid string) *ChatPane {
	if m == nil || sid == "" {
		return nil
	}
	if m.Primary != nil && m.Primary.SessionID == sid {
		return m.Primary
	}
	if m.Secondary != nil && m.Secondary.SessionID == sid {
		return m.Secondary
	}
	return nil
}

// HasSession 判断指定非空会话 ID 是否已在当前窗口任意窗格中打开。
func (m *Manager) HasSession(sid string) bool {
	return m.PaneForSession(sid) != nil
}

// CanAssignSession 校验将 sid 分配给 paneID 是否满足同窗口会话互斥约束（空草稿 ID 允许共存）。
func (m *Manager) CanAssignSession(paneID, sid string) bool {
	if m == nil || m.PaneByID(paneID) == nil {
		return false
	}
	if sid == "" {
		return true
	}
	existing := m.PaneForSession(sid)
	return existing == nil || existing.ID == paneID
}

// AssignSession 在满足同窗口会话互斥约束时将指定窗格绑定到 sid，冲突或窗格不存在时返回 false。
func (m *Manager) AssignSession(paneID, sid string) bool {
	if !m.CanAssignSession(paneID, sid) {
		return false
	}
	p := m.PaneByID(paneID)
	p.SessionID = sid
	return true
}

// SetActive 将焦点切换到已存在的指定窗格，成功返回 true。
func (m *Manager) SetActive(id string) bool {
	if m == nil {
		return false
	}
	m.EnsureInit()
	p := m.PaneByID(id)
	if p == nil {
		return false
	}
	m.ActiveID = p.ID
	return true
}

// OpenSecondary 在当前窗口打开副分屏并绑定 sid；若 sid 已在主窗格打开则拒绝双开并返回主窗格与 false。
func (m *Manager) OpenSecondary(sid string) (*ChatPane, bool) {
	if m == nil {
		return nil, false
	}
	m.EnsureInit()
	if sid != "" && m.Primary != nil && m.Primary.SessionID == sid {
		m.ActiveID = m.Primary.ID
		return m.Primary, false
	}
	if m.Secondary == nil {
		m.Secondary = NewChatPaneWithComposer(SecondaryID, ModeFull, PaneSplit, NewComposerUIState())
	} else {
		m.Secondary.Kind = PaneSplit
		m.Secondary.EnsureComposer()
	}
	m.Secondary.SessionID = sid
	m.ActiveID = m.Secondary.ID
	return m.Secondary, true
}

// OpenOrFocusSession 在目标窗格打开 sid；若 sid 已在另一窗格打开则改为聚焦该已有窗格并返回 focusedExisting=true。
func (m *Manager) OpenOrFocusSession(paneID, sid string) (target *ChatPane, focusedExisting bool) {
	if m == nil {
		return nil, false
	}
	m.EnsureInit()
	if sid != "" {
		if existing := m.PaneForSession(sid); existing != nil && existing.ID != paneID {
			m.ActiveID = existing.ID
			return existing, true
		}
	}
	p := m.PaneByID(paneID)
	if p == nil {
		p = m.Active()
	}
	if p == nil {
		return nil, false
	}
	p.SessionID = sid
	m.ActiveID = p.ID
	return p, false
}

// ClosePane 在双分屏状态下关闭指定窗格并回退到单屏：关闭 Primary 时将 Secondary 晋升为 Primary。
func (m *Manager) ClosePane(id string) bool {
	if m == nil || m.Primary == nil || m.Secondary == nil {
		return false
	}
	switch id {
	case m.Secondary.ID:
		m.Secondary = nil
		m.ActiveID = m.Primary.ID
		return true
	case m.Primary.ID:
		promoted := m.Secondary
		if m.primaryComposer != nil && m.Primary.Composer == m.primaryComposer {
			m.Primary.SessionID = promoted.SessionID
			m.Primary.History = promoted.History
			m.Primary.HistoryIdx = promoted.HistoryIdx
			m.Primary.CollapsedApprovalID = promoted.CollapsedApprovalID
			m.Primary.Composer.CopyInteractiveStateFrom(promoted.EnsureComposer())
			m.Primary.ID = PrimaryID
			m.Primary.Kind = PanePrimary
			m.Secondary = nil
			m.ActiveID = PrimaryID
			return true
		}
		promoted.ID = PrimaryID
		promoted.Kind = PanePrimary
		m.Primary = promoted
		m.Secondary = nil
		m.ActiveID = PrimaryID
		return true
	default:
		return false
	}
}

// Swap 互换双分屏左右窗格的内容与会话归属，并保持焦点跟随原先激活的会话。
func (m *Manager) Swap() bool {
	if m == nil || m.Primary == nil || m.Secondary == nil {
		return false
	}
	wasPrimaryActive := m.ActiveID == m.Primary.ID
	if m.primaryComposer != nil && m.Primary.Composer == m.primaryComposer {
		m.Primary.SessionID, m.Secondary.SessionID = m.Secondary.SessionID, m.Primary.SessionID
		m.Primary.History, m.Secondary.History = m.Secondary.History, m.Primary.History
		m.Primary.HistoryIdx, m.Secondary.HistoryIdx = m.Secondary.HistoryIdx, m.Primary.HistoryIdx
		m.Primary.CollapsedApprovalID, m.Secondary.CollapsedApprovalID = m.Secondary.CollapsedApprovalID, m.Primary.CollapsedApprovalID
		SwapInteractiveState(m.Primary.EnsureComposer(), m.Secondary.EnsureComposer())
		m.Primary.ID, m.Primary.Kind = PrimaryID, PanePrimary
		m.Secondary.ID, m.Secondary.Kind = SecondaryID, PaneSplit
	} else {
		m.Primary, m.Secondary = m.Secondary, m.Primary
		m.Primary.ID, m.Primary.Kind = PrimaryID, PanePrimary
		m.Secondary.ID, m.Secondary.Kind = SecondaryID, PaneSplit
	}
	if wasPrimaryActive {
		m.ActiveID = SecondaryID
	} else {
		m.ActiveID = PrimaryID
	}
	return true
}

// VisibleSessionIDs 返回当前窗口全部可见窗格中的非空会话 ID 列表。
func (m *Manager) VisibleSessionIDs() []string {
	if m == nil {
		return nil
	}
	var ids []string
	if m.Primary != nil && m.Primary.SessionID != "" {
		ids = append(ids, m.Primary.SessionID)
	}
	if m.Secondary != nil && m.Secondary.SessionID != "" {
		ids = append(ids, m.Secondary.SessionID)
	}
	return ids
}
