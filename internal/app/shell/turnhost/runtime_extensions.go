// runtime_extensions.go 统一初始化、生命周期接线与回收扩展总成（技能、命令、网页搜索、MCP、钩子、记忆、LSP、符号索引）。
package turnhost

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	deskwin "plume/internal/app/desktop/windows"
	"plume/internal/app/shell/turnhost/marketops"
	sidebarext "plume/internal/app/sidebar/extensions"
	"plume/internal/app/state"
	stateext "plume/internal/app/state/extensions"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/agent/runtime/hooks"
	"plume/internal/core/agent/runtime/mcp"
	toolsext "plume/internal/core/agent/tools/ext"
	coremarket "plume/internal/core/commands/market"
	"plume/internal/core/commands/memory"
	"plume/internal/core/commands/skills"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/storage/atomicfile"
)

func postUI(s *state.App, fn func()) {
	if s == nil || s.RT == nil || fn == nil {
		return
	}
	s.RT.Dispatch(fn)
}

func applyMemoryUpdateNotice(s *state.App, n memory.UpdateNotice) {
	if s == nil || s.RT == nil || !s.RT.HasDispatch() || strings.TrimSpace(n.SummaryPath) == "" {
		return
	}
	sid := strings.TrimSpace(n.LatestSessionID)
	if sid == "" {
		return
	}
	hint := stateext.MemoryUpdateHint{
		SummaryPath:     n.SummaryPath,
		FileName:        filepath.Base(n.SummaryPath),
		SummarizedCount: n.SummarizedCount,
		WrittenAt:       n.WrittenAt.UnixMilli(),
	}
	s.RT.Dispatch(func() {
		s.AgentRuntime.MemoryPreview.SetSessionHint(sid, hint)
		notifyDomains(s, kit.DomainChat, kit.DomainPlugins)
		deskwin.NotifyPopoutWindows(s)
	})
}

