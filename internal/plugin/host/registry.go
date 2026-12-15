// Package pluginhost 实现原生插件统一宿主（多目录发现、双轨验签与本地指纹授权、私有 staging、四通道并发进程生命周期与 60Hz UI 合批）。
// 本文件承载 Host 核心定义、透明子包类型导出与构造入口 New。
package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/host/steward"
	"plume/internal/plugin/host/trust"
	"plume/internal/plugin/host/uibatch"
)

// 透明重导出子原子包公开类型与常量，便于上层 plugin/runtime 经统一宿主门面消费。
type (
	Clock             = uibatch.Clock
	Stoppable         = uibatch.Stoppable
	PublishedDocument = uibatch.PublishedDocument
	UIBatchStats      = uibatch.UIBatchStats
	UIBatchConfig     = uibatch.UIBatchConfig
	UIBatch           = uibatch.UIBatch
	PluginOrigin      = trust.PluginOrigin
	TrustSource       = trust.TrustSource
	PluginRoot        = trust.PluginRoot
	PluginStatus      = trust.PluginStatus
	RuntimePhase      = trust.RuntimePhase
	QualifiedTool     = trust.QualifiedTool
	PluginEntry       = trust.PluginEntry
	Catalog           = trust.Catalog
	SignatureFile     = trust.SignatureFile
	TrustedKey        = trust.TrustedKey
	TrustPolicy       = trust.TrustPolicy
	VerifiedManifest  = trust.VerifiedManifest
	Verifier          = trust.Verifier
	LocalTrustRecord  = trust.LocalTrustRecord
	LocalTrustStore   = trust.LocalTrustStore
	CapabilityRouter  = capgate.Router
	CallerIdentity    = capgate.CallerIdentity
	CapabilityRequest = capgate.Request
	CapabilityHandler = capgate.Handler
	QuotaConfig       = capgate.QuotaConfig
)

const (
	OriginBuiltin                 = trust.OriginBuiltin
	OriginEnvPath                 = trust.OriginEnvPath
	OriginLocal                   = trust.OriginLocal
	OriginMarket                  = trust.OriginMarket
	TrustSourceOfficialKey        = trust.TrustSourceOfficialKey
	TrustSourceLocalFingerprint   = trust.TrustSourceLocalFingerprint
	TrustSourceSandboxDefault     = trust.TrustSourceSandboxDefault
	StatusEnabled                 = trust.StatusEnabled
	StatusDisabled                = trust.StatusDisabled
	PhaseStopped                  = trust.PhaseStopped
	PhaseStarting                 = trust.PhaseStarting
	PhaseReady                    = trust.PhaseReady
	PhaseDegraded                 = trust.PhaseDegraded
	PhaseFaulted                  = trust.PhaseFaulted
	MaxBinaryBytes                = trust.MaxBinaryBytes
	DevAllowUnsignedEnv           = trust.DevAllowUnsignedEnv
	LocalTrustReasonRequired      = trust.LocalTrustReasonRequired
	LocalTrustReasonDigestChanged = trust.LocalTrustReasonDigestChanged
	MaxTotalPendingUIBytes        = uibatch.MaxTotalPendingUIBytes
)

var (
	NewUIBatch             = uibatch.NewUIBatch
	CurrentPlatform        = trust.CurrentPlatform
	NewVerifier            = trust.NewVerifier
	SignManifest           = trust.SignManifest
	ReleaseTrustPolicy     = trust.ReleasePolicy
	OpenLocalTrustStore    = trust.OpenLocalTrustStore
	IsLocalTrustPendingErr = trust.IsLocalTrustPendingErr
)

