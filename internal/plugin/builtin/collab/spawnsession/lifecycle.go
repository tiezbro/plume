// lifecycle.go 处理 plume.spawn-session 的宿主 Hook、会话状态观测、清理归档及语言切换热刷新逻辑。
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

func (s *spawnService) handleHookEvent(ctx context.Context, ev pluginapi.HookEvent) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	host := s.resolveHost(nil)
	sid := strings.TrimSpace(ev.SessionID)
	if sid == "" {
		return nil
	}

	switch ev.Name {
	case pluginapi.EventTurnFinished:
		return s.handleTurnFinished(ctx, host, ev)
	case pluginapi.EventSessionOpened:
		s.refreshSessionSurfaces(ctx, host, sid)
		return nil
	case pluginapi.EventSessionClosed:
		return s.handleSessionClosed(sid)
	case pluginapi.EventSessionDeleted:
		return s.handleSessionRemoved(ctx, host, sid)
	case pluginapi.EventSessionArchived:
		return s.handleSessionArchived(ctx, host, sid, ev.Payload)
	case pluginapi.EventSessionStopped:
		s.updateLinkStatusAndRefresh(ctx, host, sid, "stopped")
		return nil
	default:
		return nil
	}
}

func (s *spawnService) handleSessionEvent(ctx context.Context, ev pluginapi.SessionEventBody) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	host := s.resolveHost(nil)
	sid := strings.TrimSpace(ev.SessionID)
	if sid == "" {
		return nil
	}

	switch strings.ToLower(strings.TrimSpace(ev.Event)) {
	case "turn.started":
		s.recordTurnStartFromPayload(sid, ev.Payload)
		s.updateLinkStatusAndRefresh(ctx, host, sid, "running")
	case "turn.finished":
		var payload struct {
			TurnID  string `json:"turnId,omitempty"`
			Outcome string `json:"outcome,omitempty"`
		}
		if len(bytes.TrimSpace(ev.Payload)) > 0 {
			_ = json.Unmarshal(ev.Payload, &payload)
		}
		hookEv := pluginapi.HookEvent{
			Name:      pluginapi.EventTurnFinished,
			EventID:   "se-" + sid,
			SessionID: sid,
			TurnID:    firstNonEmpty(payload.TurnID, "turn-"+sid),
			Outcome:   normalizeHookOutcome(payload.Outcome),
			Payload:   ev.Payload,
		}
		return s.handleTurnFinished(ctx, host, hookEv)
	case "session.status":
		s.handleSessionStatusObservation(ctx, host, sid, ev.Payload)
	case string(pluginapi.EventSessionClosed):
		return s.handleSessionClosed(sid)
	case string(pluginapi.EventSessionDeleted):
		return s.handleSessionRemoved(ctx, host, sid)
	case string(pluginapi.EventSessionArchived):
		return s.handleSessionArchived(ctx, host, sid, ev.Payload)
	case string(pluginapi.EventSessionStopped):
		s.updateLinkStatusAndRefresh(ctx, host, sid, "stopped")
	}
	return nil
}

func (s *spawnService) handleSessionStatusObservation(ctx context.Context, host *pluginsdk.Host, sid string, payload json.RawMessage) {
	if len(bytes.TrimSpace(payload)) == 0 {
		return
	}
	var st struct {
		Running      bool `json:"running"`
		WaitingCount int  `json:"waitingCount"`
		Done         bool `json:"done"`
	}
	if json.Unmarshal(payload, &st) != nil {
		return
	}
	nextStatus := ""
	switch {
	case st.WaitingCount > 0:
		nextStatus = "waiting"
	case st.Running:
		nextStatus = "running"
	case st.Done:
		nextStatus = "done"
	}
	if nextStatus != "" {
		s.updateLinkStatusWaitingAndRefresh(ctx, host, sid, nextStatus, st.WaitingCount > 0)
	}
}

