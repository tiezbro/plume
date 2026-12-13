// worktree_workspace_test.go 覆盖 sessionops.PrepareTurnWorkspace 与 PersistTurnWorkspaceCWD：
// 验证建树成功、初始化脚本失败不吞错、取消返回 context.Canceled、建树失败不回落主仓以及已有会话断联恢复。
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

	// 1. 新会话勾选建树：成功创建独立工作树并由 PersistTurnWorkspaceCWD 落盘到会话库。
	sel := true
	initCalled := false
	res, err := PrepareTurnWorkspace(ctx, coord, wt.TurnWorkspaceRequest{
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
	updated, ok := PersistTurnWorkspaceCWD(ctx, store, sum.ID, "proj-1", res.CWD)
	if !ok || updated.CWD != res.CWD {
		t.Fatalf("PersistTurnWorkspaceCWD failed: ok=%v updated=%+v", ok, updated)
	}

	// 2. 已有会话工作树被移除后再次发送：自动原处检出恢复。
	if err := os.RemoveAll(res.Record.Root); err != nil {
		t.Fatal(err)
	}
	runSessionOpsGit(t, repo, "worktree", "prune")
	restored, err := PrepareTurnWorkspace(ctx, coord, wt.TurnWorkspaceRequest{
		SessionID:    sum.ID,
		ProjectID:    "proj-1",
		ProjectRoot:  repo,
		FallbackCWD:  res.CWD,
		IsNewSession: false,
	})
	if err != nil || !restored.Restored || restored.CWD == "" {
		t.Fatalf("expected detached worktree auto-restore, got res=%+v err=%v", restored, err)
	}
	if _, statErr := os.Stat(restored.CWD); statErr != nil {
		t.Fatalf("restored worktree dir must exist: %v", statErr)
	}
}

func TestPrepareTurnWorkspaceNeverSwallowsErrorsOrCancel(t *testing.T) {
	repo := initSessionOpsGitRepo(t)
	coord := wt.NewCoordinator(t.TempDir())

	// 1. 已取消上下文必须明确返回 context.Canceled。
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	sel := true
	if _, err := PrepareTurnWorkspace(canceledCtx, coord, wt.TurnWorkspaceRequest{
		SessionID: "s-cancel", ProjectID: "proj-1", ProjectRoot: repo,
		FallbackCWD: repo, IsNewSession: true, WorktreeSelected: &sel,
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled context must return context.Canceled, got %v", err)
	}

	// 2. 初始化脚本失败必须原样返回非 nil 错误（同时保留已建工作树 CWD）。
	wantInitErr := errors.New("setup script exited 1")
	res, err := PrepareTurnWorkspace(context.Background(), coord, wt.TurnWorkspaceRequest{
		SessionID: "s-init-fail", ProjectID: "proj-1", ProjectRoot: repo,
		FallbackCWD: repo, IsNewSession: true, WorktreeSelected: &sel,
		RunInit: func(_ context.Context, _, _ string) error { return wantInitErr },
	})
	if !errors.Is(err, wantInitErr) || !res.Created || res.CWD == "" {
		t.Fatalf("init failure must propagate error and keep created CWD, got res=%+v err=%v", res, err)
	}

	// 3. 建树本身失败（例如空仓无 HEAD 提交）必须返回非 nil 错误且绝不静默回落主仓。
	emptyRepo := t.TempDir()
	runSessionOpsGit(t, emptyRepo, "init", "-b", "main")
	failRes, failErr := PrepareTurnWorkspace(context.Background(), coord, wt.TurnWorkspaceRequest{
		SessionID: "s-create-fail", ProjectID: "proj-2", ProjectRoot: emptyRepo,
		FallbackCWD: emptyRepo, IsNewSession: true, WorktreeSelected: &sel,
	})
	if failErr == nil || failRes.Created {
		t.Fatalf("create failure must return non-nil error without fallback, got res=%+v err=%v", failRes, failErr)
	}

	// 4. coord 为 nil 时安全回退到 FallbackCWD 且返回 nil。
	nilRes, nilErr := PrepareTurnWorkspace(context.Background(), nil, wt.TurnWorkspaceRequest{FallbackCWD: repo})
	if nilErr != nil || nilRes.CWD != repo {
		t.Fatalf("nil coordinator should return fallbackCWD, got res=%+v err=%v", nilRes, nilErr)
	}
}
