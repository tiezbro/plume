// Plume 插件协议 v2 常量、版本协商、插件身份、事件/拦截/能力枚举与公共路径标识符校验。
package pluginapi

import (
	"encoding/json"
	"fmt"

	"github.com/wJiaaa/plume/pkg/internal/manifestcheck"
)

// ProtocolVersion 等常量定义插件 v2 协议版本、签名与载荷上限及运行时硬约束。
const (
	// ProtocolVersion 为 v2 线协议主版本。
	ProtocolVersion = 2
	// ManifestVersion 为 v2 清单格式版本。
	ManifestVersion = 2
	// ManifestSignatureDomainV2 是 v2 清单 Ed25519 签名的固定域前缀。
	ManifestSignatureDomainV2 = "plume.plugin.manifest.v2\x00"

	// 清单、签名、载荷、线帧与运行产物大小硬上限。
	MaxManifestBytes    = 128 * 1024
	MaxSigBytes         = 1024
	MaxPayloadBytes     = 256 * 1024
	MaxToolPayloadBytes = MaxPayloadBytes
	// MaxStdioChunkBytes 为 process.stdio 单块原始字节上限（180 KiB 对应 base64 240 KiB < 256 KiB MaxPayloadBytes）。
	MaxStdioChunkBytes    = 180 * 1024
	MaxFrameBytes         = 1024 * 1024
	MaxNodeBundleBytes    = 32 * 1024 * 1024
	MaxUIAssetsTotalBytes = 32 * 1024 * 1024
	MaxBinaryBytes        = 256 * 1024 * 1024
	MaxJSONDepth          = 16

	// 错误文案与精确安全整数 ±(2^53 - 1) 边界。
	MaxErrorMessageRunes       = 256
	MinSafeInt           int64 = -9007199254740991
	MaxSafeInt           int64 = 9007199254740991

	// 线协议超时（1ms..30m，覆盖 human.request 30 分钟非审批提问预算）、默认重试退避与并发/内存上限。
	MinTimeoutMs            = 1
	MaxTimeoutMs            = 1800000
	MinToolTimeoutMs        = 50
	DefaultToolTimeoutMs    = 30000
	DefaultBusyRetryAfterMs = 100
	MinToolConcurrency      = 1
	DefaultToolConcurrency  = 4
	MaxToolConcurrency      = 8
	DefaultMemoryMB         = 256
	MaxMemoryMB             = 512

	// 清单各声明数组的静态条数上限。
	MaxToolsPerManifest        = 64
	MaxUIAssetsPerManifest     = 256
	MaxUISlotsPerManifest      = 32
	MaxCapabilitiesPerManifest = 32
	MaxEventsPerManifest       = 16
	MaxInterceptorsPerManifest = 16
	MaxCommandsPerManifest     = 32
	MaxResourcesPerManifest    = 16
	MaxServicesPerManifest     = 16
	MaxInjectPerManifest       = 16
	MaxEnginesPerManifest      = manifestcheck.MaxEnginesPerManifest
	MaxEngineNativeTools       = manifestcheck.MaxEngineNativeTools
	MaxBinariesPerCap          = manifestcheck.MaxBinariesPerCap
	MaxSearchHintsPerCap       = manifestcheck.MaxSearchHintsPerCap
	MaxEngineSystemPromptBytes = 64 * 1024
	MaxEngineBriefingBytes     = 128 * 1024
	MaxEngineMCPServers        = 16
	MaxEngineMCPHeaders        = 16
)

// V2_0Range 是 Plume v2.0 协议版本区间 [2.0, 2.0]。
var V2_0Range = VersionRange{Major: 2, MinMinor: 0, MaxMinor: 0}

// V2_1Range 是 Plume v2.1 协议版本区间 [2.0, 2.1]（向后兼容 v2.0 插件）。
var V2_1Range = VersionRange{Major: 2, MinMinor: 0, MaxMinor: 1}

// V2_3Range 是 Plume v2.3 协议版本区间 [2.0, 2.3]（向后兼容 v2.0/v2.1/v2.2 插件）。
var V2_3Range = VersionRange{Major: 2, MinMinor: 0, MaxMinor: 3}

// V2_4Range 是 Plume v2.4 协议版本区间 [2.0, 2.4]（向后兼容 v2.0 至 v2.3 插件，新增 provider.token 按需取令牌）。
var V2_4Range = VersionRange{Major: 2, MinMinor: 0, MaxMinor: 4}

// V2_5Range 是 Plume v2.5 协议版本区间 [2.0, 2.5]（向后兼容 v2.0 至 v2.4 插件，新增外观读写能力与侧栏底槽/原生模态窗）。
var V2_5Range = VersionRange{Major: 2, MinMinor: 0, MaxMinor: 5}

