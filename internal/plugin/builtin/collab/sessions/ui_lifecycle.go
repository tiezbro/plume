// ui_lifecycle.go 实现 plume.sessions 插件的 UI 表面挂载与卸载生命周期管理（OnUIMount/OnUIUnmount）：
// 校验本插件槽位与单调 MountSeq，卸载时注销卡片/设置表面并立即取消该表面绑定的在途回执查询。
package sessions

import (
	"context"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

type mountedSettingsSurface struct {
	SurfaceID string
	SlotID    string
	SessionID string
	MountSeq  uint64
	mountCtx  context.Context
	cancel    context.CancelFunc
}

func isValidSessionsSlot(kind pluginapi.UISlotKind, slotID string) (isSettings, isCard, ok bool) {
	sid := strings.TrimSpace(slotID)
	switch {
	case kind == pluginapi.UISlotNativeSettings || (kind == "" && sid == SettingsSlotID):
		if sid != "" && sid != SettingsSlotID {
			return false, false, false
		}
		return true, false, true
	case kind == pluginapi.UISlotToolCard || (kind == "" && sid == SendMessageCardSlotID):
		if sid != "" && sid != SendMessageCardSlotID {
			return false, false, false
		}
		return false, true, true
	default:
		return false, false, false
	}
}

func (s *sessionsService) handleUIMount(ctx context.Context, req pluginapi.UIMountRequest, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	targetHost := s.currentHost(host)
	isSettings, isCard, valid := isValidSessionsSlot(req.Kind, req.SlotID)
	if !valid {
		return pluginapi.NewError(pluginapi.CodeNotFound, "unknown sessions ui slot")
	}

	surfaceID := strings.TrimSpace(req.SurfaceID)
	if isSettings {
		surfCtx, accepted := s.trackSettingsMount(surfaceID, req)
		if !accepted {
			return nil
		}
		workCtx, stop := mergeCancelContext(ctx, surfCtx)
		defer stop()
		if err := s.refreshAndPublishSettings(workCtx, targetHost); err != nil {
			s.rollbackSettingsMount(surfaceID, req.MountSeq)
			return err
		}
		return nil
	}

	if isCard {
		cardCtx := parseMountCardContext(req.Context)
		if cardCtx.FromSession == "" {
			cardCtx.FromSession = strings.TrimSpace(req.SessionID)
		}
		if cached, ok := s.lookupSentLetter(cardCtx.LetterID); ok {
			cardCtx = mergeMountWithCache(cardCtx, cached)
		}
		slotID := firstNonEmpty(req.SlotID, SendMessageCardSlotID)
		state, accepted := s.trackCardMount(surfaceID, slotID, strings.TrimSpace(req.SessionID), req.MountSeq, cardCtx)
		if !accepted {
			return nil
		}
		return s.refreshAndPublishCard(ctx, targetHost, state)
	}
	return nil
}

func (s *sessionsService) trackSettingsMount(surfaceID string, req pluginapi.UIMountRequest) (context.Context, bool) {
	if surfaceID == "" {
		s.mu.Lock()
		s.settingsActive = true
		s.mu.Unlock()
		return nil, true
	}

	var prevCancel context.CancelFunc
	surfCtx, cancel := context.WithCancel(context.Background())

	s.mu.Lock()
	s.settingsActive = true
	if prev, exists := s.mountedSettings[surfaceID]; exists {
		if req.MountSeq > 0 && prev.MountSeq > 0 && req.MountSeq < prev.MountSeq {
			s.mu.Unlock()
			cancel()
			return nil, false
		}
		prevCancel = prev.cancel
	}
	s.mountedSettings[surfaceID] = mountedSettingsSurface{
		SurfaceID: surfaceID,
		SlotID:    firstNonEmpty(req.SlotID, SettingsSlotID),
		SessionID: strings.TrimSpace(req.SessionID),
		MountSeq:  req.MountSeq,
		mountCtx:  surfCtx,
		cancel:    cancel,
	}
	s.mu.Unlock()

	if prevCancel != nil {
		prevCancel()
	}
	return surfCtx, true
}

func (s *sessionsService) rollbackSettingsMount(surfaceID string, mountSeq uint64) {
	if surfaceID == "" {
		return
	}
	var cancel context.CancelFunc
	s.mu.Lock()
	if cur, exists := s.mountedSettings[surfaceID]; exists && cur.MountSeq == mountSeq {
		cancel = cur.cancel
		delete(s.mountedSettings, surfaceID)
	}
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *sessionsService) trackCardMount(
	surfaceID, slotID, sessionID string,
	mountSeq uint64,
	cardCtx mountCardContext,
) (mountedCardState, bool) {
	var prevCancel context.CancelFunc
	surfCtx, cancel := context.WithCancel(context.Background())

	state := mountedCardState{
		SurfaceID: surfaceID,
		SlotID:    slotID,
		SessionID: sessionID,
		MountSeq:  mountSeq,
		Ctx:       cardCtx,
		mountCtx:  surfCtx,
		cancel:    cancel,
	}

	s.mu.Lock()
	if prev, exists := s.mountedCards[surfaceID]; exists {
		// 落后于当前活跃序号的迟到挂载不得覆盖新挂载表面。
		if mountSeq > 0 && prev.MountSeq > 0 && mountSeq < prev.MountSeq {
			s.mu.Unlock()
			cancel()
			return mountedCardState{}, false
		}
		prevCancel = prev.cancel
	}
	s.mountedCards[surfaceID] = state
	s.mu.Unlock()

	if prevCancel != nil {
		prevCancel()
	}
	return state, true
}

func (s *sessionsService) handleUIUnmount(_ context.Context, body pluginapi.UIUnmountBody, _ *pluginsdk.Host) error {
	sid := strings.TrimSpace(body.SurfaceID)
	if sid == "" {
		return nil
	}

	var cancels []context.CancelFunc
	s.mu.Lock()
	if cur, ok := s.mountedCards[sid]; ok {
		if body.MountSeq == 0 || cur.MountSeq == 0 || body.MountSeq >= cur.MountSeq {
			delete(s.mountedCards, sid)
			s.unmountCount++
			if cur.cancel != nil {
				cancels = append(cancels, cur.cancel)
			}
		}
	}
	if cur, ok := s.mountedSettings[sid]; ok {
		if body.MountSeq == 0 || cur.MountSeq == 0 || body.MountSeq >= cur.MountSeq {
			delete(s.mountedSettings, sid)
			s.unmountCount++
			if len(s.mountedSettings) == 0 {
				s.settingsActive = false
			}
			if cur.cancel != nil {
				cancels = append(cancels, cur.cancel)
			}
		}
	}
	s.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
	return nil
}

func (s *sessionsService) isCardMountActiveLocked(surfaceID string, mountSeq uint64) bool {
	cur, ok := s.mountedCards[surfaceID]
	if !ok {
		return false
	}
	return mountSeq == 0 || cur.MountSeq == mountSeq
}

func (s *sessionsService) surfaceLifecycleSnapshot() (cards, settings int, unmounted uint64) {
	s.mu.Lock()
	cards = len(s.mountedCards)
	settings = len(s.mountedSettings)
	unmounted = s.unmountCount
	s.mu.Unlock()
	return cards, settings, unmounted
}

func mergeCancelContext(parent, surfaceCtx context.Context) (context.Context, func()) {
	if parent == nil {
		parent = context.Background()
	}
	if surfaceCtx == nil {
		return parent, func() {}
	}
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(surfaceCtx, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}
