// panel_reveal.go 负责浏览器与预览面板展开、Agent 非侵入式礼貌揭示、
// 面板标签关闭静音与卸载、可见性判定以及外层标题去重通知。
package web

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskweb "plume/internal/app/desktop/bridge/web"
	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/infra/locales"
	webbrowser "plume/internal/plugin/builtin/web/browser"
	webpreview "plume/internal/plugin/builtin/web/preview"
	"plume/internal/ui/tokens/icons"
)

// CleanupPanelTab 在关闭浏览器面板标签或弹出窗时取消对应检视轮询并静音/卸载浏览器句柄（须在 UI 主线程调用）。
func (h *Host) CleanupPanelTab(tabID int, kind string) {
	if h == nil {
		return
	}
	browserKind := h.PanelSurfaceID(webbrowser.PluginID, webbrowser.PanelSlotID)
	if kind != browserKind {
		return
	}
	h.CancelInspectPollersBySurface(kind, fmt.Sprintf("%s:%d", kind, tabID))
	CleanupBrowserPanelTab(h.uiActiveSessionID(), h.deps.PanelCtrl, h.browserCtrl, h.Service(), kind, tabID)
}

// NotifyBrowserPageMeta 刷新浏览器局部视图，并仅在标题真实变化且命中可见主面板/同会话副窗时通知 DomainPanel。
func (h *Host) NotifyBrowserPageMeta(sessionID, tabID string) {
	h.onBrowserPageMeta(sessionID, tabID)
}

func (h *Host) onBrowserPageMeta(sessionID, tabID string) {
	if h == nil {
		return
	}
	h.browserCtrl.NotifyLocal()
	payload := map[string]any{"sessionId": sessionID, "tabId": tabID, "refresh": true}
	h.DispatchWebHostNativeEvent(webbrowser.PluginID, sessionID, webbrowser.PanelSlotID, "web_surface.updated", payload)
	if h.deps.RT != nil {
		h.deps.RT.PostUI(func() {
			panelKind := h.PanelSurfaceID(webbrowser.PluginID, webbrowser.PanelSlotID)
			if h.isPluginEnabled(webbrowser.PluginID) && ShouldNotifyBrowserPanelMeta(
				h.uiActiveSessionID(),
				h.deps.PanelCtrl,
				h.browserCtrl,
				h.Service(),
				panelKind,
				sessionID,
				tabID,
			) {
				h.notifyPanel()
			}
		})
	}
}

// OpenBrowserPanel 打开或聚焦内置浏览器右侧面板并清除用户本轮抑制标记（须在 UI 主线程调用）。
func (h *Host) OpenBrowserPanel(sessionID string) {
	if h == nil || !h.isPluginEnabled(webbrowser.PluginID) {
		return
	}
	if svc := h.Service(); svc != nil {
		poolSID, _ := svc.BrowserManager().ResolveActor(strings.TrimSpace(sessionID), "", "")
		h.browserCtrl.ClearUserDismissed(poolSID)
	}
	if h.deps.OpenPluginSlot != nil {
		h.deps.OpenPluginSlot(webbrowser.PluginID, webbrowser.PanelSlotID)
	}
}

// RevealBrowserPanelPolite 执行 Agent 非侵入式礼貌揭示（须在 UI 主线程调用）。
func (h *Host) RevealBrowserPanelPolite(sessionID string) {
	if h == nil || !h.isPluginEnabled(webbrowser.PluginID) {
		return
	}
	RevealBrowserPanelForAgent(
		h.uiActiveSessionID(),
		h.notifyPanel,
		h.deps.PanelCtrl,
		h.browserCtrl,
		h.Service(),
		h.PanelSurfaceID(webbrowser.PluginID, webbrowser.PanelSlotID),
		sessionID,
		h.deps.OpenBackgroundTab,
		h.OpenBrowserPanel,
	)
}

// StartBrowserNewBlankTab 打开浏览器面板并派发新建空白起始页事件（须在 UI 主线程调用）。
func (h *Host) StartBrowserNewBlankTab(poolSID string) {
	if h == nil {
		return
	}
	h.OpenBrowserPanel(poolSID)
	h.DispatchWebHostNativeEvent(webbrowser.PluginID, poolSID, webbrowser.PanelSlotID, "web_surface.updated", map[string]any{
		"sessionId":        poolSID,
		"startNewBlankTab": true,
	})
}

// OpenBrowserOmnibox 展开浏览器面板并在挂载提交后向插件发起 omnibox 导航动作（须在 UI 主线程调用）。
func (h *Host) OpenBrowserOmnibox(sessionID, cwd, raw string) {
	if h == nil || h.pluginUIMgrRef() == nil || !h.isPluginEnabled(webbrowser.PluginID) {
		return
	}
	sid := cmp.Or(strings.TrimSpace(sessionID), h.uiActiveSessionID())
	h.OpenBrowserPanel(sid)
	params := map[string]string{"newTab": "true"}
	if cleanCWD := strings.TrimSpace(cwd); cleanCWD != "" {
		params["cwd"] = cleanCWD
	}
	h.DispatchWebSurfaceActionAsync(
		webbrowser.PluginID,
		h.PanelSurfaceID(webbrowser.PluginID, webbrowser.PanelSlotID),
		sid,
		pluginapi.WebSurfaceActionRequest{
			ActionID: "omnibox",
			Text:     raw,
			Params:   params,
		},
	)
}

