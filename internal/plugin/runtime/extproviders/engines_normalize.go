// engines_normalize.go 实现 AgentRegistry 的目录应用、状态落账、缓存指纹组装与声明/模型规范化辅助函数。
package extproviders

import (
	"cmp"
	"runtime"
	"slices"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/llm"
)

func (r *AgentRegistry) applyCatalogLocked(
	pid string,
	decls []pluginapi.EngineDecl,
	rawByEngine map[string][]pluginapi.EngineModel,
	provByEngine map[string][]llm.ProviderModel,
	cmdsByEngine map[string][]pluginapi.EngineSlashCommand,
	fromCache bool,
) {
	for _, decl := range decls {
		aid := AgentID(pid, decl.ID)
		delete(r.commandsByAgent, aid)
		if cmds := cmdsByEngine[decl.ID]; len(cmds) > 0 {
			r.commandsByAgent[aid] = cmds
		}
		if models := provByEngine[decl.ID]; len(models) > 0 {
			r.modelsByAgent[aid] = models
			r.rawModelsByAgent[aid] = rawByEngine[decl.ID]
			r.statusByAgent[aid] = agentRuntimeStatus{status: AgentStatusReady, fromCache: fromCache}
			r.loadedAgents[aid] = true
		} else if !fromCache {
			delete(r.modelsByAgent, aid)
			delete(r.rawModelsByAgent, aid)
			delete(r.loadedAgents, aid)
			if decl.EffectiveModelMode() == pluginapi.EngineModelModeHostModels {
				r.statusByAgent[aid] = agentRuntimeStatus{status: AgentStatusReady}
			} else {
				r.statusByAgent[aid] = agentRuntimeStatus{status: AgentStatusIdle}
			}
		}
	}
	if len(provByEngine) > 0 {
		// 因为单插件可声明多个引擎槽位（部分 CLI 未安装时返回 0 模型），
		// 所以只要整插件返回了有效目录就记录本代际 catalogGen，避免空槽位反复击穿内存与磁盘缓存。
		if cur := r.plugins[pid]; cur != nil {
			cur.catalogGen = cur.gen
		}
	}
}

func (r *AgentRegistry) recordPluginError(pid string, startGen uint64, err error) {
	msg := strings.TrimSpace(err.Error())
	r.mu.Lock()
	if cur := r.plugins[pid]; cur != nil && cur.gen == startGen {
		for _, d := range cur.decls {
			if d.EffectiveModelMode() == pluginapi.EngineModelModeHostModels {
				continue
			}
			r.statusByAgent[AgentID(pid, d.ID)] = agentRuntimeStatus{status: AgentStatusError, lastErr: msg}
		}
	}
	r.mu.Unlock()
}

func (r *AgentRegistry) recordAgentError(pid, engineID string, err error) {
	msg := strings.TrimSpace(err.Error())
	r.mu.Lock()
	if cur := r.plugins[pid]; cur != nil && hasEngineDecl(cur.decls, engineID) {
		r.statusByAgent[AgentID(pid, engineID)] = agentRuntimeStatus{status: AgentStatusError, lastErr: msg}
	}
	r.mu.Unlock()
}

func (r *AgentRegistry) pluginFingerprint(pid string, meta EnginePluginMeta) engineCatalogFingerprint {
	r.mu.RLock()
	goos := cmp.Or(r.goosOverride, runtime.GOOS)
	envOverride := r.envOverride
	r.mu.RUnlock()

	digest := engineCatalogNoBinaryDigest
	if len(meta.Binaries) > 0 {
		digest = computeCLIBinaryStatDigest(meta.Binaries, meta.SearchHints, goos, envOverride)
	}
	return engineCatalogFingerprint{
		PluginID:            pid,
		Version:             meta.Version,
		ManifestSHA256:      meta.ManifestSHA256,
		CLIBinaryStatDigest: digest,
	}
}

func (r *AgentRegistry) collectPluginDiskPayloadLocked(
	pid string,
	decls []pluginapi.EngineDecl,
) (map[string][]pluginapi.EngineModel, map[string][]pluginapi.EngineSlashCommand) {
	models := make(map[string][]pluginapi.EngineModel)
	cmds := make(map[string][]pluginapi.EngineSlashCommand)
	for _, d := range decls {
		aid := AgentID(pid, d.ID)
		if list := r.rawModelsByAgent[aid]; len(list) > 0 {
			models[d.ID] = list
		}
		if list := r.commandsByAgent[aid]; len(list) > 0 {
			cmds[d.ID] = list
		}
	}
	return models, cmds
}

func (r *AgentRegistry) pluginCatalogLoadedLocked(pid string) bool {
	plug := r.plugins[pid]
	return plug != nil && plug.gen > 0 && plug.catalogGen == plug.gen
}

