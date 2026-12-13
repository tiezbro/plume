// manifest.go 定义 plume.sessions 的保留常量、纯标准库状态与统计模型、v2 清单声明、
// 中英双语文案及 native_settings 原生声明式设置文档构建。
package sessions

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

const (
	// PluginID 是会话互通内置插件的保留插件标识。
	PluginID = "plume.sessions"

	// ToolListSessions 列出当前会话可见的同级顶层会话。
	ToolListSessions = "list_sessions"
	// ToolReadSession 无打扰分页只读目标可见会话的消息历史。
	ToolReadSession = "read_session"
	// ToolSendMessage 向目标可见会话投递单向互通来信。
	ToolSendMessage = "send_message"

	// OriginSectionID 标识派生会话的静态来源指引段，参与首轮前缀冻结。
	OriginSectionID = "sessions:origin"
	// RosterSectionID 标识同源连通组的 Linked sessions 名册段，严禁携带动态运行态以保住 KV Prompt Cache。
	RosterSectionID = "sessions:roster"

	// SendMessageCardSlotID 是发信回执卡片的宿主原生工具卡片槽位标识。
	SendMessageCardSlotID = "send-message-card"
	// SettingsSlotID 是会话互通原生设置页槽位与文档标识。
	SettingsSlotID = "settings"

	// DefaultMaxChars 是 read_session 单页默认最大 Unicode 字符预算。
	DefaultMaxChars = 12000
	// MaxReadChars 限制 read_session 单页可读字符预算上限。
	MaxReadChars = 100000
	// FatesKept 是宿主回执账本与插件内存缓存保留的最新回执上限。
	FatesKept = 500
	// PeerPairLRULimit 是宿主令牌桶限流器维护的定向会话对上限。
	PeerPairLRULimit = 256

	defaultPluginVersion  = "1.0.0"
	pluginPriority        = 30
	modelContextOrder     = 30
	summaryCardUpdateEvt  = "summary_card.updated"
	rpcMethodOpenSession  = "open_session"
	primaryActionJumpID   = "jump-session"
	primaryActionJumpIcon = "arrow-up-right"
)

// SessionStatus 标识目标会话对外呈现的精简运行状态（干活 / 等人 / 闲着）。
type SessionStatus string

const (
	// StatusWorking 表示目标会话正在执行模型轮次或后台推进。
	StatusWorking SessionStatus = "working"
	// StatusWaiting 表示目标会话正在等待人工审批或问答确认。
	StatusWaiting SessionStatus = "waiting"
	// StatusIdle 表示目标会话当前空闲。
	StatusIdle SessionStatus = "idle"
)

// LabelCN 返回会话状态的中文语义词（干活 / 等人 / 闲着）。
func (s SessionStatus) LabelCN() string {
	switch s {
	case StatusWorking:
		return "干活"
	case StatusWaiting:
		return "等人"
	default:
		return "闲着"
	}
}

// NormalizeSessionStatus 将宿主返回的运行态字符串归一为标准 SessionStatus 枚举。
func NormalizeSessionStatus(raw string) SessionStatus {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(StatusWorking), "running", "busy":
		return StatusWorking
	case string(StatusWaiting), "waiting_approval", "approval":
		return StatusWaiting
	default:
		return StatusIdle
	}
}

// SentStatus 表示发信回执卡片面向用户的五档实时状态。
type SentStatus string

const (
	// SentQueued 表示来信已受理入队，等待目标会话消费。
	SentQueued SentStatus = "queued"
	// SentHeld 表示来信因对方已停下或达自动唤醒上限而暂存，待用户下次开口读取。
	SentHeld SentStatus = "held"
	// SentDelivered 表示来信已被目标会话读取送达。
	SentDelivered SentStatus = "delivered"
	// SentReplied 表示目标会话已回信或通过自动汇报结清该来信。
	SentReplied SentStatus = "replied"
	// SentUndelivered 表示来信未能送达（目标关闭/归档/删除或投递失败）。
	SentUndelivered SentStatus = "undelivered"
)

// MapFateToSentStatus 将底层信件命运枚举归一为面向用户的五档发信状态。
func MapFateToSentStatus(fate string) SentStatus {
	switch strings.ToLower(strings.TrimSpace(fate)) {
	case "replied":
		return SentReplied
	case "read", "delivered":
		return SentDelivered
	case "held":
		return SentHeld
	case "dropped", "closed", "undelivered", "failed":
		return SentUndelivered
	default:
		return SentQueued
	}
}

// IsSessionTool 报告 toolName 是否属于 plume.sessions 注册的三个工具之一。
func IsSessionTool(toolName string) bool {
	switch toolName {
	case ToolListSessions, ToolReadSession, ToolSendMessage:
		return true
	default:
		return false
	}
}

