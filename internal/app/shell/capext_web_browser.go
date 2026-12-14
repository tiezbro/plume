// capext_web_browser.go 实现 capext.WebHost 的 web.browser（CapBrowser）全部 7 项受控能力操作、
// 跨源跳转审批守卫、Agent 独占锁与批量动作流水线，以及受控浏览器 web_surface.* 宿主控制事件桥接。
package shell

import (
	"cmp"
	"context"
	"encoding/json"
	"log"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	chattools "plume/internal/app/chat/tools"
	deskweb "plume/internal/app/desktop/bridge/web"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	webbrowser "plume/internal/plugin/builtin/web/browser"
	"plume/internal/plugin/runtime/capext"
)

func (h *capextWebHost) resolveBrowserSession(ctx context.Context, mgr *deskweb.BrowserManager, tabID string) string {
	return mgr.ResolveSessionForTab(h.activeSessionID(capext.WebSessionIDFromContext(ctx)), tabID)
}

func (h *capextWebHost) BrowserOpen(ctx context.Context, lease capext.WebLease, req pluginapi.WebBrowserOpenRequest) (pluginapi.WebBrowserOpenResponse, error) {
	svc := h.service()
	if svc == nil {
		return pluginapi.WebBrowserOpenResponse{}, capext.ErrWebHostClosed
	}
	sid := h.activeSessionID(cmp.Or(req.SessionID, capext.WebSessionIDFromContext(ctx)))
	target, err := deskweb.ResolveTarget(req.URL, deskweb.PolicyOptions{CWD: h.app.resolveWebSessionCWD(sid), DataDir: h.dataDir})
	if err != nil {
		return pluginapi.WebBrowserOpenResponse{}, mapWebHostErr(err)
	}
	mgr := svc.BrowserManager()
	if target.Kind == deskweb.TargetLocalHTML {
		mgr.ApproveFile(sid, target.LocalPath)
	} else {
		mgr.ApproveOrigin(sid, target.URL)
	}
	if req.FromAgent {
		h.app.stopBrowserInspectForAgent(mgr, sid)
		mgr.MarkTurnUsingBrowser(sid)
		mgr.SetAgentLock(sid, "", "打开页面", 1, 1)
		defer mgr.ReleaseAgentLock(sid, "done")
	}
	panelSurfID := h.panelSurfaceID(lease.PluginID, webbrowser.PanelSlotID)
	info, handle, err := mgr.OpenTabWithLease(ctx, toDeskWebLease(lease), sid, panelSurfID, target, req.NewTab, req.FromAgent)
	if err != nil {
		return pluginapi.WebBrowserOpenResponse{}, mapWebHostErr(err)
	}
	snap, _ := mgr.WaitStable(ctx, handle, webWaitStableLimit)
	landedURL := cmp.Or(strings.TrimSpace(snap.URL), strings.TrimSpace(handle.URL()), info.URL)
	if req.FromAgent && target.Kind == deskweb.TargetHTTP && landedURL != "" {
		allowed, reason := deskweb.CheckAgentNavigation(target.URL, landedURL, func(origin string) bool {
			return mgr.IsOriginApproved(sid, origin)
		})
		if !allowed {
			tab := toAPIBrowserTab(info, handle)
			tab.URL = landedURL
			tab.Title = cmp.Or(strings.TrimSpace(snap.Title), tab.Title)
			return pluginapi.WebBrowserOpenResponse{Tab: tab, Denied: true, DenyReason: reason}, nil
		}
	}
	out := toAPIBrowserOpenResp(info, handle, snap)
	if req.FromAgent && out.Tab.LastPopupLogin != nil {
		mgr.ClearPopupLoginResult(sid, info.ID)
	}
	return out, nil
}

