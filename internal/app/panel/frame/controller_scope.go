// controller_scope.go 实现 Controller 的作用域切换恢复、草稿转正、会话删除、单一写 Owner 落盘与分屏稳定策略。
package frame

import (
	"bytes"
	"strings"

	"plume/internal/app/panel/preview"
	"plume/internal/app/state"
	stateprefs "plume/internal/app/state/prefs"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/infra/locales"
)

// ActivateScope 切换主窗口当前激活面板作用域：先暂停旧作用域激活标签并重置瞬态交互，
// 再直接复用已水合内存态或从 preferences.json 单轨恢复目标作用域的标签与延迟插件队列。
func (c *Controller) ActivateScope(scope statewf.PanelOwnerKey) {
	if c == nil {
		return
	}
	c.flushClosingGhost()
	target := normalizeMainScope(scope)
	prevSID := c.activeScope.SessionID
	if prevLayout := c.layouts[prevSID]; prevLayout != nil && (prevSID != target.SessionID || !prevLayout.Hydrated) {
		if prevTab, ok := c.activeTabInLayout(prevLayout); ok {
			c.setTabVisible(prevTab, false)
		}
		c.resetLayoutTransientInteractions(prevLayout)
	}
	c.CloseAddMenu()
	c.ResetHeaderTransient()

	c.activeScope = target
	sid := target.SessionID
	c.startPane.SyncSession(sid)

	if live := c.layouts[sid]; live != nil && live.Hydrated {
		c.header.Maximized = live.Maximized && live.Open
		if act, ok := c.activeTabInLayout(live); ok {
			c.setTabVisible(act, live.Open)
		}
		c.syncStageGeometry()
		return
	}

	c.header.Maximized = false
	layout := c.ensureHydratedLayout(target)
	layout.Maximized = false
	if act, ok := c.activeTabInLayout(layout); ok {
		c.setTabVisible(act, layout.Open)
	}
	c.syncStageGeometry()
}

// ensureHydratedLayout 确保目标作用域已完成 preferences.json 首次单轨恢复，
// 防止后台会话未水合时被 Open/Dock 误置 Hydrated=true 覆盖抹除历史已保存标签。
func (c *Controller) ensureHydratedLayout(scope statewf.PanelOwnerKey) *scopeLayout {
	target := normalizeMainScope(scope)
	sid := target.SessionID
	layout := c.ensureLayout(sid)
	if layout.Hydrated {
		return layout
	}
	layout.Hydrated = true
	if c.app.Prefs.PanelSessions == nil {
		return layout
	}
	saved, ok := c.app.Prefs.PanelSessions[sid]
	if !ok {
		return layout
	}
	if layout.Width <= 0 && saved.Width > 0 {
		layout.Width = saved.Width
	}
	c.hydrateLayoutFromSaved(layout, target, saved)
	return layout
}

