// human_request.go 编排非审批人工请求通道（ask_user 默认 5 分钟、submit_plan 默认 30 分钟）、新会话交接、计划开关与选择卡动作。
package turnhost

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	deskwin "plume/internal/app/desktop/windows"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/commands"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

// AskUserTimeout 为 ask_user 问答卡片的默认超时时间（5 分钟，测试可覆写）。
var AskUserTimeout = workflow.DefaultAskUserTimeout

// HumanRequestTimeout 为 submit_plan 等计划审核类非审批通道的默认超时时间（30 分钟，测试可覆写）。
var HumanRequestTimeout = 30 * time.Minute

// BuildHumanRequester 构造独立于权限审批的非审批人工请求入口（ask_user 5 分钟、submit_plan 30 分钟），绕过权限模式、alwaysAllow 与审批钩子。
func BuildHumanRequester(a *state.App, h *Host, sessionID string) workflow.HumanRequester {
	return func(ctx context.Context, req workflow.HumanRequest) (workflow.HumanResponse, error) {
		if a == nil || !a.RT.HasDispatch() {
			return workflow.HumanResponse{Declined: true}, nil
		}
		if req.SessionID == "" {
			req.SessionID = sessionID
		}
		respCh := make(chan workflow.HumanResponse, 1)
		timeout := HumanRequestTimeout
		if req.Kind == workflow.HumanKindQuestion {
			timeout = AskUserTimeout
			if timeout <= 0 {
				timeout = workflow.DefaultAskUserTimeout
			}
		} else if timeout <= 0 {
			timeout = 30 * time.Minute
		}
		expiresAt := time.Now().Add(timeout)

		kind := statewf.RequestKindQuestion
		var askPayload *statewf.AskUserPayload
		var planPayload *statewf.PlanPayload
		if req.Kind == workflow.HumanKindPlan {
			kind = statewf.RequestKindPlan
			var pp statewf.PlanPayload
			if len(req.Payload) > 0 && json.Unmarshal(req.Payload, &pp) == nil {
				planPayload = &pp
			}
		} else if len(req.Payload) > 0 {
			var ap statewf.AskUserPayload
			if json.Unmarshal(req.Payload, &ap) == nil {
				sanitizeAskUserAction(&ap)
				askPayload = &ap
			}
		}
		reqCopy := req
		a.RT.Dispatch(func() {
			a.AgentRuntime.Workflow.EnsureInit()
			pa := &state.PendingApproval{
				Kind: kind, HumanReq: &reqCopy, HumanRespCh: respCh,
				AskPayload: askPayload, PlanPayload: planPayload, ExpiresAt: expiresAt,
				Req: agent.ApprovalRequest{ID: reqCopy.ID, CallID: reqCopy.CallID, SessionID: reqCopy.SessionID, Title: reqCopy.Title, ToolName: string(reqCopy.Kind)},
			}
			a.AgentRuntime.Approvals = append(a.AgentRuntime.Approvals, pa)
			a.SyncHumanWaitMetrics(reqCopy.SessionID, time.Now())
			if kind == statewf.RequestKindPlan && planPayload != nil {
				a.AgentRuntime.Workflow.PlanReviews[reqCopy.ID] = &statewf.PlanReviewState{SessionID: reqCopy.SessionID, RequestID: reqCopy.ID}
				mName, pID := "", ""
				if mdl, ok := a.ModelForSession(reqCopy.SessionID); ok {
					mName, pID = mdl.Name, mdl.ProviderID
				} else if mdl, ok := a.ActiveModel(); ok {
					mName, pID = mdl.Name, mdl.ProviderID
				}
				a.AgentRuntime.Workflow.Plans.LoadDraftFromPayload(reqCopy.SessionID, reqCopy.ID, mName, pID, planPayload)
				// #010-D：计划草案由对话流计划卡片直接承接审核与编辑，不再自动弹出右侧计划侧边栏。
			}
			notifyDomains(a, kit.DomainOverlays, kit.DomainChat)
			title := locales.NotifyDesktopQuestionTitle()
			if kind == statewf.RequestKindPlan {
				title = locales.NotifyDesktopPlanTitle()
			}
			dedupKey := strings.TrimSpace(reqCopy.CallID)
			if dedupKey == "" {
				dedupKey = strings.TrimSpace(reqCopy.ID)
			}
			a.NotifyApprovalDesktop(reqCopy.SessionID, dedupKey, title, strings.TrimSpace(reqCopy.Title))
			deskwin.NotifyPopoutWindows(a)
		})

		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case resp := <-respCh:
			return resp, nil
		case <-timer.C:
			removePendingHumanRequest(a, h, req.ID)
			return workflow.HumanResponse{Expired: true}, nil
		case <-ctx.Done():
			removePendingHumanRequest(a, h, req.ID)
			return workflow.HumanResponse{}, ctx.Err()
		}
	}
}

