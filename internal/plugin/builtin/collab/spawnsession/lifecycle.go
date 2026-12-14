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
	case pluginapi.EventSessionClosed, pluginapi.EventSessionDeleted:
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
		s.recordTurnCauseFromPayload(sid, ev.Payload)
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
	case string(pluginapi.EventSessionDeleted), string(pluginapi.EventSessionClosed):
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
		s.updateLinkStatusAndRefresh(ctx, host, sid, nextStatus)
	}
}

func (s *spawnService) handleSessionRemoved(ctx context.Context, host *pluginsdk.Host, sid string) error {
	s.cancelOffersForSession(sid)

	var originID string
	var composerTargets []mountedComposerSurface
	s.mu.Lock()
	delete(s.pendingArchive, sid)
	delete(s.turnProposals, sid)
	delete(s.turnCauses, sid)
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
	_ = s.publishSettings(ctx, host)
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
	delete(s.turnCauses, sid)
	if link, ok := s.links[sid]; ok {
		link.Status = "archived"
		s.links[sid] = link
		originID = link.OriginSessionID
	}
	s.mu.Unlock()

	_ = s.persistState(ctx, host)
	if originID != "" {
		s.refreshSessionSurfaces(ctx, host, originID)
	}
	s.refreshSessionSurfaces(ctx, host, sid)
	return nil
}

func (s *spawnService) updateLinkStatusAndRefresh(ctx context.Context, host *pluginsdk.Host, sid, status string) {
	var originID string
	s.mu.Lock()
	if link, ok := s.links[sid]; ok && link.Status != status {
		link.Status = status
		s.links[sid] = link
		originID = link.OriginSessionID
	}
	s.mu.Unlock()

	if originID != "" {
		s.refreshSessionSurfaces(ctx, host, originID)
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

func (s *spawnService) recordTurnCauseFromPayload(sid string, raw json.RawMessage) {
	cause := parseTurnCauseFromPayload(raw)
	if cause == turnCauseUnknown {
		return
	}
	s.mu.Lock()
	s.turnCauses[sid] = cause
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
