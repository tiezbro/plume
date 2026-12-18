// controller_leaves.go 负责 Controller 与内置叶子面板的生命周期派发、宿主回调接线、拖放接入与工作区同步。
package frame

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/panel/files"
	"plume/internal/app/panel/git"
	"plume/internal/app/panel/plan"
	"plume/internal/app/panel/preview"
	"plume/internal/app/panel/terminal"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
)

type statepluginsSpec = stateplugins.PluginPanelSpec

func (c *Controller) leafForKind(kind state.PanelTabKind) statewf.LeafPanel {
	if c == nil || c.leaves == nil {
		return nil
	}
	return c.leaves[kind]
}

func (c *Controller) setTabVisible(ref statewf.PanelTabRef, visible bool) {
	if c == nil || !ref.Valid() {
		return
	}
	if leaf := c.leafForKind(state.PanelTabKind(ref.Kind)); leaf != nil {
		leaf.SetVisible(ref.ID, visible)
	}
}

func (c *Controller) disposeTab(ref statewf.PanelTabRef) {
	if c == nil || !ref.Valid() {
		return
	}
	kind := state.PanelTabKind(ref.Kind)
	if leaf := c.leafForKind(kind); leaf != nil {
		leaf.Dispose(ref.ID)
		return
	}
	if !isBuiltinPanelKind(kind) && c.host != nil && c.host.CleanupPanelTab != nil {
		c.host.CleanupPanelTab(ref.ID, ref.Kind)
	}
}

func (c *Controller) disposeLayoutTabs(layout *scopeLayout) {
	if layout == nil {
		return
	}
	c.flushClosingGhost()
	for _, ref := range layout.Tabs {
		c.setTabVisible(ref, false)
		c.disposeTab(ref)
		delete(c.tabShell, ref.ID)
	}
	layout.Tabs = nil
	layout.ActiveTabID = 0
	layout.Open = false
	layout.Maximized = false
}

func (c *Controller) updateLeafTabOwner(ref statewf.PanelTabRef) {
	if c == nil || !ref.Valid() || c.host == nil {
		return
	}
	switch state.PanelTabKind(ref.Kind) {
	case state.PanelFiles:
		files.UpdateTabOwner(c.host.Files, ref.ID, ref.Owner)
	case state.PanelGit:
		git.UpdateTabOwner(c.host.Git, ref.ID, ref.Owner)
	case state.PanelPreview, state.PanelReview:
		preview.UpdateTabOwner(c.host.Preview, ref.ID, ref.Owner)
	case state.PanelTerminal:
		terminal.UpdateTabOwner(c.host.Terminal, ref.ID, ref.Owner)
	case state.PanelPlan:
		plan.UpdateTabOwner(c.host.Plan, ref.ID, ref.Owner)
	default:
		if c.host.UpdateExtraLeafOwner != nil {
			c.host.UpdateExtraLeafOwner(state.PanelTabKind(ref.Kind), ref.ID, ref.Owner)
		}
	}
}

func (c *Controller) resetLayoutTransientInteractions(layout *scopeLayout) {
	if c == nil || layout == nil || c.host == nil {
		return
	}
	layout.VertDragActive = false
	layout.VertDragDeltaY = 0
	for _, ref := range layout.Tabs {
		switch state.PanelTabKind(ref.Kind) {
		case state.PanelFiles:
			files.ResetDragState(c.host.Files, ref.ID)
		case state.PanelPreview:
			preview.ResetImageInteraction(c.host.Preview, ref.ID)
		}
	}
}

func (c *Controller) focusTerminalByID(tabID int) {
	if c == nil || tabID <= 0 {
		return
	}
	if c.host != nil && c.host.Terminal != nil && !terminal.HasLiveTerminal(c.host.Terminal, tabID) {
		return
	}
	c.pendingTermFocusID = tabID
	if c.focusTerminalTabFn != nil {
		c.focusTerminalTabFn(tabID)
	}
}

func (c *Controller) persistForTabID(tabID int) {
	if c == nil || tabID <= 0 {
		return
	}
	if dt := c.detached[tabID]; dt != nil {
		return
	}
	if sid, layout, idx := c.findDockedTab(tabID); layout != nil && idx >= 0 {
		c.PersistScope(sid)
		c.notifyPanelLayout()
	}
}

