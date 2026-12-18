// panel_git.go 定义 Git 面板三视图状态结构，管理面板打开、仓库切换与状态刷新生命周期。
package git

import (
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	envview "plume/internal/app/state/environment"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/infra/locales"
)

// GitChangeDiffKey 构造暂存/未暂存作用域下的唯一 Diff 缓存键。
func GitChangeDiffKey(path string, staged bool) string {
	if staged {
		return "s:" + path
	}
	return "u:" + path
}

func (a *view) openGitPanel() {
	a.openGitPanelFor(a.app.CurrentSessionCWD())
}

func (a *view) openGitPanelFor(cwd string) {
	a.closePanelAddMenu()
	var ref statewf.PanelTabRef
	if a.host.EnsureGitTab != nil {
		var ok bool
		ref, ok = a.host.EnsureGitTab()
		if !ok || ref.ID <= 0 {
			return
		}
	} else if ids := a.host.sortedTabIDs(); len(ids) > 0 {
		existing := a.host.tabs[ids[0]]
		ref = statewf.PanelTabRef{ID: ids[0], Kind: string(state.PanelGit), Owner: existing.Owner}
	} else {
		ref = statewf.PanelTabRef{
			ID:    a.host.allocLocalTabID(),
			Kind:  string(state.PanelGit),
			Owner: statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: a.app.CurrentID},
		}
	}
	if st := a.host.tabState(ref.ID); st != nil {
		if norm := ref.Owner.Normalized(); norm != (statewf.PanelOwnerKey{}) {
			st.Owner = norm
		}
		st.Visible = true
		if cwd != "" && st.Cwd != cwd {
			a.switchGitPanelCWD(st, cwd)
		} else {
			if cwd != "" {
				st.Cwd = cwd
			}
			a.refreshGitPanel(st)
		}
		a.notifyPersistNeeded(ref.ID)
		a.app.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
		return
	}
	st := &TabState{
		Owner:   ref.Owner.Normalized(),
		Visible: true,
		Cwd:     cwd,
	}
	st.EnsureMaps()
	a.host.setTabState(ref.ID, st)
	a.refreshGitPanel(st)
	a.notifyPersistNeeded(ref.ID)
	a.app.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
}

func (a *view) switchGitPanelCWD(st *TabState, cwd string) {
	if st == nil {
		return
	}
	a.cancelGitRemoteSync(st)
	a.cancelSilentGitFetch(st)
	st.cancelLife(true)
	st.Busy = false
	st.CommitAction = ""
	st.CommitDialogOpen = false
	a.clearDiffDraftIfUnused(st)
	st.RiskyRepoKind = gitutil.RiskyRepoNone
	st.Cwd = cwd
	st.RepoMenuOpen = false
	st.OpenStaged = map[string]bool{}
	st.OpenUnstaged = map[string]bool{}
	st.CollapsedDirs = map[string]bool{}
	st.clearDiffCache()
	st.DiffCache = map[string]*DiffEntry{}
	st.changesCache = gitChangesCache{}
	st.HistoryLoaded = false
	st.Commits = nil
	st.CommitsRev++
	st.ExpandedCommit = ""
	st.CommitFiles = nil
	st.CommitOpenFiles = map[string]bool{}
	st.BranchesLoaded = false
	st.Branches = gitutil.BranchList{}
	st.CompareBase = ""
	st.CompareHead = ""
	st.CompareBaseMenuOpen = false
	st.CompareHeadMenuOpen = false
	st.CompareFiles = nil
	st.CompareOpenFiles = map[string]bool{}
	st.DiscardConfirm = nil
	st.DeleteBranchConfirm = ""
	a.refreshGitPanel(st)
	a.app.Signals.Notify(kit.DomainPanel)
}

