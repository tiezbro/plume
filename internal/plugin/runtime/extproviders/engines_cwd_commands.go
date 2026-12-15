// engines_cwd_commands.go 为 AgentRegistry 提供按工作目录分桶的单飞异步斜杠命令缓存，避免 UI 线程阻塞并支持项目级 skills。
package extproviders

import (
	"cmp"
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const (
	cwdCommandsCacheTTL     = 60 * time.Second
	cwdCommandsFailCooldown = 15 * time.Second
	maxCWDCommandBuckets    = 32
	cwdCommandsFetchLimit   = 6 * time.Second
)

type engineFeatureChecker interface {
	PluginHasFeature(pluginID, feature string) (supported, known bool)
}

type cwdCommandEntry struct {
	cmds          []pluginapi.EngineSlashCommand
	fetchedAt     time.Time
	failed        bool
	cooldownUntil time.Time
}

type cwdCommandCache struct {
	mu          sync.Mutex
	gen         uint64
	entries     map[string]cwdCommandEntry
	inflight    map[string]bool
	unsupported map[string]bool
}

func newCWDCommandCache() *cwdCommandCache {
	return &cwdCommandCache{
		entries:     make(map[string]cwdCommandEntry),
		inflight:    make(map[string]bool),
		unsupported: make(map[string]bool),
	}
}

func (c *cwdCommandCache) invalidateAll() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.gen++
	clear(c.entries)
	clear(c.unsupported)
	c.mu.Unlock()
}

func (c *cwdCommandCache) invalidatePrefixes(prefixes []string) {
	if c == nil || len(prefixes) == 0 {
		return
	}
	c.mu.Lock()
	c.gen++
	for k := range c.entries {
		for _, pfx := range prefixes {
			if strings.HasPrefix(k, pfx) {
				delete(c.entries, k)
				break
			}
		}
	}
	for aid := range c.unsupported {
		for _, pfx := range prefixes {
			if aid+"\x00" == pfx {
				delete(c.unsupported, aid)
				break
			}
		}
	}
	c.mu.Unlock()
}

func (c *cwdCommandCache) storeEntry(key string, cmds []pluginapi.EngineSlashCommand) {
	if c == nil || key == "" {
		return
	}
	c.mu.Lock()
	evictOldestCWDBucketLocked(c.entries, key)
	c.entries[key] = cwdCommandEntry{cmds: slices.Clone(cmds), fetchedAt: time.Now()}
	c.mu.Unlock()
}

// SetBaseContext 绑定应用生命周期上下文，确保后台 CWD 命令拉取协程在关停时能及时取消。
func (r *AgentRegistry) SetBaseContext(ctx context.Context) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.baseCtx = ctx
	r.mu.Unlock()
}

// OnCWDCommandsChanged 注册按目录斜杠命令后台刷新完成后的轻量重绘回调。
func (r *AgentRegistry) OnCWDCommandsChanged(fn func(pluginID string)) {
	if r == nil {
		return
	}
	r.cwdChanged.OnChanged(fn)
}

func (r *AgentRegistry) baseContext() context.Context {
	r.mu.RLock()
	ctx := r.baseCtx
	r.mu.RUnlock()
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

func (r *AgentRegistry) hasAgent(agentID string) bool {
	r.mu.RLock()
	_, ok := r.byAgent[agentID]
	r.mu.RUnlock()
	return ok
}

func agentPrefixesFromDecls(pid string, decls ...[]pluginapi.EngineDecl) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, list := range decls {
		for _, d := range list {
			pfx := AgentID(pid, d.ID) + "\x00"
			if _, dup := seen[pfx]; !dup {
				seen[pfx] = struct{}{}
				out = append(out, pfx)
			}
		}
	}
	return out
}

func normalizeCWDKey(raw string) (clean, bucketKey string) {
	clean = filepath.Clean(strings.TrimSpace(raw))
	bucketKey = clean
	if runtime.GOOS == "windows" {
		bucketKey = strings.ToLower(clean)
	}
	return clean, bucketKey
}

// CommandLookupCWD 按引擎就绪态与 CWDCommands 能力返回查询斜杠命令应透传的工作目录；
// 未就绪或不支持按目录探测命令时返回空串，避免设置页与面板并发触发无意义 CWD RPC。
func (a AgentInfo) CommandLookupCWD(cwd string) string {
	if a.Status != AgentStatusReady || !a.Capabilities.CWDCommands {
		return ""
	}
	return cwd
}

// SlashCommands 返回指定 Agent 在目标工作目录下的斜杠命令快照；内置默认代理返回 nil。
// 命中有效缓存立即返回；未命中或过期且引擎已声明 CWDCommands 并处于就绪态时后台单飞调用 engine.models(cwd) 刷新，
// 当前帧非阻塞返回已有快照或全局命令。
func (r *AgentRegistry) SlashCommands(agentID, cwd string) []pluginapi.EngineSlashCommand {
	if r == nil {
		return nil
	}
	pid, decl, ok := r.lookupExternalEngineDecl(agentID)
	if !ok {
		return nil
	}
	if !decl.Capabilities.CWDCommands || strings.TrimSpace(cwd) == "" || !r.isExternalEngineReadyForCWD(pid, decl) {
		return r.globalCommandsForTarget(pid, decl.ID)
	}
	return r.commandsForTarget(pid, decl.ID, cwd)
}

