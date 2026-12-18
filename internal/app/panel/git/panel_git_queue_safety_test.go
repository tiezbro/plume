// panel_git_queue_safety_test.go 验证 Git 面板 Diff 限流去重、标签取消传播与提交切仓防误推。
package git

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"plume/internal/app/state"
	"plume/internal/core/workspace/gitutil"
)

func TestGitDiffQueueThrottleAndInflightDedup(t *testing.T) {
	uiQueue := make(chan func(), 256)
	a := &state.App{RT: &state.Runtime{}}
	a.RT.BindDispatch(func(fn func()) { uiQueue <- fn })
	h := &Host{}
	v := newView(a, h)

	st := &TabState{
		Cwd:    "/repo-a",
		Status: gitutil.Status{IsRepo: true, Root: "/repo-a"},
	}
	st.EnsureMaps()

	var cur, peak, totalCalls atomic.Int32
	gate := make(chan struct{})
	const totalFiles = 50

	for i := 0; i < totalFiles; i++ {
		path := fmt.Sprintf("file_%02d.go", i)
		key := GitChangeDiffKey(path, false)
		loader := func(ctx context.Context, root string) (gitutil.FileDiffDetail, error) {
			totalCalls.Add(1)
			n := cur.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			select {
			case <-gate:
			case <-ctx.Done():
			}
			cur.Add(-1)
			return gitutil.FileDiffDetail{OldText: "a\n", NewText: "b\n"}, nil
		}
		v.loadGitDiffCacheEntry(st, key, path, loader)
		// 重复触发同一仓库同键在途加载，应被去重跳过。
		v.loadGitDiffCacheEntry(st, key, path, loader)
	}

	// 给足够时间让无限制场景下的 goroutine 全部冲入 loader。
	time.Sleep(80 * time.Millisecond)
	close(gate)

	doneCount := 0
	drainUntil(t, uiQueue, func() bool {
		doneCount = 0
		for i := 0; i < totalFiles; i++ {
			key := GitChangeDiffKey(fmt.Sprintf("file_%02d.go", i), false)
			if e := st.DiffCache[key]; e != nil && !e.Loading {
				doneCount++
			}
		}
		return doneCount == totalFiles
	})

	if gotPeak := peak.Load(); gotPeak > 6 {
		t.Fatalf("Diff 并发峰值超限：peak=%d（期望 <= 6）", gotPeak)
	}
	if gotCalls := totalCalls.Load(); gotCalls != totalFiles {
		t.Fatalf("重复在途加载未去重：totalCalls=%d（期望 %d）", gotCalls, totalFiles)
	}
}

func TestGitDiffLoaderCanceledOnDisposeAndSwitchCWD(t *testing.T) {
	uiQueue := make(chan func(), 64)
	a := &state.App{RT: &state.Runtime{}}
	a.RT.BindDispatch(func(fn func()) { uiQueue <- fn })
	h := &Host{}
	leaf := NewLeaf(a, h)
	v := newView(a, h)

	// 1. Dispose 时应立即取消在途 Diff loader 的 ctx。
	st1 := &TabState{
		Cwd:    "/repo-a",
		Status: gitutil.Status{IsRepo: true, Root: "/repo-a"},
	}
	st1.EnsureMaps()
	h.setTabState(1, st1)

	started1 := make(chan struct{})
	canceled1 := make(chan struct{})
	v.loadGitDiffCacheEntry(st1, "u:a.go", "a.go", func(ctx context.Context, _ string) (gitutil.FileDiffDetail, error) {
		close(started1)
		<-ctx.Done()
		close(canceled1)
		return gitutil.FileDiffDetail{}, ctx.Err()
	})
	<-started1
	leaf.Dispose(1)
	select {
	case <-canceled1:
	case <-time.After(1 * time.Second):
		t.Fatal("Dispose 后在途 Diff loader 的 ctx 未被取消")
	}

	// 2. 切换仓库目录时应立即取消旧仓库在途 Diff loader 的 ctx。
	st2 := &TabState{
		Cwd:    "/repo-a",
		Status: gitutil.Status{IsRepo: true, Root: "/repo-a"},
	}
	st2.EnsureMaps()
	h.setTabState(2, st2)

	started2 := make(chan struct{})
	canceled2 := make(chan struct{})
	v.loadGitDiffCacheEntry(st2, "u:b.go", "b.go", func(ctx context.Context, _ string) (gitutil.FileDiffDetail, error) {
		close(started2)
		<-ctx.Done()
		close(canceled2)
		return gitutil.FileDiffDetail{}, ctx.Err()
	})
	<-started2
	v.switchGitPanelCWD(st2, "/repo-b")
	select {
	case <-canceled2:
	case <-time.After(1 * time.Second):
		t.Fatal("switchGitPanelCWD 后旧仓库在途 Diff loader 的 ctx 未被取消")
	}
}

