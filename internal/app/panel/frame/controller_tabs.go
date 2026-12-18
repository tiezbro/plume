// controller_tabs.go 实现 Controller 的标签打开、切换、关闭核心流程与布局索引维护。
package frame

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	stateprefs "plume/internal/app/state/prefs"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/infra/locales"
)

// Open 按 OpenRequest 统一执行单实例复用、多实例新建、开始页原地替换、叶子初始化、显隐切换与单点落盘。
func (c *Controller) Open(req OpenRequest) (statewf.PanelTabRef, bool) {
	if c == nil {
		return statewf.PanelTabRef{}, false
	}
	c.flushClosingGhost()
	kindStr := c.normalizePanelKind(string(req.Kind))
	if kindStr == "" || isDeprecatedLegacyPanelKind(kindStr) {
		return statewf.PanelTabRef{}, false
	}
	kind := state.PanelTabKind(kindStr)

	scope := c.resolveRequestScope(req.Scope)
	sid := scope.SessionID
	layout := c.ensureHydratedLayout(scope)

	explicitKey := c.normalizePanelKind(req.Key)
	multiple, spec, specOK := c.resolveKindMultiplicity(kind, req.Multiple)
	prevActive, hadPrev := c.activeTabInLayout(layout)

	// 1. 优先按显式稳定 Key 复用，其次对单实例面板按 Kind 复用。
	if existing, ok := c.findReusableTab(layout, kindStr, explicitKey, multiple); ok {
		if !req.Background && hadPrev && prevActive.Kind == string(state.PanelStart) && prevActive.ID != existing.ID {
			c.dropActiveStartTabInLayout(layout)
		}
		if req.OpenPanel {
			layout.Open = true
		}
		c.updateTabShellMeta(existing.ID, req.Title, req.Icon)
		if !req.Background {
			layout.ActiveTabID = existing.ID
			c.header.RevealActiveTab = true
			if hadPrev && prevActive.ID != existing.ID && prevActive.Kind != string(state.PanelStart) {
				c.setTabVisible(prevActive, false)
			}
			visible := layout.Open && sid == c.activeScope.SessionID
			c.setTabVisible(existing, visible)
			if existing.Kind == string(state.PanelTerminal) && visible {
				c.focusTerminalByID(existing.ID)
			}
		}
		if !req.SkipPersist {
			c.PersistScope(sid)
		}
		if !req.SkipNotify {
			c.notifyPanelLayout()
		}
		return existing, true
	}

	// 1.5 单实例或显式 Key 的插件面板若已弹出独立副窗，再次打开时优先聚焦已有副窗而非在主窗克隆重复标签。
	if dt := c.findReusableDetachedTab(sid, kindStr, explicitKey, multiple); dt != nil {
		if trimmed := strings.TrimSpace(req.Title); trimmed != "" {
			dt.Title = trimmed
		}
		if req.Icon != nil {
			dt.Icon = req.Icon
		}
		c.updateTabShellMeta(dt.Ref.ID, req.Title, req.Icon)
		if !req.Background && c.host != nil && c.host.FocusPopoutWindowByTabID != nil {
			c.host.FocusPopoutWindowByTabID(dt.Ref.ID)
		}
		if !req.SkipNotify {
			c.notifyPanelLayout()
		}
		return dt.Ref, true
	}

	// 2. 分配新 ID 与稳定不重复 Key，并对注册叶子执行 Restore（失败则不挂坏标签）。
	tabID := c.allocTabID()
	key := c.allocateUniqueTabKey(layout, kindStr, explicitKey, req.InitialBlob)
	ref := statewf.PanelTabRef{ID: tabID, Kind: kindStr, Owner: scope, Key: key}
	if leaf := c.leafForKind(kind); leaf != nil && !req.SkipRestore {
		ver := req.RestoreVersion
		if ver == 0 && len(req.InitialBlob) > 0 {
			ver = statewf.PanelRestoreVersionV1
		}
		if err := leaf.Restore(ref, ver, req.InitialBlob); err != nil {
			return statewf.PanelTabRef{}, false
		}
	}

	meta := &tabShellMeta{
		Title: strings.TrimSpace(req.Title),
		Icon:  req.Icon,
	}
	var mountSeq uint64
	if c.isContractPluginKind(kind) {
		if specOK {
			if meta.Title == "" {
				meta.Title = strings.TrimSpace(spec.Title)
			}
			if meta.Icon == nil {
				meta.Icon = spec.Icon
			}
		}
		if meta.Title == "" {
			meta.Title = kindStr
		}
		mountSeq = c.nextMountSeqValue()
		meta.MountSeq = mountSeq
	}
	c.tabShell[tabID] = meta

	// 3. 非开始页前台打开时原地替换当前激活或唯一开始页，避免残留空开始页。
	replacedStart := false
	if kind != state.PanelStart && !req.Background {
		replacedStart = c.replaceStartTabInLayout(layout, ref)
	}
	if !replacedStart {
		layout.Tabs = append(layout.Tabs, ref)
	}

	if req.OpenPanel {
		layout.Open = true
	}
	if !req.Background {
		layout.ActiveTabID = ref.ID
		c.header.RevealActiveTab = true
		if hadPrev && prevActive.ID != ref.ID && prevActive.Kind != string(state.PanelStart) {
			c.setTabVisible(prevActive, false)
		}
		visible := layout.Open && sid == c.activeScope.SessionID
		c.setTabVisible(ref, visible)
		if kind == state.PanelTerminal && visible {
			c.focusTerminalByID(ref.ID)
		} else if sid == c.activeScope.SessionID {
			c.pendingTermFocusID = 0
		}
	} else {
		if layout.ActiveTabID == 0 {
			layout.ActiveTabID = ref.ID
		}
		c.setTabVisible(ref, false)
	}

	if mountSeq > 0 {
		// 必须在 tabShell 与 layout.Tabs 提交完成后再触发回调，保证外部查询 TabByID/TabMountSeq 一致。
		c.notifyMountSeq(tabID, kindStr, scope.WindowID, false, mountSeq)
	}
	if !req.SkipPersist {
		c.PersistScope(sid)
	}
	if !req.SkipNotify {
		c.notifyPanelLayout()
	}
	return ref, true
}

