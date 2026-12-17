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
		return s.publishNativeSettings(ctx, targetHost)

	case pluginapi.UISlotGeneralSettings:
		s.mu.Lock()
		s.settingsActive = true
		s.mu.Unlock()
		return s.publishGeneralSettings(ctx, targetHost)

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
	return s.buildProposalDetailsForView(prop, prop.OriginSessionID)
}

func (s *spawnService) buildProposalDetailsForView(prop Proposal, viewSessionID string) SpawnToolDetails {
	viewSID := firstNonEmpty(viewSessionID, prop.OriginSessionID)
	status := s.effectiveProposalStatus(prop, viewSID)
	startedID := firstNonEmpty(prop.StartedSessionID, s.startedSessionForProposal(prop.ID), s.startedSessionForProposal(prop.ToolCallID))
	if status != ProposalInherited && startedID != "" {
		status = ProposalStarted
	}
	var wtSup *bool
	var startedStatus string
	s.mu.Lock()
	if sup, ok := s.worktreeSupport[prop.OriginSessionID]; ok && sup != nil {
		b := *sup
		wtSup = &b
	}
	if startedID != "" {
		if link, ok := s.links[startedID]; ok {
			startedStatus = strings.TrimSpace(link.Status)
		}
	}
	s.mu.Unlock()

	return SpawnToolDetails{
		ProposalID:        prop.ID,
		Initiation:        prop.Initiation,
		Title:             prop.Title,
		Prompt:            prop.Prompt,
		Background:        prop.Background,
		Summary:           prop.Summary,
		Context:           prop.Context,
		Name:              prop.Name,
		UseWorktree:       prop.UseWorktree,
		Model:             prop.Model,
		ThinkingEffort:    prop.ThinkingEffort,
		OriginSessionID:   prop.OriginSessionID,
		StartedSessionID:  startedID,
		WorktreePath:      prop.WorktreePath,
		WorktreeBranch:    prop.WorktreeBranch,
		CreatedAt:         prop.CreatedAt,
		Status:            string(status),
		ErrorText:         prop.LastError,
		WorktreeSupported: wtSup,
		StartedStatus:     startedStatus,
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
		if isHandOffToolName(mc.ToolName) {
			det, ok := s.resolveHandOffDetailsForMount(ctx, targetHost, mc)
			if !ok {
				return nil
			}
			payload = det
			break
		}
		// 优先命中内存提案；缺失时按需从会话消息与会话列表懒恢复历史提案/撤回/派生记录。
		prop, found := s.lookupProposalAny(mc.ProposalID)
		if !found && mc.SessionID != "" {
			s.recoverSessionHistory(ctx, targetHost, mc.SessionID)
			prop, found = s.lookupProposalAny(mc.ProposalID)
		}
		if !found {
			return nil
		}
		if prop.OriginSessionID != "" {
			s.ensureWorktreeSupportCached(ctx, targetHost, prop.OriginSessionID)
		}
		payload = s.buildProposalDetailsForView(prop, mc.SessionID)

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

func (s *spawnService) refreshLinkMountedCards(ctx context.Context, host *pluginsdk.Host, childSessionID string) {
	cid := strings.TrimSpace(childSessionID)
	if cid == "" {
		return
	}
	s.mu.Lock()
	link, hasLink := s.links[cid]
	var targets []string
	for surfID, mc := range s.mountedCards {
		if mc.Kind != pluginapi.UISlotToolCard {
			continue
		}
		matched := false
		if hasLink && ((link.ProposalID != "" && mc.ProposalID == link.ProposalID) || (link.ToolCallID != "" && mc.ProposalID == link.ToolCallID)) {
			matched = true
		}
		if !matched && mc.ProposalID != "" && s.startedByProposal[mc.ProposalID] == cid {
			matched = true
		}
		if matched {
			targets = append(targets, surfID)
		}
	}
	s.mu.Unlock()
	slices.Sort(targets)
	for _, surfID := range targets {
		_ = s.republishMountedCard(ctx, host, surfID)
	}
}

func (s *spawnService) ensureWorktreeSupportCached(ctx context.Context, host *pluginsdk.Host, sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || host == nil {
		return
	}
	s.mu.Lock()
	_, cached := s.worktreeSupport[sid]
	s.mu.Unlock()
	if cached {
		return
	}
	_, _ = s.fetchSessionMeta(ctx, host, sid)
}

func isHandOffToolName(raw string) bool {
	name := strings.TrimSpace(raw)
	if idx := strings.LastIndex(name, "/"); idx >= 0 {
		name = name[idx+1:]
	}
	return strings.EqualFold(strings.TrimSpace(name), ToolHandOffToSession)
}

func (s *spawnService) resolveHandOffDetailsForMount(ctx context.Context, host *pluginsdk.Host, mc mountedCard) (HandOffToolDetails, bool) {
	var det HandOffToolDetails
	if len(mc.RawContext) > 0 {
		var env struct {
			Details json.RawMessage `json:"details,omitempty"`
		}
		if json.Unmarshal(mc.RawContext, &env) == nil && len(bytes.TrimSpace(env.Details)) > 0 {
			_ = json.Unmarshal(env.Details, &det)
		}
	}
	det.ProposalID = firstNonEmpty(det.ProposalID, mc.ProposalID)
	startedID := firstNonEmpty(det.StartedSessionID, s.startedSessionForProposal(det.ProposalID))
	if startedID == "" && host != nil && mc.SessionID != "" {
		s.recoverSessionHistory(ctx, host, mc.SessionID)
		startedID = firstNonEmpty(det.StartedSessionID, s.startedSessionForProposal(det.ProposalID))
	}
	if startedID == "" {
		return HandOffToolDetails{}, false
	}
	det.StartedSessionID = startedID
	s.mu.Lock()
	if link, ok := s.links[startedID]; ok {
		det.Title = firstNonEmpty(det.Title, link.Title)
		det.Name = firstNonEmpty(det.Name, link.Name)
		det.OriginSessionID = firstNonEmpty(det.OriginSessionID, link.OriginSessionID, mc.SessionID)
		det.WorktreePath = firstNonEmpty(det.WorktreePath, link.WorktreePath)
		det.WorktreeBranch = firstNonEmpty(det.WorktreeBranch, link.WorktreeBranch)
		det.StartedStatus = strings.TrimSpace(link.Status)
		if det.CreatedAt == 0 {
			det.CreatedAt = link.CreatedAt
		}
	}
	s.mu.Unlock()
	return det, true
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