func (c *Controller) hydrateLayoutFromSaved(
	layout *scopeLayout,
	scope statewf.PanelOwnerKey,
	saved state.SavedPanelState,
) {
	sid := scope.SessionID
	wantActiveKey := c.normalizePanelKind(saved.ActiveKey)

	type pendingMountEvent struct {
		tabID    int
		kind     string
		windowID string
		mountSeq uint64
	}
	var pendingMounts []pendingMountEvent

	var restored []statewf.PanelTabRef
	var deferred []state.SavedPanelTab
	deferredActiveKey := ""
	usedKeys := map[string]struct{}{}
	deferredSeen := map[string]struct{}{}
	activeID := 0
	m := locales.In(currentLocale())

	for _, rawSaved := range saved.Tabs {
		kindStr := c.normalizePanelKind(rawSaved.Kind)
		if kindStr == "" || isDeprecatedLegacyPanelKind(kindStr) {
			continue
		}
		kind := state.PanelTabKind(kindStr)
		if kind == state.PanelStart {
			continue
		}

		explicitKey := c.normalizePanelKind(rawSaved.Key)

		if leaf := c.leafForKind(kind); leaf != nil {
			if !isMultiInstanceBuiltinKind(kind) {
				if existing, ok := findRefByKind(restored, kindStr); ok {
					if matchesActiveKey(existing, explicitKey, kindStr, wantActiveKey) {
						activeID = existing.ID
					}
					continue
				}
			}
			key := allocateKeyWithUsed(kindStr, explicitKey, rawSaved.RestoreBlob, usedKeys)
			tabID := c.allocTabID()
			ref := statewf.PanelTabRef{ID: tabID, Kind: kindStr, Owner: scope, Key: key}
			ver := rawSaved.RestoreVersion
			if ver == 0 && len(rawSaved.RestoreBlob) > 0 {
				ver = statewf.PanelRestoreVersionV1
			}
			if err := leaf.Restore(ref, ver, rawSaved.RestoreBlob); err != nil {
				continue
			}
			usedKeys[key] = struct{}{}
			c.tabShell[tabID] = &tabShellMeta{Title: strings.TrimSpace(rawSaved.Title)}
			restored = append(restored, ref)
			if matchesActiveKey(ref, explicitKey, kindStr, wantActiveKey) {
				activeID = ref.ID
			}
			continue
		}

		if kind == state.PanelTasks || kind == state.PanelTrace {
			if existing, ok := findRefByKind(restored, kindStr); ok {
				if matchesActiveKey(existing, explicitKey, kindStr, wantActiveKey) {
					activeID = existing.ID
				}
				continue
			}
			key := allocateKeyWithUsed(kindStr, explicitKey, nil, usedKeys)
			tabID := c.allocTabID()
			ref := statewf.PanelTabRef{ID: tabID, Kind: kindStr, Owner: scope, Key: key}
			usedKeys[key] = struct{}{}
			c.tabShell[tabID] = &tabShellMeta{}
			if kind == state.PanelTrace && sid != "" {
				c.prepareRestoredTracePanel(sid)
			}
			restored = append(restored, ref)
			if matchesActiveKey(ref, explicitKey, kindStr, wantActiveKey) {
				activeID = ref.ID
			}
			continue
		}

		spec, specOK := c.findPluginPanelSpec(kindStr, m)
		hasPlugin := specOK || c.hasPluginPanelKind(kindStr)
		if !hasPlugin {
			if strings.HasPrefix(kindStr, externalPluginPanelPrefix) {
				normSaved := rawSaved
				normSaved.Kind = kindStr
				if explicitKey != "" {
					normSaved.Key = explicitKey
				}
				dedupKey := normSaved.Key
				if dedupKey == "" {
					dedupKey = kindStr
				}
				if _, dup := deferredSeen[dedupKey]; !dup {
					deferredSeen[dedupKey] = struct{}{}
					deferred = append(deferred, normSaved)
				}
				if wantActiveKey != "" && (wantActiveKey == normSaved.Key || wantActiveKey == kindStr) {
					deferredActiveKey = dedupKey
				}
			}
			continue
		}

		if !spec.Multiple {
			if existing, ok := findRefByKind(restored, kindStr); ok {
				if matchesActiveKey(existing, explicitKey, kindStr, wantActiveKey) {
					activeID = existing.ID
				}
				continue
			}
		}
		key := allocateKeyWithUsed(kindStr, explicitKey, rawSaved.RestoreBlob, usedKeys)
		tabID := c.allocTabID()
		mountSeq := c.nextMountSeqValue()
		title := strings.TrimSpace(spec.Title)
		if title == "" {
			title = strings.TrimSpace(rawSaved.Title)
		}
		if title == "" {
			title = kindStr
		}
		ref := statewf.PanelTabRef{ID: tabID, Kind: kindStr, Owner: scope, Key: key}
		usedKeys[key] = struct{}{}
		c.tabShell[tabID] = &tabShellMeta{
			Title:    title,
			Icon:     spec.Icon,
			MountSeq: mountSeq,
		}
		pendingMounts = append(pendingMounts, pendingMountEvent{
			tabID:    tabID,
			kind:     kindStr,
			windowID: scope.WindowID,
			mountSeq: mountSeq,
		})
		restored = append(restored, ref)
		if matchesActiveKey(ref, explicitKey, kindStr, wantActiveKey) {
			activeID = ref.ID
		}
	}

	if activeID == 0 && len(restored) > 0 {
		activeID = restored[0].ID
	}
	layout.Tabs = restored
	layout.ActiveTabID = activeID
	layout.Open = saved.Open && len(restored) > 0
	layout.Maximized = false
	layout.DeferredTabs = deferred
	layout.DeferredOpen = saved.Open && len(deferred) > 0
	layout.DeferredActiveKey = deferredActiveKey

	isActiveScope := scope.SessionID == c.activeScope.SessionID
	for _, ref := range restored {
		c.setTabVisible(ref, isActiveScope && layout.Open && ref.ID == activeID)
	}
	for _, ev := range pendingMounts {
		c.notifyMountSeq(ev.tabID, ev.kind, ev.windowID, false, ev.mountSeq)
	}
}

