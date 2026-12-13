// collab_subsessions.go 定义 NativeViewChildSession（"child_session"）通用原生视图载荷、
// CapSessionsSubsession（"sessions.subsession"）父子任务调度动作与强类型 DTO、
// 以及 CapParentEnqueue（"parent.enqueue"）父会话排队投递动作与强类型 DTO。
package pluginapi

import "encoding/json"

// ChildSessionModeSingle 等常量定义 child_session 宿主原生视图支持的三种通用展示形态。
const (
	ChildSessionModeSingle         = "single"
	ChildSessionModeTabs           = "tabs"
	ChildSessionModeReadOnlyDetail = "readonly_detail"
)

// SubsessionActionLaunch 等常量定义 sessions.subsession 能力路由支持的全部 10 个动作名。
const (
	SubsessionActionLaunch       = "launch"
	SubsessionActionStart        = "start"
	SubsessionActionWait         = "wait"
	SubsessionActionReport       = "report"
	SubsessionActionRegisterTask = "register_task"
	SubsessionActionUpdateTask   = "update_task"
	SubsessionActionGetTask      = "get_task"
	SubsessionActionListTasks    = "list_tasks"
	SubsessionActionCancelTask   = "cancel_task"
	SubsessionActionListTools    = "list_tools"
)

// CollabTaskState 表示协作任务中心中单条父子或外部引擎任务的五态生命周期枚举。
type CollabTaskState string

// CollabTaskStateQueued 等常量定义协作任务生命周期的全部 5 个合法状态值。
const (
	CollabTaskStateQueued  CollabTaskState = "queued"
	CollabTaskStateRunning CollabTaskState = "running"
	CollabTaskStateDone    CollabTaskState = "done"
	CollabTaskStateFailed  CollabTaskState = "failed"
	CollabTaskStateStopped CollabTaskState = "stopped"
)

// ValidCollabTaskState 报告 s 是否为合法的协作任务生命周期状态枚举值。
func ValidCollabTaskState(s CollabTaskState) bool {
	switch s {
	case CollabTaskStateQueued, CollabTaskStateRunning, CollabTaskStateDone,
		CollabTaskStateFailed, CollabTaskStateStopped:
		return true
	default:
		return false
	}
}

// IsActive 报告任务是否仍处于排队或运行中的活跃阶段。
func (s CollabTaskState) IsActive() bool {
	return s == CollabTaskStateQueued || s == CollabTaskStateRunning
}

// IsTerminal 报告任务是否已进入完成、失败或停止终态。
func (s CollabTaskState) IsTerminal() bool {
	return s == CollabTaskStateDone || s == CollabTaskStateFailed || s == CollabTaskStateStopped
}

// CollabTaskOrigin 表示协作任务的创建与运行来源枚举。
type CollabTaskOrigin string

// CollabTaskOriginLocal 等常量定义协作任务的全部 4 种合法来源分类。
const (
	CollabTaskOriginLocal          CollabTaskOrigin = "local"
	CollabTaskOriginProviderNative CollabTaskOrigin = "provider_native"
	CollabTaskOriginSideChat       CollabTaskOrigin = "sidechat"
	CollabTaskOriginSpawn          CollabTaskOrigin = "spawn"
)

// ValidCollabTaskOrigin 报告 o 是否为合法的协作任务来源枚举值。
func ValidCollabTaskOrigin(o CollabTaskOrigin) bool {
	switch o {
	case CollabTaskOriginLocal, CollabTaskOriginProviderNative,
		CollabTaskOriginSideChat, CollabTaskOriginSpawn:
		return true
	default:
		return false
	}
}

// ParentEnqueueActionEnqueue 等常量定义 parent.enqueue 能力路由支持的全部 5 个动作名。
const (
	ParentEnqueueActionEnqueue = "enqueue"
	ParentEnqueueActionSend    = "send"
	ParentEnqueueActionSteer   = "steer"
	ParentEnqueueActionClear   = "clear"
	ParentEnqueueActionList    = "list"
)

// ParentDeliverModeEnqueue 等常量定义父会话投递请求的显式投递模式取值。
const (
	ParentDeliverModeEnqueue = "enqueue"
	ParentDeliverModeSend    = "send"
	ParentDeliverModeSteer   = "steer"
)

