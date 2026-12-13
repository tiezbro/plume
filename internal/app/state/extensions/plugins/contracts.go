// contracts.go 定义全部 14 类内置插件按需实现的 Contributor 扩展槽接口、事件订阅接口与纯值请求/响应结构体。
// 所有方法签名仅使用基础类型、纯值请求结构体及既有低层接口，绝不引用 *state.App。
package plugins

import (
	"encoding/json"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/environment"
	"plume/internal/core/agent"
	"plume/internal/core/commands"
	"plume/internal/infra/locales"
)

// 1. AgentContributor 向 Agent 内核贡献原生工具、执行钩子以及按会话过滤规则。
type AgentContributor interface {
	AgentTools() []agent.Tool
	AgentHooks() []agent.Hook
	AllowToolForSession(sessionID string, toolName string) bool
}

// PaneRenderReq 描述主舞台渲染单个会话窗格时的纯值请求参数。
type PaneRenderReq struct {
	PaneID     string
	SessionID  string
	Focused    bool
	Split      bool
	IsChild    bool
	Width      float32
	Height     float32
	HeaderSlot StageHeaderSlot
	OnFocus    func()
}

// StageHeaderSlot 描述单个窗格标题栏中由布局插件注入的右侧操作区（如关闭当前分屏按钮）。
type StageHeaderSlot struct {
	ShowClose bool
	CloseTip  func() string
	OnClose   func()
}

// StagePaneTopRowReq 描述分屏窗格在窗口顶行（macOS）或卡片首行（Windows/Linux）的标题栏渲染上下文。
type StagePaneTopRowReq struct {
	PaneID    string
	SessionID string
	Focused   bool
	Split     bool
	Side      string
	Width     float32
	Height    float32
	PadLeft   float32
	PadRight  float32
	CloseTip  func() string
	OnClose   func()
	OnFocus   func()
}

// StageTopRowContributor 由 StageLayoutContributor 可选实现，在 macOS 窗口顶行绘制双屏标题栏与 20px 居中竖线，
// 并报告当前帧在给定舞台宽度下是否实际并排渲染双屏。
type StageTopRowContributor interface {
	IsSplitRendered(winW, stageW float32) bool
	BuildStageTopRow(width, stageH, leftPad, rightPad float32, renderTitle func(req StagePaneTopRowReq)) bool
}

// 2. StageLayoutContributor 接管主聊天舞台的多窗格布局渲染、可见会话查询与当前激活会话解析。
type StageLayoutContributor interface {
	IsStageActive() bool
	ActiveSessionID() string
	VisibleSessionIDs() []string
	BuildStageBody(width, height float32, renderPane func(req PaneRenderReq)) bool
}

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

