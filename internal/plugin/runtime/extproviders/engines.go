// engines.go 实现一等公民智能体引擎注册表 AgentRegistry：统一纳管内置 plume.default-harness
// 与全部外部引擎插件，彻底停止向 providers.Registry 注入假供应商，并提供回合执行/追加/取消转发。
package extproviders

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/llm"
)

// AgentRegistry 是一等公民智能体引擎注册表：统一纳管内置 plume.default-harness 与全部外部引擎插件，
// 维护内存/磁盘指纹缓存、按目录斜杠命令缓存以及回合执行/追加/取消转发。
type AgentRegistry struct {
	invoker EngineInvoker

	mu               sync.RWMutex
	plugins          map[string]*registeredEnginePlugin
	order            []string
	byAgent          map[string]engineTarget
	modelsByAgent    map[string][]llm.ProviderModel
	rawModelsByAgent map[string][]pluginapi.EngineModel
	commandsByAgent  map[string][]pluginapi.EngineSlashCommand
	statusByAgent    map[string]agentRuntimeStatus
	loadedAgents     map[string]bool
	nextGen          uint64
	baseCtx          context.Context
	listTimeout      time.Duration
	cwdCache         *cwdCommandCache
	diskStore        *catalogDiskStore
	goosOverride     string
	envOverride      map[string]string

	fetchMu       sync.Mutex
	inflightFetch map[string]*pluginFetchCall

	changedHub
	cwdChanged changedHub
}

// NewAgentRegistry 构造一等公民智能体引擎注册表（默认自动纳管内置 plume.default-harness）。
func NewAgentRegistry(cfg AgentRegistryConfig) *AgentRegistry {
	timeout := cmp.Or(max(cfg.ListTimeout, 0), defaultEngineModelsTimeout)
	return &AgentRegistry{
		invoker:          cfg.Invoker,
		plugins:          make(map[string]*registeredEnginePlugin),
		byAgent:          make(map[string]engineTarget),
		modelsByAgent:    make(map[string][]llm.ProviderModel),
		rawModelsByAgent: make(map[string][]pluginapi.EngineModel),
		commandsByAgent:  make(map[string][]pluginapi.EngineSlashCommand),
		statusByAgent:    make(map[string]agentRuntimeStatus),
		loadedAgents:     make(map[string]bool),
		baseCtx:          cfg.BaseCtx,
		listTimeout:      timeout,
		cwdCache:         newCWDCommandCache(),
		diskStore:        newCatalogDiskStore(cfg.DataDir),
		inflightFetch:    make(map[string]*pluginFetchCall),
	}
}

// SetDataDir 配置或更新磁盘目录缓存根目录（缓存路径固定为 <DataDir>/plugin-data/_engine-catalog-cache.json）。
func (r *AgentRegistry) SetDataDir(dataDir string) {
	if r != nil && r.diskStore != nil {
		r.diskStore.SetDataDir(dataDir)
	}
}

// SetListTimeout 调整查询单个插件引擎模型列表的超时预算（<= 0 恢复默认 15s）。
func (r *AgentRegistry) SetListTimeout(d time.Duration) {
	if r != nil {
		r.mu.Lock()
		r.listTimeout = cmp.Or(max(d, 0), defaultEngineModelsTimeout)
		r.mu.Unlock()
	}
}

