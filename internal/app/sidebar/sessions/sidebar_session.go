// sidebar_session.go 定义侧栏会话活动态、菜单/弹窗/拖拽状态与分组折叠控制。
package sessions

import (
	"fmt"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/theme"
)

// 会话列表分组、活动记号、操作动作与浮层（会话菜单、重命名、删除确认），
// 对齐旧 Plume 的 grouping.ts、activity.ts、SessionMenu.tsx、Dialog.tsx、Confirm.tsx。

type GroupActivityMark string

const (
	GroupMarkNone     GroupActivityMark = ""
	GroupMarkApproval GroupActivityMark = "approval"
	GroupMarkRunning  GroupActivityMark = "running"
	GroupMarkFailed   GroupActivityMark = "failed"
	GroupMarkDone     GroupActivityMark = "done"

	groupMarkNone    = GroupMarkNone
	groupMarkRunning = GroupMarkRunning
	groupMarkFailed  = GroupMarkFailed
	groupMarkDone    = GroupMarkDone
)

// SessionRollupStatus 汇总单个顶层会话及其隐藏子会话树的聚合状态，
// 优先级严格遵循：waiting（待审批） > running（真实模型/子会话推演中） > failed > done。
// 遗留的后台托管进程仅统计在 BackgroundCount，绝不触发 RunningCount 或侧栏呼吸灯。
type SessionRollupStatus struct {
	Mark            GroupActivityMark
	WaitingCount    int
	RunningCount    int
	ActiveRunCount  int
	BackgroundCount int
	HasFailed       bool
	HasDone         bool
}

const (
	SessionMenuWidth                 = overlay.PopoverWidthCompact // MENU_WIDTH.compact
	sessionMenuInset                 = overlay.PopoverMenuInset    // --plume-menu-inset
	sessionMenuRowHeight             = overlay.PopoverMenuRowH     // --plume-menu-row
	SessionRenameDialogW     float32 = 420                         // RENAME_DIALOG_WIDTH
	SessionDeleteDialogW     float32 = 400                         // CONFIRM_WIDTH
	SessionTimeRefreshStep           = 30 * time.Second            // TimeAgo TICK_MS
	sessionSubmenuLeaveDelay         = 160 * time.Millisecond      // 对齐旧 Plume SessionMenu.tsx：离开后留 160ms 宽限，斜移进子菜单不误关
)

func NewSessionListState() state.SessionListState {
	return state.SessionListState{
		Activity:       map[string]state.SessionActivity{},
		ShownByProject: map[string]int{},
		ProjRects:      map[string]ui.Rect{},
		SessRects:      map[string]ui.Rect{},
		ProjEls:        map[string]ui.Element{},
		SessEls:        map[string]ui.Element{},
	}
}

func (a *view) setSessionActivity(id string, mark state.SessionActivity) {
	if id == "" {
		return
	}
	if a.app.SessionList.Activity == nil {
		a.app.SessionList.Activity = map[string]state.SessionActivity{}
	}
	if mark == state.ActivityNone {
		delete(a.app.SessionList.Activity, id)
	} else {
		a.app.SessionList.Activity[id] = mark
	}
	a.app.Signals.Notify(kit.DomainSidebar)
}

// markSessionViewed 在用户主动打开某个会话时清除未查看记号与手动未读标记（对齐旧 Plume sessions.ts:select）。
func (a *view) markSessionViewed(id string) {
	if id == "" {
		return
	}
	a.setSessionActivity(id, state.ActivityNone)
	if s, ok := a.app.FindSession(id); ok && s.Unread {
		a.setSessionUnread(id, false)
	}
}

func (a *view) isSectionCollapsed(key string) bool {
	return slices.Contains(a.app.Prefs.CollapsedSections, key)
}