// V2_6Range 是 Plume v2.6 协议版本区间 [2.0, 2.6]（向后兼容 v2.0 至 v2.5 插件，新增 observe="owned" 归属观察与 owned 会话作用域）。
var V2_6Range = VersionRange{Major: 2, MinMinor: 0, MaxMinor: 6}

// HostAPIRange 是当前宿主支持的 v2 API 版本区间。
var HostAPIRange = V2_6Range

// Version 表示协商后的主次协议版本。
type Version struct {
	Major uint16 `json:"major"`
	Minor uint16 `json:"minor"`
}

// String 返回形如 "2.0" 的版本字符串。
func (v Version) String() string { return fmt.Sprintf("%d.%d", v.Major, v.Minor) }

// VersionRange 表示同一主版本下支持的次版本闭区间 [MinMinor, MaxMinor]。
type VersionRange struct {
	Major    uint16 `json:"major"`
	MinMinor uint16 `json:"minMinor"`
	MaxMinor uint16 `json:"maxMinor"`
}

// Validate 校验版本区间本身是否合法（v2 纯净协议仅接受 Major == 2）。
func (r VersionRange) Validate() error {
	if r.Major != ProtocolVersion {
		return NewError(CodeIncompatible, fmt.Sprintf("api major version must be %d", ProtocolVersion))
	}
	if r.MinMinor > r.MaxMinor {
		return NewError(CodeIncompatible, "api minMinor exceeds maxMinor")
	}
	return nil
}

// Negotiate 计算宿主与对端版本区间的最高兼容次版本。
// 任一区间非法、主版本非 2 或次版本无交集均返回 CodeIncompatible。
func Negotiate(host, peer VersionRange) (Version, error) {
	if err := host.Validate(); err != nil {
		return Version{}, err
	}
	if err := peer.Validate(); err != nil {
		return Version{}, err
	}
	if host.Major != peer.Major {
		return Version{}, NewError(CodeIncompatible, fmt.Sprintf("major version mismatch: host=%d peer=%d", host.Major, peer.Major))
	}
	low := host.MinMinor
	if peer.MinMinor > low {
		low = peer.MinMinor
	}
	high := host.MaxMinor
	if peer.MaxMinor < high {
		high = peer.MaxMinor
	}
	if low > high {
		return Version{}, NewError(CodeIncompatible, fmt.Sprintf("minor version range has no intersection: host=[%d,%d] peer=[%d,%d]", host.MinMinor, host.MaxMinor, peer.MinMinor, peer.MaxMinor))
	}
	return Version{Major: host.Major, Minor: high}, nil
}

// Identity 描述插件在编译期固化的身份、正式版本与支持的协议范围。
type Identity struct {
	ID      string       `json:"id"`
	Version string       `json:"version"`
	API     VersionRange `json:"api"`
}

// Validate 校验插件身份字段是否满足格式与 v2 版本区间约束。
func (id Identity) Validate() error {
	if !manifestcheck.IsValidPluginID(id.ID) {
		return NewError(CodeInvalidManifest, "invalid plugin id")
	}
	if !manifestcheck.IsValidSemverRelease(id.Version) {
		return NewError(CodeInvalidManifest, "invalid plugin version")
	}
	return id.API.Validate()
}

// EventHook 是 v2 异步只读生命周期事件名称枚举。
type EventHook string

// EventSessionOpened 等常量定义宿主广播给插件的只读生命周期事件名。
const (
	EventSessionOpened   EventHook = "session.opened"
	EventSessionClosed   EventHook = "session.closed"
	EventSessionDeleted  EventHook = "session.deleted"
	EventSessionArchived EventHook = "session.archived"
	EventSessionStopped  EventHook = "session.stopped"
	EventContextReset    EventHook = "context.reset"
	EventTurnFinished    EventHook = "turn.finished"
)

// ValidEventHook 报告 h 是否为 v2 支持的异步只读事件名称。
func ValidEventHook(h EventHook) bool {
	switch h {
	case EventSessionOpened, EventSessionClosed, EventSessionDeleted,
		EventSessionArchived, EventSessionStopped, EventContextReset, EventTurnFinished:
		return true
	default:
		return false
	}
}

// HookOutcome 是 turn.finished 事件的终态枚举。
type HookOutcome string

// OutcomeCompleted 等常量表示单轮执行或工具调用结束时的终态结果。
const (
	OutcomeCompleted HookOutcome = "completed"
	OutcomeCancelled HookOutcome = "cancelled"
	OutcomeFailed    HookOutcome = "failed"
)

