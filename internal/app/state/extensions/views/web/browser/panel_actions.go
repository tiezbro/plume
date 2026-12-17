// panel_actions.go 实现浏览器主面板的导航、书签、视口缩放、元素检视、跨源审批宿主手势确认、
// 崩溃恢复、接管停止及 web_surface.* 订阅事件派发（全部在 UI 主线程执行，零锁）。
package browser

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func (st *browserPanelState) navigate(op, resourceID string) {
	if st.disposed || st.isLocked() {
		return
	}
	if op == "reload" {
		if active := st.resolveActiveTab(); active != nil && active.Loading {
			op = "stop"
		}
	}
	resID := panelFirstNonEmpty(resourceID, st.activeResourceID())
	req := pluginapi.WebSurfaceNavigateRequest{
		ResourceID: resID,
		MountSeq:   st.mountSeq,
		Op:         op,
		NewTab:     op == "new_tab",
	}
	st.lastErr = ""
	st.callRPC(panelRPCNavigate, req, func(raw json.RawMessage, err error) {
		if err != nil {
			st.lastErr = err.Error()
			st.bumpPanel()
			return
		}
		var resp pluginapi.WebSurfaceActionResponse
		if panelDecodeJSON(raw, &resp) {
			if !resp.OK && strings.TrimSpace(resp.Message) != "" {
				st.lastErr = strings.TrimSpace(resp.Message)
			}
			if resp.ActiveID != "" {
				st.surfaceState.ActiveID = resp.ActiveID
			}
			st.bumpPanel()
			if resp.Refresh {
				st.loadState()
			}
		}
	})
}

func (st *browserPanelState) switchTab(tab pluginapi.BrowserTabView) {
	if st.disposed || st.isLocked() {
		return
	}
	st.setUserPinned(true)
	st.pendingNewTab = false
	st.addrDirty = false
	st.awaitingNavSync = false
	st.lastSyncedTabID = tab.ID
	st.lastSyncedURL = tab.URL
	st.surfaceState.ActiveID = tab.ID
	if st.addrDraftSig.Peek() != tab.URL {
		st.addrDraftSig.Set(tab.URL)
	}
	st.bumpPanel()
	st.navigate("switch_tab", tab.ID)
}

func (st *browserPanelState) closeTab(tabID string) {
	if st.disposed || st.isLocked() {
		return
	}
	delete(st.reloadingTabs, tabID)
	if st.viewportMenuOpen || st.moreMenuOpen {
		st.viewportMenuOpen = false
		st.moreMenuOpen = false
		st.bumpOverlay()
	}
	st.navigate("close_tab", tabID)
}

func (st *browserPanelState) issueGesture(actionID, targetID string, required bool) (string, bool) {
	if st.view.Gesture == nil {
		if required {
			st.lastErr = "host gesture unavailable"
			st.bumpPanel()
			return "", false
		}
		return "", true
	}
	tok, err := st.view.Gesture(actionID, targetID)
	if err != nil || (required && strings.TrimSpace(tok) == "") {
		if err != nil {
			st.lastErr = err.Error()
		} else {
			st.lastErr = "host gesture denied"
		}
		st.bumpPanel()
		return "", false
	}
	return strings.TrimSpace(tok), true
}

func (st *browserPanelState) sendAction(
	actionID, resourceID, text string,
	params map[string]string,
	requireGesture bool,
	onOK func(pluginapi.WebSurfaceActionResponse),
) {
	if st.disposed {
		return
	}
	resID := panelFirstNonEmpty(resourceID, st.activeResourceID())
	var tok string
	if requireGesture {
		var ok bool
		tok, ok = st.issueGesture(actionID, resID, true)
		if !ok {
			return
		}
	}
	cleanParams := make(map[string]string, len(params))
	for k, v := range params {
		ck, cv := strings.TrimSpace(k), strings.TrimSpace(v)
		if ck != "" && cv != "" {
			cleanParams[ck] = cv
		}
	}
	req := pluginapi.WebSurfaceActionRequest{
		ActionID:     actionID,
		ResourceID:   resID,
		MountSeq:     st.mountSeq,
		Text:         text,
		GestureToken: tok,
		Params:       cleanParams,
	}
	st.lastErr = ""
	st.callRPC(panelRPCAction, req, func(raw json.RawMessage, err error) {
		if err != nil {
			st.lastErr = err.Error()
			st.bumpPanel()
			return
		}
		var resp pluginapi.WebSurfaceActionResponse
		if !panelDecodeJSON(raw, &resp) {
			return
		}
		if !resp.OK && strings.TrimSpace(resp.Message) != "" {
			st.lastErr = strings.TrimSpace(resp.Message)
		}
		if resp.ActiveID != "" {
			st.surfaceState.ActiveID = resp.ActiveID
		}
		if onOK != nil {
			onOK(resp)
		}
		st.bumpPanel()
		if resp.Refresh {
			st.loadState()
		}
	})
}

