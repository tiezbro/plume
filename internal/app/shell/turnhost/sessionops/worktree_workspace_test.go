// worktree_workspace_test.go 覆盖 sessionops.PrepareTurnWorkspace、PersistTurnWorkspaceCWD 与 AutoCleanArchivedWorktrees：
// 验证建树与统一写库、初始化失败不吞错且完成写库收尾、取消返回 context.Canceled、A005 写库失败后重试复用同一工作树及 A006 活跃集查询失败中止清理。
package sessionops

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"plume/internal/core/session"
	wt "plume/internal/core/workspace/gitutil/worktree"
)

func runSessionOpsGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Plume Test",
		"GIT_AUTHOR_EMAIL=test@plume.local",
		"GIT_COMMITTER_NAME=Plume Test",
		"GIT_COMMITTER_EMAIL=test@plume.local",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func initSessionOpsGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runSessionOpsGit(t, dir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runSessionOpsGit(t, dir, "add", "README.md")
	runSessionOpsGit(t, dir, "commit", "-m", "initial")
	return dir
}

func TestPrepareTurnWorkspaceCreatePersistAndRestore(t *testing.T) {
	ctx := context.Background()
	repo := initSessionOpsGitRepo(t)
	dataDir := t.TempDir()
	coord := wt.NewCoordinator(dataDir)
	store, err := session.Open(ctx, filepath.Join(dataDir, "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	sum, err := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-1", CWD: repo})
	if err != nil {
		t.Fatal(err)
	}

	// 1. 新会话勾选建树：PrepareTurnWorkspace 统一完成建树与会话库落盘并返回更新后的摘要。
	sel := true
	initCalled := false
	res, updated, err := PrepareTurnWorkspace(ctx, coord, store, wt.TurnWorkspaceRequest{
		SessionID:        sum.ID,
		ProjectID:        "proj-1",
		ProjectRoot:      repo,
		FallbackCWD:      repo,
		IsNewSession:     true,
		WorktreeSelected: &sel,
		RunInit: func(_ context.Context, worktreePath, projectRoot string) error {
			initCalled = true
			if worktreePath == "" || worktreePath == repo || projectRoot != repo {
				t.Fatalf("unexpected RunInit paths: wt=%q root=%q", worktreePath, projectRoot)
			}
			return nil
		},
	})
	if err != nil || !res.Created || !initCalled || res.CWD == "" || res.CWD == repo {
		t.Fatalf("PrepareTurnWorkspace create failed: res=%+v init=%v err=%v", res, initCalled, err)
	}
	if updated == nil || updated.CWD != res.CWD || updated.ProjectID != "proj-1" {
		t.Fatalf("PrepareTurnWorkspace must return persisted summary, got %+v", updated)
	}
	if persisted, gErr := store.Get(ctx, sum.ID); gErr != nil || persisted.CWD != res.CWD {
		t.Fatalf("session store must persist new worktree CWD: got=%+v err=%v", persisted, gErr)
	}

	// 2. 无目录变化的续聊调用：返回 nil 摘要且不报错。
	sameRes, sameSum, sameErr := PrepareTurnWorkspace(ctx, coord, store, wt.TurnWorkspaceRequest{
		SessionID:    sum.ID,
		ProjectID:    "proj-1",
		ProjectRoot:  repo,
		FallbackCWD:  res.CWD,
		IsNewSession: false,
	})
	if sameErr != nil || sameSum != nil || sameRes.CWD != res.CWD {
		t.Fatalf("unchanged workspace must return nil summary, got res=%+v sum=%+v err=%v", sameRes, sameSum, sameErr)
	}

	// 3. 已有会话工作树被移除后再次发送：自动原处检出恢复，并在需要时同步库中目录。
	if err := os.RemoveAll(res.Record.Root); err != nil {
		t.Fatal(err)
	}
	runSessionOpsGit(t, repo, "worktree", "prune")
	if _, err := store.SetCWD(ctx, sum.ID, repo); err != nil {
		t.Fatal(err)
	}
	restored, restoredSum, err := PrepareTurnWorkspace(ctx, coord, store, wt.TurnWorkspaceRequest{
		SessionID:    sum.ID,
		ProjectID:    "proj-1",
		ProjectRoot:  repo,
		FallbackCWD:  repo,
		IsNewSession: false,
	})
	if err != nil || !restored.Restored || restored.CWD == "" {
		t.Fatalf("expected detached worktree auto-restore, got res=%+v err=%v", restored, err)
	}
	if restoredSum == nil || restoredSum.CWD != restored.CWD {
		t.Fatalf("expected persisted summary on restore CWD change, got %+v", restoredSum)
	}
	if _, statErr := os.Stat(restored.CWD); statErr != nil {
		t.Fatalf("restored worktree dir must exist: %v", statErr)
	}
}

