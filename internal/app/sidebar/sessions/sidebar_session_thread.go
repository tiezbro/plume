// sidebar_session_thread.go 实现侧栏后续会话的折叠状态持久化、行首折叠按钮、折起条数胶囊与 L 形连接线。
package sessions

import (
	"context"
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

func (a *view) isParentSessionCollapsed(parentID string) bool {
	return slices.Contains(a.prefs.CollapsedThreads, parentID)
}

func (a *view) toggleParentSessionCollapsed(parentID string) {
	if parentID == "" {
		return
	}
	idx := slices.Index(a.prefs.CollapsedThreads, parentID)
	if idx >= 0 {
		a.prefs.CollapsedThreads = append(a.prefs.CollapsedThreads[:idx], a.prefs.CollapsedThreads[idx+1:]...)
	} else {
		a.prefs.CollapsedThreads = append(a.prefs.CollapsedThreads, parentID)
	}
	a.savePreferences()
	a.signals.Notify(kit.DomainSidebar)
}

func (a *view) removeCollapsedThread(ids ...string) {
	if len(ids) == 0 || len(a.prefs.CollapsedThreads) == 0 {
		return
	}
	changed := false
	kept := a.prefs.CollapsedThreads[:0]
	for _, existing := range a.prefs.CollapsedThreads {
		if slices.Contains(ids, existing) {
			changed = true
			continue
		}
		kept = append(kept, existing)
	}
	if !changed {
		return
	}
	a.prefs.CollapsedThreads = kept
	a.savePreferences()
	a.signals.Notify(kit.DomainSidebar)
}

func (a *view) expandParentForSession(sessionID string) {
	if sessionID == "" || len(a.prefs.CollapsedThreads) == 0 {
		return
	}
	cur := sessionID
	visited := map[string]bool{cur: true}
	var toExpand []string
	for {
		sum, ok := a.findSession(cur)
		if !ok {
			break
		}
		pid := sum.ParentID()
		if pid == "" || visited[pid] {
			break
		}
		if slices.Contains(a.prefs.CollapsedThreads, pid) {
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
	controlCursor := theme.ControlCursor()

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
		btn = ui.ButtonBase().Key(key).Style(
			s.Width(20), s.Height(20),
			s.Justify(s.Center), s.Align(s.Center), s.Cursor(controlCursor),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(
					s.Radius(cur.RSM), s.Background(s.Transparent), s.TextColor(cur.InkMuted),
					s.Hover(s.Background(cur.CardHover), s.TextColor(cur.Ink)),
					s.Pressed(s.Background(cur.Elevated), s.TextColor(cur.Ink)),
					theme.HoverAttr(cur.Animating),
				)
			}),
		).Label(ariaLabel).Tooltip(tip)
		if onRightClick != nil {
			btn.OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind == ui.PointerPress && ev.Button == 1 {
					onRightClick(btn)
				}
			})
		}
		btn.Children(func() {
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
		})
		sid := sessionID
		btn.OnClick(func() {
			a.toggleParentSessionCollapsed(sid)
		})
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
	for _, sum := range *a.sessions {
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
		a.saveSessionDraft(id, state.SessionDraft{})
	}
	a.removeDeletedSessions(ids, removed)
}

func (a *view) removeDeletedSessions(ids []string, removed map[string]bool) {
	a.host.clearMutationGens(ids)
	a.dismissSidebarHoverCard()
	a.removeCollapsedThread(ids...)
	a.pruneDeletedHistory(removed)
	filtered := (*a.sessions)[:0]
	for _, sum := range *a.sessions {
		if !removed[sum.ID] {
			filtered = append(filtered, sum)
		}
	}
	*a.sessions = filtered
}

// applyArchivedLocalForIDs 对归档树中的每个会话结清协作投递/未读来信并广播归档事件，绝不取消活跃轮次。
func (a *view) applyArchivedLocalForIDs(ids []string, wasArchived bool) map[string]bool {
	notified := make(map[string]bool, len(ids))
	for _, cid := range ids {
		if cid == "" || notified[cid] {
			continue
		}
		notified[cid] = true
		if !wasArchived && a.rt != nil {
			a.rt.OnSessionArchived(cid)
		}
		a.notifySessionArchivedOrDeleted(cid, false, wasArchived)
	}
	return notified
}

// persistArchiveWithChildrenAsync 异步持久化归档状态，并补齐仅存在于数据库中的直接子会话来信结清与归档事件。
func (a *view) persistArchiveWithChildrenAsync(id string, archived, wasArchived bool, notified map[string]bool, gen uint64) {
	rt, store := a.rt, a.rt.Data.Store
	run := func(async bool) {
		var extraChildren []string
		if archived && !wasArchived {
			if listed, lErr := store.ListWithChildren(context.Background(), id); lErr == nil {
				for _, item := range listed {
					if !notified[item.ID] {
						rt.OnSessionArchived(item.ID)
						extraChildren = append(extraChildren, item.ID)
					}
				}
			}
		}
		updated, err := store.SetArchived(context.Background(), id, archived)
		apply := func() {
			if a.host.archivedGen[id] != gen {
				return
			}
			if err != nil {
				*a.errorText = err.Error()
				if a.host.ReloadSessions != nil {
					a.host.ReloadSessions()
				}
				return
			}
			a.patchSessionSummary(updated.ID, func(cur *session.Summary) { cur.Archived = updated.Archived })
			for _, cid := range extraChildren {
				a.notifySessionArchivedOrDeleted(cid, false, false)
			}
		}
		if async {
			rt.Dispatch(apply)
			return
		}
		apply()
	}
	if !rt.HasDispatch() {
		run(false)
		return
	}
	a.submitSessionDBWrite(func() { run(true) })
}

// deleteSessionTreeAsync 异步查询全部直接子会话、先结清协作运行态再调用 Store.DeleteTree 并清理全部临时目录。
func (a *view) deleteSessionTreeAsync(id string, initialIDs []string) {
	rt, store := a.rt, a.rt.Data.Store
	run := func(async bool) {
		cleaned := make(map[string]bool, len(initialIDs))
		for _, sessionID := range initialIDs {
			cleaned[sessionID] = true
		}
		settled := map[string]bool{}
		if listed, lErr := store.ListWithChildren(context.Background(), id); lErr == nil {
			for _, item := range listed {
				if !cleaned[item.ID] {
					rt.OnSessionDeleted(item.ID)
					settled[item.ID] = true
				}
			}
		}
		deletedIDs, err := store.DeleteTree(context.Background(), id)
		apply := func() {
			if err != nil {
				*a.errorText = err.Error()
				if a.host.ReloadSessions != nil {
					a.host.ReloadSessions()
				}
				return
			}
			var extra []string
			for _, cid := range deletedIDs {
				if !cleaned[cid] {
					extra = append(extra, cid)
				}
			}
			if len(extra) > 0 {
				a.cleanupDeletedSessions(extra, settled)
			}
			if a.host.ForgetSessionScratchAsync != nil {
				a.host.ForgetSessionScratchAsync(append(initialIDs, extra...)...)
			}
			if a.host.GarbageCollectMediaAsync != nil {
				a.host.GarbageCollectMediaAsync()
			}
		}
		if async {
			rt.Dispatch(apply)
			return
		}
		apply()
	}
	if !rt.HasDispatch() {
		run(false)
		return
	}
	rt.Spawn(func() { run(true) })
}