func (st *browserPanelState) navigateFromOmnibox(raw string, newTab bool) {
	if st.disposed || st.isLocked() {
		return
	}
	input := strings.TrimSpace(raw)
	if input == "" {
		return
	}
	if !newTab {
		if active := st.resolveActiveTab(); active != nil {
			// 记录导航发起前的当前页签地址，避免加载前预通知提前消耗 awaitingNavSync 并把地址栏回写成旧址。
			st.lastSyncedTabID = active.ID
			st.lastSyncedURL = active.URL
		}
	}
	st.addrDirty = false
	st.awaitingNavSync = true
	params := map[string]string{}
	if st.cwd != "" {
		params["cwd"] = st.cwd
	}
	if newTab {
		params["newTab"] = "true"
	}
	st.sendAction("omnibox", "", input, params, false, nil)
}

func (st *browserPanelState) toggleBookmark() {
	if st.disposed || st.isLocked() {
		return
	}
	active := st.resolveActiveTab()
	if active == nil || strings.TrimSpace(active.URL) == "" {
		return
	}
	st.bookmarksGen++
	st.lastErr = ""
	st.callRPC(panelRPCBookmarks, map[string]any{
		"op": "toggle",
		"bookmark": browserBookmark{
			Title: active.Title,
			URL:   active.URL,
		},
	}, func(raw json.RawMessage, err error) {
		if err != nil {
			st.lastErr = err.Error()
			st.bumpPanel()
			return
		}
		var resp struct {
			Version   uint64            `json:"version,omitempty"`
			Bookmarks []browserBookmark `json:"bookmarks"`
		}
		if panelDecodeJSON(raw, &resp) {
			st.applyBookmarks(resp.Bookmarks, resp.Version, true)
		}
	})
}

func (st *browserPanelState) applyViewport(vp pluginapi.BrowserViewportSpec) {
	if st.disposed || st.isLocked() {
		return
	}
	active := st.resolveActiveTab()
	if active == nil {
		return
	}
	norm := panelNormalizeViewport(vp)
	// 本地即时反映预设/缩放，避免等待异步回包期间 UI 迟滞。
	for i := range st.surfaceState.Tabs {
		if st.surfaceState.Tabs[i].ID == active.ID {
			st.surfaceState.Tabs[i].Viewport = norm
			break
		}
	}
	st.bumpPanel()
	params := map[string]string{
		"preset": norm.Preset,
		"width":  strconv.Itoa(norm.Width),
		"height": strconv.Itoa(norm.Height),
		"zoom":   fmt.Sprintf("%.2f", norm.Zoom),
	}
	st.sendAction("set_viewport", active.ID, "", params, false, nil)
}

func (st *browserPanelState) toggleInspect(explicit string) {
	if st.disposed || st.isLocked() {
		return
	}
	// 元素检视与视口/更多浮层互斥，切换检视态前先收起已展开的工具栏浮层。
	if st.viewportMenuOpen || st.moreMenuOpen {
		st.viewportMenuOpen = false
		st.moreMenuOpen = false
		st.bumpOverlay()
	}
	params := map[string]string{}
	if explicit != "" {
		params["active"] = explicit
	}
	next := !st.surfaceState.InspectActive
	if explicit == "false" {
		next = false
	} else if explicit == "true" {
		next = true
	}
	st.surfaceState.InspectActive = next
	if !next {
		st.surfaceState.Inspect = nil
	}
	st.bumpInspect()
	st.sendAction("toggle_inspect", "", "", params, false, nil)
}

