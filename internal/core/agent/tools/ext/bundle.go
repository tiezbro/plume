// Package ext 实现 Plume Phase 6 扩展工具总装、统一资源注册与 Agent 生命周期钩子桥接。
// 本包属于 L1 核心业务层：严格保持零 GUI 依赖、纯 Go 零 cgo，可无头运行全量单测与跨平台编译。
//
// bundle.go 定义 BundleConfig 与 Bundle，负责全部 Phase 6 核心 L1 引擎的统一初始化。
package ext

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"plume/internal/core/agent"
	"plume/internal/core/agent/runtime/diagnostics"
	"plume/internal/core/agent/runtime/hooks"
	"plume/internal/core/agent/runtime/lsp"
	"plume/internal/core/agent/runtime/mcp"
	"plume/internal/core/agent/runtime/websearch"
	"plume/internal/core/commands/memory"
	"plume/internal/core/commands/skills"
	"plume/internal/core/commands/symbols"
	"plume/internal/core/workspace/scratch"
	"plume/internal/infra/storage/vault"
)

const (
	// HookNameHooks 是将 Claude 兼容 9 事件钩子引擎桥接到 Agent 的钩子标识。
	HookNameHooks = "plume.hooks"
	// HookNameLSP 是在 write/edit 成功后追加 ≤2s LSP 错误诊断的钩子标识。
	HookNameLSP = "plume.lsp"
	// HookNameContext 是每轮聚合 Magpie 指令、技能目录、冻结记忆与 MCP 目录的钩子标识。
	HookNameContext = "plume.context"

	// PluginSkills 是技能工具所属的内置命名空间。
	PluginSkills = "plume.skills"
	// PluginWeb 是网页搜索与抓取工具所属的内置命名空间。
	PluginWeb = "plume.web"
	// PluginMCP 是 MCP 代理与直曝工具所属的内置命名空间。
	PluginMCP = "plume.mcp"
	// PluginMemory 是长期记忆工具所属的内置命名空间。
	PluginMemory = "plume.memory"
	// PluginLSP 是语言服务工具所属的内置命名空间。
	PluginLSP = "plume.lsp"
	// PluginSymbols 是正则符号索引工具所属的内置命名空间。
	PluginSymbols = "plume.symbols"
)

// BundleConfig 定义构造 Phase 6 统一扩展运行包所需的宿主依赖与可选测试覆盖项。
type BundleConfig struct {
	DataDir         string
	Vault           *vault.Vault
	Scratch         *scratch.Manager
	Diagnostics     diagnostics.Observer
	TrashFunc       skills.TrashFunc
	ElicitHandler   mcp.ElicitHandler
	DocumentOpener  mcp.DocumentPreviewOpener
	Summarizer      memory.Summarizer
	SessionSource   memory.SessionSource
	OnMemoryUpdated func(memory.UpdateNotice)

	// 可选环境与权限依赖。
	ClaudeHome  string
	HomeDir     string
	MagpieRoot  string
	PluginsFn   func() []skills.PluginBundle
	AlwaysAllow *agent.AlwaysAllowStore

	// 网页搜索与抓取可选配置。
	WebSearchClient      *http.Client
	WebSearchEndpoints   map[string]string
	WebSearchProviders   []websearch.SearchProvider
	WebSearchTimeout     time.Duration
	WebSearchMaxResults  int
	WebFetchClient       *http.Client
	WebFetchBlockPrivate bool

	// MCP 运行时可选配置。
	MCPTransportFactory mcp.TransportFactory
	MCPReconnect        mcp.ReconnectPolicy
	MCPDeferTokens      int
	MCPClock            mcp.Clock
	MCPEnvProvider      func() []string
	MCPOnToolsChanged   func([]mcp.ToolEntry)
	MCPWarn             func(string)

	// 钩子引擎可选配置。
	HooksExecutor             hooks.CommandExecutor
	HooksQuitTimeout          time.Duration
	HooksMaxStopContinuations int
	HooksClock                func() time.Time
	HooksOnTrace              hooks.TraceCallback

	// LSP、记忆与符号索引可选配置。
	LSPOptions                lsp.Options
	MemoryClock               memory.Clock
	IdleSummarizeInterval     time.Duration
	DisableIdleSummarizerLoop bool
	SymbolsOptions            symbols.IndexerOptions

	// OnError 接收后台异步或关闭阶段的清理错误，避免静默吞错。
	OnError func(error)
}

