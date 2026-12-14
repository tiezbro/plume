// actions.go 实现 web_surface.action 控制动作（激活/暂停/移入与切回面板/开关调参/整页截图/打开快照）、
// slot.invoke 开始页条目路由以及 ui.action 面板导航守卫。
package preview

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func (p *previewPlugin) rpcAction(
	ctx context.Context,
	req pluginapi.WebSurfaceActionRequest,
	host *pluginsdk.Host,
) (pluginapi.WebSurfaceActionResponse, error) {
	meta := rpcMetaFromCtx(ctx)
	seq, err := p.verifyMountSeq(meta.SurfaceID, req.MountSeq)
	if err != nil {
		return pluginapi.WebSurfaceActionResponse{}, err
	}

	txt := textsForLocale(p.currentLocale(host))
	sid := meta.SessionID
	if sid == "" {
		p.mu.Lock()
		sid = p.surfaces[meta.SurfaceID].SessionID
		p.mu.Unlock()
	}

	snapID := resolveActionSnapshotID(req.ResourceID, req.Params)
	if snapID == "" && sid != "" {
		p.mu.Lock()
		snapID = firstNonEmpty(p.surfaces[meta.SurfaceID].ResourceID, p.panelActive[sid])
		p.mu.Unlock()
	}

	switch strings.TrimSpace(req.ActionID) {
	case actionActivate, actionDeactivate, actionReload, actionClose:
		return p.runControlAction(ctx, host, txt, sid, meta.SurfaceID, seq, snapID, strings.TrimSpace(req.ActionID))

	case actionMoveToPanel, actionOpenSnapshot:
		return p.runOpenPanelAction(ctx, host, txt, sid, meta.SurfaceID, seq, snapID, req.GestureToken)

	case actionReturnFromPanel:
		return p.runReturnFromPanelAction(ctx, host, txt, sid, meta.SurfaceID, seq, snapID)

	case actionToggleTweaks:
		return p.runToggleTweaksAction(ctx, host, sid, meta.SurfaceID, seq, snapID, req.Params)

	case actionCaptureCopy:
		return p.runCaptureCopyAction(ctx, host, txt, sid, snapID)

	default:
		return pluginapi.WebSurfaceActionResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unsupported preview web_surface action")
	}
}

func (p *previewPlugin) runControlAction(
	ctx context.Context,
	host *pluginsdk.Host,
	txt previewTexts,
	sid, surfaceID string,
	seq uint64,
	snapID, op string,
) (pluginapi.WebSurfaceActionResponse, error) {
	if !pluginapi.IsValidWebPreviewSnapshotID(snapID) {
		return pluginapi.WebSurfaceActionResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "valid snapshotId is required")
	}
	art, err := host.WebPreview().WithSession(sid).Control(ctx, pluginapi.WebPreviewControlRequest{
		SnapshotID: snapID,
		SurfaceID:  surfaceID,
		MountSeq:   seq,
		Op:         op,
	})
	if err != nil {
		return pluginapi.WebSurfaceActionResponse{}, err
	}
	owner := firstNonEmpty(art.SessionID, sid)
	if op == actionActivate || op == actionClose {
		p.mu.Lock()
		if p.panelActive[owner] == snapID {
			delete(p.panelActive, owner)
		}
		p.mu.Unlock()
	}
	p.rememberArtifact(owner, art)
	_ = p.broadcastSurfaceEvent(ctx, host, owner, eventSurfaceUpdated, map[string]any{
		"reason":     op,
		"snapshotId": snapID,
		"artifact":   art,
		"refresh":    true,
	})
	msg := txt.msgActivated
	switch op {
	case actionDeactivate:
		msg = txt.msgDeactivated
	case actionReload:
		msg = txt.msgReloaded
	case actionClose:
		msg = txt.msgClosed
	}
	return pluginapi.WebSurfaceActionResponse{
		OK:       true,
		Message:  msg,
		Refresh:  true,
		ActiveID: snapID,
	}, nil
}

