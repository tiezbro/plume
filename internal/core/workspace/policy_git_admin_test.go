package workspace

import (
	"path/filepath"
	"testing"
)

func TestGitAdminConfigWritePathsRequireHumanApproval(t *testing.T) {
	ws := t.TempDir()
	cases := []string{
		filepath.Join(ws, ".git", "config"),
		filepath.Join(ws, ".git", "config.worktree"),
		filepath.Join(ws, ".git", "hooks", "pre-commit"),
		filepath.Join(ws, ".git", "modules", "sub", "config"),
		filepath.Join(ws, ".git", "modules", "sub", "config.worktree"),
		filepath.Join(ws, ".git", "modules", "sub", "hooks", "post-checkout"),
		filepath.Join(ws, ".git", "worktrees", "wt1", "config"),
		filepath.Join(ws, ".git", "worktrees", "wt1", "config.worktree"),
		filepath.Join(ws, ".git", "worktrees", "wt1", "hooks", "pre-commit"),
	}
	for _, p := range cases {
		if !IsPersistenceOrCredWritePath(p) {
			t.Errorf("expected IsPersistenceOrCredWritePath(%q) = true", p)
		}
	}
	// 普通工作区代码文件不应误报。
	normal := []string{
		filepath.Join(ws, "config"),
		filepath.Join(ws, "internal", "config.go"),
		filepath.Join(ws, ".github", "workflows", "ci.yml"),
	}
	for _, p := range normal {
		if IsPersistenceOrCredWritePath(p) {
			t.Errorf("expected IsPersistenceOrCredWritePath(%q) = false", p)
		}
	}
}
