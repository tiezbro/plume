// collab_wire.go 将 L1 delivery.CollabHub 接入桌面端主线程调度与 Agent 步骤边界，
// 并提供 capextBackendHost 的纯后端用量扫描与文件变更追踪能力及 HTML 插件请求审批桥接。
package shell

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	chattools "plume/internal/app/chat/tools"
	"plume/internal/app/shell/turnhost"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/commands"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/infra/locales"
	collabsessions "plume/internal/plugin/builtin/collab/sessions"
	collabspawnsession "plume/internal/plugin/builtin/collab/spawnsession"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
)

func (a *app) wireCollabHub() {
	if a == nil || a.RT == nil {
		return
	}
	rt, hub := a.RT, a.RT.Collab.Hub()
	if rt.Agent != nil && hub != nil {
		rt.Agent.SetCollabHub(hub)
	}
	if a.turns != nil {
		a.turns.WakeCollabSession = a.wakeCollabSessionOnUI
	}
	if a.sessions != nil && hub != nil {
		a.sessions.OnSessionLoaded = func(sid string) {
			if hub.ReadyCount(sid) > 0 {
				a.wakeCollabSessionOnUI(sid)
			}
		}
	}
	if hub != nil {
		notifyChat := func(_ string, _ []delivery.PeerLetter) { rt.Dispatch(func() { a.Signals.Notify(kit.DomainChat) }) }
		hub.SetCallbacks(delivery.CollabHubCallbacks{
			OnWake: func(sessionID string, _ delivery.ReadyKind) {
				if strings.TrimSpace(sessionID) != "" {
					rt.Dispatch(func() { a.wakeCollabSessionOnUI(sessionID) })
				}
			},
			OnAutoWakeLimitHit: func(sessionID string) {
				if strings.TrimSpace(sessionID) != "" {
					rt.Dispatch(func() {
						a.PushToast(ui.Toast{
							ID: "collab-autowake-limit-" + sessionID, Type: "warning", Action: locales.AppToastJump(),
							Title:    fmt.Sprintf("%s · %d", a.sessions.SessionTitleByID(sessionID), delivery.AutoWakeLimit),
							OnAction: func() { a.sessions.OpenSession(sessionID) },
						})
					})
				}
			},
			OnLetterHeld: notifyChat, OnLetterClosed: notifyChat,
		})
	}
	if ledger := rt.Collab.Ledger(); ledger != nil {
		store := rt.Data.Store
		ledger.SetOnChange(func(rec delivery.LetterReceipt) {
			capext.HandleLetterLedgerChange(ledger, rec)
			rt.Spawn(func() {
				ctx, cancel := context.WithTimeout(cmp.Or(rt.LifeCtx, context.Background()), 5*time.Second)
				defer cancel()
				a.invokeRunningPluginUIRPC(ctx, collabsessions.PluginID, collabsessions.SendMessageCardSlotID,
					rec.Letter.FromSessionID, capext.PeerLetterChangedRPCMethod, capext.BuildPeerLetterChangedPayload(ctx, store, rec))
			})
		})
	}
	if store := rt.Data.Store; store != nil {
		rt.OnClose(store.OnTruncated(func(sessionID string, removedToolCallIDs []string) {
			if sessionID != "" {
				if rt.Agent != nil {
					rt.Agent.ResetRepetitionWatch(sessionID)
				}
				if h := rt.Collab.Hub(); h != nil {
					for _, callID := range removedToolCallIDs {
						if callID != "" {
							h.InvalidateItem(sessionID, callID)
						}
					}
				}
			}
		}))
	}
}
func (a *app) invokeRunningPluginUIRPC(ctx context.Context, pluginID, surfaceID, sessionID, method string, payload any) {
	if pRT := a.pluginRT.Load(); pRT != nil {
		if gen, ok := pRT.InstanceGeneration(pluginID); ok && gen != "" {
			if argsRaw, err := json.Marshal(payload); err == nil {
				_, err = pRT.InvokeUIRPC(ctx, pluginID, "", 0, pluginapi.UIRPCRequest{
					SurfaceID: surfaceID, SessionID: sessionID, Method: method, Args: argsRaw,
				})
				logCollabErr(method, sessionID, err)
			}
		}
	}
}
func (a *app) callUISync(ctx context.Context, fn func()) error {
	if a == nil || a.RT == nil {
		return errors.New("host runtime unavailable")
	}
	if !a.RT.CallUI(ctx, fn) {
		return uiDispatchErr(ctx)
	}
	return nil
}
func (a *app) stopCollabSessionSync(ctx context.Context, sessionID string) error {
	if a != nil && a.turns != nil {
		return a.callUISync(ctx, func() { a.turns.StopSession(sessionID) })
	}
	return nil
}
func (a *app) sendCollabParentSync(ctx context.Context, parentID, text string, deliver commands.Delivery) (string, error) {
	turnID, sendErr := "", error(nil)
	if err := a.callUISync(ctx, func() { turnID, sendErr = a.sendToSessionOnUI(parentID, text, deliver) }); err != nil {
		return "", err
	}
	return turnID, sendErr
}
func (a *app) ensureCollabSessionViewOnUI(sid string) *state.SessionView {
	if a.Views == nil {
		a.Views = map[string]*state.SessionView{}
	}
	if a.Views[sid] == nil {
		a.Views[sid] = &state.SessionView{Id: sid, GroupExpanded: map[string]bool{}, QnavHovered: -1}
	}
	return a.Views[sid]
}
func (a *app) findModelByIDOrModelID(id string) (state.ComposerModel, bool) {
	if id = strings.TrimSpace(id); id != "" {
		if idx := a.ModelIndexByID(id); idx >= 0 {
			return a.Models[idx], true
		}
		if idx := slices.IndexFunc(a.Models, func(m state.ComposerModel) bool { return m.ModelID == id }); idx >= 0 {
			return a.Models[idx], true
		}
	}
	return state.ComposerModel{}, false
}
func (a *app) resolveTopLevelSpawnModel(sessionID, pinnedID string) (state.ComposerModel, bool) {
	if strings.TrimSpace(pinnedID) != "" {
		return a.findModelByIDOrModelID(pinnedID)
	}
	own, cwd, proj := "", strings.TrimSpace(a.SessionCWD(sessionID)), ""
	if sum, ok := a.FindSession(sessionID); ok {
		own, cwd = strings.TrimSpace(sum.Model), cmp.Or(strings.TrimSpace(sum.CWD), cwd)
	}
	if cwd != "" && a.ProjectModelOverrideFor != nil {
		proj = strings.TrimSpace(a.ProjectModelOverrideFor(cwd).DefaultModel)
	}
	for _, cand := range []string{own, proj, strings.TrimSpace(a.Prefs.Model)} {
		if idx := a.ModelIndexByID(cand); cand != "" && idx >= 0 {
			return a.Models[idx], true
		}
	}
	return a.ActiveModel()
}

