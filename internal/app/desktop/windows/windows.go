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
	if a == nil || a.App == nil {
		return false
	}
	return a.HasFocusedPopoutAtomic()
}

// --- 按会话保存与重启恢复面板状态 ---

const externalPluginPanelPrefix = "ext:"

// findActivePluginPanel 在已启用的插件面板注册表中按 kind 查找标题、图标与是否允许同种多开。
func (a *view) findActivePluginPanel(kind string) (title string, icon *ui.SVG, multiple, ok bool) {
	trimmed := strings.TrimSpace(kind)
	if a == nil || a.App == nil || trimmed == "" {
		return "", nil, false, false
	}
	if a.RT == nil || a.RT.Ext == nil || a.RT.Ext.Plugins == nil {
		return "", nil, false, false
	}
	loc := ""
	if a.Host.ChosenLocale != nil {
		loc = strings.TrimSpace(a.Host.ChosenLocale())
	}
	if loc == "" {
		loc = locales.ActiveLocale()
	}
	m := locales.In(loc)
	for _, pc := range a.RT.Ext.Plugins.PanelTabContributors() {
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

func hasRestoredTabKind(tabs []*state.PanelTab, kind state.PanelTabKind) bool {
	for _, tab := range tabs {
		if tab != nil && tab.Kind == kind {
			return true
		}
	}
	return false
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
			if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Plugins != nil {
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
	sid := a.CurrentID
	st := a.EnsureSessionPanel(sid)
	st.Open = a.Panels.PanelOpen
	st.Maximized = a.Panels.PanelHeader.Maximized
	st.Tabs = a.Panels.PanelTabs
	st.ActiveTabID = a.Panels.ActivePanelTabID
	saved := a.panelStateForSave(a.Panels.PanelOpen, st.Width, a.Panels.PanelTabs, a.Panels.ActivePanelTabID)
	// 冷启动外部插件尚未注册完成前，保留暂存的 ext: 插件标签，防止中间保存将其从磁盘抹除。
	for _, deferred := range st.DeferredTabs {
		if !hasSavedTabKind(saved.Tabs, deferred.Kind) {
			saved.Tabs = append(saved.Tabs, deferred)
		}
	}
	if len(st.DeferredTabs) > 0 && st.DeferredOpen {
		saved.Open = true
	}
	if a.Prefs.PanelSessions == nil {
		a.Prefs.PanelSessions = map[string]state.SavedPanelState{}
	}
	if !saved.Open && len(saved.Tabs) == 0 && saved.Width <= 0 {
		delete(a.Prefs.PanelSessions, sid)
	} else {
		a.Prefs.PanelSessions[sid] = saved
	}
	a.SavePreferences()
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
	for _, tab := range a.Panels.PanelTabs {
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
	a.ClosePanelAddMenu()
	if a.host.ResetPanelHeaderTransient != nil {
		a.host.ResetPanelHeaderTransient()
	}
	if a.Panels.SessionPanels != nil {
		if live, ok := a.Panels.SessionPanels[sessionID]; ok && live != nil {
			a.Panels.PanelOpen = live.Open
			a.Panels.PanelHeader.Maximized = live.Maximized && live.Open
			a.Panels.PanelTabs = live.Tabs
			a.Panels.ActivePanelTabID = live.ActiveTabID
			return
		}
	}

	a.Panels.PanelOpen = false
	a.Panels.PanelHeader.Maximized = false
	a.Panels.PanelTabs = nil
	a.Panels.ActivePanelTabID = 0

	saved, ok := a.Prefs.PanelSessions[sessionID]
	if !ok {
		return
	}

	var restored []*state.PanelTab
	var deferred []state.SavedPanelTab
	var deferredActive string
	var activeID int
	cwd := a.CurrentSessionCWD()
	var extra []string
	if proj := a.CurrentProject(); proj != nil {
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
			a.Panels.NextPanelTabID++
			fst := &state.FilesPanelState{}
			tab = &state.PanelTab{Id: a.Panels.NextPanelTabID, Kind: state.PanelFiles, Files: fst}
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
			a.Panels.NextPanelTabID++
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
			tab = &state.PanelTab{Id: a.Panels.NextPanelTabID, Kind: state.PanelPreview, Preview: pst}
			if a.host.LoadFilePreview != nil {
				a.host.LoadFilePreview(pst)
			}
		case state.PanelGit:
			dir := st.Dir
			if dir == "" {
				dir = cwd
			}
			a.Panels.NextPanelTabID++
			gst := &state.GitPanelState{Cwd: dir}
			tab = &state.PanelTab{Id: a.Panels.NextPanelTabID, Kind: state.PanelGit, Git: gst}
			if dir != "" && a.host.Panels != nil {
				a.host.Panels.RefreshGitPanel(gst)
			}
		case state.PanelTerminal:
			a.Panels.NextPanelTabID++
			a.Panels.NextTerminalNum++
			tab = &state.PanelTab{Id: a.Panels.NextPanelTabID, Kind: state.PanelTerminal, Number: a.Panels.NextTerminalNum, Dir: st.Dir, CustomTitle: st.CustomTitle}
			if a.host.StartTerminal != nil {
				a.host.StartTerminal(tab)
			}
		case state.PanelTasks:
			if hasRestoredTabKind(restored, state.PanelTasks) {
				continue
			}
			a.Panels.NextPanelTabID++
			tab = &state.PanelTab{Id: a.Panels.NextPanelTabID, Kind: state.PanelTasks}
		case state.PanelTrace:
			if hasRestoredTabKind(restored, state.PanelTrace) {
				continue
			}
			a.Panels.NextPanelTabID++
			tab = &state.PanelTab{Id: a.Panels.NextPanelTabID, Kind: state.PanelTrace}
			if a.host.PrepareTracePanel != nil && sessionID != "" {
				a.host.PrepareTracePanel(sessionID)
			}
		case state.PanelPlan:
			if hasRestoredTabKind(restored, state.PanelPlan) {
				continue
			}
			a.Panels.NextPanelTabID++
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
			tab = &state.PanelTab{Id: a.Panels.NextPanelTabID, Kind: state.PanelPlan, Plan: pst}
		case state.PanelReview:
			if hasRestoredTabKind(restored, state.PanelReview) {
				continue
			}
			dir := st.Dir
			if dir == "" {
				dir = cwd
			}
			a.Panels.NextPanelTabID++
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
			tab = &state.PanelTab{Id: a.Panels.NextPanelTabID, Kind: state.PanelReview, Review: rst}
		default:
			kindStr := strings.TrimSpace(st.Kind)
			if kindStr == "" || isDeprecatedLegacyPanelKind(kindStr) {
				continue
			}
			specTitle, specIcon, specMultiple, ok := a.findActivePluginPanel(kindStr)
			if !ok {
				// 外部插件（ext:）在应用启动时异步加载，暂存待目录就绪后补恢复；已停用/废弃面板直接跳过。
				if strings.HasPrefix(kindStr, externalPluginPanelPrefix) {
					deferred = append(deferred, st)
					if idx == saved.ActiveIdx {
						deferredActive = kindStr
					}
				}
				continue
			}
			if !specMultiple && hasRestoredTabKind(restored, state.PanelTabKind(kindStr)) {
				continue
			}
			title := specTitle
			if title == "" {
				title = strings.TrimSpace(st.Title)
			}
			if title == "" {
				title = kindStr
			}
			a.Panels.NextPanelTabID++
			tab = &state.PanelTab{
				Id:    a.Panels.NextPanelTabID,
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
	a.Panels.PanelTabs = restored
	a.Panels.ActivePanelTabID = activeID
	a.Panels.PanelOpen = saved.Open && len(restored) > 0
	st := a.EnsureSessionPanel(sessionID)
	st.Open = a.Panels.PanelOpen
	st.Tabs = restored
	st.ActiveTabID = activeID
	st.DeferredTabs = deferred
	st.DeferredOpen = saved.Open && len(deferred) > 0
	st.DeferredActive = deferredActive
}

func (a *view) rehydrateDeferredPluginPanels(sessionID string) bool {
	if a == nil || a.App == nil || a.Panels.SessionPanels == nil {
		return false
	}
	restoredAny := false
	rehydrateOne := func(sid string, st *state.SessionPanelState) bool {
		if st == nil || len(st.DeferredTabs) == 0 {
			return false
		}
		var remaining []state.SavedPanelTab
		changed := false
		for _, saved := range st.DeferredTabs {
			kindStr := strings.TrimSpace(saved.Kind)
			specTitle, specIcon, specMultiple, ok := a.findActivePluginPanel(kindStr)
			if !ok {
				remaining = append(remaining, saved)
				continue
			}
			if !specMultiple && hasRestoredTabKind(st.Tabs, state.PanelTabKind(kindStr)) {
				continue
			}
			title := specTitle
			if title == "" {
				title = strings.TrimSpace(saved.Title)
			}
			if title == "" {
				title = kindStr
			}
			a.Panels.NextPanelTabID++
			tab := &state.PanelTab{
				Id:    a.Panels.NextPanelTabID,
				Kind:  state.PanelTabKind(kindStr),
				Title: title,
				Icon:  specIcon,
			}
			st.Tabs = append(st.Tabs, tab)
			if st.ActiveTabID == 0 || (st.DeferredActive != "" && st.DeferredActive == kindStr) {
				st.ActiveTabID = tab.Id
				if st.DeferredActive == kindStr {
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
		if st.DeferredOpen || len(st.Tabs) > 0 {
			if saved, ok := a.Prefs.PanelSessions[sid]; ok && saved.Open {
				st.Open = true
			}
		}
		if a.CurrentID == sid {
			a.Panels.PanelTabs = st.Tabs
			a.Panels.ActivePanelTabID = st.ActiveTabID
			a.Panels.PanelOpen = st.Open
			if a.host.SyncStageGeometry != nil {
				a.host.SyncStageGeometry()
			}
		}
		return true
	}
	if st := a.Panels.SessionPanels[sessionID]; st != nil && rehydrateOne(sessionID, st) {
		restoredAny = true
	}
	for sid, st := range a.Panels.SessionPanels {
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
	if a.Panels.SessionPanels != nil {
		if st, ok := a.Panels.SessionPanels[""]; ok {
			a.Panels.SessionPanels[newSessionID] = st
			delete(a.Panels.SessionPanels, "")
		}
	}
	for _, pw := range a.Panels.PanelWindows {
		if pw != nil && pw.OwnerSessionID == "" {
			pw.OwnerSessionID = newSessionID
		}
	}
	if a.Prefs.PanelSessions != nil {
		if st, ok := a.Prefs.PanelSessions[""]; ok {
			a.Prefs.PanelSessions[newSessionID] = st
			delete(a.Prefs.PanelSessions, "")
			a.SavePreferences()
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
	if a.Panels.SessionPanels != nil {
		if st, ok := a.Panels.SessionPanels[sessionID]; ok && st != nil {
			a.cleanupPanelTabsOnce(&cleaned, st.Tabs)
			delete(a.Panels.SessionPanels, sessionID)
		}
	}
	if a.CurrentID == sessionID {
		// 因为当前会话可能存在尚未回写进 SessionPanels 的标签，所以丢弃 PanelTabs 前也统一走去重释放。
		a.cleanupPanelTabsOnce(&cleaned, a.Panels.PanelTabs)
		a.Panels.PanelTabs = nil
		a.Panels.ActivePanelTabID = 0
		a.Panels.PanelOpen = false
		a.Panels.PanelHeader.Maximized = false
	}
	if a.Prefs.PanelSessions != nil {
		if _, exists := a.Prefs.PanelSessions[sessionID]; exists {
			delete(a.Prefs.PanelSessions, sessionID)
			a.SavePreferences()
		}
	}
	// 先拍快照再关闭，避免 closePanelWindow 原地删除 a.panelWindows 元素导致跳过相邻窗口。
	var owned []*state.PanelPopoutWindow
	for _, pw := range a.Panels.PanelWindows {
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
	a.cleanupPanelTabsOnce(&cleaned, a.Panels.PanelTabs)
	for _, st := range a.Panels.SessionPanels {
		if st == nil {
			continue
		}
		a.cleanupPanelTabsOnce(&cleaned, st.Tabs)
	}
	a.closeAllPopoutWindows()
}
