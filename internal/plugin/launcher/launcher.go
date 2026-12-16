// launcher.go 实现跨平台外部插件子进程启动器：复核 staging 路径、净化注入类环境变量、管理 stdio 管道并交由平台层原子回收进程树。
package launcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	pluginhost "plume/internal/plugin/host"
)

const (
	envPlumePluginID         = "PLUME_PLUGIN_ID"
	envPlumePluginGeneration = "PLUME_PLUGIN_GENERATION"
	envPlumePluginDataDir    = "PLUME_PLUGIN_DATA_DIR"
	envPlumeTempDir          = "PLUME_TEMP_DIR"
)

var loopbackNoProxy = []string{"127.0.0.1", "localhost", "::1"}

type launchSpec struct {
	exePath string
	args    []string
	workDir string
	env     []string
}

// Launcher 为外部插件提供独立子进程启动器（实现 pluginhost.ProcessLauncher）。
// 启动前复核宿主私有只读 staging 常规非软链路径，剥离加载器/Shell 注入环境变量并补齐回环 NO_PROXY，
// 进程树回收由平台实现（Unix 单进程组 / Windows Job Object）原子兜底。
type Launcher struct {
	// BaseEnv 可选提供基础环境变量采集函数（如桌面 GUI 启动时注入预热的登录 Shell 环境）；
	// 为空或返回空切片时回退 os.Environ，所有输出仍强制经过 buildEnv 净化。
	BaseEnv func(context.Context) []string
}

// New 构造面向当前操作系统的外部插件独立子进程启动器。
func New() pluginhost.ProcessLauncher {
	return &Launcher{}
}

// Available 报告当前平台是否具备外部插件进程启动与进程树回收原语。
func (l *Launcher) Available() bool {
	return l != nil && platformAvailable()
}

// Launch 复核 staging 产物与目录边界后拉起外部插件独立子进程，返回支持整棵进程树回收的 pluginhost.Child。
func (l *Launcher) Launch(ctx context.Context, img pluginhost.VerifiedImage, policy pluginhost.LaunchPolicy) (pluginhost.Child, error) {
	if !l.Available() {
		return nil, pluginapi.NewError(pluginapi.CodeProcessExited, "plugin process launcher is unavailable")
	}
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}

	stagedReal, tempReal, err := validateImageAndPolicy(img, policy)
	if err != nil {
		return nil, err
	}
	nodeReal, dataReal, err := resolveNodeAndDataPaths(img, policy)
	if err != nil {
		return nil, err
	}
	exePath, args, err := buildCommand(img, policy, stagedReal, nodeReal)
	if err != nil {
		return nil, err
	}

	var baseEnv []string
	if l.BaseEnv != nil {
		envCtx := ctx
		if envCtx == nil {
			envCtx = context.Background()
		}
		baseEnv = l.BaseEnv(envCtx)
	}
	if len(baseEnv) == 0 {
		baseEnv = os.Environ()
	}

	spec := launchSpec{
		exePath: exePath,
		args:    args,
		workDir: tempReal,
		env:     buildEnv(baseEnv, img, policy, tempReal, dataReal, runtime.GOOS == "windows"),
	}
	child, err := launchProcess(ctx, spec)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		var perr *pluginapi.Error
		if errors.As(err, &perr) {
			return nil, perr
		}
		return nil, pluginapi.NewError(pluginapi.CodeProcessExited, fmt.Sprintf("launch plugin process: %v", err))
	}
	return child, nil
}

