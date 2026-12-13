// windows.go 管理多窗口会话面板状态持久化、恢复、迁移与跨窗口会话可见性判定。
package windows

import (
	"os"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state"
	stateprefs "plume/internal/app/state/prefs"
	"plume/internal/infra/locales"
)

// windows.go 实现按会话保存/恢复面板标签页，以及基于 MyGo 原生多窗口（mygo.NewWindow）的会话独立窗口与面板独立窗口。

func DefaultPopoutWindowFactory(opts mygo.WindowOptions) state.PopoutWindow {
	if os.Getenv("PLUME_E2E_HIDDEN") == "1" {
		opts.Hidden = true
	}
	return mygo.NewWindow(opts)
}

// hasFocusedPopoutWindow 通过原子态判定当前是否有任一独立会话窗或独立面板窗正处于前台焦点，
// 跨线程安全，严禁无锁迭代 SessionWindows map 或 PanelWindows slice。
func (a *view) hasFocusedPopoutWindow() bool {
	if a == nil || !a.ready {
		return false
	}
	return a.hasFocusedPopoutAtomic()
}

// --- 按会话保存与重启恢复面板状态 ---

const externalPluginPanelPrefix = "ext:"

// findActivePluginPanel 在已启用的插件面板注册表中按 kind 查找标题、图标与是否允许同种多开。
func (a *view) findActivePluginPanel(kind string) (title string, icon *ui.SVG, multiple, ok bool) {
	trimmed := strings.TrimSpace(kind)
	if a == nil || !a.ready || trimmed == "" {
		return "", nil, false, false
	}
	if a.rt == nil || a.rt.Ext == nil || a.rt.Ext.Plugins == nil {
		return "", nil, false, false
	}
	loc := ""
	if a.appHost.ChosenLocale != nil {
		loc = strings.TrimSpace(a.appHost.ChosenLocale())
	}
	if loc == "" {
		loc = locales.ActiveLocale()
	}
	m := locales.In(loc)
	for _, pc := range a.rt.Ext.Plugins.PanelTabContributors() {
		for _, spec := range pc.PanelSpecs(m) {
			if spec.Kind == trimmed {
				return strings.TrimSpace(spec.Title), spec.Icon, spec.Multiple, true
			}
		}
	}
	return "", nil, false, false
}

func isDeprecatedLegacyPanelKind(kind string) bool {
	return strings.TrimSpace(kind) == "skin-studio"
}

func findRestoredTabByKind(tabs []*state.PanelTab, kind state.PanelTabKind) *state.PanelTab {
	for _, tab := range tabs {
		if tab != nil && tab.Kind == kind {
			return tab
		}
	}
	return nil
}

func hasRestoredTabKind(tabs []*state.PanelTab, kind state.PanelTabKind) bool {
	return findRestoredTabByKind(tabs, kind) != nil
}

func hasSavedTabKind(tabs []state.SavedPanelTab, kind string) bool {
	for _, tab := range tabs {
		if tab.Kind == kind {
			return true
		}
	}
	return false
}