func (r *AgentRegistry) isExternalEngineReadyForCWD(pid string, decl pluginapi.EngineDecl) bool {
	aid := AgentID(pid, decl.ID)
	if !r.isAgentLoaded(aid) {
		r.tryHydratePluginFromDisk(pid, aid)
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.buildExternalAgentInfoLocked(pid, "", decl).Status == AgentStatusReady
}

func (r *AgentRegistry) globalCommandsForTarget(pid, eid string) []pluginapi.EngineSlashCommand {
	aid := AgentID(pid, eid)
	if !r.isAgentLoaded(aid) {
		r.tryHydratePluginFromDisk(pid, aid)
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Clone(r.commandsByAgent[aid])
}

func (r *AgentRegistry) commandsForTarget(pid, eid, cwd string) []pluginapi.EngineSlashCommand {
	if strings.TrimSpace(cwd) == "" {
		return r.globalCommandsForTarget(pid, eid)
	}
	if fc, hasFC := r.invoker.(engineFeatureChecker); hasFC {
		if supported, known := fc.PluginHasFeature(pid, pluginapi.FeatureEngineExtV1); known && !supported {
			return r.globalCommandsForTarget(pid, eid)
		}
	}
	cleanCWD, normKey := normalizeCWDKey(cwd)
	aid := AgentID(pid, eid)
	key := aid + "\x00" + normKey

	r.mu.RLock()
	cache := r.cwdCache
	r.mu.RUnlock()
	if cache == nil {
		return r.globalCommandsForTarget(pid, eid)
	}

	now := time.Now()
	cache.mu.Lock()
	if cache.unsupported[aid] {
		cache.mu.Unlock()
		return r.globalCommandsForTarget(pid, eid)
	}
	entry, has := cache.entries[key]
	inCooldown := has && entry.failed && now.Before(entry.cooldownUntil)
	fresh := has && !entry.failed && now.Sub(entry.fetchedAt) < cwdCommandsCacheTTL
	shouldFetch := !fresh && !inCooldown && !cache.inflight[key]
	startGen := cache.gen
	if shouldFetch {
		cache.inflight[key] = true
	}
	var cached []pluginapi.EngineSlashCommand
	hasValid := has && !entry.failed
	if hasValid {
		cached = slices.Clone(entry.cmds)
	}
	cache.mu.Unlock()

	if shouldFetch {
		go r.fetchCWDCommands(pid, eid, aid, cleanCWD, key, startGen, cache)
	}
	if hasValid {
		return cached
	}
	return r.globalCommandsForTarget(pid, eid)
}

func (r *AgentRegistry) fetchCWDCommands(pid, eid, aid, cleanCWD, key string, startGen uint64, cache *cwdCommandCache) {
	defer func() {
		cache.mu.Lock()
		delete(cache.inflight, key)
		cache.mu.Unlock()
	}()
	base := r.baseContext()
	if base.Err() != nil {
		return
	}
	callBase, normPID, err := r.prepareCall(base, pid)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(callBase, cwdCommandsFetchLimit)
	defer cancel()
	resp, err := r.invoker.ListEngineModels(ctx, normPID, pluginapi.EngineModelsRequest{EngineID: eid, CWD: cleanCWD})
	if err != nil {
		if base.Err() != nil {
			return
		}
		var perr *pluginapi.Error
		unsupported := errors.As(err, &perr) && perr.Code == pluginapi.CodeInvalidArgument
		now := time.Now()
		cache.mu.Lock()
		if cache.gen == startGen {
			if unsupported {
				cache.unsupported[aid] = true
			} else if cur, exists := cache.entries[key]; !exists || cur.failed {
				evictOldestCWDBucketLocked(cache.entries, key)
				cache.entries[key] = cwdCommandEntry{failed: true, fetchedAt: now, cooldownUntil: now.Add(cwdCommandsFailCooldown)}
			}
		}
		cache.mu.Unlock()
		return
	}
	cmds := normalizeEngineSlashCommands(resp.Commands, eid)
	cache.mu.Lock()
	if cache.gen != startGen || !r.hasAgent(aid) {
		cache.mu.Unlock()
		return
	}
	evictOldestCWDBucketLocked(cache.entries, key)
	cache.entries[key] = cwdCommandEntry{cmds: cmds, fetchedAt: time.Now()}
	cache.mu.Unlock()
	r.cwdChanged.emit(normPID)
}

func evictOldestCWDBucketLocked(entries map[string]cwdCommandEntry, keepKey string) {
	if len(entries) < maxCWDCommandBuckets {
		return
	}
	if _, exists := entries[keepKey]; exists {
		return
	}
	oldestKey := ""
	var oldestAt time.Time
	for k, v := range entries {
		if oldestKey == "" || v.fetchedAt.Before(oldestAt) {
			oldestKey, oldestAt = k, v.fetchedAt
		}
	}
	if oldestKey != "" {
		delete(entries, oldestKey)
	}
}

func normalizeEngineSlashCommands(raw []pluginapi.EngineSlashCommand, defaultEngineID string) []pluginapi.EngineSlashCommand {
	seen := make(map[string]bool, len(raw))
	out := make([]pluginapi.EngineSlashCommand, 0, min(len(raw), pluginapi.MaxEngineSlashCommands))
	for _, c := range raw {
		eid := cmp.Or(strings.TrimSpace(c.EngineID), defaultEngineID)
		name := strings.TrimPrefix(strings.TrimSpace(c.Name), "/")
		if eid == "" || name == "" || (defaultEngineID != "" && eid != defaultEngineID) {
			continue
		}
		k := strings.ToLower(name)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, pluginapi.EngineSlashCommand{
			EngineID:     eid,
			Name:         name,
			Description:  strings.TrimSpace(c.Description),
			ArgumentHint: strings.TrimSpace(c.ArgumentHint),
		})
		if len(out) >= pluginapi.MaxEngineSlashCommands {
			break
		}
	}
	return out
}

func slugifyEnginePart(raw, fallback string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if b.Len() > 0 && !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	return cmp.Or(strings.Trim(b.String(), "-"), fallback)
}
