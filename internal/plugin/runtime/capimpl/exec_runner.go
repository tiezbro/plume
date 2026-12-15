// exec_runner.go 封装沙箱子进程执行、工作目录边界校验、安全命令行拼装、环境变量过滤、有界输出缓冲与人工答复解码。
package capimpl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/core/workspace/sandbox"
	"plume/internal/plugin/host/capgate"
)

const (
	defaultExecTimeout  = 30 * time.Second
	minExecTimeout      = 50 * time.Millisecond
	maxExecTimeout      = 10 * time.Minute
	maxExecCaptureBytes = 256 * 1024
)

var forbiddenPluginEnvKeys = map[string]bool{
	"LD_PRELOAD":            true,
	"LD_LIBRARY_PATH":       true,
	"DYLD_INSERT_LIBRARIES": true,
	"DYLD_LIBRARY_PATH":     true,
	"DYLD_FRAMEWORK_PATH":   true,
	"BASH_ENV":              true,
	"ENV":                   true,
	"ZDOTDIR":               true,
}

func (r *Router) runSandboxedCommand(
	ctx context.Context,
	tc *agent.ToolContext,
	reqSessionID string,
	policy sandbox.Policy,
	fullCmd, cwd string,
	in execRequest,
) (json.RawMessage, error) {
	timeout := clampExecTimeout(in.TimeoutMs)
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	prep, err := sandbox.PrepareCommand(runCtx, policy, fullCmd, cwd)
	if err != nil {
		if errors.Is(err, sandbox.ErrUnavailable) {
			return nil, pluginapi.NewError(pluginapi.CodeIsolationUnavailable, err.Error())
		}
		return nil, pluginapi.NewError(pluginapi.CodeHandlerError, "prepare command failed: "+err.Error())
	}
	if len(in.Env) > 0 {
		prep.Cmd.Env = appendPluginEnv(prep.Cmd.Env, in.Env)
	}

	var cmdObs *filechanges.CommandObserver
	if in.RecordChanges && tc.FileChanges != nil {
		obs, obsErr := tc.FileChanges.BeginCommandObservation(ctx, firstNonEmpty(tc.SessionID, reqSessionID), cwd, policy.DataDir)
		if obsErr != nil {
			prep.Cleanup()
			return nil, pluginapi.NewError(pluginapi.CodeBusy, obsErr.Error())
		}
		cmdObs = obs
	}

	stdoutBuf := &boundedBuffer{limit: maxExecCaptureBytes}
	stderrBuf := &boundedBuffer{limit: maxExecCaptureBytes}
	prep.Cmd.Stdout = stdoutBuf
	prep.Cmd.Stderr = stderrBuf

	proc, err := prep.Start()
	if err != nil {
		if cmdObs != nil {
			_ = cmdObs.Finish(context.WithoutCancel(ctx))
		}
		if errors.Is(err, sandbox.ErrUnavailable) {
			return nil, pluginapi.NewError(pluginapi.CodeIsolationUnavailable, err.Error())
		}
		return nil, pluginapi.NewError(pluginapi.CodeHandlerError, "start command failed: "+err.Error())
	}

	waitCh := make(chan error, 1)
	go func() { waitCh <- proc.Wait() }()

	var runErr error
	timedOut := false
	select {
	case runErr = <-waitCh:
	case <-runCtx.Done():
		_ = proc.Kill(true)
		runErr = <-waitCh
		if ctx.Err() != nil {
			if cmdObs != nil {
				_ = cmdObs.Finish(context.WithoutCancel(ctx))
			}
			return nil, capgate.ContextError(ctx)
		}
		timedOut = true
	}

	if cmdObs != nil {
		_ = cmdObs.Finish(context.WithoutCancel(ctx))
	}

	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}
	return marshalJSON(execResult{
		ExitCode: exitCode,
		Stdout:   stdoutBuf.String(),
		Stderr:   stderrBuf.String(),
		TimedOut: timedOut,
	})
}

func normalizeHumanOptions(raw json.RawMessage) (json.RawMessage, int, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, 0, false
	}
	var strOpts []string
	if json.Unmarshal(trimmed, &strOpts) == nil {
		type askOpt struct {
			Label string `json:"label"`
		}
		opts := make([]askOpt, 0, len(strOpts))
		for _, s := range strOpts {
			if lbl := strings.TrimSpace(s); lbl != "" {
				opts = append(opts, askOpt{Label: lbl})
			}
		}
		if encoded, err := json.Marshal(opts); err == nil {
			return encoded, len(opts), true
		}
		return raw, len(opts), false
	}
	var objOpts []struct {
		Label string `json:"label"`
	}
	if json.Unmarshal(trimmed, &objOpts) == nil {
		count := 0
		for _, opt := range objOpts {
			if strings.TrimSpace(opt.Label) != "" {
				count++
			}
		}
		return raw, count, false
	}
	var rawList []json.RawMessage
	if json.Unmarshal(trimmed, &rawList) == nil {
		return raw, len(rawList), false
	}
	return raw, 0, false
}