// OpenPreviewArtifact 展开交互预览面板并在挂载提交后定位指定快照（须在 UI 主线程调用）。
func (h *Host) OpenPreviewArtifact(sessionID, snapID string) {
	if h == nil || h.pluginUIMgrRef() == nil || !h.isPluginEnabled(webpreview.PluginID) {
		return
	}
	sid := cmp.Or(strings.TrimSpace(sessionID), h.uiActiveSessionID())
	if h.deps.OpenPluginSlot != nil {
		h.deps.OpenPluginSlot(webpreview.PluginID, webpreview.PanelSlotID)
	}
	h.DispatchWebSurfaceActionAsync(
		webpreview.PluginID,
		h.PanelSurfaceID(webpreview.PluginID, webpreview.PanelSlotID),
		sid,
		pluginapi.WebSurfaceActionRequest{
			ActionID:   "open_snapshot",
			ResourceID: strings.TrimSpace(snapID),
		},
	)
}

// CleanupBrowserPanelTab 在关闭浏览器面板标签或关闭独立弹出窗时静音并卸载该会话池全部 WebView 句柄，
// 同时记录本轮用户主动关闭抑制态，避免运行中的 Agent 立即强弹。
func CleanupBrowserPanelTab(
	activeSID string,
	ctrl PanelController,
	bctrl *BrowserPanelController,
	svc *deskweb.Service,
	panelKind string,
	tabID int,
) {
	if bctrl == nil {
		return
	}
	sid := strings.TrimSpace(bctrl.panelTabSessions[tabID])
	delete(bctrl.panelTabSessions, tabID)
	if sid == "" && ctrl != nil && tabID > 0 {
		if ref, ok := ctrl.TabByID(tabID); ok {
			sid = strings.TrimSpace(ref.Owner.SessionID)
		}
	}
	if sid == "" {
		sid = strings.TrimSpace(activeSID)
	}
	if svc != nil && svc.BrowserManager() != nil && sid != "" {
		mgr := svc.BrowserManager()
		poolSID, _ := mgr.ResolveActor(sid, "", "")
		bctrl.MarkUserDismissed(poolSID)
		if !hasOtherLiveBrowserPanel(activeSID, ctrl, bctrl, panelKind, poolSID, tabID) {
			mgr.SilenceSessionMedia(poolSID)
			mgr.UnloadSessionHandles(poolSID)
		}
	}
	bctrl.NotifyLocal()
}

// HasOtherVisibleBrowserSurface 检查同会话池除 excludeTabID 外是否仍存在可见的浏览器面板或独立弹出窗。
func HasOtherVisibleBrowserSurface(
	activeSID string,
	ctrl PanelController,
	bctrl *BrowserPanelController,
	panelKind, poolSID string,
	excludeTabID int,
) bool {
	if ctrl == nil {
		return false
	}
	kind := state.PanelTabKind(panelKind)
	curActive := strings.TrimSpace(activeSID)
	for _, id := range ctrl.VisibleTabIDsByKind(kind) {
		if id == excludeTabID {
			continue
		}
		if browserPanelTabMatchesPool(ctrl, bctrl, curActive, poolSID, id) {
			return true
		}
	}
	return false
}

func hasOtherLiveBrowserPanel(
	activeSID string,
	ctrl PanelController,
	bctrl *BrowserPanelController,
	panelKind, poolSID string,
	excludeTabID int,
) bool {
	if ctrl == nil {
		return false
	}
	kind := state.PanelTabKind(panelKind)
	curActive := strings.TrimSpace(activeSID)
	for _, id := range ctrl.MainTabIDsByKind(kind) {
		if id != excludeTabID && browserPanelTabMatchesPool(ctrl, bctrl, curActive, poolSID, id) {
			return true
		}
	}
	for _, id := range ctrl.VisibleTabIDsByKind(kind) {
		if id != excludeTabID && ctrl.HasPopoutTab(id) && browserPanelTabMatchesPool(ctrl, bctrl, curActive, poolSID, id) {
			return true
		}
	}
	return false
}

func browserPanelTabMatchesPool(
	ctrl PanelController,
	bctrl *BrowserPanelController,
	curActive, poolSID string,
	tabID int,
) bool {
	owner := ""
	if bctrl != nil {
		owner = strings.TrimSpace(bctrl.panelTabSessions[tabID])
	}
	if owner == "" {
		if ref, ok := ctrl.TabByID(tabID); ok {
			owner = strings.TrimSpace(ref.Owner.SessionID)
		}
	}
	if owner == "" {
		owner = curActive
	}
	return owner == "" || owner == poolSID
}

