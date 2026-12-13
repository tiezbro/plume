// ui_cards.go 实现 UISlotRequestCard 与 UISlotToolCard 的卡片载荷构建、
// ui.mount/ui.unmount 生命周期管理与已挂载卡片热刷新。
package spawnsession

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

type offerCardPayload struct {
	OfferID        string       `json:"offerId"`
	SessionID      string       `json:"sessionId"`
	Title          string       `json:"title"`
	UseWorktree    bool         `json:"useWorktree"`
	Model          string       `json:"model,omitempty"`
	ThinkingEffort string       `json:"thinkingEffort,omitempty"`
	ExpiresAt      int64        `json:"expiresAt,omitempty"`
	Pending        bool         `json:"pending"`
	SummaryCard    *SummaryCard `json:"summaryCard,omitempty"`
}

func (s *spawnService) handleUIMount(ctx context.Context, req pluginapi.UIMountRequest, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	targetHost := s.resolveHost(host)
	sid := strings.TrimSpace(req.SessionID)

	switch req.Kind {
	case pluginapi.UISlotNativeSettings:
		s.mu.Lock()
		s.settingsActive = true
		s.mu.Unlock()
		return s.publishSettings(ctx, targetHost)

	case pluginapi.UISlotComposerAbove:
		if sid == "" {
			if parsed, ok := parseSessionSurface(req.SurfaceID, ComposerAboveSlotID); ok {
				sid = parsed
			}
		}
		if sid == "" {
			return nil
		}
		s.mu.Lock()
		s.mountedComposer[sid] = true
		s.mu.Unlock()
		s.probeSessionWorktree(ctx, targetHost, sid)
		return s.publishComposerAbove(ctx, targetHost, sid)

	case pluginapi.UISlotEnvironmentSection:
		if sid == "" {
			if parsed, ok := parseSessionSurface(req.SurfaceID, EnvSectionSlotID); ok {
				sid = parsed
			}
		}
		if sid == "" {
			return nil
		}
		s.mu.Lock()
		s.mountedEnv[sid] = true
		s.mu.Unlock()
		return s.publishEnvironmentSection(ctx, targetHost, sid)

	case pluginapi.UISlotRequestCard, pluginapi.UISlotToolCard:
		mc := parseMountedCard(req)
		s.mu.Lock()
		s.mountedCards[req.SurfaceID] = mc
		s.mu.Unlock()
		return s.republishMountedCard(ctx, targetHost, req.SurfaceID)

	default:
		return nil
	}
}

func (s *spawnService) handleUIUnmount(_ context.Context, body pluginapi.UIUnmountBody, _ *pluginsdk.Host) error {
	surfID := strings.TrimSpace(body.SurfaceID)
	if surfID == "" {
		return nil
	}
	s.mu.Lock()
	delete(s.mountedCards, surfID)
	delete(s.slotBindings, surfID)
	if sid, ok := parseSessionSurface(surfID, ComposerAboveSlotID); ok {
		delete(s.mountedComposer, sid)
	}
	if sid, ok := parseSessionSurface(surfID, EnvSectionSlotID); ok {
		delete(s.mountedEnv, sid)
	}
	s.mu.Unlock()
	return nil
}