func validateImageAndPolicy(img pluginhost.VerifiedImage, policy pluginhost.LaunchPolicy) (stagedReal, tempReal string, err error) {
	if strings.TrimSpace(img.StagedPath) == "" || !filepath.IsAbs(img.StagedPath) {
		return "", "", pluginapi.NewError(pluginapi.CodeUntrusted, "staged binary path must be absolute")
	}
	if hasControlChar(img.StagedPath) {
		return "", "", pluginapi.NewError(pluginapi.CodeUntrusted, "staged binary path contains control characters")
	}
	info, err := os.Lstat(img.StagedPath)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return "", "", pluginapi.NewError(pluginapi.CodeUntrusted, "staged binary must be a regular non-symlink file")
	}
	stagedReal, err = filepath.EvalSymlinks(img.StagedPath)
	if err != nil || hasControlChar(stagedReal) {
		return "", "", pluginapi.NewError(pluginapi.CodeUntrusted, "failed to resolve staged binary path")
	}

	if strings.TrimSpace(policy.TempDir) == "" || !filepath.IsAbs(policy.TempDir) || hasControlChar(policy.TempDir) {
		return "", "", pluginapi.NewError(pluginapi.CodeProcessExited, "plugin temp dir is invalid")
	}
	if err := os.MkdirAll(policy.TempDir, 0o700); err != nil {
		return "", "", pluginapi.NewError(pluginapi.CodeProcessExited, fmt.Sprintf("create plugin temp dir: %v", err))
	}
	tempInfo, err := os.Lstat(policy.TempDir)
	if err != nil || !tempInfo.IsDir() || tempInfo.Mode()&os.ModeSymlink != 0 {
		return "", "", pluginapi.NewError(pluginapi.CodeProcessExited, "plugin temp dir must be a real non-symlink directory")
	}
	tempReal, err = filepath.EvalSymlinks(policy.TempDir)
	if err != nil || hasControlChar(tempReal) {
		return "", "", pluginapi.NewError(pluginapi.CodeProcessExited, "failed to resolve plugin temp dir")
	}
	return stagedReal, tempReal, nil
}

func resolveNodeAndDataPaths(img pluginhost.VerifiedImage, policy pluginhost.LaunchPolicy) (nodeReal, dataReal string, err error) {
	rt := resolveRuntime(img, policy)
	if rt == pluginapi.RuntimeNode {
		nodePath := strings.TrimSpace(policy.NodeBinaryPath)
		if nodePath == "" || !filepath.IsAbs(nodePath) || hasControlChar(nodePath) {
			return "", "", pluginapi.NewError(pluginapi.CodeProcessExited, "managed node runtime path is missing or invalid")
		}
		info, lerr := os.Lstat(nodePath)
		if lerr != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return "", "", pluginapi.NewError(pluginapi.CodeProcessExited, "managed node runtime must be a regular non-symlink binary")
		}
		nodeReal, err = filepath.EvalSymlinks(nodePath)
		if err != nil || hasControlChar(nodeReal) {
			return "", "", pluginapi.NewError(pluginapi.CodeProcessExited, "failed to resolve managed node runtime path")
		}
	}
	if rawData := strings.TrimSpace(policy.PluginDataDir); rawData != "" {
		if !filepath.IsAbs(rawData) || hasControlChar(rawData) {
			return "", "", pluginapi.NewError(pluginapi.CodeProcessExited, "plugin data dir must be an absolute path")
		}
		if mkErr := os.MkdirAll(rawData, 0o700); mkErr != nil {
			return "", "", pluginapi.NewError(pluginapi.CodeProcessExited, fmt.Sprintf("create plugin data dir: %v", mkErr))
		}
		dInfo, dErr := os.Lstat(rawData)
		if dErr != nil || !dInfo.IsDir() || dInfo.Mode()&os.ModeSymlink != 0 {
			return "", "", pluginapi.NewError(pluginapi.CodeProcessExited, "plugin data dir must be a real non-symlink directory")
		}
		dataReal, err = filepath.EvalSymlinks(rawData)
		if err != nil || hasControlChar(dataReal) {
			return "", "", pluginapi.NewError(pluginapi.CodeProcessExited, "failed to resolve plugin data dir")
		}
	}
	return nodeReal, dataReal, nil
}

func hasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func resolveRuntime(img pluginhost.VerifiedImage, policy pluginhost.LaunchPolicy) pluginapi.RuntimeKind {
	if policy.Runtime != "" {
		return policy.Runtime
	}
	if img.Runtime != "" {
		return img.Runtime
	}
	return pluginapi.RuntimeNativeBin
}

func buildCommand(
	img pluginhost.VerifiedImage,
	policy pluginhost.LaunchPolicy,
	stagedReal, nodeReal string,
) (exePath string, args []string, err error) {
	rt := resolveRuntime(img, policy)
	switch rt {
	case pluginapi.RuntimeNativeBin:
		if strings.TrimSpace(stagedReal) == "" {
			return "", nil, pluginapi.NewError(pluginapi.CodeUntrusted, "staged binary path is empty")
		}
		return stagedReal, nil, nil
	case pluginapi.RuntimeNode:
		if strings.TrimSpace(nodeReal) == "" {
			return "", nil, pluginapi.NewError(pluginapi.CodeProcessExited, "managed node runtime path is empty")
		}
		if strings.TrimSpace(stagedReal) == "" {
			return "", nil, pluginapi.NewError(pluginapi.CodeUntrusted, "staged node script path is empty")
		}
		return nodeReal, []string{stagedReal}, nil
	default:
		return "", nil, pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("unsupported plugin runtime %q", rt))
	}
}

// buildEnv 在继承用户常规环境的基础上强制剥离注入类环境变量、合并硬化 NO_PROXY（删除小写 no_proxy），
// 并由宿主权威写入 PLUME_PLUGIN_ID、PLUME_PLUGIN_GENERATION、PLUME_PLUGIN_DATA_DIR、PLUME_TEMP_DIR 与 PLUME_LOCALE。
func buildEnv(
	baseEnv []string,
	img pluginhost.VerifiedImage,
	policy pluginhost.LaunchPolicy,
	tempReal, dataReal string,
	caseInsensitive bool,
) []string {
	envMap := make(map[string]string, len(baseEnv)+8)
	var noProxyValues []string

	for _, kv := range baseEnv {
		if strings.ContainsRune(kv, '\x00') {
			continue
		}
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" || strings.TrimSpace(k) != k || hasControlChar(k) {
			continue
		}
		upper := strings.ToUpper(k)
		if isStrippedEnvKey(upper) || isManagedPlumeEnvKey(upper) {
			continue
		}
		if upper == "NO_PROXY" {
			noProxyValues = append(noProxyValues, v)
			continue
		}
		setEnvKey(envMap, k, v, caseInsensitive)
	}

	setEnvKey(envMap, "NO_PROXY", mergeNoProxy(noProxyValues), caseInsensitive)

	pluginID := strings.TrimSpace(policy.PluginID)
	if pluginID == "" {
		pluginID = strings.TrimSpace(img.PluginID)
	}
	generation := strings.TrimSpace(policy.Generation)
	if generation == "" {
		generation = strings.TrimSpace(img.Generation)
	}
	setEnvKey(envMap, envPlumePluginID, pluginID, caseInsensitive)
	if generation != "" {
		setEnvKey(envMap, envPlumePluginGeneration, generation, caseInsensitive)
	}
	setEnvKey(envMap, envPlumeTempDir, tempReal, caseInsensitive)
	if dataReal != "" {
		setEnvKey(envMap, envPlumePluginDataDir, dataReal, caseInsensitive)
	}
	setEnvKey(envMap, pluginapi.EnvPluginLocale, pluginapi.NormalizeLocale(policy.Locale), caseInsensitive)

	keys := make([]string, 0, len(envMap))
	for k := range envMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+envMap[k])
	}
	return out
}

func isStrippedEnvKey(upper string) bool {
	if strings.HasPrefix(upper, "DYLD_") ||
		strings.HasPrefix(upper, "LD_") ||
		strings.HasPrefix(upper, "BASH_FUNC_") {
		return true
	}
	switch upper {
	case "NODE_OPTIONS", "BASH_ENV", "ENV", "IFS",
		"PROMPT_COMMAND", "CDPATH", "ZDOTDIR",
		"PYTHONSTARTUP", "RUBYOPT", "PERL5OPT":
		return true
	default:
		return false
	}
}

