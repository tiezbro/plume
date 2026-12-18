// sidebar_session_thread.go 实现侧栏后续会话的折叠状态持久化、行首折叠按钮、折起条数胶囊与 L 形连接线。
package sessions

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

func (a *view) isParentSessionCollapsed(parentID string) bool {
	return slices.Contains(a.app.Prefs.CollapsedThreads, parentID)
}

func (a *view) toggleParentSessionCollapsed(parentID string) {
	if parentID == "" {
		return
	}
	idx := slices.Index(a.app.Prefs.CollapsedThreads, parentID)
	if idx >= 0 {
		a.app.Prefs.CollapsedThreads = append(a.app.Prefs.CollapsedThreads[:idx], a.app.Prefs.CollapsedThreads[idx+1:]...)
	} else {
		a.app.Prefs.CollapsedThreads = append(a.app.Prefs.CollapsedThreads, parentID)
	}
	a.app.SavePreferences()
	a.app.Signals.Notify(kit.DomainSidebar)
}

func (a *view) removeCollapsedThread(ids ...string) {
	if len(ids) == 0 || len(a.app.Prefs.CollapsedThreads) == 0 {
		return
	}
	changed := false
	kept := a.app.Prefs.CollapsedThreads[:0]
	for _, existing := range a.app.Prefs.CollapsedThreads {
		if slices.Contains(ids, existing) {
			changed = true
			continue
		}
		kept = append(kept, existing)
	}
	if !changed {
		return
	}
	a.app.Prefs.CollapsedThreads = kept
	a.app.SavePreferences()
	a.app.Signals.Notify(kit.DomainSidebar)
}

func (a *view) expandParentForSession(sessionID string) {
	if sessionID == "" || len(a.app.Prefs.CollapsedThreads) == 0 {
		return
	}
	cur := sessionID
	visited := map[string]bool{cur: true}
	var toExpand []string
	for {
		sum, ok := a.app.FindSession(cur)
		if !ok {
			break
		}
		pid := sum.ParentID()
		if pid == "" || visited[pid] {
			break
		}
		if slices.Contains(a.app.Prefs.CollapsedThreads, pid) {
			toExpand = append(toExpand, pid)
		}
		visited[pid] = true
		cur = pid
	}
	a.removeCollapsedThread(toExpand...)
}

// DrawThreadBranchConnector 在嵌套后续会话行的状态槽前绘制 L 形连接线（左外边距 5px、宽 14px，左下圆角）。
func DrawThreadBranchConnector(col s.Color) {
	ui.Box().Style(s.Margin(0, 0, 0, 5), s.Width(14), s.Height(32), s.NoShrink(true)).Draw(func(painter *ui.Painter, r ui.Rect) {
		x0 := r.X + 6.5
		y0 := r.Y + 5
		yMid := r.Y + r.H/2 - 0.5
		x1 := r.X + r.W
		const cornerRadius float32 = 4
		var path ui.Path
		path.MoveTo(x0, y0)
		path.LineTo(x0, yMid-cornerRadius)
		path.QuadTo(x0, yMid, x0+cornerRadius, yMid)
		path.LineTo(x1, yMid)
		painter.StrokePath(&path, 1, col)
	})
}

// buildThreadFoldedBadge 画后续会话折起时的状态摘要徽章（waiting > running > failed > done）或条数胶囊。
func (a *view) buildThreadFoldedBadge(children []session.Summary, reduced bool) {
	if len(children) == 0 {
		return
	}
	r := theme.Reader()
	mark, activeCount := a.groupActivityOf(children)
	if a.buildGroupActivityMark(r, mark, activeCount, 16, true, reduced) {
		return
	}
	ui.Box().Style(
		s.Height(16), s.MinWidth(18), s.Padding(0, 6), s.Radius(8), s.NoShrink(true),
		s.Justify(s.Center), s.Align(s.Center),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink.Alpha(0.10) })),
	).Children(func() {
		ui.Text(fmt.Sprintf("%d", len(children))).Style(
			s.FontSize(12), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })), s.SingleLine(true),
		)
	})
}

