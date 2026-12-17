// Plume v2 受控「插件代管会话（Steward）」作用域、状态快照、未核实转话校验与会话观察事件。
package pluginapi

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/internal/manifestcheck"
	"github.com/wJiaaa/plume/pkg/internal/strictjson"
)

// StewardObserveScope 描述插件对会话的观察范围（""、"owned" 或 "all"）。
type StewardObserveScope string

// StewardObserveNone、StewardObserveOwned 与 StewardObserveAll 定义插件可观察的会话可见范围。
const (
	StewardObserveNone  StewardObserveScope = ""
	StewardObserveOwned StewardObserveScope = "owned"
	StewardObserveAll   StewardObserveScope = "all"
)

// ValidStewardObserveScope 报告 s 是否为合法的 v2 会话观察范围。
func ValidStewardObserveScope(s StewardObserveScope) bool {
	return s == StewardObserveNone || s == StewardObserveOwned || s == StewardObserveAll
}

// StewardManageScope 描述插件对会话的独占管理范围（"" 或 "sessions"）。
type StewardManageScope string

// StewardManageNone 与 StewardManageSessions 定义守护插件可托管的会话控制范围。
const (
	StewardManageNone     StewardManageScope = ""
	StewardManageSessions StewardManageScope = "sessions"
)

// ValidStewardManageScope 报告 s 是否为合法的 v2 会话代管范围。
func ValidStewardManageScope(s StewardManageScope) bool {
	return s == StewardManageNone || s == StewardManageSessions
}

// StewardControlState 描述宿主当前独占的插件代管会话状态快照（不可变纯值）。
type StewardControlState struct {
	Active         bool                `json:"active"`
	PluginID       string              `json:"pluginId,omitempty"`
	DisplayName    string              `json:"displayName,omitempty"`
	ObserveScope   StewardObserveScope `json:"observeScope,omitempty"`
	ManageScope    StewardManageScope  `json:"manageScope,omitempty"`
	StartedAtUnix  int64               `json:"startedAtUnix,omitempty"`
	ForbidAlwaysOK bool                `json:"forbidAlwaysOk"`
}

// RelayNotice 返回代管插件转话时的明确未核实来源声明。
func (s StewardControlState) RelayNotice() string {
	if !s.Active {
		return ""
	}
	name := strings.TrimSpace(s.DisplayName)
	if name == "" {
		name = strings.TrimSpace(s.PluginID)
	}
	if name == "" {
		name = "外部插件"
	}
	return "由「" + name + "」代管转话（来源未经本机用户核实；已禁止「以后不再问」）"
}

// StewardTurnNotice 描述由代管插件发起或转话的单回合归属元数据。
type StewardTurnNotice struct {
	SessionRef  string `json:"sessionRef"`
	PluginID    string `json:"pluginId"`
	DisplayName string `json:"displayName"`
	RelayOrigin string `json:"relayOrigin,omitempty"`
	Unverified  bool   `json:"unverified"`
}

// Validate 校验代管回合通知的字段合法性；代管转话必须显式保留 Unverified=true 语义并过滤控制字符。
func (n StewardTurnNotice) Validate() error {
	if !manifestcheck.IsValidOpaqueRef(n.SessionRef) {
		return NewError(CodeInvalidArgument, "invalid steward sessionRef")
	}
	if !manifestcheck.IsValidPluginID(n.PluginID) {
		return NewError(CodeInvalidArgument, "invalid steward pluginId")
	}
	if n.DisplayName != "" && !manifestcheck.IsValidDisplayText(n.DisplayName, 1, 80) {
		return NewError(CodeInvalidArgument, "invalid steward displayName")
	}
	if n.RelayOrigin != "" && !manifestcheck.IsValidDisplayText(n.RelayOrigin, 1, 128) {
		return NewError(CodeInvalidArgument, "invalid steward relayOrigin")
	}
	if !n.Unverified {
		return NewError(CodeInvalidArgument, "steward relayed turn must remain marked unverified")
	}
	return nil
}