// ListedSession 描述 list_sessions 返回的单条可见会话快照（含地址、状态与当前 todo 步）。
type ListedSession struct {
	Address       string        `json:"address"`
	ID            string        `json:"id"`
	Name          string        `json:"name,omitempty"`
	Title         string        `json:"title,omitempty"`
	Linked        bool          `json:"linked,omitempty"`
	Status        SessionStatus `json:"status"`
	StatusLabel   string        `json:"statusLabel"`
	WaitingReason string        `json:"waitingReason,omitempty"`
	CurrentTodo   string        `json:"currentTodo,omitempty"`
}

// ReceiptStats 汇总当前回执账本中的五态回执计数。
type ReceiptStats struct {
	Total       int `json:"total"`
	Queued      int `json:"queued"`
	Held        int `json:"held"`
	Delivered   int `json:"delivered"`
	Replied     int `json:"replied"`
	Undelivered int `json:"undelivered"`
}

var (
	listSessionsSchema = json.RawMessage(`{
		"type": "object",
		"properties": {
			"linked": {
				"type": "boolean",
				"description": "When true, only list sessions in the same spawnedFrom linked group."
			},
			"offset": {
				"type": "integer",
				"minimum": 0,
				"description": "0-based pagination offset."
			},
			"limit": {
				"type": "integer",
				"minimum": 1,
				"description": "Maximum number of sessions to return (default 50, max 200)."
			},
			"query": {
				"type": "string",
				"description": "Optional case-insensitive filter on address, title, or short name."
			}
		}
	}`)

	readSessionSchema = json.RawMessage(`{
		"type": "object",
		"properties": {
			"to": {
				"type": "string",
				"description": "Target session ID, short name, or unique title prefix."
			},
			"start": {
				"type": "string",
				"enum": ["head", "tail"],
				"description": "Pagination origin: head (oldest) or tail (newest)."
			},
			"offset": {
				"type": "integer",
				"minimum": 0,
				"description": "0-based offset from start."
			},
			"limit": {
				"type": "integer",
				"minimum": 1,
				"description": "Maximum number of messages to return."
			},
			"maxChars": {
				"type": "integer",
				"minimum": 1,
				"description": "Maximum Unicode character budget per page (default 12000)."
			},
			"query": {
				"type": "string",
				"description": "Case-insensitive keyword filter (space-separated AND terms)."
			}
		},
		"required": ["to"]
	}`)

	sendMessageSchema = json.RawMessage(`{
		"type": "object",
		"properties": {
			"to": {
				"type": "string",
				"description": "Target session ID, short name, or unique title prefix."
			},
			"message": {
				"type": "string",
				"description": "Message body (max 20000 Unicode chars)."
			}
		},
		"required": ["to", "message"]
	}`)
)

type uiTexts struct {
	pluginName string
	pluginDesc string

	sentToPrefix   string
	targetFallback string
	jumpToSession  string

	stateQueued      string
	stateHeld        string
	stateDelivered   string
	stateReplied     string
	stateUndelivered string

	reasonStopped       string
	reasonAutoWakeLimit string
	reasonArchived      string
	reasonDeleted       string
	reasonClosed        string

	settingsStatsTitle      string
	settingsTotalFmt        string
	settingsVisibilityTitle string
	settingsVisibilityRules []string
	settingsLimitsTitle     string
	settingsLimits          []string
}

var zhTexts = uiTexts{
	pluginName: "会话互通",
	pluginDesc: "允许同项目、同 Git 仓库或同源派生链的未归档顶层会话互相查阅、无打扰只读与单向发信。",

	sentToPrefix:   "发送至 ",
	targetFallback: "目标会话",
	jumpToSession:  "跳转会话",

	stateQueued:      "排队中",
	stateHeld:        "等对方开口",
	stateDelivered:   "已送达",
	stateReplied:     "已回复",
	stateUndelivered: "未送达",

	reasonStopped:       "对方会话已停止，消息已暂存待对方下次开口时读取。",
	reasonAutoWakeLimit: "对方已达连续自动唤醒上限（10 轮），消息已暂存待人工介入。",
	reasonArchived:      "目标会话已归档，未读来信已结清关闭。",
	reasonDeleted:       "目标会话已删除，未读来信已结清关闭。",
	reasonClosed:        "目标会话已关闭，未读来信已结清。",

	settingsStatsTitle:      "活跃回执统计",
	settingsTotalFmt:        "回执 %d / %d",
	settingsVisibilityTitle: "可见性隔离规则",
	settingsVisibilityRules: []string{
		"仅允许未归档的顶层会话互通（自动排除子智能体、侧边聊天与已归档会话）。",
		"满足以下任一条件互相可见：同一非空项目、同一 Git 仓库（含主仓/worktree/子目录）或互为派生连通链。",
		"散聊与无项目主目录会话互相严格不可见，防止跨上下文串话。",
	},
	settingsLimitsTitle: "限流与防循环护栏",
	settingsLimits: []string{
		"单封上限 20,000 字",
		"30s 原文去重",
		"令牌桶 30 / 回充 0.5/s（LRU 256 对）",
		"连续自动唤醒上限 10 轮",
		"只读分页 12,000 字/页",
	},
}