// openAndSelectTab 展开指定停靠标签所属面板并激活该标签；
// 只要展开态、激活项或标签集合任一变化，即统一单点落盘并发送含 DomainLayout 的布局通知。
func (c *Controller) openAndSelectTab(tabID int, dropStart bool) bool {
	if c == nil || tabID <= 0 {
		return false
	}
	c.flushClosingGhost()
	sid, layout, idx := c.findDockedTab(tabID)
	if layout == nil || idx < 0 {
		return false
	}
	wasOpen := layout.Open
	wasActive := layout.ActiveTabID == tabID
	tabsBefore := len(layout.Tabs)

	if dropStart {
		if prev, ok := c.activeTabInLayout(layout); ok && prev.Kind == string(state.PanelStart) && prev.ID != tabID {
			c.dropActiveStartTabInLayout(layout)
		}
	}
	_, layout, idx = c.findDockedTab(tabID)
	if layout == nil || idx < 0 {
		return false
	}
	target := layout.Tabs[idx]
	c.CloseAddMenu()
	c.resetLayoutTransientInteractions(layout)

	isActiveScope := sid == c.activeScope.SessionID
	if !wasActive {
		if prev, ok := c.activeTabInLayout(layout); ok && prev.ID != tabID {
			c.setTabVisible(prev, false)
		}
		layout.ActiveTabID = tabID
	}
	layout.Open = true
	c.header.RevealActiveTab = true
	if isActiveScope {
		c.setTabVisible(target, true)
		if target.Kind == string(state.PanelTerminal) {
			c.focusTerminalByID(target.ID)
		} else {
			c.pendingTermFocusID = 0
		}
	}

	if !wasOpen || !wasActive || len(layout.Tabs) != tabsBefore {
		c.PersistScope(sid)
		c.notifyPanelLayout()
	} else {
		c.notifyPanelOverlay()
	}
	return true
}

