// extensions_memory.go 实现空闲 5 分钟自动记忆总结的生产 SessionSource/Summarizer 适配器与记忆文件有界只读预读。
package turnhost

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	chatfilelink "plume/internal/app/chat/filelink"
	"plume/internal/app/shell/turnhost/marketops"
	sidebarext "plume/internal/app/sidebar/extensions"
	"plume/internal/app/state"
	stateext "plume/internal/app/state/extensions"
	"plume/internal/core/agent"
	"plume/internal/core/commands"
	coremarket "plume/internal/core/commands/market"
	"plume/internal/core/commands/memory"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/infra/locales"
)

// LocalInspectInfo 转发 marketops.LocalInspectInfo，供 shell 装配 InspectLocalDir 而不越界直引 marketops。
type LocalInspectInfo = marketops.LocalInspectInfo

// LocalTrustApproveOptions 转发 marketops.LocalTrustApproveOptions，供 shell 装配 ApproveLocalTrust 而不越界直引 marketops。
type LocalTrustApproveOptions = marketops.LocalTrustApproveOptions

// PluginDetailInfo 转发 sidebarext.PluginDetailInfo，供 shell 装配 PluginDetailMeta 而不越界直引 sidebar/extensions。
type PluginDetailInfo = sidebarext.PluginDetailInfo

// InstalledPluginMeta 转发 stateext.InstalledPluginMeta，供 shell 装配目录快照元数据而不越界直引 state/extensions。
type InstalledPluginMeta = stateext.InstalledPluginMeta

// PluginServiceConflict 转发 stateext.PluginServiceConflict，供 shell 透传跨插件命名服务冲突快照。
type PluginServiceConflict = stateext.PluginServiceConflict

// SessionOps 封装 turnhost 对会话导航、压缩进度与记忆/计划面板入口的回调依赖（7 字段）。
type SessionOps struct {
	FileLink                *chatfilelink.Host
	ApplyCompactionProgress func(
		sv *state.SessionView,
		stage string,
		manual bool,
		via, reason string,
		attempt int,
		errText string,
		beforeMsgs, afterMsgs int,
		run *session.CompactionRun,
	)
	InvalidateAutocompleteCaches func()
	OpenMemoryDocumentPreview    func(sessionID, docID, name string, raw []byte) error
	OpenPlanPanel                func(sid, reqID, title, filePath, md string)
	OpenSession                  func(id string)
}

// TurnOps 封装 turnhost 构造模型、一次性文本生成、投递消息与管家控制回调（7 字段）。
type TurnOps struct {
	CreateTurnModel               func(m state.ComposerModel) agent.Model
	RunOneshotText                func(ctx context.Context, model state.ComposerModel, sessionID, cwd, systemPrompt, userPrompt string) (string, pluginapi.EngineTurnUsage, error)
	ResolveComposerModelPricing   func(m state.ComposerModel) *llm.ModelPricing
	SendMessageToViewWithDelivery func(
		v *state.SessionView,
		allowCreate bool,
		raw string,
		atts []state.PendingAttachment,
		qs []state.DraftQuote,
		deliver commands.Delivery,
		later bool,
	)
	OnAssistantDelta func(sessionID, delta string)
	ClaimSteward     func(pluginID string) error
	StopSteward      func()
	CancelApproval   func(id string)
}

// WorkspaceOps 封装 turnhost 刷新工作区面板、交付审核面板与广播文件变更回调（6 字段）。
type WorkspaceOps struct {
	SyncOpenPanelsWorkspace   func(force bool)
	SyncPopoutPanelsForCWD    func(cleanScope string)
	SetDeliveryReviewUndoing  func(sessionID, turnKey string, undoing bool)
	SyncDeliveryReviewSummary func(sessionID, turnKey string, sum filechanges.Summary, undoing bool)
	NotifyPopoutWindows       func()
	OnWorkspaceMutated        func(cwd string, paths ...string)
}