func (p *previewPlugin) runOpenPanelAction(
	ctx context.Context,
	host *pluginsdk.Host,
	txt previewTexts,
	sid, surfaceID string,
	seq uint64,
	snapID, gestureToken string,
) (pluginapi.WebSurfaceActionResponse, error) {
	if !pluginapi.IsValidWebPreviewSnapshotID(snapID) {
		return pluginapi.WebSurfaceActionResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "valid snapshotId is required")
	}
	art, err := host.WebPreview().WithSession(sid).Control(ctx, pluginapi.WebPreviewControlRequest{
		SnapshotID: snapID,
		SurfaceID:  firstNonEmpty(surfaceID, PanelSlotID),
		MountSeq:   seq,
		Op:         actionMoveToPanel,
	})
	if err != nil {
		return pluginapi.WebSurfaceActionResponse{}, err
	}
	owner := firstNonEmpty(art.SessionID, sid)
	p.mu.Lock()
	if owner != "" {
		p.panelActive[owner] = snapID
		p.snapSessions[snapID] = owner
	}
	p.mu.Unlock()

	if token := strings.TrimSpace(gestureToken); token != "" {
		if err := p.openPreviewPanel(ctx, host, owner, snapID, token); err != nil {
			return pluginapi.WebSurfaceActionResponse{}, err
		}
	}
	p.syncPanelTitle(ctx, host, firstNonEmpty(art.Title, snapID, txt.displayName))

	_ = p.broadcastSurfaceEvent(ctx, host, owner, eventSurfaceUpdated, map[string]any{
		"reason":     actionMoveToPanel,
		"snapshotId": snapID,
		"artifact":   art,
		"refresh":    true,
	})
	return pluginapi.WebSurfaceActionResponse{
		OK:       true,
		Message:  txt.msgMovedToPanel,
		Refresh:  true,
		ActiveID: snapID,
	}, nil
}

func (p *previewPlugin) runReturnFromPanelAction(
	ctx context.Context,
	host *pluginsdk.Host,
	txt previewTexts,
	sid, surfaceID string,
	seq uint64,
	snapID string,
) (pluginapi.WebSurfaceActionResponse, error) {
	if !pluginapi.IsValidWebPreviewSnapshotID(snapID) {
		return pluginapi.WebSurfaceActionResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "valid snapshotId is required")
	}
	art, err := host.WebPreview().WithSession(sid).Control(ctx, pluginapi.WebPreviewControlRequest{
		SnapshotID: snapID,
		SurfaceID:  surfaceID,
		MountSeq:   seq,
		Op:         actionReturnFromPanel,
	})
	if err != nil {
		return pluginapi.WebSurfaceActionResponse{}, err
	}
	owner := firstNonEmpty(art.SessionID, sid)
	p.mu.Lock()
	if p.panelActive[owner] == snapID {
		delete(p.panelActive, owner)
	}
	p.mu.Unlock()
	p.syncPanelTitle(ctx, host, "")
	_ = p.broadcastSurfaceEvent(ctx, host, owner, eventSurfaceUpdated, map[string]any{
		"reason":     actionReturnFromPanel,
		"snapshotId": snapID,
		"artifact":   art,
		"refresh":    true,
	})
	return pluginapi.WebSurfaceActionResponse{
		OK:       true,
		Message:  txt.msgReturnedToChat,
		Refresh:  true,
		ActiveID: snapID,
	}, nil
}

func (p *previewPlugin) runToggleTweaksAction(
	ctx context.Context,
	host *pluginsdk.Host,
	sid, surfaceID string,
	seq uint64,
	snapID string,
	params map[string]string,
) (pluginapi.WebSurfaceActionResponse, error) {
	if !pluginapi.IsValidWebPreviewSnapshotID(snapID) {
		return pluginapi.WebSurfaceActionResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "valid snapshotId is required")
	}
	p.mu.Lock()
	prevOpen := p.tweakOpen[snapID]
	nextOpen := !prevOpen
	if params != nil {
		switch strings.ToLower(strings.TrimSpace(params["open"])) {
		case "true", "1":
			nextOpen = true
		case "false", "0":
			nextOpen = false
		}
	}
	p.tweakOpen[snapID] = nextOpen
	p.mu.Unlock()

	art, err := host.WebPreview().WithSession(sid).Control(ctx, pluginapi.WebPreviewControlRequest{
		SnapshotID: snapID,
		SurfaceID:  surfaceID,
		MountSeq:   seq,
		Op:         actionToggleTweaks,
	})
	if err != nil {
		p.mu.Lock()
		p.tweakOpen[snapID] = prevOpen
		p.mu.Unlock()
		return pluginapi.WebSurfaceActionResponse{}, err
	}
	owner := firstNonEmpty(art.SessionID, sid)
	_ = p.broadcastSurfaceEvent(ctx, host, owner, eventSurfaceUpdated, map[string]any{
		"reason":     actionToggleTweaks,
		"snapshotId": snapID,
		"tweakOpen":  nextOpen,
		"artifact":   art,
		"refresh":    true,
	})
	return pluginapi.WebSurfaceActionResponse{
		OK:       true,
		Refresh:  true,
		ActiveID: snapID,
	}, nil
}

