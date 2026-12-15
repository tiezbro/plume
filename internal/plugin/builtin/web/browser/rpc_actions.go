// rpc_actions.go 实现 web_surface.action 全量浏览器交互动作（Omnibox、跨源审批条、
// 书签切换、视口、元素检视捕获与 Markdown 发送、DevTools、崩溃恢复、外部打开、停止接管与设置入口）。
package browser

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func (p *browserPlugin) rpcAction(
	ctx context.Context,
	surfaceID, sessionID string,
	req pluginapi.WebSurfaceActionRequest,
	host *pluginsdk.Host,
) (pluginapi.WebSurfaceActionResponse, error) {
	if err := p.checkMountSeq(surfaceID, req.MountSeq); err != nil {
		return pluginapi.WebSurfaceActionResponse{}, err
	}

	cli := host.WebBrowser().WithSession(sessionID)
	switch strings.TrimSpace(req.ActionID) {
	case "omnibox":
		rawInput := firstNonEmpty(req.Text, req.Params["input"], req.Params["url"])
		targetURL, err := resolveOmniboxInput(ctx, cli, rawInput)
		if err != nil {
			return pluginapi.WebSurfaceActionResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
		}
		newTab := strings.EqualFold(strings.TrimSpace(req.Params["newTab"]), "true")
		openResp, err := cli.Open(ctx, pluginapi.WebBrowserOpenRequest{
			SessionID: sessionID,
			URL:       targetURL,
			NewTab:    newTab,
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
		removed := p.clearPendingApprovalsForTargets(sessionID, "navigation", targetURL, openResp.Tab.URL)
		p.notifyClearedApprovals(ctx, host, sessionID, removed, false)
		p.afterTabsMutated(ctx, host, sessionID, openResp.Tab.ID, true)
		if tok := strings.TrimSpace(req.GestureToken); tok != "" {
			_ = p.openBrowserPanelWithGesture(ctx, host, tok)
		}
		return pluginapi.WebSurfaceActionResponse{OK: true, Refresh: true, ActiveID: openResp.Tab.ID}, nil

	case "approve_origin":
		return p.handleApproveOriginAction(ctx, sessionID, req, host)

	case "deny_approval":
		approvalID := firstNonEmpty(req.Params["approvalId"], req.ResourceID)
		origin := firstNonEmpty(req.Params["origin"], req.Text)
		kind := strings.ToLower(strings.TrimSpace(req.Params["kind"]))
		var title, subject string
		if pending, subj, ok := p.findPendingApprovalMeta(sessionID, approvalID); ok {
			origin = firstNonEmpty(origin, pending.Origin)
			kind = firstNonEmpty(kind, strings.ToLower(strings.TrimSpace(pending.Kind)))
			title = pending.Title
			subject = subj
		}
		p.clearPendingApprovalByIDOrOrigin(sessionID, approvalID, kind, origin)
		_ = p.publishPanelEvent(ctx, host, eventSurfaceApprovalResolved, map[string]any{
			"sessionId":  sessionID,
			"approvalId": approvalID,
			"origin":     origin,
			"kind":       kind,
			"title":      title,
			"subject":    subject,
			"always":     false,
			"approved":   false,
			"refresh":    true,
		})
		return pluginapi.WebSurfaceActionResponse{OK: true, Refresh: true}, nil

	case "toggle_bookmark":
		return p.handleToggleBookmarkAction(ctx, sessionID, req, host)

	case "set_viewport":
		width, _ := strconv.Atoi(strings.TrimSpace(req.Params["width"]))
		height, _ := strconv.Atoi(strings.TrimSpace(req.Params["height"]))
		zoom, _ := strconv.ParseFloat(strings.TrimSpace(req.Params["zoom"]), 64)
		vp := normalizeViewportInput(req.Params["preset"], width, height, zoom)
		tab, err := cli.Viewport(ctx, pluginapi.WebBrowserViewportRequest{
			TabID:     strings.TrimSpace(req.ResourceID),
			Viewport:  vp,
			FromAgent: false,
		})
		if err != nil {
			return pluginapi.WebSurfaceActionResponse{}, err
		}
		p.afterTabsMutated(ctx, host, sessionID, tab.ID, false)
		return pluginapi.WebSurfaceActionResponse{OK: true, Refresh: true, ActiveID: tab.ID}, nil

	case "toggle_inspect":
		active := p.toggleSessionInspect(sessionID, req.Params["active"])
		payload := map[string]any{
			"sessionId":     sessionID,
			"inspectActive": active,
			"refresh":       true,
		}
		if !active {
			payload["clearInspect"] = true
		}
		_ = p.publishPanelEvent(ctx, host, eventSurfaceInspectChanged, payload)
		return pluginapi.WebSurfaceActionResponse{OK: true, Refresh: true}, nil

	case "inspect_capture":
		capView := captureFromParams(req.ResourceID, req.Params)
		if capView == nil {
			return pluginapi.WebSurfaceActionResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "inspect_capture requires selector")
		}
		p.mu.Lock()
		st := p.getOrCreateSessionLocked(sessionID)
		st.inspectActive = false
		st.inspectCapture = capView
		p.mu.Unlock()
		_ = p.publishPanelEvent(ctx, host, eventSurfaceInspectChanged, map[string]any{
			"sessionId": sessionID,
			"inspect":   capView,
			"refresh":   true,
		})
		return pluginapi.WebSurfaceActionResponse{OK: true, Refresh: true}, nil

	case "inspect_send":
		return p.handleInspectSendAction(ctx, sessionID, req, host)

	case "inspect_dismiss":
		p.mu.Lock()
		if st, ok := p.sessions[normalizeSessionKey(sessionID)]; ok {
			st.inspectActive = false
			st.inspectCapture = nil
		}
		p.mu.Unlock()
		_ = p.publishPanelEvent(ctx, host, eventSurfaceInspectChanged, map[string]any{
			"sessionId":     sessionID,
			"inspectActive": false,
			"clearInspect":  true,
			"refresh":       true,
		})
		return pluginapi.WebSurfaceActionResponse{OK: true, Refresh: true}, nil

	case "open_devtools":
		_ = p.publishPanelEvent(ctx, host, eventSurfaceOpenDevTools, map[string]any{
			"sessionId": sessionID,
			"tabId":     strings.TrimSpace(req.ResourceID),
		})
		return pluginapi.WebSurfaceActionResponse{OK: true}, nil

	case "recover_crash":
		actResp, err := cli.Act(ctx, pluginapi.WebBrowserActRequest{
			TabID:         strings.TrimSpace(req.ResourceID),
			Action:        "reload",
			UserInitiated: true,
		})
		if err != nil {
			return pluginapi.WebSurfaceActionResponse{}, err
		}
		p.updateSessionWall(sessionID, nil)
		p.afterTabsMutated(ctx, host, sessionID, actResp.TabID, false)
		return pluginapi.WebSurfaceActionResponse{OK: true, Refresh: true, ActiveID: actResp.TabID}, nil

	case "new_blank_tab":
		_ = p.publishPanelEvent(ctx, host, eventSurfaceUpdated, map[string]any{
			"sessionId":        sessionID,
			"startNewBlankTab": true,
		})
		return pluginapi.WebSurfaceActionResponse{OK: true}, nil

	case "open_external":
		targetURL := firstNonEmpty(req.Params["url"], p.resolveTabURL(ctx, host, sessionID, req.ResourceID))
		if !pluginapi.IsSafeHTTPURL(targetURL) {
			return pluginapi.WebSurfaceActionResponse{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "only http/https URLs can be opened externally")
		}
		return pluginapi.WebSurfaceActionResponse{OK: true, OpenURL: targetURL}, nil

	case "stop_takeover":
		removed := p.clearTurnBlockedApprovals(sessionID)
		p.notifyClearedApprovals(ctx, host, sessionID, removed, false)
		_ = p.publishPanelEvent(ctx, host, eventSurfaceStopTakeover, map[string]any{
			"sessionId": sessionID,
			"reason":    "user_stop",
			"refresh":   true,
		})
		return pluginapi.WebSurfaceActionResponse{OK: true, Refresh: true}, nil

	case "open_settings":
		p.refreshSettingsCache(ctx, host, false)
		_ = p.publishPanelEvent(ctx, host, eventSurfaceOpenSettings, map[string]any{
			"section": "browser",
		})
		return pluginapi.WebSurfaceActionResponse{OK: true}, nil

	default:
		return pluginapi.WebSurfaceActionResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unsupported web_surface action")
	}
}

func (p *browserPlugin) handleApproveOriginAction(
	ctx context.Context,
	sessionID string,
	req pluginapi.WebSurfaceActionRequest,
	host *pluginsdk.Host,
) (pluginapi.WebSurfaceActionResponse, error) {
	approvalID := firstNonEmpty(req.Params["approvalId"], req.ResourceID)
	origin := firstNonEmpty(req.Params["origin"], req.Text)
	kind := strings.ToLower(strings.TrimSpace(req.Params["kind"]))
	always := strings.EqualFold(strings.TrimSpace(req.Params["always"]), "true")
	openURL := strings.TrimSpace(req.Params["url"])

	p.mu.Lock()
	st := p.getOrCreateSessionLocked(sessionID)
	var title, subject string
	if approvalID != "" {
		subject = st.pendingSubjects[approvalID]
		for _, item := range st.pendingApprovals {
			if item.ApprovalID == approvalID {
				origin = firstNonEmpty(origin, item.Origin)
				kind = firstNonEmpty(kind, strings.ToLower(strings.TrimSpace(item.Kind)))
				title = item.Title
				if !item.AllowAlways {
					always = false
				}
				break
			}
		}
	}
	if isCloudMetadataURL(origin) {
		always = false
	}

	// 按 kind 精确隔离授权集合：eval 仅写 approvedEvalOrigins，local_file 仅写 approvedFiles，
	// 其余导航仅放行有效 http(s) origin 或本地 .html，绝不把空白页/非法协议写入白名单。
	switch kind {
	case "eval":
		if _, normOrigin, _, ok := normalizeOrigin(origin); ok {
			st.approvedEvalOrigins[normOrigin] = true
		} else if parsed, err := classifyTarget(origin); err == nil && parsed.kind == targetLocalHTML {
			st.approvedEvalOrigins[parsed.normalizedURL] = true
		}
	case "local_file":
		if parsed, err := classifyTarget(origin); err == nil && parsed.kind == targetLocalHTML {
			st.approvedFiles[parsed.normalizedURL] = true
		}
	default:
		if kind == "" {
			kind = "navigation"
		}
		if _, normOrigin, _, ok := normalizeOrigin(origin); ok {
			st.approvedOrigins[normOrigin] = true
		} else if parsed, err := classifyTarget(origin); err == nil && parsed.kind == targetLocalHTML {
			kind = "local_file"
			st.approvedFiles[parsed.normalizedURL] = true
		}
	}
	p.mu.Unlock()

	p.clearPendingApprovalByIDOrOrigin(sessionID, approvalID, kind, origin)
	activeID := ""
	if openURL != "" && kind != "eval" && host != nil {
		if openResp, err := host.WebBrowser().WithSession(sessionID).Open(ctx, pluginapi.WebBrowserOpenRequest{
			SessionID: sessionID,
			URL:       openURL,
			FromAgent: false,
		}); err == nil && !openResp.Denied {
			activeID = openResp.Tab.ID
			p.clearPendingApprovalsForTargets(sessionID, kind, openURL, openResp.Tab.URL)
			p.afterTabsMutated(ctx, host, sessionID, activeID, false)
		}
	}
	_ = p.publishPanelEvent(ctx, host, eventSurfaceApprovalResolved, map[string]any{
		"sessionId":  sessionID,
		"approvalId": approvalID,
		"origin":     origin,
		"kind":       kind,
		"title":      title,
		"subject":    subject,
		"always":     always,
		"approved":   true,
		"refresh":    true,
	})
	return pluginapi.WebSurfaceActionResponse{OK: true, Refresh: true, ActiveID: activeID}, nil
}

func (p *browserPlugin) findPendingApprovalMeta(sessionID, approvalID string) (pluginapi.WebSurfaceApprovalView, string, bool) {
	if approvalID == "" {
		return pluginapi.WebSurfaceApprovalView{}, "", false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.sessions[normalizeSessionKey(sessionID)]
	if st == nil {
		return pluginapi.WebSurfaceApprovalView{}, "", false
	}
	for _, item := range st.pendingApprovals {
		if item.ApprovalID == approvalID {
			return item, st.pendingSubjects[approvalID], true
		}
	}
	return pluginapi.WebSurfaceApprovalView{}, "", false
}

func (p *browserPlugin) handleToggleBookmarkAction(
	ctx context.Context,
	sessionID string,
	req pluginapi.WebSurfaceActionRequest,
	host *pluginsdk.Host,
) (pluginapi.WebSurfaceActionResponse, error) {
	targetURL := firstNonEmpty(req.Params["url"], p.resolveTabURL(ctx, host, sessionID, req.ResourceID))
	if !pluginapi.IsSafeHTTPURL(targetURL) {
		return pluginapi.WebSurfaceActionResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "bookmark requires valid http/https URL")
	}
	title := firstNonEmpty(req.Params["title"], targetURL)

	curSettings := p.loadCachedSettings(ctx, host)
	existingKey := ""
	for _, bm := range curSettings.Bookmarks {
		if strings.EqualFold(strings.TrimSpace(bm.URL), targetURL) {
			existingKey = firstNonEmpty(bm.ID, bm.URL)
			break
		}
	}

	var (
		resp pluginapi.WebBrowserSettingsResponse
		err  error
	)
	if existingKey != "" {
		resp, err = host.WebBrowser().Settings(ctx, pluginapi.WebBrowserSettingsRequest{
			Op:           "remove_bookmark",
			BookmarkKey:  existingKey,
			GestureToken: strings.TrimSpace(req.GestureToken),
		})
	} else {
		resp, err = host.WebBrowser().Settings(ctx, pluginapi.WebBrowserSettingsRequest{
			Op: "add_bookmark",
			Bookmark: &pluginapi.BrowserBookmarkView{
				Title: sanitizeSingleLine(title, pluginapi.MaxViewShortTextRunes),
				URL:   targetURL,
			},
			GestureToken: strings.TrimSpace(req.GestureToken),
		})
	}
	if err != nil {
		return pluginapi.WebSurfaceActionResponse{}, err
	}
	p.cacheSettings(resp.Settings)
	_ = p.publishPanelEvent(ctx, host, eventSurfaceSettingsUpdated, map[string]any{"refresh": true})
	return pluginapi.WebSurfaceActionResponse{OK: true, Refresh: true}, nil
}

func (p *browserPlugin) handleInspectSendAction(
	ctx context.Context,
	sessionID string,
	req pluginapi.WebSurfaceActionRequest,
	host *pluginsdk.Host,
) (pluginapi.WebSurfaceActionResponse, error) {
	var capView *pluginapi.BrowserInspectCaptureView
	p.mu.Lock()
	if st, ok := p.sessions[normalizeSessionKey(sessionID)]; ok && st.inspectCapture != nil {
		cp := *st.inspectCapture
		capView = &cp
	}
	p.mu.Unlock()

	if fromParams := captureFromParams(req.ResourceID, req.Params); fromParams != nil {
		capView = fromParams
	}
	if capView == nil {
		return pluginapi.WebSurfaceActionResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "no inspected element available")
	}

	draft := formatInspectPrompt(capView)
	var attachRefs []string
	if ref := strings.TrimSpace(capView.MediaRef); pluginapi.IsSafeMediaRef(ref) {
		attachRefs = append(attachRefs, ref)
	} else if strings.EqualFold(strings.TrimSpace(req.Params["captureScreenshot"]), "true") && host != nil {
		if shot, err := host.WebBrowser().WithSession(sessionID).Screenshot(ctx, pluginapi.WebBrowserScreenshotRequest{
			TabID: firstNonEmpty(capView.TabID, req.ResourceID),
		}); err == nil && pluginapi.IsSafeMediaRef(shot.MediaRef) {
			attachRefs = append(attachRefs, shot.MediaRef)
		}
	}

	p.mu.Lock()
	if st, ok := p.sessions[normalizeSessionKey(sessionID)]; ok {
		st.inspectActive = false
		st.inspectCapture = nil
	}
	p.mu.Unlock()
	_ = p.publishPanelEvent(ctx, host, eventSurfaceInspectChanged, map[string]any{
		"sessionId":     sessionID,
		"inspectActive": false,
		"clearInspect":  true,
		"refresh":       true,
	})
	txt := textsForLocale(p.currentLocale(host))
	return pluginapi.WebSurfaceActionResponse{
		OK:              true,
		Message:         txt.msgInspectSent,
		Refresh:         true,
		DraftText:       draft,
		AppendDraft:     true,
		AttachMediaRefs: attachRefs,
	}, nil
}