func (r *AgentRegistry) isAgentCatalogReadyLocked(agentID string) bool {
	if r.loadedAgents[agentID] {
		return true
	}
	tgt, ok := r.byAgent[agentID]
	if !ok {
		return false
	}
	return r.pluginCatalogLoadedLocked(tgt.pluginID)
}

func (r *AgentRegistry) isAgentLoaded(agentID string) bool {
	r.mu.RLock()
	ok := r.isAgentCatalogReadyLocked(agentID)
	r.mu.RUnlock()
	return ok
}

func (r *AgentRegistry) pluginNeedsModelLoadLocked(pid string, decls []pluginapi.EngineDecl) bool {
	if r.pluginCatalogLoadedLocked(pid) {
		return false
	}
	for _, d := range decls {
		if d.EffectiveModelMode() == pluginapi.EngineModelModeOwnModels && !r.loadedAgents[AgentID(pid, d.ID)] {
			return true
		}
	}
	return false
}

func (r *AgentRegistry) lookupExternalEngineDecl(agentID string) (string, pluginapi.EngineDecl, bool) {
	id := strings.TrimSpace(agentID)
	if id == "" || id == DefaultHarnessID {
		return "", pluginapi.EngineDecl{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	tgt, ok := r.byAgent[id]
	if !ok {
		return "", pluginapi.EngineDecl{}, false
	}
	plug := r.plugins[tgt.pluginID]
	if plug == nil {
		return "", pluginapi.EngineDecl{}, false
	}
	for _, d := range plug.decls {
		if d.ID == tgt.engineID {
			return tgt.pluginID, d, true
		}
	}
	return "", pluginapi.EngineDecl{}, false
}

func (r *AgentRegistry) snapshotAgentModels(pid string, decl pluginapi.EngineDecl) []AgentModel {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.snapshotAgentModelsLocked(pid, decl)
}

func (r *AgentRegistry) snapshotAgentModelsLocked(pid string, decl pluginapi.EngineDecl) []AgentModel {
	list := r.modelsByAgent[AgentID(pid, decl.ID)]
	if len(list) == 0 {
		return nil
	}
	out := make([]AgentModel, len(list))
	for i, pm := range list {
		out[i] = buildAgentModel(pid, decl, pm)
	}
	return out
}

func buildAgentModel(pid string, decl pluginapi.EngineDecl, pm llm.ProviderModel) AgentModel {
	return AgentModel{
		AgentID:      AgentID(pid, decl.ID),
		PluginID:     pid,
		EngineID:     decl.ID,
		AgentName:    cmp.Or(decl.DisplayName, decl.ID),
		Icon:         decl.Icon,
		ModelMode:    decl.EffectiveModelMode(),
		Capabilities: decl.Capabilities,
		NativeTools:  slices.Clone(decl.NativeTools),
		Model:        pm,
	}
}

func hasEngineDecl(decls []pluginapi.EngineDecl, engineID string) bool {
	for _, d := range decls {
		if d.ID == engineID {
			return true
		}
	}
	return false
}

func flattenCacheEntryToResponse(entry engineCatalogCacheEntry) pluginapi.EngineModelsResponse {
	var resp pluginapi.EngineModelsResponse
	for eid, models := range entry.ModelsByEngine {
		for _, m := range models {
			if strings.TrimSpace(m.EngineID) == "" {
				m.EngineID = eid
			}
			resp.Models = append(resp.Models, m)
		}
	}
	for eid, cmds := range entry.CommandsByEngine {
		for _, c := range cmds {
			if strings.TrimSpace(c.EngineID) == "" {
				c.EngineID = eid
			}
			resp.Commands = append(resp.Commands, c)
		}
	}
	return resp
}

func normalizePluginCatalogResponse(
	decls []pluginapi.EngineDecl,
	resp pluginapi.EngineModelsResponse,
) (map[string][]pluginapi.EngineModel, map[string][]llm.ProviderModel, map[string][]pluginapi.EngineSlashCommand) {
	declared := make(map[string]bool, len(decls))
	for _, d := range decls {
		declared[d.ID] = true
	}
	singleID := ""
	if len(decls) == 1 {
		singleID = decls[0].ID
	}
	rawByEngine := make(map[string][]pluginapi.EngineModel, len(decls))
	provByEngine := make(map[string][]llm.ProviderModel, len(decls))
	seenModel := make(map[string]bool, len(resp.Models))
	for _, m := range resp.Models {
		eid := cmp.Or(strings.TrimSpace(m.EngineID), singleID)
		pm, ok := engineModelToProviderModel(m)
		if !ok || !declared[eid] || seenModel[eid+"\x00"+pm.ModelID] {
			continue
		}
		seenModel[eid+"\x00"+pm.ModelID] = true
		cleanRaw := m
		cleanRaw.EngineID = eid
		cleanRaw.ModelID = pm.ModelID
		cleanRaw.Name = pm.Name
		cleanRaw.ThinkingOptions = slices.Clone(m.ThinkingOptions)
		rawByEngine[eid] = append(rawByEngine[eid], cleanRaw)
		provByEngine[eid] = append(provByEngine[eid], pm)
	}
	cmdsByEngine := make(map[string][]pluginapi.EngineSlashCommand, len(decls))
	seenCmd := make(map[string]bool, len(resp.Commands))
	for _, c := range resp.Commands {
		eid := cmp.Or(strings.TrimSpace(c.EngineID), singleID)
		name := strings.TrimPrefix(strings.TrimSpace(c.Name), "/")
		key := eid + "\x00" + strings.ToLower(name)
		if !declared[eid] || name == "" || seenCmd[key] || len(cmdsByEngine[eid]) >= pluginapi.MaxEngineSlashCommands {
			continue
		}
		seenCmd[key] = true
		cmdsByEngine[eid] = append(cmdsByEngine[eid], pluginapi.EngineSlashCommand{
			EngineID:     eid,
			Name:         name,
			Description:  strings.TrimSpace(c.Description),
			ArgumentHint: strings.TrimSpace(c.ArgumentHint),
		})
	}
	return rawByEngine, provByEngine, cmdsByEngine
}

func normalizeEnginePluginMeta(raw EnginePluginMeta) EnginePluginMeta {
	out := EnginePluginMeta{
		Version:        strings.TrimSpace(raw.Version),
		ManifestSHA256: strings.TrimSpace(raw.ManifestSHA256),
		Binaries:       normalizeDigestBinaries(raw.Binaries),
	}
	if len(raw.SearchHints) > 0 {
		out.SearchHints = make([]pluginapi.BinarySearchHint, 0, len(raw.SearchHints))
		for _, h := range raw.SearchHints {
			out.SearchHints = append(out.SearchHints, pluginapi.BinarySearchHint{
				Root:    pluginapi.SearchHintRoot(strings.TrimSpace(string(h.Root))),
				Subpath: strings.TrimSpace(h.Subpath),
				Glob:    strings.TrimSpace(h.Glob),
				OS:      strings.TrimSpace(h.OS),
			})
		}
	}
	return out
}

func normalizeEngineDecls(raw []pluginapi.EngineDecl) []pluginapi.EngineDecl {
	out, seen := make([]pluginapi.EngineDecl, 0, len(raw)), make(map[string]bool, len(raw))
	for _, d := range raw {
		id := strings.TrimSpace(d.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		caps := d.Capabilities
		caps.ApprovalGranularity = strings.TrimSpace(caps.ApprovalGranularity)
		var tools []string
		if len(d.NativeTools) > 0 {
			seenTool := make(map[string]bool, len(d.NativeTools))
			tools = make([]string, 0, len(d.NativeTools))
			for _, t := range d.NativeTools {
				if clean := strings.TrimSpace(t); clean != "" && !seenTool[clean] {
					seenTool[clean] = true
					tools = append(tools, clean)
				}
			}
		}
		out = append(out, pluginapi.EngineDecl{
			ID:           id,
			DisplayName:  strings.TrimSpace(d.DisplayName),
			Description:  strings.TrimSpace(d.Description),
			Icon:         strings.TrimSpace(d.Icon),
			ModelMode:    pluginapi.EngineModelMode(strings.TrimSpace(string(d.ModelMode))),
			Capabilities: caps,
			NativeTools:  tools,
		})
	}
	return out
}

func engineModelToProviderModel(m pluginapi.EngineModel) (llm.ProviderModel, bool) {
	mid := strings.TrimSpace(m.ModelID)
	if mid == "" {
		return llm.ProviderModel{}, false
	}
	ctxWin, rawOut := max(m.ContextWindow, 0), cmp.Or(max(m.MaxOutputTokens, 0), llm.DefaultMaxOutputTokens)
	maxOut := min(rawOut, cmp.Or(ctxWin, rawOut))
	pm := llm.ProviderModel{
		ModelID: mid, Name: cmp.Or(strings.TrimSpace(m.Name), mid), ContextWindow: ctxWin, MaxOutputTokens: maxOut,
		SupportsThinking: m.SupportsThinking, SupportsImages: m.SupportsImages, SupportsTools: m.SupportsTools, Pricing: llm.ZeroPricing(),
	}
	if len(m.ThinkingOptions) > 0 {
		opts := make([]llm.ThinkingOption, 0, len(m.ThinkingOptions))
		for _, o := range m.ThinkingOptions {
			if id := strings.TrimSpace(o.ID); id != "" {
				opts = append(opts, llm.ThinkingOption{ID: llm.ThinkingEffort(id), Label: strings.TrimSpace(o.Label), IsDefault: o.IsDefault})
			}
		}
		pm.ThinkingOptions = llm.EncodeThinkingOptions(opts)
	}
	return pm, true
}