// ValidHookOutcome 报告 o 是否为合法的 turn.finished 终态。
func ValidHookOutcome(o HookOutcome) bool {
	return o == OutcomeCompleted || o == OutcomeCancelled || o == OutcomeFailed
}

// InterceptorHook 是 v2 六大分阶段洋葱拦截钩子名称枚举。
type InterceptorHook string

// InterceptPromptSubmit 等常量定义插件可挂载的请求/工具拦截点标识。
const (
	InterceptPromptSubmit   InterceptorHook = "prompt.submit"
	InterceptModelContext   InterceptorHook = "model.context"
	InterceptToolApprove    InterceptorHook = "tool.approve"
	InterceptToolExecute    InterceptorHook = "tool.execute"
	InterceptStepEnd        InterceptorHook = "step.end"
	InterceptContextCompact InterceptorHook = "context.compact"
)

// ValidInterceptorHook 报告 h 是否为合法的 v2 同步拦截钩子名。
func ValidInterceptorHook(h InterceptorHook) bool {
	switch h {
	case InterceptPromptSubmit, InterceptModelContext, InterceptToolApprove,
		InterceptToolExecute, InterceptStepEnd, InterceptContextCompact:
		return true
	default:
		return false
	}
}

// InterceptorPhase 表示同步洋葱拦截器的订阅或触发阶段。
type InterceptorPhase string

// PhaseBefore、PhaseAfter 与 PhaseBoth 定义拦截器在调用前后的介入阶段。
const (
	PhaseBefore InterceptorPhase = "before"
	PhaseAfter  InterceptorPhase = "after"
	PhaseBoth   InterceptorPhase = "both"
)

// ValidInterceptorPhase 报告 p 是否为合法的拦截阶段声明。
func ValidInterceptorPhase(p InterceptorPhase) bool {
	return p == PhaseBefore || p == PhaseAfter || p == PhaseBoth
}

// Capability 是 v2 受控宿主能力声明枚举（覆盖 12 类能力域）。
type Capability string

// CapToolsList 等常量定义插件在清单中声明并经宿主鉴权的全部能力位枚举。
const (
	CapToolsList          Capability = "tools.list"
	CapToolsSync          Capability = "tools.sync"
	CapApprovalRequest    Capability = "approval.request"
	CapApprovalAskLayer   Capability = "approval.ask_layer"
	CapHumanRequest       Capability = "human.request"
	CapWorkspaceRead      Capability = "workspace.read"
	CapWorkspaceWrite     Capability = "workspace.write"
	CapWorkspaceFileLock  Capability = "workspace.file_read_lock"
	CapWorkspaceFileWrite Capability = "workspace.file_commit"
	CapWorkspaceGit       Capability = "workspace.git"
	CapScratchWrite       Capability = "scratch.write"
	CapArtifactSpill      Capability = "artifact.spill"
	CapChangesInclude     Capability = "changes.include"
	CapChangesManage      Capability = "changes.manage"
	CapProcessExec        Capability = "process.exec"
	CapProcessEscalate    Capability = "process.escalate"
	CapProcessStdio       Capability = "process.stdio"
	CapBgJobsTrack        Capability = "bgjobs.track"
	CapWakeupsSchedule    Capability = "wakeups.schedule"
	CapDeliverySend       Capability = "delivery.send"
	CapParentEnqueue      Capability = "parent.enqueue"
	CapSettingsRead       Capability = "settings.read"
	CapSettingsWrite      Capability = "settings.write"
	CapStoreRead          Capability = "store.read"
	CapStoreWrite         Capability = "store.write"
	CapSessionStoreRead   Capability = "session_store.read"
	CapSessionStoreWrite  Capability = "session_store.write"
	CapSecretsSeal        Capability = "secrets.seal"
	CapSecretsUnseal      Capability = "secrets.unseal"
	CapSessionsRead       Capability = "sessions.read"
	CapSessionsWrite      Capability = "sessions.write"
	CapSessionsSubsession Capability = "sessions.subsession"
	CapSessionObserveAll  Capability = "session.observe.all"
	CapSessionManage      Capability = "session.manage"
	CapModelComplete      Capability = "model.complete"
	CapModelImage         Capability = "model.image"
	CapUsageScan          Capability = "usage.scan"
	CapMediaRW            Capability = "media.rw"
	CapResourcesRegister  Capability = "resources.register"
	CapNetFetch           Capability = "net.fetch"
	CapSystemTrash        Capability = "system.trash"
	CapUIPublish          Capability = "ui.publish"
	CapUIHostAction       Capability = "ui.host_action"
	CapEngineList         Capability = "engine.list"
	CapAppearanceRead     Capability = "appearance.read"
	CapAppearanceWrite    Capability = "appearance.write"
)

