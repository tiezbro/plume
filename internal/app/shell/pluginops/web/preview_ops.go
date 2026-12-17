// preview_ops.go 实现 capext.WebHost 交互网页预览侧（CapWebPreview）全部 8 项受控能力操作，
// 强制执行只读会话与计划模式的写操作阻断（A018）以及过期 MountSeq 拦截。
package web

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskweb "plume/internal/app/desktop/bridge/web"
	webpreview "plume/internal/plugin/builtin/web/preview"
	"plume/internal/plugin/runtime/capext"
)

// PreviewCreate 创建或更新交互网页预览快照，可选执行离屏预检并保存首帧海报媒体。
func (h *Host) PreviewCreate(
	ctx context.Context,
	lease capext.WebLease,
	req pluginapi.WebPreviewCreateRequest,
) (pluginapi.WebPreviewCreateResponse, error) {
	svc := h.EnsureService()
	if svc == nil {
		return pluginapi.WebPreviewCreateResponse{}, capext.ErrWebHostClosed
	}
	sid := h.activeSessionID(req.SessionID)
	snap, checkRes, err := svc.PreviewHost().CreateOrUpdate(ctx, ToDeskWebLease(lease), deskweb.PreviewCreateRequest{
		ID:        req.SnapshotID,
		SessionID: sid,
		Title:     req.Title,
		HTML:      req.HTML,
		Files:     req.Files,
		Path:      req.Path,
		Height:    req.Height,
		Check:     req.Check,
		State:     req.State,
		CWD:       h.ResolveSessionCWD(sid),
	})
	if err != nil {
		return pluginapi.WebPreviewCreateResponse{}, MapWebHostErr(err)
	}
	ro := h.IsSessionReadOnly(snap.SessionID)
	resp := pluginapi.WebPreviewCreateResponse{
		Artifact: toAPIPreviewArtifactWithHost(svc, snap, ro),
		OK:       true,
	}
	if checkRes != nil {
		resp.OK = checkRes.OK()
		resp.Exceptions = append([]string(nil), checkRes.Exceptions...)
		resp.ConsoleErrors = append([]string(nil), checkRes.ConsoleErrors...)
		resp.Width = checkRes.Width
		if len(checkRes.ScreenshotPNG) > 0 {
			svc.PreviewHost().StorePoster(snap.ID, checkRes.ScreenshotPNG)
			if ref, w, _, sErr := h.savePNGMedia(ctx, snap.SessionID, checkRes.ScreenshotPNG); sErr == nil && ref != "" {
				resp.ScreenshotRef = ref
				resp.Artifact.PosterMediaRef = ref
				if resp.Width == 0 {
					resp.Width = w
				}
			}
		}
	}
	return resp, nil
}

// PreviewGet 按快照 ID 读取脱敏后的预览产物视图与当前会话只读标记。
func (h *Host) PreviewGet(
	_ context.Context,
	_ capext.WebLease,
	req pluginapi.WebPreviewGetRequest,
) (pluginapi.PreviewArtifactView, error) {
	svc := h.EnsureService()
	if svc == nil {
		return pluginapi.PreviewArtifactView{}, capext.ErrWebHostClosed
	}
	snap, ok := svc.PreviewStore().Get(req.SnapshotID)
	if !ok {
		return pluginapi.PreviewArtifactView{}, capext.ErrWebNotFound
	}
	ro := h.IsSessionReadOnly(snap.SessionID)
	return toAPIPreviewArtifactWithHost(svc, snap, ro), nil
}

// PreviewList 分页列出目标会话下的交互网页预览产物并附带会话只读态。
func (h *Host) PreviewList(
	_ context.Context,
	_ capext.WebLease,
	req pluginapi.WebPreviewListRequest,
) (pluginapi.WebPreviewListResponse, error) {
	svc := h.EnsureService()
	if svc == nil {
		return pluginapi.WebPreviewListResponse{}, capext.ErrWebHostClosed
	}
	sid := h.activeSessionID(req.SessionID)
	ro := h.IsSessionReadOnly(sid)
	all := svc.PreviewStore().ListForSession(sid)
	total := len(all)
	offset := min(max(0, req.Offset), total)
	limit := req.Limit
	if limit <= 0 || limit > pluginapi.MaxViewListLimit {
		limit = pluginapi.MaxViewListLimit
	}
	end := min(offset+limit, total)
	items := make([]pluginapi.PreviewArtifactView, 0, end-offset)
	for _, snap := range all[offset:end] {
		items = append(items, toAPIPreviewArtifactWithHost(svc, snap, ro))
	}
	return pluginapi.WebPreviewListResponse{
		Items:    items,
		Total:    total,
		Offset:   offset,
		Limit:    limit,
		HasMore:  end < total,
		ReadOnly: ro,
	}, nil
}