// handleSessionClosed 仅在切换会话/关闭视图时释放本会话的已挂载视图态，
// 绝不取消在途 Offer，也绝不删除 s.links、pendingArchive 或提案状态。
func (s *spawnService) handleSessionClosed(sid string) error {
	s.mu.Lock()
	for surfID, mc := range s.mountedComposer {
		if mc.SessionID == sid {
			delete(s.mountedComposer, surfID)
			delete(s.slotBindings, surfID)
		}
	}
	for surfID, mc := range s.mountedCards {
		if mc.SessionID == sid {
			delete(s.mountedCards, surfID)
			delete(s.slotBindings, surfID)
		}
	}
	delete(s.mountedEnv, sid)
	delete(s.slotBindings, sessionScopedSurfaceID(sid, EnvSectionSlotID))
	s.mu.Unlock()
	return nil
}

func (s *spawnService) handleSessionRemoved(ctx context.Context, host *pluginsdk.Host, sid string) error {
	s.cancelOffersForSession(sid)

	var originID string
	var composerTargets []mountedComposerSurface
	s.mu.Lock()
	delete(s.pendingArchive, sid)
	delete(s.turnProposals, sid)
	delete(s.activeTurnID, sid)
	delete(s.turnCauses, sid)
	delete(s.peerReadOrigin, sid)
	delete(s.worktreeSupport, sid)
	for surfID, mc := range s.mountedComposer {
		if mc.SessionID == sid {
			composerTargets = append(composerTargets, mc)
			delete(s.mountedComposer, surfID)
		}
	}
	delete(s.mountedEnv, sid)
	delete(s.publishedWorktre, sid)
	if link, ok := s.links[sid]; ok {
		originID = link.OriginSessionID
		delete(s.links, sid)
	}
	for pid, acc := range s.acceptedOffers {
		if acc.SessionID == sid {
			delete(s.acceptedOffers, pid)
		}
	}
	s.mu.Unlock()

	slices.SortFunc(composerTargets, func(a, b mountedComposerSurface) int {
		return strings.Compare(a.SurfaceID, b.SurfaceID)
	})
	_ = s.persistState(ctx, host)
	_ = s.clearSessionNativeSlots(ctx, host, sid, composerTargets)
	if originID != "" {
		s.refreshSessionSurfaces(ctx, host, originID)
	}
	_ = s.publishNativeSettings(ctx, host)
	return nil
}

func (s *spawnService) handleSessionArchived(ctx context.Context, host *pluginsdk.Host, sid string, payload json.RawMessage) error {
	var p struct {
		Archived *bool `json:"archived,omitempty"`
	}
	if len(bytes.TrimSpace(payload)) > 0 {
		_ = json.Unmarshal(payload, &p)
	}
	if p.Archived != nil && !*p.Archived {
		s.updateLinkStatusAndRefresh(ctx, host, sid, "started")
		return nil
	}
	s.cancelOffersForSession(sid)

	var originID string
	s.mu.Lock()
	delete(s.pendingArchive, sid)
	delete(s.turnProposals, sid)
	delete(s.activeTurnID, sid)
	delete(s.turnCauses, sid)
	delete(s.peerReadOrigin, sid)
	if link, ok := s.links[sid]; ok {
		link.Status = "archived"
		link.WaitingApproval = false
		s.links[sid] = link
		originID = link.OriginSessionID
	}
	s.mu.Unlock()

	_ = s.persistState(ctx, host)
	if originID != "" {
		s.refreshSessionSurfaces(ctx, host, originID)
	}
	s.refreshSessionSurfaces(ctx, host, sid)
	s.refreshLinkMountedCards(ctx, host, sid)
	return nil
}

func (s *spawnService) updateLinkStatusAndRefresh(ctx context.Context, host *pluginsdk.Host, sid, status string) {
	s.updateLinkStatusWaitingAndRefresh(ctx, host, sid, status, status == "waiting")
}

func (s *spawnService) updateLinkStatusWaitingAndRefresh(ctx context.Context, host *pluginsdk.Host, sid, status string, waiting bool) {
	var originID string
	changed := false
	s.mu.Lock()
	if link, ok := s.links[sid]; ok && (link.Status != status || link.WaitingApproval != waiting) {
		link.Status = status
		link.WaitingApproval = waiting
		s.links[sid] = link
		originID = link.OriginSessionID
		changed = true
	}
	s.mu.Unlock()

	if changed {
		if originID != "" {
			s.refreshSessionSurfaces(ctx, host, originID)
		}
		s.refreshLinkMountedCards(ctx, host, sid)
	}
}