func (s *spawnService) buildProposalDetails(locale string, prop Proposal) SpawnToolDetails {
	txt := textsForLocale(locale)
	status := s.effectiveProposalStatus(prop, prop.OriginSessionID)
	startedID := firstNonEmpty(prop.StartedSessionID, s.startedSessionForProposal(prop.ID), s.startedSessionForProposal(prop.ToolCallID))
	if startedID != "" {
		status = ProposalStarted
	}

	tone := string(uischema.ToneNeutral)
	switch status {
	case ProposalPending:
		tone = string(uischema.ToneInfo)
	case ProposalStarted, ProposalOfferAccepted:
		tone = string(uischema.ToneSuccess)
	case ProposalExpired, ProposalWithdrawn, ProposalDismissed, ProposalOfferDeclined:
		tone = string(uischema.ToneNeutral)
	}
	if prop.LastError != "" && status == ProposalPending {
		tone = string(uischema.ToneDanger)
	}

	ctxLabel := txt.labelContextFresh
	if prop.Context == ContextFork {
		ctxLabel = txt.labelContextFork
	}
	badges := []SummaryCardBadge{{Label: ctxLabel, Tone: string(uischema.ToneNeutral)}}
	if prop.UseWorktree {
		wtText := txt.labelWorktreeBr
		if br := strings.TrimSpace(prop.WorktreeBranch); br != "" {
			wtText = br
		}
		badges = append(badges, SummaryCardBadge{Label: wtText, Tone: string(uischema.ToneInfo)})
	}

	var fields []SummaryCardField
	if mdl := strings.TrimSpace(prop.Model); mdl != "" {
		fields = append(fields, SummaryCardField{Label: txt.labelModel, Value: mdl})
	}
	if eff := strings.TrimSpace(prop.ThinkingEffort); eff != "" {
		fields = append(fields, SummaryCardField{Label: txt.labelThinking, Value: txt.effortLabel(eff)})
	}

	card := SummaryCard{
		Title:      firstNonEmpty(prop.Title, txt.proposalCardTitle),
		Icon:       "git-fork",
		Status:     txt.proposalStatusLabel(status),
		StatusTone: tone,
		Badges:     badges,
		Fields:     fields,
		Preview:    firstNonEmpty(prop.Summary, ExcerptRunes(prop.Prompt, 140)),
		Body:       firstNonEmpty(prop.Summary, prop.Prompt),
		ErrorText:  strings.TrimSpace(prop.LastError),
	}

	switch {
	case status == ProposalStarted && startedID != "":
		card.PrimaryAction = &SummaryCardAction{
			ID:              "open-started-session",
			Label:           txt.btnOpenSession,
			Icon:            "arrow-up-right",
			Tooltip:         txt.btnOpenSession,
			HostAction:      string(uischema.HostActionOpenSession),
			Target:          startedID,
			TargetKind:      "session",
			TargetSessionID: startedID,
		}
	case status == ProposalPending:
		card.PrimaryAction = &SummaryCardAction{
			ID:        "approve-proposal",
			Label:     txt.btnStartProposal,
			Icon:      "play",
			RPCMethod: rpcProposalApprove,
			RPCArgs: map[string]any{
				"proposalId":     prop.ID,
				"sessionId":      prop.OriginSessionID,
				"useWorktree":    prop.UseWorktree,
				"model":          prop.Model,
				"thinkingEffort": prop.ThinkingEffort,
			},
		}
		card.LinkAction = &SummaryCardAction{
			ID:        "dismiss-proposal",
			Label:     txt.btnDismiss,
			Icon:      "x",
			RPCMethod: rpcProposalDismiss,
			RPCArgs: map[string]any{
				"proposalId": prop.ID,
				"sessionId":  prop.OriginSessionID,
			},
		}
	}

	return SpawnToolDetails{
		ProposalID:       prop.ID,
		Initiation:       prop.Initiation,
		Title:            prop.Title,
		Prompt:           prop.Prompt,
		Background:       prop.Background,
		Summary:          prop.Summary,
		Context:          prop.Context,
		Name:             prop.Name,
		UseWorktree:      prop.UseWorktree,
		Model:            prop.Model,
		ThinkingEffort:   prop.ThinkingEffort,
		OriginSessionID:  prop.OriginSessionID,
		StartedSessionID: startedID,
		WorktreePath:     prop.WorktreePath,
		WorktreeBranch:   prop.WorktreeBranch,
		CreatedAt:        prop.CreatedAt,
		Status:           string(status),
		ErrorText:        prop.LastError,
		SummaryCard:      &card,
	}
}

