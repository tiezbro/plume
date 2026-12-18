// Package uischema 定义 Plume 插件体系 v2 双层 UI 与原生轻槽位声明式契约。
// 本包严格保持纯 Go 标准库、零第三方依赖、零 cgo，且不引用 pkg/pluginapi。
//
// document.go 定义 v2 原生轻槽位文档、12 类声明式节点、语义枚举、安全上限常量与动作事件结构。
package uischema

import (
	"encoding/json"
	"math"
)

// SchemaVersion 等常量定义 UI Schema v2 的版本与文档/节点深度限额。
const (
	// SchemaVersion 是 Plume UI Schema v2 的固定版本号。
	SchemaVersion = 2
	// MaxDocumentBytes 是常规轻槽位 UI 文档或事件载荷的最大 UTF-8 JSON 字节数（64 KiB）。
	MaxDocumentBytes = 64 * 1024
	// MaxModalDocumentBytes 是原生模态窗（modal）UI 文档允许的最大 UTF-8 JSON 字节数（128 KiB）。
	MaxModalDocumentBytes = 128 * 1024
	// MaxCardGridItemsTotal 是单份文档中全部 card_grid 节点累计允许的最大卡片条目数。
	MaxCardGridItemsTotal = 256
	// MaxCardCornerActions 是单张卡片右上角允许声明的最大角标动作数。
	MaxCardCornerActions = 3
	// MaxInteractiveTargets 是单份文档中全部交互目标（普通控件、卡片点击、角标、新增卡、弹窗头/子表单动作）的累计上限。
	MaxInteractiveTargets = 1024
	// MaxImageRefLen 是受控图片不透明引用的最大长度。
	MaxImageRefLen = 128
	// MaxJSONDepth 是严格 JSON 解析的最大嵌套深度（覆盖 8 层原生节点树及其内嵌选项数组）。
	MaxJSONDepth = 24
	// MaxNodeDepth 是原生声明式节点树允许的最大嵌套深度。
	MaxNodeDepth = 8
	// MaxNodes 是单份文档允许的最大节点总数（含全部嵌套子节点）。
	MaxNodes = 128
	// MaxControls 是单份文档允许的最大交互控件总数（button/input/toggle/select）。
	MaxControls = 64
	// MaxOptions 是单个 select 节点允许的最大选项数。
	MaxOptions = 32
	// MaxRevision 是 revision 允许的最大安全整数 2^53 - 1。
	MaxRevision uint64 = 9007199254740991

	// MaxIDLen 是文档、槽位、控件与选项 ID 的最大 ASCII 长度。
	MaxIDLen = 64
	// MaxLabelRunes 是短标签、标题与选项文本的最大 Unicode 字符数。
	MaxLabelRunes = 128
	// MaxTooltipRunes 是副标题与提示语的最大 Unicode 字符数。
	MaxTooltipRunes = 256
	// MaxTextRunes 是多行正文与输入文本的最大 Unicode 字符数。
	MaxTextRunes = 2048
	// MaxIconLen 是图标名称标识的最大 ASCII 长度。
	MaxIconLen = 64
	// MaxURIRunes 是安全外部链接 URI 的最大 Unicode 字符数。
	MaxURIRunes = 1024
	// MaxGapPx 是行/栈容器节点间距的最大像素值。
	MaxGapPx = 32
	// MaxProgressMax 是进度条上限值的最大允许数值。
	MaxProgressMax = 1000000
	// MinPriority 与 MaxPriority 限定轻槽位排序优先级的合法区间。
	MinPriority = -10000
	MaxPriority = 10000
	// MaxSessionMarkRefreshMs 限定 session_mark 声明式行装饰自动刷新间隔上限（24 小时）。
	MaxSessionMarkRefreshMs = 86400000
)

// Tone 表示文本、徽章、提示块、键值对与进度条的语义色等级。
type Tone string

// ToneNeutral 等常量定义 UI Schema 节点的语义色阶枚举。
const (
	ToneNeutral Tone = "neutral"
	ToneInfo    Tone = "info"
	ToneSuccess Tone = "success"
	ToneWarning Tone = "warning"
	ToneDanger  Tone = "danger"
)

