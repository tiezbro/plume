// ui_lifecycle.go 实现 plume.image 的 OnUIMount / OnUIUnmount 表面生命周期追踪与在途只读请求取消。
package image

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

type mountedImageSurface struct {
	surfaceID string
	slotID    string
	kind      pluginapi.UISlotKind
	sessionID string
	mountSeq  uint64
	ctx       context.Context
	cancel    context.CancelFunc
}

func validateImageMountSlot(kind pluginapi.UISlotKind, rawSlotID string) (pluginapi.UISlotKind, string, error) {
	slotID := strings.TrimSpace(rawSlotID)
	switch {
	case kind == pluginapi.UISlotPage || (kind == "" && slotID == gallerySlotID):
		if slotID != "" && slotID != gallerySlotID {
			return "", "", pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("unknown ui slot %q", slotID))
		}
		return pluginapi.UISlotPage, gallerySlotID, nil
	case kind == pluginapi.UISlotToolCard || (kind == "" && slotID == toolCardSlotID):
		if slotID != "" && slotID != toolCardSlotID {
			return "", "", pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("unknown ui slot %q", slotID))
		}
		return pluginapi.UISlotToolCard, toolCardSlotID, nil
	case kind == pluginapi.UISlotStartPaneItem || (kind == "" && slotID == startPaneSlotID):
		if slotID != "" && slotID != startPaneSlotID {
			return "", "", pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("unknown ui slot %q", slotID))
		}
		return pluginapi.UISlotStartPaneItem, startPaneSlotID, nil
	default:
		return "", "", pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("unsupported ui slot kind %q", kind))
	}
}

// handleUIMount 校验画廊/生图卡片槽位并按 (surfaceID, mountSeq) 追踪活跃挂载。
// 落后于当前挂载或已卸载水位的迟到挂载会被幂等忽略；同表面重挂会在锁外取消旧挂载的在途上下文。
func (s *imageService) handleUIMount(ctx context.Context, req pluginapi.UIMountRequest, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	surfaceID := strings.TrimSpace(req.SurfaceID)
	if surfaceID == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "surfaceId is required")
	}
	normKind, normSlotID, err := validateImageMountSlot(req.Kind, req.SlotID)
	if err != nil {
		return err
	}

	var prevCancel context.CancelFunc
	s.lifecycleMu.Lock()
	if s.surfaces == nil {
		s.surfaces = make(map[string]*mountedImageSurface)
	}
	if s.unmountedSeq == nil {
		s.unmountedSeq = make(map[string]uint64)
	}
	if req.MountSeq > 0 {
		if cur := s.surfaces[surfaceID]; cur != nil && req.MountSeq < cur.mountSeq {
			s.lifecycleMu.Unlock()
			return nil
		}
		if last := s.unmountedSeq[surfaceID]; req.MountSeq <= last {
			s.lifecycleMu.Unlock()
			return nil
		}
	}
	if prev := s.surfaces[surfaceID]; prev != nil {
		prevCancel = prev.cancel
	}
	surfCtx, surfCancel := context.WithCancel(context.Background())
	s.surfaces[surfaceID] = &mountedImageSurface{
		surfaceID: surfaceID,
		slotID:    normSlotID,
		kind:      normKind,
		sessionID: strings.TrimSpace(req.SessionID),
		mountSeq:  req.MountSeq,
		ctx:       surfCtx,
		cancel:    surfCancel,
	}
	s.mountCount++
	s.lifecycleMu.Unlock()

	if host != nil {
		s.opMu.Lock()
		if s.host == nil {
			s.host = host
		}
		s.opMu.Unlock()
	}
	// 因为取消旧挂载上下文可能触发回调，所以统一在释放 lifecycleMu 后执行。
	if prevCancel != nil {
		prevCancel()
	}
	return nil
}