func (h *capextWebHost) BrowserAct(ctx context.Context, _ capext.WebLease, req pluginapi.WebBrowserActRequest) (pluginapi.WebBrowserActResponse, error) {
	svc := h.service()
	if svc == nil {
		return pluginapi.WebBrowserActResponse{}, capext.ErrWebHostClosed
	}
	mgr := svc.BrowserManager()
	sid := h.resolveBrowserSession(ctx, mgr, req.TabID)
	if req.UserInitiated {
		info, handle, err := mgr.UserNavigate(ctx, sid, req.TabID, req.Action)
		if err != nil {
			return pluginapi.WebBrowserActResponse{}, mapWebHostErr(err)
		}
		return pluginapi.WebBrowserActResponse{
			TabID: info.ID, URL: cmp.Or(handle.URL(), info.URL), Title: cmp.Or(handle.Title(), info.Title),
			Action: req.Action, OK: true, CompletedSteps: 1, TotalSteps: 1,
		}, nil
	}
	isSingleRead := len(req.Steps) == 0 && req.Action == "read"
	info, handle, err := mgr.ResolveHandle(ctx, sid, req.TabID, !isSingleRead)
	if err != nil {
		return pluginapi.WebBrowserActResponse{}, mapWebHostErr(err)
	}
	curURL := cmp.Or(strings.TrimSpace(handle.URL()), info.URL)
	if reason, ok := mgr.CheckPageApproved(sid, curURL, info.LocalPath); !ok {
		return pluginapi.WebBrowserActResponse{
			TabID: info.ID, URL: curURL, Title: cmp.Or(handle.Title(), info.Title),
			Action: req.Action, Denied: true, Message: reason,
		}, nil
	}
	if isSingleRead {
		snap, rErr := handle.ReadSnapshot(ctx, deskweb.PageReadRequest{Selector: req.Selector, Offset: req.Offset, MaxChars: req.MaxChars})
		if rErr != nil {
			return pluginapi.WebBrowserActResponse{}, mapWebHostErr(rErr)
		}
		page := toAPIBrowserOpenResp(info, handle, snap)
		if page.Tab.LastPopupLogin != nil {
			mgr.ClearPopupLoginResult(sid, info.ID)
		}
		return pluginapi.WebBrowserActResponse{
			TabID: info.ID, URL: page.Tab.URL, Title: page.Tab.Title, Action: "read", OK: true, Dialogs: page.Dialogs, Page: &page,
		}, nil
	}
	steps := []pluginapi.WebBrowserActRequest{req}
	if len(req.Steps) > 0 {
		steps = req.Steps
	}
	h.app.stopBrowserInspectForAgent(mgr, sid)
	mgr.MarkTurnUsingBrowser(sid)
	defer mgr.ReleaseAgentLock(sid, "done")
	var dialogs []deskweb.DialogRecord
	var lastOut deskweb.ActOutcome
	for i, step := range steps {
		actReq := toDeskActRequest(step)
		mgr.SetAgentLock(sid, info.ID, deskweb.DescribeActLabel(actReq), i+1, len(steps))
		beforeURL := cmp.Or(strings.TrimSpace(handle.URL()), info.URL)
		var out deskweb.ActOutcome
		var sErr error
		if actReq.Action == "reload" {
			if cp, ok := handle.(interface {
				IsCrashed() bool
				RecoverCrash()
			}); ok && cp.IsCrashed() {
				cp.RecoverCrash()
				out = deskweb.ActOutcome{OK: true, Message: "recovered"}
			} else {
				out, sErr = handle.Act(ctx, actReq)
			}
		} else if actReq.Action == "wait_for" {
			out, sErr = deskweb.RunWaitForCondition(ctx, handle, actReq)
		} else {
			out, sErr = handle.Act(ctx, actReq)
		}
		if sErr != nil {
			return pluginapi.WebBrowserActResponse{}, mapWebHostErr(sErr)
		}
		dialogs = deskweb.MergeDialogs(dialogs, out.Dialogs)
		lastOut = out
		if !out.OK {
			return buildActFailResp(info, handle, step.Action, out, i, len(steps), dialogs), nil
		}
		navSnap, _, navErr := deskweb.SettleNavigationAfterAct(ctx, mgr, handle, actReq.Action, beforeURL, out.MayNavigate)
		afterURL := cmp.Or(strings.TrimSpace(navSnap.URL), strings.TrimSpace(handle.URL()))
		if navErr == nil && afterURL != "" && afterURL != beforeURL {
			mgr.ClearPopupLoginResult(sid, info.ID)
			info.LastPopupLogin = nil
		}
		if navErr == nil && afterURL != "" {
			if allowed, reason := deskweb.CheckAgentNavigation(beforeURL, afterURL, func(o string) bool { return mgr.IsOriginApproved(sid, o) }); !allowed {
				return pluginapi.WebBrowserActResponse{
					TabID: info.ID, URL: afterURL, Title: cmp.Or(handle.Title(), info.Title),
					Action: step.Action, Denied: true, Message: reason, CompletedSteps: i + 1, TotalSteps: len(steps), Dialogs: toAPIDialogs(dialogs),
				}, nil
			}
		}
		if i+1 < len(steps) {
			if pErr := deskweb.PaceBatchVisualStep(ctx, handle, step.Action, steps[i+1].Action); pErr != nil {
				return pluginapi.WebBrowserActResponse{}, mapWebHostErr(pErr)
			}
		}
	}
	resp := pluginapi.WebBrowserActResponse{
		TabID: info.ID, URL: cmp.Or(handle.URL(), info.URL), Title: cmp.Or(handle.Title(), info.Title),
		Action: steps[len(steps)-1].Action, OK: true, Message: lastOut.Message, TargetText: lastOut.TargetText,
		CompletedSteps: len(steps), TotalSteps: len(steps), Dialogs: toAPIDialogs(dialogs),
	}
	if lastOut.Value != nil {
		if raw, mErr := json.Marshal(lastOut.Value); mErr == nil {
			resp.Value = raw
		}
	}
	if req.Read {
		if snap, rErr := handle.ReadSnapshot(ctx, deskweb.PageReadRequest{Selector: req.Selector, Offset: req.Offset, MaxChars: req.MaxChars}); rErr == nil {
			page := toAPIBrowserOpenResp(info, handle, snap)
			if page.Tab.LastPopupLogin != nil {
				mgr.ClearPopupLoginResult(sid, info.ID)
			}
			resp.Page = &page
		}
	}
	return resp, nil
}