// Config 配置插件宿主根路径、多目录优先级来源、双轨信任策略、能力网关、隔离启动器、时钟与生命周期预算。
type Config struct {
	DataDir             string
	PluginsDir          string
	PluginRoots         []PluginRoot
	StagingDir          string
	TrustPolicy         TrustPolicy
	LocalTrust          *trust.LocalTrustStore
	CapabilityRouter    capgate.Router
	CapabilityQuota     capgate.QuotaConfig
	Launcher            SandboxLauncher
	DirectLauncher      SandboxLauncher
	Clock               Clock
	UIBatch             *UIBatch
	HostAPI             pluginapi.VersionRange
	Target              string
	MaxRunning          int
	HeartbeatInterval   time.Duration
	HeartbeatTimeout    time.Duration
	IdleTimeout         time.Duration
	ShutdownGrace       time.Duration
	CancelGrace         time.Duration
	CircuitWindow       time.Duration
	CircuitOpenDuration time.Duration
	CircuitThreshold    int
	CloseBudget         time.Duration

	OnToolsSync        func(pluginID string, instanceGen uint64, tools []pluginapi.ToolDef)
	OnHostAction       func(ctx context.Context, pluginID string, req pluginapi.UIHostActionRequest) (json.RawMessage, error)
	OnUIHTMLPublish    func(pluginID, instanceGeneration string, body pluginapi.UIPublishBody)
	OnServiceCall      func(ctx context.Context, caller capgate.CallerIdentity, req pluginapi.ServiceCallRequest) (pluginapi.ServiceCallResponse, error)
	OnProviderChanged  func(pluginID string, body pluginapi.ProviderChangedBody)
	OnStateSync        func(pluginID string, body pluginapi.StateSyncBody)
	OnInstanceStopped  func(pluginID string, instanceGen uint64)
	OnCatalogChanged   func()
	OnDiagnostic       func(op, pluginID string, err error)
	InitialEnabledFn   func(pluginID string) bool
	NodeBinaryResolver func(context.Context) (string, error)
}

// HostStats 汇报宿主生命周期与流控观测指标（不含任何敏感业务内容）。
type HostStats struct {
	LaunchAttempts uint64
	RunningProcs   int
	DroppedHooks   uint64
	DeniedCaps     uint64
	DroppedUI      uint64
	Restarts       uint64
}

type pendingStart struct {
	pluginID string
	cancel   context.CancelFunc
}

type externalPlugin struct {
	id              string
	host            *Host
	mu              sync.Mutex
	state           RuntimeState
	userDisabled    bool
	waitingDeps     bool
	waitingDepsWhy  string
	current         *trust.DiscoveredPlugin
	stagedImage     *VerifiedImage
	tools           map[string]pluginapi.ToolDef
	toolAliases     map[string]string
	dynamicTools    []pluginapi.ToolDef
	hasDynamicTools bool
	events          map[pluginapi.EventHook]struct{}

	activeInst          *runningInstance
	retired             []*runningInstance
	turnInst            map[string]*runningInstance
	startCancel         context.CancelFunc
	startDone           chan struct{}
	lastStartErr        *pluginapi.Error
	startingOrigin      trust.PluginOrigin
	startingKeyID       string
	startingUnsigned    bool
	startingLocalTrust  bool
	startingExecution   pluginapi.ExecutionMode
	startingDirPath     string
	startingManifestSHA string
	startingArtifactSHA string
	startingUIDigest    string
	startingImage       *VerifiedImage
	breaker             circuitBreaker
	restarts            uint64
	helloFeatureGen     string
	helloFeatures       map[string]struct{}
}

func (p *externalPlugin) clearStartingLocked() {
	p.startCancel = nil
	p.startingOrigin = ""
	p.startingKeyID = ""
	p.startingUnsigned = false
	p.startingLocalTrust = false
	p.startingExecution = ""
	p.startingDirPath = ""
	p.startingManifestSHA = ""
	p.startingArtifactSHA = ""
	p.startingUIDigest = ""
	p.startingImage = nil
}

type hostDynamicRouter struct {
	host *Host
}

func loadCallback[T any](mu *sync.RWMutex, p *T) T {
	mu.RLock()
	defer mu.RUnlock()
	return *p
}

func storeCallback[T any](h *Host, dst *T, val T) {
	if h == nil {
		return
	}
	h.cbMu.Lock()
	*dst = val
	h.cbMu.Unlock()
}

func (r hostDynamicRouter) Invoke(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	downstream := loadCallback(&r.host.cbMu, &r.host.capRouter)
	if downstream == nil {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "capability router is not configured")
	}
	return downstream.Invoke(ctx, req)
}