// onSpawnOfferPending 将 spawnsession 发起的另开会话 Offer 推入统一审批队列，复用黄点、等待文案、失焦通知与防叠层互斥。
func (a *app) onSpawnOfferPending(ctx context.Context, req capext.SubsessionOfferPendingRequest) error {
	return a.callUISync(ctx, func() {
		var expiresAt time.Time
		if req.ExpiresAtUnixMs > 0 {
			expiresAt = time.UnixMilli(req.ExpiresAtUnixMs)
		}
		offerID, sid := req.OfferID, req.SessionID
		pa := &state.PendingApproval{
			Kind: statewf.RequestKindOffer, WaitingText: req.WaitingText, ExpiresAt: expiresAt,
			Req: agent.ApprovalRequest{
				ID: offerID, CallID: req.ToolCallID, SessionID: sid,
				ToolName: collabspawnsession.ToolSpawnSession, Title: req.Title, Summary: req.Title,
			},
			OnDismiss: func() {
				a.invokeCollabUIRPCAsync(collabspawnsession.PluginID, collabspawnsession.OfferRequestSlotID, sid, "offer.dismiss", map[string]any{"offerId": offerID})
			},
		}
		a.AgentRuntime.Approvals = slices.DeleteFunc(a.AgentRuntime.Approvals, func(cur *state.PendingApproval) bool {
			return cur != nil && cur.Req.ID == offerID
		})
		a.AgentRuntime.Approvals = append(a.AgentRuntime.Approvals, pa)
		a.NotifyApprovalDesktop(sid, offerID, locales.NotifyDesktopApprovalTitle(), cmp.Or(req.Title, req.WaitingText))
		a.Signals.Notify(kit.DomainChat, kit.DomainSidebar, kit.DomainOverlays)
	})
}