// Bundle 聚合 Phase 6 全部 L1 引擎实例，并统一协调会话生命周期与退出回收。
type Bundle struct {
	DataDir     string
	MagpieRoot  string
	Vault       *vault.Vault
	Scratch     *scratch.Manager
	Diagnostics diagnostics.Observer
	AlwaysAllow *agent.AlwaysAllowStore

	// IsSessionIsolated 由宿主注入，标识指定会话是否启用上下文隔离（跳过默认记忆、隐式技能与全局指令）。
	IsSessionIsolated func(sessionID string) bool

	Skills         *skills.SkillManager
	Commands       *skills.CommandManager
	SkillTools     *skills.SkillToolEngine
	Memory         *memory.Store
	IdleSummarizer *memory.IdleAutoSummarizer
	Symbols        *symbols.Indexer
	WebSearchStore *websearch.SettingsStore
	SearchEngine   *websearch.SearchEngine
	Fetcher        *websearch.Fetcher
	MCP            *mcp.Manager
	HooksStore     *hooks.Store
	Hooks          *hooks.Engine
	LSP            *lsp.Manager

	hooksBridge *HooksBridge
	quitTimeout time.Duration
	onError     func(error)

	idleCancel context.CancelFunc
	idleDone   chan struct{}

	mu           sync.RWMutex
	sessionCWD   map[string]string // sessionID -> canonical workspace CWD
	cwdSession   map[string]string // canonical workspace CWD -> latest sessionID
	defaultCWD   string
	closed       bool
	closeOnce    sync.Once
	closeErr     error
	renameMu     sync.Mutex
	registeredMu sync.Mutex
}

