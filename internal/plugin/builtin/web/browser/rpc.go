// rpc.go 实现确定性外链接管（link.open）、开始页槽位唤起（slot.invoke）
// 与 web_surface.state / sync_mount / navigate 强类型 ui.rpc 处理器；web_surface.action 拆分在 rpc_actions.go。
package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

const (
	rpcMethodLinkOpen   = "link.open"
	rpcMethodSlotInvoke = "slot.invoke"
)

type linkOpenRPCArgs struct {
	URL           string `json:"url"`
	SessionID     string `json:"sessionId,omitempty"`
	ForceExternal bool   `json:"forceExternal,omitempty"`
	GestureToken  string `json:"gestureToken,omitempty"`
}

type linkOpenRPCResult struct {
	Handled bool   `json:"handled"`
	Error   string `json:"error,omitempty"`
	TabID   string `json:"tabId,omitempty"`
}

func (p *browserPlugin) handleUIRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	if err := p.waitReady(ctx); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	targetHost := p.resolveHost(host)

	switch strings.TrimSpace(req.Method) {
	case rpcMethodLinkOpen:
		return p.handleLinkOpenRPC(ctx, req, targetHost)
	case rpcMethodSlotInvoke:
		return p.handleSlotInvokeRPC(ctx, req, targetHost)
	case rpcMethodBrowserSettings:
		return p.handleBrowserSettingsRPC(ctx, req, targetHost)
	}

	surfaceID := firstNonEmpty(req.SurfaceID, PanelSlotID)
	sessionID := strings.TrimSpace(req.SessionID)
	if resp, handled, err := pluginsdk.DispatchWebSurfaceRPC(ctx, req, targetHost, p.webSurfaceHandlers(surfaceID, sessionID)); handled {
		return resp, err
	}
	return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "unknown ui rpc method")
}

func (p *browserPlugin) handleLinkOpenRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	var args linkOpenRPCArgs
	if len(bytes.TrimSpace(req.Args)) > 0 {
		if err := json.Unmarshal(req.Args, &args); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid link.open args")
		}
	}
	rawURL := strings.TrimSpace(args.URL)
	if rawURL == "" {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "link.open requires non-empty url")
	}
	sid := firstNonEmpty(args.SessionID, req.SessionID)

	routeResp, err := host.WebBrowser().WithSession(sid).LinkRoute(ctx, pluginapi.WebBrowserLinkRouteRequest{
		URL:           rawURL,
		ForceExternal: args.ForceExternal,
	})
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}

	var out linkOpenRPCResult
	switch routeResp.Route {
	case "blocked":
		out = linkOpenRPCResult{
			Handled: true,
			Error:   firstNonEmpty(routeResp.Reason, "blocked unsafe URL scheme"),
		}
	case "external":
		out = linkOpenRPCResult{Handled: false}
	default:
		if routeResp.Handled || routeResp.Route == "in_app" {
			tabID := ""
			if routeResp.Tab != nil {
				tabID = routeResp.Tab.ID
			}
			out = linkOpenRPCResult{Handled: true, TabID: tabID}
			p.afterTabsMutated(ctx, host, sid, tabID, true)
			if tok := strings.TrimSpace(args.GestureToken); tok != "" {
				_ = p.openBrowserPanelWithGesture(ctx, host, tok)
			}
		} else {
			out = linkOpenRPCResult{Handled: false}
		}
	}

	encoded, err := json.Marshal(out)
	if err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidResult, "failed to encode link.open result")
	}
	return pluginapi.UIRPCResponse{Result: encoded}, nil
}