func (c *Controller) wireLeafHosts(a *state.App) {
	if c == nil || c.host == nil {
		return
	}
	h := c.host

	if fh := h.Files; fh != nil {
		if fh.ClosePanelAddMenu == nil {
			fh.ClosePanelAddMenu = c.CloseAddMenu
		}
		if fh.EnsureFilesTab == nil {
			fh.EnsureFilesTab = c.ensureFilesTab
		}
		if fh.OnPersistNeeded == nil {
			fh.OnPersistNeeded = c.persistForTabID
		}
		if fh.OpenFilePreview == nil && a != nil {
			fh.OpenFilePreview = func(filePath string) { preview.OpenFilePreview(a, h.Preview, filePath) }
		}
		if fh.PreviewRelPath == nil && a != nil {
			fh.PreviewRelPath = func(clean string) string { return preview.PreviewRelPath(a, clean) }
		}
		if fh.RepathPreviewTabs == nil && a != nil {
			fh.RepathPreviewTabs = func(oldPath, newPath string) {
				preview.RepathTabs(a, h.Preview, oldPath, newPath)
				c.repathPreviewTabKeys(oldPath, newPath)
			}
		}
		if fh.ClosePreviewTabsUnder == nil {
			fh.ClosePreviewTabsUnder = c.closePreviewTabsUnder
		}
		if fh.OpenTerminalInDir == nil && a != nil {
			fh.OpenTerminalInDir = func(dir string) { terminal.OpenInDir(a, h.Terminal, dir) }
		}
	}

	if gh := h.Git; gh != nil {
		if gh.ClosePanelAddMenu == nil {
			gh.ClosePanelAddMenu = c.CloseAddMenu
		}
		if gh.EnsureGitTab == nil {
			gh.EnsureGitTab = c.ensureGitTab
		}
		if gh.OnPersistNeeded == nil {
			gh.OnPersistNeeded = c.persistForTabID
		}
		if gh.PanelBoundsWidth == nil {
			gh.PanelBoundsWidth = c.livePanelBoundsW
		}
		if gh.VisibleTabIDs == nil {
			gh.VisibleTabIDs = func() []int { return c.VisibleTabIDsByKind(state.PanelGit) }
		}
		if gh.OpenFilePreview == nil && a != nil {
			gh.OpenFilePreview = func(filePath string) { preview.OpenFilePreview(a, h.Preview, filePath) }
		}
	}

	if ph := h.Preview; ph != nil {
		if ph.ClosePanelAddMenu == nil {
			ph.ClosePanelAddMenu = c.CloseAddMenu
		}
		if ph.EnsurePreviewTab == nil {
			ph.EnsurePreviewTab = c.ensurePreviewTab
		}
		if ph.EnsureReviewTab == nil {
			ph.EnsureReviewTab = c.ensureReviewTab
		}
		if ph.EnsureMemoryDocTab == nil {
			ph.EnsureMemoryDocTab = c.ensureMemoryDocTab
		}
		if ph.FocusLatestPreviewTab == nil {
			ph.FocusLatestPreviewTab = c.focusLatestPreviewTab
		}
		if ph.OnPersistNeeded == nil {
			ph.OnPersistNeeded = c.persistForTabID
		}
		if ph.PanelBoundsWidth == nil {
			ph.PanelBoundsWidth = c.livePanelBoundsW
		}
		if ph.PanelResizing == nil {
			ph.PanelResizing = c.isPanelWidthTransitioning
		}
		if ph.ResolveWebViewTarget == nil {
			ph.ResolveWebViewTarget = c.ResolveWebViewTarget
		}
		if ph.OpenFilesPanel == nil && a != nil {
			ph.OpenFilesPanel = func() { files.OpenFilesPanel(a, h.Files) }
		}
		if ph.BuildPreviewFileTree == nil && a != nil {
			ph.BuildPreviewFileTree = func(keyPrefix, treeKey, openPath string, onPick func(path string)) {
				files.BuildPreviewFileTree(a, h.Files, keyPrefix, treeKey, openPath, onPick)
			}
		}
		if ph.PreparePreviewFileTree == nil && a != nil {
			ph.PreparePreviewFileTree = func(treeKey, cwd string, extra []string, openPath string) {
				files.PreparePreviewFileTree(a, h.Files, treeKey, cwd, extra, openPath)
			}
		}
		if ph.ResetPreviewFileTree == nil {
			ph.ResetPreviewFileTree = func(treeKey string) { files.ResetPreviewFileTree(h.Files, treeKey) }
		}
		if ph.DisposePreviewFileTree == nil {
			ph.DisposePreviewFileTree = func(treeKey string) { files.DisposePreviewFileTree(h.Files, treeKey) }
		}
		if ph.PreviewFileTreeQuery == nil {
			ph.PreviewFileTreeQuery = func(treeKey string) string { return files.PreviewFileTreeQuery(h.Files, treeKey) }
		}
		if ph.SetPreviewFileTreeQuery == nil && a != nil {
			ph.SetPreviewFileTreeQuery = func(treeKey, query string) {
				files.SetPreviewFileTreeQuery(a, h.Files, treeKey, query)
			}
		}
		if ph.CleanupDocumentViewer == nil && h.CleanupDocumentViewer != nil {
			ph.CleanupDocumentViewer = h.CleanupDocumentViewer
		}
	}

	if plh := h.Plan; plh != nil {
		if plh.ClosePanelAddMenu == nil {
			plh.ClosePanelAddMenu = c.CloseAddMenu
		}
		if plh.EnsurePlanTab == nil {
			plh.EnsurePlanTab = c.ensurePlanTab
		}
		if plh.ActivePlanTabID == nil {
			plh.ActivePlanTabID = c.activePlanTabID
		}
		if plh.OnPersistNeeded == nil {
			plh.OnPersistNeeded = c.persistForTabID
		}
	}

	if th := h.Terminal; th != nil {
		if th.ClosePanelAddMenu == nil {
			th.ClosePanelAddMenu = c.CloseAddMenu
		}
		if th.ForceClosePanelTab == nil {
			th.ForceClosePanelTab = func(tabID int) { c.Close(tabID, true) }
		}
		if th.OnPersistNeeded == nil {
			th.OnPersistNeeded = c.persistForTabID
		}
		if th.IsDraggingResizer == nil {
			th.IsDraggingResizer = c.IsDraggingResizer
		}
		if th.LastPanelBodyWidth == nil {
			th.LastPanelBodyWidth = c.LastPanelBodyWidth
		}
		if th.EnsureTerminalTab == nil {
			th.EnsureTerminalTab = c.ensureTerminalTab
		}
		if th.ActiveTerminalTabID == nil {
			th.ActiveTerminalTabID = c.activeTerminalTabID
		}
		if th.SessionTerminalTabIDs == nil {
			th.SessionTerminalTabIDs = c.sessionTerminalTabIDs
		}
		if th.RevealTab == nil {
			th.RevealTab = c.revealTab
		}
		if th.CloseTab == nil {
			th.CloseTab = func(_ string, tabID int) { c.Close(tabID, true) }
		}
		if th.ToggleTerminalPanel == nil {
			th.ToggleTerminalPanel = func() { c.togglePanelKindShortcut(state.PanelTerminal) }
		}
	}
}

