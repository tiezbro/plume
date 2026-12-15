// ui_rpc.go 实现提案卡与询问卡的 ui.rpc 处理器，涵盖批准派生、参数覆盖、忽略持久化、
// offer 决策裁决以及携带手势令牌的 open_session 宿主跳转。
package spawnsession

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

type cardActionMeta struct {
	ProposalID     string  `json:"proposalId,omitempty"`
	OfferID        string  `json:"offerId,omitempty"`
	SessionID      string  `json:"sessionId,omitempty"`
	UseWorktree    *bool   `json:"useWorktree,omitempty"`
	Model          *string `json:"model,omitempty"`
	ThinkingEffort *string `json:"thinkingEffort,omitempty"`
}

func (s *spawnService) handleUIRPC(ctx context.Context, req pluginapi.UIRPCRequest, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	targetHost := s.resolveHost(host)

	switch strings.TrimSpace(req.Method) {
	case rpcProposalApprove:
		return s.handleProposalApproveRPC(ctx, req, targetHost)
	case rpcProposalDismiss:
		return s.handleProposalDismissRPC(ctx, req, targetHost)
	case rpcProposalOptions:
		return s.handleProposalOptionsRPC(ctx, req, targetHost)
	case rpcOfferAccept:
		return s.handleOfferDecisionRPC(ctx, req, targetHost, OfferAccept)
	case rpcOfferDecline:
		return s.handleOfferDecisionRPC(ctx, req, targetHost, OfferDecline)
	case rpcOfferNeverAsk:
		return s.handleOfferDecisionRPC(ctx, req, targetHost, OfferNeverAsk)
	case rpcOfferDismiss:
		return s.handleOfferDecisionRPC(ctx, req, targetHost, OfferDismiss)
	case rpcOpenSession:
		return s.handleOpenSessionRPC(ctx, req, targetHost)
	default:
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("unknown ui rpc method %q", req.Method))
	}
}

func (s *spawnService) handleProposalApproveRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	var args cardActionMeta
	if err := decodeOptionalJSON(req.Args, &args); err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid proposal approve args")
	}

	pid, sid := s.resolveCardTarget(req.SurfaceID, args.ProposalID, firstNonEmpty(args.SessionID, req.SessionID))
	if pid == "" {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "proposalId is required")
	}

	prop, ok := s.lookupProposalAny(pid)
	if !ok && host != nil && sid != "" {
		s.recoverSessionHistory(ctx, host, sid)
		prop, ok = s.lookupProposalAny(pid)
	}
	if !ok {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("proposal %q not found", pid))
	}
	originSID := firstNonEmpty(prop.OriginSessionID, sid)
	if sid != "" && prop.OriginSessionID != "" && prop.OriginSessionID != sid {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "proposal belongs to another session")
	}

	status := s.effectiveProposalStatus(prop, originSID)
	if status == ProposalStarted {
		startedID := firstNonEmpty(prop.StartedSessionID, s.startedSessionForProposal(prop.ID), s.startedSessionForProposal(prop.ToolCallID))
		return marshalRPCResult(map[string]any{
			"ok":             true,
			"alreadyStarted": true,
			"proposalId":     prop.ID,
			"sessionId":      startedID,
		})
	}
	if status != ProposalPending {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("proposal %q is not startable (status=%s)", prop.ID, status))
	}

	s.mu.Lock()
	draft := s.proposalDrafts[prop.ID]
	s.mu.Unlock()

	useWT := prop.UseWorktree
	if draft.HasWorktreeSet {
		useWT = draft.UseWorktree
	}
	if args.UseWorktree != nil {
		useWT = *args.UseWorktree
	}
	model := prop.Model
	if draft.HasModelSet {
		model = draft.Model
	}
	if args.Model != nil {
		model = strings.TrimSpace(*args.Model)
	}
	effort := prop.ThinkingEffort
	if draft.HasEffortSet {
		effort = draft.ThinkingEffort
	}
	if args.ThinkingEffort != nil {
		effort = normalizeEffortValue(*args.ThinkingEffort)
	}

	var promptText string
	switch {
	case prop.Context == ContextFork:
		promptText = firstNonEmpty(prop.Prompt, prop.Summary, prop.Title)
	case strings.TrimSpace(prop.Background) != "" && strings.TrimSpace(prop.Prompt) != "":
		promptText = FreshMessage(prop.Background, prop.Prompt)
	default:
		promptText = firstNonEmpty(prop.Prompt, prop.Background, prop.Summary, prop.Title)
	}

	resp, err := s.launchSpawnedSession(ctx, host, launchRequestSpec{
		OriginSessionID: originSID,
		ProposalID:      prop.ID,
		ToolCallID:      firstNonEmpty(prop.ToolCallID, prop.ID),
		Initiation:      prop.Initiation,
		Title:           prop.Title,
		Prompt:          promptText,
		Background:      prop.Background,
		Summary:         prop.Summary,
		Context:         prop.Context,
		Name:            prop.Name,
		UseWorktree:     useWT,
		Model:           model,
		ThinkingEffort:  effort,
		ReportBack:      true,
	})
	if err != nil {
		if errors.Is(err, errProposalAlreadyStarted) && resp.SessionID != "" {
			return marshalRPCResult(map[string]any{
				"ok":             true,
				"alreadyStarted": true,
				"proposalId":     prop.ID,
				"sessionId":      resp.SessionID,
			})
		}
		if errors.Is(err, errProposalStarting) {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeBusy, "proposal is already starting")
		}
		return pluginapi.UIRPCResponse{}, err
	}

	return marshalRPCResult(map[string]any{
		"ok":             true,
		"proposalId":     prop.ID,
		"sessionId":      resp.SessionID,
		"worktreePath":   resp.WorktreePath,
		"worktreeBranch": resp.WorktreeBranch,
	})
}

