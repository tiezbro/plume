// collab_ops.go 承载 M2 多会话协作运行时接线辅助：同脉临时区计算、人类触发/插话来源记账与树级清理辅助。
package sessionops

import (
	"cmp"
	"context"
	"errors"
	"path/filepath"
	"strings"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/session"
	wt "plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/core/workspace/scratch"
	"plume/internal/plugin/runtime/capext"
)

// SessionLinksFromSummaries 将存活会话摘要切片转换为 scratch.LineageDirs 所需的血缘连接列表。
func SessionLinksFromSummaries(sessions []session.Summary) []scratch.SessionLink {
	if len(sessions) == 0 {
		return nil
	}
	links := make([]scratch.SessionLink, 0, len(sessions))
	for _, s := range sessions {
		if strings.TrimSpace(s.ID) == "" {
			continue
		}
		links = append(links, scratch.SessionLink{
			ID:              s.ID,
			ParentSessionID: s.ParentSessionID,
			ParentID:        s.ParentID(),
			ForkedFrom:      s.ForkedFrom,
			SpawnedFrom:     s.SpawnOriginID(),
		})
	}
	return links
}

// ResolveLineageScratchDirs 结合当前存活会话集合与会话库计算 sessionID 同脉的全部临时区目录；
// 返回结果始终将 sessionID 自身临时区置于首位，保证写工具默认落点不变且断链后自动失效。
func ResolveLineageScratchDirs(mgr *scratch.Manager, store *session.Store, cached []session.Summary, sessionID string) []string {
	sid := strings.TrimSpace(sessionID)
	if mgr == nil || sid == "" {
		return nil
	}
	live := cached
	if store != nil {
		if listed, err := store.List(context.Background()); err == nil && len(listed) > 0 {
			live = listed
			found := false
			for _, s := range live {
				if s.ID == sid {
					found = true
					break
				}
			}
			if !found {
				for _, s := range cached {
					if s.ID == sid {
						live = append(live, s)
						break
					}
				}
			}
		}
	}
	dirs, err := scratch.LineageDirs(mgr, SessionLinksFromSummaries(live), sid)
	if err != nil {
		if own, ownErr := mgr.SessionDir(sid); ownErr == nil && own != "" {
			return []string{own}
		}
		return nil
	}
	return dirs
}

// PopulateLineageScratchDirs 将同脉临时区目录去重后写入 scope.ScratchDirs，并保持本会话临时区位于索引 0。
func PopulateLineageScratchDirs(mgr *scratch.Manager, store *session.Store, cached []session.Summary, scope *state.WorkspaceScope, sessionID string, extraDirs ...string) {
	if scope == nil {
		return
	}
	lineage := ResolveLineageScratchDirs(mgr, store, cached, sessionID)
	seen := make(map[string]bool, len(lineage)+len(scope.ScratchDirs)+len(extraDirs))
	merged := make([]string, 0, len(lineage)+len(scope.ScratchDirs)+len(extraDirs))
	appendUnique := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		clean := filepath.Clean(raw)
		if clean == "" || clean == "." || seen[clean] {
			return
		}
		seen[clean] = true
		merged = append(merged, clean)
	}
	for _, d := range lineage {
		appendUnique(d)
	}
	for _, d := range scope.ScratchDirs {
		appendUnique(d)
	}
	for _, d := range extraDirs {
		appendUnique(d)
	}
	scope.ScratchDirs = merged
}

// MarkHumanTurnStart 记录人类直接触发新一轮对话，解除会话停止态并清零连续自动唤醒计数。
func MarkHumanTurnStart(rt *state.Runtime, sessionID string) {
	if rt == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	if rt.Collab.Causes() != nil {
		rt.Collab.Causes().SetCause(sid, delivery.TurnCause{By: delivery.CauseHuman})
	}
	if rt.Collab.Hub() != nil {
		rt.Collab.Hub().SetStopped(sid, false)
		rt.Collab.Hub().RecordHumanTurn(sid)
	}
}

// MarkHumanSteer 在人类发出运行中插话或提升排队项为 Steer 时，将当前轮次升格为 CauseHuman 并复位自动唤醒计数。
func MarkHumanSteer(rt *state.Runtime, sessionID string) {
	if rt == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	if rt.Collab.Causes() != nil {
		rt.Collab.Causes().PromoteHuman(sid)
	}
	if rt.Collab.Hub() != nil {
		rt.Collab.Hub().SetStopped(sid, false)
		rt.Collab.Hub().RecordHumanTurn(sid)
	}
}

// EnsureTurnCauseForStart 在启动单轮前核对轮次触发源：若尚未预设非人类触发源，则按人类轮次记账。
func EnsureTurnCauseForStart(rt *state.Runtime, sessionID string) {
	if rt == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	if rt.Collab.Causes() != nil {
		if cur, ok := rt.Collab.Causes().Current(sid); ok && !cur.IsHuman() {
			return
		}
	}
	MarkHumanTurnStart(rt, sid)
}

