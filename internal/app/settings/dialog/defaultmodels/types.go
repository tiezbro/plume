// types.go 定义「设置 › 默认模型」页的逻辑槽位、单轨宿主契约 Host 与交互状态 State。
package defaultmodels

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit/modelpicker"
)

// Slot 标识当前页 5 个默认模型选择器各自的逻辑槽位。
type Slot string

const (
	SlotNone     Slot = ""
	SlotChat     Slot = "chat"
	SlotImage    Slot = "image"
	SlotTitle    Slot = "title"
	SlotMemory   Slot = "memory"
	SlotSideChat Slot = "sidechat"
)

// Host 定义「设置 › 默认模型」页读取各场景默认模型与回写持久化的最小宿主契约。
type Host struct {
	DefaultChatModel  string // 当前生效或已保存的全局默认对话模型 ID
	DefaultImageModel string // 已保存的默认生图模型 ID（空串表示自动）
	TitleModel        string // 自动标题模型 ID（空串表示跟随当前会话模型）
	MemoryModel       string // 记忆整理模型 ID（空串表示跟随默认模型）
	SideChatModel     string // 侧边聊天默认模型 ID（空串表示跟随主会话）

	// MyGo 1.0 响应式读取器：保证模型增删、开关与减弱动效热更新。
	ChatModels         func() []modelpicker.Option
	ImageModels        func() []modelpicker.Option
	EffectiveImageHint func() string // 自动模式下实际命中的生图模型名称（可选）
	AutoTitleEnabled   func() bool   // 常规页自动生成会话标题开关状态
	MemoryAvailable    func() bool   // 长期记忆存储是否就绪
	MemoryAutoEnabled  func() bool   // 项目记忆与后台自动整理开关是否均开启
	SideChatEnabled    func() bool   // 内置侧边聊天插件是否处于启用态
	Reduced            func() bool

	OnSelectChatModel     func(modelID string)
	OnSelectImageModel    func(modelID string)
	OnSelectTitleModel    func(modelID string)
	OnSelectMemoryModel   func(modelID string) error
	OnSelectSideChatModel func(modelID string) error
	OnOpenModelsSettings  func()
}

// State 持有「设置 › 默认模型」页 5 个模型选择弹层的独立交互状态、记忆设置快照缓存与内联错误提示。
// 内部以 MyGo 1.0 信号驱动视图增量刷新；若外部直接改写导出字段，请调用 Notify() 或 SyncHost(host) 同步信号。
type State struct {
	Chat              modelpicker.State
	Image             modelpicker.State
	Title             modelpicker.State
	Memory            modelpicker.State
	SideChat          modelpicker.State
	MemoryLoaded      bool
	MemoryModel       string
	MemoryAutoEnabled bool
	ActionError       string

	// 内部 MyGo 1.0 细粒度响应式信号（随视图挂载惰性初始化，全部卸载后回收）。
	activeViews      int
	actionErrSig     *ui.Signal[string]
	chatModelSig     *ui.Signal[string]
	imageModelSig    *ui.Signal[string]
	titleModelSig    *ui.Signal[string]
	memoryModelSig   *ui.Signal[string]
	sideChatModelSig *ui.Signal[string]
	hostRev          *ui.Signal[uint64]
}

// NewState 创建「设置 › 默认模型」页的强类型状态实例。
func NewState() *State {
	return &State{}
}

func setSignalIfChanged(sig *ui.Signal[string], value string) {
	if sig != nil && sig.Peek() != value {
		sig.Set(value)
	}
}

// SetActionError 更新内联错误提示并同步内部 1.0 响应式信号。
func (s *State) SetActionError(msg string) {
	if s == nil {
		return
	}
	s.ActionError = msg
	setSignalIfChanged(s.actionErrSig, msg)
}

func (s *State) setChatModel(modelID string) {
	if s == nil {
		return
	}
	setSignalIfChanged(s.chatModelSig, strings.TrimSpace(modelID))
}