func (h *capextWebHost) BrowserTabs(ctx context.Context, lease capext.WebLease, req pluginapi.WebBrowserTabsRequest) (pluginapi.WebBrowserTabsResponse, error) {
	svc := h.service()
	if svc == nil {
		return pluginapi.WebBrowserTabsResponse{}, capext.ErrWebHostClosed
	}
	mgr := svc.BrowserManager()
	sid := h.activeSessionID(cmp.Or(req.SessionID, capext.WebSessionIDFromContext(ctx)))
	var closedID string
	switch req.Op {
	case "new":
		home := svc.BrowserSettings().Get().SearchURL("")
		if !pluginapi.IsSafeHTTPURL(home) {
			home = "https://www.bing.com"
		}
		target, err := deskweb.ResolveTarget(home, deskweb.PolicyOptions{DataDir: h.dataDir})
		if err != nil {
			return pluginapi.WebBrowserTabsResponse{}, mapWebHostErr(err)
		}
		mgr.ApproveOrigin(sid, target.URL)
		panelSurfID := h.panelSurfaceID(lease.PluginID, webbrowser.PanelSlotID)
		if _, _, err := mgr.OpenTabWithLease(ctx, toDeskWebLease(lease), sid, panelSurfID, target, true, req.FromAgent); err != nil {
			return pluginapi.WebBrowserTabsResponse{}, mapWebHostErr(err)
		}
	case "switch":
		if _, err := mgr.SwitchTab(sid, req.TabID, req.FromAgent); err != nil {
			return pluginapi.WebBrowserTabsResponse{}, mapWebHostErr(err)
		}
	case "close":
		if err := mgr.CloseTab(sid, req.TabID); err != nil {
			return pluginapi.WebBrowserTabsResponse{}, mapWebHostErr(err)
		}
		closedID = req.TabID
		h.app.cancelWebInspectPoller(sid)
	case "clear_session":
		h.app.cancelWebInspectPoller(sid)
		mgr.OnSessionDeleted(sid)
	}
	rawTabs := mgr.ListTabs(sid)
	tabs := make([]pluginapi.BrowserTabView, 0, len(rawTabs))
	var active *pluginapi.BrowserTabView
	for _, info := range rawTabs {
		tv := toAPIBrowserTab(info, mgr.HandleByID(sid, info.ID))
		tabs = append(tabs, tv)
		if (req.FromAgent && tv.ActiveForAgent) || (!req.FromAgent && tv.ActiveForUser) {
			cp := tv
			active = &cp
		}
	}
	if active == nil && len(tabs) > 0 {
		cp := tabs[0]
		active = &cp
	}
	return pluginapi.WebBrowserTabsResponse{
		Tabs: tabs, ActiveTab: active, ClosedID: closedID, MaxTabs: deskweb.MaxTabsPerSession, AgentLock: toAPIAgentLock(mgr.AgentLock(sid)),
	}, nil
}

