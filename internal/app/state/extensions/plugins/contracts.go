// contracts.go 定义侧栏、聊天卡片、命令面板、提及补全、划选与排队操作、输入框上方区、环境卡片、独立页、通知、设置导航与删除提示纯值 DTO。
// 所有结构体仅使用基础类型、纯值字段及既有低层 UI 句柄，绝不引用 *state.App。
package plugins

import (
	"encoding/json"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// SidebarBadge 描述侧边栏单条会话行右侧展示的语义角标（如分屏左/右标识或协作状态）。
type SidebarBadge struct {
	Key     string
	Label   string
	Tooltip string
	Icon    *ui.SVG
	Color   s.Color
	Muted   bool
}

// SidebarMenuPlacement 指定侧边栏会话菜单项挂载在主菜单还是「打开方式」子菜单中。
type SidebarMenuPlacement string

const (
	SidebarMenuMain   SidebarMenuPlacement = "main"
	SidebarMenuOpenIn SidebarMenuPlacement = "open_in"
)

// SidebarMenuItem 描述插件向侧边栏会话上下文菜单注入的单条菜单项。
type SidebarMenuItem struct {
	Key          string
	Placement    SidebarMenuPlacement
	Icon         *ui.SVG
	Title        string
	TrailingText string
	Disabled     bool
	Danger       bool
	OnClick      func()
}

// SidebarSessionReq 描述侧边栏渲染单条会话行或构建会话菜单时的纯值上下文。
type SidebarSessionReq struct {
	SessionID  string
	ParentID   string
	ProjectID  string
	Title      string
	Archived   bool
	Pinned     bool
	Running    bool
	IsChild    bool
	InTitleBar bool
}

// ToolCardReq 描述对话流内渲染单条工具调用卡片时的纯值上下文。
type ToolCardReq struct {
	PaneID        string
	SessionID     string
	CallID        string
	ToolName      string
	Input         json.RawMessage
	Partial       string
	LiveOutput    string
	Result        string
	Details       json.RawMessage
	Summary       string
	Status        string
	Pending       bool
	Done          bool
	IsError       bool
	DurationMs    int64
	StartedAt     time.Time
	Width         float32
	Popout        bool
	WindowID      string
	NewWebView    func(mygo.WebViewOptions) *mygo.WebView
	BuildFallback func()
}

// DeliveryRowReq 描述对话流内渲染后台投递、汇报或会话互通行时的纯值上下文。
type DeliveryRowReq struct {
	PaneID        string
	SessionID     string
	MessageSeq    int
	DeliveryKind  string
	SourceSession string
	TargetSession string
	ToolCallID    string
	Status        string
	Summary       string
	Body          string
	Details       json.RawMessage
	Width         float32
}

// PluginCmdKEntry 描述插件向 Cmd+K 快速命令面板注入的单条动作条目。
type PluginCmdKEntry struct {
	ID       string
	Group    string
	Title    string
	Subtitle string
	Keywords []string
	Icon     *ui.SVG
	Run      func()
}

// MentionQuery 描述输入框触发 @ 提及补全时的纯值查询上下文。
type MentionQuery struct {
	PaneID    string
	SessionID string
	CWD       string
	Query     string
}

// MentionItem 描述插件向 @ 提及补全浮层贡献的单条候选项（如子智能体角色提及）。
type MentionItem struct {
	ID           string
	InsertText   string
	Title        string
	Subtitle     string
	Category     string
	Icon         *ui.SVG
	AvatarKey    string             // 稳定彩绘头像判重键（空串表示使用单色 Icon）
	RenderAvatar func(size float32) // 可选彩绘头像渲染槽（非空时替换默认单色图标且保留多色）
	Priority     int
}

// SelectionActionReq 描述用户在聊天转录中划选文本时唤起悬浮工具栏的纯值上下文。
type SelectionActionReq struct {
	PaneID       string
	SessionID    string
	SelectedText string
	FromLabel    string
	IsChild      bool
}

// SelectionActionItem 描述划选悬浮工具栏中的单个扩展动作按钮（如「在侧边聊天中提问」）。
type SelectionActionItem struct {
	Key     string
	Label   string
	Tooltip string
	Icon    *ui.SVG
	OnClick func()
}

// QueueActionReq 描述排队消息条「更多」菜单的纯值请求上下文。
type QueueActionReq struct {
	PaneID    string
	SessionID string
	ItemID    string
	ItemText  string
	IsChild   bool
}

// QueueActionItem 描述排队消息条菜单中的单个扩展动作（如「在侧边聊天中打开」）。
type QueueActionItem struct {
	Key      string
	Label    string
	Icon     *ui.SVG
	Disabled bool
	OnClick  func()
}

// ComposerAboveReq 描述聊天输入框上方扩展条区域的纯值上下文。
type ComposerAboveReq struct {
	PaneID    string
	WindowID  string
	SessionID string
	CWD       string
	Width     float32
	Focused   bool
	IsChild   bool
}

// EnvironmentSectionReq 描述会话右上角环境卡片采集扩展分区时的纯值上下文。
type EnvironmentSectionReq struct {
	SessionID string
	CWD       string
	ProjectID string
	IsChild   bool
}

// RailPageSpec 声明插件向左侧侧栏贡献的一个顶层页面入口（如定时任务页）。
type RailPageSpec struct {
	ID             string
	Title          string
	Tooltip        string
	Icon           *ui.SVG
	BadgeCount     int
	Order          int
	NavPlacement   RailNavPlacement
	DefaultNavSlot RailNavSlot
}

// NotificationItem 描述插件向活动栏通知菜单贡献的单条状态或提醒项。
type NotificationItem struct {
	ID        string
	SessionID string
	Title     string
	Status    string
	Color     s.Color
	Unread    bool
	Priority  int
	OnClick   func()
}

// SessionDeleteNote 描述删除会话前由插件提供的结构化风险提示（如未提交 Worktree 改动或外部资源告警）。
type SessionDeleteNote struct {
	PluginID    string
	Title       string
	Detail      string
	Branch      string
	Uncommitted []string
	Unmerged    int
}

// SettingsNavEntry 描述插件动态注册到「设置」左侧导航栏与 Cmd+K 设置直达列表的分组条目。
type SettingsNavEntry struct {
	SectionID string
	PluginID  string
	GroupID   string
	Title     string
	Subtitle  string
	Icon      *ui.SVG
	Order     int
}
