// manifest.go 定义 plume.subagents 保留常量、工具 JSON Schema、v2 插件清单声明与中英双语文案。
package subagents

import (
	"encoding/json"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

const (
	// PluginID 是子智能体内置插件的保留插件标识。
	PluginID = "plume.subagents"
	// DefaultVersion 是子智能体纯契约插件的默认正式版本号。
	DefaultVersion = "1.0.0"

	// PanelSlotID 是右侧子智能体面板槽位标识（host_native / child_session）。
	PanelSlotID = "subagents"
	// SettingsSlotID 是子智能体原生设置页槽位与文档标识（native_settings）。
	SettingsSlotID = "settings"
	// StartPaneSlotID 是开始页子智能体任务摘要槽位标识（start_pane_item）。
	StartPaneSlotID = "subagents-tasks"
	// ToolCardSlotID 是 task 工具摘要卡片槽位标识（host_native / summary_card）。
	ToolCardSlotID = "subagent-task-card"
	// MentionsSlotID 是 @角色提及槽位标识（mentions）。
	MentionsSlotID = "subagents-mentions"

	// ToolTask 是派发或续跑子智能体任务的工具名。
	ToolTask = "task"
	// ToolStopSubagent 是停止单个子智能体任务的工具名。
	ToolStopSubagent = "stop_subagent"
	// ToolYield 是子智能体提交结构化最终报告的工具名。
	ToolYield = "yield"
	// ResourceSchemeAgent 是自定义只读资源协议（agent://）。
	ResourceSchemeAgent = "agent"

	// MaxRunning 是单个父会话允许同时运行的子智能体并发硬上限。
	MaxRunning = 4

	// RPCSelectTask 用于通过 taskId/sessionId/toolCallId/role 切换面板选中任务。
	RPCSelectTask = "subagents.select_task"
	// RPCStopTask 用于从面板或卡片取消指定子任务。
	RPCStopTask = "subagents.stop_task"
	// RPCListRoles 用于列举当前生效角色列表（含禁用状态与模型覆写）。
	RPCListRoles = "subagents.list_roles"
	// RPCSaveRole 用于新增或更新持久化自定义角色。
	RPCSaveRole = "subagents.save_role"
	// RPCDeleteRole 用于删除持久化自定义角色。
	RPCDeleteRole = "subagents.delete_role"
	// RPCSetChoice 用于保存角色专属模型与思考深度覆写。
	RPCSetChoice = "subagents.set_choice"
	// RPCSetDisabled 用于切换单个角色的启用/禁用状态。
	RPCSetDisabled = "subagents.set_disabled"

	pluginPriority       = 20
	interceptOrder       = 20
	childSessionEvt      = "child_session.updated"
	summaryCardUpdateEvt = "summary_card.updated"
	workspaceAgentsDir   = ".plume/agents"

	kvKeyChoices     = "choices"
	kvKeyDisabled    = "disabled"
	kvKeyCustomRoles = "custom_roles"
)

var (
	taskToolSchema = json.RawMessage(`{
		"type": "object",
		"properties": {
			"agent": {
				"type": "string",
				"description": "Subagent role name (e.g. explore, review, verify, plan, plan-review, general, simple, reason, or a custom role). Defaults to general when creating a new task."
			},
			"description": {
				"type": "string",
				"description": "Short task title shown on the task card and right panel."
			},
			"prompt": {
				"type": "string",
				"description": "Self-contained instructions for the subagent (or follow-up message when resuming)."
			},
			"resume": {
				"type": "string",
				"description": "Existing task ID to resume in the same child session."
			},
			"model": {
				"type": "string",
				"description": "Optional model override for this task."
			},
			"thinking": {
				"type": "string",
				"enum": ["low", "medium", "high", "xhigh"],
				"description": "Optional thinking effort override for this task."
			}
		},
		"required": ["prompt"]
	}`)

	stopSubagentToolSchema = json.RawMessage(`{
		"type": "object",
		"properties": {
			"id": {
				"type": "string",
				"description": "Task ID, child session ID, or task reference to stop."
			}
		},
		"required": ["id"]
	}`)

	yieldToolSchema = json.RawMessage(`{
		"type": "object",
		"additionalProperties": true,
		"description": "Structured JSON report matching the active role's output schema."
	}`)
)

type uiTexts struct {
	pluginName string
	pluginDesc string
	panelTitle string
	cardTitle  string
	startTitle string

	stateQueued  string
	stateRunning string
	stateDone    string
	stateFailed  string
	stateStopped string

	openPanel        string
	stopTask         string
	readOnlyBadge    string
	providerNative   string
	steerPlaceholder string
	emptyTitle       string
	emptyDesc        string

	settingsRoleSection   string
	settingsSelectRole    string
	settingsRoleEnabled   string
	settingsModelLabel    string
	settingsModelHolder   string
	settingsThinkingLabel string
	settingsSaveChoice    string
	settingsThinkingDef   string

	settingsEditorSection string
	settingsNewRole       string
	settingsRoleName      string
	settingsRoleNamePH    string
	settingsRoleDesc      string
	settingsRoleDescPH    string
	settingsRoleReadOnly  string
	settingsRoleTools     string
	settingsRoleToolsPH   string
	settingsRolePrompt    string
	settingsRolePromptPH  string
	settingsSaveRole      string
	settingsDeleteRole    string

	sourceBuiltin   string
	sourceUser      string
	sourceWorkspace string
}

var zhTexts = uiTexts{
	pluginName: "子智能体",
	pluginDesc: "委派独立上下文的子智能体并行探索、审阅、规划与验证，并统一在任务中心与右侧面板追踪进度与结构化汇报。",
	panelTitle: "子智能体",
	cardTitle:  "子智能体任务",
	startTitle: "子智能体任务",

	stateQueued:  "排队中",
	stateRunning: "运行中",
	stateDone:    "已完成",
	stateFailed:  "失败",
	stateStopped: "已停止",

	openPanel:        "查看子智能体",
	stopTask:         "停止任务",
	readOnlyBadge:    "只读",
	providerNative:   "外部引擎原生",
	steerPlaceholder: "向运行中的子智能体追加引导…",
	emptyTitle:       "暂无子智能体任务",
	emptyDesc:        "主会话通过 task 工具派发子任务后，可在此实时查看子对话流、工具活动与结构化汇报。",

	settingsRoleSection:   "角色列表与模型配置",
	settingsSelectRole:    "选择角色",
	settingsRoleEnabled:   "启用该角色",
	settingsModelLabel:    "模型覆写（留空沿用默认）",
	settingsModelHolder:   "例如 claude-sonnet-4-5",
	settingsThinkingLabel: "思考深度覆写",
	settingsSaveChoice:    "保存角色配置",
	settingsThinkingDef:   "跟随默认",

	settingsEditorSection: "自定义角色编辑器",
	settingsNewRole:       "新建角色",
	settingsRoleName:      "角色名称",
	settingsRoleNamePH:    "小写字母、数字或连字符，例如 auditor",
	settingsRoleDesc:      "角色简介",
	settingsRoleDescPH:    "一句话描述该角色负责的任务范围",
	settingsRoleReadOnly:  "强制只读（禁用写文件与命令执行）",
	settingsRoleTools:     "工具白名单（逗号分隔，* 表示全部）",
	settingsRoleToolsPH:   "例如 read, glob, grep, ls",
	settingsRolePrompt:    "系统提示词",
	settingsRolePromptPH:  "描述该角色的职责、检查标准与交付要求",
	settingsSaveRole:      "保存自定义角色",
	settingsDeleteRole:    "删除自定义角色",

	sourceBuiltin:   "内置",
	sourceUser:      "自定义",
	sourceWorkspace: "工作区",
}

var enTexts = uiTexts{
	pluginName: "Subagents",
	pluginDesc: "Delegate isolated subagent tasks for parallel exploration, code review, planning, and verification with structured yield handoffs.",
	panelTitle: "Subagents",
	cardTitle:  "Subagent Task",
	startTitle: "Subagent Tasks",

	stateQueued:  "Queued",
	stateRunning: "Running",
	stateDone:    "Done",
	stateFailed:  "Failed",
	stateStopped: "Stopped",

	openPanel:        "Open Subagent",
	stopTask:         "Stop Task",
	readOnlyBadge:    "Read-only",
	providerNative:   "Provider Native",
	steerPlaceholder: "Steer running subagent…",
	emptyTitle:       "No subagent tasks yet",
	emptyDesc:        "Dispatch a subagent via the task tool to inspect its live conversation, tool activity, and structured report here.",

	settingsRoleSection:   "Roles & Model Overrides",
	settingsSelectRole:    "Select role",
	settingsRoleEnabled:   "Enable this role",
	settingsModelLabel:    "Model override (blank for default)",
	settingsModelHolder:   "e.g. claude-sonnet-4-5",
	settingsThinkingLabel: "Thinking effort override",
	settingsSaveChoice:    "Save role config",
	settingsThinkingDef:   "Default",

	settingsEditorSection: "Custom Role Editor",
	settingsNewRole:       "New role",
	settingsRoleName:      "Role name",
	settingsRoleNamePH:    "lowercase letters, digits, or hyphens, e.g. auditor",
	settingsRoleDesc:      "Description",
	settingsRoleDescPH:    "One-sentence summary of what this role handles",
	settingsRoleReadOnly:  "Strict read-only (disable file writes and shell exec)",
	settingsRoleTools:     "Tool allowlist (comma-separated, or * for all)",
	settingsRoleToolsPH:   "e.g. read, glob, grep, ls",
	settingsRolePrompt:    "System prompt",
	settingsRolePromptPH:  "Describe the role's responsibilities and output expectations",
	settingsSaveRole:      "Save custom role",
	settingsDeleteRole:    "Delete custom role",

	sourceBuiltin:   "Built-in",
	sourceUser:      "Custom",
	sourceWorkspace: "Workspace",
}

func textsForLocale(locale string) uiTexts {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "en") {
		return enTexts
	}
	return zhTexts
}