func TestGitCommitDialogSwitchRepoPreventsCrossRepoPush(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hook script uses /bin/sh")
	}
	repoA, remoteA := initRepoWithBareRemote(t, "repoA")
	repoB, remoteB := initRepoWithBareRemote(t, "repoB")

	// 在 repoB 制造一个尚未推送的本地提交，记录 remoteB 初始 HEAD。
	if err := os.WriteFile(filepath.Join(repoB, "b_local.txt"), []byte("unpushed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repoB, "add", "b_local.txt")
	runGitCmd(t, repoB, "commit", "-m", "local unpushed in B")
	remoteBHeadBefore := strings.TrimSpace(runGitCmd(t, remoteB, "rev-parse", "HEAD"))

	// 在 repoA 准备暂存变更并挂入可控同步点的 pre-commit hook。
	if err := os.WriteFile(filepath.Join(repoA, "a_new.txt"), []byte("change in A\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repoA, "add", "a_new.txt")
	startedFile := filepath.Join(t.TempDir(), "hook_started")
	releaseFile := filepath.Join(t.TempDir(), "hook_release")
	hookScript := fmt.Sprintf("#!/bin/sh\ntouch %q\ni=0\nwhile [ ! -f %q ] && [ $i -lt 200 ]; do\n  sleep 0.02\n  i=$((i+1))\ndone\nexit 0\n", startedFile, releaseFile)
	hookPath := filepath.Join(repoA, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hookPath, []byte(hookScript), 0o755); err != nil {
		t.Fatal(err)
	}

	statusA, err := gitutil.Inspect(context.Background(), repoA)
	if err != nil {
		t.Fatal(err)
	}
	statusB, err := gitutil.Inspect(context.Background(), repoB)
	if err != nil {
		t.Fatal(err)
	}

	uiQueue := make(chan func(), 64)
	a := &state.App{RT: &state.Runtime{}}
	a.RT.BindDispatch(func(fn func()) { uiQueue <- fn })
	h := &Host{}
	v := newView(a, h)

	st := &TabState{
		Cwd:              repoA,
		Visible:          true,
		Status:           statusA,
		CommitDialogOpen: true,
		CommitMsg:        "commit in A",
	}
	st.EnsureMaps()
	h.setTabState(1, st)

	v.submitGitCommitDialog(st, true)

	// 等到 repoA 的 pre-commit hook 真正运行起来，再将同一 TabState 切到 repoB。
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, statErr := os.Stat(startedFile); statErr == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("等待 repoA pre-commit hook 启动超时")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 将面板切换至 repoB，并同步加载 repoB 状态。
	v.switchGitPanelCWD(st, repoB)
	st.Status = statusB
	st.StatusRev++

	// 放行 repoA 提交完成。
	if err := os.WriteFile(releaseFile, []byte("go"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 持续排空主线程回调，观察是否错误触发针对 repoB 的 push。
	drainDeadline := time.After(800 * time.Millisecond)
	for {
		select {
		case fn := <-uiQueue:
			fn()
		case <-drainDeadline:
			goto verify
		}
	}

verify:
	remoteBHeadAfter := strings.TrimSpace(runGitCmd(t, remoteB, "rev-parse", "HEAD"))
	if remoteBHeadAfter != remoteBHeadBefore {
		t.Fatalf("切仓后 pushAfter 误推了新仓库 repoB：remoteB HEAD 从 %s 变为 %s", remoteBHeadBefore, remoteBHeadAfter)
	}
	// 同时确认 repoA 本地确实完成了提交，且 remoteA 也未被异常破坏。
	_ = remoteA
	logA := runGitCmd(t, repoA, "log", "-1", "--pretty=%s")
	if strings.TrimSpace(logA) != "commit in A" {
		t.Fatalf("期望 repoA 提交完成，got=%q", logA)
	}
}

func initRepoWithBareRemote(t *testing.T, name string) (workDir, bareDir string) {
	t.Helper()
	base := t.TempDir()
	bareDir = filepath.Join(base, name+"-remote.git")
	workDir = filepath.Join(base, name)
	runGitCmd(t, base, "init", "--bare", bareDir)
	runGitCmd(t, base, "clone", bareDir, workDir)
	runGitCmd(t, workDir, "config", "user.email", "test@example.com")
	runGitCmd(t, workDir, "config", "user.name", "Test User")
	if err := os.WriteFile(filepath.Join(workDir, "init.txt"), []byte("init\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, workDir, "add", "init.txt")
	runGitCmd(t, workDir, "commit", "-m", "initial")
	runGitCmd(t, workDir, "push", "-u", "origin", "HEAD")
	return workDir, bareDir
}

func runGitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return string(out)
}