// Host 是 Plume v2 外部插件四通道并发调度与生命周期宿主。
// 唯一合法锁序：Host.mu (L1) → externalPlugin.mu (L2) → runningInstance.mu (L3) → transport/uiBatch (L4)。
type Host struct {
	cfg            Config
	verifier       Verifier
	launcher       SandboxLauncher
	directLauncher SandboxLauncher
	clock          Clock
	uiBatch        *UIBatch
	steward        *steward.Controller
	localTrust     *trust.LocalTrustStore
	capGate        *capgate.Gate
	lifeCtx        context.Context
	lifeCancel     context.CancelFunc

	cbMu               sync.RWMutex
	capRouter          capgate.Router
	onToolsSync        func(pluginID string, instanceGen uint64, tools []pluginapi.ToolDef)
	onHostAction       func(ctx context.Context, pluginID string, req pluginapi.UIHostActionRequest) (json.RawMessage, error)
	onUIHTMLPublish    func(pluginID, instanceGeneration string, body pluginapi.UIPublishBody)
	onServiceCall      func(ctx context.Context, caller capgate.CallerIdentity, req pluginapi.ServiceCallRequest) (pluginapi.ServiceCallResponse, error)
	onProviderChanged  func(pluginID string, body pluginapi.ProviderChangedBody)
	onStateSync        func(pluginID string, body pluginapi.StateSyncBody)
	onInstanceStopped  func(pluginID string, instanceGen uint64)
	onCatalogChanged   func()
	onDiagnostic       func(op, pluginID string, err error)
	nodeBinaryResolver func(context.Context) (string, error)

	closed atomic.Bool
	locale atomic.Value

	mu               sync.RWMutex
	snapshotSeq      uint64
	builtinSpecs     map[string]*builtinSpecRecord
	externals        map[string]*externalPlugin
	catalog          Catalog
	serviceConflicts map[string]string
	reservedProcs    int // 原子追踪从 Starting 入口直至外部子进程 child.Wait() 结束的全局外部进程名额
	allInsts         map[*runningInstance]struct{}
	zeroProcsCh      chan struct{}
	zeroInstsCh      chan struct{}
	closeStarted     bool
	closeDone        chan struct{}
	closeErrs        []error
	closeErr         error
	nextStartID      uint64
	pendingStarts    map[uint64]*pendingStart
	startWG          sync.WaitGroup

	nextInstanceGen atomic.Uint64
	launchAttempts  atomic.Uint64
	droppedHooks    atomic.Uint64
	deniedCaps      atomic.Uint64
	droppedUI       atomic.Uint64
	totalRestarts   atomic.Uint64
}