// handleUIUnmount 按 (surfaceID, mountSeq) 精确注销表面追踪并立即取消该挂载关联的在途只读请求。
// 序号落后于当前活跃挂载的过期卸载通知会被忽略，防止旧卸载误杀新重挂实例。
func (s *imageService) handleUIUnmount(_ context.Context, body pluginapi.UIUnmountBody, _ *pluginsdk.Host) error {
	surfaceID := strings.TrimSpace(body.SurfaceID)
	if surfaceID == "" {
		return nil
	}

	var cancel context.CancelFunc
	s.lifecycleMu.Lock()
	if s.unmountedSeq == nil {
		s.unmountedSeq = make(map[string]uint64)
	}
	cur := s.surfaces[surfaceID]
	if body.MountSeq > 0 {
		if body.MountSeq > s.unmountedSeq[surfaceID] {
			s.unmountedSeq[surfaceID] = body.MountSeq
		}
		if cur == nil || (cur.mountSeq > 0 && body.MountSeq < cur.mountSeq) {
			s.lifecycleMu.Unlock()
			return nil
		}
	} else {
		if cur == nil {
			s.lifecycleMu.Unlock()
			return nil
		}
		if cur.mountSeq > s.unmountedSeq[surfaceID] {
			s.unmountedSeq[surfaceID] = cur.mountSeq
		}
	}
	delete(s.surfaces, surfaceID)
	cancel = cur.cancel
	s.unmountCount++
	s.lifecycleMu.Unlock()

	if cancel != nil {
		cancel()
	}
	return nil
}

// bindSurfaceContext 将只读 UI RPC 绑定到活跃表面的生命周期上下文；未挂载直调兼容沿用原 ctx。
func (s *imageService) bindSurfaceContext(ctx context.Context, surfaceID string) (context.Context, func()) {
	sid := strings.TrimSpace(surfaceID)
	if sid == "" {
		return ctx, func() {}
	}
	s.lifecycleMu.Lock()
	var surfCtx context.Context
	if cur := s.surfaces[sid]; cur != nil {
		surfCtx = cur.ctx
	}
	s.lifecycleMu.Unlock()
	if surfCtx == nil {
		return ctx, func() {}
	}
	merged, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(surfCtx, cancel)
	return merged, func() {
		stop()
		cancel()
	}
}

func (s *imageService) surfaceSnapshot(surfaceID string) (mountedImageSurface, bool) {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	cur := s.surfaces[strings.TrimSpace(surfaceID)]
	if cur == nil {
		return mountedImageSurface{}, false
	}
	return *cur, true
}

func (s *imageService) lifecycleCounts() (mounted, mounts, unmounts int) {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	return len(s.surfaces), s.mountCount, s.unmountCount
}

// publishSurfaceEvent 向当前已挂载且槽位类型匹配的画廊/生图卡片表面定向推送原生视图事件。
// 未挂载任何目标表面时不发送空广播；每个表面按独立单调递增 Revision 携带 MountSeq，避免竞态与乱序。
func (s *imageService) publishSurfaceEvent(
	ctx context.Context,
	host *pluginsdk.Host,
	event string,
	payload any,
	kinds ...pluginapi.UISlotKind,
) {
	topic := strings.TrimSpace(event)
	if topic == "" {
		return
	}
	targetHost := s.resolveHost(host)
	if targetHost == nil {
		return
	}

	s.lifecycleMu.Lock()
	var targets []mountedImageSurface
	for _, surf := range s.surfaces {
		if surf == nil {
			continue
		}
		if len(kinds) > 0 && !slices.Contains(kinds, surf.kind) {
			continue
		}
		targets = append(targets, *surf)
	}
	s.lifecycleMu.Unlock()
	if len(targets) == 0 {
		return
	}
	slices.SortFunc(targets, func(a, b mountedImageSurface) int {
		return strings.Compare(a.surfaceID, b.surfaceID)
	})

	var raw json.RawMessage
	switch v := payload.(type) {
	case nil:
		raw = json.RawMessage(`{}`)
	case json.RawMessage:
		trimmed := bytes.TrimSpace(v)
		if len(trimmed) == 0 {
			raw = json.RawMessage(`{}`)
		} else {
			raw = append(json.RawMessage(nil), trimmed...)
		}
	default:
		encoded, err := json.Marshal(v)
		if err != nil {
			return
		}
		raw = encoded
	}

	s.opMu.Lock()
	defer s.opMu.Unlock()
	if s.host == nil && host != nil {
		s.host = host
	}
	for _, surf := range targets {
		s.revs[surf.surfaceID]++
		// 尽力通知各已挂载表面，单个表面传输失败不阻断其余表面更新。
		_ = targetHost.PublishUI(ctx, pluginapi.UIPublishBody{
			SurfaceID: surf.surfaceID,
			SlotID:    surf.slotID,
			MountSeq:  surf.mountSeq,
			Revision:  s.revs[surf.surfaceID],
			Event:     topic,
			Payload:   raw,
		})
	}
}