func (h *capextWebHost) BrowserViewport(ctx context.Context, _ capext.WebLease, req pluginapi.WebBrowserViewportRequest) (pluginapi.BrowserTabView, error) {
	svc := h.service()
	if svc == nil {
		return pluginapi.BrowserTabView{}, capext.ErrWebHostClosed
	}
	mgr := svc.BrowserManager()
	sid := h.resolveBrowserSession(ctx, mgr, req.TabID)
	vp := deskweb.ViewportSpec{Preset: deskweb.ViewportPreset(req.Viewport.Preset), Width: req.Viewport.Width, Height: req.Viewport.Height, Zoom: req.Viewport.Zoom}
	info, err := mgr.UpdateViewport(ctx, sid, req.TabID, vp, req.FromAgent)
	if err != nil {
		return pluginapi.BrowserTabView{}, mapWebHostErr(err)
	}
	return toAPIBrowserTab(info, mgr.HandleByID(sid, info.ID)), nil
}

func (h *capextWebHost) BrowserScreenshot(ctx context.Context, _ capext.WebLease, req pluginapi.WebBrowserScreenshotRequest) (pluginapi.WebBrowserScreenshotResponse, error) {
	svc := h.service()
	if svc == nil {
		return pluginapi.WebBrowserScreenshotResponse{}, capext.ErrWebHostClosed
	}
	mgr := svc.BrowserManager()
	sid := h.resolveBrowserSession(ctx, mgr, req.TabID)
	info, handle, err := mgr.ResolveHandle(ctx, sid, req.TabID, false)
	if err != nil {
		return pluginapi.WebBrowserScreenshotResponse{}, mapWebHostErr(err)
	}
	shot, err := handle.Screenshot(ctx)
	if err != nil {
		return pluginapi.WebBrowserScreenshotResponse{}, mapWebHostErr(err)
	}
	ref, w, ht, err := h.savePNGMedia(ctx, sid, shot.PNG)
	if err != nil {
		return pluginapi.WebBrowserScreenshotResponse{}, err
	}
	if shot.Width > 0 {
		w = shot.Width
	}
	if shot.Height > 0 {
		ht = shot.Height
	}
	return pluginapi.WebBrowserScreenshotResponse{
		TabID: info.ID, URL: cmp.Or(shot.URL, info.URL), Title: cmp.Or(shot.Title, info.Title),
		MediaRef: ref, MIME: "image/png", Width: w, Height: ht, Bytes: int64(len(shot.PNG)),
	}, nil
}

