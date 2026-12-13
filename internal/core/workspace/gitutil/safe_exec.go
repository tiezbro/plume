// safe_exec.go 实现 Git 只读自动刷新与写操作命令的安全隔离执行，阻断恶意仓库 .git/config 中的钩子与外部过滤器注入。
package gitutil

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"plume/internal/infra/locales"
	"plume/internal/infra/platform"
)

const (
	// maxGitConfigListBytes 限制 git config --list 最大输出体量，防止恶意超长配置 DoS；超限 fail-closed 阻断执行。
	maxGitConfigListBytes = 2 * 1024 * 1024
)

// runGitSafe 以强隔离配置运行只读 Git 命令（用于自动刷新、状态检查、分支查询与 Diff 读取）。
func runGitSafe(ctx context.Context, dir string, args ...string) (string, error) {
	return runGitSafeLimited(ctx, dir, 0, args...)
}

// RunSafeReadLimited 以强隔离配置运行只读 Git 命令并限制输出大小（供 filechanges 等同域包复用，防恶意仓库 config 注入）。
func RunSafeReadLimited(ctx context.Context, dir string, maxStdout int64, args ...string) (string, error) {
	return runGitSafeLimited(ctx, dir, maxStdout, args...)
}

// runGitSafeLimited 以强隔离配置运行只读 Git 命令，并可选限制标准输出上限。
func runGitSafeLimited(ctx context.Context, dir string, maxStdout int64, args ...string) (string, error) {
	prefix := append([]string{"--no-pager"}, safeReadConfigArgs...)
	dyn, err := dynamicDriverDisableArgs(ctx, dir)
	if err != nil {
		return "", err
	}
	prefix = append(prefix, dyn...)
	return runGitExec(ctx, dir, maxStdout, true, prefix, args...)
}

// runGitMutation 执行用户显式触发的写操作 Git 命令（暂存/提交/切分支等）。
func runGitMutation(ctx context.Context, dir string, args ...string) (string, error) {
	prefix := []string{"-c", "core.quotepath=false", "-c", "gc.auto=0"}
	return runGitExec(ctx, dir, 0, false, prefix, args...)
}

// runGitWorktreeMutation 以完整安全隔离配置执行 worktree 与临时分支写操作，
// 防止不可信仓库内的 .git/hooks、diff/gpg/ssh/lfs 外部程序或自定义驱动在建/删/清理 worktree 期间逃逸执行任意代码。
func runGitWorktreeMutation(ctx context.Context, dir string, args ...string) (string, error) {
	prefix := append([]string{"--no-pager"}, safeReadConfigArgs...)
	dyn, err := dynamicDriverDisableArgs(ctx, dir)
	if err != nil {
		return "", err
	}
	prefix = append(prefix, dyn...)
	return runGitExec(ctx, dir, 0, true, prefix, args...)
}

// runGitFetchSafe 以完整 0-click 防护配置与环境变量隔离执行远端 fetch（供 Fetch/SilentFetch 与 RunWorktreeFetchSafe 复用）。
func runGitFetchSafe(ctx context.Context, dir string, timeout time.Duration) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New(locales.GitErrEmptyDir())
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if len(remoteNames(ctx, dir)) == 0 {
		return nil
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	prefix := append([]string{"--no-pager"}, safeFetchConfigArgs...)
	dyn, err := dynamicDriverDisableArgsForFetch(runCtx, dir)
	if err != nil {
		return err
	}
	prefix = append(prefix, dyn...)
	_, err = runGitExecWithTimeout(runCtx, dir, 0, true, prefix, "fetch", "--prune")
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return context.Canceled
		}
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return context.DeadlineExceeded
		}
		return err
	}
	return nil
}

// DeleteWorktreeBranch 使用强隔离配置强制删除指定本地分支（用于 worktree 建仓回滚回收临时分支）。
func DeleteWorktreeBranch(ctx context.Context, repoCWD, branchName string) error {
	branch := strings.TrimSpace(branchName)
	if branch == "" || !IsValidBranchName(branch) {
		return fmt.Errorf("%w: %q", ErrInvalidWorktreeBranch, branchName)
	}
	repoRoot, err := resolveRepoRoot(ctx, repoCWD)
	if err != nil {
		return err
	}
	_, err = runGitWorktreeMutation(ctx, repoRoot, "branch", "-D", "--", branch)
	return err
}

func runGitExec(ctx context.Context, dir string, maxStdout int64, strictRead bool, prefix []string, args ...string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", errors.New(locales.GitErrEmptyDir())
	}
	runCtx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	return runGitExecWithTimeout(runCtx, dir, maxStdout, strictRead, prefix, args...)
}

func runGitExecWithTimeout(runCtx context.Context, dir string, maxStdout int64, strictRead bool, prefix []string, args ...string) (string, error) {
	out, err := runGitExecKeepOutput(runCtx, dir, maxStdout, strictRead, prefix, args...)
	if err != nil {
		return "", err
	}
	return out, nil
}

// runGitExecKeepOutput 执行 git 并在进程非零退出时保留已收集的 stdout（供 merge-tree --write-tree 冲突解析使用）。
func runGitExecKeepOutput(runCtx context.Context, dir string, maxStdout int64, strictRead bool, prefix []string, args ...string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", errors.New(locales.GitErrEmptyDir())
	}
	fullArgs := append(prefix, args...)
	cmd := exec.CommandContext(runCtx, "git", fullArgs...)
	platform.ConfigureProcessGroup(cmd)
	cmd.Dir = dir
	cmd.Env = cleanGitEnv(strictRead)
	var out bytes.Buffer
	var stderr bytes.Buffer
	if maxStdout > 0 {
		cmd.Stdout = &limitedBuffer{buf: &out, limit: maxStdout}
	} else {
		cmd.Stdout = &out
	}
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return out.String(), fmt.Errorf("%s", msg)
	}
	if maxStdout > 0 && int64(out.Len()) > maxStdout {
		return "", fmt.Errorf("file diff exceeds %d MiB limit", maxStdout/(1<<20))
	}
	return out.String(), nil
}

// cleanGitEnv 清洗宿主环境里的仓库绑定与高危执行 GIT_* 变量，保留 SSH_AUTH_SOCK 等认证环境，并固定英文 locale 与非交互模式。
func cleanGitEnv(strictRead bool) []string {
	base := CleanEnv(os.Environ())
	env := make([]string, 0, len(base)+6)
	for _, kv := range base {
		key, _, _ := strings.Cut(kv, "=")
		upperKey := strings.ToUpper(key)
		if _, blocked := dangerousExecEnvKeys[upperKey]; blocked {
			continue
		}
		if strictRead && strings.HasPrefix(upperKey, "GIT_") {
			continue
		}
		if upperKey == "LC_ALL" || upperKey == "LANG" {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "GIT_TERMINAL_PROMPT=0", "LC_ALL=C", "LANG=C")
	if strictRead {
		env = append(env, "GIT_NO_LAZY_FETCH=1")
	}
	return env
}

type limitedBuffer struct {
	buf   *bytes.Buffer
	limit int64
}

// Write 实现 io.Writer，在达到 limit+1 字节前将子进程输出写入内存缓冲，超限字节静默丢弃并上报全部写入成功。
func (l *limitedBuffer) Write(p []byte) (int, error) {
	if remain := l.limit + 1 - int64(l.buf.Len()); remain > 0 {
		n := min(int64(len(p)), remain)
		l.buf.Write(p[:n])
	}
	return len(p), nil
}