func (p *previewPlugin) runCaptureCopyAction(
	ctx context.Context,
	host *pluginsdk.Host,
	txt previewTexts,
	sid, snapID string,
) (pluginapi.WebSurfaceActionResponse, error) {
	if !pluginapi.IsValidWebPreviewSnapshotID(snapID) {
		return pluginapi.WebSurfaceActionResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "valid snapshotId is required")
	}
	capResp, err := host.WebPreview().WithSession(sid).Capture(ctx, pluginapi.WebPreviewCaptureRequest{
		SnapshotID: snapID,
		FullPage:   true,
	})
	if err != nil {
		return pluginapi.WebSurfaceActionResponse{}, err
	}
	_ = p.broadcastSurfaceEvent(ctx, host, sid, eventSurfaceCapture, map[string]any{
		"snapshotId": capResp.SnapshotID,
		"mediaRef":   capResp.MediaRef,
		"mime":       capResp.MIME,
		"width":      capResp.Width,
		"height":     capResp.Height,
		"bytes":      capResp.Bytes,
	})
	return pluginapi.WebSurfaceActionResponse{
		OK:       true,
		Message:  txt.msgCaptured,
		ActiveID: snapID,
	}, nil
}

func (p *previewPlugin) rpcSlotInvoke(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	var args struct {
		SlotID       string         `json:"slotId,omitempty"`
		SlotKind     string         `json:"slotKind,omitempty"`
		ActionID     string         `json:"actionId,omitempty"`
		SessionID    string         `json:"sessionId,omitempty"`
		ItemID       string         `json:"itemId,omitempty"`
		SnapshotID   string         `json:"snapshotId,omitempty"`
		TargetPath   string         `json:"targetPath,omitempty"`
		GestureToken string         `json:"gestureToken,omitempty"`
		Payload      map[string]any `json:"payload,omitempty"`
	}
	if len(bytes.TrimSpace(req.Args)) > 0 {
		if err := json.Unmarshal(req.Args, &args); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid slot.invoke args")
		}
	}

	sid := firstNonEmpty(args.SessionID, mapString(args.Payload, "sessionId"), req.SessionID)
	rawItem := firstNonEmpty(
		args.SnapshotID,
		args.ItemID,
		args.TargetPath,
		mapString(args.Payload, "snapshotId"),
		mapString(args.Payload, "itemId"),
		mapString(args.Payload, "targetPath"),
		mapString(args.Payload, "id"),
	)
	snapID := p.resolveStartPaneSnapshotID(sid, rawItem)
	if !pluginapi.IsValidWebPreviewSnapshotID(snapID) {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "slot.invoke requires a valid snapshotId")
	}

	token := firstNonEmpty(args.GestureToken, mapString(args.Payload, "gestureToken"))
	txt := textsForLocale(p.currentLocale(host))
	actResp, err := p.runOpenPanelAction(ctx, host, txt, sid, PanelSlotID, 0, snapID, token)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	raw, err := json.Marshal(map[string]any{
		"ok":         actResp.OK,
		"activeId":   actResp.ActiveID,
		"snapshotId": snapID,
		"slotId":     PanelSlotID,
	})
	if err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidResult, "failed to encode slot.invoke response")
	}
	return pluginapi.UIRPCResponse{Result: raw}, nil
}

