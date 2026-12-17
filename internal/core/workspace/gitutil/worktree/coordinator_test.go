// coordinator_test.go 验证宿主工作树协调服务 Coordinator 的首轮建树、勾选消费与复位、
// 失败透传、上下文取消清理、Audit-1 PutSession 回滚原子性以及归档收回/恢复检出流程（零 time.Sleep）。
package worktree

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{now: start}
}

func (f *fakeClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fakeClock) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

func newTestCoordinator(t *testing.T, clk *fakeClock) *Coordinator {
	t.Helper()
	eng := newTestEngine(t)
	if clk == nil {
		clk = newFakeClock(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	}
	return NewCoordinatorWithEngine(eng, clk.Now)
}

func boolPtr(v bool) *bool { return &v }

func TestCoordinator_PrepareNewSession_PickConsumeAndNonGit(t *testing.T) {
	ctx := context.Background()
	repo, subDir := initRepoWithSubdir(t)
	clk := newFakeClock(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
	coord := newTestCoordinator(t, clk)

	// 验证默认构造器可读取默认配置且解析根目录。
	defaultCoord := NewCoordinator(t.TempDir())
	if cfg, err := defaultCoord.Config(); err != nil || cfg.KeepLimit != DefaultKeepLimit {
		t.Fatalf("NewCoordinator 默认配置异常：cfg=%+v err=%v", cfg, err)
	}

	// 1. 未勾选时直接保持原目录，不建树。
	res, err := PrepareTurnWorkspace(ctx, coord, TurnWorkspaceRequest{
		SessionID:    "sess-unpicked",
		ProjectID:    "p1",
		ProjectRoot:  repo,
		FallbackCWD:  subDir,
		IsNewSession: true,
	})
	if err != nil || res.Created || res.CWD != subDir {
		t.Fatalf("未勾选应原样返回 FallbackCWD：res=%+v err=%v", res, err)
	}

	// 2. 勾选后遇到非 Git 目录：静默保持原目录且已消费复位勾选态。
	nonGitDir := t.TempDir()
	coord.SetPickForProject("p-nongit", true)
	resNonGit, err := coord.PrepareTurnWorkspace(ctx, TurnWorkspaceRequest{
		SessionID:    "sess-nongit",
		ProjectID:    "p-nongit",
		ProjectRoot:  nonGitDir,
		FallbackCWD:  nonGitDir,
		IsNewSession: true,
	})
	if err != nil || resNonGit.Created || resNonGit.CWD != nonGitDir {
		t.Fatalf("非 Git 仓库应静默保持原目录：res=%+v err=%v", resNonGit, err)
	}
	if coord.PickForProject("p-nongit") {
		t.Fatal("消费后项目勾选态应复位为 false")
	}

	// 3. 勾选项目并在子目录发起新会话：建树成功、勾选复位、子目录映射、RunInit 回调收到精确路径。
	coord.SetPickForProject("p1", true)
	var gotWTPath, gotProjRoot string
	resCreated, err := PrepareTurnWorkspace(ctx, coord, TurnWorkspaceRequest{
		SessionID:    "a1b2c3d4e5f6",
		ProjectID:    "p1",
		ProjectRoot:  repo,
		FallbackCWD:  subDir,
		IsNewSession: true,
		RunInit: func(_ context.Context, wtPath, projRoot string) error {
			gotWTPath = wtPath
			gotProjRoot = projRoot
			return nil
		},
	})
	if err != nil || !resCreated.Created || !resCreated.HasRecord {
		t.Fatalf("首轮建树失败：res=%+v err=%v", resCreated, err)
	}
	if coord.PickForProject("p1") {
		t.Fatal("首轮建树消费后项目勾选态应已复位")
	}
	wantCWD := filepath.Join(resCreated.Record.Root, "apps", "web")
	if resCreated.CWD != wantCWD || gotWTPath != wantCWD || gotProjRoot != repo {
		t.Fatalf("子目录映射或 RunInit 参数异常：cwd=%q gotWT=%q gotRoot=%q", resCreated.CWD, gotWTPath, gotProjRoot)
	}
	br, detached, conflict, ok := coord.SessionMark("a1b2c3d4e5f6")
	if !ok || br != resCreated.Record.Branch || detached || conflict {
		t.Fatalf("SessionMark 状态异常：br=%q detached=%v conflict=%v ok=%v", br, detached, conflict, ok)
	}

	// 4. 显式 WorktreeSelected=false 覆盖项目勾选态并同步清除内存勾选。
	coord.SetPickForProject("p1", true)
	resOverride, err := coord.PrepareTurnWorkspace(ctx, TurnWorkspaceRequest{
		SessionID:        "sess-override-off",
		ProjectID:        "p1",
		ProjectRoot:      repo,
		FallbackCWD:      repo,
		IsNewSession:     true,
		WorktreeSelected: boolPtr(false),
	})
	if err != nil || resOverride.Created || resOverride.CWD != repo {
		t.Fatalf("显式关闭应保持原目录：res=%+v err=%v", resOverride, err)
	}
	if coord.PickForProject("p1") {
		t.Fatal("传入显式 WorktreeSelected 后应清除对应项目勾选态")
	}
}

func TestCoordinator_CreateFailures_UnbornCancelInitAndPutSessionRollback(t *testing.T) {
	ctx := context.Background()

	// 1. 无提交 Git 仓库（unborn HEAD）：建树失败必须缓存失败快照并透传错误，绝不静默回落主仓。
	unbornRepo := filepath.Join(t.TempDir(), "unborn-repo")
	if err := os.MkdirAll(unbornRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, unbornRepo, "init", "-b", "main")
	coord := newTestCoordinator(t, nil)

	resUnborn, err := coord.PrepareTurnWorkspace(ctx, TurnWorkspaceRequest{
		SessionID:        "unborn0001",
		ProjectID:        "p-unborn",
		ProjectRoot:      unbornRepo,
		FallbackCWD:      unbornRepo,
		IsNewSession:     true,
		WorktreeSelected: boolPtr(true),
	})
	if err == nil {
		t.Fatal("无提交仓库建树必须返回明确非空错误，绝不能静默回落主仓")
	}
	if resUnborn.CWD != "" || !resUnborn.HasRecord || resUnborn.Record.Error == "" {
		t.Fatalf("建树失败返回结果应包含失败记录且 CWD 为空：res=%+v", resUnborn)
	}
	if coord.HasActiveWorktree("unborn0001") {
		t.Fatal("失败记录不应被视为活跃工作树")
	}
	snapFail, ok := coord.SnapshotOf("unborn0001")
	if !ok || snapFail.Record.Error == "" {
		t.Fatalf("建树失败后内存快照应缓存失败记录：ok=%v snap=%+v", ok, snapFail)
	}
	if err := coord.ClearError("unborn0001"); err != nil {
		t.Fatalf("ClearError 失败：%v", err)
	}
	if _, exists := coord.SnapshotOf("unborn0001"); exists {
		t.Fatal("ClearError 后无 Root 的失败记录快照应被移除")
	}

	// 2a. 预先取消的 ctx：不能把 git rev-parse 取消误判为非 Git 仓库。
	repo, _ := initRepoWithSubdir(t)
	preCanceled, preCancelFn := context.WithCancel(context.Background())
	preCancelFn()
	if _, err := coord.PrepareTurnWorkspace(preCanceled, TurnWorkspaceRequest{
		SessionID:        "precancel01",
		ProjectID:        "p-cancel",
		ProjectRoot:      repo,
		FallbackCWD:      repo,
		IsNewSession:     true,
		WorktreeSelected: boolPtr(true),
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消 ctx 应直接返回 context.Canceled，got=%v", err)
	}

	// 2b. Create 阶段 fetchFirst 中途被取消：通过本地临时 TCP listener 在连接到达瞬间触发 cancel，
	// 确定性验证 Create 写入失败记录后被 PrepareTurnWorkspace 从 sessions.json 与内存快照清理干净。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("启动本地测试监听失败：%v", err)
	}
	defer ln.Close()
	runTestGit(t, repo, "remote", "add", "origin", fmt.Sprintf("http://%s/repo.git", ln.Addr().String()))
	if err := coord.SaveConfig(Config{FetchFirst: true}); err != nil {
		t.Fatal(err)
	}
	fetchCtx, fetchCancel := context.WithCancel(context.Background())
	defer fetchCancel()
	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		conn, aerr := ln.Accept()
		if aerr == nil {
			fetchCancel()
			_ = conn.Close() // 测试监听触发取消后立即关闭连接
		}
	}()

	resCancel, err := coord.PrepareTurnWorkspace(fetchCtx, TurnWorkspaceRequest{
		SessionID:        "cancel0001",
		ProjectID:        "p-cancel",
		ProjectRoot:      repo,
		FallbackCWD:      repo,
		IsNewSession:     true,
		WorktreeSelected: boolPtr(true),
	})
	_ = ln.Close()
	<-acceptDone
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Create 阶段取消应返回 context.Canceled，got=%v", err)
	}
	if resCancel.CWD != "" || resCancel.Created || resCancel.HasRecord {
		t.Fatalf("取消建树应返回零值结果：res=%+v", resCancel)
	}
	if _, exists, _ := coord.Engine().Store().GetSession("cancel0001"); exists {
		t.Fatal("取消建树后 sessions.json 不应残留失败记录")
	}
	if _, exists := coord.SnapshotOf("cancel0001"); exists {
		t.Fatal("取消建树后内存快照不应残留记录")
	}

	// 3. RunInit 失败透传（且 ProjectRoot 为空时回退 rec.RepoRoot）：透传错误同时返回已创建的 CWD 与 Record。
	if err := coord.SaveConfig(Config{FetchFirst: false}); err != nil {
		t.Fatal(err)
	}
	initBoom := errors.New("setup script failed")
	var initGotRoot string
	resInitFail, err := coord.PrepareTurnWorkspace(ctx, TurnWorkspaceRequest{
		SessionID:        "initfail01",
		ProjectID:        "p-init",
		ProjectRoot:      "",
		FallbackCWD:      repo,
		IsNewSession:     true,
		WorktreeSelected: boolPtr(true),
		RunInit: func(_ context.Context, _, projRoot string) error {
			initGotRoot = projRoot
			return initBoom
		},
	})
	if !errors.Is(err, initBoom) {
		t.Fatalf("RunInit 失败应立即透传原错误，got=%v", err)
	}
	if !resInitFail.Created || !resInitFail.HasRecord || resInitFail.CWD == "" || resInitFail.Record.Root == "" {
		t.Fatalf("RunInit 失败时仍应返回已创建的 CWD 与 Record：res=%+v", resInitFail)
	}
	if initGotRoot != resInitFail.Record.RepoRoot {
		t.Fatalf("ProjectRoot 为空时应回退 RepoRoot：got=%q want=%q", initGotRoot, resInitFail.Record.RepoRoot)
	}

	// 4. Audit-1 失败清理原子性：git worktree add 成功后 store.PutSession 失败，必须清理孤儿目录与分支。
	rollbackCoord := newTestCoordinator(t, nil)
	sesPath := rollbackCoord.Engine().Store().SessionsPath()
	// 在 sessions.json 路径上放置一个非空目录，使 LoadConfig 成功、git worktree add 成功，但 PutSession 必然失败。
	if err := os.MkdirAll(filepath.Join(sesPath, "blocker"), 0o755); err != nil {
		t.Fatal(err)
	}
	wtBase := rollbackCoord.ResolvedRootDir(DefaultConfig())
	expectedBranch := SessionBranchName("rollback1234")

	resRollback, err := rollbackCoord.PrepareTurnWorkspace(ctx, TurnWorkspaceRequest{
		SessionID:        "rollback1234",
		ProjectID:        "p-rb",
		ProjectRoot:      repo,
		FallbackCWD:      repo,
		IsNewSession:     true,
		WorktreeSelected: boolPtr(true),
	})
	if err == nil {
		t.Fatal("PutSession 失败时必须返回错误")
	}
	if resRollback.CWD != "" || resRollback.Record.HasActiveWorktree() || resRollback.Record.Error == "" {
		t.Fatalf("回滚后应返回带错误且非活跃的记录：res=%+v", resRollback)
	}
	if branchExists(ctx, repo, expectedBranch) {
		t.Fatalf("PutSession 失败回滚后不应残留孤儿分支 %s", expectedBranch)
	}
	if dirExists(filepath.Join(wtBase, WorktreeDirName(repo, "rollback1234"))) {
		t.Fatal("PutSession 失败回滚后不应残留孤儿工作树目录")
	}
	wts, werr := ListWorktrees(ctx, repo)
	if werr != nil {
		t.Fatal(werr)
	}
	for _, entry := range wts {
		if entry.Branch == expectedBranch {
			t.Fatalf("git worktree list 中不应残留孤儿条目：%+v", entry)
		}
	}
}