func (a *view) panelStateForSave(open bool, width float32, tabs []*state.PanelTab, activeID int) state.SavedPanelState {
	out := state.SavedPanelState{
		Open:  open,
		Width: width,
	}
	activeIdx := 0
	for _, tab := range tabs {
		if tab == nil || tab.Kind == state.PanelStart {
			continue
		}
		var saved state.SavedPanelTab
		switch tab.Kind {
		case state.PanelFiles:
			dir := ""
			if tab.Files != nil {
				dir = tab.Files.RootPath
			}
			saved = state.SavedPanelTab{Kind: string(state.PanelFiles), Dir: dir}
		case state.PanelPreview:
			if tab.Preview == nil || tab.Preview.Path == "" {
				continue
			}
			var scrollY float32
			if tab.Preview.ScrollState != nil {
				scrollY = ui.Untrack(tab.Preview.ScrollState.Y)
			}
			if tab.Preview.Ed != nil && (tab.Preview.Mode == state.PreviewCode || (tab.Preview.Mode == state.PreviewMarkdown && tab.Preview.ShowSource)) {
				scrollY = float32(tab.Preview.Ed.ScrollY())
			}
			saved = state.SavedPanelTab{
				Kind:       string(state.PanelPreview),
				FilePath:   tab.Preview.Path,
				ScrollY:    scrollY,
				ShowSource: tab.Preview.ShowSource,
				Wrap:       state.BoolPtr(tab.Preview.Wrap),
			}
		case state.PanelGit:
			dir := ""
			if tab.Git != nil {
				dir = tab.Git.Cwd
			}
			saved = state.SavedPanelTab{Kind: string(state.PanelGit), Dir: dir}
		case state.PanelTerminal:
			dir := tab.Dir
			if tab.DirIsFallbackHome {
				dir = ""
			}
			saved = state.SavedPanelTab{Kind: string(state.PanelTerminal), Dir: dir, CustomTitle: tab.CustomTitle}
		case state.PanelTasks, state.PanelTrace:
			if hasSavedTabKind(out.Tabs, string(tab.Kind)) {
				continue
			}
			saved = state.SavedPanelTab{Kind: string(tab.Kind)}
		case state.PanelPlan:
			if hasSavedTabKind(out.Tabs, string(state.PanelPlan)) {
				continue
			}
			saved = state.SavedPanelTab{Kind: string(state.PanelPlan)}
			if tab.Plan != nil {
				saved.Title = tab.Plan.Title
				saved.FilePath = tab.Plan.FilePath
				saved.RequestID = tab.Plan.RequestID
				saved.ShowSource = tab.Plan.ShowSource
			}
		case state.PanelReview:
			if hasSavedTabKind(out.Tabs, string(state.PanelReview)) {
				continue
			}
			saved = state.SavedPanelTab{Kind: string(state.PanelReview)}
			if tab.Review != nil {
				saved.Dir = tab.Review.CWD
				saved.Title = tab.Review.Title
				saved.TurnKey = tab.Review.TurnKey
				saved.SingleFile = tab.Review.SingleFile
			}
		default:
			kindStr := strings.TrimSpace(string(tab.Kind))
			if kindStr == "" || isDeprecatedLegacyPanelKind(kindStr) {
				continue
			}
			// 若已挂插件注册表则校验为有效插件面板；未挂注册表（如独立测试夹具）直接放行非废弃动态面板。
			if a.rt != nil && a.rt.Ext != nil && a.rt.Ext.Plugins != nil {
				_, _, multiple, ok := a.findActivePluginPanel(kindStr)
				if !ok {
					continue
				}
				if !multiple && hasSavedTabKind(out.Tabs, kindStr) {
					continue
				}
			}
			saved = state.SavedPanelTab{
				Kind:  kindStr,
				Title: strings.TrimSpace(tab.Title),
			}
		}
		if tab.Id == activeID {
			activeIdx = len(out.Tabs)
		}
		out.Tabs = append(out.Tabs, saved)
	}
	out.ActiveIdx = activeIdx
	return out
}

func (a *view) syncCurrentSessionPanelPersistence() {
	sid := a.currentID()
	st := a.ensureSessionPanel(sid)
	st.Open = a.panels.PanelOpen
	st.Maximized = a.panels.PanelHeader.Maximized
	st.Tabs = a.panels.PanelTabs
	st.ActiveTabID = a.panels.ActivePanelTabID
	saved := a.panelStateForSave(a.panels.PanelOpen, st.Width, a.panels.PanelTabs, a.panels.ActivePanelTabID)
	// 冷启动外部插件尚未注册完成前，保留暂存的 ext: 插件标签，防止中间保存将其从磁盘抹除。
	for _, deferred := range st.DeferredTabs {
		if norm, ok := stateprefs.NormalizeLegacyPanelKind(deferred.Kind); ok {
			deferred.Kind = norm
		}
		if !hasSavedTabKind(saved.Tabs, deferred.Kind) {
			saved.Tabs = append(saved.Tabs, deferred)
		}
	}
	if len(st.DeferredTabs) > 0 && st.DeferredOpen {
		saved.Open = true
	}
	if a.prefs.PanelSessions == nil {
		a.prefs.PanelSessions = map[string]state.SavedPanelState{}
	}
	if !saved.Open && len(saved.Tabs) == 0 && saved.Width <= 0 {
		delete(a.prefs.PanelSessions, sid)
	} else {
		a.prefs.PanelSessions[sid] = saved
	}
	a.savePreferences()
}

