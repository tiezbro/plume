// Package sandbox 为 agent 执行 shell 命令提供跨平台文件系统沙箱与环境消毒约束：
// - macOS：Seatbelt（SBPL）profile + `sandbox-exec`（fail-closed）与独立进程组强杀；
// - Windows：纯 Go 零 cgo 受限令牌（WRITE_RESTRICTED + SE_GROUP_LOGON_ID + 能力 SID + 私有临时目录）与 Job Object 进程树回收；
// - 全平台：登录 Shell 环境采集消毒、安静环境变量注入、PLUME_SHELL 覆盖与按档位切 PowerShell / Git Bash。
package sandbox

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"plume/internal/core/workspace"
	"plume/internal/infra/locales"
)

// Mode 控制受限命令能写多少文件系统。
type Mode string

// ModeReadOnly、ModeWorkspaceWrite 与 ModeFullAccess 定义命令沙箱允许的文件系统写入级别。
const (
	ModeReadOnly       Mode = "read-only"
	ModeWorkspaceWrite Mode = "workspace-write"
	ModeFullAccess     Mode = "danger-full-access"
)

// Policy 描述一次命令执行要套用的沙箱策略。
type Policy struct {
	Mode              Mode
	WorkspaceRoot     string
	ScratchDirs       []string // 同脉会话临时目录（workspace-write 下允许写入）
	DataDir           string   // Plume 数据目录（workspace-write 下强制只读，除 ScratchDirs 外禁写）
	AnnouncedShell    string   // 可选：会话声明的 Shell（提权时保持一致）
	ChatWorkspace     bool     // 当前工作区是否为散聊惰性临时工作区
	ChatWorkspaceRoot string   // 已校验的聊天工作区根目录
}

// PreparedCmd 封装已就绪的沙箱命令及其清理回调（释放临时 .ps1 脚本与 Windows 令牌句柄）。
type PreparedCmd struct {
	Cmd     *exec.Cmd
	Shell   ShellSpec
	cleanup func()
}

// Cleanup 释放本次命令准备阶段创建的临时脚本或系统句柄，可重复调用。
func (p *PreparedCmd) Cleanup() {
	if p != nil && p.cleanup != nil {
		fn := p.cleanup
		p.cleanup = nil
		fn()
	}
}

// RunningProc 表示已启动的受控子进程（Unix 独立进程组 / Windows Job Object），支持长跑后台任务与强制终止。
type RunningProc struct {
	cmd      *exec.Cmd
	handle   *procHandle
	cleanup  func()
	waitOnce sync.Once
	waitErr  error
}

// PID 返回子进程 ID（未启动或句柄失效时返回 0）。
func (r *RunningProc) PID() int {
	if r == nil || r.cmd == nil || r.cmd.Process == nil {
		return 0
	}
	return r.cmd.Process.Pid
}

// Wait 等待子进程退出并自动释放沙箱句柄与临时脚本（幂等可重入）。
func (r *RunningProc) Wait() error {
	if r == nil {
		return nil
	}
	r.waitOnce.Do(func() {
		if r.cmd != nil {
			r.waitErr = r.cmd.Wait()
		}
		if r.handle != nil {
			r.handle.Close()
		}
		if r.cleanup != nil {
			r.cleanup()
		}
	})
	return r.waitErr
}

// Kill 终止子进程树；force=false 尝试温和终止（Unix SIGTERM），force=true 强杀整个进程树。
func (r *RunningProc) Kill(force bool) error {
	if r == nil || r.cmd == nil {
		return nil
	}
	if r.handle != nil {
		return r.handle.Kill(r.cmd, force)
	}
	if r.cmd.Process != nil {
		return r.cmd.Process.Kill()
	}
	return nil
}

// Start 非阻塞启动受管子进程，返回可随时查 PID、软/硬终止及 Wait 回收的 RunningProc。
func (p *PreparedCmd) Start() (*RunningProc, error) {
	if p == nil || p.Cmd == nil {
		return nil, nil
	}
	h, err := startWithProcessTree(p.Cmd)
	if err != nil {
		p.Cleanup()
		return nil, err
	}
	cleanup := p.cleanup
	p.cleanup = nil
	return &RunningProc{
		cmd:     p.Cmd,
		handle:  h,
		cleanup: cleanup,
	}, nil
}

// Run 执行受管子进程（在 Windows 上自动绑定 Job Object 确保子孙进程树完整回收），结束后自动清理资源。
func (p *PreparedCmd) Run() error {
	if p == nil || p.Cmd == nil {
		return nil
	}
	rp, err := p.Start()
	if err != nil {
		return err
	}
	return rp.Wait()
}