// buildThreadFoldButton 画有后续会话的父行行首 20×20（size=xs）折叠箭头按钮，悬停或聚焦时盖在状态槽原位。
func (a *view) buildThreadFoldButton(key, sessionID, title string, collapsed, reduced bool, onRightClick func(ui.Element)) ui.Element {
	r := theme.Reader()
	tip := func() string {
		if collapsed {
			return locales.SidebarExpandFollowUps()
		}
		return locales.SidebarCollapseFollowUps()
	}
	ariaLabel := func() string {
		if collapsed {
			return locales.SidebarExpandFollowUpsOne(title)
		}
		return locales.SidebarCollapseFollowUpsOne(title)
	}
	var btn ui.Element
	wrap := theme.ApplyMotion(
		ui.Box().Key(key+"-wrap").Style(
			s.Position(s.Absolute), s.Left(7), s.Top(6), s.Width(20), s.Height(20),
			s.Justify(s.Center), s.Align(s.Center),
		),
		anim.HoverRevealTransition(),
	)
	wrap.Children(func() {
		sid := sessionID
		btn = primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:     key,
			Label:   ariaLabel,
			Tooltip: tip,
			Tone:    primitive.ToneSubtle,
			Radius:  primitive.RadiusSM,
			Width:   20,
			Height:  20,
			Justify: s.Center,
			Align:   s.Center,
			OnClick: func() {
				a.toggleParentSessionCollapsed(sid)
			},
			Children: func(_ primitive.InteractiveState) {
				rot := float32(0)
				if !collapsed {
					rot = 90
				}
				icAttrs := []s.Attr{
					s.Width(12), s.Height(12), s.NoShrink(true),
					s.Pose(s.Transform{Rotate: rot}),
				}
				if !reduced && !r.Peek().Reduced {
					icAttrs = append(icAttrs, theme.MotionAttr(motion.Spec{
						Transition: ui.Transition{
							Animation: ui.Animation{Duration: motion.DurationSmall, Ease: motion.EaseOutStrong},
							Pose:      true,
						},
					}))
				}
				ui.Icon(icons.ChevronBold).Key(key + "-icon").Style(icAttrs...)
			},
		})
		if onRightClick != nil {
			btn.OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind == ui.PointerPress && ev.Button == 1 {
					onRightClick(btn)
				}
			})
		}
	})
	return btn
}

// collectDirectTreeIDs 返回 rootID 及其全部内存已知的直接真子会话 ID（根会话位于首位）。
func (a *view) collectDirectTreeIDs(rootID string) []string {
	if rootID == "" {
		return nil
	}
	ids := []string{rootID}
	seen := map[string]bool{rootID: true}
	for _, sum := range a.app.Sessions {
		if sum.ID == "" || seen[sum.ID] {
			continue
		}
		if sum.ParentSessionID == rootID || (sum.IsSubsession() && sum.ParentID() == rootID) {
			seen[sum.ID] = true
			ids = append(ids, sum.ID)
		}
	}
	return ids
}

func (a *view) cleanupDeletedSessions(ids []string, settled map[string]bool) {
	if a.host.CleanupDeletedSessions != nil {
		a.host.CleanupDeletedSessions(ids, settled)
		return
	}
	removed := make(map[string]bool, len(ids))
	for _, id := range ids {
		removed[id] = true
		a.notifySessionArchivedOrDeleted(id, true, false)
		a.app.SaveSessionDraft(id, state.SessionDraft{})
	}
	a.removeDeletedSessions(ids, removed)
}

func (a *view) removeDeletedSessions(ids []string, removed map[string]bool) {
	a.host.clearMutationGens(ids)
	a.app.DismissSidebarHoverCard()
	a.removeCollapsedThread(ids...)
	a.app.RemoveHistorySessions(removed)
	a.app.RemoveSessionSummaries(removed)
}

// applyArchivedLocalForIDs 对归档树中的每个会话结清协作投递/未读来信并广播归档事件，绝不取消活跃轮次。
func (a *view) applyArchivedLocalForIDs(ids []string, wasArchived bool) {
	notified := make(map[string]bool, len(ids))
	for _, cid := range ids {
		if cid == "" || notified[cid] {
			continue
		}
		notified[cid] = true
		if !wasArchived && a.app.RT != nil {
			a.app.RT.OnSessionArchived(cid)
		}
		a.notifySessionArchivedOrDeleted(cid, false, wasArchived)
	}
}

// deleteSession 只接收本次明确勾选的目录。子项、默认删除或执行期间出现的新目录均无递归删除授权。
func (a *view) deleteSession(id, approvedDir string) {
	ids := a.collectDirectTreeIDs(id)
	if len(ids) == 0 || a.app.SessionList.PendingDeletes[id] {
		return
	}
	dirs := make(map[string]string)
	for _, sid := range ids {
		if sum, ok := a.app.FindSession(sid); ok && sum.ProjectID == "" && a.app.IsChatWorkspacePath(sum.CWD) {
			dirs[sid] = sum.CWD
		}
	}
	if approvedDir != "" && dirs[id] != approvedDir {
		if sum, ok := a.app.FindSession(id); ok {
			a.openSessionDeleteConfirm(sum)
		}
		return
	}
	spec := deleteWorkspaceSpec{dirs: dirs, approvedDir: approvedDir, root: a.app.Prefs.ChatWorkspaceRoot, dataDir: a.app.DataDir}
	if a.app.RT == nil || a.app.RT.Data == nil || a.app.RT.Data.Store == nil {
		a.cleanupDeletedSessions(ids, nil)
		if a.host.ForgetSessionScratchAsync != nil {
			a.host.ForgetSessionScratchAsync(ids...)
		}
		var kept []string
		for _, row := range a.app.Sessions {
			kept = append(kept, row.CWD)
		}
		if err := spec.cleanup(ids, kept); err != nil {
			a.reportSessionWriteErr(err.Error(), false, kit.DomainOverlays)
		}
		return
	}
	a.deleteSessionTreeAsync(id, ids, spec)
}