func (a *view) refreshGitPanel(st *TabState) {
	if st == nil || st.disposed {
		return
	}
	st.EnsureMaps()
	cwd := strings.TrimSpace(st.Cwd)
	if cwd == "" {
		st.Loading = false
		st.BrokenRepo = false
		st.ErrText = ""
		st.Status = gitutil.Status{}
		st.StatusRev++
		st.Worktrees = nil
		st.SubRepos = nil
		a.app.Signals.Notify(kit.DomainPanel)
		return
	}
	st.ErrText = ""
	st.BrokenRepo = false
	st.Gen++
	gen := st.Gen
	update := a.app.RT.DispatchFn()
	if update == nil {
		st.Loading = false
		return
	}
	st.Loading = true
	// 因为面板探测与侧栏刷新共享 WorkspaceCache[cwd]，所以发起前预占同目录代际号，但不主动置位 GitStatusBusy。
	cacheGen := a.app.BeginGitStatusProbe(cwd, false)
	tabCtx := a.tabLifeCtx(st)
	prevSubRepos := append([]string(nil), st.SubRepos...)
	baseCWD := strings.TrimSpace(a.app.CurrentSessionCWD())
	go func() {
		res, err := gitutil.Inspect(tabCtx, cwd)
		var worktrees []gitutil.WorktreeRef
		var subRepos []string
		risky := gitutil.RiskyRepoNone
		if err == nil && res.IsRepo && res.Root != "" {
			risky = gitutil.DetectRiskyRepo(res.Root)
			worktrees, _ = gitutil.ListWorktrees(tabCtx, res.Root)
			subRepos = resolveSiblingSubRepos(prevSubRepos, baseCWD, cwd, res.Root)
		} else if err == nil && !res.IsRepo {
			subRepos = gitutil.DiscoverSubRepos(cwd)
		}
		update(func() {
			if st.disposed || st.Gen != gen {
				// 因为本次探测可能覆盖了更早的在途刷新代际，所以提前退出时须按代际释放 GitStatusBusy，防止忙碌态永久滞留。
				if a.app.AbandonGitStatusProbe(cwd, cacheGen) {
					a.app.Signals.Notify(kit.DomainComposer, kit.DomainOverlays)
				}
				return
			}
			st.Loading = false
			if err != nil {
				if a.app.AbandonGitStatusProbe(cwd, cacheGen) {
					a.app.Signals.Notify(kit.DomainComposer, kit.DomainOverlays)
				}
				st.ErrText = err.Error()
				st.BrokenRepo = !res.IsRepo
				st.RiskyRepoKind = gitutil.RiskyRepoNone
				if res.IsRepo {
					st.Status = res
					st.StatusRev++
				}
				a.app.Signals.Notify(kit.DomainPanel)
				a.notifyPopoutWindows()
				return
			}
			st.Status = res
			st.StatusRev++
			st.Worktrees = worktrees
			st.SubRepos = subRepos
			st.RiskyRepoKind = risky
			committed := a.app.CommitGitStatus(cwd, cacheGen, res)
			a.reconcileGitOpenDiffs(st)
			if st.View == ViewHistory {
				a.loadGitHistory(st, true)
			} else if st.View == ViewBranches {
				a.loadGitBranches(st, true)
			}
			if risky == gitutil.RiskyRepoNone && res.IsRepo && res.Root != "" && res.RemoteState != gitutil.RemoteNone && res.RemoteState != "" {
				a.triggerSilentGitFetch(st, res.Root)
			}
			if committed {
				a.app.Signals.Notify(kit.DomainPanel, kit.DomainComposer, kit.DomainOverlays)
			} else {
				a.app.Signals.Notify(kit.DomainPanel)
			}
			a.notifyPopoutWindows()
		})
	}()
}

func resolveSiblingSubRepos(prev []string, baseCWD, cwd, root string) []string {
	cleanRoot, cleanCWD := filepath.Clean(root), filepath.Clean(cwd)
	contains := func(list []string) bool {
		for _, p := range list {
			cp := filepath.Clean(p)
			if cp == cleanRoot || cp == cleanCWD {
				return true
			}
		}
		return false
	}
	if len(prev) > 1 && contains(prev) {
		return prev
	}
	if baseCWD != "" && filepath.Clean(baseCWD) != cleanRoot {
		if discovered := gitutil.DiscoverSubRepos(baseCWD); len(discovered) > 1 && contains(discovered) {
			return discovered
		}
	}
	return nil
}

func sameGitScope(panelCWD, panelRoot, cwd, root string) bool {
	if cwd != "" && panelCWD != "" && filepath.Clean(panelCWD) == filepath.Clean(cwd) {
		return true
	}
	return root != "" && panelRoot != "" && filepath.Clean(panelRoot) == filepath.Clean(root)
}

// reconcileGitOpenDiffs 清理已消失文件的展开态，并对仍展开的改动文件重新拉取最新 Diff。
func (a *view) reconcileGitOpenDiffs(st *TabState) {
	st.EnsureMaps()
	if !st.Status.IsRepo || len(st.Status.Changes) == 0 {
		st.OpenStaged = map[string]bool{}
		st.OpenUnstaged = map[string]bool{}
		return
	}
	stagedSet := map[string]gitutil.FileChange{}
	unstagedSet := map[string]gitutil.FileChange{}
	for _, ch := range st.Status.Changes {
		if ch.Staged {
			stagedSet[ch.Path] = ch
		}
		if ch.Unstaged {
			unstagedSet[ch.Path] = ch
		}
	}
	for path := range st.OpenStaged {
		if ch, ok := stagedSet[path]; ok {
			a.loadGitChangeDiff(st, ch, true)
		} else {
			delete(st.OpenStaged, path)
			delete(st.DiffCache, GitChangeDiffKey(path, true))
		}
	}
	for path := range st.OpenUnstaged {
		if ch, ok := unstagedSet[path]; ok {
			a.loadGitChangeDiff(st, ch, false)
		} else {
			delete(st.OpenUnstaged, path)
			delete(st.DiffCache, GitChangeDiffKey(path, false))
		}
	}
}

func splitGitChanges(changes []gitutil.FileChange) (staged, unstaged []gitutil.FileChange) {
	for _, ch := range changes {
		if ch.Staged {
			staged = append(staged, ch)
		}
		if ch.Unstaged {
			unstaged = append(unstaged, ch)
		}
	}
	return staged, unstaged
}

