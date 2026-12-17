// manifest.go 定义 plume.spawn-session 的发行身份常量、设置结构体、工具 JSON Schema 及 v2 清单构造入口。
package spawnsession

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const (
	// PluginID 是开新会话与任务移交内置插件的默认保留标识符。
	PluginID = "plume.spawn-session"
	// DefaultVersion 是未显式传入版本时的默认三段语义化版本号。
	DefaultVersion = "1.0.0"

	// ToolSpawnSession 是模型提出建议卡、询问确认或直接开启新顶层会话的工具名。
	ToolSpawnSession = "spawn_session"
	// ToolHandOffToSession 是以 fork 方式移交进行中任务至新会话的工具名。
	ToolHandOffToSession = "hand_off_to_session"
	// ToolDismissTask 是模型主动撤回未开启建议卡的工具名。
	ToolDismissTask = "dismiss_task"
	// ToolArchiveSession 是登记本轮正常收尾后自动归档当前会话的工具名。
	ToolArchiveSession = "archive_session"

	// OfferRequestSlotID 是另开会话审批请求卡（UISlotRequestCard）的槽位标识。
	OfferRequestSlotID = "offer-request"
	// SpawnToolCardSlotID 是 spawn_session 与 hand_off_to_session 工具卡片（UISlotToolCard）的槽位标识。
	SpawnToolCardSlotID = "spawn-tool-card"
	// ComposerAboveSlotID 是主输入框上方顶部联动条（UISlotComposerAbove）的槽位标识。
	ComposerAboveSlotID = "spawn-composer-above"
	// EnvSectionSlotID 是环境区「关联会话」分区（UISlotEnvironmentSection）的槽位标识。
	EnvSectionSlotID = "started-sessions"
	// SettingsSlotID 是插件详情完整设置项（UISlotNativeSettings）的槽位与文档标识。
	SettingsSlotID = "settings"
	// GeneralSettingsSlotID 是嵌入「设置 › 常规」行为分组的快捷开关槽位（UISlotGeneralSettings）标识。
	GeneralSettingsSlotID = "general-settings"

	// CmdViewLinked 是 Cmd+K 跳转到最高优先级关联会话的命令标识。
	CmdViewLinked = "spawnsession-view-linked"
	// CmdOpenSession 是按参数打开指定关联会话的命令标识。
	CmdOpenSession = "spawnsession-open"
	// CmdOpenPrefix 是 Cmd+K 动态活跃子会话快捷打开命令槽位前缀（spawnsession-open-1..8）。
	CmdOpenPrefix = "spawnsession-open-"

	// SpawnedPromptSectionID 是注入派生会话的静态协作引导段 ID，参与首轮前缀冻结以保住缓存。
	SpawnedPromptSectionID = "plugin:plume.spawn-session:child"
	// OriginPromptSectionID 是注入源会话的静态协作引导段 ID，不写入易变运行态以保住缓存。
	OriginPromptSectionID = "plugin:plume.spawn-session:origin"

	// MaxProposalsPerTurn 限制单轮内模型自主提出（own_initiative）的建议卡数量上限。
	MaxProposalsPerTurn = 3
	// ProposalTTL 限制未开启建议卡与挂起提案的有效期（7 天后自动过期）。
	ProposalTTL = 7 * 24 * time.Hour
	// MaxDismissedIDs 限制持久化已忽略建议卡清单的最大保留条数（超限按 FIFO 淘汰最旧项）。
	MaxDismissedIDs = 200
	// ReportMaxRunes 限制回传源会话的派生会话精炼摘要字符上限（按 Unicode 码点计）。
	ReportMaxRunes = 400

	// TitleMax 是新会话标题最大字符数（按 Unicode 码点计）。
	TitleMax = 60
	// SummaryMax 是建议卡说明最大字符数（按 Unicode 码点计）。
	SummaryMax = 400
	// PromptMax 是任务、背景或移交计划的最大字符数（按 Unicode 码点计）。
	PromptMax = 20_000
	// BackgroundMin 是 fresh 模式背景说明的最短字符数要求。
	BackgroundMin = 80
	// ReasonMax 是 archive_session 可选理由的最大字符数。
	ReasonMax = 200
	// ModelMax 是 spawn_session / hand_off_to_session 可选模型标识的最大字符数。
	ModelMax = 160
	// DefaultOfferTimeout 是 initiation="offer" 询问卡的默认等待超时。
	DefaultOfferTimeout = 30 * time.Minute
)