// Valid 报告语义色等级是否属于白名单枚举。
func (t Tone) Valid() bool {
	switch t {
	case ToneNeutral, ToneInfo, ToneSuccess, ToneWarning, ToneDanger:
		return true
	default:
		return false
	}
}

// ActionStyle 表示按钮节点的视觉层级。
type ActionStyle string

// StylePrimary 等常量定义交互按钮的视觉层级样式枚举。
const (
	StylePrimary   ActionStyle = "primary"
	StyleSecondary ActionStyle = "secondary"
	StyleGhost     ActionStyle = "ghost"
	StyleDanger    ActionStyle = "danger"
)

// Valid 报告按钮样式是否属于白名单枚举。
func (s ActionStyle) Valid() bool {
	switch s {
	case StylePrimary, StyleSecondary, StyleGhost, StyleDanger:
		return true
	default:
		return false
	}
}

// NodeKind 表示原生轻槽位声明式节点树支持的 12 类受控组件。
type NodeKind string

// NodeText 等常量定义声明式 UI Schema 支持的全部原生渲染节点类型。
const (
	NodeText     NodeKind = "text"
	NodeBadge    NodeKind = "badge"
	NodeButton   NodeKind = "button"
	NodeToggle   NodeKind = "toggle"
	NodeInput    NodeKind = "input"
	NodeSelect   NodeKind = "select"
	NodeRow      NodeKind = "row"
	NodeStack    NodeKind = "stack"
	NodeProgress NodeKind = "progress"
	NodeCallout  NodeKind = "callout"
	NodeDivider  NodeKind = "divider"
	NodeKV       NodeKind = "kv"
	NodeShortcut NodeKind = "shortcut"
	NodeCardGrid NodeKind = "card_grid"
	NodeImage    NodeKind = "image"
	NodeFileDrop NodeKind = "file_drop"
)

// MaxDocumentBytesForSlot 返回指定槽位允许的单份 UI 文档最大 UTF-8 JSON 字节数。
// 仅 SlotModal 放宽至 128 KiB，SlotSidebarFooter 与其余所有轻槽位维持 64 KiB。
func MaxDocumentBytesForSlot(slot SlotKind) int {
	if slot == SlotModal {
		return MaxModalDocumentBytes
	}
	return MaxDocumentBytes
}

// Valid 报告节点类型是否属于 v2 支持的全部原生组件。
func (k NodeKind) Valid() bool {
	switch k {
	case NodeText, NodeBadge, NodeButton, NodeToggle, NodeInput, NodeSelect,
		NodeRow, NodeStack, NodeProgress, NodeCallout, NodeDivider, NodeKV, NodeShortcut,
		NodeCardGrid, NodeImage, NodeFileDrop:
		return true
	default:
		return false
	}
}

// IsControl 报告节点是否为带全局唯一 ID 的交互控件。
func (k NodeKind) IsControl() bool {
	switch k {
	case NodeButton, NodeToggle, NodeInput, NodeSelect, NodeShortcut:
		return true
	default:
		return false
	}
}

// SessionMarkSpec 描述 session_mark 原生轻槽位的声明式侧栏行装饰契约。
// 仅允许在 Slot == SlotSessionMark 的文档上出现，经标准 ui.publish 校验与 uibatch 节流合批投递。
type SessionMarkSpec struct {
	Tone              Tone   `json:"tone,omitempty"`
	PillText          string `json:"pillText,omitempty"`
	PillIcon          string `json:"pillIcon,omitempty"`
	PillTooltip       string `json:"pillTooltip,omitempty"`
	PillMono          bool   `json:"pillMono,omitempty"`
	TrailingIcon      string `json:"trailingIcon,omitempty"`
	TrailingTooltip   string `json:"trailingTooltip,omitempty"`
	HideLeadingStatus bool   `json:"hideLeadingStatus,omitempty"`
	HideUpdatedAt     bool   `json:"hideUpdatedAt,omitempty"`
	HideDefaultBadges bool   `json:"hideDefaultBadges,omitempty"`
	RefreshAfterMs    int    `json:"refreshAfterMs,omitempty"`
}