// AdoptDraft 将草稿作用域（sessionID == ""）原地平滑过户到正式会话 newSessionID，
// 保持全部活标签 TabRef.ID 与 PTY/编辑器资源零中断，同步更新弹出窗归属并单点落盘。
func (c *Controller) AdoptDraft(newSessionID string) {
	if c == nil {
		return
	}
	newSID := strings.TrimSpace(newSessionID)
	if newSID == "" {
		return
	}

	if draft, ok := c.layouts[""]; ok && draft != nil {
		if existing := c.layouts[newSID]; existing != nil && existing != draft {
			c.disposeLayoutTabs(existing)
		}
		for i := range draft.Tabs {
			updated := draft.Tabs[i].WithSession(newSID)
			draft.Tabs[i] = updated
			c.updateLeafTabOwner(updated)
		}
		c.layouts[newSID] = draft
		delete(c.layouts, "")
	}

	for _, id := range c.sortedDetachedIDs() {
		dt := c.detached[id]
		if dt == nil || dt.OriginOwner.SessionID != "" {
			continue
		}
		dt.OriginOwner = dt.OriginOwner.WithSession(newSID)
		dt.Ref = dt.Ref.WithSession(newSID)
		c.updateLeafTabOwner(dt.Ref)
	}
	if c.host != nil && c.host.OnPopoutSessionAdopted != nil {
		c.host.OnPopoutSessionAdopted("", newSID)
	}

	if c.activeScope.SessionID == "" {
		c.activeScope = c.activeScope.WithSession(newSID)
		c.startPane.SessionID = newSID
	}

	hadDraftPref := false
	if c.app.Prefs.PanelSessions != nil {
		if savedDraft, ok := c.app.Prefs.PanelSessions[""]; ok {
			hadDraftPref = true
			delete(c.app.Prefs.PanelSessions, "")
			if c.layouts[newSID] == nil {
				c.app.Prefs.PanelSessions[newSID] = savedDraft
				c.app.SavePreferences()
				return
			}
		}
	}
	if c.layouts[newSID] != nil || hadDraftPref {
		c.PersistScope(newSID)
	}
}