func (h *capextWebHost) BrowserSettings(ctx context.Context, _ capext.WebLease, req pluginapi.WebBrowserSettingsRequest) (pluginapi.WebBrowserSettingsResponse, error) {
	svc := h.service()
	if svc == nil {
		return pluginapi.WebBrowserSettingsResponse{}, capext.ErrWebHostClosed
	}
	store := svc.BrowserSettings()
	var profiles []deskweb.ChromeProfileInfo
	switch req.Op {
	case "update":
		if req.Settings == nil {
			return pluginapi.WebBrowserSettingsResponse{}, capext.ErrWebInvalidArgument
		}
		in := req.Settings
		updated, err := store.Update(func(cur *deskweb.BrowserSettings) {
			cur.DefaultOpenLinks = in.DefaultOpenLinks
			if in.DefaultZoom > 0 {
				cur.DefaultZoom = in.DefaultZoom
			}
			if strings.TrimSpace(in.SearchEngine) != "" {
				cur.SearchEngine = strings.TrimSpace(in.SearchEngine)
			}
			cur.CustomSearchURL = strings.TrimSpace(in.CustomSearchURL)
			cur.ChromeCookieSync = in.ChromeCookieSync
			cur.ChromeSyncConfirmed = in.ChromeSyncConfirmed
			cur.ChromeProfile = strings.TrimSpace(in.ChromeProfile)
		})
		if err != nil {
			return pluginapi.WebBrowserSettingsResponse{}, mapWebHostErr(err)
		}
		if !updated.ChromeCookieSync || updated.ChromeSyncConfirmed {
			apply := svc.ChromeSyncer().RequestConfiguration(updated.ChromeCookieSync, updated.ChromeProfile)
			if h.app != nil && h.app.RT != nil {
				h.app.RT.Spawn(func() { _ = apply(cmp.Or(h.app.RT.LifeCtx, context.Background())) })
			}
		}
	case "add_bookmark":
		if req.Bookmark == nil {
			return pluginapi.WebBrowserSettingsResponse{}, capext.ErrWebInvalidArgument
		}
		if _, err := store.AddBookmark(req.Bookmark.Title, req.Bookmark.URL); err != nil {
			return pluginapi.WebBrowserSettingsResponse{}, mapWebHostErr(err)
		}
	case "remove_bookmark":
		if _, err := store.RemoveBookmark(req.BookmarkKey); err != nil {
			return pluginapi.WebBrowserSettingsResponse{}, mapWebHostErr(err)
		}
	case "sync_chrome":
		cur := store.Get()
		if err := svc.ChromeSyncer().RetryOrSync(ctx, svc.LifeCtx(), cur.ChromeCookieSync, cur.ChromeProfile); err != nil {
			return pluginapi.WebBrowserSettingsResponse{}, mapWebHostErr(err)
		}
	case "clear_site_data":
		if err := svc.ChromeSyncer().ClearSynced(); err != nil {
			return pluginapi.WebBrowserSettingsResponse{}, mapWebHostErr(err)
		}
		if drv, ok := svc.PageDriver().(interface{ ClearSiteData() error }); ok {
			if err := drv.ClearSiteData(); err != nil {
				return pluginapi.WebBrowserSettingsResponse{}, mapWebHostErr(err)
			}
		}
	case "list_profiles":
		var err error
		if profiles, err = deskweb.ListChromeProfiles(); err != nil {
			log.Printf("list chrome profiles warning: %v", err)
		}
	}
	return pluginapi.WebBrowserSettingsResponse{Settings: toAPIBrowserSettings(store.Get(), svc.ChromeSyncer().Status(), profiles)}, nil
}