// ValidParentDeliverMode 报告 mode 是否为合法的父会话投递模式枚举值。
func ValidParentDeliverMode(mode string) bool {
	switch mode {
	case ParentDeliverModeEnqueue, ParentDeliverModeSend, ParentDeliverModeSteer:
		return true
	default:
		return false
	}
}

// ChildSessionBadge 描述 child_session 宿主原生视图顶部或标签旁的通用状态徽章（零 PluginID 硬编码）。
type ChildSessionBadge struct {
	ID      string `json:"id,omitempty"`
	Label   string `json:"label"`
	Tone    string `json:"tone,omitempty"`
	Icon    string `json:"icon,omitempty"`
	Tooltip string `json:"tooltip,omitempty"`
}

// ChildSessionAction 描述 child_session 宿主原生视图头部、空态或横幅中的通用可触发动作按钮。
type ChildSessionAction struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Icon     string `json:"icon,omitempty"`
	Tone     string `json:"tone,omitempty"`
	Tooltip  string `json:"tooltip,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
	Active   bool   `json:"active,omitempty"`
	Confirm  string `json:"confirm,omitempty"`
}

// ChildSessionBanner 描述显示在 child_session 视图顶部或输入框上方的状态条、提示条或派单进度条。
type ChildSessionBanner struct {
	ID        string               `json:"id,omitempty"`
	Tone      string               `json:"tone,omitempty"`
	Icon      string               `json:"icon,omitempty"`
	Title     string               `json:"title,omitempty"`
	Text      string               `json:"text"`
	DismissID string               `json:"dismissId,omitempty"`
	Actions   []ChildSessionAction `json:"actions,omitempty"`
}

// ChildSessionTabItem 描述多标签 child_session 原生视图中的单个标签条目与会话/任务状态摘要。
type ChildSessionTabItem struct {
	ID              string              `json:"id"`
	SessionID       string              `json:"sessionId,omitempty"`
	TaskID          string              `json:"taskId,omitempty"`
	Title           string              `json:"title"`
	Subtitle        string              `json:"subtitle,omitempty"`
	Icon            string              `json:"icon,omitempty"`
	State           CollabTaskState     `json:"state,omitempty"`
	Tone            string              `json:"tone,omitempty"`
	Unread          bool                `json:"unread,omitempty"`
	WaitingApproval bool                `json:"waitingApproval,omitempty"`
	Closable        bool                `json:"closable,omitempty"`
	Badges          []ChildSessionBadge `json:"badges,omitempty"`
}

// ChildSessionViewState 描述面向 NativeViewChildSession（"child_session"）宿主原生视图的通用渲染状态。
// 同时覆盖单子会话视图、多标签侧聊视图以及无真实子会话（provider_native）的子智能体只读详情，零 PluginID 硬编码。
type ChildSessionViewState struct {
	ViewKind             NativeViewKind        `json:"viewKind,omitempty"`
	Mode                 string                `json:"mode,omitempty"`
	PaneID               string                `json:"paneId,omitempty"`
	ParentSessionID      string                `json:"parentSessionId,omitempty"`
	SessionID            string                `json:"sessionId,omitempty"`
	TaskID               string                `json:"taskId,omitempty"`
	Title                string                `json:"title,omitempty"`
	Subtitle             string                `json:"subtitle,omitempty"`
	Icon                 string                `json:"icon,omitempty"`
	State                CollabTaskState       `json:"state,omitempty"`
	Origin               CollabTaskOrigin      `json:"origin,omitempty"`
	Provider             string                `json:"provider,omitempty"`
	MascotState          string                `json:"mascotState,omitempty"`
	ReadOnly             bool                  `json:"readOnly,omitempty"`
	SteerMode            bool                  `json:"steerMode,omitempty"`
	ComposerDisabled     bool                  `json:"composerDisabled,omitempty"`
	ReadOnlyModelBadge   bool                  `json:"readOnlyModelBadge,omitempty"`
	ModelBadgeTip        string                `json:"modelBadgeTip,omitempty"`
	Popout               bool                  `json:"popout,omitempty"`
	Placeholder          string                `json:"placeholder,omitempty"`
	ClaimApprovals       bool                  `json:"claimApprovals,omitempty"`
	ClaimOwner           string                `json:"claimOwner,omitempty"`
	Tabs                 []ChildSessionTabItem `json:"tabs,omitempty"`
	ActiveTabID          string                `json:"activeTabId,omitempty"`
	AllowAddTab          bool                  `json:"allowAddTab,omitempty"`
	AddTabActionID       string                `json:"addTabActionId,omitempty"`
	SelectTabActionID    string                `json:"selectTabActionId,omitempty"`
	CloseTabActionID     string                `json:"closeTabActionId,omitempty"`
	Badges               []ChildSessionBadge   `json:"badges,omitempty"`
	HeaderActions        []ChildSessionAction  `json:"headerActions,omitempty"`
	TopBanners           []ChildSessionBanner  `json:"topBanners,omitempty"`
	AboveComposerBanners []ChildSessionBanner  `json:"aboveComposerBanners,omitempty"`
	Prompt               string                `json:"prompt,omitempty"`
	CurrentActivity      string                `json:"currentActivity,omitempty"`
	ActivityLog          []string              `json:"activityLog,omitempty"`
	ResultText           string                `json:"resultText,omitempty"`
	ErrorText            string                `json:"errorText,omitempty"`
	Yielded              json.RawMessage       `json:"yielded,omitempty"`
	YieldWarnings        []string              `json:"yieldWarnings,omitempty"`
	EmptyTitle           string                `json:"emptyTitle,omitempty"`
	EmptyDescription     string                `json:"emptyDescription,omitempty"`
	EmptyActions         []ChildSessionAction  `json:"emptyActions,omitempty"`
	UpdatedAtUnixMs      int64                 `json:"updatedAtUnixMs,omitempty"`
}

// CollabTaskSnapshot 描述任务中心账本中单条协作任务的完整只读快照。
// 同时覆盖拥有真实 ChildSessionID 的本地子会话任务，以及 ChildSessionID 为空的外部引擎原生任务（provider_native）。
type CollabTaskSnapshot struct {
	ID              string           `json:"id"`
	ParentSessionID string           `json:"parentSessionId"`
	ChildSessionID  string           `json:"childSessionId,omitempty"`
	ToolCallID      string           `json:"toolCallId,omitempty"`
	Owner           string           `json:"owner,omitempty"`
	Origin          CollabTaskOrigin `json:"origin,omitempty"`
	Agent           string           `json:"agent,omitempty"`
	Description     string           `json:"description,omitempty"`
	Prompt          string           `json:"prompt,omitempty"`
	CWD             string           `json:"cwd,omitempty"`
	Model           string           `json:"model,omitempty"`
	Thinking        string           `json:"thinking,omitempty"`
	PinModel        bool             `json:"pinModel,omitempty"`
	State           CollabTaskState  `json:"state"`
	StopReason      string           `json:"stopReason,omitempty"`
	Error           string           `json:"error,omitempty"`
	ResultText      string           `json:"resultText,omitempty"`
	Yielded         json.RawMessage  `json:"yielded,omitempty"`
	YieldWarnings   []string         `json:"yieldWarnings,omitempty"`
	Resumable       bool             `json:"resumable,omitempty"`
	Reported        *bool            `json:"reported,omitempty"`
	ResumedCount    int              `json:"resumedCount,omitempty"`
	Provider        string           `json:"provider,omitempty"`
	NativeID        string           `json:"nativeId,omitempty"`
	NativeTurnID    string           `json:"nativeTurnId,omitempty"`
	CurrentActivity string           `json:"currentActivity,omitempty"`
	ToolCallCount   int              `json:"toolCallCount,omitempty"`
	ActivityLog     []string         `json:"activityLog,omitempty"`
	CreatedAt       int64            `json:"createdAt,omitempty"`
	StartedAt       int64            `json:"startedAt,omitempty"`
	UpdatedAt       int64            `json:"updatedAt,omitempty"`
	FinishedAt      int64            `json:"finishedAt,omitempty"`
}

// IsProviderNative 报告该任务是否由外部执行引擎原生运行（通常无本地 ChildSessionID）。
func (t CollabTaskSnapshot) IsProviderNative() bool {
	return t.Origin == CollabTaskOriginProviderNative
}

// SubsessionLaunchRequest 描述原子派生子会话或顶层关联会话的完整事务参数（sessions.subsession/launch）。
// 宿主据此串联会话创建、上下文 Fork、可选隔离 Worktree 建树与初始化脚本、角色工具边界、任务登记与回传关系，
// 任一步骤失败时由宿主统一执行回滚补偿，避免残留孤儿会话或工作树。
type SubsessionLaunchRequest struct {
	ParentSessionID    string   `json:"parentSessionId,omitempty"`
	ProjectID          string   `json:"projectId,omitempty"`
	CWD                string   `json:"cwd,omitempty"`
	Owner              string   `json:"owner,omitempty"`
	Kind               string   `json:"kind,omitempty"`
	Title              string   `json:"title,omitempty"`
	Name               string   `json:"name,omitempty"`
	Prompt             string   `json:"prompt,omitempty"`
	StartTurn          bool     `json:"startTurn,omitempty"`
	Model              string   `json:"model,omitempty"`
	ThinkingEffort     string   `json:"thinkingEffort,omitempty"`
	PinModel           bool     `json:"pinModel,omitempty"`
	ForkFromSessionID  string   `json:"forkFromSessionId,omitempty"`
	ForkUpToSeq        int      `json:"forkUpToSeq,omitempty"`
	UseWorktree        bool     `json:"useWorktree,omitempty"`
	WorktreeBranch     string   `json:"worktreeBranch,omitempty"`
	WorktreeBase       string   `json:"worktreeBase,omitempty"`
	RunWorktreeInit    bool     `json:"runWorktreeInit,omitempty"`
	ReportBack         bool     `json:"reportBack,omitempty"`
	AutoArchive        bool     `json:"autoArchive,omitempty"`
	OriginLabel        string   `json:"originLabel,omitempty"`
	CallIn             string   `json:"callIn,omitempty"`
	Role               string   `json:"role,omitempty"`
	ReadOnly           bool     `json:"readOnly,omitempty"`
	ToolAllowlist      []string `json:"toolAllowlist,omitempty"`
	ToolDenylist       []string `json:"toolDenylist,omitempty"`
	SystemPromptAppend string   `json:"systemPromptAppend,omitempty"`
	TaskID             string   `json:"taskId,omitempty"`
	ToolCallID         string   `json:"toolCallId,omitempty"`
	Description        string   `json:"description,omitempty"`
	Steward            string   `json:"steward,omitempty"`
}

// SubsessionLaunchResponse 描述原子派生子会话或关联会话成功后的会话标识、工作树元信息与可选任务快照（sessions.subsession/launch）。
type SubsessionLaunchResponse struct {
	OK              bool                `json:"ok,omitempty"`
	SessionID       string              `json:"sessionId"`
	ParentSessionID string              `json:"parentSessionId,omitempty"`
	TaskID          string              `json:"taskId,omitempty"`
	Title           string              `json:"title,omitempty"`
	Name            string              `json:"name,omitempty"`
	CWD             string              `json:"cwd,omitempty"`
	Model           string              `json:"model,omitempty"`
	WorktreePath    string              `json:"worktreePath,omitempty"`
	WorktreeBranch  string              `json:"worktreeBranch,omitempty"`
	WorktreeBase    string              `json:"worktreeBase,omitempty"`
	TurnID          string              `json:"turnId,omitempty"`
	Task            *CollabTaskSnapshot `json:"task,omitempty"`
}

// SubsessionStartRequest 描述向已创建的子会话发送首轮或续跑提示词的请求载荷（sessions.subsession/start）。
type SubsessionStartRequest struct {
	SessionID      string `json:"sessionId"`
	Prompt         string `json:"prompt,omitempty"`
	Model          string `json:"model,omitempty"`
	ThinkingEffort string `json:"thinkingEffort,omitempty"`
	IsContinue     bool   `json:"isContinue,omitempty"`
	TaskID         string `json:"taskId,omitempty"`
}

// SubsessionStartResponse 描述启动或续跑子会话回合后的确认响应（sessions.subsession/start）。
type SubsessionStartResponse struct {
	OK        bool            `json:"ok"`
	SessionID string          `json:"sessionId"`
	TurnID    string          `json:"turnId,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
}