// PreviewSetTweaks 保存或重置交互网页调参、持久化状态或向会话发送调参消息。
// 只读会话或计划模式下严格阻断全部写操作（A018），保证不产生部分写入或脏状态污染。
func (h *Host) PreviewSetTweaks(
	ctx context.Context,
	_ capext.WebLease,
	req pluginapi.WebPreviewSetTweaksRequest,
) (pluginapi.PreviewArtifactView, error) {
	svc := h.EnsureService()
	if svc == nil {
		return pluginapi.PreviewArtifactView{}, capext.ErrWebHostClosed
	}
	snap, ok := svc.PreviewStore().Get(req.SnapshotID)
	if !ok {
		return pluginapi.PreviewArtifactView{}, capext.ErrWebNotFound
	}
	hasMutation := req.Schema != nil ||
		req.Reset ||
		len(req.Values) > 0 ||
		len(bytes.TrimSpace(req.State)) > 0 ||
		strings.TrimSpace(req.SendText) != ""
	ro := h.IsSessionReadOnly(snap.SessionID)
	// 因为只读会话与计划模式禁止修改预览参数、状态或向会话发消息（A018），所以在任何落盘或内存写操作前统一拦截。
	if hasMutation && ro {
		return pluginapi.PreviewArtifactView{}, MapWebHostErr(deskweb.ErrSendReadOnly)
	}
	if req.Schema != nil {
		updated, err := svc.PreviewStore().UpdateTweak(req.SnapshotID, fromAPITweakSchema(*req.Schema))
		if err != nil {
			return pluginapi.PreviewArtifactView{}, MapWebHostErr(err)
		}
		snap = updated
		svc.PreviewHost().MergeTweakDefaults(req.SnapshotID, snap)
	}
	if req.Reset && snap.Tweak != nil {
		defaults := map[string]any{}
		for _, g := range snap.Tweak.Groups {
			for _, ctrl := range g.Controls {
				defaults[ctrl.Key] = ctrl.Value
			}
		}
		svc.PreviewHost().ResetTweaks(req.SnapshotID, defaults)
	}
	if len(req.Values) > 0 {
		var merged map[string]any
		for k, v := range req.Values {
			merged = svc.PreviewHost().UpdateTweakValue(req.SnapshotID, k, v)
		}
		svc.PreviewHost().ApplyTweaksToLiveWebView(req.SnapshotID, merged)
	}
	if len(bytes.TrimSpace(req.State)) > 0 {
		updated, err := svc.PreviewStore().UpdateState(req.SnapshotID, req.State, req.MarkDirty)
		if err != nil {
			return pluginapi.PreviewArtifactView{}, MapWebHostErr(err)
		}
		snap = updated
	}
	if sendText := strings.TrimSpace(req.SendText); sendText != "" {
		if err := h.sendWebPreviewMessage(ctx, snap.SessionID, sendText); err != nil {
			return pluginapi.PreviewArtifactView{}, MapWebHostErr(err)
		}
		svc.PreviewHost().ClearTweakDirty(req.SnapshotID)
	}
	return toAPIPreviewArtifactWithHost(svc, snap, h.IsSessionReadOnly(snap.SessionID)), nil
}

// PreviewCapture 截取交互网页海报或整页 PNG 存入插件媒体库，整页截图时同步写入系统剪贴板。
func (h *Host) PreviewCapture(
	ctx context.Context,
	lease capext.WebLease,
	req pluginapi.WebPreviewCaptureRequest,
) (pluginapi.WebPreviewCaptureResponse, error) {
	svc := h.EnsureService()
	if svc == nil {
		return pluginapi.WebPreviewCaptureResponse{}, capext.ErrWebHostClosed
	}
	snap, ok := svc.PreviewStore().Get(req.SnapshotID)
	if !ok {
		return pluginapi.WebPreviewCaptureResponse{}, capext.ErrWebNotFound
	}
	var pngBytes []byte
	var err error
	if !req.FullPage {
		pngBytes = svc.PreviewHost().PosterPNG(req.SnapshotID)
	}
	if len(pngBytes) == 0 {
		pngBytes, err = svc.PreviewHost().CaptureFullPagePNG(ctx, ToDeskWebLease(lease), req.SnapshotID)
		if err != nil {
			return pluginapi.WebPreviewCaptureResponse{}, MapWebHostErr(err)
		}
	}
	ref, w, ht, err := h.savePNGMedia(ctx, snap.SessionID, pngBytes)
	if err != nil {
		return pluginapi.WebPreviewCaptureResponse{}, err
	}
	if req.FullPage {
		if err := h.writeWebClipboardImage(pngBytes); err != nil {
			return pluginapi.WebPreviewCaptureResponse{}, err
		}
	}
	return pluginapi.WebPreviewCaptureResponse{
		SnapshotID: req.SnapshotID,
		MediaRef:   ref,
		MIME:       "image/png",
		Width:      w,
		Height:     ht,
		Bytes:      int64(len(pngBytes)),
	}, nil
}