// ExtensionOps 封装 turnhost 对外部插件信任、目录扫描、启停、元数据、卸载与槽位查询的回调（12 字段）。
type ExtensionOps struct {
	ApproveLocalTrust   func(ctx context.Context, pluginID string, opts LocalTrustApproveOptions) error
	RevokeLocalTrust    func(ctx context.Context, pluginID string) error
	RefreshPlugins      func(ctx context.Context) error
	InspectLocalDir     func(dir string) (marketops.LocalInspectInfo, error)
	PluginDetailMeta    func(pluginID string) (sidebarext.PluginDetailInfo, bool)
	InstalledPluginMeta func() map[string]stateext.InstalledPluginMeta
	SetPluginEnabled    func(pluginID string, enabled bool) error
	OnPluginUninstalled func(pluginID string)
	OpenPluginSettings  func(pluginID string)
	HasPluginSettings   func(pluginID string) bool
	BuildPluginSettings func(pluginID string)
	CleanupRequestCard  func(requestID string)
}

// Host 组合 turnhost 包所需的四个正交跨业务域子契约及主线程扩展中心快照缓存，取代隐式 state.Bus 与 any 缓存访问。
type Host struct {
	SessionOps
	TurnOps
	WorkspaceOps
	ExtensionOps

	// extHubCache 归属 UI 主线程独占的扩展中心 2s TTL 快照缓存，通过 state.App.AgentRuntime.ExtHubCacheGen 世代号响应失效。
	extHubCache *extensionsHubSnapshot
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

type storeSessionSource struct{ rt *state.Runtime }

func newStoreSessionSource(rt *state.Runtime) memory.SessionSource {
	if rt == nil {
		return nil
	}
	return &storeSessionSource{rt: rt}
}

func (src *storeSessionSource) ListEndedSessions(ctx context.Context) ([]memory.EndedSession, error) {
	if src == nil || src.rt == nil || src.rt.Data.Store == nil {
		return nil, nil
	}
	summaries, err := src.rt.Data.Store.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]memory.EndedSession, 0, len(summaries))
	for _, sum := range summaries {
		if sum.ID == "" || sum.Archived {
			continue
		}
		running := src.rt.Agent != nil && string(src.rt.Agent.DeliveryBus().State(sum.ID)) == "running"
		cwd := strings.TrimSpace(sum.CWD)
		if cwd == "" && src.rt.Ext.ExtBundle != nil {
			cwd = src.rt.Ext.ExtBundle.SessionCWD(sum.ID)
		}
		entry := memory.EndedSession{
			ID: sum.ID, CWD: cwd, IsSubsession: sum.IsSubsession(),
			IsRunning: running, EndedAt: time.UnixMilli(sum.UpdatedAt),
		}
		if !running {
			if msgs, mErr := src.rt.Data.Store.Messages(ctx, sum.ID); mErr == nil && len(msgs) > 0 {
				entry.Messages = convertToTranscriptMessages(msgs)
			}
		}
		out = append(out, entry)
	}
	return out, nil
}

func convertToTranscriptMessages(msgs []llm.Message) []memory.TranscriptMessage {
	out := make([]memory.TranscriptMessage, 0, len(msgs))
	for _, m := range msgs {
		if m.Role != llm.RoleUser && m.Role != llm.RoleAssistant {
			continue
		}
		blocks := make([]memory.TranscriptBlock, 0, len(m.Content))
		for _, blk := range m.Content {
			blocks = append(blocks, memory.TranscriptBlock{Type: blk.Type, Text: blk.Text})
		}
		out = append(out, memory.TranscriptMessage{Role: string(m.Role), Synthetic: m.Synthetic, Blocks: blocks})
	}
	return out
}

type appMemorySummarizer struct {
	s *state.App
	h *Host
}

func newAppMemorySummarizer(s *state.App, h *Host) memory.Summarizer {
	if s == nil {
		return nil
	}
	return &appMemorySummarizer{s: s, h: h}
}

type memorySummarizeTarget struct {
	cap         stateext.MemorySummarizeCapability
	cfg         state.ComposerModel
	directModel agent.Model
	pricing     *llm.ModelPricing
	sessionID   string
}

// ResolveMemorySummarizeCapability 在主线程按三级能力链路计算当前 MEMORY.md 整理的可用性并同步到 MemoryPreview 状态。
func ResolveMemorySummarizeCapability(s *state.App, h *Host, preferredID string) stateext.MemorySummarizeCapability {
	target := resolveMemorySummarizeTargetOnUI(s, h, preferredID)
	if s != nil {
		s.AgentRuntime.MemoryPreview.SyncSummarizeCapability(target.cap)
	}
	return target.cap
}