func (t uiTexts) stateAppearance(state pluginapi.CollabTaskState) (string, uischema.Tone) {
	switch state {
	case pluginapi.CollabTaskStateQueued:
		return t.stateQueued, uischema.ToneInfo
	case pluginapi.CollabTaskStateRunning:
		return t.stateRunning, uischema.ToneInfo
	case pluginapi.CollabTaskStateDone:
		return t.stateDone, uischema.ToneSuccess
	case pluginapi.CollabTaskStateFailed:
		return t.stateFailed, uischema.ToneDanger
	default:
		return t.stateStopped, uischema.ToneWarning
	}
}

func (t uiTexts) sourceLabel(src RoleSource) string {
	switch src {
	case RoleSourceWorkspace:
		return t.sourceWorkspace
	case RoleSourceUser:
		return t.sourceUser
	default:
		return t.sourceBuiltin
	}
}

func normalizeIdentity(id pluginapi.Identity) pluginapi.Identity {
	id.ID = strings.TrimSpace(id.ID)
	if id.ID == "" {
		id.ID = PluginID
	}
	id.Version = strings.TrimSpace(id.Version)
	if id.Version == "" {
		id.Version = DefaultVersion
	}
	if id.API == (pluginapi.VersionRange{}) {
		id.API = pluginapi.V2_2Range
	}
	return id
}