func applyHumanPayloadReply(out *humanRespResult, raw json.RawMessage) {
	var obj struct {
		Answer   any  `json:"answer"`
		Skipped  bool `json:"skipped"`
		Declined bool `json:"declined"`
		Expired  bool `json:"expired"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		if obj.Skipped {
			out.Skipped = true
		}
		if obj.Declined {
			out.Declined = true
		}
		if obj.Expired {
			out.Expired = true
		}
		if out.Skipped || out.Declined || out.Expired {
			return
		}
		switch v := obj.Answer.(type) {
		case string:
			out.Answer = v
			if v != "" {
				out.Answers = []string{v}
			}
			return
		case []any:
			parts := make([]string, 0, len(v))
			for _, elem := range v {
				if s, ok := elem.(string); ok {
					parts = append(parts, s)
				}
			}
			if len(parts) > 0 {
				out.Answers = parts
				out.Answer = strings.Join(parts, ", ")
			}
			return
		}
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		out.Answer = str
		if str != "" {
			out.Answers = []string{str}
		}
		return
	}
	if !out.Declined && !out.Expired && !out.Skipped {
		out.Answer = string(raw)
	}
}

func resolveExecCWD(scope workspace.Scope, rawCWD string, allowOutside bool) (string, error) {
	trimmed := strings.TrimSpace(rawCWD)
	if trimmed == "" {
		return scope.CWD, nil
	}
	if _, escaped := workspace.CheckSymlinkWriteEscape(scope, trimmed); escaped && !allowOutside {
		return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "exec cwd symlink escapes workspace")
	}
	abs := workspace.ExpandAndAbs(scope.CWD, trimmed)
	if !allowOutside && scope.CWD != "" && !workspace.WithinOrIs(scope.CWD, abs) && !workspace.IsScratchPath(scope.ScratchDirs, abs) {
		return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "exec cwd is outside workspace boundary")
	}
	return abs, nil
}

func buildShellCommand(command string, args []string) string {
	cmd := strings.TrimSpace(command)
	if cmd == "" {
		return ""
	}
	if len(args) == 0 {
		return cmd
	}
	parts := make([]string, 0, 1+len(args))
	parts = append(parts, quoteShellToken(cmd))
	for _, a := range args {
		parts = append(parts, quoteShellToken(a))
	}
	return strings.Join(parts, " ")
}

func quoteShellToken(tok string) string {
	if tok == "" {
		return "''"
	}
	safe := true
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '_' || c == '-' || c == '.' || c == '/' || c == ':' || c == '@') {
			safe = false
			break
		}
	}
	if safe {
		return tok
	}
	if runtime.GOOS == "windows" {
		return "'" + strings.ReplaceAll(tok, "'", "''") + "'"
	}
	return "'" + strings.ReplaceAll(tok, "'", `'\''`) + "'"
}

func clampExecTimeout(ms int) time.Duration {
	if ms <= 0 {
		return defaultExecTimeout
	}
	d := time.Duration(ms) * time.Millisecond
	if d < minExecTimeout {
		return minExecTimeout
	}
	if d > maxExecTimeout {
		return maxExecTimeout
	}
	return d
}

func appendPluginEnv(base []string, extra map[string]string) []string {
	out := append([]string(nil), base...)
	for k, v := range extra {
		key := strings.TrimSpace(k)
		if key == "" || strings.ContainsAny(key, "=\x00") || strings.ContainsRune(v, '\x00') {
			continue
		}
		if forbiddenPluginEnvKeys[strings.ToUpper(key)] {
			continue
		}
		out = append(out, key+"="+v)
	}
	return out
}

func mapApproveError(ctx context.Context, err error) error {
	if ctx != nil && ctx.Err() != nil {
		return capgate.ContextError(ctx)
	}
	// 审批卡内置 5 分钟超时通过包装 context.DeadlineExceeded 回传；必须映射为 CodeDeadlineExceeded，
	// 避免退化成 CodeHandlerError 后被 ACP 插件误转成 reject_once。
	if errors.Is(err, context.DeadlineExceeded) {
		return pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "approval timed out: "+err.Error())
	}
	if errors.Is(err, context.Canceled) {
		return pluginapi.NewError(pluginapi.CodeCancelled, "approval cancelled: "+err.Error())
	}
	return pluginapi.NewError(pluginapi.CodeHandlerError, "approval failed: "+err.Error())
}

type boundedBuffer struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	if rem := b.limit - b.buf.Len(); rem > 0 {
		if len(p) > rem {
			b.buf.Write(p[:rem])
		} else {
			b.buf.Write(p)
		}
	}
	b.mu.Unlock()
	return len(p), nil
}

func (b *boundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
