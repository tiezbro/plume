// ui_slots.go 处理三大原生轻槽位（composer_above / environment_section / native_settings）
// 的 ui.action 交互、worktree 状态探测以及 ui.publish 文档/事件发布。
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

func (s *spawnService) handleUIAction(ctx context.Context, req pluginapi.UIActionRequest, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	targetHost := s.resolveHost(host)

	var (
		ev    uischema.ActionEvent
		hasEv bool
	)
	if len(bytes.TrimSpace(req.Payload)) > 0 {
		decoded, err := pluginsdk.DecodeUIActionEvent(req)
		if err != nil {
			return err
		}
		ev = decoded
		hasEv = true
	}

	actionID := strings.TrimSpace(req.ActionID)
	if hasEv && strings.TrimSpace(ev.ActionID) != "" {
		actionID = strings.TrimSpace(ev.ActionID)
	}
	surfaceID := strings.TrimSpace(req.SurfaceID)
	if hasEv && surfaceID == "" {
		surfaceID = ev.DocumentID
	}

	if (hasEv && ev.Slot == uischema.SlotNativeSettings) || req.SlotID == SettingsSlotID || surfaceID == SettingsSlotID {
		return s.handleSettingsAction(ctx, targetHost, actionID, ev.Values)
	}

	sid := strings.TrimSpace(req.SessionID)
	if sid == "" {
		if parsed, ok := parseSessionSurface(surfaceID, ComposerAboveSlotID); ok {
			sid = parsed
		} else if parsed, ok := parseSessionSurface(surfaceID, EnvSectionSlotID); ok {
			sid = parsed
		}
	}

	switch actionID {
	case actionOfferAccept:
		return s.handleComposerOfferAction(sid, ev.Values, OfferAccept)
	case actionOfferDecline:
		return s.handleComposerOfferAction(sid, ev.Values, OfferDecline)
	case actionOfferNeverAsk:
		return s.handleComposerOfferAction(sid, ev.Values, OfferNeverAsk)
	case actionOfferDismiss:
		return s.handleComposerOfferAction(sid, ev.Values, OfferDismiss)
	case actionOpenOrigin:
		targetID := s.lookupSlotBinding(surfaceID, actionOpenOrigin)
		if targetID == "" && hasEv {
			targetID = readActionString(ev.Values, "sessionId")
		}
		return s.openSessionHostAction(ctx, targetHost, targetID, ev.GestureToken)
	default:
		if strings.HasPrefix(actionID, actionOpenPrefix) {
			targetID := s.lookupSlotBinding(surfaceID, actionID)
			if targetID == "" && hasEv {
				targetID = readActionString(ev.Values, "sessionId")
			}
			return s.openSessionHostAction(ctx, targetHost, targetID, ev.GestureToken)
		}
		return nil
	}
}

func (s *spawnService) handleSettingsAction(
	ctx context.Context,
	host *pluginsdk.Host,
	actionID string,
	values map[string]json.RawMessage,
) error {
	if actionID == actionClearDismiss {
		s.mu.Lock()
		had := s.dismissed.Clear()
		s.mu.Unlock()
		if had {
			if err := s.persistSettings(ctx, host); err != nil {
				return err
			}
		}
		if err := s.publishSettings(ctx, host); err != nil {
			return err
		}
		if host != nil && had {
			txt := textsForLocale(s.currentLocale(host))
			_ = host.HostAction(ctx, uischema.HostAction{
				Kind:    uischema.HostActionNotify,
				Payload: map[string]any{"message": txt.settingsClearedMsg},
			})
		}
		return nil
	}

	if nextOffers, ok := readActionBool(values, ctrlOffersEnabled); ok {
		return s.setOffersEnabled(ctx, host, nextOffers)
	}
	return s.publishSettings(ctx, host)
}

func (s *spawnService) handleComposerOfferAction(sid string, values map[string]json.RawMessage, action OfferAction) error {
	offer, ok := s.pendingOfferForSession(sid)
	if !ok {
		return pluginapi.NewError(pluginapi.CodeNotFound, "no pending offer for session")
	}
	dec := OfferDecision{Action: action}
	if action == OfferAccept {
		if wt, hasWT := readActionBool(values, ctrlOfferWorktree); hasWT {
			dec.UseWorktree = BoolPtr(wt)
		}
		dec.Model = readActionString(values, ctrlOfferModel)
		dec.ThinkingEffort = normalizeEffortValue(readActionString(values, ctrlOfferEffort))
	}
	if _, resolved := s.resolveOffer(offer.ID, dec); !resolved {
		return pluginapi.NewError(pluginapi.CodeNotFound, "pending offer already settled")
	}
	return nil
}

func (s *spawnService) refreshSessionSurfaces(ctx context.Context, host *pluginsdk.Host, sid string) {
	sid = strings.TrimSpace(sid)
	if sid == "" || host == nil {
		return
	}
	s.probeSessionWorktree(ctx, host, sid)
	_ = s.publishComposerAbove(ctx, host, sid)
	_ = s.publishEnvironmentSection(ctx, host, sid)
}

func (s *spawnService) probeSessionWorktree(ctx context.Context, host *pluginsdk.Host, sid string) {
	if host == nil || strings.TrimSpace(sid) == "" {
		return
	}
	resp, err := scopedRun(host, sid).Worktree().Status(ctx, pluginapi.WorktreeStatusRequest{
		SessionID: sid,
		Refresh:   false,
	})
	if err != nil {
		return
	}
	s.mu.Lock()
	s.publishedWorktre[sid] = resp
	s.mu.Unlock()
}

