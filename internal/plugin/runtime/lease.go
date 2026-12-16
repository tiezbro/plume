// lease.go 实现按 (pluginID, instanceGen) 绑定的运行实例级租约 PluginLease，
// 负责在实例停止时按登记逆序锁外幂等撤销运行期动态资源，同时严守静态 Manifest 声明与持久化授权不被误清。
package pluginruntime

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	pluginhost "plume/internal/plugin/host"
	"plume/internal/plugin/runtime/agentbridge"
)

const maxRevokedLeasesPerPlugin = 512

// LeaseKey 是单次插件运行实例租约的唯一键（插件 ID + 单调数值代际）。
type LeaseKey struct {
	PluginID    string
	InstanceGen uint64
}

type leaseCleanupEntry struct {
	name    string
	cleanup func()
}

// PluginLease 绑定单个运行实例代际的动态资源撤销列表，实例停止时按登记逆序在锁外幂等执行。
type PluginLease struct {
	key LeaseKey

	mu      sync.Mutex
	revoked bool
	entries []leaseCleanupEntry
}

// NewPluginLease 创建绑定指定插件与单调运行实例代际的空租约。
func NewPluginLease(pluginID string, instanceGen uint64) *PluginLease {
	return &PluginLease{
		key: LeaseKey{
			PluginID:    strings.TrimSpace(pluginID),
			InstanceGen: instanceGen,
		},
	}
}

// Key 返回该租约唯一对应的插件标识与运行实例代际。
func (l *PluginLease) Key() LeaseKey {
	if l == nil {
		return LeaseKey{}
	}
	return l.key
}

// Register 向租约追加一条实例级动态资源清理闭包；若租约已撤销或闭包为空则返回 false。
func (l *PluginLease) Register(name string, cleanup func()) bool {
	if l == nil || cleanup == nil {
		return false
	}
	label := strings.TrimSpace(name)
	if label == "" {
		label = "cleanup"
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.revoked {
		return false
	}
	l.entries = append(l.entries, leaseCleanupEntry{name: label, cleanup: cleanup})
	return true
}

func (l *PluginLease) registerUnique(name string, cleanup func()) bool {
	if l == nil || cleanup == nil {
		return false
	}
	label := strings.TrimSpace(name)
	if label == "" {
		return l.Register(name, cleanup)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.revoked {
		return false
	}
	for i := range l.entries {
		if l.entries[i].name == label {
			l.entries[i].cleanup = cleanup
			return true
		}
	}
	l.entries = append(l.entries, leaseCleanupEntry{name: label, cleanup: cleanup})
	return true
}

// Revoke 标记租约失效并在锁外按登记逆序幂等执行全部清理闭包，返回实际执行的清理项数量。
func (l *PluginLease) Revoke() int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	if l.revoked {
		l.mu.Unlock()
		return 0
	}
	l.revoked = true
	entries := l.entries
	l.entries = nil
	l.mu.Unlock()

	// 因为清理闭包可能反向读取或修改 Runtime/宿主状态，所以必须在释放租约锁后按登记逆序执行。
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].cleanup != nil {
			entries[i].cleanup()
		}
	}
	return len(entries)
}

