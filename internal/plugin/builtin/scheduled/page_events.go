// page_events.go 管理已挂载定时任务独立页（UISlotPage）的 (surfaceID, mountSeq) 注册表、
// 卸载注销、任务真实变更判定，以及带单调正整数 Revision 的 scheduled.changed 重查通知推送。
package scheduled

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

const eventScheduledChanged = "scheduled.changed"

type mountedPageSurface struct {
	surfaceID string
	slotID    string
	mountSeq  uint64
}

func (s *scheduledService) handleUIUnmount(ctx context.Context, body pluginapi.UIUnmountBody, _ *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	s.unregisterMountedPage(body.SurfaceID, body.MountSeq)
	return nil
}

func (s *scheduledService) registerMountedPage(req pluginapi.UIMountRequest) {
	sid := strings.TrimSpace(req.SurfaceID)
	if sid == "" || req.MountSeq == 0 {
		return
	}
	slotID := firstNonEmpty(req.SlotID, RailPageID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur, ok := s.mountedPages[sid]; ok && cur.mountSeq > req.MountSeq {
		// 因为异步重挂可能导致旧序号晚于新序号到达，所以忽略落后的挂载请求。
		return
	}
	s.mountedPages[sid] = mountedPageSurface{
		surfaceID: sid,
		slotID:    slotID,
		mountSeq:  req.MountSeq,
	}
}

func (s *scheduledService) unregisterMountedPage(surfaceID string, mountSeq uint64) {
	sid := strings.TrimSpace(surfaceID)
	if sid == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.mountedPages[sid]
	if !ok {
		return
	}
	// 因为旧挂载卸载可能晚于新挂载提交，所以指定 mountSeq 时仅注销精确匹配的记录。
	if mountSeq > 0 && cur.mountSeq > 0 && cur.mountSeq != mountSeq {
		return
	}
	delete(s.mountedPages, sid)
}

func (s *scheduledService) notifyMountedPagesChanged(ctx context.Context, host *pluginsdk.Host, excludeSurfaceID string) {
	if host == nil {
		return
	}
	excludeID := strings.TrimSpace(excludeSurfaceID)
	s.pubMu.Lock()
	defer s.pubMu.Unlock()

	s.mu.Lock()
	if len(s.mountedPages) == 0 {
		s.mu.Unlock()
		return
	}
	focusID := strings.TrimSpace(s.focusTaskID)
	targets := make([]mountedPageSurface, 0, len(s.mountedPages))
	for _, item := range s.mountedPages {
		if item.surfaceID == "" || item.mountSeq == 0 {
			continue
		}
		if excludeID != "" && item.surfaceID == excludeID {
			continue
		}
		targets = append(targets, item)
	}
	s.mu.Unlock()

	payload := json.RawMessage(`{}`)
	if focusID != "" {
		if enc, err := json.Marshal(map[string]string{"focusTaskId": focusID}); err == nil {
			payload = enc
		}
	}

	for _, target := range targets {
		s.mu.Lock()
		cur, ok := s.mountedPages[target.surfaceID]
		if !ok || cur.mountSeq != target.mountSeq {
			s.mu.Unlock()
			continue
		}
		revKey := "event:" + target.surfaceID
		s.revs[revKey]++
		rev := s.revs[revKey]
		s.mu.Unlock()

		// 重查通知为非致命信号，单页面推送失败不中断其余已挂载页面的同步。
		_ = host.PublishUI(ctx, pluginapi.UIPublishBody{
			SurfaceID: target.surfaceID,
			SlotID:    target.slotID,
			MountSeq:  target.mountSeq,
			Revision:  rev,
			Event:     eventScheduledChanged,
			Payload:   payload,
		})
	}
}

func scheduledTasksBizEqual(a, b []pluginapi.ScheduledTask) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.ID != y.ID ||
			x.Name != y.Name ||
			x.Prompt != y.Prompt ||
			x.ProjectID != y.ProjectID ||
			x.CWD != y.CWD ||
			x.AgentID != y.AgentID ||
			x.Enabled != y.Enabled ||
			x.Kind != y.Kind ||
			x.DailyTime != y.DailyTime ||
			x.IntervalMinutes != y.IntervalMinutes ||
			x.LastRunAt != y.LastRunAt ||
			x.LastSessionID != y.LastSessionID ||
			x.LastStatus != y.LastStatus ||
			x.LastError != y.LastError ||
			x.UnseenFailure != y.UnseenFailure ||
			x.CreatedAt != y.CreatedAt ||
			x.UpdatedAt != y.UpdatedAt {
			return false
		}
	}
	return true
}
