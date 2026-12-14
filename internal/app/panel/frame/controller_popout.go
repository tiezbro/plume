// controller_popout.go 实现跨窗弹出/回停靠（Detach/Dock）、契约面板 MountSeq 重挂、弹出 WebView 目标解析与目录双向对账。
package frame

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/panel/preview"
	"plume/internal/app/state"
	stateprefs "plume/internal/app/state/prefs"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/infra/locales"
)

// Detach 将指定停靠标签弹出至独立窗口：拒绝开始页，严格保留同一 TabRef{ID, Key} 使活资源零中断，
// 更新叶子归属并重置预览弹出态，递增契约面板 MountSeq，同时调整主窗剩余激活项并单点落盘。
func (c *Controller) Detach(tabID int, targetWindowID string) (statewf.PanelTabRef, bool) {
	if c == nil || tabID <= 0 {
		return statewf.PanelTabRef{}, false
	}
	sid, layout, idx := c.findDockedTab(tabID)
	if layout == nil || idx < 0 {
		return statewf.PanelTabRef{}, false
	}
	ref := layout.Tabs[idx]
	if ref.Kind == string(state.PanelStart) {
		return statewf.PanelTabRef{}, false
	}

	c.CloseAddMenu()
	c.resetLayoutTransientInteractions(layout)
	layout.Tabs = append(layout.Tabs[:idx], layout.Tabs[idx+1:]...)

	winID := strings.TrimSpace(targetWindowID)
	if winID == "" {
		winID = fmt.Sprintf("panel-tab-%d", tabID)
	}
	originOwner := ref.Owner.Normalized()
	if originOwner.WindowID == "" {
		originOwner.WindowID = state.MainWindowID
	}
	if originOwner.SessionID == "" {
		originOwner.SessionID = sid
	}
	detachedRef := ref.WithOwner(originOwner.WithWindow(winID))

	c.updateLeafTabOwner(detachedRef)
	if detachedRef.Kind == string(state.PanelPreview) && c.host != nil && c.host.Preview != nil {
		preview.ResetPopoutState(c.host.Preview, tabID, nil)
	}

	var title string
	var icon *ui.SVG
	meta := c.tabShell[tabID]
	if meta == nil {
		meta = &tabShellMeta{}
		c.tabShell[tabID] = meta
	}
	title = meta.Title
	icon = meta.Icon
	kind := state.PanelTabKind(detachedRef.Kind)
	var mountSeq uint64
	if c.isContractPluginKind(kind) {
		mountSeq = c.nextMountSeqValue()
		meta.MountSeq = mountSeq
	}

	c.detached[tabID] = &detachedTab{
		Ref:         detachedRef,
		OriginOwner: originOwner,
		Title:       title,
		Icon:        icon,
		MountSeq:    mountSeq,
	}

	isActiveScope := sid == c.activeScope.SessionID
	if len(layout.Tabs) == 0 {
		layout.ActiveTabID = 0
		layout.Open = false
		layout.Maximized = false
		if isActiveScope {
			c.header.Maximized = false
		}
	} else if layout.ActiveTabID == tabID {
		nextIdx := min(idx, len(layout.Tabs)-1)
		next := layout.Tabs[nextIdx]
		layout.ActiveTabID = next.ID
		if layout.Open && isActiveScope {
			c.setTabVisible(next, true)
		}
	}
	c.setTabVisible(detachedRef, true)
	if mountSeq > 0 {
		// 在 detached 与 layout 全部提交后再回调，确保回调内 HasPopoutTab/TabByID/ResolveWebViewTarget 状态一致。
		c.notifyMountSeq(tabID, detachedRef.Kind, winID, true, mountSeq)
	}
	c.PersistScope(sid)
	c.notifyPanelLayout()
	return detachedRef, true
}