func removePendingHumanRequest(a *state.App, h *Host, id string) {
	if a == nil || !a.RT.HasDispatch() {
		return
	}
	a.RT.Dispatch(func() {
		reqSID := ""
		for i, pa := range a.AgentRuntime.Approvals {
			if pa.Req.ID != id {
				continue
			}
			reqSID = pa.Req.SessionID
			pa.SettleOnce.Do(func() { pa.Answering = true })
			a.AgentRuntime.Approvals = append(a.AgentRuntime.Approvals[:i], a.AgentRuntime.Approvals[i+1:]...)
			a.SyncHumanWaitMetrics(reqSID, time.Now())
			a.ClearCollapsedApprovalID(id)
			if h != nil && h.CleanupRequestCard != nil {
				h.CleanupRequestCard(id)
			}
			break
		}
		delete(a.AgentRuntime.Workflow.PlanReviews, id)
		if reqSID != "" {
			a.AgentRuntime.Workflow.Plans.ClearRequestID(reqSID, id)
		}
		notifyDomains(a, kit.DomainOverlays, kit.DomainChat)
		deskwin.NotifyPopoutWindows(a)
	})
}

// ResolveAskUser 将用户在 ask_user 卡片上的作答送回等待中的工具协程。
func ResolveAskUser(a *state.App, h *Host, id string, reply statewf.AskUserReply) {
	raw, _ := json.Marshal(reply)
	settleHumanRequest(a, h, id, workflow.HumanResponse{Payload: raw, Declined: reply.Declined, Expired: reply.Expired})
}

// ResolvePlanApproval 将用户在计划审批卡上的决策（接受/自动/新会话/修订/拒绝）送回等待中的 submit_plan。
func ResolvePlanApproval(a *state.App, h *Host, id string, reply statewf.PlanReply) {
	stewardActive := false
	if a != nil {
		for _, pending := range a.AgentRuntime.Approvals {
			if pending != nil && pending.Req.ID == id {
				stewardActive = a.IsSessionStewardActive(pending.Req.SessionID)
				break
			}
		}
	}
	if stewardActive && reply.EnableAuto {
		// Steward 代管期间禁止通过计划审批永久切换为全自动执行模式。
		reply.EnableAuto = false
	}
	if a != nil && reply.Accept && reply.Handoff && reply.EnableAuto {
		applyHandoffEnableAutoOverride(a, id)
	}
	if a != nil && a.AgentRuntime.Workflow.PlanReviews != nil {
		delete(a.AgentRuntime.Workflow.PlanReviews, id)
	}
	if a != nil && a.AgentRuntime.Workflow.Plans != nil {
		var reqSID string
		for _, pa := range a.AgentRuntime.Approvals {
			if pa != nil && pa.Req.ID == id && pa.Req.SessionID != "" {
				reqSID = pa.Req.SessionID
				break
			}
		}
		if reqSID != "" {
			act := reply.ResolvedAction()
			switch {
			case reply.Expired || act == workflow.PlanDecisionDecline:
				a.AgentRuntime.Workflow.Plans.DismissDraft(reqSID, id)
			case act == workflow.PlanDecisionKeepPlanning:
				a.AgentRuntime.Workflow.Plans.ConsumeRequestID(reqSID, id)
			case act == workflow.PlanDecisionApprove:
				if reply.Handoff {
					a.AgentRuntime.Workflow.Plans.DismissDraft(reqSID, id)
				} else {
					a.AgentRuntime.Workflow.Plans.ApproveIfDraft(reqSID)
				}
			}
		}
	}
	raw, _ := json.Marshal(reply)
	settleHumanRequest(a, h, id, workflow.HumanResponse{Payload: raw, Declined: reply.Declined, Expired: reply.Expired})
}

func applyHandoffEnableAutoOverride(a *state.App, reqID string) {
	var sid string
	for _, pa := range a.AgentRuntime.Approvals {
		if pa != nil && pa.Req.ID == reqID {
			sid = strings.TrimSpace(pa.Req.SessionID)
			break
		}
	}
	if sid == "" {
		return
	}
	cwd := a.SessionCWD(sid)
	if entry := a.WorkspaceCacheEntryFor(cwd); entry.HasCfg && strings.EqualFold(strings.TrimSpace(entry.ProjectCfg.PermissionMode), string(agent.PermissionAsk)) {
		return
	}
	if sessionops.ResolveSessionBasePermission(a, sid) == agent.PermissionAsk {
		sessionops.SetSessionPermissionOverride(a, sid, agent.PermissionAuto)
	}
}

