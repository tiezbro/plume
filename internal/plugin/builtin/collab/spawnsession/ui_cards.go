// ui_cards.go 实现 UISlotRequestCard、UISlotToolCard 与 UISlotComposerAbove 的业务载荷构建、
// ui.mount/ui.unmount 生命周期管理与已挂载卡片的 card.updated 热刷新。
package spawnsession

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

type offerCardPayload struct {
	OfferID        string `json:"offerId"`
	SessionID      string `json:"sessionId"`
	Title          string `json:"title"`
	UseWorktree    bool   `json:"useWorktree"`
	Model          string `json:"model,omitempty"`
	ThinkingEffort string `json:"thinkingEffort,omitempty"`
	ExpiresAt      int64  `json:"expiresAt,omitempty"`
	Pending        bool   `json:"pending"`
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
		surfID := strings.TrimSpace(req.SurfaceID)
		if surfID == "" {
			surfID = sessionScopedSurfaceID(sid, ComposerAboveSlotID)
		}
		slotID := firstNonEmpty(req.SlotID, ComposerAboveSlotID)
		s.mu.Lock()
		if prev, exists := s.mountedComposer[surfID]; exists && req.MountSeq > 0 && prev.MountSeq > 0 && req.MountSeq < prev.MountSeq {
			s.mu.Unlock()
			return nil
		}
		s.mountedComposer[surfID] = mountedComposerSurface{
			SurfaceID: surfID,
			SlotID:    slotID,
			SessionID: sid,
			MountSeq:  req.MountSeq,
		}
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
		if prev, exists := s.mountedCards[req.SurfaceID]; exists && req.MountSeq > 0 && prev.MountSeq > 0 && req.MountSeq < prev.MountSeq {
			s.mu.Unlock()
			return nil
		}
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
	if cur, ok := s.mountedCards[surfID]; ok {
		if body.MountSeq == 0 || cur.MountSeq == 0 || body.MountSeq >= cur.MountSeq {
			delete(s.mountedCards, surfID)
		}
	}
	if cur, ok := s.mountedComposer[surfID]; ok {
		if body.MountSeq == 0 || cur.MountSeq == 0 || body.MountSeq >= cur.MountSeq {
			delete(s.mountedComposer, surfID)
		}
	}
	delete(s.slotBindings, surfID)
	if sid, ok := parseSessionSurface(surfID, EnvSectionSlotID); ok {
		delete(s.mountedEnv, sid)
	}
	s.mu.Unlock()
	return nil
}

func (s *spawnService) buildProposalDetails(prop Proposal) SpawnToolDetails {
	status := s.effectiveProposalStatus(prop, prop.OriginSessionID)
	startedID := firstNonEmpty(prop.StartedSessionID, s.startedSessionForProposal(prop.ID), s.startedSessionForProposal(prop.ToolCallID))
	if startedID != "" {
		status = ProposalStarted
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
	}
}

func (s *spawnService) buildOfferCardPayload(offer PendingOffer, pending bool) offerCardPayload {
	return offerCardPayload{
		OfferID:        offer.ID,
		SessionID:      offer.SessionID,
		Title:          offer.Title,
		UseWorktree:    offer.UseWorktree,
		Model:          offer.Model,
		ThinkingEffort: offer.ThinkingEffort,
		ExpiresAt:      offer.ExpiresAt,
		Pending:        pending,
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
		payload = s.buildOfferCardPayload(offer, isPending)

	case pluginapi.UISlotToolCard:
		// 仅对插件内已知的实时提案推送 card.updated；无提案记录时交由宿主直接按 ToolResult.Details 渲染，不伪造空白待审批卡。
		prop, found := s.lookupProposalAny(mc.ProposalID)
		if !found {
			return nil
		}
		payload = s.buildProposalDetails(prop)

	default:
		return nil
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return s.publishEvent(ctx, targetHost, mc.SurfaceID, mc.SlotID, mc.MountSeq, cardEventUpdated, raw)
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
		MountSeq:   req.MountSeq,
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