// Select 激活指定停靠标签，对称切换旧/新激活标签可见态、单点落盘并按需聚焦终端。
func (c *Controller) Select(tabID int) bool {
	if c == nil || tabID <= 0 {
		return false
	}
	c.flushClosingGhost()
	sid, layout, idx := c.findDockedTab(tabID)
	if layout == nil || idx < 0 {
		return false
	}
	target := layout.Tabs[idx]
	c.CloseAddMenu()
	c.resetLayoutTransientInteractions(layout)

	isActiveScope := sid == c.activeScope.SessionID
	if layout.ActiveTabID == tabID {
		c.header.RevealActiveTab = true
		if layout.Open && isActiveScope {
			c.setTabVisible(target, true)
			if target.Kind == string(state.PanelTerminal) {
				c.focusTerminalByID(target.ID)
			}
		}
		c.notifyPanelOverlay()
		return true
	}

	if prev, ok := c.activeTabInLayout(layout); ok && prev.ID != tabID {
		c.setTabVisible(prev, false)
	}
	layout.ActiveTabID = tabID
	c.header.RevealActiveTab = true
	if layout.Open && isActiveScope {
		c.setTabVisible(target, true)
		if target.Kind == string(state.PanelTerminal) {
			c.focusTerminalByID(target.ID)
		} else {
			c.pendingTermFocusID = 0
		}
	}
	c.PersistScope(sid)
	c.notifyPanelLayout()
	return true
}

// Close 关闭指定停靠或已弹出标签；非 force 时按需触发运行中终端或插件关闭确认拦截，
// 确认关闭后对称释放叶子/插件资源、收起空面板、恢复焦点并单点落盘。
func (c *Controller) Close(tabID int, force bool) bool {
	if c == nil || tabID <= 0 {
		return false
	}
	var (
		ref        statewf.PanelTabRef
		sid        string
		layout     *scopeLayout
		idx        int
		isDetached bool
	)
	if dt := c.detached[tabID]; dt != nil {
		ref = dt.Ref
		sid = dt.OriginOwner.SessionID
		isDetached = true
	} else {
		sid, layout, idx = c.findDockedTab(tabID)
		if layout == nil || idx < 0 {
			return false
		}
		ref = layout.Tabs[idx]
	}

	c.CloseAddMenu()
	if !force {
		if ref.Kind == string(state.PanelTerminal) && c.terminalNeedsCloseConfirm != nil && c.terminalNeedsCloseConfirm(tabID) {
			if c.mainWin != nil {
				c.mainWin.Confirms.TerminalClose = &state.TerminalCloseConfirmState{
					TabID: tabID,
					Title: c.TabLabelFor(ref, locales.In(currentLocale())),
				}
				c.mainWin.SyncConfirmDialogSignals()
			}
			c.notifyPanelOverlay()
			return false
		}
		if c.interceptPluginPanelClose(ref) {
			c.notifyPanelOverlay()
			return false
		}
	}

	wasFocused := !isDetached && sid == c.activeScope.SessionID && c.PanelFocusWithin()
	isActiveScope := sid == c.activeScope.SessionID
	keepGhost := !isDetached && isActiveScope && layout.Open && len(layout.Tabs) == 1 &&
		!c.reduceMotion() && c.panelHandle.Valid() && c.panelHandle.Bounds().W >= 1 &&
		isBuiltinPanelKind(state.PanelTabKind(ref.Kind))

	c.flushClosingGhost()
	c.setTabVisible(ref, false)
	if keepGhost {
		ghost := &panelClosingGhost{
			sessionID:  sid,
			tab:        ref,
			slots:      c.buildHeaderSlotsSnapshot(locales.In(currentLocale())),
			activeKey:  panelHeaderSlotKey{id: ref.ID, kind: ref.Kind},
			showPopout: ref.Kind != string(state.PanelStart),
		}
		if uiCtx := currentUIContext(); uiCtx != nil {
			ghost.cancelFlush = uiCtx.After(480*time.Millisecond, c.flushClosingGhost)
		}
		c.closingGhost = ghost
	} else {
		c.disposeTab(ref)
		delete(c.tabShell, tabID)
	}

	if isDetached {
		delete(c.detached, tabID)
		if c.host != nil && c.host.ClosePopoutWindowByTabID != nil {
			c.host.ClosePopoutWindowByTabID(tabID, false)
		}
		c.notifyPanelLayout()
		return true
	}

	layout.Tabs = append(layout.Tabs[:idx], layout.Tabs[idx+1:]...)
	if len(layout.Tabs) == 0 {
		layout.ActiveTabID = 0
		layout.Open = false
		layout.Maximized = false
		if isActiveScope {
			c.header.Maximized = false
			c.pendingTermFocusID = 0
		}
		c.PersistScope(sid)
		if wasFocused && !c.hasFocusBlocker() {
			c.focusActivePaneComposer()
		}
		c.notifyPanelLayout()
		return true
	}

	if layout.ActiveTabID == tabID {
		nextIdx := min(idx, len(layout.Tabs)-1)
		next := layout.Tabs[nextIdx]
		layout.ActiveTabID = next.ID
		if layout.Open && isActiveScope {
			c.setTabVisible(next, true)
			if next.Kind == string(state.PanelTerminal) {
				c.focusTerminalByID(next.ID)
			} else {
				c.pendingTermFocusID = 0
			}
		}
	}
	c.PersistScope(sid)
	c.notifyPanelLayout()
	return true
}

