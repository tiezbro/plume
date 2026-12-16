// browser_host_lifecycle.go 承载内置浏览器的工作区共享池解析、非侵入式礼貌揭示、面板清理静音、
// 欢迎页草稿会话无损过继、发轮上下文标签快照以及截图原子安全落盘。
package turnhost

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskweb "plume/internal/app/desktop/bridge/web"
	panelframe "plume/internal/app/panel/frame"
	"plume/internal/app/state"
	"plume/internal/app/state/extensions/browserdata"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/infra/storage/atomicfile"
	"plume/internal/ui/tokens/icons"
)

// ResolveBrowserWorkspacePool 将子智能体会话自动归入顶层父会话的共享浏览器工作区池，
// 并保留其独立 AgentID、标题与确定性色槽，供多个子智能体共享标签池并行或同页协作。
func ResolveBrowserWorkspacePool(store *session.Store, sessionID string) (string, browserdata.AgentActor) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || store == nil {
		return sid, browserdata.AgentActor{ID: sid, ColorIndex: browserdata.AgentColorIndex(sid)}
	}
	curID := sid
	label := ""
	visited := 0
	for visited < 6 {
		sum, err := store.Get(context.Background(), curID)
		if err != nil {
			break
		}
		if visited == 0 {
			label = strings.TrimSpace(sum.Title)
		}
		parent := strings.TrimSpace(sum.ParentID())
		if parent == "" || parent == curID {
			break
		}
		curID = parent
		visited++
	}
	if curID != sid {
		return curID, browserdata.AgentActor{
			ID:         sid,
			Label:      label,
			ColorIndex: browserdata.AgentColorIndex(sid),
		}
	}
	return sid, browserdata.AgentActor{ID: sid, ColorIndex: browserdata.AgentColorIndex(sid)}
}

// CleanupBrowserPanelTab 在关闭浏览器面板标签或关闭独立浏览器弹出窗时彻底静音并卸载该会话池全部 WebView 句柄，
// 同时记录本轮用户主动关闭抑制态，避免运行中的 Agent 立即强弹。
func CleanupBrowserPanelTab(
	activeSID string,
	ctrl *panelframe.Controller,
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
	ctrl *panelframe.Controller,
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
		owner := ""
		if bctrl != nil {
			owner = strings.TrimSpace(bctrl.panelTabSessions[id])
		}
		if owner == "" {
			if ref, ok := ctrl.TabByID(id); ok {
				owner = strings.TrimSpace(ref.Owner.SessionID)
			}
		}
		if owner == "" {
			owner = curActive
		}
		if owner == "" || owner == poolSID {
			return true
		}
	}
	return false
}

func hasOtherLiveBrowserPanel(
	activeSID string,
	ctrl *panelframe.Controller,
	bctrl *BrowserPanelController,
	panelKind, poolSID string,
	excludeTabID int,
) bool {
	if ctrl == nil {
		return false
	}
	kind := state.PanelTabKind(panelKind)
	curActive := strings.TrimSpace(activeSID)
	checkID := func(id int) bool {
		if id == excludeTabID {
			return false
		}
		owner := ""
		if bctrl != nil {
			owner = strings.TrimSpace(bctrl.panelTabSessions[id])
		}
		if owner == "" {
			if ref, ok := ctrl.TabByID(id); ok {
				owner = strings.TrimSpace(ref.Owner.SessionID)
			}
		}
		if owner == "" {
			owner = curActive
		}
		return owner == "" || owner == poolSID
	}
	for _, id := range ctrl.MainTabIDsByKind(kind) {
		if checkID(id) {
			return true
		}
	}
	for _, id := range ctrl.VisibleTabIDsByKind(kind) {
		if ctrl.HasPopoutTab(id) && checkID(id) {
			return true
		}
	}
	return false
}

// RevealBrowserPanelForAgent 执行非侵入式礼貌揭示（须在 UI 主线程调用）：
// 1. 独立弹出窗存在时仅刷新标题，绝不抢夺主窗焦点；
// 2. 用户本轮主动收起或关闭后不再强弹打断；
// 3. 右侧面板已展开且用户正在使用侧边聊天/终端/文件/Git/预览等其他真实标签时，仅后台挂出浏览器标签而不抢焦。
func RevealBrowserPanelForAgent(
	activeSID string,
	notifyPanel func(),
	ctrl *panelframe.Controller,
	bctrl *BrowserPanelController,
	svc *deskweb.Service,
	panelKind, sessionID string,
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
				if len(ctrl.MainTabIDsByKind(kind)) == 0 {
					ctrl.Open(panelframe.OpenRequest{
						Kind:       kind,
						Title:      locales.In("").BrowserPanelTitle(),
						Icon:       icons.Compass,
						Background: true,
						Scope:      statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: poolSID},
					})
				}
				return
			}
		}
	}
	if openForeground != nil {
		openForeground(poolSID)
	}
}

