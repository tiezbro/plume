// Package plugins 定义进程内原生内置插件清单、宿主上下文、14 类按需扩展契约与线程安全注册表。
// 本文件承载插件来源/分类/状态枚举、清单校验、目录概览、偏好存储接口、会话事件模型以及 HostContext 与 BuiltinPlugin 核心接口。
// 本包严禁反向导入 plume/internal/app/state，以防止与 state 形成循环依赖。
package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/core/agent"
	"plume/internal/infra/locales"
)

// PluginSource 标识插件来源：进程内原生内置插件或外部沙箱子进程插件。
type PluginSource string

const (
	SourceBuiltin  PluginSource = "builtin"
	SourceExternal PluginSource = "external"
)

// PluginCategory 标识插件在设置页与目录中的功能归类。
type PluginCategory string

const (
	CategoryWorkspace     PluginCategory = "workspace"
	CategoryCollaboration PluginCategory = "collaboration"
	CategoryWorkflow      PluginCategory = "workflow"
	CategoryAppearance    PluginCategory = "appearance"
	CategoryExtension     PluginCategory = "extension"
)

// PluginStatus 标识插件当前对用户可见的运行状态。
type PluginStatus string

const (
	StatusEnabled     PluginStatus = "enabled"
	StatusDisabled    PluginStatus = "disabled"
	StatusUnavailable PluginStatus = "unavailable"
)

// BuiltinManifest 声明一个进程内原生内置插件的身份、本地化文案、默认启停与能力元数据。
type BuiltinManifest struct {
	ID             string
	Version        string
	Name           func(locales.Messages) string
	Desc           func(locales.Messages) string
	Category       PluginCategory
	Icon           *ui.SVG
	DefaultEnabled bool
	CanDisable     bool
	SoftDeps       []string
	Capabilities   []string
}

// Validate 校验内置插件清单的必填字段与保留命名空间约束（ID 必须为 plume.<suffix>）。
func (m BuiltinManifest) Validate() error {
	if !IsValidBuiltinID(m.ID) {
		return fmt.Errorf("%w: %q", ErrInvalidPluginID, m.ID)
	}
	return nil
}

// DisplayName 返回本地化插件名称，缺省或未提供文案闭包时回退到插件 ID。
func (m BuiltinManifest) DisplayName(msg locales.Messages) string {
	if m.Name != nil {
		if s := strings.TrimSpace(m.Name(msg)); s != "" {
			return s
		}
	}
	return m.ID
}

// Description 返回本地化插件简介，未提供时返回空串。
func (m BuiltinManifest) Description(msg locales.Messages) string {
	if m.Desc != nil {
		return strings.TrimSpace(m.Desc(msg))
	}
	return ""
}

// IsValidBuiltinID 报告 id 是否满足内置插件保留命名空间 plume.<suffix> 与字符集约束。
func IsValidBuiltinID(id string) bool {
	if !strings.HasPrefix(id, "plume.") || len(id) <= len("plume.") || len(id) > 64 {
		return false
	}
	suffix := id[len("plume."):]
	if suffix[0] == '.' || suffix[len(suffix)-1] == '.' {
		return false
	}
	prevDot := false
	for i := 0; i < len(suffix); i++ {
		ch := suffix[i]
		isLower := ch >= 'a' && ch <= 'z'
		isDigit := ch >= '0' && ch <= '9'
		isSep := ch == '-' || ch == '_' || ch == '.'
		if !isLower && !isDigit && !isSep {
			return false
		}
		if ch == '.' && prevDot {
			return false
		}
		prevDot = ch == '.'
	}
	return true
}

// PluginEngineOverview 描述外部智能体引擎插件在设置页展示的探测摘要与强制重探回调。
type PluginEngineOverview struct {
	AgentID      string
	EngineID     string
	DisplayName  string
	ModelMode    string // "own_models" | "host_models"
	Status       string // "ready" | "idle" | "error"
	ModelCount   int
	CommandCount int
	FromCache    bool
	LastError    string
	// Refresh 触发跳过缓存的强制 CLI 与模型探测（Force:true），完成后在主线程回调 onDone。
	Refresh func(onDone func(err error))
}

// PluginOverview 是设置页与诊断面板消费的统一只读插件目录条目（覆盖内置与外部插件）。
type PluginOverview struct {
	ID                string
	Name              string
	Desc              string
	Version           string
	Source            PluginSource
	Origin            string // 外部插件发现来源："market" | "local" | "env"
	Runtime           string // 外部插件运行轨道："node" | "native-bin"
	LocalTrustPending bool   // 外部本地或开发插件是否等待首次授权或变更复审
	Category          PluginCategory
	Icon              *ui.SVG
	Status            PluginStatus
	DesiredEnabled    bool   // 用户持久启用意图，与运行阶段 Phase 严格分离
	Phase             string // 当前运行健康阶段："stopped" | "starting" | "ready" | "degraded" | "faulted"
	Reason            string
	CanDisable        bool
	HasSettings       bool
	ToolCount         int
	SoftDeps          []string
	Capabilities      []string
	Engines           []PluginEngineOverview
}