// Revoked 报告该租约是否已完成撤销。
func (l *PluginLease) Revoked() bool {
	if l == nil {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.revoked
}

// SetOnInstanceStoppedCallback 注册插件运行实例停止（空闲退出、崩溃或热换代）时的单调数值代际回调。
func (rt *Runtime) SetOnInstanceStoppedCallback(fn func(pluginID string, instanceGen uint64)) {
	if rt == nil {
		return
	}
	rt.mu.Lock()
	rt.onInstanceStopped = fn
	rt.mu.Unlock()
}

// ParseInstanceGenTag 严格解析宿主实例代际标签（"inst:<pluginID>:<gen>"），拒绝跨插件标签与零代际。
func ParseInstanceGenTag(pluginID, tag string) (uint64, bool) {
	pid := strings.TrimSpace(pluginID)
	raw := strings.TrimSpace(tag)
	if pid == "" || raw == "" {
		return 0, false
	}
	prefix := "inst:" + pid + ":"
	if !strings.HasPrefix(raw, prefix) {
		return 0, false
	}
	gen, err := strconv.ParseUint(strings.TrimPrefix(raw, prefix), 10, 64)
	if err != nil || gen == 0 {
		return 0, false
	}
	return gen, true
}

// MatchInstanceGenTag 严格解析并核验事件携带的实例代际标签是否匹配宿主当前活跃运行实例；
// 空标签、格式非法、无活跃运行实例（curGen == 0）或代际不一致一律返回 false。
func (rt *Runtime) MatchInstanceGenTag(pluginID, tag string) (uint64, bool) {
	gen, ok := ParseInstanceGenTag(pluginID, tag)
	if !ok {
		return 0, false
	}
	if rt == nil {
		return gen, true
	}
	curGen := rt.InstanceGen(pluginID)
	if curGen == 0 || gen != curGen {
		return 0, false
	}
	return gen, true
}

// RegisterInstanceCleanup 为指定运行实例代际按非空 name 去重登记动态资源清理闭包（如全局热键、贴图、检视轮询与设备租约）。
// 当 instanceGen == 0 时自动查询宿主当前活跃实例代际；若无活跃代际或目标代际已停止撤销则返回 false 且不悬挂泄漏。
func (rt *Runtime) RegisterInstanceCleanup(pluginID string, instanceGen uint64, name string, cleanup func()) bool {
	if rt == nil || cleanup == nil {
		return false
	}
	if rt.baseCtx != nil && rt.baseCtx.Err() != nil {
		return false
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return false
	}
	if instanceGen == 0 {
		if rt.host == nil {
			return false
		}
		curGen, running := rt.host.InstanceGen(pid)
		if !running || curGen == 0 {
			return false
		}
		instanceGen = curGen
	}
	lease, ok := rt.acquireLease(pid, instanceGen)
	if !ok {
		return false
	}
	return lease.registerUnique(name, cleanup)
}

func (rt *Runtime) registerLeaseCleanupUnique(pluginID string, instanceGen uint64, name string, cleanup func()) bool {
	if rt == nil || cleanup == nil || instanceGen == 0 {
		return false
	}
	if rt.baseCtx != nil && rt.baseCtx.Err() != nil {
		return false
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return false
	}
	lease, ok := rt.acquireLease(pid, instanceGen)
	if !ok {
		return false
	}
	return lease.registerUnique(name, cleanup)
}

func (rt *Runtime) acquireLease(pluginID string, instanceGen uint64) (*PluginLease, bool) {
	key := LeaseKey{PluginID: pluginID, InstanceGen: instanceGen}
	rt.leaseMu.Lock()
	defer rt.leaseMu.Unlock()
	if rt.isLeaseRevokedLocked(pluginID, instanceGen) {
		return nil, false
	}
	if rt.leases == nil {
		rt.leases = make(map[LeaseKey]*PluginLease)
	}
	lease := rt.leases[key]
	if lease == nil {
		lease = NewPluginLease(pluginID, instanceGen)
		rt.leases[key] = lease
	}
	return lease, true
}

func (rt *Runtime) isLeaseRevoked(pluginID string, instanceGen uint64) bool {
	if rt == nil || instanceGen == 0 {
		return false
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return false
	}
	rt.leaseMu.Lock()
	defer rt.leaseMu.Unlock()
	return rt.isLeaseRevokedLocked(pid, instanceGen)
}

func (rt *Runtime) isLeaseRevokedLocked(pluginID string, instanceGen uint64) bool {
	if gens := rt.revokedLeases[pluginID]; gens != nil {
		_, revoked := gens[instanceGen]
		return revoked
	}
	return false
}

func (rt *Runtime) markLeaseRevokedLocked(pluginID string, instanceGen uint64) (alreadyRevoked bool) {
	if rt.revokedLeases == nil {
		rt.revokedLeases = make(map[string]map[uint64]struct{})
	}
	gens := rt.revokedLeases[pluginID]
	if gens == nil {
		gens = make(map[uint64]struct{})
		rt.revokedLeases[pluginID] = gens
	}
	if _, exists := gens[instanceGen]; exists {
		return true
	}
	if len(gens) >= maxRevokedLeasesPerPlugin {
		// 仅淘汰最老的一半已停止代际，保留近期代际防止迟到回调重入。
		sorted := make([]uint64, 0, len(gens))
		for g := range gens {
			sorted = append(sorted, g)
		}
		slices.Sort(sorted)
		for _, oldGen := range sorted[:len(sorted)/2] {
			delete(gens, oldGen)
		}
	}
	gens[instanceGen] = struct{}{}
	return false
}

// handleInstanceStopped 响应宿主单调数值代际实例停止通知：
// 在锁外按登记逆序幂等撤销该代际租约中的全部运行期动态资源，绝不误伤更新代际或目录级静态声明。
func (rt *Runtime) handleInstanceStopped(pluginID string, instanceGen uint64) {
	if rt == nil || instanceGen == 0 {
		return
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return
	}
	key := LeaseKey{PluginID: pid, InstanceGen: instanceGen}

	rt.leaseMu.Lock()
	alreadyRevoked := rt.markLeaseRevokedLocked(pid, instanceGen)
	lease := rt.leases[key]
	delete(rt.leases, key)
	rt.leaseMu.Unlock()

	if alreadyRevoked && lease == nil {
		return
	}

	// 1. 按登记逆序锁外执行租约绑定的运行期动态清理闭包（外部热键/贴图、动态 MCP、MCP 会话桥、tools.sync 还原等）。
	if lease != nil {
		lease.Revoke()
	}

	// 2. 幂等回收未通过显式登记但归属该运行实例的宿主通道动态资源（严守 instanceGen 边界，不触碰更新代际）。
	if rt.procMgr != nil {
		rt.procMgr.CloseInstance(pid, instanceGen)
	}
	if rt.mcpBridge != nil {
		rt.mcpBridge.CloseInstance(pid, instanceGen)
	}
	rt.clearDynamicMCPForInstance(pid, instanceGen)
	if rt.host != nil && rt.host.UIBatch() != nil {
		rt.host.UIBatch().InvalidatePlugin(pid, fmt.Sprintf("inst:%s:%d", pid, instanceGen))
	}

	// 3. 最后锁外通知上层壳层实例停止回调。
	rt.mu.RLock()
	onStopped := rt.onInstanceStopped
	rt.mu.RUnlock()
	if onStopped != nil {
		onStopped(pid, instanceGen)
	}
}

func (rt *Runtime) closeAllLeases() {
	if rt == nil {
		return
	}
	rt.leaseMu.Lock()
	remaining := make([]*PluginLease, 0, len(rt.leases))
	for key, lease := range rt.leases {
		rt.markLeaseRevokedLocked(key.PluginID, key.InstanceGen)
		if lease != nil {
			remaining = append(remaining, lease)
		}
		delete(rt.leases, key)
	}
	rt.leaseMu.Unlock()

	for _, lease := range remaining {
		lease.Revoke()
	}
}

type manifestToolsSnapshot struct {
	generation string
	defs       []pluginapi.ToolDef
}

func cloneRuntimeToolDefs(defs []pluginapi.ToolDef) []pluginapi.ToolDef {
	if len(defs) == 0 {
		return nil
	}
	out := make([]pluginapi.ToolDef, len(defs))
	for i, d := range defs {
		cp := d
		cp.Aliases = slices.Clone(d.Aliases)
		if len(d.InputSchema) > 0 {
			cp.InputSchema = append([]byte(nil), d.InputSchema...)
		}
		out[i] = cp
	}
	return out
}

func (rt *Runtime) syncPluginBridgeTools(p pluginhost.PluginEntry, active bool, br *agentbridge.Bridge) {
	if rt == nil {
		return
	}
	pid := strings.TrimSpace(p.ID)
	if pid == "" {
		return
	}

	// 严格遵循单向锁序 toolsSyncMu -> rt.mu -> br.mu，持锁期间绝不调用 rt.host.*。
	rt.toolsSyncMu.Lock()
	defer rt.toolsSyncMu.Unlock()

	toolsToSync := p.ToolDefs
	rt.mu.Lock()
	if active {
		if rt.manifestTools == nil {
			rt.manifestTools = make(map[string]manifestToolsSnapshot)
		}
		existing, hasCached := rt.manifestTools[pid]
		// 安装代际切换时必须立即清除旧代际动态工具缓存，杜绝退休旧实例的动态工具在新代际二次对账时复活。
		if hasCached && existing.generation != p.Generation {
			delete(rt.dynamicToolGen, pid)
			delete(rt.dynamicToolSeq, pid)
			delete(rt.dynamicToolDefs, pid)
		}
		// 因为动态 tools.sync 可能覆盖目录快照里的 ToolDefs，所以同一 Generation 仅在无动态工具或首次同步时刷新静态基线。
		if !hasCached || existing.generation != p.Generation || rt.dynamicToolGen[pid] == 0 {
			rt.manifestTools[pid] = manifestToolsSnapshot{
				generation: p.Generation,
				defs:       cloneRuntimeToolDefs(p.ToolDefs),
			}
		}
		// 同 Generation 插件已有运行实例推送的动态工具时，沿用最新动态工具集，避免旧目录快照交错回滚覆盖。
		if rt.dynamicToolGen[pid] > 0 && (!hasCached || existing.generation == p.Generation) {
			if dynDefs, hasDyn := rt.dynamicToolDefs[pid]; hasDyn {
				toolsToSync = cloneRuntimeToolDefs(dynDefs)
			}
		}
	} else {
		delete(rt.dynamicToolGen, pid)
		delete(rt.dynamicToolSeq, pid)
		delete(rt.dynamicToolDefs, pid)
	}
	rt.mu.Unlock()

	if br == nil {
		return
	}
	if active {
		br.SyncPluginTools(pid, toolsToSync)
		br.SetPluginEnabled(pid, true)
		return
	}
	br.RemovePluginTools(pid)
	br.SetPluginEnabled(pid, false)
}

func (rt *Runtime) prunePluginBridgeTools(pluginID string, br *agentbridge.Bridge) {
	if rt == nil {
		return
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return
	}

	// 严格遵循单向锁序 toolsSyncMu -> rt.mu -> br.mu，避免卸载清理与并发 tools.sync 交错写 br。
	rt.toolsSyncMu.Lock()
	defer rt.toolsSyncMu.Unlock()

	rt.mu.Lock()
	delete(rt.dynamicToolGen, pid)
	delete(rt.dynamicToolSeq, pid)
	delete(rt.dynamicToolDefs, pid)
	delete(rt.manifestTools, pid)
	rt.mu.Unlock()

	if br != nil {
		br.RemovePluginTools(pid)
		br.SetPluginEnabled(pid, false)
	}
}

// handleToolsSync 响应宿主带单调数值代际与同步序号的 tools.sync 通知：
// 在 toolsSyncMu 串行边界内先校验租约、代际与同代序号，先绑定 PluginLease 再更新 agentBridge，
// 防止迟到旧代际、同代乱序包覆写新工具或同代停止竞态导致动态工具残留。
func (rt *Runtime) handleToolsSync(pluginID string, instanceGen, syncSeq uint64, tools []pluginapi.ToolDef) {
	if rt == nil || instanceGen == 0 {
		return
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return
	}
	// 生产路径携带 syncSeq > 0，在获取 toolsSyncMu 之前核验当前宿主活跃实例代际，拒绝已退休旧实例的迟到回调。
	if syncSeq > 0 && rt.host != nil {
		if activeGen, running := rt.host.InstanceGen(pid); !running || activeGen != instanceGen {
			return
		}
	}

	// 严格遵循单向锁序 toolsSyncMu -> leaseMu -> rt.mu -> br.mu，持锁期间绝不调用 rt.host.*。
	rt.toolsSyncMu.Lock()
	defer rt.toolsSyncMu.Unlock()

	if rt.isLeaseRevoked(pid, instanceGen) {
		return
	}

	rt.mu.RLock()
	curGen := rt.dynamicToolGen[pid]
	curSeq := rt.dynamicToolSeq[pid]
	rt.mu.RUnlock()
	if instanceGen < curGen || (instanceGen == curGen && syncSeq > 0 && syncSeq <= curSeq) {
		return
	}

	// 先在租约中登记撤销闭包，若目标实例恰好已撤销则直接中止，绝不写入 dynamicToolGen 或 agentBridge。
	if !rt.registerLeaseCleanupUnique(pid, instanceGen, "tools.sync", func() {
		rt.restoreStaticToolsForInstance(pid, instanceGen)
	}) {
		return
	}

	cloned := cloneRuntimeToolDefs(tools)
	rt.mu.Lock()
	if rt.dynamicToolGen == nil {
		rt.dynamicToolGen = make(map[string]uint64)
	}
	if rt.dynamicToolSeq == nil {
		rt.dynamicToolSeq = make(map[string]uint64)
	}
	if rt.dynamicToolDefs == nil {
		rt.dynamicToolDefs = make(map[string][]pluginapi.ToolDef)
	}
	rt.dynamicToolGen[pid] = instanceGen
	rt.dynamicToolSeq[pid] = syncSeq
	rt.dynamicToolDefs[pid] = cloned
	br := rt.agentBridge
	rt.mu.Unlock()

	if br != nil {
		br.SyncPluginTools(pid, cloned)
	}
}

func (rt *Runtime) restoreStaticToolsForInstance(pluginID string, stoppedGen uint64) {
	if rt == nil || stoppedGen == 0 {
		return
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return
	}

	// 先在锁外查询宿主最新目录快照，严格避免持 toolsSyncMu 时重入 rt.host 内部锁。
	var (
		stillActive   bool
		entryGen      string
		entryToolDefs []pluginapi.ToolDef
	)
	if rt.host != nil {
		cat := rt.host.List()
		for i := range cat.Plugins {
			if cat.Plugins[i].ID == pid {
				p := cat.Plugins[i]
				stillActive = p.Status == pluginhost.StatusEnabled && !p.UserDisabled
				entryGen = p.Generation
				entryToolDefs = p.ToolDefs
				break
			}
		}
	}

	rt.toolsSyncMu.Lock()
	defer rt.toolsSyncMu.Unlock()

	rt.mu.Lock()
	// 仅当当前动态工具归属仍精确等于 stoppedGen 时才执行恢复，绝不误删更新代际已推送的动态工具。
	if rt.dynamicToolGen[pid] != stoppedGen {
		rt.mu.Unlock()
		return
	}
	delete(rt.dynamicToolGen, pid)
	delete(rt.dynamicToolSeq, pid)
	delete(rt.dynamicToolDefs, pid)
	br := rt.agentBridge
	cached, hasCached := rt.manifestTools[pid]
	_, runtimeActive := rt.activePlugins[pid]
	rt.mu.Unlock()

	if br == nil {
		return
	}
	if rt.host == nil {
		stillActive = runtimeActive
	}
	if stillActive {
		staticDefs := entryToolDefs
		if hasCached && (rt.host == nil || cached.generation == entryGen) {
			staticDefs = cached.defs
		}
		br.SyncPluginTools(pid, staticDefs)
		return
	}
	br.RemovePluginTools(pid)
}
