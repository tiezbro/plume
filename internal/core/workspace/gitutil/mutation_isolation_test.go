package gitutil

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestRunGitMutationDisablesFSMonitor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fsmonitor probe is unix-specific")
	}
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	run("init")
	run("config", "user.name", "Test")
	run("config", "user.email", "test@example.com")

	marker := filepath.Join(t.TempDir(), "fsmonitor-triggered")
	script := filepath.Join(t.TempDir(), "fsmon.sh")
	body := "#!/bin/sh\ntouch " + marker + "\nprintf '\\0'\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	run("config", "core.fsmonitor", script)

	target := filepath.Join(repo, "hello.txt")
	if err := os.WriteFile(target, []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runGitMutation(context.Background(), repo, "add", "hello.txt"); err != nil {
		t.Fatalf("runGitMutation add failed: %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("runGitMutation executed core.fsmonitor script %q", script)
	}
}