// Clone 返回 SessionMarkSpec 的值拷贝副本。
func (m *SessionMarkSpec) Clone() *SessionMarkSpec {
	if m == nil {
		return nil
	}
	cp := *m
	return &cp
}

// Document 是 Plume UI Schema v2 原生轻槽位声明式文档的强类型 Go 镜像，不含任何 UI 句柄或回调。
type Document struct {
	SchemaVersion int              `json:"schemaVersion"`
	Slot          SlotKind         `json:"slot"`
	ID            string           `json:"id"`
	Title         string           `json:"title,omitempty"`
	Subtitle      string           `json:"subtitle,omitempty"`
	Priority      int              `json:"priority,omitempty"`
	Position      EnvPosition      `json:"position,omitempty"`
	Badge         string           `json:"badge,omitempty"`
	Icon          string           `json:"icon,omitempty"`
	Tooltip       string           `json:"tooltip,omitempty"`
	Disabled      bool             `json:"disabled,omitempty"`
	Nodes         []Node           `json:"nodes,omitempty"`
	SessionMark   *SessionMarkSpec `json:"sessionMark,omitempty"`
	StartPaneItem *StartPaneItem   `json:"startPaneItem,omitempty"`
	Footer        *FooterSpec      `json:"footer,omitempty"`
	Modal         *ModalSpec       `json:"modal,omitempty"`
	SubDialog     *SubDialogSpec   `json:"subDialog,omitempty"`
}

// EffectivePosition 返回 environment_section 文档的生效位置（缺省为 after_tools）。
func (d Document) EffectivePosition() EnvPosition {
	if d.Position == "" {
		return EnvPositionAfterTools
	}
	return d.Position
}

// Option 表示 select 节点中的一个已声明候选项。
type Option struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// Node 表示原生轻槽位声明式树中的单个节点。
// Value 按节点类型承载强类型标量：input/select/kv 为 string，toggle 为 bool，progress 为有限数值。
type Node struct {
	Kind            NodeKind      `json:"kind"`
	ID              string        `json:"id,omitempty"`
	Label           string        `json:"label,omitempty"`
	Key             string        `json:"key,omitempty"`
	Title           string        `json:"title,omitempty"`
	Text            string        `json:"text,omitempty"`
	Placeholder     string        `json:"placeholder,omitempty"`
	Tooltip         string        `json:"tooltip,omitempty"`
	Icon            string        `json:"icon,omitempty"`
	Href            string        `json:"href,omitempty"`
	Tone            Tone          `json:"tone,omitempty"`
	Style           ActionStyle   `json:"style,omitempty"`
	Value           any           `json:"value,omitempty"`
	Max             float64       `json:"max,omitempty"`
	Indeterminate   bool          `json:"indeterminate,omitempty"`
	Required        bool          `json:"required,omitempty"`
	Disabled        bool          `json:"disabled,omitempty"`
	Muted           bool          `json:"muted,omitempty"`
	Mono            bool          `json:"mono,omitempty"`
	Multiline       bool          `json:"multiline,omitempty"`
	Secret          bool          `json:"secret,omitempty"`
	RequiresGesture bool          `json:"requiresGesture,omitempty"`
	SubmitOnChange  bool          `json:"submitOnChange,omitempty"`
	Gap             int           `json:"gap,omitempty"`
	Align           string        `json:"align,omitempty"`
	Wrap            bool          `json:"wrap,omitempty"`
	Presentation    string        `json:"presentation,omitempty"`
	Options         []Option      `json:"options,omitempty"`
	Children        []Node        `json:"children,omitempty"`
	CardGrid        *CardGridSpec `json:"cardGrid,omitempty"`
	Image           *ImageSpec    `json:"image,omitempty"`
	FileDrop        *FileDropSpec `json:"fileDrop,omitempty"`
}

// EffectiveTone 返回节点的生效语义等级（缺省为 neutral）。
func (n Node) EffectiveTone() Tone {
	if n.Tone == "" {
		return ToneNeutral
	}
	return n.Tone
}

// EffectiveStyle 返回按钮节点的生效样式（缺省为 secondary）。
func (n Node) EffectiveStyle() ActionStyle {
	if n.Style == "" {
		return StyleSecondary
	}
	return n.Style
}