// NewBundle 按配置统一初始化 Phase 6 全部 L1 引擎；如持久化配置构造失败则显式返回错误。
func NewBundle(cfg BundleConfig) (*Bundle, error) {
	dataDir := strings.TrimSpace(cfg.DataDir)
	if dataDir != "" {
		dataDir = filepath.Clean(dataDir)
	}
	v := cfg.Vault
	if v == nil && dataDir != "" {
		v = vault.New(dataDir)
	}
	sc := cfg.Scratch
	if sc == nil && dataDir != "" {
		sc = scratch.NewManager(dataDir)
	}

	magpieRoot := strings.TrimSpace(cfg.MagpieRoot)
	if magpieRoot == "" && dataDir != "" {
		magpieRoot = filepath.Join(dataDir, "magpie")
	}
	magpieSkillDir := ""
	if magpieRoot != "" {
		magpieSkillDir = filepath.Join(magpieRoot, "skills")
	}

	skillMgr := skills.NewSkillManager(dataDir)
	skillMgr.ClaudeHome = cfg.ClaudeHome
	skillMgr.HomeDir = cfg.HomeDir
	skillMgr.MagpieSkillDir = magpieSkillDir
	skillMgr.PluginsFn = cfg.PluginsFn
	skillMgr.Trash = cfg.TrashFunc

	cmdMgr := &skills.CommandManager{
		AppDataDir: dataDir,
		ClaudeHome: cfg.ClaudeHome,
		Trash:      cfg.TrashFunc,
	}
	skillTools := skills.NewSkillToolEngine()

	memStore := memory.NewStore(dataDir, cfg.MemoryClock)
	idleSummarizer := memory.NewIdleAutoSummarizer(memory.AutoSummarizerOptions{
		Store:      memStore,
		Sessions:   cfg.SessionSource,
		Summarizer: cfg.Summarizer,
		Clock:      cfg.MemoryClock,
		OnUpdated:  cfg.OnMemoryUpdated,
	})

	symIndexer := symbols.NewIndexer(cfg.SymbolsOptions)

	var wsStore *websearch.SettingsStore
	if dataDir != "" && v != nil {
		var err error
		wsStore, err = websearch.NewSettingsStore(websearch.DefaultSettingsPath(dataDir), v)
		if err != nil {
			return nil, fmt.Errorf("ext: init websearch store: %w", err)
		}
	}
	searchEngine := websearch.NewSearchEngine(websearch.SearchEngineConfig{
		Store:             wsStore,
		Client:            cfg.WebSearchClient,
		EndpointOverrides: cfg.WebSearchEndpoints,
		MaxResults:        cfg.WebSearchMaxResults,
		Timeout:           cfg.WebSearchTimeout,
		CustomProviders:   cfg.WebSearchProviders,
	})
	fetcher := websearch.NewFetcher(websearch.FetcherConfig{
		Client:               cfg.WebFetchClient,
		Scratch:              sc,
		BlockPrivateNetworks: cfg.WebFetchBlockPrivate,
	})

	mcpMgr := mcp.NewManager(mcp.ManagerOptions{
		DataDir:          dataDir,
		Vault:            v,
		Scratch:          sc,
		Reconnect:        cfg.MCPReconnect,
		DeferTokens:      cfg.MCPDeferTokens,
		EnvProvider:      cfg.MCPEnvProvider,
		TransportFactory: cfg.MCPTransportFactory,
		ElicitHandler:    cfg.ElicitHandler,
		DocumentOpener:   cfg.DocumentOpener,
		OnToolsChanged:   cfg.MCPOnToolsChanged,
		Warn:             cfg.MCPWarn,
		Clock:            cfg.MCPClock,
	})

	hooksStore := hooks.NewStore(dataDir)
	quitTimeout := cfg.HooksQuitTimeout
	if quitTimeout <= 0 || quitTimeout > hooks.SessionEndQuitTimeout {
		quitTimeout = hooks.SessionEndQuitTimeout
	}
	hooksEngine := hooks.NewEngine(hooks.EngineConfig{
		Store:                hooksStore,
		Executor:             cfg.HooksExecutor,
		Observer:             cfg.Diagnostics,
		OnTrace:              cfg.HooksOnTrace,
		MaxStopContinuations: cfg.HooksMaxStopContinuations,
		QuitTimeout:          quitTimeout,
		Clock:                cfg.HooksClock,
	})

	lspOpts := cfg.LSPOptions
	if lspOpts.OnError == nil && cfg.OnError != nil {
		lspOpts.OnError = cfg.OnError
	}
	lspMgr := lsp.NewManager(lspOpts)

	b := &Bundle{
		DataDir:        dataDir,
		MagpieRoot:     magpieRoot,
		Vault:          v,
		Scratch:        sc,
		Diagnostics:    cfg.Diagnostics,
		AlwaysAllow:    cfg.AlwaysAllow,
		Skills:         skillMgr,
		Commands:       cmdMgr,
		SkillTools:     skillTools,
		Memory:         memStore,
		IdleSummarizer: idleSummarizer,
		Symbols:        symIndexer,
		WebSearchStore: wsStore,
		SearchEngine:   searchEngine,
		Fetcher:        fetcher,
		MCP:            mcpMgr,
		HooksStore:     hooksStore,
		Hooks:          hooksEngine,
		LSP:            lspMgr,
		quitTimeout:    quitTimeout,
		onError:        cfg.OnError,
		sessionCWD:     make(map[string]string),
		cwdSession:     make(map[string]string),
	}
	b.hooksBridge = NewHooksBridge(b)

	// 仅在配置了会话源与总结器且未禁用循环时启动受控空闲总结后台协程，Close 时保证完全回收。
	if cfg.Summarizer != nil && cfg.SessionSource != nil && !cfg.DisableIdleSummarizerLoop {
		idleCtx, idleCancel := context.WithCancel(context.Background())
		idleDone := make(chan struct{})
		b.idleCancel = idleCancel
		b.idleDone = idleDone
		interval := cfg.IdleSummarizeInterval
		go func() {
			defer close(idleDone)
			idleSummarizer.RunLoop(idleCtx, interval)
		}()
	}

	return b, nil
}