type unavailableError struct{}

// Error 实现 error 接口，按当前语言环境返回沙箱不可用提示文案。
func (unavailableError) Error() string { return locales.SandboxUnavailable() }

// ErrUnavailable 表示当前平台或环境无法兑现所请求的沙箱约束（fail-closed）。
var ErrUnavailable error = unavailableError{}

// handsOff 拒绝可能替子进程在沙箱外执行写入的系统守护进程（对齐旧版 policy.ts）。
const handsOff = `(deny mach-lookup` +
	` (global-name "com.apple.coreservices.launchservicesd")` +
	` (global-name "com.apple.coreservices.quarantine-resolver")` +
	` (global-name-prefix "com.apple.lsd.")` +
	` (global-name "com.apple.cfprefsd.daemon")` +
	` (global-name "com.apple.cfprefsd.agent"))`

// WritableRoots 返回 workspace-write 模式允许写入且规范化去重后的根目录列表（含工作区、同脉 ScratchDirs 与临时目录）。
func WritableRoots(policy Policy) []string {
	if policy.Mode != ModeWorkspaceWrite {
		return nil
	}
	candidates := make([]string, 0, 3+len(policy.ScratchDirs))
	candidates = append(candidates, policy.WorkspaceRoot, "/tmp", os.TempDir())
	candidates = append(candidates, policy.ScratchDirs...)
	seen := map[string]bool{}
	var canonical []string
	for _, raw := range candidates {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		c := workspace.Canonical(raw)
		if !seen[c] {
			seen[c] = true
			canonical = append(canonical, c)
		}
	}
	var roots []string
	for _, root := range canonical {
		nested := false
		for _, other := range canonical {
			if other != root && workspace.WithinOrIs(other, root) {
				nested = true
				break
			}
		}
		if !nested {
			roots = append(roots, root)
		}
	}
	return roots
}

func sbplString(path string) string {
	escaped := strings.ReplaceAll(path, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	return `"` + escaped + `"`
}

// SeatbeltProfile 生成对应的 macOS SBPL profile 字符串。
func SeatbeltProfile(policy Policy) string {
	forms := []string{"(version 1)", "(allow default)"}
	if policy.Mode != ModeFullAccess {
		forms = append(forms,
			"(deny file-write*)",
			fmt.Sprintf("(allow file-write* (literal %s))", sbplString("/dev/null")),
		)
		if roots := WritableRoots(policy); len(roots) > 0 {
			parts := make([]string, len(roots))
			for i, root := range roots {
				parts[i] = fmt.Sprintf("(subpath %s)", sbplString(root))
			}
			forms = append(forms, fmt.Sprintf("(allow file-write* %s)", strings.Join(parts, " ")))
			// 后置保护规则（SBPL 最后匹配原则）：即使工作区设为 $HOME 或包含数据目录，仍禁止覆写 DataDir 与主目录敏感凭据区。
			var denyParts []string
			if strings.TrimSpace(policy.DataDir) != "" {
				denyParts = append(denyParts, fmt.Sprintf("(subpath %s)", sbplString(workspace.Canonical(policy.DataDir))))
			}
			if strings.TrimSpace(policy.WorkspaceRoot) != "" {
				wsCanon := workspace.Canonical(policy.WorkspaceRoot)
				denyParts = append(denyParts,
					fmt.Sprintf("(literal %s)", sbplString(filepath.Join(wsCanon, ".git", "config"))),
					fmt.Sprintf("(literal %s)", sbplString(filepath.Join(wsCanon, ".git", "config.worktree"))),
					fmt.Sprintf("(subpath %s)", sbplString(filepath.Join(wsCanon, ".git", "hooks"))),
				)
			}
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				hc := workspace.Canonical(home)
				protected := workspace.HostProtectedPaths()
				for _, sub := range protected.SandboxDenyHomeDirs() {
					denyParts = append(denyParts, fmt.Sprintf("(subpath %s)", sbplString(filepath.Join(hc, sub))))
				}
				for _, file := range protected.SandboxDenyHomeFiles() {
					denyParts = append(denyParts, fmt.Sprintf("(literal %s)", sbplString(filepath.Join(hc, file))))
				}
			}
			if len(denyParts) > 0 {
				forms = append(forms, fmt.Sprintf("(deny file-write* %s)", strings.Join(denyParts, " ")))
			}
			// DataDir 内的当前会话 ScratchDirs 在保护后重新放行。
			if strings.TrimSpace(policy.DataDir) != "" && len(policy.ScratchDirs) > 0 {
				var scratchParts []string
				for _, sd := range policy.ScratchDirs {
					if strings.TrimSpace(sd) != "" && workspace.WithinOrIs(policy.DataDir, sd) {
						scratchParts = append(scratchParts, fmt.Sprintf("(subpath %s)", sbplString(workspace.Canonical(sd))))
					}
				}
				if len(scratchParts) > 0 {
					forms = append(forms, fmt.Sprintf("(allow file-write* %s)", strings.Join(scratchParts, " ")))
				}
			}
		}
		forms = append(forms, handsOff)
	}
	return strings.Join(forms, " ")
}