// InitExtensionsRuntime 初始化扩展总成 Bundle，注册全部扩展工具、Agent 钩子、动态过滤、skill:// 与 mcp:// 资源及会话生命周期。
func InitExtensionsRuntime(s *state.App, h *Host, reg *agent.Registry) {
	if s == nil {
		return
	}
	mktStore := coremarket.NewStore(s.DataDir)
	mktClient := coremarket.NewClient(coremarket.ClientOptions{})
	s.RT.Ext.MarketStore = mktStore
	s.RT.Ext.MarketClient = mktClient
	s.AgentRuntime.ExtensionsHub.Market.Catalog.Installed = mktStore.ListInstalled()

	host := h.orEmpty()
	cfg := toolsext.BundleConfig{
		DataDir:              s.DataDir,
		Scratch:              s.RT.Data.ScratchMgr,
		Diagnostics:          s.RT.Data.Diagnostics,
		TrashFunc:            mygo.Shell.TrashItem,
		PluginsFn:            mktStore.SkillPluginBundles,
		AlwaysAllow:          s.RT.Data.AlwaysAllow,
		WebFetchBlockPrivate: true,
		SessionSource:        newStoreSessionSource(s.RT),
		Summarizer:           newAppMemorySummarizer(s, host),
		ElicitHandler: func(ctx context.Context, req mcp.ElicitContext) (mcp.ElicitAnswer, error) {
			return handleMCPElicitation(s, ctx, req)
		},
		DocumentOpener: mcp.DocumentPreviewFunc(func(ctx context.Context, req mcp.DocumentPreviewRequest) error {
			return handleMCPDocumentPreview(s, host, ctx, req)
		}),
		OnMemoryUpdated: func(n memory.UpdateNotice) {
			applyMemoryUpdateNotice(s, n)
		},
		MCPOnToolsChanged: func(_ []mcp.ToolEntry) {
			if reg != nil && s.RT.Ext.ExtBundle != nil {
				toolsext.SyncMCPToolsToRegistry(reg, s.RT.Ext.ExtBundle)
			}
			refresh := func() {
				InvalidateExtensionsHubCache(s)
				if host.InvalidateAutocompleteCaches != nil {
					host.InvalidateAutocompleteCaches()
				}
			}
			s.RT.Dispatch(refresh)
		},
		OnError: func(err error) {
			if err != nil {
				log.Printf("plume: ext runtime warning: %v", err)
			}
		},
	}

	bundle, err := toolsext.NewBundle(cfg)
	if err != nil {
		log.Printf("plume: init phase 6 ext bundle failed: %v", err)
		return
	}
	if st := s.RT.Data.Store; st != nil {
		bundle.IsSessionIsolated = func(sessionID string) bool {
			sum, gErr := st.Get(context.Background(), sessionID)
			return gErr == nil && sum.IsolatedContext
		}
	}
	s.RT.Ext.ExtBundle = bundle

	if reg != nil {
		toolsext.RegisterTools(reg, bundle)
		toolsext.RegisterHooks(reg, bundle)
	}
	if s.RT.Agent != nil {
		if router := s.RT.Agent.ResourceRouter(); router != nil {
			// 传 nil 让 RegisterResources 回落并发安全的 bundle.SessionCWD，避免后台 Turn 无锁遍历主线程 a.Sessions/a.Projects。
			if err := toolsext.RegisterResources(router, bundle, s.CurrentSessionCWD(), nil); err != nil {
				log.Printf("plume: register phase 6 resources failed: %v", err)
			}
		}
		registerSessionResourceProvider(s)
		toolsext.BindAgentLifecycle(s.RT.Agent, bundle)
	}
	if s.RT.Data.Store != nil {
		s.RT.OnClose(s.RT.Data.Store.OnDeleted(func(sessionID string) {
			bundle.OnSessionDeleted(sessionID)
		}))
	}
	cwd := s.CurrentSessionCWD()
	if cwd != "" && s.CurrentID != "" {
		bundle.OnSessionWorkspaceChanged(s.CurrentID, cwd)
	}
	RefreshPendingHooksForWorkspace(s, cwd)
	SyncMCPServersForApp(s, false)
}

// WrapExtensionsApprover 将 PermissionRequest 钩子与不可绕过安全护栏无侵入挂载到单轮宿主审批器外层，
// 仅依赖并发安全 *state.Runtime 与主线程预拍的值快照（Scope/effPerm/effectiveReadOnly），零 *state.App 越界访问。
func WrapExtensionsApprover(
	rt *state.Runtime,
	sessionID string,
	scope state.WorkspaceScope,
	effPerm agent.PermissionMode,
	effectiveReadOnly bool,
	base agent.Approver,
) agent.Approver {
	if rt == nil || rt.Ext == nil || rt.Ext.ExtBundle == nil {
		return base
	}
	hb := rt.Ext.ExtBundle.HooksBridge()
	if hb == nil {
		return base
	}
	if strings.TrimSpace(scope.DataDir) == "" {
		scope.DataDir = rt.Data.DataDir
	}
	tc := &agent.ToolContext{
		SessionID:         sessionID,
		Scope:             scope,
		Permission:        agent.NormalizePermissionMode(effPerm),
		EffectiveReadOnly: effectiveReadOnly,
	}
	return hb.WrapApprover(tc, nil, base)
}

