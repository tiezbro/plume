// collab_ops.go 承载 M2 多会话协作运行时接线辅助：同脉临时区计算、人类触发/插话来源记账与树级清理辅助。
package sessionops

import (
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

// PrepareTurnWorkspace 通过宿主 *wt.Coordinator 协调本轮工作目录（新会话按勾选建树，已有会话缺失原处检出或回落），
// 严禁吞掉任何错误：上下文取消明确返回 context.Canceled，建树或初始化脚本失败原样返回非 nil 错误阻断发送。
func PrepareTurnWorkspace(
	ctx context.Context,
	coord *wt.Coordinator,
	req wt.TurnWorkspaceRequest,
) (wt.TurnWorkspaceResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.Canceled) {
			return wt.TurnWorkspaceResult{CWD: req.FallbackCWD}, context.Canceled
		}
		return wt.TurnWorkspaceResult{CWD: req.FallbackCWD}, err
	}
	if coord == nil {
		return wt.TurnWorkspaceResult{CWD: req.FallbackCWD}, nil
	}
	res, err := coord.PrepareTurnWorkspace(ctx, req)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return res, context.Canceled
		}
		return res, err
	}
	if strings.TrimSpace(res.CWD) == "" {
		res.CWD = req.FallbackCWD
	}
	return res, nil
}

// PersistTurnWorkspaceCWD 在工作树新建、恢复或回落产生新目录时将最新 CWD 落盘到会话库。
func PersistTurnWorkspaceCWD(ctx context.Context, store *session.Store, sessionID, projectID, newCWD string) (session.Summary, bool) {
	sid := strings.TrimSpace(sessionID)
	cwd := strings.TrimSpace(newCWD)
	if store == nil || sid == "" || cwd == "" {
		return session.Summary{}, false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if pid := strings.TrimSpace(projectID); pid != "" {
		if updated, err := store.MoveToProject(ctx, sid, pid, cwd); err == nil {
			return updated, true
		}
	}
	if updated, err := store.SetCWD(ctx, sid, cwd); err == nil {
		return updated, true
	}
	return session.Summary{}, false
}
