// events.go 实现会话生命周期事件订阅、首条发送前建树与 SetupBar 联动、缺目录恢复检出及 Diff 评论发给 Agent。
package worktree

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/workspace/gitutil"
	wt "plume/internal/core/workspace/gitutil/worktree"
	corescripts "plume/internal/core/workspace/project/scripts"
	"plume/internal/infra/locales"
)

// OnSessionEvent 订阅会话归档/取消归档、删除与轮次结束事件，自动收回/检出/连删工作树。
func (p *Plugin) OnSessionEvent(ev stateplugins.SessionEvent) {
	if !p.enabled.Load() || p.engine == nil || strings.TrimSpace(ev.SessionID) == "" {
		return
	}
	p.SyncProjectSnapshotsOnUI()
	sid := strings.TrimSpace(ev.SessionID)
	switch ev.Kind {
	case stateplugins.EventSessionArchived:
		_, activeSnap := p.snapshotSessionsOnUI()
		if ev.Archived {
			delete(activeSnap, sid)
			go p.handleArchiveDetach(sid, activeSnap)
		} else {
			activeSnap[sid] = true
			go p.handleUnarchiveRestore(sid, activeSnap)
		}
	case stateplugins.EventSessionDeleted:
		_, activeSnap := p.snapshotSessionsOnUI()
		delete(activeSnap, sid)
		go p.handleSessionDelete(sid, activeSnap)
	case stateplugins.EventTurnFinished, stateplugins.EventSessionOpened:
		if _, exists := p.snapshotOf(sid); !exists {
			if rec, ok, err := p.engine.Store().GetSession(sid); err == nil && ok {
				p.setRecordSnapshot(sid, rec, nil)
			}
		}
		p.refreshProbeAsync(sid)
	}
}

func (p *Plugin) handleArchiveDetach(sessionID string, activeSnap map[string]bool) {
	ctx, cancel := context.WithTimeout(p.lifeContext(), 20*time.Second)
	defer cancel()
	res, err := p.engine.DetachOnArchive(ctx, sessionID)
	if err != nil {
		return
	}
	if res.BranchDeleted {
		p.removeSnapshot(sessionID)
	} else if res.Detached {
		p.setRecordSnapshot(sessionID, res.Record, &wt.ProbeStatus{Exists: false})
	}
	if _, active, ok := p.collectSessionIDs(ctx, nil, activeSnap); ok {
		_, _ = p.engine.AutoClean(ctx, active, false)
		p.reloadConfigAndRecords()
		p.refreshManagedListWithSnapshot(active)
	} else {
		p.reloadConfigAndRecords()
	}
	p.requestRepaint()
}

func (p *Plugin) handleUnarchiveRestore(sessionID string, activeSnap map[string]bool) {
	if _, err := p.RestoreSessionWorktreeIfNeeded(p.lifeContext(), sessionID); err != nil {
		return
	}
	p.refreshManagedListWithSnapshot(activeSnap)
	p.requestRepaint()
}

func (p *Plugin) handleSessionDelete(sessionID string, activeSnap map[string]bool) {
	ctx, cancel := context.WithTimeout(p.lifeContext(), 20*time.Second)
	defer cancel()
	_ = p.engine.RemoveOnDelete(ctx, sessionID)
	p.removeSnapshot(sessionID)
	p.refreshManagedListWithSnapshot(activeSnap)
	p.requestRepaint()
}