func (a *view) saveCurrentSessionPanelState() {
	a.syncCurrentSessionPanelPersistence()
}

func (a *view) restoreSessionPanelState(sessionID string) {
	// 离开旧会话前暂停其面板内正在播放的音视频，防止隐藏会话持续解码发声。
	defer func() {
		if a.host.SyncStageGeometry != nil {
			a.host.SyncStageGeometry()
		}
	}()
	for _, tab := range a.panels.PanelTabs {
		if tab != nil && tab.Preview != nil {
			tab.Preview.ImgView.Dragging = false
			tab.Preview.ImgView.Gliding = false
			if tab.Preview.VideoPlayer != nil {
				tab.Preview.VideoPlayer.Pause()
			}
			if tab.Preview.AudioPlayer != nil {
				tab.Preview.AudioPlayer.Pause()
			}
		}
	}
	a.closePanelAddMenu()
	if a.host.ResetPanelHeaderTransient != nil {
		a.host.ResetPanelHeaderTransient()
	}
	if a.panels.SessionPanels != nil {
		if live, ok := a.panels.SessionPanels[sessionID]; ok && live != nil {
			a.panels.PanelOpen = live.Open
			a.panels.PanelHeader.Maximized = live.Maximized && live.Open
			a.panels.PanelTabs = live.Tabs
			a.panels.ActivePanelTabID = live.ActiveTabID
			return
		}
	}

	a.panels.PanelOpen = false
	a.panels.PanelHeader.Maximized = false
	a.panels.PanelTabs = nil
	a.panels.ActivePanelTabID = 0

	saved, ok := a.prefs.PanelSessions[sessionID]
	if !ok {
		return
	}

	var restored []*state.PanelTab
	var deferred []state.SavedPanelTab
	var deferredActive string
	var activeID int
	cwd := a.currentSessionCWD()
	var extra []string
	if proj := a.currentProject(); proj != nil {
		extra = proj.ExtraFolders()
	}

	for idx, st := range saved.Tabs {
		var tab *state.PanelTab
		switch state.PanelTabKind(st.Kind) {
		case state.PanelFiles:
			dir := st.Dir
			if dir == "" {
				dir = cwd
			}
			a.panels.NextPanelTabID++
			fst := &state.FilesPanelState{}
			tab = &state.PanelTab{Id: a.panels.NextPanelTabID, Kind: state.PanelFiles, Files: fst}
			if dir != "" && a.host.Panels != nil {
				a.host.Panels.RebindFilesPanel(fst, dir, extra, true)
			}
		case state.PanelPreview:
			if st.FilePath == "" {
				continue
			}
			if _, err := os.Stat(st.FilePath); err != nil {
				continue
			}
			a.panels.NextPanelTabID++
			wrapVal := true
			if st.Wrap != nil {
				wrapVal = *st.Wrap
			}
			rel := st.FilePath
			if a.host.PreviewRelPath != nil {
				rel = a.host.PreviewRelPath(st.FilePath)
			}
			pst := &state.PreviewPanelState{
				Path:           st.FilePath,
				RelPath:        rel,
				Mode:           state.PreviewLoading,
				ShowSource:     st.ShowSource,
				Wrap:           wrapVal,
				PendingScrollY: st.ScrollY,
			}
			tab = &state.PanelTab{Id: a.panels.NextPanelTabID, Kind: state.PanelPreview, Preview: pst}
			if a.host.LoadFilePreview != nil {
				a.host.LoadFilePreview(pst)
			}
		case state.PanelGit:
			dir := st.Dir
			if dir == "" {
				dir = cwd
			}
			a.panels.NextPanelTabID++
			gst := &state.GitPanelState{Cwd: dir}
			tab = &state.PanelTab{Id: a.panels.NextPanelTabID, Kind: state.PanelGit, Git: gst}
			if dir != "" && a.host.Panels != nil {
				a.host.Panels.RefreshGitPanel(gst)
			}
		case state.PanelTerminal:
			a.panels.NextPanelTabID++
			a.panels.NextTerminalNum++
			tab = &state.PanelTab{Id: a.panels.NextPanelTabID, Kind: state.PanelTerminal, Number: a.panels.NextTerminalNum, Dir: st.Dir, CustomTitle: st.CustomTitle}
			if a.host.StartTerminal != nil {
				a.host.StartTerminal(tab)
			}
		case state.PanelTasks:
			if hasRestoredTabKind(restored, state.PanelTasks) {
				continue
			}
			a.panels.NextPanelTabID++
			tab = &state.PanelTab{Id: a.panels.NextPanelTabID, Kind: state.PanelTasks}
		case state.PanelTrace:
			if hasRestoredTabKind(restored, state.PanelTrace) {
				continue
			}
			a.panels.NextPanelTabID++
			tab = &state.PanelTab{Id: a.panels.NextPanelTabID, Kind: state.PanelTrace}
			if a.host.PrepareTracePanel != nil && sessionID != "" {
				a.host.PrepareTracePanel(sessionID)
			}
		case state.PanelPlan:
			if hasRestoredTabKind(restored, state.PanelPlan) {
				continue
			}
			a.panels.NextPanelTabID++
			pst := &state.PlanPanelState{
				SessionID:  sessionID,
				RequestID:  st.RequestID,
				Title:      st.Title,
				FilePath:   st.FilePath,
				ShowSource: st.ShowSource,
			}
			if a.host.PreparePlanPanel != nil {
				a.host.PreparePlanPanel(sessionID, pst)
			}
			tab = &state.PanelTab{Id: a.panels.NextPanelTabID, Kind: state.PanelPlan, Plan: pst}
		case state.PanelReview:
			if hasRestoredTabKind(restored, state.PanelReview) {
				continue
			}
			dir := st.Dir
			if dir == "" {
				dir = cwd
			}
			a.panels.NextPanelTabID++
			rst := &state.ReviewPanelState{
				SessionID:  sessionID,
				CWD:        dir,
				Title:      st.Title,
				TurnKey:    st.TurnKey,
				SingleFile: st.SingleFile,
				OpenFiles:  map[string]bool{},
				DiffStates: map[string]*editor.DiffState{},
			}
			if a.host.PrepareReviewPanel != nil {
				a.host.PrepareReviewPanel(sessionID, rst)
			}
			tab = &state.PanelTab{Id: a.panels.NextPanelTabID, Kind: state.PanelReview, Review: rst}
		default:
			kindStr := strings.TrimSpace(st.Kind)
			if kindStr == "" || isDeprecatedLegacyPanelKind(kindStr) {
				continue
			}
			// 因为历史配置可能直接驻留内存或来自旧版落盘，所以解码边界统一映射协作面板到新契约 ext: 槽位键。
			if norm, ok := stateprefs.NormalizeLegacyPanelKind(kindStr); ok {
				kindStr = norm
			}
			specTitle, specIcon, specMultiple, ok := a.findActivePluginPanel(kindStr)
			if !ok {
				// 外部插件（ext:）在应用启动时异步加载，暂存待目录就绪后补恢复；已停用/废弃面板直接跳过。
				if strings.HasPrefix(kindStr, externalPluginPanelPrefix) {
					normalizedSaved := st
					normalizedSaved.Kind = kindStr
					if !hasSavedTabKind(deferred, kindStr) {
						deferred = append(deferred, normalizedSaved)
					}
					if idx == saved.ActiveIdx {
						deferredActive = kindStr
					}
				}
				continue
			}
			if existing := findRestoredTabByKind(restored, state.PanelTabKind(kindStr)); !specMultiple && existing != nil {
				if idx == saved.ActiveIdx {
					activeID = existing.Id
				}
				continue
			}
			title := specTitle
			if title == "" {
				title = strings.TrimSpace(st.Title)
			}
			if title == "" {
				title = kindStr
			}
			a.panels.NextPanelTabID++
			tab = &state.PanelTab{
				Id:    a.panels.NextPanelTabID,
				Kind:  state.PanelTabKind(kindStr),
				Title: title,
				Icon:  specIcon,
			}
		}
		if tab != nil {
			restored = append(restored, tab)
			if idx == saved.ActiveIdx {
				activeID = tab.Id
			}
		}
	}
	if len(restored) > 0 && activeID == 0 {
		activeID = restored[0].Id
	}
	a.panels.PanelTabs = restored
	a.panels.ActivePanelTabID = activeID
	a.panels.PanelOpen = saved.Open && len(restored) > 0
	st := a.ensureSessionPanel(sessionID)
	st.Open = a.panels.PanelOpen
	st.Tabs = restored
	st.ActiveTabID = activeID
	st.DeferredTabs = deferred
	st.DeferredOpen = saved.Open && len(deferred) > 0
	st.DeferredActive = deferredActive
}

