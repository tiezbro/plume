// plugins.go 封装桌面端插件 v2 运行时总装：多目录发现、独立子进程启动器、能力网关 capimpl/capgate、Agent 工具桥接与按帧 UI 合批。
package pluginruntime

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/agent"
	workspacesandbox "plume/internal/core/workspace/sandbox"
	"plume/internal/infra/platform"
	"plume/internal/infra/storage/vault"
	pluginhost "plume/internal/plugin/host"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/host/services"
	pluginlauncher "plume/internal/plugin/launcher"
	"plume/internal/plugin/runtime/agentbridge"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/plugin/runtime/capimpl"
	"plume/internal/plugin/runtime/extproviders"
	"plume/internal/plugin/runtime/mcpbridge"
	"plume/internal/plugin/runtime/noderuntime"
	"plume/internal/plugin/runtime/procstdio"
	"plume/internal/ui/engines/pluginsurface"
)

// EnvPluginPaths 是开发与自定义外部插件路径列表环境变量名（os.PathListSeparator 分隔）。
const EnvPluginPaths = "PLUME_PLUGIN_PATHS"

// Runtime 封装桌面端插件宿主、能力实装网关、Agent 工具桥接与按帧 UI 合批器。
// 生产装配默认注入跨平台独立子进程启动器与正式发行 Ed25519 公钥表，且绝不向 internal/ui/* 暴露 *pluginhost.Host。
type Runtime struct {
	host         *pluginhost.Host
	capRouter    *capimpl.Router
	capGate      *capgate.Gate
	nodeRT       *noderuntime.Manager
	svcReg       *services.Registry
	svcRouter    *services.Router
	hostServices HostServices
	dynamicMCP   map[string]map[string]dynamicMCPEntry
	cmdHub       *extproviders.CommandHub
	mentionHub   *extproviders.MentionHub
	agentReg     *extproviders.AgentRegistry
	procMgr      *procstdio.Manager
	mcpBridge    *mcpbridge.Server
	obsHub       *capext.ObservationHub
	dataDir      string
	baseCtx      context.Context
	baseCancel   context.CancelFunc

	mu                        sync.RWMutex
	agentBridge               *agentbridge.Bridge
	hookAdapter               *agentbridge.HookAdapter
	providerHub               *extproviders.ProviderHub
	setSurfaces               func([]pluginsurface.Surface)
	onError                   func(error)
	onPluginDisabled          func(PluginDisabledEvent)
	onPluginStateChanged      func(pluginID string, enabled bool)
	mountSeqFn                func() uint64
	onInstanceStopped         func(pluginID string, instanceGen uint64)
	onCatalogChanged          func()
	htmlStateSyncCb           func(pluginID, topic string, payload any)
	hostActionGestureVerifier func(pluginID, generation, surfaceID, actionID, targetID, token string) bool
	onActionResult            func(owner, generation, surfaceID, sessionID, docID string, revision uint64, success bool)
	uiBridge                  uiBridgeCallbacks
	activePlugins             map[string]struct{}
	enabledOrder              map[string]uint64
	enableSeq                 uint64
	stateEpoch                map[string]uint64
	toggleSeq                 map[string]uint64
	knownPlugins              map[string]struct{}
	dynamicToolGen            map[string]uint64
	dynamicToolSeq            map[string]uint64
	dynamicToolDefs           map[string][]pluginapi.ToolDef
	manifestTools             map[string]manifestToolsSnapshot
	manifestResMu             sync.Mutex
	resourceRouterBound       bool
	manifestResources         map[string]map[string]string
	restartPending            map[string]struct{}
	restartQueue              []string
	restartRunning            bool
	needAutoStart             bool
	stateSyncFn               func(ctx context.Context, pluginID string, body pluginapi.StateSyncBody) error

	// toggleMu 串行化外部用户启停事务（SetPluginEnabled），位于 syncMu 之外，防止快速停用/重启用交错覆写偏好或误清资源。
	toggleMu sync.Mutex

	// syncMu 串行化全量子系统与目录对账，严格位于 toolsSyncMu 之前；持锁期间绝不调用宿主 RPC 或派发外部回调。
	syncMu sync.Mutex

	// toolsSyncMu 串行化 tools.sync、实例停止静态工具恢复与目录工具同步；
	// 严格遵循单向锁序 toggleMu -> syncMu -> toolsSyncMu -> leaseMu -> rt.mu -> br.mu，持锁期间绝不调用 rt.host.*。
	toolsSyncMu   sync.Mutex
	leaseMu       sync.Mutex
	leases        map[LeaseKey]*PluginLease
	revokedLeases map[string]map[uint64]struct{}

	// suppressMu 为叶锁，仅保护屏蔽计数与待补发脏标志，绝不持锁调用外部逻辑或获取其他锁。
	suppressMu             sync.Mutex
	suppressHostCatalog    int32
	suppressedCatalogDirty bool

	catalogVersion    atomic.Uint64
	stateSyncSeq      atomic.Uint64
	hookSeq           atomic.Uint64
	hookOnce          sync.Once
	hookCh            chan pluginapi.HookEvent
	managedNodeActive bool
	nodePrewarming    atomic.Bool
}