// RevealBrowserPanelForAgent 执行非侵入式礼貌揭示（须在 UI 主线程调用）：
// 1. 独立弹出窗存在时仅刷新标题，绝不抢夺主窗焦点；
// 2. 用户本轮主动收起或关闭后不再强弹打断；
// 3. 右侧面板已展开且用户正在使用其他真实标签时，仅后台挂出浏览器标签而不抢焦。
func RevealBrowserPanelForAgent(
	activeSID string,
	notifyPanel func(),
	ctrl PanelController,
	bctrl *BrowserPanelController,
	svc *deskweb.Service,
	panelKind, sessionID string,
	openBackground func(kind state.PanelTabKind, title string, icon *ui.SVG, scope statewf.PanelOwnerKey),
	openForeground func(poolSID string),
) {
	if ctrl == nil || svc == nil || svc.BrowserManager() == nil {
		return
	}
	mgr := svc.BrowserManager()
	poolSID, _ := mgr.ResolveActor(strings.TrimSpace(sessionID), "", "")
	curActive := strings.TrimSpace(activeSID)
	if poolSID != "" && curActive != "" && poolSID != curActive {
		return
	}
	kind := state.PanelTabKind(panelKind)
	for _, id := range ctrl.VisibleTabIDsByKind(kind) {
		if !ctrl.HasPopoutTab(id) {
			continue
		}
		if ref, ok := ctrl.TabByID(id); ok {
			owner := strings.TrimSpace(ref.Owner.SessionID)
			if owner == "" || poolSID == "" || owner == poolSID {
				if notifyPanel != nil {
					notifyPanel()
				}
				return
			}
		}
	}
	if bctrl != nil && bctrl.userDismissedPanel[poolSID] {
		return
	}
	if ctrl.IsPanelOpen() {
		if cur, ok := ctrl.ActiveTab(); ok {
			if cur.Kind == panelKind {
				return
			}
			if cur.Kind != string(state.PanelStart) {
				if len(ctrl.MainTabIDsByKind(kind)) == 0 && openBackground != nil {
					scope := statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: poolSID}
					openBackground(kind, locales.In("").BrowserPanelTitle(), icons.Compass, scope)
				}
				return
			}
		}
	}
	if openForeground != nil {
		openForeground(poolSID)
	}
}

// ShouldNotifyBrowserPanelMeta 在 UI 主线程判定某网页元数据变更是否影响可见外层面板或独立弹出窗标题，
// 并按当前激活标签标题去重防抖，避免高频 SPA/404 跳转刷爆 DomainPanel。
func ShouldNotifyBrowserPanelMeta(
	activeSID string,
	ctrl PanelController,
	bctrl *BrowserPanelController,
	svc *deskweb.Service,
	panelKind, sessionID, tabID string,
) bool {
	if ctrl == nil {
		return false
	}
	sid := strings.TrimSpace(sessionID)
	tid := strings.TrimSpace(tabID)
	var poolSID string
	var activeTitle string
	if svc != nil && svc.BrowserManager() != nil {
		if sid != "" {
			poolSID, _ = svc.BrowserManager().ResolveActor(sid, "", "")
			tabs := svc.BrowserManager().ListTabs(poolSID)
			if tid != "" {
				isActive := slices.ContainsFunc(tabs, func(t deskweb.TabInfo) bool {
					return t.ID == tid && t.ActiveForUser
				})
				if !isActive {
					return false
				}
			}
			for _, t := range tabs {
				if t.ActiveForUser {
					activeTitle = strings.TrimSpace(t.Title)
					break
				}
			}
		} else if tid != "" {
			return false
		}
	} else if tid != "" {
		return false
	}
	kind := state.PanelTabKind(panelKind)
	visible := false
	for _, id := range ctrl.VisibleTabIDsByKind(kind) {
		if ref, ok := ctrl.TabByID(id); ok && ctrl.HasPopoutTab(id) {
			ownerSID := strings.TrimSpace(ref.Owner.SessionID)
			if ownerSID == "" || sid == "" || ownerSID == sid || ownerSID == poolSID {
				visible = true
				break
			}
		}
	}
	if !visible {
		if !ctrl.IsPanelOpen() {
			return false
		}
		if curActive := strings.TrimSpace(activeSID); poolSID != "" && curActive != "" && poolSID != curActive {
			return false
		}
		act, ok := ctrl.ActiveTab()
		if ok && act.Kind != string(state.PanelStart) && len(ctrl.MainTabIDsByKind(kind)) == 0 {
			return false
		}
	}
	if tid != "" && bctrl != nil && !bctrl.ShouldNotifyPanelTitleChanged(poolSID, activeTitle) {
		return false
	}
	return true
}