// SubsessionWaitRequest 描述阻塞等待目标子会话或协作任务收敛的请求载荷（sessions.subsession/wait）。
type SubsessionWaitRequest struct {
	SessionID string `json:"sessionId,omitempty"`
	TaskID    string `json:"taskId,omitempty"`
	TimeoutMs int64  `json:"timeoutMs,omitempty"`
}

// SubsessionWaitResponse 描述等待子会话或协作任务结束后的状态与结果快照（sessions.subsession/wait）。
type SubsessionWaitResponse struct {
	SessionID string              `json:"sessionId,omitempty"`
	TaskID    string              `json:"taskId,omitempty"`
	State     CollabTaskState     `json:"state,omitempty"`
	TimedOut  bool                `json:"timedOut,omitempty"`
	Result    json.RawMessage     `json:"result,omitempty"`
	Task      *CollabTaskSnapshot `json:"task,omitempty"`
}

// SubsessionReportRequest 描述读取目标子会话或协作任务最终汇报摘要的请求载荷（sessions.subsession/report）。
type SubsessionReportRequest struct {
	SessionID string `json:"sessionId,omitempty"`
	TaskID    string `json:"taskId,omitempty"`
}

// SubsessionReportResponse 描述目标子会话或协作任务的汇报摘要、输出文本与完整任务快照（sessions.subsession/report）。
type SubsessionReportResponse struct {
	SessionID  string              `json:"sessionId,omitempty"`
	TaskID     string              `json:"taskId,omitempty"`
	State      CollabTaskState     `json:"state,omitempty"`
	Summary    string              `json:"summary,omitempty"`
	ResultText string              `json:"resultText,omitempty"`
	Report     json.RawMessage     `json:"report,omitempty"`
	Task       *CollabTaskSnapshot `json:"task,omitempty"`
}

