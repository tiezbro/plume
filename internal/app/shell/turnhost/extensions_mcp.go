// extensions_mcp.go 负责 MCP 用户/项目/Magpie 配置加载、无损持久化（保留 plugins 段）、视图模型构建与 OAuth/重连操作。
package turnhost

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"sort"
	"strings"

	"plume/internal/app/state"
	stateext "plume/internal/app/state/extensions"
	"plume/internal/core/agent"
	"plume/internal/core/agent/runtime/mcp"
	"plume/internal/core/agent/runtime/mcp/store"
	toolsext "plume/internal/core/agent/tools/ext"
)

func mcpConfigPath(dataDir string) string {
	if strings.TrimSpace(dataDir) == "" {
		return ""
	}
	return filepath.Join(dataDir, "mcp", "servers.json")
}

func userMCPConfigPath(s *state.App) string {
	if s == nil {
		return ""
	}
	return mcpConfigPath(s.DataDir)
}

func readUserMCPConfigForRuntime(rt *state.Runtime, path string) (store.ConfigFile, error) {
	cfg, err := store.ReadConfigFile(path)
	if err != nil {
		return store.ConfigFile{}, err
	}
	if rt == nil || rt.Ext == nil || rt.Ext.ExtBundle == nil || rt.Ext.ExtBundle.Vault == nil {
		return cfg, nil
	}
	v := rt.Ext.ExtBundle.Vault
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

// loadMCPConfigsFromRuntime 在无 *state.App 依赖的并发安全上下文中加载用户级、项目级、Magpie 与插件 MCP 配置。
func loadMCPConfigsFromRuntime(rt *state.Runtime, dataDir, cwd string) (store.ConfigFile, []store.ServerConfig, []store.ServerConfig) {
	dir := strings.TrimSpace(dataDir)
	if dir == "" && rt != nil && rt.Data != nil {
		dir = strings.TrimSpace(rt.Data.DataDir)
	}
	var userCfg store.ConfigFile
	if p := mcpConfigPath(dir); p != "" {
		if cfg, err := readUserMCPConfigForRuntime(rt, p); err == nil {
			userCfg = cfg
		} else {
			log.Printf("plume: read user mcp config %q: %v", p, err)
		}
	}
	cleanCWD := strings.TrimSpace(cwd)
	if cleanCWD == "" && rt != nil && rt.Ext != nil && rt.Ext.ExtBundle != nil {
		cleanCWD = strings.TrimSpace(rt.Ext.ExtBundle.SessionCWD(rt.CurrentSessionID()))
	}
	var projSrvs []store.ServerConfig
	if cleanCWD != "" {
		if srvs, _, err := store.ReadProjectServers(cleanCWD); err == nil {
			projSrvs = srvs
		} else {
			log.Printf("plume: read project mcp config %q: %v", cleanCWD, err)
		}
	}
	var extSrvs []store.ServerConfig
	if rt != nil && rt.Ext != nil && rt.Ext.ExtBundle != nil && rt.Ext.ExtBundle.MCP != nil {
		b := rt.Ext.ExtBundle
		if reg := b.MCP.ExternalRegistry(); reg != nil {
			if strings.TrimSpace(b.MagpieRoot) != "" {
				magpiePath := filepath.Join(b.MagpieRoot, "mcp.json")
				if err := store.SyncMagpieLibrary(reg, magpiePath); err != nil {
					log.Printf("plume: sync magpie mcp %q: %v", magpiePath, err)
				}
			}
			taken := make([]store.ServerConfig, 0, len(userCfg.Servers)+len(projSrvs))
			taken = append(taken, userCfg.Servers...)
			taken = append(taken, projSrvs...)
			extSrvs = store.OfferedServers(reg.Offers(), taken, func(msg string) {
				log.Printf("plume: mcp offer warning: %s", msg)
			})
		}
	}
	if rt != nil && rt.Ext != nil && rt.Ext.PluginMCPDirs != nil {
		taken := append(append(append([]store.ServerConfig(nil), userCfg.Servers...), projSrvs...), extSrvs...)
		pluginServers := store.ReadPluginServers(rt.Ext.PluginMCPDirs(), taken, userCfg.Plugins, func(msg string) {
			log.Printf("plume: plugin mcp warning: %s", msg)
		})
		extSrvs = append(extSrvs, pluginServers...)
	}
	if rt != nil && rt.Ext != nil && rt.Ext.DynamicMCPServers != nil {
		taken := append(append(append([]store.ServerConfig(nil), userCfg.Servers...), projSrvs...), extSrvs...)
		extSrvs = append(extSrvs, store.MergePluginServers(rt.Ext.DynamicMCPServers(), taken, userCfg.Plugins)...)
	}
	return userCfg, projSrvs, extSrvs
}

// loadMCPConfigs 读取用户级 servers.json（经 Vault 解密并保留 plugins 段）、项目级 .plume/mcp.json|.mcp.json 与 Magpie 外部托管服务。
func loadMCPConfigs(s *state.App) (store.ConfigFile, []store.ServerConfig, []store.ServerConfig) {
	if s == nil {
		return store.ConfigFile{}, nil, nil
	}
	return loadMCPConfigsFromRuntime(s.RT, s.DataDir, s.CurrentSessionCWD())
}

// SyncMCPServersForRuntime 在无 *state.App 依赖的并发安全上下文中同步 MCP 连接池，供后台插件目录变更与异步会话切换调用。
func SyncMCPServersForRuntime(rt *state.Runtime, dataDir, cwd string, retry bool) {
	if rt == nil || rt.Ext == nil || rt.Ext.ExtBundle == nil || rt.Ext.ExtBundle.MCP == nil {
		return
	}
	if rt.LifeCtx != nil && rt.LifeCtx.Err() != nil {
		return
	}
	userCfg, projSrvs, extSrvs := loadMCPConfigsFromRuntime(rt, dataDir, cwd)
	all := make([]mcp.ServerConfig, 0, len(userCfg.Servers)+len(projSrvs)+len(extSrvs))
	all = append(all, userCfg.Servers...)
	all = append(all, projSrvs...)
	all = append(all, extSrvs...)
	rt.Ext.ExtBundle.MCP.Sync(all, retry)
}

// SyncMCPServersAsync 在主线程拍下运行时与工作目录快照后，把 MCP 磁盘读取与连接池同步卸载到受控后台协程，避免阻塞交互帧。
func SyncMCPServersAsync(s *state.App, cwd string, retry bool) {
	if s == nil || s.RT == nil || s.RT.Ext == nil || s.RT.Ext.ExtBundle == nil || s.RT.Ext.ExtBundle.MCP == nil {
		return
	}
	rt, dataDir := s.RT, s.DataDir
	if rt.LifeCtx != nil && rt.LifeCtx.Err() != nil {
		return
	}
	fallbackCWD := strings.TrimSpace(cwd)
	if fallbackCWD == "" {
		fallbackCWD = strings.TrimSpace(s.CurrentSessionCWD())
	}
	rt.Spawn(func() {
		// 因为快速连续切会话可能使多个后台任务乱序执行，所以优先读取并发安全的最新活跃会话目录以收敛到最终态。
		latestCWD := fallbackCWD
		if cur := strings.TrimSpace(rt.Ext.ExtBundle.SessionCWD(rt.CurrentSessionID())); cur != "" {
			latestCWD = cur
		}
		SyncMCPServersForRuntime(rt, dataDir, latestCWD, retry)
	})
}

// SyncMCPServersForApp 将当前用户级、项目级与 Magpie 外部托管 MCP 配置全量增量同步至运行时连接池。
func SyncMCPServersForApp(s *state.App, retry bool) {
	if s == nil || s.RT == nil || s.RT.Ext == nil || s.RT.Ext.ExtBundle == nil || s.RT.Ext.ExtBundle.MCP == nil {
		return
	}
	userCfg, projSrvs, extSrvs := loadMCPConfigs(s)
	all := make([]mcp.ServerConfig, 0, len(userCfg.Servers)+len(projSrvs)+len(extSrvs))
	all = append(all, userCfg.Servers...)
	all = append(all, projSrvs...)
	all = append(all, extSrvs...)
	s.RT.Ext.ExtBundle.MCP.Sync(all, retry)
	InvalidateExtensionsHubCache(s)
}

func buildConnectorItems(s *state.App, b *toolsext.Bundle, userCfg store.ConfigFile, projSrvs, extSrvs []store.ServerConfig) []stateext.ConnectorItem {
	all := make([]mcp.ServerConfig, 0, len(userCfg.Servers)+len(projSrvs)+len(extSrvs))
	all = append(all, userCfg.Servers...)
	all = append(all, projSrvs...)
	all = append(all, extSrvs...)
	if len(all) == 0 {
		return nil
	}

	toolsByServer := map[string][]mcp.ToolEntry{}
	if b != nil && b.MCP != nil {
		for _, t := range b.MCP.Tools() {
			toolsByServer[t.ServerID] = append(toolsByServer[t.ServerID], t)
		}
	}
	out := make([]stateext.ConnectorItem, 0, len(all))
	for _, srv := range all {
		var st mcp.ServerStatus
		usesOAuth := false
		signedIn := false
		if b != nil && b.MCP != nil {
			st = b.MCP.Status(srv)
			usesOAuth = b.MCP.UsesOAuth(srv)
			if usesOAuth {
				if ok, err := b.MCP.SignedIn(srv); err == nil {
					signedIn = ok
				}
			}
		} else if !srv.Enabled {
			st.State = mcp.StateDisabled
		}
		entries := toolsByServer[srv.ID]
		allowed := map[string]bool{}
		if s != nil && s.RT.Data.AlwaysAllow != nil {
			for _, t := range entries {
				if s.RT.Data.AlwaysAllow.Has(agent.AlwaysAllowGrant{Subject: t.Name, Plugin: toolsext.PluginMCP}) {
					allowed[t.Name] = true
				}
			}
		}
		extLabel := ""
		if srv.ManagedBy == mcp.ManagedByExternal {
			extLabel = "Magpie"
		}
		out = append(out, stateext.ConnectorItem{
			Config:        sanitizeServerConfigForUI(srv),
			Status:        st,
			Tools:         entries,
			Vars:          buildServerVarViews(srv),
			AlwaysAllowed: allowed,
			UsesOAuth:     usesOAuth,
			OAuthSignedIn: signedIn,
			ExternalLabel: extLabel,
		})
	}
	return out
}

func buildServerVarViews(srv mcp.ServerConfig) []mcp.VarView {
	if srv.ManagedBy == mcp.ManagedByPlugin {
		return store.SlotsView(srv)
	}

	src := srv.Env
	if srv.Transport != mcp.TransportStdio {
		src = srv.Headers
	}
	if len(src) == 0 {
		return nil
	}
	keys := make([]string, 0, len(src))
	for k := range src {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]mcp.VarView, 0, len(keys))
	for _, k := range keys {
		out = append(out, store.BuildVarView(k, src[k], false))
	}
	return out
}

