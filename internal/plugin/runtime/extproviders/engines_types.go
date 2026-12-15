// engines_types.go 定义一等公民智能体引擎注册表的公共类型、内置默认代理元数据、规范 AgentID 与能力元数据提取器。
package extproviders

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/llm"
)

const (
	// DefaultHarnessID 是 Plume 一号内置默认代理插件的稳定标识符（ModelMode 为 host_models）。
	DefaultHarnessID = "plume.default-harness"

	defaultEngineModelsTimeout = 15 * time.Second
)

// EngineInvoker 是外部执行引擎 RPC 的解耦后端接口（与 pluginhost.Host 签名精确对齐）。
type EngineInvoker interface {
	ListEngineModels(ctx context.Context, pluginID string, req pluginapi.EngineModelsRequest) (pluginapi.EngineModelsResponse, error)
	StartEngineTurn(ctx context.Context, pluginID string, req pluginapi.EngineTurnRequest, onEvent func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error)
	SteerEngineTurn(ctx context.Context, pluginID string, req pluginapi.EngineTurnSteerRequest) (pluginapi.EngineTurnSteerResponse, error)
	CancelEngineTurn(pluginID string, body pluginapi.EngineTurnCancelBody) error
}

// EnginePluginMeta 描述外部引擎插件的版本、清单摘要与 process.stdio 可执行文件探测提示。
// 用于计算 (pluginID, version, manifestSHA256, cliBinaryStatDigest) 磁盘缓存失效指纹。
type EnginePluginMeta struct {
	Version        string
	ManifestSHA256 string
	Binaries       []string
	SearchHints    []pluginapi.BinarySearchHint
}

// EnginePluginMetaFromCapabilities 从插件清单版本、摘要及能力声明中提取 process.stdio 二进制与搜索提示元数据。
func EnginePluginMetaFromCapabilities(version, manifestSHA256 string, caps []pluginapi.CapabilityGrant) EnginePluginMeta {
	meta := EnginePluginMeta{
		Version:        strings.TrimSpace(version),
		ManifestSHA256: strings.TrimSpace(manifestSHA256),
	}
	for _, g := range caps {
		if g.Name != pluginapi.CapProcessStdio {
			continue
		}
		meta.Binaries = slices.Clone(g.Binaries)
		meta.SearchHints = slices.Clone(g.SearchHints)
		break
	}
	return normalizeEnginePluginMeta(meta)
}

func (m EnginePluginMeta) equal(o EnginePluginMeta) bool {
	return m.Version == o.Version &&
		m.ManifestSHA256 == o.ManifestSHA256 &&
		slices.Equal(m.Binaries, o.Binaries) &&
		slices.Equal(m.SearchHints, o.SearchHints)
}

// AgentStatus 描述已注册智能体引擎当前的目录就绪状态。
type AgentStatus string

const (
	AgentStatusReady AgentStatus = "ready"
	AgentStatusIdle  AgentStatus = "idle"
	AgentStatusError AgentStatus = "error"
)

// AgentInfo 描述已注册一等公民智能体引擎的只读快照（不含密钥、私有路径或敏感凭据）。
type AgentInfo struct {
	ID           string
	PluginID     string
	EngineID     string
	Builtin      bool
	DisplayName  string
	Description  string
	Icon         string
	ModelMode    pluginapi.EngineModelMode
	Capabilities pluginapi.EngineCapabilities
	NativeTools  []string
	Version      string
	Status       AgentStatus
	ModelCount   int
	FromCache    bool
	LastError    string
}

// AgentModel 描述归属于指定 Agent 的单条规范化模型元数据，供回合路由与模型菜单直接消费。
type AgentModel struct {
	AgentID      string
	PluginID     string
	EngineID     string
	AgentName    string
	Icon         string
	ModelMode    pluginapi.EngineModelMode
	Capabilities pluginapi.EngineCapabilities
	NativeTools  []string
	Model        llm.ProviderModel
}

// AgentRegistryConfig 配置一等公民智能体引擎注册表的执行后端、磁盘缓存目录与超时预算。
type AgentRegistryConfig struct {
	Invoker     EngineInvoker
	DataDir     string
	ListTimeout time.Duration
	BaseCtx     context.Context
}

// AgentID 为指定插件及其声明引擎生成全局唯一且满足 ^[a-z0-9][a-z0-9-]*$ 的规范 Agent 标识；
// 内置默认代理 plume.default-harness 固定返回 DefaultHarnessID。
func AgentID(pluginID, engineID string) string {
	pid := strings.TrimSpace(pluginID)
	eid := strings.TrimSpace(engineID)
	if pid == DefaultHarnessID && (eid == "" || eid == "default") {
		return DefaultHarnessID
	}
	return "eng-" + slugifyEnginePart(pid, "plugin") + "-" + slugifyEnginePart(eid, "engine")
}

type engineTarget struct {
	pluginID string
	engineID string
}

type registeredEnginePlugin struct {
	decls       []pluginapi.EngineDecl
	meta        EnginePluginMeta
	gen         uint64
	catalogGen  uint64 // 最近一次完整完成目录探测或磁盘水合时的 gen；与 gen 相等时表示本代际全部槽位（含 0 模型空槽）均已探测
	diskMissGen uint64 // 最近一次确认磁盘缓存未命中的插件代际，避免主线程高频查询反复 stat/读盘
	diskMissRev uint64 // 与 diskMissGen 配套的 diskStore 写版本号，一旦落盘/清盘即自动失效
}

type agentRuntimeStatus struct {
	status    AgentStatus
	fromCache bool
	lastErr   string
}

type pluginFetchCall struct {
	done chan struct{}
	err  error
}

func builtinDefaultAgent() AgentInfo {
	return AgentInfo{
		ID:           DefaultHarnessID,
		PluginID:     DefaultHarnessID,
		EngineID:     "default",
		Builtin:      true,
		DisplayName:  "Plume",
		Description:  "Built-in Plume agent harness using host models",
		Icon:         "sparkles",
		ModelMode:    pluginapi.EngineModelModeHostModels,
		Capabilities: pluginapi.DefaultHarnessCapabilities(),
		NativeTools:  []string{"fs", "shell", "search", "monitor", "subagents", "web", "interaction", "schedule"},
		Status:       AgentStatusReady,
	}
}
