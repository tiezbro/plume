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
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	chattools "plume/internal/app/chat/tools"
	"plume/internal/app/shell/turnhost"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/infra/locales"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
)

func (a *app) wireCollabHub() {
	if a == nil || a.RT == nil {
		return
	}
	hub := a.RT.Collab.Hub()
	if a.RT.Agent != nil && hub != nil {
		a.RT.Agent.SetCollabHub(hub)
	}
	if a.turns != nil {
		a.turns.WakeCollabSession = func(sid string) {
			a.wakeCollabSessionOnUI(sid)
		}
	}
	if a.sessions != nil {
		a.sessions.OnSessionLoaded = func(sid string) {
			if a.RT != nil && a.RT.Collab != nil && a.RT.Collab.Hub() != nil && a.RT.Collab.Hub().ReadyCount(sid) > 0 {
				a.wakeCollabSessionOnUI(sid)
			}
		}
	}
	if hub != nil {
		rt := a.RT
		hub.SetCallbacks(delivery.CollabHubCallbacks{
			OnWake: func(sessionID string, _ delivery.ReadyKind) {
				if strings.TrimSpace(sessionID) == "" {
					return
				}
				rt.Dispatch(func() {
					a.wakeCollabSessionOnUI(sessionID)
				})
			},
			OnAutoWakeLimitHit: func(sessionID string) {
				if strings.TrimSpace(sessionID) == "" {
					return
				}
				rt.Dispatch(func() {
					title := a.sessions.SessionTitleByID(sessionID)
					a.PushToast(ui.Toast{
						ID:       "collab-autowake-limit-" + sessionID,
						Title:    fmt.Sprintf("%s · %d", title, delivery.AutoWakeLimit),
						Type:     "warning",
						Action:   locales.AppToastJump(),
						OnAction: func() { a.sessions.OpenSession(sessionID) },
					})
				})
			},
			OnLetterHeld: func(_ string, _ []delivery.PeerLetter) {
				rt.Dispatch(func() { a.Signals.Notify(kit.DomainChat) })
			},
			OnLetterClosed: func(_ string, _ []delivery.PeerLetter) {
				rt.Dispatch(func() { a.Signals.Notify(kit.DomainChat) })
			},
		})
	}
	if a.RT.Data.Store != nil {
		rt := a.RT
		rt.OnClose(rt.Data.Store.OnTruncated(func(sessionID string, removedToolCallIDs []string) {
			if sessionID == "" {
				return
			}
			if rt.Agent != nil {
				rt.Agent.ResetRepetitionWatch(sessionID)
			}
			if rt.Collab.Hub() != nil {
				for _, callID := range removedToolCallIDs {
					if callID != "" {
						rt.Collab.Hub().InvalidateItem(sessionID, callID)
					}
				}
			}
		}))
	}
}