// EffectiveMax 返回 progress 节点的生效上限值（缺省为 100）。
func (n Node) EffectiveMax() float64 {
	if n.Max <= 0 {
		return 100
	}
	return n.Max
}

// StringValue 返回 input/select/kv 节点的字符串值。
func (n Node) StringValue() (string, bool) {
	s, ok := n.Value.(string)
	return s, ok
}

// BoolValue 返回 toggle 节点的布尔值。
func (n Node) BoolValue() (bool, bool) {
	b, ok := n.Value.(bool)
	return b, ok
}

// NumberValue 返回 progress 节点的有限浮点数值，兼容 Go 原生整数与浮点字面量。
func (n Node) NumberValue() (float64, bool) {
	switch v := n.Value.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		return v, true
	case float32:
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case int:
		return float64(v), true
	case int32:
		return float64(v), true
	case int64:
		return float64(v), true
	case uint:
		return float64(v), true
	case uint32:
		return float64(v), true
	case uint64:
		return float64(v), true
	default:
		return 0, false
	}
}

// Clone 返回 Node 及其子树的深拷贝。
func (n Node) Clone() Node {
	out := n
	if len(n.Options) > 0 {
		out.Options = make([]Option, len(n.Options))
		copy(out.Options, n.Options)
	}
	if len(n.Children) > 0 {
		out.Children = make([]Node, len(n.Children))
		for i := range n.Children {
			out.Children[i] = n.Children[i].Clone()
		}
	}
	if n.CardGrid != nil {
		out.CardGrid = n.CardGrid.Clone()
	}
	if n.Image != nil {
		out.Image = n.Image.Clone()
	}
	if n.FileDrop != nil {
		out.FileDrop = n.FileDrop.Clone()
	}
	return out
}

// Clone 返回 Document 的深拷贝，便于跨线程作为不可变快照投递给原生渲染树。
func (d Document) Clone() Document {
	out := d
	if len(d.Nodes) > 0 {
		out.Nodes = make([]Node, len(d.Nodes))
		for i := range d.Nodes {
			out.Nodes[i] = d.Nodes[i].Clone()
		}
	}
	if d.SessionMark != nil {
		out.SessionMark = d.SessionMark.Clone()
	}
	if d.StartPaneItem != nil {
		out.StartPaneItem = d.StartPaneItem.Clone()
	}
	if d.Footer != nil {
		out.Footer = d.Footer.Clone()
	}
	if d.Modal != nil {
		out.Modal = d.Modal.Clone()
	}
	if d.SubDialog != nil {
		out.SubDialog = d.SubDialog.Clone()
	}
	return out
}

// ActionEvent 是用户显式触发原生轻槽位文档动作后送回插件的事件载荷。
// Values 中每个键值必须是对应表单控件的标量类型（JSON string 或 JSON bool）。
type ActionEvent struct {
	DocumentID   string                     `json:"documentId"`
	Slot         SlotKind                   `json:"slot"`
	Revision     uint64                     `json:"revision"`
	ActionID     string                     `json:"actionId"`
	Values       map[string]json.RawMessage `json:"values"`
	GestureToken string                     `json:"gestureToken,omitempty"`
}

// MarshalJSON 确保空 Values 输出为 {} 而非 null。
func (e ActionEvent) MarshalJSON() ([]byte, error) {
	vals := e.Values
	if vals == nil {
		vals = map[string]json.RawMessage{}
	}
	type wireActionEvent struct {
		DocumentID   string                     `json:"documentId"`
		Slot         SlotKind                   `json:"slot"`
		Revision     uint64                     `json:"revision"`
		ActionID     string                     `json:"actionId"`
		Values       map[string]json.RawMessage `json:"values"`
		GestureToken string                     `json:"gestureToken,omitempty"`
	}
	return json.Marshal(wireActionEvent{
		DocumentID:   e.DocumentID,
		Slot:         e.Slot,
		Revision:     e.Revision,
		ActionID:     e.ActionID,
		Values:       vals,
		GestureToken: e.GestureToken,
	})
}
