// collab_worktree.go 定义受管工作树能力（workspace.worktree）与持久化定时唤醒能力（wakeups.schedule）的动作常量与强类型 DTO。
package pluginapi

// CapWorktree 授权插件读取配置、探测状态及执行受管 Git 工作树同步、合并、移除与清理操作（workspace.worktree）。
// 与只读工作区 Git 查询能力 CapWorkspaceGit（"workspace.git"）相互正交，互不放宽权限边界。
const CapWorktree Capability = "workspace.worktree"

// WorktreeActionStatus 等常量定义 workspace.worktree 能力路由支持的全部 9 个动作名。
const (
	WorktreeActionStatus         = "status"
	WorktreeActionList           = "list"
	WorktreeActionGetConfig      = "get_config"
	WorktreeActionSaveConfig     = "save_config"
	WorktreeActionSetProjectPick = "set_project_pick"
	WorktreeActionSync           = "sync"
	WorktreeActionMerge          = "merge"
	WorktreeActionRemove         = "remove"
	WorktreeActionClean          = "clean"
)

// WakeupScopeTasks 用于在 wakeups.schedule/list 请求中显式声明查询持久化定时任务列表，
// 以兼容既有的会话级一次性 wakeup list 协议语义。
const WakeupScopeTasks = "tasks"

// WakeupActionList 等常量定义 wakeups.schedule 持久化定时回合管理支持的全部 5 个动作名。
const (
	WakeupActionList     = "list"
	WakeupActionSave     = "save"
	WakeupActionRemove   = "remove"
	WakeupActionRunNow   = "run_now"
	WakeupActionCheckDue = "check_due"
)

// ScheduledTaskKindDaily 与 ScheduledTaskKindInterval 定义持久化定时任务的调度周期类型枚举值。
const (
	ScheduledTaskKindDaily    = "daily"
	ScheduledTaskKindInterval = "interval"
)

// ScheduledTaskStatusIdle 等常量定义持久化定时任务最近一次运行的状态枚举值。
const (
	ScheduledTaskStatusIdle    = "idle"
	ScheduledTaskStatusRunning = "running"
	ScheduledTaskStatusDone    = "done"
	ScheduledTaskStatusFailed  = "failed"
)

// WorktreeConfig 描述受管工作树的持久化全局配置（与 worktree.json 字段 1:1 对齐）。
type WorktreeConfig struct {
	RootDir    string `json:"rootDir"`
	FetchFirst bool   `json:"fetchFirst"`
	AutoClean  bool   `json:"autoClean"`
	KeepLimit  int    `json:"keepLimit"`
}

// WorktreeStatusRequest 描述查询单个会话或项目工作树状态与勾选态的请求载荷（workspace.worktree/status）。
type WorktreeStatusRequest struct {
	SessionID string `json:"sessionId,omitempty"`
	ProjectID string `json:"projectId,omitempty"`
	Refresh   bool   `json:"refresh,omitempty"`
}

// WorktreeStatusResponse 描述单个会话或项目的工作树映射记录、项目勾选态与实时 Git 探测结果（workspace.worktree/status）。
type WorktreeStatusResponse struct {
	SessionID         string   `json:"sessionId,omitempty"`
	ProjectID         string   `json:"projectId,omitempty"`
	ProjectPicked     bool     `json:"projectPicked,omitempty"`
	HasActiveWorktree bool     `json:"hasActiveWorktree,omitempty"`
	Branch            string   `json:"branch,omitempty"`
	Base              string   `json:"base,omitempty"`
	Root              string   `json:"root,omitempty"`
	CWD               string   `json:"cwd,omitempty"`
	RepoRoot          string   `json:"repoRoot,omitempty"`
	SubDir            string   `json:"subDir,omitempty"`
	Detached          bool     `json:"detached,omitempty"`
	Error             string   `json:"error,omitempty"`
	Exists            bool     `json:"exists,omitempty"`
	Dirty             bool     `json:"dirty,omitempty"`
	Uncommitted       []string `json:"uncommitted,omitempty"`
	UnmergedCount     int      `json:"unmergedCount,omitempty"`
	BehindCount       int      `json:"behindCount,omitempty"`
	Conflicted        bool     `json:"conflicted,omitempty"`
	ConflictFiles     []string `json:"conflictFiles,omitempty"`
	CurrentBranch     string   `json:"currentBranch,omitempty"`
	BranchExists      bool     `json:"branchExists,omitempty"`
	BaseExists        bool     `json:"baseExists,omitempty"`
	Running           bool     `json:"running,omitempty"`
	Archived          bool     `json:"archived,omitempty"`
	CreatedAt         int64    `json:"createdAt,omitempty"`
	UpdatedAt         int64    `json:"updatedAt,omitempty"`
}

