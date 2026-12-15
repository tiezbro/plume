// subagent_tabs_host.go 封装子智能体右侧多标签页的打开/聚焦/切换/元信息/清理编排，以及发轮前工作区面板只读快照采样。
package turnhost

import (
	"cmp"
	"strings"
	"sync"

	deskwin "plume/internal/app/desktop/windows"
	panelfiles "plume/internal/app/panel/files"
	panelframe "plume/internal/app/panel/frame"
	panelgit "plume/internal/app/panel/git"
	panelpreview "plume/internal/app/panel/preview"
	panelterminal "plume/internal/app/panel/terminal"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/prefs"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent/delivery"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
)

// BrowserPanelTabSnapshot 是暴露给发轮上下文的内置浏览器网页标签只读值快照。
type BrowserPanelTabSnapshot struct {
	TabID         string
	Title         string
	URL           string
	LocalPath     string
	Active        bool
	Loading       bool
	ViewportLabel string
	AgentCount    int
}

// WorkspacePanelTabSnapshot 描述单个工作区面板标签页在发轮前采样的只读摘要。
type WorkspacePanelTabSnapshot struct {
	ID            int
	Kind          state.PanelTabKind
	Title         string
	Active        bool
	Popout        bool
	PreviewPath   string
	PreviewMode   string
	FilesRoot     string
	FilesSelected string
	FilesQuery    string
	TerminalCWD   string
	TerminalState string
	GitNotRepo    bool
	GitBranch     string
	GitChanges    int
}

// WorkspacePanelStateSnapshot 描述指定会话右侧工作区面板与关联弹出窗的只读聚合快照。
type WorkspacePanelStateSnapshot struct {
	Open       bool
	Maximized  bool
	Tabs       []WorkspacePanelTabSnapshot
	PopoutTabs []WorkspacePanelTabSnapshot
}

func isSubagentTaskRecord(rec delivery.TaskRecord) bool {
	return rec.Origin == "" || rec.Origin == delivery.TaskOriginLocal || rec.Origin == delivery.TaskOriginProviderNative
}

func listSubagentTasksForSession(a *state.App, parentID string) []delivery.TaskRecord {
	if a == nil || a.RT == nil || a.RT.Collab == nil || a.RT.Collab.Tasks() == nil {
		return nil
	}
	sid := strings.TrimSpace(parentID)
	if sid == "" {
		return nil
	}
	all := a.RT.Collab.Tasks().ListForParent(sid)
	if len(all) == 0 {
		return nil
	}
	out := make([]delivery.TaskRecord, 0, len(all))
	for _, rec := range all {
		if isSubagentTaskRecord(rec) {
			out = append(out, rec)
		}
	}
	return out
}

func resolveSubagentTabParentSession(a *state.App, ctrl *panelframe.Controller, binder *SubagentTabBinder, tabID int) (string, string) {
	var savedTitle, tabKey, parentSID string
	if ctrl != nil && tabID > 0 {
		if ref, ok := ctrl.TabByID(tabID); ok {
			tabKey = strings.TrimSpace(ref.Key)
			parentSID = strings.TrimSpace(ref.Owner.SessionID)
			if binder != nil && binder.BoundTaskID(tabID) == "" {
				if tid, ok := strings.CutPrefix(tabKey, prefs.CanonicalPanelKindSubagents+":"); ok && strings.TrimSpace(tid) != "" {
					binder.BindTab(tabID, parentSID, strings.TrimSpace(tid))
				}
			}
		}
	}
	if parentSID == "" && binder != nil && a != nil && a.RT != nil && a.RT.Collab != nil && a.RT.Collab.Tasks() != nil {
		if tid := binder.BoundTaskID(tabID); tid != "" {
			if rec, ok := a.RT.Collab.Tasks().Get(tid); ok && strings.TrimSpace(rec.ParentSessionID) != "" {
				parentSID = strings.TrimSpace(rec.ParentSessionID)
			}
		}
	}
	if parentSID == "" && a != nil {
		parentSID = strings.TrimSpace(a.ActiveSessionID())
	}
	if a != nil && parentSID != "" && tabKey != "" && a.Prefs.PanelSessions != nil {
		if saved, ok := a.Prefs.PanelSessions[parentSID]; ok {
			for _, st := range saved.Tabs {
				if strings.TrimSpace(st.Key) == tabKey && strings.TrimSpace(st.Title) != "" {
					savedTitle = strings.TrimSpace(st.Title)
					break
				}
			}
		}
	}
	return parentSID, savedTitle
}

