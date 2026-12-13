// Package services 实现跨插件命名服务注册表、依赖有向图（DAG）拓扑状态机与 service.call 调用路由器。
// graph.go 负责命名服务归属解析、环形依赖检测、拓扑激活/逆拓扑重启规划与并发安全查询接口。
package services

import (
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// PluginSpec 描述参与命名服务拓扑计算的单个插件启用状态、安装代际及其 provides/inject 声明。
type PluginSpec struct {
	PluginID   string
	Generation string
	Enabled    bool
	Provides   []pluginapi.ServiceDecl
	Inject     []string
}

// ServiceConflict 描述同名命名服务被多个启用插件声明时的裁决快照。
type ServiceConflict struct {
	Service        string   // 发生冲突的命名服务名称
	WinnerPluginID string   // 按字典序胜出并实际提供服务的插件 ID
	Claimants      []string // 全部声明该服务的启用插件 ID（升序，首项即 WinnerPluginID）
}

// TransitionPlan 记录单次 Reconcile 后的服务依赖状态迁移计划与冲突诊断。
type TransitionPlan struct {
	WaitingDeps  map[string][]string // 缺失服务或提供方未就绪的插件 -> 缺失服务名列表（对应 StateWaitingDeps）
	Ready        []string            // 全部 inject 就绪、可激活的插件 ID（拓扑激活序：提供方在前）
	RestartOrder []string            // 提供方替换/变更/停用/删除时受影响的依赖方插件（拓扑逆序：外层消费方在前）
	CycleErrors  map[string]string   // 环形依赖拒绝参与激活的插件 ID -> 环路说明
	Conflicts    map[string]string   // 同名服务冲突诊断（保留字典序最小提供方，不静默覆盖）
}

type serviceBinding struct {
	pluginID   string
	generation string
	decl       pluginapi.ServiceDecl
}

type normalizedSpec struct {
	generation string
	provides   []pluginapi.ServiceDecl
	inject     []string
}

// Registry 维护跨插件命名服务归属与依赖有向图（DAG）状态机，所有公开方法并发安全。
type Registry struct {
	mu           sync.RWMutex
	services     map[string]serviceBinding // 就绪 serviceName -> 提供方绑定
	readyOrder   []string                  // 就绪插件的拓扑激活序（逆扫即严格拓扑逆序）
	svcConsumers map[string][]string       // serviceName -> 直接注入该服务的就绪插件 ID
	consumers    map[string][]string       // 就绪提供方 ID -> 直接消费它的就绪插件 ID
	missingDeps  map[string][]string       // 等待依赖插件 ID -> 缺失或未就绪服务名列表（已排序）
	conflicts    []ServiceConflict         // 当前生效的同名服务冲突列表（按服务名升序）
}

// NewRegistry 构造空的跨插件命名服务注册表。
func NewRegistry() *Registry { return &Registry{} }

// Reconcile 根据最新插件声明重算服务归属、环路检测、拓扑激活序、等待依赖集合与受影响重启逆序。
func (r *Registry) Reconcile(specs []PluginSpec) TransitionPlan {
	if r == nil {
		return TransitionPlan{WaitingDeps: map[string][]string{}, CycleErrors: map[string]string{}, Conflicts: map[string]string{}}
	}
	enabledIDs, specByID := normalizeSpecs(specs)
	providers, depEdges, hasMissing, conflicts, conflictList := resolveProvidersAndEdges(enabledIDs, specByID)
	cycleErrors := detectCycles(enabledIDs, depEdges)
	readyOrder, waitingDeps := resolveReadyAndWaiting(enabledIDs, specByID, providers, depEdges, hasMissing, cycleErrors)

	nextServices := make(map[string]serviceBinding)
	nextSvcConsumers := make(map[string][]string)
	nextConsumers := make(map[string][]string, len(readyOrder))
	for _, id := range readyOrder {
		sp := specByID[id]
		for _, svc := range sp.inject {
			nextSvcConsumers[svc] = append(nextSvcConsumers[svc], id)
		}
		for _, prov := range depEdges[id] {
			nextConsumers[prov] = append(nextConsumers[prov], id)
		}
		for _, decl := range sp.provides {
			// 仅允许冲突裁决胜出的提供方发布该服务，避免未胜出插件静默接管。
			if bind := providers[decl.Name]; bind.pluginID == id {
				nextServices[decl.Name] = bind
			}
		}
	}

	r.mu.Lock()
	var restartSeeds []string
	for svc, oldBind := range r.services {
		if newBind, ok := nextServices[svc]; !ok || newBind.pluginID != oldBind.pluginID || newBind.decl != oldBind.decl || newBind.generation != oldBind.generation {
			restartSeeds = append(restartSeeds, r.svcConsumers[svc]...)
		}
	}
	restartOrder := reverseDependentOrder(r.readyOrder, restartSeeds, r.consumers, specByID)
	r.services = nextServices
	r.readyOrder = readyOrder
	r.svcConsumers = nextSvcConsumers
	r.consumers = nextConsumers
	r.missingDeps = waitingDeps
	r.conflicts = conflictList
	r.mu.Unlock()

	planWaiting := make(map[string][]string, len(waitingDeps))
	for id, deps := range waitingDeps {
		planWaiting[id] = slices.Clone(deps)
	}
	return TransitionPlan{
		WaitingDeps:  planWaiting,
		Ready:        slices.Clone(readyOrder),
		RestartOrder: restartOrder,
		CycleErrors:  cycleErrors,
		Conflicts:    conflicts,
	}
}

// ProviderOf 查询指定命名服务当前的就绪提供方插件 ID 与服务声明。
func (r *Registry) ProviderOf(serviceName string) (pluginID string, decl pluginapi.ServiceDecl, ok bool) {
	if r == nil || serviceName == "" {
		return "", pluginapi.ServiceDecl{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	bind, exists := r.services[serviceName]
	return bind.pluginID, bind.decl, exists
}

// DependentsOf 返回直接与传递依赖 pluginID 所提供服务的就绪插件 ID 列表（按拓扑逆序，外层消费方在前）。
func (r *Registry) DependentsOf(pluginID string) []string {
	if r == nil || pluginID == "" {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return reverseDependentOrder(r.readyOrder, r.consumers[pluginID], r.consumers, nil)
}

// MissingDeps 返回指定插件当前缺失或提供方尚未就绪的服务名列表只读副本。
func (r *Registry) MissingDeps(pluginID string) []string {
	if r == nil || pluginID == "" {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Clone(r.missingDeps[pluginID])
}

// Conflicts 返回当前生效的同名命名服务冲突只读快照副本（按服务名升序）。
func (r *Registry) Conflicts() []ServiceConflict {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.conflicts) == 0 {
		return nil
	}
	out := make([]ServiceConflict, len(r.conflicts))
	for i, c := range r.conflicts {
		out[i] = ServiceConflict{
			Service:        c.Service,
			WinnerPluginID: c.WinnerPluginID,
			Claimants:      slices.Clone(c.Claimants),
		}
	}
	return out
}

// Snapshot 返回当前就绪命名服务到提供方插件 ID 的只读快照副本。
func (r *Registry) Snapshot() map[string]string {
	if r == nil {
		return make(map[string]string)
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]string, len(r.services))
	for svc, bind := range r.services {
		out[svc] = bind.pluginID
	}
	return out
}

func normalizeSpecs(specs []PluginSpec) ([]string, map[string]normalizedSpec) {
	latest := make(map[string]PluginSpec, len(specs))
	for _, sp := range specs {
		if id := strings.TrimSpace(sp.PluginID); id != "" {
			latest[id] = sp
		}
	}

	enabledIDs := make([]string, 0, len(latest))
	specByID := make(map[string]normalizedSpec, len(latest))
	for id, sp := range latest {
		if !sp.Enabled {
			continue
		}
		enabledIDs = append(enabledIDs, id)
		var provides []pluginapi.ServiceDecl
		seenProv := make(map[string]bool, len(sp.Provides))
		for _, d := range sp.Provides {
			if name := strings.TrimSpace(d.Name); name != "" && !seenProv[name] {
				seenProv[name] = true
				d.Name = name
				provides = append(provides, d)
			}
		}
		var inject []string
		for _, raw := range sp.Inject {
			if name := strings.TrimSpace(raw); name != "" {
				inject = append(inject, name)
			}
		}
		slices.Sort(inject)
		specByID[id] = normalizedSpec{generation: strings.TrimSpace(sp.Generation), provides: provides, inject: slices.Compact(inject)}
	}
	slices.Sort(enabledIDs)
	return enabledIDs, specByID
}

func resolveProvidersAndEdges(
	enabledIDs []string,
	specByID map[string]normalizedSpec,
) (
	map[string]serviceBinding,
	map[string][]string,
	map[string]bool,
	map[string]string,
	[]ServiceConflict,
) {
	providers := make(map[string]serviceBinding)
	claimants := make(map[string][]string)
	// enabledIDs 已按字典序升序排列，同名服务冲突时保留字典序最小提供方并报冲突诊断。
	for _, id := range enabledIDs {
		for _, decl := range specByID[id].provides {
			if _, exists := providers[decl.Name]; !exists {
				providers[decl.Name] = serviceBinding{pluginID: id, generation: specByID[id].generation, decl: decl}
			}
			claimants[decl.Name] = append(claimants[decl.Name], id)
		}
	}

	conflicts := make(map[string]string)
	var conflictList []ServiceConflict
	for svc, list := range claimants {
		if len(list) > 1 {
			conflicts[svc] = fmt.Sprintf("service %q claimed by multiple plugins [%s]; keeping provider %q", svc, strings.Join(list, ", "), list[0])
			conflictList = append(conflictList, ServiceConflict{
				Service:        svc,
				WinnerPluginID: list[0],
				Claimants:      slices.Clone(list),
			})
		}
	}
	slices.SortFunc(conflictList, func(a, b ServiceConflict) int {
		return strings.Compare(a.Service, b.Service)
	})

	edges := make(map[string][]string, len(enabledIDs))
	hasMissing := make(map[string]bool)
	for _, id := range enabledIDs {
		var targets []string
		for _, svc := range specByID[id].inject {
			if bind, ok := providers[svc]; ok {
				targets = append(targets, bind.pluginID)
			} else {
				hasMissing[id] = true
			}
		}
		if len(targets) > 0 {
			slices.Sort(targets)
			edges[id] = slices.Compact(targets)
		}
	}
	return providers, edges, hasMissing, conflicts, conflictList
}

// detectCycles 使用 DFS 三态强连通分量检测识别全部成环插件节点，并生成最短环路诊断。
func detectCycles(enabledIDs []string, depEdges map[string][]string) map[string]string {
	indices := make(map[string]int, len(enabledIDs)) // 0=白(未访问), >0 且 onStack=灰(栈上), >0 且 !onStack=黑(已完成)
	lowlink := make(map[string]int, len(enabledIDs))
	onStack := make(map[string]bool, len(enabledIDs))
	cycleErrors := make(map[string]string)
	var stack []string
	nextIdx := 0

	var dfs func(u string)
	dfs = func(u string) {
		nextIdx++
		indices[u], lowlink[u], onStack[u] = nextIdx, nextIdx, true
		stack = append(stack, u)
		for _, v := range depEdges[u] {
			if indices[v] == 0 {
				dfs(v)
				lowlink[u] = min(lowlink[u], lowlink[v])
			} else if onStack[v] {
				lowlink[u] = min(lowlink[u], indices[v])
			}
		}
		if lowlink[u] != indices[u] {
			return
		}
		idx := len(stack) - 1
		for stack[idx] != u {
			onStack[stack[idx]] = false
			idx--
		}
		onStack[u] = false
		comp := slices.Clone(stack[idx:])
		stack = stack[:idx]
		if len(comp) == 1 && !slices.Contains(depEdges[u], u) {
			return
		}
		inComp := make(map[string]bool, len(comp))
		for _, n := range comp {
			inComp[n] = true
		}
		for _, n := range comp {
			cycleErrors[n] = "dependency cycle: " + strings.Join(findShortestCycle(n, depEdges, inComp), " -> ")
		}
	}
	for _, id := range enabledIDs {
		if indices[id] == 0 {
			dfs(id)
		}
	}
	return cycleErrors
}

func findShortestCycle(start string, depEdges map[string][]string, inComp map[string]bool) []string {
	parent := make(map[string]string, len(inComp))
	queue := []string{start}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, nxt := range depEdges[cur] {
			if !inComp[nxt] {
				continue
			}
			if nxt == start {
				path := []string{start}
				for p := cur; p != start; p = parent[p] {
					path = append(path, p)
				}
				path = append(path, start)
				slices.Reverse(path)
				return path
			}
			if _, seen := parent[nxt]; !seen {
				parent[nxt] = cur
				queue = append(queue, nxt)
			}
		}
	}
	return []string{start, start}
}

func resolveReadyAndWaiting(
	enabledIDs []string,
	specByID map[string]normalizedSpec,
	providers map[string]serviceBinding,
	depEdges map[string][]string,
	hasMissing map[string]bool,
	cycleErrors map[string]string,
) ([]string, map[string][]string) {
	inDeg := make(map[string]int, len(enabledIDs))
	allConsumers := make(map[string][]string)
	var queue []string

	for _, id := range enabledIDs {
		if cycleErrors[id] != "" {
			continue
		}
		for _, prov := range depEdges[id] {
			inDeg[id]++
			if cycleErrors[prov] == "" {
				allConsumers[prov] = append(allConsumers[prov], id)
			}
		}
		// 缺失提供方永远不会出队，额外递增入度可阻断自身与下游消费方进入就绪。
		if hasMissing[id] {
			inDeg[id]++
		}
		if inDeg[id] == 0 {
			queue = append(queue, id)
		}
	}

	var readyOrder []string
	readySet := make(map[string]bool, len(enabledIDs))
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		readySet[cur] = true
		readyOrder = append(readyOrder, cur)
		for _, nxt := range allConsumers[cur] {
			if inDeg[nxt]--; inDeg[nxt] == 0 {
				idx, _ := slices.BinarySearch(queue, nxt)
				queue = slices.Insert(queue, idx, nxt)
			}
		}
	}

	waitingDeps := make(map[string][]string)
	for _, id := range enabledIDs {
		if cycleErrors[id] != "" || readySet[id] {
			continue
		}
		for _, svc := range specByID[id].inject {
			if bind, ok := providers[svc]; !ok || !readySet[bind.pluginID] {
				waitingDeps[id] = append(waitingDeps[id], svc)
			}
		}
	}
	return readyOrder, waitingDeps
}

func reverseDependentOrder(readyOrder, seeds []string, consumers map[string][]string, enabled map[string]normalizedSpec) []string {
	if len(seeds) == 0 {
		return nil
	}
	affected := make(map[string]bool, len(seeds))
	queue := slices.Clone(seeds)
	for _, s := range queue {
		affected[s] = true
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, c := range consumers[cur] {
			if !affected[c] {
				affected[c] = true
				queue = append(queue, c)
			}
		}
	}
	var out []string
	for i := len(readyOrder) - 1; i >= 0; i-- {
		id := readyOrder[i]
		if _, ok := enabled[id]; affected[id] && (enabled == nil || ok) {
			out = append(out, id)
		}
	}
	return out
}