// onSpawnOfferResolved 在 Offer 结案、超时或撤回时将其从宿主审批队列移除并清理折叠态。
func (a *app) onSpawnOfferResolved(ctx context.Context, req capext.SubsessionOfferResolvedRequest) error {
	if oid := strings.TrimSpace(req.OfferID); oid != "" {
		return a.callUISync(ctx, func() {
			a.AgentRuntime.Approvals = slices.DeleteFunc(a.AgentRuntime.Approvals, func(pa *state.PendingApproval) bool {
				if pa != nil && pa.Req.ID == oid {
					a.ClearCollapsedApprovalID(oid)
					return true
				}
				return false
			})
			a.Signals.Notify(kit.DomainChat, kit.DomainSidebar, kit.DomainOverlays)
		})
	}
	return nil
}

// wakeCollabSessionOnUI 仅在主线程调用：若目标会话空闲且模型可用，则取出协作就绪批次并启动一轮后台跟进；
// 若会话正在运行则保留在 ready 队列，由 Agent.SendTurn 在下一个步骤边界消费。
func (a *app) wakeCollabSessionOnUI(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || a == nil || a.RT == nil || a.RT.Collab == nil || a.RT.Collab.Hub() == nil || a.turns == nil {
		return
	}
	if summary, found := a.FindSession(sid); !found || summary.Archived {
		return
	}
	v := a.Views[sid]
	if v != nil && v.Cancel != nil {
		// 外部引擎运行中优先经 SteerEngineTurn 实时注入；原生引擎继续留待 Agent.SendTurn 步骤边界消费。
		a.turns.TrySteerActiveEngineCollab(v, a.RT.Collab.Hub())
		return
	} else if _, ok := a.ModelForSession(sid); !ok || (v != nil && (v.Disposed || v.Loading || v.Truncating || v.Compacting)) {
		return
	}
	if v == nil {
		if a.RT.Collab.Hub().ReadyCount(sid) == 0 {
			return
		}
		// 存在持久化存储时先走正式加载流程，防止空壳 SessionView 占坑后导致历史消息与队列在 UI 中隐身。
		if a.RT.Data.Store != nil && a.sessions != nil {
			a.sessions.ShowSession(sid)
			return
		}
		v = a.ensureCollabSessionViewOnUI(sid)
	}
	batch, ok := a.RT.Collab.Hub().ConsumeBoundary(sid, true, nil, true)
	if !ok || batch.Empty() {
		return
	}
	var meta *session.RecordDeliveryMeta
	if ds, hasMeta := batch.DeliverySummary(); hasMeta {
		meta = &session.RecordDeliveryMeta{Kind: ds.Kind, SourceSession: ds.SourceSession, Status: ds.Status, Summary: ds.Summary, Details: ds.Details}
	}
	a.turns.DeliverBackgroundBatchToView(v, batch.Text, meta)
	if v.Cancel == nil && len(v.Queue) == 0 {
		a.RT.Collab.Hub().RestoreHeld(sid, batch)
	}
}
func (h *capextBackendHost) hostServices() pluginruntime.HostServices {
	return pluginruntime.HostServices{Plan: h.queryStoredPlan}
}
func (h *capextBackendHost) queryStoredPlan(ctx context.Context, _, sid string, open bool) (json.RawMessage, error) {
	if sid = strings.TrimSpace(sid); sid == "" && h.rt != nil {
		sid = strings.TrimSpace(h.rt.CurrentSessionID())
	}
	var plan *workflow.UnifiedPlan
	if h.store != nil && sid != "" {
		msgs, err := h.store.Messages(ctx, sid)
		if err != nil {
			return nil, err
		}
		plan = workflow.LatestUnifiedPlan(msgs)
	}
	if open && plan != nil {
		return nil, errors.New("ui plan panel unavailable")
	}
	return json.Marshal(map[string]any{"sessionId": sid, "plan": plan, "opened": false})
}
func (h *capextBackendHost) createSessionRecord(ctx context.Context, params json.RawMessage) (session.Summary, string, string, error) {
	if h.store == nil {
		return session.Summary{}, "", "", errors.New("session store unavailable")
	}
	var in struct {
		session.CreateOptions
		Prompt string
	}
	if len(params) > 0 && json.Unmarshal(params, &in) != nil {
		return session.Summary{}, "", "", errors.New("invalid launch session params")
	}
	title := strings.TrimSpace(in.Title)
	in.Title, in.TitleEdited = title, title != ""
	in.Steward, in.AllowReportWithoutToolCall = capext.SessionStewardFromContext(ctx), false
	sum, err := h.store.CreateWithOptions(ctx, in.CreateOptions)
	return sum, strings.TrimSpace(in.Prompt), in.Steward, err
}
func (h *capextBackendHost) LaunchSession(ctx context.Context, params json.RawMessage) (any, error) {
	sum, prompt, _, err := h.createSessionRecord(ctx, params)
	if err == nil && prompt != "" {
		return sum, errors.New("ui session controller unavailable")
	}
	return sum, err
}
func (h *capextBackendHost) WaitSession(ctx context.Context, sid string, timeout time.Duration) (any, error) {
	if _, hasDL := ctx.Deadline(); !hasDL && timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if h.rt != nil && h.rt.Agent != nil {
		done := make(chan struct{})
		h.rt.Agent.DeliveryBus().OnIdle(sid, func() { close(done) })
		select {
		case <-done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return h.ReportSession(ctx, sid)
}
func (h *capextBackendHost) ReportSession(ctx context.Context, sid string) (any, error) {
	if h.store == nil {
		return nil, errors.New("session store unavailable")
	}
	sum, err := h.store.Get(ctx, sid)
	var msgs []llm.Message
	if err == nil {
		msgs, err = h.store.Messages(ctx, sid)
	}
	if err != nil {
		return nil, err
	}
	lastReply, status := "", "idle"
	for i := len(msgs) - 1; i >= 0 && lastReply == ""; i-- {
		if msgs[i].Role == llm.RoleAssistant {
			lastReply = strings.TrimSpace(msgs[i].Text())
		}
	}
	if h.rt != nil && h.rt.Agent != nil {
		status = string(h.rt.Agent.DeliveryBus().State(sid))
	}
	ctxRec, _ := h.store.Context(ctx, sid)
	return map[string]any{
		"sessionId": sum.ID, "title": sum.Title, "status": status, "planMode": ctxRec.PlanMode,
		"running":      status == string(delivery.StateRunning) || status == string(delivery.StateBackground),
		"messageCount": len(msgs), "lastReply": lastReply,
	}, nil
}
func (h *capextBackendHost) ListModels(_ context.Context) (any, error) {
	out := make([]map[string]any, 0)
	if h.provReg != nil {
		for _, p := range h.provReg.Providers() {
			if p.Enabled {
				for _, m := range p.Models {
					out = append(out, map[string]any{
						"id": p.ID + "/" + m.ModelID, "providerId": p.ID, "modelId": m.ModelID,
						"name": cmp.Or(m.Name, m.ModelID), "provider": cmp.Or(p.Name, p.ID),
						"contextTokens": m.ContextWindow, "supportsThinking": m.SupportsThinking,
						"supportsImages": m.SupportsImages, "supportsTools": m.SupportsTools,
					})
				}
			}
		}
	}
	return out, nil
}
func errUIControllerUnavailable() error { return errors.New("ui session controller unavailable") }
func (*capextBackendHost) SteerSession(context.Context, string, string) error {
	return errUIControllerUnavailable()
}
func (*capextBackendHost) DraftSession(context.Context, string, string) error {
	return errUIControllerUnavailable()
}
func (*capextBackendHost) SendSession(context.Context, string, string) (string, error) {
	return "", errUIControllerUnavailable()
}
func (*capextBackendHost) StopSession(context.Context, string) error {
	return errUIControllerUnavailable()
}
func (*capextBackendHost) CompactSession(context.Context, string, string) (any, error) {
	return nil, errUIControllerUnavailable()
}
func (*capextBackendHost) StartSession(context.Context, string, string) (any, error) {
	return nil, errUIControllerUnavailable()
}
func (*capextBackendHost) ListProjects(context.Context) (any, error) {
	return nil, errUIControllerUnavailable()
}
func (*capextBackendHost) PendingApproval(context.Context, string) (any, error) {
	return nil, errUIControllerUnavailable()
}
func (*capextBackendHost) Complete(context.Context, capext.ModelCompleteRequest) (capext.ModelCompleteResponse, error) {
	return capext.ModelCompleteResponse{}, errors.New("no available model configured")
}
func (*capextBackendHost) GenerateImage(context.Context, capext.ModelImageRequest) (capext.ModelImageResponse, error) {
	return capext.ModelImageResponse{}, errors.New("no image generation model configured")
}
func parseUsageMs(raw string, unixSec int64) int64 {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UnixMilli()
	}
	return max(int64(0), unixSec) * 1000
}
func (h *capextBackendHost) ScanUsage(ctx context.Context, req capext.UsageScanRequest) (json.RawMessage, error) {
	if h.store == nil {
		return nil, errors.New("session store unavailable")
	}
	recs, err := h.store.QuerySpend(ctx, parseUsageMs(req.SinceRFC, req.SinceUnix), parseUsageMs(req.UntilRFC, req.UntilUnix))
	if err != nil {
		return nil, err
	}
	return capext.BuildUsageScanResponse(recs, req)
}
func (h *capextBackendHost) collectChanges(ctx context.Context, sid string) (session.Summary, filechanges.Summary, error) {
	if h.rt == nil || h.rt.Data == nil || h.rt.Data.FileChanges == nil || h.store == nil {
		return session.Summary{}, filechanges.Summary{}, errors.New("file changes unavailable")
	}
	sum, err := h.store.Get(ctx, sid)
	var msgs []llm.Message
	if err == nil {
		msgs, err = h.store.Messages(ctx, sid)
	}
	if err != nil {
		return sum, filechanges.Summary{}, err
	}
	var refs []*llm.FileChangeRef
	for _, m := range msgs {
		for _, res := range m.ToolResults() {
			if res.Changes != nil {
				refs = append(refs, res.Changes)
			}
		}
	}
	return sum, h.rt.Data.FileChanges.CollectTurnSummary(sid, sum.CWD, refs), nil
}
func (h *capextBackendHost) List(ctx context.Context, sid string) (any, error) {
	_, summary, err := h.collectChanges(ctx, sid)
	return summary.Files, err
}
func (h *capextBackendHost) Include(_ context.Context, sid, path string) error {
	if h.rt == nil || h.rt.Data == nil || h.rt.Data.FileChanges == nil || h.rt.Data.FileChanges.Store == nil {
		return errors.New("file changes unavailable")
	}
	release, cur, stat, warn, err := h.rt.Data.FileChanges.CaptureBeforeToolWrite(path, h.dataDir)
	if err != nil {
		return err
	}
	defer release()
	if warn != "" {
		return errors.New(warn)
	} else if cur == nil {
		return os.ErrNotExist
	}
	_, err = h.rt.Data.FileChanges.Store.Record(sid, path, nil, cur, filechanges.SourceCommand, nil, stat)
	return err
}
func (h *capextBackendHost) Revert(ctx context.Context, sid, path string) error {
	return h.revertWithRunningCWDs(ctx, sid, path, nil)
}
func (h *capextBackendHost) revertWithRunningCWDs(ctx context.Context, sid, path string, running []string) error {
	sum, summary, err := h.collectChanges(ctx, sid)
	if err != nil {
		return err
	}
	want, ids := workspace.Canonical(path), []string(nil)
	for _, f := range summary.Files {
		if workspace.Canonical(f.Path) == want || f.Path == path {
			ids = append(ids, f.ChangeIDs...)
		}
	}
	if len(ids) == 0 {
		return fmt.Errorf("no recorded file changes for %q", path)
	}
	_, err = h.rt.Data.FileChanges.UndoFiles(sid, sum.CWD, ids, running)
	return err
}
func (h *capextBackendHost) LiveStatuses(_ context.Context, sessionIDs []string) map[string]capext.PeerLiveInfo {
	out := make(map[string]capext.PeerLiveInfo, len(sessionIDs))
	if h.rt != nil && h.rt.Agent != nil {
		bus := h.rt.Agent.DeliveryBus()
		for _, sid := range sessionIDs {
			if st := bus.State(sid); st == delivery.StateRunning || st == delivery.StateBackground {
				out[sid] = capext.PeerLiveInfo{Running: true}
			}
		}
	}
	return out
}
func (*capextBackendHost) DeliverLetter(_ context.Context, _ delivery.PeerLetter) (bool, error) {
	return false, nil
}
func (*capextBackendHost) OnLetterSent(_ delivery.PeerLetter, _ delivery.LetterReceipt) {}
func (h *capextHost) LiveStatuses(ctx context.Context, sessionIDs []string) map[string]capext.PeerLiveInfo {
	if len(sessionIDs) == 0 {
		return map[string]capext.PeerLiveInfo{}
	}
	if h.rt == nil || h.app == nil {
		return h.backend().LiveStatuses(ctx, sessionIDs)
	}
	out := make(map[string]capext.PeerLiveInfo, len(sessionIDs))
	if err := h.runUI(ctx, func() {
		for _, sid := range sessionIDs {
			v := h.app.Views[sid]
			info := capext.PeerLiveInfo{Running: v != nil && (v.Cancel != nil || v.Loading)}
			if ent := h.app.Workspace.WorkspaceCache[strings.TrimSpace(h.app.SessionCWD(sid))]; ent != nil && ent.GitStatus.IsRepo {
				info.WorktreeBranch = strings.TrimSpace(ent.GitStatus.Branch)
			}
			if info.Running || info.WorktreeBranch != "" {
				out[sid] = info
			}
		}
		for _, pa := range h.app.AgentRuntime.Approvals {
			if pa == nil {
				continue
			}
			if sid := strings.TrimSpace(pa.Req.SessionID); slices.Contains(sessionIDs, sid) {
				info := out[sid]
				info.WaitingApproval = true
				info.WaitingReason = cmp.Or(info.WaitingReason, strings.TrimSpace(pa.Req.Title), strings.TrimSpace(pa.Req.Summary), strings.TrimSpace(pa.Req.ToolName))
				out[sid] = info
			}
		}
	}); err != nil {
		return h.backend().LiveStatuses(ctx, sessionIDs)
	}
	return out
}

// resolvePluginUIRequest 统一处理隔离 HTML 视图经 window.plume.resolveRequest 提交的人工审批、问答与计划决议。
func (a *app) resolvePluginUIRequest(ctx context.Context, _, _, requestID, decision string, payload json.RawMessage) (json.RawMessage, error) {
	reqID := strings.TrimSpace(requestID)
	if a == nil || a.RT == nil {
		return nil, errors.New("host runtime unavailable")
	} else if reqID == "" {
		return nil, errors.New("requestId is required")
	}
	var opErr error
	if err := a.callUISync(ctx, func() {
		pa := findPendingApproval(a.AgentRuntime.Approvals, "", reqID)
		if pa == nil {
			opErr = fmt.Errorf("request %q not found: %w", reqID, os.ErrNotExist)
			return
		}
		dec, trimmed := strings.ToLower(strings.TrimSpace(decision)), bytes.TrimSpace(payload)
		switch pa.Kind {
		case "", statewf.RequestKindApproval:
			if resolved, err := a.resolvePluginApprovalDecision(pa, dec, trimmed); err != nil {
				opErr = err
			} else {
				chattools.ResolveApprovalWithHost(&a.App, &a.chat.tools, reqID, resolved)
			}
		case statewf.RequestKindQuestion:
			r := statewf.AskUserReply{Declined: dec == "decline"}
			if !r.Declined && len(trimmed) > 0 && (json.Unmarshal(trimmed, &r) != nil || (r.Answer == nil && !r.Skipped && !r.Declined)) {
				if opErr = json.Unmarshal(trimmed, &r.Answer); opErr != nil {
					return
				}
			}
			turnhost.ResolveAskUser(&a.App, &a.turnHost, reqID, r)
		case statewf.RequestKindPlan:
			r := statewf.PlanReply{Declined: dec == "decline"}
			if !r.Declined {
				if len(trimmed) > 0 && json.Unmarshal(trimmed, &r) != nil {
					opErr = errors.New("invalid plan reply payload")
					return
				}
				if dec == "allowauto" {
					r.Accept, r.EnableAuto = true, true
				} else if !r.Declined && !r.Accept && strings.TrimSpace(r.Feedback) == "" {
					r.Accept = true
				}
				if r.EnableAuto && a.IsStewardActiveNow() {
					opErr = fmt.Errorf("steward active: allowAuto is forbidden: %w", os.ErrPermission)
					return
				}
			}
			turnhost.ResolvePlanApproval(&a.App, &a.turnHost, reqID, r)
		default:
			opErr = fmt.Errorf("unsupported request kind %q", pa.Kind)
		}
	}); err != nil || opErr != nil {
		return nil, cmp.Or(err, opErr)
	}
	return marshalHostActionJSON(map[string]any{"ok": true, "requestId": reqID, "decision": decision})
}
func (a *app) resolvePluginApprovalDecision(pa *state.PendingApproval, dec string, trimmed []byte) (agent.ApprovalDecision, error) {
	if len(trimmed) > 0 && (dec == "" || dec == "answer") {
		var body map[string]string
		if json.Unmarshal(trimmed, &body) == nil && strings.TrimSpace(body["decision"]) != "" {
			dec = strings.ToLower(strings.TrimSpace(body["decision"]))
		}
	}
	switch dec {
	case "decline", "deny", "reject":
		return agent.DecisionDeny, nil
	case "answer", "allow_once", "once", "":
		if a.isProtectedPluginApproval(pa) {
			return agent.DecisionDeny, fmt.Errorf("protected approval cannot be approved by plugin: %w", os.ErrPermission)
		}
		return agent.DecisionAllowOnce, nil
	case "allowauto", "always_allow", "always":
		if a.IsStewardActiveNow() || a.isProtectedPluginApproval(pa) || !pa.Req.AllowAlways {
			return agent.DecisionDeny, fmt.Errorf("always_allow is forbidden for this approval: %w", os.ErrPermission)
		}
		return agent.DecisionAlwaysAllow, nil
	default:
		return agent.DecisionDeny, fmt.Errorf("unsupported approval decision %q", dec)
	}
}
func (a *app) isProtectedPluginApproval(pa *state.PendingApproval) bool {
	if pa == nil || pa.Req.IsEscalation || pa.Req.MustAskHuman {
		return true
	}
	scope := sidebarproj.ScopeForSession(&a.App, pa.Req.SessionID)
	scope.DataDir = cmp.Or(strings.TrimSpace(scope.DataDir), a.DataDir)
	isEsc, isDataDir := agent.IsProtectedApproval(scope, pa.Req)
	return isEsc || isDataDir
}
func parseHostBadgeCount(payload map[string]any) int {
	for _, k := range []string{"count", "badge", "value"} {
		switch x := payload[k].(type) {
		case float64:
			if !math.IsNaN(x) && !math.IsInf(x, 0) {
				return max(0, int(x))
			}
		case int:
			return max(0, x)
		case int64:
			return max(0, int(x))
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(x)); err == nil {
				return max(0, n)
			}
		}
	}
	return 0
}
