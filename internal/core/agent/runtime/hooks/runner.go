// runner.go 实现钩子直接进程模式与 Shell 模式子进程启动、占位符替换、登录 Shell 环境注入与有界输出捕获。
package hooks

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"plume/internal/core/workspace/sandbox"
	"plume/internal/infra/redact"
)

// ExecRequest 描述单条钩子命令的底层进程执行参数。
type ExecRequest struct {
	Hook      HookDefinition
	Event     Event
	SessionID string
	WorkDir   string
	Stdin     []byte
	Timeout   time.Duration
}

// ExecResult 描述单条钩子命令执行完毕后的原始输出、退出码与耗时。
type ExecResult struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
	Duration time.Duration
	TimedOut bool
	Err      error
}

// CommandExecutor 抽象钩子子进程执行能力，默认由系统进程执行器实现，便于测试注入 mock。
type CommandExecutor interface {
	Execute(ctx context.Context, req ExecRequest) ExecResult
}

type osCommandExecutor struct{}

// DefaultExecutor 返回使用本机登录 Shell 环境与跨平台进程树隔离的标准钩子执行器。
func DefaultExecutor() CommandExecutor {
	return osCommandExecutor{}
}

const (
	defaultHookWaitDelay = 2 * time.Second
	minHookWaitDelay     = 20 * time.Millisecond
	maxQuitHookWaitDelay = 150 * time.Millisecond
	maxHookEnvProbeWait  = 500 * time.Millisecond
)

// computeHookEnvProbeBudget 限制冷启动登录 Shell 环境探测可占用的最大等待窗口，
// 防止首次无 TTY 探测（最高 5s）吃光短超时钩子的执行预算。
func computeHookEnvProbeBudget(ctx context.Context, hookTimeout time.Duration) time.Duration {
	budget := hookTimeout
	if dl, ok := ctx.Deadline(); ok {
		rem := time.Until(dl)
		if rem <= 0 {
			return 0
		}
		if budget <= 0 || rem < budget {
			budget = rem
		}
	}
	if budget <= 0 {
		return maxHookEnvProbeWait
	}
	probe := budget / 4
	if probe > maxHookEnvProbeWait {
		probe = maxHookEnvProbeWait
	}
	return probe
}

func computeHookWaitDelay(ctx context.Context, event Event, hookTimeout time.Duration) time.Duration {
	delay := defaultHookWaitDelay
	budget := hookTimeout
	if dl, ok := ctx.Deadline(); ok {
		rem := time.Until(dl)
		if rem <= 0 {
			return minHookWaitDelay
		}
		if budget <= 0 || rem < budget {
			budget = rem
		}
	}
	if event == EventSessionEnd {
		if delay > maxQuitHookWaitDelay {
			delay = maxQuitHookWaitDelay
		}
		if budget > 0 {
			if quarter := budget / 4; quarter < delay {
				delay = quarter
			}
		}
	} else if budget > 0 && budget < defaultHookWaitDelay {
		if quarter := budget / 4; quarter < delay {
			delay = quarter
		}
	}
	if delay < minHookWaitDelay {
		delay = minHookWaitDelay
	}
	if budget > 0 && delay > budget {
		delay = budget
	}
	if delay <= 0 {
		delay = minHookWaitDelay
	}
	return delay
}

// Execute 按请求超时与环境约束启动并等待外部钩子命令执行，汇总退出码与截断输出。
func (osCommandExecutor) Execute(ctx context.Context, req ExecRequest) ExecResult {
	started := time.Now()
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = req.Hook.EffectiveTimeout()
	}
	env := buildHookEnv(ctx, req, timeout)
	waitDelay := computeHookWaitDelay(ctx, req.Event, timeout)
	effectiveTimeout := timeout
	if dl, ok := ctx.Deadline(); ok {
		if rem := time.Until(dl); rem > 0 {
			// 为 cmd.WaitDelay 预留管道排空窗口，避免 Cancel + WaitDelay 叠加突破总预算。
			allowed := rem - waitDelay
			if allowed < minHookWaitDelay {
				allowed = rem / 2
			}
			if allowed > 0 && allowed < effectiveTimeout {
				effectiveTimeout = allowed
			}
		}
	}
	runCtx, cancel := context.WithTimeout(ctx, effectiveTimeout)
	defer cancel()

	cmd, cleanup, err := buildHookCommand(runCtx, req)
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		return ExecResult{
			ExitCode: -1,
			Duration: time.Since(started),
			Err:      err,
		}
	}

	if req.WorkDir != "" {
		cmd.Dir = req.WorkDir
	}
	cmd.Env = env
	cmd.Stdin = bytes.NewReader(req.Stdin)

	stdoutBuf := &limitedBuffer{limit: MaxHookOutputBytes}
	stderrBuf := &limitedBuffer{limit: MaxHookOutputBytes}
	cmd.Stdout = stdoutBuf
	cmd.Stderr = stderrBuf
	configureHookProcess(cmd, waitDelay)

	handle, err := startHookProcess(cmd)
	if err != nil {
		return ExecResult{
			ExitCode: -1,
			Duration: time.Since(started),
			Err:      fmt.Errorf("start hook command: %w", err),
		}
	}
	defer handle.Close()

	waitErr := cmd.Wait()
	dur := time.Since(started)

	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		return ExecResult{
			Stdout:   stdoutBuf.Bytes(),
			Stderr:   stderrBuf.Bytes(),
			ExitCode: -1,
			Duration: dur,
			TimedOut: true,
			Err:      fmt.Errorf("hook timed out after %s", timeout),
		}
	}
	if waitErr == nil {
		return ExecResult{
			Stdout:   stdoutBuf.Bytes(),
			Stderr:   stderrBuf.Bytes(),
			ExitCode: 0,
			Duration: dur,
		}
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		return ExecResult{
			Stdout:   stdoutBuf.Bytes(),
			Stderr:   stderrBuf.Bytes(),
			ExitCode: exitErr.ExitCode(),
			Duration: dur,
			Err:      waitErr,
		}
	}
	return ExecResult{
		Stdout:   stdoutBuf.Bytes(),
		Stderr:   stderrBuf.Bytes(),
		ExitCode: -1,
		Duration: dur,
		Err:      waitErr,
	}
}