func (s *spawnService) buildHandOffDetails(locale string, det HandOffToolDetails) HandOffToolDetails {
	txt := textsForLocale(locale)
	var badges []SummaryCardBadge
	badges = append(badges, SummaryCardBadge{Label: txt.labelContextFork, Tone: string(uischema.ToneNeutral)})
	if det.UseWorktree {
		wtText := firstNonEmpty(det.WorktreeBranch, txt.labelWorktreeBr)
		badges = append(badges, SummaryCardBadge{Label: wtText, Tone: string(uischema.ToneInfo)})
	}
	card := SummaryCard{
		Title:      firstNonEmpty(det.Title, txt.handOffCardTitle),
		Icon:       "git-fork",
		Status:     txt.handOffBadge,
		StatusTone: string(uischema.ToneSuccess),
		Badges:     badges,
		Preview:    ExcerptRunes(det.Prompt, 140),
		Body:       det.Prompt,
	}
	if det.StartedSessionID != "" {
		card.PrimaryAction = &SummaryCardAction{
			ID:              "open-handoff-session",
			Label:           txt.btnOpenSession,
			Icon:            "arrow-up-right",
			HostAction:      string(uischema.HostActionOpenSession),
			Target:          det.StartedSessionID,
			TargetKind:      "session",
			TargetSessionID: det.StartedSessionID,
		}
	}
	det.SummaryCard = &card
	return det
}

func (s *spawnService) buildOfferCardPayload(locale string, offer PendingOffer, pending bool) offerCardPayload {
	txt := textsForLocale(locale)
	status := txt.offerPendingBadge
	tone := string(uischema.ToneInfo)
	if !pending {
		status = txt.offerDeclinedBadge
		tone = string(uischema.ToneNeutral)
	}
	card := SummaryCard{
		Title:      firstNonEmpty(offer.Title, txt.offerHeadline),
		Icon:       "git-fork",
		Status:     status,
		StatusTone: tone,
		Preview:    txt.offerHeadline,
		Body:       offer.Title,
	}
	if pending {
		card.PrimaryAction = &SummaryCardAction{
			ID:        "accept-offer",
			Label:     txt.btnOfferOpenNew,
			Icon:      "square-pen",
			RPCMethod: rpcOfferAccept,
			RPCArgs: map[string]any{
				"offerId":        offer.ID,
				"sessionId":      offer.SessionID,
				"useWorktree":    offer.UseWorktree,
				"model":          offer.Model,
				"thinkingEffort": offer.ThinkingEffort,
			},
		}
		card.LinkAction = &SummaryCardAction{
			ID:        "decline-offer",
			Label:     txt.btnOfferStayHere,
			Icon:      "message-circle",
			RPCMethod: rpcOfferDecline,
			RPCArgs: map[string]any{
				"offerId":   offer.ID,
				"sessionId": offer.SessionID,
			},
		}
	}
	return offerCardPayload{
		OfferID:        offer.ID,
		SessionID:      offer.SessionID,
		Title:          offer.Title,
		UseWorktree:    offer.UseWorktree,
		Model:          offer.Model,
		ThinkingEffort: offer.ThinkingEffort,
		ExpiresAt:      offer.ExpiresAt,
		Pending:        pending,
		SummaryCard:    &card,
	}
}

