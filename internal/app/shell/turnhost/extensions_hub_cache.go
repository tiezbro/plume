// extensions_hub_cache.go 提供扩展中心 2s TTL/世代号快照缓存、MCP 用户级 Vault 加密读写与项目级明文机密拦截。
package turnhost

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"plume/internal/app/shell/turnhost/marketops"
	"plume/internal/app/state"
	stateext "plume/internal/app/state/extensions"
	"plume/internal/core/agent/runtime/mcp"
	"plume/internal/core/agent/runtime/mcp/store"
	toolsext "plume/internal/core/agent/tools/ext"
	coremarket "plume/internal/core/commands/market"
	"plume/internal/core/commands/skills"
)

const extensionsHubCacheTTL = 2 * time.Second

type extensionsHubSnapshot struct {
	cwd           string
	cacheGen      uint64
	fetchedAt     time.Time
	valid         bool
	skillRes      skills.SkillLoadResult
	userCfg       store.ConfigFile
	projSrvs      []store.ServerConfig
	extSrvs       []store.ServerConfig
	plugins       []stateext.PluginReserveEntry
	pluginSources []coremarket.ResolvedPluginSource
	pluginMeta    map[string]stateext.InstalledPluginMeta
	connectors    []stateext.ConnectorItem
	magpieSum     stateext.MagpieSummary
}

func cachedHubSnapshot(th *Host) *extensionsHubSnapshot {
	if th != nil && th.extHubCache != nil {
		return th.extHubCache
	}
	return &extensionsHubSnapshot{}
}

// InvalidateExtensionsHubCache 递增扩展中心快照缓存世代号以立即失效缓存，下次渲染重新加载技能与 MCP 状态。
func InvalidateExtensionsHubCache(s *state.App) {
	if s == nil {
		return
	}
	// 因为全仓各处失效调用方仅持有 *state.App，所以通过递增 ExtHubCacheGen 驱动 turnhost.Host.extHubCache 失效。
	s.AgentRuntime.ExtHubCacheGen++
	marketops.ClearIconNegativeCache(s, true)
	syncExtensionsHub(s)
}

func loadExtensionsHubSnapshot(s *state.App, th *Host, cwd string) *extensionsHubSnapshot {
	if s == nil {
		return &extensionsHubSnapshot{}
	}
	cleanCWD := strings.TrimSpace(cwd)
	now := time.Now()
	wantGen := s.AgentRuntime.ExtHubCacheGen
	if th != nil && th.extHubCache != nil {
		cache := th.extHubCache
		if cache.valid && cache.cacheGen == wantGen && cache.cwd == cleanCWD && now.Sub(cache.fetchedAt) < extensionsHubCacheTTL {
			return cache
		}
	}

	var b *toolsext.Bundle
	if s.RT != nil && s.RT.Ext != nil {
		b = s.RT.Ext.ExtBundle
	}
	skillRes := loadSkillsForWorkspace(b, cleanCWD)
	userCfg, projSrvs, extSrvs := loadMCPConfigs(s)
	plugins := stateext.PluginEntriesFromConfig(userCfg)
	connectors := buildConnectorItems(s, b, userCfg, projSrvs, extSrvs)

	magpieRoot := filepath.Join(s.DataDir, "magpie")
	if b != nil && strings.TrimSpace(b.MagpieRoot) != "" {
		magpieRoot = b.MagpieRoot
	}
	magpieSkillCount := 0
	for _, sk := range skillRes.Skills {
		if sk.Scope == skills.SkillScopeMagpie && !sk.Builtin {
			magpieSkillCount++
		}
	}
	magpieServers := 0
	for _, server := range extSrvs {
		if server.ManagedBy == mcp.ManagedByExternal {
			magpieServers++
		}
	}
	magpieSum := stateext.MagpieSummary{
		Connected:      s.Gateway.Connected || magpieServers > 0,
		RootDir:        magpieRoot,
		SkillCount:     magpieSkillCount,
		MCPServerCount: magpieServers,
	}
	if b != nil {
		if gi, err := skills.LoadMagpieGlobalInstruction(magpieRoot, false); err == nil && gi != nil && strings.TrimSpace(gi.Content) != "" {
			magpieSum.GlobalInstructionPresent = true
			magpieSum.GlobalInstructionPath = gi.Path
			magpieSum.GlobalInstructionTrunc = gi.Truncated
		}
	}

	pluginSources := coremarket.ResolvePluginSources(s.DataDir, os.Getenv("PLUME_PLUGIN_PATHS"), nil, coremarket.DefaultHostSDKVersion)
	snap := &extensionsHubSnapshot{
		cwd:           cleanCWD,
		cacheGen:      wantGen,
		fetchedAt:     now,
		valid:         true,
		skillRes:      skillRes,
		userCfg:       userCfg,
		projSrvs:      projSrvs,
		extSrvs:       extSrvs,
		plugins:       plugins,
		pluginSources: pluginSources,
		pluginMeta:    collectInstalledPluginMeta(s, th, pluginSources),
		connectors:    connectors,
		magpieSum:     magpieSum,
	}
	if th != nil {
		th.extHubCache = snap
	}
	marketops.LoadLocalBundleIconsAsync(s, skillRes, snap.pluginSources, func() { syncExtensionsHub(s) })
	return snap
}