func settleHumanRequest(a *state.App, h *Host, id string, resp workflow.HumanResponse) {
	if a == nil {
		return
	}
	for i, pa := range a.AgentRuntime.Approvals {
		if pa.Req.ID != id {
			continue
		}
		settled := false
		pa.SettleOnce.Do(func() {
			pa.Answering = true
			settled = true
		})
		if !settled {
			return
		}
		a.AgentRuntime.Approvals = append(a.AgentRuntime.Approvals[:i], a.AgentRuntime.Approvals[i+1:]...)
		a.SyncHumanWaitMetrics(pa.Req.SessionID, time.Now())
		a.ClearCollapsedApprovalID(id)
		if h != nil && h.CleanupRequestCard != nil {
			h.CleanupRequestCard(id)
		}
		resp.AnsweredBy = pa.AnsweredBy
		if pa.HumanRespCh != nil {
			select {
			case pa.HumanRespCh <- resp:
			default:
			}
		}
		notifyDomains(a, kit.DomainOverlays, kit.DomainChat)
		deskwin.NotifyPopoutWindows(a)
		return
	}
}

// SendChoiceCardMessage 处理当前激活会话的决策选择卡点击发送（兼容旧签名，默认回落 a.CurrentID）。
func SendChoiceCardMessage(a *state.App, h *Host, cardKey, text string) {
	if a != nil {
		SendChoiceCardMessageFor(a, h, a.CurrentID, cardKey, text)
	}
}

// SendChoiceCardMessageFor 按显式目标会话处理决策选择卡点击发送（对齐 Electron ChoiceCard.pick）：
// 严格定位 a.Views[sessionID] 与 ModelForSession(sessionID)，运行中同样支持经 SendMessageToViewWithDelivery 正常排队发送；
// 发送前校验失败时清除瞬时 picking 状态并写入 ChoiceError，允许用户立即重选。
func SendChoiceCardMessageFor(a *state.App, h *Host, sessionID, cardKey, text string) {
	if a == nil || strings.TrimSpace(text) == "" {
		return
	}
	a.AgentRuntime.Workflow.EnsureInit()
	nowMs := time.Now().UnixMilli()
	if prev, ok := a.AgentRuntime.Workflow.ChoicePicking[cardKey]; ok && prev.StartedAt > 0 && nowMs-prev.StartedAt < 1000 && prev.Send == text {
		return
	}
	view := sessionops.ResolveSessionView(a, sessionID)
	if view == nil || view.Disposed || a.RT.Agent == nil || view.Loading || view.Truncating || view.Compacting || h == nil || h.SendMessageToViewWithDelivery == nil {
		delete(a.AgentRuntime.Workflow.ChoicePicking, cardKey)
		a.AgentRuntime.Workflow.ChoiceError[cardKey] = locales.ChoiceCardSendFailed()
		notifyDomains(a, kit.DomainChat)
		return
	}
	targetSID := strings.TrimSpace(sessionID)
	if targetSID == "" {
		targetSID = view.Id
	}
	if a.IsSessionStewardActive(targetSID) {
		delete(a.AgentRuntime.Workflow.ChoicePicking, cardKey)
		notifyDomains(a, kit.DomainChat)
		return
	}
	if _, ok := a.ModelForSession(targetSID); !ok {
		delete(a.AgentRuntime.Workflow.ChoicePicking, cardKey)
		a.AgentRuntime.Workflow.ChoiceError[cardKey] = locales.ChoiceCardNoModel()
		notifyDomains(a, kit.DomainChat)
		return
	}
	delete(a.AgentRuntime.Workflow.ChoiceError, cardKey)
	pick := a.AgentRuntime.Workflow.ChoicePicking[cardKey]
	if pick.Label == "" {
		pick.Label = strings.TrimSpace(text)
	}
	pick.Send = text
	pick.StartedAt = nowMs
	pick.SeenRun = view.Cancel != nil
	pick.SettleAt = 0
	a.AgentRuntime.Workflow.ChoicePicking[cardKey] = pick
	notifyDomains(a, kit.DomainChat)
	if !h.SendMessageToViewWithDelivery(view, false, text, nil, nil, commands.DeliveryDefault, false) {
		delete(a.AgentRuntime.Workflow.ChoicePicking, cardKey)
		notifyDomains(a, kit.DomainChat)
	}
}

