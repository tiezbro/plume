// Package agentbridge 将外部插件声明与 tools.sync 动态推送的工具接入 core/agent.Registry，
// 负责工具生命周期同步、无冲突别名元数据维护、热启停控制与基于 SessionToolFilter 的旧工具隐藏。
package agentbridge

import (
	"context"
	"strings"
	"sync"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent"
)

// ToolInvoker 是外部插件工具调用的解耦执行后端（通常由 plugin/host 适配器实现）。
type ToolInvoker interface {
	CallToolWithContext(ctx context.Context, qualifiedTool string, call pluginapi.ToolCall, onProgress func(pluginapi.ToolProgress)) (pluginapi.ToolResult, error)
}

// CallBinder 在单次外部工具执行期间将 callID、调用方身份与当前 *agent.ToolContext 绑定，供反向能力网关回溯会话上下文。
type CallBinder interface {
	BindCall(callID, pluginID, engineID string, instanceGen uint64, tc *agent.ToolContext)
	UnbindCall(callID string)
}

// Bridge 管理外部插件工具在 agent.Registry 中的动态同步、移除与热启停，全部导出方法并发安全。
// 锁序约束：仅单向持 b.mu → reg.mu（Registry 调用 ToolFilter 时不持有 reg.mu，保证无死锁）。
type Bridge struct {
	reg     *agent.Registry
	invoker ToolInvoker
	binder  CallBinder

	mu             sync.RWMutex
	plugins        map[string]map[string]*externalTool // pluginID -> qualifiedName -> active adapter
	aliases        map[string]string                   // alias -> qualifiedName
	pluginAliases  map[string][]string                 // pluginID -> owned alias list
	disabledByUser map[string]bool                     // 用户经 SetPluginEnabled 显式停用的插件
	removedPlugins map[string]bool                     // 经 RemovePluginTools 卸载停用的插件
}

// New 构造外部插件工具桥接管理器；reg、invoker 或 binder 为 nil 时各项操作均安全降级不 panic。
func New(reg *agent.Registry, invoker ToolInvoker, binder CallBinder) *Bridge {
	return &Bridge{
		reg:            reg,
		invoker:        invoker,
		binder:         binder,
		plugins:        make(map[string]map[string]*externalTool),
		aliases:        make(map[string]string),
		pluginAliases:  make(map[string][]string),
		disabledByUser: make(map[string]bool),
		removedPlugins: make(map[string]bool),
	}
}

// SyncPluginTools 将插件最新工具列表同步到 agent.Registry：
// 1. 以规范名 <pluginID>/<tool.Name> 包装为 externalTool 并原地覆盖注册；
// 2. 收集无冲突别名记录到适配器元数据；
// 3. 将新列表中已移除的旧适配器标记为 removed，配合 ToolFilter 立即从模型视野消失且热重载零残留。
func (b *Bridge) SyncPluginTools(pluginID string, tools []pluginapi.ToolDef) {
	if b == nil {
		return
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return
	}

	deduped := dedupeToolDefs(tools)

	b.mu.Lock()
	defer b.mu.Unlock()

	// 先释放本插件此前占有的全部别名，避免热重载同名工具时与自身旧别名冲突。
	b.releasePluginAliasesLocked(pid)

	prev := b.plugins[pid]
	next := make(map[string]*externalTool, len(deduped))
	var ownedAliases []string

	for _, def := range deduped {
		qualified := qualifyToolName(pid, def.Name)
		resolvedAliases := b.claimAliasesLocked(pid, qualified, def.Name, def.Aliases)
		ownedAliases = append(ownedAliases, resolvedAliases...)

		adapter := newExternalTool(b, pid, qualified, def, resolvedAliases, b.invoker, b.binder)
		if old := prev[qualified]; old != nil {
			old.markRemoved()
		}
		next[qualified] = adapter
		if b.reg != nil {
			b.reg.RegisterPluginTool(pid, adapter)
		}
	}

	// 将本次列表中不再存在的旧工具标记为已移除，确保过滤器和直接 Execute 调用均立即拦截。
	for qualified, old := range prev {
		if _, stillPresent := next[qualified]; !stillPresent && old != nil {
			old.markRemoved()
		}
	}

	if len(next) == 0 {
		delete(b.plugins, pid)
	} else {
		b.plugins[pid] = next
	}
	if len(ownedAliases) > 0 {
		b.pluginAliases[pid] = ownedAliases
	}

	// 若该插件此前仅因 RemovePluginTools 被卸载停用（而非用户手动禁用），重新同步回工具时自动恢复启用。
	if b.removedPlugins[pid] {
		delete(b.removedPlugins, pid)
		if !b.disabledByUser[pid] && b.reg != nil {
			b.reg.SetPluginEnabled(pid, true)
		}
	}
}