func (a *view) toggleSectionCollapsed(key string) {
	idx := slices.Index(a.app.Prefs.CollapsedSections, key)
	if idx >= 0 {
		a.app.Prefs.CollapsedSections = append(a.app.Prefs.CollapsedSections[:idx], a.app.Prefs.CollapsedSections[idx+1:]...)
	} else {
		a.app.Prefs.CollapsedSections = append(a.app.Prefs.CollapsedSections, key)
	}
	a.app.SavePreferences()
	a.app.Signals.Notify(kit.DomainSidebar)
}

// IsHiddenSubsession 判断会话是否为应从主侧栏隐藏的插件归属会话（真子会话或独立插件会话），
// 同时保留顶层会话（含顶层 SpawnedFrom / ForkedFrom）在侧栏正常展示。
func IsHiddenSubsession(s session.Summary) bool {
	return s.SessionKind() != session.SessionKindTop
}

func (a *view) hasPendingApproval(id string) bool {
	if id == "" {
		return false
	}
	if a.host.HasPendingApprovalForSession != nil {
		return a.host.HasPendingApprovalForSession(id)
	}
	for _, pa := range a.app.AgentRuntime.Approvals {
		if pa != nil && pa.Req.SessionID == id {
			return true
		}
	}
	return false
}

func (a *view) hasRunningBackground(id string) bool {
	if id == "" || a.app.RT == nil || a.app.RT.Ext == nil || a.app.RT.Ext.BgJobs == nil {
		return false
	}
	// 仅计入未结束的一次性后台任务，排除常驻监视器 RunningMonitorsCount，避免常驻监控误亮运行灯。
	return a.app.RT.Ext.BgJobs.PendingCount(id) > 0
}

// hasRunningSessionOrSubsessions 校验目标会话或其名下任意隐藏子会话（含活跃子 Agent / 侧边聊天）是否正在运行。
func (a *view) hasRunningSessionOrSubsessions(id string) bool {
	if id == "" {
		return false
	}
	if a.app.IsRunning(id) {
		return true
	}
	if a.app.RT != nil && a.app.RT.Collab != nil && a.app.RT.Collab.ChildTasks() != nil {
		if pending, _ := a.app.RT.Collab.ChildTasks().PendingSummary(id); pending > 0 {
			return true
		}
	}
	for _, s := range a.app.Sessions {
		if s.ID == "" || s.ID == id || !IsHiddenSubsession(s) {
			continue
		}
		if s.ParentSessionID == id || a.rootTopLevelParent(s) == id {
			if a.app.IsRunning(s.ID) {
				return true
			}
		}
	}
	return false
}

func (a *view) isSessionRunningOrBackground(id string) bool {
	if id == "" {
		return false
	}
	return a.app.IsRunning(id) || a.hasRunningBackground(id)
}

func (a *view) sessionIsActivelyRunningOrWaiting(id string) bool {
	if id == "" {
		return false
	}
	return a.isSessionRunningOrBackground(id) || a.hasPendingApproval(id)
}

// rootTopLevelParent 沿 ParentID 向上解析隐藏子会话归属的最近顶层祖先会话 ID（带环保护）。
func (a *view) rootTopLevelParent(s session.Summary) string {
	ancestor, _ := s.TopLevelAncestor(func(id string) (session.Summary, bool) {
		parent, found := a.app.FindSession(id)
		if !found {
			return session.Summary{ID: id}, true
		}
		return parent, true
	})
	return ancestor.ID
}