// Dock 将已弹出标签收回主窗口：严格保持同一 TabRef{ID, Key}，递增契约面板 MountSeq，
// 若草稿弹出标签在主窗已切至正式会话时回停靠则归位至隐藏草稿槽并暂停媒体；否则归位至目标作用域展开激活。
func (c *Controller) Dock(tabID int, targetScope statewf.PanelOwnerKey) (statewf.PanelTabRef, bool) {
	if c == nil || tabID <= 0 {
		return statewf.PanelTabRef{}, false
	}
	dt := c.detached[tabID]
	if dt == nil {
		return statewf.PanelTabRef{}, false
	}
	delete(c.detached, tabID)
	c.CloseAddMenu()

	normTarget := normalizeMainScope(targetScope)
	destSID := normTarget.SessionID
	if dt.OriginOwner.SessionID == "" && c.activeScope.SessionID != "" {
		// 因为草稿弹出标签在主窗切入正式会话后不得串槽污染正式会话，所以固定归位隐藏草稿槽并置不可见暂停媒体。
		destSID = ""
	} else if destSID == "" {
		destSID = dt.OriginOwner.SessionID
	}

	dockOwner := statewf.PanelOwnerKey{
		WindowID:  state.MainWindowID,
		PaneID:    normTarget.PaneID,
		SessionID: destSID,
	}
	dockedRef := dt.Ref.WithOwner(dockOwner)
	c.updateLeafTabOwner(dockedRef)
	if dockedRef.Kind == string(state.PanelPreview) && c.host != nil && c.host.Preview != nil {
		preview.ResetPopoutState(c.host.Preview, tabID, nil)
	}

	meta := c.tabShell[tabID]
	if meta == nil {
		meta = &tabShellMeta{}
		c.tabShell[tabID] = meta
	}
	if dt.Title != "" {
		meta.Title = dt.Title
	}
	if dt.Icon != nil {
		meta.Icon = dt.Icon
	}
	kind := state.PanelTabKind(dockedRef.Kind)
	var mountSeq uint64
	if c.isContractPluginKind(kind) {
		mountSeq = c.nextMountSeqValue()
		meta.MountSeq = mountSeq
	}

	layout := c.ensureHydratedLayout(dockOwner)
	prevActive, hadPrev := c.activeTabInLayout(layout)

	// 单实例种类去重：彻底释放原停靠槽中同种类旧标签，再将弹出活标签归位。
	multiple, _, _ := c.resolveKindMultiplicity(kind, false)
	if !multiple {
		kept := layout.Tabs[:0]
		for _, existing := range layout.Tabs {
			if existing.Kind == dockedRef.Kind && existing.ID != dockedRef.ID {
				c.setTabVisible(existing, false)
				c.disposeTab(existing)
				delete(c.tabShell, existing.ID)
				if hadPrev && prevActive.ID == existing.ID {
					hadPrev = false
				}
				continue
			}
			kept = append(kept, existing)
		}
		layout.Tabs = kept
	}

	if !c.replaceStartTabInLayout(layout, dockedRef) {
		layout.Tabs = append(layout.Tabs, dockedRef)
	}
	layout.ActiveTabID = dockedRef.ID
	layout.Open = true

	if destSID == c.activeScope.SessionID {
		c.header.RevealActiveTab = true
		if hadPrev && prevActive.ID != dockedRef.ID && prevActive.Kind != string(state.PanelStart) {
			c.setTabVisible(prevActive, false)
		}
		c.setTabVisible(dockedRef, true)
		if kind == state.PanelTerminal {
			c.focusTerminalByID(dockedRef.ID)
		}
	} else {
		c.setTabVisible(dockedRef, false)
	}
	if mountSeq > 0 {
		// 在 detached 已删且 layout.Tabs 已写回后再触发回调，保证外部查询状态完全一致。
		c.notifyMountSeq(tabID, dockedRef.Kind, state.MainWindowID, false, mountSeq)
	}

	c.PersistScope(destSID)
	c.notifyPanelLayout()
	return dockedRef, true
}

// ReconcileCatalog 执行插件面板目录双向对账：清理已热停用插件的停靠与弹出标签，
// 并按原稳定 Key 与递增新 MountSeq 重挂已就绪的延迟插件标签。
func (c *Controller) ReconcileCatalog() bool {
	return c.reconcileCatalog(true)
}