func (c *Controller) allocTabID() int {
	c.nextTabID++
	return c.nextTabID
}

func (c *Controller) nextMountSeqValue() uint64 {
	c.nextMountSeq++
	return c.nextMountSeq
}

func (c *Controller) notifyMountSeq(tabID int, kind, windowID string, popout bool, mountSeq uint64) {
	if c != nil && c.host != nil && c.host.OnPanelTabMountSeq != nil && tabID > 0 && mountSeq > 0 {
		c.host.OnPanelTabMountSeq(tabID, kind, windowID, popout, mountSeq)
	}
}

func (c *Controller) syncStageGeometry() {
	if c != nil && c.host != nil && c.host.SyncStageGeometry != nil {
		c.host.SyncStageGeometry()
	}
}

func (c *Controller) notifyPanelLayout() {
	if c != nil && c.signals != nil {
		c.signals.Notify(kit.DomainPanel, kit.DomainLayout, kit.DomainOverlays)
	}
}

func (c *Controller) notifyPanelOverlay() {
	if c != nil && c.signals != nil {
		c.signals.Notify(kit.DomainPanel, kit.DomainOverlays)
	}
}

func (c *Controller) notifyPlugins() {
	if c != nil && c.signals != nil {
		c.signals.Notify(kit.DomainPlugins)
	}
}

func (c *Controller) resolveRequestScope(raw statewf.PanelOwnerKey) statewf.PanelOwnerKey {
	if raw == (statewf.PanelOwnerKey{}) {
		return normalizeMainScope(c.activeScope)
	}
	return normalizeMainScope(raw)
}

func normalizeMainScope(scope statewf.PanelOwnerKey) statewf.PanelOwnerKey {
	norm := scope.Normalized()
	if norm.WindowID == "" {
		norm.WindowID = state.MainWindowID
	}
	return norm
}

func (c *Controller) ensureLayout(sessionID string) *scopeLayout {
	sid := strings.TrimSpace(sessionID)
	if c.layouts == nil {
		c.layouts = map[string]*scopeLayout{}
	}
	if layout := c.layouts[sid]; layout != nil {
		return layout
	}
	var width float32
	if c.prefs != nil && c.prefs.PanelSessions != nil {
		width = c.prefs.PanelSessions[sid].Width
	}
	layout := &scopeLayout{
		Width:         width,
		VerticalShare: paneDefaultShare,
	}
	c.layouts[sid] = layout
	return layout
}

func (c *Controller) currentLayout() *scopeLayout {
	return c.ensureLayout(c.activeScope.SessionID)
}

func (c *Controller) activeTabInLayout(layout *scopeLayout) (statewf.PanelTabRef, bool) {
	if layout == nil || len(layout.Tabs) == 0 {
		return statewf.PanelTabRef{}, false
	}
	for _, ref := range layout.Tabs {
		if ref.ID == layout.ActiveTabID {
			return ref, true
		}
	}
	layout.ActiveTabID = layout.Tabs[0].ID
	return layout.Tabs[0], true
}