// DefaultPluginRoots 按固定优先级（PLUME_PLUGIN_PATHS > <DataDir>/local-plugins > <DataDir>/plugins）
// 组装默认外部插件发现目录列表，与桌面壳层 WatchPluginDirs 监听目录集合保持一致。
func DefaultPluginRoots(dataDir string) []pluginhost.PluginRoot {
	return buildPluginRoots(dataDir, os.Getenv(EnvPluginPaths))
}

func buildPluginRoots(dataDir, envPaths string) []pluginhost.PluginRoot {
	var roots []pluginhost.PluginRoot
	seen := make(map[string]struct{})
	addRoot := func(origin pluginhost.PluginOrigin, raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		clean := filepath.Clean(trimmed)
		if _, dup := seen[clean]; dup {
			return
		}
		seen[clean] = struct{}{}
		roots = append(roots, pluginhost.PluginRoot{Origin: origin, Dir: clean})
	}
	for _, p := range filepath.SplitList(envPaths) {
		addRoot(pluginhost.OriginEnvPath, p)
	}
	if cleanData := strings.TrimSpace(dataDir); cleanData != "" {
		addRoot(pluginhost.OriginLocal, filepath.Join(cleanData, "local-plugins"))
		addRoot(pluginhost.OriginMarket, filepath.Join(cleanData, "plugins"))
	}
	return roots
}

// New 构造生产桌面插件运行时：接入跨平台独立子进程启动器、多目录优先级发现、能力网关与官方 Ed25519 发行公钥表。
func New(dataDir string, update func(fn func())) *Runtime {
	return NewWithOptions(dataDir, update, nil)
}

// NewWithOptions 构造生产桌面插件运行时，并注入冷启动期持久化插件启停态判定函数 initialEnabled。
func NewWithOptions(dataDir string, update func(fn func()), initialEnabled func(pluginID string) bool) *Runtime {
	return NewWithConfig(pluginhost.Config{
		DataDir:     dataDir,
		PluginRoots: DefaultPluginRoots(dataDir),
		// 通过注入而非让 internal/plugin/launcher 直接导入 workspace/sandbox，
		// 既守住 Tier A 依赖边界，又让桌面 GUI 启动的外部插件在 Unix 继承登录 Shell 环境、
		// 在 Windows 合并注册表最新 PATH 与 API Key。
		Launcher: &pluginlauncher.Launcher{
			BaseEnv: launcherBaseEnv,
		},
		TrustPolicy:      pluginhost.ReleaseTrustPolicy(),
		HostAPI:          pluginapi.HostAPIRange,
		InitialEnabledFn: initialEnabled,
	}, update)
}

func launcherBaseEnv(ctx context.Context) []string {
	cmdEnv := workspacesandbox.CommandEnvContext(ctx, nil)
	if runtime.GOOS != "windows" {
		return cmdEnv
	}
	return mergeWindowsBaseEnv(cmdEnv, platform.FreshTerminalEnv())
}