// RemovePluginTools 移除指定插件的全部工具，标记旧适配器失效并停用该插件，配合 ToolFilter 立即从模型视野移除。
func (b *Bridge) RemovePluginTools(pluginID string) {
	if b == nil {
		return
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	for _, old := range b.plugins[pid] {
		if old != nil {
			old.markRemoved()
		}
	}
	delete(b.plugins, pid)
	b.releasePluginAliasesLocked(pid)
	b.removedPlugins[pid] = true

	if b.reg != nil {
		b.reg.SetPluginEnabled(pid, false)
	}
}

// SetPluginEnabled 热启用或热停用指定外部插件的全部工具，并同步写入 agent.Registry。
func (b *Bridge) SetPluginEnabled(pluginID string, enabled bool) {
	if b == nil {
		return
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if enabled {
		delete(b.disabledByUser, pid)
		delete(b.removedPlugins, pid)
	} else {
		b.disabledByUser[pid] = true
	}
	if b.reg != nil {
		b.reg.SetPluginEnabled(pid, enabled)
	}
}

// ToolFilter 返回供 Agent 组合使用的会话工具过滤器，精准隐藏已卸载、已停用或经 tools.sync 删除的外部插件工具，
// 对核心内置工具与其他来源工具一律透明放行。
func (b *Bridge) ToolFilter() agent.SessionToolFilter {
	return func(_ string, t agent.Tool) bool {
		if b == nil || t == nil {
			return true
		}
		et, ok := t.(*externalTool)
		if !ok || et.bridge != b {
			return true
		}
		return b.isActiveAdapter(et)
	}
}

// ToolCount 返回指定外部插件当前同步存活的工具数量。
func (b *Bridge) ToolCount(pluginID string) int {
	if b == nil {
		return 0
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return 0
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.plugins[pid])
}

func (b *Bridge) isActiveAdapter(et *externalTool) bool {
	if et == nil || et.isRemoved() {
		return false
	}
	b.mu.RLock()
	defer b.mu.RUnlock()

	if b.removedPlugins[et.pluginID] || b.disabledByUser[et.pluginID] {
		return false
	}
	cur := b.plugins[et.pluginID][et.qualifiedName]
	return cur == et
}

func (b *Bridge) releasePluginAliasesLocked(pluginID string) {
	owned := b.pluginAliases[pluginID]
	for _, alias := range owned {
		delete(b.aliases, alias)
	}
	delete(b.pluginAliases, pluginID)
}

func (b *Bridge) claimAliasesLocked(pluginID, qualifiedName, localName string, rawAliases []string) []string {
	if len(rawAliases) == 0 {
		return nil
	}
	var resolved []string
	seen := make(map[string]struct{}, len(rawAliases))
	for _, raw := range rawAliases {
		alias := strings.TrimSpace(raw)
		if alias == "" || alias == localName || alias == qualifiedName {
			continue
		}
		if _, dup := seen[alias]; dup {
			continue
		}
		seen[alias] = struct{}{}
		if b.isAliasConflictingLocked(pluginID, alias) {
			continue
		}
		b.aliases[alias] = qualifiedName
		resolved = append(resolved, alias)
	}
	return resolved
}

func (b *Bridge) isAliasConflictingLocked(pluginID, alias string) bool {
	if _, taken := b.aliases[alias]; taken {
		return true
	}
	for otherPID, tools := range b.plugins {
		if otherPID == pluginID {
			continue
		}
		if _, dup := tools[alias]; dup {
			return true
		}
	}
	if b.reg != nil {
		if existing, ok := b.reg.Lookup(alias); ok {
			// 已被核心内置工具或其他插件占用的名称不纳入无冲突别名。
			if et, isExt := existing.(*externalTool); !isExt || et.pluginID != pluginID {
				return true
			}
		}
	}
	return false
}

func dedupeToolDefs(tools []pluginapi.ToolDef) []pluginapi.ToolDef {
	if len(tools) == 0 {
		return nil
	}
	order := make([]string, 0, len(tools))
	byName := make(map[string]pluginapi.ToolDef, len(tools))
	for _, def := range tools {
		name := strings.TrimSpace(def.Name)
		if name == "" {
			continue
		}
		def.Name = name
		if _, exists := byName[name]; !exists {
			order = append(order, name)
		}
		byName[name] = def
	}
	out := make([]pluginapi.ToolDef, 0, len(order))
	for _, name := range order {
		out = append(out, byName[name])
	}
	return out
}

func qualifyToolName(pluginID, localName string) string {
	return pluginID + "/" + localName
}