func (s *spawnService) handleLocaleChanged(ctx context.Context, locale string, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	targetHost := s.resolveHost(host)

	s.mu.Lock()
	s.locale = pluginapi.NormalizeLocale(locale)
	activeSettings := s.settingsActive
	composerSIDSet := make(map[string]bool, len(s.mountedComposer))
	for _, mc := range s.mountedComposer {
		if mc.SessionID != "" {
			composerSIDSet[mc.SessionID] = true
		}
	}
	composerSIDs := mapSortedKeys(composerSIDSet)
	envSIDs := mapSortedKeys(s.mountedEnv)
	cardIDs := make([]string, 0, len(s.mountedCards))
	for k := range s.mountedCards {
		cardIDs = append(cardIDs, k)
	}
	s.mu.Unlock()

	slices.Sort(cardIDs)
	if activeSettings {
		if err := s.publishSettings(ctx, targetHost); err != nil {
			return err
		}
	}
	for _, sid := range composerSIDs {
		_ = s.publishComposerAbove(ctx, targetHost, sid)
	}
	for _, sid := range envSIDs {
		_ = s.publishEnvironmentSection(ctx, targetHost, sid)
	}
	for _, surfaceID := range cardIDs {
		_ = s.republishMountedCard(ctx, targetHost, surfaceID)
	}
	return nil
}

func (s *spawnService) recordTurnStartFromPayload(sid string, raw json.RawMessage) {
	cause := parseTurnCauseFromPayload(raw)
	var p struct {
		TurnID         string `json:"turnId,omitempty"`
		PeerReadOrigin bool   `json:"peerReadOrigin,omitempty"`
	}
	if len(bytes.TrimSpace(raw)) > 0 {
		_ = json.Unmarshal(raw, &p)
	}
	turnID := strings.TrimSpace(p.TurnID)
	s.mu.Lock()
	if cause != turnCauseUnknown {
		s.turnCauses[sid] = cause
	}
	if turnID != "" && s.activeTurnID[sid] != turnID {
		s.activeTurnID[sid] = turnID
		delete(s.turnProposals, sid)
	}
	if p.PeerReadOrigin {
		s.peerReadOrigin[sid] = true
	}
	s.mu.Unlock()
}

func parseTurnCauseFromPayload(raw json.RawMessage) turnCauseKind {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return turnCauseUnknown
	}
	var p struct {
		CanAutoSpawn *bool  `json:"canAutoSpawn,omitempty"`
		IsHuman      *bool  `json:"isHuman,omitempty"`
		Cause        string `json:"cause,omitempty"`
		TurnCause    string `json:"turnCause,omitempty"`
		By           string `json:"by,omitempty"`
		Source       string `json:"source,omitempty"`
		Origin       string `json:"origin,omitempty"`
	}
	if json.Unmarshal(trimmed, &p) != nil {
		return turnCauseUnknown
	}
	if p.CanAutoSpawn != nil {
		if *p.CanAutoSpawn {
			return turnCauseHuman
		}
		return turnCauseNonHuman
	}
	if p.IsHuman != nil {
		if *p.IsHuman {
			return turnCauseHuman
		}
		return turnCauseNonHuman
	}
	tag := strings.ToLower(firstNonEmpty(p.Cause, p.TurnCause, p.By, p.Source, p.Origin))
	switch tag {
	case "":
		return turnCauseUnknown
	case "human", "user", "manual", "composer":
		return turnCauseHuman
	case "peer", "peer_letter", "report", "spawned_report", "launch", "plugin", "parent", "wakeup", "scheduled", "delivery", "auto", "system":
		return turnCauseNonHuman
	default:
		return turnCauseUnknown
	}
}

func normalizeHookOutcome(raw string) pluginapi.HookOutcome {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "cancelled", "canceled", "aborted", "interrupted", "stopped":
		return pluginapi.OutcomeCancelled
	case "failed", "error":
		return pluginapi.OutcomeFailed
	default:
		return pluginapi.OutcomeCompleted
	}
}