// WorktreeManagedItem 描述受管工作树清单中的单条会话记录、实时探测状态与会话活跃标记。
type WorktreeManagedItem struct {
	SessionID         string   `json:"sessionId"`
	ProjectID         string   `json:"projectId,omitempty"`
	ProjectName       string   `json:"projectName,omitempty"`
	HasActiveWorktree bool     `json:"hasActiveWorktree,omitempty"`
	Branch            string   `json:"branch,omitempty"`
	Base              string   `json:"base,omitempty"`
	Root              string   `json:"root,omitempty"`
	CWD               string   `json:"cwd,omitempty"`
	RepoRoot          string   `json:"repoRoot,omitempty"`
	SubDir            string   `json:"subDir,omitempty"`
	Detached          bool     `json:"detached,omitempty"`
	Error             string   `json:"error,omitempty"`
	Exists            bool     `json:"exists,omitempty"`
	Dirty             bool     `json:"dirty,omitempty"`
	Uncommitted       []string `json:"uncommitted,omitempty"`
	UnmergedCount     int      `json:"unmergedCount,omitempty"`
	BehindCount       int      `json:"behindCount,omitempty"`
	Conflicted        bool     `json:"conflicted,omitempty"`
	ConflictFiles     []string `json:"conflictFiles,omitempty"`
	CurrentBranch     string   `json:"currentBranch,omitempty"`
	BranchExists      bool     `json:"branchExists,omitempty"`
	BaseExists        bool     `json:"baseExists,omitempty"`
	CreatedAt         int64    `json:"createdAt,omitempty"`
	UpdatedAt         int64    `json:"updatedAt,omitempty"`
	Active            bool     `json:"active,omitempty"`
}

// WorktreeListRequest 描述列举全部受管工作树的请求载荷（workspace.worktree/list）。
type WorktreeListRequest struct {
	Refresh bool `json:"refresh,omitempty"`
}

// WorktreeListResponse 描述全部受管工作树清单、当前配置与解析后根目录的响应载荷（workspace.worktree/list）。
type WorktreeListResponse struct {
	Items           []WorktreeManagedItem `json:"items"`
	Config          WorktreeConfig        `json:"config"`
	ResolvedRootDir string                `json:"resolvedRootDir,omitempty"`
}

// WorktreeGetConfigRequest 描述读取受管工作树全局配置的空请求载荷（workspace.worktree/get_config）。
type WorktreeGetConfigRequest struct{}

// WorktreeSaveConfigRequest 描述保存受管工作树全局配置的请求载荷（workspace.worktree/save_config）。
type WorktreeSaveConfigRequest struct {
	Config WorktreeConfig `json:"config"`
}

// WorktreeConfigResponse 描述受管工作树全局配置与宿主机解析后存放根目录的响应载荷。
type WorktreeConfigResponse struct {
	Config          WorktreeConfig `json:"config"`
	ResolvedRootDir string         `json:"resolvedRootDir,omitempty"`
}

// WorktreeSetProjectPickRequest 描述设置项目新会话默认勾选独立工作树状态的请求载荷（workspace.worktree/set_project_pick）。
type WorktreeSetProjectPickRequest struct {
	ProjectID string `json:"projectId"`
	Enabled   bool   `json:"enabled"`
}

// WorktreeSetProjectPickResponse 描述项目工作树勾选状态更新后的确认响应（workspace.worktree/set_project_pick）。
type WorktreeSetProjectPickResponse struct {
	ProjectID string `json:"projectId"`
	Enabled   bool   `json:"enabled"`
}

