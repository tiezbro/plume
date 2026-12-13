// panel_git.go 定义 Git 面板三视图状态结构，管理面板打开、仓库切换与状态刷新生命周期。
package git

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	envview "plume/internal/app/state/environment"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/infra/locales"
	uiaction "plume/internal/ui/atoms/action"
)

// GitChangeDiffKey 构造暂存/未暂存作用域下的唯一 Diff 缓存键。
func GitChangeDiffKey(path string, staged bool) string {
	if staged {
		return "s:" + path
	}
	return "u:" + path
}

func (a *view) openGitPanel() {
	a.openGitPanelFor(a.currentSessionCWD())
}

func (a *view) openGitPanelFor(cwd string) {
	a.closePanelAddMenu()
	a.panels.PanelOpen = true
	if existing := a.findPanelTabByKind(state.PanelGit); existing != nil {
		a.dropActiveStartTab()
		a.panels.ActivePanelTabID = existing.Id
		if existing.Git == nil {
			existing.Git = &state.GitPanelState{}
		}
		if cwd != "" && existing.Git.Cwd != cwd {
			a.switchGitPanelCWD(existing.Git, cwd)
		} else {
			if cwd != "" {
				existing.Git.Cwd = cwd
			}
			a.refreshGitPanel(existing.Git)
		}
		if a.host.WindowSyncer != nil {
			a.host.WindowSyncer.SyncCurrentSessionPanelPersistence()
		}
		a.signals.Notify(kit.DomainPanel, kit.DomainLayout)
		return
	}
	a.panels.NextPanelTabID++
	st := &state.GitPanelState{Cwd: cwd}
	tab := &state.PanelTab{Id: a.panels.NextPanelTabID, Kind: state.PanelGit, Git: st}
	a.insertPanelTab(tab)
	a.refreshGitPanel(st)
	if a.host.WindowSyncer != nil {
		a.host.WindowSyncer.SyncCurrentSessionPanelPersistence()
	}
	a.signals.Notify(kit.DomainPanel, kit.DomainLayout)
}

func (a *view) switchGitPanelCWD(st *state.GitPanelState, cwd string) {
	if st == nil {
		return
	}
	a.cancelGitRemoteSync(st)
	a.cancelSilentGitFetch(st)
	a.clearDiffDraftForState(st)
	st.RiskyRepoKind = gitutil.RiskyRepoNone
	st.Cwd = cwd
	st.RepoMenuOpen = false
	st.OpenStaged = map[string]bool{}
	st.OpenUnstaged = map[string]bool{}
	st.CollapsedDirs = map[string]bool{}
	st.DiffCache = map[string]*state.GitDiffEntry{}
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
	a.signals.Notify(kit.DomainPanel)
}

