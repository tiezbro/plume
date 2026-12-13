// split_state.go 定义主舞台双会话分屏的几何常量、错误哨兵、左右侧枚举、布局快照与操作结果值类型。
package pane

import (
	"errors"
	"math"
)

const (
	// SplitMinPaneWidth 是单个分屏窗格的最小逻辑像素宽度。
	SplitMinPaneWidth float32 = 320
	// SplitCompactMaxWidth 是紧凑窄屏窗口阈值（小于该宽度时禁止新开分屏并将已开分屏临时退化为单屏）。
	SplitCompactMaxWidth float32 = 760
	// SplitDividerWidth 是左右分屏中间 1px 语义竖线宽度。
	SplitDividerWidth float32 = 1
	// MinSplitStageWidth 是聊天主舞台能够同时渲染左右两屏与分割线的最小净宽（320 + 1 + 320 = 641）。
	MinSplitStageWidth float32 = SplitMinPaneWidth*2 + SplitDividerWidth

	// SplitDefaultShare 是未配置或双击重置后的默认左屏占比（仅内存态，不写盘）。
	SplitDefaultShare float32 = 0.5

	// SplitDragHitWidth 是分割线拖拽热区总宽度（左 1px + 右 8px，避让左屏滚动条）。
	SplitDragHitWidth float32 = 9
	// SplitDragHitLeft 是分割线拖拽热区向左延伸的逻辑像素宽度。
	SplitDragHitLeft float32 = 1
	// SplitDragHitRight 是分割线拖拽热区向右延伸的逻辑像素宽度。
	SplitDragHitRight float32 = 8

	// SplitKeyboardStepPx 是分割线聚焦后方向键单步调整像素步长。
	SplitKeyboardStepPx float32 = 16
	// SplitKeyboardFastStepPx 是分割线聚焦后 Shift+方向键快速调整像素步长。
	SplitKeyboardFastStepPx float32 = 64

	// SplitPaneLeftID 是左侧分屏窗格的稳定领域标识。
	SplitPaneLeftID = "left"
	// SplitPaneRightID 是右侧分屏窗格的稳定领域标识。
	SplitPaneRightID = "right"
)

var (
	// ErrSplitTooNarrow 表示当前窗口宽度小于 SplitCompactMaxWidth（760px），无法并排开启双屏。
	ErrSplitTooNarrow = errors.New("pane: window too narrow for split view")
	// ErrSplitNoOtherSession 表示当前不存在可并排打开的其他会话。
	ErrSplitNoOtherSession = errors.New("pane: no other session available")
	// ErrSplitEmptyTarget 表示请求分屏打开的目标会话 ID 为空。
	ErrSplitEmptyTarget = errors.New("pane: empty target session id")
)

// SplitSide 标识双分屏的左侧或右侧位置。
type SplitSide uint8

const (
	// SplitSideLeft 表示双分屏的左侧槽位。
	SplitSideLeft SplitSide = iota
	// SplitSideRight 表示双分屏的右侧槽位。
	SplitSideRight
)

// Opposite 返回与当前位置相对的另一侧。
func (s SplitSide) Opposite() SplitSide {
	if s == SplitSideLeft {
		return SplitSideRight
	}
	return SplitSideLeft
}

// PaneID 返回该侧对应的稳定窗格领域标识（"left" 或 "right"）。
func (s SplitSide) PaneID() string {
	if s == SplitSideRight {
		return SplitPaneRightID
	}
	return SplitPaneLeftID
}

// String 返回可读的侧别名称。
func (s SplitSide) String() string {
	return s.PaneID()
}

// SplitActionKind 枚举分屏控制器执行操作后向宿主舞台层发出的动作指令类型。
type SplitActionKind uint8

const (
	// SplitActionNone 表示无需改变现有舞台或会话绑定。
	SplitActionNone SplitActionKind = iota
	// SplitActionOpen 表示开启分屏并在目标侧载入会话。
	SplitActionOpen
	// SplitActionFocus 表示目标已是当前焦点会话，仅确保窗格同步。
	SplitActionFocus
	// SplitActionSwapFocus 表示原子互换左右焦点与非焦点侧。
	SplitActionSwapFocus
	// SplitActionSwitch 表示保持分屏并切换焦点侧会话。
	SplitActionSwitch
	// SplitActionClose 表示关闭指定分屏并退回单屏。
	SplitActionClose
	// SplitActionCollapse 表示因切离空白页或移除非焦点会话而自动收起分屏。
	SplitActionCollapse
	// SplitActionClearFocused 表示移除焦点会话后将焦点侧置为空白页并保留另一屏。
	SplitActionClearFocused
)