func readUserMCPConfig(s *state.App, path string) (store.ConfigFile, error) {
	cfg, err := store.ReadConfigFile(path)
	if err != nil {
		return store.ConfigFile{}, err
	}
	if s == nil || s.RT.Ext.ExtBundle == nil || s.RT.Ext.ExtBundle.Vault == nil {
		return cfg, nil
	}
	v := s.RT.Ext.ExtBundle.Vault
	openedSrvs, err := store.OpenServers(cfg.Servers, v)
	if err != nil {
		return store.ConfigFile{}, err
	}
	openedPlugins, err := store.OpenPluginStates(cfg.Plugins, v)
	if err != nil {
		return store.ConfigFile{}, err
	}
	cfg.Servers = openedSrvs
	cfg.Plugins = openedPlugins
	return cfg, nil
}

func writeUserMCPConfig(s *state.App, path string, cfg store.ConfigFile) error {
	if s != nil && s.RT.Ext.ExtBundle != nil && s.RT.Ext.ExtBundle.Vault != nil {
		v := s.RT.Ext.ExtBundle.Vault
		sealedSrvs, err := store.SealServers(cfg.Servers, v)
		if err != nil {
			return err
		}
		sealedPlugins, err := store.SealPluginStates(cfg.Plugins, v)
		if err != nil {
			return err
		}
		cfg.Servers = sealedSrvs
		cfg.Plugins = sealedPlugins
	}
	return store.WriteConfigFile(path, cfg)
}

// sanitizeServerConfigForUI 返回供前端展示与编辑的安全配置副本，剥离 Env/Headers 中疑似机密的非占位符明文值。
func sanitizeServerConfigForUI(srv store.ServerConfig) store.ServerConfig {
	cp := srv.Clone()
	if len(cp.Env) > 0 {
		for k, v := range cp.Env {
			if store.LooksSecret(k) && strings.TrimSpace(v) != "" && !store.IsPlaceholder(v) {
				cp.Env[k] = ""
			}
		}
	}
	if len(cp.Headers) > 0 {
		for k, v := range cp.Headers {
			if store.LooksSecret(k) && strings.TrimSpace(v) != "" && !isSafePlaceholderHeader(v) {
				cp.Headers[k] = ""
			}
		}
	}
	return cp
}

