// providers_agents.go 实现外部智能体引擎模型到 ComposerModel 的单向合成、内置 host_models 能力矩阵以及纯直连 API 模型解析。
package providers

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/providers"
	"plume/internal/core/providers/magpie"
	"plume/internal/infra/locales"
)

// ExternalEngineModel 描述来自 AgentRegistry 的单条外部智能体引擎模型只读快照（零 extproviders 反向依赖）。
type ExternalEngineModel struct {
	AgentID      string
	PluginID     string
	EngineID     string
	AgentName    string
	Icon         string
	ModelMode    pluginapi.EngineModelMode
	Capabilities pluginapi.EngineCapabilities
	NativeTools  []string
	Model        llm.ProviderModel
}

// ExternalEngineSource 由壳层注入，解耦 AgentRegistry，提供非阻塞缓存快照与后台单飞预热。
type ExternalEngineSource struct {
	CatalogVersion func() uint64
	RegistryGen    func() uint64
	Snapshot       func() (models []ExternalEngineModel, hasUnloaded bool)
	WarmupAll      func()

	warmupInFlight atomic.Bool
	lastWarmedVer  atomic.Uint64
}

func (s *ExternalEngineSource) warmupKey() uint64 {
	var cat, gen uint64
	if s.CatalogVersion != nil {
		cat = s.CatalogVersion()
	}
	if s.RegistryGen != nil {
		gen = s.RegistryGen()
	}
	key := (cat+1)*0x9e3779b97f4a7c15 ^ (gen+1)*0xbf58476d1ce4e5b9
	if key == 0 {
		return 1
	}
	return key
}

func buildDirectProviderComposerModels(list []llm.ProviderConfig, hostCaps pluginapi.EngineCapabilities, hostTools []string) []state.ComposerModel {
	var out []state.ComposerModel
	for _, p := range list {
		if !p.Enabled {
			continue
		}
		for _, m := range p.Models {
			if llm.IsImageModel(m) {
				continue
			}
			display := m.Name
			if display == "" {
				display = m.ModelID
			}
			out = append(out, state.ComposerModel{
				Id:               p.ID + "/" + m.ModelID,
				ProviderID:       p.ID,
				ModelID:          m.ModelID,
				Name:             display,
				Provider:         p.Name,
				Window:           kit.FormatWindow(m.ContextWindow),
				ContextTokens:    m.ContextWindow,
				Api:              p.API,
				BaseURL:          p.BaseURL,
				ApiKey:           p.APIKey,
				MaxOutputTokens:  m.MaxOutputTokens,
				SupportsThinking: m.SupportsThinking,
				ThinkingOptions:  llm.ModelThinkingOptions(m.SupportsThinking, m.ThinkingOptions),
				SupportsImages:   m.SupportsImages,
				SupportsTools:    m.SupportsTools,
				Route:            p.Route,
				ManagedBy:        p.ManagedBy,
				EngineModelMode:  pluginapi.EngineModelModeHostModels,
				EngineCaps:       hostCaps,
				NativeTools:      slices.Clone(hostTools),
			})
		}
	}
	return out
}

func buildMagpieComposerModels(gw magpie.Gateway, hostCaps pluginapi.EngineCapabilities, hostTools []string) []state.ComposerModel {
	if !gw.Connected || !gw.IsEnabled() {
		return nil
	}
	name := strings.TrimSpace(gw.Name)
	if name == "" {
		name = "Magpie"
	}
	magpieAPI := llm.APIFormat(strings.TrimSpace(gw.API))
	if !llm.IsValidAPIFormat(magpieAPI) {
		magpieAPI = llm.APIAnthropicMessages
	}
	out := make([]state.ComposerModel, 0, len(gw.Models))
	for _, model := range gw.Models {
		if llm.IsImageModel(llm.ProviderModel{ModelID: model.ID}) {
			continue
		}
		spec := providers.ResolveMagpieProviderModel(gw.BaseURL, model)
		thinkingOpts := llm.ModelThinkingOptions(true, spec.ThinkingOptions)
		ctxTokens := model.Context
		if ctxTokens <= 0 {
			ctxTokens = spec.ContextWindow
		}
		out = append(out, state.ComposerModel{
			Id:               "magpie/" + model.ID,
			ProviderID:       MagpieVirtualProviderID,
			ModelID:          model.ID,
			Name:             model.Name,
			Provider:         name,
			Window:           kit.FormatWindow(ctxTokens),
			ContextTokens:    ctxTokens,
			Api:              magpieAPI,
			BaseURL:          gw.BaseURL,
			ApiKey:           gw.APIKey,
			MaxOutputTokens:  spec.MaxOutputTokens,
			SupportsThinking: true,
			ThinkingOptions:  thinkingOpts,
			SupportsImages:   true,
			SupportsTools:    true,
			ManagedBy:        "Magpie",
			EngineModelMode:  pluginapi.EngineModelModeHostModels,
			EngineCaps:       hostCaps,
			NativeTools:      slices.Clone(hostTools),
		})
	}
	return out
}

