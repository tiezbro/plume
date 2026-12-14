// rpc.go 实现 web_surface.* 强类型 ui.rpc 分发、state/sync_mount/tweaks 处理器、
// MountSeq 过期围栏及调参状态合并辅助逻辑。
package preview

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

const (
	eventSurfaceUpdated = "web_surface.updated"
	eventSurfaceTweaks  = "web_surface.tweaks_updated"
	eventSurfaceCapture = "web_surface.captured"

	actionActivate        = "activate"
	actionDeactivate      = "deactivate"
	actionMoveToPanel     = "move_to_panel"
	actionReturnFromPanel = "return_from_panel"
	actionToggleTweaks    = "toggle_tweaks"
	actionCaptureCopy     = "capture_copy"
	actionReload          = "reload"
	actionClose           = "close"

	rpcMethodSlotInvoke = "slot.invoke"
)

type rpcMetaKey struct{}

type rpcMeta struct {
	SurfaceID string
	SessionID string
}

func withRPCMeta(ctx context.Context, req pluginapi.UIRPCRequest) context.Context {
	return context.WithValue(ctx, rpcMetaKey{}, rpcMeta{
		SurfaceID: strings.TrimSpace(req.SurfaceID),
		SessionID: strings.TrimSpace(req.SessionID),
	})
}

func rpcMetaFromCtx(ctx context.Context) rpcMeta {
	if ctx == nil {
		return rpcMeta{}
	}
	if m, ok := ctx.Value(rpcMetaKey{}).(rpcMeta); ok {
		return m
	}
	return rpcMeta{}
}

func (p *previewPlugin) handleUIRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	if err := p.waitReady(ctx); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	targetHost := p.resolveHost(host)
	rpcCtx := withRPCMeta(ctx, req)

	if resp, handled, err := pluginsdk.DispatchWebSurfaceRPC(rpcCtx, req, targetHost, p.webSurfaceHandlers()); handled {
		return resp, err
	}

	switch strings.TrimSpace(req.Method) {
	case rpcMethodSlotInvoke, actionOpenSnapshot:
		return p.rpcSlotInvoke(ctx, req, targetHost)
	default:
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "unknown ui rpc method")
	}
}

func (p *previewPlugin) webSurfaceHandlers() pluginsdk.WebSurfaceRPCHandlers {
	return pluginsdk.WebSurfaceRPCHandlers{
		State:     p.rpcState,
		SyncMount: p.rpcSyncMount,
		Tweaks:    p.rpcTweaks,
		Action:    p.rpcAction,
	}
}

