// capext_web_browser.go 实现 capext.WebHost 的 web.browser（CapBrowser）全部 7 项受控能力操作、
// 跨源跳转审批守卫、Agent 独占锁与批量动作流水线，以及受控浏览器 web_surface.* 宿主控制事件桥接。
package shell

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	chattools "plume/internal/app/chat/tools"
	deskweb "plume/internal/app/desktop/bridge/web"
	"plume/internal/app/shell/turnhost"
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
	mgr := svc.BrowserManager()
	poolSID, actor := mgr.ResolveActor(sid, req.AgentID, req.AgentLabel)
	target, err := deskweb.ResolveTarget(req.URL, deskweb.PolicyOptions{CWD: h.app.resolveWebSessionCWD(poolSID), DataDir: h.dataDir})
	if err != nil {
		return pluginapi.WebBrowserOpenResponse{}, mapWebHostErr(err)
	}
	if target.Kind == deskweb.TargetLocalHTML {
		mgr.ApproveFile(poolSID, target.LocalPath)
	} else {
		mgr.ApproveOrigin(poolSID, target.URL)
	}
	panelSurfID := h.panelSurfaceID(lease.PluginID, webbrowser.PanelSlotID)
	if req.FromAgent {
		h.app.stopBrowserInspectForAgent(mgr, poolSID)
		mgr.MarkTurnUsingBrowser(poolSID)
	}
	prep, err := mgr.PrepareOpenTabForActor(toDeskWebLease(lease), poolSID, panelSurfID, actor, target, req.NewTab, req.FromAgent)
	if err != nil {
		return pluginapi.WebBrowserOpenResponse{}, mapWebHostErr(err)
	}
	keepThinking := false
	if req.FromAgent {
		releaseGate, err := mgr.AcquireTabOp(ctx, poolSID, prep.Info.ID, actor, "打开页面", 1, 1, true)
		if err != nil {
			return pluginapi.WebBrowserOpenResponse{}, mapWebHostErr(err)
		}
		defer releaseGate()
		defer func() {
			if keepThinking {
				mgr.SetTabAgentThinking(poolSID, prep.Info.ID, actor)
			} else {
				mgr.ReleaseTabAgentLock(poolSID, prep.Info.ID, actor.ID, "open_done")
			}
		}()
		if h.app != nil && h.app.RT != nil {
			h.app.RT.PostUI(func() { h.app.revealBrowserPanelPolite(poolSID) })
		}
	}
	info, handle, err := mgr.CompleteOpenTab(ctx, prep)
	if err != nil {
		return pluginapi.WebBrowserOpenResponse{}, mapWebHostErr(err)
	}
	if req.Viewport != nil {
		info, err = mgr.UpdateViewportForActor(ctx, poolSID, actor, info.ID, toDeskViewport(*req.Viewport), req.FromAgent)
		if err != nil {
			return pluginapi.WebBrowserOpenResponse{}, mapWebHostErr(err)
		}
	}
	snap, err := mgr.WaitStable(ctx, handle, webWaitStableLimit)
	if !req.FromAgent {
		return toAPIBrowserOpenResp(info, handle, snap), nil
	}
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return pluginapi.WebBrowserOpenResponse{}, mapWebHostErr(err)
	}
	landedURL := cmp.Or(strings.TrimSpace(snap.URL), strings.TrimSpace(handle.URL()), info.URL)
	if target.Kind == deskweb.TargetHTTP && landedURL != "" {
		allowed, reason := deskweb.CheckAgentNavigation(target.URL, landedURL, func(origin string) bool {
			return mgr.IsOriginApproved(poolSID, origin)
		})
		if !allowed {
			tab := toAPIBrowserTab(info, handle)
			tab.URL = landedURL
			tab.Title = cmp.Or(strings.TrimSpace(snap.Title), tab.Title)
			return pluginapi.WebBrowserOpenResponse{Tab: tab, Denied: true, DenyReason: reason}, nil
		}
	}
	out := toAPIBrowserOpenResp(info, handle, snap)
	if out.Tab.LastPopupLogin != nil {
		mgr.ClearPopupLoginResult(poolSID, info.ID)
	}
	keepThinking = out.Wall == nil
	return out, nil
}