func TestCoordinator_ArchiveRestoreFallbackAndInitPropagation(t *testing.T) {
	ctx := context.Background()
	repo, subDir := initRepoWithSubdir(t)
	coord := newTestCoordinator(t, nil)

	// 创建工作树并做一次未合并提交，使归档仅收回目录但保留分支。
	created, err := coord.PrepareTurnWorkspace(ctx, TurnWorkspaceRequest{
		SessionID:        "arch12345678",
		ProjectID:        "p1",
		ProjectRoot:      repo,
		FallbackCWD:      subDir,
		IsNewSession:     true,
		WorktreeSelected: boolPtr(true),
	})
	if err != nil {
		t.Fatalf("建树失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(created.Record.Root, "work.txt"), []byte("done\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, created.Record.Root, "add", "work.txt")
	runTestGit(t, created.Record.Root, "commit", "-m", "feat: keep branch")

	// 1. 归档脱离：目录消失，内存快照同步为 Detached=true。
	dres, err := coord.DetachOnArchive(ctx, "arch12345678")
	if err != nil || !dres.Detached || dres.BranchDeleted {
		t.Fatalf("归档收回异常：res=%+v err=%v", dres, err)
	}
	_, detached, _, ok := coord.SessionMark("arch12345678")
	if !ok || !detached {
		t.Fatalf("归档收回后内存快照应标记 Detached=true：ok=%v detached=%v", ok, detached)
	}

	// 2. 取消归档/下一轮发送恢复：自动原处检出、刷新快照、触发 RunInit 并透传失败错误。
	restoreInitErr := errors.New("restore init boom")
	var restoreInitPath string
	restored, err := coord.PrepareTurnWorkspace(ctx, TurnWorkspaceRequest{
		SessionID:    "arch12345678",
		ProjectID:    "p1",
		ProjectRoot:  repo,
		FallbackCWD:  repo,
		IsNewSession: false,
		RunInit: func(_ context.Context, wtPath, _ string) error {
			restoreInitPath = wtPath
			return restoreInitErr
		},
	})
	if !errors.Is(err, restoreInitErr) {
		t.Fatalf("恢复后 RunInit 失败应透传错误，got=%v", err)
	}
	if !restored.Restored || restored.FellBack || restored.CWD != created.CWD || restoreInitPath != created.CWD {
		t.Fatalf("恢复检出结果异常：res=%+v initPath=%q", restored, restoreInitPath)
	}
	_, detachedAfter, _, okAfter := coord.SessionMark("arch12345678")
	if !okAfter || detachedAfter {
		t.Fatalf("恢复检出后内存快照应恢复为未脱离状态：ok=%v detached=%v", okAfter, detachedAfter)
	}

	// 3. 目录与分支均丢失后再次发送：应安全回落到 ProjectRoot 映射后的 SubDir，且不触发 RunInit。
	if err := os.RemoveAll(created.Record.Root); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, repo, "worktree", "prune")
	runTestGit(t, repo, "branch", "-D", created.Record.Branch)

	initCalledOnFallback := false
	fb, err := coord.PrepareTurnWorkspace(ctx, TurnWorkspaceRequest{
		SessionID:    "arch12345678",
		ProjectID:    "p1",
		ProjectRoot:  repo,
		FallbackCWD:  repo,
		IsNewSession: false,
		RunInit: func(_ context.Context, _, _ string) error {
			initCalledOnFallback = true
			return nil
		},
	})
	if err != nil || !fb.FellBack || fb.Restored || fb.CWD != subDir {
		t.Fatalf("分支缺失应安全回落到项目子目录：res=%+v wantCWD=%q err=%v", fb, subDir, err)
	}
	if initCalledOnFallback {
		t.Fatal("回落主仓时不应执行 RunInit")
	}
}