func collectSubagentSiblingTabIDs(ctrl *panelframe.Controller, parentID string) (activeTabID int, siblings []int) {
	if ctrl == nil {
		return 0, nil
	}
	kindStr := prefs.CanonicalPanelKindSubagents
	snap := ctrl.LayoutSnapshot(parentID)
	if snap.Open {
		for _, ref := range snap.Tabs {
			if ref.ID == snap.ActiveTabID && ref.Kind == kindStr {
				activeTabID = ref.ID
				break
			}
		}
	}
	for _, ref := range snap.Tabs {
		if ref.Kind == kindStr {
			siblings = append(siblings, ref.ID)
		}
	}
	for _, ref := range snap.Detached {
		if ref.Kind == kindStr {
			siblings = append(siblings, ref.ID)
		}
	}
	return activeTabID, siblings
}

func pendingSubagentApprovalDetail(a *state.App, childSessionID string) (bool, string) {
	cid := strings.TrimSpace(childSessionID)
	if a == nil || cid == "" {
		return false, ""
	}
	for _, pa := range a.AgentRuntime.Approvals {
		if pa != nil && pa.Req.SessionID == cid {
			return true, strings.TrimSpace(pa.Req.ToolName)
		}
	}
	return false, ""
}

// SubagentPanelTabMeta 按子智能体顶层标签页归属的唯一任务，生成自动区分标题、完整悬停提示与精准待审批红点。
func SubagentPanelTabMeta(
	a *state.App,
	ctrl *panelframe.Controller,
	binder *SubagentTabBinder,
	tabID int,
	m locales.Messages,
) stateplugins.PanelTabMeta {
	parentID, savedTitle := resolveSubagentTabParentSession(a, ctrl, binder, tabID)
	tasks := listSubagentTasksForSession(a, parentID)
	activeTabID, siblings := collectSubagentSiblingTabIDs(ctrl, parentID)
	return binder.BuildPanelTabMeta(
		tabID,
		parentID,
		savedTitle,
		activeTabID,
		siblings,
		tasks,
		func(childSessionID string) (bool, string) {
			return pendingSubagentApprovalDetail(a, childSessionID)
		},
		m,
	)
}

// CleanupSubagentPanelTab 在关闭单个子智能体顶层标签页时释放其任务绑定；仅当该会话最后一个子智能体标签关闭后记录手动抑制态。
func CleanupSubagentPanelTab(a *state.App, ctrl *panelframe.Controller, binder *SubagentTabBinder, tabID int) {
	if binder == nil {
		return
	}
	parentID, _ := resolveSubagentTabParentSession(a, ctrl, binder, tabID)
	hasOther := false
	if ctrl != nil && parentID != "" {
		kindStr := prefs.CanonicalPanelKindSubagents
		snap := ctrl.LayoutSnapshot(parentID)
		for _, ref := range snap.Tabs {
			if ref.ID != tabID && ref.Kind == kindStr {
				hasOther = true
				break
			}
		}
	}
	binder.CleanupTab(tabID, parentID, hasOther)
}

func initialSubagentTabTitle(taskID string, tasks []delivery.TaskRecord) string {
	en := isEnglishMessages(locales.In(locales.ActiveLocale()))
	if taskID != "" {
		for _, t := range tasks {
			if t.ID == taskID {
				return FormatSubagentTaskTabTitle(t, tasks, en)
			}
		}
	}
	return SubagentDefaultPanelTitle(en)
}