func buildManifest(id pluginapi.Identity) pluginapi.Manifest {
	return pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              id.ID,
		Version:         id.Version,
		DisplayName:     zhTexts.pluginName,
		Description:     zhTexts.pluginDesc,
		API:             id.API,
		Runtime:         pluginapi.RuntimeNativeBin,
		Activation: pluginapi.ActivationSpec{
			Mode:   pluginapi.ActivationOnStartup,
			Reason: "Inject subagent role roster and guardrails, track collab tasks, and publish panel/settings projections",
		},
		Capabilities: []pluginapi.CapabilityGrant{
			{
				Name:   pluginapi.CapSessionsSubsession,
				Reason: "Launch, start, inspect, cancel, and record subagent child sessions and collab task ledger entries",
			},
			{
				Name:   pluginapi.CapParentEnqueue,
				Reason: "Deliver completed subagent <subagent_result> handoffs back to the parent session queue",
			},
			{
				Name:   pluginapi.CapSessionsRead,
				Reason: "Read session metadata and working directories when resolving workspace role overrides",
			},
			{
				Name:   pluginapi.CapWorkspaceRead,
				Reason: "Read workspace .plume/agents/*.md role definitions via controlled read-only workspace access",
			},
			{
				Name:   pluginapi.CapStoreRead,
				Reason: "Load persisted role model overrides, disabled flags, and custom role definitions",
			},
			{
				Name:   pluginapi.CapStoreWrite,
				Reason: "Persist role model overrides, disabled flags, and custom role definitions",
			},
			{
				Name:   pluginapi.CapUIPublish,
				Reason: "Publish child_session panel states, start-pane task summaries, tool cards, and native settings",
			},
			{
				Name:   pluginapi.CapUIHostAction,
				Reason: "Open the subagents right panel and report toast feedback from interactive controls",
			},
		},
		Tools: []pluginapi.ToolDef{
			{
				Name:         ToolTask,
				Aliases:      []string{"subagent"},
				Description:  "Dispatch or resume a subagent task in an isolated child session with role-specific tool boundaries and optional structured yield output.",
				Kind:         "delegate",
				TopLevelOnly: true,
				InputSchema:  taskToolSchema,
			},
			{
				Name:         ToolStopSubagent,
				Description:  "Stop a queued or running subagent task and release its parent concurrency slot.",
				Kind:         "job",
				TopLevelOnly: true,
				InputSchema:  stopSubagentToolSchema,
			},
			{
				Name:        ToolYield,
				Description: "Submit the final structured JSON report for a structured-output or checkpoint-salvage subagent.",
				Kind:        "delegate",
				InputSchema: yieldToolSchema,
			},
		},
		Interceptors: []pluginapi.InterceptorDecl{
			{
				Hook:  pluginapi.InterceptModelContext,
				Phase: pluginapi.PhaseBefore,
				Order: interceptOrder,
			},
			{
				Hook:  pluginapi.InterceptToolExecute,
				Phase: pluginapi.PhaseBefore,
				Order: interceptOrder,
			},
		},
		Events: []pluginapi.EventHook{
			pluginapi.EventSessionOpened,
			pluginapi.EventSessionStopped,
			pluginapi.EventSessionDeleted,
			pluginapi.EventSessionArchived,
			pluginapi.EventTurnFinished,
			pluginapi.EventContextReset,
		},
		Resources: []pluginapi.ResourceSchemeDecl{
			{
				Scheme:      ResourceSchemeAgent,
				Description: "Read subagent role definitions and structured task outputs (agent://roles/<name> or agent://<taskId>[/<field.path>]).",
				ReadOnly:    true,
			},
		},
		UISlots: []pluginapi.UISlotDecl{
			{
				Kind:         pluginapi.UISlotPanel,
				ID:           PanelSlotID,
				Title:        zhTexts.panelTitle,
				Icon:         "bot",
				Presentation: pluginapi.PresentationHostNative,
				NativeView:   pluginapi.NativeViewChildSession,
				Order:        pluginPriority,
			},
			{
				Kind:  pluginapi.UISlotStartPaneItem,
				ID:    StartPaneSlotID,
				Title: zhTexts.startTitle,
				Icon:  "bot",
				Order: pluginPriority,
			},
			{
				Kind:         pluginapi.UISlotToolCard,
				ID:           ToolCardSlotID,
				Title:        zhTexts.cardTitle,
				Icon:         "bot",
				Tools:        []string{ToolTask, "subagent"},
				Presentation: pluginapi.PresentationHostNative,
				NativeView:   pluginapi.NativeViewSummaryCard,
				Order:        pluginPriority,
			},
			{
				Kind:  pluginapi.UISlotNativeSettings,
				ID:    SettingsSlotID,
				Title: zhTexts.pluginName,
				Icon:  "bot",
				Order: pluginPriority,
			},
			{
				Kind:  pluginapi.UISlotMentions,
				ID:    MentionsSlotID,
				Title: zhTexts.pluginName,
				Icon:  "bot",
				Order: pluginPriority,
			},
		},
	}
}
