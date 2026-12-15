// direct.go 实现面向官方签名或本地完整指纹批准插件的可信直跑启动器（DirectLauncher），
// 仅执行宿主私有只读 staging 产物、净化注入类环境变量并补齐回环 NO_PROXY，交由平台层原子回收整棵子进程树。
package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	pluginhost "plume/internal/plugin/host"
)

const (
	envPlumePluginID         = "PLUME_PLUGIN_ID"
	envPlumePluginGeneration = "PLUME_PLUGIN_GENERATION"
	envPlumePluginDataDir    = "PLUME_PLUGIN_DATA_DIR"
	envPlumeTempDir          = "PLUME_TEMP_DIR"
)

var directLoopbackNoProxy = []string{"127.0.0.1", "localhost", "::1"}

type directLaunchSpec struct {
	exePath string
	args    []string
	workDir string
	env     []string
}

// DirectLauncher 为经宿主信任核验放行的可信外部插件提供直跑启动器（实现 pluginhost.SandboxLauncher）。
// 启动前复核私有 staging 常规非软链路径，剥离加载器/Shell 注入变量并注入回环直通与插件上下文环境变量，
// 进程树回收由平台实现（Unix 单进程组 / Windows Job Object）原子兜底。
type DirectLauncher struct {
	// BaseEnv 可选提供基础环境变量采集函数（如桌面 GUI 启动时注入预热的登录 Shell 环境）；
	// 为空或返回空切片时回退 os.Environ，所有输出仍强制经过 buildDirectEnv 净化。
	BaseEnv func(context.Context) []string
}

// NewDirectLauncher 构造面向当前操作系统的可信插件直跑启动器。
func NewDirectLauncher() pluginhost.SandboxLauncher {
	return &DirectLauncher{}
}

// Available 报告当前平台是否支持可信直跑启动器及其进程树回收原语。
func (l *DirectLauncher) Available() bool {
	return l != nil && directPlatformAvailable()
}

// Launch 复核 staging 产物与目录边界后拉起可信外部插件进程，返回支持整棵进程树回收的 pluginhost.Child。
func (l *DirectLauncher) Launch(ctx context.Context, img pluginhost.VerifiedImage, policy pluginhost.LaunchPolicy) (pluginhost.Child, error) {
	if !l.Available() {
		return nil, pluginapi.NewError(pluginapi.CodeIsolationUnavailable, "trusted direct launcher is unavailable")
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
	exePath, args, err := buildDirectCommand(img, policy, stagedReal, nodeReal)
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

	spec := directLaunchSpec{
		exePath: exePath,
		args:    args,
		workDir: tempReal,
		env:     buildDirectEnv(baseEnv, img, policy, tempReal, dataReal, runtime.GOOS == "windows"),
	}
	child, err := launchDirectProcess(ctx, spec)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		var perr *pluginapi.Error
		if errors.As(err, &perr) {
			return nil, perr
		}
		return nil, pluginapi.NewError(pluginapi.CodeProcessExited, fmt.Sprintf("launch trusted direct plugin: %v", err))
	}
	return child, nil
}

func resolveDirectRuntime(img pluginhost.VerifiedImage, policy pluginhost.LaunchPolicy) pluginapi.RuntimeKind {
	if policy.Runtime != "" {
		return policy.Runtime
	}
	if img.Runtime != "" {
		return img.Runtime
	}
	return pluginapi.RuntimeNativeBin
}

func buildDirectCommand(
	img pluginhost.VerifiedImage,
	policy pluginhost.LaunchPolicy,
	stagedReal, nodeReal string,
) (exePath string, args []string, err error) {
	rt := resolveDirectRuntime(img, policy)
	switch rt {
	case pluginapi.RuntimeNativeBin:
		if strings.TrimSpace(stagedReal) == "" {
			return "", nil, pluginapi.NewError(pluginapi.CodeUntrusted, "staged binary path is empty")
		}
		return stagedReal, nil, nil
	case pluginapi.RuntimeNode:
		if strings.TrimSpace(nodeReal) == "" {
			return "", nil, pluginapi.NewError(pluginapi.CodeIsolationUnavailable, "managed node runtime path is empty")
		}
		if strings.TrimSpace(stagedReal) == "" {
			return "", nil, pluginapi.NewError(pluginapi.CodeUntrusted, "staged node script path is empty")
		}
		return nodeReal, []string{stagedReal}, nil
	default:
		return "", nil, pluginapi.NewError(pluginapi.CodeIsolationUnavailable, fmt.Sprintf("unsupported plugin runtime %q", rt))
	}
}

// buildDirectEnv 在继承用户常规环境的基础上强制剥离注入类环境变量、合并硬化 NO_PROXY（删除小写 no_proxy），
// 并由宿主权威写入 PLUME_PLUGIN_ID、PLUME_PLUGIN_DATA_DIR、PLUME_TEMP_DIR 与 PLUME_LOCALE。
func buildDirectEnv(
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
		if isDirectStrippedEnvKey(upper) || isDirectManagedPlumeEnvKey(upper) {
			continue
		}
		if upper == "NO_PROXY" {
			noProxyValues = append(noProxyValues, v)
			continue
		}
		setDirectEnvKey(envMap, k, v, caseInsensitive)
	}

	setDirectEnvKey(envMap, "NO_PROXY", mergeDirectNoProxy(noProxyValues), caseInsensitive)

	pluginID := strings.TrimSpace(policy.PluginID)
	if pluginID == "" {
		pluginID = strings.TrimSpace(img.PluginID)
	}
	generation := strings.TrimSpace(policy.Generation)
	if generation == "" {
		generation = strings.TrimSpace(img.Generation)
	}
	setDirectEnvKey(envMap, envPlumePluginID, pluginID, caseInsensitive)
	if generation != "" {
		setDirectEnvKey(envMap, envPlumePluginGeneration, generation, caseInsensitive)
	}
	setDirectEnvKey(envMap, envPlumeTempDir, tempReal, caseInsensitive)
	if dataReal != "" {
		setDirectEnvKey(envMap, envPlumePluginDataDir, dataReal, caseInsensitive)
	}
	setDirectEnvKey(envMap, pluginapi.EnvPluginLocale, pluginapi.NormalizeLocale(policy.Locale), caseInsensitive)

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

func isDirectStrippedEnvKey(upper string) bool {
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

func isDirectManagedPlumeEnvKey(upper string) bool {
	switch upper {
	case envPlumePluginID, envPlumePluginGeneration, envPlumePluginDataDir, envPlumeTempDir, pluginapi.EnvPluginLocale:
		return true
	default:
		return false
	}
}

func mergeDirectNoProxy(rawValues []string) string {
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
	for _, host := range directLoopbackNoProxy {
		add(host)
	}
	return strings.Join(items, ",")
}

func setDirectEnvKey(env map[string]string, key, val string, caseInsensitive bool) {
	if caseInsensitive {
		for existing := range env {
			if existing != key && strings.EqualFold(existing, key) {
				delete(env, existing)
			}
		}
	}
	env[key] = val
}