func (h *capextWebHost) BrowserAct(ctx context.Context, _ capext.WebLease, req pluginapi.WebBrowserActRequest) (pluginapi.WebBrowserActResponse, error) {
	svc := h.service()
	if svc == nil {
		return pluginapi.WebBrowserActResponse{}, capext.ErrWebHostClosed
	}
	mgr := svc.BrowserManager()
	sid := h.resolveBrowserSession(ctx, mgr, req.TabID)
	poolSID, actor := mgr.ResolveActor(sid, req.AgentID, req.AgentLabel)
	if req.UserInitiated {
		info, handle, err := mgr.UserNavigate(ctx, poolSID, req.TabID, req.Action)
		if err != nil {
			return pluginapi.WebBrowserActResponse{}, mapWebHostErr(err)
		}
		return pluginapi.WebBrowserActResponse{
			TabID: info.ID, URL: cmp.Or(handle.URL(), info.URL), Title: cmp.Or(handle.Title(), info.Title),
			Action: req.Action, OK: true, CompletedSteps: 1, TotalSteps: 1,
		}, nil
	}
	isSingleRead := len(req.Steps) == 0 && req.Action == "read"
	info, handle, err := mgr.ResolveHandleForActor(ctx, poolSID, actor, req.TabID, !isSingleRead)
	if err != nil {
		return pluginapi.WebBrowserActResponse{}, mapWebHostErr(err)
	}
	curURL := cmp.Or(strings.TrimSpace(handle.URL()), info.URL)
	if siteKey, ok := mgr.CheckPageApproved(poolSID, curURL, info.LocalPath); !ok {
		// 因为 CheckPageApproved 返回的是规范站点键而非可读原因，所以必须先转换为面向用户的阻断说明再写入 Message。
		msg, respURL := "当前页面尚未完成导航或仍是空白页，请先打开目标网址并等待加载完成后再重试。", ""
		if _, origin, _, isHTTP := deskweb.NormalizeOrigin(cmp.Or(siteKey, curURL)); isHTTP {
			msg, respURL = "目标站点 "+origin+" 尚未获批，请先通过 browser_open 或在面板批准后再继续。", curURL
		} else if lower := strings.ToLower(curURL); strings.TrimSpace(info.LocalPath) != "" ||
			strings.HasPrefix(lower, "file://") || strings.HasPrefix(lower, deskweb.LocalScheme+"://") {
			msg, respURL = "当前本地页面尚未获批，请先通过 browser_open 审批后再继续。", curURL
		}
		return pluginapi.WebBrowserActResponse{
			TabID: info.ID, URL: respURL, Title: cmp.Or(handle.Title(), info.Title),
			Action: req.Action, Denied: true, Message: msg,
		}, nil
	}
	if isSingleRead {
		releaseGate, gErr := mgr.AcquireTabOp(ctx, poolSID, info.ID, actor, "读取页面", 1, 1, false)
		if gErr != nil {
			return pluginapi.WebBrowserActResponse{}, mapWebHostErr(gErr)
		}
		defer releaseGate()
		snap, rErr := handle.ReadSnapshot(ctx, deskweb.PageReadRequest{Selector: req.Selector, Offset: req.Offset, MaxChars: req.MaxChars})
		if rErr != nil {
			return pluginapi.WebBrowserActResponse{}, mapWebHostErr(rErr)
		}
		page := toAPIBrowserOpenResp(info, handle, snap)
		if page.Tab.LastPopupLogin != nil {
			mgr.ClearPopupLoginResult(poolSID, info.ID)
		}
		return pluginapi.WebBrowserActResponse{
			TabID: info.ID, URL: page.Tab.URL, Title: page.Tab.Title, Action: "read", OK: true, Dialogs: page.Dialogs, Page: &page,
		}, nil
	}
	steps := []pluginapi.WebBrowserActRequest{req}
	if len(req.Steps) > 0 {
		steps = req.Steps
	}
	h.app.stopBrowserInspectForAgent(mgr, poolSID)
	mgr.MarkTurnUsingBrowser(poolSID)
	firstLbl := deskweb.DescribeActLabel(toDeskActRequest(steps[0]))
	releaseGate, err := mgr.AcquireTabOp(ctx, poolSID, info.ID, actor, firstLbl, 1, len(steps), true)
	if err != nil {
		return pluginapi.WebBrowserActResponse{}, mapWebHostErr(err)
	}
	defer releaseGate()
	keepThinking := false
	defer func() {
		if keepThinking {
			mgr.SetTabAgentThinking(poolSID, info.ID, actor)
		} else {
			mgr.ReleaseTabAgentLock(poolSID, info.ID, actor.ID, "act_done")
		}
	}()
	if h.app != nil && h.app.RT != nil {
		h.app.RT.PostUI(func() { h.app.revealBrowserPanelPolite(poolSID) })
	}
	resp, completedAll, stepErr := turnhost.RunBrowserActSteps(ctx, mgr, poolSID, actor, info, handle, steps, toDeskActRequest, toAPIDialogs, buildActFailResp)
	if stepErr != nil {
		return pluginapi.WebBrowserActResponse{}, mapWebHostErr(stepErr)
	}
	if !completedAll {
		return resp, nil
	}
	if req.Read {
		if snap, rErr := handle.ReadSnapshot(ctx, deskweb.PageReadRequest{Selector: req.Selector, Offset: req.Offset, MaxChars: req.MaxChars}); rErr == nil {
			page := toAPIBrowserOpenResp(info, handle, snap)
			if page.Tab.LastPopupLogin != nil {
				mgr.ClearPopupLoginResult(poolSID, info.ID)
			}
			resp.Page = &page
			keepThinking = page.Wall == nil
			return resp, nil
		}
	}
	keepThinking = true
	return resp, nil
}