func (h *capextWebHost) BrowserLinkRoute(ctx context.Context, lease capext.WebLease, req pluginapi.WebBrowserLinkRouteRequest) (pluginapi.WebBrowserLinkRouteResponse, error) {
	svc := h.service()
	if svc == nil {
		return pluginapi.WebBrowserLinkRouteResponse{}, capext.ErrWebHostClosed
	}
	scheme, isLocal, err := deskweb.ValidateOpenURLScheme(req.URL)
	if err != nil {
		return pluginapi.WebBrowserLinkRouteResponse{Route: "blocked", Scheme: scheme, Reason: err.Error(), Handled: true}, nil
	}
	if isLocal && req.ForceExternal {
		return pluginapi.WebBrowserLinkRouteResponse{Route: "blocked", Scheme: "file", Reason: "local file cannot open externally", Handled: true}, nil
	}
	if !isLocal && !deskweb.ShouldRouteExternalLinkInApp(req.URL, svc.BrowserSettings().Get(), req.ForceExternal) {
		return pluginapi.WebBrowserLinkRouteResponse{Route: "external", Scheme: scheme, Handled: false}, nil
	}
	sid := h.activeSessionID(capext.WebSessionIDFromContext(ctx))
	target, err := deskweb.ResolveTarget(req.URL, deskweb.PolicyOptions{CWD: h.app.resolveWebSessionCWD(sid), DataDir: h.dataDir})
	if err != nil {
		return pluginapi.WebBrowserLinkRouteResponse{Route: "blocked", Scheme: scheme, Reason: err.Error(), Handled: true}, nil
	}
	if target.Kind == deskweb.TargetLocalHTML {
		svc.BrowserManager().ApproveFile(sid, target.LocalPath)
	} else {
		svc.BrowserManager().ApproveOrigin(sid, target.URL)
	}
	panelSurfID := h.panelSurfaceID(lease.PluginID, webbrowser.PanelSlotID)
	info, handle, err := svc.BrowserManager().OpenTabWithLease(ctx, toDeskWebLease(lease), sid, panelSurfID, target, true, false)
	if err != nil {
		return pluginapi.WebBrowserLinkRouteResponse{}, mapWebHostErr(err)
	}
	if h.app != nil && h.app.RT != nil {
		// 因为 link.open 常在 UI 主线程同步触发，所以面板展开必须经异步 Dispatch 投递，严禁同步 CallUI 重入死锁。
		h.app.RT.Dispatch(func() { h.app.openBrowserPanel(sid) })
	}
	tv := toAPIBrowserTab(info, handle)
	return pluginapi.WebBrowserLinkRouteResponse{Route: "in_app", Scheme: scheme, Tab: &tv, Handled: true}, nil
}