// DeleteSession 彻底释放指定会话的全部停靠与弹出面板标签、关闭关联独立弹出窗并清理偏好记录。
func (c *Controller) DeleteSession(sessionID string) {
	if c == nil {
		return
	}
	c.flushClosingGhost()
	sid := strings.TrimSpace(sessionID)
	if layout := c.layouts[sid]; layout != nil {
		c.disposeLayoutTabs(layout)
		delete(c.layouts, sid)
	}

	for _, id := range c.sortedDetachedIDs() {
		dt := c.detached[id]
		if dt == nil || dt.OriginOwner.SessionID != sid {
			continue
		}
		c.setTabVisible(dt.Ref, false)
		c.disposeTab(dt.Ref)
		delete(c.tabShell, id)
		delete(c.detached, id)
		if c.host != nil && c.host.ClosePopoutWindowByTabID != nil {
			c.host.ClosePopoutWindowByTabID(id, false)
		}
	}

	if c.app.Prefs.PanelSessions != nil {
		delete(c.app.Prefs.PanelSessions, sid)
	}
	c.app.SavePreferences()

	if c.activeScope.SessionID == sid {
		c.CloseAddMenu()
		c.header.Maximized = false
		c.pendingTermFocusID = 0
	}
	c.notifyPanelLayout()
}

// PersistScope 作为唯一写 Owner 将指定会话的停靠面板布局与叶子快照落盘到 preferences.json。
func (c *Controller) PersistScope(sessionID string) {
	if c == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	layout := c.layouts[sid]
	if layout == nil {
		if c.app.Prefs.PanelSessions != nil {
			delete(c.app.Prefs.PanelSessions, sid)
		}
		c.app.SavePreferences()
		return
	}

	savedTabs := make([]state.SavedPanelTab, 0, len(layout.Tabs)+len(layout.DeferredTabs))
	seenKind := map[string]struct{}{}
	seenKey := map[string]struct{}{}
	activeKey := ""

	for _, ref := range layout.Tabs {
		if ref.Kind == "" || ref.Kind == string(state.PanelStart) || isDeprecatedLegacyPanelKind(ref.Kind) {
			continue
		}
		kind := state.PanelTabKind(ref.Kind)
		var savedTab state.SavedPanelTab
		var ok bool

		if leaf := c.leafForKind(kind); leaf != nil {
			if !isMultiInstanceBuiltinKind(kind) {
				if _, dup := seenKind[ref.Kind]; dup {
					continue
				}
			}
			snap, snapOK := leaf.Snapshot(ref.ID)
			if !snapOK {
				continue
			}
			blob := bytes.Clone(snap.RestoreBlob)
			restoreVer := snap.RestoreVersion
			if len(blob) == 0 {
				// 因为空载荷不需要版本号，否则下次启动迁移器会将其归零并触发多余写盘。
				restoreVer = 0
			}
			savedTab = state.SavedPanelTab{
				Key:            ref.Key,
				Kind:           ref.Kind,
				Owner:          inferPanelOwner(ref.Kind),
				Title:          strings.TrimSpace(snap.Title),
				RestoreVersion: restoreVer,
				RestoreBlob:    blob,
			}
			ok = true
		} else if kind == state.PanelTasks || kind == state.PanelTrace {
			if _, dup := seenKind[ref.Kind]; dup {
				continue
			}
			savedTab = state.SavedPanelTab{
				Key:   ref.Key,
				Kind:  ref.Kind,
				Owner: stateprefs.BuiltinPanelOwner,
			}
			ok = true
		} else {
			if c.host != nil && c.host.PluginPanelSpecs != nil {
				spec, specOK := c.findPluginPanelSpec(ref.Kind, locales.Messages{})
				if !specOK && !c.hasPluginPanelKind(ref.Kind) {
					continue
				}
				if specOK && !spec.Multiple {
					if _, dup := seenKind[ref.Kind]; dup {
						continue
					}
				}
			}
			title := ""
			if meta := c.tabShell[ref.ID]; meta != nil {
				title = strings.TrimSpace(meta.Title)
			}
			savedTab = state.SavedPanelTab{
				Key:   ref.Key,
				Kind:  ref.Kind,
				Owner: inferPanelOwner(ref.Kind),
				Title: title,
			}
			ok = true
		}
		if !ok {
			continue
		}
		seenKind[ref.Kind] = struct{}{}
		if savedTab.Key != "" {
			seenKey[savedTab.Key] = struct{}{}
		}
		if ref.ID == layout.ActiveTabID {
			activeKey = savedTab.Key
		}
		savedTabs = append(savedTabs, savedTab)
	}

	// 冷启动外部插件尚未注册完成前，保留暂存的 ext: 标签，防止中间落盘将其从磁盘抹除。
	for _, deferred := range layout.DeferredTabs {
		norm := deferred
		if k, changed := stateprefs.NormalizeLegacyPanelKind(norm.Kind); changed {
			norm.Kind = k
		}
		if norm.Key != "" {
			if _, dup := seenKey[norm.Key]; dup {
				continue
			}
			seenKey[norm.Key] = struct{}{}
		} else if _, dup := seenKind[norm.Kind]; dup {
			continue
		}
		seenKind[norm.Kind] = struct{}{}
		savedTabs = append(savedTabs, norm)
	}

	savedOpen := layout.Open && len(savedTabs) > 0
	if len(layout.DeferredTabs) > 0 && layout.DeferredOpen {
		savedOpen = true
	}
	if activeKey == "" && len(layout.DeferredTabs) > 0 && layout.DeferredActiveKey != "" {
		activeKey = layout.DeferredActiveKey
	}

	saved := state.SavedPanelState{
		Open:      savedOpen,
		Width:     layout.Width,
		ActiveKey: activeKey,
		Tabs:      savedTabs,
	}
	if c.app.Prefs.PanelSessions == nil {
		c.app.Prefs.PanelSessions = map[string]state.SavedPanelState{}
	}
	if !saved.Open && len(saved.Tabs) == 0 && saved.Width <= 0 {
		delete(c.app.Prefs.PanelSessions, sid)
	} else {
		c.app.Prefs.PanelSessions[sid] = saved
	}
	c.app.SavePreferences()
}