// WorktreeSyncRequest 描述从基分支同步或中止同步冲突的请求载荷（workspace.worktree/sync）。
type WorktreeSyncRequest struct {
	SessionID string `json:"sessionId"`
	Abort     bool   `json:"abort,omitempty"`
}

// WorktreeSyncResponse 描述从基分支同步或中止冲突后的执行结果（workspace.worktree/sync）。
type WorktreeSyncResponse struct {
	AlreadyUpToDate  bool     `json:"alreadyUpToDate,omitempty"`
	Commits          int      `json:"commits,omitempty"`
	UncommittedCount int      `json:"uncommittedCount,omitempty"`
	Conflicted       bool     `json:"conflicted,omitempty"`
	ConflictFiles    []string `json:"conflictFiles,omitempty"`
	BaseBranch       string   `json:"baseBranch,omitempty"`
	Aborted          bool     `json:"aborted,omitempty"`
}

// WorktreeMergeRequest 描述将指定会话工作树分支合并回基分支的请求载荷（workspace.worktree/merge）。
type WorktreeMergeRequest struct {
	SessionID string `json:"sessionId"`
}

// WorktreeMergeResponse 描述将工作树分支合并回基分支的执行结果与冲突诊断细节（workspace.worktree/merge）。
type WorktreeMergeResponse struct {
	AlreadyUpToDate  bool     `json:"alreadyUpToDate,omitempty"`
	Commits          int      `json:"commits,omitempty"`
	UncommittedCount int      `json:"uncommittedCount,omitempty"`
	ConflictFiles    []string `json:"conflictFiles,omitempty"`
	ElsewherePath    string   `json:"elsewherePath,omitempty"`
	MergedCommit     string   `json:"mergedCommit,omitempty"`
	Method           string   `json:"method,omitempty"`
	BaseBranch       string   `json:"baseBranch,omitempty"`
	SourceBranch     string   `json:"sourceBranch,omitempty"`
}

// WorktreeRemoveRequest 描述安全移除工作树、强制移除或仅清除建树错误记录的请求载荷（workspace.worktree/remove）。
type WorktreeRemoveRequest struct {
	SessionID      string `json:"sessionId"`
	Force          bool   `json:"force,omitempty"`
	ClearErrorOnly bool   `json:"clearErrorOnly,omitempty"`
}

// WorktreeRemoveResponse 描述工作树移除或错误记录清理完成后的响应载荷（workspace.worktree/remove）。
type WorktreeRemoveResponse struct {
	OK        bool   `json:"ok"`
	SessionID string `json:"sessionId"`
	Branch    string `json:"branch,omitempty"`
}

// WorktreeCleanRequest 描述触发闲置干净工作树清理的请求载荷（workspace.worktree/clean）。
type WorktreeCleanRequest struct {
	IgnoreAutoCleanFlag bool `json:"ignoreAutoCleanFlag,omitempty"`
}

// WorktreeCleanResponse 描述清理闲置干净工作树后的统计与已回收会话列表（workspace.worktree/clean）。
type WorktreeCleanResponse struct {
	CleanedSessionIDs []string `json:"cleanedSessionIds,omitempty"`
	SkippedDirty      int      `json:"skippedDirty,omitempty"`
	SkippedActive     int      `json:"skippedActive,omitempty"`
}

// ScheduledTask 描述一条持久化定时唤醒任务配置与最近运行快照，
// 字段与 plugins/plume.scheduled/tasks.json 1:1 无损兼容，并附带计算后的下一次计划运行时间 NextRunAt。
type ScheduledTask struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Prompt          string `json:"prompt"`
	ProjectID       string `json:"projectId,omitempty"`
	CWD             string `json:"cwd,omitempty"`
	AgentID         string `json:"agentId,omitempty"`
	Enabled         bool   `json:"enabled"`
	Kind            string `json:"kind"`
	DailyTime       string `json:"dailyTime,omitempty"`
	IntervalMinutes int    `json:"intervalMinutes,omitempty"`
	LastRunAt       int64  `json:"lastRunAt,omitempty"`
	LastSessionID   string `json:"lastSessionId,omitempty"`
	LastStatus      string `json:"lastStatus,omitempty"`
	LastError       string `json:"lastError,omitempty"`
	UnseenFailure   bool   `json:"unseenFailure,omitempty"`
	CreatedAt       int64  `json:"createdAt"`
	UpdatedAt       int64  `json:"updatedAt"`
	NextRunAt       int64  `json:"nextRunAt,omitempty"`
}