func mutateMCPServerConfig(s *state.App, serverID string, mutate func(cfg *mcp.ServerConfig)) error {
	if s == nil {
		return errors.New("app state unavailable")
	}
	userPath := userMCPConfigPath(s)
	if userPath != "" {
		cfg, err := readUserMCPConfig(s, userPath)
		if err != nil {
			return err
		}
		for i := range cfg.Servers {
			if cfg.Servers[i].ID == serverID {
				mutate(&cfg.Servers[i])
				if err := writeUserMCPConfig(s, userPath, cfg); err != nil {
					return err
				}
				SyncMCPServersForApp(s, false)
				return nil
			}
		}
	}
	if cwd := strings.TrimSpace(s.CurrentSessionCWD()); cwd != "" {
		srvs, _, err := store.ReadProjectServers(cwd)
		if err != nil {
			return err
		}
		for i := range srvs {
			if srvs[i].ID == serverID {
				mutate(&srvs[i])
				if err := validateProjectServerNoPlaintextSecrets(srvs[i]); err != nil {
					return err
				}
				if err := store.WriteProjectServers(cwd, srvs); err != nil {
					return err
				}
				SyncMCPServersForApp(s, false)
				return nil
			}
		}
	}
	// 插件 .mcp.json 连接器允许用户独立切换启停，写入用户级 servers.json 的 plugins 段。
	if srv, ok := findMCPServerConfig(s, serverID); ok && srv.ManagedBy == mcp.ManagedByPlugin {
		if userPath == "" {
			return errors.New("数据目录不可用，无法保存插件连接器开关")
		}
		cfg, err := readUserMCPConfig(s, userPath)
		if err != nil {
			return err
		}
		cp := srv.Clone()
		mutate(&cp)
		if cfg.Plugins == nil {
			cfg.Plugins = map[string]store.PluginServerState{}
		}
		ps := cfg.Plugins[serverID]
		en := cp.Enabled
		ps.Enabled = &en
		cfg.Plugins[serverID] = ps
		if err := writeUserMCPConfig(s, userPath, cfg); err != nil {
			return err
		}
		SyncMCPServersForApp(s, false)
		return nil
	}
	return fmt.Errorf("未找到 MCP 服务器：%s", serverID)
}