func (sum *appMemorySummarizer) Summarize(ctx context.Context, req memory.SummarizeRequest) (memory.SummarizeResult, error) {
	if sum == nil || sum.s == nil {
		return memory.SummarizeResult{Incomplete: true}, nil
	}
	target := resolveMemorySummarizeTarget(sum.s, sum.h, ctx, req.Model)
	if !target.cap.CanSummarize() {
		// 第三级（无直连模型且当前外部引擎不支持 oneshot）安全返回 Incomplete，绝不误调外部引擎或冲毁 MEMORY.md。
		return memory.SummarizeResult{Incomplete: true}, nil
	}
	reqCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	sysPrompt, userPrompt := marketops.BuildMemorySummarizePrompts(req.ExistingMemory, req.LearnedMemory, req.Transcripts)
	spendSID := resolveMemorySpendSessionID(req.SessionIDs, target.sessionID)
	var ag *agent.Kernel
	if sum.s.RT != nil {
		ag = sum.s.RT.Agent
	}
	if target.cap.Tier == stateext.MemorySummarizeTierOneshot {
		return sum.summarizeViaOneshot(reqCtx, ag, target, spendSID, req.CanonicalProject, sysPrompt, userPrompt)
	}
	history := []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: userPrompt}}, Timestamp: time.Now().UnixMilli()}}
	var (
		reply llm.Message
		err   error
	)
	if rich, ok := target.directModel.(agent.RichModel); ok {
		noRetry := llm.NoRetryPolicy()
		opts := llm.StreamOptions{
			System:    sysPrompt,
			Thinking:  llm.ThinkingOff,
			MaxTokens: 2048,
			Retry:     &noRetry,
			SessionID: spendSID,
		}
		reply, err = rich.StreamWithOptions(reqCtx, history, opts, llm.StreamCallbacks{})
	} else {
		history[0].Content[0].Text = sysPrompt + "\n\n" + userPrompt
		reply, err = target.directModel.Stream(reqCtx, history, func(string) {})
	}
	if ag != nil && reply.Usage != nil && spendSID != "" {
		_ = ag.RecordSpend(reqCtx, agent.SpendRecordFromReply(spendSID, target.cfg.ProviderID, target.cfg.ModelID, target.pricing, reply))
	}
	if err != nil {
		return memory.SummarizeResult{Incomplete: true}, err
	}
	truncated := reply.StopReason == llm.StopLength
	return memory.SummarizeResult{
		Content:    strings.TrimSpace(reply.Text()),
		Truncated:  truncated,
		Incomplete: reply.StopReason != "" && reply.StopReason != llm.StopDone && !truncated,
	}, nil
}

func (sum *appMemorySummarizer) summarizeViaOneshot(
	ctx context.Context,
	ag *agent.Kernel,
	target memorySummarizeTarget,
	spendSID, cwd, sysPrompt, userPrompt string,
) (memory.SummarizeResult, error) {
	runOneshot := sum.h.orEmpty().RunOneshotText
	if runOneshot == nil || !target.cfg.EngineMeta().SupportsOneshotText() {
		return memory.SummarizeResult{Incomplete: true}, nil
	}
	startedAt := time.Now().UnixMilli()
	text, usage, err := runOneshot(ctx, target.cfg, spendSID, cwd, sysPrompt, userPrompt)
	recordOneshotSpend(ctx, ag, spendSID, target.cfg, target.pricing, usage, startedAt)
	if sum.s.RT != nil {
		var errText string
		if err != nil {
			errText = err.Error()
		}
		sum.s.RT.PostUI(func() { sum.s.AgentRuntime.MemoryPreview.FinishSummarize(usage, errText) })
	}
	if err != nil {
		return memory.SummarizeResult{Incomplete: true}, err
	}
	if trimmed := strings.TrimSpace(text); trimmed != "" {
		return memory.SummarizeResult{Content: trimmed}, nil
	}
	return memory.SummarizeResult{Incomplete: true}, nil
}