func (h *capextWebHost) BrowserTabs(ctx context.Context, lease capext.WebLease, req pluginapi.WebBrowserTabsRequest) (pluginapi.WebBrowserTabsResponse, error) {
	svc := h.service()
	if svc == nil {
		return pluginapi.WebBrowserTabsResponse{}, capext.ErrWebHostClosed
	}
	mgr := svc.BrowserManager()
	sid := h.activeSessionID(cmp.Or(req.SessionID, capext.WebSessionIDFromContext(ctx)))
	poolSID, actor := mgr.ResolveActor(sid, req.AgentID, req.AgentLabel)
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
		mgr.ApproveOrigin(poolSID, target.URL)
		panelSurfID := h.panelSurfaceID(lease.PluginID, webbrowser.PanelSlotID)
		if _, _, err := mgr.OpenTabWithLease(ctx, toDeskWebLease(lease), poolSID, panelSurfID, target, true, req.FromAgent); err != nil {
			return pluginapi.WebBrowserTabsResponse{}, mapWebHostErr(err)
		}
	case "switch":
		if _, err := mgr.SwitchTabForActor(poolSID, actor, req.TabID, req.FromAgent); err != nil {
			return pluginapi.WebBrowserTabsResponse{}, mapWebHostErr(err)
		}
	case "close":
		if err := mgr.CloseTab(poolSID, req.TabID); err != nil {
			return pluginapi.WebBrowserTabsResponse{}, mapWebHostErr(err)
		}
		closedID = req.TabID
		h.app.cancelWebInspectPoller(poolSID)
	case "clear_session":
		h.app.cancelWebInspectPoller(sid)
		mgr.OnSessionDeleted(sid)
	}
	rawTabs := mgr.ListTabs(poolSID)
	tabs := make([]pluginapi.BrowserTabView, 0, len(rawTabs))
	var active *pluginapi.BrowserTabView
	for _, info := range rawTabs {
		tv := toAPIBrowserTab(info, mgr.HandleByID(poolSID, info.ID))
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
		Tabs: tabs, ActiveTab: active, ClosedID: closedID, MaxTabs: deskweb.MaxTabsPerSession, AgentLock: turnhost.ToAPIAgentLock(mgr.AgentLock(poolSID)),
	}, nil
}

func toDeskViewport(vp pluginapi.BrowserViewportSpec) deskweb.ViewportSpec {
	return deskweb.ViewportSpec{Preset: deskweb.ViewportPreset(vp.Preset), Width: vp.Width, Height: vp.Height, Zoom: vp.Zoom}
}