// PreviewDrainDirty 原子取出指定会话待注入下一轮模型上下文的预览状态变更。
func (h *Host) PreviewDrainDirty(
	_ context.Context,
	_ capext.WebLease,
	req pluginapi.WebPreviewDrainDirtyRequest,
) (pluginapi.WebPreviewDrainDirtyResponse, error) {
	svc := h.EnsureService()
	if svc == nil {
		return pluginapi.WebPreviewDrainDirtyResponse{}, capext.ErrWebHostClosed
	}
	sid := h.activeSessionID(req.SessionID)
	raw := svc.PreviewStore().DrainDirtyStates(sid)
	out := make([]pluginapi.PreviewStateChangeView, 0, len(raw))
	for _, ch := range raw {
		out = append(out, pluginapi.PreviewStateChangeView{
			SnapshotID: ch.SnapshotID,
			Title:      ch.Title,
			State:      ch.State,
			Version:    ch.Version,
		})
	}
	return pluginapi.WebPreviewDrainDirtyResponse{SessionID: sid, Changes: out}, nil
}

// PreviewControl 执行预览视图激活、移入/切回面板、重载与关闭控制操作。
// 过期 MountSeq 一律拒绝；写类销毁动作（close）在只读或计划模式下严格阻断（A018）。
func (h *Host) PreviewControl(
	ctx context.Context,
	lease capext.WebLease,
	req pluginapi.WebPreviewControlRequest,
) (pluginapi.PreviewArtifactView, error) {
	svc := h.EnsureService()
	if svc == nil {
		return pluginapi.PreviewArtifactView{}, capext.ErrWebHostClosed
	}
	snap, ok := svc.PreviewStore().Get(req.SnapshotID)
	if !ok {
		return pluginapi.PreviewArtifactView{}, capext.ErrWebNotFound
	}
	dl := ToDeskWebLease(lease)
	surfID := strings.TrimSpace(req.SurfaceID)
	if cur := svc.CurrentSurfaceMountSeq(dl, surfID); cur > 0 && req.MountSeq > 0 && req.MountSeq < cur {
		return pluginapi.PreviewArtifactView{}, fmt.Errorf(
			"%w: stale mountSeq %d < %d",
			capext.ErrWebInvalidArgument,
			req.MountSeq,
			cur,
		)
	}
	ro := h.IsSessionReadOnly(snap.SessionID)
	if isPreviewControlWriteOp(req.Op) && ro {
		return pluginapi.PreviewArtifactView{}, MapWebHostErr(deskweb.ErrSendReadOnly)
	}
	switch req.Op {
	case "activate":
		if _, err := svc.PreviewHost().ActivateInChat(ctx, dl, snap.SessionID, surfID, snap.ID); err != nil {
			return pluginapi.PreviewArtifactView{}, MapWebHostErr(err)
		}
	case "deactivate":
		svc.PreviewHost().DeactivateChatToPoster(snap.ID, false)
	case "move_to_panel":
		panelSurfID := h.PanelSurfaceID(dl.PluginID, webpreview.PanelSlotID)
		if _, err := svc.PreviewHost().MoveToPanel(ctx, dl, snap.SessionID, panelSurfID, snap.ID); err != nil {
			return pluginapi.PreviewArtifactView{}, MapWebHostErr(err)
		}
	case "return_from_panel":
		svc.PreviewHost().ReturnFromPanel(snap.ID)
	case "reload":
		if live := svc.PreviewHost().LiveHandle(snap.ID); live != nil && !live.IsDestroyed() {
			if err := live.LoadURL(deskweb.SnapshotURL(snap.ID)); err != nil {
				return pluginapi.PreviewArtifactView{}, MapWebHostErr(err)
			}
		} else if _, err := svc.PreviewHost().ActivateInChat(ctx, dl, snap.SessionID, surfID, snap.ID); err != nil {
			return pluginapi.PreviewArtifactView{}, MapWebHostErr(err)
		}
	case "close":
		svc.PreviewHost().DisposeSnapshots(snap.ID)
	}
	return toAPIPreviewArtifactWithHost(svc, snap, ro), nil
}

func isPreviewControlWriteOp(op string) bool {
	return strings.TrimSpace(op) == "close"
}

// PreviewDeleteSession 级联释放并删除指定会话下的全部交互网页预览快照。
func (h *Host) PreviewDeleteSession(
	_ context.Context,
	_ capext.WebLease,
	req pluginapi.WebPreviewDeleteSessionRequest,
) error {
	svc := h.EnsureService()
	if svc == nil {
		return capext.ErrWebHostClosed
	}
	snaps := svc.PreviewStore().ListForSession(req.SessionID)
	ids := make([]string, 0, len(snaps))
	for _, sn := range snaps {
		ids = append(ids, sn.ID)
	}
	svc.PreviewHost().DisposeSnapshots(ids...)
	return MapWebHostErr(svc.PreviewStore().DeleteSession(req.SessionID))
}