func buildHookCommand(ctx context.Context, req ExecRequest) (*exec.Cmd, func(), error) {
	rawCmd := strings.TrimSpace(expandPlaceholders(req.Hook.Command, req.WorkDir, req.SessionID))
	if rawCmd == "" {
		return nil, nil, errors.New("hooks: empty hook command")
	}
	if req.Hook.EffectiveMode() == ModeProcess {
		args := make([]string, len(req.Hook.Args))
		for i, a := range req.Hook.Args {
			args[i] = expandPlaceholders(a, req.WorkDir, req.SessionID)
		}
		return exec.CommandContext(ctx, rawCmd, args...), nil, nil
	}

	spec := sandbox.ResolveShell(sandbox.ModeFullAccess, "")
	shellArgs, cleanup, err := sandbox.BuildShellArgs(spec, rawCmd)
	if err != nil {
		return nil, nil, fmt.Errorf("build hook shell args: %w", err)
	}
	return exec.CommandContext(ctx, spec.Path, shellArgs...), cleanup, nil
}

func buildHookEnv(ctx context.Context, req ExecRequest, hookTimeout time.Duration) []string {
	extra := map[string]string{
		"CLAUDE_PROJECT_DIR": req.WorkDir,
		"PLUME_PROJECT_DIR":  req.WorkDir,
		"CLAUDE_SESSION_ID":  req.SessionID,
		"PLUME_SESSION_ID":   req.SessionID,
		"CLAUDE_HOOK_EVENT":  string(req.Event),
		"PLUME_HOOK_EVENT":   string(req.Event),
	}
	for k, v := range req.Hook.Env {
		if strings.TrimSpace(k) != "" {
			extra[k] = expandPlaceholders(v, req.WorkDir, req.SessionID)
		}
	}
	// 因为首次登录 Shell 探测最长可能阻塞 5s，所以用有界子上下文隔离等待时间，保留主体预算给钩子命令本身。
	probeBudget := computeHookEnvProbeBudget(ctx, hookTimeout)
	probeCtx, cancel := context.WithTimeout(ctx, probeBudget)
	defer cancel()
	return sandbox.CommandEnvContext(probeCtx, extra)
}

func expandPlaceholders(raw, projectDir, sessionID string) string {
	if !strings.Contains(raw, "${") {
		return raw
	}
	replacer := strings.NewReplacer(
		"${CLAUDE_PROJECT_DIR}", projectDir,
		"${PLUME_PROJECT_DIR}", projectDir,
		"${CLAUDE_SESSION_ID}", sessionID,
		"${PLUME_SESSION_ID}", sessionID,
	)
	return replacer.Replace(raw)
}

// RedactedCommandDisplay 返回脱敏后的钩子命令展示文本（用于运行记录与诊断面板）。
func RedactedCommandDisplay(h HookDefinition) string {
	cmd := strings.TrimSpace(h.Command)
	if h.EffectiveMode() == ModeProcess && len(h.Args) > 0 {
		cmd = cmd + " " + strings.Join(h.Args, " ")
	}
	return redact.Text(cmd)
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

// Write 实现 io.Writer，在达到 limit 上限前写入内存缓冲并丢弃超出字节。
func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.limit <= 0 {
		return len(p), nil
	}
	remain := b.limit - b.buf.Len()
	if remain > 0 {
		if len(p) <= remain {
			_, _ = b.buf.Write(p)
		} else {
			_, _ = b.buf.Write(p[:remain])
		}
	}
	// 始终报告写入完整字节数，避免子进程因 SIGPIPE 提前异常退出。
	return len(p), nil
}

// Bytes 返回当前缓冲中已保留的字节切片视图。
func (b *limitedBuffer) Bytes() []byte {
	return b.buf.Bytes()
}