func saveMCPServerDraft(s *state.App, cwd string, scope store.ConfigScope, editingID string, draft mcp.ServerDraft) error {
	if code := store.ValidateDraft(draft); code != "" {
		return fmt.Errorf("配置校验失败：%s", code)
	}
	if scope == store.ScopeProject {
		if strings.TrimSpace(cwd) == "" {
			return errors.New("当前无活动项目目录，无法保存项目级连接器")
		}
		srvs, _, err := store.ReadProjectServers(cwd)
		if err != nil {
			return err
		}
		id := editingID
		if id == "" {
			id = "project__" + strings.TrimSpace(draft.Name)
		}
		var prev *store.ServerConfig
		idx := -1
		for i := range srvs {
			if srvs[i].ID == editingID {
				cp := srvs[i].Clone()
				prev = &cp
				idx = i
				break
			}
		}
		next := store.ApplyDraft(draft, id, prev)
		next.Scope = store.ScopeProject
		if err := validateProjectServerNoPlaintextSecrets(next); err != nil {
			return err
		}
		if idx >= 0 {
			srvs[idx] = next
		} else {
			srvs = append(srvs, next)
		}
		if err := store.WriteProjectServers(cwd, srvs); err != nil {
			return err
		}
		SyncMCPServersForApp(s, true)
		return nil
	}

	userPath := userMCPConfigPath(s)
	if userPath == "" {
		return errors.New("数据目录不可用，无法保存连接器")
	}
	cfg, err := readUserMCPConfig(s, userPath)
	if err != nil {
		return err
	}
	id := editingID
	if id == "" {
		id = newMCPServerID()
	}
	var prev *store.ServerConfig
	idx := -1
	for i := range cfg.Servers {
		if cfg.Servers[i].ID == editingID {
			cp := cfg.Servers[i].Clone()
			prev = &cp
			idx = i
			break
		}
	}
	next := store.ApplyDraft(draft, id, prev)
	next.Scope = store.ScopeUser
	if idx >= 0 {
		cfg.Servers[idx] = next
	} else {
		cfg.Servers = append(cfg.Servers, next)
	}
	if err := writeUserMCPConfig(s, userPath, cfg); err != nil {
		return err
	}
	SyncMCPServersForApp(s, true)
	return nil
}