// PrepareSessionWorktreeBeforeSend 在新对话首条消息发送前按项目开关与 Git 状态创建隔离 Worktree，
// 持久化更新会话 CWD，由脚本执行器决定启动即返或等待成功退出。
func (p *Plugin) PrepareSessionWorktreeBeforeSend(ctx context.Context, sessionID, projectID, cwd string) (string, error) {
	if !p.enabled.Load() || p.engine == nil || p.app == nil {
		return "", nil
	}
	sid := strings.TrimSpace(sessionID)
	pid := strings.TrimSpace(projectID)
	srcCWD := strings.TrimSpace(cwd)
	if sid == "" || pid == "" || srcCWD == "" {
		return "", nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(p.lifeContext(), cancel)
	defer stop()
	var (
		wtEnabled  bool
		projRoot   string
		activeSnap map[string]bool
		runInitFn  func(context.Context, corescripts.WorktreeInitRequest) (corescripts.WorktreeInitOutcome, error)
	)
	if ok := p.readOnUI(ctx, func() {
		wtEnabled = p.consumeWorktreePick(pid)
		projRoot = p.projectPathOnUI(pid)
		_, activeSnap = p.snapshotSessionsOnUI()
		runInitFn = p.shellHost.RunWorktreeInit
	}); ok {
		p.recordProjectPrefSnapshot(pid, false, projRoot, runInitFn)
		if wtEnabled {
			p.requestRepaint()
		}
	} else {
		snapEnabled, hasSnap, snapRoot, snapRunInit := p.lookupProjectPrefSnapshot(pid)
		if !hasSnap {
			err := fmt.Errorf("worktree: timed out reading UI project setting for %s", pid)
			p.setRecordSnapshot(sid, wt.SessionRecord{Project: pid, CWD: srcCWD, Error: err.Error()}, nil)
			p.pushToast(locales.WtCreateFailedBanner()+": "+err.Error(), "error")
			p.requestRepaint()
			return "", err
		}
		picked := p.consumeWorktreePick(pid)
		wtEnabled = picked || snapEnabled
		projRoot = snapRoot
		runInitFn = snapRunInit
		p.recordProjectPrefSnapshot(pid, false, projRoot, runInitFn)
		if wtEnabled {
			p.requestRepaint()
		}
	}
	if !wtEnabled {
		return "", nil
	}
	// 非 Git 仓库不建树也不报错，静默保持原目录。
	if _, _, err := wt.ComputeRepoAndSubDir(ctx, srcCWD); err != nil {
		return "", nil
	}

	rec, err := p.engine.Create(ctx, wt.CreateOptions{
		SessionID: sid,
		ProjectID: pid,
		SourceCWD: srcCWD,
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			// 用户主动点击停止中断建树拉取时，不留失败告警记录，也不污染会话顶栏。
			_ = p.engine.Store().DeleteSession(sid) // 清理建树阶段因取消落盘的失败记录
			p.removeSnapshot(sid)
			p.requestRepaint()
			return "", context.Canceled
		}
		p.setRecordSnapshot(sid, rec, nil)
		p.requestRepaint()
		return "", err
	}

	st := wt.ProbeSession(ctx, rec)
	p.setRecordSnapshot(sid, rec, &st)
	p.syncSessionCWD(sid, pid, rec.CWD)
	p.refreshManagedListWithSnapshot(activeSnap)
	return rec.CWD, runWorktreeInit(ctx, sid, pid, rec, projRoot, runInitFn)
}

// RestoreSessionWorktreeIfNeeded 在已有会话下一轮发送前或取消归档时检查缺失的工作树目录并原处检出，失败安全回落项目目录。
func (p *Plugin) RestoreSessionWorktreeIfNeeded(ctx context.Context, sessionID string) (string, error) {
	if !p.enabled.Load() || p.engine == nil || p.app == nil {
		return "", nil
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return "", nil
	}
	rec, ok, err := p.engine.Store().GetSession(sid)
	if err != nil || !ok || !rec.HasActiveWorktree() {
		return "", err
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(p.lifeContext(), cancel)
	defer stop()
	var (
		fallbackRoot string
		runInitFn    func(context.Context, corescripts.WorktreeInitRequest) (corescripts.WorktreeInitOutcome, error)
	)
	if !p.readOnUI(ctx, func() {
		fallbackRoot = p.projectPathOnUI(rec.Project)
		runInitFn = p.shellHost.RunWorktreeInit
	}) {
		return "", fmt.Errorf("worktree: timed out reading UI state to restore session %s", sid)
	}
	fallbackCWD := fallbackRoot
	if fallbackCWD != "" && rec.SubDir != "" {
		fallbackCWD = wt.MapSubDir(fallbackCWD, rec.SubDir)
	}
	res, err := p.engine.EnsureCheckedOut(ctx, sid, fallbackCWD)
	if err != nil {
		return "", err
	}
	if !res.Found {
		return "", nil
	}
	if res.Restored || res.FellBack {
		st := wt.ProbeSession(ctx, res.Record)
		p.setRecordSnapshot(sid, res.Record, &st)
		if res.CWD != "" {
			p.syncSessionCWD(sid, res.Record.Project, res.CWD)
		}
		if res.Restored {
			return res.CWD, runWorktreeInit(ctx, sid, res.Record.Project, res.Record, fallbackRoot, runInitFn)
		}
		return res.CWD, nil
	}
	return res.CWD, nil
}

func (p *Plugin) syncSessionCWD(sessionID, projectID, newCWD string) {
	if p.app == nil || strings.TrimSpace(newCWD) == "" {
		return
	}
	if p.app.RT != nil && p.app.RT.Data != nil && p.app.RT.Data.Store != nil && strings.TrimSpace(projectID) != "" {
		if updated, err := p.app.RT.Data.Store.MoveToProject(p.lifeContext(), sessionID, projectID, newCWD); err == nil {
			p.runUI(func() {
				if p.shellHost.ReplaceSessionSummary != nil {
					p.shellHost.ReplaceSessionSummary(updated)
				}
				if p.app.CurrentID == sessionID && p.shellHost.OnWorkspaceChanged != nil {
					p.shellHost.OnWorkspaceChanged()
				}
			})
			return
		}
	}
	p.runUI(func() {
		for i := range p.app.Sessions {
			if p.app.Sessions[i].ID == sessionID {
				p.app.Sessions[i].CWD = newCWD
				break
			}
		}
		if p.app.CurrentID == sessionID && p.shellHost.OnWorkspaceChanged != nil {
			p.shellHost.OnWorkspaceChanged()
		}
	})
}

func runWorktreeInit(
	ctx context.Context,
	sessionID, projectID string,
	rec wt.SessionRecord,
	projRoot string,
	runInitFn func(context.Context, corescripts.WorktreeInitRequest) (corescripts.WorktreeInitOutcome, error),
) error {
	if runInitFn == nil || strings.TrimSpace(rec.CWD) == "" {
		return nil
	}
	if strings.TrimSpace(projRoot) == "" {
		projRoot = rec.RepoRoot
	}
	req := corescripts.WorktreeInitRequest{
		SessionID:    sessionID,
		ProjectID:    projectID,
		ProjectRoot:  projRoot,
		WorktreePath: rec.CWD,
	}
	_, err := runInitFn(ctx, req)
	return err
}

func (p *Plugin) projectPathOnUI(projectID string) string {
	if p.app == nil || strings.TrimSpace(projectID) == "" {
		return ""
	}
	for _, pr := range p.app.Projects {
		if pr.ID == projectID {
			return pr.Path
		}
	}
	return ""
}

// SendDiffCommentsToAgent 将 Git 面板聚合的 Diff 评论发送给目标会话的 Agent：
// 1) 弹出窗触发时先切回主窗口；
// 2) 目标会话输入框已有草稿时经 Host.ApplyComposerDraft 追加到目标窗格/独立窗/离线草稿；
// 3) 目标会话空框且支持直接提交时直发，否则走 ApplyComposerDraft 落草稿。
// 该能力属于 Git 面板核心交互，不因 Worktree 插件停用而被阻断。
func (p *Plugin) SendDiffCommentsToAgent(sessionID, prompt string, fromPopout bool) {
	if p.app == nil {
		return
	}
	text := strings.TrimSpace(prompt)
	if text == "" {
		return
	}
	p.runUI(func() {
		sid := strings.TrimSpace(sessionID)
		if sid == "" {
			sid = strings.TrimSpace(p.app.CurrentID)
		}
		if fromPopout && p.app.Host.FocusMainWindow != nil {
			p.app.Host.FocusMainWindow()
		}
		if p.hasExistingDraftOnUI(sid) {
			p.applyDraftOnUI(sid, text)
			p.app.PushToast(ui.Toast{Title: locales.GitP8CommentsAppendedToast(countPromptComments(text)), Type: "info"})
			return
		}
		if sid != "" && sid != p.app.CurrentID && p.shellHost.OpenSession != nil {
			p.shellHost.OpenSession(sid)
		}
		if p.hasExistingDraftOnUI(sid) {
			p.applyDraftOnUI(sid, text)
			p.app.PushToast(ui.Toast{Title: locales.GitP8CommentsAppendedToast(countPromptComments(text)), Type: "info"})
			return
		}
		if p.shellHost.SubmitComposer != nil && (sid == "" || sid == p.app.CurrentID) {
			p.shellHost.SubmitComposer(text, false, func(s string) {
				p.app.Composer.Input = s
				p.app.Composer.PendingDraft = s
				p.app.Composer.PendingDraftSet = true
			})
			p.app.PushToast(ui.Toast{Title: locales.GitP8CommentsSentToast(countPromptComments(text)), Type: "success"})
			return
		}
		p.applyDraftOnUI(sid, text)
		p.app.PushToast(ui.Toast{Title: locales.GitP8CommentsAppendedToast(countPromptComments(text)), Type: "info"})
	})
}

func countPromptComments(prompt string) int {
	n := 0
	for _, line := range strings.Split(prompt, "\n") {
		if strings.HasPrefix(line, "(") && strings.Contains(line, ") `") {
			n++
		}
	}
	if n == 0 {
		return 1
	}
	return n
}

// IsGitDir 判断目录是否位于 Git 仓库中（供外部集成复用）。
func IsGitDir(ctx context.Context, cwd string) bool {
	if strings.TrimSpace(cwd) == "" {
		return false
	}
	st, err := gitutil.Inspect(ctx, cwd)
	return err == nil && st.IsRepo
}
