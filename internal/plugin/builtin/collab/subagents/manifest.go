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

	// PanelSlotID 是右侧子智能体面板槽位标识。
	PanelSlotID = "subagents"
	// SettingsSlotID 是子智能体原生设置页槽位标识（native_settings）。
	SettingsSlotID = "settings"
	// StartPaneSlotID 是开始页子智能体任务摘要槽位标识（start_pane_item）。
	StartPaneSlotID = "subagents-tasks"
	// ToolCardSlotID 是 task 工具原生卡片槽位标识。
	ToolCardSlotID = "subagent-task-card"
	// MentionsSlotID 是 @角色提及槽位标识（mentions）。
	MentionsSlotID = "subagents-mentions"
	// EnvSectionSlotID 是会话环境区子智能体分区槽位标识（environment_section，Order=20）。
	EnvSectionSlotID = "subagents-env"
	// DeliverySlotID 是对话流子智能体回报投递行槽位标识（agent_delivery）。
	DeliverySlotID = "subagent-delivery"

	// CommandTogglePanel 是 Cmd+K 开关子智能体右侧面板命令名。
	CommandTogglePanel = "subagents-panel"
	// CommandStopAll 是 Cmd+K 停止当前会话全部活跃子智能体任务的命令名。
	CommandStopAll = "subagents-stop-all"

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
	rpcChildSessionState = "child_session.state"
	childSessionEvt      = "child_session.updated"
	cardUpdatedEvt       = "card.updated"
	deliveryUpdatedEvt   = "delivery.updated"
	settingsUpdatedEvt   = "settings.updated"
	workspaceAgentsDir   = ".plume/agents"
	maxOpaqueSurfaceLen  = 160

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
			"subagent_type": {
				"type": "string",
				"description": "Alias for agent (role name)."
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
				"description": "Optional model or external CLI engine override for this task. Read agent://models first to look up exact IDs when selecting a specific model or external engine."
			},
			"thinking": {
				"type": "string",
				"enum": ["off", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"],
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
	pluginName    string
	pluginDesc    string
	panelTitle    string
	cardTitle     string
	startTitle    string
	deliveryTitle string
	envTitle      string

	stateQueued  string
	stateRunning string
	stateDone    string
	stateFailed  string
	stateStopped string
	stateWaiting string

	stopTask          string
	openPanel         string
	readOnlyBadge     string
	providerNative    string
	steerPlaceholder  string
	emptyTitle        string
	emptyDesc         string
	cmdToggleTitle    string
	cmdToggleDesc     string
	cmdStopAllTitle   string
	cmdStopAllDesc    string
	cmdPanelToggled   string
	cmdStoppedAllFmt  string
	cmdNoActiveToStop string
}

var zhTexts = uiTexts{
	pluginName:    "子智能体",
	pluginDesc:    "委派独立上下文的子智能体并行探索、审阅、规划与验证，并统一在任务中心与右侧面板追踪进度与结构化汇报。",
	panelTitle:    "子智能体",
	cardTitle:     "子智能体任务",
	startTitle:    "子智能体任务",
	deliveryTitle: "子智能体回报",
	envTitle:      "子智能体",

	stateQueued:  "排队中",
	stateRunning: "运行中",
	stateDone:    "已完成",
	stateFailed:  "失败",
	stateStopped: "已停止",
	stateWaiting: "等待审批",

	stopTask:          "停止任务",
	openPanel:         "查看",
	readOnlyBadge:     "只读",
	providerNative:    "外部引擎原生",
	steerPlaceholder:  "向运行中的子智能体追加引导…",
	emptyTitle:        "暂无子智能体任务",
	emptyDesc:         "主会话通过 task 工具派发子任务后，可在此实时查看子对话流、工具活动与结构化汇报。",
	cmdToggleTitle:    "打开 / 收起子智能体面板",
	cmdToggleDesc:     "切换右侧子智能体详情面板",
	cmdStopAllTitle:   "停止当前会话全部运行中子智能体",
	cmdStopAllDesc:    "停止当前主会话下全部排队或运行中的子智能体任务",
	cmdPanelToggled:   "已切换子智能体面板",
	cmdStoppedAllFmt:  "已停止 %d 个子智能体任务",
	cmdNoActiveToStop: "当前会话没有运行中的子智能体任务",
}

var enTexts = uiTexts{
	pluginName:    "Subagents",
	pluginDesc:    "Delegate isolated subagent tasks for parallel exploration, code review, planning, and verification with structured yield handoffs.",
	panelTitle:    "Subagents",
	cardTitle:     "Subagent Task",
	startTitle:    "Subagent Tasks",
	deliveryTitle: "Subagent Delivery",
	envTitle:      "Sub-agents",

	stateQueued:  "Queued",
	stateRunning: "Running",
	stateDone:    "Done",
	stateFailed:  "Failed",
	stateStopped: "Stopped",
	stateWaiting: "Waiting approval",

	stopTask:          "Stop Task",
	openPanel:         "View",
	readOnlyBadge:     "Read-only",
	providerNative:    "Provider Native",
	steerPlaceholder:  "Steer running subagent…",
	emptyTitle:        "No subagent tasks yet",
	emptyDesc:         "Dispatch a subagent via the task tool to inspect its live conversation, tool activity, and structured report here.",
	cmdToggleTitle:    "Toggle Sub-agents Panel",
	cmdToggleDesc:     "Open or close the sub-agents side panel",
	cmdStopAllTitle:   "Stop All Running Sub-agents",
	cmdStopAllDesc:    "Cancel all queued and running sub-agents in the current session",
	cmdPanelToggled:   "Toggled sub-agents panel",
	cmdStoppedAllFmt:  "Stopped %d sub-agent task(s)",
	cmdNoActiveToStop: "No active sub-agent tasks in this session",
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
		Commands: buildSubagentCommands(pluginapi.LocaleZhHans),
		Resources: []pluginapi.ResourceSchemeDecl{
			{
				Scheme:      ResourceSchemeAgent,
				Description: "Read available models/external engines (agent://models), subagent role definitions (agent://roles/<name>), and structured task outputs (agent://<taskId>[/<field.path>]).",
				ReadOnly:    true,
			},
		},
		UISlots: []pluginapi.UISlotDecl{
			{
				Kind:          pluginapi.UISlotPanel,
				ID:            PanelSlotID,
				Title:         zhTexts.panelTitle,
				Icon:          "bot",
				MultiInstance: true,
				Order:         pluginPriority,
			},
			{
				Kind:  pluginapi.UISlotStartPaneItem,
				ID:    StartPaneSlotID,
				Title: zhTexts.startTitle,
				Icon:  "bot",
				Order: pluginPriority,
			},
			{
				Kind:  pluginapi.UISlotToolCard,
				ID:    ToolCardSlotID,
				Title: zhTexts.cardTitle,
				Icon:  "bot",
				Tools: []string{
					ToolTask,
					"subagent",
					"agent",
					"mcp__plume__task",
					"mcp__plume_direct__task",
					"mcp__plume-direct__task",
				},
				Order: pluginPriority,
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
			{
				Kind:  pluginapi.UISlotEnvironmentSection,
				ID:    EnvSectionSlotID,
				Title: zhTexts.envTitle,
				Icon:  "bot",
				Order: pluginPriority,
			},
			{
				Kind:  pluginapi.UISlotAgentDelivery,
				ID:    DeliverySlotID,
				Title: zhTexts.deliveryTitle,
				Icon:  "bot",
				Order: pluginPriority,
			},
		},
	}
}