// openEnvCommitDialog 从环境卡片唤起提交弹窗：若右侧已展示同仓库 Git 面板则直接复用，否则启用 Host 私有 envCommit。
func (a *view) openEnvCommitDialog(cwd string) {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return
	}
	if panelSt := a.findVisibleGitPanelForCWD(cwd); panelSt != nil {
		if !panelSt.Status.IsRepo {
			if cached, ok := a.cachedGitStatusFor(cwd); ok && cached != nil && cached.IsRepo {
				panelSt.Status = *cached
				panelSt.StatusRev++
			}
		}
		staged, unstaged := splitGitChanges(panelSt.Status.Changes)
		a.openGitCommitDialog(panelSt, len(staged), len(unstaged))
		return
	}
	if a.host.envCommit == nil {
		a.host.envCommit = &TabState{}
	}
	st := a.host.envCommit
	if st.Cwd != cwd {
		st.cancelLife(true)
		st.Busy = false
		st.CommitAction = ""
		st.Cwd = cwd
		st.BranchesLoaded = false
		st.Branches = gitutil.BranchList{}
		st.CommitMsg = ""
		st.CommitTargetNew = false
		st.CommitNewBranch = ""
	}
	if cached, ok := a.cachedGitStatusFor(cwd); ok && cached != nil {
		st.Status = *cached
		st.StatusRev++
	}
	if list, ok := a.app.BranchesFor(cwd); ok {
		st.Branches = list
		st.BranchesLoaded = true
	}
	staged, unstaged := splitGitChanges(st.Status.Changes)
	a.openGitCommitDialog(st, len(staged), len(unstaged))
}

// buildEnvCommitDialogOverlay 在未打开右侧 Git 面板时，经主窗口全局浮层独立挂载提交与推送弹窗。
func (a *view) buildEnvCommitDialogOverlay() {
	ui.Show(func() bool {
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		_ = a.app.Signals.Watch(kit.DomainPanel)
		st := a.host.envCommit
		return st != nil && st.CommitDialogOpen
	}, func() {
		st := a.host.envCommit
		if st == nil {
			return
		}
		if cached, ok := a.cachedGitStatusFor(st.Cwd); ok && cached != nil && cached.IsRepo {
			st.Status = *cached
		}
		a.buildGitCommitDialog(-1, st)
	})
}

func (a *view) setEnvGitInlineSuccessFor(win *state.WindowScope, cwd, label string) {
	if win == nil {
		win = a.app.MainWindow()
	}
	if win.EnvCard.ActiveCWD == cwd {
		win.EnvCard.GitWork.InlineSuccess = label
		win.EnvCard.GitWork.SuccessUntil = time.Time{}
		win.NotifyEnvCardChanged()
		a.app.Signals.Notify(kit.DomainOverlays)
	}
}

func (a *view) runEnvGitQuickAction(cwd string, action envview.GitActionKind) {
	cwd = strings.TrimSpace(cwd)
	win := a.app.CurrentWindow()
	if cwd == "" || win.EnvCard.GitWork.Busy() {
		return
	}
	win.EnvCard.GitWork.InlineSuccess = ""
	win.EnvCard.GitWork.SuccessUntil = time.Time{}
	if action == envview.GitActionCommit || action == envview.GitActionCommitPush {
		a.runEnvGitCommitFlow(win, cwd, action == envview.GitActionCommitPush)
		return
	}
	progress, doneLabel, opLabel := locales.EnvGitPushing(), locales.EnvGitPushed(), locales.GitPush()
	op := gitutil.Push
	switch action {
	case envview.GitActionPull:
		progress = locales.EnvGitPulling()
		doneLabel = locales.EnvGitPulled()
		opLabel = locales.GitPull()
		op = gitutil.Pull
	case envview.GitActionPublish:
		progress, doneLabel, opLabel = locales.EnvGitPublishing(), locales.EnvGitPublished(), locales.GitPublishBranch()
	}
	update := a.app.RT.DispatchFn()
	if update == nil {
		return
	}
	win.EnvCard.GitWork.ProgressLabel = progress
	win.NotifyEnvCardChanged()
	a.app.Signals.Notify(kit.DomainOverlays)
	lifeCtx := a.appLifeCtx()
	go func() {
		st, err := gitutil.Inspect(lifeCtx, cwd)
		if err == nil && (!st.IsRepo || st.Root == "") {
			err = errors.New(locales.GitNoRepoTitle())
		}
		if err == nil {
			err = op(lifeCtx, st.Root)
		}
		update(func() {
			win.EnvCard.GitWork.ProgressLabel = ""
			if err != nil {
				a.app.PushToast(ui.Toast{Title: locales.GitMutationFailedToast(opLabel, err.Error()), Type: "error"})
				a.syncAfterEnvOrPanelGitMutation(cwd)
				win.NotifyEnvCardChanged()
				a.app.Signals.Notify(kit.DomainOverlays)
				return
			}
			a.syncAfterEnvOrPanelGitMutation(cwd)
			a.setEnvGitInlineSuccessFor(win, cwd, doneLabel)
		})
	}()
}
