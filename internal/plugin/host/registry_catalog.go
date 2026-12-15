// 工具/事件目录重建、全局进程准入、信任复核与目录深拷贝辅助函数。
package pluginhost

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/plugin/host/trust"
)

// tryBeginExternalStart 在仅持 L1 (h.mu) 下原子登记在途启动，并在 countExternalQuota=true 时预留外部子进程配额。
// 所有受管实例（含进程内内置契约插件）均纳入 allInsts 与 zeroInstsCh 以便 Close 完整等待退出。
func (h *Host) tryBeginExternalStart(callCtx context.Context, pluginID string, countExternalQuota bool) (
	startID uint64,
	startCtx context.Context,
	startCancel context.CancelFunc,
	bindInst func(*runningInstance),
	releaseGlobal func(),
	finishStart func(),
	err *pluginapi.Error,
) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed.Load() {
		return 0, nil, nil, nil, nil, nil, pluginapi.NewError(pluginapi.CodeProcessExited, "host is closed")
	}
	if countExternalQuota {
		if h.reservedProcs >= h.cfg.MaxRunning {
			return 0, nil, nil, nil, nil, nil, pluginapi.NewError(pluginapi.CodeBusy, "maximum running plugin processes reached")
		}
		if h.reservedProcs == 0 {
			h.zeroProcsCh = make(chan struct{})
		}
		h.reservedProcs++
	}
	h.nextStartID++
	startID = h.nextStartID
	startCtx, startCancel = context.WithCancel(callCtx)
	h.pendingStarts[startID] = &pendingStart{pluginID: pluginID, cancel: startCancel}
	h.startWG.Add(1)

	var (
		relOnce   sync.Once
		boundInst atomic.Pointer[runningInstance]
	)
	bindInst = func(inst *runningInstance) {
		boundInst.Store(inst)
		h.mu.Lock()
		if len(h.allInsts) == 0 {
			h.zeroInstsCh = make(chan struct{})
		}
		h.allInsts[inst] = struct{}{}
		alreadyClosed := h.closed.Load()
		h.mu.Unlock()
		if alreadyClosed {
			inst.forceKill()
		}
	}
	releaseGlobal = func() {
		relOnce.Do(func() {
			inst := boundInst.Load()
			h.mu.Lock()
			if inst != nil {
				delete(h.allInsts, inst)
				if len(h.allInsts) == 0 && h.zeroInstsCh != nil {
					close(h.zeroInstsCh)
					h.zeroInstsCh = nil
				}
			}
			if countExternalQuota && h.reservedProcs > 0 {
				h.reservedProcs--
				if h.reservedProcs == 0 && h.zeroProcsCh != nil {
					close(h.zeroProcsCh)
					h.zeroProcsCh = nil
				}
			}
			h.mu.Unlock()
		})
	}
	var finOnce sync.Once
	finishStart = func() {
		finOnce.Do(func() {
			h.mu.Lock()
			delete(h.pendingStarts, startID)
			h.mu.Unlock()
			startCancel()
			h.startWG.Done()
		})
	}
	return startID, startCtx, startCancel, bindInst, releaseGlobal, finishStart, nil
}

