// sidebar_session_tree.go 实现侧栏会话分组 FNV 签名缓存、项目内排序、父子分叉树、1.0 拖拽排序与组状态汇总。
package sessions

import (
	"math"
	"sort"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
)

func sidebarGroupsSignature(sessions []session.Summary, projects []project.Project, globalSort string) uint64 {
	h := uint64(14695981039346656037)
	h = kit.FnvMixString(h, globalSort)
	h = kit.FnvMixUint64(h, uint64(len(projects)))
	for i := range projects {
		pr := &projects[i]
		h = kit.FnvMixString(h, pr.ID)
		h = kit.FnvMixString(h, pr.SortMode)
		h = kit.FnvMixUint64(h, uint64(len(pr.SessionOrder)))
		for _, id := range pr.SessionOrder {
			h = kit.FnvMixString(h, id)
		}
	}
	h = kit.FnvMixUint64(h, uint64(len(sessions)))
	for i := range sessions {
		item := sessions[i]
		for _, v := range []string{item.ID, item.Title, item.ProjectID, item.ForkedFrom, item.SpawnOriginID(), item.ParentSessionID, item.Owner} {
			h = kit.FnvMixString(h, v)
		}
		h = kit.FnvMixBool(kit.FnvMixBool(kit.FnvMixBool(h, item.Pinned), item.Archived), item.Unread)
		h = kit.FnvMixUint64(kit.FnvMixUint64(kit.FnvMixUint64(h, uint64(item.MessageCount)), uint64(item.CreatedAt)), uint64(item.UpdatedAt))
	}
	return h
}

func sessionTreeRootIDs(nodes []state.SessionTreeNode) []string {
	if len(nodes) == 0 {
		return nil
	}
	ids := make([]string, len(nodes))
	for i, n := range nodes {
		ids[i] = n.Summary.ID
	}
	return ids
}

// sidebarGroups 返回带签名缓存的侧栏分组与父子会话树；会话/项目/排序方式未变化时直接复用。
func (a *view) sidebarGroups() *state.SidebarGroupsCache {
	sessions := a.app.Sessions
	projs := a.app.Projects
	globalSort := a.app.Prefs.ResolvedProjectSortMode()
	sig := sidebarGroupsSignature(sessions, projs, globalSort)
	sig = kit.FnvMixString(sig, a.app.CurrentID)
	paneVis := a.app.Composer.Panes.VisibleSessionIDs()
	sig = kit.FnvMixUint64(sig, uint64(len(paneVis)))
	for _, id := range paneVis {
		sig = kit.FnvMixString(sig, "pane:"+id)
	}
	stageVis := a.app.VisibleStageSessionIDs()
	sig = kit.FnvMixUint64(sig, uint64(len(stageVis)))
	for _, id := range stageVis {
		sig = kit.FnvMixString(sig, "stage:"+id)
	}
	sig = kit.FnvMixUint64(sig, uint64(a.app.SavedDraftCount()))
	for _, item := range sessions {
		if a.sessionIsActivelyRunningOrWaiting(item.ID) {
			sig = kit.FnvMixString(sig, "run:"+item.ID)
		}
	}
	c := &a.app.SessionList.GroupsCache
	if c.Valid && c.Sig == sig && c.SessionCount == len(sessions) && c.ProjectCount == len(projs) {
		return c
	}

	validProjects := make(map[string]*project.Project, len(projs))
	for i := range projs {
		validProjects[projs[i].ID] = &projs[i]
	}
	byProject := make(map[string][]session.Summary, len(projs))
	var pinned, loose []session.Summary
	for _, item := range sessions {
		if item.Archived || !a.shouldShowSessionInSidebar(item) {
			continue
		}
		if item.Pinned {
			pinned = append(pinned, item)
			continue
		}
		if item.ProjectID != "" && validProjects[item.ProjectID] != nil {
			byProject[item.ProjectID] = append(byProject[item.ProjectID], item)
			continue
		}
		loose = append(loose, item)
	}
	sort.SliceStable(pinned, func(i, j int) bool { return pinned[i].UpdatedAt > pinned[j].UpdatedAt })
	projectTrees := make(map[string][]state.SessionTreeNode, len(byProject))
	projectRootIDs := make(map[string][]string, len(byProject))
	for pid := range byProject {
		list := byProject[pid]
		proj := validProjects[pid]
		mode := globalSort
		if proj != nil && proj.SortMode != "" {
			mode = proj.SortMode
		}
		sortProjectSessions(list, mode, proj)
		byProject[pid] = list
		tree := BuildSessionTree(list)
		projectTrees[pid] = tree
		projectRootIDs[pid] = sessionTreeRootIDs(tree)
	}
	sort.SliceStable(loose, func(i, j int) bool { return loose[i].UpdatedAt > loose[j].UpdatedAt })
	pinnedTree := BuildSessionTree(pinned)
	looseTree := BuildSessionTree(loose)
	var allProjectSessions []session.Summary
	for _, proj := range projs {
		allProjectSessions = append(allProjectSessions, byProject[proj.ID]...)
	}

	*c = state.SidebarGroupsCache{
		Valid: true, Sig: sig, SessionCount: len(sessions), ProjectCount: len(projs),
		Pinned: pinned, PinnedTree: pinnedTree, PinnedRootIDs: sessionTreeRootIDs(pinnedTree),
		ByProject: byProject, ProjectTrees: projectTrees, ProjectRootIDs: projectRootIDs,
		AllProjectSessions: allProjectSessions, Loose: loose, LooseTree: looseTree, LooseRootIDs: sessionTreeRootIDs(looseTree),
	}
	return c
}