// SessionEventBody 是宿主发往观察者的 session.event 通知载荷。
type SessionEventBody struct {
	Event     string          `json:"event"`
	SessionID string          `json:"sessionId"`
	Draft     string          `json:"draft,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

// DecodeSessionEventBody 严格解码 session.event 通知载荷。
func DecodeSessionEventBody(raw json.RawMessage) (SessionEventBody, error) {
	root, err := parseWireObject(raw, CodeInvalidArgument, "session.event", []string{"event", "sessionId"}, []string{"draft", "payload"})
	if err != nil {
		return SessionEventBody{}, err
	}
	r := strictjson.FieldReader{Node: root}
	ev := SessionEventBody{
		Event:     r.ReqStr("event"),
		SessionID: r.ReqStr("sessionId"),
		Draft:     r.OptStr("draft"),
		Payload:   r.RawMax("payload", false, false, MaxPayloadBytes),
	}
	if r.Err != nil {
		return SessionEventBody{}, NewError(CodeInvalidArgument, "session.event: "+r.Err.Error())
	}
	if !manifestcheck.IsValidOpaqueRef(ev.Event) || !manifestcheck.IsValidOpaqueRef(ev.SessionID) {
		return SessionEventBody{}, NewError(CodeInvalidArgument, "invalid session.event event or sessionId")
	}
	return ev, nil
}

// NavSlot 表示侧栏两大自定义导航入口槽位：顶部横向胶囊栏与新对话下方快捷列表。
type NavSlot string

const (
	NavSlotTopBar       NavSlot = "top_bar"       // 入口一：顶部横向胶囊导航栏
	NavSlotShortcutList NavSlot = "shortcut_list" // 入口二：新对话下方快捷列表
)

// NavPlacement 表示 page 槽位允许挂载的侧栏导航入口位置策略（空值等同 any）。
type NavPlacement string

const (
	NavPlacementAny          NavPlacement = "any"           // 自由分配到入口一或入口二（全局互斥）
	NavPlacementTopBar       NavPlacement = "top_bar"       // 锁定入口一（顶部横向胶囊导航栏）
	NavPlacementShortcutList NavPlacement = "shortcut_list" // 锁定入口二（新对话下方快捷列表）
)

// ValidNavSlot 报告 slot 是否为合法的侧栏导航槽位枚举。
func ValidNavSlot(slot NavSlot) bool {
	return slot == NavSlotTopBar || slot == NavSlotShortcutList
}

// ValidNavPlacement 报告 p 是否为合法的导航入口位置声明枚举。
func ValidNavPlacement(p NavPlacement) bool {
	return p == NavPlacementAny || p == NavPlacementTopBar || p == NavPlacementShortcutList
}

// V2_2Range 是 Plume v2.2 协议版本区间 [2.0, 2.2]（向后兼容 v2.0/v2.1 插件）。
var V2_2Range = VersionRange{Major: 2, MinMinor: 0, MaxMinor: 2}

// v2.2 通用桌面交互、全局快捷键、屏幕采集/贴图、剪贴板与受控导出能力枚举。
const (
	CapGlobalShortcut Capability = "global.shortcut"
	CapScreenCapture  Capability = "screen.capture"
	CapScreenPin      Capability = "screen.pin"
	CapClipboardWrite Capability = "clipboard.write"
	CapFilesExport    Capability = "files.export"
)

// StateScopeShortcut 是 state.sync 用于向注册插件投递全局快捷键触发通知的作用域标识。
const StateScopeShortcut = "shortcut"

// ShortcutTriggeredEvent 是宿主在用户按下全局快捷键后经 state.sync(scope="shortcut") 下发的载荷。
type ShortcutTriggeredEvent struct {
	ID           string `json:"id"`
	Accelerator  string `json:"accelerator,omitempty"`
	GestureToken string `json:"gestureToken,omitempty"`
}

// SettingsNavGroup 表示插件设置页在宿主设置弹窗左侧导航栏中的分组位置。
type SettingsNavGroup string

// SettingsNavBasic 等常量定义插件设置页在宿主导航栏中的归属分组。
const (
	SettingsNavBasic SettingsNavGroup = "basic"
	SettingsNavAgent SettingsNavGroup = "agent"
	SettingsNavVCS   SettingsNavGroup = "vcs"
	SettingsNavData  SettingsNavGroup = "data"
	SettingsNavAbout SettingsNavGroup = "about"
)

// ValidSettingsNavGroup 报告 g 是否为合法的设置弹窗左侧导航分组枚举。
func ValidSettingsNavGroup(g SettingsNavGroup) bool {
	switch g {
	case SettingsNavBasic, SettingsNavAgent, SettingsNavVCS, SettingsNavData, SettingsNavAbout:
		return true
	default:
		return false
	}
}

const (
	// EnvPluginLocale 是宿主向外部插件子进程传递初始解析后界面语言的环境变量名。
	EnvPluginLocale = "PLUME_LOCALE"
	// LocaleZhHans 表示简体中文界面语言。
	LocaleZhHans = "zh-Hans"
	// LocaleEn 表示英文界面语言。
	LocaleEn = "en"
	// StateScopeLocale 是 state.sync 用于广播宿主界面语言变更的作用域标识。
	StateScopeLocale = "locale"
)

// NormalizeLocale 将任意 BCP-47 语言标签收敛为 Plume 支持的两种界面语言（zh-Hans 或 en）；
// 空字符串回落为 zh-Hans，中文变体收敛为 zh-Hans，其余非中文标签统一收敛为 en。
func NormalizeLocale(raw string) string {
	s := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(raw, "_", "-")))
	if s == "" || s == "zh" || strings.HasPrefix(s, "zh-") {
		return LocaleZhHans
	}
	return LocaleEn
}

// DecodeStateSyncBody 严格解码 state.sync 通知载荷。
func DecodeStateSyncBody(raw json.RawMessage) (StateSyncBody, error) {
	root, err := parseWireObject(raw, CodeProtocolError, "state.sync", []string{"scope", "data"}, []string{"sessionId", "revision"})
	if err != nil {
		return StateSyncBody{}, err
	}
	r := strictjson.FieldReader{Node: root}
	out := StateSyncBody{
		Scope:     r.ReqStr("scope"),
		SessionID: r.OptStr("sessionId"),
		Data:      r.RawMax("data", true, false, MaxPayloadBytes),
	}
	if r.Err != nil {
		return StateSyncBody{}, NewError(CodeInvalidArgument, "state.sync: "+r.Err.Error())
	}
	if !isValidStateSyncScope(out.Scope) ||
		(out.SessionID != "" && !manifestcheck.IsValidOpaqueRef(out.SessionID)) {
		return StateSyncBody{}, NewError(CodeInvalidArgument, "invalid state.sync scope or sessionId")
	}
	if rn := root.Get("revision"); rn != nil {
		rev, err := rn.AsUint64()
		if err != nil || rev > uint64(MaxSafeInt) {
			return StateSyncBody{}, NewError(CodeInvalidArgument, "invalid state.sync revision")
		}
		out.Revision = rev
	}
	return out, nil
}

func isValidStateSyncScope(scope string) bool {
	switch scope {
	case "settings", "store", "sessionStore", StateScopeLocale, StateScopeShortcut:
		return true
	default:
		return false
	}
}

// EngineModelMode 表示外部引擎所使用的模型目录来源模式。
type EngineModelMode string

const (
	// EngineModelModeOwnModels 表示引擎自带模型目录（缺省）。
	EngineModelModeOwnModels EngineModelMode = "own_models"
	// EngineModelModeHostModels 表示引擎复用宿主模型目录。
	EngineModelModeHostModels EngineModelMode = "host_models"
)

// ValidEngineModelMode 报告 m 是否为合法的外部引擎模型模式枚举。
func ValidEngineModelMode(m EngineModelMode) bool {
	return manifestcheck.IsValidEngineModelMode(string(m))
}

// ValidEngineApprovalGranularity 报告 g 是否为合法的引擎审批粒度枚举。
func ValidEngineApprovalGranularity(g string) bool {
	return manifestcheck.IsValidEngineApprovalGranularity(g)
}

// ValidEngineNativeToolGroup 报告 g 是否属于 8 组原生工具白名单之一。
func ValidEngineNativeToolGroup(g string) bool {
	return manifestcheck.IsValidEngineNativeToolGroup(g)
}

// EngineCapabilities 描述外部智能体引擎显式声明的 13 项能力开关与审批粒度。
type EngineCapabilities struct {
	Compact             bool   `json:"compact,omitempty"`
	AutoTitle           bool   `json:"autoTitle,omitempty"`
	OneshotText         bool   `json:"oneshotText,omitempty"`
	Revert              bool   `json:"revert,omitempty"`
	Fork                bool   `json:"fork,omitempty"`
	Steer               bool   `json:"steer,omitempty"`
	CWDCommands         bool   `json:"cwdCommands,omitempty"`
	MCPBridge           bool   `json:"mcpBridge,omitempty"`
	NativeSubagents     bool   `json:"nativeSubagents,omitempty"`
	ContextEstimate     bool   `json:"contextEstimate,omitempty"`
	IdleCompaction      bool   `json:"idleCompaction,omitempty"`
	SessionLock         bool   `json:"sessionLock,omitempty"`
	ApprovalGranularity string `json:"approvalGranularity,omitempty"`
}

// EffectiveApprovalGranularity 返回缺省补齐为 "step" 的生效审批粒度。
func (c EngineCapabilities) EffectiveApprovalGranularity() string {
	if c.ApprovalGranularity == "" {
		return EngineApprovalStep
	}
	return c.ApprovalGranularity
}

// EngineFilePreImageState 描述文件变更事件写前/删除状态，区分新建空文件、清空/删除与未知前像语义。
type EngineFilePreImageState string

// EngineFilePreImagePresent 等常量描述外部引擎修改文件前的基线快照存在状态。
const (
	EngineFilePreImagePresent EngineFilePreImageState = "present"
	EngineFilePreImageMissing EngineFilePreImageState = "missing"
	EngineFilePreImageEmpty   EngineFilePreImageState = "empty"
	EngineFilePreImageDeleted EngineFilePreImageState = "deleted"
	EngineFilePreImageUnknown EngineFilePreImageState = "unknown"
)

// ValidEngineFilePreImageState 报告 s 是否为合法的文件前像状态枚举值。
func ValidEngineFilePreImageState(s EngineFilePreImageState) bool {
	switch s {
	case EngineFilePreImagePresent, EngineFilePreImageMissing, EngineFilePreImageEmpty,
		EngineFilePreImageDeleted, EngineFilePreImageUnknown:
		return true
	}
	return false
}

func decodeEngineCapabilitiesNode(n *strictjson.Node) (EngineCapabilities, error) {
	opt := []string{
		"compact", "autoTitle", "oneshotText", "revert", "fork", "steer",
		"cwdCommands", "mcpBridge", "nativeSubagents", "contextEstimate",
		"idleCompaction", "sessionLock", "approvalGranularity",
	}
	if err := n.CheckObjectFields(nil, opt); err != nil {
		return EngineCapabilities{}, err
	}
	r := strictjson.FieldReader{Node: n}
	caps := EngineCapabilities{
		Compact: r.OptBool("compact"), AutoTitle: r.OptBool("autoTitle"),
		OneshotText: r.OptBool("oneshotText"), Revert: r.OptBool("revert"),
		Fork: r.OptBool("fork"), Steer: r.OptBool("steer"),
		CWDCommands: r.OptBool("cwdCommands"), MCPBridge: r.OptBool("mcpBridge"),
		NativeSubagents: r.OptBool("nativeSubagents"), ContextEstimate: r.OptBool("contextEstimate"),
		IdleCompaction: r.OptBool("idleCompaction"), SessionLock: r.OptBool("sessionLock"),
		ApprovalGranularity: r.OptStr("approvalGranularity"),
	}
	if r.Err != nil {
		return EngineCapabilities{}, r.Err
	}
	if n.Get("approvalGranularity") != nil && caps.ApprovalGranularity == "" {
		return EngineCapabilities{}, fmt.Errorf("approvalGranularity must not be empty")
	}
	return caps, nil
}

func decodeBinarySearchHintNode(n *strictjson.Node) (BinarySearchHint, error) {
	if err := n.CheckObjectFields([]string{"root"}, []string{"subpath", "glob", "os"}); err != nil {
		return BinarySearchHint{}, err
	}
	r := strictjson.FieldReader{Node: n}
	h := BinarySearchHint{
		Root: SearchHintRoot(r.ReqStr("root")), Subpath: r.OptStr("subpath"),
		Glob: r.OptStr("glob"), OS: r.OptStr("os"),
	}
	if r.Err != nil {
		return BinarySearchHint{}, r.Err
	}
	if (n.Get("subpath") != nil && h.Subpath == "") ||
		(n.Get("glob") != nil && h.Glob == "") ||
		(n.Get("os") != nil && h.OS == "") {
		return BinarySearchHint{}, fmt.Errorf("searchHint subpath, glob, and os must not be empty when present")
	}
	return h, nil
}