const (
	pluginPriority        = 30
	envSectionOrder       = 40
	modelContextOrder     = 35
	promptSubmitOrder     = 10
	maxOpaqueSurfaceLen   = 128
	maxPersistedProposals = 120
	maxPersistedLinks     = 200
	maxDynamicCmdChildren = 8
	cardEventUpdated      = "card.updated"
	composerEventUpdated  = "composer.updated"

	// KV 持久化键名。
	kvKeySettings = "settings"
	kvKeyState    = "state"

	// 原生声明式槽位（native_settings / environment_section）控件与动作标识常量。
	ctrlOffersEnabled  = "offers_enabled"
	actionClearDismiss = "clear_dismissed"
	actionOpenPrefix   = "open_session_"

	// UI RPC 方法名常量。
	rpcProposalApprove = "proposal.approve"
	rpcProposalDismiss = "proposal.dismiss"
	rpcProposalOptions = "proposal.update_options"
	rpcOfferAccept     = "offer.accept"
	rpcOfferDecline    = "offer.decline"
	rpcOfferNeverAsk   = "offer.never_ask"
	rpcOfferDismiss    = "offer.dismiss"
	rpcOpenSession     = "open_session"
)

// Settings 定义 plume.spawn-session 的持久化设置结构，用于插件 KV 存储及旧 PluginPrefs 一次性种子迁入。
type Settings struct {
	Offers    *bool    `json:"offers,omitempty"`
	Dismissed []string `json:"dismissed,omitempty"`
}

// BoolPtr 返回指向布尔值 v 的指针，便于构造 Settings 种子或更新载荷。
func BoolPtr(v bool) *bool { return &v }

// OffersEnabled 返回当前是否启用主动询问另开会话（默认开启）。
func (s Settings) OffersEnabled() bool {
	if s.Offers == nil {
		return true
	}
	return *s.Offers
}

// Clone 返回 Settings 的深拷贝副本，避免调用方修改切片或指针污染插件内部状态。
func (s Settings) Clone() Settings {
	out := Settings{}
	if s.Offers != nil {
		v := *s.Offers
		out.Offers = &v
	}
	if len(s.Dismissed) > 0 {
		out.Dismissed = append([]string(nil), s.Dismissed...)
	}
	return out
}

func cloneSettingsPtr(src *Settings) *Settings {
	if src == nil {
		return nil
	}
	cp := src.Clone()
	return &cp
}