var enTexts = uiTexts{
	pluginName: "Session Messaging",
	pluginDesc: "Allow unarchived top-level sessions in the same project, Git repository, or linked spawn group to list, read, and message each other.",

	sentToPrefix:   "Sent to ",
	targetFallback: "target session",
	jumpToSession:  "Jump to session",

	stateQueued:      "Queued",
	stateHeld:        "Waiting for user",
	stateDelivered:   "Delivered",
	stateReplied:     "Replied",
	stateUndelivered: "Undelivered",

	reasonStopped:       "Target session is stopped; letter is held until the user speaks next.",
	reasonAutoWakeLimit: "Target reached the 10-turn auto-wake limit; letter is held for human input.",
	reasonArchived:      "Target session was archived; unread letter closed.",
	reasonDeleted:       "Target session was deleted; unread letter closed.",
	reasonClosed:        "Target session closed; unread letter could not be delivered.",

	settingsStatsTitle:      "Active Receipt Statistics",
	settingsTotalFmt:        "Receipts %d / %d",
	settingsVisibilityTitle: "Visibility Isolation Rules",
	settingsVisibilityRules: []string{
		"Restricted to unarchived top-level sessions (excludes subagents, side chats, and archived sessions).",
		"Peers are visible when sharing a non-empty project, Git common directory (main repo, worktree, or subdir), or spawnedFrom chain.",
		"Loose chats and projectless home-directory chats are strictly isolated from each other.",
	},
	settingsLimitsTitle: "Rate Limits & Safety Guardrails",
	settingsLimits: []string{
		"Max 20,000 chars / message",
		"30s exact dedup window",
		"Bucket 30 / refill 0.5/s (256-pair LRU)",
		"Auto-wake cap: 10 turns",
		"Read pagination: 12,000 chars / page",
	},
}

func textsForLocale(locale string) uiTexts {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "en") {
		return enTexts
	}
	return zhTexts
}

func (t uiTexts) reasonLabel(code string) string {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "session_stopped":
		return t.reasonStopped
	case "auto_wake_limit":
		return t.reasonAutoWakeLimit
	case "session_archived":
		return t.reasonArchived
	case "session_deleted":
		return t.reasonDeleted
	case "session_closed":
		return t.reasonClosed
	default:
		return strings.TrimSpace(code)
	}
}

func (t uiTexts) statusAppearance(status SentStatus) (label string, tone uischema.Tone) {
	switch status {
	case SentQueued:
		return t.stateQueued, uischema.ToneInfo
	case SentHeld:
		return t.stateHeld, uischema.ToneWarning
	case SentDelivered:
		return t.stateDelivered, uischema.ToneSuccess
	case SentReplied:
		return t.stateReplied, uischema.ToneSuccess
	default:
		return t.stateUndelivered, uischema.ToneDanger
	}
}