// PluginPrefStore 为单个内置插件提供隔离的 JSON 配置读写句柄。
// 契约：本接口直接读写主线程独占的 a.Prefs（零锁、非协程安全），仅允许在 UI 主线程调用；
// 后台协程或 Agent 工具需先通过宿主 UI 调度器切回主线程后再调用 Load/Save。
type PluginPrefStore interface {
	Load(dst any) error
	Save(src any) error
}

// OpenSessionTarget 指定插件请求打开目标会话时的目标载体。
type OpenSessionTarget string

const (
	OpenTargetDefault OpenSessionTarget = ""
	OpenTargetActive  OpenSessionTarget = "active"
	OpenTargetSplit   OpenSessionTarget = "split"
	OpenTargetWindow  OpenSessionTarget = "window"
)

// OpenSessionOptions 描述插件请求宿主打开会话时的目标窗格、焦点与已读选项。
type OpenSessionOptions struct {
	Target     OpenSessionTarget
	Focus      bool
	MarkRead   bool
	AllowSplit bool
}

// SessionEventKind 枚举宿主向内置插件广播的会话、轮次、窗格焦点与工作区生命周期事件。
type SessionEventKind string

const (
	EventSessionOpened    SessionEventKind = "session.opened"
	EventSessionClosed    SessionEventKind = "session.closed"
	EventSessionDeleted   SessionEventKind = "session.deleted"
	EventSessionArchived  SessionEventKind = "session.archived"
	EventTurnStarted      SessionEventKind = "turn.started"
	EventTurnFinished     SessionEventKind = "turn.finished"
	EventPaneFocusChanged SessionEventKind = "pane.focus_changed"
	EventWorkspaceChanged SessionEventKind = "workspace.changed"
)

// SessionEvent 是宿主向全部已启用 SessionEventSubscriber 广播的纯值事件载荷。
type SessionEvent struct {
	Kind      SessionEventKind
	SessionID string
	ParentID  string
	TurnID    string
	Outcome   string // "completed" | "cancelled" | "failed" | ""
	PaneID    string
	CWD       string
	ProjectID string
	Deleted   bool
	Archived  bool
	Timestamp time.Time
	Metadata  map[string]string
}

// HostContext 是插件在 Activate 阶段收到的最小宿主能力门面，不暴露 *state.App。
type HostContext interface {
	Context() context.Context
	PluginID() string
	Prefs() PluginPrefStore
	DataDir() string
	IsPluginEnabled(id string) bool
	OpenSession(sessionID string, opts OpenSessionOptions)
	EmitEvent(ev SessionEvent)
	NotifyToast(text string, isError bool)
	RequestRepaint()
	RegisterAgentTool(t agent.Tool)
	RegisterAgentHook(h agent.Hook)
}

// ServiceCaller 为可信内置插件提供宿主命名服务入口，身份由激活上下文固定绑定。
type ServiceCaller interface {
	CallService(ctx context.Context, service, method, sessionID string, payload json.RawMessage) (json.RawMessage, error)
}

// BuiltinPlugin 是进程内原生内置插件必须实现的基础生命周期接口。
// 插件可按需额外实现 contracts.go 中的任意 Contributor 或 SessionEventSubscriber 接口。
type BuiltinPlugin interface {
	Manifest() BuiltinManifest
	Activate(ctx HostContext) error
	Deactivate(ctx context.Context) error
}

// Prioritized 可由内置插件按需实现以声明贡献派发顺序；数值越小越靠前，未实现默认为 0。
type Prioritized interface {
	Priority() int
}

var (
	// ErrNilPlugin 表示尝试注册空插件实例。
	ErrNilPlugin = errors.New("plugins: nil plugin")
	// ErrInvalidPluginID 表示内置插件 ID 未落在 plume.* 保留命名空间或包含非法字符。
	ErrInvalidPluginID = errors.New("plugins: invalid builtin plugin id")
	// ErrDuplicatePlugin 表示同一插件 ID 被重复注册。
	ErrDuplicatePlugin = errors.New("plugins: duplicate plugin id")
	// ErrPluginNotFound 表示目标插件 ID 未注册。
	ErrPluginNotFound = errors.New("plugins: plugin not found")
	// ErrCannotDisable 表示目标插件声明 CanDisable=false，禁止停用。
	ErrCannotDisable = errors.New("plugins: plugin cannot be disabled")
)
