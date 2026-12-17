// bind.go 提供插件高阶能力的统一单次提交入口 Bind（合并纯后端与桌面模式，支持中途失败逆序回收与幂等反注册）
// 以及零 settings/providers 耦合的外部智能体引擎模型桥接 BindAgentRegistryModels。
package capabilities

import (
	"errors"
	"log"
	"strings"
	"sync/atomic"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	mcpstore "plume/internal/core/agent/runtime/mcp/store"
	"plume/internal/core/llm"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/plugin/runtime/extproviders"
)

// ExternalEngineModelSnapshot 描述从 AgentRegistry 投影出的单条外部智能体引擎模型只读快照。
// 供组合根转换为 settings/providers.ExternalEngineModel，保持本包零业务域依赖且根包零 extproviders 依赖。
type ExternalEngineModelSnapshot struct {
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

// ExternalEngineBridge 描述只读外部智能体引擎模型数据源，可直接适配至 settings/providers.ExternalEngineSource。
type ExternalEngineBridge struct {
	CatalogVersion func() uint64
	RegistryGen    func() uint64
	WarmupAll      func()
	Snapshot       func() (models []ExternalEngineModelSnapshot, hasUnloaded bool)
}

// BindAgentRegistryModels 将指定 *extproviders.AgentRegistry 投影为只读模型数据源并注册变更监听，
// 返回的 stop 函数幂等，可在卸载或绑定回滚时移除本次订阅并拦截已经入队的回调。
func BindAgentRegistryModels(
	rt *state.Runtime,
	reg *extproviders.AgentRegistry,
	catalogVersion func() uint64,
	onChanged func(),
) (ExternalEngineBridge, func(), bool) {
	if reg == nil {
		return ExternalEngineBridge{}, func() {}, false
	}
	bridge := ExternalEngineBridge{
		CatalogVersion: catalogVersion,
		RegistryGen:    reg.Generation,
		WarmupAll:      func() { _ = reg.AllEngineModels() },
		Snapshot: func() (out []ExternalEngineModelSnapshot, hasUnloaded bool) {
			for _, ag := range reg.ListAgents() {
				if ag.Builtin || ag.ModelMode == pluginapi.EngineModelModeHostModels {
					continue
				}
				for _, em := range reg.CachedModelsForAgent(ag.ID) {
					out = append(out, ExternalEngineModelSnapshot{
						AgentID:      em.AgentID,
						PluginID:     em.PluginID,
						EngineID:     em.EngineID,
						AgentName:    em.AgentName,
						Icon:         em.Icon,
						ModelMode:    em.ModelMode,
						Capabilities: em.Capabilities,
						NativeTools:  em.NativeTools,
						Model:        em.Model,
					})
				}
			}
			// 以插件级 catalogGen 与错误态综合判定待预热状态，避免多引擎插件的 0 模型空槽位常驻 unloaded。
			return out, reg.HasPendingModelLoad()
		},
	}
	if onChanged == nil {
		return bridge, func() {}, true
	}
	var disposed atomic.Bool
	unsubscribe := reg.OnChanged(func(_ string) {
		if disposed.Load() {
			return
		}
		if rt != nil {
			rt.Dispatch(func() {
				if !disposed.Load() {
					onChanged()
				}
			})
			return
		}
		onChanged()
	})
	return bridge, func() {
		disposed.Store(true)
		unsubscribe()
	}, true
}

// BindOptions 描述将插件运行时单次原子绑定到纯后端或完整桌面能力宿主的参数集合。
type BindOptions struct {
	// Backend 是已构造的纯后端能力宿主；若为 nil 且 Desktop 非空，将自动复用 Desktop 内嵌的 Backend。
	Backend *Backend
	// Desktop 可选：传入时在本次单次提交中叠加桌面 UI 能力；为 nil 时按纯后端模式绑定。
	Desktop *Desktop
	// Steward 可选：传入时绑定为 capext.StewardOps 并挂载当前运行时的认领/停止与横幅状态回调。
	Steward *Steward
	// ExtraDeps 可选：在提交 BindExtendedCapabilities 前补齐同运行时的其余宿主能力字段
	//（如 DesktopOps/WorktreeOps/ScheduledOps/CollabSubsessionOps/ParentQueueOps/SSHHost/WebHost/Appearance/TrashFn）。
	ExtraDeps func(*capext.Deps) error
	// OnExternalEnginesBound 可选：接收本次构造好的外部引擎模型桥接以装配到供应商配置。
	OnExternalEnginesBound func(ExternalEngineBridge) error
	// OnExternalEnginesChanged 可选：外部引擎注册表发生变更时的主线程刷新回调。
	OnExternalEnginesChanged func()
}

// BuildCapextDeps 基于 BindOptions 组装本次单次提交所需的完整 capext.Deps（不触发运行时提交）。
func BuildCapextDeps(opts BindOptions) (capext.Deps, error) {
	b := resolveBindBackend(opts)
	if b == nil {
		return capext.Deps{}, errors.New("capabilities backend is required")
	}
	deps := b.BuildCapextDeps()
	if opts.Desktop != nil {
		deps.SessionOps = opts.Desktop
		deps.PeerOps = opts.Desktop
		deps.ModelOps = opts.Desktop
		deps.ChangesOps = opts.Desktop
	}
	if opts.Steward != nil {
		deps.StewardOps = opts.Steward
	}
	if opts.ExtraDeps != nil {
		if err := opts.ExtraDeps(&deps); err != nil {
			return capext.Deps{}, err
		}
	}
	return deps, nil
}

// Bind 统一完成纯后端或完整桌面能力绑定：对同一插件运行时严格只提交一次完整的 BindExtendedCapabilities 与 BindHostServices，
// 同时接入动态 MCP、ProviderRegistry、store.OnDeleted 与 rt.OnClose。
// 若构造或绑定中途任一步失败，按 LIFO 逆序完整回收本次已登记的全部订阅与能力并返回错误；
// 返回的解绑函数严格幂等，重复调用仅释放一次。
func Bind(opts BindOptions) (func(), error) {
	b := resolveBindBackend(opts)
	if b == nil || b.pluginRT == nil {
		return nil, errors.New("capabilities bind requires backend and plugin runtime")
	}
	if b.pluginRT.IsClosed() {
		return nil, errors.New("capabilities bind rejected: plugin runtime is closed")
	}
	pluginRT := b.pluginRT
	rt := b.rt

	deps, err := BuildCapextDeps(opts)
	if err != nil {
		return nil, err
	}
	hs := buildHostServices(b, opts)

	var cleanups []func()
	addCleanup := func(fn func()) {
		if fn != nil {
			cleanups = append(cleanups, fn)
		}
	}
	rollback := func(cause error) (func(), error) {
		runCleanupsLIFO(cleanups)
		return nil, cause
	}

	// 1. 绑定动态 MCP 列表、目录投影与传输工厂，并在回滚/解绑时恢复旧值。
	if rt != nil && rt.Ext != nil {
		prevDyn := rt.Ext.DynamicMCPServers
		prevDirs := rt.Ext.PluginMCPDirs
		rt.Ext.DynamicMCPServers = pluginRT.DynamicMCPServers
		rt.Ext.PluginMCPDirs = func() []mcpstore.PluginDir {
			var dirs []mcpstore.PluginDir
			for _, entry := range pluginRT.CatalogSnapshot() {
				// 因为内置契约插件没有外部落盘目录，过滤空 Dir 可避免误读当前工作目录下的 .mcp.json。
				if entry.Status == "enabled" && strings.TrimSpace(entry.Dir) != "" {
					dirs = append(dirs, mcpstore.PluginDir{Name: entry.ID, Dir: entry.Dir})
				}
			}
			return dirs
		}
		addCleanup(func() {
			rt.Ext.DynamicMCPServers = prevDyn
			rt.Ext.PluginMCPDirs = prevDirs
		})
		if rt.Ext.ExtBundle != nil && rt.Ext.ExtBundle.MCP != nil {
			mcpMgr := rt.Ext.ExtBundle.MCP
			mcpMgr.SetPluginTransportFactory(pluginRT.PluginMCPTransport)
			addCleanup(func() {
				mcpMgr.SetPluginTransportFactory(nil)
			})
		}
	}

	// 2. 订阅会话删除清理与运行时关停钩子（幂等包装防止 OnClose 与显式 unbind 重复执行）。
	if cr := pluginRT.CapRouter(); b.store != nil && cr != nil {
		rawUnsub := b.store.OnDeleted(func(sessionID string) {
			pluginRT.DeleteSessionMCPBridge(sessionID)
			if delErr := cr.DeleteSessionData(sessionID); delErr != nil {
				log.Printf("plugin session data cleanup %s warning: %v", sessionID, delErr)
			}
		})
		var storeUnsubDone atomic.Bool
		unsubStore := func() {
			if storeUnsubDone.CompareAndSwap(false, true) {
				rawUnsub()
			}
		}
		addCleanup(unsubStore)
		if rt != nil {
			unregClose := rt.OnClose(unsubStore)
			addCleanup(unregClose)
		}
	}

	// 3. 绑定 Steward 运行时认领/停止与横幅状态回调。
	if opts.Steward != nil {
		addCleanup(opts.Steward.AttachRuntime(pluginRT))
	}

	// 4. 绑定外部智能体引擎模型桥接。
	if opts.OnExternalEnginesBound != nil || opts.OnExternalEnginesChanged != nil {
		bridge, stopEngines, ok := BindAgentRegistryModels(rt, pluginRT.AgentRegistry(), pluginRT.CatalogVersion, opts.OnExternalEnginesChanged)
		if ok {
			addCleanup(stopEngines)
			if opts.OnExternalEnginesBound != nil {
				if bindErr := opts.OnExternalEnginesBound(bridge); bindErr != nil {
					return rollback(bindErr)
				}
			}
		}
	}

	// 5. 绑定 Agent MCP 工具桥与供应商注册表。
	if rt != nil && rt.Agent != nil {
		pluginRT.BindMCPBridgeAgent(rt.Agent)
	}
	if b.provReg != nil {
		pluginRT.BindProviderRegistry(b.provReg)
	}

	// 6. 单次提交完整扩展能力与宿主服务（绝不先提交后端再被桌面覆盖）。
	pluginRT.BindExtendedCapabilities(deps)
	addCleanup(func() {
		pluginRT.BindExtendedCapabilities(capext.Deps{})
	})
	pluginRT.BindHostServices(hs)
	addCleanup(func() {
		pluginRT.BindHostServices(pluginruntime.HostServices{})
	})

	var released atomic.Bool
	return func() {
		if !released.CompareAndSwap(false, true) {
			return
		}
		runCleanupsLIFO(cleanups)
	}, nil
}

func resolveBindBackend(opts BindOptions) *Backend {
	if opts.Backend != nil {
		return opts.Backend
	}
	if opts.Desktop != nil {
		return opts.Desktop.Backend
	}
	return nil
}

func buildHostServices(b *Backend, opts BindOptions) pluginruntime.HostServices {
	hs := b.HostServices()
	if opts.Desktop != nil {
		hs.Plan = opts.Desktop.queryOrOpenPlan
	}
	if opts.Desktop != nil && opts.Desktop.app != nil && b.rt != nil {
		app := opts.Desktop.app
		rt := b.rt
		hs.Changed = func() {
			rt.PostUI(func() { turnhost.SyncMCPServersForApp(app, false) })
		}
	}
	return hs
}

func runCleanupsLIFO(cleanups []func()) {
	for i := len(cleanups) - 1; i >= 0; i-- {
		if cleanups[i] != nil {
			cleanups[i]()
		}
	}
}