// sessionStatusRollup 汇总目标会话及其全部未归档隐藏子会话的状态并按 waiting > running(真实推演) > failed > done 定级。
// 后台托管进程数（BgJobs.PendingCount）仅记入 BackgroundCount，不触发 RunningCount 蓝紫呼吸灯，避免回合完成后卡在 Loading 态。
func (a *view) sessionStatusRollup(id string) SessionRollupStatus {
	var st SessionRollupStatus
	if id == "" {
		return st
	}
	accumulate := func(sid string) {
		if a.hasPendingApproval(sid) {
			st.WaitingCount++
		}
		activeRun := a.app.IsRunning(sid)
		bgWaiting := a.hasRunningBackground(sid)
		if activeRun {
			st.ActiveRunCount++
			st.RunningCount++
		}
		if bgWaiting {
			st.BackgroundCount++
		}
		switch a.app.SessionActivity(sid) {
		case state.ActivityFailed:
			st.HasFailed = true
		case state.ActivityDone:
			st.HasDone = true
		}
	}
	accumulate(id)
	for _, s := range a.app.Sessions {
		if s.Archived || s.ID == id || !IsHiddenSubsession(s) {
			continue
		}
		if a.rootTopLevelParent(s) == id {
			accumulate(s.ID)
		}
	}
	switch {
	case st.WaitingCount > 0:
		st.Mark = GroupMarkApproval
	case st.RunningCount > 0:
		st.Mark = GroupMarkRunning
	case st.HasFailed:
		st.Mark = GroupMarkFailed
	case st.HasDone:
		st.Mark = GroupMarkDone
	default:
		st.Mark = GroupMarkNone
	}
	return st
}

func (a *view) projectNameForSession(s session.Summary) string {
	if s.ProjectID != "" {
		if pr, _ := a.app.FindProject(s.ProjectID); pr != nil && strings.TrimSpace(pr.Name) != "" {
			return pr.Name
		}
	}
	if s.CWD != "" {
		if pr, _ := a.app.FindProjectByPath(s.CWD); pr != nil && strings.TrimSpace(pr.Name) != "" {
			return pr.Name
		}
	}
	return ""
}

// SidebarSessionReq 构造侧栏行角标与上下文菜单共用的插件请求快照。
func SidebarSessionReq(a *state.App, s session.Summary, inTitleBar bool) stateplugins.SidebarSessionReq {
	return buildSidebarSessionReq(a != nil && a.IsRunning(s.ID), s, inTitleBar)
}

func (a *view) sidebarSessionReq(s session.Summary, inTitleBar bool) stateplugins.SidebarSessionReq {
	return buildSidebarSessionReq(a != nil && a.app.IsRunning(s.ID), s, inTitleBar)
}

func buildSidebarSessionReq(running bool, s session.Summary, inTitleBar bool) stateplugins.SidebarSessionReq {
	parentID := s.ParentID()
	return stateplugins.SidebarSessionReq{
		SessionID:  s.ID,
		ParentID:   parentID,
		ProjectID:  s.ProjectID,
		Title:      s.Title,
		Archived:   s.Archived,
		Pinned:     s.Pinned,
		Running:    running,
		IsChild:    parentID != "" || s.SessionKind() != session.SessionKindTop,
		InTitleBar: inTitleBar,
	}
}

const (
	sessionLifecycleDeleted  = "session.deleted"
	sessionLifecycleArchived = "session.archived"
)

func (a *view) publishSessionLifecycleEvent(kind, id string, deleted, archived bool) {
	if a.host.PublishSessionLifecycle == nil || id == "" {
		return
	}
	var parentID, projectID string
	if s, ok := a.app.FindSession(id); ok {
		parentID = s.ParentID()
		projectID = s.ProjectID
	}
	a.host.PublishSessionLifecycle(kind, id, parentID, projectID, a.app.SessionCWD(id), deleted, archived)
}

func (a *view) notifySessionArchivedOrDeleted(id string, deleted, wasArchived bool) {
	a.setSessionActivity(id, state.ActivityNone)
	if menu := a.app.SessionList.Menu; menu != nil && menu.SessionID == id {
		a.app.CloseSessionMenu()
	}
	clearRevert := func(w *state.WindowScope) {
		if w != nil && w.Confirms.Revert != nil && w.Confirms.Revert.SessionID == id {
			w.Confirms.Revert = nil
			w.SyncConfirmDialogSignals()
		}
	}
	clearRevert(a.app.MainWindow())
	clearRevert(a.app.Window(state.SessionWindowID(id)))
	if a.host.OnSessionArchivedOrDeleted != nil {
		a.host.OnSessionArchivedOrDeleted(id, deleted, wasArchived)
		return
	}
	if deleted {
		a.app.HandleSplitSessionRemoval(id, false)
		a.publishSessionLifecycleEvent(sessionLifecycleDeleted, id, true, false)
	} else if !wasArchived {
		a.app.HandleSplitSessionRemoval(id, true)
		a.publishSessionLifecycleEvent(sessionLifecycleArchived, id, false, true)
	}
}