// ScheduledTaskListRequest 描述列举持久化定时任务的请求载荷（wakeups.schedule/list）。
// Scope 固定传 "tasks"（WakeupScopeTasks），以兼容既有的会话一次性 wakeup list 动作。
type ScheduledTaskListRequest struct {
	Scope string `json:"scope"`
}

// ScheduledTaskSessionStatus 描述定时任务最近运行会话在宿主侧的实时存在性、运行忙碌态与待审批状态。
type ScheduledTaskSessionStatus struct {
	Exists          bool `json:"exists"`
	Running         bool `json:"running,omitempty"`
	WaitingApproval bool `json:"waitingApproval,omitempty"`
}

// ScheduledTaskListResponse 描述持久化定时任务列表、未查看失败数、宿主毫秒时间戳及关联会话实时状态（wakeups.schedule/list）。
type ScheduledTaskListResponse struct {
	Tasks              []ScheduledTask                       `json:"tasks"`
	UnseenFailureCount int                                   `json:"unseenFailureCount"`
	ServerNowUnixMs    int64                                 `json:"serverNowUnixMs"`
	SessionStatuses    map[string]ScheduledTaskSessionStatus `json:"sessionStatuses,omitempty"`
}

// ScheduledTaskSaveRequest 描述创建/更新定时任务、切换启停或标记失败已查看的请求载荷（wakeups.schedule/save）。
type ScheduledTaskSaveRequest struct {
	Task          ScheduledTask `json:"task"`
	MarkSeen      bool          `json:"markSeen,omitempty"`
	MarkAllSeen   bool          `json:"markAllSeen,omitempty"`
	ToggleEnabled *bool         `json:"toggleEnabled,omitempty"`
}

// ScheduledTaskSaveResponse 描述保存定时任务或批量标记失败已查看后的响应载荷（wakeups.schedule/save）。
type ScheduledTaskSaveResponse struct {
	Task        ScheduledTask `json:"task"`
	MarkedCount int           `json:"markedCount,omitempty"`
}

// ScheduledTaskRemoveRequest 描述删除指定持久化定时任务的请求载荷（wakeups.schedule/remove）。
type ScheduledTaskRemoveRequest struct {
	TaskID string `json:"taskId"`
}

// ScheduledTaskRemoveResponse 描述删除持久化定时任务后的确认响应（wakeups.schedule/remove）。
type ScheduledTaskRemoveResponse struct {
	OK     bool   `json:"ok"`
	TaskID string `json:"taskId"`
}

// ScheduledTaskRunNowRequest 描述立即触发执行指定持久化定时任务的请求载荷（wakeups.schedule/run_now）。
type ScheduledTaskRunNowRequest struct {
	TaskID string `json:"taskId"`
}

// ScheduledTaskRunNowResponse 描述手动立即触发定时任务后的更新快照与新会话 ID（wakeups.schedule/run_now）。
type ScheduledTaskRunNowResponse struct {
	Task      ScheduledTask `json:"task"`
	SessionID string        `json:"sessionId,omitempty"`
}

// ScheduledTaskCheckDueRequest 描述立即扫描并补跑到期持久化定时任务的空请求载荷（wakeups.schedule/check_due）。
type ScheduledTaskCheckDueRequest struct{}

// ScheduledTaskCheckDueResponse 描述到期任务扫描补跑后的触发计数、任务快照与未查看失败总数（wakeups.schedule/check_due）。
type ScheduledTaskCheckDueResponse struct {
	Triggered          int             `json:"triggered"`
	Tasks              []ScheduledTask `json:"tasks"`
	UnseenFailureCount int             `json:"unseenFailureCount"`
}