// OpenSubagentTask 选中目标任务并在右侧打开或聚焦该子智能体专属的顶层多实例标签页，返回打开后的 PanelTabRef 与解析后的任务 ID。
func OpenSubagentTask(
	a *state.App,
	ctrl *panelframe.Controller,
	binder *SubagentTabBinder,
	sessionID, taskID string,
) (statewf.PanelTabRef, string, bool) {
	if a == nil || ctrl == nil {
		return statewf.PanelTabRef{}, "", false
	}
	sid := cmp.Or(strings.TrimSpace(sessionID), strings.TrimSpace(a.ActiveSessionID()))
	tid := strings.TrimSpace(taskID)
	kindStr := prefs.CanonicalPanelKindSubagents
	kind := state.PanelTabKind(kindStr)
	tasks := listSubagentTasksForSession(a, sid)

	if tid != "" && binder != nil {
		binder.ClearManualClosed(sid)
	}
	activeTabID, _ := collectSubagentSiblingTabIDs(ctrl, sid)
	if tid == "" && len(tasks) > 0 {
		if resolved, ok := binder.ResolveSelectedTask(sid, activeTabID, tasks); ok {
			tid = resolved.ID
		}
	}

	scope := ctrl.CurrentScope()
	if sid != "" && strings.TrimSpace(a.ActiveSessionID()) != sid {
		scope = statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: sid}
	}
	snap := ctrl.LayoutSnapshot(scope.SessionID)
	title := initialSubagentTabTitle(tid, tasks)

	var matchedKey string
	if tid != "" {
		wantKey := kindStr + ":" + tid
		for _, ref := range snap.Tabs {
			if ref.Kind != kindStr {
				continue
			}
			if ref.Key == wantKey || (binder != nil && binder.BoundTaskID(ref.ID) == tid) {
				matchedKey = ref.Key
				break
			}
		}
		if matchedKey == "" {
			valid := make(map[string]bool, len(tasks))
			for _, t := range tasks {
				valid[t.ID] = true
			}
			for _, ref := range snap.Tabs {
				if ref.Kind != kindStr {
					continue
				}
				boundID := ""
				if binder != nil {
					boundID = binder.BoundTaskID(ref.ID)
				}
				if boundID == "" || !valid[boundID] {
					if ctrl.RebindTabKey(ref.ID, wantKey) {
						matchedKey = wantKey
					} else {
						matchedKey = ref.Key
					}
					if binder != nil {
						binder.BindTab(ref.ID, sid, tid)
					}
					break
				}
			}
		}
		if matchedKey == "" {
			matchedKey = wantKey
		}
	} else {
		if preferred, ok := findPreferredSubagentTab(snap, binder, sid); ok {
			matchedKey = preferred.Key
			if binder != nil {
				tid = binder.BoundTaskID(preferred.ID)
			}
		}
	}

	ref, ok := ctrl.Open(panelframe.OpenRequest{
		Kind:      kind,
		Scope:     scope,
		Key:       matchedKey,
		Title:     title,
		Icon:      icons.Bot,
		Multiple:  true,
		OpenPanel: true,
	})
	if !ok {
		return statewf.PanelTabRef{}, tid, false
	}
	if binder != nil {
		if tid != "" {
			binder.BindTab(ref.ID, sid, tid)
		} else {
			binder.ClearManualClosed(sid)
		}
	}
	a.Signals.Notify(kit.DomainPanel, kit.DomainPlugins)
	return ref, tid, true
}