func (p *previewPlugin) rpcState(
	ctx context.Context,
	req pluginapi.WebSurfaceStateRequest,
	host *pluginsdk.Host,
) (pluginapi.WebSurfaceStateResponse, error) {
	meta := rpcMetaFromCtx(ctx)
	sid := meta.SessionID
	surfID := meta.SurfaceID

	if _, err := p.verifyMountSeq(surfID, req.MountSeq); err != nil {
		return pluginapi.WebSurfaceStateResponse{}, err
	}

	p.mu.Lock()
	surf := p.surfaces[surfID]
	if sid == "" {
		sid = surf.SessionID
	}
	panelSnap := p.panelActive[sid]
	p.mu.Unlock()

	limit := req.Limit
	if limit <= 0 {
		limit = defaultListLimit
	}
	if limit > pluginapi.MaxViewListLimit {
		limit = pluginapi.MaxViewListLimit
	}

	cli := host.WebPreview().WithSession(sid)
	artifacts := make([]pluginapi.PreviewArtifactView, 0)
	readOnly := false

	if sid != "" || req.ResourceID == "" {
		listResp, err := cli.List(ctx, pluginapi.WebPreviewListRequest{
			SessionID: sid,
			Offset:    req.Offset,
			Limit:     limit,
		})
		if err != nil {
			return pluginapi.WebSurfaceStateResponse{}, err
		}
		readOnly = listResp.ReadOnly
		artifacts = append(artifacts, listResp.Items...)
	}

	reqRes := strings.TrimSpace(req.ResourceID)
	if reqRes != "" && pluginapi.IsValidWebPreviewSnapshotID(reqRes) && !containsArtifact(artifacts, reqRes) {
		art, err := cli.Get(ctx, pluginapi.WebPreviewGetRequest{SnapshotID: reqRes})
		if err != nil {
			if len(artifacts) == 0 {
				return pluginapi.WebSurfaceStateResponse{}, err
			}
		} else {
			if art.ReadOnly {
				readOnly = true
			}
			artifacts = append(artifacts, art)
		}
	}

	for _, art := range artifacts {
		p.rememberArtifact(sid, art)
	}

	activeID := selectActiveArtifactID(reqRes, surf.ResourceID, panelSnap, artifacts)

	var (
		tweakOpen       bool
		tweakDirty      bool
		shouldSyncTitle bool
		panelTitle      string
	)
	p.mu.Lock()
	curSeq := p.surfaces[surfID].MountSeq
	if curSeq == 0 {
		curSeq = req.MountSeq
	}
	isPanelSurf := p.surfaces[surfID].IsPanel || surfID == PanelSlotID
	tweakOpen = p.tweakOpen[activeID]
	tweakDirty = p.tweakDirty[activeID]
	for i := range artifacts {
		snapID := artifacts[i].SnapshotID
		if panelSnap != "" && snapID == panelSnap {
			artifacts[i].InPanel = true
		} else if artifacts[i].InPanel && sid != "" {
			p.panelActive[sid] = snapID
		}
		if p.tweakDirty[snapID] {
			artifacts[i].TweakDirty = true
		}
		if readOnly {
			artifacts[i].ReadOnly = true
		} else if artifacts[i].ReadOnly {
			readOnly = true
		}
		if vals := p.tweakValues[snapID]; len(vals) > 0 && artifacts[i].Tweak != nil {
			artifacts[i].Tweak = overlayTweakSchemaValues(artifacts[i].Tweak, vals)
		}
		if snapID == activeID {
			if artifacts[i].TweakDirty {
				tweakDirty = true
			}
			if isPanelSurf {
				shouldSyncTitle = true
				panelTitle = firstNonEmpty(artifacts[i].Title, artifacts[i].SnapshotID)
			}
		}
	}
	if isPanelSurf && activeID == "" {
		shouldSyncTitle = true
		panelTitle = ""
	}
	p.mu.Unlock()

	if shouldSyncTitle {
		p.syncPanelTitle(ctx, host, panelTitle)
	}

	return pluginapi.WebSurfaceStateResponse{
		Mode:       "preview",
		MountSeq:   curSeq,
		ActiveID:   activeID,
		Artifacts:  artifacts,
		Tabs:       []pluginapi.BrowserTabView{},
		Approvals:  []pluginapi.WebSurfaceApprovalView{},
		TweakOpen:  tweakOpen,
		TweakDirty: tweakDirty,
		ReadOnly:   readOnly,
	}, nil
}

func (p *previewPlugin) rpcSyncMount(
	ctx context.Context,
	req pluginapi.WebSurfaceSyncMountRequest,
	_ *pluginsdk.Host,
) (pluginapi.WebSurfaceSyncMountResponse, error) {
	meta := rpcMetaFromCtx(ctx)
	surfID := meta.SurfaceID
	if surfID == "" {
		if req.IsPanel {
			surfID = PanelSlotID
		} else {
			surfID = CardSlotID
		}
	}

	p.mu.Lock()
	prev := p.surfaces[surfID]
	// 严禁旧 MountSeq 覆盖或回退当前已登记的移窗代际。
	if prev.MountSeq > 0 && req.MountSeq > 0 && req.MountSeq < prev.MountSeq {
		p.mu.Unlock()
		return pluginapi.WebSurfaceSyncMountResponse{}, pluginapi.NewError(
			pluginapi.CodeInvalidArgument,
			fmt.Sprintf("stale mountSeq %d (current %d)", req.MountSeq, prev.MountSeq),
		)
	}

	nextSeq := req.MountSeq
	if nextSeq == 0 {
		if prev.MountSeq > 0 {
			nextSeq = prev.MountSeq
		} else {
			nextSeq = 1
		}
	}

	reloadNeeded := prev.MountSeq > 0 && (nextSeq > prev.MountSeq ||
		prev.Popout != req.Popout ||
		prev.IsPanel != req.IsPanel ||
		(req.WindowID != "" && prev.WindowID != "" && prev.WindowID != req.WindowID))

	slotID := prev.SlotID
	if slotID == "" {
		if req.IsPanel {
			slotID = PanelSlotID
		} else {
			slotID = CardSlotID
		}
	}
	sid := firstNonEmpty(meta.SessionID, prev.SessionID)
	resID := firstNonEmpty(req.ResourceID, prev.ResourceID)

	p.surfaces[surfID] = surfaceMount{
		SurfaceID:  surfID,
		SlotID:     slotID,
		SessionID:  sid,
		ResourceID: resID,
		MountSeq:   nextSeq,
		WindowID:   firstNonEmpty(req.WindowID, prev.WindowID),
		Popout:     req.Popout,
		IsPanel:    req.IsPanel,
		Visible:    req.Visible,
		Focused:    req.Focused,
		Width:      req.Width,
		Height:     req.Height,
	}
	if req.IsPanel && sid != "" && resID != "" {
		p.panelActive[sid] = resID
	}
	if sid != "" && resID != "" {
		p.snapSessions[resID] = sid
	}
	p.mu.Unlock()

	return pluginapi.WebSurfaceSyncMountResponse{
		OK:           true,
		MountSeq:     nextSeq,
		ResourceID:   resID,
		ReloadNeeded: reloadNeeded,
	}, nil
}

