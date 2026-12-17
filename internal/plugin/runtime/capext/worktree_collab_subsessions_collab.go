// worktree_collab_subsessions_collab.go 实现派生会话专用汇报（report_back）与另开会话 Offer 审批队列入队/结案（offer_pending/offer_resolved）网关动作。
package capext

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/plugin/host/capgate"
)

const (
	// SubsessionActionReportBack 标识将派生会话收尾结果经 CollabHub 直接汇报给来源会话或 CallIn 子会话的受控动作。
	SubsessionActionReportBack = "report_back"
	// SubsessionActionOfferPending 标识将 spawnsession 待审 Offer 登记进宿主审批队列的受控动作。
	SubsessionActionOfferPending = "offer_pending"
	// SubsessionActionOfferResolved 标识将 spawnsession 已结案/取消/过期 Offer 移出宿主审批队列的受控动作。
	SubsessionActionOfferResolved = "offer_resolved"
)

// SubsessionReportBackRequest 描述派生会话向来源会话或 CallIn 侧聊子会话发送收尾汇报的请求载荷。
type SubsessionReportBackRequest struct {
	SessionID      string `json:"sessionId,omitempty"`
	Outcome        string `json:"outcome,omitempty"`
	Summary        string `json:"summary,omitempty"`
	PeerReadOrigin bool   `json:"peerReadOrigin,omitempty"`
	CauseBy        string `json:"causeBy,omitempty"`
	CauseSourceID  string `json:"causeSourceId,omitempty"`
	CausePluginID  string `json:"causePluginId,omitempty"`
}

// SubsessionReportBackResponse 描述派生会话汇报动作的投递结果与唤醒决策。
type SubsessionReportBackResponse struct {
	OK            bool   `json:"ok"`
	Reported      bool   `json:"reported"`
	Reason        string `json:"reason,omitempty"`
	DestSessionID string `json:"destSessionId,omitempty"`
	Wake          bool   `json:"wake,omitempty"`
	ReportID      string `json:"reportId,omitempty"`
}

// SubsessionOfferPendingRequest 描述 spawnsession 挂起 Offer 登记进宿主审批队列（AgentRuntime.Approvals）的参数。
type SubsessionOfferPendingRequest struct {
	OfferID         string `json:"offerId"`
	ToolCallID      string `json:"toolCallId,omitempty"`
	SessionID       string `json:"sessionId"`
	Title           string `json:"title,omitempty"`
	WaitingText     string `json:"waitingText,omitempty"`
	ExpiresAtUnixMs int64  `json:"expiresAtUnixMs,omitempty"`
}

// SubsessionOfferPendingResponse 描述 Offer 入队审批队列后的确认载荷。
type SubsessionOfferPendingResponse struct {
	OK      bool   `json:"ok"`
	OfferID string `json:"offerId"`
}