func (c *Controller) findDockedTab(tabID int) (string, *scopeLayout, int) {
	activeSID := c.activeScope.SessionID
	if layout := c.layouts[activeSID]; layout != nil {
		for i, ref := range layout.Tabs {
			if ref.ID == tabID {
				return activeSID, layout, i
			}
		}
	}
	for _, sid := range c.sortedLayoutSessionIDs() {
		if sid == activeSID {
			continue
		}
		layout := c.layouts[sid]
		if layout == nil {
			continue
		}
		for i, ref := range layout.Tabs {
			if ref.ID == tabID {
				return sid, layout, i
			}
		}
	}
	return "", nil, -1
}

func (c *Controller) sortedLayoutSessionIDs() []string {
	if c == nil || len(c.layouts) == 0 {
		return nil
	}
	sids := make([]string, 0, len(c.layouts))
	for sid := range c.layouts {
		sids = append(sids, sid)
	}
	slices.Sort(sids)
	return sids
}

func (c *Controller) sortedDetachedIDs() []int {
	if c == nil || len(c.detached) == 0 {
		return nil
	}
	ids := make([]int, 0, len(c.detached))
	for id := range c.detached {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func (c *Controller) dropActiveStartTabInLayout(layout *scopeLayout) {
	if layout == nil {
		return
	}
	cur, ok := c.activeTabInLayout(layout)
	if !ok || cur.Kind != string(state.PanelStart) {
		return
	}
	for i, existing := range layout.Tabs {
		if existing.ID == cur.ID {
			layout.Tabs = append(layout.Tabs[:i], layout.Tabs[i+1:]...)
			delete(c.tabShell, existing.ID)
			return
		}
	}
}

func (c *Controller) replaceStartTabInLayout(layout *scopeLayout, replacement statewf.PanelTabRef) bool {
	if layout == nil {
		return false
	}
	if cur, ok := c.activeTabInLayout(layout); ok && cur.Kind == string(state.PanelStart) {
		for i, existing := range layout.Tabs {
			if existing.ID == cur.ID {
				delete(c.tabShell, existing.ID)
				layout.Tabs[i] = replacement
				return true
			}
		}
	}
	if len(layout.Tabs) == 1 && layout.Tabs[0].Kind == string(state.PanelStart) {
		delete(c.tabShell, layout.Tabs[0].ID)
		layout.Tabs[0] = replacement
		return true
	}
	return false
}

func (c *Controller) appendStartTab(layout *scopeLayout) statewf.PanelTabRef {
	tabID := c.allocTabID()
	ref := statewf.PanelTabRef{
		ID:    tabID,
		Kind:  string(state.PanelStart),
		Owner: c.activeScope,
		Key:   string(state.PanelStart),
	}
	c.tabShell[tabID] = &tabShellMeta{}
	layout.Tabs = append(layout.Tabs, ref)
	layout.ActiveTabID = tabID
	return ref
}

func (c *Controller) updateTabShellMeta(tabID int, title string, icon *ui.SVG) {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" && icon == nil {
		return
	}
	meta := c.tabShell[tabID]
	if meta == nil {
		meta = &tabShellMeta{}
		c.tabShell[tabID] = meta
	}
	if trimmed != "" {
		meta.Title = trimmed
	}
	if icon != nil {
		meta.Icon = icon
	}
}

func (c *Controller) normalizePanelKind(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if norm, ok := stateprefs.NormalizeLegacyPanelKind(trimmed); ok {
		if c.hasPluginPanelKind(norm) || !c.hasPluginPanelKind(trimmed) {
			return norm
		}
	}
	return trimmed
}

func (c *Controller) resolveKindMultiplicity(kind state.PanelTabKind, reqMultiple bool) (bool, statepluginsSpec, bool) {
	switch kind {
	case state.PanelTerminal, state.PanelPreview:
		return true, statepluginsSpec{}, false
	case state.PanelStart, state.PanelFiles, state.PanelGit, state.PanelPlan, state.PanelReview,
		state.PanelTasks, state.PanelTrace, panelSkinStudioKind:
		return false, statepluginsSpec{}, false
	default:
		spec, ok := c.findPluginPanelSpec(string(kind), locales.In(currentLocale()))
		if ok {
			return spec.Multiple, spec, true
		}
		return reqMultiple, statepluginsSpec{}, false
	}
}