func findPreferredSubagentTab(snap panelframe.LayoutSnapshot, binder *SubagentTabBinder, sessionID string) (statewf.PanelTabRef, bool) {
	kindStr := prefs.CanonicalPanelKindSubagents
	var first statewf.PanelTabRef
	var matchedSel statewf.PanelTabRef
	selID := ""
	if binder != nil {
		selID = binder.SelectedTaskID(sessionID)
	}
	for _, ref := range snap.Tabs {
		if ref.Kind != kindStr {
			continue
		}
		if ref.ID == snap.ActiveTabID {
			return ref, true
		}
		if first.ID == 0 {
			first = ref
		}
		if selID != "" && binder != nil && binder.BoundTaskID(ref.ID) == selID {
			matchedSel = ref
		}
	}
	if matchedSel.ID > 0 {
		return matchedSel, true
	}
	return first, first.ID > 0
}

// ToggleSubagentPanel 响应 ⌥⌘U 快捷键：当前激活页已是子智能体标签时收起面板；已有未聚焦标签时优先激活而不重复新建。
func ToggleSubagentPanel(
	a *state.App,
	ctrl *panelframe.Controller,
	binder *SubagentTabBinder,
	toggleShortcut func(state.PanelTabKind),
	openTask func(sessionID, taskID string),
) {
	if a == nil || ctrl == nil {
		return
	}
	kindStr := prefs.CanonicalPanelKindSubagents
	kind := state.PanelTabKind(kindStr)
	sid := strings.TrimSpace(a.ActiveSessionID())
	if ctrl.IsPanelOpen() {
		if cur, ok := ctrl.ActiveTab(); ok && cur.Kind == kindStr {
			if toggleShortcut != nil {
				toggleShortcut(kind)
			}
			a.Signals.Notify(kit.DomainPanel, kit.DomainPlugins)
			return
		}
	}
	snap := ctrl.LayoutSnapshot(sid)
	if existing, ok := findPreferredSubagentTab(snap, binder, sid); ok {
		tid := ""
		if binder != nil {
			tid = binder.BoundTaskID(existing.ID)
		}
		if tid == "" {
			tasks := listSubagentTasksForSession(a, sid)
			activeTabID, siblings := collectSubagentSiblingTabIDs(ctrl, sid)
			if resolved, ok := binder.ResolveTaskForTab(existing.ID, sid, ctrl.TabLabelFor(existing, locales.Messages{}), activeTabID, siblings, tasks); ok {
				tid = resolved.ID
			}
		}
		_, _ = ctrl.Open(panelframe.OpenRequest{
			Kind:      kind,
			Scope:     statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: sid},
			Key:       existing.Key,
			Multiple:  true,
			OpenPanel: true,
		})
		if binder != nil && tid != "" {
			binder.BindTab(existing.ID, sid, tid)
		}
		a.Signals.Notify(kit.DomainPanel, kit.DomainPlugins)
		return
	}
	if sid == "" {
		return
	}
	if openTask != nil {
		openTask(sid, "")
	}
}

// PanelSnapshotHosts 聚合发轮前工作区面板采样所需的叶子 Host 指针。
type PanelSnapshotHosts struct {
	Frame    *panelframe.Controller
	Files    *panelfiles.Host
	Git      *panelgit.Host
	Preview  *panelpreview.Host
	Terminal *panelterminal.Host
	Windows  *deskwin.Host
}