func recordOneshotSpend(
	ctx context.Context,
	ag *agent.Kernel,
	sessionID string,
	cfg state.ComposerModel,
	pricing *llm.ModelPricing,
	usage pluginapi.EngineTurnUsage,
	startedAt int64,
) {
	if ag == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	if usage.InputTokens+usage.OutputTokens+usage.CacheReadTokens+usage.CacheWriteTokens <= 0 {
		return
	}
	nowMs, turns := time.Now().UnixMilli(), 1
	_ = ag.RecordSpend(ctx, agent.TurnSpendInput{
		Record: session.SpendRecord{
			SessionID:  sessionID,
			Timestamp:  nowMs,
			Provider:   cmp.Or(strings.TrimSpace(cfg.AgentID), strings.TrimSpace(cfg.ProviderID)),
			Model:      cfg.ModelID,
			Input:      max(0, usage.InputTokens),
			Output:     max(0, usage.OutputTokens),
			CacheRead:  max(0, usage.CacheReadTokens),
			CacheWrite: max(0, usage.CacheWriteTokens),
			Turns:      &turns,
		},
		StartedAt:  startedAt,
		FinishedAt: nowMs,
		Pricing:    pricing,
	})
}

func resolveMemorySpendSessionID(sessionIDs []string, fallback string) string {
	for i := len(sessionIDs) - 1; i >= 0; i-- {
		if sid := strings.TrimSpace(sessionIDs[i]); sid != "" {
			return sid
		}
	}
	return strings.TrimSpace(fallback)
}

func resolveMemorySummarizeTarget(s *state.App, h *Host, ctx context.Context, preferredID string) memorySummarizeTarget {
	if s == nil {
		return memorySummarizeTarget{cap: stateext.ResolveMemorySummarizeCapability(false, "", false, "", "", pluginapi.EngineCapabilities{}, false)}
	}
	var target memorySummarizeTarget
	pick := func() {
		target = resolveMemorySummarizeTargetOnUI(s, h, preferredID)
		s.AgentRuntime.MemoryPreview.SyncSummarizeCapability(target.cap)
	}
	if s.RT == nil {
		pick()
		return target
	}
	if !s.RT.CallUI(ctx, pick) {
		return memorySummarizeTarget{cap: stateext.ResolveMemorySummarizeCapability(false, "", false, "", "", pluginapi.EngineCapabilities{}, false)}
	}
	return target
}

func resolveMemorySummarizeTargetOnUI(s *state.App, h *Host, preferredID string) memorySummarizeTarget {
	host := h.orEmpty()
	hasOneshot := host.RunOneshotText != nil
	if s == nil {
		return memorySummarizeTarget{cap: stateext.ResolveMemorySummarizeCapability(false, "", false, "", "", pluginapi.EngineCapabilities{}, hasOneshot)}
	}
	findModel := func(want string) (state.ComposerModel, bool) {
		if w := strings.TrimSpace(want); w != "" {
			for _, m := range s.Models {
				if m.Id == w || m.ModelID == w {
					return m, true
				}
			}
		}
		return state.ComposerModel{}, false
	}
	pricingOf := func(m state.ComposerModel) *llm.ModelPricing {
		if host.ResolveComposerModelPricing == nil {
			return nil
		}
		return host.ResolveComposerModelPricing(m)
	}
	// 第一级：按 preferred -> TitleModel -> Active -> Prefs.Model -> 其余候选 查找可用直连 host_models 模型。
	candidates := make([]state.ComposerModel, 0, len(s.Models)+4)
	for _, id := range []string{preferredID, s.Prefs.TitleModel} {
		if m, ok := findModel(id); ok {
			candidates = append(candidates, m)
		}
	}
	if active, ok := s.ActiveModel(); ok {
		candidates = append(candidates, active)
	}
	if m, ok := findModel(s.Prefs.Model); ok {
		candidates = append(candidates, m)
	}
	candidates = append(candidates, s.Models...)
	for _, m := range candidates {
		if host.CreateTurnModel == nil || !m.EngineMeta().CanDirectAPI() {
			continue
		}
		if tm := host.CreateTurnModel(m); tm != nil {
			capInfo := stateext.ResolveMemorySummarizeCapability(true, cmp.Or(m.Id, m.ModelID), false, "", "", pluginapi.EngineCapabilities{}, hasOneshot)
			return memorySummarizeTarget{cap: capInfo, cfg: m, directModel: tm, pricing: pricingOf(m), sessionID: s.CurrentID}
		}
	}
	// 第二级 / 第三级：无可用直连模型时，仅考察显式指定或当前选中的外部引擎是否声明 OneshotText。
	extCfg, hasExt := state.ComposerModel{}, false
	if m, ok := findModel(preferredID); ok && m.EngineMeta().IsExternalEngine() {
		extCfg, hasExt = m, true
	} else if active, ok := s.ActiveModel(); ok && active.EngineMeta().IsExternalEngine() {
		extCfg, hasExt = active, true
	}
	agentID := cmp.Or(strings.TrimSpace(extCfg.AgentID), strings.TrimSpace(extCfg.PluginID), strings.TrimSpace(extCfg.ProviderID))
	capInfo := stateext.ResolveMemorySummarizeCapability(false, "", hasExt, cmp.Or(extCfg.Id, extCfg.ModelID), agentID, extCfg.EngineCaps, hasOneshot)
	return memorySummarizeTarget{cap: capInfo, cfg: extCfg, pricing: pricingOf(extCfg), sessionID: s.CurrentID}
}

