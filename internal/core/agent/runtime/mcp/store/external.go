// external.go 实现外部应用登记（如 Magpie 资源库接管）与插件 .mcp.json 扫描合并，
// 提供托管只读锁策略、重名冲突保留顺序与外部源暂时不可读降级保护。
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// ExternalRegistry 管理外部应用（如 Magpie 插件）经接管接口登记的 MCP 服务器配置。
type ExternalRegistry struct {
	mu     sync.RWMutex
	offers map[string]ServerOffer
}

// NewExternalRegistry 创建并发安全的外部托管服务注册表。
func NewExternalRegistry() *ExternalRegistry {
	return &ExternalRegistry{offers: make(map[string]ServerOffer)}
}

// Offer 整组替换某个外部登记方（如 "plume.magpie"）提供的 MCP 服务映射；servers 为 nil 时标记为暂时不可读并保留上次快照。
func (r *ExternalRegistry) Offer(owner, label string, servers map[string]any) error {
	owner = strings.TrimSpace(owner)
	label = strings.TrimSpace(label)
	if owner == "" || label == "" {
		return errors.New("mcp store: external offer requires non-empty owner and label")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if servers == nil {
		prev := r.offers[owner]
		r.offers[owner] = ServerOffer{
			Owner:   owner,
			Label:   label,
			Servers: prev.Servers,
			Known:   false,
		}
		return nil
	}
	cp := maps.Clone(servers)
	r.offers[owner] = ServerOffer{
		Owner:   owner,
		Label:   label,
		Servers: cp,
		Known:   true,
	}
	return nil
}

// Revoke 撤回某个外部登记方的全部托管服务（如登记插件停用或卸载时调用）。
func (r *ExternalRegistry) Revoke(owner string) {
	r.mu.Lock()
	delete(r.offers, strings.TrimSpace(owner))
	r.mu.Unlock()
}

// AllKnown 返回全部已登记外部源当前是否均可正常读取（有任一不可读时暂不清理 OAuth 令牌）。
func (r *ExternalRegistry) AllKnown() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, offer := range r.offers {
		if !offer.Known {
			return false
		}
	}
	return true
}

// Offers 按 owner 字典序返回所有外部登记快照。
func (r *ExternalRegistry) Offers() []ServerOffer {
	r.mu.RLock()
	defer r.mu.RUnlock()
	keys := make([]string, 0, len(r.offers))
	for k := range r.offers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]ServerOffer, 0, len(keys))
	for _, k := range keys {
		out = append(out, r.offers[k])
	}
	return out
}

// OfferedServers 解析全部外部应用登记的服务并过滤格式无效或与 taken 重名（大小写不敏感）的条目。
func OfferedServers(offers []ServerOffer, taken []ServerConfig, warn func(string)) []ServerConfig {
	var out []ServerConfig
	for _, offer := range offers {
		names := make([]string, 0, len(offer.Servers))
		for name := range offer.Servers {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			rawCfg, ok := offer.Servers[name].(map[string]any)
			if !ok || strings.TrimSpace(name) == "" {
				if warn != nil {
					warn(fmt.Sprintf("%s 的 MCP 条目 %s 格式无效，已跳过", offer.Label, name))
				}
				continue
			}
			id := fmt.Sprintf("external__%s__%s", offer.Owner, name)
			srv, ok := parseDeclaredServer(name, rawCfg, id, ManagedByExternal, offer.Label)
			if !ok {
				if warn != nil {
					warn(fmt.Sprintf("%s 的 MCP 条目 %s 格式无效，已跳过", offer.Label, name))
				}
				continue
			}
			if hasNameOrIDConflict(srv, taken, out) {
				if warn != nil {
					warn(fmt.Sprintf("%s 的 MCP 条目 %s 和已有的服务重名，保留已有的", offer.Label, name))
				}
				continue
			}
			out = append(out, srv)
		}
	}
	return out
}