// SnapshotWorkspacePanelState 在 UI 主线程一次性采集指定会话右侧工作区面板与关联弹出窗的只读值快照。
func SnapshotWorkspacePanelState(sessionID string, hosts PanelSnapshotHosts) WorkspacePanelStateSnapshot {
	if hosts.Frame == nil {
		return WorkspacePanelStateSnapshot{}
	}
	sid := strings.TrimSpace(sessionID)
	layout := hosts.Frame.LayoutSnapshot(sid)
	out := WorkspacePanelStateSnapshot{
		Open:      layout.Open,
		Maximized: layout.Maximized,
	}
	m := locales.In(locales.ActiveLocale())
	buildTab := func(ref statewf.PanelTabRef, active, popout bool) WorkspacePanelTabSnapshot {
		item := WorkspacePanelTabSnapshot{
			ID:     ref.ID,
			Kind:   state.PanelTabKind(ref.Kind),
			Title:  hosts.Frame.TabLabelFor(ref, m),
			Active: active,
			Popout: popout,
		}
		switch item.Kind {
		case state.PanelPreview:
			if path, mode, ok := panelpreview.InspectContext(hosts.Preview, ref.ID); ok {
				item.PreviewPath, item.PreviewMode = path, mode
			}
		case state.PanelFiles:
			if root, sel, query, ok := panelfiles.InspectContext(hosts.Files, ref.ID); ok {
				item.FilesRoot, item.FilesSelected, item.FilesQuery = root, sel, query
			}
		case state.PanelTerminal:
			if cwd, title, status, ok := panelterminal.InspectContext(hosts.Terminal, ref.ID); ok {
				item.TerminalCWD, item.TerminalState = cwd, status
				if strings.TrimSpace(item.Title) == "" {
					item.Title = title
				}
			}
		case state.PanelGit:
			if notRepo, branch, changes, ok := panelgit.InspectContext(hosts.Git, ref.ID); ok {
				item.GitNotRepo, item.GitBranch, item.GitChanges = notRepo, branch, changes
			}
		}
		return item
	}
	if len(layout.Tabs) > 0 {
		out.Tabs = make([]WorkspacePanelTabSnapshot, 0, len(layout.Tabs))
		for _, ref := range layout.Tabs {
			out.Tabs = append(out.Tabs, buildTab(ref, ref.ID == layout.ActiveTabID, false))
		}
	}
	for _, ref := range deskwin.PopoutTabRefs(hosts.Windows) {
		if strings.TrimSpace(ref.Owner.SessionID) != sid {
			continue
		}
		out.PopoutTabs = append(out.PopoutTabs, buildTab(ref, false, true))
	}
	return out
}

// AttachSubagentAutoRevealListener 监听任务账本中活跃子智能体由 0→1 的跃迁，
// 在未被用户手动关闭且尚未打开子智能体面板时自动聚焦最新活跃任务。
func AttachSubagentAutoRevealListener(
	a *state.App,
	rt *state.Runtime,
	ctrl *panelframe.Controller,
	binder *SubagentTabBinder,
	isEnabled func() bool,
	openTask func(parentID, taskID string),
) func() {
	if a == nil || rt == nil || rt.Collab == nil || rt.Collab.Tasks() == nil {
		return func() {}
	}
	ledger := rt.Collab.Tasks()
	var prevActive sync.Map // parentID(string) -> int
	return ledger.Subscribe(func(parentID string) {
		pid := strings.TrimSpace(parentID)
		if pid == "" {
			return
		}
		active := 0
		var newestActive delivery.TaskRecord
		for _, rec := range ledger.ListForParent(pid) {
			if isSubagentTaskRecord(rec) && rec.State.IsActive() {
				active++
				if newestActive.ID == "" ||
					rec.CreatedAt > newestActive.CreatedAt ||
					(rec.CreatedAt == newestActive.CreatedAt && rec.ID > newestActive.ID) {
					newestActive = rec
				}
			}
		}
		prevVal, _ := prevActive.Swap(pid, active)
		if prevCount, _ := prevVal.(int); prevCount == 0 && active > 0 {
			targetTaskID := newestActive.ID
			rt.Dispatch(func() {
				kind := state.PanelTabKind(prefs.CanonicalPanelKindSubagents)
				alreadyOpen := ctrl != nil && ctrl.IsPanelOpen() && len(ctrl.MainTabIDsByKind(kind)) > 0
				manualClosed := binder != nil && binder.IsManualClosed(pid)
				if a.ActiveSessionID() == pid && isEnabled != nil && isEnabled() && !manualClosed && !alreadyOpen {
					if openTask != nil {
						openTask(pid, targetTaskID)
					}
				}
			})
		}
	})
}