func (st *browserPanelState) sendInspectToAgent() {
	if st.disposed || st.surfaceState.Inspect == nil {
		return
	}
	tabID := panelFirstNonEmpty(st.surfaceState.Inspect.TabID, st.activeResourceID())
	st.sendAction("inspect_send", tabID, "", map[string]string{"captureScreenshot": "true"}, false, func(resp pluginapi.WebSurfaceActionResponse) {
		if resp.OK {
			st.surfaceState.Inspect = nil
			st.surfaceState.InspectActive = false
			st.bumpInspect()
		}
	})
}

func (st *browserPanelState) dismissInspect() {
	if st.disposed {
		return
	}
	st.surfaceState.Inspect = nil
	st.surfaceState.InspectActive = false
	st.bumpInspect()
	st.sendAction("inspect_dismiss", "", "", nil, false, nil)
}

func (st *browserPanelState) resolveApproval(apr pluginapi.WebSurfaceApprovalView, approved, always bool) {
	if st.disposed {
		return
	}
	actionID := "deny_approval"
	params := map[string]string{
		"approvalId": apr.ApprovalID,
		"origin":     apr.Origin,
		"kind":       apr.Kind,
	}
	if approved {
		actionID = "approve_origin"
		if always && apr.AllowAlways {
			params["always"] = "true"
		}
	}
	// 跨源/本地文件/eval 审批必须携带宿主真实一次性手势令牌（缺失或拒签则 fail-closed 拦截）。
	st.sendAction(actionID, apr.ApprovalID, apr.Origin, params, true, func(resp pluginapi.WebSurfaceActionResponse) {
		if resp.OK {
			st.removeApprovalByID(apr.ApprovalID)
		}
	})
}

func (st *browserPanelState) stopTakeover() {
	if st.disposed {
		return
	}
	if st.surfaceState.AgentLock != nil {
		st.surfaceState.AgentLock = &pluginapi.BrowserAgentLockView{Locked: false}
	}
	st.bumpPanel()
	st.sendAction("stop_takeover", "", "", nil, false, nil)
}

func (st *browserPanelState) openExternal() {
	if st.disposed || st.isLocked() {
		return
	}
	active := st.resolveActiveTab()
	if active == nil || strings.TrimSpace(active.URL) == "" {
		return
	}
	if !pluginapi.IsSafeHTTPURL(active.URL) {
		st.lastErr = panelLocNow().BrowserSchemeBlocked()
		st.bumpPanel()
		return
	}
	st.sendAction("open_external", active.ID, active.URL, map[string]string{"url": active.URL}, false, nil)
}

func (st *browserPanelState) recoverCrash() {
	if st.disposed {
		return
	}
	st.crashed = false
	st.surfaceState.Notice = ""
	st.bumpPanel()
	st.sendAction("recover_crash", "", "", nil, false, nil)
}

func (st *browserPanelState) removeApprovalByID(id string) {
	if id == "" || len(st.surfaceState.Approvals) == 0 {
		return
	}
	kept := st.surfaceState.Approvals[:0]
	for _, item := range st.surfaceState.Approvals {
		if item.ApprovalID != id {
			kept = append(kept, item)
		}
	}
	st.surfaceState.Approvals = kept
}