// MigrateDraftBrowserSession 在欢迎页草稿会话转正为新正式会话时，零销毁过继全部浏览器标签、
// 原生 WebView 句柄、窗口工厂、本地 HTML 令牌与面板会话映射（须在 UI 主线程调用）。
func MigrateDraftBrowserSession(
	notifyPanel func(),
	bctrl *BrowserPanelController,
	svc *deskweb.Service,
	fromSID, toSID string,
) {
	if svc == nil || svc.BrowserManager() == nil {
		return
	}
	toTrim := strings.TrimSpace(toSID)
	if toTrim == "" {
		return
	}
	fromTrim := strings.TrimSpace(fromSID)
	mgr := svc.BrowserManager()
	fromPool, _ := mgr.ResolveActor(fromTrim, "", "")
	toPool, _ := mgr.ResolveActor(toTrim, "", "")
	if fromPool == toPool {
		return
	}
	mgr.MigrateSession(fromTrim, toPool)
	if drv, ok := svc.PageDriver().(interface{ MigrateSessionFactory(fromSID, toSID string) }); ok && drv != nil {
		drv.MigrateSessionFactory(fromTrim, toPool)
		if fromPool != fromTrim {
			drv.MigrateSessionFactory(fromPool, toPool)
		}
	}
	svc.MigrateLocalHTMLTokens(fromTrim, toPool)
	if fromPool != fromTrim {
		svc.MigrateLocalHTMLTokens(fromPool, toPool)
	}
	if bctrl != nil {
		migrateStringBoolMap(bctrl.userPinnedTab, fromTrim, fromPool, toPool)
		migrateStringBoolMap(bctrl.userDismissedPanel, fromTrim, fromPool, toPool)
		migrateStringStringMap(bctrl.lastPanelTabTitle, fromTrim, fromPool, toPool)
		for tabID, owner := range bctrl.panelTabSessions {
			trimmed := strings.TrimSpace(owner)
			if trimmed == fromPool || trimmed == fromTrim || (fromTrim == "" && trimmed == "") {
				bctrl.panelTabSessions[tabID] = toPool
			}
		}
		bctrl.NotifyLocal()
	}
	if notifyPanel != nil {
		notifyPanel()
	}
}

func migrateStringBoolMap(m map[string]bool, fromTrim, fromPool, toPool string) {
	for _, k := range []string{fromPool, fromTrim} {
		if k == toPool {
			continue
		}
		if v, ok := m[k]; ok {
			if _, exists := m[toPool]; !exists {
				m[toPool] = v
			}
			delete(m, k)
		}
	}
}

func migrateStringStringMap(m map[string]string, fromTrim, fromPool, toPool string) {
	for _, k := range []string{fromPool, fromTrim} {
		if k == toPool {
			continue
		}
		if v, ok := m[k]; ok {
			if _, exists := m[toPool]; !exists {
				m[toPool] = v
			}
			delete(m, k)
		}
	}
}

// SnapshotBrowserTabsForContext 返回指定会话池下全部内置浏览器标签的只读摘要，供每轮 <workspace_panel_state> 注入。
func SnapshotBrowserTabsForContext(svc *deskweb.Service, sessionID string) []BrowserPanelTabSnapshot {
	if svc == nil || svc.BrowserManager() == nil {
		return nil
	}
	raw := svc.BrowserManager().SnapshotSessionTabs(sessionID)
	if len(raw) == 0 {
		return nil
	}
	out := make([]BrowserPanelTabSnapshot, 0, len(raw))
	for _, t := range raw {
		out = append(out, BrowserPanelTabSnapshot{
			TabID:         t.TabID,
			Title:         t.Title,
			URL:           t.URL,
			LocalPath:     t.LocalPath,
			Active:        t.Active,
			Loading:       t.Loading,
			ViewportLabel: t.ViewportLabel,
			AgentCount:    t.AgentCount,
		})
	}
	return out
}