func (s *spawnService) handleProposalDismissRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	var args cardActionMeta
	if err := decodeOptionalJSON(req.Args, &args); err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid proposal dismiss args")
	}

	pid, sid := s.resolveCardTarget(req.SurfaceID, args.ProposalID, firstNonEmpty(args.SessionID, req.SessionID))
	if pid == "" {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "proposalId is required")
	}
	prop, ok := s.lookupProposalAny(pid)
	if !ok && host != nil && sid != "" {
		s.recoverSessionHistory(ctx, host, sid)
		prop, ok = s.lookupProposalAny(pid)
	}
	if !ok {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("proposal %q not found", pid))
	}
	if sid != "" && prop.OriginSessionID != "" && prop.OriginSessionID != sid {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "proposal belongs to another session")
	}
	if s.effectiveProposalStatus(prop, firstNonEmpty(prop.OriginSessionID, sid)) == ProposalStarted {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "started proposal cannot be dismissed")
	}

	s.mu.Lock()
	prop.Status = ProposalDismissed
	prop.LastError = ""
	s.proposals[prop.ID] = prop
	if prop.ToolCallID != "" {
		s.proposals[prop.ToolCallID] = prop
	}
	s.dismissed.Add(prop.ID)
	if prop.ToolCallID != "" && prop.ToolCallID != prop.ID {
		s.dismissed.Add(prop.ToolCallID)
	}
	delete(s.proposalDrafts, prop.ID)
	s.mu.Unlock()

	if err := s.persistSettings(ctx, host); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	_ = s.persistState(ctx, host)
	s.refreshProposalMountedCards(ctx, host, prop.ID, prop.ToolCallID)
	_ = s.publishSettings(ctx, host)

	return marshalRPCResult(map[string]any{
		"ok":         true,
		"proposalId": prop.ID,
		"dismissed":  true,
	})
}

func (s *spawnService) handleProposalOptionsRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	var args cardActionMeta
	if err := decodeOptionalJSON(req.Args, &args); err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid proposal options args")
	}
	pid, _ := s.resolveCardTarget(req.SurfaceID, args.ProposalID, firstNonEmpty(args.SessionID, req.SessionID))
	if pid == "" {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "proposalId is required")
	}

	s.mu.Lock()
	draft := s.proposalDrafts[pid]
	if args.UseWorktree != nil {
		draft.UseWorktree = *args.UseWorktree
		draft.HasWorktreeSet = true
	}
	if args.Model != nil {
		draft.Model = strings.TrimSpace(*args.Model)
		draft.HasModelSet = true
	}
	if args.ThinkingEffort != nil {
		draft.ThinkingEffort = normalizeEffortValue(*args.ThinkingEffort)
		draft.HasEffortSet = true
	}
	s.proposalDrafts[pid] = draft
	if prop, ok := s.proposals[pid]; ok && prop.Status == ProposalPending {
		if draft.HasWorktreeSet {
			prop.UseWorktree = draft.UseWorktree
		}
		if draft.HasModelSet {
			prop.Model = draft.Model
		}
		if draft.HasEffortSet {
			prop.ThinkingEffort = draft.ThinkingEffort
		}
		s.proposals[pid] = prop
		if prop.ToolCallID != "" && prop.ToolCallID != pid {
			s.proposals[prop.ToolCallID] = prop
		}
	}
	s.mu.Unlock()

	s.refreshProposalMountedCards(ctx, host, pid, "")
	return marshalRPCResult(map[string]any{
		"ok":             true,
		"proposalId":     pid,
		"useWorktree":    draft.UseWorktree,
		"model":          draft.Model,
		"thinkingEffort": draft.ThinkingEffort,
	})
}