func (a *view) rehydrateDeferredPluginPanels(sessionID string) bool {
	if a == nil || !a.ready || a.panels.SessionPanels == nil {
		return false
	}
	restoredAny := false
	rehydrateOne := func(sid string, st *state.SessionPanelState) bool {
		if st == nil || len(st.DeferredTabs) == 0 {
			return false
		}
		wasDeferredOpen := st.DeferredOpen
		deferredActive := strings.TrimSpace(st.DeferredActive)
		if norm, ok := stateprefs.NormalizeLegacyPanelKind(deferredActive); ok {
			deferredActive = norm
			st.DeferredActive = norm
		}
		var remaining []state.SavedPanelTab
		changed := false
		for _, saved := range st.DeferredTabs {
			kindStr := strings.TrimSpace(saved.Kind)
			if norm, ok := stateprefs.NormalizeLegacyPanelKind(kindStr); ok {
				kindStr = norm
				saved.Kind = norm
			}
			specTitle, specIcon, specMultiple, ok := a.findActivePluginPanel(kindStr)
			if !ok {
				remaining = append(remaining, saved)
				continue
			}
			if existing := findRestoredTabByKind(st.Tabs, state.PanelTabKind(kindStr)); !specMultiple && existing != nil {
				if deferredActive != "" && deferredActive == kindStr {
					st.ActiveTabID = existing.Id
					deferredActive = ""
					st.DeferredActive = ""
					changed = true
				}
				continue
			}
			title := specTitle
			if title == "" {
				title = strings.TrimSpace(saved.Title)
			}
			if title == "" {
				title = kindStr
			}
			a.panels.NextPanelTabID++
			tab := &state.PanelTab{
				Id:    a.panels.NextPanelTabID,
				Kind:  state.PanelTabKind(kindStr),
				Title: title,
				Icon:  specIcon,
			}
			st.Tabs = append(st.Tabs, tab)
			if st.ActiveTabID == 0 || (deferredActive != "" && deferredActive == kindStr) {
				st.ActiveTabID = tab.Id
				if deferredActive == kindStr {
					deferredActive = ""
					st.DeferredActive = ""
				}
			}
			changed = true
		}
		st.DeferredTabs = remaining
		if len(remaining) == 0 {
			st.DeferredOpen = false
			st.DeferredActive = ""
		}
		if !changed {
			return false
		}
		if wasDeferredOpen || st.DeferredOpen || len(st.Tabs) > 0 {
			if saved, ok := a.prefs.PanelSessions[sid]; ok && saved.Open {
				st.Open = true
			} else if wasDeferredOpen && len(st.Tabs) > 0 {
				st.Open = true
			}
		}
		if a.currentID() == sid {
			a.panels.PanelTabs = st.Tabs
			a.panels.ActivePanelTabID = st.ActiveTabID
			a.panels.PanelOpen = st.Open
			if a.host.SyncStageGeometry != nil {
				a.host.SyncStageGeometry()
			}
		}
		return true
	}
	if st := a.panels.SessionPanels[sessionID]; st != nil && rehydrateOne(sessionID, st) {
		restoredAny = true
	}
	for sid, st := range a.panels.SessionPanels {
		if sid == sessionID {
			continue
		}
		if rehydrateOne(sid, st) {
			restoredAny = true
		}
	}
	return restoredAny
}