// MarkBackgroundWakeCause 在后台任务或定时唤醒触发会话续跑时解析触发来源（沿用自有等待态或落为 CauseReport，绝不提权为 human）。
func MarkBackgroundWakeCause(rt *state.Runtime, sessionID string) {
	if rt == nil || rt.Collab == nil || rt.Collab.Causes() == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	rt.Collab.Causes().ConsumeForWake(sid, delivery.TurnCause{By: delivery.CauseReport})
}

// MarkTurnFinishedCause 在单轮结束时清退当前触发来源，保留等待自有后台子任务返回时的继承快照。
func MarkTurnFinishedCause(rt *state.Runtime, sessionID string) {
	if rt == nil || rt.Collab == nil || rt.Collab.Causes() == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	rt.Collab.Causes().FinishTurn(strings.TrimSpace(sessionID))
}

// IsHiddenSubsession 判断会话是否为不应在侧栏和主舞台单独打开的插件归属会话（真子会话或独立插件会话）。
func IsHiddenSubsession(s session.Summary) bool {
	return s.SessionKind() != session.SessionKindTop
}

// ResolveMainStageSessionID 将主舞台待打开的会话 ID 规整为顶层会话：隐藏子会话自动折回父会话，无有效父会话时返回 false 阻止劫持主舞台。
func ResolveMainStageSessionID(a *state.App, sessionID string) (string, bool) {
	if sessionID == "" || a == nil {
		return sessionID, true
	}
	s, ok := a.FindSession(sessionID)
	if !ok || !IsHiddenSubsession(s) {
		return sessionID, true
	}
	parent, ok := s.TopLevelAncestor(a.FindSession)
	if !ok {
		return "", false
	}
	return parent.ID, true
}

// ResolveDesktopNotifyTarget 解析系统桌面通知应归属的顶层会话：隐藏子会话折回未归档父会话，插件独立会话（Owner 非空）或无有效父会话时跳过。
func ResolveDesktopNotifyTarget(a *state.App, sessionID string) (session.Summary, bool) {
	if sessionID == "" || a == nil {
		return session.Summary{}, false
	}
	s, ok := a.FindSession(sessionID)
	if !ok {
		return session.Summary{ID: sessionID}, true
	}
	target := s
	if IsHiddenSubsession(s) {
		parent, found := s.TopLevelAncestor(a.FindSession)
		if !found {
			return session.Summary{}, false
		}
		target = parent
	}
	if target.Archived || strings.TrimSpace(target.Owner) != "" {
		return session.Summary{}, false
	}
	return target, true
}

// PrepareSessionSwitch 在切换主舞台会话前退出扩展页/插件独立页、收起临时弹层并清理跨会话确认框。
func PrepareSessionSwitch(a *state.App, sessionID string) {
	if a == nil {
		return
	}
	a.AgentRuntime.LeaveExtensions()
	a.LeavePluginRailPage()
	mainWin := a.MainWindow()
	mainWin.CloseTransientPopovers()
	// 切会话时关闭绑定原会话的撤回确认弹窗，避免确认后将旧会话草稿覆写到新会话。
	if mainWin.Confirms.Revert != nil && mainWin.Confirms.Revert.SessionID != sessionID {
		mainWin.Confirms.Revert = nil
		mainWin.SyncConfirmDialogSignals()
	}
	if rm := a.AgentRuntime.Workflow.RevertModal; rm != nil && rm.SessionID != sessionID && mainWin.OwnsSharedConfirm(rm.WindowID) {
		a.AgentRuntime.Workflow.RevertModal = nil
	}
	if uc := a.AgentRuntime.Workflow.UndoConfirm; uc != nil && uc.SessionID != sessionID && mainWin.OwnsSharedConfirm(uc.WindowID) {
		a.AgentRuntime.Workflow.UndoConfirm = nil
	}
	a.Signals.Notify(kit.DomainOverlays, kit.DomainLayout, kit.DomainChat, kit.DomainPlugins)
}