func (s *State) setImageModel(modelID string) {
	if s == nil {
		return
	}
	setSignalIfChanged(s.imageModelSig, strings.TrimSpace(modelID))
}

func (s *State) setTitleModel(modelID string) {
	if s == nil {
		return
	}
	setSignalIfChanged(s.titleModelSig, strings.TrimSpace(modelID))
}

func (s *State) setMemoryModel(modelID string) {
	if s == nil {
		return
	}
	trimmed := strings.TrimSpace(modelID)
	s.MemoryModel = trimmed
	setSignalIfChanged(s.memoryModelSig, trimmed)
}

func (s *State) setSideChatModel(modelID string) {
	if s == nil {
		return
	}
	setSignalIfChanged(s.sideChatModelSig, strings.TrimSpace(modelID))
}

// SyncHost 将宿主最新的 5 项默认模型配置与可选列表同步到当前已挂载视图的 1.0 信号（请在事件回调中调用）。
func (s *State) SyncHost(host Host) {
	if s == nil {
		return
	}
	s.setChatModel(host.DefaultChatModel)
	s.setImageModel(host.DefaultImageModel)
	s.setTitleModel(host.TitleModel)
	s.setMemoryModel(host.MemoryModel)
	s.setSideChatModel(host.SideChatModel)
	if s.hostRev != nil {
		s.hostRev.Set(s.hostRev.Peek() + 1)
	}
}

// Notify 将导出字段的最新变更同步到内部 1.0 信号，兼容直接修改 State 或子 modelpicker.State 字段的场景。
func (s *State) Notify() {
	if s == nil {
		return
	}
	setSignalIfChanged(s.actionErrSig, s.ActionError)
	setSignalIfChanged(s.memoryModelSig, strings.TrimSpace(s.MemoryModel))
	s.Chat.Notify()
	s.Image.Notify()
	s.Title.Notify()
	s.Memory.Notify()
	s.SideChat.Notify()
}

// pickerFor 返回指定槽位对应的共享模型选择器状态指针。
func (s *State) pickerFor(slot Slot) *modelpicker.State {
	if s == nil {
		return nil
	}
	switch slot {
	case SlotChat:
		return &s.Chat
	case SlotImage:
		return &s.Image
	case SlotTitle:
		return &s.Title
	case SlotMemory:
		return &s.Memory
	case SlotSideChat:
		return &s.SideChat
	default:
		return nil
	}
}

// ActiveSlot 返回当前处于展开态的模型选择器槽位（同一时刻至多展开一个）。
func (s *State) ActiveSlot() Slot {
	if s == nil {
		return SlotNone
	}
	for _, slot := range []Slot{SlotChat, SlotImage, SlotTitle, SlotMemory, SlotSideChat} {
		if st := s.pickerFor(slot); st != nil && st.Open {
			return slot
		}
	}
	return SlotNone
}

// HasChildOverlay 报告当前页是否展开了任一模型选择弹层（用于设置弹窗 Esc 与外侧点击拦截）。
func (s *State) HasChildOverlay() bool {
	return s.ActiveSlot() != SlotNone
}

// ToggleSlot 切换目标槽位弹层开关；展开前先收起其他槽位，确保屏幕上仅存在一个模型弹层。
func (s *State) ToggleSlot(target Slot) {
	if s == nil {
		return
	}
	st := s.pickerFor(target)
	if st == nil {
		return
	}
	wasOpen := st.Open
	s.ClosePickers()
	if !wasOpen {
		st.Toggle()
	}
}

// ClosePickers 关闭全部 5 个模型选择器的展开弹层。
func (s *State) ClosePickers() {
	if s == nil {
		return
	}
	s.Chat.Close()
	s.Image.Close()
	s.Title.Close()
	s.Memory.Close()
	s.SideChat.Close()
}

// ResetOverlays 在关闭设置弹窗或切换离开「默认模型」页时收起全部子浮层、失效记忆快照并清空旧错误提示。
func (s *State) ResetOverlays() {
	if s == nil {
		return
	}
	s.ClosePickers()
	s.MemoryLoaded = false
	s.SetActionError("")
}