// onSessionArchivedExtensions 在会话归档时受 s.RT.LifeCtx 管理异步触发 SessionEnd(archived) 钩子并释放会话级 MCP 与 LSP 附着状态，
// 避免慢外部钩子或慢子进程关闭阻塞 UI 主线程。
func onSessionArchivedExtensions(s *state.App, sessionID, cwd string) {
	if s == nil || s.RT.Ext.ExtBundle == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	b := s.RT.Ext.ExtBundle
	if cwd == "" {
		cwd = b.SessionCWD(sessionID)
	}
	parent := s.RT.LifeCtx
	if parent == nil {
		parent = context.Background()
	}
	if parent.Err() != nil {
		return
	}
	hb := b.HooksBridge()
	doneTurn := s.RT.TrackTurn()
	go func() {
		defer doneTurn()
		if hb != nil && parent.Err() == nil {
			ctx, cancel := context.WithTimeout(parent, 2*time.Second)
			if _, err := hb.DispatchSessionEnd(ctx, sessionID, cwd, hooks.SessionEndArchived); err != nil {
				log.Printf("plume: dispatch SessionEnd(archived) hook for %q failed: %v", sessionID, err)
			}
			cancel()
		}
		if parent.Err() != nil {
			return
		}
		if b.MCP != nil {
			b.MCP.CloseSession(sessionID)
		}
		if b.LSP != nil {
			b.LSP.DetachSession(sessionID)
		}
	}()
}

// OnWorkspaceOrSessionChanged 在会话切换或工作区变更时同步 LSP/Memory/SkillTools、刷新待审核项目钩子并异步增量同步项目 MCP。
func OnWorkspaceOrSessionChanged(s *state.App, sessionID, cwd string) {
	if s == nil || s.RT.Ext.ExtBundle == nil {
		return
	}
	if strings.TrimSpace(sessionID) != "" {
		s.RT.Ext.ExtBundle.OnSessionWorkspaceChanged(sessionID, cwd)
	}
	InvalidateExtensionsHubCache(s)
	RefreshPendingHooksForWorkspace(s, cwd)
	SyncMCPServersAsync(s, cwd, false)
}

// CloseExtensionsRuntime 在应用退出时触发 ≤2s SessionEnd(quit) 钩子并释放全部扩展子系统协程与子进程。
func CloseExtensionsRuntime(s *state.App) {
	if s == nil || s.RT.Ext.ExtBundle == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.RT.Ext.ExtBundle.Close(ctx); err != nil {
		log.Printf("plume: close phase 6 ext bundle: %v", err)
	}
}

// RefreshPendingHooksForWorkspace 按当前工作目录/工作树扫描待审核项目钩子并同步到输入框横幅状态。
func RefreshPendingHooksForWorkspace(s *state.App, cwd string) {
	if s == nil || s.RT.Ext.ExtBundle == nil || s.RT.Ext.ExtBundle.HooksStore == nil {
		return
	}
	dir := strings.TrimSpace(cwd)
	if dir == "" {
		s.AgentRuntime.PendingHooks.SyncWorkspace("", "", nil)
	} else {
		insp := s.RT.Ext.ExtBundle.HooksStore.InspectWorkspace(dir)
		s.AgentRuntime.PendingHooks.SyncInspection(insp)
	}
	sidebarext.SyncPendingHooksState(&s.AgentRuntime.PendingHooks)
	notifyDomains(s, kit.DomainComposer, kit.DomainOverlays)
}

func handleMCPElicitation(s *state.App, ctx context.Context, req mcp.ElicitContext) (mcp.ElicitAnswer, error) {
	if s == nil || !s.RT.HasDispatch() {
		return mcp.ElicitAnswer{Action: mcp.ElicitDecline}, nil
	}
	ansCh := make(chan mcp.ElicitAnswer, 1)
	var (
		tokVal   atomic.Uint64
		canceled atomic.Bool
	)
	s.RT.Dispatch(func() {
		if canceled.Load() || ctx.Err() != nil {
			return
		}
		tok := s.AgentRuntime.Elicitation.Enqueue(req, func(ans mcp.ElicitAnswer) error {
			select {
			case ansCh <- ans:
			default:
			}
			return nil
		})
		tokVal.Store(tok)
		sidebarext.SyncElicitationState(&s.AgentRuntime.Elicitation)
		notifyDomains(s, kit.DomainComposer)
	})
	select {
	case ans := <-ansCh:
		return ans, nil
	case <-ctx.Done():
		canceled.Store(true)
		s.RT.Dispatch(func() {
			if tok := tokVal.Load(); tok != 0 {
				s.AgentRuntime.Elicitation.CancelByToken(tok)
				sidebarext.SyncElicitationState(&s.AgentRuntime.Elicitation)
				notifyDomains(s, kit.DomainComposer)
			}
		})
		return mcp.ElicitAnswer{Action: mcp.ElicitCancel}, ctx.Err()
	}
}