// mergeWindowsBaseEnv 在 Windows 上合并 CommandEnvContext（含 PLUME_RIPGREP 与安静变量）
// 和 platform.FreshTerminalEnv（重读 HKLM/HKCU 注册表最新 PATH 与 API Key），按大小写不敏感去重。
func mergeWindowsBaseEnv(cmdEnv, freshEnv []string) []string {
	if len(freshEnv) == 0 {
		return cmdEnv
	}
	type envKV struct {
		key string
		val string
	}
	merged := make(map[string]envKV, len(cmdEnv)+len(freshEnv))
	order := make([]string, 0, len(cmdEnv)+len(freshEnv))
	set := func(k, v string) {
		upper := strings.ToUpper(k)
		if _, exists := merged[upper]; !exists {
			order = append(order, upper)
		}
		merged[upper] = envKV{key: k, val: v}
	}

	var cmdPathVal string
	for _, entry := range cmdEnv {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || k == "" {
			continue
		}
		if strings.EqualFold(k, "PATH") {
			cmdPathVal = v
		}
		set(k, v)
	}

	var freshPathKey, freshPathVal string
	for _, entry := range freshEnv {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || k == "" {
			continue
		}
		if strings.EqualFold(k, "PATH") {
			freshPathKey, freshPathVal = k, v
			continue
		}
		set(k, v)
	}

	if combinedPath := mergeWindowsPathLists(freshPathVal, cmdPathVal); combinedPath != "" {
		pathKey := freshPathKey
		if pathKey == "" {
			if prev, ok := merged["PATH"]; ok && prev.key != "" {
				pathKey = prev.key
			} else {
				pathKey = "Path"
			}
		}
		set(pathKey, combinedPath)
	}

	out := make([]string, 0, len(order))
	for _, upper := range order {
		kv := merged[upper]
		out = append(out, kv.key+"="+kv.val)
	}
	return out
}

func mergeWindowsPathLists(parts ...string) string {
	seen := make(map[string]struct{})
	var out []string
	for _, raw := range parts {
		for _, seg := range strings.Split(raw, ";") {
			seg = strings.TrimSpace(seg)
			if seg == "" {
				continue
			}
			norm := strings.ToLower(strings.TrimRight(seg, `\/`))
			if _, dup := seen[norm]; dup {
				continue
			}
			seen[norm] = struct{}{}
			out = append(out, seg)
		}
	}
	return strings.Join(out, ";")
}

// NewWithConfig 使用显式配置构造插件运行时（供测试或受控隔离后端使用）。
func NewWithConfig(cfg pluginhost.Config, update func(fn func())) *Runtime {
	baseCtx, baseCancel := context.WithCancel(context.Background())
	rt := &Runtime{
		dataDir:    strings.TrimSpace(cfg.DataDir),
		baseCtx:    baseCtx,
		baseCancel: baseCancel,
	}
	if cfg.HostAPI.Major == 0 {
		cfg.HostAPI = pluginapi.HostAPIRange
	}
	var v *vault.Vault
	if rt.dataDir != "" {
		v = vault.New(rt.dataDir)
	}
	rt.capRouter = capimpl.New(capimpl.Config{
		DataDir:        rt.dataDir,
		Vault:          v,
		OnStateChanged: rt.onCapStateChanged,
	})
	if cfg.CapabilityRouter == nil {
		cfg.CapabilityRouter = rt.capRouter
	}
	rt.capGate = capgate.NewGate(cfg.CapabilityRouter, cfg.CapabilityQuota)
	rt.capGate.SetDynamicNetFetchDomains(rt.capRouter.DynamicNetFetchDomains)
	if cfg.UIBatch == nil {
		cfg.UIBatch = pluginhost.NewUIBatch(pluginhost.UIBatchConfig{
			Deliver: update,
			Clock:   cfg.Clock,
			OnSnapshot: func(docs []pluginhost.PublishedDocument) {
				rt.deliverSnapshot(docs)
			},
		})
	}
	rt.initSubsystems(&cfg)
	rt.host = pluginhost.New(cfg)
	rt.host.SetDynamicNetFetchDomains(rt.capRouter.DynamicNetFetchDomains)
	rt.wireHostCallbacks()
	rt.host.SetToolsSyncCallback(func(pluginID string, instanceGen, syncSeq uint64, tools []pluginapi.ToolDef) {
		rt.handleToolsSync(pluginID, instanceGen, syncSeq, tools)
	})
	return rt
}

