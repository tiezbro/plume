// manifest.go 定义 plume.side-chat 的保留标识常量、Settings 迁移结构、工具 JSON Schema 与 v2 清单构造入口。
package sidechat

import (
	"encoding/json"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const (
	// PluginID 为侧边聊天纯契约内置插件的默认保留插件标识。
	PluginID = "plume.side-chat"
	// DefaultVersion 为未显式传入版本时的默认三段语义化版本号。
	DefaultVersion = "1.0.0"
	// PanelSlotID 为支持 MultiInstance 单行顶层多标签的侧聊原生面板槽位标识。
	PanelSlotID = "side-chat"
	// SettingsSlotID 为 native_settings 设置页槽位与文档标识。
	SettingsSlotID = "settings"

	// ToolReadMainChat 分页只读检索父会话历史（上限 12,000 字/页）。
	ToolReadMainChat = "read_main_chat"
	// ToolControlMain 查状态、暂停、继续或清空父会话侧聊排队项。
	ToolControlMain = "control_main"
	// ToolDispatchTask 将任务直接排入父会话队列或渲染交互交办卡。
	ToolDispatchTask = "dispatch_task"
	// ToolSendToSession 借由父会话向可见同伴顶层会话发送单向来信。
	ToolSendToSession = "send_to_session"

	// QuoteActionSlotID 为主会话划选文本快捷提问槽位标识（quote_action）。
	QuoteActionSlotID = "ask-side-chat"
	// QueueActionSlotID 为主会话排队条转侧聊槽位标识（queue_action）。
	QueueActionSlotID = "open-in-side-chat"
	// StartPaneSlotID 为开始页当前父会话侧聊标签摘要槽位标识（start_pane_item）。
	StartPaneSlotID = "side-chat-tabs"
	// DispatchCardSlotID 为 dispatch_task 交办确认卡槽位标识（tool_card）。
	DispatchCardSlotID = "dispatch-task-card"

	// SlashCommandSide 为侧边聊天主斜杠命令名（/side）。
	SlashCommandSide = "side"
	// SlashCommandBtw 为保留兼容的侧边聊天斜杠命令别名（/btw）。
	SlashCommandBtw = "btw"
	// CommandToggleSideChat 为 Cmd+K 打开或收起侧边聊天面板的命令名。
	CommandToggleSideChat = "sidechat-toggle"
	// CommandNewSideChatTab 为 Cmd+K 新建侧边聊天顶层标签的命令名。
	CommandNewSideChatTab = "sidechat-new-tab"

	// RPCSessionTruncated 是宿主向侧聊插件投递会话截断通知的 UI RPC 方法名。
	RPCSessionTruncated = "sidechat.session_truncated"
	// RPCOpenMainSession 是派单卡点击已落定目标行在主对话区打开会话的 UI RPC 方法名。
	RPCOpenMainSession = "sidechat.open_main_session"

	// DefaultPageChars 是 read_main_chat 单页最大 Unicode 字符预算。
	DefaultPageChars = 12000
	// MaxDeltaChars 是向侧聊注入 <main-chat-delta> 增量的最大 Unicode 字符预算。
	MaxDeltaChars = 12000
)

const (
	pluginPriority     = 30
	modelContextOrder  = 30
	maxQuoteRunes      = 600
	recentDoneKeep     = 3
	maxDispatchRecords = 200

	// 持久化 KV 键名常量。
	kvKeySettings = "settings"
	kvKeyBindings = "bindings"
	kvKeyMarks    = "marks"

	// 提示词注入段 ID 常量。
	sectionIdentityID     = "sidechat:identity"
	sectionDeltaID        = "sidechat:main_delta"
	sectionReadOnlyID     = "sidechat:readonly_sync"
	sectionChangesID      = "sidechat:changes"
	sectionCancelNoticeID = "sidechat:cancel_notice"

	// 面板、卡片与设置页实时 ui.publish 事件主题。
	eventChildSessionState = "child_session.state"
	eventCardUpdated       = "card.updated"
	eventSettingsUpdated   = "settings.updated"
	eventSideChatQuote     = "sidechat.quote"

	// UI RPC 方法名常量。
	rpcMethodChildSessionState = "child_session.state"
	rpcMethodOpenSession       = "sidechat.open_session"
	rpcMethodGetSettings       = "sidechat.get_settings"
	rpcMethodSetDefaultModel   = "sidechat.set_default_model"
	rpcMethodSetSettings       = "sidechat.set_settings"
	rpcMethodDispatchAction    = "sidechat.dispatch_action"
	rpcMethodSlotInvoke        = "slot.invoke"
	rpcMethodPanelBeforeClose  = "panel.beforeClose"

	// 父队列受控投递来源标识（用于经合法 DeliverMode="send" 区分立即执行与原子转发）。
	parentOriginSendNow         = "send_now"
	parentOriginTransferToChild = "transfer_to_child"

	// UI 动作 ID 常量（均满足 uischema ^[a-z][a-z0-9_-]{0,63}$ 约束）。
	actionTabNew          = "tab_new"
	actionTabSelect       = "tab_select"
	actionTabClose        = "tab_close"
	actionTabCloseConfirm = "tab_close_confirm"
	actionTabCloseDontAsk = "tab_close_dont_ask"
	actionTabCloseCancel  = "tab_close_cancel"
	actionToggleConfirm   = "toggle_confirm_close"
	actionOpenSideSession = "open_side_session"
	actionQuote           = "quote"
	actionQueue           = "queue"
	actionDispatchPrefix  = "dispatch_"
)

// Settings 描述侧边聊天插件的可持久化设置（默认模型与关闭标签前确认开关），
// 同时用于在启动阶段承接旧版 PluginPrefs、bindings.json 与 marks.json 一次性迁移写入插件 KV。
type Settings struct {
	DefaultModelID   string `json:"defaultModelId,omitempty"`
	ConfirmCloseTab  *bool  `json:"confirmCloseTab,omitempty"`
	SeedBindingsJSON []byte `json:"-"`
	SeedMarksJSON    []byte `json:"-"`
}

// ConfirmCloseEnabled 返回关闭非空侧聊标签前是否需要确认（未显式配置时默认开启）。
func (s Settings) ConfirmCloseEnabled() bool {
	if s.ConfirmCloseTab == nil {
		return true
	}
	return *s.ConfirmCloseTab
}

// Clone 返回 Settings 的深拷贝，避免外部调用方后续修改污染插件状态。
func (s *Settings) Clone() *Settings {
	if s == nil {
		return nil
	}
	cp := Settings{
		DefaultModelID: strings.TrimSpace(s.DefaultModelID),
	}
	if s.ConfirmCloseTab != nil {
		v := *s.ConfirmCloseTab
		cp.ConfirmCloseTab = &v
	}
	if s.SeedBindingsJSON != nil {
		cp.SeedBindingsJSON = append([]byte(nil), s.SeedBindingsJSON...)
	}
	if s.SeedMarksJSON != nil {
		cp.SeedMarksJSON = append([]byte(nil), s.SeedMarksJSON...)
	}
	return &cp
}

// IsSideChatTool 报告 toolName 是否属于 plume.side-chat 注册的 4 个专属工具之一。
func IsSideChatTool(toolName string) bool {
	switch strings.TrimSpace(toolName) {
	case ToolReadMainChat, ToolControlMain, ToolDispatchTask, ToolSendToSession:
		return true
	default:
		return false
	}
}

var (
	readMainChatSchema = json.RawMessage(`{
		"type": "object",
		"properties": {
			"start": {
				"type": "string",
				"enum": ["oldest", "latest", "head", "tail"],
				"description": "Pagination origin: oldest/head or latest/tail."
			},
			"offset": {
				"type": "integer",
				"minimum": 0,
				"description": "0-based entry offset from start direction."
			},
			"limit": {
				"type": "integer",
				"minimum": 1,
				"description": "Maximum number of entries to return."
			},
			"maxChars": {
				"type": "integer",
				"minimum": 1,
				"maximum": 12000,
				"description": "Maximum Unicode character budget per page (capped at 12000)."
			},
			"query": {
				"type": "string",
				"description": "Optional case-insensitive substring filter."
			}
		}
	}`)

	controlMainSchema = json.RawMessage(`{
		"type": "object",
		"required": ["action"],
		"properties": {
			"action": {
				"type": "string",
				"enum": ["status", "pause", "resume", "clear_queue"],
				"description": "Operation to inspect, pause, resume, or clear side-chat items from parent queue."
			},
			"discardPlan": {
				"type": "boolean",
				"description": "When action is pause, also clear side-chat queued items from the parent session."
			}
		}
	}`)

	dispatchTaskSchema = json.RawMessage(`{
		"type": "object",
		"required": ["title", "instruction"],
		"properties": {
			"title": {
				"type": "string",
				"description": "Short summary title for the dispatched task."
			},
			"instruction": {
				"type": "string",
				"description": "Self-contained actionable instruction to deliver."
			},
			"direct": {
				"type": "boolean",
				"description": "Set true only when the user explicitly asked to enqueue directly to the main chat."
			}
		}
	}`)

	sendToSessionSchema = json.RawMessage(`{
		"type": "object",
		"required": ["to", "message"],
		"properties": {
			"to": {
				"type": "string",
				"description": "Target visible top-level session ID, short name, or title."
			},
			"message": {
				"type": "string",
				"description": "One-way peer message body to deliver."
			}
		}
	}`)
)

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
			Reason: "Maintain multi-tab side-chat bindings, inject main-chat deltas, handle quick actions, and publish settings",
		},
		Capabilities: []pluginapi.CapabilityGrant{
			{
				Name:   pluginapi.CapSessionsRead,
				Reason: "Read parent and side-chat session metadata, transcripts, approvals, and available models",
			},
			{
				Name:   pluginapi.CapSessionsWrite,
				Reason: "Send or draft messages in side-chat sessions, stop parent sessions, and delete closed tabs",
			},
			{
				Name:   pluginapi.CapSessionsSubsession,
				Reason: "Launch side-chat child sessions, resume parent sessions, and track dispatched side-chat tasks",
			},
			{
				Name:   pluginapi.CapParentEnqueue,
				Reason: "Enqueue, steer, send, list, and clear side-chat tasks in the parent session queue",
			},
			{
				Name:   pluginapi.CapSessionPeer,
				Reason: "Send one-way peer letters from side-chat to visible sibling top-level sessions",
			},
			{
				Name:   pluginapi.CapStoreRead,
				Reason: "Load persisted side-chat settings, tab bindings, and parent read watermarks",
			},
			{
				Name:   pluginapi.CapStoreWrite,
				Reason: "Persist side-chat settings, tab bindings, and parent read watermarks in plugin KV",
			},
			{
				Name:   pluginapi.CapUIPublish,
				Reason: "Publish child_session multi-tab view state, dispatch cards, start pane items, and settings",
			},
			{
				Name:   pluginapi.CapUIHostAction,
				Reason: "Open the side-chat panel, navigate to target sessions, and show toast feedback",
			},
		},
		Tools: []pluginapi.ToolDef{
			{
				Name:        ToolReadMainChat,
				Description: "Read or search the parent main-chat transcript in read-only pages (up to 12000 chars per page). Only available inside side-chat child sessions.",
				Kind:        "view",
				ReadOnly:    true,
				InputSchema: readMainChatSchema,
			},
			{
				Name:        ToolControlMain,
				Description: "Inspect, pause (optionally discarding side-chat queued tasks), resume, or clear side-chat queue items on the parent main session. Only available inside side-chat child sessions.",
				Kind:        "job",
				ReadOnly:    false,
				InputSchema: controlMainSchema,
			},
			{
				Name:        ToolDispatchTask,
				Description: "Dispatch a task from side-chat directly into the parent main session queue (direct=true) or show an interactive confirmation card (direct=false). Only available inside side-chat child sessions.",
				Kind:        "job",
				ReadOnly:    false,
				InputSchema: dispatchTaskSchema,
			},
			{
				Name:        ToolSendToSession,
				Description: "Send a one-way peer letter from side-chat to another visible top-level session in the same project, git repository, or spawn lineage. Only available inside side-chat child sessions.",
				Kind:        "job",
				ReadOnly:    false,
				InputSchema: sendToSessionSchema,
			},
		},
		Commands: []pluginapi.CommandDecl{
			{
				Name:        SlashCommandSide,
				Prefix:      "/",
				Title:       zhTexts.panelTitle,
				Description: zhTexts.slashSideDesc,
				Usage:       "/side [question]",
			},
			{
				Name:        SlashCommandBtw,
				Prefix:      "/",
				Title:       zhTexts.panelTitle,
				Description: zhTexts.slashSideDesc,
				Usage:       "/btw [question]",
			},
			{
				Name:        CommandToggleSideChat,
				Prefix:      "/",
				Title:       zhTexts.cmdToggleTitle,
				Description: zhTexts.cmdToggleDesc,
			},
			{
				Name:        CommandNewSideChatTab,
				Prefix:      "/",
				Title:       zhTexts.cmdNewTabTitle,
				Description: zhTexts.cmdNewTabDesc,
			},
		},
		Interceptors: []pluginapi.InterceptorDecl{
			{
				Hook:  pluginapi.InterceptModelContext,
				Phase: pluginapi.PhaseBefore,
				Order: modelContextOrder,
			},
			{
				Hook:  pluginapi.InterceptToolExecute,
				Phase: pluginapi.PhaseBefore,
				Order: modelContextOrder,
			},
		},
		Events: []pluginapi.EventHook{
			pluginapi.EventSessionOpened,
			pluginapi.EventSessionClosed,
			pluginapi.EventSessionArchived,
			pluginapi.EventSessionDeleted,
			pluginapi.EventTurnFinished,
		},
		UISlots: []pluginapi.UISlotDecl{
			{
				Kind:          pluginapi.UISlotPanel,
				ID:            PanelSlotID,
				Title:         zhTexts.panelTitle,
				Icon:          "messages-square",
				MultiInstance: true,
				Order:         pluginPriority,
			},
			{
				Kind:  pluginapi.UISlotToolCard,
				ID:    DispatchCardSlotID,
				Title: zhTexts.dispatchCardTitle,
				Icon:  "send",
				Tools: []string{ToolDispatchTask},
				Order: pluginPriority,
			},
			{
				Kind:  pluginapi.UISlotQuoteAction,
				ID:    QuoteActionSlotID,
				Title: zhTexts.selectionAskLabel,
				Icon:  "messages-square",
				Order: pluginPriority,
			},
			{
				Kind:  pluginapi.UISlotQueueAction,
				ID:    QueueActionSlotID,
				Title: zhTexts.queueOpenLabel,
				Icon:  "messages-square",
				Order: pluginPriority,
			},
			{
				Kind:  pluginapi.UISlotStartPaneItem,
				ID:    StartPaneSlotID,
				Title: zhTexts.panelTitle,
				Icon:  "messages-square",
				Order: pluginPriority,
			},
			{
				Kind:  pluginapi.UISlotNativeSettings,
				ID:    SettingsSlotID,
				Title: zhTexts.pluginName,
				Icon:  "messages-square",
				Order: pluginPriority,
			},
		},
	}
}
