// projects_workspace_cache.go 按目标工作目录读写 WorkspaceCache[cwd] 与键作用域，防止双分屏不同项目互相覆写 Git 与项目配置状态。
package projects

import (
	"context"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

func paneScopedKey(cp *state.ChatPane, name string) string {
	if cp != nil {
		return cp.ScopedKey(name)
	}
	return name
}

// gitStatusForCWD 从 WorkspaceCache[cwd] 读取指定目录的 Git 状态快照。
func (a *view) gitStatusForCWD(cwd string) *gitutil.Status {
	if st, ok := a.app.GitStatusFor(cwd); ok {
		return &st
	}
	return nil
}

func (a *view) branchesForCWD(cwd string) (gitutil.BranchList, bool) {
	return a.app.BranchesFor(cwd)
}

// ensureWorkspaceGitStatusFor 懒加载目标目录 Git 状态，统一落入 WorkspaceCache[cwd]。
func (a *view) ensureWorkspaceGitStatusFor(cwd string) {
	a.refreshGitStatusFor(cwd, false)
}

// ensureWorkspaceConfigFor 懒加载目标目录项目配置，统一落入 WorkspaceCache[cwd]。
func (a *view) ensureWorkspaceConfigFor(cwd string) {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return
	}
	snapSig := a.app.GlobalProjectSnapshot().Signature()
	e := a.app.WorkspaceCacheEntryFor(cwd)
	if e != nil && (e.CfgLoading || (e.HasCfg && e.CfgSnapSig == snapSig)) {
		return
	}
	a.refreshProjectConfigFor(cwd)
}

func (a *view) loadBranchesFor(cwd string) {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" || a.app.RT == nil || !a.app.RT.HasDispatch() {
		return
	}
	e := a.app.WorkspaceCacheEntryFor(cwd)
	if e == nil {
		return
	}
	a.app.Workspace.BranchLoadingCWD = cwd
	e.BranchLoadGen++
	gen := e.BranchLoadGen
	update := a.app.RT.Dispatch
	go func() {
		list, err := gitutil.ListBranches(context.Background(), cwd)
		update(func() {
			cur := a.app.WorkspaceCacheEntryFor(cwd)
			if cur == nil || cur.BranchLoadGen != gen {
				return
			}
			if a.app.Workspace.BranchLoadingCWD == cwd {
				a.app.Workspace.BranchLoadingCWD = ""
			}
			if err != nil {
				return
			}
			cur.Branches, cur.HasBranch = list, true
			a.app.Signals.Notify(kit.DomainOverlays, kit.DomainComposer)
			if len(a.app.SessionWindows) > 0 && a.host.NotifyPopoutWindows != nil {
				a.host.NotifyPopoutWindows()
			}
		})
	}()
}

func (a *view) switchGitBranch(cwd, target string)          { a.runBranchSwitch(cwd, target, false) }
func (a *view) createAndSwitchGitBranch(cwd, target string) { a.runBranchSwitch(cwd, target, true) }

func (a *view) runBranchSwitch(cwd, target string, create bool) {
	if cwd == "" || target == "" || a.app.Workspace.BranchSwitching || a.app.RT == nil || !a.app.RT.HasDispatch() {
		return
	}
	a.app.Workspace.BranchSwitching = true
	a.app.Signals.Notify(kit.DomainComposer, kit.DomainOverlays)
	update := a.app.RT.Dispatch
	go func() {
		var err error
		if create {
			err = gitutil.CreateAndSwitchBranch(context.Background(), cwd, target)
		} else {
			err = gitutil.SwitchBranch(context.Background(), cwd, target)
		}
		update(func() {
			a.app.Workspace.BranchSwitching = false
			if err != nil {
				a.app.PushToast(ui.Toast{Title: locales.GitSwitchBranchFailedToast(err.Error()), Type: "error"})
				a.app.Signals.Notify(kit.DomainComposer, kit.DomainOverlays)
				return
			}
			if a.host.OnWorkspaceMutated != nil {
				a.host.OnWorkspaceMutated(cwd, ".git/HEAD")
			}
			a.refreshGitStatusFor(cwd, true)
			a.loadBranchesFor(cwd)
			if a.host.SyncOpenPanelsWorkspace != nil {
				a.host.SyncOpenPanelsWorkspace(true)
			}
			a.app.Signals.Notify(kit.DomainComposer, kit.DomainOverlays)
			if len(a.app.SessionWindows) > 0 && a.host.NotifyPopoutWindows != nil {
				a.host.NotifyPopoutWindows()
			}
		})
	}()
}

// emitProjectConfigNoticeIfChanged 按 cwd 缓存告警签名去重：首进或变化时弹 warning Toast，修好再坏时重新提醒。
func (a *view) emitProjectConfigNoticeIfChanged(cwd string, cfg project.ProjectConfig) {
	sig := cfg.Error + "\x00" + strings.Join(cfg.Refused, ",") + "\x00" + strings.Join(cfg.Loosened, ",")
	if sig == "\x00\x00" {
		if a.app.AgentRuntime.ProjectNoticeSigs != nil {
			delete(a.app.AgentRuntime.ProjectNoticeSigs, cwd)
		}
		return
	}
	if a.app.AgentRuntime.ProjectNoticeSigs == nil {
		a.app.AgentRuntime.ProjectNoticeSigs = map[string]string{}
	}
	if a.app.AgentRuntime.ProjectNoticeSigs[cwd] == sig {
		return
	}
	a.app.AgentRuntime.ProjectNoticeSigs[cwd] = sig
	if cfg.Error != "" {
		a.app.PushToast(ui.Toast{Title: cfg.Error, Type: "warning"})
	}
	if len(cfg.Refused) > 0 {
		a.app.PushToast(ui.Toast{Title: locales.ProjectCfgRefusedNotice(strings.Join(cfg.Refused, ", ")), Type: "warning"})
	}
	if len(cfg.Loosened) > 0 {
		a.app.PushToast(ui.Toast{Title: locales.ProjectCfgLoosenedNotice(strings.Join(cfg.Loosened, ", ")), Type: "warning"})
	}
}

// effectiveProjectConfigFor 返回指定目录最近一次生效的项目配置，若全局偏好快照已变化则自动重算刷新缓存。
func (a *view) effectiveProjectConfigFor(cwd string) project.ProjectConfig {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return project.ProjectConfig{}
	}
	snap := a.app.GlobalProjectSnapshot()
	snapSig := snap.Signature()
	if e := a.app.WorkspaceCacheEntryFor(cwd); e != nil && e.HasCfg && e.CfgSnapSig == snapSig {
		return e.ProjectCfg
	}
	cfg := project.LoadProjectConfigWithGlobal(cwd, snap)
	if e := a.app.WorkspaceCacheEntryFor(cwd); e != nil && !e.CfgLoading {
		e.ProjectCfg, e.HasCfg, e.CfgSnapSig = cfg, true, snapSig
	}
	return cfg
}