// BindAgent 将外部插件运行时与主 Agent 工具与拦截钩子注册表绑定，自动同步清单工具、洋葱钩子与动态 tools.sync。
func (rt *Runtime) BindAgent(reg *agent.Registry) {
	if rt == nil || reg == nil || rt.host == nil {
		return
	}
	br := agentbridge.New(reg, rt.host, rt.capRouter)
	ha := agentbridge.NewHookAdapter(reg, rt.host)
	rt.mu.Lock()
	rt.agentBridge = br
	rt.hookAdapter = ha
	rt.mu.Unlock()
	if rt.mcpBridge != nil {
		rt.mcpBridge.SetRegistry(reg)
	}
	rt.SyncAgentTools()
}

// AgentBridge 返回已绑定的外部插件 Agent 工具桥接器（未绑定时为 nil）。
func (rt *Runtime) AgentBridge() *agentbridge.Bridge {
	if rt == nil {
		return nil
	}
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	return rt.agentBridge
}

// CapRouter 返回能力网关实装路由器（供扩展阶段注册会话、Steward 与模型能力处理器）。
func (rt *Runtime) CapRouter() *capimpl.Router {
	if rt == nil {
		return nil
	}
	return rt.capRouter
}

// ToolFilter 返回用于过滤已卸载或被 tools.sync 移除的外部插件工具的会话过滤器。
func (rt *Runtime) ToolFilter() agent.SessionToolFilter {
	return func(sessionID string, t agent.Tool) bool {
		if rt == nil {
			return true
		}
		rt.mu.RLock()
		br := rt.agentBridge
		rt.mu.RUnlock()
		if br == nil {
			return true
		}
		return br.ToolFilter()(sessionID, t)
	}
}

// SyncAgentTools 将当前宿主目录中全部外部插件的工具、洋葱钩子、跨插件服务、命令、提及、供应商、资源与观察流同步至运行态。
func (rt *Runtime) SyncAgentTools() {
	rt.syncSubsystems()
}