func (s *spawnService) publishSettings(ctx context.Context, host *pluginsdk.Host) error {
	targetHost := s.resolveHost(host)
	if targetHost == nil {
		return nil
	}
	s.mu.Lock()
	offers := s.offersEnabled
	dismissedCount := s.dismissed.Len()
	activeLinks := 0
	for _, link := range s.links {
		if link.ReportBack && link.Status != "archived" {
			activeLinks++
		}
	}
	locale := s.locale
	s.mu.Unlock()
	if locale == "" {
		locale = targetHost.Locale()
	}

	doc := buildSettingsDocument(locale, offers, dismissedCount, activeLinks)
	return s.publishDocument(ctx, targetHost, SettingsSlotID, SettingsSlotID, doc)
}

func (s *spawnService) publishComposerAbove(ctx context.Context, host *pluginsdk.Host, sid string) error {
	targetHost := s.resolveHost(host)
	sid = strings.TrimSpace(sid)
	if targetHost == nil || sid == "" {
		return nil
	}

	locale := s.currentLocale(targetHost)
	surfID := sessionScopedSurfaceID(sid, ComposerAboveSlotID)

	if offer, hasOffer := s.pendingOfferForSession(sid); hasOffer {
		doc := buildOfferComposerDocument(locale, offer)
		return s.publishDocument(ctx, targetHost, surfID, ComposerAboveSlotID, doc)
	}

	s.mu.Lock()
	selfLink, isSpawned := s.links[sid]
	wtStatus, hasWTStatus := s.publishedWorktre[sid]
	var children []SpawnLink
	for _, item := range s.links {
		if item.OriginSessionID == sid {
			children = append(children, item)
		}
	}
	s.mu.Unlock()

	slices.SortFunc(children, compareSpawnLinks)
	doc, bindings := buildLinkedComposerDocument(linkedComposerView{
		Locale:            locale,
		SelfLink:          selfLink,
		IsSpawned:         isSpawned,
		Children:          children,
		WorktreeStatus:    wtStatus,
		HasWorktreeStatus: hasWTStatus,
	})

	s.mu.Lock()
	if len(bindings) > 0 {
		s.slotBindings[surfID] = bindings
	} else {
		delete(s.slotBindings, surfID)
	}
	s.mu.Unlock()

	return s.publishDocument(ctx, targetHost, surfID, ComposerAboveSlotID, doc)
}

func (s *spawnService) publishEnvironmentSection(ctx context.Context, host *pluginsdk.Host, sid string) error {
	targetHost := s.resolveHost(host)
	sid = strings.TrimSpace(sid)
	if targetHost == nil || sid == "" {
		return nil
	}

	s.mu.Lock()
	var children []SpawnLink
	for _, item := range s.links {
		if item.OriginSessionID == sid {
			children = append(children, item)
		}
	}
	s.mu.Unlock()

	slices.SortFunc(children, compareSpawnLinks)
	locale := s.currentLocale(targetHost)
	surfID := sessionScopedSurfaceID(sid, EnvSectionSlotID)
	doc, bindings := buildEnvironmentSectionDocument(locale, children)

	s.mu.Lock()
	if len(bindings) > 0 {
		s.slotBindings[surfID] = bindings
	} else {
		delete(s.slotBindings, surfID)
	}
	s.mu.Unlock()

	return s.publishDocument(ctx, targetHost, surfID, EnvSectionSlotID, doc)
}

func (s *spawnService) clearSessionNativeSlots(ctx context.Context, host *pluginsdk.Host, sid string) error {
	targetHost := s.resolveHost(host)
	if targetHost == nil || strings.TrimSpace(sid) == "" {
		return nil
	}
	locale := s.currentLocale(targetHost)
	compDoc, _ := buildLinkedComposerDocument(linkedComposerView{Locale: locale})
	envDoc, _ := buildEnvironmentSectionDocument(locale, nil)

	_ = s.publishDocument(ctx, targetHost, sessionScopedSurfaceID(sid, ComposerAboveSlotID), ComposerAboveSlotID, compDoc)
	_ = s.publishDocument(ctx, targetHost, sessionScopedSurfaceID(sid, EnvSectionSlotID), EnvSectionSlotID, envDoc)
	return nil
}

func (s *spawnService) publishDocument(ctx context.Context, host *pluginsdk.Host, surfaceID, slotID string, doc uischema.Document) error {
	if host == nil {
		return nil
	}
	if err := doc.Validate(); err != nil {
		return err
	}
	rawDoc, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if len(rawDoc) > uischema.MaxDocumentBytes {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "ui document exceeds 64 KiB limit")
	}

	s.publishMu.Lock()
	defer s.publishMu.Unlock()

	s.mu.Lock()
	s.revs[surfaceID]++
	rev := s.revs[surfaceID]
	s.mu.Unlock()

	return host.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: surfaceID,
		SlotID:    slotID,
		Revision:  rev,
		Document:  rawDoc,
	})
}

func (s *spawnService) publishEvent(ctx context.Context, host *pluginsdk.Host, surfaceID, slotID, eventName string, payload json.RawMessage) error {
	if host == nil {
		return nil
	}
	s.publishMu.Lock()
	defer s.publishMu.Unlock()

	s.mu.Lock()
	s.revs[surfaceID]++
	rev := s.revs[surfaceID]
	s.mu.Unlock()

	return host.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: surfaceID,
		SlotID:    slotID,
		Revision:  rev,
		Event:     eventName,
		Payload:   payload,
	})
}

func (s *spawnService) lookupSlotBinding(surfaceID, actionID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.slotBindings[surfaceID]; m != nil {
		return strings.TrimSpace(m[actionID])
	}
	return ""
}
