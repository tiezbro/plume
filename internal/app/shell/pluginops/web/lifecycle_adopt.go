// lifecycle_adopt.go 承载浏览器工作区共享池解析、草稿会话无损过继（U020）、表面挂载同步、
// 发轮上下文快照、回合与会话删除联动以及后台搜索运行器启停同步。
package web

import (
	"cmp"
	"context"
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	deskweb "plume/internal/app/desktop/bridge/web"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	"plume/internal/app/state/extensions/browserdata"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	webbrowser "plume/internal/plugin/builtin/web/browser"
	"plume/internal/ui/engines/pluginsurface"
)

// AdoptDraftPanel 在欢迎页草稿会话转正为正式会话时，先交接面板归属再迁移浏览器会话池、
// 页面工厂、本地 HTML 令牌与面板会话映射；即使主窗已切走其他会话也完整移交（须在 UI 主线程调用）。
func (h *Host) AdoptDraftPanel(newSID string) {
	if h == nil {
		return
	}
	if h.deps.PanelCtrl != nil {
		h.deps.PanelCtrl.AdoptDraft(newSID)
	}
	MigrateDraftBrowserSession(h.notifyPanel, h.browserCtrl, h.Service(), "", newSID)
}

// SnapshotBrowserPanelContext 直接返回指定会话池的只读浏览器标签快照，供发轮上下文注入；
// 浏览器插件停用或宿主为空时返回 nil。
func (h *Host) SnapshotBrowserPanelContext(sessionID string) []turnhost.BrowserPanelTabSnapshot {
	if h == nil || !h.isPluginEnabled(webbrowser.PluginID) {
		return nil
	}
	return SnapshotBrowserTabsForContext(h.Service(), sessionID)
}

// SyncSurfaceMount 同步原生视图表面的桌面 WebView 挂载序号与弹出窗工厂（须在 UI 主线程调用）。
func (h *Host) SyncSurfaceMount(v pluginsurface.View, isPanel bool) {
	svc := h.Service()
	if svc == nil {
		return
	}
	winID := strings.TrimSpace(v.WindowID)
	var newWV func(mygo.WebViewOptions) *mygo.WebView
	if isPanel && v.TabID > 0 && h.deps.PanelCtrl != nil {
		popout, resolvedWin, _, resolvedWV := h.deps.PanelCtrl.ResolveWebViewTarget(v.TabID, nil)
		winID = cmp.Or(winID, resolvedWin)
		if popout || resolvedWV != nil {
			newWV = resolvedWV
		}
	}
	if winID == "" {
		if v.Popout {
			winID = cmp.Or(v.SurfaceID, fmt.Sprintf("panel-tab-%d", v.TabID))
		} else {
			winID = state.MainWindowID
		}
	}
	SyncWebHostSurfaceMount(
		svc,
		h.WebLease(v.PluginID),
		h.registerPluginInstanceCleanup,
		v.SurfaceID,
		isPanel,
		max(uint64(1), v.MountSeq),
		winID,
		v.Popout,
		newWV,
	)
}

// SyncPanelSurfaceMount 在面板弹出或回嵌迁移窗口时同步桌面 WebView 面板表面挂载序号与窗口工厂。
func (h *Host) SyncPanelSurfaceMount(
	pluginID, surfaceID string,
	minSeq uint64,
	winID string,
	popout bool,
	newWV func(mygo.WebViewOptions) *mygo.WebView,
) {
	if h == nil {
		return
	}
	SyncWebHostSurfaceMount(
		h.Service(),
		h.WebLease(pluginID),
		h.registerPluginInstanceCleanup,
		surfaceID,
		true,
		minSeq,
		winID,
		popout,
		newWV,
	)
}

// OnTurnStarted 在会话新一轮对话开始时释放残留 Agent 锁并清除本轮用户主动收起抑制态。
func (h *Host) OnTurnStarted(sid string) {
	if h == nil {
		return
	}
	svc := h.Service()
	if svc == nil {
		return
	}
	poolSID, actor := svc.BrowserManager().ResolveActor(sid, "", "")
	svc.BrowserManager().ReleaseAgentLockForActor(sid, actor.ID, "turn_started")
	if h.deps.RT != nil {
		h.deps.RT.PostUI(func() { h.browserCtrl.ClearUserDismissed(poolSID) })
	}
}