func (p *previewPlugin) verifyMountSeq(surfaceID string, mountSeq uint64) (uint64, error) {
	p.mu.Lock()
	curSeq := p.surfaces[surfaceID].MountSeq
	p.mu.Unlock()

	if curSeq == 0 {
		return mountSeq, nil
	}
	// 收到旧于当前登记的 MountSeq（或已移窗 curSeq > 1 后缺失 MountSeq）直接拒绝，阻断移窗前迟到写请求。
	if (mountSeq > 0 && mountSeq < curSeq) || (curSeq > 1 && mountSeq == 0) {
		return 0, pluginapi.NewError(
			pluginapi.CodeInvalidArgument,
			fmt.Sprintf("stale mountSeq %d (current %d)", mountSeq, curSeq),
		)
	}
	if mountSeq == 0 {
		return curSeq, nil
	}
	return mountSeq, nil
}

func (p *previewPlugin) rpcTweaks(
	ctx context.Context,
	req pluginapi.WebSurfaceTweaksRequest,
	host *pluginsdk.Host,
) (pluginapi.WebSurfaceActionResponse, error) {
	meta := rpcMetaFromCtx(ctx)
	if _, err := p.verifyMountSeq(meta.SurfaceID, req.MountSeq); err != nil {
		return pluginapi.WebSurfaceActionResponse{}, err
	}

	txt := textsForLocale(p.currentLocale(host))
	snapID := req.ResourceID
	cli := host.WebPreview().WithSession(meta.SessionID)

	if req.Reset {
		art, err := cli.SetTweaks(ctx, pluginapi.WebPreviewSetTweaksRequest{
			SnapshotID: snapID,
			Reset:      true,
		})
		if err != nil {
			return pluginapi.WebSurfaceActionResponse{}, err
		}
		p.mu.Lock()
		delete(p.tweakValues, snapID)
		p.tweakDirty[snapID] = false
		p.mu.Unlock()

		sid := firstNonEmpty(art.SessionID, meta.SessionID)
		p.rememberArtifact(sid, art)
		_ = p.broadcastSurfaceEvent(ctx, host, sid, eventSurfaceTweaks, map[string]any{
			"snapshotId": snapID,
			"reset":      true,
			"artifact":   art,
			"refresh":    true,
		})
		return pluginapi.WebSurfaceActionResponse{
			OK:       true,
			Message:  txt.msgTweaksReset,
			Refresh:  true,
			ActiveID: snapID,
		}, nil
	}

	p.mu.Lock()
	merged := maps.Clone(p.tweakValues[snapID])
	if merged == nil {
		merged = make(map[string]any, len(req.Values))
	}
	for k, v := range req.Values {
		merged[k] = v
	}
	p.tweakValues[snapID] = maps.Clone(merged)
	if len(req.Values) > 0 {
		p.tweakDirty[snapID] = true
	}
	p.mu.Unlock()

	var (
		mergedState json.RawMessage
		sendText    string
	)
	if req.Send {
		artForMsg := pluginapi.PreviewArtifactView{SnapshotID: snapID}
		if existing, getErr := cli.Get(ctx, pluginapi.WebPreviewGetRequest{SnapshotID: snapID}); getErr == nil {
			if existing.ReadOnly {
				return pluginapi.WebSurfaceActionResponse{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "session is read-only")
			}
			artForMsg = existing
			if len(merged) > 0 {
				if raw, mErr := mergeTweakValuesIntoState(existing.State, merged); mErr == nil {
					mergedState = raw
				}
			}
		}
		if len(merged) > 0 {
			sendText = buildTweakDraftText(txt, artForMsg, merged)
		}
	}

	art, err := cli.SetTweaks(ctx, pluginapi.WebPreviewSetTweaksRequest{
		SnapshotID: snapID,
		Values:     merged,
		State:      mergedState,
		MarkDirty:  false,
		SendText:   sendText,
	})
	if err != nil {
		return pluginapi.WebSurfaceActionResponse{}, err
	}

	sid := firstNonEmpty(art.SessionID, meta.SessionID)
	p.rememberArtifact(sid, art)

	resp := pluginapi.WebSurfaceActionResponse{
		OK:       true,
		Refresh:  true,
		ActiveID: snapID,
	}
	if req.Send {
		p.mu.Lock()
		p.tweakDirty[snapID] = false
		p.mu.Unlock()
		resp.Message = txt.msgTweaksSent
	}

	_ = p.broadcastSurfaceEvent(ctx, host, sid, eventSurfaceTweaks, map[string]any{
		"snapshotId": snapID,
		"values":     merged,
		"sent":       req.Send,
		"artifact":   art,
		"refresh":    true,
	})
	return resp, nil
}