func (a *view) refreshGitPanel(st *state.GitPanelState) {
	if st == nil {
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
		a.signals.Notify(kit.DomainPanel)
		return
	}
	st.Loading = true
	st.ErrText = ""
	st.BrokenRepo = false
	st.Gen++
	gen := st.Gen
	prevSubRepos := append([]string(nil), st.SubRepos...)
	baseCWD := strings.TrimSpace(a.currentSessionCWD())
	update := a.rt.Dispatch
	go func() {
		res, err := gitutil.Inspect(context.Background(), cwd)
		var worktrees []gitutil.WorktreeRef
		var subRepos []string
		risky := gitutil.RiskyRepoNone
		if err == nil && res.IsRepo && res.Root != "" {
			risky = gitutil.DetectRiskyRepo(res.Root)
			worktrees, _ = gitutil.ListWorktrees(context.Background(), res.Root)
			subRepos = resolveSiblingSubRepos(prevSubRepos, baseCWD, cwd, res.Root)
		} else if err == nil && !res.IsRepo {
			subRepos = gitutil.DiscoverSubRepos(cwd)
		}
		update(func() {
			if st.Gen != gen {
				return
			}
			st.Loading = false
			if err != nil {
				st.ErrText = err.Error()
				st.BrokenRepo = !res.IsRepo
				st.RiskyRepoKind = gitutil.RiskyRepoNone
				if res.IsRepo {
					st.Status = res
					st.StatusRev++
				}
				a.signals.Notify(kit.DomainPanel)
				if a.host.WindowSyncer != nil {
					a.host.WindowSyncer.NotifyPopoutWindows()
				}
				return
			}
			st.Status = res
			st.StatusRev++
			st.Worktrees = worktrees
			st.SubRepos = subRepos
			st.RiskyRepoKind = risky
			if a.workspace.GitStatusPath == cwd {
				cp := res
				a.workspace.GitStatus = &cp
			}
			a.reconcileGitOpenDiffs(st)
			if st.View == state.GitViewHistory {
				a.loadGitHistory(st, true)
			} else if st.View == state.GitViewBranches {
				a.loadGitBranches(st, true)
			}
			if risky == gitutil.RiskyRepoNone && res.IsRepo && res.Root != "" && res.RemoteState != gitutil.RemoteNone && res.RemoteState != "" {
				a.triggerSilentGitFetch(st, res.Root)
			}
			a.signals.Notify(kit.DomainPanel)
			if a.host.WindowSyncer != nil {
				a.host.WindowSyncer.NotifyPopoutWindows()
			}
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
func (a *view) reconcileGitOpenDiffs(st *state.GitPanelState) {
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

// PanelTabHasGitDialog 报告单个右侧面板标签页的 Git 状态是否正展示任意模态弹窗。
func PanelTabHasGitDialog(tab *state.PanelTab) bool {
	if tab == nil || tab.Git == nil {
		return false
	}
	st := tab.Git
	return st.CommitDialogOpen || st.DiscardConfirm != nil || st.DeleteBranchConfirm != ""
}

// hasMainGitDialog 仅检查主窗口面板及环境卡片独立提交弹窗，避免独立面板窗中的 Git 弹窗误锁主窗口。
func (a *view) hasMainGitDialog() bool {
	if a.workspace.EnvCommitState != nil && a.workspace.EnvCommitState.CommitDialogOpen {
		return true
	}
	for _, tab := range a.panels.PanelTabs {
		if PanelTabHasGitDialog(tab) {
			return true
		}
	}
	return false
}

// gitSmallPillButton 保留给审批条等已有调用方复用的紧凑卡片按钮。
func (a *view) gitSmallPillButton(key, label string, disabled bool, onClick func()) {
	uiaction.Button(uiaction.ButtonSpec{
		Key:      key,
		Label:    func() string { return label },
		Tone:     uiaction.ToneCard,
		Size:     uiaction.SizeXS,
		Disabled: func() bool { return disabled },
		OnClick:  onClick,
	})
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

// openEnvCommitDialog 从环境卡片唤起提交弹窗：若右侧已展示同仓库 Git 面板则直接复用，否则启用独立 EnvCommitState。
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
	if a.workspace.EnvCommitState == nil {
		a.workspace.EnvCommitState = &state.GitPanelState{}
	}
	st := a.workspace.EnvCommitState
	if st.Cwd != cwd {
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
	if list, ok := a.workspace.BranchCache[cwd]; ok {
		st.Branches = list
		st.BranchesLoaded = true
	}
	staged, unstaged := splitGitChanges(st.Status.Changes)
	a.openGitCommitDialog(st, len(staged), len(unstaged))
}

// buildEnvCommitDialogOverlay 在未打开右侧 Git 面板时，经主窗口全局浮层独立挂载提交与推送弹窗。
func (a *view) buildEnvCommitDialogOverlay() {
	ui.Show(func() bool {
		_ = a.signals.Watch(kit.DomainOverlays)
		_ = a.signals.Watch(kit.DomainPanel)
		st := a.workspace.EnvCommitState
		return st != nil && st.CommitDialogOpen
	}, func() {
		st := a.workspace.EnvCommitState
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
		win = a.mainWin
	}
	if win.EnvCard.ActiveCWD == cwd {
		win.EnvCard.GitWork.InlineSuccess = label
		win.EnvCard.GitWork.SuccessUntil = time.Time{}
		win.NotifyEnvCardChanged()
		a.signals.Notify(kit.DomainOverlays)
	}
}

func (a *view) runEnvGitQuickAction(cwd string, action envview.GitActionKind) {
	cwd = strings.TrimSpace(cwd)
	win := a.currentWindow()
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
	win.EnvCard.GitWork.ProgressLabel = progress
	win.NotifyEnvCardChanged()
	a.signals.Notify(kit.DomainOverlays)
	update := a.rt.Dispatch
	go func() {
		ctx := context.Background()
		st, err := gitutil.Inspect(ctx, cwd)
		if err == nil && (!st.IsRepo || st.Root == "") {
			err = errors.New(locales.GitNoRepoTitle())
		}
		if err == nil {
			err = op(ctx, st.Root)
		}
		update(func() {
			win.EnvCard.GitWork.ProgressLabel = ""
			if err != nil {
				a.pushToast(ui.Toast{Title: locales.GitMutationFailedToast(opLabel, err.Error()), Type: "error"})
				a.syncAfterEnvOrPanelGitMutation(cwd)
				win.NotifyEnvCardChanged()
				a.signals.Notify(kit.DomainOverlays)
				return
			}
			a.syncAfterEnvOrPanelGitMutation(cwd)
			a.setEnvGitInlineSuccessFor(win, cwd, doneLabel)
		})
	}()
}
