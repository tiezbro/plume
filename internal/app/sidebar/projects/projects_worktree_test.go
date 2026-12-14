// projects_worktree_test.go 回归验证工作区栏的新对话无边框 Worktree 开关（关态纯图标/开态带字/不落盘）、非 Git 隐藏、工作树会话分支签互斥与分屏委托渲染。
package projects

import (
	"slices"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace/gitutil"
	wt "plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func TestWorkspaceBarWorktreeToggleAndDelegation(t *testing.T) {
	gitDir := t.TempDir()
	nonGitDir := t.TempDir()

	a := &state.App{
		RT: state.NewRuntime(state.RuntimeOptions{Dispatch: func(func()) {}}),
		Projects: []project.Project{
			{ID: "p-git", Name: "GitProj", Path: gitDir},
			{ID: "p-plain", Name: "PlainProj", Path: nonGitDir},
		},
		Workspace: state.WorkspaceUIState{
			WorkspaceCache: map[string]*state.WorkspaceCacheEntry{
				gitDir:    {HasGit: true, GitStatus: gitutil.Status{IsRepo: true, Root: gitDir, Branch: "main"}},
				nonGitDir: {HasGit: true, GitStatus: gitutil.Status{IsRepo: false}},
			},
			GitStatusPath: gitDir,
			GitStatus:     &gitutil.Status{IsRepo: true, Root: gitDir, Branch: "main"},
		},
	}
	a.Prefs.SelectedProjectID = "p-git"

	picks := map[string]bool{}
	activeWorktreeSessions := map[string]bool{}
	barDelegated := false
	var delegatedSID, delegatedPaneID, delegatedWinID string
	host := &Host{
		BuildWorktreeComposerBar: func(sid, paneID, windowID string) {
			barDelegated = true
			delegatedSID, delegatedPaneID, delegatedWinID = sid, paneID, windowID
			ui.Text("wt-chip-delegated-" + sid)
		},
		SessionHasWorktree: func(sid string) bool {
			return activeWorktreeSessions[sid]
		},
		WorktreePickForProject: func(pid string) bool {
			return picks[pid]
		},
		SetWorktreePickForProject: func(pid string, on bool) {
			if on {
				picks[pid] = true
			} else {
				delete(picks, pid)
			}
		},
	}

	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	v := newView(a, host)

	// 1. 新对话关态仅展示纯图标方块（24×24，不渲染「工作树」文字）；点击后开启内存态并展开「工作树」文字，不写持久化 Prefs。
	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		v.buildComposerWorkspaceBarFor(nil)
	}, 640, 100)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()
	if slices.Contains(tester.Texts(), locales.In("zh-Hans").WtToggleLabel()) {
		t.Fatalf("新对话工作树开关关态应仅展示图标，不应显示文字「%s」，实际 texts=%v", locales.In("zh-Hans").WtToggleLabel(), tester.Texts())
	}
	if err := tester.Click(locales.In("zh-Hans").WtToggleTipOff()); err != nil {
		t.Fatalf("Git 项目新对话应展示工作树开关按钮：%v (texts=%v)", err, tester.Texts())
	}
	if !picks["p-git"] {
		t.Fatal("点击工作树开关后应更新内存勾选状态")
	}
	if a.Prefs.WorktreeEnabledForProject("p-git") {
		t.Fatal("新对话工作树开关不得持久化写入 Prefs.WorktreeByProject")
	}
	tester.Frame()
	if !slices.Contains(tester.Texts(), locales.In("zh-Hans").WtToggleLabel()) {
		t.Fatalf("开启态工作树开关应展开文字「%s」，实际 texts=%v", locales.In("zh-Hans").WtToggleLabel(), tester.Texts())
	}

	// 2. 切到非 Git 项目应隐藏开关。
	a.Prefs.SelectedProjectID = "p-plain"
	a.Signals.Notify(kit.DomainComposer)
	tester.Frame()
	if err := tester.Click(locales.In("zh-Hans").WtToggleTipOff()); err == nil {
		t.Fatalf("非 Git 项目不应展示工作树开关")
	}

	// 3. 已有普通会话（无活跃工作树，例如建树失败）应保留分支签并委托 BuildWorktreeComposerBar。
	a.Prefs.SelectedProjectID = "p-git"
	a.CurrentID = "sess-existing"
	a.Signals.Notify(kit.DomainComposer)
	tester.Frame()
	joined := strings.Join(tester.Texts(), "\n")
	if !barDelegated || delegatedSID != "sess-existing" || !strings.Contains(joined, "wt-chip-delegated-sess-existing") {
		t.Fatalf("已有会话应委托渲染工作树签：delegated=%v sid=%q texts=%v", barDelegated, delegatedSID, tester.Texts())
	}
	if !strings.Contains(joined, "main") {
		t.Fatalf("非工作树会话应保留常规 Git 分支签，texts=%v", tester.Texts())
	}

	// 4. 活跃工作树会话应隐藏常规 Git 分支签，仅由工作树签接管。
	activeWorktreeSessions["sess-existing"] = true
	a.Signals.Notify(kit.DomainComposer)
	tester.Frame()
	joinedWT := strings.Join(tester.Texts(), "\n")
	if strings.Contains(joinedWT, "main") {
		t.Fatalf("工作树会话应互斥隐藏常规 Git 分支签，texts=%v", tester.Texts())
	}
	if !strings.Contains(joinedWT, "wt-chip-delegated-sess-existing") {
		t.Fatalf("工作树会话应保留工作树签委托渲染，texts=%v", tester.Texts())
	}
	assertCleanProjectSignals(t, tester)

	// 5. 非焦点分屏窗格必须透传该窗格自身的 SessionID，而非主焦点 a.CurrentID。
	secPane := state.NewChatPane("secondary", state.ModeFull)
	secPane.SessionID = "sess-secondary"
	secTester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		v.buildComposerWorkspaceBarFor(secPane)
	}, 640, 100)
	secTester.SetLocale("zh-Hans")
	secTester.Frame()
	if delegatedSID != "sess-secondary" || delegatedPaneID != "secondary" || delegatedWinID != state.MainWindowID || !strings.Contains(strings.Join(secTester.Texts(), "\n"), "wt-chip-delegated-sess-secondary") {
		t.Fatalf("非焦点分屏应传自身 SessionID/PaneID/WindowID，got sid=%q pane=%q win=%q texts=%v", delegatedSID, delegatedPaneID, delegatedWinID, secTester.Texts())
	}
	assertCleanProjectSignals(t, secTester)
}