func isManagedPlumeEnvKey(upper string) bool {
	switch upper {
	case envPlumePluginID, envPlumePluginGeneration, envPlumePluginDataDir, envPlumeTempDir, pluginapi.EnvPluginLocale:
		return true
	default:
		return false
	}
}

func mergeNoProxy(rawValues []string) string {
	seen := make(map[string]struct{}, 8)
	items := make([]string, 0, 8)
	add := func(entry string) {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			return
		}
		norm := strings.ToLower(trimmed)
		if _, dup := seen[norm]; !dup {
			seen[norm] = struct{}{}
			items = append(items, trimmed)
		}
	}
	for _, raw := range rawValues {
		for _, part := range strings.Split(raw, ",") {
			add(part)
		}
	}
	for _, host := range loopbackNoProxy {
		add(host)
	}
	return strings.Join(items, ",")
}

func setEnvKey(env map[string]string, key, val string, caseInsensitive bool) {
	if caseInsensitive {
		for existing := range env {
			if existing != key && strings.EqualFold(existing, key) {
				delete(env, existing)
			}
		}
	}
	env[key] = val
}

type pipeChild struct {
	cmd    *exec.Cmd
	pid    int
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr io.ReadCloser

	killFn  func() error
	closeFn func()

	waitOnce sync.Once
	waitErr  error
}

func (c *pipeChild) PID() int              { return c.pid }
func (c *pipeChild) Stdin() io.WriteCloser { return c.stdin }
func (c *pipeChild) Stdout() io.ReadCloser { return c.stdout }
func (c *pipeChild) Stderr() io.ReadCloser { return c.stderr }

func (c *pipeChild) Kill() error {
	if c.killFn != nil {
		return c.killFn()
	}
	if c.cmd != nil && c.cmd.Process != nil {
		return c.cmd.Process.Kill()
	}
	return nil
}

func (c *pipeChild) Wait() error {
	c.waitOnce.Do(func() {
		if c.cmd != nil {
			c.waitErr = c.cmd.Wait()
		}
		if c.closeFn != nil {
			c.closeFn()
		}
	})
	return c.waitErr
}

func startWithPipes(cmd *exec.Cmd, killFn func(pid int) error, afterStart func(pid int) error, closeFn func()) (*pipeChild, error) {
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		// 创建 stdout 管道失败时回收已建 stdin 管道句柄。
		_ = stdinR.Close()
		_ = stdinW.Close()
		return nil, err
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		// 创建 stderr 管道失败时回收已建管道句柄。
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		return nil, err
	}
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW

	if err := cmd.Start(); err != nil {
		// 子进程启动失败时回收全部管道句柄。
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		_ = stderrR.Close()
		_ = stderrW.Close()
		return nil, err
	}
	// 父进程仅保留对端句柄，关闭已交接给子进程的管道端。
	_ = stdinR.Close()
	_ = stdoutW.Close()
	_ = stderrW.Close()

	pid := cmd.Process.Pid
	if afterStart != nil {
		if err := afterStart(pid); err != nil {
			// afterStart 失败时强杀整棵进程树并等待退出，清理阶段忽略已退出错误。
			if killFn != nil {
				_ = killFn(pid)
			}
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			_ = cmd.Wait()
			_ = stdinW.Close()
			_ = stdoutR.Close()
			_ = stderrR.Close()
			if closeFn != nil {
				closeFn()
			}
			return nil, err
		}
	}

	return &pipeChild{
		cmd:    cmd,
		pid:    pid,
		stdin:  stdinW,
		stdout: stdoutR,
		stderr: stderrR,
		killFn: func() error {
			if killFn != nil {
				return killFn(pid)
			}
			return cmd.Process.Kill()
		},
		closeFn: closeFn,
	}, nil
}