// DismissChoiceCard 持久隐藏当前会话中的指定选择卡（支持多卡集合并经串行落盘通道写入 sessions.context）。
func DismissChoiceCard(a *state.App, sessionID, cardKey string) {
	if a == nil || strings.TrimSpace(cardKey) == "" {
		return
	}
	a.AgentRuntime.Workflow.EnsureInit()
	merged := appendDismissedChoiceKey(a.AgentRuntime.Workflow.ChoiceDismissed[sessionID], cardKey)
	a.AgentRuntime.Workflow.ChoiceDismissed[sessionID] = merged
	notifyDomains(a, kit.DomainChat)
	PersistSessionContextAsync(a.RT, sessionID, func(cur *session.ContextRecord) {
		cur.DismissedChoiceCard = appendDismissedChoiceKey(cur.DismissedChoiceCard, cardKey)
	})
}

func appendDismissedChoiceKey(existing, key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return existing
	}
	if existing == "" {
		return key
	}
	for _, part := range strings.Split(existing, ",") {
		if strings.TrimSpace(part) == key {
			return existing
		}
	}
	return existing + "," + key
}

// SendNativeUIMessage 将 ```ui 原生界面块按钮触发的文本发送到目标会话：
// 发给模型的 modelText 附带 <interface-values>，用户气泡展示由 startTurn / NewQueueItem 自动剥离为干净 displayText。
func SendNativeUIMessage(a *state.App, h *Host, sessionID, _ string, displayText, modelText string) bool {
	if a == nil {
		return false
	}
	payload := strings.TrimSpace(modelText)
	if payload == "" {
		payload = strings.TrimSpace(displayText)
	}
	if payload == "" {
		return false
	}
	view := sessionops.ResolveSessionView(a, sessionID)
	host := h.orEmpty()
	if view == nil || view.Disposed || a.RT == nil || a.RT.Agent == nil || view.Loading || view.Truncating || view.Compacting || host.SendMessageToViewWithDelivery == nil {
		a.PushToast(ui.Toast{Title: locales.ChoiceCardSendFailed(), Type: "warning"})
		return false
	}
	targetSID := strings.TrimSpace(sessionID)
	if targetSID == "" {
		targetSID = view.Id
	}
	if _, ok := a.ModelForSession(targetSID); !ok {
		a.PushToast(ui.Toast{Title: locales.ChoiceCardNoModel(), Type: "warning"})
		return false
	}
	return host.SendMessageToViewWithDelivery(view, false, payload, nil, nil, commands.DeliveryDefault, false)
}

// SaveNativeUIState 经 Runtime.DBWriter 串行队列单调落盘 ```ui 交互状态，
// 防止快速连续交互时旧写盘协程后发先至覆写新状态，并纳入 Runtime.Close 退出排空。
func SaveNativeUIState(a *state.App, sessionID, blockKey string, stateJSON json.RawMessage) {
	if a == nil || a.RT == nil || a.RT.Data == nil || a.RT.Data.Store == nil || strings.TrimSpace(sessionID) == "" || strings.TrimSpace(blockKey) == "" {
		return
	}
	store := a.RT.Data.Store
	sid := strings.TrimSpace(sessionID)
	key := strings.TrimSpace(blockKey)
	copied := append(json.RawMessage(nil), stateJSON...)
	task := func() {
		// 后台落盘失败时保留内存状态，下次状态变更或重开会话自动重试。
		_ = store.SaveNativeUIState(context.Background(), sid, key, copied)
	}
	if a.RT.Data.DBWriter != nil {
		a.RT.Data.DBWriter.Submit(task)
		return
	}
	task()
}

const (
	maxAskActionURLLen   = 2048
	maxAskActionLabelLen = 80
)

// sanitizeAskUserAction 在请求入队前复核 ask_user 外部操作链接，拦截非 https、含凭证、含控制字符/空白或超长链接。
func sanitizeAskUserAction(ap *statewf.AskUserPayload) {
	if ap == nil {
		return
	}
	if !isSafeAskActionURL(ap.ActionURL) {
		ap.ActionURL = ""
		ap.ActionLabel = ""
		return
	}
	label := strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || unicode.IsControl(r) {
			return -1
		}
		return r
	}, ap.ActionLabel))
	if runes := []rune(label); len(runes) > maxAskActionLabelLen {
		label = strings.TrimSpace(string(runes[:maxAskActionLabelLen]))
	}
	ap.ActionLabel = label
}

func isSafeAskActionURL(rawURL string) bool {
	if rawURL == "" || len(rawURL) > maxAskActionURLLen || !strings.HasPrefix(rawURL, "https://") || !utf8.ValidString(rawURL) {
		return false
	}
	for _, r := range rawURL {
		if r < 0x20 || r == 0x7f || unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
	}
	u, err := url.Parse(rawURL)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.Hostname() != "" && u.User == nil
}