func (a *view) collectExternalEngineModels() (models []state.ComposerModel, pending bool) {
	if a.host == nil || a.host.ExternalEngines == nil || a.host.ExternalEngines.Snapshot == nil {
		return nil, true
	}
	src := a.host.ExternalEngines
	raw, hasUnloaded := src.Snapshot()
	pending = hasUnloaded || src.warmupInFlight.Load()
	if hasUnloaded && src.WarmupAll != nil {
		ver := src.warmupKey()
		rt := a.rt
		if rt != nil && rt.HasDispatch() {
			if src.lastWarmedVer.Load() != ver && src.warmupInFlight.CompareAndSwap(false, true) {
				src.lastWarmedVer.Store(ver)
				pending = true
				warmupFn := src.WarmupAll
				inFlight := &src.warmupInFlight
				rt.Spawn(func() {
					func() {
						defer inFlight.Store(false)
						warmupFn()
					}()
					rt.Dispatch(func() {
						a.rebuildModels()
						a.signals.Notify(kit.DomainPlugins)
					})
				})
			}
		} else if src.lastWarmedVer.Load() != ver {
			src.lastWarmedVer.Store(ver)
			src.WarmupAll()
			raw, hasUnloaded = src.Snapshot()
			pending = hasUnloaded
		}
	}
	if len(raw) == 0 {
		return nil, pending
	}
	out := make([]state.ComposerModel, 0, len(raw))
	for _, em := range raw {
		if cm, ok := composerModelFromExternalEngine(em); ok {
			out = append(out, cm)
		}
	}
	return out, pending
}

func composerModelFromExternalEngine(em ExternalEngineModel) (state.ComposerModel, bool) {
	agentID := strings.TrimSpace(em.AgentID)
	modelID := strings.TrimSpace(em.Model.ModelID)
	if agentID == "" || modelID == "" || llm.IsImageModel(em.Model) {
		return state.ComposerModel{}, false
	}
	mode := em.ModelMode
	if mode == "" {
		mode = pluginapi.EngineModelModeOwnModels
	}
	if mode == pluginapi.EngineModelModeHostModels {
		return state.ComposerModel{}, false
	}
	display := strings.TrimSpace(em.Model.Name)
	if display == "" {
		display = modelID
	}
	providerName := strings.TrimSpace(em.AgentName)
	if providerName == "" {
		providerName = agentID
	}
	pluginID := strings.TrimSpace(em.PluginID)
	return state.ComposerModel{
		Id:               agentID + "/" + modelID,
		ProviderID:       agentID,
		ModelID:          modelID,
		Name:             display,
		Provider:         providerName,
		Window:           kit.FormatWindow(em.Model.ContextWindow),
		ContextTokens:    em.Model.ContextWindow,
		MaxOutputTokens:  em.Model.MaxOutputTokens,
		SupportsThinking: em.Model.SupportsThinking,
		ThinkingOptions:  llm.ModelThinkingOptions(em.Model.SupportsThinking, em.Model.ThinkingOptions),
		SupportsImages:   em.Model.SupportsImages,
		SupportsTools:    em.Model.SupportsTools,
		ManagedBy:        pluginID,
		AgentID:          agentID,
		PluginID:         pluginID,
		EngineModelMode:  mode,
		EngineCaps:       em.Capabilities,
		EngineIcon:       strings.TrimSpace(em.Icon),
		NativeTools:      slices.Clone(em.NativeTools),
	}, true
}

