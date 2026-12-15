// plugins.go 封装桌面端插件 v2 运行时总装：多目录发现、OS 沙箱、能力网关 capimpl/capgate、Agent 工具桥接与按帧 UI 合批。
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
	"plume/internal/plugin/runtime/agentbridge"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/plugin/runtime/capimpl"
	"plume/internal/plugin/runtime/extproviders"
	"plume/internal/plugin/runtime/mcpbridge"
	"plume/internal/plugin/runtime/noderuntime"
	"plume/internal/plugin/runtime/procstdio"
	pluginsandbox "plume/internal/plugin/sandbox"
	"plume/internal/ui/engines/pluginsurface"
)

// EnvPluginPaths 是开发与自定义外部插件路径列表环境变量名（os.PathListSeparator 分隔）。
const EnvPluginPaths = "PLUME_PLUGIN_PATHS"

// Runtime 封装桌面端插件宿主、能力实装网关、Agent 工具桥接与按帧 UI 合批器。
// 生产装配默认注入跨平台 OS 隔离启动器与正式发行 Ed25519 公钥表，且绝不向 internal/ui/* 暴露 *pluginhost.Host。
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
	onPluginDisabled          func(pluginID string)
	onPluginStateChanged      func(pluginID string, enabled bool)
	onInstanceStopped         func(pluginID string, instanceGen uint64)
	onCatalogChanged          func()
	htmlStateSyncCb           func(pluginID, topic string, payload any)
	hostActionGestureVerifier func(pluginID, generation, surfaceID, actionID, targetID, token string) bool
	onActionResult            func(owner, generation, surfaceID, sessionID, docID string, revision uint64, success bool)
	uiBridge                  uiBridgeCallbacks
	activePlugins             map[string]struct{}
	enabledOrder              map[string]uint64
	enableSeq                 uint64
	knownPlugins              map[string]struct{}
	dynamicToolGen            map[string]uint64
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

	// toolsSyncMu 串行化 tools.sync、实例停止静态工具恢复与目录工具同步；
	// 严格遵循单向锁序 toolsSyncMu -> leaseMu -> rt.mu -> br.mu，持锁期间绝不调用 rt.host.*。
	toolsSyncMu   sync.Mutex
	leaseMu       sync.Mutex
	leases        map[LeaseKey]*PluginLease
	revokedLeases map[string]map[uint64]struct{}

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

// New 构造生产桌面插件运行时：接入跨平台 OS 沙箱后端、多目录优先级发现、能力网关与官方 Ed25519 发行公钥表。
func New(dataDir string, update func(fn func())) *Runtime {
	return NewWithOptions(dataDir, update, nil)
}

// LocalTrustApproveOptions 转发 pluginhost.LocalTrustApproveOptions，供应用壳层透传防 TOCTOU 本地信任审批快照而不直引 plugin/host。
type LocalTrustApproveOptions = pluginhost.LocalTrustApproveOptions

// NewWithOptions 构造生产桌面插件运行时，并注入冷启动期持久化插件启停态判定函数 initialEnabled。
func NewWithOptions(dataDir string, update func(fn func()), initialEnabled func(pluginID string) bool) *Runtime {
	return NewWithConfig(pluginhost.Config{
		DataDir:     dataDir,
		PluginRoots: DefaultPluginRoots(dataDir),
		Launcher:    pluginsandbox.DefaultLauncher(),
		// 通过注入而非让 internal/plugin/sandbox 直接导入 workspace/sandbox，
		// 既守住 Tier A 依赖边界，又让桌面 GUI 启动的可信直跑插件在 Unix 继承登录 Shell 环境、
		// 在 Windows 合并注册表最新 PATH 与 API Key。
		DirectLauncher: &pluginsandbox.DirectLauncher{
			BaseEnv: directLauncherBaseEnv,
		},
		TrustPolicy:      pluginhost.ReleaseTrustPolicy(),
		HostAPI:          pluginapi.HostAPIRange,
		InitialEnabledFn: initialEnabled,
	}, update)
}

func directLauncherBaseEnv(ctx context.Context) []string {
	cmdEnv := workspacesandbox.CommandEnvContext(ctx, nil)
	if runtime.GOOS != "windows" {
		return cmdEnv
	}
	return mergeWindowsDirectBaseEnv(cmdEnv, platform.FreshTerminalEnv())
}