func TestWorkspaceBarWorktreeCoordinatorDirectAndDisabledPluginSafeguard(t *testing.T) {
	gitDir := t.TempDir()
	coord := wt.NewCoordinator(t.TempDir())
	coord.SetRecordSnapshot("sess-wt-active", wt.SessionRecord{
		Project: "p-git", Root: "/tmp/wt-1", CWD: "/tmp/wt-1", Branch: "plume/session-11112222", Base: "main",
	}, &wt.ProbeStatus{Exists: true})

	pluginEnabled := true
	rt := state.NewRuntime(state.RuntimeOptions{Dispatch: func(func()) {}})

	a := &state.App{
		RT:       rt,
		Projects: []project.Project{{ID: "p-git", Name: "GitProj", Path: gitDir}},
		Workspace: state.WorkspaceUIState{
			WorkspaceCache: map[string]*state.WorkspaceCacheEntry{
				gitDir: {HasGit: true, GitStatus: gitutil.Status{IsRepo: true, Root: gitDir, Branch: "main"}},
			},
			GitStatusPath: gitDir,
			GitStatus:     &gitutil.Status{IsRepo: true, Root: gitDir, Branch: "main"},
		},
	}
	a.Prefs.SelectedProjectID = "p-git"

	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	// 仅挂接 Host.Worktree 与插件启用探针，不设置旧回调与 BuildWorktreeComposerBar。
	v := newView(a, &Host{
		Worktree: coord,
		IsPluginEnabled: func(pluginID string) bool {
			return pluginID == "plume.worktree" && pluginEnabled
		},
	})

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		v.buildComposerWorkspaceBarFor(nil)
	}, 640, 100)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()

	// 1. 仅在 Catalog 中启用的 v2 plume.worktree 插件应使新对话工作树开关可用，并直接读写 Coordinator 勾选态。
	if err := tester.Click(locales.In("zh-Hans").WtToggleTipOff()); err != nil {
		t.Fatalf("v2 Catalog 启用 plume.worktree 时应渲染新对话开关: %v", err)
	}
	if !coord.PickForProject("p-git") {
		t.Fatal("点击开关后应直接写入 Coordinator.SetPickForProject")
	}
	tester.Frame()
	if !slices.Contains(tester.Texts(), locales.In("zh-Hans").WtToggleLabel()) {
		t.Fatalf("开启态应显示工作树标签，实际=%v", tester.Texts())
	}

	// 2. 停用 plume.worktree 后：新对话开关隐藏，但既有工作树会话仍必须隐藏常规 Git 分支签。
	pluginEnabled = false
	a.Signals.Notify(kit.DomainPlugins, kit.DomainComposer)
	tester.Frame()
	if err := tester.Click(locales.In("zh-Hans").WtToggleTipOn()); err == nil {
		t.Fatal("停用 plume.worktree 后应隐藏新对话工作树开关")
	}

	a.CurrentID = "sess-wt-active"
	a.Signals.Notify(kit.DomainComposer)
	tester.Frame()
	if strings.Contains(strings.Join(tester.Texts(), "\n"), "main") {
		t.Fatalf("即使 plume.worktree 已停用，既有工作树会话也必须继续隐藏常规 Git 分支签，texts=%v", tester.Texts())
	}
	assertCleanProjectSignals(t, tester)
}