// SubsessionRegisterTaskRequest 描述向宿主任务中心账本登记一条协作任务的请求载荷（sessions.subsession/register_task）。
type SubsessionRegisterTaskRequest struct {
	Task CollabTaskSnapshot `json:"task"`
}

// SubsessionRegisterTaskResponse 描述协作任务登记完成后的规范化快照与账本版本号（sessions.subsession/register_task）。
type SubsessionRegisterTaskResponse struct {
	Task    CollabTaskSnapshot `json:"task"`
	Version uint64             `json:"version,omitempty"`
}

// SubsessionUpdateTaskRequest 描述按字段增量更新已登记协作任务状态、活动日志或终态产物的请求载荷（sessions.subsession/update_task）。
type SubsessionUpdateTaskRequest struct {
	TaskID          string          `json:"taskId"`
	ParentSessionID string          `json:"parentSessionId,omitempty"`
	ChildSessionID  string          `json:"childSessionId,omitempty"`
	State           CollabTaskState `json:"state,omitempty"`
	StopReason      string          `json:"stopReason,omitempty"`
	Error           *string         `json:"error,omitempty"`
	ResultText      *string         `json:"resultText,omitempty"`
	Yielded         json.RawMessage `json:"yielded,omitempty"`
	YieldWarnings   []string        `json:"yieldWarnings,omitempty"`
	Resumable       *bool           `json:"resumable,omitempty"`
	Reported        *bool           `json:"reported,omitempty"`
	ResumedCount    *int            `json:"resumedCount,omitempty"`
	CurrentActivity *string         `json:"currentActivity,omitempty"`
	ToolCallCount   *int            `json:"toolCallCount,omitempty"`
	AppendActivity  []string        `json:"appendActivity,omitempty"`
	ActivityLog     []string        `json:"activityLog,omitempty"`
	MemoryOnly      bool            `json:"memoryOnly,omitempty"`
}