func deleteMCPServerByID(s *state.App, b *toolsext.Bundle, serverID string) error {
	var removed *store.ServerConfig
	if userPath := userMCPConfigPath(s); userPath != "" {
		cfg, err := readUserMCPConfig(s, userPath)
		if err != nil {
			return err
		}
		for i := range cfg.Servers {
			if cfg.Servers[i].ID == serverID {
				cp := cfg.Servers[i].Clone()
				removed = &cp
				cfg.Servers = append(cfg.Servers[:i], cfg.Servers[i+1:]...)
				if err := writeUserMCPConfig(s, userPath, cfg); err != nil {
					return err
				}
				break
			}
		}
	}
	if removed == nil {
		if cwd := strings.TrimSpace(s.CurrentSessionCWD()); cwd != "" {
			srvs, _, err := store.ReadProjectServers(cwd)
			if err != nil {
				return err
			}
			for i := range srvs {
				if srvs[i].ID == serverID {
					cp := srvs[i].Clone()
					removed = &cp
					srvs = append(srvs[:i], srvs[i+1:]...)
					if err := store.WriteProjectServers(cwd, srvs); err != nil {
						return err
					}
					break
				}
			}
		}
	}
	if removed == nil {
		return fmt.Errorf("未找到可删除的 MCP 服务器：%s", serverID)
	}
	if b != nil && b.MCP != nil {
		if err := b.MCP.ForgetLogin(*removed); err != nil {
			log.Printf("plume: forget mcp oauth login %q: %v", serverID, err)
		}
	}
	SyncMCPServersForApp(s, false)
	return nil
}

func findMCPServerConfig(s *state.App, serverID string) (mcp.ServerConfig, bool) {
	userCfg, projSrvs, extSrvs := loadMCPConfigs(s)
	for _, list := range [][]store.ServerConfig{userCfg.Servers, projSrvs, extSrvs} {
		for _, srv := range list {
			if srv.ID == serverID {
				return srv, true
			}
		}
	}
	return mcp.ServerConfig{}, false
}

func newMCPServerID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "mcp-" + hex.EncodeToString(b[:])
}

func upsertMarketMCPServers(s *state.App, srvs []store.ServerConfig) error {
	p := userMCPConfigPath(s)
	if p == "" {
		return errors.New("无法定位用户 MCP 配置文件")
	}
	cfg, err := readUserMCPConfig(s, p)
	if err != nil {
		return err
	}
	byID := make(map[string]int, len(cfg.Servers))
	for i, existing := range cfg.Servers {
		byID[existing.ID] = i
	}
	for _, srv := range srvs {
		if idx, ok := byID[srv.ID]; ok {
			cfg.Servers[idx] = srv
		} else {
			byID[srv.ID], cfg.Servers = len(cfg.Servers), append(cfg.Servers, srv)
		}
	}
	if err := writeUserMCPConfig(s, p, cfg); err != nil {
		return err
	}
	SyncMCPServersForApp(s, false)
	return nil
}