// Generation 返回目录变更与失效的单调递增代际号（每次 SyncPlugin/RemovePlugin/OnProviderChanged/RefreshAll 递增）。
func (r *AgentRegistry) Generation() uint64 {
	if r == nil {
		return 0
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.nextGen
}

// SyncPlugin 同步单个外部插件的引擎声明与缓存指纹元数据；声明与元数据均未变化时返回 changed=false。
func (r *AgentRegistry) SyncPlugin(pluginID string, meta EnginePluginMeta, decls []pluginapi.EngineDecl) (bool, error) {
	if r == nil {
		return false, pluginapi.NewError(pluginapi.CodeProcessExited, "agent registry unavailable")
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return false, pluginapi.NewError(pluginapi.CodeInvalidArgument, "plugin id is required")
	}
	if pid == DefaultHarnessID {
		return false, pluginapi.NewError(pluginapi.CodeInvalidArgument, "builtin default harness cannot be overwritten")
	}
	return r.setPluginState(pid, normalizeEnginePluginMeta(meta), normalizeEngineDecls(decls))
}

// RemovePlugin 停用或注销指定外部插件名下全部引擎，清理内存与磁盘目录缓存。
func (r *AgentRegistry) RemovePlugin(pluginID string) (bool, error) {
	pid := strings.TrimSpace(pluginID)
	if r == nil || pid == "" || pid == DefaultHarnessID {
		return false, nil
	}
	changed, err := r.setPluginState(pid, EnginePluginMeta{}, nil)
	if changed && r.diskStore != nil {
		r.diskStore.DeletePlugin(pid)
	}
	return changed, err
}

func (r *AgentRegistry) setPluginState(pid string, meta EnginePluginMeta, clean []pluginapi.EngineDecl) (bool, error) {
	r.mu.Lock()
	prev, existed := r.plugins[pid]
	if (len(clean) == 0 && !existed) ||
		(len(clean) > 0 && existed && slices.EqualFunc(prev.decls, clean, pluginapi.EngineDecl.Equal) && prev.meta.equal(meta)) {
		r.mu.Unlock()
		return false, nil
	}
	var prevDecls []pluginapi.EngineDecl
	if existed {
		prevDecls = prev.decls
	}
	r.nextGen++
	gen := r.nextGen
	if len(clean) == 0 {
		delete(r.plugins, pid)
		r.order = slices.DeleteFunc(r.order, func(id string) bool { return id == pid })
	} else {
		if !existed {
			r.order = append(r.order, pid)
		}
		r.plugins[pid] = &registeredEnginePlugin{decls: clean, meta: meta, gen: gen}
	}

	idx := make(map[string]engineTarget)
	for _, id := range r.order {
		for _, d := range r.plugins[id].decls {
			if aid := AgentID(id, d.ID); idx[aid] == (engineTarget{}) {
				idx[aid] = engineTarget{pluginID: id, engineID: d.ID}
			}
		}
	}
	r.byAgent = idx
	pruneAgentMapsLocked(r, pid, idx)
	prefixes := agentPrefixesFromDecls(pid, prevDecls, clean)
	cache := r.cwdCache
	r.mu.Unlock()

	cache.invalidatePrefixes(prefixes)
	return true, nil
}

func pruneAgentMapsLocked(r *AgentRegistry, changedPID string, valid map[string]engineTarget) {
	drop := func(k string) bool {
		tgt, ok := valid[k]
		return !ok || tgt.pluginID == changedPID
	}
	maps.DeleteFunc(r.modelsByAgent, func(k string, _ []llm.ProviderModel) bool { return drop(k) })
	maps.DeleteFunc(r.rawModelsByAgent, func(k string, _ []pluginapi.EngineModel) bool { return drop(k) })
	maps.DeleteFunc(r.commandsByAgent, func(k string, _ []pluginapi.EngineSlashCommand) bool { return drop(k) })
	maps.DeleteFunc(r.statusByAgent, func(k string, _ agentRuntimeStatus) bool { return drop(k) })
	maps.DeleteFunc(r.loadedAgents, func(k string, _ bool) bool { return drop(k) })
}

// ListAgents 按确定顺序返回全部已注册智能体引擎快照（内置 plume.default-harness 始终排在首位）。
func (r *AgentRegistry) ListAgents() []AgentInfo {
	out := []AgentInfo{builtinDefaultAgent()}
	if r == nil {
		return out
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, pid := range r.order {
		plug := r.plugins[pid]
		for _, d := range plug.decls {
			out = append(out, r.buildExternalAgentInfoLocked(pid, plug.meta.Version, d))
		}
	}
	return out
}

// AgentsByPlugin 在单次读锁内按 PluginID 分组返回全部已注册外部智能体引擎快照（跳过内置默认代理）。
func (r *AgentRegistry) AgentsByPlugin() map[string][]AgentInfo {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.order) == 0 {
		return nil
	}
	out := make(map[string][]AgentInfo, len(r.order))
	for _, pid := range r.order {
		plug := r.plugins[pid]
		if plug == nil || len(plug.decls) == 0 {
			continue
		}
		list := make([]AgentInfo, 0, len(plug.decls))
		for _, d := range plug.decls {
			list = append(list, r.buildExternalAgentInfoLocked(pid, plug.meta.Version, d))
		}
		out[pid] = list
	}
	return out
}

// FindAgent 按规范 AgentID 查询内置或外部智能体引擎快照。
func (r *AgentRegistry) FindAgent(agentID string) (AgentInfo, bool) {
	id := strings.TrimSpace(agentID)
	if id == "" {
		return AgentInfo{}, false
	}
	if id == DefaultHarnessID {
		return builtinDefaultAgent(), true
	}
	if r == nil {
		return AgentInfo{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	tgt, ok := r.byAgent[id]
	if !ok {
		return AgentInfo{}, false
	}
	plug := r.plugins[tgt.pluginID]
	if plug == nil {
		return AgentInfo{}, false
	}
	for _, d := range plug.decls {
		if d.ID == tgt.engineID {
			return r.buildExternalAgentInfoLocked(tgt.pluginID, plug.meta.Version, d), true
		}
	}
	return AgentInfo{}, false
}

func (r *AgentRegistry) buildExternalAgentInfoLocked(pid, version string, d pluginapi.EngineDecl) AgentInfo {
	aid := AgentID(pid, d.ID)
	mode := d.EffectiveModelMode()
	models := r.modelsByAgent[aid]
	st := r.statusByAgent[aid]
	status := st.status
	if status == "" {
		switch {
		case mode == pluginapi.EngineModelModeHostModels || len(models) > 0:
			status = AgentStatusReady
		case st.lastErr != "":
			status = AgentStatusError
		default:
			status = AgentStatusIdle
		}
	}
	return AgentInfo{
		ID:           aid,
		PluginID:     pid,
		EngineID:     d.ID,
		Builtin:      false,
		DisplayName:  cmp.Or(d.DisplayName, d.ID),
		Description:  d.Description,
		Icon:         d.Icon,
		ModelMode:    mode,
		Capabilities: d.Capabilities,
		NativeTools:  slices.Clone(d.NativeTools),
		Version:      version,
		Status:       status,
		ModelCount:   len(models),
		FromCache:    st.fromCache,
		LastError:    st.lastErr,
	}
}

// ResolveProvider 按规范 AgentID 将外部引擎解析为精确的 (pluginID, engineID)。
func (r *AgentRegistry) ResolveProvider(agentID string) (pluginID, engineID string, ok bool) {
	if r == nil {
		return "", "", false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if tgt, exists := r.byAgent[strings.TrimSpace(agentID)]; exists {
		return tgt.pluginID, tgt.engineID, true
	}
	return "", "", false
}

// OnProviderChanged 响应插件推送的 provider.changed 通知，失效对应插件的内存/磁盘/目录命令缓存并派发宿主变更回调。
func (r *AgentRegistry) OnProviderChanged(pluginID string) {
	pid := strings.TrimSpace(pluginID)
	if r == nil || pid == "" {
		return
	}
	r.mu.Lock()
	plug, ok := r.plugins[pid]
	if !ok {
		r.mu.Unlock()
		return
	}
	r.nextGen++
	plug.gen = r.nextGen
	for _, d := range plug.decls {
		aid := AgentID(pid, d.ID)
		delete(r.loadedAgents, aid)
		delete(r.modelsByAgent, aid)
		delete(r.rawModelsByAgent, aid)
		delete(r.commandsByAgent, aid)
		delete(r.statusByAgent, aid)
	}
	prefixes := agentPrefixesFromDecls(pid, plug.decls)
	cache, store := r.cwdCache, r.diskStore
	r.mu.Unlock()

	cache.invalidatePrefixes(prefixes)
	store.DeletePlugin(pid)
	r.emit(pid)
}

// RefreshAll 清空全部外部引擎缓存并重新探测模型目录，向所有已注册外部引擎插件派发变更通知。
func (r *AgentRegistry) RefreshAll() []string {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	pids := slices.Clone(r.order)
	for _, pid := range pids {
		r.nextGen++
		r.plugins[pid].gen = r.nextGen
	}
	clear(r.loadedAgents)
	clear(r.modelsByAgent)
	clear(r.rawModelsByAgent)
	clear(r.commandsByAgent)
	clear(r.statusByAgent)
	cache, store := r.cwdCache, r.diskStore
	r.mu.Unlock()

	if len(pids) == 0 {
		return nil
	}
	cache.invalidateAll()
	store.DeleteAll()
	_ = r.AllEngineModels()
	for _, pid := range pids {
		r.emit(pid)
	}
	return pids
}

// RunTurn 将外部引擎流式回合请求转发至执行后端。
func (r *AgentRegistry) RunTurn(
	ctx context.Context,
	pluginID string,
	req pluginapi.EngineTurnRequest,
	onEvent func(pluginapi.EngineTurnEvent),
) (pluginapi.EngineTurnResult, error) {
	callCtx, pid, err := r.prepareCall(ctx, pluginID)
	if err != nil {
		return pluginapi.EngineTurnResult{}, err
	}
	return r.invoker.StartEngineTurn(callCtx, pid, req, onEvent)
}

// SteerTurn 向运行中的外部引擎回合追加指令。
func (r *AgentRegistry) SteerTurn(ctx context.Context, pluginID string, req pluginapi.EngineTurnSteerRequest) (pluginapi.EngineTurnSteerResponse, error) {
	callCtx, pid, err := r.prepareCall(ctx, pluginID)
	if err != nil {
		return pluginapi.EngineTurnSteerResponse{}, err
	}
	return r.invoker.SteerEngineTurn(callCtx, pid, req)
}

// CancelTurn 请求中止指定插件的活跃引擎回合。
func (r *AgentRegistry) CancelTurn(pluginID string, body pluginapi.EngineTurnCancelBody) error {
	_, pid, err := r.prepareCall(nil, pluginID)
	if err != nil {
		return err
	}
	return r.invoker.CancelEngineTurn(pid, body)
}

func (r *AgentRegistry) prepareCall(ctx context.Context, pluginID string) (context.Context, string, error) {
	if r == nil || r.invoker == nil {
		return nil, "", pluginapi.NewError(pluginapi.CodeProcessExited, "engine invoker unavailable")
	}
	if pid := strings.TrimSpace(pluginID); pid != "" {
		return cmp.Or(ctx, context.Background()), pid, nil
	}
	return nil, "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "plugin id is required")
}