// SubsessionUpdateTaskResponse 描述增量更新协作任务后的最新快照与账本版本号（sessions.subsession/update_task）。
type SubsessionUpdateTaskResponse struct {
	Task    CollabTaskSnapshot `json:"task"`
	Version uint64             `json:"version,omitempty"`
}

// SubsessionGetTaskRequest 描述按任务 ID、子会话 ID、工具调用 ID 或解析关键词查询单条协作任务的请求载荷（sessions.subsession/get_task）。
type SubsessionGetTaskRequest struct {
	TaskID          string `json:"taskId,omitempty"`
	ParentSessionID string `json:"parentSessionId,omitempty"`
	ChildSessionID  string `json:"childSessionId,omitempty"`
	ToolCallID      string `json:"toolCallId,omitempty"`
	Query           string `json:"query,omitempty"`
}

// SubsessionGetTaskResponse 描述查询单条协作任务的命中标记与快照载荷（sessions.subsession/get_task）。
type SubsessionGetTaskResponse struct {
	Found bool                `json:"found"`
	Task  *CollabTaskSnapshot `json:"task,omitempty"`
}

// SubsessionListTasksRequest 描述按父会话、归属方、来源或状态筛选协作任务列表的请求载荷（sessions.subsession/list_tasks）。
type SubsessionListTasksRequest struct {
	ParentSessionID string           `json:"parentSessionId,omitempty"`
	Owner           string           `json:"owner,omitempty"`
	Origin          CollabTaskOrigin `json:"origin,omitempty"`
	State           CollabTaskState  `json:"state,omitempty"`
	ActiveOnly      bool             `json:"activeOnly,omitempty"`
	IncludeAll      bool             `json:"includeAll,omitempty"`
}

