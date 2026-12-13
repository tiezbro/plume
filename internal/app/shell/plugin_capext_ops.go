// plugin_capext_ops.go 实现零 *state.App 耦合的纯后端能力宿主 capextBackendHost，
// 并由桌面壳层 capextHost 在其上叠加需经 Runtime.CallUI 切回主线程的窗口/会话 UI 桥接能力。
package shell

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/uischema"

	chattools "plume/internal/app/chat/tools"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/commands"
	"plume/internal/core/llm/images"
	"plume/internal/core/providers"
	"plume/internal/core/session"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
)

// capextBackendHost 承载与窗口及 *state.App 完全隔离的纯后端高阶插件能力宿主实现。
type capextBackendHost struct {
	rt      *state.Runtime
	store   *session.Store
	dataDir string
	provReg *providers.Registry
}

var (
	_ capext.SessionOps = (*capextBackendHost)(nil)
	_ capext.PeerOps    = (*capextBackendHost)(nil)
	_ capext.ModelOps   = (*capextBackendHost)(nil)
	_ capext.ChangesOps = (*capextBackendHost)(nil)
	_ capext.PeerOps    = (*capextHost)(nil)
)

func newCapextBackendHost(rt *state.Runtime, store *session.Store, dataDir string, provReg *providers.Registry) *capextBackendHost {
	if store == nil && rt != nil && rt.Data != nil {
		store = rt.Data.Store
	}
	dataDir = strings.TrimSpace(dataDir)
	if dataDir == "" && rt != nil && rt.Data != nil {
		dataDir = strings.TrimSpace(rt.Data.DataDir)
	}
	return &capextBackendHost{
		rt:      rt,
		store:   store,
		dataDir: dataDir,
		provReg: provReg,
	}
}

func (h *capextBackendHost) buildCapextDeps() capext.Deps {
	deps := capext.Deps{
		Store:      h.store,
		DataDir:    h.dataDir,
		SessionOps: h,
		PeerOps:    h,
		ListTools:  h.listTools,
		ModelOps:   h,
		MediaOps:   sessionops.PluginMediaStore{DataDir: h.dataDir},
		GitOps:     capextGitOps{},
		ChangesOps: h,
		AuditLog: func(entry capext.AuditEntry) {
			log.Printf("plume: capext %s", capext.FormatAuditEntry(entry))
		},
	}
	if h.rt != nil && h.rt.Collab != nil {
		deps.CollabHub = h.rt.Collab.Hub()
		deps.LetterLedger = h.rt.Collab.Ledger()
		deps.CauseTracker = h.rt.Collab.Causes()
		deps.PeerPacer = h.rt.Collab.PeerPacer
		deps.TaskLedger = h.rt.Collab.Tasks()
		deps.SpawnedReports = h.rt.Collab.SpawnedReports()
	}
	if h.rt != nil && h.rt.Agent != nil {
		deps.Resources = h.rt.Agent.ResourceRouter()
	}
	return deps
}