// validateProjectServerNoPlaintextSecrets 禁止将明文机密写入项目仓库级 .mcp.json，要求使用 ${VAR} 占位符或用户级加密连接器。
func validateProjectServerNoPlaintextSecrets(srv store.ServerConfig) error {
	for k, v := range srv.Env {
		if store.LooksSecret(k) && strings.TrimSpace(v) != "" && !store.IsPlaceholder(v) {
			return fmt.Errorf("项目级 .mcp.json 禁止保存明文机密字段 %q，请改用 ${VAR} 占位符或保存为用户级加密连接器", k)
		}
	}
	for k, v := range srv.Headers {
		if store.LooksSecret(k) && strings.TrimSpace(v) != "" && !isSafePlaceholderHeader(v) {
			return fmt.Errorf("项目级 .mcp.json 禁止保存明文机密请求头 %q，请改用 ${VAR} 占位符或保存为用户级加密连接器", k)
		}
	}
	for i := 0; i < len(srv.Args); i++ {
		arg := strings.TrimSpace(srv.Args[i])
		if !strings.HasPrefix(arg, "-") {
			continue
		}
		trimmed := strings.TrimLeft(arg, "-")
		if idx := strings.IndexByte(trimmed, '='); idx > 0 {
			flagName, val := trimmed[:idx], strings.TrimSpace(trimmed[idx+1:])
			if store.LooksSecret(flagName) && val != "" && !store.IsPlaceholder(val) {
				return fmt.Errorf("项目级 .mcp.json 禁止在命令参数 %q 中保存明文机密，请改用 ${VAR} 占位符或保存为用户级加密连接器", arg[:strings.IndexByte(arg, '=')])
			}
		} else if store.LooksSecret(trimmed) && i+1 < len(srv.Args) {
			nextVal := strings.TrimSpace(srv.Args[i+1])
			if nextVal != "" && !strings.HasPrefix(nextVal, "-") && !store.IsPlaceholder(nextVal) {
				return fmt.Errorf("项目级 .mcp.json 禁止在命令参数 %q 中保存明文机密，请改用 ${VAR} 占位符或保存为用户级加密连接器", arg)
			}
		}
	}
	return nil
}

func isSafePlaceholderHeader(val string) bool {
	trimmed := strings.TrimSpace(val)
	if store.IsPlaceholder(trimmed) {
		return true
	}
	parts := strings.Fields(trimmed)
	if len(parts) == 2 {
		scheme := strings.ToLower(parts[0])
		if (scheme == "bearer" || scheme == "basic" || scheme == "token") && store.IsPlaceholder(parts[1]) {
			return true
		}
	}
	return false
}

func cancelMCPOAuthLogin(s *state.App, serverID string, notify func()) error {
	if s != nil {
		s.AgentRuntime.ExtensionsHub.CancelOAuth(serverID)
	}
	if notify != nil {
		notify()
	}
	return nil
}

func triggerMCPOAuthLogin(s *state.App, b *toolsext.Bundle, serverID string, notify func()) error {
	if b == nil || b.MCP == nil {
		return errors.New("MCP 运行时未初始化")
	}
	if s.AgentRuntime.ExtensionsHub.IsOAuthInFlight(serverID) {
		return nil
	}
	srv, ok := findMCPServerConfig(s, serverID)
	if !ok {
		return fmt.Errorf("未找到 MCP 服务器：%s", serverID)
	}
	parentCtx := context.Background()
	if s.RT != nil && s.RT.LifeCtx != nil {
		parentCtx = s.RT.LifeCtx
	}
	ctx, cancel := context.WithTimeout(parentCtx, 5*time.Minute)
	gen := s.AgentRuntime.ExtensionsHub.BeginOAuth(serverID, cancel)
	notify()
	run := func() {
		defer cancel()
		_, err := b.MCP.LoginDefault(ctx, srv, mygo.Shell.OpenExternal)
		postUI(s, func() {
			// 仅当未启动新一代登录流时才清理在途状态与提示，避免取消后立即重连被旧协程误清状态。
			if !s.AgentRuntime.ExtensionsHub.FinishOAuth(serverID, gen) {
				return
			}
			InvalidateExtensionsHubCache(s)
			if err != nil {
				if !errors.Is(err, context.Canceled) {
					s.AgentRuntime.ExtensionsHub.ActionError = err.Error()
				}
			} else {
				s.AgentRuntime.ExtensionsHub.ActionError = ""
				s.AgentRuntime.ExtensionsHub.ActionNotice = "已完成 OAuth 授权并重新连接：" + srv.Name
			}
			syncExtensionsHub(s)
		})
	}
	if s.RT != nil {
		s.RT.Spawn(run)
	} else {
		go run()
	}
	return nil
}