// SubsessionListTasksResponse 描述协作任务列表及所属父会话或全局账本版本号（sessions.subsession/list_tasks）。
type SubsessionListTasksResponse struct {
	ParentSessionID string               `json:"parentSessionId,omitempty"`
	Tasks           []CollabTaskSnapshot `json:"tasks"`
	Version         uint64               `json:"version,omitempty"`
}

// SubsessionCancelTaskRequest 描述取消单条协作任务或批量取消父会话下活跃任务的请求载荷（sessions.subsession/cancel_task）。
type SubsessionCancelTaskRequest struct {
	TaskID          string `json:"taskId,omitempty"`
	ParentSessionID string `json:"parentSessionId,omitempty"`
	ChildSessionID  string `json:"childSessionId,omitempty"`
	Reason          string `json:"reason,omitempty"`
	StopSession     bool   `json:"stopSession,omitempty"`
	CancelAll       bool   `json:"cancelAll,omitempty"`
}

// SubsessionCancelTaskResponse 描述取消协作任务后的影响数量、被取消 ID 列表与最新任务快照（sessions.subsession/cancel_task）。
type SubsessionCancelTaskResponse struct {
	OK           bool                `json:"ok"`
	Cancelled    int                 `json:"cancelled"`
	Task         *CollabTaskSnapshot `json:"task,omitempty"`
	CancelledIDs []string            `json:"cancelledIds,omitempty"`
	Version      uint64              `json:"version,omitempty"`
}

// SubsessionToolInfo 描述子会话角色可访问或可筛选的单个宿主/插件/MCP 工具元信息。
type SubsessionToolInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Source      string `json:"source,omitempty"`
	PluginID    string `json:"pluginId,omitempty"`
	ReadOnly    bool   `json:"readOnly,omitempty"`
	Mutating    bool   `json:"mutating,omitempty"`
	Category    string `json:"category,omitempty"`
}

// SubsessionListToolsRequest 描述按会话与角色读写/黑白名单约束查询可用工具清单的请求载荷（sessions.subsession/list_tools）。
type SubsessionListToolsRequest struct {
	SessionID  string   `json:"sessionId,omitempty"`
	ReadOnly   bool     `json:"readOnly,omitempty"`
	Allowlist  []string `json:"allowlist,omitempty"`
	Denylist   []string `json:"denylist,omitempty"`
	IncludeMCP bool     `json:"includeMcp,omitempty"`
}

// SubsessionListToolsResponse 描述按角色权限过滤后的子会话可用工具元信息列表（sessions.subsession/list_tools）。
type SubsessionListToolsResponse struct {
	Tools []SubsessionToolInfo `json:"tools"`
}