func (h *Host) rebuildCatalogLocked() {
	h.snapshotSeq++
	var (
		entries []PluginEntry
		tools   []QualifiedTool
	)

	extIDs := make([]string, 0, len(h.externals))
	for id := range h.externals {
		extIDs = append(extIDs, id)
	}
	sort.Strings(extIDs)
	now := h.clock.Now()

	for _, id := range extIDs {
		ep := h.externals[id]
		ep.mu.Lock()
		cand := ep.current
		userDisabled := ep.userDisabled
		waitingDeps := ep.waitingDeps
		waitingDepsWhy := ep.waitingDepsWhy
		state := ep.state
		hasActiveInst := ep.activeInst != nil
		breakerOpen, _ := ep.breaker.isOpen(now)
		lastStartErr := ep.lastStartErr
		hasDynamic := ep.hasDynamicTools
		dynTools := cloneToolDefs(ep.dynamicTools)
		stagedUIDir := ""
		if ep.stagedImage != nil {
			stagedUIDir = ep.stagedImage.StagedUIDir
		}
		ep.mu.Unlock()
		if cand == nil {
			continue
		}

		entry := buildBasePluginEntry(cand)
		entry.UserDisabled = userDisabled
		entry.DesiredEnabled = !userDisabled
		entry.LocalTrustPending = cand.LocalTrustPending
		entry.StagedUIDir = stagedUIDir
		_, launcherErr := h.selectLauncherFor(cand)
		launcherUnavailable := !cand.Disabled() && cand.Origin != OriginBuiltin && launcherErr != nil

		switch {
		case cand.Disabled():
			entry.Status = StatusDisabled
			entry.DisabledCode = cand.DisabledCode
			entry.DisabledReason = normalizeDisabledReason(cand)
		case userDisabled:
			entry.Status = StatusDisabled
			entry.DisabledReason = "disabled by user"
		case waitingDeps:
			entry.Status = StatusDisabled
			entry.DisabledCode = pluginapi.CodeDependencyMissing
			if waitingDepsWhy != "" {
				entry.DisabledReason = waitingDepsWhy
			} else {
				entry.DisabledReason = "waiting for required plugin dependencies"
			}
		case launcherUnavailable:
			entry.Status = StatusDisabled
			entry.DisabledCode = launcherErr.Code
			entry.DisabledReason = launcherErr.Message
		default:
			activeDefs := cand.Manifest.Tools
			if hasDynamic {
				activeDefs = dynTools
				entry.ToolDefs = cloneToolDefs(dynTools)
			}
			qtools := make([]QualifiedTool, 0, len(activeDefs))
			for _, td := range activeDefs {
				qt := QualifiedTool{
					QualifiedName: cand.ID + "/" + td.Name,
					PluginID:      cand.ID,
					LocalName:     td.Name,
					Def:           cloneToolDef(td),
				}
				qtools = append(qtools, qt)
				tools = append(tools, qt)
			}
			entry.Status = StatusEnabled
			entry.Tools = qtools
		}

		switch {
		case userDisabled:
			entry.Phase = PhaseStopped
		case cand.Disabled(),
			state == StateQuarantined,
			state == StateOpenCircuit,
			breakerOpen,
			launcherUnavailable,
			(!hasActiveInst && state != StateStarting && lastStartErr != nil):
			entry.Phase = PhaseFaulted
			if entry.DisabledReason == "" {
				if lastStartErr != nil {
					entry.DisabledReason = lastStartErr.Error()
					entry.DisabledCode = lastStartErr.Code
				} else if state == StateOpenCircuit || breakerOpen {
					entry.DisabledCode = pluginapi.CodeCircuitOpen
					entry.DisabledReason = "plugin circuit breaker is open"
				}
			}
		case waitingDeps:
			entry.Phase = PhaseDegraded
		case state == StateStarting:
			entry.Phase = PhaseStarting
		case state == StateReady && hasActiveInst:
			entry.Phase = PhaseReady
		default:
			entry.Phase = PhaseStopped
		}

		entries = append(entries, entry)
	}

	h.catalog = Catalog{
		Plugins:     entries,
		Tools:       tools,
		SnapshotSeq: h.snapshotSeq,
	}
}

func buildBasePluginEntry(cand *trust.DiscoveredPlugin) PluginEntry {
	m := cand.Manifest
	return PluginEntry{
		ID:                      cand.ID,
		Version:                 m.Version,
		DisplayName:             m.DisplayName,
		Description:             m.Description,
		Origin:                  cand.Origin,
		Dir:                     cand.DirPath,
		Shadows:                 slices.Clone(cand.Shadows),
		Generation:              cand.Generation,
		Runtime:                 m.Runtime,
		ToolDefs:                cloneToolDefs(m.Tools),
		Hooks:                   slices.Clone(m.Events),
		Capabilities:            cloneCapabilityGrants(m.Capabilities),
		UISlots:                 cloneUISlots(m.UISlots),
		Observe:                 m.Observe,
		Manage:                  m.Manage,
		Interceptors:            slices.Clone(m.Interceptors),
		Commands:                slices.Clone(m.Commands),
		Resources:               slices.Clone(m.Resources),
		Provides:                slices.Clone(m.Provides),
		Inject:                  slices.Clone(m.Inject),
		Engines:                 cloneEngineDecls(m.Engines),
		Providers:               m.Providers,
		HasSettings:             hasSettingsSlot(m.UISlots),
		ReservedPlumeAuthorized: cand.ReservedPlumeAuthorized,
		Execution:               cand.Execution,
		TrustSource:             cand.TrustSource,
		DirectAuthorized:        cand.DirectAuthorized,
	}
}

func normalizeDisabledReason(cand *trust.DiscoveredPlugin) string {
	if !cand.LocalTrustPending {
		return cand.DisabledReason
	}
	if strings.Contains(cand.DisabledReason, LocalTrustReasonDigestChanged) {
		return LocalTrustReasonDigestChanged
	}
	return LocalTrustReasonRequired
}