func (c *Controller) ensureFilesTab() (statewf.PanelTabRef, bool) {
	return c.Open(OpenRequest{
		Kind:        state.PanelFiles,
		OpenPanel:   true,
		SkipRestore: true,
		SkipPersist: true,
		SkipNotify:  true,
	})
}

func (c *Controller) ensureGitTab() (statewf.PanelTabRef, bool) {
	return c.Open(OpenRequest{
		Kind:        state.PanelGit,
		OpenPanel:   true,
		SkipRestore: true,
		SkipPersist: true,
		SkipNotify:  true,
	})
}

func (c *Controller) ensurePreviewTab(filePath string) (statewf.PanelTabRef, bool) {
	clean := filepath.Clean(strings.TrimSpace(filePath))
	key := ""
	if clean != "" && clean != "." {
		key = "preview:" + clean
	}
	if key != "" {
		for _, id := range c.sortedDetachedIDs() {
			dt := c.detached[id]
			if dt != nil && dt.Ref.Key == key && dt.OriginOwner.SessionID == c.activeScope.SessionID {
				if c.host != nil && c.host.FocusPopoutWindowByTabID != nil {
					c.host.FocusPopoutWindowByTabID(id)
				}
				return dt.Ref, true
			}
		}
	}
	return c.Open(OpenRequest{
		Kind:        state.PanelPreview,
		Key:         key,
		Multiple:    true,
		OpenPanel:   true,
		SkipRestore: true,
		SkipPersist: true,
		SkipNotify:  true,
	})
}

func (c *Controller) ensureReviewTab() (statewf.PanelTabRef, bool) {
	return c.Open(OpenRequest{
		Kind:        state.PanelReview,
		OpenPanel:   true,
		SkipRestore: true,
		SkipPersist: true,
		SkipNotify:  true,
	})
}