func containsArtifact(list []pluginapi.PreviewArtifactView, snapID string) bool {
	for _, item := range list {
		if item.SnapshotID == snapID {
			return true
		}
	}
	return false
}

func selectActiveArtifactID(reqRes, surfRes, panelActive string, artifacts []pluginapi.PreviewArtifactView) string {
	for _, cand := range []string{reqRes, surfRes, panelActive} {
		if cand != "" && containsArtifact(artifacts, cand) {
			return cand
		}
	}
	for i := len(artifacts) - 1; i >= 0; i-- {
		if artifacts[i].Published {
			return artifacts[i].SnapshotID
		}
	}
	if len(artifacts) > 0 {
		return artifacts[len(artifacts)-1].SnapshotID
	}
	return ""
}

func overlayTweakSchemaValues(src *pluginapi.PreviewTweakSchema, vals map[string]any) *pluginapi.PreviewTweakSchema {
	if src == nil {
		return nil
	}
	out := &pluginapi.PreviewTweakSchema{
		Groups: make([]pluginapi.PreviewTweakGroup, len(src.Groups)),
	}
	for gi, g := range src.Groups {
		ng := g
		ng.Controls = make([]pluginapi.PreviewTweakControl, len(g.Controls))
		for ci, c := range g.Controls {
			nc := c
			if v, ok := vals[c.Key]; ok {
				nc.Value = v
			}
			if len(c.Options) > 0 {
				nc.Options = append([]pluginapi.PreviewTweakOption(nil), c.Options...)
			}
			ng.Controls[ci] = nc
		}
		out.Groups[gi] = ng
	}
	return out
}

func mergeTweakValuesIntoState(existing json.RawMessage, tweaks map[string]any) (json.RawMessage, error) {
	merged := map[string]any{}
	if trimmed := strings.TrimSpace(string(existing)); trimmed != "" {
		// 非对象或无效历史状态直接以新键值映射覆写，确保输出为合法 JSON 对象。
		_ = json.Unmarshal([]byte(trimmed), &merged)
		if merged == nil {
			merged = map[string]any{}
		}
	}
	for k, v := range tweaks {
		merged[k] = v
	}
	raw, err := json.Marshal(merged)
	if err != nil {
		return nil, err
	}
	if len(raw) > pluginapi.MaxWebPreviewStateBytes {
		return nil, fmt.Errorf("merged state exceeds %d byte limit", pluginapi.MaxWebPreviewStateBytes)
	}
	return json.RawMessage(raw), nil
}

func buildTweakDraftText(txt previewTexts, art pluginapi.PreviewArtifactView, values map[string]any) string {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		lines = append(lines, fmt.Sprintf("- %s = %v", k, values[k]))
	}
	title := firstNonEmpty(art.Title, art.SnapshotID, txt.defaultTitle)
	return fmt.Sprintf(txt.tweakDraftHeader, title, art.SnapshotID, strings.Join(lines, "\n"))
}