// ValidCapability 报告 c 是否为 v2 支持的受控能力名称。
func ValidCapability(c Capability) bool {
	switch c {
	case CapToolsList, CapToolsSync, CapApprovalRequest, CapApprovalAskLayer, CapHumanRequest,
		CapWorkspaceRead, CapWorkspaceWrite, CapWorkspaceFileLock, CapWorkspaceFileWrite, CapWorkspaceGit, CapWorktree,
		CapScratchWrite, CapArtifactSpill, CapChangesInclude, CapChangesManage,
		CapProcessExec, CapProcessEscalate, CapProcessStdio,
		CapBgJobsTrack, CapWakeupsSchedule, CapDeliverySend, CapParentEnqueue,
		CapSettingsRead, CapSettingsWrite, CapStoreRead, CapStoreWrite, CapSessionStoreRead, CapSessionStoreWrite,
		CapSecretsSeal, CapSecretsUnseal,
		CapSessionsRead, CapSessionsWrite, CapSessionsSubsession, CapSessionPeer, CapSessionObserveAll, CapSessionManage,
		CapModelComplete, CapModelImage, CapUsageScan,
		CapMediaRW, CapResourcesRegister, CapNetFetch, CapSystemTrash,
		CapUIPublish, CapUIHostAction, CapEngineList,
		CapAppearanceRead, CapAppearanceWrite,
		CapGlobalShortcut, CapScreenCapture, CapScreenPin, CapClipboardWrite, CapFilesExport, CapSSH,
		CapWebPreview, CapBrowser:
		return true
	default:
		return false
	}
}

// HookEvent 是宿主发往插件的异步只读生命周期事件载荷。
type HookEvent struct {
	Name      EventHook       `json:"name"`
	EventID   string          `json:"eventId"`
	SessionID string          `json:"sessionId"`
	TurnID    string          `json:"turnId,omitempty"`
	Outcome   HookOutcome     `json:"outcome,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

// Validate 校验钩子事件结构及 turn.finished 专属字段约束。
func (e HookEvent) Validate() error {
	if !ValidEventHook(e.Name) {
		return NewError(CodeInvalidArgument, "unsupported hook event name")
	}
	if !manifestcheck.IsValidOpaqueRef(e.EventID) || !manifestcheck.IsValidOpaqueRef(e.SessionID) {
		return NewError(CodeInvalidArgument, "invalid eventId or sessionId")
	}
	if e.Name == EventTurnFinished {
		if !manifestcheck.IsValidOpaqueRef(e.TurnID) || !ValidHookOutcome(e.Outcome) {
			return NewError(CodeInvalidArgument, "turn.finished requires valid turnId and outcome")
		}
	} else if e.TurnID != "" || e.Outcome != "" {
		return NewError(CodeInvalidArgument, "turnId and outcome are only valid for turn.finished")
	}
	if len(e.Payload) > MaxPayloadBytes {
		return NewError(CodeInvalidArgument, "hook.event payload exceeds 256 KiB limit")
	}
	return nil
}

// HookInterceptRequest 是宿主发往插件的同步分阶段洋葱拦截请求载荷。
type HookInterceptRequest struct {
	Hook      InterceptorHook  `json:"hook"`
	Phase     InterceptorPhase `json:"phase"`
	SessionID string           `json:"sessionId,omitempty"`
	Payload   json.RawMessage  `json:"payload"`
}

// HookInterceptResponse 是插件对同步拦截钩子的决策响应载荷。
type HookInterceptResponse struct {
	Action       string          `json:"action,omitempty"`
	Patch        json.RawMessage `json:"patch,omitempty"`
	Block        bool            `json:"block,omitempty"`
	Reason       string          `json:"reason,omitempty"`
	ShortCircuit json.RawMessage `json:"shortCircuit,omitempty"`
}

// IsBuiltinNamespace 报告插件 ID 是否落在 Plume 保留的内置命名空间 plume.* 中。
func IsBuiltinNamespace(id string) bool { return manifestcheck.IsBuiltinNamespace(id) }

// IsValidLocalName 校验工具名与本地标识符是否符合 ^[a-z][a-z0-9_]{0,31}$。
func IsValidLocalName(s string) bool { return manifestcheck.IsValidLocalName(s) }

// IsSafeRelativePath 校验相对路径安全（拒绝绝对路径、反斜杠、空段、"."、".."、冒号与控制字符）。
func IsSafeRelativePath(p string) bool { return manifestcheck.IsSafeRelativePath(p) }