func (c *Controller) ensureMemoryDocTab(sessionID, docID string) (statewf.PanelTabRef, bool) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = c.activeScope.SessionID
	}
	isActive := sid == c.activeScope.SessionID
	ref, ok := c.Open(OpenRequest{
		Kind:        state.PanelPreview,
		Scope:       statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: sid},
		Key:         "memory:" + strings.TrimSpace(docID),
		Multiple:    true,
		OpenPanel:   isActive,
		Background:  !isActive,
		SkipRestore: true,
		SkipPersist: true,
		SkipNotify:  true,
	})
	if !ok {
		return statewf.PanelTabRef{}, false
	}
	return ref, isActive
}

func (c *Controller) focusLatestPreviewTab() bool {
	layout := c.ensureHydratedLayout(c.activeScope)
	for i := len(layout.Tabs) - 1; i >= 0; i-- {
		if layout.Tabs[i].Kind == string(state.PanelPreview) {
			return c.openAndSelectTab(layout.Tabs[i].ID, false)
		}
	}
	return false
}

func (c *Controller) ensurePlanTab(sessionID string) (statewf.PanelTabRef, bool) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = c.activeScope.SessionID
	}
	for _, id := range c.sortedDetachedIDs() {
		dt := c.detached[id]
		if dt != nil && dt.Ref.Kind == string(state.PanelPlan) && dt.OriginOwner.SessionID == sid {
			if c.host != nil && c.host.FocusPopoutWindowByTabID != nil {
				c.host.FocusPopoutWindowByTabID(id)
			}
			return dt.Ref, true
		}
	}
	isActive := sid == c.activeScope.SessionID
	ref, _ := c.Open(OpenRequest{
		Kind:        state.PanelPlan,
		Scope:       statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: sid},
		OpenPanel:   isActive,
		Background:  !isActive,
		SkipRestore: true,
		SkipPersist: true,
		SkipNotify:  true,
	})
	return ref, false
}

func (c *Controller) activePlanTabID() int {
	if act, ok := c.ActiveTab(); ok && act.Kind == string(state.PanelPlan) {
		return act.ID
	}
	return 0
}

func (c *Controller) ensureTerminalTab(sessionID, _ string, activate bool) (statewf.PanelTabRef, bool) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = c.activeScope.SessionID
	}
	isActiveScope := sid == c.activeScope.SessionID
	return c.Open(OpenRequest{
		Kind:        state.PanelTerminal,
		Scope:       statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: sid},
		Multiple:    true,
		OpenPanel:   activate && isActiveScope,
		Background:  !activate || !isActiveScope,
		SkipRestore: true,
		SkipPersist: true,
		SkipNotify:  true,
	})
}

func (c *Controller) activeTerminalTabID() int {
	if act, ok := c.ActiveTab(); ok && act.Kind == string(state.PanelTerminal) {
		return act.ID
	}
	return 0
}