// SubsessionOfferResolvedRequest 描述将 Offer 从宿主审批队列移出的请求载荷。
type SubsessionOfferResolvedRequest struct {
	OfferID   string `json:"offerId"`
	SessionID string `json:"sessionId,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// SubsessionOfferResolvedResponse 描述 Offer 移出审批队列后的确认载荷。
type SubsessionOfferResolvedResponse struct {
	OK      bool   `json:"ok"`
	OfferID string `json:"offerId"`
}

// OfferPending 通知宿主将挂起的 spawnsession Offer 推入统一审批队列（AgentRuntime.Approvals）。
func (c *DefaultCollabSubsessionCoordinator) OfferPending(
	ctx context.Context,
	req SubsessionOfferPendingRequest,
) (SubsessionOfferPendingResponse, error) {
	req.OfferID = strings.TrimSpace(req.OfferID)
	req.ToolCallID = strings.TrimSpace(req.ToolCallID)
	req.SessionID = strings.TrimSpace(req.SessionID)
	req.Title = strings.TrimSpace(req.Title)
	req.WaitingText = strings.TrimSpace(req.WaitingText)
	if req.OfferID == "" || req.SessionID == "" {
		return SubsessionOfferPendingResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "offerId and sessionId are required")
	}
	if !IsSafeID(req.OfferID) || !IsSafeID(req.SessionID) {
		return SubsessionOfferPendingResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid offerId or sessionId")
	}
	if c != nil && c.cfg.OnOfferPending != nil {
		if err := c.cfg.OnOfferPending(ctx, req); err != nil {
			return SubsessionOfferPendingResponse{}, MapErr(ctx, err)
		}
	}
	return SubsessionOfferPendingResponse{OK: true, OfferID: req.OfferID}, nil
}

// OfferResolved 通知宿主将已作答、取消或过期的 spawnsession Offer 从统一审批队列移除。
func (c *DefaultCollabSubsessionCoordinator) OfferResolved(
	ctx context.Context,
	req SubsessionOfferResolvedRequest,
) (SubsessionOfferResolvedResponse, error) {
	req.OfferID = strings.TrimSpace(req.OfferID)
	req.SessionID = strings.TrimSpace(req.SessionID)
	req.Reason = strings.TrimSpace(req.Reason)
	if req.OfferID == "" {
		return SubsessionOfferResolvedResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "offerId is required")
	}
	if c != nil && c.cfg.OnOfferResolved != nil {
		if err := c.cfg.OnOfferResolved(ctx, req); err != nil {
			return SubsessionOfferResolvedResponse{}, MapErr(ctx, err)
		}
	}
	return SubsessionOfferResolvedResponse{OK: true, OfferID: req.OfferID}, nil
}

func (h *sessionHandler) handleCollabSubsessionReportBack(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	return invokeWorktreeOp(ctx, req.Payload, func(c context.Context, in SubsessionReportBackRequest) (SubsessionReportBackResponse, error) {
		in.SessionID = pickFirst(in.SessionID, req.SessionID)
		deps := spawnedReportBackDeps{
			store:          h.deps.Store,
			hub:            h.deps.CollabHub,
			spawnedReports: h.deps.SpawnedReports,
			causeTracker:   h.deps.CauseTracker,
			letterLedger:   h.deps.LetterLedger,
		}
		if coord, ok := h.deps.CollabSubsessionOps.(*DefaultCollabSubsessionCoordinator); ok && coord != nil {
			if coord.cfg.Store != nil {
				deps.store = coord.cfg.Store
			}
			if coord.cfg.CollabHub != nil {
				deps.hub = coord.cfg.CollabHub
			}
			if coord.cfg.SpawnedReports != nil {
				deps.spawnedReports = coord.cfg.SpawnedReports
			}
			if coord.cfg.CauseTracker != nil {
				deps.causeTracker = coord.cfg.CauseTracker
			}
			if coord.cfg.LetterLedger != nil {
				deps.letterLedger = coord.cfg.LetterLedger
			}
			if coord.cfg.Clock != nil {
				deps.now = coord.cfg.Clock
			}
		}
		return dispatchSpawnedReportBack(c, deps, in)
	})
}

func (h *sessionHandler) handleCollabSubsessionOfferPending(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	return invokeWorktreeOp(ctx, req.Payload, func(c context.Context, in SubsessionOfferPendingRequest) (SubsessionOfferPendingResponse, error) {
		in.SessionID = pickFirst(in.SessionID, req.SessionID)
		if coord, ok := h.deps.CollabSubsessionOps.(*DefaultCollabSubsessionCoordinator); ok && coord != nil {
			return coord.OfferPending(c, in)
		}
		return (&DefaultCollabSubsessionCoordinator{}).OfferPending(c, in)
	})
}

func (h *sessionHandler) handleCollabSubsessionOfferResolved(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	return invokeWorktreeOp(ctx, req.Payload, func(c context.Context, in SubsessionOfferResolvedRequest) (SubsessionOfferResolvedResponse, error) {
		in.SessionID = pickFirst(in.SessionID, req.SessionID)
		if coord, ok := h.deps.CollabSubsessionOps.(*DefaultCollabSubsessionCoordinator); ok && coord != nil {
			return coord.OfferResolved(c, in)
		}
		return (&DefaultCollabSubsessionCoordinator{}).OfferResolved(c, in)
	})
}

// ReportBack 将派生会话收尾结果经 CollabHub 直接投递至来源会话或 CallIn 子会话（不消耗 PeerPacer 配额），
// 并联动 SpawnedReports 兄弟待审尾注、ToolCallID 截断校验与来源来信已回复结算。
func (c *DefaultCollabSubsessionCoordinator) ReportBack(
	ctx context.Context,
	req SubsessionReportBackRequest,
) (SubsessionReportBackResponse, error) {
	if c == nil {
		return SubsessionReportBackResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "collab subsession coordinator unavailable")
	}
	return dispatchSpawnedReportBack(ctx, spawnedReportBackDeps{
		store:          c.cfg.Store,
		hub:            c.cfg.CollabHub,
		spawnedReports: c.cfg.SpawnedReports,
		causeTracker:   c.cfg.CauseTracker,
		letterLedger:   c.cfg.LetterLedger,
		now:            c.now,
	}, req)
}

type spawnedReportBackDeps struct {
	store          *session.Store
	hub            *delivery.CollabHub
	spawnedReports *delivery.SpawnedReportTracker
	causeTracker   *delivery.CauseTracker
	letterLedger   *delivery.LetterLedger
	now            func() time.Time
}

func dispatchSpawnedReportBack(
	ctx context.Context,
	d spawnedReportBackDeps,
	req SubsessionReportBackRequest,
) (SubsessionReportBackResponse, error) {
	sid := strings.TrimSpace(req.SessionID)
	if sid == "" || !IsSafeID(sid) {
		return SubsessionReportBackResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "valid sessionId is required")
	}
	if d.store == nil {
		return SubsessionReportBackResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "session store is not configured")
	}
	sum, err := d.store.Get(ctx, sid)
	if err != nil {
		return SubsessionReportBackResponse{}, MapErr(ctx, err)
	}
	if sum.IsChild() || sum.SpawnedFromMeta == nil || !sum.SpawnedFromMeta.ReportBack {
		return SubsessionReportBackResponse{OK: true, Reported: false, Reason: "not_report_back"}, nil
	}
	originID := strings.TrimSpace(sum.SpawnedFromMeta.SessionID)
	if originID == "" {
		return SubsessionReportBackResponse{OK: true, Reported: false, Reason: "missing_origin"}, nil
	}
	destID := cmp.Or(strings.TrimSpace(sum.SpawnedFromMeta.CallIn), originID)

	var sibStatus delivery.SiblingWaitStatus
	if d.spawnedReports != nil {
		sibStatus = d.spawnedReports.MarkSiblingFinished(sid)
	}

	stopReason := normalizeSpawnedStopReason(req.Outcome)
	if stopReason == "cancelled" {
		return SubsessionReportBackResponse{OK: true, Reported: false, Reason: "cancelled", DestSessionID: destID}, nil
	}
	destSum, dErr := d.store.Get(ctx, destID)
	if dErr != nil {
		return SubsessionReportBackResponse{OK: true, Reported: false, Reason: "destination_missing", DestSessionID: destID}, nil
	}
	if destSum.Archived {
		return SubsessionReportBackResponse{OK: true, Reported: false, Reason: "destination_archived", DestSessionID: destID}, nil
	}
	if cid := strings.TrimSpace(sum.SpawnedFromMeta.ToolCallID); cid != "" {
		if !sessionHasToolCall(ctx, d.store, destID, cid) {
			return SubsessionReportBackResponse{OK: true, Reported: false, Reason: "origin_tool_call_truncated", DestSessionID: destID}, nil
		}
	}
	recs, rErr := d.store.Records(ctx, sid)
	if rErr != nil {
		return SubsessionReportBackResponse{}, MapErr(ctx, rErr)
	}
	if d.hub == nil {
		return SubsessionReportBackResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "collaboration delivery hub unavailable")
	}

	body := extractLastAssistantReplyFromRecords(recs)
	if body == "" {
		body = strings.TrimSpace(req.Summary)
	}
	status := "done"
	incomplete := false
	if stopReason != "done" {
		status = "failed"
		incomplete = true
	}

	var cause delivery.TurnCause
	if by := strings.TrimSpace(req.CauseBy); by != "" {
		cause = delivery.TurnCause{
			By:       delivery.TurnCauseKind(by),
			SourceID: strings.TrimSpace(req.CauseSourceID),
			PluginID: strings.TrimSpace(req.CausePluginID),
		}
	}
	if cause.IsZero() && d.causeTracker != nil {
		if cur, ok := d.causeTracker.Current(sid); ok {
			cause = cur
		}
	}
	if cause.IsZero() && countAssistantMessagesInRecords(recs) <= 1 {
		cause = delivery.TurnCause{By: delivery.CauseLaunch, SourceID: originID, PluginID: "plume.spawn-session"}
	}

	waitingLabels := make([]string, 0, len(sibStatus.WaitingApproval))
	for _, sib := range sibStatus.WaitingApproval {
		lbl := cmp.Or(strings.TrimSpace(sib.Label), sib.SessionID)
		if sib.SessionID != "" && !strings.Contains(lbl, sib.SessionID) {
			lbl = fmt.Sprintf("%s（%s）", lbl, sib.SessionID)
		}
		waitingLabels = append(waitingLabels, lbl)
	}

	nowFn := d.now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()
	reportID := fmt.Sprintf("rep-%s-%d", sid, now.UnixNano())
	wake := delivery.ShouldWakeOrigin(cause, req.PeerReadOrigin, stopReason)
	d.hub.EnqueueSpawnedReport(delivery.SpawnedReportItem{
		ID:            reportID,
		OriginID:      destID,
		SpawnedID:     sid,
		Name:          strings.TrimSpace(sum.SpawnedFromMeta.Name),
		Title:         cmp.Or(strings.TrimSpace(sum.Title), peerSessionLabel(sum)),
		Status:        status,
		Incomplete:    incomplete,
		Body:          delivery.ExcerptRunes(body, delivery.ReportMaxChars),
		Wake:          wake,
		ApprovalTail:  sibStatus.ApprovalTail,
		WaitingLabels: waitingLabels,
		QueuedAt:      now,
	})
	if stopReason == "done" && d.letterLedger != nil {
		peerMarkLettersReplied(d.letterLedger, sid, destID, reportID)
	}
	return SubsessionReportBackResponse{
		OK:            true,
		Reported:      true,
		DestSessionID: destID,
		Wake:          wake,
		ReportID:      reportID,
	}, nil
}

func messageHasToolUseID(m llm.Message, callID string) bool {
	for _, p := range m.Content {
		if p.Type == "tool_use" && p.ID == callID {
			return true
		}
	}
	return false
}

func hasUnmatchedToolUse(recs []session.Record) bool {
	if len(recs) == 0 {
		return false
	}
	last := recs[len(recs)-1].Message
	if last.Role != llm.RoleAssistant {
		return false
	}
	for _, p := range last.Content {
		if p.Type == "tool_use" {
			return true
		}
	}
	return false
}

func sessionHasToolCall(ctx context.Context, store *session.Store, sessionID, toolCallID string) bool {
	recs, err := store.Records(ctx, sessionID)
	if err != nil {
		return false
	}
	for _, r := range recs {
		if messageHasToolUseID(r.Message, toolCallID) {
			return true
		}
	}
	return false
}

func extractLastAssistantReplyFromRecords(recs []session.Record) string {
	for i := len(recs) - 1; i >= 0; i-- {
		if recs[i].Message.Role == llm.RoleAssistant {
			if txt := strings.TrimSpace(recs[i].Message.Text()); txt != "" {
				return txt
			}
		}
	}
	return ""
}

func countAssistantMessagesInRecords(recs []session.Record) int {
	n := 0
	for _, r := range recs {
		if r.Message.Role == llm.RoleAssistant && strings.TrimSpace(r.Message.Text()) != "" {
			n++
		}
	}
	return n
}

func normalizeSpawnedStopReason(outcome string) string {
	switch strings.ToLower(strings.TrimSpace(outcome)) {
	case "", "completed", "done":
		return "done"
	case "cancelled", "canceled", "aborted", "interrupted", "stopped":
		return "cancelled"
	default:
		return strings.ToLower(strings.TrimSpace(outcome))
	}
}

type subsessionScopeFlagsKey struct{}

// SubsessionScopeFlags 描述由宿主能力网关注入的受限派生上下文标记（不可由插件请求载荷伪造）。
type SubsessionScopeFlags struct {
	Restricted      bool
	ReadOnly        bool
	IsolatedContext bool
	RequireWorktree bool
}

// WithSubsessionScopeFlags 将宿主能力网关核定的受限派生标记写入上下文。
func WithSubsessionScopeFlags(ctx context.Context, flags SubsessionScopeFlags) context.Context {
	return context.WithValue(ctx, subsessionScopeFlagsKey{}, flags)
}

func subsessionScopeFlags(ctx context.Context) SubsessionScopeFlags {
	if ctx == nil {
		return SubsessionScopeFlags{}
	}
	f, _ := ctx.Value(subsessionScopeFlagsKey{}).(SubsessionScopeFlags)
	return f
}

func isRestrictedLaunch(ctx context.Context, req pluginapi.SubsessionLaunchRequest) bool {
	if subsessionScopeFlags(ctx).Restricted {
		return true
	}
	owner := strings.TrimSpace(req.Owner)
	return owner != "" && !strings.HasPrefix(owner, "plume.")
}

func isIsolatedLaunch(ctx context.Context, req pluginapi.SubsessionLaunchRequest) bool {
	if subsessionScopeFlags(ctx).IsolatedContext {
		return true
	}
	owner := strings.TrimSpace(req.Owner)
	return owner != "" && !strings.HasPrefix(owner, "plume.")
}

func hasRoleToolPolicy(req pluginapi.SubsessionLaunchRequest) bool {
	return req.Role != "" || req.ReadOnly || req.ToolAllowlist != nil || len(req.ToolDenylist) > 0 || req.SystemPromptAppend != ""
}

func buildRoleToolPolicy(ctx context.Context, sessionID string, req pluginapi.SubsessionLaunchRequest) RoleToolPolicy {
	readOnly := req.ReadOnly || subsessionScopeFlags(ctx).ReadOnly
	strict := req.ToolAllowlist != nil
	allow := slices.Clone(req.ToolAllowlist)
	if readOnly && len(allow) > 0 {
		filtered := make([]string, 0, len(allow))
		for _, name := range allow {
			if !isWriteOrExecToolName(name, "") {
				filtered = append(filtered, name)
			}
		}
		allow = filtered
	}
	return RoleToolPolicy{
		SessionID: sessionID, Role: req.Role, ReadOnly: readOnly, StrictAllowlist: strict,
		ToolAllowlist: allow, ToolDenylist: slices.Clone(req.ToolDenylist),
		SystemPromptAppend: req.SystemPromptAppend,
	}
}

func (c *DefaultCollabSubsessionCoordinator) ensureRestrictedPolicyReady(ctx context.Context, sid string) error {
	if c == nil || c.cfg.Store == nil || c.cfg.HasRolePolicy == nil {
		return nil
	}
	sum, err := c.cfg.Store.Get(ctx, sid)
	if err != nil || !sum.Restricted {
		return nil
	}
	if !c.cfg.HasRolePolicy(sid) {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "restricted session role policy is missing or expired; create a new session")
	}
	return nil
}

func (h *sessionHandler) requireOwnedSession(ctx context.Context, caller capgate.CallerIdentity, sessionID string) error {
	callerID := strings.TrimSpace(caller.PluginID)
	sid := strings.TrimSpace(sessionID)
	if callerID == "" || sid == "" || h == nil || h.deps.Store == nil {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "owned scope requires valid caller and sessionId")
	}
	sum, err := h.deps.Store.Get(ctx, sid)
	if err != nil || !strings.EqualFold(strings.TrimSpace(sum.Owner), callerID) {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "session does not belong to calling plugin")
	}
	return nil
}

func (h *sessionHandler) enforceOwnedRead(ctx context.Context, req capgate.Request, action string) error {
	if capgate.CapabilityScope(req.Caller, pluginapi.CapSessionsRead) != "owned" {
		return nil
	}
	switch action {
	case "models", "projects":
		return nil
	case "get", "messages", "approval":
		sid, err := resolvePayloadSessionID(req.Payload, req.SessionID)
		if err != nil {
			return err
		}
		return h.requireOwnedSession(ctx, req.Caller, sid)
	default:
		return pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("sessions.read action %q denied under owned scope", action))
	}
}

func (h *sessionHandler) enforceOwnedWrite(ctx context.Context, req capgate.Request, action string) error {
	if capgate.CapabilityScope(req.Caller, pluginapi.CapSessionsWrite) != "owned-lifecycle" {
		return nil
	}
	if action != "stop" && action != "archive" {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("sessions.write action %q denied under owned-lifecycle scope", action))
	}
	sid, err := resolvePayloadSessionID(req.Payload, req.SessionID)
	if err != nil {
		return err
	}
	return h.requireOwnedSession(ctx, req.Caller, sid)
}

func isOwnedSubsessionScope(scope string) bool {
	return scope == "owned-readonly" || scope == "owned-worktree"
}

func (h *sessionHandler) enforceOwnedSubsessionAction(ctx context.Context, req capgate.Request, action string) error {
	scope := capgate.CapabilityScope(req.Caller, pluginapi.CapSessionsSubsession)
	if !isOwnedSubsessionScope(scope) {
		return nil
	}
	switch action {
	case "launch":
		if h.deps.CollabSubsessionOps == nil {
			return pluginapi.NewError(pluginapi.CodeUnsupported, "collab subsession operations are required for scoped launch")
		}
		return nil
	case "start", "wait", "report":
		sid, err := resolvePayloadSessionID(req.Payload, req.SessionID)
		if err != nil {
			return pluginapi.NewError(pluginapi.CodePermissionDenied, "scoped subsession "+action+" requires explicit owned sessionId")
		}
		return h.requireOwnedSession(ctx, req.Caller, sid)
	case "list_tools":
		if sid, err := resolvePayloadSessionID(req.Payload, req.SessionID); err == nil && sid != "" {
			return h.requireOwnedSession(ctx, req.Caller, sid)
		}
		return nil
	default:
		return pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("sessions.subsession action %q denied under scope %q", action, scope))
	}
}

func prepareScopedLaunch(ctx context.Context, caller capgate.CallerIdentity, in pluginapi.SubsessionLaunchRequest) (context.Context, pluginapi.SubsessionLaunchRequest, error) {
	callerID := strings.TrimSpace(caller.PluginID)
	reqOwner := strings.TrimSpace(in.Owner)
	if callerID != "" && !strings.HasPrefix(callerID, "plume.") && reqOwner != "" && !strings.EqualFold(reqOwner, callerID) {
		return ctx, in, pluginapi.NewError(pluginapi.CodePermissionDenied, "external plugin cannot forge session owner")
	}
	scope := capgate.CapabilityScope(caller, pluginapi.CapSessionsSubsession)
	if !isOwnedSubsessionScope(scope) {
		return ctx, in, nil
	}
	if callerID == "" {
		return ctx, in, pluginapi.NewError(pluginapi.CodePermissionDenied, "scoped launch requires authenticated caller pluginId")
	}
	if reqOwner != "" && !strings.EqualFold(reqOwner, callerID) {
		return ctx, in, pluginapi.NewError(pluginapi.CodePermissionDenied, "scoped launch owner must match calling plugin")
	}
	if strings.TrimSpace(in.ParentSessionID) != "" || strings.TrimSpace(in.ForkFromSessionID) != "" || strings.TrimSpace(in.Steward) != "" {
		return ctx, in, pluginapi.NewError(pluginapi.CodePermissionDenied, "scoped launch forbids parentSessionId, forkFromSessionId, and steward")
	}
	in.Owner = callerID
	if scope == "owned-readonly" {
		if in.UseWorktree || in.RunWorktreeInit {
			return ctx, in, pluginapi.NewError(pluginapi.CodePermissionDenied, "owned-readonly scope forbids worktree creation")
		}
		in.ReadOnly = true
		return WithSubsessionScopeFlags(ctx, SubsessionScopeFlags{Restricted: true, ReadOnly: true, IsolatedContext: true}), in, nil
	}
	if in.RunWorktreeInit {
		return ctx, in, pluginapi.NewError(pluginapi.CodePermissionDenied, "owned-worktree scope forbids runWorktreeInit")
	}
	if !in.ReadOnly && !in.UseWorktree {
		return ctx, in, pluginapi.NewError(pluginapi.CodePermissionDenied, "owned-worktree writable launch requires useWorktree=true")
	}
	return WithSubsessionScopeFlags(ctx, SubsessionScopeFlags{
		Restricted: true, IsolatedContext: true, RequireWorktree: in.UseWorktree,
	}), in, nil
}

func requireOwnedSessionByStore(ctx context.Context, store *session.Store, caller capgate.CallerIdentity, sessionID string) error {
	callerID, sid := strings.TrimSpace(caller.PluginID), strings.TrimSpace(sessionID)
	if callerID == "" || sid == "" || store == nil {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "owned scope requires valid caller and sessionId")
	}
	sum, err := store.Get(ctx, sid)
	if err != nil || !strings.EqualFold(strings.TrimSpace(sum.Owner), callerID) {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "session does not belong to calling plugin")
	}
	return nil
}

func filterOwnedWorktreeList(ctx context.Context, store *session.Store, caller capgate.CallerIdentity, res pluginapi.WorktreeListResponse) pluginapi.WorktreeListResponse {
	callerID := strings.TrimSpace(caller.PluginID)
	kept := make([]pluginapi.WorktreeManagedItem, 0, len(res.Items))
	if callerID != "" && store != nil {
		for _, item := range res.Items {
			if sum, err := store.Get(ctx, strings.TrimSpace(item.SessionID)); err == nil && strings.EqualFold(strings.TrimSpace(sum.Owner), callerID) {
				kept = append(kept, item)
			}
		}
	}
	res.Items = kept
	return res
}

func recordChildStopError(errs map[string]string, sessionID string, err error) map[string]string {
	if err == nil {
		return errs
	}
	if errs == nil {
		errs = map[string]string{}
	}
	errs[sessionID] = err.Error()
	return errs
}
