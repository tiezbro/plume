// Package plugins 定义供 L3 垂直业务域与主壳层共享的插件目录、槽位请求/响应纯值 DTO、枚举与纯辅助函数。
// 本文件承载插件来源/分类/状态枚举、保留命名空间校验、统一只读目录概览以及会话打开目标选项。
// 本包严禁反向导入 plume/internal/app/state，以防止与 state 形成循环依赖。
package plugins

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

// PluginSource 标识插件来源：内置契约插件或外部沙箱子进程插件。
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

// PluginOverview 是设置页与诊断面板消费的统一只读插件目录条目（覆盖内置契约与外部插件）。
type PluginOverview struct {
	ID                string
	Name              string
	Desc              string
	Version           string
	Source            PluginSource
	Origin            string // 插件发现来源："builtin" | "market" | "local" | "env"
	Runtime           string // 插件运行轨道："builtin-contract" | "node" | "native-bin"
	Execution         string // 插件执行模式："sandbox" | "direct"
	TrustSource       string // 可信来源："official_key" | "local_fingerprint" | "sandbox_default"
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

// OpenSessionTarget 指定请求打开目标会话时的目标载体。
type OpenSessionTarget string

const (
	OpenTargetDefault OpenSessionTarget = ""
	OpenTargetActive  OpenSessionTarget = "active"
	OpenTargetSplit   OpenSessionTarget = "split"
	OpenTargetWindow  OpenSessionTarget = "window"
)

// OpenSessionOptions 描述请求宿主打开会话时的目标窗格、焦点与已读选项。
type OpenSessionOptions struct {
	Target     OpenSessionTarget
	Focus      bool
	MarkRead   bool
	AllowSplit bool
}