func handleMCPDocumentPreview(s *state.App, host *Host, ctx context.Context, req mcp.DocumentPreviewRequest) error {
	if s == nil || host == nil || host.OpenMemoryDocumentPreview == nil || req.ReadBytes == nil {
		return nil
	}
	raw, err := req.ReadBytes(ctx)
	if err != nil {
		return err
	}
	var openErr error
	if !s.RT.CallUI(ctx, func() {
		openErr = host.OpenMemoryDocumentPreview(req.SessionID, req.Document.ID, req.Document.Name, raw)
	}) {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
	return openErr
}

func readSkillFileSafe(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func saveSkillFileSafe(path, content string) error {
	return atomicfile.WritePrivate(path, []byte(content))
}

func loadSkillsForWorkspace(b *toolsext.Bundle, cwd string) skills.SkillLoadResult {
	if b == nil || b.Skills == nil {
		return skills.SkillLoadResult{}
	}
	res, err := b.Skills.List(cwd)
	if err != nil {
		log.Printf("plume: list skills for %q: %v", cwd, err)
		return skills.SkillLoadResult{}
	}
	return res
}

func marketOpsDeps(s *state.App, th *Host) marketops.Deps {
	host := th.orEmpty()
	return marketops.Deps{
		InvalidateCache:              InvalidateExtensionsHubCache,
		InvalidateAutocompleteCaches: host.InvalidateAutocompleteCaches,
		OpenSession:                  host.OpenSession,
		UpsertMCPServers:             upsertMarketMCPServers,
		DeleteMCPServer: func(app *state.App, sid string) error {
			return deleteMCPServerByID(app, app.RT.Ext.ExtBundle, sid)
		},
		RefreshPlugins:      host.RefreshPlugins,
		InspectLocalDir:     host.InspectLocalDir,
		OnPluginUninstalled: host.OnPluginUninstalled,
		SyncHubState:        func() { syncExtensionsHub(s) },
	}
}

// SyncMarketAutoUpdateResult 在主线程同步后台/手动批量市场更新结果（包含连接器 MCP 配置同步与缓存失效）。
func SyncMarketAutoUpdateResult(s *state.App, h *Host, sum coremarket.UpdateAllSummary) {
	marketops.SyncAutoUpdateResult(s, marketOpsDeps(s, h), sum)
}

func registerSessionResourceProvider(s *state.App) {
	if s == nil || s.RT.Agent == nil || s.RT.Data.Store == nil {
		return
	}
	store := s.RT.Data.Store
	listFn := func(ctx context.Context) ([]toolsext.SessionResourceSummary, error) {
		list, err := store.List(ctx)
		if err != nil {
			return nil, err
		}
		out := make([]toolsext.SessionResourceSummary, 0, len(list))
		for _, item := range list {
			if item.SessionKind() != session.SessionKindTop {
				continue
			}
			out = append(out, toolsext.SessionResourceSummary{
				ID: item.ID, Title: item.Title, ParentID: item.ParentID(),
				Archived: item.Archived, UpdatedAt: item.UpdatedAt,
			})
		}
		return out, nil
	}
	loadFn := func(ctx context.Context, sessionID string) ([]llm.Message, error) {
		return store.Messages(ctx, sessionID)
	}
	if err := toolsext.RegisterSessionResources(s.RT.Agent, listFn, loadFn); err != nil {
		log.Printf("plume: register session:// resource failed: %v", err)
	}
}

func readSafePluginFile(dir, name string, limit int64) ([]byte, bool) {
	full := filepath.Join(dir, name)
	info, err := os.Lstat(full)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, false
	}
	f, err := os.Open(full)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return nil, false
	}
	return raw, true
}