// SeatbeltArgs 返回传给 `sandbox-exec` 的参数前缀（["-p", profile]）。
func SeatbeltArgs(policy Policy) []string {
	return []string{"-p", SeatbeltProfile(policy)}
}

var (
	probeOnce      sync.Once
	seatbeltUsable bool
	seatbeltPath   string
)

// ProbeSeatbelt 探测本机 `sandbox-exec` 是否真正可用（结果按进程缓存）。
func ProbeSeatbelt() (execPath string, ok bool) {
	probeOnce.Do(func() {
		if runtime.GOOS != "darwin" {
			return
		}
		bin := "/usr/bin/sandbox-exec"
		if _, err := os.Stat(bin); err != nil {
			if found, err := exec.LookPath("sandbox-exec"); err == nil {
				bin = found
			} else {
				return
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		args := append(SeatbeltArgs(Policy{Mode: ModeReadOnly}), "/usr/bin/true")
		if err := exec.CommandContext(ctx, bin, args...).Run(); err == nil {
			seatbeltUsable = true
			seatbeltPath = bin
		}
	})
	return seatbeltPath, seatbeltUsable
}

// PrepareCommand 按沙箱策略、消毒环境与跨平台 Shell 解析构造可执行对象，推荐调用方使用其 Run() 或 defer Cleanup()。
func PrepareCommand(ctx context.Context, policy Policy, command, cwd string) (*PreparedCmd, error) {
	effectiveCWD := strings.TrimSpace(cwd)
	if policy.ChatWorkspace && effectiveCWD != "" {
		if policy.Mode != ModeReadOnly {
			if err := workspace.EnsureChatWorkspacePath(effectiveCWD, policy.ChatWorkspaceRoot, policy.DataDir); err != nil {
				return nil, err
			}
		} else if info, statErr := os.Stat(effectiveCWD); statErr != nil || !info.IsDir() {
			effectiveCWD = os.TempDir()
		}
	} else if effectiveCWD != "" {
		if info, statErr := os.Stat(effectiveCWD); statErr != nil || !info.IsDir() {
			effectiveCWD = os.TempDir()
		}
	}
	spec := ResolveShell(policy.Mode, policy.AnnouncedShell)
	shellArgs, shellCleanup, err := BuildShellArgs(spec, command)
	if err != nil {
		return nil, err
	}
	cmd, extraEnv, platCleanup, err := buildPlatformCommand(ctx, policy, spec, shellArgs)
	if err != nil {
		if shellCleanup != nil {
			shellCleanup()
		}
		return nil, err
	}
	if effectiveCWD != "" {
		cmd.Dir = filepath.Clean(effectiveCWD)
	} else if wd, werr := os.Getwd(); werr == nil && workspace.IsFilesystemRoot(wd) {
		cmd.Dir = os.TempDir()
	}
	cmd.Stdin = nil // 强制不继承父进程标准输入（os/exec 自动绑定 DevNull）
	cmd.Env = CommandEnv(extraEnv)
	configureProcessGroup(cmd)
	return &PreparedCmd{
		Cmd:   cmd,
		Shell: spec,
		cleanup: func() {
			if platCleanup != nil {
				platCleanup()
			}
			if shellCleanup != nil {
				shellCleanup()
			}
		},
	}, nil
}

// LooksDenied 精准判断命令报错输出是否像是被沙箱拦截（排除 SSH 公钥认证失败等误报）。
func LooksDenied(output string) bool {
	lower := strings.ToLower(output)
	if strings.Contains(lower, "permission denied (publickey") ||
		strings.Contains(lower, "permission denied (password") {
		return false
	}
	for _, needle := range []string{
		"operation not permitted",
		"read-only file system",
		"lsopenurlswithrole",
		"_lsopenstuffcalllocal",
		"klsexecutableincorrectformat",
		"could not connect to cfprefsd",
		"could not write domain",
		"unauthorizedaccessexception",
		"access is denied",
		"access to the path",
		"拒绝访问",
		"win32 error 5",
		"couldn't create signal pipe",
		"erofs",
		"eperm",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}