func (p *browserPlugin) handleSlotInvokeRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	var args struct {
		SessionID    string `json:"sessionId,omitempty"`
		TabID        string `json:"tabId,omitempty"`
		GestureToken string `json:"gestureToken,omitempty"`
	}
	if len(bytes.TrimSpace(req.Args)) > 0 {
		_ = json.Unmarshal(req.Args, &args)
	}
	sid := firstNonEmpty(args.SessionID, req.SessionID)
	if tabID := strings.TrimSpace(args.TabID); tabID != "" && host != nil {
		_, _ = host.WebBrowser().WithSession(sid).Tabs(ctx, pluginapi.WebBrowserTabsRequest{
			SessionID: sid,
			Op:        "switch",
			TabID:     tabID,
			FromAgent: false,
		})
	}
	if tok := strings.TrimSpace(args.GestureToken); tok != "" {
		_ = p.openBrowserPanelWithGesture(ctx, host, tok)
	}
	_ = p.publishPanelEvent(ctx, host, eventSurfaceUpdated, map[string]any{
		"sessionId":   sid,
		"activeTabId": strings.TrimSpace(args.TabID),
		"revealPanel": true,
		"refresh":     true,
	})
	return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"ok":true}`)}, nil
}

func (p *browserPlugin) webSurfaceHandlers(surfaceID, sessionID string) pluginsdk.WebSurfaceRPCHandlers {
	return pluginsdk.WebSurfaceRPCHandlers{
		State: func(ctx context.Context, req pluginapi.WebSurfaceStateRequest, host *pluginsdk.Host) (pluginapi.WebSurfaceStateResponse, error) {
			return p.rpcState(ctx, surfaceID, sessionID, req, host)
		},
		SyncMount: func(ctx context.Context, req pluginapi.WebSurfaceSyncMountRequest, host *pluginsdk.Host) (pluginapi.WebSurfaceSyncMountResponse, error) {
			return p.rpcSyncMount(ctx, surfaceID, req)
		},
		Navigate: func(ctx context.Context, req pluginapi.WebSurfaceNavigateRequest, host *pluginsdk.Host) (pluginapi.WebSurfaceActionResponse, error) {
			return p.rpcNavigate(ctx, surfaceID, sessionID, req, host)
		},
		Action: func(ctx context.Context, req pluginapi.WebSurfaceActionRequest, host *pluginsdk.Host) (pluginapi.WebSurfaceActionResponse, error) {
			return p.rpcAction(ctx, surfaceID, sessionID, req, host)
		},
	}
}

func (p *browserPlugin) rpcState(
	ctx context.Context,
	surfaceID, sessionID string,
	req pluginapi.WebSurfaceStateRequest,
	host *pluginsdk.Host,
) (pluginapi.WebSurfaceStateResponse, error) {
	if err := p.checkMountSeq(surfaceID, req.MountSeq); err != nil {
		return pluginapi.WebSurfaceStateResponse{}, err
	}

	tabsResp, err := host.WebBrowser().WithSession(sessionID).Tabs(ctx, pluginapi.WebBrowserTabsRequest{
		SessionID: sessionID,
		Op:        "list",
	})
	if err != nil {
		return pluginapi.WebSurfaceStateResponse{}, err
	}

	settingsView := p.loadCachedSettings(ctx, host)

	p.mu.Lock()
	st := p.getOrCreateSessionLocked(sessionID)
	st.lastTabs = append([]pluginapi.BrowserTabView(nil), tabsResp.Tabs...)
	approvals := append([]pluginapi.WebSurfaceApprovalView(nil), st.pendingApprovals...)
	inspectActive := st.inspectActive
	var inspectCopy *pluginapi.BrowserInspectCaptureView
	if st.inspectCapture != nil {
		cp := *st.inspectCapture
		inspectCopy = &cp
	}
	wallCopy := cloneWallInfo(st.lastWall)
	activeID := pickActiveBrowserTabID(req.ResourceID, tabsResp, st.activeTabID)
	st.activeTabID = activeID
	curMountSeq := p.mountedPanels[surfaceID].mountSeq
	p.mu.Unlock()

	var notice string
	for _, t := range tabsResp.Tabs {
		if t.ID == activeID && t.IsCrashed {
			notice = "renderer_crashed"
			break
		}
	}
	p.syncPanelTitle(ctx, host, resolveActiveTabTitle(tabsResp.Tabs, activeID))

	if approvals == nil {
		approvals = []pluginapi.WebSurfaceApprovalView{}
	}
	settingsCopy := settingsView
	return pluginapi.WebSurfaceStateResponse{
		Mode:          "browser",
		MountSeq:      curMountSeq,
		ActiveID:      activeID,
		Artifacts:     []pluginapi.PreviewArtifactView{},
		Tabs:          tabsResp.Tabs,
		Approvals:     approvals,
		AgentLock:     tabsResp.AgentLock,
		Inspect:       inspectCopy,
		Settings:      &settingsCopy,
		Wall:          wallCopy,
		InspectActive: inspectActive,
		Notice:        notice,
	}, nil
}

func (p *browserPlugin) rpcSyncMount(
	_ context.Context,
	surfaceID string,
	req pluginapi.WebSurfaceSyncMountRequest,
) (pluginapi.WebSurfaceSyncMountResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	cur, existed := p.mountedPanels[surfaceID]
	if req.MountSeq > 0 && cur.mountSeq > 0 && req.MountSeq < cur.mountSeq {
		return pluginapi.WebSurfaceSyncMountResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "stale mountSeq")
	}

	nextSeq := req.MountSeq
	if nextSeq == 0 {
		nextSeq = cur.mountSeq
	}
	windowChanged := existed && (cur.popout != req.Popout ||
		(req.WindowID != "" && cur.windowID != "" && cur.windowID != req.WindowID))

	p.mountedPanels[surfaceID] = surfaceMountState{
		mountSeq:   nextSeq,
		windowID:   firstNonEmpty(req.WindowID, cur.windowID),
		popout:     req.Popout,
		isPanel:    req.IsPanel || cur.isPanel,
		resourceID: firstNonEmpty(req.ResourceID, cur.resourceID),
		visible:    req.Visible,
		focused:    req.Focused,
	}
	return pluginapi.WebSurfaceSyncMountResponse{
		OK:           true,
		MountSeq:     nextSeq,
		ResourceID:   req.ResourceID,
		ReloadNeeded: windowChanged,
	}, nil
}

func (p *browserPlugin) rpcNavigate(
	ctx context.Context,
	surfaceID, sessionID string,
	req pluginapi.WebSurfaceNavigateRequest,
	host *pluginsdk.Host,
) (pluginapi.WebSurfaceActionResponse, error) {
	if err := p.checkMountSeq(surfaceID, req.MountSeq); err != nil {
		return pluginapi.WebSurfaceActionResponse{}, err
	}

	cli := host.WebBrowser().WithSession(sessionID)
	switch req.Op {
	case "goto":
		openResp, err := cli.Open(ctx, pluginapi.WebBrowserOpenRequest{
			SessionID: sessionID,
			URL:       req.URL,
			NewTab:    req.NewTab,
			FromAgent: false,
		})
		if err != nil {
			return pluginapi.WebSurfaceActionResponse{}, err
		}
		if openResp.Denied {
			return pluginapi.WebSurfaceActionResponse{
				OK:      false,
				Message: firstNonEmpty(openResp.DenyReason, "navigation blocked"),
				Refresh: true,
			}, nil
		}
		p.afterTabsMutated(ctx, host, sessionID, openResp.Tab.ID, false)
		return pluginapi.WebSurfaceActionResponse{OK: true, Refresh: true, ActiveID: openResp.Tab.ID}, nil

	case "search":
		searchURL, err := buildSearchURL(ctx, cli, req.Query)
		if err != nil {
			return pluginapi.WebSurfaceActionResponse{}, err
		}
		openResp, err := cli.Open(ctx, pluginapi.WebBrowserOpenRequest{
			SessionID: sessionID,
			URL:       searchURL,
			NewTab:    req.NewTab,
			FromAgent: false,
		})
		if err != nil {
			return pluginapi.WebSurfaceActionResponse{}, err
		}
		if openResp.Denied {
			return pluginapi.WebSurfaceActionResponse{
				OK:      false,
				Message: firstNonEmpty(openResp.DenyReason, "navigation blocked"),
				Refresh: true,
			}, nil
		}
		p.afterTabsMutated(ctx, host, sessionID, openResp.Tab.ID, false)
		return pluginapi.WebSurfaceActionResponse{OK: true, Refresh: true, ActiveID: openResp.Tab.ID}, nil

	case "back", "forward", "reload":
		actResp, err := cli.Act(ctx, pluginapi.WebBrowserActRequest{
			TabID:         strings.TrimSpace(req.ResourceID),
			Action:        req.Op,
			UserInitiated: true,
		})
		if err != nil {
			return pluginapi.WebSurfaceActionResponse{}, err
		}
		p.afterTabsMutated(ctx, host, sessionID, actResp.TabID, false)
		return pluginapi.WebSurfaceActionResponse{OK: actResp.OK, Message: actResp.Message, Refresh: true, ActiveID: actResp.TabID}, nil

	case "stop":
		_ = p.publishPanelEvent(ctx, host, eventSurfaceStopLoading, map[string]any{
			"sessionId": sessionID,
			"tabId":     strings.TrimSpace(req.ResourceID),
			"refresh":   true,
		})
		return pluginapi.WebSurfaceActionResponse{OK: true, Refresh: true, ActiveID: strings.TrimSpace(req.ResourceID)}, nil

	case "new_tab":
		tabsResp, err := cli.Tabs(ctx, pluginapi.WebBrowserTabsRequest{
			SessionID: sessionID,
			Op:        "new",
			FromAgent: false,
		})
		if err != nil {
			return pluginapi.WebSurfaceActionResponse{}, err
		}
		activeID := ""
		if tabsResp.ActiveTab != nil {
			activeID = tabsResp.ActiveTab.ID
		}
		p.recordSessionTabsAndPublish(ctx, host, sessionID, tabsResp.Tabs, activeID, false)
		return pluginapi.WebSurfaceActionResponse{OK: true, Refresh: true, ActiveID: activeID}, nil

	case "switch_tab":
		tabID := strings.TrimSpace(req.ResourceID)
		if tabID == "" {
			return pluginapi.WebSurfaceActionResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "switch_tab requires resourceId")
		}
		tabsResp, err := cli.Tabs(ctx, pluginapi.WebBrowserTabsRequest{
			SessionID: sessionID,
			Op:        "switch",
			TabID:     tabID,
			FromAgent: false,
		})
		if err != nil {
			return pluginapi.WebSurfaceActionResponse{}, err
		}
		p.recordSessionTabsAndPublish(ctx, host, sessionID, tabsResp.Tabs, tabID, false)
		return pluginapi.WebSurfaceActionResponse{OK: true, Refresh: true, ActiveID: tabID}, nil

	case "close_tab":
		tabID := strings.TrimSpace(req.ResourceID)
		if tabID == "" {
			return pluginapi.WebSurfaceActionResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "close_tab requires resourceId")
		}
		tabsResp, err := cli.Tabs(ctx, pluginapi.WebBrowserTabsRequest{
			SessionID: sessionID,
			Op:        "close",
			TabID:     tabID,
			FromAgent: false,
		})
		if err != nil {
			return pluginapi.WebSurfaceActionResponse{}, err
		}
		activeID := ""
		if tabsResp.ActiveTab != nil {
			activeID = tabsResp.ActiveTab.ID
		}
		p.recordSessionTabsAndPublish(ctx, host, sessionID, tabsResp.Tabs, activeID, false)
		return pluginapi.WebSurfaceActionResponse{OK: true, Refresh: true, ActiveID: activeID}, nil

	default:
		return pluginapi.WebSurfaceActionResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unsupported navigate op")
	}
}

func pickActiveBrowserTabID(preferred string, tabsResp pluginapi.WebBrowserTabsResponse, cached string) string {
	hasTab := func(id string) bool {
		if id == "" {
			return false
		}
		for _, t := range tabsResp.Tabs {
			if t.ID == id {
				return true
			}
		}
		return false
	}
	if id := strings.TrimSpace(preferred); hasTab(id) {
		return id
	}
	if tabsResp.ActiveTab != nil && hasTab(tabsResp.ActiveTab.ID) {
		return tabsResp.ActiveTab.ID
	}
	for _, t := range tabsResp.Tabs {
		if t.ActiveForUser {
			return t.ID
		}
	}
	if id := strings.TrimSpace(cached); hasTab(id) {
		return id
	}
	if len(tabsResp.Tabs) > 0 {
		return tabsResp.Tabs[0].ID
	}
	return ""
}