func formatOptionalUTC(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func (h *capextBackendHost) ListJobs(_ context.Context, sid string) (any, error) {
	if h.rt == nil || h.rt.Ext == nil || h.rt.Ext.BgJobs == nil {
		return []any{}, nil
	}
	return h.rt.Ext.BgJobs.List(sid), nil
}

func (h *capextBackendHost) StopJob(_ context.Context, _, jobID string) error {
	if h.rt == nil || h.rt.Ext == nil || h.rt.Ext.BgJobs == nil {
		return errors.New("background jobs manager unavailable")
	}
	return h.rt.Ext.BgJobs.Kill(jobID, false)
}

func (h *capextBackendHost) JobOutput(ctx context.Context, sid, jobID string) (string, error) {
	if h.rt == nil || h.rt.Ext == nil || h.rt.Ext.BgJobs == nil {
		return "", errors.New("background jobs manager unavailable")
	}
	res, err := h.rt.Ext.BgJobs.ReadOutput(ctx, sid, jobID, false)
	return res.Output, err
}

func (h *capextBackendHost) ScratchDir(_ context.Context, sid string) (string, error) {
	if h.rt == nil || h.rt.Data == nil || h.rt.Data.ScratchMgr == nil {
		return "", errors.New("scratch manager unavailable")
	}
	return h.rt.Data.ScratchMgr.EnsureSessionDir(sid)
}

func (h *capextBackendHost) ListWakeups(_ context.Context, sid string) (any, error) {
	if h.rt == nil || h.rt.Ext == nil || h.rt.Ext.Wakeups == nil {
		return []any{}, nil
	}
	return h.rt.Ext.Wakeups.List(sid), nil
}

func (h *capextBackendHost) ScheduleWakeup(_ context.Context, req capext.WakeupScheduleRequest) (capext.WakeupInfo, error) {
	if h.rt == nil || h.rt.Ext == nil || h.rt.Ext.Wakeups == nil {
		return capext.WakeupInfo{}, errors.New("wakeups manager unavailable")
	}
	reason, cron := cmp.Or(strings.TrimSpace(req.Reason), "plugin wakeup"), strings.TrimSpace(req.CronExpr)
	if cron != "" {
		e, err := h.rt.Ext.Wakeups.CreateCron(req.SessionID, req.CallID, cron, req.Prompt, reason, req.Recurring)
		if err != nil {
			return capext.WakeupInfo{}, err
		}
		return capext.WakeupInfo{
			ID:        e.ID,
			SessionID: e.SessionID,
			Kind:      string(e.Kind),
			CronExpr:  e.CronExpr,
			Recurring: e.Recurring,
			Prompt:    e.Prompt,
			Reason:    e.Reason,
			NextAt:    formatOptionalUTC(e.NextAt),
			ExpiresAt: formatOptionalUTC(e.ExpiresAt),
		}, nil
	}
	e, clamped, err := h.rt.Ext.Wakeups.ScheduleWakeup(req.SessionID, req.CallID, req.DelaySeconds, req.Prompt, reason)
	if err != nil {
		return capext.WakeupInfo{}, err
	}
	return capext.WakeupInfo{
		ID:        e.ID,
		SessionID: e.SessionID,
		Kind:      string(e.Kind),
		Prompt:    e.Prompt,
		Reason:    e.Reason,
		NextAt:    formatOptionalUTC(e.NextAt),
		ExpiresAt: formatOptionalUTC(e.ExpiresAt),
		Clamped:   clamped,
	}, nil
}

func (h *capextBackendHost) CancelWakeup(_ context.Context, sid, wid string) error {
	if h.rt == nil || h.rt.Ext == nil || h.rt.Ext.Wakeups == nil {
		return errors.New("wakeups manager unavailable")
	}
	if _, ok := h.rt.Ext.Wakeups.Delete(sid, wid); !ok {
		return fmt.Errorf("wakeup %q not found: %w", wid, os.ErrNotExist)
	}
	return nil
}

// bindPluginExtendedCapabilities 在纯后端能力宿主之上叠加会话控制、代管、模型补全、桌面抓屏、废纸篓与 AgentRegistry 模型/强刷 UI 桥接。
func (a *app) bindPluginExtendedCapabilities(pluginRT *pluginruntime.Runtime, store *session.Store) {
	a.bindPluginExtendedCapabilitiesWithRoleStore(pluginRT, store, nil)
}

func (a *app) bindPluginExtendedCapabilitiesWithRoleStore(pluginRT *pluginruntime.Runtime, store *session.Store, roleStore *collabRolePolicyStore) {
	if a == nil || a.RT == nil || pluginRT == nil {
		return
	}
	a.bindExternalEngineModels(pluginRT)
	if reg := pluginRT.AgentRegistry(); reg != nil && a.RT.Ext != nil && a.RT.Ext.Plugins != nil {
		a.RT.Ext.Plugins.SetExternalEngineEnricher(func(pluginID string) (out []stateplugins.PluginEngineOverview) {
			cwd := a.CurrentSessionCWD()
			for _, ag := range reg.ListAgents() {
				if ag.Builtin || ag.PluginID != pluginID {
					continue
				}
				out = append(out, stateplugins.PluginEngineOverview{
					AgentID: ag.ID, EngineID: ag.EngineID, DisplayName: ag.DisplayName, ModelMode: string(ag.ModelMode),
					Status: string(ag.Status), ModelCount: ag.ModelCount, CommandCount: len(reg.SlashCommands(ag.ID, cwd)),
					FromCache: ag.FromCache, LastError: ag.LastError,
					Refresh: setproviders.NewExternalEngineProbeAction(&a.App, &a.settings.providers, ag.DisplayName, func(ctx context.Context, pCWD string) (int, error) {
						m, err := reg.RefreshAgent(ctx, ag.ID, pCWD)
						return len(m), err
					}),
				})
			}
			return out
		})
	}
	pluginRT.BindExtendedCapabilities(a.buildCapextDepsWithRoleStore(store, roleStore))
	bh := newCapextBackendHost(a.RT, store, a.DataDir, a.ProviderRegistry)
	uiHost := &capextHost{app: a, rt: a.RT, store: store, dataDir: a.DataDir}
	hs := bh.hostServices()
	hs.Changed = func() {
		a.RT.PostUI(func() { turnhost.SyncMCPServersForApp(&a.App, false) })
	}
	hs.Plan = func(ctx context.Context, _, sid string, open bool) (json.RawMessage, error) {
		var plan *workflow.UnifiedPlan
		if err := uiHost.runUI(ctx, func() {
			if sid == "" {
				sid = a.ActiveSessionID()
			}
			plan = a.AgentRuntime.Workflow.Plans.ActivePlan(sid)
		}); err != nil {
			return nil, err
		}
		if plan == nil && store != nil {
			messages, err := store.Messages(ctx, sid)
			if err != nil {
				return nil, err
			}
			plan = workflow.LatestUnifiedPlan(messages)
		}
		if open && plan != nil {
			if err := uiHost.runUI(ctx, func() {
				a.openPlanPanel(sid, "", plan.Title, plan.PlanFile, plan.RenderMarkdown())
			}); err != nil {
				return nil, err
			}
		}
		return json.Marshal(map[string]any{"sessionId": sid, "plan": plan, "opened": open && plan != nil})
	}
	pluginRT.BindHostServices(hs)
}

func (a *app) buildCapextDeps(store *session.Store) capext.Deps {
	return a.buildCapextDepsWithRoleStore(store, nil)
}

func (a *app) buildCapextDepsWithRoleStore(store *session.Store, roleStore *collabRolePolicyStore) capext.Deps {
	bh := newCapextBackendHost(a.RT, store, a.DataDir, a.ProviderRegistry)
	h := &capextHost{app: a, rt: a.RT, store: bh.store, dataDir: bh.dataDir}
	deps := bh.buildCapextDeps()
	deps.SessionOps = h
	deps.PeerOps = h
	deps.StewardOps = capextStewardOps{h}
	deps.ModelOps = h
	deps.ChangesOps = h
	deps.DesktopOps = a.screenHost
	a.bindCollabWorktreeCapextDeps(&deps, bh.store)
	a.bindCollabSubsessionCapextDeps(&deps, bh.store, roleStore)
	deps.TrashFn = func(_ context.Context, path string) error {
		return mygo.Shell.TrashItem(path)
	}
	return deps
}

type capextHost struct {
	app     *app
	rt      *state.Runtime
	store   *session.Store
	dataDir string
}

func (h *capextHost) backend() *capextBackendHost {
	var provReg *providers.Registry
	if h.app != nil {
		provReg = h.app.ProviderRegistry
	}
	return newCapextBackendHost(h.rt, h.store, h.dataDir, provReg)
}

func (h *capextHost) ui(ctx context.Context, fn func() error) (err error) {
	if !h.rt.CallUI(ctx, func() { err = fn() }) {
		return uiDispatchErr(ctx)
	}
	return err
}

func (h *capextHost) runUI(ctx context.Context, fn func()) error {
	return h.ui(ctx, func() error {
		fn()
		return nil
	})
}

func (h *capextHost) ListJobs(ctx context.Context, sid string) (any, error) {
	return h.backend().ListJobs(ctx, sid)
}

func (h *capextHost) StopJob(ctx context.Context, sid, jobID string) error {
	return h.backend().StopJob(ctx, sid, jobID)
}

func (h *capextHost) JobOutput(ctx context.Context, sid, jobID string) (string, error) {
	return h.backend().JobOutput(ctx, sid, jobID)
}

func (h *capextHost) ScratchDir(ctx context.Context, sid string) (string, error) {
	return h.backend().ScratchDir(ctx, sid)
}

func (h *capextHost) ListWakeups(ctx context.Context, sid string) (any, error) {
	return h.backend().ListWakeups(ctx, sid)
}

func (h *capextHost) ScheduleWakeup(ctx context.Context, req capext.WakeupScheduleRequest) (capext.WakeupInfo, error) {
	return h.backend().ScheduleWakeup(ctx, req)
}

func (h *capextHost) CancelWakeup(ctx context.Context, sid, wid string) error {
	return h.backend().CancelWakeup(ctx, sid, wid)
}

func (h *capextHost) ScanUsage(ctx context.Context, req capext.UsageScanRequest) (json.RawMessage, error) {
	return h.backend().ScanUsage(ctx, req)
}

func (h *capextHost) List(ctx context.Context, sid string) (any, error) {
	return h.backend().List(ctx, sid)
}

func (h *capextHost) Include(ctx context.Context, sid, path string) error {
	return h.backend().Include(ctx, sid, path)
}

func (h *capextHost) Revert(ctx context.Context, sid, path string) error {
	var running []string
	if err := h.runUI(ctx, func() { running = turnhost.RunningCWDs(&h.app.App, sid) }); err != nil {
		return err
	}
	return h.backend().revertWithRunningCWDs(ctx, sid, path, running)
}

func (h *capextHost) DeliverLetter(ctx context.Context, letter delivery.PeerLetter) (bool, error) {
	return h.backend().DeliverLetter(ctx, letter)
}

func (h *capextHost) OnLetterSent(_ delivery.PeerLetter, _ delivery.LetterReceipt) {
	if h.rt != nil && h.app != nil {
		h.rt.Dispatch(func() { h.app.Signals.Notify(kit.DomainChat) })
	}
}

func (h *capextBackendHost) listTools(ctx context.Context, sid string) ([]capext.ToolMetaSummary, error) {
	if h.rt == nil || h.rt.Agent == nil || h.rt.Agent.Registry() == nil {
		return []capext.ToolMetaSummary{}, nil
	}
	isTopLevel := true
	if sid != "" && h.store != nil {
		if sum, err := h.store.Get(ctx, sid); err == nil {
			isTopLevel = !sum.IsChild() && !sum.IsSubsession() && sum.SessionKind() == session.SessionKindTop
		}
	}
	var filter agent.SessionToolFilter
	if h.rt.Ext != nil && h.rt.Ext.Plugins != nil {
		filter = h.rt.Ext.Plugins.SessionToolFilter()
	}
	metas := h.rt.Agent.Registry().ToolMetasForSession(sid, isTopLevel, filter)
	out := make([]capext.ToolMetaSummary, 0, len(metas))
	for _, m := range metas {
		out = append(out, capext.ToolMetaSummary{
			Name:     m.Name,
			Kind:     string(m.Kind),
			Plugin:   m.Plugin,
			Category: m.Category,
			Builtin:  m.Builtin,
		})
	}
	return out, nil
}

func (h *capextHost) SteerSession(ctx context.Context, sid, text string) error {
	return h.ui(ctx, func() error {
		_, err := h.app.sendToSessionOnUI(sid, text, commands.DeliverySteer)
		return err
	})
}

func (h *capextHost) DraftSession(ctx context.Context, sid, text string) error {
	return h.runUI(ctx, func() { h.app.sessions.ApplyComposerDraft(sid, text, false, nil) })
}

func (h *capextHost) SendSession(ctx context.Context, sid, text string) (turnID string, err error) {
	return turnID, h.ui(ctx, func() error {
		turnID, err = h.app.sendToSessionOnUI(sid, text, commands.DeliveryFollowUp)
		return err
	})
}

func (h *capextHost) StopSession(ctx context.Context, sid string) error {
	return h.runUI(ctx, func() { h.app.turns.StopSession(sid) })
}

func (h *capextHost) CompactSession(ctx context.Context, sid, inst string) (any, error) {
	err := h.runUI(ctx, func() { h.app.turns.ExecuteCompactForSession(sid, inst, nil, nil) })
	return map[string]any{"scheduled": err == nil, "sessionId": sid}, err
}

func (h *capextHost) ListProjects(ctx context.Context) (out any, err error) {
	return out, h.runUI(ctx, func() { out = slices.Clone(h.app.Projects) })
}

func (h *capextHost) LaunchSession(ctx context.Context, params json.RawMessage) (any, error) {
	sum, prompt, steward, err := h.backend().createSessionRecord(ctx, params)
	if err != nil {
		return nil, err
	}
	h.rt.Dispatch(func() { h.app.sessions.ReloadSessions() })
	if prompt != "" {
		if steward != "" {
			_, err = (capextStewardOps{h}).PostMessage(ctx, steward, sum.ID, prompt, "")
		} else {
			_, err = h.StartSession(ctx, sum.ID, prompt)
		}
	}
	return sum, err
}

func (h *capextHost) StartSession(ctx context.Context, sid, prompt string) (any, error) {
	if h.store != nil {
		if _, err := h.store.Get(ctx, sid); err != nil {
			return nil, err
		}
	}
	turnID, err := h.SendSession(ctx, sid, prompt)
	return map[string]any{"started": err == nil, "sessionId": sid, "turnId": turnID}, err
}

func (h *capextHost) WaitSession(ctx context.Context, sid string, timeout time.Duration) (any, error) {
	return h.backend().WaitSession(ctx, sid, timeout)
}

func (h *capextHost) ReportSession(ctx context.Context, sid string) (any, error) {
	return h.backend().ReportSession(ctx, sid)
}
func (h *capextHost) ListModels(ctx context.Context) (out any, err error) {
	return out, h.runUI(ctx, func() { out = setproviders.FormatCapextModels(h.app.Models) })
}
func (h *capextHost) PendingApproval(ctx context.Context, sid string) (any, error) {
	out := make([]map[string]any, 0)
	return out, h.runUI(ctx, func() {
		for _, pa := range h.app.AgentRuntime.Approvals {
			if pa != nil && (sid == "" || pa.Req.SessionID == sid) {
				out = append(out, map[string]any{
					"id":        pa.Req.ID,
					"callId":    pa.Req.CallID,
					"sessionId": pa.Req.SessionID,
					"kind":      string(pa.Kind),
					"toolName":  pa.Req.ToolName,
					"title":     pa.Req.Title,
					"summary":   pa.Req.Summary,
					"expiresAt": pa.ExpiresAt.UTC().Format(time.RFC3339),
				})
			}
		}
	})
}
func (h *capextHost) Complete(ctx context.Context, req capext.ModelCompleteRequest) (capext.ModelCompleteResponse, error) {
	model, modelID := agent.Model(nil), ""
	if err := h.runUI(ctx, func() { model, modelID = setproviders.ResolveTurnModel(&h.app.App, req.Model) }); err != nil || model == nil {
		return capext.ModelCompleteResponse{}, cmp.Or(err, errors.New("no available model configured"))
	}
	text, inTok, outTok, err := setproviders.RunTextCompletion(ctx, model, req.System, req.Messages, req.MaxTokens)
	return capext.ModelCompleteResponse{Text: text, Model: modelID, InputTokens: inTok, OutputTokens: outTok}, err
}
func (h *capextHost) GenerateImage(ctx context.Context, req capext.ModelImageRequest) (capext.ModelImageResponse, error) {
	client, cfg := (*images.Client)(nil), images.Request{}
	if err := h.runUI(ctx, func() {
		if baseURL, apiKey, modelID := setproviders.ResolveImageModelEndpoint(&h.app.App, &h.app.settings.providers, req.Model); baseURL != "" && modelID != "" {
			client = images.NewClient(h.app.ProviderHTTPClient)
			cfg = images.Request{
				BaseURL:     baseURL,
				APIKey:      apiKey,
				ModelID:     modelID,
				Prompt:      req.Prompt,
				Count:       1,
				AspectRatio: req.Size,
			}
		}
	}); err != nil || client == nil {
		return capext.ModelImageResponse{}, cmp.Or(err, errors.New("no image generation model configured"))
	}
	res, err := client.Generate(ctx, cfg)
	if err != nil || len(res.Images) == 0 {
		return capext.ModelImageResponse{}, cmp.Or(err, errors.New("image generation returned no images"))
	}
	mt, sid := cmp.Or(strings.TrimSpace(res.Images[0].MediaType), "image/png"), cmp.Or(strings.TrimSpace(req.SessionID), sessionops.ImageGenMediaSessionID)
	ref, err := (sessionops.PluginMediaStore{DataDir: h.dataDir}).Save(ctx, sid, mt, res.Images[0].Data)
	return capext.ModelImageResponse{Images: []capext.ImageResult{{Ref: ref, MIME: mt}}, MediaRef: ref, MIME: mt}, err
}

type capextStewardOps struct{ *capextHost }

func (s capextStewardOps) StopSession(ctx context.Context, _, sid string) error {
	return s.capextHost.StopSession(ctx, sid)
}
func (s capextStewardOps) PostMessage(ctx context.Context, pid, sid, text, notice string) (any, error) {
	if n := strings.TrimSpace(notice); n != "" {
		text = "[" + n + "]\n" + text
	}
	var turnID string
	err := s.ui(ctx, func() error {
		v := s.app.Views[sid]
		if v == nil {
			v = &state.SessionView{Id: sid}
			if s.app.Views == nil {
				s.app.Views = map[string]*state.SessionView{}
			}
			s.app.Views[sid] = v
		}
		s.app.turns.DeliverBackgroundBatchToView(v, text, &session.RecordDeliveryMeta{Kind: "steward", FromPlugin: pid})
		turnID = fmt.Sprintf("turn-%s-%d", sid, time.Now().UnixNano())
		return nil
	})
	return map[string]any{"posted": err == nil, "sessionId": sid, "pluginId": pid, "turnId": turnID}, err
}

var stewardApprovalDecisions = map[string]agent.ApprovalDecision{
	"once":       agent.DecisionAllowOnce,
	"allow_once": agent.DecisionAllowOnce,
	"reject":     agent.DecisionDeny,
	"deny":       agent.DecisionDeny,
}

func (s capextStewardOps) RespondApproval(ctx context.Context, pid, sid, approvalID, decision string) error {
	dec, ok := stewardApprovalDecisions[strings.ToLower(strings.TrimSpace(decision))]
	if !ok {
		return fmt.Errorf("steward approval only allows allow_once/deny, got %q: %w", decision, os.ErrPermission)
	}
	return s.ui(ctx, func() error {
		pa := findPendingApproval(s.app.AgentRuntime.Approvals, sid, approvalID)
		if pa == nil {
			return fmt.Errorf("approval %q not found: %w", approvalID, os.ErrNotExist)
		}
		if pa.Kind != "" && pa.Kind != statewf.RequestKindApproval {
			return fmt.Errorf("request %q is not an approval request: %w", approvalID, os.ErrPermission)
		}
		scope := sidebarproj.ScopeForSession(&s.app.App, pa.Req.SessionID)
		scope.DataDir = cmp.Or(strings.TrimSpace(scope.DataDir), s.dataDir)
		if isEsc, isDataDir := agent.IsProtectedApproval(scope, pa.Req); pa.Req.IsEscalation || isEsc || isDataDir {
			return fmt.Errorf("steward cannot approve escalation or protected data-dir request: %w", os.ErrPermission)
		}
		if pa.Req.RecordAnswerer != nil {
			pa.Req.RecordAnswerer(pid)
		}
		chattools.ResolveApproval(&s.app.App, approvalID, dec)
		return nil
	})
}
func (s capextStewardOps) AnswerHuman(ctx context.Context, pid, sid, reqID string, answer json.RawMessage) error {
	return s.ui(ctx, func() error {
		target := findPendingApproval(s.app.AgentRuntime.Approvals, sid, reqID)
		if target == nil {
			return fmt.Errorf("human request %q not found", reqID)
		}
		target.AnsweredBy = pid
		if target.Kind == statewf.RequestKindPlan {
			var r statewf.PlanReply
			if err := json.Unmarshal(answer, &r); err != nil {
				return err
			}
			r.EnableAuto = false
			turnhost.ResolvePlanApproval(&s.app.App, reqID, r)
			return nil
		}
		var r statewf.AskUserReply
		if err := json.Unmarshal(answer, &r); err != nil || (r.Answer == nil && !r.Skipped && !r.Declined) {
			if err = json.Unmarshal(answer, &r.Answer); err != nil {
				return err
			}
		}
		turnhost.ResolveAskUser(&s.app.App, reqID, r)
		return nil
	})
}
func findPendingApproval(list []*state.PendingApproval, sid, id string) *state.PendingApproval {
	for _, pa := range list {
		if pa != nil && pa.Req.ID == id && (sid == "" || pa.Req.SessionID == sid) {
			return pa
		}
	}
	return nil
}
func (a *app) handleDraftInSessionHostAction(sid, text string, act uischema.HostAction) {
	var attachPaths []string
	rawRefs, _ := act.Payload["attachMediaRefs"].([]any)
	for _, item := range rawRefs {
		if ref, _ := item.(string); strings.TrimSpace(ref) != "" {
			if absPath, _, err := (sessionops.PluginMediaStore{DataDir: a.DataDir}).ResolveMediaFile(ref); err == nil {
				attachPaths = append(attachPaths, absPath)
			}
		}
	}
	a.sessions.ApplyComposerDraft(sid, text, act.Payload["append"] == true, attachPaths)
	if win := a.mainWin.Load(); act.Payload["focusWindow"] == true && win != nil {
		win.Show()
		win.Focus()
	}
}
func (b *externalCommandMentionBridge) executeExternalCommand(sessionID, fullName, args string) bool {
	if fullName == "" || b.rt == nil || b.pluginRT == nil || b.pluginRT.CommandHub() == nil {
		return false
	}
	sid, hub, rt := cmp.Or(strings.TrimSpace(sessionID), b.app.ActiveSessionID()), b.pluginRT.CommandHub(), b.rt
	cwd := b.app.SessionCWD(sid)
	rt.Spawn(func() {
		cmdCtx, cancel := context.WithTimeout(cmp.Or(rt.LifeCtx, context.Background()), 15*time.Second)
		resp, _, err := hub.Execute(cmdCtx, fullName, args, sid, cwd)
		cancel()
		rt.Dispatch(func() {
			if err != nil {
				b.app.PushToast(ui.Toast{Title: fmt.Sprintf("%s: %v", fullName, err), Type: "error"})
				return
			}
			if p := strings.TrimSpace(resp.Prompt); p != "" {
				b.app.sessions.ApplyComposerDraft(sid, p, false, nil)
			}
			b.app.applyExternalCommandData(b.listCommands(), fullName, resp.Data)
			if out := strings.TrimSpace(resp.Output); out != "" {
				b.app.PushToast(ui.Toast{Title: out, Type: "info"})
			}
		})
	})
	return true
}
