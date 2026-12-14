// ui_lifecycle.go 实现 plume.review 插件的 UI 表面挂载/卸载追踪（OnUIMount/OnUIUnmount）：
// 校验本插件槽位与单调 MountSeq，卸载时立即注销表面并取消绑定该挂载的在途工作。
package review

import (
	"context"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

type mountedSurface struct {
	SurfaceID string
	SlotID    string
	Kind      pluginapi.UISlotKind
	SessionID string
	MountSeq  uint64
	Ctx       context.Context
	Cancel    context.CancelFunc
}

func isValidReviewSlot(kind pluginapi.UISlotKind, slotID string) bool {
	sid := strings.TrimSpace(slotID)
	switch kind {
	case pluginapi.UISlotNativeSettings:
		return sid == "" || sid == settingsDocID
	case pluginapi.UISlotToolCard:
		return sid == "" || sid == toolCardSlotID
	case pluginapi.UISlotStartPaneItem:
		return sid == "" || sid == startPaneSlotID || strings.HasPrefix(sid, startPaneSlotID+"-")
	default:
		return false
	}
}

func (s *reviewService) trackSurfaceMount(req pluginapi.UIMountRequest) (surfCtx context.Context, accepted bool) {
	sid := strings.TrimSpace(req.SurfaceID)
	if sid == "" {
		return nil, true
	}

	var prevCancel context.CancelFunc
	s.mountMu.Lock()
	if prev, exists := s.mountedSurfaces[sid]; exists {
		// 落后于当前活跃 MountSeq 的迟到挂载必须丢弃，避免覆盖新挂载实例。
		if req.MountSeq > 0 && prev.MountSeq > 0 && req.MountSeq < prev.MountSeq {
			s.mountMu.Unlock()
			return nil, false
		}
		prevCancel = prev.Cancel
	}
	surfCtx, cancel := context.WithCancel(context.Background())
	s.mountedSurfaces[sid] = mountedSurface{
		SurfaceID: sid,
		SlotID:    strings.TrimSpace(req.SlotID),
		Kind:      req.Kind,
		SessionID: strings.TrimSpace(req.SessionID),
		MountSeq:  req.MountSeq,
		Ctx:       surfCtx,
		Cancel:    cancel,
	}
	s.mountMu.Unlock()

	if prevCancel != nil {
		prevCancel()
	}
	return surfCtx, true
}

func (s *reviewService) rollbackSurfaceMount(surfaceID string, mountSeq uint64) {
	sid := strings.TrimSpace(surfaceID)
	if sid == "" {
		return
	}
	var cancel context.CancelFunc
	s.mountMu.Lock()
	if cur, exists := s.mountedSurfaces[sid]; exists && cur.MountSeq == mountSeq {
		cancel = cur.Cancel
		delete(s.mountedSurfaces, sid)
	}
	s.mountMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *reviewService) isSurfaceActive(surfaceID string, mountSeq uint64) bool {
	sid := strings.TrimSpace(surfaceID)
	if sid == "" {
		return true
	}
	s.mountMu.Lock()
	cur, ok := s.mountedSurfaces[sid]
	s.mountMu.Unlock()
	if !ok {
		return false
	}
	return mountSeq == 0 || cur.MountSeq == mountSeq
}

func (s *reviewService) handleUIMount(ctx context.Context, req pluginapi.UIMountRequest, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	if !isValidReviewSlot(req.Kind, req.SlotID) {
		return pluginapi.NewError(pluginapi.CodeNotFound, "unknown review ui slot")
	}

	surfCtx, accepted := s.trackSurfaceMount(req)
	if !accepted {
		return nil
	}

	s.opMu.Lock()
	if s.host == nil && host != nil {
		s.host = host
	}
	targetHost := host
	if targetHost == nil {
		targetHost = s.host
	}
	s.opMu.Unlock()

	if req.Kind != pluginapi.UISlotNativeSettings {
		return nil
	}

	pubCtx, stop := mergeCancelContext(ctx, surfCtx)
	defer stop()

	if !s.isSurfaceActive(req.SurfaceID, req.MountSeq) {
		return nil
	}
	s.opMu.Lock()
	err := s.publishSettingsLocked(pubCtx, targetHost)
	s.opMu.Unlock()
	if err != nil {
		s.rollbackSurfaceMount(req.SurfaceID, req.MountSeq)
		return err
	}
	return nil
}

func (s *reviewService) handleUIUnmount(_ context.Context, body pluginapi.UIUnmountBody, _ *pluginsdk.Host) error {
	sid := strings.TrimSpace(body.SurfaceID)
	if sid == "" {
		return nil
	}

	var cancel context.CancelFunc
	s.mountMu.Lock()
	cur, ok := s.mountedSurfaces[sid]
	if !ok {
		s.mountMu.Unlock()
		return nil
	}
	// 旧挂载的延迟卸载不得清除序号更高的新挂载表面。
	if body.MountSeq > 0 && cur.MountSeq > 0 && body.MountSeq < cur.MountSeq {
		s.mountMu.Unlock()
		return nil
	}
	cancel = cur.Cancel
	delete(s.mountedSurfaces, sid)
	s.unmountCount++
	s.mountMu.Unlock()

	if cancel != nil {
		cancel()
	}
	return nil
}

func (s *reviewService) surfaceLifecycleSnapshot() (mounted int, unmounted uint64) {
	s.mountMu.Lock()
	mounted = len(s.mountedSurfaces)
	unmounted = s.unmountCount
	s.mountMu.Unlock()
	return mounted, unmounted
}

func (s *reviewService) mountedSurfaceCtx(surfaceID string) context.Context {
	s.mountMu.Lock()
	cur := s.mountedSurfaces[strings.TrimSpace(surfaceID)]
	s.mountMu.Unlock()
	return cur.Ctx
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