// collectInstalledPluginMeta 直接从宿主插件目录快照与设置槽位查询汇总元数据。
func collectInstalledPluginMeta(s *state.App, th *Host, sources []coremarket.ResolvedPluginSource) map[string]stateext.InstalledPluginMeta {
	var base map[string]stateext.InstalledPluginMeta
	var hasSettings func(string) bool
	if th != nil {
		if th.InstalledPluginMeta != nil {
			base = th.InstalledPluginMeta()
		}
		hasSettings = th.HasPluginSettings
	}
	return marketops.CollectInstalledPluginMeta(base, sources, hasSettings)
}

func buildPluginHubOps(s *state.App, th *Host, mktDeps marketops.Deps, notify func()) sidebarext.PluginsOpsHost {
	ops := sidebarext.PluginsOpsHost{
		OnInspectLocalDir:      func(dir string) { marketops.InspectLocalDirAsync(s, mktDeps, dir) },
		OnUninstallLocalPlugin: func(id string) error { return marketops.UninstallLocalPluginAsync(s, mktDeps, id) },
		OnClaimSteward: func(pluginID string) error {
			if th == nil || th.ClaimSteward == nil {
				return errors.New(locales.ExtStewardErrHostUnavailable())
			}
			if err := th.ClaimSteward(pluginID); err != nil {
				return err
			}
			notify()
			return nil
		},
		OnStopSteward: func() {
			if th != nil && th.StopSteward != nil {
				th.StopSteward()
			}
			s.AgentRuntime.Steward = state.StewardBannerState{}
			notify()
		},
		OnOpenPluginSettings: func(pluginID string) {
			if th != nil && th.OpenPluginSettings != nil {
				th.OpenPluginSettings(pluginID)
				return
			}
			s.OpenSettings(state.SecPlugins)
			notify()
		},
		BuildPluginInlineSettings: func(pluginID string) bool {
			if th == nil || th.HasPluginSettings == nil || th.BuildPluginSettings == nil || !th.HasPluginSettings(pluginID) {
				return false
			}
			th.BuildPluginSettings(pluginID)
			return true
		},
		StewardActivePluginID: func() string {
			if s.AgentRuntime.Steward.Active {
				return s.AgentRuntime.Steward.PluginID
			}
			return ""
		},
		StewardDisplayName: func() string { return s.AgentRuntime.Steward.DisplayName },
	}
	// 仅在宿主显式提供 SetPluginEnabled 契约时挂载启停开关，避免未接入时渲染必报错的假开关。
	if th != nil && th.SetPluginEnabled != nil {
		ops.OnTogglePlugin = func(pluginID string, enabled bool) error {
			if err := th.SetPluginEnabled(pluginID, enabled); err != nil {
				return err
			}
			InvalidateExtensionsHubCache(s)
			notify()
			return nil
		}
	}
	return ops
}