type deleteWorkspaceSpec struct {
	dirs          map[string]string
	approvedDir   string
	root, dataDir string
}

func (spec deleteWorkspaceSpec) cleanup(deleted, kept []string) error {
	var failures []error
	for _, sid := range deleted {
		dir := spec.dirs[sid]
		if dir == "" || slices.ContainsFunc(kept, func(cwd string) bool { return workspace.WithinOrIs(dir, cwd) }) {
			continue
		}
		if err := workspace.RemoveUnusedChatWorkspace(spec.root, spec.dataDir, dir, dir == spec.approvedDir); err != nil && !errors.Is(err, os.ErrNotExist) {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// deleteSessionTreeAsync 受理后仅隐藏行、停轮并阻止新投递。删库提交后才释放视图、草稿、工作树及协作资源。
func (a *view) deleteSessionTreeAsync(id string, ids []string, spec deleteWorkspaceSpec) {
	rt, store := a.app.RT, a.app.RT.Data.Store
	var cleanupErr error
	if a.app.SessionList.PendingDeletes == nil {
		a.app.SessionList.PendingDeletes = make(map[string]bool)
	}
	for _, sid := range ids {
		a.app.SessionList.PendingDeletes[sid] = true
	}
	clearPending := func() {
		for _, sid := range ids {
			delete(a.app.SessionList.PendingDeletes, sid)
		}
		a.app.SessionList.GroupsCache.Valid = false
	}
	finish := func(deleted []string, deleteErr error) {
		clearPending()
		if deleteErr != nil {
			a.reportSessionWriteErr(deleteErr.Error(), true, kit.DomainSidebar, kit.DomainOverlays)
			return
		}
		a.finishDeletedTree(ids, deleted)
		if cleanupErr != nil {
			a.reportSessionWriteErr(cleanupErr.Error(), false, kit.DomainOverlays)
		}
	}
	accepted := state.SubmitSessionWrite(rt, func() ([]string, error) {
		ctx := context.Background()
		deleted, deleteErr := store.DeleteTree(ctx, id)
		if deleteErr == nil && len(deleted) > 0 && len(spec.dirs) > 0 {
			cleanupErr = store.WithSessionCWDs(ctx, func(kept []string) error { return spec.cleanup(deleted, kept) })
		}
		return deleted, deleteErr
	}, finish)
	if !accepted {
		clearPending()
		a.reportSessionWriteErr(context.Canceled.Error(), false, kit.DomainOverlays)
		return
	}
	if !a.app.SessionList.PendingDeletes[id] {
		return
	}
	for _, sid := range ids {
		if v := a.app.Views[sid]; v != nil && v.Cancel != nil {
			v.Cancel()
		}
	}
	a.app.SessionList.GroupsCache.Valid = false
	a.app.Signals.Notify(kit.DomainSidebar, kit.DomainComposer)
}

func (a *view) finishDeletedTree(ids, deleted []string) {
	var known, extra []string
	settled := map[string]bool{}
	for _, sid := range deleted {
		if slices.Contains(ids, sid) {
			known = append(known, sid)
			continue
		}
		a.app.RT.OnSessionDeleted(sid)
		settled[sid] = true
		extra = append(extra, sid)
	}
	if len(known) > 0 {
		a.cleanupDeletedSessions(known, nil)
	}
	if len(extra) > 0 {
		a.cleanupDeletedSessions(extra, settled)
	}
	if len(deleted) > 0 {
		if a.host.ForgetSessionScratchAsync != nil {
			a.host.ForgetSessionScratchAsync(deleted...)
		}
		if a.host.GarbageCollectMediaAsync != nil {
			a.host.GarbageCollectMediaAsync()
		}
	}
	if a.host.ReloadSessions != nil {
		a.host.ReloadSessions()
	}
	a.app.Signals.Notify(kit.DomainSidebar, kit.DomainComposer)
}