func pickDirectAPITurnModel(a *state.App, want string) (state.ComposerModel, bool) {
	w := strings.TrimSpace(want)
	if w != "" {
		for _, c := range a.Models {
			if c.Id == w && c.EngineMeta().CanDirectAPI() {
				return c, true
			}
		}
		for _, c := range a.Models {
			if c.ModelID == w && c.EngineMeta().CanDirectAPI() {
				return c, true
			}
		}
		return state.ComposerModel{}, false
	}
	if active, ok := a.ActiveModel(); ok && active.Id != "" && active.EngineMeta().CanDirectAPI() {
		return active, true
	}
	for _, c := range a.Models {
		if c.Id != "" && c.EngineMeta().CanDirectAPI() {
			return c, true
		}
	}
	return state.ComposerModel{}, false
}

// OnExternalEnginesChanged 在外部 AgentRegistry 目录变更后于主线程重建模型列表并通知插件/设置界面刷新。
func OnExternalEnginesChanged(a *state.App, h *Host) {
	if a == nil {
		return
	}
	RebuildModels(a, h)
	a.Signals.Notify(kit.DomainPlugins, kit.DomainSettings)
}

// FinishExternalEngineProbe 在主线程收尾单次外部引擎 Force:true 探测，成功时重建模型目录并提示，失败时绝不吞错直接弹错误 Toast。
func FinishExternalEngineProbe(a *state.App, h *Host, name string, count int, err error) {
	if a == nil {
		return
	}
	if err != nil {
		a.PushToast(ui.Toast{Title: locales.SettingsPluginsEngineProbeFailed(name, err.Error()), Type: "error"})
	} else {
		RebuildModels(a, h)
		a.PushToast(ui.Toast{Title: locales.SettingsPluginsEngineProbeSuccess(name, count), Type: "success"})
	}
	a.Signals.Notify(kit.DomainPlugins, kit.DomainSettings)
}

// NewExternalEngineProbeAction 构造主线程安全的外部引擎强刷探测（Force:true）回调：
// 主线程采样会话 CWD -> 后台协程调用 probe -> Dispatch 回主线程重建模型并反馈 Toast -> 回调 onDone。
func NewExternalEngineProbeAction(
	a *state.App, h *Host, name string,
	probe func(ctx context.Context, cwd string) (int, error),
) func(onDone func(error)) {
	return func(onDone func(error)) {
		if a == nil || probe == nil {
			if onDone != nil {
				onDone(nil)
			}
			return
		}
		cwd := a.CurrentSessionCWD()
		finish := func(count int, err error) {
			FinishExternalEngineProbe(a, h, name, count, err)
			if onDone != nil {
				onDone(err)
			}
		}
		rt := a.RT
		lifeCtx := context.Background()
		if rt != nil && rt.LifeCtx != nil {
			lifeCtx = rt.LifeCtx
		}
		if rt != nil && rt.HasDispatch() {
			rt.Spawn(func() {
				count, err := probe(lifeCtx, cwd)
				rt.Dispatch(func() { finish(count, err) })
			})
			return
		}
		count, err := probe(lifeCtx, cwd)
		finish(count, err)
	}
}

// FormatCapextModels 将当前模型菜单目录格式化为 capext model.list 所需的只读 JSON 映射列表。
func FormatCapextModels(models []state.ComposerModel) []map[string]any {
	out := make([]map[string]any, 0, len(models))
	for _, m := range models {
		item := map[string]any{
			"id": m.Id, "providerId": m.ProviderID, "modelId": m.ModelID,
			"name": m.Name, "provider": m.Provider, "window": m.Window,
			"contextTokens": m.ContextTokens, "supportsThinking": m.SupportsThinking,
			"supportsImages": m.SupportsImages, "supportsTools": m.SupportsTools,
			"isExternalEngine": m.EngineMeta().IsExternalEngine(),
		}
		if aid := strings.TrimSpace(m.AgentID); aid != "" {
			item["agentId"] = aid
		}
		out = append(out, item)
	}
	return out
}