func (h *capextWebHost) BrowserViewport(ctx context.Context, _ capext.WebLease, req pluginapi.WebBrowserViewportRequest) (pluginapi.BrowserTabView, error) {
	svc := h.service()
	if svc == nil {
		return pluginapi.BrowserTabView{}, capext.ErrWebHostClosed
	}
	mgr := svc.BrowserManager()
	sid := h.resolveBrowserSession(ctx, mgr, req.TabID)
	poolSID, actor := mgr.ResolveActor(sid, req.AgentID, req.AgentLabel)
	info, err := mgr.UpdateViewportForActor(ctx, poolSID, actor, req.TabID, toDeskViewport(req.Viewport), req.FromAgent)
	if err != nil {
		return pluginapi.BrowserTabView{}, mapWebHostErr(err)
	}
	return toAPIBrowserTab(info, mgr.HandleByID(poolSID, info.ID)), nil
}

func (h *capextWebHost) BrowserScreenshot(ctx context.Context, _ capext.WebLease, req pluginapi.WebBrowserScreenshotRequest) (pluginapi.WebBrowserScreenshotResponse, error) {
	svc := h.service()
	if svc == nil {
		return pluginapi.WebBrowserScreenshotResponse{}, capext.ErrWebHostClosed
	}
	mgr := svc.BrowserManager()
	sid := h.resolveBrowserSession(ctx, mgr, req.TabID)
	poolSID, actor := mgr.ResolveActor(sid, req.AgentID, req.AgentLabel)
	info, handle, err := mgr.ResolveHandleForActor(ctx, poolSID, actor, req.TabID, false)
	if err != nil {
		return pluginapi.WebBrowserScreenshotResponse{}, mapWebHostErr(err)
	}
	releaseGate, err := mgr.AcquireTabOp(ctx, poolSID, info.ID, actor, "截图", 1, 1, false)
	if err != nil {
		return pluginapi.WebBrowserScreenshotResponse{}, mapWebHostErr(err)
	}
	defer releaseGate()
	shot, err := handle.Screenshot(ctx)
	if err != nil {
		return pluginapi.WebBrowserScreenshotResponse{}, mapWebHostErr(err)
	}
	ref, w, ht, err := h.savePNGMedia(ctx, poolSID, shot.PNG)
	if err != nil {
		return pluginapi.WebBrowserScreenshotResponse{}, err
	}
	var savedPath string
	if sp := strings.TrimSpace(req.SavePath); sp != "" {
		if h.app != nil && h.app.isWebSessionReadOnly(sid) {
			return pluginapi.WebBrowserScreenshotResponse{}, capext.ErrWebPermissionDenied
		}
		savedPath, err = turnhost.SaveBrowserScreenshotToFile(h.app.resolveWebSessionCWD(poolSID), sp, shot.PNG)
		if err != nil {
			return pluginapi.WebBrowserScreenshotResponse{}, mapWebHostErr(err)
		}
	}
	if shot.Width > 0 {
		w = shot.Width
	}
	if shot.Height > 0 {
		ht = shot.Height
	}
	return pluginapi.WebBrowserScreenshotResponse{
		TabID: info.ID, URL: cmp.Or(shot.URL, info.URL), Title: cmp.Or(shot.Title, info.Title),
		MediaRef: ref, SavedPath: savedPath, MIME: "image/png", Width: w, Height: ht, Bytes: int64(len(shot.PNG)),
	}, nil
}