// mergeWindowsDirectBaseEnv 在 Windows 上合并 CommandEnvContext（含 PLUME_RIPGREP 与安静变量）
// 和 platform.FreshTerminalEnv（重读 HKLM/HKCU 注册表最新 PATH 与 API Key），按大小写不敏感去重。
func mergeWindowsDirectBaseEnv(cmdEnv, freshEnv []string) []string {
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
	rt.host.SetToolsSyncCallback(func(pluginID string, instanceGen uint64, tools []pluginapi.ToolDef) {
		rt.handleToolsSync(pluginID, instanceGen, tools)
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
	if err := rt.host.SetUserEnabled(ctx, pluginID, enabled); err != nil {
		return err
	}
	if !enabled {
		rt.syncSubsystemsWithDisabled(pid)
	} else {
		rt.SyncAgentTools()
	}
	// 状态变更回调在锁外触发，供主壳持久化偏好并刷新局部 UI 信号，避免与 rt.mu 形成重入死锁。
	rt.mu.RLock()
	onStateChanged := rt.onPluginStateChanged
	rt.mu.RUnlock()
	if onStateChanged != nil {
		onStateChanged(pid, enabled)
	}
	return nil
}

// ApproveLocalTrust 按完整防 TOCTOU 快照批准本地/开发外部插件的指纹授权并同步其工具注册。
func (rt *Runtime) ApproveLocalTrust(ctx context.Context, pluginID string, opts LocalTrustApproveOptions) error {
	if rt == nil || rt.host == nil {
		return pluginapi.NewError(pluginapi.CodeNotFound, "plugin runtime unavailable")
	}
	if err := rt.host.ApproveLocalTrust(ctx, pluginID, opts); err != nil {
		return err
	}
	rt.SyncAgentTools()
	return nil
}

// ApproveLocalDirect 针对当前目录中的待审本地或开发直跑插件重新核验落盘目录，并携带防 TOCTOU 指纹快照批准直跑授权。
func (rt *Runtime) ApproveLocalDirect(ctx context.Context, pluginID string) error {
	if rt == nil || rt.host == nil {
		return pluginapi.NewError(pluginapi.CodeNotFound, "plugin runtime unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	id := strings.TrimSpace(pluginID)
	if id == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "plugin id is required")
	}
	entry, found := rt.findCatalogEntry(id)
	if !found {
		return pluginapi.NewError(pluginapi.CodeNotFound, "plugin not found")
	}
	if entry.Origin != string(pluginhost.OriginLocal) && entry.Origin != string(pluginhost.OriginEnvPath) {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "local direct approval only applies to local or env plugins")
	}
	if entry.Execution != string(pluginapi.ExecutionDirect) {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "plugin does not declare direct execution")
	}
	if strings.TrimSpace(entry.Dir) == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "plugin directory is unavailable")
	}
	insp, err := InspectLocalDir(entry.Dir)
	if err != nil {
		return err
	}
	if insp.ID != id || insp.Execution != string(pluginapi.ExecutionDirect) {
		return pluginapi.NewError(pluginapi.CodeUntrusted, pluginhost.LocalTrustReasonDigestChanged)
	}
	return rt.ApproveLocalTrust(ctx, id, LocalTrustApproveOptions{
		AllowDirect:      true,
		ExpectedDir:      insp.Dir,
		ExpectedManifest: insp.ManifestSHA256,
		ExpectedArtifact: insp.ArtifactSHA256,
		ExpectedUIAssets: insp.UIAssetsDigest,
	})
}

func (rt *Runtime) findCatalogEntry(pluginID string) (PluginEntry, bool) {
	for _, entry := range rt.CatalogSnapshot() {
		if entry.ID == pluginID {
			return entry, true
		}
	}
	return PluginEntry{}, false
}

// RevokeLocalTrust 吊销本地/开发外部插件授权并立即移除其工具与活跃视图。
func (rt *Runtime) RevokeLocalTrust(ctx context.Context, pluginID string) error {
	if rt == nil || rt.host == nil {
		return pluginapi.NewError(pluginapi.CodeNotFound, "plugin runtime unavailable")
	}
	if err := rt.host.RevokeLocalTrust(ctx, pluginID); err != nil {
		return err
	}
	rt.syncSubsystemsWithDisabled(strings.TrimSpace(pluginID))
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
	if _, err := rt.host.Refresh(ctx); err != nil {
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
		if _, err := rt.host.Refresh(ctx); err != nil {
			rt.reportError("refresh", err)
			return
		}
		rt.SyncAgentTools()
	}()
}

// Close 在应用退出前有界关闭宿主与合批器，回收全部子进程、活跃租约与观察流定时器。
func (rt *Runtime) Close(ctx context.Context) error {
	if rt == nil || rt.host == nil {
		return nil
	}
	rt.closeSubsystems()
	if rt.baseCancel != nil {
		rt.baseCancel()
	}
	err := rt.host.Close(ctx)
	rt.closeAllLeases()
	return err
}