// needsCatalogReconcile 以纯只读方式检测是否存在待清理的停用插件标签或待水合的延迟插件，绝不修改状态或发信号。
func (c *Controller) needsCatalogReconcile() bool {
	if c == nil || !c.bound {
		return false
	}
	for _, layout := range c.layouts {
		if layout == nil {
			continue
		}
		for _, ref := range layout.Tabs {
			kind := state.PanelTabKind(ref.Kind)
			if c.isContractPluginKind(kind) && !c.hasPluginPanelKind(ref.Kind) {
				return true
			}
		}
		for _, def := range layout.DeferredTabs {
			kindStr := c.normalizePanelKind(def.Kind)
			if c.hasPluginPanelKind(kindStr) {
				return true
			}
		}
	}
	for _, dt := range c.detached {
		if dt == nil {
			continue
		}
		kind := state.PanelTabKind(dt.Ref.Kind)
		if c.isContractPluginKind(kind) && !c.hasPluginPanelKind(dt.Ref.Kind) {
			return true
		}
	}
	return false
}

// scheduleReconcileCatalog 将目录对账延后到帧外 UI 队列执行，杜绝渲染/DynamicOn 期间触发 OwnedWrites、关窗或写盘。
func (c *Controller) scheduleReconcileCatalog() {
	if c == nil || c.reconcileScheduled || !c.needsCatalogReconcile() {
		return
	}
	uiCtx := currentUIContext()
	if uiCtx == nil {
		return
	}
	c.reconcileScheduled = true
	uiCtx.Post(func() {
		c.reconcileScheduled = false
		c.ReconcileCatalog()
	})
}

func (c *Controller) reconcileCatalog(notify bool) bool {
	if c == nil || !c.bound {
		return false
	}
	c.reconcileScheduled = false
	changed := false
	dirtyScopes := map[string]bool{}
	m := locales.In(currentLocale())

	// 1. 热停用清理：跨全部作用域清理已停用插件的停靠标签。
	for _, sid := range c.sortedLayoutSessionIDs() {
		layout := c.layouts[sid]
		if layout == nil || len(layout.Tabs) == 0 {
			continue
		}
		wasFocused := sid == c.activeScope.SessionID && c.PanelFocusWithin()
		kept := make([]statewf.PanelTabRef, 0, len(layout.Tabs))
		removedAny := false
		removedActive := false
		for _, ref := range layout.Tabs {
			kind := state.PanelTabKind(ref.Kind)
			if isBuiltinPanelKind(kind) || c.leafForKind(kind) != nil || c.hasPluginPanelKind(ref.Kind) {
				kept = append(kept, ref)
				continue
			}
			removedAny = true
			if ref.ID == layout.ActiveTabID {
				removedActive = true
			}
			c.setTabVisible(ref, false)
			c.disposeTab(ref)
			delete(c.tabShell, ref.ID)
		}
		if !removedAny {
			continue
		}
		changed = true
		dirtyScopes[sid] = true
		layout.Tabs = kept
		if len(layout.Tabs) == 0 {
			layout.ActiveTabID = 0
			layout.Open = false
			layout.Maximized = false
			if sid == c.activeScope.SessionID {
				c.header.Maximized = false
				c.pendingTermFocusID = 0
				if wasFocused && !c.hasFocusBlocker() {
					c.focusActivePaneComposer()
				}
			}
			continue
		}
		if removedActive {
			layout.ActiveTabID = layout.Tabs[0].ID
			if layout.Open && sid == c.activeScope.SessionID {
				c.setTabVisible(layout.Tabs[0], true)
			}
		}
	}

	// 2. 热停用清理：关闭并释放已停用插件的独立弹出标签。
	for _, id := range c.sortedDetachedIDs() {
		dt := c.detached[id]
		if dt == nil {
			continue
		}
		kind := state.PanelTabKind(dt.Ref.Kind)
		if isBuiltinPanelKind(kind) || c.leafForKind(kind) != nil || c.hasPluginPanelKind(dt.Ref.Kind) {
			continue
		}
		changed = true
		c.setTabVisible(dt.Ref, false)
		c.disposeTab(dt.Ref)
		delete(c.tabShell, id)
		delete(c.detached, id)
		if c.host != nil && c.host.ClosePopoutWindowByTabID != nil {
			c.host.ClosePopoutWindowByTabID(id, false)
		}
	}

	// 3. 延迟就绪重挂：扫描全部作用域的 DeferredTabs，按原稳定 Key 与新 MountSeq 重挂已就绪插件。
	orderedSIDs := c.sortedLayoutSessionIDs()
	if activeSID := c.activeScope.SessionID; c.layouts[activeSID] != nil {
		reordered := make([]string, 0, len(orderedSIDs))
		reordered = append(reordered, activeSID)
		for _, sid := range orderedSIDs {
			if sid != activeSID {
				reordered = append(reordered, sid)
			}
		}
		orderedSIDs = reordered
	}

	for _, sid := range orderedSIDs {
		layout := c.layouts[sid]
		if layout == nil || len(layout.DeferredTabs) == 0 {
			continue
		}
		if c.rehydrateScopeDeferred(sid, layout, m) {
			changed = true
			dirtyScopes[sid] = true
		}
	}

	if len(dirtyScopes) > 0 {
		sids := make([]string, 0, len(dirtyScopes))
		for sid := range dirtyScopes {
			sids = append(sids, sid)
		}
		slices.Sort(sids)
		for _, sid := range sids {
			c.PersistScope(sid)
		}
	}
	if changed && notify {
		c.notifyPanelLayout()
	}
	return changed
}