func TestCoordinatorRequireWorktreeForbidsFallback(t *testing.T) {
	ctx := context.Background()
	repo, _ := initRepoWithSubdir(t)
	coord := newTestCoordinator(t, nil)
	sel := true
	created, err := coord.PrepareTurnWorkspace(ctx, TurnWorkspaceRequest{
		SessionID: "strict123456", ProjectID: "p1", ProjectRoot: repo, FallbackCWD: repo, IsNewSession: true, WorktreeSelected: &sel,
	})
	if err != nil || !created.Created {
		t.Fatalf("create worktree failed: %+v err=%v", created, err)
	}
	if err := os.RemoveAll(created.Record.Root); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, repo, "worktree", "prune")
	runTestGit(t, repo, "branch", "-D", created.Record.Branch)

	res, err := coord.PrepareTurnWorkspace(ctx, TurnWorkspaceRequest{
		SessionID: "strict123456", ProjectID: "p1", ProjectRoot: repo, FallbackCWD: repo, IsNewSession: false, RequireWorktree: true,
	})
	if !errors.Is(err, ErrWorktreeFallbackForbidden) {
		t.Fatalf("expected ErrWorktreeFallbackForbidden, got res=%+v err=%v", res, err)
	}
	if res.CWD != "" {
		t.Fatalf("forbidden fallback must leave CWD empty, got %q", res.CWD)
	}
}