// groupedSidebarSessions 把未归档会话分成「置顶」、各「项目」分组和未归属项目的「聊天」三段。
func (a *view) groupedSidebarSessions() (pinned []session.Summary, byProject map[string][]session.Summary, loose []session.Summary) {
	g := a.sidebarGroups()
	return g.Pinned, g.ByProject, g.Loose
}

func sortProjectSessions(list []session.Summary, mode string, proj *project.Project) {
	switch mode {
	case "created":
		sort.SliceStable(list, func(i, j int) bool { return list[i].CreatedAt > list[j].CreatedAt })
	case "manual":
		orderIdx := map[string]int{}
		if proj != nil {
			for idx, id := range proj.SessionOrder {
				orderIdx[id] = idx
			}
		}
		sort.SliceStable(list, func(i, j int) bool {
			oi, hasI := orderIdx[list[i].ID]
			oj, hasJ := orderIdx[list[j].ID]
			switch {
			case !hasI && !hasJ:
				return list[i].CreatedAt > list[j].CreatedAt
			case !hasI:
				return true
			case !hasJ:
				return false
			default:
				return oi < oj
			}
		})
	default:
		sort.SliceStable(list, func(i, j int) bool { return list[i].UpdatedAt > list[j].UpdatedAt })
	}
}

// BuildSessionTree 把同组内的分叉/派生会话（ForkedFrom / SpawnedFrom）折叠到同组根会话下，统一缩进一层。
// 若来源不在同组（被置顶、归档、移出项目或删除），子会话自动作为独立根会话显示。
func BuildSessionTree(list []session.Summary) []state.SessionTreeNode {
	if len(list) == 0 {
		return nil
	}
	byID := make(map[string]session.Summary, len(list))
	for _, item := range list {
		byID[item.ID] = item
	}
	var visited map[string]bool
	rootOf := func(item session.Summary) string {
		pid := item.ParentID()
		if pid == "" {
			return item.ID
		}
		if _, exists := byID[pid]; !exists {
			return item.ID
		}
		if visited == nil {
			visited = make(map[string]bool, 4)
		} else {
			clear(visited)
		}
		cur := item.ID
		visited[cur] = true
		for {
			node, ok := byID[cur]
			if !ok {
				return item.ID
			}
			parent := node.ParentID()
			if parent == "" {
				return cur
			}
			if _, exists := byID[parent]; !exists || visited[parent] {
				return cur
			}
			visited[parent] = true
			cur = parent
		}
	}

	var childrenByRoot map[string][]session.Summary
	roots := make([]session.Summary, 0, len(list))
	for _, item := range list {
		r := rootOf(item)
		if r == item.ID {
			roots = append(roots, item)
		} else {
			if childrenByRoot == nil {
				childrenByRoot = map[string][]session.Summary{}
			}
			childrenByRoot[r] = append(childrenByRoot[r], item)
		}
	}
	out := make([]state.SessionTreeNode, 0, len(roots))
	for _, r := range roots {
		children := childrenByRoot[r.ID]
		if len(children) > 1 {
			sort.SliceStable(children, func(i, j int) bool {
				if children[i].CreatedAt != children[j].CreatedAt {
					return children[i].CreatedAt < children[j].CreatedAt
				}
				return children[i].ID < children[j].ID
			})
		}
		out = append(out, state.SessionTreeNode{Summary: r, Children: children})
	}
	return out
}

// SessionRowDragSpec 描述侧栏会话行基于 MyGo 1.0 OnPointer 事件流的拖拽排序绑定参数。
type SessionRowDragSpec struct {
	ProjectID string
	SessionID string
	Title     string
	Index     int
	RootIDs   []string
	Shell     func() ui.Element
	OnReorder func(projectID string, rootIDs []string, from, to int)
}

