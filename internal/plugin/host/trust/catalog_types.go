// Plume v2 插件目录快照、来源层级、工具索引与发现候选结构定义。
package trust

import (
	"runtime"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const (
	// MaxDiscoveredPlugins 是单个插件安装根目录允许扫描的最大条目数。
	MaxDiscoveredPlugins = 128
	// MaxBinaryBytes 是单个原生插件二进制文件的大小上限（256 MiB）。
	MaxBinaryBytes int64 = pluginapi.MaxBinaryBytes
)

// CurrentPlatform 返回当前宿主运行的 GOOS-GOARCH 平台键。
func CurrentPlatform() string {
	return runtime.GOOS + "-" + runtime.GOARCH
}

// PluginOrigin 标识插件目录的发现来源优先级层级（内置 > 环境变量 > 本地 > 市场）。
type PluginOrigin string

// OriginBuiltin 等常量定义插件目录的四个来源优先级层级。
const (
	OriginBuiltin PluginOrigin = "builtin"
	OriginEnvPath PluginOrigin = "env"
	OriginLocal   PluginOrigin = "local"
	OriginMarket  PluginOrigin = "market"
)

// TrustSource 标识外部插件当前生效的运行信任来源，用于直跑准入审计与设置页徽标派生。
type TrustSource string

// TrustSourceOfficialKey 等常量定义外部插件的三类运行信任来源。
const (
	TrustSourceOfficialKey      TrustSource = "official_key"
	TrustSourceLocalFingerprint TrustSource = "local_fingerprint"
	TrustSourceSandboxDefault   TrustSource = "sandbox_default"
)

// PluginRoot 描述单个待扫描的外部插件目录及其来源层级。
type PluginRoot struct {
	Origin PluginOrigin
	Dir    string
}

// PluginStatus 表示目录项当前的可用状态。
type PluginStatus string

// StatusEnabled 与 StatusDisabled 定义目录快照中插件是否处于可调用启用状态。
const (
	StatusEnabled  PluginStatus = "enabled"
	StatusDisabled PluginStatus = "disabled"
)

// RuntimePhase 标识插件当前真实的运行时健康阶段，与用户持久启用意图 DesiredEnabled 严格分离。
type RuntimePhase string

// PhaseStopped 等常量定义插件当前在目录快照中呈现的 5 个真实运行时健康阶段。
const (
	PhaseStopped  RuntimePhase = "stopped"
	PhaseStarting RuntimePhase = "starting"
	PhaseReady    RuntimePhase = "ready"
	PhaseDegraded RuntimePhase = "degraded"
	PhaseFaulted  RuntimePhase = "faulted"
)

// QualifiedTool 表示经宿主命名空间限定（pluginID/localName）的可调用工具元数据。
type QualifiedTool struct {
	QualifiedName string
	PluginID      string
	LocalName     string
	Def           pluginapi.ToolDef
}

// PluginEntry 是 Catalog 中暴露给上层的不可变 v2 插件条目快照。
type PluginEntry struct {
	ID                      string
	Version                 string
	DisplayName             string
	Description             string
	Origin                  PluginOrigin
	Dir                     string
	Shadows                 []string
	Status                  PluginStatus
	DisabledCode            pluginapi.Code
	DisabledReason          string
	Generation              string
	Runtime                 pluginapi.RuntimeKind
	Tools                   []QualifiedTool
	ToolDefs                []pluginapi.ToolDef
	Hooks                   []pluginapi.EventHook
	Capabilities            []pluginapi.CapabilityGrant
	UISlots                 []pluginapi.UISlotDecl
	Observe                 pluginapi.StewardObserveScope
	Manage                  pluginapi.StewardManageScope
	Interceptors            []pluginapi.InterceptorDecl
	Commands                []pluginapi.CommandDecl
	Resources               []pluginapi.ResourceSchemeDecl
	Provides                []pluginapi.ServiceDecl
	Inject                  []string
	Engines                 []pluginapi.EngineDecl
	Providers               bool
	HasSettings             bool
	UserDisabled            bool
	DesiredEnabled          bool
	Phase                   RuntimePhase
	LocalTrustPending       bool
	ReservedPlumeAuthorized bool
	Execution               pluginapi.ExecutionMode
	TrustSource             TrustSource
	DirectAuthorized        bool
	StagedUIDir             string
}

// Catalog 是 Host.List / Host.Refresh 返回的不可变只读索引快照。
type Catalog struct {
	Plugins     []PluginEntry
	Tools       []QualifiedTool
	SnapshotSeq uint64
}

// DiscoveredPlugin 描述扫描并完成信任/资产初检后的单个外部插件候选记录。
type DiscoveredPlugin struct {
	DirName                 string
	DirPath                 string
	Origin                  PluginOrigin
	Shadows                 []string
	ID                      string
	Manifest                pluginapi.Manifest
	ManifestSHA256          string
	Artifact                pluginapi.Artifact
	ArtifactSHA256          string
	UIAssetsDigest          string
	Generation              string
	KeyID                   string
	Unsigned                bool
	LocalTrusted            bool
	LocalDevMode            bool
	LocalTrustPending       bool
	ReservedPlumeAuthorized bool
	Execution               pluginapi.ExecutionMode
	TrustSource             TrustSource
	DirectAuthorized        bool
	DisabledCode            pluginapi.Code
	DisabledReason          string
}

// Disabled 报告该候选插件是否因校验、兼容或信任问题被禁用。
func (d *DiscoveredPlugin) Disabled() bool {
	return d.DisabledCode != ""
}