func pickFirstSeed(seeds []*Settings) *Settings {
	for _, s := range seeds {
		if s != nil {
			return cloneSettingsPtr(s)
		}
	}
	return nil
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

var (
	spawnSessionSchema = json.RawMessage(`{
		"type": "object",
		"properties": {
			"initiation": {
				"type": "string",
				"enum": ["offer", "user_asked", "own_initiative"],
				"description": "Whose idea the session is: offer, user_asked, or own_initiative."
			},
			"title": {
				"type": "string",
				"description": "Imperative phrase starting with a verb, at most 60 characters."
			},
			"name": {
				"type": "string",
				"description": "Short handle (lowercase letters, digits, hyphens, max 24 chars). Derived from title if omitted."
			},
			"summary": {
				"type": "string",
				"description": "own_initiative only: one or two plain sentences explaining why now and what it will do."
			},
			"prompt": {
				"type": "string",
				"description": "Task briefing: what to do, scope, and done criteria. Required except for offer step 1."
			},
			"context": {
				"type": "string",
				"enum": ["fresh", "fork"],
				"description": "Context mode: fresh (default) or fork."
			},
			"background": {
				"type": "string",
				"description": "Required with context fresh (at least 80 chars): goal, decisions, constraints, and how this piece fits."
			},
			"use_worktree": {
				"type": "boolean",
				"description": "Run the new session in an isolated Git worktree when editing files concurrently."
			},
			"model": {
				"type": "string",
				"description": "Optional model or external CLI engine ID for the new session (read agent://models first to look up exact IDs). Used directly on user_asked; pre-fills the card for user confirmation on offer or own_initiative."
			},
			"thinking_effort": {
				"type": "string",
				"enum": ["off", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"],
				"description": "Optional thinking effort override for the new session."
			},
			"proposal_id": {
				"type": "string",
				"description": "Start an accepted offer (with prompt/background or fork) or an existing suggestion card."
			}
		},
		"required": ["initiation"],
		"additionalProperties": false
	}`)

	handOffSchema = json.RawMessage(`{
		"type": "object",
		"properties": {
			"title": {
				"type": "string",
				"description": "The in-progress task being handed off, at most 60 characters."
			},
			"name": {
				"type": "string",
				"description": "Short handle (lowercase letters, digits, hyphens, max 24 chars)."
			},
			"plan": {
				"type": "string",
				"description": "What is done and what remains step by step so the forked session can continue."
			},
			"prompt": {
				"type": "string",
				"description": "Alias for plan."
			},
			"use_worktree": {
				"type": "boolean",
				"description": "True when the handed-off task will edit files concurrently with this conversation."
			},
			"model": {
				"type": "string",
				"description": "Optional model or external CLI engine ID for the forked session (read agent://models first to look up exact IDs)."
			},
			"thinking_effort": {
				"type": "string",
				"enum": ["off", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"],
				"description": "Optional thinking effort override for the forked session."
			}
		},
		"required": ["title"],
		"additionalProperties": false
	}`)

	dismissTaskSchema = json.RawMessage(`{
		"type": "object",
		"properties": {
			"proposal_id": {
				"type": "string",
				"description": "The proposal_id or spawn_session call id of the suggestion card to withdraw."
			}
		},
		"required": ["proposal_id"],
		"additionalProperties": false
	}`)

	archiveSessionSchema = json.RawMessage(`{
		"type": "object",
		"properties": {
			"reason": {
				"type": "string",
				"description": "Optional brief summary of what finished (max 200 chars)."
			}
		},
		"additionalProperties": false
	}`)
)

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
			Reason: "Track spawned session report-back hooks, inject collaboration prompt guidance, and publish settings and linked session slots",
		},
		Capabilities: []pluginapi.CapabilityGrant{
			{
				Name:   pluginapi.CapSessionsRead,
				Reason: "Verify top-level sessions, inspect linked sessions, and extract final assistant replies for report-back",
			},
			{
				Name:   pluginapi.CapSessionsWrite,
				Reason: "Archive sessions automatically after turn completion when requested via archive_session or AutoArchive",
			},
			{
				Name:   pluginapi.CapSessionsSubsession,
				Reason: "Atomically launch spawned or handed-off sessions with fork, optional worktree, and report-back wiring",
			},
			{
				Name:   pluginapi.CapSessionPeer,
				Reason: "Deliver concise turn-finished reports back to the origin session and query linked lineage context",
			},
			{
				Name:   pluginapi.CapWorktree,
				Reason: "Read worktree branch and dirty status for linked session composer strips and proposal cards",
			},
			{
				Name:   pluginapi.CapStoreRead,
				Reason: "Load persisted offers setting, dismissed proposal list, and spawned report-back bindings",
			},
			{
				Name:   pluginapi.CapStoreWrite,
				Reason: "Persist offers setting, 200-item dismissed proposal FIFO, and spawned session bindings",
			},
			{
				Name:   pluginapi.CapUIPublish,
				Reason: "Publish composer strips, environment sections, native settings, and live proposal/offer card payloads",
			},
			{
				Name:   pluginapi.CapUIHostAction,
				Reason: "Open origin or linked sessions and display user notifications on card or strip interaction",
			},
		},
		Tools: []pluginapi.ToolDef{
			{
				Name:         ToolSpawnSession,
				Description:  "Propose, offer, or launch a linked top-level session for a self-contained task (initiation: offer, user_asked, or own_initiative; optional worktree, fork, and model/external CLI engine via agent://models).",
				Kind:         "spawn",
				ReadOnly:     false,
				TopLevelOnly: true,
				InputSchema:  spawnSessionSchema,
			},
			{
				Name:         ToolHandOffToSession,
				Description:  "Hand off the in-progress task to a forked top-level session with the remaining plan (optional worktree and model/external CLI engine via agent://models) so this conversation can address a new unrelated topic.",
				Kind:         "spawn",
				ReadOnly:     false,
				TopLevelOnly: true,
				InputSchema:  handOffSchema,
			},
			{
				Name:         ToolDismissTask,
				Description:  "Withdraw an unstarted own_initiative suggestion card when it no longer applies, or report if the user already started it.",
				Kind:         "manage",
				ReadOnly:     false,
				TopLevelOnly: true,
				InputSchema:  dismissTaskSchema,
			},
			{
				Name:         ToolArchiveSession,
				Description:  "Schedule this top-level conversation to archive automatically once the current turn ends cleanly (only when explicitly requested by the user).",
				Kind:         "manage",
				ReadOnly:     false,
				TopLevelOnly: true,
				InputSchema:  archiveSessionSchema,
			},
		},
		Commands: buildBaseCommandDecls(pluginapi.LocaleZhHans),
		Interceptors: []pluginapi.InterceptorDecl{
			{
				Hook:  pluginapi.InterceptModelContext,
				Phase: pluginapi.PhaseBefore,
				Order: modelContextOrder,
			},
			{
				Hook:  pluginapi.InterceptPromptSubmit,
				Phase: pluginapi.PhaseBefore,
				Order: promptSubmitOrder,
			},
		},
		Events: []pluginapi.EventHook{
			pluginapi.EventSessionOpened,
			pluginapi.EventSessionClosed,
			pluginapi.EventSessionArchived,
			pluginapi.EventSessionDeleted,
			pluginapi.EventSessionStopped,
			pluginapi.EventTurnFinished,
		},
		UISlots: []pluginapi.UISlotDecl{
			{
				Kind:  pluginapi.UISlotRequestCard,
				ID:    OfferRequestSlotID,
				Title: zhTexts.offerCardSlotTitle,
				Icon:  "git-fork",
				Tools: []string{ToolSpawnSession},
				Order: pluginPriority,
			},
			{
				Kind:  pluginapi.UISlotToolCard,
				ID:    SpawnToolCardSlotID,
				Title: zhTexts.toolCardSlotTitle,
				Icon:  "git-fork",
				Tools: []string{ToolSpawnSession, ToolHandOffToSession},
				Order: pluginPriority,
			},
			{
				Kind:  pluginapi.UISlotComposerAbove,
				ID:    ComposerAboveSlotID,
				Title: zhTexts.composerAboveTitle,
				Icon:  "git-fork",
				Order: pluginPriority,
			},
			{
				Kind:  pluginapi.UISlotEnvironmentSection,
				ID:    EnvSectionSlotID,
				Title: zhTexts.envSectionTitle,
				Icon:  "git-fork",
				Order: envSectionOrder,
			},
			{
				// 不声明 SettingsNavGroup，避免在左侧设置导航独占一级菜单；完整配置收纳于插件详情，核心开关由 general_settings 嵌入「常规」页。
				Kind:  pluginapi.UISlotNativeSettings,
				ID:    SettingsSlotID,
				Title: zhTexts.pluginName,
				Icon:  "git-fork",
				Order: pluginPriority,
			},
			{
				Kind:  pluginapi.UISlotGeneralSettings,
				ID:    GeneralSettingsSlotID,
				Title: zhTexts.settingsOffersLabel,
				Icon:  "git-fork",
				Order: pluginPriority,
			},
		},
	}
}