func (c *Controller) rehydrateScopeDeferred(sid string, layout *scopeLayout, m locales.Messages) bool {
	wasDeferredOpen := layout.DeferredOpen
	deferredActive := strings.TrimSpace(layout.DeferredActiveKey)
	if norm, ok := stateprefs.NormalizeLegacyPanelKind(deferredActive); ok {
		deferredActive = norm
		layout.DeferredActiveKey = norm
	}

	prevActive, hadPrev := c.activeTabInLayout(layout)
	var remaining []state.SavedPanelTab
	rehydrated := false
	scope := statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: sid}
	if sid == c.activeScope.SessionID {
		scope = c.activeScope
	}

	type pendingRehydrateMount struct {
		tabID    int
		kind     string
		windowID string
		mountSeq uint64
	}
	var pendingMounts []pendingRehydrateMount

	pending := layout.DeferredTabs
	layout.DeferredTabs = nil
	for _, saved := range pending {
		kindStr := strings.TrimSpace(saved.Kind)
		if norm, ok := stateprefs.NormalizeLegacyPanelKind(kindStr); ok {
			kindStr = norm
			saved.Kind = norm
		}
		spec, specOK := c.findPluginPanelSpec(kindStr, m)
		if !specOK && !c.hasPluginPanelKind(kindStr) {
			remaining = append(remaining, saved)
			continue
		}

		savedKey := strings.TrimSpace(saved.Key)
		if normKey, ok := stateprefs.NormalizeLegacyPanelKind(savedKey); ok {
			savedKey = normKey
		}

		if !spec.Multiple {
			if existing, ok := findRefByKind(layout.Tabs, kindStr); ok {
				if deferredActive != "" && (deferredActive == savedKey || deferredActive == kindStr || deferredActive == existing.Key) {
					if hadPrev && prevActive.ID != existing.ID {
						c.setTabVisible(prevActive, false)
					}
					layout.ActiveTabID = existing.ID
					deferredActive = ""
					layout.DeferredActiveKey = ""
					rehydrated = true
				}
				continue
			}
		}

		tabID := c.allocTabID()
		mountSeq := c.nextMountSeqValue()
		key := c.allocateUniqueTabKey(layout, kindStr, savedKey, saved.RestoreBlob)
		title := strings.TrimSpace(spec.Title)
		if title == "" {
			title = strings.TrimSpace(saved.Title)
		}
		if title == "" {
			title = kindStr
		}
		ref := statewf.PanelTabRef{ID: tabID, Kind: kindStr, Owner: scope, Key: key}
		c.tabShell[tabID] = &tabShellMeta{
			Title:    title,
			Icon:     spec.Icon,
			MountSeq: mountSeq,
		}
		layout.Tabs = append(layout.Tabs, ref)
		pendingMounts = append(pendingMounts, pendingRehydrateMount{
			tabID:    tabID,
			kind:     kindStr,
			windowID: scope.WindowID,
			mountSeq: mountSeq,
		})
		if layout.ActiveTabID == 0 || (deferredActive != "" && (deferredActive == savedKey || deferredActive == kindStr || deferredActive == key)) {
			if hadPrev && prevActive.ID != tabID {
				c.setTabVisible(prevActive, false)
			}
			layout.ActiveTabID = tabID
			if deferredActive != "" && (deferredActive == savedKey || deferredActive == kindStr || deferredActive == key) {
				deferredActive = ""
				layout.DeferredActiveKey = ""
			}
		}
		rehydrated = true
	}

	layout.DeferredTabs = remaining
	if len(remaining) == 0 {
		layout.DeferredOpen = false
		layout.DeferredActiveKey = ""
	}
	if !rehydrated {
		return false
	}

	if len(layout.Tabs) > 0 && (wasDeferredOpen || (c.prefs != nil && c.prefs.PanelSessions[sid].Open)) {
		layout.Open = true
	}
	for _, ev := range pendingMounts {
		c.notifyMountSeq(ev.tabID, ev.kind, ev.windowID, false, ev.mountSeq)
	}
	if sid == c.activeScope.SessionID {
		if act, ok := c.activeTabInLayout(layout); ok {
			c.setTabVisible(act, layout.Open)
		}
		c.syncStageGeometry()
	}
	return true
}