// SetPluginEnabled 在运行期热启用或热停用指定插件，并同步更新 Agent 工具、资源与前端视图可见性。
func (rt *Runtime) SetPluginEnabled(ctx context.Context, pluginID string, enabled bool) error {
	if rt == nil || rt.host == nil {
		return pluginapi.NewError(pluginapi.CodeNotFound, "plugin runtime unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	pid := strings.TrimSpace(pluginID)

	// toggleMu 仅保护宿主启停与子系统内存状态提交，绝不持锁派发外部回调，杜绝回调重入自锁；
	// 提交时分配单调 toggleSeq，解锁后仅最新版本触发 onStateChanged 防止过期状态反向覆写持久化偏好。
	rt.toggleMu.Lock()
	if err := rt.withHostCatalogSuppressed(true, func() error {
		return rt.host.SetUserEnabled(ctx, pluginID, enabled)
	}); err != nil {
		rt.toggleMu.Unlock()
		return err
	}
	explicitDisabled := ""
	if !enabled {
		explicitDisabled = pid
	}
	plan, myToggleSeq, onStateChanged := rt.commitSubsystemsState(explicitDisabled, pid)
	rt.toggleMu.Unlock()

	rt.dispatchSyncPlan(plan)
	if onStateChanged != nil && pid != "" {
		rt.mu.RLock()
		latest := rt.toggleSeq[pid] == myToggleSeq
		rt.mu.RUnlock()
		if latest {
			onStateChanged(pid, enabled)
		}
	}
	return nil
}

// Attach 将按帧合批后的不可变 UI 快照投递目标绑定到主窗口的声明式表面状态。
func (rt *Runtime) Attach(setSurfaces func([]pluginsurface.Surface)) {
	if rt == nil {
		return
	}
	rt.mu.Lock()
	rt.setSurfaces = setSurfaces
	rt.mu.Unlock()
}

// Host 返回底层插件宿主（仅供进程装配层与测试调用；UI 包由导入门禁严禁引用）。
func (rt *Runtime) Host() *pluginhost.Host {
	if rt == nil {
		return nil
	}
	return rt.host
}

// SetErrorCallback 绑定后台插件动作/扫描失败的错误上报回调（可选）。
func (rt *Runtime) SetErrorCallback(fn func(error)) {
	if rt == nil {
		return
	}
	rt.mu.Lock()
	rt.onError = fn
	rt.mu.Unlock()
}

func (rt *Runtime) reportError(op string, err error) {
	if err == nil || errors.Is(err, context.Canceled) {
		return
	}
	log.Printf("plugin runtime %s error: %v", op, err)
	rt.mu.RLock()
	fn := rt.onError
	rt.mu.RUnlock()
	if fn != nil {
		fn(err)
	}
}

// RefreshAndSync 重新扫描多目录外部插件源并同步工具、钩子、服务、资源与供应商注册态。
func (rt *Runtime) RefreshAndSync(ctx context.Context) error {
	if rt == nil || rt.host == nil {
		return pluginapi.NewError(pluginapi.CodeNotFound, "plugin runtime unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := rt.withHostCatalogSuppressed(true, func() error {
		_, err := rt.host.Refresh(ctx)
		return err
	}); err != nil {
		return err
	}
	rt.SyncAgentTools()
	return nil
}

// StartAsync 在主窗口就绪后于后台异步扫描外部插件目录并同步 Agent 工具注册表。
func (rt *Runtime) StartAsync(ctx context.Context) {
	if rt == nil || rt.host == nil {
		return
	}
	go func() {
		if err := rt.withHostCatalogSuppressed(true, func() error {
			_, err := rt.host.Refresh(ctx)
			return err
		}); err != nil {
			rt.reportError("refresh", err)
			return
		}
		rt.SyncAgentTools()
	}()
}

// withHostCatalogSuppressed 在宿主启停/刷新期间屏蔽中间态目录早发，并通过叶锁 suppressMu 原子配对计数与脏标志；
// 当调用失败或 panic 跳过后续 syncSubsystems 且窗口内曾压下并发目录事件时，锁外补触发对账/通知避免丢事件。
func (rt *Runtime) withHostCatalogSuppressed(willSyncOnSuccess bool, fn func() error) (err error) {
	rt.suppressMu.Lock()
	rt.suppressHostCatalog++
	rt.suppressMu.Unlock()
	completed := false
	defer func() {
		rt.suppressMu.Lock()
		rt.suppressHostCatalog--
		shouldFlush := false
		if rt.suppressHostCatalog == 0 {
			if completed && willSyncOnSuccess && err == nil {
				rt.suppressedCatalogDirty = false
			} else if rt.suppressedCatalogDirty {
				rt.suppressedCatalogDirty = false
				shouldFlush = true
			}
		}
		rt.suppressMu.Unlock()
		if shouldFlush {
			rt.handleHostCatalogChanged()
		}
	}()
	err = fn()
	completed = true
	return err
}

func (rt *Runtime) suppressedCatalogCount() int32 {
	if rt == nil {
		return 0
	}
	rt.suppressMu.Lock()
	defer rt.suppressMu.Unlock()
	return rt.suppressHostCatalog
}

// IsClosed 报告运行时是否已为空或进入已关闭状态（无锁读取基础上下文取消态）。
func (rt *Runtime) IsClosed() bool {
	return rt == nil || (rt.baseCtx != nil && rt.baseCtx.Err() != nil)
}

// Close 在应用退出前有界关闭宿主与合批器，按「阻断新调度 → 停宿主并触发实例租约撤销 → 兜底清残余租约 → 关内部子系统」顺序幂等回收。
func (rt *Runtime) Close(ctx context.Context) error {
	if rt == nil || rt.host == nil {
		return nil
	}
	if rt.baseCancel != nil {
		rt.baseCancel()
	}
	rt.clearServiceLifecycleQueue()
	err := rt.host.Close(ctx)
	rt.closeAllLeases()
	rt.closeSubsystems()
	return err
}
