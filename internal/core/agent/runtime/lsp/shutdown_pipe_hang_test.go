//go:build unix

// shutdown_pipe_hang_test.go 验证脱离进程组的 Unix 孙进程持有 stdout/stderr 管道时 LSP 关停仍在预算内返回。
package lsp

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestShutdownBoundedWhenDetachedGrandchildHoldsPipes(t *testing.T) {
	ws := setupTSFixture(t)
	cases := []struct {
		name  string
		redir string
	}{
		{name: "stdout_held", redir: "2>/dev/null"},
		{name: "stderr_held", redir: "1>/dev/null"},
		{name: "both_held", redir: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
			t.Cleanup(func() {
				raw, err := os.ReadFile(pidFile)
				if err != nil {
					return
				}
				if gpid, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && gpid > 0 {
					_ = syscall.Kill(gpid, syscall.SIGKILL)
				}
			})
			// 使用 python3 os.setsid 派生脱离原进程组的孙进程，刻意继承父进程指定标准输出/错误管道。
			pyCode := "import os, subprocess, sys; " +
				"p = subprocess.Popen(['sleep', '30'], start_new_session=True, stdin=subprocess.DEVNULL); " +
				"f = open(sys.argv[1], 'w'); f.write(str(p.pid)); f.flush(); f.close(); " +
				"os.execvp('sleep', ['sleep', '30'])"
			shCmd := "python3 -c \"" + pyCode + "\" \"" + pidFile + "\" " + tc.redir
			mgr := NewManager(Options{
				StartupTimeout:  300 * time.Millisecond,
				ShutdownTimeout: 120 * time.Millisecond,
				ServerOverrides: map[Language]ServerSpec{
					LangTypeScript: {
						Name:     "mock-setsid-" + tc.name,
						Language: LangTypeScript,
						Command:  "/bin/sh",
						Args:     []string{"-c", shCmd},
					},
				},
			})

			// 故意不等待 LSP ready（触发启动失败或直接拿入池进程），只需等待孙进程写入 pidFile。
			go func() {
				_, _ = mgr.Acquire(context.Background(), ws, LangTypeScript)
			}()
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				if raw, err := os.ReadFile(pidFile); err == nil && strings.TrimSpace(string(raw)) != "" {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			if raw, err := os.ReadFile(pidFile); err != nil || strings.TrimSpace(string(raw)) == "" {
				t.Fatalf("grandchild did not start in time: err=%v", err)
			}

			done := make(chan error, 1)
			start := time.Now()
			go func() {
				done <- mgr.CloseAll(context.Background())
			}()
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("CloseAll returned error: %v", err)
				}
				if elapsed := time.Since(start); elapsed > 3*time.Second {
					t.Fatalf("CloseAll took too long with detached grandchild: %v", elapsed)
				}
			case <-time.After(3 * time.Second):
				t.Fatalf("CloseAll hung >3s while detached grandchild held pipe (%s)", tc.name)
			}
		})
	}
}

func TestShutdownWithExpiredContextStillReapsProcess(t *testing.T) {
	ws := setupTSFixture(t)
	exited := make(chan struct{}, 1)
	spec := ServerSpec{
		Name:     "mock-expired-ctx",
		Language: LangTypeScript,
		Command:  "/bin/sh",
		Args:     []string{"-c", "sleep 30"},
	}
	client, err := startClient(
		context.Background(),
		ws,
		spec,
		time.Now,
		120*time.Millisecond,
		300*time.Millisecond,
		nil,
		func(*Client) {
			select {
			case exited <- struct{}{}:
			default:
			}
		},
	)
	if err != nil {
		t.Fatalf("startClient failed: %v", err)
	}

	expiredCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := client.Shutdown(expiredCtx); err != nil {
		t.Fatalf("Shutdown returned error: %v", err)
	}

	// Shutdown 返回后必须已完成 waitProcess 进程回收与 onExit，而非因外层 ctx 已取消 0ms 逃逸。
	select {
	case <-client.doneCh:
	default:
		t.Fatal("Shutdown returned before waitProcess closed doneCh on expired context")
	}
	select {
	case <-exited:
	default:
		t.Fatal("Shutdown returned before onExit callback completed on expired context")
	}
}