// 3. SidebarContributor 向侧边栏会话行角标、右键菜单与点击交互提供扩展点。
type SidebarContributor interface {
	SessionBadges(req SidebarSessionReq, m locales.Messages) []SidebarBadge
	SessionMenuItems(req SidebarSessionReq, m locales.Messages) []SidebarMenuItem
	InterceptSessionClick(sessionID string, mods ui.Modifiers) bool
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

// 4. ChatCardContributor 在聊天消息流中自定义工具卡片与后台投递行的渲染。
type ChatCardContributor interface {
	MatchToolCard(req ToolCardReq) bool
	BuildToolCard(m locales.Messages, req ToolCardReq)
	MatchDeliveryRow(req DeliveryRowReq) bool
	BuildDeliveryRow(m locales.Messages, req DeliveryRowReq)
}

// 5. PanelTabContributor 及相关面板契约定义于 contracts_panel.go。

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

// 6. CommandContributor 向 Cmd+K 命令面板、斜杠命令列表与全局快捷键路由贡献扩展能力。
type CommandContributor interface {
	CmdKEntries(sessionID string, m locales.Messages) []PluginCmdKEntry
	SlashCommands(m locales.Messages) []commands.Entry
	HandleGlobalShortcut(activeSessionID string) bool
}

// SlashCommandExecutor 可由实现了 CommandContributor 的插件按需实现，用于拦截并执行插件自注册斜杠命令。
type SlashCommandExecutor interface {
	ExecuteSlashCommand(sessionID, name, args string) bool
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

// 7. MentionContributor 向输入框 @ 提及自动补全贡献自定义候选项。
type MentionContributor interface {
	MentionItems(req MentionQuery, m locales.Messages) []MentionItem
}

// MentionVersionProvider 为可选扩展接口，供动态更新 @ 提及项（如智能体形象或角色定义）的插件提供递增版本号以精确失效补全缓存。
type MentionVersionProvider interface {
	MentionVersion() uint64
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

// 8. SelectionActionContributor 向聊天正文划选悬浮气泡追加扩展动作按钮。
type SelectionActionContributor interface {
	SelectionActions(req SelectionActionReq, m locales.Messages) []SelectionActionItem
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

// 9. QueueActionContributor 向主会话排队条菜单追加扩展动作。
type QueueActionContributor interface {
	QueueActions(req QueueActionReq, m locales.Messages) []QueueActionItem
}

// ComposerAboveReq 描述聊天输入框上方扩展条区域的纯值上下文。
type ComposerAboveReq struct {
	PaneID    string
	SessionID string
	CWD       string
	Width     float32
	Focused   bool
	IsChild   bool
}

// 10. ComposerAboveContributor 在聊天输入框上方按需渲染状态条或交互确认条。
type ComposerAboveContributor interface {
	BuildComposerAbove(m locales.Messages, req ComposerAboveReq)
}

// EnvironmentSectionReq 描述会话右上角环境卡片采集扩展分区时的纯值上下文。
type EnvironmentSectionReq struct {
	SessionID string
	CWD       string
	ProjectID string
	IsChild   bool
}

// 11. EnvironmentSectionContributor 向会话右上角环境卡片贡献自定义分区快照。
type EnvironmentSectionContributor interface {
	EnvironmentSections(req EnvironmentSectionReq, m locales.Messages) []environment.SectionSnapshot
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

// 12. RailPageContributor 向左侧活动栏注册并渲染独立主舞台页面。
type RailPageContributor interface {
	RailPages(m locales.Messages) []RailPageSpec
	BuildRailPage(m locales.Messages, pageID string, width, height float32)
}

// RailPageOverlayContributor 可由 RailPageContributor 按需实现，报告独立主舞台页面内是否正展示模态弹窗或下拉菜单，
// 以便宿主 Escape 快捷键优先交由页内弹窗消费，而非直接退出独立页。
type RailPageOverlayContributor interface {
	HasRailPageOverlay() bool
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

// 13. NotificationContributor 向活动栏通知菜单与未读角标计数贡献扩展条目。
type NotificationContributor interface {
	NotificationItems(m locales.Messages) []NotificationItem
}

// 14. SettingsContributor 在「设置 › 插件」或对应独立设置页中为当前插件渲染专属原生配置表单。
type SettingsContributor interface {
	BuildSettingsBody(m locales.Messages)
}

// GeneralSettingsContributor 允许内置插件向「设置 › 常规」行为分组贡献原生配置行（对齐 Electron page: "general"）。
type GeneralSettingsContributor interface {
	BuildGeneralSettingsRows(m locales.Messages)
}

// SettingsOverlayContributor 是 SettingsContributor 的可选扩展，用于将插件设置页的下拉浮层、
// 模态编辑器与确认弹窗挂载到宿主顶层 Overlay，防止外侧点击或 Escape 误关外层设置弹窗。
type SettingsOverlayContributor interface {
	HasSettingsOverlay() bool
	BuildSettingsOverlays(m locales.Messages)
	ResetSettingsOverlays()
}

// SessionEventSubscriber 接收宿主广播的会话、轮次、焦点与工作区生命周期事件。
type SessionEventSubscriber interface {
	OnSessionEvent(ev SessionEvent)
}

// LinkOpenerContributor 允许内置或外部插件接管外链或本地 HTML 链接打开行为（按优先级/后注册顺序路由，返回 handled=false 时继续向下游回退）。
type LinkOpenerContributor interface {
	OpenLink(rawURL, sessionID string, forceExternal bool) (handled bool, err error)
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

// DeleteNoteContributor 在用户删除会话前贡献需要确认的风险说明。
type DeleteNoteContributor interface {
	SessionDeleteNote(sessionID string) (SessionDeleteNote, bool)
}

// ComposerChipContributor 允许内置或外部插件在输入框工具区渲染状态小签。
type ComposerChipContributor interface {
	BuildComposerChips(sessionID string)
}

// ExternalSettingsProvider 允许宿主外部插件 UI 适配器按 pluginID 按需提供外部插件的设置页渲染。
type ExternalSettingsProvider interface {
	HasPluginSettings(pluginID string) bool
	BuildPluginSettingsBody(pluginID string)
}