// BindSessionRowDrag 在 MyGo 1.0 OnPointer 事件流上绑定会话行拖拽排序（挂载期登记活体元素，拖动中经 DragY 信号丝滑跟手不广播 Overlays），
// 返回 consumeSuppressed 供行 OnClick 判断是否应抑制紧随真实拖拽松手后的单击（0px 原地点击绝不误抑）。
func BindSessionRowDrag(a *state.App, el ui.Element, spec SessionRowDragSpec) (consumeSuppressed func() bool) {
	if a == nil || el == (ui.Element{}) {
		return func() bool { return false }
	}
	regKey := spec.ProjectID + ":" + spec.SessionID
	regEl := el
	if spec.Shell != nil {
		if sh := spec.Shell(); sh != (ui.Element{}) {
			regEl = sh
		}
	}
	if spec.SessionID != "" {
		if a.SessionList.SessEls == nil {
			a.SessionList.SessEls = map[string]ui.Element{}
		}
		a.SessionList.SessEls[regKey] = regEl
	}
	suppressClick := false
	clearDrag := func(notify bool) {
		if a.SessionList.SessDrag.Active && a.SessionList.SessDrag.SessionID == spec.SessionID {
			dragY := a.SessionList.SessDrag.DragY
			a.SessionList.SessDrag = state.SidebarSessionDragState{DragY: dragY}
			if notify {
				a.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
			}
		}
	}
	el.OnPointer(func(ev ui.PointerEvent) {
		sd := &a.SessionList.SessDrag
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button != 0 {
				return
			}
			suppressClick = false
			if spec.Shell != nil {
				if sh := spec.Shell(); sh != (ui.Element{}) && spec.SessionID != "" {
					if a.SessionList.SessEls == nil {
						a.SessionList.SessEls = map[string]ui.Element{}
					}
					a.SessionList.SessEls[regKey] = sh
					regEl = sh
				}
			}
			dragY := EnsureDragY(&sd.DragY, ev.Window.Y)
			*sd = state.SidebarSessionDragState{
				Active: true, Started: false, ProjectID: spec.ProjectID, SessionID: spec.SessionID, Title: spec.Title,
				From: spec.Index, To: spec.Index, StartX: ev.Window.X, StartY: ev.Window.Y,
				PointerX: ev.Window.X, PointerY: ev.Window.Y, RootIDs: spec.RootIDs, DragY: dragY,
			}
		case ui.PointerMove:
			if !sd.Active || sd.SessionID != spec.SessionID {
				return
			}
			sd.DeltaX, sd.DeltaY = ev.Window.X-sd.StartX, ev.Window.Y-sd.StartY
			sd.PointerX, sd.PointerY = ev.Window.X, ev.Window.Y
			dragY := EnsureDragY(&sd.DragY, ev.Window.Y)
			if !sd.Started && float32(math.Abs(float64(sd.DeltaY))) >= state.SidebarDragThreshold {
				sd.Started = true
				dragY.Set(ev.Window.Y)
				a.DismissSidebarHoverCard()
				a.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
			}
			if sd.Started {
				dragY.Set(ev.Window.Y)
				if nextTo := ComputeDropTargetFromEls(sd.RootIDs, a.SessionList.SessEls, a.SessionList.SessRects, sd.ProjectID+":", sd.From, sd.PointerY); nextTo != sd.To {
					sd.To = nextTo
					a.Signals.Notify(kit.DomainSidebar)
				}
			}
		case ui.PointerRelease:
			if !sd.Active || sd.SessionID != spec.SessionID {
				return
			}
			snap := *sd
			dragY := sd.DragY
			*sd = state.SidebarSessionDragState{DragY: dragY}
			if snap.Started {
				suppressClick = true
				if snap.From != snap.To && spec.OnReorder != nil {
					spec.OnReorder(snap.ProjectID, snap.RootIDs, snap.From, snap.To)
				}
				a.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
			}
		case ui.PointerCancel:
			suppressClick = false
			clearDrag(sd.Started)
		}
	})
	ui.OnCleanup(func() {
		if a.SessionList.SessEls != nil && a.SessionList.SessEls[regKey] == regEl {
			delete(a.SessionList.SessEls, regKey)
		}
		suppressClick = false
		clearDrag(false)
	})
	return func() bool {
		if !suppressClick {
			return false
		}
		suppressClick = false
		return true
	}
}

// groupActivityOf 计算折叠分组标题右侧的状态摘要，汇聚会话及其隐藏子会话树，次序：waiting > running(含 background) > failed > done > none。
func (a *view) groupActivityOf(sessions []session.Summary) (mark GroupActivityMark, activeCount int) {
	approvalCount, runningCount, hasFailed, hasDone := 0, 0, false, false
	for _, item := range sessions {
		st := a.sessionStatusRollup(item.ID)
		if st.WaitingCount > 0 {
			approvalCount++
		}
		if st.RunningCount > 0 {
			runningCount++
		}
		hasFailed, hasDone = hasFailed || st.HasFailed, hasDone || st.HasDone
	}
	switch {
	case approvalCount > 0:
		return GroupMarkApproval, approvalCount
	case runningCount > 0:
		return groupMarkRunning, runningCount
	case hasFailed:
		return groupMarkFailed, 0
	case hasDone:
		return groupMarkDone, 0
	default:
		return groupMarkNone, 0
	}
}