// String 返回动作指令的可读名称。
func (k SplitActionKind) String() string {
	switch k {
	case SplitActionOpen:
		return "open"
	case SplitActionFocus:
		return "focus"
	case SplitActionSwapFocus:
		return "swap_focus"
	case SplitActionSwitch:
		return "switch"
	case SplitActionClose:
		return "close"
	case SplitActionCollapse:
		return "collapse"
	case SplitActionClearFocused:
		return "clear_focused"
	default:
		return "none"
	}
}

// SplitState 是双会话分屏的不可变值快照：
// Active 为 true 时，焦点会话由宿主 CurrentID 表达并位于 FocusedSide，
// 非焦点会话为 OtherSessionID 并位于 OtherSide（恒等于 FocusedSide.Opposite()）。
type SplitState struct {
	Active         bool
	OtherSessionID string
	OtherSide      SplitSide
	Share          float32
	FocusedSide    SplitSide
}

// SplitPaneSlot 描述单帧布局计算产出的单个可见窗格槽位（含稳定 PaneID 与分配像素宽）。
type SplitPaneSlot struct {
	PaneID    string
	Side      SplitSide
	SessionID string
	Focused   bool
	Width     float32
}

// SplitLayout 描述单帧舞台布局计算结果：仅当 SplitRendered 为 true 时绘制左右双屏与 1px 分割线；
// 若 Active 为 true 但窗口或舞台过窄，Degraded 为 true，保留内存分屏态并临时以单屏呈现焦点窗格。
type SplitLayout struct {
	SplitRendered bool
	Degraded      bool
	Share         float32
	LeftWidth     float32
	RightWidth    float32
	DividerX      float32
	DividerWidth  float32
	Panes         []SplitPaneSlot
	FocusedPaneID string
}

// SplitOpenResult 描述 OpenSplit 执行后的状态变更与宿主执行指令。
type SplitOpenResult struct {
	Action        SplitActionKind
	NextCurrentID string
	ReadSessionID string // 焦点停留在空白页时，需要宿主顺带清除未读标记的对侧会话 ID
	SplitActive   bool
	State         SplitState
	Err           error
}

// SplitSelectResult 描述 SelectSession 执行后的焦点切换、原地对调或空白页自动收起指令。
type SplitSelectResult struct {
	Action        SplitActionKind
	NextCurrentID string
	SplitActive   bool
	State         SplitState
}

// SplitCloseResult 描述 CloseScreen 执行后关闭目标屏并回退单屏的指令。
type SplitCloseResult struct {
	Action          SplitActionKind
	NextCurrentID   string
	ClosedFocused   bool
	SurvivingPaneID string
	SplitActive     bool
	State           SplitState
}

// SplitToggleResult 描述 ToggleSplit 开关分屏的执行结果。
type SplitToggleResult struct {
	Action        SplitActionKind
	NextCurrentID string
	ReadSessionID string
	SplitActive   bool
	State         SplitState
	Err           error
}

// SplitFocusResult 描述 FocusOther 左右焦点互切的执行结果。
type SplitFocusResult struct {
	Action        SplitActionKind
	NextCurrentID string
	SplitActive   bool
	State         SplitState
}

// SplitRemoveResult 描述 OnSessionRemoved 处理会话删除或归档后的分屏联动结果。
type SplitRemoveResult struct {
	Action        SplitActionKind
	NextCurrentID string
	SplitActive   bool
	State         SplitState
}

// NormalizeSplitShare 校验分屏比例位于开区间 (0, 1)；无效值回退 SplitDefaultShare，实际宽度由 320px 像素下限钳制。
func NormalizeSplitShare(share float32) float32 {
	v := float64(share)
	if math.IsNaN(v) || math.IsInf(v, 0) || share <= 0 || share >= 1 {
		return SplitDefaultShare
	}
	return share
}

func clampSplitFloat32(v, lo, hi float32) float32 {
	if hi < lo {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