func (s *spawnService) handleOfferDecisionRPC(
	_ context.Context,
	req pluginapi.UIRPCRequest,
	_ *pluginsdk.Host,
	action OfferAction,
) (pluginapi.UIRPCResponse, error) {
	var args cardActionMeta
	if err := decodeOptionalJSON(req.Args, &args); err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid offer decision args")
	}

	offerID := strings.TrimSpace(args.OfferID)
	sid := firstNonEmpty(args.SessionID, req.SessionID)
	if offerID == "" {
		s.mu.Lock()
		if mc, ok := s.mountedCards[req.SurfaceID]; ok {
			offerID = firstNonEmpty(mc.OfferID, mc.ProposalID)
			sid = firstNonEmpty(sid, mc.SessionID)
		}
		if offerID == "" && sid != "" {
			offerID = s.sessionOfferID[sid]
		}
		s.mu.Unlock()
	}
	if offerID == "" {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "no pending offer found")
	}

	modelVal := ""
	hasModelSet := args.Model != nil
	if hasModelSet {
		modelVal = strings.TrimSpace(*args.Model)
	}
	effortVal := ""
	hasEffortSet := args.ThinkingEffort != nil
	if hasEffortSet {
		effortVal = normalizeEffortValue(*args.ThinkingEffort)
	}
	dec := OfferDecision{
		Action:         action,
		Model:          modelVal,
		HasModelSet:    hasModelSet,
		ThinkingEffort: effortVal,
		HasEffortSet:   hasEffortSet,
		UseWorktree:    args.UseWorktree,
	}
	offer, resolved := s.resolveOffer(offerID, dec)
	if !resolved {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("offer %q is not pending", offerID))
	}

	return marshalRPCResult(map[string]any{
		"ok":        true,
		"offerId":   offer.ID,
		"sessionId": offer.SessionID,
		"action":    action,
	})
}

func (s *spawnService) handleOpenSessionRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	var args struct {
		SessionID       string `json:"sessionId,omitempty"`
		TargetSessionID string `json:"targetSessionId,omitempty"`
		Target          string `json:"target,omitempty"`
		GestureToken    string `json:"gestureToken,omitempty"`
	}
	if err := decodeOptionalJSON(req.Args, &args); err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid open_session args")
	}
	targetID := firstNonEmpty(args.TargetSessionID, args.Target, args.SessionID)
	if targetID == "" {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "open_session requires target sessionId")
	}
	if err := s.openSessionHostAction(ctx, host, targetID, args.GestureToken); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	return marshalRPCResult(map[string]any{
		"ok":        true,
		"sessionId": targetID,
	})
}

func (s *spawnService) openSessionHostAction(ctx context.Context, host *pluginsdk.Host, targetSessionID, gestureToken string) error {
	targetID := strings.TrimSpace(targetSessionID)
	if targetID == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "target sessionId is required")
	}
	token := strings.TrimSpace(gestureToken)
	if token == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "openSession requires non-empty gestureToken")
	}
	targetHost := s.resolveHost(host)
	if targetHost == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	return targetHost.HostAction(ctx, uischema.HostAction{
		Kind:         uischema.HostActionOpenSession,
		Target:       targetID,
		GestureToken: token,
	})
}

func (s *spawnService) resolveCardTarget(surfaceID, explicitID, sessionID string) (string, string) {
	pid := strings.TrimSpace(explicitID)
	sid := strings.TrimSpace(sessionID)
	if pid != "" && sid != "" {
		return pid, sid
	}
	s.mu.Lock()
	if mc, ok := s.mountedCards[surfaceID]; ok {
		pid = firstNonEmpty(pid, mc.ProposalID, mc.OfferID)
		sid = firstNonEmpty(sid, mc.SessionID)
	}
	s.mu.Unlock()
	return pid, sid
}

func decodeOptionalJSON(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	return json.Unmarshal(trimmed, dst)
}

func marshalRPCResult(v any) (pluginapi.UIRPCResponse, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeHandlerError, "encode ui rpc result failed")
	}
	return pluginapi.UIRPCResponse{Result: raw}, nil
}

func normalizeEffortValue(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" || v == "default" {
		return ""
	}
	return v
}