func (a *app) handleBrowserSurfacePublishEvent(pluginID, surfaceID, topic string, payload json.RawMessage) {
	svc := a.webHost.Load()
	if svc == nil {
		return
	}
	m := webPayloadMap(payload)
	sid := webPayloadStr(m, "sessionId")
	if sid == "" && a.RT != nil {
		sid = strings.TrimSpace(a.RT.CurrentSessionID())
	}
	tabID := webPayloadStr(m, "tabId")
	mgr := svc.BrowserManager()

	switch topic {
	case "web_surface.approval_resolved":
		approved := webPayloadBool(m, "approved")
		if approved {
			var dataDir string
			if a.RT != nil && a.RT.Data != nil {
				dataDir = strings.TrimSpace(a.RT.Data.DataDir)
			}
			mgr.ApproveByKind(sid, webPayloadStr(m, "origin"), webPayloadStr(m, "kind"), deskweb.PolicyOptions{
				CWD: a.resolveWebSessionCWD(sid), DataDir: dataDir,
			})
		}
		if !webPayloadBool(m, "fromTool") {
			a.resolveBrowserPendingApproval(pluginID, sid, webPayloadStr(m, "subject"), webPayloadStr(m, "title"), approved, webPayloadBool(m, "always"))
		}
	case "web_surface.stop_takeover":
		mgr.ReleaseAgentLock(sid, cmp.Or(webPayloadStr(m, "reason"), "user_stop"))
		if sid != "" && a.turns != nil {
			a.callWebUISync(func() { a.turns.StopSession(sid) })
		}
	case "web_surface.turn_finished":
		mgr.OnTurnFinished(sid)
	case "web_surface.open_devtools":
		if h, _ := mgr.ResolveControlHandle(sid, tabID); h != nil {
			if dt, ok := h.(interface{ ToggleDevTools() }); ok && dt != nil {
				a.runWebControlUI(dt.ToggleDevTools)
			}
		}
	case "web_surface.open_settings":
		a.runWebControlUI(func() { a.OpenSettings(state.SecBrowser) })
	case "web_surface.stop_loading":
		if h, _ := mgr.ResolveControlHandle(sid, tabID); h != nil {
			if sl, ok := h.(interface{ StopLoading() }); ok && sl != nil {
				a.runWebControlUI(sl.StopLoading)
			}
		}
	case "web_surface.inspect_changed":
		active := webPayloadBool(m, "inspectActive")
		if h, _ := mgr.ResolveControlHandle(sid, tabID); h != nil {
			if im, ok := h.(interface{ SetInspectMode(bool) }); ok && im != nil {
				a.runWebControlUI(func() { im.SetInspectMode(active) })
			}
		}
		if active {
			a.startWebInspectPoller(pluginID, surfaceID, sid, tabID)
		} else {
			a.cancelWebInspectPoller(sid)
		}
	case "web_surface.updated":
		if webPayloadBool(m, "revealPanel") && a.RT != nil {
			startBlank := webPayloadBool(m, "startNewBlankTab")
			a.RT.Dispatch(func() { a.openBrowserPanel(sid) })
			if startBlank && !a.hasMountedPluginSurface(pluginID, surfaceID, webbrowser.PanelSlotID) {
				a.dispatchWebSurfaceActionAsync(pluginID, a.webPanelSurfaceID(pluginID, webbrowser.PanelSlotID), sid, pluginapi.WebSurfaceActionRequest{
					ActionID: "new_blank_tab",
				})
			}
		}
	}
}

func (a *app) stopBrowserInspectForAgent(mgr *deskweb.BrowserManager, sid string) {
	if a == nil {
		return
	}
	a.cancelWebInspectPoller(sid)
	if h, _ := mgr.ResolveControlHandle(sid, ""); h != nil {
		if im, ok := h.(interface{ SetInspectMode(bool) }); ok && im != nil {
			a.runWebControlUI(func() { im.SetInspectMode(false) })
		}
	}
}

func (a *app) resolveBrowserPendingApproval(pluginID, sid, subject, title string, approved, always bool) {
	if a == nil || sid == "" {
		return
	}
	pid, subj, ttl := strings.TrimSpace(pluginID), strings.TrimSpace(subject), strings.TrimSpace(title)
	a.callWebUISync(func() {
		var target *state.PendingApproval
		for _, pa := range a.AgentRuntime.Approvals {
			if pa == nil || pa.Req.SessionID != sid || (pid != "" && pa.Req.Plugin != pid) {
				continue
			}
			if subj != "" && strings.TrimSpace(pa.Req.Subject) == subj {
				target = pa
				break
			}
			if ttl != "" && strings.TrimSpace(pa.Req.Title) == ttl {
				target = pa
			}
		}
		if target == nil {
			return
		}
		dec := agent.DecisionDeny
		if approved {
			if always && target.Req.AllowAlways {
				dec = agent.DecisionAlwaysAllow
			} else {
				dec = agent.DecisionAllowOnce
			}
		}
		chattools.ResolveApprovalWithHost(&a.App, &a.chat.tools, target.Req.ID, dec)
	})
}

func (a *app) runWebControlUI(fn func()) {
	if fn == nil {
		return
	}
	if a != nil && a.RT != nil {
		a.RT.PostUI(fn)
		return
	}
	fn()
}

