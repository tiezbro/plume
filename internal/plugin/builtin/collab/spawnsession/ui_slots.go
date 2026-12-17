// ui_slots.go 处理原生轻槽位（environment_section / native_settings / general_settings）的 ui.action 交互、
// composer_above 实时 composer.updated 事件推送、worktree 状态探测及 ui.publish 发布。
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

	isSettingsAction := (hasEv && (ev.Slot == uischema.SlotNativeSettings || ev.Slot == uischema.SlotGeneralSettings)) ||
		req.SlotID == SettingsSlotID || surfaceID == SettingsSlotID ||
		req.SlotID == GeneralSettingsSlotID || surfaceID == GeneralSettingsSlotID
	if isSettingsAction {
		return s.handleSettingsAction(ctx, targetHost, actionID, ev.Values)
	}

	if strings.HasPrefix(actionID, actionOpenPrefix) {
		targetID := s.lookupSlotBinding(surfaceID, actionID)
		if targetID == "" && hasEv {
			targetID = readActionString(ev.Values, "sessionId")
		}
		return s.openSessionHostAction(ctx, targetHost, targetID, ev.GestureToken)
	}
	return nil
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
		if err := s.publishNativeSettings(ctx, host); err != nil {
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
	if err := s.publishNativeSettings(ctx, host); err != nil {
		return err
	}
	return s.publishGeneralSettings(ctx, host)
}

func (s *spawnService) publishNativeSettings(ctx context.Context, host *pluginsdk.Host) error {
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

func (s *spawnService) publishGeneralSettings(ctx context.Context, host *pluginsdk.Host) error {
	targetHost := s.resolveHost(host)
	if targetHost == nil {
		return nil
	}
	s.mu.Lock()
	offers := s.offersEnabled
	locale := s.locale
	s.mu.Unlock()
	if locale == "" {
		locale = targetHost.Locale()
	}

	doc := buildGeneralSettingsDocument(locale, offers)
	return s.publishDocument(ctx, targetHost, GeneralSettingsSlotID, GeneralSettingsSlotID, doc)
}

func (s *spawnService) publishComposerAbove(ctx context.Context, host *pluginsdk.Host, sid string) error {
	targetHost := s.resolveHost(host)
	sid = strings.TrimSpace(sid)
	if targetHost == nil || sid == "" {
		return nil
	}

	targets := s.mountedComposersForSession(sid)
	if len(targets) == 0 {
		return nil
	}

	var payload composerStatePayload
	if offer, hasOffer := s.pendingOfferForSession(sid); hasOffer {
		oc := s.buildOfferCardPayload(offer, true)
		payload.Offer = &oc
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
	if isSpawned {
		lc := selfLink
		payload.Link = &lc
	}
	if len(children) > 0 {
		payload.Children = children
	}
	if hasWTStatus && wtStatus.HasActiveWorktree {
		wc := wtStatus
		payload.Worktree = &wc
	}

	raw := json.RawMessage("{}")
	if payload.Offer != nil || payload.Link != nil || len(payload.Children) > 0 || payload.Worktree != nil {
		payload.SessionID = sid
		encoded, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		raw = encoded
	}

	var firstErr error
	for _, mc := range targets {
		if err := s.publishEvent(ctx, targetHost, mc.SurfaceID, mc.SlotID, mc.MountSeq, composerEventUpdated, raw); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (s *spawnService) mountedComposersForSession(sid string) []mountedComposerSurface {
	s.mu.Lock()
	var targets []mountedComposerSurface
	for _, mc := range s.mountedComposer {
		if mc.SessionID == sid {
			targets = append(targets, mc)
		}
	}
	s.mu.Unlock()
	slices.SortFunc(targets, func(a, b mountedComposerSurface) int {
		return strings.Compare(a.SurfaceID, b.SurfaceID)
	})
	return targets
}

func (s *spawnService) publishEnvironmentSection(ctx context.Context, host *pluginsdk.Host, sid string) error {
	targetHost := s.resolveHost(host)
	sid = strings.TrimSpace(sid)
	if targetHost == nil || sid == "" {
		return nil
	}

	children := s.collectEnvironmentChildren(ctx, targetHost, sid)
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

func (s *spawnService) clearSessionNativeSlots(ctx context.Context, host *pluginsdk.Host, sid string, composerTargets []mountedComposerSurface) error {
	targetHost := s.resolveHost(host)
	if targetHost == nil || strings.TrimSpace(sid) == "" {
		return nil
	}
	for _, mc := range composerTargets {
		_ = s.publishEvent(ctx, targetHost, mc.SurfaceID, mc.SlotID, mc.MountSeq, composerEventUpdated, json.RawMessage("{}"))
	}
	locale := s.currentLocale(targetHost)
	envDoc, _ := buildEnvironmentSectionDocument(locale, nil)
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

func (s *spawnService) publishEvent(ctx context.Context, host *pluginsdk.Host, surfaceID, slotID string, mountSeq uint64, eventName string, payload json.RawMessage) error {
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
		MountSeq:  mountSeq,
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