// BindPopoutWebViewFactory 为已弹出标签绑定或解绑其所属独立窗口的 WebView 工厂，并同步更新预览面板弹出态。
func (c *Controller) BindPopoutWebViewFactory(
	tabID int,
	newWV func(mygo.WebViewOptions) (*mygo.WebView, error),
) {
	if c == nil || tabID <= 0 {
		return
	}
	if dt := c.detached[tabID]; dt != nil {
		dt.NewWebView = newWV
	}
	if c.host != nil && c.host.Preview != nil {
		preview.ResetPopoutState(c.host.Preview, tabID, newWV)
	}
}

// ResolveWebViewTarget 为预览与插件面板解析指定 tabID 的窗口归属、会话 ID 与 WebView 工厂。
func (c *Controller) ResolveWebViewTarget(
	tabID int,
	fallback func(mygo.WebViewOptions) (*mygo.WebView, error),
) (popout bool, windowID, sessionID string, newWV func(mygo.WebViewOptions) *mygo.WebView) {
	if c != nil && tabID > 0 {
		if dt := c.detached[tabID]; dt != nil {
			popout = true
			windowID = strings.TrimSpace(dt.Ref.Owner.WindowID)
			if windowID == "" {
				windowID = fmt.Sprintf("panel-tab-%d", tabID)
			}
			sessionID = strings.TrimSpace(dt.OriginOwner.SessionID)
			if sessionID == "" {
				sessionID = strings.TrimSpace(dt.Ref.Owner.SessionID)
			}
			factory := dt.NewWebView
			if factory == nil {
				factory = fallback
			}
			return true, windowID, sessionID, wrapWebViewFactory(factory)
		}
	}
	sessionID = c.currentPanelSessionID()
	rawFactory := fallback
	if rawFactory == nil && c != nil && c.hostBridge != nil {
		rawFactory = c.hostBridge.NewWebView
	}
	return false, state.MainWindowID, sessionID, wrapWebViewFactory(rawFactory)
}