func (a *app) startWebInspectPoller(pluginID, surfaceID, sid, tabID string) {
	if a == nil || a.RT == nil || a.pluginUIMgr == nil {
		return
	}
	a.cancelWebInspectPoller(sid)
	parentCtx := cmp.Or(a.RT.LifeCtx, context.Background())
	ctx, cancel := context.WithCancel(parentCtx)
	entry := &webInspectPollerEntry{pluginID: strings.TrimSpace(pluginID), cancel: cancel, done: make(chan struct{})}
	if prev, loaded := a.webInspectCancels.Swap(sid, entry); loaded {
		if old, ok := prev.(*webInspectPollerEntry); ok && old != nil && old.cancel != nil {
			old.cancel()
		}
	}
	targetSurf := a.webPanelSurfaceID(pluginID, cmp.Or(strings.TrimSpace(surfaceID), webbrowser.PanelSlotID))
	uiMgr := a.pluginUIMgr
	webHostPtr := &a.webHost
	cancels := &a.webInspectCancels
	_, initGen, initSeq, _, _ := uiMgr.ActiveSurfaceIdentity(targetSurf)
	pollOnce := func() bool {
		if !a.hasEnabledPluginCapability(pluginID, pluginapi.CapBrowser) {
			return true
		}
		svc := webHostPtr.Load()
		if svc == nil {
			return true
		}
		mgr := svc.BrowserManager()
		if mgr == nil || len(mgr.ListTabs(sid)) == 0 {
			return true
		}
		if tid := strings.TrimSpace(tabID); tid != "" {
			if _, exists := mgr.TabInfoByID(sid, tid); !exists {
				return true
			}
		}
		h, resolvedTab := mgr.ResolveControlHandle(sid, tabID)
		if h == nil {
			return false
		}
		ip, ok := h.(interface {
			PopInspectCapture(context.Context) (*deskweb.InspectCapture, bool)
		})
		if !ok || ip == nil {
			return true
		}
		popCtx, popCancel := context.WithTimeout(ctx, webReadOnlyTimeout)
		capData, got := ip.PopInspectCapture(popCtx)
		popCancel()
		if !got || capData == nil || strings.TrimSpace(capData.Selector) == "" {
			return false
		}
		params := map[string]string{
			"tabId": resolvedTab, "url": capData.URL, "title": capData.Title,
			"selector": capData.Selector, "tag": capData.Tag, "text": capData.Text, "outerHtml": capData.OuterHTML,
		}
		if len(capData.Styles) > 0 {
			if rawStyles, err := json.Marshal(capData.Styles); err == nil {
				params["styles"] = string(rawStyles)
			}
		}
		rpcCtx, rpcCancel := context.WithTimeout(ctx, webPanelRPCTimeout)
		defer rpcCancel()
		instGen, mountSeq, _, idErr := uiMgr.WaitSurfaceIdentity(rpcCtx, pluginID, targetSurf)
		if idErr != nil {
			return true
		}
		if (initGen != "" && instGen != initGen) || (initSeq > 0 && mountSeq != initSeq) {
			return true
		}
		if curSeq := svc.CurrentSurfaceMountSeq(a.webLease(pluginID), targetSurf); curSeq > 0 && curSeq != mountSeq {
			return true
		}
		args, err := json.Marshal(pluginapi.WebSurfaceActionRequest{
			ActionID: "inspect_capture", ResourceID: resolvedTab, MountSeq: mountSeq, Params: params,
		})
		if err != nil {
			return true
		}
		if _, rpcErr := uiMgr.InvokeUIRPCSync(rpcCtx, pluginID, instGen, mountSeq, pluginapi.UIRPCRequest{
			SurfaceID: targetSurf, Method: pluginapi.WebSurfaceRPCAction, SessionID: sid, Args: args,
		}); rpcErr != nil {
			log.Printf("web inspect capture writeback %s error: %v", targetSurf, rpcErr)
		}
		return true
	}
	a.RT.Spawn(func() {
		defer func() {
			cancel()
			cancels.CompareAndDelete(sid, entry)
			close(entry.done)
		}()
		if pollOnce() {
			return
		}
		ticker := time.NewTicker(60 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if pollOnce() {
					return
				}
			}
		}
	})
}