func (h *capextWebHost) BrowserSettings(ctx context.Context, _ capext.WebLease, req pluginapi.WebBrowserSettingsRequest) (pluginapi.WebBrowserSettingsResponse, error) {
	svc := h.service()
	if svc == nil {
		return pluginapi.WebBrowserSettingsResponse{}, capext.ErrWebHostClosed
	}
	if req.Op == "update" && req.Settings == nil {
		return pluginapi.WebBrowserSettingsResponse{}, capext.ErrWebInvalidArgument
	}
	var spawn func(func())
	var lifeCtx func() context.Context
	if h.app != nil && h.app.RT != nil {
		spawn = h.app.RT.Spawn
		lifeCtx = func() context.Context { return h.app.RT.LifeCtx }
	}
	profiles, err := turnhost.ApplyBrowserSettingsMutation(ctx, svc, req, spawn, lifeCtx)
	if err != nil {
		return pluginapi.WebBrowserSettingsResponse{}, mapWebHostErr(err)
	}
	settings := svc.BrowserSettings().Get()
	settings.SearchEngine, settings.CustomSearchURL = settings.PluginSearchEngine()
	return pluginapi.WebBrowserSettingsResponse{Settings: toAPIBrowserSettings(settings, svc.ChromeSyncer().Status(), profiles)}, nil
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

func (a *app) handleBrowserSurfacePublishEvent(pluginID string, instanceGen uint64, surfaceID string, mountSeq uint64, topic string, payload json.RawMessage) {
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
		agents := mgr.ActiveAgentSessions(sid)
		mgr.ReleaseAgentLock(sid, cmp.Or(webPayloadStr(m, "reason"), "user_stop"))
		if a.turns != nil {
			a.callWebUISync(func() {
				stopped := map[string]struct{}{}
				if sid != "" {
					a.turns.StopSession(sid)
					stopped[sid] = struct{}{}
				}
				for _, ag := range agents {
					if ag.AgentID != "" {
						if _, ok := stopped[ag.AgentID]; !ok {
							a.turns.StopSession(ag.AgentID)
							stopped[ag.AgentID] = struct{}{}
						}
					}
				}
			})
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
			a.startWebInspectPoller(pluginID, instanceGen, surfaceID, mountSeq, sid, tabID)
		} else {
			a.cancelWebInspectPollerIfMatching(sid, pluginID, instanceGen, mountSeq)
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

func (a *app) startWebInspectPoller(pluginID string, instanceGen uint64, surfaceID string, mountSeq uint64, sid, tabID string) {
	if a == nil || a.RT == nil || a.pluginUIMgr == nil {
		return
	}
	pid := strings.TrimSpace(pluginID)
	targetSurf := a.webPanelSurfaceID(pid, cmp.Or(strings.TrimSpace(surfaceID), webbrowser.PanelSlotID))
	uiMgr := a.pluginUIMgr
	_, activeGen, activeSeq, _, hadActive := uiMgr.ActiveSurfaceIdentity(targetSurf)
	if mountSeq > 0 && (!hadActive || (activeSeq > 0 && activeSeq != mountSeq)) {
		return
	}
	initGen, initSeq := activeGen, cmp.Or(mountSeq, activeSeq)
	if instanceGen == 0 {
		if rt := a.pluginRT.Load(); rt != nil {
			instanceGen = rt.InstanceGen(pid)
		}
	}
	ctx, cancel := context.WithCancel(cmp.Or(a.RT.LifeCtx, context.Background()))
	entry := &webInspectPollerEntry{
		pluginID: pid, instanceGen: instanceGen, surfaceID: targetSurf, mountSeq: initSeq, tabID: strings.TrimSpace(tabID),
		cancel: cancel, done: make(chan struct{}),
	}
	if !a.bindWebInspectPoller(sid, entry) {
		return
	}
	webHostPtr, cancels := &a.webHost, &a.webInspectCancels
	lease := deskweb.Lease{PluginID: pid, InstanceGen: instanceGen}.Normalize()
	pollOnce := func() bool {
		svc := webHostPtr.Load()
		_, curGen, curSeq, _, active := uiMgr.ActiveSurfaceIdentity(targetSurf)
		if !a.hasEnabledPluginCapability(pluginID, pluginapi.CapBrowser) ||
			!turnhost.IsInspectPollerIdentityValid(svc, lease, targetSurf, initGen, initSeq, hadActive, curGen, curSeq, active) {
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
		params := turnhost.BuildInspectCaptureParams(capData, resolvedTab)
		rpcCtx, rpcCancel := context.WithTimeout(ctx, webPanelRPCTimeout)
		defer rpcCancel()
		instGen, mountSeq, _, idErr := uiMgr.WaitSurfaceIdentity(rpcCtx, pluginID, targetSurf)
		if idErr != nil {
			return true
		}
		if (initGen != "" && instGen != initGen) || (initSeq > 0 && mountSeq != initSeq) {
			return true
		}
		if curSeq := svc.CurrentSurfaceMountSeq(lease, targetSurf); curSeq > 0 && curSeq != mountSeq {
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