func (s *spawnService) republishMountedCard(ctx context.Context, host *pluginsdk.Host, surfaceID string) error {
	targetHost := s.resolveHost(host)
	if targetHost == nil {
		return nil
	}
	s.mu.Lock()
	mc, ok := s.mountedCards[surfaceID]
	s.mu.Unlock()
	if !ok {
		return nil
	}

	locale := s.currentLocale(targetHost)
	var payload any

	switch mc.Kind {
	case pluginapi.UISlotRequestCard:
		var offer PendingOffer
		var isPending bool
		s.mu.Lock()
		if mc.OfferID != "" {
			if w := s.pendingOffers[mc.OfferID]; w != nil && !w.done {
				offer, isPending = w.offer, true
			}
		}
		if !isPending && mc.SessionID != "" {
			if oid := s.sessionOfferID[mc.SessionID]; oid != "" {
				if w := s.pendingOffers[oid]; w != nil && !w.done {
					offer, isPending = w.offer, true
				}
			}
		}
		s.mu.Unlock()
		if offer.ID == "" {
			offer.ID = firstNonEmpty(mc.OfferID, mc.ProposalID, surfaceID)
			offer.SessionID = mc.SessionID
		}
		payload = s.buildOfferCardPayload(locale, offer, isPending)

	case pluginapi.UISlotToolCard:
		// 仅对插件内已知的实时提案推送 summary_card.updated；无提案记录时交由宿主直接按 ToolResult.Details 渲染，不伪造空白待审批卡。
		prop, found := s.lookupProposalAny(mc.ProposalID)
		if !found {
			return nil
		}
		payload = s.buildProposalDetails(locale, prop)

	default:
		return nil
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return s.publishEvent(ctx, targetHost, mc.SurfaceID, mc.SlotID, cardEventUpdated, raw)
}

func (s *spawnService) refreshProposalMountedCards(ctx context.Context, host *pluginsdk.Host, proposalID, toolCallID string) {
	p1, p2 := strings.TrimSpace(proposalID), strings.TrimSpace(toolCallID)
	s.mu.Lock()
	var targets []string
	for sid, mc := range s.mountedCards {
		if mc.Kind != pluginapi.UISlotToolCard {
			continue
		}
		if (p1 != "" && mc.ProposalID == p1) || (p2 != "" && mc.ProposalID == p2) {
			targets = append(targets, sid)
		}
	}
	s.mu.Unlock()
	slices.Sort(targets)
	for _, surfID := range targets {
		_ = s.republishMountedCard(ctx, host, surfID)
	}
}

func (s *spawnService) refreshOfferMountedCards(ctx context.Context, host *pluginsdk.Host, offerID, sessionID string) {
	oid, sessID := strings.TrimSpace(offerID), strings.TrimSpace(sessionID)
	s.mu.Lock()
	var targets []string
	for surfID, mc := range s.mountedCards {
		if mc.Kind != pluginapi.UISlotRequestCard {
			continue
		}
		if (oid != "" && (mc.OfferID == oid || mc.ProposalID == oid)) || (sessID != "" && mc.SessionID == sessID) {
			targets = append(targets, surfID)
		}
	}
	s.mu.Unlock()
	slices.Sort(targets)
	for _, surfID := range targets {
		_ = s.republishMountedCard(ctx, host, surfID)
	}
}

func parseMountedCard(req pluginapi.UIMountRequest) mountedCard {
	mc := mountedCard{
		SurfaceID:  req.SurfaceID,
		SlotID:     req.SlotID,
		Kind:       req.Kind,
		SessionID:  strings.TrimSpace(req.SessionID),
		RawContext: bytes.Clone(bytes.TrimSpace(req.Context)),
	}
	if len(mc.RawContext) == 0 || bytes.Equal(mc.RawContext, []byte("null")) {
		return mc
	}
	var env struct {
		ProposalID string          `json:"proposalId,omitempty"`
		OfferID    string          `json:"offerId,omitempty"`
		RequestID  string          `json:"requestId,omitempty"`
		CallID     string          `json:"callId,omitempty"`
		CardID     string          `json:"cardId,omitempty"`
		SessionID  string          `json:"sessionId,omitempty"`
		ToolName   string          `json:"toolName,omitempty"`
		Details    json.RawMessage `json:"details,omitempty"`
		Payload    json.RawMessage `json:"payload,omitempty"`
	}
	if json.Unmarshal(mc.RawContext, &env) != nil {
		return mc
	}
	mc.SessionID = firstNonEmpty(mc.SessionID, env.SessionID)
	mc.ToolName = strings.TrimSpace(env.ToolName)
	mc.OfferID = firstNonEmpty(env.OfferID, env.RequestID)
	mc.ProposalID = firstNonEmpty(env.ProposalID, env.CallID, env.CardID)

	for _, nested := range []json.RawMessage{env.Details, env.Payload} {
		if len(bytes.TrimSpace(nested)) == 0 {
			continue
		}
		var det struct {
			ProposalID string `json:"proposalId,omitempty"`
			OfferID    string `json:"offerId,omitempty"`
		}
		if json.Unmarshal(nested, &det) == nil {
			mc.ProposalID = firstNonEmpty(mc.ProposalID, det.ProposalID)
			mc.OfferID = firstNonEmpty(mc.OfferID, det.OfferID)
		}
	}
	return mc
}