func (p *browserPlugin) checkMountSeq(surfaceID string, reqSeq uint64) error {
	if reqSeq == 0 {
		return nil
	}
	p.mu.Lock()
	curSeq := p.mountedPanels[surfaceID].mountSeq
	p.mu.Unlock()
	if curSeq > 0 && reqSeq < curSeq {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "stale mountSeq")
	}
	return nil
}

func (p *browserPlugin) toggleSessionInspect(sessionID, explicit string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.getOrCreateSessionLocked(sessionID)
	switch strings.ToLower(strings.TrimSpace(explicit)) {
	case "true", "1", "on":
		st.inspectActive = true
	case "false", "0", "off":
		st.inspectActive = false
	default:
		st.inspectActive = !st.inspectActive
	}
	if !st.inspectActive {
		st.inspectCapture = nil
	}
	return st.inspectActive
}

func (p *browserPlugin) openBrowserPanelWithGesture(ctx context.Context, host *pluginsdk.Host, gestureToken string) error {
	if host == nil || strings.TrimSpace(gestureToken) == "" {
		return nil
	}
	return host.HostAction(ctx, uischema.HostAction{
		Kind:         uischema.HostActionOpenPanel,
		Target:       PanelSlotID,
		GestureToken: strings.TrimSpace(gestureToken),
	})
}

func captureFromParams(tabID string, params map[string]string) *pluginapi.BrowserInspectCaptureView {
	if len(params) == 0 {
		return nil
	}
	selector := strings.TrimSpace(params["selector"])
	if selector == "" {
		return nil
	}
	var styles map[string]string
	if rawStyles := strings.TrimSpace(params["styles"]); rawStyles != "" {
		_ = json.Unmarshal([]byte(rawStyles), &styles)
	}
	return &pluginapi.BrowserInspectCaptureView{
		TabID:     strings.TrimSpace(firstNonEmpty(params["tabId"], tabID)),
		URL:       strings.TrimSpace(params["url"]),
		Title:     strings.TrimSpace(params["title"]),
		Selector:  selector,
		Tag:       strings.TrimSpace(params["tag"]),
		Text:      strings.TrimSpace(params["text"]),
		OuterHTML: strings.TrimSpace(params["outerHtml"]),
		Styles:    styles,
		MediaRef:  strings.TrimSpace(params["mediaRef"]),
	}
}
