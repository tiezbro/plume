// projects_workspace_cache_test.go 验证双分屏不同项目目录按 WorkspaceCache[cwd] 隔离渲染 Git 与配置，互不覆写。
package projects

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/session"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/core/workspace/project"
	"plume/internal/ui/tokens/theme"
)

func TestWorkspaceCacheIsolatesDualPaneGitAndConfig(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dirB, ".plume"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, ".plume", "config.json"), []byte(`{"permissionMode":"ask"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	a := &state.App{
		Prefs: state.DefaultPreferences(),
		Projects: []project.Project{
			{ID: "p-a", Name: "AlphaRepo", Path: dirA, Folders: []string{dirA}},
			{ID: "p-b", Name: "BetaRepo", Path: dirB, Folders: []string{dirB}},
		},
		Sessions: []session.Summary{
			{ID: "sess-a", ProjectID: "p-a", CWD: dirA},
			{ID: "sess-b", ProjectID: "p-b", CWD: dirB},
		},
	}
	a.WorkspaceCacheEntryFor(dirA).GitStatus = gitutil.Status{IsRepo: true, Branch: "main-alpha"}
	a.WorkspaceCacheEntryFor(dirA).HasGit = true
	a.WorkspaceCacheEntryFor(dirB).GitStatus = gitutil.Status{IsRepo: true, Branch: "feat-beta"}
	a.WorkspaceCacheEntryFor(dirB).HasGit = true

	left := pane.NewChatPane("left", pane.ModeFull)
	left.SessionID = "sess-a"
	right := pane.NewChatPane("right", pane.ModeFull)
	right.SessionID = "sess-b"
	a.Composer.Panes.Primary = left
	a.Composer.Panes.Secondary = right
	a.Composer.Panes.ActiveID = left.ID
	a.CurrentID = "sess-a"

	p := theme.Compute(false, s.RGB(59, 130, 246), 1.0)
	tester := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Row().Style(s.Width(s.Fill)).Children(func() {
				ui.Column().Style(s.Grow(1)).Children(func() { BuildComposerWorkspaceBarFor(a, nil, left) })
				ui.Column().Style(s.Grow(1)).Children(func() { BuildComposerWorkspaceBarFor(a, nil, right) })
			})
		})
	}, 1000, 120)
	tester.Frame()

	for _, want := range []string{"AlphaRepo", "main-alpha", "BetaRepo", "feat-beta"} {
		if !tester.HasText(want) {
			t.Fatalf("双屏工作区条应分别渲染两个项目的分支状态，缺失 %q，画面=%q", want, tester.Texts())
		}
	}
	// 非激活目录 dirB 的配置加载应落入 WorkspaceCache[dirB]，不覆写激活窗格 dirA 的 GitStatus 或配置。
	if stA, ok := a.GitStatusFor(dirA); !ok || stA.Branch != "main-alpha" {
		t.Fatalf("渲染右屏不得覆写 dirA 的 GitStatus，ok=%v st=%+v", ok, stA)
	}
	if eB := a.WorkspaceCacheEntryFor(dirB); !eB.HasCfg || eB.ProjectCfg.PermissionMode != "ask" {
		t.Fatalf("dirB 的项目配置应写入 WorkspaceCache[dirB]，got=%+v", eB)
	}
	assertCleanProjectSignals(t, tester)
}

func runProjectsTestGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestRefreshGitStatusStaleResponseDoesNotOverwriteNewerCache(t *testing.T) {
	repo := t.TempDir()
	runProjectsTestGit(t, repo, "init", "-b", "main")
	runProjectsTestGit(t, repo, "config", "user.email", "test@example.com")
	runProjectsTestGit(t, repo, "config", "user.name", "Test User")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runProjectsTestGit(t, repo, "add", "a.txt")
	runProjectsTestGit(t, repo, "commit", "-m", "init")

	uiQueue := make(chan func(), 16)
	rt := state.NewRuntime(state.RuntimeOptions{Dispatch: func(fn func()) { uiQueue <- fn }})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	a := &state.App{RT: rt}
	v := newView(a, nil)

	// 1. 发起较早刷新 A（当前在 main 分支），等待后台 gitutil.Inspect 完成并入队，但先不执行 cbA。
	v.refreshGitStatusFor(repo, true)
	var cbA func()
	select {
	case cbA = <-uiQueue:
	case <-time.After(5 * time.Second):
		t.Fatal("等待刷新 A 回调超时")
	}

	// 2. 切换分支到 feat-new，并发起较新刷新 B，立即执行 cbB 落入缓存。
	runProjectsTestGit(t, repo, "checkout", "-b", "feat-new")
	v.refreshGitStatusFor(repo, true)
	var cbB func()
	select {
	case cbB = <-uiQueue:
	case <-time.After(5 * time.Second):
		t.Fatal("等待刷新 B 回调超时")
	}
	cbB()

	if e := a.WorkspaceCacheEntryFor(repo); !e.HasGit || e.GitStatus.Branch != "feat-new" {
		t.Fatalf("刷新 B 落地后应为 feat-new，got=%+v", e)
	}

	// 3. 迟到的旧回调 cbA 此时回到主线程：不得倒灌覆盖 WorkspaceCache[repo] 为旧分支 main。
	cbA()
	if e := a.WorkspaceCacheEntryFor(repo); !e.HasGit || e.GitStatus.Branch != "feat-new" {
		t.Fatalf("迟到旧刷新 A 倒灌覆盖了缓存：branch=%q（期望 feat-new）", e.GitStatus.Branch)
	}
}

func TestRefreshGitStatusErrorInvalidationClearsStaleIsRepo(t *testing.T) {
	repo := t.TempDir()
	runProjectsTestGit(t, repo, "init", "-b", "main")
	runProjectsTestGit(t, repo, "config", "user.email", "test@example.com")
	runProjectsTestGit(t, repo, "config", "user.name", "Test User")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runProjectsTestGit(t, repo, "add", "a.txt")
	runProjectsTestGit(t, repo, "commit", "-m", "init")

	uiQueue := make(chan func(), 16)
	rt := state.NewRuntime(state.RuntimeOptions{Dispatch: func(fn func()) { uiQueue <- fn }})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	a := &state.App{RT: rt}
	v := newView(a, nil)

	// 先成功加载一次，使缓存记录 IsRepo=true。
	v.refreshGitStatusFor(repo, true)
	select {
	case fn := <-uiQueue:
		fn()
	case <-time.After(5 * time.Second):
		t.Fatal("等待初次 Git 刷新超时")
	}
	if e := a.WorkspaceCacheEntryFor(repo); !e.HasGit || !e.GitStatus.IsRepo {
		t.Fatalf("初次加载应命中仓库，got=%+v", e)
	}

	// 1. 直接验证 InvalidateGitStatus 同步清掉 HasGit 与 GitStatus.IsRepo（并拦截过时 gen）。
	e := a.WorkspaceCacheEntryFor(repo)
	if a.InvalidateGitStatus(repo, e.GitStatusGen-1) {
		t.Fatal("过时 gen 的 InvalidateGitStatus 不应清空新缓存")
	}
	if !e.HasGit || !e.GitStatus.IsRepo {
		t.Fatalf("过时 gen 失效后缓存应保持有效，got=%+v", e)
	}
	if !a.InvalidateGitStatus(repo, e.GitStatusGen) {
		t.Fatal("当前 gen 的 InvalidateGitStatus 应生效")
	}
	if e.HasGit || e.GitStatus.IsRepo {
		t.Fatalf("错误失效后必须同时清空 HasGit 与 GitStatus.IsRepo，got HasGit=%v IsRepo=%v Branch=%q",
			e.HasGit, e.GitStatus.IsRepo, e.GitStatus.Branch)
	}
	if _, ok := a.GitStatusFor(repo); ok {
		t.Fatal("错误失效后 GitStatusFor 必须返回 false")
	}

	// 2. 删除目录制造 Inspect 返回非仓库/错误，再次强制刷新后不得残留旧 IsRepo=true。
	a.SetGitStatusSnapshot(repo, gitutil.Status{IsRepo: true, Branch: "main"})
	if err := os.RemoveAll(repo); err != nil {
		t.Fatal(err)
	}
	v.refreshGitStatusFor(repo, true)
	select {
	case fn := <-uiQueue:
		fn()
	case <-time.After(5 * time.Second):
		t.Fatal("等待错误失效刷新超时")
	}
	if st, ok := a.GitStatusFor(repo); ok && st.IsRepo {
		t.Fatalf("目录删除后缓存不得残留 IsRepo=true，got=%+v", st)
	}
	if e.GitStatus.IsRepo {
		t.Fatalf("目录删除后底层条目不得残留 IsRepo=true，got=%+v", e.GitStatus)
	}
}

func initProjectsTestRepo(t *testing.T, dir, branch string) {
	t.Helper()
	runProjectsTestGit(t, dir, "init", "-b", branch)
	runProjectsTestGit(t, dir, "config", "user.email", "test@example.com")
	runProjectsTestGit(t, dir, "config", "user.name", "Test User")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runProjectsTestGit(t, dir, "add", "a.txt")
	runProjectsTestGit(t, dir, "commit", "-m", "init")
}

func TestLoadBranchesInterleavedReposAndSupersededSameRepo(t *testing.T) {
	repoA := t.TempDir()
	repoB := t.TempDir()
	initProjectsTestRepo(t, repoA, "main-a")
	initProjectsTestRepo(t, repoB, "main-b")

	uiQueue := make(chan func(), 16)
	rt := state.NewRuntime(state.RuntimeOptions{Dispatch: func(fn func()) { uiQueue <- fn }})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	a := &state.App{RT: rt}
	v := newView(a, nil)

	// 1. 交错发起 repoA 与 repoB 分支加载，两目录 BranchLoading 必须互相隔离。
	v.loadBranchesFor(repoA)
	if !a.BranchLoadingFor(repoA) || a.BranchLoadingFor(repoB) {
		t.Fatalf("仅 repoA 应处于加载态：A=%v B=%v", a.BranchLoadingFor(repoA), a.BranchLoadingFor(repoB))
	}
	var cbA1 func()
	select {
	case cbA1 = <-uiQueue:
	case <-time.After(5 * time.Second):
		t.Fatal("等待 repoA 初次分支加载回调超时")
	}

	v.loadBranchesFor(repoB)
	if !a.BranchLoadingFor(repoA) || !a.BranchLoadingFor(repoB) {
		t.Fatalf("交错发起 repoB 后两个目录都应保持 BranchLoading=true：A=%v B=%v", a.BranchLoadingFor(repoA), a.BranchLoadingFor(repoB))
	}
	var cbB func()
	select {
	case cbB = <-uiQueue:
	case <-time.After(5 * time.Second):
		t.Fatal("等待 repoB 分支加载回调超时")
	}

	// repoB 先完成：只清 repoB 的 BranchLoading，不得清掉仍在途的 repoA。
	cbB()
	if a.BranchLoadingFor(repoB) {
		t.Fatal("repoB 完成后 BranchLoadingFor(repoB) 应为 false")
	}
	if !a.BranchLoadingFor(repoA) {
		t.Fatal("repoB 完成不得清除 repoA 的 BranchLoading")
	}
	if listB, ok := a.BranchesFor(repoB); !ok || listB.Current != "main-b" {
		t.Fatalf("repoB 分支列表应已落入缓存：ok=%v list=%+v", ok, listB)
	}

	// 2. 同目录 repoA 再次发起更新加载（gen 2），早先 gen 1 迟到返回时不得覆盖缓存也不得提前清空 BranchLoading。
	runProjectsTestGit(t, repoA, "checkout", "-b", "feat-a2")
	v.loadBranchesFor(repoA)
	var cbA2 func()
	select {
	case cbA2 = <-uiQueue:
	case <-time.After(5 * time.Second):
		t.Fatal("等待 repoA 第二次分支加载回调超时")
	}

	cbA1()
	if !a.BranchLoadingFor(repoA) {
		t.Fatal("过时代际的分支加载回调不得提前清除 repoA 的 BranchLoading")
	}
	if _, ok := a.BranchesFor(repoA); ok {
		t.Fatal("过时代际的分支加载回调不得写入过期分支列表")
	}

	cbA2()
	if a.BranchLoadingFor(repoA) {
		t.Fatal("最新代际完成后 repoA 的 BranchLoading 应清零")
	}
	listA, ok := a.BranchesFor(repoA)
	if !ok || listA.Current != "feat-a2" {
		t.Fatalf("repoA 应落入最新分支 feat-a2：ok=%v list=%+v", ok, listA)
	}

	// 3. 错误路径同样必须清除 BranchLoading，防止卡死。
	missingDir := filepath.Join(t.TempDir(), "removed-repo")
	v.loadBranchesFor(missingDir)
	if !a.BranchLoadingFor(missingDir) {
		t.Fatal("缺失目录发起分支加载时应先置位 BranchLoading")
	}
	select {
	case cbErr := <-uiQueue:
		cbErr()
	case <-time.After(5 * time.Second):
		t.Fatal("等待缺失目录分支加载回调超时")
	}
	if a.BranchLoadingFor(missingDir) {
		t.Fatal("分支加载失败后必须清除 BranchLoading")
	}
}

func TestInvalidateGitStatusPreservesProjectCfgAndGitFiles(t *testing.T) {
	a := &state.App{}
	const repo = "/tmp/repo-partial-invalidate"
	e := a.WorkspaceCacheEntryFor(repo)
	e.GitStatus = gitutil.Status{IsRepo: true, Root: repo, Branch: "main"}
	e.HasGit = true
	e.GitStatusBusy = true
	e.GitStatusGen = 4
	e.ProjectCfg = project.ProjectConfig{PermissionMode: "ask"}
	e.HasCfg = true
	e.GitFiles = []string{"main.go", "pkg/a.go"}
	e.GitFilesLoaded = true
	e.Branches = gitutil.BranchList{Current: "main"}
	e.HasBranch = true

	if !a.InvalidateGitStatus(repo, 4) {
		t.Fatal("匹配当前代际的 InvalidateGitStatus 应返回 true")
	}
	if e.HasGit || e.GitStatusBusy || e.GitStatus.IsRepo || e.GitStatus.Branch != "" {
		t.Fatalf("InvalidateGitStatus 应仅清空 Git 状态字段：%+v", e)
	}
	if cfg, ok := a.ProjectCfgFor(repo); !ok || cfg.PermissionMode != "ask" {
		t.Fatalf("InvalidateGitStatus 不得抹除 ProjectCfg：ok=%v cfg=%+v", ok, cfg)
	}
	if !e.GitFilesLoaded || !slices.Equal(e.GitFiles, []string{"main.go", "pkg/a.go"}) {
		t.Fatalf("InvalidateGitStatus 不得抹除 GitFiles：loaded=%v files=%v", e.GitFilesLoaded, e.GitFiles)
	}
	if list, ok := a.BranchesFor(repo); !ok || list.Current != "main" {
		t.Fatalf("InvalidateGitStatus 不得抹除 Branches：ok=%v list=%+v", ok, list)
	}
}