func triggerMCPOAuthLogout(s *state.App, b *toolsext.Bundle, serverID string, notify func()) error {
	if b == nil || b.MCP == nil {
		return errors.New("MCP 运行时未初始化")
	}
	if s.AgentRuntime.ExtensionsHub.IsOAuthInFlight(serverID) {
		return nil
	}
	srv, ok := findMCPServerConfig(s, serverID)
	if !ok {
		return fmt.Errorf("未找到 MCP 服务器：%s", serverID)
	}
	s.AgentRuntime.ExtensionsHub.SetOAuthInFlight(serverID, true)
	notify()
	parentCtx := s.RT.LifeCtx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	runLogout := func() {
		ctx, cancel := context.WithTimeout(parentCtx, 15*time.Second)
		defer cancel()
		err := b.MCP.Logout(ctx, srv)
		postUI(s, func() {
			s.AgentRuntime.ExtensionsHub.SetOAuthInFlight(serverID, false)
			InvalidateExtensionsHubCache(s)
			if err != nil {
				s.AgentRuntime.ExtensionsHub.ActionError = err.Error()
			} else {
				s.AgentRuntime.ExtensionsHub.ActionError = ""
				s.AgentRuntime.ExtensionsHub.ActionNotice = "已退出 OAuth 授权：" + srv.Name
			}
			syncExtensionsHub(s)
		})
	}
	if s.RT != nil {
		s.RT.Spawn(runLogout)
	} else {
		go runLogout()
	}
	return nil
}

func savePluginMCPVars(s *state.App, serverID string, vars []mcp.VarDraft) error {
	userPath := userMCPConfigPath(s)
	if userPath == "" {
		return errors.New("数据目录不可用，无法保存插件连接器变量")
	}
	cfg, err := readUserMCPConfig(s, userPath)
	if err != nil {
		return err
	}
	if cfg.Plugins == nil {
		cfg.Plugins = map[string]store.PluginServerState{}
	}
	ps := cfg.Plugins[serverID]
	if ps.Env == nil {
		ps.Env = map[string]string{}
	}
	for _, vd := range vars {
		name := strings.TrimSpace(vd.Name)
		if name == "" || vd.Value == nil {
			continue
		}
		if strings.TrimSpace(*vd.Value) == "" {
			delete(ps.Env, name)
		} else {
			ps.Env[name] = *vd.Value
		}
	}
	cfg.Plugins[serverID] = ps
	if err := writeUserMCPConfig(s, userPath, cfg); err != nil {
		return err
	}
	SyncMCPServersForApp(s, true)
	return nil
}

func reconnectMCPServer(s *state.App, b *toolsext.Bundle, serverID string, notify func()) error {
	rt := s.RT
	parentCtx := rt.LifeCtx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	run := func(async bool) {
		ctx, cancel := context.WithTimeout(parentCtx, 20*time.Second)
		defer cancel()
		err := b.MCP.Reconnect(ctx, serverID)
		finish := func() {
			InvalidateExtensionsHubCache(s)
			if err != nil {
				s.AgentRuntime.ExtensionsHub.ActionError = err.Error()
			} else {
				s.AgentRuntime.ExtensionsHub.ActionError = ""
			}
			syncExtensionsHub(s)
		}
		if async {
			rt.Dispatch(finish)
			return
		}
		finish()
	}
	if !rt.HasDispatch() {
		run(false)
	} else {
		rt.Spawn(func() { run(true) })
	}
	notify()
	return nil
}