func normalizeIdentity(id pluginapi.Identity) pluginapi.Identity {
	id.ID = strings.TrimSpace(id.ID)
	if id.ID == "" {
		id.ID = PluginID
	}
	id.Version = strings.TrimSpace(id.Version)
	if id.Version == "" {
		id.Version = defaultPluginVersion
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
			Reason: "Inject peer session prompt context, keep delivery receipts fresh, and publish settings statistics",
		},
		Capabilities: []pluginapi.CapabilityGrant{
			{
				Name:   pluginapi.CapSessionPeer,
				Reason: "List, read, message, and query delivery receipts for visible peer sessions",
			},
			{
				Name:   pluginapi.CapUIPublish,
				Reason: "Publish live send_message receipt cards and native settings statistics",
			},
			{
				Name:   pluginapi.CapUIHostAction,
				Reason: "Navigate to target peer sessions from send_message receipt cards",
			},
			{
				Name:   pluginapi.CapStoreRead,
				Reason: "Read persisted session messaging plugin state",
			},
			{
				Name:   pluginapi.CapStoreWrite,
				Reason: "Persist session messaging plugin state",
			},
		},
		Tools: []pluginapi.ToolDef{
			{
				Name:         ToolListSessions,
				Description:  "List visible peer top-level sessions (same project, same Git repository/worktree, or linked spawn group) with address `name [ref]`, status, and current todo step.",
				Kind:         "list",
				ReadOnly:     true,
				TopLevelOnly: true,
				InputSchema:  listSessionsSchema,
			},
			{
				Name:         ToolReadSession,
				Description:  "Read another visible session's transcript without interrupting it (paginated, default 12000 chars/page, optional keyword query).",
				Kind:         "view",
				ReadOnly:     true,
				TopLevelOnly: true,
				InputSchema:  readSessionSchema,
			},
			{
				Name:         ToolSendMessage,
				Description:  "Send a one-way message to another visible top-level session and immediately return a delivery receipt.",
				ReadOnly:     false,
				TopLevelOnly: true,
				InputSchema:  sendMessageSchema,
			},
		},
		Interceptors: []pluginapi.InterceptorDecl{
			{
				Hook:  pluginapi.InterceptModelContext,
				Phase: pluginapi.PhaseBefore,
				Order: modelContextOrder,
			},
		},
		Events: []pluginapi.EventHook{
			pluginapi.EventTurnFinished,
			pluginapi.EventSessionDeleted,
			pluginapi.EventSessionArchived,
		},
		UISlots: []pluginapi.UISlotDecl{
			{
				Kind:         pluginapi.UISlotToolCard,
				ID:           SendMessageCardSlotID,
				Title:        "发信回执",
				Icon:         "send",
				Tools:        []string{ToolSendMessage},
				Presentation: pluginapi.PresentationHostNative,
				NativeView:   pluginapi.NativeViewSummaryCard,
				Order:        pluginPriority,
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

func buildSettingsDocument(locale string, stats ReceiptStats) uischema.Document {
	txt := textsForLocale(locale)

	ruleNodes := make([]uischema.Node, 0, len(txt.settingsVisibilityRules))
	for _, rule := range txt.settingsVisibilityRules {
		ruleNodes = append(ruleNodes, uischema.Node{
			Kind:  uischema.NodeText,
			Text:  "• " + rule,
			Muted: true,
		})
	}

	limitBadges := make([]uischema.Node, 0, len(txt.settingsLimits))
	for _, chip := range txt.settingsLimits {
		limitBadges = append(limitBadges, uischema.Node{
			Kind: uischema.NodeBadge,
			Text: chip,
			Tone: uischema.ToneNeutral,
		})
	}

	return uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotNativeSettings,
		ID:            SettingsSlotID,
		Title:         txt.pluginName,
		Subtitle:      txt.pluginDesc,
		Icon:          "messages-square",
		Priority:      pluginPriority,
		Nodes: []uischema.Node{
			{
				Kind: uischema.NodeStack,
				Gap:  8,
				Children: []uischema.Node{
					{
						Kind:  uischema.NodeRow,
						Gap:   8,
						Align: "center",
						Wrap:  true,
						Children: []uischema.Node{
							{Kind: uischema.NodeText, Text: txt.settingsStatsTitle},
							{
								Kind: uischema.NodeBadge,
								Text: fmt.Sprintf(txt.settingsTotalFmt, stats.Total, FatesKept),
								Tone: uischema.ToneNeutral,
							},
						},
					},
					{
						Kind:  uischema.NodeRow,
						Gap:   6,
						Align: "center",
						Wrap:  true,
						Children: []uischema.Node{
							{Kind: uischema.NodeBadge, Text: fmt.Sprintf("%s %d", txt.stateQueued, stats.Queued), Tone: uischema.ToneInfo},
							{Kind: uischema.NodeBadge, Text: fmt.Sprintf("%s %d", txt.stateHeld, stats.Held), Tone: uischema.ToneWarning},
							{Kind: uischema.NodeBadge, Text: fmt.Sprintf("%s %d", txt.stateDelivered, stats.Delivered), Tone: uischema.ToneSuccess},
							{Kind: uischema.NodeBadge, Text: fmt.Sprintf("%s %d", txt.stateReplied, stats.Replied), Tone: uischema.ToneSuccess},
							{Kind: uischema.NodeBadge, Text: fmt.Sprintf("%s %d", txt.stateUndelivered, stats.Undelivered), Tone: uischema.ToneDanger},
						},
					},
				},
			},
			{Kind: uischema.NodeDivider, Label: txt.settingsVisibilityTitle},
			{
				Kind:     uischema.NodeStack,
				Gap:      6,
				Children: ruleNodes,
			},
			{Kind: uischema.NodeDivider, Label: txt.settingsLimitsTitle},
			{
				Kind:     uischema.NodeRow,
				Gap:      6,
				Align:    "center",
				Wrap:     true,
				Children: limitBadges,
			},
		},
	}
}