func hasSettingsSlot(slots []pluginapi.UISlotDecl) bool {
	for _, s := range slots {
		if s.Kind == pluginapi.UISlotSettings || s.Kind == pluginapi.UISlotNativeSettings {
			return true
		}
	}
	return false
}

func hasCapabilityGrant(grants []pluginapi.CapabilityGrant, target pluginapi.Capability) bool {
	for _, g := range grants {
		if g.Name == target {
			return true
		}
	}
	return false
}

func (h *Host) isIdentityStillTrustedLocked(
	origin trust.PluginOrigin,
	pluginID, dirPath, manifestSHA, artifactSHA, uiDigest, keyID string,
	unsigned, localTrusted bool,
	execution pluginapi.ExecutionMode,
) bool {
	if origin == OriginBuiltin {
		rec, ok := h.builtinSpecs[pluginID]
		return ok && rec != nil && rec.template.ManifestSHA256 == manifestSHA && rec.template.UIAssetsDigest == uiDigest
	}
	if execution == "" {
		execution = pluginapi.ExecutionSandbox
	}
	if !pluginapi.ValidExecutionMode(execution) {
		return false
	}
	policy := h.cfg.TrustPolicy
	if localTrusted {
		if execution == pluginapi.ExecutionDirect {
			// 因为本地直跑插件（含 OriginLocal）严禁免审批或 DevMode 跳过摘要校验，
			// 所以必须持续复核 LocalTrustStore 完整四元组指纹并确认 AllowDirect && !DevMode。
			if policy.LocalTrust == nil {
				return false
			}
			rec, err := policy.LocalTrust.Verify(pluginID, dirPath, manifestSHA, artifactSHA, uiDigest)
			return err == nil && rec.AllowDirect && !rec.DevMode
		}
		if origin == OriginLocal {
			return true
		}
		if policy.LocalTrust == nil {
			return false
		}
		_, err := policy.LocalTrust.Verify(pluginID, dirPath, manifestSHA, artifactSHA, uiDigest)
		return err == nil
	}
	if execution == pluginapi.ExecutionDirect {
		return trust.IsPolicyTrustingDirectManifest(policy, keyID, pluginID, unsigned)
	}
	return trust.IsPolicyTrustingManifest(policy, keyID, pluginID, unsigned)
}

func (h *Host) isCandidateStillTrustedLocked(cand *trust.DiscoveredPlugin) bool {
	if cand == nil {
		return false
	}
	execMode := effectiveCandidateExecution(cand)
	if cand.Origin != OriginBuiltin && execMode == pluginapi.ExecutionDirect && !cand.DirectAuthorized {
		return false
	}
	return h.isIdentityStillTrustedLocked(
		cand.Origin, cand.ID, cand.DirPath,
		cand.ManifestSHA256, cand.ArtifactSHA256, cand.UIAssetsDigest,
		cand.KeyID, cand.Unsigned, cand.LocalTrusted,
		execMode,
	)
}

func (h *Host) isInstanceStillTrustedLocked(pluginID string, inst *runningInstance) bool {
	if inst == nil {
		return false
	}
	return h.isIdentityStillTrustedLocked(
		inst.origin, pluginID, inst.originDir,
		inst.manifestSHA256, inst.artifactSHA256, inst.uiAssetsDigest,
		inst.signerKeyID, inst.devUnsigned, inst.localTrusted,
		inst.execution,
	)
}

func (ep *externalPlugin) isStartingStillTrustedLocked(h *Host) bool {
	return h.isIdentityStillTrustedLocked(
		ep.startingOrigin, ep.id, ep.startingDirPath,
		ep.startingManifestSHA, ep.startingArtifactSHA, ep.startingUIDigest,
		ep.startingKeyID, ep.startingUnsigned, ep.startingLocalTrust,
		ep.startingExecution,
	)
}

func splitQualifiedTool(qualified string) (pluginID, localName string, ok bool) {
	idx := strings.IndexByte(qualified, '/')
	if idx <= 0 || idx >= len(qualified)-1 || strings.IndexByte(qualified[idx+1:], '/') >= 0 {
		return "", "", false
	}
	return qualified[:idx], qualified[idx+1:], true
}

func buildToolMaps(defs []pluginapi.ToolDef) (map[string]pluginapi.ToolDef, map[string]string) {
	if len(defs) == 0 {
		return nil, nil
	}
	tools := make(map[string]pluginapi.ToolDef, len(defs))
	aliases := make(map[string]string)
	for _, td := range defs {
		tools[td.Name] = cloneToolDef(td)
		for _, alias := range td.Aliases {
			aliases[alias] = td.Name
		}
	}
	return tools, aliases
}