func (p *previewPlugin) handleUIAction(
	ctx context.Context,
	req pluginapi.UIActionRequest,
	host *pluginsdk.Host,
) error {
	if err := p.waitReady(ctx); err != nil {
		return err
	}
	var (
		ev    uischema.ActionEvent
		hasEv bool
	)
	if len(bytes.TrimSpace(req.Payload)) > 0 {
		decoded, err := pluginsdk.DecodeUIActionEvent(req)
		if err != nil {
			if strings.TrimSpace(req.ActionID) != actionOpenSnapshot {
				return err
			}
		} else {
			ev = decoded
			hasEv = true
		}
	}

	actionID := strings.TrimSpace(req.ActionID)
	if hasEv && strings.TrimSpace(ev.ActionID) != "" {
		actionID = strings.TrimSpace(ev.ActionID)
	}
	if actionID != actionOpenSnapshot && !(hasEv && ev.Slot == uischema.SlotStartPaneItem) {
		return nil
	}

	var rawSnap, explicitSID, rawToken string
	if hasEv {
		rawSnap = firstNonEmpty(readActionString(ev.Values, "snapshotId", "itemId", "targetPath"), ev.DocumentID)
		explicitSID = readActionString(ev.Values, "sessionId")
		rawToken = strings.TrimSpace(ev.GestureToken)
	} else if len(bytes.TrimSpace(req.Payload)) > 0 {
		var direct struct {
			SnapshotID   string `json:"snapshotId,omitempty"`
			ItemID       string `json:"itemId,omitempty"`
			TargetPath   string `json:"targetPath,omitempty"`
			SessionID    string `json:"sessionId,omitempty"`
			GestureToken string `json:"gestureToken,omitempty"`
		}
		if json.Unmarshal(req.Payload, &direct) == nil {
			rawSnap = firstNonEmpty(direct.SnapshotID, direct.ItemID, direct.TargetPath)
			explicitSID = strings.TrimSpace(direct.SessionID)
			rawToken = strings.TrimSpace(direct.GestureToken)
		}
	}

	// HostActionOpenPanel 属于敏感宿主导航动作，严禁伪造手势令牌，缺失时直接返回错误。
	if rawToken == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "open preview panel requires non-empty gestureToken")
	}

	sid := firstNonEmpty(explicitSID, req.SessionID)
	snapID := p.resolveStartPaneSnapshotID(sid, firstNonEmpty(rawSnap, req.SurfaceID))
	if !pluginapi.IsValidWebPreviewSnapshotID(snapID) {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "valid snapshotId is required")
	}

	targetHost := p.resolveHost(host)
	txt := textsForLocale(p.currentLocale(targetHost))
	_, err := p.runOpenPanelAction(ctx, targetHost, txt, sid, PanelSlotID, 0, snapID, rawToken)
	return err
}

func (p *previewPlugin) openPreviewPanel(
	ctx context.Context,
	host *pluginsdk.Host,
	sid, snapID, gestureToken string,
) error {
	targetHost := p.resolveHost(host)
	if targetHost == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	payload := map[string]any{
		"slotId":     PanelSlotID,
		"snapshotId": snapID,
	}
	if sid != "" {
		payload["sessionId"] = sid
	}
	return targetHost.HostAction(ctx, uischema.HostAction{
		Kind:         uischema.HostActionOpenPanel,
		Target:       PanelSlotID,
		Payload:      payload,
		GestureToken: gestureToken,
	})
}

func (p *previewPlugin) resolveStartPaneSnapshotID(sid, candidate string) string {
	cand := strings.TrimSpace(candidate)
	if cand == "" {
		p.mu.Lock()
		active := p.panelActive[sid]
		p.mu.Unlock()
		return active
	}
	p.mu.Lock()
	if byItem := p.publishedItems[sid]; byItem != nil {
		if art, ok := byItem[cand]; ok {
			p.mu.Unlock()
			return art.SnapshotID
		}
	}
	for _, byItem := range p.publishedItems {
		if art, ok := byItem[cand]; ok {
			p.mu.Unlock()
			return art.SnapshotID
		}
	}
	p.mu.Unlock()
	return cand
}

func resolveActionSnapshotID(resourceID string, params map[string]string) string {
	return firstNonEmpty(
		resourceID,
		params["snapshotId"],
		params["itemId"],
		params["targetPath"],
		params["id"],
	)
}

func mapString(m map[string]any, key string) string {
	if len(m) == 0 {
		return ""
	}
	if s, ok := m[key].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func readActionString(values map[string]json.RawMessage, keys ...string) string {
	for _, k := range keys {
		raw, ok := values[k]
		if !ok || len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var s string
		if json.Unmarshal(raw, &s) == nil && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}