// ParentEnqueueRequest 描述子会话或协作插件向父会话排队投递、立即发送或插话的请求载荷（parent.enqueue/{enqueue,send,steer}）。
type ParentEnqueueRequest struct {
	ParentSessionID string `json:"parentSessionId,omitempty"`
	SessionID       string `json:"sessionId,omitempty"`
	ChildID         string `json:"childId,omitempty"`
	TaskID          string `json:"taskId,omitempty"`
	Origin          string `json:"origin,omitempty"`
	Title           string `json:"title,omitempty"`
	Text            string `json:"text"`
	DisplayText     string `json:"displayText,omitempty"`
	Steer           bool   `json:"steer,omitempty"`
	DeliverMode     string `json:"deliverMode,omitempty"`
	PumpIfIdle      bool   `json:"pumpIfIdle,omitempty"`
}

// ParentEnqueueResponse 描述父会话队列写入、发送或空转推泵后的确认响应（parent.enqueue/{enqueue,send,steer}）。
type ParentEnqueueResponse struct {
	OK              bool   `json:"ok"`
	ParentSessionID string `json:"parentSessionId,omitempty"`
	SessionID       string `json:"sessionId,omitempty"`
	TurnID          string `json:"turnId,omitempty"`
	QueueItemID     string `json:"queueItemId,omitempty"`
	Queued          bool   `json:"queued,omitempty"`
	Pumped          bool   `json:"pumped,omitempty"`
	QueueLen        int    `json:"queueLen,omitempty"`
}

// ParentEnqueueClearRequest 描述按父会话、来源、子会话或任务维度清理父队列条目的请求载荷（parent.enqueue/clear）。
type ParentEnqueueClearRequest struct {
	ParentSessionID string `json:"parentSessionId,omitempty"`
	SessionID       string `json:"sessionId,omitempty"`
	ChildID         string `json:"childId,omitempty"`
	TaskID          string `json:"taskId,omitempty"`
	QueueItemID     string `json:"queueItemId,omitempty"`
	Origin          string `json:"origin,omitempty"`
}

// ParentEnqueueClearResponse 描述清理父会话队列条目后的统计计数与剩余长度（parent.enqueue/clear）。
type ParentEnqueueClearResponse struct {
	OK              bool     `json:"ok"`
	ParentSessionID string   `json:"parentSessionId,omitempty"`
	SessionID       string   `json:"sessionId,omitempty"`
	Cleared         int      `json:"cleared"`
	RemovedIDs      []string `json:"removedIds,omitempty"`
	QueueLen        int      `json:"queueLen,omitempty"`
}

// ParentEnqueueItem 描述父会话队列中的单条可追踪排队条目快照。
type ParentEnqueueItem struct {
	QueueItemID string `json:"queueItemId"`
	Text        string `json:"text"`
	Title       string `json:"title,omitempty"`
	DisplayText string `json:"displayText,omitempty"`
	Origin      string `json:"origin,omitempty"`
	ChildID     string `json:"childId,omitempty"`
	TaskID      string `json:"taskId,omitempty"`
	FromPlugin  string `json:"fromPlugin,omitempty"`
	Steered     bool   `json:"steered,omitempty"`
	CreatedAt   int64  `json:"createdAt,omitempty"`
}

// ParentEnqueueListRequest 描述列举父会话待执行排队条目的请求载荷（parent.enqueue/list）。
type ParentEnqueueListRequest struct {
	ParentSessionID string `json:"parentSessionId,omitempty"`
	SessionID       string `json:"sessionId,omitempty"`
	ChildID         string `json:"childId,omitempty"`
	Origin          string `json:"origin,omitempty"`
}

// ParentEnqueueListResponse 描述父会话当前排队条目列表及队列总长度（parent.enqueue/list）。
type ParentEnqueueListResponse struct {
	ParentSessionID string              `json:"parentSessionId,omitempty"`
	SessionID       string              `json:"sessionId,omitempty"`
	Items           []ParentEnqueueItem `json:"items"`
	QueueLen        int                 `json:"queueLen"`
}