func TestPrepareTurnWorkspaceNeverSwallowsErrorsOrCancel(t *testing.T) {
	ctx := context.Background()
	repo := initSessionOpsGitRepo(t)
	dataDir := t.TempDir()
	coord := wt.NewCoordinator(dataDir)
	store, err := session.Open(ctx, filepath.Join(dataDir, "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// 1. 已取消上下文必须明确返回 context.Canceled 且不返回伪造摘要。
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	sel := true
	if _, sum, err := PrepareTurnWorkspace(canceledCtx, coord, store, wt.TurnWorkspaceRequest{
		SessionID: "s-cancel", ProjectID: "proj-1", ProjectRoot: repo,
		FallbackCWD: repo, IsNewSession: true, WorktreeSelected: &sel,
	}); !errors.Is(err, context.Canceled) || sum != nil {
		t.Fatalf("canceled context must return context.Canceled and nil summary, got sum=%+v err=%v", sum, err)
	}

	// 2. 初始化脚本失败必须保留准备错误（不被写库成功掩盖），且已生效的新建工作树 CWD 仍完成写库收尾。
	initSess, err := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-1", CWD: repo})
	if err != nil {
		t.Fatal(err)
	}
	wantInitErr := errors.New("setup script exited 1")
	res, updated, err := PrepareTurnWorkspace(ctx, coord, store, wt.TurnWorkspaceRequest{
		SessionID: initSess.ID, ProjectID: "proj-1", ProjectRoot: repo,
		FallbackCWD: repo, IsNewSession: true, WorktreeSelected: &sel,
		RunInit: func(_ context.Context, _, _ string) error { return wantInitErr },
	})
	if !errors.Is(err, wantInitErr) || !res.Created || res.CWD == "" {
		t.Fatalf("init failure must propagate error and keep created CWD, got res=%+v err=%v", res, err)
	}
	if updated == nil || updated.CWD != res.CWD {
		t.Fatalf("created worktree must still persist CWD on init failure, got summary=%+v", updated)
	}
	if persisted, gErr := store.Get(ctx, initSess.ID); gErr != nil || persisted.CWD != res.CWD {
		t.Fatalf("DB must contain created worktree CWD even after init failure: got=%+v err=%v", persisted, gErr)
	}

	// 3. 建树本身失败（例如空仓无 HEAD 提交）必须返回非 nil 错误且绝不静默回落主仓。
	emptyRepo := t.TempDir()
	runSessionOpsGit(t, emptyRepo, "init", "-b", "main")
	failRes, failSum, failErr := PrepareTurnWorkspace(ctx, coord, store, wt.TurnWorkspaceRequest{
		SessionID: "s-create-fail", ProjectID: "proj-2", ProjectRoot: emptyRepo,
		FallbackCWD: emptyRepo, IsNewSession: true, WorktreeSelected: &sel,
	})
	if failErr == nil || failRes.Created || failSum != nil {
		t.Fatalf("create failure must return non-nil error without fallback, got res=%+v sum=%+v err=%v", failRes, failSum, failErr)
	}

	// 4. coord 为 nil 时安全回退到 FallbackCWD 且返回 nil 摘要与 nil 错误。
	nilRes, nilSum, nilErr := PrepareTurnWorkspace(ctx, nil, store, wt.TurnWorkspaceRequest{FallbackCWD: repo})
	if nilErr != nil || nilSum != nil || nilRes.CWD != repo {
		t.Fatalf("nil coordinator should return fallbackCWD, got res=%+v sum=%+v err=%v", nilRes, nilSum, nilErr)
	}
}

func TestPersistTurnWorkspaceCWDNoChangeSuccessAndFailure(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "sessions.db")
	store, err := session.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	sum, err := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-a", CWD: "/tmp/wt-old"})
	if err != nil {
		t.Fatal(err)
	}

	// 1. 无需写入 / 无目录变化：返回 (Summary{}, false, nil)。
	if got, changed, err := PersistTurnWorkspaceCWD(ctx, nil, sum.ID, "proj-a", "/tmp/wt-new"); err != nil || changed || got.ID != "" {
		t.Fatalf("nil store must be no-op, got sum=%+v changed=%v err=%v", got, changed, err)
	}
	if got, changed, err := PersistTurnWorkspaceCWD(ctx, store, sum.ID, "proj-a", "/tmp/wt-old"); err != nil || changed || got.ID != "" {
		t.Fatalf("unchanged CWD/project must return (empty, false, nil), got sum=%+v changed=%v err=%v", got, changed, err)
	}

	// 2. 写入成功：返回更新后的摘要与 (true, nil)。
	updated, changed, err := PersistTurnWorkspaceCWD(ctx, store, sum.ID, "proj-b", "/tmp/wt-new")
	if err != nil || !changed || updated.CWD != "/tmp/wt-new" || updated.ProjectID != "proj-b" {
		t.Fatalf("expected successful persist, got sum=%+v changed=%v err=%v", updated, changed, err)
	}

	// 3. 写入失败（目标会话不存在或库已关闭）：必须返回非 nil error，绝不压缩为 false。
	if got, changed, err := PersistTurnWorkspaceCWD(ctx, store, "missing-session", "proj-b", "/tmp/wt-miss"); err == nil || changed || got.ID != "" {
		t.Fatalf("missing session must return persist error, got sum=%+v changed=%v err=%v", got, changed, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if got, changed, err := PersistTurnWorkspaceCWD(ctx, store, sum.ID, "proj-b", "/tmp/wt-closed"); err == nil || changed || got.ID != "" {
		t.Fatalf("closed store must return persist error, got sum=%+v changed=%v err=%v", got, changed, err)
	}
}

// TestPrepareTurnWorkspacePersistFailureAndRetryReusesWorktree 覆盖 A005：
// 工作树已建但目录写库失败时必须暴露错误且不伪造摘要，重试时从协调器与会话库重读并复用同一工作树完成落盘。
func TestPrepareTurnWorkspacePersistFailureAndRetryReusesWorktree(t *testing.T) {
	ctx := context.Background()
	repo := initSessionOpsGitRepo(t)
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "sessions.db")
	coord := wt.NewCoordinator(dataDir)

	store, err := session.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	sum, err := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-a005", CWD: repo})
	if err != nil {
		t.Fatal(err)
	}
	// 主动关闭会话库，模拟建树成功但目录写库失败。
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	sel := true
	req := wt.TurnWorkspaceRequest{
		SessionID:        sum.ID,
		ProjectID:        "proj-a005",
		ProjectRoot:      repo,
		FallbackCWD:      repo,
		IsNewSession:     true,
		WorktreeSelected: &sel,
	}
	firstRes, firstSum, firstErr := PrepareTurnWorkspace(ctx, coord, store, req)
	if firstErr == nil {
		t.Fatal("A005: expected visible persist error when session store write fails")
	}
	if firstSum != nil {
		t.Fatalf("A005: must not fabricate summary on persist failure, got %+v", firstSum)
	}
	if !firstRes.Created || firstRes.CWD == "" || firstRes.Record.Root == "" {
		t.Fatalf("A005: created worktree record must be preserved on persist failure, got %+v", firstRes)
	}
	if _, statErr := os.Stat(firstRes.Record.Root); statErr != nil {
		t.Fatalf("A005: created worktree directory must remain on disk: %v", statErr)
	}

	// 恢复会话库并带原请求重试：必须复用同一工作树目录与分支，不得重复建树，并成功将 CWD 落盘。
	reopened, err := session.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	retryRes, retrySum, retryErr := PrepareTurnWorkspace(ctx, coord, reopened, req)
	if retryErr != nil {
		t.Fatalf("A005: retry after store recovery must succeed, got err=%v", retryErr)
	}
	if retryRes.Created {
		t.Fatalf("A005: retry must reuse existing worktree instead of creating a second one: %+v", retryRes)
	}
	if retryRes.Record.Root != firstRes.Record.Root || retryRes.Record.Branch != firstRes.Record.Branch || retryRes.CWD != firstRes.CWD {
		t.Fatalf("A005: retry must reuse exact worktree: first=(root=%q branch=%q cwd=%q) retry=(root=%q branch=%q cwd=%q)",
			firstRes.Record.Root, firstRes.Record.Branch, firstRes.CWD,
			retryRes.Record.Root, retryRes.Record.Branch, retryRes.CWD)
	}
	if retrySum == nil || retrySum.CWD != firstRes.CWD {
		t.Fatalf("A005: retry must persist worktree CWD and return updated summary, got %+v", retrySum)
	}
	if persisted, gErr := reopened.Get(ctx, sum.ID); gErr != nil || persisted.CWD != firstRes.CWD {
		t.Fatalf("A005: reopened store must have persisted CWD %q, got %+v err=%v", firstRes.CWD, persisted, gErr)
	}
}

// TestAutoCleanArchivedWorktreesAbortsOnActiveQueryFailure 覆盖 A006：
// 模拟活跃会话查询失败（关闭会话库、空存储或取消上下文），自动清理绝不以空集误删仍在使用的干净工作树。
func TestAutoCleanArchivedWorktreesAbortsOnActiveQueryFailure(t *testing.T) {
	ctx := context.Background()
	repo := initSessionOpsGitRepo(t)
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "sessions.db")
	coord := wt.NewCoordinator(dataDir)
	if err := coord.SaveConfig(wt.Config{AutoClean: true, KeepLimit: 1}); err != nil {
		t.Fatal(err)
	}

	store, err := session.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	s1, err := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-a006", CWD: repo})
	if err != nil {
		t.Fatal(err)
	}
	s2, err := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-a006", CWD: repo})
	if err != nil {
		t.Fatal(err)
	}

	// 建立两个超出 KeepLimit=1 的活跃干净工作树：若误传空活跃集，AutoClean 会立即收回其中一个目录。
	sel := true
	res1, _, err := PrepareTurnWorkspace(ctx, coord, store, wt.TurnWorkspaceRequest{
		SessionID: s1.ID, ProjectID: "proj-a006", ProjectRoot: repo,
		FallbackCWD: repo, IsNewSession: true, WorktreeSelected: &sel,
	})
	if err != nil {
		t.Fatal(err)
	}
	res2, _, err := PrepareTurnWorkspace(ctx, coord, store, wt.TurnWorkspaceRequest{
		SessionID: s2.ID, ProjectID: "proj-a006", ProjectRoot: repo,
		FallbackCWD: repo, IsNewSession: true, WorktreeSelected: &sel,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. store 为 nil 时必须报错且不执行清理。
	if cleanRes, cErr := AutoCleanArchivedWorktrees(ctx, coord, nil); cErr == nil || len(cleanRes.CleanedSessionIDs) != 0 {
		t.Fatalf("A006: nil store must abort auto-clean, got res=%+v err=%v", cleanRes, cErr)
	}

	// 2. 会话库已关闭导致活跃会话查询失败时，必须返回错误且保留两棵工作树。
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if cleanRes, cErr := AutoCleanArchivedWorktrees(ctx, coord, store); cErr == nil || len(cleanRes.CleanedSessionIDs) != 0 {
		t.Fatalf("A006: store query failure must abort auto-clean, got res=%+v err=%v", cleanRes, cErr)
	}
	for _, root := range []string{res1.Record.Root, res2.Record.Root} {
		if _, statErr := os.Stat(root); statErr != nil {
			t.Fatalf("A006: worktree %q must not be cleaned when active query fails: %v", root, statErr)
		}
	}

	// 3. 对照验证：恢复会话库并归档 s1 后，正常自动清理确实收回 s1 且保留活跃的 s2。
	reopened, err := session.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if _, err := reopened.SetArchived(ctx, s1.ID, true); err != nil {
		t.Fatal(err)
	}
	cleanRes, err := AutoCleanArchivedWorktrees(ctx, coord, reopened)
	if err != nil || len(cleanRes.CleanedSessionIDs) != 1 || cleanRes.CleanedSessionIDs[0] != s1.ID {
		t.Fatalf("expected auto-clean to reclaim archived s1 only, got res=%+v err=%v", cleanRes, err)
	}
	if _, statErr := os.Stat(res2.Record.Root); statErr != nil {
		t.Fatalf("active worktree s2 must remain intact after auto-clean: %v", statErr)
	}
}
