// runner.go 实现项目脚本环境变量构建、终端派发与工作树初始化同步屏障（WorktreeInitRunner，含 cmd.exe 明确报错）。
package scripts

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"strings"

	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/infra/locales"
)

// StopOnArchiveTag 标记勾选「归档会话时停止」的项目脚本所启动的独立终端标签。
const StopOnArchiveTag = "script-stop-on-archive"

// SetupBarState 描述工作树初始化同步屏障期间输入框上方等待条的实时状态。
type SetupBarState struct {
	Active     bool
	SessionID  string
	ScriptName string
	TabID      string
}

// WorktreeInitRequest 描述新工作树创建完成后需要执行的初始化脚本请求。
type WorktreeInitRequest struct {
	SessionID    string
	ProjectID    string
	ProjectRoot  string
	WorktreePath string
}

// WorktreeInitOutcome 返回工作树初始化屏障的执行结果（含退出码、是否阻塞等待与需展示的通知级别/文本）。
type WorktreeInitOutcome struct {
	Started   bool
	Waited    bool
	TabID     string
	ExitCode  int
	HasCode   bool
	NoticeLvl string // "" | "warning" | "error"
	NoticeMsg string
}

// WorktreeInitRunner 定义 P5 预留、P8 Worktree 自动接入的工作树初始化同步屏障契约。
type WorktreeInitRunner interface {
	RunWorktreeInit(ctx context.Context, req WorktreeInitRequest, onState func(SetupBarState)) (WorktreeInitOutcome, error)
}

// BuildScriptEnv 按规范构建项目脚本环境变量：
// 始终注入 PLUME_PROJECT_ROOT；当 cwd 与 projectRoot 规范路径不一致时额外注入 PLUME_WORKTREE_PATH。
func BuildScriptEnv(projectRoot, cwd string) map[string]string {
	env := map[string]string{}
	root := filepath.Clean(strings.TrimSpace(projectRoot))
	if root != "" && root != "." {
		env["PLUME_PROJECT_ROOT"] = root
	}
	work := filepath.Clean(strings.TrimSpace(cwd))
	if work != "" && work != "." && root != "" && !sameDirPath(root, work) {
		env["PLUME_WORKTREE_PATH"] = work
	}
	return env
}

// RunScript 将单条项目脚本派发到终端执行器（按 StopOnArchive 控制空闲复用与归档自动关闭标签）。
func RunScript(ctx context.Context, exec bgjobs.TerminalExecutor, sessionID, projectRoot, cwd string, script ProjectScript, reveal bool) (bgjobs.TerminalRunResult, error) {
	if exec == nil {
		return bgjobs.TerminalRunResult{}, errors.New("terminal executor unavailable")
	}
	opts := bgjobs.TerminalRunOptions{
		SessionID: sessionID,
		CWD:       cwd,
		Command:   script.Command,
		Env:       BuildScriptEnv(projectRoot, cwd),
		Title:     script.Name,
		ReuseIdle: !script.StopOnArchive,
		Reveal:    reveal,
	}
	if script.StopOnArchive {
		opts.Tag = StopOnArchiveTag
	}
	return exec.Run(ctx, opts)
}

// DefaultWorktreeInitRunner 是基于 Store 与 TerminalExecutor 的工作树初始化同步屏障标准实现。
type DefaultWorktreeInitRunner struct {
	Store    *Store
	Executor bgjobs.TerminalExecutor
}

// RunWorktreeInit 在工作树建好后启动声明了 RunOnWorktreeCreate 的脚本：
// - WaitForSetup=false：后台终端启动即返（不阻塞首轮）；
// - WaitForSetup=true：阻塞等待退出码哨兵，期间经 onState 驱动输入框上方等待条，结束必清等待条；
// - 遇 cmd.exe 不支持 waitForExit 时透传 bgjobs.ErrCmdExeWaitUnsupported 明确报错。
func (r *DefaultWorktreeInitRunner) RunWorktreeInit(ctx context.Context, req WorktreeInitRequest, onState func(SetupBarState)) (WorktreeInitOutcome, error) {
	if r == nil || r.Store == nil || r.Executor == nil {
		return WorktreeInitOutcome{}, nil
	}
	script, ok := r.Store.WorktreeInitScript(req.ProjectID)
	if !ok {
		return WorktreeInitOutcome{}, nil
	}

	opts := bgjobs.TerminalRunOptions{
		SessionID:   req.SessionID,
		CWD:         req.WorktreePath,
		Command:     script.Command,
		Env:         BuildScriptEnv(req.ProjectRoot, req.WorktreePath),
		Title:       script.Name,
		ReuseIdle:   false,
		Reveal:      false,
		WaitForExit: script.WaitForSetup,
	}
	if script.StopOnArchive {
		opts.Tag = StopOnArchiveTag
	}

	res, err := r.Executor.Run(ctx, opts)
	if err != nil {
		return WorktreeInitOutcome{}, err
	}
	if !script.WaitForSetup {
		return WorktreeInitOutcome{Started: true, TabID: res.TabID}, nil
	}

	if onState != nil {
		onState(SetupBarState{
			Active:     true,
			SessionID:  req.SessionID,
			ScriptName: script.Name,
			TabID:      res.TabID,
		})
		defer onState(SetupBarState{Active: false, SessionID: req.SessionID})
	}

	out := WorktreeInitOutcome{Started: true, Waited: true, TabID: res.TabID}
	if res.Completion == nil {
		out.NoticeLvl = "error"
		out.NoticeMsg = locales.ScriptsSetupMissingCode(script.Name)
		return out, errors.New(out.NoticeMsg)
	}
	select {
	case done := <-res.Completion:
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		out.ExitCode, out.HasCode = done.ExitCode, done.HasCode
		switch {
		case done.Err != nil:
			out.NoticeMsg = locales.ScriptsSetupFailed(script.Name, done.Err.Error())
		case !done.HasCode:
			out.NoticeMsg = locales.ScriptsSetupMissingCode(script.Name)
		case done.ExitCode != 0:
			out.NoticeMsg = locales.ScriptsSetupExitError(script.Name, done.ExitCode)
		default:
			return out, nil
		}
		out.NoticeLvl = "error"
		return out, locales.Wrap(out.NoticeMsg, done.Err)
	case <-ctx.Done():
		return out, ctx.Err()
	}
}

func sameDirPath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}