func (a *view) notifySessionUnarchivedIfUnwired(id string) {
	// 无论 OnSessionArchivedOrDeleted 是否绑定，取消归档都必须通知插件订阅者（例如 Worktree 自动原处检出恢复目录）。
	a.publishSessionLifecycleEvent(sessionLifecycleArchived, id, false, false)
}

func (a *view) clearActivePaneIfMatch(id string) {
	if ap := a.app.Composer.Panes.Active(); ap != nil && ap.SessionID == id {
		ap.SessionID = ""
		ap.BumpSessionEpoch()
	}
}

// BuildSidebarBadges 在侧栏会话行右侧渲染插件贡献的紧凑语义角标；无角标时零额外节点。
func BuildSidebarBadges(rowKey string, badges []stateplugins.SidebarBadge) {
	r := theme.Reader()
	for idx, b := range badges {
		if b.Label == "" && b.Icon == nil {
			continue
		}
		key := b.Key
		if key == "" {
			key = fmt.Sprintf("b%d", idx)
		}
		badgeColor, muted := b.Color, b.Muted
		fg := theme.ColorOf(r, func(cur theme.Palette) s.Color {
			if badgeColor != (s.Color{}) {
				return badgeColor
			}
			if muted {
				return cur.InkFaint
			}
			return cur.InkMuted
		})
		bg := theme.ColorOf(r, func(cur theme.Palette) s.Color {
			if !muted && badgeColor != (s.Color{}) {
				return badgeColor.Alpha(0.14)
			}
			return cur.Ink.Alpha(0.08)
		})
		pill := ui.Row().Key(rowKey+"-badge-"+key).Style(
			s.Height(16), s.MinWidth(16), s.Padding(0, 5), s.Radius(4), s.NoShrink(true),
			s.Align(s.Center), s.Justify(s.Center), s.Gap(3), s.Background(bg),
		)
		if b.Tooltip != "" {
			pill.Tooltip(b.Tooltip)
		}
		pill.Children(func() {
			if b.Icon != nil {
				ui.Icon(b.Icon).Style(s.Width(10), s.Height(10), s.TextColor(fg), s.NoShrink(true))
			}
			if b.Label != "" {
				ui.Text(b.Label).Style(
					s.FontSize(10.5), s.FontWeight(theme.WeightMedium),
					s.LineHeight(1), s.FontFeatures("tnum"),
					s.TextColor(fg), s.SingleLine(true),
				)
			}
		})
	}
}

func (a *view) isSessionVisibleInStage(id string) bool {
	if id == "" {
		return false
	}
	if id == a.app.CurrentID || slices.Contains(a.app.Composer.Panes.VisibleSessionIDs(), id) {
		return true
	}
	return slices.Contains(a.app.VisibleStageSessionIDs(), id)
}

// shouldShowSessionInSidebar 过滤掉隐藏子会话与 0 消息无标题空壳会话（保留顶层 SpawnedFrom 会话及有事/有草稿会话）。
func (a *view) shouldShowSessionInSidebar(s session.Summary) bool {
	if a.app.SessionList.PendingDeletes[s.ID] || IsHiddenSubsession(s) {
		return false
	}
	if s.MessageCount > 0 || s.TitleEdited || strings.TrimSpace(s.Title) != "" || s.Pinned || a.isSessionVisibleInStage(s.ID) {
		return true
	}
	if st := a.sessionStatusRollup(s.ID); st.WaitingCount > 0 || st.RunningCount > 0 {
		return true
	}
	if a.app.HasSessionDraft(s.ID) {
		return true
	}
	return false
}