func toolMapsFromCand(cand *trust.DiscoveredPlugin) (map[string]pluginapi.ToolDef, map[string]string) {
	if cand == nil || cand.Disabled() {
		return nil, nil
	}
	return buildToolMaps(cand.Manifest.Tools)
}

func eventMap(cand *trust.DiscoveredPlugin) map[pluginapi.EventHook]struct{} {
	if cand == nil || cand.Disabled() {
		return nil
	}
	m := make(map[pluginapi.EventHook]struct{}, len(cand.Manifest.Events))
	for _, ev := range cand.Manifest.Events {
		m[ev] = struct{}{}
	}
	return m
}

func cloneToolDef(td pluginapi.ToolDef) pluginapi.ToolDef {
	cp := td
	cp.Aliases = slices.Clone(td.Aliases)
	if len(td.InputSchema) > 0 {
		cp.InputSchema = append(json.RawMessage(nil), td.InputSchema...)
	}
	return cp
}

func cloneToolDefs(defs []pluginapi.ToolDef) []pluginapi.ToolDef {
	if len(defs) == 0 {
		return nil
	}
	out := make([]pluginapi.ToolDef, len(defs))
	for i, td := range defs {
		out[i] = cloneToolDef(td)
	}
	return out
}

func cloneCapabilityGrants(grants []pluginapi.CapabilityGrant) []pluginapi.CapabilityGrant {
	if len(grants) == 0 {
		return nil
	}
	out := make([]pluginapi.CapabilityGrant, len(grants))
	for i, g := range grants {
		cp := g
		cp.Domains = slices.Clone(g.Domains)
		cp.Binaries = slices.Clone(g.Binaries)
		cp.SearchHints = slices.Clone(g.SearchHints)
		out[i] = cp
	}
	return out
}

func cloneEngineDecls(engines []pluginapi.EngineDecl) []pluginapi.EngineDecl {
	if len(engines) == 0 {
		return nil
	}
	out := make([]pluginapi.EngineDecl, len(engines))
	for i, e := range engines {
		e.NativeTools = slices.Clone(e.NativeTools)
		out[i] = e
	}
	return out
}

func cloneUISlots(slots []pluginapi.UISlotDecl) []pluginapi.UISlotDecl {
	if len(slots) == 0 {
		return nil
	}
	out := make([]pluginapi.UISlotDecl, len(slots))
	for i, s := range slots {
		cp := s
		cp.Extensions = slices.Clone(s.Extensions)
		cp.Languages = slices.Clone(s.Languages)
		cp.Tools = slices.Clone(s.Tools)
		cp.ToolLine = append(json.RawMessage(nil), s.ToolLine...)
		cp.Skin = append(json.RawMessage(nil), s.Skin...)
		cp.ReplyTransform = append(json.RawMessage(nil), s.ReplyTransform...)
		out[i] = cp
	}
	return out
}

func cloneAssetDigests(assets []pluginapi.AssetDigest) []pluginapi.AssetDigest {
	return slices.Clone(assets)
}

func cloneCatalog(c Catalog) Catalog {
	out := Catalog{
		SnapshotSeq: c.SnapshotSeq,
		Plugins:     make([]PluginEntry, len(c.Plugins)),
		Tools:       make([]QualifiedTool, len(c.Tools)),
	}
	for i, qt := range c.Tools {
		qt.Def = cloneToolDef(qt.Def)
		out.Tools[i] = qt
	}
	for i, p := range c.Plugins {
		cp := p
		cp.Shadows = slices.Clone(p.Shadows)
		if len(p.Tools) > 0 {
			cp.Tools = make([]QualifiedTool, len(p.Tools))
			for j, qt := range p.Tools {
				qt.Def = cloneToolDef(qt.Def)
				cp.Tools[j] = qt
			}
		}
		cp.ToolDefs = cloneToolDefs(p.ToolDefs)
		cp.Hooks = slices.Clone(p.Hooks)
		cp.Capabilities = cloneCapabilityGrants(p.Capabilities)
		cp.UISlots = cloneUISlots(p.UISlots)
		cp.Interceptors = slices.Clone(p.Interceptors)
		cp.Commands = slices.Clone(p.Commands)
		cp.Resources = slices.Clone(p.Resources)
		cp.Provides = slices.Clone(p.Provides)
		cp.Inject = slices.Clone(p.Inject)
		cp.Engines = cloneEngineDecls(p.Engines)
		out.Plugins[i] = cp
	}
	return out
}
