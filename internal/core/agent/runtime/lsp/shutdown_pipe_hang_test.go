package lsp

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestShutdownBoundedWhenDetachedGrandchildHoldsPipes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("setsid grandchild pipe inheritance test is unix-specific")
	}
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