func (a *view) migrateDraftPanelState(newSessionID string) {
	if newSessionID == "" {
		return
	}
	if a.panels.SessionPanels != nil {
		if st, ok := a.panels.SessionPanels[""]; ok {
			a.panels.SessionPanels[newSessionID] = st
			delete(a.panels.SessionPanels, "")
		}
	}
	for _, pw := range a.panels.PanelWindows {
		if pw != nil && pw.OwnerSessionID == "" {
			pw.OwnerSessionID = newSessionID
		}
	}
	if a.prefs.PanelSessions != nil {
		if st, ok := a.prefs.PanelSessions[""]; ok {
			a.prefs.PanelSessions[newSessionID] = st
			delete(a.prefs.PanelSessions, "")
			a.savePreferences()
		}
	}
}

func (a *view) cleanupPanelTabsOnce(cleaned *[]*state.PanelTab, tabs []*state.PanelTab) {
	if a.host.CleanupPanelTab == nil {
		return
	}
	for _, tab := range tabs {
		if tab == nil || slices.Contains(*cleaned, tab) {
			continue
		}
		*cleaned = append(*cleaned, tab)
		a.host.CleanupPanelTab(tab)
	}
}

func (a *view) cleanupSessionPanels(sessionID string) {
	var cleaned []*state.PanelTab
	if a.panels.SessionPanels != nil {
		if st, ok := a.panels.SessionPanels[sessionID]; ok && st != nil {
			a.cleanupPanelTabsOnce(&cleaned, st.Tabs)
			delete(a.panels.SessionPanels, sessionID)
		}
	}
	if a.currentID() == sessionID {
		// 因为当前会话可能存在尚未回写进 SessionPanels 的标签，所以丢弃 PanelTabs 前也统一走去重释放。
		a.cleanupPanelTabsOnce(&cleaned, a.panels.PanelTabs)
		a.panels.PanelTabs = nil
		a.panels.ActivePanelTabID = 0
		a.panels.PanelOpen = false
		a.panels.PanelHeader.Maximized = false
	}
	if a.prefs.PanelSessions != nil {
		if _, exists := a.prefs.PanelSessions[sessionID]; exists {
			delete(a.prefs.PanelSessions, sessionID)
			a.savePreferences()
		}
	}
	// 先拍快照再关闭，避免 closePanelWindow 原地删除 a.panelWindows 元素导致跳过相邻窗口。
	var owned []*state.PanelPopoutWindow
	for _, pw := range a.panels.PanelWindows {
		if pw.OwnerSessionID == sessionID {
			owned = append(owned, pw)
		}
	}
	for _, pw := range owned {
		a.closePanelWindow(pw, true)
	}
}

func (a *view) closeAllSessionTerminals() {
	var cleaned []*state.PanelTab
	a.cleanupPanelTabsOnce(&cleaned, a.panels.PanelTabs)
	for _, st := range a.panels.SessionPanels {
		if st == nil {
			continue
		}
		a.cleanupPanelTabsOnce(&cleaned, st.Tabs)
	}
	a.closeAllPopoutWindows()
}