// ReadPluginServers 扫描各启用插件目录下的 .mcp.json，叠加用户保存在 plugins 段的开关与占位符取值。
func ReadPluginServers(plugins []PluginDir, taken []ServerConfig, states map[string]PluginServerState, warn func(string)) []ServerConfig {
	var out []ServerConfig
	for _, pl := range plugins {
		configPath := filepath.Join(pl.Dir, ".mcp.json")
		info, err := os.Lstat(configPath)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) && warn != nil {
				warn(fmt.Sprintf("插件 %s 的 MCP 配置不可读", pl.Name))
			}
			continue
		}
		if !info.Mode().IsRegular() || info.Size() > 256*1024 {
			if warn != nil {
				warn(fmt.Sprintf("插件 %s 的 MCP 配置不是大小受限的普通文件", pl.Name))
			}
			continue
		}
		raw, err := os.ReadFile(configPath)
		if err != nil {
			if warn != nil {
				warn(fmt.Sprintf("插件 %s 的 MCP 配置读取失败", pl.Name))
			}
			continue
		}
		var doc map[string]any
		if err := json.Unmarshal([]byte(strings.TrimPrefix(string(raw), "\uFEFF")), &doc); err != nil {
			if warn != nil {
				warn(fmt.Sprintf("插件 %s 的 .mcp.json 不是有效的 MCP 配置，已跳过", pl.Name))
			}
			continue
		}
		mcpServers, ok := doc["mcpServers"].(map[string]any)
		if !ok {
			if warn != nil {
				warn(fmt.Sprintf("插件 %s 的 .mcp.json 缺少 mcpServers 对象，已跳过", pl.Name))
			}
			continue
		}
		label := pl.Name
		names := make([]string, 0, len(mcpServers))
		for name := range mcpServers {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			rawCfg, ok := mcpServers[name].(map[string]any)
			if !ok || strings.TrimSpace(name) == "" {
				if warn != nil {
					warn(fmt.Sprintf("插件 %s 的 MCP 条目 %s 格式无效，已跳过", pl.Name, name))
				}
				continue
			}
			id := fmt.Sprintf("plugin__%s__%s", pl.Name, name)
			srv, ok := parseDeclaredServer(name, rawCfg, id, ManagedByPlugin, label)
			if !ok {
				if warn != nil {
					warn(fmt.Sprintf("插件 %s 的 MCP 条目 %s 格式无效，已跳过", pl.Name, name))
				}
				continue
			}
			if hasNameOrIDConflict(srv, taken, out) {
				if warn != nil {
					warn(fmt.Sprintf("插件 %s 的 MCP 条目 %s 和已有的服务重名，保留已有的", pl.Name, name))
				}
				continue
			}
			srv.Plugin = pl.Name
			srv.Variables = PlaceholdersOf(srv)
			if st, exists := states[id]; exists {
				if st.Enabled != nil {
					srv.Enabled = *st.Enabled
				}
				if len(st.Env) > 0 {
					merged := maps.Clone(srv.Env)
					if merged == nil {
						merged = make(map[string]string, len(st.Env))
					}
					for k, v := range st.Env {
						merged[k] = v
					}
					srv.Env = merged
				}
			}
			out = append(out, srv)
		}
	}
	return out
}

// ReadMagpieLibrary 兼容读取 Magpie 资源库导出的 MCP 连接器配置文件（支持 mcpServers / mcp.servers / connectors 结构），
// 返回可直接投入 ExternalRegistry.Offer("plume.magpie", "Magpie", ...) 的原始连接器表。
func ReadMagpieLibrary(path string) (map[string]any, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("mcp store: read magpie library %s: %w", path, err)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(strings.TrimPrefix(string(raw), "\uFEFF")), &doc); err != nil {
		return nil, fmt.Errorf("%w (magpie): %v", ErrConfigBroken, err)
	}
	if m, ok := doc["mcpServers"].(map[string]any); ok {
		return m, nil
	}
	if mcpBlock, ok := doc["mcp"].(map[string]any); ok {
		if m, ok := mcpBlock["servers"].(map[string]any); ok {
			return m, nil
		}
		if m, ok := mcpBlock["mcpServers"].(map[string]any); ok {
			return m, nil
		}
	}
	if m, ok := doc["connectors"].(map[string]any); ok {
		return m, nil
	}
	if m, ok := doc["servers"].(map[string]any); ok {
		return m, nil
	}
	return map[string]any{}, nil
}

// SyncMagpieLibrary 读取 Magpie 资源库配置并原子同步至 ExternalRegistry（读失败时标为暂时不可读以保护既有连接与 OAuth 令牌）。
func SyncMagpieLibrary(reg *ExternalRegistry, path string) error {
	if reg == nil {
		return nil
	}
	servers, err := ReadMagpieLibrary(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			reg.Revoke("plume.magpie")
			return nil
		}
		_ = reg.Offer("plume.magpie", "Magpie", nil) // owner 与 label 为非空字面量，仅标记暂时不可读不产生错误
		return err
	}
	return reg.Offer("plume.magpie", "Magpie", servers)
}

// CanEditConfig 判断当前配置是否允许修改启动方式、名称与删除（外部托管与插件连接器均锁定）。
func CanEditConfig(s ServerConfig) bool {
	return s.ManagedBy == ManagedByNone
}

// CanToggleEnabled 判断当前配置是否允许在 Plume 中开关（外部托管由源应用控制，插件与自有可开关）。
func CanToggleEnabled(s ServerConfig) bool {
	return s.ManagedBy != ManagedByExternal
}

// CanFillVars 判断当前配置是否允许在 Plume 中填写占位符取值（外部托管锁定）。
func CanFillVars(s ServerConfig) bool {
	return s.ManagedBy != ManagedByExternal
}

func hasNameOrIDConflict(srv ServerConfig, groups ...[]ServerConfig) bool {
	low := strings.ToLower(strings.TrimSpace(srv.Name))
	for _, list := range groups {
		for _, other := range list {
			if other.ID == srv.ID || strings.ToLower(strings.TrimSpace(other.Name)) == low {
				return true
			}
		}
	}
	return false
}

// MergePluginServers 将动态插件连接器按用户优先的冲突规则合并，并叠加独立开关和变量。
func MergePluginServers(servers, taken []ServerConfig, states map[string]PluginServerState) []ServerConfig {
	var out []ServerConfig
	for _, config := range servers {
		if hasNameOrIDConflict(config, taken, out) {
			continue
		}
		config.Variables = PlaceholdersOf(config)
		if state, ok := states[config.ID]; ok {
			if state.Enabled != nil {
				config.Enabled = *state.Enabled
			}
			if config.Env == nil {
				config.Env = make(map[string]string)
			}
			maps.Copy(config.Env, state.Env)
		}
		out = append(out, config)
	}
	return out
}