// PreserveSplitOpenState 在双分屏形态下稳定右侧单面板的展开态：
// 进入分屏时只要原会话或新分屏会话任一打开面板就保持展开；分屏内切焦延续切换前的开合态，
// 保持展开且目标会话无标签时补齐独立「开始」页。
func (c *Controller) PreserveSplitOpenState(prevOpen, enteringSplit bool) {
	if c == nil {
		return
	}
	layout := c.ensureHydratedLayout(c.activeScope)
	wantOpen := prevOpen
	if enteringSplit {
		wantOpen = prevOpen || layout.Open
	}
	layout.Open = wantOpen
	layout.Maximized = false
	c.header.Maximized = false
	if !wantOpen {
		if act, ok := c.activeTabInLayout(layout); ok {
			c.setTabVisible(act, false)
		}
		return
	}
	if act, ok := c.activeTabInLayout(layout); ok {
		c.setTabVisible(act, true)
		return
	}
	c.appendStartTab(layout)
}

// CloseAll 彻底释放全部停靠与弹出面板标签占用的活资源（供应用退出或测试清理调用）。
func (c *Controller) CloseAll() {
	if c == nil {
		return
	}
	for _, sid := range c.sortedLayoutSessionIDs() {
		c.disposeLayoutTabs(c.layouts[sid])
		delete(c.layouts, sid)
	}
	for _, id := range c.sortedDetachedIDs() {
		dt := c.detached[id]
		if dt != nil {
			c.setTabVisible(dt.Ref, false)
			c.disposeTab(dt.Ref)
		}
		delete(c.tabShell, id)
		delete(c.detached, id)
	}
	c.header.Maximized = false
	c.pendingTermFocusID = 0
	c.CloseAddMenu()
}

// CloseAddMenu 关闭右侧面板顶部的「+」添加菜单、开始页浮层以及预览顶栏下拉文件树浮层。
func (c *Controller) CloseAddMenu() {
	if c == nil {
		return
	}
	c.addMenuOpen = false
	c.addMenuIdx = -1
	c.startPane.CloseMenus()
	if c.host != nil && c.host.Preview != nil {
		preview.CloseTreePopovers(c.host.Preview)
	}
}