// SaveBrowserScreenshotToFile 将截图 PNG 安全原子落盘至工作区或指定路径，严禁越权写入敏感路径。
func SaveBrowserScreenshotToFile(cwd, rawPath string, pngBytes []byte) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || len(pngBytes) == 0 {
		return "", nil
	}
	target := trimmed
	if !filepath.IsAbs(target) {
		base := strings.TrimSpace(cwd)
		if base == "" {
			return "", errors.New("savePath requires workspace cwd or absolute path")
		}
		target = filepath.Join(base, target)
	}
	cleaned := filepath.Clean(target)
	if strings.Contains(trimmed, "..") {
		if base := strings.TrimSpace(cwd); base != "" {
			rel, err := filepath.Rel(filepath.Clean(base), cleaned)
			if err != nil || strings.HasPrefix(rel, "..") {
				return "", deskweb.ErrPathTraversal
			}
		}
	}
	if browserdata.IsSensitiveBrowserTarget("", cleaned) {
		return "", deskweb.ErrSensitivePath
	}
	if err := os.MkdirAll(filepath.Dir(cleaned), 0o700); err != nil {
		return "", err
	}
	if err := atomicfile.WritePrivate(cleaned, pngBytes); err != nil {
		return "", err
	}
	return cleaned, nil
}