// OnTurnFinished 在会话轮次结束时通知内置浏览器管理器收敛本轮代理状态。
func (h *Host) OnTurnFinished(sid string) {
	if h == nil {
		return
	}
	if svc := h.Service(); svc != nil && svc.BrowserManager() != nil {
		svc.BrowserManager().OnTurnFinished(sid)
	}
}

// OnSessionDeleted 在主线程清理被删除会话关联的检视轮询、浏览器句柄、本地 HTML 令牌及控制器映射。
func (h *Host) OnSessionDeleted(sid string) {
	if h == nil {
		return
	}
	h.CancelInspectPoller(sid)
	if svc := h.Service(); svc != nil {
		svc.BrowserManager().OnSessionDeleted(sid)
		svc.RevokeLocalHTMLBySession(sid)
	}
	h.browserCtrl.OnSessionDeleted(sid)
}

// RevokePluginBefore 撤销指定插件截止 maxInstanceGen（含）前的全部检视轮询与桌面 Web 租约。
func (h *Host) RevokePluginBefore(pluginID string, maxInstanceGen uint64) {
	if h == nil {
		return
	}
	h.CancelInspectPollersByPluginBefore(pluginID, maxInstanceGen)
	if svc := h.Service(); svc != nil {
		svc.RevokePluginBefore(pluginID, maxInstanceGen)
	}
}

// SyncBrowserSearchRunner 按 plume.browser 当前启停态同步绑定或解绑后台 WebView 搜索与动态页渲染器。
func (h *Host) SyncBrowserSearchRunner() {
	if h == nil || h.deps.RT == nil || h.deps.RT.Ext == nil || h.deps.RT.Ext.ExtBundle == nil {
		return
	}
	svc := h.Service()
	enabled := svc != nil && h.isPluginEnabled(webbrowser.PluginID)
	var runner *deskweb.SearchRunner
	if svc != nil {
		runner = svc.SearchRunner()
		if runner != nil {
			runner.SetEnabled(enabled)
		}
	}
	if !enabled {
		runner = nil
	}
	if h.deps.RT.Ext.ExtBundle.SearchEngine != nil {
		h.deps.RT.Ext.ExtBundle.SearchEngine.SetBrowserBackend(runner)
	}
	if h.deps.RT.Ext.ExtBundle.Fetcher != nil {
		h.deps.RT.Ext.ExtBundle.Fetcher.SetBrowserRenderer(runner)
	}
	if svc == nil {
		return
	}
	if enabled {
		if svc.ConsumeCleanupIndexError() != nil {
			h.deps.RT.Dispatch(func() {
				h.pushToast(ui.Toast{Title: locales.BrowserSettingsChromeCleanupFailed(), Type: "warning"})
			})
		}
		if settings := svc.BrowserSettings(); settings != nil && settings.LoadErr() != nil {
			if settings.ConsumeLoadErrNotice() != nil {
				h.deps.RT.Dispatch(func() {
					h.pushToast(ui.Toast{Title: locales.BrowserSettingsLoadFailed(), Type: "warning"})
				})
			}
			return
		}
		if apply := svc.ReconcileChromeSyncOnStartup(); apply != nil {
			life := svc.LifeCtx()
			// Chrome 同步后台应用结果由 OnChromeSyncStatus 回调通知设置页。
			h.deps.RT.Spawn(func() { _ = apply(life) })
		}
	} else if stop := svc.ChromeSyncer().RequestStop(); stop != nil {
		h.deps.RT.Spawn(stop)
	}
}

// ResolveBrowserWorkspacePool 将子智能体会话自动归入顶层父会话的共享浏览器工作区池，
// 并保留其独立 AgentID、标题与确定性色槽。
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

// SnapshotBrowserTabsForContext 返回指定会话池下全部内置浏览器标签的只读摘要，供发轮上下文注入。
func SnapshotBrowserTabsForContext(svc *deskweb.Service, sessionID string) []turnhost.BrowserPanelTabSnapshot {
	if svc == nil || svc.BrowserManager() == nil {
		return nil
	}
	raw := svc.BrowserManager().SnapshotSessionTabs(sessionID)
	if len(raw) == 0 {
		return nil
	}
	out := make([]turnhost.BrowserPanelTabSnapshot, 0, len(raw))
	for _, t := range raw {
		out = append(out, turnhost.BrowserPanelTabSnapshot{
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