// New 构造 v2 插件宿主。未指定 Launcher 或 DirectLauncher 时固定使用拒绝型 DenySandboxLauncher，绝不以普通进程降级运行外部插件。
func New(cfg Config) *Host {
	if len(cfg.PluginRoots) == 0 {
		switch {
		case cfg.PluginsDir != "":
			cfg.PluginRoots = []PluginRoot{{Origin: OriginMarket, Dir: filepath.Clean(cfg.PluginsDir)}}
		case cfg.DataDir != "":
			cfg.PluginRoots = []PluginRoot{
				{Origin: OriginLocal, Dir: filepath.Join(cfg.DataDir, "local-plugins")},
				{Origin: OriginMarket, Dir: filepath.Join(cfg.DataDir, "plugins")},
			}
		}
	} else {
		roots := make([]PluginRoot, len(cfg.PluginRoots))
		copy(roots, cfg.PluginRoots)
		cfg.PluginRoots = roots
	}
	if cfg.PluginsDir == "" && cfg.DataDir != "" {
		cfg.PluginsDir = filepath.Join(cfg.DataDir, "plugins")
	}
	if cfg.StagingDir == "" && cfg.DataDir != "" {
		cfg.StagingDir = filepath.Join(cfg.DataDir, ".plugin-staging")
	}
	if cfg.LocalTrust != nil {
		if cfg.TrustPolicy.LocalTrust == nil {
			cfg.TrustPolicy.LocalTrust = cfg.LocalTrust
		}
	} else if cfg.TrustPolicy.LocalTrust != nil {
		cfg.LocalTrust = cfg.TrustPolicy.LocalTrust
	} else if cfg.DataDir != "" {
		store, err := trust.OpenLocalTrustStore(filepath.Join(cfg.DataDir, "trusted-local.json"))
		if err != nil {
			log.Printf("plugin host open local trust store failed: %v", err)
			if cfg.OnDiagnostic != nil {
				cfg.OnDiagnostic("local_trust_open", "", err)
			}
		} else {
			cfg.LocalTrust = store
			cfg.TrustPolicy.LocalTrust = store
		}
	}
	if cfg.Launcher == nil {
		cfg.Launcher = DenySandboxLauncher{}
	}
	if cfg.DirectLauncher == nil {
		cfg.DirectLauncher = DenySandboxLauncher{}
	}
	if cfg.Clock == nil {
		cfg.Clock = uibatch.RealClock{}
	}
	if cfg.HostAPI.Major == 0 {
		cfg.HostAPI = pluginapi.HostAPIRange
	}
	if cfg.Target == "" {
		cfg.Target = CurrentPlatform()
	}
	if cfg.MaxRunning <= 0 {
		cfg.MaxRunning = defaultMaxRunningProcesses
	}
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = defaultHeartbeatInterval
	}
	if cfg.HeartbeatTimeout <= 0 {
		cfg.HeartbeatTimeout = defaultHeartbeatTimeout
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = defaultIdleTimeout
	}
	if cfg.ShutdownGrace <= 0 {
		cfg.ShutdownGrace = defaultShutdownGrace
	}
	if cfg.CancelGrace <= 0 {
		cfg.CancelGrace = defaultCancelGrace
	}
	if cfg.CircuitWindow <= 0 {
		cfg.CircuitWindow = defaultCircuitWindow
	}
	if cfg.CircuitOpenDuration <= 0 {
		cfg.CircuitOpenDuration = defaultCircuitOpenDuration
	}
	if cfg.CircuitThreshold <= 0 {
		cfg.CircuitThreshold = defaultCircuitThreshold
	}
	if cfg.CloseBudget <= 0 {
		cfg.CloseBudget = defaultCloseBudget
	}
	if cfg.UIBatch == nil {
		cfg.UIBatch = NewUIBatch(UIBatchConfig{Clock: cfg.Clock})
	}

	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	h := &Host{
		cfg:                cfg,
		verifier:           NewVerifier(),
		launcher:           cfg.Launcher,
		directLauncher:     cfg.DirectLauncher,
		clock:              cfg.Clock,
		uiBatch:            cfg.UIBatch,
		steward:            steward.New(),
		localTrust:         cfg.LocalTrust,
		lifeCtx:            lifeCtx,
		lifeCancel:         lifeCancel,
		capRouter:          cfg.CapabilityRouter,
		onToolsSync:        cfg.OnToolsSync,
		onHostAction:       cfg.OnHostAction,
		onUIHTMLPublish:    cfg.OnUIHTMLPublish,
		onServiceCall:      cfg.OnServiceCall,
		onProviderChanged:  cfg.OnProviderChanged,
		onStateSync:        cfg.OnStateSync,
		onInstanceStopped:  cfg.OnInstanceStopped,
		onCatalogChanged:   cfg.OnCatalogChanged,
		onDiagnostic:       cfg.OnDiagnostic,
		nodeBinaryResolver: cfg.NodeBinaryResolver,
		builtinSpecs:       make(map[string]*builtinSpecRecord),
		externals:          make(map[string]*externalPlugin),
		serviceConflicts:   make(map[string]string),
		allInsts:           make(map[*runningInstance]struct{}),
		pendingStarts:      make(map[uint64]*pendingStart),
	}
	h.capGate = capgate.NewGate(hostDynamicRouter{host: h}, cfg.CapabilityQuota)
	h.rebuildCatalogLocked()
	return h
}

// UIBatch 返回宿主关联的纯 Go 按帧 UI 合批器。
func (h *Host) UIBatch() *UIBatch { return h.uiBatch }

// SetDynamicNetFetchDomains 绑定宿主受控的按插件 ID 隔离动态 net.fetch 域名白名单查询，仅叠加于已声明 CapNetFetch 的插件清单之上。
func (h *Host) SetDynamicNetFetchDomains(lookup func(pluginID string) []string) {
	if h != nil && h.capGate != nil {
		h.capGate.SetDynamicNetFetchDomains(lookup)
	}
}

func (h *Host) reportDiagnostic(op, pluginID string, err error) {
	if err == nil || errors.Is(err, context.Canceled) {
		return
	}
	if pluginID != "" {
		log.Printf("plugin host %s [%s]: %v", op, pluginID, err)
	} else {
		log.Printf("plugin host %s: %v", op, err)
	}
	if h == nil {
		return
	}
	if cb := loadCallback(&h.cbMu, &h.onDiagnostic); cb != nil {
		cb(op, pluginID, err)
	}
}