// ShouldNotifyBrowserPanelMeta 在 UI 主线程判定某网页元数据变更是否影响可见外层面板或独立弹出窗标题，
// 并按当前激活标签标题去重防抖，彻底避免高频 SPA/404 跳转刷爆 DomainPanel。
func ShouldNotifyBrowserPanelMeta(
	activeSID string,
	ctrl *panelframe.Controller,
	bctrl *BrowserPanelController,
	svc *deskweb.Service,
	panelKind, sessionID, tabID string,
) bool {
	if ctrl == nil {
		return false
	}
	sid, tid := strings.TrimSpace(sessionID), strings.TrimSpace(tabID)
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
			if ownerSID := strings.TrimSpace(ref.Owner.SessionID); ownerSID == "" || sid == "" || ownerSID == sid || ownerSID == poolSID {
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

// RunBrowserActSteps 串行执行一组浏览器交互动作，覆盖崩溃恢复、wait_for、导航落稳、跨源守卫与步进锁刷新。
func RunBrowserActSteps(
	ctx context.Context,
	mgr *deskweb.BrowserManager,
	poolSID string,
	actor deskweb.AgentActor,
	info deskweb.TabInfo,
	handle deskweb.BrowserPageHandle,
	steps []pluginapi.WebBrowserActRequest,
	toDesk func(pluginapi.WebBrowserActRequest) deskweb.ActRequest,
	toDialogs func([]deskweb.DialogRecord) []pluginapi.BrowserDialogRecord,
	buildFail func(deskweb.TabInfo, deskweb.BrowserPageHandle, string, deskweb.ActOutcome, int, int, []deskweb.DialogRecord) pluginapi.WebBrowserActResponse,
) (pluginapi.WebBrowserActResponse, bool, error) {
	var dialogs []deskweb.DialogRecord
	var lastOut deskweb.ActOutcome
	for i, step := range steps {
		actReq := toDesk(step)
		mgr.SetTabAgentLock(poolSID, info.ID, actor, deskweb.DescribeActLabel(actReq), i+1, len(steps))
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
			return pluginapi.WebBrowserActResponse{}, false, sErr
		}
		dialogs = deskweb.MergeDialogs(dialogs, out.Dialogs)
		lastOut = out
		if !out.OK {
			return buildFail(info, handle, step.Action, out, i, len(steps), dialogs), false, nil
		}
		navSnap, _, navErr := deskweb.SettleNavigationAfterAct(ctx, mgr, handle, actReq.Action, beforeURL, out.MayNavigate)
		afterURL := cmp.Or(strings.TrimSpace(navSnap.URL), strings.TrimSpace(handle.URL()))
		if navErr == nil && afterURL != "" && afterURL != beforeURL {
			mgr.ClearPopupLoginResult(poolSID, info.ID)
			info.LastPopupLogin = nil
		}
		if navErr == nil && afterURL != "" {
			if allowed, reason := deskweb.CheckAgentNavigation(beforeURL, afterURL, func(o string) bool { return mgr.IsOriginApproved(poolSID, o) }); !allowed {
				return pluginapi.WebBrowserActResponse{
					TabID: info.ID, URL: afterURL, Title: cmp.Or(handle.Title(), info.Title),
					Action: step.Action, Denied: true, Message: reason, CompletedSteps: i + 1, TotalSteps: len(steps), Dialogs: toDialogs(dialogs),
				}, false, nil
			}
		}
		if i+1 < len(steps) {
			if pErr := deskweb.PaceBatchVisualStep(ctx, handle, step.Action, steps[i+1].Action); pErr != nil {
				return pluginapi.WebBrowserActResponse{}, false, pErr
			}
		}
	}
	resp := pluginapi.WebBrowserActResponse{
		TabID: info.ID, URL: cmp.Or(handle.URL(), info.URL), Title: cmp.Or(handle.Title(), info.Title),
		Action: steps[len(steps)-1].Action, OK: true, Message: lastOut.Message, TargetText: lastOut.TargetText,
		CompletedSteps: len(steps), TotalSteps: len(steps), Dialogs: toDialogs(dialogs),
	}
	if lastOut.Value != nil {
		if raw, mErr := json.Marshal(lastOut.Value); mErr == nil {
			resp.Value = raw
		}
	}
	return resp, true, nil
}

// ApplyBrowserSettingsMutation 统一处理 CapBrowser 的 settings 写/同步/清数据操作。
func ApplyBrowserSettingsMutation(
	ctx context.Context,
	svc *deskweb.Service,
	req pluginapi.WebBrowserSettingsRequest,
	spawn func(func()),
	lifeCtx func() context.Context,
) ([]deskweb.ChromeProfileInfo, error) {
	store := svc.BrowserSettings()
	var profiles []deskweb.ChromeProfileInfo
	switch req.Op {
	case "update":
		if req.Settings == nil {
			return nil, errors.New("invalid settings")
		}
		in := req.Settings
		updated, err := store.Update(func(cur *deskweb.BrowserSettings) {
			cur.DefaultOpenLinks = in.DefaultOpenLinks
			if in.DefaultZoom > 0 {
				cur.DefaultZoom = in.DefaultZoom
			}
			// 设置页回传完整快照。修改缩放等无关选项时保留起始页引擎 ID 与原自定义 URL。
			engine, template := cur.PluginSearchEngine()
			newEngine := strings.TrimSpace(in.SearchEngine)
			newTemplate := strings.TrimSpace(in.CustomSearchURL)
			if newEngine != "" && (newEngine != engine || newTemplate != template) {
				cur.SearchEngine = newEngine
			}
			if newTemplate != template {
				cur.CustomSearchURL = newTemplate
			}
			cur.ChromeCookieSync = in.ChromeCookieSync
			cur.ChromeSyncConfirmed = in.ChromeSyncConfirmed
			cur.ChromeProfile = strings.TrimSpace(in.ChromeProfile)
		})
		if err != nil {
			return nil, err
		}
		if !updated.ChromeCookieSync || updated.ChromeSyncConfirmed {
			apply := svc.ChromeSyncer().RequestConfiguration(updated.ChromeCookieSync, updated.ChromeProfile)
			if spawn != nil {
				spawn(func() {
					base := context.Background()
					if lifeCtx != nil && lifeCtx() != nil {
						base = lifeCtx()
					}
					_ = apply(base)
				})
			}
		}
	case "sync_chrome":
		cur := store.Get()
		if err := svc.ChromeSyncer().RetryOrSync(ctx, svc.LifeCtx(), cur.ChromeCookieSync, cur.ChromeProfile); err != nil {
			return nil, err
		}
	case "clear_site_data":
		if err := svc.ChromeSyncer().ClearSynced(); err != nil {
			return nil, err
		}
		if drv, ok := svc.PageDriver().(interface{ ClearSiteData() error }); ok {
			if err := drv.ClearSiteData(); err != nil {
				return nil, err
			}
		}
	case "list_profiles":
		var err error
		profiles, err = deskweb.ListChromeProfiles()
		if err != nil {
			return nil, nil
		}
	}
	return profiles, nil
}

// SyncWebHostSurfaceMount 同步桌面 WebView 宿主表面挂载序号，并在存在活跃运行实例代际时将租约纳入 PluginLease。
func SyncWebHostSurfaceMount(
	svc *deskweb.Service,
	lease deskweb.Lease,
	regCleanup func(pluginID string, instanceGen uint64, name string, cleanup func()) bool,
	surfaceID string,
	isPanel bool,
	minSeq uint64,
	windowID string,
	popout bool,
	newWV func(mygo.WebViewOptions) *mygo.WebView,
) {
	if svc == nil {
		return
	}
	norm := lease.Normalize()
	if norm.InstanceGen > 0 && regCleanup != nil {
		if !regCleanup(norm.PluginID, norm.InstanceGen, "webhost.lease", func() {
			svc.RevokeLease(norm)
		}) {
			return
		}
	}
	svc.SyncSurfaceMountSeq(norm, surfaceID, isPanel, minSeq, windowID, popout, newWV)
}

// BuildInspectCaptureParams 将受控浏览器元素检视结果序列化为插件回写参数字典。
func BuildInspectCaptureParams(capData *deskweb.InspectCapture, tabID string) map[string]string {
	params := map[string]string{
		"tabId": tabID, "url": capData.URL, "title": capData.Title,
		"selector": capData.Selector, "tag": capData.Tag, "text": capData.Text, "outerHtml": capData.OuterHTML,
	}
	if len(capData.Styles) > 0 {
		if rawStyles, err := json.Marshal(capData.Styles); err == nil {
			params["styles"] = string(rawStyles)
		}
	}
	return params
}