// PrepareTurnWorkspace 统一协调本轮或恢复阶段的工作目录准备与会话库落盘：
// 1) 上下文已取消时直接返回原取消错误；
// 2) 若先前建树已落盘但写库失败，重试时先重读协调器复用既有工作树，绝不重复建树；
// 3) 只要文件系统已新建、恢复或回落出有效目录（即便随后初始化脚本失败），均使用脱离取消的上下文完成写库收尾；
// 4) 无目录变化时返回 nil 摘要；准备错误与持久化错误经 errors.Join 独立保留，互不掩盖。
func PrepareTurnWorkspace(
	ctx context.Context,
	coord *wt.Coordinator,
	store *session.Store,
	req wt.TurnWorkspaceRequest,
) (wt.TurnWorkspaceResult, *session.Summary, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.Canceled) {
			return wt.TurnWorkspaceResult{CWD: req.FallbackCWD}, nil, context.Canceled
		}
		return wt.TurnWorkspaceResult{CWD: req.FallbackCWD}, nil, err
	}
	if coord == nil {
		return wt.TurnWorkspaceResult{CWD: req.FallbackCWD}, nil, nil
	}

	sid := strings.TrimSpace(req.SessionID)
	if req.IsNewSession && sid != "" && hasExistingActiveWorktree(coord, sid) {
		// 因为先前建树已在协调器落盘但会话库写入失败，重试时消费项目勾选并切换为既有会话路径以复用同一工作树。
		if pid := strings.TrimSpace(req.ProjectID); pid != "" {
			if req.WorktreeSelected != nil {
				coord.SetPickForProject(pid, false)
			} else {
				_ = coord.ConsumePickForProject(pid)
			}
		}
		req.IsNewSession = false
	}

	res, prepErr := coord.PrepareTurnWorkspace(ctx, req)
	if prepErr != nil && (errors.Is(prepErr, context.Canceled) || errors.Is(ctx.Err(), context.Canceled)) {
		prepErr = context.Canceled
	}
	if prepErr == nil && strings.TrimSpace(res.CWD) == "" {
		res.CWD = req.FallbackCWD
	}

	var summary *session.Summary
	var persistErr error
	newCWD := strings.TrimSpace(res.CWD)
	fsChanged := res.Created || res.Restored || res.FellBack
	if newCWD != "" && store != nil && sid != "" && (fsChanged || (res.HasRecord && prepErr == nil)) {
		persistCtx := context.WithoutCancel(ctx)
		needPersist := fsChanged
		if !needPersist {
			// 重试复用已有工作树时先重读会话库：仅当库中目录尚未追平工作树目录才补写。
			cur, getErr := store.Get(persistCtx, sid)
			if getErr != nil {
				persistErr = getErr
			} else if strings.TrimSpace(cur.CWD) != newCWD {
				needPersist = true
			}
		}
		if needPersist {
			targetProj := cmp.Or(strings.TrimSpace(req.ProjectID), strings.TrimSpace(res.Record.Project))
			updated, changed, pErr := PersistTurnWorkspaceCWD(persistCtx, store, sid, targetProj, newCWD)
			if pErr != nil {
				persistErr = pErr
			} else if changed {
				summary = &updated
			}
		}
	}

	if prepErr != nil && persistErr != nil {
		return res, summary, errors.Join(prepErr, persistErr)
	}
	if prepErr != nil {
		return res, summary, prepErr
	}
	if persistErr != nil {
		return res, summary, persistErr
	}
	return res, summary, nil
}

func hasExistingActiveWorktree(coord *wt.Coordinator, sessionID string) bool {
	if coord == nil || sessionID == "" {
		return false
	}
	if eng := coord.Engine(); eng != nil && eng.Store() != nil {
		if rec, ok, err := eng.Store().GetSession(sessionID); err == nil && ok && rec.HasActiveWorktree() {
			return true
		}
	}
	return coord.HasActiveWorktree(sessionID)
}

// PersistTurnWorkspaceCWD 在工作树产生有效目录变化时将最新 CWD 落盘到会话库：
// 明确区分无目录变化/无需写入（false, nil）、写入成功（true, nil，优先 MoveToProject 失败回退 SetCWD 保留库中真实项目）
// 与写入失败（false, err），严禁将持久化错误压缩为布尔值。
func PersistTurnWorkspaceCWD(
	ctx context.Context,
	store *session.Store,
	sessionID, projectID, newCWD string,
) (session.Summary, bool, error) {
	sid := strings.TrimSpace(sessionID)
	cwd := strings.TrimSpace(newCWD)
	pid := strings.TrimSpace(projectID)
	if store == nil || sid == "" || cwd == "" {
		return session.Summary{}, false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return session.Summary{}, false, err
	}
	if cur, err := store.Get(ctx, sid); err == nil {
		if strings.TrimSpace(cur.CWD) == cwd && (pid == "" || strings.TrimSpace(cur.ProjectID) == pid) {
			return session.Summary{}, false, nil
		}
	}
	if pid != "" {
		updated, moveErr := store.MoveToProject(ctx, sid, pid, cwd)
		if moveErr == nil {
			return updated, true, nil
		}
		// 项目迁移失败时回退仅更新目录，并保留数据库返回的真实项目归属。
		updated, setErr := store.SetCWD(ctx, sid, cwd)
		if setErr == nil {
			return updated, true, nil
		}
		return session.Summary{}, false, errors.Join(moveErr, setErr)
	}
	updated, err := store.SetCWD(ctx, sid, cwd)
	if err != nil {
		return session.Summary{}, false, err
	}
	return updated, true, nil
}

// AutoCleanArchivedWorktrees 基于会话库查询当前活跃会话集合后执行闲置干净工作树自动清理；
// 会话库缺失或查询失败时立即中止并返回错误，严禁用空活跃集误清仍在使用的工作树。
func AutoCleanArchivedWorktrees(ctx context.Context, coord *wt.Coordinator, store *session.Store) (wt.CleanResult, error) {
	if coord == nil {
		return wt.CleanResult{}, nil
	}
	if store == nil {
		return wt.CleanResult{}, errors.New("worktree auto-clean requires session store")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	_, activeIDs, err := capext.CollectWorktreeSessionSets(ctx, store)
	if err != nil {
		return wt.CleanResult{}, err
	}
	return coord.AutoClean(ctx, activeIDs, false)
}