func (st *browserPanelState) handleEvent(topic string, payload json.RawMessage) {
	if st.disposed {
		return
	}
	var env struct {
		MountSeq         uint64                               `json:"mountSeq,omitempty"`
		SessionID        string                               `json:"sessionId,omitempty"`
		ActiveTabID      string                               `json:"activeTabId,omitempty"`
		StartNewBlankTab bool                                 `json:"startNewBlankTab,omitempty"`
		Refresh          bool                                 `json:"refresh,omitempty"`
		ClearInspect     bool                                 `json:"clearInspect,omitempty"`
		InspectActive    *bool                                `json:"inspectActive,omitempty"`
		Inspect          *pluginapi.BrowserInspectCaptureView `json:"inspect,omitempty"`
		Approval         *pluginapi.WebSurfaceApprovalView    `json:"approval,omitempty"`
		ApprovalID       string                               `json:"approvalId,omitempty"`
		Version          uint64                               `json:"version,omitempty"`
		Bookmarks        []browserBookmark                    `json:"bookmarks,omitempty"`
		Wall             *pluginapi.BrowserWallInfo           `json:"wall,omitempty"`
		WallCleared      bool                                 `json:"wallCleared,omitempty"`
		ReleaseAgentLock bool                                 `json:"releaseAgentLock,omitempty"`
		Tabs             json.RawMessage                      `json:"tabs,omitempty"`
	}
	_ = panelDecodeJSON(payload, &env)
	if env.MountSeq > 0 && env.MountSeq != st.mountSeq {
		return
	}
	if env.SessionID != "" && st.sessionID != "" && env.SessionID != st.sessionID {
		return
	}

	switch strings.TrimSpace(topic) {
	case panelTopicUpdated, panelTopicPopupClosed:
		if len(env.Tabs) > 0 && env.Tabs[0] == '[' {
			var full pluginapi.WebSurfaceStateResponse
			if panelDecodeJSON(payload, &full) {
				st.applyStateSnapshot(full)
				return
			}
		}
		if env.WallCleared {
			st.surfaceState.Wall = nil
			st.bumpPanel()
		} else if env.Wall != nil {
			st.surfaceState.Wall = env.Wall
			st.bumpPanel()
		}
		if env.ActiveTabID != "" {
			st.surfaceState.ActiveID = env.ActiveTabID
			st.bumpPanel()
		}
		if env.StartNewBlankTab {
			st.startNewBlankTab()
		}
		if env.Refresh || len(payload) == 0 {
			st.loadState()
		}

	case panelTopicBookmarksUpdated:
		if env.Bookmarks != nil {
			st.applyBookmarks(env.Bookmarks, env.Version, true)
			return
		}
		st.loadBookmarks()

	case panelTopicSettingsUpdated:
		st.loadState()

	case panelTopicApprovalPending:
		if env.Approval != nil && env.Approval.ApprovalID != "" {
			st.removeApprovalByID(env.Approval.ApprovalID)
			st.surfaceState.Approvals = append(st.surfaceState.Approvals, *env.Approval)
			st.bumpPanel()
		}
		if env.Refresh {
			st.loadState()
		}

	case panelTopicApprovalResolved:
		if env.ApprovalID != "" {
			st.removeApprovalByID(env.ApprovalID)
			st.bumpPanel()
		}
		if env.Refresh {
			st.loadState()
		}

	case panelTopicInspectChanged:
		if env.InspectActive != nil {
			st.surfaceState.InspectActive = *env.InspectActive
		}
		if env.ClearInspect {
			st.surfaceState.Inspect = nil
		}
		if env.Inspect != nil {
			st.surfaceState.Inspect = env.Inspect
			st.surfaceState.InspectActive = false
		}
		st.bumpInspect()
		if env.Refresh {
			st.loadState()
		}

	case panelTopicStopTakeover, panelTopicTurnFinished:
		if env.ReleaseAgentLock || strings.TrimSpace(topic) == panelTopicStopTakeover {
			st.surfaceState.AgentLock = &pluginapi.BrowserAgentLockView{Locked: false}
			st.bumpPanel()
		}
		if env.Refresh {
			st.loadState()
		}

	case panelTopicSessionDeleted:
		st.surfaceState = pluginapi.WebSurfaceStateResponse{
			Mode: "browser",
		}
		st.crashed = false
		st.lastErr = ""
		st.addrDirty = false
		st.pendingNewTab = false
		st.awaitingNavSync = false
		st.lastSyncedTabID = ""
		st.lastSyncedURL = ""
		clear(st.reloadingTabs)
		st.addrDraftSig.Set("")
		if st.viewportMenuOpen || st.moreMenuOpen {
			st.viewportMenuOpen = false
			st.moreMenuOpen = false
			st.bumpOverlay()
		}
		st.bumpInspect()
		st.bumpPanel()
	}
}