func (c *Controller) sessionTerminalTabIDs(sessionID string) []int {
	sid := strings.TrimSpace(sessionID)
	var ids []int
	if layout := c.layouts[sid]; layout != nil {
		for _, ref := range layout.Tabs {
			if ref.Kind == string(state.PanelTerminal) {
				ids = append(ids, ref.ID)
			}
		}
	}
	for _, id := range c.sortedDetachedIDs() {
		dt := c.detached[id]
		if dt != nil && dt.Ref.Kind == string(state.PanelTerminal) && dt.OriginOwner.SessionID == sid {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

func (c *Controller) revealTab(sessionID string, tabID int) {
	if tabID <= 0 {
		return
	}
	if c.detached[tabID] != nil {
		if c.host != nil && c.host.FocusPopoutWindowByTabID != nil {
			c.host.FocusPopoutWindowByTabID(tabID)
		}
		return
	}
	sid, layout, idx := c.findDockedTab(tabID)
	if layout == nil || idx < 0 {
		return
	}
	if sessionID != "" && sid != strings.TrimSpace(sessionID) {
		return
	}
	c.openAndSelectTab(tabID, false)
}

func rewritePreviewTabKey(key, oldClean, newClean string) (string, bool) {
	if !strings.HasPrefix(key, "preview:") {
		return key, false
	}
	body := strings.TrimPrefix(key, "preview:")
	pathPart, suffix := body, ""
	if idx := strings.LastIndex(body, "#"); idx > 0 {
		pathPart, suffix = body[:idx], body[idx:]
	}
	clean := filepath.Clean(pathPart)
	if clean == oldClean {
		return "preview:" + newClean + suffix, true
	}
	sep := string(filepath.Separator)
	if strings.HasPrefix(clean, oldClean+sep) {
		return "preview:" + newClean + strings.TrimPrefix(clean, oldClean) + suffix, true
	}
	return key, false
}

func (c *Controller) repathPreviewTabKeys(oldPath, newPath string) {
	if c == nil {
		return
	}
	oldClean := filepath.Clean(strings.TrimSpace(oldPath))
	newClean := filepath.Clean(strings.TrimSpace(newPath))
	if oldClean == "" || oldClean == "." || newClean == "" || newClean == "." || oldClean == newClean {
		return
	}
	for _, sid := range c.sortedLayoutSessionIDs() {
		layout := c.layouts[sid]
		if layout == nil {
			continue
		}
		changed := false
		for i := range layout.Tabs {
			if layout.Tabs[i].Kind != string(state.PanelPreview) {
				continue
			}
			if nextKey, ok := rewritePreviewTabKey(layout.Tabs[i].Key, oldClean, newClean); ok {
				layout.Tabs[i].Key = nextKey
				changed = true
			}
		}
		if changed {
			c.PersistScope(sid)
		}
	}
	for _, id := range c.sortedDetachedIDs() {
		dt := c.detached[id]
		if dt == nil || dt.Ref.Kind != string(state.PanelPreview) {
			continue
		}
		if nextKey, ok := rewritePreviewTabKey(dt.Ref.Key, oldClean, newClean); ok {
			dt.Ref.Key = nextKey
		}
	}
}

func (c *Controller) closePreviewTabsUnder(removed []string) {
	if c == nil || c.host == nil || c.host.Preview == nil || len(removed) == 0 {
		return
	}
	for _, id := range preview.TabIDsUnderPaths(c.host.Preview, removed) {
		c.Close(id, true)
	}
}

// SyncOpenPanelsWorkspace 在项目或工作目录变化后同步当前激活作用域及归属弹出窗中的文件树、Git 与预览标签页。
func (c *Controller) SyncOpenPanelsWorkspace(force bool) {
	if c == nil {
		return
	}
	cwd := c.currentSessionCWD()
	var extra []string
	if proj := c.currentProject(); proj != nil {
		extra = proj.ExtraFolders()
	}
	syncRef := func(ref statewf.PanelTabRef) {
		switch state.PanelTabKind(ref.Kind) {
		case state.PanelFiles:
			if cwd != "" && c.rebindFilesTab != nil {
				c.rebindFilesTab(ref.ID, cwd, extra, force)
			}
		case state.PanelGit:
			if cwd != "" && c.refreshGitTab != nil {
				c.refreshGitTab(ref.ID, cwd, force)
			}
		case state.PanelPreview:
			if c.refreshPreviewTab != nil {
				c.refreshPreviewTab(ref.ID)
			}
		}
	}
	activeSID := c.activeScope.SessionID
	if layout := c.layouts[activeSID]; layout != nil {
		for _, ref := range layout.Tabs {
			syncRef(ref)
		}
	}
	for _, id := range c.sortedDetachedIDs() {
		dt := c.detached[id]
		if dt != nil && dt.OriginOwner.SessionID == activeSID {
			syncRef(dt.Ref)
		}
	}
}

// HandleFilesExternalDrop 将外部拖入路径派发给当前激活的文件树标签页。
func (c *Controller) HandleFilesExternalDrop(paths []string) bool {
	if c == nil || len(paths) == 0 || !c.IsPanelOpen() || c.handleFilesDropForTab == nil {
		return false
	}
	act, ok := c.ActiveTab()
	if !ok || act.Kind != string(state.PanelFiles) {
		return false
	}
	return c.handleFilesDropForTab(act.ID, paths)
}

func (c *Controller) tabStartScroll(tabID int) *ui.ScrollState {
	if c == nil || tabID <= 0 {
		return nil
	}
	meta := c.tabShell[tabID]
	if meta == nil {
		meta = &tabShellMeta{}
		c.tabShell[tabID] = meta
	}
	return kit.EnsureScroll(&meta.StartScroll)
}

func (c *Controller) hasFocusBlocker() bool {
	if c == nil {
		return false
	}
	if c.settings != nil && c.settings.SettingsOpen {
		return true
	}
	if c.mainWin != nil && (c.mainWin.HasAnyPaneModelMenuOpen() || c.mainWin.HasSessionDialog()) {
		return true
	}
	return c.hasProjectDialog != nil && c.hasProjectDialog()
}