// wakeCollabSessionOnUI 仅在主线程调用：若目标会话空闲且模型可用，则取出协作就绪批次并启动一轮后台跟进；
// 若会话正在运行则保留在 ready 队列，由 Agent.SendTurn 在下一个步骤边界消费。
func (a *app) wakeCollabSessionOnUI(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || a == nil || a.RT == nil || a.RT.Collab == nil || a.RT.Collab.Hub() == nil || a.turns == nil {
		return
	}
	summary, found := a.FindSession(sid)
	if !found || summary.Archived {
		return
	}
	v := a.Views[sid]
	if v != nil && v.Cancel != nil {
		// 外部引擎运行中优先经 SteerEngineTurn 实时注入；原生引擎继续留待 Agent.SendTurn 步骤边界消费。
		a.turns.TrySteerActiveEngineCollab(v, a.RT.Collab.Hub())
		return
	}
	if v != nil && (v.Disposed || v.Loading || v.Truncating || v.Compacting) {
		return
	}
	if _, ok := a.ModelForSession(sid); !ok {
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
		if a.Views == nil {
			a.Views = map[string]*state.SessionView{}
		}
		v = &state.SessionView{
			Id:            sid,
			GroupExpanded: map[string]bool{},
			QnavHovered:   -1,
		}
		a.Views[sid] = v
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
	return pluginruntime.HostServices{
		BuiltinEnabled: func(id string) bool {
			return h.rt != nil && h.rt.Ext != nil && h.rt.Ext.Plugins != nil && h.rt.Ext.Plugins.IsEnabled(id)
		},
		Plan: h.queryStoredPlan,
	}
}

func (h *capextBackendHost) queryStoredPlan(ctx context.Context, _, sid string, open bool) (json.RawMessage, error) {
	sid = strings.TrimSpace(sid)
	if sid == "" && h.rt != nil {
		sid = strings.TrimSpace(h.rt.CurrentSessionID())
	}
	var plan *workflow.UnifiedPlan
	if h.store != nil && sid != "" {
		messages, err := h.store.Messages(ctx, sid)
		if err != nil {
			return nil, err
		}
		plan = workflow.LatestUnifiedPlan(messages)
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
	in.Title = title
	in.TitleEdited = title != ""
	in.Steward = capext.SessionStewardFromContext(ctx)
	in.AllowReportWithoutToolCall = false
	sum, err := h.store.CreateWithOptions(ctx, in.CreateOptions)
	if err != nil {
		return session.Summary{}, "", "", err
	}
	return sum, strings.TrimSpace(in.Prompt), in.Steward, nil
}

func (h *capextBackendHost) LaunchSession(ctx context.Context, params json.RawMessage) (any, error) {
	sum, prompt, _, err := h.createSessionRecord(ctx, params)
	if err != nil {
		return nil, err
	}
	if prompt != "" {
		return sum, errors.New("ui session controller unavailable")
	}
	return sum, nil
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
	if err != nil {
		return nil, err
	}
	msgs, err := h.store.Messages(ctx, sid)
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
	return map[string]any{"sessionId": sum.ID, "title": sum.Title, "status": status, "messageCount": len(msgs), "lastReply": lastReply}, nil
}

func (h *capextBackendHost) ListModels(_ context.Context) (any, error) {
	out := make([]map[string]any, 0)
	if h.provReg == nil {
		return out, nil
	}
	for _, p := range h.provReg.Providers() {
		if !p.Enabled {
			continue
		}
		for _, m := range p.Models {
			out = append(out, map[string]any{
				"id":               p.ID + "/" + m.ModelID,
				"providerId":       p.ID,
				"modelId":          m.ModelID,
				"name":             cmp.Or(m.Name, m.ModelID),
				"provider":         cmp.Or(p.Name, p.ID),
				"contextTokens":    m.ContextWindow,
				"supportsThinking": m.SupportsThinking,
				"supportsImages":   m.SupportsImages,
				"supportsTools":    m.SupportsTools,
			})
		}
	}
	return out, nil
}

func (*capextBackendHost) SteerSession(context.Context, string, string) error {
	return errors.New("ui session controller unavailable")
}
func (*capextBackendHost) DraftSession(context.Context, string, string) error {
	return errors.New("ui session controller unavailable")
}
func (*capextBackendHost) SendSession(context.Context, string, string) (string, error) {
	return "", errors.New("ui session controller unavailable")
}
func (*capextBackendHost) StopSession(context.Context, string) error {
	return errors.New("ui session controller unavailable")
}
func (*capextBackendHost) CompactSession(context.Context, string, string) (any, error) {
	return nil, errors.New("ui session controller unavailable")
}
func (*capextBackendHost) StartSession(context.Context, string, string) (any, error) {
	return nil, errors.New("ui session controller unavailable")
}
func (*capextBackendHost) ListProjects(context.Context) (any, error) {
	return nil, errors.New("ui session controller unavailable")
}
func (*capextBackendHost) PendingApproval(context.Context, string) (any, error) {
	return nil, errors.New("ui session controller unavailable")
}
func (*capextBackendHost) Complete(context.Context, capext.ModelCompleteRequest) (capext.ModelCompleteResponse, error) {
	return capext.ModelCompleteResponse{}, errors.New("no available model configured")
}
func (*capextBackendHost) GenerateImage(context.Context, capext.ModelImageRequest) (capext.ModelImageResponse, error) {
	return capext.ModelImageResponse{}, errors.New("no image generation model configured")
}

func (h *capextBackendHost) ScanUsage(ctx context.Context, req capext.UsageScanRequest) (json.RawMessage, error) {
	if h.store == nil {
		return nil, errors.New("session store unavailable")
	}
	parseMs := func(raw string, unixSec int64) int64 {
		if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			return t.UnixMilli()
		}
		if unixSec > 0 {
			return unixSec * 1000
		}
		return 0
	}
	recs, err := h.store.QuerySpend(ctx, parseMs(req.SinceRFC, req.SinceUnix), parseMs(req.UntilRFC, req.UntilUnix))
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
	if err != nil {
		return sum, filechanges.Summary{}, err
	}
	msgs, err := h.store.Messages(ctx, sid)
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
	}
	if cur == nil {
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
	if h.rt == nil || h.rt.Agent == nil {
		return out
	}
	bus := h.rt.Agent.DeliveryBus()
	for _, sid := range sessionIDs {
		if st := bus.State(sid); st == delivery.StateRunning || st == delivery.StateBackground {
			out[sid] = capext.PeerLiveInfo{Running: true}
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
	wanted := make(map[string]struct{}, len(sessionIDs))
	for _, sid := range sessionIDs {
		wanted[sid] = struct{}{}
	}
	if err := h.runUI(ctx, func() {
		for _, sid := range sessionIDs {
			var info capext.PeerLiveInfo
			if v := h.app.Views[sid]; v != nil && (v.Cancel != nil || v.Loading) {
				info.Running = true
			}
			if cwd := strings.TrimSpace(h.app.SessionCWD(sid)); cwd != "" {
				if ent := h.app.Workspace.WorkspaceCache[cwd]; ent != nil && ent.GitStatus.IsRepo {
					info.WorktreeBranch = strings.TrimSpace(ent.GitStatus.Branch)
				}
			}
			if info.Running || info.WorktreeBranch != "" {
				out[sid] = info
			}
		}
		for _, pa := range h.app.AgentRuntime.Approvals {
			if pa == nil {
				continue
			}
			sid := strings.TrimSpace(pa.Req.SessionID)
			if _, ok := wanted[sid]; !ok {
				continue
			}
			info := out[sid]
			info.WaitingApproval = true
			info.WaitingReason = cmp.Or(info.WaitingReason, strings.TrimSpace(pa.Req.Title), strings.TrimSpace(pa.Req.Summary), strings.TrimSpace(pa.Req.ToolName))
			out[sid] = info
		}
	}); err != nil {
		return h.backend().LiveStatuses(ctx, sessionIDs)
	}
	return out
}

// resolvePluginUIRequest 统一处理隔离 HTML 视图经 window.plume.resolveRequest 提交的人工审批、问答与计划决议。
func (a *app) resolvePluginUIRequest(ctx context.Context, _, _, requestID, decision string, payload json.RawMessage) (json.RawMessage, error) {
	if a == nil || a.RT == nil {
		return nil, errors.New("host runtime unavailable")
	}
	reqID := strings.TrimSpace(requestID)
	if reqID == "" {
		return nil, errors.New("requestId is required")
	}
	var opErr error
	if !a.RT.CallUI(ctx, func() {
		pa := findPendingApproval(a.AgentRuntime.Approvals, "", reqID)
		if pa == nil {
			opErr = fmt.Errorf("request %q not found: %w", reqID, os.ErrNotExist)
			return
		}
		dec := strings.ToLower(strings.TrimSpace(decision))
		switch pa.Kind {
		case "", statewf.RequestKindApproval:
			resolved, err := a.resolvePluginApprovalDecision(pa, dec, payload)
			if err != nil {
				opErr = err
				return
			}
			chattools.ResolveApproval(&a.App, reqID, resolved)
		case statewf.RequestKindQuestion:
			var r statewf.AskUserReply
			if dec == "decline" {
				r.Declined = true
			} else if len(bytes.TrimSpace(payload)) > 0 {
				if err := json.Unmarshal(payload, &r); err != nil || (r.Answer == nil && !r.Skipped && !r.Declined) {
					if err = json.Unmarshal(payload, &r.Answer); err != nil {
						opErr = err
						return
					}
				}
			}
			turnhost.ResolveAskUser(&a.App, reqID, r)
		case statewf.RequestKindPlan:
			var r statewf.PlanReply
			if dec == "decline" {
				r.Declined = true
			} else {
				if len(bytes.TrimSpace(payload)) > 0 {
					if err := json.Unmarshal(payload, &r); err != nil {
						opErr = err
						return
					}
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
			turnhost.ResolvePlanApproval(&a.App, reqID, r)
		default:
			opErr = fmt.Errorf("unsupported request kind %q", pa.Kind)
		}
	}) {
		return nil, uiDispatchErr(ctx)
	}
	if opErr != nil {
		return nil, opErr
	}
	return marshalHostActionJSON(map[string]any{"ok": true, "requestId": reqID, "decision": decision})
}

func (a *app) resolvePluginApprovalDecision(pa *state.PendingApproval, dec string, payload json.RawMessage) (agent.ApprovalDecision, error) {
	if len(bytes.TrimSpace(payload)) > 0 {
		var body struct {
			Decision string `json:"decision"`
		}
		if json.Unmarshal(payload, &body) == nil && strings.TrimSpace(body.Decision) != "" && (dec == "" || dec == "answer") {
			dec = strings.ToLower(strings.TrimSpace(body.Decision))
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
		if a.IsStewardActiveNow() {
			return agent.DecisionDeny, fmt.Errorf("steward active: always_allow is forbidden: %w", os.ErrPermission)
		}
		if a.isProtectedPluginApproval(pa) || !pa.Req.AllowAlways {
			return agent.DecisionDeny, fmt.Errorf("protected or non-repeatable approval cannot use always_allow: %w", os.ErrPermission)
		}
		return agent.DecisionAlwaysAllow, nil
	default:
		return agent.DecisionDeny, fmt.Errorf("unsupported approval decision %q", dec)
	}
}

func (a *app) isProtectedPluginApproval(pa *state.PendingApproval) bool {
	if pa == nil || pa.Req.IsEscalation {
		return true
	}
	scope := sidebarproj.ScopeForSession(&a.App, pa.Req.SessionID)
	if strings.TrimSpace(scope.DataDir) == "" {
		scope.DataDir = a.DataDir
	}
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

func parseHostBool(payload map[string]any, keys ...string) bool {
	for _, k := range keys {
		if v, ok := payload[k].(bool); ok {
			return v
		}
	}
	return false
}
